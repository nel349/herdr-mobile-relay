package app

import (
	"context"
	"log/slog"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/0cv/herdr-mobile-relay/internal/herdr"
	"github.com/0cv/herdr-mobile-relay/internal/mailwake"
)

// The agent-mail waker tells sessions in this relay's own Herdr session, and also the sessions of
// the computer's other Herdr sessions that have no relay of their own: someone who keeps a second
// Herdr session should never find its sessions deaf to mail (6 Dec 2026: build-club-1, in the
// Herdr session midnightDev, was never told). otherHerdr reaches those.

// otherPanePrefix marks a pane of another Herdr session in the waker's pane ids:
// "herdr-session|<socket>|<pane>". Pane ids repeat across Herdr sessions (each has a w1:p1).
const otherPanePrefix = "herdr-session|"

const (
	// otherSessionsEvery is how often the list of Herdr sessions is read again.
	otherSessionsEvery = 30 * time.Second
	// otherCallTimeout bounds each call to another Herdr session, so one that hangs never holds
	// up the waker.
	otherCallTimeout = 3 * time.Second
)

type otherHerdr struct {
	own    string
	lister *herdr.Client
	dial   func(socket string) *herdr.Client
	logger *slog.Logger

	mu       sync.Mutex
	sessions []herdr.Session
	// ownName is the name of the relay's own Herdr session, from the same list.
	ownName  string
	listedAt time.Time
	clients  map[string]*herdr.Client
}

func newOtherHerdr(bin, own string, logger *slog.Logger) *otherHerdr {
	return &otherHerdr{
		own:     own,
		lister:  herdr.NewClient(bin, own),
		dial:    func(socket string) *herdr.Client { return herdr.NewClient(bin, socket) },
		logger:  logger,
		clients: map[string]*herdr.Client{},
	}
}

// agents lists the agent sessions of the other running Herdr sessions this relay covers, except
// those another relay lists (ListedElsewhere).
func (o *otherHerdr) agents(ctx context.Context, covers func(socket string) bool, listed map[string]bool) []mailwake.Agent {
	var agents []mailwake.Agent
	for _, session := range o.running(ctx) {
		if !covers(session.SocketPath) {
			continue
		}
		client := o.client(session.SocketPath)
		callCtx, cancel := context.WithTimeout(ctx, otherCallTimeout)
		panes, err := client.PaneList(callCtx)
		var tabs []herdr.Tab
		if err == nil {
			tabs, err = client.TabList(callCtx)
		}
		cancel()
		if err != nil {
			o.logger.Debug("agent-mail could not list another Herdr session's panes", "herdr_session", session.Name, "error", err)
			continue
		}
		for _, agent := range otherAgents(session.SocketPath, mailwake.WorkspaceName(session.Name), panes, tabs) {
			if !mailwake.Lists(listed, agent) {
				agents = append(agents, agent)
			}
		}
	}
	return agents
}

// otherAgents makes the waker's sessions of one Herdr session's panes: each pane with an agent,
// named by its tab, as whoami names it there, in the workspace of that Herdr session.
func otherAgents(socket, workspace string, panes []herdr.Pane, tabs []herdr.Tab) []mailwake.Agent {
	labels := make(map[string]string, len(tabs))
	for _, tab := range tabs {
		labels[tab.ID] = tab.Label
	}
	var agents []mailwake.Agent
	for _, pane := range panes {
		if strings.TrimSpace(pane.Agent) == "" {
			continue
		}
		tab := labels[pane.TabID]
		if tab == "" {
			tab = pane.TabLabel
		}
		name := tab
		if name == "" {
			name = pane.Name
		}
		folder := ""
		if pane.Cwd != "" {
			folder = filepath.Base(pane.Cwd)
		}
		agents = append(agents, mailwake.Agent{
			PaneID:    otherPanePrefix + socket + "|" + pane.ID,
			Kind:      pane.Agent,
			Name:      name,
			Tab:       tab,
			Folder:    folder,
			Workspace: workspace,
			Also:      []string{pane.Name},
			Status:    pane.Status,
		})
	}
	return agents
}

// otherPane answers the socket and pane of a pane id otherAgents made.
func otherPane(id string) (socket, pane string, ok bool) {
	rest, found := strings.CutPrefix(id, otherPanePrefix)
	if !found {
		return "", "", false
	}
	cut := strings.LastIndex(rest, "|")
	if cut <= 0 || cut == len(rest)-1 {
		return "", "", false
	}
	return rest[:cut], rest[cut+1:], true
}

func (o *otherHerdr) screen(ctx context.Context, socket, pane string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, otherCallTimeout)
	defer cancel()
	read, err := o.client(socket).ReadPaneVisible(ctx, pane, 80, "ansi")
	return string(read.Content), err
}

func (o *otherHerdr) prompt(ctx context.Context, socket, pane, text string) error {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	return o.client(socket).Prompt(ctx, pane, text)
}

// running answers the other running Herdr sessions, read again every otherSessionsEvery.
func (o *otherHerdr) running(ctx context.Context) []herdr.Session {
	o.mu.Lock()
	fresh := !o.listedAt.IsZero() && time.Since(o.listedAt) < otherSessionsEvery
	sessions := o.sessions
	o.mu.Unlock()
	if fresh {
		return sessions
	}
	callCtx, cancel := context.WithTimeout(ctx, otherCallTimeout)
	listed, err := o.lister.SessionList(callCtx)
	cancel()
	if err != nil {
		o.logger.Debug("agent-mail could not list the Herdr sessions", "error", err)
		listed = nil
	}
	sessions = sessions[:0:0]
	ownName := ""
	for _, session := range listed {
		if session.SocketPath != "" && filepath.Clean(session.SocketPath) == filepath.Clean(o.own) {
			ownName = session.Name
			continue
		}
		if session.Running && session.SocketPath != "" {
			sessions = append(sessions, session)
		}
	}
	o.mu.Lock()
	if err == nil {
		o.ownName = ownName
	}
	o.sessions, o.listedAt = sessions, time.Now()
	for socket, client := range o.clients {
		if !listedSocket(sessions, socket) {
			_ = client.Close()
			delete(o.clients, socket)
		}
	}
	o.mu.Unlock()
	return sessions
}

// workspace answers the workspace of the relay's own sessions: its Herdr session's name, as an
// address writes it, or "" while Herdr has not said it (a Herdr from before session list).
func (o *otherHerdr) workspace(ctx context.Context) string {
	o.running(ctx)
	o.mu.Lock()
	defer o.mu.Unlock()
	return mailwake.WorkspaceName(o.ownName)
}

func listedSocket(sessions []herdr.Session, socket string) bool {
	for _, session := range sessions {
		if session.SocketPath == socket {
			return true
		}
	}
	return false
}

func (o *otherHerdr) client(socket string) *herdr.Client {
	o.mu.Lock()
	defer o.mu.Unlock()
	client := o.clients[socket]
	if client == nil {
		client = o.dial(socket)
		o.clients[socket] = client
	}
	return client
}
