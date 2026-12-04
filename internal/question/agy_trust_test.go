package question

import (
	"os"
	"strings"
	"testing"
)

// Antigravity CLI's trust question, read from the real screen of agy 1.5.24 started from the
// phone in a new folder (the home folder renamed).
func agyTrustScreen(t *testing.T) string {
	t.Helper()
	data, err := os.ReadFile("testdata/agy-trust/trust.ansi")
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// A session started from the phone in a folder agy has not seen stops on its trust question,
// which then goes to the phone as an approval: agy's two choices in screen order, its pointer
// on "Yes", and the folder named. Under both names agy's profile can carry.
func TestAgyTrustQuestionIsAnApproval(t *testing.T) {
	for _, agent := range []string{"agy", "antigravity-cli"} {
		got := Classify(agyTrustScreen(t), agent)
		if got.Kind != AttentionApproval {
			t.Fatalf("%s: kind = %q, want approval; prompt %q", agent, got.Kind, got.Prompt)
		}
		if strings.Join(got.Options, "|") != "Yes, I trust this folder|No, exit" {
			t.Fatalf("%s: options = %q", agent, got.Options)
		}
		if got.ApprovalFocus != 0 {
			t.Fatalf("%s: focus = %d, want 0", agent, got.ApprovalFocus)
		}
		if got.Command != "Trust /home/person/Development/whistle-test-agy-trust?" {
			t.Fatalf("%s: command = %q", agent, got.Command)
		}
		if ApprovalFingerprint(got) == "" {
			t.Fatalf("%s: an approval needs a fingerprint to be answered", agent)
		}
		if strings.Contains(got.Prompt, "context 0%") || strings.Contains(got.Prompt, "Gemini 4 Neon") {
			t.Fatalf("%s: agy's mode and usage lines are in the card: %q", agent, got.Prompt)
		}
	}
}

// With the pointer moved to "No" (the real screen after pressing Down), it is the same question:
// the same fingerprint, the focus where it is.
func TestAgyTrustQuestionFollowsThePointer(t *testing.T) {
	data, err := os.ReadFile("testdata/agy-trust/trust-no.ansi")
	if err != nil {
		t.Fatal(err)
	}
	before, after := Classify(agyTrustScreen(t), "agy"), Classify(string(data), "agy")
	if after.Kind != AttentionApproval || after.ApprovalFocus != 1 {
		t.Fatalf("kind %q focus = %d, want approval with focus 1", after.Kind, after.ApprovalFocus)
	}
	if ApprovalFingerprint(before) != ApprovalFingerprint(after) {
		t.Fatal("moving the pointer changed the fingerprint")
	}
}

// Under agy's footer only agy's own mode and usage lines may follow; anything else means the
// question is history, not asked now.
func TestAgyTrustQuestionWithOtherTextBelowIsNotAsked(t *testing.T) {
	later := agyTrustScreen(t) + "\nI read the folder. What should we work on?\n"
	if got := Classify(later, "agy"); got.Kind == AttentionApproval {
		t.Fatalf("an old trust question was taken for a live one: %q", got.Options)
	}
}

// agy's screen read for Claude keeps Claude's stricter rule: nothing under the footer.
func TestAgyChromeIsAllowedOnlyUnderAgysFooter(t *testing.T) {
	lines := cleanLines(agyTrustScreen(t))
	if options, _, _ := claudeTrustDetails(lines); len(options) == 0 {
		t.Fatal("agy's own screen was not read")
	}
	replaced := false
	for index, line := range lines {
		if agyTrustFooter.MatchString(line) {
			lines[index], replaced = "Enter to confirm · Esc to exit", true
		}
	}
	if !replaced {
		t.Fatal("the fixture's footer was not found")
	}
	if options, _, _ := claudeTrustDetails(lines); len(options) > 0 {
		t.Fatalf("mode and usage lines under Claude's footer were accepted: %q", options)
	}
}
