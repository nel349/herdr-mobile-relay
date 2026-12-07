package conversation

import (
	"context"
	"fmt"
	"path/filepath"
	"testing"
)

// A segment whose evidence compaction failed refuses every older page with source_changed, which
// tells the phone to open the conversation again. Opening again must give a way back that holds:
// found on 1 Dec 2026, the refusal stayed with the scope, and the phone opened and was refused
// again twenty times a second (Whistle W100).
func TestClaudeChainFailedCompactionRecoversOnReopen(t *testing.T) {
	reader, home := testReader(t)
	root := filepath.Join(home, ".claude", "projects", "-work")
	// A conversation continued in a second file, as a resumed Claude session is.
	child := "123e4567-e89b-12d3-a456-426614174001"
	parent := make([]map[string]any, 0, 13)
	for index := 0; index < 12; index++ {
		parent = append(parent, map[string]any{"type": "assistant", "uuid": fmt.Sprintf("parent-%02d", index), "message": map[string]any{"content": fmt.Sprintf("earlier reply %02d", index)}})
	}
	parent = append(parent, map[string]any{"type": "continued-in", "sessionId": testSessionID, "continuedInSessionId": child})
	writeRows(t, filepath.Join(root, testSessionID+".jsonl"), parent...)
	rows := make([]map[string]any, 0, 12)
	for index := 0; index < 12; index++ {
		rows = append(rows, map[string]any{"type": "assistant", "uuid": fmt.Sprintf("child-%02d", index), "message": map[string]any{"content": fmt.Sprintf("reply %02d", index)}})
	}
	writeRows(t, filepath.Join(root, child+".jsonl"), rows...)
	browser, err := NewBrowser(reader, t.TempDir(), DefaultBrowserOptions())
	if err != nil {
		t.Fatal(err)
	}
	defer browser.Close()
	scope := BrowseScope{Provider: "claude", CWD: "/work", SessionID: testSessionID}
	ctx := context.Background()

	open, err := browser.ReadPage(ctx, BrowseRequest{Scope: scope, Limit: 4})
	if err != nil || open.NextCursor == "" {
		t.Fatalf("opening = %#v, %v; want a page with a way back", open, err)
	}
	browser.validationWG.Wait()
	browser.mu.Lock()
	// The browser keys a lineage by its normalised scope; this test has only the one.
	if len(browser.chainLineage) != 1 {
		browser.mu.Unlock()
		t.Fatalf("opening kept %d lineages; want the one conversation's", len(browser.chainLineage))
	}
	for scopeID, lineage := range browser.chainLineage {
		if len(lineage.segments) < 2 {
			browser.mu.Unlock()
			t.Fatalf("the lineage has %d segments; want the two files", len(lineage.segments))
		}
		// The newest file's, where the first older page is read from.
		newest := len(lineage.segments) - 1
		lineage.segments[newest].EvidenceCompactionPending = false
		lineage.segments[newest].EvidenceCompactionError = errClaudeChainLineageChanged.Error()
		browser.chainLineage[scopeID] = lineage
	}
	browser.mu.Unlock()

	refused, err := browser.ReadPage(ctx, BrowseRequest{Scope: scope, Cursor: open.NextCursor, Limit: 4})
	if err != nil || refused.ReasonCode != "source_changed" {
		t.Fatalf("older page after a failed compaction = %#v, %v; want source_changed", refused, err)
	}

	// What the phone does on source_changed: open again, then ask for the page before it.
	again, err := browser.ReadPage(ctx, BrowseRequest{Scope: scope, Limit: 4})
	if err != nil || again.NextCursor == "" {
		t.Fatalf("opening again = %#v, %v; want a page with a way back", again, err)
	}
	older, err := browser.ReadPage(ctx, BrowseRequest{Scope: scope, Cursor: again.NextCursor, Limit: 4})
	if err != nil {
		t.Fatal(err)
	}
	for attempt := 0; older.State == BrowsePreparing && attempt < 50; attempt++ {
		browser.validationWG.Wait()
		older, err = browser.ReadPage(ctx, BrowseRequest{Scope: scope, Cursor: older.NextCursor, Limit: 4})
		if err != nil {
			t.Fatal(err)
		}
	}
	if older.ReasonCode != "" || len(older.Entries) == 0 {
		t.Fatalf("older page after opening again = code %q, %d entries, state %s; want the page before it", older.ReasonCode, len(older.Entries), older.State)
	}

	// The retired snapshot is gone: its cursors start again from the latest messages, and it holds
	// no place among the browser's contexts.
	stale, err := browser.ReadPage(ctx, BrowseRequest{Scope: scope, Cursor: open.NextCursor, Limit: 4})
	if err != nil || stale.ReasonCode != "cursor_expired" {
		t.Fatalf("a cursor of the retired snapshot = code %q, %v; want cursor_expired", stale.ReasonCode, err)
	}
	browser.mu.Lock()
	contexts := len(browser.chains)
	browser.mu.Unlock()
	if contexts != 1 {
		t.Fatalf("the browser keeps %d conversation contexts; want only the one opened again", contexts)
	}
}
