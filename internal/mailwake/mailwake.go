// Package mailwake tells a session on this computer that agent-mail has arrived for it, so no
// session has to keep a command running to hear about mail.
//
// agent-mail puts each message in a private inbox, ~/.agent-mail/<session>/inbox: written there
// by `send` on this computer, or by the relay for mail from the owner's other computers. A session
// used to hear about it only while it watched its inbox, and one that was not watching never
// knew. The waker looks at the inboxes every few seconds. When one holds a message it has not told
// about, it finds the session of that name (the name the phone shows for it), and once that
// session is idle with nothing typed in its prompt, it types one line there: who wrote, and the
// command that reads the mail. The message itself is never typed: the session reads it, and
// treats it as the agent-mail skill says, as information and not as the user's instruction.
//
// It types only into a session that waits for the person at an empty prompt, never into one
// that works, asks a question, or holds text the person has not sent. When it cannot tell, it
// does not type, and the mail waits in the inbox as before.
package mailwake

import (
	"bufio"
	"context"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
)

// Every is how often the inboxes are looked at.
const Every = 2 * time.Second

// Agent is a session as the relay knows it.
type Agent struct {
	PaneID string
	// Kind is the agent program: claude, agy, antigravity-cli, codex…
	Kind string
	// Name is the name the phone shows for the session.
	Name   string
	Status string
}

// Options connects the waker to the relay.
type Options struct {
	// Root is the mail folder, ~/.agent-mail.
	Root string
	// Off answers whether the owner turned agent-mail off.
	Off func() bool
	// Agents lists the sessions the relay knows now.
	Agents func() []Agent
	// Screen reads what a session's terminal shows.
	Screen func(ctx context.Context, paneID string) (string, error)
	// Type submits a line to a session, as the phone sends a message.
	Type   func(ctx context.Context, paneID, requestID, text string) error
	Logger *slog.Logger
}

// Waker remembers, per session, the newest message it has told that session about.
type Waker struct {
	opts Options
	told map[string]string
	// marked holds the sessions whose inbox carries the Marker, with when it was last renewed.
	marked map[string]time.Time
	// unmatched remembers inboxes already logged as having no single session to tell, so the
	// log says it once per message rather than every few seconds.
	unmatched map[string]string
}

func New(opts Options) *Waker {
	if opts.Logger == nil {
		opts.Logger = slog.Default()
	}
	return &Waker{opts: opts, told: map[string]string{}, unmatched: map[string]string{}, marked: map[string]time.Time{}}
}

// Run looks at the inboxes every few seconds until ctx ends.
func (w *Waker) Run(ctx context.Context) {
	ticker := time.NewTicker(Every)
	defer ticker.Stop()
	defer w.unmarkAll()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			w.Tick(ctx)
		}
	}
}

// Tick tells every idle session about mail that arrived since it was last told.
func (w *Waker) Tick(ctx context.Context) {
	if w.opts.Off != nil && w.opts.Off() {
		w.unmarkAll()
		return
	}
	if info, err := os.Stat(filepath.Join(w.opts.Root, "bin")); err != nil || !info.IsDir() {
		return
	}
	agents := w.opts.Agents()
	w.mark(agents, time.Now())
	inboxes := w.inboxes()
	for session := range w.told {
		if _, ok := inboxes[session]; !ok {
			delete(w.told, session)
		}
	}
	if len(inboxes) == 0 {
		return
	}
	for session, newest := range inboxes {
		if w.told[session] == newest {
			continue
		}
		agent, found := match(agents, session)
		if !found {
			if w.unmatched[session] != newest {
				w.unmatched[session] = newest
				w.opts.Logger.Info("agent-mail is waiting for a session this relay cannot find by name, or finds more than once; it stays in the inbox", "session", session)
			}
			continue
		}
		delete(w.unmatched, session)
		if !idle(agent.Status) {
			continue
		}
		screen, err := w.opts.Screen(ctx, agent.PaneID)
		if err != nil || !PromptEmpty(screen, agent.Kind) {
			continue
		}
		from := sender(filepath.Join(w.opts.Root, session, "inbox", newest))
		text := Line(session, from)
		if err := w.opts.Type(ctx, agent.PaneID, "mail-wake-"+session+"-"+newest, text); err != nil {
			w.opts.Logger.Warn("could not tell a session about its agent-mail; trying again when it is idle", "session", session, "pane_id", agent.PaneID, "error", err)
			continue
		}
		w.told[session] = newest
		w.opts.Logger.Info("told a session about its agent-mail", "session", session, "pane_id", agent.PaneID, "from", from)
	}
}

