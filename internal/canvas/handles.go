package canvas

import (
	"math"

	"github.com/egoist/mygo/ui"
)

// HandleKind identifies an interactive control handle on a selected annotation.
type HandleKind int

const (
	HandleNone HandleKind = iota
	HandleNW
	HandleN
	HandleNE
	HandleE
	HandleSE
	HandleS
	HandleSW
	HandleW
	HandleStart
	HandleEnd
	HandleLoupeTarget
)

// AnnotationHandle pairs a handle kind with its center position in image pixel coordinates.
type AnnotationHandle struct {
	Kind HandleKind
	Pos  PointF
}

const minMidpointHandleSpanPx float32 = 28

// AnnotationHandles returns the interactive control handles for a at 1:1 zoom
// in image pixel coordinates.
func AnnotationHandles(a Annotation) []AnnotationHandle {
	return AnnotationHandlesForScale(a, 1)
}

// AnnotationHandlesForScale returns the visible interactive control handles for a
// in image pixel coordinates at the given image-to-screen zoom factor.
// Edge midpoint handles are omitted along any axis whose on-screen span is < 28 px,
// matching drawSelectionOverlay so invisible handles are never hit-tested.
func AnnotationHandlesForScale(a Annotation, zoom float32) []AnnotationHandle {
	if zoom <= 0 {
		zoom = 1
	}
	switch a.Kind {
	case ToolArrow, ToolLine:
		return []AnnotationHandle{
			{Kind: HandleStart, Pos: a.Start},
			{Kind: HandleEnd, Pos: a.End},
		}
	case ToolRect, ToolEllipse, ToolPixelate, ToolSpotlight, ToolLoupe:
		minX, minY, maxX, maxY := a.Bounds()
		w, h := maxX-minX, maxY-minY
		cx, cy := (minX+maxX)*0.5, (minY+maxY)*0.5
		handles := make([]AnnotationHandle, 0, 9)
		if a.Kind == ToolLoupe {
			handles = append(handles, AnnotationHandle{Kind: HandleLoupeTarget, Pos: LoupeFocusCenter(a)})
		}
		handles = append(handles,
			AnnotationHandle{Kind: HandleNW, Pos: PointF{X: minX, Y: minY}},
			AnnotationHandle{Kind: HandleNE, Pos: PointF{X: maxX, Y: minY}},
			AnnotationHandle{Kind: HandleSE, Pos: PointF{X: maxX, Y: maxY}},
			AnnotationHandle{Kind: HandleSW, Pos: PointF{X: minX, Y: maxY}},
		)
		if w*zoom >= minMidpointHandleSpanPx {
			handles = append(handles,
				AnnotationHandle{Kind: HandleN, Pos: PointF{X: cx, Y: minY}},
				AnnotationHandle{Kind: HandleS, Pos: PointF{X: cx, Y: maxY}},
			)
		}
		if h*zoom >= minMidpointHandleSpanPx {
			handles = append(handles,
				AnnotationHandle{Kind: HandleE, Pos: PointF{X: maxX, Y: cy}},
				AnnotationHandle{Kind: HandleW, Pos: PointF{X: minX, Y: cy}},
			)
		}
		return handles
	default:
		return nil
	}
}

// HitTestAnnotationHandle returns the closest interactive handle of a within tol image pixels at 1:1 zoom.
// Corner handles take priority over midpoint handles when a box is very small.
func HitTestAnnotationHandle(a Annotation, ix, iy, tol float32) HandleKind {
	return HitTestAnnotationHandleScaled(a, ix, iy, tol, 1)
}

// HitTestAnnotationHandleScaled returns the closest visible interactive handle of a
// within tol image pixels at the given image-to-screen zoom factor.
func HitTestAnnotationHandleScaled(a Annotation, ix, iy, tol, zoom float32) HandleKind {
	handles := AnnotationHandlesForScale(a, zoom)
	if len(handles) == 0 {
		return HandleNone
	}
	bestKind := HandleNone
	bestDist := tol + 0.001
	for _, h := range handles {
		d := float32(math.Hypot(float64(ix-h.Pos.X), float64(iy-h.Pos.Y)))
		if d <= tol && d < bestDist {
			bestDist = d
			bestKind = h.Kind
		}
	}
	return bestKind
}

// HandleCursor returns the appropriate resize/adjustment cursor for a handle kind.
func HandleCursor(kind HandleKind) ui.Cursor {
	switch kind {
	case HandleNW, HandleSE:
		return ui.CursorResizeNWSE
	case HandleNE, HandleSW:
		return ui.CursorResizeNESW
	case HandleN, HandleS:
		return ui.CursorResizeNS
	case HandleE, HandleW:
		return ui.CursorResizeEW
	case HandleStart, HandleEnd, HandleLoupeTarget:
		return ui.CursorCrosshair
	default:
		return ui.CursorDefault
	}
}

