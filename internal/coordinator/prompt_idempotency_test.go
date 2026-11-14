package coordinator

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/0cv/herdr-mobile-relay/internal/herdr"
)

func promptFixture(t *testing.T) (*Dispatcher, string) {
	t.Helper()
	dir := t.TempDir()
	record := filepath.Join(dir, "calls")
	bin := recordingHerdr(t, dir, record, `{"ok":true}`)
	state := NewState(testLogger())
	state.CommitInventory([]*AgentState{{PaneID: "pane-1", Status: "idle"}}, state.RevisionCounter())
	d := NewDispatcher(herdr.NewClient(bin, filepath.Join(dir, "sock")), state, nil, testLogger())
	t.Cleanup(func() { _ = d.Close(context.Background()) })
	return d, record
}

func promptCalls(t *testing.T, record string) int {
	t.Helper()
	data, err := os.ReadFile(record)
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	return strings.Count(string(data), "agent prompt")
}

// A phone that lost the line before the answer sends the same prompt again under the same
// request id: it is typed once, and the second gets the first's result.
func TestPromptResentUnderTheSameRequestIsTypedOnce(t *testing.T) {
	d, record := promptFixture(t)
	message := map[string]any{"action": "submit_prompt", "request_id": "same-req", "pane_id": "pane-1", "text": "hello"}
	first := d.Handle(t.Context(), message)
	second := d.Handle(t.Context(), message)
	if !first.OK || !second.OK {
		t.Fatalf("first = %+v, second = %+v", first, second)
	}
	if !second.replayed {
		t.Fatal("the resent prompt did not replay the first result")
	}
	if calls := promptCalls(t, record); calls != 1 {
		t.Fatalf("prompt typed %d times, want 1", calls)
	}
}

// Sent again while the first is still being typed, it joins that one rather than typing twice.
func TestConcurrentPromptsUnderTheSameRequestAreTypedOnce(t *testing.T) {
	d, record := promptFixture(t)
	message := map[string]any{"action": "submit_prompt", "request_id": "same-req", "pane_id": "pane-1", "text": "hello"}
	var wg sync.WaitGroup
	results := make([]*CommandResult, 3)
	for i := range results {
		wg.Add(1)
		go func() { defer wg.Done(); results[i] = d.Handle(t.Context(), message) }()
	}
	wg.Wait()
	for _, result := range results {
		if !result.OK {
			t.Fatalf("result = %+v", result)
		}
	}
	if calls := promptCalls(t, record); calls != 1 {
		t.Fatalf("prompt typed %d times, want 1", calls)
	}
}

// Another request id is another message, even with the same words: saying "yes" twice is
// two messages.
func TestPromptUnderANewRequestIsTypedAgain(t *testing.T) {
	d, record := promptFixture(t)
	for _, id := range []string{"first", "second"} {
		result := d.Handle(t.Context(), map[string]any{"action": "submit_prompt", "request_id": id, "pane_id": "pane-1", "text": "yes"})
		if !result.OK {
			t.Fatalf("result = %+v", result)
		}
	}
	if calls := promptCalls(t, record); calls != 2 {
		t.Fatalf("prompt typed %d times, want 2", calls)
	}
}
