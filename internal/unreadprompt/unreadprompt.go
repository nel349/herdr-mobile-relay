// Package unreadprompt keeps, on this computer only, the screen of every question an agent asked
// that the relay could not read, so the phone could only send the person to the terminal. Each is
// one small text file in the relay's cache, readable only by the user, and the newest are kept:
// they say which prompts to teach the relay next.
package unreadprompt

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
)

// Kept is how many are kept; older ones are removed as new ones come.
const Kept = 100

var unsafeName = regexp.MustCompile(`[^A-Za-z0-9_.-]+`)

// Dir is where they are kept under the relay's cache folder.
func Dir(cacheDir string) string {
	return filepath.Join(cacheDir, "unread-prompts")
}

// Keep writes one unread prompt: when, which agent, which pane, and its screen as plain text.
// It returns the file written.
func Keep(dir, agent, paneID, screen string, now time.Time) (string, error) {
	if strings.TrimSpace(screen) == "" {
		return "", nil
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	name := now.UTC().Format("20060102T150405.000Z") + "-" + safe(agent) + ".txt"
	body := fmt.Sprintf("agent: %s\npane: %s\nwhen: %s\n\n%s\n", agent, paneID, now.UTC().Format(time.RFC3339), strings.TrimRight(screen, "\n"))
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		return "", err
	}
	trim(dir)
	return path, nil
}

func safe(agent string) string {
	agent = unsafeName.ReplaceAllString(strings.ToLower(strings.TrimSpace(agent)), "-")
	if agent == "" || strings.Trim(agent, ".-") == "" {
		return "agent"
	}
	if len(agent) > 40 {
		agent = agent[:40]
	}
	return agent
}

// trim removes the oldest beyond Kept; names start with the time, so they sort oldest first.
func trim(dir string) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	var names []string
	for _, entry := range entries {
		if !entry.IsDir() && strings.HasSuffix(entry.Name(), ".txt") {
			names = append(names, entry.Name())
		}
	}
	sort.Strings(names)
	for len(names) > Kept {
		_ = os.Remove(filepath.Join(dir, names[0]))
		names = names[1:]
	}
}
