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
