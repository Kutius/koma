package app

import (
	"image"
	"image/color"
	"testing"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"koma/internal/winapi"
)

func makeDualMonitorTestSession(t *testing.T) (*overlaySession, *overlayPane, *overlayPane, *ui.Tester, *ui.Tester) {
	t.Helper()
	a := New()
	// Two monitors side-by-side with different resolutions & DPIs, plus a window
	// ("SpanApp") straddling the shared monitor edge (reproducing Issue #2).
	leftMon := winapi.Monitor{
		Handle:     0x1001,
		DeviceName: `\\.\DISPLAY2`,
		Bounds:     image.Rect(-1000, 0, 0, 600),
		DPI:        120,
		Scale:      1.25,
		Primary:    false,
	}
	rightMon := winapi.Monitor{
		Handle:     0x1002,
		DeviceName: `\\.\DISPLAY1`,
		Bounds:     image.Rect(0, 0, 1200, 800),
		DPI:        144,
		Scale:      1.5,
		Primary:    true,
	}
	leftDisp := mygo.Display{
		ID:          int64(leftMon.Handle),
		Label:       leftMon.DeviceName,
		Bounds:      mygo.Rectangle{X: -800, Y: 0, Width: 800, Height: 480},
		ScaleFactor: 1.25,
		Primary:     false,
	}
	rightDisp := mygo.Display{
		ID:          int64(rightMon.Handle),
		Label:       rightMon.DeviceName,
		Bounds:      mygo.Rectangle{X: 0, Y: 0, Width: 800, Height: 533},
		ScaleFactor: 1.5,
		Primary:     true,
	}

	spanningWins := []winapi.WindowInfo{
		{
			Handle: 0xABCD,
			Title:  "SpanApp",
			Bounds: image.Rect(-600, 60, 600, 500),
		},
	}

	leftCap := winapi.MonitorCapture{
		Monitor: leftMon,
		Image:   makeSolidTestImage(1000, 600, color.RGBA{R: 220, G: 225, B: 235, A: 255}),
	}
	rightCap := winapi.MonitorCapture{
		Monitor: rightMon,
		Image:   makeSolidTestImage(1200, 800, color.RGBA{R: 215, G: 230, B: 220, A: 255}),
	}

	sess := newOverlaySession(a, captureModeArea)
	pLeft := newOverlayPane(sess, leftDisp, leftCap, spanningWins)
	pRight := newOverlayPane(sess, rightDisp, rightCap, spanningWins)
	sess.panes = []*overlayPane{pLeft, pRight}

	tLeft := newFastUITester(pLeft.view, leftDisp.Bounds.Width, leftDisp.Bounds.Height)
	tRight := newFastUITester(pRight.view, rightDisp.Bounds.Width, rightDisp.Bounds.Height)
	return sess, pLeft, pRight, tLeft, tRight
}

