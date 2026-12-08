//go:build windows

package plugin

import (
	"errors"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	modCrypt32           = windows.NewLazySystemDLL("crypt32.dll")
	procCryptProtect     = modCrypt32.NewProc("CryptProtectData")
	procCryptUnprotect   = modCrypt32.NewProc("CryptUnprotectData")
	dpapiEntropy         = []byte("koma-plugin-secret-v1")
	cryptProtectUIForbid = uintptr(0x01)
)

type dataBlob struct {
	cbData uint32
	pbData *byte
}

func bytesToBlob(b []byte) *dataBlob {
	if len(b) == 0 {
		return &dataBlob{}
	}
	return &dataBlob{
		cbData: uint32(len(b)),
		pbData: &b[0],
	}
}

func (b *dataBlob) toBytes() []byte {
	if b == nil || b.cbData == 0 || b.pbData == nil {
		return nil
	}
	src := unsafe.Slice(b.pbData, b.cbData)
	out := make([]byte, len(src))
	copy(out, src)
	return out
}

// protectSecret encrypts secret bytes bound to the current Windows user via DPAPI.
func protectSecret(plain []byte) ([]byte, error) {
	if len(plain) == 0 {
		return nil, nil
	}
	inBlob := bytesToBlob(plain)
	entBlob := bytesToBlob(dpapiEntropy)
	var outBlob dataBlob
	r1, _, err := procCryptProtect.Call(
		uintptr(unsafe.Pointer(inBlob)),
		0,
		uintptr(unsafe.Pointer(entBlob)),
		0,
		0,
		cryptProtectUIForbid,
		uintptr(unsafe.Pointer(&outBlob)),
	)
	if r1 == 0 {
		if err != nil && err != syscall.Errno(0) {
			return nil, err
		}
		return nil, errors.New("CryptProtectData failed")
	}
	defer func() {
		if outBlob.pbData != nil {
			_, _ = windows.LocalFree(windows.Handle(unsafe.Pointer(outBlob.pbData)))
		}
	}()
	return outBlob.toBytes(), nil
}

// unprotectSecret decrypts DPAPI-protected secret bytes for the current Windows user.
func unprotectSecret(cipher []byte) ([]byte, error) {
	if len(cipher) == 0 {
		return nil, nil
	}
	inBlob := bytesToBlob(cipher)
	entBlob := bytesToBlob(dpapiEntropy)
	var outBlob dataBlob
	r1, _, err := procCryptUnprotect.Call(
		uintptr(unsafe.Pointer(inBlob)),
		0,
		uintptr(unsafe.Pointer(entBlob)),
		0,
		0,
		cryptProtectUIForbid,
		uintptr(unsafe.Pointer(&outBlob)),
	)
	if r1 == 0 {
		if err != nil && err != syscall.Errno(0) {
			return nil, err
		}
		return nil, errors.New("CryptUnprotectData failed")
	}
	defer func() {
		if outBlob.pbData != nil {
			_, _ = windows.LocalFree(windows.Handle(unsafe.Pointer(outBlob.pbData)))
		}
	}()
	return outBlob.toBytes(), nil
}
