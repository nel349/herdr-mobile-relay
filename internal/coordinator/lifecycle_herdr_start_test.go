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
	"github.com/0cv/herdr-mobile-relay/internal/herdrstart"
	"github.com/0cv/herdr-mobile-relay/internal/profiles"
)

// A session started from the phone while Herdr is down, on a laptop where
// Herdr cannot be started, is not started, and the phone is told why.
func TestAStartWhileHerdrCannotBeStartedSaysSo(t *testing.T) {
	dir := t.TempDir()
	home := filepath.Join(dir, "home")
	cwd := filepath.Join(home, "explore")
	if err := os.MkdirAll(cwd, 0o755); err != nil {
		t.Fatal(err)
	}
	record := filepath.Join(dir, "invocations.log")
	// The herdr the relay drives records any command; none may run.
	client := writeScript(t, dir, "herdr", "#!/bin/sh\nprintf '%s\\n' \"$*\" >> \""+record+"\"\nexit 2\n")
	// The herdr the starter runs ends at once, as a broken install would.
	broken := writeScript(t, dir, "broken-herdr", "#!/bin/sh\nexit 3\n")
	configHome := testSocketDir(t)
	socketPath := filepath.Join(configHome, "herdr", "herdr.sock")
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	lifecycle := &Lifecycle{
		herdr:    herdr.NewClient(client, socketPath),
		profiles: profiles.NewResolver(filepath.Join(dir, "config"), nil),
		home:     home,
		starter:  herdrstart.New(broken, socketPath, configHome, logger),
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_, err := lifecycle.Start(ctx, profiles.Profile{ID: "claude", Kind: "claude"}, StartRequest{ProfileID: "claude", Name: "explore", Cwd: cwd})
	if !errors.Is(err, herdrstart.ErrCouldNotStart) || !errors.Is(err, herdr.ErrNotStarted) {
		t.Fatalf("Start() error = %v, want Herdr not started", err)
	}
	if invocations, _ := os.ReadFile(record); len(invocations) != 0 {
		t.Fatalf("herdr commands ran without a Herdr:\n%s", invocations)
	}
	dispatcher := NewDispatcher(nil, NewState(logger), nil, logger)
	result := dispatcher.failErr("request", "agent_start", "", err)
	if result.Phase != "not_started" || !strings.Contains(result.Error, "could not be started") {
		t.Fatalf("the phone is told %q (%s)", result.Error, result.Phase)
	}
	if data, _ := result.Data.(map[string]any); data["code"] != "herdr_not_started" {
		t.Fatalf("data = %v", result.Data)
	}
}

// "Not running" tells the user what they can do on this relay.
func TestNotRunningSaysWhatStartsHerdr(t *testing.T) {
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	notRunning := &herdr.CLIError{Code: "server_not_running"}
	for _, c := range []struct {
		startable bool
		want      string
	}{
		{false, "Start it with `herdr`."},
		{true, "Starting a session from the phone starts it."},
	} {
		state := NewState(logger)
		state.SetHerdrStartable(c.startable)
		state.MarkInventoryFailure(notRunning)
		if message, _ := state.InventoryStatus()["message"].(string); !strings.Contains(message, c.want) {
			t.Errorf("startable=%v: message %q, want %q", c.startable, message, c.want)
		}
	}
}
