package simbridge

import (
	"image"
	"image/color"
	"testing"
)

func TestParseADBDevices(t *testing.T) {
	raw := `List of devices attached
emulator-5554          device product:sdk_gphone64_arm64 model:sdk_gphone64_arm64 device:emu64a transport_id:1
R5CR123456A            offline
192.168.1.5:5555       device model:Pixel_9_Pro
`
	got := parseADBDevices(raw)
	if len(got) != 2 {
		t.Fatalf("expected 2 online devices, got %d: %+v", len(got), got)
	}
	if got[0].serial != "emulator-5554" || got[1].model != "Pixel 9 Pro" {
		t.Fatalf("unexpected parse result: %+v", got)
	}
}

func TestParseWMSize(t *testing.T) {
	w, h := parseWMSize("Physical size: 1080x2400\nOverride size: 720x1600\n")
	if w != 720 || h != 1600 {
		t.Fatalf("expected override 720x1600, got %dx%d", w, h)
	}
}

func TestSplitDeviceID(t *testing.T) {
	p, id, err := splitDeviceID("ios:01A421FA-76C2")
	if err != nil || p != "ios" || id != "01A421FA-76C2" {
		t.Fatalf("unexpected split: %q %q %v", p, id, err)
	}
	if _, _, err := splitDeviceID("malformed"); err == nil {
		t.Fatalf("expected error for malformed device_id")
	}
}

func TestResizeIfWider(t *testing.T) {
	src := image.NewRGBA(image.Rect(0, 0, 1080, 2400))
	src.Set(0, 0, color.RGBA{R: 12, G: 34, B: 56, A: 255})
	out := resizeIfWider(src, 540)
	if out.Bounds().Dx() != 540 || out.Bounds().Dy() != 1200 {
		t.Fatalf("expected 540x1200, got %v", out.Bounds())
	}
}

func TestEscapeADBInputText(t *testing.T) {
	got := escapeADBInputText("hello world & test")
	if got != `hello%sworld%s\&%stest` {
		t.Fatalf("unexpected escaped text: %q", got)
	}
}

func TestAnnexBParserSplitsKeyframesAndDeltaFrames(t *testing.T) {
	sc := []byte{0, 0, 0, 1}
	sps := []byte{0x67, 0x42, 0x00, 0x1e}
	pps := []byte{0x68, 0xce, 0x38, 0x80}
	idr := []byte{0x65, 0x88, 0x84, 0x21}
	pframe := []byte{0x41, 0x9a, 0x24, 0x6c}

	var stream []byte
	stream = append(stream, sc...)
	stream = append(stream, sps...)
	stream = append(stream, sc...)
	stream = append(stream, pps...)
	stream = append(stream, sc...)
	stream = append(stream, idr...)
	stream = append(stream, sc...)
	stream = append(stream, pframe...)

	var got []VideoChunk
	parser := &AnnexBParser{}
	parser.Push(stream[:11], func(c VideoChunk) { got = append(got, c) })
	parser.Push(stream[11:], func(c VideoChunk) { got = append(got, c) })
	parser.Flush(func(c VideoChunk) { got = append(got, c) })

	if len(got) != 2 {
		t.Fatalf("expected 2 access units (IDR + P), got %d", len(got))
	}
	if !got[0].Keyframe {
		t.Fatalf("expected first AU to be keyframe")
	}
	if got[1].Keyframe {
		t.Fatalf("expected second AU to be delta frame")
	}
}
