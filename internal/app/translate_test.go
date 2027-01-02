package app

import (
	"context"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"
	"weak"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"koma/internal/canvas"
	"koma/internal/glasswork"
	"koma/internal/ocr"
	"koma/internal/translate"
	"koma/internal/winapi"
)

func TestTranslateLensLayoutBoundsAndLargeWebpageAvoidance(t *testing.T) {
	cases := []struct {
		name           string
		sel            ui.Rect
		viewW, viewH   float32
		dragX, dragY   float32
		collapsed      bool
		expectInside   bool
		checkNoOverlap bool
	}{
		{"small_mid_exterior_right", ui.Rect{X: 100, Y: 90, W: 440, H: 300}, 1280, 760, 0, 0, false, false, true},
		{"small_center_straddling_midline", ui.Rect{X: 120, Y: 320, W: 520, H: 180}, 1920, 1080, 0, 0, false, false, true},
		{"small_upper_middle_1080p", ui.Rect{X: 200, Y: 180, W: 460, H: 160}, 1920, 1080, 0, 0, false, false, true},
		{"right_edge_flips_left", ui.Rect{X: 720, Y: 90, W: 520, H: 320}, 1280, 760, 0, 0, false, false, true},
		{"wide_short_strip", ui.Rect{X: 60, Y: 80, W: 1140, H: 150}, 1280, 760, 0, 0, false, false, true},
		{"large_webpage_85pct", ui.Rect{X: 40, Y: 36, W: 1200, H: 660}, 1280, 760, 0, 0, false, true, true},
		{"exact_fullscreen_1080p", ui.Rect{X: 0, Y: 0, W: 1920, H: 1080}, 1920, 1080, 0, 0, false, true, true},
		{"compact_860x520_fullscreen", ui.Rect{X: 0, Y: 0, W: 860, H: 520}, 860, 520, 0, 0, false, true, true},
		{"dragged_clamped_fullscreen", ui.Rect{X: 0, Y: 0, W: 1280, H: 760}, 1280, 760, -2000, -1000, false, true, false},
		{"collapsed_pill_fullscreen", ui.Rect{X: 0, Y: 0, W: 1280, H: 760}, 1280, 760, 0, 0, true, true, false},
	}

	for _, tc := range cases {
		barX, barY, subX, subY, _ := ComputeToolbarLayout(
			tc.sel.X, tc.sel.Y, tc.sel.X+tc.sel.W, tc.sel.Y+tc.sel.H,
			tc.viewW, tc.viewH, 540, 440, true,
		)
		avoid := []ui.Rect{
			{X: barX, Y: barY, W: 540, H: 44},
			{X: subX, Y: subY, W: 440, H: 40},
		}
		got, inside := ComputeTranslateLensLayout(tc.sel, tc.viewW, tc.viewH, avoid, tc.dragX, tc.dragY, tc.collapsed)
		if inside != tc.expectInside {
			t.Errorf("%s: dockedInside=%v, want %v (rect=%+v)", tc.name, inside, tc.expectInside, got)
		}
		if got.X < 15.5 || got.X+got.W > tc.viewW-15.5 {
			t.Errorf("%s: lens X=[%.1f, %.1f] outside viewport [16, %.1f]", tc.name, got.X, got.X+got.W, tc.viewW-16)
		}
		if got.Y < 15.5 || got.Y+got.H > tc.viewH-15.5 {
			t.Errorf("%s: lens Y=[%.1f, %.1f] outside viewport [16, %.1f]", tc.name, got.Y, got.Y+got.H, tc.viewH-16)
		}
		if !tc.collapsed && tc.viewH >= 760 && !strings.Contains(tc.name, "wide_short") && got.H < 320 {
			t.Errorf("%s: expected comfortable reading height >= 320 DIP on %.0fp viewport, got %.1f (rect=%+v)", tc.name, tc.viewH, got.H, got)
		}
		if tc.checkNoOverlap {
			for idx, a := range avoid {
				ox := got.X < a.X+a.W && got.X+got.W > a.X
				oy := got.Y < a.Y+a.H && got.Y+got.H > a.Y
				if ox && oy {
					t.Errorf("%s: lens %+v overlaps toolbar[%d] %+v", tc.name, got, idx, a)
				}
			}
		}
	}
}

func TestTranslateSettingsPersistenceEncryptsAPIKey(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "settings.json")
	secret := "sk-koma-secret-dpapi-test-42"

	a := New()
	a.SetSettingsPath(cfgPath)
	a.SetTranslateConfig(translate.Config{
		Provider:    translate.ProviderOpenAIResponses,
		BaseURL:     "https://api.openai.com/v1",
		Model:       "gpt-4o-mini",
		APIKey:      secret,
		TargetLang:  translate.LangJA,
		SmartFlip:   false,
		DisplayMode: translate.DisplayModeInPlace,
	})

	raw, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatalf("read settings.json: %v", err)
	}
	if strings.Contains(string(raw), secret) {
		t.Fatalf("settings.json persisted API key in plaintext!")
	}

	reloaded := New()
	reloaded.SetSettingsPath(cfgPath)
	if err := reloaded.LoadSettings(); err != nil {
		t.Fatalf("LoadSettings failed: %v", err)
	}
	got := reloaded.TranslateConfig()
	if got.APIKey != secret {
		t.Fatalf("reloaded APIKey = %q, want %q", got.APIKey, secret)
	}
	if got.Provider != translate.ProviderOpenAIResponses || got.TargetLang != translate.LangJA || got.SmartFlip || got.DisplayMode != translate.DisplayModeInPlace {
		t.Fatalf("reloaded translate config mismatch: %+v", got)
	}
}

func TestOverlayTranslateStreamingMicroIsolationAndCancelOnClose(t *testing.T) {
	a := New()
	a.SetOCRDataDir(t.TempDir())
	var copied string
	a.clipboardWriteHook = func(s string) { copied = s }

	a.translateBlocksHook = func(_ context.Context, _ translate.Config, sources []string, _ translate.TargetLang, onUpdate func(translate.StreamUpdate)) (translate.StreamUpdate, error) {
		out := make([]string, len(sources))
		for i := range sources {
			out[i] = "译文段落：" + sources[i]
		}
		upd := translate.StreamUpdate{Blocks: out, MatchedMarkers: true, Done: true}
		if onUpdate != nil {
			onUpdate(upd)
		}
		return upd, nil
	}
	a.translateTextHook = func(_ context.Context, _ translate.Config, text string, _ translate.TargetLang, onUpdate func(string)) (string, error) {
		res := "微译：" + text
		if onUpdate != nil {
			onUpdate(res)
		}
		return res, nil
	}

	img := GenerateSampleCanvas()
	ov := NewTestOverlayView(a, img, canvas.ToolSelect)
	tt := newFastUITester(ov.View, 1120, 680)
	ov.ApplyLiveOCRResultForTest(sampleDarkLiveOCRResult())
	tt.Frame()

	// 1. Live Text [原文] micro-selection translate inside floating quick pill
	ov.pane.liveOCR.SelectAll()
	tt.Frame()
	if err := tt.Click("翻译选中文字"); err != nil {
		t.Fatalf("expected 翻译选中文字 button in Live Text selection pill: %v", err)
	}
	// Drain micro-translation goroutine result across a couple of frames
	for range 12 {
		tt.Frame()
		if ov.pane.liveOCR.tx.MicroResult != "" {
			break
		}
		sleepMs(10)
	}
	if !strings.HasPrefix(ov.pane.liveOCR.tx.MicroResult, "微译：") {
		t.Fatalf("expected micro translation result, got %q (err=%q)", ov.pane.liveOCR.tx.MicroResult, ov.pane.liveOCR.tx.MicroErr)
	}

	// 2. Switch to [译文] Magnetic Liquid Glass Lens via sliding segment control
	if err := tt.Click("译文"); err != nil {
		t.Fatalf("click 译文 segment failed: %v", err)
	}
	for range 20 {
		tt.Frame()
		if ov.pane.liveOCR.tx.HasTranslatedText() {
			break
		}
		sleepMs(10)
	}
	if !ov.pane.liveOCR.tx.Active || !ov.pane.liveOCR.tx.HasTranslatedText() {
		t.Fatalf("expected active translation lens with translated text, active=%v err=%q", ov.pane.liveOCR.tx.Active, ov.pane.liveOCR.tx.ErrMsg)
	}

	// 3. Click isolation: clicking Lens padding must NOT leak to overlay surface or clear selection
	lr := ov.pane.liveOCR.tx.LastLensRect
	if lr.W < 200 || lr.H < 120 {
		t.Fatalf("expected non-empty LastLensRect, got %+v", lr)
	}
	tt.ClickAt(lr.X+4, lr.Y+4)
	if !ov.HasSelection() || !ov.pane.liveOCR.tx.Active {
		t.Fatalf("click on translation lens leaked through and dismissed selection/lens")
	}

	// 4. Copy full translation via Lens CTA closes overlay and populates clipboard
	if err := tt.Click("复制全部译文"); err != nil {
		t.Fatalf("click 复制全部译文 failed: %v", err)
	}
	if !strings.Contains(copied, "译文段落：") {
		t.Fatalf("expected translated copy in clipboard, got %q", copied)
	}
	if !ov.Closed() {
		t.Fatalf("expected overlay to close cleanly after 复制全部译文")
	}

	// 5. Closing an overlay mid-stream cancels the in-flight HTTP context immediately
	var canceled atomic.Bool
	blockCh := make(chan struct{})
	a2 := New()
	a2.translateBlocksHook = func(ctx context.Context, _ translate.Config, _ []string, _ translate.TargetLang, _ func(translate.StreamUpdate)) (translate.StreamUpdate, error) {
		close(blockCh)
		<-ctx.Done()
		canceled.Store(true)
		return translate.StreamUpdate{}, ctx.Err()
	}
	ov2 := NewTestOverlayView(a2, img, canvas.ToolSelect)
	tt2 := newFastUITester(ov2.View, 1120, 680)
	ov2.ApplyLiveOCRResultForTest(sampleDarkLiveOCRResult())
	tt2.Frame()
	ov2.pane.enterLiveTranslate(1120, 680, false)
	<-blockCh
	ov2.pane.session.closeAll()
	for range 20 {
		if canceled.Load() {
			break
		}
		sleepMs(10)
	}
	if !canceled.Load() {
		t.Fatalf("expected closing overlay to cancel in-flight translation context")
	}
}

func TestOverlayTranslateUnconfiguredShowsInlineSetupCard(t *testing.T) {
	a := New()
	a.SetOCRDataDir(t.TempDir())
	// Explicitly pick a remote OpenAI-compatible provider with an empty key so the inline setup card triggers
	// (default provider is zero-config free Microsoft Translate).
	a.SetTranslateConfig(translate.Config{
		Provider: translate.ProviderOpenAIChat,
		BaseURL:  "https://api.openai.com/v1",
		Model:    "gpt-4o-mini",
		APIKey:   "",
	})
	img := GenerateSampleCanvas()
	ov := NewTestOverlayView(a, img, canvas.ToolSelect)
	tt := newFastUITester(ov.View, 1120, 680)
	ov.ApplyLiveOCRResultForTest(sampleDarkLiveOCRResult())
	tt.Frame()

	ov.pane.enterLiveTranslate(1120, 680, false)
	tt.Frame()
	if !ov.pane.liveOCR.tx.NotConfigured {
		t.Fatalf("expected NotConfigured=true when API key is blank for remote OpenAI provider")
	}
	if !tt.HasText("当前翻译服务尚未配置") || !tt.HasText("使用微软翻译") || !tt.HasText("前往设置") {
		t.Fatalf("expected inline setup card in unconfigured lens, got texts: %q", tt.Texts())
	}
}