func TestMultiMonitorOverlaySingleActiveHoverAndSelection(t *testing.T) {
	sess, pLeft, pRight, tLeft, tRight := makeDualMonitorTestSession(t)

	if len(pLeft.localWins) != 1 || len(pRight.localWins) != 1 {
		t.Fatalf("expected spanning window in both panes, got left=%d right=%d", len(pLeft.localWins), len(pRight.localWins))
	}

	// 1. Hover spanning window on Left monitor (inside local rect x:[320..800], y:[48..400]).
	tLeft.Move(500, 200)
	if !pLeft.mouseInside || pLeft.hoveredWinIdx != 0 {
		t.Fatalf("expected left pane hovered on spanning window, got mouseInside=%v hoveredWinIdx=%d", pLeft.mouseInside, pLeft.hoveredWinIdx)
	}
	if pRight.mouseInside || pRight.hoveredWinIdx != -1 {
		t.Fatalf("expected right pane idle while hovering left, got mouseInside=%v hoveredWinIdx=%d", pRight.mouseInside, pRight.hoveredWinIdx)
	}

	// Capture veiled pixel brightness on left pane while snapped (inside window = bright, outside = veiled).
	leftSnapped := tLeft.Image()
	cInsideSnapped := leftSnapped.RGBAAt(500, 200)

	// 2. Move cursor across monitor edge onto Right monitor over the same spanning window
	// (x:[0..400], y:[40..333]), even without an explicit PointerLeave on left monitor.
	tRight.Move(200, 180)
	if pLeft.mouseInside || pLeft.hoveredWinIdx != -1 || pLeft.hadSnapTarget {
		t.Fatalf("expected left pane hover state cleared on cross-monitor move, got mouseInside=%v hoveredWinIdx=%d hadSnapTarget=%v",
			pLeft.mouseInside, pLeft.hoveredWinIdx, pLeft.hadSnapTarget)
	}
	if !pRight.mouseInside || pRight.hoveredWinIdx != 0 {
		t.Fatalf("expected right pane hovered on spanning window, got mouseInside=%v hoveredWinIdx=%d", pRight.mouseInside, pRight.hoveredWinIdx)
	}

	// Re-rendering left monitor must show a uniform dim veil (no lingering bright cutout/selection box).
	tLeft.Frame()
	leftCleared := tLeft.Image()
	cInsideCleared := leftCleared.RGBAAt(500, 200)
	if cInsideCleared.R >= cInsideSnapped.R-30 {
		t.Fatalf("expected left monitor cutout to dim after cursor moved to right monitor: snapped=%v cleared=%v", cInsideSnapped, cInsideCleared)
	}

	// 3. Single-click snap-select on Right monitor works cleanly.
	tRight.ClickAt(200, 180)
	if !pRight.hasSelection {
		t.Fatalf("expected single-click snap selection on right monitor")
	}
	if pLeft.hasSelection {
		t.Fatalf("expected left monitor to remain without selection")
	}

	// 4. Moving mouse over Left monitor while Right monitor owns a selection must NOT
	// display a second snap box or loupe on Left monitor, and must preserve Right's selection.
	tLeft.Move(500, 200)
	if !pRight.hasSelection {
		t.Fatalf("hovering left monitor must not clear right monitor's selection")
	}
	if pLeft.mouseInside || pLeft.hoveredWinIdx != -1 || pLeft.hasSelection {
		t.Fatalf("left monitor must stay suppressed while right owns selection, got mouseInside=%v hoveredWinIdx=%d hasSelection=%v",
			pLeft.mouseInside, pLeft.hoveredWinIdx, pLeft.hasSelection)
	}

	// 5. Right-clicking Left monitor cancels Right monitor's selection (instead of closing session)
	// and activates hover on Left monitor.
	tLeft.RightClickAt(500, 200)
	if sess.isClosed() {
		t.Fatalf("right-clicking another monitor while a selection exists should reset selection, not close session")
	}
	if pRight.hasSelection {
		t.Fatalf("expected right monitor selection cleared after right-click on left monitor")
	}
	if !pLeft.mouseInside || pLeft.hoveredWinIdx != 0 {
		t.Fatalf("expected left monitor hover activated after resetting right selection, got mouseInside=%v hoveredWinIdx=%d", pLeft.mouseInside, pLeft.hoveredWinIdx)
	}

	// 6. Dragging a new selection on Right monitor while Left has a selection clears Left's selection.
	tLeft.ClickAt(500, 200)
	if !pLeft.hasSelection {
		t.Fatalf("expected snap selection on left monitor")
	}
	tRight.Press(100, 100)
	tRight.Move(340, 260)
	tRight.Release(340, 260)
	if pLeft.hasSelection {
		t.Fatalf("expected left monitor selection cleared when dragging new selection on right monitor")
	}
	if !pRight.hasSelection {
		t.Fatalf("expected right monitor to own the newly dragged selection")
	}

	// 7. Moving pointer outside monitor bounds (WM_MOUSELEAVE equivalent) clears hover visuals.
	tRight.RightClickAt(200, 180)
	tRight.Move(200, 180)
	if !pRight.mouseInside || pRight.hoveredWinIdx != 0 {
		t.Fatalf("expected right monitor hovered before leaving bounds")
	}
	tRight.Move(-20, -20)
	tRight.Frame()
	if pRight.mouseInside || pRight.hoveredWinIdx != -1 || pRight.hadSnapTarget {
		t.Fatalf("expected pointer leave to clear right monitor hover state, got mouseInside=%v hoveredWinIdx=%d hadSnapTarget=%v",
			pRight.mouseInside, pRight.hoveredWinIdx, pRight.hadSnapTarget)
	}
}

