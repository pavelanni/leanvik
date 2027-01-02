package tests

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"
)

const addArgs = `{"a": 2, "b": 3}`

func TestR16_CallsTool(t *testing.T) {
	forAllTransports(t, func(t *testing.T, table string) {
		m := newMockModel(t, toolReply(call("crm__add", addArgs)), textReply("done"))
		got := runWithConfig(t, mcpConfig(m, "", table, "crm__add"))
		wantAnswer(t, got, "done\n")
		if names := toolNames(t, m.request(t, 0)); !slices.Equal(names, []string{"crm__add"}) {
			t.Fatalf("tools = %q, want only crm__add", names)
		}
		text, err := json.Marshal(m.request(t, 0).body["tools"])
		if err != nil {
			t.Fatal(err)
		}
		for _, want := range []string{`"description":"Add two numbers"`, `"required":["a","b"]`, `"type":"integer"`} {
			if !strings.Contains(string(text), want) {
				t.Errorf("tools = %s, want them to contain %s", text, want)
			}
		}
		if results := toolResults(t, m.request(t, 1)); len(results) != 1 || results[0] != (toolResult{"call-crm__add", "5"}) {
			t.Errorf("results = %q, want 5", results)
		}
		lines, _ := stderrLines(t, got)
		if len(lines) != 1 || !strings.HasPrefix(lines[0], "step=1 tool=crm__add ") || !strings.HasSuffix(lines[0], " bytes=1 status=ok") {
			t.Errorf("lines on stderr = %q, want one about crm__add", lines)
		}
	})
}

func TestR16_SameToolOnTwoServers(t *testing.T) {
	needsMCP(t)
	tables := stdioTable("a", mcpServerBin) + stdioTable("b", mcpServerBin)
	texts, _ := callMCP(t, "", tables, nil, call("a__count", "{}"), call("a__count", "{}"), call("b__count", "{}"))
	if !slices.Equal(texts, []string{"1", "2", "1"}) {
		t.Errorf("results = %q, want each server to count its own calls", texts)
	}
}

// Model servers refuse two tools with the same name.
func TestR16_ToolNamedTwice(t *testing.T) {
	needsMCP(t)
	m := newMockModel(t, textReply("done"))
	wantAnswer(t, runWithConfig(t, mcpConfig(m, "", stdioTable("crm", mcpServerBin), "crm__add", "crm__add")), "done\n")
	if names := toolNames(t, m.request(t, 0)); !slices.Equal(names, []string{"crm__add"}) {
		t.Errorf("tools = %q, want crm__add once", names)
	}
}

func TestR16_ToolPages(t *testing.T) {
	needsMCP(t)
	texts, _ := callMCP(t, "", stdioTable("crm", mcpServerBin, "-page-size", "1"), nil, call("crm__add", addArgs), call("crm__image", "{}"))
	if texts[0] != "5" || !strings.HasPrefix(texts[1], "first\n") {
		t.Errorf("results = %q, want those of tools on two pages", texts)
	}
}

func TestR16_EndlessToolPages(t *testing.T) {
	needsMCP(t)
	m := newMockMCP(t, func(w http.ResponseWriter, _ *http.Request, message rpc) bool {
		if message.Method != "tools/list" {
			return false
		}
		time.Sleep(time.Millisecond) // So that a fast agent isn't busy all the time.
		message.reply(w, `"result": {"tools": [{"name": "add", "inputSchema": {"type": "object"}}], "nextCursor": "more"}`)
		return true
	})
	model := newMockModel(t)
	wantTaskError(t, runWithConfig(t, mcpConfig(model, "mcp_timeout_seconds = 1\n", httpTable("crm", m.url), "crm__add")), "crm", "1 second")
}

// More pages than the library reads by itself. The agent keeps only the tools that it needs.
func TestR16_ManyLargeToolPages(t *testing.T) {
	needsMCP(t)
	const pages = 70
	page := 0
	m := newMockMCP(t, func(w http.ResponseWriter, _ *http.Request, message rpc) bool {
		if message.Method != "tools/list" {
			return false
		}
		page++
		name, next := fmt.Sprint("tool", page), `, "nextCursor": "more"`
		if page == pages {
			name, next = "add", ""
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, `{"jsonrpc": "2.0", "id": %s, "result": {"tools": [{"name": %q, "inputSchema": {"type": "object"}, "description": "`, message.ID, name)
		reply{size: 2 << 20, fill: "a"}.sendRest(w)
		_, _ = fmt.Fprintf(w, `"}], "ttlMs": 60000, "cacheScope": "private"%s}}`, next)
		return true
	})
	model := newMockModel(t, textReply("done"))
	got := runWithConfig(t, mcpConfig(model, "", httpTable("crm", m.url), "crm__add"))
	wantAnswer(t, got, "done\n")
	if got.maxRSS > 100<<20 {
		t.Errorf("the agent used %d MiB, want less than 100", got.maxRSS>>20)
	}
}

