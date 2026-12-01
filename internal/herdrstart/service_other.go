//go:build unix && !linux

package herdrstart

// serviceStopsDetached is nil where the service manager (launchd on macOS)
// stops only the relay's own process group, which the server has left.
func serviceStopsDetached() error {
	return nil
}
