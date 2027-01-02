package app

import (
	"fmt"
	"strings"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"koma/internal/canvas"
)

// HotkeyAction identifies one of Koma's configurable global capture shortcuts.
type HotkeyAction string

const (
	HotkeyArea      HotkeyAction = "area"
	HotkeyLong      HotkeyAction = "long"
	HotkeyOCR       HotkeyAction = "ocr"
	HotkeyTranslate HotkeyAction = "translate"
	HotkeyFull      HotkeyAction = "full"
	HotkeyDelay     HotkeyAction = "delay"
	HotkeyPin       HotkeyAction = "pin"
	HotkeyRepeat    HotkeyAction = "repeat"
)

// LocalAction identifies one of Koma's configurable in-app shortcuts (overlay & Studio).
type LocalAction string

const (
	LocalActionOCR         LocalAction = "ocr"
	LocalActionTranslate   LocalAction = "translate"
	LocalActionPin         LocalAction = "pin"
	LocalActionLongCapture LocalAction = "long_capture"
	LocalActionStripFrame  LocalAction = "strip_frame"
	LocalActionEditStudio  LocalAction = "edit_studio"
	LocalActionSmartRedact LocalAction = "smart_redact"
	LocalActionWindowStyle LocalAction = "window_style"
)

// Default global and in-app shortcut accelerators are defined per-platform in
// platform_darwin.go (macOS ⌃⌘ / ⌘ conventions) and platform_other.go (Windows/Linux Ctrl conventions).

type hotkeyMeta struct {
	Action  HotkeyAction
	Label   string
	Default string
}

var hotkeyOrder = []hotkeyMeta{
	{HotkeyArea, "区域截图", DefaultHotkeyArea},
	{HotkeyLong, "滚动长截图", DefaultHotkeyLong},
	{HotkeyOCR, "文字识别", DefaultHotkeyOCR},
	{HotkeyTranslate, "截图翻译", DefaultHotkeyTranslate},
	{HotkeyFull, "全屏截图", DefaultHotkeyFull},
	{HotkeyDelay, "延时 3 秒截图", DefaultHotkeyDelay},
	{HotkeyPin, "从剪贴板贴图", DefaultHotkeyPin},
	{HotkeyRepeat, "重复上次区域", DefaultHotkeyRepeat},
}

type localActionMeta struct {
	Action  LocalAction
	Label   string
	Default string
}

var localActionOrder = []localActionMeta{
	{LocalActionOCR, "提取文字", DefaultLocalOCR},
	{LocalActionTranslate, "翻译文字", DefaultLocalTranslate},
	{LocalActionPin, "贴图到桌面", DefaultLocalPin},
	{LocalActionLongCapture, "转为长截图", DefaultLocalLongCapture},
	{LocalActionStripFrame, "加入多图拼接", DefaultLocalStripFrame},
	{LocalActionEditStudio, "在工作台编辑", DefaultLocalEditStudio},
	{LocalActionSmartRedact, "智能打码", DefaultLocalSmartRedact},
	{LocalActionWindowStyle, "切换窗口样式", DefaultLocalWindowStyle},
}

type parsedBinding struct {
	mods  ui.Modifiers
	key   ui.Key
	valid bool
}

var (
	defaultLocalBindings  map[LocalAction]parsedBinding
	toolShortcutConflicts map[ui.Key]string
)

