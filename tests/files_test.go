package tests

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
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

// Writing through a link without a target would create the target. The model wouldn't notice where its text went.
func TestWriteFile_LinkWithoutTarget(t *testing.T) {
	dir := t.TempDir()
	createLink(t, "missing", filepath.Join(dir, "link"))
	for _, path := range []string{"link", "link/x"} {
		wantFailedCall(t, writeFile(t, dir, path, "new"), path)
	}
	wantNoFile(t, filepath.Join(dir, "missing"))
}

// readFile lets the model read a file with these arguments, and returns the result. top has
// more settings.
func readFile(t *testing.T, top, dir string, arguments map[string]any) string {
	t.Helper()
	text, _ := callTool(t, top, dir, "read_file", args(arguments))
	return text
}

func TestR14_SmallFile(t *testing.T) {
	dir := t.TempDir()
	for name, content := range map[string]string{
		"two lines":           "a\nb\n",
		"no line break":       "a\nb",
		"Windows line breaks": "a\r\nb\r\n",
		"empty lines":         "\n\na\n\n",
		"empty":               "",
	} {
		t.Run(name, func(t *testing.T) {
			createFile(t, filepath.Join(dir, "x"), content)
			if got := readFile(t, "", dir, map[string]any{"path": "x"}); got != content {
				t.Errorf("result = %q, want %q", got, content)
			}
		})
	}
}

