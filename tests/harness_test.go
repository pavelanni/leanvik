package tests

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestHarness_CheckBin(t *testing.T) {
	dir := t.TempDir()
	writeFile := func(name string, mode os.FileMode) string {
		t.Helper()
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, nil, mode); err != nil {
			t.Fatal(err)
		}
		return path
	}

	tests := []struct {
		name    string
		path    string
		wantErr string // empty: no error
	}{
		{"unset", "", "not set"},
		{"relative", "rust/target/debug/leanvik", "absolute path"},
		{"missing", filepath.Join(dir, "missing"), "no such file"},
		{"folder", dir, "not an executable file"},
		{"not executable", writeFile("plain", 0o600), "not an executable file"},
		{"valid", writeFile("program", 0o700), ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := checkBin(tt.path)
			if tt.wantErr == "" {
				if err != nil {
					t.Errorf("checkBin(%q) = %v, want no error", tt.path, err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
				t.Errorf("checkBin(%q) = %v, want an error with %q", tt.path, err, tt.wantErr)
			}
		})
	}
}

// The background process keeps the output open after the shell is stopped.
func TestHarness_RunStopsAtTimeLimit(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 200*time.Millisecond)
	defer cancel()

	start := time.Now()
	_, err := run(ctx, nil, nil, "/bin/sh", "-c", "sleep 5 & sleep 5")
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("err = %v, want deadline exceeded", err)
	}
	if d := time.Since(start); d > 3*time.Second {
		t.Errorf("run took %v, want less than 3s", d)
	}
}

// A leftover process is an error whatever the exit code is, so that a failed task can't hide it.
func TestHarness_RunReportsOpenOutput(t *testing.T) {
	for _, script := range []string{"sleep 5 & exit 0", "sleep 5 & exit 2"} {
		t.Run(script, func(t *testing.T) {
			_, err := run(t.Context(), nil, nil, "/bin/sh", "-c", script)
			if !errors.Is(err, errOutputOpen) {
				t.Errorf("err = %v, want %v", err, errOutputOpen)
			}
		})
	}
}

// A program that prints without end must not fill the memory of the computer.
func TestHarness_RunLimitsOutput(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()

	script := fmt.Sprintf("head -c %d /dev/zero", maxOutput+1<<20)
	_, err := run(ctx, nil, nil, "/bin/sh", "-c", script)
	if !errors.Is(err, errOutputTooLarge) {
		t.Errorf("err = %v, want %v", err, errOutputTooLarge)
	}
	if ctx.Err() != nil {
		t.Error("the program ran until the time limit, want it stopped earlier")
	}
}
