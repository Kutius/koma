package app

import (
	"image"
	"image/color"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"weak"

	"github.com/egoist/mygo/ui"

	"koma/internal/canvas"
)

func TestRollDrawerFilterStarCleanupSearchAndStripUndoHeadless(t *testing.T) {
	a := New()
	img1 := makeSolidTestImage(320, 220, color.RGBA{R: 30, G: 100, B: 230, A: 255})
	img2 := makeSolidTestImage(320, 220, color.RGBA{R: 220, G: 90, B: 40, A: 255})
	img3 := makeSolidTestImage(320, 220, color.RGBA{R: 20, G: 160, B: 90, A: 255})

	id1 := a.AddHistoryEntryWithMeta(img1, nil, "代码截图", HistoryMeta{
		SourceApp:   "Code",
		SourceTitle: "main.go - koma",
		OCRText:     "func main() { fmt.Println(\"hello\") }",
	})
	id2 := a.AddHistoryEntryWithMeta(img2, nil, "聊天截图", HistoryMeta{
		SourceApp:   "WeChat",
		SourceTitle: "产品讨论",
		OCRText:     "明天评审界面方案",
	})
	_ = a.AddHistoryEntryWithMeta(img3, nil, "网页截图", HistoryMeta{
		SourceApp:   "Chrome",
		SourceTitle: "Release Notes",
	})
	a.ToggleHistoryStar(id1)

	tt := newFastUITester(a.editor.View, 1180, 760)
	tt.Frame()

	// Ctrl+F / Cmd+F opens Koma Roll and focuses search; layered Escape clears query then closes.
	tt.Key(primaryMod, ui.KeyF)
	tt.Frame()
	if !a.editor.historyOpen {
		t.Fatalf("expected PrimaryMod+F to open Koma Roll drawer")
	}
	a.editor.rollQuery = "评审"
	tt.Frame()
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if a.editor.rollQuery != "" || !a.editor.historyOpen {
		t.Fatalf("expected first Escape to clear rollQuery while keeping drawer open: query=%q open=%v", a.editor.rollQuery, a.editor.historyOpen)
	}
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if a.editor.historyOpen {
		t.Fatalf("expected second Escape to close Koma Roll drawer")
	}

	// Compose a 2-frame Koma Strip from Roll.
	if !a.ComposeStripFromHistory([]int{id1, id2}) {
		t.Fatalf("ComposeStripFromHistory failed")
	}
	tt.Frame()
	if a.editor.baseImg == nil || len(a.editor.stripFrames) != 2 {
		t.Fatalf("expected 2-frame strip loaded in Studio, got base=%v frames=%d", a.editor.baseImg != nil, len(a.editor.stripFrames))
	}

	// Switch live strip layout & reverse order in Studio, then verify Undo restores prior layout!
	origW, origH := a.editor.baseImg.Bounds().Dx(), a.editor.baseImg.Bounds().Dy()
	a.editor.mutateStrip(func() {
		a.editor.stripOpts.Layout = canvas.StripLayoutVertical
	})
	tt.Frame()
	vertW, vertH := a.editor.baseImg.Bounds().Dx(), a.editor.baseImg.Bounds().Dy()
	if vertH <= origH && vertW >= origW {
		t.Fatalf("expected switching horizontal -> vertical to change aspect ratio: (%d,%d) -> (%d,%d)", origW, origH, vertW, vertH)
	}
	firstCap := a.editor.stripFrames[0].Caption
	a.editor.reverseStripFrames()
	if a.editor.stripFrames[0].Caption == firstCap {
		t.Fatalf("expected reverseStripFrames to swap frame order")
	}
	// Undo x2 returns to original horizontal baseImg dimensions AND restores stripOpts + stripFrames order!
	a.editor.undo()
	a.editor.undo()
	if a.editor.baseImg.Bounds().Dx() != origW || a.editor.baseImg.Bounds().Dy() != origH {
		t.Fatalf("expected undo to restore original strip layout %dx%d, got %v", origW, origH, a.editor.baseImg.Bounds())
	}
	if a.editor.stripOpts.Layout != canvas.StripLayoutAuto || a.editor.stripFrames[0].Caption != firstCap {
		t.Fatalf("expected undo to restore stripOpts.Layout=auto & original frame order %q, got layout=%q first=%q",
			firstCap, a.editor.stripOpts.Layout, a.editor.stripFrames[0].Caption)
	}
	// Redo x2 re-applies vertical layout and reversed frame order cleanly.
	a.editor.redo()
	a.editor.redo()
	if a.editor.stripOpts.Layout != canvas.StripLayoutVertical || a.editor.stripFrames[0].Caption == firstCap {
		t.Fatalf("expected redo to restore vertical layout & reversed frame order")
	}

	// Two-click inline confirmation on "清理历史" -> "确认清理历史" prevents accidental 1-click wipe.
	a.editor.historyOpen = true
	tt.Frame()
	if err := tt.Click("清理历史"); err != nil {
		t.Fatalf("1st click 清理历史 failed: %v", err)
	}
	if len(a.history) < 3 {
		t.Fatalf("1st click on 清理历史 must arm confirmation without deleting entries, got len=%d", len(a.history))
	}
	if err := tt.Click("确认清理历史"); err != nil {
		t.Fatalf("2nd click 确认清理历史 failed: %v", err)
	}
	// Only ★ starred keepsake id1 remains!
	if len(a.history) != 1 || a.history[0].ID != id1 {
		t.Fatalf("2nd click 确认清理历史 remaining=%d, want only starred id=%d", len(a.history), id1)
	}

	// Clearing document must release strip source frames cleanly for GC.
	a.ComposeStripFromHistory([]int{id1, id1})
	weakFrame := weak.Make(a.editor.stripFrames[0].Image)
	a.editor.ClearDocument()
	tt.Frame()
	runtime.GC()
	runtime.GC()
	if weakFrame.Value() != nil {
		t.Fatalf("expected strip source frame to be garbage-collected after ClearDocument")
	}
	runtime.KeepAlive(a)
}

