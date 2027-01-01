// Package image tests the container image of a Leanvik version with Podman. It checks only what the image
// adds. The tests of the agent itself also run inside the image, see "make test-image".
package image

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

// podmanTimeout is the time limit for one call of podman. The first container with another user mapping can
// be slow, because Podman may have to copy the image.
const podmanTimeout = 2 * time.Minute

// waitingConfig has the address of a model server that doesn't exist. The agent tries to reach it for
// 31 seconds, so the tests can look into a container that runs.
const waitingConfig = `
system_prompt = "test"

[model]
base_url = "http://127.0.0.1:9/v1"
name = "test"
`

// imageName is the image to test.
var imageName string

func TestMain(m *testing.M) {
	imageName = os.Getenv("LEANVIK_IMAGE")
	if imageName == "" {
		fmt.Fprintln(os.Stderr, "LEANVIK_IMAGE: not set")
		os.Exit(1)
	}
	os.Exit(m.Run())
}

// result is what a call of podman left behind.
type result struct {
	stdout, stderr string
	exitCode       int
}

// podman runs podman with these arguments. An exit code other than 0 is a result, not an error.
func podman(t *testing.T, args ...string) result {
	t.Helper()
	// Not t.Context(), because it has already ended when a cleanup runs.
	ctx, cancel := context.WithTimeout(context.Background(), podmanTimeout)
	defer cancel()

	var stdout, stderr bytes.Buffer
	cmd := exec.CommandContext(ctx, "podman", args...)
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err := cmd.Run()
	var exitErr *exec.ExitError
	if ctx.Err() != nil || err != nil && !errors.As(err, &exitErr) {
		t.Fatalf("podman %s: %v, stderr: %s", args[0], errors.Join(ctx.Err(), err), stderr.String())
	}
	return result{stdout.String(), stderr.String(), cmd.ProcessState.ExitCode()}
}

// mustPodman runs podman, fails the test if podman fails, and returns stdout without spaces around it.
func mustPodman(t *testing.T, args ...string) string {
	t.Helper()
	got := podman(t, args...)
	if got.exitCode != 0 {
		t.Fatalf("podman %s: exit code %d, stderr: %s", args[0], got.exitCode, got.stderr)
	}
	return strings.TrimSpace(got.stdout)
}

// shell runs a script in a new container, with additional options for podman.
func shell(t *testing.T, script string, options ...string) string {
	t.Helper()
	args := append([]string{"run", "--rm", "--entrypoint", "sh"}, options...)
	return mustPodman(t, append(args, imageName, "-c", script)...)
}

// startAgent starts an agent that waits for its model server, and returns the ID of the container.
func startAgent(t *testing.T, options ...string) string {
	t.Helper()
	config := filepath.Join(t.TempDir(), "agent.toml")
	// Everybody can read it, because the user in the container is another one.
	if err := os.WriteFile(config, []byte(waitingConfig), 0o644); err != nil { //nolint:gosec // no secret
		t.Fatal(err)
	}
	args := append([]string{"create"}, options...)
	id := mustPodman(t, append(args, imageName, "--config", "/tmp/agent.toml", "question")...)
	t.Cleanup(func() { podman(t, "rm", "--force", "--time", "0", id) })
	// A copy needs no options for SELinux, other than a mounted file.
	mustPodman(t, "cp", config, id+":/tmp/agent.toml")
	mustPodman(t, "start", id)

	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
		if strings.Contains(podman(t, "logs", id).stderr, "trying again") {
			return id
		}
	}
	got := podman(t, "logs", id)
	t.Fatalf("the agent doesn't wait for the model server, stdout: %q, stderr: %q", got.stdout, got.stderr)
	return ""
}

func TestImage_PrintsUsageErrors(t *testing.T) {
	t.Parallel()
	got := podman(t, "run", "--rm", imageName)
	if got.exitCode != 2 || got.stdout != "" {
		t.Errorf("exit code %d, stdout %q, want 2 and nothing", got.exitCode, got.stdout)
	}
	if !strings.HasPrefix(got.stderr, "error: ") || strings.Count(got.stderr, "\n") != 1 {
		t.Errorf("stderr = %q, want one line with an error", got.stderr)
	}
}

