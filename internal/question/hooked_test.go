package question

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// claudeAsk is what Claude Code 2.1.332 handed a PreToolUse hook for a question, taken from a
// real session, with its folders made neutral.
func claudeAsk(t *testing.T) map[string]any {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("testdata", "claude-pretooluse-ask.json"))
	if err != nil {
		t.Fatal(err)
	}
	var payload map[string]any
	if err := json.Unmarshal(data, &payload); err != nil {
		t.Fatal(err)
	}
	return payload
}

func runHook(t *testing.T, dir string, payload map[string]any) {
	t.Helper()
	data, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	if err := hook(dir, strings.NewReader(string(data))); err != nil {
		t.Fatal(err)
	}
}

const askSession = "6ba20b33-ba9c-4ac7-83b5-22703b0ab3af"

func TestTheQuestionHookKeepsTheCallUntilItsAnswer(t *testing.T) {
	dir := t.TempDir()
	payload := claudeAsk(t)
	runHook(t, dir, payload)

	id, input, ok := hooked(dir, askSession)
	if !ok || id != "toolu_01MHW6bq8pmktZ83nX2EGTz6" {
		t.Fatalf("kept = %q %v, want the call's id", id, ok)
	}
	asked := ParseAsked(id, input)
	if asked == nil || len(asked.Questions) != 1 || asked.Questions[0].Question != "Which shape?" ||
		asked.Questions[0].Options[1].Description != "Four even sides" {
		t.Fatalf("kept call = %#v, want the question with its descriptions", asked)
	}
	info, err := os.Stat(filepath.Join(dir, askSession+".json"))
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("kept file mode = %v, %v; want 0600", info, err)
	}

	// The answer of another call leaves this one kept.
	after := claudeAsk(t)
	after["hook_event_name"] = HookedAfter
	after["tool_use_id"] = "toolu_another"
	runHook(t, dir, after)
	if _, _, ok := hooked(dir, askSession); !ok {
		t.Fatal("another call's answer cleared this one")
	}

	after["tool_use_id"] = payload["tool_use_id"]
	after["tool_response"] = map[string]any{"answers": map[string]any{"Which shape?": "Square"}}
	runHook(t, dir, after)
	if _, _, ok := hooked(dir, askSession); ok {
		t.Fatal("the answered call is still kept")
	}
}

func TestTheQuestionHookLeavesEverythingElseAlone(t *testing.T) {
	dir := t.TempDir()
	other := claudeAsk(t)
	other["tool_name"] = "Bash"
	runHook(t, dir, other)

	escaping := claudeAsk(t)
	escaping["session_id"] = "../../escape-it"
	runHook(t, dir, escaping)

	unreadable := claudeAsk(t)
	unreadable["tool_input"] = map[string]any{"questions": []any{}}
	runHook(t, dir, unreadable)

	if entries, err := os.ReadDir(dir); err == nil && len(entries) != 0 {
		t.Fatalf("kept %d files, want none", len(entries))
	}
	if err := hook(dir, strings.NewReader("not json")); err == nil {
		t.Fatal("unreadable input should be an error the command drops")
	}
	if _, _, ok := hooked(dir, "../../escape-it"); ok {
		t.Fatal("a session id outside the folder was read")
	}
}

func TestADroppedCallIsGone(t *testing.T) {
	cache := t.TempDir()
	t.Setenv("HOME", cache)
	t.Setenv("XDG_CACHE_HOME", cache)
	dir, err := HookedDir()
	if err != nil {
		t.Fatal(err)
	}
	runHook(t, dir, claudeAsk(t))
	if _, _, ok := Hooked(askSession); !ok {
		t.Fatal("the call was not kept")
	}
	DropHooked(askSession)
	if _, _, ok := Hooked(askSession); ok {
		t.Fatal("a dropped call is still kept")
	}
}