func TestOverlayTranslateInPlaceCoverModeToggleAndClickCopy(t *testing.T) {
	a := New()
	a.SetOCRDataDir(t.TempDir())
	var copied string
	a.clipboardWriteHook = func(s string) { copied = s }
	var calls atomic.Int32
	doneCh := make(chan struct{})
	a.translateBlocksHook = func(_ context.Context, _ translate.Config, sources []string, _ translate.TargetLang, onUpdate func(translate.StreamUpdate)) (translate.StreamUpdate, error) {
		calls.Add(1)
		out := make([]string, len(sources))
		for i, src := range sources {
			out[i] = "原位译文：" + src
		}
		upd := translate.StreamUpdate{Blocks: out, MatchedMarkers: true, Done: true}
		if onUpdate != nil {
			onUpdate(upd)
		}
		close(doneCh)
		return upd, nil
	}

	img := GenerateSampleCanvas()
	ov := NewTestOverlayView(a, img, canvas.ToolSelect)
	tt := newFastUITester(ov.View, 860, 520)
	ov.ApplyLiveOCRResultForTest(sampleDarkLiveOCRResult())
	ov.pane.enterLiveTranslate(860, 520, false)
	<-doneCh
	tt.Frame()

	// Default is Lens mode
	if ov.pane.liveOCR.tx.InPlace || !ov.pane.liveOCR.tx.ShowsFloatingLens() {
		t.Fatalf("expected default Lens mode before switching")
	}

	// Switch to WeChat-style InPlace mode via sub-bar pill (0ms, no re-request!)
	if err := tt.Click("覆盖"); err != nil {
		t.Fatalf("click 覆盖 mode pill failed: %v", err)
	}
	if !ov.pane.liveOCR.tx.InPlace || ov.pane.liveOCR.tx.ShowsFloatingLens() {
		t.Fatalf("expected InPlace=true and floating Lens hidden after clicking 覆盖")
	}
	if calls.Load() != 1 {
		t.Fatalf("switching display mode must reuse translation without re-requesting, got %d calls", calls.Load())
	}
	if a.TranslateConfig().DisplayMode != translate.DisplayModeInPlace {
		t.Fatalf("expected DisplayModeInPlace persisted on App, got %q", a.TranslateConfig().DisplayMode)
	}
	if len(ov.pane.liveOCR.tx.InPlaceStyles) != len(ov.pane.liveOCR.tx.Blocks) {
		t.Fatalf("expected InPlaceStyles sampled for every block")
	}
	if !ov.pane.liveOCR.tx.InPlaceStyles[0].IsDarkBg {
		t.Fatalf("expected dark background sampled from dark sample dashboard, got %+v", ov.pane.liveOCR.tx.InPlaceStyles[0])
	}

	// Clicking directly on a translated block in InPlace mode copies that single block cleanly
	b0 := ov.pane.liveOCR.tx.Blocks[0].Rect
	tt.ClickAt(float32(b0.Min.X+b0.Dx()/2), float32(b0.Min.Y+b0.Dy()/2))
	if !strings.HasPrefix(copied, "原位译文：") {
		t.Fatalf("expected clicking in-place block to copy its translation, got %q", copied)
	}
	if ov.Closed() {
		t.Fatalf("clicking a single in-place block should keep overlay open")
	}

	// Switch back to Lens mode cleanly
	if err := tt.Click("浮窗"); err != nil {
		t.Fatalf("click 浮窗 mode pill failed: %v", err)
	}
	if ov.pane.liveOCR.tx.InPlace || !ov.pane.liveOCR.tx.ShowsFloatingLens() {
		t.Fatalf("expected Lens mode restored after clicking 浮窗")
	}
}

func TestBakeInPlaceTranslationsAndColumnSmoothing(t *testing.T) {
	// 1. Verify same-column unimodal font-size smoothing pulls a jittery outlier row
	// (e.g. GitHub "3周前" with a taller DBNet box) back in line with its column peers.
	blocks := make([]ocr.TextBlock, 6)
	translated := make([]string, 6)
	styles := make([]inPlacePatchStyle, 6)
	for i := range 6 {
		h := 15
		if i == 2 {
			h = 22 // DBNet vertical jitter outlier on one row
		}
		blocks[i] = ocr.TextBlock{
			ID:          i + 1,
			Text:        fmt.Sprintf("%d days ago", i+1),
			Rect:        image.Rect(680, 100+i*36, 750, 100+i*36+h),
			SegRects:    []image.Rectangle{image.Rect(680, 100+i*36, 750, 100+i*36+h)},
			MedianLineH: h,
		}
		translated[i] = fmt.Sprintf("%d天前", i+1)
		styles[i] = inPlacePatchStyle{
			Bg:      ui.RGB(13, 17, 23),
			Fg:      ui.Hex("#F5F5F7"),
			LineHPx: float32(h),
		}
	}
	tsSmooth := &translateState{
		Active:         true,
		InPlace:        true,
		Blocks:         blocks,
		InPlaceStyles:  styles,
		Translated:     translated,
		MatchedMarkers: true,
	}
	layouts := computeInPlaceLayouts(tsSmooth, true, ui.Rect{W: 900, H: 400}, 0, 0, 1, 1, func(maxW float32, text string, size float32, weight int) (float32, float32) {
		return ui.ShapeText(text, ui.Font{Size: size, Weight: weight}, maxW).Size()
	})
	if len(layouts) != 6 {
		t.Fatalf("expected 6 layouts, got %d", len(layouts))
	}
	peerSz := layouts[0].span.Size
	outlierSz := layouts[2].span.Size
	if outlierSz > peerSz*1.15 {
		t.Fatalf("expected column smoothing to pull outlier font size near peer %.2f, got %.2f", peerSz, outlierSz)
	}

	// 1b. Verify EN -> ZH optical sizing compensates for Latin TightenRectToInk height
	// and DirectWrite CJK line-box leading:
	// - 32px English H1 above multiple 15px body paragraphs keeps bold >=24px size (not flattened by smoother)
	// - 16px English body (15px ink height) renders >=13.5px Chinese
	// - Short DBNet-bloated sidebar labels ("Large", "Filter") clamp to realistic size instead of blowing up to 24px bold!
	tsCJK := &translateState{
		Active:  true,
		InPlace: true,
		Blocks: []ocr.TextBlock{
			{
				ID: 1, Text: "Using the Fetch API",
				Rect: image.Rect(100, 40, 420, 68), SegRects: []image.Rectangle{image.Rect(100, 40, 420, 68)},
				MedianLineH: 28,
			},
			{
				ID: 2, Text: "The Fetch API provides a JavaScript interface for making HTTP requests.",
				Rect: image.Rect(100, 96, 620, 111), SegRects: []image.Rectangle{image.Rect(100, 96, 620, 111)},
				MedianLineH: 15,
			},
			{
				ID: 3, Text: "Fetch is the modern replacement for XMLHttpRequest across browsers.",
				Rect: image.Rect(100, 136, 620, 151), SegRects: []image.Rectangle{image.Rect(100, 136, 620, 151)},
				MedianLineH: 15,
			},
			{
				ID: 4, Text: "You can pass a Request object or URL string to configure the call.",
				Rect: image.Rect(100, 176, 620, 191), SegRects: []image.Rectangle{image.Rect(100, 176, 620, 191)},
				MedianLineH: 15,
			},
			{
				ID: 5, Text: "Filter",
				Rect: image.Rect(16, 40, 74, 77), SegRects: []image.Rectangle{image.Rect(16, 40, 74, 77)},
				MedianLineH: 37,
			},
		},
		InPlaceStyles: []inPlacePatchStyle{
			{Bg: ui.RGB(24, 24, 27), Fg: ui.Hex("#F5F5F7"), LineHPx: 28},
			{Bg: ui.RGB(24, 24, 27), Fg: ui.Hex("#F5F5F7"), LineHPx: 15},
			{Bg: ui.RGB(24, 24, 27), Fg: ui.Hex("#F5F5F7"), LineHPx: 15},
			{Bg: ui.RGB(24, 24, 27), Fg: ui.Hex("#F5F5F7"), LineHPx: 15},
			sampleOneInPlaceBlockStyle(nil, image.Point{}, ocr.TextBlock{
				Text: "Filter", Rect: image.Rect(16, 40, 74, 77),
				SegRects: []image.Rectangle{image.Rect(16, 40, 74, 77)}, MedianLineH: 37,
			}, true),
		},
		Translated: []string{
			"使用 Fetch API",
			"Fetch API 提供了一个 JavaScript 接口，用于发起 HTTP 请求。",
			"Fetch 是跨浏览器替代 XMLHttpRequest 的现代方案。",
			"您可以传入 Request 对象或 URL 字符串来配置请求。",
			"筛选",
		},
		MatchedMarkers: true,
	}
	cjkLayouts := computeInPlaceLayouts(tsCJK, true, ui.Rect{W: 900, H: 300}, 0, 0, 1, 1, func(maxW float32, text string, size float32, weight int) (float32, float32) {
		return ui.ShapeText(text, ui.Font{Size: size, Weight: weight}, maxW).Size()
	})
	if len(cjkLayouts) != 5 {
		t.Fatalf("expected 5 CJK layouts, got %d", len(cjkLayouts))
	}
	if cjkLayouts[0].span.Size < 24.0 || cjkLayouts[0].span.Weight < 600 {
		t.Fatalf("expected 32px English H1 above body peers -> >=24px bold Chinese, got size=%.1f weight=%d", cjkLayouts[0].span.Size, cjkLayouts[0].span.Weight)
	}
	if cjkLayouts[1].span.Size < 13.5 {
		t.Fatalf("expected 16px English body (15px ink height) -> >=13.5px Chinese, got size=%.1f", cjkLayouts[1].span.Size)
	}
	if cjkLayouts[4].span.Size > 19.0 || cjkLayouts[4].span.Weight >= 600 {
		t.Fatalf("expected DBNet-bloated short label 'Filter' (58x37) clamped below 19px normal weight, got size=%.1f weight=%d", cjkLayouts[4].span.Size, cjkLayouts[4].span.Weight)
	}

	// 2. Verify Overlay renderFinalSelection and Studio ExportComposite bake in-place
	// translations ONLY when InPlace && HasTranslatedText() && !Peeking.
	a := New()
	a.SetOCRDataDir(t.TempDir())
	doneCh := make(chan struct{})
	a.translateBlocksHook = func(_ context.Context, _ translate.Config, sources []string, _ translate.TargetLang, onUpdate func(translate.StreamUpdate)) (translate.StreamUpdate, error) {
		out := make([]string, len(sources))
		for i := range sources {
			out[i] = "硬件加速渲染管线"
		}
		upd := translate.StreamUpdate{Blocks: out, MatchedMarkers: true, Done: true}
		if onUpdate != nil {
			onUpdate(upd)
		}
		close(doneCh)
		return upd, nil
	}

	img := GenerateSampleCanvas()
	ov := NewTestOverlayView(a, img, canvas.ToolSelect)
	ov.pane.annotations = nil
	ov.pane.selX0, ov.pane.selY0, ov.pane.selX1, ov.pane.selY1 = 0, 0, 860, 520
	ov.pane.lastViewW, ov.pane.lastViewH = 860, 520
	ov.ApplyLiveOCRResultForTest(sampleDarkLiveOCRResult())
	ov.pane.enterLiveTranslate(860, 520, false)
	<-doneCh
	ov.pane.liveOCR.tx.Drain()

	diffPixelsInRect := func(aImg, bImg *image.RGBA, rc image.Rectangle) int {
		rc = rc.Intersect(aImg.Bounds()).Intersect(bImg.Bounds())
		changed := 0
		for y := rc.Min.Y; y < rc.Max.Y; y++ {
			for x := rc.Min.X; x < rc.Max.X; x++ {
				oa := (y-aImg.Bounds().Min.Y)*aImg.Stride + (x-aImg.Bounds().Min.X)*4
				ob := (y-bImg.Bounds().Min.Y)*bImg.Stride + (x-bImg.Bounds().Min.X)*4
				if aImg.Pix[oa] != bImg.Pix[ob] || aImg.Pix[oa+1] != bImg.Pix[ob+1] || aImg.Pix[oa+2] != bImg.Pix[ob+2] {
					changed++
				}
			}
		}
		return changed
	}

	blkRect := ov.pane.liveOCR.tx.Blocks[0].Rect
	untouchedRect := image.Rect(4, 4, 24, 24)

	// Lens mode: export must stay unbaked.
	ov.pane.liveOCR.tx.InPlace = false
	lensExport := ov.pane.renderFinalSelection(860, 520)
	if d := diffPixelsInRect(img, lensExport, blkRect); d != 0 {
		t.Fatalf("Lens mode export unexpectedly modified %d pixels inside block rect", d)
	}

	// InPlace mode: export MUST bake patch + text inside blkRect while keeping outside untouched.
	ov.pane.liveOCR.tx.InPlace = true
	bakedExport := ov.pane.renderFinalSelection(860, 520)
	if d := diffPixelsInRect(img, bakedExport, blkRect); d < 40 {
		t.Fatalf("InPlace export did not bake cover+text inside block rect %v (changed=%d)", blkRect, d)
	}
	if d := diffPixelsInRect(img, bakedExport, untouchedRect); d != 0 {
		t.Fatalf("InPlace export modified %d pixels outside translated blocks", d)
	}

	// Peeking (holding Space): export must stay unbaked.
	ov.pane.liveOCR.tx.Peeking = true
	peekExport := ov.pane.renderFinalSelection(860, 520)
	if d := diffPixelsInRect(img, peekExport, blkRect); d != 0 {
		t.Fatalf("Peeking export unexpectedly modified %d pixels", d)
	}
	ov.pane.liveOCR.tx.Peeking = false

	// Unbaked flag (used for Bilingual Text Card Space-flip preview): must stay unbaked.
	rawForPin := ov.pane.renderFinalSelectionFull(860, 520, true, false)
	if d := diffPixelsInRect(img, rawForPin, blkRect); d != 0 {
		t.Fatalf("renderFinalSelectionFull(..., allowInPlaceBake=false) modified %d pixels", d)
	}

	// Studio ExportComposite: must also bake when InPlace is active.
	ed := NewEditorState(a)
	ed.loadOwnedImage(img, nil, "test")
	ed.liveOCR.Active = true
	ed.liveOCR.DarkBg = true
	ed.liveOCR.tx.Active = true
	ed.liveOCR.tx.InPlace = true
	ed.liveOCR.tx.Blocks = ov.pane.liveOCR.tx.Blocks
	ed.liveOCR.tx.InPlaceStyles = ov.pane.liveOCR.tx.InPlaceStyles
	ed.liveOCR.tx.Translated = ov.pane.liveOCR.tx.Translated
	ed.liveOCR.tx.MatchedMarkers = ov.pane.liveOCR.tx.MatchedMarkers
	studioBaked := ed.ExportComposite()
	if d := diffPixelsInRect(img, studioBaked, blkRect); d < 40 {
		t.Fatalf("Studio ExportComposite did not bake in-place translation (changed=%d)", d)
	}
	studioRaw := ed.exportCompositeOpts(false)
	if d := diffPixelsInRect(img, studioRaw, blkRect); d != 0 {
		t.Fatalf("Studio exportCompositeOpts(false) unexpectedly modified %d pixels", d)
	}
}

