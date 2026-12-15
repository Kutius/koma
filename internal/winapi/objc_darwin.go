//go:build darwin

package winapi

import (
	"runtime"
	"sync"
	"unsafe"

	"github.com/ebitengine/purego"
	"github.com/ebitengine/purego/objc"
)

type cgPoint struct {
	X, Y float64
}

type cgSize struct {
	Width, Height float64
}

type cgRect struct {
	Origin cgPoint
	Size   cgSize
}

type nsRange struct {
	Location uintptr
	Length   uintptr
}

const (
	cfStringEncodingUTF8 = 0x08000100
	cfNumberSInt64Type   = 4
	cfNumberFloat64Type  = 6

	kCGImageAlphaPremultipliedLast = 1
	kCGImageAlphaNoneSkipLast      = 5
	kCGBitmapByteOrder32Big        = 4 << 12
	kCGBlendModeCopy               = 17

	kCGWindowListOptionOnScreenOnly     = 1 << 0
	kCGWindowListExcludeDesktopElements = 1 << 4
	kCGNullWindowID                     = 0
	kCGWindowImageDefault               = 0

	kCGEventSourceStateCombinedSessionState = 0
	kCGScrollEventUnitPixel                 = 0
	kCGHIDEventTap                          = 0
	kVK_Escape                              = 0x35
)

var (
	darwinLibsOnce sync.Once

	libObjC uintptr
	libCF   uintptr
	libCG   uintptr
	libAS   uintptr
	libSCK  uintptr
	libVis  uintptr

	poolPushFn uintptr
	poolPopFn  uintptr
	mainNPFn   uintptr

	// Typed objc_msgSend wrappers for floating-point / struct / out-pointer arguments & returns.
	objcMsgRect            func(obj objc.ID, sel objc.SEL) cgRect
	objcMsgFloat64         func(obj objc.ID, sel objc.SEL) float64
	objcMsgSetRect         func(obj objc.ID, sel objc.SEL, r cgRect)
	objcMsgRangeErrID      func(obj objc.ID, sel objc.SEL, rng nsRange, errPtr *objc.ID) objc.ID
	objcMsgPerformRequests func(obj objc.ID, sel objc.SEL, reqs objc.ID, errPtr *objc.ID) bool

	selCacheMu sync.RWMutex
	selCache   = make(map[string]objc.SEL, 64)

	// CoreFoundation
	cfRelease                      func(ref uintptr)
	cfRetain                       func(ref uintptr) uintptr
	cfGetTypeID                    func(ref uintptr) uintptr
	cfStringGetTypeID              func() uintptr
	cfStringCreateWithBytes        func(alloc uintptr, bytes *byte, numBytes int, encoding uint32, isExternal bool) uintptr
	cfStringGetCString             func(str uintptr, buf *byte, bufSize int, encoding uint32) bool
	cfStringGetLength              func(str uintptr) int
	cfNumberGetValue               func(num uintptr, typ int, valuePtr unsafe.Pointer) bool
	cfArrayGetCount                func(arr uintptr) int
	cfArrayGetValueAtIndex         func(arr uintptr, idx int) uintptr
	cfDictionaryGetValue           func(dict uintptr, key uintptr) uintptr
	cfDictionaryCreate             func(alloc uintptr, keys, values unsafe.Pointer, numValues int, keyCB, valCB uintptr) uintptr
	cfBooleanTrue                  uintptr
	cfTypeDictionaryKeyCallBacks   uintptr
	cfTypeDictionaryValueCallBacks uintptr

	// CoreGraphics
	cgGetActiveDisplayList       func(maxDisplays uint32, activeDisplays *uint32, displayCount *uint32) int32
	cgMainDisplayID              func() uint32
	cgDisplayBounds              func(display uint32) cgRect
	cgDisplayCopyDisplayMode     func(display uint32) uintptr
	cgDisplayModeGetPixelWidth   func(mode uintptr) uintptr
	cgDisplayModeGetPixelHeight  func(mode uintptr) uintptr
	cgDisplayModeGetWidth        func(mode uintptr) uintptr
	cgDisplayModeGetHeight       func(mode uintptr) uintptr
	cgDisplayModeRelease         func(mode uintptr)
	cgDisplayCreateImage         func(display uint32) uintptr
	cgDisplayCreateImageForRect  func(display uint32, rect cgRect) uintptr
	cgWindowListCreateImage      func(bounds cgRect, listOption uint32, windowID uint32, imageOption uint32) uintptr
	cgWindowListCopyWindowInfo   func(option uint32, relativeToWindow uint32) uintptr
	cgRectMakeWithDictRep        func(dict uintptr, rect *cgRect) bool
	cgImageGetWidth              func(img uintptr) uintptr
	cgImageGetHeight             func(img uintptr) uintptr
	cgImageCreateWithImageInRect func(img uintptr, rect cgRect) uintptr
	cgImageRelease               func(img uintptr)
	cgImageCreate                func(w, h, bpc, bpp, bpr uintptr, space uintptr, info uint32, provider uintptr, decode uintptr, interp bool, intent int32) uintptr
	cgDataProviderCreateWithData func(info uintptr, data unsafe.Pointer, size uintptr, releaseData uintptr) uintptr
	cgDataProviderRelease        func(provider uintptr)
	cgColorSpaceCreateWithName   func(name uintptr) uintptr
	cgColorSpaceCreateDeviceRGB  func() uintptr
	cgColorSpaceRelease          func(cs uintptr)
	cgBitmapContextCreate        func(data unsafe.Pointer, w, h, bpc, bpr uintptr, space uintptr, info uint32) uintptr
	cgContextSetBlendMode        func(ctx uintptr, mode int32)
	cgContextDrawImage           func(ctx uintptr, rect cgRect, img uintptr)
	cgContextRelease             func(ctx uintptr)

	cgEventCreate                  func(source uintptr) uintptr
	cgEventGetLocation             func(ev uintptr) cgPoint
	cgEventSourceKeyState          func(stateID int32, key uint16) bool
	cgWarpMouseCursorPosition      func(pt cgPoint) int32
	cgEventCreateScrollWheelEvent  func(source uintptr, units uint32, wheelCount uint32, wheel1 int32) uintptr
	cgEventCreateScrollWheelEvent2 func(source uintptr, units uint32, wheelCount uint32, wheel1, wheel2, wheel3 int32) uintptr
	cgEventPost                    func(tap uint32, ev uintptr)

	kCGColorSpaceSRGB  uintptr
	kCGWindowNumber    uintptr
	kCGWindowOwnerPID  uintptr
	kCGWindowOwnerName uintptr
	kCGWindowName      uintptr
	kCGWindowBounds    uintptr
	kCGWindowLayer     uintptr
	kCGWindowAlpha     uintptr
)

