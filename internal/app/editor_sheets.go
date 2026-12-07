package app

import (
	"fmt"
	"math"

	"github.com/egoist/mygo/ui"

	"koma/internal/glasswork"
	"koma/internal/icons"
	"koma/internal/ocr"
)

// SettingsOpen reports whether the Settings sheet is currently visible.
func (e *EditorState) SettingsOpen() bool { return e.settingsOpen }

// RecordingHotkey reports which hotkey action is currently listening for input ("" if none).
func (e *EditorState) RecordingHotkey() HotkeyAction { return e.recordingHotkey }

// RecordingLocalOCR reports whether the in-app OCR shortcut recorder is listening for input.
func (e *EditorState) RecordingLocalOCR() bool { return e.recordingLocalOCR }

func (e *EditorState) closeSettingsSelects() {
	e.themeSelectOpen = false
	e.formatSelectOpen = false
	e.winStyleSelectOpen = false
	e.ocrEngineSelectOpen = false
}

func syncSelectChoice[T comparable](cur T, choice, synced *T) {
	var zero T
	if *choice == zero || cur != *synced {
		*choice = cur
		*synced = cur
	}
}

// OpenSettings syncs OS startup and updater state and opens the Settings sheet.
func (e *EditorState) OpenSettings() {
	e.app.SyncOpenAtLogin()
	e.app.SyncUpdaterState()
	e.openAtLoginToggle = e.app.OpenAtLogin()
	e.autoCheckUpdatesToggle = e.app.AutomaticUpdateChecks()
	e.quickSaveToggle = e.app.QuickSave()
	e.persistHistoryToggle = e.app.PersistHistory()
	e.ocrAutoCopyToggle = e.app.OCRAutoCopy()
	e.redactKeywordsInput = e.app.RedactKeywords()
	e.syncSettingsSelectChoices()
	e.closeSettingsSelects()
	e.helpOpen = false
	e.settingsOpen = true
	e.settingsErr = ""
}

func (e *EditorState) syncSettingsSelectChoices() {
	syncSelectChoice(e.app.ThemeMode(), &e.themeChoice, &e.themeChoiceSynced)
	syncSelectChoice(e.app.SaveFormat(), &e.formatChoice, &e.formatChoiceSynced)
	syncSelectChoice(e.app.WindowCaptureStyle(), &e.winStyleChoice, &e.winStyleSynced)
	syncSelectChoice(e.app.OCREngine(), &e.ocrEngineChoice, &e.ocrEngineSynced)
}

func (e *EditorState) anySettingsSelectOpen() bool {
	return e.themeSelectOpen || e.formatSelectOpen || e.winStyleSelectOpen || e.ocrEngineSelectOpen
}

// SyncUpdaterState refreshes Settings toggles after background updater state changes.
func (e *EditorState) SyncUpdaterState() {
	e.autoCheckUpdatesToggle = e.app.AutomaticUpdateChecks()
}

// CloseSettings closes the Settings sheet and restores paused global shortcuts.
func (e *EditorState) CloseSettings() {
	e.stopRecordingHotkey()
	e.app.SetRedactKeywords(e.redactKeywordsInput)
	e.closeSettingsSelects()
	e.settingsOpen = false
	e.settingsErr = ""
}

func (e *EditorState) ensureHotkeyRecHandles() {
	if len(e.hotkeyRecHandles) < len(hotkeyOrder) {
		grown := make([]ui.Handle, len(hotkeyOrder))
		copy(grown, e.hotkeyRecHandles)
		e.hotkeyRecHandles = grown
	}
}

func (e *EditorState) startRecordingHotkey(c *ui.Context, idx int, action HotkeyAction) {
	e.ensureHotkeyRecHandles()
	e.recordingLocalOCR = false
	e.recordingHotkey = action
	e.settingsErr = ""
	e.app.PauseGlobalShortcuts()
	if idx >= 0 && idx < len(e.hotkeyRecHandles) {
		e.hotkeyRecHandles[idx].Focus(c)
	}
}

