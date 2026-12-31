package check

import (
	"crypto/tls"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

var tomorrow = time.Now().Add(24 * time.Hour)

// startMock starts mock_llm.py and returns its port.
func startMock(t *testing.T, args ...string) int {
	t.Helper()
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := listener.Addr().(*net.TCPAddr).Port
	_ = listener.Close()
	args = append([]string{mockLLM, "--port", strconv.Itoa(port), "--delay", "0", "--rate", "0"}, args...)
	cmd := exec.Command("python3", args...)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })
	for range 100 {
		conn, err := net.DialTimeout("tcp4", fmt.Sprintf("127.0.0.1:%d", port), time.Second)
		if err == nil {
			_ = conn.Close()
			return port
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatal("mock_llm.py didn't start")
	return 0
}

type request struct {
	header http.Header
	body   string
}

// fake is a model server with prepared answers.
type fake struct {
	*httptest.Server
	mu       sync.Mutex
	requests []request
}

func (f *fake) seen() []request {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.requests
}

// newFake returns a server that isn't started. It gives the answers in order, then repeats the last one.
func newFake(t *testing.T, status int, answers ...string) *fake {
	f := &fake{}
	f.Server = httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		f.mu.Lock()
		answer := answers[min(len(f.requests), len(answers)-1)]
		f.requests = append(f.requests, request{r.Header, string(body)})
		f.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = io.WriteString(w, answer)
	}))
	t.Cleanup(f.Close)
	return f
}

func model(t *testing.T, env []string, tlsLayer, base string, timeout int) result {
	t.Helper()
	return run(t, env, "model", tlsLayer, base+"/v1/chat/completions", strconv.Itoa(timeout))
}

func wantDone(t *testing.T, r result) {
	t.Helper()
	lines := strings.Split(r.stdout, "\n")
	if r.code != 0 || r.stderr != "" || len(lines) != 4 ||
		lines[0] != `call read_file {"path": "/data/contracts/a.txt"}` ||
		!strings.HasPrefix(lines[1], `call write_file {"path": "/data/out/a.json", "content": `) || lines[2] != "text DONE" {
		t.Errorf("code %d, stdout %q, stderr %q", r.code, r.stdout, r.stderr)
	}
}

// privateIP is an own address of this computer that isn't 127.0.0.1.
func privateIP(t *testing.T) string {
	t.Helper()
	addrs, err := net.InterfaceAddrs()
	if err != nil {
		t.Fatal(err)
	}
	for _, addr := range addrs {
		if n, ok := addr.(*net.IPNet); ok && n.IP.To4() != nil && n.IP.IsPrivate() {
			return n.IP.String()
		}
	}
	t.Fatal("no private IPv4 address")
	return ""
}

func eachTLS(t *testing.T, test func(t *testing.T, layer string)) {
	for _, layer := range []string{"unaudited", "awslc"} {
		t.Run(layer, func(t *testing.T) {
			t.Parallel()
			test(t, layer)
		})
	}
}

func TestModel_HTTP(t *testing.T) {
	t.Parallel()
	wantDone(t, model(t, nil, "unaudited", fmt.Sprintf("http://127.0.0.1:%d", startMock(t)), 5000))
}

func TestModel_PrivateAddress(t *testing.T) {
	t.Parallel()
	wantDone(t, model(t, nil, "unaudited", fmt.Sprintf("http://%s:%d", privateIP(t), startMock(t)), 5000))
}

// Without our two settings, Blood's client refuses the request before it connects.
func TestModel_DefaultSettings(t *testing.T) {
	t.Parallel()
	server := newFake(t, 200, answer("DONE"))
	server.Start()
	port := server.URL[strings.LastIndex(server.URL, ":")+1:]
	for url, want := range map[string]string{
		server.URL: "Insecure", "https://" + privateIP(t) + ":" + port: "PrivateAddress",
	} {
		r := model(t, nil, "default-settings", url, 5000)
		wantError(t, r, 1, "request: ")
		if !strings.Contains(r.stderr, want) {
			t.Errorf("%s: stderr %q, want %s", url, r.stderr, want)
		}
	}
	if n := len(server.seen()); n != 0 {
		t.Errorf("the server got %d requests", n)
	}
}

func TestModel_HTTPS(t *testing.T) {
	needsContainer(t)
	t.Parallel()
	eachTLS(t, func(t *testing.T, layer string) {
		cert, key := trusted.issue(t, "127.0.0.1", tomorrow)
		port := startMock(t, "--https", cert, key)
		wantDone(t, model(t, nil, layer, fmt.Sprintf("https://127.0.0.1:%d", port), 5000))
	})
}

