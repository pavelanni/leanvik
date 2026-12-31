package tests

import (
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// rolesAndTexts returns the last messages of a request, each as "role: content".
func rolesAndTexts(t *testing.T, r request, count int) []string {
	t.Helper()
	messages := r.messages(t)
	if len(messages) < count {
		t.Fatalf("got %d messages, want at least %d", len(messages), count)
	}
	var texts []string
	for _, message := range messages[len(messages)-count:] {
		role, _ := message["role"].(string)
		content, _ := message["content"].(string)
		texts = append(texts, role+": "+content)
	}
	return texts
}

func TestR02_ContinuesText(t *testing.T) {
	m := newMockModel(t, answer("length", "The answer "), answer("length", "is 4"), textReply("2"))
	got := runWithConfig(t, m.config(""))
	wantAnswer(t, got, "The answer is 42\n")
	if !strings.Contains(got.stderr, "total steps=3 input_tokens=30 output_tokens=15 ") {
		t.Errorf("stderr = %q, want 3 steps and their tokens", got.stderr)
	}

	texts := rolesAndTexts(t, m.request(t, 2), 5)
	for _, index := range []int{2, 4} {
		if !strings.HasPrefix(texts[index], "user: ") || !strings.Contains(texts[index], "ontinue") {
			t.Errorf("message = %q, want a request to continue", texts[index])
		}
	}
	want := []string{"user: question", "assistant: The answer ", texts[2], "assistant: is 4", texts[4]}
	if !reflect.DeepEqual(texts, want) {
		t.Errorf("messages = %q, want %q", texts, want)
	}
}

// The model can stop here although a part of the answer is still missing. So the first part alone isn't a
// result.
func TestR04_EmptyEndOfCutOffText(t *testing.T) {
	for name, content := range map[string]any{"null": nil, "empty": "", "whitespace": " \n"} {
		t.Run(name, func(t *testing.T) {
			m := newMockModel(t, answer("length", "The answer"), answer("stop", content))
			wantTaskError(t, runWithConfig(t, m.config("")), "empty")
		})
	}
}

func TestR02_NoText(t *testing.T) {
	for name, replies := range map[string][]reply{
		"null":           {answer("length", nil)},
		"empty":          {answer("length", "")},
		"whitespace":     {answer("length", " \n")},
		"only reasoning": {answer("length", nil).with(map[string]any{"reasoning_content": "Let me think"})},
		"later":          {answer("length", "The"), answer("length", "")},
	} {
		t.Run(name, func(t *testing.T) {
			m := newMockModel(t, replies...)
			wantTaskError(t, runWithConfig(t, m.config("")), "output limit")
		})
	}
}

// Even a call that looks complete doesn't run. The model could have planned more of it.
func TestR02_CutOffToolCalls(t *testing.T) {
	dir := t.TempDir()
	cut := answer("length", "I write", write("a", "x", "1"), toolCall{"b", "write_file", `{"path": "y", "con`})
	m := newMockModel(t, cut, textReply("done"))
	got := runWithConfig(t, workspaceConfig(m, dir, "write_file"))
	wantAnswer(t, got, "done\n")
	wantNoFile(t, filepath.Join(dir, "x"))
	wantNoFile(t, filepath.Join(dir, "y"))

	results := toolResults(t, m.request(t, 1))
	if len(results) != 2 || results[0].id != "a" || results[1].id != "b" {
		t.Fatalf("results = %v, want one for a and one for b", results)
	}
	for _, r := range results {
		wantFailedCall(t, r.text, "cut off")
	}
	if n := strings.Count(got.stderr, "step=1 tool=write_file "); n != 2 || strings.Contains(got.stderr, "status=ok") {
		t.Errorf("stderr = %q, want two lines with status=error", got.stderr)
	}

	message := m.request(t, 1).messages(t)[2]
	calls, _ := message["tool_calls"].([]any)
	if message["content"] != "I write" || len(calls) != 2 {
		t.Fatalf("message = %v, want the text and both calls", message)
	}
	function, _ := calls[1].(map[string]any)["function"].(map[string]any)
	if function["arguments"] != "{}" {
		t.Errorf("arguments = %v, want {} in place of the broken ones", function["arguments"])
	}
}

func TestR02_TextThenToolCall(t *testing.T) {
	m := newMockModel(t, answer("length", "Let me "), toolReply(toolCall{"a", "unknown", "{}"}), textReply("42"))
	wantAnswer(t, runWithConfig(t, m.config("")), "42\n")
}

func TestR02_CountsAsStep(t *testing.T) {
	m := newMockModel(t, answer("length", "The answer"))
	wantTaskError(t, runWithConfig(t, m.config("max_steps = 1\n")), "stopped after 1 steps")
}

func TestModel_ContentFilter(t *testing.T) {
	for name, replies := range map[string][]reply{
		"text":      {answer("content_filter", "The answer")},
		"no text":   {answer("content_filter", nil)},
		"tool call": {answer("content_filter", nil, write("a", "x", "1"))},
		"later":     {answer("length", "The"), answer("content_filter", " answer")},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			m := newMockModel(t, replies...)
			wantTaskError(t, runWithConfig(t, workspaceConfig(m, dir, "write_file")), "content filter")
			wantNoFile(t, filepath.Join(dir, "x"))
		})
	}
}

