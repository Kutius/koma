package winapi

import (
	"image"
	"math"
)

// MonitorAtPoint returns the monitor containing physical point pt, or the
// nearest monitor when pt lies slightly outside all monitor bounds (e.g. on an
// edge or during a display topology transition).
func MonitorAtPoint(mons []Monitor, pt image.Point) (Monitor, bool) {
	if len(mons) == 0 {
		return Monitor{}, false
	}
	for _, m := range mons {
		if pt.In(m.Bounds) {
			return m, true
		}
	}
	best := mons[0]
	bestDist := math.Inf(1)
	for _, m := range mons {
		b := m.Bounds
		if b.Empty() {
			continue
		}
		var dx, dy float64
		if pt.X < b.Min.X {
			dx = float64(b.Min.X - pt.X)
		} else if pt.X >= b.Max.X {
			dx = float64(pt.X - (b.Max.X - 1))
		}
		if pt.Y < b.Min.Y {
			dy = float64(b.Min.Y - pt.Y)
		} else if pt.Y >= b.Max.Y {
			dy = float64(pt.Y - (b.Max.Y - 1))
		}
		if d := dx*dx + dy*dy; d < bestDist {
			best = m
			bestDist = d
		}
	}
	return best, true
}

// IsMonitorFullscreenWindow reports whether winBounds covers virtually the entire
// physical monitor (including the OS taskbar / menu bar area, as opposed to an
// ordinary maximized window bounded by mon.Work).
func IsMonitorFullscreenWindow(winBounds image.Rectangle, mon Monitor) bool {
	if winBounds.Empty() || mon.Bounds.Empty() {
		return false
	}
	const tol = 2
	if winBounds.Min.X > mon.Bounds.Min.X+tol ||
		winBounds.Min.Y > mon.Bounds.Min.Y+tol ||
		winBounds.Max.X < mon.Bounds.Max.X-tol ||
		winBounds.Max.Y < mon.Bounds.Max.Y-tol {
		return false
	}
	// If Work is strictly smaller than Bounds (normal visible taskbar/menu bar),
	// winBounds covering Bounds guarantees a true fullscreen surface (game, video, slideshow).
	// Even with auto-hide taskbar (Work == Bounds), covering 100% of Bounds qualifies.
	return true
}

// PickActiveMonitor selects the target monitor for an instant Fullscreen Capture:
//  1. If the foreground window is a game or a true fullscreen surface (covering the
//     entire physical monitor including taskbar/menu bar), capture that monitor even
//     if a controller/hidden mouse cursor was left on a secondary display.
//  2. Otherwise, capture the monitor under cursorPt when available.
//  3. Fall back to the primary monitor (or mons[0]).
func PickActiveMonitor(mons []Monitor, fg WindowInfo, cursorPt image.Point, hasCursor bool) (Monitor, bool) {
	if len(mons) == 0 {
		return Monitor{}, false
	}
	if !fg.Bounds.Empty() {
		// Check if fg covers any monitor fullscreen (or is a detected game window primarily on a monitor).
		for _, m := range mons {
			if IsMonitorFullscreenWindow(fg.Bounds, m) {
				// Only override cursor on another monitor if cursor is NOT inside another window,
				// or if fg is the active foreground fullscreen app/game! Since fg IS the OS
				// foreground window, it currently owns keyboard/controller focus.
				return m, true
			}
		}
		if fg.IsGame {
			var bestMon Monitor
			var bestArea int64
			for _, m := range mons {
				inter := fg.Bounds.Intersect(m.Bounds)
				if area := int64(inter.Dx()) * int64(inter.Dy()); area > bestArea {
					bestArea = area
					bestMon = m
				}
			}
			if bestArea > 0 {
				return bestMon, true
			}
		}
	}
	if hasCursor {
		if m, ok := MonitorAtPoint(mons, cursorPt); ok {
			return m, true
		}
	}
	for _, m := range mons {
		if m.Primary {
			return m, true
		}
	}
	return mons[0], true
}
