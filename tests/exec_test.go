package tests

import (
	"context"
	"errors"
	"fmt"
	"io"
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

// helperVariable turns the test program into a helper that starts a program in its own session. There is no
// command for this on both macOS and Linux.
const helperVariable = "LEANVIK_TEST_HELPER"

// startOtherSession starts a program that keeps the output open for 4 seconds, and doesn't wait for it. It
// returns the exit code of the helper.
func startOtherSession() int {
	cmd := exec.Command("sleep", "4")
	cmd.Stdout = os.Stdout
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	return 0
}

// alivePipe creates a named pipe that shows whether the programs of a command still run. The command opens
// it with "exec 3> PATH", and all programs that it starts inherit it. alive reports whether one of them
// still has it open. Unlike a check of the process ID, this ignores processes that ended but that nobody has
// waited for, as in a container without an init process.
func alivePipe(t *testing.T) (path string, alive func() bool) {
	t.Helper()
	path = filepath.Join(t.TempDir(), "alive")
	if err := syscall.Mkfifo(path, 0o600); err != nil {
		t.Fatal(err)
	}
	// Before the command, because it can open the pipe for writing only if somebody reads it.
	fd, err := syscall.Open(path, syscall.O_RDONLY|syscall.O_NONBLOCK|syscall.O_CLOEXEC, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = syscall.Close(fd) })
	return path, func() bool {
		t.Helper()
		// A stopped process needs a moment to end.
		for deadline := time.Now().Add(time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
			n, err := syscall.Read(fd, make([]byte, 1))
			if n == 0 && err == nil {
				return false
			}
			if !errors.Is(err, syscall.EAGAIN) && !errors.Is(err, syscall.EINTR) {
				t.Fatalf("reading the pipe: %d bytes, %v", n, err)
			}
		}
		return true
	}
}

// execCommand runs the agent with one call of exec in a new workspace. It returns the result that the
// model gets, and what the agent printed. top has more settings.
func execCommand(t *testing.T, top, command string) (string, result) {
	t.Helper()
	return callTool(t, top, t.TempDir(), "exec", args(map[string]any{"command": command}))
}

func TestR07_ExecReturnsOutputAndExitCode(t *testing.T) {
	t.Parallel()
	tests := []struct{ name, command, want string }{
		{"both outputs in order", "echo out; echo err >&2; echo end", "out\nerr\nend\n[exit code: 0]"},
		{"exit code", "echo no >&2; exit 3", "no\n[exit code: 3]"},
		{"no output", "true", "[exit code: 0]"},
		{"no line break at the end", "printf abc", "abc\n[exit code: 0]"},
		{"ended by a signal", "kill -9 $$", "[exit code: 137]"},
		// The agent blocks this signal or handles it itself. A command must not inherit that.
		{"ended by SIGTERM", "kill -TERM $$; echo alive", "[exit code: 143]"},
		{"not UTF-8", `printf 'a\377b'`, "a\uFFFDb\n[exit code: 0]"},
		{"empty stdin", "cat; echo end", "end\n[exit code: 0]"},
		{"output closed early", "exec >&- 2>&-; sleep 1; exit 4", "[exit code: 4]"},
		// The agent ignores SIGPIPE. If yes did the same, it would print an error or never end.
		{"broken pipe", "yes | head -n 1", "y\n[exit code: 0]"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			text, got := execCommand(t, "", tt.command)
			if text != tt.want {
				t.Errorf("result = %q, want %q", text, tt.want)
			}
			lines, _ := stderrLines(t, got)
			if len(lines) != 1 || !strings.HasSuffix(lines[0], " status=ok") {
				t.Errorf("lines on stderr = %q, want one with status=ok", lines)
			}
		})
	}
}

func TestR07_ExecRunsInWorkspace(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "note.txt"), []byte("hello\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	text, _ := callTool(t, "", dir, "exec", args(map[string]any{"command": "cat note.txt; echo new > made.txt"}))
	if want := "hello\n[exit code: 0]"; text != want {
		t.Errorf("result = %q, want %q", text, want)
	}
	if made, err := os.ReadFile(filepath.Join(dir, "made.txt")); err != nil || string(made) != "new\n" {
		t.Errorf("made.txt = %q, %v, want new", made, err)
	}
}

