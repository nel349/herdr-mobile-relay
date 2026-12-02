package app

import (
	"context"
	"io"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/0cv/herdr-mobile-relay/internal/herdrstart"
	"github.com/0cv/herdr-mobile-relay/internal/protocol"
)

// The phone's Start button (W92): with Herdr down and the laptop out of reach, the phone asks
// the relay to start it.
func TestThePhoneCanStartHerdr(t *testing.T) {
	if _, ok := protocol.ClassifyAction("start_herdr"); !ok {
		t.Fatal("start_herdr is not an action the phone may send")
	}
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	configHome, err := os.MkdirTemp("/tmp", "sh")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(configHome) })
	socket := filepath.Join(configHome, "herdr", "herdr.sock")
	if err := os.MkdirAll(filepath.Dir(socket), 0o700); err != nil {
		t.Fatal(err)
	}

	server := testServer()
	server.herdrStarter = nil
	if result := server.startHerdrForPhone(context.Background(), "r1"); result.OK || !strings.Contains(result.Error, "does not start Herdr") {
		t.Fatalf("a relay that does not start Herdr answered %+v", result)
	}

	broken := filepath.Join(configHome, "broken-herdr")
	if err := os.WriteFile(broken, []byte("#!/bin/sh\nexit 3\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	server.herdrStarter = herdrstart.New(broken, socket, configHome, logger)
	result := server.startHerdrForPhone(context.Background(), "r2")
	if result.OK || result.Phase != "failed" || !strings.Contains(result.Error, "could not be started") || !strings.Contains(result.Error, "exit status 3") {
		t.Fatalf("a Herdr that cannot start answered %+v", result)
	}

	listener, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	result = server.startHerdrForPhone(context.Background(), "r3")
	if !result.OK || result.Phase != "completed" {
		t.Fatalf("a running Herdr answered %+v", result)
	}
	if data, _ := result.Data.(map[string]any); data["started"] != false {
		t.Fatalf("a running Herdr was reported started: %+v", result.Data)
	}
}
