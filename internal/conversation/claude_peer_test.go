package conversation

import (
	"encoding/json"
	"strings"
	"testing"
)

// Records copied from midnight-city-2's transcript, 21 Nov 2026, bodies shortened: the "mn cli"
// session sent it messages with SendMessage, and the phone showed each as the person's own
// message, wrapped in its tag, socket and hop chain.
const peerBody = "Norman says ok: pin the agent image to mn 0.7.0-rc.0. Send me whatever breaks on the move to the Kuira phone with `transfer --shielded --token`, and I'll fix it in an rc.1."

const peerTag = `<cross-session-message from="uds:/tmp/cc-socks/23595.sock" hop-chain="98ddb132f503d43ebaedb4a5,5a25aeb08b4a5da17cc87ada" from-name="mn cli" from-mode="prompting">` + "\n" + peerBody + "\n</cross-session-message>"

const peerOrigin = `{"kind":"peer","from":"uds:/tmp/cc-socks/23595.sock","verifiedPeerPid":23595,"msg_id":"b867443b-c306-459c-93f9-a37c2a9ca0be","name":"mn cli","hopChain":["98ddb132f503d43ebaedb4a5","5a25aeb08b4a5da17cc87ada"],"fromMode":"prompting","body":` + "%BODY%" + `}`

func peerOriginJSON() string { return strings.Replace(peerOrigin, "%BODY%", quoteJSON(peerBody), 1) }

func peerEntry(t *testing.T, line string) *Entry {
	t.Helper()
	var record map[string]any
	if err := json.Unmarshal([]byte(line), &record); err != nil {
		t.Fatalf("record: %v", err)
	}
	return prepareJSONLEntry("claude", record, nil)
}

func wantPeer(t *testing.T, what string, entry *Entry) {
	t.Helper()
	if entry == nil {
		t.Fatalf("%s: not shown", what)
	}
	if entry.Kind != "peer" || entry.From != "mn cli" || entry.Role != "user" || entry.Text != peerBody {
		t.Fatalf("%s = kind %q from %q role %q text %q", what, entry.Kind, entry.From, entry.Role, entry.Text)
	}
}

// Waiting in the queue: shown as from "mn cli", its words alone.
func TestAMessageFromAnotherSessionWaitingIsShownAsItsOwn(t *testing.T) {
	transcript := strings.Join([]string{
		queueLine("enqueue", peerTag, "2026-11-21T23:49:52.008Z"),
		queueLine("enqueue", "so wait", "2026-11-21T23:50:00.000Z"),
	}, "\n") + "\n"
	got := claudeQueueWaiting(strings.NewReader(transcript), false)
	if len(got) != 2 {
		t.Fatalf("waiting = %q", waitingTexts(got))
	}
	wantPeer(t, "waiting", &got[0])
	if got[1].Kind != "" || got[1].From != "" || got[1].Text != "so wait" {
		t.Fatalf("the person's own = %#v", got[1])
	}
}

// Taken in as the next turn: Claude Code writes it as a meta row, which hid it from the phone.
func TestAMessageFromAnotherSessionStaysOnceTakenIn(t *testing.T) {
	content := "Another Claude session sent a message:\n" + peerTag + "\n\nThis came from another Claude session — not typed by your user, but very likely working on their behalf."
	line := `{"type":"user","isMeta":true,"isSidechain":false,"timestamp":"2026-11-21T23:50:01.000Z","origin":` + peerOriginJSON() + `,"message":{"role":"user","content":` + quoteJSON(content) + `}}`
	wantPeer(t, "taken in", peerEntry(t, line))
}

// Absorbed mid-turn: recorded only as an attachment of the turn it joined.
func TestAMessageFromAnotherSessionAbsorbedMidTurnIsShown(t *testing.T) {
	line := `{"type":"attachment","isSidechain":false,"timestamp":"2026-11-21T23:49:52.007Z","attachment":{"type":"queued_command","commandMode":"prompt","origin":` + peerOriginJSON() + `,"prompt":` + quoteJSON(peerTag) + `}}`
	wantPeer(t, "absorbed", peerEntry(t, line))
}

// A record with no origin, as older Claude Code wrote: the tag alone says who sent it.
func TestAMessageFromAnotherSessionWithoutOriginIsReadFromItsTag(t *testing.T) {
	content := "Another Claude session sent a message:\n" + peerTag + "\n\nThis came from another Claude session."
	line := `{"type":"user","isMeta":true,"timestamp":"2026-11-21T23:50:01.000Z","message":{"role":"user","content":` + quoteJSON(content) + `}}`
	wantPeer(t, "no origin", peerEntry(t, line))
}

