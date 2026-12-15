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

type darwinMonitorGeo struct {
	mon      Monitor
	cgBounds cgRect // display bounds in CoreGraphics global top-left point space
	scale    float64
}

type nsScreenExtrasCache struct {
	mu     sync.RWMutex
	names  map[uint32]string
	works  map[uint32]cgRect
	scales map[uint32]float64
	hdrs   map[uint32]bool
}

var screenExtras nsScreenExtrasCache

// RefreshDisplayMetadata refreshes cached AppKit NSScreen extras (localized names,
// work areas excluding Menu Bar & Dock, and EDR/HDR state). Must run on the main thread.
func RefreshDisplayMetadata() {
	initDarwinLibs()
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if !isMainThread() {
		return
	}
	names, works, scales, hdrs := readNSScreenExtrasOnMain()
	screenExtras.mu.Lock()
	screenExtras.names = names
	screenExtras.works = works
	screenExtras.scales = scales
	screenExtras.hdrs = hdrs
	screenExtras.mu.Unlock()
}

func getNSScreenExtras() (names map[uint32]string, works map[uint32]cgRect, scales map[uint32]float64, hdrs map[uint32]bool) {
	runtime.LockOSThread()
	onMain := isMainThread()
	if onMain {
		names, works, scales, hdrs = readNSScreenExtrasOnMain()
		runtime.UnlockOSThread()
		screenExtras.mu.Lock()
		screenExtras.names = names
		screenExtras.works = works
		screenExtras.scales = scales
		screenExtras.hdrs = hdrs
		screenExtras.mu.Unlock()
		return
	}
	runtime.UnlockOSThread()
	screenExtras.mu.RLock()
	names, works, scales, hdrs = screenExtras.names, screenExtras.works, screenExtras.scales, screenExtras.hdrs
	screenExtras.mu.RUnlock()
	return
}

func readNSScreenExtrasOnMain() (names map[uint32]string, works map[uint32]cgRect, scales map[uint32]float64, hdrs map[uint32]bool) {
	names = make(map[uint32]string)
	works = make(map[uint32]cgRect)
	scales = make(map[uint32]float64)
	hdrs = make(map[uint32]bool)

	withAutoreleasePool(func() {
		cls := objc.ID(objc.GetClass("NSScreen"))
		if cls == 0 {
			return
		}
		screens := nsArrayItems(cls.Send(sel("screens")))
		if len(screens) == 0 {
			return
		}
		selFrame := sel("frame")
		selVisFrame := sel("visibleFrame")
		selScale := sel("backingScaleFactor")
		selDesc := sel("deviceDescription")
		selObjForKey := sel("objectForKey:")
		selUint := sel("unsignedIntValue")
		selMaxEDR := sel("maximumExtendedDynamicRangeColorComponentValue")
		key := nsString("NSScreenNumber")

		primaryFrame := objcMsgRect(screens[0], selFrame)
		primaryHeight := primaryFrame.Size.Height

		for _, scr := range screens {
			desc := scr.Send(selDesc)
			if desc == 0 {
				continue
			}
			num := desc.Send(selObjForKey, key)
			if num == 0 {
				continue
			}
			did := uint32(num.Send(selUint))
			if did == 0 {
				continue
			}
			if sc := objcMsgFloat64(scr, selScale); sc > 0 {
				scales[did] = sc
			}
			vis := objcMsgRect(scr, selVisFrame)
			if primaryHeight > 0 && vis.Size.Width > 0 && vis.Size.Height > 0 {
				// Convert AppKit bottom-left coordinates to CoreGraphics top-left coordinates.
				works[did] = cgRect{
					Origin: cgPoint{X: vis.Origin.X, Y: primaryHeight - (vis.Origin.Y + vis.Size.Height)},
					Size:   vis.Size,
				}
			}
			if objcRespondsTo(scr, "localizedName") {
				if nm := goStringFromNS(scr.Send(sel("localizedName"))); nm != "" {
					names[did] = nm
				}
			}
			if objcRespondsTo(scr, "maximumExtendedDynamicRangeColorComponentValue") {
				if edr := objcMsgFloat64(scr, selMaxEDR); edr > 1.05 {
					hdrs[did] = true
				}
			}
		}
	})
	return
}

