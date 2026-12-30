package tests

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

// wantFile checks the whole content of a file.
func wantFile(t *testing.T, path, content string) {
	t.Helper()
	got, err := os.ReadFile(path)
	if err != nil {
		t.Error(err)
	} else if string(got) != content {
		t.Errorf("%s = %q, want %q", path, got, content)
	}
}

// wantNoFile checks that nothing has this path, not even a link.
func wantNoFile(t *testing.T, path string) {
	t.Helper()
	if _, err := os.Lstat(path); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("%s: error = %v, want that it doesn't exist", path, err)
	}
}

func createFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func createFolder(t *testing.T, path string) {
	t.Helper()
	if err := os.Mkdir(path, 0o700); err != nil {
		t.Fatal(err)
	}
}

func createLink(t *testing.T, target, path string) {
	t.Helper()
	if err := os.Symlink(target, path); err != nil {
		t.Fatal(err)
	}
}

// writeFile lets the model write a file and returns the result.
func writeFile(t *testing.T, dir, path, content string) string {
	t.Helper()
	text, _ := callTool(t, "", dir, "write_file", args(map[string]any{"path": path, "content": content}))
	return text
}

func TestWriteFile_Writes(t *testing.T) {
	dir := t.TempDir()
	createFile(t, filepath.Join(dir, "old.txt"), "a longer text")
	for name, path := range map[string]string{
		"new file":        "new.txt",
		"existing file":   "old.txt",
		"missing folders": "a/b/c.txt",
		"absolute path":   filepath.Join(dir, "absolute.txt"),
		"dots":            "./a/../dots.txt",
	} {
		t.Run(name, func(t *testing.T) {
			if got := writeFile(t, dir, path, "é\n"); strings.HasPrefix(got, "error:") || got == "" {
				t.Errorf("result = %q, want a confirmation", got)
			}
			if !filepath.IsAbs(path) {
				path = filepath.Join(dir, path)
			}
			wantFile(t, path, "é\n")
		})
	}
}

func TestWriteFile_Errors(t *testing.T) {
	dir := t.TempDir()
	createFolder(t, filepath.Join(dir, "folder"))
	createFile(t, filepath.Join(dir, "file"), "old")
	if err := syscall.Mkfifo(filepath.Join(dir, "pipe"), 0o600); err != nil {
		t.Fatal(err)
	}
	// Opening the pipe would wait until another program opens it too.
	for _, path := range []string{"", ".", "folder", "file/x", "pipe", "nul\x00"} {
		t.Run(path, func(t *testing.T) {
			wantFailedCall(t, writeFile(t, dir, path, "new"))
		})
	}
	wantFile(t, filepath.Join(dir, "file"), "old")
}

// outsidePaths creates a workspace and a folder next to it, which has the file secret.txt. It returns
// both folders, and paths by name that lead from the workspace to the other folder.
func outsidePaths(t *testing.T) (dir, outside string, paths map[string]string) {
	t.Helper()
	parent := t.TempDir()
	dir, outside = filepath.Join(parent, "work"), filepath.Join(parent, "work2")
	createFolder(t, dir)
	createFolder(t, outside)
	createFolder(t, filepath.Join(dir, "sub"))
	createFile(t, filepath.Join(outside, "secret.txt"), "secret")
	createLink(t, outside, filepath.Join(dir, "folder-link"))
	createLink(t, filepath.Join(outside, "secret.txt"), filepath.Join(dir, "file-link"))
	createLink(t, filepath.Join(outside, "new.txt"), filepath.Join(dir, "missing-link"))
	createLink(t, "../../work2", filepath.Join(dir, "sub", "relative-link"))
	return dir, outside, map[string]string{
		"parent":              "../work2/secret.txt",
		"parent, new file":    "../work2/new.txt",
		"absolute":            filepath.Join(outside, "secret.txt"),
		"folder link":         "folder-link/secret.txt",
		"folder link, new":    "folder-link/a/new.txt",
		"file link":           "file-link",
		"link without target": "missing-link",
		"relative link":       "sub/relative-link/secret.txt",
		"parent of a link":    "folder-link/../work2/secret.txt",
		"missing folder":      "missing/../../work2/secret.txt",
	}
}

func TestR15_WriteStaysInside(t *testing.T) {
	dir, outside, paths := outsidePaths(t)
	for name, path := range paths {
		t.Run(name, func(t *testing.T) {
			wantFailedCall(t, writeFile(t, dir, path, "new"))
		})
	}
	wantFile(t, filepath.Join(outside, "secret.txt"), "secret")
	entries, err := os.ReadDir(outside)
	if err != nil || len(entries) != 1 {
		t.Errorf("outside has %v (error %v), want only secret.txt", entries, err)
	}
}

func TestR15_LinkInsideWorks(t *testing.T) {
	dir := t.TempDir()
	createFolder(t, filepath.Join(dir, "folder"))
	createLink(t, "folder", filepath.Join(dir, "link"))
	if got := writeFile(t, dir, "link/x", "new"); strings.HasPrefix(got, "error:") {
		t.Errorf("result = %q, want no error", got)
	}
	wantFile(t, filepath.Join(dir, "folder", "x"), "new")
}
