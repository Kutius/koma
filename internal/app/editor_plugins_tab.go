package app

import (
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"koma/internal/glasswork"
	"koma/internal/icons"
	"koma/internal/plugin"
)

// OpenPluginsPage opens the standalone Plugins ecosystem workspace in Koma's main window.
// When no plugins are installed yet, it defaults cleanly to the Discover tab; otherwise
// it opens on Installed while refreshing the remote registry in the background.
func (e *EditorState) OpenPluginsPage() {
	hasInstalled := false
	if e.app != nil {
		if mgr := e.app.PluginsManager(); mgr != nil {
			mgr.Reload()
			hasInstalled = len(mgr.List()) > 0
			e.app.EnsurePluginDirWatcher()
			e.app.RefreshPluginMarket(false)
		}
	}
	e.CloseSettings()
	e.historyOpen = false
	e.pluginMenuOpen = false
	e.confirmDeletePluginID = ""
	e.pluginConsentPendingID = ""
	e.pluginsPageErr = ""
	e.pluginFieldDrafts = nil
	if e.pluginsTab == "" {
		if hasInstalled {
			e.pluginsTab = "installed"
		} else {
			e.pluginsTab = "discover"
		}
	} else if !hasInstalled && e.pluginsTab == "installed" {
		e.pluginsTab = "discover"
	}
	e.pluginsPageOpen = true
}

// ClosePluginsPage exits the standalone Plugins workspace back to Home or Studio.
func (e *EditorState) ClosePluginsPage() {
	e.pluginsPageOpen = false
	e.confirmDeletePluginID = ""
	e.pluginConsentPendingID = ""
	e.pluginsPageErr = ""
}

// PluginsPageOpen reports whether the standalone Plugins page is currently active.
func (e *EditorState) PluginsPageOpen() bool {
	return e.pluginsPageOpen
}

func (e *EditorState) ensurePluginMaps() {
	if e.pluginToggleBuf == nil {
		e.pluginToggleBuf = map[string]*bool{}
	}
	if e.pluginFieldDrafts == nil {
		e.pluginFieldDrafts = map[string]*string{}
	}
	if e.pluginBoolDrafts == nil {
		e.pluginBoolDrafts = map[string]*bool{}
	}
	e.pluginUIMu.Lock()
	if e.pluginBusyIDs == nil {
		e.pluginBusyIDs = map[string]string{}
	}
	if e.pluginTestFeedback == nil {
		e.pluginTestFeedback = map[string]string{}
	}
	if e.pluginTestFeedbackErr == nil {
		e.pluginTestFeedbackErr = map[string]bool{}
	}
	e.pluginUIMu.Unlock()
}

func (e *EditorState) setPluginBusy(key, label string) {
	e.pluginUIMu.Lock()
	if e.pluginBusyIDs == nil {
		e.pluginBusyIDs = map[string]string{}
	}
	if label == "" {
		delete(e.pluginBusyIDs, key)
	} else {
		e.pluginBusyIDs[key] = label
	}
	e.pluginUIMu.Unlock()
}

func (e *EditorState) pluginBusyLabel(key string) string {
	e.pluginUIMu.Lock()
	defer e.pluginUIMu.Unlock()
	return e.pluginBusyIDs[key]
}

func (e *EditorState) anyPluginBusy() bool {
	e.pluginUIMu.Lock()
	defer e.pluginUIMu.Unlock()
	return len(e.pluginBusyIDs) > 0
}

func (e *EditorState) setPluginTestResult(id, msg string, isErr bool) {
	e.pluginUIMu.Lock()
	if e.pluginTestFeedback == nil {
		e.pluginTestFeedback = map[string]string{}
	}
	if e.pluginTestFeedbackErr == nil {
		e.pluginTestFeedbackErr = map[string]bool{}
	}
	if msg == "" {
		delete(e.pluginTestFeedback, id)
		delete(e.pluginTestFeedbackErr, id)
	} else {
		e.pluginTestFeedback[id] = msg
		e.pluginTestFeedbackErr[id] = isErr
	}
	e.pluginUIMu.Unlock()
}

func (e *EditorState) pluginTestResult(id string) (string, bool) {
	e.pluginUIMu.Lock()
	defer e.pluginUIMu.Unlock()
	return e.pluginTestFeedback[id], e.pluginTestFeedbackErr[id]
}

func (e *EditorState) pluginTogglePtr(id string, cur bool) *bool {
	e.ensurePluginMaps()
	p, ok := e.pluginToggleBuf[id]
	if !ok {
		v := cur
		p = &v
		e.pluginToggleBuf[id] = p
	} else {
		*p = cur
	}
	return p
}

func (e *EditorState) pluginFieldDraftPtr(pluginID, key, fallback string) *string {
	e.ensurePluginMaps()
	k := pluginID + "\x00" + key
	p, ok := e.pluginFieldDrafts[k]
	if !ok {
		v := fallback
		p = &v
		e.pluginFieldDrafts[k] = p
	}
	return p
}

func (e *EditorState) pluginBoolDraftPtr(pluginID, key string, cur bool) *bool {
	e.ensurePluginMaps()
	k := pluginID + "\x00" + key
	p, ok := e.pluginBoolDrafts[k]
	if !ok {
		v := cur
		p = &v
		e.pluginBoolDrafts[k] = p
	} else {
		*p = cur
	}
	return p
}

func (e *EditorState) triggerPluginInstall(busyKey, spec, displayName string) {
	spec = strings.TrimSpace(spec)
	if spec == "" {
		e.pluginsPageErr = "请输入插件名称、GitHub 仓库、下载链接或本地路径"
		return
	}
	e.pluginsPageErr = ""
	e.setPluginBusy(busyKey, "安装中…")
	e.app.InstallPluginAsync(spec, func(res plugin.InstallResult, err error) {
		e.setPluginBusy(busyKey, "")
		e.pluginUIMu.Lock()
		if err != nil {
			e.pluginsPageErr = err.Error()
			e.pluginUIMu.Unlock()
			return
		}
		e.pluginsPageErr = ""
		e.selectedPluginID = res.Plugin.Manifest.ID
		e.pluginFieldDrafts = nil
		if busyKey == "manual" {
			e.pluginInstallSpec = ""
		}
		e.pluginUIMu.Unlock()

		name := res.Plugin.Manifest.Name
		if name == "" {
			name = displayName
		}
		switch {
		case res.Updated && res.PermissionsGrow:
			e.SetToast("已更新「" + name + "」，新增权限需重新确认启用")
		case res.Updated:
			e.SetToast("已更新「" + name + "」")
		case res.NeedsJSHost && res.Plugin.Enabled:
			e.SetToast("已安装并启用「" + name + "」，正在准备 JS 引擎…")
		case res.NeedsJSHost:
			e.SetToast("已安装「" + name + "」，正在自动准备 JS 引擎…")
		case res.Plugin.Enabled:
			e.SetToast("已安装并自动启用「" + name + "」")
		default:
			e.SetToast("已安装「" + name + "」")
		}
	})
}

func (e *EditorState) triggerPluginUpdate(p plugin.InstalledPlugin) {
	e.pluginsPageErr = ""
	e.setPluginBusy(p.Manifest.ID, "更新中…")
	e.app.UpdatePluginAsync(p.Manifest.ID, func(res plugin.InstallResult, err error) {
		e.setPluginBusy(p.Manifest.ID, "")
		e.pluginUIMu.Lock()
		if err != nil {
			e.pluginsPageErr = err.Error()
			e.pluginUIMu.Unlock()
			return
		}
		e.pluginsPageErr = ""
		e.pluginFieldDrafts = nil
		e.pluginUIMu.Unlock()
		if res.PermissionsGrow {
			e.SetToast("已更新「" + res.Plugin.Manifest.Name + "」，权限已扩展请确认后启用")
		} else {
			e.SetToast("已更新「" + res.Plugin.Manifest.Name + "」")
		}
	})
}

func (e *EditorState) triggerCheckUpdates() {
	e.pluginUIMu.Lock()
	if e.pluginCheckingUpdates {
		e.pluginUIMu.Unlock()
		return
	}
	e.pluginCheckingUpdates = true
	e.pluginUIMu.Unlock()

	e.app.CheckPluginUpdatesAsync(func(avail int) {
		e.pluginUIMu.Lock()
		e.pluginCheckingUpdates = false
		e.pluginUIMu.Unlock()
		if avail > 0 {
			e.SetToast(fmt.Sprintf("发现 %d 个插件有可用更新", avail))
		} else {
			e.SetToast("已完成插件更新检查")
		}
	})
}