func TestR06_ExecRefusesBadCalls(t *testing.T) {
	for name, arguments := range map[string]string{
		"no command":       `{}`,
		"wrong type":       `{"command": 1}`,
		"unknown argument": `{"command": "true", "timeout": 5}`,
		"NUL character":    `{"command": "echo a\u0000b"}`,
	} {
		t.Run(name, func(t *testing.T) {
			text, _ := callTool(t, "", t.TempDir(), "exec", arguments)
			wantFailedCall(t, text)
			if strings.Contains(text, "supported yet") {
				t.Errorf("result = %q, want an error about the arguments", text)
			}
		})
	}
}

func TestR08_ExecOnlyIfAllowed(t *testing.T) {
	dir := t.TempDir()
	call := toolCall{"a", "exec", args(map[string]any{"command": "touch made.txt"})}
	m := newMockModel(t, toolReply(call), textReply("done"))
	wantAnswer(t, runWithConfig(t, workspaceConfig(m, dir, "read_file")), "done\n")
	wantFailedCall(t, toolResults(t, m.request(t, 1))[0].text, "exec", "allowed")
	if _, err := os.Stat(filepath.Join(dir, "made.txt")); !os.IsNotExist(err) {
		t.Errorf("made.txt: %v, want no such file", err)
	}
}

func TestR09_ExecCutsLargeOutput(t *testing.T) {
	for _, char := range []string{"a", "é"} {
		t.Run(char, func(t *testing.T) {
			// One "x" first, so that the limit can be in the middle of an "é".
			command := "printf x; for i in 1 2 3 4 5 6 7 8 9 10; do printf " + strings.Repeat(char, 50) + "; done; exit 3"
			text, _ := execCommand(t, "max_result_bytes = 256\n", command)
			end := char + "\n[truncated]\n[exit code: 3]"
			if len(text) > 256 || len(text) < 250 {
				t.Errorf("the result has %d bytes, want almost 256 and not more", len(text))
			}
			if !strings.HasPrefix(text, "x"+char+char) || !strings.HasSuffix(text, end) {
				t.Errorf("result = %q, want the start of the output and %q at the end", text, end)
			}
			if !utf8.ValidString(text) || strings.Contains(text, "\uFFFD") {
				t.Errorf("result = %q, want no character that is cut", text)
			}
		})
	}
}

// continueAgent sends SIGCONT again and again to the agent whose process ID a command wrote into this file. It ends
// with the test. A program in the background of the command can't do this: the agent may still stop it, because it
// has several threads and SIGSTOP doesn't reach all of them at once.
func continueAgent(t *testing.T, file string) {
	t.Helper()
	done := make(chan struct{})
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		for {
			select {
			case <-done:
				return
			case <-time.After(200 * time.Millisecond):
			}
			text, err := os.ReadFile(file) //nolint:gosec // our own folder
			if err != nil {
				continue // No command has run yet.
			}
			if pid, err := strconv.Atoi(strings.TrimSpace(string(text))); err == nil && pid > 1 {
				_ = syscall.Kill(pid, syscall.SIGCONT) // An error means that the agent has ended.
			}
		}
	}()
	t.Cleanup(func() { close(done); <-stopped })
}

// The shell can end while its last output is still in the pipe. To get this often, the command pauses the
// agent, and the test continues it after the shell has ended. One call can still work by chance, so there are 8.
func TestR07_ExecKeepsLastOutput(t *testing.T) {
	const pause = "echo $PPID >pid; kill -STOP $PPID; "
	for name, tt := range map[string]struct{ command, want string }{
		"one line": {"echo hi", "hi\n"},
		// Still fits into the pipe, but the agent may need several reads for it.
		"many lines": {"yes | head -n 30000", strings.Repeat("y\n", 30000)},
	} {
		t.Run(name, func(t *testing.T) {
			var calls []toolCall
			for i := range 8 {
				calls = append(calls, toolCall{strconv.Itoa(i), "exec", args(map[string]any{"command": pause + tt.command})})
			}
			m := newMockModel(t, toolReply(calls...), textReply("done"))
			workspace := t.TempDir()
			continueAgent(t, filepath.Join(workspace, "pid"))
			config := "max_result_bytes = 100000\n" + workspaceConfig(m, workspace, "exec")
			wantAnswer(t, runWithConfig(t, config), "done\n")
			for _, got := range toolResults(t, m.request(t, 1)) {
				if want := tt.want + "[exit code: 0]"; got.text != want {
					t.Errorf("result %s has %d bytes and ends with %q, want %d bytes",
						got.id, len(got.text), got.text[max(0, len(got.text)-40):], len(want))
				}
			}
		})
	}
}

