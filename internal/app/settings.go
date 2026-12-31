package app

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"koma/internal/ocr"
	"koma/internal/translate"
)

// Supported export image formats for quick save and default save dialog filter.
const (
	SaveFormatPNG  = "png"
	SaveFormatJPEG = "jpg"
)

// ThemeMode selects Koma's appearance mode: follow Windows system theme, forced light, or forced dark.
type ThemeMode string

const (
	ThemeModeSystem ThemeMode = "system"
	ThemeModeLight  ThemeMode = "light"
	ThemeModeDark   ThemeMode = "dark"
)

// WindowCaptureStyle controls how top-level rounded windows are exported when
// captured via smart window snapping.
type WindowCaptureStyle string

const (
	WindowCaptureRounded WindowCaptureStyle = "rounded" // transparent rounded corners, exact WxH (default)
	WindowCaptureShadow  WindowCaptureStyle = "shadow"  // transparent rounded corners + natural drop shadow
	WindowCaptureRect    WindowCaptureStyle = "rect"    // plain unmodified rectangle
)

// PinStyle controls the corner rounding, optical rim, and native drop shadow of
// desktop image pins.
type PinStyle string

const (
	PinStyleCard     PinStyle = "card"     // rounded corners + subtle optical rim + native drop shadow (default)
	PinStyleShadow   PinStyle = "shadow"   // sharp 90-degree original pixels + native drop shadow, zero border
	PinStyleSeamless PinStyle = "seamless" // pure 1:1 pixels: zero rounded corners, zero border, zero shadow
)

// FullscreenCaptureMode controls what happens on Fullscreen Capture (e.g. Ctrl+Shift+S or F12):
// silent Steam-F12-style auto-save + clipboard copy (default), silent clipboard-only copy,
// or opening directly in the Studio editor.
type FullscreenCaptureMode string

const (
	FullscreenSaveAndCopy FullscreenCaptureMode = "save_copy" // silent shutter: save to SaveDir + copy + Roll (default)
	FullscreenCopyOnly    FullscreenCaptureMode = "copy"      // silent shutter: copy to clipboard + Roll only
	FullscreenOpenStudio  FullscreenCaptureMode = "studio"    // open directly in Studio editor
)

func normalizeFullscreenCaptureMode(s string) FullscreenCaptureMode {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case string(FullscreenCopyOnly):
		return FullscreenCopyOnly
	case string(FullscreenOpenStudio):
		return FullscreenOpenStudio
	default:
		return FullscreenSaveAndCopy
	}
}

func normalizeWindowCaptureStyle(s string) WindowCaptureStyle {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case string(WindowCaptureShadow):
		return WindowCaptureShadow
	case string(WindowCaptureRect):
		return WindowCaptureRect
	default:
		return WindowCaptureRounded
	}
}

func normalizePinStyle(s string) PinStyle {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case string(PinStyleShadow):
		return PinStyleShadow
	case string(PinStyleSeamless), "rect", "raw", "none":
		return PinStyleSeamless
	default:
		return PinStyleCard
	}
}

func pinStyleLabel(s PinStyle) string {
	switch normalizePinStyle(string(s)) {
	case PinStyleShadow:
		return "直角投影"
	case PinStyleSeamless:
		return "无框原图"
	default:
		return "圆角卡片"
	}
}

func nextPinStyle(s PinStyle) PinStyle {
	switch normalizePinStyle(string(s)) {
	case PinStyleCard:
		return PinStyleShadow
	case PinStyleShadow:
		return PinStyleSeamless
	default:
		return PinStyleCard
	}
}

func normalizeThemeMode(m string) ThemeMode {
	switch strings.ToLower(strings.TrimSpace(m)) {
	case "light":
		return ThemeModeLight
	case "dark":
		return ThemeModeDark
	default:
		return ThemeModeSystem
	}
}

func normalizeSaveFormat(f string) string {
	switch strings.ToLower(strings.TrimSpace(f)) {
	case "jpg", "jpeg":
		return SaveFormatJPEG
	default:
		return SaveFormatPNG
	}
}

// persistedSettings uses pointer fields so an explicitly cleared ("") shortcut
// is preserved across restarts rather than overwritten by defaults.
type persistedTranslateProfile struct {
	BaseURL string `json:"base_url,omitempty"`
	Model   string `json:"model,omitempty"`
	APIKey  string `json:"api_key,omitempty"`
}

