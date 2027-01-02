package app

import (
	"image"
	"image/color"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"koma/internal/canvas"
)

func TestSettingsPersistenceAndClearedHotkeys(t *testing.T) {
	cfgPath := filepath.Join(t.TempDir(), "settings.json")

	a := New()
	a.SetSettingsPath(cfgPath)

	// Modify area hotkey, clear pin hotkey, toggle dark mode
	if err := a.SetHotkey(HotkeyArea, "Alt+Q"); err != nil {
		t.Fatalf("SetHotkey(area, Alt+Q) failed: %v", err)
	}
	if err := a.SetHotkey(HotkeyPin, ""); err != nil {
		t.Fatalf("SetHotkey(pin, empty) failed: %v", err)
	}
	a.SetDarkMode(true)
	a.SetRedactKeywords("张三, 星辰科技, corp.internal")

	// Duplicate conflict must be rejected
	if err := a.SetHotkey(HotkeyFull, "Alt+Q"); err == nil {
		t.Fatalf("expected conflict error when assigning duplicate Alt+Q")
	}

	// Reload into a fresh App instance and verify cleared "" stays disabled!
	b := New()
	b.SetSettingsPath(cfgPath)
	if err := b.LoadSettings(); err != nil {
		t.Fatalf("LoadSettings failed: %v", err)
	}
	if got := b.Hotkey(HotkeyArea); got != "Alt+Q" {
		t.Fatalf("reloaded HotkeyArea = %q, want Alt+Q", got)
	}
	if got := b.Hotkey(HotkeyPin); got != "" {
		t.Fatalf("reloaded cleared HotkeyPin = %q, want empty string", got)
	}
	if got := b.Hotkey(HotkeyFull); got != DefaultHotkeyFull {
		t.Fatalf("reloaded HotkeyFull = %q, want %q", got, DefaultHotkeyFull)
	}
	if !b.darkMode {
		t.Fatalf("expected reloaded darkMode = true")
	}
	if got := b.RedactKeywords(); got != "张三, 星辰科技, corp.internal" {
		t.Fatalf("reloaded RedactKeywords = %q, want %q", got, "张三, 星辰科技, corp.internal")
	}

	// Reset defaults restores all 4 shortcuts
	if err := b.ResetDefaultHotkeys(); err != nil {
		t.Fatalf("ResetDefaultHotkeys failed: %v", err)
	}
	if b.Hotkey(HotkeyArea) != DefaultHotkeyArea || b.Hotkey(HotkeyPin) != DefaultHotkeyPin {
		t.Fatalf("defaults not restored: area=%q pin=%q", b.Hotkey(HotkeyArea), b.Hotkey(HotkeyPin))
	}
}

func TestParseHotkeyInput(t *testing.T) {
	// Valid modifier + letter
	acc, clear, cancel, ignored, errMsg := ParseHotkeyInput(ui.InputEvent{
		Kind: ui.InputKeyDown, Key: ui.KeyQ, Mods: ui.Ctrl | ui.Alt,
	})
	if acc != "Ctrl+Alt+Q" || clear || cancel || ignored || errMsg != "" {
		t.Fatalf("Ctrl+Alt+Q got acc=%q clear=%v cancel=%v ignored=%v err=%q", acc, clear, cancel, ignored, errMsg)
	}

	// Standalone F4 allowed
	acc, _, _, ignored, errMsg = ParseHotkeyInput(ui.InputEvent{
		Kind: ui.InputKeyDown, Key: ui.KeyF4,
	})
	if acc != "F4" || ignored || errMsg != "" {
		t.Fatalf("F4 got acc=%q ignored=%v err=%q", acc, ignored, errMsg)
	}

	// Standalone PrintScreen allowed via physical code on both KeyDown and KeyUp
	// (Windows only delivers WM_KEYUP / WM_SYSKEYUP for VK_SNAPSHOT).
	for _, kind := range []ui.InputKind{ui.InputKeyDown, ui.InputKeyUp} {
		acc, _, _, ignored, errMsg = ParseHotkeyInput(ui.InputEvent{
			Kind: kind, Code: ui.CodePrintScreen,
		})
		if acc != "PrintScreen" || ignored || errMsg != "" {
			t.Fatalf("PrintScreen(%v) got acc=%q ignored=%v err=%q", kind, acc, ignored, errMsg)
		}
		acc, _, _, ignored, errMsg = ParseHotkeyInput(ui.InputEvent{
			Kind: kind, Code: ui.CodePrintScreen, Mods: ui.Alt,
		})
		if acc != "Alt+PrintScreen" || ignored || errMsg != "" {
			t.Fatalf("Alt+PrintScreen(%v) got acc=%q ignored=%v err=%q", kind, acc, ignored, errMsg)
		}
	}

	// Non-PrintScreen KeyUp events must still be ignored.
	_, _, _, ignored, errMsg = ParseHotkeyInput(ui.InputEvent{
		Kind: ui.InputKeyUp, Key: ui.KeyA, Mods: ui.Ctrl,
	})
	if !ignored || errMsg != "" {
		t.Fatalf("expected Ctrl+A KeyUp to be ignored, got ignored=%v err=%q", ignored, errMsg)
	}

	// Bare letter rejected
	_, _, _, _, errMsg = ParseHotkeyInput(ui.InputEvent{
		Kind: ui.InputKeyDown, Key: ui.KeyA,
	})
	if errMsg == "" {
		t.Fatalf("expected error for bare letter key A")
	}

	// Bare Shift+A rejected
	_, _, _, _, errMsg = ParseHotkeyInput(ui.InputEvent{
		Kind: ui.InputKeyDown, Key: ui.KeyA, Mods: ui.Shift,
	})
	if errMsg == "" {
		t.Fatalf("expected error for Shift+A without Ctrl/Alt/Win")
	}

	// Bare Backspace clears shortcut
	_, clear, _, _, _ = ParseHotkeyInput(ui.InputEvent{
		Kind: ui.InputKeyDown, Key: ui.KeyBackspace,
	})
	if !clear {
		t.Fatalf("expected Backspace to request clear")
	}

	// Bare Escape cancels recording
	_, _, cancel, _, _ = ParseHotkeyInput(ui.InputEvent{
		Kind: ui.InputKeyDown, Key: ui.KeyEscape,
	})
	if !cancel {
		t.Fatalf("expected Escape to request cancel")
	}

	// Standalone modifier ignored
	_, _, _, ignored, _ = ParseHotkeyInput(ui.InputEvent{
		Kind: ui.InputKeyDown, Code: ui.CodeControlLeft, Mods: ui.Ctrl,
	})
	if !ignored {
		t.Fatalf("expected standalone Ctrl press to be ignored")
	}
}

func TestOpenAtLoginStateHeadless(t *testing.T) {
	a := New()
	if a.OpenAtLogin() {
		t.Fatalf("expected OpenAtLogin initially false")
	}
	if err := a.SetOpenAtLogin(true); err != nil {
		t.Fatalf("SetOpenAtLogin(true) failed: %v", err)
	}
	if !a.OpenAtLogin() {
		t.Fatalf("expected OpenAtLogin true after enable")
	}
	if err := a.SetOpenAtLogin(false); err != nil {
		t.Fatalf("SetOpenAtLogin(false) failed: %v", err)
	}
	if a.OpenAtLogin() {
		t.Fatalf("expected OpenAtLogin false after disable")
	}
}

func TestUpdaterStateAndSettingsControlsHeadless(t *testing.T) {
	a := New()
	if v := a.AppVersion(); v == "" {
		t.Fatalf("expected non-empty AppVersion")
	}
	if !a.AutomaticUpdateChecks() {
		t.Fatalf("expected AutomaticUpdateChecks initially true")
	}
	if got := a.trayUpdateLabel(); got != "检查更新…" {
		t.Fatalf("initial trayUpdateLabel = %q, want 检查更新…", got)
	}

	checks := 0
	a.SetTestUpdateState("", func() { checks++ })

	ed := NewEditorState(a)
	ed.OpenSettings()
	tt := newFastUITester(ed.View, 1220, 780)

	if !tt.HasText("v" + a.AppVersion()) {
		t.Fatalf("expected current version v%s in settings sheet, got %q", a.AppVersion(), tt.Texts())
	}
	if err := tt.Click("自动检查更新"); err != nil {
		t.Fatalf("click 自动检查更新 switch failed: %v", err)
	}
	if a.AutomaticUpdateChecks() {
		t.Fatalf("expected AutomaticUpdateChecks() == false after toggling off")
	}
	if err := tt.Click("检查更新"); err != nil {
		t.Fatalf("click 检查更新 failed: %v", err)
	}
	if checks != 1 {
		t.Fatalf("expected CheckForUpdates callback count = 1, got %d", checks)
	}

	// Simulate an available update discovered by a background check
	a.SetTestUpdateState("v0.3.0", func() { checks++ })
	if got := a.AvailableUpdate(); got != "0.3.0" {
		t.Fatalf("AvailableUpdate = %q, want 0.3.0", got)
	}
	if got := a.trayUpdateLabel(); got != "发现新版本 v0.3.0…" {
		t.Fatalf("trayUpdateLabel with update = %q, want 发现新版本 v0.3.0…", got)
	}
	tt.Frame()
	if !tt.HasText("新版本 v0.3.0") {
		t.Fatalf("expected 新版本 v0.3.0 badge in settings sheet, got %q", tt.Texts())
	}
	if err := tt.Click("立即更新"); err != nil {
		t.Fatalf("click 立即更新 failed: %v", err)
	}
	if checks != 2 {
		t.Fatalf("expected CheckForUpdates callback count = 2, got %d", checks)
	}
}