// renderPluginsPage renders Koma's standalone full-bleed Plugins ecosystem workspace
// with Discover (official registry + GitHub community + external source installer) and
// Installed (Liquid Glass Master-Detail with Test Run, inline consent, and safe delete).
func (e *EditorState) renderPluginsPage(c *ui.Context, tk appleTokens) {
	e.ensurePluginMaps()
	mgr := e.app.PluginsManager()
	if mgr == nil {
		return
	}
	allPlugins := mgr.List()
	rtStatus := mgr.JSHostStatus()
	updateCount := mgr.UpdateCount()

	if e.pluginsTab != "discover" && e.pluginsTab != "installed" {
		if len(allPlugins) > 0 {
			e.pluginsTab = "installed"
		} else {
			e.pluginsTab = "discover"
		}
	}

	e.pluginUIMu.Lock()
	pageErr := e.pluginsPageErr
	e.pluginUIMu.Unlock()

	ui.Box(c).Fill().Draw(func(pt *ui.Painter, r ui.Rect) {
		drawAppleMeshWallpaper(pt, r, tk.dark)
	}).Children(func() {
		// Main centered workspace column (clear of top-left & bottom-right capsules)
		ui.Box(c).Fill().Padding(66, 36, 48, 36).Center().Children(func() {
			ui.Column(c).Fill().MaxWidth(1120).Gap(12).Children(func() {
				// 1. Header bar: Title + Segmented Tabs (Discover | Installed) + Runtime + Actions
				e.renderPluginsHeaderBar(c, tk, mgr, len(allPlugins), updateCount, rtStatus)

				// 2. Inline error banner when present
				if pageErr != "" {
					ui.Row(c).Padding(8, 12, 8, 14).Radius(12).AlignItems(ui.Center).Gap(10).
						Background(tk.inks.DangerFill).Children(func() {
						ui.Text(c, pageErr).FontSize(12).FontWeight(500).TextColor(tk.inks.Danger).Grow(1)
						dismiss := ui.Box(c.Key("plug-err-dismiss")).Size(22, 22).Radius(11).Center().
							Role(ui.RoleButton).Label("关闭错误提示").Cursor(ui.CursorPointer).Tooltip("关闭")
						if dismiss.Hovered() {
							dismiss.Background(tk.hoverFill)
						}
						dismiss.Children(func() {
							ui.Icon(c, icons.Close.Idle).Size(12, 12).TextColor(tk.inks.Danger)
						})
						if dismiss.Clicked() {
							e.pluginUIMu.Lock()
							e.pluginsPageErr = ""
							e.pluginUIMu.Unlock()
						}
					})
				}

				// 3. Active tab body
				if e.pluginsTab == "discover" {
					e.renderPluginsDiscoverTab(c, tk, mgr, allPlugins)
				} else {
					e.renderPluginsInstalledTab(c, tk, mgr, allPlugins, updateCount)
				}
			})
		})
	})
}

func (e *EditorState) renderPluginsHeaderBar(
	c *ui.Context,
	tk appleTokens,
	mgr *plugin.Manager,
	installedCount int,
	updateCount int,
	rtStatus plugin.JSHostStatus,
) {
	ui.Row(c).Height(42).AlignItems(ui.Center).Gap(12).Children(func() {
		ui.Text(c, "扩展插件").FontSize(20).FontWeight(700).TextColor(tk.textPrimary)

		// Segmented Liquid Glass tab switcher: 发现 | 已安装
		segWrap := ui.Row(c.Key("plug-main-tabs")).Height(34).Padding(3, 3, 3, 3).Gap(2).Radius(17).AlignItems(ui.Center).
			Material(tk.glass)
		segWrap.Clicked()
		segWrap.Children(func() {
			e.renderPluginMainTabBtn(c, tk, "discover", "发现", 0)
			e.renderPluginMainTabBtn(c, tk, "installed", fmt.Sprintf("已安装 · %d", installedCount), updateCount)
		})

		// Subtle runtime status pill (quiet when healthy, actionable only when needed)
		e.renderCompactRuntimePill(c, tk, rtStatus)

		ui.Box(c).Grow(1)

		// Right floating glass utility capsule
		actions := ui.Row(c.Key("plug-page-actions")).Height(36).Padding(0, 8, 0, 10).Gap(6).Radius(18).AlignItems(ui.Center).
			Material(tk.glass)
		actions.Clicked()
		actions.Children(func() {
			// China mirror toggle (like Magpie's "Mirrors in China")
			e.pluginMirrorBuf = mgr.UseChinaMirror()
			ui.Row(c.Key("plug-mirror-row")).Gap(6).AlignItems(ui.Center).
				Tooltip("优先通过国内镜像 (jsDelivr) 获取插件清单，失败时自动回退 GitHub 官方源").
				Children(func() {
					ui.Text(c, "国内镜像").FontSize(11.5).FontWeight(500).TextColor(tk.textSecondary)
					renderCompactLiquidSwitch(c, tk, "plug-china-mirror", "国内镜像加速", &e.pluginMirrorBuf, func(on bool) {
						_ = mgr.SetUseChinaMirror(on)
						if on {
							e.SetToast("已开启国内镜像加速")
						} else {
							e.SetToast("已切换为 GitHub 官方直连")
						}
						e.app.RefreshPluginMarket(true)
					})
				})

			ui.Box(c).Size(1, 16).Background(tk.hairline)

			if e.pluginsTab == "discover" {
				if e.pluginHeaderActionBtn(c, tk, "plug-act-refresh", icons.Restart, "刷新市场", "重新拉取官方精选与社区开源插件清单") {
					e.app.RefreshPluginMarket(true)
					e.SetToast("正在刷新插件市场…")
				}
			} else {
				if e.pluginHeaderActionBtn(c, tk, "plug-act-reload", icons.Restart, "热重载", "重新扫描本地插件目录") {
					mgr.Reload()
					e.pluginFieldDrafts = nil
					e.SetToast("已重新加载插件列表")
				}
			}
			if e.pluginHeaderActionBtn(c, tk, "plug-act-dir", icons.FolderOpen, "打开目录", "在资源管理器中打开插件安装目录") {
				if err := e.app.OpenPluginDir(); err != nil {
					e.pluginUIMu.Lock()
					e.pluginsPageErr = err.Error()
					e.pluginUIMu.Unlock()
				}
			}
		})
	})
}

func (e *EditorState) renderPluginMainTabBtn(
	c *ui.Context,
	tk appleTokens,
	tabID string,
	label string,
	badgeCount int,
) {
	active := e.pluginsTab == tabID
	btn := ui.Row(c.Key("plug-tab-"+tabID)).
		Height(28).Padding(0, 12, 0, 12).Radius(14).Gap(5).AlignItems(ui.Center).
		Role(ui.RoleButton).Label(label).Cursor(ui.CursorPointer)
	fg := tk.textSecondary
	if active {
		btn.Background(tk.inks.AccentFill).Border(1, tk.inks.AccentBorder)
		fg = tk.inks.Accent
	} else if btn.Hovered() {
		btn.Background(tk.hoverFill)
		fg = tk.textPrimary
	}
	btn.Children(func() {
		ui.Text(c, label).FontSize(12).FontWeight(600).TextColor(fg).SingleLine()
		if badgeCount > 0 {
			ui.Box(c).Height(16).Padding(0, 5, 0, 5).Radius(8).Center().
				Background(tk.inks.Accent).Children(func() {
				ui.Text(c, fmt.Sprintf("+%d", badgeCount)).FontSize(10).FontWeight(700).TextColor(tk.inks.CTAFg)
			})
		}
	})
	if btn.Clicked() {
		e.pluginsTab = tabID
		e.confirmDeletePluginID = ""
		e.pluginConsentPendingID = ""
		if tabID == "discover" {
			e.app.RefreshPluginMarket(false)
		}
	}
}

func (e *EditorState) renderCompactRuntimePill(c *ui.Context, tk appleTokens, st plugin.JSHostStatus) {
	switch {
	case st.Downloading:
		pct := int(math.Round(st.Percent * 100))
		if pct < 0 {
			pct = 0
		}
		if pct > 100 {
			pct = 100
		}
		label := "准备 JS 引擎…"
		if pct > 0 {
			label = fmt.Sprintf("下载 JS 引擎 %d%%", pct)
		}
		ui.Row(c.Key("plug-rt-dl")).Height(26).Padding(0, 8, 0, 10).Radius(13).Gap(6).AlignItems(ui.Center).
			Background(tk.inks.AccentFill).Border(1, tk.inks.AccentBorder).Children(func() {
			ui.Text(c, label).FontSize(11).FontWeight(600).TextColor(tk.inks.Accent)
			cancelBtn := ui.Box(c.Key("plug-rt-cancel")).Padding(2, 5, 2, 5).Radius(6).
				Role(ui.RoleButton).Label("取消下载 JS 引擎").Cursor(ui.CursorPointer).Tooltip("取消下载")
			if cancelBtn.Hovered() {
				cancelBtn.Background(tk.hoverFill)
			}
			cancelBtn.Children(func() {
				ui.Text(c, "取消").FontSize(10.5).FontWeight(600).TextColor(tk.textSecondary)
			})
			if cancelBtn.Clicked() {
				e.app.CancelJSHostDownload()
			}
		})
	case st.Installed && st.UpdateAvailable:
		btn := ui.Row(c.Key("plug-rt-up")).Height(26).Padding(0, 10, 0, 10).Radius(13).Gap(5).AlignItems(ui.Center).
			Background(tk.inks.AccentFill).Border(1, tk.inks.AccentBorder).
			Role(ui.RoleButton).Label("更新 JS 引擎").Cursor(ui.CursorPointer).
			Tooltip("发现新版 koma-js-host v" + st.TargetVersion + "，点击静默更新")
		btn.Children(func() {
			ui.Text(c, "更新引擎 v"+st.TargetVersion).FontSize(11).FontWeight(600).TextColor(tk.inks.Accent)
		})
		if btn.Clicked() {
			e.app.StartJSHostInstallOrUpdate(st.TargetVersion)
		}
	case st.Installed:
		ver := "JS 引擎已就绪"
		if st.Version != "" {
			ver = "JS 引擎 v" + st.Version
		}
		settingsBadge(c, ver, tk.hoverFill, tk.hairline, tk.textSecondary, "koma-js-host ("+st.Arch+") 已就绪，闲置 60 秒自动休眠零占用")
	default:
		settingsBadge(c, "JS 引擎按需下载", tk.hoverFill, tk.hairline, tk.textSecondary, "安装或启用 TS/JS 插件时将自动按需下载轻量级安全沙箱引擎")
	}
}

