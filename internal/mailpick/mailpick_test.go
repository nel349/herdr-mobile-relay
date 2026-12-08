package mailpick

import (
	"context"
	"crypto/tls"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/0cv/herdr-mobile-relay/internal/agentmail"
)

type harness struct {
	root    string
	now     time.Time
	picker  *Picker
	changes [][]Pick
	arrived []Pick
}

func newHarness(t *testing.T, instance string) *harness {
	t.Helper()
	h := &harness{root: t.TempDir(), now: time.Date(2026, 12, 7, 18, 0, 0, 0, time.UTC)}
	if err := os.MkdirAll(filepath.Join(h.root, "bin"), 0o700); err != nil {
		t.Fatal(err)
	}
	h.picker = New(Options{Root: h.root, Instance: instance, Now: func() time.Time { return h.now },
		Changed: func(p []Pick) { h.changes = append(h.changes, p) },
		Arrived: func(p Pick) { h.arrived = append(h.arrived, p) },
		Logger:  slog.New(slog.NewTextHandler(io.Discard, nil))})
	return h
}

const candidates = "default/midnight-city\tdefault\tmidnight-city\tclaude\tcity\t\n" +
	"midnightDev/midnight-city\tmidnightDev\tmidnight-city\tclaude\tcity\t\n" +
	"midnightDev/1\tmidnightDev\t1\tagy\tnorman\tclash\n"

