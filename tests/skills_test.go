package tests

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"syscall"
	"testing"
)

// createSkill writes a SKILL.md with this header, and a text after it.
func createSkill(t *testing.T, skills, folder, header string) {
	t.Helper()
	createFolder(t, filepath.Join(skills, folder))
	createFile(t, filepath.Join(skills, folder, "SKILL.md"), "---\n"+header+"\n---\n\nThe instructions.\n")
}

// realPath returns the path without symbolic links. On macOS, temporary folders are behind one.
func realPath(t *testing.T, path string) string {
	t.Helper()
	path, err := filepath.EvalSymlinks(path)
	if err != nil {
		t.Fatal(err)
	}
	return path
}

// runWithSkills runs the agent for one answer, and returns its system prompt and what it printed.
func runWithSkills(t *testing.T, skills string) (string, result) {
	t.Helper()
	m := newMockModel(t, textReply("42"))
	got := runWithConfig(t, fmt.Sprintf("skills_dir = %q\n", skills)+workspaceConfig(m, t.TempDir(), "read_file"))
	wantAnswer(t, got, "42\n")
	if names := toolNames(t, m.request(t, 0)); !reflect.DeepEqual(names, []string{"read_file"}) {
		t.Errorf("tools = %v, want only read_file", names)
	}
	prompt, _ := m.request(t, 0).messages(t)[0]["content"].(string)
	return prompt, got
}

// skillLine is how the system prompt describes a skill.
func skillLine(t *testing.T, skills, folder, name, description string) string {
	t.Helper()
	return fmt.Sprintf("\n- %s: %s File: %s\n", name, description, filepath.Join(realPath(t, skills), folder, "SKILL.md"))
}

func TestR18_PromptListsSkills(t *testing.T) {
	skills := t.TempDir()
	createSkill(t, skills, "a", "name: tables\ndescription: Makes tables.")
	createSkill(t, skills, "report", "name: report\ndescription: Writes reports.")
	prompt, _ := runWithSkills(t, skills)

	rest, ok := strings.CutPrefix(prompt, systemPrompt)
	first := strings.Index(rest, skillLine(t, skills, "report", "report", "Writes reports."))
	second := strings.Index(rest, skillLine(t, skills, "a", "tables", "Makes tables."))
	if !ok || first < 0 || second < first {
		t.Errorf("prompt = %q, want the prompt from the settings, then report, then tables", prompt)
	}
	if !strings.Contains(rest, "read_file") {
		t.Errorf("prompt = %q, want it to name read_file", prompt)
	}
	if strings.Contains(prompt, "The instructions") {
		t.Errorf("prompt = %q, want it without the text of the skills", prompt)
	}
}

func TestR18_NoSkills(t *testing.T) {
	prompt, got := runWithSkills(t, t.TempDir())
	wantWarnings(t, got, 0)
	if prompt != systemPrompt {
		t.Errorf("prompt = %q, want only the one from the settings", prompt)
	}
}

func TestR19_ReadsFilesOfSkill(t *testing.T) {
	skills := t.TempDir()
	createSkill(t, skills, "report", "name: report\ndescription: Writes reports.")
	createFolder(t, filepath.Join(skills, "report", "references"))
	createFolder(t, filepath.Join(skills, "report", "references", "a"))
	createFile(t, filepath.Join(skills, "report", "references", "a", "b.md"), "Use blue.")
	top := fmt.Sprintf("skills_dir = %q\n", skills)
	for path, want := range map[string]string{
		"SKILL.md":          "---\nname: report\ndescription: Writes reports.\n---\n\nThe instructions.\n",
		"references/a/b.md": "Use blue.",
	} {
		full := filepath.Join(realPath(t, skills), "report", path)
		if text := readFile(t, top, t.TempDir(), map[string]any{"path": full}); text != want {
			t.Errorf("%s = %q, want %q", path, text, want)
		}
	}
}

