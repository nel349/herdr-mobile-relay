package simbridge

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"math"
	"os/exec"
	"strconv"
	"time"
)

type VideoChunk struct {
	Data     []byte
	Keyframe bool
}

type StreamInfo struct {
	DeviceID string
	Width    int
	Height   int
	Codec    string
	Cancel   context.CancelFunc
}

var annexBStart = []byte{0x00, 0x00, 0x00, 0x01}

// AnnexBParser splits a continuous Annex-B H.264 byte stream into complete Access Units
// (SPS+PPS+IDR for keyframes, or single slice NAL for delta frames).
type AnnexBParser struct {
	buf           []byte
	sps           []byte
	pps           []byte
	pending       []byte
	pendingHasVCL bool
	pendingKey    bool
}

func (p *AnnexBParser) Push(chunk []byte, emit func(VideoChunk)) {
	if len(chunk) == 0 {
		return
	}
	p.buf = append(p.buf, chunk...)
	for {
		sc1, sc1Len := findStartCode(p.buf, 0)
		if sc1 < 0 {
			if len(p.buf) > 4 {
				p.buf = p.buf[len(p.buf)-4:]
			}
			return
		}
		sc2, _ := findStartCode(p.buf, sc1+sc1Len)
		if sc2 < 0 {
			if sc1 > 0 {
				p.buf = p.buf[sc1:]
			}
			return
		}
		nal := append([]byte(nil), p.buf[sc1+sc1Len:sc2]...)
		p.buf = p.buf[sc2:]
		p.consumeNAL(nal, emit)
	}
}

// Flush emits any trailing complete NAL remaining in the buffer after a brief read idle.
func (p *AnnexBParser) Flush(emit func(VideoChunk)) {
	sc1, sc1Len := findStartCode(p.buf, 0)
	if sc1 >= 0 && sc1+sc1Len < len(p.buf) {
		nal := append([]byte(nil), p.buf[sc1+sc1Len:]...)
		p.buf = p.buf[:0]
		p.consumeNAL(nal, emit)
	}
	p.emitPending(emit)
}

func (p *AnnexBParser) consumeNAL(nal []byte, emit func(VideoChunk)) {
	if len(nal) == 0 {
		return
	}
	nalType := nal[0] & 0x1f
	switch nalType {
	case 7: // SPS
		p.emitPending(emit)
		p.sps = nal
	case 8: // PPS
		p.pps = nal
	case 9: // AUD
		p.emitPending(emit)
	case 5: // IDR keyframe
		p.emitPending(emit)
		var out bytes.Buffer
		if len(p.sps) > 0 {
			out.Write(annexBStart)
			out.Write(p.sps)
		}
		if len(p.pps) > 0 {
			out.Write(annexBStart)
			out.Write(p.pps)
		}
		out.Write(annexBStart)
		out.Write(nal)
		p.pending = out.Bytes()
		p.pendingHasVCL = true
		p.pendingKey = true
		p.emitPending(emit)
	case 1: // Non-IDR slice (P-frame)
		p.emitPending(emit)
		var out bytes.Buffer
		out.Write(annexBStart)
		out.Write(nal)
		p.pending = out.Bytes()
		p.pendingHasVCL = true
		p.pendingKey = false
		p.emitPending(emit)
	default:
		// Ignore SEI / filler for minimal latency
	}
}

func (p *AnnexBParser) emitPending(emit func(VideoChunk)) {
	if !p.pendingHasVCL || len(p.pending) == 0 {
		p.pending = nil
		p.pendingHasVCL = false
		p.pendingKey = false
		return
	}
	emit(VideoChunk{Data: p.pending, Keyframe: p.pendingKey})
	p.pending = nil
	p.pendingHasVCL = false
	p.pendingKey = false
}

func findStartCode(b []byte, from int) (int, int) {
	for i := from; i+3 <= len(b); i++ {
		if b[i] == 0 && b[i+1] == 0 {
			if b[i+2] == 1 {
				return i, 3
			}
			if i+4 <= len(b) && b[i+2] == 0 && b[i+3] == 1 {
				return i, 4
			}
		}
	}
	return -1, 0
}

func evenSize(natW, natH, maxWidth int) (int, int) {
	if natW <= 0 || natH <= 0 {
		return 540, 1170
	}
	w := natW
	if maxWidth > 0 && w > maxWidth {
		w = maxWidth
	}
	w = max(160, (w/2)*2)
	h := max(160, (int(math.Round(float64(natH)*float64(w)/float64(natW)))/2)*2)
	return w, h
}

