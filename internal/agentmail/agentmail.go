// Package agentmail receives agent-mail from the owner's other computers.
//
// agent-mail lets coding agent sessions message each other. On one computer a message is written
// straight into the receiving session's inbox, a private folder (~/.agent-mail/<session>/inbox).
// Between computers it is posted here, to the relay of the receiving computer, over the tailnet:
// Tailscale Serve forwards it and names the sender's Tailscale account in Tailscale-User-Login,
// replacing any value the sender put there. A message is accepted only when that account is the
// one that owns this computer, so only the owner's own devices can deliver, never shared or
// tagged ones.
//
// The relay listens only on this computer, so a request that skips Tailscale can only come from
// this computer; that is the one path where the account is not checked by Tailscale.
package agentmail

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/0cv/herdr-mobile-relay/internal/mailwake"
)

const (
	// MaxRequestBytes bounds a whole request; a message is a short summary.
	MaxRequestBytes = 64 << 10
	maxSubject      = 200
	maxName         = 64
	// PerMinute bounds how many messages this computer accepts in a minute.
	PerMinute = 60
	ownerTTL  = 5 * time.Minute
)

// Secrets never travel in mail: the same patterns `send` refuses.
var secret = regexp.MustCompile(`-----BEGIN [A-Z ]*PRIVATE KEY-----|AKIA[0-9A-Z]{16}|ASIA[0-9A-Z]{16}|gh[pousr]_[A-Za-z0-9]{36}|github_pat_[A-Za-z0-9_]{20,}|glpat-[A-Za-z0-9_-]{20}|sk-ant-[A-Za-z0-9_-]{20,}|sk-[A-Za-z0-9_-]{32,}|xox[abposr]-[A-Za-z0-9-]{10,}|AIza[0-9A-Za-z_-]{35}|eyJ[A-Za-z0-9_-]{10,}\.eyJ[A-Za-z0-9_-]{10,}\.|[#&?]setup=[0-9a-f]{16,}|tskey-[A-Za-z0-9-]{10,}|npm_[A-Za-z0-9]{36}`)

