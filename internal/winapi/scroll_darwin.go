//go:build darwin

package winapi

import (
	"fmt"
	"image"
	"sync"

	"github.com/ebitengine/purego/objc"
)

const WheelDelta = 120

// ScreenGrabber caches ScreenCaptureKit shareable content and resolved display geometry
// for repeated low-overhead captures of a fixed physical rectangle during live scrolling capture.
type ScreenGrabber struct {
	mu     sync.Mutex
	rect   image.Rectangle
	relPx  image.Rectangle
	cgR    cgRect
	geo    darwinMonitorGeo
	hasGeo bool
	sc     *sckContent
	closed bool
}

func NewScreenGrabber(rect image.Rectangle) (*ScreenGrabber, error) {
	rect = rect.Canon()
	if rect.Dx() <= 0 || rect.Dy() <= 0 {
		return nil, fmt.Errorf("winapi: invalid grabber rect %v", rect)
	}
	if !HasScreenCapturePermission() {
		return nil, ErrScreenCapturePermissionDenied
	}
	g := &ScreenGrabber{rect: rect}
	if cgR, geo, ok := physRectToCG(snapshotMonitors(), rect); ok {
		g.cgR = cgR
		g.geo = geo
		g.relPx = rect.Sub(geo.mon.Bounds.Min)
		g.hasGeo = true
	}
	if sckAvailable() {
		if sc, err := fetchSCKShareableContent(); err == nil {
			g.sc = sc
		}
	}
	return g, nil
}

func (g *ScreenGrabber) ResetSessionPeak() {}

func (g *ScreenGrabber) GrabInto(dst *image.RGBA) (*image.RGBA, error) {
	if g == nil {
		return nil, fmt.Errorf("winapi: ScreenGrabber is nil")
	}
	g.mu.Lock()
	if g.closed {
		g.mu.Unlock()
		return nil, fmt.Errorf("winapi: ScreenGrabber is closed")
	}
	rect, relPx, cgR, geo, hasGeo, sc := g.rect, g.relPx, g.cgR, g.geo, g.hasGeo, g.sc
	retained := sc != nil && sc.retain()
	g.mu.Unlock()
	if retained {
		defer sc.release()
	}

	if hasGeo {
		if retained {
			if img, err := captureWithSCK(sc, uint32(geo.mon.Handle), geo.mon.Bounds.Dx(), geo.mon.Bounds.Dy(), &relPx, dst); err == nil && img != nil {
				return img, nil
			}
		}
		return captureRectCG(cgR, geo, dst)
	}
	return captureRectInto(rect, sc, dst)
}

func (g *ScreenGrabber) Close() {
	if g == nil {
		return
	}
	g.mu.Lock()
	if g.closed {
		g.mu.Unlock()
		return
	}
	g.closed = true
	sc := g.sc
	g.sc = nil
	g.mu.Unlock()
	if sc != nil {
		sc.release()
	}
}

// ScrollWindowAt synthesizes a native macOS scroll wheel event over the target window
// at physical pixel coordinate (screenPxX, screenPxY).
func ScrollWindowAt(screenPxX, screenPxY, wheelDelta int, useSendInput bool) bool {
	initDarwinLibs()
	if (cgEventCreateScrollWheelEvent2 == nil && cgEventCreateScrollWheelEvent == nil) || cgEventPost == nil {
		return false
	}
	geos := snapshotMonitors()
	cgX, cgY, _, ok := physPointToCG(geos, screenPxX, screenPxY)
	if !ok {
		return false
	}
	// Only warp the cursor when it is not already over the target point, avoiding
	// repeated macOS local-event-suppression intervals during rhythmic auto-scroll.
	if useSendInput && cgWarpMouseCursorPosition != nil {
		needWarp := true
		if curX, curY, hasCur := GetCursorPosPx(); hasCur {
			dx, dy := curX-screenPxX, curY-screenPxY
			if dx >= -24 && dx <= 24 && dy >= -24 && dy <= 24 {
				needWarp = false
			}
		}
		if needWarp {
			cgWarpMouseCursorPosition(cgPoint{X: cgX, Y: cgY})
		}
	}
	// Map Windows WheelDelta (120 per detent, negative = scroll down) to crisp macOS pixel scroll.
	pixels := int32(wheelDelta) * 40 / WheelDelta
	if pixels == 0 {
		if wheelDelta < 0 {
			pixels = -20
		} else if wheelDelta > 0 {
			pixels = 20
		}
	}
	var ev uintptr
	if cgEventCreateScrollWheelEvent2 != nil {
		ev = cgEventCreateScrollWheelEvent2(0, kCGScrollEventUnitPixel, 1, pixels, 0, 0)
	} else {
		ev = cgEventCreateScrollWheelEvent(0, kCGScrollEventUnitPixel, 1, pixels)
	}
	if ev == 0 {
		return false
	}
	defer cfRelease(ev)
	cgEventPost(kCGHIDEventTap, ev)
	return true
}

// ActivateWindowAt brings the application owning the window under (screenPxX, screenPxY)
// to the foreground so manual or automatic scrolling targets it immediately.
func ActivateWindowAt(screenPxX, screenPxY int) bool {
	initDarwinLibs()
	geos := snapshotMonitors()
	cgX, cgY, _, ok := physPointToCG(geos, screenPxX, screenPxY)
	if !ok {
		return false
	}
	pid, found := findTopmostWindowPIDAtCG(cgX, cgY)
	if !found || pid <= 0 {
		return false
	}
	activated := false
	withAutoreleasePool(func() {
		cls := objc.ID(objc.GetClass("NSRunningApplication"))
		if cls == 0 {
			return
		}
		app := cls.Send(objc.RegisterName("runningApplicationWithProcessIdentifier:"), uintptr(pid))
		if app == 0 {
			return
		}
		// NSApplicationActivateIgnoringOtherApps = 1 << 1
		activated = app.Send(objc.RegisterName("activateWithOptions:"), uintptr(2)) != 0
	})
	return activated
}

// GetCursorPosPx returns the current mouse cursor location in Koma's virtual-pixel space.
func GetCursorPosPx() (x, y int, ok bool) {
	initDarwinLibs()
	if cgEventCreate == nil || cgEventGetLocation == nil {
		return 0, 0, false
	}
	ev := cgEventCreate(0)
	if ev == 0 {
		return 0, 0, false
	}
	pt := cgEventGetLocation(ev)
	cfRelease(ev)

	p, mapped := cgPointToPhys(snapshotMonitors(), pt.X, pt.Y)
	if !mapped {
		return 0, 0, false
	}
	return p.X, p.Y, true
}

// IsEscapePressed polls the global macOS hardware/session state for the Escape key.
func IsEscapePressed() bool {
	initDarwinLibs()
	if cgEventSourceKeyState == nil {
		return false
	}
	return cgEventSourceKeyState(kCGEventSourceStateCombinedSessionState, kVK_Escape)
}
