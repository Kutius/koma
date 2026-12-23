package app

import (
	"image"
	"image/color"
	"runtime"
	"testing"
	"weak"

	"github.com/egoist/mygo/ui"

	"koma/internal/canvas"
	"koma/internal/cutout"
	"koma/internal/winapi"
)

func TestEditorNoDuplicateRasterImgWithoutRasterAnnotations(t *testing.T) {
	a := New()
	ed := NewEditorState(a)

	img := image.NewRGBA(image.Rect(0, 0, 320, 200))
	ed.loadOwnedImage(img, nil, "test")

	if ed.baseImg != img {
		t.Fatalf("expected loadOwnedImage to adopt img without extra CloneRGBA")
	}
	if ed.rasterImg != nil {
		t.Fatalf("expected rasterImg == nil when no raster annotations exist")
	}
	if ed.rasterBmp == nil {
		t.Fatalf("expected rasterBmp to be initialized directly from baseImg")
	}
	bmpPtr := ed.rasterBmp

	// Adding a raster annotation creates rasterImg and reuses the same *ui.Bitmap via Update().
	ed.annotations = []canvas.Annotation{
		{
			ID:        1,
			Kind:      canvas.ToolPixelate,
			Start:     canvas.PointF{X: 10, Y: 10},
			End:       canvas.PointF{X: 100, Y: 100},
			BlockSize: 10,
		},
	}
	ed.rasterDirty = true
	ed.rebuildCaches()

	if ed.rasterImg == nil {
		t.Fatalf("expected rasterImg != nil when pixelate annotation exists")
	}
	if ed.rasterBmp != bmpPtr {
		t.Fatalf("expected rasterBmp to be updated in place rather than allocating a new GPU texture")
	}

	// Removing raster annotations releases rasterImg and keeps the same bitmap.
	rasterWeak := weak.Make(ed.rasterImg)
	ed.annotations = nil
	ed.rasterDirty = true
	ed.rebuildCaches()
	if ed.rasterImg != nil {
		t.Fatalf("expected rasterImg == nil after clearing raster annotations")
	}
	if ed.rasterBmp != bmpPtr {
		t.Fatalf("expected rasterBmp to stay reused after reverting to baseImg")
	}

	runtime.GC()
	runtime.GC()
	if rasterWeak.Value() != nil {
		t.Fatalf("expected old rasterImg to be garbage-collected after removing raster annotations")
	}
	runtime.KeepAlive(ed)
}

func TestEditorParkAndRestoreForTrayReleasesUncompressedPixels(t *testing.T) {
	a := New()
	ed := NewEditorState(a)

	img := image.NewRGBA(image.Rect(0, 0, 400, 300))
	img.Pix[0], img.Pix[1], img.Pix[2], img.Pix[3] = 42, 128, 210, 255
	ed.loadOwnedImage(img, nil, "park-test")
	ed.annotations = []canvas.Annotation{
		{ID: 1, Kind: canvas.ToolArrow, Start: canvas.PointF{X: 10, Y: 10}, End: canvas.PointF{X: 80, Y: 80}, Color: ui.Hex("#007AFF"), StrokeWidth: 4},
	}
	ed.pushUndo()

	weakBase := weak.Make(ed.baseImg)
	weakBmp := weak.Make(ed.rasterBmp)
	img = nil

	ed.ParkForTray()
	if ed.baseImg != nil || ed.rasterImg != nil || ed.rasterBmp != nil {
		t.Fatalf("expected ParkForTray to drop baseImg, rasterImg, and rasterBmp")
	}
	if len(ed.basePNG) == 0 {
		t.Fatalf("expected ParkForTray to keep compressed PNG bytes for transparent restore")
	}

	runtime.GC()
	runtime.GC()
	if weakBase.Value() != nil || weakBmp.Value() != nil {
		t.Fatalf("expected parked baseImg and rasterBmp to be garbage-collected")
	}

	// ExportComposite still works while parked (without keeping baseImg resident).
	if comp := ed.ExportComposite(); comp == nil || comp.Bounds().Dx() != 400 || comp.Bounds().Dy() != 300 {
		t.Fatalf("expected ExportComposite to work while parked, got %v", comp)
	}
	if ed.baseImg != nil {
		t.Fatalf("expected ExportComposite while parked not to leave baseImg resident")
	}

	// Reopening Studio restores baseImg and keeps annotations intact.
	ed.RestoreFromTray()
	if ed.baseImg == nil || ed.baseImg.Bounds().Dx() != 400 || ed.baseImg.Bounds().Dy() != 300 {
		t.Fatalf("expected RestoreFromTray to restore 400x300 baseImg")
	}
	if ed.baseImg.Pix[0] != 42 || ed.baseImg.Pix[1] != 128 || ed.baseImg.Pix[2] != 210 {
		t.Fatalf("restored pixel mismatch: got (%d,%d,%d)", ed.baseImg.Pix[0], ed.baseImg.Pix[1], ed.baseImg.Pix[2])
	}
	if len(ed.annotations) != 1 {
		t.Fatalf("expected annotations to survive ParkForTray/RestoreFromTray, got %d", len(ed.annotations))
	}
	runtime.KeepAlive(ed)
}

