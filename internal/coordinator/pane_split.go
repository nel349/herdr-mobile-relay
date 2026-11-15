package coordinator

import (
	"context"
)

// HandlePaneSplit opens a shell beside an agent, in the agent's folder, as a new terminal in its
// tab. The laptop keeps its focus; the new pane is the phone's to open.
func (d *Dispatcher) HandlePaneSplit(ctx context.Context, requestID, paneID string) *CommandResult {
	const action = "pane_split"
	agent, ok := d.state.Agent(paneID)
	if paneID == "" || !ok {
		return d.fail(requestID, action, paneID, "Agent is unavailable")
	}
	commandCtx, cancel := context.WithTimeout(ctx, workspaceCommandDeadline)
	defer cancel()
	d.admitTopology(ctx)
	d.topologyMu.Lock()
	defer d.topologyMu.Unlock()
	pane, err := d.herdr.PaneSplit(commandCtx, paneID, agent.Cwd)
	if err != nil {
		return d.failTopologyErr(requestID, action, paneID, err)
	}
	d.topologyChanged()
	d.recordActivity(action, "created", "Opened a terminal beside "+agent.Name, paneID, requestID)
	return completed(requestID, action, paneID, map[string]any{
		"new_pane_id": pane.ID,
		"tab_id":      pane.TabID,
		"cwd":         pane.Cwd,
	})
}
