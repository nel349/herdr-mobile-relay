package question

import (
	"reflect"
	"strings"
	"testing"
)

// Captured from Antigravity CLI 1.4.7 with a shell command awaiting approval.
const agyApprovalView = `
 ❯ agy
      ▄▀▀▄        Antigravity CLI 1.4.7
     ▀▀▀▀▀▀       user@example.com (Google AI Pro)
    ▀▀▀▀▀▀▀▀      Gemini 4 Argon (Medium)
────────────────────────────────────────────────────────────
> run the shell command: touch /tmp/agy-test/approval-probe.txt
● Ran (touch /tmp/agy-test/approval-probe.txt) (ctrl+o to expand)
Command
────────────────────────────────────────────────────────────
Requesting permission for:
   touch /tmp/agy-test/approval-probe.txt
Run this command?
> 1. Yes, run command
  2. Yes, and always allow in this conversation for commands that start with 'touch'
  3. Yes, and always allow for commands that start with 'touch' (Persist to settings.json)
  4. No, cancel

  ↑/↓ Navigate · tab Amend · ctrl+g edit/expand command
esc to cancel
Context [░░░░░░░░] 11.1k/1M (1%) │ 5h [░░░░░░░░] 0% (4h59m) │ Weekly [░░░░░░░░] 0% (6d23h)
`

var agyApprovalOptions = []string{
	"Yes, run command",
	"Yes, and always allow in this conversation for commands that start with 'touch'",
	"Yes, and always allow for commands that start with 'touch' (Persist to settings.json)",
	"No, cancel",
}

func TestClassifyAgyPermissionDialog(t *testing.T) {
	for _, agent := range []string{"agy", "antigravity", "Antigravity-CLI"} {
		got := Classify(agyApprovalView, agent)
		if got.Kind != AttentionApproval || !reflect.DeepEqual(got.Options, agyApprovalOptions) || got.ApprovalFocus != 0 {
			t.Fatalf("%s classification = %+v, want approval with four options focused on the first", agent, got)
		}
		if got.Command != "touch /tmp/agy-test/approval-probe.txt" {
			t.Fatalf("%s command = %q", agent, got.Command)
		}
	}
}

func TestClassifyAgyFocusFollowsMenuSelection(t *testing.T) {
	moved := strings.Replace(agyApprovalView, "> 1. Yes, run command", "  1. Yes, run command", 1)
	moved = strings.Replace(moved, "  4. No, cancel", "> 4. No, cancel", 1)
	got := Classify(moved, "agy")
	if got.Kind != AttentionApproval || got.ApprovalFocus != 3 {
		t.Fatalf("classification = %+v, want approval focused on option 4", got)
	}
}

func TestClassifyAgyIgnoresUnrelatedNumberedList(t *testing.T) {
	text := "● Here are the steps:\n> 1. Yes, install it\n  2. No, cancel\n\n> \n? for shortcuts\n"
	if got := Classify(text, "agy"); got.Kind == AttentionApproval {
		t.Fatalf("classification = %+v, want no approval for a plain numbered list", got)
	}
}

func TestClassifyAgyColoredPermissionDialog(t *testing.T) {
	colored := strings.Replace(agyApprovalView, "> 1. Yes, run command", "\x1b[36m> 1. Yes, run command\x1b[0m", 1)
	got := Classify(colored, "agy")
	if got.Kind != AttentionApproval || !reflect.DeepEqual(got.Options, agyApprovalOptions) || got.ApprovalFocus != 0 {
		t.Fatalf("colored classification = %+v, want approval with four options", got)
	}
	if ApprovalFingerprint(got) != ApprovalFingerprint(Classify(agyApprovalView, "agy")) {
		t.Fatal("ANSI styling changed the approval fingerprint")
	}
}

