//go:build windows

package winapi

import (
	"image"
	"runtime"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	ole32    = windows.NewLazySystemDLL("ole32.dll")
	oleaut32 = windows.NewLazySystemDLL("oleaut32.dll")

	procCoInitializeEx   = ole32.NewProc("CoInitializeEx")
	procCoUninitialize   = ole32.NewProc("CoUninitialize")
	procCoCreateInstance = ole32.NewProc("CoCreateInstance")
	procSysFreeString    = oleaut32.NewProc("SysFreeString")
)

const (
	coinitMultithreaded = 0x0
	clsctxInprocServer  = 0x1
	sFalse              = 0x1
	rpcEChangedMode     = 0x80010106

	uiaTreeScopeElement      = 0x1
	uiaPropBoundingRectangle = 30001
	uiaPropName              = 30005
	uiaPropIsOffscreen       = 30022

	vtblUIAElementFromHandleBuildCache = 10
	vtblUIAGetControlViewWalker        = 14
	vtblUIACreateCacheRequest          = 20
	vtblUIA2PutConnectionTimeout       = 61
	vtblUIA2PutTransactionTimeout      = 63
	vtblWalkerFirstChildBuildCache     = 10
	vtblWalkerNextSiblingBuildCache    = 12
	vtblCacheReqAddProperty            = 3
	vtblCacheReqPutTreeScope           = 7
	vtblElemGetCachedName              = 55
	vtblElemGetCachedIsOffscreen       = 70
	vtblElemGetCachedBoundingRectangle = 75
)

var (
	clsidCUIAutomation8 = windows.GUID{Data1: 0xE22AD333, Data2: 0xB25F, Data3: 0x460C, Data4: [8]byte{0x83, 0xD0, 0x05, 0x81, 0x10, 0x73, 0x95, 0xC9}}
	iidIUIAutomation2   = windows.GUID{Data1: 0x34723AFF, Data2: 0x0C9D, Data3: 0x49D0, Data4: [8]byte{0x98, 0x96, 0x7A, 0xB5, 0x2D, 0xF8, 0xCD, 0x8A}}
	clsidCUIAutomation  = windows.GUID{Data1: 0xFF48DBA4, Data2: 0x60EF, Data3: 0x4201, Data4: [8]byte{0xAA, 0x87, 0x54, 0x10, 0x3E, 0xEF, 0x59, 0x4E}}
	iidIUIAutomation    = windows.GUID{Data1: 0x30CBE57D, Data2: 0xD9D0, Data3: 0x452A, Data4: [8]byte{0xAB, 0x13, 0x7A, 0xC5, 0xAC, 0x48, 0x25, 0xEE}}

	win11CheckOnce sync.Once
	win11Detected  bool
)

func isWindows11OrLater() bool {
	win11CheckOnce.Do(func() {
		major, _, build := windows.RtlGetNtVersionNumbers()
		win11Detected = major > 10 || (major == 10 && build >= 22000)
	})
	return win11Detected
}

func detectWindowCornerRadius(hwnd uintptr, maximized bool) int {
	if maximized || hwnd == 0 {
		return 0
	}
	var pref uint32
	if r, _, _ := procDwmGetWindowAttribute.Call(hwnd, dwmwaWindowCornerPreference, uintptr(unsafe.Pointer(&pref)), unsafe.Sizeof(pref)); r == 0 {
		switch pref {
		case dwmwcpDoNotRound:
			return 0
		case dwmwcpRoundSmall:
			return 4
		case dwmwcpRound:
			return 8
		}
	}
	if !isWindows11OrLater() {
		return 0
	}
	styleIdx := int32(gwlStyle)
	if style, _, _ := procGetWindowLongPtrW.Call(hwnd, uintptr(styleIdx)); (style&(wsCaption|wsThickFrame)) != 0 || (style&wsPopup) == 0 {
		return 8
	}
	return 0
}

