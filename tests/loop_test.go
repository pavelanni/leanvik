package tests

import (
	"encoding/json"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"
	"unicode/utf8"
)

// write returns a call of write_file.
func write(id, path, content string) toolCall {
	return toolCall{id, "write_file", args(map[string]any{"path": path, "content": content})}
}

func TestR05_RunsAllToolCallsInOrder(t *testing.T) {
	dir := t.TempDir()
	calls := []toolCall{write("a", "x.txt", "first"), write("b", "x.txt", "second")}
	m := newMockModel(t, toolReply(calls...), textReply("done"))
	wantAnswer(t, runWithConfig(t, workspaceConfig(m, dir, "write_file")), "done\n")
	wantFile(t, filepath.Join(dir, "x.txt"), "second")

	messages := m.request(t, 1).messages(t)
	if len(messages) != 5 {
		t.Fatalf("messages = %v, want 5", messages)
	}
	wantCalls := []any{
		map[string]any{"id": "a", "type": "function", "function": map[string]any{"name": "write_file", "arguments": calls[0].args}},
		map[string]any{"id": "b", "type": "function", "function": map[string]any{"name": "write_file", "arguments": calls[1].args}},
	}
	if messages[2]["role"] != "assistant" || !reflect.DeepEqual(messages[2]["tool_calls"], wantCalls) {
		t.Errorf("message = %v, want the calls %v", messages[2], wantCalls)
	}
	for i, id := range []string{"a", "b"} {
		if got := messages[3+i]; got["role"] != "tool" || got["tool_call_id"] != id {
			t.Errorf("message = %v, want the result of %s", got, id)
		}
	}
}

func TestR05_SeveralSteps(t *testing.T) {
	dir := t.TempDir()
	m := newMockModel(t, toolReply(write("a", "x", "1")), toolReply(write("b", "y", "2")), textReply("done"))
	got := runWithConfig(t, workspaceConfig(m, dir, "write_file"))
	wantAnswer(t, got, "done\n")
	if !strings.Contains(got.stderr, "total steps=3 input_tokens=30 output_tokens=15 ") {
		t.Errorf("stderr = %q, want the totals of 3 steps", got.stderr)
	}

	before := m.request(t, 0).messages(t)
	for i, want := range []int{4, 6} {
		messages := m.request(t, i+1).messages(t)
		if len(messages) != want || !reflect.DeepEqual(messages[:len(before)], before) {
			t.Errorf("request %d has %v, want %d messages that start with %v", i+2, messages, want, before)
		}
		before = messages
	}
}

func TestR05_TextWithToolCall(t *testing.T) {
	dir := t.TempDir()
	m := newMockModel(t, answer("tool_calls", "Let me write.", write("a", "x", "1")), textReply("done"))
	wantAnswer(t, runWithConfig(t, workspaceConfig(m, dir, "write_file")), "done\n")
	wantFile(t, filepath.Join(dir, "x"), "1")
	if got := m.request(t, 1).messages(t)[2]["content"]; got != "Let me write." {
		t.Errorf("content = %v, want the text of the model", got)
	}
}

func TestR06_BadArguments(t *testing.T) {
	// want is in the error. If the arguments aren't an object, the history can't keep them, so the error
	// has them.
	tests := []struct{ name, args, want string }{
		{"broken JSON", `{"path": "x", "content": "abc`, `{"path": "x", "content": "abc`},
		{"list", `[]`, `[]`},
		{"list with the right values", `["x", "abc"]`, `["x", "abc"]`},
		{"empty", ``, ``},
		{"missing", `{"path": "x"}`, `content`},
		{"wrong type", `{"path": "x", "content": 5}`, `string`},
		{"unknown", `{"path": "x", "content": "abc", "mode": "append"}`, `mode`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m := newMockModel(t, toolReply(toolCall{"a", "write_file", tt.args}), textReply("done"))
			dir := t.TempDir()
			wantAnswer(t, runWithConfig(t, workspaceConfig(m, dir, "write_file")), "done\n")
			wantFailedCall(t, toolResults(t, m.request(t, 1))[0].text, "arguments", tt.want)
			wantNoFile(t, filepath.Join(dir, "x"))

			// Some servers parse the arguments in the history again, and refuse the request if they can't.
			calls, _ := m.request(t, 1).messages(t)[2]["tool_calls"].([]any)
			function := calls[0].(map[string]any)["function"].(map[string]any)
			var object map[string]any
			if err := json.Unmarshal([]byte(function["arguments"].(string)), &object); err != nil {
				t.Errorf("arguments in the history = %v, want a JSON object", function["arguments"])
			}
		})
	}
}

