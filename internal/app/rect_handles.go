package app

import (
	"math"

	"github.com/egoist/mygo/ui"
)

// hitRect8Handle hit-tests the 8 perimeter resize handles and interior of an
// axis-aligned rectangle (normalized automatically).
func hitRect8Handle(x0, y0, x1, y1, px, py, tol float32) dragMode {
	x0, y0, x1, y1 = normRectF(x0, y0, x1, y1)
	cx, cy := (x0+x1)*0.5, (y0+y1)*0.5
	near := func(ax, ay float32) bool {
		return math.Abs(float64(px-ax)) <= float64(tol) && math.Abs(float64(py-ay)) <= float64(tol)
	}
	switch {
	case near(x0, y0):
		return dragResizeNW
	case near(x1, y0):
		return dragResizeNE
	case near(x0, y1):
		return dragResizeSW
	case near(x1, y1):
		return dragResizeSE
	case near(cx, y0):
		return dragResizeN
	case near(cx, y1):
		return dragResizeS
	case near(x0, cy):
		return dragResizeW
	case near(x1, cy):
		return dragResizeE
	case px >= x0 && px <= x1 && py >= y0 && py <= y1:
		return dragMove
	default:
		return dragNone
	}
}

func resizeCursorForMode(m dragMode, fallback ui.Cursor) ui.Cursor {
	switch m {
	case dragResizeNW, dragResizeSE:
		return ui.CursorResizeNWSE
	case dragResizeNE, dragResizeSW:
		return ui.CursorResizeNESW
	case dragResizeN, dragResizeS:
		return ui.CursorResizeNS
	case dragResizeE, dragResizeW:
		return ui.CursorResizeEW
	default:
		return fallback
	}
}

// applyRect8Drag computes updated rectangle bounds for an active create, move,
// or 8-way edge/corner resize drag clamped within [0, maxW] x [0, maxH].
// Shift locks square on create and preserves aspect ratio on corner resize;
// Alt mirrors opposite edges around the drag origin/center.
func applyRect8Drag(
	mode dragMode,
	ox0, oy0, ox1, oy1 float32,
	startX, startY, curX, curY float32,
	maxW, maxH float32,
	shift, alt bool,
) (x0, y0, x1, y1 float32) {
	return applyRect8DragWithAspect(mode, ox0, oy0, ox1, oy1, startX, startY, curX, curY, maxW, maxH, shift, alt, 0)
}

