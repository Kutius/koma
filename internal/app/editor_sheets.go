package app

import (
	"context"
	"fmt"
	"math"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo/ui"

	"koma/internal/glasswork"
	"koma/internal/icons"
	"koma/internal/ocr"
	"koma/internal/translate"
	"koma/internal/winapi"
)

type settingsTab string

const (
	settingsTabGeneral   settingsTab = "general"
	settingsTabToolbar   settingsTab = "toolbar"
	settingsTabShortcuts settingsTab = "shortcuts"
	settingsTabTranslate settingsTab = "translate"
)

// syncedSelect tracks a glasswork.Select bound value, its popup open flag, and
// the last App-side value synced into it. ui.SelectBaseOpen mutates *Selected
// during afterInput on frame N and delivers trig.Changed() / OnSelect on frame
// N+1, so per-frame sync must only pull external App changes (cur != synced)
// without clobbering an in-flight user selection.
type syncedSelect[T comparable] struct {
	choice T
	synced T
	open   bool
}

func (s *syncedSelect[T]) sync(cur T) {
	var zero T
	if s.choice == zero || cur != s.synced {
		s.choice = cur
		s.synced = cur
	}
}

func (s *syncedSelect[T]) set(v T) {
	s.choice = v
	s.synced = v
}

// settingsSheetState holds transient UI state for the Settings sheet so
// EditorState stays focused on document editing and canvas navigation.
type settingsSheetState struct {
	settingsOpen           bool
	settingsTab            settingsTab
	settingsHasCrashLog    bool
	openAtLoginToggle      bool
	showMenuBarIconToggle  bool
	showDockIconToggle     bool
	autoCheckUpdatesToggle bool
	quickSaveToggle        bool
	persistHistoryToggle   bool
	pinLockAspectToggle    bool
	autoHideUndoToggle     bool
	themeSelect            syncedSelect[ThemeMode]
	formatSelect           syncedSelect[string]
	winStyleSelect         syncedSelect[WindowCaptureStyle]
	pinStyleSelect         syncedSelect[PinStyle]
	fullscreenModeSelect   syncedSelect[FullscreenCaptureMode]
	ocrEngineSelect        syncedSelect[ocr.Engine]
	uiFontOpen             bool
	annotFontOpen          bool
	ocrAutoCopyToggle      bool
	redactKeywordsInput    string
	translateProviderSel   syncedSelect[translate.Provider]
	translateTargetSel     syncedSelect[translate.TargetLang]
	translateModeSel       syncedSelect[translate.DisplayMode]
	translateBaseURLInput  string
	translateModelInput    string
	translateAPIKeyInput   string
	translateSmartFlip     bool
	translateShowKey       bool
	translateProbeMu       sync.Mutex
	translateProbeGen      int
	translateProbeCancel   context.CancelFunc
	translateTesting       bool
	translateTestOK        bool
	translateTestMsg       string
	recordingHotkey      HotkeyAction
	recordingLocalAction   LocalAction
	settingsErr            string
	hotkeyRecHandles       []ui.Handle
	localRecHandles        []ui.Handle
	permScreenGranted      bool
	permAXGranted          bool
	permCheckedAt          time.Time
}

func newSettingsSheetState() settingsSheetState {
	return settingsSheetState{
		hotkeyRecHandles: make([]ui.Handle, len(hotkeyOrder)),
		localRecHandles:  make([]ui.Handle, len(localActionOrder)),
	}
}

func (s *settingsSheetState) closeSettingsSelects() {
	s.themeSelect.open = false
	s.formatSelect.open = false
	s.winStyleSelect.open = false
	s.pinStyleSelect.open = false
	s.fullscreenModeSelect.open = false
	s.ocrEngineSelect.open = false
	s.translateProviderSel.open = false
	s.translateTargetSel.open = false
	s.translateModeSel.open = false
	s.uiFontOpen = false
	s.annotFontOpen = false
}

func (s *settingsSheetState) syncSelectChoices(a *App) {
	s.themeSelect.sync(a.ThemeMode())
	s.formatSelect.sync(a.SaveFormat())
	s.winStyleSelect.sync(a.WindowCaptureStyle())
	s.pinStyleSelect.sync(a.PinStyle())
	s.fullscreenModeSelect.sync(a.FullscreenCaptureMode())
	s.ocrEngineSelect.sync(a.OCREngine())
	tx := a.TranslateConfig()
	s.translateProviderSel.sync(tx.Provider)
	s.translateTargetSel.sync(tx.TargetLang)
	s.translateModeSel.sync(tx.DisplayMode)
}

func (s *settingsSheetState) anySettingsSelectOpen() bool {
	return s.themeSelect.open || s.formatSelect.open || s.winStyleSelect.open || s.pinStyleSelect.open || s.fullscreenModeSelect.open || s.ocrEngineSelect.open || s.translateProviderSel.open || s.translateTargetSel.open || s.translateModeSel.open || s.uiFontOpen || s.annotFontOpen
}

func (s *settingsSheetState) ensureHotkeyRecHandles() {
	if len(s.hotkeyRecHandles) < len(hotkeyOrder) {
		grown := make([]ui.Handle, len(hotkeyOrder))
		copy(grown, s.hotkeyRecHandles)
		s.hotkeyRecHandles = grown
	}
	if len(s.localRecHandles) < len(localActionOrder) {
		grown := make([]ui.Handle, len(localActionOrder))
		copy(grown, s.localRecHandles)
		s.localRecHandles = grown
	}
}

// OpenSettings syncs OS startup and updater state and opens the Settings sheet on the General tab.
func (e *EditorState) OpenSettings() {
	e.OpenSettingsTab(settingsTabGeneral)
}

// OpenSettingsTab opens the Settings sheet directly on the requested tab.
func (e *EditorState) OpenSettingsTab(tab settingsTab) {
	if tab != settingsTabShortcuts && tab != settingsTabToolbar && tab != settingsTabTranslate {
		tab = settingsTabGeneral
	}
	e.app.SyncOpenAtLogin()
	e.app.SyncUpdaterState()
	e.openAtLoginToggle = e.app.OpenAtLogin()
	e.showMenuBarIconToggle = e.app.ShowMenuBarIcon()
	e.showDockIconToggle = e.app.ShowDockIcon()
	e.autoCheckUpdatesToggle = e.app.AutomaticUpdateChecks()
	e.quickSaveToggle = e.app.QuickSave()
	e.persistHistoryToggle = e.app.PersistHistory()
	e.pinLockAspectToggle = e.app.PinLockAspectRatio()
	e.autoHideUndoToggle = e.app.OverlayAutoHideUndo()
	e.ocrAutoCopyToggle = e.app.OCRAutoCopy()
	e.redactKeywordsInput = e.app.RedactKeywords()
	txCfg := e.app.TranslateConfig()
	e.translateBaseURLInput = txCfg.BaseURL
	e.translateModelInput = txCfg.Model
	e.translateAPIKeyInput = txCfg.APIKey
	e.translateSmartFlip = txCfg.SmartFlip
	e.translateShowKey = false
	e.cancelTranslateProbe(true)
	e.settingsHasCrashLog = e.app.HasCrashLog()
	e.refreshMacOSPermissions(true)
	e.syncSelectChoices(e.app)
	e.stopRecordingHotkey()
	e.closeSettingsSelects()
	e.settingsTab = tab
	e.settingsOpen = true
	e.settingsErr = ""
}

func (e *EditorState) setSettingsTab(tab settingsTab) {
	if tab != settingsTabShortcuts && tab != settingsTabToolbar && tab != settingsTabTranslate {
		tab = settingsTabGeneral
	}
	if e.settingsTab == tab {
		return
	}
	e.stopRecordingHotkey()
	e.closeSettingsSelects()
	e.settingsTab = tab
	e.settingsErr = ""
}

// SyncUpdaterState refreshes Settings toggles after background updater state changes.
func (e *EditorState) SyncUpdaterState() {
	e.autoCheckUpdatesToggle = e.app.AutomaticUpdateChecks()
}

// CloseSettings closes the Settings sheet and restores paused global shortcuts.
func (e *EditorState) CloseSettings() {
	e.stopRecordingHotkey()
	e.cancelTranslateProbe(false)
	e.app.SetRedactKeywords(e.redactKeywordsInput)
	e.commitTranslateInputs()
	e.closeSettingsSelects()
	e.settingsOpen = false
	e.settingsErr = ""
}

func (e *EditorState) cancelTranslateProbe(resetStatus bool) {
	e.translateProbeMu.Lock()
	e.translateProbeGen++
	cancel := e.translateProbeCancel
	e.translateProbeCancel = nil
	e.translateTesting = false
	if resetStatus {
		e.translateTestOK = false
		e.translateTestMsg = ""
	}
	e.translateProbeMu.Unlock()
	if cancel != nil {
		cancel()
	}
}

func (e *EditorState) commitTranslateInputs() {
	cur := e.app.TranslateConfig()
	next := translate.Config{
		Provider:    cur.Provider,
		BaseURL:     strings.TrimSpace(e.translateBaseURLInput),
		Model:       strings.TrimSpace(e.translateModelInput),
		APIKey:      strings.TrimSpace(e.translateAPIKeyInput),
		TargetLang:  cur.TargetLang,
		SmartFlip:   e.translateSmartFlip,
		DisplayMode: cur.DisplayMode,
	}
	if next.Resolved() != cur {
		e.app.SetTranslateConfig(next)
	}
}

func (e *EditorState) startRecordingHotkey(c *ui.Context, idx int, action HotkeyAction) {
	e.ensureHotkeyRecHandles()
	e.recordingLocalAction = ""
	e.recordingHotkey = action
	e.settingsErr = ""
	e.app.PauseGlobalShortcuts()
	if idx >= 0 && idx < len(e.hotkeyRecHandles) {
		e.hotkeyRecHandles[idx].Focus(c)
	}
}

