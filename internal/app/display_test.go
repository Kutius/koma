package app

import (
	"testing"

	"github.com/egoist/mygo"
)

func testMixedDPIDisplays() (left, primary, portrait mygo.Display) {
	left = mygo.Display{
		ID:          0x201,
		Label:       `\\.\DISPLAY2`,
		Bounds:      mygo.Rectangle{X: -1920, Y: 0, Width: 1920, Height: 1080},
		WorkArea:    mygo.Rectangle{X: -1920, Y: 0, Width: 1920, Height: 1040},
		ScaleFactor: 2.0,
		Primary:     false,
	}
	primary = mygo.Display{
		ID:          0x202,
		Label:       `\\.\DISPLAY1`,
		Bounds:      mygo.Rectangle{X: 0, Y: 0, Width: 1280, Height: 720},
		WorkArea:    mygo.Rectangle{X: 0, Y: 0, Width: 1280, Height: 680},
		ScaleFactor: 1.5,
		Primary:     true,
	}
	portrait = mygo.Display{
		ID:          0x203,
		Label:       `\\.\DISPLAY3`,
		Bounds:      mygo.Rectangle{X: 1280, Y: 0, Width: 720, Height: 1280},
		WorkArea:    mygo.Rectangle{X: 1280, Y: 0, Width: 720, Height: 1240},
		ScaleFactor: 1.0,
		Primary:     false,
	}
	return left, primary, portrait
}

func TestDisplayNearestPointMixedDPI(t *testing.T) {
	left, primary, portrait := testMixedDPIDisplays()
	displays := []mygo.Display{left, primary, portrait}

	if got := displayNearestPoint(displays, mygo.Point{X: -500, Y: 400}); got.ID != left.ID {
		t.Fatalf("expected left display, got 0x%x", got.ID)
	}
	if got := displayNearestPoint(displays, mygo.Point{X: 640, Y: 360}); got.ID != primary.ID {
		t.Fatalf("expected primary display, got 0x%x", got.ID)
	}
	if got := displayNearestPoint(displays, mygo.Point{X: 1600, Y: 900}); got.ID != portrait.ID {
		t.Fatalf("expected portrait display, got 0x%x", got.ID)
	}
	// Cursor rounded onto the exact outer right edge must still snap to portrait.
	if got := displayNearestPoint(displays, mygo.Point{X: 2000, Y: 500}); got.ID != portrait.ID {
		t.Fatalf("expected edge point to snap to portrait display, got 0x%x", got.ID)
	}
	// Cursor below primary work area snaps to primary (not left or portrait).
	if got := displayNearestPoint(displays, mygo.Point{X: 600, Y: 800}); got.ID != primary.ID {
		t.Fatalf("expected below-primary point to snap to primary, got 0x%x", got.ID)
	}
}

func TestHUDAndOCRPositionsAcrossMonitors(t *testing.T) {
	left, _, portrait := testMixedDPIDisplays()

	// Toast HUD on negative-X secondary display stays bottom-centered inside its work area.
	tx, ty := toastHUDPosition(displayWorkArea(left), 380, 68)
	if tx != -1920+(1920-380)/2 || ty != 1040-68-28 {
		t.Fatalf("unexpected left monitor toast pos: (%d, %d)", tx, ty)
	}

	// Toast HUD on narrow screen stays clamped cleanly inside work area.
	narrow := mygo.Rectangle{X: 1280, Y: 0, Width: 360, Height: 600}
	ntx, nty := toastHUDPosition(narrow, 380, 68)
	if ntx != 1280 || nty < narrow.Y || nty+68 > narrow.Y+narrow.Height {
		t.Fatalf("narrow screen toast pos out of bounds: (%d, %d) for %+v", ntx, nty, narrow)
	}

	// Delay countdown HUD on portrait secondary display sits at its top-right corner.
	dx, dy := delayHUDPosition(displayWorkArea(portrait), 196, 66)
	if dx != 1280+720-196-24 || dy != 24 {
		t.Fatalf("unexpected portrait delay HUD pos: (%d, %d)", dx, dy)
	}

	// Centered OCR window on left secondary display centers inside negative-X work area.
	ox, oy := centeredWindowPosition(displayWorkArea(left), 480, 380)
	if ox != -1920+(1920-480)/2 || oy != (1040-380)/2 {
		t.Fatalf("unexpected left monitor OCR pos: (%d, %d)", ox, oy)
	}
}

