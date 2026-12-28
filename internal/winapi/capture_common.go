package winapi

import (
	"errors"
	"image"
	"strings"
)

// ErrScreenCapturePermissionDenied indicates OS screen-recording permission has not been granted.
var ErrScreenCapturePermissionDenied = errors.New("需要授予「屏幕录制」权限才能截取屏幕")

// Monitor describes a physical display on Windows.
type Monitor struct {
	Handle       uintptr
	DeviceName   string
	Bounds       image.Rectangle
	Work         image.Rectangle
	DPI          int
	Scale        float64
	Primary      bool
	HDREnabled   bool
	SDRWhiteNits float32
}

// MonitorCapture holds the frozen full-resolution capture of a single monitor.
type MonitorCapture struct {
	Monitor Monitor
	Image   *image.RGBA
	HDR     *HDRFrame
}

// WindowInfo describes a visible top-level desktop window in physical pixel
// coordinates (top-most first in z-order).
type WindowInfo struct {
	Handle       uintptr
	Title        string
	AppName      string // human-readable process / owner application name (e.g. "Code", "Chrome", "BlackMythWukong")
	IsGame       bool   // true when the executable resides in a game library or engine shipping binary path
	Bounds       image.Rectangle
	CornerRadius int  // logical DIP corner radius detected via DWM (0, 4, or 8)
	Maximized    bool // true when the window is maximized (square corners)
}

// ResolveSourceWindowInfo identifies the top-most visible window that best explains
// a captured screen rectangle (preferring the front-most window covering its center,
// or the window with the largest intersection area).
func ResolveSourceWindowInfo(wins []WindowInfo, rect image.Rectangle) (WindowInfo, bool) {
	rect = rect.Canon()
	if len(wins) == 0 || rect.Empty() {
		return WindowInfo{}, false
	}
	center := image.Pt((rect.Min.X+rect.Max.X)/2, (rect.Min.Y+rect.Max.Y)/2)
	selArea := int64(rect.Dx()) * int64(rect.Dy())
	var best WindowInfo
	var bestArea int64
	for _, w := range wins {
		inter := w.Bounds.Intersect(rect)
		if inter.Empty() {
			continue
		}
		area := int64(inter.Dx()) * int64(inter.Dy())
		if center.In(w.Bounds) && area*4 >= selArea {
			return w, true
		}
		if area > bestArea {
			bestArea = area
			best = w
		}
	}
	if bestArea > 0 {
		return best, true
	}
	return WindowInfo{}, false
}

// ResolveSourceWindow returns the AppName and Title of the best-matching window for rect.
func ResolveSourceWindow(wins []WindowInfo, rect image.Rectangle) (appName, title string) {
	if w, ok := ResolveSourceWindowInfo(wins, rect); ok {
		return w.AppName, w.Title
	}
	return "", ""
}

