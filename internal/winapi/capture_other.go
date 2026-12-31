//go:build !windows && !darwin

package winapi

import (
	"errors"
	"image"
)

func ListMonitors() []Monitor               { return nil }
func VirtualDesktopBounds() image.Rectangle { return image.Rectangle{} }
func CaptureRect(image.Rectangle) (*image.RGBA, error) {
	return nil, errors.New("unsupported platform")
}
func CaptureRectAuto(image.Rectangle) (*image.RGBA, error) {
	return nil, errors.New("unsupported platform")
}
func CaptureMonitor(Monitor) (MonitorCapture, error) {
	return MonitorCapture{}, errors.New("unsupported platform")
}
func CaptureAllMonitors() ([]MonitorCapture, error) { return nil, errors.New("unsupported platform") }
func CaptureActiveMonitor() (*image.RGBA, Monitor, error) {
	return nil, Monitor{}, errors.New("unsupported platform")
}
func CaptureActiveMonitorWithWindow() (*image.RGBA, Monitor, WindowInfo, error) {
	return nil, Monitor{}, WindowInfo{}, errors.New("unsupported platform")
}
func ListVisibleWindows() []WindowInfo                         { return nil }
func ForegroundWindowInfo() WindowInfo                         { return WindowInfo{} }
func EnumChildWindowRects(uintptr, image.Rectangle) []SnapRect { return nil }
func NewElementProber() *ElementProber                         { return nil }

type ElementProber struct{}

func (*ElementProber) CollectShallow(uintptr, image.Rectangle) []SnapRect          { return nil }
func (*ElementProber) ProbePoint(uintptr, image.Rectangle, image.Point) []SnapRect { return nil }
func (*ElementProber) Close()                                                      {}
func TrimWorkingSet()                                                              {}

const WheelDelta = 120

type ScreenGrabber struct{}

func NewScreenGrabber(image.Rectangle) (*ScreenGrabber, error) {
	return nil, errors.New("unsupported platform")
}
func (*ScreenGrabber) GrabInto(*image.RGBA) (*image.RGBA, error) {
	return nil, errors.New("unsupported platform")
}
func (*ScreenGrabber) ResetSessionPeak()      {}
func (*ScreenGrabber) Close()                 {}
func ScrollWindowAt(int, int, int, bool) bool { return false }
func ActivateWindowAt(int, int) bool          { return false }
func GetCursorPosPx() (int, int, bool)        { return 0, 0, false }
func IsEscapePressed() bool                   { return false }
func SupportsRoundedWindowShadow() bool      { return false }
func ConfigurePinWindow(uintptr, bool, bool) {}