func TestMultiMonitorOverlayPreSelectionPrefsSync(t *testing.T) {
	sess, pLeft, pRight, tLeft, tRight := makeDualMonitorTestSession(t)

	tLeft.Move(500, 200)
	tLeft.Key(0, ui.KeySpace)
	if sess.snapEnabled || pLeft.isSnapEnabled() || pRight.isSnapEnabled() {
		t.Fatalf("expected Space to disable snap on all monitors, got sess=%v left=%v right=%v",
			sess.snapEnabled, pLeft.isSnapEnabled(), pRight.isSnapEnabled())
	}
	if pLeft.hoveredWinIdx != -1 || pRight.hoveredWinIdx != -1 || len(pLeft.snapStack) != 0 || len(pRight.snapStack) != 0 {
		t.Fatalf("expected Space disabling snap to clear derived snap caches across panes")
	}

	tLeft.Key(0, ui.KeyTab)
	if sess.colorFmt != 1 || pLeft.currentColorFmt() != 1 || pRight.currentColorFmt() != 1 {
		t.Fatalf("expected Tab to share colorFmt=1 across monitors, got sess=%d left=%d right=%d",
			sess.colorFmt, pLeft.currentColorFmt(), pRight.currentColorFmt())
	}

	tRight.Move(200, 180)
	tRight.Key(0, ui.KeyM)
	if !sess.rulerMode || !pLeft.isRulerMode() || !pRight.isRulerMode() {
		t.Fatalf("expected M to share rulerMode across monitors, got sess=%v left=%v right=%v",
			sess.rulerMode, pLeft.isRulerMode(), pRight.isRulerMode())
	}
}

func TestMatchDisplaysToCapturesPrefersHandleAndDeviceName(t *testing.T) {
	displays := []mygo.Display{
		{
			ID:          0x2002,
			Label:       `\\.\DISPLAY2`,
			Bounds:      mygo.Rectangle{X: -2048, Y: 0, Width: 2048, Height: 1280},
			ScaleFactor: 1.25,
			Primary:     false,
		},
		{
			ID:          0x2001,
			Label:       `\\.\DISPLAY1`,
			Bounds:      mygo.Rectangle{X: 0, Y: 0, Width: 1920, Height: 1080},
			ScaleFactor: 2.0,
			Primary:     true,
		},
	}
	captures := []winapi.MonitorCapture{
		{
			Monitor: winapi.Monitor{
				Handle:     0x2001,
				DeviceName: `\\.\DISPLAY1`,
				Bounds:     image.Rect(0, 0, 3840, 2160),
				DPI:        192,
				Scale:      2.0,
				Primary:    true,
			},
		},
		{
			Monitor: winapi.Monitor{
				Handle:     0x2002,
				DeviceName: `\\.\DISPLAY2`,
				Bounds:     image.Rect(-2560, 0, 0, 1600),
				DPI:        120,
				Scale:      1.25,
				Primary:    false,
			},
		},
	}

	pairs := matchDisplaysToCaptures(displays, captures)
	if len(pairs) != 2 {
		t.Fatalf("expected 2 matched pairs, got %d", len(pairs))
	}
	if pairs[0].display.ID != 0x2002 || pairs[0].capture.Monitor.Handle != 0x2002 {
		t.Fatalf("pair 0 mismatch: display=%x capture=%x", pairs[0].display.ID, pairs[0].capture.Monitor.Handle)
	}
	if pairs[1].display.ID != 0x2001 || pairs[1].capture.Monitor.Handle != 0x2001 {
		t.Fatalf("pair 1 mismatch: display=%x capture=%x", pairs[1].display.ID, pairs[1].capture.Monitor.Handle)
	}
}
