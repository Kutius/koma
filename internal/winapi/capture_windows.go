//go:build windows

package winapi

import (
	"fmt"
	"image"
	"strings"
	"sync"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	user32   = windows.NewLazySystemDLL("user32.dll")
	gdi32    = windows.NewLazySystemDLL("gdi32.dll")
	dwmapi   = windows.NewLazySystemDLL("dwmapi.dll")
	shcore   = windows.NewLazySystemDLL("shcore.dll")
	kernel32 = windows.NewLazySystemDLL("kernel32.dll")

	procGetDC                    = user32.NewProc("GetDC")
	procReleaseDC                = user32.NewProc("ReleaseDC")
	procGetSystemMetrics         = user32.NewProc("GetSystemMetrics")
	procEnumDisplayMonitors      = user32.NewProc("EnumDisplayMonitors")
	procGetMonitorInfoW          = user32.NewProc("GetMonitorInfoW")
	procGetDpiForMonitor         = shcore.NewProc("GetDpiForMonitor")
	procCreateCompatibleDC       = gdi32.NewProc("CreateCompatibleDC")
	procDeleteDC                 = gdi32.NewProc("DeleteDC")
	procCreateDIBSection         = gdi32.NewProc("CreateDIBSection")
	procSelectObject             = gdi32.NewProc("SelectObject")
	procDeleteObject             = gdi32.NewProc("DeleteObject")
	procBitBlt                   = gdi32.NewProc("BitBlt")
	procEnumWindows              = user32.NewProc("EnumWindows")
	procIsWindowVisible          = user32.NewProc("IsWindowVisible")
	procIsIconic                 = user32.NewProc("IsIconic")
	procGetWindowRect            = user32.NewProc("GetWindowRect")
	procGetWindowTextW           = user32.NewProc("GetWindowTextW")
	procGetWindowTextLengthW     = user32.NewProc("GetWindowTextLengthW")
	procGetWindowThreadProcess   = user32.NewProc("GetWindowThreadProcessId")
	procGetWindowLongPtrW        = user32.NewProc("GetWindowLongPtrW")
	procIsZoomed                 = user32.NewProc("IsZoomed")
	procEnumChildWindows         = user32.NewProc("EnumChildWindows")
	procGetCurrentProcessId      = kernel32.NewProc("GetCurrentProcessId")
	procGetCurrentProcess        = kernel32.NewProc("GetCurrentProcess")
	procSetProcessWorkingSetSize = kernel32.NewProc("SetProcessWorkingSetSize")
	procDwmGetWindowAttribute    = dwmapi.NewProc("DwmGetWindowAttribute")
)

const (
	smXVirtualScreen  = 76
	smYVirtualScreen  = 77
	smCXVirtualScreen = 78
	smCYVirtualScreen = 79

	srccopy        = 0x00CC0020
	captureBlt     = 0x40000000
	dibRGBColors   = 0
	biRGB          = 0
	mdtEffective   = 0
	monitorPrimary = 1

	dwmwaExtendedFrameBounds    = 9
	dwmwaCloaked                = 14
	dwmwaWindowCornerPreference = 33
	dwmwcpDoNotRound            = 1
	dwmwcpRound                 = 2
	dwmwcpRoundSmall            = 3

	gwlStyle       = -16
	gwlExStyle     = -20
	wsCaption      = 0x00C00000
	wsThickFrame   = 0x00040000
	wsPopup        = 0x80000000
	wsExToolWindow = 0x00000080
	wsExNoActivate = 0x08000000
)

type winRect struct{ Left, Top, Right, Bottom int32 }

type monitorInfoEx struct {
	CbSize    uint32
	RcMonitor winRect
	RcWork    winRect
	DwFlags   uint32
	SzDevice  [32]uint16
}

type bitmapInfoHeader struct {
	BiSize          uint32
	BiWidth         int32
	BiHeight        int32
	BiPlanes        uint16
	BiBitCount      uint16
	BiCompression   uint32
	BiSizeImage     uint32
	BiXPelsPerMeter int32
	BiYPelsPerMeter int32
	BiClrUsed       uint32
	BiClrImportant  uint32
}

type bitmapInfo struct {
	BmiHeader bitmapInfoHeader
	BmiColors [1]uint32
}

// Monitor describes a physical display on Windows.
type Monitor struct {
	Handle       uintptr
	DeviceName   string
	Bounds       image.Rectangle
	Work         image.Rectangle
	DPI          int
	Scale        float64
	Primary      bool
	HDREnabled   bool
	SDRWhiteNits float32
}

// MonitorCapture holds the frozen full-resolution capture of a single monitor.
type MonitorCapture struct {
	Monitor Monitor
	Image   *image.RGBA
	HDR     *HDRFrame
}

