package unreadprompt

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// One file per unread prompt, private to the user, saying when, which agent and pane, and the screen.
func TestKeepWritesOnePrivateFile(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "unread-prompts")
	when := time.Date(2026, 12, 4, 23, 30, 0, 0, time.UTC)
	path, err := Keep(dir, "agy", "w1:p2", "Run this command?\n> 1. Yes\n  2. No", when)
	if err != nil {
		t.Fatal(err)
	}
	if filepath.Base(path) != "20261204T233000.000Z-agy.txt" {
		t.Fatalf("name = %s", filepath.Base(path))
	}
	data, _ := os.ReadFile(path)
	for _, want := range []string{"agent: agy\n", "pane: w1:p2\n", "when: 2026-12-04T23:30:00Z\n", "Run this command?\n> 1. Yes\n  2. No\n"} {
		if !strings.Contains(string(data), want) {
			t.Fatalf("missing %q in:\n%s", want, data)
		}
	}
	if info, _ := os.Stat(path); info.Mode().Perm() != 0o600 {
		t.Fatalf("file mode = %v", info.Mode().Perm())
	}
	if info, _ := os.Stat(dir); info.Mode().Perm() != 0o700 {
		t.Fatalf("folder mode = %v", info.Mode().Perm())
	}
}

// Only the newest are kept, and an empty screen writes nothing.
func TestKeepKeepsTheNewest(t *testing.T) {
	dir := t.TempDir()
	start := time.Date(2026, 12, 4, 0, 0, 0, 0, time.UTC)
	for i := 0; i < Kept+5; i++ {
		if _, err := Keep(dir, "claude", "p", fmt.Sprintf("screen %d", i), start.Add(time.Duration(i)*time.Second)); err != nil {
			t.Fatal(err)
		}
	}
	entries, _ := os.ReadDir(dir)
	if len(entries) != Kept {
		t.Fatalf("%d kept, want %d", len(entries), Kept)
	}
	if entries[0].Name() != "20261204T000005.000Z-claude.txt" {
		t.Fatalf("oldest kept = %s, want the 6th", entries[0].Name())
	}
	if path, err := Keep(dir, "claude", "p", "  \n", start); err != nil || path != "" {
		t.Fatalf("an empty screen wrote %q, %v", path, err)
	}
}

// An agent's name never reaches outside the folder or makes an odd file name.
func TestKeepNamesSafely(t *testing.T) {
	dir := t.TempDir()
	when := time.Date(2026, 12, 4, 0, 0, 0, 0, time.UTC)
	for agent, want := range map[string]string{"../../etc/x": "-etc-x", "": "agent", "..": "agent", "Antigravity CLI": "antigravity-cli"} {
		path, err := Keep(dir, agent, "p", "x", when)
		if err != nil {
			t.Fatal(err)
		}
		if filepath.Dir(path) != dir || !strings.HasSuffix(path, want+".txt") {
			t.Fatalf("%q kept as %s", agent, path)
		}
		os.Remove(path)
	}
}
