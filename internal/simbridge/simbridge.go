package simbridge

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"io"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"
)

type Device struct {
	ID       string `json:"id"`
	Platform string `json:"platform"`
	Name     string `json:"name"`
	Width    int    `json:"width"`
	Height   int    `json:"height"`
}

type Frame struct {
	DeviceID     string `json:"device_id"`
	Unchanged    bool   `json:"unchanged"`
	Width        int    `json:"width,omitempty"`
	Height       int    `json:"height,omitempty"`
	NativeWidth  int    `json:"native_width,omitempty"`
	NativeHeight int    `json:"native_height,omitempty"`
	MIME         string `json:"mime,omitempty"`
	Data         string `json:"data,omitempty"`
	Hash         string `json:"hash,omitempty"`
}

type Input struct {
	Kind       string  `json:"kind"`
	X          float64 `json:"x,omitempty"`
	Y          float64 `json:"y,omitempty"`
	X2         float64 `json:"x2,omitempty"`
	Y2         float64 `json:"y2,omitempty"`
	DurationMs int     `json:"duration_ms,omitempty"`
	Button     string  `json:"button,omitempty"`
	Text       string  `json:"text,omitempty"`
}

type Manager struct {
	home string

	iosMu     sync.Mutex
	iosCmd    *exec.Cmd
	iosStdin  io.WriteCloser
	iosStdout *bufio.Reader

	androidMu   sync.Mutex
	androidSize map[string][2]int
}

func NewManager(home string) *Manager {
	return &Manager{
		home:        home,
		androidSize: make(map[string][2]int),
	}
}

func (m *Manager) Available() bool {
	return m.findIOSBridge() != "" || m.findADB() != ""
}

func (m *Manager) Close() {
	m.iosMu.Lock()
	defer m.iosMu.Unlock()
	m.stopIOSLocked()
}

func (m *Manager) List(ctx context.Context) ([]Device, error) {
	var out []Device
	if iosDevices, err := m.listIOS(ctx); err == nil {
		out = append(out, iosDevices...)
	}
	if androidDevices, err := m.listAndroid(ctx); err == nil {
		out = append(out, androidDevices...)
	}
	return out, nil
}

func (m *Manager) CaptureFrame(ctx context.Context, deviceID string, maxWidth int, quality int, lastHash string) (*Frame, error) {
	if maxWidth <= 0 {
		maxWidth = 540
	}
	if maxWidth > 1200 {
		maxWidth = 1200
	}
	if quality <= 0 {
		quality = 68
	}
	if quality < 30 {
		quality = 30
	}
	if quality > 92 {
		quality = 92
	}

	platform, rawID, err := splitDeviceID(deviceID)
	if err != nil {
		return nil, err
	}
	switch platform {
	case "ios":
		return m.frameIOS(ctx, deviceID, rawID, maxWidth, quality, lastHash)
	case "android":
		return m.frameAndroid(ctx, deviceID, rawID, maxWidth, quality, lastHash)
	default:
		return nil, fmt.Errorf("unsupported platform %q", platform)
	}
}

func (m *Manager) SendInput(ctx context.Context, deviceID string, in Input) error {
	platform, rawID, err := splitDeviceID(deviceID)
	if err != nil {
		return err
	}
	switch platform {
	case "ios":
		return m.inputIOS(ctx, rawID, in)
	case "android":
		return m.inputAndroid(ctx, rawID, in)
	default:
		return fmt.Errorf("unsupported platform %q", platform)
	}
}

func splitDeviceID(id string) (string, string, error) {
	idx := strings.IndexByte(id, ':')
	if idx <= 0 || idx >= len(id)-1 {
		return "", "", fmt.Errorf("invalid device_id %q", id)
	}
	return id[:idx], id[idx+1:], nil
}

func clamp01(v float64) float64 {
	if math.IsNaN(v) || v < 0 {
		return 0
	}
	if v > 1 {
		return 1
	}
	return v
}

// MARK: iOS Simulator Bridge (macOS)

