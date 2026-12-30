package app

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"koma/internal/glasswork"
	"koma/internal/icons"
	"koma/internal/translate"
)

func (e *EditorState) renderSettingsTranslateTab(c *ui.Context, tk appleTokens) {
	txCfg := e.app.TranslateConfig()
	meta := translate.MetaForProvider(txCfg.Provider)

	e.translateProbeMu.Lock()
	testing := e.translateTesting
	testOK := e.translateTestOK
	testMsg := e.translateTestMsg
	probingOllama := e.translateProbingOllama
	e.translateProbeMu.Unlock()

	inpBg, inpBorder := ui.RGBA(255, 255, 255, 0.88), ui.RGBA(0, 0, 0, 0.085)
	if tk.dark {
		inpBg, inpBorder = ui.RGBA(0, 0, 0, 0.24), ui.RGBA(255, 255, 255, 0.09)
	}

	providerOpts := make([]glasswork.SelectOption[translate.Provider], 0, len(translate.ProviderOrder))
	for _, p := range translate.ProviderOrder {
		badge := ""
		if p.FreeWeb {
			badge = "免费"
		} else if p.LocalOnly {
			badge = "离线"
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
		ui.Column(c).Width(382).Gap(14).Children(func() {
			ui.Column(c).Gap(7).Children(func() {
				engineHeading := "模型服务（OpenAI 兼容纯文本接口）"
				if meta.FreeWeb {
					engineHeading = "翻译引擎（免费免密钥 · 开箱即用）"
				}
				settingsSectionTitle(c, tk, engineHeading)
				settingsGroupCard(c, tk, func() {
					settingsSelectRow(c, tk, "settings-tx-provider-row", "settings-tx-provider-select",
						"服务商", "选择翻译服务商", "默认使用免费 Google 翻译，也可随时切换 DeepSeek / OpenAI / Gemini 或本机 Ollama",
						&e.translateProviderSel, 184,
						providerOpts, func(p translate.Provider) {
							e.translateProviderSel.synced = p
							next := e.app.SetTranslateProvider(p)
							e.translateBaseURLInput = next.BaseURL
							e.translateModelInput = next.Model
							e.translateAPIKeyInput = next.APIKey
							e.translateProbeMu.Lock()
							e.translateTestMsg = ""
							e.translateTestOK = false
							e.translateProbeMu.Unlock()
							e.SetToast("翻译服务商已切换为 " + translate.MetaForProvider(p).Label)
						})
					settingsInsetDivider(c, tk)

					// Base URL row (optional mirror override for Google Free, or OpenAI-compatible base URL)
					ui.Row(c.Key("settings-tx-url-row")).
						Height(42).Padding(0, 12, 0, 14).Gap(10).AlignItems(ui.Center).Children(func() {
						ui.Text(c, "接口地址").FontSize(13).FontWeight(500).TextColor(tk.textPrimary).Width(60).SingleLine().Shrink(0)
						urlPh := meta.DefaultBaseURL
						if urlPh == "" {
							urlPh = "https://your-endpoint/v1"
						}
						urlTip := "OpenAI 兼容接口 Base URL（自动追加 /chat/completions）"
						if meta.FreeWeb {
							urlTip = "默认使用 Google 翻译官方接口（支持自动读取系统代理，也可填写自建镜像地址）"
						}
						urlInp := ui.TextInput(c.Key("settings-tx-baseurl"), &e.translateBaseURLInput).
							Grow(1).Height(28).Radius(10).Padding(0, 10, 0, 10).
							FontSize(12).TextColor(tk.textPrimary).
							Background(inpBg).Border(1, inpBorder).
							Placeholder(urlPh).
							Label("翻译接口地址").Tooltip(urlTip)
						if urlInp.Changed() {
							e.commitTranslateInputs()
						}
					})

					if !meta.FreeWeb {
						settingsInsetDivider(c, tk)

						// Model row (+ one-click local Ollama detection)
						ui.Row(c.Key("settings-tx-model-row")).
							Height(42).Padding(0, 12, 0, 14).Gap(8).AlignItems(ui.Center).Children(func() {
							ui.Text(c, "模型名称").FontSize(13).FontWeight(500).TextColor(tk.textPrimary).Width(60).SingleLine().Shrink(0)
							modPh := meta.DefaultModel
							if modPh == "" {
								modPh = "deepseek-chat / qwen2.5:7b"
							}
							modInp := ui.TextInput(c.Key("settings-tx-model"), &e.translateModelInput).
								Grow(1).Height(28).Radius(10).Padding(0, 10, 0, 10).
								FontSize(12).TextColor(tk.textPrimary).
								Background(inpBg).Border(1, inpBorder).
								Placeholder(modPh).
								Label("翻译模型名称").Tooltip("用于纯文本翻译的模型标识")
							if modInp.Changed() {
								e.commitTranslateInputs()
							}
							if txCfg.Provider == translate.ProviderOllama {
								probeLabel := "探测"
								if probingOllama {
									probeLabel = "探测中…"
								}
								if settingsSurfaceBtn(c, tk, "settings-tx-ollama-probe", probeLabel, "自动探测本机 Ollama 模型", "自动检测本机已安装的 Ollama 模型并选用推荐项") && !probingOllama {
									e.startOllamaAutoDetect()
								}
							}
						})

						if txCfg.Provider != translate.ProviderOllama {
							settingsInsetDivider(c, tk)
							// Encrypted API Key row
							ui.Row(c.Key("settings-tx-key-row")).
								Height(42).Padding(0, 12, 0, 14).Gap(8).AlignItems(ui.Center).Children(func() {
								ui.Text(c, "API Key").FontSize(13).FontWeight(500).TextColor(tk.textPrimary).Width(60).SingleLine().Shrink(0)
								keyInp := ui.TextInput(c.Key("settings-tx-apikey"), &e.translateAPIKeyInput).
									Grow(1).Height(28).Radius(10).Padding(0, 10, 0, 10).
									FontSize(12).TextColor(tk.textPrimary).
									Background(inpBg).Border(1, inpBorder).
									Placeholder(meta.KeyPlaceholder).
									Label("翻译 API Key").Tooltip("仅保存在本机并加密存储，不会写入诊断日志")
								if !e.translateShowKey {
									keyInp.Password()
								}
								if keyInp.Changed() {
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
								settingsBadge(c, "开箱即用", tk.inks.AccentFill, tk.inks.AccentBorder, tk.inks.Accent, "免费免密钥，截图后直接翻译")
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
						if settingsSurfaceBtn(c, tk, "settings-tx-test", testBtnLabel, "测试翻译连接", "发送轻量探测验证当前翻译接口连通性与延迟") && !testing {
							e.commitTranslateInputs()
							e.startTranslateConnectionTest()
						}
					})
				})
			})
		})

		// Right column: Language preferences + Privacy & Shortcuts summary
		ui.Column(c).Grow(1).Gap(14).Children(func() {
			ui.Column(c).Gap(7).Children(func() {
				settingsSectionTitle(c, tk, "翻译偏好")
				settingsGroupCard(c, tk, func() {
					settingsSelectRow(c, tk, "settings-tx-target-row", "settings-tx-target-select",
						"默认目标语言", "选择默认目标语言", "框选翻译与划词微译的默认目标语种",
						&e.translateTargetSel, 136,
						targetOpts, func(lang translate.TargetLang) {
							e.translateTargetSel.synced = lang
							e.app.SetTranslateTargetLang(lang)
							e.SetToast("默认翻译目标已设为 " + translate.MetaForTargetLang(lang).Label)
						})
					settingsInsetDivider(c, tk)

					settingsSelectRow(c, tk, "settings-tx-mode-row", "settings-tx-mode-select",
						"默认展示方式", "选择翻译展示方式", "可在翻译工具栏中随时一键切换「原位」与「译镜」",
						&e.translateModeSel, 136,
						[]glasswork.SelectOption[translate.DisplayMode]{
							{Value: translate.DisplayModeLens, Label: "对照译镜"},
							{Value: translate.DisplayModeInPlace, Label: "原位覆盖"},
						}, func(mode translate.DisplayMode) {
							e.translateModeSel.synced = mode
							e.app.SetTranslateDisplayMode(mode)
							if mode == translate.DisplayModeInPlace {
								e.SetToast("默认展示已设为「原位覆盖」（按住 Space 透视原图）")
							} else {
								e.SetToast("默认展示已设为「对照译镜」")
							}
						})
					settingsInsetDivider(c, tk)

					e.renderLiquidSwitchRowTip(c, tk, "settings-tx-smartflip", "中英智能翻转",
						"当默认目标为中文且识别到的原文主要是中文时，自动翻为英文，无需手动切语种",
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

			ui.Column(c).Gap(7).Children(func() {
				settingsSectionTitle(c, tk, "隐私与入口")
				settingsGroupCard(c, tk, func() {
					ui.Row(c.Key("settings-tx-privacy-row")).
						Height(40).Padding(0, 12, 0, 14).Gap(8).AlignItems(ui.Center).Children(func() {
						ui.Text(c, "数据边界").FontSize(13).FontWeight(500).TextColor(tk.textPrimary).Grow(1)
						if txCfg.IsLocal() {
							settingsBadge(c, "本机离线 · 零上传", tk.inks.AccentFill, tk.inks.AccentBorder, tk.inks.Accent, "请求仅发往本机回环地址，不经过任何外部服务器")
						} else {
							settingsBadge(c, "仅传 OCR 文本", tk.hoverFill, tk.hairline, tk.textSecondary, "先在本地完成 OCR，仅将识别出的纯文本发往你配置的接口，不上传截图")
						}
					})
					settingsInsetDivider(c, tk)

					ui.Row(c.Key("settings-tx-secret-row")).
						Height(40).Padding(0, 12, 0, 14).Gap(8).AlignItems(ui.Center).Children(func() {
						if meta.FreeWeb {
							ui.Text(c, "网络与鉴权").FontSize(13).FontWeight(500).TextColor(tk.textPrimary).Grow(1)
							settingsBadge(c, "免密钥 · 跟随系统代理", tk.hoverFill, tk.hairline, tk.textSecondary, "无需注册账号或密钥；自动遵循环境变量与系统代理设置")
						} else {
							ui.Text(c, "密钥保护").FontSize(13).FontWeight(500).TextColor(tk.textPrimary).Grow(1)
							secLabel := "本机加密存储"
							if !isMacOS {
								secLabel = "DPAPI 加密"
							}
							settingsBadge(c, secLabel, tk.hoverFill, tk.hairline, tk.textSecondary, "API Key 加密后写入本地配置，绝不输出到崩溃或诊断日志")
						}
					})
					settingsInsetDivider(c, tk)

					ui.Row(c.Key("settings-tx-shortcut-row")).
						Height(40).Padding(0, 12, 0, 14).Gap(8).AlignItems(ui.Center).Children(func() {
						ui.Text(c, "截图翻译").FontSize(13).FontWeight(500).TextColor(tk.textPrimary).Grow(1)
						hk := FormatHotkeyDisplay(e.app.Hotkey(HotkeyTranslate))
						settingsBadge(c, hk, tk.hoverFill, tk.hairline, tk.textSecondary, "全局截图翻译快捷键")
						if settingsSurfaceBtn(c, tk, "settings-tx-goto-hk", "修改", "前往修改快捷键", "跳转到快捷键页自定义截图翻译热键") {
							e.setSettingsTab(settingsTabShortcuts)
						}
					})
					settingsInsetDivider(c, tk)

					ui.Row(c.Key("settings-tx-local-row")).
						Height(40).Padding(0, 12, 0, 14).Gap(8).AlignItems(ui.Center).Children(func() {
						ui.Text(c, "选区 / 贴图内翻译").FontSize(13).FontWeight(500).TextColor(tk.textPrimary).Grow(1)
						lk := FormatHotkeyDisplay(e.app.LocalShortcut(LocalActionTranslate))
						settingsBadge(c, lk, tk.hoverFill, tk.hairline, tk.textSecondary, "框选后、工作台或桌面贴图内一键唤起液态译镜")
						if !txCfg.IsLocal() {
							probeLbl := "连 Ollama"
							if probingOllama {
								probeLbl = "探测中…"
							}
							if settingsSurfaceBtn(c, tk, "settings-tx-quick-ollama", probeLbl, "一键探测本机 Ollama", "若本机已启动 Ollama，一键切换为纯离线本地翻译") && !probingOllama {
								e.startOllamaAutoDetect()
							}
						}
					})
				})
			})
		})
	})

	// Keep unused icon import clean if refined later
	_ = icons.Translate
}

func (e *EditorState) startTranslateConnectionTest() {
	cfg := e.app.TranslateConfig()
	e.translateProbeMu.Lock()
	if e.translateTesting {
		e.translateProbeMu.Unlock()
		return
	}
	e.translateTesting = true
	e.translateTestOK = false
	e.translateTestMsg = ""
	e.translateProbeMu.Unlock()
	e.app.invalidateEditor()

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 18*time.Second)
		defer cancel()
		dur, err := translate.TestConnection(ctx, cfg)

		e.translateProbeMu.Lock()
		e.translateTesting = false
		if err != nil {
			e.translateTestOK = false
			e.translateTestMsg = err.Error()
		} else {
			e.translateTestOK = true
			e.translateTestMsg = fmt.Sprintf("已连通 · %d ms", max(1, int(dur.Milliseconds())))
		}
		e.translateProbeMu.Unlock()
		e.app.invalidateEditor()
	}()
}

func (e *EditorState) startOllamaAutoDetect() {
	baseURL := strings.TrimSpace(e.translateBaseURLInput)
	if e.app.TranslateConfig().Provider != translate.ProviderOllama {
		baseURL = translate.MetaForProvider(translate.ProviderOllama).DefaultBaseURL
	}
	e.translateProbeMu.Lock()
	if e.translateProbingOllama {
		e.translateProbeMu.Unlock()
		return
	}
	e.translateProbingOllama = true
	e.translateProbeMu.Unlock()
	e.app.invalidateEditor()

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		models, err := translate.DetectLocalOllama(ctx, baseURL)

		var picked string
		if err == nil && len(models) > 0 {
			picked = models[0]
			cfg := e.app.TranslateConfig()
			cfg.Provider = translate.ProviderOllama
			cfg.BaseURL = translate.MetaForProvider(translate.ProviderOllama).DefaultBaseURL
			cfg.Model = picked
			cfg.APIKey = ""
			e.app.SetTranslateConfig(cfg)
		}

		e.translateProbeMu.Lock()
		e.translateProbingOllama = false
		if err != nil {
			e.translateTestOK = false
			e.translateTestMsg = err.Error()
		} else {
			e.translateTestOK = true
			e.translateTestMsg = fmt.Sprintf("已发现 %s", picked)
		}
		e.translateProbeMu.Unlock()

		// Update bound UI fields cleanly on the UI thread via Editor window update.
		applyUI := func() {
			if picked != "" {
				cfg := e.app.TranslateConfig()
				e.translateProviderSel.set(cfg.Provider)
				e.translateBaseURLInput = cfg.BaseURL
				e.translateModelInput = cfg.Model
				e.translateAPIKeyInput = ""
				e.SetToast("已自动接入本机 Ollama：" + picked)
			}
		}
		e.app.mu.Lock()
		w := e.app.editorWin
		e.app.mu.Unlock()
		if w != nil {
			w.Update(applyUI)
		} else {
			applyUI()
		}
	}()
}
