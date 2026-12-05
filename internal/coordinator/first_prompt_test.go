package coordinator

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/0cv/herdr-mobile-relay/internal/herdr"
	"github.com/0cv/herdr-mobile-relay/internal/profiles"
)

// A new session's pane: its agent's trust question until the folder is trusted, then its prompt.
type trustLaunchBackend struct {
	*coreLaunchBackend
	mu       sync.Mutex
	trusting bool
	screen   []byte
	prompted []string
}

func (b *trustLaunchBackend) ReadPane(context.Context, string, int, string) (herdr.PaneRead, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.trusting {
		return herdr.PaneRead{Content: b.screen}, nil
	}
	return herdr.PaneRead{Content: []byte("❯ \n")}, nil
}

func (b *trustLaunchBackend) Prompt(_ context.Context, _ string, text string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.prompted = append(b.prompted, text)
	return nil
}

func (b *trustLaunchBackend) trust() {
	b.mu.Lock()
	b.trusting = false
	b.mu.Unlock()
}

func (b *trustLaunchBackend) sent() []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([]string(nil), b.prompted...)
}

func newTrustLaunch(t *testing.T) (*launchFixture, *trustLaunchBackend) {
	t.Helper()
	screen, err := os.ReadFile("../question/testdata/claude-trust/trust.ansi")
	if err != nil {
		t.Fatal(err)
	}
	f := newLaunchFixtureWithOptions(t, launchFixtureOptions{})
	core := &coreLaunchBackend{Backend: f.dispatcher.herdr, ready: true, pane: herdr.Pane{ID: f.target.PaneID, TerminalID: f.target.TerminalID, TabID: f.target.TabID, WorkspaceID: f.target.WorkspaceID}}
	b := &trustLaunchBackend{coreLaunchBackend: core, trusting: true, screen: screen}
	f.dispatcher.herdr, f.dispatcher.lifecycle.herdr = b, b
	return f, b
}

func startWithFirstMessage(t *testing.T, f *launchFixture) *CommandResult {
	t.Helper()
	result := f.dispatcher.Handle(f.ctx, map[string]any{"action": "agent_start", "request_id": "trust-launch", "profile_id": "claude", "name": "fixture", "cwd": f.cwd, "prompt": "hello"})
	if !result.OK || result.Phase != "completed" {
		t.Fatalf("start = %+v", result)
	}
	return result
}

func waitForSent(b *trustLaunchBackend, want int) []string {
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		if sent := b.sent(); len(sent) >= want {
			return sent
		}
	}
	return b.sent()
}

// Started in a folder the agent asks to trust, the first message is not typed into the question;
// trusted from the phone, it is sent once, after the question has left the screen.
func TestFirstMessageWaitsForTheFolderToBeTrusted(t *testing.T) {
	f, b := newTrustLaunch(t)
	startWithFirstMessage(t, f)
	if sent := b.sent(); len(sent) != 0 {
		t.Fatalf("the first message was typed into the trust question: %q", sent)
	}
	// The person answers the card; the agent leaves the question shortly after.
	// The relay's poller found the session meanwhile: that is how the phone got the card.
	f.dispatcher.state.CommitInventory([]*AgentState{{PaneID: f.target.PaneID, RawPaneID: f.target.PaneID, TerminalID: f.target.TerminalID, TabID: f.target.TabID, WorkspaceID: f.target.WorkspaceID, Agent: "claude", Status: "blocked", Cwd: f.cwd}}, f.dispatcher.state.RevisionCounter())
	go func() { time.Sleep(300 * time.Millisecond); b.trust() }()
	f.dispatcher.afterTrustAnswered(f.target.PaneID, "claude", "Yes, I trust this folder")
	if sent := waitForSent(b, 1); !reflect.DeepEqual(sent, []string{"hello"}) {
		t.Fatalf("sent after trusting = %q, want the first message once", sent)
	}
	// It is not kept twice: a second answer sends nothing more.
	f.dispatcher.afterTrustAnswered(f.target.PaneID, "claude", "Yes, I trust this folder")
	time.Sleep(300 * time.Millisecond)
	if sent := b.sent(); len(sent) != 1 {
		t.Fatalf("the first message was sent again: %q", sent)
	}
}

// Refusing the folder ends the session's start: the kept message is dropped, never typed.
func TestFirstMessageIsDroppedWhenTheFolderIsRefused(t *testing.T) {
	f, b := newTrustLaunch(t)
	startWithFirstMessage(t, f)
	b.trust()
	f.dispatcher.afterTrustAnswered(f.target.PaneID, "claude", "No, exit")
	time.Sleep(500 * time.Millisecond)
	if sent := b.sent(); len(sent) != 0 {
		t.Fatalf("a refused folder still got the message: %q", sent)
	}
	if _, kept := f.dispatcher.firstPrompts.take(f.target.PaneID, time.Now()); kept {
		t.Fatal("the message is still kept after the refusal")
	}
}

