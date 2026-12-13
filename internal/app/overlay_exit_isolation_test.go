package app

import (
	"image"
	"image/color"
	"testing"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"koma/internal/canvas"
	"koma/internal/winapi"
)

func makePreSelectionOverlayTester(t *testing.T) (*App, *overlaySession, *overlayPane, *ui.Tester) {
	t.Helper()
	a := New()
	img := makeSolidTestImage(960, 600, color.RGBA{R: 48, G: 112, B: 210, A: 255})
	mon := winapi.Monitor{
		Handle:     0x3001,
		DeviceName: `\\.\DISPLAY1`,
		Bounds:     image.Rect(0, 0, 960, 600),
		DPI:        96,
		Scale:      1,
		Primary:    true,
	}
	disp := mygo.Display{
		ID:          int64(mon.Handle),
		Label:       mon.DeviceName,
		Bounds:      mygo.Rectangle{X: 0, Y: 0, Width: 960, Height: 600},
		ScaleFactor: 1,
		Primary:     true,
	}
	sess := newOverlaySession(a, captureModeArea)
	pane := newOverlayPane(sess, disp, winapi.MonitorCapture{Monitor: mon, Image: img}, nil)
	sess.panes = []*overlayPane{pane}
	sess.hoverPane = pane
	tt := newFastUITester(pane.view, 960, 600)
	return a, sess, pane, tt
}

// TestOverlayRightClickExitWaitsForRelease verifies Issue #6: right-clicking to exit
// capture must keep the overlay alive on WM_RBUTTONDOWN so it holds mouse capture and
// swallows WM_RBUTTONUP (preventing the underlying window's WM_CONTEXTMENU), closing
// only on InputPointerUp.
func TestOverlayRightClickExitWaitsForRelease(t *testing.T) {
	_, sess, pane, tt := makePreSelectionOverlayTester(t)

	// 1. Pre-selection right-button press must arm exit without closing yet.
	tt.PressButton(1, 300, 240)
	if sess.isClosed() {
		t.Fatalf("overlay closed on right-button DOWN; WM_RBUTTONUP would leak and open underlying context menu")
	}
	if !pane.pendingRightExit {
		t.Fatalf("expected pendingRightExit to be armed on right-button DOWN")
	}

	// 2. Releasing right button closes the overlay cleanly after swallowing WM_RBUTTONUP.
	tt.ReleaseButton(1, 300, 240)
	if !sess.isClosed() {
		t.Fatalf("expected overlay to close on right-button UP")
	}
}

// TestOverlayRightClickClearsSelectionWithoutClosingOnRelease ensures a single right-click
// while a selection exists resets the selection on down and does NOT also close the overlay
// on the paired release.
func TestOverlayRightClickClearsSelectionWithoutClosingOnRelease(t *testing.T) {
	_, sess, pane, tt := makePreSelectionOverlayTester(t)

	// Drag a selection box.
	tt.Press(120, 100)
	tt.Move(420, 320)
	tt.Release(420, 320)
	if !pane.hasSelection {
		t.Fatalf("expected selection after drag")
	}

	// First right-click clears selection only (must stay open through both down and up).
	tt.PressButton(1, 260, 200)
	if pane.hasSelection {
		t.Fatalf("expected right-click to clear selection")
	}
	if sess.isClosed() {
		t.Fatalf("clearing selection via right-click must not close overlay")
	}
	tt.ReleaseButton(1, 260, 200)
	if sess.isClosed() {
		t.Fatalf("releasing the selection-clearing right-click must not also close overlay")
	}

	// Second right-click (now with no selection) waits for release before closing.
	tt.PressButton(1, 260, 200)
	if sess.isClosed() {
		t.Fatalf("second right-button DOWN must not close overlay before release")
	}
	tt.ReleaseButton(1, 260, 200)
	if !sess.isClosed() {
		t.Fatalf("second right-button UP must close overlay")
	}
}

