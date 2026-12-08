// Package mailpick lets the owner pick, on the phone, the session an agent's mail goes to when
// the address the agent gave fits no session, or more than one.
//
// agent-mail's send checks an address against the sessions the relays list. An agent that gave a
// wrong address used to get the closest addresses back and ask the owner with its own question
// menu, which made up its own options (7 Dec 2026: "horrendous"). Now send hands the message to
// the relay instead: it writes a request folder in ~/.agent-mail/.picks, with the message, the
// address tried and the sessions to choose from. The relay claims it, shows it on the phone, and
// delivers the message to the session the owner picks: on this computer into its inbox, or to
// another computer's relay over the tailnet. Cancelled, or not picked within Expire, nothing is
// sent. Either way the sending session gets a mail saying what became of its message.
//
// A relay keeps a marker in the folder while it takes requests, so send hands over only when one
// does, and otherwise lists the addresses as before.
package mailpick

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/0cv/herdr-mobile-relay/internal/mailwake"
)

// Dir is the folder in ~/.agent-mail where send leaves requests.
const Dir = ".picks"

// Ready is the marker a relay keeps fresh in Dir while it takes requests (Ready-<instance>).
const Ready = ".ready"

// Expire is how long a request waits for the owner.
const Expire = 30 * time.Minute

// Every is how often the folder is looked at.
const Every = time.Second

// readyRenew is how often the marker is renewed; send counts one older than a minute as gone.
const readyRenew = 20 * time.Second

// Candidate is a session the owner can pick, as names --tsv lists it.
type Candidate struct {
	Address   string `json:"address"`
	Workspace string `json:"workspace,omitempty"`
	Name      string `json:"name"`
	Kind      string `json:"kind"`
	Folder    string `json:"folder"`
	// Clash marks an address two sessions share: it cannot be picked.
	Clash bool `json:"clash,omitempty"`
}

// Pick is a request waiting for the owner, as the phone receives it.
type Pick struct {
	ID string `json:"id"`
	// From is the sending session's address.
	From string `json:"from"`
	// Tried is the address the agent gave.
	Tried string `json:"tried"`
	// Why says why it was not sent: "no session on this computer has the address …".
	Why     string `json:"why"`
	Subject string `json:"subject"`
	// Machine is the computer the message is for, "" for this one.
	Machine string `json:"machine,omitempty"`
	// Best is the address closest to the one tried, to start on.
	Best string `json:"best,omitempty"`
	// Ask says the agent asked the owner to pick (send --ask): Tried is its guess, which may fit
	// one session, not an address that failed.
	Ask bool `json:"ask,omitempty"`
	// Pane is the sending session's pane, when it is one of this relay's, so the phone shows the
	// pick in that session's conversation.
	Pane       string      `json:"pane,omitempty"`
	Created    time.Time   `json:"created"`
	Expires    time.Time   `json:"expires"`
	Candidates []Candidate `json:"candidates"`

	url  string
	body string
	dir  string
}

// Options connects the picker to the relay.
type Options struct {
	// Root is the mail folder, ~/.agent-mail.
	Root string
	// Instance names this relay, so two relays on one computer claim requests of their own.
	Instance string
	// Changed is called with the waiting picks whenever they change.
	Changed func([]Pick)
	// Arrived is called once for each new request, to tell the owner (a notification).
	Arrived func(Pick)
	// Wakes answers whether a relay here tells the session of a mail folder (mailwake.Wakes).
	Wakes func(folder string) bool
	// Sender answers the pane of the session with an address, or "" (mailwake.Waker.Pane).
	Sender func(address string) string
	// Client posts mail to another computer's relay.
	Client *http.Client
	Now    func() time.Time
	Logger *slog.Logger
}

// Picker holds the requests this relay claimed.
type Picker struct {
	opts  Options
	mu    sync.Mutex
	picks map[string]*Pick
	ready time.Time
}