type persistedSettings struct {
	ThemeMode          *string           `json:"theme_mode,omitempty"`
	DarkMode           *bool             `json:"dark_mode,omitempty"` // legacy read-only fallback
	HotkeyArea         *string           `json:"hotkey_area,omitempty"`
	HotkeyLong         *string           `json:"hotkey_long,omitempty"`
	HotkeyOCR          *string           `json:"hotkey_ocr,omitempty"`
	HotkeyTranslate    *string           `json:"hotkey_translate,omitempty"`
	HotkeyFull         *string           `json:"hotkey_full,omitempty"`
	HotkeyDelay        *string           `json:"hotkey_delay,omitempty"`
	HotkeyPin          *string           `json:"hotkey_pin,omitempty"`
	HotkeyRepeat       *string           `json:"hotkey_repeat,omitempty"`
	SaveDir            *string           `json:"save_dir,omitempty"`
	SaveFormat            *string           `json:"save_format,omitempty"`
	QuickSave             *bool             `json:"quick_save,omitempty"`
	FullscreenCaptureMode *string           `json:"fullscreen_capture_mode,omitempty"`
	PersistHistory        *bool             `json:"persist_history,omitempty"`
	WindowCaptureStyle    *string           `json:"window_capture_style,omitempty"`
	PinStyle              *string           `json:"pin_style,omitempty"`
	PinLockAspectRatio    *bool             `json:"pin_lock_aspect_ratio,omitempty"`
	ShapeFilled        *bool             `json:"shape_filled,omitempty"`
	OCREngine          *string           `json:"ocr_engine,omitempty"`
	OCRAutoCopy        *bool             `json:"ocr_auto_copy,omitempty"`
	ShortcutOCR        *string           `json:"shortcut_ocr,omitempty"` // legacy read-only fallback
	LocalShortcuts     map[string]string `json:"local_shortcuts,omitempty"`
	RedactKeywords     *string           `json:"redact_keywords,omitempty"`
	UIFont             *string           `json:"ui_font,omitempty"`
	AnnotationFont     *string           `json:"annotation_font,omitempty"`
	ShowMenuBarIcon     *bool             `json:"show_menu_bar_icon,omitempty"`
	ShowDockIcon        *bool             `json:"show_dock_icon,omitempty"`
	OverlayToolbarPreset *string          `json:"overlay_toolbar_preset,omitempty"`
	OverlayToolbarItems  *[]string        `json:"overlay_toolbar_items,omitempty"`
	OverlayAutoHideUndo  *bool            `json:"overlay_auto_hide_undo,omitempty"`
	TranslateProvider    *string                              `json:"translate_provider,omitempty"`
	TranslateBaseURL     *string                              `json:"translate_base_url,omitempty"`
	TranslateModel       *string                              `json:"translate_model,omitempty"`
	TranslateAPIKey      *string                              `json:"translate_api_key,omitempty"`
	TranslateProfiles    map[string]persistedTranslateProfile `json:"translate_profiles,omitempty"`
	TranslateTargetLang  *string                              `json:"translate_target_lang,omitempty"`
	TranslateSmartFlip   *bool                                `json:"translate_smart_flip,omitempty"`
	TranslateDisplayMode *string                              `json:"translate_display_mode,omitempty"`
}

func (ps *persistedSettings) hotkeyField(action HotkeyAction) **string {
	switch action {
	case HotkeyArea:
		return &ps.HotkeyArea
	case HotkeyLong:
		return &ps.HotkeyLong
	case HotkeyOCR:
		return &ps.HotkeyOCR
	case HotkeyTranslate:
		return &ps.HotkeyTranslate
	case HotkeyFull:
		return &ps.HotkeyFull
	case HotkeyDelay:
		return &ps.HotkeyDelay
	case HotkeyPin:
		return &ps.HotkeyPin
	case HotkeyRepeat:
		return &ps.HotkeyRepeat
	default:
		return nil
	}
}

// SetSettingsPath overrides where settings.json is stored (used by tests and startup).
func (a *App) SetSettingsPath(path string) {
	a.mu.Lock()
	a.settingsPath = path
	a.mu.Unlock()
}

func (a *App) initSettingsPath() {
	a.mu.Lock()
	existing := a.settingsPath
	a.mu.Unlock()
	if existing != "" {
		return
	}
	if dir, err := mygo.App.Path(mygo.PathUserData); err == nil && dir != "" {
		a.SetSettingsPath(filepath.Join(dir, "settings.json"))
	}
}

