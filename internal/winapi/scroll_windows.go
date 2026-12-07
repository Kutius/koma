//go:build windows

package winapi

import (
	"errors"
	"fmt"
	"image"
	"unsafe"
)

var (
	procWindowFromPoint     = user32.NewProc("WindowFromPoint")
	procGetAncestor         = user32.NewProc("GetAncestor")
	procSetForegroundWindow = user32.NewProc("SetForegroundWindow")
	procPostMessageW        = user32.NewProc("PostMessageW")
	procSendInput           = user32.NewProc("SendInput")
	procGetCursorPos        = user32.NewProc("GetCursorPos")
	procSetCursorPos        = user32.NewProc("SetCursorPos")
	procGetAsyncKeyState    = user32.NewProc("GetAsyncKeyState")
)

const (
	wmMouseWheel    = 0x020A
	inputMouseType  = 0
	mouseEventWheel = 0x0800
	vkEscape        = 0x1B
	gaRoot          = 2
	WheelDelta      = 120
)

type winPoint struct{ X, Y int32 }

type mouseInput struct {
	dx, dy        int32
	mouseData     uint32
	dwFlags, time uint32
	dwExtraInfo   uintptr
}

type sendMouseInput struct {
	typ, pad uint32
	mi       mouseInput
}

// ScreenGrabber caches a GDI DIBSection (or persistent DXGI HDR session) for repeated
// zero-allocation captures of a fixed physical rectangle during scrolling capture.
type ScreenGrabber struct {
	rect   image.Rectangle
	hdr    *dxgiHDRGrabber
	gdi    *gdiDIB
	closed bool
}

func NewScreenGrabber(rect image.Rectangle) (*ScreenGrabber, error) {
	rect = rect.Canon()
	w, h := rect.Dx(), rect.Dy()
	if w <= 0 || h <= 0 {
		return nil, fmt.Errorf("winapi: invalid grabber rect %v", rect)
	}
	g := &ScreenGrabber{rect: rect}

	center := image.Pt(rect.Min.X+w/2, rect.Min.Y+h/2)
	for _, mon := range ListMonitors() {
		if mon.HDREnabled && center.In(mon.Bounds) && rect.Intersect(mon.Bounds) == rect {
			if hg, err := newDXGIHDRGrabber(mon, rect); err == nil {
				g.hdr = hg
				return g, nil
			}
			break
		}
	}
	dib, err := newGDIDIB(w, h)
	if err != nil {
		return nil, err
	}
	g.gdi = dib
	return g, nil
}

// CaptureRectAuto captures rect using HDR-aware DXGI tone mapping on HDR monitors,
// or fast GDI BitBlt on SDR monitors / fallback.
func CaptureRectAuto(rect image.Rectangle) (*image.RGBA, error) {
	g, err := NewScreenGrabber(rect)
	if err != nil {
		return nil, err
	}
	defer g.Close()
	img, err := g.GrabInto(nil)
	if err != nil {
		return CaptureRect(rect)
	}
	if g.hdr != nil && IsRGBAAllBlack(img) {
		if gdi, gerr := CaptureRect(rect); gerr == nil && !IsRGBAAllBlack(gdi) {
			return gdi, nil
		}
	}
	return img, nil
}

func (g *ScreenGrabber) ResetSessionPeak() {
	if g != nil && g.hdr != nil {
		g.hdr.ResetPeak()
	}
}

func (g *ScreenGrabber) GrabInto(dst *image.RGBA) (*image.RGBA, error) {
	if g == nil || g.closed {
		return nil, fmt.Errorf("winapi: ScreenGrabber is closed")
	}
	if g.hdr != nil {
		out, err := g.hdr.GrabInto(dst)
		if err == nil || errors.Is(err, errHDRNoFrameYet) {
			return out, err
		}
		g.hdr.Close()
		g.hdr = nil
	}
	if g.gdi == nil {
		dib, err := newGDIDIB(g.rect.Dx(), g.rect.Dy())
		if err != nil {
			return nil, err
		}
		g.gdi = dib
	}
	return g.gdi.captureInto(g.rect.Min, dst)
}

func (g *ScreenGrabber) Close() {
	if g == nil || g.closed {
		return
	}
	g.closed = true
	if g.hdr != nil {
		g.hdr.Close()
		g.hdr = nil
	}
	g.gdi.close()
	g.gdi = nil
}

func otherProcessWindowAt(screenPxX, screenPxY int) uintptr {
	packedPt := uintptr(uint32(int32(screenPxX))) | (uintptr(uint32(int32(screenPxY))) << 32)
	hwnd, _, _ := procWindowFromPoint.Call(packedPt)
	if hwnd == 0 {
		return 0
	}
	selfPID, _, _ := procGetCurrentProcessId.Call()
	var pid uint32
	procGetWindowThreadProcess.Call(hwnd, uintptr(unsafe.Pointer(&pid)))
	if uintptr(pid) == selfPID {
		return 0
	}
	return hwnd
}

func ScrollWindowAt(screenPxX, screenPxY, wheelDelta int, useSendInput bool) bool {
	if !useSendInput {
		hwnd := otherProcessWindowAt(screenPxX, screenPxY)
		if hwnd == 0 {
			return false
		}
		wParam := uintptr(uint16(int16(wheelDelta))) << 16
		lParam := uintptr(uint16(int16(screenPxX))) | (uintptr(uint16(int16(screenPxY))) << 16)
		r, _, _ := procPostMessageW.Call(hwnd, wmMouseWheel, wParam, lParam)
		return r != 0
	}
	procSetCursorPos.Call(uintptr(int32(screenPxX)), uintptr(int32(screenPxY)))
	inp := sendMouseInput{
		typ: inputMouseType,
		mi:  mouseInput{mouseData: uint32(int32(wheelDelta)), dwFlags: mouseEventWheel},
	}
	sent, _, _ := procSendInput.Call(1, uintptr(unsafe.Pointer(&inp)), unsafe.Sizeof(inp))
	return sent == 1
}

func ActivateWindowAt(screenPxX, screenPxY int) bool {
	target := otherProcessWindowAt(screenPxX, screenPxY)
	if target != 0 {
		if root, _, _ := procGetAncestor.Call(target, gaRoot); root != 0 {
			target = root
		}
	} else {
		pt := image.Pt(screenPxX, screenPxY)
		for _, w := range ListVisibleWindows() {
			if pt.In(w.Bounds) {
				target = w.Handle
				break
			}
		}
	}
	if target == 0 {
		return false
	}
	r, _, _ := procSetForegroundWindow.Call(target)
	return r != 0
}

func GetCursorPosPx() (x, y int, ok bool) {
	var pt winPoint
	if r, _, _ := procGetCursorPos.Call(uintptr(unsafe.Pointer(&pt))); r == 0 {
		return 0, 0, false
	}
	return int(pt.X), int(pt.Y), true
}

func IsEscapePressed() bool {
	r, _, _ := procGetAsyncKeyState.Call(vkEscape)
	return r&0x8000 != 0
}