func init() {
	defaultLocalBindings = make(map[LocalAction]parsedBinding, len(localActionOrder))
	for _, m := range localActionOrder {
		if mods, key, _, ok := parseAcceleratorCanonical(m.Default); ok {
			defaultLocalBindings[m.Action] = parsedBinding{mods: mods, key: key, valid: true}
		}
	}

	toolShortcutConflicts = make(map[ui.Key]string, canvas.ToolCount())
	for i := 0; i < canvas.ToolCount(); i++ {
		t := canvas.Tool(i)
		// ToolLine uses "L" only in Studio; in overlay "L" is the configurable DefaultLocalLongCapture.
		if t == canvas.ToolLine {
			continue
		}
		sc := t.Shortcut()
		if sc == "" {
			continue
		}
		if key, _, ok := parseKeyToken(sc); ok {
			toolShortcutConflicts[key] = t.Name() + "工具"
		}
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

func (a *App) setLocalShortcutLocked(action LocalAction, canonical string) {
	a.localShortcuts[action] = canonical
	if canonical == "" {
		a.localBindings[action] = parsedBinding{}
		return
	}
	mods, key, _, ok := parseAcceleratorCanonical(canonical)
	a.localBindings[action] = parsedBinding{mods: mods, key: key, valid: ok}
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

// LocalShortcutBinding returns the cached modifier and key for an in-app action without allocations.
func (a *App) LocalShortcutBinding(action LocalAction) (ui.Modifiers, ui.Key, bool) {
	if a == nil {
		b := defaultLocalBindings[action]
		return b.mods, b.key, b.valid
	}
	a.mu.Lock()
	b := a.localBindings[action]
	a.mu.Unlock()
	return b.mods, b.key, b.valid
}

// MatchLocalShortcut reports whether the configured shortcut for action fired on c.
// When LocalActionPin is at its default, the legacy Pin alias (⌘P / Ctrl+P) also matches.
func (a *App) MatchLocalShortcut(c *ui.Context, action LocalAction) bool {
	if a == nil {
		return false
	}
	a.mu.Lock()
	b := a.localBindings[action]
	a.mu.Unlock()
	if b.valid && c.Shortcut(b.mods, b.key) {
		return true
	}
	return action == LocalActionPin && b == defaultLocalBindings[LocalActionPin] && matchPrimaryShortcut(c, ui.KeyP)
}

// SetLocalShortcut updates or clears (acc == "") one in-app action shortcut,
// validating against fixed system/tool bindings, other local actions, and global hotkeys.
func (a *App) SetLocalShortcut(action LocalAction, acc string) error {
	acc = strings.TrimSpace(acc)

	var (
		canonical string
		binding   parsedBinding
	)
	if acc != "" {
		mods, key, canon, ok := parseAcceleratorCanonical(acc)
		if !ok {
			return fmt.Errorf("不支持将该按键设为「%s」快捷键", localActionLabel(action))
		}
		if owner := localShortcutConflict(mods, key); owner != "" {
			return fmt.Errorf("快捷键 %s 已被「%s」占用", FormatHotkeyDisplay(canon), owner)
		}
		canonical = canon
		binding = parsedBinding{mods: mods, key: key, valid: true}
	}

	a.mu.Lock()
	if canonical != "" {
		for _, m := range localActionOrder {
			if m.Action != action && strings.EqualFold(a.localShortcuts[m.Action], canonical) {
				a.mu.Unlock()
				return fmt.Errorf("快捷键 %s 已被「%s」使用", FormatHotkeyDisplay(canonical), m.Label)
			}
		}
		if action != LocalActionPin && a.localShortcuts[LocalActionPin] == DefaultLocalPin && strings.EqualFold(canonical, legacyPinAlias) {
			a.mu.Unlock()
			return fmt.Errorf("快捷键 %s 已被「%s」默认兼容快捷键占用", FormatHotkeyDisplay(canonical), localActionLabel(LocalActionPin))
		}
		if action == LocalActionPin && canonical == DefaultLocalPin {
			for _, m := range localActionOrder {
				if m.Action != LocalActionPin && strings.EqualFold(a.localShortcuts[m.Action], legacyPinAlias) {
					a.mu.Unlock()
					return fmt.Errorf("快捷键 %s 已被「%s」使用", FormatHotkeyDisplay(legacyPinAlias), m.Label)
				}
			}
		}
		for _, m := range hotkeyOrder {
			if strings.EqualFold(a.hotkeys[m.Action], canonical) {
				a.mu.Unlock()
				if m.Action == HotkeyOCR && action == LocalActionOCR {
					return fmt.Errorf("快捷键 %s 已设为全局「文字识别」，截图时可直接按下触发", FormatHotkeyDisplay(canonical))
				}
				if m.Action == HotkeyTranslate && action == LocalActionTranslate {
					return fmt.Errorf("快捷键 %s 已设为全局「截图翻译」，截图时可直接按下触发", FormatHotkeyDisplay(canonical))
				}
				return fmt.Errorf("快捷键 %s 已被全局「%s」使用", FormatHotkeyDisplay(canonical), m.Label)
			}
		}
	}
	a.localShortcuts[action] = canonical
	a.localBindings[action] = binding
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
			a.setLocalShortcutLocked(m.Action, m.Default)
		}
	}
	wasPaused := a.hotkeysPaused
	a.mu.Unlock()

	if wasPaused {
		a.ResumeGlobalShortcuts()
	}
	_ = a.SaveSettings()
	if len(skipped) > 0 {
		return fmt.Errorf("部分默认快捷键与全局快捷键冲突：%s", strings.Join(skipped, "、"))
	}
	return nil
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
	case HotkeyTranslate:
		return func() { a.StartTranslateCapture(false) }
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
		a.refreshPlatformMenus()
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
		a.refreshPlatformMenus()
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

// SetHotkey updates or disables (acc == "") one global shortcut, canonicalizes the accelerator,
// validates conflicts, re-registers with the OS when running, persists settings.json, and updates the tray menu.
func (a *App) SetHotkey(action HotkeyAction, acc string) error {
	acc = strings.TrimSpace(acc)
	if acc != "" {
		canon, ok := canonicalizeGlobalHotkey(acc)
		if !ok {
			return fmt.Errorf("不支持将该按键设为「%s」快捷键", hotkeyLabel(action))
		}
		acc = canon
	}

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
		if a.localShortcuts[LocalActionPin] == DefaultLocalPin && strings.EqualFold(acc, legacyPinAlias) {
			a.mu.Unlock()
			return fmt.Errorf("快捷键 %s 已被「%s」默认兼容快捷键占用", FormatHotkeyDisplay(acc), localActionLabel(LocalActionPin))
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
				if !isMacOS && strings.EqualFold(acc, "PrintScreen") {
					return fmt.Errorf("无法注册 %s（请关闭系统「使用 Print Screen 键打开屏幕截图」或检查占用）", FormatHotkeyDisplay(acc))
				}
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
				a.setLocalShortcutLocked(lm.Action, lm.Default)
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

var macKeySymbols = map[string]string{
	"Ctrl":      "⌃",
	"Alt":       "⌥",
	"Shift":     "⇧",
	"Super":     "⌘",
	"Enter":     "↩",
	"Backspace": "⌫",
	"Delete":    "⌦",
	"Escape":    "⎋",
	"Up":        "↑",
	"Down":      "↓",
	"Left":      "←",
	"Right":     "→",
	"NumDec":    "Num.",
	"NumAdd":    "Num+",
	"NumSub":    "Num-",
	"NumMult":   "Num*",
	"NumDiv":    "Num/",
}

// FormatHotkeyDisplay formats a canonical accelerator (e.g. "Ctrl+Shift+A" or "Ctrl+Super+A") for UI display.
func FormatHotkeyDisplay(acc string) string {
	acc = strings.TrimSpace(acc)
	if acc == "" {
		return "未设置"
	}
	parts := strings.Split(acc, "+")
	if isMacOS {
		var sb strings.Builder
		for _, p := range parts {
			if sym, ok := macKeySymbols[p]; ok {
				sb.WriteString(sym)
			} else {
				sb.WriteString(p)
			}
		}
		return sb.String()
	}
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
	return parseShortcutInput(ev, false)
}

// ParseLocalShortcutInput converts a MyGo key-down event into a canonical accelerator
// suitable for window-local shortcuts (allowing solo keys and Shift+Key combos in
// addition to Ctrl/Alt/Win combos). Bare Esc cancels; bare Backspace/Delete clears.
func ParseLocalShortcutInput(ev ui.InputEvent) (acc string, clear, cancel, ignored bool, errMsg string) {
	return parseShortcutInput(ev, true)
}

// isShortcutRecordEvent reports whether ev can commit or control shortcut recording.
// Windows never dispatches WM_KEYDOWN for VK_SNAPSHOT (PrintScreen) — only WM_KEYUP /
// WM_SYSKEYUP — so CodePrintScreen must also be accepted on InputKeyUp.
func isShortcutRecordEvent(ev ui.InputEvent) bool {
	return ev.Kind == ui.InputKeyDown || (ev.Kind == ui.InputKeyUp && ev.Code == ui.CodePrintScreen)
}

func parseShortcutInput(ev ui.InputEvent, allowSolo bool) (acc string, clear, cancel, ignored bool, errMsg string) {
	if !isShortcutRecordEvent(ev) || ev.Repeat {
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
	if allowSolo {
		if _, unsupported := specialCodeNames[ev.Code]; unsupported || ev.Code == ui.CodeNumpadAdd || ev.Code == ui.CodeNumpadMultiply {
			return "", false, false, false, "不支持将该按键设为选区与工作台快捷键"
		}
		if ev.Code == ui.CodeNumpad5 && ev.Key == ui.KeyUnknown {
			return "", false, false, false, "请先开启 NumLock 再使用小键盘数字键"
		}
	}
	keyName, keyAllowsSolo := keyNameFromEvent(ev, !allowSolo)
	if keyName == "" {
		return "", false, false, true, ""
	}
	if !allowSolo && !keyAllowsSolo && ev.Mods&(ui.Ctrl|ui.Alt|ui.Super) == 0 {
		if isMacOS {
			return "", false, false, false, "请搭配 ⌃、⌥ 或 ⌘ 组合键"
		}
		return "", false, false, false, "请搭配 Ctrl、Alt 或 Win 组合键"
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

func parseAcceleratorParts(acc string) (ui.Modifiers, string, bool) {
	acc = strings.TrimSpace(acc)
	if acc == "" {
		return 0, "", false
	}
	parts := strings.Split(acc, "+")
	var mods ui.Modifiers
	for i, raw := range parts {
		tok := strings.TrimSpace(raw)
		if tok == "" {
			return 0, "", false
		}
		if i < len(parts)-1 {
			switch strings.ToLower(tok) {
			case "ctrl", "control":
				mods |= ui.Ctrl
			case "alt", "option", "opt":
				mods |= ui.Alt
			case "shift":
				mods |= ui.Shift
			case "super", "win", "meta", "cmd", "command":
				mods |= ui.Super
			default:
				return 0, "", false
			}
			continue
		}
		return mods, tok, true
	}
	return 0, "", false
}

func parseAcceleratorCanonical(acc string) (ui.Modifiers, ui.Key, string, bool) {
	mods, keyToken, ok := parseAcceleratorParts(acc)
	if !ok {
		return 0, ui.KeyUnknown, "", false
	}
	key, keyName, ok := parseKeyToken(keyToken)
	if !ok {
		return 0, ui.KeyUnknown, "", false
	}
	return mods, key, formatCanonicalAccelerator(mods, keyName), true
}

func canonicalizeGlobalHotkey(acc string) (string, bool) {
	mods, keyToken, ok := parseAcceleratorParts(acc)
	if !ok {
		return "", false
	}
	if _, keyName, ok := parseKeyToken(keyToken); ok {
		return formatCanonicalAccelerator(mods, keyName), true
	}
	if keyName, ok := parseGlobalExtraKeyToken(keyToken); ok {
		return formatCanonicalAccelerator(mods, keyName), true
	}
	return "", false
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

var globalExtraKeyNames = []string{
	"PrintScreen",
	"F13", "F14", "F15", "F16", "F17", "F18", "F19", "F20", "F21", "F22", "F23", "F24",
	"Num0", "Num1", "Num2", "Num3", "Num4", "Num5", "Num6", "Num7", "Num8", "Num9",
	"NumDec", "NumAdd", "NumSub", "NumMult", "NumDiv",
}

func parseGlobalExtraKeyToken(tok string) (string, bool) {
	for _, name := range globalExtraKeyNames {
		if strings.EqualFold(name, tok) {
			return name, true
		}
	}
	return "", false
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
		case ui.KeyB:
			return "模糊工具"
		case ui.KeyI:
			return "吸管取色"
		case ui.KeyC:
			return "裁剪 / 取色复制"
		case ui.KeyBracketLeft, ui.KeyBracketRight:
			return "调节工具尺寸"
		}
		if owner := toolShortcutConflicts[key]; owner != "" {
			return owner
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
	case primaryMod:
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
		case ui.KeyD:
			return "克隆标注"
		case ui.KeyF:
			return "搜索历史截图"
		case ui.KeyA:
			return "全选文字"
		case ui.KeyO:
			return "打开图片"
		case ui.KeyComma:
			return "打开设置"
		case ui.Key0, ui.Key1:
			return "缩放画布"
		}
	case primaryMod | ui.Shift:
		if key == ui.KeyZ {
			return "重做"
		}
	}
	return ""
}

var specialCodeNames = map[ui.KeyCode]string{
	ui.CodePrintScreen: "PrintScreen",
	ui.CodeF13:         "F13", ui.CodeF14: "F14", ui.CodeF15: "F15", ui.CodeF16: "F16",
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

func keyNameFromEvent(ev ui.InputEvent, global bool) (name string, soloAllowed bool) {
	if global {
		if s, ok := specialCodeNames[ev.Code]; ok {
			return s, true
		}
		if s, ok := numpadHotkeyName(ev); ok {
			return s, false
		}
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
