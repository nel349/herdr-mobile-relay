package mailwake

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestAnAddressReadsBackFromItsFolder(t *testing.T) {
	for _, address := range []string{"midnightDev/tech-mod-1", "default/midnight-city", "w-/x", "mn-cli", "a.b/c_d"} {
		folder := Folder(address)
		if folder == "" {
			t.Fatalf("Folder(%q) is none", address)
		}
		workspace, name, ok := FolderAddress(folder)
		if !ok || Address(workspace, name) != address {
			t.Fatalf("%q: folder %q reads back as %q/%q (%v)", address, folder, workspace, name, ok)
		}
	}
	if got := Folder("midnightDev/tech-mod-1"); got != "midnightDev--tech-mod-1" {
		t.Fatalf("folder = %q", got)
	}
	// Never a folder outside the mail folder, nor one that reads as two addresses.
	for _, bad := range []string{"", "/x", "w/", "a/b/c", "../x", "w/..", ".w/x", "w/.x", "-w/x", "w/-x", "w--v/x", "w/x--y", "w@m/x", "w x/y", "w\\v/x"} {
		if folder := Folder(bad); folder != "" {
			t.Errorf("Folder(%q) = %q, want none", bad, folder)
		}
	}
	for _, bad := range []string{"--x", "w--", "a--b--c-", "w--.x", "w--x/y"} {
		if _, _, ok := FolderAddress(bad); ok {
			t.Errorf("FolderAddress(%q) should be none", bad)
		}
	}
}

// Two sessions with one name in two workspaces: mail to each address is told to its own session,
// and mail to the name alone to neither (7 Dec 2026: midnight-city in default and in midnightDev).
func TestEachAddressReachesItsOwnSession(t *testing.T) {
	h := newHarness(t)
	h.agents = []Agent{
		{PaneID: "w1:p1", Kind: "claude", Name: "midnight-city", Tab: "midnight-city", Workspace: "default", Status: "idle"},
		{PaneID: "herdr-session|/s|w1:p8", Kind: "claude", Name: "midnight-city", Tab: "midnight-city", Workspace: "midnightDev", Status: "idle"},
	}
	h.screens["w1:p1"] = claudeIdle
	h.screens["herdr-session|/s|w1:p8"] = claudeIdle
	h.mail(t, "midnightDev--midnight-city", "2026-12-07T100000Z-aaaaaa-from-default--whistle-app.md", "default/whistle-app")
	h.waker.Tick(context.Background())
	if len(h.typed) != 1 || h.typed[0].pane != "herdr-session|/s|w1:p8" {
		t.Fatalf("typed %+v, want once, into the midnightDev session", h.typed)
	}
	want := "New agent-mail from default/whistle-app. Read it with ~/.agent-mail/bin/next --now midnightDev/midnight-city and handle it as your agent-mail skill says. (Sent by the Whistle relay, not typed by the user.)"
	if h.typed[0].text != want {
		t.Fatalf("text = %q", h.typed[0].text)
	}
	if !markerAt(h, "midnightDev--midnight-city") {
		t.Fatal("the address's folder should carry the marker: next and send read it")
	}

	h.mail(t, "default--midnight-city", "2026-12-07T100001Z-bbbbbb-from-pod.md", "pod")
	h.waker.Tick(context.Background())
	if len(h.typed) != 2 || h.typed[1].pane != "w1:p1" || !strings.Contains(h.typed[1].text, "next --now default/midnight-city ") {
		t.Fatalf("typed %+v, want the default session told second", h.typed)
	}

	// The name alone fits both: neither is told, and its folder carries no marker.
	h.mail(t, "midnight-city", "2026-12-07T100002Z-cccccc-from-pod.md", "pod")
	h.waker.Tick(context.Background())
	if len(h.typed) != 2 || markerAt(h, "midnight-city") {
		t.Fatalf("mail to a name two sessions have was told: %+v", h.typed)
	}
	// Wrong workspace: nobody.
	h.mail(t, "antigravity--midnight-city", "2026-12-07T100003Z-dddddd-from-pod.md", "pod")
	h.waker.Tick(context.Background())
	if len(h.typed) != 2 || markerAt(h, "antigravity--midnight-city") {
		t.Fatalf("mail to an address no session has was told: %+v", h.typed)
	}
	// The workspace is matched whatever its case, as the file system may.
	h.mail(t, "MIDNIGHTDEV--midnight-city", "2026-12-07T100004Z-eeeeee-from-pod.md", "pod")
	h.waker.Tick(context.Background())
	if len(h.typed) != 3 || h.typed[2].pane != "herdr-session|/s|w1:p8" {
		t.Fatalf("typed %+v", h.typed)
	}
}