func (e *EditorState) startRecordingLocalAction(c *ui.Context, idx int, action LocalAction) {
	e.ensureHotkeyRecHandles()
	e.recordingHotkey = ""
	e.recordingLocalAction = action
	e.settingsErr = ""
	e.app.PauseGlobalShortcuts()
	if idx >= 0 && idx < len(e.localRecHandles) {
		e.localRecHandles[idx].Focus(c)
	}
}

func (e *EditorState) stopRecordingHotkey() {
	if e.recordingHotkey != "" || e.recordingLocalAction != "" {
		e.recordingHotkey = ""
		e.recordingLocalAction = ""
		e.app.ResumeGlobalShortcuts()
	}
}

func (e *EditorState) commitHotkey(action HotkeyAction, acc string) {
	err := e.app.SetHotkey(action, acc)
	e.recordingHotkey = ""
	e.recordingLocalAction = ""
	if err != nil {
		e.settingsErr = err.Error()
		return
	}
	e.settingsErr = ""
	if acc == "" {
		e.SetToast("已清除「" + hotkeyLabel(action) + "」快捷键")
	} else {
		e.SetToast(fmt.Sprintf("已设置「%s」为 %s", hotkeyLabel(action), FormatHotkeyDisplay(acc)))
	}
}

func (e *EditorState) commitLocalAction(action LocalAction, acc string) {
	err := e.app.SetLocalShortcut(action, acc)
	e.recordingLocalAction = ""
	e.recordingHotkey = ""
	if err != nil {
		e.settingsErr = err.Error()
		return
	}
	e.settingsErr = ""
	if acc == "" {
		e.SetToast("已清除「" + localActionLabel(action) + "」快捷键")
	} else {
		e.SetToast(fmt.Sprintf("已设置「%s」为 %s", localActionLabel(action), FormatHotkeyDisplay(acc)))
	}
}

func settingsSectionTitle(c *ui.Context, tk appleTokens, title string) {
	ui.Text(c, title).FontSize(11.5).FontWeight(700).LetterSpacing(0.3).
		TextColor(tk.textSecondary).Margin(0, 0, 0, 6)
}

func settingsGroupCard(c *ui.Context, tk appleTokens, body func()) {
	ui.Column(c).Radius(15).Clip().
		Background(tk.groupBg).
		Border(1, tk.groupBorder).
		Children(body)
}

func settingsInsetDivider(c *ui.Context, tk appleTokens) {
	ui.Box(c).Height(1).Margin(0, 12, 0, 14).Background(tk.hairline)
}

func styleSettingsFieldSurface(el ui.Element, tk appleTokens) {
	if tk.dark {
		el.Background(ui.RGBA(255, 255, 255, 0.068)).Border(1, ui.RGBA(255, 255, 255, 0.095))
	} else {
		el.Background(ui.RGBA(255, 255, 255, 0.88)).Border(1, ui.RGBA(0, 0, 0, 0.085))
	}
}

func styleSettingsButtonHover(el ui.Element, tk appleTokens) ui.Color {
	if tk.dark {
		el.Background(ui.RGBA(255, 255, 255, 0.14)).Border(1, ui.RGBA(255, 255, 255, 0.15))
		return ui.Hex("#FFFFFF")
	}
	el.Background(ui.Hex("#FFFFFF")).Border(1, ui.RGBA(0, 0, 0, 0.14))
	return tk.textPrimary
}

func settingsSurfaceBtn(c *ui.Context, tk appleTokens, key, text, label, tip string) bool {
	btn := ui.Row(c.Key(key)).
		Height(28).Padding(0, 12, 0, 12).Radius(14).AlignItems(ui.Center).Shrink(0).
		Role(ui.RoleButton).Label(label).
		Cursor(ui.CursorPointer).Tooltip(tip)
	fg := tk.textPrimary
	if btn.Hovered() {
		fg = styleSettingsButtonHover(btn, tk)
	} else {
		styleSettingsFieldSurface(btn, tk)
	}
	btn.Transition(ui.ElementTransition{Colors: true, Animation: &glasswork.AnimColorFade})
	glasswork.ApplyLiquidButton(btn, glasswork.CompactButtonOpts())
	btn.Children(func() {
		ui.Text(c, text).FontSize(11.5).FontWeight(600).TextColor(fg).SingleLine()
	})
	return btn.Clicked()
}

func settingsDangerPillBtn(c *ui.Context, tk appleTokens, key, text, label, tip string) bool {
	btn := ui.Row(c.Key(key)).
		Height(28).Padding(0, 12, 0, 12).Radius(14).AlignItems(ui.Center).Shrink(0).
		Role(ui.RoleButton).Label(label).
		Cursor(ui.CursorPointer).Tooltip(tip)
	fg := tk.textSecondary
	if btn.Hovered() {
		btn.Background(tk.inks.DangerFill).Border(1, tk.inks.Danger.Alpha(0.28))
		fg = tk.inks.Danger
	} else {
		styleSettingsFieldSurface(btn, tk)
	}
	btn.Transition(ui.ElementTransition{Colors: true, Animation: &glasswork.AnimColorFade})
	glasswork.ApplyLiquidButton(btn, glasswork.CompactButtonOpts())
	btn.Children(func() {
		ui.Text(c, text).FontSize(11.5).FontWeight(600).TextColor(fg).SingleLine()
	})
	return btn.Clicked()
}

func settingsHeaderActionBtn(c *ui.Context, tk appleTokens, key, text, label, tip string) bool {
	btn := ui.Row(c.Key(key)).
		Height(24).Padding(0, 10, 0, 10).Radius(12).AlignItems(ui.Center).
		Role(ui.RoleButton).Label(label).
		Cursor(ui.CursorPointer).Tooltip(tip)
	rCol := tk.textSecondary
	if btn.Hovered() {
		btn.Background(tk.hoverFill)
		rCol = tk.textPrimary
	}
	btn.Transition(ui.ElementTransition{Colors: true, Animation: &glasswork.AnimColorFade})
	glasswork.ApplyLiquidButton(btn, glasswork.CompactButtonOpts())
	btn.Children(func() {
		ui.Text(c, text).FontSize(11).FontWeight(600).TextColor(rCol).SingleLine()
	})
	return btn.Clicked()
}

func settingsBadge(c *ui.Context, text string, bg, border, fg ui.Color, tip string) {
	b := ui.Box(c).Padding(2, 8, 2, 8).Radius(10).Background(bg)
	if border.A > 0 {
		b.Border(1, border)
	}
	b.Children(func() {
		t := ui.Text(c, text).FontSize(11).FontWeight(600).TextColor(fg).SingleLine()
		if tip != "" {
			t.Tooltip(tip)
		}
	})
}

func settingsSelectRow[T comparable](
	c *ui.Context,
	tk appleTokens,
	rowKey, selectKey, title, label, tip string,
	sel *syncedSelect[T],
	width float32,
	options []glasswork.SelectOption[T],
	onSelect func(T),
) {
	ui.Row(c.Key(rowKey)).
		Height(40).Padding(0, 12, 0, 14).AlignItems(ui.Center).Children(func() {
		ui.Text(c, title).FontSize(13).FontWeight(500).TextColor(tk.textPrimary).Grow(1)
		glasswork.Select(c, glasswork.SelectProps[T]{
			Key:      selectKey,
			Label:    label,
			Tooltip:  tip,
			Selected: &sel.choice,
			Open:     &sel.open,
			Width:    width,
			Height:   28,
			Kind:     tk.glass.Kind,
			Accent:   tk.accent,
			AlignEnd: true,
			Options:  options,
			OnSelect: onSelect,
		})
	})
}

func settingsFontRow(
	c *ui.Context,
	tk appleTokens,
	rowKey, pickerKey, title, label, tip string,
	current string,
	open *bool,
	onSelect func(string),
) {
	val := current
	ui.Row(c.Key(rowKey)).
		Height(40).Padding(0, 12, 0, 14).AlignItems(ui.Center).Children(func() {
		ui.Text(c, title).FontSize(13).FontWeight(500).TextColor(tk.textPrimary).Grow(1)
		if glasswork.FontPicker(c, glasswork.FontPickerProps{
			Key:          pickerKey,
			Label:        label,
			Tooltip:      tip,
			Selected:     &val,
			DefaultLabel: "跟随系统",
			Open:         open,
			Width:        164,
			Height:       28,
			PopupWidth:   252,
			Kind:         tk.glass.Kind,
			Accent:       tk.accent,
			AlignEnd:     true,
		}) && onSelect != nil {
			onSelect(val)
		}
	})
}

func (e *EditorState) renderSettingsTabControl(c *ui.Context, tk appleTokens) {
	trackBg := ui.RGBA(118, 118, 128, 0.12)
	trackBorder := ui.RGBA(0, 0, 0, 0.04)
	if tk.dark {
		trackBg = ui.RGBA(0, 0, 0, 0.26)
		trackBorder = ui.RGBA(255, 255, 255, 0.07)
	}
	ui.Row(c.Key("settings-tabs")).
		Height(32).Padding(3).Gap(2).Radius(16).
		Background(trackBg).Border(1, trackBorder).
		AlignItems(ui.Center).Shrink(0).Children(func() {
		tabs := []struct {
			tab   settingsTab
			label string
		}{
			{settingsTabGeneral, "常规"},
			{settingsTabToolbar, "工具栏"},
			{settingsTabShortcuts, "快捷键"},
			{settingsTabTranslate, "翻译"},
		}
		for _, item := range tabs {
			active := e.settingsTab == item.tab
			btn := ui.Row(c.Key("settings-tab-"+string(item.tab))).
				Height(26).Padding(0, 16, 0, 16).Radius(13).
				AlignItems(ui.Center).Justify(ui.Center).Shrink(0).
				Role(ui.RoleButton).Label(item.label).
				Cursor(ui.CursorPointer)
			fg := tk.textSecondary
			if active {
				fg = tk.textPrimary
				if tk.dark {
					fg = ui.Hex("#FFFFFF")
				}
			} else if btn.Hovered() {
				btn.Background(tk.hoverFill)
				fg = tk.textPrimary
			}
			btn.Transition(ui.ElementTransition{Colors: true, Animation: &glasswork.AnimColorFade})
			glasswork.ApplyLiquidButton(btn, glasswork.CompactButtonOpts())
			btn.Children(func() {
				if active {
					glasswork.SlidingSegmentLens(c, "settings-tab-lens", 13, tk.dark)
				}
				ui.Text(c, item.label).FontSize(12).FontWeight(600).TextColor(fg).SingleLine()
			})
			if btn.Clicked() && !active {
				e.setSettingsTab(item.tab)
			}
		}
	})
}