func TestSettingsSelectControlsHeadless(t *testing.T) {
	a := New()
	a.SetSettingsPath(filepath.Join(t.TempDir(), "settings.json"))
	a.SetOCRDataDir(t.TempDir())

	ed := NewEditorState(a)
	ed.OpenSettings()
	tt := newFastUITester(ed.View, 1220, 780)

	// 1. Appearance Select: defaults to 跟随系统, open and switch 跟随系统 -> 深色 -> 跟随系统
	if got := a.ThemeMode(); got != ThemeModeSystem {
		t.Fatalf("expected initial ThemeMode == ThemeModeSystem, got %q", got)
	}
	if err := tt.Click("选择外观"); err != nil {
		t.Fatalf("click 选择外观 failed: %v", err)
	}
	if !tt.HasText("跟随系统") || !tt.HasText("浅色") || !tt.HasText("深色") {
		t.Fatalf("expected 跟随系统/浅色/深色 options after opening 外观 select, got %q", tt.Texts())
	}
	if err := tt.Click("深色"); err != nil {
		t.Fatalf("click 深色 option failed: %v", err)
	}
	if a.ThemeMode() != ThemeModeDark || !a.IsDarkMode() {
		t.Fatalf("expected ThemeModeDark / dark=true after selecting 深色, got mode=%q dark=%v", a.ThemeMode(), a.IsDarkMode())
	}

	// Switch back to 跟随系统 and verify OS theme changes propagate live
	if err := tt.Click("选择外观"); err != nil {
		t.Fatalf("re-open 选择外观 failed: %v", err)
	}
	if err := tt.Click("跟随系统"); err != nil {
		t.Fatalf("click 跟随系统 option failed: %v", err)
	}
	if a.ThemeMode() != ThemeModeSystem || a.IsDarkMode() {
		t.Fatalf("expected ThemeModeSystem / light when systemDark=false, got mode=%q dark=%v", a.ThemeMode(), a.IsDarkMode())
	}
	a.SetSystemDarkForTest(true)
	if !a.IsDarkMode() {
		t.Fatalf("expected IsDarkMode() == true when system switches dark in ThemeModeSystem")
	}
	a.SetSystemDarkForTest(false)
	if a.IsDarkMode() {
		t.Fatalf("expected IsDarkMode() == false when system switches light in ThemeModeSystem")
	}

	// 2. Escape closes ONLY an open Select popup, keeping the Settings sheet open
	if err := tt.Click("选择外观"); err != nil {
		t.Fatalf("re-open 选择外观 failed: %v", err)
	}
	if !ed.anySettingsSelectOpen() {
		t.Fatalf("expected anySettingsSelectOpen() == true")
	}
	tt.Key(0, ui.KeyEscape)
	if ed.anySettingsSelectOpen() {
		t.Fatalf("expected Escape to close open Select popup")
	}
	if !ed.SettingsOpen() {
		t.Fatalf("expected Settings sheet to stay open after Escape dismissed Select popup")
	}

	// 3. Default Format Select: switch PNG -> JPEG
	if err := tt.Click("选择默认格式"); err != nil {
		t.Fatalf("click 选择默认格式 failed: %v", err)
	}
	if err := tt.Click("JPEG"); err != nil {
		t.Fatalf("click JPEG option failed: %v", err)
	}
	if got := a.SaveFormat(); got != SaveFormatJPEG {
		t.Fatalf("SaveFormat() = %q, want %q", got, SaveFormatJPEG)
	}

	// 4. OCR Engine Select: opens and lists 系统原生 + PP-OCRv6 (with 需下载 badge when uninstalled)
	if err := tt.Click("选择识别引擎"); err != nil {
		t.Fatalf("click 选择识别引擎 failed: %v", err)
	}
	if !tt.HasText("需下载") {
		t.Fatalf("expected 需下载 badge for uninstalled PP-OCRv6 option, got %q", tt.Texts())
	}
	tt.Key(0, ui.KeyEscape)

	// Second Escape (no select open) closes the Settings sheet
	tt.Key(0, ui.KeyEscape)
	if ed.SettingsOpen() {
		t.Fatalf("expected Escape with no open select to close Settings sheet")
	}
}

func TestThemeModeSystemPersistenceAndLegacyMigration(t *testing.T) {
	dir := t.TempDir()

	// 1. Persisting ThemeModeSystem round-trips cleanly and follows OS theme
	cfgSystem := filepath.Join(dir, "system.json")
	a := New()
	a.SetSettingsPath(cfgSystem)
	a.SetThemeMode(ThemeModeSystem)

	b := New()
	b.SetSettingsPath(cfgSystem)
	if err := b.LoadSettings(); err != nil {
		t.Fatalf("LoadSettings(system): %v", err)
	}
	if b.ThemeMode() != ThemeModeSystem {
		t.Fatalf("reloaded ThemeMode = %q, want system", b.ThemeMode())
	}
	b.SetSystemDarkForTest(true)
	if !b.IsDarkMode() {
		t.Fatalf("expected ThemeModeSystem to follow system dark=true")
	}
	// Quick toggle switches to explicit opposite mode and stops following system
	b.ToggleDarkMode()
	if b.ThemeMode() != ThemeModeLight || b.IsDarkMode() {
		t.Fatalf("after ToggleDarkMode from system-dark: mode=%q dark=%v, want light/false", b.ThemeMode(), b.IsDarkMode())
	}
	b.SetSystemDarkForTest(true)
	if b.IsDarkMode() {
		t.Fatalf("explicit ThemeModeLight must ignore system dark changes")
	}

	// 2. Legacy settings.json with only dark_mode migrates cleanly to light/dark
	cfgLegacy := filepath.Join(dir, "legacy.json")
	if err := os.WriteFile(cfgLegacy, []byte(`{"dark_mode": true}`), 0o644); err != nil {
		t.Fatalf("write legacy settings: %v", err)
	}
	c := New()
	c.SetSettingsPath(cfgLegacy)
	if err := c.LoadSettings(); err != nil {
		t.Fatalf("LoadSettings(legacy): %v", err)
	}
	if c.ThemeMode() != ThemeModeDark || !c.IsDarkMode() {
		t.Fatalf("legacy dark_mode=true migrated to mode=%q dark=%v, want dark/true", c.ThemeMode(), c.IsDarkMode())
	}
}

