package tests

import (
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"testing"
	"time"
)

// openAIError is an error in the format of OpenAI's API.
func openAIError(status int, message string) reply {
	return reply{status: status, body: `{"error": {"message": "` + message + `", "type": "some_error"}}`}
}

func TestModel_AnswersQuestion(t *testing.T) {
	m := newMockModel(t, textReply("42"))
	wantAnswer(t, runWithConfig(t, m.config("")), "42\n")

	got := m.request(t, 0)
	if got.method != http.MethodPost || got.path != "/v1/chat/completions" {
		t.Errorf("request = %s %s, want POST /v1/chat/completions", got.method, got.path)
	}
	if value, ok := got.header["Authorization"]; ok {
		t.Errorf("Authorization = %q, want no header", value)
	}
	want := map[string]any{
		"model": "my-model",
		"messages": []any{
			map[string]any{"role": "system", "content": "You answer questions."},
			map[string]any{"role": "user", "content": "question"},
		},
	}
	if !reflect.DeepEqual(got.body, want) {
		t.Errorf("body = %v, want %v", got.body, want)
	}
}

func TestModel_KeepsLineBreakAtEnd(t *testing.T) {
	m := newMockModel(t, textReply("42\n"))
	wantAnswer(t, runWithConfig(t, m.config("")), "42\n")
}

func TestModel_TotalLine(t *testing.T) {
	m := newMockModel(t, textReply("42"))
	got := runWithConfig(t, m.config(""))
	want := regexp.MustCompile(`^total steps=1 input_tokens=10 output_tokens=5 seconds=\d+\.\d\d\n$`)
	if !want.MatchString(got.stderr) {
		t.Errorf("stderr = %q, want %s", got.stderr, want)
	}
}

// The tokens are only statistics, so a wrong count never costs us the answer.
func TestModel_WithoutUsage(t *testing.T) {
	for name, usage := range map[string]string{
		"missing":      ``,
		"null":         `, "usage": null`,
		"null counts":  `, "usage": {"prompt_tokens": null, "completion_tokens": null}`,
		"wrong counts": `, "usage": {"prompt_tokens": -1, "completion_tokens": "5"}`,
	} {
		t.Run(name, func(t *testing.T) {
			m := newMockModel(t, reply{body: `{"choices": [{"message": {"content": "42"}}]` + usage + `}`})
			got := runWithConfig(t, m.config(""))
			wantAnswer(t, got, "42\n")
			if !strings.Contains(got.stderr, "steps=1 input_tokens=0 output_tokens=0 ") {
				t.Errorf("stderr = %q, want 0 tokens", got.stderr)
			}
		})
	}
}

func TestModel_SlashAtEnd(t *testing.T) {
	m := newMockModel(t, textReply("42"))
	config := strings.Replace(m.config(""), "/v1\"", "/v1/\"", 1)
	wantAnswer(t, runWithConfig(t, config), "42\n")
	if got := m.request(t, 0).path; got != "/v1/chat/completions" {
		t.Errorf("path = %s, want /v1/chat/completions", got)
	}
}

// runWithKey runs the agent with this API key.
func runWithKey(t *testing.T, config, key string) result {
	t.Helper()
	env := []string{"LLM_API_KEY=" + key}
	return runAgentWith(t, "", env, "--config", writeConfig(t, config), "question")
}

func TestModel_APIKey(t *testing.T) {
	m := newMockModel(t, textReply("42"), textReply("42"), textReply("42"))
	wantAnswer(t, runWithKey(t, m.config(""), "sk-test"), "42\n")
	wantAnswer(t, runWithKey(t, m.config(""), ""), "42\n")
	wantAnswer(t, runWithKey(t, m.config(""), "sk test\t1"), "42\n")

	if got := m.request(t, 0).header.Get("Authorization"); got != "Bearer sk-test" {
		t.Errorf("Authorization = %q, want Bearer sk-test", got)
	}
	if got, ok := m.request(t, 1).header["Authorization"]; ok {
		t.Errorf("Authorization = %q, want no header for an empty key", got)
	}
	if got := m.request(t, 2).header.Get("Authorization"); got != "Bearer sk test\t1" {
		t.Errorf("Authorization = %q, want the key with its space and tab", got)
	}
}