func (e *EditorState) renderSettingsSheet(c *ui.Context, tk appleTokens) {
	if e.settingsTab == "" {
		e.settingsTab = settingsTabGeneral
	}
	e.syncSelectChoices(e.app)
	e.ensureHotkeyRecHandles()

	_, viewH := c.Size()
	// Anchor the sheet's top edge instead of vertically centering it so switching
	// between tabs of different natural heights never shifts the header or makes
	// SlidingAccentLens jump diagonally, while each tab hugs its own content cleanly.
	sheetTargetH := float32(620)
	minTopPad := float32(24)
	if isMacOS {
		sheetTargetH = 664
		minTopPad = 18
	}
	topPad := clamp32((viewH-sheetTargetH)*0.45, minTopPad, 120)
	maxBodyH := max(float32(220), viewH-topPad-132)

	ui.Overlay(c, func() {
		scrimAnim := glasswork.AnimColorFade
		scrim := ui.Column(c.Key("settings-scrim")).
			Absolute().Top(0).Left(0).Right(0).Bottom(0).
			Padding(topPad, 0, 24, 0).
			AlignItems(ui.Center).
			Background(tk.scrim).
			Transition(ui.ElementTransition{
				Animation: &scrimAnim,
				Enter:     &ui.Motion{Opacity: 0},
				Exit:      &ui.Motion{Opacity: 0},
			})
		if scrim.Clicked() {
			e.CloseSettings()
		}
		scrim.Children(func() {
			sheet := ui.Column(c.Key("settings-sheet")).
				Width(792).Padding(24).Gap(18).Radius(28).
				Material(glasswork.Card(tk.glass.Kind)).
				Transition(glasswork.PanelTransition(0, 12))
			sheet.Clicked()
			sheet.Children(func() {
				// Header: brand title (left) + centered Liquid Glass segmented tabs + close button (right)
				ui.Row(c.Key("settings-header")).AlignItems(ui.Center).Children(func() {
					ui.Row(c).Width(140).AlignItems(ui.Center).Gap(9).Shrink(0).Children(func() {
						ui.Icon(c, icons.Settings.Active).Size(19, 19).TextColor(tk.inks.Accent)
						ui.Text(c, "设置").FontSize(17.5).FontWeight(700).LetterSpacing(-0.3).TextColor(tk.textPrimary)
					})
					ui.Box(c).Grow(1)
					e.renderSettingsTabControl(c, tk)
					ui.Box(c).Grow(1)
					ui.Row(c).Width(140).Justify(ui.End).AlignItems(ui.Center).Shrink(0).Children(func() {
						if applePanelCloseBtn(c, tk, "关闭") {
							e.CloseSettings()
						}
					})
				})

				ui.Scroll(c.Key("settings-body-scroll")).MaxHeight(maxBodyH).Gap(18).Children(func() {
					switch e.settingsTab {
					case settingsTabShortcuts:
						e.renderSettingsShortcutsTab(c, tk)
					case settingsTabToolbar:
						e.renderSettingsToolbarTab(c, tk)
					case settingsTabTranslate:
						e.renderSettingsTranslateTab(c, tk)
					default:
						e.renderSettingsGeneralTab(c, tk)
					}
				})

				if e.settingsErr != "" {
					ui.Row(c.Key("settings-err")).
						Padding(8, 12, 8, 12).Radius(12).
						Background(tk.inks.DangerFill).AlignItems(ui.Center).Children(func() {
						ui.Text(c, e.settingsErr).FontSize(12).FontWeight(600).TextColor(tk.inks.Danger)
					})
				}
			})
		})
	})
}

