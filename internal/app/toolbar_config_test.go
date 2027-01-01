package app

import (
	"image/color"
	"math"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"koma/internal/canvas"
)

func TestOverlayToolbarConfigPersistenceAndNormalization(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "settings.json")

	// 1. Fresh app defaults to Standard (6 core tools + 4 actions incl. 长截图) and AutoHideUndo=false.
	a := New()
	a.SetSettingsPath(cfgPath)
	cfg := a.OverlayToolbarConfig()
	if cfg.Preset != OverlayToolbarPresetStandard {
		t.Fatalf("default preset = %q, want %q", cfg.Preset, OverlayToolbarPresetStandard)
	}
	if cfg.AutoHideUndo {
		t.Fatalf("expected default AutoHideUndo=false for gentle upgrade continuity")
	}
	for _, mustPin := range []OverlayToolbarItem{
		ToolbarItemRect, ToolbarItemEllipse, ToolbarItemArrow, ToolbarItemPen,
		ToolbarItemPixelate, ToolbarItemText,
		ToolbarItemLongCapture, ToolbarItemOCR, ToolbarItemPin, ToolbarItemSave,
	} {
		if !cfg.IsPinned(mustPin) {
			t.Fatalf("expected %q pinned in Standard default", mustPin)
		}
	}
	for _, mustFold := range []OverlayToolbarItem{
		ToolbarItemHighlighter, ToolbarItemSpotlight, ToolbarItemLoupe,
		ToolbarItemCounter, ToolbarItemCutout, ToolbarItemMeasure,
		ToolbarItemStrip, ToolbarItemEditStudio,
	} {
		if cfg.IsPinned(mustFold) {
			t.Fatalf("expected %q folded in Standard default", mustFold)
		}
	}

	// 2. Toggle one item -> transitions to Custom and persists across reload; toggling back snaps to Standard.
	a.SetOverlayToolbarItemPinned(ToolbarItemCounter, true)
	a.SetOverlayAutoHideUndo(true)
	if got := a.OverlayToolbarConfig().Preset; got != OverlayToolbarPresetCustom {
		t.Fatalf("after pinning counter: preset = %q, want custom", got)
	}

	aReload := New()
	aReload.SetSettingsPath(cfgPath)
	if err := aReload.LoadSettings(); err != nil {
		t.Fatalf("LoadSettings failed: %v", err)
	}
	rcfg := aReload.OverlayToolbarConfig()
	if rcfg.Preset != OverlayToolbarPresetCustom || !rcfg.IsPinned(ToolbarItemCounter) || !rcfg.AutoHideUndo {
		t.Fatalf("reloaded config mismatch: preset=%q counter=%v autoHideUndo=%v", rcfg.Preset, rcfg.IsPinned(ToolbarItemCounter), rcfg.AutoHideUndo)
	}

	aReload.SetOverlayToolbarItemPinned(ToolbarItemCounter, false)
	if got := aReload.OverlayToolbarConfig().Preset; got != OverlayToolbarPresetStandard {
		t.Fatalf("unpinning counter back to standard should auto-match Standard preset, got %q", got)
	}

	// 3. Preset switches persist cleanly and ignore unknown/duplicate IDs on malformed custom JSON.
	aReload.SetOverlayToolbarPreset(OverlayToolbarPresetMinimal)
	aMin := New()
	aMin.SetSettingsPath(cfgPath)
	if err := aMin.LoadSettings(); err != nil {
		t.Fatalf("LoadSettings minimal failed: %v", err)
	}
	if mcfg := aMin.OverlayToolbarConfig(); mcfg.Preset != OverlayToolbarPresetMinimal || mcfg.IsPinned(ToolbarItemEllipse) || !mcfg.IsPinned(ToolbarItemRect) {
		t.Fatalf("unexpected minimal config: %+v", mcfg)
	}

	rawCustom := `{"overlay_toolbar_preset":"custom","overlay_toolbar_items":["rect","unknown_tool","rect","measure"],"overlay_auto_hide_undo":true}`
	if err := os.WriteFile(cfgPath, []byte(rawCustom), 0o644); err != nil {
		t.Fatalf("write custom settings.json: %v", err)
	}
	aClean := New()
	aClean.SetSettingsPath(cfgPath)
	if err := aClean.LoadSettings(); err != nil {
		t.Fatalf("LoadSettings custom failed: %v", err)
	}
	ccfg := aClean.OverlayToolbarConfig()
	if ccfg.Preset != OverlayToolbarPresetCustom || len(ccfg.Pinned) != 2 || !ccfg.IsPinned(ToolbarItemRect) || !ccfg.IsPinned(ToolbarItemMeasure) {
		t.Fatalf("expected sanitized 2-item custom config, got %+v", ccfg)
	}

	// 4. Legacy settings.json without toolbar keys defaults cleanly.
	if err := os.WriteFile(cfgPath, []byte(`{"theme_mode":"dark"}`), 0o644); err != nil {
		t.Fatalf("write legacy settings.json: %v", err)
	}
	aLegacy := New()
	aLegacy.SetSettingsPath(cfgPath)
	if err := aLegacy.LoadSettings(); err != nil {
		t.Fatalf("LoadSettings legacy failed: %v", err)
	}
	if lcfg := aLegacy.OverlayToolbarConfig(); lcfg.Preset != OverlayToolbarPresetStandard || lcfg.AutoHideUndo {
		t.Fatalf("legacy settings should default to Standard + AutoHideUndo=false, got %+v", lcfg)
	}
}

