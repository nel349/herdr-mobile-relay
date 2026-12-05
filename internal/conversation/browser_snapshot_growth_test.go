package conversation

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"sync"
	"testing"
)

type scanRange struct{ start, end int64 }

type scanRecorder struct {
	mu     sync.Mutex
	ranges []scanRange
}

func (r *scanRecorder) observe(start, end int64) {
	r.mu.Lock()
	r.ranges = append(r.ranges, scanRange{start, end})
	r.mu.Unlock()
}

func (r *scanRecorder) all() []scanRange {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]scanRange(nil), r.ranges...)
}

func growthConversationRows(from, count int) []map[string]any {
	rows := make([]map[string]any, 0, count*2)
	for index := from; index < from+count; index++ {
		rows = append(rows,
			map[string]any{"type": "user", "uuid": fmt.Sprintf("u%d", index), "message": map[string]any{"content": fmt.Sprintf("question %d", index)}},
			map[string]any{"type": "assistant", "uuid": fmt.Sprintf("a%d", index), "message": map[string]any{"content": []any{map[string]any{"type": "text", "text": fmt.Sprintf("answer %d", index)}}}},
		)
	}
	return rows
}

// olderHistory opens the conversation the way the phone does, newest page
// first, and then walks every older page to the beginning.
func olderHistory(t *testing.T, browser *Browser, scope BrowseScope) ([]Entry, BrowsePage) {
	t.Helper()
	latest, err := browser.ReadPage(context.Background(), BrowseRequest{Scope: scope, Limit: 4})
	if err != nil || latest.State != BrowseReady || latest.NextCursor == "" {
		t.Fatalf("latest page = %#v, err = %v", latest, err)
	}
	cursor := latest.NextCursor
	var first BrowsePage
	var entries []Entry
	for pages := 0; cursor != ""; pages++ {
		if pages > 100 {
			t.Fatal("older history did not reach its beginning")
		}
		var page BrowsePage
		if pages == 0 {
			page = waitForReadySnapshot(t, browser, scope, cursor, 4)
			first = page
		} else {
			page, err = browser.ReadPage(context.Background(), BrowseRequest{Scope: scope, Cursor: cursor, Limit: 4})
			if err != nil || page.State != BrowseReady || page.Mode != BrowseSnapshot {
				t.Fatalf("older page %d = %#v, err = %v", pages, page, err)
			}
		}
		entries = append(append([]Entry(nil), page.Entries...), entries...)
		cursor = ""
		if page.HasMore {
			cursor = page.NextCursor
		}
	}
	return entries, first
}

func freshOlderHistory(t *testing.T, reader *Reader, options BrowserOptions, scope BrowseScope) ([]Entry, BrowsePage) {
	t.Helper()
	browser, err := NewBrowser(reader, t.TempDir(), options)
	if err != nil {
		t.Fatal(err)
	}
	defer browser.Close()
	return olderHistory(t, browser, scope)
}

