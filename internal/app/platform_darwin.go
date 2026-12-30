//go:build darwin

package app

import (
	"time"

	"github.com/ebitengine/purego/objc"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"koma/internal/icons"
	"koma/internal/winapi"
)

const (
	isMacOS = true

	primaryMod        = ui.Super
	primaryModAcc     = "Super"
	primaryModLabel   = "⌘"
	primaryModPrefix  = "⌘"
	redoShortcutLabel = "⇧⌘Z"
	redoShortLabel    = "⇧⌘Z"
	altModLabel       = "Option"
	shortcutsHelpKey  = "⌘/"
	deleteKeyLabel    = "⌫"
	enterKeyLabel     = "↩"
	shiftKeyPrefix    = "⇧"
	platformOSName    = "macOS"
	traySurfaceName   = "菜单栏"

	// macOS default global capture shortcuts follow the QQ/WeChat Mac convention (⌃⌘+Key)
	// so they never collide with macOS built-in ⌘⇧3/4/5 screenshots or app ⌘⇧A/P shortcuts.
	DefaultHotkeyArea      = "Ctrl+Super+A"
	DefaultHotkeyLong      = "Ctrl+Super+L"
	DefaultHotkeyOCR       = "Ctrl+Super+O"
	DefaultHotkeyTranslate = "Ctrl+Super+T"
	DefaultHotkeyFull      = "Ctrl+Super+S"
	DefaultHotkeyDelay     = "Ctrl+Super+D"
	DefaultHotkeyPin       = "Ctrl+Super+P"
	DefaultHotkeyRepeat    = ""

	DefaultLocalOCR         = "Shift+C"
	DefaultLocalTranslate   = "Shift+T"
	DefaultLocalPin         = "Super+T"
	DefaultLocalLongCapture = "L"
	DefaultLocalEditStudio  = "E"
	DefaultLocalStripFrame  = "F"
	DefaultLocalSmartRedact = "Shift+X"
	DefaultLocalWindowStyle = "W"

	legacyPinAlias = "Super+P"
)

const (
	nsFloatingWindowLevel    = 3
	nsStatusWindowLevel      = 25
	nsScreenSaverWindowLevel = 1000

	nsStyleMaskNonactivatingPanel = 1 << 7
	nsWindowAnimationBehaviorNone = 2

	nsCollectionCanJoinAllSpaces    = 1 << 0
	nsCollectionStationary          = 1 << 4
	nsCollectionIgnoresCycle        = 1 << 6
	nsCollectionFullScreenAuxiliary = 1 << 8
)

func matchPrimaryShortcut(c *ui.Context, key ui.Key) bool {
	return c.Shortcut(ui.Super, key)
}

func matchRedoShortcut(c *ui.Context) bool {
	return c.Shortcut(ui.Super|ui.Shift, ui.KeyZ) || c.Shortcut(ui.Super, ui.KeyY)
}

func hasPrimaryMod(mods ui.Modifiers) bool {
	return mods&ui.Super != 0
}

func primaryShortcutTip(action, key string) string {
	return action + " (⌘" + key + ")"
}

func macTrafficLightPosition() *mygo.Point {
	// Studio's top Liquid Glass capsules sit at Y=10..50 (center Y=30);
	// placing the 12px traffic-light buttons at Y=24 centers them at Y=30.
	return &mygo.Point{X: 16, Y: 24}
}

type macPanelOpts struct {
	level              uintptr
	collectionBehavior uintptr
	borderless         bool // strips NSWindowStyleMaskTitled & zoom animation so AppKit never clamps below Menu Bar
	noShadow           bool
	bounds             mygo.Rectangle
}

