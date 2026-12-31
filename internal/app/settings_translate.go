package app

import (
	"context"
	"fmt"
	"time"

	"github.com/egoist/mygo/ui"

	"koma/internal/glasswork"
	"koma/internal/translate"
)

func (e *EditorState) renderSettingsTranslateTab(c *ui.Context, tk appleTokens) {
	txCfg := e.app.TranslateConfig()
	meta := translate.MetaForProvider(txCfg.Provider)

	e.translateProbeMu.Lock()
	testing := e.translateTesting
	testOK := e.translateTestOK
	testMsg := e.translateTestMsg
	e.translateProbeMu.Unlock()

	inpBg, inpBorder := ui.RGBA(255, 255, 255, 0.88), ui.RGBA(0, 0, 0, 0.085)
	if tk.dark {
		inpBg, inpBorder = ui.RGBA(0, 0, 0, 0.24), ui.RGBA(255, 255, 255, 0.09)
	}

	providerOpts := make([]glasswork.SelectOption[translate.Provider], 0, len(translate.ProviderOrder))
	for _, p := range translate.ProviderOrder {
		badge := ""
		if p.FreeWeb {
			badge = "内置"
		}
		providerOpts = append(providerOpts, glasswork.SelectOption[translate.Provider]{
			Value: p.ID,
			Label: p.Label,
			Badge: badge,
		})
	}

	targetOpts := make([]glasswork.SelectOption[translate.TargetLang], 0, len(translate.TargetLangOrder))
	for _, l := range translate.TargetLangOrder {
		targetOpts = append(targetOpts, glasswork.SelectOption[translate.TargetLang]{
			Value: l.Code,
			Label: l.Label,
		})
	}

	ui.Row(c.Key("settings-translate-columns")).Gap(20).AlignItems(ui.Start).Children(func() {
		// Left column: Provider & Endpoint configuration
		ui.Column(c).Width(404).Gap(14).Children(func() {
			ui.Column(c).Gap(7).Children(func() {
				settingsSectionTitle(c, tk, "翻译服务")
				settingsGroupCard(c, tk, func() {
					settingsSelectRow(c, tk, "settings-tx-provider-row", "settings-tx-provider-select",
						"服务商", "选择翻译服务商", "支持内置微软翻译、Google 翻译，或接入 OpenAI Chat / Responses 兼容接口",
						&e.translateProviderSel, 232,
						providerOpts, func(p translate.Provider) {
							e.commitTranslateInputs()
							e.translateProviderSel.synced = p
							next := e.app.SetTranslateProvider(p)
							txCfg = next
							meta = translate.MetaForProvider(next.Provider)
							e.translateBaseURLInput = next.BaseURL
							e.translateModelInput = next.Model
							e.translateAPIKeyInput = next.APIKey
							e.translateShowKey = false
							e.cancelTranslateProbe(true)
							e.SetToast("翻译服务商已切换为 " + meta.Label)
						})
					settingsInsetDivider(c, tk)

					// Base URL row
					ui.Row(c.Key("settings-tx-url-row")).
						Height(42).Padding(0, 12, 0, 14).Gap(10).AlignItems(ui.Center).Children(func() {
						ui.Text(c, "接口地址").FontSize(13).FontWeight(500).TextColor(tk.textPrimary).Width(60).SingleLine().Shrink(0)
						urlPh := meta.DefaultBaseURL
						if urlPh == "" {
							urlPh = "https://api.openai.com/v1"
						}
						urlTip := "接口基础地址（自动拼接 /chat/completions）"
						switch txCfg.Provider {
						case translate.ProviderMicrosoftFree:
							urlTip = "默认使用微软翻译官方接口（支持国内直连与系统代理，也可填写自建镜像地址）"
						case translate.ProviderGoogleFree:
							urlTip = "默认使用 Google 翻译官方接口（支持自动读取系统代理，也可填写自建镜像地址）"
						case translate.ProviderOpenAIResponses:
							urlTip = "接口基础地址（自动拼接 /responses）"
						}
						urlInp := ui.TextInput(c.Key("settings-tx-baseurl-"+string(txCfg.Provider)), &e.translateBaseURLInput).
							Grow(1).Height(28).Radius(10).Padding(0, 10, 0, 10).
							FontSize(12).TextColor(tk.textPrimary).
							Background(inpBg).Border(1, inpBorder).
							Placeholder(urlPh).
							Label("翻译接口地址").Tooltip(urlTip)
						if urlInp.Changed() {
							e.cancelTranslateProbe(true)
							e.commitTranslateInputs()
						}
					})

					if !meta.FreeWeb {
						settingsInsetDivider(c, tk)

						// Model row
						ui.Row(c.Key("settings-tx-model-row")).
							Height(42).Padding(0, 12, 0, 14).Gap(8).AlignItems(ui.Center).Children(func() {
							ui.Text(c, "模型名称").FontSize(13).FontWeight(500).TextColor(tk.textPrimary).Width(60).SingleLine().Shrink(0)
							modPh := meta.DefaultModel
							if modPh == "" {
								modPh = "gpt-4o-mini"
							}
							modInp := ui.TextInput(c.Key("settings-tx-model-"+string(txCfg.Provider)), &e.translateModelInput).
								Grow(1).Height(28).Radius(10).Padding(0, 10, 0, 10).
								FontSize(12).TextColor(tk.textPrimary).
								Background(inpBg).Border(1, inpBorder).
								Placeholder(modPh).
								Label("翻译模型名称").Tooltip("填写要使用的模型名称")
							if modInp.Changed() {
								e.cancelTranslateProbe(true)
								e.commitTranslateInputs()
							}
						})

						settingsInsetDivider(c, tk)

						// Encrypted API Key row (optional for local loopback services)
						ui.Row(c.Key("settings-tx-key-row")).
							Height(42).Padding(0, 12, 0, 14).Gap(8).AlignItems(ui.Center).Children(func() {
							ui.Text(c, "API Key").FontSize(13).FontWeight(500).TextColor(tk.textPrimary).Width(60).SingleLine().Shrink(0)
							keyInp := ui.TextInput(c.Key("settings-tx-apikey-"+string(txCfg.Provider)), &e.translateAPIKeyInput).
								Grow(1).Height(28).Radius(10).Padding(0, 10, 0, 10).
								FontSize(12).TextColor(tk.textPrimary).
								Background(inpBg).Border(1, inpBorder).
								Placeholder(meta.KeyPlaceholder).
								Label("翻译 API Key").Tooltip("仅保存在本机并加密存储，本地服务（127.0.0.1 / localhost）可留空或任意填写")
							if !e.translateShowKey {
								keyInp.Password()
							}
							if keyInp.Changed() {
								e.cancelTranslateProbe(true)
								e.commitTranslateInputs()
							}
							visLabel := "显示"
							if e.translateShowKey {
								visLabel = "隐藏"
							}
							if settingsSurfaceBtn(c, tk, "settings-tx-key-vis", visLabel, "切换密钥明文显示", "显示或隐藏 API Key") {
								e.translateShowKey = !e.translateShowKey
							}
						})
					}

					settingsInsetDivider(c, tk)

					// Connectivity test row
					ui.Row(c.Key("settings-tx-test-row")).
						Height(42).Padding(0, 12, 0, 14).Gap(8).AlignItems(ui.Center).Children(func() {
						ui.Row(c).AlignItems(ui.Center).Gap(7).Grow(1).Children(func() {
							ui.Text(c, "连接状态").FontSize(13).FontWeight(500).TextColor(tk.textPrimary).SingleLine().Shrink(0)
							switch {
							case testing:
								settingsBadge(c, "测试中…", tk.inks.AccentFill, tk.inks.AccentBorder, tk.inks.Accent, "")
							case testMsg != "" && testOK:
								settingsBadge(c, testMsg, tk.inks.AccentFill, tk.inks.AccentBorder, tk.inks.Accent, "")
							case testMsg != "":
								short := testMsg
								if rs := []rune(short); len(rs) > 18 {
									short = string(rs[:17]) + "…"
								}
								settingsBadge(c, short, tk.inks.DangerFill, ui.Color{}, tk.inks.Danger, testMsg)
							case meta.FreeWeb:
								settingsBadge(c, "就绪", tk.inks.AccentFill, tk.inks.AccentBorder, tk.inks.Accent, "内置翻译服务，无需配置密钥")
							case txCfg.IsConfigured():
								settingsBadge(c, "已配置", tk.hoverFill, tk.hairline, tk.textSecondary, "")
							default:
								settingsBadge(c, "待配置", tk.hoverFill, ui.Color{}, tk.textTertiary, "")
							}
						})

						testBtnLabel := "测试连接"
						if testing {
							testBtnLabel = "连接中…"
						}
						if settingsSurfaceBtn(c, tk, "settings-tx-test", testBtnLabel, "测试翻译连接", "测试当前翻译接口是否可用") && !testing {
							e.commitTranslateInputs()
							e.startTranslateConnectionTest()
						}
					})
				})
			})
		})

		// Right column: Language & display preferences
		ui.Column(c).Grow(1).Gap(14).Children(func() {
			ui.Column(c).Gap(7).Children(func() {
				settingsSectionTitle(c, tk, "翻译偏好")
				settingsGroupCard(c, tk, func() {
					settingsSelectRow(c, tk, "settings-tx-target-row", "settings-tx-target-select",
						"默认目标语言", "选择默认目标语言", "截图翻译与选字翻译的默认目标语言",
						&e.translateTargetSel, 136,
						targetOpts, func(lang translate.TargetLang) {
							e.translateTargetSel.synced = lang
							e.app.SetTranslateTargetLang(lang)
							e.SetToast("默认翻译目标已设为 " + translate.MetaForTargetLang(lang).Label)
						})
					settingsInsetDivider(c, tk)

					settingsSelectRow(c, tk, "settings-tx-mode-row", "settings-tx-mode-select",
						"默认展示方式", "选择翻译展示方式", "可在翻译工具栏中随时切换「浮窗」与「覆盖」",
						&e.translateModeSel, 136,
						[]glasswork.SelectOption[translate.DisplayMode]{
							{Value: translate.DisplayModeLens, Label: "侧边浮窗"},
							{Value: translate.DisplayModeInPlace, Label: "覆盖原图"},
						}, func(mode translate.DisplayMode) {
							e.translateModeSel.synced = mode
							e.app.SetTranslateDisplayMode(mode)
							if mode == translate.DisplayModeInPlace {
								e.SetToast("默认展示已设为「覆盖原图」")
							} else {
								e.SetToast("默认展示已设为「侧边浮窗」")
							}
						})
					settingsInsetDivider(c, tk)

					e.renderLiquidSwitchRowTip(c, tk, "settings-tx-smartflip", "中英智能翻转",
						"默认目标为中文且原文主要是中文时自动译为英文",
						&e.translateSmartFlip, func(on bool) {
							e.commitTranslateInputs()
							if on {
								e.SetToast("已开启中英智能翻转")
							} else {
								e.SetToast("已关闭中英智能翻转")
							}
						})
				})
			})
		})
	})
}

func (e *EditorState) startTranslateConnectionTest() {
	cfg := e.app.TranslateConfig()
	ctx, cancel := context.WithTimeout(context.Background(), 18*time.Second)

	e.translateProbeMu.Lock()
	if e.translateTesting {
		e.translateProbeMu.Unlock()
		cancel()
		return
	}
	e.translateProbeGen++
	gen := e.translateProbeGen
	e.translateProbeCancel = cancel
	e.translateTesting = true
	e.translateTestOK = false
	e.translateTestMsg = ""
	e.translateProbeMu.Unlock()
	e.app.invalidateEditor()

	go func() {
		defer cancel()
		dur, err := translate.TestConnection(ctx, cfg)

		e.translateProbeMu.Lock()
		if e.translateProbeGen == gen {
			e.translateTesting = false
			e.translateProbeCancel = nil
			if ctx.Err() == nil {
				if err != nil {
					e.translateTestOK = false
					e.translateTestMsg = err.Error()
				} else {
					e.translateTestOK = true
					e.translateTestMsg = fmt.Sprintf("已连通 · %d ms", max(1, int(dur.Milliseconds())))
				}
			}
		}
		e.translateProbeMu.Unlock()
		e.app.invalidateEditor()
	}()
}
