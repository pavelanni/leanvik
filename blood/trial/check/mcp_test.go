package check

import (
	"bufio"
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
)

const token = "TRIAL_TOKEN=dummy-token-1"

func startMCP(t *testing.T, args ...string) (port string) {
	t.Helper()
	cmd := exec.Command(mcpServer, append([]string{"-http", "0.0.0.0:0"}, args...)...)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })
	line, err := bufio.NewReader(stdout).ReadString('\n')
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(line)
}

func wantSum(t *testing.T, r result) {
	t.Helper()
	lines := strings.Split(strings.TrimSuffix(r.stdout, "\n"), "\n")
	want := []string{"tool add", "tool die", "tool env", "tool fail", "tool hang", "result 5"}
	if r.code != 0 || r.stderr != "" || len(lines) != 7 || !strings.HasPrefix(lines[0], "protocol 20") ||
		strings.Join(lines[1:], "\n") != strings.Join(want, "\n") {
		t.Errorf("code %d, stdout %q, stderr %q", r.code, r.stdout, r.stderr)
	}
	t.Log(lines[0])
}

func TestMCP_Stdio(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	wantSum(t, run(t, nil, "mcp-stdio", mcpServer, "-pid", filepath.Join(dir, "pid")))
	wantGone(t, readPID(t, dir))
}

func TestMCP_StdioEnvironment(t *testing.T) {
	t.Parallel()
	r := run(t, []string{token, "LLM_API_KEY=dummy-key-123", "TRIAL_TOOL=env"}, "mcp-stdio", mcpServer)
	if r.code != 0 || !strings.Contains(r.stdout, " TRIAL_TOKEN") || strings.Contains(r.stdout, "LLM_API_KEY") {
		t.Errorf("code %d, stdout %q, stderr %q", r.code, r.stdout, r.stderr)
	}
}

func TestMCP_HTTP(t *testing.T) {
	t.Parallel()
	for name, args := range map[string][]string{
		"sessions":  nil, // the default of the Go SDK: it offers only versions up to 2025-11-25
		"stateless": {"-stateless"}, "stateless json": {"-stateless", "-json"},
	} {
		for _, ip := range []string{"127.0.0.1", privateIP(t)} {
			t.Run(name+" "+ip, func(t *testing.T) {
				t.Parallel()
				wantSum(t, run(t, []string{token}, "mcp-http", fmt.Sprintf("http://%s:%s/mcp", ip, startMCP(t, args...))))
			})
		}
	}
}

func TestMCP_HTTPWrongToken(t *testing.T) {
	t.Parallel()
	r := run(t, []string{"TRIAL_TOKEN=dummy-wrong-9"}, "mcp-http", "http://127.0.0.1:"+startMCP(t)+"/mcp")
	wantError(t, r, 1, "")
	if !strings.Contains(r.stderr, "401") || strings.Contains(r.stdout+r.stderr, "dummy-wrong-9") {
		t.Errorf("stderr %q", r.stderr)
	}
}

// eachTransport runs trial with the named tool, over stdio and over HTTP.
func eachTransport(t *testing.T, tool string, check func(t *testing.T, r result)) {
	env := []string{token, "TRIAL_TOOL=" + tool}
	t.Run("stdio", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		check(t, run(t, env, "mcp-stdio", mcpServer, "-pid", filepath.Join(dir, "pid")))
		wantGone(t, readPID(t, dir))
	})
	t.Run("http", func(t *testing.T) {
		t.Parallel()
		check(t, run(t, env, "mcp-http", "http://127.0.0.1:"+startMCP(t)+"/mcp"))
	})
}

func TestMCP_ToolFails(t *testing.T) {
	t.Parallel()
	eachTransport(t, "fail", func(t *testing.T, r result) { wantError(t, r, 1, "tool: no customer 42") })
}

func TestMCP_ServerEnds(t *testing.T) {
	t.Parallel()
	eachTransport(t, "die", wantQuickError("MCP server stdout closed (exited with code 3)", "HTTP response body read error"))
}

func TestMCP_ServerHangs(t *testing.T) {
	t.Parallel()
	eachTransport(t, "hang", wantQuickError("no answer after 3 seconds", "HTTP request timed out"))
}

// The server starts a program in the background, which doesn't end when its input closes.
func TestMCP_Signals(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		signal syscall.Signal
		delay  time.Duration
	}{
		"while connecting": {syscall.SIGINT, 0},
		"during the call":  {syscall.SIGTERM, 700 * time.Millisecond},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			script := `sleep 30 & echo $! > pid; exec "$0"`
			wantGone(t, interrupt(t, t.TempDir(), func(ctx context.Context) *exec.Cmd {
				return command(ctx, []string{token, "TRIAL_TOOL=hang"}, "mcp-stdio", "sh", "-c", script, mcpServer)
			}, c.delay, c.signal))
		})
	}
}

// wantQuickError checks that the call failed with one of these reasons, not for example because the tool is unknown.
func wantQuickError(reasons ...string) func(*testing.T, result) {
	return func(t *testing.T, r result) {
		t.Helper()
		wantError(t, r, 1, "")
		if !strings.Contains(r.stdout, "tool add\n") {
			t.Errorf("stdout %q: it failed before the call", r.stdout)
		}
		if !slices.ContainsFunc(reasons, func(reason string) bool { return strings.Contains(r.stderr, reason) }) {
			t.Errorf("stderr %q, want one of %q", r.stderr, reasons)
		}
		if r.took > 5*time.Second {
			t.Errorf("took %v", r.took)
		}
		t.Logf("%v %s", r.took, r.stderr)
	}
}

// A server with sessions keeps each one until the client deletes it, also after a failed call.
func TestMCP_SessionEnds(t *testing.T) {
	t.Parallel()
	for _, tool := range []string{"add", "fail", "hang"} {
		t.Run(tool, func(t *testing.T) {
			t.Parallel()
			target := &url.URL{Scheme: "http", Host: "127.0.0.1:" + startMCP(t)}
			var deleted atomic.Int32
			proxy := httptest.NewServer(&httputil.ReverseProxy{Rewrite: func(r *httputil.ProxyRequest) {
				r.SetURL(target)
				if r.In.Method == http.MethodDelete && r.In.Header.Get("Mcp-Session-Id") != "" {
					deleted.Add(1)
				}
			}})
			defer proxy.Close()
			r := run(t, []string{token, "TRIAL_TOOL=" + tool}, "mcp-http", proxy.URL+"/mcp")
			if !strings.Contains(r.stdout, "tool add\n") || deleted.Load() != 1 {
				t.Errorf("%d sessions deleted, stdout %q, stderr %q", deleted.Load(), r.stdout, r.stderr)
			}
		})
	}
}

func TestMCP_NotReachable(t *testing.T) {
	t.Parallel()
	server := newFake(t, 200, "")
	server.Start()
	server.Close()
	r := run(t, nil, "mcp-http", server.URL)
	wantError(t, r, 1, server.URL)
	wantError(t, run(t, nil, "mcp-stdio", "/no/such/server"), 1, "/no/such/server")
}