func TestR08_MCPToolNotAllowed(t *testing.T) {
	needsMCP(t)
	server := newMockMCP(t, nil)
	m := newMockModel(t, toolReply(call("crm__other", "{}"), call("other__add", "{}")), textReply("done"))
	got := runWithConfig(t, mcpConfig(m, "", httpTable("crm", server.url), "crm__add"))
	wantAnswer(t, got, "done\n")
	for _, result := range toolResults(t, m.request(t, 1)) {
		wantFailedCall(t, result.text, "__")
	}
	if n := server.count("tools/call"); n != 0 {
		t.Errorf("the server got %d calls, want none", n)
	}
}

// wantMCPUsageError checks that the agent ended with exit code 2 before it asked the model.
func wantMCPUsageError(t *testing.T, tables string, tools []string, env []string, parts ...string) {
	t.Helper()
	m := newMockModel(t) // Fails the test if it gets a request.
	got := runAgentWith(t, "", env, "--config", writeConfig(t, mcpConfig(m, "", tables, tools...)), "question")
	wantUsageError(t, got, parts...)
}

func TestR17_UnknownTool(t *testing.T) {
	needsMCP(t)
	path, alive := alivePipe(t)
	// The first server already runs when the agent finds the mistake in the second one. It doesn't end by itself.
	tables := stdioTable("a", "sh", "-c", "exec 3> "+path+"; trap '' TERM INT HUP; "+mcpServerBin+"; sleep 30") + stdioTable("crm", mcpServerBin)
	wantMCPUsageError(t, tables, []string{"a__add", "crm__add", "crm__nope"}, nil, "allowed_tools", "crm__nope")
	if alive() {
		t.Error("the first server still runs")
	}
}

func TestR17_UnusedServer(t *testing.T) {
	needsMCP(t)
	m := newMockModel(t, textReply("42"))
	tables := stdioTable("crm", "/does/not/exist") + "token_env = \"LEANVIK_TEST_MISSING\"\n"
	wantAnswer(t, runWithConfig(t, m.config("")+tables), "42\n")
}

func TestR17_NotReachable(t *testing.T) {
	needsMCP(t)
	t.Parallel()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	closed := "http://" + listener.Addr().String()
	_ = listener.Close()
	status := func(code int) string {
		return httpTable("crm", newMockMCP(t, func(w http.ResponseWriter, _ *http.Request, _ rpc) bool {
			w.WriteHeader(code)
			return true
		}).url)
	}
	for name, tt := range map[string]struct{ table, want string }{
		"missing program":     {stdioTable("crm", "/does/not/exist"), "crm"},
		"program that ends":   {stdioTable("crm", "true"), "crm"},
		"program that hangs":  {stdioTable("crm", "sleep", "30"), "1 second"},
		"closed port":         {httpTable("crm", closed), "crm"},
		"status 401":          {status(401), "401"},
		"status 403":          {status(403), "403"},
		"status 500":          {status(500), "500"},
		"address isn't a URL": {httpTable("crm", "localhost"), "url"},
		"server that hangs":   {httpTable("crm", newMockMCP(t, hangOn("server/discover", "initialize")).url), "1 second"},
		"list of tools hangs": {httpTable("crm", newMockMCP(t, hangOn("tools/list")).url), "1 second"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			model := newMockModel(t) // Fails the test if it gets a request.
			started := time.Now()
			got := runWithConfig(t, mcpConfig(model, "mcp_timeout_seconds = 1\n", tt.table, "crm__add"))
			wantTaskError(t, got, "crm", tt.want)
			if strings.Contains(got.stderr, "/does/not") || strings.Contains(got.stderr, "127.0.0.1") {
				t.Errorf("stderr = %q, want it without values from the settings", got.stderr)
			}
			if d := time.Since(started); d > 5*time.Second {
				t.Errorf("the agent took %v, want it to respect the limit of 1 second", d)
			}
		})
	}
}

// hangOn is a hook for newMockMCP that never answers requests with these methods.
func hangOn(methods ...string) func(http.ResponseWriter, *http.Request, rpc) bool {
	return func(_ http.ResponseWriter, r *http.Request, message rpc) bool {
		if !slices.Contains(methods, message.Method) {
			return false
		}
		<-r.Context().Done()
		return true
	}
}

// What a program writes to stderr can have a secret, so the agent never shows it.
func TestR17_NoServerText(t *testing.T) {
	needsMCP(t)
	m := newMockModel(t)
	got := runWithConfig(t, mcpConfig(m, "", stdioTable("crm", "sh", "-c", "echo dummy-secret >&2; exit 1"), "crm__add"))
	wantTaskError(t, got, "crm")
	if strings.Contains(got.stderr, "dummy-secret") {
		t.Errorf("stderr = %q, want it without the text of the program", got.stderr)
	}
}