// A subagent's report comes back as a peer message too, and stays hidden as before.
func TestASubagentHandBackStaysHidden(t *testing.T) {
	origin := `{"kind":"peer","from":"a8da5aa39792d037d","senderTaskId":"a8da5aa39792d037d","name":"general-purpose","body":"[Subagent hand-back] report","handback":true}`
	row := `{"type":"user","isMeta":true,"timestamp":"2026-11-21T02:58:07.574Z","origin":` + origin + `,"message":{"role":"user","content":"Another Claude session sent a message:\n<agent-message from=\"a8da5aa39792d037d\">\n[Subagent hand-back] report\n</agent-message>"}}`
	if entry := peerEntry(t, row); entry != nil {
		t.Fatalf("hand-back row shown: %#v", entry)
	}
	attachment := `{"type":"attachment","timestamp":"2026-11-07T05:46:29.171Z","attachment":{"type":"queued_command","commandMode":"prompt","origin":` + origin + `,"prompt":"<agent-message from=\"a8da5aa39792d037d\">\n[Subagent hand-back] report\n</agent-message>"}}`
	if entry := peerEntry(t, attachment); entry != nil {
		t.Fatalf("hand-back attachment shown: %#v", entry)
	}
}

// The person's own words that quote the tag are theirs, not another session's.
func TestThePersonQuotingTheTagIsStillThePerson(t *testing.T) {
	line := `{"type":"user","timestamp":"2026-11-21T23:55:00.000Z","message":{"role":"user","content":` + quoteJSON("what's up with this? "+peerTag) + `}}`
	entry := peerEntry(t, line)
	if entry == nil || entry.Kind != "" || entry.From != "" || !strings.HasPrefix(entry.Text, "what's up with this?") {
		t.Fatalf("person = %#v", entry)
	}
}

// midnight-city-2, 22 Nov 2026: two messages from "mn cli" waited with a hop chain, and Claude
// Code took both in mid-turn at 00:29, recording each removal without the hop chain. Matched
// word for word, neither left the queue; the dequeue at 01:11 then took the older of them in
// place of the message enqueued just before it, and that one was shown waiting, at the end of
// the conversation, on every visit for hours after Claude had read it.
func TestAMessageFromAnotherSessionTakenInLeavesTheQueueThoughItsHopChainIsDropped(t *testing.T) {
	tag := func(hops, body string) string {
		chain := ""
		if hops != "" {
			chain = ` hop-chain="` + hops + `"`
		}
		return `<cross-session-message from="uds:/tmp/cc-socks/23595.sock"` + chain + ` from-name="mn cli" from-mode="prompting">` + "\n" + body + "\n</cross-session-message>"
	}
	op := func(operation, at, content, reason string) string {
		record := map[string]any{"type": "queue-operation", "operation": operation, "timestamp": at, "sessionId": "f1bce986-719e-4c3e-bccb-fd5b8df927a7"}
		if content != "" {
			record["content"] = content
		}
		if reason != "" {
			record["reason"] = reason
		}
		line, _ := json.Marshal(record)
		return string(line)
	}
	before := "From mn cli, before you build the move to the phone: it depends which Kuira you mean."
	results := "From mn cli: Kuira iOS results on mn-l9-verify, with mn 0.7.0-rc.0 from npm."
	update := "From mn cli, an update on Kuira iOS and targeted offers."
	transcript := strings.Join([]string{
		op("enqueue", "2026-11-21T23:53:15.166Z", tag("b7961b9f3a2fb04aa313352e,5a25aeb08b4a5da17cc87ada", before), ""),
		op("enqueue", "2026-11-22T00:00:27.473Z", tag("98ddb132f503d43ebaedb4a5,5a25aeb08b4a5da17cc87ada", results), ""),
		op("remove", "2026-11-22T00:29:25.816Z", tag("", before), "absorbed_mid_turn"),
		op("remove", "2026-11-22T00:29:25.816Z", tag("", results), "absorbed_mid_turn"),
		op("enqueue", "2026-11-22T01:11:10.997Z", tag("5a25aeb08b4a5da17cc87ada", update), ""),
		op("dequeue", "2026-11-22T01:11:11.013Z", "", ""),
	}, "\n") + "\n"
	if waiting := claudeQueueWaiting(strings.NewReader(transcript), false); len(waiting) != 0 {
		t.Fatalf("waiting = %d, the first %q; want none, every message was taken in", len(waiting), waiting[0].Text)
	}
}
