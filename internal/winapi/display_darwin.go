//go:build darwin

package winapi

import (
	"fmt"
	"image"
	"math"
	"runtime"
	"sync"

	"github.com/ebitengine/purego/objc"
)

type darwinMonitorGeo struct {
	mon      Monitor
	cgBounds cgRect // display bounds in CoreGraphics global top-left point space
	scale    float64
}

type nsScreenSnapshot struct {
	names  map[uint32]string
	works  map[uint32]cgRect
	scales map[uint32]float64
	hdrs   map[uint32]bool
}

var (
	screenExtrasMu sync.RWMutex
	screenExtras   nsScreenSnapshot
)

// RefreshDisplayMetadata refreshes cached AppKit NSScreen extras (localized names,
// work areas excluding Menu Bar & Dock, and EDR/HDR state). Must run on the main thread.
func RefreshDisplayMetadata() {
	initDarwinLibs()
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if !isMainThread() {
		return
	}
	snap := readNSScreenExtrasOnMain()
	screenExtrasMu.Lock()
	screenExtras = snap
	screenExtrasMu.Unlock()
}

func getNSScreenExtras() nsScreenSnapshot {
	runtime.LockOSThread()
	if isMainThread() {
		snap := readNSScreenExtrasOnMain()
		runtime.UnlockOSThread()
		screenExtrasMu.Lock()
		screenExtras = snap
		screenExtrasMu.Unlock()
		return snap
	}
	runtime.UnlockOSThread()
	screenExtrasMu.RLock()
	snap := screenExtras
	screenExtrasMu.RUnlock()
	return snap
}

func readNSScreenExtrasOnMain() nsScreenSnapshot {
	snap := nsScreenSnapshot{
		names:  make(map[uint32]string),
		works:  make(map[uint32]cgRect),
		scales: make(map[uint32]float64),
		hdrs:   make(map[uint32]bool),
	}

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

		primaryHeight := objcMsgRect(screens[0], selFrame).Size.Height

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
				snap.scales[did] = sc
			}
			vis := objcMsgRect(scr, selVisFrame)
			if primaryHeight > 0 && vis.Size.Width > 0 && vis.Size.Height > 0 {
				// Convert AppKit bottom-left coordinates to CoreGraphics top-left coordinates.
				snap.works[did] = cgRect{
					Origin: cgPoint{X: vis.Origin.X, Y: primaryHeight - (vis.Origin.Y + vis.Size.Height)},
					Size:   vis.Size,
				}
			}
			if objcRespondsTo(scr, "localizedName") {
				if nm := goStringFromNS(scr.Send(sel("localizedName"))); nm != "" {
					snap.names[did] = nm
				}
			}
			if objcRespondsTo(scr, "maximumExtendedDynamicRangeColorComponentValue") {
				if edr := objcMsgFloat64(scr, selMaxEDR); edr > 1.05 {
					snap.hdrs[did] = true
				}
			}
		}
	})
	return snap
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
	extras := getNSScreenExtras()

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
		scale := extras.scales[did]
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
		work := extras.works[did]
		if work.Size.Width <= 0 || work.Size.Height <= 0 {
			work = b
		}
		name := extras.names[did]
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
			hdr:    extras.hdrs[did],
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

		geos = append(geos, darwinMonitorGeo{
			mon: Monitor{
				Handle:       uintptr(r.id),
				DeviceName:   r.name,
				Bounds:       bounds,
				Work:         work,
				DPI:          max(96, int(math.Round(r.scale*96.0))),
				Scale:        r.scale,
				Primary:      r.id == mainID || (mainID == 0 && len(geos) == 0),
				HDREnabled:   r.hdr,
				SDRWhiteNits: 80.0,
			},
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

func rectDistSq(x, y, minX, minY, maxX, maxY float64) float64 {
	var dx, dy float64
	if x < minX {
		dx = minX - x
	} else if x > maxX {
		dx = x - maxX
	}
	if y < minY {
		dy = minY - y
	} else if y > maxY {
		dy = y - maxY
	}
	return dx*dx + dy*dy
}

func findGeoContainingCGPoint(geos []darwinMonitorGeo, x, y float64) (darwinMonitorGeo, bool) {
	if len(geos) == 0 {
		return darwinMonitorGeo{}, false
	}
	best, bestDist := geos[0], math.Inf(1)
	for _, g := range geos {
		b := g.cgBounds
		if x >= b.Origin.X && x < b.Origin.X+b.Size.Width && y >= b.Origin.Y && y < b.Origin.Y+b.Size.Height {
			return g, true
		}
		if d := rectDistSq(x, y, b.Origin.X, b.Origin.Y, b.Origin.X+b.Size.Width, b.Origin.Y+b.Size.Height); d < bestDist {
			best, bestDist = g, d
		}
	}
	return best, true
}

func findGeoContainingPhysPoint(geos []darwinMonitorGeo, pt image.Point) (darwinMonitorGeo, bool) {
	if len(geos) == 0 {
		return darwinMonitorGeo{}, false
	}
	best, bestDist := geos[0], math.Inf(1)
	for _, g := range geos {
		if pt.In(g.mon.Bounds) {
			return g, true
		}
		b := g.mon.Bounds
		if d := rectDistSq(float64(pt.X), float64(pt.Y), float64(b.Min.X), float64(b.Min.Y), float64(b.Max.X-1), float64(b.Max.Y-1)); d < bestDist {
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
	return cgRect{
		Origin: cgPoint{X: x0, Y: y0},
		Size:   cgSize{Width: float64(r.Dx()) / g.scale, Height: float64(r.Dy()) / g.scale},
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
	var u image.Rectangle
	for _, g := range snapshotMonitors() {
		u = u.Union(g.mon.Bounds)
	}
	return u
}
