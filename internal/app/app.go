package app

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	"image/draw"
	_ "image/jpeg"
	_ "image/png"
	"os"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"koma/internal/canvas"
	"koma/internal/ocr"
	"koma/internal/winapi"
)

const (
	maxHistoryEntries = 12
	maxHistoryBytes   = 24 << 20 // 24 MiB cap across retained compressed history PNGs
)

// HistoryEntry keeps a compressed PNG screenshot and a small thumbnail in session memory
// so repeated captures keep RAM footprint tiny (~200-500 KB per capture instead of 15-35 MB).
type HistoryEntry struct {
	ID           int
	Title        string
	CapturedAt   time.Time
	PNG          []byte
	Thumb        *ui.Bitmap
	Width        int
	Height       int
	persisted    bool
	thumbLoading bool
	thumbFailed  bool
}

// DecodeImage decodes the compressed history PNG back into an *image.RGBA on demand.
func (h HistoryEntry) DecodeImage() *image.RGBA {
	return decodeImageRGBA(h.PNG)
}

// App coordinates Koma's Studio window, system tray, global shortcuts,
// QQ-style capture overlays, floating pin windows, and capture history.
type App struct {
	mu sync.Mutex

	tray          *mygo.Tray
	editorWin     *mygo.Window
	editorHidden  bool
	quitting      bool
	activeOverlay *overlaySession
	activeScroll  *scrollSession
	toastHUD      *globalToastHUD
	delayHUD      *delayCountdownHUD
	delayCancelCh chan struct{}
	ocrWin        *ocrResultWindow
	pins          []*PinWindow
	editor        *EditorState
	trayTrimTimer *time.Timer

	history          []HistoryEntry
	nextHistoryID    int
	historyIOMu      sync.Mutex
	historyIOStateMu sync.Mutex
	historyIOPending bool
	historyIORunning bool
	historyIODone    chan struct{}
	thumbSem         chan struct{}

	// Preferences & settings
	settingsPath       string
	logDir             string
	logMu              sync.Mutex
	diagLogEnabled     bool
	themeMode          ThemeMode
	systemDark         bool
	darkMode           bool
	uiFont             string
	annotationFont     string
	openAtLogin        bool
	showMenuBarIcon    bool
	showDockIcon       bool
	startupReady       bool
	pendingOpenFile    string
	hotkeysPaused      bool
	delayCountdown     int
	saveDir            string
	saveFormat         string
	quickSave          bool
	persistHistory     bool
	historyDataDir     string
	windowCaptureStyle WindowCaptureStyle
	pinLockAspectRatio bool
	shapeFilled        bool

	// Offline OCR engine selection, preferences & on-demand PP-OCRv6 model manager
	ocrEngine       ocr.Engine
	ocrAutoCopy     bool
	ocrDataDir      string
	ppocr           *ocr.PPOCREngine
	ocrDownloading  bool
	ocrDownloadPct  float64
	ocrDownloadMsg  string
	ocrDownloadErr  string
	ocrDownloadStop context.CancelFunc

	// Custom sensitive keywords for offline smart redaction (comma/newline separated)
	redactKeywords string

	// Auto-updater state (backed by MyGo's native updater plugin when running)
	updaterReady     bool
	autoCheckUpdates bool
	availableUpdate  string
	checkUpdatesHook func()

	// Optional test hooks (nil in production)
	clipboardWriteHook         func(string)
	clipboardImageHook         func([]byte)
	clipboardReadTextHook      func() string
	clipboardReadImageHook     func() []byte
	skipPinNativeWindowForTest bool

	// Global hotkey accelerators ("" means disabled) and in-app action shortcuts
	hotkeys        map[HotkeyAction]string
	localShortcuts map[LocalAction]string
	localBindings  map[LocalAction]parsedBinding

	// Last committed capture selection in monitor-local physical pixels for instant repeat
	lastCaptureRect image.Rectangle
	lastCaptureMon  string
}

// New creates and initializes a Koma application state.
func New() *App {
	hotkeys := make(map[HotkeyAction]string, len(hotkeyOrder))
	for _, m := range hotkeyOrder {
		hotkeys[m.Action] = m.Default
	}
	localShortcuts := make(map[LocalAction]string, len(localActionOrder))
	localBindings := make(map[LocalAction]parsedBinding, len(localActionOrder))
	for _, m := range localActionOrder {
		localShortcuts[m.Action] = m.Default
		localBindings[m.Action] = defaultLocalBindings[m.Action]
	}
	a := &App{
		themeMode:          ThemeModeSystem,
		autoCheckUpdates:   true,
		showMenuBarIcon:    true,
		showDockIcon:       true,
		saveFormat:         SaveFormatPNG,
		windowCaptureStyle: WindowCaptureRounded,
		pinLockAspectRatio: true,
		ocrEngine:          ocr.EngineSystem,
		hotkeys:            hotkeys,
		localShortcuts:     localShortcuts,
		localBindings:      localBindings,
		thumbSem:           make(chan struct{}, 2),
	}
	a.ppocr = ocr.NewPPOCREngine("")
	a.toastHUD = newGlobalToastHUD(a)
	a.delayHUD = newDelayCountdownHUD(a)
	a.editor = NewEditorState(a)
	return a
}

// RecordLastCaptureRegion remembers the most recently committed monitor-local pixel selection
// so users can instantly re-capture the exact same frame via tray, hotkey, or pressing R.
func (a *App) RecordLastCaptureRegion(monDevice string, rect image.Rectangle) {
	rect = rect.Canon()
	if rect.Dx() < 4 || rect.Dy() < 4 {
		return
	}
	a.mu.Lock()
	had := !a.lastCaptureRect.Empty()
	a.lastCaptureRect = rect
	a.lastCaptureMon = monDevice
	a.mu.Unlock()
	if !had {
		a.refreshTrayMenu()
	}
}

