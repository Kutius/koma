//go:build windows

package winapi

import "unsafe"

var (
	procDwmSetWindowAttribute        = dwmapi.NewProc("DwmSetWindowAttribute")
	procDwmExtendFrameIntoClientArea = dwmapi.NewProc("DwmExtendFrameIntoClientArea")
)

const (
	dwmwaNCRenderingPolicy = 2
	dwmncrpDisabled        = 1
	dwmncrpEnabled         = 2

	dwmwaBorderColor = 34
	dwmColorNone     = 0xFFFFFFFE
)

type dwmMargins struct {
	Left, Right, Top, Bottom int32
}

// ConfigurePinWindow updates DWM non-client shadow, corner rounding, and border
// suppression live on a DirectComposition (WS_EX_NOREDIRECTIONBITMAP) Pin HWND
// while keeping WS_THICKFRAME 8-direction interactive resize borders active.
func ConfigurePinWindow(hwnd uintptr, rounded, shadow bool) {
	if hwnd == 0 {
		return
	}
	policy := uint32(dwmncrpDisabled)
	if shadow {
		policy = dwmncrpEnabled
	}
	procDwmSetWindowAttribute.Call(hwnd, dwmwaNCRenderingPolicy, uintptr(unsafe.Pointer(&policy)), 4)

	corner := uint32(dwmwcpDoNotRound)
	if rounded && shadow {
		corner = dwmwcpRound
	}
	procDwmSetWindowAttribute.Call(hwnd, dwmwaWindowCornerPreference, uintptr(unsafe.Pointer(&corner)), 4)

	// Suppress Windows 11's non-client 1px DWM border (and user accent border) so
	// PinStyleCard draws only its concentric optical rim and PinStyleShadow /
	// PinStyleSeamless render zero border pixels.
	border := uint32(dwmColorNone)
	procDwmSetWindowAttribute.Call(hwnd, dwmwaBorderColor, uintptr(unsafe.Pointer(&border)), 4)

	var m dwmMargins
	if shadow && isWindows11OrLater() {
		m.Top = 1
	}
	procDwmExtendFrameIntoClientArea.Call(hwnd, uintptr(unsafe.Pointer(&m)))
}
