package transport

import (
	"bytes"
	"context"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/0cv/herdr-mobile-relay/internal/config"
	"github.com/coder/websocket"
)

type lockedLog struct {
	mu   sync.Mutex
	data bytes.Buffer
}

func (l *lockedLog) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.data.Write(p)
}

func (l *lockedLog) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.data.String()
}

// The relay log showed "send buffer full, evicting client" about once a minute,
// each time milliseconds after that client had already disconnected: a slow
// history read finished, its reply went to the removed client's closed buffer,
// and the closed buffer was reported and counted as a full one. A reply that
// outlives its client is dropped without an eviction.
func TestReplyAfterClientLeftIsNotAnEviction(t *testing.T) {
	logs := &lockedLog{}
	hub := NewHub(&config.Config{}, slog.New(slog.NewTextHandler(logs, &slog.HandlerOptions{Level: slog.LevelInfo})))
	replied := make(chan bool, 1)
	reading := make(chan struct{})
	hub.SetHandler(func(client *ClientConn, _ map[string]any, admitted func()) {
		admitted()
		close(reading)
		// A history read that outlives the connection that asked for it.
		<-client.Context().Done()
		replied <- hub.Send(client, map[string]any{"type": "command_result", "action": "get_conversation_history", "ok": false})
	})
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("local sockets unavailable: %v", err)
	}
	server := httptest.NewUnstartedServer(http.HandlerFunc(hub.HandleWebSocket))
	server.Listener = listener
	server.Start()
	defer server.Close()

	conn, _, err := websocket.Dial(context.Background(), "ws"+strings.TrimPrefix(server.URL, "http"), nil)
	if err != nil {
		t.Fatalf("dial websocket: %v", err)
	}
	waitForHubClients(t, hub, 1)
	if err := conn.Write(context.Background(), websocket.MessageText, []byte(`{"type":"get_conversation_history","request_id":"r1"}`)); err != nil {
		t.Fatalf("write request: %v", err)
	}
	select {
	case <-reading:
	case <-time.After(2 * time.Second):
		t.Fatal("the request never reached the handler")
	}
	if err := conn.Close(websocket.StatusNormalClosure, "phone left"); err != nil {
		t.Fatalf("close websocket: %v", err)
	}
	select {
	case delivered := <-replied:
		if delivered {
			t.Fatal("a reply to a disconnected client was reported as delivered")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("the handler never replied")
	}
	if evictions := hub.Metrics().SlowClientEvictions; evictions != 0 {
		t.Fatalf("slow client evictions = %d, want 0 for a client that had already left", evictions)
	}
	if strings.Contains(logs.String(), "send buffer full") {
		t.Fatalf("a reply to a disconnected client was logged as a full buffer:\n%s", logs.String())
	}

	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if err := hub.Shutdown(ctx); err != nil {
		t.Fatalf("Shutdown() error = %v", err)
	}
}

// A client whose writer cannot keep up is still evicted, and the log says what
// filled its buffer so the producer can be found.
func TestFullBufferEvictsAndNamesWhatFilledIt(t *testing.T) {
	logs := &lockedLog{}
	logger := slog.New(slog.NewTextHandler(logs, &slog.HandlerOptions{Level: slog.LevelInfo}))
	hub := NewHub(&config.Config{}, logger)
	defer hub.CloseAll()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	// No write pump runs, as when the socket write is stuck.
	client := &ClientConn{id: "stuck", transport: TransportWebSocket, ctx: ctx, cancel: cancel, logger: logger,
		done: make(chan struct{}), buf: newSendBuffer(clientOutboundMaxItems, clientOutboundMaxBytes)}
	hub.mu.Lock()
	hub.clients[client.id] = client
	hub.mu.Unlock()
	for index := 0; index < clientOutboundMaxItems; index++ {
		if !hub.Send(client, map[string]any{"type": "pane_content", "seq": index}) {
			t.Fatalf("message %d was refused before the buffer was full", index)
		}
	}
	if hub.Send(client, map[string]any{"type": "pane_content", "seq": clientOutboundMaxItems}) {
		t.Fatal("a full buffer accepted another message")
	}
	if evictions := hub.Metrics().SlowClientEvictions; evictions != 1 {
		t.Fatalf("slow client evictions = %d, want 1", evictions)
	}
	if ctx.Err() == nil {
		t.Fatal("the stuck client was not removed")
	}
	logged := logs.String()
	if !strings.Contains(logged, "send buffer full, evicting client") || !strings.Contains(logged, `queued_types="pane_content=64"`) ||
		!strings.Contains(logged, "queued_items=64") {
		t.Fatalf("eviction log does not say what filled the buffer:\n%s", logged)
	}
}
