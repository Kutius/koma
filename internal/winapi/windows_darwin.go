//go:build darwin

package winapi

import (
	"math"
	"os"
	"strings"
	"sync"

	"github.com/ebitengine/purego/objc"
)

type darwinWindowMeta struct {
	pid      int32
	cgBounds cgRect
	title    string
}

var (
	winMetaMu sync.RWMutex
	winMetas  = make(map[uintptr]darwinWindowMeta)

	macOSMajorOnce sync.Once
	macOSMajorVer  int
)

func detectMacOSMajorVersion() int {
	macOSMajorOnce.Do(func() {
		withAutoreleasePool(func() {
			cls := objc.ID(objc.GetClass("NSProcessInfo"))
			if cls == 0 {
				return
			}
			pi := cls.Send(sel("processInfo"))
			if pi == 0 {
				return
			}
			// Parse major version from operatingSystemVersionString (e.g. "Version 15.2 ..." or "Version 26.0 ...").
			verStr := goStringFromNS(pi.Send(sel("operatingSystemVersionString")))
			for _, field := range strings.Fields(verStr) {
				if len(field) > 0 && field[0] >= '0' && field[0] <= '9' {
					major := 0
					for i := 0; i < len(field) && field[i] >= '0' && field[i] <= '9'; i++ {
						major = major*10 + int(field[i]-'0')
					}
					if major > 0 {
						macOSMajorVer = major
						return
					}
				}
			}
		})
	})
	return macOSMajorVer
}

func darwinDefaultWindowCornerRadius(maximized bool) int {
	if maximized {
		return 0
	}
	if detectMacOSMajorVersion() >= 26 {
		return 12
	}
	return 10
}

func lookupDarwinWindowMeta(handle uintptr) (darwinWindowMeta, bool) {
	winMetaMu.RLock()
	m, ok := winMetas[handle]
	winMetaMu.RUnlock()
	return m, ok
}

// alwaysExcludedOwners are macOS compositor/shell owners that should never be
// snapped as user windows even when they carry a non-empty window title.
var alwaysExcludedOwners = map[string]bool{
	"Window Server": true,
	"Dock":          true,
	"Wallpaper":     true,
	"WindowManager": true,
}

var excludedSystemOwners = map[string]bool{
	"Control Center":      true,
	"Notification Center": true,
	"SystemUIServer":      true,
	"TextInputMenuAgent":  true,
}

type rawCGWindow struct {
	id        uint32
	pid       int32
	title     string
	ownerName string
	bounds    cgRect
}

func listRawCGWindows() []rawCGWindow {
	initDarwinLibs()
	if cgWindowListCopyWindowInfo == nil || cfArrayGetCount == nil || cfDictionaryGetValue == nil || cgRectMakeWithDictRep == nil {
		return nil
	}
	arr := cgWindowListCopyWindowInfo(kCGWindowListOptionOnScreenOnly|kCGWindowListExcludeDesktopElements, kCGNullWindowID)
	if arr == 0 {
		return nil
	}
	defer cfRelease(arr)

	selfPID := int32(os.Getpid())
	n := cfArrayGetCount(arr)
	out := make([]rawCGWindow, 0, min(n, 64))

	for i := range n {
		dict := cfArrayGetValueAtIndex(arr, i)
		if dict == 0 {
			continue
		}
		if layer, ok := cfNumberInt(cfDictionaryGetValue(dict, kCGWindowLayer)); !ok || layer != 0 {
			continue
		}
		if alpha, ok := cfNumberFloat64(cfDictionaryGetValue(dict, kCGWindowAlpha)); ok && alpha <= 0.05 {
			continue
		}
		pid, ok := cfNumberInt(cfDictionaryGetValue(dict, kCGWindowOwnerPID))
		if !ok || int32(pid) == selfPID || pid <= 0 {
			continue
		}
		wid, ok := cfNumberInt(cfDictionaryGetValue(dict, kCGWindowNumber))
		if !ok || wid <= 0 {
			continue
		}
		boundsDict := cfDictionaryGetValue(dict, kCGWindowBounds)
		if boundsDict == 0 {
			continue
		}
		var r cgRect
		if !cgRectMakeWithDictRep(boundsDict, &r) {
			continue
		}
		if r.Size.Width < 24 || r.Size.Height < 24 {
			continue
		}

		winName := strings.TrimSpace(goStringFromCF(cfDictionaryGetValue(dict, kCGWindowName)))
		ownerName := strings.TrimSpace(goStringFromCF(cfDictionaryGetValue(dict, kCGWindowOwnerName)))
		if alwaysExcludedOwners[ownerName] || (excludedSystemOwners[ownerName] && winName == "") {
			continue
		}
		title := winName
		if title == "" {
			title = ownerName
		}
		if title == "" {
			continue
		}

		out = append(out, rawCGWindow{
			id:        uint32(wid),
			pid:       int32(pid),
			title:     title,
			ownerName: ownerName,
			bounds:    r,
		})
	}
	return out
}