func TestHotkeyOCRPersistenceMigrationAndUI(t *testing.T) {
	dir := t.TempDir()

	// 1. Default OCR hotkey round-trips, enforces conflicts, clears cleanly, and resets.
	cfgPath := filepath.Join(dir, "ocr_hotkeys.json")
	a := New()
	a.SetSettingsPath(cfgPath)
	if got := a.Hotkey(HotkeyOCR); got != DefaultHotkeyOCR {
		t.Fatalf("default HotkeyOCR = %q, want %q", got, DefaultHotkeyOCR)
	}
	if err := a.SetHotkey(HotkeyOCR, "Alt+Shift+O"); err != nil {
		t.Fatalf("SetHotkey(HotkeyOCR, Alt+Shift+O) failed: %v", err)
	}
	if err := a.SetHotkey(HotkeyArea, "Alt+Shift+O"); err == nil {
		t.Fatalf("expected conflict error when assigning duplicate Alt+Shift+O to HotkeyArea")
	}

	b := New()
	b.SetSettingsPath(cfgPath)
	if err := b.LoadSettings(); err != nil {
		t.Fatalf("LoadSettings failed: %v", err)
	}
	if got := b.Hotkey(HotkeyOCR); got != "Alt+Shift+O" {
		t.Fatalf("reloaded HotkeyOCR = %q, want Alt+Shift+O", got)
	}

	if err := b.SetHotkey(HotkeyOCR, ""); err != nil {
		t.Fatalf("SetHotkey(HotkeyOCR, empty) failed: %v", err)
	}
	c := New()
	c.SetSettingsPath(cfgPath)
	if err := c.LoadSettings(); err != nil {
		t.Fatalf("LoadSettings(cleared) failed: %v", err)
	}
	if got := c.Hotkey(HotkeyOCR); got != "" {
		t.Fatalf("reloaded cleared HotkeyOCR = %q, want empty", got)
	}
	if err := c.ResetDefaultHotkeys(); err != nil {
		t.Fatalf("ResetDefaultHotkeys failed: %v", err)
	}
	if got := c.Hotkey(HotkeyOCR); got != DefaultHotkeyOCR {
		t.Fatalf("reset HotkeyOCR = %q, want %q", got, DefaultHotkeyOCR)
	}

	// 2. Legacy settings.json migration: if user already bound DefaultHotkeyOCR to another action,
	// missing hotkey_ocr must NOT collide with their existing shortcut.
	conflictCfg := filepath.Join(dir, "legacy_conflict.json")
	if err := os.WriteFile(conflictCfg, []byte(`{"hotkey_area": "`+DefaultHotkeyOCR+`"}`), 0o644); err != nil {
		t.Fatalf("write legacy conflict config: %v", err)
	}
	d := New()
	d.SetSettingsPath(conflictCfg)
	if err := d.LoadSettings(); err != nil {
		t.Fatalf("LoadSettings(legacy conflict): %v", err)
	}
	if d.Hotkey(HotkeyArea) != DefaultHotkeyOCR || d.Hotkey(HotkeyOCR) != "" {
		t.Fatalf("legacy conflict migration failed: area=%q ocr=%q", d.Hotkey(HotkeyArea), d.Hotkey(HotkeyOCR))
	}

	// 3. Legacy settings.json without conflict keeps DefaultHotkeyOCR ready out of the box.
	cleanCfg := filepath.Join(dir, "legacy_clean.json")
	if err := os.WriteFile(cleanCfg, []byte(`{"hotkey_area": "Alt+Shift+S", "hotkey_long": ""}`), 0o644); err != nil {
		t.Fatalf("write legacy clean config: %v", err)
	}
	e := New()
	e.SetSettingsPath(cleanCfg)
	if err := e.LoadSettings(); err != nil {
		t.Fatalf("LoadSettings(legacy clean): %v", err)
	}
	if e.Hotkey(HotkeyArea) != "Alt+Shift+S" || e.Hotkey(HotkeyLong) != "" || e.Hotkey(HotkeyOCR) != DefaultHotkeyOCR {
		t.Fatalf("legacy clean migration failed: area=%q long=%q ocr=%q", e.Hotkey(HotkeyArea), e.Hotkey(HotkeyLong), e.Hotkey(HotkeyOCR))
	}

	// 4. Headless UI test: open Shortcuts tab directly via F1, record and clear HotkeyOCR.
	ed := NewEditorState(e)
	tt := newFastUITester(ed.View, 1220, 780)
	tt.Key(0, ui.KeyF1)
	if !ed.SettingsOnShortcutsTab() {
		t.Fatalf("expected F1 to open Settings directly on Shortcuts tab")
	}
	if err := tt.Click("修改文字识别快捷键"); err != nil {
		t.Fatalf("click 修改文字识别快捷键 failed: %v", err)
	}
	if ed.RecordingHotkey() != HotkeyOCR {
		t.Fatalf("expected RecordingHotkey() == HotkeyOCR, got %q", ed.RecordingHotkey())
	}
	tt.Key(ui.Alt|ui.Shift, ui.KeyO)
	if got := e.Hotkey(HotkeyOCR); got != "Alt+Shift+O" {
		t.Fatalf("after recording Alt+Shift+O, HotkeyOCR = %q, want Alt+Shift+O", got)
	}
	if err := tt.Click("清除文字识别快捷键"); err != nil {
		t.Fatalf("click 清除文字识别快捷键 failed: %v", err)
	}
	if got := e.Hotkey(HotkeyOCR); got != "" {
		t.Fatalf("after clearing, HotkeyOCR = %q, want empty", got)
	}
}

func TestOCRCaptureModeAutoStartsLiveOCR(t *testing.T) {
	a := New()
	a.SetOCRDataDir(t.TempDir())
	img := GenerateSampleCanvas()
	ov := NewTestOCROverlayView(a, img)
	tt := newFastUITester(ov.View, 860, 520)

	if ov.HasSelection() || ov.LiveOCRActive() {
		t.Fatalf("expected fresh OCR capture overlay to start unselected and idle")
	}
	tt.Press(120, 80)
	tt.Move(460, 260)
	tt.Release(460, 260)
	if !ov.HasSelection() {
		t.Fatalf("expected drag in OCR capture mode to create selection")
	}
	if !ov.LiveOCRActive() {
		t.Fatalf("expected releasing drag in OCR capture mode to start Live Text OCR automatically")
	}
}

