package app

import (
	"context"
	"sync"
	"time"

	"github.com/0cv/herdr-mobile-relay/internal/coordinator"
	"github.com/0cv/herdr-mobile-relay/internal/question"
)

// promptWatchEvery is how often the relay looks at the screens of sessions Herdr does not
// report as waiting. Reads go over Herdr's socket, so a look at every session is cheap.
const promptWatchEvery = 3 * time.Second

// promptWatch finds questions Herdr did not flag. The relay used to read a session's question
// only once Herdr reported the session as waiting for the person ("blocked"); a question Herdr
// missed (a prompt its rules do not know, in any agent, in any Herdr version) reached the phone
// as nothing at all. The relay now reads those screens itself, with the same reader it uses for
// flagged ones, and a session showing a question it recognises (an approval, or a question with
// choices) is reported as waiting, so the card, the notification and the answer all follow the
// usual path. It stays reported as long as the screen shows that question.
type promptWatch struct {
	mu sync.Mutex
	// asking holds the sessions whose screen shows a question Herdr did not flag.
	asking map[string]question.AttentionKind
}

func newPromptWatch() *promptWatch {
	return &promptWatch{asking: map[string]question.AttentionKind{}}
}

// seen records what one look at a session's screen found, and answers whether that changed
// what the relay reports for it.
func (w *promptWatch) seen(paneID string, kind question.AttentionKind) bool {
	if w == nil {
		return false
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	before, was := w.asking[paneID]
	if asksThePerson(kind) {
		w.asking[paneID] = kind
		return !was || before != kind
	}
	delete(w.asking, paneID)
	return was
}

// apply reports as waiting each session whose screen showed a question Herdr did not flag.
func (w *promptWatch) apply(agents []*coordinator.AgentState) {
	if w == nil {
		return
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	present := make(map[string]bool, len(agents))
	for _, agent := range agents {
		present[agent.PaneID] = true
		if _, asking := w.asking[agent.PaneID]; asking && agent.Status != "blocked" {
			agent.Status = "blocked"
		}
	}
	for paneID := range w.asking {
		if !present[paneID] {
			delete(w.asking, paneID)
		}
	}
}

func (w *promptWatch) watching(paneID string) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	_, asking := w.asking[paneID]
	return asking
}

func asksThePerson(kind question.AttentionKind) bool {
	return kind == question.AttentionApproval || kind == question.AttentionQuestion
}

// unflagged answers whether a session is one the watch should look at: an agent whose questions
// the relay can read, that Herdr does not report as waiting already.
func unflagged(agent *coordinator.AgentState, watching bool) bool {
	if !question.Supports(agent.Agent) {
		return false
	}
	return agent.Status != "blocked" || watching
}

func (s *Server) promptWatchLoop(ctx context.Context) {
	ticker := time.NewTicker(promptWatchEvery)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			s.lookForUnflaggedPrompts(ctx)
		}
	}
}

// lookForUnflaggedPrompts reads the screen of every session Herdr does not report as waiting,
// and of every one the watch itself reports, and asks for a fresh inventory when what it found
// changes what the phone should show.
func (s *Server) lookForUnflaggedPrompts(ctx context.Context) {
	if s.promptWatch == nil {
		return
	}
	changed := false
	for _, agent := range s.state.Snapshot() {
		watching := s.promptWatch.watching(agent.PaneID)
		if !unflagged(agent, watching) {
			continue
		}
		readCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
		read, err := s.herdrC.ReadPane(readCtx, agent.PaneID, 80, "ansi")
		cancel()
		if err != nil {
			continue
		}
		classification := question.ClassifyWith(string(read.Content), agent.Agent, s.openAsked(agent.PaneID))
		if s.promptWatch.seen(agent.PaneID, classification.Kind) {
			changed = true
			if asksThePerson(classification.Kind) {
				s.logger.Info("a session shows a question Herdr did not flag; it is reported as waiting", "pane_id", agent.PaneID, "agent", agent.Agent, "kind", classification.Kind, "herdr_status", agent.Status)
			} else {
				s.logger.Info("the question Herdr did not flag is gone", "pane_id", agent.PaneID, "agent", agent.Agent)
			}
		}
	}
	if changed && s.poller != nil {
		s.poller.Wake()
	}
}
