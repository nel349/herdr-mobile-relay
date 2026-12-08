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
	"sync"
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
	Name string
	// Tab is the session's tab in Herdr: its mail name is this one's MailName, as agent-mail's
	// whoami prints it.
	Tab string
	// Folder is the folder it works in, so a list of names says which session is which.
	Folder string
	// Workspace is the Herdr session it runs in, as its address writes it (WorkspaceName), or ""
	// when the relay does not know it: then the session has its bare name only.
	Workspace string
	// Also are the session's other names: its name in Herdr and the title the agent gave its
	// conversation. Mail addressed to any of them reaches it, as long as no other session has it.
	Also   []string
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
	Type func(ctx context.Context, paneID, requestID, text string) error
	// Instance names this relay, so two relays on one computer keep markers of their own.
	Instance string
	// Herdr is the socket of the relay's own Herdr session. Its List says so, so the other relays
	// know which Herdr sessions are taken (see Covers).
	Herdr string
	// Now is the clock; time.Now when nil.
	Now    func() time.Time
	Logger *slog.Logger
}

// MaxTells is how often a session is told about the same mail: once, and again if it finished a
// turn or sat idle for RetellAfter without reading it.
const MaxTells = 3

// RetellAfter is how long a session told about mail may sit idle at an empty prompt with the
// mail unread before it is told again: the line did not start a turn.
const RetellAfter = time.Minute

// telling is what a session was told about its newest message.
type telling struct {
	// pane is the session told: another session under the name starts afresh.
	pane   string
	newest string
	count  int
	at     time.Time
	// worked records that the session worked after it was told: if the mail is still unread once
	// it is idle again, the line did not make it read the mail.
	worked bool
}

// Waker remembers, per session, the newest message it has told that session about.
type Waker struct {
	opts Options
	told map[string]*telling
	// marked holds the sessions whose inbox carries the Marker, with when it was last renewed.
	marked map[string]time.Time
	// listed is the List last written, and when.
	listed   string
	listedAt time.Time
	// unmatched remembers inboxes already logged as having no single session to tell, so the
	// log says it once per message rather than every few seconds.
	unmatched map[string]string
	// seen is the sessions of the last look, for Pane.
	seenMu sync.Mutex
	seen   []Agent
}

// Pane answers the pane of the one session with the address, as of the last look, or "" when
// none has it, or more than one.
func (w *Waker) Pane(address string) string {
	folder := Folder(address)
	if folder == "" {
		return ""
	}
	w.seenMu.Lock()
	defer w.seenMu.Unlock()
	if agent, ok := match(w.seen, folder); ok {
		return agent.PaneID
	}
	return ""
}

// Address answers the address of the session in pane, as of the last look, or "" when the relay
// does not know it, or when that address reaches no session or more than one.
func (w *Waker) Address(pane string) string {
	w.seenMu.Lock()
	defer w.seenMu.Unlock()
	for _, agent := range w.seen {
		if agent.PaneID != pane {
			continue
		}
		address := agent.Address()
		if address == "" {
			return ""
		}
		if hit, ok := match(w.seen, Folder(address)); ok && hit.PaneID == pane {
			return address
		}
		return ""
	}
	return ""
}