// ApplyHandleDrag returns an updated copy of orig after dragging handle kind to (x, y)
// in image pixel coordinates.
//   - For Arrow/Line endpoints: shift snaps the angle to 45° increments relative to the fixed endpoint.
//   - For box handles: shift preserves the original aspect ratio on corners (or 1:1 if degenerate);
//     alt scales symmetrically around the original box center.
func ApplyHandleDrag(orig Annotation, kind HandleKind, x, y float32, shift, alt bool) Annotation {
	out := orig
	switch orig.Kind {
	case ToolArrow, ToolLine:
		switch kind {
		case HandleStart:
			if shift {
				x, y = snapAngle45(orig.End, x, y)
			}
			out.Start = PointF{X: x, Y: y}
		case HandleEnd:
			if shift {
				x, y = snapAngle45(orig.Start, x, y)
			}
			out.End = PointF{X: x, Y: y}
		}
		return out

	case ToolRect, ToolEllipse, ToolPixelate, ToolSpotlight, ToolLoupe:
		if orig.Kind == ToolLoupe && kind == HandleLoupeTarget {
			minX, minY, maxX, maxY := orig.Bounds()
			cx, cy := (minX+maxX)*0.5, (minY+maxY)*0.5
			if math.Hypot(float64(x-cx), float64(y-cy)) < 10 {
				out.HasLoupeTarget = false
				out.LoupeTarget = PointF{}
			} else {
				out.HasLoupeTarget = true
				out.LoupeTarget = PointF{X: x, Y: y}
			}
			return out
		}
		ox0, oy0, ox1, oy1 := orig.Bounds()
		ow := max(float32(1), ox1-ox0)
		oh := max(float32(1), oy1-oy0)
		cx := (ox0 + ox1) * 0.5
		cy := (oy0 + oy1) * 0.5
		aspect := ow / oh
		if aspect < 0.05 || aspect > 20 {
			aspect = 1
		}

		x0, y0, x1, y1 := ox0, oy0, ox1, oy1
		switch kind {
		case HandleNW:
			x0, y0 = x, y
			if shift {
				x0, y0 = constrainCornerAspect(ox1, oy1, x0, y0, aspect)
			}
			if alt {
				x1 = 2*cx - x0
				y1 = 2*cy - y0
			}
		case HandleNE:
			x1, y0 = x, y
			if shift {
				x1, y0 = constrainCornerAspect(ox0, oy1, x1, y0, aspect)
			}
			if alt {
				x0 = 2*cx - x1
				y1 = 2*cy - y0
			}
		case HandleSE:
			x1, y1 = x, y
			if shift {
				x1, y1 = constrainCornerAspect(ox0, oy0, x1, y1, aspect)
			}
			if alt {
				x0 = 2*cx - x1
				y0 = 2*cy - y1
			}
		case HandleSW:
			x0, y1 = x, y
			if shift {
				x0, y1 = constrainCornerAspect(ox1, oy0, x0, y1, aspect)
			}
			if alt {
				x1 = 2*cx - x0
				y0 = 2*cy - y1
			}
		case HandleN:
			y0 = y
			if alt {
				y1 = 2*cy - y0
			}
		case HandleS:
			y1 = y
			if alt {
				y0 = 2*cy - y1
			}
		case HandleW:
			x0 = x
			if alt {
				x1 = 2*cx - x0
			}
		case HandleE:
			x1 = x
			if alt {
				x0 = 2*cx - x1
			}
		default:
			return orig
		}

		nx0, nx1 := min(x0, x1), max(x0, x1)
		ny0, ny1 := min(y0, y1), max(y0, y1)
		const minDim float32 = 4
		if nx1-nx0 < minDim {
			mid := (nx0 + nx1) * 0.5
			nx0, nx1 = mid-minDim*0.5, mid+minDim*0.5
		}
		if ny1-ny0 < minDim {
			mid := (ny0 + ny1) * 0.5
			ny0, ny1 = mid-minDim*0.5, mid+minDim*0.5
		}
		out.Start = PointF{X: nx0, Y: ny0}
		out.End = PointF{X: nx1, Y: ny1}
		return out
	}
	return orig
}

func snapAngle45(anchor PointF, x, y float32) (float32, float32) {
	dx, dy := float64(x-anchor.X), float64(y-anchor.Y)
	dist := math.Hypot(dx, dy)
	if dist < 1e-3 {
		return x, y
	}
	ang := math.Atan2(dy, dx)
	snapped := math.Round(ang/(math.Pi/4)) * (math.Pi / 4)
	return anchor.X + float32(math.Cos(snapped)*dist), anchor.Y + float32(math.Sin(snapped)*dist)
}

func constrainCornerAspect(anchorX, anchorY, curX, curY, aspect float32) (float32, float32) {
	dx := curX - anchorX
	dy := curY - anchorY
	adx := float32(math.Abs(float64(dx)))
	ady := float32(math.Abs(float64(dy)))
	if adx/aspect >= ady {
		ady = adx / aspect
	} else {
		adx = ady * aspect
	}
	if dx < 0 {
		curX = anchorX - adx
	} else {
		curX = anchorX + adx
	}
	if dy < 0 {
		curY = anchorY - ady
	} else {
		curY = anchorY + ady
	}
	return curX, curY
}