// Not every server follows the API exactly. None of this may end the task.
func TestR06_UnusualToolCalls(t *testing.T) {
	const good = `"{\"path\": \"x\", \"content\": \"1\"}"`
	tests := []struct {
		name, call string
		ok         bool
	}{
		{"arguments as an object", `{"id": "a", "type": "function", "function": {"name": "write_file", "arguments": {"path": "x", "content": "1"}}}`, true},
		{"no type", `{"id": "a", "type": null, "function": {"name": "write_file", "arguments": ` + good + `}}`, true},
		{"no ID", `{"function": {"name": "write_file", "arguments": ` + good + `}}`, true},
		{"null ID", `{"id": null, "function": {"name": "write_file", "arguments": ` + good + `}}`, true},
		{"empty ID", `{"id": "", "function": {"name": "write_file", "arguments": ` + good + `}}`, true},
		{"no arguments", `{"id": "a", "function": {"name": "write_file"}}`, false},
		{"null arguments", `{"id": "a", "function": {"name": "write_file", "arguments": null}}`, false},
		{"null name", `{"id": "a", "function": {"name": null, "arguments": "{}"}}`, false},
		{"no function", `{"id": "a"}`, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			body := `{"choices": [{"message": {"content": null, "tool_calls": [` + tt.call + `]}}]}`
			m := newMockModel(t, reply{body: body}, reply{body: body}, textReply("done"))
			dir := t.TempDir()
			wantAnswer(t, runWithConfig(t, workspaceConfig(m, dir, "write_file")), "done\n")

			results := toolResults(t, m.request(t, 2))
			if len(results) != 2 {
				t.Fatalf("results = %v, want 2", results)
			}
			if tt.ok {
				wantFile(t, filepath.Join(dir, "x"), "1")
			} else {
				wantFailedCall(t, results[0].text)
			}
			// The call in the history is complete, and its result has the same ID.
			calls, _ := m.request(t, 2).messages(t)[2]["tool_calls"].([]any)
			call, _ := calls[0].(map[string]any)
			function, _ := call["function"].(map[string]any)
			_, isText := function["arguments"].(string)
			if call["id"] != results[0].id || results[0].id == "" || call["type"] != "function" || !isText {
				t.Errorf("call = %v with the result %v, want a complete call", call, results[0])
			}
			if strings.Contains(tt.name, "ID") && results[0].id == results[1].id {
				t.Errorf("both calls have the ID %q, want different ones", results[0].id)
			}
		})
	}
}

func TestR06_UnknownTool(t *testing.T) {
	m := newMockModel(t, toolReply(toolCall{"a", "delete_file", "{}"}), textReply("done"))
	wantAnswer(t, runWithConfig(t, workspaceConfig(m, t.TempDir(), "write_file")), "done\n")
	wantFailedCall(t, toolResults(t, m.request(t, 1))[0].text, "delete_file", "write_file")
}

func TestR08_OnlyAllowedTools(t *testing.T) {
	dir := t.TempDir()
	m := newMockModel(t, toolReply(write("a", "x", "1")), textReply("done"))
	wantAnswer(t, runWithConfig(t, workspaceConfig(m, dir, "read_file")), "done\n")
	if got := toolNames(t, m.request(t, 0)); !reflect.DeepEqual(got, []string{"read_file"}) {
		t.Errorf("tools = %v, want only read_file", got)
	}
	wantFailedCall(t, toolResults(t, m.request(t, 1))[0].text, "write_file", "read_file")
	wantNoFile(t, filepath.Join(dir, "x"))
}

func TestR08_NoListNoTools(t *testing.T) {
	dir := t.TempDir()
	for name, top := range map[string]string{"no list": "", "empty list": "allowed_tools = []\n"} {
		t.Run(name, func(t *testing.T) {
			m := newMockModel(t, toolReply(write("a", "x", "1")), textReply("done"))
			config := "workspace = \"" + dir + "\"\n" + m.config(top)
			wantAnswer(t, runWithConfig(t, config), "done\n")
			if tools, ok := m.request(t, 0).body["tools"]; ok {
				t.Errorf("tools = %v, want no such key", tools)
			}
			wantFailedCall(t, toolResults(t, m.request(t, 1))[0].text, "write_file")
			wantNoFile(t, filepath.Join(dir, "x"))
		})
	}
}