// A session with a name no other has is told of mail to its bare name, with its address, so that
// one command reads both.
func TestMailToABareNameIsToldWithTheSessionsAddress(t *testing.T) {
	h := newHarness(t)
	h.agents = []Agent{{PaneID: "w1:p1", Kind: "claude", Name: "tech-mod-1", Tab: "tech-mod-1", Workspace: "midnightDev", Status: "idle"}}
	h.screens["w1:p1"] = claudeIdle
	h.mail(t, "tech-mod-1", "2026-12-07T100000Z-aaaaaa-from-mn-cli.md", "mn-cli")
	h.waker.Tick(context.Background())
	if len(h.typed) != 1 || !strings.Contains(h.typed[0].text, "next --now midnightDev/tech-mod-1 ") {
		t.Fatalf("typed %+v", h.typed)
	}
	if !markerAt(h, "tech-mod-1") {
		t.Fatal("the bare name's folder should carry the marker while one session has it")
	}
}

// The list groups the sessions by workspace under a line that readers from before workspaces skip,
// and the names read back with their addresses; a name one workspace has twice clashes.
func TestTheListNamesEachSessionsWorkspace(t *testing.T) {
	h := newHarness(t)
	agents := []Agent{
		{PaneID: "a", Kind: "claude", Name: "whistle-app", Tab: "whistle-app", Folder: "whistle", Workspace: "default", Status: "idle"},
		{PaneID: "b", Kind: "claude", Name: "midnight-city", Tab: "midnight-city", Folder: "midnight-city", Workspace: "default", Status: "idle"},
		{PaneID: "c", Kind: "claude", Name: "midnight-city", Tab: "midnight-city", Folder: "midnight-city", Workspace: "midnightDev", Status: "idle"},
		{PaneID: "d", Kind: "claude", Name: "1", Tab: "1", Folder: "norman", Workspace: "midnightDev", Status: "idle"},
		{PaneID: "e", Kind: "agy", Name: "1", Tab: "1", Folder: "norman", Workspace: "midnightDev", Status: "idle"},
		{PaneID: "f", Kind: "codex", Name: "loose", Tab: "loose", Folder: "x", Status: "idle"},
	}
	waker := New(Options{Root: h.root, Instance: "main", Herdr: "/h.sock", Agents: func() []Agent { return agents },
		Screen: func(context.Context, string) (string, error) { return "", errors.New("none") },
		Type:   func(context.Context, string, string, string) error { return nil },
		Logger: slog.New(slog.NewTextHandler(io.Discard, nil))})
	waker.Tick(context.Background())
	want := "# herdr /h.sock\n" +
		"loose\tcodex\tx\n" +
		"# workspace default\n" +
		"midnight-city\tclaude\tmidnight-city\n" +
		"whistle-app\tclaude\twhistle\n" +
		"# workspace midnightDev\n" +
		"1\tagy\tnorman\n" +
		"1\tclaude\tnorman\n" +
		"midnight-city\tclaude\tmidnight-city\n"
	if got := readList(t, filepath.Join(h.root, List+"-main")); got != want {
		t.Fatalf("list =\n%s\nwant\n%s", got, want)
	}
	got := Names(h.root, time.Now())
	addresses := []string{}
	for _, n := range got {
		flags := ""
		if n.Shared {
			flags += " shared"
		}
		if n.Clash {
			flags += " clash"
		}
		addresses = append(addresses, n.Address+flags)
	}
	if strings.Join(addresses, ", ") != "loose, default/midnight-city shared, default/whistle-app, midnightDev/1 shared clash, midnightDev/1 shared clash, midnightDev/midnight-city shared" {
		t.Fatalf("names = %s", strings.Join(addresses, ", "))
	}
	if got[1].Workspace != "default" || got[1].Name != "midnight-city" {
		t.Fatalf("names[1] = %+v", got[1])
	}
}