// LastCaptureRegion returns the remembered monitor-local pixel rectangle and monitor key.
func (a *App) LastCaptureRegion() (image.Rectangle, string, bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.lastCaptureRect.Empty() {
		return image.Rectangle{}, "", false
	}
	return a.lastCaptureRect, a.lastCaptureMon, true
}

// HasLastCaptureRegion reports whether a previous capture selection is available to repeat.
func (a *App) HasLastCaptureRegion() bool {
	_, _, ok := a.LastCaptureRegion()
	return ok
}

// IsDarkMode reports whether Koma is currently using dark appearance (resolving system mode).
func (a *App) IsDarkMode() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.darkMode
}

// ThemeMode returns the user's configured appearance preference ("system", "light", or "dark").
func (a *App) ThemeMode() ThemeMode {
	a.mu.Lock()
	defer a.mu.Unlock()
	return normalizeThemeMode(string(a.themeMode))
}

func (a *App) resolveDarkLocked() bool {
	switch normalizeThemeMode(string(a.themeMode)) {
	case ThemeModeDark:
		return true
	case ThemeModeLight:
		return false
	default:
		return a.systemDark
	}
}

// Run starts the Koma desktop application lifecycle.
func (a *App) Run() error {
	mygo.App.SetName("Koma")
	mygo.App.SetOpenFileExtensions("png", "jpg", "jpeg")
	if !mygo.App.RequestSingleInstanceLock() {
		return nil
	}
	a.initSettingsPath()
	_ = a.LoadSettings()
	a.applyPreRunPlatformOptions()
	_ = a.InitDiagnosticLogs()
	a.setupUpdater()

	// Launching Koma a second time focuses/reopens Studio (essential when both
	// menu bar and Dock icons are hidden on macOS, and prevents duplicate hotkeys).
	mygo.App.OnSecondInstance(func(_ []string, _ string) {
		if a.shouldShowEditorOnSecondInstance() {
			a.ShowEditor()
		}
	})
	// Support Finder "Open With -> Koma", dragging images onto the Dock icon, and CLI file args.
	mygo.App.OnOpenFile(func(path string) {
		a.handleOpenFile(path)
	})

	// Stay resident in the background when windows close so hotkeys stay instant.
	mygo.App.OnWindowAllClosed(func() {})

	mygo.App.WhenReady(func() {
		_ = a.LoadPersistedHistory()
		a.SyncOpenAtLogin()
		a.SyncUpdaterState()
		a.setupTray()
		a.setupGlobalShortcuts()
		a.setupPlatformAppIntegration()
		a.SyncWindowTheme()
		mygo.Theme.OnUpdated(func() {
			a.RefreshSystemTheme()
		})
		a.mu.Lock()
		hasPendingFile := a.pendingOpenFile != ""
		a.mu.Unlock()
		// Open Studio (hidden when launched silently at login unless opening a file) so
		// MyGo's shared GPU device and fonts stay warm while Koma rests silently for instant hotkeys.
		startHidden := mygo.App.WasOpenedAtLogin() && !hasPendingFile
		a.LogEvent("ready", "displays=%d startHidden=%v ocrEngine=%s", len(mygo.Screen.Displays()), startHidden, a.OCREngine())
		a.openEditorWindow(startHidden)
		a.mu.Lock()
		a.startupReady = true
		pendingFile := a.pendingOpenFile
		a.pendingOpenFile = ""
		a.mu.Unlock()
		if pendingFile != "" {
			go a.LoadFilePath(pendingFile)
		}
	})

	mygo.App.OnBeforeQuit(func(e *mygo.QuitEvent) {
		a.mu.Lock()
		a.quitting = true
		a.mu.Unlock()
	})

	mygo.App.OnWillQuit(func(e *mygo.QuitEvent) {
		a.LogEvent("quit", "graceful shutdown")
		mygo.GlobalShortcut.UnregisterAll()
		a.WaitHistoryIO()
		if a.tray != nil {
			a.tray.Destroy()
			a.tray = nil
		}
	})

	return mygo.App.Run()
}

func trayItem(label, acc string, fn func()) *mygo.MenuItem {
	return &mygo.MenuItem{
		Label:       label,
		Accelerator: acc,
		Click:       func(*mygo.MenuItem, *mygo.Window) { fn() },
	}
}

func (a *App) appendPinMenuItems(items []*mygo.MenuItem, leadingSep bool) []*mygo.MenuItem {
	if !a.HasPins() {
		return items
	}
	if leadingSep {
		items = append(items, mygo.Separator())
	}
	if a.HasClickThroughPins() {
		items = append(items, trayItem("关闭全部贴图鼠标穿透", "", a.RestoreAllPinsClickThrough))
	}
	if a.AllPinsHidden() {
		items = append(items, trayItem("显示全部贴图", "", func() { a.SetAllPinsVisible(true) }))
	} else {
		items = append(items, trayItem("隐藏全部贴图", "", func() { a.SetAllPinsVisible(false) }))
	}
	items = append(items, trayItem("关闭全部贴图", "", a.CloseAllPins))
	return items
}

func (a *App) buildTrayMenu() *mygo.Menu {
	items := []*mygo.MenuItem{
		trayItem("区域截图", a.Hotkey(HotkeyArea), func() { a.StartAreaCapture(true) }),
	}
	if a.HasLastCaptureRegion() {
		items = append(items, trayItem("重复上次区域", a.Hotkey(HotkeyRepeat), func() { a.RepeatLastAreaCapture(true) }))
	}
	items = append(items,
		trayItem("长截图", a.Hotkey(HotkeyLong), func() { a.StartLongCapture(true) }),
		trayItem("文字识别", a.Hotkey(HotkeyOCR), func() { a.StartOCRCapture(true) }),
		trayItem("全屏截图", a.Hotkey(HotkeyFull), func() { a.CaptureFullscreen(true) }),
		trayItem("延时截图 (3 秒)", a.Hotkey(HotkeyDelay), func() { a.StartDelayedCapture(3) }),
		mygo.Separator(),
		trayItem("从剪贴板贴图", a.Hotkey(HotkeyPin), a.PinFromClipboard),
	)

	items = a.appendPinMenuItems(items, false)

	settingsAcc, quitAcc := "", ""
	if isMacOS {
		settingsAcc = "Cmd+,"
		quitAcc = "Cmd+Q"
	}

	items = append(items,
		mygo.Separator(),
		trayItem("打开 Koma", "", a.ShowEditor),
		trayItem("设置…", settingsAcc, a.ShowSettings),
		trayItem(a.trayUpdateLabel(), "", a.CheckForUpdates),
		mygo.Separator(),
		trayItem("退出 Koma", quitAcc, a.Quit),
	)
	return mygo.NewMenu(items)
}

