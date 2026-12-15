//go:build darwin

package winapi

import (
	"image"
	"sync"
	"sync/atomic"
	"time"
	"unsafe"

	"github.com/ebitengine/purego"
)

const (
	kAXErrorSuccess     = 0
	kAXValueCGPointType = 1
	kAXValueCGSizeType  = 2
)

var (
	axUIElementCreateApplication     func(pid int32) uintptr
	axUIElementCopyAttributeValue    func(elem uintptr, attr uintptr, value *uintptr) int32
	axUIElementCopyElementAtPosition func(app uintptr, x, y float32, elem *uintptr) int32
	axUIElementSetMessagingTimeout   func(elem uintptr, timeout float32) int32
	axValueGetValue                  func(val uintptr, typ int32, valuePtr unsafe.Pointer) bool

	axAttrOnce            sync.Once
	axAttrWindows         uintptr
	axAttrChildren        uintptr
	axAttrParent          uintptr
	axAttrPosition        uintptr
	axAttrSize            uintptr
	axAttrTitle           uintptr
	axAttrDescription     uintptr
	axAttrRoleDescription uintptr
)

func initDarwinAX(libAS uintptr) {
	if libAS == 0 {
		return
	}
	reg := func(fptr any, sym string) {
		if p, err := purego.Dlsym(libAS, sym); err == nil {
			purego.RegisterFunc(fptr, p)
		}
	}
	reg(&axUIElementCreateApplication, "AXUIElementCreateApplication")
	reg(&axUIElementCopyAttributeValue, "AXUIElementCopyAttributeValue")
	reg(&axUIElementCopyElementAtPosition, "AXUIElementCopyElementAtPosition")
	reg(&axUIElementSetMessagingTimeout, "AXUIElementSetMessagingTimeout")
	reg(&axValueGetValue, "AXValueGetValue")
}

func initAXAttrStrings() {
	initDarwinLibs()
	axAttrOnce.Do(func() {
		axAttrWindows = cfString("AXWindows")
		axAttrChildren = cfString("AXChildren")
		axAttrParent = cfString("AXParent")
		axAttrPosition = cfString("AXPosition")
		axAttrSize = cfString("AXSize")
		axAttrTitle = cfString("AXTitle")
		axAttrDescription = cfString("AXDescription")
		axAttrRoleDescription = cfString("AXRoleDescription")
	})
}

func axReadFrame(elem uintptr) (cgRect, bool) {
	if elem == 0 || axUIElementCopyAttributeValue == nil || axValueGetValue == nil {
		return cgRect{}, false
	}
	var posVal, sizeVal uintptr
	if axUIElementCopyAttributeValue(elem, axAttrPosition, &posVal) != kAXErrorSuccess || posVal == 0 {
		return cgRect{}, false
	}
	defer cfRelease(posVal)

	if axUIElementCopyAttributeValue(elem, axAttrSize, &sizeVal) != kAXErrorSuccess || sizeVal == 0 {
		return cgRect{}, false
	}
	defer cfRelease(sizeVal)

	var pt cgPoint
	var sz cgSize
	if !axValueGetValue(posVal, kAXValueCGPointType, unsafe.Pointer(&pt)) ||
		!axValueGetValue(sizeVal, kAXValueCGSizeType, unsafe.Pointer(&sz)) {
		return cgRect{}, false
	}
	if sz.Width < 4 || sz.Height < 4 {
		return cgRect{}, false
	}
	return cgRect{Origin: pt, Size: sz}, true
}

func axReadTitle(elem uintptr) string {
	if elem == 0 || axUIElementCopyAttributeValue == nil {
		return ""
	}
	for _, attr := range []uintptr{axAttrTitle, axAttrDescription, axAttrRoleDescription} {
		var val uintptr
		if axUIElementCopyAttributeValue(elem, attr, &val) == kAXErrorSuccess && val != 0 {
			s := sanitizeSnapTitle(goStringFromCF(val))
			cfRelease(val)
			if s != "" {
				return s
			}
		}
	}
	return ""
}

// EnumChildWindowRects is a no-op on macOS because internal controls are queried
// through AXUIElement inside ElementProber.
func EnumChildWindowRects(hwnd uintptr, winBounds image.Rectangle) []SnapRect {
	return nil
}

type elemProbeKind int

const (
	probeShallow elemProbeKind = iota
	probePoint
)

type elemProbeReq struct {
	kind      elemProbeKind
	hwnd      uintptr
	winBounds image.Rectangle
	pt        image.Point
	gen       uint64
	reply     chan []SnapRect
}

// ElementProber manages a single overlay-session worker goroutine for macOS Accessibility
// (AXUIElement) snapping so hover probes stay bounded, cancelable, and off the UI thread.
type ElementProber struct {
	mu           sync.Mutex
	closed       bool
	shallowQueue []elemProbeReq
	pendingPoint *elemProbeReq
	pointGen     atomic.Uint64
	wakeCh       chan struct{}
	closedCh     chan struct{}
	doneCh       chan struct{}
}