func TestR11_ExecLimitsMemory(t *testing.T) {
	text, got := execCommand(t, "", "head -c 300000000 /dev/zero")
	if end := "\n[truncated]\n[exit code: 0]"; !strings.HasSuffix(text, end) {
		t.Errorf("the result ends with %q, want %q", text[max(0, len(text)-40):], end)
	}
	if got.maxRSS == 0 || got.maxRSS > 64<<20 {
		t.Errorf("the agent used %d MiB, want less than 64", got.maxRSS>>20)
	}
}

func TestR13_ExecHidesAPIKey(t *testing.T) {
	const key = "secret-key-123"
	m := newMockModel(t, toolReply(toolCall{"a", "exec", `{"command": "env"}`}), textReply("done"))
	config := writeConfig(t, workspaceConfig(m, t.TempDir(), "exec"))
	got := runAgentWith(t, "", []string{"LLM_API_KEY=" + key, "VISIBLE=yes"}, "--config", config, "question")
	wantAnswer(t, got, "done\n")

	text := toolResults(t, m.request(t, 1))[0].text
	if !strings.Contains(text, "VISIBLE=yes\n") {
		t.Errorf("result = %q, want the other variables", text)
	}
	if strings.Contains(text, "LLM_API_KEY") || strings.Contains(text, key) {
		t.Error("the command got the API key")
	}
	if header := m.request(t, 1).header.Get("Authorization"); header != "Bearer "+key {
		t.Errorf("Authorization = %q, want the key", header)
	}
}

func TestHarness_AlivePipe(t *testing.T) {
	path, alive := alivePipe(t)
	cmd := exec.CommandContext(t.Context(), "sh", "-c", "exec 3> "+path+"; echo ready; exec sleep 5")
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	if _, err := stdout.Read(make([]byte, 1)); err != nil {
		t.Fatal(err)
	}
	if !alive() {
		t.Error("alive = false, want true while the program runs")
	}
	_ = cmd.Process.Kill()
	_ = cmd.Wait()
	if alive() {
		t.Error("alive = true, want false after the program was stopped")
	}
}

// The limits here are more than the agent needs, for slow computers, but less than the programs run.
func TestR12_ExecStopsCommands(t *testing.T) {
	t.Parallel()
	helper, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name    string
		timeout int    // seconds
		command string // after "exec 3> PATH"
		want    string // the end of the result
		max     time.Duration
	}{
		{"time limit", 1, "echo start; sleep 30 & sleep 30",
			"start\n[timed out after 1 seconds]", 4 * time.Second},
		{"program in the background", 5, "sleep 30 & echo hi",
			"hi\n[exit code: 0]", 3 * time.Second},
		{"ignored signals", 1, "trap '' TERM INT HUP; sleep 30",
			"[timed out after 1 seconds]", 4 * time.Second},
		{"output closed early", 1, "exec >&- 2>&-; sleep 30",
			"[timed out after 1 seconds]", 4 * time.Second},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			path, alive := alivePipe(t)
			start := time.Now()
			top := fmt.Sprintf("exec_timeout_seconds = %d\n", tt.timeout)
			text, got := execCommand(t, top, "exec 3> "+path+"; "+tt.command)
			if d := time.Since(start); d > tt.max {
				t.Errorf("the agent took %v, want less than %v", d, tt.max)
			}
			if text != tt.want {
				t.Errorf("result = %q, want %q", text, tt.want)
			}
			if !strings.Contains(got.stderr, " status=ok\n") {
				t.Errorf("stderr = %q, want status=ok", got.stderr)
			}
			if alive() {
				t.Error("a program of the command still runs")
			}
		})
	}

	t.Run("endless output", func(t *testing.T) {
		t.Parallel()
		text, got := execCommand(t, "exec_timeout_seconds = 1\n", "yes")
		if end := "\n[truncated]\n[timed out after 1 seconds]"; !strings.HasSuffix(text, end) {
			t.Errorf("the result ends with %q, want %q", text[max(0, len(text)-60):], end)
		}
		if got.maxRSS > 64<<20 {
			t.Errorf("the agent used %d MiB, want less than 64", got.maxRSS>>20)
		}
	})

	// R12 doesn't cover programs in their own session. But they can't block the agent either.
	t.Run("other session has the output", func(t *testing.T) {
		t.Parallel()
		start := time.Now()
		text, _ := execCommand(t, "exec_timeout_seconds = 5\n", helperVariable+"=1 '"+helper+"'; echo hi")
		if want := "hi\n[exit code: 0]"; text != want {
			t.Errorf("result = %q, want %q", text, want)
		}
		if d := time.Since(start); d > 3*time.Second {
			t.Errorf("the agent took %v, want less than 3s", d)
		}
	})
}

