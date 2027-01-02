package tests

import (
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// reply is one prepared answer of the mock model server.
type reply struct {
	status int // 0 means 200
	body   string
	size   int    // If it is larger than the body, the server fills the rest with fill. Not together with close.
	fill   string // Only ASCII, because the end can cut it. Empty means a space, which JSON allows at the end.
	header map[string]string
	delay  time.Duration // Ends early if the client is gone.
	drop   bool          // Closes the connection without an answer.
	close  bool          // Closes the connection after the answer, without telling the agent.
	hang   time.Duration // Waits after the body before it ends the answer. Ends early if the client is gone.
}

// request is what the agent sent.
type request struct {
	method string
	path   string
	header http.Header
	body   map[string]any
	at     time.Time
}

// mockModel is a model server that returns prepared answers in order and records the requests.
type mockModel struct {
	url      string
	mu       sync.Mutex
	replies  []reply
	received []request
	halfSent atomic.Bool // A reply with hang has sent its status and body, and now waits.
}

// newMockModel starts a server for this test. The test fails if the agent sends more requests than
// there are replies, or fewer.
func newMockModel(t *testing.T, replies ...reply) *mockModel {
	t.Helper()
	for _, r := range replies {
		if r.close && r.size > 0 {
			t.Fatal("a reply with close can't have a size")
		}
	}
	m := &mockModel{replies: replies}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		m.serve(t, w, r)
	}))
	m.url = server.URL + "/v1"
	t.Cleanup(func() {
		server.Close()
		m.mu.Lock()
		defer m.mu.Unlock()
		if len(m.replies) > 0 {
			t.Errorf("the agent didn't ask for the last %d replies", len(m.replies))
		}
	})
	return m
}

func (m *mockModel) serve(t *testing.T, w http.ResponseWriter, r *http.Request) {
	got := request{method: r.Method, path: r.URL.RequestURI(), header: r.Header, at: time.Now()}
	text, err := io.ReadAll(r.Body)
	if err == nil {
		err = json.Unmarshal(text, &got.body)
	}
	if err != nil {
		t.Errorf("reading the request: %v", err)
	}

	m.mu.Lock()
	m.received = append(m.received, got)
	if len(m.replies) == 0 {
		m.mu.Unlock()
		t.Error("the agent sent more requests than expected")
		http.Error(w, "no reply left", http.StatusInternalServerError)
		return
	}
	next := m.replies[0]
	m.replies = m.replies[1:]
	m.mu.Unlock()

	select {
	case <-time.After(next.delay):
	case <-r.Context().Done():
		return
	}
	if next.drop {
		panic(http.ErrAbortHandler)
	}
	if next.close {
		sendAndClose(t, w, next.body)
		return
	}
	for name, value := range next.header {
		w.Header().Set(name, value)
	}
	if next.status != 0 {
		w.WriteHeader(next.status)
	}
	_, _ = io.WriteString(w, next.body)
	next.sendRest(w)
	if next.hang > 0 {
		_ = http.NewResponseController(w).Flush() // Otherwise, the agent wouldn't get the status before the end.
		m.halfSent.Store(true)
		select {
		case <-time.After(next.hang):
		case <-r.Context().Done():
		}
	}
}

// sendRest fills the answer up to its size. It sends parts, so that a large answer needs no memory here, and stops if the
// client is gone.
func (r reply) sendRest(w io.Writer) {
	fill := r.fill
	if fill == "" {
		fill = " "
	}
	part := strings.Repeat(fill, 1+(64<<10)/len(fill))
	for left := r.size - len(r.body); left > 0; left -= len(part) {
		if _, err := io.WriteString(w, part[:min(left, len(part))]); err != nil {
			return
		}
	}
}