func TestImage_RunsAsNormalUser(t *testing.T) {
	t.Parallel()
	// Not /work as the home folder, because programs would leave their files there.
	if got, want := shell(t, "id -u; pwd; echo $HOME"), "1001\n/work\n/tmp"; got != want {
		t.Errorf("user, folder and home folder = %q, want %q", got, want)
	}
}

// OpenShift starts containers with a random user in group 0.
func TestImage_WorksWithAnyUser(t *testing.T) {
	t.Parallel()
	got := shell(t, "stat -c %a:%g /work; touch /work/file && echo written", "--user", "23456:0")
	if want := "775:0\nwritten"; got != want {
		t.Errorf("mode of /work and result = %q, want %q", got, want)
	}
	startAgent(t, "--user", "23456:0")
}

// The background program of a command that ended gets process 1 as its parent.
func TestImage_RemovesFinishedPrograms(t *testing.T) {
	t.Parallel()
	id := startAgent(t)
	got := mustPodman(t, "exec", id, "sh", "-c",
		`(sleep 1 & echo $!) >/tmp/pid; read -r pid </tmp/pid; [ -d /proc/$pid ] && echo started
		sleep 2; [ -d /proc/$pid ] && cat /proc/$pid/stat; true`)
	if got != "started" {
		t.Errorf("got %q, want a program that started and is gone", got)
	}
}

func TestImage_StopsOnSignal(t *testing.T) {
	t.Parallel()
	for _, signal := range []string{"SIGTERM", "SIGINT"} {
		t.Run(signal, func(t *testing.T) {
			t.Parallel()
			id := startAgent(t)
			mustPodman(t, "kill", "--signal", signal, id)
			start := time.Now()
			if got := mustPodman(t, "wait", id); got != "1" {
				t.Errorf("exit code %s, want 1", got)
			}
			if waited := time.Since(start); waited > 5*time.Second {
				// Podman itself needs a part of this time, more on a busy server.
				t.Errorf("stopped after %v, want at most 5 seconds", waited)
			}
			lines := strings.Split(strings.TrimSpace(podman(t, "logs", id).stderr), "\n")
			if len(lines) < 2 || lines[len(lines)-2] != "error: stopped by "+signal ||
				!strings.HasPrefix(lines[len(lines)-1], "total ") {
				t.Errorf("stderr = %q, want the error and the total at the end", lines)
			}
		})
	}
}

// The options are those of the command in README.md. On macOS, writing also works without them.
func TestImage_WorksWithDocumentedOptions(t *testing.T) {
	t.Parallel()
	config, work := t.TempDir(), t.TempDir()
	got := shell(t, "echo new >/work/file; echo new 2>/dev/null >/config/file || echo refused",
		"--userns=keep-id:uid=1001,gid=1001", "--cap-drop=all", "--security-opt=no-new-privileges",
		"--read-only", "--memory=1g", "--volume", config+":/config:ro,Z", "--volume", work+":/work:Z")
	if got != "refused" {
		t.Errorf("writing to /config: %q, want an error", got)
	}
	file := filepath.Join(work, "file")
	if text, err := os.ReadFile(file); err != nil || string(text) != "new\n" { //nolint:gosec // our own folder
		t.Errorf("file in the work folder = %q, %v", text, err)
	}
	info, err := os.Stat(file)
	if err != nil {
		t.Fatal(err)
	}
	if owner := info.Sys().(*syscall.Stat_t).Uid; int(owner) != os.Getuid() {
		t.Errorf("the file belongs to user %d, want %d", owner, os.Getuid())
	}
}

func TestImage_HasOnlyTheProgram(t *testing.T) {
	t.Parallel()
	got := shell(t, `command -v leanvik; command -v cargo rustc cc blood clang lld git; ls -A /work; ls -d /src; true`)
	if want := "/usr/local/bin/leanvik"; got != want {
		t.Errorf("got %q, want only %q", got, want)
	}
}
