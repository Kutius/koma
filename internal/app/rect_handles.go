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
	ex, ey := clamp32(curX, 0, maxW), clamp32(curY, 0, maxH)
	switch mode {
	case dragCreate:
		nx, ny := ex, ey
		if shift {
			dx, dy := nx-startX, ny-startY
			side := float32(math.Max(math.Abs(float64(dx)), math.Abs(float64(dy))))
			if dx < 0 {
				nx = clamp32(startX-side, 0, maxW)
			} else {
				nx = clamp32(startX+side, 0, maxW)
			}
			if dy < 0 {
				ny = clamp32(startY-side, 0, maxH)
			} else {
				ny = clamp32(startY+side, 0, maxH)
			}
		}
		if alt {
			return clamp32(2*startX-nx, 0, maxW), clamp32(2*startY-ny, 0, maxH), nx, ny
		}
		return startX, startY, nx, ny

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

	constrainCorner := func(ax, ay, px, py float32) (float32, float32) {
		dx, dy := px-ax, py-ay
		adx := float32(math.Abs(float64(dx)))
		ady := float32(math.Abs(float64(dy)))
		if adx/aspect >= ady {
			ady = adx / aspect
		} else {
			adx = ady * aspect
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

	x0, y0, x1, y1 = ox0, oy0, ox1, oy1
	switch mode {
	case dragResizeNW:
		x0, y0 = ex, ey
		if shift {
			x0, y0 = constrainCorner(ox1, oy1, x0, y0)
		}
		if alt {
			x1, y1 = clamp32(2*cx-x0, 0, maxW), clamp32(2*cy-y0, 0, maxH)
		}
	case dragResizeNE:
		x1, y0 = ex, ey
		if shift {
			x1, y0 = constrainCorner(ox0, oy1, x1, y0)
		}
		if alt {
			x0, y1 = clamp32(2*cx-x1, 0, maxW), clamp32(2*cy-y0, 0, maxH)
		}
	case dragResizeSW:
		x0, y1 = ex, ey
		if shift {
			x0, y1 = constrainCorner(ox1, oy0, x0, y1)
		}
		if alt {
			x1, y0 = clamp32(2*cx-x0, 0, maxW), clamp32(2*cy-y1, 0, maxH)
		}
	case dragResizeSE:
		x1, y1 = ex, ey
		if shift {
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
	case dragResizeS:
		y1 = ey
		if alt {
			y0 = clamp32(2*cy-y1, 0, maxH)
		}
	case dragResizeW:
		x0 = ex
		if alt {
			x1 = clamp32(2*cx-x0, 0, maxW)
		}
	case dragResizeE:
		x1 = ex
		if alt {
			x0 = clamp32(2*cx-x1, 0, maxW)
		}
	}
	return x0, y0, x1, y1
}