func (a *App) handleOpenFile(path string) {
	path = strings.TrimSpace(path)
	if path == "" {
		return
	}
	a.mu.Lock()
	ready := a.startupReady
	if !ready {
		a.pendingOpenFile = path
	}
	a.mu.Unlock()
	if ready {
		go a.LoadFilePath(path)
	}
}

func (a *App) shouldShowEditorOnSecondInstance() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return !a.quitting && a.activeOverlay == nil && a.activeScroll == nil
}

// shouldReopenEditorOnActivate reports whether macOS app reactivation (Dock click,
// Spotlight, or Finder reopen) should surface Studio. Reopens Studio whenever it is
// hidden and no active capture overlay/scroll session is running — even if floating
// Pin windows are visible on screen.
func (a *App) shouldReopenEditorOnActivate(hasVisibleWindows bool) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.quitting || a.activeOverlay != nil || a.activeScroll != nil {
		return false
	}
	return !hasVisibleWindows || a.editorWin == nil || a.editorHidden
}

func (a *App) shouldKeepResidentOnCloseLocked() bool {
	return isMacOS || a.tray != nil
}

func (a *App) trayTooltip() string {
	if hk := a.Hotkey(HotkeyArea); hk != "" {
		return "Koma · 按 " + FormatHotkeyDisplay(hk) + " 随时截图"
	}
	return "Koma · 截图与标注"
}

func (a *App) refreshTrayMenu() {
	a.mu.Lock()
	tray := a.tray
	a.mu.Unlock()
	if tray != nil {
		tray.SetMenu(a.buildTrayMenu())
		tray.SetToolTip(a.trayTooltip())
	}
	a.refreshPlatformMenus()
}

func (a *App) setupTray() {
	a.setupPlatformTray()
}

func (a *App) setupGlobalShortcuts() {
	a.reregisterAllGlobalShortcuts()
}

func (a *App) openEditorWindow(startHidden bool) *mygo.Window {
	a.mu.Lock()
	if a.editorWin != nil {
		w := a.editorWin
		if !startHidden {
			a.editorHidden = false
		}
		a.mu.Unlock()
		return w
	}
	a.mu.Unlock()

	if !startHidden {
		a.editor.RestoreFromTray()
	}

	w := mygo.NewWindow(mygo.WindowOptions{
		Title:                "Koma",
		Width:                1220,
		Height:               780,
		MinWidth:             920,
		MinHeight:            580,
		Hidden:               startHidden,
		TitleBarStyle:        mygo.TitleBarHidden,
		TrafficLightPosition: macTrafficLightPosition(),
		TitleBarHeight:       44,
		StateKey:             "koma-studio-v1",
		Content:              ui.View(a.editor.View),
	})
	a.mu.Lock()
	a.editorWin = w
	a.editorHidden = startHidden
	a.mu.Unlock()

	a.SyncWindowTheme()
	if startHidden {
		w.OnReadyToShow(func() {
			a.scheduleTrayTrim()
		})
	}

	// Hide Studio to the system tray on close instead of destroying it, keeping
	// MyGo's shared D3D11 device warm for instant hotkeys while CloseToTray()
	// dismisses the closed document and releases all editor buffers so reopening
	// from the tray lands cleanly on the Home stage.
	w.OnClose(func(e *mygo.CloseEvent) {
		a.mu.Lock()
		quitting := a.quitting
		keepResident := a.shouldKeepResidentOnCloseLocked()
		isCurrent := a.editorWin == w
		a.mu.Unlock()
		if !quitting && keepResident && isCurrent {
			e.PreventDefault()
			w.Hide()
			a.mu.Lock()
			a.editorHidden = true
			a.mu.Unlock()
			a.editor.CloseToTray()
			reclaimMemoryAsync()
			a.scheduleTrayTrim()
		}
	})

	w.OnClosed(func() {
		a.mu.Lock()
		isCurrent := a.editorWin == w
		quitting := a.quitting
		if isCurrent {
			a.editorWin = nil
			a.editorHidden = true
		}
		a.mu.Unlock()
		if isCurrent && !quitting {
			a.editor.CloseToTray()
			reclaimMemoryAsync()
			a.scheduleTrayTrim()
		}
	})
	return w
}

func (a *App) ensureEditorWindow() *mygo.Window {
	a.mu.Lock()
	w := a.editorWin
	a.mu.Unlock()
	if w != nil {
		return w
	}
	if !mygo.App.IsReady() {
		return nil
	}
	return a.openEditorWindow(false)
}

// Quit exits Koma cleanly, closing Studio, overlays, HUDs, OCR windows, and pins.
func (a *App) Quit() {
	a.CancelDelayedCapture()

	a.mu.Lock()
	a.quitting = true
	ov := a.activeOverlay
	sc := a.activeScroll
	edWin := a.editorWin
	if a.trayTrimTimer != nil {
		a.trayTrimTimer.Stop()
		a.trayTrimTimer = nil
	}
	ocrW := a.ocrWin
	pins := append([]*PinWindow(nil), a.pins...)
	a.mu.Unlock()

	if a.toastHUD != nil {
		a.toastHUD.Close()
	}
	if a.delayHUD != nil {
		a.delayHUD.Close()
	}
	if ocrW != nil {
		ocrW.Close()
	}
	a.CancelPPOCRDownload()
	if a.ppocr != nil {
		a.ppocr.Release()
	}
	if ov != nil {
		ov.closeAll()
	}
	if sc != nil {
		sc.close()
	}
	for _, p := range pins {
		if p.win != nil {
			p.win.Close()
		}
	}
	if edWin != nil {
		edWin.Close()
	}
	mygo.App.Quit()
}

