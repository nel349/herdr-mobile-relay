package app

import (
	"context"
	"fmt"
	"strings"
	"sync/atomic"
	"time"

	"github.com/0cv/herdr-mobile-relay/internal/protocol"
	"github.com/0cv/herdr-mobile-relay/internal/simbridge"
	"github.com/0cv/herdr-mobile-relay/internal/transport"
)

type activeSimStream struct {
	id     string
	cancel context.CancelFunc
}

var simStreamCounter atomic.Uint64

func (s *Server) handleSimDevices(ctx context.Context, client *transport.ClientConn, requestID string) {
	if s.simM == nil {
		s.hub.Send(client, map[string]any{
			"type":       "sim_devices",
			"request_id": requestID,
			"ok":         false,
			"error":      "simulator bridge unavailable",
			"devices":    []simbridge.Device{},
		})
		return
	}
	devices, err := s.simM.List(ctx)
	if err != nil {
		s.hub.Send(client, map[string]any{
			"type":       "sim_devices",
			"request_id": requestID,
			"ok":         false,
			"error":      err.Error(),
			"devices":    []simbridge.Device{},
		})
		return
	}
	if devices == nil {
		devices = []simbridge.Device{}
	}
	s.hub.Send(client, map[string]any{
		"type":       "sim_devices",
		"request_id": requestID,
		"ok":         true,
		"devices":    devices,
	})
}

func (s *Server) handleSimFrame(ctx context.Context, client *transport.ClientConn, inbound protocol.Inbound) {
	if s.simM == nil {
		s.hub.Send(client, map[string]any{
			"type":       "sim_frame",
			"request_id": inbound.RequestID,
			"ok":         false,
			"error":      "simulator bridge unavailable",
		})
		return
	}
	deviceID := strings.TrimSpace(inbound.DeviceID)
	if deviceID == "" {
		s.hub.Send(client, map[string]any{
			"type":       "sim_frame",
			"request_id": inbound.RequestID,
			"ok":         false,
			"error":      "device_id is required",
		})
		return
	}
	frame, err := s.simM.CaptureFrame(ctx, deviceID, inbound.MaxWidth, inbound.Quality, inbound.LastHash)
	if err != nil {
		s.hub.Send(client, map[string]any{
			"type":       "sim_frame",
			"request_id": inbound.RequestID,
			"ok":         false,
			"device_id":  deviceID,
			"error":      err.Error(),
		})
		return
	}
	resp := map[string]any{
		"type":          "sim_frame",
		"request_id":    inbound.RequestID,
		"ok":            true,
		"device_id":     frame.DeviceID,
		"unchanged":     frame.Unchanged,
		"native_width":  frame.NativeWidth,
		"native_height": frame.NativeHeight,
		"hash":          frame.Hash,
	}
	if !frame.Unchanged {
		resp["width"] = frame.Width
		resp["height"] = frame.Height
		resp["mime"] = frame.MIME
		resp["image"] = frame.Data
	}
	s.hub.Send(client, resp)
}

func (s *Server) handleSimInput(ctx context.Context, client *transport.ClientConn, inbound protocol.Inbound) {
	if s.simM == nil {
		s.hub.Send(client, map[string]any{
			"type":       "sim_input",
			"request_id": inbound.RequestID,
			"ok":         false,
			"error":      "simulator bridge unavailable",
		})
		return
	}
	deviceID := strings.TrimSpace(inbound.DeviceID)
	if deviceID == "" {
		s.hub.Send(client, map[string]any{
			"type":       "sim_input",
			"request_id": inbound.RequestID,
			"ok":         false,
			"error":      "device_id is required",
		})
		return
	}
	err := s.simM.SendInput(ctx, deviceID, simbridge.Input{
		Kind:       inbound.Kind,
		X:          inbound.X,
		Y:          inbound.Y,
		X2:         inbound.X2,
		Y2:         inbound.Y2,
		DurationMs: inbound.DurationMs,
		Button:     inbound.Button,
		Text:       inbound.Text,
	})
	if err != nil {
		s.hub.Send(client, map[string]any{
			"type":       "sim_input",
			"request_id": inbound.RequestID,
			"ok":         false,
			"error":      err.Error(),
		})
		return
	}
	s.hub.Send(client, map[string]any{
		"type":       "sim_input",
		"request_id": inbound.RequestID,
		"ok":         true,
	})
}

func (s *Server) handleSimStreamStart(serverCtx context.Context, client *transport.ClientConn, inbound protocol.Inbound) {
	if s.simM == nil {
		s.hub.Send(client, map[string]any{
			"type":       "sim_stream_start",
			"request_id": inbound.RequestID,
			"ok":         false,
			"error":      "simulator bridge unavailable",
		})
		return
	}
	deviceID := strings.TrimSpace(inbound.DeviceID)
	if deviceID == "" {
		s.hub.Send(client, map[string]any{
			"type":       "sim_stream_start",
			"request_id": inbound.RequestID,
			"ok":         false,
			"error":      "device_id is required",
		})
		return
	}

	clientID := client.ID()
	s.stopSimStream(clientID, "")
	streamID := fmt.Sprintf("sim-%d-%d", time.Now().UnixMilli(), simStreamCounter.Add(1))

	info, err := s.simM.StartStream(
		serverCtx,
		deviceID,
		inbound.MaxWidth,
		inbound.FPS,
		inbound.Bitrate,
		func(seq uint64, width, height int, keyframe bool, b64 string) {
			s.hub.Send(client, map[string]any{
				"type":      "sim_video",
				"stream_id": streamID,
				"device_id": deviceID,
				"seq":       seq,
				"keyframe":  keyframe,
				"width":     width,
				"height":    height,
				"codec":     "h264",
				"au":        b64,
			})
		},
	)
	if err != nil {
		s.hub.Send(client, map[string]any{
			"type":       "sim_stream_start",
			"request_id": inbound.RequestID,
			"ok":         false,
			"error":      err.Error(),
		})
		return
	}

	s.simStreamsMu.Lock()
	if s.simStreams == nil {
		s.simStreams = make(map[string]*activeSimStream)
	}
	s.simStreams[clientID] = &activeSimStream{id: streamID, cancel: info.Cancel}
	s.simStreamsMu.Unlock()

	s.hub.Send(client, map[string]any{
		"type":       "sim_stream_start",
		"request_id": inbound.RequestID,
		"ok":         true,
		"stream_id":  streamID,
		"device_id":  deviceID,
		"width":      info.Width,
		"height":     info.Height,
		"codec":      info.Codec,
	})
}

func (s *Server) handleSimStreamStop(client *transport.ClientConn, inbound protocol.Inbound) {
	s.stopSimStream(client.ID(), strings.TrimSpace(inbound.StreamID))
	s.hub.Send(client, map[string]any{
		"type":       "sim_stream_stop",
		"request_id": inbound.RequestID,
		"ok":         true,
	})
}

func (s *Server) stopSimStream(clientID, streamID string) {
	s.simStreamsMu.Lock()
	defer s.simStreamsMu.Unlock()
	active := s.simStreams[clientID]
	if active == nil {
		return
	}
	if streamID != "" && active.id != streamID {
		return
	}
	delete(s.simStreams, clientID)
	active.cancel()
}

func (s *Server) stopAllSimStreams() {
	s.simStreamsMu.Lock()
	defer s.simStreamsMu.Unlock()
	for id, active := range s.simStreams {
		active.cancel()
		delete(s.simStreams, id)
	}
}