// The library waits some seconds for the answer to server/discover, and then uses the old handshake.
func TestR17_OldServer(t *testing.T) {
	needsMCP(t)
	t.Parallel()
	m := newMockModel(t, toolReply(call("crm__add", addArgs)), textReply("done"))
	ctx, cancel := context.WithTimeout(t.Context(), 3*agentTimeout)
	defer cancel()
	config := writeConfig(t, mcpConfig(m, "", stdioTable("crm", mcpServerBin, "-old", "plain"), "crm__add"))
	got, err := run(ctx, nil, cleanEnv(), agentBin, "--config", config, "question")
	if err != nil {
		t.Fatal(err)
	}
	wantAnswer(t, got, "done\n")
	if results := toolResults(t, m.request(t, 1)); len(results) != 1 || results[0].text != "5" {
		t.Errorf("results = %q, want 5", results)
	}
}

func TestR17_UnknownVersion(t *testing.T) {
	needsMCP(t)
	server := newMockMCP(t, func(w http.ResponseWriter, _ *http.Request, message rpc) bool {
		switch message.Method {
		case "server/discover":
			message.reply(w, `"error": {"code": -32601, "message": "method not found"}`)
		case "initialize":
			message.reply(w, `"result": {"protocolVersion": "1999-01-01", "capabilities": {"tools": {}}, "serverInfo": {"name": "x", "version": "1"}}`)
		default:
			return false
		}
		return true
	})
	got := runWithConfig(t, mcpConfig(newMockModel(t), "", httpTable("crm", server.url), "crm__add"))
	wantTaskError(t, got, "crm", "version")
	if strings.Contains(got.stderr, "(\"") {
		t.Errorf("stderr = %q, want it without the code of the library", got.stderr)
	}
}

func TestR16_ToolWithoutDescription(t *testing.T) {
	needsMCP(t)
	server := newMockMCP(t, func(w http.ResponseWriter, _ *http.Request, message rpc) bool {
		if message.Method != "tools/list" {
			return false
		}
		message.reply(w, `"result": {"tools": [{"name": "add", "inputSchema": {"type": "object"}}], "ttlMs": 0, "cacheScope": "private"}`)
		return true
	})
	m := newMockModel(t, textReply("done"))
	wantAnswer(t, runWithConfig(t, mcpConfig(m, "", httpTable("crm", server.url), "crm__add")), "done\n")
	if names := toolNames(t, m.request(t, 0)); !slices.Equal(names, []string{"crm__add"}) {
		t.Errorf("tools = %q, want crm__add", names)
	}
}

func TestR08_PartsBeforeStructuredData(t *testing.T) {
	needsMCP(t)
	texts, _ := callMCP(t, "", stdioTable("crm", mcpServerBin), nil, call("crm__both", "{}"))
	if texts[0] != "a part" {
		t.Errorf("result = %q, want only the part", texts[0])
	}
}

// The newest version has no handshake any more, so a server can refuse it there.
func TestR17_VersionOfOldHandshake(t *testing.T) {
	needsMCP(t)
	const listOfVersions = `"error": {"code": -32022, "message": "unsupported", "data": {"supported": ["2025-06-18"], "requested": "2026-07-28"}}`
	for name, discover := range map[string]string{
		"unknown request":      `"error": {"code": -32601, "message": "method not found"}`,
		"list of old versions": listOfVersions,
	} {
		t.Run(name, func(t *testing.T) {
			server := newMockMCP(t, func(w http.ResponseWriter, _ *http.Request, message rpc) bool {
				switch {
				case message.Method == "server/discover":
					message.reply(w, discover)
				case message.Method == "initialize" && message.Params.ProtocolVersion == "2026-07-28":
					message.reply(w, listOfVersions)
				default:
					return false
				}
				return true
			})
			texts, _ := callMCP(t, "", httpTable("crm", server.url), nil, call("crm__add", addArgs))
			if texts[0] != "5" {
				t.Errorf("result = %q, want 5", texts[0])
			}
		})
	}
}

// Both results are fine: the agent ignores the lines, or it stops with an error that names the server.
func TestR17_NoiseOnStdout(t *testing.T) {
	needsMCP(t)
	m := newMockModel(t, toolReply(call("crm__add", addArgs)), textReply("done"))
	got := runWithConfig(t, mcpConfig(m, "mcp_timeout_seconds = 3\n", stdioTable("crm", mcpServerBin, "-noise"), "crm__add"))
	if got.exitCode == 0 {
		wantAnswer(t, got, "done\n")
		return
	}
	wantTaskError(t, got, "crm")
	m.replies = nil
}

func TestR17_FailedCall(t *testing.T) {
	forAllTransports(t, func(t *testing.T, table string) {
		texts, got := callMCP(t, "mcp_timeout_seconds = 1\n", table, nil,
			call("crm__fail", "{}"), call("crm__hang", "{}"), call("crm__add", addArgs), call("crm__die", "{}"), call("crm__count", "{}"))
		wantFailedCall(t, texts[0], "no customer 42")
		wantFailedCall(t, texts[1], "1 second")
		if texts[2] != "5" {
			t.Errorf("result after a call that hangs = %q, want 5", texts[2])
		}
		wantFailedCall(t, texts[3])
		wantFailedCall(t, texts[4])
		if n := strings.Count(got.stderr, "status=error\n"); n != 4 {
			t.Errorf("stderr = %q, want 4 failed calls", got.stderr)
		}
	})
}