func NewElementProber() *ElementProber {
	p := &ElementProber{
		wakeCh:   make(chan struct{}, 1),
		closedCh: make(chan struct{}),
		doneCh:   make(chan struct{}),
	}
	go p.run()
	return p
}

func (p *ElementProber) signalWake() {
	select {
	case p.wakeCh <- struct{}{}:
	default:
	}
}

func (p *ElementProber) Close() {
	if p == nil {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return
	}
	p.closed = true
	if p.pendingPoint != nil {
		p.pendingPoint.reply <- nil
		p.pendingPoint = nil
	}
	for i := range p.shallowQueue {
		p.shallowQueue[i].reply <- nil
	}
	p.shallowQueue = nil
	close(p.closedCh)
}

func (p *ElementProber) isClosed() bool {
	select {
	case <-p.closedCh:
		return true
	default:
		return false
	}
}

func (p *ElementProber) enqueueAndWait(req elemProbeReq) []SnapRect {
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return nil
	}
	if req.kind == probePoint {
		if p.pendingPoint != nil {
			p.pendingPoint.reply <- nil
		}
		p.pendingPoint = &req
	} else {
		p.shallowQueue = append(p.shallowQueue, req)
	}
	p.mu.Unlock()
	p.signalWake()

	select {
	case <-p.closedCh:
		return nil
	case res := <-req.reply:
		return res
	}
}

func (p *ElementProber) CollectShallow(hwnd uintptr, winBounds image.Rectangle) []SnapRect {
	if p == nil || hwnd == 0 || winBounds.Empty() || !HasAccessibilityPermission() {
		return nil
	}
	return p.enqueueAndWait(elemProbeReq{
		kind:      probeShallow,
		hwnd:      hwnd,
		winBounds: winBounds,
		reply:     make(chan []SnapRect, 1),
	})
}

func (p *ElementProber) ProbePoint(hwnd uintptr, winBounds image.Rectangle, pt image.Point) []SnapRect {
	if p == nil || hwnd == 0 || winBounds.Empty() || !pt.In(winBounds) || !HasAccessibilityPermission() {
		return nil
	}
	return p.enqueueAndWait(elemProbeReq{
		kind:      probePoint,
		hwnd:      hwnd,
		winBounds: winBounds,
		pt:        pt,
		gen:       p.pointGen.Add(1),
		reply:     make(chan []SnapRect, 1),
	})
}

func (p *ElementProber) nextRequest() (elemProbeReq, bool, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return elemProbeReq{}, false, true
	}
	if p.pendingPoint != nil {
		req := *p.pendingPoint
		p.pendingPoint = nil
		return req, true, false
	}
	if len(p.shallowQueue) > 0 {
		req := p.shallowQueue[0]
		copy(p.shallowQueue, p.shallowQueue[1:])
		p.shallowQueue[len(p.shallowQueue)-1] = elemProbeReq{}
		p.shallowQueue = p.shallowQueue[:len(p.shallowQueue)-1]
		return req, true, false
	}
	return elemProbeReq{}, false, false
}

func (p *ElementProber) run() {
	defer close(p.doneCh)
	initAXAttrStrings()

	for {
		req, hasReq, closed := p.nextRequest()
		if closed {
			return
		}
		if !hasReq {
			select {
			case <-p.closedCh:
				return
			case <-p.wakeCh:
			}
			continue
		}
		req.reply <- p.handleRequest(req)
	}
}

func (p *ElementProber) handleRequest(req elemProbeReq) []SnapRect {
	if !HasAccessibilityPermission() || axUIElementCreateApplication == nil {
		return nil
	}
	meta, ok := lookupDarwinWindowMeta(req.hwnd)
	if !ok || meta.pid <= 0 {
		return nil
	}
	geos := snapshotMonitors()
	if len(geos) == 0 {
		return nil
	}

	switch req.kind {
	case probePoint:
		if p.isClosed() || p.pointGen.Load() != req.gen {
			return nil
		}
		return p.probePointAX(meta, geos, req.winBounds, req.pt, req.gen)
	case probeShallow:
		if p.isClosed() {
			return nil
		}
		return p.collectShallowAX(meta, geos, req.winBounds)
	default:
		return nil
	}
}