func snapshotMonitors() []darwinMonitorGeo {
	initDarwinLibs()
	if cgGetActiveDisplayList == nil || cgDisplayBounds == nil {
		return nil
	}

	const maxDisplays = 16
	var ids [maxDisplays]uint32
	var count uint32
	if cgGetActiveDisplayList(maxDisplays, &ids[0], &count) != 0 || count == 0 {
		if cgMainDisplayID != nil {
			if mainID := cgMainDisplayID(); mainID != 0 {
				ids[0] = mainID
				count = 1
			}
		}
		if count == 0 {
			return nil
		}
	}

	mainID := uint32(0)
	if cgMainDisplayID != nil {
		mainID = cgMainDisplayID()
	}
	names, works, nsScales, hdrs := getNSScreenExtras()

	type rawDisp struct {
		id     uint32
		cgB    cgRect
		cgWork cgRect
		physW  int
		physH  int
		scale  float64
		name   string
		hdr    bool
	}
	raw := make([]rawDisp, 0, count)
	maxScale := 1.0

	for i := range count {
		did := ids[i]
		b := cgDisplayBounds(did)
		if b.Size.Width <= 0 || b.Size.Height <= 0 {
			continue
		}
		scale := nsScales[did]
		var physW, physH int
		if cgDisplayCopyDisplayMode != nil {
			if mode := cgDisplayCopyDisplayMode(did); mode != 0 {
				pw := int(cgDisplayModeGetPixelWidth(mode))
				ph := int(cgDisplayModeGetPixelHeight(mode))
				lw := int(cgDisplayModeGetWidth(mode))
				if cgDisplayModeRelease != nil {
					cgDisplayModeRelease(mode)
				}
				if pw > 0 && ph > 0 {
					physW, physH = pw, ph
					if scale <= 0 && lw > 0 {
						scale = float64(pw) / float64(lw)
					}
				}
			}
		}
		if scale <= 0 {
			scale = 1.0
		}
		if physW <= 0 || physH <= 0 {
			physW = max(1, int(math.Round(b.Size.Width*scale)))
			physH = max(1, int(math.Round(b.Size.Height*scale)))
		} else {
			// Ensure scale matches exact backing pixel / logical point ratio.
			scale = float64(physW) / b.Size.Width
		}
		if scale > maxScale {
			maxScale = scale
		}
		work := works[did]
		if work.Size.Width <= 0 || work.Size.Height <= 0 {
			work = b
		}
		name := names[did]
		if name == "" {
			name = fmt.Sprintf("Display-%d", did)
		}
		raw = append(raw, rawDisp{
			id:     did,
			cgB:    b,
			cgWork: work,
			physW:  physW,
			physH:  physH,
			scale:  scale,
			name:   name,
			hdr:    hdrs[did],
		})
	}

	geos := make([]darwinMonitorGeo, 0, len(raw))
	for _, r := range raw {
		// Map each display origin by maxScale so mixed-DPI monitors (e.g. 2x Retina + 1x external)
		// NEVER overlap in virtual-pixel Bounds while preserving exact backing pixel dimensions.
		minX := int(math.Round(r.cgB.Origin.X * maxScale))
		minY := int(math.Round(r.cgB.Origin.Y * maxScale))
		bounds := image.Rect(minX, minY, minX+r.physW, minY+r.physH)

		workMinX := minX + int(math.Round((r.cgWork.Origin.X-r.cgB.Origin.X)*r.scale))
		workMinY := minY + int(math.Round((r.cgWork.Origin.Y-r.cgB.Origin.Y)*r.scale))
		workMaxX := workMinX + max(1, int(math.Round(r.cgWork.Size.Width*r.scale)))
		workMaxY := workMinY + max(1, int(math.Round(r.cgWork.Size.Height*r.scale)))
		work := image.Rect(workMinX, workMinY, workMaxX, workMaxY).Intersect(bounds)
		if work.Empty() {
			work = bounds
		}

		mon := Monitor{
			Handle:       uintptr(r.id),
			DeviceName:   r.name,
			Bounds:       bounds,
			Work:         work,
			DPI:          max(96, int(math.Round(r.scale*96.0))),
			Scale:        r.scale,
			Primary:      r.id == mainID || (mainID == 0 && len(geos) == 0),
			HDREnabled:   r.hdr,
			SDRWhiteNits: 80.0,
		}
		geos = append(geos, darwinMonitorGeo{
			mon:      mon,
			cgBounds: r.cgB,
			scale:    r.scale,
		})
	}
	return geos
}

