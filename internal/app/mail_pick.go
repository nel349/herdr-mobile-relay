package app

import (
	"context"
	"strings"
	"time"

	"github.com/0cv/herdr-mobile-relay/internal/agentmail"
	"github.com/0cv/herdr-mobile-relay/internal/mailpick"
	"github.com/0cv/herdr-mobile-relay/internal/mailwake"
	"github.com/0cv/herdr-mobile-relay/internal/protocol"
	"github.com/0cv/herdr-mobile-relay/internal/push"
	"github.com/0cv/herdr-mobile-relay/internal/transport"
)

// MailPickCapability tells the phone this relay shows agent-mail picks (mail_picks) and takes
// the owner's answer (mail_pick).
const MailPickCapability = "mail_pick"

// newMailPicker shows on the phone the agent-mail that waits for the owner to pick its session,
// and delivers it once they do (mailpick).
func (s *Server) newMailPicker() *mailpick.Picker {
	mail := agentmail.DefaultOptions(nil, s.logger)
	return mailpick.New(mailpick.Options{
		Root:     mail.Root,
		Instance: s.cfg.InstanceID,
		Wakes:    mail.Wakes,
		Changed: func(picks []mailpick.Pick) {
			s.hub.Broadcast(mailPicksMessage(picks))
		},
		Arrived: s.notifyMailPick,
		// Set before either runs (Run): the sender's session, so the phone shows the pick there.
		Sender: func(address string) string {
			if s.mailWake == nil {
				return ""
			}
			return s.mailWake.Pane(address)
		},
		Logger: s.logger,
	})
}

func mailPicksMessage(picks []mailpick.Pick) map[string]any {
	if picks == nil {
		picks = []mailpick.Pick{}
	}
	return map[string]any{"type": "mail_picks", "picks": picks}
}

// MailPickPane is the target a pick's notification carries, so tapping it opens the picker.
const MailPickPane = "mail-pick-"

// notifyMailPick tells the owner's phone that a message waits for a pick, as a session that needs
// them would.
func (s *Server) notifyMailPick(pick mailpick.Pick) {
	if s.apnsM == nil || !s.apnsM.GatewayConfigured() {
		return
	}
	_, name, _ := mailwake.ParseAddress(strings.SplitN(pick.From, "@", 2)[0])
	if name == "" {
		name = pick.From
	}
	go s.apnsM.SendTransition(context.Background(), push.APNSTransitionEvent{
		PaneID:      MailPickPane + pick.ID,
		SessionName: name,
		Hostname:    s.hostname,
		Kind:        "question",
		Title:       name + " wants to send a message",
		Body:        "Pick the session it goes to.",
	})
}

// handleMailPick delivers a waiting message to the session the owner picked (choice), or, with
// kind "cancel", sends nothing.
func (s *Server) handleMailPick(client *transport.ClientConn, inbound protocol.Inbound, msg map[string]any) {
	if s.mailPicker == nil {
		s.sendAuditedCommandResult(client, msg, inbound.RequestID, "mail_pick", false, "failed", "agent-mail picks are not available", "", nil)
		return
	}
	choice := strings.TrimSpace(inbound.Choice)
	if inbound.Kind == "cancel" {
		choice = ""
	} else if choice == "" {
		s.sendAuditedCommandResult(client, msg, inbound.RequestID, "mail_pick", false, "failed", "pick a session, or cancel", "", nil)
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	said, err := s.mailPicker.Answer(ctx, inbound.EventID, choice)
	if err != nil {
		s.sendAuditedCommandResult(client, msg, inbound.RequestID, "mail_pick", false, "failed", err.Error(), "", nil)
		return
	}
	s.sendAuditedCommandResult(client, msg, inbound.RequestID, "mail_pick", true, "completed", "", "", map[string]any{"message": said})
}
