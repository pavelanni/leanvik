// Package check tests the trial program from outside. TRIAL_BIN, MOCK_LLM and MCP_SERVER must have the
// absolute paths of the program, of mock_llm.py and of the built mcpserver.
package check

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

var trialBin, mockLLM, mcpServer string

func TestMain(m *testing.M) {
	for name, value := range map[string]*string{
		"TRIAL_BIN": &trialBin, "MOCK_LLM": &mockLLM, "MCP_SERVER": &mcpServer,
	} {
		*value = os.Getenv(name)
		if !filepath.IsAbs(*value) {
			fmt.Fprintf(os.Stderr, "%s must be an absolute path, got %q\n", name, *value)
			os.Exit(2)
		}
	}
	if os.Getenv("TRIAL_CONTAINER") == "1" {
		if err := installAuthority(); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(2)
		}
	}
	os.Exit(m.Run())
}

type result struct {
	stdout, stderr string
	code           int
	took           time.Duration
	maxRSS         int64 // KiB on Linux, bytes on macOS
}

// command prepares the trial program with only PATH, HOME and env in its environment.
func command(ctx context.Context, env []string, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, trialBin, args...)
	cmd.Env = append([]string{"PATH=" + os.Getenv("PATH"), "HOME=" + os.Getenv("HOME")}, env...)
	return cmd
}

// run starts the trial program in a new folder and waits for it, at most 20 seconds.
func run(t *testing.T, env []string, args ...string) result {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	cmd := command(ctx, env, args...)
	cmd.Dir = t.TempDir()
	return finish(t, ctx, cmd)
}

// finish runs a prepared command. If it succeeds, but a process still holds the output one second after the end,
// the test fails.
func finish(t *testing.T, ctx context.Context, cmd *exec.Cmd) result {
	t.Helper()
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr, cmd.WaitDelay = &stdout, &stderr, time.Second
	start := time.Now()
	err := cmd.Run()
	took := time.Since(start)
	if ctx.Err() != nil {
		t.Fatalf("%q didn't end in time, stdout %q, stderr %q", cmd.Args[1:], stdout.String(), stderr.String())
	}
	var exit *exec.ExitError
	if err != nil && !errors.As(err, &exit) {
		t.Fatalf("%q: %v", cmd.Args[1:], err)
	}
	return result{
		stdout: stdout.String(), stderr: stderr.String(), code: cmd.ProcessState.ExitCode(), took: took,
		maxRSS: cmd.ProcessState.SysUsage().(*syscall.Rusage).Maxrss,
	}
}

// wantError checks a failed run: the exit code and one error line that starts with "error: " and prefix.
func wantError(t *testing.T, r result, code int, prefix string) {
	t.Helper()
	if r.code != code {
		t.Errorf("exit code %d, want %d", r.code, code)
	}
	if !strings.HasPrefix(r.stderr, "error: "+prefix) || strings.Count(r.stderr, "\n") != 1 {
		t.Errorf("stderr %q, want one line with \"error: %s\"", r.stderr, prefix)
	}
	if t.Failed() {
		t.Logf("stdout %q", r.stdout)
	}
}

func TestUsage(t *testing.T) {
	for _, args := range [][]string{{}, {"nonsense"}, {"exec", "x", "10", "true"}} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			r := run(t, nil, args...)
			wantError(t, r, 2, "usage: ")
			if r.stdout != "" {
				t.Errorf("stdout %q, want nothing", r.stdout)
			}
		})
	}
}