var machineName = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,62}$`)

// Options says where mail goes and how the owner is known.
type Options struct {
	// Root is the mail folder, ~/.agent-mail. Mail is accepted only once agent-mail is set up
	// there (Root/bin exists), which whistle setup does.
	Root string
	// OffFlag exists when the owner turned agent-mail off (whistle mail off).
	OffFlag string
	// OwnerLogin reports the Tailscale login that owns this computer.
	OwnerLogin func() (string, error)
	// Wakes answers whether a relay here tells the session about its mail (mailwake.Wakes). The
	// sender hears the answer, so mail no session will be told about is never left unsaid.
	Wakes  func(session string) bool
	Now    func() time.Time
	Logger *slog.Logger
}

// toldWithin is how long delivery waits for the waker to mark a session it has not marked yet:
// the waker looks every two seconds.
const toldWithin = 3 * time.Second

// DefaultOptions follows the agent-mail scripts: AGENT_MAIL_HOME or ~/.agent-mail, and the
// switch under XDG_CONFIG_HOME or ~/.config.
func DefaultOptions(ownerLogin func() (string, error), logger *slog.Logger) Options {
	home, _ := os.UserHomeDir()
	root := os.Getenv("AGENT_MAIL_HOME")
	if root == "" {
		root = filepath.Join(home, ".agent-mail")
	}
	config := os.Getenv("XDG_CONFIG_HOME")
	if config == "" {
		config = filepath.Join(home, ".config")
	}
	return Options{
		Root:       root,
		OffFlag:    filepath.Join(config, "whistle", "agent-mail-off"),
		OwnerLogin: ownerLogin,
		Wakes:      func(session string) bool { return mailwake.Wakes(root, session, time.Now()) },
		Now:        time.Now,
		Logger:     logger,
	}
}

// FolderForAgents answers the mail folder a session started by the relay should
// be allowed to use, or "" when agent-mail is not installed here or is turned
// off. Antigravity CLI runs commands in a sandbox that may not change files
// outside its project, so reading mail (which deletes what it read) would step
// out of the sandbox and ask the person every time; started with this folder
// added, it asks nothing.
func FolderForAgents() string {
	options := DefaultOptions(nil, nil)
	if _, err := os.Stat(options.OffFlag); err == nil {
		return ""
	}
	if info, err := os.Stat(filepath.Join(options.Root, "bin")); err != nil || !info.IsDir() {
		return ""
	}
	return options.Root
}

// Handler serves POST /mail, and GET /mail/names: the sessions this computer's relays tell about
// mail, so a sender on another computer picks a name that exists.
type Handler struct {
	opts Options

	mu          sync.Mutex
	owner       string
	ownerAt     time.Time
	windowStart time.Time
	windowCount int
}

func New(opts Options) *Handler {
	if opts.Now == nil {
		opts.Now = time.Now
	}
	if opts.Logger == nil {
		opts.Logger = slog.Default()
	}
	return &Handler{opts: opts}
}

// Message is the request body.
type Message struct {
	To      string `json:"to"`
	From    string `json:"from"`
	Subject string `json:"subject"`
	Body    string `json:"body"`
}

// NamesPath is where the sessions are listed.
const NamesPath = "/mail/names"

func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path == NamesPath {
		if r.Method != http.MethodGet {
			reply(w, http.StatusMethodNotAllowed, "the names are read with GET")
			return
		}
		if _, ok := h.admit(w, r); !ok {
			return
		}
		replyWith(w, http.StatusOK, "the sessions this computer's relays tell about mail", map[string]any{"names": h.names()})
		return
	}
	if r.Method != http.MethodPost {
		reply(w, http.StatusMethodNotAllowed, "mail is sent with POST")
		return
	}
	sender, ok := h.admit(w, r)
	if !ok {
		return
	}
	if !h.allow() {
		reply(w, http.StatusTooManyRequests, "too many messages this minute; try again shortly")
		return
	}

	r.Body = http.MaxBytesReader(w, r.Body, MaxRequestBytes)
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	var msg Message
	if err := decoder.Decode(&msg); err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			reply(w, http.StatusRequestEntityTooLarge, "the message is too long; mail carries short summaries")
			return
		}
		reply(w, http.StatusBadRequest, "the message is not valid JSON with to, from, subject and body")
		return
	}
	msg.normalize()
	if problem := msg.check(); problem != "" {
		reply(w, http.StatusBadRequest, problem)
		return
	}
	if secret.MatchString(msg.Body) || secret.MatchString(msg.Subject) {
		reply(w, http.StatusUnprocessableEntity, "the message looks like it holds a secret (a key, token or pairing link); mail carries summaries and file paths only")
		return
	}
	path, err := h.deliver(msg, sender)
	if err != nil {
		h.opts.Logger.Warn("agent-mail could not deliver", "to", msg.To, "error", err)
		reply(w, http.StatusInternalServerError, "the message could not be written to the inbox")
		return
	}
	h.opts.Logger.Info("agent-mail delivered", "to", msg.To, "from", msg.From, "file", filepath.Base(path))
	if h.opts.Wakes == nil {
		reply(w, http.StatusCreated, "delivered to "+msg.To)
		return
	}
	told := h.told(r.Context(), mailwake.Folder(msg.To))
	if !told {
		h.opts.Logger.Info("agent-mail delivered to a session no relay here tells; the sender is told so", "to", msg.To)
	}
	replyWith(w, http.StatusCreated, deliveredSays(msg.To, told), map[string]any{"told": told})
}

// admit lets in only the owner's own devices, through Tailscale, while agent-mail is set up and on
// here, and answers the sender's account. It has replied when it refuses.
func (h *Handler) admit(w http.ResponseWriter, r *http.Request) (string, bool) {
	sender := strings.TrimSpace(r.Header.Get("Tailscale-User-Login"))
	if sender == "" {
		reply(w, http.StatusForbidden, "mail is accepted only through Tailscale, from your own devices")
		return "", false
	}
	owner, err := h.ownerLogin(false)
	if err != nil {
		h.opts.Logger.Warn("agent-mail cannot tell who owns this computer", "error", err)
		reply(w, http.StatusServiceUnavailable, "this computer cannot check the sender: Tailscale is not running or signed in")
		return "", false
	}
	if !strings.EqualFold(sender, owner) {
		// The owner may have signed in again as someone else: look once more before refusing.
		if owner, err = h.ownerLogin(true); err != nil || !strings.EqualFold(sender, owner) {
			reply(w, http.StatusForbidden, "mail is accepted only from devices of this computer's own Tailscale account")
			return "", false
		}
	}
	if _, err := os.Stat(h.opts.OffFlag); err == nil {
		reply(w, http.StatusForbidden, "agent-mail is off on this computer (whistle mail on turns it on)")
		return "", false
	}
	if info, err := os.Stat(filepath.Join(h.opts.Root, "bin")); err != nil || !info.IsDir() {
		reply(w, http.StatusNotFound, "agent-mail is not set up on this computer (the Whistle install line sets it up)")
		return "", false
	}
	return sender, true
}

// names lists the sessions this computer's relays tell, never nil, so the answer is a list.
func (h *Handler) names() []mailwake.Named {
	names := mailwake.Names(h.opts.Root, h.opts.Now())
	if names == nil {
		names = []mailwake.Named{}
	}
	return names
}

// told waits a moment for a relay here to mark the session, as it does for a mail folder that
// is new, and answers whether one did.
func (h *Handler) told(ctx context.Context, session string) bool {
	deadline := time.Now().Add(toldWithin)
	for {
		if h.opts.Wakes(session) {
			return true
		}
		if time.Now().After(deadline) {
			return false
		}
		select {
		case <-ctx.Done():
			return h.opts.Wakes(session)
		case <-time.After(250 * time.Millisecond):
		}
	}
}

// deliveredSays is what the sender reads.
func deliveredSays(to string, told bool) string {
	if told {
		return "delivered to " + to + "; it is told as soon as it waits at an empty prompt"
	}
	return "delivered to " + to + ", but no single session on this computer has that address (none has it, or more than one does: a name is the one a tab shows in Herdr and the Whistle app, and an address is <workspace>/<name>, the workspace being the Herdr session it runs in), so none is told; it is read only if a session called " + to + " checks its mail"
}

func (h *Handler) ownerLogin(refresh bool) (string, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	now := h.opts.Now()
	if !refresh && h.owner != "" && now.Sub(h.ownerAt) < ownerTTL {
		return h.owner, nil
	}
	if refresh && h.owner != "" && now.Sub(h.ownerAt) < 30*time.Second {
		return h.owner, nil
	}
	if h.opts.OwnerLogin == nil {
		return "", errors.New("no owner lookup")
	}
	login, err := h.opts.OwnerLogin()
	if err != nil {
		return "", err
	}
	h.owner, h.ownerAt = login, now
	return login, nil
}

func (h *Handler) allow() bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	now := h.opts.Now()
	if now.Sub(h.windowStart) >= time.Minute {
		h.windowStart, h.windowCount = now, 0
	}
	if h.windowCount >= PerMinute {
		return false
	}
	h.windowCount++
	return true
}

// normalize writes the addresses as agent-mail does: a tab's words joined by dashes, so mail sent
// to "mn cli" reaches the session in the tab "mn cli", whose mail name is mn-cli, and mail sent to
// "midnightDev/mn cli" the one of that name in the workspace midnightDev.
func (m *Message) normalize() {
	m.To = normalAddress(m.To)
	if from, machine, remote := strings.Cut(m.From, "@"); remote {
		m.From = normalAddress(from) + "@" + machine
	}
}

// normalAddress writes each part of an address as its mail name, or leaves it as it is when a part
// can be none, for check to refuse.
func normalAddress(address string) string {
	workspace, name, qualified := strings.Cut(address, "/")
	if !qualified {
		if mail := mailwake.MailName(address); mail != "" {
			return mail
		}
		return address
	}
	ws, n := mailwake.MailName(workspace), mailwake.MailName(name)
	if ws == "" || n == "" {
		return address
	}
	return ws + "/" + n
}

func (m Message) check() string {
	if !validAddress(m.To) {
		return "to must be a session's address, <workspace>/<name>, or its name: each up to 64 characters, without /, \\, .., @, -- or control characters, not starting with . or -"
	}
	from, machine, remote := strings.Cut(m.From, "@")
	if !validAddress(from) || remote && !machineName.MatchString(machine) {
		return "from must be <address>@<machine>, the sender's session and its Tailscale name"
	}
	if !remote {
		return "from must name the sending machine: <session>@<machine>"
	}
	if len(m.Subject) > maxSubject || strings.ContainsFunc(m.Subject, unicode.IsControl) {
		return "subject must be one line of up to 200 characters"
	}
	if strings.TrimSpace(m.Body) == "" {
		return "the message has no body"
	}
	return ""
}

// validAddress answers whether address is a session's address, or its name, as it is: each part a
// mail name as MailName makes it. One rule for the relay and the scripts, so no folder is made that
// no session is told about.
func validAddress(address string) bool {
	_, _, ok := mailwake.ParseAddress(address)
	return ok
}

// deliver writes the message into the session's inbox: a private folder and file, written to a
// temporary name and renamed, so a watching session never reads half a message.
func (h *Handler) deliver(msg Message, sender string) (string, error) {
	folder := mailwake.Folder(msg.To)
	if folder == "" {
		return "", errors.New("not an address: " + msg.To)
	}
	inbox := filepath.Join(h.opts.Root, folder, "inbox")
	if err := os.MkdirAll(inbox, 0o700); err != nil {
		return "", err
	}
	for _, dir := range []string{h.opts.Root, filepath.Join(h.opts.Root, folder), inbox} {
		if err := os.Chmod(dir, 0o700); err != nil {
			return "", err
		}
	}
	now := h.opts.Now().UTC()
	suffix := make([]byte, 3)
	if _, err := rand.Read(suffix); err != nil {
		return "", err
	}
	// The sender's address as a file name holds no "/": its folder form.
	name := fmt.Sprintf("%s-%s-from-%s.md", now.Format("2006-01-02T150405Z"), hex.EncodeToString(suffix), strings.ReplaceAll(msg.From, "/", mailwake.FolderSeparator))
	content := fmt.Sprintf("---\nfrom: %s\nto: %s\nsubject: %s\nsent: %s\nreply-to: %s\nsender-account: %s (checked by Tailscale)\n---\n\n%s\n",
		msg.From, msg.To, msg.Subject, now.Format(time.RFC3339), msg.From, sender, strings.TrimRight(msg.Body, "\n"))
	tmp, err := os.CreateTemp(inbox, ".tmp-*")
	if err != nil {
		return "", err
	}
	defer os.Remove(tmp.Name())
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return "", err
	}
	if _, err := tmp.WriteString(content); err != nil {
		tmp.Close()
		return "", err
	}
	if err := tmp.Close(); err != nil {
		return "", err
	}
	path := filepath.Join(inbox, name)
	if err := os.Rename(tmp.Name(), path); err != nil {
		return "", err
	}
	return path, nil
}

func reply(w http.ResponseWriter, code int, message string) {
	replyWith(w, code, message, nil)
}

func replyWith(w http.ResponseWriter, code int, message string, extra map[string]any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(code)
	body := map[string]any{"ok": code < 300, "message": message}
	for key, value := range extra {
		body[key] = value
	}
	_ = json.NewEncoder(w).Encode(body)
}