func TestModel_InvalidAPIKey(t *testing.T) {
	for _, key := range []string{"sk-secret\n", "sk-secret\xff", "sk-secreté", "sk-secret\u0085"} {
		got := runWithKey(t, minimalConfig, key)
		wantUsageError(t, got, "LLM_API_KEY")
		if strings.Contains(got.stderr, "sk-secret") {
			t.Errorf("stderr = %q, want it without the key", got.stderr)
		}
	}
}

func TestModel_BaseURL(t *testing.T) {
	for _, url := range []string{
		"localhost:8000/v1",
		"ftp://h/v1",
		"http://",
		"http://user:sk-secret@h/v1",
		"http://sk-secret@h/v1",
		"http://h/v1?key=sk-secret",
		"http://h/v1#a",
	} {
		t.Run(url, func(t *testing.T) {
			config := strings.Replace(minimalConfig, "http://localhost:8000/v1", url, 1)
			got := runWithConfig(t, config)
			wantUsageError(t, got, "model.base_url")
			if strings.Contains(got.stderr, "sk-secret") {
				t.Errorf("stderr = %q, want it without the address", got.stderr)
			}
		})
	}
}

func TestModel_ErrorResponses(t *testing.T) {
	tests := []struct {
		name  string
		reply reply
		want  []string
	}{
		{"plain text", reply{status: 500, body: "out of memory\nsorry"}, []string{"500", "out of memory sorry"}},
		{"JSON", openAIError(401, "no such key"), []string{"401", "no such key"}},
		{"no text", reply{status: 503}, []string{"503"}},
		{"not JSON", reply{body: "<html>"}, []string{"model server"}},
		{"error with status 200", openAIError(200, "rate limit"), []string{"model server", "rate limit"}},
		{"no choices", reply{body: `{"choices": []}`}, []string{"model server", "choices"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m := newMockModel(t, tt.reply)
			got := runWithConfig(t, m.config("")+noRetries)
			wantTaskError(t, got, tt.want...)
			if strings.Contains(got.stderr, `"error"`) {
				t.Errorf("stderr = %q, want only the message from the JSON", got.stderr)
			}
		})
	}
}

func TestModel_LongErrorIsCut(t *testing.T) {
	// The agent reads only 64 KiB of an error, so the second one is complete, and the first one isn't.
	for _, answer := range []reply{
		{status: 500, body: strings.Repeat("é", 100_000)},
		openAIError(500, strings.Repeat("é", 20_000)),
	} {
		m := newMockModel(t, answer)
		got := runWithConfig(t, m.config("")+noRetries)
		wantTaskError(t, got, "500")
		if len(got.stderr) > 3000 {
			t.Errorf("stderr has %d bytes, want a short message", len(got.stderr))
		}
	}
}

// Some servers repeat the key in their error. The long text checks that a key at the cut is hidden too.
func TestModel_HidesAPIKeyInError(t *testing.T) {
	for _, before := range []string{"wrong key: ", strings.Repeat("x", 995)} {
		m := newMockModel(t, openAIError(401, before+"sk-test-1234567890 is wrong"))
		got := runWithKey(t, m.config(""), "sk-test-1234567890")
		wantTaskError(t, got, "401")
		if strings.Contains(got.stderr, "sk-t") {
			t.Errorf("stderr = %q, want it without the key", got.stderr)
		}
	}
}

