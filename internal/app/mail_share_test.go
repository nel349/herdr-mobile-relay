package app

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/0cv/herdr-mobile-relay/internal/mailpick"
)

func TestShareMailSaysWhoSaidItAndWhatTheOwnerWants(t *testing.T) {
	subject, body, err := ShareMail("review", "default/whistle-app", "check the expiry path", "Tests pass: 142 checks.\nThe picker works.")
	if err != nil {
		t.Fatal(err)
	}
	if subject != "Review it: what default/whistle-app said" {
		t.Fatalf("subject = %q", subject)
	}
	for _, want := range []string{
		"The user sent you this from their phone. It is what default/whistle-app said.",
		"What they want: Review it, and reply with what you think.",
		"Their note: check the expiry path",
		"To ask default/whistle-app about it, reply to this message.",
		"default/whistle-app said:\n\nTests pass: 142 checks.\nThe picker works.",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("body lacks %q:\n%s", want, body)
		}
	}
	_, body, _ = ShareMail("info", "", "  ", "x")
	if strings.Contains(body, "Their note") || strings.Contains(body, "reply to this message") || !strings.Contains(body, "what another session said") {
		t.Errorf("with no note and no known source:\n%s", body)
	}
	for _, bad := range []struct{ intent, text string }{{"", "x"}, {"delete", "x"}, {"act", "   "}, {"act", strings.Repeat("a", maxShared+1)}} {
		if _, _, err := ShareMail(bad.intent, "", "", bad.text); err == nil {
			t.Errorf("ShareMail(%q, %d bytes) sent it", bad.intent, len(bad.text))
		}
	}
}

func TestASharedMessageLandsInTheInboxRepliesGoingToTheSource(t *testing.T) {
	root := t.TempDir()
	subject, body, err := ShareMail("act", "default/whistle-app", "", "Ship it.")
	if err != nil {
		t.Fatal(err)
	}
	if err := mailpick.WriteMail(root, "midnightDev/midnight-city", PhoneSender, "default/whistle-app", subject, body, time.Date(2026, 12, 8, 5, 0, 0, 0, time.UTC)); err != nil {
		t.Fatal(err)
	}
	inboxes, _ := filepath.Glob(filepath.Join(root, "*", "inbox", "*.md"))
	if len(inboxes) != 1 {
		t.Fatalf("inbox files = %v", inboxes)
	}
	raw, _ := os.ReadFile(inboxes[0])
	mail := string(raw)
	for _, want := range []string{"from: whistle/phone\n", "to: midnightDev/midnight-city\n", "subject: Act on it: what default/whistle-app said\n", "reply-to: default/whistle-app\n", "default/whistle-app said:\n\nShip it."} {
		if !strings.Contains(mail, want) {
			t.Errorf("mail lacks %q:\n%s", want, mail)
		}
	}
	if !strings.Contains(filepath.Base(inboxes[0]), "-from-whistle") {
		t.Errorf("file name %q does not say who sent it", filepath.Base(inboxes[0]))
	}
}

// writeList writes a session list as a relay's mail waker writes it (mailwake.List).
func writeList(t *testing.T, root, name, content string, at time.Time) {
	t.Helper()
	path := filepath.Join(root, ".sessions-"+name)
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(path, at, at); err != nil {
		t.Fatal(err)
	}
}

func TestTheDirectoryListsEverySessionWithItsPaneWhenOurs(t *testing.T) {
	root := t.TempDir()
	now := time.Now()
	writeList(t, root, "a", "# workspace default\nwhistle-app\tclaude\twhistle\nmidnight-city\tclaude\tmidnight-city\n# workspace midnightDev\nmidnight-city\tclaude\tmidnight-city\napi\tclaude\tapi\napi\tcodex\tapi\n", now)
	writeList(t, root, "old", "# workspace gone\nghost\tclaude\tx\n", now.Add(-time.Hour))
	ours := map[string]string{"default/whistle-app": "w1:p1", "midnightDev/midnight-city": "w2:p1", "midnightDev/api": "w3:p1"}
	sessions := Directory(root, now, func(address string) string { return ours[address] })
	var got []string
	for _, s := range sessions {
		pane, _ := s["pane"].(string)
		got = append(got, s["address"].(string)+"|"+pane+"|"+map[bool]string{true: "clash", false: ""}[s["clash"].(bool)])
	}
	want := []string{"default/midnight-city||", "default/whistle-app|w1:p1|", "midnightDev/api||clash", "midnightDev/api||clash", "midnightDev/midnight-city|w2:p1|"}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("directory:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	if sessions[1]["kind"] != "claude" || sessions[1]["folder"] != "whistle" || sessions[1]["workspace"] != "default" || sessions[1]["name"] != "whistle-app" {
		t.Errorf("entry = %v", sessions[1])
	}
}

func TestOnlyAnAddressOfTheDirectoryThatOneSessionHasTakesASharedMessage(t *testing.T) {
	root := t.TempDir()
	now := time.Now()
	writeList(t, root, "a", "# workspace default\nmidnight-city\tclaude\tmc\n# workspace midnightDev\napi\tclaude\tapi\napi\tcodex\tapi\n", now)
	if to, err := Recipient(root, now, "DEFAULT/Midnight-City"); err != nil || to != "default/midnight-city" {
		t.Fatalf("Recipient = %q, %v", to, err)
	}
	for _, address := range []string{"midnightDev/api", "default/nobody", "", "midnight-city"} {
		if to, err := Recipient(root, now, address); err == nil {
			t.Errorf("Recipient(%q) = %q, want refused", address, to)
		}
	}
}
