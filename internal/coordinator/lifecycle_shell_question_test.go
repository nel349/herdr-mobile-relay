package coordinator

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

	"github.com/0cv/herdr-mobile-relay/internal/herdr"
	"github.com/0cv/herdr-mobile-relay/internal/profiles"
)

// startWithScreen starts a claude session in a new workspace, or a new tab of
// an existing one, with a herdr whose new pane shows screen. It returns the
// start error and every herdr command line run.
func startWithScreen(t *testing.T, screen string, inWorkspace bool) (error, string) {
	t.Helper()
	dir := t.TempDir()
	writeScript(t, dir, "claude", "#!/bin/sh\nexit 0\n")
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	home := filepath.Join(dir, "home")
	cwd := filepath.Join(home, "explore")
	if err := os.MkdirAll(cwd, 0o755); err != nil {
		t.Fatal(err)
	}
	screenFile := filepath.Join(dir, "screen.txt")
	if err := os.WriteFile(screenFile, []byte(screen), 0o644); err != nil {
		t.Fatal(err)
	}
	record := filepath.Join(dir, "invocations.log")
	bin := writeScript(t, dir, "herdr", "#!/bin/sh\n"+
		"printf '%s\\n' \"$*\" >> \""+record+"\"\n"+
		"case \"$1 $2\" in\n"+
		"  'pane read') cat \""+screenFile+"\" ;;\n"+
		"  'workspace create') printf '%s\\n' '{\"result\":{\"type\":\"workspace_created\",\"workspace\":{\"workspace_id\":\"workspace-new\",\"label\":\"explore\"},\"tab\":{\"tab_id\":\"tab-new\",\"workspace_id\":\"workspace-new\",\"label\":\"explore\"},\"root_pane\":{\"pane_id\":\"pane-new\",\"tab_id\":\"tab-new\",\"workspace_id\":\"workspace-new\"}}}' ;;\n"+
		"  'tab create') printf '%s\\n' '{\"result\":{\"type\":\"tab_created\",\"tab\":{\"tab_id\":\"tab-new\",\"workspace_id\":\"workspace-existing\"},\"root_pane\":{\"pane_id\":\"pane-new\",\"tab_id\":\"tab-new\",\"workspace_id\":\"workspace-existing\"}}}' ;;\n"+
		"  'tab rename') printf '%s\\n' '{\"result\":{\"tab_id\":\"tab-new\"}}' ;;\n"+
		"  'agent start') printf '%s\\n' '{\"result\":{\"type\":\"agent_started\",\"agent\":{\"pane_id\":\"pane-new\",\"agent\":\"claude\",\"name\":\"explore\"}}}' ;;\n"+
		"  *) exit 2 ;;\n"+
		"esac\n")
	var workspaces []any
	request := StartRequest{ProfileID: "claude", Name: "explore", Cwd: cwd}
	if inWorkspace {
		workspaces = []any{map[string]any{"workspace_id": "workspace-existing", "label": "Existing"}}
		request.WorkspaceID = "workspace-existing"
	}
	socketPath := filepath.Join(testSocketDir(t), "herdr.sock")
	startInventorySocket(t, socketPath, workspaces, herdr.Pane{ID: "pane-new", TerminalID: "terminal-new", TabID: "tab-new", WorkspaceID: "workspace-new"})
	lifecycle := &Lifecycle{
		herdr:    herdr.NewClient(bin, socketPath),
		profiles: profiles.NewResolver(filepath.Join(dir, "config"), nil),
		home:     home,
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_, err := lifecycle.Start(ctx, profiles.Profile{ID: "claude", Kind: "claude"}, request)
	invocations, readErr := os.ReadFile(record)
	if readErr != nil {
		t.Fatal(readErr)
	}
	return err, string(invocations)
}

const ohMyZshAsks = "[oh-my-zsh] Would you like to update? [Y/n] "

// What the phone's own start met on the laptop: the new shell asked
// oh-my-zsh's update question, it took the "c" of claude, and the shell ran
// "laude".
func TestANewSessionIsNotTypedIntoAShellThatAsksSomething(t *testing.T) {
	err, invocations := startWithScreen(t, "\n"+ohMyZshAsks+"\n", false)
	var asking *ShellAskingError
	if !errors.As(err, &asking) {
		t.Fatalf("Start() error = %v, want the shell's question", err)
	}
	if asking.Question != strings.TrimSpace(ohMyZshAsks) {
		t.Fatalf("question = %q", asking.Question)
	}
	if strings.Contains(invocations, "agent start") {
		t.Fatalf("the agent's command was typed into the asking shell:\n%s", invocations)
	}
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	dispatcher := NewDispatcher(nil, NewState(logger), nil, logger)
	result := dispatcher.failErr("request", "agent_start", "pane-new", err)
	if result.Phase != "not_started" || !strings.Contains(result.Error, "Would you like to update? [Y/n]") {
		t.Fatalf("the phone is told %q (%s), want the shell's question", result.Error, result.Phase)
	}
}

func TestANewSessionStartsAtAPlainPrompt(t *testing.T) {
	for _, screen := range []string{"\n~/Development/ad-hoc/explore\n❯ \n", "user@mac explore % ", "$ "} {
		err, invocations := startWithScreen(t, screen, false)
		if err != nil {
			t.Fatalf("screen %q: Start() error = %v", screen, err)
		}
		if !strings.Contains(invocations, "agent start explore --kind claude --pane pane-new") {
			t.Fatalf("screen %q: agent was not started:\n%s", screen, invocations)
		}
	}
}

// The shells the relay opens for a session skip oh-my-zsh's update question,
// whether the session gets its own workspace or a tab in an existing one.
func TestANewSessionsShellSkipsTheUpdateQuestion(t *testing.T) {
	for _, inWorkspace := range []bool{false, true} {
		_, invocations := startWithScreen(t, "❯ ", inWorkspace)
		create := "workspace create"
		if inWorkspace {
			create = "tab create"
		}
		var line string
		for _, candidate := range strings.Split(invocations, "\n") {
			if strings.HasPrefix(candidate, create) {
				line = candidate
			}
		}
		if !strings.Contains(line, "--env DISABLE_AUTO_UPDATE=true") {
			t.Fatalf("%s did not turn off the update question: %q", create, line)
		}
	}
}