func (e *EditorState) renderPluginsDiscoverTab(
	c *ui.Context,
	tk appleTokens,
	mgr *plugin.Manager,
	allInstalled []plugin.InstalledPlugin,
) {
	snap := mgr.MarketSnapshot()
	installedMap := make(map[string]plugin.InstalledPlugin, len(allInstalled))
	for _, p := range allInstalled {
		installedMap[p.Manifest.ID] = p
	}

	// Filter bar: search input + slot chips
	ui.Row(c.Key("plug-discover-filter")).Height(34).Gap(8).AlignItems(ui.Center).Children(func() {
		searchInp := ui.TextInput(c.Key("plug-discover-search"), &e.pluginSearchQuery).
			Placeholder("搜索插件名称、功能或标签…").
			Height(32).Grow(1).MaxWidth(380).Padding(0, 12, 0, 12).Radius(10).
			FontSize(12).TextColor(tk.textPrimary)
		styleSettingsFieldSurface(searchInp, tk)

		if strings.TrimSpace(e.pluginSearchQuery) != "" {
			clearBtn := ui.Box(c.Key("plug-discover-clear")).Size(26, 26).Radius(13).Center().
				Role(ui.RoleButton).Label("清空搜索").Cursor(ui.CursorPointer).Tooltip("清空搜索关键词")
			if clearBtn.Hovered() {
				clearBtn.Background(tk.hoverFill)
			}
			clearBtn.Children(func() {
				ui.Icon(c, icons.Close.Idle).Size(12, 12).TextColor(tk.textSecondary)
			})
			if clearBtn.Clicked() {
				e.pluginSearchQuery = ""
			}
		}

		ui.Box(c).Grow(1)

		slotChips := []struct {
			id    string
			label string
		}{
			{"", "全部"},
			{string(plugin.SlotLiveOCRAction), "实况文字"},
			{string(plugin.SlotOverlayAction), "选区动作"},
			{string(plugin.SlotExportTarget), "导出/图床"},
		}
		ui.Row(c).Gap(4).AlignItems(ui.Center).Children(func() {
			for _, sc := range slotChips {
				active := e.pluginSlotFilter == sc.id
				chip := ui.Box(c.Key("plug-slot-chip-"+sc.id)).
					Height(26).Padding(0, 10, 0, 10).Radius(13).Center().
					Role(ui.RoleButton).Label("按槽位筛选 " + sc.label).Cursor(ui.CursorPointer)
				fg := tk.textSecondary
				if active {
					chip.Background(tk.inks.AccentFill).Border(1, tk.inks.AccentBorder)
					fg = tk.inks.Accent
				} else if chip.Hovered() {
					chip.Background(tk.hoverFill)
					fg = tk.textPrimary
				}
				chip.Children(func() {
					ui.Text(c, sc.label).FontSize(11.5).FontWeight(600).TextColor(fg)
				})
				if chip.Clicked() {
					e.pluginSlotFilter = sc.id
				}
			}
		})
	})

	// Scrollable Discover Body
	scrollPanel := ui.Column(c.Key("plug-discover-panel")).Grow(1).Padding(2, 0, 2, 0)
	scrollPanel.Children(func() {
		ui.Scroll(c.Key("plug-discover-scroll")).Grow(1).Children(func() {
			ui.Column(c).Gap(16).Padding(2, 4, 8, 2).Children(func() {
				// 1. Official Curated Section
				officialFiltered := filterMarketListings(snap.Official, e.pluginSearchQuery, e.pluginSlotFilter)
				ui.Column(c).Gap(10).Children(func() {
					ui.Row(c).AlignItems(ui.Center).Gap(8).Children(func() {
						ui.Text(c, "官方精选").FontSize(13).FontWeight(700).TextColor(tk.textPrimary)
						if snap.LoadingOfficial {
							ui.Text(c, "正在同步最新清单…").FontSize(11.5).TextColor(tk.textSecondary)
						} else if snap.OfficialLive {
							settingsBadge(c, "实时同步", tk.hoverFill, tk.hairline, tk.textSecondary, "已从 Kutius/koma-plugins 同步最新官方清单")
						} else if snap.OfficialErr != "" {
							settingsBadge(c, "离线清单", tk.hoverFill, tk.hairline, tk.textSecondary, "暂无法联网同步（"+snap.OfficialErr+"），已展示内置离线索引")
						}
					})
					if len(officialFiltered) == 0 {
						ui.Row(c).Padding(16, 16, 16, 16).Radius(14).Background(tk.hoverFill.Alpha(0.6)).Children(func() {
							ui.Text(c, "没有匹配的官方精选插件").FontSize(12.5).TextColor(tk.textSecondary)
						})
					} else {
						e.renderMarketCardGrid(c, tk, officialFiltered, installedMap)
					}
				})

				// 2. Community GitHub Discovery Section (topic:koma-plugin)
				communityFiltered := filterMarketListings(snap.Community, e.pluginSearchQuery, e.pluginSlotFilter)
				if len(communityFiltered) > 0 || snap.LoadingCommunity || snap.CommunityErr != "" {
					ui.Column(c).Gap(10).Children(func() {
						ui.Row(c).AlignItems(ui.Center).Gap(8).Children(func() {
							ui.Text(c, "社区开源").FontSize(13).FontWeight(700).TextColor(tk.textPrimary)
							ui.Text(c, "GitHub topic:koma-plugin · 第三方仓库请自行核验代码可信度").
								FontSize(11.5).TextColor(tk.textSecondary)
						})
						if snap.LoadingCommunity && len(communityFiltered) == 0 {
							ui.Row(c).Padding(14, 16, 14, 16).Radius(14).Background(tk.hoverFill.Alpha(0.55)).Children(func() {
								ui.Text(c, "正在搜索 GitHub 社区插件…").FontSize(12).TextColor(tk.textSecondary)
							})
						} else if snap.CommunityErr != "" && len(communityFiltered) == 0 {
							ui.Row(c).Padding(12, 16, 12, 16).Radius(14).Background(tk.hoverFill.Alpha(0.55)).Children(func() {
								ui.Text(c, snap.CommunityErr).FontSize(12).TextColor(tk.textSecondary)
							})
						} else if len(communityFiltered) > 0 {
							e.renderMarketCardGrid(c, tk, communityFiltered, installedMap)
						}
					})
				}

				// 3. External Source Installer Card (Magpie "Have one in mind?")
				e.renderExternalInstallCard(c, tk)

				// 4. Quiet Trust Notice & External Developer Docs Footer
				ui.Row(c).Padding(4, 4, 2, 4).AlignItems(ui.Center).Gap(8).Children(func() {
					ui.Icon(c, icons.SmartRedact.Idle).Size(14, 14).TextColor(tk.textSecondary)
					ui.Text(c, "插件代码在本地沙箱中运行，但仍可能读取截图或调用你配置的密钥，请仅安装信任来源。").
						FontSize(11.5).TextColor(tk.textSecondary).Grow(1)
					writeLink := ui.Row(c.Key("plug-write-docs")).Height(26).Padding(0, 10, 0, 10).Radius(13).Gap(4).AlignItems(ui.Center).
						Role(ui.RoleButton).Label("编写插件文档").Cursor(ui.CursorPointer).
						Tooltip("打开 Koma 插件开发文档与 TypeScript SDK (GitHub)")
					if writeLink.Hovered() {
						writeLink.Background(tk.inks.AccentFill)
					}
					writeLink.Children(func() {
						ui.Text(c, "编写插件").FontSize(11.5).FontWeight(600).TextColor(tk.inks.Accent)
						ui.Icon(c, icons.ExternalLink.Idle).Size(12, 12).TextColor(tk.inks.Accent)
					})
					if writeLink.Clicked() {
						e.app.OpenExternalURL(plugin.DefaultPluginsRepoHomepage)
					}
				})
			})
		})
	})
}

func (e *EditorState) renderMarketCardGrid(
	c *ui.Context,
	tk appleTokens,
	listings []plugin.MarketListing,
	installedMap map[string]plugin.InstalledPlugin,
) {
	for i := 0; i < len(listings); i += 2 {
		ui.Row(c).Gap(12).AlignItems(ui.Stretch).Children(func() {
			e.renderMarketCard(c, tk, listings[i], installedMap)
			if i+1 < len(listings) {
				e.renderMarketCard(c, tk, listings[i+1], installedMap)
			} else {
				ui.Box(c).Grow(1)
			}
		})
	}
}