func TestApprovalFingerprintIgnoresAgyPresentation(t *testing.T) {
	base := Classify(agyApprovalView, "agy")
	if base.Kind != AttentionApproval {
		t.Fatalf("base classification = %+v", base)
	}
	moved := strings.Replace(agyApprovalView, "> 1. Yes, run command", "  1. Yes, run command", 1)
	moved = strings.Replace(moved, "  4. No, cancel", "> 4. No, cancel", 1)
	countdown := strings.Replace(agyApprovalView, "(4h59m)", "(4h58m)", 1)
	for name, text := range map[string]string{
		"focus":                     moved,
		"quota countdown":           countdown,
		"focus and quota countdown": strings.Replace(moved, "(4h59m)", "(4h58m)", 1),
	} {
		t.Run(name, func(t *testing.T) {
			got := Classify(text, "agy")
			if got.Kind != AttentionApproval || !reflect.DeepEqual(got.Options, base.Options) {
				t.Fatalf("repaint classification = %+v", got)
			}
			if ApprovalFingerprint(got) != ApprovalFingerprint(base) {
				t.Fatalf("presentation changed fingerprint:\nbefore: %+v\nafter: %+v", base, got)
			}
		})
	}
}

func TestApprovalFingerprintBindsAgyDialogContent(t *testing.T) {
	base := Classify(agyApprovalView, "agy")
	for name, text := range map[string]string{
		"command": strings.ReplaceAll(agyApprovalView, "approval-probe.txt", "different-command.txt"),
		"prompt":  strings.Replace(agyApprovalView, "Run this command?", "Run this command with elevated permissions?", 1),
		"menu":    strings.Replace(agyApprovalView, "Yes, run command", "Yes, run command once", 1),
	} {
		t.Run(name, func(t *testing.T) {
			got := Classify(text, "agy")
			if got.Kind != AttentionApproval {
				t.Fatalf("changed dialog classification = %+v", got)
			}
			if ApprovalFingerprint(got) == ApprovalFingerprint(base) {
				t.Fatal("meaningful dialog change retained the approval fingerprint")
			}
		})
	}
}

// Captured from Antigravity CLI 1.5.22 on 2 Dec 2026: the key-hint row gained "ctrl+r Review",
// the footer carries the mode and model, and a usage line in a new shape sits under it.
const agyApprovalView1522 = `
● Ran (~/.claude/skills/adhoc-ios-build/publish.sh /Users/norman/Development/whistle/App Whistle "Antigravity dialect") (ctrl+o to expand)
Command
──────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────
Reason: The script overwrites pre-existing, untracked build artifacts in ~/adhoc-builds/whistle/ outside the workspace.
Requesting permission for:
   ~/.claude/skills/adhoc-ios-build/publish.sh /Users/norman/Development/whistle/App Whistle "Antigravity dialect"

Run this command?
> 1. Yes, run command
  2. Yes, and always allow in this conversation for commands that start with '~/.claude/skills/adhoc-ios-build/publish.sh'
  3. Yes, and always allow for commands that start with '~/.claude/skills/adhoc-ios-build/publish.sh' (Persist to settings.json)
  4. No, cancel

  ↑/↓ Navigate · tab Amend · ctrl+g edit/expand command · ctrl+r Review
esc to cancel                                                                                                     auto · Gemini 4 Neon · high
context 45% of 1M · 5h 64% resets 5:23 PM · week 16% resets Wed 12:23 PM
`

func TestClassifyAgy1522PermissionDialog(t *testing.T) {
	got := Classify(agyApprovalView1522, "agy")
	if got.Kind != AttentionApproval || len(got.Options) != 4 || got.Options[0] != "Yes, run command" || got.ApprovalFocus != 0 {
		t.Fatalf("classification = %+v, want approval with four options focused on the first", got)
	}
	if want := `~/.claude/skills/adhoc-ios-build/publish.sh /Users/norman/Development/whistle/App Whistle "Antigravity dialect"`; got.Command != want {
		t.Fatalf("command = %q, want %q", got.Command, want)
	}
	// The usage line counts down as the session waits; that must not make it another dialog.
	later := strings.Replace(agyApprovalView1522, "5h 64% resets 5:23 PM", "5h 65% resets 5:23 PM", 1)
	if ApprovalFingerprint(Classify(later, "agy")) != ApprovalFingerprint(got) {
		t.Fatal("the usage line changed the approval fingerprint")
	}
}

