package app

import (
	"context"
	"strings"

	"github.com/0cv/herdr-mobile-relay/internal/protocol"
	"github.com/0cv/herdr-mobile-relay/internal/simbridge"
	"github.com/0cv/herdr-mobile-relay/internal/transport"
)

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
