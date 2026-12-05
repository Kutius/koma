package app

import (
	"image"
	"testing"

	"github.com/egoist/mygo/ui"

	"koma/internal/canvas"
)

// TestEditorUndoSharesBaseImgAndCapsAt24 verifies annotation undo snapshots share the
// immutable baseImg pointer without cloning pixels and stay capped at 24 entries.
func TestEditorUndoSharesBaseImgAndCapsAt24(t *testing.T) {
	a := New()
	ed := NewEditorState(a)
	img := image.NewRGBA(image.Rect(0, 0, 120, 80))
	ed.loadOwnedImage(img, nil, "undo-cap")

	for i := 0; i < 30; i++ {
		ed.pushUndo()
		ed.annotations = append(ed.annotations, canvas.Annotation{
			ID:   i + 1,
			Kind: canvas.ToolRect,
		})
	}
	if len(ed.undoStack) != 24 {
		t.Fatalf("expected editor undoStack capped at 24, got %d", len(ed.undoStack))
	}
	for i, snap := range ed.undoStack {
		if snap.Image != img {
			t.Fatalf("undo snapshot %d cloned baseImg instead of sharing pointer", i)
		}
	}
}

// TestOverlayUndoCapsAt24 verifies overlay annotation undo stays capped at 24 entries.
func TestOverlayUndoCapsAt24(t *testing.T) {
	a := New()
	img := image.NewRGBA(image.Rect(0, 0, 120, 80))
	ov := NewTestOverlayView(a, img, canvas.ToolRect)

	for i := 0; i < 30; i++ {
		ov.pane.pushUndo()
		ov.pane.annotations = append(ov.pane.annotations, canvas.Annotation{
			ID:   i + 1,
			Kind: canvas.ToolRect,
		})
	}
	if len(ov.pane.undoStack) != 24 {
		t.Fatalf("expected overlay undoStack capped at 24, got %d", len(ov.pane.undoStack))
	}
}

// TestOverlayToolbarPaddingClickDoesNotResetSelection enforces hit-testing isolation
// (toolbar is sibling of surface and bar.Clicked() absorbs stray clicks on padding/gaps).
func TestOverlayToolbarPaddingClickDoesNotResetSelection(t *testing.T) {
	a := New()
	sample := GenerateSampleCanvas()
	ov := NewTestOverlayView(a, sample, canvas.ToolSelect)
	tt := ui.NewTesterWith(ov.View, 860, 520, ui.TesterOptions{
		Preferences: ui.Preferences{ReduceMotion: true, ReduceTransparency: true},
	})
	if !ov.HasSelection() {
		t.Fatalf("expected initial overlay selection")
	}
	// Click right on the top-left corner padding of qq-main-bar (barX+3, barY+3).
	x0, y0, x1, y1 := ov.pane.normSel()
	barW := ov.pane.measuredMainW
	if barW <= 0 {
		barW = 540
	}
	barX, barY, _, _, _ := ComputeToolbarLayout(x0, y0, x1, y1, 860, 520, barW, 380, false)
	tt.ClickAt(barX+3, barY+3)
	if !ov.HasSelection() {
		t.Fatalf("stray click on qq-main-bar padding leaked through to overlay surface and reset selection")
	}
}

// TestTransparentViewsHaveTransparentCorners verifies transparent HUD and scroll views
// clear root background to ui.Transparent after c.SetTheme.
func TestTransparentViewsHaveTransparentCorners(t *testing.T) {
	a := New()
	opts := ui.TesterOptions{
		Preferences: ui.Preferences{ReduceMotion: true, ReduceTransparency: true},
	}

	toast := newGlobalToastHUD(a)
	toast.msg = "已复制"
	ttToast := ui.NewTesterWith(toast.view, 240, 68, opts)
	if got := ttToast.Image().RGBAAt(0, 0).A; got != 0 {
		t.Fatalf("globalToastHUD corner pixel alpha=%d, want 0 (transparent root)", got)
	}

	delay := newDelayCountdownHUD(a)
	delay.seconds = 3
	ttDelay := ui.NewTesterWith(delay.view, 196, 66, opts)
	if got := ttDelay.Image().RGBAAt(0, 0).A; got != 0 {
		t.Fatalf("delayCountdownHUD corner pixel alpha=%d, want 0 (transparent root)", got)
	}
}
