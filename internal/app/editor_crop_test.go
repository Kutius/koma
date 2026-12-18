package app

import (
	"image/color"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"koma/internal/canvas"
	"koma/internal/ocr"
)

func TestPhase4Studio8WayPrecisionCropResizeAndMove(t *testing.T) {
	a := New()
	img := makeTwoToneTestImage(800, 500)
	a.editor.LoadImage(img, "crop-test")
	a.editor.selectTool(canvas.ToolCrop)

	tt := newFastUITester(a.editor.View, 1000, 700)
	tt.Frame()

	imgToView := func(ix, iy float32) (float32, float32) {
		return a.editor.panX + ix*a.editor.zoom, a.editor.panY + iy*a.editor.zoom
	}

	// 1. Draw initial crop box (100,100)-(300,250)
	x0, y0 := imgToView(100, 100)
	x1, y1 := imgToView(300, 250)
	dragPoints(tt, x0, y0, x1, y1)
	if !a.editor.hasCrop {
		t.Fatalf("expected crop box to be active")
	}

	// 2. Drag SE handle from (300,250) -> (420,330)
	nx, ny := imgToView(420, 330)
	dragPoints(tt, x1, y1, nx, ny)
	if math.Abs(float64(a.editor.cropX1-420)) > 4 || math.Abs(float64(a.editor.cropY1-330)) > 4 {
		t.Fatalf("expected SE crop handle resize to ~(420,330), got (%.1f,%.1f)", a.editor.cropX1, a.editor.cropY1)
	}

	// 3. Drag inside crop box from (250,200) -> (310,240) to move crop box (+60,+40)
	mx0, my0 := imgToView(250, 200)
	mx1, my1 := imgToView(310, 240)
	dragPoints(tt, mx0, my0, mx1, my1)
	if math.Abs(float64(a.editor.cropX0-160)) > 5 || math.Abs(float64(a.editor.cropY0-140)) > 5 {
		t.Fatalf("expected crop move to ~(160,140), got (%.1f,%.1f)", a.editor.cropX0, a.editor.cropY0)
	}
}

func TestQuickSaveAndSettingsSavePreferences(t *testing.T) {
	tmp := t.TempDir()
	cfgPath := filepath.Join(tmp, "settings.json")
	saveDir := filepath.Join(tmp, "captures")

	a := New()
	a.SetSettingsPath(cfgPath)
	a.SetSaveDir(saveDir)
	a.SetSaveFormat(SaveFormatJPEG)
	a.SetQuickSave(true)
	a.SetOCREngine(ocr.EnginePPOCRv6)
	if err := a.SetHotkey(HotkeyLong, "Alt+L"); err != nil {
		t.Fatalf("SetHotkey(HotkeyLong) failed: %v", err)
	}

	// Verify persistence across reload
	b := New()
	b.SetSettingsPath(cfgPath)
	if err := b.LoadSettings(); err != nil {
		t.Fatalf("LoadSettings failed: %v", err)
	}
	if b.SaveDir() != saveDir || b.SaveFormat() != SaveFormatJPEG || !b.QuickSave() || b.Hotkey(HotkeyLong) != "Alt+L" || b.OCREngine() != ocr.EnginePPOCRv6 {
		t.Fatalf("reloaded settings mismatch: dir=%q fmt=%q quick=%v long=%q ocr=%q",
			b.SaveDir(), b.SaveFormat(), b.QuickSave(), b.Hotkey(HotkeyLong), b.OCREngine())
	}

	// QuickSaveImage writes a valid JPEG file into saveDir without any dialog
	img := makeSolidTestImage(64, 48, color.RGBA{R: 10, G: 132, B: 255, A: 255})
	outPath, err := b.QuickSaveImage(img, nil)
	if err != nil {
		t.Fatalf("QuickSaveImage failed: %v", err)
	}
	if filepath.Dir(outPath) != saveDir || !strings.HasSuffix(outPath, ".jpg") {
		t.Fatalf("unexpected quick save path: %q", outPath)
	}
	info, err := os.Stat(outPath)
	if err != nil || info.Size() == 0 {
		t.Fatalf("expected non-empty saved JPEG at %q, err=%v", outPath, err)
	}
}

