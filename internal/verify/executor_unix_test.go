// ABOUTME: Tests that Execute returns when a command leaves a child holding its output pipes open.
// ABOUTME: Unix only: the children are backgrounded and detached with POSIX shell and perl.
//go:build !windows

package verify_test

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/perigrin/git-zhi/internal/verify"
)

// The children outlive this by a wide margin, so a run that waits for one is
// told apart from a run on a slow machine.
const leftoverChildLimit = 10 * time.Second

// TestExecute_TimeoutWithDetachedChild covers a command that starts a daemon.
// The daemon leaves the process group, so killing the group on timeout misses
// it, and it keeps the output pipes open (#39).
func TestExecute_TimeoutWithDetachedChild(t *testing.T) {
	// setsid(1) does not exist on macOS; perl does the same on both.
	cmd := `perl -MPOSIX -e 'POSIX::setsid(); exec "sleep", "20"' & sleep 20`

	start := time.Now()
	result := verify.Execute(cmd, t.TempDir(), 500*time.Millisecond)
	if elapsed := time.Since(start); elapsed > leftoverChildLimit {
		t.Errorf("Execute took %s, so it waited for the detached child", elapsed)
	}
	if !result.TimedOut || result.ExitCode != -1 {
		t.Errorf("TimedOut = %v, ExitCode = %d, want true, -1", result.TimedOut, result.ExitCode)
	}
}

// TestExecute_LeftoverChildKeepsExitCode covers a command that finishes by
// itself with a background child still running. The command's own exit code
// decides the result, its output is kept, and the child does not outlive it.
func TestExecute_LeftoverChildKeepsExitCode(t *testing.T) {
	for _, tc := range []struct {
		name string
		exit int
	}{{"passes", 0}, {"fails", 3}} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			cmd := "sleep 20 & echo $! > pid; echo done; exit " + strconv.Itoa(tc.exit)

			start := time.Now()
			result := verify.Execute(cmd, dir, time.Minute)
			if elapsed := time.Since(start); elapsed > leftoverChildLimit {
				t.Errorf("Execute took %s, so it waited for the background child", elapsed)
			}
			if result.TimedOut || result.ExitCode != tc.exit {
				t.Errorf("TimedOut = %v, ExitCode = %d, want false, %d", result.TimedOut, result.ExitCode, tc.exit)
			}
			if result.Stdout != "done\n" {
				t.Errorf("Stdout = %q, want %q", result.Stdout, "done\n")
			}

			data, err := os.ReadFile(filepath.Join(dir, "pid"))
			if err != nil {
				t.Fatalf("read child pid: %v", err)
			}
			pid, err := strconv.Atoi(strings.TrimSpace(string(data)))
			if err != nil {
				t.Fatalf("parse child pid: %v", err)
			}
			if !exitsWithin(pid, 5*time.Second) {
				t.Errorf("background child %d is still running", pid)
			}
		})
	}
}

// exitsWithin reports whether the process is gone before the limit. An
// orphan is reaped by init, which takes a moment after the kill.
func exitsWithin(pid int, limit time.Duration) bool {
	for deadline := time.Now().Add(limit); time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
		if syscall.Kill(pid, 0) == syscall.ESRCH {
			return true
		}
	}
	return false
}