// request writes a request folder as agent-mail's send does: request, candidates, body, made under
// a temporary name and renamed.
func (h *harness) request(t *testing.T, id, request string) {
	t.Helper()
	tmp := filepath.Join(h.root, Dir, ".tmp-"+id)
	if err := os.MkdirAll(tmp, 0o700); err != nil {
		t.Fatal(err)
	}
	for name, content := range map[string]string{"request": request, "candidates": candidates, "body": "The tests pass now.\n"} {
		if err := os.WriteFile(filepath.Join(tmp, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Rename(tmp, filepath.Join(h.root, Dir, id)); err != nil {
		t.Fatal(err)
	}
}

const local = "from: default/whistle-app-agy\ntried: midnight-city\nwhy: more than one session on this computer fits midnight-city\nsubject: Tests pass\nmachine: \nurl: \n"

func inbox(t *testing.T, root, folder string) []string {
	t.Helper()
	entries, _ := os.ReadDir(filepath.Join(root, folder, "inbox"))
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	return names
}

func TestAPickedSessionGetsTheMessage(t *testing.T) {
	h := newHarness(t, "main")
	h.picker.Tick()
	if _, err := os.Stat(filepath.Join(h.root, Dir, Ready+"-main")); err != nil {
		t.Fatal("a relay that takes picks keeps its marker, so send hands over")
	}
	h.request(t, "20261207T180000Z-a1b2c3", local)
	h.picker.Tick()
	waiting := h.picker.Waiting()
	if len(waiting) != 1 || len(h.arrived) != 1 || len(h.changes) != 1 {
		t.Fatalf("waiting %+v, arrived %d, changes %d", waiting, len(h.arrived), len(h.changes))
	}
	pick := waiting[0]
	if pick.From != "default/whistle-app-agy" || pick.Tried != "midnight-city" || pick.Subject != "Tests pass" || pick.Machine != "" ||
		len(pick.Candidates) != 3 || pick.Candidates[1].Address != "midnightDev/midnight-city" || !pick.Candidates[2].Clash {
		t.Fatalf("pick = %+v", pick)
	}
	if !pick.Created.Equal(h.now) || !pick.Expires.Equal(h.now.Add(Expire)) {
		t.Fatalf("created %v, expires %v", pick.Created, pick.Expires)
	}
	if _, err := os.Stat(filepath.Join(h.root, Dir, "20261207T180000Z-a1b2c3")); err == nil {
		t.Fatal("the request should be claimed")
	}
	// A second look does not show it twice.
	h.picker.Tick()
	if len(h.arrived) != 1 {
		t.Fatal("a claimed request arrives once")
	}

	said, err := h.picker.Answer(context.Background(), pick.ID, "MIDNIGHTDEV/midnight-city")
	if err != nil || !strings.HasPrefix(said, "Sent to midnightDev/midnight-city.") {
		t.Fatalf("answer: %q, %v", said, err)
	}
	files := inbox(t, h.root, "midnightDev--midnight-city")
	if len(files) != 1 || !strings.HasSuffix(files[0], "-from-default--whistle-app-agy.md") {
		t.Fatalf("inbox = %v", files)
	}
	data, _ := os.ReadFile(filepath.Join(h.root, "midnightDev--midnight-city", "inbox", files[0]))
	for _, line := range []string{"from: default/whistle-app-agy\n", "to: midnightDev/midnight-city\n", "subject: Tests pass\n", "reply-to: default/whistle-app-agy\n", "\nThe tests pass now.\n"} {
		if !strings.Contains(string(data), line) {
			t.Fatalf("message lacks %q:\n%s", line, data)
		}
	}
	if len(inbox(t, h.root, "default--midnight-city")) != 0 {
		t.Fatal("only the session picked gets it")
	}
	note(t, h.root, "Sent: Tests pass", "was sent to midnightDev/midnight-city, the session the user picked")
	if len(h.picker.Waiting()) != 0 || len(h.changes[len(h.changes)-1]) != 0 {
		t.Fatal("an answered pick no longer waits, and the phone hears so")
	}
	if entries, _ := os.ReadDir(filepath.Join(h.root, Dir)); len(entries) != 1 {
		t.Fatalf("left in the folder: %v, want the marker only", entries)
	}
	if _, err := h.picker.Answer(context.Background(), pick.ID, "midnightDev/midnight-city"); err != ErrNotWaiting {
		t.Fatalf("a second answer: %v, want ErrNotWaiting: nothing is sent twice", err)
	}
}

func TestOnlyAnOfferedSessionThatCanBeToldIsPicked(t *testing.T) {
	h := newHarness(t, "")
	h.request(t, "20261207T180000Z-a1b2c3", local)
	h.picker.Tick()
	id := h.picker.Waiting()[0].ID
	if _, err := h.picker.Answer(context.Background(), id, "default/whistle-app"); err == nil || !strings.Contains(err.Error(), "not one of the sessions offered") {
		t.Fatalf("a session not offered: %v", err)
	}
	if _, err := h.picker.Answer(context.Background(), id, "midnightDev/1"); err == nil || !strings.Contains(err.Error(), "rename one tab") {
		t.Fatalf("an address two sessions share: %v", err)
	}
	if len(h.picker.Waiting()) != 1 {
		t.Fatal("after a refused answer it still waits")
	}
	said, err := h.picker.Answer(context.Background(), id, "")
	if err != nil || said != "Not sent." {
		t.Fatalf("cancel: %q %v", said, err)
	}
	note(t, h.root, "Not sent: Tests pass", "the user cancelled it on their phone")
	entries, _ := os.ReadDir(h.root)
	for _, e := range entries {
		if strings.Contains(e.Name(), "midnight") {
			t.Fatalf("cancelled, yet %s was written", e.Name())
		}
	}
	if len(h.picker.Waiting()) != 0 {
		t.Fatal("cancelled, it no longer waits")
	}
}

func TestAnUnansweredPickExpiresWithNothingSent(t *testing.T) {
	h := newHarness(t, "")
	h.request(t, "20261207T180000Z-a1b2c3", local)
	h.picker.Tick()
	h.now = h.now.Add(Expire - time.Second)
	h.picker.Tick()
	if len(h.picker.Waiting()) != 1 {
		t.Fatal("it waits until it expires")
	}
	h.now = h.now.Add(time.Second)
	h.picker.Tick()
	if len(h.picker.Waiting()) != 0 || len(h.changes[len(h.changes)-1]) != 0 {
		t.Fatal("expired, it goes, and the phone hears so")
	}
	if entries, _ := os.ReadDir(filepath.Join(h.root, Dir)); len(entries) != 1 {
		t.Fatalf("left: %v", entries)
	}
	note(t, h.root, "Not sent: Tests pass", "did not pick a session for it within 30 minutes")
}

// note checks the sending session got one mail from the picker saying what became of its message.
func note(t *testing.T, root, subject, says string) {
	t.Helper()
	files := inbox(t, root, "default--whistle-app-agy")
	if len(files) != 1 || !strings.HasSuffix(files[0], "-from-whistle--picker.md") {
		t.Fatalf("the sender's inbox = %v, want one note from the picker", files)
	}
	data, _ := os.ReadFile(filepath.Join(root, "default--whistle-app-agy", "inbox", files[0]))
	if !strings.Contains(string(data), "subject: "+subject+"\n") || !strings.Contains(string(data), says) || !strings.Contains(string(data), "to: default/whistle-app-agy\n") {
		t.Fatalf("the note says:\n%s", data)
	}
}

func TestOfTwoRelaysOneClaimsARequest(t *testing.T) {
	a := newHarness(t, "a")
	b := &harness{root: a.root, now: a.now}
	b.picker = New(Options{Root: a.root, Instance: "b", Now: func() time.Time { return b.now },
		Arrived: func(p Pick) { b.arrived = append(b.arrived, p) }, Logger: slog.New(slog.NewTextHandler(io.Discard, nil))})
	a.request(t, "20261207T180000Z-a1b2c3", local)
	a.picker.Tick()
	b.picker.Tick()
	if len(a.arrived)+len(b.arrived) != 1 {
		t.Fatalf("arrived at a %d, b %d; want one in all", len(a.arrived), len(b.arrived))
	}
	// A relay that restarts takes back what it claimed.
	again := New(Options{Root: a.root, Instance: "a", Now: func() time.Time { return a.now }, Logger: slog.New(slog.NewTextHandler(io.Discard, nil))})
	again.load()
	if len(again.Waiting()) != 1 {
		t.Fatal("a restarted relay should take back its claimed pick")
	}
}

func TestABadRequestIsDropped(t *testing.T) {
	h := newHarness(t, "")
	h.request(t, "20261207T180000Z-a1b2c3", "from: not an/address/x\ntried: x\nsubject: s\n")
	h.request(t, "20261207T180001Z-a1b2c4", "from: default/a@mcbook-old\ntried: x\nsubject: s\nmachine: mcbook-old\nurl: https://evil.example.com:8442/mail\n")
	h.request(t, "20261207T180002Z-a1b2c5", "from: default/a\ntried: x\nsubject: two\x07lines\n")
	if err := os.MkdirAll(filepath.Join(h.root, Dir, "not-an-id"), 0o700); err != nil {
		t.Fatal(err)
	}
	h.picker.Tick()
	if len(h.picker.Waiting()) != 0 || len(h.arrived) != 0 {
		t.Fatalf("waiting %+v", h.picker.Waiting())
	}
	if _, err := os.Stat(filepath.Join(h.root, Dir, "not-an-id")); err != nil {
		t.Fatal("a folder that is not a request is left alone")
	}
}

// For another computer, the pick is posted to that computer's relay, as send posts mail. Here its
// mail endpoint is the real one, behind a server that adds the owner's Tailscale login, as
// Tailscale Serve does.
func TestAPickForAnotherComputerIsPostedToItsRelay(t *testing.T) {
	h := newHarness(t, "")
	far := t.TempDir()
	if err := os.MkdirAll(filepath.Join(far, "bin"), 0o700); err != nil {
		t.Fatal(err)
	}
	handler := agentmail.New(agentmail.Options{Root: far, OffFlag: filepath.Join(far, "off"),
		OwnerLogin: func() (string, error) { return "owner@example.com", nil },
		Logger:     slog.New(slog.NewTextHandler(io.Discard, nil))})
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.Header.Set("Tailscale-User-Login", "owner@example.com")
		handler.ServeHTTP(w, r)
	}))
	defer server.Close()
	h.picker.opts.Client = &http.Client{Timeout: 5 * time.Second, Transport: &http.Transport{
		TLSClientConfig: &tls.Config{InsecureSkipVerify: true},
		DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, network, server.Listener.Addr().String())
		},
	}}
	h.request(t, "20261207T180000Z-a1b2c3", "from: default/whistle-app@macbook\ntried: midnight-city\nwhy: x\nsubject: Tests pass\nmachine: mcbook-old\nurl: https://mcbook-old.tail.ts.net:8442/mail\n")
	h.picker.Tick()
	if len(h.picker.Waiting()) != 1 || h.picker.Waiting()[0].Machine != "mcbook-old" {
		t.Fatalf("waiting %+v", h.picker.Waiting())
	}
	said, err := h.picker.Answer(context.Background(), "20261207T180000Z-a1b2c3", "midnightDev/midnight-city")
	if err != nil || !strings.HasPrefix(said, "Sent to midnightDev/midnight-city on mcbook-old.") {
		t.Fatalf("answer %q %v", said, err)
	}
	files := inbox(t, far, "midnightDev--midnight-city")
	if len(files) != 1 || !strings.HasSuffix(files[0], "-from-default--whistle-app@macbook.md") {
		t.Fatalf("the other computer's inbox = %v", files)
	}
	// The sender here is told, by its address without the machine.
	sender := inbox(t, h.root, "default--whistle-app")
	if len(sender) != 1 {
		t.Fatalf("the sender's inbox = %v", sender)
	}
	if data, _ := os.ReadFile(filepath.Join(h.root, "default--whistle-app", "inbox", sender[0])); !strings.Contains(string(data), "midnightDev/midnight-city@mcbook-old") {
		t.Fatalf("the note says:\n%s", data)
	}

	// The other computer off: the pick still waits, to be tried again or cancelled.
	server.Close()
	h.request(t, "20261207T180001Z-a1b2c4", "from: default/whistle-app@macbook\ntried: midnight-city\nwhy: x\nsubject: Again\nmachine: mcbook-old\nurl: https://mcbook-old.tail.ts.net:8442/mail\n")
	h.picker.Tick()
	if _, err := h.picker.Answer(context.Background(), "20261207T180001Z-a1b2c4", "midnightDev/midnight-city"); err == nil || !strings.Contains(err.Error(), "did not answer") {
		t.Fatalf("an unreachable computer: %v", err)
	}
	if len(h.picker.Waiting()) != 1 {
		t.Fatal("not delivered, it still waits")
	}
}