func (e *EditorState) startRecordingLocalOCR(c *ui.Context) {
	e.recordingHotkey = ""
	e.recordingLocalOCR = true
	e.settingsErr = ""
	e.app.PauseGlobalShortcuts()
	e.localOCRRecHandle.Focus(c)
}

func (e *EditorState) stopRecordingHotkey() {
	if e.recordingHotkey != "" || e.recordingLocalOCR {
		e.recordingHotkey = ""
		e.recordingLocalOCR = false
		e.app.ResumeGlobalShortcuts()
	}
}

func (e *EditorState) commitHotkey(action HotkeyAction, acc string) {
	err := e.app.SetHotkey(action, acc)
	e.recordingHotkey = ""
	e.recordingLocalOCR = false
	if err != nil {
		e.settingsErr = err.Error()
		return
	}
	e.settingsErr = ""
	if acc == "" {
		e.SetToast("已取消「" + hotkeyLabel(action) + "」快捷键")
	} else {
		e.SetToast(fmt.Sprintf("已设置「%s」为 %s", hotkeyLabel(action), FormatHotkeyDisplay(acc)))
	}
}

func (e *EditorState) commitLocalOCRShortcut(acc string) {
	err := e.app.SetOCRShortcut(acc)
	e.recordingLocalOCR = false
	e.recordingHotkey = ""
	if err != nil {
		e.settingsErr = err.Error()
		return
	}
	e.settingsErr = ""
	if acc == "" {
		e.SetToast("已取消「选区识字」快捷键")
	} else {
		e.SetToast(fmt.Sprintf("已设置「选区识字」为 %s", FormatHotkeyDisplay(acc)))
	}
}

func renderGlassSheet(c *ui.Context, tk appleTokens, keyPrefix, title string, ic *ui.SVG, width float32, onClose func(), body func()) {
	ui.Overlay(c, func() {
		scrimAnim := glasswork.AnimColorFade
		scrim := ui.Box(c.Key(keyPrefix+"-scrim")).Absolute().Top(0).Left(0).Right(0).Bottom(0).Background(tk.scrim).Center().
			Transition(ui.ElementTransition{
				Animation: &scrimAnim,
				Enter:     &ui.Motion{Opacity: 0},
				Exit:      &ui.Motion{Opacity: 0},
			})
		if scrim.Clicked() {
			onClose()
		}
		scrim.Children(func() {
			sheet := ui.Column(c.Key(keyPrefix+"-sheet")).
				Width(width).Padding(24).Gap(18).Radius(28).
				Material(glasswork.Card(tk.glass.Kind)).
				Transition(glasswork.PanelTransition(0, 12))
			sheet.Clicked()
			sheet.Children(func() {
				ui.Row(c).AlignItems(ui.Center).Children(func() {
					ui.Row(c).AlignItems(ui.Center).Gap(9).Grow(1).Children(func() {
						ui.Icon(c, ic).Size(19, 19).TextColor(tk.inks.Accent)
						ui.Text(c, title).FontSize(17.5).FontWeight(700).LetterSpacing(-0.3).TextColor(tk.textPrimary)
					})
					if appleMiniBtn(c, tk, icons.Close, "关闭") {
						onClose()
					}
				})
				body()
			})
		})
	})
}

type helpShortcutRow struct {
	key, desc string
}