// LoadSettings reads persisted preferences from settingsPath if present.
func (a *App) LoadSettings() error {
	a.mu.Lock()
	path := a.settingsPath
	a.mu.Unlock()
	if path == "" {
		return nil
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	var ps persistedSettings
	if err := json.Unmarshal(raw, &ps); err != nil {
		return err
	}

	a.mu.Lock()
	if ps.ThemeMode != nil {
		a.themeMode = normalizeThemeMode(*ps.ThemeMode)
	} else if ps.DarkMode != nil {
		if *ps.DarkMode {
			a.themeMode = ThemeModeDark
		} else {
			a.themeMode = ThemeModeLight
		}
	}
	a.darkMode = a.resolveDarkLocked()
	for _, m := range hotkeyOrder {
		if fp := ps.hotkeyField(m.Action); fp != nil && *fp != nil {
			val := strings.TrimSpace(**fp)
			if val != "" {
				if canon, ok := canonicalizeGlobalHotkey(val); ok {
					val = canon
				}
			}
			a.hotkeys[m.Action] = val
		}
	}
	if ps.HotkeyOCR == nil && a.hotkeys[HotkeyOCR] != "" {
		// Upgrading from an older settings.json without hotkey_ocr: never hijack an
		// accelerator the user already assigned to another action.
		for _, m := range hotkeyOrder {
			if m.Action != HotkeyOCR && strings.EqualFold(a.hotkeys[m.Action], a.hotkeys[HotkeyOCR]) {
				a.hotkeys[HotkeyOCR] = ""
				break
			}
		}
	}
	if ps.HotkeyTranslate == nil && a.hotkeys[HotkeyTranslate] != "" {
		for _, m := range hotkeyOrder {
			if m.Action != HotkeyTranslate && strings.EqualFold(a.hotkeys[m.Action], a.hotkeys[HotkeyTranslate]) {
				a.hotkeys[HotkeyTranslate] = ""
				break
			}
		}
	}
	if ps.SaveDir != nil {
		a.saveDir = strings.TrimSpace(*ps.SaveDir)
	}
	if ps.SaveFormat != nil {
		a.saveFormat = normalizeSaveFormat(*ps.SaveFormat)
	}
	if ps.QuickSave != nil {
		a.quickSave = *ps.QuickSave
	}
	if ps.FullscreenCaptureMode != nil {
		a.fullscreenMode = normalizeFullscreenCaptureMode(*ps.FullscreenCaptureMode)
	}
	if ps.PersistHistory != nil {
		a.persistHistory = *ps.PersistHistory
	}
	if ps.WindowCaptureStyle != nil {
		a.windowCaptureStyle = normalizeWindowCaptureStyle(*ps.WindowCaptureStyle)
	}
	if ps.PinStyle != nil {
		a.pinStyle = normalizePinStyle(*ps.PinStyle)
	}
	if ps.PinLockAspectRatio != nil {
		a.pinLockAspectRatio = *ps.PinLockAspectRatio
	}
	if ps.ShapeFilled != nil {
		a.shapeFilled = *ps.ShapeFilled
	}
	if ps.OCREngine != nil {
		a.ocrEngine = ocr.NormalizeEngine(*ps.OCREngine)
	}
	if ps.OCRAutoCopy != nil {
		a.ocrAutoCopy = *ps.OCRAutoCopy
	}
	applyLocal := func(action LocalAction, raw string) {
		raw = strings.TrimSpace(raw)
		if raw == "" {
			a.setLocalShortcutLocked(action, "")
		} else if _, _, canonical, ok := parseAcceleratorCanonical(raw); ok {
			a.setLocalShortcutLocked(action, canonical)
		}
	}
	if ps.ShortcutOCR != nil {
		applyLocal(LocalActionOCR, *ps.ShortcutOCR)
	}
	for _, m := range localActionOrder {
		if raw, exists := ps.LocalShortcuts[string(m.Action)]; exists {
			applyLocal(m.Action, raw)
		}
	}
	// Upgrading from an older settings.json without strip_frame or translate: never hijack
	// an accelerator the user already assigned to another local or global shortcut.
	for _, upgradeAct := range []LocalAction{LocalActionStripFrame, LocalActionTranslate} {
		if _, exists := ps.LocalShortcuts[string(upgradeAct)]; exists || a.localShortcuts[upgradeAct] == "" {
			continue
		}
		acc := a.localShortcuts[upgradeAct]
		conflict := false
		for _, m := range localActionOrder {
			if m.Action != upgradeAct && strings.EqualFold(a.localShortcuts[m.Action], acc) {
				conflict = true
				break
			}
		}
		if !conflict {
			for _, gm := range hotkeyOrder {
				if strings.EqualFold(a.hotkeys[gm.Action], acc) {
					conflict = true
					break
				}
			}
		}
		if conflict {
			a.setLocalShortcutLocked(upgradeAct, "")
		}
	}
	a.translateProfiles = make(map[translate.Provider]translate.ProviderProfile)
	for rawKey, rawProf := range ps.TranslateProfiles {
		prov, ok := translate.ParseKnownProvider(rawKey)
		if !ok {
			continue
		}
		prof := translate.ProviderProfile{
			BaseURL: strings.TrimSpace(rawProf.BaseURL),
			Model:   strings.TrimSpace(rawProf.Model),
			APIKey:  translate.UnprotectSecret(rawProf.APIKey),
		}.Resolved(prov)
		if prof.IsCustom(prov) {
			a.translateProfiles[prov] = prof
		}
	}
	if ps.TranslateProvider != nil {
		a.translateCfg.Provider = translate.NormalizeProvider(*ps.TranslateProvider)
	}
	if saved, ok := a.translateProfiles[a.translateCfg.Provider]; ok {
		a.translateCfg = a.translateCfg.WithProfile(a.translateCfg.Provider, saved)
	}
	if ps.TranslateBaseURL != nil {
		a.translateCfg.BaseURL = strings.TrimSpace(*ps.TranslateBaseURL)
	}
	if ps.TranslateModel != nil {
		a.translateCfg.Model = strings.TrimSpace(*ps.TranslateModel)
	}
	if ps.TranslateAPIKey != nil {
		a.translateCfg.APIKey = translate.UnprotectSecret(*ps.TranslateAPIKey)
	}
	if ps.TranslateTargetLang != nil {
		a.translateCfg.TargetLang = translate.NormalizeTargetLang(*ps.TranslateTargetLang)
	}
	if ps.TranslateSmartFlip != nil {
		a.translateCfg.SmartFlip = *ps.TranslateSmartFlip
	}
	if ps.TranslateDisplayMode != nil {
		a.translateCfg.DisplayMode = translate.NormalizeDisplayMode(*ps.TranslateDisplayMode)
	}
	a.translateCfg = a.translateCfg.Resolved()
	a.saveTranslateProfileLocked(a.translateCfg)
	if ps.RedactKeywords != nil {
		a.redactKeywords = strings.TrimSpace(*ps.RedactKeywords)
	}
	if ps.UIFont != nil {
		a.uiFont = strings.TrimSpace(*ps.UIFont)
	}
	if ps.AnnotationFont != nil {
		a.annotationFont = strings.TrimSpace(*ps.AnnotationFont)
	}
	if ps.ShowMenuBarIcon != nil {
		a.showMenuBarIcon = *ps.ShowMenuBarIcon
	}
	if ps.ShowDockIcon != nil {
		a.showDockIcon = *ps.ShowDockIcon
	}
	autoHideUndo := a.overlayToolbar.AutoHideUndo
	if ps.OverlayAutoHideUndo != nil {
		autoHideUndo = *ps.OverlayAutoHideUndo
	}
	if ps.OverlayToolbarPreset != nil || ps.OverlayToolbarItems != nil {
		presetRaw := string(OverlayToolbarPresetStandard)
		if ps.OverlayToolbarPreset != nil {
			presetRaw = *ps.OverlayToolbarPreset
		} else if ps.OverlayToolbarItems != nil {
			presetRaw = string(OverlayToolbarPresetCustom)
		}
		var itemsRaw []string
		hasItems := ps.OverlayToolbarItems != nil
		if hasItems {
			itemsRaw = *ps.OverlayToolbarItems
		}
		a.overlayToolbar = overlayToolbarConfigFromPersisted(presetRaw, itemsRaw, hasItems, autoHideUndo)
	} else {
		a.overlayToolbar.AutoHideUndo = autoHideUndo
	}
	shapeFilled := a.shapeFilled
	ed := a.editor
	a.mu.Unlock()
	if ed != nil {
		ed.shapeFilled = shapeFilled
	}
	return nil
}

// SaveSettings writes current preferences to settingsPath when configured.
func (a *App) SaveSettings() error {
	a.mu.Lock()
	path := a.settingsPath
	themeMode := string(normalizeThemeMode(string(a.themeMode)))
	saveDir := a.saveDir
	saveFmt := normalizeSaveFormat(a.saveFormat)
	quickSave := a.quickSave
	fullscreenMode := string(normalizeFullscreenCaptureMode(string(a.fullscreenMode)))
	persistHistory := a.persistHistory
	winCapStyle := string(normalizeWindowCaptureStyle(string(a.windowCaptureStyle)))
	pinStyle := string(normalizePinStyle(string(a.pinStyle)))
	pinLockAspect := a.pinLockAspectRatio
	shapeFilled := a.shapeFilled
	ocrEng := string(ocr.NormalizeEngine(string(a.ocrEngine)))
	ocrAutoCopy := a.ocrAutoCopy
	redactKw := a.redactKeywords
	uiFont := a.uiFont
	annotFont := a.annotationFont
	showMenuBarIcon := a.showMenuBarIcon
	showDockIcon := a.showDockIcon
	tbCfg := a.overlayToolbar.Clone()
	tbPreset := string(tbCfg.Preset)
	tbAutoHideUndo := tbCfg.AutoHideUndo
	txCfg := a.translateCfg.Resolved()
	a.saveTranslateProfileLocked(txCfg)
	txProvider := string(txCfg.Provider)
	txBaseURL := txCfg.BaseURL
	txModel := txCfg.Model
	txKeyEnc := translate.ProtectSecret(txCfg.APIKey)
	txTarget := string(txCfg.TargetLang)
	txSmartFlip := txCfg.SmartFlip
	txDisplayMode := string(txCfg.DisplayMode)
	var txProfiles map[string]persistedTranslateProfile
	for _, meta := range translate.ProviderOrder {
		prof, ok := a.translateProfiles[meta.ID]
		if !ok || !prof.IsCustom(meta.ID) {
			continue
		}
		rp := prof.Resolved(meta.ID)
		if txProfiles == nil {
			txProfiles = make(map[string]persistedTranslateProfile)
		}
		txProfiles[string(meta.ID)] = persistedTranslateProfile{
			BaseURL: rp.BaseURL,
			Model:   rp.Model,
			APIKey:  translate.ProtectSecret(rp.APIKey),
		}
	}
	var tbItems *[]string
	if tbCfg.Preset == OverlayToolbarPresetCustom {
		canon := canonicalOverlayToolbarItems(tbCfg.Pinned)
		raw := make([]string, len(canon))
		for i, id := range canon {
			raw[i] = string(id)
		}
		tbItems = &raw
	}
	var localOverrides map[string]string
	for _, m := range localActionOrder {
		val := a.localShortcuts[m.Action]
		if !strings.EqualFold(val, m.Default) {
			if localOverrides == nil {
				localOverrides = make(map[string]string)
			}
			localOverrides[string(m.Action)] = val
		}
	}
	ps := persistedSettings{
		ThemeMode:          &themeMode,
		SaveDir:            &saveDir,
		SaveFormat:            &saveFmt,
		QuickSave:             &quickSave,
		FullscreenCaptureMode: &fullscreenMode,
		PersistHistory:        &persistHistory,
		WindowCaptureStyle:    &winCapStyle,
		PinStyle:              &pinStyle,
		PinLockAspectRatio:    &pinLockAspect,
		ShapeFilled:        &shapeFilled,
		OCREngine:          &ocrEng,
		OCRAutoCopy:        &ocrAutoCopy,
		LocalShortcuts:     localOverrides,
		RedactKeywords:     &redactKw,
		UIFont:             &uiFont,
		AnnotationFont:     &annotFont,
		ShowMenuBarIcon:      &showMenuBarIcon,
		ShowDockIcon:         &showDockIcon,
		OverlayToolbarPreset: &tbPreset,
		OverlayToolbarItems:  tbItems,
		OverlayAutoHideUndo:  &tbAutoHideUndo,
		TranslateProvider:    &txProvider,
		TranslateBaseURL:     &txBaseURL,
		TranslateModel:       &txModel,
		TranslateAPIKey:      &txKeyEnc,
		TranslateProfiles:    txProfiles,
		TranslateTargetLang:  &txTarget,
		TranslateSmartFlip:   &txSmartFlip,
		TranslateDisplayMode: &txDisplayMode,
	}
	for _, m := range hotkeyOrder {
		val := a.hotkeys[m.Action]
		*ps.hotkeyField(m.Action) = &val
	}
	a.mu.Unlock()

	if path == "" {
		return nil
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	data, err := json.MarshalIndent(ps, "", "  ")
	if err != nil {
		return err
	}
	// Atomic write with restricted 0o600 permissions so settings.json (which may store
	// encrypted/obfuscated API credentials) is never torn or world-readable.
	tmp, err := os.CreateTemp(dir, ".settings-*.tmp")
	if err != nil {
		return os.WriteFile(path, data, 0o600)
	}
	tmpName := tmp.Name()
	cleanup := func() { _ = os.Remove(tmpName) }
	_ = tmp.Chmod(0o600)
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		cleanup()
		return err
	}
	if err := tmp.Close(); err != nil {
		cleanup()
		return err
	}
	if err := os.Rename(tmpName, path); err != nil {
		cleanup()
		return os.WriteFile(path, data, 0o600)
	}
	return nil
}

// WindowCaptureStyle returns the preferred export style for snapped windows.
func (a *App) WindowCaptureStyle() WindowCaptureStyle {
	a.mu.Lock()
	defer a.mu.Unlock()
	return normalizeWindowCaptureStyle(string(a.windowCaptureStyle))
}

// SetWindowCaptureStyle updates and persists the preferred export style for snapped windows.
func (a *App) SetWindowCaptureStyle(style WindowCaptureStyle) {
	style = normalizeWindowCaptureStyle(string(style))
	a.mu.Lock()
	a.windowCaptureStyle = style
	a.mu.Unlock()
	_ = a.SaveSettings()
}

// PinStyle returns the preferred visual frame style for desktop image pins.
func (a *App) PinStyle() PinStyle {
	if a == nil {
		return PinStyleCard
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	return normalizePinStyle(string(a.pinStyle))
}

// SetPinStyle updates and persists the default visual style for desktop image pins,
// and immediately updates all currently open image pins (preserving auto-seamless
// cutout pins unless explicitly toggled on the pin itself).
func (a *App) SetPinStyle(style PinStyle) {
	if a == nil {
		return
	}
	style = normalizePinStyle(string(style))
	a.mu.Lock()
	a.pinStyle = style
	pins := make([]*PinWindow, 0, len(a.pins))
	for _, p := range a.pins {
		if p.kind == pinKindImage && !p.autoCutout {
			p.style = style
			pins = append(pins, p)
		}
	}
	a.mu.Unlock()
	for _, p := range pins {
		p.syncNativeWindowChrome()
		if w := p.window(); w != nil {
			w.Update(func() {})
		}
	}
	_ = a.SaveSettings()
}

// PinLockAspectRatio reports whether dragging an image pin's edges preserves its aspect ratio.
func (a *App) PinLockAspectRatio() bool {
	if a == nil {
		return true
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.pinLockAspectRatio
}

// SetPinLockAspectRatio updates and persists the default aspect-ratio lock for image pins,
// and immediately synchronizes all currently open normal image pins.
func (a *App) SetPinLockAspectRatio(on bool) {
	a.mu.Lock()
	a.pinLockAspectRatio = on
	pins := make([]*PinWindow, 0, len(a.pins))
	for _, p := range a.pins {
		if p.kind == pinKindImage && !p.tallScroll {
			p.lockAspect = on
			pins = append(pins, p)
		}
	}
	a.mu.Unlock()
	for _, p := range pins {
		p.syncWindowConstraints()
	}
	_ = a.SaveSettings()
}

// ShapeFilled reports whether rectangle and ellipse annotations default to translucent fill.
func (a *App) ShapeFilled() bool {
	if a == nil {
		return false
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.shapeFilled
}

// SetShapeFilled updates and persists the default translucent fill preference for shape annotations,
// keeping Studio and any open capture overlay synchronized.
func (a *App) SetShapeFilled(on bool) {
	if a == nil {
		return
	}
	a.mu.Lock()
	changed := a.shapeFilled != on
	a.shapeFilled = on
	ed := a.editor
	ov := a.activeOverlay
	a.mu.Unlock()
	if ed != nil {
		ed.shapeFilled = on
	}
	if ov != nil {
		ov.closedMu.Lock()
		panes := append([]*overlayPane(nil), ov.panes...)
		ov.closedMu.Unlock()
		for _, p := range panes {
			p.shapeFilled = on
		}
	}
	if changed {
		_ = a.SaveSettings()
	}
}

// OCREngine returns the user's selected offline OCR engine.
func (a *App) OCREngine() ocr.Engine {
	a.mu.Lock()
	defer a.mu.Unlock()
	return ocr.NormalizeEngine(string(a.ocrEngine))
}

// SetOCREngine updates and persists the preferred OCR engine.
func (a *App) SetOCREngine(eng ocr.Engine) {
	eng = ocr.NormalizeEngine(string(eng))
	a.mu.Lock()
	a.ocrEngine = eng
	a.mu.Unlock()
	_ = a.SaveSettings()
}

// OCRAutoCopy reports whether OCR automatically copies recognized text to clipboard.
func (a *App) OCRAutoCopy() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.ocrAutoCopy
}

// SetOCRAutoCopy toggles automatic clipboard copy after OCR and persists the preference.
func (a *App) SetOCRAutoCopy(on bool) {
	a.mu.Lock()
	a.ocrAutoCopy = on
	a.mu.Unlock()
	_ = a.SaveSettings()
}

// RedactKeywords returns the user-configured custom sensitive keywords string.
func (a *App) RedactKeywords() string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.redactKeywords
}

// SetRedactKeywords updates and persists custom sensitive keywords for smart redaction.
func (a *App) SetRedactKeywords(raw string) {
	raw = strings.TrimSpace(raw)
	a.mu.Lock()
	changed := a.redactKeywords != raw
	a.redactKeywords = raw
	a.mu.Unlock()
	if changed {
		_ = a.SaveSettings()
	}
}

// UIFont returns the user-configured global UI font family ("" means system default).
func (a *App) UIFont() string {
	if a == nil {
		return ""
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.uiFont
}

// SetUIFont updates and persists the global UI font family and redraws open windows.
func (a *App) SetUIFont(family string) {
	family = strings.TrimSpace(family)
	a.mu.Lock()
	changed := a.uiFont != family
	a.uiFont = family
	a.mu.Unlock()
	if changed {
		a.invalidateThemedWindows()
		_ = a.SaveSettings()
	}
}

// AnnotationFont returns the user-configured default text annotation font family ("" means system default).
func (a *App) AnnotationFont() string {
	if a == nil {
		return ""
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.annotationFont
}

// SetAnnotationFont updates and persists the default text annotation font family.
func (a *App) SetAnnotationFont(family string) {
	family = strings.TrimSpace(family)
	a.mu.Lock()
	changed := a.annotationFont != family
	a.annotationFont = family
	a.mu.Unlock()
	if changed {
		_ = a.SaveSettings()
	}
}

// applyThemeFont returns th with Koma's custom UI font applied when configured.
func (a *App) applyThemeFont(th *ui.Theme) *ui.Theme {
	if a == nil || th == nil {
		return th
	}
	font := a.UIFont()
	if font == "" {
		return th
	}
	cp := *th
	cp.Font = font
	return &cp
}

// SaveDir returns the user-configured save directory ("" means system Pictures folder).
func (a *App) SaveDir() string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.saveDir
}

// EffectiveSaveDir returns the directory used for quick save and Save dialog defaults.
func (a *App) EffectiveSaveDir() string {
	a.mu.Lock()
	dir := a.saveDir
	a.mu.Unlock()
	if dir != "" {
		return dir
	}
	if picDir, err := mygo.App.Path(mygo.PathPictures); err == nil && picDir != "" {
		return picDir
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		return filepath.Join(home, "Pictures")
	}
	return "."
}

// SetSaveDir updates and persists the default screenshot save directory.
func (a *App) SetSaveDir(dir string) {
	a.mu.Lock()
	a.saveDir = strings.TrimSpace(dir)
	a.mu.Unlock()
	_ = a.SaveSettings()
}

// ChooseSaveDir opens a native folder picker to update SaveDir.
func (a *App) ChooseSaveDir() {
	a.mu.Lock()
	parent := a.editorWin
	defPath := a.saveDir
	a.mu.Unlock()
	if defPath == "" {
		defPath = a.EffectiveSaveDir()
	}
	go func() {
		paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{
			Parent:      parent,
			Title:       "选择默认保存目录",
			DefaultPath: defPath,
			Directory:   true,
		})
		if err != nil || len(paths) == 0 || strings.TrimSpace(paths[0]) == "" {
			return
		}
		a.SetSaveDir(paths[0])
		a.NotifyToast("保存目录已更新为 " + filepath.Base(paths[0]))
		a.invalidateEditor()
	}()
}

// SaveFormat returns the preferred export format ("png" or "jpg").
func (a *App) SaveFormat() string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return normalizeSaveFormat(a.saveFormat)
}

// SetSaveFormat updates and persists the preferred export format.
func (a *App) SetSaveFormat(format string) {
	a.mu.Lock()
	a.saveFormat = normalizeSaveFormat(format)
	a.mu.Unlock()
	_ = a.SaveSettings()
}

// QuickSave reports whether saving writes directly to EffectiveSaveDir without a dialog.
func (a *App) QuickSave() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.quickSave
}

