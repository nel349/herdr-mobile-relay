package question

import (
	"os"
	"slices"
	"testing"
)

// testdata/claude-record holds what the relay read from a real Claude Code
// pane on 13 Nov 2026 while it asked a run of two questions, the first with
// previews, and run.json is that AskUserQuestion call's input from the
// session's transcript.
func recordFixture(t *testing.T, name string) string {
	t.Helper()
	data, err := os.ReadFile("testdata/claude-record/" + name)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func recordedRun(t *testing.T) Record {
	t.Helper()
	asked := ParseAsked("toolu_run", recordFixture(t, "run.json"))
	if asked == nil {
		t.Fatal("the recorded call should read")
	}
	return func() *Asked { return asked }
}

func labels(options []Option) []string {
	var out []string
	for _, option := range options {
		out = append(out, option.Label)
	}
	return out
}

func TestRecordGivesAQuestionWithPreviewsItsWords(t *testing.T) {
	screen := recordFixture(t, "run-1-previews.ansi")
	// The screen alone has the labels and the preview in sight, but beside previews Claude
	// Code draws no descriptions: only the record has them.
	alone := Parse(screen, "claude")
	if alone == nil || !slices.Equal(labels(alone.Options), []string{"Pill", "Band", "Header"}) || !alone.Other.Hidden {
		t.Fatalf("the screen alone should read the options, got %+v", alone)
	}
	if alone.Options[0].Preview != "╭──────────────╮\n│  ◉ pill      │\n╰──────────────╯" || alone.Options[1].Description != "" {
		t.Fatalf("the screen alone shows the focused preview and no descriptions: %+v", alone.Options)
	}
	got := ParseWith(screen, "claude", recordedRun(t))
	if got == nil {
		t.Fatal("the record should give the question")
	}
	if got.Question != "Which working line?" || got.Kind != "single_select" {
		t.Fatalf("question %q kind %q", got.Question, got.Kind)
	}
	if !slices.Equal(labels(got.Options), []string{"Pill", "Band", "Header"}) {
		t.Fatalf("labels %v", labels(got.Options))
	}
	if got.Options[1].Description != "A solid band behind the line" || got.Options[1].Preview == "" {
		t.Fatalf("option %+v should carry its description and preview", got.Options[1])
	}
	if !got.Other.Hidden || got.AllOptionCount != 3 {
		t.Fatalf("with previews there is no own-answer row: other %+v, rows %d", got.Other, got.AllOptionCount)
	}
	// Two questions and the review: three steps, as the relay counts them for every agent.
	if got.Focus != (Focus{Kind: "option", Index: 0}) || got.QuestionIndex != 1 || got.QuestionTotal != 3 || got.SubmitLabel != "Next" || !got.CanChat || got.CanGoBack {
		t.Fatalf("position %+v %d/%d %q chat %v back %v", got.Focus, got.QuestionIndex, got.QuestionTotal, got.SubmitLabel, got.CanChat, got.CanGoBack)
	}
	// Picking Band is one step down from Pill, then Enter.
	if keys := PlanInput(got, InputIntent{Selected: []int{1}}); len(keys) != 1 || !slices.Equal(keys[0].Keys, []string{"Down", "Enter"}) {
		t.Fatalf("keys %+v", keys)
	}
}

func TestRecordFollowsThePointer(t *testing.T) {
	got := ParseWith(recordFixture(t, "run-1-pointer-on-2.ansi"), "claude", recordedRun(t))
	if got == nil || got.Focus != (Focus{Kind: "option", Index: 1}) {
		t.Fatalf("the pointer is on Band: %+v", got)
	}
	if keys := PlanInput(got, InputIntent{Selected: []int{2}}); len(keys) != 1 || !slices.Equal(keys[0].Keys, []string{"Down", "Enter"}) {
		t.Fatalf("Header is one step down from Band: %+v", keys)
	}
}

func TestRecordReadsTheSecondQuestionWithItsOwnAnswerRow(t *testing.T) {
	got := ParseWith(recordFixture(t, "run-2-plain.ansi"), "claude", recordedRun(t))
	if got == nil || got.Question != "How fast should it shimmer?" {
		t.Fatalf("second question: %+v", got)
	}
	if got.Other.Hidden || got.AllOptionCount != 4 {
		t.Fatalf("without previews Claude Code draws the own-answer row: %+v rows %d", got.Other, got.AllOptionCount)
	}
	if got.QuestionIndex != 2 || got.QuestionTotal != 3 || got.SubmitLabel != "Next" || !got.CanGoBack {
		t.Fatalf("position %d/%d %q back %v", got.QuestionIndex, got.QuestionTotal, got.SubmitLabel, got.CanGoBack)
	}
	if got.Options[2].Description != "No shimmer at all" {
		t.Fatalf("descriptions from the record: %+v", got.Options)
	}
}

func TestTheReviewIsStillReadFromTheScreen(t *testing.T) {
	screen := recordFixture(t, "run-3-review.ansi")
	got := ParseWith(screen, "claude", recordedRun(t))
	alone := Parse(screen, "claude")
	if got == nil || alone == nil || got.ID != alone.ID {
		t.Fatalf("the review shows none of the record's questions, so the screen reads it: %+v %+v", got, alone)
	}
	if got.QuestionIndex != 3 || got.QuestionTotal != 3 {
		t.Fatalf("the review is the last of three steps: %d/%d", got.QuestionIndex, got.QuestionTotal)
	}
}

func TestARecordThatIsNotThisQuestionChangesNothing(t *testing.T) {
	screen := recordFixture(t, "run-2-plain.ansi")
	other := func() *Asked {
		return &Asked{Questions: []AskedQuestion{{Question: "Something else?", Options: []AskedOption{{Label: "A"}, {Label: "B"}}}}}
	}
	got, alone := ParseWith(screen, "claude", other), Parse(screen, "claude")
	if got == nil || alone == nil || got.ID != alone.ID {
		t.Fatalf("a record for another question should leave the screen's reading: %+v %+v", got, alone)
	}
}

func TestAnUnreadableCallIsNoRecord(t *testing.T) {
	for _, input := range []string{"", "{", `{"questions":[]}`, `{"questions":[{"question":"","options":[{"label":"A"}]}]}`} {
		if ParseAsked("x", input) != nil {
			t.Fatalf("%q should not read", input)
		}
	}
}
