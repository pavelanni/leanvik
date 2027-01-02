package tests

import (
	"bufio"
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"sync"
	"testing"
)

// mcpServerBin is the path of the MCP server in the folder mcpserver. Empty in scope 0.1.
var mcpServerBin string

// needsMCP skips a test if the program has the scope 0.1, which has no MCP. See "Versions" in SPEC.md.
func needsMCP(t *testing.T) {
	t.Helper()
	if mcpServerBin == "" {
		t.Skip("MCP isn't in scope 0.1")
	}
}

// stdioTable returns the settings of an MCP server that the agent starts as a program.
func stdioTable(name string, command ...string) string {
	list, err := json.Marshal(command) // Also valid TOML.
	if err != nil {
		panic(err) // Not possible with texts.
	}
	return fmt.Sprintf("[mcp.%s]\ncommand = %s\n", name, list)
}

// httpTable returns the settings of an MCP server with Streamable HTTP.
func httpTable(name, url string) string { return fmt.Sprintf("[mcp.%s]\nurl = %q\n", name, url) }

// startMCPServer starts the MCP server with Streamable HTTP and returns its address. It is a program of its own, because
// Linux counts the memory of the tests as memory of the agent, see maxRSS.
func startMCPServer(t *testing.T, flags ...string) string {
	t.Helper()
	cmd := exec.Command(mcpServerBin, append([]string{"-http", "127.0.0.1:0"}, flags...)...)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	})
	port, err := bufio.NewReader(stdout).ReadString('\n')
	if err != nil {
		t.Fatalf("reading the port: %v", err)
	}
	return "http://127.0.0.1:" + strings.TrimSpace(port)
}

// forAllTransports runs a test with each way to reach the MCP server. table has the settings of the server crm.
func forAllTransports(t *testing.T, test func(t *testing.T, table string)) {
	t.Helper()
	needsMCP(t)
	t.Run("stdio", func(t *testing.T) { test(t, stdioTable("crm", mcpServerBin)) })
	for name, flags := range map[string][]string{
		"http with sessions":       nil,
		"http with sessions, json": {"-json"},
		"http without sessions":    {"-stateless"},
	} {
		t.Run(name, func(t *testing.T) { test(t, httpTable("crm", startMCPServer(t, flags...))) })
	}
}

// mcpConfig returns settings with these tools, and with the tables of the MCP servers.
func mcpConfig(m *mockModel, top, tables string, tools ...string) string {
	return m.config(fmt.Sprintf("%sallowed_tools = [\"%s\"]\n", top, strings.Join(tools, `", "`))) + tables
}

// call returns a tool call without an important ID.
func call(tool, args string) toolCall { return toolCall{"call-" + tool, tool, args} }

// callMCP runs the agent with one step for each call. It returns the results that the model gets, and what the agent
// printed. The tools of the calls are allowed.
func callMCP(t *testing.T, top, tables string, env []string, calls ...toolCall) ([]string, result) {
	t.Helper()
	var replies []reply
	var tools []string
	for _, call := range calls {
		replies = append(replies, toolReply(call))
		tools = append(tools, call.name)
	}
	m := newMockModel(t, append(replies, textReply("done"))...)
	got := runAgentWith(t, "", env, "--config", writeConfig(t, mcpConfig(m, top, tables, tools...)), "question")
	wantAnswer(t, got, "done\n")
	var texts []string
	for _, result := range toolResults(t, m.request(t, len(calls))) {
		texts = append(texts, result.text)
	}
	if len(texts) != len(calls) {
		t.Fatalf("got %d results, want %d", len(texts), len(calls))
	}
	return texts, got
}

// rpc is a message of the agent to the MCP server.
type rpc struct {
	ID     json.RawMessage `json:"id"`
	Method string          `json:"method"`
	Params struct {
		ProtocolVersion string `json:"protocolVersion"`
	} `json:"params"`
}

// mockMCP is an MCP server with Streamable HTTP for the protocol of 2025 that can misbehave. It has the tool add.
type mockMCP struct {
	url     string
	mu      sync.Mutex
	methods []string // Of all requests, also those that hook answers.
}

// newMockMCP starts a server for this test. hook can answer a request in place of the server. Then it returns true.
func newMockMCP(t *testing.T, hook func(w http.ResponseWriter, r *http.Request, message rpc) bool) *mockMCP {
	t.Helper()
	m := &mockMCP{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var message rpc
		if r.Method == http.MethodPost {
			if err := json.NewDecoder(r.Body).Decode(&message); err != nil {
				t.Errorf("reading the request: %v", err)
			}
			_, _ = io.Copy(io.Discard, r.Body) // Otherwise, the server doesn't notice that the client is gone.
		}
		m.mu.Lock()
		m.methods = append(m.methods, cmp.Or(message.Method, r.Method))
		m.mu.Unlock()
		if hook != nil && hook(w, r, message) {
			return
		}
		switch message.Method {
		case "":
			w.WriteHeader(http.StatusMethodNotAllowed)
		case "initialize":
			message.reply(w, `"result": {"protocolVersion": "2025-06-18", "capabilities": {"tools": {}}, "serverInfo": {"name": "mock", "version": "1"}}`)
		case "tools/list":
			message.reply(w, `"result": {"tools": [{"name": "add", "description": "Add", "inputSchema": {"type": "object"}}]}`)
		case "tools/call":
			message.reply(w, `"result": {"content": [{"type": "text", "text": "5"}]}`)
		default:
			if message.ID == nil {
				w.WriteHeader(http.StatusAccepted)
				return
			}
			message.reply(w, `"error": {"code": -32601, "message": "method not found"}`)
		}
	}))
	m.url = server.URL
	t.Cleanup(server.Close)
	return m
}

// reply answers a message. field is the field result or error.
func (message rpc) reply(w http.ResponseWriter, field string) {
	w.Header().Set("Content-Type", "application/json")
	_, _ = fmt.Fprintf(w, `{"jsonrpc": "2.0", "id": %s, %s}`, message.ID, field)
}

// count returns how many requests had this method.
func (m *mockMCP) count(method string) int {
	m.mu.Lock()
	defer m.mu.Unlock()
	n := 0
	for _, got := range m.methods {
		if got == method {
			n++
		}
	}
	return n
}

// checkMCPServer reads which MCP server the tests use. It isn't needed in scope 0.1.
func checkMCPServer() error {
	if os.Getenv("LEANVIK_SCOPE") == "0.1" {
		return nil
	}
	mcpServerBin = os.Getenv("LEANVIK_MCP_SERVER")
	if mcpServerBin == "" {
		return errors.New(`not set. "make test" sets it, and "make mcp-server" builds the program`)
	}
	return checkBin(mcpServerBin)
}
