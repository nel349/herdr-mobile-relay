package app

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestMain(m *testing.M) {
	// systemd sets INVOCATION_ID for every process it runs, a CI runner's included, and a relay
	// under systemd does not start Herdr; the tests run as a relay outside a service.
	_ = os.Unsetenv("INVOCATION_ID")
	if runtime.GOOS == "darwin" && os.Getenv("TMPDIR") == "" {
		if tempDir, err := filepath.EvalSymlinks("/tmp"); err == nil {
			_ = os.Setenv("TMPDIR", tempDir)
		}
	}
	os.Exit(m.Run())
}
