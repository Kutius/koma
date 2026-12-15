//go:build windows

package ocr

import (
	"errors"
	"fmt"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

type ortLibHandle = *windows.DLL

func openORTLibrary(dllPath string) (ortLibHandle, uintptr, error) {
	dll, err := windows.LoadDLL(dllPath)
	if err != nil {
		return nil, 0, fmt.Errorf("加载 onnxruntime.dll 失败: %w", err)
	}
	proc, err := dll.FindProc("OrtGetApiBase")
	if err != nil {
		_ = dll.Release()
		return nil, 0, fmt.Errorf("未找到 OrtGetApiBase: %w", err)
	}
	baseRaw, _, _ := proc.Call()
	if baseRaw == 0 {
		_ = dll.Release()
		return nil, 0, errors.New("OrtGetApiBase 返回空指针")
	}
	base := (*ortApiBase)(*(*unsafe.Pointer)(unsafe.Pointer(&baseRaw)))
	apiRaw, _, _ := syscall.SyscallN(base.getApi, ortAPIVersion)
	if apiRaw == 0 {
		_ = dll.Release()
		return nil, 0, fmt.Errorf("ONNX Runtime 不支持 API 版本 %d", ortAPIVersion)
	}
	return dll, apiRaw, nil
}

func closeORTLibrary(lib *ortLibHandle) {
	if lib != nil && *lib != nil {
		_ = (*lib).Release()
		*lib = nil
	}
}

//go:uintptrescapes
func callORTProc(fn uintptr, args ...uintptr) uintptr {
	r, _, _ := syscall.SyscallN(fn, args...)
	return r
}

func encodeORTModelPath(modelPath string) (uintptr, any, error) {
	u16, err := windows.UTF16PtrFromString(modelPath)
	if err != nil {
		return 0, nil, err
	}
	return uintptr(unsafe.Pointer(u16)), u16, nil
}