func entriesJSON(t *testing.T, entries []Entry) string {
	t.Helper()
	data, err := json.Marshal(entries)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// A long Claude Code session keeps appending while the phone reads it. Every
// fresh open gets a new recent window, so it asks for a new snapshot. That
// snapshot must continue from the one already built for the same transcript
// and index only the appended bytes, and must come out exactly as a snapshot
// built from nothing would: same entries, tool results that arrived later
// joined to their earlier calls, same total, same diagnostics.
func TestSnapshotOfGrownTranscriptIndexesOnlyTheAppendedBytes(t *testing.T) {
	reader, home := testReader(t)
	path := filepath.Join(home, ".claude", "projects", "-work", testSessionID+".jsonl")
	rows := growthConversationRows(0, 12)
	rows = append(rows, map[string]any{"type": "assistant", "uuid": "tool-call", "message": map[string]any{"content": []any{
		map[string]any{"type": "tool_use", "id": "toolu_growth", "name": "Bash", "input": map[string]any{"command": "make test"}},
	}}})
	writeRows(t, path, rows...)
	file, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := file.WriteString("{not json\n"); err != nil {
		t.Fatal(err)
	}
	_ = file.Close()
	if err := appendRows(path, growthConversationRows(12, 3)...); err != nil {
		t.Fatal(err)
	}
	firstInfo, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	options := DefaultBrowserOptions()
	options.RecentBytes = 200
	options.DefaultPageSize = 4
	options.MaxPageSize = 4
	browser, err := NewBrowser(reader, t.TempDir(), options)
	if err != nil {
		t.Fatal(err)
	}
	defer browser.Close()
	scans := &scanRecorder{}
	browser.snapshotScanObserver = scans.observe
	scope := BrowseScope{Provider: "claude", CWD: "/work", SessionID: testSessionID}

	before, _ := olderHistory(t, browser, scope)
	if got := scans.all(); len(got) != 1 || got[0] != (scanRange{0, firstInfo.Size()}) {
		t.Fatalf("first snapshot scans = %v, want one scan of [0,%d)", got, firstInfo.Size())
	}

	// The tool result for the call above arrives after the first snapshot,
	// together with enough new messages to move the recent window.
	appended := []map[string]any{{"type": "user", "uuid": "tool-result", "message": map[string]any{"content": []any{
		map[string]any{"type": "tool_result", "tool_use_id": "toolu_growth", "content": "all tests passed"},
	}}}}
	appended = append(appended, growthConversationRows(15, 6)...)
	if err := appendRows(path, appended...); err != nil {
		t.Fatal(err)
	}
	grownInfo, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}

	after, afterFirst := olderHistory(t, browser, scope)
	got := scans.all()
	if len(got) != 2 || got[1] != (scanRange{firstInfo.Size(), grownInfo.Size()}) {
		t.Fatalf("snapshot scans = %v, want the grown snapshot to index only [%d,%d)", got, firstInfo.Size(), grownInfo.Size())
	}
	if len(after) <= len(before) {
		t.Fatalf("grown history has %d entries, before it had %d", len(after), len(before))
	}

	fresh, freshFirst := freshOlderHistory(t, reader, options, scope)
	if entriesJSON(t, after) != entriesJSON(t, fresh) {
		t.Fatalf("extended snapshot entries differ from a fresh build:\nextended %s\nfresh    %s", entriesJSON(t, after), entriesJSON(t, fresh))
	}
	if afterFirst.Total == nil || freshFirst.Total == nil || *afterFirst.Total != *freshFirst.Total {
		t.Fatalf("extended total = %v, fresh total = %v", afterFirst.Total, freshFirst.Total)
	}
	if !reflect.DeepEqual(afterFirst.Diagnostics, freshFirst.Diagnostics) || afterFirst.Diagnostics.CorruptRecords != 1 {
		t.Fatalf("extended diagnostics = %#v, fresh diagnostics = %#v, want one corrupt record", afterFirst.Diagnostics, freshFirst.Diagnostics)
	}
	joined := false
	for _, entry := range after {
		for _, tool := range entry.Tools {
			if tool.ID == "toolu_growth" && tool.Output == "all tests passed" {
				joined = true
			}
		}
	}
	if !joined {
		t.Fatalf("the tool result appended later was not joined to its call: %s", entriesJSON(t, after))
	}
}

// The earlier snapshot is only a starting point when the bytes it indexed are
// still the bytes on disk. A transcript rewritten in place, keeping its first
// record and every record boundary and growing past the old end, must be
// indexed again from the start.
func TestSnapshotOfRewrittenTranscriptIsRebuiltFromTheStart(t *testing.T) {
	reader, home := testReader(t)
	path := filepath.Join(home, ".claude", "projects", "-work", testSessionID+".jsonl")
	writeRows(t, path, growthConversationRows(0, 10)...)
	options := DefaultBrowserOptions()
	options.RecentBytes = 200
	options.DefaultPageSize = 4
	options.MaxPageSize = 4
	browser, err := NewBrowser(reader, t.TempDir(), options)
	if err != nil {
		t.Fatal(err)
	}
	defer browser.Close()
	scans := &scanRecorder{}
	browser.snapshotScanObserver = scans.observe
	scope := BrowseScope{Provider: "claude", CWD: "/work", SessionID: testSessionID}
	olderHistory(t, browser, scope)

	rewritten := growthConversationRows(0, 1)
	rewritten = append(rewritten,
		map[string]any{"type": "user", "uuid": "u1", "message": map[string]any{"content": "QUESTION 1"}},
		map[string]any{"type": "assistant", "uuid": "a1", "message": map[string]any{"content": []any{map[string]any{"type": "text", "text": "ANSWER 1"}}}},
	)
	rewritten = append(rewritten, growthConversationRows(2, 14)...)
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_TRUNC, 0)
	if err != nil {
		t.Fatal(err)
	}
	encoder := json.NewEncoder(file)
	for _, row := range rewritten {
		if err := encoder.Encode(row); err != nil {
			t.Fatal(err)
		}
	}
	_ = file.Close()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}

	after, _ := olderHistory(t, browser, scope)
	got := scans.all()
	if len(got) != 2 || got[1] != (scanRange{0, info.Size()}) {
		t.Fatalf("snapshot scans = %v, want the rewritten transcript indexed from 0 to %d", got, info.Size())
	}
	fresh, _ := freshOlderHistory(t, reader, options, scope)
	if entriesJSON(t, after) != entriesJSON(t, fresh) {
		t.Fatalf("rebuilt snapshot entries differ from a fresh build:\nrebuilt %s\nfresh   %s", entriesJSON(t, after), entriesJSON(t, fresh))
	}
	found := false
	for _, entry := range after {
		if entry.Text == "ANSWER 1" {
			found = true
		}
		if entry.Text == "answer 1" {
			t.Fatalf("rebuilt snapshot still shows the overwritten entry: %s", entriesJSON(t, after))
		}
	}
	if !found {
		t.Fatalf("rebuilt snapshot lacks the rewritten entry: %s", entriesJSON(t, after))
	}
}