func TestR20_Descriptions(t *testing.T) {
	for name, tt := range map[string]struct{ header, want string }{
		"plain":           {"name: x\ndescription: Writes reports.", "Writes reports."},
		"single quotes":   {"name: x\ndescription: 'Use when: it''s late.'", "Use when: it's late."},
		"double quotes":   {"name: \"x\"\ndescription: \"Use when: \\\"now\\\".\"", `Use when: "now".`},
		"folded":          {"name: x\ndescription: >\n  Writes\n  reports.\n\n  Also tables.", "Writes reports. Also tables."},
		"folded, no end":  {"name: x\ndescription: >-\n  Writes\n  reports.", "Writes reports."},
		"line by line":    {"name: x\ndescription: |\n  Writes\n  reports.", "Writes reports."},
		"plain, two":      {"name: x\ndescription: Writes\n  reports.", "Writes reports."},
		"Windows":         {"name: x\r\ndescription: >\r\n  Writes\r\n  reports.\r", "Writes reports."},
		"byte order mark": {"", "Hi."},
		"comment":         {"# A comment\nname: x # another\ndescription: Writes reports. # more", "Writes reports."},
		"control":         {`name: x` + "\n" + `description: "Writes\e reports."`, "Writes reports."},
		"other fields":    {"license: MIT\nmetadata:\n  a: [1, {b: 2}]\n  name: y\nname: x\nallowed-tools: Bash(git:*) Read\ndescription: Writes reports.", "Writes reports."},
		"a number":        {"name: x\ndescription: 2027", "2027"},
		"looks like more": {"name: x\ndescription: Writes --- reports.", "Writes --- reports."},
	} {
		t.Run(name, func(t *testing.T) {
			skills := t.TempDir()
			createSkill(t, skills, "x", tt.header)
			if name == "byte order mark" {
				createFile(t, filepath.Join(skills, "x", "SKILL.md"), "\ufeff---\nname: x\ndescription: Hi.\n---\n")
			}
			prompt, got := runWithSkills(t, skills)
			wantWarnings(t, got, 0)
			if line := skillLine(t, skills, "x", "x", tt.want); !strings.Contains(prompt, line) {
				t.Errorf("prompt = %q, want it to contain %q", prompt, line)
			}
		})
	}
}

func TestR21_InvalidSkills(t *testing.T) {
	file := func(text string) func(*testing.T, string) {
		return func(t *testing.T, path string) { createFile(t, path, text) }
	}
	for name, tt := range map[string]struct {
		create func(t *testing.T, path string)
		want   string
	}{
		"no name":           {file("---\ndescription: Bad.\n---\n"), "missing name"},
		"no description":    {file("---\nname: bad\n---\n"), "missing description"},
		"empty name":        {file("---\nname: ''\ndescription: Bad.\n---\n"), "missing name"},
		"empty description": {file("---\nname: bad\ndescription: ' '\n---\n"), "missing description"},
		"empty header":      {file("---\n---\n"), "missing name"},
		"no header":         {file("# Bad\n"), "header"},
		"empty file":        {file(""), "header"},
		"header not closed": {file("---\nname: bad\ndescription: Bad.\n"), "header"},
		"not YAML":          {file("---\nname: bad\ndescription: Use when: secret\n---\n"), "line 3"},
		"a list":            {file("---\n- bad\n---\n"), "missing name"},
		"aliases":           {file("---\nname: bad\ndescription: &a Bad.\nmore: [*a, *a]\n---\n"), "alias"},
		"deep, brackets":    {file("---\nname: bad\ndescription: Bad.\nmore: " + strings.Repeat("[", 30_000) + strings.Repeat("]", 30_000) + "\n---\n"), "header"},
		"deep, hyphens":     {file("---\nname: bad\ndescription: Bad.\nmore:\n  " + strings.Repeat("- ", 30_000) + "x\n---\n"), "header"},
		"late end":          {file("---\nname: bad\ndescription: Bad.\n" + strings.Repeat("# x\n", 20_000) + "---\n"), "header"},
		"no file":           {func(*testing.T, string) {}, "No such file"},
		"a folder":          {createFolder, "not a regular file"},
		"named pipe": {func(t *testing.T, path string) {
			if err := syscall.Mkfifo(path, 0o600); err != nil {
				t.Fatal(err)
			}
		}, "not a regular file"},
		"link to outside": {func(t *testing.T, path string) {
			outside := filepath.Join(t.TempDir(), "SKILL.md")
			createFile(t, outside, "---\nname: bad\ndescription: Bad.\n---\n")
			createLink(t, outside, path)
		}, "outside"},
		"link to nothing":  {func(t *testing.T, path string) { createLink(t, "/missing/SKILL.md", path) }, "No such file"},
		"link to a device": {func(t *testing.T, path string) { createLink(t, "/dev/null", path) }, "not a regular file"},
	} {
		t.Run(name, func(t *testing.T) {
			skills := t.TempDir()
			createFolder(t, filepath.Join(skills, "bad"))
			tt.create(t, filepath.Join(skills, "bad", "SKILL.md"))
			createSkill(t, skills, "good", "name: good\ndescription: Good.")
			prompt, got := runWithSkills(t, skills)
			wantWarnings(t, got, 1, filepath.Join(skills, "bad", "SKILL.md")+": ", tt.want)
			if strings.Contains(got.stderr, "secret") {
				t.Errorf("stderr = %q, want it without the text of the file", got.stderr)
			}
			if !strings.Contains(prompt, "- good: ") || strings.Contains(strings.ToLower(prompt), "bad") {
				t.Errorf("prompt = %q, want only the skill good", prompt)
			}
		})
	}
}

