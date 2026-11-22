package app

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/0cv/herdr-mobile-relay/internal/coordinator"
	"github.com/0cv/herdr-mobile-relay/internal/herdr"
)

// midnight-city-2, 20 Nov 2026: the pane's Claude was started as `claude --resume 805ec6a9…`
// and later switched to f1bce986 with /resume. Herdr kept 805ec6a9, so the phone showed a
// conversation that had stopped the night before. Claude Code's own record for the process,
// sessions/22390.json, had f1bce986. Shapes and values copied from that evening.
const (
	staleSession   = "805ec6a9-40fc-4f9b-aee8-94905abb4e95"
	resumedSession = "f1bce986-719e-4c3e-bccb-fd5b8df927a7"
	claudePID      = 22390
)

var claudeStarted = time.Date(2026, 11, 5, 1, 13, 32, 512000, time.UTC)

type fakePaneProcesses struct {
	info  map[string]*herdr.PaneProcessInfo
	asked int
}

func (f *fakePaneProcesses) PaneProcessInfoFresh(_ context.Context, pane string) (*herdr.PaneProcessInfo, error) {
	f.asked++
	if info, ok := f.info[pane]; ok {
		return info, nil
	}
	return nil, errors.New("no such pane")
}

func midnightCityPane() *herdr.PaneProcessInfo {
	return &herdr.PaneProcessInfo{PaneID: "w1:p1F", ShellPID: 8100, ForegroundProcessGroupID: claudePID, ForegroundProcesses: []herdr.PaneProcess{
		{PID: 97054, Name: "caffeinate", Argv: []string{"caffeinate", "-i", "-t", "300"}},
		{PID: 89145, Name: "docker", Argv: []string{"docker", "exec", "-i", "midnight-city-agent", "bun", "packages/mcp-server/src/main.ts"}},
		{PID: claudePID, Name: "2.1.318", Argv: []string{"claude", "--resume", staleSession}, Cwd: "/Users/norman/Development/midnight-city"},
	}}
}

func writeClaudeRecord(t *testing.T, config string, pid int, body string) {
	t.Helper()
	dir := filepath.Join(config, "sessions")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, strconv.Itoa(pid)+".json"), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

const midnightCityRecord = `{"pid":22390,"sessionId":"` + resumedSession + `","cwd":"/Users/norman/Development/midnight-city","startedAt":1793841214939,"procStart":"Thu Nov  5 01:13:32 2026","version":"2.1.318","kind":"interactive","name":"midnight-city-2"}`

func claudeSessionsFor(t *testing.T, processes paneProcessReader, start func(int) (time.Time, error)) (*claudeSessions, string) {
	t.Helper()
	config := filepath.Join(t.TempDir(), ".claude")
	return newClaudeSessions(processes, func(_ context.Context, pid int) (time.Time, error) { return start(pid) }, []string{filepath.Join(config, "projects")}), config
}

func claudeAgent(session string) *coordinator.AgentState {
	return &coordinator.AgentState{Agent: "claude", PaneID: "w1:p1F", TerminalID: "term_1", Session: session, SessionKind: "id"}
}

func started(pid int) (time.Time, error) {
	if pid == claudePID {
		return claudeStarted, nil
	}
	return time.Time{}, errors.New("no such process")
}

func TestAConversationResumedInsideClaudeIsTheOneShown(t *testing.T) {
	processes := &fakePaneProcesses{info: map[string]*herdr.PaneProcessInfo{"w1:p1F": midnightCityPane()}}
	sessions, config := claudeSessionsFor(t, processes, started)
	writeClaudeRecord(t, config, claudePID, midnightCityRecord)
	agent := claudeAgent(staleSession)
	sessions.apply(context.Background(), []*coordinator.AgentState{agent})
	if agent.Session != resumedSession {
		t.Fatalf("session = %q, want the one Claude says it is on, %q", agent.Session, resumedSession)
	}
}

func TestHerdrAndClaudeAgreeingChangesNothing(t *testing.T) {
	processes := &fakePaneProcesses{info: map[string]*herdr.PaneProcessInfo{"w1:p1F": midnightCityPane()}}
	sessions, config := claudeSessionsFor(t, processes, started)
	writeClaudeRecord(t, config, claudePID, midnightCityRecord)
	agent := claudeAgent(resumedSession)
	sessions.apply(context.Background(), []*coordinator.AgentState{agent})
	if agent.Session != resumedSession {
		t.Fatalf("session = %q", agent.Session)
	}
}

// The process is looked up once; later polls only check it is still the same one.
func TestThePaneProcessIsAskedOnce(t *testing.T) {
	processes := &fakePaneProcesses{info: map[string]*herdr.PaneProcessInfo{"w1:p1F": midnightCityPane()}}
	sessions, config := claudeSessionsFor(t, processes, started)
	writeClaudeRecord(t, config, claudePID, midnightCityRecord)
	told := 0
	sessions.noticed = func(pane, herdrSaid, claudeSays string) {
		told++
		if pane != "w1:p1F" || herdrSaid != staleSession || claudeSays != resumedSession {
			t.Errorf("noticed %s %s %s", pane, herdrSaid, claudeSays)
		}
	}
	for range 5 {
		sessions.apply(context.Background(), []*coordinator.AgentState{claudeAgent(staleSession)})
	}
	if processes.asked != 1 {
		t.Fatalf("asked herdr %d times, want once", processes.asked)
	}
	if told != 1 {
		t.Fatalf("the correction was noted %d times, want once", told)
	}
}