// On macOS, a signal to a process group can miss a program that is just being started. So here, the shell ends
// while a program in the background still starts others. Often, because it depends on the timing.
func TestR12_ExecStopsProgramsThatJustStart(t *testing.T) {
	path, alive := alivePipe(t)
	command := "exec 3> " + path + "; (for i in " + strings.Repeat("x ", 60) + "; do sleep 30 & done; wait) >/dev/null 2>&1 & sleep 0.01"
	var calls []toolCall
	for i := range 60 {
		calls = append(calls, toolCall{strconv.Itoa(i), "exec", args(map[string]any{"command": command})})
	}
	m := newMockModel(t, toolReply(calls...), textReply("done"))
	wantAnswer(t, runWithConfig(t, workspaceConfig(m, t.TempDir(), "exec")), "done\n")
	if alive() {
		t.Error("a program of a command still runs")
	}
}

// signalAgent runs the agent with these settings, sends a signal as soon as ready returns true, and checks
// that the agent stops with an error that names the signal.
func signalAgent(t *testing.T, config string, sig syscall.Signal, name string, ready func() bool) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), agentTimeout)
	defer cancel()
	p, err := start(ctx, nil, cleanEnv(), agentBin, "--config", writeConfig(t, config), "question")
	if err != nil {
		t.Fatal(err)
	}
	for !ready() && ctx.Err() == nil {
		time.Sleep(10 * time.Millisecond)
	}
	sent := time.Now()
	if err := p.cmd.Process.Signal(sig); err != nil {
		t.Error(err)
	}
	got, err := p.wait()
	if err != nil {
		t.Fatal(err)
	}
	if d := time.Since(sent); d > 3*time.Second {
		t.Errorf("the agent took %v to stop, want less than 3s", d)
	}
	wantTaskError(t, got, "stopped by "+name)
	if lines, _ := stderrLines(t, got); len(lines) != 1+len(warnings(t, got)) {
		t.Errorf("lines on stderr = %q, want only warnings and the error before the total line", lines)
	}
}

func TestR12_SignalStopsAgent(t *testing.T) {
	t.Parallel()
	for name, sig := range map[string]syscall.Signal{"SIGINT": syscall.SIGINT, "SIGTERM": syscall.SIGTERM} {
		t.Run(name+" during a command", func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			path, alive := alivePipe(t)
			command := "exec 3> " + path + "; sleep 30 & echo x > ready; sleep 30"
			m := newMockModel(t, toolReply(toolCall{"a", "exec", args(map[string]any{"command": command})}))
			signalAgent(t, workspaceConfig(m, dir, "exec"), sig, name, func() bool {
				_, err := os.Stat(filepath.Join(dir, "ready"))
				return err == nil
			})
			if alive() {
				t.Error("a program of the command still runs")
			}
		})
		t.Run(name+" during a request", func(t *testing.T) {
			t.Parallel()
			slow := textReply("too late")
			slow.delay = 8 * time.Second
			m := newMockModel(t, slow)
			signalAgent(t, m.config(""), sig, name, func() bool { return m.count() > 0 })
		})
		t.Run(name+" during an answer", func(t *testing.T) {
			t.Parallel()
			half := textReply("too late")
			half.body = half.body[:len(half.body)/2]
			half.hang = 8 * time.Second
			m := newMockModel(t, half)
			signalAgent(t, m.config(""), sig, name, func() bool { return m.halfSent.Load() })
		})
	}
}

// Nobody reads the answer, so the agent waits in the middle of printing it. A signal must still end it.
func TestR12_SignalStopsBlockedAgent(t *testing.T) {
	t.Parallel()
	for name, sig := range map[string]syscall.Signal{"SIGINT": syscall.SIGINT, "SIGTERM": syscall.SIGTERM} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			m := newMockModel(t, textReply(strings.Repeat("a", 1<<20)))
			ctx, cancel := context.WithTimeout(t.Context(), agentTimeout)
			defer cancel()
			cmd := exec.CommandContext(ctx, agentBin, "--config", writeConfig(t, m.config("")), "question")
			cmd.Env = cleanEnv()
			stdout, err := cmd.StdoutPipe()
			if err != nil {
				t.Fatal(err)
			}
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			// The first byte shows that the agent has started to print. The rest doesn't fit into the pipe.
			if _, err := stdout.Read(make([]byte, 1)); err != nil {
				t.Error(err)
			}
			sent := time.Now()
			if err := cmd.Process.Signal(sig); err != nil {
				t.Error(err)
			}
			_ = cmd.Wait()
			if code := cmd.ProcessState.ExitCode(); code != 1 {
				t.Errorf("exit code = %d, want 1", code)
			}
			if d := time.Since(sent); d > 4*time.Second {
				t.Errorf("the agent took %v to stop, want less than 4s", d)
			}
		})
	}
}