func TestOverlayReleaseBuffersFreesCaptureAndLoupe(t *testing.T) {
	a := New()
	img := GenerateSampleCanvas()
	ov := NewTestOverlayView(a, img, canvas.ToolPixelate)
	hdrBuf := &winapi.HDRFrame{
		Width:        16,
		Height:       16,
		SDRWhiteNits: 240,
		Float16:      make([]uint16, 16*16*4),
	}
	ov.pane.capture.HDR = hdrBuf
	tt := newFastUITester(ov.View, 860, 520)
	tt.Move(300, 200)
	tt.Frame()

	weakImg := weak.Make(img)
	weakBmp := weak.Make(ov.pane.bmp)
	weakHDR := weak.Make(hdrBuf)
	img = nil
	hdrBuf = nil

	ov.pane.releaseBuffers()
	tt = nil

	runtime.GC()
	runtime.GC()
	if weakImg.Value() != nil || weakBmp.Value() != nil || weakHDR.Value() != nil {
		t.Fatalf("expected overlay capture image, HDR frame, and bitmap to be garbage-collected after releaseBuffers")
	}
	runtime.KeepAlive(ov)
}

func TestHistoryByteBudgetEvictsOldEntries(t *testing.T) {
	a := New()
	img := image.NewRGBA(image.Rect(0, 0, 16, 16))
	// Each fake payload is 9 MiB: budget is 24 MiB, so at most 2 entries fit.
	big1 := make([]byte, 9<<20)
	big2 := make([]byte, 9<<20)
	big3 := make([]byte, 9<<20)
	weakOld := weak.Make(&big1[0])

	a.AddHistoryEntryWithPNG(img, big1, "first")
	big1 = nil
	a.AddHistoryEntryWithPNG(img, big2, "second")
	big2 = nil
	a.AddHistoryEntryWithPNG(img, big3, "third")
	big3 = nil

	a.mu.Lock()
	n := len(a.history)
	a.mu.Unlock()
	if n != 2 {
		t.Fatalf("expected history trimmed to 2 entries under 24 MiB cap, got %d", n)
	}
	runtime.GC()
	runtime.GC()
	if weakOld.Value() != nil {
		t.Fatalf("expected evicted history PNG buffer to be garbage-collected")
	}
	runtime.KeepAlive(a)
}

func TestWinAPICallbackReuse(t *testing.T) {
	// Calling ListMonitors and ListVisibleWindows repeatedly must reuse a single
	// static Win32 callback slot rather than leaking syscall.NewCallback entries.
	var firstCount int
	for i := 0; i < 20; i++ {
		mons := winapi.ListMonitors()
		if i == 0 {
			firstCount = len(mons)
		} else if len(mons) != firstCount {
			t.Fatalf("iteration %d: monitor count drifted from %d to %d", i, firstCount, len(mons))
		}
		_ = winapi.ListVisibleWindows()
	}
	if firstCount == 0 {
		t.Fatalf("expected at least 1 monitor from winapi.ListMonitors()")
	}
}

