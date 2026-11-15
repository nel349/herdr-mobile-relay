package coordinator

import (
	"testing"
	"time"

	"github.com/0cv/herdr-mobile-relay/internal/herdr"
)

// Each agent carries the shells in its own tab, never another tab's, and commands may reach those
// shells; a pane that is in no agent's tab stays out of reach.
func TestTabPanesAreTheShellsBesideAnAgent(t *testing.T) {
	state := testState()
	poller := NewPoller(nil, state, time.Second, testLogger())
	agentPane := herdr.Pane{ID: "w1:p1", TabID: "w1:t1", Agent: "claude", Cwd: "/work/app"}
	other := herdr.Pane{ID: "w1:p5", TabID: "w1:t2", Agent: "claude", Cwd: "/work/other"}
	agents := poller.agentsFromTopology([]herdr.Pane{agentPane, other}, nil)
	attachTabPanes(agents, []herdr.Pane{
		agentPane,
		{ID: "w1:p2", TabID: "w1:t1", TerminalID: "term-2", Cwd: "/work/app", TerminalTitle: "~/work/app"},
		{ID: "w1:p3", TabID: "w1:t1", TerminalID: "term-3", Cwd: "/work/app/web", TerminalTitle: "npm run dev"},
		other,
		{ID: "w1:p7", TabID: "w1:t3", Cwd: "/elsewhere"},
	})
	state.CommitInventory(agents, state.RevisionCounter())

	stored, ok := state.Agent("w1:p1")
	want := []TabPane{{PaneID: "w1:p2", TerminalID: "term-2", Title: "~/work/app", Cwd: "/work/app"}, {PaneID: "w1:p3", TerminalID: "term-3", Title: "npm run dev", Cwd: "/work/app/web"}}
	if !ok || len(stored.TabPanes) != len(want) || stored.TabPanes[0] != want[0] || stored.TabPanes[1] != want[1] {
		t.Fatalf("tab panes = %#v, want %#v", stored.TabPanes, want)
	}
	if lonely, _ := state.Agent("w1:p5"); len(lonely.TabPanes) != 0 {
		t.Fatalf("an agent alone in its tab got %#v", lonely.TabPanes)
	}
	for _, pane := range []string{"w1:p2", "w1:p3"} {
		if _, active := state.PaneSession(pane); !active {
			t.Fatalf("%s beside an agent is out of reach", pane)
		}
		// The scheduler asks again once a command has run: its outcome must be known.
		if !state.PaneSessionCurrent(pane, 0) {
			t.Fatalf("%s beside an agent is not current after a command", pane)
		}
	}
	if state.PaneSessionCurrent("w1:p7", 0) {
		t.Fatal("a pane in no agent's tab is current")
	}
	if _, active := state.PaneSession("w1:p7"); active {
		t.Fatal("a pane in no agent's tab is reachable")
	}

	// Closed on the laptop, a shell is out of reach once the next look no longer lists it.
	agents = poller.agentsFromTopology([]herdr.Pane{agentPane, other}, nil)
	attachTabPanes(agents, []herdr.Pane{agentPane, {ID: "w1:p3", TabID: "w1:t1", Cwd: "/work/app/web"}, other})
	state.CommitInventory(agents, state.RevisionCounter())
	if _, active := state.PaneSession("w1:p2"); active {
		t.Fatal("a closed shell is still reachable")
	}
}