func initDarwinLibs() {
	darwinLibsOnce.Do(func() {
		libObjC, _ = purego.Dlopen("/usr/lib/libobjc.A.dylib", purego.RTLD_GLOBAL|purego.RTLD_NOW)
		libSystem, _ := purego.Dlopen("/usr/lib/libSystem.B.dylib", purego.RTLD_GLOBAL|purego.RTLD_NOW)
		_, _ = purego.Dlopen("/System/Library/Frameworks/Foundation.framework/Foundation", purego.RTLD_GLOBAL|purego.RTLD_NOW)
		_, _ = purego.Dlopen("/System/Library/Frameworks/AppKit.framework/AppKit", purego.RTLD_GLOBAL|purego.RTLD_NOW)
		libCF, _ = purego.Dlopen("/System/Library/Frameworks/CoreFoundation.framework/CoreFoundation", purego.RTLD_GLOBAL|purego.RTLD_NOW)
		libCG, _ = purego.Dlopen("/System/Library/Frameworks/CoreGraphics.framework/CoreGraphics", purego.RTLD_GLOBAL|purego.RTLD_NOW)
		libAS, _ = purego.Dlopen("/System/Library/Frameworks/ApplicationServices.framework/ApplicationServices", purego.RTLD_GLOBAL|purego.RTLD_NOW)
		libSCK, _ = purego.Dlopen("/System/Library/Frameworks/ScreenCaptureKit.framework/ScreenCaptureKit", purego.RTLD_GLOBAL|purego.RTLD_NOW)
		libVis, _ = purego.Dlopen("/System/Library/Frameworks/Vision.framework/Vision", purego.RTLD_GLOBAL|purego.RTLD_NOW)

		if libSystem != 0 {
			mainNPFn, _ = purego.Dlsym(libSystem, "pthread_main_np")
		}
		if libObjC != 0 {
			poolPushFn, _ = purego.Dlsym(libObjC, "objc_autoreleasePoolPush")
			poolPopFn, _ = purego.Dlsym(libObjC, "objc_autoreleasePoolPop")

			if msgSend, err := purego.Dlsym(libObjC, "objc_msgSend"); err == nil && msgSend != 0 {
				stret := msgSend
				if runtime.GOARCH == "amd64" {
					if s, err := purego.Dlsym(libObjC, "objc_msgSend_stret"); err == nil && s != 0 {
						stret = s
					}
				}
				purego.RegisterFunc(&objcMsgRect, stret)
				purego.RegisterFunc(&objcMsgFloat64, msgSend)
				purego.RegisterFunc(&objcMsgSetRect, msgSend)
				purego.RegisterFunc(&objcMsgRangeErrID, msgSend)
				purego.RegisterFunc(&objcMsgPerformRequests, msgSend)
			}
		}

		regLib := func(fptr any, lib uintptr, sym string) {
			if lib == 0 {
				return
			}
			if p, err := purego.Dlsym(lib, sym); err == nil && p != 0 {
				purego.RegisterFunc(fptr, p)
			}
		}
		derefSym := func(lib uintptr, sym string) uintptr {
			if lib == 0 {
				return 0
			}
			p, err := purego.Dlsym(lib, sym)
			if err != nil || p == 0 {
				return 0
			}
			return *(*uintptr)(*(*unsafe.Pointer)(unsafe.Pointer(&p)))
		}

		// CoreFoundation
		regLib(&cfRelease, libCF, "CFRelease")
		regLib(&cfRetain, libCF, "CFRetain")
		regLib(&cfGetTypeID, libCF, "CFGetTypeID")
		regLib(&cfStringGetTypeID, libCF, "CFStringGetTypeID")
		regLib(&cfStringCreateWithBytes, libCF, "CFStringCreateWithBytes")
		regLib(&cfStringGetCString, libCF, "CFStringGetCString")
		regLib(&cfStringGetLength, libCF, "CFStringGetLength")
		regLib(&cfNumberGetValue, libCF, "CFNumberGetValue")
		regLib(&cfArrayGetCount, libCF, "CFArrayGetCount")
		regLib(&cfArrayGetValueAtIndex, libCF, "CFArrayGetValueAtIndex")
		regLib(&cfDictionaryGetValue, libCF, "CFDictionaryGetValue")
		regLib(&cfDictionaryCreate, libCF, "CFDictionaryCreate")
		cfBooleanTrue = derefSym(libCF, "kCFBooleanTrue")
		cfTypeDictionaryKeyCallBacks, _ = purego.Dlsym(libCF, "kCFTypeDictionaryKeyCallBacks")
		cfTypeDictionaryValueCallBacks, _ = purego.Dlsym(libCF, "kCFTypeDictionaryValueCallBacks")

		// CoreGraphics
		regLib(&cgGetActiveDisplayList, libCG, "CGGetActiveDisplayList")
		regLib(&cgMainDisplayID, libCG, "CGMainDisplayID")
		regLib(&cgDisplayBounds, libCG, "CGDisplayBounds")
		regLib(&cgDisplayCopyDisplayMode, libCG, "CGDisplayCopyDisplayMode")
		regLib(&cgDisplayModeGetPixelWidth, libCG, "CGDisplayModeGetPixelWidth")
		regLib(&cgDisplayModeGetPixelHeight, libCG, "CGDisplayModeGetPixelHeight")
		regLib(&cgDisplayModeGetWidth, libCG, "CGDisplayModeGetWidth")
		regLib(&cgDisplayModeGetHeight, libCG, "CGDisplayModeGetHeight")
		regLib(&cgDisplayModeRelease, libCG, "CGDisplayModeRelease")
		regLib(&cgDisplayCreateImage, libCG, "CGDisplayCreateImage")
		regLib(&cgDisplayCreateImageForRect, libCG, "CGDisplayCreateImageForRect")
		regLib(&cgWindowListCreateImage, libCG, "CGWindowListCreateImage")
		regLib(&cgWindowListCopyWindowInfo, libCG, "CGWindowListCopyWindowInfo")
		regLib(&cgRectMakeWithDictRep, libCG, "CGRectMakeWithDictionaryRepresentation")
		regLib(&cgImageGetWidth, libCG, "CGImageGetWidth")
		regLib(&cgImageGetHeight, libCG, "CGImageGetHeight")
		regLib(&cgImageCreateWithImageInRect, libCG, "CGImageCreateWithImageInRect")
		regLib(&cgImageRelease, libCG, "CGImageRelease")
		regLib(&cgImageCreate, libCG, "CGImageCreate")
		regLib(&cgDataProviderCreateWithData, libCG, "CGDataProviderCreateWithData")
		regLib(&cgDataProviderRelease, libCG, "CGDataProviderRelease")
		regLib(&cgColorSpaceCreateWithName, libCG, "CGColorSpaceCreateWithName")
		regLib(&cgColorSpaceCreateDeviceRGB, libCG, "CGColorSpaceCreateDeviceRGB")
		regLib(&cgColorSpaceRelease, libCG, "CGColorSpaceRelease")
		regLib(&cgBitmapContextCreate, libCG, "CGBitmapContextCreate")
		regLib(&cgContextSetBlendMode, libCG, "CGContextSetBlendMode")
		regLib(&cgContextDrawImage, libCG, "CGContextDrawImage")
		regLib(&cgContextRelease, libCG, "CGContextRelease")
		regLib(&cgEventCreate, libCG, "CGEventCreate")
		regLib(&cgEventGetLocation, libCG, "CGEventGetLocation")
		regLib(&cgEventSourceKeyState, libCG, "CGEventSourceKeyState")
		regLib(&cgWarpMouseCursorPosition, libCG, "CGWarpMouseCursorPosition")
		regLib(&cgEventCreateScrollWheelEvent, libCG, "CGEventCreateScrollWheelEvent")
		regLib(&cgEventCreateScrollWheelEvent2, libCG, "CGEventCreateScrollWheelEvent2")
		regLib(&cgEventPost, libCG, "CGEventPost")

		kCGColorSpaceSRGB = derefSym(libCG, "kCGColorSpaceSRGB")
		kCGWindowNumber = derefSym(libCG, "kCGWindowNumber")
		kCGWindowOwnerPID = derefSym(libCG, "kCGWindowOwnerPID")
		kCGWindowOwnerName = derefSym(libCG, "kCGWindowOwnerName")
		kCGWindowName = derefSym(libCG, "kCGWindowName")
		kCGWindowBounds = derefSym(libCG, "kCGWindowBounds")
		kCGWindowLayer = derefSym(libCG, "kCGWindowLayer")
		kCGWindowAlpha = derefSym(libCG, "kCGWindowAlpha")

		initDarwinPermissions(libCG, libAS)
		initDarwinAX(libAS)
	})
}

