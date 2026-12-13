package canvas

import (
	"math"
	"testing"

	"github.com/egoist/mygo/ui"
)

func TestAnnotationHandlesAndDragResize(t *testing.T) {
	rect := Annotation{
		ID:    1,
		Kind:  ToolRect,
		Start: PointF{X: 100, Y: 100},
		End:   PointF{X: 200, Y: 150},
		Color: ui.Hex("#007AFF"),
	}

	handles := AnnotationHandles(rect)
	if len(handles) != 8 {
		t.Fatalf("expected 8 handles for ToolRect, got %d", len(handles))
	}
	if hk := HitTestAnnotationHandle(rect, 200, 150, 8); hk != HandleSE {
		t.Fatalf("expected HandleSE at (200,150), got %v", hk)
	}
	if hk := HitTestAnnotationHandle(rect, 150, 100, 8); hk != HandleN {
		t.Fatalf("expected HandleN at (150,100), got %v", hk)
	}

	// Free SE resize
	resized := ApplyHandleDrag(rect, HandleSE, 260, 190, false, false)
	if resized.Start.X != 100 || resized.Start.Y != 100 || resized.End.X != 260 || resized.End.Y != 190 {
		t.Fatalf("unexpected free resize bounds: %+v -> %+v", resized.Start, resized.End)
	}

	// Aspect-locked Shift SE resize (orig aspect = 100/50 = 2.0)
	locked := ApplyHandleDrag(rect, HandleSE, 260, 140, true, false)
	lw := locked.End.X - locked.Start.X
	lh := locked.End.Y - locked.Start.Y
	if math.Abs(float64(lw/lh-2.0)) > 0.02 {
		t.Fatalf("expected aspect ratio ~2.0 under Shift, got %.3f (%.1f x %.1f)", lw/lh, lw, lh)
	}

	// Center-symmetric Alt E resize (orig center X = 150, move E to 230 => W becomes 70)
	sym := ApplyHandleDrag(rect, HandleE, 230, 125, false, true)
	if math.Abs(float64(sym.Start.X-70)) > 0.5 || math.Abs(float64(sym.End.X-230)) > 0.5 {
		t.Fatalf("expected symmetric center resize X=[70,230], got [%.1f,%.1f]", sym.Start.X, sym.End.X)
	}
}

func TestArrowEndpointHandleRedirectAnd45Snap(t *testing.T) {
	arrow := Annotation{
		ID:    2,
		Kind:  ToolArrow,
		Start: PointF{X: 100, Y: 100},
		End:   PointF{X: 200, Y: 100},
		Color: ui.Hex("#FF3B30"),
	}
	handles := AnnotationHandles(arrow)
	if len(handles) != 2 {
		t.Fatalf("expected 2 handles for ToolArrow, got %d", len(handles))
	}
	if hk := HitTestAnnotationHandle(arrow, 100, 100, 8); hk != HandleStart {
		t.Fatalf("expected HandleStart, got %v", hk)
	}
	if hk := HitTestAnnotationHandle(arrow, 200, 100, 8); hk != HandleEnd {
		t.Fatalf("expected HandleEnd, got %v", hk)
	}

	// Drag End near 45° with Shift held -> snaps exactly to 45°
	snapped := ApplyHandleDrag(arrow, HandleEnd, 180, 172, true, false)
	dx := snapped.End.X - snapped.Start.X
	dy := snapped.End.Y - snapped.Start.Y
	if math.Abs(float64(dx-dy)) > 0.5 {
		t.Fatalf("expected 45° snap (dx==dy), got dx=%.2f dy=%.2f", dx, dy)
	}
}

func TestNonResizableAnnotationsExposeNoHandles(t *testing.T) {
	for _, kind := range []Tool{ToolText, ToolCounter, ToolPen, ToolHighlighter, ToolMeasure} {
		if hs := AnnotationHandles(Annotation{Kind: kind}); len(hs) != 0 {
			t.Errorf("tool %v should not expose resize handles, got %d", kind, len(hs))
		}
	}
}

