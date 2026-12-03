//go:build linux

package herdrstart

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// A relay run by systemd does not start Herdr: systemd would stop it with the relay.
func TestASystemdServiceDoesNotStartHerdr(t *testing.T) {
	t.Setenv("INVOCATION_ID", "0123456789abcdef")
	configHome := shortDir(t)
	socket := filepath.Join(configHome, "herdr", socketName)
	bin := filepath.Join(configHome, "herdr-that-must-not-run")
	if err := os.WriteFile(bin, []byte("#!/bin/sh\ntouch \"$0.ran\"\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	starter := New(bin, socket, configHome, quietLogger())
	if starter.CanStart() {
		t.Fatal("a relay under systemd says it can start Herdr")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	started, err := starter.EnsureRunning(ctx)
	if started || !errors.Is(err, ErrCouldNotStart) || !errors.Is(err, errStoppedWithService) {
		t.Fatalf("EnsureRunning = %v, %v; want ErrCouldNotStart for the systemd service", started, err)
	}
	if _, err := os.Stat(bin + ".ran"); err == nil {
		t.Fatal("Herdr was run under systemd")
	}
}
