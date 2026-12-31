package check

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
	"unicode/utf8"
)

// execIn runs `trial exec` in dir.
func execIn(t *testing.T, dir string, env []string, seconds, maxBytes int, script string) result {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	cmd := command(ctx, env, "exec", strconv.Itoa(seconds), strconv.Itoa(maxBytes), script)
	cmd.Dir = dir
	return finish(t, ctx, cmd)
}

func wantOutput(t *testing.T, r result, want string, atMost time.Duration) {
	t.Helper()
	if r.code != 0 || r.stderr != "" || r.stdout != want {
		t.Errorf("code %d, stderr %q, stdout %q, want %q", r.code, r.stderr, r.stdout, want)
	}
	if r.took > atMost {
		t.Errorf("took %v, want at most %v", r.took, atMost)
	}
}

// readPID waits until a command has written its number into the file "pid" in dir.
func readPID(t *testing.T, dir string) int {
	t.Helper()
	for range 100 {
		data, _ := os.ReadFile(filepath.Join(dir, "pid"))
		if pid, err := strconv.Atoi(strings.TrimSpace(string(data))); err == nil && strings.HasSuffix(string(data), "\n") {
			return pid
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("no pid file")
	return 0
}

// alive is false for a zombie too: it has ended, and only nobody has asked for its exit code.
func alive(pid int) bool {
	if syscall.Kill(pid, 0) != nil {
		return false
	}
	out, _ := exec.Command("ps", "-o", "stat=", "-p", strconv.Itoa(pid)).Output()
	state := strings.TrimSpace(string(out))
	return state != "" && !strings.HasPrefix(state, "Z")
}

// wantGone gives a process one second to end.
func wantGone(t *testing.T, pid int) {
	t.Helper()
	for range 20 {
		if !alive(pid) {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Errorf("process %d survived", pid)
	_ = syscall.Kill(pid, syscall.SIGKILL)
}

func TestExec_Result(t *testing.T) {
	t.Parallel()
	r := execIn(t, t.TempDir(), nil, 10, 1000, "echo out; echo err >&2; exit 3")
	wantOutput(t, r, "out\nerr\n[exit code: 3]\n", 2*time.Second)
}

func TestExec_EmptyStdin(t *testing.T) {
	t.Parallel()
	wantOutput(t, execIn(t, t.TempDir(), nil, 10, 1000, "cat; echo end"), "end\n[exit code: 0]\n", 2*time.Second)
}

func TestExec_Signal(t *testing.T) {
	t.Parallel()
	wantOutput(t, execIn(t, t.TempDir(), nil, 10, 1000, "kill -9 $$"), "[exit code: 137]\n", 2*time.Second)
}

func TestExec_TimeLimitStopsGroup(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	r := execIn(t, dir, nil, 1, 1000, `sh -c 'trap "" TERM; echo $$ > pid; sleep 15; sleep 15' & sleep 30`)
	wantOutput(t, r, "[timed out after 1 seconds]\n", 3*time.Second)
	wantGone(t, readPID(t, dir))
}

func TestExec_BackgroundEnds(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	r := execIn(t, dir, nil, 10, 1000, "sleep 30 & echo $! > pid; echo hi")
	wantOutput(t, r, "hi\n[exit code: 0]\n", 2*time.Second)
	wantGone(t, readPID(t, dir))
}

func TestExec_ClosedOutput(t *testing.T) {
	t.Parallel()
	r := execIn(t, t.TempDir(), nil, 10, 1000, "exec >&- 2>&-; sleep 1; exit 4")
	wantOutput(t, r, "[exit code: 4]\n", 3*time.Second)
	if r.took < time.Second {
		t.Errorf("took %v, but the command runs for 1 second", r.took)
	}
}

// The program with its own session survives, as in the Rust version. But it must not hold up the result.
func TestExec_OwnSession(t *testing.T) {
	t.Parallel()
	setsid := "setsid sleep 5 & "
	if _, err := exec.LookPath("setsid"); err != nil {
		setsid = `perl -MPOSIX -e 'POSIX::setsid(); sleep 5' & sleep 0.3; `
	}
	dir := t.TempDir()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	cmd := command(ctx, nil, "exec", "10", "1000", setsid+"echo hi")
	cmd.Dir = dir
	wantOutput(t, finish(t, ctx, cmd), "hi\n[exit code: 0]\n", 3*time.Second)
}

func TestExec_LargeOutput(t *testing.T) {
	t.Parallel()
	r := execIn(t, t.TempDir(), nil, 2, 1000, "yes")
	want := strings.Repeat("y\n", 500) + "[truncated]\n[timed out after 2 seconds]\n"
	wantOutput(t, r, want, 4*time.Second)
	if limit := int64(64<<20) / rssUnit; r.maxRSS > limit {
		t.Errorf("used %d KiB of memory", r.maxRSS*rssUnit>>10)
	}
}

func TestExec_LargeOutputEnds(t *testing.T) {
	t.Parallel()
	r := execIn(t, t.TempDir(), nil, 10, 5, "head -c 50000000 /dev/zero | tr '\\0' x; exit 0")
	wantOutput(t, r, "xxxxx\n[truncated]\n[exit code: 0]\n", 8*time.Second)
}

func TestExec_BrokenPipe(t *testing.T) {
	t.Parallel()
	wantOutput(t, execIn(t, t.TempDir(), nil, 10, 1000, "yes | head -n 1"), "y\n[exit code: 0]\n", 2*time.Second)
}

func TestExec_Bytes(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct{ script, want string }{
		"invalid":      {`printf 'a\377b\n'`, "a\uFFFDb\n[exit code: 0]\n"},
		"cut in the é": {`printf 'aaaa\303\251b\n'`, "aaaa\n[truncated]\n[exit code: 0]\n"},
	} {
		t.Run(name, func(t *testing.T) {
			r := execIn(t, t.TempDir(), nil, 10, 5, c.script)
			wantOutput(t, r, c.want, 2*time.Second)
			if !utf8.ValidString(r.stdout) {
				t.Error("not valid UTF-8")
			}
		})
	}
}

func TestExec_Sigterm(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	cmd := command(ctx, nil, "exec", "15", "1000", "echo $$ > pid; sleep 30; true")
	cmd.Dir = dir
	results := make(chan result, 1)
	go func() {
		defer close(results)
		results <- finish(t, ctx, cmd)
	}()
	pid := readPID(t, dir)
	sent := time.Now()
	if err := cmd.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	r := <-results
	if took := time.Since(sent); took > 2*time.Second {
		t.Errorf("ended %v after the signal", took)
	}
	wantError(t, r, 1, "stopped by SIGTERM")
	wantGone(t, pid)
}

func TestExec_NoSecrets(t *testing.T) {
	t.Parallel()
	r := execIn(t, t.TempDir(), []string{"LLM_API_KEY=dummy-key-123", "OTHER=1"}, 10, 10000, "env")
	if r.code != 0 || !strings.Contains(r.stdout, "OTHER=1\n") || strings.Contains(r.stdout, "dummy-key-123") {
		t.Errorf("code %d, stdout %q", r.code, r.stdout)
	}
}

// A known gap in the specification, so this only records what happens.
func TestExec_SecretsInProc(t *testing.T) {
	if _, err := os.Stat("/proc/self/environ"); err != nil {
		t.Skip("no /proc")
	}
	r := execIn(t, t.TempDir(), []string{"LLM_API_KEY=dummy-key-123"}, 10, 10000, "tr '\\0' '\\n' < /proc/$PPID/environ")
	t.Logf("a command can read the key from /proc: %v", strings.Contains(r.stdout, "dummy-key-123"))
}
