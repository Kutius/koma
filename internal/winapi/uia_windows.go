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

	uiaTreeScopeElement = 0x1

	uiaPropBoundingRectangle = 30001
	uiaPropName              = 30005
	uiaPropIsOffscreen       = 30022

	// IUIAutomation / IUIAutomation2 vtable slots (Windows SDK UIAutomationClient.h)
	vtblUIAElementFromHandleBuildCache = 10
	vtblUIAGetControlViewWalker        = 14
	vtblUIACreateCacheRequest          = 20
	vtblUIA2PutConnectionTimeout       = 61
	vtblUIA2PutTransactionTimeout      = 63

	// IUIAutomationTreeWalker vtable slots
	vtblWalkerFirstChildBuildCache  = 10
	vtblWalkerNextSiblingBuildCache = 12

	// IUIAutomationCacheRequest vtable slots
	vtblCacheReqAddProperty  = 3
	vtblCacheReqPutTreeScope = 7

	// IUIAutomationElement vtable slots
	vtblElemGetCachedName              = 55
	vtblElemGetCachedIsOffscreen       = 70
	vtblElemGetCachedBoundingRectangle = 75
)

// CLSID_CUIAutomation8 = {E22AD333-B25F-460C-83D0-0581107395C9}
var clsidCUIAutomation8 = windows.GUID{
	Data1: 0xE22AD333,
	Data2: 0xB25F,
	Data3: 0x460C,
	Data4: [8]byte{0x83, 0xD0, 0x05, 0x81, 0x10, 0x73, 0x95, 0xC9},
}

// IID_IUIAutomation2 = {34723AFF-0C9D-49D0-9896-7AB52DF8CD8A}
var iidIUIAutomation2 = windows.GUID{
	Data1: 0x34723AFF,
	Data2: 0x0C9D,
	Data3: 0x49D0,
	Data4: [8]byte{0x98, 0x96, 0x7A, 0xB5, 0x2D, 0xF8, 0xCD, 0x8A},
}

// CLSID_CUIAutomation = {FF48DBA4-60EF-4201-AA87-54103EEF594E}
var clsidCUIAutomation = windows.GUID{
	Data1: 0xFF48DBA4,
	Data2: 0x60EF,
	Data3: 0x4201,
	Data4: [8]byte{0xAA, 0x87, 0x54, 0x10, 0x3E, 0xEF, 0x59, 0x4E},
}

// IID_IUIAutomation = {30CBE57D-D9D0-452A-AB13-7AC5AC4825EE}
var iidIUIAutomation = windows.GUID{
	Data1: 0x30CBE57D,
	Data2: 0xD9D0,
	Data3: 0x452A,
	Data4: [8]byte{0xAB, 0x13, 0x7A, 0xC5, 0xAC, 0x48, 0x25, 0xEE},
}

var (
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

// detectWindowCornerRadius queries DWMWA_WINDOW_CORNER_PREFERENCE and window
// style to estimate the window's logical DIP corner radius (0, 4, or 8).
func detectWindowCornerRadius(hwnd uintptr, maximized bool) int {
	if maximized || hwnd == 0 {
		return 0
	}
	var pref uint32
	r, _, _ := procDwmGetWindowAttribute.Call(
		hwnd,
		dwmwaWindowCornerPreference,
		uintptr(unsafe.Pointer(&pref)),
		unsafe.Sizeof(pref),
	)
	if r == 0 {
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
	style, _, _ := procGetWindowLongPtrW.Call(hwnd, uintptr(styleIdx))
	if (style&(wsCaption|wsThickFrame)) != 0 || (style&wsPopup) == 0 {
		return 8
	}
	return 0
}

// --- Static-callback Win32 child window enumerator (instant <1ms baseline) ---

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
			vis, _, _ := procIsWindowVisible.Call(hwnd)
			if vis == 0 {
				return 1
			}
			var wr winRect
			if ret, _, _ := procGetWindowRect.Call(hwnd, uintptr(unsafe.Pointer(&wr))); ret == 0 {
				return 1
			}
			b := image.Rect(int(wr.Left), int(wr.Top), int(wr.Right), int(wr.Bottom)).Intersect(enumChildParent)
			if b.Dx() < minSnapElemW || b.Dy() < minSnapElemH {
				return 1
			}
			*out = append(*out, SnapRect{
				Title:  windowTitle(hwnd),
				Bounds: b,
				Depth:  1,
			})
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
	enumChildOut = &raw
	enumChildParent = winBounds
	procEnumChildWindows.Call(hwnd, enumChildCB, 0)
	enumChildOut = nil
	enumChildMu.Unlock()
	return DedupeSnapRects(winBounds, raw)
}

// --- Pure-Go COM helpers for Windows UI Automation (reusing package comObj) ---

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

// ElementProber manages a single overlay-session-scoped COM MTA worker thread
// for querying Windows UI Automation element bounds by HWND (bypassing Koma's
// AlwaysOnTop overlay windows cleanly) with latest-wins point coalescing and
// zero leaked threads or COM objects.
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

// NewElementProber starts a dedicated COM MTA UI Automation prober thread.
// Call Close() when the capture session ends.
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

// Close shuts down the COM worker thread and releases all UIA objects.
func (p *ElementProber) Close() {
	if p == nil {
		return
	}
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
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
	p.mu.Unlock()
}

// CollectShallow queries shallow structural sub-regions of hwnd (combining fast
// Win32 child windows with a bounded UIA BFS capped to ~45ms).
func (p *ElementProber) CollectShallow(hwnd uintptr, winBounds image.Rectangle) []SnapRect {
	if p == nil || hwnd == 0 || winBounds.Empty() {
		return EnumChildWindowRects(hwnd, winBounds)
	}
	reply := make(chan []SnapRect, 1)
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return nil
	}
	p.shallowQueue = append(p.shallowQueue, elemProbeReq{
		kind:      probeShallow,
		hwnd:      hwnd,
		winBounds: winBounds,
		reply:     reply,
	})
	p.mu.Unlock()
	p.signalWake()

	select {
	case <-p.closedCh:
		return nil
	case res := <-reply:
		return res
	}
}

