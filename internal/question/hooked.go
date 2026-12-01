package question

import (
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"regexp"

	"github.com/0cv/herdr-mobile-relay/internal/atomicfile"
)

// Claude Code 2.1.332 writes a question call to its record only once it is answered, so while the
// question waits the record has nothing to read (26 Nov 2026). Its hooks still see the call: before
// the tool runs, PreToolUse gets the whole input, and PostToolUse follows once it is answered. The
// relay's agent-question command, run by those hooks, keeps each session's open call in a file of
// its own here, and clears it when the answer comes; the relay reads it when the record lacks it.

// The hook events agent-question answers: before the question tool runs, and after its answer.
const (
	HookedBefore = "PreToolUse"
	HookedAfter  = "PostToolUse"
)

// maxHooked bounds what a hook may hand over: a question call is a few kilobytes.
const maxHooked = 1 << 20

// hookedSession is the shape of a Claude session id, so a file name can never leave the folder.
var hookedSession = regexp.MustCompile(`^[A-Za-z0-9-]{8,64}$`)

type hookedCall struct {
	Session   string          `json:"session_id"`
	Event     string          `json:"hook_event_name"`
	Tool      string          `json:"tool_name"`
	ToolUseID string          `json:"tool_use_id"`
	Input     json.RawMessage `json:"tool_input"`
}

// HookedDir is the folder the open calls are kept in. It depends on the user's home only, not on
// a relay's own folders, so every relay on the computer reads what the one hook wrote.
func HookedDir() (string, error) {
	cache, err := os.UserCacheDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(cache, "herdr-mobile-relay", "asked"), nil
}

// Hook keeps or clears a session's open question call from what a Claude Code hook gives on
// standard input. Anything else, or anything it cannot read, it leaves alone.
func Hook(input io.Reader) error {
	dir, err := HookedDir()
	if err != nil {
		return err
	}
	return hook(dir, input)
}

func hook(dir string, input io.Reader) error {
	data, err := io.ReadAll(io.LimitReader(input, maxHooked+1))
	if err != nil {
		return err
	}
	if len(data) > maxHooked {
		return errors.New("question hook input too large")
	}
	var call hookedCall
	if err := json.Unmarshal(data, &call); err != nil {
		return err
	}
	if call.Tool != AskTool || !hookedSession.MatchString(call.Session) || call.ToolUseID == "" {
		return nil
	}
	path := filepath.Join(dir, call.Session+".json")
	switch call.Event {
	case HookedBefore:
		if ParseAsked(call.ToolUseID, string(call.Input)) == nil {
			return nil
		}
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return err
		}
		kept, err := json.Marshal(hookedCall{ToolUseID: call.ToolUseID, Input: call.Input})
		if err != nil {
			return err
		}
		_, err = atomicfile.Replace(dir, path, ".asked-*", kept, 0o600)
		return err
	case HookedAfter:
		if id, _, ok := hooked(dir, call.Session); ok && id == call.ToolUseID {
			if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
				return err
			}
		}
	}
	return nil
}

// DropHooked forgets a session's kept call, once the relay sees it was cancelled.
func DropHooked(session string) {
	if dir, err := HookedDir(); err == nil && hookedSession.MatchString(session) {
		_ = os.Remove(filepath.Join(dir, session+".json"))
	}
}

// Hooked is the question call a hook kept for a session, while its answer has not come.
func Hooked(session string) (toolUseID, input string, ok bool) {
	dir, err := HookedDir()
	if err != nil {
		return "", "", false
	}
	return hooked(dir, session)
}

func hooked(dir, session string) (string, string, bool) {
	if !hookedSession.MatchString(session) {
		return "", "", false
	}
	data, err := os.ReadFile(filepath.Join(dir, session+".json"))
	if err != nil || len(data) > maxHooked {
		return "", "", false
	}
	var call hookedCall
	if json.Unmarshal(data, &call) != nil || call.ToolUseID == "" {
		return "", "", false
	}
	return call.ToolUseID, string(call.Input), true
}