// The pick names the sending session's pane, once the relay knows it, so the phone shows it in
// that conversation; to another computer the sender is written <address>@<here>.
func TestAPickNamesItsSendersPane(t *testing.T) {
	h := newHarness(t, "")
	known := map[string]string{}
	var asked []string
	h.picker.opts.Sender = func(address string) string {
		asked = append(asked, address)
		return known[address]
	}
	h.request(t, "20261207T180000Z-a1b2c3", local)
	h.request(t, "20261207T180001Z-a1b2c4", "from: default/whistle-app@macbook\ntried: midnight-city\nwhy: x\nsubject: Far\nmachine: mcbook-old\nurl: https://mcbook-old.tail.ts.net:8442/mail\n")
	h.picker.Tick()
	if waiting := h.picker.Waiting(); waiting[0].Pane != "" || waiting[1].Pane != "" {
		t.Fatalf("no session known yet, panes %q %q", waiting[0].Pane, waiting[1].Pane)
	}
	changes := len(h.changes)
	known["default/whistle-app-agy"] = "w3:p1"
	known["default/whistle-app"] = "w4:p1"
	h.picker.Tick()
	waiting := h.picker.Waiting()
	if waiting[0].Pane != "w3:p1" || waiting[1].Pane != "w4:p1" {
		t.Fatalf("panes %q %q, want w3:p1 and w4:p1", waiting[0].Pane, waiting[1].Pane)
	}
	if len(h.changes) != changes+1 {
		t.Fatal("the phone should hear once the sender's session is known")
	}
	for _, address := range asked {
		if strings.Contains(address, "@") {
			t.Fatalf("asked for %q: the sender is looked up by its address alone", address)
		}
	}
	h.picker.Tick()
	if len(h.changes) != changes+1 {
		t.Fatal("a pane already known is not news")
	}
}