// ProbePoint performs a point-guided UIA containment drill-down inside hwnd at
// physical point pt (supporting deep Chromium/Electron/WinUI hierarchies in
// ~5-15ms without walking unrelated subtrees). Rapid calls coalesce via
// latest-wins so stale mouse positions never build up a COM queue backlog.
func (p *ElementProber) ProbePoint(hwnd uintptr, winBounds image.Rectangle, pt image.Point) []SnapRect {
	if p == nil || hwnd == 0 || winBounds.Empty() || !pt.In(winBounds) {
		return nil
	}
	reply := make(chan []SnapRect, 1)
	gen := p.pointGen.Add(1)
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return nil
	}
	if p.pendingPoint != nil {
		p.pendingPoint.reply <- nil
	}
	p.pendingPoint = &elemProbeReq{
		kind:      probePoint,
		hwnd:      hwnd,
		winBounds: winBounds,
		pt:        pt,
		gen:       gen,
		reply:     reply,
	}
	p.mu.Unlock()
	p.signalWake()

	select {
	case <-p.closedCh:
		return nil
	case res := <-reply:
		return res
	}
}

func (p *ElementProber) nextRequest() (elemProbeReq, bool, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return elemProbeReq{}, false, true
	}
	// Prioritize the latest cursor point probe so interactive hover feels instant,
	// falling back to queued per-window shallow structural probes.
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
	uia      *comObj
	walker   *comObj
	cacheReq *comObj
}

func (u *uiaSession) close() {
	if u.cacheReq != nil {
		u.cacheReq.release()
		u.cacheReq = nil
	}
	if u.walker != nil {
		u.walker.release()
		u.walker = nil
	}
	if u.uia != nil {
		u.uia.release()
		u.uia = nil
	}
}