func TestStudioCropAspectRatioPresets(t *testing.T) {
	a := New()
	img := makeTwoToneTestImage(800, 500)
	a.editor.LoadImage(img, "crop-ratio-test")
	a.editor.selectTool(canvas.ToolCrop)

	if !a.editor.hasContextualControls() {
		t.Fatalf("expected ToolCrop contextual ratio bar visible before dragging")
	}

	tt := newFastUITester(a.editor.View, 1000, 700)
	tt.Frame()

	// 1. Clicking 16:9 with no active crop frames a centered 16:9 box inside image bounds.
	a.editor.setCropAspect(cropAspect16x9)
	if !a.editor.hasCrop {
		t.Fatalf("expected setCropAspect(16:9) to activate centered crop frame")
	}
	w := a.editor.cropX1 - a.editor.cropX0
	h := a.editor.cropY1 - a.editor.cropY0
	if math.Abs(float64(w/h-16.0/9.0)) > 0.02 {
		t.Fatalf("expected 16:9 crop ratio, got %.3f (%.1fx%.1f)", w/h, w, h)
	}
	if a.editor.cropX0 < 0 || a.editor.cropY0 < 0 || a.editor.cropX1 > 800 || a.editor.cropY1 > 500 {
		t.Fatalf("16:9 crop out of bounds: (%.1f,%.1f)-(%.1f,%.1f)", a.editor.cropX0, a.editor.cropY0, a.editor.cropX1, a.editor.cropY1)
	}

	// 2. Switching to 1:1 snaps existing crop box centered to 1:1.
	a.editor.setCropAspect(cropAspect1x1)
	w = a.editor.cropX1 - a.editor.cropX0
	h = a.editor.cropY1 - a.editor.cropY0
	if math.Abs(float64(w/h-1.0)) > 0.02 {
		t.Fatalf("expected 1:1 crop ratio after preset snap, got %.3f (%.1fx%.1f)", w/h, w, h)
	}

	// 3. Resizing an edge (E) while locked to 1:1 keeps 1:1 ratio and stays within image bounds.
	a.editor.cropOrigX0, a.editor.cropOrigY0 = a.editor.cropX0, a.editor.cropY0
	a.editor.cropOrigX1, a.editor.cropOrigY1 = a.editor.cropX1, a.editor.cropY1
	a.editor.cropDragMode = dragResizeE
	a.editor.updateCropDrag(a.editor.cropOrigX0+260, (a.editor.cropOrigY0+a.editor.cropOrigY1)*0.5, 800, 500, false, false)
	w = a.editor.cropX1 - a.editor.cropX0
	h = a.editor.cropY1 - a.editor.cropY0
	if math.Abs(float64(w/h-1.0)) > 0.02 {
		t.Fatalf("expected edge resize under 1:1 preset to maintain square ratio, got %.3f (%.1fx%.1f)", w/h, w, h)
	}

	// 4. Switching back to Free unlocks arbitrary aspect ratio on drag.
	a.editor.setCropAspect(cropAspectFree)
	a.editor.cropOrigX0, a.editor.cropOrigY0, a.editor.cropOrigX1, a.editor.cropOrigY1 = 100, 100, 300, 300
	a.editor.cropDragMode = dragResizeE
	a.editor.updateCropDrag(450, 200, 800, 500, false, false)
	if math.Abs(float64((a.editor.cropX1-a.editor.cropX0)-350)) > 1 || math.Abs(float64((a.editor.cropY1-a.editor.cropY0)-200)) > 1 {
		t.Fatalf("expected free edge resize to allow non-square 350x200, got %.1fx%.1f",
			a.editor.cropX1-a.editor.cropX0, a.editor.cropY1-a.editor.cropY0)
	}
}
