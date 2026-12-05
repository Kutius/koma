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

// OpenSettings syncs OS startup and updater state and opens the Settings sheet.
func (e *EditorState) OpenSettings() {
	e.app.SyncOpenAtLogin()
	e.app.SyncUpdaterState()
	e.openAtLoginToggle = e.app.OpenAtLogin()
	e.autoCheckUpdatesToggle = e.app.AutomaticUpdateChecks()
	e.quickSaveToggle = e.app.QuickSave()
	e.persistHistoryToggle = e.app.PersistHistory()
	e.redactKeywordsInput = e.app.RedactKeywords()
	e.syncSettingsSelectChoices()
	e.themeSelectOpen = false
	e.formatSelectOpen = false
	e.winStyleSelectOpen = false
	e.ocrEngineSelectOpen = false
	e.helpOpen = false
	e.settingsOpen = true
	e.settingsErr = ""
}

func (e *EditorState) syncSettingsSelectChoices() {
	curTheme := e.app.ThemeMode()
	if e.themeChoice == "" || curTheme != e.themeChoiceSynced {
		e.themeChoice = curTheme
		e.themeChoiceSynced = curTheme
	}
	curFmt := e.app.SaveFormat()
	if e.formatChoice == "" || curFmt != e.formatChoiceSynced {
		e.formatChoice = curFmt
		e.formatChoiceSynced = curFmt
	}
	curWinStyle := e.app.WindowCaptureStyle()
	if e.winStyleChoice == "" || curWinStyle != e.winStyleSynced {
		e.winStyleChoice = curWinStyle
		e.winStyleSynced = curWinStyle
	}
	curOCR := e.app.OCREngine()
	if e.ocrEngineChoice == "" || curOCR != e.ocrEngineSynced {
		e.ocrEngineChoice = curOCR
		e.ocrEngineSynced = curOCR
	}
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
	e.themeSelectOpen = false
	e.formatSelectOpen = false
	e.winStyleSelectOpen = false
	e.ocrEngineSelectOpen = false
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
	e.recordingHotkey = action
	e.settingsErr = ""
	e.app.PauseGlobalShortcuts()
	if idx >= 0 && idx < len(e.hotkeyRecHandles) {
		e.hotkeyRecHandles[idx].Focus(c)
	}
}

func (e *EditorState) stopRecordingHotkey() {
	if e.recordingHotkey != "" {
		e.recordingHotkey = ""
		e.app.ResumeGlobalShortcuts()
	}
}