func newUIASession() (*uiaSession, bool) {
	var uia *comObj
	// Prefer CUIAutomation8 + IUIAutomation2 so we can cap cross-process COM
	// connection/transaction timeouts and never stall on a hung desktop app.
	hr, _, _ := procCoCreateInstance.Call(
		uintptr(unsafe.Pointer(&clsidCUIAutomation8)),
		0,
		clsctxInprocServer,
		uintptr(unsafe.Pointer(&iidIUIAutomation2)),
		uintptr(unsafe.Pointer(&uia)),
	)
	if int32(hr) >= 0 && uia != nil {
		const (
			uiaConnectionTimeoutMs  = 150
			uiaTransactionTimeoutMs = 250
		)
		syscall.SyscallN(uia.vtblSlot(vtblUIA2PutConnectionTimeout), uintptr(unsafe.Pointer(uia)), uiaConnectionTimeoutMs)
		syscall.SyscallN(uia.vtblSlot(vtblUIA2PutTransactionTimeout), uintptr(unsafe.Pointer(uia)), uiaTransactionTimeoutMs)
	} else {
		uia = nil
		hr, _, _ = procCoCreateInstance.Call(
			uintptr(unsafe.Pointer(&clsidCUIAutomation)),
			0,
			clsctxInprocServer,
			uintptr(unsafe.Pointer(&iidIUIAutomation)),
			uintptr(unsafe.Pointer(&uia)),
		)
		if int32(hr) < 0 || uia == nil {
			return nil, false
		}
	}

	var walker *comObj
	hr, _, _ = syscall.SyscallN(
		uia.vtblSlot(vtblUIAGetControlViewWalker),
		uintptr(unsafe.Pointer(uia)),
		uintptr(unsafe.Pointer(&walker)),
	)
	if int32(hr) < 0 || walker == nil {
		uia.release()
		return nil, false
	}

	var cacheReq *comObj
	hr, _, _ = syscall.SyscallN(
		uia.vtblSlot(vtblUIACreateCacheRequest),
		uintptr(unsafe.Pointer(uia)),
		uintptr(unsafe.Pointer(&cacheReq)),
	)
	if int32(hr) < 0 || cacheReq == nil {
		walker.release()
		uia.release()
		return nil, false
	}

	syscall.SyscallN(cacheReq.vtblSlot(vtblCacheReqPutTreeScope), uintptr(unsafe.Pointer(cacheReq)), uiaTreeScopeElement)
	syscall.SyscallN(cacheReq.vtblSlot(vtblCacheReqAddProperty), uintptr(unsafe.Pointer(cacheReq)), uiaPropBoundingRectangle)
	syscall.SyscallN(cacheReq.vtblSlot(vtblCacheReqAddProperty), uintptr(unsafe.Pointer(cacheReq)), uiaPropIsOffscreen)
	syscall.SyscallN(cacheReq.vtblSlot(vtblCacheReqAddProperty), uintptr(unsafe.Pointer(cacheReq)), uiaPropName)

	return &uiaSession{uia: uia, walker: walker, cacheReq: cacheReq}, true
}

func (u *uiaSession) elementFromHandle(hwnd uintptr) *comObj {
	var elem *comObj
	hr, _, _ := syscall.SyscallN(
		u.uia.vtblSlot(vtblUIAElementFromHandleBuildCache),
		uintptr(unsafe.Pointer(u.uia)),
		hwnd,
		uintptr(unsafe.Pointer(u.cacheReq)),
		uintptr(unsafe.Pointer(&elem)),
	)
	if int32(hr) < 0 {
		return nil
	}
	return elem
}

func (u *uiaSession) firstChild(elem *comObj) *comObj {
	var child *comObj
	hr, _, _ := syscall.SyscallN(
		u.walker.vtblSlot(vtblWalkerFirstChildBuildCache),
		uintptr(unsafe.Pointer(u.walker)),
		uintptr(unsafe.Pointer(elem)),
		uintptr(unsafe.Pointer(u.cacheReq)),
		uintptr(unsafe.Pointer(&child)),
	)
	if int32(hr) < 0 {
		return nil
	}
	return child
}

func (u *uiaSession) nextSibling(elem *comObj) *comObj {
	var next *comObj
	hr, _, _ := syscall.SyscallN(
		u.walker.vtblSlot(vtblWalkerNextSiblingBuildCache),
		uintptr(unsafe.Pointer(u.walker)),
		uintptr(unsafe.Pointer(elem)),
		uintptr(unsafe.Pointer(u.cacheReq)),
		uintptr(unsafe.Pointer(&next)),
	)
	if int32(hr) < 0 {
		return nil
	}
	return next
}

