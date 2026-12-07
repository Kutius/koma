//go:build windows

package ocr

import (
	"bytes"
	"errors"
	"fmt"
	"runtime"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

// Frozen OrtApi function-table slot indices (ORT_API_VERSION >= 17).
const (
	ortAPIVersion = 17

	ortSlotGetErrorMessage                = 2
	ortSlotCreateEnv                      = 3
	ortSlotCreateSession                  = 7
	ortSlotRun                            = 9
	ortSlotCreateSessionOptions           = 10
	ortSlotDisableCpuMemArena             = 19
	ortSlotSetSessionGraphOptLevel        = 23
	ortSlotSetIntraOpNumThreads           = 24
	ortSlotSessionGetInputName            = 36
	ortSlotSessionGetOutputName           = 37
	ortSlotCreateTensorWithDataAsOrtValue = 49
	ortSlotGetTensorMutableData           = 51
	ortSlotGetDimensionsCount             = 61
	ortSlotGetDimensions                  = 62
	ortSlotGetTensorTypeAndShape          = 65
	ortSlotCreateCpuMemoryInfo            = 69
	ortSlotAllocatorFree                  = 76
	ortSlotGetAllocatorWithDefaultOptions = 78
	ortSlotReleaseEnv                     = 92
	ortSlotReleaseStatus                  = 93
	ortSlotReleaseMemoryInfo              = 94
	ortSlotReleaseSession                 = 95
	ortSlotReleaseValue                   = 96
	ortSlotReleaseTensorTypeAndShapeInfo  = 99
	ortSlotReleaseSessionOptions          = 100
	ortSlotSessionGetModelMetadata        = 111
	ortSlotModelMetaLookupCustom          = 116
	ortSlotReleaseModelMetadata           = 118

	ortLoggingLevelError     = 3
	ortEnableAllOptimization = 99
	ortElemTypeFloat         = 1
	ortDeviceAllocator       = 1
	ortMemTypeDefault        = 0
)

type ortApiBase struct{ getApi, getVersionString uintptr }

type ortRuntime struct {
	dll                 *windows.DLL
	api                 unsafe.Pointer
	env, memInfo, alloc uintptr
}

type ortSession struct {
	rt                    *ortRuntime
	session               uintptr
	inputName, outputName []byte
}

func loadORTRuntime(dllPath string) (*ortRuntime, error) {
	dll, err := windows.LoadDLL(dllPath)
	if err != nil {
		return nil, fmt.Errorf("加载 onnxruntime.dll 失败: %w", err)
	}
	proc, err := dll.FindProc("OrtGetApiBase")
	if err != nil {
		_ = dll.Release()
		return nil, fmt.Errorf("未找到 OrtGetApiBase: %w", err)
	}
	baseRaw, _, _ := proc.Call()
	if baseRaw == 0 {
		_ = dll.Release()
		return nil, errors.New("OrtGetApiBase 返回空指针")
	}
	base := (*ortApiBase)(*(*unsafe.Pointer)(unsafe.Pointer(&baseRaw)))
	apiRaw, _, _ := syscall.SyscallN(base.getApi, ortAPIVersion)
	if apiRaw == 0 {
		_ = dll.Release()
		return nil, fmt.Errorf("ONNX Runtime 不支持 API 版本 %d", ortAPIVersion)
	}

	rt := &ortRuntime{dll: dll, api: *(*unsafe.Pointer)(unsafe.Pointer(&apiRaw))}
	logID := append([]byte("koma"), 0)
	if err := rt.ok(ortSlotCreateEnv, ortLoggingLevelError, uintptr(unsafe.Pointer(&logID[0])), uintptr(unsafe.Pointer(&rt.env))); err != nil {
		rt.Close()
		return nil, fmt.Errorf("CreateEnv: %w", err)
	}
	if err := rt.ok(ortSlotCreateCpuMemoryInfo, ortDeviceAllocator, ortMemTypeDefault, uintptr(unsafe.Pointer(&rt.memInfo))); err != nil {
		rt.Close()
		return nil, fmt.Errorf("CreateCpuMemoryInfo: %w", err)
	}
	if err := rt.ok(ortSlotGetAllocatorWithDefaultOptions, uintptr(unsafe.Pointer(&rt.alloc))); err != nil {
		rt.Close()
		return nil, fmt.Errorf("GetAllocatorWithDefaultOptions: %w", err)
	}
	return rt, nil
}

func (rt *ortRuntime) call(idx int, args ...uintptr) uintptr {
	r, _, _ := syscall.SyscallN(*(*uintptr)(unsafe.Add(rt.api, uintptr(idx)*unsafe.Sizeof(uintptr(0)))), args...)
	return r
}

func (rt *ortRuntime) ok(idx int, args ...uintptr) error {
	status := rt.call(idx, args...)
	if status == 0 {
		return nil
	}
	msg := cStringToGo(rt.call(ortSlotGetErrorMessage, status))
	rt.call(ortSlotReleaseStatus, status)
	if msg == "" {
		return errors.New("ONNX Runtime 内部错误")
	}
	return errors.New(msg)
}

func (rt *ortRuntime) readAllocString(slot int, args ...uintptr) (string, error) {
	var ptr uintptr
	if err := rt.ok(slot, append(args, uintptr(unsafe.Pointer(&ptr)))...); err != nil {
		return "", err
	}
	if ptr == 0 {
		return "", nil
	}
	s := cStringToGo(ptr)
	_ = rt.ok(ortSlotAllocatorFree, rt.alloc, ptr)
	return s, nil
}

func (rt *ortRuntime) Close() {
	if rt == nil {
		return
	}
	if rt.memInfo != 0 {
		rt.call(ortSlotReleaseMemoryInfo, rt.memInfo)
		rt.memInfo = 0
	}
	if rt.env != 0 {
		rt.call(ortSlotReleaseEnv, rt.env)
		rt.env = 0
	}
	if rt.dll != nil {
		_ = rt.dll.Release()
		rt.dll = nil
	}
}

func (rt *ortRuntime) NewSession(modelPath string) (*ortSession, error) {
	var opts uintptr
	if err := rt.ok(ortSlotCreateSessionOptions, uintptr(unsafe.Pointer(&opts))); err != nil {
		return nil, err
	}
	defer rt.call(ortSlotReleaseSessionOptions, opts)

	_ = rt.ok(ortSlotSetIntraOpNumThreads, opts, uintptr(min(4, max(1, runtime.NumCPU()/2))))
	_ = rt.ok(ortSlotSetSessionGraphOptLevel, opts, ortEnableAllOptimization)
	_ = rt.ok(ortSlotDisableCpuMemArena, opts)

	u16Path, err := windows.UTF16PtrFromString(modelPath)
	if err != nil {
		return nil, err
	}
	var sess uintptr
	if err := rt.ok(ortSlotCreateSession, rt.env, uintptr(unsafe.Pointer(u16Path)), opts, uintptr(unsafe.Pointer(&sess))); err != nil {
		return nil, fmt.Errorf("CreateSession(%s): %w", modelPath, err)
	}
	s := &ortSession{rt: rt, session: sess}
	inName, err := rt.readAllocString(ortSlotSessionGetInputName, sess, 0, rt.alloc)
	if err != nil {
		s.Close()
		return nil, err
	}
	outName, err := rt.readAllocString(ortSlotSessionGetOutputName, sess, 0, rt.alloc)
	if err != nil {
		s.Close()
		return nil, err
	}
	s.inputName, s.outputName = append([]byte(inName), 0), append([]byte(outName), 0)
	return s, nil
}

func (s *ortSession) Close() {
	if s != nil && s.session != 0 {
		s.rt.call(ortSlotReleaseSession, s.session)
		s.session = 0
	}
}

func (s *ortSession) CustomMetadata(key string) (string, error) {
	var meta uintptr
	if err := s.rt.ok(ortSlotSessionGetModelMetadata, s.session, uintptr(unsafe.Pointer(&meta))); err != nil {
		return "", err
	}
	defer s.rt.call(ortSlotReleaseModelMetadata, meta)
	ckey := append([]byte(key), 0)
	return s.rt.readAllocString(ortSlotModelMetaLookupCustom, meta, s.rt.alloc, uintptr(unsafe.Pointer(&ckey[0])))
}

func (s *ortSession) RunFloat32(input []float32, shape []int64) ([]float32, []int64, error) {
	if len(input) == 0 || len(shape) == 0 {
		return nil, nil, errors.New("空的推理输入张量")
	}
	var inVal uintptr
	if err := s.rt.ok(ortSlotCreateTensorWithDataAsOrtValue, s.rt.memInfo,
		uintptr(unsafe.Pointer(&input[0])), uintptr(len(input))*4,
		uintptr(unsafe.Pointer(&shape[0])), uintptr(len(shape)),
		ortElemTypeFloat, uintptr(unsafe.Pointer(&inVal))); err != nil {
		return nil, nil, err
	}
	defer s.rt.call(ortSlotReleaseValue, inVal)

	inNames := [1]uintptr{uintptr(unsafe.Pointer(&s.inputName[0]))}
	inVals := [1]uintptr{inVal}
	outNames := [1]uintptr{uintptr(unsafe.Pointer(&s.outputName[0]))}
	var outVals [1]uintptr
	if err := s.rt.ok(ortSlotRun, s.session, 0,
		uintptr(unsafe.Pointer(&inNames[0])), uintptr(unsafe.Pointer(&inVals[0])), 1,
		uintptr(unsafe.Pointer(&outNames[0])), 1, uintptr(unsafe.Pointer(&outVals[0]))); err != nil {
		return nil, nil, err
	}
	runtime.KeepAlive(input)
	runtime.KeepAlive(shape)

	outVal := outVals[0]
	if outVal == 0 {
		return nil, nil, errors.New("ONNX Runtime 返回空输出张量")
	}
	defer s.rt.call(ortSlotReleaseValue, outVal)

	var typeInfo, dimCount uintptr
	if err := s.rt.ok(ortSlotGetTensorTypeAndShape, outVal, uintptr(unsafe.Pointer(&typeInfo))); err != nil {
		return nil, nil, err
	}
	defer s.rt.call(ortSlotReleaseTensorTypeAndShapeInfo, typeInfo)
	if err := s.rt.ok(ortSlotGetDimensionsCount, typeInfo, uintptr(unsafe.Pointer(&dimCount))); err != nil {
		return nil, nil, err
	}
	outShape := make([]int64, dimCount)
	if dimCount > 0 {
		if err := s.rt.ok(ortSlotGetDimensions, typeInfo, uintptr(unsafe.Pointer(&outShape[0])), dimCount); err != nil {
			return nil, nil, err
		}
	}
	totalElems := int64(1)
	for _, d := range outShape {
		if d <= 0 {
			return nil, outShape, nil
		}
		totalElems *= d
	}

	var dataPtr unsafe.Pointer
	if err := s.rt.ok(ortSlotGetTensorMutableData, outVal, uintptr(unsafe.Pointer(&dataPtr))); err != nil {
		return nil, nil, err
	}
	if dataPtr == nil {
		return nil, nil, errors.New("无法读取输出张量数据")
	}
	out := make([]float32, totalElems)
	copy(out, unsafe.Slice((*float32)(dataPtr), totalElems))
	return out, outShape, nil
}

func cStringToGo(ptr uintptr) string {
	if ptr == 0 {
		return ""
	}
	raw := unsafe.Slice((*byte)(*(*unsafe.Pointer)(unsafe.Pointer(&ptr))), 4<<20)
	if n := bytes.IndexByte(raw, 0); n >= 0 {
		return string(raw[:n])
	}
	return string(raw)
}