func New(opts Options) *Picker {
	if opts.Now == nil {
		opts.Now = time.Now
	}
	if opts.Logger == nil {
		opts.Logger = slog.Default()
	}
	if opts.Client == nil {
		opts.Client = &http.Client{Timeout: 30 * time.Second}
	}
	return &Picker{opts: opts, picks: map[string]*Pick{}}
}

// Run looks for requests until ctx ends, then takes the marker away.
func (p *Picker) Run(ctx context.Context) {
	p.load()
	ticker := time.NewTicker(Every)
	defer ticker.Stop()
	defer os.Remove(p.readyName())
	for {
		p.Tick()
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// Waiting answers the requests waiting for the owner, oldest first.
func (p *Picker) Waiting() []Pick {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.waitingLocked()
}

func (p *Picker) waitingLocked() []Pick {
	picks := make([]Pick, 0, len(p.picks))
	for _, pick := range p.picks {
		picks = append(picks, *pick)
	}
	sort.Slice(picks, func(i, j int) bool {
		if !picks[i].Created.Equal(picks[j].Created) {
			return picks[i].Created.Before(picks[j].Created)
		}
		return picks[i].ID < picks[j].ID
	})
	return picks
}

// Tick renews the marker, claims new requests and drops expired ones.
func (p *Picker) Tick() {
	now := p.opts.Now()
	dir := filepath.Join(p.opts.Root, Dir)
	if info, err := os.Stat(filepath.Join(p.opts.Root, "bin")); err != nil || !info.IsDir() {
		// agent-mail is not set up, or was turned off.
		_ = os.Remove(p.readyName())
		return
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return
	}
	if now.Sub(p.ready) >= readyRenew {
		if err := os.WriteFile(p.readyName(), []byte("A Whistle relay shows agent-mail picks on the phone.\n"), 0o600); err == nil {
			_ = os.Chtimes(p.readyName(), now, now)
			p.ready = now
		}
	}
	var arrived []Pick
	changed := false
	entries, _ := os.ReadDir(dir)
	for _, entry := range entries {
		id := entry.Name()
		if !entry.IsDir() || !validID(id) {
			continue
		}
		claimed := filepath.Join(dir, p.claimPrefix()+id)
		// A rename is atomic: of two relays, one claims it.
		if err := os.Rename(filepath.Join(dir, id), claimed); err != nil {
			continue
		}
		pick, err := read(claimed, id, now)
		if err != nil {
			p.opts.Logger.Warn("agent-mail pick request could not be read; it is dropped", "id", id, "error", err)
			_ = os.RemoveAll(claimed)
			continue
		}
		p.mu.Lock()
		p.picks[id] = pick
		p.mu.Unlock()
		arrived = append(arrived, *pick)
		changed = true
		p.opts.Logger.Info("agent-mail waits for the owner to pick a session", "id", id, "from", pick.From, "tried", pick.Tried)
	}
	p.mu.Lock()
	for _, pick := range p.picks {
		// Found once the sessions are known: a pick can be claimed before the first look at them.
		if pick.Pane == "" && p.opts.Sender != nil {
			// The sender is on this computer; to another one, it is written <address>@<here>.
			from, _, _ := strings.Cut(pick.From, "@")
			if pane := p.opts.Sender(from); pane != "" {
				pick.Pane = pane
				changed = true
			}
		}
	}
	for id, pick := range p.picks {
		if !now.Before(pick.Expires) {
			_ = os.RemoveAll(pick.dir)
			delete(p.picks, id)
			changed = true
			p.tell(*pick, "Not sent: "+pick.Subject, "Your message \""+pick.Subject+"\" was not sent: the user did not pick a session for it within "+
				fmt.Sprint(int(Expire.Minutes()))+" minutes. Find the address with ~/.agent-mail/bin/names, or ask the user, and send it again.")
			p.opts.Logger.Info("agent-mail pick was not answered in time; nothing was sent", "id", id, "from", pick.From)
		}
	}
	waiting := p.waitingLocked()
	p.mu.Unlock()
	for _, pick := range arrived {
		if p.opts.Arrived != nil {
			p.opts.Arrived(pick)
		}
	}
	if changed && p.opts.Changed != nil {
		p.opts.Changed(waiting)
	}
}

// ErrNotWaiting is answered for a request that is not waiting (answered, expired, or unknown).
var ErrNotWaiting = errors.New("this message no longer waits for a pick")

// Answer delivers the message to the address the owner picked, or, with address "", sends
// nothing. It answers what the owner is told.
func (p *Picker) Answer(ctx context.Context, id, address string) (string, error) {
	p.mu.Lock()
	pick, ok := p.picks[id]
	if !ok {
		p.mu.Unlock()
		return "", ErrNotWaiting
	}
	if address == "" {
		delete(p.picks, id)
		waiting := p.waitingLocked()
		p.mu.Unlock()
		_ = os.RemoveAll(pick.dir)
		p.tell(*pick, "Not sent: "+pick.Subject, "Your message \""+pick.Subject+"\" was not sent: the user cancelled it on their phone. Do not send it again unless they ask.")
		p.opts.Logger.Info("agent-mail pick cancelled by the owner; nothing was sent", "id", id, "from", pick.From)
		if p.opts.Changed != nil {
			p.opts.Changed(waiting)
		}
		return "Not sent.", nil
	}
	var chosen *Candidate
	for i := range pick.Candidates {
		if strings.EqualFold(pick.Candidates[i].Address, address) {
			chosen = &pick.Candidates[i]
			break
		}
	}
	if chosen == nil {
		p.mu.Unlock()
		return "", fmt.Errorf("%s is not one of the sessions offered", address)
	}
	if chosen.Clash {
		p.mu.Unlock()
		return "", fmt.Errorf("two sessions have the address %s; rename one tab first", chosen.Address)
	}
	// Taken out first, so a second answer cannot send it twice.
	delete(p.picks, id)
	p.mu.Unlock()
	said, err := p.deliver(ctx, *pick, chosen.Address)
	if err != nil {
		// Put back: the owner can pick again, or cancel.
		p.mu.Lock()
		p.picks[id] = pick
		p.mu.Unlock()
		return "", err
	}
	_ = os.RemoveAll(pick.dir)
	to := chosen.Address
	if pick.Machine != "" {
		to += "@" + pick.Machine
	}
	p.tell(*pick, "Sent: "+pick.Subject, "Your message \""+pick.Subject+"\" was sent to "+to+", the session the user picked on their phone. Send to that address from now on.")
	p.opts.Logger.Info("agent-mail delivered to the session the owner picked", "id", id, "from", pick.From, "to", chosen.Address)
	if p.opts.Changed != nil {
		p.opts.Changed(p.Waiting())
	}
	return said, nil
}

func (p *Picker) deliver(ctx context.Context, pick Pick, address string) (string, error) {
	if pick.Machine == "" {
		folder := mailwake.Folder(address)
		if folder == "" {
			return "", fmt.Errorf("%s is not an address", address)
		}
		if err := WriteMail(p.opts.Root, address, pick.From, pick.From, pick.Subject, pick.body, p.opts.Now()); err != nil {
			return "", fmt.Errorf("could not write it into the inbox: %w", err)
		}
		deadline := time.Now().Add(3 * time.Second)
		for p.opts.Wakes != nil && !p.opts.Wakes(folder) && time.Now().Before(deadline) {
			select {
			case <-ctx.Done():
				return "Sent to " + address + ".", nil
			case <-time.After(250 * time.Millisecond):
			}
		}
		if p.opts.Wakes != nil && p.opts.Wakes(folder) {
			return "Sent to " + address + ". It hears of it as soon as it waits at an empty prompt.", nil
		}
		return "Sent to " + address + ". It is read when that session next reads its mail.", nil
	}
	raw, err := json.Marshal(map[string]string{"to": address, "from": pick.From, "subject": pick.Subject, "body": pick.body})
	if err != nil {
		return "", err
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, pick.url, bytes.NewReader(raw))
	if err != nil {
		return "", err
	}
	request.Header.Set("Content-Type", "application/json")
	response, err := p.opts.Client.Do(request)
	if err != nil {
		return "", fmt.Errorf("%s did not answer; is it on and on Tailscale?", pick.Machine)
	}
	defer response.Body.Close()
	var reply struct {
		Message string `json:"message"`
		Told    *bool  `json:"told"`
	}
	_ = json.NewDecoder(io.LimitReader(response.Body, 64<<10)).Decode(&reply)
	if response.StatusCode != http.StatusCreated {
		return "", fmt.Errorf("%s did not take it (%d): %s", pick.Machine, response.StatusCode, reply.Message)
	}
	if reply.Told != nil && *reply.Told {
		return "Sent to " + address + " on " + pick.Machine + ". It hears of it as soon as it waits at an empty prompt.", nil
	}
	return "Sent to " + address + " on " + pick.Machine + ".", nil
}

// NoteSender is the sender of the notes that say what became of a message.
const NoteSender = "whistle/picker"

// tell mails the sending session what became of its message, so an agent that handed it over
// does not wait or send it twice.
func (p *Picker) tell(pick Pick, subject, text string) {
	from, _, _ := strings.Cut(pick.From, "@")
	if mailwake.Folder(from) == "" {
		return
	}
	if err := WriteMail(p.opts.Root, from, NoteSender, NoteSender, subject, text, p.opts.Now()); err != nil {
		p.opts.Logger.Warn("could not tell the sender what became of its message", "from", pick.From, "error", err)
	}
}

// WriteMail writes a message into the inbox of address on this computer, as send writes it;
// replies go to replyTo.
func WriteMail(root, address, from, replyTo, subject, body string, now time.Time) error {
	folder := mailwake.Folder(address)
	if folder == "" {
		return fmt.Errorf("%s is not an address", address)
	}
	inbox := filepath.Join(root, folder, "inbox")
	if err := os.MkdirAll(inbox, 0o700); err != nil {
		return err
	}
	suffix := make([]byte, 3)
	if _, err := rand.Read(suffix); err != nil {
		return err
	}
	utc := now.UTC()
	name := fmt.Sprintf("%s-%s-from-%s.md", utc.Format("2006-01-02T150405Z"), hex.EncodeToString(suffix), strings.ReplaceAll(from, "/", mailwake.FolderSeparator))
	content := fmt.Sprintf("---\nfrom: %s\nto: %s\nsubject: %s\nsent: %s\nreply-to: %s\n---\n\n%s\n",
		from, address, oneLine(subject), utc.Format(time.RFC3339), replyTo, strings.TrimRight(body, "\n"))
	tmp, err := os.CreateTemp(filepath.Join(root, folder), ".tmp-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.WriteString(content); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), filepath.Join(inbox, name))
}

// load takes back the requests this relay claimed before it restarted.
func (p *Picker) load() {
	dir := filepath.Join(p.opts.Root, Dir)
	entries, _ := os.ReadDir(dir)
	now := p.opts.Now()
	for _, entry := range entries {
		id, ok := strings.CutPrefix(entry.Name(), p.claimPrefix())
		if !ok || !entry.IsDir() || !validID(id) {
			continue
		}
		path := filepath.Join(dir, entry.Name())
		pick, err := read(path, id, now)
		if err != nil {
			_ = os.RemoveAll(path)
			continue
		}
		p.picks[id] = pick
	}
}

func (p *Picker) instance() string {
	return regexp.MustCompile(`[^A-Za-z0-9_.-]`).ReplaceAllString(p.opts.Instance, "_")
}

func (p *Picker) readyName() string {
	name := Ready
	if instance := p.instance(); instance != "" {
		name += "-" + instance
	}
	return filepath.Join(p.opts.Root, Dir, name)
}

func (p *Picker) claimPrefix() string {
	return ".claimed-" + p.instance() + "-"
}

var idPattern = regexp.MustCompile(`^[0-9]{8}T[0-9]{6}Z-[0-9a-f]{6,16}$`)

func validID(id string) bool {
	return idPattern.MatchString(id)
}

// The tailnet address of another computer's relay, as send writes it.
var mailURL = regexp.MustCompile(`^https://[a-z0-9][a-z0-9-]{0,62}\.[a-z0-9.-]+:[0-9]{1,5}/mail$`)

var machineName = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,62}$`)

// read reads a request folder: "request" (lines of "key: value"), "candidates" (names --tsv) and
// "body" (the message).
func read(dir, id string, now time.Time) (*Pick, error) {
	fields := map[string]string{}
	file, err := os.Open(filepath.Join(dir, "request"))
	if err != nil {
		return nil, err
	}
	scanner := bufio.NewScanner(io.LimitReader(file, 16<<10))
	for scanner.Scan() {
		if key, value, ok := strings.Cut(scanner.Text(), ": "); ok {
			fields[key] = value
		}
	}
	file.Close()
	pick := &Pick{ID: id, From: fields["from"], Tried: fields["tried"], Why: fields["why"], Subject: fields["subject"],
		Machine: fields["machine"], Best: fields["best"], Ask: fields["ask"] == "yes", url: fields["url"], dir: dir}
	from := pick.From
	if pick.Machine != "" {
		var at string
		var remote bool
		from, at, remote = strings.Cut(pick.From, "@")
		if !remote || !machineName.MatchString(at) || !machineName.MatchString(pick.Machine) || !mailURL.MatchString(pick.url) ||
			!strings.HasPrefix(pick.url, "https://"+pick.Machine+".") {
			return nil, errors.New("another computer's request needs from <address>@<machine>, its machine and its relay's mail address")
		}
	}
	if _, _, ok := mailwake.ParseAddress(from); !ok {
		return nil, fmt.Errorf("from %q is not an address", pick.From)
	}
	if pick.Tried == "" || strings.ContainsFunc(pick.Subject, func(r rune) bool { return r < ' ' }) {
		return nil, errors.New("the address tried, and a one-line subject, are needed")
	}
	pick.Created = now
	if stamp, err := time.Parse("20060102T150405Z", strings.SplitN(id, "-", 2)[0]); err == nil && stamp.Before(now) {
		pick.Created = stamp
	}
	pick.Expires = pick.Created.Add(Expire)
	body, err := os.ReadFile(filepath.Join(dir, "body"))
	if err != nil {
		return nil, err
	}
	if len(body) > 64<<10 {
		return nil, errors.New("the message is too long")
	}
	pick.body = string(body)
	candidates, err := os.ReadFile(filepath.Join(dir, "candidates"))
	if err != nil {
		return nil, err
	}
	for _, line := range strings.Split(string(candidates), "\n") {
		parts := strings.Split(line, "\t")
		if len(parts) != 6 {
			continue
		}
		if _, _, ok := mailwake.ParseAddress(parts[0]); !ok {
			continue
		}
		pick.Candidates = append(pick.Candidates, Candidate{Address: parts[0], Workspace: parts[1], Name: parts[2], Kind: parts[3], Folder: parts[4], Clash: parts[5] == "clash"})
	}
	if len(pick.Candidates) == 0 {
		return nil, errors.New("no session to pick from")
	}
	return pick, nil
}

// oneLine keeps a header on its line: a line break in it would start a header of its own.
func oneLine(text string) string {
	return strings.Join(strings.Fields(text), " ")
}