func setWindowButtonsTheme(w *mygo.Window, dark bool) {
	if w == nil {
		return
	}
	if dark {
		w.SetWindowButtonsTheme(mygo.ThemeDark)
	} else {
		w.SetWindowButtonsTheme(mygo.ThemeLight)
	}
}

// SyncWindowTheme aligns Windows native caption buttons (min/max/close), menus,
// and effective system theme state with Koma's appearance preference.
func (a *App) SyncWindowTheme() {
	mode := a.ThemeMode()
	if mygo.App.IsReady() {
		src := mygo.ThemeSystem
		switch mode {
		case ThemeModeLight:
			src = mygo.ThemeLight
		case ThemeModeDark:
			src = mygo.ThemeDark
		}
		mygo.Theme.SetSource(src)
		if mode == ThemeModeSystem {
			sysDark := mygo.Theme.IsDark()
			a.mu.Lock()
			a.systemDark = sysDark
			a.darkMode = a.resolveDarkLocked()
			a.mu.Unlock()
		}
	}

	a.mu.Lock()
	dark, w := a.darkMode, a.editorWin
	a.mu.Unlock()
	setWindowButtonsTheme(w, dark)
}

// RefreshSystemTheme updates Koma's live appearance when the Windows OS theme changes.
func (a *App) RefreshSystemTheme() {
	if a.ThemeMode() != ThemeModeSystem || !mygo.App.IsReady() {
		return
	}
	sysDark := mygo.Theme.IsDark()
	a.mu.Lock()
	prev := a.darkMode
	a.systemDark = sysDark
	a.darkMode = a.resolveDarkLocked()
	changed, w := a.darkMode != prev, a.editorWin
	a.mu.Unlock()

	setWindowButtonsTheme(w, sysDark)
	if changed {
		a.invalidateThemedWindows()
	}
}

func (a *App) invalidateThemedWindows() {
	a.mu.Lock()
	edWin := a.editorWin
	ocrW := a.ocrWin
	a.mu.Unlock()
	if edWin != nil {
		edWin.Update(func() {})
	}
	if ocrW != nil {
		ocrW.mu.Lock()
		ow := ocrW.win
		ocrW.mu.Unlock()
		if ow != nil {
			ow.Update(func() {})
		}
	}
}

// ToggleDarkMode switches between light and dark modes (overriding system mode for immediate feedback).
func (a *App) ToggleDarkMode() {
	if a.IsDarkMode() {
		a.SetThemeMode(ThemeModeLight)
	} else {
		a.SetThemeMode(ThemeModeDark)
	}
}

// SetThemeMode sets Koma's appearance mode ("system", "light", or "dark"), syncs OS chrome, and persists it.
func (a *App) SetThemeMode(mode ThemeMode) {
	mode = normalizeThemeMode(string(mode))
	a.mu.Lock()
	a.themeMode = mode
	a.darkMode = a.resolveDarkLocked()
	a.mu.Unlock()
	a.SyncWindowTheme()
	a.invalidateThemedWindows()
	_ = a.SaveSettings()
}

// ToggleSettings opens Studio Settings if closed (or on another tab), and closes it
// if Studio is already visible with the General settings tab open (matching Cmd+,).
func (a *App) ToggleSettings() {
	a.mu.Lock()
	hidden := a.editorHidden
	edWin := a.editorWin
	a.mu.Unlock()
	if !hidden && edWin != nil {
		edWin.Update(func() {
			if a.editor.settingsOpen && a.editor.settingsTab == settingsTabGeneral {
				if !a.editor.anySettingsSelectOpen() {
					a.editor.CloseSettings()
				}
				return
			}
			a.editor.RestoreFromTray()
			a.editor.OpenSettings()
		})
		edWin.Show()
		edWin.Focus()
		return
	}
	a.ShowSettings()
}

// ShowSettings brings Studio to the front and opens the Liquid Glass Settings sheet.
func (a *App) ShowSettings() {
	a.SyncOpenAtLogin()
	w := a.ensureEditorWindow()
	a.mu.Lock()
	a.editorHidden = false
	a.mu.Unlock()
	if w != nil {
		w.Update(func() {
			a.editor.RestoreFromTray()
			a.editor.OpenSettings()
		})
		w.Show()
		w.Focus()
	} else {
		a.editor.RestoreFromTray()
		a.editor.OpenSettings()
	}
}

var (
	reclaimMu    sync.Mutex
	reclaimTimer *time.Timer
)

// reclaimMemoryAsync returns released screenshot buffers promptly to the OS,
// coalescing rapid consecutive triggers into a single GC + FreeOSMemory pass.
func reclaimMemoryAsync() {
	reclaimMu.Lock()
	if reclaimTimer != nil {
		reclaimTimer.Reset(180 * time.Millisecond)
		reclaimMu.Unlock()
		return
	}
	reclaimTimer = time.AfterFunc(180*time.Millisecond, func() {
		reclaimMu.Lock()
		reclaimTimer = nil
		reclaimMu.Unlock()
		runtime.GC()
		debug.FreeOSMemory()
	})
	reclaimMu.Unlock()
}

