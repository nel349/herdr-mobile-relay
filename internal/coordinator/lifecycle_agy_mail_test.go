package coordinator

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/0cv/herdr-mobile-relay/internal/agentmail"
	"github.com/0cv/herdr-mobile-relay/internal/herdr"
	"github.com/0cv/herdr-mobile-relay/internal/profiles"
)

// An Antigravity CLI started from the phone gets the agent-mail folder added to
// its workspace, so reading mail stays in its sandbox and asks nothing; other
// agents, and agy when there is no mail folder, are started as before.
func TestKindAgentArgsAddsTheMailFolderForAgyOnly(t *testing.T) {
	cases := []struct {
		name, kind, hermes, mail string
		want                     []string
	}{
		{name: "agy with mail", kind: "agy", mail: "/home/person/.agent-mail", want: []string{"--add-dir", "/home/person/.agent-mail"}},
		{name: "agy without mail", kind: "agy"},
		// The profile the phone starts agy with, found through Herdr's integration.
		{name: "antigravity-cli with mail", kind: "antigravity-cli", mail: "/home/person/.agent-mail", want: []string{"--add-dir", "/home/person/.agent-mail"}},
		{name: "antigravity-cli without mail", kind: "antigravity-cli"},
		{name: "claude with mail", kind: "claude", mail: "/home/person/.agent-mail"},
		{name: "codex with mail", kind: "codex", mail: "/home/person/.agent-mail"},
		{name: "hermes keeps its profile", kind: "hermes", hermes: "apollo", mail: "/home/person/.agent-mail", want: []string{"-p", "apollo"}},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			got, err := kindAgentArgs(test.kind, test.hermes, test.mail)
			if err != nil {
				t.Fatalf("kindAgentArgs() error = %v", err)
			}
			if !reflect.DeepEqual(got, test.want) {
				t.Fatalf("kindAgentArgs(%q) = %#v, want %#v", test.kind, got, test.want)
			}
		})
	}
	if _, err := kindAgentArgs("hermes", "Bad Name", "/m"); err == nil {
		t.Fatal("a malformed Hermes profile must still be refused")
	}
}

// The folder is offered only when agent-mail is installed (its bin folder) and
// not turned off (whistle mail off writes the off flag).
func TestFolderForAgentsFollowsInstallAndSwitch(t *testing.T) {
	root := filepath.Join(t.TempDir(), "mail")
	config := t.TempDir()
	t.Setenv("AGENT_MAIL_HOME", root)
	t.Setenv("XDG_CONFIG_HOME", config)
	if got := agentmail.FolderForAgents(); got != "" {
		t.Fatalf("not installed: FolderForAgents() = %q, want none", got)
	}
	if err := os.MkdirAll(filepath.Join(root, "bin"), 0o700); err != nil {
		t.Fatal(err)
	}
	if got := agentmail.FolderForAgents(); got != root {
		t.Fatalf("installed: FolderForAgents() = %q, want %q", got, root)
	}
	off := filepath.Join(config, "whistle", "agent-mail-off")
	if err := os.MkdirAll(filepath.Dir(off), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(off, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if got := agentmail.FolderForAgents(); got != "" {
		t.Fatalf("turned off: FolderForAgents() = %q, want none", got)
	}
}

type argsBackend struct {
	recordingBackend
	kind string
	args []string
}

// The new shell shows its prompt, so the start goes on.
func (b *argsBackend) ReadPaneVisible(context.Context, string, int, string) (herdr.PaneRead, error) {
	return herdr.PaneRead{Content: []byte("person@laptop project % ")}, nil
}

func (b *argsBackend) StartAgent(_ context.Context, _, kind, _ string, _ int, args ...string) (string, error) {
	b.kind, b.args = kind, args
	return "", nil
}

// Through the real start path: an agy profile reaches Herdr with --add-dir and
// the mail folder after the separator Herdr passes on to agy.
func TestStartingAgyPassesTheMailFolderToHerdr(t *testing.T) {
	root := filepath.Join(t.TempDir(), "mail")
	if err := os.MkdirAll(filepath.Join(root, "bin"), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("AGENT_MAIL_HOME", root)
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	backend := &argsBackend{}
	lifecycle := &Lifecycle{herdr: backend, waitForRetry: func(context.Context, time.Duration) bool { return false }}
	// Both names agy's profile can carry: Herdr's kind, and the integration's id.
	for _, kind := range []string{"agy", "antigravity-cli"} {
		backend.kind, backend.args = "", nil
		err := lifecycle.startInTarget(context.Background(), profiles.Profile{ID: kind, Kind: kind}, StartRequest{Name: "probe"}, "w1:p1")
		if err != nil {
			t.Fatalf("startInTarget(%s) error = %v", kind, err)
		}
		if backend.kind != kind || !reflect.DeepEqual(backend.args, []string{"--add-dir", root}) {
			t.Fatalf("Herdr got kind %q args %#v, want %s with --add-dir %s", backend.kind, backend.args, kind, root)
		}
	}
}