func (m *Manager) findIOSBridge() string {
	if runtime.GOOS != "darwin" {
		return ""
	}
	candidates := []string{}
	if env := strings.TrimSpace(os.Getenv("HERDR_SIM_BRIDGE")); env != "" {
		candidates = append(candidates, env)
	}
	if exe, err := os.Executable(); err == nil {
		dir := filepath.Dir(exe)
		candidates = append(candidates,
			filepath.Join(dir, "herdr-sim-bridge"),
			filepath.Join(dir, "..", "bin", "herdr-sim-bridge"),
		)
	}
	if m.home != "" {
		candidates = append(candidates,
			filepath.Join(m.home, ".local", "share", "herdr-mobile-relay", "bin", "herdr-sim-bridge"),
			filepath.Join(m.home, "Development", "herdr-mobile-relay", "bin", "herdr-sim-bridge"),
		)
	}
	if cwd, err := os.Getwd(); err == nil {
		candidates = append(candidates, filepath.Join(cwd, "bin", "herdr-sim-bridge"))
	}
	for _, p := range candidates {
		if info, err := os.Stat(p); err == nil && !info.IsDir() {
			return p
		}
	}
	return ""
}

func (m *Manager) stopIOSLocked() {
	if m.iosStdin != nil {
		_ = m.iosStdin.Close()
		m.iosStdin = nil
	}
	if m.iosCmd != nil && m.iosCmd.Process != nil {
		_ = m.iosCmd.Process.Kill()
		_ = m.iosCmd.Wait()
	}
	m.iosCmd = nil
	m.iosStdout = nil
}

func (m *Manager) ensureIOSLocked() error {
	if m.iosCmd != nil && m.iosStdin != nil && m.iosStdout != nil {
		return nil
	}
	bin := m.findIOSBridge()
	if bin == "" {
		return errors.New("herdr-sim-bridge helper not found")
	}
	cmd := exec.Command(bin)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		_ = stdin.Close()
		return err
	}
	if err := cmd.Start(); err != nil {
		_ = stdin.Close()
		return err
	}
	m.iosCmd = cmd
	m.iosStdin = stdin
	m.iosStdout = bufio.NewReaderSize(stdout, 2*1024*1024)
	return nil
}