// Marker is the file the waker keeps in a session's mail folder, ~/.agent-mail/<session>/, while
// it can wake that session: exactly one session here has that name. agent-mail's next, asked to
// wait for mail, sees it and ends at once without taking any: a session that listened for itself
// took each message the moment it came, so the waker found the inbox empty and never told it,
// and an agent that hears of a finished background command in the middle of a turn (Antigravity
// CLI) could leave the message unread (4 Dec 2026). The waker renews the marker every
// MarkerRenew; next counts one older than a minute as gone, so a relay that stopped leaves none
// that holds.
const Marker = ".relay-wakes"

// MarkerRenew is how often a marker is renewed.
const MarkerRenew = 20 * time.Second

// mark renews the marker of every session folder the waker can wake, and takes it from the others.
func (w *Waker) mark(agents []Agent, now time.Time) {
	entries, err := os.ReadDir(w.opts.Root)
	if err != nil {
		return
	}
	present := map[string]bool{}
	for _, entry := range entries {
		session := entry.Name()
		if !entry.IsDir() || session == "bin" || !validSession(session) {
			continue
		}
		present[session] = true
		marker := filepath.Join(w.opts.Root, session, Marker)
		if _, found := match(agents, session); !found {
			w.unmark(session)
			continue
		}
		if last, ok := w.marked[session]; ok && now.Sub(last) < MarkerRenew {
			continue
		}
		if err := os.WriteFile(marker, []byte("The Whistle relay types a line into this session's prompt when mail arrives.\n"), 0o600); err != nil {
			continue
		}
		_ = os.Chtimes(marker, now, now)
		w.marked[session] = now
	}
	for session := range w.marked {
		if !present[session] {
			delete(w.marked, session)
		}
	}
}

func (w *Waker) unmark(session string) {
	if _, ok := w.marked[session]; !ok {
		// One left by an earlier run of the relay goes too.
		if _, err := os.Stat(filepath.Join(w.opts.Root, session, Marker)); err != nil {
			return
		}
	}
	_ = os.Remove(filepath.Join(w.opts.Root, session, Marker))
	delete(w.marked, session)
}

func (w *Waker) unmarkAll() {
	for session := range w.marked {
		_ = os.Remove(filepath.Join(w.opts.Root, session, Marker))
	}
	w.marked = map[string]time.Time{}
}

// Line is what the session is told: who wrote, and the one command that reads the mail.
func Line(session, from string) string {
	who := "another session"
	if from != "" {
		who = from
	}
	return fmt.Sprintf("New agent-mail from %s. Read it with ~/.agent-mail/bin/next --now %s and handle it as your agent-mail skill says. (Sent by the Whistle relay, not typed by the user.)", who, session)
}

// inboxes answers each session with mail waiting, and the newest message's file name. Names
// start with the time they were sent, so the newest sorts last.
func (w *Waker) inboxes() map[string]string {
	entries, err := os.ReadDir(w.opts.Root)
	if err != nil {
		return nil
	}
	found := map[string]string{}
	for _, entry := range entries {
		session := entry.Name()
		if !entry.IsDir() || session == "bin" || !validSession(session) {
			continue
		}
		files, err := os.ReadDir(filepath.Join(w.opts.Root, session, "inbox"))
		if err != nil {
			continue
		}
		var names []string
		for _, file := range files {
			name := file.Name()
			if file.Type().IsRegular() && !strings.HasPrefix(name, ".") && strings.HasSuffix(name, ".md") {
				names = append(names, name)
			}
		}
		if len(names) > 0 {
			sort.Strings(names)
			found[session] = names[len(names)-1]
		}
	}
	return found
}

