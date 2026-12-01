package coordinator

import (
	"context"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/0cv/herdr-mobile-relay/internal/herdr"
)

// newSessionShellEnv is set in the shell of every terminal the relay opens to
// start a session. oh-my-zsh asks "Would you like to update? [Y/n]" in the
// first shell after its update is due; that question takes the first letter
// Herdr types, so `claude` runs as `laude`. The variable makes oh-my-zsh skip
// the check in that shell only: the user's own terminals still ask.
var newSessionShellEnv = []string{"DISABLE_AUTO_UPDATE=true"}

const (
	// shellSettleInterval is how long the new shell's screen must stay the
	// same before it is read as finished starting.
	shellSettleInterval = 150 * time.Millisecond
	// shellSettleLimit bounds the wait: a shell that keeps drawing (a clock in
	// the prompt) is read as it stands once the limit passes.
	shellSettleLimit = 3 * time.Second
	shellScreenLines = 30
)

// shellQuestionLine matches the last line of a shell that waits on an answer
// rather than sitting at its prompt: a yes/no choice, a line ending in a
// question mark, or a password prompt.
var shellQuestionLine = regexp.MustCompile(`(?i)(\[[yn]/[yn]\]|\([yn]/[yn]\)|\[yes/no\]|\(yes/no\)|\?|password[^:]*:)\s*$`)

// ShellAskingError says the new terminal's shell asked something before the
// agent's command could be typed. Nothing was typed, so starting again after
// the question is answered is safe.
type ShellAskingError struct {
	Question string
}

func (e *ShellAskingError) Error() string {
	return fmt.Sprintf("the new terminal's shell is asking %q", e.Question)
}

func (e *ShellAskingError) Unwrap() error { return herdr.ErrNotStarted }

// shellQuestion waits for the new shell's screen to show something and then
// stay the same, then returns its
// last line when that line is a question. It returns "" when the shell is at
// a prompt, and also when the screen cannot be read: the start then goes on as
// it did before this check existed.
func (l *Lifecycle) shellQuestion(ctx context.Context, paneID string) string {
	deadline := time.Now().Add(shellSettleLimit)
	var previous string
	for {
		read, err := l.herdr.ReadPaneVisible(ctx, paneID, shellScreenLines, "text")
		if err != nil {
			return ""
		}
		screen := string(read.Content)
		// A shell that has drawn nothing yet has not started: an empty
		// screen is never read as settled.
		drawn := strings.TrimSpace(screen) != ""
		if (drawn && screen == previous) || !time.Now().Before(deadline) {
			return questionOnLastLine(screen)
		}
		previous = screen
		select {
		case <-ctx.Done():
			return ""
		case <-time.After(shellSettleInterval):
		}
	}
}

func questionOnLastLine(screen string) string {
	lines := strings.Split(screen, "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		line := strings.TrimSpace(lines[i])
		if line == "" {
			continue
		}
		if shellQuestionLine.MatchString(line) {
			return line
		}
		return ""
	}
	return ""
}