// SetQuickSave toggles silent quick-save mode and persists the preference.
func (a *App) SetQuickSave(on bool) {
	a.mu.Lock()
	a.quickSave = on
	a.mu.Unlock()
	_ = a.SaveSettings()
}

// FullscreenCaptureMode returns the configured landing action for Fullscreen Capture.
func (a *App) FullscreenCaptureMode() FullscreenCaptureMode {
	a.mu.Lock()
	defer a.mu.Unlock()
	return normalizeFullscreenCaptureMode(string(a.fullscreenMode))
}

// SetFullscreenCaptureMode updates and persists the Fullscreen Capture landing mode.
func (a *App) SetFullscreenCaptureMode(mode FullscreenCaptureMode) {
	mode = normalizeFullscreenCaptureMode(string(mode))
	a.mu.Lock()
	a.fullscreenMode = mode
	a.mu.Unlock()
	_ = a.SaveSettings()
}

// OpenSaveDir opens the effective screenshot save directory in Explorer/Finder.
func (a *App) OpenSaveDir() {
	dir := a.EffectiveSaveDir()
	if dir == "" {
		return
	}
	_ = os.MkdirAll(dir, 0o755)
	_ = mygo.Shell.OpenPath(dir)
}

// OpenAtLogin reports whether Koma is configured to launch automatically at OS login.
func (a *App) OpenAtLogin() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.openAtLogin
}

