package app

import (
	"image"
	"image/color"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"testing"
	"time"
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

	// Click word "Optical" directly on the Pin surface and press PrimaryMod+C
	tt.ClickAt(210, 78)
	tt.Key(primaryMod, ui.KeyC)
	if copied != "Optical" {
		t.Fatalf("expected Pin Live Text %sC to copy 'Optical', got %q", primaryModPrefix, copied)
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
	textTT.Key(primaryMod, ui.KeyC)
	if copied != "SELECT * FROM frames WHERE clarity = 100;" {
		t.Fatalf("expected %sC on text pin to copy full note, got %q", primaryModPrefix, copied)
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

func TestCollapsedPinExpandButtonClick(t *testing.T) {
	a := New()
	a.SetDarkMode(false)

	pw := &PinWindow{
		app:       a,
		kind:      pinKindText,
		noteText:  "Light Mode Pill",
		collapsed: true,
		baseW:     260,
		baseH:     120,
		scale:     1.0,
		opacity:   1.0,
	}

	tt := newFastUITester(pw.view, 220, 36)
	tt.Click("展开贴图 (H)")
	if pw.collapsed {
		t.Fatalf("expected clicking expand button on collapsed pin to expand it")
	}
}

func TestClipboardWriteHooksUniformRouting(t *testing.T) {
	a := New()
	var copiedImg []byte
	var copiedText string
	a.clipboardImageHook = func(b []byte) { copiedImg = append([]byte(nil), b...) }
	a.clipboardWriteHook = func(s string) { copiedText = s }

	src := makeSolidTestImage(64, 48, color.RGBA{R: 0x1E, G: 0x62, B: 0xF0, A: 255})
	pngBytes, err := canvas.EncodePNG(src)
	if err != nil {
		t.Fatalf("encode png: %v", err)
	}

	// PinWindow.copyImage routes through app.writeClipboardImage
	pw := &PinWindow{app: a, kind: pinKindImage, pngBytes: pngBytes}
	pw.copyImage()
	if len(copiedImg) == 0 {
		t.Fatalf("expected PinWindow.copyImage to route through app.clipboardImageHook")
	}

	// EditorState.copyComposite routes through app.writeClipboardImage
	copiedImg = nil
	ed := NewEditorState(a)
	ed.loadOwnedImage(src, pngBytes, "clip-test")
	ed.copyComposite()
	if len(copiedImg) == 0 {
		t.Fatalf("expected EditorState.copyComposite to route through app.clipboardImageHook")
	}

	// overlayPane.copyQRResult routes through app.writeClipboardText
	ov := NewTestOverlayView(a, src, canvas.ToolSelect)
	ov.pane.qrFound = true
	ov.pane.qrResult = qr.Result{Text: "https://koma.app/qr"}
	ov.pane.copyQRResult()
	if copiedText != "https://koma.app/qr" {
		t.Fatalf("expected overlayPane.copyQRResult to route through app.clipboardWriteHook, got %q", copiedText)
	}
}

func TestPinVisibilityAndClickThroughStateTransitions(t *testing.T) {
	a := New()
	a.skipPinNativeWindowForTest = true

	if a.AllPinsHidden() {
		t.Fatalf("AllPinsHidden() should be false when no pins are open")
	}
	if a.HasClickThroughPins() {
		t.Fatalf("HasClickThroughPins() should be false when no pins are open")
	}

	p1 := a.OpenColorPin(ui.RGB(0x1E, 0x62, 0xF0))
	p2 := a.OpenTextPin("concurrency check")
	if p1 == nil || p2 == nil {
		t.Fatalf("expected two pins created")
	}
	if !a.HasPins() || a.AllPinsHidden() || a.HasClickThroughPins() {
		t.Fatalf("unexpected initial pin state: hasPins=%v allHidden=%v clickThrough=%v",
			a.HasPins(), a.AllPinsHidden(), a.HasClickThroughPins())
	}

	// Hide and restore all pins
	a.SetAllPinsVisible(false)
	if !a.AllPinsHidden() {
		t.Fatalf("expected AllPinsHidden() == true after SetAllPinsVisible(false)")
	}
	a.SetAllPinsVisible(true)
	if a.AllPinsHidden() {
		t.Fatalf("expected AllPinsHidden() == false after SetAllPinsVisible(true)")
	}

	// Toggle single pin click-through and restore all
	p1.setClickThrough(true)
	if !p1.isClickThrough() || p2.isClickThrough() || !a.HasClickThroughPins() {
		t.Fatalf("expected only p1 click-through: p1=%v p2=%v any=%v",
			p1.isClickThrough(), p2.isClickThrough(), a.HasClickThroughPins())
	}
	a.RestoreAllPinsClickThrough()
	if p1.isClickThrough() || a.HasClickThroughPins() {
		t.Fatalf("expected RestoreAllPinsClickThrough to clear click-through state")
	}

	// Concurrent reads and state transitions must stay synchronized without deadlock
	var wg sync.WaitGroup
	for g := 0; g < 4; g++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for i := 0; i < 60; i++ {
				switch (id + i) % 4 {
				case 0:
					a.SetAllPinsVisible(i%2 == 0)
					_ = a.AllPinsHidden()
				case 1:
					p1.setClickThrough(i%2 == 0)
					_ = a.HasClickThroughPins()
				case 2:
					a.RestoreAllPinsClickThrough()
					_ = p2.isClickThrough()
				case 3:
					_ = a.HasPins()
					_ = a.AllPinsHidden()
					_ = a.HasClickThroughPins()
				}
			}
		}(g)
	}
	wg.Wait()

	// Final deterministic state check after concurrent stress
	a.SetAllPinsVisible(false)
	if !a.AllPinsHidden() {
		t.Fatalf("expected AllPinsHidden() == true after final hide")
	}
	p2.setClickThrough(true)
	if !a.HasClickThroughPins() {
		t.Fatalf("expected HasClickThroughPins() == true after final setClickThrough(true)")
	}
	a.RestoreAllPinsClickThrough()
	if a.HasClickThroughPins() {
		t.Fatalf("expected HasClickThroughPins() == false after final restore")
	}
}

func TestPinAspectRatioLockLifecycleAndConstraints(t *testing.T) {
	a := New()
	a.skipPinNativeWindowForTest = true

	// 1. Normal image pin locks aspect ratio by default and updates across rotate / collapse / expand.
	img := makeSolidTestImage(400, 200, color.RGBA{R: 30, G: 98, B: 240, A: 255})
	a.OpenPin(img, 0, 0, 1.0)
	pins := a.snapshotPins()
	if len(pins) != 1 {
		t.Fatalf("expected 1 pin, got %d", len(pins))
	}
	pw := pins[0]
	if !pw.isLockAspect() {
		t.Fatalf("expected new image pin to lock aspect ratio by default")
	}
	if got := pw.effectiveAspectRatio(); math.Abs(got-2.0) > 1e-6 {
		t.Fatalf("initial effectiveAspectRatio() = %.4f, want 2.0", got)
	}
	if mw, mh := pw.minWindowSize(); mw != 80 || mh != 54 {
		t.Fatalf("normal pin minWindowSize() = (%d, %d), want (80, 54)", mw, mh)
	}

	// Rotating 90 deg CW swaps natural aspect ratio from 2.0 -> 0.5.
	pw.transformImage(rotateRGBA90CW, "已旋转 90°")
	if got := pw.effectiveAspectRatio(); math.Abs(got-0.5) > 1e-6 {
		t.Fatalf("post-rotate effectiveAspectRatio() = %.4f, want 0.5", got)
	}

	// Collapsing clears aspect & min-size constraints so 36px pill height is unconstrained; expand restores both.
	pw.toggleCollapse()
	if got := pw.effectiveAspectRatio(); got != 0 {
		t.Fatalf("collapsed effectiveAspectRatio() = %.4f, want 0", got)
	}
	if mw, mh := pw.minWindowSize(); mw != 0 || mh != 0 {
		t.Fatalf("collapsed minWindowSize() = (%d, %d), want (0, 0)", mw, mh)
	}
	pw.toggleCollapse()
	if got := pw.effectiveAspectRatio(); math.Abs(got-0.5) > 1e-6 {
		t.Fatalf("expanded effectiveAspectRatio() = %.4f, want 0.5", got)
	}

	// 2. Context menu exposes checkbox "锁定纵横比" only on normal image pins and toggles per-pin lock.
	findAspectItem := func(p *PinWindow) *mygo.MenuItem {
		for _, it := range p.buildContextMenuItems() {
			if it.Label == "锁定纵横比" {
				return it
			}
		}
		return nil
	}
	item := findAspectItem(pw)
	if item == nil || item.Type != mygo.MenuItemCheckbox || !item.Checked {
		t.Fatalf("expected checked checkbox 锁定纵横比 on normal image pin, got %+v", item)
	}
	item.Click(item, nil)
	if pw.isLockAspect() || pw.effectiveAspectRatio() != 0 {
		t.Fatalf("expected clicking checkbox to unlock aspect ratio: lock=%v ratio=%.4f", pw.isLockAspect(), pw.effectiveAspectRatio())
	}
	item = findAspectItem(pw)
	if item == nil || item.Checked {
		t.Fatalf("expected unchecked 锁定纵横比 after toggle off, got %+v", item)
	}
	item.Click(item, nil)
	if !pw.isLockAspect() || math.Abs(pw.effectiveAspectRatio()-0.5) > 1e-6 {
		t.Fatalf("expected second click to re-lock aspect ratio: lock=%v ratio=%.4f", pw.isLockAspect(), pw.effectiveAspectRatio())
	}

	// 3. Tall scroll, text, and color pins stay free-resizing and omit the checkbox.
	tallPin := &PinWindow{
		app: a, kind: pinKindImage, imgW: 400, imgH: 3600, baseW: 400, baseH: 800,
		imgAspect: 9.0, tallScroll: true, lockAspect: true, scale: 1.0,
	}
	textPin := a.OpenTextPin("Free resize text note")
	colorPin := a.OpenColorPin(ui.RGB(0x1E, 0x62, 0xF0))
	for name, p := range map[string]*PinWindow{"tallScroll": tallPin, "text": textPin, "color": colorPin} {
		if got := p.effectiveAspectRatio(); got != 0 {
			t.Fatalf("%s pin effectiveAspectRatio() = %.4f, want 0", name, got)
		}
		if findAspectItem(p) != nil {
			t.Fatalf("%s pin should not show 锁定纵横比 menu item", name)
		}
	}

	// 4. Extreme-aspect strips never produce minWindowSize that forces width/height to jump larger than base size.
	wideStrip := &PinWindow{
		app: a, kind: pinKindImage, imgW: 400, imgH: 24, baseW: 400, baseH: 64,
		imgAspect: 24.0 / 400.0, lockAspect: true, scale: 1.0,
	}
	mw, mh := wideStrip.minWindowSize()
	if float64(mh)*wideStrip.effectiveAspectRatio() > wideStrip.baseW+1 {
		t.Fatalf("wide strip minWindowSize=(%d,%d) would explode width beyond baseW=%.0f at ratio=%.2f",
			mw, mh, wideStrip.baseW, wideStrip.effectiveAspectRatio())
	}
	tallStrip := &PinWindow{
		app: a, kind: pinKindImage, imgW: 24, imgH: 400, baseW: 96, baseH: 400,
		imgAspect: 400.0 / 24.0, lockAspect: true, scale: 1.0,
	}
	mw, mh = tallStrip.minWindowSize()
	if float64(mw)/tallStrip.effectiveAspectRatio() > tallStrip.baseH+1 {
		t.Fatalf("tall strip minWindowSize=(%d,%d) would explode height beyond baseH=%.0f at ratio=%.4f",
			mw, mh, tallStrip.baseH, tallStrip.effectiveAspectRatio())
	}
}

func TestPinAspectSnapBoundsAndResizeScaleSync(t *testing.T) {
	wa := mygo.Rectangle{X: 0, Y: 0, Width: 1920, Height: 1040}

	// Already proportional (within 2px): no-op.
	if _, changed := computeAspectLockedBounds(mygo.Rectangle{X: 100, Y: 100, Width: 400, Height: 300}, 4.0/3.0, 80, 54, wa); changed {
		t.Fatalf("expected proportional bounds not to snap")
	}

	// Stretched 600x200 with 4:3 image snaps cleanly to 600x450 keeping X,Y.
	snapped, changed := computeAspectLockedBounds(mygo.Rectangle{X: 120, Y: 140, Width: 600, Height: 200}, 4.0/3.0, 80, 54, wa)
	if !changed || snapped.X != 120 || snapped.Y != 140 || snapped.Width != 600 || snapped.Height != 450 {
		t.Fatalf("stretched snap = (%+v, %v), want ({120 140 600 450}, true)", snapped, changed)
	}

	// Near bottom edge: snapping taller clamps Y inside work area so bottom never clips off-screen.
	nearBottom, changed := computeAspectLockedBounds(mygo.Rectangle{X: 200, Y: 800, Width: 600, Height: 200}, 4.0/3.0, 80, 54, wa)
	if !changed || nearBottom.Y+nearBottom.Height > wa.Y+wa.Height {
		t.Fatalf("near-bottom snap exceeded work area: %+v (wa=%+v)", nearBottom, wa)
	}

	// Edge-resize scale sync keeps subsequent wheel zoom seamless instead of jumping back to 100%.
	pw := &PinWindow{
		kind:       pinKindImage,
		imgW:       400,
		imgH:       300,
		baseW:      400,
		baseH:      300,
		imgAspect:  0.75,
		scale:      1.0,
		lockAspect: true,
	}
	pw.syncScaleFromSize(800, 600)
	if math.Abs(pw.scale-2.0) > 1e-6 {
		t.Fatalf("after edge resize to 800x600, scale = %.3f, want 2.0", pw.scale)
	}
	pw.applyZoom(1.1)
	if math.Abs(pw.scale-2.2) > 1e-4 {
		t.Fatalf("after wheel zoom up from 2.0, scale = %.4f, want 2.2", pw.scale)
	}
	if pw.hudText != "220%" {
		t.Fatalf("after wheel zoom, hudText = %q, want 220%%", pw.hudText)
	}

	// Manual drag above 400% must not shrink backward when scrolling up, and steps down smoothly when scrolling down.
	pw.syncScaleFromSize(2000, 1500) // 5.0
	pw.applyZoom(1.1)
	if math.Abs(pw.scale-5.0) > 1e-4 {
		t.Fatalf("scrolling up at 500%% must not shrink scale, got %.4f", pw.scale)
	}
	pw.applyZoom(1.0 / 1.1)
	if pw.scale >= 5.0 || pw.scale < 4.4 {
		t.Fatalf("scrolling down from 500%% should step smoothly, got %.4f", pw.scale)
	}

	// Active resize suppresses hover bar temporarily and restores after window expires.
	if !pw.isActivelyResizing() {
		t.Fatalf("expected applyZoom to mark active resize window")
	}
	pw.resizingUntil = time.Now().Add(-time.Millisecond)
	if pw.isActivelyResizing() {
		t.Fatalf("expected expired resize window to clear active resize state")
	}
}

func TestPinStylesPixelFidelityCycleMenuAndTransparentCutout(t *testing.T) {
	a := New()
	a.skipPinNativeWindowForTest = true

	// Build a crisp 160x100 opaque screenshot with pure #FF3B30 red on its outer 1px perimeter
	// and #1E62F0 blue inside, so any corner clipping or painted border immediately alters edge pixels.
	const w, h = 160, 100
	edgeRed := color.RGBA{R: 0xFF, G: 0x3B, B: 0x30, A: 0xFF}
	fillBlue := color.RGBA{R: 0x1E, G: 0x62, B: 0xF0, A: 0xFF}
	src := makeSolidTestImage(w, h, fillBlue)
	for x := range w {
		src.SetRGBA(x, 0, edgeRed)
		src.SetRGBA(x, h-1, edgeRed)
	}
	for y := range h {
		src.SetRGBA(0, y, edgeRed)
		src.SetRGBA(w-1, y, edgeRed)
	}

	a.OpenPin(src, 100, 120, 1.0)
	pins := a.snapshotPins()
	if len(pins) != 1 {
		t.Fatalf("expected 1 pin, got %d", len(pins))
	}
	pw := pins[0]
	if pw.pinStyle() != PinStyleCard || !pw.effectiveHasShadow() || pw.effectiveCornerRadius() <= 0 {
		t.Fatalf("unexpected default card pin state: style=%q shadow=%v radius=%.1f",
			pw.pinStyle(), pw.effectiveHasShadow(), pw.effectiveCornerRadius())
	}

	tt := newFastUITester(pw.view, w, h)
	// Move pointer outside so idle (unhovered) rendering is tested.
	tt.Move(-20, -20)
	tt.Frame()
	if gotA := tt.Image().RGBAAt(0, 0).A; gotA != 0 {
		t.Fatalf("PinStyleCard corner (0,0) alpha = %d, want 0 (transparent rounded corner)", gotA)
	}

	// Press B -> PinStyleShadow (直角投影): sharp 90-degree corners, shadow on, zero idle border.
	tt.Key(0, ui.KeyB)
	pw.hudUntil = time.Time{} // clear transient HUD pill to inspect raw pixels cleanly
	tt.Frame()
	if pw.pinStyle() != PinStyleShadow || !pw.effectiveHasShadow() || pw.effectiveCornerRadius() != 0 {
		t.Fatalf("after 1st B: style=%q shadow=%v radius=%.1f",
			pw.pinStyle(), pw.effectiveHasShadow(), pw.effectiveCornerRadius())
	}
	for _, pt := range [][2]int{{0, 0}, {w - 1, 0}, {0, h - 1}, {w - 1, h - 1}, {w / 2, 0}, {0, h / 2}} {
		if got := tt.Image().RGBAAt(pt[0], pt[1]); got != edgeRed {
			t.Fatalf("PinStyleShadow idle pixel (%d,%d) = %+v, want exact raw %+v", pt[0], pt[1], got, edgeRed)
		}
	}

	// Press B -> PinStyleSeamless (无框原图): sharp 90-degree corners, shadow off, 100% raw pixels when idle.
	tt.Key(0, ui.KeyB)
	pw.hudUntil = time.Time{}
	tt.Frame()
	if pw.pinStyle() != PinStyleSeamless || pw.effectiveHasShadow() || pw.effectiveCornerRadius() != 0 {
		t.Fatalf("after 2nd B: style=%q shadow=%v radius=%.1f",
			pw.pinStyle(), pw.effectiveHasShadow(), pw.effectiveCornerRadius())
	}
	for _, pt := range [][2]int{{0, 0}, {w - 1, 0}, {0, h - 1}, {w - 1, h - 1}, {w / 2, 0}, {80, 50}} {
		want := edgeRed
		if pt[0] == 80 && pt[1] == 50 {
			want = fillBlue
		}
		if got := tt.Image().RGBAAt(pt[0], pt[1]); got != want {
			t.Fatalf("PinStyleSeamless idle pixel (%d,%d) = %+v, want exact raw %+v", pt[0], pt[1], got, want)
		}
	}

	// Hovering a seamless pin draws the accent boundary so camouflaged pins stay discoverable;
	// moving pointer away restores pure unmodified edge pixels.
	tt.Move(w/2, h/2)
	tt.Frame()
	if got := tt.Image().RGBAAt(w/2, 0); got == edgeRed {
		t.Fatalf("expected hovered seamless pin top edge to show accent focus hairline, still got %+v", got)
	}
	tt.Move(-20, -20)
	tt.Frame()
	if got := tt.Image().RGBAAt(w/2, 0); got != edgeRed {
		t.Fatalf("expected unhovered seamless pin top edge to restore raw %+v, got %+v", edgeRed, got)
	}

	// Collapsing a seamless pin temporarily switches effective chrome to rounded pill with shadow,
	// and expanding restores PinStyleSeamless.
	pw.toggleCollapse()
	if !pw.collapsed || !pw.effectiveHasShadow() || pw.effectiveCornerRadius() <= 0 {
		t.Fatalf("collapsed seamless pin should use rounded shadowed pill chrome")
	}
	pw.toggleCollapse()
	if pw.collapsed || pw.effectiveHasShadow() || pw.effectiveCornerRadius() != 0 {
		t.Fatalf("expanded seamless pin should restore shadowless 0-radius chrome")
	}

	// Context menu "贴图样式" submenu exposes radio options and switches style cleanly.
	var styleMenu *mygo.MenuItem
	for _, it := range pw.buildContextMenuItems() {
		if it.Label == "贴图样式" {
			styleMenu = it
			break
		}
	}
	if styleMenu == nil || len(styleMenu.Submenu) != 3 {
		t.Fatalf("expected 贴图样式 submenu with 3 radio items, got %+v", styleMenu)
	}
	if !styleMenu.Submenu[2].Checked || styleMenu.Submenu[0].Checked {
		t.Fatalf("expected 无框原图 checked in context menu")
	}
	styleMenu.Submenu[0].Click(styleMenu.Submenu[0], nil)
	if pw.pinStyle() != PinStyleCard {
		t.Fatalf("clicking 圆角卡片 radio item should switch style to PinStyleCard, got %q", pw.pinStyle())
	}

	// Transparent die-cut sticker (transparent corners + opaque center) auto-defaults to PinStyleSeamless
	// and preserves alpha=0 transparent background without dark #1C1C1E box fill.
	sticker := image.NewRGBA(image.Rect(0, 0, 120, 120))
	for y := 30; y < 90; y++ {
		for x := 30; x < 90; x++ {
			sticker.SetRGBA(x, y, fillBlue)
		}
	}
	a.OpenPin(sticker, 0, 0, 1.0)
	stickerPin := a.snapshotPins()[1]
	if stickerPin.pinStyle() != PinStyleSeamless || !stickerPin.autoCutout || !stickerPin.hasAlpha {
		t.Fatalf("expected transparent cutout sticker to auto-open as PinStyleSeamless: style=%q cutout=%v alpha=%v",
			stickerPin.pinStyle(), stickerPin.autoCutout, stickerPin.hasAlpha)
	}
	stickerTT := newFastUITester(stickerPin.view, 120, 120)
	stickerTT.Move(-20, -20)
	stickerTT.Frame()
	if gotA := stickerTT.Image().RGBAAt(10, 10).A; gotA != 0 {
		t.Fatalf("expected transparent sticker background at (10,10) to remain alpha=0, got %d", gotA)
	}
	if got := stickerTT.Image().RGBAAt(60, 60); got != fillBlue {
		t.Fatalf("expected sticker center at (60,60) = %+v, got %+v", fillBlue, got)
	}

	// Compact & tiny in-place pins render hover state cleanly without panic or overflow.
	compactTT := newFastUITester(pw.view, 92, 42)
	compactTT.Move(46, 21)
	compactTT.Frame()
	tinyTT := newFastUITester(pw.view, 48, 28)
	tinyTT.Move(24, 14)
	tinyTT.Frame()
}

func TestPinStyleSettingPersistenceLivePropagationAndUI(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "pin_style.json")

	a := New()
	a.SetSettingsPath(cfgPath)
	a.skipPinNativeWindowForTest = true
	if got := a.PinStyle(); got != PinStyleCard {
		t.Fatalf("default PinStyle() = %q, want %q", got, PinStyleCard)
	}

	// Open a normal screenshot pin and a transparent cutout sticker pin.
	opaqueImg := makeSolidTestImage(240, 160, color.RGBA{R: 30, G: 98, B: 240, A: 255})
	a.OpenPin(opaqueImg, 0, 0, 1.0)
	sticker := image.NewRGBA(image.Rect(0, 0, 100, 100))
	for y := 25; y < 75; y++ {
		for x := 25; x < 75; x++ {
			sticker.SetRGBA(x, y, color.RGBA{R: 255, G: 255, B: 255, A: 255})
		}
	}
	a.OpenPin(sticker, 0, 0, 1.0)
	pins := a.snapshotPins()
	normalPin, stickerPin := pins[0], pins[1]

	// Switch global PinStyle via headless Settings UI dropdown ("选择贴图样式" -> "无框原图").
	ed := NewEditorState(a)
	ed.OpenSettings()
	tt := newFastUITester(ed.View, 1220, 820)
	if err := tt.Click("选择贴图样式"); err != nil {
		t.Fatalf("open 选择贴图样式 select failed: %v", err)
	}
	if err := tt.Click("无框原图"); err != nil {
		t.Fatalf("select 无框原图 option failed: %v", err)
	}
	if got := a.PinStyle(); got != PinStyleSeamless {
		t.Fatalf("after UI select, PinStyle() = %q, want %q", got, PinStyleSeamless)
	}
	if got := normalPin.pinStyle(); got != PinStyleSeamless {
		t.Fatalf("expected open normal pin to update live to %q, got %q", PinStyleSeamless, got)
	}

	// Changing global PinStyle back to Straight Shadow keeps auto-cutout sticker seamless.
	a.SetPinStyle(PinStyleShadow)
	if normalPin.pinStyle() != PinStyleShadow {
		t.Fatalf("expected normal pin to update to PinStyleShadow, got %q", normalPin.pinStyle())
	}
	if stickerPin.pinStyle() != PinStyleSeamless {
		t.Fatalf("expected auto-cutout sticker pin to remain PinStyleSeamless, got %q", stickerPin.pinStyle())
	}

	// Reload persisted PinStyleShadow from disk.
	b := New()
	b.SetSettingsPath(cfgPath)
	if err := b.LoadSettings(); err != nil {
		t.Fatalf("LoadSettings failed: %v", err)
	}
	if got := b.PinStyle(); got != PinStyleShadow {
		t.Fatalf("reloaded PinStyle() = %q, want %q", got, PinStyleShadow)
	}

	// Legacy settings.json without pin_style falls back cleanly to PinStyleCard.
	legacyPath := filepath.Join(dir, "legacy.json")
	if err := os.WriteFile(legacyPath, []byte(`{"save_format":"png"}`), 0o644); err != nil {
		t.Fatalf("write legacy settings: %v", err)
	}
	leg := New()
	leg.SetSettingsPath(legacyPath)
	if err := leg.LoadSettings(); err != nil {
		t.Fatalf("LoadSettings(legacy) failed: %v", err)
	}
	if got := leg.PinStyle(); got != PinStyleCard {
		t.Fatalf("legacy PinStyle() = %q, want %q", got, PinStyleCard)
	}
}