// A call with the wrong arguments fails, but the server still works.
func TestR06_MCPBadArguments(t *testing.T) {
	needsMCP(t)
	texts, _ := callMCP(t, "", stdioTable("crm", mcpServerBin), nil,
		call("crm__add", `{"a": "x"}`), call("crm__add", "[1]"), call("crm__add", addArgs))
	wantFailedCall(t, texts[0])
	wantFailedCall(t, texts[1], "[1]")
	if texts[2] != "5" {
		t.Errorf("result = %q, want 5", texts[2])
	}
}

func TestR17_NeverRepeatsCall(t *testing.T) {
	needsMCP(t)
	startStream := func(w http.ResponseWriter, event string) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, event)
		_ = http.NewResponseController(w).Flush()
	}
	for name, answer := range map[string]func(w http.ResponseWriter){
		"connection breaks":                func(http.ResponseWriter) { panic(http.ErrAbortHandler) },
		"expired session":                  func(w http.ResponseWriter) { w.WriteHeader(http.StatusNotFound) },
		"status 503":                       func(w http.ResponseWriter) { w.WriteHeader(http.StatusServiceUnavailable) },
		"stream ends without an answer":    func(w http.ResponseWriter) { startStream(w, ": hello\n\n") },
		"stream with an ID breaks":         func(w http.ResponseWriter) { startStream(w, "id: 1\ndata:\n\n"); panic(http.ErrAbortHandler) },
		"status 202, so no answer follows": func(w http.ResponseWriter) { w.WriteHeader(http.StatusAccepted) },
	} {
		t.Run(name, func(t *testing.T) {
			server := newMockMCP(t, func(w http.ResponseWriter, _ *http.Request, message rpc) bool {
				w.Header().Set("Mcp-Session-Id", "session-1")
				if message.Method != "tools/call" {
					return false
				}
				answer(w)
				return true
			})
			texts, _ := callMCP(t, "mcp_timeout_seconds = 2\n", httpTable("crm", server.url), nil, call("crm__add", addArgs))
			wantFailedCall(t, texts[0])
			if n := server.count("tools/call"); n != 1 {
				t.Errorf("the server got %d calls, want 1", n)
			}
			// One GET is for messages from the server, more are attempts to go on.
			if n := server.count(http.MethodGet); n > 1 {
				t.Errorf("the server got %d requests with GET, want at most 1", n)
			}
		})
	}
}