func findGeoByDisplayID(geos []darwinMonitorGeo, id uintptr) (darwinMonitorGeo, bool) {
	for _, g := range geos {
		if g.mon.Handle == id {
			return g, true
		}
	}
	return darwinMonitorGeo{}, false
}

func findGeoContainingCGPoint(geos []darwinMonitorGeo, x, y float64) (darwinMonitorGeo, bool) {
	if len(geos) == 0 {
		return darwinMonitorGeo{}, false
	}
	for _, g := range geos {
		b := g.cgBounds
		if x >= b.Origin.X && x < b.Origin.X+b.Size.Width && y >= b.Origin.Y && y < b.Origin.Y+b.Size.Height {
			return g, true
		}
	}
	best := geos[0]
	bestDist := math.Inf(1)
	for _, g := range geos {
		b := g.cgBounds
		var dx, dy float64
		if x < b.Origin.X {
			dx = b.Origin.X - x
		} else if x > b.Origin.X+b.Size.Width {
			dx = x - (b.Origin.X + b.Size.Width)
		}
		if y < b.Origin.Y {
			dy = b.Origin.Y - y
		} else if y > b.Origin.Y+b.Size.Height {
			dy = y - (b.Origin.Y + b.Size.Height)
		}
		if d := dx*dx + dy*dy; d < bestDist {
			best, bestDist = g, d
		}
	}
	return best, true
}

func findGeoContainingPhysPoint(geos []darwinMonitorGeo, pt image.Point) (darwinMonitorGeo, bool) {
	if len(geos) == 0 {
		return darwinMonitorGeo{}, false
	}
	for _, g := range geos {
		if pt.In(g.mon.Bounds) {
			return g, true
		}
	}
	best := geos[0]
	bestDist := math.Inf(1)
	for _, g := range geos {
		b := g.mon.Bounds
		var dx, dy float64
		if pt.X < b.Min.X {
			dx = float64(b.Min.X - pt.X)
		} else if pt.X >= b.Max.X {
			dx = float64(pt.X - (b.Max.X - 1))
		}
		if pt.Y < b.Min.Y {
			dy = float64(b.Min.Y - pt.Y)
		} else if pt.Y >= b.Max.Y {
			dy = float64(pt.Y - (b.Max.Y - 1))
		}
		if d := dx*dx + dy*dy; d < bestDist {
			best, bestDist = g, d
		}
	}
	return best, true
}

func cgPointToPhys(geos []darwinMonitorGeo, x, y float64) (image.Point, bool) {
	g, ok := findGeoContainingCGPoint(geos, x, y)
	if !ok {
		return image.Point{}, false
	}
	px := g.mon.Bounds.Min.X + int(math.Round((x-g.cgBounds.Origin.X)*g.scale))
	py := g.mon.Bounds.Min.Y + int(math.Round((y-g.cgBounds.Origin.Y)*g.scale))
	return image.Pt(px, py), true
}

func physPointToCG(geos []darwinMonitorGeo, px, py int) (float64, float64, darwinMonitorGeo, bool) {
	g, ok := findGeoContainingPhysPoint(geos, image.Pt(px, py))
	if !ok {
		return 0, 0, darwinMonitorGeo{}, false
	}
	cx := g.cgBounds.Origin.X + float64(px-g.mon.Bounds.Min.X)/g.scale
	cy := g.cgBounds.Origin.Y + float64(py-g.mon.Bounds.Min.Y)/g.scale
	return cx, cy, g, true
}