func TestTranslatePinViewToggleAndGCReclaim(t *testing.T) {
	a := New()
	a.skipPinNativeWindowForTest = true
	var copied string
	a.clipboardWriteHook = func(s string) { copied = s }

	srcImg := GenerateSampleCanvas()
	pw := a.OpenTranslatePin(srcImg, nil, "硬件加速与渲染管线\n\n在复杂桌面背景上自动保障对比度。", "Hardware Acceleration\nAdaptive Optical Contrast", "自动 → 简中", 1.0)
	if pw == nil {
		t.Fatalf("expected non-nil translate PinWindow")
	}
	tt := newFastUITester(pw.view, 400, 300)
	if !tt.HasText("原图") || !tt.HasText("对照") {
		t.Fatalf("expected 原图 and 对照 pills on translate PinWindow, got %q", tt.Texts())
	}

	// Space toggles to original image preview and lazily decodes GPU bitmap
	tt.Key(0, ui.KeySpace)
	if !pw.txShowImage || pw.bmp == nil {
		t.Fatalf("expected Space to toggle original image preview on translate pin: showImg=%v bmp=%v", pw.txShowImage, pw.bmp != nil)
	}
	bmpWeak := weak.Make(pw.bmp)

	// Toggle back & copy via primaryMod+C
	tt.Key(0, ui.KeySpace)
	tt.Key(primaryMod, ui.KeyC)
	if !strings.Contains(copied, "硬件加速与渲染管线") {
		t.Fatalf("expected Ctrl+C on translate pin to copy translated text, got %q", copied)
	}

	// Releasing resources drops pngBytes, bmp, and strings cleanly for GC
	pw.releaseResources()
	if pw.bmp != nil || pw.pngBytes != nil || pw.txTranslated != "" {
		t.Fatalf("expected releaseResources to clear translate pin buffers")
	}
	runtime.GC()
	runtime.GC()
	if bmpWeak.Value() != nil {
		t.Fatalf("expected translate pin bitmap to be garbage collected after releaseResources")
	}
	runtime.KeepAlive(pw)
}

func TestOpenTranslatePinFromImageEndToEndAndShortcuts(t *testing.T) {
	a := New()
	a.SetOCRDataDir(t.TempDir())
	a.SetOCREngine(ocr.EngineSystem)
	a.skipPinNativeWindowForTest = true

	var copied string
	a.clipboardWriteHook = func(s string) { copied = s }
	a.translateBlocksHook = func(_ context.Context, _ translate.Config, sources []string, _ translate.TargetLang, onUpdate func(translate.StreamUpdate)) (translate.StreamUpdate, error) {
		out := make([]string, len(sources))
		for i := range sources {
			out[i] = fmt.Sprintf("贴图译文块%d", i+1)
		}
		upd := translate.StreamUpdate{Blocks: out, MatchedMarkers: true, Done: true}
		if onUpdate != nil {
			onUpdate(upd)
		}
		return upd, nil
	}

	pw := a.OpenTranslatePinFromImage(GenerateSampleCanvas(), nil, mygo.Rectangle{X: 100, Y: 100, Width: 320, Height: 240}, 1.0)
	if pw == nil {
		t.Fatalf("expected non-nil translate PinWindow from image")
	}
	tt := newFastUITester(pw.view, 380, 300)
	// Wait for async OCR -> streaming translation to settle via drainTranslatePinStream().
	deadline := time.Now().Add(8 * time.Second)
	for time.Now().Before(deadline) {
		tt.Frame()
		if !pw.txStreaming && pw.effectiveTranslateText() != "" {
			break
		}
		sleepMs(20)
	}
	if pw.txStreaming {
		t.Fatalf("OpenTranslatePinFromImage stuck streaming (ocrErr=%q txErr=%q pendingAfterOCR=%v)", pw.liveOCR.ErrMsg, pw.liveOCR.tx.ErrMsg, pw.liveOCR.tx.PendingAfterOCR)
	}
	if !strings.Contains(pw.effectiveTranslateText(), "贴图译文块1") {
		t.Fatalf("expected translated text from image pin OCR, got %q", pw.effectiveTranslateText())
	}

	// Ctrl+C must copy translated copy (NOT raw OCR source!), H must collapse (not blocked
	// by liveOCR branch), and Esc must NOT be swallowed by exitLiveOCR even if liveOCR.Active is true.
	pw.liveOCR.Active = true
	tt.Key(primaryMod, ui.KeyC)
	if !strings.Contains(copied, "贴图译文块1") {
		t.Fatalf("Ctrl+C on image-derived translate pin copied %q, want translated text", copied)
	}
	tt.Key(0, ui.KeyH)
	if !pw.collapsed {
		t.Fatalf("expected H shortcut to collapse image-derived translate pin")
	}
	tt.Key(0, ui.KeyEscape)
	if !pw.liveOCR.Active {
		t.Fatalf("Esc on translate pin was hijacked by exitLiveOCR instead of closing the pin")
	}
	pw.releaseResources()
}

func diffPixelsInRectHelper(aImg, bImg *image.RGBA, rc image.Rectangle) int {
	rc = rc.Intersect(aImg.Bounds()).Intersect(bImg.Bounds())
	changed := 0
	for y := rc.Min.Y; y < rc.Max.Y; y++ {
		for x := rc.Min.X; x < rc.Max.X; x++ {
			oa := (y-aImg.Bounds().Min.Y)*aImg.Stride + (x-aImg.Bounds().Min.X)*4
			ob := (y-bImg.Bounds().Min.Y)*bImg.Stride + (x-bImg.Bounds().Min.X)*4
			if aImg.Pix[oa] != bImg.Pix[ob] || aImg.Pix[oa+1] != bImg.Pix[ob+1] || aImg.Pix[oa+2] != bImg.Pix[ob+2] {
				changed++
			}
		}
	}
	return changed
}

