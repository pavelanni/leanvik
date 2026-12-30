package tests

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"
)

// reply is one prepared answer of the mock model server.
type reply struct {
	status int // 0 means 200
	body   string
	header map[string]string
	delay  time.Duration // Ends early if the client is gone.
}

// request is what the agent sent.
type request struct {
	method string
	path   string
	header http.Header
	body   map[string]any
}

// mockModel is a model server that returns prepared answers in order and records the requests.
type mockModel struct {
	url      string
	mu       sync.Mutex
	replies  []reply
	received []request
}

// newMockModel starts a server for this test. The test fails if the agent sends more requests than
// there are replies, or fewer.
func newMockModel(t *testing.T, replies ...reply) *mockModel {
	t.Helper()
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
	got := request{method: r.Method, path: r.URL.RequestURI(), header: r.Header}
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
	for name, value := range next.header {
		w.Header().Set(name, value)
	}
	if next.status != 0 {
		w.WriteHeader(next.status)
	}
	_, _ = io.WriteString(w, next.body)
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