// StartStream launches a hardware H.264 Annex-B video stream for either a booted iOS Simulator
// (VideoToolbox) or a running Android Emulator/device (`adb exec-out screenrecord`), invoking
// onFrame for each complete H.264 Access Unit until ctx is cancelled.
func (m *Manager) StartStream(
	parentCtx context.Context,
	deviceID string,
	maxWidth int,
	fps int,
	bitrate int,
	onFrame func(seq uint64, width, height int, keyframe bool, b64 string),
) (*StreamInfo, error) {
	if maxWidth <= 0 {
		maxWidth = 540
	}
	if maxWidth > 1080 {
		maxWidth = 1080
	}
	if fps <= 0 {
		fps = 30
	}
	if fps > 60 {
		fps = 60
	}
	if bitrate <= 0 {
		bitrate = 2_000_000
	}

	platform, rawID, err := splitDeviceID(deviceID)
	if err != nil {
		return nil, err
	}

	var natW, natH int
	switch platform {
	case "ios":
		if m.findIOSBridge() == "" {
			return nil, errors.New("herdr-sim-bridge helper not found")
		}
		if devs, err := m.listIOS(parentCtx); err == nil {
			for _, d := range devs {
				if d.ID == deviceID {
					natW, natH = d.Width, d.Height
					break
				}
			}
		}
	case "android":
		adb := m.findADB()
		if adb == "" {
			return nil, errors.New("adb not found on host")
		}
		natW, natH = m.androidDimensions(parentCtx, adb, rawID)
	default:
		return nil, fmt.Errorf("unsupported platform %q", platform)
	}

	w, h := evenSize(natW, natH, maxWidth)
	ctx, cancel := context.WithCancel(parentCtx)

	go func() {
		var seq uint64
		for ctx.Err() == nil {
			var cmd *exec.Cmd
			switch platform {
			case "ios":
				bin := m.findIOSBridge()
				if bin == "" {
					return
				}
				cmd = exec.CommandContext(
					ctx, bin,
					"--stream", rawID,
					"--width", strconv.Itoa(w),
					"--fps", strconv.Itoa(fps),
					"--bitrate", strconv.Itoa(bitrate),
				)
			case "android":
				adb := m.findADB()
				if adb == "" {
					return
				}
				cmd = exec.CommandContext(
					ctx, adb, "-s", rawID,
					"exec-out", "screenrecord",
					"--output-format=h264",
					"--size", fmt.Sprintf("%dx%d", w, h),
					"--bit-rate", strconv.Itoa(bitrate),
					"--time-limit", "175",
					"-",
				)
			}

			stdout, err := cmd.StdoutPipe()
			if err != nil {
				return
			}
			if err := cmd.Start(); err != nil {
				return
			}

			parser := &AnnexBParser{}
			emit := func(vc VideoChunk) {
				seq++
				onFrame(seq, w, h, vc.Keyframe, base64.StdEncoding.EncodeToString(vc.Data))
			}
			pumpAnnexB(ctx, stdout, parser, emit)
			_ = cmd.Wait()

			// Android screenrecord ends cleanly after 175s; immediately restart seamlessly.
			if ctx.Err() != nil {
				return
			}
			select {
			case <-ctx.Done():
				return
			case <-time.After(150 * time.Millisecond):
			}
		}
	}()

	return &StreamInfo{
		DeviceID: deviceID,
		Width:    w,
		Height:   h,
		Codec:    "h264",
		Cancel:   cancel,
	}, nil
}

func pumpAnnexB(ctx context.Context, r io.Reader, parser *AnnexBParser, emit func(VideoChunk)) {
	chunks := make(chan []byte, 4)
	go func() {
		defer close(chunks)
		tmp := make([]byte, 32*1024)
		for {
			n, err := r.Read(tmp)
			if n > 0 {
				cp := make([]byte, n)
				copy(cp, tmp[:n])
				select {
				case chunks <- cp:
				case <-ctx.Done():
					return
				}
			}
			if err != nil {
				return
			}
		}
	}()

	idleTimer := time.NewTimer(time.Hour)
	idleTimer.Stop()
	defer idleTimer.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case data, ok := <-chunks:
			if !ok {
				parser.Flush(emit)
				return
			}
			parser.Push(data, emit)
			if !idleTimer.Stop() {
				select {
				case <-idleTimer.C:
				default:
				}
			}
			idleTimer.Reset(14 * time.Millisecond)
		case <-idleTimer.C:
			parser.Flush(emit)
		}
	}
}