func TestCloseToTrayReleasesColdRollThumbnailsGC(t *testing.T) {
	a := New()
	for i := 0; i < 8; i++ {
		img := makeSolidTestImage(160, 100, color.RGBA{R: uint8(20 * i), G: 90, B: 180, A: 255})
		a.AddHistoryEntry(img, "frame")
	}
	a.mu.Lock()
	if a.history[6].Thumb == nil {
		a.mu.Unlock()
		t.Fatalf("expected hot entry 6 to hold initial thumbnail bitmap")
	}
	weakColdThumb := weak.Make(a.history[6].Thumb)
	a.mu.Unlock()

	a.editor.CloseToTray()
	runtime.GC()
	runtime.GC()
	if weakColdThumb.Value() != nil {
		t.Fatalf("expected CloseToTray to release cold Koma Roll thumbnail bitmaps beyond top 4")
	}
	a.mu.Lock()
	topKept := a.history[0].Thumb != nil
	a.mu.Unlock()
	if !topKept {
		t.Fatalf("expected top 4 Home thumbnails to stay warm")
	}
	runtime.KeepAlive(a)
}

func TestOverlayStripShortcutPopAndDoneButtonNeverDropsFrames(t *testing.T) {
	a := New()
	var copiedPNG []byte
	a.clipboardImageHook = func(b []byte) { copiedPNG = append([]byte(nil), b...) }

	sample := GenerateSampleCanvas()
	ov := NewTestOverlayView(a, sample, canvas.ToolSelect)
	tt := newFastUITester(ov.View, 860, 520)
	tt.Frame()

	// Press configurable shortcut F to collect frame 1.
	tt.Key(0, ui.KeyF)
	tt.Frame()
	if ov.pane.hasSelection {
		t.Fatalf("expected pressing F to collect frame 1 and clear selection")
	}
	if got := ov.pane.session.stripFrameCount(); got != 1 {
		t.Fatalf("stripFrameCount = %d, want 1", got)
	}

	// Collect a 2nd frame, then press Backspace while pre-selection to pop it back to 1.
	ov.pane.hasSelection = true
	ov.pane.selX0, ov.pane.selY0, ov.pane.selX1, ov.pane.selY1 = 40, 20, 420, 220
	tt.Frame()
	tt.Key(0, ui.KeyF)
	tt.Frame()
	if got := ov.pane.session.stripFrameCount(); got != 2 {
		t.Fatalf("stripFrameCount = %d, want 2", got)
	}
	tt.Key(0, ui.KeyBackspace)
	tt.Frame()
	if got := ov.pane.session.stripFrameCount(); got != 1 {
		t.Fatalf("expected Backspace to pop last strip frame back to 1, got %d", got)
	}

	// Place a top-center selection (verifying dock auto-dodge to bottom doesn't panic),
	// then click the bottom toolbar's primary "完成" CTA: it MUST compose frame 1 + frame 2!
	ov.pane.hasSelection = true
	ov.pane.selX0, ov.pane.selY0, ov.pane.selX1, ov.pane.selY1 = 220, 12, 640, 250
	tt.Frame()
	if err := tt.Click("完成"); err != nil {
		t.Fatalf("click toolbar 完成 failed: %v", err)
	}

	if len(copiedPNG) == 0 {
		t.Fatalf("expected clicking 完成 with collected strip frames to copy composed storyboard")
	}
	decoded := decodeImageRGBA(copiedPNG)
	// Single frame 2 was 420x238 DIP; 2-frame horizontal strip must be substantially wider!
	if decoded == nil || decoded.Bounds().Dx() < 600 {
		t.Fatalf("expected 2-frame horizontal strip width >= 600, got %v (frame 1 may have been dropped!)", decoded.Bounds())
	}
}