func (e *EditorState) renderSettingsGeneralTab(c *ui.Context, tk appleTokens) {
	// Balanced 2-column macOS Tahoe grouped inset layout:
	// Left: 常规 (3) + 字体 (2) + 更新与诊断 (3)  |  Right: 截图与保存 (5) + 文字识别 (4)
	ui.Row(c.Key("settings-general-columns")).Gap(20).AlignItems(ui.Start).Children(func() {
		// Left column: General + Fonts + Updates
		ui.Column(c).Width(352).Gap(14).Children(func() {
			ui.Column(c).Gap(7).Children(func() {
				settingsSectionTitle(c, tk, "常规")
				settingsGroupCard(c, tk, func() {
					e.renderLiquidSwitchRowTip(c, tk, "settings-autostart", "开机自启",
						fmt.Sprintf("登录 %s 时自动启动并静默驻留%s", platformOSName, traySurfaceName),
						&e.openAtLoginToggle, func(on bool) {
							if err := e.app.SetOpenAtLogin(on); err != nil {
								e.openAtLoginToggle = e.app.OpenAtLogin()
								e.settingsErr = err.Error()
							} else {
								e.settingsErr = ""
								if on {
									e.SetToast("已开启开机自启（后台静默驻留" + traySurfaceName + "）")
								} else {
									e.SetToast("已关闭开机自启")
								}
							}
						})
					settingsInsetDivider(c, tk)

					if isMacOS {
						e.renderLiquidSwitchRowTip(c, tk, "settings-show-menubar", "显示菜单栏图标",
							"在顶部菜单栏显示 Koma 图标。关闭后仍可通过全局快捷键、程序坞或聚焦搜索随时打开",
							&e.showMenuBarIconToggle, func(on bool) {
								e.app.SetShowMenuBarIcon(on)
								if on {
									e.SetToast("已显示菜单栏图标")
								} else if e.app.ShowDockIcon() {
									e.SetToast("已隐藏菜单栏图标，可从程序坞或聚焦搜索打开 Koma")
								} else {
									e.SetToast("已隐藏菜单栏与程序坞图标，可从聚焦搜索或「应用程序」打开 Koma")
								}
							})
						settingsInsetDivider(c, tk)

						e.renderLiquidSwitchRowTip(c, tk, "settings-show-dock", "显示程序坞图标",
							"在程序坞与 ⌘Tab 应用切换器中显示 Koma。关闭后可保持程序坞简洁",
							&e.showDockIconToggle, func(on bool) {
								e.app.SetShowDockIcon(on)
								if on {
									e.SetToast("已显示程序坞图标")
								} else if e.app.ShowMenuBarIcon() {
									e.SetToast("已隐藏程序坞图标，Koma 将仅驻留菜单栏")
								} else {
									e.SetToast("已隐藏程序坞与菜单栏图标，可从聚焦搜索或「应用程序」打开 Koma")
								}
							})
						settingsInsetDivider(c, tk)
					}

					settingsSelectRow(c, tk, "settings-theme-row", "settings-theme-select",
						"外观", "选择外观", "跟随系统或切换浅色/深色外观",
						&e.themeSelect, 132,
						[]glasswork.SelectOption[ThemeMode]{
							{Value: ThemeModeSystem, Label: "跟随系统"},
							{Value: ThemeModeLight, Label: "浅色"},
							{Value: ThemeModeDark, Label: "深色"},
						}, func(m ThemeMode) {
							e.themeSelect.synced = m
							e.app.SetThemeMode(m)
						})
					settingsInsetDivider(c, tk)

					e.renderLiquidSwitchRowTip(c, tk, "settings-persist-history", "重启后保留历史截图",
						"开启后在本地保留最近 120 张截图（上限 128 MB，优先保留已收藏的截图），支持按应用自动归类与搜图中文字；关闭后立即清空本地缓存",
						&e.persistHistoryToggle, func(on bool) {
							e.app.SetPersistHistory(on)
							if on {
								e.SetToast("已开启本地保留历史截图（最多 120 张）")
							} else {
								e.SetToast("已关闭本地保留，并清理历史缓存")
							}
						})
				})
			})

			ui.Column(c).Gap(7).Children(func() {
				settingsSectionTitle(c, tk, "字体")
				settingsGroupCard(c, tk, func() {
					settingsFontRow(c, tk, "settings-ui-font-row", "settings-ui-font-picker",
						"界面字体", "选择界面字体", "设置 Koma 全局界面字体，选择「跟随系统」可恢复默认",
						e.app.UIFont(), &e.uiFontOpen, func(family string) {
							e.app.SetUIFont(family)
							if family == "" {
								e.SetToast("界面字体已恢复跟随系统")
							} else {
								e.SetToast("界面字体已切换为 " + family)
							}
						})
					settingsInsetDivider(c, tk)

					settingsFontRow(c, tk, "settings-annot-font-row", "settings-annot-font-picker",
						"标注字体", "选择标注字体", "设置文字标注工具（T）的默认字体，选择「跟随系统」可恢复默认",
						e.app.AnnotationFont(), &e.annotFontOpen, func(family string) {
							e.app.SetAnnotationFont(family)
							if !e.textEditing && e.selectedAnn() == nil {
								e.annotSession.fontFamily = family
							}
							if family == "" {
								e.SetToast("标注字体已恢复跟随系统")
							} else {
								e.SetToast("标注字体已切换为 " + family)
							}
						})
				})
			})

			ui.Column(c).Gap(7).Children(func() {
				settingsSectionTitle(c, tk, "更新与诊断")
				settingsGroupCard(c, tk, func() {
					e.renderLiquidSwitchRow(c, tk, "settings-autocheck", "自动检查更新", &e.autoCheckUpdatesToggle, func(on bool) {
						e.app.SetAutomaticUpdateChecks(on)
						if on {
							e.SetToast("已开启每日自动检查更新")
						} else {
							e.SetToast("已关闭自动检查更新")
						}
					})
					settingsInsetDivider(c, tk)

					avail := e.app.AvailableUpdate()
					ui.Row(c.Key("settings-update-row")).
						Height(40).Padding(0, 12, 0, 14).Gap(8).AlignItems(ui.Center).Children(func() {
						ui.Row(c).AlignItems(ui.Center).Gap(7).Grow(1).Children(func() {
							ui.Text(c, "版本").FontSize(13).FontWeight(500).TextColor(tk.textPrimary).SingleLine()
							settingsBadge(c, "v"+e.app.AppVersion(), tk.hoverFill, tk.hairline, tk.textSecondary, "")
							if avail != "" {
								settingsBadge(c, "新版本 v"+avail, tk.inks.AccentFill, tk.inks.AccentBorder, tk.inks.Accent, "")
							}
						})

						btnLabel, btnTip := "检查更新", "从 GitHub Releases 检查 Koma 新版本"
						if avail != "" {
							btnLabel = "立即更新"
							btnTip = fmt.Sprintf("查看并安装 Koma v%s", avail)
						}
						checkBtn := ui.Row(c.Key("settings-check-update")).
							Height(28).Padding(0, 12, 0, 10).Gap(5).Radius(14).
							AlignItems(ui.Center).Shrink(0).
							Role(ui.RoleButton).Label(btnLabel).
							Cursor(ui.CursorPointer).Tooltip(btnTip)
						btnFg := tk.textPrimary
						if avail != "" {
							checkBtn.Material(glasswork.Tinted(tk.accent))
							btnFg = ui.Hex("#FFFFFF")
						} else {
							if checkBtn.Hovered() {
								btnFg = styleSettingsButtonHover(checkBtn, tk)
							} else {
								styleSettingsFieldSurface(checkBtn, tk)
							}
							checkBtn.Transition(ui.ElementTransition{Colors: true, Animation: &glasswork.AnimColorFade})
						}
						glasswork.ApplyLiquidButton(checkBtn, glasswork.CompactButtonOpts())
						checkBtn.Children(func() {
							ui.Icon(c, icons.Restart.For(avail != "" || checkBtn.Pressed())).Size(13.5, 13.5).Shrink(0).TextColor(btnFg).ContentTransition(glasswork.ContentIcon)
							ui.Text(c, btnLabel).FontSize(11.5).FontWeight(600).TextColor(btnFg).SingleLine().Shrink(0)
						})
						if checkBtn.Clicked() {
							e.app.CheckForUpdates()
						}
					})
					settingsInsetDivider(c, tk)

					hasCrash := e.settingsHasCrashLog
					ui.Row(c.Key("settings-diag-log-row")).
						Height(40).Padding(0, 12, 0, 14).Gap(8).AlignItems(ui.Center).Children(func() {
						ui.Row(c).AlignItems(ui.Center).Gap(7).Grow(1).Children(func() {
							ui.Text(c, "诊断日志").FontSize(13).FontWeight(500).TextColor(tk.textPrimary).SingleLine()
							if hasCrash {
								settingsBadge(c, "含崩溃记录", tk.inks.DangerFill, tk.inks.Danger.Alpha(0.35), tk.inks.Danger, "检测到上次运行的崩溃记录，反馈问题时可附上 crash.log")
							}
						})

						logBtn := ui.Row(c.Key("settings-open-log-dir")).
							Height(28).Padding(0, 12, 0, 10).Gap(5).Radius(14).
							AlignItems(ui.Center).Shrink(0).
							Role(ui.RoleButton).Label("打开诊断日志目录").
							Cursor(ui.CursorPointer).Tooltip("打开本地崩溃与运行日志目录（不记录剪贴板或识别文本）")
						logFg := tk.textPrimary
						if logBtn.Hovered() {
							logFg = styleSettingsButtonHover(logBtn, tk)
						} else {
							styleSettingsFieldSurface(logBtn, tk)
						}
						logBtn.Transition(ui.ElementTransition{Colors: true, Animation: &glasswork.AnimColorFade})
						glasswork.ApplyLiquidButton(logBtn, glasswork.CompactButtonOpts())
						logBtn.Children(func() {
							ui.Icon(c, icons.FolderOpen.For(logBtn.Hovered() || logBtn.Pressed())).Size(13.5, 13.5).Shrink(0).TextColor(logFg).ContentTransition(glasswork.ContentIcon)
							ui.Text(c, "打开目录").FontSize(11.5).FontWeight(600).TextColor(logFg).SingleLine().Shrink(0)
						})
						if logBtn.Clicked() {
							e.app.OpenLogDir()
						}
					})
				})
			})
		})

		// Right column: Capture & Save + Offline OCR
		ui.Column(c).Grow(1).Gap(14).Children(func() {
			ui.Column(c).Gap(7).Children(func() {
				settingsSectionTitle(c, tk, "截图与保存")
				settingsGroupCard(c, tk, func() {
					settingsSelectRow(c, tk, "settings-winstyle-row", "settings-winstyle-select",
						"窗口截图样式", "选择窗口截图样式", "吸附截取圆角窗口时的默认样式（选区后也可临时切换）",
						&e.winStyleSelect, 132,
						[]glasswork.SelectOption[WindowCaptureStyle]{
							{Value: WindowCaptureRounded, Label: "透明圆角"},
							{Value: WindowCaptureShadow, Label: "圆角 + 投影"},
							{Value: WindowCaptureRect, Label: "原始矩形"},
						}, func(st WindowCaptureStyle) {
							e.winStyleSelect.synced = st
							e.app.SetWindowCaptureStyle(st)
						})
					settingsInsetDivider(c, tk)

					settingsSelectRow(c, tk, "settings-pinstyle-row", "settings-pinstyle-select",
						"贴图样式", "选择贴图样式", "桌面贴图的默认外观（在贴图上按 B 或右键也可单张实时切换）",
						&e.pinStyleSelect, 132,
						[]glasswork.SelectOption[PinStyle]{
							{Value: PinStyleCard, Label: "圆角卡片"},
							{Value: PinStyleShadow, Label: "直角投影"},
							{Value: PinStyleSeamless, Label: "无框原图"},
						}, func(st PinStyle) {
							e.pinStyleSelect.synced = st
							e.app.SetPinStyle(st)
						})
					settingsInsetDivider(c, tk)

					e.renderLiquidSwitchRowTip(c, tk, "settings-pin-lock-aspect", "贴图锁定纵横比",
						"开启后拖动图片贴图边缘缩放时保持原始比例，避免拉伸变形（右键菜单也可单张临时切换）",
						&e.pinLockAspectToggle, func(on bool) {
							e.app.SetPinLockAspectRatio(on)
							if on {
								e.SetToast("已开启贴图锁定纵横比")
							} else {
								e.SetToast("已关闭贴图锁定纵横比，可自由拉伸缩放")
							}
						})
					settingsInsetDivider(c, tk)

					settingsSelectRow(c, tk, "settings-fullscreen-mode-row", "settings-fullscreen-mode-select",
						"全屏截图动作", "选择全屏截图动作", "按下全屏截图快捷键（可设为 F12）时的默认动作，游戏与全屏应用内静默触发不抢焦点",
						&e.fullscreenModeSelect, 152,
						[]glasswork.SelectOption[FullscreenCaptureMode]{
							{Value: FullscreenSaveAndCopy, Label: "自动保存并复制"},
							{Value: FullscreenCopyOnly, Label: "仅复制到剪贴板"},
							{Value: FullscreenOpenStudio, Label: "在工作台打开"},
						}, func(m FullscreenCaptureMode) {
							e.fullscreenModeSelect.synced = m
							e.app.SetFullscreenCaptureMode(m)
						})
					settingsInsetDivider(c, tk)

					e.renderLiquidSwitchRowTip(c, tk, "settings-quicksave", "快速保存",
						"开启后跳过「另存为」弹窗，直接存入下方保存目录",
						&e.quickSaveToggle, func(on bool) {
							e.app.SetQuickSave(on)
							if on {
								e.SetToast("已开启快速保存（保存时跳过弹窗）")
							} else {
								e.SetToast("已关闭快速保存")
							}
						})
					settingsInsetDivider(c, tk)

					settingsSelectRow(c, tk, "settings-format-row", "settings-format-select",
						"默认格式", "选择默认格式", "选择截图默认导出格式",
						&e.formatSelect, 132,
						[]glasswork.SelectOption[string]{
							{Value: SaveFormatPNG, Label: "PNG"},
							{Value: SaveFormatJPEG, Label: "JPEG"},
						}, func(v string) {
							e.formatSelect.synced = v
							e.app.SetSaveFormat(v)
						})
					settingsInsetDivider(c, tk)

					customDir := e.app.SaveDir()
					dirLabel := "系统图片目录"
					if customDir != "" {
						dirLabel = customDir
						if r := []rune(dirLabel); len(r) > 14 {
							dirLabel = "…" + string(r[len(r)-13:])
						}
					}
					ui.Row(c.Key("settings-savedir-row")).
						Height(40).Padding(0, 12, 0, 14).Gap(8).AlignItems(ui.Center).Children(func() {
						ui.Text(c, "保存目录").FontSize(13).FontWeight(500).TextColor(tk.textPrimary).SingleLine().Shrink(0)
						ui.Box(c).Grow(1)
						ui.Text(c, dirLabel).FontSize(11.5).FontWeight(500).TextColor(tk.textTertiary).SingleLine().Shrink(1).Tooltip(e.app.EffectiveSaveDir())
						if glassMiniBtn(c, tk.inks, icons.FolderOpen, "打开保存目录", false, false) {
							e.app.OpenSaveDir()
						}
						if settingsSurfaceBtn(c, tk, "settings-choose-dir", "更改", "更改保存目录", "选择默认保存目录") {
							e.app.ChooseSaveDir()
						}
						if customDir != "" && glassMiniBtn(c, tk.inks, icons.Close, "恢复默认保存目录", false, false) {
							e.app.SetSaveDir("")
							e.SetToast("已恢复系统默认图片目录")
						}
					})
				})
			})

			ocrSt := e.app.PPOCRStatus()
			ui.Column(c).Gap(7).Children(func() {
				settingsSectionTitle(c, tk, "文字识别")
				settingsGroupCard(c, tk, func() {
					ppocrBadge := ""
					if ocrSt.Downloading {
						ppocrBadge = "下载中"
					} else if !ocrSt.Installed {
						ppocrBadge = "需下载"
					}
					settingsSelectRow(c, tk, "settings-ocr-engine-row", "settings-ocr-engine-select",
						"识别引擎", "选择识别引擎", "系统原生开箱即用；PP-OCRv6 需下载本地模型，识别精度更高",
						&e.ocrEngineSelect, 148,
						[]glasswork.SelectOption[ocr.Engine]{
							{Value: ocr.EngineSystem, Label: "系统原生"},
							{Value: ocr.EnginePPOCRv6, Label: "PP-OCRv6", Badge: ppocrBadge},
						}, func(eng ocr.Engine) {
							if eng == ocr.EngineSystem {
								e.ocrEngineSelect.synced = ocr.EngineSystem
								e.app.SetOCREngine(ocr.EngineSystem)
								e.SetToast("已切换为系统原生文字识别")
								return
							}
							if ocrSt.Installed {
								e.ocrEngineSelect.synced = ocr.EnginePPOCRv6
								e.app.SetOCREngine(ocr.EnginePPOCRv6)
								e.SetToast("已切换为本地 PP-OCRv6 高精度识别")
								return
							}
							e.ocrEngineSelect.set(ocrSt.Engine)
							if !ocrSt.Downloading {
								e.app.StartPPOCRDownload()
								e.SetToast("开始下载 PP-OCRv6 本地模型…")
							} else {
								e.SetToast("PP-OCRv6 模型正在下载…")
							}
						})
					settingsInsetDivider(c, tk)

					ui.Row(c.Key("settings-ocr-model-row")).
						Height(40).Padding(0, 12, 0, 14).Gap(8).AlignItems(ui.Center).Children(func() {
						if ocrSt.Downloading {
							stage := ocrSt.Stage
							if stage == "" {
								stage = "下载中…"
							}
							ui.Text(c, stage).FontSize(12).FontWeight(500).TextColor(tk.textPrimary).SingleLine().Shrink(0)

							pct := clamp32(float32(ocrSt.Percent/100.0), 0, 1)
							trackCol := tk.hairline
							if tk.dark {
								trackCol = ui.RGBA(255, 255, 255, 0.16)
							}
							accentCol := tk.accent
							ui.Box(c.Key("settings-ocr-progress")).Height(6).Grow(1).Radius(3).Draw(func(pt *ui.Painter, r ui.Rect) {
								pt.Fill(r, trackCol, r.H/2)
								if pct > 0.01 {
									pt.Fill(ui.Rect{X: r.X, Y: r.Y, W: max(r.H, r.W*pct), H: r.H}, accentCol, r.H/2)
								}
							})

							ui.Textf(c, "%d%%", int(math.Round(ocrSt.Percent))).
								FontSize(11.5).FontWeight(600).TextColor(tk.inks.Accent).SingleLine().Shrink(0).
								ContentTransition(glasswork.ContentNumeric)

							if settingsDangerPillBtn(c, tk, "settings-ocr-cancel", "取消", "取消下载", "取消 PP-OCRv6 模型下载") {
								e.app.CancelPPOCRDownload()
							}
						} else if ocrSt.Installed {
							ui.Row(c).AlignItems(ui.Center).Gap(8).Grow(1).Children(func() {
								ui.Text(c, "PP-OCRv6").FontSize(13).FontWeight(500).TextColor(tk.textPrimary).SingleLine()
								settingsBadge(c, "已就绪", tk.inks.AccentFill, tk.inks.AccentBorder, tk.inks.Accent, "")
							})
							if settingsDangerPillBtn(c, tk, "settings-ocr-delete", "删除", "删除模型", "删除本地 PP-OCRv6 模型并切回系统原生") {
								if err := e.app.DeletePPOCRModels(); err != nil {
									e.settingsErr = err.Error()
								} else {
									e.settingsErr = ""
								}
							}
						} else {
							ui.Row(c).AlignItems(ui.Center).Gap(8).Grow(1).Children(func() {
								ui.Text(c, "PP-OCRv6").FontSize(13).FontWeight(500).TextColor(tk.textPrimary).SingleLine()
								if ocrSt.ErrMsg != "" {
									settingsBadge(c, "下载失败", tk.inks.DangerFill, ui.Color{}, tk.inks.Danger, ocrSt.ErrMsg)
								} else {
									settingsBadge(c, "未下载 · ~30 MB", tk.hoverFill, ui.Color{}, tk.textTertiary, "")
								}
							})
							dlLabel := "下载模型"
							if ocrSt.ErrMsg != "" {
								dlLabel = "重试"
							}
							if settingsSurfaceBtn(c, tk, "settings-ocr-download", dlLabel, dlLabel, "下载 PP-OCRv6 本地高精度识别模型（约 30 MB）") {
								e.app.StartPPOCRDownload()
							}
						}
					})
					settingsInsetDivider(c, tk)

					e.renderLiquidSwitchRowTip(c, tk, "settings-ocr-autocopy", "识别后自动复制",
						"开启后识别完成会自动复制全部文字并关闭截图。按住 "+altModLabel+" 点击「提取文字」可临时留在画面上选字",
						&e.ocrAutoCopyToggle, func(on bool) {
							e.app.SetOCRAutoCopy(on)
							if on {
								e.SetToast("已开启识别后自动复制")
							} else {
								e.SetToast("已关闭识别后自动复制，可在画面上直接选字")
							}
						})
					settingsInsetDivider(c, tk)

					ui.Row(c.Key("settings-redact-kw-row")).
						Height(42).Padding(0, 12, 0, 14).Gap(10).AlignItems(ui.Center).Children(func() {
						ui.Text(c, "打码敏感词").FontSize(13).FontWeight(500).TextColor(tk.textPrimary).SingleLine().Shrink(0)
						inpBg, inpBorder := ui.RGBA(255, 255, 255, 0.88), ui.RGBA(0, 0, 0, 0.085)
						if tk.dark {
							inpBg, inpBorder = ui.RGBA(0, 0, 0, 0.24), ui.RGBA(255, 255, 255, 0.09)
						}
						kwInp := ui.TextInput(c.Key("settings-redact-keywords"), &e.redactKeywordsInput).
							Grow(1).Height(28).Radius(10).Padding(0, 10, 0, 10).
							FontSize(12).TextColor(tk.textPrimary).
							Background(inpBg).Border(1, inpBorder).
							Placeholder("姓名、公司、域名（逗号分隔）").
							Label("自定义打码敏感词").Tooltip("使用智能打码时，自动遮挡这些关键词（逗号分隔）")
						if kwInp.Changed() {
							e.app.SetRedactKeywords(e.redactKeywordsInput)
						}
					})
				})
			})
		})
	})

	if isMacOS {
		e.renderMacOSPermissionsBar(c, tk)
	}
}

