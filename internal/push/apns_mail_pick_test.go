package push

import "testing"

// An agent-mail pick says what it is, not "needs approval", and hides the session's name when the
// owner asked for that.
func TestAMailPickSaysItsOwnWords(t *testing.T) {
	event := APNSTransitionEvent{PaneID: "w1:p3", SessionName: "whistle-app-agy", Hostname: "macbook", Kind: "question",
		Title: "whistle-app-agy wants to send a message", Body: "Pick the session it goes to."}
	title, body := buildAPNSAlertCopy(event, true)
	if title != "whistle-app-agy wants to send a message" || body != "Pick the session it goes to on macbook." {
		t.Fatalf("shown: %q / %q", title, body)
	}
	title, _ = buildAPNSAlertCopy(event, false)
	if title != "A session wants to send a message" {
		t.Fatalf("hidden name: %q", title)
	}
	if title, _ := buildAPNSAlertCopy(APNSTransitionEvent{PaneID: "p", SessionName: "x", Kind: "question"}, true); title != "x has a question" {
		t.Fatalf("a question keeps its words: %q", title)
	}
}
