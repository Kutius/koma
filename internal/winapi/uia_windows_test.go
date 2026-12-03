//go:build windows

package winapi

import (
	"image"
	"sync"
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

func TestElementProberCoalescesBurstAndClosesCleanly(t *testing.T) {
	prober := NewElementProber()
	if prober == nil {
		t.Fatalf("expected non-nil ElementProber on Windows")
	}
	wins := ListVisibleWindows()
	if len(wins) == 0 {
		prober.Close()
		<-prober.doneCh
		t.Skip("no visible windows available")
	}
	w := wins[0]
	var wg sync.WaitGroup
	// Fire a burst of concurrent ProbePoint requests; coalescing must ensure no
	// caller deadlocks and Close() shuts down promptly without draining a backlog.
	for i := 0; i < 16; i++ {
		wg.Add(1)
		pt := image.Pt(
			w.Bounds.Min.X+(w.Bounds.Dx()*(i+1))/18,
			w.Bounds.Min.Y+(w.Bounds.Dy()*(i+1))/18,
		)
		go func(p image.Point) {
			defer wg.Done()
			_ = prober.ProbePoint(w.Handle, w.Bounds, p)
		}(pt)
	}
	time.Sleep(15 * time.Millisecond)
	prober.Close()

	done := make(chan struct{})
	go func() {
		wg.Wait()
		<-prober.doneCh
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatalf("ElementProber burst callers or COM worker failed to exit after Close()")
	}
}