func TestLocalOCRShortcutCodecConflictPersistenceAndUI(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "local_ocr.json")

	// 1. parseAcceleratorCanonical & ParseLocalShortcutInput
	mods, key, canon, ok := parseAcceleratorCanonical("Shift+C")
	if !ok || mods != ui.Shift || key != ui.KeyC || canon != "Shift+C" {
		t.Fatalf("parseAcceleratorCanonical(Shift+C) = (%v, %v, %q, %v), want (Shift, KeyC, Shift+C, true)", mods, key, canon, ok)
	}
	mods, key, canon, ok = parseAcceleratorCanonical("f")
	if !ok || mods != 0 || key != ui.KeyF || canon != "F" {
		t.Fatalf("parseAcceleratorCanonical(f) = (%v, %v, %q, %v), want (0, KeyF, F, true)", mods, key, canon, ok)
	}
	mods, key, canon, ok = parseAcceleratorCanonical("F2")
	if !ok || mods != 0 || key != ui.KeyF2 || canon != "F2" {
		t.Fatalf("parseAcceleratorCanonical(F2) = (%v, %v, %q, %v), want (0, KeyF2, F2, true)", mods, key, canon, ok)
	}
	if _, _, _, ok := parseAcceleratorCanonical("PrintScreen"); ok {
		t.Fatalf("expected parseAcceleratorCanonical(PrintScreen) to fail for local ui.Key matching")
	}

	acc, clear, cancel, ignored, errMsg := ParseLocalShortcutInput(ui.InputEvent{
		Kind: ui.InputKeyDown, Key: ui.KeyF,
	})
	if acc != "F" || clear || cancel || ignored || errMsg != "" {
		t.Fatalf("solo F got acc=%q clear=%v cancel=%v ignored=%v err=%q", acc, clear, cancel, ignored, errMsg)
	}
	acc, _, _, ignored, errMsg = ParseLocalShortcutInput(ui.InputEvent{
		Kind: ui.InputKeyDown, Key: ui.KeyC, Mods: ui.Shift,
	})
	if acc != "Shift+C" || ignored || errMsg != "" {
		t.Fatalf("Shift+C got acc=%q ignored=%v err=%q", acc, ignored, errMsg)
	}
	_, _, _, _, errMsg = ParseLocalShortcutInput(ui.InputEvent{
		Kind: ui.InputKeyDown, Code: ui.CodePrintScreen,
	})
	if errMsg == "" {
		t.Fatalf("expected error for unsupported PrintScreen local shortcut")
	}
	_, clear, _, _, _ = ParseLocalShortcutInput(ui.InputEvent{Kind: ui.InputKeyDown, Key: ui.KeyBackspace})
	if !clear {
		t.Fatalf("expected Backspace to clear local shortcut")
	}
	_, _, cancel, _, _ = ParseLocalShortcutInput(ui.InputEvent{Kind: ui.InputKeyDown, Key: ui.KeyEscape})
	if !cancel {
		t.Fatalf("expected Escape to cancel local shortcut recording")
	}

	// 2. Defaults, conflicts, and persistence
	a := New()
	a.SetSettingsPath(cfgPath)
	if got := a.LocalShortcut(LocalActionOCR); got != DefaultLocalOCR {
		t.Fatalf("default LocalShortcut(LocalActionOCR) = %q, want %q", got, DefaultLocalOCR)
	}
	if a.OCRAutoCopy() {
		t.Fatalf("expected default OCRAutoCopy() == false")
	}

	// Built-in tool, other local action, & global conflicts must be rejected
	for _, bad := range []string{"O", "C", "R", "Enter", primaryModAcc + "+C", "Shift+X", DefaultLocalPin, "L", "E", "W", DefaultHotkeyArea, DefaultHotkeyOCR} {
		if err := a.SetLocalShortcut(LocalActionOCR, bad); err == nil {
			t.Fatalf("expected SetLocalShortcut(LocalActionOCR, %q) to reject conflicting shortcut", bad)
		}
	}

	// Valid single key & modifier combos succeed across multiple local actions, and global hotkeys cannot hijack them
	if err := a.SetLocalShortcut(LocalActionOCR, "Alt+Shift+F"); err != nil {
		t.Fatalf("SetLocalShortcut(LocalActionOCR, Alt+Shift+F) failed: %v", err)
	}
	if err := a.SetHotkey(HotkeyArea, "Alt+Shift+F"); err == nil {
		t.Fatalf("expected SetHotkey(HotkeyArea, Alt+Shift+F) to reject collision with local OCR shortcut")
	}
	if err := a.SetLocalShortcut(LocalActionOCR, "J"); err != nil {
		t.Fatalf("SetLocalShortcut(LocalActionOCR, J) failed: %v", err)
	}
	if err := a.SetLocalShortcut(LocalActionPin, "Q"); err != nil {
		t.Fatalf("SetLocalShortcut(LocalActionPin, Q) failed: %v", err)
	}
	a.SetOCRAutoCopy(true)

	// Reload verifies sparse local_shortcuts round-trip persistence
	b := New()
	b.SetSettingsPath(cfgPath)
	if err := b.LoadSettings(); err != nil {
		t.Fatalf("LoadSettings failed: %v", err)
	}
	if got := b.LocalShortcut(LocalActionOCR); got != "J" {
		t.Fatalf("reloaded LocalShortcut(LocalActionOCR) = %q, want J", got)
	}
	if got := b.LocalShortcut(LocalActionPin); got != "Q" {
		t.Fatalf("reloaded LocalActionPin = %q, want Q", got)
	}
	if got := b.LocalShortcut(LocalActionEditStudio); got != DefaultLocalEditStudio {
		t.Fatalf("reloaded unmodified LocalActionEditStudio = %q, want %q", got, DefaultLocalEditStudio)
	}
	if !b.OCRAutoCopy() {
		t.Fatalf("expected reloaded OCRAutoCopy() == true")
	}

	// Clearing local OCR shortcut persists "" across restarts
	if err := b.SetLocalShortcut(LocalActionOCR, ""); err != nil {
		t.Fatalf("SetLocalShortcut(LocalActionOCR, empty) failed: %v", err)
	}
	c := New()
	c.SetSettingsPath(cfgPath)
	if err := c.LoadSettings(); err != nil {
		t.Fatalf("LoadSettings(cleared) failed: %v", err)
	}
	if got := c.LocalShortcut(LocalActionOCR); got != "" {
		t.Fatalf("reloaded cleared LocalShortcut(LocalActionOCR) = %q, want empty", got)
	}

	// Legacy settings.json with old shortcut_ocr migrates cleanly into local_shortcuts
	legacyOCR := filepath.Join(dir, "legacy_shortcut_ocr.json")
	if err := os.WriteFile(legacyOCR, []byte(`{"shortcut_ocr": "Alt+O"}`), 0o644); err != nil {
		t.Fatalf("write legacy shortcut_ocr config: %v", err)
	}
	leg := New()
	leg.SetSettingsPath(legacyOCR)
	if err := leg.LoadSettings(); err != nil {
		t.Fatalf("LoadSettings(legacy shortcut_ocr) failed: %v", err)
	}
	if got := leg.LocalShortcut(LocalActionOCR); got != "Alt+O" {
		t.Fatalf("migrated legacy shortcut_ocr = %q, want Alt+O", got)
	}

	// Legacy settings.json without shortcut_ocr / local_shortcuts keeps defaults
	legacyCfg := filepath.Join(dir, "legacy_no_local_ocr.json")
	if err := os.WriteFile(legacyCfg, []byte(`{"hotkey_area": "Alt+Q"}`), 0o644); err != nil {
		t.Fatalf("write legacy config: %v", err)
	}
	d := New()
	d.SetSettingsPath(legacyCfg)
	if err := d.LoadSettings(); err != nil {
		t.Fatalf("LoadSettings(legacy) failed: %v", err)
	}
	if d.LocalShortcut(LocalActionOCR) != DefaultLocalOCR || d.OCRAutoCopy() {
		t.Fatalf("legacy migration got shortcut=%q autoCopy=%v, want %q / false", d.LocalShortcut(LocalActionOCR), d.OCRAutoCopy(), DefaultLocalOCR)
	}

	// Legacy settings.json where user previously bound OCR to "F" before strip_frame existed:
	// upgrading must NOT hijack "F" away from OCR.
	legacyConflictF := filepath.Join(dir, "legacy_ocr_f.json")
	if err := os.WriteFile(legacyConflictF, []byte(`{"local_shortcuts": {"ocr": "F"}}`), 0o644); err != nil {
		t.Fatalf("write legacy_ocr_f config: %v", err)
	}
	legF := New()
	legF.SetSettingsPath(legacyConflictF)
	if err := legF.LoadSettings(); err != nil {
		t.Fatalf("LoadSettings(legacy_ocr_f) failed: %v", err)
	}
	if legF.LocalShortcut(LocalActionOCR) != "F" || legF.LocalShortcut(LocalActionStripFrame) != "" {
		t.Fatalf("legacy F collision got ocr=%q strip=%q, want F / empty", legF.LocalShortcut(LocalActionOCR), legF.LocalShortcut(LocalActionStripFrame))
	}

	// 3. Headless Settings 2-tab + F1 / ? shortcut jump UI test
	ed := NewEditorState(d)
	tt := newFastUITester(ed.View, 1220, 780)
	// Clicking bottom-right "?" button opens Settings directly on Shortcuts tab
	if err := tt.Click("快捷键"); err != nil {
		t.Fatalf("click bottom-right 快捷键 button failed: %v", err)
	}
	if !ed.SettingsOnShortcutsTab() {
		t.Fatalf("expected clicking ? button to open Settings on Shortcuts tab")
	}
	if err := tt.Click("修改提取文字快捷键"); err != nil {
		t.Fatalf("click 修改提取文字快捷键 failed: %v", err)
	}
	if ed.RecordingLocalAction() != LocalActionOCR {
		t.Fatalf("expected RecordingLocalAction() == LocalActionOCR, got %q", ed.RecordingLocalAction())
	}
	tt.Key(0, ui.KeyJ)
	if got := d.LocalShortcut(LocalActionOCR); got != "J" {
		t.Fatalf("after recording solo J, LocalShortcut(LocalActionOCR) = %q, want J", got)
	}

	// Switch to 常规 tab and toggle 识别后自动复制
	if err := tt.Click("常规"); err != nil {
		t.Fatalf("click 常规 tab failed: %v", err)
	}
	if ed.SettingsOnShortcutsTab() {
		t.Fatalf("expected Settings to be on General tab")
	}
	if err := tt.Click("识别后自动复制"); err != nil {
		t.Fatalf("click 识别后自动复制 switch failed: %v", err)
	}
	if !d.OCRAutoCopy() {
		t.Fatalf("expected OCRAutoCopy() == true after toggling switch")
	}

	// F1 switches directly back to Shortcuts tab, clear & reset local defaults
	tt.Key(0, ui.KeyF1)
	if !ed.SettingsOnShortcutsTab() {
		t.Fatalf("expected F1 to jump back to Shortcuts tab")
	}
	if err := tt.Click("清除提取文字快捷键"); err != nil {
		t.Fatalf("click 清除提取文字快捷键 failed: %v", err)
	}
	if got := d.LocalShortcut(LocalActionOCR); got != "" {
		t.Fatalf("after clearing, LocalShortcut(LocalActionOCR) = %q, want empty", got)
	}
	if err := tt.Click("恢复选区默认"); err != nil {
		t.Fatalf("click 恢复选区默认 failed: %v", err)
	}
	if got := d.LocalShortcut(LocalActionOCR); got != DefaultLocalOCR {
		t.Fatalf("after 恢复选区默认, LocalShortcut(LocalActionOCR) = %q, want %q", got, DefaultLocalOCR)
	}
	// Second F1 toggles Settings closed
	tt.Key(0, ui.KeyF1)
	if ed.SettingsOpen() {
		t.Fatalf("expected second F1 to close Settings sheet")
	}
}

func TestSettingsTabSwitchKeepsHeaderYStable(t *testing.T) {
	a := New()
	ed := NewEditorState(a)
	ed.OpenSettings()
	tt := newFastUITester(ed.View, 1220, 780)

	genTab, ok := tt.Find("常规")
	if !ok {
		t.Fatalf("expected 常规 tab in Settings header")
	}
	yGeneral := genTab.Y

	if err := tt.Click("快捷键"); err != nil {
		t.Fatalf("click 快捷键 tab failed: %v", err)
	}
	tt.Frame()
	genTabAfter, ok := tt.Find("常规")
	if !ok {
		t.Fatalf("expected 常规 tab after switching to Shortcuts")
	}
	if diff := genTabAfter.Y - yGeneral; diff < -0.5 || diff > 0.5 {
		t.Fatalf("Settings tab header jumped vertically on tab switch: general Y=%.2f shortcuts Y=%.2f (delta=%.2f)", yGeneral, genTabAfter.Y, diff)
	}
}