func (p *ElementProber) probePointAX(meta darwinWindowMeta, geos []darwinMonitorGeo, winBounds image.Rectangle, pt image.Point, gen uint64) []SnapRect {
	if axUIElementCopyElementAtPosition == nil {
		return nil
	}
	cgX, cgY, mon, ok := physPointToCG(geos, pt.X, pt.Y)
	if !ok {
		return nil
	}
	appElem := axUIElementCreateApplication(meta.pid)
	if appElem == 0 {
		return nil
	}
	defer cfRelease(appElem)
	if axUIElementSetMessagingTimeout != nil {
		axUIElementSetMessagingTimeout(appElem, 0.15)
	}

	var hit uintptr
	if axUIElementCopyElementAtPosition(appElem, float32(cgX), float32(cgY), &hit) != kAXErrorSuccess || hit == 0 {
		return nil
	}

	const maxAncestors = 16
	deadline := time.Now().Add(45 * time.Millisecond)
	out := make([]SnapRect, 0, 12)
	cur := hit
	defer func() {
		if cur != 0 {
			cfRelease(cur)
		}
	}()

	for step := 0; cur != 0 && step < maxAncestors; step++ {
		if p.isClosed() || p.pointGen.Load() != gen || time.Now().After(deadline) {
			break
		}
		if frame, valid := axReadFrame(cur); valid {
			b := cgRectToMonitorPhys(mon, frame).Intersect(winBounds)
			if b.Dx() >= minSnapElemW && b.Dy() >= minSnapElemH && pt.In(b) {
				out = append(out, SnapRect{
					Title:  axReadTitle(cur),
					Bounds: b,
					Depth:  maxAncestors - step,
				})
			}
		}
		if step == maxAncestors-1 {
			break
		}
		var parent uintptr
		errCode := axUIElementCopyAttributeValue(cur, axAttrParent, &parent)
		cfRelease(cur)
		cur = 0
		if errCode != kAXErrorSuccess || parent == 0 {
			break
		}
		cur = parent
	}
	return DedupeSnapRects(winBounds, out)
}

func (p *ElementProber) collectShallowAX(meta darwinWindowMeta, geos []darwinMonitorGeo, winBounds image.Rectangle) []SnapRect {
	center := image.Pt((winBounds.Min.X+winBounds.Max.X)/2, (winBounds.Min.Y+winBounds.Max.Y)/2)
	mon, ok := findGeoContainingPhysPoint(geos, center)
	if !ok {
		return nil
	}

	appElem := axUIElementCreateApplication(meta.pid)
	if appElem == 0 {
		return nil
	}
	defer cfRelease(appElem)
	if axUIElementSetMessagingTimeout != nil {
		axUIElementSetMessagingTimeout(appElem, 0.15)
	}

	var winsArr uintptr
	if axUIElementCopyAttributeValue(appElem, axAttrWindows, &winsArr) != kAXErrorSuccess || winsArr == 0 {
		return nil
	}
	defer cfRelease(winsArr)

	// Pick the AXWindow whose frame best matches our CGWindowBounds.
	var rootWin uintptr
	bestScore := 0.25
	nWins := cfArrayGetCount(winsArr)
	for i := range nWins {
		w := cfArrayGetValueAtIndex(winsArr, i)
		if w == 0 {
			continue
		}
		if f, valid := axReadFrame(w); valid {
			if sc := rectOverlapScore(f, meta.cgBounds); sc > bestScore {
				bestScore = sc
				rootWin = w
			}
		}
	}
	if rootWin == 0 {
		return nil
	}
	cfRetain(rootWin)

	type node struct {
		elem  uintptr
		depth int
	}
	const maxDepth, maxVisited = 3, 75
	deadline := time.Now().Add(45 * time.Millisecond)
	queue := []node{{elem: rootWin, depth: 0}}
	out := make([]SnapRect, 0, 40)
	visited := 0

	defer func() {
		for _, n := range queue {
			cfRelease(n.elem)
		}
	}()

	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		if p.isClosed() || visited >= maxVisited || time.Now().After(deadline) {
			cfRelease(cur.elem)
			break
		}
		if cur.depth < maxDepth {
			var kids uintptr
			if axUIElementCopyAttributeValue(cur.elem, axAttrChildren, &kids) == kAXErrorSuccess && kids != 0 {
				count := min(cfArrayGetCount(kids), 32)
				for i := range count {
					if p.isClosed() || visited >= maxVisited || time.Now().After(deadline) {
						break
					}
					visited++
					child := cfArrayGetValueAtIndex(kids, i)
					if child == 0 {
						continue
					}
					if f, valid := axReadFrame(child); valid {
						b := cgRectToMonitorPhys(mon, f).Intersect(winBounds)
						if b.Dx() >= minSnapElemW && b.Dy() >= minSnapElemH {
							nextDepth := cur.depth + 1
							out = append(out, SnapRect{
								Title:  axReadTitle(child),
								Bounds: b,
								Depth:  nextDepth,
							})
							if nextDepth < maxDepth {
								cfRetain(child)
								queue = append(queue, node{elem: child, depth: nextDepth})
							}
						}
					}
				}
				cfRelease(kids)
			}
		}
		cfRelease(cur.elem)
	}
	return DedupeSnapRects(winBounds, out)
}