func TestScrollSessionCloseReleasesBuffers(t *testing.T) {
	a := New()
	img := GenerateSampleCanvas()
	h := NewTestScrollView(a, []*image.RGBA{img})
	tt := newFastUITester(h.View, 1120, 680)
	tt.Frame()

	weakPreview := weak.Make(h.session.previewReady)
	weakBmp := weak.Make(h.session.previewBmp)
	weakStitcher := weak.Make(h.session.stitcher)

	h.session.close()
	tt = nil

	runtime.GC()
	runtime.GC()
	if weakPreview.Value() != nil || weakBmp.Value() != nil || weakStitcher.Value() != nil {
		t.Fatalf("expected scroll session close() to release stitcher, previewRGBA, and previewBmp")
	}
	runtime.KeepAlive(h)
}

func TestRedactCacheReleasedOnClearAndPark(t *testing.T) {
	a := New()
	ed := NewEditorState(a)
	img := image.NewRGBA(image.Rect(0, 0, 400, 200))
	ed.loadOwnedImage(img, nil, "redact-mem")
	ed.ApplyOCRWordsForTest([]winapi.OCRWord{
		{Text: "alice@koma.dev", Rect: image.Rect(20, 20, 180, 44)},
		{Text: "普通标签", Rect: image.Rect(20, 60, 120, 84)},
	})
	if len(ed.rawOCRWords) == 0 || len(ed.ocrWords) == 0 || len(ed.ocrLines) == 0 {
		t.Fatalf("expected raw OCR, interactive token, and line caches to be populated")
	}
	ed.ParkForTray()
	if ed.rawOCRWords != nil || ed.ocrWords != nil || ed.ocrLines != nil {
		t.Fatalf("expected ParkForTray to release raw OCR, token, and line caches")
	}

	ov := NewTestOverlayView(a, img, canvas.ToolPixelate)
	ov.ApplyOCRWordsForTest([]winapi.OCRWord{
		{Text: "13800138000", Rect: image.Rect(20, 20, 140, 44)},
	})
	if len(ov.pane.rawOCRWords) == 0 || len(ov.pane.ocrWords) == 0 || len(ov.pane.ocrLines) == 0 {
		t.Fatalf("expected overlay OCR caches to be populated")
	}
	ov.pane.releaseBuffers()
	if ov.pane.rawOCRWords != nil || ov.pane.ocrWords != nil || ov.pane.ocrLines != nil {
		t.Fatalf("expected overlay releaseBuffers to release OCR caches")
	}
}

func TestOverlaySplicedImgCollectedOnClose(t *testing.T) {
	a := New()
	img := makeSolidTestImage(600, 400, color.RGBA{R: 30, G: 41, B: 59, A: 255})
	ov := NewTestOverlayView(a, img, canvas.ToolCutout)
	ov.SetSelectionBounds(100, 60, 500, 340)
	tt := newFastUITester(ov.View, 600, 400)
	tt.Frame()

	ov.pane.applyCutout(600, 400, cutout.Band{
		Valid: true,
		Axis:  cutout.AxisHorizontal,
		Start: 100,
		End:   160,
	})
	if ov.pane.splicedImg == nil || ov.pane.splicedBmp == nil {
		t.Fatalf("expected applyCutout to allocate splicedImg and splicedBmp")
	}
	if gotH := ov.pane.splicedImg.Bounds().Dy(); gotH != 220 {
		t.Fatalf("expected splicedImg height=220 (280-60), got %d", gotH)
	}

	weakSpliced := weak.Make(ov.pane.splicedImg)
	weakBmp := weak.Make(ov.pane.splicedBmp)

	ov.pane.session.closeAll()
	tt = nil

	runtime.GC()
	runtime.GC()
	if weakSpliced.Value() != nil || weakBmp.Value() != nil {
		t.Fatalf("expected splicedImg and splicedBmp to be garbage-collected after closeAll()")
	}
	runtime.KeepAlive(ov)
}

