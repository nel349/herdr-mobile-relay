package fsutil

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCreateDirectoryMakesAnEmptyFolderAndListsIt(t *testing.T) {
	home := t.TempDir()
	os.MkdirAll(filepath.Join(home, "projects"), 0o755)
	listing, err := CreateDirectory(filepath.Join(home, "projects"), "new app", home)
	if err != nil {
		t.Fatal(err)
	}
	made := filepath.Join(home, "projects", "new app")
	if info, err := os.Stat(made); err != nil || !info.IsDir() {
		t.Fatalf("folder not made: %v", err)
	}
	if listing.Current.Path != made || listing.Current.Label != "~/projects/new app" || len(listing.Directories) != 0 {
		t.Fatalf("listing = %+v", listing)
	}
}

func TestCreateDirectoryAtHomeWhenNoParentIsGiven(t *testing.T) {
	home := t.TempDir()
	if _, err := CreateDirectory("", "top", home); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(home, "top")); err != nil {
		t.Fatal(err)
	}
}

func TestCreateDirectoryRefusesNamesThatAreNotOneFolder(t *testing.T) {
	home := t.TempDir()
	for _, name := range []string{"", ".hidden", "..", "a/b", `a\b`, " padded", "tab\there", strings.Repeat("x", 256)} {
		if _, err := CreateDirectory(home, name, home); !errors.Is(err, ErrFolderName) {
			t.Errorf("name %q: err = %v, want ErrFolderName", name, err)
		}
	}
	entries, _ := os.ReadDir(home)
	if len(entries) != 0 {
		t.Fatalf("something was made: %v", entries)
	}
}

func TestCreateDirectoryRefusesAParentOutsideHome(t *testing.T) {
	base := t.TempDir()
	home := filepath.Join(base, "home")
	os.MkdirAll(home, 0o755)
	for _, parent := range []string{base, filepath.Join(home, "..", ".."), "/tmp", filepath.Join(home, "missing")} {
		if _, err := CreateDirectory(parent, "escaped", home); !errors.Is(err, ErrFolderOutside) {
			t.Errorf("parent %q: err = %v, want ErrFolderOutside", parent, err)
		}
	}
	if _, err := os.Stat(filepath.Join(base, "escaped")); err == nil {
		t.Fatal("a folder was made outside home")
	}
}

// A link inside home that points outside it does not lead there.
func TestCreateDirectoryRefusesALinkOutOfHome(t *testing.T) {
	base := t.TempDir()
	home := filepath.Join(base, "home")
	outside := filepath.Join(base, "outside")
	os.MkdirAll(home, 0o755)
	os.MkdirAll(outside, 0o755)
	if err := os.Symlink(outside, filepath.Join(home, "door")); err != nil {
		t.Fatal(err)
	}
	if _, err := CreateDirectory(filepath.Join(home, "door"), "escaped", home); !errors.Is(err, ErrFolderOutside) {
		t.Fatalf("err = %v, want ErrFolderOutside", err)
	}
	if _, err := os.Stat(filepath.Join(outside, "escaped")); err == nil {
		t.Fatal("a folder was made through the link")
	}
}

func TestCreateDirectoryNeverTouchesWhatIsThere(t *testing.T) {
	home := t.TempDir()
	os.MkdirAll(filepath.Join(home, "kept"), 0o755)
	os.WriteFile(filepath.Join(home, "kept", "notes.txt"), []byte("mine"), 0o644)
	os.WriteFile(filepath.Join(home, "file"), []byte("x"), 0o644)
	for _, name := range []string{"kept", "file"} {
		if _, err := CreateDirectory(home, name, home); !errors.Is(err, ErrFolderExists) {
			t.Errorf("name %q: err = %v, want ErrFolderExists", name, err)
		}
	}
	if data, _ := os.ReadFile(filepath.Join(home, "kept", "notes.txt")); string(data) != "mine" {
		t.Fatal("what was there changed")
	}
}
