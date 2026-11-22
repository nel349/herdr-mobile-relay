package conversation

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"strings"
)

// claudeQueueTailBytes is how much of the end of a transcript is read for the messages waiting
// in Claude Code's queue: they are recent by nature, and a transcript can be hundreds of MB.
const claudeQueueTailBytes = 4 * 1024 * 1024

// claudeWaitingMessages are the messages a person sent while Claude was working that Claude Code
// holds in its queue, from any client: the terminal, the Claude app, or a phone. Claude Code
// records them only as queue operations until it takes one in, as the person's message or as a
// message absorbed mid-turn, both of which the conversation already shows. Until then they are
// shown at the end of the newest page, as the Claude app shows them; once out of the queue they
// leave it, and the live feed, which watches for entries leaving the newest page, looks afresh.
func (b *Browser) claudeWaitingMessages(scope BrowseScope) []Entry {
	scope = normalizeBrowseScope(scope)
	location := b.reader.LocateWithProject(scope.Provider, ProjectContext{CWD: scope.CWD, ForegroundCWD: scope.ForegroundCWD}, scope.SessionID)
	if location.Path == "" {
		return nil
	}
	file, info, err := openContainedConversationFile(location)
	if err != nil {
		return nil
	}
	defer file.Close()
	start := info.Size() - claudeQueueTailBytes
	if start < 0 {
		start = 0
	}
	tail := io.NewSectionReader(file, start, info.Size()-start)
	b.observePhysicalRead(info.Size() - start)
	return claudeQueueWaiting(tail, start > 0)
}

type claudeQueued struct {
	content   string
	timestamp string
}

// claudeQueueWaiting replays the queue operations in a stretch of a transcript and answers the
// person's messages still waiting at its end. A stretch that starts mid-file starts mid-line,
// and that first piece is skipped. Taking from the front of a queue the stretch did not see
// begin may take the wrong one: then a waiting message goes unshown, never a wrong one shown.
func claudeQueueWaiting(stretch io.Reader, startsMidLine bool) []Entry {
	scanner := bufio.NewScanner(stretch)
	scanner.Buffer(make([]byte, 0, 64*1024), claudeQueueTailBytes)
	var queue []claudeQueued
	first := true
	for scanner.Scan() {
		line := scanner.Bytes()
		if first && startsMidLine {
			first = false
			continue
		}
		first = false
		if !bytes.Contains(line, []byte(`"queue-operation"`)) {
			continue
		}
		var record struct {
			Type      string `json:"type"`
			Operation string `json:"operation"`
			Content   string `json:"content"`
			Timestamp string `json:"timestamp"`
		}
		if json.Unmarshal(line, &record) != nil || record.Type != "queue-operation" {
			continue
		}
		switch record.Operation {
		case "enqueue":
			queue = append(queue, claudeQueued{content: record.Content, timestamp: record.Timestamp})
		case "dequeue":
			if len(queue) > 0 {
				queue = queue[1:]
			}
		case "remove":
			for index, item := range queue {
				if claudeQueueKey(item.content) == claudeQueueKey(record.Content) {
					queue = append(queue[:index], queue[index+1:]...)
					break
				}
			}
		case "popAll":
			queue = nil
		}
	}
	entries := make([]Entry, 0, len(queue))
	for _, item := range queue {
		trimmed := strings.TrimSpace(item.content)
		// Subagents' reports and tasks wait in the same queue, and stay hidden.
		if strings.HasPrefix(trimmed, "<agent-message") {
			continue
		}
		digest := sha256.Sum256([]byte("queued\x00" + item.timestamp + "\x00" + item.content))
		id := "queued-" + hex.EncodeToString(digest[:12])
		// Another session's message waits here too, as its tag: shown as that session's.
		if peer, ok := claudePeerFromTag(item.content); ok {
			text, truncated := clampText(sanitizeText(peer.text), maxEntryBytes)
			entries = append(entries, Entry{ID: id, Kind: peerKind, From: peer.from, Timestamp: item.timestamp, Role: "user", Text: text, Truncated: truncated})
			continue
		}
		text := humanClaudeText(item.content)
		if strings.TrimSpace(text) == "" {
			continue
		}
		entries = append(entries, Entry{ID: id, Timestamp: item.timestamp, Role: "user", Text: text})
	}
	return entries
}
