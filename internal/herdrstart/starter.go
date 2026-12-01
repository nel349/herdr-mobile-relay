// Package herdrstart starts the Herdr server a relay reads when nothing
// answers on its socket, so no one has to open Herdr before using the phone.
//
// The server is started the way Herdr's own window starts it: `herdr server`
// (or `herdr --session <name> server` for a named session), detached from the
// relay. Stopping Herdr closes every terminal in it, so the server must never
// share the relay's lifetime: restarting or updating the relay leaves it
// running.
package herdrstart

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
)

const (
	socketName  = "herdr.sock"
	sessionsDir = "sessions"
	// answerInterval is how often a starting server's socket is tried.
	answerInterval = 50 * time.Millisecond
	// dialTimeout bounds one try of the socket.
	dialTimeout = 500 * time.Millisecond
)

var (
	// ErrCouldNotStart is wrapped by every failure to bring Herdr up.
	ErrCouldNotStart = errors.New("herdr could not be started")
	// ErrUnknownSocket means the relay's socket is not where Herdr keeps
	// a session's socket, so the relay cannot tell which session to start.
	ErrUnknownSocket = errors.New("the relay's Herdr socket is not one Herdr makes for a session")
	// ErrNoHerdr means no Herdr program was found on this computer.
	ErrNoHerdr = errors.New("no herdr program was found on this computer")
)

// serverEnvNames are the only variables a started server gets from the
// relay. Every terminal and agent in Herdr inherits the server's environment,
// and the relay's holds its own settings and secrets (its service loads
// relay.env into it), so nothing else passes. Login shells load the rest of
// the user's setup themselves. The variables Herdr sets inside its own
// terminals (HERDR_SOCKET_PATH, HERDR_PANE_ID and the like) are not here
// either: a server started with them would take them for its own.
var serverEnvNames = []string{
	"HOME",
	"USER",
	"LOGNAME",
	"SHELL",
	"PATH",
	"TMPDIR",
	"LANG",
	"SSH_AUTH_SOCK",
	"__CF_USER_TEXT_ENCODING",
	"XDG_CONFIG_HOME",
	"XDG_DATA_HOME",
	"XDG_CACHE_HOME",
	"XDG_STATE_HOME",
	"XDG_RUNTIME_DIR",
	"HERDR_CONFIG_PATH",
	"HERDR_BIN_PATH",
}

// serverEnvPrefixes pass every variable that starts with them: the locale.
var serverEnvPrefixes = []string{"LC_"}

// Starter starts one relay's Herdr server.
type Starter struct {
	bin        string
	args       []string
	argsErr    error
	socketPath string
	logger     *slog.Logger
	onStarted  func()
	mu         sync.Mutex
}

// New returns the starter for the Herdr server that listens on socketPath.
// configHome is the folder Herdr keeps its own folder in (~/.config).
func New(bin, socketPath, configHome string, logger *slog.Logger) *Starter {
	args, err := ServerArgs(socketPath, configHome)
	return &Starter{bin: bin, args: args, argsErr: err, socketPath: socketPath, logger: logger}
}

// OnStarted sets what runs once a server this starter started answers.
func (s *Starter) OnStarted(fn func()) {
	s.onStarted = fn
}

// CanStart reports whether this starter knows how to start its server.
func (s *Starter) CanStart() bool {
	return s.argsErr == nil && s.bin != "" && serviceStopsDetached() == nil
}

// ServerArgs are the herdr arguments that start the server listening on
// socketPath: `server` for the default session's socket, and
// `--session <name> server` for a named session's.
func ServerArgs(socketPath, configHome string) ([]string, error) {
	root := filepath.Join(filepath.Clean(configHome), "herdr")
	socket := filepath.Clean(socketPath)
	if socket == filepath.Join(root, socketName) {
		return []string{"server"}, nil
	}
	sessionDir := filepath.Dir(socket)
	if filepath.Base(socket) == socketName && filepath.Dir(sessionDir) == filepath.Join(root, sessionsDir) {
		return []string{"--session", filepath.Base(sessionDir), "server"}, nil
	}
	return nil, fmt.Errorf("%w: %s", ErrUnknownSocket, socketPath)
}

// Answers reports whether a server is listening on socketPath.
func Answers(socketPath string) bool {
	conn, err := net.DialTimeout("unix", socketPath, dialTimeout)
	if err != nil {
		return false
	}
	_ = conn.Close()
	return true
}

// EnsureRunning starts the server when nothing answers on its socket and
// waits until it does. It reports whether it started one. A server that
// answers already is left alone, and two callers at once start one server.
func (s *Starter) EnsureRunning(ctx context.Context) (bool, error) {
	if Answers(s.socketPath) {
		return false, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if Answers(s.socketPath) {
		return false, nil
	}
	if s.argsErr != nil {
		return false, fmt.Errorf("%w: %w", ErrCouldNotStart, s.argsErr)
	}
	if s.bin == "" {
		return false, fmt.Errorf("%w: %w", ErrCouldNotStart, ErrNoHerdr)
	}
	if err := serviceStopsDetached(); err != nil {
		return false, fmt.Errorf("%w: %w", ErrCouldNotStart, err)
	}

	cmd := exec.Command(s.bin, s.args...)
	cmd.Env = serverEnv(os.Environ())
	if home, err := os.UserHomeDir(); err == nil {
		cmd.Dir = home
	}
	detach(cmd)
	if err := cmd.Start(); err != nil {
		return false, fmt.Errorf("%w: %w", ErrCouldNotStart, err)
	}
	s.logger.Info("starting herdr", "bin", s.bin, "args", strings.Join(s.args, " "), "pid", cmd.Process.Pid)
	exited := make(chan error, 1)
	go func() { exited <- cmd.Wait() }()

	for {
		if Answers(s.socketPath) {
			s.logger.Info("herdr started", "socket", s.socketPath, "pid", cmd.Process.Pid)
			if s.onStarted != nil {
				s.onStarted()
			}
			return true, nil
		}
		select {
		case err := <-exited:
			if err == nil {
				err = errors.New("it exited")
			}
			return false, fmt.Errorf("%w: herdr %s ended before it answered: %w", ErrCouldNotStart, strings.Join(s.args, " "), err)
		case <-ctx.Done():
			return false, fmt.Errorf("%w: herdr did not answer in time: %w", ErrCouldNotStart, ctx.Err())
		case <-time.After(answerInterval):
		}
	}
}

// serverEnv is the part of environ a started server may have.
func serverEnv(environ []string) []string {
	env := make([]string, 0, len(serverEnvNames))
	for _, entry := range environ {
		name, _, _ := strings.Cut(entry, "=")
		if slices.Contains(serverEnvNames, name) || slices.ContainsFunc(serverEnvPrefixes, func(prefix string) bool { return strings.HasPrefix(name, prefix) }) {
			env = append(env, entry)
		}
	}
	return env
}