// TestRoundedPinViewsKeepAllFourOuterCornersTransparent guarantees every rounded pin
// surface (image card, collapsed pill, color swatch, text note, translate card) leaves
// all four outer corner pixels alpha=0 so DirectComposition windows on Windows 10 (where
// DWM cannot round HWND corners) never expose square corner artifacts.
func TestRoundedPinViewsKeepAllFourOuterCornersTransparent(t *testing.T) {
	a := New()
	img := makeSolidTestImage(180, 120, color.RGBA{R: 30, G: 98, B: 240, A: 255})
	pngBytes, err := canvas.EncodePNG(img)
	if err != nil {
		t.Fatalf("encode png: %v", err)
	}

	cases := []struct {
		name string
		w, h int
		pw   *PinWindow
	}{
		{
			name: "image_card",
			w:    180,
			h:    120,
			pw: &PinWindow{
				app: a, kind: pinKindImage, pngBytes: pngBytes, bmp: ui.NewBitmap(img),
				imgW: 180, imgH: 120, baseW: 180, baseH: 120, imgAspect: 120.0 / 180.0,
				scale: 1, opacity: 1, style: PinStyleCard,
			},
		},
		{
			name: "collapsed_pill",
			w:    220,
			h:    36,
			pw: &PinWindow{
				app: a, kind: pinKindImage, pngBytes: pngBytes, bmp: ui.NewBitmap(img),
				imgW: 180, imgH: 120, collapsed: true, scale: 1, opacity: 1, style: PinStyleCard,
			},
		},
		{
			name: "color_card",
			w:    248,
			h:    174,
			pw: &PinWindow{
				app: a, kind: pinKindColor, swatchColor: ui.RGB(0x1E, 0x62, 0xF0),
				baseW: 248, baseH: 174, scale: 1, opacity: 1, style: PinStyleCard,
			},
		},
		{
			name: "text_card",
			w:    280,
			h:    140,
			pw: &PinWindow{
				app: a, kind: pinKindText, noteText: "Hello Koma rounded note",
				noteFontSize: 13.5, baseW: 280, baseH: 140, scale: 1, opacity: 1, style: PinStyleCard,
			},
		},
		{
			name: "translate_card",
			w:    340,
			h:    180,
			pw: &PinWindow{
				app: a, kind: pinKindTranslate, txTranslated: "你好，世界", txSource: "Hello, world",
				txDirLabel: "EN → ZH", noteFontSize: 13.5, baseW: 340, baseH: 180,
				scale: 1, opacity: 1, style: PinStyleCard,
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tt := newFastUITester(tc.pw.view, tc.w, tc.h)
			tt.Move(-20, -20)
			tt.Frame()
			gotImg := tt.Image()
			for _, pt := range [][2]int{{0, 0}, {tc.w - 1, 0}, {0, tc.h - 1}, {tc.w - 1, tc.h - 1}} {
				if gotA := gotImg.RGBAAt(pt[0], pt[1]).A; gotA != 0 {
					t.Fatalf("%s corner (%d,%d) alpha = %d, want 0", tc.name, pt[0], pt[1], gotA)
				}
			}
		})
	}
}

func TestNeedsPinWindowChromeRebuildMatrix(t *testing.T) {
	cases := []struct {
		name           string
		roundedShadow  bool
		prevNativeShad bool
		nextNativeShad bool
		want           bool
	}{
		{"Win11/macOS shadow off->on stays in place", true, false, true, false},
		{"Win11/macOS shadow on->off stays in place", true, true, false, false},
		{"Win10 Card->Seamless (false->false) stays in place", false, false, false, false},
		{"Win10 Shadow->Shadow (true->true) stays in place", false, true, true, false},
		{"Win10 Card->Shadow (false->true) rebuilds HWND cleanly", false, false, true, true},
		{"Win10 Shadow->Card/Seamless (true->false) rebuilds HWND cleanly", false, true, false, true},
	}
	for _, tc := range cases {
		if got := needsPinWindowChromeRebuild(tc.roundedShadow, tc.prevNativeShad, tc.nextNativeShad); got != tc.want {
			t.Errorf("%s: got %v, want %v", tc.name, got, tc.want)
		}
	}
}