func TestR21_OtherName(t *testing.T) {
	skills := t.TempDir()
	createSkill(t, skills, "a", "name: report\ndescription: One.")
	createSkill(t, skills, "report", "name: report\ndescription: Two.")
	createSkill(t, skills, "z", "name: \"two\\nlines\"\ndescription: Three.")
	prompt, got := runWithSkills(t, skills)
	for _, line := range []string{
		skillLine(t, skills, "a", "report", "One."),
		skillLine(t, skills, "report", "report", "Two."),
		skillLine(t, skills, "z", "two lines", "Three."),
	} {
		if !strings.Contains(prompt, line) {
			t.Errorf("prompt = %q, want it to contain %q", prompt, line)
		}
	}
	wantWarnings(t, got, 2, "folder")
	if want := filepath.Join(skills, "a", "SKILL.md") + ": "; !strings.Contains(got.stderr, want) {
		t.Errorf("stderr = %q, want it to contain %q", got.stderr, want)
	}
}

// A line break in the path would split the line in the prompt.
func TestR21_FolderWithLineBreak(t *testing.T) {
	skills := t.TempDir()
	createSkill(t, skills, "a\nb", "name: x\ndescription: X.")
	prompt, got := runWithSkills(t, skills)
	wantWarnings(t, got, 1, "path")
	if prompt != systemPrompt {
		t.Errorf("prompt = %q, want no skills", prompt)
	}
}

// Only the header counts, however large the file is.
func TestR21_LargeSkill(t *testing.T) {
	skills := t.TempDir()
	createSkill(t, skills, "x", "name: x\ndescription: X.")
	if err := os.Truncate(filepath.Join(skills, "x", "SKILL.md"), 200<<20); err != nil {
		t.Fatal(err)
	}
	prompt, got := runWithSkills(t, skills)
	wantWarnings(t, got, 0)
	if line := skillLine(t, skills, "x", "x", "X."); !strings.Contains(prompt, line) {
		t.Errorf("prompt = %q, want it to contain %q", prompt, line)
	}
	if got.maxRSS > 100<<20 {
		t.Errorf("the agent used %d MiB, want less than 100", got.maxRSS>>20)
	}
}

func TestR21_IgnoresOtherFiles(t *testing.T) {
	skills := t.TempDir()
	createFile(t, filepath.Join(skills, "README.md"), "Our skills")
	createFolder(t, filepath.Join(skills, ".git"))
	prompt, got := runWithSkills(t, skills)
	wantWarnings(t, got, 0)
	if prompt != systemPrompt {
		t.Errorf("prompt = %q, want no skills", prompt)
	}
}

// Kubernetes mounts a ConfigMap like this, so that it can replace all files at once.
func TestR21_ConfigMapLinks(t *testing.T) {
	skills := t.TempDir()
	createFolder(t, filepath.Join(skills, "..2027"))
	createSkill(t, filepath.Join(skills, "..2027"), "report", "name: report\ndescription: Writes reports.")
	createLink(t, "..2027", filepath.Join(skills, "..data"))
	createLink(t, filepath.Join("..data", "report"), filepath.Join(skills, "report"))
	prompt, got := runWithSkills(t, skills)
	wantWarnings(t, got, 0)
	// Not the path in ..2027, because that folder can disappear during a task.
	if line := skillLine(t, skills, "report", "report", "Writes reports."); !strings.Contains(prompt, line) {
		t.Errorf("prompt = %q, want it to contain %q", prompt, line)
	}
}

func TestR21_WarningsOnlyWithTask(t *testing.T) {
	skills := t.TempDir()
	createFolder(t, filepath.Join(skills, "bad"))
	config := fmt.Sprintf("skills_dir = %q\nallowed_tools = [\"read_file\"]\n", skills) + minimalConfig
	wantUsageError(t, runAgentStdin(t, " ", "--config", writeConfig(t, config), "-"), "empty")
}

func TestR22_SkillsNeedReadFile(t *testing.T) {
	config := fmt.Sprintf("skills_dir = %q\nallowed_tools = [\"exec\"]\n", t.TempDir()) + minimalConfig
	wantUsageError(t, runWithConfig(t, config), "skills_dir", "read_file")
}

func TestSettings_SkillsFolder(t *testing.T) {
	dir := t.TempDir()
	createFile(t, filepath.Join(dir, "file"), "")
	for name, path := range map[string]string{
		"missing": filepath.Join(dir, "missing"),
		"a file":  filepath.Join(dir, "file"),
		"empty":   "",
	} {
		t.Run(name, func(t *testing.T) {
			config := fmt.Sprintf("skills_dir = %q\nallowed_tools = [\"read_file\"]\n", path) + minimalConfig
			wantUsageError(t, runWithConfig(t, config), "skills_dir")
		})
	}
}

