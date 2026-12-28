package tests

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// minimalConfig has only the required settings. Text before it is at the top level, text after it is
// in [model].
const minimalConfig = `system_prompt = "You answer questions."

[model]
base_url = "http://localhost:8000/v1"
name = "my-model"
`

// writeConfig writes the settings to a new file and returns its path.
func writeConfig(t *testing.T, text string) string {
	t.Helper()
	// Not t.TempDir: its path has the name of the test. An error starts with the path, so a test that
	// looks for a word in the error could find it there.
	dir, err := os.MkdirTemp("", "leanvik")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	path := filepath.Join(dir, "agent.toml")
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// runWithConfig runs the agent with these settings and a simple task.
func runWithConfig(t *testing.T, text string) result {
	t.Helper()
	return runAgent(t, "--config", writeConfig(t, text), "question")
}

func TestSettings_FileErrors(t *testing.T) {
	dir := t.TempDir()
	for name, path := range map[string]string{
		"missing": filepath.Join(dir, "missing.toml"),
		"folder":  dir,
	} {
		t.Run(name, func(t *testing.T) {
			wantUsageError(t, runAgent(t, "--config", path, "question"), path)
		})
	}
}

func TestSettings_Invalid(t *testing.T) {
	tests := []struct {
		name   string
		config string
		want   []string
	}{
		{"unknown key", "max_stepz = 5\n" + minimalConfig, []string{"max_stepz", "line 1"}},
		{"unknown key in model", minimalConfig + "tiemout = 5\n", []string{"tiemout", "line 6"}},
		{"unknown key in mcp", minimalConfig + "[mcp.crm]\nurll = \"x\"\n", []string{"urll", "line 7"}},
		{"no system prompt", strings.Replace(minimalConfig, "system_prompt", "#", 1), []string{"system_prompt"}},
		{"no model address", strings.Replace(minimalConfig, "base_url", "#", 1), []string{"base_url"}},
		{"no model name", strings.Replace(minimalConfig, "name", "#", 1), []string{"name"}},
		{"text instead of a number", "max_steps = \"5\"\n" + minimalConfig, []string{"line 1"}},
		{"negative number", "max_steps = -1\n" + minimalConfig, []string{"line 1"}},
		{"key twice", "max_steps = 1\nmax_steps = 2\n" + minimalConfig, []string{"line 2"}},
		{"line break in a key", `"a\nb" = 1` + "\n" + minimalConfig, []string{"unknown field"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			wantUsageError(t, runWithConfig(t, tt.config), tt.want...)
		})
	}
}

// Someone could put the API key into the file. The error must not show it, because stderr often ends
// up in a log.
func TestSettings_KeepsSecretOutOfError(t *testing.T) {
	got := runWithConfig(t, "api_key = \"sk-secret\"\n"+minimalConfig)
	wantUsageError(t, got, "api_key")
	if strings.Contains(got.stderr, "sk-secret") {
		t.Errorf("stderr = %q, want it without the value", got.stderr)
	}
}