func TestAnAgentCanAskTheOwnerToPickEvenWhenItsGuessFits(t *testing.T) {
	h := newHarness(t, "")
	h.request(t, "20261208T060000Z-a1b2c5", "from: default/whistle-app\ntried: default/midnight-city\nwhy: whistle-app asks you to pick who gets it\nsubject: Brief\nmachine: \nurl: \nbest: default/midnight-city\nask: yes\n")
	h.request(t, "20261207T180000Z-a1b2c3", local)
	h.picker.Tick()
	waiting := h.picker.Waiting()
	if len(waiting) != 2 {
		t.Fatalf("waiting = %d, want 2", len(waiting))
	}
	for _, pick := range waiting {
		if want := pick.ID == "20261208T060000Z-a1b2c5"; pick.Ask != want {
			t.Errorf("%s: Ask = %v, want %v", pick.ID, pick.Ask, want)
		}
	}
	said, err := h.picker.Answer(context.Background(), "20261208T060000Z-a1b2c5", "default/midnight-city")
	if err != nil || !strings.HasPrefix(said, "Sent to default/midnight-city.") {
		t.Fatalf("answer = %q, %v", said, err)
	}
	if got := inbox(t, h.root, "default--midnight-city"); len(got) != 1 {
		t.Fatalf("the guess, picked, should get it: inbox %v", got)
	}
}