func TestR15_SkillsAreReadOnly(t *testing.T) {
	skills := t.TempDir()
	createSkill(t, skills, "report", "name: report\ndescription: Writes reports.")
	path := filepath.Join(realPath(t, skills), "report", "SKILL.md")
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	m := newMockModel(t, toolReply(write("a", path, "changed"), write("b", path+"2", "new")), textReply("done"))
	got := runWithConfig(t, fmt.Sprintf("skills_dir = %q\n", skills)+workspaceConfig(m, t.TempDir(), "read_file", "write_file"))
	wantAnswer(t, got, "done\n")
	results := toolResults(t, m.request(t, 1))
	if len(results) != 2 {
		t.Fatalf("results = %v, want 2", results)
	}
	for _, r := range results {
		wantFailedCall(t, r.text, "outside")
	}
	wantFile(t, path, string(before))
	wantNoFile(t, path+"2")
}

// With the default workspace, a skills folder next to the settings is inside of it.
func TestR15_SkillsInWorkspaceAreReadOnly(t *testing.T) {
	dir := t.TempDir()
	skills := filepath.Join(dir, "skills")
	createFolder(t, skills)
	createSkill(t, skills, "report", "name: report\ndescription: Writes reports.")
	createLink(t, "skills", filepath.Join(dir, "link"))
	m := newMockModel(t,
		toolReply(write("a", "skills/report/SKILL.md", "x"), write("b", "skills/new/SKILL.md", "x"), write("c", "link/x", "x"), write("d", "skills2", "x")),
		textReply("done"))
	got := runWithConfig(t, fmt.Sprintf("skills_dir = %q\n", skills)+workspaceConfig(m, dir, "read_file", "write_file"))
	wantAnswer(t, got, "done\n")
	results := toolResults(t, m.request(t, 1))
	if len(results) != 4 {
		t.Fatalf("results = %v, want 4", results)
	}
	for _, r := range results[:3] {
		wantFailedCall(t, r.text, "skills folder")
	}
	wantFile(t, filepath.Join(skills, "report", "SKILL.md"), "---\nname: report\ndescription: Writes reports.\n---\n\nThe instructions.\n")
	wantNoFile(t, filepath.Join(skills, "new"))
	wantNoFile(t, filepath.Join(skills, "x"))
	wantFile(t, filepath.Join(dir, "skills2"), "x")
}

func TestR15_SkillsStayInside(t *testing.T) {
	parent := realPath(t, t.TempDir())
	skills := filepath.Join(parent, "skills")
	createFolder(t, skills)
	createSkill(t, skills, "report", "name: report\ndescription: Writes reports.")
	createFile(t, filepath.Join(parent, "secret.txt"), "secret")
	createFolder(t, filepath.Join(parent, "skills2"))
	createFile(t, filepath.Join(parent, "skills2", "secret.txt"), "secret")
	createLink(t, filepath.Join(parent, "secret.txt"), filepath.Join(skills, "report", "link"))
	for _, path := range []string{"../secret.txt", "../skills2/secret.txt", "report/link"} {
		full := skills + "/" + path
		text := readFile(t, fmt.Sprintf("skills_dir = %q\n", skills), t.TempDir(), map[string]any{"path": full})
		wantFailedCall(t, text, "outside")
	}
}

// On macOS, "skills" and "Skills" are usually the same folder, and so are two forms of an accented letter.
func TestR15_OtherSpellingOfSkillsFolder(t *testing.T) {
	for folder, other := range map[string]string{"Skills": "skills", "caf\u00e9": "cafe\u0301"} {
		t.Run(folder, func(t *testing.T) {
			dir := realPath(t, t.TempDir())
			createFolder(t, filepath.Join(dir, folder))
			if _, err := os.Stat(filepath.Join(dir, other)); err != nil {
				t.Skip("these are two different names on this file system")
			}
			skills := filepath.Join(dir, folder)
			createSkill(t, skills, "report", "name: report\ndescription: Writes reports.")
			top := fmt.Sprintf("skills_dir = %q\n", skills)

			m := newMockModel(t, toolReply(write("a", other+"/report/SKILL.md", "x"), write("b", other+"/new", "x")), textReply("done"))
			wantAnswer(t, runWithConfig(t, top+workspaceConfig(m, dir, "read_file", "write_file")), "done\n")
			for _, r := range toolResults(t, m.request(t, 1)) {
				wantFailedCall(t, r.text, "skills folder")
			}
			wantNoFile(t, filepath.Join(skills, "new"))

			text := readFile(t, top, t.TempDir(), map[string]any{"path": filepath.Join(dir, other, "report", "SKILL.md")})
			if !strings.Contains(text, "The instructions.") {
				t.Errorf("result = %q, want the text of the skill", text)
			}
		})
	}
}