// A record left by an earlier process that had the same pid is not this process's.
func TestARecordFromAnotherProcessWithTheSamePIDIsIgnored(t *testing.T) {
	processes := &fakePaneProcesses{info: map[string]*herdr.PaneProcessInfo{"w1:p1F": midnightCityPane()}}
	sessions, config := claudeSessionsFor(t, processes, started)
	writeClaudeRecord(t, config, claudePID, `{"pid":22390,"sessionId":"`+resumedSession+`","procStart":"Mon Nov  2 09:00:00 2026"}`)
	agent := claudeAgent(staleSession)
	sessions.apply(context.Background(), []*coordinator.AgentState{agent})
	if agent.Session != staleSession {
		t.Fatalf("session = %q, want herdr's kept", agent.Session)
	}
}

// What only herdr can say stands when Claude's side cannot be read.
func TestHerdrsWordStandsWhenClaudesCannotBeRead(t *testing.T) {
	for name, setup := range map[string]func(config string) (*herdr.PaneProcessInfo, string){
		"no record": func(string) (*herdr.PaneProcessInfo, string) { return midnightCityPane(), "" },
		"not an id": func(string) (*herdr.PaneProcessInfo, string) {
			return midnightCityPane(), `{"pid":22390,"sessionId":"../../etc/passwd","procStart":"Thu Nov  5 01:13:32 2026"}`
		},
		"another pid's record": func(string) (*herdr.PaneProcessInfo, string) {
			return midnightCityPane(), `{"pid":1,"sessionId":"` + resumedSession + `","procStart":"Thu Nov  5 01:13:32 2026"}`
		},
		"group leader not claude": func(string) (*herdr.PaneProcessInfo, string) {
			info := midnightCityPane()
			info.ForegroundProcessGroupID = 97054
			return info, midnightCityRecord
		},
		"leader not in the group": func(string) (*herdr.PaneProcessInfo, string) {
			info := midnightCityPane()
			info.ForegroundProcesses = info.ForegroundProcesses[:2]
			return info, midnightCityRecord
		},
	} {
		t.Run(name, func(t *testing.T) {
			processes := &fakePaneProcesses{info: map[string]*herdr.PaneProcessInfo{}}
			sessions, config := claudeSessionsFor(t, processes, started)
			info, record := setup(config)
			processes.info["w1:p1F"] = info
			if record != "" {
				writeClaudeRecord(t, config, claudePID, record)
			}
			agent := claudeAgent(staleSession)
			sessions.apply(context.Background(), []*coordinator.AgentState{agent})
			if agent.Session != staleSession {
				t.Fatalf("session = %q, want herdr's kept", agent.Session)
			}
		})
	}
}

// Claude exits and another program runs in the pane: the process is looked up again, and
// what herdr says is kept until a new Claude is found.
func TestAProcessThatEndedIsLookedUpAgain(t *testing.T) {
	processes := &fakePaneProcesses{info: map[string]*herdr.PaneProcessInfo{"w1:p1F": midnightCityPane()}}
	alive := true
	sessions, config := claudeSessionsFor(t, processes, func(pid int) (time.Time, error) {
		if !alive {
			return time.Time{}, errors.New("gone")
		}
		return started(pid)
	})
	writeClaudeRecord(t, config, claudePID, midnightCityRecord)
	sessions.apply(context.Background(), []*coordinator.AgentState{claudeAgent(staleSession)})
	alive = false
	agent := claudeAgent(staleSession)
	sessions.apply(context.Background(), []*coordinator.AgentState{agent})
	if agent.Session != staleSession || processes.asked != 2 {
		t.Fatalf("session = %q asked = %d, want herdr's and a fresh look", agent.Session, processes.asked)
	}
}

// Other agents and panes with no reported id are left to their own paths.
func TestOnlyClaudePanesWithAnIDAreRead(t *testing.T) {
	processes := &fakePaneProcesses{info: map[string]*herdr.PaneProcessInfo{"w1:p1F": midnightCityPane()}}
	sessions, config := claudeSessionsFor(t, processes, started)
	writeClaudeRecord(t, config, claudePID, midnightCityRecord)
	codex := &coordinator.AgentState{Agent: "codex", PaneID: "w1:p1F", TerminalID: "t", Session: staleSession, SessionKind: "id"}
	named := &coordinator.AgentState{Agent: "claude", PaneID: "w1:p1F", TerminalID: "t", Session: "midnight", SessionKind: "name"}
	sessions.apply(context.Background(), []*coordinator.AgentState{codex, named})
	if codex.Session != staleSession || named.Session != "midnight" || processes.asked != 0 {
		t.Fatalf("codex %q named %q asked %d", codex.Session, named.Session, processes.asked)
	}
}