func TestOverlayToolbarDynamicUndoMorePinAndContextMenu(t *testing.T) {
	a := New()
	sample := GenerateSampleCanvas()
	ov := NewTestOverlayView(a, sample, canvas.ToolSelect)
	tt := newFastUITester(ov.View, 860, 520)

	// 1. Default AutoHideUndo=false keeps Undo/Redo visible; enabling AutoHideUndo hides empty stacks.
	if _, ok := tt.Find("撤销"); ok {
		t.Fatalf("disabled 撤销 should not be an interactive button yet")
	}
	a.SetOverlayAutoHideUndo(true)
	tt.Frame()
	if _, ok := tt.Find("撤销"); ok {
		t.Fatalf("expected 撤销 hidden when undo stack is empty under AutoHideUndo=true")
	}
	if _, ok := tt.Find("重做"); ok {
		t.Fatalf("expected 重做 hidden when redo stack is empty under AutoHideUndo=true")
	}

	// 2. Drawing 1 stroke reveals 撤销 (still keeping 重做 hidden); Undo reveals 重做.
	ov.pane.pushUndo()
	ov.pane.annotations = append(ov.pane.annotations, canvas.Annotation{ID: 99, Kind: canvas.ToolRect})
	tt.Frame()
	if _, ok := tt.Find("撤销"); !ok {
		t.Fatalf("expected 撤销 to appear once undo stack is non-empty")
	}
	if _, ok := tt.Find("重做"); ok {
		t.Fatalf("expected 重做 to remain hidden until first undo")
	}
	if err := tt.Click("撤销"); err != nil {
		t.Fatalf("click 撤销 failed: %v", err)
	}
	if _, ok := tt.Find("重做"); !ok {
		t.Fatalf("expected 重做 to appear after undo")
	}

	// 3. Folded tool shortcut (Z -> Loupe) surfaces temporary active slot on main bar; clicking it deactivates.
	tt.Key(0, ui.KeyZ)
	if ov.ActiveTool() != canvas.ToolLoupe {
		t.Fatalf("expected ToolLoupe active via Z shortcut, got %v", ov.ActiveTool())
	}
	if _, ok := tt.Find("放大镜"); !ok {
		t.Fatalf("expected temporary active 放大镜 slot on main bar while folded tool is active")
	}
	if err := tt.Click("放大镜"); err != nil {
		t.Fatalf("click temporary active 放大镜 slot failed: %v", err)
	}
	if ov.ActiveTool() != canvas.ToolSelect {
		t.Fatalf("expected clicking temporary active slot to return to ToolSelect, got %v", ov.ActiveTool())
	}
	if _, ok := tt.Find("放大镜"); ok {
		t.Fatalf("expected temporary active 放大镜 slot to disappear once deactivated")
	}

	// 4. Overflow "更多" popover yields qq-sub-bar, allows in-place pinning, and Esc closes only popover.
	tt.Key(0, ui.KeyR) // activate Rect so sub-bar is active
	if _, ok := tt.Find("填充"); !ok {
		t.Fatalf("expected Rect sub-bar visible before opening 更多")
	}
	if err := tt.Click("更多"); err != nil {
		t.Fatalf("click 更多 failed: %v", err)
	}
	if _, ok := tt.Find("填充"); ok {
		t.Fatalf("expected qq-sub-bar to yield while 更多 popover is open")
	}
	if err := tt.Click("固定 序号"); err != nil {
		t.Fatalf("click 固定 序号 inside 更多 popover failed: %v", err)
	}
	if !a.OverlayToolbarConfig().IsPinned(ToolbarItemCounter) {
		t.Fatalf("expected 序号 to be pinned live after clicking 固定 序号")
	}
	// Esc closes popover ONLY without closing overlay or losing selection.
	tt.Key(0, ui.KeyEscape)
	if ov.Closed() || !ov.HasSelection() || ov.pane.moreMenuOpen {
		t.Fatalf("Esc while 更多 open should close only popover: closed=%v sel=%v moreOpen=%v", ov.Closed(), ov.HasSelection(), ov.pane.moreMenuOpen)
	}
	if _, ok := tt.Find("序号"); !ok {
		t.Fatalf("expected newly pinned 序号 button directly on main bar after closing 更多")
	}

	// 5. Clicking outside 更多 popover on surface dismisses it without resetting selection.
	if err := tt.Click("更多"); err != nil {
		t.Fatalf("re-open 更多 failed: %v", err)
	}
	tt.ClickAt(40, 40)
	if ov.pane.moreMenuOpen || !ov.HasSelection() {
		t.Fatalf("clicking outside 更多 should dismiss popover without clearing selection: moreOpen=%v sel=%v", ov.pane.moreMenuOpen, ov.HasSelection())
	}

	// 6. Right-clicking a pinned main-bar button opens micro-menu without cancelling selection, and folds it cleanly.
	rEll, ok := tt.Find("椭圆")
	if !ok {
		t.Fatalf("expected 椭圆 pinned on main bar")
	}
	tt.RightClickAt(rEll.X+rEll.W/2, rEll.Y+rEll.H/2)
	if !ov.HasSelection() || !ov.pane.barCtxOpen {
		t.Fatalf("right-click on 椭圆 should open context menu without resetting selection: sel=%v ctx=%v", ov.HasSelection(), ov.pane.barCtxOpen)
	}
	if err := tt.Click("收纳到更多"); err != nil {
		t.Fatalf("click 收纳到更多 failed: %v", err)
	}
	if a.OverlayToolbarConfig().IsPinned(ToolbarItemEllipse) {
		t.Fatalf("expected 椭圆 folded into 更多 after clicking 收纳到更多")
	}

	// 7. Right-clicking interior padding on qq-main-bar opens bar context menu and never leaks through to surface.
	tt.Frame()
	rRect, ok := tt.Find("矩形")
	if !ok {
		t.Fatalf("expected 矩形 button on main bar")
	}
	tt.RightClickAt(rRect.X-4, rRect.Y+rRect.H/2)
	if !ov.HasSelection() || !ov.pane.barCtxOpen || ov.pane.barCtxHasItem {
		t.Fatalf("right-click on qq-main-bar padding should open bar context menu without leaking to surface: sel=%v ctx=%v hasItem=%v rect=%+v",
			ov.HasSelection(), ov.pane.barCtxOpen, ov.pane.barCtxHasItem, rRect)
	}
	tt.Key(0, ui.KeyEscape)
}

