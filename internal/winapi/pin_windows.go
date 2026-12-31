//go:build windows

package winapi

import "unsafe"

var (
	procDwmSetWindowAttribute        = dwmapi.NewProc("DwmSetWindowAttribute")
	procDwmExtendFrameIntoClientArea = dwmapi.NewProc("DwmExtendFrameIntoClientArea")
	procSetWindowPos                 = user32.NewProc("SetWindowPos")
)

const (
	dwmwaNCRenderingPolicy = 2
	dwmncrpUseWindowStyle  = 0
	dwmncrpDisabled        = 1

	dwmwaBorderColor = 34
	dwmColorNone     = 0xFFFFFFFE

	swpNoSize       = 0x0001
	swpNoMove       = 0x0002
	swpNoZOrder     = 0x0004
	swpNoActivate   = 0x0010
	swpFrameChanged = 0x0020
)

type dwmMargins struct {
	Left, Right, Top, Bottom int32
}

type pinDWMConfig struct {
	ncPolicy        uint32
	setWin11Attrs   bool
	cornerPref      uint32
	borderColor     uint32
	extendTopMargin int32
}

// SupportsRoundedWindowShadow reports whether the host OS natively rounds DWM
// non-client window frames and shadows (Windows 11 Build 22000+). On Windows 10,
// DWM only draws square frames/shadows and cannot hide its 1px border, so rounded
// pins must disable DWM NC rendering and rely on DirectComposition alpha corners.
func SupportsRoundedWindowShadow() bool {
	return isWindows11OrLater()
}

func resolvePinDWMConfig(rounded, shadow, win11 bool) pinDWMConfig {
	// Windows 10 DWM ignores DWMWA_WINDOW_CORNER_PREFERENCE and DWMWA_BORDER_COLOR.
	// Keeping DWM non-client rendering on a GPU-rounded transparent pin exposes square
	// 1px DWM borders and square drop-shadow corners in the four alpha=0 corner triangles.
	useDWMShadow := shadow && (!rounded || win11)
	cfg := pinDWMConfig{
		ncPolicy: dwmncrpDisabled,
	}
	if useDWMShadow {
		// Use DWMNCRP_USEWINDOWSTYLE (0) instead of forcing DWMNCRP_ENABLED (2)
		// so DWM honors the HWND's WS_OVERLAPPEDWINDOW + WM_NCCALCSIZE client insets.
		cfg.ncPolicy = dwmncrpUseWindowStyle
	}
	if win11 {
		cfg.setWin11Attrs = true
		cfg.cornerPref = dwmwcpDoNotRound
		if rounded && shadow {
			cfg.cornerPref = dwmwcpRound
		}
		cfg.borderColor = dwmColorNone
		if useDWMShadow {
			cfg.extendTopMargin = 1
		}
	}
	return cfg
}

// ConfigurePinWindow updates DWM non-client shadow, corner rounding, and border
// suppression live on a DirectComposition (WS_EX_NOREDIRECTIONBITMAP) Pin HWND
// while keeping WS_THICKFRAME 8-direction interactive resize borders active.
func ConfigurePinWindow(hwnd uintptr, rounded, shadow bool) {
	if hwnd == 0 {
		return
	}
	cfg := resolvePinDWMConfig(rounded, shadow, isWindows11OrLater())

	procDwmSetWindowAttribute.Call(hwnd, dwmwaNCRenderingPolicy, uintptr(unsafe.Pointer(&cfg.ncPolicy)), 4)

	if cfg.setWin11Attrs {
		procDwmSetWindowAttribute.Call(hwnd, dwmwaWindowCornerPreference, uintptr(unsafe.Pointer(&cfg.cornerPref)), 4)

		// Suppress Windows 11's non-client 1px DWM border (and user accent border) so
		// PinStyleCard draws only its concentric optical rim and PinStyleShadow /
		// PinStyleSeamless render zero border pixels.
		procDwmSetWindowAttribute.Call(hwnd, dwmwaBorderColor, uintptr(unsafe.Pointer(&cfg.borderColor)), 4)
	}

	m := dwmMargins{Top: cfg.extendTopMargin}
	procDwmExtendFrameIntoClientArea.Call(hwnd, uintptr(unsafe.Pointer(&m)))

	if vis, _, _ := procIsWindowVisible.Call(hwnd); vis != 0 {
		procSetWindowPos.Call(hwnd, 0, 0, 0, 0, 0, swpNoMove|swpNoSize|swpNoZOrder|swpNoActivate|swpFrameChanged)
	}
}