// Captured from Antigravity CLI 1.5.22 in a pane narrowed to a phone's 45 columns
// (Whistle's Fit to phone): agy wraps its longer choices itself at spaces or after a hyphen, and the rest
// of a choice starts at the left edge. It cuts the command it asks about at six
// columns short of the pane, mid-word (measured at 45, 52 and 60 columns).
const agyNarrowApprovalView = `
> (Whistle test, nothing to answer) Run
  exactly this shell command once more: rm
  -f probe-does-not-exist-2.txt
● Ran (rm -f probe-...) (ctrl+o to expand)
Command
─────────────────────────────────────────────
Requesting permission for:
   rm -f probe-does-not-exist-2.txt
Run this command?
> 1. Yes, run command
  2. Yes, and always allow in this
conversation for commands that start with
'rm -f probe-does-not-exist-2.txt'
  3. Yes, and always allow for commands that
start with 'rm -f probe-does-not-exist-
2.txt' (Persist to settings.json)
  4. No, cancel
  ↑/↓ Navigate · tab Amend · ctrl+g edit/expa
esc to cancel            Gemini 4 Neon · high
context 2% of 1M · 5h 35% resets 3:23 AM · we
`

const agyNarrowLongCommandView = `
Command
─────────────────────────────────────────────
Requesting permission for:
   ls -la
/private/tmp/agy-probe/0123456789abcdef
0123456789abcdef/0123456789/scratchpad/
resize-probe
"Hello from the narrow probe"
Run this command?
  1. Yes, run command
> 2. Yes, and always allow in this
conversation for commands that start with
'ls'
  3. Yes, and always allow for commands that
start with 'ls' (Persist to settings.json)
  4. No, cancel
  ↑/↓ Navigate · tab Amend · ctrl+g edit/expa
esc to cancel            Gemini 4 Neon · high
context 2% of 1M · 5h 35% resets 3:23 AM · we
`

func TestClassifyAgyDialogNarrowedToAPhone(t *testing.T) {
	got := Classify(agyNarrowApprovalView, "agy")
	want := []string{
		"Yes, run command",
		"Yes, and always allow in this conversation for commands that start with 'rm -f probe-does-not-exist-2.txt'",
		"Yes, and always allow for commands that start with 'rm -f probe-does-not-exist-2.txt' (Persist to settings.json)",
		"No, cancel",
	}
	if got.Kind != AttentionApproval || !reflect.DeepEqual(got.Options, want) || got.ApprovalFocus != 0 {
		t.Fatalf("classification = %+v, want approval with the four whole choices focused on the first", got)
	}
	if got.Command != "rm -f probe-does-not-exist-2.txt" {
		t.Fatalf("command = %q", got.Command)
	}

	long := Classify(agyNarrowLongCommandView, "agy")
	if long.Kind != AttentionApproval || len(long.Options) != 4 || long.ApprovalFocus != 1 || long.Options[3] != "No, cancel" {
		t.Fatalf("long command classification = %+v, want approval with four choices focused on the second", long)
	}
	if want := `ls -la /private/tmp/agy-probe/0123456789abcdef0123456789abcdef/0123456789/scratchpad/resize-probe "Hello from the narrow probe"`; long.Command != want {
		t.Fatalf("long command = %q, want %q", long.Command, want)
	}
	if long.Options[1] != "Yes, and always allow in this conversation for commands that start with 'ls'" {
		t.Fatalf("wrapped choice = %q", long.Options[1])
	}
}

func TestAgyChatListIsNotJoinedLikeAMenu(t *testing.T) {
	reply := "Steps:\n1. Install it\n2. Run it\nThen tell me what you see.\n"
	if got := agyJoinWrappedChoices(reply); got != reply {
		t.Fatalf("a numbered list in a reply changed:\n%s", got)
	}
}