func TestRollAndStripVisualPreview(t *testing.T) {
	dir := os.Getenv("KOMA_PREVIEW_DIR")
	if dir == "" {
		return
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}

	a := New()
	sample := GenerateSampleCanvas()
	imgCode := makeSolidTestImage(420, 260, color.RGBA{R: 28, G: 36, B: 52, A: 255})
	imgWeb := makeSolidTestImage(420, 260, color.RGBA{R: 250, G: 251, B: 253, A: 255})
	imgChat := makeSolidTestImage(420, 260, color.RGBA{R: 22, G: 138, B: 96, A: 255})

	id1 := a.AddHistoryEntryWithMeta(sample, nil, "截图编辑", HistoryMeta{
		SourceApp:   "Code",
		SourceTitle: "strip_session.go - koma",
		OCRText:     "func ComposeStrip(frames []StripFrame)",
	})
	id2 := a.AddHistoryEntryWithMeta(imgWeb, nil, "快捷截图", HistoryMeta{
		SourceApp:   "Chrome",
		SourceTitle: "Liquid Glass Design System",
		OCRText:     "https://koma.app/design",
	})
	id3 := a.AddHistoryEntryWithMeta(imgChat, nil, "快捷截图", HistoryMeta{
		SourceApp:   "WeChat",
		SourceTitle: "产品讨论群",
		OCRText:     "明天评审分镜功能",
	})
	id4 := a.AddHistoryEntryWithMeta(imgCode, nil, "快捷截图", HistoryMeta{
		SourceApp: "Figma",
		QRText:    "https://koma.app",
	})
	a.ToggleHistoryStar(id1)
	_ = id4

	writePNG := func(name string, img image.Image) {
		t.Helper()
		data, err := canvas.EncodePNG(img)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, name), data, 0o644); err != nil {
			t.Fatal(err)
		}
	}

	// 1. Koma Roll drawer preview on Home stage
	a.editor.historyOpen = true
	ttRoll := ui.NewTesterWith(a.editor.View, 1180, 760, ui.TesterOptions{
		Preferences: ui.Preferences{ReduceMotion: true},
	})
	ttRoll.Frame()
	ttRoll.Frame()
	writePNG("exp_roll_drawer.png", ttRoll.Image())

	// 2. Koma Strip live storyboard Studio preview
	a.editor.historyOpen = false
	a.ComposeStripFromHistory([]int{id1, id2, id3})
	a.editor.stripOpts.ShowCaptions = true
	a.editor.recomputeStripDocument(false)
	ttStrip := ui.NewTesterWith(a.editor.View, 1180, 760, ui.TesterOptions{
		Preferences: ui.Preferences{ReduceMotion: true},
	})
	ttStrip.Frame()
	ttStrip.Frame()
	writePNG("exp_studio_strip.png", ttStrip.Image())

	// 3. Overlay live Strip filmstrip dock preview
	ov := NewTestOverlayView(a, sample, canvas.ToolSelect)
	ttOv := ui.NewTesterWith(ov.View, 1080, 680, ui.TesterOptions{
		Preferences: ui.Preferences{ReduceMotion: true},
	})
	ttOv.Frame()
	ov.pane.collectStripFrame(1080, 680)
	ov.pane.hasSelection = true
	ov.pane.selX0, ov.pane.selY0, ov.pane.selX1, ov.pane.selY1 = 180, 140, 820, 520
	ttOv.Frame()
	ttOv.Frame()
	writePNG("exp_overlay_strip.png", ttOv.Image())

	// 4. Settings General tab preview (Fullscreen Capture mode + SaveDir quick-open)
	a.editor.ClearDocument()
	a.editor.OpenSettings()
	ttSet := ui.NewTesterWith(a.editor.View, 1180, 760, ui.TesterOptions{
		Preferences: ui.Preferences{ReduceMotion: true},
	})
	ttSet.Frame()
	ttSet.Frame()
	writePNG("exp_settings_capture.png", ttSet.Image())
}