func (e *EditorState) commitHotkey(action HotkeyAction, acc string) {
	err := e.app.SetHotkey(action, acc)
	e.recordingHotkey = ""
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

func (e *EditorState) renderHelpSheet(c *ui.Context, tk appleTokens) {
	ui.Overlay(c, func() {
		scrimAnim := glasswork.AnimColorFade
		scrim := ui.Box(c.Key("help-scrim")).Absolute().Top(0).Left(0).Right(0).Bottom(0).Background(tk.scrim).Center().
			Transition(ui.ElementTransition{
				Animation: &scrimAnim,
				Enter:     &ui.Motion{Opacity: 0},
				Exit:      &ui.Motion{Opacity: 0},
			})
		if scrim.Clicked() {
			e.helpOpen = false
		}
		scrim.Children(func() {
			sheet := ui.Column(c.Key("help-sheet")).
				Width(620).Padding(24).Gap(18).Radius(28).
				Material(glasswork.Card(tk.glass.Kind)).
				Transition(glasswork.PanelTransition(0, 12))
			sheet.Clicked()
			sheet.Children(func() {
				ui.Row(c).AlignItems(ui.Center).Children(func() {
					ui.Row(c).AlignItems(ui.Center).Gap(9).Grow(1).Children(func() {
						ui.Icon(c, icons.Help.Active).Size(19, 19).TextColor(tk.inks.Accent)
						ui.Text(c, "Koma · 快捷键").FontSize(17.5).FontWeight(700).LetterSpacing(-0.3).TextColor(tk.textPrimary)
					})
					if appleMiniBtn(c, tk, icons.Close, "关闭") {
						e.helpOpen = false
					}
				})
				ui.Row(c).Gap(16).AlignItems(ui.Start).Children(func() {
					ui.Column(c).Grow(1).Gap(7).Children(func() {
						settingsSectionTitle(c, tk, "全局与截图遮罩")
						settingsGroupCard(c, tk, func() {
							appleHelpRow(c, tk, FormatHotkeyDisplay(e.app.Hotkey(HotkeyArea)), "区域截图（原位标注）")
							settingsInsetDivider(c, tk)
							appleHelpRow(c, tk, FormatHotkeyDisplay(e.app.Hotkey(HotkeyLong)), "滚动长截图")
							settingsInsetDivider(c, tk)
							appleHelpRow(c, tk, FormatHotkeyDisplay(e.app.Hotkey(HotkeyOCR)), "文字识别（框选直达）")
							settingsInsetDivider(c, tk)
							appleHelpRow(c, tk, FormatHotkeyDisplay(e.app.Hotkey(HotkeyFull)), "全屏截图")
							settingsInsetDivider(c, tk)
							appleHelpRow(c, tk, FormatHotkeyDisplay(e.app.Hotkey(HotkeyDelay)), "延时 3 秒截图")
							settingsInsetDivider(c, tk)
							appleHelpRow(c, tk, FormatHotkeyDisplay(e.app.Hotkey(HotkeyPin)), "贴图剪贴板")
							settingsInsetDivider(c, tk)
							appleHelpRow(c, tk, "双击 / Enter", "完成并复制")
							settingsInsetDivider(c, tk)
							appleHelpRow(c, tk, "E / L / 方向键", "工作台 / 长截图 / 微调")
							settingsInsetDivider(c, tk)
							appleHelpRow(c, tk, "滚轮 / Tab", "细选控件 / 返回窗口")
							settingsInsetDivider(c, tk)
							appleHelpRow(c, tk, "W", "切换圆角 / 投影 / 直角")
							settingsInsetDivider(c, tk)
							appleHelpRow(c, tk, "Space / C / Shift", "吸附 / 复制色号 / 切格式")
						})
					})
					ui.Column(c).Grow(1).Gap(7).Children(func() {
						settingsSectionTitle(c, tk, "标注与贴图")
						settingsGroupCard(c, tk, func() {
							appleHelpRow(c, tk, "R / O / A / P / H", "矩形 / 椭圆 / 箭头 / 画笔 / 荧光")
							settingsInsetDivider(c, tk)
							appleHelpRow(c, tk, "X / B / S", "马赛克 / 模糊 / 聚光灯")
							settingsInsetDivider(c, tk)
							appleHelpRow(c, tk, "Shift+X / Alt+单击", "智能打码 / 整行打码")
							settingsInsetDivider(c, tk)
							appleHelpRow(c, tk, "Shift+O", "原地提取文字 (OCR)")
							settingsInsetDivider(c, tk)
							appleHelpRow(c, tk, "T / N / M / C", "文字 / 序号 / 测距 / 裁剪")
							settingsInsetDivider(c, tk)
							appleHelpRow(c, tk, "[ / ]", "调节字号 / 线宽 / 粒度")
							settingsInsetDivider(c, tk)
							appleHelpRow(c, tk, "Ctrl+Z / Ctrl+Y", "撤销 / 重做")
							settingsInsetDivider(c, tk)
							appleHelpRow(c, tk, "Ctrl+C / S / T", "复制 / 保存 / 贴图")
							settingsInsetDivider(c, tk)
							appleHelpRow(c, tk, "Ctrl+,", "打开设置")
							settingsInsetDivider(c, tk)
							appleHelpRow(c, tk, "滚轮 / Alt+滚轮", "贴图缩放 / 透明度")
						})
					})
				})
			})
		})
	})
}

func settingsSectionTitle(c *ui.Context, tk appleTokens, title string) {
	ui.Text(c, title).FontSize(11.5).FontWeight(700).LetterSpacing(0.3).
		TextColor(tk.textSecondary).Margin(0, 0, 0, 6)
}

func settingsGroupCard(c *ui.Context, tk appleTokens, body func()) {
	ui.Column(c).Radius(15).
		Background(tk.groupBg).
		Border(1, tk.groupBorder).
		Children(body)
}

func settingsInsetDivider(c *ui.Context, tk appleTokens) {
	ui.Box(c).Height(1).Margin(0, 12, 0, 14).Background(tk.hairline)
}

func (e *EditorState) renderSettingsSheet(c *ui.Context, tk appleTokens) {
	e.syncSettingsSelectChoices()
	e.ensureHotkeyRecHandles()
	ui.Overlay(c, func() {
		scrimAnim := glasswork.AnimColorFade
		scrim := ui.Box(c.Key("settings-scrim")).Absolute().Top(0).Left(0).Right(0).Bottom(0).Background(tk.scrim).Center().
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
				// Header
				ui.Row(c).AlignItems(ui.Center).Children(func() {
					ui.Row(c).AlignItems(ui.Center).Gap(9).Grow(1).Children(func() {
						ui.Icon(c, icons.Settings.Active).Size(19, 19).TextColor(tk.inks.Accent)
						ui.Text(c, "设置").FontSize(17.5).FontWeight(700).LetterSpacing(-0.3).TextColor(tk.textPrimary)
					})
					if appleMiniBtn(c, tk, icons.Close, "关闭") {
						e.CloseSettings()
					}
				})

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

								ui.Row(c.Key("settings-theme-row")).
									Height(40).Padding(0, 12, 0, 14).AlignItems(ui.Center).Children(func() {
									ui.Text(c, "外观").FontSize(13).FontWeight(500).TextColor(tk.textPrimary).Grow(1)
									glasswork.Select(c, glasswork.SelectProps[ThemeMode]{
										Key:      "settings-theme-select",
										Label:    "选择外观",
										Tooltip:  "跟随系统或切换浅色/深色外观",
										Selected: &e.themeChoice,
										Open:     &e.themeSelectOpen,
										Width:    132,
										Height:   28,
										Kind:     tk.glass.Kind,
										Accent:   tk.accent,
										AlignEnd: true,
										Options: []glasswork.SelectOption[ThemeMode]{
											{Value: ThemeModeSystem, Label: "跟随系统"},
											{Value: ThemeModeLight, Label: "浅色"},
											{Value: ThemeModeDark, Label: "深色"},
										},
										OnSelect: func(m ThemeMode) {
											e.themeChoiceSynced = m
											e.app.SetThemeMode(m)
										},
									})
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

								ui.Row(c.Key("settings-winstyle-row")).
									Height(40).Padding(0, 12, 0, 14).AlignItems(ui.Center).Children(func() {
									ui.Text(c, "窗口截图").FontSize(13).FontWeight(500).TextColor(tk.textPrimary).Grow(1)
									glasswork.Select(c, glasswork.SelectProps[WindowCaptureStyle]{
										Key:      "settings-winstyle-select",
										Label:    "选择窗口截图样式",
										Tooltip:  "吸附截取圆角窗口时的默认样式（选区后也可按 W 临时切换）",
										Selected: &e.winStyleChoice,
										Open:     &e.winStyleSelectOpen,
										Width:    132,
										Height:   28,
										Kind:     tk.glass.Kind,
										Accent:   tk.accent,
										AlignEnd: true,
										Options: []glasswork.SelectOption[WindowCaptureStyle]{
											{Value: WindowCaptureRounded, Label: "透明圆角"},
											{Value: WindowCaptureShadow, Label: "圆角 + 投影"},
											{Value: WindowCaptureRect, Label: "原始矩形"},
										},
										OnSelect: func(st WindowCaptureStyle) {
											e.winStyleSynced = st
											e.app.SetWindowCaptureStyle(st)
										},
									})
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

								ui.Row(c.Key("settings-format-row")).
									Height(40).Padding(0, 12, 0, 14).AlignItems(ui.Center).Children(func() {
									ui.Text(c, "默认格式").FontSize(13).FontWeight(500).TextColor(tk.textPrimary).Grow(1)
									glasswork.Select(c, glasswork.SelectProps[string]{
										Key:      "settings-format-select",
										Label:    "选择默认格式",
										Tooltip:  "选择截图默认导出格式",
										Selected: &e.formatChoice,
										Open:     &e.formatSelectOpen,
										Width:    132,
										Height:   28,
										Kind:     tk.glass.Kind,
										Accent:   tk.accent,
										AlignEnd: true,
										Options: []glasswork.SelectOption[string]{
											{Value: SaveFormatPNG, Label: "PNG"},
											{Value: SaveFormatJPEG, Label: "JPEG"},
										},
										OnSelect: func(v string) {
											e.formatChoiceSynced = v
											e.app.SetSaveFormat(v)
										},
									})
								})
								settingsInsetDivider(c, tk)

								customDir := e.app.SaveDir()
								dirLabel := "系统图片目录"
								dirTip := e.app.EffectiveSaveDir()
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
									ui.Text(c, dirLabel).FontSize(11.5).FontWeight(500).TextColor(tk.textTertiary).SingleLine().Shrink(1).Tooltip(dirTip)
									chooseBtn := ui.Row(c.Key("settings-choose-dir")).
										Height(26).Padding(0, 10, 0, 10).Radius(8).AlignItems(ui.Center).Shrink(0).
										Role(ui.RoleButton).Label("更改保存目录").
										Cursor(ui.CursorPointer).Tooltip("选择默认保存目录")
									cFg := tk.textPrimary
									if chooseBtn.Hovered() {
										chooseBtn.Background(tk.hoverFill).Border(1, tk.inks.AccentBorder)
										cFg = tk.inks.Accent
									} else if tk.dark {
										chooseBtn.Background(ui.RGBA(255, 255, 255, 0.075)).Border(1, ui.RGBA(255, 255, 255, 0.12))
									} else {
										chooseBtn.Background(ui.RGBA(255, 255, 255, 0.86)).Border(1, ui.RGBA(0, 0, 0, 0.10))
									}
									chooseBtn.Transition(ui.ElementTransition{Colors: true, Animation: &glasswork.AnimColorFade})
									glasswork.ApplyLiquidButton(chooseBtn, glasswork.CompactButtonOpts())
									chooseBtn.Children(func() {
										ui.Text(c, "更改").FontSize(11.5).FontWeight(600).TextColor(cFg).SingleLine()
									})
									if chooseBtn.Clicked() {
										e.app.ChooseSaveDir()
									}
									if customDir != "" {
										if appleMiniBtn(c, tk, icons.Close, "恢复默认保存目录") {
											e.app.SetSaveDir("")
											e.SetToast("已恢复系统默认图片目录")
										}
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
								verLabel := "v" + e.app.AppVersion()
								ui.Row(c.Key("settings-update-row")).
									Height(40).Padding(0, 12, 0, 14).Gap(8).AlignItems(ui.Center).Children(func() {
									ui.Row(c).AlignItems(ui.Center).Gap(7).Grow(1).Children(func() {
										ui.Text(c, "版本").FontSize(13).FontWeight(500).TextColor(tk.textPrimary).SingleLine()
										ui.Box(c).Padding(2, 7, 2, 7).Radius(7).
											Background(tk.hoverFill).Border(1, tk.hairline).Children(func() {
											ui.Text(c, verLabel).FontSize(11).FontWeight(600).TextColor(tk.textSecondary).SingleLine()
										})
										if avail != "" {
											ui.Box(c).Padding(2, 7, 2, 7).Radius(7).
												Background(tk.inks.AccentFill).Border(1, tk.inks.AccentBorder).Children(func() {
												ui.Textf(c, "新版本 v%s", avail).FontSize(11).FontWeight(600).TextColor(tk.inks.Accent).SingleLine()
											})
										}
									})

									btnLabel := "检查更新"
									btnTip := "从 GitHub Releases 检查 Koma 新版本"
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
										} else if tk.dark {
											checkBtn.Background(ui.RGBA(255, 255, 255, 0.075)).Border(1, ui.RGBA(255, 255, 255, 0.12))
										} else {
											checkBtn.Background(ui.RGBA(255, 255, 255, 0.86)).Border(1, ui.RGBA(0, 0, 0, 0.10))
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
									idx := i
									m := meta
									acc := e.app.Hotkey(m.Action)
									recording := e.recordingHotkey == m.Action

									ui.Row(c.Key("hk-row-"+string(m.Action))).
										Height(40).Padding(0, 10, 0, 14).Gap(6).AlignItems(ui.Center).Children(func() {
										ui.Text(c, m.Label).FontSize(13).FontWeight(500).TextColor(tk.textPrimary).Grow(1)

										recLabel := FormatHotkeyDisplay(acc)
										recTip := "点击录制快捷键（录制时按 Backspace 可取消）"
										if recording {
											recLabel = "请按下快捷键…"
											recTip = "按下组合键保存，Esc 退出，Backspace 取消快捷键"
										}

										pill := ui.Row(c.Key("hk-rec-"+string(m.Action))).
											Height(26).MinWidth(124).Padding(0, 11, 0, 11).Radius(8).
											AlignItems(ui.Center).Justify(ui.Center).
											Focusable().Bind(&e.hotkeyRecHandles[idx]).
											Role(ui.RoleButton).Label("修改" + m.Label + "快捷键").
											Cursor(ui.CursorPointer).Tooltip(recTip)

										fg := tk.textPrimary
										if recording {
											pill.Background(tk.inks.AccentFill).Border(1.5, tk.inks.Accent)
											fg = tk.inks.Accent
										} else {
											if acc == "" {
												fg = tk.textTertiary
											}
											if pill.Hovered() {
												pill.Background(tk.hoverFill).Border(1, tk.inks.AccentBorder)
											} else if tk.dark {
												pill.Background(ui.RGBA(255, 255, 255, 0.075)).Border(1, ui.RGBA(255, 255, 255, 0.12))
											} else {
												pill.Background(ui.RGBA(255, 255, 255, 0.86)).Border(1, ui.RGBA(0, 0, 0, 0.10))
											}
										}
										pill.Transition(ui.ElementTransition{Colors: true, Animation: &glasswork.AnimColorFade})
										glasswork.ApplyLiquidButton(pill, glasswork.CompactButtonOpts())

										if recording {
											pill.HandleInput(func(ev ui.InputEvent) bool {
												if ev.Kind != ui.InputKeyDown {
													return false
												}
												nextAcc, clear, cancel, ignored, errMsg := ParseHotkeyInput(ev)
												if ignored {
													return true
												}
												if cancel {
													e.stopRecordingHotkey()
													e.settingsErr = ""
													return true
												}
												if clear {
													e.commitHotkey(m.Action, "")
													return true
												}
												if errMsg != "" {
													e.settingsErr = errMsg
													return true
												}
												e.commitHotkey(m.Action, nextAcc)
												return true
											})
										}

										pill.Children(func() {
											ui.Text(c, recLabel).FontSize(11.5).FontWeight(600).LetterSpacing(0.15).TextColor(fg).SingleLine()
										})

										if pill.Clicked() {
											if recording {
												e.stopRecordingHotkey()
												e.settingsErr = ""
											} else {
												e.startRecordingHotkey(c, idx, m.Action)
											}
										}

										if acc != "" && !recording {
											clrBtn := ui.Box(c.Key("hk-clr-"+string(m.Action))).
												Size(24, 24).Center().Radius(12).
												Role(ui.RoleButton).Label("取消" + m.Label + "快捷键").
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
												e.commitHotkey(m.Action, "")
											}
										} else {
											ui.Box(c).Size(24, 24)
										}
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
								ui.Row(c.Key("settings-ocr-engine-row")).
									Height(40).Padding(0, 12, 0, 14).AlignItems(ui.Center).Children(func() {
									ui.Text(c, "识别引擎").FontSize(13).FontWeight(500).TextColor(tk.textPrimary).Grow(1)
									glasswork.Select(c, glasswork.SelectProps[ocr.Engine]{
										Key:      "settings-ocr-engine-select",
										Label:    "选择识别引擎",
										Tooltip:  "选择离线文字识别引擎",
										Selected: &e.ocrEngineChoice,
										Open:     &e.ocrEngineSelectOpen,
										Width:    148,
										Height:   28,
										Kind:     tk.glass.Kind,
										Accent:   tk.accent,
										AlignEnd: true,
										Options: []glasswork.SelectOption[ocr.Engine]{
											{Value: ocr.EngineSystem, Label: "系统原生"},
											{Value: ocr.EnginePPOCRv6, Label: "PP-OCRv6", Badge: ppocrBadge},
										},
										OnSelect: func(eng ocr.Engine) {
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
											} else if !ocrSt.Downloading {
												e.ocrEngineChoice = ocrSt.Engine
												e.ocrEngineSynced = ocrSt.Engine
												e.app.StartPPOCRDownload()
												e.SetToast("开始按需下载 PP-OCRv6 本地模型…")
											} else {
												e.ocrEngineChoice = ocrSt.Engine
												e.ocrEngineSynced = ocrSt.Engine
												e.SetToast("PP-OCRv6 模型正在下载中…")
											}
										},
									})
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

										pct := float32(ocrSt.Percent / 100.0)
										if pct < 0 {
											pct = 0
										} else if pct > 1 {
											pct = 1
										}
										trackCol := tk.hairline
										if tk.dark {
											trackCol = ui.RGBA(255, 255, 255, 0.16)
										}
										accentCol := tk.accent
										ui.Box(c.Key("settings-ocr-progress")).Height(6).Grow(1).Radius(3).Draw(func(pt *ui.Painter, r ui.Rect) {
											pt.Fill(r, trackCol, r.H/2)
											if pct > 0.01 {
												fillW := r.W * pct
												if fillW < r.H {
													fillW = r.H
												}
												pt.Fill(ui.Rect{X: r.X, Y: r.Y, W: fillW, H: r.H}, accentCol, r.H/2)
											}
										})

										ui.Textf(c, "%d%%", int(math.Round(ocrSt.Percent))).
											FontSize(11.5).FontWeight(600).TextColor(tk.inks.Accent).SingleLine().Shrink(0).
											ContentTransition(glasswork.ContentNumeric)

										cancelBtn := ui.Row(c.Key("settings-ocr-cancel")).
											Height(26).Padding(0, 10, 0, 10).Radius(13).AlignItems(ui.Center).Shrink(0).
											Role(ui.RoleButton).Label("取消下载").
											Cursor(ui.CursorPointer).Tooltip("取消 PP-OCRv6 模型下载")
										cFg := tk.textSecondary
										if cancelBtn.Hovered() {
											cancelBtn.Background(tk.inks.DangerFill)
											cFg = tk.inks.Danger
										} else {
											cancelBtn.Background(tk.cardBg.Alpha(0.70)).Border(1, tk.hairline)
										}
										cancelBtn.Transition(ui.ElementTransition{Colors: true, Animation: &glasswork.AnimColorFade})
										glasswork.ApplyLiquidButton(cancelBtn, glasswork.CompactButtonOpts())
										cancelBtn.Children(func() {
											ui.Text(c, "取消").FontSize(11.5).FontWeight(600).TextColor(cFg).SingleLine()
										})
										if cancelBtn.Clicked() {
											e.app.CancelPPOCRDownload()
										}
									} else if ocrSt.Installed {
										mb := float64(ocrSt.DiskBytes) / (1024 * 1024)
										ui.Row(c).AlignItems(ui.Center).Gap(8).Grow(1).Children(func() {
											ui.Text(c, "PP-OCRv6").FontSize(13).FontWeight(500).TextColor(tk.textPrimary).SingleLine()
											ui.Box(c).Padding(2, 7, 2, 7).Radius(7).
												Background(tk.inks.AccentFill).Border(1, tk.inks.AccentBorder).Children(func() {
												ui.Textf(c, "已就绪 · %.1f MB", mb).FontSize(11).FontWeight(600).TextColor(tk.inks.Accent).SingleLine()
											})
										})

										delBtn := ui.Row(c.Key("settings-ocr-delete")).
											Height(26).Padding(0, 10, 0, 10).Radius(13).AlignItems(ui.Center).Shrink(0).
											Role(ui.RoleButton).Label("清理模型").
											Cursor(ui.CursorPointer).Tooltip("删除本地 PP-OCRv6 模型并切回系统原生")
										dFg := tk.textSecondary
										if delBtn.Hovered() {
											delBtn.Background(tk.inks.DangerFill)
											dFg = tk.inks.Danger
										} else {
											delBtn.Background(tk.cardBg.Alpha(0.70)).Border(1, tk.hairline)
										}
										delBtn.Transition(ui.ElementTransition{Colors: true, Animation: &glasswork.AnimColorFade})
										glasswork.ApplyLiquidButton(delBtn, glasswork.CompactButtonOpts())
										delBtn.Children(func() {
											ui.Text(c, "清理").FontSize(11.5).FontWeight(600).TextColor(dFg).SingleLine()
										})
										if delBtn.Clicked() {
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
												ui.Box(c).Padding(2, 7, 2, 7).Radius(7).Background(tk.inks.DangerFill).Children(func() {
													ui.Text(c, "下载失败").FontSize(11).FontWeight(600).TextColor(tk.inks.Danger).SingleLine().Tooltip(ocrSt.ErrMsg)
												})
											} else {
												ui.Box(c).Padding(2, 7, 2, 7).Radius(7).Background(tk.hoverFill).Children(func() {
													ui.Text(c, "未下载 · ~30 MB").FontSize(11).FontWeight(500).TextColor(tk.textTertiary).SingleLine()
												})
											}
										})

										dlLabel := "下载模型"
										if ocrSt.ErrMsg != "" {
											dlLabel = "重试"
										}
										dlBtn := ui.Row(c.Key("settings-ocr-download")).
											Height(26).Padding(0, 11, 0, 11).Radius(8).AlignItems(ui.Center).Shrink(0).
											Role(ui.RoleButton).Label(dlLabel).
											Cursor(ui.CursorPointer).Tooltip("按需下载 PP-OCRv6 模型与 ONNX Runtime (~30 MB)")
										dlFg := tk.textPrimary
										if dlBtn.Hovered() {
											dlBtn.Background(tk.hoverFill).Border(1, tk.inks.AccentBorder)
											dlFg = tk.inks.Accent
										} else if tk.dark {
											dlBtn.Background(ui.RGBA(255, 255, 255, 0.075)).Border(1, ui.RGBA(255, 255, 255, 0.12))
										} else {
											dlBtn.Background(ui.RGBA(255, 255, 255, 0.86)).Border(1, ui.RGBA(0, 0, 0, 0.10))
										}
										dlBtn.Transition(ui.ElementTransition{Colors: true, Animation: &glasswork.AnimColorFade})
										glasswork.ApplyLiquidButton(dlBtn, glasswork.CompactButtonOpts())
										dlBtn.Children(func() {
											ui.Text(c, dlLabel).FontSize(11.5).FontWeight(600).TextColor(dlFg).SingleLine()
										})
										if dlBtn.Clicked() {
											e.app.StartPPOCRDownload()
										}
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
		})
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