func TestOverlayCustomizeJumpPreservesAnnotationsAndEmptyConfigSafe(t *testing.T) {
	// 1. No annotations -> clicking 自定义工具栏 closes overlay and opens Settings Toolbar tab.
	a1 := New()
	ov1 := NewTestOverlayView(a1, GenerateSampleCanvas(), canvas.ToolSelect)
	ov1.pane.annotations = nil
	tt1 := newFastUITester(ov1.View, 860, 520)
	if err := tt1.Click("更多"); err != nil {
		t.Fatalf("click 更多 failed: %v", err)
	}
	if err := tt1.Click("自定义工具栏"); err != nil {
		t.Fatalf("click 自定义工具栏 failed: %v", err)
	}
	if !ov1.Closed() || !a1.editor.settingsOpen || a1.editor.settingsTab != settingsTabToolbar {
		t.Fatalf("expected overlay closed and Settings Toolbar tab open: closed=%v open=%v tab=%q", ov1.Closed(), a1.editor.settingsOpen, a1.editor.settingsTab)
	}

	// 2. With existing annotations -> clicking 自定义工具栏 transfers image + annotations into Studio AND opens Toolbar tab.
	a2 := New()
	ov2 := NewTestOverlayView(a2, GenerateSampleCanvas(), canvas.ToolSelect)
	tt2 := newFastUITester(ov2.View, 860, 520)
	if err := tt2.Click("更多"); err != nil {
		t.Fatalf("click 更多 failed: %v", err)
	}
	if err := tt2.Click("自定义工具栏"); err != nil {
		t.Fatalf("click 自定义工具栏 failed: %v", err)
	}
	if !ov2.Closed() || a2.editor.baseImg == nil || len(a2.editor.annotations) == 0 || !a2.editor.settingsOpen || a2.editor.settingsTab != settingsTabToolbar {
		t.Fatalf("expected annotations preserved in Studio with Toolbar settings open: closed=%v hasImg=%v anns=%d open=%v tab=%q",
			ov2.Closed(), a2.editor.baseImg != nil, len(a2.editor.annotations), a2.editor.settingsOpen, a2.editor.settingsTab)
	}

	// 3. Empty custom list (all 18 items folded) never locks out user and aligns tightly to x1.
	a3 := New()
	a3.SetOverlayAutoHideUndo(true)
	for _, spec := range overlayToolbarItemOrder {
		a3.SetOverlayToolbarItemPinned(spec.ID, false)
	}
	ov3 := NewTestOverlayView(a3, GenerateSampleCanvas(), canvas.ToolSelect)
	tt3 := newFastUITester(ov3.View, 860, 520)
	tt3.Frame()
	if _, ok := tt3.Find("更多"); !ok {
		t.Fatalf("expected 更多 anchor always visible even with empty custom list")
	}
	if _, ok := tt3.Find("取消"); !ok {
		t.Fatalf("expected 取消 anchor always visible even with empty custom list")
	}
	rDone, ok := tt3.Find("完成")
	if !ok {
		t.Fatalf("expected 完成 CTA always visible even with empty custom list")
	}
	if ov3.pane.measuredMainW >= 320 {
		t.Fatalf("expected ultra-slim empty custom bar width < 320, got %.1f", ov3.pane.measuredMainW)
	}
	// Verify narrow bar aligns near selection right edge x1=740 rather than mis-anchored left by legacy 746px fallback.
	if rDone.X+rDone.W < 680 || rDone.X+rDone.W > 756 {
		t.Fatalf("expected narrow bar aligned to selection right edge x1=740, got done right=%.1f", rDone.X+rDone.W)
	}
}

