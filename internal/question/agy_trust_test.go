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

// The relay keeps a new session's first message while either agent asks to trust its folder, and
// only then: another agent's screen, or the question answered, is not it.
func TestTrustQuestionOpenForClaudeAndAgyOnly(t *testing.T) {
	claude, err := os.ReadFile("testdata/claude-trust/trust.ansi")
	if err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		screen, agent string
		want          bool
	}{
		{agyTrustScreen(t), "agy", true},
		{agyTrustScreen(t), "antigravity-cli", true},
		{string(claude), "claude", true},
		{agyTrustScreen(t), "codex", false},
		{agyTrustScreen(t) + "\nI read the folder. What should we work on?\n", "agy", false},
		{"❯ \n", "claude", false},
	}
	for _, c := range cases {
		if got := TrustQuestionOpen(c.screen, c.agent); got != c.want {
			t.Errorf("%s: TrustQuestionOpen = %v, want %v", c.agent, got, c.want)
		}
	}
}

func TestTrustsTheFolder(t *testing.T) {
	for choice, want := range map[string]bool{
		"Yes, I trust this folder": true,
		"Yes, proceed":             true,
		"No, exit":                 false,
		"Yes, but exit":            false,
		"":                         false,
	} {
		if got := TrustsTheFolder(choice); got != want {
			t.Errorf("TrustsTheFolder(%q) = %v, want %v", choice, got, want)
		}
	}
}

// A question the relay cannot read still says what is asked: the end of the screen, whole lines
// with their breaks, for the phone to show.
func TestUnreadQuestionCarriesTheEndOfTheScreen(t *testing.T) {
	screen := "older output\n" + strings.Repeat("filler line\n", 20) + "Pick a colour for the theme\n  red / green / blue\n"
	got := Classify(screen, "some-new-agent")
	if got.Kind != AttentionUnknown {
		t.Fatalf("kind = %q", got.Kind)
	}
	if !strings.HasSuffix(got.Screen, "Pick a colour for the theme\nred / green / blue") {
		t.Fatalf("screen does not end with the question:\n%s", got.Screen)
	}
	if lines := strings.Count(got.Screen, "\n") + 1; lines > 12 {
		t.Fatalf("%d lines, want at most 12", lines)
	}
	if strings.Contains(got.Screen, "older output") {
		t.Fatal("the screen's start was kept instead of its end")
	}
	long := strings.Repeat("x", 1000) + "\n" + strings.Repeat("y", 1000) + "\nlast"
	if tail := screenTail(long, 1500); tail != strings.Repeat("y", 1000)+"\nlast" {
		t.Fatalf("tail keeps %d characters, want the whole last lines within 1500", len(tail))
	}
}

// agy idle at its prompt, just after the folder was trusted (agy 1.5.24, recorded by the relay
// itself as a question it could not read): it is waiting for a message, not asking anything.
func TestAgyIdlePromptIsNotAQuestion(t *testing.T) {
	data, err := os.ReadFile("testdata/agy-idle/after-trust.txt")
	if err != nil {
		t.Fatal(err)
	}
	idle := string(data)
	for _, agent := range []string{"agy", "antigravity-cli"} {
		if got := Classify(idle, agent); got.Kind != AttentionChat {
			t.Fatalf("%s: kind = %q, want chat (idle at its prompt)", agent, got.Kind)
		}
	}
	// Text typed but not sent is still the prompt.
	typed := strings.Replace(idle, "> Auto mode: edits & safe commands auto-approved (shift+tab to cycle)", "> fix the tests", 1)
	if typed == idle {
		t.Fatal("the fixture's prompt line was not found")
	}
	if got := Classify(typed, "agy"); got.Kind != AttentionChat {
		t.Fatalf("typed: kind = %q, want chat", got.Kind)
	}
	// agy's own questions keep their cards: the trust question is drawn in place of the frame.
	if got := Classify(agyTrustScreen(t), "agy"); got.Kind != AttentionApproval {
		t.Fatalf("trust question: kind = %q", got.Kind)
	}
	// Another agent's screen is not read as agy's prompt.
	if agyInputFramePrompt(cleanLines(idle), "codex") {
		t.Fatal("read as agy's prompt for codex")
	}
	// Anything else under the frame means it is not the idle prompt.
	if agyInputFramePrompt(append(cleanLines(idle), "Run this command?"), "agy") {
		t.Fatal("a line under the frame was ignored")
	}
}
