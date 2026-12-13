package app

import (
	"image"
	"image/color"
	"runtime"
	"testing"
	"weak"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"koma/internal/canvas"
	"koma/internal/qr"
	"koma/internal/winapi"
)

func TestPinImageTransforms(t *testing.T) {
	src := image.NewRGBA(image.Rect(0, 0, 3, 2))
	src.SetRGBA(0, 0, color.RGBA{255, 0, 0, 255}) // top-left = red
	src.SetRGBA(2, 0, color.RGBA{0, 255, 0, 255}) // top-right = green

	rot := rotateRGBA90CW(src)
	if rot.Bounds().Dx() != 2 || rot.Bounds().Dy() != 3 {
		t.Fatalf("rotated size = %dx%d, want 2x3", rot.Bounds().Dx(), rot.Bounds().Dy())
	}
	// Top-left (0,0) rotated 90 CW moves to top-right (1,0)
	if got := rot.RGBAAt(1, 0); got.R != 255 || got.G != 0 {
		t.Fatalf("rotated pixel at (1,0) = %+v, want red", got)
	}

	flip := flipRGBAHorizontal(src)
	if got := flip.RGBAAt(0, 0); got.G != 255 || got.R != 0 {
		t.Fatalf("flipped pixel at (0,0) = %+v, want green", got)
	}
}

func TestPinWindowRightClickAndDragIsolation(t *testing.T) {
	a := New()
	img := image.NewRGBA(image.Rect(0, 0, 240, 160))
	pngBytes, err := canvas.EncodePNG(img)
	if err != nil {
		t.Fatalf("EncodePNG: %v", err)
	}
	menuPopups := 0
	pw := &PinWindow{
		app:           a,
		pngBytes:      pngBytes,
		bmp:           ui.NewBitmap(img),
		baseW:         240,
		baseH:         160,
		imgAspect:     160.0 / 240.0,
		scale:         1.0,
		opacity:       1.0,
		onContextMenu: func() { menuPopups++ },
	}
	tt := newFastUITester(pw.view, 240, 160)

	// Right-click opens context menu via HandleInput (without setting flagClickable on DragWindow)
	tt.RightClickAt(120, 80)
	if menuPopups != 1 {
		t.Fatalf("expected 1 context menu popup on right-click, got %d", menuPopups)
	}

	// Wheel zooms cleanly without stale element bounds panic
	tt.Wheel(120, 80, 0, -120)
	if pw.scale <= 1.0 {
		t.Fatalf("expected scroll up to zoom in, got scale=%.2f", pw.scale)
	}
}

func TestParseClipboardColor(t *testing.T) {
	cases := []struct {
		in   string
		want ui.Color
		ok   bool
	}{
		{"#1E62F0", ui.RGB(0x1E, 0x62, 0xF0), true},
		{"  #f0a  ", ui.RGB(0xFF, 0x00, 0xAA), true},
		{"rgb(255, 59, 48)", ui.RGB(255, 59, 48), true},
		{"rgba(12, 34, 56, 0.8)", ui.RGB(12, 34, 56), true},
		{"hsl(0, 100%, 50%)", ui.RGB(255, 0, 0), true},
		{"#12345", ui.Color{}, false},
		{"rgb(300, 0, 0)", ui.Color{}, false},
		{"hello world", ui.Color{}, false},
		{"#1E62F0\nsecond line", ui.Color{}, false},
	}
	for _, tc := range cases {
		got, ok := ParseClipboardColor(tc.in)
		if ok != tc.ok {
			t.Errorf("ParseClipboardColor(%q) ok=%v, want %v", tc.in, ok, tc.ok)
			continue
		}
		if ok && (got.R != tc.want.R || got.G != tc.want.G || got.B != tc.want.B) {
			t.Errorf("ParseClipboardColor(%q) = (%d,%d,%d), want (%d,%d,%d)",
				tc.in, got.R, got.G, got.B, tc.want.R, tc.want.G, tc.want.B)
		}
	}
}

func TestPhase3PinLiveTextCopyEscapeAndMemoryRelease(t *testing.T) {
	a := New()
	var copied string
	a.clipboardWriteHook = func(s string) { copied = s }

	img := makeTwoToneTestImage(420, 260)
	pngBytes, err := canvas.EncodePNG(img)
	if err != nil {
		t.Fatalf("encode png: %v", err)
	}
	pw := &PinWindow{
		app:      a,
		kind:     pinKindImage,
		pngBytes: pngBytes,
		bmp:      ui.NewBitmap(img),
		imgW:     420,
		imgH:     260,
		baseW:    420,
		baseH:    260,
		scale:    1.0,
		opacity:  1.0,
	}

	tt := newFastUITester(pw.view, 420, 260)

	// Inject synthetic Live Text OCR result onto the Pin
	pw.ApplyLiveOCRResultForTest(winapi.OCRResult{
		Text: "Koma Optical",
		Words: []winapi.OCRWord{
			{Text: "Koma", Rect: image.Rect(40, 60, 140, 96)},
			{Text: "Optical", Rect: image.Rect(156, 60, 280, 96)},
		},
	})
	tt.Frame()
	if !pw.liveOCR.Active {
		t.Fatalf("expected Pin Live Text to be active")
	}
	if pw.ocrImg == nil {
		t.Fatalf("expected lazy ocrImg to be populated while Live Text is active")
	}
	weakOCRImg := weak.Make(pw.ocrImg)

	// Click word "Optical" directly on the Pin surface and press Ctrl+C
	tt.ClickAt(210, 78)
	tt.Key(ui.Ctrl, ui.KeyC)
	if copied != "Optical" {
		t.Fatalf("expected Pin Live Text Ctrl+C to copy 'Optical', got %q", copied)
	}

	// Pressing Esc exits Live Text mode WITHOUT arming Pin window close and frees ocrImg
	tt.Key(0, ui.KeyEscape)
	if pw.liveOCR.Active {
		t.Fatalf("expected Esc to exit Pin Live Text mode")
	}
	if pw.pendingEscClose {
		t.Fatalf("expected first Esc from Live Text not to arm Pin close")
	}
	if pw.ocrImg != nil {
		t.Fatalf("expected ocrImg to be nil immediately after exiting Live Text")
	}

	runtime.GC()
	runtime.GC()
	if weakOCRImg.Value() != nil {
		t.Fatalf("expected decoded Pin ocrImg to be garbage-collected after exiting Live Text")
	}
	runtime.KeepAlive(pw)
}