// A wrapper script starts the server, and the server starts a program. All of them have to end with the agent.
func TestR17_StopsServers(t *testing.T) {
	needsMCP(t)
	t.Parallel()
	wrapper := func(path, command string) string {
		return stdioTable("crm", "sh", "-c", "exec 3> "+path+"; "+command+"; true")
	}
	child := toolReply(call("crm__child", "{}"))

	for name, last := range map[string]reply{"end": textReply("done"), "error": openAIError(400, "wrong")} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			path, alive := alivePipe(t)
			ended := filepath.Join(t.TempDir(), "ended")
			m := newMockModel(t, child, last)
			started := time.Now()
			got := runWithConfig(t, mcpConfig(m, "", wrapper(path, mcpServerBin+"; echo x > "+ended), "crm__child"))
			if name == "end" {
				wantAnswer(t, got, "done\n")
			} else {
				wantTaskError(t, got, "400")
			}
			if results := toolResults(t, m.request(t, 1)); len(results) != 1 || results[0].text != "started" {
				t.Fatalf("results = %q, want started", results)
			}
			if alive() {
				t.Error("a program of the server still runs")
			}
			if _, err := os.Stat(ended); err != nil {
				t.Errorf("the server couldn't end by itself after the end of stdin: %v", err)
			}
			if d := time.Since(started); d > 5*time.Second {
				t.Errorf("the agent took %v, want about one second to stop the server", d)
			}
		})
	}
	t.Run("server that ignores the end of stdin", func(t *testing.T) {
		t.Parallel()
		path, alive := alivePipe(t)
		m := newMockModel(t, textReply("done"))
		table := wrapper(path, "trap '' TERM INT HUP; "+mcpServerBin+"; sleep 30")
		wantAnswer(t, runWithConfig(t, mcpConfig(m, "", table, "crm__add")), "done\n")
		if alive() {
			t.Error("a program of the server still runs")
		}
	})
	t.Run("second server isn't reachable", func(t *testing.T) {
		t.Parallel()
		path, alive := alivePipe(t)
		m := newMockModel(t)
		started := filepath.Join(t.TempDir(), "started")
		first := wrapper(path, "echo x > "+started+"; trap '' TERM INT HUP; "+mcpServerBin+"; sleep 30")
		config := mcpConfig(m, "", first+stdioTable("other", "false"), "crm__add", "other__add")
		wantTaskError(t, runWithConfig(t, config), "other")
		if _, err := os.Stat(started); err != nil {
			t.Errorf("the first server by name didn't start first: %v", err)
		}
		if alive() {
			t.Error("the first server still runs")
		}
	})
	t.Run("SIGTERM during the start", func(t *testing.T) {
		t.Parallel()
		path, alive := alivePipe(t)
		ready := filepath.Join(t.TempDir(), "ready")
		m := newMockModel(t)
		config := mcpConfig(m, "", wrapper(path, "echo x > "+ready+"; sleep 30"), "crm__add")
		signalAgent(t, config, syscall.SIGTERM, "SIGTERM", func() bool {
			_, err := os.Stat(ready)
			return err == nil
		})
		if alive() {
			t.Error("a program of the server still runs")
		}
	})
	t.Run("SIGINT during a call", func(t *testing.T) {
		t.Parallel()
		path, alive := alivePipe(t)
		m := newMockModel(t, toolReply(call("crm__hang", "{}")))
		config := mcpConfig(m, "", wrapper(path, mcpServerBin), "crm__hang")
		signalAgent(t, config, syscall.SIGINT, "SIGINT", func() bool { return m.count() > 0 })
		if alive() {
			t.Error("a program of the server still runs")
		}
	})
	// The agent waits until somebody reads stderr, so it can't stop the server in the usual way.
	t.Run("SIGTERM with a full stderr", func(t *testing.T) {
		t.Parallel()
		path, alive := alivePipe(t)
		m := newMockModel(t, child)
		ctx, cancel := context.WithTimeout(t.Context(), agentTimeout)
		defer cancel()
		config := writeConfig(t, mcpConfig(m, "", wrapper(path, mcpServerBin), "crm__child"))
		cmd := exec.CommandContext(ctx, agentBin, "--config", config, "question")
		cmd.Env = cleanEnv()
		_, cmd.Stderr = fullPipe(t)
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		for m.count() == 0 && ctx.Err() == nil {
			time.Sleep(10 * time.Millisecond)
		}
		time.Sleep(300 * time.Millisecond) // Until the agent waits for stderr, with the line about the call.
		if err := cmd.Process.Signal(syscall.SIGTERM); err != nil {
			t.Error(err)
		}
		_ = cmd.Wait()
		if code := cmd.ProcessState.ExitCode(); code != 1 {
			t.Errorf("exit code = %d, want 1", code)
		}
		if alive() {
			t.Error("a program of the server still runs")
		}
	})
}

const (
	ownToken   = "dummy-token-1"
	otherToken = "dummy-token-2"
)

func TestR13_OnlyOwnToken(t *testing.T) {
	needsMCP(t)
	tables := stdioTable("a", mcpServerBin) + "token_env = \"A_TOKEN\"\n" +
		stdioTable("b", mcpServerBin) +
		stdioTable("unused", mcpServerBin) + "token_env = \"UNUSED_TOKEN\"\n"
	env := []string{"LLM_API_KEY=secret-key-123", "A_TOKEN=" + ownToken, "UNUSED_TOKEN=" + otherToken, "VISIBLE=yes"}
	texts, _ := callMCP(t, "", tables, env, call("a__env", "{}"), call("b__env", "{}"), call("exec", `{"command": "env"}`))
	if !strings.Contains(texts[0], "A_TOKEN="+ownToken+"\n") {
		t.Error("the server a didn't get the value of A_TOKEN")
	}
	for i, want := range []bool{true, false, false} {
		var names []string
		for line := range strings.Lines(texts[i]) {
			name, _, _ := strings.Cut(strings.TrimSpace(line), "=")
			names = append(names, name)
		}
		if slices.Contains(names, "A_TOKEN") != want {
			t.Errorf("result %d has the variables %q, want A_TOKEN in it: %v", i, names, want)
		}
		if !slices.Contains(names, "VISIBLE") || slices.Contains(names, "LLM_API_KEY") || slices.Contains(names, "UNUSED_TOKEN") {
			t.Errorf("result %d has the variables %q, want VISIBLE and no other secret", i, names)
		}
	}
}

func TestR13_TokenInHeader(t *testing.T) {
	needsMCP(t)
	table := httpTable("crm", startMCPServer(t, "-token", ownToken)) + "token_env = \"CRM_TOKEN\"\n"
	texts, _ := callMCP(t, "", table, []string{"CRM_TOKEN=" + ownToken}, call("crm__add", addArgs))
	if texts[0] != "5" {
		t.Errorf("result = %q, want 5", texts[0])
	}
}