func (e *EditorState) renderSettingsToolbarTab(c *ui.Context, tk appleTokens) {
	cfg := e.app.OverlayToolbarConfig()
	e.autoHideUndoToggle = cfg.AutoHideUndo
	pinnedToolsCnt, pinnedActionsCnt := cfg.PinnedCounts()
	foldedTools, foldedActions := cfg.FoldedItems(false)
	totalFolded := len(foldedTools) + len(foldedActions)

	// Compute preview bar metrics matching real qq-main-bar (tools + More + optional Undo/Redo + actions + Close + Done).
	iconBtns := pinnedToolsCnt + 1 + pinnedActionsCnt + 1
	if !cfg.AutoHideUndo {
		iconBtns += 2
	}
	totalControls := iconBtns + 1 // + Done CTA

	ui.Column(c.Key("settings-toolbar-tab")).Gap(14).Children(func() {
		// Band 1: 1:1 Interactive Liquid Glass Live Preview Stage
		ui.Column(c).Gap(7).Children(func() {
			ui.Row(c).AlignItems(ui.Center).Children(func() {
				ui.Text(c, "截屏工具栏预览").FontSize(11.5).FontWeight(700).LetterSpacing(0.3).
					TextColor(tk.textSecondary).Margin(0, 0, 0, 6).Grow(1)
				ui.Textf(c, "主栏 %d 项", totalControls).
					FontSize(11).FontWeight(600).TextColor(tk.textTertiary).Margin(0, 6, 0, 0).SingleLine().
					ContentTransition(glasswork.ContentNumeric)
			})
			e.renderSettingsToolbarPreviewStage(c, tk, cfg, iconBtns, foldedTools, foldedActions)
		})

		// Band 2: Curated Preset Segmented Control + Reset Action
		ui.Row(c.Key("settings-toolbar-preset-row")).Height(32).Gap(10).AlignItems(ui.Center).Children(func() {
			ui.Text(c, "预设方案").FontSize(12).FontWeight(600).TextColor(tk.textSecondary).Margin(0, 0, 0, 6).SingleLine()

			trackBg := ui.RGBA(118, 118, 128, 0.12)
			trackBorder := ui.RGBA(0, 0, 0, 0.04)
			if tk.dark {
				trackBg = ui.RGBA(0, 0, 0, 0.26)
				trackBorder = ui.RGBA(255, 255, 255, 0.07)
			}
			ui.Row(c.Key("settings-toolbar-presets")).
				Height(30).Padding(3).Gap(2).Radius(15).
				Background(trackBg).Border(1, trackBorder).
				AlignItems(ui.Center).Shrink(0).Children(func() {
				presets := []struct {
					preset OverlayToolbarPreset
					label  string
					tip    string
				}{
					{OverlayToolbarPresetMinimal, "极简", "只保留最常用的 4 个标注与贴图、保存"},
					{OverlayToolbarPresetStandard, "标准", "保留 6 个常用标注与长截图、识字、贴图、保存"},
					{OverlayToolbarPresetFull, "全部", "将全部 18 项工具与操作都显示在工具栏"},
				}
				for _, item := range presets {
					active := cfg.Preset == item.preset
					btn := ui.Row(c.Key("toolbar-preset-"+string(item.preset))).
						Height(24).Padding(0, 14, 0, 14).Radius(12).
						AlignItems(ui.Center).Justify(ui.Center).Shrink(0).
						Role(ui.RoleButton).Label(item.label).
						Cursor(ui.CursorPointer).Tooltip(item.tip)
					fg := tk.textSecondary
					if active {
						fg = tk.textPrimary
						if tk.dark {
							fg = ui.Hex("#FFFFFF")
						}
					} else if btn.Hovered() {
						btn.Background(tk.hoverFill)
						fg = tk.textPrimary
					}
					btn.Transition(ui.ElementTransition{Colors: true, Animation: &glasswork.AnimColorFade})
					glasswork.ApplyLiquidButton(btn, glasswork.CompactButtonOpts())
					btn.Children(func() {
						if active {
							glasswork.SlidingSegmentLens(c, "toolbar-preset-lens", 12, tk.dark)
						}
						ui.Text(c, item.label).FontSize(12).FontWeight(600).TextColor(fg).SingleLine()
					})
					if btn.Clicked() && !active {
						e.app.SetOverlayToolbarPreset(item.preset)
						e.SetToast("截屏工具栏已切换为「" + item.label + "」")
					}
				}
			})

			if cfg.Preset == OverlayToolbarPresetCustom {
				settingsBadge(c, "自定义", tk.inks.AccentFill, tk.inks.AccentBorder, tk.inks.Accent, "当前为自定义组合")
			} else if totalFolded > 0 {
				settingsBadge(c, fmt.Sprintf("已收纳 %d 项", totalFolded), tk.hoverFill, tk.hairline, tk.textSecondary, "未勾选的功能可在截屏工具栏的「···」中一键使用，快捷键始终有效")
			}

			ui.Box(c).Grow(1)
			if settingsHeaderActionBtn(c, tk, "settings-toolbar-reset", "恢复默认", "恢复默认工具栏", "恢复标准默认截屏工具栏") {
				e.app.ResetOverlayToolbar()
				e.autoHideUndoToggle = e.app.OverlayAutoHideUndo()
				e.SetToast("已恢复默认截屏工具栏")
			}
		})

		// Band 3: Strictly Balanced 2-Column Item Cards (6 rows left == 6 rows right)
		toolSpecs := make([]overlayToolbarItemSpec, 0, 12)
		actionSpecs := make([]overlayToolbarItemSpec, 0, 6)
		for _, spec := range overlayToolbarItemOrder {
			if spec.Group == toolbarGroupTool {
				toolSpecs = append(toolSpecs, spec)
			} else {
				actionSpecs = append(actionSpecs, spec)
			}
		}

		ui.Row(c.Key("settings-toolbar-columns")).Gap(20).AlignItems(ui.Start).Children(func() {
			// Left card: 12 Annotation Tools in a crisp 2-column × 6-row grid
			ui.Column(c).Width(362).Gap(7).Children(func() {
				ui.Row(c).AlignItems(ui.Center).Children(func() {
					ui.Text(c, "标注工具").FontSize(11.5).FontWeight(700).LetterSpacing(0.3).
						TextColor(tk.textSecondary).Margin(0, 0, 0, 6).Grow(1)
					ui.Textf(c, "%d / %d", pinnedToolsCnt, len(toolSpecs)).
						FontSize(11).FontWeight(600).TextColor(tk.textTertiary).Margin(0, 6, 0, 0).SingleLine().
						ContentTransition(glasswork.ContentNumeric)
				})
				settingsGroupCard(c, tk, func() {
					ui.Column(c).Padding(8).Gap(6).Children(func() {
						for i := 0; i < len(toolSpecs); i += 2 {
							ui.Row(c).Gap(6).Children(func() {
								e.renderSettingsToolbarToggleTile(c, tk, toolSpecs[i], cfg.IsPinned(toolSpecs[i].ID), true)
								if i+1 < len(toolSpecs) {
									e.renderSettingsToolbarToggleTile(c, tk, toolSpecs[i+1], cfg.IsPinned(toolSpecs[i+1].ID), true)
								}
							})
						}
					})
				})
			})

			// Right card: 6 Workflow & Output Actions in a 1-column × 6-row list (exact height match!)
			ui.Column(c).Grow(1).Gap(7).Children(func() {
				ui.Row(c).AlignItems(ui.Center).Children(func() {
					ui.Text(c, "截图操作").FontSize(11.5).FontWeight(700).LetterSpacing(0.3).
						TextColor(tk.textSecondary).Margin(0, 0, 0, 6).Grow(1)
					ui.Textf(c, "%d / %d", pinnedActionsCnt, len(actionSpecs)).
						FontSize(11).FontWeight(600).TextColor(tk.textTertiary).Margin(0, 6, 0, 0).SingleLine().
						ContentTransition(glasswork.ContentNumeric)
				})
				settingsGroupCard(c, tk, func() {
					ui.Column(c).Padding(8).Gap(6).Children(func() {
						for _, spec := range actionSpecs {
							e.renderSettingsToolbarToggleTile(c, tk, spec, cfg.IsPinned(spec.ID), false)
						}
					})
				})
			})
		})

		// Band 4: Single-row behavioral policy card
		settingsGroupCard(c, tk, func() {
			e.renderLiquidSwitchRowTip(c, tk, "settings-toolbar-autohide-undo", "无标注时隐藏撤销与重做",
				"开启后，只有画了标注或撤销过时才显示撤销与重做按钮，平时工具栏更紧凑",
				&e.autoHideUndoToggle, func(on bool) {
					e.app.SetOverlayAutoHideUndo(on)
					if on {
						e.SetToast("已开启无标注时隐藏撤销与重做")
					} else {
						e.SetToast("已关闭隐藏，撤销与重做按钮将常驻显示")
					}
				})
		})
	})
}