func (e *EditorState) renderMarketCard(
	c *ui.Context,
	tk appleTokens,
	l plugin.MarketListing,
	installedMap map[string]plugin.InstalledPlugin,
) {
	inst, isInstalled := installedMap[l.ID]
	busy := e.pluginBusyLabel(l.ID)
	hasUpdate := isInstalled && inst.Update != nil && inst.Update.Status == "available"

	card := ui.Column(c.Key("plug-mkt-"+l.ID)).Grow(1).Padding(14, 16, 14, 16).Gap(9).Radius(18).
		Material(glasswork.Card(tk.glass.Kind))
	card.Children(func() {
		// Top row: icon + title/version/badge + primary action
		ui.Row(c).Gap(10).AlignItems(ui.Center).Children(func() {
			iconTint := tk.textSecondary
			iconBg := tk.hoverFill
			if isInstalled && inst.Enabled {
				iconTint = tk.inks.Accent
				iconBg = tk.inks.AccentFill
			}
			ui.Box(c).Size(34, 34).Radius(10).Center().Background(iconBg).Children(func() {
				ui.Icon(c, icons.Plugin.For(isInstalled && inst.Enabled)).Size(18, 18).TextColor(iconTint)
			})
			ui.Column(c).Grow(1).Gap(2).Children(func() {
				ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
					ui.Text(c, l.Name).FontSize(14).FontWeight(700).TextColor(tk.textPrimary).SingleLine()
					if l.Version != "" {
						ui.Text(c, "v"+l.Version).FontSize(11).TextColor(tk.textSecondary)
					}
					if l.Official {
						settingsBadge(c, "官方", tk.inks.AccentFill, tk.inks.AccentBorder, tk.inks.Accent, "Kutius/koma-plugins 官方精选插件")
					} else if l.Author != "" {
						settingsBadge(c, "@"+l.Author, tk.hoverFill, tk.hairline, tk.textSecondary, "第三方社区开发者仓库")
					}
				})
				if l.PermissionsHint != "" {
					ui.Text(c, l.PermissionsHint).FontSize(11).TextColor(tk.textSecondary).SingleLine()
				}
			})

			// Right action CTA
			switch {
			case busy != "":
				settingsBadge(c, busy, tk.inks.AccentFill, tk.inks.AccentBorder, tk.inks.Accent, "")
			case hasUpdate:
				if settingsPrimaryBtn(c, tk, "plug-mkt-upd-"+l.ID, "更新", "更新插件 "+l.Name, "更新到最新版本") {
					e.triggerPluginUpdate(inst)
				}
			case isInstalled:
				if settingsSurfaceBtn(c, tk, "plug-mkt-cfg-"+l.ID, "已安装 · 配置", "配置已安装插件 "+l.Name, "前往已安装页配置与测试") {
					e.selectedPluginID = inst.Manifest.ID
					e.pluginsTab = "installed"
				}
			default:
				if settingsPrimaryBtn(c, tk, "plug-mkt-inst-"+l.ID, "安装", "安装插件 "+l.Name, "从 "+l.Repo+" 下载并安装此插件") {
					e.triggerPluginInstall(l.ID, l.InstallSpec(), l.Name)
				}
			}
		})

		// Description
		if l.Summary != "" {
			ui.Text(c, l.Summary).FontSize(12).TextColor(tk.textSecondary).LineHeight(1.45)
		}

		// Bottom row: slot tags + source link
		ui.Row(c).Gap(5).AlignItems(ui.Center).Children(func() {
			for _, s := range l.Slots {
				settingsBadge(c, slotDisplayName(s), tk.hoverFill, tk.hairline, tk.textSecondary, string(s))
			}
			ui.Box(c).Grow(1)
			if l.Stars > 0 {
				ui.Text(c, fmt.Sprintf("★ %d", l.Stars)).FontSize(11).TextColor(tk.textSecondary)
			}
			if l.Homepage != "" {
				srcBtn := ui.Row(c.Key("plug-mkt-src-"+l.ID)).Height(22).Padding(0, 7, 0, 7).Radius(7).Gap(3).AlignItems(ui.Center).
					Role(ui.RoleButton).Label("查看源码 " + l.Name).Cursor(ui.CursorPointer).Tooltip("在浏览器中查看仓库源码")
				if srcBtn.Hovered() {
					srcBtn.Background(tk.hoverFill)
				}
				srcBtn.Children(func() {
					ui.Text(c, "源码").FontSize(11).TextColor(tk.textSecondary)
					ui.Icon(c, icons.ExternalLink.Idle).Size(11, 11).TextColor(tk.textSecondary)
				})
				if srcBtn.Clicked() {
					e.app.OpenExternalURL(l.Homepage)
				}
			}
		})
	})
}

func (e *EditorState) renderExternalInstallCard(c *ui.Context, tk appleTokens) {
	card := ui.Column(c.Key("plug-external-install-card")).Padding(14, 16, 14, 16).Gap(9).Radius(18).
		Material(glasswork.Card(tk.glass.Kind))
	card.Children(func() {
		ui.Row(c).AlignItems(ui.Center).Gap(8).Children(func() {
			ui.Text(c, "从外部源安装").FontSize(13).FontWeight(700).TextColor(tk.textPrimary)
			ui.Text(c, "支持 GitHub 仓库、直链 .zip / .koma.ts 或本地开发目录").
				FontSize(11.5).TextColor(tk.textSecondary)
		})
		busy := e.pluginBusyLabel("manual")
		ui.Row(c.Key("plug-manual-row")).Gap(6).AlignItems(ui.Center).Children(func() {
			inp := ui.TextInput(c.Key("plug-manual-spec"), &e.pluginInstallSpec).
				Placeholder("github:owner/repo、https://... (.zip / .koma.ts) 或本地路径").
				Height(32).Grow(1).Padding(0, 11, 0, 11).Radius(9).
				FontSize(12).TextColor(tk.textPrimary)
			styleSettingsFieldSurface(inp, tk)
			if inp.Submitted() && busy == "" && strings.TrimSpace(e.pluginInstallSpec) != "" {
				e.triggerPluginInstall("manual", e.pluginInstallSpec, e.pluginInstallSpec)
			}

			if settingsSurfaceBtn(c, tk, "plug-pick-folder", "选目录", "选择本地插件目录", "打开系统文件夹选择器导入本地插件") {
				e.app.PickLocalPluginFolderAsync(func(dir string) {
					e.pluginUIMu.Lock()
					e.pluginInstallSpec = dir
					e.pluginUIMu.Unlock()
				})
			}
			if settingsSurfaceBtn(c, tk, "plug-pick-file", "选文件", "选择本地插件文件", "选择本地 .zip 压缩包或 .koma.ts 单文件插件") {
				e.app.PickLocalPluginFileAsync(func(path string) {
					e.pluginUIMu.Lock()
					e.pluginInstallSpec = path
					e.pluginUIMu.Unlock()
				})
			}
			btnLabel := "安装"
			if busy != "" {
				btnLabel = busy
			}
			if settingsPrimaryBtn(c, tk, "plug-manual-go", btnLabel, "从外部源安装插件", "校验并安装指定来源的插件") && busy == "" {
				e.triggerPluginInstall("manual", e.pluginInstallSpec, e.pluginInstallSpec)
			}
		})
	})
}

func (e *EditorState) renderPluginsInstalledTab(
	c *ui.Context,
	tk appleTokens,
	mgr *plugin.Manager,
	allPlugins []plugin.InstalledPlugin,
	updateCount int,
) {
	if len(allPlugins) == 0 {
		e.renderPluginsEmptyState(c, tk)
		return
	}

	// Update-all banner when remote updates are available
	if updateCount > 0 {
		updBusy := e.pluginBusyLabel("*")
		ui.Row(c.Key("plug-update-banner")).Padding(9, 14, 9, 14).Radius(14).Gap(10).AlignItems(ui.Center).
			Background(tk.inks.AccentFill).Border(1, tk.inks.AccentBorder).Children(func() {
			ui.Text(c, fmt.Sprintf("发现 %d 个插件有新版本可用，更新时会自动保留你的配置与加密密钥。", updateCount)).
				FontSize(12).FontWeight(600).TextColor(tk.inks.Accent).Grow(1)
			lbl := fmt.Sprintf("全部更新 (%d)", updateCount)
			if updBusy != "" {
				lbl = updBusy
			}
			if settingsPrimaryBtn(c, tk, "plug-update-all", lbl, "更新全部可用插件", "依次更新所有有新版本的插件") && updBusy == "" {
				e.setPluginBusy("*", "全部更新中…")
				e.app.UpdateAllPluginsAsync(func(updated int, errs []string) {
					e.setPluginBusy("*", "")
					if len(errs) > 0 {
						e.pluginUIMu.Lock()
						e.pluginsPageErr = strings.Join(errs, "；")
						e.pluginUIMu.Unlock()
					}
					if updated > 0 {
						e.SetToast(fmt.Sprintf("已成功更新 %d 个插件", updated))
					}
				})
			}
		})
	}

	var filtered []plugin.InstalledPlugin
	enabledCount := 0
	for _, p := range allPlugins {
		if p.Enabled {
			enabledCount++
		}
		if e.pluginsFilterEnabled && !p.Enabled {
			continue
		}
		filtered = append(filtered, p)
	}

	// Keep selectedPluginID valid
	var selected *plugin.InstalledPlugin
	for i := range filtered {
		if filtered[i].Manifest.ID == e.selectedPluginID {
			selected = &filtered[i]
			break
		}
	}
	if selected == nil && len(filtered) > 0 {
		e.selectedPluginID = filtered[0].Manifest.ID
		selected = &filtered[0]
	}

	// Master-Detail Liquid Glass Split Workspace
	ui.Row(c).Grow(1).Gap(14).AlignItems(ui.Stretch).Children(func() {
		// Left Master Panel
		master := ui.Column(c.Key("plug-master-panel")).Width(296).Padding(12, 10, 10, 10).Gap(8).Radius(20).
			Material(glasswork.Card(tk.glass.Kind))
		master.Children(func() {
			ui.Row(c).Padding(0, 4, 2, 6).AlignItems(ui.Center).Gap(4).Children(func() {
				e.pluginFilterPill(c, tk, "all", fmt.Sprintf("全部 %d", len(allPlugins)), !e.pluginsFilterEnabled)
				e.pluginFilterPill(c, tk, "enabled", fmt.Sprintf("已启用 %d", enabledCount), e.pluginsFilterEnabled)
				ui.Box(c).Grow(1)

				e.pluginUIMu.Lock()
				checking := e.pluginCheckingUpdates
				e.pluginUIMu.Unlock()
				chkLbl := "检查更新"
				if checking {
					chkLbl = "检查中…"
				}
				chkBtn := ui.Box(c.Key("plug-check-updates")).Height(22).Padding(0, 8, 0, 8).Radius(11).Center().
					Role(ui.RoleButton).Label("检查插件更新").Cursor(ui.CursorPointer).
					Tooltip("查询官方清单与 GitHub 仓库检查是否有插件新版本")
				if chkBtn.Hovered() && !checking {
					chkBtn.Background(tk.hoverFill)
				}
				chkBtn.Children(func() {
					ui.Text(c, chkLbl).FontSize(11).FontWeight(600).TextColor(tk.inks.Accent)
				})
				if chkBtn.Clicked() && !checking {
					e.triggerCheckUpdates()
				}
			})

			if len(filtered) == 0 {
				ui.Box(c).Grow(1).Center().Padding(20, 12, 20, 12).Children(func() {
					ui.Text(c, "暂无已启用插件").FontSize(12.5).TextColor(tk.textSecondary)
				})
			} else {
				ui.Scroll(c.Key("plug-master-scroll")).Grow(1).Children(func() {
					ui.Column(c).Gap(5).Padding(0, 2, 4, 2).Children(func() {
						for _, p := range filtered {
							e.renderPluginMasterRow(c, tk, mgr, p, selected != nil && selected.Manifest.ID == p.Manifest.ID)
						}
					})
				})
			}
		})

		// Right Detail Inspector Panel
		detail := ui.Column(c.Key("plug-detail-panel")).Grow(1).Padding(18, 20, 16, 20).Radius(20).
			Material(glasswork.Card(tk.glass.Kind))
		detail.Children(func() {
			if selected == nil {
				ui.Box(c).Grow(1).Center().Children(func() {
					ui.Text(c, "从左侧选择一个插件以查看配置与权限").FontSize(13).TextColor(tk.textSecondary)
				})
				return
			}
			ui.Scroll(c.Key("plug-detail-scroll-"+selected.Manifest.ID)).Grow(1).Children(func() {
				e.renderPluginInspector(c, tk, mgr, *selected)
			})
		})
	})
}

