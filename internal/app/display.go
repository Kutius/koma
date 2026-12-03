package app

import (
	"math"

	"github.com/egoist/mygo"
)

// displayWorkArea returns the display's usable work area in screen DIPs,
// falling back to its full Bounds when WorkArea is unset (e.g. headless fixtures).
func displayWorkArea(d mygo.Display) mygo.Rectangle {
	if d.WorkArea.Width > 0 && d.WorkArea.Height > 0 {
		return d.WorkArea
	}
	return d.Bounds
}

// displayBounds returns the display's full bounds in screen DIPs, falling back
// to WorkArea if Bounds is unset.
func displayBounds(d mygo.Display) mygo.Rectangle {
	if d.Bounds.Width > 0 && d.Bounds.Height > 0 {
		return d.Bounds
	}
	return d.WorkArea
}

// displayNearestPoint picks the display containing p in MyGo's unified screen
// DIP space, or the nearest display when p falls on or slightly outside an edge.
func displayNearestPoint(displays []mygo.Display, p mygo.Point) mygo.Display {
	if len(displays) == 0 {
		return mygo.Display{}
	}
	for _, d := range displays {
		b := displayBounds(d)
		if b.Width > 0 && b.Height > 0 &&
			p.X >= b.X && p.X < b.X+b.Width &&
			p.Y >= b.Y && p.Y < b.Y+b.Height {
			return d
		}
	}
	best := displays[0]
	bestDist := math.Inf(1)
	found := false
	for _, d := range displays {
		b := displayBounds(d)
		if b.Width <= 0 || b.Height <= 0 {
			continue
		}
		var dx, dy float64
		if p.X < b.X {
			dx = float64(b.X - p.X)
		} else if p.X >= b.X+b.Width {
			dx = float64(p.X - (b.X + b.Width - 1))
		}
		if p.Y < b.Y {
			dy = float64(b.Y - p.Y)
		} else if p.Y >= b.Y+b.Height {
			dy = float64(p.Y - (b.Y + b.Height - 1))
		}
		if dist := dx*dx + dy*dy; !found || dist < bestDist {
			best = d
			bestDist = dist
			found = true
		}
	}
	if found {
		return best
	}
	for _, d := range displays {
		if d.Primary {
			return d
		}
	}
	return displays[0]
}

// activeDisplay returns the display currently containing the mouse cursor,
// falling back to the primary display if the screen subsystem is unavailable.
func activeDisplay() mygo.Display {
	if !mygo.App.IsReady() {
		return mygo.Display{}
	}
	displays := mygo.Screen.Displays()
	if len(displays) == 0 {
		return mygo.Screen.PrimaryDisplay()
	}
	return displayNearestPoint(displays, mygo.Screen.CursorScreenPoint())
}

// displayForPoint returns the display matching explicit screen DIP coordinates
// (x, y) when hasPos is true, or the active cursor display otherwise.
func displayForPoint(x, y int, hasPos bool) mygo.Display {
	if !mygo.App.IsReady() {
		return mygo.Display{}
	}
	displays := mygo.Screen.Displays()
	if len(displays) == 0 {
		return mygo.Screen.PrimaryDisplay()
	}
	if hasPos {
		return displayNearestPoint(displays, mygo.Point{X: x, Y: y})
	}
	return displayNearestPoint(displays, mygo.Screen.CursorScreenPoint())
}

