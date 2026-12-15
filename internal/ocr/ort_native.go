//go:build windows || darwin

package ocr

import (
	"bytes"
	"errors"
	"fmt"
	"runtime"
	"unsafe"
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
	lib                 ortLibHandle
	api                 unsafe.Pointer
	env, memInfo, alloc uintptr
}

type ortSession struct {
	rt                    *ortRuntime
	session               uintptr
	inputName, outputName []byte
}

func loadORTRuntime(libPath string) (*ortRuntime, error) {
	lib, apiRaw, err := openORTLibrary(libPath)
	if err != nil {
		return nil, err
	}
	rt := &ortRuntime{lib: lib, api: *(*unsafe.Pointer)(unsafe.Pointer(&apiRaw))}
	logID := append([]byte("koma"), 0)
	if err := rt.ok(ortSlotCreateEnv, ortLoggingLevelError, uintptr(unsafe.Pointer(&logID[0])), uintptr(unsafe.Pointer(&rt.env))); err != nil {
		rt.Close()
		return nil, fmt.Errorf("CreateEnv: %w", err)
	}
	runtime.KeepAlive(logID)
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

//go:uintptrescapes
func (rt *ortRuntime) call(idx int, args ...uintptr) uintptr {
	fn := *(*uintptr)(unsafe.Add(rt.api, uintptr(idx)*unsafe.Sizeof(uintptr(0))))
	return callORTProc(fn, args...)
}

//go:uintptrescapes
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

//go:uintptrescapes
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
	closeORTLibrary(&rt.lib)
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

	pathPtr, keep, err := encodeORTModelPath(modelPath)
	if err != nil {
		return nil, err
	}
	var sess uintptr
	if err := rt.ok(ortSlotCreateSession, rt.env, pathPtr, opts, uintptr(unsafe.Pointer(&sess))); err != nil {
		runtime.KeepAlive(keep)
		return nil, fmt.Errorf("CreateSession(%s): %w", modelPath, err)
	}
	runtime.KeepAlive(keep)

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
	val, err := s.rt.readAllocString(ortSlotModelMetaLookupCustom, meta, s.rt.alloc, uintptr(unsafe.Pointer(&ckey[0])))
	runtime.KeepAlive(ckey)
	return val, err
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
	runtime.KeepAlive(s.inputName)
	runtime.KeepAlive(s.outputName)
	runtime.KeepAlive(&inNames)
	runtime.KeepAlive(&inVals)
	runtime.KeepAlive(&outNames)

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
