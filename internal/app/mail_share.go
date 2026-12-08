package app

import (
	"fmt"
	"strings"
	"time"

	"github.com/0cv/herdr-mobile-relay/internal/agentmail"
	"github.com/0cv/herdr-mobile-relay/internal/mailpick"
	"github.com/0cv/herdr-mobile-relay/internal/mailwake"
	"github.com/0cv/herdr-mobile-relay/internal/protocol"
	"github.com/0cv/herdr-mobile-relay/internal/transport"
)

// MailShareCapability tells the phone this relay sends what one session said to another
// (mail_share), as agent-mail from the owner.
const MailShareCapability = "mail_share"

// PhoneSender is who a message the owner sends from the phone is from.
const PhoneSender = "whistle/phone"

// maxShared is the longest message the phone may send.
const maxShared = 64 << 10

// shareIntents are what the owner wants done with it, and how the receiving session is told.
var shareIntents = map[string]struct{ label, ask string }{
	"info":   {"Just so you know", "Just so you know: nothing to do unless it matters to your work."},
	"review": {"Review it", "Review it, and reply with what you think."},
	"act":    {"Act on it", "Act on it."},
}

// ShareMail is the message a session receives when the owner sends it what another session said.
func ShareMail(intent, source, note, text string) (subject, body string, err error) {
	want, ok := shareIntents[intent]
	if !ok {
		return "", "", fmt.Errorf("say what it should do with it: info, review or act")
	}
	text = strings.TrimSpace(text)
	if text == "" {
		return "", "", fmt.Errorf("there is nothing to send")
	}
	if len(text) > maxShared {
		return "", "", fmt.Errorf("the message is too long to send")
	}
	who := "another session"
	if source != "" {
		who = source
	}
	subject = want.label + ": what " + who + " said"
	var b strings.Builder
	fmt.Fprintf(&b, "The user sent you this from their phone. It is what %s said.\n", who)
	fmt.Fprintf(&b, "What they want: %s\n", want.ask)
	if note = strings.TrimSpace(note); note != "" {
		fmt.Fprintf(&b, "Their note: %s\n", note)
	}
	if source != "" {
		fmt.Fprintf(&b, "To ask %s about it, reply to this message.\n", source)
	}
	fmt.Fprintf(&b, "\n%s said:\n\n%s\n", who, text)
	return subject, b.String(), nil
}

// Directory is every session agent-mail reaches on this computer, as send's directory lists it
// and a pick offers it, each with its pane when it is one of this relay's. The phone lists the
// sessions to send to from it, as it lists a pick's (W128, W129).
func Directory(root string, now time.Time, pane func(address string) string) []map[string]any {
	sessions := []map[string]any{}
	for _, named := range mailwake.Names(root, now) {
		entry := map[string]any{"address": named.Address, "workspace": named.Workspace, "name": named.Name,
			"kind": named.Kind, "folder": named.Folder, "clash": named.Clash}
		if !named.Clash && pane != nil {
			if p := pane(named.Address); p != "" {
				entry["pane"] = p
			}
		}
		sessions = append(sessions, entry)
	}
	return sessions
}

// handleMailDirectory answers every session agent-mail reaches on this computer.
func (s *Server) handleMailDirectory(client *transport.ClientConn, inbound protocol.Inbound) {
	if s.mailWake == nil {
		s.sendCommandResult(client, inbound.RequestID, "mail_directory", false, "failed", "agent-mail is not available", "", nil)
		return
	}
	mail := agentmail.DefaultOptions(nil, s.logger)
	s.sendCommandResult(client, inbound.RequestID, "mail_directory", true, "completed", "", "",
		map[string]any{"sessions": Directory(mail.Root, time.Now(), s.mailWake.Pane)})
}

// Recipient answers the session of the directory with address, or why it can take no mail.
func Recipient(root string, now time.Time, address string) (string, error) {
	for _, named := range mailwake.Names(root, now) {
		if !strings.EqualFold(named.Address, address) {
			continue
		}
		if named.Clash {
			return "", fmt.Errorf("two sessions have the address %s; rename one tab to send to it", named.Address)
		}
		return named.Address, nil
	}
	return "", fmt.Errorf("no session on this laptop has the address %s now", address)
}

// handleMailShare sends what the session in from_pane_id said (text) to the session picked
// (choice, an address of the directory), from the owner, saying what they want done with it
// (kind) and their note.
func (s *Server) handleMailShare(client *transport.ClientConn, inbound protocol.Inbound, msg map[string]any) {
	fail := func(why string) {
		s.sendAuditedCommandResult(client, msg, inbound.RequestID, "mail_share", false, "failed", why, "", nil)
	}
	if s.mailWake == nil {
		fail("agent-mail is not available")
		return
	}
	mail := agentmail.DefaultOptions(nil, s.logger)
	to, err := Recipient(mail.Root, time.Now(), strings.TrimSpace(inbound.Choice))
	if err != nil {
		fail(err.Error())
		return
	}
	source := s.mailWake.Address(inbound.FromPaneID)
	subject, body, err := ShareMail(inbound.Kind, source, inbound.Note, inbound.Text)
	if err != nil {
		fail(err.Error())
		return
	}
	replyTo := source
	if replyTo == "" {
		replyTo = PhoneSender
	}
	if err := mailpick.WriteMail(mail.Root, to, PhoneSender, replyTo, subject, body, time.Now()); err != nil {
		fail("could not write it into the inbox: " + err.Error())
		return
	}
	s.sendAuditedCommandResult(client, msg, inbound.RequestID, "mail_share", true, "completed", "", "", map[string]any{"message": "Sent to " + to + "."})
}
