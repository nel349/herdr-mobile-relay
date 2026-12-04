package question

import (
	"os"
	"strings"
	"testing"
)

func trustScreen(t *testing.T) string {
	t.Helper()
	data, err := os.ReadFile("testdata/claude-trust/trust.ansi")
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// A session started in a folder Claude Code has not been trusted in stops on its trust question.
// Read from the real screen, it is an approval: the two choices in screen order, the pointer on
// the refusal, and the folder named.
func TestClaudeTrustQuestionIsAnApproval(t *testing.T) {
	got := Classify(trustScreen(t), "claude")
	if got.Kind != AttentionApproval {
		t.Fatalf("kind = %q, want approval; prompt %q", got.Kind, got.Prompt)
	}
	if strings.Join(got.Options, "|") != "No, exit|Yes, I trust this folder" {
		t.Fatalf("options = %q", got.Options)
	}
	if got.ApprovalFocus != 0 {
		t.Fatalf("focus = %d, want 0", got.ApprovalFocus)
	}
	if got.Command != "Trust /Users/dev/project?" {
		t.Fatalf("command = %q", got.Command)
	}
	if ApprovalFingerprint(got) == "" {
		t.Fatal("an approval needs a fingerprint to be answered")
	}
}

// With the pointer moved, it is the same question: the same fingerprint, the focus where it is.
func TestClaudeTrustQuestionFollowsThePointer(t *testing.T) {
	screen := trustScreen(t)
	moved := strings.Replace(strings.Replace(screen, "❯ No, exit", "  No, exit", 1), "  Yes, I trust this folder", "❯ Yes, I trust this folder", 1)
	if moved == screen {
		t.Fatal("the fixture's choices were not found")
	}
	before, after := Classify(screen, "claude"), Classify(moved, "claude")
	if after.ApprovalFocus != 1 {
		t.Fatalf("focus = %d, want 1", after.ApprovalFocus)
	}
	if ApprovalFingerprint(before) != ApprovalFingerprint(after) {
		t.Fatal("moving the pointer changed the fingerprint")
	}
}

// The question answered, the session goes on: a copy left above newer output is not asked again.
func TestClaudeTrustQuestionAboveNewerOutputIsHistory(t *testing.T) {
	later := trustScreen(t) + "\n⏺ Hello. What should we work on?\n"
	if got := Classify(later, "claude"); got.Kind == AttentionApproval {
		t.Fatalf("an old trust question was taken for a live one: %q", got.Options)
	}
}

// Only Claude Code and Antigravity CLI ask this; another agent's screen with the same words is not read as it.
func TestTrustQuestionIsReadOnlyForClaude(t *testing.T) {
	if options, _, _ := liveApprovalDetails(trustScreen(t), "codex"); len(options) > 0 && strings.Contains(strings.Join(options, "|"), "trust") {
		t.Fatalf("read for codex: %q", options)
	}
}