func (e *EditorState) renderPluginsEmptyState(c *ui.Context, tk appleTokens) {
	emptyCard := ui.Column(c.Key("plug-empty-card")).Grow(1).Center().Padding(32, 32, 32, 32).Gap(12).Radius(22).
		Material(glasswork.Card(tk.glass.Kind))
	emptyCard.Children(func() {
		ui.Box(c).Size(52, 52).Radius(16).Center().
			Background(tk.inks.AccentFill).Border(1, tk.inks.AccentBorder).Children(func() {
			ui.Icon(c, icons.Plugin.Active).Size(26, 26).TextColor(tk.inks.Accent)
		})
		ui.Text(c, "还没有安装任何插件").FontSize(16).FontWeight(700).TextColor(tk.textPrimary)
		ui.Text(c, "在「发现」页一键安装官方精选或社区开源插件，也可以直接导入本地插件目录。").
			FontSize(12.5).TextColor(tk.textSecondary)
		ui.Row(c).Gap(10).Margin(6, 0, 0, 0).Children(func() {
			if settingsPrimaryBtn(c, tk, "plug-empty-discover", "浏览发现插件", "浏览官方与社区插件", "切换到发现页浏览可一键安装的插件") {
				e.pluginsTab = "discover"
				e.app.RefreshPluginMarket(false)
			}
			if settingsSurfaceBtn(c, tk, "plug-empty-local", "从本地目录导入", "选择本地插件目录安装", "打开系统目录选择器直接导入本地开发的插件") {
				e.app.PickLocalPluginFolderAsync(func(dir string) {
					e.triggerPluginInstall("manual", dir, dir)
				})
			}
		})
	})
}

func (e *EditorState) renderPluginMasterRow(
	c *ui.Context,
	tk appleTokens,
	mgr *plugin.Manager,
	p plugin.InstalledPlugin,
	isSelected bool,
) {
	row := ui.Row(c.Key("plug-row-"+p.Manifest.ID)).
		Padding(9, 10, 9, 10).Radius(13).Gap(9).AlignItems(ui.Center).
		Role(ui.RoleButton).Label("选择插件 " + p.Manifest.Name).Cursor(ui.CursorPointer)
	if isSelected {
		row.Background(tk.inks.AccentFill).Border(1, tk.inks.AccentBorder)
	} else if row.Hovered() {
		row.Background(tk.hoverFill)
	}

	hasUpdate := p.Update != nil && p.Update.Status == "available"
	missingReq := p.Manifest.MissingRequiredSettings(p.Settings, p.SecretSet)

	row.Children(func() {
		iconTint := tk.textSecondary
		iconBg := tk.hoverFill
		if p.Enabled {
			iconTint = tk.inks.Accent
			iconBg = tk.inks.AccentFill
		}
		ui.Box(c).Size(30, 30).Radius(9).Center().Background(iconBg).Children(func() {
			ui.Icon(c, icons.Plugin.For(p.Enabled)).Size(16, 16).TextColor(iconTint)
		})

		ui.Column(c).Grow(1).Gap(2).Children(func() {
			ui.Row(c).Gap(5).AlignItems(ui.Center).Children(func() {
				ui.Text(c, p.Manifest.Name).FontSize(13).FontWeight(600).TextColor(tk.textPrimary).SingleLine()
				if hasUpdate {
					ui.Box(c).Size(7, 7).Radius(4).Background(tk.inks.Accent)
				} else if len(missingReq) > 0 && p.LoadErr == "" {
					settingsBadge(c, "待配置", tk.hoverFill, tk.hairline, tk.textSecondary, "缺少必填配置："+strings.Join(missingReq, "、"))
				}
			})
			sub := pluginOriginShortLabel(p)
			if p.LoadErr != "" {
				sub = "加载失败"
			} else if hasUpdate && p.Update.LatestVersion != "" {
				sub = "可更新至 v" + p.Update.LatestVersion
			} else if len(p.Manifest.Slots) > 0 {
				sub = sub + " · " + slotDisplayName(p.Manifest.Slots[0])
			}
			subCol := tk.textSecondary
			if p.LoadErr != "" {
				subCol = tk.inks.Danger
			} else if hasUpdate {
				subCol = tk.inks.Accent
			}
			ui.Text(c, sub).FontSize(11).TextColor(subCol).SingleLine()
		})

		if p.LoadErr == "" {
			swPtr := e.pluginTogglePtr(p.Manifest.ID, p.Enabled)
			renderCompactLiquidSwitch(c, tk, "plug-sw-"+p.Manifest.ID, "启用 "+p.Manifest.Name, swPtr, func(on bool) {
				e.handlePluginToggle(mgr, p, on)
			})
		}
	})

	if row.Clicked() {
		e.selectedPluginID = p.Manifest.ID
		e.confirmDeletePluginID = ""
		if e.pluginConsentPendingID != p.Manifest.ID {
			e.pluginConsentPendingID = ""
		}
	}
}

func (e *EditorState) handlePluginToggle(mgr *plugin.Manager, p plugin.InstalledPlugin, on bool) {
	if on && p.NeedsPermissionConsent() && p.Manifest.HasSensitivePermissions() {
		// Magpie-style inline confirmation before approving sensitive permissions.
		e.selectedPluginID = p.Manifest.ID
		e.pluginConsentPendingID = p.Manifest.ID
		return
	}
	if err := mgr.SetEnabled(p.Manifest.ID, on); err != nil {
		e.pluginUIMu.Lock()
		e.pluginsPageErr = err.Error()
		e.pluginUIMu.Unlock()
		return
	}
	e.pluginConsentPendingID = ""
	e.pluginUIMu.Lock()
	e.pluginsPageErr = ""
	e.pluginUIMu.Unlock()
	if on {
		if p.Manifest.Runtime == plugin.RuntimeJS && !mgr.JSHostStatus().Installed && !mgr.JSHostStatus().Downloading {
			e.app.StartJSHostInstallOrUpdate(e.app.AppVersion())
			e.SetToast("已启用「" + p.Manifest.Name + "」，正在后台按需准备 JS 引擎…")
		} else {
			e.SetToast("已启用「" + p.Manifest.Name + "」")
		}
	} else {
		e.SetToast("已停用「" + p.Manifest.Name + "」")
	}
}