// --- Static-callback Win32 child window enumerator ---

var (
	enumChildOnce   sync.Once
	enumChildCB     uintptr
	enumChildMu     sync.Mutex
	enumChildOut    *[]SnapRect
	enumChildParent image.Rectangle
)

func initEnumChildCB() {
	enumChildOnce.Do(func() {
		enumChildCB = syscall.NewCallback(func(hwnd, lParam uintptr) uintptr {
			out := enumChildOut
			if out == nil || len(*out) >= 128 {
				return 0
			}
			if vis, _, _ := procIsWindowVisible.Call(hwnd); vis == 0 {
				return 1
			}
			var wr winRect
			if ret, _, _ := procGetWindowRect.Call(hwnd, uintptr(unsafe.Pointer(&wr))); ret == 0 {
				return 1
			}
			b := image.Rect(int(wr.Left), int(wr.Top), int(wr.Right), int(wr.Bottom)).Intersect(enumChildParent)
			if b.Dx() >= minSnapElemW && b.Dy() >= minSnapElemH {
				*out = append(*out, SnapRect{Title: windowTitle(hwnd), Bounds: b, Depth: 1})
			}
			return 1
		})
	})
}

// EnumChildWindowRects enumerates visible Win32 child HWNDs inside hwnd.
func EnumChildWindowRects(hwnd uintptr, winBounds image.Rectangle) []SnapRect {
	if hwnd == 0 || winBounds.Empty() {
		return nil
	}
	initEnumChildCB()
	enumChildMu.Lock()
	var raw []SnapRect
	enumChildOut, enumChildParent = &raw, winBounds
	procEnumChildWindows.Call(hwnd, enumChildCB, 0)
	enumChildOut = nil
	enumChildMu.Unlock()
	return DedupeSnapRects(winBounds, raw)
}

func bstrToGoStringAndFree(bstr *uint16) string {
	if bstr == nil {
		return ""
	}
	defer procSysFreeString.Call(uintptr(unsafe.Pointer(bstr)))
	return windows.UTF16PtrToString(bstr)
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

// ElementProber manages a single overlay-session COM MTA worker thread for Windows UI Automation.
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
	if p == nil || hwnd == 0 || winBounds.Empty() {
		return EnumChildWindowRects(hwnd, winBounds)
	}
	return p.enqueueAndWait(elemProbeReq{kind: probeShallow, hwnd: hwnd, winBounds: winBounds, reply: make(chan []SnapRect, 1)})
}