// A folder already trusted: the message is sent at once, as before.
func TestFirstMessageGoesStraightInWithoutATrustQuestion(t *testing.T) {
	f, b := newTrustLaunch(t)
	b.trust()
	startWithFirstMessage(t, f)
	if sent := b.sent(); !reflect.DeepEqual(sent, []string{"hello"}) {
		t.Fatalf("sent = %q, want the first message at once", sent)
	}
}

// A kept message expires: answered long after, nothing is sent.
func TestKeptFirstMessageExpires(t *testing.T) {
	var kept firstPrompts
	now := time.Now()
	kept.keep("p1", "r1", "hello", now)
	if _, ok := kept.take("p1", now.Add(firstPromptKeptFor+time.Second)); ok {
		t.Fatal("a message kept past its time was handed back")
	}
	kept.keep("p1", "r1", "hello", now)
	if got, ok := kept.take("p1", now.Add(time.Minute)); !ok || got.text != "hello" {
		t.Fatalf("take = %+v, %v", got, ok)
	}
}

// Herdr's older start path waits for the agent and answers "agent_not_ready" when it stops on a
// question during startup.
type notReadyBackend struct {
	recordingBackend
	screen []byte
}

func (b *notReadyBackend) ReadPaneVisible(context.Context, string, int, string) (herdr.PaneRead, error) {
	return herdr.PaneRead{Content: []byte("person@laptop project % ")}, nil
}

func (b *notReadyBackend) ReadPane(context.Context, string, int, string) (herdr.PaneRead, error) {
	return herdr.PaneRead{Content: b.screen}, nil
}

func (b *notReadyBackend) StartAgent(context.Context, string, string, string, int, ...string) (string, error) {
	return "", &herdr.CLIError{Code: "agent_not_ready", Message: "agent is blocked during startup and is not ready for prompts"}
}

// Stopped on the trust question, the agent did start: it waits for the folder to be trusted.
// Stopped on anything else, the start is still reported as not ready.
func TestStartStoppedOnTheTrustQuestionIsStarted(t *testing.T) {
	trust, err := os.ReadFile("../question/testdata/agy-trust/trust.ansi")
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		name    string
		screen  []byte
		started bool
	}{
		{"trust question", trust, true},
		{"another question", []byte("Something else went wrong\n> 1. Retry\n  2. Quit\n"), false},
	} {
		backend := &notReadyBackend{screen: c.screen}
		lifecycle := &Lifecycle{herdr: backend, waitForRetry: func(context.Context, time.Duration) bool { return false }}
		err := lifecycle.startInTarget(context.Background(), profiles.Profile{ID: "antigravity-cli", Kind: "agy"}, StartRequest{Name: "probe"}, "w1:p1")
		if (err == nil) != c.started {
			t.Fatalf("%s: startInTarget error = %v, want started %v", c.name, err, c.started)
		}
	}
}

// A name already in use, by a session in another folder, is refused before anything is opened:
// Herdr would run the second agent without registering it, and the phone would never see it.
func TestStartRefusesANameAlreadyInUse(t *testing.T) {
	backend := &recordingBackend{pane: herdr.Pane{ID: "w12:p1", Name: "typed-probe", Agent: "claude", Cwd: filepath.Join(t.TempDir(), "elsewhere")}}
	lifecycle := &Lifecycle{herdr: backend, waitForRetry: func(context.Context, time.Duration) bool { return false }}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_, err := lifecycle.Start(ctx, profiles.Profile{ID: "claude", Kind: "claude"}, StartRequest{Name: "typed-probe", Cwd: t.TempDir()})
	if err == nil || !strings.Contains(err.Error(), `a session named "typed-probe" is already running`) {
		t.Fatalf("Start error = %v, want the name refused", err)
	}
	if backend.launchEffects.Load() != 0 {
		t.Fatal("a session was opened for a name in use")
	}
	// The phone is told why, in its own words, and that nothing was started.
	result := (&Dispatcher{logger: testLogger()}).failErr("request-1", "agent_start", "", err)
	data, _ := result.Data.(map[string]any)
	if result.Phase != "not_started" || result.Error != "A session named \u201ctyped-probe\u201d is already running. Pick another name" || data["code"] != "name_in_use" {
		t.Fatalf("result = %+v, want the refusal explained to the phone", result)
	}
	if !lifecycle.nameInUse(ctx, "typed-probe") || lifecycle.nameInUse(ctx, "other") {
		t.Fatal("nameInUse answered wrong")
	}
}
