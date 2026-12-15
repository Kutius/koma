//go:build !darwin

package winapi

const (
	ScreenCaptureSettingsURL = ""
	AccessibilitySettingsURL = ""
)

// HasScreenCapturePermission reports whether the OS allows capturing other apps' windows.
func HasScreenCapturePermission() bool { return true }

// RequestScreenCapturePermission triggers the OS screen-capture permission prompt when supported.
func RequestScreenCapturePermission() bool { return true }

// HasAccessibilityPermission reports whether the OS allows querying UI automation elements
// and synthesizing global input events.
func HasAccessibilityPermission() bool { return true }

// RequestAccessibilityPermission prompts the user to grant accessibility permission when supported.
func RequestAccessibilityPermission() bool { return true }

// HasScreenCaptureKit reports whether macOS 14+ ScreenCaptureKit screenshot capture is active.
func HasScreenCaptureKit() bool { return false }

// RefreshDisplayMetadata refreshes cached platform display metadata on the main thread when applicable.
func RefreshDisplayMetadata() {}
