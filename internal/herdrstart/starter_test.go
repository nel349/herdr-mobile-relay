package herdrstart

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

// The test binary also plays the two programs these tests need: a relay
// that starts a server, and the server, which it plays when run with
// Herdr's server arguments. Like Herdr, the server finds its socket from
// XDG_CONFIG_HOME and the session name, the only things a started server
// is given.
const (
	roleEnv       = "HERDRSTART_TEST_ROLE"
	socketEnv     = "HERDRSTART_TEST_SOCKET"
	configHomeEnv = "HERDRSTART_TEST_CONFIG_HOME"
	// binEnv names the program the relay role starts; the test binary
	// itself when unset.
	binEnv      = "HERDRSTART_TEST_BIN"
	startedLine = "started"
	// recordName is the file under XDG_CONFIG_HOME each server records
	// itself in.
	recordName = "record"
)

func TestMain(m *testing.M) {
	// systemd sets INVOCATION_ID for every process it runs, a CI runner's included; these tests
	// start Herdr as a relay outside a service would. TestASystemdServiceDoesNotStartHerdr covers
	// the service.
	_ = os.Unsetenv("INVOCATION_ID")
	if args := os.Args[1:]; len(args) > 0 && args[len(args)-1] == "server" {
		os.Exit(runServer(args))
	}
	if os.Getenv(roleEnv) == "relay" {
		os.Exit(runRelay())
	}
	os.Exit(m.Run())
}

// runServer records its pid, process group and arguments, then listens on
// its session's socket until it is killed.
func runServer(args []string) int {
	configHome := os.Getenv("XDG_CONFIG_HOME")
	socket := filepath.Join(configHome, "herdr", socketName)
	if len(args) == 3 && args[0] == "--session" {
		socket = filepath.Join(configHome, "herdr", sessionsDir, args[1], socketName)
	}
	listener, err := net.Listen("unix", socket)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	defer listener.Close()
	line := fmt.Sprintf("%d %d %s\n", os.Getpid(), syscall.Getpgrp(), strings.Join(os.Args[1:], " "))
	record, err := os.OpenFile(filepath.Join(configHome, recordName), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return 1
	}
	_, _ = record.WriteString(line)
	_ = record.Close()
	for {
		conn, err := listener.Accept()
		if err != nil {
			return 0
		}
		_ = conn.Close()
	}
}

// runRelay starts the server as the relay does, says so, and waits to be
// stopped.
func runRelay() int {
	exe, _ := os.Executable()
	if bin := os.Getenv(binEnv); bin != "" {
		exe = bin
	}
	starter := New(exe, os.Getenv(socketEnv), os.Getenv(configHomeEnv), slog.New(slog.NewTextHandler(io.Discard, nil)))
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	started, err := starter.EnsureRunning(ctx)
	if err != nil || !started {
		fmt.Fprintln(os.Stderr, started, err)
		return 1
	}
	fmt.Println(startedLine)
	select {}
}

type serverRecord struct {
	pid, pgid int
	args      string
}

func readRecords(t *testing.T, path string) []serverRecord {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("no server recorded itself: %v", err)
	}
	var records []serverRecord
	for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		fields := strings.SplitN(line, " ", 3)
		if len(fields) != 3 {
			t.Fatalf("bad record %q", line)
		}
		pid, _ := strconv.Atoi(fields[0])
		pgid, _ := strconv.Atoi(fields[1])
		records = append(records, serverRecord{pid: pid, pgid: pgid, args: fields[2]})
	}
	return records
}

// shortDir is a folder whose socket paths fit the 104 bytes macOS allows;
// a test's own temporary folder is too long for one.
func shortDir(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("/tmp", "hs")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	return dir
}

// sessionSocket is the socket Herdr makes for a named session under
// configHome, with its folder made.
func sessionSocket(t *testing.T, configHome, name string) string {
	t.Helper()
	dir := filepath.Join(configHome, "herdr", sessionsDir, name)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	return filepath.Join(dir, socketName)
}

func killOnCleanup(t *testing.T, pid int) {
	t.Cleanup(func() { _ = syscall.Kill(pid, syscall.SIGKILL) })
}

func quietLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

func TestTheServerArgumentsFollowTheSocket(t *testing.T) {
	home := "/Users/someone/.config"
	cases := []struct {
		socket string
		want   string
	}{
		{home + "/herdr/herdr.sock", "server"},
		{home + "/herdr/sessions/midnightDev/herdr.sock", "--session midnightDev server"},
		{home + "/herdr/sessions/midnightDev/../work/herdr.sock", "--session work server"},
	}
	for _, c := range cases {
		args, err := ServerArgs(c.socket, home)
		if err != nil || strings.Join(args, " ") != c.want {
			t.Errorf("ServerArgs(%q) = %q, %v; want %q", c.socket, args, err, c.want)
		}
	}
	for _, socket := range []string{
		"/tmp/herdr.sock",
		home + "/herdr/other.sock",
		home + "/herdr/sessions/midnightDev/other.sock",
		home + "/herdr/sessions/a/b/herdr.sock",
		"/Users/other/.config/herdr/herdr.sock",
	} {
		if args, err := ServerArgs(socket, home); !errors.Is(err, ErrUnknownSocket) {
			t.Errorf("ServerArgs(%q) = %q, %v; want ErrUnknownSocket", socket, args, err)
		}
	}
}

func TestARunningServerIsLeftAlone(t *testing.T) {
	configHome := shortDir(t)
	socket := filepath.Join(configHome, "herdr", socketName)
	if err := os.MkdirAll(filepath.Dir(socket), 0o700); err != nil {
		t.Fatal(err)
	}
	listener, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	// A program that cannot run proves nothing was started.
	starter := New(filepath.Join(configHome, "no-such-herdr"), socket, configHome, quietLogger())
	started, err := starter.EnsureRunning(context.Background())
	if started || err != nil {
		t.Fatalf("EnsureRunning = %v, %v; want false, nil", started, err)
	}
}

func TestAServerStartedForTheRelayOutlivesIt(t *testing.T) {
	configHome := shortDir(t)
	socket := sessionSocket(t, configHome, "dev")
	record := filepath.Join(configHome, recordName)
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	relay := exec.Command(exe)
	relay.Env = append(os.Environ(), roleEnv+"=relay", socketEnv+"="+socket, configHomeEnv+"="+configHome, "XDG_CONFIG_HOME="+configHome)
	// The relay leads its own process group, as under launchd, so stopping
	// it the way launchd does is a signal to that whole group.
	relay.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	stdout, err := relay.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	relay.Stderr = os.Stderr
	if err := relay.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = relay.Process.Kill(); _ = relay.Wait() })
	lines := make(chan string, 1)
	go func() {
		scanner := bufio.NewScanner(stdout)
		for scanner.Scan() {
			lines <- scanner.Text()
		}
		close(lines)
	}()
	select {
	case line := <-lines:
		if line != startedLine {
			t.Fatalf("relay said %q", line)
		}
	case <-time.After(15 * time.Second):
		t.Fatal("the relay never said it started the server")
	}

	records := readRecords(t, record)
	if len(records) != 1 {
		t.Fatalf("%d servers started, want 1", len(records))
	}
	server := records[0]
	killOnCleanup(t, server.pid)
	if server.args != "--session dev server" {
		t.Errorf("server ran with %q, want --session dev server", server.args)
	}
	if server.pgid != server.pid {
		t.Errorf("server is in process group %d, want its own (%d)", server.pgid, server.pid)
	}

	if err := syscall.Kill(-relay.Process.Pid, syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	_ = relay.Wait()
	if !Answers(socket) {
		t.Fatal("the server stopped with the relay's process group")
	}
}