// fullPipe returns both ends of a pipe that is already full, so the next byte has to wait.
func fullPipe(t *testing.T) (reader, writer *os.File) {
	t.Helper()
	var ends [2]int
	if err := syscall.Pipe(ends[:]); err != nil {
		t.Fatal(err)
	}
	syscall.CloseOnExec(ends[0])
	syscall.CloseOnExec(ends[1])
	reader, writer = os.NewFile(uintptr(ends[0]), "reader"), os.NewFile(uintptr(ends[1]), "writer")
	t.Cleanup(func() { _, _ = reader.Close(), writer.Close() })
	if err := syscall.SetNonblock(ends[1], true); err != nil {
		t.Fatal(err)
	}
	var err error
	for err == nil || err == syscall.EINTR {
		_, err = syscall.Write(ends[1], []byte{'x'})
	}
	if err != syscall.EAGAIN {
		t.Fatal(err)
	}
	if err := syscall.SetNonblock(ends[1], false); err != nil {
		t.Fatal(err)
	}
	return reader, writer
}

// Nobody reads stderr, so the agent can't print its last lines. It must still end.
func TestR12_SignalWithFullStderr(t *testing.T) {
	t.Parallel()
	for name, answer := range map[string]reply{
		"during a request": {delay: 30 * time.Second},
		"after the answer": textReply("42"),
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			m := newMockModel(t, answer)
			ctx, cancel := context.WithTimeout(t.Context(), agentTimeout)
			defer cancel()
			cmd := exec.CommandContext(ctx, agentBin, "--config", writeConfig(t, m.config("")), "question")
			cmd.Env = cleanEnv()
			_, cmd.Stderr = fullPipe(t)
			stdout, err := cmd.StdoutPipe()
			if err != nil {
				t.Fatal(err)
			}
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			if name == "after the answer" {
				if _, err := stdout.Read(make([]byte, 1)); err != nil {
					t.Error(err)
				}
			}
			for m.count() == 0 && ctx.Err() == nil {
				time.Sleep(10 * time.Millisecond)
			}
			time.Sleep(200 * time.Millisecond) // Until the agent waits for the model or for stderr.
			sent := time.Now()
			if err := cmd.Process.Signal(syscall.SIGTERM); err != nil {
				t.Error(err)
			}
			_ = cmd.Wait()
			if code := cmd.ProcessState.ExitCode(); code != 1 {
				t.Errorf("exit code = %d, want 1", code)
			}
			if d := time.Since(sent); d > 4*time.Second {
				t.Errorf("the agent took %v to stop, want less than 4s", d)
			}
		})
	}
}

// Somebody reads stderr again just when the agent gives up. It must not print its last lines twice.
func TestR12_SignalWithLateReader(t *testing.T) {
	t.Parallel()
	for _, wait := range []time.Duration{900, 1000, 1050, 1100, 1150} {
		t.Run(fmt.Sprint(int(wait)), func(t *testing.T) {
			t.Parallel()
			m := newMockModel(t, textReply("42"))
			ctx, cancel := context.WithTimeout(t.Context(), agentTimeout)
			defer cancel()
			cmd := exec.CommandContext(ctx, agentBin, "--config", writeConfig(t, m.config("")), "question")
			cmd.Env = cleanEnv()
			reader, writer := fullPipe(t)
			cmd.Stderr = writer
			stdout, err := cmd.StdoutPipe()
			if err != nil {
				t.Fatal(err)
			}
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			_ = writer.Close()
			if _, err := stdout.Read(make([]byte, 1)); err != nil {
				t.Error(err)
			}
			time.Sleep(200 * time.Millisecond) // Until the agent waits for stderr.
			if err := cmd.Process.Signal(syscall.SIGTERM); err != nil {
				t.Error(err)
			}
			time.Sleep(wait * time.Millisecond)
			text, err := io.ReadAll(reader)
			if err != nil {
				t.Error(err)
			}
			_ = cmd.Wait()
			if n := strings.Count(string(text), "total steps="); n > 1 {
				t.Errorf("stderr = %q, want at most one total line", strings.TrimLeft(string(text), "x"))
			}
		})
	}
}