func TestNumpadHotkeyInputDisplayPersistenceAndUI(t *testing.T) {
	// 1. Numpad digits (NumLock on) map to Num0..Num9 instead of top-row 0..9
	digitCodes := []struct {
		code ui.KeyCode
		key  ui.Key
		want string
	}{
		{ui.CodeNumpad0, ui.Key0, "Ctrl+Num0"},
		{ui.CodeNumpad1, ui.Key1, "Ctrl+Num1"},
		{ui.CodeNumpad2, ui.Key2, "Ctrl+Num2"},
		{ui.CodeNumpad3, ui.Key3, "Ctrl+Num3"},
		{ui.CodeNumpad4, ui.Key4, "Ctrl+Num4"},
		{ui.CodeNumpad5, ui.Key5, "Ctrl+Num5"},
		{ui.CodeNumpad6, ui.Key6, "Ctrl+Num6"},
		{ui.CodeNumpad7, ui.Key7, "Ctrl+Num7"},
		{ui.CodeNumpad8, ui.Key8, "Ctrl+Num8"},
		{ui.CodeNumpad9, ui.Key9, "Ctrl+Num9"},
	}
	for _, tc := range digitCodes {
		acc, clear, cancel, ignored, errMsg := ParseHotkeyInput(ui.InputEvent{
			Kind: ui.InputKeyDown, Key: tc.key, Code: tc.code, Mods: ui.Ctrl,
		})
		if acc != tc.want || clear || cancel || ignored || errMsg != "" {
			t.Fatalf("ParseHotkeyInput(%v) = (acc=%q clear=%v cancel=%v ignored=%v err=%q), want %q",
				tc.code, acc, clear, cancel, ignored, errMsg, tc.want)
		}
	}

	// 2. Numpad operators & decimal (including RawKeyPressed keys with KeyUnknown)
	opCases := []struct {
		ev   ui.InputEvent
		want string
	}{
		{ui.InputEvent{Kind: ui.InputKeyDown, Code: ui.CodeNumpadAdd, Mods: ui.Ctrl}, "Ctrl+NumAdd"},
		{ui.InputEvent{Kind: ui.InputKeyDown, Code: ui.CodeNumpadMultiply, Mods: ui.Alt}, "Alt+NumMult"},
		{ui.InputEvent{Kind: ui.InputKeyDown, Key: ui.KeyMinus, Code: ui.CodeNumpadSubtract, Mods: ui.Ctrl}, "Ctrl+NumSub"},
		{ui.InputEvent{Kind: ui.InputKeyDown, Key: ui.KeySlash, Code: ui.CodeNumpadDivide, Mods: ui.Ctrl | ui.Shift}, "Ctrl+Shift+NumDiv"},
		{ui.InputEvent{Kind: ui.InputKeyDown, Key: ui.KeyPeriod, Code: ui.CodeNumpadDecimal, Mods: ui.Ctrl}, "Ctrl+NumDec"},
		{ui.InputEvent{Kind: ui.InputKeyDown, Key: ui.KeyUnknown, Code: ui.CodeNumpad5, Mods: ui.Alt}, "Alt+Num5"},
	}
	for _, tc := range opCases {
		acc, clear, cancel, ignored, errMsg := ParseHotkeyInput(tc.ev)
		if acc != tc.want || clear || cancel || ignored || errMsg != "" {
			t.Fatalf("ParseHotkeyInput(%+v) = (acc=%q clear=%v cancel=%v ignored=%v err=%q), want %q",
				tc.ev, acc, clear, cancel, ignored, errMsg, tc.want)
		}
	}

	// 3. Bare numpad keys require Ctrl/Alt/Win (not silently ignored; NumLock-on decimal does not clear)
	for _, ev := range []ui.InputEvent{
		{Kind: ui.InputKeyDown, Key: ui.Key1, Code: ui.CodeNumpad1},
		{Kind: ui.InputKeyDown, Code: ui.CodeNumpadAdd},
		{Kind: ui.InputKeyDown, Code: ui.CodeNumpadMultiply},
		{Kind: ui.InputKeyDown, Key: ui.KeyPeriod, Code: ui.CodeNumpadDecimal},
	} {
		_, clear, cancel, ignored, errMsg := ParseHotkeyInput(ev)
		if clear || cancel || ignored || errMsg == "" {
			t.Fatalf("expected modifier error for bare numpad %+v, got clear=%v cancel=%v ignored=%v err=%q",
				ev, clear, cancel, ignored, errMsg)
		}
	}

	// 4. NumLock off / Shift-inverted numpad navigation keys map to the actual VK Windows emits
	acc, _, _, ignored, errMsg := ParseHotkeyInput(ui.InputEvent{
		Kind: ui.InputKeyDown, Key: ui.KeyEnd, Code: ui.CodeNumpad1, Mods: ui.Ctrl,
	})
	if acc != "Ctrl+End" || ignored || errMsg != "" {
		t.Fatalf("NumLock-off Ctrl+Numpad1 got acc=%q ignored=%v err=%q, want Ctrl+End", acc, ignored, errMsg)
	}
	acc, _, _, ignored, errMsg = ParseHotkeyInput(ui.InputEvent{
		Kind: ui.InputKeyDown, Key: ui.KeyDelete, Code: ui.CodeNumpadDecimal, Mods: ui.Ctrl,
	})
	if acc != "Ctrl+Delete" || ignored || errMsg != "" {
		t.Fatalf("NumLock-off Ctrl+NumpadDecimal got acc=%q ignored=%v err=%q, want Ctrl+Delete", acc, ignored, errMsg)
	}
	_, clear, _, _, _ := ParseHotkeyInput(ui.InputEvent{
		Kind: ui.InputKeyDown, Key: ui.KeyDelete, Code: ui.CodeNumpadDecimal,
	})
	if !clear {
		t.Fatalf("expected NumLock-off bare NumpadDecimal (VK_DELETE) to clear hotkey")
	}

	// 5. Display formatting distinguishes numpad keys clearly
	dispCases := map[string]string{
		"Ctrl+Num1":         "Ctrl + Num1",
		"Ctrl+NumAdd":       "Ctrl + Num+",
		"Alt+NumSub":        "Alt + Num-",
		"Ctrl+NumMult":      "Ctrl + Num*",
		"Ctrl+Shift+NumDiv": "Ctrl + Shift + Num/",
		"Ctrl+NumDec":       "Ctrl + Num.",
	}
	if isMacOS {
		dispCases = map[string]string{
			"Ctrl+Num1":         "⌃Num1",
			"Ctrl+NumAdd":       "⌃Num+",
			"Alt+NumSub":        "⌥Num-",
			"Ctrl+NumMult":      "⌃Num*",
			"Ctrl+Shift+NumDiv": "⌃⇧Num/",
			"Ctrl+NumDec":       "⌃Num.",
		}
	}
	for in, want := range dispCases {
		if got := FormatHotkeyDisplay(in); got != want {
			t.Fatalf("FormatHotkeyDisplay(%q) = %q, want %q", in, got, want)
		}
	}

	// 6. Local shortcuts accept NumLock-on digits/operators with ui.Key and clearly reject raw-only numpad keys
	acc, _, _, ignored, errMsg = ParseLocalShortcutInput(ui.InputEvent{
		Kind: ui.InputKeyDown, Key: ui.Key1, Code: ui.CodeNumpad1,
	})
	if acc != "1" || ignored || errMsg != "" {
		t.Fatalf("local Numpad1 got acc=%q ignored=%v err=%q, want 1", acc, ignored, errMsg)
	}
	for _, ev := range []ui.InputEvent{
		{Kind: ui.InputKeyDown, Code: ui.CodeNumpadAdd},
		{Kind: ui.InputKeyDown, Code: ui.CodeNumpadMultiply},
		{Kind: ui.InputKeyDown, Key: ui.KeyUnknown, Code: ui.CodeNumpad5},
	} {
		_, _, _, ignored, errMsg := ParseLocalShortcutInput(ev)
		if ignored || errMsg == "" {
			t.Fatalf("expected explicit error for unsupported local numpad %+v, got ignored=%v err=%q", ev, ignored, errMsg)
		}
	}

	// 7. Persistence & distinct VK conflict checks (Ctrl+Num1 vs Ctrl+1)
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "numpad_settings.json")
	a := New()
	a.SetSettingsPath(cfgPath)
	if err := a.SetHotkey(HotkeyArea, "Ctrl+Num1"); err != nil {
		t.Fatalf("SetHotkey(HotkeyArea, Ctrl+Num1) failed: %v", err)
	}
	if err := a.SetHotkey(HotkeyFull, "Ctrl+1"); err != nil {
		t.Fatalf("expected Ctrl+1 to coexist with Ctrl+Num1, got err: %v", err)
	}
	if err := a.SetHotkey(HotkeyLong, "Ctrl+Num1"); err == nil {
		t.Fatalf("expected duplicate Ctrl+Num1 to be rejected")
	}
	b := New()
	b.SetSettingsPath(cfgPath)
	if err := b.LoadSettings(); err != nil {
		t.Fatalf("LoadSettings failed: %v", err)
	}
	if got := b.Hotkey(HotkeyArea); got != "Ctrl+Num1" {
		t.Fatalf("reloaded HotkeyArea = %q, want Ctrl+Num1", got)
	}

	// 8. Headless Settings UI recording with raw numpad keycodes
	ed := NewEditorState(b)
	ed.OpenSettingsTab(settingsTabShortcuts)
	tt := newFastUITester(ed.View, 1220, 780)
	if err := tt.Click("修改区域截图快捷键"); err != nil {
		t.Fatalf("click 修改区域截图快捷键 failed: %v", err)
	}
	tt.CodeDown(ui.Ctrl, ui.CodeNumpadAdd)
	if got := b.Hotkey(HotkeyArea); got != "Ctrl+NumAdd" {
		t.Fatalf("after CodeDown(Ctrl, CodeNumpadAdd), HotkeyArea = %q, want Ctrl+NumAdd", got)
	}
	if want := FormatHotkeyDisplay("Ctrl+NumAdd"); !tt.HasText(want) {
		t.Fatalf("expected Settings UI to display %s, got %q", want, tt.Texts())
	}

	if err := tt.Click("修改全屏截图快捷键"); err != nil {
		t.Fatalf("click 修改全屏截图快捷键 failed: %v", err)
	}
	tt.CodeDown(ui.Alt, ui.CodeNumpad1)
	if got := b.Hotkey(HotkeyFull); got != "Alt+Num1" {
		t.Fatalf("after CodeDown(Alt, CodeNumpad1), HotkeyFull = %q, want Alt+Num1", got)
	}
	if want := FormatHotkeyDisplay("Alt+Num1"); !tt.HasText(want) {
		t.Fatalf("expected Settings UI to display %s, got %q", want, tt.Texts())
	}

	if err := tt.Click("修改提取文字快捷键"); err != nil {
		t.Fatalf("click 修改提取文字快捷键 failed: %v", err)
	}
	tt.CodeDown(0, ui.CodeNumpadAdd)
	if ed.RecordingLocalAction() != LocalActionOCR {
		t.Fatalf("expected invalid local numpad key to keep recording active")
	}
	if !tt.HasText("不支持将该按键设为选区与工作台快捷键") {
		t.Fatalf("expected explicit error banner for unsupported local NumpadAdd, got %q", tt.Texts())
	}
}