// scheduleTrayTrim schedules a debounced OS working-set trim once Studio is
// hidden/closed and Koma is resting idle in the system tray. If any window opens
// before the timer fires, the trim is skipped so active UI never stalls.
func (a *App) scheduleTrayTrim() {
	const delay = 1200 * time.Millisecond
	a.mu.Lock()
	if a.quitting {
		a.mu.Unlock()
		return
	}
	if a.trayTrimTimer != nil {
		a.trayTrimTimer.Reset(delay)
		a.mu.Unlock()
		return
	}
	a.trayTrimTimer = time.AfterFunc(delay, func() {
		a.mu.Lock()
		a.trayTrimTimer = nil
		idleInTray := !a.quitting && (a.editorWin == nil || a.editorHidden) && a.activeOverlay == nil && a.activeScroll == nil && a.ocrWin == nil && len(a.pins) == 0 && (a.toastHUD == nil || !a.toastHUD.Active())
		a.mu.Unlock()
		if !idleInTray {
			return
		}
		runtime.GC()
		debug.FreeOSMemory()
		winapi.TrimWorkingSet()
	})
	a.mu.Unlock()
}

// ShowEditor brings the Koma Studio window to the front, restoring any parked document.
func (a *App) ShowEditor() {
	w := a.ensureEditorWindow()
	a.mu.Lock()
	a.editorHidden = false
	a.mu.Unlock()
	if w != nil {
		w.Update(func() {
			a.editor.RestoreFromTray()
		})
		w.Show()
		w.Focus()
	} else {
		a.editor.RestoreFromTray()
	}
}

func (a *App) clearOverlaySession(s *overlaySession) {
	a.mu.Lock()
	if a.activeOverlay == s {
		a.activeOverlay = nil
	}
	a.mu.Unlock()
}

func (a *App) clearScrollSession(s *scrollSession) {
	a.mu.Lock()
	if a.activeScroll == s {
		a.activeScroll = nil
	}
	a.mu.Unlock()
}

// CaptureFullscreen grabs the monitor currently under the cursor immediately
// (preserving HDR tone mapping when enabled on that monitor) and opens it in Studio.
func (a *App) CaptureFullscreen(hideEditorFirst bool) {
	a.mu.Lock()
	wasVisible := a.editorWin != nil && !a.editorHidden
	if hideEditorFirst && a.editorWin != nil {
		a.editorWin.Hide()
		a.editorHidden = true
	}
	a.mu.Unlock()

	go func() {
		// On macOS with ScreenCaptureKit, SCContentFilter excludes Koma's own windows
		// cleanly without waiting for compositor fade-out animations.
		if hideEditorFirst && wasVisible && !(isMacOS && winapi.HasScreenCaptureKit()) {
			sleepMs(190)
		}
		img, mon, err := winapi.CaptureActiveMonitor()
		if err != nil || img == nil {
			if errors.Is(err, winapi.ErrScreenCapturePermissionDenied) {
				a.handleScreenCapturePermissionDenied()
			}
			a.ShowEditor()
			return
		}
		a.OpenImageInEditorWithAnnotationsScale(img, nil, "全屏截图", float32(mon.Scale))
	}()
}

// CancelDelayedCapture aborts an in-flight delayed capture countdown cleanly.
func (a *App) CancelDelayedCapture() {
	a.mu.Lock()
	ch := a.delayCancelCh
	a.delayCancelCh = nil
	a.delayCountdown = 0
	w := a.editorWin
	a.mu.Unlock()

	if ch != nil {
		close(ch)
	}
	if a.delayHUD != nil {
		a.delayHUD.Close()
	}
	if w != nil {
		w.Update(func() {})
	}
}

// StartDelayedCapture counts down N seconds (showing a floating Liquid Glass
// countdown pill even when Studio is closed in tray) then launches area capture.
func (a *App) StartDelayedCapture(seconds int) {
	if seconds <= 0 {
		a.StartAreaCapture(true)
		return
	}
	a.mu.Lock()
	if a.delayCountdown > 0 {
		a.mu.Unlock()
		return
	}
	cancelCh := make(chan struct{})
	a.delayCountdown = seconds
	a.delayCancelCh = cancelCh
	w := a.editorWin
	a.mu.Unlock()

	go func() {
		for s := seconds; s > 0; s-- {
			a.mu.Lock()
			a.delayCountdown = s
			a.mu.Unlock()
			if w != nil {
				w.Update(func() {})
			}
			if a.delayHUD != nil {
				a.delayHUD.Show(s, a.CancelDelayedCapture)
			}
			select {
			case <-cancelCh:
				return
			case <-time.After(time.Second):
			}
		}
		a.mu.Lock()
		if a.delayCancelCh == cancelCh {
			a.delayCancelCh = nil
		}
		a.delayCountdown = 0
		a.mu.Unlock()
		if a.delayHUD != nil {
			a.delayHUD.Close()
		}
		if w != nil {
			w.Update(func() {})
		}
		// Give DWM a brief frame so the countdown HUD is gone before grabbing monitors.
		sleepMs(80)
		a.StartAreaCapture(true)
	}()
}

// OpenImageInEditor loads an image into Studio, records it in history, and focuses Studio.
func (a *App) OpenImageInEditor(img *image.RGBA, title string) {
	a.OpenImageInEditorWithAnnotations(img, nil, title)
}

// OpenImageInEditorWithAnnotations opens a capture along with any in-place
// annotations drawn on the desktop overlay.
func (a *App) OpenImageInEditorWithAnnotations(img *image.RGBA, anns []canvas.Annotation, title string) {
	a.OpenImageInEditorWithAnnotationsScale(img, anns, title, 1)
}

// OpenImageInEditorWithAnnotationsScale opens a capture along with in-place overlay
// annotations and preserves the source display's HiDPI pixel scale for subsequent Studio edits.
func (a *App) OpenImageInEditorWithAnnotationsScale(img *image.RGBA, anns []canvas.Annotation, title string, displayScale float32) {
	a.openImageInEditorWithAnnotationsScaleAndTool(img, anns, title, displayScale, canvas.ToolSelect)
}

