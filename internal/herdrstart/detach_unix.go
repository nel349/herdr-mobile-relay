//go:build unix

package herdrstart

import (
	"os/exec"
	"syscall"
)

// detach puts the server in a session of its own, as Herdr's own window
// does, so a service manager stopping the relay's process group (launchd
// and systemd both do) leaves it running.
func detach(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
}
