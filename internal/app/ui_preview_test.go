package app

import (
	"image"
	"image/color"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"koma/internal/canvas"
	"koma/internal/winapi"
)

func TestFullscreenToolbarPlacementAlwaysVisible(t *testing.T) {
	cases := []struct {
		name           string
		x0, y0, x1, y1 float32
		viewW, viewH   float32
		showSub        bool
	}{
		{"normal_mid", 140, 70, 740, 410, 860, 520, false},
		{"normal_mid_with_sub", 140, 70, 740, 410, 860, 520, true},
		{"near_fullscreen_no_sub", 2, 2, 1918, 1078, 1920, 1080, false},
		{"near_fullscreen_with_sub", 2, 2, 1918, 1078, 1920, 1080, true},
		{"exact_fullscreen_no_sub", 0, 0, 1920, 1080, 1920, 1080, false},
		{"exact_fullscreen_with_sub", 0, 0, 1920, 1080, 1920, 1080, true},
		{"top_edge_selection", 100, 0, 700, 500, 860, 520, false},
	}

	const mainW, subW float32 = 740, 440
	for _, tc := range cases {
		barX, barY, subX, subY, _ := ComputeToolbarLayout(tc.x0, tc.y0, tc.x1, tc.y1, tc.viewW, tc.viewH, mainW, subW, tc.showSub)
		if barX < 16 || barX+mainW > tc.viewW-15 {
			t.Errorf("%s: main bar X=[%.1f, %.1f] outside viewport [16, %.1f]", tc.name, barX, barX+mainW, tc.viewW-16)
		}
		if barY < 16 || barY+44 > tc.viewH-15 {
			t.Errorf("%s: barY=%.1f (bottom=%.1f) outside viewport [16, %.1f]", tc.name, barY, barY+44, tc.viewH-16)
		}
		if tc.showSub {
			if subX < 16 || subX+subW > tc.viewW-15 {
				t.Errorf("%s: sub bar X=[%.1f, %.1f] outside viewport [16, %.1f]", tc.name, subX, subX+subW, tc.viewW-16)
			}
			if subY < 16 || subY+40 > tc.viewH-15 {
				t.Errorf("%s: subY=%.1f (bottom=%.1f) outside viewport [16, %.1f]", tc.name, subY, subY+40, tc.viewH-16)
			}
		}
	}
}

func TestScrollOverlayPlacementAlwaysVisible(t *testing.T) {
	cases := []struct {
		name           string
		x0, y0, x1, y1 float32
		viewW, viewH   float32
	}{
		{"mid_screen", 140, 72, 720, 532, 1120, 680},
		{"right_edge", 520, 72, 1100, 532, 1120, 680},
		{"left_edge", 12, 72, 620, 532, 1120, 680},
		{"near_fullscreen", 4, 4, 1916, 1076, 1920, 1080},
		{"exact_fullscreen", 0, 0, 1920, 1080, 1920, 1080},
	}

	const barW float32 = 376
	for _, tc := range cases {
		barR, prevR, showPrev := ComputeScrollOverlayLayout(tc.x0, tc.y0, tc.x1, tc.y1, tc.viewW, tc.viewH, barW)
		if barR.X < 16 || barR.X+barR.W > tc.viewW-15 {
			t.Errorf("%s: bar X=[%.1f, %.1f] outside [16, %.1f]", tc.name, barR.X, barR.X+barR.W, tc.viewW-16)
		}
		if barR.Y < 16 || barR.Y+barR.H > tc.viewH-15 {
			t.Errorf("%s: bar Y=[%.1f, %.1f] outside [16, %.1f]", tc.name, barR.Y, barR.Y+barR.H, tc.viewH-16)
		}
		if !showPrev {
			t.Errorf("%s: expected live preview card to be visible", tc.name)
			continue
		}
		if prevR.X < 16 || prevR.X+prevR.W > tc.viewW-15 {
			t.Errorf("%s: preview X=[%.1f, %.1f] outside [16, %.1f]", tc.name, prevR.X, prevR.X+prevR.W, tc.viewW-16)
		}
		if prevR.Y < 16 || prevR.Y+prevR.H > tc.viewH-15 {
			t.Errorf("%s: preview Y=[%.1f, %.1f] outside [16, %.1f]", tc.name, prevR.Y, prevR.Y+prevR.H, tc.viewH-16)
		}
		overlapX := prevR.X < barR.X+barR.W && prevR.X+prevR.W > barR.X
		overlapY := prevR.Y < barR.Y+barR.H && prevR.Y+prevR.H > barR.Y
		if overlapX && overlapY {
			t.Errorf("%s: preview %+v overlaps control bar %+v", tc.name, prevR, barR)
		}
	}
}

// newGlassPreviewTester renders full Liquid Glass Kage shaders with ReduceMotion: true
// so settled static preview captures evaluate 1 frame instead of ~28 CPU animation frames.
func newGlassPreviewTester(view func(*ui.Context), w, h int) *ui.Tester {
	return ui.NewTesterWith(view, w, h, ui.TesterOptions{
		Preferences: ui.Preferences{ReduceMotion: true, ReduceTransparency: false},
	})
}

func newPreviewUITester(view func(*ui.Context), w, h int, dumpDir string) *ui.Tester {
	if dumpDir != "" {
		return newGlassPreviewTester(view, w, h)
	}
	return newFastUITester(view, w, h)
}

