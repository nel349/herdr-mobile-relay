//go:build linux

package herdrstart

import (
	"errors"
	"os"
)

// errStoppedWithService is why a relay run by systemd does not start Herdr.
var errStoppedWithService = errors.New("the relay runs as a systemd service, which stops every process it started when the relay stops, Herdr included")

// serviceStopsDetached reports why a server started here would still stop
// with the relay. systemd stops a whole service's processes by default, a
// detached session included; INVOCATION_ID is set for every process it runs.
func serviceStopsDetached() error {
	if os.Getenv("INVOCATION_ID") != "" {
		return errStoppedWithService
	}
	return nil
}
