package app

import (
	"testing"

	"github.com/0cv/herdr-mobile-relay/internal/conversation"
	"github.com/0cv/herdr-mobile-relay/internal/question"
)

const openCallInput = `{"questions":[{"question":"Which shape?","header":"Shape","options":[{"label":"Round","description":"A soft circle"},{"label":"Square","description":"Four even sides"}]}]}`

func keptCall(id string) func() (string, string, bool) {
	return func() (string, string, bool) { return id, openCallInput, id != "" }
}

func TestAnOpenCallInTheRecordIsRead(t *testing.T) {
	entries := []conversation.Entry{
		{Role: "user", Text: "ask me"},
		{Role: "assistant", Tools: []conversation.ToolActivity{{ID: "toolu_record", Name: question.AskTool, Input: openCallInput}}},
	}
	asked := openCall(entries, keptCall(""))
	if asked == nil || asked.ToolUseID != "toolu_record" || asked.Questions[0].Options[0].Description != "A soft circle" {
		t.Fatalf("asked = %#v, want the record's call", asked)
	}
}

// Claude Code 2.1.332: while the question waits, the record ends at the prompt that asked for it.
func TestTheHookKeptCallIsReadWhenTheRecordHasNoneYet(t *testing.T) {
	entries := []conversation.Entry{{Role: "assistant", Text: "done"}, {Role: "user", Text: "ask me"}}
	asked := openCall(entries, keptCall("toolu_kept"))
	if asked == nil || asked.ToolUseID != "toolu_kept" || asked.Questions[0].Options[1].Description != "Four even sides" {
		t.Fatalf("asked = %#v, want the hook's call", asked)
	}
	if asked := openCall(nil, keptCall("toolu_kept")); asked == nil {
		t.Fatal("a record not yet readable should still give the hook's call")
	}
}

func TestAKeptCallTheRecordAlreadyHoldsIsNotOpen(t *testing.T) {
	answered := []conversation.Entry{
		{Role: "assistant", Tools: []conversation.ToolActivity{{ID: "toolu_kept", Name: question.AskTool, Input: openCallInput, Output: "Square"}}},
		{Role: "user", Text: "next"},
	}
	if asked := openCall(answered, keptCall("toolu_kept")); asked != nil {
		t.Fatalf("asked = %#v, want nothing once the record holds the answered call", asked)
	}
	cancelled := []conversation.Entry{
		{Role: "assistant", Tools: []conversation.ToolActivity{{ID: "toolu_kept", Name: question.AskTool, Input: openCallInput, Output: "rejected", Error: true}}},
	}
	if asked := openCall(cancelled, keptCall("toolu_kept")); asked != nil {
		t.Fatalf("asked = %#v, want nothing for a cancelled call", asked)
	}
}