// TestOverlayEscapeExitWaitsForKeyUp verifies Issue #6 for Escape: the overlay must
// remain open through WM_KEYDOWN and any held key-repeat WM_KEYDOWN so WM_KEYUP
// never leaks to the underlying window, closing only on KeyUp (both before selection
// and after selecting + interacting with the floating toolbar).
func TestOverlayEscapeExitWaitsForKeyUp(t *testing.T) {
	t.Run("PreSelectionAndRepeat", func(t *testing.T) {
		_, sess, _, tt := makePreSelectionOverlayTester(t)

		tt.KeyDown(ui.KeyEscape)
		if sess.isClosed() {
			t.Fatalf("overlay closed on Escape KeyDown; WM_KEYUP would leak to underlying window")
		}
		tt.KeyRepeat(0, ui.KeyEscape)
		if sess.isClosed() {
			t.Fatalf("overlay closed on held Escape KeyRepeat; release would leak to underlying window")
		}
		tt.KeyUp(ui.KeyEscape)
		if !sess.isClosed() {
			t.Fatalf("expected overlay to close on Escape KeyUp")
		}
	})

	t.Run("WithSelectionAfterToolbarClick", func(t *testing.T) {
		a := New()
		ov := NewTestOverlayView(a, GenerateSampleCanvas(), canvas.ToolSelect)
		tt := newFastUITester(ov.View, 1280, 720)

		if err := tt.Click("矩形"); err != nil {
			t.Fatalf("click toolbar tool button failed: %v", err)
		}
		if ov.ActiveTool() != canvas.ToolRect {
			t.Fatalf("expected ToolRect after toolbar click, got %v", ov.ActiveTool())
		}

		tt.KeyDown(ui.KeyEscape)
		if ov.Closed() {
			t.Fatalf("overlay closed on Escape KeyDown after toolbar interaction")
		}
		tt.KeyUp(ui.KeyEscape)
		if !ov.Closed() {
			t.Fatalf("expected overlay to close on Escape KeyUp after toolbar interaction")
		}
	})

	t.Run("BlurFlushesPendingKeyClose", func(t *testing.T) {
		_, sess, pane, tt := makePreSelectionOverlayTester(t)

		tt.KeyDown(ui.KeyEscape)
		if sess.isClosed() {
			t.Fatalf("overlay must stay open until release or blur")
		}
		pane.flushPendingKeyClose()
		if !sess.isClosed() {
			t.Fatalf("expected window blur fallback to finalize pending key close")
		}
	})
}

// TestOverlayDoubleClickAndKeyboardCommitWaitForRelease ensures double-click copy,
// Enter copy, and pre-selection color-pick C also wait for their paired release so
// WM_LBUTTONUP / WM_KEYUP never penetrate the underlying window.
func TestOverlayDoubleClickAndKeyboardCommitWaitForRelease(t *testing.T) {
	t.Run("DoubleClickCopyWaitsForPointerUp", func(t *testing.T) {
		a := New()
		var copiedPNG []byte
		a.clipboardImageHook = func(b []byte) { copiedPNG = b }
		ov := NewTestOverlayView(a, GenerateSampleCanvas(), canvas.ToolSelect)
		tt := newFastUITester(ov.View, 1280, 720)
		x0, y0, x1, y1 := ov.SelectionBounds()
		cx, cy := (x0+x1)/2, (y0+y1)/2

		// First click inside selection, then press for second click (WM_LBUTTONDBLCLK).
		tt.ClickAt(cx, cy)
		tt.PressButton(0, cx, cy)
		if ov.Closed() || len(copiedPNG) > 0 {
			t.Fatalf("double-click copy closed on PointerDown; WM_LBUTTONUP would leak to underlying window")
		}
		tt.ReleaseButton(0, cx, cy)
		if !ov.Closed() || len(copiedPNG) == 0 {
			t.Fatalf("expected double-click copy to commit and close on PointerUp (closed=%v bytes=%d)", ov.Closed(), len(copiedPNG))
		}
	})

	t.Run("EnterCopyWaitsForKeyUp", func(t *testing.T) {
		a := New()
		var copiedPNG []byte
		a.clipboardImageHook = func(b []byte) { copiedPNG = b }
		ov := NewTestOverlayView(a, GenerateSampleCanvas(), canvas.ToolSelect)
		tt := newFastUITester(ov.View, 1280, 720)

		tt.KeyDown(ui.KeyEnter)
		if ov.Closed() || len(copiedPNG) > 0 {
			t.Fatalf("Enter copy closed on KeyDown; WM_KEYUP would leak to underlying window")
		}
		tt.KeyUp(ui.KeyEnter)
		if !ov.Closed() || len(copiedPNG) == 0 {
			t.Fatalf("expected Enter copy to commit and close on KeyUp (closed=%v bytes=%d)", ov.Closed(), len(copiedPNG))
		}
	})

	t.Run("ColorPickCWaitsForKeyUp", func(t *testing.T) {
		a, sess, _, tt := makePreSelectionOverlayTester(t)
		var copied string
		a.clipboardWriteHook = func(s string) { copied = s }

		tt.Move(200, 150)
		tt.KeyDown(ui.KeyC)
		if sess.isClosed() {
			t.Fatalf("color-pick C closed on KeyDown; WM_KEYUP would leak to underlying window")
		}
		tt.KeyUp(ui.KeyC)
		if !sess.isClosed() {
			t.Fatalf("expected color-pick C to close on KeyUp")
		}
		if copied != "#3070D2" {
			t.Fatalf("expected copied HEX #3070D2, got %q", copied)
		}
	})
}

func TestPinWindowEscapeWaitsForKeyUp(t *testing.T) {
	pw := &PinWindow{
		bmp:       ui.NewBitmap(GenerateSampleCanvas()),
		baseW:     240,
		baseH:     160,
		imgAspect: 160.0 / 240.0,
		scale:     1.0,
		opacity:   1.0,
	}
	tt := newFastUITester(pw.view, 240, 160)

	tt.KeyDown(ui.KeyEscape)
	if !pw.pendingEscClose {
		t.Fatalf("expected PinWindow Escape KeyDown to arm pendingEscClose")
	}
	tt.KeyUp(ui.KeyEscape)
	if pw.pendingEscClose {
		t.Fatalf("expected PinWindow Escape KeyUp to consume pendingEscClose")
	}
}