// Claude Code may be part way through writing a record when a snapshot is
// captured. That snapshot ends inside the record, so a later snapshot cannot
// continue from it: the record would be split in two.
func TestSnapshotCapturedMidRecordIsNotContinued(t *testing.T) {
	reader, home := testReader(t)
	path := filepath.Join(home, ".claude", "projects", "-work", testSessionID+".jsonl")
	writeRows(t, path, growthConversationRows(0, 10)...)
	partial := `{"type":"user","uuid":"u-split","message":{"content":"split across two writes"}}`
	half := len(partial) / 2
	file, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := file.WriteString(partial[:half]); err != nil {
		t.Fatal(err)
	}
	options := DefaultBrowserOptions()
	options.RecentBytes = 200
	options.DefaultPageSize = 4
	options.MaxPageSize = 4
	browser, err := NewBrowser(reader, t.TempDir(), options)
	if err != nil {
		t.Fatal(err)
	}
	defer browser.Close()
	scans := &scanRecorder{}
	browser.snapshotScanObserver = scans.observe
	scope := BrowseScope{Provider: "claude", CWD: "/work", SessionID: testSessionID}
	olderHistory(t, browser, scope)

	if _, err := file.WriteString(partial[half:] + "\n"); err != nil {
		t.Fatal(err)
	}
	_ = file.Close()
	if err := appendRows(path, growthConversationRows(10, 6)...); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	after, _ := olderHistory(t, browser, scope)
	got := scans.all()
	if len(got) != 2 || got[1] != (scanRange{0, info.Size()}) {
		t.Fatalf("snapshot scans = %v, want the transcript indexed again from 0 to %d", got, info.Size())
	}
	fresh, _ := freshOlderHistory(t, reader, options, scope)
	if entriesJSON(t, after) != entriesJSON(t, fresh) {
		t.Fatalf("snapshot entries differ from a fresh build:\nafter %s\nfresh %s", entriesJSON(t, after), entriesJSON(t, fresh))
	}
	found := false
	for _, entry := range after {
		if entry.Text == "split across two writes" {
			found = true
		}
	}
	if !found {
		t.Fatalf("the record written in two parts is missing: %s", entriesJSON(t, after))
	}
}

// Snapshots are deleted when the relay starts, so a sync after every indexing
// batch bought nothing; on macOS each one is a full flush, and they made up
// most of the time to prepare a long transcript. Building and copied indexes
// both skip it; the finished snapshot is still synced once.
func TestSnapshotIndexSkipsTheSyncAfterEachBatch(t *testing.T) {
	root := t.TempDir()
	metadata := snapshotMetadata{Schema: 1, State: "building", SnapshotID: "first"}
	first, err := openSnapshotIndex(root, "first", metadata)
	if err != nil {
		t.Fatal(err)
	}
	defer first.remove()
	if !first.db.NoSync {
		t.Fatal("a building snapshot index syncs every commit")
	}
	if _, err := first.applyRecords("claude", "revision", []JSONLRecord{{Start: 0, End: 10, Complete: true,
		Raw: []byte(`{"type":"user","uuid":"u1","message":{"content":"hello"}}`)}}); err != nil {
		t.Fatal(err)
	}
	second, err := openSnapshotIndex(root, "second", snapshotMetadata{Schema: 1, State: "building", SnapshotID: "second"})
	if err != nil {
		t.Fatal(err)
	}
	defer second.remove()
	copied, err := second.replaceFrom(first)
	if err != nil || !copied {
		t.Fatalf("copy = %v, err = %v", copied, err)
	}
	if !second.db.NoSync {
		t.Fatal("a copied snapshot index syncs every commit")
	}
	if count, err := second.count(); err != nil || count != 1 {
		t.Fatalf("copied entries = %d, err = %v", count, err)
	}
	if got, err := second.metadata(); err != nil || got.SnapshotID != "second" {
		t.Fatalf("copied metadata = %#v, err = %v, want its own snapshot id", got, err)
	}
	if err := second.sync(); err != nil {
		t.Fatal(err)
	}
}

