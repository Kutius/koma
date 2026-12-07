package app

import (
	"image"
	"math"
	"testing"

	"github.com/egoist/mygo/ui"

	"koma/internal/canvas"
)

func TestPhase2OverlayLoupeDrawDetachAndZoomStep(t *testing.T) {
	a := New()
	img := makePhase1TestImage(860, 520)
	h := NewTestOverlayView(a, img, canvas.ToolSelect)
	h.pane.annotations = nil
	h.pane.selectedIdx = -1

	tt := newFastUITester(h.View, 860, 520)

	// Press Z to activate ToolLoupe
	tt.Key(0, ui.KeyZ)
	if h.pane.activeTool != canvas.ToolLoupe {
		t.Fatalf("expected Z to activate ToolLoupe, got %v", h.pane.activeTool)
	}

	// Drag out a circular loupe lens at (200,120)-(300,220) (center 250,170)
	dragPoints(tt, 200, 120, 300, 220)
	if len(h.pane.annotations) != 1 || h.pane.annotations[0].Kind != canvas.ToolLoupe {
		t.Fatalf("expected 1 ToolLoupe annotation, got %+v", h.pane.annotations)
	}
	if h.pane.annotations[0].LoupeZoom != 2.0 {
		t.Fatalf("expected default loupe zoom 2.0, got %.1f", h.pane.annotations[0].LoupeZoom)
	}

	// Press ']' to step magnification 2x -> 3x
	tt.Key(0, ui.KeyBracketRight)
	if h.pane.annotations[0].LoupeZoom != 3.0 {
		t.Fatalf("expected ']' to step loupe zoom to 3.0, got %.1f", h.pane.annotations[0].LoupeZoom)
	}

	// Drag focal target handle from lens center (250,170) -> (450,250)
	dragPoints(tt, 250, 170, 450, 250)
	lp := h.pane.annotations[0]
	if !lp.HasLoupeTarget || math.Abs(float64(lp.LoupeTarget.X-450)) > 4 || math.Abs(float64(lp.LoupeTarget.Y-250)) > 4 {
		t.Fatalf("expected detached loupe target near (450,250), got Has=%v Target=%+v", lp.HasLoupeTarget, lp.LoupeTarget)
	}
}

func TestPhase2RepeatLastRegionViaRShortcut(t *testing.T) {
	a := New()
	img := makePhase1TestImage(860, 520)
	want := image.Rect(160, 90, 520, 330)
	a.RecordLastCaptureRegion("", want)
	if !a.HasLastCaptureRegion() {
		t.Fatalf("expected HasLastCaptureRegion() to be true")
	}

	p := newTestOverlayPane(a, img, captureModeArea)
	tt := newFastUITester(p.view, 860, 520)
	if p.hasSelection {
		t.Fatalf("expected no initial selection before pressing R")
	}

	tt.Key(0, ui.KeyR)
	if !p.hasSelection {
		t.Fatalf("expected pressing R before selection to restore last capture region")
	}
	got := p.selectionPxRect(860, 520)
	if got != want {
		t.Fatalf("restored selection = %v, want %v", got, want)
	}
}