func (m *Manager) callIOS(_ context.Context, payload map[string]any) (map[string]any, error) {
	m.iosMu.Lock()
	defer m.iosMu.Unlock()

	if err := m.ensureIOSLocked(); err != nil {
		return nil, err
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	raw = append(raw, '\n')
	if _, err := m.iosStdin.Write(raw); err != nil {
		m.stopIOSLocked()
		return nil, err
	}
	line, err := m.iosStdout.ReadBytes('\n')
	if err != nil {
		m.stopIOSLocked()
		return nil, err
	}
	var resp map[string]any
	if err := json.Unmarshal(line, &resp); err != nil {
		return nil, err
	}
	if ok, _ := resp["ok"].(bool); !ok {
		msg, _ := resp["error"].(string)
		if msg == "" {
			msg = "ios simulator bridge error"
		}
		return nil, errors.New(msg)
	}
	return resp, nil
}

func (m *Manager) listIOS(ctx context.Context) ([]Device, error) {
	resp, err := m.callIOS(ctx, map[string]any{"op": "list"})
	if err != nil {
		return nil, err
	}
	rawList, _ := resp["devices"].([]any)
	devices := make([]Device, 0, len(rawList))
	for _, item := range rawList {
		obj, ok := item.(map[string]any)
		if !ok {
			continue
		}
		udid, _ := obj["id"].(string)
		name, _ := obj["name"].(string)
		w := intFromAny(obj["width"])
		h := intFromAny(obj["height"])
		if udid == "" {
			continue
		}
		devices = append(devices, Device{
			ID:       "ios:" + udid,
			Platform: "ios",
			Name:     name,
			Width:    w,
			Height:   h,
		})
	}
	return devices, nil
}

func (m *Manager) frameIOS(ctx context.Context, deviceID, udid string, maxWidth, quality int, lastHash string) (*Frame, error) {
	resp, err := m.callIOS(ctx, map[string]any{
		"op":        "frame",
		"id":        udid,
		"max_width": maxWidth,
		"quality":   float64(quality) / 100.0,
		"last_hash": lastHash,
	})
	if err != nil {
		return nil, err
	}
	unchanged, _ := resp["unchanged"].(bool)
	hash, _ := resp["hash"].(string)
	mime, _ := resp["mime"].(string)
	data, _ := resp["data"].(string)
	return &Frame{
		DeviceID:     deviceID,
		Unchanged:    unchanged,
		Width:        intFromAny(resp["width"]),
		Height:       intFromAny(resp["height"]),
		NativeWidth:  intFromAny(resp["native_width"]),
		NativeHeight: intFromAny(resp["native_height"]),
		MIME:         mime,
		Data:         data,
		Hash:         hash,
	}, nil
}

func (m *Manager) inputIOS(ctx context.Context, udid string, in Input) error {
	switch strings.ToLower(strings.TrimSpace(in.Kind)) {
	case "tap":
		_, err := m.callIOS(ctx, map[string]any{
			"op": "tap",
			"id": udid,
			"x":  clamp01(in.X),
			"y":  clamp01(in.Y),
		})
		return err
	case "swipe":
		dur := in.DurationMs
		if dur <= 0 {
			dur = 220
		}
		_, err := m.callIOS(ctx, map[string]any{
			"op":          "swipe",
			"id":          udid,
			"x1":          clamp01(in.X),
			"y1":          clamp01(in.Y),
			"x2":          clamp01(in.X2),
			"y2":          clamp01(in.Y2),
			"duration_ms": dur,
		})
		return err
	case "button":
		_, err := m.callIOS(ctx, map[string]any{
			"op":     "button",
			"id":     udid,
			"button": strings.ToLower(strings.TrimSpace(in.Button)),
		})
		return err
	case "text":
		_, err := m.callIOS(ctx, map[string]any{
			"op":   "text",
			"id":   udid,
			"text": in.Text,
		})
		return err
	default:
		return fmt.Errorf("unsupported input kind %q", in.Kind)
	}
}

// MARK: Android Emulator / ADB Bridge

func (m *Manager) findADB() string {
	if p, err := exec.LookPath("adb"); err == nil {
		return p
	}
	candidates := []string{}
	if sdk := strings.TrimSpace(os.Getenv("ANDROID_HOME")); sdk != "" {
		candidates = append(candidates, filepath.Join(sdk, "platform-tools", "adb"))
	}
	if sdk := strings.TrimSpace(os.Getenv("ANDROID_SDK_ROOT")); sdk != "" {
		candidates = append(candidates, filepath.Join(sdk, "platform-tools", "adb"))
	}
	if m.home != "" {
		candidates = append(candidates,
			filepath.Join(m.home, "Library", "Android", "sdk", "platform-tools", "adb"),
			filepath.Join(m.home, "Android", "Sdk", "platform-tools", "adb"),
		)
	}
	for _, p := range candidates {
		if info, err := os.Stat(p); err == nil && !info.IsDir() {
			return p
		}
	}
	return ""
}

func (m *Manager) listAndroid(ctx context.Context) ([]Device, error) {
	adb := m.findADB()
	if adb == "" {
		return nil, nil
	}
	cctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	out, err := exec.CommandContext(cctx, adb, "devices", "-l").Output()
	if err != nil {
		return nil, err
	}
	entries := parseADBDevices(string(out))
	devices := make([]Device, 0, len(entries))
	for _, e := range entries {
		name := e.model
		if strings.HasPrefix(e.serial, "emulator-") {
			if avd := m.queryAVDName(ctx, adb, e.serial); avd != "" {
				name = avd
			}
		}
		if name == "" {
			name = e.serial
		}
		w, h := m.androidDimensions(ctx, adb, e.serial)
		devices = append(devices, Device{
			ID:       "android:" + e.serial,
			Platform: "android",
			Name:     name,
			Width:    w,
			Height:   h,
		})
	}
	return devices, nil
}

type adbEntry struct {
	serial string
	model  string
}

func parseADBDevices(output string) []adbEntry {
	var out []adbEntry
	for _, line := range strings.Split(output, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "List of devices") || strings.HasPrefix(line, "*") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 2 || fields[1] != "device" {
			continue
		}
		serial := fields[0]
		model := ""
		for _, f := range fields[2:] {
			if strings.HasPrefix(f, "model:") {
				model = strings.ReplaceAll(strings.TrimPrefix(f, "model:"), "_", " ")
			}
		}
		out = append(out, adbEntry{serial: serial, model: model})
	}
	return out
}

func (m *Manager) queryAVDName(ctx context.Context, adb, serial string) string {
	cctx, cancel := context.WithTimeout(ctx, 1500*time.Millisecond)
	defer cancel()
	out, err := exec.CommandContext(cctx, adb, "-s", serial, "emu", "avd", "name").Output()
	if err != nil {
		return ""
	}
	for _, line := range strings.Split(string(out), "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed != "" && trimmed != "OK" {
			return trimmed
		}
	}
	return ""
}

