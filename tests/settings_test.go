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

// Someone could put a secret into the file. The error must not show it, because stderr often ends up
// in a log.
func TestSettings_KeepsSecretOutOfError(t *testing.T) {
	tests := []struct{ name, config, want string }{
		{"unknown key", "api_key = \"sk-secret\"\n" + minimalConfig, "api_key"},
		{"command as text", minimalConfig + "[mcp.crm]\ncommand = \"crm --key sk-secret\"\n", "line 7"},
		{"text with the word expected", minimalConfig + "[mcp.crm]\ncommand = \"a, expected sk-secret\"\n", "line 7"},
		{"token as a server", minimalConfig + "[mcp]\ntoken = \"sk-secret\"\n", "line 7"},
		{"text instead of a number", "max_steps = \"sk-secret\"\n" + minimalConfig, "line 1"},
		{"text without quotes", "api_key = sk-secret\n" + minimalConfig, "line 1"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := runWithConfig(t, tt.config)
			wantUsageError(t, got, tt.want)
			if strings.Contains(got.stderr, "sk-secret") {
				t.Errorf("stderr = %q, want it without the value", got.stderr)
			}
		})
	}
}

// A path doesn't have to be valid UTF-8. The file is missing, because macOS can't create such a name.
func TestSettings_PathWithoutUTF8(t *testing.T) {
	path := filepath.Join(t.TempDir(), "\xffagent.toml")
	wantUsageError(t, runAgent(t, "--config", path, "question"), "agent.toml")
}

// Wrong settings are reported without waiting for the task from stdin.
func TestSettings_CheckedBeforeStdin(t *testing.T) {
	path := writeConfig(t, "max_stepz = 5\n"+minimalConfig)
	wantUsageError(t, runAgentStdin(t, "", "--config", path, "-"), "max_stepz")
}

func TestSettings_EmptyText(t *testing.T) {
	tests := []struct{ key, line string }{
		{"system_prompt", `system_prompt = "You answer questions."`},
		{"model.base_url", `base_url = "http://localhost:8000/v1"`},
		{"model.name", `name = "my-model"`},
	}
	for _, tt := range tests {
		for _, value := range []string{`""`, `" "`} {
			t.Run(tt.key+"="+value, func(t *testing.T) {
				name, _, _ := strings.Cut(tt.line, " = ")
				config := strings.Replace(minimalConfig, tt.line, name+" = "+value, 1)
				wantUsageError(t, runWithConfig(t, config), tt.key)
			})
		}
	}
}

func TestSettings_LimitOfZero(t *testing.T) {
	tests := []struct{ key, config string }{
		{"max_steps", "max_steps = 0\n" + minimalConfig},
		{"exec_timeout_seconds", "exec_timeout_seconds = 0\n" + minimalConfig},
		{"mcp_timeout_seconds", "mcp_timeout_seconds = 0\n" + minimalConfig},
		{"max_result_bytes", "max_result_bytes = 0\n" + minimalConfig},
		{"model.timeout_seconds", minimalConfig + "timeout_seconds = 0\n"},
	}
	for _, tt := range tests {
		t.Run(tt.key, func(t *testing.T) {
			wantUsageError(t, runWithConfig(t, tt.config), tt.key)
		})
	}
}

func TestSettings_Workspace(t *testing.T) {
	file := writeConfig(t, "")
	for name, path := range map[string]string{
		"empty":   "",
		"missing": filepath.Join(filepath.Dir(file), "missing"),
		"file":    file,
	} {
		t.Run(name, func(t *testing.T) {
			got := runWithConfig(t, "workspace = \""+path+"\"\n"+minimalConfig)
			wantUsageError(t, got, "workspace")
			if path != "" && strings.Contains(got.stderr, path) {
				t.Errorf("stderr = %q, want it without the value", got.stderr)
			}
		})
	}
}

// The markers at the end of a result need some space.
func TestSettings_SmallestResult(t *testing.T) {
	got := runWithConfig(t, "max_result_bytes = 255\n"+minimalConfig)
	wantUsageError(t, got, "max_result_bytes", "256")

	m := newMockModel(t, textReply("42"))
	wantAnswer(t, runWithConfig(t, m.config("max_result_bytes = 256\n")), "42\n")
}

func TestSettings_MCPServers(t *testing.T) {
	const url = "url = \"http://localhost:9000/mcp\"\n"
	tests := []struct{ name, server, want string }{
		{"url and command", "[mcp.crm]\ncommand = [\"crm\"]\n" + url, "crm"},
		{"neither url nor command", "[mcp.crm]\n", "crm"},
		{"empty url", "[mcp.crm]\nurl = \"\"\n", "crm"},
		{"empty command", "[mcp.crm]\ncommand = []\n", "crm"},
		{"command without a program", "[mcp.crm]\ncommand = [\"\"]\n", "crm"},
		{"underscore in the name", "[mcp.my_crm]\n" + url, "my_crm"},
		{"space in the name", "[mcp.\"my crm\"]\n" + url, "my crm"},
		{"empty name", "[mcp.\"\"]\n" + url, "mcp"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			wantUsageError(t, runWithConfig(t, minimalConfig+tt.server), "mcp", tt.want)
		})
	}
}

func TestSettings_UnknownTool(t *testing.T) {
	const server = "[mcp.crm]\nurl = \"http://localhost:9000/mcp\"\n"
	tests := []struct{ name, tool, servers string }{
		{"typing mistake", "raed_file", ""},
		{"unknown server", "crm__find", ""},
		{"no tool after the server", "crm__", server},
		{"empty", "", server},
		{"no server before the tool", "__find", server},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			config := "allowed_tools = [\"" + tt.tool + "\"]\n" + minimalConfig + tt.servers
			got := runWithConfig(t, config)
			wantUsageError(t, got, "allowed_tools", tt.tool)
			if strings.Contains(got.stderr, "[mcp.]") {
				t.Errorf("stderr = %q, want no hint about a server without a name", got.stderr)
			}
		})
	}
}

// This test describes an unfinished agent: it stops if a setting needs a part that doesn't exist yet,
// instead of ignoring the setting. Each change that adds such a part removes its cases here.
func TestSettings_NotSupportedYet(t *testing.T) {
	tests := []struct{ key, config string }{
		{"exec", "allowed_tools = [\"write_file\", \"exec\"]\n" + minimalConfig},
		{"read_file", "allowed_tools = [\"read_file\"]\n" + minimalConfig},
		{"mcp", "allowed_tools = [\"crm__find\"]\n" + minimalConfig + "[mcp.crm]\ncommand = [\"crm\"]\n"},
		{"skills_dir", "skills_dir = \"skills\"\n" + minimalConfig},
		{"exec_timeout_seconds", "exec_timeout_seconds = 1\n" + minimalConfig},
		{"mcp_timeout_seconds", "mcp_timeout_seconds = 1\n" + minimalConfig},
		{"model.max_retries", minimalConfig + "max_retries = 0\n"},
		{"mcp", minimalConfig + "[mcp.my-crm2]\nurl = \"http://localhost:9000/mcp\"\n"},
		{"mcp", minimalConfig + "[mcp.crm]\ncommand = [\"crm\", \"--stdio\"]\n"},
	}
	for _, tt := range tests {
		t.Run(tt.key, func(t *testing.T) {
			wantNotYet(t, runWithConfig(t, tt.config), tt.key)
		})
	}
}
