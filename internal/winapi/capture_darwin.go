//go:build darwin

package winapi

import (
	"errors"
	"fmt"
	"image"
	"math"
	"os"
	"runtime"
	"sync"
	"time"
	"unsafe"

	"github.com/ebitengine/purego/objc"
)

// cgImageToRGBA renders cgImg into a packed *image.RGBA in sRGB color space with opaque alpha.
func cgImageToRGBA(cgImg uintptr, dst *image.RGBA) (*image.RGBA, error) {
	if cgImg == 0 {
		return nil, errors.New("winapi: nil CGImage")
	}
	w := int(cgImageGetWidth(cgImg))
	h := int(cgImageGetHeight(cgImg))
	if w <= 0 || h <= 0 {
		return nil, fmt.Errorf("winapi: invalid CGImage dimensions %dx%d", w, h)
	}
	dst = reusePackedRGBA(dst, w, h)

	cs := createSRGBColorSpace()
	if cs == 0 {
		return nil, errors.New("winapi: failed to create sRGB CGColorSpace")
	}
	defer cgColorSpaceRelease(cs)

	// Render straight into dst.Pix in standard Go image.RGBA layout (R, G, B, A bytes).
	// kCGImageAlphaNoneSkipLast keeps alpha = 0xFF and avoids premultiplied edge darkening.
	bitmapInfo := uint32(kCGImageAlphaNoneSkipLast | kCGBitmapByteOrder32Big)
	ctx := cgBitmapContextCreate(
		unsafe.Pointer(&dst.Pix[0]),
		uintptr(w), uintptr(h),
		8, uintptr(dst.Stride),
		cs, bitmapInfo,
	)
	if ctx == 0 {
		return nil, errors.New("winapi: CGBitmapContextCreate failed")
	}
	defer cgContextRelease(ctx)

	if cgContextSetBlendMode != nil {
		cgContextSetBlendMode(ctx, kCGBlendModeCopy)
	}
	cgContextDrawImage(ctx, cgRect{Size: cgSize{Width: float64(w), Height: float64(h)}}, cgImg)
	runtime.KeepAlive(dst.Pix)

	// Force alpha=255 for all pixels (CGImageAlphaNoneSkipLast leaves byte 3 undefined on some GPUs).
	pix := dst.Pix
	n := w * h * 4
	for i := 3; i < n; i += 4 {
		pix[i] = 255
	}
	return dst, nil
}

// --- ScreenCaptureKit (macOS 14.0+ SCScreenshotManager) ---

func sckAvailable() bool {
	initDarwinLibs()
	return libSCK != 0 &&
		objc.GetClass("SCShareableContent") != 0 &&
		objc.GetClass("SCScreenshotManager") != 0 &&
		objc.GetClass("SCContentFilter") != 0 &&
		objc.GetClass("SCStreamConfiguration") != 0
}

// HasScreenCaptureKit reports whether macOS 14+ ScreenCaptureKit screenshot capture is active.
func HasScreenCaptureKit() bool {
	return sckAvailable()
}

type sckContent struct {
	mu      sync.Mutex
	content objc.ID // retained SCShareableContent
	refs    int
}

func newSCKContent(id objc.ID) *sckContent {
	return &sckContent{content: id, refs: 1}
}

