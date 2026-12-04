package coordinator

import (
	"context"
	"sync"
	"time"

	"github.com/0cv/herdr-mobile-relay/internal/profiles"
	"github.com/0cv/herdr-mobile-relay/internal/question"
)

// A session started with a first message in a folder its agent has not trusted yet stops on the
// trust question before it reads anything; Herdr already counts it as ready, so the message
// would be typed into the question and lost. The message is kept instead, and sent once the
// person trusts the folder from the phone. Refusing the folder, or not answering, drops it.
const (
	firstPromptKeptFor     = 30 * time.Minute
	firstPromptTrustClears = 30 * time.Second
)

type keptFirstPrompt struct {
	text      string
	requestID string
	until     time.Time
}

type firstPrompts struct {
	mu     sync.Mutex
	byPane map[string]keptFirstPrompt
}

func (f *firstPrompts) keep(paneID, requestID, text string, now time.Time) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.byPane == nil {
		f.byPane = map[string]keptFirstPrompt{}
	}
	f.byPane[paneID] = keptFirstPrompt{text: text, requestID: requestID, until: now.Add(firstPromptKeptFor)}
}

// take hands back the message kept for a pane, once, if it has not expired.
func (f *firstPrompts) take(paneID string, now time.Time) (keptFirstPrompt, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	kept, ok := f.byPane[paneID]
	delete(f.byPane, paneID)
	if !ok || now.After(kept.until) {
		return keptFirstPrompt{}, false
	}
	return kept, true
}

// trustQuestionOpen reads the pane and answers whether its trust question is what it shows.
func (d *Dispatcher) trustQuestionOpen(ctx context.Context, paneID, agent string) bool {
	read, err := d.herdr.ReadPane(ctx, paneID, 80, "ansi")
	return err == nil && question.TrustQuestionOpen(string(read.Content), agent)
}

// afterTrustAnswered runs once the person answered a trust question from the phone: with the
// folder trusted, the message kept for the pane is sent as soon as the question has left the
// screen; refused, the message is dropped.
func (d *Dispatcher) afterTrustAnswered(paneID, agent, choice string) {
	kept, ok := d.firstPrompts.take(paneID, time.Now())
	if !ok || !question.TrustsTheFolder(choice) {
		return
	}
	d.startWatcher(func(ctx context.Context) {
		deadline := time.Now().Add(firstPromptTrustClears)
		for d.trustQuestionOpen(ctx, paneID, agent) {
			if time.Now().After(deadline) {
				d.logger.Warn("trust question still open; the first message was not sent", "pane_id", paneID)
				return
			}
			select {
			case <-ctx.Done():
				return
			case <-time.After(500 * time.Millisecond):
			}
		}
		sendCtx, cancel := context.WithTimeout(ctx, commandDeadline+5*time.Second)
		defer cancel()
		result := d.handlePrompt(sendCtx, time.Now(), kept.requestID+"-after-trust", paneID, map[string]any{"text": kept.text})
		if !result.OK {
			d.logger.Warn("the first message, kept behind the trust question, was not sent", "pane_id", paneID, "error", result.Error)
		}
	})
}

// startedAgentName is the agent a new session runs, as the question reader knows it: Herdr's
// kind (claude, agy), or the profile's id when it has no kind (antigravity-cli).
func startedAgentName(profile profiles.Profile, _ StartRequest) string {
	if profile.Kind != "" {
		return profile.Kind
	}
	return profile.ID
}