func New(opts Options) *Waker {
	if opts.Logger == nil {
		opts.Logger = slog.Default()
	}
	if opts.Now == nil {
		opts.Now = time.Now
	}
	return &Waker{opts: opts, told: map[string]*telling{}, unmatched: map[string]string{}, marked: map[string]time.Time{}}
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
	w.seenMu.Lock()
	w.seen = agents
	w.seenMu.Unlock()
	now := w.opts.Now()
	w.mark(agents, now)
	w.list(agents, now)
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
		told := w.told[session]
		if told != nil && told.newest != newest {
			told = nil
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
		if told != nil && told.pane != agent.PaneID {
			told = nil
		}
		if !idle(agent.Status) {
			if told != nil {
				told.worked = true
			}
			continue
		}
		if told != nil {
			if told.count >= MaxTells {
				continue
			}
			if !told.worked && now.Sub(told.at) < RetellAfter {
				continue
			}
		}
		screen, err := w.opts.Screen(ctx, agent.PaneID)
		if err != nil || !PromptEmpty(screen, agent.Kind) {
			continue
		}
		count := 1
		if told != nil {
			count = told.count + 1
		}
		from := sender(filepath.Join(w.opts.Root, session, "inbox", newest))
		// The session reads with its own address, which takes the mail of its bare name too.
		address := agent.Address()
		if address == "" {
			address = session
		}
		text := Line(address, from)
		// A request of its own each time: the relay answers a request it has seen with the first
		// result, without typing again.
		request := fmt.Sprintf("mail-wake-%s-%s-%d", session, newest, count)
		if err := w.opts.Type(ctx, agent.PaneID, request, text); err != nil {
			w.opts.Logger.Warn("could not tell a session about its agent-mail; trying again when it is idle", "session", session, "pane_id", agent.PaneID, "error", err)
			continue
		}
		w.told[session] = &telling{pane: agent.PaneID, newest: newest, count: count, at: now}
		if count == 1 {
			w.opts.Logger.Info("told a session about its agent-mail", "session", session, "pane_id", agent.PaneID, "from", from)
		} else {
			w.opts.Logger.Warn("told a session again about agent-mail it has not read", "session", session, "pane_id", agent.PaneID, "from", from, "times", count)
		}
		if count == MaxTells {
			w.opts.Logger.Warn("a session was told about its agent-mail as often as the relay tells; the mail waits in its inbox", "session", session, "pane_id", agent.PaneID)
		}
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

// MarkerFresh is how old a marker may be and still count: three renewals missed.
const MarkerFresh = time.Minute

// markerName is this relay's marker: Marker, followed by its instance when it has one, so that
// two relays on one computer, each with sessions of its own, never take each other's.
func (w *Waker) markerName() string {
	instance := markerSafe.ReplaceAllString(w.opts.Instance, "_")
	if instance == "" {
		return Marker
	}
	return Marker + "-" + instance
}

var markerSafe = regexp.MustCompile(`[^A-Za-z0-9_.-]`)

// Wakes answers whether a relay on this computer wakes the session of a mail folder (an address's
// Folder): one of their markers in it is fresh.
func Wakes(root, session string, now time.Time) bool {
	if !validFolder(session) {
		return false
	}
	markers, _ := filepath.Glob(filepath.Join(root, session, Marker+"*"))
	for _, marker := range markers {
		if info, err := os.Stat(marker); err == nil && now.Sub(info.ModTime()) < MarkerFresh {
			return true
		}
	}
	return false
}

// mark renews the marker of every session folder the waker can wake, and takes it from the others.
func (w *Waker) mark(agents []Agent, now time.Time) {
	entries, err := os.ReadDir(w.opts.Root)
	if err != nil {
		return
	}
	present := map[string]bool{}
	for _, entry := range entries {
		session := entry.Name()
		if !entry.IsDir() || session == "bin" || !validFolder(session) {
			continue
		}
		present[session] = true
		marker := filepath.Join(w.opts.Root, session, w.markerName())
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
		if _, err := os.Stat(filepath.Join(w.opts.Root, session, w.markerName())); err != nil {
			return
		}
	}
	_ = os.Remove(filepath.Join(w.opts.Root, session, w.markerName()))
	delete(w.marked, session)
}

func (w *Waker) unmarkAll() {
	for session := range w.marked {
		_ = os.Remove(filepath.Join(w.opts.Root, session, w.markerName()))
	}
	w.marked = map[string]time.Time{}
	_ = os.Remove(w.listName())
	w.listed, w.listedAt = "", time.Time{}
}

// List is the file where each relay keeps the sessions it can tell about mail, in ~/.agent-mail
// with its instance after the name, as markers have: one line per session, its mail name, agent
// and folder, separated by tabs, under a line "# workspace <workspace>" for the sessions of each
// workspace (sessions whose workspace the relay does not know come first, under none). Lines that
// start with "#" hold no tab, so readers from before workspaces (rc.14 and older) read the
// sessions and skip them. agent-mail's names reads it, and the relay answers it to the
// owner's other computers, so a sender picks a name that exists instead of guessing (6 Dec 2026: a
// session guessed "mn-cli" and "mn cli" for the tab "mn cli", and neither was told). It is renewed
// as markers are; one older than MarkerFresh is from a relay that stopped.
const List = ".sessions"

func (w *Waker) listName() string {
	return filepath.Join(w.opts.Root, List+strings.TrimPrefix(w.markerName(), Marker))
}

// list writes the sessions this relay can tell, when they change and every MarkerRenew.
func (w *Waker) list(agents []Agent, now time.Time) {
	byWorkspace := map[string][]string{}
	for _, agent := range agents {
		name := agent.MailName()
		if name == "" {
			continue
		}
		byWorkspace[agent.Workspace] = append(byWorkspace[agent.Workspace], strings.Join([]string{name, oneField(agent.Kind), oneField(agent.Folder)}, "\t"))
	}
	workspaces := make([]string, 0, len(byWorkspace))
	for workspace := range byWorkspace {
		workspaces = append(workspaces, workspace)
	}
	sort.Strings(workspaces)
	var lines []string
	for _, workspace := range workspaces {
		if workspace != "" {
			lines = append(lines, workspaceHeader+workspace)
		}
		sort.Strings(byWorkspace[workspace])
		lines = append(lines, byWorkspace[workspace]...)
	}
	if w.opts.Herdr != "" {
		lines = append([]string{herdrHeader + w.opts.Herdr}, lines...)
	}
	content := strings.Join(lines, "\n")
	if len(lines) > 0 {
		content += "\n"
	}
	if content == w.listed && now.Sub(w.listedAt) < MarkerRenew {
		return
	}
	path := w.listName()
	temp := path + ".tmp"
	if err := os.WriteFile(temp, []byte(content), 0o600); err != nil {
		return
	}
	_ = os.Chtimes(temp, now, now)
	if err := os.Rename(temp, path); err != nil {
		_ = os.Remove(temp)
		return
	}
	w.listed, w.listedAt = content, now
}

func oneField(value string) string {
	return strings.Join(strings.Fields(value), " ")
}

// workspaceHeader starts the line above the sessions of a workspace in the List.
const workspaceHeader = "# workspace "

// herdrHeader starts the List's first line, which names the relay's own Herdr session by its
// socket. It holds no tab, so readers that take lines of three tab-separated fields skip it.
const herdrHeader = "# herdr "

// Covers answers whether this relay tells the sessions of the Herdr session at socket: its own,
// or one no running relay has as its own, when this relay is the one that takes those. Of the
// relays that name their Herdr session in a fresh List, the one whose List sorts first takes them,
// so each session is told by one relay only (6 Dec 2026: build-club-1, in a Herdr session with no
// relay, was never told of its mail).
func (w *Waker) Covers(socket string, now time.Time) bool {
	if socket == "" {
		return false
	}
	if sameSocket(socket, w.opts.Herdr) {
		return true
	}
	mine := w.listName()
	first := mine
	files, _ := filepath.Glob(filepath.Join(w.opts.Root, List+"*"))
	for _, file := range files {
		if file == mine || strings.HasSuffix(file, ".tmp") {
			continue
		}
		info, err := os.Stat(file)
		if err != nil || now.Sub(info.ModTime()) >= MarkerFresh {
			continue
		}
		own, ok := listHerdr(file)
		if !ok {
			continue
		}
		if sameSocket(own, socket) {
			return false
		}
		if file < first {
			first = file
		}
	}
	return first == mine
}

// ListedElsewhere answers the sessions another running relay on this computer lists: that relay
// tells them. A session it lists under a workspace is there by its address, lowercased; one it
// lists under none by its mail name, lowercased (see Lists). A relay from before Covers (rc.13 and
// older) names no Herdr session in its List, so its Herdr session looks like one without a relay;
// leaving the sessions it lists to it keeps them from being told twice.
func (w *Waker) ListedElsewhere(now time.Time) map[string]bool {
	listed := map[string]bool{}
	mine := w.listName()
	for _, named := range readLists(w.opts.Root, now) {
		if named.file == mine {
			continue
		}
		listed[strings.ToLower(Address(named.Workspace, named.Name))] = true
	}
	return listed
}

// Lists reports whether another relay lists a session: by its address, or, for a relay that lists
// no workspaces, by its name.
func Lists(listed map[string]bool, agent Agent) bool {
	name := strings.ToLower(agent.MailName())
	return listed[name] || agent.Workspace != "" && listed[strings.ToLower(Address(agent.Workspace, agent.MailName()))]
}

// listed is a session as a relay's List names it, with the List it is in.
type listed struct {
	Named
	file string
}

// readLists reads every relay's List on this computer that is fresh.
func readLists(root string, now time.Time) []listed {
	files, _ := filepath.Glob(filepath.Join(root, List+"*"))
	sort.Strings(files)
	var sessions []listed
	for _, file := range files {
		if strings.HasSuffix(file, ".tmp") {
			continue
		}
		info, err := os.Stat(file)
		if err != nil || now.Sub(info.ModTime()) >= MarkerFresh {
			continue
		}
		data, err := os.ReadFile(file)
		if err != nil {
			continue
		}
		workspace := ""
		for _, line := range strings.Split(string(data), "\n") {
			if header, ok := strings.CutPrefix(line, workspaceHeader); ok {
				workspace = ""
				if validName(header) {
					workspace = header
				}
				continue
			}
			fields := strings.Split(line, "\t")
			if len(fields) != 3 || !validSession(fields[0]) {
				continue
			}
			sessions = append(sessions, listed{Named: Named{Name: fields[0], Workspace: workspace, Kind: fields[1], Folder: fields[2]}, file: file})
		}
	}
	return sessions
}

// listHerdr reads the Herdr socket a List names on its first line.
func listHerdr(file string) (string, bool) {
	handle, err := os.Open(file)
	if err != nil {
		return "", false
	}
	defer handle.Close()
	line, err := bufio.NewReader(handle).ReadString('\n')
	if err != nil && line == "" {
		return "", false
	}
	socket, ok := strings.CutPrefix(strings.TrimRight(line, "\n"), herdrHeader)
	return socket, ok && socket != ""
}

func sameSocket(a, b string) bool {
	return a != "" && b != "" && filepath.Clean(a) == filepath.Clean(b)
}

// Named is a session one of this computer's relays can tell about mail.
type Named struct {
	Name string `json:"name"`
	// Workspace is the Herdr session it runs in, "" when its relay does not say (rc.14 and older).
	Workspace string `json:"workspace,omitempty"`
	// Address is what to send to: <workspace>/<name>, or the name when the workspace is not known.
	Address string `json:"address"`
	Kind    string `json:"kind"`
	Folder  string `json:"folder"`
	// Shared says more than one session has this name: mail to the name alone reaches none of
	// them; each is reached by its address.
	Shared bool `json:"shared,omitempty"`
	// Clash says more than one session has this address too (one name twice in one workspace):
	// none of them is told until one is renamed.
	Clash bool `json:"clash,omitempty"`
}

// Names reads every relay's List on this computer that is fresh, sorted by workspace, then name.
func Names(root string, now time.Time) []Named {
	var names []Named
	byName := map[string]int{}
	byAddress := map[string]int{}
	for _, session := range readLists(root, now) {
		named := session.Named
		named.Address = Address(named.Workspace, named.Name)
		names = append(names, named)
		byName[strings.ToLower(named.Name)]++
		byAddress[strings.ToLower(named.Address)]++
	}
	for i := range names {
		names[i].Shared = byName[strings.ToLower(names[i].Name)] > 1
		names[i].Clash = byAddress[strings.ToLower(names[i].Address)] > 1
	}
	sort.SliceStable(names, func(i, j int) bool {
		a, b := strings.ToLower(names[i].Workspace), strings.ToLower(names[j].Workspace)
		if a != b {
			return a < b
		}
		return strings.ToLower(names[i].Name) < strings.ToLower(names[j].Name)
	})
	return names
}

// MailName is the agent-mail name of a tab or session called name: each run of spaces, with any
// dashes beside it, becomes one dash, so the tabs "mn cli" and "mn - cli" are mn-cli, as whoami
// prints it and send writes to it. "" when it can be none: it would hold /, \, @, .., -- or a
// control character, or begin with a dot or a dash (a name the scripts would read as an option).
func MailName(name string) string {
	mail := spaces.ReplaceAllString(strings.Trim(name, " "), "-")
	if len(mail) > 64 || strings.HasPrefix(mail, "-") || !validSession(mail) {
		return ""
	}
	return mail
}

var spaces = regexp.MustCompile(`-*(?: +-*)+`)

// MailName is the name the session takes mail under: its tab's, or else the name the phone shows.
func (a Agent) MailName() string {
	if name := MailName(a.Tab); name != "" {
		return name
	}
	return MailName(a.Name)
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
		if !entry.IsDir() || session == "bin" || !validFolder(session) {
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

// match finds the one session a mail folder is for: by its address, the session of that name in
// that workspace, or by a bare name, the session with the name, as the phone shows it or as one of
// its others. None, or more than one, and nobody is told: the mail must not reach the wrong session.
func match(agents []Agent, folder string) (Agent, bool) {
	workspace, name, ok := FolderAddress(folder)
	if !ok {
		return Agent{}, false
	}
	var hit Agent
	count := 0
	for _, agent := range agents {
		if workspace != "" && !strings.EqualFold(agent.Workspace, workspace) {
			continue
		}
		if answersTo(agent, name) {
			hit = agent
			count++
		}
	}
	return hit, count == 1
}

// answersTo answers whether a session has the name, as the phone shows it or as one of its others.
func answersTo(agent Agent, name string) bool {
	for _, candidate := range append([]string{agent.Name, agent.Tab}, agent.Also...) {
		if mail := MailName(candidate); mail != "" && strings.EqualFold(mail, name) {
			return true
		}
	}
	return false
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
// address (<workspace>/<name>, or a name, with @<machine> from another computer), since it is
// typed into another session.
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

var sessionAndMachine = regexp.MustCompile(`^(?:[A-Za-z0-9][A-Za-z0-9_.-]{0,63}/)?[A-Za-z0-9][A-Za-z0-9_.-]{0,63}(?:@[a-z0-9][a-z0-9-]{0,62})?$`)

// validSession follows agent-mail's own rule for a session name.
func validSession(name string) bool {
	if name == "" || len(name) > 64 || strings.HasPrefix(name, ".") || strings.Contains(name, "..") || strings.Contains(name, "--") {
		return false
	}
	return !strings.ContainsAny(name, "/\\@ \t\r\n")
}
