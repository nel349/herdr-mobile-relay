package coordinator

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/0cv/herdr-mobile-relay/internal/herdr"
)

// Through the one-step launch the phone uses with a current Herdr, agy gets the
// mail folder, as on the older path.
func TestOneStepAgyLaunchGetsTheMailFolder(t *testing.T) {
	root := filepath.Join(t.TempDir(), "mail")
	if err := os.MkdirAll(filepath.Join(root, "bin"), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("AGENT_MAIL_HOME", root)
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	for _, kind := range []string{"agy", "antigravity-cli"} {
		t.Run(kind, func(t *testing.T) {
			f := newLaunchFixture(t)
			profile, _ := f.dispatcher.profiles.Profile("claude")
			profile.Kind, profile.Argv = kind, []string{"/fixture/agy"}
			b := &coreLaunchBackend{Backend: f.dispatcher.herdr, pane: herdr.Pane{ID: f.target.PaneID, TerminalID: f.target.TerminalID}}
			f.dispatcher.lifecycle.herdr = b
			if _, err := f.dispatcher.lifecycle.Start(f.ctx, profile, StartRequest{Name: "fixture", Cwd: f.cwd}); err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(b.argv, []string{"/fixture/agy", "--add-dir", root}) {
				t.Fatalf("argv = %v", b.argv)
			}
		})
	}
}