func clampIntBetween(v, lo, hi int) int {
	if lo > hi {
		return lo
	}
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

// toastHUDPosition places the bottom-center toast pill inside work, safely
// handling negative secondary-monitor origins and narrow portrait screens.
func toastHUDPosition(work mygo.Rectangle, winW, winH int) (x, y int) {
	if work.Width <= 0 || work.Height <= 0 {
		return 16, 24
	}
	maxX := work.X + max(0, work.Width-winW)
	maxY := work.Y + max(0, work.Height-winH)
	marginX := min(16, max(0, (work.Width-winW)/2))
	marginY := min(16, max(0, (work.Height-winH)/2))
	x = clampIntBetween(work.X+(work.Width-winW)/2, work.X+marginX, maxX-marginX)
	y = clampIntBetween(work.Y+work.Height-winH-28, work.Y+marginY, maxY-marginY)
	return x, y
}

// delayHUDPosition places the delayed-capture countdown capsule in the
// top-right corner of work on the active monitor.
func delayHUDPosition(work mygo.Rectangle, winW, winH int) (x, y int) {
	if work.Width <= 0 || work.Height <= 0 {
		return 24, 24
	}
	maxX := work.X + max(0, work.Width-winW)
	maxY := work.Y + max(0, work.Height-winH)
	marginX := min(16, max(0, work.Width-winW))
	marginY := min(16, max(0, work.Height-winH))
	x = clampIntBetween(work.X+work.Width-winW-24, work.X+marginX, maxX)
	y = clampIntBetween(work.Y+24, work.Y+marginY, maxY)
	return x, y
}

// centeredWindowPosition centers a floating window inside work on the target
// display and clamps it so its top-left corner always stays reachable.
func centeredWindowPosition(work mygo.Rectangle, winW, winH int) (x, y int) {
	if work.Width <= 0 || work.Height <= 0 {
		return 24, 24
	}
	maxX := work.X + max(0, work.Width-winW)
	maxY := work.Y + max(0, work.Height-winH)
	x = clampIntBetween(work.X+(work.Width-winW)/2, work.X, maxX)
	y = clampIntBetween(work.Y+(work.Height-winH)/2, work.Y, maxY)
	return x, y
}

type pinPlacement struct {
	x          int
	y          int
	baseW      float64
	baseH      float64
	winW       int
	winH       int
	scale      float64
	tallScroll bool
}

// computePinPlacement sizes and positions a desktop Pin window against its
// target monitor's DPI and work area.
//   - When hasPos is false (e.g. clipboard pin or history card pin), the pin is
//     centered inside the target monitor's work area at that monitor's scale.
//   - When hasPos is true (e.g. overlay or scroll pin), the pin preserves exact
//     alignment over (reqX, reqY) while clamping against the monitor bounds (or
//     work area for tall scrolling pins so they stay above the taskbar).
func computePinPlacement(iw, ih, reqX, reqY int, hasPos bool, reqScale float64, d mygo.Display) pinPlacement {
	scale := reqScale
	if scale <= 0 {
		if d.ScaleFactor > 0 {
			scale = d.ScaleFactor
		} else {
			scale = 1.0
		}
	}

	dipW := math.Max(96, float64(iw)/scale)
	dipH := math.Max(64, float64(ih)/scale)
	tallScroll := false

	work := displayWorkArea(d)
	if work.Width > 0 && work.Height > 0 {
		maxW := float64(work.Width) * 0.78
		maxH := float64(work.Height) * 0.78
		if ih > iw*2 && dipH > maxH {
			// Tall long screenshots stay readable at width and scroll vertically inside the pin card.
			tallScroll = true
			if dipW > maxW*0.62 {
				dipW = maxW * 0.62
			}
			dipW = math.Max(220, dipW)
			dipH = maxH
		} else {
			fit := math.Min(1.0, math.Min(maxW/dipW, maxH/dipH))
			dipW *= fit
			dipH *= fit
		}
	}

	winW := max(1, int(math.Round(dipW)))
	winH := max(1, int(math.Round(dipH)))

	var x, y int
	if !hasPos {
		x, y = centeredWindowPosition(work, winW, winH)
	} else {
		clampArea := displayBounds(d)
		if tallScroll && work.Width > 0 && work.Height > 0 {
			clampArea = work
		}
		if clampArea.Width > 0 && clampArea.Height > 0 {
			x = clampIntBetween(reqX, clampArea.X, clampArea.X+max(0, clampArea.Width-winW))
			y = clampIntBetween(reqY, clampArea.Y, clampArea.Y+max(0, clampArea.Height-winH))
		} else {
			x, y = reqX, reqY
		}
	}

	return pinPlacement{
		x:          x,
		y:          y,
		baseW:      dipW,
		baseH:      dipH,
		winW:       winW,
		winH:       winH,
		scale:      scale,
		tallScroll: tallScroll,
	}
}

// nearestOverlayPane picks the overlay pane containing cur, or the closest pane
// when cur sits on a rounded mixed-DPI edge, so initial keyboard focus (e.g. Esc)
// never gets lost across multi-monitor topologies.
func nearestOverlayPane(panes []*overlayPane, cur mygo.Point) *overlayPane {
	if len(panes) == 0 {
		return nil
	}
	displays := make([]mygo.Display, len(panes))
	for i, p := range panes {
		displays[i] = p.display
	}
	target := displayNearestPoint(displays, cur)
	for _, p := range panes {
		if target.ID != 0 && p.display.ID == target.ID {
			return p
		}
	}
	for _, p := range panes {
		if p.display.Bounds == target.Bounds {
			return p
		}
	}
	return panes[0]
}
