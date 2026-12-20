package winapi

import (
	"errors"
	"image"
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
	Bounds       image.Rectangle
	CornerRadius int  // logical DIP corner radius detected via DWM (0, 4, or 8)
	Maximized    bool // true when the window is maximized (square corners)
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