// The key can be in an answer of any form, also one that looks successful.
func TestModel_HidesAPIKeyInAnyAnswer(t *testing.T) {
	const key = "ab/cd-1234567890"
	const hyphens = "ab-cd-1234567890"
	var escaped strings.Builder
	for _, c := range hyphens {
		fmt.Fprintf(&escaped, `\u%04x`, c)
	}
	// One level for the JSON of the answer. The agent adds it again when it shows the whole answer.
	nineTimes := `ab"cd-1234567890`
	for range 9 {
		nineTimes = strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(nineTimes)
	}
	for name, tt := range map[string]struct {
		key   string
		reply reply
	}{
		"escaped nine times, in JSON": {`ab"cd-1234567890`, reply{status: 401, body: `{"detail": "` + nineTimes + `"}`}},
		"backslash in the key":        {`\bcd-1234567890`, reply{status: 401, body: `wrong key \\bcd-1234567890`}},
		"status 200, wrong type":      {key, reply{body: `{"choices": "wrong key ` + key + `"}`}},
		"status 200, only text":       {key, reply{body: `"wrong key ` + key + `"`}},
		"escaped slash":               {key, reply{status: 401, body: `{"detail": "wrong key ab\/cd-1234567890"}`}},
		"quote in the key":            {`ab"cd-1234567890`, reply{status: 401, body: `{"detail": "wrong key ab\"cd-1234567890"}`}},
		"escaped, only text":          {`ab"/d-1234567890`, reply{status: 401, body: `wrong key ab\u0022\u002Fd-1234567890 and ab\"\/d-1234567890`}},
		"space after the key":         {key + " ", openAIError(401, "wrong key '"+key+"'")},
		"escaped letters and hyphens": {hyphens, reply{status: 401, body: `wrong key \u0061b\u002dc\u0064-1234567890`}},
		"everything escaped":          {hyphens, reply{status: 401, body: "wrong key " + escaped.String()}},
		"escaped twice":               {hyphens, reply{status: 401, body: `wrong key \\u0061b\\u002dcd-1234567890`}},
		"escaped twice, in JSON":      {hyphens, reply{status: 401, body: `{"detail": "wrong key \\u0061b\\u002dcd-1234567890"}`}},
		"escaped twice, all as codes": {hyphens, reply{status: 401, body: `wrong key \u005cu0061b\u005c\u0075002dcd-1234567890`}},
		"escaped three times":         {`ab"/d-1234567890`, reply{status: 401, body: `wrong key ab\\\\u0022\\\\u002Fd-1234567890 and ab\\\\\\\"\\\\/d-1234567890`}},
	} {
		t.Run(name, func(t *testing.T) {
			m := newMockModel(t, tt.reply)
			got := runWithKey(t, m.config(""), tt.key)
			wantTaskError(t, got, "[key]")
			for _, part := range []string{"d-1234567890", "1234567890", `\u00`, `\[key]`} {
				if strings.Contains(got.stderr, part) {
					t.Errorf("stderr = %q, want it without the key", got.stderr)
				}
			}
		})
	}
}

// Local servers often get a dummy such as "x". Hiding it would make every error unreadable.
func TestModel_ShortKeyIsNoSecret(t *testing.T) {
	m := newMockModel(t, openAIError(400, "maximum context exceeded"))
	wantTaskError(t, runWithKey(t, m.config(""), "x"), "maximum context exceeded")
}

func TestModel_ErrorStaysOneShortLine(t *testing.T) {
	m := newMockModel(t, openAIError(400, `a\u001b[2Jb`), reply{body: `{"choices": "` + strings.Repeat("x", 100_000) + `"}`})
	if got := runWithConfig(t, m.config("")); strings.Contains(got.stderr, "\x1b") {
		t.Errorf("stderr = %q, want no control characters", got.stderr)
	}
	if got := runWithConfig(t, m.config("")); len(got.stderr) > 3000 {
		t.Errorf("stderr has %d bytes, want a short message", len(got.stderr))
	}
}

func TestModel_Redirect(t *testing.T) {
	other := newMockModel(t) // Fails the test if it gets a request.
	m := newMockModel(t, reply{status: 302, header: map[string]string{"Location": other.url}})
	wantTaskError(t, runWithConfig(t, m.config("")), "302")
}