func TestBakeInPlaceXMLControlCharsFallbackLensEmptyCacheAndStudioEscPriority(t *testing.T) {
	// 1. XML 1.0 illegal control characters (\x00, \x0b, \x1f) and &/<> must never break SVG baking.
	base := GenerateSampleCanvas()
	rc := image.Rect(40, 40, 260, 74)
	tsBake := &translateState{
		Active:         true,
		InPlace:        true,
		MatchedMarkers: true,
		Blocks:         []ocr.TextBlock{{ID: 1, Text: "Hardware Acceleration", Rect: rc, SegRects: []image.Rectangle{rc}, MedianLineH: 18}},
		InPlaceStyles:  []inPlacePatchStyle{{Bg: ui.RGB(20, 24, 32), Fg: ui.Hex("#FFFFFF"), LineHPx: 18, IsDarkBg: true}},
		Translated:     []string{"硬件\x00加速 & <测试>\x0b管线\x1f"},
	}
	baked := BakeInPlaceTranslations(base, image.Point{}, 1.0, tsBake, true)
	if d := diffPixelsInRectHelper(base, baked, rc); d < 40 {
		t.Fatalf("expected BakeInPlaceTranslations to sanitize XML control chars and still bake pixels, changed=%d", d)
	}

	// 2. When !MatchedMarkers in InPlace mode, fall back cleanly to Floating Lens and skip baking.
	liveUnmatched := &liveTextState{
		Active: true,
		tx: translateState{
			Active:         true,
			InPlace:        true,
			MatchedMarkers: false,
			Blocks:         tsBake.Blocks,
			RawFallback:    "整段未带标记的译文内容",
		},
	}
	if !liveUnmatched.tx.ShowsFloatingLens() {
		t.Fatalf("expected ShowsFloatingLens()=true fallback when !MatchedMarkers in InPlace mode")
	}
	if shouldBakeInPlaceTranslations(liveUnmatched) {
		t.Fatalf("expected unmatched fallback translation NOT to bake into InPlace export")
	}

	// 3. Empty HTTP 200 translation must surface an error and never poison cache.
	a := New()
	a.SetOCRDataDir(t.TempDir())
	var calls atomic.Int32
	a.translateBlocksHook = func(_ context.Context, _ translate.Config, sources []string, _ translate.TargetLang, _ func(translate.StreamUpdate)) (translate.StreamUpdate, error) {
		n := calls.Add(1)
		if n == 1 {
			return translate.StreamUpdate{Blocks: make([]string, len(sources)), MatchedMarkers: true, Done: true}, nil
		}
		out := make([]string, len(sources))
		for i := range sources {
			out[i] = "第二次成功译文"
		}
		return translate.StreamUpdate{Blocks: out, MatchedMarkers: true, Done: true}, nil
	}
	tsEmpty := &translateState{}
	lines := buildLiveTextLines(sampleDarkLiveOCRResult().Words, image.Point{}, base)
	tsEmpty.StartBlocks(a, lines, "Hardware Acceleration", base.Bounds(), base, image.Point{}, true, false, nil)
	for range 30 {
		tsEmpty.Drain()
		if !tsEmpty.Loading && !tsEmpty.Streaming {
			break
		}
		sleepMs(10)
	}
	if tsEmpty.ErrMsg == "" {
		t.Fatalf("expected empty translation response to surface ErrMsg")
	}
	// Retry without force: empty result must NOT have been cached!
	tsEmpty.StartBlocks(a, lines, "Hardware Acceleration", base.Bounds(), base, image.Point{}, true, false, nil)
	for range 30 {
		tsEmpty.Drain()
		if !tsEmpty.Loading && !tsEmpty.Streaming {
			break
		}
		sleepMs(10)
	}
	if calls.Load() != 2 || !strings.Contains(tsEmpty.FullTranslatedText(), "第二次成功译文") {
		t.Fatalf("empty result poisoned cache! calls=%d text=%q err=%q", calls.Load(), tsEmpty.FullTranslatedText(), tsEmpty.ErrMsg)
	}

	// 4. Studio Escape closes open Settings sheet BEFORE closing underlying Live Text / Translate.
	ed := NewEditorState(a)
	ed.loadOwnedImage(base, nil, "esc-priority")
	ed.liveOCR.Active = true
	ed.liveOCR.tx.Active = true
	ed.OpenSettingsTab(settingsTabTranslate)
	ttEd := newFastUITester(ed.View, 1120, 720)
	ttEd.Key(0, ui.KeyEscape)
	if ed.settingsOpen {
		t.Fatalf("expected first Esc in Studio to close Settings sheet")
	}
	if !ed.liveOCR.Active || !ed.liveOCR.tx.Active {
		t.Fatalf("first Esc closed underlying Translate Lens instead of Settings sheet")
	}
}

func TestTranslateSettingsTabRendersCleanly(t *testing.T) {
	a := New()
	ed := NewEditorState(a)
	ed.OpenSettingsTab(settingsTabTranslate)
	tt := newFastUITester(ed.View, 1180, 760)
	if !tt.HasText("微软翻译") || !tt.HasText("就绪") || !tt.HasText("中英智能翻转") || !tt.HasText("测试连接") {
		t.Fatalf("expected free Microsoft Translate default settings controls, got %q", tt.Texts())
	}

	// Switching between built-in free providers and OpenAI providers must reset BaseURL/Model cleanly.
	swGoogle := a.SetTranslateProvider(translate.ProviderGoogleFree)
	if swGoogle.Provider != translate.ProviderGoogleFree || swGoogle.BaseURL != "https://translate.googleapis.com" || swGoogle.Model != "" {
		t.Fatalf("switching Microsoft -> Google should reset endpoint to Google default, got %+v", swGoogle)
	}
	swMS := a.SetTranslateProvider(translate.ProviderMicrosoftFree)
	if swMS.Provider != translate.ProviderMicrosoftFree || swMS.BaseURL != "https://edge.microsoft.com" || swMS.Model != "" {
		t.Fatalf("switching Google -> Microsoft should reset endpoint to Microsoft default, got %+v", swMS)
	}
	swOpenAI := a.SetTranslateProvider(translate.ProviderOpenAIChat)
	if swOpenAI.Provider != translate.ProviderOpenAIChat || swOpenAI.BaseURL != "https://api.openai.com/v1" || swOpenAI.Model != "gpt-4o-mini" {
		t.Fatalf("switching Microsoft -> OpenAI Chat should reset endpoint to OpenAI default, got %+v", swOpenAI)
	}

	// Verify switching between OpenAI Chat Completions and OpenAI Responses preserves
	// custom local BaseURL/Model and recognizes local loopback as configured without key.
	a.SetTranslateConfig(translate.Config{
		Provider: translate.ProviderOpenAIChat,
		BaseURL:  "http://127.0.0.1:3425/v1",
		Model:    "auto/hy4.1-flash",
		APIKey:   "",
	})
	sw := a.SetTranslateProvider(translate.ProviderOpenAIResponses)
	if sw.Provider != translate.ProviderOpenAIResponses || sw.BaseURL != "http://127.0.0.1:3425/v1" || sw.Model != "auto/hy4.1-flash" {
		t.Fatalf("switching Chat <-> Responses should preserve custom endpoint/model, got %+v", sw)
	}
	if !sw.IsLocal() || !sw.IsConfigured() {
		t.Fatalf("expected local loopback Responses endpoint to be IsLocal && IsConfigured without key: %+v", sw)
	}
	ed.OpenSettingsTab(settingsTabTranslate)
	tt2 := newFastUITester(ed.View, 1180, 760)
	if !tt2.HasText("OpenAI 兼容 · Responses") || !tt2.HasText("模型名称") || !tt2.HasText("已配置") {
		t.Fatalf("expected local OpenAI Responses settings controls, got %q", tt2.Texts())
	}
	if tt2.HasText("隐私与入口") || tt2.HasText("数据边界") {
		t.Fatalf("expected explanatory privacy/manual section omitted from settings, got %q", tt2.Texts())
	}
}

func TestTranslateProviderSwitchPreservesSavedConfigsAcrossRestarts(t *testing.T) {
	settingsPath := filepath.Join(t.TempDir(), "settings.json")
	a := New()
	a.SetSettingsPath(settingsPath)

	// 1. User configures custom OpenAI Chat endpoint, model, and secret API key.
	a.SetTranslateConfig(translate.Config{
		Provider: translate.ProviderOpenAIChat,
		BaseURL:  "https://dashscope.aliyuncs.com/compatible-mode/v1",
		Model:    "qwen-mt-flash",
		APIKey:   "sk-dashscope-secret-99",
	})

	// 2. Switching to Google Translate resets the active config to Google defaults
	//    without erasing OpenAI Chat's saved profile.
	swGoogle := a.SetTranslateProvider(translate.ProviderGoogleFree)
	if swGoogle.Provider != translate.ProviderGoogleFree || swGoogle.BaseURL != "https://translate.googleapis.com" || swGoogle.Model != "" || swGoogle.APIKey != "" {
		t.Fatalf("expected clean Google defaults while active, got %+v", swGoogle)
	}

	// 3. Customizing Google Translate's mirror URL and switching to Microsoft Translate
	//    must preserve both OpenAI Chat and Google mirror settings.
	a.SetTranslateConfig(translate.Config{
		Provider: translate.ProviderGoogleFree,
		BaseURL:  "https://google-mirror.example.com",
	})
	swMS := a.SetTranslateProvider(translate.ProviderMicrosoftFree)
	if swMS.Provider != translate.ProviderMicrosoftFree || swMS.BaseURL != "https://edge.microsoft.com" {
		t.Fatalf("expected clean Microsoft defaults, got %+v", swMS)
	}

	// 4. Verify secrets are never persisted in plaintext on disk.
	rawBytes, err := os.ReadFile(settingsPath)
	if err != nil {
		t.Fatalf("read persisted settings.json: %v", err)
	}
	if strings.Contains(string(rawBytes), "sk-dashscope-secret-99") {
		t.Fatalf("expected saved provider API key to be encrypted in settings.json")
	}

	// 5. Simulate full application restart by loading settings.json into a fresh App.
	restarted := New()
	restarted.SetSettingsPath(settingsPath)
	if err := restarted.LoadSettings(); err != nil {
		t.Fatalf("LoadSettings failed: %v", err)
	}
	if cur := restarted.TranslateConfig(); cur.Provider != translate.ProviderMicrosoftFree {
		t.Fatalf("expected active provider after restart to remain Microsoft, got %+v", cur)
	}

	// 6. Switching back to OpenAI Chat & Google Translate restores their custom settings!
	restoredChat := restarted.SetTranslateProvider(translate.ProviderOpenAIChat)
	if restoredChat.BaseURL != "https://dashscope.aliyuncs.com/compatible-mode/v1" ||
		restoredChat.Model != "qwen-mt-flash" ||
		restoredChat.APIKey != "sk-dashscope-secret-99" {
		t.Fatalf("expected OpenAI Chat config to survive Google/Microsoft switches + restart, got %+v", restoredChat)
	}
	restoredGoogle := restarted.SetTranslateProvider(translate.ProviderGoogleFree)
	if restoredGoogle.BaseURL != "https://google-mirror.example.com" {
		t.Fatalf("expected Google mirror URL to survive switches + restart, got %+v", restoredGoogle)
	}

	// 7. Independent Chat vs Responses profiles stay isolated once separately configured.
	restarted.SetTranslateProvider(translate.ProviderOpenAIChat)
	firstResp := restarted.SetTranslateProvider(translate.ProviderOpenAIResponses)
	if firstResp.BaseURL != "https://dashscope.aliyuncs.com/compatible-mode/v1" || firstResp.Model != "qwen-mt-flash" || firstResp.APIKey != "sk-dashscope-secret-99" {
		t.Fatalf("first-time Chat -> Responses toggle should seed from active Chat profile, got %+v", firstResp)
	}
	restarted.SetTranslateConfig(translate.Config{
		Provider: translate.ProviderOpenAIResponses,
		BaseURL:  "https://api.openai.com/v1",
		Model:    "gpt-5-mini",
		APIKey:   "sk-openai-responses-77",
	})
	restarted.SetTranslateProvider(translate.ProviderGoogleFree)
	if chatAgain := restarted.SetTranslateProvider(translate.ProviderOpenAIChat); chatAgain.Model != "qwen-mt-flash" || chatAgain.APIKey != "sk-dashscope-secret-99" {
		t.Fatalf("expected OpenAI Chat profile to stay independent from Responses, got %+v", chatAgain)
	}
	if respAgain := restarted.SetTranslateProvider(translate.ProviderOpenAIResponses); respAgain.Model != "gpt-5-mini" || respAgain.APIKey != "sk-openai-responses-77" {
		t.Fatalf("expected OpenAI Responses profile to survive round-trip, got %+v", respAgain)
	}

	// 8. Deliberately clearing a provider back to defaults must not resurrect its old secret.
	restarted.SetTranslateConfig(translate.Config{
		Provider: translate.ProviderOpenAIChat,
	})
	restarted.SetTranslateProvider(translate.ProviderGoogleFree)
	if clearedChat := restarted.SetTranslateProvider(translate.ProviderOpenAIChat); clearedChat.APIKey != "" || clearedChat.BaseURL != "https://api.openai.com/v1" || clearedChat.Model != "gpt-4o-mini" {
		t.Fatalf("expected cleared OpenAI Chat profile to stay reset, got %+v", clearedChat)
	}

	// 9. Settings UI renders cleanly across repeated provider switches as fields hide/reappear.
	ed := NewEditorState(restarted)
	ed.OpenSettingsTab(settingsTabTranslate)
	tt := newFastUITester(ed.View, 1180, 760)
	restarted.SetTranslateProvider(translate.ProviderOpenAIResponses)
	ed.OpenSettingsTab(settingsTabTranslate)
	tt.Frame()
	if ed.translateModelInput != "gpt-5-mini" || ed.translateAPIKeyInput != "sk-openai-responses-77" {
		t.Fatalf("expected Settings UI inputs synced from restored Responses profile, got model=%q key=%q", ed.translateModelInput, ed.translateAPIKeyInput)
	}
	restarted.SetTranslateProvider(translate.ProviderGoogleFree)
	ed.OpenSettingsTab(settingsTabTranslate)
	tt.Frame()
	if ed.translateBaseURLInput != "https://google-mirror.example.com" {
		t.Fatalf("expected Settings UI URL synced from restored Google mirror, got %q", ed.translateBaseURLInput)
	}

	// 10. Legacy settings.json without translate_profiles preserves active OpenAI config on first switch.
	legacyPath := filepath.Join(t.TempDir(), "legacy-settings.json")
	legacyJSON := `{"translate_provider":"openai_chat","translate_base_url":"https://api.deepseek.com/v1","translate_model":"deepseek-chat","translate_api_key":"sk-legacy-plain"}`
	if err := os.WriteFile(legacyPath, []byte(legacyJSON), 0o600); err != nil {
		t.Fatalf("write legacy settings: %v", err)
	}
	leg := New()
	leg.SetSettingsPath(legacyPath)
	if err := leg.LoadSettings(); err != nil {
		t.Fatalf("LoadSettings(legacy) failed: %v", err)
	}
	leg.SetTranslateProvider(translate.ProviderGoogleFree)
	if back := leg.SetTranslateProvider(translate.ProviderOpenAIChat); back.BaseURL != "https://api.deepseek.com/v1" || back.Model != "deepseek-chat" || back.APIKey != "sk-legacy-plain" {
		t.Fatalf("expected legacy single-provider settings to survive Google round-trip, got %+v", back)
	}
}

