//go:build unix

package doctor

import (
	"path/filepath"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

// Opening a named pipe waits for a writer, so one among the sessions would
// stop the whole report.
func TestScanCodexSessionsSkipsNamedPipes(t *testing.T) {
	home, other, now := t.TempDir(), t.TempDir(), time.Now()
	lines := []map[string]any{call("mcp__gortex__", "explore", "{}")}
	rollout(t, home, "2026/07/20", "rollout-a.jsonl", lines, now)
	rollout(t, other, "2026/07/20", "rollout-b.jsonl", lines, now)
	if err := unix.Mkfifo(filepath.Join(other, "sessions", "2026", "07", "20", "rollout-c.jsonl"), 0o600); err != nil {
		t.Fatal(err)
	}

	done := make(chan Adoption, 1)
	go func() { done <- ScanCodexSessions(home, now.Add(-24*time.Hour), 10, other) }()
	select {
	case got := <-done:
		if got.FilesFound != 2 || got.InWindow != 2 {
			t.Errorf("got %+v, want the two real rollouts", got)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the scan waits on a named pipe")
	}
}
