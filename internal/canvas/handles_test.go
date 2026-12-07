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