// A relay that lists a session under its workspace leaves the session of the same name in another
// Herdr session to the relay that tells it; one from before workspaces still holds its names.
func TestAnotherRelaysSessionsAreKnownByAddress(t *testing.T) {
	h := newHarness(t)
	now := time.Now()
	write := func(file, content string) {
		path := filepath.Join(h.root, file)
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(path, now, now); err != nil {
			t.Fatal(err)
		}
	}
	write(List+"-other", "# herdr /other.sock\n# workspace default\nmidnight-city\tclaude\tcity\n")
	write(List+"-old", "tech-mod-1\tclaude\ttech\n")
	waker := New(Options{Root: h.root, Instance: "main", Agents: func() []Agent { return nil },
		Screen: func(context.Context, string) (string, error) { return "", errors.New("none") },
		Type:   func(context.Context, string, string, string) error { return nil },
		Logger: slog.New(slog.NewTextHandler(io.Discard, nil))})
	listed := waker.ListedElsewhere(now)
	if Lists(listed, Agent{Tab: "midnight-city", Workspace: "midnightDev"}) {
		t.Fatal("midnightDev/midnight-city is listed by no relay; the other lists default/midnight-city")
	}
	if !Lists(listed, Agent{Tab: "midnight-city", Workspace: "default"}) {
		t.Fatal("default/midnight-city is the other relay's")
	}
	if !Lists(listed, Agent{Tab: "tech-mod-1", Workspace: "midnightDev"}) {
		t.Fatal("a relay from before workspaces lists tech-mod-1 by its name: it tells it")
	}
}

// Pane names the session an address belongs to, as of the last look, so the phone can show a
// message waiting for a pick in the conversation of the session that sent it.
func TestPaneNamesTheSessionOfAnAddress(t *testing.T) {
	h := newHarness(t)
	h.agents = []Agent{
		{PaneID: "w1:p1", Kind: "claude", Name: "midnight-city", Tab: "midnight-city", Workspace: "default", Status: "idle"},
		{PaneID: "w2:p1", Kind: "claude", Name: "midnight-city", Tab: "midnight-city", Workspace: "midnightDev", Status: "idle"},
		{PaneID: "w3:p1", Kind: "agy", Name: "whistle-app-agy", Tab: "whistle app agy", Workspace: "default", Status: "working"},
	}
	if pane := h.waker.Pane("default/whistle-app-agy"); pane != "" {
		t.Fatalf("before any look, Pane = %q, want none", pane)
	}
	h.waker.Tick(context.Background())
	for address, want := range map[string]string{
		"default/whistle-app-agy":   "w3:p1",
		"MIDNIGHTDEV/midnight-city": "w2:p1",
		"default/midnight-city":     "w1:p1",
		"whistle-app-agy":           "w3:p1",
		"midnight-city":             "", // two sessions have it
		"antigravity/midnight-city": "",
		"not an/address/at all":     "",
	} {
		if got := h.waker.Pane(address); got != want {
			t.Errorf("Pane(%q) = %q, want %q", address, got, want)
		}
	}
}

func TestAddressNamesTheAddressOfAPane(t *testing.T) {
	h := newHarness(t)
	h.agents = []Agent{
		{PaneID: "w1:p1", Kind: "claude", Name: "midnight-city", Tab: "midnight-city", Workspace: "default", Status: "idle"},
		{PaneID: "w2:p1", Kind: "claude", Name: "midnight-city", Tab: "midnight-city", Workspace: "midnightDev", Status: "idle"},
		{PaneID: "w3:p1", Kind: "agy", Name: "whistle-app-agy", Tab: "whistle app agy", Workspace: "default", Status: "working"},
		{PaneID: "w4:p1", Kind: "claude", Name: "api", Tab: "api", Workspace: "default", Status: "idle"},
		{PaneID: "w4:p2", Kind: "claude", Name: "api", Tab: "api", Workspace: "default", Status: "idle"},
	}
	if address := h.waker.Address("w3:p1"); address != "" {
		t.Fatalf("before any look, Address = %q, want none", address)
	}
	h.waker.Tick(context.Background())
	for pane, want := range map[string]string{
		"w1:p1": "default/midnight-city",
		"w2:p1": "midnightDev/midnight-city",
		"w3:p1": "default/whistle-app-agy",
		"w4:p1": "", // its address is another session's too: mail to it reaches neither
		"w9:p9": "",
	} {
		if got := h.waker.Address(pane); got != want {
			t.Errorf("Address(%q) = %q, want %q", pane, got, want)
		}
	}
}
