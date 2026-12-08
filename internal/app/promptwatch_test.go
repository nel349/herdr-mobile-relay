package app

import (
	"os"
	"testing"

	"github.com/0cv/herdr-mobile-relay/internal/coordinator"
	"github.com/0cv/herdr-mobile-relay/internal/question"
)

// agy's "Run this command?" as MCBook-Old showed it on 4 Dec 2026, while Herdr there reported
// the session as anything but waiting, so the phone got no card.
func TestAQuestionHerdrDidNotFlagIsReportedAsWaiting(t *testing.T) {
	data, err := os.ReadFile("testdata/unflagged/agy-run-amend.txt")
	if err != nil {
		t.Fatal(err)
	}
	classification := question.Classify(string(data), "agy")
	if classification.Kind != question.AttentionApproval || len(classification.Options) != 4 {
		t.Fatalf("read as %q with %d choices, want an approval with 4", classification.Kind, len(classification.Options))
	}

	watch := newPromptWatch()
	if !watch.seen("w2:p1", classification.Kind) {
		t.Fatal("a newly seen question did not change what is reported")
	}
	if watch.seen("w2:p1", classification.Kind) {
		t.Fatal("the same question seen again counted as a change")
	}
	for _, herdrSays := range []string{"idle", "working", "done", "unknown"} {
		agents := []*coordinator.AgentState{{PaneID: "w2:p1", Agent: "agy", Status: herdrSays}, {PaneID: "w2:p2", Agent: "agy", Status: herdrSays}}
		watch.apply(agents)
		if agents[0].Status != "blocked" {
			t.Fatalf("herdr said %s: reported %s, want blocked", herdrSays, agents[0].Status)
		}
		if agents[1].Status != herdrSays {
			t.Fatalf("another session was changed to %s", agents[1].Status)
		}
	}

	// Answered: the screen no longer asks, and Herdr's own status is reported again.
	if !watch.seen("w2:p1", question.AttentionChat) {
		t.Fatal("the question going away did not change what is reported")
	}
	agents := []*coordinator.AgentState{{PaneID: "w2:p1", Agent: "agy", Status: "working"}}
	watch.apply(agents)
	if agents[0].Status != "working" {
		t.Fatalf("reported %s after the question went", agents[0].Status)
	}
}

func TestOnlyQuestionsForThePersonAreReported(t *testing.T) {
	watch := newPromptWatch()
	for _, kind := range []question.AttentionKind{question.AttentionChat, question.AttentionUnknown, ""} {
		if watch.seen("p", kind) {
			t.Fatalf("%q changed what is reported", kind)
		}
	}
	if !watch.seen("p", question.AttentionQuestion) {
		t.Fatal("a question with choices was not reported")
	}
}

func TestAClosedSessionIsForgotten(t *testing.T) {
	watch := newPromptWatch()
	watch.seen("gone", question.AttentionApproval)
	watch.apply([]*coordinator.AgentState{{PaneID: "other", Agent: "claude", Status: "idle"}})
	if watch.watching("gone") {
		t.Fatal("a closed session is still reported as waiting")
	}
}

func TestOnlyAgentsWhoseQuestionsAreReadAreWatched(t *testing.T) {
	if unflagged(&coordinator.AgentState{Agent: "grok", Status: "idle"}, false) {
		t.Fatal("an agent whose questions the relay cannot read is watched")
	}
	if unflagged(&coordinator.AgentState{Agent: "claude", Status: "blocked"}, false) {
		t.Fatal("a session Herdr already flags is watched")
	}
	if !unflagged(&coordinator.AgentState{Agent: "agy", Status: "idle"}, false) || !unflagged(&coordinator.AgentState{Agent: "agy", Status: "blocked"}, true) {
		t.Fatal("a session to watch was skipped")
	}
}

// A nil watch, as in servers built for other tests, does nothing.
func TestNoWatchDoesNothing(t *testing.T) {
	var watch *promptWatch
	watch.apply([]*coordinator.AgentState{{PaneID: "p", Status: "idle"}})
	if watch.seen("p", question.AttentionApproval) {
		t.Fatal("a nil watch reported a change")
	}
}

func TestPromptWatchPreservesClassificationDetailsOnApply(t *testing.T) {
	data, err := os.ReadFile("testdata/unflagged/agy-run-amend.txt")
	if err != nil {
		t.Fatal(err)
	}
	classification := question.Classify(string(data), "agy")
	watch := newPromptWatch()
	if !watch.seenClassification("w2:p1", classification) {
		t.Fatal("expected initial classification to report a change")
	}
	agents := []*coordinator.AgentState{{PaneID: "w2:p1", Agent: "agy", Status: "idle"}}
	watch.apply(agents)
	if agents[0].Status != "blocked" {
		t.Fatalf("status = %q, want blocked", agents[0].Status)
	}
	if agents[0].AttentionKind != question.AttentionApproval {
		t.Fatalf("attention_kind = %q, want approval", agents[0].AttentionKind)
	}
	if len(agents[0].Options) != 4 || agents[0].ApprovalFingerprint == "" {
		t.Fatalf("expected 4 options and non-empty fingerprint, got %d / %q", len(agents[0].Options), agents[0].ApprovalFingerprint)
	}
}