func (p *ElementProber) ProbePoint(hwnd uintptr, winBounds image.Rectangle, pt image.Point) []SnapRect {
	if p == nil || hwnd == 0 || winBounds.Empty() || !pt.In(winBounds) {
		return nil
	}
	return p.enqueueAndWait(elemProbeReq{
		kind: probePoint, hwnd: hwnd, winBounds: winBounds, pt: pt,
		gen: p.pointGen.Add(1), reply: make(chan []SnapRect, 1),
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

type uiaSession struct {
	uia, walker, cacheReq *comObj
}

func (u *uiaSession) close() {
	u.cacheReq.release()
	u.walker.release()
	u.uia.release()
	u.cacheReq, u.walker, u.uia = nil, nil, nil
}

func newUIASession() (*uiaSession, bool) {
	var uia *comObj
	if hr, _, _ := procCoCreateInstance.Call(uintptr(unsafe.Pointer(&clsidCUIAutomation8)), 0, clsctxInprocServer, uintptr(unsafe.Pointer(&iidIUIAutomation2)), uintptr(unsafe.Pointer(&uia))); int32(hr) >= 0 && uia != nil {
		uia.call(vtblUIA2PutConnectionTimeout, 150)
		uia.call(vtblUIA2PutTransactionTimeout, 250)
	} else {
		uia = nil
		if hr, _, _ := procCoCreateInstance.Call(uintptr(unsafe.Pointer(&clsidCUIAutomation)), 0, clsctxInprocServer, uintptr(unsafe.Pointer(&iidIUIAutomation)), uintptr(unsafe.Pointer(&uia))); int32(hr) < 0 || uia == nil {
			return nil, false
		}
	}

	walker, hr := uia.getObj(vtblUIAGetControlViewWalker)
	if int32(hr) < 0 || walker == nil {
		uia.release()
		return nil, false
	}
	cacheReq, hr := uia.getObj(vtblUIACreateCacheRequest)
	if int32(hr) < 0 || cacheReq == nil {
		walker.release()
		uia.release()
		return nil, false
	}

	cacheReq.call(vtblCacheReqPutTreeScope, uiaTreeScopeElement)
	cacheReq.call(vtblCacheReqAddProperty, uiaPropBoundingRectangle)
	cacheReq.call(vtblCacheReqAddProperty, uiaPropIsOffscreen)
	cacheReq.call(vtblCacheReqAddProperty, uiaPropName)
	return &uiaSession{uia: uia, walker: walker, cacheReq: cacheReq}, true
}

func (u *uiaSession) elementFromHandle(hwnd uintptr) *comObj {
	if elem, hr := u.uia.getObj(vtblUIAElementFromHandleBuildCache, hwnd, uintptr(unsafe.Pointer(u.cacheReq))); int32(hr) >= 0 {
		return elem
	}
	return nil
}

func (u *uiaSession) walk(slot int, elem *comObj) *comObj {
	if next, hr := u.walker.getObj(slot, uintptr(unsafe.Pointer(elem)), uintptr(unsafe.Pointer(u.cacheReq))); int32(hr) >= 0 {
		return next
	}
	return nil
}

func readCachedBounds(elem *comObj, winBounds image.Rectangle) (image.Rectangle, bool) {
	if elem == nil {
		return image.Rectangle{}, false
	}
	var offscreen int32
	if int32(elem.call(vtblElemGetCachedIsOffscreen, uintptr(unsafe.Pointer(&offscreen)))) >= 0 && offscreen != 0 {
		return image.Rectangle{}, false
	}
	var rc winRect
	if int32(elem.call(vtblElemGetCachedBoundingRectangle, uintptr(unsafe.Pointer(&rc)))) < 0 {
		return image.Rectangle{}, false
	}
	b := image.Rect(int(rc.Left), int(rc.Top), int(rc.Right), int(rc.Bottom)).Intersect(winBounds)
	if b.Dx() < minSnapElemW || b.Dy() < minSnapElemH {
		return image.Rectangle{}, false
	}
	return b, true
}

func readCachedName(elem *comObj) string {
	if elem == nil {
		return ""
	}
	var bstr *uint16
	if int32(elem.call(vtblElemGetCachedName, uintptr(unsafe.Pointer(&bstr)))) >= 0 && bstr != nil {
		return sanitizeSnapTitle(bstrToGoStringAndFree(bstr))
	}
	return ""
}

func (p *ElementProber) run() {
	defer close(p.doneCh)
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	hr, _, _ := procCoInitializeEx.Call(0, coinitMultithreaded)
	comOK := hr == 0 || hr == sFalse || uint32(hr) == rpcEChangedMode
	if hr == 0 || hr == sFalse {
		defer procCoUninitialize.Call()
	}

	var uia *uiaSession
	var uiaOK bool
	if comOK {
		uia, uiaOK = newUIASession()
		if uiaOK {
			defer uia.close()
		}
	}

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
		if !comOK {
			req.reply <- nil
			continue
		}
		switch req.kind {
		case probeShallow:
			res := EnumChildWindowRects(req.hwnd, req.winBounds)
			if uiaOK && !p.isClosed() {
				if uiaRects := p.collectShallowUIA(uia, req.hwnd, req.winBounds); len(uiaRects) > 0 {
					res = DedupeSnapRects(req.winBounds, append(res, uiaRects...))
				}
			}
			req.reply <- res
		case probePoint:
			if !uiaOK || p.isClosed() || p.pointGen.Load() != req.gen {
				req.reply <- nil
			} else {
				req.reply <- p.probePointUIA(uia, req.hwnd, req.winBounds, req.pt, req.gen)
			}
		}
	}
}

func (p *ElementProber) isClosed() bool {
	select {
	case <-p.closedCh:
		return true
	default:
		return false
	}
}

func (p *ElementProber) collectShallowUIA(u *uiaSession, hwnd uintptr, winBounds image.Rectangle) []SnapRect {
	root := u.elementFromHandle(hwnd)
	if root == nil {
		return nil
	}
	type node struct {
		elem  *comObj
		depth int
	}
	const maxDepth, maxVisited, budget = 3, 90, 45 * time.Millisecond
	deadline := time.Now().Add(budget)
	queue := []node{{elem: root, depth: 0}}
	out := make([]SnapRect, 0, 48)
	visited := 0

	defer func() {
		for _, n := range queue {
			n.elem.release()
		}
	}()

	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		if p.isClosed() || visited >= maxVisited || time.Now().After(deadline) {
			cur.elem.release()
			break
		}
		if cur.depth < maxDepth {
			child := u.walk(vtblWalkerFirstChildBuildCache, cur.elem)
			for siblings := 0; child != nil && siblings < 32 && visited < maxVisited && !p.isClosed() && !time.Now().After(deadline); siblings++ {
				visited++
				next := u.walk(vtblWalkerNextSiblingBuildCache, child)
				if b, valid := readCachedBounds(child, winBounds); valid {
					nextDepth := cur.depth + 1
					out = append(out, SnapRect{Title: readCachedName(child), Bounds: b, Depth: nextDepth})
					if nextDepth < maxDepth {
						queue = append(queue, node{elem: child, depth: nextDepth})
					} else {
						child.release()
					}
				} else {
					child.release()
				}
				child = next
			}
			child.release()
		}
		cur.elem.release()
	}
	return out
}

func (p *ElementProber) probePointUIA(u *uiaSession, hwnd uintptr, winBounds image.Rectangle, pt image.Point, gen uint64) []SnapRect {
	cur := u.elementFromHandle(hwnd)
	if cur == nil {
		return nil
	}
	defer func() { cur.release() }()

	const maxDepth, maxChecks, maxSibling, budget = 16, 160, 48, 40 * time.Millisecond
	deadline := time.Now().Add(budget)
	checks := 0
	out := make([]SnapRect, 0, 12)

	for depth := 1; depth <= maxDepth; depth++ {
		if p.isClosed() || p.pointGen.Load() != gen || checks >= maxChecks || time.Now().After(deadline) {
			break
		}
		child := u.walk(vtblWalkerFirstChildBuildCache, cur)
		if child == nil {
			break
		}
		var bestElem *comObj
		var bestRect image.Rectangle
		var bestArea int64 = -1

		for siblings := 0; child != nil && siblings < maxSibling && checks < maxChecks && !p.isClosed() && p.pointGen.Load() == gen && !time.Now().After(deadline); siblings++ {
			checks++
			next := u.walk(vtblWalkerNextSiblingBuildCache, child)
			if b, valid := readCachedBounds(child, winBounds); valid && pt.In(b) {
				area := int64(b.Dx()) * int64(b.Dy())
				if bestElem == nil || area < bestArea {
					bestElem.release()
					bestElem, bestRect, bestArea = child, b, area
				} else {
					child.release()
				}
			} else {
				child.release()
			}
			child = next
		}
		child.release()
		if bestElem == nil {
			break
		}
		out = append(out, SnapRect{Title: readCachedName(bestElem), Bounds: bestRect, Depth: depth})
		cur.release()
		cur = bestElem
	}
	return DedupeSnapRects(winBounds, out)
}