func TestSettingsToolbarTabInteractiveAndPreview(t *testing.T) {
	dumpDir := os.Getenv("KOMA_PREVIEW_DIR")
	a := New()
	ed := NewEditorState(a)
	ed.OpenSettingsTab(settingsTabToolbar)

	tt := newPreviewUITester(ed.View, 1220, 780, dumpDir)
	if !tt.HasText("截屏工具栏预览") || !tt.HasText("预设方案") || !tt.HasText("标注工具") || !tt.HasText("截图操作") {
		t.Fatalf("missing expected Settings Toolbar tab sections, texts=%q", tt.Texts())
	}
	if dumpDir != "" {
		savePreview(t, dumpDir, "v3_07e_settings_toolbar_light.png", tt.Image())
		a.SetDarkMode(true)
		ttDark := newGlassPreviewTester(ed.View, 1220, 780)
		savePreview(t, dumpDir, "v3_08f_settings_toolbar_dark.png", ttDark.Image())

		a.SetOverlayToolbarPreset(OverlayToolbarPresetFull)
		a.SetOverlayAutoHideUndo(false)
		ttFull := newGlassPreviewTester(ed.View, 1220, 780)
		savePreview(t, dumpDir, "v3_08g_settings_toolbar_full_dark.png", ttFull.Image())

		a.ResetOverlayToolbar()
		a.SetDarkMode(false)
		tt.Frame()
	}

	// 1. Switch to 极简 preset.
	if err := tt.Click("极简"); err != nil {
		t.Fatalf("click 极简 preset failed: %v", err)
	}
	if got := a.OverlayToolbarConfig().Preset; got != OverlayToolbarPresetMinimal {
		t.Fatalf("after clicking 极简: preset=%q, want minimal", got)
	}

	// 2. Toggle 序号 on -> transitions to Custom.
	if err := tt.Click("序号"); err != nil {
		t.Fatalf("click 序号 tile failed: %v", err)
	}
	if cfg := a.OverlayToolbarConfig(); cfg.Preset != OverlayToolbarPresetCustom || !cfg.IsPinned(ToolbarItemCounter) {
		t.Fatalf("expected Custom with Counter pinned, got %+v", cfg)
	}

	// 3. Direct manipulation on Live Preview bar: click 预览 矩形 to unpin it.
	if err := tt.Click("预览 矩形"); err != nil {
		t.Fatalf("click 预览 矩形 on preview bar failed: %v", err)
	}
	if a.OverlayToolbarConfig().IsPinned(ToolbarItemRect) {
		t.Fatalf("expected 矩形 unpinned after clicking it in Live Preview bar")
	}

	// 4. Toggle AutoHideUndo on via switch row.
	if err := tt.Click("无标注时隐藏撤销与重做"); err != nil {
		t.Fatalf("click AutoHideUndo switch failed: %v", err)
	}
	if !a.OverlayAutoHideUndo() {
		t.Fatalf("expected AutoHideUndo=true after toggling switch")
	}

	// 5. Reset restores Standard + AutoHideUndo=false.
	if err := tt.Click("恢复默认工具栏"); err != nil {
		t.Fatalf("click 恢复默认工具栏 failed: %v", err)
	}
	if cfg := a.OverlayToolbarConfig(); cfg.Preset != OverlayToolbarPresetStandard || cfg.AutoHideUndo {
		t.Fatalf("expected ResetOverlayToolbar to restore Standard + AutoHideUndo=false, got %+v", cfg)
	}
}