func TestTranslateLensCardHoverZeroHeightShiftAndTransitions(t *testing.T) {
	// Verify hovering a translated paragraph card NEVER changes card height (zero flicker!)
	// in both compact (<=3 blocks, no index badge) and multi-block (>3 blocks, with index
	// badges) modes, and that copy confirmation + 对照 collapse transitions stay crash-free.
	for _, tc := range []struct {
		name       string
		blockCount int
		reduce     bool
	}{
		{"compact_2_blocks_no_index", 2, true},
		{"multi_5_blocks_with_index", 5, true},
		{"animated_transitions_enabled", 4, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := New()
			ts := &translateState{
				Active:         true,
				TargetLang:     translate.LangZHCN,
				MatchedMarkers: true,
				HoveredBlock:   -1,
				JumpToBlock:    -1,
				CopiedBlock:    -1,
			}
			for i := range tc.blockCount {
				rc := image.Rect(40, 40+i*48, 360, 72+i*48)
				ts.Blocks = append(ts.Blocks, ocr.TextBlock{
					ID:          i + 1,
					Text:        fmt.Sprintf("Original English sentence %d for layout verification.", i+1),
					Rect:        rc,
					SegRects:    []image.Rectangle{rc},
					MedianLineH: 16,
				})
				ts.Translated = append(ts.Translated, fmt.Sprintf("第 %d 段译文内容，用于验证悬停复制按钮不会引起卡片高度抖动。", i+1))
			}

			var copied string
			view := func(c *ui.Context) {
				ui.Box(c).Fill().Children(func() {
					renderTranslateLens(c, a, ts, ui.Rect{X: 40, Y: 60, W: 360, H: 280}, 1120, 680, nil, glasswork.Card(glasswork.KindDark), translateLensCallbacks{
						KeyPrefix:   "hover-test",
						OnCopyBlock: func(s string) { copied = s },
					})
				})
			}

			tt := ui.NewTesterWith(view, 1120, 680, ui.TesterOptions{
				Preferences: ui.Preferences{ReduceMotion: tc.reduce, ReduceTransparency: true},
			})
			tt.Advance(350 * time.Millisecond)

			idleCard, ok := tt.Access("译文段落 1")
			if !ok || idleCard.Bounds.H <= 0 {
				t.Fatalf("expected 译文段落 1 in accessibility tree, ok=%v bounds=%+v", ok, idleCard.Bounds)
			}

			// Move pointer onto card 1 and verify height stays strictly invariant (zero jump/flicker).
			cx := idleCard.Bounds.X + idleCard.Bounds.W*0.5
			cy := idleCard.Bounds.Y + idleCard.Bounds.H*0.5
			tt.Move(cx, cy)
			tt.Advance(220 * time.Millisecond)

			hovCard, ok := tt.Access("译文段落 1")
			if !ok {
				t.Fatalf("missing 译文段落 1 while hovered")
			}
			if diff := math.Abs(float64(hovCard.Bounds.H - idleCard.Bounds.H)); diff > 0.01 {
				t.Fatalf("card height shifted on hover! idle=%.2f hovered=%.2f (diff=%.2f)", idleCard.Bounds.H, hovCard.Bounds.H, diff)
			}
			if ts.HoveredBlock != 0 {
				t.Fatalf("expected ts.HoveredBlock=0 while hovering card 1, got %d", ts.HoveredBlock)
			}

			// Click the floating copy micro-button on card 1 and verify checkmark confirmation + height invariance.
			copyBtn, ok := tt.Access("复制第 1 段译文")
			if !ok || copyBtn.Bounds.W <= 0 {
				t.Fatalf("expected floating copy button accessible while hovered, ok=%v bounds=%+v", ok, copyBtn.Bounds)
			}
			tt.ClickAt(copyBtn.Bounds.X+copyBtn.Bounds.W*0.5, copyBtn.Bounds.Y+copyBtn.Bounds.H*0.5)
			tt.Advance(120 * time.Millisecond)
			if copied != ts.Translated[0] {
				t.Fatalf("copied = %q, want %q", copied, ts.Translated[0])
			}
			if ts.CopiedBlock != 0 {
				t.Fatalf("expected ts.CopiedBlock=0 after clicking copy, got %d", ts.CopiedBlock)
			}
			afterCopyCard, _ := tt.Access("译文段落 1")
			if diff := math.Abs(float64(afterCopyCard.Bounds.H - idleCard.Bounds.H)); diff > 0.01 {
				t.Fatalf("card height shifted after copy click! idle=%.2f after=%.2f", idleCard.Bounds.H, afterCopyCard.Bounds.H)
			}

			// Toggle 对照 (ShowSource) on & off smoothly without panics.
			if err := tt.Click("对照"); err != nil {
				t.Fatalf("click 对照 failed: %v", err)
			}
			tt.Advance(260 * time.Millisecond)
			if !ts.ShowSource || !tt.HasText("Original English sentence 1") {
				t.Fatalf("expected source comparison visible after clicking 对照")
			}
			if err := tt.Click("对照"); err != nil {
				t.Fatalf("second click 对照 failed: %v", err)
			}
			tt.Advance(260 * time.Millisecond)
			if ts.ShowSource {
				t.Fatalf("expected ShowSource false after second click")
			}
		})
	}
}

func TestTranslateLoadingPhasesProgressAndStopPreservesPartial(t *testing.T) {
	now := time.Now()
	ts := &translateState{
		Active:    true,
		Loading:   true,
		Streaming: true,
		StartedAt: now,
		Blocks:    make([]ocr.TextBlock, 5),
	}
	if got := ts.LoadingStatusLabel(now.Add(500*time.Millisecond), false); got != "正在翻译…" {
		t.Fatalf("initial status = %q", got)
	}
	if got := ts.LoadingStatusLabel(now.Add(4*time.Second), false); got != "等待响应 · 4s" {
		t.Fatalf("waiting status = %q", got)
	}
	ts.Thinking = true
	if got := ts.LoadingStatusLabel(now.Add(6*time.Second), false); got != "思考中 · 6s" {
		t.Fatalf("thinking status = %q", got)
	}
	if got := ts.LoadingStatusLabel(now.Add(6*time.Second), true); got != "思考中 · 6s" {
		t.Fatalf("compact thinking status = %q", got)
	}

	ts.Thinking = false
	ts.MatchedMarkers = true
	ts.Translated = []string{"第一段", "第二段", "", "", ""}
	if got := ts.CompletedBlockCount(); got != 2 {
		t.Fatalf("CompletedBlockCount = %d, want 2", got)
	}
	if got := ts.ProgressFraction(); got < 0.39 || got > 0.41 {
		t.Fatalf("ProgressFraction = %.3f, want 0.40", got)
	}
	if got := ts.LoadingStatusLabel(now.Add(9*time.Second), false); got != "已译出 2 / 5 段 · 9s" {
		t.Fatalf("streaming status = %q", got)
	}
	if got := ts.LoadingStatusLabel(now.Add(9*time.Second), true); got != "译出 2/5 · 9s" {
		t.Fatalf("compact streaming status = %q", got)
	}

	// Headless UI test: clicking "停止" mid-stream cancels HTTP context while keeping arrived partial blocks!
	var canceled atomic.Bool
	partialReady := make(chan struct{})
	a := New()
	a.SetOCRDataDir(t.TempDir())
	a.translateBlocksHook = func(ctx context.Context, _ translate.Config, sources []string, _ translate.TargetLang, onUpdate func(translate.StreamUpdate)) (translate.StreamUpdate, error) {
		partial := make([]string, len(sources))
		partial[0] = "已译出的第一段"
		if onUpdate != nil {
			onUpdate(translate.StreamUpdate{Blocks: partial, MatchedMarkers: true})
		}
		close(partialReady)
		<-ctx.Done()
		canceled.Store(true)
		return translate.StreamUpdate{Blocks: partial, MatchedMarkers: true}, ctx.Err()
	}

	img := GenerateSampleCanvas()
	ov := NewTestOverlayView(a, img, canvas.ToolSelect)
	tt := newFastUITester(ov.View, 1120, 680)
	ov.ApplyLiveOCRResultForTest(sampleDarkLiveOCRResult())
	tt.Frame()
	ov.pane.enterLiveTranslate(1120, 680, false)
	<-partialReady
	tt.Frame()

	if !ov.pane.liveOCR.tx.Streaming || !tt.HasText("停止") {
		t.Fatalf("expected active stream with 停止 button in Lens footer, texts=%q", tt.Texts())
	}
	if err := tt.Click("停止"); err != nil {
		t.Fatalf("click 停止 failed: %v", err)
	}
	for range 20 {
		if canceled.Load() {
			break
		}
		sleepMs(10)
	}
	if !canceled.Load() {
		t.Fatalf("expected clicking 停止 to cancel in-flight translation context")
	}
	if ov.pane.liveOCR.tx.Streaming || ov.pane.liveOCR.tx.Loading {
		t.Fatalf("expected Streaming and Loading cleared after 停止")
	}
	if !strings.Contains(ov.pane.liveOCR.tx.FullTranslatedText(), "已译出的第一段") {
		t.Fatalf("expected partial translation preserved after 停止, got %q", ov.pane.liveOCR.tx.FullTranslatedText())
	}
}