// SyncOpenAtLogin refreshes the cached startup state from the OS login item registry.
func (a *App) SyncOpenAtLogin() {
	if !mygo.App.IsReady() {
		return
	}
	enabled := mygo.App.OpenAtLogin()
	a.mu.Lock()
	a.openAtLogin = enabled
	a.mu.Unlock()
}

// SetOpenAtLogin enables or disables launching Koma automatically at Windows login.
func (a *App) SetOpenAtLogin(enabled bool) error {
	if mygo.App.IsReady() {
		if err := mygo.App.SetOpenAtLogin(enabled); err != nil {
			return fmt.Errorf("开机自启设置失败：%v", err)
		}
	}
	a.mu.Lock()
	a.openAtLogin = enabled
	a.mu.Unlock()
	return nil
}

// ShowMenuBarIcon reports whether the macOS menu bar status icon should be visible.
func (a *App) ShowMenuBarIcon() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.showMenuBarIcon
}

// SetShowMenuBarIcon toggles the macOS menu bar status icon immediately and persists it.
func (a *App) SetShowMenuBarIcon(show bool) {
	a.mu.Lock()
	changed := a.showMenuBarIcon != show
	a.showMenuBarIcon = show
	a.mu.Unlock()
	if changed {
		a.syncPlatformTrayVisibility()
		_ = a.SaveSettings()
	}
}

