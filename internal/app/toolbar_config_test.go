package app

import (
	"os"
	"path/filepath"
	"testing"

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
