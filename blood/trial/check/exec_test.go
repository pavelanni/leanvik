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

// setsid is a command that starts another one in its own session. macOS doesn't have it.
func setsid() string {
	if _, err := exec.LookPath("setsid"); err != nil {
		return `perl -MPOSIX -e 'POSIX::setsid(); exec @ARGV'`
	}
	return "setsid"
}

// The program with its own session survives, as in the Rust version. We read what it writes for one more second,
// but it must not hold up the result for longer.
func TestExec_OwnSession(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	r := execIn(t, dir, nil, 10, 1000, setsid()+` sh -c 'echo $$ > pid; sleep 0.5; echo late; sleep 8' &
		until [ -s pid ]; do sleep 0.02; done; echo hi`)
	wantOutput(t, r, "hi\nlate\n[exit code: 0]\n", 3*time.Second)
	pid := readPID(t, dir)
	if !alive(pid) {
		t.Error("the program with its own session was stopped")
	}
	_ = syscall.Kill(-pid, syscall.SIGKILL)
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

// interrupt starts cmd, waits for the file "pid" in dir and then for delay, and sends the signal. It returns the
// number from the file.
func interrupt(t *testing.T, dir string, cmd func(context.Context) *exec.Cmd, delay time.Duration, signal syscall.Signal) int {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	trial := cmd(ctx)
	trial.Dir = dir
	results := make(chan result, 1)
	go func() {
		defer close(results)
		results <- finish(t, ctx, trial)
	}()
	pid := readPID(t, dir)
	time.Sleep(delay)
	sent := time.Now()
	if err := trial.Process.Signal(signal); err != nil {
		t.Fatal(err)
	}
	r := <-results
	took := time.Since(sent)
	t.Logf("ended %v after the signal", took)
	if took > time.Second {
		t.Errorf("ended %v after the signal", took)
	}
	name := map[syscall.Signal]string{syscall.SIGINT: "SIGINT", syscall.SIGTERM: "SIGTERM"}[signal]
	wantError(t, r, 1, "stopped by "+name+"\n")
	return pid
}

func TestExec_Signals(t *testing.T) {
	t.Parallel()
	for _, signal := range []syscall.Signal{syscall.SIGINT, syscall.SIGTERM} {
		t.Run(signal.String(), func(t *testing.T) {
			t.Parallel()
			// The file has the number of the child, not of the shell: the whole group must end.
			wantGone(t, interrupt(t, t.TempDir(), func(ctx context.Context) *exec.Cmd {
				return command(ctx, nil, "exec", "15", "1000", "sleep 30 & echo $! > pid; wait")
			}, 0, signal))
		})
	}
}

// The shell has ended, but a program with its own session holds the output open.
func TestExec_SignalAfterEnd(t *testing.T) {
	t.Parallel()
	pid := interrupt(t, t.TempDir(), func(ctx context.Context) *exec.Cmd {
		return command(ctx, nil, "exec", "15", "1000", setsid()+` sh -c 'echo $$ > pid; sleep 8' &
			until [ -s pid ]; do sleep 0.02; done`)
	}, 300*time.Millisecond, syscall.SIGTERM)
	_ = syscall.Kill(-pid, syscall.SIGKILL)
}

func TestExec_NoSecrets(t *testing.T) {
	t.Parallel()
	r := execIn(t, t.TempDir(), []string{"LLM_API_KEY=dummy-key-123", token, "OTHER=1"}, 10, 10000, "env")
	if r.code != 0 || !strings.Contains(r.stdout, "OTHER=1\n") || strings.Contains(r.stdout, "dummy-") {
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