func cgRectToMonitorPhys(g darwinMonitorGeo, r cgRect) image.Rectangle {
	x0 := g.mon.Bounds.Min.X + int(math.Round((r.Origin.X-g.cgBounds.Origin.X)*g.scale))
	y0 := g.mon.Bounds.Min.Y + int(math.Round((r.Origin.Y-g.cgBounds.Origin.Y)*g.scale))
	x1 := g.mon.Bounds.Min.X + int(math.Round((r.Origin.X+r.Size.Width-g.cgBounds.Origin.X)*g.scale))
	y1 := g.mon.Bounds.Min.Y + int(math.Round((r.Origin.Y+r.Size.Height-g.cgBounds.Origin.Y)*g.scale))
	return image.Rect(x0, y0, x1, y1)
}

func physRectToCG(geos []darwinMonitorGeo, r image.Rectangle) (cgRect, darwinMonitorGeo, bool) {
	r = r.Canon()
	if r.Empty() || len(geos) == 0 {
		return cgRect{}, darwinMonitorGeo{}, false
	}
	center := image.Pt((r.Min.X+r.Max.X)/2, (r.Min.Y+r.Max.Y)/2)
	g, ok := findGeoContainingPhysPoint(geos, center)
	if !ok {
		return cgRect{}, darwinMonitorGeo{}, false
	}
	x0 := g.cgBounds.Origin.X + float64(r.Min.X-g.mon.Bounds.Min.X)/g.scale
	y0 := g.cgBounds.Origin.Y + float64(r.Min.Y-g.mon.Bounds.Min.Y)/g.scale
	w := float64(r.Dx()) / g.scale
	h := float64(r.Dy()) / g.scale
	return cgRect{
		Origin: cgPoint{X: x0, Y: y0},
		Size:   cgSize{Width: w, Height: h},
	}, g, true
}

// ListMonitors enumerates all active macOS displays with exact Retina scale and work areas.
func ListMonitors() []Monitor {
	geos := snapshotMonitors()
	if len(geos) == 0 {
		return nil
	}
	out := make([]Monitor, len(geos))
	for i, g := range geos {
		out[i] = g.mon
	}
	return out
}

// VirtualDesktopBounds returns the union of all active displays in Koma's virtual-pixel space.
func VirtualDesktopBounds() image.Rectangle {
	geos := snapshotMonitors()
	var u image.Rectangle
	for _, g := range geos {
		u = u.Union(g.mon.Bounds)
	}
	return u
}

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
			if !HasScreenCapturePermission() {
				return nil, ErrScreenCapturePermissionDenied
			}
			if r.errMsg != "" {
				return nil, errors.New(r.errMsg)
			}
			return nil, errors.New("SCShareableContent returned nil")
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
			if !HasScreenCapturePermission() {
				return nil, ErrScreenCapturePermissionDenied
			}
			if r.errMsg != "" {
				return nil, errors.New(r.errMsg)
			}
			return nil, errors.New("SCScreenshotManager returned nil CGImage")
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
	if !HasScreenCapturePermission() {
		return nil, Monitor{}, ErrScreenCapturePermissionDenied
	}
	geos := snapshotMonitors()
	if len(geos) == 0 {
		return nil, Monitor{}, errors.New("winapi: no active displays found")
	}
	target := geos[0]
	for _, g := range geos {
		if g.mon.Primary {
			target = g
			break
		}
	}
	if px, py, ok := GetCursorPosPx(); ok {
		if g, found := findGeoContainingPhysPoint(geos, image.Pt(px, py)); found {
			target = g
		}
	}
	mc, err := CaptureMonitor(target.mon)
	if err != nil {
		return nil, Monitor{}, err
	}
	return mc.Image, mc.Monitor, nil
}

// TrimWorkingSet is a no-op on macOS; Go's debug.FreeOSMemory already returns unused
// pages via madvise(MADV_FREE).
func TrimWorkingSet() {}