func TestLocalShortcutConflictsLoupeEyedropperDuplicateAndPinAlias(t *testing.T) {
	a := New()
	a.SetSettingsPath(filepath.Join(t.TempDir(), "conflicts.json"))

	// Newly covered built-in conflicts: ToolLoupe (Z), eyedropper (I), duplicate annotation (PrimaryMod+D),
	// and legacy Pin alias (PrimaryMod+P) while LocalActionPin is at default.
	lowAlias := strings.ToLower(legacyPinAlias)
	for _, bad := range []string{"Z", "z", "I", "i", primaryModAcc + "+D", strings.ToLower(primaryModAcc) + "+d", legacyPinAlias, lowAlias} {
		if err := a.SetLocalShortcut(LocalActionOCR, bad); err == nil {
			t.Fatalf("expected SetLocalShortcut(LocalActionOCR, %q) to reject built-in conflict", bad)
		}
	}

	// Rebinding LocalActionLongCapture away from L and back to L succeeds (ToolLine does not block it).
	if err := a.SetLocalShortcut(LocalActionLongCapture, "G"); err != nil {
		t.Fatalf("SetLocalShortcut(LongCapture, G) failed: %v", err)
	}
	if err := a.SetLocalShortcut(LocalActionLongCapture, "L"); err != nil {
		t.Fatalf("SetLocalShortcut(LongCapture, L) failed: %v", err)
	}

	// Once LocalActionPin is rebound away from default, legacyPinAlias is freed for other local actions.
	if err := a.SetLocalShortcut(LocalActionPin, "Q"); err != nil {
		t.Fatalf("SetLocalShortcut(Pin, Q) failed: %v", err)
	}
	if err := a.SetLocalShortcut(LocalActionOCR, legacyPinAlias); err != nil {
		t.Fatalf("expected %s to be allowed for LocalActionOCR after Pin rebound away from default, got: %v", legacyPinAlias, err)
	}
	// Restoring Pin to DefaultLocalPin while another action holds legacyPinAlias must be rejected.
	if err := a.SetLocalShortcut(LocalActionPin, DefaultLocalPin); err == nil {
		t.Fatalf("expected SetLocalShortcut(Pin, DefaultLocalPin) to reject collision with OCR=%s", legacyPinAlias)
	}
	// Rebinding Pin itself directly to legacyPinAlias is allowed once freed.
	if err := a.SetLocalShortcut(LocalActionOCR, "J"); err != nil {
		t.Fatalf("SetLocalShortcut(OCR, J) failed: %v", err)
	}
	if err := a.SetLocalShortcut(LocalActionPin, legacyPinAlias); err != nil {
		t.Fatalf("expected LocalActionPin itself to accept %s, got: %v", legacyPinAlias, err)
	}

	// SetHotkey canonicalizes modifier order & key casing (including numpad and special keys).
	if err := a.SetHotkey(HotkeyArea, "shift+ctrl+q"); err != nil {
		t.Fatalf("SetHotkey(Area, shift+ctrl+q) failed: %v", err)
	}
	if got := a.Hotkey(HotkeyArea); got != "Ctrl+Shift+Q" {
		t.Fatalf("canonicalized HotkeyArea = %q, want Ctrl+Shift+Q", got)
	}
	if err := a.SetHotkey(HotkeyFull, "ctrl+numadd"); err != nil {
		t.Fatalf("SetHotkey(Full, ctrl+numadd) failed: %v", err)
	}
	if got := a.Hotkey(HotkeyFull); got != "Ctrl+NumAdd" {
		t.Fatalf("canonicalized HotkeyFull = %q, want Ctrl+NumAdd", got)
	}
	if err := a.SetHotkey(HotkeyDelay, "win+printscreen"); err != nil {
		t.Fatalf("SetHotkey(Delay, win+printscreen) failed: %v", err)
	}
	if got := a.Hotkey(HotkeyDelay); got != "Super+PrintScreen" {
		t.Fatalf("canonicalized HotkeyDelay = %q, want Super+PrintScreen", got)
	}
	if err := a.SetHotkey(HotkeyRepeat, "not+a+real+key"); err == nil {
		t.Fatalf("expected SetHotkey to reject invalid accelerator")
	}
}

func TestMatchLocalShortcutPinLegacyCtrlPAlias(t *testing.T) {
	a := New()
	a.SetSettingsPath(filepath.Join(t.TempDir(), "pin_alias.json"))

	hits := 0
	view := func(c *ui.Context) {
		if a.MatchLocalShortcut(c, LocalActionPin) {
			hits++
		}
		ui.Box(c).Fill()
	}
	tt := newFastUITester(view, 320, 200)

	// 1. Default LocalActionPin: both PrimaryMod+T and legacy PrimaryMod+P match.
	tt.Key(primaryMod, ui.KeyT)
	if hits != 1 {
		t.Fatalf("default %sT hits = %d, want 1", primaryModPrefix, hits)
	}
	tt.Key(primaryMod, ui.KeyP)
	if hits != 2 {
		t.Fatalf("default legacy %sP alias hits = %d, want 2", primaryModPrefix, hits)
	}

	// 2. Rebound to Q: Q matches, while PrimaryMod+T and legacy PrimaryMod+P do NOT match.
	if err := a.SetLocalShortcut(LocalActionPin, "Q"); err != nil {
		t.Fatalf("SetLocalShortcut(Pin, Q) failed: %v", err)
	}
	tt.Key(primaryMod, ui.KeyP)
	tt.Key(primaryMod, ui.KeyT)
	if hits != 2 {
		t.Fatalf("rebound Pin should not match %sP or %sT, hits = %d, want 2", primaryModPrefix, primaryModPrefix, hits)
	}
	tt.Key(0, ui.KeyQ)
	if hits != 3 {
		t.Fatalf("rebound Pin Q hits = %d, want 3", hits)
	}

	// 3. Cleared (""): neither PrimaryMod+P nor PrimaryMod+T nor Q matches.
	if err := a.SetLocalShortcut(LocalActionPin, ""); err != nil {
		t.Fatalf("SetLocalShortcut(Pin, empty) failed: %v", err)
	}
	tt.Key(primaryMod, ui.KeyP)
	tt.Key(primaryMod, ui.KeyT)
	tt.Key(0, ui.KeyQ)
	if hits != 3 {
		t.Fatalf("cleared Pin should not match any shortcut, hits = %d, want 3", hits)
	}

	// 4. Reset defaults restores cached binding so PrimaryMod+T and PrimaryMod+P match again.
	if err := a.ResetDefaultLocalShortcuts(); err != nil {
		t.Fatalf("ResetDefaultLocalShortcuts failed: %v", err)
	}
	tt.Key(primaryMod, ui.KeyP)
	if hits != 4 {
		t.Fatalf("reset default legacy %sP hits = %d, want 4", primaryModPrefix, hits)
	}
}