func snapshotFiles(t *testing.T, cache string) []string {
	t.Helper()
	matches, err := filepath.Glob(filepath.Join(cache, "snapshot-*.db"))
	if err != nil {
		t.Fatal(err)
	}
	return matches
}

// Each reopen of a growing transcript makes a new snapshot. The one it
// replaces is retired at once, so repeated reopens stay under the cache cap
// instead of failing with index_capacity_exceeded until older snapshots
// expire. A cursor into a retired snapshot gets cursor_expired, and a read in
// flight on it keeps its file until that read finishes.
func TestNewerSnapshotRetiresTheOneItReplaces(t *testing.T) {
	reader, home := testReader(t)
	path := filepath.Join(home, ".claude", "projects", "-work", testSessionID+".jsonl")
	writeRows(t, path, growthConversationRows(0, 40)...)
	cache := t.TempDir()
	options := DefaultBrowserOptions()
	options.RecentBytes = 200
	options.DefaultPageSize = 4
	options.MaxPageSize = 4
	browser, err := NewBrowser(reader, cache, options)
	if err != nil {
		t.Fatal(err)
	}
	defer browser.Close()
	scope := BrowseScope{Provider: "claude", CWD: "/work", SessionID: testSessionID}
	_, first := olderHistory(t, browser, scope)
	files := snapshotFiles(t, cache)
	if len(files) != 1 {
		t.Fatalf("snapshot files after the first open = %v", files)
	}
	info, err := os.Stat(files[0])
	if err != nil {
		t.Fatal(err)
	}
	// Room for a held snapshot and a newer, larger one beside it. A snapshot's
	// size follows the platform's SQLite page size: on Linux the first is 64 KiB
	// and the next 128 KiB, on macOS 256 KiB throughout.
	browser.options.AggregateQuota = info.Size()*3 + info.Size()/2
	staleCursor := first.NextCursor
	if staleCursor == "" {
		t.Fatal("the first older page has no cursor to keep")
	}
	for round := 1; round <= 8; round++ {
		// Renewed each round from the newest snapshot: on Linux they grow as the conversation
		// does (64 KiB, then 128 KiB), so a quota fitted to the first one alone ran out on the
		// second round there (CI red from 3 Dec 2026), while on macOS all are 256 KiB.
		if newest := snapshotFiles(t, cache); len(newest) == 1 {
			if info, err := os.Stat(newest[0]); err == nil {
				browser.options.AggregateQuota = info.Size()*3 + info.Size()/2
			}
		}
		if err := appendRows(path, growthConversationRows(40+round*6, 6)...); err != nil {
			t.Fatal(err)
		}
		var held *browseJob
		if round == 1 {
			// A read in flight on the snapshot about to be replaced.
			browser.mu.Lock()
			for _, job := range browser.jobs {
				held = job
			}
			browser.mu.Unlock()
			if !browser.retainJob(held) {
				t.Fatal("could not hold the first snapshot")
			}
		}
		latest, err := browser.ReadPage(context.Background(), BrowseRequest{Scope: scope, Limit: 4})
		if err != nil || latest.NextCursor == "" {
			t.Fatalf("round %d latest page = %#v, err = %v", round, latest, err)
		}
		page := waitForReadySnapshot(t, browser, scope, latest.NextCursor, 4)
		if len(page.Entries) == 0 {
			t.Fatalf("round %d older page is empty", round)
		}
		if held != nil {
			if got := snapshotFiles(t, cache); len(got) != 2 {
				t.Fatalf("snapshot files while a read holds the replaced one = %v, want 2", got)
			}
			browser.releaseJob(held)
		}
		if got := snapshotFiles(t, cache); len(got) != 1 {
			t.Fatalf("round %d snapshot files = %v, want only the newest", round, got)
		}
	}
	stale, err := browser.ReadPage(context.Background(), BrowseRequest{Scope: scope, Cursor: staleCursor, Limit: 4})
	if err != nil || stale.State != BrowseFailed || stale.Error == nil || stale.Error.Code != "cursor_expired" {
		t.Fatalf("cursor into a retired snapshot = %#v, err = %v, want cursor_expired", stale, err)
	}
}