func TestR08_SeveralTools(t *testing.T) {
	m := newMockModel(t, textReply("done"))
	wantAnswer(t, runWithConfig(t, workspaceConfig(m, t.TempDir(), "write_file", "read_file")), "done\n")
	got := toolNames(t, m.request(t, 0))
	slices.Sort(got)
	if !reflect.DeepEqual(got, []string{"read_file", "write_file"}) {
		t.Errorf("tools = %v, want read_file and write_file", got)
	}
}

func TestR10_MaxSteps(t *testing.T) {
	dir := t.TempDir()
	m := newMockModel(t, toolReply(write("a", "x", "1")), toolReply(write("b", "y", "2")))
	got := runWithConfig(t, "max_steps = 2\n"+workspaceConfig(m, dir, "write_file"))
	wantTaskError(t, got, "stopped after 2 steps")
	wantFile(t, filepath.Join(dir, "x"), "1")
	wantFile(t, filepath.Join(dir, "y"), "2")
}

func TestR10_AnswerInLastStep(t *testing.T) {
	m := newMockModel(t, textReply("42"))
	wantAnswer(t, runWithConfig(t, m.config("max_steps = 1\n")), "42\n")
}

// A cut-off answer can have a tool call that looks complete, so nothing of it runs.
func TestR02_CutOffToolCallDoesNotRun(t *testing.T) {
	dir := t.TempDir()
	m := newMockModel(t, answer("length", nil, write("a", "x", "1")))
	wantTaskError(t, runWithConfig(t, workspaceConfig(m, dir, "write_file")), "cut off")
	wantNoFile(t, filepath.Join(dir, "x"))
}

func TestLoop_StderrLines(t *testing.T) {
	bad := toolCall{"b", "write_file", "{"}
	m := newMockModel(t, toolReply(write("a", "x", "1"), bad), toolReply(write("c", "y", "2")), textReply("done"))
	got := runWithConfig(t, workspaceConfig(m, t.TempDir(), "write_file"))
	lines, _ := stderrLines(t, got)
	results := toolResults(t, m.request(t, 2))
	if len(lines) != 3 || len(results) != 3 {
		t.Fatalf("got the lines %q and %d results, want 3 of each", lines, len(results))
	}
	format := regexp.MustCompile(`^step=(\d+) tool=write_file seconds=\d+\.\d\d bytes=(\d+) status=(\w+)$`)
	for i, want := range [][]string{{"1", "ok"}, {"1", "error"}, {"2", "ok"}} {
		match := format.FindStringSubmatch(lines[i])
		if match == nil {
			t.Errorf("line = %q, want %s", lines[i], format)
			continue
		}
		size, _ := json.Marshal(len(results[i].text))
		if match[1] != want[0] || match[2] != string(size) || match[3] != want[1] {
			t.Errorf("line = %q, want step %s, %s bytes, status %s", lines[i], want[0], size, want[1])
		}
	}
}

func TestLoop_ToolNameStaysOneLine(t *testing.T) {
	tests := []struct{ name, tool, want string }{
		{"line break", "a\nerror: b", "a?error:?b"},
		{"empty", "", "?"},
		{"long", strings.Repeat("é", 200), strings.Repeat("?", 100)},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m := newMockModel(t, toolReply(toolCall{"a", tt.tool, "{}"}), textReply("done"))
			lines, _ := stderrLines(t, runWithConfig(t, m.config("")))
			if len(lines) != 1 || !strings.Contains(lines[0], " tool="+tt.want+" seconds=") {
				t.Errorf("lines = %q, want one with tool=%s", lines, tt.want)
			}
		})
	}
}

func TestR09_LargeError(t *testing.T) {
	m := newMockModel(t, toolReply(toolCall{"a", strings.Repeat("é", 1000), "{}"}), textReply("done"))
	wantAnswer(t, runWithConfig(t, m.config("max_result_bytes = 256\n")), "done\n")
	got := toolResults(t, m.request(t, 1))[0].text
	wantFailedCall(t, got)
	// The agent sends JSON, so the mock would show a broken character as U+FFFD.
	if len(got) > 256 || len(got) < 250 || !strings.HasSuffix(got, "é\n[truncated]") || strings.ContainsRune(got, utf8.RuneError) {
		t.Errorf("result = %q with %d bytes, want about 256 with a marker", got, len(got))
	}
}
