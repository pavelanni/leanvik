package tests

import (
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
)

// noRetries goes to the end of the settings, where the table [model] is.
const noRetries = "max_retries = 0\n"

// wantWarnings checks the number of warnings, and that each one has all parts.
func wantWarnings(t *testing.T, got result, count int, parts ...string) {
	t.Helper()
	texts := warnings(t, got)
	if len(texts) != count {
		t.Errorf("got %d warnings, want %d. stderr: %s", len(texts), count, got.stderr)
	}
	for _, text := range texts {
		for _, part := range parts {
			if !strings.Contains(text, part) {
				t.Errorf("warning = %q, want it to contain %q", text, part)
			}
		}
	}
}

// wantGap checks the time between two requests, starting with the one with this index.
func wantGap(t *testing.T, m *mockModel, index int, least, most time.Duration) {
	t.Helper()
	gap := m.request(t, index+1).at.Sub(m.request(t, index).at)
	if gap < least || gap > most {
		t.Errorf("request %d came after %v, want %v to %v", index+2, gap, least, most)
	}
}

func TestR01_RetriesTemporaryFailures(t *testing.T) {
	t.Parallel()
	for name, tt := range map[string]struct {
		reply reply
		want  string
	}{
		"too many requests": {openAIError(429, "slow down"), "slow down"},
		"server error":      {openAIError(500, "sorry"), "500"},
		"not available":     {reply{status: 503}, "503"},
		"no answer":         {reply{drop: true}, "model server"},
		"half an answer":    {reply{header: map[string]string{"Content-Length": "100"}, body: "{"}, "model server"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			m := newMockModel(t, tt.reply, textReply("42"))
			got := runWithConfig(t, m.config(""))
			wantAnswer(t, got, "42\n")
			wantWarnings(t, got, 1, "model server", tt.want)
			if !strings.Contains(got.stderr, "total steps=1 ") {
				t.Errorf("stderr = %q, want 1 step", got.stderr)
			}
			if first, second := m.request(t, 0).body, m.request(t, 1).body; !reflect.DeepEqual(first, second) {
				t.Errorf("second request = %v, want the same as the first: %v", second, first)
			}
		})
	}
}

func TestR01_WaitsLonger(t *testing.T) {
	t.Parallel()
	failed := reply{status: 503}
	m := newMockModel(t, failed, failed, failed, textReply("42"))
	got := runWithConfig(t, m.config(""))
	wantAnswer(t, got, "42\n")
	wantWarnings(t, got, 3)
	wantGap(t, m, 0, 1*time.Second, 2*time.Second)
	wantGap(t, m, 1, 2*time.Second, 3*time.Second)
	wantGap(t, m, 2, 4*time.Second, 5*time.Second)
}

func TestR01_CountsRetriesPerStep(t *testing.T) {
	t.Parallel()
	failed := reply{status: 503}
	m := newMockModel(t, failed, toolReply(toolCall{"a", "unknown", "{}"}), failed, textReply("42"))
	got := runWithConfig(t, m.config("")+"max_retries = 1\n")
	wantAnswer(t, got, "42\n")
	wantGap(t, m, 2, 1*time.Second, 2*time.Second)
}

func TestR01_RetryAfter(t *testing.T) {
	t.Parallel()
	later := time.Now().Add(time.Hour).UTC().Format(http.TimeFormat)
	for name, tt := range map[string]struct {
		header      string
		least, most time.Duration
	}{
		"longer":           {"3", 3 * time.Second, 4 * time.Second},
		"shorter":          {"0", 1 * time.Second, 2 * time.Second},
		"date":             {later, 1 * time.Second, 2 * time.Second},
		"nonsense":         {"-5 soon", 1 * time.Second, 2 * time.Second},
		"spaces around it": {" 3 ", 3 * time.Second, 4 * time.Second},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			m := newMockModel(t, reply{status: 429, header: map[string]string{"Retry-After": tt.header}}, textReply("42"))
			wantAnswer(t, runWithConfig(t, m.config("")), "42\n")
			wantGap(t, m, 0, tt.least, tt.most)
		})
	}
}

func TestR01_RetryAfterTooLong(t *testing.T) {
	for _, seconds := range []string{"121", "99999999999999999999999"} {
		m := newMockModel(t, reply{status: 429, header: map[string]string{"Retry-After": seconds}})
		started := time.Now()
		got := runWithConfig(t, m.config(""))
		wantTaskError(t, got, "429", "120 seconds")
		wantWarnings(t, got, 0)
		if d := time.Since(started); d > time.Second {
			t.Errorf("the agent took %v, want it to stop at once", d)
		}
	}
}

// The connection breaks in the middle of the error. Its status and header are already there, so they count.
func TestR01_BrokenError(t *testing.T) {
	t.Parallel()
	broken := func(status int, retryAfter string) reply {
		return reply{status: status, body: "{", header: map[string]string{"Content-Length": "100", "Retry-After": retryAfter}}
	}
	t.Run("wait", func(t *testing.T) {
		t.Parallel()
		m := newMockModel(t, broken(429, "3"), textReply("42"))
		got := runWithConfig(t, m.config(""))
		wantAnswer(t, got, "42\n")
		wantWarnings(t, got, 1, "429")
		wantGap(t, m, 0, 3*time.Second, 4*time.Second)
	})
	for name, failed := range map[string]reply{"429": broken(429, "121"), "401": broken(401, "1")} {
		t.Run(name, func(t *testing.T) {
			got := runWithConfig(t, newMockModel(t, failed).config(""))
			wantTaskError(t, got, name)
			wantWarnings(t, got, 0)
		})
	}
}

