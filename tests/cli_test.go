package tests

import (
	"strings"
	"testing"
)

func TestCLI_NoArgumentsIsWrongUsage(t *testing.T) {
	got := runAgent(t)
	if got.exitCode != 2 {
		t.Errorf("exit code = %d, want 2", got.exitCode)
	}
	if got.stdout != "" {
		t.Errorf("stdout = %q, want it empty", got.stdout)
	}
	line, rest, ended := strings.Cut(got.stderr, "\n")
	if !strings.HasPrefix(line, "error: ") || !ended || rest != "" {
		t.Errorf("stderr = %q, want one line that starts with \"error: \"", got.stderr)
	}
}
