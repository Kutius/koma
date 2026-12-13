//go:build windows

package winapi

import (
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

const hrInvalidArg uint32 = 0x80070057 // E_INVALIDARG

type comObj struct{ vtbl *uintptr }

func (o *comObj) vtblSlot(slot int) uintptr {
	return *(*uintptr)(unsafe.Add(unsafe.Pointer(o.vtbl), uintptr(slot)*unsafe.Sizeof(uintptr(0))))
}

func (o *comObj) call(slot int, args ...uintptr) uint32 {
	if o == nil || o.vtbl == nil || len(args) > 9 {
		return hrInvalidArg
	}
	var all [10]uintptr
	all[0] = uintptr(unsafe.Pointer(o))
	n := 1 + copy(all[1:], args)
	r, _, _ := syscall.SyscallN(o.vtblSlot(slot), all[:n]...)
	return uint32(r)
}

func (o *comObj) release() {
	if o != nil {
		o.call(2)
	}
}

func (o *comObj) queryInterface(iid *windows.GUID) (*comObj, uint32) {
	var out *comObj
	hr := o.call(0, uintptr(unsafe.Pointer(iid)), uintptr(unsafe.Pointer(&out)))
	return out, hr
}

func (o *comObj) getObj(slot int, args ...uintptr) (*comObj, uint32) {
	if o == nil || o.vtbl == nil || len(args) > 9 {
		return nil, hrInvalidArg
	}
	var out *comObj
	var all [11]uintptr
	all[0] = uintptr(unsafe.Pointer(o))
	n := 1 + copy(all[1:], args)
	all[n] = uintptr(unsafe.Pointer(&out))
	r, _, _ := syscall.SyscallN(o.vtblSlot(slot), all[:n+1]...)
	return out, uint32(r)
}