func TestSettingsOCRControlsHeadless(t *testing.T) {
	a := New()
	a.SetSettingsPath(filepath.Join(t.TempDir(), "settings.json"))
	a.SetOCRDataDir(t.TempDir())
	a.editor.OpenSettings()
	tt := newFastUITester(a.editor.View, 1180, 760)
	for _, want := range []string{"文字识别", "识别引擎", "系统原生", "PP-OCRv6", "下载模型"} {
		if !tt.HasText(want) {
			t.Fatalf("expected Settings sheet to display %q, got texts: %q", want, tt.Texts())
		}
	}
}

func TestMenuBarAndDockVisibilityPersistenceAndUI(t *testing.T) {
	cfgPath := filepath.Join(t.TempDir(), "visibility.json")
	a := New()
	a.SetSettingsPath(cfgPath)

	if !a.ShowMenuBarIcon() || !a.ShowDockIcon() {
		t.Fatalf("expected ShowMenuBarIcon and ShowDockIcon initially true, got menuBar=%v dock=%v",
			a.ShowMenuBarIcon(), a.ShowDockIcon())
	}

	a.SetShowMenuBarIcon(false)
	a.SetShowDockIcon(false)

	reloaded := New()
	reloaded.SetSettingsPath(cfgPath)
	if err := reloaded.LoadSettings(); err != nil {
		t.Fatalf("LoadSettings failed: %v", err)
	}
	if reloaded.ShowMenuBarIcon() {
		t.Fatalf("expected reloaded ShowMenuBarIcon == false")
	}
	if reloaded.ShowDockIcon() {
		t.Fatalf("expected reloaded ShowDockIcon == false")
	}

	a2 := New()
	a2.SetSettingsPath(filepath.Join(t.TempDir(), "ui_visibility.json"))
	a2.editor.OpenSettings()
	tt := newFastUITester(a2.editor.View, 1220, 780)
	if !isMacOS {
		if tt.HasText("显示菜单栏图标") || tt.HasText("显示程序坞图标") {
			t.Fatalf("did not expect macOS-only icon toggles on non-macOS Settings")
		}
		return
	}
	if !tt.HasText("显示菜单栏图标") || !tt.HasText("显示程序坞图标") {
		t.Fatalf("expected macOS Settings sheet to show menu bar & Dock toggles, got: %q", tt.Texts())
	}
	if err := tt.Click("显示菜单栏图标"); err != nil {
		t.Fatalf("click 显示菜单栏图标 failed: %v", err)
	}
	if a2.ShowMenuBarIcon() {
		t.Fatalf("expected ShowMenuBarIcon() == false after toggle")
	}
	if !strings.Contains(a2.editor.toastMsg, "程序坞") {
		t.Fatalf("expected recovery hint toast when hiding menu bar icon, got %q", a2.editor.toastMsg)
	}
	if err := tt.Click("显示程序坞图标"); err != nil {
		t.Fatalf("click 显示程序坞图标 failed: %v", err)
	}
	if a2.ShowDockIcon() {
		t.Fatalf("expected ShowDockIcon() == false after toggle")
	}
	if !strings.Contains(a2.editor.toastMsg, "聚焦搜索") {
		t.Fatalf("expected Spotlight recovery toast when both icons hidden, got %q", a2.editor.toastMsg)
	}
}

func TestMacOSReopenAndResidentCloseInvariants(t *testing.T) {
	a := New()

	// Studio hidden while a floating Pin window is visible (hasVisibleWindows=true):
	// reopening Koma from Dock or Spotlight must still surface Studio.
	a.mu.Lock()
	a.editorWin = &mygo.Window{}
	a.editorHidden = true
	a.mu.Unlock()
	if !a.shouldReopenEditorOnActivate(true) {
		t.Fatalf("expected shouldReopenEditorOnActivate(true) == true when Studio is hidden behind pins")
	}

	// Studio visible: no reopen needed.
	a.mu.Lock()
	a.editorHidden = false
	a.mu.Unlock()
	if a.shouldReopenEditorOnActivate(true) {
		t.Fatalf("expected shouldReopenEditorOnActivate(true) == false when Studio is already visible")
	}

	// Active capture overlay must never be interrupted by activate or second-instance.
	a.mu.Lock()
	a.editorHidden = true
	a.activeOverlay = &overlaySession{}
	a.mu.Unlock()
	if a.shouldReopenEditorOnActivate(false) {
		t.Fatalf("expected shouldReopenEditorOnActivate(false) == false during active overlay")
	}
	if a.shouldShowEditorOnSecondInstance() {
		t.Fatalf("expected shouldShowEditorOnSecondInstance() == false during active overlay")
	}
	a.mu.Lock()
	a.activeOverlay = nil
	a.mu.Unlock()
	if !a.shouldShowEditorOnSecondInstance() {
		t.Fatalf("expected shouldShowEditorOnSecondInstance() == true when idle")
	}

	// On macOS, hiding the menu bar icon (tray == nil) must still keep Koma resident on close.
	a.mu.Lock()
	a.tray = nil
	keepResident := a.shouldKeepResidentOnCloseLocked()
	a.mu.Unlock()
	if isMacOS && !keepResident {
		t.Fatalf("expected macOS to keep Studio resident on close even when menu bar icon is hidden")
	}

	// File opened before startupReady is queued; once startupReady is true, handleOpenFile
	// dispatches immediately even if editorWin was closed/nil.
	a.mu.Lock()
	a.startupReady = false
	a.editorWin = nil
	a.mu.Unlock()
	a.handleOpenFile("/tmp/sample.png")
	a.mu.Lock()
	gotPending := a.pendingOpenFile
	a.pendingOpenFile = ""
	a.startupReady = true
	a.mu.Unlock()
	if gotPending != "/tmp/sample.png" {
		t.Fatalf("pendingOpenFile = %q, want /tmp/sample.png", gotPending)
	}
	// Passing a nonexistent path after startupReady must not get stuck in pendingOpenFile.
	a.handleOpenFile(filepath.Join(t.TempDir(), "missing.png"))
	a.mu.Lock()
	stillPending := a.pendingOpenFile
	a.mu.Unlock()
	if stillPending != "" {
		t.Fatalf("expected empty pendingOpenFile after startupReady, got %q", stillPending)
	}
}

func TestStudioPinRecoveryControlsWhenBothIconsHidden(t *testing.T) {
	a := New()
	a.skipPinNativeWindowForTest = true
	a.SetShowMenuBarIcon(false)
	a.SetShowDockIcon(false)

	if isMacOS && strings.Contains(a.clickThroughRecoveryHint(), "菜单栏") {
		t.Fatalf("clickThroughRecoveryHint should not mention hidden menu bar, got %q", a.clickThroughRecoveryHint())
	}

	img := image.NewRGBA(image.Rect(0, 0, 80, 60))
	a.OpenPin(img, 0, 0, 0)
	a.mu.Lock()
	pin := a.pins[0]
	pin.clickThrough = true
	pin.hidden = true
	a.mu.Unlock()

	tt := newFastUITester(a.editor.View, 1220, 780)
	if !tt.HasText("恢复穿透") || !tt.HasText("显示贴图") {
		t.Fatalf("expected Studio top chrome to expose pin recovery controls, got: %q", tt.Texts())
	}
	if err := tt.Click("关闭全部贴图鼠标穿透"); err != nil {
		t.Fatalf("click 关闭全部贴图鼠标穿透 failed: %v", err)
	}
	if a.HasClickThroughPins() {
		t.Fatalf("expected HasClickThroughPins() == false after clicking recovery pill")
	}
	if err := tt.Click("显示全部贴图"); err != nil {
		t.Fatalf("click 显示全部贴图 failed: %v", err)
	}
	if a.AllPinsHidden() {
		t.Fatalf("expected AllPinsHidden() == false after clicking recovery pill")
	}
}