func TestTwoCallersAtOnceStartOneServer(t *testing.T) {
	configHome := shortDir(t)
	socket := filepath.Join(configHome, "herdr", socketName)
	if err := os.MkdirAll(filepath.Dir(socket), 0o700); err != nil {
		t.Fatal(err)
	}
	record := filepath.Join(configHome, recordName)
	t.Setenv("XDG_CONFIG_HOME", configHome)
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	starter := New(exe, socket, configHome, quietLogger())
	woken := 0
	starter.OnStarted(func() { woken++ })
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	var wg sync.WaitGroup
	results := make([]bool, 2)
	errs := make([]error, 2)
	for i := range results {
		wg.Add(1)
		go func() {
			defer wg.Done()
			results[i], errs[i] = starter.EnsureRunning(ctx)
		}()
	}
	wg.Wait()
	records := readRecords(t, record)
	for _, r := range records {
		killOnCleanup(t, r.pid)
	}
	for _, err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	if len(records) != 1 {
		t.Fatalf("%d servers started, want 1", len(records))
	}
	if records[0].args != "server" {
		t.Errorf("server ran with %q, want server", records[0].args)
	}
	if results[0] == results[1] {
		t.Errorf("started = %v; want exactly one caller to have started it", results)
	}
	if woken != 1 {
		t.Errorf("OnStarted ran %d times, want 1", woken)
	}
}

func TestAServerThatEndsAtOnceIsReported(t *testing.T) {
	configHome := shortDir(t)
	socket := filepath.Join(configHome, "herdr", socketName)
	bin := filepath.Join(configHome, "herdr-that-fails")
	if err := os.WriteFile(bin, []byte("#!/bin/sh\nexit 3\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	starter := New(bin, socket, configHome, quietLogger())
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	started, err := starter.EnsureRunning(ctx)
	if started || !errors.Is(err, ErrCouldNotStart) || !strings.Contains(err.Error(), "exit status 3") {
		t.Fatalf("EnsureRunning = %v, %v; want ErrCouldNotStart naming exit status 3", started, err)
	}
	if ctx.Err() != nil {
		t.Fatal("the failure was only seen when the wait ran out")
	}
}

func TestASocketHerdrDoesNotMakeIsNotGuessed(t *testing.T) {
	configHome := shortDir(t)
	starter := New("/bin/sh", filepath.Join(configHome, "elsewhere.sock"), configHome, quietLogger())
	if starter.CanStart() {
		t.Error("CanStart for a socket Herdr does not make")
	}
	started, err := starter.EnsureRunning(context.Background())
	if started || !errors.Is(err, ErrCouldNotStart) || !errors.Is(err, ErrUnknownSocket) {
		t.Fatalf("EnsureRunning = %v, %v; want ErrUnknownSocket", started, err)
	}
}

func TestNoHerdrProgramIsSaid(t *testing.T) {
	configHome := shortDir(t)
	starter := New("", filepath.Join(configHome, "herdr", socketName), configHome, quietLogger())
	if starter.CanStart() {
		t.Error("CanStart without a herdr program")
	}
	started, err := starter.EnsureRunning(context.Background())
	if started || !errors.Is(err, ErrNoHerdr) {
		t.Fatalf("EnsureRunning = %v, %v; want ErrNoHerdr", started, err)
	}
}

// Every terminal and agent in Herdr inherits the server's environment, so
// the relay's own settings and secrets must not reach it.
func TestTheServerGetsOnlyWhatATerminalNeeds(t *testing.T) {
	env := serverEnv([]string{
		"HOME=/Users/someone",
		"PATH=/usr/bin",
		"SHELL=/bin/zsh",
		"LC_ALL=en_US.UTF-8",
		"XDG_CONFIG_HOME=/Users/someone/.config",
		"HERDR_BIN_PATH=/usr/local/bin/herdr",
		"HERDR_RELAY_TOKEN=secret-token",
		"HERDR_GATEWAY_REGISTRATION_TOKEN=secret-registration",
		"HERDR_RELAY_ENV=/Users/someone/.config/herdr-mobile-relay/relay.env",
		"HERDR_SOCKET_PATH=/elsewhere.sock",
		"HERDR_PANE_ID=p1",
		"HERDR_SESSION=other",
	})
	got := strings.Join(env, " ")
	want := "HOME=/Users/someone PATH=/usr/bin SHELL=/bin/zsh LC_ALL=en_US.UTF-8 XDG_CONFIG_HOME=/Users/someone/.config HERDR_BIN_PATH=/usr/local/bin/herdr"
	if got != want {
		t.Errorf("serverEnv = %q\nwant      %q", got, want)
	}
}
