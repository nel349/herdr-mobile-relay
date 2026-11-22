package app

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/0cv/herdr-mobile-relay/internal/coordinator"
	"github.com/0cv/herdr-mobile-relay/internal/herdr"
)

// claudeSessions corrects the conversation herdr reports for a Claude pane with the one Claude
// Code itself says it is on. Herdr learns a pane's conversation from Claude's SessionStart hook,
// and keeps it when /resume switches conversations inside the running process (midnight-city-2,
// 20 Nov 2026): the phone then shows a conversation that stopped. Claude Code keeps a record of
// each live process, <config>/sessions/<pid>.json, whose sessionId follows every switch.
//
// The pane's Claude is the leader of its foreground process group. It is looked up from herdr
// once per pane and terminal, and on each poll only checked to be the same process, by its start
// time: the record is trusted only when it names that pid and that start, so a record left by an
// earlier process with the same pid is never read as this one's.
type claudeSessions struct {
	processes paneProcessReader
	startOf   func(context.Context, int) (time.Time, error)
	// The folders Claude keeps its records in: beside each config folder's projects folder.
	records []string

	// noticed hears each correction once, when it starts: herdr goes on saying the old id.
	noticed func(pane, herdrSaid, claudeSays string)

	mu        sync.Mutex
	known     map[string]claudeProcess
	corrected map[string]string
}

type claudeProcess struct {
	terminal string
	pid      int
	start    time.Time
}

// maxClaudeProcessLookups bounds how many panes are looked up from herdr in one poll; the rest
// wait for the next.
const maxClaudeProcessLookups = 4

// claudeSessionID is the shape of a Claude Code conversation id. It names a file, so nothing else
// is taken.
var claudeSessionID = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

// claudeProcStart is how Claude Code writes a process's start in its record, in UTC, as ps does.
const claudeProcStart = "Mon Jan _2 15:04:05 2006"

func newClaudeSessions(processes paneProcessReader, startOf func(context.Context, int) (time.Time, error), projectRoots []string) *claudeSessions {
	records := make([]string, 0, len(projectRoots))
	for _, root := range projectRoots {
		records = append(records, filepath.Join(filepath.Dir(root), "sessions"))
	}
	return &claudeSessions{processes: processes, startOf: startOf, records: records, known: map[string]claudeProcess{}, corrected: map[string]string{}}
}

func isClaudeAgent(agent string) bool {
	switch strings.ToLower(strings.ReplaceAll(strings.TrimSpace(agent), "-", "")) {
	case "claude", "claudecode":
		return true
	}
	return false
}

func (c *claudeSessions) apply(ctx context.Context, agents []*coordinator.AgentState) {
	c.mu.Lock()
	defer c.mu.Unlock()
	lookups := 0
	live := make(map[string]bool, len(agents))
	for _, agent := range agents {
		if agent == nil || !isClaudeAgent(agent.Agent) || strings.TrimSpace(agent.Session) == "" ||
			(agent.SessionKind != "" && agent.SessionKind != "id") {
			continue
		}
		live[agent.PaneID] = true
		process, ok := c.known[agent.PaneID]
		if ok && process.terminal != agent.TerminalID {
			ok = false
		}
		if ok {
			if start, err := c.startOf(ctx, process.pid); err != nil || !start.Equal(process.start) {
				ok = false
			}
		}
		if !ok {
			delete(c.known, agent.PaneID)
			if lookups >= maxClaudeProcessLookups || ctx.Err() != nil {
				continue
			}
			lookups++
			found, err := c.lookUp(ctx, agent.PaneID)
			if err != nil {
				continue
			}
			found.terminal = agent.TerminalID
			c.known[agent.PaneID] = found
			process = found
		}
		id := c.recorded(process)
		if id == "" || id == strings.TrimSpace(agent.Session) {
			delete(c.corrected, agent.PaneID)
			continue
		}
		if c.corrected[agent.PaneID] != id && c.noticed != nil {
			c.noticed(agent.PaneID, strings.TrimSpace(agent.Session), id)
		}
		c.corrected[agent.PaneID] = id
		agent.Session = id
	}
	for pane := range c.known {
		if !live[pane] {
			delete(c.known, pane)
		}
	}
	for pane := range c.corrected {
		if !live[pane] {
			delete(c.corrected, pane)
		}
	}
}

func (c *claudeSessions) lookUp(ctx context.Context, pane string) (claudeProcess, error) {
	check, cancel := context.WithTimeout(ctx, 1500*time.Millisecond)
	defer cancel()
	info, err := c.processes.PaneProcessInfoFresh(check, pane)
	if err != nil {
		return claudeProcess{}, err
	}
	pid, ok := claudeLeader(info, pane)
	if !ok {
		return claudeProcess{}, errClaudeProcessUnavailable
	}
	start, err := c.startOf(check, pid)
	if err != nil {
		return claudeProcess{}, err
	}
	return claudeProcess{pid: pid, start: start}, nil
}

type claudeProcessError string

func (e claudeProcessError) Error() string { return string(e) }

const errClaudeProcessUnavailable = claudeProcessError("Claude foreground process is unavailable")

// claudeLeader is the pane's Claude: the leader of its foreground group, which also holds the
// servers and tools Claude started.
func claudeLeader(info *herdr.PaneProcessInfo, pane string) (int, bool) {
	if info == nil || info.PaneID != pane || info.ForegroundProcessGroupID <= 0 || info.ForegroundProcessGroupID == info.ShellPID {
		return 0, false
	}
	for _, process := range info.ForegroundProcesses {
		if process.PID == info.ForegroundProcessGroupID {
			return process.PID, len(process.Argv) > 0 && filepath.Base(process.Argv[0]) == "claude"
		}
	}
	return 0, false
}

// recorded is the conversation Claude Code's record for the process names, or "" when there is
// no record of that process.
func (c *claudeSessions) recorded(process claudeProcess) string {
	for _, dir := range c.records {
		data, err := os.ReadFile(filepath.Join(dir, strconv.Itoa(process.pid)+".json"))
		if err != nil {
			continue
		}
		var record struct {
			PID       int    `json:"pid"`
			SessionID string `json:"sessionId"`
			ProcStart string `json:"procStart"`
		}
		if json.Unmarshal(data, &record) != nil || record.PID != process.pid || !claudeSessionID.MatchString(record.SessionID) {
			continue
		}
		said, err := time.ParseInLocation(claudeProcStart, record.ProcStart, time.UTC)
		if err != nil || !said.Equal(process.start.UTC().Truncate(time.Second)) {
			continue
		}
		return record.SessionID
	}
	return ""
}