func TestR13_ErrorsAboutTokenNameTheSetting(t *testing.T) {
	needsMCP(t)
	for _, variable := range []string{"", "CRM_TOKEN"} {
		table := stdioTable("crm", mcpServerBin) + fmt.Sprintf("token_env = %q\n", variable)
		m := newMockModel(t)
		config := writeConfig(t, mcpConfig(m, "", table, "crm__add"))
		got := runAgentWith(t, "", []string{"CRM_TOKEN=not-utf8-\xff"}, "--config", config, "question")
		wantUsageError(t, got, "mcp.crm.token_env")
		if strings.Contains(got.stderr, ":  ") {
			t.Errorf("stderr = %q, want no empty name in it", got.stderr)
		}
	}
}

// Only spaces around the API key don't count.
func TestR13_TokenKeepsSpaces(t *testing.T) {
	needsMCP(t)
	const token = " dummy token "
	table := stdioTable("crm", mcpServerBin) + "token_env = \"CRM_TOKEN\"\n"
	texts, _ := callMCP(t, "", table, []string{"CRM_TOKEN=" + token}, call("crm__env", "{}"))
	if !strings.Contains(texts[0], "CRM_TOKEN="+token+"\n") {
		t.Error("the server didn't get the token with its spaces")
	}
}

func TestR13_MissingToken(t *testing.T) {
	needsMCP(t)
	for name, env := range map[string][]string{"missing": nil, "empty": {"CRM_TOKEN="}} {
		t.Run(name, func(t *testing.T) {
			// The agent checks this first, so it doesn't matter that the other server isn't reachable.
			tables := stdioTable("a", "false") + stdioTable("crm", mcpServerBin) + "token_env = \"CRM_TOKEN\"\n"
			wantMCPUsageError(t, tables, []string{"a__add", "crm__add"}, env, "CRM_TOKEN")
		})
	}
}

func TestR13_InvalidToken(t *testing.T) {
	needsMCP(t)
	for _, token := range []string{"dummy-token\n1", "dummy-token\xff"} {
		m := newMockModel(t)
		config := mcpConfig(m, "", httpTable("crm", "http://localhost:1")+"token_env = \"CRM_TOKEN\"\n", "crm__add")
		got := runAgentWith(t, "", []string{"CRM_TOKEN=" + token}, "--config", writeConfig(t, config), "question")
		wantUsageError(t, got, "CRM_TOKEN")
		if strings.Contains(got.stderr, "dummy") {
			t.Errorf("stderr = %q, want it without the token", got.stderr)
		}
	}
}

// The server of the test repeats a text in the error, so the model writes what a bad server would send.
func TestR13_HidesMCPToken(t *testing.T) {
	needsMCP(t)
	const token = `ab"/d-1234567890`
	wantHidden := func(t *testing.T, text string) {
		t.Helper()
		if !strings.Contains(text, "[key]") || strings.Contains(text, "d-1234567890") || strings.Contains(text, `\u00`) {
			t.Errorf("text = %q, want [key] in place of the token", text)
		}
	}
	env := []string{"CRM_TOKEN=" + token, "LLM_API_KEY=sk-key-1234567890"}
	for name, text := range map[string]string{
		"plain":               `wrong token ` + token,
		"escaped":             `wrong token ab\"\/d-1234567890`,
		"escaped, codes":      `wrong token ab\u0022\u002Fd-1234567890`,
		"escaped three times": `wrong token ab\\\\u0022\\\\u002Fd-1234567890 and ab\\\\\\\"\\\\/d-1234567890`,
		"API key":             `wrong key sk-key-1234567890`,
	} {
		t.Run(name, func(t *testing.T) {
			table := stdioTable("crm", mcpServerBin) + "token_env = \"CRM_TOKEN\"\n"
			texts, _ := callMCP(t, "", table, env, call("crm__fail", args(map[string]any{"text": text})))
			wantFailedCall(t, texts[0], "wrong")
			wantHidden(t, texts[0])
		})
	}

	onError := func(method string) string {
		return httpTable("crm", newMockMCP(t, func(w http.ResponseWriter, _ *http.Request, message rpc) bool {
			if message.Method != method {
				return false
			}
			message.reply(w, `"error": {"code": -32000, "message": "wrong token ab\"/d-1234567890"}`)
			return true
		}).url) + "token_env = \"CRM_TOKEN\"\n"
	}
	t.Run("error of the protocol during a call", func(t *testing.T) {
		texts, _ := callMCP(t, "", onError("tools/call"), env, call("crm__add", "{}"))
		wantFailedCall(t, texts[0])
		wantHidden(t, texts[0])
	})
	t.Run("error at the start", func(t *testing.T) {
		config := writeConfig(t, mcpConfig(newMockModel(t), "", onError("initialize"), "crm__add"))
		got := runAgentWith(t, "", env, "--config", config, "question")
		wantTaskError(t, got, "crm")
		wantHidden(t, got.stderr)
	})
	t.Run("error of the model server", func(t *testing.T) {
		m := newMockModel(t, openAIError(400, `wrong message ab"/d-1234567890`))
		table := stdioTable("crm", mcpServerBin) + "token_env = \"CRM_TOKEN\"\n"
		got := runAgentWith(t, "", env, "--config", writeConfig(t, mcpConfig(m, "", table, "crm__add")), "question")
		wantTaskError(t, got, "400")
		wantHidden(t, got.stderr)
	})
}