func TestOverlayMorePopoverNoBounceOnBoundaryOrSubBarHide(t *testing.T) {
	// 1. Estimated height must match actual settled height within 1px across all presets
	// so frame-0 placement never underestimates and flips after layout measurement.
	for _, preset := range []OverlayToolbarPreset{
		OverlayToolbarPresetStandard,
		OverlayToolbarPresetMinimal,
		OverlayToolbarPresetFull,
	} {
		a := New()
		a.SetOverlayToolbarPreset(preset)
		ov := NewTestOverlayView(a, makeSolidTestImage(1920, 1080, color.RGBA{R: 32, G: 36, B: 44, A: 255}), canvas.ToolSelect)
		ov.pane.selX0, ov.pane.selY0, ov.pane.selX1, ov.pane.selY1 = 200, 100, 900, 300
		tt := newFastUITester(ov.View, 1920, 1080)
		tt.Frame()
		if err := tt.Click("更多"); err != nil {
			t.Fatalf("preset %s click 更多 failed: %v", preset, err)
		}
		tt.Frame()
		ft, fa := a.OverlayToolbarConfig().FoldedItems(false)
		estH := estimateOverlayMorePopoverHeight(len(ft), len(fa), 1080-32)
		if math.Abs(float64(ov.pane.measuredMoreH-estH)) > 1.0 {
			t.Fatalf("preset %s: estH=%.1f differs from settled measuredMoreH=%.1f", preset, estH, ov.pane.measuredMoreH)
		}
	}

	// 2. At the tightest bottom-edge flip boundary with ReduceMotion=false (Scale: 0.97 entrance),
	// opening, settling, closing, and reopening must never flip below<->above or shrink measuredMoreH.
	t.Run("BoundaryOpenAndReopenWithMotion", func(t *testing.T) {
		for _, y1 := range []float32{594, 596, 598, 600, 605} {
			a := New()
			ov := NewTestOverlayView(a, makeSolidTestImage(1920, 1080, color.RGBA{R: 28, G: 32, B: 40, A: 255}), canvas.ToolSelect)
			ov.pane.selX0, ov.pane.selY0, ov.pane.selX1, ov.pane.selY1 = 200, 300, 900, y1

			var (
				haveSide  bool
				firstSide bool
				flips     int
				minMeasH  float32
			)
			wrapped := func(c *ui.Context) {
				ov.View(c)
				if ov.pane.moreMenuOpen && ov.pane.moreMenuHasSide {
					if !haveSide {
						haveSide = true
						firstSide = ov.pane.moreMenuPlacedBelow
					} else if ov.pane.moreMenuPlacedBelow != firstSide {
						flips++
					}
					if ov.pane.measuredMoreH > 0 && (minMeasH == 0 || ov.pane.measuredMoreH < minMeasH) {
						minMeasH = ov.pane.measuredMoreH
					}
				}
			}
			tt := ui.NewTesterWith(wrapped, 1920, 1080, ui.TesterOptions{
				Preferences: ui.Preferences{ReduceMotion: false, ReduceTransparency: true},
			})
			tt.Advance(500 * time.Millisecond)

			moreRect, ok := tt.Find("更多")
			if !ok {
				t.Fatalf("y1=%.0f: missing 更多 button", y1)
			}
			cx, cy := moreRect.X+moreRect.W/2, moreRect.Y+moreRect.H/2

			// First open + settle animation.
			tt.Press(cx, cy)
			tt.Release(cx, cy)
			for i := 0; i < 20; i++ {
				tt.Advance(16 * time.Millisecond)
			}
			if flips != 0 {
				t.Fatalf("y1=%.0f first open: popover flipped %d times (initial below=%v)", y1, flips, firstSide)
			}
			ft, fa := a.OverlayToolbarConfig().FoldedItems(false)
			estH := estimateOverlayMorePopoverHeight(len(ft), len(fa), 1080-32)
			if minMeasH > 0 && minMeasH < estH-1 {
				t.Fatalf("y1=%.0f: transient scaled bounds polluted measuredMoreH=%.1f (estH=%.1f)", y1, minMeasH, estH)
			}

			// Close via Esc, wait exit animation, reopen at exact same position.
			tt.Key(0, ui.KeyEscape)
			for i := 0; i < 15; i++ {
				tt.Advance(16 * time.Millisecond)
			}
			haveSide = false
			flips = 0
			tt.Press(cx, cy)
			tt.Release(cx, cy)
			for i := 0; i < 20; i++ {
				tt.Advance(16 * time.Millisecond)
			}
			if flips != 0 {
				t.Fatalf("y1=%.0f reopen: popover flipped %d times (initial below=%v)", y1, flips, firstSide)
			}
		}
	})

	// 3. Hiding qq-sub-bar when opening 更多 near the bottom edge must NOT jump qq-main-bar
	// or flip popover placement between frame 0 and frame 1.
	t.Run("ActiveSubBarNearBottomKeepsBarAndPopoverStable", func(t *testing.T) {
		cases := []struct {
			name         string
			viewW, viewH int
			x0, y0       float32
			x1, y1       float32
		}{
			{"1080p_AboveToBelowEdge", 1920, 1080, 200, 700, 900, 980},
			{"1080p_DockedInsideBottom", 1920, 1080, 100, 100, 1800, 1050},
			{"720p150DPI_AboveToBelowEdge", 1280, 720, 100, 300, 800, 620},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				a := New()
				ov := NewTestOverlayView(a, makeSolidTestImage(tc.viewW, tc.viewH, color.RGBA{R: 28, G: 32, B: 40, A: 255}), canvas.ToolRect)
				ov.pane.selX0, ov.pane.selY0, ov.pane.selX1, ov.pane.selY1 = tc.x0, tc.y0, tc.x1, tc.y1

				var (
					haveSide  bool
					firstSide bool
					flips     int
				)
				wrapped := func(c *ui.Context) {
					ov.View(c)
					if ov.pane.moreMenuOpen && ov.pane.moreMenuHasSide {
						if !haveSide {
							haveSide = true
							firstSide = ov.pane.moreMenuPlacedBelow
						} else if ov.pane.moreMenuPlacedBelow != firstSide {
							flips++
						}
					}
				}
				tt := newFastUITester(wrapped, tc.viewW, tc.viewH)
				tt.Frame()
				tt.Frame()

				beforeMore, ok := tt.Find("更多")
				if !ok {
					t.Fatalf("missing 更多 before click")
				}
				if err := tt.Click("更多"); err != nil {
					t.Fatalf("click 更多 failed: %v", err)
				}
				tt.Frame()
				afterMore, ok := tt.Find("更多")
				if !ok {
					t.Fatalf("missing 更多 after click")
				}
				if math.Abs(float64(afterMore.Y-beforeMore.Y)) > 1.0 {
					t.Fatalf("qq-main-bar jumped vertically on 更多 open: beforeY=%.1f afterY=%.1f", beforeMore.Y, afterMore.Y)
				}
				if flips != 0 {
					t.Fatalf("popover flipped %d times while opening 更多", flips)
				}
				// Verify sub-bar yielded immediately and popover stays inside viewport.
				if _, ok := tt.Find("填充"); ok {
					t.Fatalf("expected qq-sub-bar hidden while 更多 is open")
				}
				custRect, ok := tt.Find("自定义工具栏")
				if !ok {
					t.Fatalf("missing 自定义工具栏 inside 更多 popover")
				}
				if custRect.Y < 0 || custRect.Y+custRect.H > float32(tc.viewH) {
					t.Fatalf("popover customize row outside viewport [0,%d]: %+v", tc.viewH, custRect)
				}
			})
		}
	})

	// 4. Side lock holds even if measured height or item count changes while popover stays open.
	t.Run("LockedSideStaysPutOnPinWhileOpen", func(t *testing.T) {
		a := New()
		ov := NewTestOverlayView(a, makeSolidTestImage(1920, 1080, color.RGBA{R: 28, G: 32, B: 40, A: 255}), canvas.ToolSelect)
		// y1=596: space below = 1064 - (596+68) = 400. Standard estH=400 -> fits below initially,
		// test y1=597 (space below = 399 < 400) -> opens ABOVE. Pinning 1 item shrinks height to 368
		// (which WOULD fit below!), yet while open it must stay ABOVE instead of flipping down.
		ov.pane.selX0, ov.pane.selY0, ov.pane.selX1, ov.pane.selY1 = 200, 300, 900, 597
		tt := newFastUITester(ov.View, 1920, 1080)
		tt.Frame()
		if err := tt.Click("更多"); err != nil {
			t.Fatalf("click 更多 failed: %v", err)
		}
		if !ov.pane.moreMenuHasSide || ov.pane.moreMenuPlacedBelow {
			t.Fatalf("expected popover opened ABOVE at y1=597, hasSide=%v below=%v", ov.pane.moreMenuHasSide, ov.pane.moreMenuPlacedBelow)
		}
		if err := tt.Click("固定 序号"); err != nil {
			t.Fatalf("click 固定 序号 failed: %v", err)
		}
		tt.Frame()
		if !ov.pane.moreMenuOpen || ov.pane.moreMenuPlacedBelow {
			t.Fatalf("expected popover to remain locked ABOVE after pinning item while open: open=%v below=%v", ov.pane.moreMenuOpen, ov.pane.moreMenuPlacedBelow)
		}
	})
}