func (e *EditorState) renderSettingsToolbarToggleTile(
	c *ui.Context,
	tk appleTokens,
	spec overlayToolbarItemSpec,
	pinned bool,
	compact bool,
) {
	sc := spec.ShortcutDisplay(e.app)
	actionHint := "点击显示在工具栏"
	if pinned {
		actionHint = "点击收纳到「更多」"
	}
	tip := fmt.Sprintf("%s「%s」· 快捷键始终可用", actionHint, spec.MenuLabel)
	if sc != "" {
		tip = fmt.Sprintf("%s「%s」(%s) · 快捷键始终可用", actionHint, spec.MenuLabel, sc)
	}
	tile := ui.Row(c.Key("toolbar-toggle-"+string(spec.ID))).
		Height(34).Padding(0, 10, 0, 10).Gap(8).Radius(10).
		AlignItems(ui.Center).
		Role(ui.RoleButton).Label(spec.MenuLabel).
		Cursor(ui.CursorPointer).Tooltip(tip)
	if compact {
		tile.Grow(1)
	}

	hov := tile.Hovered()
	fg := tk.textSecondary
	icCol := tk.textTertiary
	if pinned {
		tile.Background(tk.inks.AccentFill).Border(1, tk.inks.AccentBorder)
		fg = tk.textPrimary
		icCol = tk.inks.Accent
	} else if hov {
		tile.Background(tk.hoverFill).Border(1, tk.hairline)
		fg = tk.textPrimary
		icCol = tk.textSecondary
	} else {
		bg := ui.RGBA(255, 255, 255, 0.45)
		if tk.dark {
			bg = ui.RGBA(255, 255, 255, 0.03)
		}
		tile.Background(bg).Border(1, tk.hairline.Alpha(0.75))
	}
	tile.Transition(ui.ElementTransition{Colors: true, Animation: &glasswork.AnimColorFade})
	glasswork.ApplyLiquidButton(tile, glasswork.CompactButtonOpts())

	tile.Children(func() {
		ui.Icon(c, spec.Icon.For(pinned || tile.Pressed())).Size(15.5, 15.5).TextColor(icCol).Shrink(0).
			ContentTransition(glasswork.ContentIcon)
		ui.Text(c, spec.MenuLabel).FontSize(12.5).FontWeight(500).TextColor(fg).Grow(1).SingleLine()
		if sc != "" {
			scCol := tk.textTertiary
			if pinned {
				scCol = tk.textSecondary
			}
			ui.Text(c, sc).FontSize(10.5).FontWeight(600).TextColor(scCol).SingleLine().Shrink(0)
		}
		if pinned {
			ui.Icon(c, icons.CheckMark.Active).Size(11.5, 11.5).TextColor(tk.inks.Accent).Shrink(0)
		}
	})
	if tile.Clicked() {
		e.app.ToggleOverlayToolbarItem(spec.ID)
	}
}

