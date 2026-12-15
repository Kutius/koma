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