func TestR01_StopsAfterLastRetry(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct{ setting, stderr string }{
		{noRetries, "total steps=0 "},
		{"max_retries = 1\n", "trying again in 1 second"},
	} {
		t.Run(tt.setting, func(t *testing.T) {
			t.Parallel()
			count := strings.Count(tt.setting, "1")
			replies := []reply{{status: 503}, {status: 503}}
			m := newMockModel(t, replies[:count+1]...)
			got := runWithConfig(t, m.config("")+tt.setting)
			wantTaskError(t, got, "503")
			wantWarnings(t, got, count)
			if !strings.Contains(got.stderr, tt.stderr) {
				t.Errorf("stderr = %q, want it to contain %q", got.stderr, tt.stderr)
			}
		})
	}
}

// The mock server fails the test if there is a second request.
func TestR01_PermanentFailures(t *testing.T) {
	for name, failed := range map[string]reply{
		"bad request": openAIError(400, "no"),
		"wrong key":   openAIError(401, "no"),
		"not found":   openAIError(404, "no"),
		"redirect":    {status: 302, header: map[string]string{"Location": "/v2"}},
		"not JSON":    {body: "<html>"},
	} {
		t.Run(name, func(t *testing.T) {
			got := runWithConfig(t, newMockModel(t, failed).config(""))
			wantTaskError(t, got, "model server")
			wantWarnings(t, got, 0)
		})
	}
}

func TestR01_NoRetryAfterSending(t *testing.T) {
	t.Parallel()
	m := newMockModel(t, reply{delay: 5 * time.Second})
	got := runWithConfig(t, m.config("")+"timeout_seconds = 1\n")
	wantTaskError(t, got, "timed out")
	wantWarnings(t, got, 0)
}

// The status is there, but the text of the error never ends. The request was sent and then timed out, so the
// status doesn't matter: another attempt could take just as long.
func TestR01_NoRetryIfBodyHangs(t *testing.T) {
	t.Parallel()
	for name, status := range map[string]int{"429": 429, "503": 503} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			m := newMockModel(t, reply{status: status, body: "{", hang: 5 * time.Second})
			got := runWithConfig(t, m.config("")+"timeout_seconds = 1\n")
			wantTaskError(t, got, name, "timed out")
			wantWarnings(t, got, 0)
		})
	}
}

// The same certificate would be refused again.
func TestR01_RefusedCertificate(t *testing.T) {
	t.Parallel()
	server := httptest.NewUnstartedServer(http.NotFoundHandler())
	server.Config.ErrorLog = log.New(io.Discard, "", 0) // The server also complains about the refused connection.
	server.StartTLS()
	t.Cleanup(server.Close)

	got := runWithConfig(t, strings.Replace(minimalConfig, "http://localhost:8000", server.URL, 1))
	wantTaskError(t, got, "model server", "certificate")
	wantWarnings(t, got, 0)
}

// The server accepts connections, but never answers the start of TLS. So the agent isn't connected yet.
func TestR01_RetriesTimeoutWhileConnecting(t *testing.T) {
	t.Parallel()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	var accepted atomic.Int32
	go func() {
		for {
			connection, err := listener.Accept()
			if err != nil {
				return
			}
			accepted.Add(1)
			t.Cleanup(func() { _ = connection.Close() })
		}
	}()
	t.Cleanup(func() { _ = listener.Close() })

	config := strings.Replace(minimalConfig, "http://localhost:8000", "https://"+listener.Addr().String(), 1)
	got := runWithConfig(t, config+"timeout_seconds = 1\nmax_retries = 1\n")
	wantTaskError(t, got, "timed out")
	wantWarnings(t, got, 1)
	if n := accepted.Load(); n != 2 {
		t.Errorf("got %d connections, want 2", n)
	}
}

func TestR01_WarningHidesAPIKey(t *testing.T) {
	t.Parallel()
	const key = "sk-test-1234567890"
	m := newMockModel(t, openAIError(503, "no place for "+key+"\nsorry"), textReply("42"))
	got := runWithKey(t, m.config(""), key)
	wantAnswer(t, got, "42\n")
	wantWarnings(t, got, 1, "[key] sorry")
	if strings.Contains(got.stderr, key) {
		t.Errorf("stderr = %q, want it without the key", got.stderr)
	}
}

func TestR12_SignalDuringWait(t *testing.T) {
	t.Parallel()
	m := newMockModel(t, reply{status: 503, header: map[string]string{"Retry-After": "60"}})
	signalAgent(t, m.config(""), syscall.SIGTERM, "SIGTERM", func() bool {
		if m.count() == 0 {
			return false
		}
		time.Sleep(300 * time.Millisecond) // Until the agent has the answer and waits.
		return true
	})
}
