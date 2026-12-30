// Package tests runs a finished Leanvik program from outside. It works for every language version,
// because it knows the program only through the environment variable LEANVIK_BIN.
package tests

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"
)

// agentTimeout is the time limit for one run of the agent in a test.
const agentTimeout = 10 * time.Second

// outputGrace is how long the output may stay open after the program ended.
const outputGrace = time.Second

// maxOutput is how many bytes of stdout, and of stderr, a program may print in a test.
const maxOutput = 10 << 20

// errOutputOpen means that the program ended, but a process that it started still has its output open.
var errOutputOpen = errors.New("another process still has the output open")

// errOutputTooLarge means that the program printed more than maxOutput.
var errOutputTooLarge = errors.New("too much output")

// agentBin is the path of the program to test.
var agentBin string

func TestMain(m *testing.M) {
	if os.Getenv(helperVariable) != "" {
		os.Exit(startOtherSession())
	}
	agentBin = os.Getenv("LEANVIK_BIN")
	if err := checkBin(agentBin); err != nil {
		fmt.Fprintln(os.Stderr, "LEANVIK_BIN:", err)
		os.Exit(1)
	}
	os.Exit(m.Run())
}

// checkBin reports why path can't be the program to test.
func checkBin(path string) error {
	if path == "" {
		return errors.New("not set")
	}
	// Go runs the tests in this folder, so a relative path would start here.
	if !filepath.IsAbs(path) {
		return fmt.Errorf("%s: must be an absolute path", path)
	}
	info, err := os.Stat(path)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() || info.Mode().Perm()&0o111 == 0 {
		return fmt.Errorf("%s: not an executable file", path)
	}
	return nil
}

// result is what a finished program left behind.
type result struct {
	stdout   string
	stderr   string
	exitCode int
	maxRSS   int64 // The most memory that the program had, in bytes.
}

// run starts bin with this input and environment, and waits until it ends. If env is nil, the program
// gets the environment of the tests. An exit code other than 0 is a result, not an error. A process
// that still has the output open afterwards is an error.
func run(ctx context.Context, stdin io.Reader, env []string, bin string, args ...string) (result, error) {
	stdout, err := newCapture()
	if err != nil {
		return result{}, err
	}
	stderr, err := newCapture()
	if err != nil {
		_, _ = stdout.finish(time.Now())
		return result{}, err
	}

	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Stdin = stdin
	cmd.Env = env
	cmd.Stdout = stdout.writer
	cmd.Stderr = stderr.writer
	runErr := cmd.Run()
	deadline := time.Now().Add(outputGrace)
	outText, outErr := stdout.finish(deadline)
	errText, errErr := stderr.finish(deadline)

	if err := errors.Join(ctx.Err(), outErr, errErr); err != nil {
		return result{}, fmt.Errorf("running %s: %w", bin, err)
	}
	var exitErr *exec.ExitError
	if runErr != nil && !errors.As(runErr, &exitErr) {
		return result{}, fmt.Errorf("running %s: %w", bin, runErr)
	}
	return result{
		stdout:   outText,
		stderr:   errText,
		exitCode: cmd.ProcessState.ExitCode(),
		maxRSS:   maxRSS(cmd.ProcessState),
	}, nil
}

// maxRSS returns the most memory that a finished program had, in bytes.
func maxRSS(state *os.ProcessState) int64 {
	usage, ok := state.SysUsage().(*syscall.Rusage)
	if !ok {
		return 0
	}
	if runtime.GOOS == "darwin" {
		return usage.Maxrss
	}
	return usage.Maxrss * 1024 // Linux counts in KiB.
}

// capture collects one output of a program through a pipe. A buffer in exec.Cmd would be shorter,
// but if the exit code isn't 0, Cmd doesn't report that the output is still open.
type capture struct {
	reader, writer *os.File
	text           bytes.Buffer
	done           chan error
}

func newCapture() (*capture, error) {
	reader, writer, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	c := &capture{reader: reader, writer: writer, done: make(chan error, 1)}
	go func() {
		_, err := c.text.ReadFrom(io.LimitReader(reader, maxOutput+1))
		if c.text.Len() > maxOutput {
			err = errOutputTooLarge
			_ = reader.Close() // The program can't write any more, so it doesn't wait for us.
		}
		c.done <- err
	}()
	return c, nil
}

// finish returns the output after the program ended. The pipe ends when the last process closes it,
// so a process that still has it open at the deadline is reported.
func (c *capture) finish(deadline time.Time) (string, error) {
	_ = c.writer.Close()
	deadlineErr := c.reader.SetReadDeadline(deadline)
	if deadlineErr != nil {
		_ = c.reader.Close() // Without a deadline, the read could wait forever.
	}
	err := <-c.done
	_ = c.reader.Close()
	if errors.Is(err, os.ErrDeadlineExceeded) {
		return "", errOutputOpen
	}
	if err != nil {
		return "", err
	}
	return c.text.String(), nil
}

// runAgent runs the program to test with empty stdin.
func runAgent(t *testing.T, args ...string) result {
	t.Helper()
	return runAgentStdin(t, "", args...)
}

// runAgentStdin runs the program to test with this text as stdin.
func runAgentStdin(t *testing.T, stdin string, args ...string) result {
	t.Helper()
	return runAgentWith(t, stdin, nil, args...)
}

// runAgentWith runs the program to test with this text as stdin and additional environment variables,
// and fails the test if it doesn't end in time.
func runAgentWith(t *testing.T, stdin string, env []string, args ...string) result {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), agentTimeout)
	defer cancel()

	got, err := run(ctx, strings.NewReader(stdin), append(cleanEnv(), env...), agentBin, args...)
	if err != nil {
		t.Fatal(err)
	}
	return got
}

// cleanEnv returns the environment of the tests without the variables that change what the agent does:
// a real API key, and proxies, which could get the requests to the mock servers.
func cleanEnv() []string {
	return slices.DeleteFunc(os.Environ(), func(variable string) bool {
		name, _, _ := strings.Cut(variable, "=")
		switch strings.ToUpper(name) {
		case "LLM_API_KEY", "HTTP_PROXY", "HTTPS_PROXY", "ALL_PROXY":
			return true
		}
		return false
	})
}