func TestModel_NotReachable(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	address := listener.Addr().String()
	_ = listener.Close()

	got := runWithConfig(t, strings.Replace(minimalConfig, "localhost:8000", address, 1)+noRetries)
	wantTaskError(t, got, "model server", "refused")
	if !strings.Contains(got.stderr, "total steps=0 ") {
		t.Errorf("stderr = %q, want 0 steps", got.stderr)
	}
}

// The server closes the connection while a tool runs, as many do with one that isn't used for a while. The agent has
// to open a new one. That is no failed request, so there is no warning.
func TestModel_ClosedConnection(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "x")
	createFile(t, path, "")
	// Going through the first line takes longer than the server waits before it closes the connection. The file needs
	// almost no space on the disk.
	const size = 1 << 30
	if err := os.Truncate(path, size); err != nil {
		t.Fatal(err)
	}
	file, err := os.OpenFile(path, os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := file.WriteAt([]byte("\nend"), size); err != nil {
		t.Fatal(err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}

	first := toolReply(toolCall{"a", "read_file", `{"path": "x", "offset": 2}`})
	first.close = true
	m := newMockModel(t, first, textReply("done"))
	got := runWithConfig(t, workspaceConfig(m, dir, "read_file"))
	wantAnswer(t, got, "done\n")
	if results := toolResults(t, m.request(t, 1)); len(results) != 1 || results[0].text != "end" {
		t.Errorf("results = %v, want the second line", results)
	}
	if texts := warnings(t, got); len(texts) > 0 {
		t.Errorf("warnings = %q, want none", texts)
	}
}

func TestModel_Timeout(t *testing.T) {
	t.Parallel()
	m := newMockModel(t, reply{delay: 5 * time.Second})
	wantTaskError(t, runWithConfig(t, m.config("")+"timeout_seconds = 1\n"), "timed out")
}

func TestModel_LargestTimeout(t *testing.T) {
	m := newMockModel(t, textReply("42"))
	got := runWithConfig(t, m.config("")+"timeout_seconds = 9223372036854775807\n")
	wantAnswer(t, got, "42\n")
}

func TestR04_EmptyAnswer(t *testing.T) {
	for name, content := range map[string]any{"null": nil, "empty": "", "whitespace": " \n"} {
		t.Run(name, func(t *testing.T) {
			m := newMockModel(t, answer("stop", content))
			wantTaskError(t, runWithConfig(t, m.config("")), "empty")
		})
	}
}

func TestR10_ContextFull(t *testing.T) {
	const message = "maximum context length is 8192 tokens"
	m := newMockModel(t, openAIError(400, message))
	wantTaskError(t, runWithConfig(t, m.config("")), "400", message)
}

// The limits for the text of an answer, and of an error.
const (
	maxAnswer = 16 << 20
	maxError  = 64 << 10
)

// largeReply adds spaces, or this text, to an answer until it has this size. Then the server hangs, so the agent ends in
// time only if it stops reading.
func largeReply(r reply, size int, fill string) reply {
	r.size, r.fill, r.hang = size, fill, 8*time.Second
	return r
}

// wantStopsReading checks that the agent didn't wait for a hanging server.
func wantStopsReading(t *testing.T, started time.Time) {
	t.Helper()
	if d := time.Since(started); d > 5*time.Second {
		t.Errorf("the agent took %v, want it to stop reading above the limit", d)
	}
}

// Without the last byte, the JSON is still complete. So an agent that cuts the answer would print it.
func TestR23_LargeAnswer(t *testing.T) {
	m := newMockModel(t, largeReply(textReply("42"), maxAnswer+1, " "))
	started := time.Now()
	got := runWithConfig(t, m.config(""))
	wantTaskError(t, got, "model server", "16 MiB")
	wantWarnings(t, got, 0)
	wantStopsReading(t, started)
}

// The last byte comes together with the end of the answer.
func TestR23_LargeAnswerAtOnce(t *testing.T) {
	large := textReply("42")
	large.size, large.close = maxAnswer+1, true
	m := newMockModel(t, large)
	wantTaskError(t, runWithConfig(t, m.config("")), "16 MiB")
}

func TestR23_LargestAnswer(t *testing.T) {
	largest := textReply("42")
	largest.size = maxAnswer
	m := newMockModel(t, largest)
	wantAnswer(t, runWithConfig(t, m.config("")), "42\n")
}

// The end of the limit is in the middle of the key. The agent shows nothing of the text, so also no part of the key.
func TestR23_LargeError(t *testing.T) {
	t.Parallel()
	const key = "ab-cd-1234567890"
	large := func(status int) reply {
		failed := largeReply(reply{status: status, body: "unwanted "}, maxError+1, key)
		failed.header = map[string]string{"Retry-After": "2"}
		return failed
	}
	withStatus200 := openAIError(200, "unwanted")
	withStatus200.size = maxError + 1
	for name, tt := range map[string]struct {
		replies []reply
		status  string
	}{
		"400":                  {[]reply{large(400)}, "400"},
		"429":                  {[]reply{large(429), large(429)}, "429"},
		"503":                  {[]reply{large(503), large(503)}, "503"},
		"status 200":           {[]reply{withStatus200}, "200"},
		"status 200, long":     {[]reply{openAIError(200, "unwanted "+strings.Repeat(key, 5000))}, "200"},
		"status 200, no error": {[]reply{{body: `{"choices": "unwanted ` + strings.Repeat(key, 5000) + `"}`}}, "200"},
		"status 200, deeper":   {[]reply{{body: `{"choices": ["unwanted ` + strings.Repeat(key, 5000) + `"]}`}}, "200"},
		"status 200, not JSON": {[]reply{{body: "unwanted " + strings.Repeat(key, 5000)}}, "200"},
		"status 200, empty":    {[]reply{{body: `{"choices": []}`, size: maxError + 1}}, "200"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			m := newMockModel(t, tt.replies...)
			started := time.Now()
			got := runWithKey(t, m.config("")+"max_retries = 1\n", key)
			wantTaskError(t, got, tt.status)
			wantWarnings(t, got, len(tt.replies)-1, tt.status)
			wantStopsReading(t, started)
			if len(tt.replies) > 1 {
				wantGap(t, m, 0, 2*time.Second, 4*time.Second)
			}
			for _, part := range []string{"unwanted", "ab-cd", "1234", "[key]"} {
				if strings.Contains(got.stderr, part) {
					t.Errorf("stderr = %q, want it without %q", got.stderr, part)
				}
			}
		})
	}
}