func (e *EditorState) renderPluginInspector(
	c *ui.Context,
	tk appleTokens,
	mgr *plugin.Manager,
	p plugin.InstalledPlugin,
) {
	confirmDel := e.confirmDeletePluginID == p.Manifest.ID
	busy := e.pluginBusyLabel(p.Manifest.ID)
	hasUpdate := p.Update != nil && p.Update.Status == "available"

	e.pluginUIMu.Lock()
	testingThis := e.pluginTestRunningID == p.Manifest.ID
	e.pluginUIMu.Unlock()
	activeID, _, activeStarted, isActiveRun := e.app.ActivePluginRun()
	runningThis := testingThis || (isActiveRun && activeID == p.Manifest.ID)
	testMsg, testIsErr := e.pluginTestResult(p.Manifest.ID)

	ui.Column(c).Gap(15).Padding(0, 2, 12, 0).Children(func() {
		// 1. Header: Name + Metadata + Actions (Test Run / Update / Two-Step Delete)
		ui.Row(c).AlignItems(ui.Start).Gap(12).Children(func() {
			ui.Column(c).Grow(1).Gap(6).Children(func() {
				ui.Row(c).Gap(7).AlignItems(ui.Center).Children(func() {
					ui.Text(c, p.Manifest.Name).FontSize(18).FontWeight(700).TextColor(tk.textPrimary)
					if p.Manifest.Version != "" {
						settingsBadge(c, "v"+p.Manifest.Version, tk.hoverFill, tk.hairline, tk.textSecondary, "插件版本")
					}
					settingsBadge(c, pluginOriginBadgeLabel(p), tk.hoverFill, tk.hairline, tk.textSecondary, p.Dir)
				})
				if p.Manifest.Description != "" {
					ui.Text(c, p.Manifest.Description).FontSize(12.5).TextColor(tk.textSecondary).LineHeight(1.45)
				}
				ui.Row(c).Gap(5).AlignItems(ui.Center).Children(func() {
					for _, s := range p.Manifest.Slots {
						settingsBadge(c, slotDisplayName(s), tk.inks.AccentFill, tk.inks.AccentBorder, tk.inks.Accent, "扩展槽位: "+string(s))
					}
					if p.Stats.Calls > 0 {
						ui.Text(c, fmt.Sprintf("已运行 %d 次 · 平均 %d ms", p.Stats.Calls, p.Stats.AvgMS())).
							FontSize(11).TextColor(tk.textSecondary)
					}
				})
			})

			// Right action buttons
			if confirmDel {
				ui.Row(c.Key("plug-del-confirm-row-"+p.Manifest.ID)).Gap(6).AlignItems(ui.Center).Children(func() {
					if settingsSurfaceBtn(c, tk, "plug-del-cancel-"+p.Manifest.ID, "取消", "取消删除", "保留此插件") {
						e.confirmDeletePluginID = ""
					}
					delYes := ui.Row(c.Key("plug-del-yes-"+p.Manifest.ID)).
						Height(28).Padding(0, 12, 0, 12).Radius(9).Gap(5).AlignItems(ui.Center).
						Background(tk.inks.Danger).
						Role(ui.RoleButton).Label("确认删除 " + p.Manifest.Name).
						Cursor(ui.CursorPointer).Tooltip("永久删除插件文件及其配置与密钥")
					delYes.Children(func() {
						ui.Icon(c, icons.Trash.Active).Size(13, 13).TextColor(tk.inks.CTAFg)
						ui.Text(c, "确认删除").FontSize(12).FontWeight(600).TextColor(tk.inks.CTAFg)
					})
					if delYes.Clicked() {
						e.confirmDeletePluginID = ""
						if err := mgr.DeletePlugin(p.Manifest.ID); err != nil {
							e.pluginUIMu.Lock()
							e.pluginsPageErr = err.Error()
							e.pluginUIMu.Unlock()
						} else {
							e.pluginUIMu.Lock()
							e.pluginsPageErr = ""
							e.pluginUIMu.Unlock()
							e.selectedPluginID = ""
							e.pluginFieldDrafts = nil
							e.SetToast("已彻底删除插件「" + p.Manifest.Name + "」")
						}
					}
				})
			} else {
				ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
					// Update button if newer version is known
					if hasUpdate {
						lbl := "更新"
						if busy != "" {
							lbl = busy
						}
						if settingsPrimaryBtn(c, tk, "plug-upd-"+p.Manifest.ID, lbl, "更新插件 "+p.Manifest.Name, "更新至最新版本并保留配置与密钥") && busy == "" {
							e.triggerPluginUpdate(p)
						}
					}

					// Test Run button (100x UX: verify API key, endpoint & script immediately)
					if p.LoadErr == "" {
						testLbl := "测试"
						if runningThis {
							testLbl = "运行中…"
						}
						testBtn := ui.Row(c.Key("plug-test-"+p.Manifest.ID)).
							Height(28).Padding(0, 10, 0, 10).Radius(9).Gap(4).AlignItems(ui.Center).
							Border(1, tk.hairline).
							Role(ui.RoleButton).Label("测试运行 " + p.Manifest.Name).
							Cursor(ui.CursorPointer).Tooltip("使用示例文本/截图立刻测试运行此插件，验证参数与网络是否畅通")
						fg := tk.textPrimary
						if runningThis {
							testBtn.Background(tk.inks.AccentFill).Border(1, tk.inks.AccentBorder)
							fg = tk.inks.Accent
						} else if testBtn.Hovered() {
							testBtn.Background(tk.hoverFill)
						}
						testBtn.Children(func() {
							ui.Icon(c, icons.Play.For(runningThis)).Size(12, 12).TextColor(fg)
							ui.Text(c, testLbl).FontSize(12).FontWeight(600).TextColor(fg)
						})
						if testBtn.Clicked() && !runningThis {
							e.pluginUIMu.Lock()
							e.pluginTestRunningID = p.Manifest.ID
							e.pluginUIMu.Unlock()
							e.setPluginTestResult(p.Manifest.ID, "", false)
							e.app.TestRunPluginAsync(p, func(summary string, err error) {
								e.pluginUIMu.Lock()
								if e.pluginTestRunningID == p.Manifest.ID {
									e.pluginTestRunningID = ""
								}
								e.pluginUIMu.Unlock()
								if err != nil {
									e.setPluginTestResult(p.Manifest.ID, err.Error(), true)
								} else {
									e.setPluginTestResult(p.Manifest.ID, summary, false)
								}
							})
						}
					}

					// Two-step Delete trigger
					delBtn := ui.Row(c.Key("plug-del-arm-"+p.Manifest.ID)).
						Height(28).Padding(0, 10, 0, 10).Radius(9).Gap(4).AlignItems(ui.Center).
						Border(1, tk.hairline).
						Role(ui.RoleButton).Label("删除插件 " + p.Manifest.Name).
						Cursor(ui.CursorPointer).Tooltip("删除该插件及其本地文件")
					fg := tk.textSecondary
					if delBtn.Hovered() {
						delBtn.Background(tk.inks.DangerFill).Border(1, tk.inks.Danger.Alpha(0.35))
						fg = tk.inks.Danger
					}
					delBtn.Children(func() {
						ui.Icon(c, icons.Trash.For(delBtn.Hovered())).Size(13, 13).TextColor(fg)
						ui.Text(c, "删除").FontSize(12).FontWeight(500).TextColor(fg)
					})
					if delBtn.Clicked() {
						e.confirmDeletePluginID = p.Manifest.ID
					}
				})
			}
		})

		// 1b. Inline Permission Consent Card (when enabling a plugin with unapproved or expanded permissions)
		if e.pluginConsentPendingID == p.Manifest.ID || (p.NeedsPermissionConsent() && p.ApprovedPermHash != "") {
			title := "启用前请确认插件权限"
			if p.ApprovedPermHash != "" {
				title = "插件权限已扩展，请重新确认"
			}
			ui.Column(c.Key("plug-consent-"+p.Manifest.ID)).Padding(12, 14, 12, 14).Radius(14).Gap(8).
				Background(tk.inks.AccentFill).Border(1, tk.inks.AccentBorder).Children(func() {
				ui.Text(c, title).FontSize(12.5).FontWeight(700).TextColor(tk.inks.Accent)
				ui.Text(c, "申请能力："+p.Manifest.Permissions.Summary()).FontSize(12).TextColor(tk.textPrimary)
				ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
					if settingsPrimaryBtn(c, tk, "plug-consent-ok-"+p.Manifest.ID, "确认并启用", "确认权限并启用 "+p.Manifest.Name, "批准以上权限并立即启用插件") {
						if err := mgr.SetEnabled(p.Manifest.ID, true); err != nil {
							e.pluginUIMu.Lock()
							e.pluginsPageErr = err.Error()
							e.pluginUIMu.Unlock()
						} else {
							e.pluginConsentPendingID = ""
							if p.Manifest.Runtime == plugin.RuntimeJS && !mgr.JSHostStatus().Installed && !mgr.JSHostStatus().Downloading {
								e.app.StartJSHostInstallOrUpdate(e.app.AppVersion())
								e.SetToast("已启用「" + p.Manifest.Name + "」，正在准备 JS 引擎…")
							} else {
								e.SetToast("已批准权限并启用「" + p.Manifest.Name + "」")
							}
						}
					}
					if settingsSurfaceBtn(c, tk, "plug-consent-no-"+p.Manifest.ID, "暂不启用", "取消启用", "保持停用状态") {
						e.pluginConsentPendingID = ""
					}
				})
			})
		}

		// 1b-live. Live AI/plugin execution progress banner with elapsed timer & Cancel button
		if runningThis {
			elapsed := time.Since(activeStarted)
			if activeStarted.IsZero() || elapsed < 0 {
				elapsed = 0
			}
			reduceMotion := c.Preferences().ReduceMotion
			ui.Column(c.Key("plug-run-live-"+p.Manifest.ID)).
				Padding(10, 12, 8, 14).Radius(13).Gap(7).
				Background(tk.inks.AccentFill).Border(1, tk.inks.AccentBorder).
				Children(func() {
					ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
						drawOpticalSpinnerDot(c, tk.inks.Accent, elapsed, reduceMotion)
						ui.Text(c, fmt.Sprintf("正在等待「%s」响应… %.1fs", p.Manifest.Name, elapsed.Seconds())).
							FontSize(12).FontWeight(600).TextColor(tk.inks.Accent).Grow(1).SingleLine()
						if settingsSurfaceBtn(c, tk, "plug-run-cancel-"+p.Manifest.ID, "取消", "取消等待 "+p.Manifest.Name, "立即中止当前请求") {
							e.app.CancelActivePluginRun()
						}
					})
					// Quiet sweeping optical progress hairline
					ui.Box(c).Height(2.5).Radius(1.5).Draw(func(pt *ui.Painter, r ui.Rect) {
						pt.Fill(r, tk.inks.Accent.Alpha(0.16), 1.5)
						if reduceMotion {
							pt.Fill(ui.Rect{X: r.X, Y: r.Y, W: r.W * 0.45, H: r.H}, tk.inks.Accent.Alpha(0.75), 1.5)
							return
						}
						pos := float32(math.Mod(elapsed.Seconds()*0.65, 1.32)) - 0.32
						segW := r.W * 0.32
						x0 := max(r.X, r.X+pos*r.W)
						x1 := min(r.X+r.W, r.X+pos*r.W+segW)
						if x1 > x0 {
							pt.Fill(ui.Rect{X: x0, Y: r.Y, W: x1 - x0, H: r.H}, tk.inks.Accent, 1.5)
						}
					})
				})
			if reduceMotion {
				c.After(500 * time.Millisecond)
			} else {
				c.After(100 * time.Millisecond)
			}
		}

		// 1c. Test run feedback banner
		if testMsg != "" {
			bg := tk.inks.AccentFill
			border := tk.inks.AccentBorder
			fg := tk.inks.Accent
			if testIsErr {
				bg = tk.inks.DangerFill
				border = tk.inks.Danger.Alpha(0.35)
				fg = tk.inks.Danger
			}
			ui.Row(c.Key("plug-test-res-"+p.Manifest.ID)).Padding(8, 12, 8, 12).Radius(12).Gap(8).AlignItems(ui.Center).
				Background(bg).Border(1, border).Children(func() {
				ui.Text(c, testMsg).FontSize(12).FontWeight(600).TextColor(fg).Grow(1)
				cls := ui.Box(c.Key("plug-test-cls-"+p.Manifest.ID)).Size(20, 20).Radius(10).Center().
					Role(ui.RoleButton).Label("关闭测试结果").Cursor(ui.CursorPointer)
				cls.Children(func() {
					ui.Icon(c, icons.Close.Idle).Size(11, 11).TextColor(fg)
				})
				if cls.Clicked() {
					e.setPluginTestResult(p.Manifest.ID, "", false)
				}
			})
		}

		if p.LoadErr != "" {
			ui.Row(c).Padding(8, 12, 8, 12).Radius(12).Background(tk.inks.DangerFill).Children(func() {
				ui.Text(c, "加载失败: "+p.LoadErr).FontSize(12).FontWeight(600).TextColor(tk.inks.Danger)
			})
		} else if p.Stats.LastError != "" && testMsg == "" {
			ui.Row(c).Padding(8, 12, 8, 12).Radius(12).Background(tk.inks.DangerFill).Children(func() {
				ui.Text(c, "上次运行错误: "+p.Stats.LastError).FontSize(12).FontWeight(600).TextColor(tk.inks.Danger)
			})
		}

		// 2. Schema-Driven Native Settings Form
		if len(p.Manifest.Settings) > 0 {
			ui.Column(c).Gap(7).Children(func() {
				settingsSectionTitle(c, tk, "参数配置")
				settingsGroupCard(c, tk, func() {
					ui.Column(c).Padding(12, 16, 12, 16).Gap(12).Children(func() {
						for i, f := range p.Manifest.Settings {
							if i > 0 {
								ui.Box(c).Height(1).Background(tk.hairline)
							}
							e.renderPluginSettingField(c, tk, mgr, p, f)
						}
					})
				})
			})
		}

		// 3. Two-Layer Network Allow-List & Capability Overview
		ui.Column(c).Gap(7).Children(func() {
			settingsSectionTitle(c, tk, "权限与网络白名单")
			settingsGroupCard(c, tk, func() {
				ui.Column(c).Padding(12, 16, 14, 16).Gap(10).Children(func() {
					grants := p.EffectiveNetworkHosts()
					if len(grants) == 0 {
						ui.Text(c, "当前无网络访问权限（纯离线本地沙箱运行）").FontSize(12).TextColor(tk.textSecondary)
					} else {
						ui.Column(c).Gap(6).Children(func() {
							ui.Text(c, "已放行域名（未列出的域名一律由沙箱硬拦截）").FontSize(11.5).FontWeight(600).TextColor(tk.textSecondary)
							for _, g := range grants {
								e.renderNetworkGrantRow(c, tk, p.Manifest.ID, g)
							}
						})
					}

					var caps []string
					if len(p.Manifest.Permissions.Clipboard) > 0 {
						caps = append(caps, "剪贴板("+strings.Join(p.Manifest.Permissions.Clipboard, "/")+")")
					}
					if len(p.Manifest.Permissions.Secrets) > 0 {
						caps = append(caps, fmt.Sprintf("DPAPI 加密密钥 (%d 项)", len(p.Manifest.Permissions.Secrets)))
					}
					if p.Manifest.Permissions.FSRead {
						caps = append(caps, "只读插件目录")
					}
					if len(caps) > 0 {
						ui.Box(c).Height(1).Background(tk.hairline)
						ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
							ui.Text(c, "其他权限").FontSize(11.5).TextColor(tk.textSecondary)
							for _, capText := range caps {
								settingsBadge(c, capText, tk.hoverFill, tk.hairline, tk.textSecondary, "")
							}
						})
					}
				})
			})
		})

		// 4. Honest Provenance & Update Status Footer
		ui.Row(c).Padding(2, 2, 0, 2).Gap(8).AlignItems(ui.Center).Children(func() {
			statusText := "ID: " + p.Manifest.ID
			if p.Update != nil {
				switch p.Update.Status {
				case "up_to_date":
					statusText += " · 已是最新版本"
				case "available":
					if p.Update.LatestVersion != "" {
						statusText += " · 新版本 v" + p.Update.LatestVersion + " 可用"
					} else if p.Update.LatestCommit != "" {
						statusText += " · 远端有新提交 (" + p.Update.LatestCommit + ")"
					}
				case "unknown":
					statusText += " · 无法检查更新（" + p.Update.Error + "）"
				}
			}
			ui.Text(c, statusText).FontSize(11).TextColor(tk.textSecondary).Grow(1).SingleLine()
			if p.Origin != nil && p.Origin.Homepage != "" {
				hp := ui.Row(c.Key("plug-hp-"+p.Manifest.ID)).Height(22).Padding(0, 8, 0, 8).Radius(7).Gap(4).AlignItems(ui.Center).
					Role(ui.RoleButton).Label("打开插件主页").Cursor(ui.CursorPointer)
				if hp.Hovered() {
					hp.Background(tk.hoverFill)
				}
				hp.Children(func() {
					ui.Text(c, "查看仓库").FontSize(11).TextColor(tk.inks.Accent)
					ui.Icon(c, icons.ExternalLink.Idle).Size(11, 11).TextColor(tk.inks.Accent)
				})
				if hp.Clicked() {
					e.app.OpenExternalURL(p.Origin.Homepage)
				}
			}
		})
	})
}

