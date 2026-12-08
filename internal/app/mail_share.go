package app

import (
	"fmt"
	"strings"
	"time"

	"github.com/0cv/herdr-mobile-relay/internal/agentmail"
	"github.com/0cv/herdr-mobile-relay/internal/mailpick"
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

// handleMailShare sends what the session in from_pane_id said (text) to the session in pane_id,
// from the owner, saying what they want done with it (kind) and their note.
func (s *Server) handleMailShare(client *transport.ClientConn, inbound protocol.Inbound, msg map[string]any) {
	fail := func(why string) {
		s.sendAuditedCommandResult(client, msg, inbound.RequestID, "mail_share", false, "failed", why, inbound.PaneID, nil)
	}
	if s.mailWake == nil {
		fail("agent-mail is not available")
		return
	}
	to := s.mailWake.Address(inbound.PaneID)
	if to == "" {
		fail("that session has no address of its own; rename it, or one that shares its name")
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
	mail := agentmail.DefaultOptions(nil, s.logger)
	if err := mailpick.WriteMail(mail.Root, to, PhoneSender, replyTo, subject, body, time.Now()); err != nil {
		fail("could not write it into the inbox: " + err.Error())
		return
	}
	s.sendAuditedCommandResult(client, msg, inbound.RequestID, "mail_share", true, "completed", "", inbound.PaneID, map[string]any{"message": "Sent to " + to + "."})
}
