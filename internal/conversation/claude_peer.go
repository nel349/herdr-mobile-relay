package conversation

import (
	"regexp"
	"strings"
)

// peerKind marks a message another Claude session sent this one (SendMessage across sessions).
// Claude Code hands it to the session as a turn of input, wrapped in a <cross-session-message>
// tag with the sender's socket, hop chain and name; the phone shows it as from that session, in
// its own words, never as the person's.
const peerKind = "peer"

const crossSessionTag = "<cross-session-message"

// crossSessionMessage is the tag and its words. Claude Code writes the words between a newline
// after the opening tag and one before the closing tag.
var (
	crossSessionMessage = regexp.MustCompile(`(?s)<cross-session-message\b([^>]*)>\n?(.*?)\n?</cross-session-message>`)
	crossSessionName    = regexp.MustCompile(`\bfrom-name="([^"]*)"`)
)

type claudePeerMessage struct {
	from string
	text string
}

// claudePeerFromTag reads a message from its tag, where text begins with it: a message waiting
// in the queue is the tag alone. Only the start counts, so the person quoting a tag is the person.
func claudePeerFromTag(text string) (claudePeerMessage, bool) {
	trimmed := strings.TrimSpace(text)
	trimmed = strings.TrimSpace(strings.TrimPrefix(trimmed, "Another Claude session sent a message:"))
	if !strings.HasPrefix(trimmed, crossSessionTag) {
		return claudePeerMessage{}, false
	}
	match := crossSessionMessage.FindStringSubmatch(trimmed)
	if match == nil || strings.TrimSpace(match[2]) == "" {
		return claudePeerMessage{}, false
	}
	name := ""
	if attribute := crossSessionName.FindStringSubmatch(match[1]); attribute != nil {
		name = attribute[1]
	}
	return claudePeerMessage{from: name, text: strings.TrimSpace(match[2])}, true
}

// claudePeer is the message another session sent, as Claude Code records it once the session
// takes it in: a meta row of the next turn, or an attachment of the turn it joined mid-way. The
// record's origin names the sender and holds the words; a record without one is read from its
// tag. A subagent's report arrives the same way, marked as a hand-back in an <agent-message>
// tag, and is not another session's message.
func claudePeer(record map[string]any) (claudePeerMessage, bool) {
	if record["isSidechain"] == true {
		return claudePeerMessage{}, false
	}
	var said string
	var origin map[string]any
	switch stringValue(record["type"]) {
	case "user":
		message, ok := record["message"].(map[string]any)
		if !ok {
			return claudePeerMessage{}, false
		}
		said, _ = message["content"].(string)
		origin, _ = record["origin"].(map[string]any)
	case "attachment":
		attachment, ok := record["attachment"].(map[string]any)
		if !ok || stringValue(attachment["type"]) != "queued_command" {
			return claudePeerMessage{}, false
		}
		said, _ = attachment["prompt"].(string)
		origin, _ = attachment["origin"].(map[string]any)
	default:
		return claudePeerMessage{}, false
	}
	tagged, ok := claudePeerFromTag(said)
	if !ok {
		return claudePeerMessage{}, false
	}
	if origin == nil {
		return tagged, true
	}
	if stringValue(origin["kind"]) != "peer" || origin["handback"] == true {
		return claudePeerMessage{}, false
	}
	if name := strings.TrimSpace(stringValue(origin["name"])); name != "" {
		tagged.from = name
	}
	if body := strings.TrimSpace(stringValue(origin["body"])); body != "" {
		tagged.text = body
	}
	return tagged, true
}

func claudeFamily(agent string) bool {
	switch normalizedAgent(agent) {
	case "claude", "claudecode", "qoder", "qodercli":
		return true
	}
	return false
}

// crossSessionOpening is the opening tag of a message from another session, at the start of a
// queued item, and crossSessionHops the hop chain inside it.
var (
	crossSessionOpening = regexp.MustCompile(`^<cross-session-message\b[^>]*>`)
	crossSessionHops    = regexp.MustCompile(`\s+hop-chain="[^"]*"`)
)

// claudeQueueKey is what tells one queued item from another. Claude Code records a message from
// another session without its hop chain when it takes the message in, so the chain is no part
// of it; everything else, the sender and the words among them, has to agree.
func claudeQueueKey(content string) string {
	opening := crossSessionOpening.FindString(content)
	if opening == "" {
		return content
	}
	return crossSessionHops.ReplaceAllString(opening, "") + content[len(opening):]
}