func TestR13_ShortMCPTokenIsNoSecret(t *testing.T) {
	needsMCP(t)
	table := stdioTable("crm", mcpServerBin) + "token_env = \"CRM_TOKEN\"\n"
	// The second one has more than 8 bytes, but fewer than 8 characters.
	for token, text := range map[string]string{"x": "maximum exceeded", "ééééé": "wrong token ééééé"} {
		texts, _ := callMCP(t, "", table, []string{"CRM_TOKEN=" + token}, call("crm__fail", args(map[string]any{"text": text})))
		wantFailedCall(t, texts[0], text)
	}
}

// A server with stdio can get a token that a header couldn't have, for example a file with a key.
func TestR13_HidesTokenWithAnyCharacter(t *testing.T) {
	needsMCP(t)
	const token = "first\n\r\t\b\f é 😀 last"
	table := stdioTable("crm", mcpServerBin) + "token_env = \"CRM_TOKEN\"\n"
	for name, text := range map[string]string{
		"plain":         "wrong token " + token,
		"escaped":       `wrong token first\n\r\t\b\f é 😀 last`,
		"codes":         `wrong token first\u000a\u000D\u0009\u0008\u000c \u00e9 \ud83d\uDE00 last`,
		"escaped twice": `wrong token first\\n\\r\\t\\b\\f \\u00e9 \\ud83d\\ude00 last`,
	} {
		t.Run(name, func(t *testing.T) {
			texts, _ := callMCP(t, "", table, []string{"CRM_TOKEN=" + token}, call("crm__fail", args(map[string]any{"text": text})))
			if texts[0] != "error: wrong token [key]" {
				t.Errorf("result = %q, want [key] in place of the token", texts[0])
			}
		})
	}
}

// The cut is in the middle of a token. The rest of the text is too large to look for tokens in all of it.
func TestR13_HidesTokenInLargeError(t *testing.T) {
	needsMCP(t)
	const token = "ab-cd-1234567890"
	server := newMockMCP(t, func(w http.ResponseWriter, _ *http.Request, message rpc) bool {
		if message.Method != "tools/call" {
			return false
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, `{"jsonrpc": "2.0", "id": %s, "result": {"isError": true, "content": [{"type": "text", "text": "x`, message.ID)
		reply{size: 15 << 20, fill: token}.sendRest(w)
		_, _ = io.WriteString(w, `"}]}}`)
		return true
	})
	table := httpTable("crm", server.url) + "token_env = \"CRM_TOKEN\"\n"
	texts, got := callMCP(t, "", table, []string{"CRM_TOKEN=" + token}, call("crm__add", "{}"))
	wantFailedCall(t, texts[0], "x[key]")
	if !strings.HasSuffix(texts[0], "\n[truncated]") {
		t.Errorf("the result ends with %q, want [truncated]", texts[0][max(0, len(texts[0])-20):])
	}
	if rest := strings.ReplaceAll(texts[0], "[key]", ""); strings.ContainsAny(strings.TrimSuffix(rest, "[truncated]"), "1234567890-") {
		t.Errorf("result without [key] = %q, want no part of the token", rest)
	}
	if got.maxRSS > 120<<20 {
		t.Errorf("the agent used %d MiB, want less than 120", got.maxRSS>>20)
	}
}

func TestR13_MCPRedirect(t *testing.T) {
	needsMCP(t)
	for _, method := range []string{"server/discover", "tools/call"} {
		t.Run(method, func(t *testing.T) {
			other := newMockMCP(t, nil)
			server := newMockMCP(t, func(w http.ResponseWriter, r *http.Request, message rpc) bool {
				if message.Method != method && (method == "tools/call" || message.Method != "initialize") {
					return false
				}
				http.Redirect(w, r, other.url, http.StatusTemporaryRedirect)
				return true
			})
			table, env := httpTable("crm", server.url)+"token_env = \"CRM_TOKEN\"\n", []string{"CRM_TOKEN=" + ownToken}
			if method == "tools/call" {
				texts, _ := callMCP(t, "", table, env, call("crm__add", addArgs))
				wantFailedCall(t, texts[0])
			} else {
				config := writeConfig(t, mcpConfig(newMockModel(t), "", table, "crm__add"))
				wantTaskError(t, runAgentWith(t, "", env, "--config", config, "question"), "crm")
			}
			if len(other.methods) > 0 {
				t.Errorf("the other server got %q, want no request", other.methods)
			}
		})
	}
}

