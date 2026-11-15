package app

import (
	"testing"

	"github.com/0cv/herdr-mobile-relay/internal/coordinator"
	"github.com/0cv/herdr-mobile-relay/internal/protocol"
)

// A shell beside an agent is reached by its exact terminal; a stale or borrowed target is refused,
// and so is a pane that is in no agent's tab.
func TestValidateExactPaneTargetReachesAShellBesideAnAgent(t *testing.T) {
	server := testServer()
	server.state.CommitInventory([]*coordinator.AgentState{{
		PaneID: "pane-1", ServerSessionID: "primary", TerminalID: "terminal-1", SessionID: "agent-session-1",
		TabPanes: []coordinator.TabPane{{PaneID: "pane-2", TerminalID: "terminal-2", Cwd: "/work"}},
	}}, server.state.RevisionCounter())
	exact := protocol.TargetRef{ServerSessionID: "primary", PaneID: "pane-2", TerminalID: "terminal-2"}
	if err := validateExactPaneTarget(server.state, protocol.Inbound{PaneID: "pane-2", Target: &exact}, true); err != nil {
		t.Fatalf("the shell's exact target was rejected: %#v", err)
	}
	for name, mutate := range map[string]func(*protocol.TargetRef){
		"server session": func(target *protocol.TargetRef) { target.ServerSessionID = "other" },
		"terminal":       func(target *protocol.TargetRef) { target.TerminalID = "terminal-1" },
		"no terminal":    func(target *protocol.TargetRef) { target.TerminalID = "" },
		"agent session":  func(target *protocol.TargetRef) { target.AgentSessionID = "agent-session-1" },
	} {
		t.Run(name, func(t *testing.T) {
			changed := exact
			mutate(&changed)
			if err := validateExactPaneTarget(server.state, protocol.Inbound{PaneID: "pane-2", Target: &changed}, true); err == nil {
				t.Fatal("a stale target for the shell was accepted")
			}
		})
	}
	elsewhere := protocol.TargetRef{ServerSessionID: "primary", PaneID: "pane-9", TerminalID: "terminal-9"}
	if err := validateExactPaneTarget(server.state, protocol.Inbound{PaneID: "pane-9", Target: &elsewhere}, true); err == nil {
		t.Fatal("a pane in no agent's tab was accepted")
	}
}