func helpAnnotateRows(ocrShortcut string) []helpShortcutRow {
	return []helpShortcutRow{
		{"R / O / A / P / H", "矩形 / 椭圆 / 箭头 / 画笔 / 荧光"},
		{"X / B / S", "马赛克 / 模糊 / 聚光灯"},
		{"Shift+X / Alt+单击", "智能打码 / 整行打码"},
		{FormatHotkeyDisplay(ocrShortcut), "原地提取文字 (OCR)"},
		{"T / N / M / C", "文字 / 序号 / 测距 / 裁剪"},
		{"[ / ]", "调节字号 / 线宽 / 粒度"},
		{"Ctrl+Z / Ctrl+Y", "撤销 / 重做"},
		{"Ctrl+C / S / T", "复制 / 保存 / 贴图"},
		{"Ctrl+,", "打开设置"},
		{"滚轮 / Alt+滚轮", "贴图缩放 / 透明度"},
	}
}

func renderHelpColumn(c *ui.Context, tk appleTokens, title string, rows []helpShortcutRow) {
	ui.Column(c).Grow(1).Gap(7).Children(func() {
		settingsSectionTitle(c, tk, title)
		settingsGroupCard(c, tk, func() {
			for i, row := range rows {
				if i > 0 {
					settingsInsetDivider(c, tk)
				}
				appleHelpRow(c, tk, row.key, row.desc)
			}
		})
	})
}

func (e *EditorState) renderHelpSheet(c *ui.Context, tk appleTokens) {
	globalRows := []helpShortcutRow{
		{FormatHotkeyDisplay(e.app.Hotkey(HotkeyArea)), "区域截图（原位标注）"},
		{FormatHotkeyDisplay(e.app.Hotkey(HotkeyLong)), "滚动长截图"},
		{FormatHotkeyDisplay(e.app.Hotkey(HotkeyOCR)), "文字识别（框选直达）"},
		{FormatHotkeyDisplay(e.app.Hotkey(HotkeyFull)), "全屏截图"},
		{FormatHotkeyDisplay(e.app.Hotkey(HotkeyDelay)), "延时 3 秒截图"},
		{FormatHotkeyDisplay(e.app.Hotkey(HotkeyPin)), "贴图剪贴板"},
		{"双击 / Enter", "完成并复制"},
		{"E / L / 方向键", "工作台 / 长截图 / 微调"},
		{"滚轮 / Tab", "细选控件 / 返回窗口"},
		{"W", "切换圆角 / 投影 / 直角"},
		{"Space / C / Shift", "吸附 / 复制色号 / 切格式"},
	}
	renderGlassSheet(c, tk, "help", "Koma · 快捷键", icons.Help.Active, 620, func() {
		e.helpOpen = false
	}, func() {
		ui.Row(c).Gap(16).AlignItems(ui.Start).Children(func() {
			renderHelpColumn(c, tk, "全局与截图遮罩", globalRows)
			renderHelpColumn(c, tk, "标注与贴图", helpAnnotateRows(e.app.OCRShortcut()))
		})
	})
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
		el.Background(ui.RGBA(255, 255, 255, 0.075)).Border(1, ui.RGBA(255, 255, 255, 0.12))
	} else {
		el.Background(ui.RGBA(255, 255, 255, 0.86)).Border(1, ui.RGBA(0, 0, 0, 0.10))
	}
}