func TestAnnotationHandlesScaleMidpointVisibility(t *testing.T) {
	hasKind := func(hs []AnnotationHandle, k HandleKind) bool {
		for _, h := range hs {
			if h.Kind == k {
				return true
			}
		}
		return false
	}

	// 1. Narrow tall box (20x60) at zoom=1: W*zoom=20 < 28 omits N/S; H*zoom=60 >= 28 keeps E/W.
	narrow := Annotation{
		ID:    10,
		Kind:  ToolRect,
		Start: PointF{X: 100, Y: 100},
		End:   PointF{X: 120, Y: 160},
	}
	hsNarrow := AnnotationHandlesForScale(narrow, 1.0)
	if len(hsNarrow) != 6 {
		t.Fatalf("20x60 @ 1x: expected 6 handles (4 corners + E/W), got %d", len(hsNarrow))
	}
	for _, omitted := range []HandleKind{HandleN, HandleS} {
		if hasKind(hsNarrow, omitted) {
			t.Fatalf("20x60 @ 1x: midpoint %v should be omitted", omitted)
		}
	}
	for _, present := range []HandleKind{HandleNW, HandleNE, HandleSE, HandleSW, HandleE, HandleW} {
		if !hasKind(hsNarrow, present) {
			t.Fatalf("20x60 @ 1x: handle %v should be present", present)
		}
	}
	// Hit-test directly on omitted top midpoint (110, 100) with tol=4 (far enough from corners at x=100,120).
	if hk := HitTestAnnotationHandleScaled(narrow, 110, 100, 4, 1.0); hk != HandleNone {
		t.Fatalf("20x60 @ 1x: expected HandleNone on invisible N midpoint, got %v", hk)
	}
	// Visible E midpoint (120, 130) and NW corner (100, 100) remain hit-testable.
	if hk := HitTestAnnotationHandleScaled(narrow, 120, 130, 4, 1.0); hk != HandleE {
		t.Fatalf("20x60 @ 1x: expected HandleE on visible E midpoint, got %v", hk)
	}
	if hk := HitTestAnnotationHandleScaled(narrow, 100, 100, 4, 1.0); hk != HandleNW {
		t.Fatalf("20x60 @ 1x: expected HandleNW on corner, got %v", hk)
	}

	// 2. 40x40 box at zoom=0.5 (20x20 screen px): all 4 midpoints omitted, 4 corners kept.
	box := Annotation{
		ID:    11,
		Kind:  ToolRect,
		Start: PointF{X: 100, Y: 100},
		End:   PointF{X: 140, Y: 140},
	}
	hsZoomedOut := AnnotationHandlesForScale(box, 0.5)
	if len(hsZoomedOut) != 4 {
		t.Fatalf("40x40 @ 0.5x: expected 4 corner handles only, got %d", len(hsZoomedOut))
	}
	for _, pt := range [4]PointF{{120, 100}, {120, 140}, {100, 120}, {140, 120}} {
		if hk := HitTestAnnotationHandleScaled(box, pt.X, pt.Y, 6, 0.5); hk != HandleNone {
			t.Fatalf("40x40 @ 0.5x: expected HandleNone at invisible midpoint %+v, got %v", pt, hk)
		}
	}
	if hk := HitTestAnnotationHandleScaled(box, 140, 140, 6, 0.5); hk != HandleSE {
		t.Fatalf("40x40 @ 0.5x: expected HandleSE at corner, got %v", hk)
	}

	// 3. Same 40x40 box at zoom=1.0 (40x40 screen px >= 28): all 8 handles present and hit-testable.
	hsNormal := AnnotationHandlesForScale(box, 1.0)
	if len(hsNormal) != 8 {
		t.Fatalf("40x40 @ 1x: expected 8 handles, got %d", len(hsNormal))
	}
	for _, tc := range []struct {
		pt   PointF
		want HandleKind
	}{
		{PointF{100, 100}, HandleNW},
		{PointF{140, 100}, HandleNE},
		{PointF{140, 140}, HandleSE},
		{PointF{100, 140}, HandleSW},
		{PointF{120, 100}, HandleN},
		{PointF{140, 120}, HandleE},
		{PointF{120, 140}, HandleS},
		{PointF{100, 120}, HandleW},
	} {
		if hk := HitTestAnnotationHandleScaled(box, tc.pt.X, tc.pt.Y, 6, 1.0); hk != tc.want {
			t.Fatalf("40x40 @ 1x: at %+v got %v, want %v", tc.pt, hk, tc.want)
		}
	}
}
