package app

import (
	"image"
	"image/color"
	"math"
	"testing"

	"github.com/egoist/mygo/ui"

	"koma/internal/canvas"
)

func makePhase1TestImage(w, h int) *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			col := color.RGBA{R: 28, G: 36, B: 52, A: 255}
			if x > 400 && y > 200 {
				col = color.RGBA{R: 220, G: 112, B: 44, A: 255}
			}
			img.SetRGBA(x, y, col)
		}
	}
	return img
}

func dragPoints(tt *ui.Tester, x0, y0, x1, y1 float32) {
	tt.Press(x0, y0)
	tt.Move((x0+x1)*0.5, (y0+y1)*0.5)
	tt.Move(x1, y1)
	tt.Release(x1, y1)
}

func TestPhase1OverlayHandleResizeDuplicateEyedropperAndCounter(t *testing.T) {
	a := New()
	img := makePhase1TestImage(860, 520)
	h := NewTestOverlayView(a, img, canvas.ToolRect)
	h.pane.annotations = nil
	h.pane.selectedIdx = -1

	tt := newFastUITester(h.View, 860, 520)

	// 1. Draw a rectangle inside selection (140,70)-(740,410)
	dragPoints(tt, 200, 120, 320, 200)
	if len(h.pane.annotations) != 1 {
		t.Fatalf("expected 1 rect annotation, got %d", len(h.pane.annotations))
	}
	if h.pane.selectedIdx != 0 {
		t.Fatalf("newly drawn annotation should be selected, got %d", h.pane.selectedIdx)
	}

	// 2. While STILL in ToolRect, drag the SE handle at (320,200) -> (380,250) (handle precedence!)
	dragPoints(tt, 320, 200, 380, 250)
	if len(h.pane.annotations) != 1 {
		t.Fatalf("dragging selected handle while in ToolRect should resize instead of creating a new rect, got %d anns", len(h.pane.annotations))
	}
	ann := h.pane.annotations[0]
	if math.Abs(float64(ann.End.X-380)) > 2 || math.Abs(float64(ann.End.Y-250)) > 2 {
		t.Fatalf("expected resized End near (380,250), got (%.1f,%.1f)", ann.End.X, ann.End.Y)
	}

	// 3. Ctrl+D duplicates selected annotation with +16px offset
	tt.Key(ui.Ctrl, ui.KeyD)
	if len(h.pane.annotations) != 2 {
		t.Fatalf("expected Ctrl+D to duplicate annotation, got %d", len(h.pane.annotations))
	}
	if h.pane.selectedIdx != 1 {
		t.Fatalf("expected duplicated annotation to be selected, got %d", h.pane.selectedIdx)
	}
	if math.Abs(float64(h.pane.annotations[1].Start.X-216)) > 2 {
		t.Fatalf("expected duplicated Start.X ~216, got %.1f", h.pane.annotations[1].Start.X)
	}

	// 4. Press I to activate eyedropper, click pixel (450, 250) -> picks RGB(220,112,44)
	tt.Key(0, ui.KeyI)
	if !h.pane.eyedropperActive {
		t.Fatalf("expected I to activate eyedropper")
	}
	tt.ClickAt(450, 250)
	if h.pane.eyedropperActive {
		t.Fatalf("expected click to complete eyedropper sampling")
	}
	picked := h.pane.activeColor()
	if picked.R != 220 || picked.G != 112 || picked.B != 44 {
		t.Fatalf("expected sampled color (220,112,44), got (%d,%d,%d)", picked.R, picked.G, picked.B)
	}
	if h.pane.annotations[1].Color != picked {
		t.Fatalf("expected selected annotation color to update to sampled color")
	}

	// 5. Press S to toggle ToolSpotlight in overlay
	tt.Key(0, ui.KeyS)
	if h.pane.activeTool != canvas.ToolSpotlight {
		t.Fatalf("expected S to activate ToolSpotlight in overlay, got %v", h.pane.activeTool)
	}

	// 6. Counter auto-decrement when deleting the latest stamped counter
	h.pane.toggleTool(canvas.ToolCounter)
	h.pane.placeCounter(220, 150) // #1
	h.pane.placeCounter(260, 150) // #2
	if h.pane.nextCounter != 3 {
		t.Fatalf("expected nextCounter=3, got %d", h.pane.nextCounter)
	}
	h.pane.deleteAnnotationAt(len(h.pane.annotations) - 1)
	if h.pane.nextCounter != 2 {
		t.Fatalf("expected deleting latest counter #2 to decrement nextCounter back to 2, got %d", h.pane.nextCounter)
	}
}

func TestPhase1StudioArrowEndpointHandleAndDuplicate(t *testing.T) {
	a := New()
	img := makePhase1TestImage(800, 500)
	a.editor.LoadImage(img, "phase1-test")
	a.editor.selectTool(canvas.ToolArrow)

	tt := newFastUITester(a.editor.View, 1000, 700)
	tt.Frame()

	imgToView := func(ix, iy float32) (float32, float32) {
		return a.editor.panX + ix*a.editor.zoom, a.editor.panY + iy*a.editor.zoom
	}

	sx, sy := imgToView(120, 120)
	ex, ey := imgToView(280, 120)
	dragPoints(tt, sx, sy, ex, ey)
	if len(a.editor.annotations) != 1 {
		t.Fatalf("expected 1 arrow annotation in Studio, got %d", len(a.editor.annotations))
	}
	if a.editor.selectedIdx != 0 {
		t.Fatalf("expected new Studio arrow to be selected, got %d", a.editor.selectedIdx)
	}

	// Drag arrow End handle to (340, 220)
	nx, ny := imgToView(340, 220)
	dragPoints(tt, ex, ey, nx, ny)
	if len(a.editor.annotations) != 1 {
		t.Fatalf("dragging arrow endpoint handle should redirect instead of creating a new arrow, got %d", len(a.editor.annotations))
	}
	arr := a.editor.annotations[0]
	if math.Abs(float64(arr.End.X-340)) > 4 || math.Abs(float64(arr.End.Y-220)) > 4 {
		t.Fatalf("expected redirected arrow End near (340,220), got (%.1f,%.1f)", arr.End.X, arr.End.Y)
	}

	// Ctrl+D duplicate in Studio
	tt.Key(ui.Ctrl, ui.KeyD)
	if len(a.editor.annotations) != 2 {
		t.Fatalf("expected Ctrl+D in Studio to duplicate arrow, got %d", len(a.editor.annotations))
	}
}
