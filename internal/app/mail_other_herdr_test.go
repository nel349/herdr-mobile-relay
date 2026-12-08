package app

import (
	"encoding/json"
	"testing"

	"github.com/0cv/herdr-mobile-relay/internal/herdr"
)

// The panes and tabs of a Herdr session, as `herdr pane list` and `herdr tab list` give them
// (shape taken from Herdr 6 Dec 2026; the pane list carries no tab label).
const otherPanesJSON = `[
 {"agent_status":"unknown","cwd":"/home/dev","pane_id":"w1:p1","tab_id":"w1:t1","workspace_id":"w1"},
 {"agent":"claude","agent_session":{"agent":"claude","kind":"id","value":"3e017d6d"},"agent_status":"idle","cwd":"/home/dev/build-club","pane_id":"w1:p2","tab_id":"w1:t5","workspace_id":"w1"},
 {"agent":"agy","agent_status":"working","cwd":"/home/dev/tech mod","pane_id":"w1:p3","tab_id":"w1:t6","workspace_id":"w1","name":"Reviewing PR 12"}
]`

const otherTabsJSON = `[
 {"tab_id":"w1:t1","workspace_id":"w1","label":"1","number":1},
 {"tab_id":"w1:t5","workspace_id":"w1","label":"build-club-1","number":5},
 {"tab_id":"w1:t6","workspace_id":"w1","label":"tech mod 2","number":6}
]`

func TestTheSessionsOfAnotherHerdrSessionAreNamedByTheirTabs(t *testing.T) {
	var panes []herdr.Pane
	var tabs []herdr.Tab
	if err := json.Unmarshal([]byte(otherPanesJSON), &panes); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(otherTabsJSON), &tabs); err != nil {
		t.Fatal(err)
	}
	socket := "/home/dev/.config/herdr/sessions/midnightDev/herdr.sock"
	got := otherAgents(socket, "midnightDev", panes, tabs)
	if len(got) != 2 {
		t.Fatalf("agents = %+v; want the two panes with an agent, not the shell", got)
	}
	club := got[0]
	if club.Tab != "build-club-1" || club.Name != "build-club-1" || club.Kind != "claude" || club.Status != "idle" || club.Folder != "build-club" {
		t.Fatalf("build-club-1 = %+v", club)
	}
	if club.MailName() != "build-club-1" {
		t.Fatalf("its mail name = %q", club.MailName())
	}
	// Its address names the Herdr session it runs in, as whoami there prints it.
	if club.Workspace != "midnightDev" || club.Address() != "midnightDev/build-club-1" {
		t.Fatalf("build-club-1's address = %q (workspace %q), want midnightDev/build-club-1", club.Address(), club.Workspace)
	}
	mod := got[1]
	if mod.Tab != "tech mod 2" || mod.MailName() != "tech-mod-2" || mod.Folder != "tech mod" || len(mod.Also) != 1 || mod.Also[0] != "Reviewing PR 12" {
		t.Fatalf("tech mod 2 = %+v (mail name %q)", mod, mod.MailName())
	}

	// Each pane id leads back to its Herdr session and its pane there, whatever the socket path.
	for _, agent := range got {
		gotSocket, pane, ok := otherPane(agent.PaneID)
		if !ok || gotSocket != socket {
			t.Fatalf("otherPane(%q) = %q, %q, %v", agent.PaneID, gotSocket, pane, ok)
		}
	}
	if _, pane, _ := otherPane(club.PaneID); pane != "w1:p2" {
		t.Fatalf("build-club-1's pane = %q, want w1:p2", pane)
	}
	for _, id := range []string{"w1:p2", "herdr-session|", "herdr-session|/s.sock|", "herdr-session||w1:p2"} {
		if _, _, ok := otherPane(id); ok {
			t.Errorf("otherPane(%q) should not be another Herdr session's pane", id)
		}
	}
}
