//go:build !darwin

package app

import (
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"koma/internal/icons"
)

const (
	isMacOS = false

	primaryMod        = ui.Ctrl
	primaryModAcc     = "Ctrl"
	primaryModLabel   = "Ctrl"
	primaryModPrefix  = "Ctrl+"
	redoShortcutLabel = "Ctrl+Y"
	redoShortLabel    = "Y"
	altModLabel       = "Alt"
	shortcutsHelpKey  = "F1"
	deleteKeyLabel    = "Delete"
	enterKeyLabel     = "Enter"
	shiftKeyPrefix    = "Shift+"
	platformOSName    = "Windows"
	traySurfaceName   = "托盘"

	DefaultHotkeyArea      = "Ctrl+Shift+A"
	DefaultHotkeyLong      = "Ctrl+Shift+L"
	DefaultHotkeyOCR       = "Ctrl+Shift+O"
	DefaultHotkeyTranslate = "Ctrl+Shift+T"
	DefaultHotkeyFull      = "Ctrl+Shift+S"
	DefaultHotkeyDelay     = "Ctrl+Shift+D"
	DefaultHotkeyPin       = "Ctrl+Shift+P"
	DefaultHotkeyRepeat    = ""

	DefaultLocalOCR         = "Shift+C"
	DefaultLocalTranslate   = "Shift+T"
	DefaultLocalPin         = "Ctrl+T"
	DefaultLocalLongCapture = "L"
	DefaultLocalEditStudio  = "E"
	DefaultLocalStripFrame  = "F"
	DefaultLocalSmartRedact = "Shift+X"
	DefaultLocalWindowStyle = "W"

	legacyPinAlias = "Ctrl+P"
)

func matchPrimaryShortcut(c *ui.Context, key ui.Key) bool {
	return c.Shortcut(ui.Ctrl, key)
}

func matchRedoShortcut(c *ui.Context) bool {
	return c.Shortcut(ui.Ctrl, ui.KeyY) || c.Shortcut(ui.Ctrl|ui.Shift, ui.KeyZ)
}

func hasPrimaryMod(mods ui.Modifiers) bool {
	return mods&ui.Ctrl != 0
}

func primaryShortcutTip(action, key string) string {
	return action + " (Ctrl+" + key + ")"
}

func macTrafficLightPosition() *mygo.Point                             { return nil }
func configureOverlayWindow(*mygo.Window, mygo.Rectangle)              {}
func configureFloatingWindow(*mygo.Window, bool)                       {}
func configureFloatingWindowBounds(*mygo.Window, bool, mygo.Rectangle) {}
func (a *App) applyPreRunPlatformOptions()                             {}
func (a *App) setupPlatformAppIntegration()                            {}
func (a *App) syncPlatformTrayVisibility()                             {}
func (a *App) syncPlatformDockVisibility()                             {}
func (a *App) refreshPlatformMenus()                                   {}
func (a *App) handleScreenCapturePermissionDenied()                    {}
func openScreenCaptureSettings()                                       {}
func openAccessibilitySettings()                                       {}

func (a *App) setupPlatformTray() {
	iconPNG := icons.AppIconPNG(32)
	tray, err := mygo.NewTray(mygo.TrayOptions{
		ID:      "koma-tray",
		Icon:    iconPNG,
		ToolTip: a.trayTooltip(),
		Menu:    a.buildTrayMenu(),
	})
	if err == nil {
		a.mu.Lock()
		a.tray = tray
		a.mu.Unlock()
		tray.OnClick(func() {
			a.ShowEditor()
		})
	}
}