func isMainThread() bool {
	if mainNPFn == 0 {
		return false
	}
	r, _, _ := purego.SyscallN(mainNPFn)
	return int32(r) != 0
}

func sel(name string) objc.SEL {
	selCacheMu.RLock()
	s, ok := selCache[name]
	selCacheMu.RUnlock()
	if ok {
		return s
	}
	s = objc.RegisterName(name)
	selCacheMu.Lock()
	selCache[name] = s
	selCacheMu.Unlock()
	return s
}

func createSRGBColorSpace() uintptr {
	if kCGColorSpaceSRGB != 0 && cgColorSpaceCreateWithName != nil {
		if cs := cgColorSpaceCreateWithName(kCGColorSpaceSRGB); cs != 0 {
			return cs
		}
	}
	if cgColorSpaceCreateDeviceRGB != nil {
		return cgColorSpaceCreateDeviceRGB()
	}
	return 0
}

func withAutoreleasePool(fn func()) {
	initDarwinLibs()
	if poolPushFn == 0 || poolPopFn == 0 {
		fn()
		return
	}
	// ObjC autorelease pools are strictly thread-local; lock the OS thread so
	// Go's scheduler cannot migrate the goroutine between push and pop.
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	pool, _, _ := purego.SyscallN(poolPushFn)
	defer purego.SyscallN(poolPopFn, pool)
	fn()
}

