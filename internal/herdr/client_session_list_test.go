package herdr

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
)

// The answer of `herdr session list --json` (shape taken from Herdr 6 Dec 2026).
func TestSessionListReadsEveryHerdrSession(t *testing.T) {
	bin := writeResultScript(t, `{"sessions":[{"default":true,"name":"default","running":true,"session_dir":"/home/dev/.config/herdr","socket_path":"/home/dev/.config/herdr/herdr.sock"},{"default":false,"name":"midnightDev","running":true,"session_dir":"/home/dev/.config/herdr/sessions/midnightDev","socket_path":"/home/dev/.config/herdr/sessions/midnightDev/herdr.sock"},{"default":false,"name":"old","running":false,"session_dir":"/home/dev/.config/herdr/sessions/old","socket_path":"/home/dev/.config/herdr/sessions/old/herdr.sock"}]}`)
	sessions, err := NewClient(bin, filepath.Join(t.TempDir(), "herdr.sock")).SessionList(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(sessions) != 3 {
		t.Fatalf("sessions = %+v", sessions)
	}
	if got := sessions[1]; got.Name != "midnightDev" || got.Default || !got.Running || got.SocketPath != "/home/dev/.config/herdr/sessions/midnightDev/herdr.sock" {
		t.Fatalf("midnightDev = %+v", got)
	}
	if !sessions[0].Default || sessions[2].Running {
		t.Fatalf("default and stopped sessions not read: %+v", sessions)
	}
}

func TestSessionListRefusesAnAnswerWithoutSessions(t *testing.T) {
	for _, answer := range []string{`{"result":{}}`, `not json`} {
		bin := writeResultScript(t, answer)
		_, err := NewClient(bin, filepath.Join(t.TempDir(), "herdr.sock")).SessionList(context.Background())
		if err == nil || !strings.Contains(err.Error(), "herdr session list") {
			t.Errorf("answer %q: err = %v, want a session list error", answer, err)
		}
	}
}