// gdiDIB wraps a reusable Win32 screen DC + compatible DC + top-down 32-bit DIBSection.
type gdiDIB struct {
	w, h                         int
	hdcScreen, hdcMem, hBmp, old uintptr
	bits                         unsafe.Pointer
}

func newGDIDIB(w, h int) (*gdiDIB, error) {
	hdcScreen, _, err := procGetDC.Call(0)
	if hdcScreen == 0 {
		return nil, fmt.Errorf("winapi: GetDC failed: %w", err)
	}
	hdcMem, _, err := procCreateCompatibleDC.Call(hdcScreen)
	if hdcMem == 0 {
		procReleaseDC.Call(0, hdcScreen)
		return nil, fmt.Errorf("winapi: CreateCompatibleDC failed: %w", err)
	}
	var bi bitmapInfo
	bi.BmiHeader = bitmapInfoHeader{
		BiSize: uint32(unsafe.Sizeof(bi.BmiHeader)), BiWidth: int32(w), BiHeight: -int32(h),
		BiPlanes: 1, BiBitCount: 32, BiCompression: biRGB,
	}
	var bits unsafe.Pointer
	hBmp, _, err := procCreateDIBSection.Call(hdcMem, uintptr(unsafe.Pointer(&bi)), dibRGBColors, uintptr(unsafe.Pointer(&bits)), 0, 0)
	if hBmp == 0 || bits == nil {
		procDeleteDC.Call(hdcMem)
		procReleaseDC.Call(0, hdcScreen)
		return nil, fmt.Errorf("winapi: CreateDIBSection failed: %w", err)
	}
	oldObj, _, _ := procSelectObject.Call(hdcMem, hBmp)
	return &gdiDIB{w: w, h: h, hdcScreen: hdcScreen, hdcMem: hdcMem, hBmp: hBmp, old: oldObj, bits: bits}, nil
}

func (d *gdiDIB) captureInto(origin image.Point, dst *image.RGBA) (*image.RGBA, error) {
	ret, _, err := procBitBlt.Call(
		d.hdcMem, 0, 0, uintptr(d.w), uintptr(d.h),
		d.hdcScreen, uintptr(origin.X), uintptr(origin.Y), srccopy|captureBlt,
	)
	if ret == 0 {
		return nil, fmt.Errorf("winapi: BitBlt failed: %w", err)
	}
	dst = reusePackedRGBA(dst, d.w, d.h)
	copyBGRAToRGBAImage(dst.Pix, unsafe.Slice((*byte)(d.bits), d.w*d.h*4), d.w, d.h)
	return dst, nil
}

func (d *gdiDIB) close() {
	if d == nil {
		return
	}
	if d.hdcMem != 0 && d.old != 0 {
		procSelectObject.Call(d.hdcMem, d.old)
	}
	if d.hBmp != 0 {
		procDeleteObject.Call(d.hBmp)
	}
	if d.hdcMem != 0 {
		procDeleteDC.Call(d.hdcMem)
	}
	if d.hdcScreen != 0 {
		procReleaseDC.Call(0, d.hdcScreen)
	}
	*d = gdiDIB{}
}

var (
	enumMonitorsOnce sync.Once
	enumMonitorsCB   uintptr
	enumMonitorsMu   sync.Mutex
	enumMonitorsOut  *[]Monitor
)

func initEnumMonitorsCB() {
	enumMonitorsOnce.Do(func() {
		enumMonitorsCB = syscall.NewCallback(func(hMon, hdc uintptr, lprc *winRect, lParam uintptr) uintptr {
			out := enumMonitorsOut
			if out == nil {
				return 1
			}
			var mi monitorInfoEx
			mi.CbSize = uint32(unsafe.Sizeof(mi))
			if ret, _, _ := procGetMonitorInfoW.Call(hMon, uintptr(unsafe.Pointer(&mi))); ret == 0 {
				return 1
			}
			dpi := 96
			var dpiX, dpiY uint32
			if r, _, _ := procGetDpiForMonitor.Call(hMon, mdtEffective, uintptr(unsafe.Pointer(&dpiX)), uintptr(unsafe.Pointer(&dpiY))); r == 0 && dpiX > 0 {
				dpi = int(dpiX)
			}
			*out = append(*out, Monitor{
				Handle:       hMon,
				DeviceName:   windows.UTF16ToString(mi.SzDevice[:]),
				Bounds:       image.Rect(int(mi.RcMonitor.Left), int(mi.RcMonitor.Top), int(mi.RcMonitor.Right), int(mi.RcMonitor.Bottom)),
				Work:         image.Rect(int(mi.RcWork.Left), int(mi.RcWork.Top), int(mi.RcWork.Right), int(mi.RcWork.Bottom)),
				DPI:          dpi,
				Scale:        float64(dpi) / 96.0,
				Primary:      (mi.DwFlags & monitorPrimary) != 0,
				SDRWhiteNits: 80.0,
			})
			return 1
		})
	})
}