func TestModel_BadCertificates(t *testing.T) {
	needsContainer(t)
	t.Parallel()
	unknown, err := newAuthority()
	if err != nil {
		t.Fatal(err)
	}
	for name, pair := range map[string]tls.Certificate{
		"unknown CA": unknown.pair(t, "127.0.0.1", tomorrow),
		"wrong name": trusted.pair(t, "127.0.0.2", tomorrow),
		"expired":    trusted.pair(t, "127.0.0.1", time.Now().Add(-24*time.Hour)),
	} {
		t.Run(name, func(t *testing.T) {
			eachTLS(t, func(t *testing.T, layer string) {
				server := newFake(t, 200, answer("DONE"))
				server.TLS = &tls.Config{Certificates: []tls.Certificate{pair}}
				server.StartTLS()
				wantError(t, model(t, nil, layer, server.URL, 5000), 1, "tls: ")
				if n := len(server.seen()); n != 0 {
					t.Errorf("the server got %d requests", n)
				}
			})
		})
	}
}

func TestModel_OnlyTLS12(t *testing.T) {
	needsContainer(t)
	t.Parallel()
	eachTLS(t, func(t *testing.T, layer string) {
		server := newFake(t, 200, answer("DONE"))
		server.TLS = &tls.Config{
			Certificates: []tls.Certificate{trusted.pair(t, "127.0.0.1", tomorrow)}, MaxVersion: tls.VersionTLS12,
		}
		server.StartTLS()
		r := model(t, nil, layer, server.URL, 10000)
		wantError(t, r, 1, "tls: ")
		if r.took > 5*time.Second {
			t.Errorf("took %v", r.took)
		}
	})
}

func TestModel_Refused(t *testing.T) {
	t.Parallel()
	server := newFake(t, 200, "")
	server.Start()
	server.Close()
	wantError(t, model(t, nil, "unaudited", server.URL, 5000), 1, "connect: ")
}

func TestModel_ConnectTimeout(t *testing.T) {
	t.Parallel()
	fd, err := syscall.Socket(syscall.AF_INET, syscall.SOCK_STREAM, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = syscall.Close(fd) })
	if err := syscall.Bind(fd, &syscall.SockaddrInet4{Addr: [4]byte{127, 0, 0, 1}}); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Listen(fd, 0); err != nil {
		t.Fatal(err)
	}
	name, err := syscall.Getsockname(fd)
	if err != nil {
		t.Fatal(err)
	}
	address := fmt.Sprintf("127.0.0.1:%d", name.(*syscall.SockaddrInet4).Port)
	// Nobody accepts, so the queue fills up, and later connections get no answer.
	full := false
	for range 200 {
		conn, err := net.DialTimeout("tcp4", address, 200*time.Millisecond)
		if err != nil {
			full = true
			break
		}
		t.Cleanup(func() { _ = conn.Close() })
	}
	if !full {
		t.Fatal("the queue didn't fill up")
	}
	r := model(t, nil, "unaudited", "http://"+address, 1000)
	wantError(t, r, 1, "connect-timeout: ")
	if r.took > 3*time.Second {
		t.Errorf("took %v", r.took)
	}
}

func TestModel_AnswerTimeout(t *testing.T) {
	t.Parallel()
	var requests sync.Map
	release := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		_, _ = io.ReadAll(r.Body)
		requests.Store(r.RemoteAddr, true)
		<-release
	}))
	t.Cleanup(server.Close)
	t.Cleanup(func() { close(release) })
	r := model(t, nil, "unaudited", server.URL, 1000)
	wantError(t, r, 1, "request-timeout: ")
	count := 0
	requests.Range(func(any, any) bool { count++; return true })
	if count != 1 || r.took > 3*time.Second {
		t.Errorf("%d requests in %v, want 1 in less than 3s", count, r.took)
	}
}

func TestModel_BrokenAnswer(t *testing.T) {
	t.Parallel()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.ReadAll(r.Body)
		conn, buffer, err := w.(http.Hijacker).Hijack()
		if err != nil {
			t.Error(err)
			return
		}
		_, _ = buffer.WriteString("HTTP/1.1 200 OK\r\nContent-Length: 1000\r\n\r\n{\"choices\"")
		_ = buffer.Flush()
		_ = conn.Close()
	}))
	t.Cleanup(server.Close)
	wantError(t, model(t, nil, "unaudited", server.URL, 5000), 1, "broken: ")
}

