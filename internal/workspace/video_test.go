package workspace

import (
	"bytes"
	"encoding/base64"
	"os"
	"path/filepath"
	"testing"
)

// A video is too big to send in one message (25 Nov 2026: a 55 MB recording said "exceeds the
// 1 MB preview limit"). Opening it says what it is and how big; its bytes come in parts.
func TestAVideoOpensAsAVideoAndIsReadInParts(t *testing.T) {
	folder := t.TempDir()
	video := bytes.Repeat([]byte("0123456789"), (MaxPartBytes*2+500)/10)
	if err := os.WriteFile(filepath.Join(folder, "spar.mp4"), video, 0o600); err != nil {
		t.Fatal(err)
	}
	opened, err := ReadFile(folder, "spar.mp4")
	if err != nil {
		t.Fatal(err)
	}
	if opened.Kind != "video" || opened.MediaType != "video/mp4" || opened.Size != int64(len(video)) || opened.Text != "" || opened.DataURL != "" || opened.Modified == 0 {
		t.Fatalf("opened = %+v, want a video with its size and time and no bytes", opened)
	}

	var gathered []byte
	for offset := int64(0); offset < opened.Size; {
		part, err := ReadFilePart(folder, "spar.mp4", offset, MaxPartBytes*4)
		if err != nil {
			t.Fatal(err)
		}
		data, err := base64.StdEncoding.DecodeString(part.Data)
		if err != nil {
			t.Fatal(err)
		}
		if part.Offset != offset || len(data) > MaxPartBytes || len(data) == 0 || part.Size != opened.Size || part.Modified != opened.Modified {
			t.Fatalf("part at %d = offset %d, %d bytes, size %d, modified %d", offset, part.Offset, len(data), part.Size, part.Modified)
		}
		gathered = append(gathered, data...)
		offset += int64(len(data))
	}
	if !bytes.Equal(gathered, video) {
		t.Fatal("the parts put together are not the video")
	}
	if _, err := ReadFilePart(folder, "spar.mp4", opened.Size, MaxPartBytes); err == nil {
		t.Fatal("a part past the end was read")
	}
	if _, err := ReadFilePart(folder, "spar.mp4", -1, MaxPartBytes); err == nil {
		t.Fatal("a part before the start was read")
	}
}

// Only videos are read in parts: every other file keeps its preview limit.
func TestOnlyAVideoIsReadInParts(t *testing.T) {
	folder := t.TempDir()
	if err := os.WriteFile(filepath.Join(folder, "notes.txt"), []byte("plain"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadFilePart(folder, "notes.txt", 0, MaxPartBytes); err == nil {
		t.Fatal("a text file was read in parts")
	}
}

// A video in a place that holds keys is refused in parts as it is whole.
func TestALocalVideoIsReadInPartsButNotFromAPlaceThatHoldsKeys(t *testing.T) {
	home, session := localHome(t)
	beside := filepath.Join(home, "Development/midnight-city-os/clip.mov")
	if err := os.WriteFile(beside, []byte("moov"), 0o600); err != nil {
		t.Fatal(err)
	}
	hidden := filepath.Join(home, ".ssh/clip.mp4")
	if err := os.WriteFile(hidden, []byte("moov"), 0o600); err != nil {
		t.Fatal(err)
	}
	opened, err := LocalFile(session, beside, home)
	if err != nil || opened.Kind != "video" || opened.MediaType != "video/quicktime" {
		t.Fatalf("opened = %+v, %v; want a video", opened, err)
	}
	part, err := LocalFilePart(session, beside, home, 0, MaxPartBytes)
	if err != nil || part.Data != base64.StdEncoding.EncodeToString([]byte("moov")) {
		t.Fatalf("part = %+v, %v", part, err)
	}
	if _, err := LocalFilePart(session, hidden, home, 0, MaxPartBytes); err == nil {
		t.Fatal("a video under .ssh was read")
	}
}