// applyRect8DragWithAspect generalizes applyRect8Drag with an optional positive
// fixedAspect (width / height). When fixedAspect > 0, creation, corner resize,
// and edge resize maintain that exact aspect ratio without overflowing bounds.
func applyRect8DragWithAspect(
	mode dragMode,
	ox0, oy0, ox1, oy1 float32,
	startX, startY, curX, curY float32,
	maxW, maxH float32,
	shift, alt bool,
	fixedAspect float32,
) (x0, y0, x1, y1 float32) {
	ex, ey := clamp32(curX, 0, maxW), clamp32(curY, 0, maxH)
	switch mode {
	case dragCreate:
		ratio := fixedAspect
		if ratio <= 0 && shift {
			ratio = 1
		}
		if ratio > 0 {
			dx, dy := ex-startX, ey-startY
			adx := float32(math.Abs(float64(dx)))
			ady := float32(math.Abs(float64(dy)))
			if adx/ratio >= ady {
				ady = adx / ratio
			} else {
				adx = ady * ratio
			}
			var availW, availH float32
			if alt {
				availW = min(startX, maxW-startX)
				availH = min(startY, maxH-startY)
			} else {
				if dx < 0 {
					availW = startX
				} else {
					availW = maxW - startX
				}
				if dy < 0 {
					availH = startY
				} else {
					availH = maxH - startY
				}
			}
			if adx > availW {
				adx = availW
				ady = adx / ratio
			}
			if ady > availH {
				ady = availH
				adx = ady * ratio
			}
			nx, ny := startX+adx, startY+ady
			if dx < 0 {
				nx = startX - adx
			}
			if dy < 0 {
				ny = startY - ady
			}
			if alt {
				return startX - adx, startY - ady, startX + adx, startY + ady
			}
			return startX, startY, nx, ny
		}
		if alt {
			return clamp32(2*startX-ex, 0, maxW), clamp32(2*startY-ey, 0, maxH), ex, ey
		}
		return startX, startY, ex, ey

	case dragMove:
		dx, dy := curX-startX, curY-startY
		w, h := ox1-ox0, oy1-oy0
		nx0 := clamp32(ox0+dx, 0, max(0, maxW-w))
		ny0 := clamp32(oy0+dy, 0, max(0, maxH-h))
		return nx0, ny0, nx0 + w, ny0 + h
	}

	ow := max(float32(1), ox1-ox0)
	oh := max(float32(1), oy1-oy0)
	cx, cy := (ox0+ox1)*0.5, (oy0+oy1)*0.5
	aspect := ow / oh
	if aspect < 0.05 || aspect > 20 {
		aspect = 1
	}
	if fixedAspect > 0 {
		aspect = fixedAspect
	}
	lockCorner := shift || fixedAspect > 0

	constrainCorner := func(ax, ay, px, py float32) (float32, float32) {
		dx, dy := px-ax, py-ay
		adx := float32(math.Abs(float64(dx)))
		ady := float32(math.Abs(float64(dy)))
		if adx/aspect >= ady {
			ady = adx / aspect
		} else {
			adx = ady * aspect
		}
		if fixedAspect > 0 {
			var availW, availH float32
			if alt {
				availW = min(cx, maxW-cx) * 2
				availH = min(cy, maxH-cy) * 2
			} else {
				if dx < 0 {
					availW = ax
				} else {
					availW = maxW - ax
				}
				if dy < 0 {
					availH = ay
				} else {
					availH = maxH - ay
				}
			}
			if adx > availW {
				adx = availW
				ady = adx / aspect
			}
			if ady > availH {
				ady = availH
				adx = ady * aspect
			}
		}
		if dx < 0 {
			px = ax - adx
		} else {
			px = ax + adx
		}
		if dy < 0 {
			py = ay - ady
		} else {
			py = ay + ady
		}
		return clamp32(px, 0, maxW), clamp32(py, 0, maxH)
	}

	fitEdgeLocked := func(newX0, newY0, newX1, newY1 float32, verticalEdge bool) (float32, float32, float32, float32) {
		if verticalEdge {
			// N or S edge moved: adjust width around cx to match fixedAspect.
			h := max(float32(4), float32(math.Abs(float64(newY1-newY0))))
			w := h * fixedAspect
			if w > maxW {
				w = maxW
				h = w / fixedAspect
				if mode == dragResizeN {
					newY0 = newY1 - h
				} else {
					newY1 = newY0 + h
				}
			}
			nx0 := clamp32(cx-w*0.5, 0, max(0, maxW-w))
			return nx0, clamp32(newY0, 0, maxH), nx0 + w, clamp32(newY1, 0, maxH)
		}
		// W or E edge moved: adjust height around cy to match fixedAspect.
		w := max(float32(4), float32(math.Abs(float64(newX1-newX0))))
		h := w / fixedAspect
		if h > maxH {
			h = maxH
			w = h * fixedAspect
			if mode == dragResizeW {
				newX0 = newX1 - w
			} else {
				newX1 = newX0 + w
			}
		}
		ny0 := clamp32(cy-h*0.5, 0, max(0, maxH-h))
		return clamp32(newX0, 0, maxW), ny0, clamp32(newX1, 0, maxW), ny0 + h
	}

	x0, y0, x1, y1 = ox0, oy0, ox1, oy1
	switch mode {
	case dragResizeNW:
		x0, y0 = ex, ey
		if lockCorner {
			x0, y0 = constrainCorner(ox1, oy1, x0, y0)
		}
		if alt {
			x1, y1 = clamp32(2*cx-x0, 0, maxW), clamp32(2*cy-y0, 0, maxH)
		}
	case dragResizeNE:
		x1, y0 = ex, ey
		if lockCorner {
			x1, y0 = constrainCorner(ox0, oy1, x1, y0)
		}
		if alt {
			x0, y1 = clamp32(2*cx-x1, 0, maxW), clamp32(2*cy-y0, 0, maxH)
		}
	case dragResizeSW:
		x0, y1 = ex, ey
		if lockCorner {
			x0, y1 = constrainCorner(ox1, oy0, x0, y1)
		}
		if alt {
			x1, y0 = clamp32(2*cx-x0, 0, maxW), clamp32(2*cy-y1, 0, maxH)
		}
	case dragResizeSE:
		x1, y1 = ex, ey
		if lockCorner {
			x1, y1 = constrainCorner(ox0, oy0, x1, y1)
		}
		if alt {
			x0, y0 = clamp32(2*cx-x1, 0, maxW), clamp32(2*cy-y1, 0, maxH)
		}
	case dragResizeN:
		y0 = ey
		if alt {
			y1 = clamp32(2*cy-y0, 0, maxH)
		}
		if fixedAspect > 0 {
			return fitEdgeLocked(x0, y0, x1, y1, true)
		}
	case dragResizeS:
		y1 = ey
		if alt {
			y0 = clamp32(2*cy-y1, 0, maxH)
		}
		if fixedAspect > 0 {
			return fitEdgeLocked(x0, y0, x1, y1, true)
		}
	case dragResizeW:
		x0 = ex
		if alt {
			x1 = clamp32(2*cx-x0, 0, maxW)
		}
		if fixedAspect > 0 {
			return fitEdgeLocked(x0, y0, x1, y1, false)
		}
	case dragResizeE:
		x1 = ex
		if alt {
			x0 = clamp32(2*cx-x1, 0, maxW)
		}
		if fixedAspect > 0 {
			return fitEdgeLocked(x0, y0, x1, y1, false)
		}
	}
	return x0, y0, x1, y1
}

// fitAspectRectCentered fits a rectangle with width/height = ratio centered
// at (cx, cy) inside [0, maxW] x [0, maxH], bounded by targetW x targetH.
func fitAspectRectCentered(cx, cy, targetW, targetH, maxW, maxH, ratio float32) (x0, y0, x1, y1 float32) {
	if maxW <= 0 || maxH <= 0 || ratio <= 0 {
		return 0, 0, maxW, maxH
	}
	w := min(max(float32(16), targetW), maxW)
	h := min(max(float32(16), targetH), maxH)
	if w/ratio <= h {
		h = w / ratio
	} else {
		w = h * ratio
	}
	if w > maxW {
		w = maxW
		h = w / ratio
	}
	if h > maxH {
		h = maxH
		w = h * ratio
	}
	x0 = clamp32(cx-w*0.5, 0, max(0, maxW-w))
	y0 = clamp32(cy-h*0.5, 0, max(0, maxH-h))
	return x0, y0, x0 + w, y0 + h
}