func TestModel_NotJSON(t *testing.T) {
	t.Parallel()
	for _, body := range []string{
		"", "<html>", `{"choices": []}`, `{"choices": [{"message": 7}]}`,
		`{"choices": [{"message": {}}]}`, `{"choices": [{"message": {"content": " \n"}}]}`,
	} {
		t.Run(body, func(t *testing.T) {
			server := newFake(t, 200, body)
			server.Start()
			wantError(t, model(t, nil, "unaudited", server.URL, 5000), 1, "answer: ")
		})
	}
}

func answer(text string) string {
	data, _ := json.Marshal(text)
	return fmt.Sprintf(`{"choices": [{"message": {"role": "assistant", "content": %s}, "finish_reason": "stop"}]}`, data)
}

func TestModel_JSON(t *testing.T) {
	t.Parallel()
	const reasoning = "caf\u00e9 😀 \n\t\"quoted\" \\ \u2028 end"
	quoted, _ := json.Marshal(reasoning)
	first := fmt.Sprintf(`{"new_field": {"huge": 1e400, "deep": [[null, true]]}, "choices": [{"index": 0, "finish_reason": "tool_calls",
		"message": {"role": "assistant", "content": null, "reasoning_content": %s, "extra": 1e400,
		"tool_calls": [{"id": "call_1", "type": "function",
		"function": {"name": "read_file", "arguments": "{\"path\": \"/d\u00e4ta \\\"x\\\"\"}"}}]}}], "usage": null}`, quoted)
	server := newFake(t, 200, first, answer("DONE ä😀"))
	server.Start()
	r := model(t, nil, "unaudited", server.URL, 5000)
	if want := "call read_file {\"path\": \"/däta \\\"x\\\"\"}\ntext DONE ä😀\n"; r.code != 0 || r.stdout != want {
		t.Fatalf("code %d, stderr %q, stdout %q, want %q", r.code, r.stderr, r.stdout, want)
	}
	requests := server.seen()
	if len(requests) != 2 {
		t.Fatalf("%d requests, want 2", len(requests))
	}
	var second struct {
		Messages []map[string]json.RawMessage `json:"messages"`
	}
	if err := json.Unmarshal([]byte(requests[1].body), &second); err != nil {
		t.Fatal(err)
	}
	if len(second.Messages) != 3 {
		t.Fatalf("%d messages, want 3: %s", len(second.Messages), requests[1].body)
	}
	var got string
	if err := json.Unmarshal(second.Messages[1]["reasoning_content"], &got); err != nil || got != reasoning {
		t.Errorf("reasoning %q, %v, want %q", got, err, reasoning)
	}
	if extra := string(second.Messages[1]["extra"]); extra != "1e400" {
		t.Errorf("extra %q, want 1e400", extra)
	}
	if id := string(second.Messages[2]["tool_call_id"]); id != `"call_1"` {
		t.Errorf("tool_call_id %s", id)
	}
}

// Some servers repeat the key, and JSON can write each character in several ways.
func TestModel_KeyIsHidden(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct{ key, repeated string }{
		"plain":       {"dummy-key-123", `dummy-key-123`},
		"code":        {"dummy-key-123", `dummy\u002dkey\u002D123`},
		"quotes":      {`dummy"key\1/2`, `dummy\"key\\1\/2`},
		"HTML":        {"dummy<key>&1", `dummy\u003ckey\u003E\u00261`},
		"start twice": {"dummy-key-123", `dummy-dummy-key-123`},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			server := newFake(t, 401, `{"error": "é wrong key `+c.repeated+` \u00"}`)
			server.Start()
			r := model(t, []string{"LLM_API_KEY=" + c.key}, "unaudited", server.URL, 5000)
			wantError(t, r, 1, "status: 401 ")
			requests := server.seen()
			if len(requests) != 1 || requests[0].header.Get("Authorization") != "Bearer "+c.key {
				t.Errorf("requests %v", requests)
			}
			want := `[key] \u00"}`
			if name == "start twice" {
				want = "dummy-" + want
			}
			if !strings.Contains(r.stderr, "é wrong key "+want) || r.stdout != "" {
				t.Errorf("stdout %q, stderr %q", r.stdout, r.stderr)
			}
		})
	}
}