func TestEditorCloseToTrayReturnsHomeAndReleasesAllBuffers(t *testing.T) {
	a := New()
	img := makeSolidTestImage(400, 300, color.RGBA{R: 42, G: 128, B: 210, A: 255})
	a.OpenImageInEditor(img, "dismissed-edit")
	if a.editor.baseImg == nil || a.editor.activeHistoryID == 0 {
		t.Fatalf("expected Studio to hold opened image and linked history ID")
	}
	a.editor.annotations = []canvas.Annotation{
		{ID: 1, Kind: canvas.ToolRect, Start: canvas.PointF{X: 20, Y: 20}, End: canvas.PointF{X: 120, Y: 90}, Color: ui.Hex("#FF3B30"), StrokeWidth: 3},
	}
	a.editor.pushUndo()
	a.editor.historyOpen = true
	a.editor.captureOpen = true
	a.editor.OpenSettings()
	a.editor.SetToast("临时提示")

	weakBase := weak.Make(a.editor.baseImg)
	weakBmp := weak.Make(a.editor.rasterBmp)
	img = nil

	a.editor.CloseToTray()
	if a.editor.baseImg != nil || len(a.editor.basePNG) != 0 || a.editor.rasterImg != nil || a.editor.rasterBmp != nil {
		t.Fatalf("expected CloseToTray to release all document image/PNG/bitmap buffers")
	}
	if len(a.editor.annotations) != 0 || a.editor.activeHistoryID != 0 {
		t.Fatalf("expected CloseToTray to clear dismissed annotations and activeHistoryID")
	}
	if a.editor.historyOpen || a.editor.captureOpen || a.editor.settingsOpen || a.editor.toastMsg != "" {
		t.Fatalf("expected CloseToTray to dismiss transient panels and toast")
	}

	runtime.GC()
	runtime.GC()
	if weakBase.Value() != nil || weakBmp.Value() != nil {
		t.Fatalf("expected dismissed baseImg and rasterBmp to be garbage-collected after CloseToTray")
	}

	// Reopening Studio from tray must land cleanly on the Home stage rather than resurrecting the closed page.
	a.ShowEditor()
	if a.editor.baseImg != nil || len(a.editor.basePNG) != 0 {
		t.Fatalf("expected ShowEditor after CloseToTray to stay on Home stage (baseImg == nil)")
	}
	// The screenshot remains available in Recent Captures if the user wants it later.
	if len(a.history) != 1 {
		t.Fatalf("expected closed capture to remain accessible in History, got %d entries", len(a.history))
	}
	runtime.KeepAlive(a)
}

func TestDeleteActiveHistoryEntryDismissesStudioDocument(t *testing.T) {
	a := New()
	img1 := makeSolidTestImage(320, 200, color.RGBA{R: 10, G: 20, B: 30, A: 255})
	img2 := makeSolidTestImage(320, 200, color.RGBA{R: 40, G: 50, B: 60, A: 255})

	a.OpenImageInEditor(img1, "first")
	id1 := a.editor.activeHistoryID
	a.OpenImageInEditor(img2, "second")
	id2 := a.editor.activeHistoryID
	if id1 == 0 || id2 == 0 || id1 == id2 {
		t.Fatalf("expected distinct history IDs, got id1=%d id2=%d", id1, id2)
	}

	// Deleting a different (inactive) history entry must keep the active Studio document intact.
	a.DeleteHistoryEntry(id1)
	if a.editor.baseImg == nil || a.editor.activeHistoryID != id2 {
		t.Fatalf("deleting inactive history entry should not clear active Studio document")
	}

	// Deleting the currently open history entry dismisses Studio back to Home and won't reappear on tray open.
	a.DeleteHistoryEntry(id2)
	if a.editor.baseImg != nil || len(a.editor.basePNG) != 0 || a.editor.activeHistoryID != 0 {
		t.Fatalf("expected deleting active history entry to dismiss Studio document back to Home")
	}
	a.ShowEditor()
	if a.editor.baseImg != nil {
		t.Fatalf("expected ShowEditor after deleting active history entry to stay on Home stage")
	}
}
