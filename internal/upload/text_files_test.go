package upload

import (
	"path/filepath"
	"testing"
	"time"
)

func finishOne(t *testing.T, manager *Manager, name, mediaType string, data []byte) string {
	t.Helper()
	target := uploadTarget(1)
	begin := beginOne(t, manager, target, name, mediaType, int64(len(data)))
	sendChunk(t, manager, target, begin.UploadID, 0, 0, data)
	finished, err := manager.Finish(FinishRequest{Target: target, UploadID: begin.UploadID, Files: []FileDigest{{FileIndex: 0, SHA256: digestFor(data)}}})
	if err != nil {
		t.Fatal(err)
	}
	return finished.Attachments[0].Ref
}

// Source code is sent as text, as the Claude apps take it, and kept under its own extension so
// the session sees a Swift file as Swift, not as a .txt.
func TestCodeFilesAreKeptUnderTheirOwnExtension(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	manager := newTestManager(t, &now)
	for name, want := range map[string]string{"main.swift": ".swift", "tool.py": ".py", "notes.txt": ".txt", "run.LOG": ".log"} {
		ref := finishOne(t, manager, name, "text/plain", []byte("print(\"hi\")\n"))
		resolved, err := manager.Resolve(uploadTarget(1), ref)
		if err != nil {
			t.Fatal(err)
		}
		if filepath.Ext(resolved.Path) != want || resolved.Name != name {
			t.Errorf("%s kept as %q (name %q), want extension %s", name, filepath.Base(resolved.Path), resolved.Name, want)
		}
	}
	// Other kinds keep the extension their type always takes.
	ref := finishOne(t, manager, "data.json", "application/json", []byte("{}"))
	if resolved, _ := manager.Resolve(uploadTarget(1), ref); filepath.Ext(resolved.Path) != ".json" {
		t.Fatalf("json kept as %q", resolved.Path)
	}
}

// A code file is still there after the relay restarts: what it is kept under is what is expected.
func TestCodeFilesSurviveARestart(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	config := Config{
		Root: t.TempDir(), ChunkBytes: 1024, MaxFiles: 3, MaxFileBytes: 4096,
		MaxBatchBytes: 8192, SessionTTL: time.Minute, AttachmentTTL: time.Hour,
		Now: func() time.Time { return now },
	}
	manager, err := NewManager(config)
	if err != nil {
		t.Fatal(err)
	}
	ref := finishOne(t, manager, "main.swift", "text/plain", []byte("let x = 1\n"))
	if err := manager.Close(); err != nil {
		t.Fatal(err)
	}
	restarted, err := NewManager(config)
	if err != nil {
		t.Fatal(err)
	}
	defer restarted.Close()
	resolved, err := restarted.Resolve(uploadTarget(2), ref)
	if err != nil || filepath.Ext(resolved.Path) != ".swift" {
		t.Fatalf("after a restart: %#v, %v", resolved, err)
	}
}

// Hidden files and kinds not on the list are refused: a .env holds secrets, and a name starting
// with a dot has no extension to allow.
func TestTextFilesNotOnTheListAreRefused(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	manager := newTestManager(t, &now)
	for _, name := range []string{".env", "id_rsa", "tool.exe", "notes"} {
		if _, err := manager.Begin(BeginRequest{Target: uploadTarget(1), Files: []FileSpec{{Name: name, MediaType: "text/plain", Bytes: 4}}}); errorCode(t, err) != "upload_extension_mismatch" {
			t.Errorf("%s: err = %v, want upload_extension_mismatch", name, err)
		}
	}
}
