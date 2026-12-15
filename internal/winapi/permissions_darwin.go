//go:build darwin

package winapi

import (
	"unsafe"

	"github.com/ebitengine/purego"
)

const (
	ScreenCaptureSettingsURL = "x-apple.systempreferences:com.apple.preference.security?Privacy_ScreenCapture"
	AccessibilitySettingsURL = "x-apple.systempreferences:com.apple.preference.security?Privacy_Accessibility"
)

// HasScreenCapturePermission reports whether macOS Screen Recording permission is granted.
func HasScreenCapturePermission() bool {
	initDarwinLibs()
	if cgPreflightScreenCaptureAccess == nil {
		return true
	}
	return cgPreflightScreenCaptureAccess()
}

// RequestScreenCapturePermission triggers macOS's Screen Recording permission prompt.
func RequestScreenCapturePermission() bool {
	initDarwinLibs()
	if cgRequestScreenCaptureAccess == nil {
		return true
	}
	return cgRequestScreenCaptureAccess()
}

// HasAccessibilityPermission reports whether macOS Accessibility permission is granted
// (required for AXUIElement internal control snapping and global scroll synthesis).
func HasAccessibilityPermission() bool {
	initDarwinLibs()
	if axIsProcessTrusted == nil {
		return false
	}
	return axIsProcessTrusted()
}

// RequestAccessibilityPermission prompts macOS to register Koma in Privacy & Security -> Accessibility.
func RequestAccessibilityPermission() bool {
	initDarwinLibs()
	if axIsProcessTrustedWithOptions == nil {
		return HasAccessibilityPermission()
	}
	if axTrustedCheckOptionPrompt == 0 || cfBooleanTrue == 0 {
		return HasAccessibilityPermission()
	}
	keys := [1]uintptr{axTrustedCheckOptionPrompt}
	vals := [1]uintptr{cfBooleanTrue}
	dict := cfDictionaryCreate(0, unsafe.Pointer(&keys[0]), unsafe.Pointer(&vals[0]), 1, cfTypeDictionaryKeyCallBacks, cfTypeDictionaryValueCallBacks)
	if dict == 0 {
		return HasAccessibilityPermission()
	}
	defer cfRelease(dict)
	return axIsProcessTrustedWithOptions(dict)
}

var (
	cgPreflightScreenCaptureAccess func() bool
	cgRequestScreenCaptureAccess   func() bool
	axIsProcessTrusted             func() bool
	axIsProcessTrustedWithOptions  func(options uintptr) bool
	axTrustedCheckOptionPrompt     uintptr
)

func initDarwinPermissions(libCG, libAS uintptr) {
	if p, err := purego.Dlsym(libCG, "CGPreflightScreenCaptureAccess"); err == nil {
		purego.RegisterFunc(&cgPreflightScreenCaptureAccess, p)
	}
	if p, err := purego.Dlsym(libCG, "CGRequestScreenCaptureAccess"); err == nil {
		purego.RegisterFunc(&cgRequestScreenCaptureAccess, p)
	}
	if p, err := purego.Dlsym(libAS, "AXIsProcessTrusted"); err == nil {
		purego.RegisterFunc(&axIsProcessTrusted, p)
	}
	if p, err := purego.Dlsym(libAS, "AXIsProcessTrustedWithOptions"); err == nil {
		purego.RegisterFunc(&axIsProcessTrustedWithOptions, p)
	}
	if p, err := purego.Dlsym(libAS, "kAXTrustedCheckOptionPrompt"); err == nil && p != 0 {
		axTrustedCheckOptionPrompt = *(*uintptr)(*(*unsafe.Pointer)(unsafe.Pointer(&p)))
	}
}