// sendAndClose sends a complete answer and then closes the connection. The server of net/http would announce this
// with "Connection: close".
func sendAndClose(t *testing.T, w http.ResponseWriter, body string) {
	conn, _, err := http.NewResponseController(w).Hijack()
	if err != nil {
		t.Errorf("taking over the connection: %v", err)
		return
	}
	defer func() {
		// So that the agent has the answer and is already busy with the tool.
		time.Sleep(5 * time.Millisecond)
		_ = conn.Close()
	}()
	if _, err := fmt.Fprintf(conn, "HTTP/1.1 200 OK\r\nContent-Length: %d\r\n\r\n%s", len(body), body); err != nil {
		t.Errorf("sending the answer: %v", err)
	}
}

// request returns the request with this index. It stops the test if the agent didn't send it.
func (m *mockModel) request(t *testing.T, index int) request {
	t.Helper()
	m.mu.Lock()
	defer m.mu.Unlock()
	if index >= len(m.received) {
		t.Fatalf("got %d requests, want at least %d", len(m.received), index+1)
	}
	return m.received[index]
}

// count returns how many requests the agent sent.
func (m *mockModel) count() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.received)
}

// config returns settings that use this server. top has more settings for the top level.
func (m *mockModel) config(top string) string {
	return top + strings.Replace(minimalConfig, "http://localhost:8000/v1", m.url, 1)
}

// toolCall is one tool call of the model. args is plain text, so it can be broken JSON.
type toolCall struct{ id, name, args string }

// answer builds a reply in the format of the API. content can be nil.
func answer(finish string, content any, calls ...toolCall) reply {
	message := map[string]any{"role": "assistant", "content": content}
	if len(calls) > 0 {
		var list []any
		for _, call := range calls {
			list = append(list, map[string]any{
				"id":       call.id,
				"type":     "function",
				"function": map[string]any{"name": call.name, "arguments": call.args},
			})
		}
		message["tool_calls"] = list
	}
	body, err := json.Marshal(map[string]any{
		"id":      "chatcmpl-1",
		"object":  "chat.completion",
		"choices": []any{map[string]any{"index": 0, "message": message, "finish_reason": finish}},
		"usage":   map[string]any{"prompt_tokens": 10, "completion_tokens": 5, "total_tokens": 15},
	})
	if err != nil {
		panic(err) // Only possible with a mistake in this function.
	}
	return reply{body: string(body)}
}

// with adds fields to the message of an answer.
func (r reply) with(fields map[string]any) reply {
	var body map[string]any
	if err := json.Unmarshal([]byte(r.body), &body); err != nil {
		panic(err) // Only possible with a mistake in a test.
	}
	message := body["choices"].([]any)[0].(map[string]any)["message"].(map[string]any)
	maps.Copy(message, fields)
	r.body = args(body)
	return r
}

func textReply(text string) reply { return answer("stop", text) }

// totalLine is the format of the last line on stderr.
var totalLine = regexp.MustCompile(`^total steps=\d+ input_tokens=\d+ output_tokens=\d+ seconds=\d+\.\d\d$`)

// stderrLines returns the lines before the total line, and the total line.
func stderrLines(t *testing.T, got result) ([]string, string) {
	t.Helper()
	text, ended := strings.CutSuffix(got.stderr, "\n")
	lines := strings.Split(text, "\n")
	last := lines[len(lines)-1]
	if !ended || !totalLine.MatchString(last) {
		t.Errorf("stderr = %q, want the total line at the end", got.stderr)
	}
	return lines[:len(lines)-1], last
}

// warnings returns the warnings on stderr, without their prefix.
func warnings(t *testing.T, got result) []string {
	t.Helper()
	var texts []string
	for line := range strings.Lines(got.stderr) {
		if text, ok := strings.CutPrefix(line, "warning: "); ok {
			texts = append(texts, strings.TrimSuffix(text, "\n"))
		}
	}
	return texts
}

// wantAnswer checks that the agent printed exactly this to stdout.
func wantAnswer(t *testing.T, got result, stdout string) {
	t.Helper()
	if got.exitCode != 0 {
		t.Errorf("exit code = %d, want 0. stderr: %s", got.exitCode, got.stderr)
	}
	if got.stdout != stdout {
		t.Errorf("stdout = %q, want %q", got.stdout, stdout)
	}
	stderrLines(t, got)
}