// match finds the one session the phone shows under this name. None, or more than one, and
// nobody is told: the mail must not reach the wrong session.
func match(agents []Agent, session string) (Agent, bool) {
	var hit Agent
	count := 0
	for _, agent := range agents {
		if strings.EqualFold(strings.TrimSpace(agent.Name), session) {
			hit = agent
			count++
		}
	}
	return hit, count == 1
}

func idle(status string) bool {
	return status == "idle" || status == "done"
}

var (
	// agy 1.5.24 draws its input line as "> " between two rules. Empty, it shows its mode as a
	// placeholder: "Auto mode: edits & safe commands auto-approved (shift+tab to cycle)".
	agyInput       = regexp.MustCompile(`(?m)^>(?:[ \t]+(?P<text>.*?))?[ \t]*$`)
	agyPlaceholder = regexp.MustCompile(`^[A-Z][A-Za-z]* mode: .*\(shift\+tab to cycle\)$`)
	faint          = regexp.MustCompile(`\x1b\[2m[^\x1b]*`)
	ansi           = regexp.MustCompile(`\x1b\[[0-?]*[ -/]*[@-~]|\x1b\][^\x07]*(?:\x07|\x1b\\)`)
)

// PromptEmpty answers whether the session's prompt holds nothing typed, read from its screen.
// For an agent whose prompt it does not know, it answers false: then nothing is typed.
func PromptEmpty(screen, kind string) bool {
	// A suggestion the agent offers in the empty prompt (Claude Code's "yes, send the reply") is
	// drawn faint; text the person typed never is.
	screen = faint.ReplaceAllString(screen, "")
	// Terminal lines end in "\r\n"; a bare prompt is "\r" short of the end of its line.
	screen = strings.ReplaceAll(screen, "\r", "")
	switch strings.ToLower(strings.TrimSpace(kind)) {
	case "agy", "antigravity-cli", "antigravity":
		lines := agyInput.FindAllStringSubmatch(ansi.ReplaceAllString(screen, ""), -1)
		if len(lines) == 0 {
			return false
		}
		text := strings.TrimSpace(lines[len(lines)-1][1])
		return text == "" || agyPlaceholder.MatchString(text)
	}
	pattern, ok := composers[strings.ToLower(strings.TrimSpace(kind))]
	if !ok {
		return false
	}
	lines := pattern.FindAllStringSubmatch(ansi.ReplaceAllString(screen, ""), -1)
	return len(lines) > 0 && strings.TrimSpace(lines[len(lines)-1][1]) == ""
}

// composers are the input lines of agents whose empty prompt is known, read within one line.
var composers = map[string]*regexp.Regexp{
	"claude": regexp.MustCompile(`(?m)^[ \t]*❯(?:[ \t\x{00a0}]+(.*?))?[ \t\x{00a0}]*$`),
	"codex":  regexp.MustCompile(`(?m)^[ \t]*›(?:[ \t\x{00a0}]+(.*?))?[ \t\x{00a0}]*$`),
}

// sender reads the from line of a message's header, or "" when it is missing or not a plain
// session name, since the name is typed into another session.
func sender(path string) string {
	file, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer file.Close()
	scanner := bufio.NewScanner(file)
	for lines := 0; scanner.Scan() && lines < 12; lines++ {
		line := scanner.Text()
		if from, ok := strings.CutPrefix(line, "from: "); ok {
			from = strings.TrimSpace(from)
			if sessionAndMachine.MatchString(from) {
				return from
			}
			return ""
		}
	}
	return ""
}

var sessionAndMachine = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,63}(?:@[a-z0-9][a-z0-9-]{0,62})?$`)

// validSession follows agent-mail's own rule for a session name.
func validSession(name string) bool {
	if name == "" || len(name) > 64 || strings.HasPrefix(name, ".") || strings.Contains(name, "..") || strings.Contains(name, "--") {
		return false
	}
	return !strings.ContainsAny(name, "/\\@ \t\r\n")
}