func TestR09_MCPResult(t *testing.T) {
	needsMCP(t)
	texts, _ := callMCP(t, "", stdioTable("crm", mcpServerBin), nil,
		call("crm__image", "{}"), call("crm__data", "{}"), call("crm__large", `{"size": 50000}`), call("crm__large", `{"size": 15000000}`))
	want := "first\n[not shown: image]\n[not shown: audio]\nsecond\n[not shown: resource]\n[not shown: link]"
	if texts[0] != want {
		t.Errorf("result with parts = %q, want %q", texts[0], want)
	}
	var data map[string]any
	if err := json.Unmarshal([]byte(texts[1]), &data); err != nil || data["customer"] != 42.0 {
		t.Errorf("result with data = %q, want the JSON", texts[1])
	}
	cut := strings.Repeat("a", 32<<10-len("\n[truncated]")) + "\n[truncated]"
	for _, text := range texts[2:] {
		if text != cut {
			t.Errorf("the large result has %d bytes and ends with %q, want it cut", len(text), text[max(0, len(text)-20):])
		}
	}
}

func TestR17_ServerNeedsInput(t *testing.T) {
	needsMCP(t)
	server := newMockMCP(t, func(w http.ResponseWriter, _ *http.Request, message rpc) bool {
		if message.Method != "tools/call" {
			return false
		}
		message.reply(w, `"result": {"resultType": "input_required", "inputRequests": {"name": {"method": "elicitation/create",
			"params": {"mode": "form", "message": "Your name?", "requestedSchema": {"type": "object", "properties": {}}}}}}`)
		return true
	})
	texts, _ := callMCP(t, "", httpTable("crm", server.url), nil, call("crm__add", addArgs))
	wantFailedCall(t, texts[0])
	if n := server.count("tools/call"); n != 1 {
		t.Errorf("the server got %d calls, want 1", n)
	}
}

// The answer is complete, so an agent without a limit would return a text.
func TestR23_LargeMCPAnswer(t *testing.T) {
	forAllTransports(t, func(t *testing.T, table string) {
		texts, got := callMCP(t, "", table, nil, call("crm__large", "{}"), call("crm__add", addArgs))
		wantFailedCall(t, texts[0], "16 MiB")
		if strings.Contains(table, "command = ") {
			wantFailedCall(t, texts[1])
			return // maxRSS has the memory of this server too, because the agent waited for it.
		}
		if texts[1] != "5" {
			t.Errorf("the next result = %q, want 5", texts[1])
		}
		if got.maxRSS > 100<<20 {
			t.Errorf("the agent used %d MiB, want less than 100", got.maxRSS>>20)
		}
	})
}

func TestR23_LargeMCPError(t *testing.T) {
	needsMCP(t)
	server := newMockMCP(t, func(w http.ResponseWriter, _ *http.Request, message rpc) bool {
		if message.Method != "tools/call" {
			return false
		}
		w.WriteHeader(http.StatusBadRequest)
		reply{size: 100_000, fill: "a"}.sendRest(w)
		return true
	})
	texts, _ := callMCP(t, "max_result_bytes = 200000\n", httpTable("crm", server.url), nil, call("crm__add", "{}"))
	wantFailedCall(t, texts[0], "400", strings.Repeat("a", 100_000))
}

// The server never stops sending, so the agent has to stop reading long before the time limit.
func TestR23_EndlessMCPAnswer(t *testing.T) {
	needsMCP(t)
	t.Parallel()
	flood := func(contentType, start string, status int) string {
		return httpTable("crm", newMockMCP(t, func(w http.ResponseWriter, _ *http.Request, message rpc) bool {
			if message.Method != "tools/call" {
				return false
			}
			w.Header().Set("Content-Type", contentType)
			w.WriteHeader(status)
			_, _ = fmt.Fprintf(w, `%s{"jsonrpc": "2.0", "id": %s, "result": {"content": [{"type": "text", "text": "`, start, message.ID)
			reply{size: 1 << 40, fill: "a"}.sendRest(w)
			return true
		}).url)
	}
	for name, tt := range map[string]struct{ table, want string }{
		"stdio":               {stdioTable("crm", mcpServerBin, "-old", "flood"), "16 MiB"},
		"http, json":          {flood("application/json", "", 200), "16 MiB"},
		"http, stream":        {flood("text/event-stream", "data: ", 200), "16 MiB"},
		"http, error":         {flood("application/json", "", 500), ""},
		"http, error as text": {flood("text/plain", "", 400), ""},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			m := newMockModel(t, toolReply(call("crm__add", addArgs)), textReply("done"))
			ctx, cancel := context.WithTimeout(t.Context(), 3*agentTimeout)
			defer cancel()
			config := writeConfig(t, mcpConfig(m, "mcp_timeout_seconds = 20\n", tt.table, "crm__add"))
			got, err := run(ctx, nil, cleanEnv(), agentBin, "--config", config, "question")
			if err != nil {
				t.Fatal(err)
			}
			wantAnswer(t, got, "done\n")
			wantFailedCall(t, toolResults(t, m.request(t, 1))[0].text, tt.want)
			if strings.Contains(got.stderr, "seconds=20") {
				t.Errorf("stderr = %q, want the agent to stop before the time limit", got.stderr)
			}
			if got.maxRSS > 100<<20 {
				t.Errorf("the agent used %d MiB, want less than 100", got.maxRSS>>20)
			}
		})
	}
}
