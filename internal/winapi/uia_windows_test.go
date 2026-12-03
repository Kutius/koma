//go:build windows

package winapi

import (
	"image"
	"testing"
	"time"
)

func TestUIACOMSessionInitAndClose(t *testing.T) {
	prober := NewElementProber()
	if prober == nil {
		t.Fatalf("expected non-nil ElementProber on Windows")
	}
	// Probe the desktop window handle (always valid on Windows) to exercise COM
	// initialization, CacheRequest, TreeWalker, and clean teardown.
	procGetDesktop := user32.NewProc("GetDesktopWindow")
	desktopHWND, _, _ := procGetDesktop.Call()
	if desktopHWND != 0 {
		bounds := VirtualDesktopBounds()
		if bounds.Empty() {
			bounds = image.Rect(0, 0, 1920, 1080)
		}
		_ = prober.CollectShallow(desktopHWND, bounds)
		_ = prober.ProbePoint(desktopHWND, bounds, image.Pt(bounds.Min.X+100, bounds.Min.Y+100))
	}
	prober.Close()
	select {
	case <-prober.doneCh:
	case <-time.After(2 * time.Second):
		t.Fatalf("ElementProber COM worker thread did not shut down cleanly")
	}
}