// sampleDarkLiveOCRResult returns the 18-word Live OCR fixture aligned with GenerateSampleCanvas()
// inside the default overlay selection (140,70)..(740,410).
func sampleDarkLiveOCRResult() winapi.OCRResult {
	return winapi.OCRResult{
		Text:  "P99 LATENCY\n14.2 ms\n-18.4% vs last week\nTHROUGHPUT\n48.9k/s\n99.99% uptime\nFrame Render Time (D3D11 Native GPU)",
		Lines: []string{"P99 LATENCY", "14.2 ms", "-18.4% vs last week", "THROUGHPUT", "48.9k/s", "99.99% uptime", "Frame Render Time (D3D11 Native GPU)"},
		Words: []winapi.OCRWord{
			{Text: "P99", Rect: image.Rect(120, 30, 145, 44)},
			{Text: "LATENCY", Rect: image.Rect(149, 30, 204, 44)},
			{Text: "THROUGHPUT", Rect: image.Rect(322, 30, 408, 44)},
			{Text: "14.2", Rect: image.Rect(120, 54, 178, 82)},
			{Text: "ms", Rect: image.Rect(184, 54, 224, 82)},
			{Text: "48.9k/s", Rect: image.Rect(322, 54, 424, 82)},
			{Text: "-18.4%", Rect: image.Rect(120, 90, 162, 104)},
			{Text: "vs", Rect: image.Rect(166, 90, 180, 104)},
			{Text: "last", Rect: image.Rect(184, 90, 206, 104)},
			{Text: "week", Rect: image.Rect(210, 90, 240, 104)},
			{Text: "99.99%", Rect: image.Rect(322, 90, 366, 104)},
			{Text: "uptime", Rect: image.Rect(370, 90, 412, 104)},
			{Text: "Frame", Rect: image.Rect(124, 156, 168, 174)},
			{Text: "Render", Rect: image.Rect(172, 156, 224, 174)},
			{Text: "Time", Rect: image.Rect(228, 156, 264, 174)},
			{Text: "(D3D11", Rect: image.Rect(268, 156, 322, 174)},
			{Text: "Native", Rect: image.Rect(326, 156, 372, 174)},
			{Text: "GPU)", Rect: image.Rect(376, 156, 412, 174)},
		},
	}
}

