package transport

import (
	"bytes"
	"context"
	"log/slog"
	"strings"
	"testing"

	"github.com/0cv/herdr-mobile-relay/internal/config"
)

// A phone's dropped connection is explained in the relay's own log: which side ended it and why
// (W96, 1 Dec 2026: the log said only "client disconnected", so a flaky line could not be told
// from a phone leaving).
func TestADisconnectSaysWhy(t *testing.T) {
	for _, c := range []struct {
		name string
		end  func(conn *pipeConn, cancel context.CancelFunc)
		want string
	}{
		{"the other side closed it", func(conn *pipeConn, _ context.CancelFunc) { conn.CloseNow() }, "the other side closed it"},
		{"the relay ended it", func(_ *pipeConn, cancel context.CancelFunc) { cancel() }, "the relay ended it"},
	} {
		t.Run(c.name, func(t *testing.T) {
			var logged bytes.Buffer
			logger := slog.New(slog.NewTextHandler(&logged, nil))
			hub := NewHub(&config.Config{}, logger)
			defer hub.CloseAll()
			conn := newPipeConn(CodecJSON, TransportWebSocket, 8, func(context.Context, []byte) error { return nil }, nil)
			defer conn.CloseNow()
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			client := &ClientConn{id: "phone", conn: conn, ctx: ctx, cancel: cancel, transport: TransportWebSocket,
				logger: logger, done: make(chan struct{}), buf: newSendBuffer(clientOutboundMaxItems, clientOutboundMaxBytes)}
			ended := make(chan string, 1)
			go func() { ended <- hub.readPump(client) }()
			c.end(conn, cancel)
			reason := <-ended
			if reason != c.want {
				t.Fatalf("readPump said %q, want %q", reason, c.want)
			}
			hub.removeClient(client, reason)
			hub.removeClient(client, "a later reason")
			line := logged.String()
			if !strings.Contains(line, `msg="client disconnected"`) || !strings.Contains(line, `reason="`+c.want+`"`) {
				t.Fatalf("the log does not say why:\n%s", line)
			}
			if strings.Contains(line, "a later reason") {
				t.Fatalf("a second removal replaced the first reason:\n%s", line)
			}
		})
	}
}
