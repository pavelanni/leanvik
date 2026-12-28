// Package tests runs a finished Leanvik program from outside. It works for every language version,
// because it knows the program only through the environment variable LEANVIK_BIN.
package tests

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

// agentTimeout is the time limit for one run of the agent in a test.
const agentTimeout = 10 * time.Second

// agentBin is the path of the program to test.
var agentBin string

func TestMain(m *testing.M) {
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
}

// run starts bin and waits until it ends. An exit code other than 0 is a result, not an error.
func run(ctx context.Context, bin string, args ...string) (result, error) {
	var stdout, stderr bytes.Buffer
	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	// Without this, Run waits for every process that still has the output open.
	cmd.WaitDelay = time.Second

	err := cmd.Run()
	if ctx.Err() != nil {
		return result{}, fmt.Errorf("running %s: %w", bin, ctx.Err())
	}
	var exitErr *exec.ExitError
	if err != nil && !errors.As(err, &exitErr) {
		return result{}, fmt.Errorf("running %s: %w", bin, err)
	}
	return result{
		stdout:   stdout.String(),
		stderr:   stderr.String(),
		exitCode: cmd.ProcessState.ExitCode(),
	}, nil
}

// runAgent runs the program to test, and fails the test if it doesn't end in time.
func runAgent(t *testing.T, args ...string) result {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), agentTimeout)
	defer cancel()

	got, err := run(ctx, agentBin, args...)
	if err != nil {
		t.Fatal(err)
	}
	return got
}