func TestR14_OffsetAndLimit(t *testing.T) {
	dir := t.TempDir()
	createFile(t, filepath.Join(dir, "x"), "1\n2\n3\n4\n5\n6\n7\n8\n9\n10\n")
	tests := []struct {
		name          string
		offset, limit any
		want          string
	}{
		{"both", 3, 2, "3\n4\n[next page: offset=5]"},
		{"only the limit", nil, 1, "1\n[next page: offset=2]"},
		{"only the offset", 9, nil, "9\n10\n"},
		{"last page", 9, 2, "9\n10\n"},
		{"largest limit", 10, uint64(1<<64 - 1), "10\n"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := readFile(t, "", dir, map[string]any{"path": "x", "offset": tt.offset, "limit": tt.limit})
			if got != tt.want {
				t.Errorf("result = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestR14_PagesGiveWholeFile(t *testing.T) {
	dir := t.TempDir()
	var content strings.Builder
	for i := range 200 {
		fmt.Fprintf(&content, "%d: %s\n", i+1, strings.Repeat("é", i%20))
	}
	createFile(t, filepath.Join(dir, "x"), content.String())

	marker := regexp.MustCompile(`\n\[next page: offset=(\d+)\]$`)
	var all strings.Builder
	offset := 1
	for {
		page := readFile(t, "max_result_bytes = 256\n", dir, map[string]any{"path": "x", "offset": offset})
		if len(page) > 256 {
			t.Errorf("page at %d has %d bytes, want at most 256", offset, len(page))
		}
		match := marker.FindStringSubmatchIndex(page)
		if match == nil {
			all.WriteString(page)
			break
		}
		next, err := strconv.Atoi(page[match[2]:match[3]])
		if err != nil || next <= offset {
			t.Fatalf("page at %d ends with %q, want a later offset", offset, page[match[0]:])
		}
		if next < 200 && match[0] < 100 {
			t.Errorf("page at %d has only %d bytes of text", offset, match[0])
		}
		all.WriteString(page[:match[0]+1])
		offset = next
	}
	if all.String() != content.String() {
		t.Errorf("all pages = %q, want the whole file", all.String())
	}
}

func TestR14_LongLine(t *testing.T) {
	dir := t.TempDir()
	const top = "max_result_bytes = 256\n"
	createFile(t, filepath.Join(dir, "x"), "a"+strings.Repeat("é", 5000)+"\nend\n")

	first := readFile(t, top, dir, map[string]any{"path": "x"})
	if len(first) > 256 || !strings.HasPrefix(first, "aéé") || !strings.HasSuffix(first, "é\n[truncated]\n[next page: offset=2]") {
		t.Errorf("page 1 = %q, want the start of the line and both markers", first)
	}
	if got := readFile(t, top, dir, map[string]any{"path": "x", "offset": 2}); got != "end\n" {
		t.Errorf("page 2 = %q, want the second line", got)
	}

	createFile(t, filepath.Join(dir, "x"), "start\n"+strings.Repeat("a", 5000))
	if got := readFile(t, top, dir, map[string]any{"path": "x"}); got != "start\n[next page: offset=2]" {
		t.Errorf("page 1 = %q, want only the line that fits", got)
	}
	last := readFile(t, top, dir, map[string]any{"path": "x", "offset": 2})
	if !strings.HasSuffix(last, "a\n[truncated]") {
		t.Errorf("page 2 = %q, want only [truncated], because no line follows", last)
	}
}

// The line fits, and only its line break is over the space for text. So nothing is missing.
func TestR14_LineBreakAtLimit(t *testing.T) {
	dir := t.TempDir()
	for size := 185; size <= 195; size++ {
		line := strings.Repeat("a", size) + "\n"
		createFile(t, filepath.Join(dir, "x"), line+"end\n")
		got := readFile(t, "max_result_bytes = 256\n", dir, map[string]any{"path": "x"})
		if strings.HasPrefix(got, line) == strings.Contains(got, "[truncated]") {
			t.Errorf("result for %d characters = %q, want either the whole line or a marker", size, got)
		}
	}
}

// The file has 1 GiB and no line break, but needs no space on the disk.
func TestR14_LargeFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "x")
	createFile(t, path, "")
	if err := os.Truncate(path, 1<<30); err != nil {
		t.Fatal(err)
	}
	for name, tt := range map[string]struct {
		offset int
		want   string
	}{
		"start":     {1, "[truncated]"},
		"after end": {2, "1 line"},
	} {
		t.Run(name, func(t *testing.T) {
			text, got := callTool(t, "", dir, "read_file", args(map[string]any{"path": "x", "offset": tt.offset}))
			if !strings.Contains(text, tt.want) || len(text) > 32*1024 {
				t.Errorf("result has %d bytes and ends with %q, want %q", len(text), text[max(0, len(text)-50):], tt.want)
			}
			if got.maxRSS == 0 || got.maxRSS > 64<<20 {
				t.Errorf("the agent used %d MiB, want less than 64", got.maxRSS>>20)
			}
		})
	}
}

func TestReadFile_NotUTF8(t *testing.T) {
	dir := t.TempDir()
	createFile(t, filepath.Join(dir, "x"), "a\xffb\n")
	if got := readFile(t, "", dir, map[string]any{"path": "x"}); got != "a\ufffdb\n" {
		t.Errorf("result = %q, want the wrong byte replaced", got)
	}

	// Each wrong byte becomes 3 bytes, and the limit is for the result.
	createFile(t, filepath.Join(dir, "x"), strings.Repeat("\xff", 150)+"\nend\n")
	got := readFile(t, "max_result_bytes = 256\n", dir, map[string]any{"path": "x"})
	if len(got) > 256 || !strings.HasSuffix(got, "\n[truncated]\n[next page: offset=2]") {
		t.Errorf("result = %q with %d bytes, want at most 256 and both markers", got, len(got))
	}
}

func TestReadFile_Errors(t *testing.T) {
	dir := t.TempDir()
	createFolder(t, filepath.Join(dir, "folder"))
	createFile(t, filepath.Join(dir, "x"), "1\n2\n3\n")
	createFile(t, filepath.Join(dir, "empty"), "")
	if err := syscall.Mkfifo(filepath.Join(dir, "pipe"), 0o600); err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name string
		args map[string]any
		want string
	}{
		{"missing file", map[string]any{"path": "missing.txt"}, "missing.txt"},
		{"folder", map[string]any{"path": "folder"}, "folder"},
		{"named pipe", map[string]any{"path": "pipe"}, "pipe"},
		{"empty path", map[string]any{"path": ""}, "path"},
		{"offset of 0", map[string]any{"path": "x", "offset": 0}, "offset"},
		{"limit of 0", map[string]any{"path": "x", "limit": 0}, "limit"},
		{"offset after the end", map[string]any{"path": "x", "offset": 4}, "3 lines"},
		{"offset in an empty file", map[string]any{"path": "empty", "offset": 2}, "0 lines"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			wantFailedCall(t, readFile(t, "", dir, tt.args), tt.want)
		})
	}
}

func TestReadFile_TextThatLooksLikeAnError(t *testing.T) {
	dir := t.TempDir()
	createFile(t, filepath.Join(dir, "x"), "error: x")
	_, got := callTool(t, "", dir, "read_file", `{"path": "x"}`)
	if !strings.Contains(got.stderr, "bytes=8 status=ok\n") {
		t.Errorf("stderr = %q, want status=ok", got.stderr)
	}
}

func TestR15_ReadStaysInside(t *testing.T) {
	dir, _, paths := outsidePaths(t)
	for name, path := range paths {
		t.Run(name, func(t *testing.T) {
			text := readFile(t, "", dir, map[string]any{"path": path})
			if name == "link without target" {
				wantFailedCall(t, text)
			} else {
				wantFailedCall(t, text, "outside")
			}
			if strings.HasSuffix(text, "secret") {
				t.Errorf("result = %q, want no content", text)
			}
		})
	}
}

func TestR07_ModelSeesError(t *testing.T) {
	text := readFile(t, "", t.TempDir(), map[string]any{"path": "missing.txt"})
	wantFailedCall(t, text, "missing.txt", "No such file or directory")
}