// ListVisibleWindows returns all visible on-screen normal-layer top-level macOS windows
// belonging to other processes, ordered front-to-back in Koma's virtual-pixel space.
func ListVisibleWindows() []WindowInfo {
	geos := snapshotMonitors()
	if len(geos) == 0 {
		return nil
	}
	raws := listRawCGWindows()
	if len(raws) == 0 {
		return nil
	}

	nextMeta := make(map[uintptr]darwinWindowMeta, len(raws))
	results := make([]WindowInfo, 0, len(raws))

	for _, rw := range raws {
		handle := uintptr(rw.id)
		nextMeta[handle] = darwinWindowMeta{
			pid:      rw.pid,
			cgBounds: rw.bounds,
			title:    rw.title,
		}

		// Map into each monitor that this window intersects so mixed-DPI monitors
		// snap with pixel accuracy without coordinate skew.
		for _, g := range geos {
			phys := cgRectToMonitorPhys(g, rw.bounds)
			inter := phys.Intersect(g.mon.Bounds)
			if inter.Dx() < 24 || inter.Dy() < 24 {
				continue
			}
			// Detect fullscreen or work-area-filling windows (square corners).
			maximized := (inter.Dx() >= g.mon.Work.Dx()-4 && inter.Dy() >= g.mon.Work.Dy()-4) ||
				(inter.Dx() >= g.mon.Bounds.Dx()-4 && inter.Dy() >= g.mon.Bounds.Dy()-4)
			results = append(results, WindowInfo{
				Handle:       handle,
				Title:        rw.title,
				AppName:      rw.ownerName,
				Bounds:       inter,
				CornerRadius: darwinDefaultWindowCornerRadius(maximized),
				Maximized:    maximized,
			})
		}
	}

	winMetaMu.Lock()
	winMetas = nextMeta
	winMetaMu.Unlock()

	return results
}

// ForegroundWindowInfo returns metadata for the front-most visible non-Koma window,
// prioritizing NSWorkspace.sharedWorkspace.frontmostApplication so secondary-monitor
// active windows and Steam/Epic Mac games are identified accurately.
func ForegroundWindowInfo() WindowInfo {
	wins := ListVisibleWindows()
	frontPID, frontName, frontGame := frontmostMacAppMeta()
	if frontPID > 0 {
		winMetaMu.RLock()
		metas := winMetas
		winMetaMu.RUnlock()

		var best WindowInfo
		bestArea := 0
		for _, w := range wins {
			if m, ok := metas[w.Handle]; ok && m.pid == frontPID {
				area := w.Bounds.Dx() * w.Bounds.Dy()
				if area > bestArea {
					best = w
					bestArea = area
				}
			}
		}
		if bestArea > 0 {
			if best.AppName == "" && frontName != "" {
				best.AppName = frontName
			}
			if frontGame {
				best.IsGame = true
			}
			return best
		}
	}
	if len(wins) > 0 {
		return wins[0]
	}
	return WindowInfo{}
}

func frontmostMacAppMeta() (pid int32, name string, isGame bool) {
	initDarwinLibs()
	withAutoreleasePool(func() {
		wsCls := objc.ID(objc.GetClass("NSWorkspace"))
		if wsCls == 0 {
			return
		}
		ws := wsCls.Send(sel("sharedWorkspace"))
		if ws == 0 {
			return
		}
		app := ws.Send(sel("frontmostApplication"))
		if app == 0 {
			return
		}
		p := int32(app.Send(sel("processIdentifier")))
		if p <= 0 || int(p) == os.Getpid() {
			return
		}
		pid = p
		name = strings.TrimSpace(goStringFromNS(app.Send(sel("localizedName"))))
		var bundlePath string
		if url := app.Send(sel("executableURL")); url != 0 {
			bundlePath = goStringFromNS(url.Send(sel("path")))
		}
		if bundlePath == "" {
			if url := app.Send(sel("bundleURL")); url != 0 {
				bundlePath = goStringFromNS(url.Send(sel("path")))
			}
		}
		if parsedName, game := ParseProcessImagePath(bundlePath); game {
			isGame = true
			if name == "" {
				name = parsedName
			}
		}
	})
	return pid, name, isGame
}

func findTopmostWindowPIDAtCG(cgX, cgY float64) (int32, bool) {
	for _, rw := range listRawCGWindows() {
		b := rw.bounds
		if cgX >= b.Origin.X && cgX < b.Origin.X+b.Size.Width &&
			cgY >= b.Origin.Y && cgY < b.Origin.Y+b.Size.Height {
			return rw.pid, true
		}
	}
	return 0, false
}

func rectOverlapScore(a, b cgRect) float64 {
	x0 := math.Max(a.Origin.X, b.Origin.X)
	y0 := math.Max(a.Origin.Y, b.Origin.Y)
	x1 := math.Min(a.Origin.X+a.Size.Width, b.Origin.X+b.Size.Width)
	y1 := math.Min(a.Origin.Y+a.Size.Height, b.Origin.Y+b.Size.Height)
	if x1 <= x0 || y1 <= y0 {
		return 0
	}
	inter := (x1 - x0) * (y1 - y0)
	union := a.Size.Width*a.Size.Height + b.Size.Width*b.Size.Height - inter
	if union <= 0 {
		return 0
	}
	return inter / union
}