func (e *EditorState) renderNetworkGrantRow(
	c *ui.Context,
	tk appleTokens,
	pluginID string,
	g plugin.NetworkHostGrant,
) {
	ui.Row(c.Key("plug-grant-"+pluginID+"-"+g.Host)).
		Height(26).Padding(0, 8, 0, 10).Gap(8).Radius(8).
		Background(tk.hoverFill.Alpha(0.75)).AlignItems(ui.Center).Children(func() {
		ui.Text(c, g.Host).FontSize(12).FontWeight(600).TextColor(tk.textPrimary).Grow(1).SingleLine()
		switch {
		case strings.HasPrefix(g.Source, "setting:"):
			fieldTitle := strings.TrimPrefix(g.Source, "setting:")
			settingsBadge(c, "来自「"+fieldTitle+"」", tk.inks.AccentFill, tk.inks.AccentBorder, tk.inks.Accent, "根据你填写的接口地址自动派生，修改地址后会同步更新")
		default:
			settingsBadge(c, "清单声明", tk.hoverFill, tk.hairline, tk.textSecondary, "来自插件 manifest.json")
		}
	})
}

func (e *EditorState) renderPluginSettingField(
	c *ui.Context,
	tk appleTokens,
	mgr *plugin.Manager,
	p plugin.InstalledPlugin,
	f plugin.SettingField,
) {
	keyPrefix := fmt.Sprintf("plug-%s-%s", p.Manifest.ID, f.Key)
	switch f.Type {
	case plugin.SettingBool:
		cur, _ := p.Settings[f.Key].(bool)
		ptr := e.pluginBoolDraftPtr(p.Manifest.ID, f.Key, cur)
		ui.Row(c.Key(keyPrefix)).Height(28).AlignItems(ui.Center).Children(func() {
			ui.Text(c, f.Title).FontSize(12.5).FontWeight(500).TextColor(tk.textPrimary).Grow(1)
			renderCompactLiquidSwitch(c, tk, keyPrefix+"-sw", f.Title, ptr, func(on bool) {
				if err := mgr.SetSetting(p.Manifest.ID, f.Key, on); err != nil {
					e.pluginUIMu.Lock()
					e.pluginsPageErr = err.Error()
					e.pluginUIMu.Unlock()
				} else {
					e.pluginUIMu.Lock()
					e.pluginsPageErr = ""
					e.pluginUIMu.Unlock()
				}
			})
		})

	case plugin.SettingSelect:
		cur := fmt.Sprint(p.Settings[f.Key])
		ui.Row(c.Key(keyPrefix)).AlignItems(ui.Center).Gap(8).Children(func() {
			ui.Text(c, f.Title).FontSize(12.5).FontWeight(500).TextColor(tk.textPrimary).Grow(1)
			ui.Row(c).Gap(5).Children(func() {
				for _, opt := range f.Options {
					selected := cur == opt
					btn := ui.Box(c.Key(keyPrefix+"-opt-"+opt)).
						Height(26).Padding(0, 10, 0, 10).Radius(13).Center().
						Role(ui.RoleButton).Label(f.Title + " " + opt).Cursor(ui.CursorPointer)
					fg := tk.textSecondary
					if selected {
						btn.Background(tk.inks.AccentFill).Border(1, tk.inks.AccentBorder)
						fg = tk.inks.Accent
					} else {
						btn.Border(1, tk.hairline)
						if btn.Hovered() {
							btn.Background(tk.hoverFill)
							fg = tk.textPrimary
						}
					}
					btn.Children(func() {
						ui.Text(c, opt).FontSize(11.5).FontWeight(600).TextColor(fg)
					})
					if btn.Clicked() && !selected {
						if err := mgr.SetSetting(p.Manifest.ID, f.Key, opt); err != nil {
							e.pluginUIMu.Lock()
							e.pluginsPageErr = err.Error()
							e.pluginUIMu.Unlock()
						} else {
							e.pluginUIMu.Lock()
							e.pluginsPageErr = ""
							e.pluginUIMu.Unlock()
						}
					}
				}
			})
		})

	case plugin.SettingSecret:
		hasSecret := p.SecretSet[f.Key]
		draft := e.pluginFieldDraftPtr(p.Manifest.ID, f.Key, "")
		ph := f.Placeholder
		if hasSecret {
			ph = "已通过 Windows DPAPI 加密保存（留空不变，输入新值可覆盖）"
		} else if ph == "" {
			ph = "输入后点击保存（Windows DPAPI 加密存储）"
		}
		ui.Column(c.Key(keyPrefix)).Gap(5).Children(func() {
			ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
				ui.Text(c, f.Title).FontSize(12.5).FontWeight(500).TextColor(tk.textPrimary)
				if hasSecret {
					settingsBadge(c, "已加密存储", tk.inks.AccentFill, tk.inks.AccentBorder, tk.inks.Accent, "由当前 Windows 用户 DPAPI 加密保护")
				}
			})
			ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
				inp := ui.TextInput(c.Key(keyPrefix+"-in"), draft).
					Password().Placeholder(ph).
					Height(30).Grow(1).Padding(0, 10, 0, 10).Radius(8).
					FontSize(12).TextColor(tk.textPrimary)
				styleSettingsFieldSurface(inp, tk)
				saveSecret := func() {
					if err := mgr.SetSecret(p.Manifest.ID, f.Key, *draft); err != nil {
						e.pluginUIMu.Lock()
						e.pluginsPageErr = err.Error()
						e.pluginUIMu.Unlock()
					} else {
						*draft = ""
						e.pluginUIMu.Lock()
						e.pluginsPageErr = ""
						e.pluginUIMu.Unlock()
						e.SetToast("已加密保存 " + f.Title)
					}
				}
				if inp.Submitted() && strings.TrimSpace(*draft) != "" {
					saveSecret()
				}
				if strings.TrimSpace(*draft) != "" {
					if settingsPrimaryBtn(c, tk, keyPrefix+"-save", "保存", "保存 "+f.Title, "按 Enter 或点击以 Windows DPAPI 加密保存") {
						saveSecret()
					}
				} else if settingsSurfaceBtn(c, tk, keyPrefix+"-save", "保存", "保存 "+f.Title, "使用 Windows DPAPI 加密保存") {
					saveSecret()
				}
				if hasSecret {
					if settingsSurfaceBtn(c, tk, keyPrefix+"-clr", "清除", "清除 "+f.Title, "删除本地保存的密钥") {
						if err := mgr.SetSecret(p.Manifest.ID, f.Key, ""); err != nil {
							e.pluginUIMu.Lock()
							e.pluginsPageErr = err.Error()
							e.pluginUIMu.Unlock()
						} else {
							e.SetToast("已清除 " + f.Title)
						}
					}
				}
			})
		})

	default:
		cur := ""
		if v, ok := p.Settings[f.Key]; ok && v != nil {
			cur = fmt.Sprint(v)
		}
		draft := e.pluginFieldDraftPtr(p.Manifest.ID, f.Key, cur)
		dirty := strings.TrimSpace(*draft) != strings.TrimSpace(cur)
		ph := f.Placeholder
		if ph == "" {
			ph = f.Title
		}
		ui.Column(c.Key(keyPrefix)).Gap(5).Children(func() {
			ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
				ui.Text(c, f.Title).FontSize(12.5).FontWeight(500).TextColor(tk.textPrimary)
				if f.GrantsNetworkHost {
					settingsBadge(c, "自动放行此域名", tk.inks.AccentFill, tk.inks.AccentBorder, tk.inks.Accent, "保存自定义 API/上传地址后，沙箱将自动且仅放行该地址的精确域名")
				}
			})
			ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
				inp := ui.TextInput(c.Key(keyPrefix+"-in"), draft).
					Placeholder(ph).
					Height(30).Grow(1).Padding(0, 10, 0, 10).Radius(8).
					FontSize(12).TextColor(tk.textPrimary)
				styleSettingsFieldSurface(inp, tk)
				saveField := func(showToast bool) {
					if err := mgr.SetSetting(p.Manifest.ID, f.Key, *draft); err != nil {
						e.pluginUIMu.Lock()
						e.pluginsPageErr = err.Error()
						e.pluginUIMu.Unlock()
						return
					}
					e.pluginUIMu.Lock()
					e.pluginsPageErr = ""
					e.pluginUIMu.Unlock()
					if !showToast {
						return
					}
					if f.GrantsNetworkHost {
						if host := plugin.ExtractURLHost(*draft); host != "" {
							e.SetToast("已保存并自动放行域名 " + host)
							return
						}
					}
					e.SetToast("已保存 " + f.Title)
				}
				// Zero-friction UX: save automatically on Enter or blur when modified.
				if inp.Submitted() {
					saveField(true)
				} else if dirty && inp.FocusLeft() {
					saveField(false)
				}
				if dirty {
					if settingsPrimaryBtn(c, tk, keyPrefix+"-save", "保存", "保存 "+f.Title, "按 Enter、失焦或点击保存更改") {
						saveField(true)
					}
				} else if settingsSurfaceBtn(c, tk, keyPrefix+"-save", "保存", "保存 "+f.Title, "保存此配置项") {
					saveField(true)
				}
			})
		})
	}
}