func readCachedBounds(elem *comObj, winBounds image.Rectangle) (image.Rectangle, bool) {
	if elem == nil {
		return image.Rectangle{}, false
	}
	var offscreen int32
	hr, _, _ := syscall.SyscallN(
		elem.vtblSlot(vtblElemGetCachedIsOffscreen),
		uintptr(unsafe.Pointer(elem)),
		uintptr(unsafe.Pointer(&offscreen)),
	)
	if int32(hr) >= 0 && offscreen != 0 {
		return image.Rectangle{}, false
	}
	var rc winRect
	hr, _, _ = syscall.SyscallN(
		elem.vtblSlot(vtblElemGetCachedBoundingRectangle),
		uintptr(unsafe.Pointer(elem)),
		uintptr(unsafe.Pointer(&rc)),
	)
	if int32(hr) < 0 {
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
	hr, _, _ := syscall.SyscallN(
		elem.vtblSlot(vtblElemGetCachedName),
		uintptr(unsafe.Pointer(elem)),
		uintptr(unsafe.Pointer(&bstr)),
	)
	if int32(hr) >= 0 && bstr != nil {
		return sanitizeSnapTitle(bstrToGoStringAndFree(bstr))
	}
	return ""
}

func (p *ElementProber) run() {
	defer close(p.doneCh)

	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	hr, _, _ := procCoInitializeEx.Call(0, coinitMultithreaded)
	shouldUninit := hr == 0 || hr == sFalse
	if shouldUninit {
		defer procCoUninitialize.Call()
	} else if uint32(hr) != rpcEChangedMode {
		// Drain pending requests gracefully if COM init fails.
		for {
			req, hasReq, closed := p.nextRequest()
			if closed {
				return
			}
			if hasReq {
				req.reply <- nil
				continue
			}
			select {
			case <-p.closedCh:
				return
			case <-p.wakeCh:
			}
		}
	}

	uia, ok := newUIASession()
	if ok {
		defer uia.close()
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
		switch req.kind {
		case probeShallow:
			res := EnumChildWindowRects(req.hwnd, req.winBounds)
			if ok && !p.isClosed() {
				uiaRects := p.collectShallowUIA(uia, req.hwnd, req.winBounds)
				if len(uiaRects) > 0 {
					res = DedupeSnapRects(req.winBounds, append(res, uiaRects...))
				}
			}
			req.reply <- res
		case probePoint:
			if !ok || p.isClosed() || p.pointGen.Load() != req.gen {
				req.reply <- nil
				continue
			}
			req.reply <- p.probePointUIA(uia, req.hwnd, req.winBounds, req.pt, req.gen)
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

	const (
		maxDepth   = 3
		maxVisited = 90
		budget     = 45 * time.Millisecond
	)
	deadline := time.Now().Add(budget)
	queue := make([]node, 0, 64)
	queue = append(queue, node{elem: root, depth: 0})
	out := make([]SnapRect, 0, 48)
	visited := 0

	defer func() {
		for _, n := range queue {
			if n.elem != nil {
				n.elem.release()
			}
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
			child := u.firstChild(cur.elem)
			siblings := 0
			for child != nil && siblings < 32 && visited < maxVisited && !p.isClosed() && !time.Now().After(deadline) {
				visited++
				siblings++
				next := u.nextSibling(child)
				// Read cached bounds & name exactly once per valid child.
				if b, valid := readCachedBounds(child, winBounds); valid {
					nextDepth := cur.depth + 1
					out = append(out, SnapRect{
						Title:  readCachedName(child),
						Bounds: b,
						Depth:  nextDepth,
					})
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
			if child != nil {
				child.release()
			}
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
	defer func() {
		if cur != nil {
			cur.release()
		}
	}()

	const (
		maxDepth   = 16
		maxChecks  = 160
		maxSibling = 48
		budget     = 40 * time.Millisecond
	)
	deadline := time.Now().Add(budget)
	checks := 0
	out := make([]SnapRect, 0, 12)

	for depth := 1; depth <= maxDepth; depth++ {
		if p.isClosed() || p.pointGen.Load() != gen || checks >= maxChecks || time.Now().After(deadline) {
			break
		}
		child := u.firstChild(cur)
		if child == nil {
			break
		}

		var bestElem *comObj
		var bestRect image.Rectangle
		var bestArea int64 = -1
		siblings := 0

		for child != nil && siblings < maxSibling && checks < maxChecks && !p.isClosed() && p.pointGen.Load() == gen && !time.Now().After(deadline) {
			checks++
			siblings++
			next := u.nextSibling(child)
			// Check cheap cached bounds first; defer BSTR Name read until winning sibling is chosen.
			if b, valid := readCachedBounds(child, winBounds); valid && pt.In(b) {
				area := int64(b.Dx()) * int64(b.Dy())
				if bestElem == nil || area < bestArea {
					if bestElem != nil {
						bestElem.release()
					}
					bestElem = child
					bestRect = b
					bestArea = area
				} else {
					child.release()
				}
			} else {
				child.release()
			}
			child = next
		}
		if child != nil {
			child.release()
		}

		if bestElem == nil {
			break
		}
		out = append(out, SnapRect{
			Title:  readCachedName(bestElem),
			Bounds: bestRect,
			Depth:  depth,
		})
		cur.release()
		cur = bestElem
	}

	return DedupeSnapRects(winBounds, out)
}