// wantTaskError checks the result of a failed task: exit code 1, nothing on stdout, and an error line
// with all parts before the total line.
func wantTaskError(t *testing.T, got result, parts ...string) {
	t.Helper()
	if got.exitCode != 1 {
		t.Errorf("exit code = %d, want 1", got.exitCode)
	}
	if got.stdout != "" {
		t.Errorf("stdout = %q, want it empty", got.stdout)
	}
	lines, _ := stderrLines(t, got)
	if len(lines) == 0 || !strings.HasPrefix(lines[len(lines)-1], "error: ") {
		t.Fatalf("stderr = %q, want an error line before the total line", got.stderr)
	}
	for _, part := range parts {
		if !strings.Contains(lines[len(lines)-1], part) {
			t.Errorf("error line = %q, want it to contain %q", lines[len(lines)-1], part)
		}
	}
}

func toolReply(calls ...toolCall) reply { return answer("tool_calls", nil, calls...) }

// messages returns the messages in a request.
func (r request) messages(t *testing.T) []map[string]any {
	t.Helper()
	list, _ := r.body["messages"].([]any)
	var messages []map[string]any
	for _, item := range list {
		message, ok := item.(map[string]any)
		if !ok {
			t.Fatalf("messages = %v, want a list of objects", list)
		}
		messages = append(messages, message)
	}
	return messages
}

// toolResult is the result of one tool call, as the model gets it.
type toolResult struct{ id, text string }

// toolResults returns all tool results in a request, in the order of the messages.
func toolResults(t *testing.T, r request) []toolResult {
	t.Helper()
	var results []toolResult
	for _, message := range r.messages(t) {
		if message["role"] == "tool" {
			id, _ := message["tool_call_id"].(string)
			text, _ := message["content"].(string)
			results = append(results, toolResult{id, text})
		}
	}
	return results
}

// toolNames returns the names of the tools that a request offers.
func toolNames(t *testing.T, r request) []string {
	t.Helper()
	list, _ := r.body["tools"].([]any)
	var names []string
	for _, item := range list {
		tool, _ := item.(map[string]any)
		function, _ := tool["function"].(map[string]any)
		name, _ := function["name"].(string)
		if tool["type"] != "function" || name == "" || function["description"] == "" || function["parameters"] == nil {
			t.Errorf("tool = %v, want a complete function", item)
		}
		names = append(names, name)
	}
	return names
}

// args returns the arguments of a tool call as JSON.
func args(values map[string]any) string {
	text, err := json.Marshal(values)
	if err != nil {
		panic(err) // Only possible with a mistake in a test.
	}
	return string(text)
}

// workspaceConfig returns settings with this workspace and these allowed tools.
func workspaceConfig(m *mockModel, dir string, tools ...string) string {
	return m.config(fmt.Sprintf("workspace = %q\nallowed_tools = [\"%s\"]\n", dir, strings.Join(tools, `", "`)))
}

// callTool runs the agent with one tool call and returns the result that the model gets, and what the
// agent printed. top has more settings.
func callTool(t *testing.T, top, dir, tool, arguments string) (string, result) {
	t.Helper()
	m := newMockModel(t, toolReply(toolCall{"a", tool, arguments}), textReply("done"))
	got := runWithConfig(t, top+workspaceConfig(m, dir, tool))
	wantAnswer(t, got, "done\n")
	results := toolResults(t, m.request(t, 1))
	if len(results) != 1 || results[0].id != "a" {
		t.Fatalf("results = %v, want one with the ID a", results)
	}
	return results[0].text, got
}

// wantFailedCall checks a tool result that is an error.
func wantFailedCall(t *testing.T, text string, parts ...string) {
	t.Helper()
	if !strings.HasPrefix(text, "error: ") {
		t.Errorf("result = %q, want an error", text)
	}
	for _, part := range parts {
		if !strings.Contains(text, part) {
			t.Errorf("result = %q, want it to contain %q", text, part)
		}
	}
}
