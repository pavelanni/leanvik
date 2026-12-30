package tests

import (
	"os"
	"os/exec"
	"strings"
	"testing"
)

// notYet is in every error about a setting that needs a part of the agent that doesn't exist yet.
const notYet = " yet"

// errorLine checks the result of wrong usage or settings: exit code 2, and one error line that has
// all parts. It returns the line.
func errorLine(t *testing.T, got result, parts ...string) string {
	t.Helper()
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
	for _, part := range parts {
		if !strings.Contains(line, part) {
			t.Errorf("error line = %q, want it to contain %q", line, part)
		}
	}
	return line
}

// wantUsageError checks that the agent refused the input because it is wrong, and not only because
// a part of the agent doesn't exist yet.
func wantUsageError(t *testing.T, got result, parts ...string) {
	t.Helper()
	if line := errorLine(t, got, parts...); strings.Contains(line, notYet) {
		t.Errorf("error line = %q, want an error about the input", line)
	}
}

// wantNotYet checks that the input was accepted, but needs a part that doesn't exist yet.
func wantNotYet(t *testing.T, got result, parts ...string) {
	t.Helper()
	errorLine(t, got, append(parts, notYet)...)
}

func TestCLI_WrongUsage(t *testing.T) {
	path := writeConfig(t, minimalConfig)
	tests := []struct {
		name string
		args []string
		want string
	}{
		{"no arguments", nil, "--config"},
		{"no task", []string{"--config", path}, "task"},
		{"no config", []string{"question"}, "--config"},
		{"no path", []string{"--config"}, "--config"},
		{"config twice", []string{"--config", path, "--config", path, "question"}, "--config"},
		{"two tasks", []string{"--config", path, "one", "two"}, "task"},
		{"unknown option", []string{"--config", path, "--verbose"}, "--verbose"},
		{"config with an equals sign", []string{"--config=" + path, "question"}, "--config <file>"},
		{"help", []string{"--help"}, "--config <file> <task>"},
		{"empty path", []string{"--config", "", "question"}, "--config"},
		{"empty task", []string{"--config", path, ""}, "task"},
		{"task of whitespace", []string{"--config", path, " \n"}, "task"},
		{"task that isn't UTF-8", []string{"--config", path, "\xff"}, "UTF-8"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			wantUsageError(t, runAgent(t, tt.args...), tt.want)
		})
	}
}

func TestCLI_AcceptsBothOrders(t *testing.T) {
	m := newMockModel(t, textReply("42"), textReply("42"))
	path := writeConfig(t, m.config(""))
	wantAnswer(t, runAgent(t, "--config", path, "question"), "42\n")
	wantAnswer(t, runAgent(t, "question", "--config", path), "42\n")
}

func TestCLI_TaskFromStdin(t *testing.T) {
	m := newMockModel(t, textReply("42"))
	path := writeConfig(t, m.config(""))
	wantAnswer(t, runAgentStdin(t, "question\n", "--config", path, "-"), "42\n")
	messages := m.request(t, 0).body["messages"].([]any)
	if got := messages[1].(map[string]any)["content"]; got != "question\n" {
		t.Errorf("task = %q, want it unchanged", got)
	}

	tests := []struct {
		name  string
		stdin string
		want  string
	}{
		{"empty", "", "task"},
		{"whitespace", " \n", "task"},
		{"not UTF-8", "\xff", "UTF-8"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			wantUsageError(t, runAgentStdin(t, tt.stdin, "--config", path, "-"), tt.want)
		})
	}
}

// If nobody reads stderr any more, the exit code must still be right.
func TestCLI_ClosedStderr(t *testing.T) {
	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	_ = reader.Close()
	defer func() { _ = writer.Close() }()

	cmd := exec.CommandContext(t.Context(), agentBin)
	cmd.Stderr = writer
	_ = cmd.Run() // The exit code below shows every failure.
	if got := cmd.ProcessState.ExitCode(); got != 2 {
		t.Errorf("exit code = %d, want 2", got)
	}
}

// If the answer can't be printed, the task failed.
func TestCLI_ClosedStdout(t *testing.T) {
	m := newMockModel(t, textReply("42"))
	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	_ = reader.Close()
	defer func() { _ = writer.Close() }()

	cmd := exec.CommandContext(t.Context(), agentBin, "--config", writeConfig(t, m.config("")), "question")
	cmd.Env = cleanEnv()
	cmd.Stdout = writer
	_ = cmd.Run() // The exit code below shows every failure.
	if got := cmd.ProcessState.ExitCode(); got != 1 {
		t.Errorf("exit code = %d, want 1", got)
	}
}
