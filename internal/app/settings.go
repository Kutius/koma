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
)

// HotkeyAction identifies one of Koma's configurable global capture shortcuts.
type HotkeyAction string

const (
	HotkeyArea  HotkeyAction = "area"
	HotkeyLong  HotkeyAction = "long"
	HotkeyOCR   HotkeyAction = "ocr"
	HotkeyFull  HotkeyAction = "full"
	HotkeyDelay  HotkeyAction = "delay"
	HotkeyPin    HotkeyAction = "pin"
	HotkeyRepeat HotkeyAction = "repeat"
)

// LocalAction identifies one of Koma's configurable in-app shortcuts (overlay & Studio).
type LocalAction string

const (
	LocalActionOCR         LocalAction = "ocr"
	LocalActionPin         LocalAction = "pin"
	LocalActionLongCapture LocalAction = "long_capture"
	LocalActionEditStudio  LocalAction = "edit_studio"
	LocalActionSmartRedact LocalAction = "smart_redact"
	LocalActionWindowStyle LocalAction = "window_style"
)

// Default global shortcut accelerators.
const (
	DefaultHotkeyArea  = "Ctrl+Shift+A"
	DefaultHotkeyLong  = "Ctrl+Shift+L"
	DefaultHotkeyOCR   = "Ctrl+Shift+O"
	DefaultHotkeyFull  = "Ctrl+Shift+S"
	DefaultHotkeyDelay  = "Ctrl+Shift+D"
	DefaultHotkeyPin    = "Ctrl+Shift+P"
	DefaultHotkeyRepeat = ""

	// Default in-app action shortcuts.
	DefaultLocalOCR         = "Shift+C"
	DefaultLocalPin         = "Ctrl+T"
	DefaultLocalLongCapture = "L"
	DefaultLocalEditStudio  = "E"
	DefaultLocalSmartRedact = "Shift+X"
	DefaultLocalWindowStyle = "W"

	DefaultShortcutOCR = DefaultLocalOCR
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

type hotkeyMeta struct {
	Action  HotkeyAction
	Label   string
	Default string
}

var hotkeyOrder = []hotkeyMeta{
	{HotkeyArea, "区域截图", DefaultHotkeyArea},
	{HotkeyLong, "滚动长截图", DefaultHotkeyLong},
	{HotkeyOCR, "文字识别", DefaultHotkeyOCR},
	{HotkeyFull, "全屏截图", DefaultHotkeyFull},
	{HotkeyDelay, "延时 3 秒截图", DefaultHotkeyDelay},
	{HotkeyPin, "贴图剪贴板", DefaultHotkeyPin},
	{HotkeyRepeat, "重复上次区域", DefaultHotkeyRepeat},
}

type localActionMeta struct {
	Action  LocalAction
	Label   string
	Default string
}

var localActionOrder = []localActionMeta{
	{LocalActionOCR, "提取文字", DefaultLocalOCR},
	{LocalActionPin, "贴图到桌面", DefaultLocalPin},
	{LocalActionLongCapture, "长截图", DefaultLocalLongCapture},
	{LocalActionEditStudio, "转入工作台", DefaultLocalEditStudio},
	{LocalActionSmartRedact, "智能打码", DefaultLocalSmartRedact},
	{LocalActionWindowStyle, "窗口圆角样式", DefaultLocalWindowStyle},
}

func localActionLabel(action LocalAction) string {
	for _, m := range localActionOrder {
		if m.Action == action {
			return m.Label
		}
	}
	return string(action)
}

func localActionDefault(action LocalAction) string {
	for _, m := range localActionOrder {
		if m.Action == action {
			return m.Default
		}
	}
	return ""
}

// persistedSettings uses pointer fields so an explicitly cleared ("") shortcut
// is preserved across restarts rather than overwritten by defaults.
type persistedSettings struct {
	ThemeMode          *string `json:"theme_mode,omitempty"`
	DarkMode           *bool   `json:"dark_mode,omitempty"` // legacy boolean fallback
	HotkeyArea         *string `json:"hotkey_area,omitempty"`
	HotkeyLong         *string `json:"hotkey_long,omitempty"`
	HotkeyOCR          *string `json:"hotkey_ocr,omitempty"`
	HotkeyFull         *string `json:"hotkey_full,omitempty"`
	HotkeyDelay        *string `json:"hotkey_delay,omitempty"`
	HotkeyPin          *string `json:"hotkey_pin,omitempty"`
	HotkeyRepeat       *string `json:"hotkey_repeat,omitempty"`
	SaveDir            *string `json:"save_dir,omitempty"`
	SaveFormat         *string `json:"save_format,omitempty"`
	QuickSave          *bool   `json:"quick_save,omitempty"`
	PersistHistory     *bool   `json:"persist_history,omitempty"`
	WindowCaptureStyle *string           `json:"window_capture_style,omitempty"`
	OCREngine          *string           `json:"ocr_engine,omitempty"`
	OCRAutoCopy        *bool             `json:"ocr_auto_copy,omitempty"`
	ShortcutOCR        *string           `json:"shortcut_ocr,omitempty"` // legacy single-field fallback
	LocalShortcuts     map[string]string `json:"local_shortcuts,omitempty"`
	RedactKeywords     *string           `json:"redact_keywords,omitempty"`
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

func (ps *persistedSettings) hotkeyField(action HotkeyAction) **string {
	switch action {
	case HotkeyArea:
		return &ps.HotkeyArea
	case HotkeyLong:
		return &ps.HotkeyLong
	case HotkeyOCR:
		return &ps.HotkeyOCR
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
			a.hotkeys[m.Action] = strings.TrimSpace(**fp)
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
	if ps.SaveDir != nil {
		a.saveDir = strings.TrimSpace(*ps.SaveDir)
	}
	if ps.SaveFormat != nil {
		a.saveFormat = normalizeSaveFormat(*ps.SaveFormat)
	}
	if ps.QuickSave != nil {
		a.quickSave = *ps.QuickSave
	}
	if ps.PersistHistory != nil {
		a.persistHistory = *ps.PersistHistory
	}
	if ps.WindowCaptureStyle != nil {
		a.windowCaptureStyle = normalizeWindowCaptureStyle(*ps.WindowCaptureStyle)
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
			a.localShortcuts[action] = ""
		} else if _, _, canonical, ok := parseAcceleratorCanonical(raw); ok {
			a.localShortcuts[action] = canonical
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
	if ps.RedactKeywords != nil {
		a.redactKeywords = strings.TrimSpace(*ps.RedactKeywords)
	}
	a.mu.Unlock()
	return nil
}

// SaveSettings writes current preferences to settingsPath when configured.
func (a *App) SaveSettings() error {
	a.mu.Lock()
	path := a.settingsPath
	themeMode := string(normalizeThemeMode(string(a.themeMode)))
	dark := a.darkMode
	saveDir := a.saveDir
	saveFmt := normalizeSaveFormat(a.saveFormat)
	quickSave := a.quickSave
	persistHistory := a.persistHistory
	winCapStyle := string(normalizeWindowCaptureStyle(string(a.windowCaptureStyle)))
	ocrEng := string(ocr.NormalizeEngine(string(a.ocrEngine)))
	ocrAutoCopy := a.ocrAutoCopy
	redactKw := a.redactKeywords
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
		DarkMode:           &dark,
		SaveDir:            &saveDir,
		SaveFormat:         &saveFmt,
		QuickSave:          &quickSave,
		PersistHistory:     &persistHistory,
		WindowCaptureStyle: &winCapStyle,
		OCREngine:          &ocrEng,
		OCRAutoCopy:        &ocrAutoCopy,
		LocalShortcuts:     localOverrides,
		RedactKeywords:     &redactKw,
	}
	for _, m := range hotkeyOrder {
		val := a.hotkeys[m.Action]
		*ps.hotkeyField(m.Action) = &val
	}
	a.mu.Unlock()

	if path == "" {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	data, err := json.MarshalIndent(ps, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, data, 0o644)
}

// OCRDownloadState summarizes PP-OCRv6 availability and active download progress for UI rendering.
type OCRDownloadState struct {
	Engine      ocr.Engine
	Installed   bool
	DiskBytes   int64
	Downloading bool
	Percent     float64
	Stage       string
	ErrMsg      string
}

// SetOCRDataDir overrides where on-demand PP-OCRv6 models are stored (used by tests).
func (a *App) SetOCRDataDir(dir string) {
	a.mu.Lock()
	a.ocrDataDir = strings.TrimSpace(dir)
	p := a.ppocr
	a.mu.Unlock()
	if p != nil {
		p.SetDir(a.OCRDataDir())
	}
}

// OCRDataDir returns the local storage directory for on-demand PP-OCRv6 models and runtime.
func (a *App) OCRDataDir() string {
	a.mu.Lock()
	dir := a.ocrDataDir
	settingsPath := a.settingsPath
	a.mu.Unlock()
	if dir != "" {
		return dir
	}
	if userData, err := mygo.App.Path(mygo.PathUserData); err == nil && userData != "" {
		return filepath.Join(userData, "ocr")
	}
	if settingsPath != "" {
		return filepath.Join(filepath.Dir(settingsPath), "ocr")
	}
	if cfgDir, err := os.UserConfigDir(); err == nil && cfgDir != "" {
		return filepath.Join(cfgDir, "Koma", "ocr")
	}
	return filepath.Join(".", "ocr")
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

// LocalShortcut returns the configured in-app shortcut accelerator for action ("" if disabled).
func (a *App) LocalShortcut(action LocalAction) string {
	if a == nil {
		return localActionDefault(action)
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.localShortcuts[action]
}

// LocalShortcutBinding returns the parsed modifier and key for an in-app action.
func (a *App) LocalShortcutBinding(action LocalAction) (ui.Modifiers, ui.Key, bool) {
	acc := a.LocalShortcut(action)
	if acc == "" {
		return 0, ui.KeyUnknown, false
	}
	mods, key, _, ok := parseAcceleratorCanonical(acc)
	return mods, key, ok
}

// MatchLocalShortcut reports whether the configured shortcut for action fired on c.
func (a *App) MatchLocalShortcut(c *ui.Context, action LocalAction) bool {
	if a == nil {
		return false
	}
	mods, key, ok := a.LocalShortcutBinding(action)
	return ok && c.Shortcut(mods, key)
}

// SetLocalShortcut updates or clears (acc == "") one in-app action shortcut,
// validating against fixed system/tool bindings, other local actions, and global hotkeys.
func (a *App) SetLocalShortcut(action LocalAction, acc string) error {
	acc = strings.TrimSpace(acc)

	var canonical string
	if acc != "" {
		mods, key, canon, ok := parseAcceleratorCanonical(acc)
		if !ok {
			return fmt.Errorf("不支持将该按键设为「%s」快捷键", localActionLabel(action))
		}
		if owner := localShortcutConflict(mods, key); owner != "" {
			return fmt.Errorf("快捷键 %s 已被「%s」占用", FormatHotkeyDisplay(canon), owner)
		}
		canonical = canon
	}

	a.mu.Lock()
	if canonical != "" {
		for _, m := range localActionOrder {
			if m.Action != action && strings.EqualFold(a.localShortcuts[m.Action], canonical) {
				a.mu.Unlock()
				return fmt.Errorf("快捷键 %s 已被「%s」使用", FormatHotkeyDisplay(canonical), m.Label)
			}
		}
		for _, m := range hotkeyOrder {
			if strings.EqualFold(a.hotkeys[m.Action], canonical) {
				a.mu.Unlock()
				if m.Action == HotkeyOCR && action == LocalActionOCR {
					return fmt.Errorf("快捷键 %s 已设为全局「文字识别」，截屏时可直接按下触发", FormatHotkeyDisplay(canonical))
				}
				return fmt.Errorf("快捷键 %s 已被全局「%s」使用", FormatHotkeyDisplay(canonical), m.Label)
			}
		}
	}
	a.localShortcuts[action] = canonical
	wasPaused := a.hotkeysPaused
	a.mu.Unlock()

	if wasPaused {
		a.ResumeGlobalShortcuts()
	}
	_ = a.SaveSettings()
	return nil
}

// ResetDefaultLocalShortcuts restores all configurable in-app action shortcuts to defaults.
func (a *App) ResetDefaultLocalShortcuts() error {
	a.mu.Lock()
	var skipped []string
	for _, m := range localActionOrder {
		conflict := false
		for _, gm := range hotkeyOrder {
			if strings.EqualFold(a.hotkeys[gm.Action], m.Default) {
				conflict = true
				skipped = append(skipped, fmt.Sprintf("%s (%s)", m.Label, FormatHotkeyDisplay(m.Default)))
				break
			}
		}
		if !conflict {
			a.localShortcuts[m.Action] = m.Default
		}
	}
	wasPaused := a.hotkeysPaused
	a.mu.Unlock()

	if wasPaused {
		a.ResumeGlobalShortcuts()
	}
	_ = a.SaveSettings()
	if len(skipped) > 0 {
		return fmt.Errorf("部分默认快捷键与全局热键冲突：%s", strings.Join(skipped, "、"))
	}
	return nil
}

// OCRShortcut returns the configured in-app OCR shortcut accelerator ("" if disabled).
func (a *App) OCRShortcut() string {
	return a.LocalShortcut(LocalActionOCR)
}

// OCRShortcutBinding returns the parsed modifier and key for the in-app OCR shortcut.
func (a *App) OCRShortcutBinding() (ui.Modifiers, ui.Key, bool) {
	return a.LocalShortcutBinding(LocalActionOCR)
}

// SetOCRShortcut updates or clears (acc == "") the in-app OCR shortcut.
func (a *App) SetOCRShortcut(acc string) error {
	return a.SetLocalShortcut(LocalActionOCR, acc)
}

// writeClipboardText writes text to the OS clipboard (or test hook when configured).
func (a *App) writeClipboardText(txt string) {
	if a != nil {
		a.mu.Lock()
		hook := a.clipboardWriteHook
		a.mu.Unlock()
		if hook != nil {
			hook(txt)
			return
		}
	}
	mygo.Clipboard.WriteText(txt)
}

// writeClipboardImage writes PNG bytes to the OS clipboard (or test hook when configured).
func (a *App) writeClipboardImage(pngBytes []byte) error {
	if a != nil {
		a.mu.Lock()
		hook := a.clipboardImageHook
		a.mu.Unlock()
		if hook != nil {
			hook(pngBytes)
			return nil
		}
	}
	return mygo.Clipboard.WriteImage(pngBytes)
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

// PPOCRInstalled reports whether PP-OCRv6 models and ONNX Runtime are installed locally.
func (a *App) PPOCRInstalled() bool {
	return ocr.Installed(a.OCRDataDir())
}

// PPOCRStatus returns a snapshot of PP-OCRv6 installation & download status.
func (a *App) PPOCRStatus() OCRDownloadState {
	dir := a.OCRDataDir()
	installed := ocr.Installed(dir)
	var disk int64
	if installed {
		disk = ocr.DiskUsageBytes(dir)
	}
	a.mu.Lock()
	st := OCRDownloadState{
		Engine:      ocr.NormalizeEngine(string(a.ocrEngine)),
		Installed:   installed,
		DiskBytes:   disk,
		Downloading: a.ocrDownloading,
		Percent:     a.ocrDownloadPct,
		Stage:       a.ocrDownloadMsg,
		ErrMsg:      a.ocrDownloadErr,
	}
	a.mu.Unlock()
	return st
}

// StartPPOCRDownload downloads and verifies PP-OCRv6 models + ONNX Runtime in the background.
// When download completes successfully, Koma automatically switches to PP-OCRv6.
func (a *App) StartPPOCRDownload() {
	a.mu.Lock()
	if a.ocrDownloading {
		a.mu.Unlock()
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	a.ocrDownloading = true
	a.ocrDownloadPct = 0
	a.ocrDownloadMsg = "准备下载…"
	a.ocrDownloadErr = ""
	a.ocrDownloadStop = cancel
	a.mu.Unlock()
	a.invalidateEditor()

	dir := a.OCRDataDir()
	go func() {
		err := ocr.DownloadPPOCRv6(ctx, dir, func(p ocr.DownloadProgress) {
			a.mu.Lock()
			a.ocrDownloadPct = p.Percent
			a.ocrDownloadMsg = p.Stage
			a.mu.Unlock()
			a.invalidateEditor()
		})

		a.mu.Lock()
		a.ocrDownloading = false
		a.ocrDownloadStop = nil
		if err != nil {
			a.ocrDownloadErr = err.Error()
			a.ocrDownloadMsg = ""
		} else {
			a.ocrDownloadPct = 100
			a.ocrDownloadMsg = ""
			a.ocrDownloadErr = ""
			a.ocrEngine = ocr.EnginePPOCRv6
		}
		p := a.ppocr
		a.mu.Unlock()

		if err == nil {
			if p != nil {
				p.SetDir(dir)
			}
			_ = a.SaveSettings()
			a.NotifyToast("PP-OCRv6 模型已就绪，已切换为高精度识别")
		} else if !strings.Contains(err.Error(), "取消") {
			a.NotifyToast("PP-OCRv6 下载失败")
		}
		a.invalidateEditor()
	}()
}

// CancelPPOCRDownload cancels an active PP-OCRv6 download if one is in progress.
func (a *App) CancelPPOCRDownload() {
	a.mu.Lock()
	cancel := a.ocrDownloadStop
	a.ocrDownloadStop = nil
	a.mu.Unlock()
	if cancel != nil {
		cancel()
	}
}

// DeletePPOCRModels unloads active ONNX sessions, removes local PP-OCRv6 files,
// and switches the active OCR engine back to system native OCR.
func (a *App) DeletePPOCRModels() error {
	a.CancelPPOCRDownload()
	a.mu.Lock()
	p := a.ppocr
	a.mu.Unlock()
	if p != nil {
		p.Release()
	}
	err := ocr.Uninstall(a.OCRDataDir())
	a.mu.Lock()
	if a.ocrEngine == ocr.EnginePPOCRv6 {
		a.ocrEngine = ocr.EngineSystem
	}
	a.ocrDownloadErr = ""
	a.mu.Unlock()
	_ = a.SaveSettings()
	reclaimMemoryAsync()
	a.invalidateEditor()
	if err == nil {
		a.NotifyToast("已清理 PP-OCRv6 模型并切换回系统原生 OCR")
	}
	return err
}

func (a *App) invalidateEditor() {
	a.mu.Lock()
	w := a.editorWin
	a.mu.Unlock()
	if w != nil {
		w.Update(func() {})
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

// Hotkey returns the configured global shortcut accelerator for action ("" if disabled).
func (a *App) Hotkey(action HotkeyAction) string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.hotkeys[action]
}

func (a *App) hotkeyHandler(action HotkeyAction) func() {
	switch action {
	case HotkeyArea:
		return func() { a.StartAreaCapture(false) }
	case HotkeyLong:
		return func() { a.StartLongCapture(false) }
	case HotkeyOCR:
		return func() { a.StartOCRCapture(false) }
	case HotkeyFull:
		return func() { a.CaptureFullscreen(false) }
	case HotkeyDelay:
		return func() { a.StartDelayedCapture(3) }
	case HotkeyPin:
		return a.PinFromClipboard
	case HotkeyRepeat:
		return func() { a.RepeatLastAreaCapture(false) }
	default:
		return func() {}
	}
}

func hotkeyLabel(action HotkeyAction) string {
	for _, m := range hotkeyOrder {
		if m.Action == action {
			return m.Label
		}
	}
	return string(action)
}

// PauseGlobalShortcuts temporarily unregisters all Koma global shortcuts while the
// user is recording a new shortcut so pressing an existing combo doesn't fire it.
func (a *App) PauseGlobalShortcuts() {
	a.mu.Lock()
	if a.hotkeysPaused {
		a.mu.Unlock()
		return
	}
	a.hotkeysPaused = true
	a.mu.Unlock()
	if mygo.App.IsReady() {
		mygo.GlobalShortcut.UnregisterAll()
	}
}

// ResumeGlobalShortcuts re-registers all configured non-empty global shortcuts.
func (a *App) ResumeGlobalShortcuts() {
	a.mu.Lock()
	wasPaused := a.hotkeysPaused
	a.hotkeysPaused = false
	a.mu.Unlock()
	if wasPaused {
		a.reregisterAllGlobalShortcuts()
	}
}

func (a *App) reregisterAllGlobalShortcuts() []string {
	if !mygo.App.IsReady() {
		return nil
	}
	mygo.GlobalShortcut.UnregisterAll()

	a.mu.Lock()
	type hkPair struct {
		action HotkeyAction
		acc    string
	}
	pairs := make([]hkPair, 0, len(hotkeyOrder))
	for _, m := range hotkeyOrder {
		pairs = append(pairs, hkPair{action: m.Action, acc: a.hotkeys[m.Action]})
	}
	a.mu.Unlock()

	var failed []string
	for _, p := range pairs {
		if p.acc == "" {
			continue
		}
		if err := mygo.GlobalShortcut.Register(p.acc, a.hotkeyHandler(p.action)); err != nil {
			failed = append(failed, fmt.Sprintf("%s (%s)", hotkeyLabel(p.action), FormatHotkeyDisplay(p.acc)))
		}
	}
	return failed
}

// SetHotkey updates or disables (acc == "") one global shortcut, validates conflicts,
// re-registers with the OS when running, persists settings.json, and updates the tray menu.
func (a *App) SetHotkey(action HotkeyAction, acc string) error {
	acc = strings.TrimSpace(acc)

	a.mu.Lock()
	if acc != "" {
		for _, m := range hotkeyOrder {
			if m.Action != action && strings.EqualFold(a.hotkeys[m.Action], acc) {
				a.mu.Unlock()
				return fmt.Errorf("快捷键 %s 已被「%s」使用", FormatHotkeyDisplay(acc), m.Label)
			}
		}
		for _, m := range localActionOrder {
			if cur := a.localShortcuts[m.Action]; cur != "" && strings.EqualFold(cur, acc) {
				a.mu.Unlock()
				return fmt.Errorf("快捷键 %s 已被「%s」使用", FormatHotkeyDisplay(acc), m.Label)
			}
		}
	}
	oldAcc := a.hotkeys[action]
	wasPaused := a.hotkeysPaused
	a.mu.Unlock()

	if strings.EqualFold(oldAcc, acc) {
		if wasPaused {
			a.ResumeGlobalShortcuts()
		}
		return nil
	}

	if mygo.App.IsReady() {
		mygo.GlobalShortcut.UnregisterAll()
		if acc != "" {
			if err := mygo.GlobalShortcut.Register(acc, a.hotkeyHandler(action)); err != nil {
				a.mu.Lock()
				a.hotkeysPaused = false
				a.mu.Unlock()
				a.reregisterAllGlobalShortcuts()
				return fmt.Errorf("无法注册 %s（可能已被其他程序占用）", FormatHotkeyDisplay(acc))
			}
		}
	}

	a.mu.Lock()
	a.hotkeys[action] = acc
	a.hotkeysPaused = false
	a.mu.Unlock()

	if mygo.App.IsReady() {
		a.reregisterAllGlobalShortcuts()
	}
	_ = a.SaveSettings()
	a.refreshTrayMenu()
	return nil
}

// ResetDefaultHotkeys restores all global shortcuts to their default bindings.
func (a *App) ResetDefaultHotkeys() error {
	a.mu.Lock()
	for _, m := range hotkeyOrder {
		a.hotkeys[m.Action] = m.Default
		for _, lm := range localActionOrder {
			if cur := a.localShortcuts[lm.Action]; cur != "" && strings.EqualFold(cur, m.Default) {
				a.localShortcuts[lm.Action] = lm.Default
			}
		}
	}
	a.hotkeysPaused = false
	a.mu.Unlock()

	failed := a.reregisterAllGlobalShortcuts()
	_ = a.SaveSettings()
	a.refreshTrayMenu()
	if len(failed) > 0 {
		return fmt.Errorf("部分默认快捷键被占用：%s", strings.Join(failed, "、"))
	}
	return nil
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

// FormatHotkeyDisplay formats a canonical accelerator (e.g. "Ctrl+Shift+A") for UI display.
func FormatHotkeyDisplay(acc string) string {
	acc = strings.TrimSpace(acc)
	if acc == "" {
		return "未设置"
	}
	parts := strings.Split(acc, "+")
	for i, p := range parts {
		switch p {
		case "Super":
			parts[i] = "Win"
		case "PrintScreen":
			parts[i] = "PrtSc"
		case "NumDec":
			parts[i] = "Num."
		case "NumAdd":
			parts[i] = "Num+"
		case "NumSub":
			parts[i] = "Num-"
		case "NumMult":
			parts[i] = "Num*"
		case "NumDiv":
			parts[i] = "Num/"
		}
	}
	return strings.Join(parts, " + ")
}

// FormatHotkeyTooltip appends the shortcut in parentheses when bound, or returns label alone.
func FormatHotkeyTooltip(label, acc string) string {
	if strings.TrimSpace(acc) == "" {
		return label
	}
	return fmt.Sprintf("%s (%s)", label, FormatHotkeyDisplay(acc))
}

// ParseHotkeyInput converts a MyGo key-down event into a canonical MyGo GlobalShortcut
// accelerator string. It returns clear=true on bare Backspace/Delete, cancel=true on bare
// Escape, ignored=true on pure modifier presses/repeats, or errMsg for invalid combos.
func ParseHotkeyInput(ev ui.InputEvent) (acc string, clear, cancel, ignored bool, errMsg string) {
	if ev.Kind != ui.InputKeyDown || ev.Repeat {
		return "", false, false, true, ""
	}
	// Ignore standalone modifier or lock key presses while recording.
	switch ev.Code {
	case ui.CodeControlLeft, ui.CodeControlRight,
		ui.CodeShiftLeft, ui.CodeShiftRight,
		ui.CodeAltLeft, ui.CodeAltRight,
		ui.CodeSuperLeft, ui.CodeSuperRight,
		ui.CodeCapsLock, ui.CodeNumLock, ui.CodeScrollLock:
		return "", false, false, true, ""
	}

	if ev.Mods == 0 {
		if ev.Key == ui.KeyEscape {
			return "", false, true, false, ""
		}
		if ev.Key == ui.KeyBackspace || ev.Key == ui.KeyDelete {
			return "", true, false, false, ""
		}
	}

	keyName, allowSolo := hotkeyNameFromEvent(ev)
	if keyName == "" {
		return "", false, false, true, ""
	}

	hasPrimaryMod := ev.Mods&(ui.Ctrl|ui.Alt|ui.Super) != 0
	if !allowSolo && !hasPrimaryMod {
		return "", false, false, false, "请搭配 Ctrl、Alt 或 Win 组合键"
	}

	return formatCanonicalAccelerator(ev.Mods, keyName), false, false, false, ""
}

// ParseLocalShortcutInput converts a MyGo key-down event into a canonical accelerator
// suitable for window-local shortcuts (allowing solo keys and Shift+Key combos in
// addition to Ctrl/Alt/Win combos). Bare Esc cancels; bare Backspace/Delete clears.
func ParseLocalShortcutInput(ev ui.InputEvent) (acc string, clear, cancel, ignored bool, errMsg string) {
	if ev.Kind != ui.InputKeyDown || ev.Repeat {
		return "", false, false, true, ""
	}
	switch ev.Code {
	case ui.CodeControlLeft, ui.CodeControlRight,
		ui.CodeShiftLeft, ui.CodeShiftRight,
		ui.CodeAltLeft, ui.CodeAltRight,
		ui.CodeSuperLeft, ui.CodeSuperRight,
		ui.CodeCapsLock, ui.CodeNumLock, ui.CodeScrollLock:
		return "", false, false, true, ""
	}
	if ev.Mods == 0 {
		if ev.Key == ui.KeyEscape {
			return "", false, true, false, ""
		}
		if ev.Key == ui.KeyBackspace || ev.Key == ui.KeyDelete {
			return "", true, false, false, ""
		}
	}
	if _, unsupported := specialCodeNames[ev.Code]; unsupported || ev.Code == ui.CodeNumpadAdd || ev.Code == ui.CodeNumpadMultiply {
		return "", false, false, false, "不支持将该按键设为选区与工作台快捷键"
	}
	if ev.Code == ui.CodeNumpad5 && ev.Key == ui.KeyUnknown {
		return "", false, false, false, "请先开启 NumLock 再使用小键盘数字键"
	}
	keyName := localKeyNameFromEvent(ev)
	if keyName == "" {
		return "", false, false, true, ""
	}
	return formatCanonicalAccelerator(ev.Mods, keyName), false, false, false, ""
}

func formatCanonicalAccelerator(mods ui.Modifiers, keyName string) string {
	var parts []string
	if mods&ui.Ctrl != 0 {
		parts = append(parts, "Ctrl")
	}
	if mods&ui.Alt != 0 {
		parts = append(parts, "Alt")
	}
	if mods&ui.Shift != 0 {
		parts = append(parts, "Shift")
	}
	if mods&ui.Super != 0 {
		parts = append(parts, "Super")
	}
	parts = append(parts, keyName)
	return strings.Join(parts, "+")
}

// ParseAccelerator parses a canonical accelerator string (e.g. "Shift+C", "Alt+O", "F2")
// into a MyGo (Modifiers, Key) pair for c.Shortcut matching.
func ParseAccelerator(acc string) (ui.Modifiers, ui.Key, bool) {
	mods, key, _, ok := parseAcceleratorCanonical(acc)
	return mods, key, ok
}

func parseAcceleratorCanonical(acc string) (ui.Modifiers, ui.Key, string, bool) {
	acc = strings.TrimSpace(acc)
	if acc == "" {
		return 0, ui.KeyUnknown, "", false
	}
	parts := strings.Split(acc, "+")
	var mods ui.Modifiers
	keyToken := ""
	for i, raw := range parts {
		tok := strings.TrimSpace(raw)
		if tok == "" {
			return 0, ui.KeyUnknown, "", false
		}
		if i < len(parts)-1 {
			switch strings.ToLower(tok) {
			case "ctrl", "control":
				mods |= ui.Ctrl
			case "alt":
				mods |= ui.Alt
			case "shift":
				mods |= ui.Shift
			case "super", "win", "meta":
				mods |= ui.Super
			default:
				return 0, ui.KeyUnknown, "", false
			}
			continue
		}
		keyToken = tok
	}
	key, keyName, ok := parseKeyToken(keyToken)
	if !ok {
		return 0, ui.KeyUnknown, "", false
	}
	return mods, key, formatCanonicalAccelerator(mods, keyName), true
}

func parseKeyToken(tok string) (ui.Key, string, bool) {
	if len(tok) == 1 {
		b := tok[0]
		if b >= 'a' && b <= 'z' {
			b -= 'a' - 'A'
		}
		if b >= 'A' && b <= 'Z' {
			return ui.KeyA + ui.Key(b-'A'), string(b), true
		}
		if b >= '0' && b <= '9' {
			return ui.Key0 + ui.Key(b-'0'), string(b), true
		}
	}
	upper := strings.ToUpper(tok)
	if len(upper) >= 2 && upper[0] == 'F' {
		var n int
		if _, err := fmt.Sscanf(upper[1:], "%d", &n); err == nil && n >= 1 && n <= 12 && fmt.Sprintf("F%d", n) == upper {
			return ui.KeyF1 + ui.Key(n-1), upper, true
		}
	}
	for k, name := range specialKeyNames {
		if strings.EqualFold(name, tok) {
			return k, name, true
		}
	}
	return ui.KeyUnknown, "", false
}

func localShortcutConflict(mods ui.Modifiers, key ui.Key) string {
	switch mods {
	case 0:
		switch key {
		case ui.KeyEscape:
			return "取消 / 退出"
		case ui.KeyEnter:
			return "完成截图"
		case ui.KeySpace:
			return "窗口吸附"
		case ui.KeyTab:
			return "切换吸附 / 色值格式"
		case ui.KeyBackspace, ui.KeyDelete:
			return "删除标注"
		case ui.KeyLeft, ui.KeyRight, ui.KeyUp, ui.KeyDown:
			return "方向键微调"
		case ui.KeyF1:
			return "快捷键帮助"
		case ui.KeyR:
			return "矩形工具"
		case ui.KeyO:
			return "椭圆工具"
		case ui.KeyA:
			return "箭头工具"
		case ui.KeyP:
			return "画笔工具"
		case ui.KeyH:
			return "荧光笔工具"
		case ui.KeyX:
			return "马赛克工具"
		case ui.KeyB:
			return "模糊工具"
		case ui.KeyT:
			return "文字工具"
		case ui.KeyN:
			return "序号工具"
		case ui.KeyM:
			return "测距工具"
		case ui.KeyV:
			return "选择工具"
		case ui.KeyS:
			return "聚光灯工具"
		case ui.KeyC:
			return "裁剪 / 取色复制"
		case ui.KeyBracketLeft, ui.KeyBracketRight:
			return "调节工具尺寸"
		}
	case ui.Shift:
		switch key {
		case ui.KeyTab:
			return "切换吸附层级"
		case ui.KeyLeft, ui.KeyRight, ui.KeyUp, ui.KeyDown:
			return "大步微调"
		case ui.KeyS:
			return "保存 HDR 原图"
		}
	case ui.Alt:
		switch key {
		case ui.KeyLeft, ui.KeyRight, ui.KeyUp, ui.KeyDown:
			return "调整选区边界"
		}
	case ui.Ctrl:
		switch key {
		case ui.KeyC:
			return "复制"
		case ui.KeyV:
			return "粘贴"
		case ui.KeyS:
			return "保存"
		case ui.KeyZ:
			return "撤销"
		case ui.KeyY:
			return "重做"
		case ui.KeyA:
			return "全选文字"
		case ui.KeyO:
			return "打开图片"
		case ui.KeyComma:
			return "打开设置"
		case ui.Key0, ui.Key1:
			return "缩放画布"
		}
	case ui.Ctrl | ui.Shift:
		if key == ui.KeyZ {
			return "重做"
		}
	}
	return ""
}

func localKeyNameFromEvent(ev ui.InputEvent) string {
	k := ev.Key
	if k == ui.KeyUnknown {
		k = ev.PhysicalKey
	}
	if k >= ui.KeyA && k <= ui.KeyZ {
		return string(rune('A' + (k - ui.KeyA)))
	}
	if k >= ui.Key0 && k <= ui.Key9 {
		return string(rune('0' + (k - ui.Key0)))
	}
	if k >= ui.KeyF1 && k <= ui.KeyF12 {
		return fmt.Sprintf("F%d", int(k-ui.KeyF1)+1)
	}
	return specialKeyNames[k]
}

var specialCodeNames = map[ui.KeyCode]string{
	ui.CodePrintScreen: "PrintScreen",
	ui.CodeF13: "F13", ui.CodeF14: "F14", ui.CodeF15: "F15", ui.CodeF16: "F16",
	ui.CodeF17: "F17", ui.CodeF18: "F18", ui.CodeF19: "F19", ui.CodeF20: "F20",
	ui.CodeF21: "F21", ui.CodeF22: "F22", ui.CodeF23: "F23", ui.CodeF24: "F24",
}

var specialKeyNames = map[ui.Key]string{
	ui.KeySpace: "Space", ui.KeyTab: "Tab", ui.KeyEnter: "Enter",
	ui.KeyInsert: "Insert", ui.KeyDelete: "Delete", ui.KeyBackspace: "Backspace",
	ui.KeyHome: "Home", ui.KeyEnd: "End", ui.KeyPageUp: "PageUp", ui.KeyPageDown: "PageDown",
	ui.KeyUp: "Up", ui.KeyDown: "Down", ui.KeyLeft: "Left", ui.KeyRight: "Right",
	ui.KeyMinus: "-", ui.KeyEqual: "=", ui.KeyComma: ",", ui.KeyPeriod: ".",
	ui.KeySlash: "/", ui.KeySemicolon: ";", ui.KeyQuote: "'",
	ui.KeyBracketLeft: "[", ui.KeyBracketRight: "]", ui.KeyBackslash: "\\", ui.KeyBackquote: "`",
}

var numpadDigitCodes = map[ui.KeyCode]struct {
	key  ui.Key
	name string
}{
	ui.CodeNumpad0: {ui.Key0, "Num0"},
	ui.CodeNumpad1: {ui.Key1, "Num1"},
	ui.CodeNumpad2: {ui.Key2, "Num2"},
	ui.CodeNumpad3: {ui.Key3, "Num3"},
	ui.CodeNumpad4: {ui.Key4, "Num4"},
	ui.CodeNumpad5: {ui.Key5, "Num5"},
	ui.CodeNumpad6: {ui.Key6, "Num6"},
	ui.CodeNumpad7: {ui.Key7, "Num7"},
	ui.CodeNumpad8: {ui.Key8, "Num8"},
	ui.CodeNumpad9: {ui.Key9, "Num9"},
}

func numpadHotkeyName(ev ui.InputEvent) (string, bool) {
	if d, ok := numpadDigitCodes[ev.Code]; ok {
		// Only bind VK_NUMPAD0..9 when Windows produced the numpad digit
		// (NumLock on) or a raw keycode without a layout Key (NumLock-off
		// Numpad5 / synthetic CodeDown). When NumLock is off (or Shift
		// temporarily inverts it), Windows emits VK_INSERT/VK_END/VK_UP/etc.,
		// so fall through to ev.Key so RegisterHotKey matches the VK Windows
		// actually delivers.
		if ev.Key == ui.KeyUnknown || ev.Key == d.key {
			return d.name, true
		}
		return "", false
	}
	switch ev.Code {
	case ui.CodeNumpadDecimal:
		if ev.Key == ui.KeyUnknown || ev.Key == ui.KeyPeriod {
			return "NumDec", true
		}
	case ui.CodeNumpadAdd:
		return "NumAdd", true
	case ui.CodeNumpadSubtract:
		return "NumSub", true
	case ui.CodeNumpadMultiply:
		return "NumMult", true
	case ui.CodeNumpadDivide:
		return "NumDiv", true
	}
	return "", false
}

func hotkeyNameFromEvent(ev ui.InputEvent) (name string, allowSolo bool) {
	if s, ok := specialCodeNames[ev.Code]; ok {
		return s, true
	}
	if s, ok := numpadHotkeyName(ev); ok {
		return s, false
	}

	k := ev.Key
	if k == ui.KeyUnknown {
		k = ev.PhysicalKey
	}
	if k >= ui.KeyA && k <= ui.KeyZ {
		return string(rune('A' + (k - ui.KeyA))), false
	}
	if k >= ui.Key0 && k <= ui.Key9 {
		return string(rune('0' + (k - ui.Key0))), false
	}
	if k >= ui.KeyF1 && k <= ui.KeyF12 {
		return fmt.Sprintf("F%d", int(k-ui.KeyF1)+1), true
	}
	return specialKeyNames[k], false
}