func ListMonitors() []Monitor {
	initEnumMonitorsCB()
	enumMonitorsMu.Lock()
	var mons []Monitor
	enumMonitorsOut = &mons
	procEnumDisplayMonitors.Call(0, 0, enumMonitorsCB, 0)
	enumMonitorsOut = nil
	enumMonitorsMu.Unlock()

	if hdrMap := queryMonitorsHDRInfo(); len(hdrMap) > 0 {
		for i := range mons {
			if info, ok := hdrMap[strings.ToUpper(mons[i].DeviceName)]; ok {
				mons[i].HDREnabled = info.HDREnabled
				mons[i].SDRWhiteNits = info.SDRWhiteNits
			}
		}
	}
	return mons
}

func VirtualDesktopBounds() image.Rectangle {
	x, _, _ := procGetSystemMetrics.Call(smXVirtualScreen)
	y, _, _ := procGetSystemMetrics.Call(smYVirtualScreen)
	w, _, _ := procGetSystemMetrics.Call(smCXVirtualScreen)
	h, _, _ := procGetSystemMetrics.Call(smCYVirtualScreen)
	ix, iy := int(int32(x)), int(int32(y))
	return image.Rect(ix, iy, ix+int(int32(w)), iy+int(int32(h)))
}

func CaptureRect(rect image.Rectangle) (*image.RGBA, error) {
	rect = rect.Canon()
	w, h := rect.Dx(), rect.Dy()
	if w <= 0 || h <= 0 {
		return nil, fmt.Errorf("winapi: invalid capture rect %v", rect)
	}
	dib, err := newGDIDIB(w, h)
	if err != nil {
		return nil, err
	}
	defer dib.close()
	return dib.captureInto(rect.Min, nil)
}

func CaptureMonitor(m Monitor) (MonitorCapture, error) {
	return selectMonitorCapture(m, captureMonitorHDRDXGI, CaptureRect, captureMonitorSDRDXGI)
}

func CaptureAllMonitors() ([]MonitorCapture, error) {
	mons := ListMonitors()
	if len(mons) == 0 {
		b := VirtualDesktopBounds()
		img, err := CaptureRect(b)
		if err != nil {
			return nil, err
		}
		return []MonitorCapture{{
			Monitor: Monitor{Bounds: b, Work: b, DPI: 96, Scale: 1, Primary: true, SDRWhiteNits: 80.0},
			Image:   img,
		}}, nil
	}
	if len(mons) == 1 {
		mc, err := CaptureMonitor(mons[0])
		if err != nil {
			return nil, err
		}
		return []MonitorCapture{mc}, nil
	}
	out := make([]MonitorCapture, len(mons))
	errs := make([]error, len(mons))
	var wg sync.WaitGroup
	wg.Add(len(mons))
	for i, m := range mons {
		go func(idx int, mon Monitor) {
			defer wg.Done()
			out[idx], errs[idx] = CaptureMonitor(mon)
		}(i, m)
	}
	wg.Wait()
	for _, err := range errs {
		if err != nil {
			return nil, err
		}
	}
	return out, nil
}

func captureMonitorOrPrimary(mons []Monitor, target *Monitor) (*image.RGBA, Monitor, error) {
	if target != nil {
		mc, err := CaptureMonitor(*target)
		return mc.Image, *target, err
	}
	for _, m := range mons {
		if m.Primary {
			mc, err := CaptureMonitor(m)
			return mc.Image, m, err
		}
	}
	if len(mons) > 0 {
		mc, err := CaptureMonitor(mons[0])
		return mc.Image, mons[0], err
	}
	b := VirtualDesktopBounds()
	img, err := CaptureRect(b)
	return img, Monitor{Bounds: b, Work: b, DPI: 96, Scale: 1, Primary: true, SDRWhiteNits: 80.0}, err
}

func CapturePrimaryMonitor() (*image.RGBA, Monitor, error) {
	return captureMonitorOrPrimary(ListMonitors(), nil)
}

func CaptureActiveMonitor() (*image.RGBA, Monitor, error) {
	mons := ListMonitors()
	if px, py, ok := GetCursorPosPx(); ok {
		if m, found := MonitorAtPoint(mons, image.Pt(px, py)); found {
			return captureMonitorOrPrimary(mons, &m)
		}
	}
	return captureMonitorOrPrimary(mons, nil)
}

func TrimWorkingSet() {
	if hProc, _, _ := procGetCurrentProcess.Call(); hProc != 0 {
		negOne := ^uintptr(0)
		procSetProcessWorkingSetSize.Call(hProc, negOne, negOne)
	}
}
