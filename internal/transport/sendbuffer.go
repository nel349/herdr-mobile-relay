package transport

import (
	"encoding/json"
	"sort"
	"strconv"
	"strings"
	"sync"
)

const (
	clientOutboundMaxItems = 64
	// MaxOutboundMessageBytes is the largest plaintext message a client send
	// buffer can admit. Producers must keep one serialized message within this
	// bound; the buffer cannot split a message across frames.
	MaxOutboundMessageBytes = 4 * 1024 * 1024
	clientOutboundMaxBytes  = MaxOutboundMessageBytes
)

type bufferedMessage struct {
	data        []byte
	messageType string
	replaceable bool
}

type sendBuffer struct {
	mu       sync.Mutex
	ready    *sync.Cond
	items    []bufferedMessage
	bytes    int
	maxItems int
	maxBytes int
	closed   bool
}

type pushResult uint8

const (
	pushRejected pushResult = iota
	pushQueued
	pushCoalesced
	// pushClosed means the client was already removed. A reply that finishes
	// after its client left (a slow history read, say) lands here; it is not a
	// full buffer and must not be reported or counted as one.
	pushClosed
)

func newSendBuffer(maxItems, maxBytes int) *sendBuffer {
	buffer := &sendBuffer{maxItems: maxItems, maxBytes: maxBytes}
	buffer.ready = sync.NewCond(&buffer.mu)
	return buffer
}

func (b *sendBuffer) Push(data []byte) bool {
	if len(data) > b.maxBytes {
		return false
	}
	return b.PushTyped(data, messageType(data), false)
}

func (b *sendBuffer) PushTyped(data []byte, kind string, replaceable bool) bool {
	result := b.pushTyped(data, kind, replaceable)
	return result == pushQueued || result == pushCoalesced
}

func (b *sendBuffer) pushTyped(data []byte, kind string, replaceable bool) pushResult {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		return pushClosed
	}
	if len(data) > b.maxBytes {
		return pushRejected
	}
	if replaceable && len(b.items) > 0 {
		tail := &b.items[len(b.items)-1]
		if tail.replaceable && tail.messageType == kind {
			nextBytes := b.bytes - len(tail.data) + len(data)
			if nextBytes > b.maxBytes {
				return pushRejected
			}
			b.bytes = nextBytes
			tail.data = append([]byte(nil), data...)
			return pushCoalesced
		}
	}
	if len(b.items) >= b.maxItems || b.bytes+len(data) > b.maxBytes {
		return pushRejected
	}
	copyData := append([]byte(nil), data...)
	b.items = append(b.items, bufferedMessage{data: copyData, messageType: kind, replaceable: replaceable})
	b.bytes += len(copyData)
	b.ready.Signal()
	return pushQueued
}

func (b *sendBuffer) Pop() ([]byte, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	for len(b.items) == 0 && !b.closed {
		b.ready.Wait()
	}
	if len(b.items) == 0 {
		return nil, false
	}
	item := b.items[0]
	copy(b.items, b.items[1:])
	b.items[len(b.items)-1] = bufferedMessage{}
	b.items = b.items[:len(b.items)-1]
	b.bytes -= len(item.data)
	return item.data, true
}

func (b *sendBuffer) Close() {
	b.mu.Lock()
	if !b.closed {
		b.closed = true
		b.ready.Broadcast()
	}
	b.mu.Unlock()
}

func (b *sendBuffer) Len() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return len(b.items)
}

func (b *sendBuffer) Bytes() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.bytes
}

// queuedTypes counts the queued messages by type, most frequent first, for
// the log line of a genuinely full buffer.
func (b *sendBuffer) queuedTypes() string {
	b.mu.Lock()
	counts := make(map[string]int)
	for _, item := range b.items {
		counts[item.messageType]++
	}
	b.mu.Unlock()
	kinds := make([]string, 0, len(counts))
	for kind := range counts {
		kinds = append(kinds, kind)
	}
	sort.Slice(kinds, func(i, j int) bool {
		if counts[kinds[i]] != counts[kinds[j]] {
			return counts[kinds[i]] > counts[kinds[j]]
		}
		return kinds[i] < kinds[j]
	})
	parts := make([]string, 0, len(kinds))
	for _, kind := range kinds {
		name := kind
		if name == "" {
			name = "untyped"
		}
		parts = append(parts, name+"="+strconv.Itoa(counts[kind]))
	}
	return strings.Join(parts, ",")
}

func messageType(data []byte) string {
	var envelope struct {
		Type string `json:"type"`
	}
	_ = json.Unmarshal(data, &envelope)
	return envelope.Type
}