func TestTranslateModeAndLanguageSwitchingReusesCacheZeroReRequests(t *testing.T) {
	a := New()
	a.SetOCRDataDir(t.TempDir())
	a.SetTranslateConfig(translate.Config{
		Provider:    translate.ProviderOpenAIResponses,
		BaseURL:     "http://127.0.0.1:3425/v1",
		Model:       "auto/hy4.1-flash",
		TargetLang:  translate.LangZHCN,
		SmartFlip:   true,
		DisplayMode: translate.DisplayModeLens,
	})

	var calls atomic.Int32
	a.translateBlocksHook = func(_ context.Context, _ translate.Config, sources []string, target translate.TargetLang, onUpdate func(translate.StreamUpdate)) (translate.StreamUpdate, error) {
		calls.Add(1)
		out := make([]string, len(sources))
		for i, src := range sources {
			out[i] = fmt.Sprintf("[%s]%s", target, src)
		}
		upd := translate.StreamUpdate{Blocks: out, MatchedMarkers: true, Done: true}
		if onUpdate != nil {
			onUpdate(upd)
		}
		return upd, nil
	}

	// Build a multi-row table-like OCR fixture where Lens (paragraph-grouped) and
	// InPlace (row-faithful) produce different block counts.
	res := winapi.OCRResult{
		Text: "Row one title\nRow two title\nRow three title",
		Words: []winapi.OCRWord{
			{Text: "Row", Rect: image.Rect(40, 40, 72, 54)},
			{Text: "one", Rect: image.Rect(78, 40, 108, 54)},
			{Text: "title", Rect: image.Rect(114, 40, 148, 54)},
			{Text: "Row", Rect: image.Rect(40, 62, 72, 76)},
			{Text: "two", Rect: image.Rect(78, 62, 108, 76)},
			{Text: "title", Rect: image.Rect(114, 62, 148, 76)},
			{Text: "Row", Rect: image.Rect(40, 84, 72, 98)},
			{Text: "three", Rect: image.Rect(78, 84, 120, 98)},
			{Text: "title", Rect: image.Rect(126, 84, 160, 98)},
		},
	}

	img := GenerateSampleCanvas()
	ov := NewTestOverlayView(a, img, canvas.ToolSelect)
	tt := newFastUITester(ov.View, 1120, 680)
	ov.ApplyLiveOCRResultForTest(res)
	tt.Frame()

	waitDone := func() {
		for range 30 {
			tt.Frame()
			if !ov.pane.liveOCR.tx.Loading && !ov.pane.liveOCR.tx.Streaming && ov.pane.liveOCR.tx.HasTranslatedText() {
				return
			}
			sleepMs(5)
		}
		t.Fatalf("translation did not settle")
	}

	// 1. Initial translate in Lens mode -> 1 request.
	ov.pane.enterLiveTranslate(1120, 680, false)
	waitDone()
	if got := calls.Load(); got != 1 {
		t.Fatalf("initial Lens translate calls = %d, want 1", got)
	}

	// 2. Toggle 译文 -> 原文 -> 译文 (even when cachedRect was empty from ApplyLiveOCRResultForTest!) -> 0 extra requests!
	if err := tt.Click("原文"); err != nil {
		t.Fatalf("click 原文 failed: %v", err)
	}
	if err := tt.Click("译文"); err != nil {
		t.Fatalf("click 译文 failed: %v", err)
	}
	tt.Frame()
	if got := calls.Load(); got != 1 {
		t.Fatalf("译文 -> 原文 -> 译文 re-translated! calls = %d, want 1", got)
	}

	// 3. Switch 浮窗 -> 覆盖 (finer row grouping: at most +1 request once) -> 浮窗 (0ms cached!) -> 覆盖 (0ms cached!) -> 原文 -> 译文 (0ms cached!).
	if err := tt.Click("覆盖"); err != nil {
		t.Fatalf("click 覆盖 failed: %v", err)
	}
	waitDone()
	afterInPlace := calls.Load()
	if afterInPlace > 2 {
		t.Fatalf("unexpected call count after first 浮窗 -> 覆盖: %d", afterInPlace)
	}
	if err := tt.Click("浮窗"); err != nil {
		t.Fatalf("click 浮窗 failed: %v", err)
	}
	tt.Frame()
	if err := tt.Click("覆盖"); err != nil {
		t.Fatalf("click 覆盖 second time failed: %v", err)
	}
	tt.Frame()
	if err := tt.Click("原文"); err != nil {
		t.Fatalf("click 原文 from 覆盖 failed: %v", err)
	}
	if err := tt.Click("译文"); err != nil {
		t.Fatalf("click 译文 back to 覆盖 failed: %v", err)
	}
	tt.Frame()
	if got := calls.Load(); got != afterInPlace {
		t.Fatalf("subsequent 覆盖 <-> 浮窗 / 原文 <-> 译文 toggles re-translated! calls=%d want=%d", got, afterInPlace)
	}

	// 4. Starting directly in 覆盖 and switching 覆盖 -> 浮窗 must trigger 0 extra requests!
	ov.pane.liveOCR.tx.Reset()
	a.SetTranslateDisplayMode(translate.DisplayModeInPlace)
	baseCalls := calls.Load()
	ov.pane.enterLiveTranslate(1120, 680, false)
	waitDone()
	if got := calls.Load(); got != baseCalls+1 {
		t.Fatalf("initial InPlace translate calls = %d, want %d", got, baseCalls+1)
	}
	if err := tt.Click("浮窗"); err != nil {
		t.Fatalf("click 浮窗 from InPlace failed: %v", err)
	}
	tt.Frame()
	if got := calls.Load(); got != baseCalls+1 {
		t.Fatalf("覆盖 -> 浮窗 unexpectedly re-translated! calls=%d want=%d", got, baseCalls+1)
	}

	// 5. Cycling target language to EN and back to ZH-CN reuses cached ZH-CN (0 extra request on return).
	ov.pane.liveOCRHost(1120, 680).CycleTranslateTarget() // -> EN
	waitDone()
	enCalls := calls.Load()
	// Cycle around all remaining languages back to ZH-CN: only unseen languages invoke the hook.
	ov.pane.liveOCR.tx.OverrideLang = translate.LangZHCN
	ov.pane.enterLiveTranslate(1120, 680, false)
	tt.Frame()
	if got := calls.Load(); got != enCalls {
		t.Fatalf("returning to previously cached target language re-translated! calls=%d want=%d", got, enCalls)
	}

	// 6. Consolidating dense InPlace blocks (e.g. 40 rows) for Lens produces <= MaxTranslateBlocks
	// scannable cards in 0ms while preserving all translated text and SegRects.
	denseBlocks := make([]ocr.TextBlock, 40)
	denseTx := make([]string, 40)
	for i := range 40 {
		rc := image.Rect(40, 20+i*24, 240, 36+i*24)
		denseBlocks[i] = ocr.TextBlock{ID: i + 1, Text: fmt.Sprintf("Row %d", i+1), Rect: rc, SegRects: []image.Rectangle{rc}}
		denseTx[i] = fmt.Sprintf("第 %d 行", i+1)
	}
	cBlocks, cTx := consolidateTranslatedBlocksForLens(denseBlocks, denseTx, ocr.MaxTranslateBlocks)
	if len(cBlocks) != ocr.MaxTranslateBlocks || len(cTx) != ocr.MaxTranslateBlocks {
		t.Fatalf("expected consolidated count=%d, got blocks=%d tx=%d", ocr.MaxTranslateBlocks, len(cBlocks), len(cTx))
	}
	joinedTx := strings.Join(cTx, "\n")
	if !strings.Contains(joinedTx, "第 1 行") || !strings.Contains(joinedTx, "第 40 行") {
		t.Fatalf("consolidation dropped translated text: %q", joinedTx)
	}
}