func (a *App) openImageInEditorWithAnnotationsScaleAndTool(img *image.RGBA, anns []canvas.Annotation, title string, displayScale float32, initialTool canvas.Tool) {
	if img == nil {
		return
	}
	if displayScale <= 0 {
		displayScale = 1
	}
	pngBytes, _ := canvas.EncodePNGWithScale(img, float64(displayScale))
	histID := a.AddHistoryEntryWithPNG(img, pngBytes, title)
	w := a.ensureEditorWindow()
	a.mu.Lock()
	a.editorHidden = false
	a.mu.Unlock()

	apply := func() {
		a.editor.loadOwnedImage(img, pngBytes, title)
		a.editor.activeHistoryID = histID
		a.editor.displayScale = displayScale
		if initialTool != canvas.ToolSelect {
			a.editor.selectTool(initialTool)
		}
		if len(anns) > 0 {
			a.editor.annotations = canvas.CloneAnnotations(anns)
			a.editor.rasterDirty = true
		}
		a.editor.rebuildCaches()
	}

	if w != nil {
		w.Update(apply)
		w.Show()
		w.Focus()
	} else {
		apply()
	}
}

// AddHistoryEntry appends a compressed PNG screenshot to the in-memory recent captures list.
func (a *App) AddHistoryEntry(img *image.RGBA, title string) {
	if img == nil {
		return
	}
	pngBytes, err := canvas.EncodePNG(img)
	if err != nil {
		return
	}
	a.AddHistoryEntryWithPNG(img, pngBytes, title)
}

// AddHistoryEntryWithPNG appends a screenshot using already-encoded PNG bytes so callers
// that just encoded for clipboard or pin avoid a second full PNG compression pass.
func (a *App) AddHistoryEntryWithPNG(img *image.RGBA, pngBytes []byte, title string) int {
	if img == nil {
		return 0
	}
	if len(pngBytes) == 0 {
		var err error
		pngBytes, err = canvas.EncodePNG(img)
		if err != nil {
			return 0
		}
	}
	thumbRGBA := canvas.MakeThumbnail(img, 240, 150)
	var thumbBmp *ui.Bitmap
	if thumbRGBA != nil {
		thumbBmp = ui.NewBitmap(thumbRGBA)
	}
	a.mu.Lock()
	a.nextHistoryID++
	entry := HistoryEntry{
		ID:         a.nextHistoryID,
		Title:      title,
		CapturedAt: time.Now(),
		PNG:        pngBytes,
		Thumb:      thumbBmp,
		Width:      img.Bounds().Dx(),
		Height:     img.Bounds().Dy(),
	}
	a.history = append([]HistoryEntry{entry}, a.history...)
	a.trimHistoryLocked()
	persist := a.persistHistory
	w := a.editorWin
	hidden := a.editorHidden
	a.mu.Unlock()
	if persist {
		a.scheduleHistoryDiskSync()
	}
	if w != nil && !hidden {
		w.Update(func() {})
	}
	return entry.ID
}

func (a *App) trimHistoryLocked() {
	if len(a.history) > maxHistoryEntries {
		for i := maxHistoryEntries; i < len(a.history); i++ {
			a.history[i].PNG = nil
			a.history[i].Thumb = nil
		}
		a.history = a.history[:maxHistoryEntries]
	}
	totalBytes := 0
	for _, h := range a.history {
		totalBytes += len(h.PNG)
	}
	// Enforce byte budget while always keeping at least the newest capture.
	for len(a.history) > 1 && totalBytes > maxHistoryBytes {
		last := len(a.history) - 1
		totalBytes -= len(a.history[last].PNG)
		a.history[last].PNG = nil
		a.history[last].Thumb = nil
		a.history = a.history[:last]
	}
}

// DeleteHistoryEntry removes a history item by ID, dismisses it if currently open in Studio,
// and frees its buffers.
func (a *App) DeleteHistoryEntry(id int) {
	a.mu.Lock()
	removed := false
	for i, h := range a.history {
		if h.ID == id {
			a.history[i].PNG = nil
			a.history[i].Thumb = nil
			a.history = append(a.history[:i], a.history[i+1:]...)
			removed = true
			break
		}
	}
	persist := a.persistHistory
	w := a.editorWin
	ed := a.editor
	a.mu.Unlock()
	if removed && ed != nil {
		clearIfActive := func() {
			if ed.activeHistoryID == id {
				ed.ClearDocument()
			}
		}
		if w != nil {
			w.Update(clearIfActive)
		} else {
			clearIfActive()
		}
	}
	if removed && persist {
		a.scheduleHistoryDiskSync()
	}
	reclaimMemoryAsync()
}

// PasteFromClipboard decodes an image from the system clipboard into Studio.
func (a *App) PasteFromClipboard() bool {
	data := mygo.Clipboard.ReadImage()
	if len(data) == 0 {
		a.NotifyToast("剪贴板中没有图片")
		return false
	}
	rgba := decodeImageRGBA(data)
	if rgba == nil {
		a.NotifyToast("无法解析剪贴板图片")
		return false
	}
	a.OpenImageInEditorWithAnnotationsScale(rgba, nil, "剪贴板图片", float32(canvas.ReadPNGScale(data)))
	a.NotifyToast(fmt.Sprintf("已载入剪贴板图片 (%d × %d)", rgba.Bounds().Dx(), rgba.Bounds().Dy()))
	return true
}

