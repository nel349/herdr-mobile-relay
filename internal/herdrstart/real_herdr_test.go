//go:build realherdr

// The same promises, kept by the real Herdr: `go test -tags realherdr
// ./internal/herdrstart`. It needs herdr on PATH (or HERDR_BIN) and runs
// every server under a throwaway config folder, so a Herdr in use is never
// touched.
package herdrstart

import (
	"bufio"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

func realHerdr(t *testing.T) string {
	t.Helper()
	if bin := os.Getenv("HERDR_BIN"); bin != "" {
		return bin
	}
	bin, err := exec.LookPath("herdr")
	if err != nil {
		t.Fatal("the realherdr suite needs herdr on PATH or HERDR_BIN")
	}
	return bin
}

// herdrEnv points herdr at configHome and away from any Herdr terminal the
// test runs in.
func herdrEnv(t *testing.T, configHome string) {
	t.Helper()
	t.Setenv("XDG_CONFIG_HOME", configHome)
	for _, name := range []string{"HERDR_SOCKET_PATH", "HERDR_CLIENT_SOCKET_PATH", "HERDR_SESSION", "HERDR_ENV", "HERDR_WORKSPACE_ID", "HERDR_TAB_ID", "HERDR_PANE_ID"} {
		t.Setenv(name, "")
		_ = os.Unsetenv(name)
	}
}

func herdrRun(t *testing.T, bin string, session []string, args ...string) string {
	t.Helper()
	out, err := exec.Command(bin, append(append([]string{}, session...), args...)...).CombinedOutput()
	if err != nil {
		t.Fatalf("herdr %s: %v\n%s", strings.Join(args, " "), err, out)
	}
	return string(out)
}

// listener is the pid listening on socket.
func listener(t *testing.T, socket string) int {
	t.Helper()
	out, err := exec.Command("lsof", "-t", socket).Output()
	if err != nil {
		t.Fatalf("nothing holds %s: %v", socket, err)
	}
	pid, err := strconv.Atoi(strings.Fields(string(out))[0])
	if err != nil {
		t.Fatal(err)
	}
	return pid
}

func TestTheRealHerdrStartsOutlivesTheRelayAndComesBackOverAStaleSocket(t *testing.T) {
	bin := realHerdr(t)
	for _, c := range []struct {
		name    string
		session []string
	}{
		{"default", nil},
		{"named", []string{"--session", "whistle-e2e"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			configHome := shortDir(t)
			herdrEnv(t, configHome)
			socket := filepath.Join(configHome, "herdr", socketName)
			if c.session != nil {
				socket = sessionSocket(t, configHome, c.session[1])
			}
			t.Cleanup(func() { _ = exec.Command(bin, append(append([]string{}, c.session...), "server", "stop")...).Run() })

			// Started by a relay that leads its own process group, as under
			// launchd, which is then stopped the way launchd stops it.
			exe, err := os.Executable()
			if err != nil {
				t.Fatal(err)
			}
			relay := exec.Command(exe)
			relay.Env = append(os.Environ(), roleEnv+"=relay", socketEnv+"="+socket, configHomeEnv+"="+configHome, binEnv+"="+bin)
			relay.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
			stdout, err := relay.StdoutPipe()
			if err != nil {
				t.Fatal(err)
			}
			relay.Stderr = os.Stderr
			if err := relay.Start(); err != nil {
				t.Fatal(err)
			}
			said := make(chan string, 1)
			go func() {
				scanner := bufio.NewScanner(stdout)
				scanner.Scan()
				said <- scanner.Text()
			}()
			select {
			case line := <-said:
				if line != startedLine {
					t.Fatalf("relay said %q", line)
				}
			case <-time.After(20 * time.Second):
				_ = relay.Process.Kill()
				t.Fatal("the relay never said Herdr started")
			}
			_ = syscall.Kill(-relay.Process.Pid, syscall.SIGTERM)
			_ = relay.Wait()

			if !Answers(socket) {
				t.Fatal("Herdr stopped with the relay")
			}
			if out := herdrRun(t, bin, c.session, "workspace", "list"); !strings.Contains(out, "workspace_list") {
				t.Fatalf("Herdr does not answer its own commands: %s", out)
			}

			// Killed outright, Herdr leaves its socket file behind; a start
			// over it must still bring Herdr back.
			first := listener(t, socket)
			if err := syscall.Kill(first, syscall.SIGKILL); err != nil {
				t.Fatal(err)
			}
			deadline := time.Now().Add(5 * time.Second)
			for Answers(socket) && time.Now().Before(deadline) {
				time.Sleep(answerInterval)
			}
			if _, err := os.Lstat(socket); err != nil {
				t.Logf("Herdr removed its socket file when killed: %v", err)
			}
			starter := New(bin, socket, configHome, quietLogger())
			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			defer cancel()
			started, err := starter.EnsureRunning(ctx)
			if err != nil || !started {
				t.Fatalf("EnsureRunning over a stale socket = %v, %v", started, err)
			}
			if second := listener(t, socket); second == first {
				t.Fatal("the old Herdr still holds the socket")
			}
		})
	}
}