func configureMacPanel(w *mygo.Window, opts macPanelOpts) {
	if w == nil || !mygo.App.IsReady() {
		return
	}
	mygo.RunOnMain(func() {
		h := w.NativeHandle()
		if h == 0 {
			return
		}
		win := objc.ID(h)
		if opts.borderless {
			win.Send(objc.RegisterName("setStyleMask:"), uintptr(nsStyleMaskNonactivatingPanel))
			win.Send(objc.RegisterName("setAnimationBehavior:"), uintptr(nsWindowAnimationBehaviorNone))
		}
		win.Send(objc.RegisterName("setLevel:"), opts.level)
		win.Send(objc.RegisterName("setCollectionBehavior:"), opts.collectionBehavior)
		win.Send(objc.RegisterName("setHidesOnDeactivate:"), uintptr(0))
		if opts.noShadow {
			win.Send(objc.RegisterName("setHasShadow:"), uintptr(0))
		}
		if opts.borderless && opts.bounds.Width > 0 && opts.bounds.Height > 0 {
			w.SetBounds(opts.bounds)
		}
	})
}

// configureOverlayWindow turns a macOS capture overlay into a true borderless
// non-activating panel at NSScreenSaverWindowLevel and re-applies its full display
// bounds so AppKit never clamps it below the Menu Bar.
func configureOverlayWindow(w *mygo.Window, bounds mygo.Rectangle) {
	configureMacPanel(w, macPanelOpts{
		level:              nsScreenSaverWindowLevel,
		collectionBehavior: nsCollectionCanJoinAllSpaces | nsCollectionStationary | nsCollectionIgnoresCycle | nsCollectionFullScreenAuxiliary,
		borderless:         true,
		noShadow:           true,
		bounds:             bounds,
	})
}

// configureFloatingWindow elevates macOS Panel windows above the Menu Bar when requested
// (used by Scroll Capture chrome and floating HUDs).
func configureFloatingWindow(w *mygo.Window, aboveMenuBar bool) {
	configureFloatingWindowBounds(w, aboveMenuBar, mygo.Rectangle{})
}

// configureFloatingWindowBounds is like configureFloatingWindow and restores exact
// screen bounds for above-Menu-Bar panels so top-edge frames are never shifted down.
func configureFloatingWindowBounds(w *mygo.Window, aboveMenuBar bool, bounds mygo.Rectangle) {
	level := uintptr(nsFloatingWindowLevel)
	if aboveMenuBar {
		level = nsStatusWindowLevel
	}
	configureMacPanel(w, macPanelOpts{
		level:              level,
		collectionBehavior: nsCollectionCanJoinAllSpaces | nsCollectionFullScreenAuxiliary | nsCollectionIgnoresCycle,
		borderless:         aboveMenuBar,
		bounds:             bounds,
	})
}

func (a *App) applyPreRunPlatformOptions() {
	if !a.ShowDockIcon() {
		mygo.App.SetActivationPolicy(mygo.ActivationPolicyAccessory)
	}
}

func (a *App) setupPlatformAppIntegration() {
	// Prime main-thread display metadata cache (NSScreen color/HDR/name info)
	// so background capture goroutines never touch AppKit off the main thread.
	winapi.RefreshDisplayMetadata()

	// Initial Dock visibility is already applied before App.Run() by applyPreRunPlatformOptions.
	// Clicking the Dock icon or reopening Koma from Spotlight/Applications reopens
	// Studio whenever Studio is hidden (even if floating Pin windows are visible).
	mygo.App.OnActivate(func(hasVisibleWindows bool) {
		winapi.RefreshDisplayMetadata()
		if a.shouldReopenEditorOnActivate(hasVisibleWindows) {
			a.ShowEditor()
		}
	})
	a.refreshPlatformMenus()
}

func (a *App) setupPlatformTray() {
	if !a.ShowMenuBarIcon() || !mygo.App.IsReady() {
		return
	}
	a.mu.Lock()
	if a.tray != nil {
		a.mu.Unlock()
		return
	}
	a.mu.Unlock()

	tray, err := mygo.NewTray(mygo.TrayOptions{
		ID:             "koma-tray",
		Icon:           icons.TrayTemplatePNG(36),
		IconIsTemplate: true,
		ToolTip:        a.trayTooltip(),
		Menu:           a.buildTrayMenu(),
	})
	if err == nil {
		a.mu.Lock()
		if a.tray != nil || !a.showMenuBarIcon {
			a.mu.Unlock()
			tray.Destroy()
			return
		}
		a.tray = tray
		a.mu.Unlock()
	}
}

