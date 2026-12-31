//go:build darwin

package winapi

import "github.com/ebitengine/purego/objc"

// SupportsRoundedWindowShadow reports whether the host OS natively casts
// rounded window shadows matching rounded content corners (always true on macOS).
func SupportsRoundedWindowShadow() bool {
	return true
}

// ConfigurePinWindow updates AppKit NSWindow shadow and CALayer corner clipping
// live on the main thread.
func ConfigurePinWindow(hwnd uintptr, rounded, shadow bool) {
	if hwnd == 0 {
		return
	}
	withAutoreleasePool(func() {
		win := objc.ID(hwnd)
		hasSh := uintptr(0)
		if shadow {
			hasSh = 1
		}
		win.Send(sel("setHasShadow:"), hasSh)
		if cv := win.Send(sel("contentView")); cv != 0 {
			cv.Send(sel("setWantsLayer:"), uintptr(1))
			if layer := cv.Send(sel("layer")); layer != 0 && objcMsgSetFloat64 != nil {
				rad := 0.0
				mask := uintptr(0)
				if rounded {
					rad = 11.0
					mask = 1
				}
				objcMsgSetFloat64(layer, sel("setCornerRadius:"), rad)
				if rounded && objcRespondsTo(layer, "setCornerCurve:") {
					layer.Send(sel("setCornerCurve:"), nsString("continuous"))
				}
				layer.Send(sel("setMasksToBounds:"), mask)
			}
		}
		win.Send(sel("invalidateShadow"))
	})
}