// PinFromClipboard pins whatever image, CSS color value, or text snippet is on the
// clipboard (falling back to the active Studio composite if clipboard is empty).
func (a *App) PinFromClipboard() {
	var data []byte
	if a.clipboardReadImageHook != nil {
		data = a.clipboardReadImageHook()
	} else {
		data = mygo.Clipboard.ReadImage()
	}
	if len(data) > 0 {
		if rgba := decodeImageRGBA(data); rgba != nil {
			var pngBytes []byte
			if sc := canvas.ReadPNGScale(data); sc > 1.05 {
				pngBytes, _ = canvas.EncodePNGWithScale(rgba, sc)
			}
			a.OpenPinWithPNG(rgba, pngBytes, 0, 0, 0)
			return
		}
	}
	var txt string
	if a.clipboardReadTextHook != nil {
		txt = a.clipboardReadTextHook()
	} else {
		txt = mygo.Clipboard.ReadText()
	}
	if strings.TrimSpace(txt) != "" {
		if col, ok := ParseClipboardColor(txt); ok {
			a.OpenColorPin(col)
			return
		}
		a.OpenTextPin(txt)
		return
	}
	if comp := a.editor.ExportComposite(); comp != nil {
		a.OpenPin(comp, 0, 0, 0)
	}
}

// OpenImageFromDisk opens a native Windows file picker for PNG/JPG images.
func (a *App) OpenImageFromDisk() {
	a.mu.Lock()
	var parent *mygo.Window
	if !a.editorHidden {
		parent = a.editorWin
	}
	a.mu.Unlock()
	go func() {
		paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{
			Parent: parent,
			Title:  "选择图片",
			Filters: []mygo.FileFilter{
				{Name: "图片文件", Extensions: []string{"png", "jpg", "jpeg"}},
			},
		})
		if err != nil || len(paths) == 0 {
			return
		}
		a.LoadFilePath(paths[0])
	}()
}

// LoadFilePath reads an image file from disk and opens it in Studio.
func (a *App) LoadFilePath(path string) {
	raw, err := os.ReadFile(path)
	if err != nil {
		a.NotifyToast("读取文件失败")
		return
	}
	rgba := decodeImageRGBA(raw)
	if rgba == nil {
		a.NotifyToast("不支持的图片格式")
		return
	}
	a.OpenImageInEditorWithAnnotationsScale(rgba, nil, filepath.Base(path), float32(canvas.ReadPNGScale(raw)))
}

// SaveImagePreferred saves img either silently to EffectiveSaveDir (when QuickSave
// is enabled) or via the native Save dialog pre-seeded with the user's preferred folder & format.
func (a *App) SaveImagePreferred(img *image.RGBA, pngBytes []byte, parent *mygo.Window) {
	a.SaveImagePreferredWithScale(img, pngBytes, 1, parent)
}

// SaveImagePreferredWithScale saves img like SaveImagePreferred, lazily embedding Retina/HiDPI
// PNG pHYs metadata from scale only when encoding PNG output (so the Save dialog opens immediately).
func (a *App) SaveImagePreferredWithScale(img *image.RGBA, pngBytes []byte, scale float64, parent *mygo.Window) {
	if img == nil {
		return
	}
	if a.QuickSave() {
		path, err := a.QuickSaveImageWithScale(img, pngBytes, scale)
		if err != nil {
			a.NotifyToast("快速保存失败")
			return
		}
		a.NotifyToast("已快速保存 " + filepath.Base(path))
		return
	}
	a.SaveImageWithDialogPNGScale(img, pngBytes, scale, parent)
}

func uniqueSavePath(dir, suffix, ext string) string {
	stamp := time.Now().Format("20060102_150405")
	path := filepath.Join(dir, fmt.Sprintf("Koma_%s%s%s", stamp, suffix, ext))
	for i := 1; i < 100; i++ {
		if _, err := os.Stat(path); os.IsNotExist(err) {
			break
		}
		path = filepath.Join(dir, fmt.Sprintf("Koma_%s%s_%d%s", stamp, suffix, i, ext))
	}
	return path
}

func (a *App) defaultSavePath(suffix, ext string) string {
	name := fmt.Sprintf("Koma_%s%s%s", time.Now().Format("20060102_150405"), suffix, ext)
	if dir := a.EffectiveSaveDir(); dir != "" {
		return filepath.Join(dir, name)
	}
	return name
}

func encodeImageBytes(img *image.RGBA, pngBytes []byte, scale float64, asJPEG bool) ([]byte, error) {
	if asJPEG {
		return canvas.EncodeJPEG(img, 93)
	}
	if len(pngBytes) > 0 {
		return pngBytes, nil
	}
	return canvas.EncodePNGWithScale(img, scale)
}

// QuickSaveImage encodes and writes img directly into EffectiveSaveDir using the
// configured SaveFormat without prompting for a dialog, returning the written path.
func (a *App) QuickSaveImage(img *image.RGBA, pngBytes []byte) (string, error) {
	return a.QuickSaveImageWithScale(img, pngBytes, 1)
}

// QuickSaveImageWithScale writes img directly to EffectiveSaveDir, embedding PNG DPI metadata from scale.
func (a *App) QuickSaveImageWithScale(img *image.RGBA, pngBytes []byte, scale float64) (string, error) {
	if img == nil {
		return "", fmt.Errorf("koma: nil image")
	}
	dir := a.EffectiveSaveDir()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	isJPEG := a.SaveFormat() == SaveFormatJPEG
	ext := ".png"
	if isJPEG {
		ext = ".jpg"
	}
	savePath := uniqueSavePath(dir, "", ext)
	encoded, err := encodeImageBytes(img, pngBytes, scale, isJPEG)
	if err != nil {
		return "", err
	}
	if err := os.WriteFile(savePath, encoded, 0o644); err != nil {
		return "", err
	}
	return savePath, nil
}

// SaveImageWithDialogPNG opens a native Save dialog and writes PNG (reusing
// pre-encoded pngBytes when provided to avoid duplicate encoding) or JPEG.
func (a *App) SaveImageWithDialogPNG(img *image.RGBA, pngBytes []byte, parent *mygo.Window) {
	a.SaveImageWithDialogPNGScale(img, pngBytes, 1, parent)
}