func (a *App) syncPlatformTrayVisibility() {
	if !mygo.App.IsReady() {
		return
	}
	if a.ShowMenuBarIcon() {
		a.setupPlatformTray()
		return
	}
	a.mu.Lock()
	tray := a.tray
	a.tray = nil
	a.mu.Unlock()
	if tray != nil {
		tray.Destroy()
	}
}

func (a *App) syncPlatformDockVisibility() {
	if !mygo.App.IsReady() {
		return
	}
	show := a.ShowDockIcon()
	if show {
		mygo.App.Dock.Show()
		a.refreshPlatformMenus()
		return
	}
	mygo.App.Dock.Hide()
	// Switching from Regular to Accessory lets WindowServer deactivate Koma asynchronously
	// on the next event turn; defer refocus briefly so the Settings window stays active.
	time.AfterFunc(80*time.Millisecond, func() {
		a.mu.Lock()
		w := a.editorWin
		visible := w != nil && !a.editorHidden && !a.quitting
		a.mu.Unlock()
		if visible {
			mygo.RunOnMain(func() {
				w.Show()
				w.Focus()
			})
		}
	})
}

func (a *App) refreshPlatformMenus() {
	if !mygo.App.IsReady() {
		return
	}

	// While the user is recording a shortcut in Settings, omit custom NSMenu
	// accelerators so AppKit's performKeyEquivalent: never hijacks keys before
	// the shortcut recorder receives keyDown:.
	a.mu.Lock()
	paused := a.hotkeysPaused
	a.mu.Unlock()
	menuAcc := func(acc string) string {
		if paused {
			return ""
		}
		return acc
	}

	// Native macOS Application Menu Bar
	appMenu := mygo.NewMenu([]*mygo.MenuItem{
		{
			Label: "Koma",
			Submenu: []*mygo.MenuItem{
				{Role: mygo.RoleAbout, Label: "关于 Koma"},
				mygo.Separator(),
				trayItem(a.trayUpdateLabel(), "", a.CheckForUpdates),
				trayItem("设置…", menuAcc("Cmd+,"), a.ToggleSettings),
				mygo.Separator(),
				{Role: mygo.RoleServices, Label: "服务"},
				mygo.Separator(),
				{Role: mygo.RoleHide, Label: "隐藏 Koma"},
				{Role: mygo.RoleHideOthers, Label: "隐藏其他"},
				{Role: mygo.RoleUnhide, Label: "显示全部"},
				mygo.Separator(),
				trayItem("退出 Koma", "Cmd+Q", a.Quit),
			},
		},
		{
			Label: "截图",
			Submenu: func() []*mygo.MenuItem {
				items := []*mygo.MenuItem{
					trayItem("区域截图", menuAcc(a.Hotkey(HotkeyArea)), func() { a.StartAreaCapture(true) }),
				}
				if a.HasLastCaptureRegion() {
					items = append(items, trayItem("重复上次区域", menuAcc(a.Hotkey(HotkeyRepeat)), func() { a.RepeatLastAreaCapture(true) }))
				}
				items = append(items,
					trayItem("滚动长截图", menuAcc(a.Hotkey(HotkeyLong)), func() { a.StartLongCapture(true) }),
					trayItem("文字识别", menuAcc(a.Hotkey(HotkeyOCR)), func() { a.StartOCRCapture(true) }),
					trayItem("截图翻译", menuAcc(a.Hotkey(HotkeyTranslate)), func() { a.StartTranslateCapture(true) }),
					trayItem("全屏截图", menuAcc(a.Hotkey(HotkeyFull)), a.CaptureFullscreenFromTray),
					trayItem("延时截图 (3 秒)", menuAcc(a.Hotkey(HotkeyDelay)), func() { a.StartDelayedCapture(3) }),
					mygo.Separator(),
					trayItem("从剪贴板贴图", menuAcc(a.Hotkey(HotkeyPin)), a.PinFromClipboard),
					trayItem("打开本地图片…", menuAcc("Cmd+O"), a.OpenImageFromDisk),
				)
				return items
			}(),
		},
		{
			Label: "编辑",
			Submenu: []*mygo.MenuItem{
				{Role: mygo.RoleUndo, Label: "撤销"},
				{Role: mygo.RoleRedo, Label: "重做"},
				mygo.Separator(),
				{Role: mygo.RoleCut, Label: "剪切"},
				{Role: mygo.RoleCopy, Label: "复制"},
				{Role: mygo.RolePaste, Label: "粘贴"},
				{Role: mygo.RoleSelectAll, Label: "全选"},
			},
		},
		{
			Label: "窗口",
			Submenu: func() []*mygo.MenuItem {
				items := []*mygo.MenuItem{
					{Role: mygo.RoleClose, Label: "关闭窗口"},
					{Role: mygo.RoleMinimize, Label: "最小化"},
					{Role: mygo.RoleZoom, Label: "缩放"},
					mygo.Separator(),
					trayItem("打开 Koma 工作台", "", a.ShowEditor),
				}
				items = a.appendPinMenuItems(items, true)
				items = append(items,
					mygo.Separator(),
					&mygo.MenuItem{Role: mygo.RoleFront, Label: "前置全部窗口"},
				)
				return items
			}(),
		},
	})
	mygo.App.SetMenu(appMenu)

	// Native macOS Dock right-click menu (full capture, pin recovery & Settings access
	// so hiding the menu bar icon never strands click-through pins or Settings).
	dockItems := []*mygo.MenuItem{
		trayItem("区域截图", "", func() { a.StartAreaCapture(true) }),
	}
	if a.HasLastCaptureRegion() {
		dockItems = append(dockItems, trayItem("重复上次区域", "", func() { a.RepeatLastAreaCapture(true) }))
	}
	dockItems = append(dockItems,
		trayItem("滚动长截图", "", func() { a.StartLongCapture(true) }),
		trayItem("文字识别", "", func() { a.StartOCRCapture(true) }),
		trayItem("截图翻译", "", func() { a.StartTranslateCapture(true) }),
		trayItem("全屏截图", "", a.CaptureFullscreenFromTray),
		trayItem("延时截图 (3 秒)", "", func() { a.StartDelayedCapture(3) }),
		mygo.Separator(),
		trayItem("从剪贴板贴图", "", a.PinFromClipboard),
	)
	dockItems = a.appendPinMenuItems(dockItems, true)
	dockItems = append(dockItems,
		mygo.Separator(),
		trayItem("打开 Koma", "", a.ShowEditor),
		trayItem("设置…", "", a.ShowSettings),
	)
	mygo.App.Dock.SetMenu(mygo.NewMenu(dockItems))
}

func (a *App) handleScreenCapturePermissionDenied() {
	winapi.RequestScreenCapturePermission()
	a.NotifyToast("请前往「系统设置 → 隐私与安全性 → 屏幕录制」授权 Koma")
}

func openScreenCaptureSettings() {
	// Register Koma with macOS TCC first so it appears in Privacy & Security -> Screen Recording.
	winapi.RequestScreenCapturePermission()
	if winapi.ScreenCaptureSettingsURL != "" {
		_ = mygo.Shell.OpenExternal(winapi.ScreenCaptureSettingsURL)
	}
}

func openAccessibilitySettings() {
	// Register Koma with macOS TCC first so it appears in Privacy & Security -> Accessibility.
	winapi.RequestAccessibilityPermission()
	if winapi.AccessibilitySettingsURL != "" {
		_ = mygo.Shell.OpenExternal(winapi.AccessibilitySettingsURL)
	}
}