func TestTranslateVisualPreviews(t *testing.T) {
	dumpDir := os.Getenv("KOMA_PREVIEW_DIR")
	if dumpDir == "" {
		t.Skip("set KOMA_PREVIEW_DIR to emit AI Translate visual QA PNGs")
	}
	if err := os.MkdirAll(dumpDir, 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", dumpDir, err)
	}
	savePNG := func(name string, img *image.RGBA) {
		t.Helper()
		f, err := os.Create(filepath.Join(dumpDir, name))
		if err != nil {
			t.Fatalf("create %s: %v", name, err)
		}
		defer f.Close()
		if err := png.Encode(f, img); err != nil {
			t.Fatalf("encode %s: %v", name, err)
		}
	}

	sample := GenerateSampleCanvas() // 860x520 telemetry dashboard
	// Pixel-accurate OCR fixture matching GenerateSampleCanvas() in full-image coordinates
	fullImgWords := []winapi.OCRWord{
		{Text: "P99", Rect: image.Rect(260, 100, 285, 114)},
		{Text: "LATENCY", Rect: image.Rect(289, 100, 344, 114)},
		{Text: "14.2", Rect: image.Rect(260, 124, 318, 152)},
		{Text: "ms", Rect: image.Rect(324, 124, 364, 152)},
		{Text: "-18.4%", Rect: image.Rect(260, 162, 304, 176)},
		{Text: "vs", Rect: image.Rect(308, 162, 322, 176)},
		{Text: "last", Rect: image.Rect(326, 162, 346, 176)},
		{Text: "week", Rect: image.Rect(350, 162, 378, 176)},
		{Text: "THROUGHPUT", Rect: image.Rect(462, 100, 548, 114)},
		{Text: "48.9k/s", Rect: image.Rect(462, 124, 564, 152)},
		{Text: "99.99%", Rect: image.Rect(462, 162, 504, 176)},
		{Text: "uptime", Rect: image.Rect(508, 162, 548, 176)},
		{Text: "Frame", Rect: image.Rect(264, 226, 308, 244)},
		{Text: "Render", Rect: image.Rect(312, 226, 364, 244)},
		{Text: "Time", Rect: image.Rect(368, 226, 404, 244)},
		{Text: "(D3D11", Rect: image.Rect(408, 226, 462, 244)},
		{Text: "Native", Rect: image.Rect(466, 226, 512, 244)},
		{Text: "GPU)", Rect: image.Rect(516, 226, 552, 244)},
	}
	ocrForSel := func(selOrigin image.Point) winapi.OCRResult {
		rel := make([]winapi.OCRWord, len(fullImgWords))
		for i, w := range fullImgWords {
			rel[i] = winapi.OCRWord{Text: w.Text, Rect: w.Rect.Sub(selOrigin)}
		}
		return winapi.OCRResult{
			Text:  "P99 LATENCY\n14.2 ms\n-18.4% vs last week\nTHROUGHPUT\n48.9k/s\n99.99% uptime\nFrame Render Time (D3D11 Native GPU)",
			Lines: []string{"P99 LATENCY", "14.2 ms", "-18.4% vs last week", "THROUGHPUT", "48.9k/s", "99.99% uptime", "Frame Render Time (D3D11 Native GPU)"},
			Words: rel,
		}
	}

	makeBlocksHook := func(doneCh chan struct{}) func(context.Context, translate.Config, []string, translate.TargetLang, func(translate.StreamUpdate)) (translate.StreamUpdate, error) {
		return func(_ context.Context, _ translate.Config, sources []string, _ translate.TargetLang, onUpdate func(translate.StreamUpdate)) (translate.StreamUpdate, error) {
			dict := map[string]string{
				"P99 LATENCY":                        "P99 延迟",
				"14.2 ms":                            "14.2 毫秒",
				"-18.4% vs last week":                "较上周降低 18.4%",
				"THROUGHPUT":                         "系统吞吐量",
				"48.9k/s":                            "48.9k 次/秒",
				"99.99% uptime":                      "99.99% 可用性",
				"Frame Render Time (D3D11 Native GPU)": "帧渲染耗时（Direct3D 11 原生 GPU 加速）",
			}
			out := make([]string, len(sources))
			for i, src := range sources {
				if v, ok := dict[strings.TrimSpace(src)]; ok {
					out[i] = v
				} else {
					out[i] = "已翻译：" + src
				}
			}
			upd := translate.StreamUpdate{Blocks: out, MatchedMarkers: true, Done: true}
			if onUpdate != nil {
				onUpdate(upd)
			}
			if doneCh != nil {
				close(doneCh)
			}
			return upd, nil
		}
	}

	// 1. Exterior-right Magnetic Liquid Glass Lens beside normal selection (1180x680)
	// Selection covers the left/center telemetry cards (px 225..585, 75..375 -> DIP 309..803? Use 225..585 in 860x520 scaled to 1180x680!)
	// Keeping selX1 <= 780 leaves >380 DIP on the right for the exterior Liquid Glass Lens.
	done1 := make(chan struct{})
	a1 := New()
	a1.translateBlocksHook = makeBlocksHook(done1)
	ov1 := NewTestOverlayView(a1, sample, canvas.ToolSelect)
	ov1.pane.annotations = nil
	ov1.pane.selX0, ov1.pane.selY0, ov1.pane.selX1, ov1.pane.selY1 = 290, 92, 790, 480
	ov1.pane.lastViewW, ov1.pane.lastViewH = 1180, 680
	selPx1 := ov1.pane.selectionPxRect(1180, 680)
	ov1.ApplyLiveOCRResultForTest(ocrForSel(selPx1.Min))
	ov1.pane.enterLiveTranslate(1180, 680, false)
	<-done1
	ov1.pane.liveOCR.tx.Drain()
	ov1.pane.liveOCR.tx.HoveredBlock = 0
	tt1 := newGlassPreviewTester(ov1.View, 1180, 680)
	tt1.Advance(400 * time.Millisecond)
	if !tt1.HasText("P99 延迟") || !tt1.HasText("译文") || !tt1.HasText("复制译文") {
		t.Fatalf("translate_lens_normal missing visible Lens/subbar text, got: %q", tt1.Texts())
	}
	savePNG("translate_lens_normal.png", tt1.Image())

	// 2. Fullscreen webpage capture with interior right-docked Liquid Glass Lens (bilingual mode)
	done2 := make(chan struct{})
	a2 := New()
	a2.translateBlocksHook = makeBlocksHook(done2)
	ov2 := NewTestOverlayView(a2, sample, canvas.ToolSelect)
	ov2.pane.annotations = nil
	ov2.pane.selX0, ov2.pane.selY0, ov2.pane.selX1, ov2.pane.selY1 = 0, 0, 1180, 680
	ov2.pane.lastViewW, ov2.pane.lastViewH = 1180, 680
	ov2.ApplyLiveOCRResultForTest(ocrForSel(image.Point{}))
	ov2.pane.enterLiveTranslate(1180, 680, false)
	<-done2
	ov2.pane.liveOCR.tx.Drain()
	ov2.pane.liveOCR.tx.ShowSource = true
	ov2.pane.liveOCR.tx.HoveredBlock = 1
	tt2 := newGlassPreviewTester(ov2.View, 1180, 680)
	tt2.Advance(400 * time.Millisecond)
	if !tt2.HasText("系统吞吐量") || !tt2.HasText("THROUGHPUT") || !tt2.HasText("对照") {
		t.Fatalf("translate_lens_fullscreen missing visible Lens bilingual text, got: %q", tt2.Texts())
	}
	savePNG("translate_lens_fullscreen.png", tt2.Image())

	// 3. Fullscreen WeChat-style In-Place Cover translation (simple background cover + translated text directly on image)
	doneInPlace := make(chan struct{})
	aIn := New()
	aIn.SetTranslateDisplayMode(translate.DisplayModeInPlace)
	aIn.translateBlocksHook = makeBlocksHook(doneInPlace)
	ovIn := NewTestOverlayView(aIn, sample, canvas.ToolSelect)
	ovIn.pane.annotations = nil
	ovIn.pane.selX0, ovIn.pane.selY0, ovIn.pane.selX1, ovIn.pane.selY1 = 0, 0, 1180, 680
	ovIn.pane.lastViewW, ovIn.pane.lastViewH = 1180, 680
	ovIn.ApplyLiveOCRResultForTest(ocrForSel(image.Point{}))
	ovIn.pane.enterLiveTranslate(1180, 680, false)
	<-doneInPlace
	ovIn.pane.liveOCR.tx.Drain()
	ttIn := newGlassPreviewTester(ovIn.View, 1180, 680)
	ttIn.Advance(400 * time.Millisecond)
	if !ovIn.pane.liveOCR.tx.InPlace || ovIn.pane.liveOCR.tx.ShowsFloatingLens() {
		t.Fatalf("expected InPlace preview without floating lens")
	}
	if !ttIn.HasText("覆盖") || !ttIn.HasText("复制译文") {
		t.Fatalf("translate_inplace_fullscreen missing subbar controls, got: %q", ttIn.Texts())
	}
	savePNG("translate_inplace_fullscreen.png", ttIn.Image())

	// 4. Inline Micro-Selection Translate card beside selected Live Text span ("48.9k/s")
	done3 := make(chan struct{})
	a3m := New()
	a3m.translateTextHook = func(_ context.Context, _ translate.Config, _ string, _ translate.TargetLang, onUpdate func(string)) (string, error) {
		res := "每秒处理 48,900 次请求（实时峰值吞吐量）"
		if onUpdate != nil {
			onUpdate(res)
		}
		close(done3)
		return res, nil
	}
	ov3 := NewTestOverlayView(a3m, sample, canvas.ToolSelect)
	ov3.pane.annotations = nil
	ov3.pane.selX0, ov3.pane.selY0, ov3.pane.selX1, ov3.pane.selY1 = 140, 70, 740, 410
	ov3.pane.lastViewW, ov3.pane.lastViewH = 860, 520
	selPx3 := ov3.pane.selectionPxRect(860, 520)
	ov3.ApplyLiveOCRResultForTest(ocrForSel(selPx3.Min))
	// Select "48.9k/s" directly via pointer click in pixel coordinates (513, 138)
	ov3.pane.liveOCR.PointerDown(513, 138, 1, 0)
	ov3.pane.liveOCR.PointerUp(513, 138, 0, false)
	ov3.pane.liveOCR.tx.StartMicro(a3m, ov3.pane.liveOCR.SelectedText(), nil)
	<-done3
	ov3.pane.liveOCR.tx.Drain()
	tt3m := newGlassPreviewTester(ov3.View, 860, 520)
	tt3m.Advance(400 * time.Millisecond)
	if !tt3m.HasText("每秒处理 48,900 次请求") {
		t.Fatalf("translate_micro_pill missing visible micro translation text, got: %q", tt3m.Texts())
	}
	savePNG("translate_micro_pill.png", tt3m.Image())

	// 4. Settings -> AI 翻译 tab (both Google Free default & local OpenAI Responses)
	a3 := New()
	ed3 := NewEditorState(a3)
	ed3.OpenSettingsTab(settingsTabTranslate)
	tt3 := newGlassPreviewTester(ed3.View, 1120, 720)
	savePNG("translate_settings_tab.png", tt3.Image())

	a3r := New()
	a3r.SetTranslateConfig(translate.Config{
		Provider: translate.ProviderOpenAIResponses,
		BaseURL:  "http://127.0.0.1:3425/v1",
		Model:    "auto/hy4.1-flash",
	})
	ed3r := NewEditorState(a3r)
	ed3r.OpenSettingsTab(settingsTabTranslate)
	tt3r := newGlassPreviewTester(ed3r.View, 1120, 720)
	savePNG("translate_settings_responses_tab.png", tt3r.Image())

	// 5. Desktop Bilingual Pin card
	a4 := New()
	a4.skipPinNativeWindowForTest = true
	pw := a4.OpenTranslatePin(sample, nil, "P99 延迟：14.2 毫秒（较上周降低 18.4%）\n\n系统吞吐量：48.9k 次/秒，99.99% 可用性\n\n帧渲染耗时（Direct3D 11 原生 GPU 加速）", fullImgWords[0].Text+"\n"+ocrForSel(image.Point{}).Text, "自动 → 简中", 1.0)
	tt4 := newGlassPreviewTester(pw.view, 420, 290)
	savePNG("translate_bilingual_pin.png", tt4.Image())

	// 6. Loading / Thinking Lens state preview (slow LLM reasoning phase)
	aLoadLens := New()
	ovLL := NewTestOverlayView(aLoadLens, sample, canvas.ToolSelect)
	ovLL.pane.annotations = nil
	ovLL.pane.selX0, ovLL.pane.selY0, ovLL.pane.selX1, ovLL.pane.selY1 = 290, 92, 790, 480
	ovLL.pane.lastViewW, ovLL.pane.lastViewH = 1180, 680
	selPxLL := ovLL.pane.selectionPxRect(1180, 680)
	ovLL.ApplyLiveOCRResultForTest(ocrForSel(selPxLL.Min))
	ovLL.pane.liveOCR.tx.Active = true
	ovLL.pane.liveOCR.tx.Loading = true
	ovLL.pane.liveOCR.tx.Streaming = true
	ovLL.pane.liveOCR.tx.Thinking = true
	ovLL.pane.liveOCR.tx.TargetLang = translate.LangZHCN
	ovLL.pane.liveOCR.tx.StartedAt = time.Now().Add(-5 * time.Second)
	ovLL.pane.liveOCR.tx.Blocks = make([]ocr.TextBlock, 5)
	ttLL := newGlassPreviewTester(ovLL.View, 1180, 680)
	ttLL.Advance(200 * time.Millisecond)
	savePNG("translate_loading_lens_thinking.png", ttLL.Image())

	// 7. InPlace Streaming state preview (partial blocks arrived + top progress bar + sub-bar Stop)
	aLoadIn := New()
	aLoadIn.SetTranslateDisplayMode(translate.DisplayModeInPlace)
	doneIn2 := make(chan struct{})
	aLoadIn.translateBlocksHook = makeBlocksHook(doneIn2)
	ovLI := NewTestOverlayView(aLoadIn, sample, canvas.ToolSelect)
	ovLI.pane.annotations = nil
	ovLI.pane.selX0, ovLI.pane.selY0, ovLI.pane.selX1, ovLI.pane.selY1 = 0, 0, 1180, 680
	ovLI.pane.lastViewW, ovLI.pane.lastViewH = 1180, 680
	ovLI.ApplyLiveOCRResultForTest(ocrForSel(image.Point{}))
	ovLI.pane.enterLiveTranslate(1180, 680, false)
	<-doneIn2
	ovLI.pane.liveOCR.tx.Drain()
	// Simulate mid-stream state: first 2 blocks arrived, remaining blocks still streaming
	ovLI.pane.liveOCR.tx.Streaming = true
	ovLI.pane.liveOCR.tx.StartedAt = time.Now().Add(-4 * time.Second)
	for i := 2; i < len(ovLI.pane.liveOCR.tx.Translated); i++ {
		ovLI.pane.liveOCR.tx.Translated[i] = ""
	}
	ttLI := newGlassPreviewTester(ovLI.View, 1180, 680)
	ttLI.Advance(200 * time.Millisecond)
	savePNG("translate_loading_inplace_streaming.png", ttLI.Image())

	// 8. Light desktop overlay + 42% veiled exterior Translation Lens + exterior toolbar (issue #26 scenario)
	lightSVG := ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" width="1180" height="680" viewBox="0 0 1180 680">
  <rect width="1180" height="680" fill="#F6F8FA"/>
  <rect x="0" y="0" width="1180" height="54" fill="#FFFFFF" stroke="#E5E7EB" stroke-width="1"/>
  <text x="28" y="34" fill="#111827" font-family="Segoe UI, sans-serif" font-size="16" font-weight="700">Koma · Settings · Shortcuts</text>
  <rect x="310" y="78" width="790" height="540" rx="22" fill="#ECEEF2" stroke="#D1D5DB" stroke-width="1"/>
  <rect x="344" y="138" width="340" height="390" rx="14" fill="#F9FAFB" stroke="#E5E7EB" stroke-width="1"/>
  <text x="364" y="176" fill="#111827" font-family="Segoe UI, sans-serif" font-size="15" font-weight="600">全局快捷键</text>
  <text x="364" y="218" fill="#1F2937" font-family="Segoe UI, sans-serif" font-size="14">区域截图</text>
  <text x="364" y="258" fill="#1F2937" font-family="Segoe UI, sans-serif" font-size="14">滚动长截图</text>
  <text x="364" y="298" fill="#1F2937" font-family="Segoe UI, sans-serif" font-size="14">文字识别</text>
  <rect x="706" y="138" width="360" height="390" rx="14" fill="#F9FAFB" stroke="#E5E7EB" stroke-width="1"/>
  <text x="726" y="176" fill="#111827" font-family="Segoe UI, sans-serif" font-size="15" font-weight="600">选区与工作台</text>
  <rect x="860" y="200" width="132" height="28" rx="8" fill="#FFFFFF" stroke="#D1D5DB"/>
  <text x="900" y="219" fill="#374151" font-family="Segoe UI, sans-serif" font-size="12">Shift + C</text>
  <rect x="860" y="242" width="132" height="28" rx="8" fill="#FFFFFF" stroke="#D1D5DB"/>
  <text x="900" y="261" fill="#374151" font-family="Segoe UI, sans-serif" font-size="12">Shift + T</text>
  <rect x="860" y="284" width="132" height="28" rx="8" fill="#FFFFFF" stroke="#D1D5DB"/>
  <text x="904" y="303" fill="#374151" font-family="Segoe UI, sans-serif" font-size="12">Ctrl + T</text>
</svg>`))
	lightDesktop := lightSVG.Image(1180, 680, color.White)
	for i := 3; i < len(lightDesktop.Pix); i += 4 {
		lightDesktop.Pix[i] = 255
	}
	doneLight := make(chan struct{})
	aLight := New()
	aLight.translateBlocksHook = func(_ context.Context, _ translate.Config, sources []string, _ translate.TargetLang, onUpdate func(translate.StreamUpdate)) (translate.StreamUpdate, error) {
		out := []string{
			"Global shortcut key",
			"Screenshot of the area",
			"Scroll to a long screenshot",
			"Character recognition",
		}
		if len(out) > len(sources) {
			out = out[:len(sources)]
		}
		for len(out) < len(sources) {
			out = append(out, "Translated item")
		}
		upd := translate.StreamUpdate{Blocks: out, MatchedMarkers: true, Done: true}
		if onUpdate != nil {
			onUpdate(upd)
		}
		close(doneLight)
		return upd, nil
	}
	ovLightTx := NewTestOverlayView(aLight, lightDesktop, canvas.ToolSelect)
	ovLightTx.pane.annotations = nil
	ovLightTx.pane.selX0, ovLightTx.pane.selY0, ovLightTx.pane.selX1, ovLightTx.pane.selY1 = 352, 150, 520, 315
	ovLightTx.pane.lastViewW, ovLightTx.pane.lastViewH = 1180, 680
	ovLightTx.ApplyLiveOCRResultForTest(winapi.OCRResult{
		Text:  "全局快捷键\n区域截图\n滚动长截图\n文字识别",
		Lines: []string{"全局快捷键", "区域截图", "滚动长截图", "文字识别"},
		Words: []winapi.OCRWord{
			{Text: "全局快捷键", Rect: image.Rect(10, 12, 95, 30)},
			{Text: "区域截图", Rect: image.Rect(10, 52, 82, 70)},
			{Text: "滚动长截图", Rect: image.Rect(10, 92, 96, 110)},
			{Text: "文字识别", Rect: image.Rect(10, 132, 82, 150)},
		},
	})
	ovLightTx.pane.enterLiveTranslate(1180, 680, false)
	<-doneLight
	ovLightTx.pane.liveOCR.tx.Drain()
	ttLightTx := newGlassPreviewTester(ovLightTx.View, 1180, 680)
	ttLightTx.Advance(400 * time.Millisecond)
	savePNG("translate_lens_light_veiled.png", ttLightTx.Image())
}

// TestTranslateRealWebpageQA runs Koma's real local OCR (PP-OCRv6 / system native),
// real block clustering, real live Google Translate Free API, and full Liquid Glass
// rendering on real webpage PNGs (*_raw.png) inside KOMA_WEB_QA_DIR.
func TestTranslateRealWebpageQA(t *testing.T) {
	dir := os.Getenv("KOMA_WEB_QA_DIR")
	if dir == "" {
		t.Skip("set KOMA_WEB_QA_DIR to run real webpage OCR + live Google Translate QA")
	}
	matches, err := filepath.Glob(filepath.Join(dir, "*_raw.png"))
	if err != nil || len(matches) == 0 {
		t.Fatalf("no *_raw.png found in %s (err=%v)", dir, err)
	}

	ocrDir := os.Getenv("KOMA_WEB_QA_OCR_DIR")
	if ocrDir == "" {
		if appData := os.Getenv("APPDATA"); appData != "" {
			ocrDir = filepath.Join(appData, "Koma", "ocr")
		}
	}

	savePNG := func(path string, img *image.RGBA) {
		t.Helper()
		f, err := os.Create(path)
		if err != nil {
			t.Fatalf("create %s: %v", path, err)
		}
		defer f.Close()
		if err := png.Encode(f, img); err != nil {
			t.Fatalf("encode %s: %v", path, err)
		}
	}

	for _, rawPath := range matches {
		base := strings.TrimSuffix(filepath.Base(rawPath), "_raw.png")
		t.Run(base, func(t *testing.T) {
			f, err := os.Open(rawPath)
			if err != nil {
				t.Fatalf("open %s: %v", rawPath, err)
			}
			decoded, err := png.Decode(f)
			f.Close()
			if err != nil {
				t.Fatalf("decode %s: %v", rawPath, err)
			}
			b := decoded.Bounds()
			rgba := image.NewRGBA(image.Rect(0, 0, b.Dx(), b.Dy()))
			draw.Draw(rgba, rgba.Bounds(), decoded, b.Min, draw.Src)

			a := New()
			if ocrDir != "" {
				a.SetOCRDataDir(ocrDir)
			}
			if qaBase := strings.TrimSpace(os.Getenv("KOMA_WEB_QA_BASE_URL")); qaBase != "" {
				a.SetTranslateConfig(translate.Config{
					Provider:    translate.NormalizeProvider(os.Getenv("KOMA_WEB_QA_PROVIDER")),
					BaseURL:     qaBase,
					Model:       strings.TrimSpace(os.Getenv("KOMA_WEB_QA_MODEL")),
					APIKey:      strings.TrimSpace(os.Getenv("KOMA_WEB_QA_API_KEY")),
					TargetLang:  translate.LangZHCN,
					SmartFlip:   true,
					DisplayMode: translate.DisplayModeInPlace,
				})
			}
			eng := ocr.EngineSystem
			if a.PPOCRInstalled() {
				eng = ocr.EnginePPOCRv6
			}
			a.SetOCREngine(eng)

			tOCR := time.Now()
			ocrRes, usedEng, err := a.RecognizeOCRWithEngine(rgba, eng)
			ocrDur := time.Since(tOCR)
			if err != nil {
				t.Fatalf("OCR failed (%s): %v", usedEng, err)
			}

			// Render at realistic 1440-wide logical DIP matching the webpage aspect ratio.
			viewW := 1440
			viewH := max(600, int(float64(viewW)*float64(rgba.Bounds().Dy())/float64(max(1, rgba.Bounds().Dx()))))

			// 1) WeChat-style InPlace Cover mode (full-page capture)
			a.SetTranslateDisplayMode(translate.DisplayModeInPlace)
			ov := NewTestOverlayView(a, rgba, canvas.ToolSelect)
			ov.pane.annotations = nil
			ov.pane.selX0, ov.pane.selY0, ov.pane.selX1, ov.pane.selY1 = 0, 0, float32(viewW), float32(viewH)
			ov.pane.lastViewW, ov.pane.lastViewH = float32(viewW), float32(viewH)
			ov.ApplyLiveOCRResultForTest(ocrRes)

			tTx := time.Now()
			ov.pane.enterLiveTranslate(float32(viewW), float32(viewH), true)
			txTimeout := 20 * time.Second
			if !a.TranslateConfig().IsFreeWeb() {
				txTimeout = 90 * time.Second
			}
			deadline := time.Now().Add(txTimeout)
			for time.Now().Before(deadline) {
				ov.pane.liveOCR.tx.Drain()
				if !ov.pane.liveOCR.tx.Loading && !ov.pane.liveOCR.tx.Streaming {
					break
				}
				sleepMs(30)
			}
			txDur := time.Since(tTx)
			if ov.pane.liveOCR.tx.ErrMsg != "" {
				t.Fatalf("live translate error: %s", ov.pane.liveOCR.tx.ErrMsg)
			}
			t.Logf("%s: img=%dx%d eng=%s ocr=%s words=%d lines=%d blocks=%d tx=%s matched=%v runes=%d",
				base, rgba.Bounds().Dx(), rgba.Bounds().Dy(), usedEng, ocrDur.Round(time.Millisecond),
				len(ocrRes.Words), len(ov.pane.liveOCR.Lines), len(ov.pane.liveOCR.tx.Blocks),
				txDur.Round(time.Millisecond), ov.pane.liveOCR.tx.MatchedMarkers,
				len([]rune(ov.pane.liveOCR.tx.FullTranslatedText())))

			// Render InPlace Cover PNG
			ttIn := newGlassPreviewTester(ov.View, viewW, viewH)
			ttIn.Advance(400 * time.Millisecond)
			savePNG(filepath.Join(dir, base+"_inplace.png"), ttIn.Image())

			// Also emit offline baked export PNG (what Copy / Save / Pin produces in InPlace mode)
			if baked := ov.pane.renderFinalSelection(float32(viewW), float32(viewH)); baked != nil {
				savePNG(filepath.Join(dir, base+"_baked_export.png"), baked)
			}

			// Switch same cached result to Lens mode (0ms) and render Lens PNG
			ov.pane.liveOCR.tx.InPlace = false
			ttLens := newGlassPreviewTester(ov.View, viewW, viewH)
			ttLens.Advance(400 * time.Millisecond)
			savePNG(filepath.Join(dir, base+"_lens.png"), ttLens.Image())

			// Also log sample first 5 blocks for inspection
			for i := 0; i < min(5, len(ov.pane.liveOCR.tx.Blocks)); i++ {
				src := strings.ReplaceAll(ov.pane.liveOCR.tx.Blocks[i].Text, "\n", " / ")
				dst := ""
				if i < len(ov.pane.liveOCR.tx.Translated) {
					dst = strings.ReplaceAll(ov.pane.liveOCR.tx.Translated[i], "\n", " / ")
				}
				t.Logf("  [%d] rect=%v | %s  ==>  %s", i+1, ov.pane.liveOCR.tx.Blocks[i].Rect, fmt.Sprintf("%.55s", src), fmt.Sprintf("%.55s", dst))
			}
		})
	}
}