func TestPinTransformPreservesTrueDisplayScale(t *testing.T) {
	// Small 2x Retina icon (40x40 px) gets clamped up to baseW=96 by computePinPlacement,
	// so imgW/baseW would be 0.42; transformImage must preserve true displayScale (2.0).
	img := image.NewRGBA(image.Rect(0, 0, 40, 40))
	pngBytes, err := canvas.EncodePNGWithScale(img, 2.0)
	if err != nil {
		t.Fatalf("EncodePNGWithScale failed: %v", err)
	}
	a := New()
	a.skipPinNativeWindowForTest = true
	a.OpenPinWithPNG(img, pngBytes, 0, 0, 0)
	a.mu.Lock()
	pw := a.pins[0]
	a.mu.Unlock()
	if math.Abs(pw.displayScale-2.0) > 0.02 {
		t.Fatalf("pin displayScale = %.3f, want 2.0", pw.displayScale)
	}
	pw.transformImage(rotateRGBA90CW, "已旋转 90°")
	if got := canvas.ReadPNGScale(pw.pngBytes); math.Abs(got-2.0) > 0.02 {
		t.Fatalf("post-rotate pin PNG scale = %.3f, want 2.0 (baseW=%.1f)", got, pw.baseW)
	}
}

func TestEditorCopyAndHistoryRoundTripPreservesRetinaDPI(t *testing.T) {
	a := New()
	a.SetSaveDir(t.TempDir())
	var copied []byte
	a.clipboardImageHook = func(b []byte) { copied = append([]byte(nil), b...) }
	img := image.NewRGBA(image.Rect(0, 0, 64, 48))
	a.editor.loadOwnedImage(img, nil, "retina")
	a.editor.displayScale = 2.0

	a.editor.copyComposite()
	if got := canvas.ReadPNGScale(copied); math.Abs(got-2.0) > 0.02 {
		t.Fatalf("copied PNG scale = %.3f, want 2.0", got)
	}

	// QuickSaveImageWithScale writes pHYs lazily and preserves scale.
	savedPath, err := a.QuickSaveImageWithScale(img, nil, 2.0)
	if err != nil {
		t.Fatalf("QuickSaveImageWithScale failed: %v", err)
	}
	diskBytes, err := os.ReadFile(savedPath)
	if err != nil {
		t.Fatalf("ReadFile saved PNG failed: %v", err)
	}
	if got := canvas.ReadPNGScale(diskBytes); math.Abs(got-2.0) > 0.02 {
		t.Fatalf("saved PNG scale = %.3f, want 2.0", got)
	}

	// Reopening from History / disk PNG bytes restores displayScale automatically.
	a.editor.loadOwnedImage(img, copied, "from-history")
	if math.Abs(float64(a.editor.displayScale)-2.0) > 0.02 {
		t.Fatalf("reopened displayScale = %.3f, want 2.0", a.editor.displayScale)
	}
}

func TestPinLockAspectRatioSettingPersistencePropagationAndUI(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "pin_aspect.json")

	// 1. Defaults to true and propagates live to open normal image pins (leaving text/color/tallScroll untouched).
	a := New()
	a.SetSettingsPath(cfgPath)
	a.skipPinNativeWindowForTest = true
	if !a.PinLockAspectRatio() {
		t.Fatalf("expected PinLockAspectRatio() to default to true")
	}
	img := makeSolidTestImage(400, 200, color.RGBA{R: 30, G: 98, B: 240, A: 255})
	a.OpenPin(img, 0, 0, 1.0)
	textPin := a.OpenTextPin("keep free")
	pins := a.snapshotPins()
	imgPin := pins[0]
	if !imgPin.isLockAspect() {
		t.Fatalf("expected open image pin to inherit PinLockAspectRatio=true")
	}

	// Toggle off via headless Settings UI switch and verify persistence + live propagation.
	ed := NewEditorState(a)
	ed.OpenSettings()
	tt := newFastUITester(ed.View, 1220, 780)
	if err := tt.Click("贴图锁定纵横比"); err != nil {
		t.Fatalf("click 贴图锁定纵横比 switch failed: %v", err)
	}
	if a.PinLockAspectRatio() {
		t.Fatalf("expected PinLockAspectRatio() == false after toggling off")
	}
	if imgPin.isLockAspect() || imgPin.effectiveAspectRatio() != 0 {
		t.Fatalf("expected open image pin to unlock immediately when setting turned off")
	}
	if textPin.effectiveAspectRatio() != 0 {
		t.Fatalf("expected text pin to remain unconstrained")
	}

	// Reload persisted explicit false.
	b := New()
	b.SetSettingsPath(cfgPath)
	if err := b.LoadSettings(); err != nil {
		t.Fatalf("LoadSettings failed: %v", err)
	}
	if b.PinLockAspectRatio() {
		t.Fatalf("expected reloaded PinLockAspectRatio() == false")
	}

	// Toggle back on via Settings UI switch.
	if err := tt.Click("贴图锁定纵横比"); err != nil {
		t.Fatalf("second click 贴图锁定纵横比 failed: %v", err)
	}
	if !a.PinLockAspectRatio() || !imgPin.isLockAspect() {
		t.Fatalf("expected toggling back on to restore lock on app & open image pin")
	}

	// 2. Legacy settings.json without pin_lock_aspect_ratio defaults to true.
	legacyPath := filepath.Join(dir, "legacy.json")
	if err := os.WriteFile(legacyPath, []byte(`{"save_format": "png"}`), 0o644); err != nil {
		t.Fatalf("write legacy settings: %v", err)
	}
	leg := New()
	leg.SetSettingsPath(legacyPath)
	if err := leg.LoadSettings(); err != nil {
		t.Fatalf("LoadSettings(legacy) failed: %v", err)
	}
	if !leg.PinLockAspectRatio() {
		t.Fatalf("expected legacy settings.json without pin_lock_aspect_ratio to default to true")
	}
}

func TestSettingsRecordPrintScreenKeyUp(t *testing.T) {
	a := New()
	a.SetSettingsPath(filepath.Join(t.TempDir(), "prtsc.json"))
	ed := NewEditorState(a)
	ed.OpenSettingsTab(settingsTabShortcuts)
	tt := newFastUITester(ed.View, 1220, 780)

	// Record bare PrintScreen via KeyUp only (exact Windows WM_KEYUP behavior for VK_SNAPSHOT).
	if err := tt.Click("修改区域截图快捷键"); err != nil {
		t.Fatalf("click 修改区域截图快捷键 failed: %v", err)
	}
	if ed.RecordingHotkey() != HotkeyArea {
		t.Fatalf("expected RecordingHotkey == HotkeyArea, got %q", ed.RecordingHotkey())
	}
	tt.CodeUp(0, ui.CodePrintScreen)
	if got := a.Hotkey(HotkeyArea); got != "PrintScreen" {
		t.Fatalf("after PrintScreen KeyUp, HotkeyArea = %q, want PrintScreen", got)
	}
	if ed.RecordingHotkey() != "" {
		t.Fatalf("expected recording to end after PrintScreen KeyUp, got %q", ed.RecordingHotkey())
	}
	if !isMacOS && !tt.HasText("PrtSc") {
		t.Fatalf("expected Settings shortcuts tab to display PrtSc, got %q", tt.Texts())
	}

	// Record Alt+PrintScreen via KeyUp only (exact Windows WM_SYSKEYUP behavior).
	if err := tt.Click("修改截图翻译快捷键"); err != nil {
		t.Fatalf("click 修改截图翻译快捷键 failed: %v", err)
	}
	tt.CodeUp(ui.Alt, ui.CodePrintScreen)
	if got := a.Hotkey(HotkeyTranslate); got != "Alt+PrintScreen" {
		t.Fatalf("after Alt+PrintScreen KeyUp, HotkeyTranslate = %q, want Alt+PrintScreen", got)
	}

	// Local shortcut recorder must report an error on PrintScreen KeyUp instead of ignoring it silently.
	if err := tt.Click("修改提取文字快捷键"); err != nil {
		t.Fatalf("click 修改提取文字快捷键 failed: %v", err)
	}
	tt.CodeUp(0, ui.CodePrintScreen)
	if ed.settingsErr == "" {
		t.Fatalf("expected unsupported error when pressing PrintScreen KeyUp for local shortcut")
	}
	if got := a.LocalShortcut(LocalActionOCR); got != DefaultLocalOCR {
		t.Fatalf("local OCR shortcut changed unexpectedly to %q", got)
	}
}

func BenchmarkLocalShortcutBinding(b *testing.B) {
	a := New()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_, _, ok := a.LocalShortcutBinding(LocalActionOCR)
		if !ok {
			b.Fatal("expected valid LocalActionOCR binding")
		}
	}
}