func (e *EditorState) pluginHeaderActionBtn(
	c *ui.Context,
	tk appleTokens,
	key string,
	ic icons.IconPair,
	label string,
	tip string,
) bool {
	btn := ui.Row(c.Key(key)).Height(28).Padding(0, 9, 0, 8).Radius(14).Gap(5).AlignItems(ui.Center).
		Role(ui.RoleButton).Label(label).Cursor(ui.CursorPointer).Tooltip(tip)
	fg := tk.textSecondary
	if btn.Hovered() {
		btn.Background(tk.hoverFill)
		fg = tk.textPrimary
	}
	btn.Children(func() {
		ui.Icon(c, ic.For(btn.Hovered())).Size(14, 14).TextColor(fg)
		ui.Text(c, label).FontSize(12).FontWeight(500).TextColor(fg).SingleLine()
	})
	return btn.Clicked()
}

func (e *EditorState) pluginFilterPill(
	c *ui.Context,
	tk appleTokens,
	key string,
	label string,
	active bool,
) {
	pill := ui.Box(c.Key("plug-flt-"+key)).Height(22).Padding(0, 8, 0, 8).Radius(11).Center().
		Role(ui.RoleButton).Label("筛选 " + label).Cursor(ui.CursorPointer)
	fg := tk.textSecondary
	if active {
		pill.Background(tk.inks.AccentFill).Border(1, tk.inks.AccentBorder)
		fg = tk.inks.Accent
	} else if pill.Hovered() {
		pill.Background(tk.hoverFill)
		fg = tk.textPrimary
	}
	pill.Children(func() {
		ui.Text(c, label).FontSize(11).FontWeight(600).TextColor(fg)
	})
	if pill.Clicked() {
		e.pluginsFilterEnabled = (key == "enabled")
	}
}

func renderCompactLiquidSwitch(
	c *ui.Context,
	tk appleTokens,
	key string,
	label string,
	on *bool,
	onChange func(bool),
) {
	sw := ui.SwitchBase(c.Key(key), on).
		Size(36, 20).Radius(10).Shrink(0).
		Label(label).Cursor(ui.CursorPointer)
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
	sw.Draw(func(pt *ui.Painter, r ui.Rect) {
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
	if sw.Changed() && onChange != nil {
		onChange(*on)
	}
}

func settingsPrimaryBtn(c *ui.Context, tk appleTokens, key, text, label, tip string) bool {
	btn := ui.Row(c.Key(key)).
		Height(26).Padding(0, 11, 0, 11).Radius(8).AlignItems(ui.Center).Shrink(0).
		Background(tk.inks.CTABg).
		Role(ui.RoleButton).Label(label).
		Cursor(ui.CursorPointer).Tooltip(tip)
	btn.Transition(ui.ElementTransition{Colors: true, Animation: &glasswork.AnimColorFade})
	glasswork.ApplyLiquidButton(btn, glasswork.CompactButtonOpts())
	btn.Children(func() {
		ui.Text(c, text).FontSize(11.5).FontWeight(600).TextColor(tk.inks.CTAFg).SingleLine()
	})
	return btn.Clicked()
}

func filterMarketListings(in []plugin.MarketListing, query, slotFilter string) []plugin.MarketListing {
	q := strings.ToLower(strings.TrimSpace(query))
	var out []plugin.MarketListing
	for _, l := range in {
		if slotFilter != "" {
			matchedSlot := false
			for _, s := range l.Slots {
				if string(s) == slotFilter {
					matchedSlot = true
					break
				}
			}
			if !matchedSlot {
				continue
			}
		}
		if q != "" {
			hay := strings.ToLower(l.ID + " " + l.Name + " " + l.Summary + " " + l.Author + " " + strings.Join(l.Tags, " "))
			if !strings.Contains(hay, q) {
				continue
			}
		}
		out = append(out, l)
	}
	return out
}

func pluginOriginShortLabel(p plugin.InstalledPlugin) string {
	if p.Origin != nil {
		switch p.Origin.Kind {
		case "registry":
			return "官方插件"
		case "github":
			if sc := p.Origin.ShortCommit(); sc != "" {
				return "GitHub @" + sc
			}
			return "GitHub"
		case "url":
			return "直链安装"
		case "local":
			return "本地导入"
		}
	}
	if p.Source == "portable" {
		return "便携目录"
	}
	return "本地目录"
}

func pluginOriginBadgeLabel(p plugin.InstalledPlugin) string {
	if p.Origin != nil {
		switch p.Origin.Kind {
		case "registry":
			if sc := p.Origin.ShortCommit(); sc != "" {
				return "官方 · " + sc
			}
			return "官方精选"
		case "github":
			if sc := p.Origin.ShortCommit(); sc != "" {
				return p.Origin.Repo + " @" + sc
			}
			return p.Origin.Repo
		case "url":
			return "直链下载"
		case "local":
			return "本地导入"
		}
	}
	if p.Source == "portable" {
		return "便携目录"
	}
	return "用户目录"
}

func slotDisplayName(s plugin.Slot) string {
	switch s {
	case plugin.SlotOverlayAction:
		return "选区动作"
	case plugin.SlotLiveOCRAction:
		return "实况文字"
	case plugin.SlotExportTarget:
		return "导出/图床"
	case plugin.SlotImageProcessor:
		return "图像处理"
	case plugin.SlotRedactDetector:
		return "隐私打码"
	case plugin.SlotCaptureMode:
		return "捕获模式"
	default:
		return string(s)
	}
}