// wantReasoning checks the fields for reasoning in the first answer, as a request sends it back.
func wantReasoning(t *testing.T, r request, want map[string]any) {
	t.Helper()
	got := map[string]any{}
	for name, value := range r.messages(t)[2] {
		if strings.HasPrefix(name, "reasoning") {
			got[name] = value
		}
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("reasoning = %v, want %v", got, want)
	}
}

func TestR03_ReturnsReasoning(t *testing.T) {
	details := []any{map[string]any{"type": "reasoning.text", "text": "Hm", "signature": "abc"}}
	for name, fields := range map[string]map[string]any{
		"reasoning_content": {"reasoning_content": "Let me think"},
		"reasoning":         {"reasoning": "Let me think"},
		"several":           {"reasoning": "Hm", "reasoning_details": details},
		"none":              {},
	} {
		t.Run(name, func(t *testing.T) {
			call := toolReply(toolCall{"a", "unknown", "{}"}).with(fields)
			m := newMockModel(t, call, textReply("42").with(fields))
			got := runWithConfig(t, m.config(""))
			wantAnswer(t, got, "42\n")
			wantReasoning(t, m.request(t, 1), fields)
		})
	}
}

func TestR03_LeavesOutNull(t *testing.T) {
	call := toolReply(toolCall{"a", "unknown", "{}"}).with(map[string]any{"reasoning_content": nil})
	m := newMockModel(t, call, textReply("42"))
	wantAnswer(t, runWithConfig(t, m.config("")), "42\n")
	wantReasoning(t, m.request(t, 1), map[string]any{})
}

func TestR03_CutOffText(t *testing.T) {
	fields := map[string]any{"reasoning_content": "Let me think"}
	m := newMockModel(t, answer("length", "4").with(fields), textReply("2"))
	wantAnswer(t, runWithConfig(t, m.config("")), "42\n")
	wantReasoning(t, m.request(t, 1), fields)
}

// write_file replaces a file, so only exec can add to one.
func TestR02_HintForLargeFiles(t *testing.T) {
	for tools, want := range map[string]bool{"write_file": false, "write_file exec": true} {
		m := newMockModel(t, answer("length", nil, write("a", "x", "1")), textReply("done"))
		wantAnswer(t, runWithConfig(t, workspaceConfig(m, t.TempDir(), strings.Fields(tools)...)), "done\n")
		text := toolResults(t, m.request(t, 1))[0].text
		if strings.Contains(text, "add the rest") != want {
			t.Errorf("%s: result = %q, want a hint: %v", tools, text, want)
		}
	}
}

// With a real model, a text that was cut at the end of a line lost the line break. A hint fixes that, but it
// doubles a break that is already there.
func TestR02_HintForLineBreaks(t *testing.T) {
	for text, want := range map[string]bool{"one": true, "one\t": true, "one\n": false, "one ": false} {
		m := newMockModel(t, answer("length", text), textReply("two"))
		wantAnswer(t, runWithConfig(t, m.config("")), text+"two\n")
		request := rolesAndTexts(t, m.request(t, 1), 1)[0]
		if strings.Contains(request, "line break") != want {
			t.Errorf("after %q: message = %q, want a hint about line breaks: %v", text, request, want)
		}
	}
}
