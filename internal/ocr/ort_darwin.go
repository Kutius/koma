//go:build darwin

package ocr

import (
	"errors"
	"fmt"
	"unsafe"

	"github.com/ebitengine/purego"
)

type ortLibHandle = uintptr

func openORTLibrary(dylibPath string) (ortLibHandle, uintptr, error) {
	lib, err := purego.Dlopen(dylibPath, purego.RTLD_NOW|purego.RTLD_LOCAL)
	if err != nil {
		return 0, 0, fmt.Errorf("加载 libonnxruntime.dylib 失败（PP-OCRv6 需要 macOS 14.0+ Apple Silicon）: %w", err)
	}
	sym, err := purego.Dlsym(lib, "OrtGetApiBase")
	if err != nil {
		_ = purego.Dlclose(lib)
		return 0, 0, fmt.Errorf("未找到 OrtGetApiBase: %w", err)
	}
	baseRaw, _, _ := purego.SyscallN(sym)
	if baseRaw == 0 {
		_ = purego.Dlclose(lib)
		return 0, 0, errors.New("OrtGetApiBase 返回空指针")
	}
	base := (*ortApiBase)(*(*unsafe.Pointer)(unsafe.Pointer(&baseRaw)))
	apiRaw, _, _ := purego.SyscallN(base.getApi, ortAPIVersion)
	if apiRaw == 0 {
		_ = purego.Dlclose(lib)
		return 0, 0, fmt.Errorf("ONNX Runtime 不支持 API 版本 %d", ortAPIVersion)
	}
	return lib, apiRaw, nil
}

func closeORTLibrary(lib *ortLibHandle) {
	if lib != nil && *lib != 0 {
		_ = purego.Dlclose(*lib)
		*lib = 0
	}
}

//go:uintptrescapes
func callORTProc(fn uintptr, args ...uintptr) uintptr {
	r, _, _ := purego.SyscallN(fn, args...)
	return r
}

func encodeORTModelPath(modelPath string) (uintptr, any, error) {
	cPath := append([]byte(modelPath), 0)
	return uintptr(unsafe.Pointer(&cPath[0])), cPath, nil
}