func nsString(s string) objc.ID {
	if len(s) == 0 {
		return objc.ID(objc.GetClass("NSString")).Send(sel("string"))
	}
	b := append([]byte(s), 0)
	res := objc.ID(objc.GetClass("NSString")).Send(sel("stringWithUTF8String:"), &b[0])
	runtime.KeepAlive(b)
	return res
}

func goStringFromNS(str objc.ID) string {
	if str == 0 {
		return ""
	}
	p := str.Send(sel("UTF8String"))
	if p == 0 {
		return ""
	}
	return cStrToGo(uintptr(p))
}

func cStrToGo(ptr uintptr) string {
	if ptr == 0 {
		return ""
	}
	buf := unsafe.Slice((*byte)(*(*unsafe.Pointer)(unsafe.Pointer(&ptr))), 1<<20)
	for i, b := range buf {
		if b == 0 {
			return string(buf[:i])
		}
	}
	return ""
}

func cfString(s string) uintptr {
	if cfStringCreateWithBytes == nil {
		return 0
	}
	if len(s) == 0 {
		var zero byte
		return cfStringCreateWithBytes(0, &zero, 0, cfStringEncodingUTF8, false)
	}
	b := []byte(s)
	ref := cfStringCreateWithBytes(0, &b[0], len(b), cfStringEncodingUTF8, false)
	runtime.KeepAlive(b)
	return ref
}