// SaveImageWithDialogPNGScale opens a native Save dialog and lazily encodes PNG with scale DPI if needed.
func (a *App) SaveImageWithDialogPNGScale(img *image.RGBA, pngBytes []byte, scale float64, parent *mygo.Window) {
	if img == nil {
		return
	}
	pngFilter := mygo.FileFilter{Name: "PNG 图片", Extensions: []string{"png"}}
	jpgFilter := mygo.FileFilter{Name: "JPEG 图片", Extensions: []string{"jpg", "jpeg"}}
	ext := ".png"
	filters := []mygo.FileFilter{pngFilter, jpgFilter}
	if a.SaveFormat() == SaveFormatJPEG {
		ext = ".jpg"
		filters = []mygo.FileFilter{jpgFilter, pngFilter}
	}
	savePath, err := mygo.Dialog.Save(mygo.SaveDialogOptions{
		Parent:      parent,
		Title:       "保存截图",
		DefaultPath: a.defaultSavePath("", ext),
		Filters:     filters,
	})
	if err != nil || savePath == "" {
		return
	}
	if filepath.Ext(savePath) == "" {
		savePath += ext
	}
	chosenExt := strings.ToLower(filepath.Ext(savePath))
	encoded, err := encodeImageBytes(img, pngBytes, scale, chosenExt == ".jpg" || chosenExt == ".jpeg")
	if err != nil {
		a.NotifyToast("图片编码失败")
		return
	}
	if err := os.WriteFile(savePath, encoded, 0o644); err != nil {
		a.NotifyToast("写入文件失败")
		return
	}
	a.NotifyToast("已保存 " + filepath.Base(savePath))
}

// QuickSaveHDR encodes and writes a cropped HDRFrame directly into EffectiveSaveDir
// as a lossless 16-bit BT.2020 PQ PNG (with cICP chunk) without a save dialog.
func (a *App) QuickSaveHDR(hdr *winapi.HDRFrame) (string, error) {
	if hdr == nil {
		return "", fmt.Errorf("koma: nil HDR frame")
	}
	dir := a.EffectiveSaveDir()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	savePath := uniqueSavePath(dir, "_HDR", ".png")
	encoded, err := winapi.EncodeHDRPNG(hdr, image.Rectangle{})
	if err != nil {
		return "", err
	}
	if err := os.WriteFile(savePath, encoded, 0o644); err != nil {
		return "", err
	}
	return savePath, nil
}

// SaveHDRPreferred saves a cropped HDRFrame as a lossless 16-bit BT.2020 PQ PNG
// (silently when QuickSave is enabled, or via the native Save dialog otherwise).
func (a *App) SaveHDRPreferred(hdr *winapi.HDRFrame, parent *mygo.Window) {
	if hdr == nil {
		return
	}
	if a.QuickSave() {
		path, err := a.QuickSaveHDR(hdr)
		if err != nil {
			a.NotifyToast("HDR 原图快速保存失败")
			return
		}
		a.NotifyToast("已保存无损 HDR 原图 " + filepath.Base(path))
		return
	}
	savePath, err := mygo.Dialog.Save(mygo.SaveDialogOptions{
		Parent:      parent,
		Title:       "保存无损 HDR 原图",
		DefaultPath: a.defaultSavePath("_HDR", ".png"),
		Filters: []mygo.FileFilter{
			{Name: "HDR 无损图片 (16-bit PQ PNG)", Extensions: []string{"png"}},
		},
	})
	if err != nil || savePath == "" {
		return
	}
	if strings.ToLower(filepath.Ext(savePath)) != ".png" {
		savePath += ".png"
	}
	encoded, err := winapi.EncodeHDRPNG(hdr, image.Rectangle{})
	if err != nil {
		a.NotifyToast("HDR 图片编码失败")
		return
	}
	if err := os.WriteFile(savePath, encoded, 0o644); err != nil {
		a.NotifyToast("写入文件失败")
		return
	}
	a.NotifyToast("已保存无损 HDR 原图 " + filepath.Base(savePath))
}

// NotifyToast shows a calm floating Liquid Glass toast inside Studio when Studio
// is visible and focused, or falls back to the transient global Liquid Glass HUD
// pill on the active monitor when Studio is hidden or in the background.
func (a *App) NotifyToast(msg string) {
	a.mu.Lock()
	w := a.editorWin
	hidden := a.editorHidden
	a.mu.Unlock()
	if w != nil && !hidden && w.IsFocused() {
		w.Update(func() {
			a.editor.SetToast(msg)
		})
		return
	}
	if a.toastHUD != nil {
		a.toastHUD.Show(msg)
	}
}

// ShowGlobalToastColor displays a transient global Liquid Glass HUD pill with a
// live color swatch on the active monitor (used by overlay color picking so feedback
// is always visible regardless of whether Studio is open in the background).
func (a *App) ShowGlobalToastColor(msg string, col ui.Color) {
	if a == nil {
		return
	}
	if a.toastHUD != nil {
		a.toastHUD.ShowColor(msg, col)
	}
}

func decodeImageRGBA(data []byte) *image.RGBA {
	if len(data) == 0 {
		return nil
	}
	img, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return nil
	}
	if r, ok := img.(*image.RGBA); ok && r.Bounds().Min == (image.Point{}) && r.Stride == 4*r.Bounds().Dx() {
		return r
	}
	return toRGBA(img)
}

func toRGBA(src image.Image) *image.RGBA {
	if src == nil {
		return nil
	}
	if r, ok := src.(*image.RGBA); ok {
		return canvas.CloneRGBA(r)
	}
	b := src.Bounds()
	dst := image.NewRGBA(image.Rect(0, 0, b.Dx(), b.Dy()))
	draw.Draw(dst, dst.Bounds(), src, b.Min, draw.Src)
	return dst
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

func (a *App) invalidateEditor() {
	a.mu.Lock()
	w := a.editorWin
	a.mu.Unlock()
	if w != nil {
		w.Update(func() {})
	}
}

func sleepMs(ms int) {
	time.Sleep(time.Duration(ms) * time.Millisecond)
}
