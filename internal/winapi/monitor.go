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