func goStringFromCF(ref uintptr) string {
	if ref == 0 || cfStringGetLength == nil || cfStringGetCString == nil {
		return ""
	}
	if cfGetTypeID != nil && cfStringGetTypeID != nil && cfGetTypeID(ref) != cfStringGetTypeID() {
		return ""
	}
	n := cfStringGetLength(ref)
	if n <= 0 {
		return ""
	}
	bufSize := n*4 + 1
	buf := make([]byte, bufSize)
	if !cfStringGetCString(ref, &buf[0], bufSize, cfStringEncodingUTF8) {
		return ""
	}
	for i, b := range buf {
		if b == 0 {
			return string(buf[:i])
		}
	}
	return string(buf)
}

func cfNumberInt(ref uintptr) (int, bool) {
	if ref == 0 || cfNumberGetValue == nil {
		return 0, false
	}
	var v int64
	if !cfNumberGetValue(ref, cfNumberSInt64Type, unsafe.Pointer(&v)) {
		return 0, false
	}
	return int(v), true
}

func cfNumberFloat64(ref uintptr) (float64, bool) {
	if ref == 0 || cfNumberGetValue == nil {
		return 0, false
	}
	var v float64
	if !cfNumberGetValue(ref, cfNumberFloat64Type, unsafe.Pointer(&v)) {
		return 0, false
	}
	return v, true
}

func nsArrayItems(arr objc.ID) []objc.ID {
	if arr == 0 {
		return nil
	}
	n := int(arr.Send(sel("count")))
	if n <= 0 {
		return nil
	}
	out := make([]objc.ID, n)
	selAt := sel("objectAtIndex:")
	for i := range n {
		out[i] = arr.Send(selAt, uintptr(i))
	}
	return out
}

func nsArrayFromIDs(items ...objc.ID) objc.ID {
	cls := objc.ID(objc.GetClass("NSMutableArray"))
	arr := cls.Send(sel("arrayWithCapacity:"), uintptr(len(items)))
	selAdd := sel("addObject:")
	for _, it := range items {
		if it != 0 {
			arr.Send(selAdd, it)
		}
	}
	return arr
}

func objcRespondsTo(obj objc.ID, selName string) bool {
	if obj == 0 {
		return false
	}
	return obj.Send(sel("respondsToSelector:"), sel(selName)) != 0
}
