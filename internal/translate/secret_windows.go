//go:build windows

package translate

import (
	"encoding/base64"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	dpapiPrefix            = "dpapi:"
	cryptProtectUIForbid   = 0x1
)

var (
	crypt32DLL             = windows.NewLazySystemDLL("crypt32.dll")
	procCryptProtectData   = crypt32DLL.NewProc("CryptProtectData")
	procCryptUnprotectData = crypt32DLL.NewProc("CryptUnprotectData")
)

type dataBlob struct {
	cbData uint32
	pbData *byte
}

// ProtectSecret encrypts a sensitive API key with Windows DPAPI bound to the
// current user account so plaintext credentials never touch settings.json.
func ProtectSecret(plain string) string {
	plain = strings.TrimSpace(plain)
	if plain == "" {
		return ""
	}
	raw := []byte(plain)
	in := dataBlob{cbData: uint32(len(raw)), pbData: &raw[0]}
	var out dataBlob
	r, _, _ := procCryptProtectData.Call(
		uintptr(unsafe.Pointer(&in)),
		0,
		0,
		0,
		0,
		cryptProtectUIForbid,
		uintptr(unsafe.Pointer(&out)),
	)
	if out.pbData != nil {
		defer windows.LocalFree(windows.Handle(unsafe.Pointer(out.pbData)))
	}
	if r == 0 || out.pbData == nil || out.cbData == 0 {
		return obfuscateSecret(plain)
	}
	cipher := make([]byte, out.cbData)
	copy(cipher, unsafe.Slice(out.pbData, out.cbData))
	return dpapiPrefix + base64.StdEncoding.EncodeToString(cipher)
}

// UnprotectSecret decrypts a persisted DPAPI or obfuscated secret back into memory.
// Plaintext values (e.g. manually edited in settings.json) pass through cleanly.
func UnprotectSecret(stored string) string {
	stored = strings.TrimSpace(stored)
	if stored == "" {
		return ""
	}
	if strings.HasPrefix(stored, obfPrefix) {
		return deobfuscateSecret(stored)
	}
	if !strings.HasPrefix(stored, dpapiPrefix) {
		return stored
	}
	cipher, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(stored, dpapiPrefix))
	if err != nil || len(cipher) == 0 {
		return ""
	}
	in := dataBlob{cbData: uint32(len(cipher)), pbData: &cipher[0]}
	var out dataBlob
	r, _, _ := procCryptUnprotectData.Call(
		uintptr(unsafe.Pointer(&in)),
		0,
		0,
		0,
		0,
		cryptProtectUIForbid,
		uintptr(unsafe.Pointer(&out)),
	)
	if out.pbData != nil {
		defer windows.LocalFree(windows.Handle(unsafe.Pointer(out.pbData)))
	}
	if r == 0 || out.pbData == nil || out.cbData == 0 {
		return ""
	}
	plain := make([]byte, out.cbData)
	copy(plain, unsafe.Slice(out.pbData, out.cbData))
	return strings.TrimSpace(string(plain))
}
