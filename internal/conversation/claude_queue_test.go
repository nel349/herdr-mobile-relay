package conversation

import (
	"strings"
	"testing"
)

func queueLine(operation, content, at string) string {
	line := `{"type":"queue-operation","operation":"` + operation + `","timestamp":"` + at + `"`
	if content != "" {
		line += `,"content":` + quoteJSON(content)
	}
	return line + `,"sessionId":"s"}`
}

func quoteJSON(text string) string {
	replacer := strings.NewReplacer(`\`, `\\`, `"`, `\"`, "\n", `\n`)
	return `"` + replacer.Replace(text) + `"`
}

func waitingTexts(entries []Entry) []string {
	texts := make([]string, len(entries))
	for index, entry := range entries {
		texts[index] = entry.Text
	}
	return texts
}

// A message typed in the Claude app while Claude works waits in the queue, and is shown as the
// person's until Claude takes it in; operations copied from real Claude Code transcripts.
func TestAMessageWaitingInTheQueueIsShown(t *testing.T) {
	transcript := strings.Join([]string{
		queueLine("enqueue", "let's start a spike", "2026-11-14T09:05:18.199Z"),
		queueLine("dequeue", "", "2026-11-14T09:05:18.219Z"),
		`{"type":"user","message":{"content":"let's start a spike"}}`,
		queueLine("enqueue", "<agent-message from=\"afa36695bc3301e9e\">\n[Subagent hand-back]", "2026-11-14T09:08:45.344Z"),
		queueLine("enqueue", "<task-notification>\n<task-id>afa36695bc3301e9e</task-id>", "2026-11-14T09:08:45.396Z"),
		queueLine("remove", "<agent-message from=\"afa36695bc3301e9e\">\n[Subagent hand-back]", "2026-11-14T09:08:49.440Z"),
		queueLine("enqueue", "so wait. is there a market fit for this?", "2026-11-14T09:10:18.230Z"),
	}, "\n") + "\n"
	got := claudeQueueWaiting(strings.NewReader(transcript), false)
	if len(got) != 1 || got[0].Text != "so wait. is there a market fit for this?" || got[0].Role != "user" || got[0].Timestamp != "2026-11-14T09:10:18.230Z" {
		t.Fatalf("waiting = %#v", got)
	}
	if !strings.HasPrefix(got[0].ID, "queued-") || claudeQueueWaiting(strings.NewReader(transcript), false)[0].ID != got[0].ID {
		t.Fatalf("id = %q, want a stable queued- id", got[0].ID)
	}
}

// Taken in mid-turn, taken in as the next message, or all taken at once: no longer waiting.
func TestAMessageLeavesWhenTakenIn(t *testing.T) {
	for name, after := range map[string]string{
		"absorbed mid-turn": queueLine("remove", "so wait", "2026-11-14T09:11:00Z"),
		"next message":      queueLine("dequeue", "", "2026-11-14T09:11:00Z"),
		"all at once":       queueLine("popAll", "so wait", "2026-11-14T09:11:00Z"),
	} {
		transcript := queueLine("enqueue", "so wait", "2026-11-14T09:10:18Z") + "\n" + after + "\n"
		if got := claudeQueueWaiting(strings.NewReader(transcript), false); len(got) != 0 {
			t.Errorf("%s: still waiting %q", name, waitingTexts(got))
		}
	}
}

// Read from the middle of a long transcript, the first, partial line is not read as a record.
func TestTheQueueIsReadFromATailThatStartsMidLine(t *testing.T) {
	transcript := `ion","operation":"enqueue","content":"half a line","timestamp":"x"}` + "\n" +
		queueLine("enqueue", "two", "2026-11-14T09:10:18Z") + "\n"
	if got := waitingTexts(claudeQueueWaiting(strings.NewReader(transcript), true)); strings.Join(got, "|") != "two" {
		t.Fatalf("waiting = %q, want only the whole record", got)
	}
}