// ShowDockIcon reports whether Koma should appear in the macOS Dock and Cmd+Tab switcher.
func (a *App) ShowDockIcon() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.showDockIcon
}

// SetShowDockIcon toggles Koma's macOS Dock icon (Regular vs Accessory activation policy)
// immediately and persists the preference.
func (a *App) SetShowDockIcon(show bool) {
	a.mu.Lock()
	changed := a.showDockIcon != show
	a.showDockIcon = show
	a.mu.Unlock()
	if changed {
		a.syncPlatformDockVisibility()
		_ = a.SaveSettings()
	}
}

// OverlayToolbarConfig returns a snapshot of the user's capture overlay toolbar configuration.
func (a *App) OverlayToolbarConfig() OverlayToolbarConfig {
	if a == nil {
		return defaultOverlayToolbarConfig()
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.overlayToolbar.Pinned == nil {
		return defaultOverlayToolbarConfig()
	}
	return a.overlayToolbar.Clone()
}

func (a *App) invalidateOverlayPanes() {
	if a == nil {
		return
	}
	a.mu.Lock()
	ov := a.activeOverlay
	a.mu.Unlock()
	if ov == nil {
		return
	}
	ov.closedMu.Lock()
	panes := append([]*overlayPane(nil), ov.panes...)
	ov.closedMu.Unlock()
	for _, p := range panes {
		p.invalidateWin()
	}
}

// SetOverlayToolbarPreset switches the capture overlay toolbar to Minimal, Standard, or Full.
func (a *App) SetOverlayToolbarPreset(preset OverlayToolbarPreset) {
	if a == nil {
		return
	}
	switch preset {
	case OverlayToolbarPresetMinimal, OverlayToolbarPresetStandard, OverlayToolbarPresetFull:
	default:
		preset = OverlayToolbarPresetStandard
	}
	a.mu.Lock()
	autoHide := a.overlayToolbar.AutoHideUndo
	a.overlayToolbar = overlayToolbarConfigForPreset(preset, autoHide)
	a.mu.Unlock()
	a.invalidateOverlayPanes()
	a.invalidateEditor()
	_ = a.SaveSettings()
}

// SetOverlayToolbarItemPinned pins or folds one capture overlay toolbar item and persists settings.
func (a *App) SetOverlayToolbarItemPinned(id OverlayToolbarItem, pinned bool) bool {
	if a == nil {
		return false
	}
	if _, ok := overlayToolbarSpecByID[id]; !ok {
		return false
	}
	a.mu.Lock()
	if a.overlayToolbar.Pinned == nil {
		a.overlayToolbar = defaultOverlayToolbarConfig()
	}
	cur := a.overlayToolbar.Pinned[id]
	if cur == pinned {
		a.mu.Unlock()
		return false
	}
	nextPinned := make(map[OverlayToolbarItem]bool, len(a.overlayToolbar.Pinned)+1)
	for k, v := range a.overlayToolbar.Pinned {
		if v {
			nextPinned[k] = true
		}
	}
	if pinned {
		nextPinned[id] = true
	} else {
		delete(nextPinned, id)
	}
	a.overlayToolbar = OverlayToolbarConfig{
		Preset:       matchOverlayToolbarPreset(nextPinned),
		Pinned:       nextPinned,
		AutoHideUndo: a.overlayToolbar.AutoHideUndo,
	}
	a.mu.Unlock()
	a.invalidateOverlayPanes()
	a.invalidateEditor()
	_ = a.SaveSettings()
	return true
}

// ToggleOverlayToolbarItem flips whether id is pinned directly on the overlay toolbar.
func (a *App) ToggleOverlayToolbarItem(id OverlayToolbarItem) bool {
	cfg := a.OverlayToolbarConfig()
	next := !cfg.IsPinned(id)
	a.SetOverlayToolbarItemPinned(id, next)
	return next
}

// OverlayAutoHideUndo reports whether Undo/Redo hide on the capture overlay when empty.
func (a *App) OverlayAutoHideUndo() bool {
	return a.OverlayToolbarConfig().AutoHideUndo
}

// SetOverlayAutoHideUndo updates and persists whether empty Undo/Redo buttons auto-hide.
func (a *App) SetOverlayAutoHideUndo(on bool) {
	if a == nil {
		return
	}
	a.mu.Lock()
	if a.overlayToolbar.Pinned == nil {
		a.overlayToolbar = defaultOverlayToolbarConfig()
	}
	changed := a.overlayToolbar.AutoHideUndo != on
	a.overlayToolbar.AutoHideUndo = on
	a.mu.Unlock()
	if changed {
		a.invalidateOverlayPanes()
		a.invalidateEditor()
		_ = a.SaveSettings()
	}
}

// ResetOverlayToolbar restores the capture overlay toolbar to its curated Standard defaults.
func (a *App) ResetOverlayToolbar() {
	if a == nil {
		return
	}
	a.mu.Lock()
	a.overlayToolbar = defaultOverlayToolbarConfig()
	a.mu.Unlock()
	a.invalidateOverlayPanes()
	a.invalidateEditor()
	_ = a.SaveSettings()
}

// TranslateConfig returns a resolved snapshot of the user's AI text translation settings.
func (a *App) TranslateConfig() translate.Config {
	if a == nil {
		return translate.DefaultConfig()
	}
	a.mu.Lock()
	cfg := a.translateCfg
	a.mu.Unlock()
	return cfg.Resolved()
}

func (a *App) saveTranslateProfileLocked(cfg translate.Config) {
	r := cfg.Resolved()
	prof := r.Profile()
	if prof.IsCustom(r.Provider) {
		if a.translateProfiles == nil {
			a.translateProfiles = make(map[translate.Provider]translate.ProviderProfile)
		}
		a.translateProfiles[r.Provider] = prof
	} else {
		delete(a.translateProfiles, r.Provider)
	}
}

// SetTranslateConfig updates and persists AI text translation settings (encrypting API keys at rest).
func (a *App) SetTranslateConfig(cfg translate.Config) {
	if a == nil {
		return
	}
	resolved := cfg.Resolved()
	a.mu.Lock()
	a.translateCfg = resolved
	a.saveTranslateProfileLocked(resolved)
	a.mu.Unlock()
	a.invalidateOverlayPanes()
	a.invalidateEditor()
	_ = a.SaveSettings()
}

// SetTranslateProvider switches translation provider preset while preserving
// each provider's previously saved endpoint/model/key settings across switches
// and restarts. On a first-time toggle between OpenAI Chat and OpenAI Responses
// (when the target has no saved profile yet), the active LLM gateway profile is
// carried over automatically.
func (a *App) SetTranslateProvider(p translate.Provider) translate.Config {
	if a == nil {
		return translate.DefaultConfig()
	}
	p = translate.NormalizeProvider(string(p))
	meta := translate.MetaForProvider(p)
	a.mu.Lock()
	cur := a.translateCfg.Resolved()
	a.saveTranslateProfileLocked(cur)

	var targetProf translate.ProviderProfile
	if saved, ok := a.translateProfiles[p]; ok {
		targetProf = saved
	} else if !cur.IsFreeWeb() && !meta.FreeWeb {
		targetProf = cur.Profile()
	}
	next := cur.WithProfile(p, targetProf)
	a.translateCfg = next
	a.saveTranslateProfileLocked(next)
	a.mu.Unlock()
	a.invalidateOverlayPanes()
	a.invalidateEditor()
	_ = a.SaveSettings()
	return next
}

// SetTranslateTargetLang updates and persists the default target translation language.
func (a *App) SetTranslateTargetLang(lang translate.TargetLang) {
	if a == nil {
		return
	}
	lang = translate.NormalizeTargetLang(string(lang))
	a.mu.Lock()
	changed := a.translateCfg.TargetLang != lang
	a.translateCfg.TargetLang = lang
	a.mu.Unlock()
	if changed {
		a.invalidateOverlayPanes()
		a.invalidateEditor()
		_ = a.SaveSettings()
	}
}

// SetTranslateDisplayMode updates and persists the preferred translation display mode
// (Magnetic Liquid Glass Lens vs WeChat-style simple InPlace cover).
func (a *App) SetTranslateDisplayMode(mode translate.DisplayMode) {
	if a == nil {
		return
	}
	mode = translate.NormalizeDisplayMode(string(mode))
	a.mu.Lock()
	changed := a.translateCfg.DisplayMode != mode
	a.translateCfg.DisplayMode = mode
	a.mu.Unlock()
	if changed {
		a.invalidateOverlayPanes()
		a.invalidateEditor()
		_ = a.SaveSettings()
	}
}

// TranslateBlocksStream executes block-streaming text translation via the configured
// OpenAI-compatible provider (or deterministic test hook when set).
func (a *App) TranslateBlocksStream(
	ctx context.Context,
	sources []string,
	target translate.TargetLang,
	onUpdate func(translate.StreamUpdate),
) (translate.StreamUpdate, error) {
	if a == nil {
		return translate.TranslateBlocksStream(ctx, translate.DefaultConfig(), sources, target, onUpdate)
	}
	cfg := a.TranslateConfig()
	a.mu.Lock()
	hook := a.translateBlocksHook
	a.mu.Unlock()
	if hook != nil {
		return hook(ctx, cfg, sources, target, onUpdate)
	}
	return translate.TranslateBlocksStream(ctx, cfg, sources, target, onUpdate)
}

// TranslateTextStream executes single-selection micro-translation via the configured
// provider (or deterministic test hook when set).
func (a *App) TranslateTextStream(
	ctx context.Context,
	text string,
	target translate.TargetLang,
	onUpdate func(string),
) (string, error) {
	return a.TranslateTextStreamWithStatus(ctx, text, target, nil, onUpdate)
}

// TranslateTextStreamWithStatus behaves like TranslateTextStream and reports when
// a reasoning model enters or exits its thinking phase before emitting text.
func (a *App) TranslateTextStreamWithStatus(
	ctx context.Context,
	text string,
	target translate.TargetLang,
	onThinking func(thinking bool),
	onUpdate func(string),
) (string, error) {
	if a == nil {
		return translate.TranslateTextStreamWithStatus(ctx, translate.DefaultConfig(), text, target, onThinking, onUpdate)
	}
	cfg := a.TranslateConfig()
	a.mu.Lock()
	hook := a.translateTextHook
	a.mu.Unlock()
	if hook != nil {
		return hook(ctx, cfg, text, target, onUpdate)
	}
	return translate.TranslateTextStreamWithStatus(ctx, cfg, text, target, onThinking, onUpdate)
}