func TestPhase3PinColorPickCollapseAndQR(t *testing.T) {
	a := New()
	var copied string
	a.clipboardWriteHook = func(s string) { copied = s }

	img := makeSolidTestImage(300, 200, color.RGBA{R: 30, G: 98, B: 240, A: 255})
	pngBytes, _ := canvas.EncodePNG(img)
	pw := &PinWindow{
		app:      a,
		kind:     pinKindImage,
		pngBytes: pngBytes,
		bmp:      ui.NewBitmap(img),
		imgW:     300,
		imgH:     200,
		baseW:    300,
		baseH:    200,
		scale:    1.0,
		opacity:  1.0,
		qrFound:  true,
		qrResult: qr.Result{Text: "https://koma.app", URL: "https://koma.app"},
	}

	tt := newFastUITester(pw.view, 300, 200)
	tt.Move(150, 100)
	tt.Key(0, ui.KeyC)
	if copied != "#1E62F0" {
		t.Fatalf("expected Pin 'C' color pick to copy #1E62F0, got %q", copied)
	}

	// Press H to collapse to capsule, verify body satisfies MyGo's pure DragWindow check
	// (WindowDoubleClicked only fires on the exact same DragWindow fast path as startDrag).
	tt.Key(0, ui.KeyH)
	if !pw.collapsed {
		t.Fatalf("expected H to collapse Pin into mini capsule")
	}
	collapsedTT := newFastUITester(pw.view, 220, 36)
	collapsedTT.ClickAt(80, 18)
	collapsedTT.Frame()
	collapsedTT.ClickAt(80, 18)
	if pw.collapsed {
		t.Fatalf("expected double-clicking collapsed Pin capsule DragWindow area to expand it")
	}
}

func TestPhase3PinFromClipboardColorAndText(t *testing.T) {
	a := New()
	a.skipPinNativeWindowForTest = true
	a.clipboardReadImageHook = func() []byte { return nil }

	var copied string
	a.clipboardWriteHook = func(s string) { copied = s }

	// 1. Color clipboard -> optical color swatch card
	a.clipboardReadTextHook = func() string { return "#1E62F0" }
	a.PinFromClipboard()
	pins := a.snapshotPins()
	if len(pins) != 1 || pins[0].kind != pinKindColor {
		t.Fatalf("expected 1 pinKindColor from #1E62F0 clipboard, got %d", len(pins))
	}
	colorTT := newFastUITester(pins[0].view, 248, 174)
	colorTT.Click("复制 #1E62F0")
	if copied != "#1E62F0" {
		t.Fatalf("expected clicking HEX row on color pin to copy #1E62F0, got %q", copied)
	}

	// 2. Plain text clipboard -> Liquid Glass reference text card
	a.clipboardReadTextHook = func() string { return "SELECT * FROM frames WHERE clarity = 100;" }
	a.PinFromClipboard()
	pins = a.snapshotPins()
	if len(pins) != 2 || pins[1].kind != pinKindText {
		t.Fatalf("expected 2nd pin to be pinKindText, got %d pins", len(pins))
	}
	textTT := newFastUITester(pins[1].view, 320, 140)
	textTT.Key(ui.Ctrl, ui.KeyC)
	if copied != "SELECT * FROM frames WHERE clarity = 100;" {
		t.Fatalf("expected Ctrl+C on text pin to copy full note, got %q", copied)
	}
}

func TestComputeExpandedPinBoundsPreservesDraggedPosition(t *testing.T) {
	wa := mygo.Rectangle{X: 0, Y: 0, Width: 1920, Height: 1040}
	saved := mygo.Rectangle{X: 100, Y: 100, Width: 400, Height: 300}
	dragged := mygo.Rectangle{X: 900, Y: 420, Width: 220, Height: 36}

	got := computeExpandedPinBounds(dragged, saved, wa)
	if got.X != 900 || got.Y != 420 || got.Width != 400 || got.Height != 300 {
		t.Fatalf("expected expanded pin at dragged (900,420) size 400x300, got %+v", got)
	}

	// Expanding near bottom-right edge clamps cleanly inside work area without jumping back to old X/Y
	nearEdge := mygo.Rectangle{X: 1700, Y: 980, Width: 220, Height: 36}
	clamped := computeExpandedPinBounds(nearEdge, saved, wa)
	if clamped.X != 1520 || clamped.Y != 740 || clamped.Width != 400 || clamped.Height != 300 {
		t.Fatalf("expected edge-clamped bounds (1520,740) 400x300, got %+v", clamped)
	}
}
