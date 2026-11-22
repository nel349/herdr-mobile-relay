package workspace

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A home with a session's folder, the repo beside it, and places that hold keys.
func localHome(t *testing.T) (home, session string) {
	t.Helper()
	home, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	write := func(path, text string) {
		t.Helper()
		full := filepath.Join(home, path)
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("Development/midnight-city/README.md", "city")
	write("Development/midnight-city-os/plan/PHASE_6.md", "phase six")
	write("Development/midnight-city-os/.env", "TOKEN=x")
	write("notes.md", "at home")
	write(".ssh/id_ed25519", "key")
	write(".config/gh/hosts.yml", "token")
	write(".claude-midnight/.credentials.json", "{}")
	write("Library/Keychains/login.keychain-db", "k")
	if err := os.Symlink(filepath.Join(home, ".ssh/id_ed25519"), filepath.Join(home, "Development/midnight-city/key.txt")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(home, ".ssh"), filepath.Join(home, "Development/keys")); err != nil {
		t.Fatal(err)
	}
	return home, filepath.Join(home, "Development/midnight-city")
}

// 19 Nov 2026: midnight-city-2 named midnight-city-os/plan/PHASE_6.md, in the repo beside its
// folder, and the phone could not open it.
func TestLocalFileOpensWhatARepliesNamesBesideTheFolder(t *testing.T) {
	home, session := localHome(t)
	cases := map[string]string{
		"midnight-city-os/plan/PHASE_6.md":               "phase six",
		"README.md":                                      "city",
		"~/Development/midnight-city-os/plan/PHASE_6.md": "phase six",
		filepath.Join(home, "Development/midnight-city-os/plan/PHASE_6.md"): "phase six",
		"notes.md": "at home",
	}
	for said, want := range cases {
		file, err := LocalFile(session, said, home)
		if err != nil {
			t.Fatalf("%s: %v", said, err)
		}
		if file.Text != want {
			t.Fatalf("%s: read %q, want %q", said, file.Text, want)
		}
		if !filepath.IsAbs(file.Path) {
			t.Fatalf("%s: the path should say where the file is, got %q", said, file.Path)
		}
	}
}

func TestLocalFileRefusesKeysAndSaysWhatIsMissing(t *testing.T) {
	home, session := localHome(t)
	refusedPaths := []string{
		"~/.ssh/id_ed25519", "~/.config/gh/hosts.yml", "~/.claude-midnight/.credentials.json",
		"~/Library/Keychains/login.keychain-db", "midnight-city-os/.env",
		"~/Development/keys/id_ed25519",
	}
	for _, said := range refusedPaths {
		_, err := LocalFile(session, said, home)
		if err == nil || !strings.Contains(err.Error(), "not shared") {
			t.Fatalf("%s: should be refused, got %v", said, err)
		}
	}
	if _, err := LocalFile(session, "key.txt", home); err == nil {
		t.Fatal("a link to a key should not be followed")
	}
	for _, said := range []string{"gone.md", "~/nowhere.md", "/no/such/file.md", "", "../../../../etc/none.md"} {
		_, err := LocalFile(session, said, home)
		if err == nil {
			t.Fatalf("%q: should say there is nothing to open", said)
		}
	}
	if _, err := LocalFile(session, "~/Development", home); err == nil || !strings.Contains(err.Error(), "regular files") {
		t.Fatalf("a folder is not a file: %v", err)
	}
}

func TestLocalFileLooksNoHigherThanHome(t *testing.T) {
	home, session := localHome(t)
	outside := filepath.Join(filepath.Dir(home), "beside-home.md")
	if err := os.WriteFile(outside, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Remove(outside) })
	if _, err := LocalFile(session, "beside-home.md", home); err == nil {
		t.Fatal("a relative name should be looked for up to home, not above it")
	}
	if _, err := LocalFile(session, outside, home); err != nil {
		t.Fatalf("an absolute path outside home still opens: %v", err)
	}
}