func settingsSurfaceBtn(c *ui.Context, tk appleTokens, key, text, label, tip string) bool {
	btn := ui.Row(c.Key(key)).
		Height(26).Padding(0, 10, 0, 10).Radius(8).AlignItems(ui.Center).Shrink(0).
		Role(ui.RoleButton).Label(label).
		Cursor(ui.CursorPointer).Tooltip(tip)
	fg := tk.textPrimary
	if btn.Hovered() {
		btn.Background(tk.hoverFill).Border(1, tk.inks.AccentBorder)
		fg = tk.inks.Accent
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
		Height(26).Padding(0, 10, 0, 10).Radius(13).AlignItems(ui.Center).Shrink(0).
		Role(ui.RoleButton).Label(label).
		Cursor(ui.CursorPointer).Tooltip(tip)
	fg := tk.textSecondary
	if btn.Hovered() {
		btn.Background(tk.inks.DangerFill)
		fg = tk.inks.Danger
	} else {
		btn.Background(tk.cardBg.Alpha(0.70)).Border(1, tk.hairline)
	}
	btn.Transition(ui.ElementTransition{Colors: true, Animation: &glasswork.AnimColorFade})
	glasswork.ApplyLiquidButton(btn, glasswork.CompactButtonOpts())
	btn.Children(func() {
		ui.Text(c, text).FontSize(11.5).FontWeight(600).TextColor(fg).SingleLine()
	})
	return btn.Clicked()
}

func settingsBadge(c *ui.Context, text string, bg, border, fg ui.Color, tip string) {
	b := ui.Box(c).Padding(2, 7, 2, 7).Radius(7).Background(bg)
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
	selected *T,
	open *bool,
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
			Selected: selected,
			Open:     open,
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

func (e *EditorState) renderSettingsSheet(c *ui.Context, tk appleTokens) {
	e.syncSettingsSelectChoices()
	e.ensureHotkeyRecHandles()
	renderGlassSheet(c, tk, "settings", "设置", icons.Settings.Active, 792, e.CloseSettings, func() {
		// Balanced 2-column macOS Tahoe grouped inset layout
		ui.Row(c.Key("settings-columns")).Gap(20).AlignItems(ui.Start).Children(func() {
			// Left column: General + Save Preferences + Updates
			ui.Column(c).Width(352).Gap(16).Children(func() {
				// Section 1: General
				ui.Column(c).Gap(7).Children(func() {
					settingsSectionTitle(c, tk, "常规")
					settingsGroupCard(c, tk, func() {
						e.renderLiquidSwitchRow(c, tk, "settings-autostart", "开机自启", &e.openAtLoginToggle, func(on bool) {
							if err := e.app.SetOpenAtLogin(on); err != nil {
								e.openAtLoginToggle = e.app.OpenAtLogin()
								e.settingsErr = err.Error()
							} else {
								e.settingsErr = ""
								if on {
									e.SetToast("已开启开机自启（后台静默驻留托盘）")
								} else {
									e.SetToast("已关闭开机自启")
								}
							}
						})
						settingsInsetDivider(c, tk)

						settingsSelectRow(c, tk, "settings-theme-row", "settings-theme-select",
							"外观", "选择外观", "跟随系统或切换浅色/深色外观",
							&e.themeChoice, &e.themeSelectOpen, 132,
							[]glasswork.SelectOption[ThemeMode]{
								{Value: ThemeModeSystem, Label: "跟随系统"},
								{Value: ThemeModeLight, Label: "浅色"},
								{Value: ThemeModeDark, Label: "深色"},
							}, func(m ThemeMode) {
								e.themeChoiceSynced = m
								e.app.SetThemeMode(m)
							})
						settingsInsetDivider(c, tk)

						e.renderLiquidSwitchRowTip(c, tk, "settings-persist-history", "跨重启保留历史",
							"开启后在本地保留最近最多 12 张压缩截图（上限 24 MB）；关闭时仅存内存并清理磁盘缓存",
							&e.persistHistoryToggle, func(on bool) {
								e.app.SetPersistHistory(on)
								if on {
									e.SetToast("已开启跨重启保留最近截图（上限 12 张 / 24 MB）")
								} else {
									e.SetToast("已切换为纯内存隐私模式并清理历史缓存")
								}
							})
						settingsInsetDivider(c, tk)

						settingsSelectRow(c, tk, "settings-winstyle-row", "settings-winstyle-select",
							"窗口截图", "选择窗口截图样式", "吸附截取圆角窗口时的默认样式（选区后也可按 W 临时切换）",
							&e.winStyleChoice, &e.winStyleSelectOpen, 132,
							[]glasswork.SelectOption[WindowCaptureStyle]{
								{Value: WindowCaptureRounded, Label: "透明圆角"},
								{Value: WindowCaptureShadow, Label: "圆角 + 投影"},
								{Value: WindowCaptureRect, Label: "原始矩形"},
							}, func(st WindowCaptureStyle) {
								e.winStyleSynced = st
								e.app.SetWindowCaptureStyle(st)
							})
					})
				})

				// Section 2: Save Preferences
				ui.Column(c).Gap(7).Children(func() {
					settingsSectionTitle(c, tk, "保存偏好")
					settingsGroupCard(c, tk, func() {
						e.renderLiquidSwitchRow(c, tk, "settings-quicksave", "静默快速保存", &e.quickSaveToggle, func(on bool) {
							e.app.SetQuickSave(on)
							if on {
								e.SetToast("已开启静默快速保存（跳过保存弹窗）")
							} else {
								e.SetToast("已关闭静默快速保存")
							}
						})
						settingsInsetDivider(c, tk)

						settingsSelectRow(c, tk, "settings-format-row", "settings-format-select",
							"默认格式", "选择默认格式", "选择截图默认导出格式",
							&e.formatChoice, &e.formatSelectOpen, 132,
							[]glasswork.SelectOption[string]{
								{Value: SaveFormatPNG, Label: "PNG"},
								{Value: SaveFormatJPEG, Label: "JPEG"},
							}, func(v string) {
								e.formatChoiceSynced = v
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
							if settingsSurfaceBtn(c, tk, "settings-choose-dir", "更改", "更改保存目录", "选择默认保存目录") {
								e.app.ChooseSaveDir()
							}
							if customDir != "" && appleMiniBtn(c, tk, icons.Close, "恢复默认保存目录") {
								e.app.SetSaveDir("")
								e.SetToast("已恢复系统默认图片目录")
							}
						})
					})
				})

				// Section 3: Software Updates
				ui.Column(c).Gap(7).Children(func() {
					settingsSectionTitle(c, tk, "软件更新")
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
								Height(26).Padding(0, 11, 0, 9).Gap(5).Radius(8).
								AlignItems(ui.Center).Shrink(0).
								Role(ui.RoleButton).Label(btnLabel).
								Cursor(ui.CursorPointer).Tooltip(btnTip)
							btnFg := tk.textPrimary
							if avail != "" {
								checkBtn.Material(glasswork.Tinted(tk.accent))
								btnFg = ui.Hex("#FFFFFF")
							} else {
								if checkBtn.Hovered() {
									checkBtn.Background(tk.hoverFill).Border(1, tk.inks.AccentBorder)
									btnFg = tk.inks.Accent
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
					})
				})
			})

			// Right column: Global Hotkeys + Offline OCR Engine
			ui.Column(c).Grow(1).Gap(16).Children(func() {
				// Section 4: Global Hotkeys
				ui.Column(c).Gap(7).Children(func() {
					ui.Row(c).AlignItems(ui.Center).Children(func() {
						ui.Text(c, "全局快捷键").FontSize(11.5).FontWeight(700).LetterSpacing(0.3).
							TextColor(tk.textSecondary).Margin(0, 0, 0, 6).Grow(1)
						resetBtn := ui.Row(c.Key("settings-reset-hotkeys")).
							Height(22).Padding(0, 9, 0, 9).Radius(11).AlignItems(ui.Center).
							Role(ui.RoleButton).Label("恢复默认").
							Cursor(ui.CursorPointer).Tooltip("恢复全部默认快捷键")
						rCol := tk.textSecondary
						if resetBtn.Hovered() {
							resetBtn.Background(tk.hoverFill)
							rCol = tk.inks.Accent
						}
						resetBtn.Transition(ui.ElementTransition{Colors: true, Animation: &glasswork.AnimColorFade})
						glasswork.ApplyLiquidButton(resetBtn, glasswork.CompactButtonOpts())
						resetBtn.Children(func() {
							ui.Text(c, "恢复默认").FontSize(11).FontWeight(600).TextColor(rCol).SingleLine()
						})
						if resetBtn.Clicked() {
							e.stopRecordingHotkey()
							if err := e.app.ResetDefaultHotkeys(); err != nil {
								e.settingsErr = err.Error()
							} else {
								e.settingsErr = ""
								e.SetToast("已恢复默认快捷键")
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
								idleTip:    "点击录制快捷键（录制时按 Backspace 可取消）",
								recTip:     "按下组合键保存，Esc 退出，Backspace 取消快捷键",
								parse:      ParseHotkeyInput,
								onStart:    func() { e.startRecordingHotkey(c, idx, m.Action) },
								onCommit:   func(next string) { e.commitHotkey(m.Action, next) },
							})
						}
					})
				})

				// Section 5: Offline OCR Engine & On-Demand PP-OCRv6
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
							"识别引擎", "选择识别引擎", "选择离线文字识别引擎",
							&e.ocrEngineChoice, &e.ocrEngineSelectOpen, 148,
							[]glasswork.SelectOption[ocr.Engine]{
								{Value: ocr.EngineSystem, Label: "系统原生"},
								{Value: ocr.EnginePPOCRv6, Label: "PP-OCRv6", Badge: ppocrBadge},
							}, func(eng ocr.Engine) {
								if eng == ocr.EngineSystem {
									e.ocrEngineSynced = ocr.EngineSystem
									e.app.SetOCREngine(ocr.EngineSystem)
									e.SetToast("已切换为系统原生文字识别")
									return
								}
								if ocrSt.Installed {
									e.ocrEngineSynced = ocr.EnginePPOCRv6
									e.app.SetOCREngine(ocr.EnginePPOCRv6)
									e.SetToast("已切换为本地 PP-OCRv6 高精度识别")
									return
								}
								e.ocrEngineChoice = ocrSt.Engine
								e.ocrEngineSynced = ocrSt.Engine
								if !ocrSt.Downloading {
									e.app.StartPPOCRDownload()
									e.SetToast("开始按需下载 PP-OCRv6 本地模型…")
								} else {
									e.SetToast("PP-OCRv6 模型正在下载中…")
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
								mb := float64(ocrSt.DiskBytes) / (1024 * 1024)
								ui.Row(c).AlignItems(ui.Center).Gap(8).Grow(1).Children(func() {
									ui.Text(c, "PP-OCRv6").FontSize(13).FontWeight(500).TextColor(tk.textPrimary).SingleLine()
									settingsBadge(c, fmt.Sprintf("已就绪 · %.1f MB", mb), tk.inks.AccentFill, tk.inks.AccentBorder, tk.inks.Accent, "")
								})
								if settingsDangerPillBtn(c, tk, "settings-ocr-delete", "清理", "清理模型", "删除本地 PP-OCRv6 模型并切回系统原生") {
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
								if settingsSurfaceBtn(c, tk, "settings-ocr-download", dlLabel, dlLabel, "按需下载 PP-OCRv6 模型与 ONNX Runtime (~30 MB)") {
									e.app.StartPPOCRDownload()
								}
							}
						})
						settingsInsetDivider(c, tk)

						e.renderShortcutRecorderRow(c, tk, shortcutRecorderRowOpts{
							rowKey:     "settings-ocr-shortcut-row",
							recKey:     "settings-ocr-shortcut-rec",
							clrKey:     "settings-ocr-shortcut-clr",
							title:      "选区识字快捷键",
							actionName: "选区识字",
							acc:        e.app.OCRShortcut(),
							recording:  e.recordingLocalOCR,
							handle:     &e.localOCRRecHandle,
							idleTip:    "点击录制截图遮罩/工作台识字快捷键（默认 Shift + C，支持单键或组合键，按 Backspace 取消）",
							recTip:     "按下单键或组合键保存，Esc 退出，Backspace 取消快捷键",
							parse:      ParseLocalShortcutInput,
							onStart:    func() { e.startRecordingLocalOCR(c) },
							onCommit:   e.commitLocalOCRShortcut,
						})
						settingsInsetDivider(c, tk)

						e.renderLiquidSwitchRowTip(c, tk, "settings-ocr-autocopy", "识别后自动复制",
							"开启后，识字完成将自动复制全部文字并收起截图遮罩（按住 Alt 点击「提取文字」可临时保留原位选字）",
							&e.ocrAutoCopyToggle, func(on bool) {
								e.app.SetOCRAutoCopy(on)
								if on {
									e.SetToast("已开启识别后自动复制")
								} else {
									e.SetToast("已关闭识别后自动复制（保持原位划词）")
								}
							})
						settingsInsetDivider(c, tk)

						ui.Row(c.Key("settings-redact-kw-row")).
							Height(42).Padding(0, 12, 0, 14).Gap(10).AlignItems(ui.Center).Children(func() {
							ui.Text(c, "敏感词").FontSize(13).FontWeight(500).TextColor(tk.textPrimary).SingleLine().Shrink(0)
							kwInp := ui.TextInput(c.Key("settings-redact-keywords"), &e.redactKeywordsInput).
								Grow(1).Height(28).Radius(8).Padding(0, 9, 0, 9).
								FontSize(12).TextColor(tk.textPrimary).
								Background(tk.cardBg.Alpha(0.78)).Border(1, tk.hairline).
								Placeholder("姓名、公司、域名（逗号分隔）").
								Label("自定义敏感词").Tooltip("智能打码时自动遮挡这些关键词（逗号分隔）")
							if kwInp.Changed() {
								e.app.SetRedactKeywords(e.redactKeywordsInput)
							}
						})
					})
				})
			})
		})

		if e.settingsErr != "" {
			ui.Row(c.Key("settings-err")).
				Padding(8, 12, 8, 12).Radius(12).
				Background(tk.inks.DangerFill).AlignItems(ui.Center).Children(func() {
				ui.Text(c, e.settingsErr).FontSize(12).FontWeight(600).TextColor(tk.inks.Danger)
			})
		}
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
			Height(26).MinWidth(124).Padding(0, 11, 0, 11).Radius(8).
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
				pill.Background(tk.hoverFill).Border(1, tk.inks.AccentBorder)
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
				Role(ui.RoleButton).Label("取消" + opts.actionName + "快捷键").
				Cursor(ui.CursorPointer).Tooltip("取消快捷键")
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
	trackOn := tk.ctaBg
	trackOff := ui.RGBA(0, 0, 0, 0.16)
	if tk.dark {
		trackOff = ui.RGBA(255, 255, 255, 0.18)
	}

	sw.Children(func() {
		ui.Text(c, label).FontSize(13).FontWeight(500).TextColor(tk.textPrimary).Grow(1)
		ui.Box(c).Size(40, 22).Radius(11).Draw(func(pt *ui.Painter, r ui.Rect) {
			t := clamp32(prog, 0, 1)
			trackCol := trackOff.MixOklab(trackOn, t)
			pt.Fill(r, trackCol, r.H/2)
			strokeCol := ui.RGBA(0, 0, 0, 0.08*(1-t))
			if tk.dark {
				strokeCol = ui.RGBA(255, 255, 255, 0.10*(1-t))
			}
			pt.Stroke(r, strokeCol, r.H/2, 1)
			const pad = float32(2)
			knob := r.H - pad*2
			kx := r.X + pad + (r.W-knob-pad*2)*t
			kr := ui.Rect{X: kx, Y: r.Y + pad, W: knob, H: knob}
			pt.Shadow(kr, knob/2, 0, 1, 3, 0, ui.RGBA(0, 0, 0, 0.20))
			pt.Fill(kr, ui.Hex("#FFFFFF"), knob/2)
		})
	})

	if sw.Changed() {
		onChanged(*on)
	}
}