var wmSizeRe = regexp.MustCompile(`(\d+)x(\d+)`)

func parseWMSize(output string) (int, int) {
	// Prefer Override size over Physical size if both appear
	var w, h int
	for _, line := range strings.Split(output, "\n") {
		if m := wmSizeRe.FindStringSubmatch(line); len(m) == 3 {
			pw, _ := strconv.Atoi(m[1])
			ph, _ := strconv.Atoi(m[2])
			if pw > 0 && ph > 0 {
				w, h = pw, ph
			}
		}
	}
	return w, h
}

func (m *Manager) androidDimensions(ctx context.Context, adb, serial string) (int, int) {
	m.androidMu.Lock()
	if sz, ok := m.androidSize[serial]; ok && sz[0] > 0 && sz[1] > 0 {
		m.androidMu.Unlock()
		return sz[0], sz[1]
	}
	m.androidMu.Unlock()

	cctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	out, err := exec.CommandContext(cctx, adb, "-s", serial, "shell", "wm", "size").Output()
	if err != nil {
		return 0, 0
	}
	w, h := parseWMSize(string(out))
	if w > 0 && h > 0 {
		m.androidMu.Lock()
		m.androidSize[serial] = [2]int{w, h}
		m.androidMu.Unlock()
	}
	return w, h
}

func (m *Manager) frameAndroid(ctx context.Context, deviceID, serial string, maxWidth, quality int, lastHash string) (*Frame, error) {
	adb := m.findADB()
	if adb == "" {
		return nil, errors.New("adb not found on host")
	}
	cctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	rawPNG, err := exec.CommandContext(cctx, adb, "-s", serial, "exec-out", "screencap", "-p").Output()
	if err != nil {
		return nil, fmt.Errorf("adb screencap failed: %w", err)
	}
	if len(rawPNG) < 32 {
		return nil, errors.New("empty screenshot from android device")
	}
	sum := sha256.Sum256(rawPNG)
	hash := hex.EncodeToString(sum[:8])
	if lastHash != "" && lastHash == hash {
		w, h := m.androidDimensions(ctx, adb, serial)
		return &Frame{
			DeviceID:     deviceID,
			Unchanged:    true,
			NativeWidth:  w,
			NativeHeight: h,
			Hash:         hash,
		}, nil
	}

	src, err := png.Decode(bytes.NewReader(rawPNG))
	if err != nil {
		return nil, fmt.Errorf("decode android screenshot: %w", err)
	}
	b := src.Bounds()
	natW, natH := b.Dx(), b.Dy()
	m.androidMu.Lock()
	m.androidSize[serial] = [2]int{natW, natH}
	m.androidMu.Unlock()

	outImg := resizeIfWider(src, maxWidth)
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, outImg, &jpeg.Options{Quality: quality}); err != nil {
		return nil, err
	}
	ob := outImg.Bounds()
	return &Frame{
		DeviceID:     deviceID,
		Unchanged:    false,
		Width:        ob.Dx(),
		Height:       ob.Dy(),
		NativeWidth:  natW,
		NativeHeight: natH,
		MIME:         "image/jpeg",
		Data:         base64.StdEncoding.EncodeToString(buf.Bytes()),
		Hash:         hash,
	}, nil
}