func (e *EditorState) renderSettingsToolbarPreviewStage(
	c *ui.Context,
	tk appleTokens,
	cfg OverlayToolbarConfig,
	iconBtns int,
	foldedTools, foldedActions []overlayToolbarItemSpec,
) {
	// Adaptive compact scaling keeps even the 22-button "全部" preset centered inside the 744px stage with zero clipping.
	compactPreview := iconBtns > 17
	barH := float32(44)
	btnSz := float32(32)
	icSz := float32(17)
	barGap := float32(2)
	padH := float32(8)
	ctaH := float32(32)
	ctaFont := float32(12.5)
	ctaIc := float32(16)
	ctaPadR, ctaPadL := float32(13), float32(10)
	if compactPreview {
		barH = 38
		btnSz = 25
		icSz = 14
		barGap = 1.5
		padH = 6
		ctaH = 26
		ctaFont = 11
		ctaIc = 13.5
		ctaPadR, ctaPadL = 10, 8
	}

	// Build concise tooltip for the preview's "···" button listing folded items.
	moreTip := "全部功能已显示在工具栏"
	if len(foldedTools)+len(foldedActions) > 0 {
		names := make([]string, 0, len(foldedTools)+len(foldedActions))
		for _, s := range foldedTools {
			names = append(names, s.Label)
		}
		for _, s := range foldedActions {
			names = append(names, s.Label)
		}
		moreTip = fmt.Sprintf("已收纳 %d 项：%s（快捷键始终有效）", len(names), strings.Join(names, "、"))
	}

	stageBg := ui.RGBA(24, 24, 28, 0.045)
	dotCol := ui.RGBA(24, 24, 28, 0.09)
	frameCol := ui.RGBA(24, 24, 28, 0.08)
	if tk.dark {
		stageBg = ui.RGBA(0, 0, 0, 0.34)
		dotCol = ui.RGBA(255, 255, 255, 0.09)
		frameCol = ui.RGBA(255, 255, 255, 0.08)
	}

	previewSurf := glasswork.Light()
	previewInks := glasswork.KindLight.Inks()
	if tk.dark {
		previewSurf = glasswork.Dark()
		previewInks = glasswork.KindDark.Inks()
	}

	ui.Box(c.Key("settings-toolbar-preview-stage")).
		Height(92).Radius(16).Clip().Center().
		Border(1, tk.groupBorder).
		Draw(func(pt *ui.Painter, r ui.Rect) {
			pt.Fill(r, stageBg, 16)
			// Subtle precision optical calibration dots matching Studio's light-table language
			for y := r.Y + 14; y < r.Y+r.H-10; y += 16 {
				for x := r.X + 16; x < r.X+r.W-12; x += 16 {
					pt.Fill(ui.Rect{X: x, Y: y, W: 1.5, H: 1.5}, dotCol, 0.75)
				}
			}
			// Quiet viewfinder corner brackets framing the simulated toolbar
			drawCornerBrackets(pt, r.X+14, r.Y+12, r.X+r.W-14, r.Y+r.H-12, 10, 2, 1.1, frameCol)
		}).Children(func() {
		bar := ui.Row(c.Key("settings-toolbar-preview-bar")).
			Height(barH).Padding(4, padH, 4, padH).Gap(barGap).
			Radius(barH / 2).
			Material(previewSurf).
			AlignItems(ui.Center)
		glasswork.WithTooltipGroup(c, bar, "settings-toolbar-preview-bar", func() {
			for _, spec := range overlayToolbarItemOrder {
				if spec.Group != toolbarGroupTool || !cfg.IsPinned(spec.ID) {
					continue
				}
				tip := "点击将「" + spec.Label + "」收纳到「更多」"
				if glassToolBtnSized(c, previewInks, btnSz, icSz, spec.Icon, "预览 "+spec.Label, tip, false, false, "") {
					e.app.SetOverlayToolbarItemPinned(spec.ID, false)
				}
			}

			// Preview More button ("···")
			glassToolBtnSized(c, previewInks, btnSz, icSz, icons.More, "预览 更多", moreTip, false, false, "")

			if !cfg.AutoHideUndo {
				glassSep(c, previewInks)
				glassToolBtnSizedDisabled(c, previewInks, btnSz, icSz, icons.Undo, "预览 撤销", "撤销（画下标注后启用）", true)
				glassToolBtnSizedDisabled(c, previewInks, btnSz, icSz, icons.Redo, "预览 重做", "重做（撤销后启用）", true)
			}

			glassSep(c, previewInks)

			for _, spec := range overlayToolbarItemOrder {
				if spec.Group != toolbarGroupAction || !cfg.IsPinned(spec.ID) {
					continue
				}
				tip := "点击将「" + spec.Label + "」收纳到「更多」"
				if glassToolBtnSized(c, previewInks, btnSz, icSz, spec.Icon, "预览 "+spec.Label, tip, false, false, "") {
					e.app.SetOverlayToolbarItemPinned(spec.ID, false)
				}
			}

			glassToolBtnSized(c, previewInks, btnSz, icSz, icons.Close, "预览 取消", "固定按钮，始终保留", false, true, "")
			glassCTABtn(c, "settings-preview-done", "完成", "预览 完成", "固定按钮，始终保留", icons.Check.Idle, ctaH, ctaIc, ctaFont, ctaPadR, ctaPadL, 4, 3, previewInks, compactPreview)
		})
	})
}

func (e *EditorState) refreshMacOSPermissions(force bool) {
	if !isMacOS {
		return
	}
	now := time.Now()
	if !force && !e.permCheckedAt.IsZero() && now.Sub(e.permCheckedAt) < 1500*time.Millisecond {
		return
	}
	e.permScreenGranted = winapi.HasScreenCapturePermission()
	e.permAXGranted = winapi.HasAccessibilityPermission()
	e.permCheckedAt = now
}

func (e *EditorState) renderMacOSPermissionsBar(c *ui.Context, tk appleTokens) {
	e.refreshMacOSPermissions(false)
	hasScreen := e.permScreenGranted
	hasAX := e.permAXGranted
	okBg := ui.Hex("#34C759").Alpha(0.14)
	okBorder := ui.Hex("#34C759").Alpha(0.32)
	okFg := ui.Hex("#248A3D")
	if tk.dark {
		okFg = ui.Hex("#30D158")
	}

	settingsGroupCard(c, tk, func() {
		ui.Row(c.Key("settings-macos-perms")).
			Height(40).Padding(0, 12, 0, 14).Gap(12).AlignItems(ui.Center).Children(func() {
			// Screen Recording permission
			ui.Row(c).AlignItems(ui.Center).Gap(7).Grow(1).Children(func() {
				ui.Text(c, "屏幕录制").FontSize(13).FontWeight(500).TextColor(tk.textPrimary).SingleLine()
				if hasScreen {
					settingsBadge(c, "已授权", okBg, okBorder, okFg, "已允许 Koma 截取屏幕与窗口")
				} else {
					settingsBadge(c, "未授权", tk.inks.DangerFill, tk.inks.Danger.Alpha(0.35), tk.inks.Danger, "截取屏幕前需在系统设置中开启屏幕录制权限")
				}
			})
			if !hasScreen && settingsSurfaceBtn(c, tk, "settings-perm-screen", "去授权", "打开屏幕录制设置", "打开 macOS 系统设置 → 隐私与安全性 → 屏幕录制") {
				openScreenCaptureSettings()
			}

			ui.Box(c).Width(1).Height(18).Background(tk.hairline)

			// Accessibility permission
			ui.Row(c).AlignItems(ui.Center).Gap(7).Grow(1).Children(func() {
				ui.Text(c, "辅助功能").FontSize(13).FontWeight(500).TextColor(tk.textPrimary).SingleLine()
				if hasAX {
					settingsBadge(c, "已授权", okBg, okBorder, okFg, "已开启窗口内部控件吸附与自动滚动长截图")
				} else {
					settingsBadge(c, "可选", tk.hoverFill, tk.hairline, tk.textSecondary, "授权后可深入吸附窗口内部控件并支持自动滚动长截图")
				}
			})
			if !hasAX && settingsSurfaceBtn(c, tk, "settings-perm-ax", "去设置", "打开辅助功能设置", "打开 macOS 系统设置 → 隐私与安全性 → 辅助功能") {
				openAccessibilitySettings()
			}
		})
	})
}

type shortcutRefRow struct {
	key, desc string
}

var shortcutRefLeftRows = []shortcutRefRow{
	{"双击 / " + enterKeyLabel + " · F / R", "完成复制 · 加入多图拼接 / 重复区域"},
	{"方向键 / " + shiftKeyPrefix + "方向键", "1px 微调 / 调边 · " + primaryModPrefix + "D 克隆"},
	{"滚轮 / Tab", "切换窗口与内部控件"},
	{"Space / C / Shift", "开关吸附 / 复制色值 / 切换格式"},
	{"Space / 中键 / 右键拖", "工作台拖动画布（选择态左键直拖）"},
}

var shortcutRefRightRows = []shortcutRefRow{
	{"R / O / A / P / H", "矩形 / 椭圆 / 箭头 / 画笔 / 荧光笔"},
	{"X / B / S / Z / I", "马赛克 / 模糊 / 聚光灯 / 放大镜 / 吸管"},
	{"T / N / M / K · [ ]", "文字 / 序号 / 测距 / 抽帧 / 调尺寸"},
	{primaryModPrefix + "Z / " + redoShortLabel + " · B / H / 滚轮", "撤销重做 · 贴图样式 / 收起 / 缩放"},
	{primaryModPrefix + "0 / 1 / +/- · " + primaryModPrefix + "F", "适应窗口 / 100% / 缩放 · 搜历史截图"},
}