func (c *sckContent) retain() bool {
	if c == nil {
		return false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.content == 0 || c.refs <= 0 {
		return false
	}
	c.refs++
	return true
}

func (c *sckContent) release() {
	if c == nil {
		return
	}
	c.mu.Lock()
	if c.refs <= 0 || c.content == 0 {
		c.mu.Unlock()
		return
	}
	c.refs--
	var toRelease objc.ID
	if c.refs == 0 {
		toRelease = c.content
		c.content = 0
	}
	c.mu.Unlock()
	if toRelease != 0 {
		toRelease.Send(sel("release"))
	}
}

func sckError(errMsg, fallback string) error {
	if !HasScreenCapturePermission() {
		return ErrScreenCapturePermissionDenied
	}
	if errMsg != "" {
		return errors.New(errMsg)
	}
	return errors.New(fallback)
}

func fetchSCKShareableContent() (*sckContent, error) {
	if !sckAvailable() {
		return nil, errors.New("ScreenCaptureKit unavailable")
	}
	type res struct {
		content objc.ID
		errMsg  string
	}
	ch := make(chan res, 1)

	var blk objc.Block
	withAutoreleasePool(func() {
		blk = objc.NewBlock(func(_ objc.Block, content objc.ID, nsErr objc.ID) {
			withAutoreleasePool(func() {
				var r res
				if content != 0 {
					content.Send(sel("retain"))
					r.content = content
				}
				if nsErr != 0 {
					r.errMsg = goStringFromNS(nsErr.Send(sel("localizedDescription")))
				}
				select {
				case ch <- r:
				default:
					if r.content != 0 {
						r.content.Send(sel("release"))
					}
				}
			})
		})

		cls := objc.ID(objc.GetClass("SCShareableContent"))
		cls.Send(
			sel("getShareableContentExcludingDesktopWindows:onScreenWindowsOnly:completionHandler:"),
			uintptr(0), // include desktop wallpaper
			uintptr(1), // on-screen windows only
			uintptr(blk),
		)
	})
	if blk != 0 {
		defer blk.Release()
	}

	select {
	case r := <-ch:
		if r.content == 0 {
			return nil, sckError(r.errMsg, "SCShareableContent returned nil")
		}
		return newSCKContent(r.content), nil
	case <-time.After(3 * time.Second):
		return nil, errors.New("SCShareableContent timed out")
	}
}

func (c *sckContent) findDisplay(displayID uint32) objc.ID {
	if c == nil || c.content == 0 {
		return 0
	}
	selDispID := sel("displayID")
	for _, d := range nsArrayItems(c.content.Send(sel("displays"))) {
		if uint32(d.Send(selDispID)) == displayID {
			return d
		}
	}
	return 0
}

func (c *sckContent) ownProcessApps() objc.ID {
	if c == nil || c.content == 0 {
		return 0
	}
	selfPID := int32(os.Getpid())
	selPID := sel("processID")
	var own []objc.ID
	for _, app := range nsArrayItems(c.content.Send(sel("applications"))) {
		if app != 0 && int32(app.Send(selPID)) == selfPID {
			own = append(own, app)
		}
	}
	if len(own) == 0 {
		return 0
	}
	return nsArrayFromIDs(own...)
}

func (c *sckContent) ownProcessWindows() objc.ID {
	if c == nil || c.content == 0 {
		return nsArrayFromIDs()
	}
	selfPID := int32(os.Getpid())
	selOwning := sel("owningApplication")
	selPID := sel("processID")
	var own []objc.ID
	for _, w := range nsArrayItems(c.content.Send(sel("windows"))) {
		app := w.Send(selOwning)
		if app != 0 && int32(app.Send(selPID)) == selfPID {
			own = append(own, w)
		}
	}
	return nsArrayFromIDs(own...)
}

// cropCGImageToRGBA crops cgImg (captured at display resolution) to relPx (relative to
// refW x refH) using CoreGraphics CGImageCreateWithImageInRect (upper-left pixel origin)
// and renders only the cropped pixels into dst.
func cropCGImageToRGBA(cgImg uintptr, refW, refH int, relPx *image.Rectangle, dst *image.RGBA) (*image.RGBA, error) {
	if relPx == nil || relPx.Empty() {
		return cgImageToRGBA(cgImg, dst)
	}
	imgW := int(cgImageGetWidth(cgImg))
	imgH := int(cgImageGetHeight(cgImg))
	if imgW <= 0 || imgH <= 0 {
		return nil, fmt.Errorf("winapi: invalid CGImage dimensions %dx%d", imgW, imgH)
	}

	crop := relPx.Canon()
	if refW > 0 && refH > 0 && (imgW != refW || imgH != refH) {
		sx := float64(imgW) / float64(refW)
		sy := float64(imgH) / float64(refH)
		x0 := int(math.Round(float64(crop.Min.X) * sx))
		y0 := int(math.Round(float64(crop.Min.Y) * sy))
		x1 := int(math.Round(float64(crop.Max.X) * sx))
		y1 := int(math.Round(float64(crop.Max.Y) * sy))
		crop = image.Rect(x0, y0, x1, y1)
	}
	crop = crop.Intersect(image.Rect(0, 0, imgW, imgH))
	if crop.Empty() {
		return nil, fmt.Errorf("winapi: crop rect %v outside CGImage %dx%d", *relPx, imgW, imgH)
	}

	if cgImageCreateWithImageInRect != nil {
		sub := cgImageCreateWithImageInRect(cgImg, cgRect{
			Origin: cgPoint{X: float64(crop.Min.X), Y: float64(crop.Min.Y)},
			Size:   cgSize{Width: float64(crop.Dx()), Height: float64(crop.Dy())},
		})
		if sub != 0 {
			defer cgImageRelease(sub)
			return cgImageToRGBA(sub, dst)
		}
	}

	// Fallback: convert full image then crop in Go memory.
	full, err := cgImageToRGBA(cgImg, nil)
	if err != nil {
		return nil, err
	}
	out := CropRGBA(full, crop)
	if dst != nil && dst.Bounds().Dx() == out.Bounds().Dx() && dst.Bounds().Dy() == out.Bounds().Dy() && dst.Stride == out.Stride {
		copy(dst.Pix, out.Pix)
		return dst, nil
	}
	return out, nil
}

func captureWithSCK(sc *sckContent, displayID uint32, fullW, fullH int, cropPx *image.Rectangle, dst *image.RGBA) (*image.RGBA, error) {
	if sc == nil || fullW <= 0 || fullH <= 0 || !sc.retain() {
		return nil, errors.New("invalid SCK capture arguments")
	}
	defer sc.release()

	type res struct {
		cgImg  uintptr
		errMsg string
	}
	ch := make(chan res, 1)

	var (
		setupErr error
		blk      objc.Block
	)
	withAutoreleasePool(func() {
		scDisp := sc.findDisplay(displayID)
		if scDisp == 0 {
			setupErr = fmt.Errorf("SCDisplay %d not found", displayID)
			return
		}
		var filter objc.ID
		filterCls := objc.ID(objc.GetClass("SCContentFilter"))
		if ownApps := sc.ownProcessApps(); ownApps != 0 {
			emptyWins := nsArrayFromIDs()
			f := filterCls.Send(sel("alloc")).
				Send(sel("initWithDisplay:excludingApplications:exceptingWindows:"), scDisp, ownApps, emptyWins)
			if f != 0 {
				filter = f
			}
		}
		if filter == 0 {
			ownWins := sc.ownProcessWindows()
			filter = filterCls.
				Send(sel("alloc")).
				Send(sel("initWithDisplay:excludingWindows:"), scDisp, ownWins)
		}
		if filter == 0 {
			setupErr = errors.New("SCContentFilter init failed")
			return
		}
		defer filter.Send(sel("release"))

		cfg := objc.ID(objc.GetClass("SCStreamConfiguration")).
			Send(sel("alloc")).
			Send(sel("init"))
		if cfg == 0 {
			setupErr = errors.New("SCStreamConfiguration init failed")
			return
		}
		defer cfg.Send(sel("release"))

		// Always capture the full display at its native pixel dimensions and crop
		// via CGImageCreateWithImageInRect. This avoids macOS ScreenCaptureKit
		// sourceRect + scalesToFit/odd-dimension pitfalls and keeps every frame
		// pixel-identical to Area Capture's initial cropped frame.
		cfg.Send(sel("setWidth:"), uintptr(fullW))
		cfg.Send(sel("setHeight:"), uintptr(fullH))
		cfg.Send(sel("setShowsCursor:"), uintptr(0))
		cfg.Send(sel("setScalesToFit:"), uintptr(0))
		if kCGColorSpaceSRGB != 0 && objcRespondsTo(cfg, "setColorSpaceName:") {
			cfg.Send(sel("setColorSpaceName:"), kCGColorSpaceSRGB)
		}

		blk = objc.NewBlock(func(_ objc.Block, cgImg uintptr, nsErr objc.ID) {
			withAutoreleasePool(func() {
				var r res
				if cgImg != 0 && cfRetain != nil {
					cfRetain(cgImg)
					r.cgImg = cgImg
				}
				if nsErr != 0 {
					r.errMsg = goStringFromNS(nsErr.Send(sel("localizedDescription")))
				}
				select {
				case ch <- r:
				default:
					if r.cgImg != 0 && cgImageRelease != nil {
						cgImageRelease(r.cgImg)
					}
				}
			})
		})

		mgr := objc.ID(objc.GetClass("SCScreenshotManager"))
		mgr.Send(
			sel("captureImageWithFilter:configuration:completionHandler:"),
			filter, cfg, uintptr(blk),
		)
	})
	if blk != 0 {
		defer blk.Release()
	}
	if setupErr != nil {
		return nil, setupErr
	}

	select {
	case r := <-ch:
		if r.cgImg == 0 {
			return nil, sckError(r.errMsg, "SCScreenshotManager returned nil CGImage")
		}
		defer cgImageRelease(r.cgImg)
		return cropCGImageToRGBA(r.cgImg, fullW, fullH, cropPx, dst)
	case <-time.After(3 * time.Second):
		return nil, errors.New("SCScreenshotManager timed out")
	}
}

// --- CoreGraphics fallback capture (macOS 12–13 or fallback) ---

func captureDisplayCG(displayID uint32, dst *image.RGBA) (*image.RGBA, error) {
	initDarwinLibs()
	if cgDisplayCreateImage == nil {
		return nil, errors.New("winapi: CGDisplayCreateImage unavailable")
	}
	cgImg := cgDisplayCreateImage(displayID)
	if cgImg == 0 {
		if !HasScreenCapturePermission() {
			return nil, ErrScreenCapturePermissionDenied
		}
		return nil, fmt.Errorf("winapi: CGDisplayCreateImage(%d) failed", displayID)
	}
	defer cgImageRelease(cgImg)
	return cgImageToRGBA(cgImg, dst)
}

func captureRectCG(rect cgRect, g darwinMonitorGeo, dst *image.RGBA) (*image.RGBA, error) {
	initDarwinLibs()
	if cgDisplayCreateImageForRect != nil && g.mon.Handle != 0 {
		localRect := cgRect{
			Origin: cgPoint{X: rect.Origin.X - g.cgBounds.Origin.X, Y: rect.Origin.Y - g.cgBounds.Origin.Y},
			Size:   rect.Size,
		}
		if cgImg := cgDisplayCreateImageForRect(uint32(g.mon.Handle), localRect); cgImg != 0 {
			defer cgImageRelease(cgImg)
			return cgImageToRGBA(cgImg, dst)
		}
	}
	if cgWindowListCreateImage != nil {
		if cgImg := cgWindowListCreateImage(rect, kCGWindowListOptionOnScreenOnly, kCGNullWindowID, kCGWindowImageDefault); cgImg != 0 {
			defer cgImageRelease(cgImg)
			return cgImageToRGBA(cgImg, dst)
		}
	}
	if !HasScreenCapturePermission() {
		return nil, ErrScreenCapturePermissionDenied
	}
	return nil, errors.New("winapi: CoreGraphics rect capture failed")
}

// --- Public capture entry points ---

func CaptureRect(rect image.Rectangle) (*image.RGBA, error) {
	return captureRectInto(rect, nil, nil)
}

func CaptureRectAuto(rect image.Rectangle) (*image.RGBA, error) {
	return captureRectInto(rect, nil, nil)
}

func captureRectInto(rect image.Rectangle, sc *sckContent, dst *image.RGBA) (*image.RGBA, error) {
	rect = rect.Canon()
	w, h := rect.Dx(), rect.Dy()
	if w <= 0 || h <= 0 {
		return nil, fmt.Errorf("winapi: invalid capture rect %v", rect)
	}
	if !HasScreenCapturePermission() {
		return nil, ErrScreenCapturePermissionDenied
	}
	geos := snapshotMonitors()
	cgR, g, ok := physRectToCG(geos, rect)
	if !ok {
		return nil, errors.New("winapi: no active display for capture rect")
	}

	if sckAvailable() {
		localContent := sc
		if localContent == nil {
			var err error
			localContent, err = fetchSCKShareableContent()
			if err == nil {
				defer localContent.release()
			}
		}
		if localContent != nil {
			relPx := rect.Sub(g.mon.Bounds.Min)
			if img, err := captureWithSCK(localContent, uint32(g.mon.Handle), g.mon.Bounds.Dx(), g.mon.Bounds.Dy(), &relPx, dst); err == nil && img != nil {
				return img, nil
			}
		}
	}
	return captureRectCG(cgR, g, dst)
}

func captureMonitorWithSCK(sc *sckContent, g darwinMonitorGeo) (MonitorCapture, error) {
	w, h := g.mon.Bounds.Dx(), g.mon.Bounds.Dy()
	if sc != nil {
		if img, err := captureWithSCK(sc, uint32(g.mon.Handle), w, h, nil, nil); err == nil && img != nil {
			return MonitorCapture{Monitor: g.mon, Image: img}, nil
		}
	}
	img, err := captureDisplayCG(uint32(g.mon.Handle), nil)
	if err != nil {
		return MonitorCapture{}, err
	}
	return MonitorCapture{Monitor: g.mon, Image: img}, nil
}

func CaptureMonitor(m Monitor) (MonitorCapture, error) {
	if !HasScreenCapturePermission() {
		return MonitorCapture{}, ErrScreenCapturePermissionDenied
	}
	geos := snapshotMonitors()
	g, ok := findGeoByDisplayID(geos, m.Handle)
	if !ok {
		g = darwinMonitorGeo{mon: m, scale: max(1.0, m.Scale)}
	}
	var sc *sckContent
	if sckAvailable() {
		if fetched, err := fetchSCKShareableContent(); err == nil {
			sc = fetched
			defer sc.release()
		}
	}
	return captureMonitorWithSCK(sc, g)
}

func CaptureAllMonitors() ([]MonitorCapture, error) {
	if !HasScreenCapturePermission() {
		return nil, ErrScreenCapturePermissionDenied
	}
	geos := snapshotMonitors()
	if len(geos) == 0 {
		return nil, errors.New("winapi: no active displays found")
	}

	var sc *sckContent
	if sckAvailable() {
		if fetched, err := fetchSCKShareableContent(); err == nil {
			sc = fetched
			defer sc.release()
		}
	}

	if len(geos) == 1 {
		mc, err := captureMonitorWithSCK(sc, geos[0])
		if err != nil {
			return nil, err
		}
		return []MonitorCapture{mc}, nil
	}

	out := make([]MonitorCapture, len(geos))
	errs := make([]error, len(geos))
	var wg sync.WaitGroup
	wg.Add(len(geos))
	for i, g := range geos {
		go func(idx int, geo darwinMonitorGeo) {
			defer wg.Done()
			out[idx], errs[idx] = captureMonitorWithSCK(sc, geo)
		}(i, g)
	}
	wg.Wait()
	for _, err := range errs {
		if err != nil {
			return nil, err
		}
	}
	return out, nil
}

func CaptureActiveMonitor() (*image.RGBA, Monitor, error) {
	img, mon, _, err := CaptureActiveMonitorWithWindow()
	return img, mon, err
}

func CaptureActiveMonitorWithWindow() (*image.RGBA, Monitor, WindowInfo, error) {
	if !HasScreenCapturePermission() {
		return nil, Monitor{}, WindowInfo{}, ErrScreenCapturePermissionDenied
	}
	geos := snapshotMonitors()
	if len(geos) == 0 {
		return nil, Monitor{}, WindowInfo{}, errors.New("winapi: no active displays found")
	}
	mons := make([]Monitor, len(geos))
	for i, g := range geos {
		mons[i] = g.mon
	}
	fg := ForegroundWindowInfo()
	px, py, hasCursor := GetCursorPosPx()
	targetMon := geos[0].mon
	if m, ok := PickActiveMonitor(mons, fg, image.Pt(px, py), hasCursor); ok {
		targetMon = m
	}
	mc, err := CaptureMonitor(targetMon)
	if err != nil {
		return nil, Monitor{}, fg, err
	}
	return mc.Image, mc.Monitor, fg, nil
}

// TrimWorkingSet is a no-op on macOS; Go's debug.FreeOSMemory already returns unused
// pages via madvise(MADV_FREE).
func TrimWorkingSet() {}