func (m *Manager) inputAndroid(ctx context.Context, serial string, in Input) error {
	adb := m.findADB()
	if adb == "" {
		return errors.New("adb not found on host")
	}
	cctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()

	switch strings.ToLower(strings.TrimSpace(in.Kind)) {
	case "tap":
		w, h := m.androidDimensions(ctx, adb, serial)
		if w <= 0 || h <= 0 {
			return errors.New("could not determine android screen dimensions")
		}
		px := int(math.Round(clamp01(in.X) * float64(w)))
		py := int(math.Round(clamp01(in.Y) * float64(h)))
		return exec.CommandContext(cctx, adb, "-s", serial, "shell", "input", "tap", strconv.Itoa(px), strconv.Itoa(py)).Run()

	case "swipe":
		w, h := m.androidDimensions(ctx, adb, serial)
		if w <= 0 || h <= 0 {
			return errors.New("could not determine android screen dimensions")
		}
		x1 := int(math.Round(clamp01(in.X) * float64(w)))
		y1 := int(math.Round(clamp01(in.Y) * float64(h)))
		x2 := int(math.Round(clamp01(in.X2) * float64(w)))
		y2 := int(math.Round(clamp01(in.Y2) * float64(h)))
		dur := in.DurationMs
		if dur <= 0 {
			dur = 220
		}
		return exec.CommandContext(
			cctx, adb, "-s", serial, "shell", "input", "swipe",
			strconv.Itoa(x1), strconv.Itoa(y1), strconv.Itoa(x2), strconv.Itoa(y2), strconv.Itoa(dur),
		).Run()

	case "button":
		var keycode string
		switch strings.ToLower(strings.TrimSpace(in.Button)) {
		case "home":
			keycode = "KEYCODE_HOME"
		case "back":
			keycode = "KEYCODE_BACK"
		case "recents":
			keycode = "KEYCODE_APP_SWITCH"
		case "lock":
			keycode = "KEYCODE_POWER"
		case "enter":
			keycode = "KEYCODE_ENTER"
		case "backspace":
			keycode = "KEYCODE_DEL"
		default:
			return fmt.Errorf("unknown button %q", in.Button)
		}
		return exec.CommandContext(cctx, adb, "-s", serial, "shell", "input", "keyevent", keycode).Run()

	case "text":
		raw := in.Text
		if raw == "" {
			return nil
		}
		hasEnter := strings.HasSuffix(raw, "\n")
		body := strings.TrimSuffix(raw, "\n")
		if body != "" {
			escaped := escapeADBInputText(body)
			if err := exec.CommandContext(cctx, adb, "-s", serial, "shell", "input", "text", escaped).Run(); err != nil {
				return err
			}
		}
		if hasEnter {
			return exec.CommandContext(cctx, adb, "-s", serial, "shell", "input", "keyevent", "KEYCODE_ENTER").Run()
		}
		return nil

	default:
		return fmt.Errorf("unsupported input kind %q", in.Kind)
	}
}

func escapeADBInputText(text string) string {
	var b strings.Builder
	for _, r := range text {
		switch r {
		case ' ':
			b.WriteString("%s")
		case '&', '|', ';', '<', '>', '(', ')', '$', '`', '\\', '"', '\'', '*', '?', '[', ']', '#', '~', '=', '%':
			b.WriteByte('\\')
			b.WriteRune(r)
		default:
			if r >= 32 && r < 127 {
				b.WriteRune(r)
			}
		}
	}
	return b.String()
}

// Fast pure-Go downscaler (box-filtered nearest/average) with zero external dependencies.
func resizeIfWider(src image.Image, maxWidth int) image.Image {
	b := src.Bounds()
	sw, sh := b.Dx(), b.Dy()
	if sw <= maxWidth || maxWidth <= 0 {
		return src
	}
	dw := maxWidth
	dh := int(math.Round(float64(sh) * float64(dw) / float64(sw)))
	if dh < 1 {
		dh = 1
	}
	dst := image.NewRGBA(image.Rect(0, 0, dw, dh))
	nrgba, isNRGBA := src.(*image.NRGBA)
	rgba, isRGBA := src.(*image.RGBA)
	for y := 0; y < dh; y++ {
		sy := b.Min.Y + (y*sh)/dh
		for x := 0; x < dw; x++ {
			sx := b.Min.X + (x*sw)/dw
			off := dst.PixOffset(x, y)
			switch {
			case isNRGBA:
				so := nrgba.PixOffset(sx, sy)
				dst.Pix[off+0] = nrgba.Pix[so+0]
				dst.Pix[off+1] = nrgba.Pix[so+1]
				dst.Pix[off+2] = nrgba.Pix[so+2]
				dst.Pix[off+3] = 255
			case isRGBA:
				so := rgba.PixOffset(sx, sy)
				dst.Pix[off+0] = rgba.Pix[so+0]
				dst.Pix[off+1] = rgba.Pix[so+1]
				dst.Pix[off+2] = rgba.Pix[so+2]
				dst.Pix[off+3] = 255
			default:
				c := color.RGBAModel.Convert(src.At(sx, sy)).(color.RGBA)
				dst.Pix[off+0] = c.R
				dst.Pix[off+1] = c.G
				dst.Pix[off+2] = c.B
				dst.Pix[off+3] = 255
			}
		}
	}
	return dst
}

func intFromAny(v any) int {
	switch n := v.(type) {
	case float64:
		return int(n)
	case int:
		return n
	case int64:
		return int(n)
	default:
		return 0
	}
}