// ParseProcessImagePath extracts a clean human-readable application/game name and
// detects whether fullPath belongs to a PC/Mac game library or engine shipping binary
// (e.g. Steam steamapps/common/<Game>, Epic Games/<Game>, XboxGames/<Game>, GOG, WeGame,
// HoYoPlay, Riot Games, Battle.net, or Unreal *-Win64-Shipping.exe).
func ParseProcessImagePath(fullPath string) (appName string, isGame bool) {
	norm := strings.ReplaceAll(strings.TrimSpace(fullPath), `\`, "/")
	if norm == "" {
		return "", false
	}
	parts := strings.Split(norm, "/")
	base := parts[len(parts)-1]
	if idx := strings.LastIndexByte(base, '.'); idx > 0 {
		ext := base[idx:]
		if strings.EqualFold(ext, ".exe") || strings.EqualFold(ext, ".app") {
			base = base[:idx]
		}
	}
	base = strings.TrimSpace(base)
	lowNorm := strings.ToLower(norm)
	lowBase := strings.ToLower(base)

	// Unreal Engine shipping executables (e.g. "b1-Win64-Shipping", "Palworld-WinGDK-Shipping")
	isShippingBin := false
	for _, suf := range []string{"-win64-shipping", "-wingdk-shipping", "-win32-shipping"} {
		if strings.HasSuffix(lowBase, suf) {
			isGame = true
			isShippingBin = true
			trimmed := strings.TrimSpace(base[:len(base)-len(suf)])
			if len(trimmed) >= 3 {
				base = trimmed
				lowBase = strings.ToLower(base)
			}
			break
		}
	}

	// Extract canonical game folder from well-known launcher library roots.
	libraryRoots := []struct {
		marker string
		offset int // segments after last marker segment where <GameFolder> lives
	}{
		{"/steamapps/common/", 0},
		{"/epic games/", 0},
		{"/xboxgames/", 0},
		{"/gog galaxy/games/", 0},
		{"/wegameapps/rail_apps/", 0},
		{"/ubisoft game launcher/games/", 0},
		{"/ea games/", 0},
	}
	var folderGame string
	for _, root := range libraryRoots {
		if idx := strings.Index(lowNorm, root.marker); idx >= 0 {
			rest := norm[idx+len(root.marker):]
			if segEnd := strings.IndexByte(rest, '/'); segEnd > 0 {
				folderGame = strings.TrimSpace(rest[:segEnd])
			} else {
				folderGame = strings.TrimSpace(rest)
			}
			if !isNonGameSteamTool(folderGame) && !isLauncherOrHelperBinary(lowBase) {
				isGame = true
			}
			break
		}
	}
	if !isGame {
		for _, hint := range []string{
			"/riot games/", "/battle.net/", "/hoyoplay/", "/genshin impact/",
			"/star rail/", "/honkai impact", "/zenlesszonezero", "/wuthering waves/",
			"/minecraft",
		} {
			if strings.Contains(lowNorm, hint) && !isLauncherOrHelperBinary(lowBase) {
				isGame = true
				break
			}
		}
	}

	// Prefer the launcher's clean game directory name when the binary name is generic or cryptic
	// (e.g. "b1-Win64-Shipping.exe" -> "BlackMythWukong", "Client-Win64-Shipping.exe" -> "Wuthering Waves").
	if folderGame != "" && isGame {
		if isShippingBin || len(base) <= 3 || isGenericGameBinary(lowBase) {
			return folderGame, true
		}
	}
	return base, isGame
}

func isGenericGameBinary(lowBase string) bool {
	switch lowBase {
	case "game", "client", "main", "start", "play", "app", "shipping", "win64", "executable":
		return true
	}
	return false
}

func isLauncherOrHelperBinary(lowBase string) bool {
	for _, k := range []string{"launcher", "unins", "crashreport", "updater", "helper", "setup", "install"} {
		if strings.Contains(lowBase, k) {
			return true
		}
	}
	return false
}

func isNonGameSteamTool(folder string) bool {
	low := strings.ToLower(strings.TrimSpace(folder))
	if low == "launcher" || strings.HasSuffix(low, " launcher") {
		return true
	}
	for _, tool := range []string{
		"wallpaper_engine", "wallpaper engine", "steamworks shared", "proton",
		"steamvr", "obs studio", "aseprite", "blender", "godot", "lossless scaling",
		"epic games launcher", "directx",
	} {
		if strings.Contains(low, tool) {
			return true
		}
	}
	return false
}

const (
	wsExTransparent = 0x00000020
	wsExToolWindow  = 0x00000080
	wsExNoActivate  = 0x08000000
)

// shouldSkipWindowExStyle reports whether a Win32 top-level window's GWL_EXSTYLE
// identifies a non-interactive overlay (click-through transparent layer such as a
// desktop pet / lyrics HUD, or a non-activating tool ghost) that must not steal
// smart window snapping from real windows underneath.
func shouldSkipWindowExStyle(exStyle uintptr) bool {
	if (exStyle & wsExTransparent) != 0 {
		return true
	}
	return (exStyle&wsExToolWindow) != 0 && (exStyle&wsExNoActivate) != 0
}