func (e *EditorState) renderSettingsShortcutsTab(c *ui.Context, tk appleTokens) {
	ui.Column(c.Key("settings-shortcuts-tab")).Gap(16).Children(func() {
		// Top 2-column editable shortcuts: Global Hotkeys (6) | In-App Actions (6)
		ui.Row(c.Key("settings-shortcuts-columns")).Gap(20).AlignItems(ui.Start).Children(func() {
			ui.Column(c).Width(362).Gap(7).Children(func() {
				ui.Row(c).AlignItems(ui.Center).Children(func() {
					ui.Text(c, "全局快捷键").FontSize(11.5).FontWeight(700).LetterSpacing(0.3).
						TextColor(tk.textSecondary).Margin(0, 0, 0, 6).Grow(1)
					if settingsHeaderActionBtn(c, tk, "settings-reset-hotkeys", "恢复默认", "恢复默认", "恢复全部默认全局快捷键") {
						e.stopRecordingHotkey()
						if err := e.app.ResetDefaultHotkeys(); err != nil {
							e.settingsErr = err.Error()
						} else {
							e.settingsErr = ""
							e.SetToast("已恢复默认全局快捷键")
						}
					}
				})

				settingsGroupCard(c, tk, func() {
					for i, meta := range hotkeyOrder {
						if i > 0 {
							settingsInsetDivider(c, tk)
						}
						idx, m := i, meta
						e.renderShortcutRecorderRow(c, tk, shortcutRecorderRowOpts{
							rowKey:     "hk-row-" + string(m.Action),
							recKey:     "hk-rec-" + string(m.Action),
							clrKey:     "hk-clr-" + string(m.Action),
							title:      m.Label,
							actionName: m.Label,
							acc:        e.app.Hotkey(m.Action),
							recording:  e.recordingHotkey == m.Action,
							handle:     &e.hotkeyRecHandles[idx],
							idleTip:    "点击录制全局快捷键（按 Backspace 清除）",
							recTip:     "按下组合键保存，Esc 取消录制，Backspace 清除快捷键",
							parse:      ParseHotkeyInput,
							onStart:    func() { e.startRecordingHotkey(c, idx, m.Action) },
							onCommit:   func(next string) { e.commitHotkey(m.Action, next) },
						})
					}
				})
			})

			ui.Column(c).Grow(1).Gap(7).Children(func() {
				ui.Row(c).AlignItems(ui.Center).Children(func() {
					ui.Text(c, "选区与工作台").FontSize(11.5).FontWeight(700).LetterSpacing(0.3).
						TextColor(tk.textSecondary).Margin(0, 0, 0, 6).Grow(1)
					if settingsHeaderActionBtn(c, tk, "settings-reset-local-shortcuts", "恢复默认", "恢复选区默认", "恢复全部默认选区与工作台快捷键") {
						e.stopRecordingHotkey()
						if err := e.app.ResetDefaultLocalShortcuts(); err != nil {
							e.settingsErr = err.Error()
						} else {
							e.settingsErr = ""
							e.SetToast("已恢复默认选区与工作台快捷键")
						}
					}
				})

				settingsGroupCard(c, tk, func() {
					for i, meta := range localActionOrder {
						if i > 0 {
							settingsInsetDivider(c, tk)
						}
						idx, m := i, meta
						e.renderShortcutRecorderRow(c, tk, shortcutRecorderRowOpts{
							rowKey:     "local-row-" + string(m.Action),
							recKey:     "local-rec-" + string(m.Action),
							clrKey:     "local-clr-" + string(m.Action),
							title:      m.Label,
							actionName: m.Label,
							acc:        e.app.LocalShortcut(m.Action),
							recording:  e.recordingLocalAction == m.Action,
							handle:     &e.localRecHandles[idx],
							idleTip:    fmt.Sprintf("点击录制快捷键（默认 %s，支持单键或组合键，按 Backspace 清除）", FormatHotkeyDisplay(m.Default)),
							recTip:     "按下单键或组合键保存，Esc 取消录制，Backspace 清除快捷键",
							parse:      ParseLocalShortcutInput,
							onStart:    func() { e.startRecordingLocalAction(c, idx, m.Action) },
							onCommit:   func(next string) { e.commitLocalAction(m.Action, next) },
						})
					}
				})
			})
		})

		// Bottom compact reference card: built-in gestures & annotation tools
		ui.Column(c).Gap(7).Children(func() {
			settingsSectionTitle(c, tk, "常用操作与标注工具")
			settingsGroupCard(c, tk, func() {
				ui.Row(c).AlignItems(ui.Stretch).Children(func() {
					ui.Column(c).Width(362).Children(func() {
						for i, row := range shortcutRefLeftRows {
							if i > 0 {
								settingsInsetDivider(c, tk)
							}
							appleHelpRow(c, tk, row.key, row.desc)
						}
					})
					ui.Box(c).Width(1).Margin(10, 0, 10, 0).Background(tk.hairline)
					ui.Column(c).Grow(1).Children(func() {
						for i, row := range shortcutRefRightRows {
							if i > 0 {
								settingsInsetDivider(c, tk)
							}
							appleHelpRow(c, tk, row.key, row.desc)
						}
					})
				})
			})
		})
	})
}

type shortcutRecorderRowOpts struct {
	rowKey     string
	recKey     string
	clrKey     string
	title      string
	actionName string
	acc        string
	recording  bool
	handle     *ui.Handle
	idleTip    string
	recTip     string
	parse      func(ui.InputEvent) (acc string, clear, cancel, ignored bool, errMsg string)
	onStart    func()
	onCommit   func(string)
}

func (e *EditorState) renderShortcutRecorderRow(c *ui.Context, tk appleTokens, opts shortcutRecorderRowOpts) {
	ui.Row(c.Key(opts.rowKey)).
		Height(40).Padding(0, 10, 0, 14).Gap(6).AlignItems(ui.Center).Children(func() {
		ui.Text(c, opts.title).FontSize(13).FontWeight(500).TextColor(tk.textPrimary).Grow(1)

		recLabel := FormatHotkeyDisplay(opts.acc)
		recTip := opts.idleTip
		if opts.recording {
			recLabel = "请按下快捷键…"
			recTip = opts.recTip
		}

		pill := ui.Row(c.Key(opts.recKey)).
			Height(28).MinWidth(124).Padding(0, 12, 0, 12).Radius(10).
			AlignItems(ui.Center).Justify(ui.Center).
			Focusable().Bind(opts.handle).
			Role(ui.RoleButton).Label("修改" + opts.actionName + "快捷键").
			Cursor(ui.CursorPointer).Tooltip(recTip)

		fg := tk.textPrimary
		if opts.recording {
			pill.Background(tk.inks.AccentFill).Border(1.5, tk.inks.Accent)
			fg = tk.inks.Accent
		} else {
			if opts.acc == "" {
				fg = tk.textTertiary
			}
			if pill.Hovered() {
				hfg := styleSettingsButtonHover(pill, tk)
				if opts.acc != "" {
					fg = hfg
				}
			} else {
				styleSettingsFieldSurface(pill, tk)
			}
		}
		pill.Transition(ui.ElementTransition{Colors: true, Animation: &glasswork.AnimColorFade})
		glasswork.ApplyLiquidButton(pill, glasswork.CompactButtonOpts())

		if opts.recording {
			pill.HandleInput(func(ev ui.InputEvent) bool {
				if ev.Kind != ui.InputKeyDown {
					return false
				}
				nextAcc, clear, cancel, ignored, errMsg := opts.parse(ev)
				switch {
				case ignored:
				case cancel:
					e.stopRecordingHotkey()
					e.settingsErr = ""
				case clear:
					opts.onCommit("")
				case errMsg != "":
					e.settingsErr = errMsg
				default:
					opts.onCommit(nextAcc)
				}
				return true
			})
		}

		pill.Children(func() {
			ui.Text(c, recLabel).FontSize(11.5).FontWeight(600).LetterSpacing(0.15).TextColor(fg).SingleLine()
		})
		if pill.Clicked() {
			if opts.recording {
				e.stopRecordingHotkey()
				e.settingsErr = ""
			} else {
				opts.onStart()
			}
		}

		if opts.acc != "" && !opts.recording {
			clrBtn := ui.Box(c.Key(opts.clrKey)).
				Size(24, 24).Center().Radius(12).
				Role(ui.RoleButton).Label("清除" + opts.actionName + "快捷键").
				Cursor(ui.CursorPointer).Tooltip("清除快捷键")
			cCol := tk.textTertiary
			hov := clrBtn.Hovered()
			if hov {
				clrBtn.Background(tk.inks.DangerFill)
				cCol = tk.inks.Danger
			}
			clrBtn.Transition(ui.ElementTransition{Colors: true, Animation: &glasswork.AnimColorFade})
			glasswork.ApplyLiquidButton(clrBtn, glasswork.CompactButtonOpts())
			clrBtn.Children(func() {
				ui.Icon(c, icons.Close.For(hov || clrBtn.Pressed())).Size(14, 14).TextColor(cCol).ContentTransition(glasswork.ContentIcon)
			})
			if clrBtn.Clicked() {
				opts.onCommit("")
			}
		} else {
			ui.Box(c).Size(24, 24)
		}
	})
}

func (e *EditorState) renderLiquidSwitchRow(c *ui.Context, tk appleTokens, key, label string, on *bool, onChanged func(bool)) {
	e.renderLiquidSwitchRowTip(c, tk, key, label, "", on, onChanged)
}

func (e *EditorState) renderLiquidSwitchRowTip(c *ui.Context, tk appleTokens, key, label, tip string, on *bool, onChanged func(bool)) {
	sw := ui.SwitchBase(c.Key(key), on).
		Height(40).Padding(0, 12, 0, 14).
		AlignItems(ui.Center).
		Label(label).Cursor(ui.CursorPointer)
	if tip != "" {
		sw.Tooltip(tip)
	}
	if sw.Hovered() {
		sw.Background(tk.hoverFill.Alpha(0.55))
	}
	sw.Transition(ui.ElementTransition{Colors: true, Animation: &glasswork.AnimColorFade})

	target := float32(0)
	if *on {
		target = 1
	}
	prog := sw.AnimateTo("switch-prog", target, glasswork.SpringSlide)
	pressTarget := float32(0)
	if sw.Pressed() {
		pressTarget = 1
	}
	pressProg := sw.AnimateTo("switch-press", pressTarget, glasswork.SpringPress)
	trackOn := tk.ctaBg
	trackOff := ui.RGBA(59, 59, 66, 0.22)
	if tk.dark {
		trackOff = ui.RGBA(255, 255, 255, 0.16)
	}

	sw.Children(func() {
		ui.Text(c, label).FontSize(13).FontWeight(500).TextColor(tk.textPrimary).Grow(1)
		ui.Box(c).Size(44, 22).Radius(11).Draw(func(pt *ui.Painter, r ui.Rect) {
			t := clamp32(prog, 0, 1)
			p := clamp32(pressProg, 0, 1)
			trackCol := trackOff.MixOklab(trackOn, t)
			pt.Fill(r, trackCol, r.H/2)
			strokeCol := ui.RGBA(0, 0, 0, 0.07*(1-t))
			if tk.dark {
				strokeCol = ui.RGBA(255, 255, 255, 0.08*(1-t))
			}
			pt.Stroke(r, strokeCol, r.H/2, 1)

			// Glisse / iOS 26 elongated capsule thumb with tactile press stretch
			const pad = float32(2)
			knobH := r.H - pad*2
			knobW := knobH + 4.5 + p*3.0
			travel := r.W - knobW - pad*2
			kx := r.X + pad + travel*t
			kr := ui.Rect{X: kx, Y: r.Y + pad, W: knobW, H: knobH}
			pt.Shadow(kr, knobH/2, 0, 1, 3, 0, ui.RGBA(0, 0, 0, 0.22))
			pt.Fill(kr, ui.Hex("#FFFFFF"), knobH/2)
		})
	})

	if sw.Changed() {
		onChanged(*on)
	}
}