func TestComputePinPlacementMixedDPI(t *testing.T) {
	left, primary, portrait := testMixedDPIDisplays()

	// 1. Auto-placed clipboard pin on 200% left monitor uses left monitor's scale and centers in its WorkArea.
	auto := computePinPlacement(1600, 1000, 0, 0, false, 0, left)
	if auto.scale != 2.0 {
		t.Fatalf("expected left monitor scale 2.0, got %.2f", auto.scale)
	}
	if auto.winW != 800 || auto.winH != 500 {
		t.Fatalf("expected 800x500 DIP pin on 200%% display, got %dx%d", auto.winW, auto.winH)
	}
	wantX := left.WorkArea.X + (left.WorkArea.Width-800)/2
	wantY := left.WorkArea.Y + (left.WorkArea.Height-500)/2
	if auto.x != wantX || auto.y != wantY {
		t.Fatalf("expected centered pin at (%d, %d), got (%d, %d)", wantX, wantY, auto.x, auto.y)
	}

	// 2. Explicit overlay pin on left monitor keeps exact alignment over selection.
	explicit := computePinPlacement(1200, 800, -1720, 150, true, 2.0, left)
	if explicit.x != -1720 || explicit.y != 150 || explicit.winW != 600 || explicit.winH != 400 {
		t.Fatalf("expected aligned explicit pin (-1720,150 600x400), got (%d,%d %dx%d)",
			explicit.x, explicit.y, explicit.winW, explicit.winH)
	}

	// 3. Explicit tall scrolling pin on portrait monitor enables tallScroll and stays inside portrait WorkArea (above taskbar).
	tall := computePinPlacement(500, 4000, 1320, 600, true, 1.0, portrait)
	if !tall.tallScroll {
		t.Fatalf("expected tallScroll enabled for 500x4000 pin")
	}
	if tall.y+tall.winH > portrait.WorkArea.Y+portrait.WorkArea.Height {
		t.Fatalf("tall pin bottom %d exceeded portrait work area bottom %d",
			tall.y+tall.winH, portrait.WorkArea.Y+portrait.WorkArea.Height)
	}

	// 4. Oversized pin on smaller primary display shrinks proportionally to 78% of primary WorkArea.
	big := computePinPlacement(3000, 2000, 0, 0, false, 0, primary)
	if big.winW > int(float64(primary.WorkArea.Width)*0.78)+1 || big.winH > int(float64(primary.WorkArea.Height)*0.78)+1 {
		t.Fatalf("expected pin to fit inside 78%% of primary WorkArea (%+v), got %dx%d", primary.WorkArea, big.winW, big.winH)
	}

	// 5. Small explicit in-place overlay pin (72x36 DIP button = 144x72 px @ 200%) keeps exact 1:1 DIP size
	// without stretching or warping to 96x64.
	smallInPlace := computePinPlacement(144, 72, -1600, 300, true, 2.0, left)
	if smallInPlace.winW != 72 || smallInPlace.winH != 36 || smallInPlace.x != -1600 || smallInPlace.y != 300 {
		t.Fatalf("expected small in-place pin (-1600,300 72x36), got (%d,%d %dx%d)",
			smallInPlace.x, smallInPlace.y, smallInPlace.winW, smallInPlace.winH)
	}

	// 6. Small clipboard badge (48x24 DIP = 2:1 aspect) scales up proportionally to 96x48 instead of warping to 96x64.
	smallClip := computePinPlacement(96, 48, 0, 0, false, 2.0, left)
	if smallClip.winW != 96 || smallClip.winH != 48 {
		t.Fatalf("expected proportional 96x48 clipboard pin, got %dx%d", smallClip.winW, smallClip.winH)
	}
}

func TestNearestOverlayPaneFallbackOnEdge(t *testing.T) {
	left, primary, _ := testMixedDPIDisplays()
	pLeft := &overlayPane{display: left}
	pPrimary := &overlayPane{display: primary}
	panes := []*overlayPane{pLeft, pPrimary}

	// Point on exact outer right edge (X == 1280) still focuses primary pane instead of returning nil.
	if got := nearestOverlayPane(panes, mygo.Point{X: 1280, Y: 300}); got != pPrimary {
		t.Fatalf("expected primary pane on outer right edge, got %+v", got)
	}
	// Point on left monitor selects left pane.
	if got := nearestOverlayPane(panes, mygo.Point{X: -100, Y: 200}); got != pLeft {
		t.Fatalf("expected left pane, got %+v", got)
	}
}