// TestLiquidGlassShadersRenderSmoke verifies that full Liquid Glass Kage shaders
// (PresetLens, PresetCard, PresetTinted, InlineGlass) compile and render across
// Home, Overlay, and Studio views without panicking, while ReduceMotion keeps
// headless frame counts fast on CPU-only CI runners.
func TestLiquidGlassShadersRenderSmoke(t *testing.T) {
	opts := ui.TesterOptions{
		Preferences: ui.Preferences{ReduceMotion: true, ReduceTransparency: false},
	}

	a := New()
	ed := NewEditorState(a)
	ttHome := ui.NewTesterWith(ed.View, 640, 420, opts)
	if img := ttHome.Image(); img == nil || img.Bounds().Empty() {
		t.Fatalf("expected non-empty Liquid Glass Home render")
	}

	sample := GenerateSampleCanvas()
	ov := NewTestOverlayView(a, sample, canvas.ToolArrow)
	ttOv := ui.NewTesterWith(ov.View, 640, 420, opts)
	if img := ttOv.Image(); img == nil || img.Bounds().Empty() {
		t.Fatalf("expected non-empty Liquid Glass Overlay render")
	}

	ed.LoadImage(sample, "着色器冒烟")
	ed.AddDemoAnnotations()
	ttStudio := ui.NewTesterWith(ed.View, 640, 420, opts)
	if img := ttStudio.Image(); img == nil || img.Bounds().Empty() {
		t.Fatalf("expected non-empty Liquid Glass Studio render")
	}

	if dumpDir := os.Getenv("KOMA_PREVIEW_DIR"); dumpDir != "" {
		// Light document screenshot Live OCR contrast check
		lightSVG := ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" width="860" height="520" viewBox="0 0 860 520">
  <rect width="860" height="520" fill="#F8FAFC"/>
  <rect x="160" y="92" width="540" height="296" rx="14" fill="#FFFFFF" stroke="#E2E8F0" stroke-width="1"/>
  <text x="190" y="138" fill="#0F172A" font-family="Segoe UI, sans-serif" font-size="22" font-weight="700">Koma Live Text Contrast</text>
  <text x="190" y="182" fill="#334155" font-family="Segoe UI, sans-serif" font-size="16">Endpoint: https://api.koma.dev/v1/capture</text>
  <text x="190" y="220" fill="#334155" font-family="Segoe UI, sans-serif" font-size="16">Contact: support@koma.dev · Token: sk_live_94f2a8c1</text>
</svg>`))
		lightImg := lightSVG.Image(860, 520, color.White)
		for i := 3; i < len(lightImg.Pix); i += 4 {
			lightImg.Pix[i] = 255
		}
		ovLight := NewTestOverlayView(a, lightImg, canvas.ToolSelect)
		ttLight := ui.NewTesterWith(ovLight.View, 860, 520, opts)
		ovLight.ApplyLiveOCRResultForTest(winapi.OCRResult{
			Text:  "Koma Live Text Contrast\nEndpoint: https://api.koma.dev/v1/capture\nContact: support@koma.dev",
			Lines: []string{"Koma Live Text Contrast", "Endpoint: https://api.koma.dev/v1/capture", "Contact: support@koma.dev"},
			Words: []winapi.OCRWord{
				{Text: "Koma", Rect: image.Rect(50, 48, 112, 74)},
				{Text: "Live", Rect: image.Rect(118, 48, 160, 74)},
				{Text: "Text", Rect: image.Rect(166, 48, 212, 74)},
				{Text: "Contrast", Rect: image.Rect(218, 48, 306, 74)},
				{Text: "Endpoint:", Rect: image.Rect(50, 96, 122, 116)},
				{Text: "https://api.koma.dev/v1/capture", Rect: image.Rect(128, 96, 366, 116)},
				{Text: "Contact:", Rect: image.Rect(50, 134, 116, 154)},
				{Text: "support@koma.dev", Rect: image.Rect(122, 134, 268, 154)},
			},
		})
		// Click "https://api.koma.dev/v1/capture" (140+240=380, 70+106=176)
		ttLight.ClickAt(380, 176)
		savePreview(t, dumpDir, "v3_02e_qq_overlay_live_ocr_light.png", ttLight.Image())
	}
}

func TestKomaGlassworkAndToolbarClicks(t *testing.T) {
	dumpDir := os.Getenv("KOMA_PREVIEW_DIR")
	sample := GenerateSampleCanvas()

	t.Run("HomeStage", func(t *testing.T) {
		a := New()
		ed := NewEditorState(a)

		ttHome := newPreviewUITester(ed.View, 1220, 780, dumpDir)
		if !ttHome.HasText("区域截图") {
			t.Fatalf("expected primary Chinese capture CTA, got texts: %q", ttHome.Texts())
		}
		if !ttHome.HasText("长截图") {
			t.Fatalf("expected 长截图 pill on Home stage, got texts: %q", ttHome.Texts())
		}
		if dumpDir != "" {
			savePreview(t, dumpDir, "v3_01_home_glasswork.png", ttHome.Image())
			a.SetDarkMode(true)
			ttHomeDark := newGlassPreviewTester(ed.View, 1220, 780)
			savePreview(t, dumpDir, "v3_01b_home_dark.png", ttHomeDark.Image())
			a.SetDarkMode(false)
		}
	})

	t.Run("OverlayToolbarAndMosaic", func(t *testing.T) {
		a := New()
		ov := NewTestOverlayView(a, sample, canvas.ToolSelect)
		ttOv := newPreviewUITester(ov.View, 860, 520, dumpDir)

		if _, ok := ttOv.Find("长截图"); !ok {
			t.Fatalf("expected 长截图 button on QQ overlay toolbar")
		}
		if _, ok := ttOv.Find("提取文字"); !ok {
			t.Fatalf("expected 提取文字 (OCR) button on QQ overlay toolbar")
		}
		if _, ok := ttOv.Find("编辑"); !ok {
			t.Fatalf("expected 编辑 button on QQ overlay toolbar")
		}

		if err := ttOv.Click("箭头"); err != nil {
			t.Fatalf("overlay click 箭头 failed: %v", err)
		}
		if !ov.HasSelection() || ov.ActiveTool() != canvas.ToolArrow {
			t.Fatalf("after clicking 箭头: hasSelection=%v tool=%v, want true / ToolArrow", ov.HasSelection(), ov.ActiveTool())
		}
		if dumpDir != "" {
			savePreview(t, dumpDir, "v3_02_qq_overlay_glasswork.png", ttOv.Image())
		}

		if err := ttOv.Click("琥珀"); err != nil {
			t.Fatalf("overlay click color 琥珀 failed: %v", err)
		}
		if !ov.HasSelection() || ov.ColorIdx() != 1 {
			t.Fatalf("after clicking 琥珀: hasSelection=%v colorIdx=%d, want true / 1", ov.HasSelection(), ov.ColorIdx())
		}

		if err := ttOv.Click("马赛克"); err != nil {
			t.Fatalf("overlay click 马赛克 failed: %v", err)
		}
		if !ov.HasSelection() || ov.ActiveTool() != canvas.ToolPixelate {
			t.Fatalf("after clicking 马赛克: hasSelection=%v tool=%v, want true / ToolPixelate", ov.HasSelection(), ov.ActiveTool())
		}
		if ov.MosaicStyle() != canvas.MosaicCrystal {
			t.Fatalf("expected default mosaic style MosaicCrystal, got %v", ov.MosaicStyle())
		}
		if _, ok := ttOv.Find("智能打码"); !ok {
			t.Fatalf("expected 智能打码 button in overlay mosaic secondary bar")
		}
		if err := ttOv.Click("遮盖"); err != nil {
			t.Fatalf("overlay click 遮盖 failed: %v", err)
		}
		if ov.MosaicStyle() != canvas.MosaicRedact {
			t.Fatalf("after clicking 遮盖: mosaicStyle=%v, want MosaicRedact", ov.MosaicStyle())
		}
		if err := ttOv.Click("模糊"); err != nil {
			t.Fatalf("overlay click 模糊 style failed: %v", err)
		}
		if ov.MosaicStyle() != canvas.MosaicBlur {
			t.Fatalf("after clicking 模糊: mosaicStyle=%v, want MosaicBlur", ov.MosaicStyle())
		}
		if err := ttOv.Click("晶格"); err != nil {
			t.Fatalf("overlay click 晶格 failed: %v", err)
		}
		if ov.MosaicStyle() != canvas.MosaicCrystal {
			t.Fatalf("after clicking 晶格: mosaicStyle=%v, want MosaicCrystal", ov.MosaicStyle())
		}
		if n := ov.ApplyOCRWordsForTest([]winapi.OCRWord{
			{Text: "API Key: sk-proj-9a8b7c6d5e4f3a2b1c0d9e8f", Rect: image.Rect(190, 140, 560, 166)},
			{Text: "13800138000", Rect: image.Rect(190, 186, 330, 210)},
			{Text: "alice@koma.dev", Rect: image.Rect(360, 186, 520, 210)},
		}); n != 3 {
			t.Fatalf("expected 3 smart redactions applied on overlay, got %d", n)
		}
		if dumpDir != "" {
			ttOv.Frame()
			savePreview(t, dumpDir, "v3_02b_qq_overlay_mosaic_smart.png", ttOv.Image())
		}
		// Clicking directly on an existing mosaic block in ToolPixelate mode removes it cleanly,
		// and Ctrl+Z restores it.
		beforeRemove := len(ov.Annotations())
		ttOv.ClickAt(260, 198) // center of "13800138000" mosaic (190..330, 186..210)
		if got := len(ov.Annotations()); got != beforeRemove-1 {
			t.Fatalf("clicking existing mosaic block should remove it: got %d annotations, want %d", got, beforeRemove-1)
		}
		ttOv.Key(primaryMod, ui.KeyZ)
		if got := len(ov.Annotations()); got != beforeRemove {
			t.Fatalf("%sZ should restore clicked-off mosaic block: got %d annotations, want %d", primaryModPrefix, got, beforeRemove)
		}

		// In-place Live Text OCR previews on QQ overlay (optical scanning aura + borderless highlights)
		if dumpDir != "" {
			ovScan := NewTestOverlayView(a, sample, canvas.ToolSelect)
			ttScan := ui.NewTesterWith(ovScan.View, 860, 520, ui.TesterOptions{
				Preferences: ui.Preferences{ReduceMotion: false, ReduceTransparency: false},
			})
			ovScan.BeginLiveOCRScanForTest()
			ttScan.Frame()
			savePreview(t, dumpDir, "v3_02d_qq_overlay_live_ocr_scan.png", ttScan.Image())

			ovOCR := NewTestOverlayView(a, sample, canvas.ToolSelect)
			ttOCR := newGlassPreviewTester(ovOCR.View, 860, 520)
			ovOCR.ApplyLiveOCRResultForTest(sampleDarkLiveOCRResult())
			ttOCR.Frame()
			// Click "48.9k/s" (selection origin 140,70 + center 373,68 => 513, 138)
			ttOCR.ClickAt(513, 138)
			ttOCR.Frame()
			savePreview(t, dumpDir, "v3_02c_qq_overlay_live_ocr.png", ttOCR.Image())
		}
	})

	t.Run("FullscreenOverlayToggle", func(t *testing.T) {
		a := New()
		ov := NewTestOverlayView(a, sample, canvas.ToolSelect)
		ov.SetSelectionBounds(0, 0, 860, 520)
		ttFull := newPreviewUITester(ov.View, 860, 520, dumpDir)
		if err := ttFull.Click("矩形"); err != nil {
			t.Fatalf("fullscreen overlay click 矩形 failed: %v", err)
		}
		if !ov.HasSelection() || ov.ActiveTool() != canvas.ToolRect {
			t.Fatalf("after fullscreen clicking 矩形: hasSelection=%v tool=%v", ov.HasSelection(), ov.ActiveTool())
		}
		if dumpDir != "" {
			ttFull.Frame()
			savePreview(t, dumpDir, "v3_04_qq_fullscreen_overlay.png", ttFull.Image())
		}

		// Clicking active tool again toggles back to ToolSelect (classic QQ截图 behavior)
		if err := ttFull.Click("矩形"); err != nil {
			t.Fatalf("overlay re-click 矩形 failed: %v", err)
		}
		if !ov.HasSelection() || ov.ActiveTool() != canvas.ToolSelect {
			t.Fatalf("after toggling 矩形 off: hasSelection=%v tool=%v, want true / ToolSelect", ov.HasSelection(), ov.ActiveTool())
		}
	})

	t.Run("StudioEditorDock", func(t *testing.T) {
		a := New()
		ed := NewEditorState(a)
		a.AddHistoryEntry(sample, "示例画布")
		ed.LoadImage(sample, "示例画布")
		ed.AddDemoAnnotations()

		ttStudio := newPreviewUITester(ed.View, 1220, 780, dumpDir)
		if err := ttStudio.Click("马赛克"); err != nil {
			t.Fatalf("studio dock click 马赛克 failed: %v", err)
		}
		if ed.ActiveTool() != canvas.ToolPixelate {
			t.Fatalf("studio tool after clicking 马赛克 = %v, want ToolPixelate", ed.ActiveTool())
		}
		if _, ok := ttStudio.Find("智能打码"); !ok {
			t.Fatalf("expected 智能打码 button in studio mosaic secondary bar")
		}
		if err := ttStudio.Click("像素"); err != nil {
			t.Fatalf("studio click 像素 failed: %v", err)
		}
		if ed.MosaicStyle() != canvas.MosaicPixel {
			t.Fatalf("studio mosaicStyle after clicking 像素 = %v, want MosaicPixel", ed.MosaicStyle())
		}
		if err := ttStudio.Click("晶格"); err != nil {
			t.Fatalf("studio click 晶格 failed: %v", err)
		}
		if dumpDir != "" {
			ttStudio.Frame()
			savePreview(t, dumpDir, "v3_03b_studio_mosaic_bar.png", ttStudio.Image())
			savePreview(t, dumpDir, "v3_11_modern_mosaic_showcase.png", renderModernMosaicShowcase())
		}

		if err := ttStudio.Click("测距"); err != nil {
			t.Fatalf("studio dock click 测距 failed: %v", err)
		}
		if ed.ActiveTool() != canvas.ToolMeasure {
			t.Fatalf("studio tool after clicking 测距 = %v, want ToolMeasure", ed.ActiveTool())
		}
		if dumpDir != "" {
			savePreview(t, dumpDir, "v3_03_studio_glasswork_beautify.png", ttStudio.Image())

			a.ToggleDarkMode()
			ttStudioDark := newGlassPreviewTester(ed.View, 1220, 780)
			savePreview(t, dumpDir, "v3_05_studio_dark_glasswork.png", ttStudioDark.Image())

			ed.ApplyLiveOCRResultForTest(winapi.OCRResult{
				Text:  "Production Telemetry\n14.2 ms\n48.9k/s\nFrame Render Time (D3D11 Native GPU)",
				Lines: []string{"Production Telemetry", "14.2 ms", "48.9k/s", "Frame Render Time (D3D11 Native GPU)"},
				Words: []winapi.OCRWord{
					{Text: "Production", Rect: image.Rect(242, 28, 360, 52)},
					{Text: "Telemetry", Rect: image.Rect(366, 28, 474, 52)},
					{Text: "14.2", Rect: image.Rect(260, 124, 318, 152)},
					{Text: "ms", Rect: image.Rect(324, 124, 364, 152)},
					{Text: "48.9k/s", Rect: image.Rect(462, 124, 564, 152)},
					{Text: "Frame", Rect: image.Rect(264, 226, 308, 244)},
					{Text: "Render", Rect: image.Rect(312, 226, 364, 244)},
					{Text: "Time", Rect: image.Rect(368, 226, 404, 244)},
					{Text: "(D3D11", Rect: image.Rect(408, 226, 462, 244)},
					{Text: "Native", Rect: image.Rect(466, 226, 512, 244)},
					{Text: "GPU)", Rect: image.Rect(516, 226, 552, 244)},
				},
			})
			ttStudioDark.Frame()
			// Click "48.9k/s" in viewport coordinates using live fitted panX/panY/zoom
			ttStudioDark.ClickAt(ed.panX+513*ed.zoom, ed.panY+138*ed.zoom)
			ttStudioDark.Frame()
			savePreview(t, dumpDir, "v3_05b_studio_live_ocr.png", ttStudioDark.Image())
			ttStudioDark.Key(0, ui.KeyEscape)
			a.ToggleDarkMode()

			brightBg := makeSolidTestImage(860, 520, color.RGBA{R: 242, G: 245, B: 250, A: 255})
			ovLight := NewTestOverlayView(a, brightBg, canvas.ToolRect)
			ttOvLight := newGlassPreviewTester(ovLight.View, 860, 520)
			savePreview(t, dumpDir, "v3_06_qq_overlay_light_bg.png", ttOvLight.Image())

			// Annotation craft & Apple inline text composer QA previews
			savePreview(t, dumpDir, "v3_12_annotation_showcase.png", renderModernAnnotationShowcase())

			ovTxt := NewTestOverlayView(a, sample, canvas.ToolText)
			ttOvTxt := newGlassPreviewTester(ovTxt.View, 860, 520)
			ttOvTxt.ClickAt(280, 250)
			if !ovTxt.TextEditing() {
				t.Fatalf("v3_13: expected TextEditing()=true after ClickAt(280,250)")
			}
			ttOvTxt.Type("关键延迟指标")
			ttOvTxt.Advance(400 * time.Millisecond)
			savePreview(t, dumpDir, "v3_13_inline_text_composer_glass.png", ttOvTxt.Image())

			_ = ttOvTxt.Click("底色")
			ttOvTxt.Advance(250 * time.Millisecond)
			savePreview(t, dumpDir, "v3_13b_inline_text_composer_pill.png", ttOvTxt.Image())
		}

		// Corner gear button opens Settings sheet from Studio
		if err := ttStudio.Click("设置"); err != nil {
			t.Fatalf("studio click 设置 button failed: %v", err)
		}
		if !ed.SettingsOpen() {
			t.Fatalf("expected settings sheet to open after clicking 设置 on studio")
		}
		ed.CloseSettings()
	})

	t.Run("SettingsAndShortcuts", func(t *testing.T) {
		a := New()
		ed := NewEditorState(a)
		a.AddHistoryEntry(sample, "示例画布")

		ttSettings := newPreviewUITester(ed.View, 1220, 780, dumpDir)
		if err := ttSettings.Click("设置"); err != nil {
			t.Fatalf("home click 设置 button failed: %v", err)
		}
		if !ed.SettingsOpen() {
			t.Fatalf("expected settings sheet to open after clicking 设置 on home")
		}
		rowBeforeToast, ok := ttSettings.Find("开机自启")
		if !ok {
			t.Fatalf("expected 开机自启 row in settings sheet")
		}
		if err := ttSettings.Click("开机自启"); err != nil {
			t.Fatalf("click 开机自启 switch failed: %v", err)
		}
		if !a.OpenAtLogin() {
			t.Fatalf("expected OpenAtLogin() == true after toggling switch")
		}
		// Verify popping up Toast does NOT shift the Settings sheet or scrim vertically!
		ttSettings.Frame()
		rowWithToast, ok := ttSettings.Find("开机自启")
		if !ok {
			t.Fatalf("expected 开机自启 row while toast visible")
		}
		if diff := rowWithToast.Y - rowBeforeToast.Y; diff < -1 || diff > 1 {
			t.Fatalf("toast shifted settings sheet vertically: before=%.1f withToast=%.1f", rowBeforeToast.Y, rowWithToast.Y)
		}
		toastRect, ok := ttSettings.Find("已开启开机自启（后台静默驻留" + traySurfaceName + "）")
		if !ok || toastRect.Y < 40 || toastRect.Y > 120 {
			t.Fatalf("expected floating toast near top (Y~64), got ok=%v rect=%+v", ok, toastRect)
		}
		// Verify software update controls inside Settings -> General tab
		updateChecks := 0
		a.SetTestUpdateState("", func() { updateChecks++ })
		if err := ttSettings.Click("检查更新"); err != nil {
			t.Fatalf("click 检查更新 failed: %v", err)
		}
		if updateChecks != 1 {
			t.Fatalf("expected CheckForUpdates count = 1, got %d", updateChecks)
		}
		if dumpDir != "" {
			ttSettings.Frame()
			savePreview(t, dumpDir, "v3_07_settings_light.png", ttSettings.Image())

			// Capture one mid-animation meniscus stretch snapshot with motion enabled (only 3 frames).
			ttStretch := ui.NewTester(ed.View, 1220, 780)
			_ = ttStretch.Click("选择外观")
			ttStretch.Advance(45 * time.Millisecond)
			savePreview(t, dumpDir, "v3_07b_settings_select_stretch_light.png", ttStretch.Image())

			_ = ttSettings.Click("选择外观")
			ttSettings.Frame()
			savePreview(t, dumpDir, "v3_07c_settings_select_open_light.png", ttSettings.Image())
			ttSettings.Key(0, ui.KeyEscape)
			ttSettings.Frame()

			a.SetDarkMode(true)
			ttSettingsDark := newGlassPreviewTester(ed.View, 1220, 780)
			savePreview(t, dumpDir, "v3_08_settings_dark.png", ttSettingsDark.Image())
			_ = ttSettingsDark.Click("选择识别引擎")
			ttSettingsDark.Frame()
			savePreview(t, dumpDir, "v3_08b_settings_select_open_dark.png", ttSettingsDark.Image())
			ttSettingsDark.Key(0, ui.KeyEscape)
			ttSettingsDark.Frame()
			a.SetDarkMode(false)
		}

		// Switch to Shortcuts tab and record Alt+Q for 区域截图 + clear 全屏截图
		if err := ttSettings.Click("快捷键"); err != nil {
			t.Fatalf("click 快捷键 tab failed: %v", err)
		}
		if !ed.SettingsOnShortcutsTab() {
			t.Fatalf("expected Settings to switch to Shortcuts tab")
		}
		if err := ttSettings.Click("修改区域截图快捷键"); err != nil {
			t.Fatalf("click 修改区域截图快捷键 failed: %v", err)
		}
		if ed.RecordingHotkey() != HotkeyArea {
			t.Fatalf("expected RecordingHotkey == HotkeyArea, got %q", ed.RecordingHotkey())
		}
		ttSettings.Key(ui.Alt, ui.KeyQ)
		if got := a.Hotkey(HotkeyArea); got != "Alt+Q" {
			t.Fatalf("after recording Alt+Q, HotkeyArea = %q, want Alt+Q", got)
		}
		if err := ttSettings.Click("清除全屏截图快捷键"); err != nil {
			t.Fatalf("click 清除全屏截图快捷键 failed: %v", err)
		}
		if got := a.Hotkey(HotkeyFull); got != "" {
			t.Fatalf("after canceling 全屏截图 hotkey, got %q, want empty", got)
		}
		if dumpDir != "" {
			ttSettings.Frame()
			savePreview(t, dumpDir, "v3_07d_settings_shortcuts_light.png", ttSettings.Image())

			a.SetDarkMode(true)
			ttShortcutsDark := newGlassPreviewTester(ed.View, 1220, 780)
			savePreview(t, dumpDir, "v3_08c_settings_shortcuts_dark.png", ttShortcutsDark.Image())
			a.SetDarkMode(false)
		}

		// Reset defaults restores all global shortcuts
		if err := ttSettings.Click("恢复默认"); err != nil {
			t.Fatalf("click 恢复默认 failed: %v", err)
		}
		if a.Hotkey(HotkeyArea) != DefaultHotkeyArea || a.Hotkey(HotkeyFull) != DefaultHotkeyFull {
			t.Fatalf("expected default hotkeys after 恢复默认, got area=%q full=%q", a.Hotkey(HotkeyArea), a.Hotkey(HotkeyFull))
		}
		ed.CloseSettings()

		if dumpDir != "" {
			ttHist := newGlassPreviewTester(ed.View, 1220, 780)
			_ = ttHist.Click("最近截图")
			ttHist.Frame()
			savePreview(t, dumpDir, "v3_08d_history_light.png", ttHist.Image())

			a.SetDarkMode(true)
			ttHistDark := newGlassPreviewTester(ed.View, 1220, 780)
			savePreview(t, dumpDir, "v3_08e_history_dark.png", ttHistDark.Image())
			ttHistDark.Key(0, ui.KeyEscape)
			a.SetDarkMode(false)
		}
	})

	t.Run("ScrollOverlay", func(t *testing.T) {
		a := New()
		scrollFrames := generateTestScrollFrames(580, 460)
		sc := NewTestScrollView(a, scrollFrames)
		if sc.StitchedHeight() <= 460 {
			t.Fatalf("expected stitched height > 460 after feeding scrolled frames, got %d", sc.StitchedHeight())
		}
		ttScroll := newPreviewUITester(sc.View, 1120, 680, dumpDir)
		if !ttScroll.HasText("自动滚动") || !ttScroll.HasText("完成") {
			t.Fatalf("expected 自动滚动 & 完成 on scroll control bar, got texts: %q", ttScroll.Texts())
		}
		if err := ttScroll.Click("自动滚动"); err != nil {
			t.Fatalf("scroll overlay click 自动滚动 failed: %v", err)
		}
		if !sc.AutoScrolling() {
			t.Fatalf("expected AutoScrolling() == true after clicking 自动滚动")
		}
		savePreview(t, dumpDir, "v3_09_scroll_overlay.png", ttScroll.Image())
		// Capture area interior MUST remain fully transparent (A==0) so the live desktop shows through!
		if px := ttScroll.Image().RGBAAt(400, 300); px.A != 0 {
			t.Fatalf("expected transparent capture interior (A=0), got %+v", px)
		}
		if err := ttScroll.Click("暂停滚动"); err != nil {
			t.Fatalf("scroll overlay click 暂停滚动 failed: %v", err)
		}
		if sc.AutoScrolling() {
			t.Fatalf("expected AutoScrolling() == false after clicking 暂停")
		}
		if err := ttScroll.Click("取消"); err != nil {
			t.Fatalf("scroll overlay click 取消 failed: %v", err)
		}
		if !sc.Closed() {
			t.Fatalf("expected scroll session Closed() == true after clicking 取消")
		}
	})

	t.Run("OCRResultCard", func(t *testing.T) {
		a := New()
		ocrView := NewTestOCRView(a, "Koma — 一帧清光，恰如其分。\nFrame the moment, effortlessly.", 2)
		ttOCR := newPreviewUITester(ocrView, 480, 380, dumpDir)
		if !ttOCR.HasText("文字识别") || !ttOCR.HasText("复制并关闭") {
			t.Fatalf("expected OCR result view controls, got texts: %q", ttOCR.Texts())
		}
		if dumpDir != "" {
			savePreview(t, dumpDir, "v3_10_ocr_result.png", ttOCR.Image())
		}
	})
}

func generateTestScrollFrames(w, h int) []*image.RGBA {
	const totalH = 1280
	page := image.NewRGBA(image.Rect(0, 0, w, totalH))
	for y := 0; y < totalH; y++ {
		cardIdx := y / 100
		localY := y % 100
		for x := 0; x < w; x++ {
			c := color.RGBA{R: 242, G: 245, B: 252, A: 255}
			if x >= 18 && x < w-18 && localY >= 10 && localY < 88 {
				c = color.RGBA{R: 255, G: 255, B: 255, A: 255}
				if localY < 32 {
					c = color.RGBA{
						R: uint8(35 + (cardIdx*47)%170),
						G: uint8(95 + (cardIdx*73)%130),
						B: uint8(190 + (cardIdx*29)%60),
						A: 255,
					}
				} else if localY%16 >= 4 && localY%16 <= 9 && x > 36 && x < w-50-((cardIdx*37+localY*11)%140) {
					if ((x/6 + cardIdx*13 + localY*7) % 5) != 0 {
						c = color.RGBA{R: 30, G: 41, B: 59, A: 255}
					}
				}
			}
			page.SetRGBA(x, y, c)
		}
	}
	offsets := []int{0, 180, 380, 580, 780}
	frames := make([]*image.RGBA, 0, len(offsets))
	for _, off := range offsets {
		f := image.NewRGBA(image.Rect(0, 0, w, h))
		for y := 0; y < h; y++ {
			copy(f.Pix[y*f.Stride:(y+1)*f.Stride], page.Pix[(off+y)*page.Stride:(off+y)*page.Stride+w*4])
		}
		frames = append(frames, f)
	}
	return frames
}

func renderModernMosaicShowcase() *image.RGBA {
	svg := `<svg xmlns="http://www.w3.org/2000/svg" width="820" height="420" viewBox="0 0 820 420">
		<rect width="820" height="420" fill="#F4F6FA"/>
		<rect x="24" y="24" width="374" height="372" rx="18" fill="#FFFFFF" stroke="#E2E8F0" stroke-width="1.5"/>
		<text x="48" y="64" fill="#0F172A" font-family="Segoe UI, sans-serif" font-size="18" font-weight="700">Light UI · Sensitive Redaction</text>
		<text x="48" y="114" fill="#64748B" font-family="Segoe UI, sans-serif" font-size="14" font-weight="600">Crystal:</text>
		<text x="128" y="114" fill="#0F172A" font-family="Consolas, monospace" font-size="15" font-weight="600">sk-proj-9a8b7c6d5e4f3a2b1c</text>
		<text x="48" y="170" fill="#64748B" font-family="Segoe UI, sans-serif" font-size="14" font-weight="600">Pixel:</text>
		<text x="128" y="170" fill="#0F172A" font-family="Consolas, monospace" font-size="15" font-weight="600">138-0013-8000 / alice@koma.dev</text>
		<text x="48" y="226" fill="#64748B" font-family="Segoe UI, sans-serif" font-size="14" font-weight="600">Redact:</text>
		<text x="128" y="226" fill="#0F172A" font-family="Consolas, monospace" font-size="15" font-weight="600">Bearer eyJhbGciOiJIUzI1NiJ9</text>
		<text x="48" y="282" fill="#64748B" font-family="Segoe UI, sans-serif" font-size="14" font-weight="600">Blur:</text>
		<text x="128" y="282" fill="#0F172A" font-family="Consolas, monospace" font-size="15" font-weight="600">192.168.10.42:8443</text>
		<rect x="48" y="314" width="324" height="58" rx="12" fill="#DBEAFE"/>
		<circle cx="90" cy="343" r="18" fill="#2563EB"/>
		<rect x="124" y="328" width="160" height="11" rx="5" fill="#1E40AF"/>
		<rect x="124" y="348" width="218" height="10" rx="5" fill="#60A5FA"/>

		<rect x="422" y="24" width="374" height="372" rx="18" fill="#151821" stroke="#2A3040" stroke-width="1.5"/>
		<text x="446" y="64" fill="#F8FAFC" font-family="Segoe UI, sans-serif" font-size="18" font-weight="700">Dark Terminal · Redaction</text>
		<text x="446" y="114" fill="#94A3B8" font-family="Segoe UI, sans-serif" font-size="14" font-weight="600">Crystal:</text>
		<text x="526" y="114" fill="#38BDF8" font-family="Consolas, monospace" font-size="15" font-weight="600">sk-proj-9a8b7c6d5e4f3a2b1c</text>
		<text x="446" y="170" fill="#94A3B8" font-family="Segoe UI, sans-serif" font-size="14" font-weight="600">Pixel:</text>
		<text x="526" y="170" fill="#34D399" font-family="Consolas, monospace" font-size="15" font-weight="600">138-0013-8000 / alice@koma.dev</text>
		<text x="446" y="226" fill="#94A3B8" font-family="Segoe UI, sans-serif" font-size="14" font-weight="600">Redact:</text>
		<text x="526" y="226" fill="#F472B6" font-family="Consolas, monospace" font-size="15" font-weight="600">Bearer eyJhbGciOiJIUzI1NiJ9</text>
		<text x="446" y="282" fill="#94A3B8" font-family="Segoe UI, sans-serif" font-size="14" font-weight="600">Blur:</text>
		<text x="526" y="282" fill="#FBBF24" font-family="Consolas, monospace" font-size="15" font-weight="600">192.168.10.42:8443</text>
		<rect x="446" y="314" width="324" height="58" rx="12" fill="#1E293B"/>
		<circle cx="488" cy="343" r="18" fill="#0EA5E9"/>
		<rect x="522" y="328" width="160" height="11" rx="5" fill="#38BDF8"/>
		<rect x="522" y="348" width="218" height="10" rx="5" fill="#818CF8"/>
	</svg>`
	parsed, err := ui.ParseSVG([]byte(svg))
	if err != nil {
		return nil
	}
	base := parsed.Image(820, 420, color.White)
	anns := []canvas.Annotation{
		// Light card
		{ID: 1, Kind: canvas.ToolPixelate, MosaicStyle: canvas.MosaicCrystal, Start: canvas.PointF{X: 122, Y: 95}, End: canvas.PointF{X: 372, Y: 124}, BlockSize: 12},
		{ID: 2, Kind: canvas.ToolPixelate, MosaicStyle: canvas.MosaicPixel, Start: canvas.PointF{X: 122, Y: 151}, End: canvas.PointF{X: 378, Y: 180}, BlockSize: 12},
		{ID: 3, Kind: canvas.ToolPixelate, MosaicStyle: canvas.MosaicRedact, Start: canvas.PointF{X: 122, Y: 207}, End: canvas.PointF{X: 374, Y: 236}, BlockSize: 12},
		{ID: 4, Kind: canvas.ToolPixelate, MosaicStyle: canvas.MosaicBlur, Start: canvas.PointF{X: 122, Y: 263}, End: canvas.PointF{X: 312, Y: 292}, BlockSize: 14},
		{ID: 5, Kind: canvas.ToolPixelate, MosaicStyle: canvas.MosaicCrystal, Start: canvas.PointF{X: 48, Y: 314}, End: canvas.PointF{X: 372, Y: 372}, BlockSize: 14},
		// Dark card
		{ID: 6, Kind: canvas.ToolPixelate, MosaicStyle: canvas.MosaicCrystal, Start: canvas.PointF{X: 520, Y: 95}, End: canvas.PointF{X: 770, Y: 124}, BlockSize: 12},
		{ID: 7, Kind: canvas.ToolPixelate, MosaicStyle: canvas.MosaicPixel, Start: canvas.PointF{X: 520, Y: 151}, End: canvas.PointF{X: 776, Y: 180}, BlockSize: 12},
		{ID: 8, Kind: canvas.ToolPixelate, MosaicStyle: canvas.MosaicRedact, Start: canvas.PointF{X: 520, Y: 207}, End: canvas.PointF{X: 772, Y: 236}, BlockSize: 12},
		{ID: 9, Kind: canvas.ToolPixelate, MosaicStyle: canvas.MosaicBlur, Start: canvas.PointF{X: 520, Y: 263}, End: canvas.PointF{X: 710, Y: 292}, BlockSize: 14},
		{ID: 10, Kind: canvas.ToolPixelate, MosaicStyle: canvas.MosaicCrystal, Start: canvas.PointF{X: 446, Y: 314}, End: canvas.PointF{X: 770, Y: 372}, BlockSize: 14},
	}
	return canvas.RenderRasterEffects(base, anns)
}

func renderModernAnnotationShowcase() *image.RGBA {
	svg := `<svg xmlns="http://www.w3.org/2000/svg" width="880" height="440" viewBox="0 0 880 440">
		<rect width="880" height="440" fill="#EFF2F7"/>
		<rect x="24" y="24" width="404" height="392" rx="18" fill="#FFFFFF" stroke="#E2E8F0" stroke-width="1.5"/>
		<text x="48" y="60" fill="#0F172A" font-family="Segoe UI, sans-serif" font-size="17" font-weight="700">Light Surface · Modern Annotations</text>
		<rect x="48" y="84" width="150" height="68" rx="10" fill="#F8FAFC" stroke="#E2E8F0" stroke-width="1"/>
		<text x="64" y="114" fill="#334155" font-family="Segoe UI, sans-serif" font-size="13" font-weight="600">API Gateway</text>
		<text x="64" y="136" fill="#64748B" font-family="Segoe UI, sans-serif" font-size="12">99.98% healthy</text>
		<rect x="234" y="84" width="170" height="68" rx="10" fill="#F8FAFC" stroke="#E2E8F0" stroke-width="1"/>
		<text x="250" y="114" fill="#0F172A" font-family="Segoe UI, sans-serif" font-size="13" font-weight="600">Latency Budget</text>
		<text x="250" y="136" fill="#64748B" font-family="Segoe UI, sans-serif" font-size="12">Target &lt; 16.0 ms</text>
		<text x="52" y="220" fill="#0F172A" font-family="Segoe UI, sans-serif" font-size="14">Highlighted key metric line for instant review</text>

		<rect x="452" y="24" width="404" height="392" rx="18" fill="#131620" stroke="#262C3C" stroke-width="1.5"/>
		<text x="476" y="60" fill="#F8FAFC" font-family="Segoe UI, sans-serif" font-size="17" font-weight="700">Dark Surface · Modern Annotations</text>
		<rect x="476" y="84" width="150" height="68" rx="10" fill="#1B2030" stroke="#2D3548" stroke-width="1"/>
		<text x="492" y="114" fill="#E2E8F0" font-family="Segoe UI, sans-serif" font-size="13" font-weight="600">API Gateway</text>
		<text x="492" y="136" fill="#94A3B8" font-family="Segoe UI, sans-serif" font-size="12">99.98% healthy</text>
		<rect x="662" y="84" width="170" height="68" rx="10" fill="#1B2030" stroke="#2D3548" stroke-width="1"/>
		<text x="678" y="114" fill="#F8FAFC" font-family="Segoe UI, sans-serif" font-size="13" font-weight="600">Latency Budget</text>
		<text x="678" y="136" fill="#94A3B8" font-family="Segoe UI, sans-serif" font-size="12">Target &lt; 16.0 ms</text>
		<text x="480" y="220" fill="#E2E8F0" font-family="Segoe UI, sans-serif" font-size="14">Highlighted key metric line for instant review</text>
	</svg>`
	parsed, err := ui.ParseSVG([]byte(svg))
	if err != nil {
		return nil
	}
	base := parsed.Image(880, 440, color.White)
	for i := 3; i < len(base.Pix); i += 4 {
		base.Pix[i] = 255
	}
	p := canvas.DefaultPalette
	anns := []canvas.Annotation{
		// Light card
		{ID: 1, Kind: canvas.ToolRect, Start: canvas.PointF{X: 44, Y: 80}, End: canvas.PointF{X: 202, Y: 156}, Color: p[4].Color, StrokeWidth: 3, Rounded: true},
		{ID: 2, Kind: canvas.ToolArrow, Start: canvas.PointF{X: 210, Y: 184}, End: canvas.PointF{X: 248, Y: 146}, Color: p[0].Color, StrokeWidth: 4},
		{ID: 3, Kind: canvas.ToolCounter, Start: canvas.PointF{X: 48, Y: 84}, Color: p[4].Color, CounterNum: 1},
		{ID: 4, Kind: canvas.ToolCounter, Start: canvas.PointF{X: 238, Y: 84}, Color: p[1].Color, CounterNum: 2},
		{ID: 5, Kind: canvas.ToolHighlighter, Points: []canvas.PointF{{X: 52, Y: 215}, {X: 356, Y: 215}}, Color: p[2].Color, StrokeWidth: 4},
		{ID: 6, Kind: canvas.ToolText, Start: canvas.PointF{X: 60, Y: 256}, Color: p[0].Color, Text: "关键路径 · 14.2 ms", FontSize: 16, Filled: true},
		{ID: 7, Kind: canvas.ToolText, Start: canvas.PointF{X: 242, Y: 256}, Color: p[5].Color, Text: "Smooth Stroke", FontSize: 18, Filled: false},
		{ID: 8, Kind: canvas.ToolRect, Start: canvas.PointF{X: 52, Y: 312}, End: canvas.PointF{X: 214, Y: 374}, Color: p[3].Color, StrokeWidth: 3, Rounded: true, Filled: true},
		{ID: 9, Kind: canvas.ToolEllipse, Start: canvas.PointF{X: 240, Y: 312}, End: canvas.PointF{X: 396, Y: 374}, Color: p[6].Color, StrokeWidth: 3},
		// Dark card
		{ID: 10, Kind: canvas.ToolRect, Start: canvas.PointF{X: 472, Y: 80}, End: canvas.PointF{X: 630, Y: 156}, Color: p[4].Color, StrokeWidth: 3, Rounded: true},
		{ID: 11, Kind: canvas.ToolArrow, Start: canvas.PointF{X: 638, Y: 184}, End: canvas.PointF{X: 676, Y: 146}, Color: p[0].Color, StrokeWidth: 4},
		{ID: 12, Kind: canvas.ToolCounter, Start: canvas.PointF{X: 476, Y: 84}, Color: p[4].Color, CounterNum: 1},
		{ID: 13, Kind: canvas.ToolCounter, Start: canvas.PointF{X: 666, Y: 84}, Color: p[1].Color, CounterNum: 2},
		{ID: 14, Kind: canvas.ToolHighlighter, Points: []canvas.PointF{{X: 480, Y: 215}, {X: 784, Y: 215}}, Color: p[2].Color, StrokeWidth: 4},
		{ID: 15, Kind: canvas.ToolText, Start: canvas.PointF{X: 488, Y: 256}, Color: p[0].Color, Text: "关键路径 · 14.2 ms", FontSize: 16, Filled: true},
		{ID: 16, Kind: canvas.ToolText, Start: canvas.PointF{X: 670, Y: 256}, Color: p[7].Color, Text: "Smooth Stroke", FontSize: 18, Filled: false},
		{ID: 17, Kind: canvas.ToolRect, Start: canvas.PointF{X: 480, Y: 312}, End: canvas.PointF{X: 642, Y: 374}, Color: p[3].Color, StrokeWidth: 3, Rounded: true, Filled: true},
		{ID: 18, Kind: canvas.ToolEllipse, Start: canvas.PointF{X: 668, Y: 312}, End: canvas.PointF{X: 824, Y: 374}, Color: p[6].Color, StrokeWidth: 3},
	}
	return canvas.RenderComposite(base, anns)
}

func savePreview(t *testing.T, dir, name string, img *image.RGBA) {
	t.Helper()
	if dir == "" || img == nil {
		return
	}
	_ = os.MkdirAll(dir, 0o755)
	b, err := canvas.EncodePNG(img)
	if err != nil {
		t.Fatalf("encode %s: %v", name, err)
	}
	if err := os.WriteFile(filepath.Join(dir, name), b, 0o644); err != nil {
		t.Fatalf("write %s: %v", name, err)
	}
}