// The limit is for the whole answer. Showing a text can make it longer.
func TestR23_LargestErrorWithStatus200(t *testing.T) {
	for name, tt := range map[string]struct{ start, end, want string }{
		"error":      {`{"error": {"message": "no such model"}, "more": "`, `"}`, "no such model"},
		"wrong type": {`{"choices": "busy `, `"}`, "busy"},
	} {
		t.Run(name, func(t *testing.T) {
			body := tt.start + strings.Repeat("x", maxError-len(tt.start)-len(tt.end)) + tt.end
			m := newMockModel(t, reply{body: body})
			wantTaskError(t, runWithConfig(t, m.config("")), tt.want)
		})
	}
}

func TestR23_LargestError(t *testing.T) {
	largest := openAIError(400, "no such model")
	largest.size = maxError
	m := newMockModel(t, largest)
	wantTaskError(t, runWithConfig(t, m.config("")), "400", "no such model")
}

func TestR23_LimitsMemory(t *testing.T) {
	m := newMockModel(t, reply{status: 400, size: 200_000_000, fill: "x"})
	got := runWithConfig(t, m.config(""))
	wantTaskError(t, got, "400")
	if got.maxRSS == 0 || got.maxRSS > 100<<20 {
		t.Errorf("the agent used %d MiB, want less than 100", got.maxRSS>>20)
	}
}
