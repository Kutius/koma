//go:build windows

package winapi

import (
	"errors"
	"fmt"
	"image"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	errHDRNoFrameYet = errors.New("winapi: HDR initial frame not ready yet")
	errDXGIAllBlack  = errors.New("winapi: DXGI desktop surface remained all-black")
)

var (
	dxgiDLL  = windows.NewLazySystemDLL("dxgi.dll")
	d3d11DLL = windows.NewLazySystemDLL("d3d11.dll")

	procGetDisplayConfigBufferSizes = user32.NewProc("GetDisplayConfigBufferSizes")
	procQueryDisplayConfig          = user32.NewProc("QueryDisplayConfig")
	procDisplayConfigGetDeviceInfo  = user32.NewProc("DisplayConfigGetDeviceInfo")
	procSetThreadDpiAwarenessCtx    = user32.NewProc("SetThreadDpiAwarenessContext")

	procCreateDXGIFactory1 = dxgiDLL.NewProc("CreateDXGIFactory1")
	procD3D11CreateDevice  = d3d11DLL.NewProc("D3D11CreateDevice")
)

const (
	qdcOnlyActivePaths = 0x00000002

	dcDeviceInfoGetSourceName        = 1
	dcDeviceInfoGetAdvancedColorInfo = 9
	dcDeviceInfoGetSDRWhiteLevel     = 11
	dcDeviceInfoGetAdvancedColor2    = 15 // Windows 11 24H2+: distinguishes WCG (ACM) vs HDR

	// DISPLAYCONFIG_ADVANCED_COLOR_MODE (Windows 11 24H2+ wingdi.h):
	//   0 = SDR, 1 = WCG (Auto Color Management), 2 = HDR
	dcAdvancedColorModeHDR = 2

	d3dDriverTypeUnknown      = 0
	d3d11CreateDeviceBGRA     = 0x20
	d3d11SDKVersion           = 7
	d3d11UsageStaging         = 3
	d3d11CPUAccessRead        = 0x20000
	d3d11MapRead              = 1

	dxgiFormatR16G16B16A16Float = 10
	dxgiFormatB8G8R8A8Unorm     = 87

	dxgiErrorNotFound    = 0x887A0002
	dxgiErrorAccessLost  = 0x887A0026
	dxgiErrorWaitTimeout = 0x887A0027

	// COM vtable slots (verified against Windows SDK headers and MyGo's d3d11 backend).
	vtFactoryEnumAdapters1   = 12
	vtAdapterEnumOutputs     = 7
	vtOutputGetDesc          = 7
	vtOutput5DuplicateOut1   = 26
	vtDuplAcquireNextFrame   = 8
	vtDuplReleaseFrame       = 14
	vtDeviceCreateTexture2D  = 5
	vtTex2DGetDesc           = 10
	vtCtxMap                 = 14
	vtCtxUnmap               = 15
	vtCtxCopyResource        = 47
)

var (
	iidIDXGIFactory1   = windows.GUID{Data1: 0x770AAE78, Data2: 0xF26F, Data3: 0x4DBA, Data4: [8]byte{0xA8, 0x29, 0x25, 0x3C, 0x83, 0xD1, 0xB3, 0x87}}
	iidIDXGIOutput5    = windows.GUID{Data1: 0x80A07424, Data2: 0xAB52, Data3: 0x42EB, Data4: [8]byte{0x83, 0x3C, 0x0C, 0x42, 0xFD, 0x28, 0x2D, 0x98}}
	iidID3D11Texture2D = windows.GUID{Data1: 0x6F15AAF2, Data2: 0xD208, Data3: 0x4E89, Data4: [8]byte{0x9A, 0xB4, 0x48, 0x95, 0x35, 0xD3, 0x4F, 0x9C}}
)

type luid struct {
	LowPart  uint32
	HighPart int32
}

type dcRational struct {
	Numerator   uint32
	Denominator uint32
}

type dcPathSourceInfo struct {
	AdapterID   luid
	ID          uint32
	ModeInfoIdx uint32
	StatusFlags uint32
}

type dcPathTargetInfo struct {
	AdapterID        luid
	ID               uint32
	ModeInfoIdx      uint32
	OutputTechnology uint32
	Rotation         uint32
	Scaling          uint32
	RefreshRate      dcRational
	ScanLineOrdering uint32
	TargetAvailable  int32
	StatusFlags      uint32
}

type dcPathInfo struct {
	SourceInfo dcPathSourceInfo
	TargetInfo dcPathTargetInfo
	Flags      uint32
}

type dcModeInfo struct {
	InfoType  uint32
	ID        uint32
	AdapterID luid
	Union     [48]byte
}

type dcDeviceInfoHeader struct {
	Type      int32
	Size      uint32
	AdapterID luid
	ID        uint32
}

type dcSourceDeviceName struct {
	Header            dcDeviceInfoHeader
	ViewGdiDeviceName [32]uint16
}

type dcGetAdvancedColorInfo struct {
	Header              dcDeviceInfoHeader
	Value               uint32
	ColorEncoding       uint32
	BitsPerColorChannel uint32
}

type dcGetAdvancedColorInfo2 struct {
	Header              dcDeviceInfoHeader
	Value               uint32
	ColorEncoding       uint32
	BitsPerColorChannel uint32
	ActiveColorMode     uint32
}

type dcSDRWhiteLevel struct {
	Header        dcDeviceInfoHeader
	SDRWhiteLevel uint32
}

type monitorHDRInfo struct {
	HDREnabled   bool
	SDRWhiteNits float32
}

// queryMonitorsHDRInfo queries Windows DisplayConfig for every active display path,
// returning a map keyed by normalized GDI device name (e.g. `\\.\DISPLAY1`).
func queryMonitorsHDRInfo() map[string]monitorHDRInfo {
	var numPaths, numModes uint32
	r, _, _ := procGetDisplayConfigBufferSizes.Call(
		qdcOnlyActivePaths,
		uintptr(unsafe.Pointer(&numPaths)),
		uintptr(unsafe.Pointer(&numModes)),
	)
	if r != 0 || numPaths == 0 {
		return nil
	}
	paths := make([]dcPathInfo, numPaths)
	modes := make([]dcModeInfo, max(numModes, 1))
	r, _, _ = procQueryDisplayConfig.Call(
		qdcOnlyActivePaths,
		uintptr(unsafe.Pointer(&numPaths)),
		uintptr(unsafe.Pointer(&paths[0])),
		uintptr(unsafe.Pointer(&numModes)),
		uintptr(unsafe.Pointer(&modes[0])),
		0,
	)
	if r != 0 {
		return nil
	}

	out := make(map[string]monitorHDRInfo, numPaths)
	for i := uint32(0); i < numPaths; i++ {
		p := paths[i]

		var srcName dcSourceDeviceName
		srcName.Header = dcDeviceInfoHeader{
			Type:      dcDeviceInfoGetSourceName,
			Size:      uint32(unsafe.Sizeof(srcName)),
			AdapterID: p.SourceInfo.AdapterID,
			ID:        p.SourceInfo.ID,
		}
		if rr, _, _ := procDisplayConfigGetDeviceInfo.Call(uintptr(unsafe.Pointer(&srcName))); rr != 0 {
			continue
		}
		devName := strings.ToUpper(windows.UTF16ToString(srcName.ViewGdiDeviceName[:]))
		if devName == "" {
			continue
		}

		hdrOn := false
		// Prefer Windows 11 24H2+ GET_ADVANCED_COLOR_INFO_2 so SDR Auto Color Management (WCG)
		// is never misclassified as HDR; fall back to GET_ADVANCED_COLOR_INFO on Win10/older Win11.
		var adv2 dcGetAdvancedColorInfo2
		adv2.Header = dcDeviceInfoHeader{
			Type:      dcDeviceInfoGetAdvancedColor2,
			Size:      uint32(unsafe.Sizeof(adv2)),
			AdapterID: p.TargetInfo.AdapterID,
			ID:        p.TargetInfo.ID,
		}
		if rr, _, _ := procDisplayConfigGetDeviceInfo.Call(uintptr(unsafe.Pointer(&adv2))); rr == 0 {
			hdrOn = adv2.ActiveColorMode == dcAdvancedColorModeHDR
		} else {
			var adv dcGetAdvancedColorInfo
			adv.Header = dcDeviceInfoHeader{
				Type:      dcDeviceInfoGetAdvancedColorInfo,
				Size:      uint32(unsafe.Sizeof(adv)),
				AdapterID: p.TargetInfo.AdapterID,
				ID:        p.TargetInfo.ID,
			}
			if rr2, _, _ := procDisplayConfigGetDeviceInfo.Call(uintptr(unsafe.Pointer(&adv))); rr2 == 0 {
				hdrOn = (adv.Value & 0x2) != 0 // advancedColorEnabled bit
			}
		}

		sdrNits := float32(80.0)
		var sdr dcSDRWhiteLevel
		sdr.Header = dcDeviceInfoHeader{
			Type:      dcDeviceInfoGetSDRWhiteLevel,
			Size:      uint32(unsafe.Sizeof(sdr)),
			AdapterID: p.TargetInfo.AdapterID,
			ID:        p.TargetInfo.ID,
		}
		if rr, _, _ := procDisplayConfigGetDeviceInfo.Call(uintptr(unsafe.Pointer(&sdr))); rr == 0 && sdr.SDRWhiteLevel > 0 {
			sdrNits = effectiveSDRWhiteNits(float32(sdr.SDRWhiteLevel) / 1000.0 * 80.0)
		}

		out[devName] = monitorHDRInfo{
			HDREnabled:   hdrOn,
			SDRWhiteNits: sdrNits,
		}
	}
	return out
}

type dxgiOutputDesc struct {
	DeviceName         [32]uint16
	DesktopCoordinates winRect
	AttachedToDesktop  int32
	Rotation           uint32
	Monitor            uintptr
}

type dxgiOutDuplPointerPos struct {
	X, Y    int32
	Visible int32
}

type dxgiOutDuplFrameInfo struct {
	LastPresentTime           int64
	LastMouseUpdateTime       int64
	AccumulatedFrames         uint32
	RectsCoalesced            int32
	ProtectedContentMaskedOut int32
	PointerPosition           dxgiOutDuplPointerPos
	TotalMetadataBufferSize   uint32
	PointerShapeBufferSize    uint32
}

type d3d11Texture2DDesc struct {
	Width          uint32
	Height         uint32
	MipLevels      uint32
	ArraySize      uint32
	Format         uint32
	SampleCount    uint32
	SampleQuality  uint32
	Usage          uint32
	BindFlags      uint32
	CPUAccessFlags uint32
	MiscFlags      uint32
}

type d3d11MappedSubresource struct {
	Data       uintptr
	RowPitch   uint32
	DepthPitch uint32
}

// dpiAwarenessContextPerMonitorAwareV2 = ((DPI_AWARENESS_CONTEXT)-4).
const dpiAwarenessContextPerMonitorAwareV2 = ^uintptr(3)

func createOutputDuplication(out5, device *comObj, formats []uint32) (*comObj, uint32) {
	var dupl *comObj
	rd, _, _ := syscall.SyscallN(
		out5.vtblSlot(vtOutput5DuplicateOut1),
		uintptr(unsafe.Pointer(out5)),
		uintptr(unsafe.Pointer(device)),
		0,
		uintptr(len(formats)),
		uintptr(unsafe.Pointer(&formats[0])),
		uintptr(unsafe.Pointer(&dupl)),
	)
	return dupl, uint32(rd)
}

func mappedFloat16HasNonBlack(basePtr unsafe.Pointer, w, h int, rowPitch uint32, sdrWhiteNits float32) bool {
	if w <= 0 || h <= 0 {
		return false
	}
	initHDRLUTs()
	thresh := hdrBlackThreshold(sdrWhiteNits)
	rowElems := w * 4

	stepX := max(1, w/32)
	stepY := max(1, h/32)
	for y := stepY / 2; y < h; y += stepY {
		srcRow := unsafe.Slice((*uint16)(unsafe.Add(basePtr, uintptr(y)*uintptr(rowPitch))), rowElems)
		for x := stepX / 2; x < w; x += stepX {
			off := x * 4
			if halfToFloatLUT[srcRow[off+0]] > thresh ||
				halfToFloatLUT[srcRow[off+1]] > thresh ||
				halfToFloatLUT[srcRow[off+2]] > thresh {
				return true
			}
		}
	}

	for y := 0; y < h; y++ {
		srcRow := unsafe.Slice((*uint16)(unsafe.Add(basePtr, uintptr(y)*uintptr(rowPitch))), rowElems)
		for off := 0; off < rowElems; off += 4 {
			if halfToFloatLUT[srcRow[off+0]] > thresh ||
				halfToFloatLUT[srcRow[off+1]] > thresh ||
				halfToFloatLUT[srcRow[off+2]] > thresh {
				return true
			}
		}
	}
	return false
}

func mappedBGRAHasNonBlack(basePtr unsafe.Pointer, w, h int, rowPitch uint32) bool {
	if w <= 0 || h <= 0 {
		return false
	}
	rowBytes := w * 4

	stepX := max(1, w/32)
	stepY := max(1, h/32)
	for y := stepY / 2; y < h; y += stepY {
		srcRow := unsafe.Slice((*byte)(unsafe.Add(basePtr, uintptr(y)*uintptr(rowPitch))), rowBytes)
		for x := stepX / 2; x < w; x += stepX {
			off := x * 4
			if srcRow[off+0]|srcRow[off+1]|srcRow[off+2] != 0 {
				return true
			}
		}
	}

	for y := 0; y < h; y++ {
		srcRow := unsafe.Slice((*byte)(unsafe.Add(basePtr, uintptr(y)*uintptr(rowPitch))), rowBytes)
		for off := 0; off < rowBytes; off += 4 {
			if srcRow[off+0]|srcRow[off+1]|srcRow[off+2] != 0 {
				return true
			}
		}
	}
	return false
}

func extractMappedDXGIFrame(basePtr unsafe.Pointer, desc d3d11Texture2DDesc, rowPitch uint32, sdrWhiteNits float32) (*HDRFrame, *image.RGBA, error) {
	w, h := int(desc.Width), int(desc.Height)
	switch desc.Format {
	case dxgiFormatR16G16B16A16Float:
		rowElems := w * 4 // 4 uint16 (8 bytes) per pixel
		rowBytes := uint32(rowElems * 2)
		if rowPitch < rowBytes || rowPitch%2 != 0 {
			return nil, nil, fmt.Errorf("winapi: unexpected RowPitch %d < %d", rowPitch, rowBytes)
		}
		out := make([]uint16, w*h*4)
		for y := 0; y < h; y++ {
			srcRowPtr := unsafe.Add(basePtr, uintptr(y)*uintptr(rowPitch))
			srcRow := unsafe.Slice((*uint16)(srcRowPtr), rowElems)
			dstOff := y * rowElems
			copy(out[dstOff:dstOff+rowElems], srcRow)
		}
		return &HDRFrame{
			Width:        w,
			Height:       h,
			SDRWhiteNits: effectiveSDRWhiteNits(sdrWhiteNits),
			Float16:      out,
		}, nil, nil

	case dxgiFormatB8G8R8A8Unorm:
		rowBytes := w * 4
		if rowPitch < uint32(rowBytes) {
			return nil, nil, fmt.Errorf("winapi: unexpected BGRA RowPitch %d < %d", rowPitch, rowBytes)
		}
		dst := image.NewRGBA(image.Rect(0, 0, w, h))
		for y := 0; y < h; y++ {
			srcRowPtr := unsafe.Add(basePtr, uintptr(y)*uintptr(rowPitch))
			srcRow := unsafe.Slice((*byte)(srcRowPtr), rowBytes)
			dstRow := dst.Pix[y*dst.Stride : y*dst.Stride+rowBytes]
			for i := 0; i < rowBytes; i += 4 {
				dstRow[i+0] = srcRow[i+2] // R
				dstRow[i+1] = srcRow[i+1] // G
				dstRow[i+2] = srcRow[i+0] // B
				dstRow[i+3] = 255         // A
			}
		}
		return nil, dst, nil

	default:
		return nil, nil, nil
	}
}

// captureMonitorHDRDXGI captures a single monitor via DXGI Desktop Duplication
// (IDXGIOutput5::DuplicateOutput1) requesting 16-bit floating-point scRGB
// (DXGI_FORMAT_R16G16B16A16_FLOAT). Works cleanly on hybrid iGPU+dGPU systems
// by creating the D3D11 device on the exact adapter owning mon.Handle.
func captureMonitorHDRDXGI(mon Monitor) (*HDRFrame, error) {
	hdr, _, _, err := captureMonitorDXGIEx(mon, []uint32{dxgiFormatR16G16B16A16Float, dxgiFormatB8G8R8A8Unorm})
	return hdr, err
}

// captureMonitorSDRDXGI captures a single SDR monitor via DXGI Desktop Duplication
// (DXGI_FORMAT_B8G8R8A8_UNORM), used as a fallback only when GDI BitBlt returns a
// pure-black frame (e.g. fullscreen hardware-accelerated / exclusive surfaces).
func captureMonitorSDRDXGI(mon Monitor) (*image.RGBA, error) {
	_, sdr, _, err := captureMonitorDXGIEx(mon, []uint32{dxgiFormatB8G8R8A8Unorm})
	return sdr, err
}

// captureMonitorDXGI runs the full pure-Go DXGI Desktop Duplication pipeline on
// mon using the requested DXGI formats. When the desktop surface is
// DXGI_FORMAT_R16G16B16A16_FLOAT it returns an *HDRFrame; when it is
// DXGI_FORMAT_B8G8R8A8_UNORM it returns its dimensions and format for diagnostics/tests.
func captureMonitorDXGI(mon Monitor, formats []uint32) (*HDRFrame, uint32, error) {
	hdr, _, gotFmt, err := captureMonitorDXGIEx(mon, formats)
	return hdr, gotFmt, err
}

func captureMonitorDXGIEx(mon Monitor, formats []uint32) (*HDRFrame, *image.RGBA, uint32, error) {
	if mon.Handle == 0 && mon.DeviceName == "" {
		return nil, nil, 0, fmt.Errorf("winapi: missing monitor handle/device name for DXGI capture")
	}
	if len(formats) == 0 {
		return nil, nil, 0, fmt.Errorf("winapi: no DXGI formats requested")
	}

	// Pin this goroutine to an OS thread for deterministic DXGI/D3D11 COM calls,
	// and ensure Per-Monitor DPI v2 awareness on the calling thread (Microsoft docs:
	// IDXGIOutput5::DuplicateOutput1 returns DXGI_ERROR_UNSUPPORTED without it).
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	var prevDPI uintptr
	if procSetThreadDpiAwarenessCtx.Find() == nil {
		prevDPI, _, _ = procSetThreadDpiAwarenessCtx.Call(dpiAwarenessContextPerMonitorAwareV2)
		if prevDPI != 0 {
			defer procSetThreadDpiAwarenessCtx.Call(prevDPI)
		}
	}

	var factory *comObj
	hr, _, _ := procCreateDXGIFactory1.Call(
		uintptr(unsafe.Pointer(&iidIDXGIFactory1)),
		uintptr(unsafe.Pointer(&factory)),
	)
	if int32(uint32(hr)) < 0 || factory == nil {
		return nil, nil, 0, fmt.Errorf("winapi: CreateDXGIFactory1 failed: 0x%08X", uint32(hr))
	}
	defer factory.release()

	targetDev := strings.ToUpper(mon.DeviceName)
	var matchedAdapter, matchedOutput *comObj

	for ai := uintptr(0); ; ai++ {
		var adapter *comObj
		r, _, _ := syscall.SyscallN(
			factory.vtblSlot(vtFactoryEnumAdapters1),
			uintptr(unsafe.Pointer(factory)),
			ai,
			uintptr(unsafe.Pointer(&adapter)),
		)
		if uint32(r) == dxgiErrorNotFound || int32(uint32(r)) < 0 || adapter == nil {
			break
		}
		for oi := uintptr(0); ; oi++ {
			var output *comObj
			ro, _, _ := syscall.SyscallN(
				adapter.vtblSlot(vtAdapterEnumOutputs),
				uintptr(unsafe.Pointer(adapter)),
				oi,
				uintptr(unsafe.Pointer(&output)),
			)
			if uint32(ro) == dxgiErrorNotFound || int32(uint32(ro)) < 0 || output == nil {
				break
			}
			var desc dxgiOutputDesc
			rd, _, _ := syscall.SyscallN(
				output.vtblSlot(vtOutputGetDesc),
				uintptr(unsafe.Pointer(output)),
				uintptr(unsafe.Pointer(&desc)),
			)
			if int32(uint32(rd)) >= 0 {
				devName := strings.ToUpper(windows.UTF16ToString(desc.DeviceName[:]))
				if (mon.Handle != 0 && desc.Monitor == mon.Handle) || (targetDev != "" && devName == targetDev) {
					matchedAdapter = adapter
					matchedOutput = output
					break
				}
			}
			output.release()
		}
		if matchedOutput != nil {
			break
		}
		adapter.release()
	}

	if matchedAdapter == nil || matchedOutput == nil {
		return nil, nil, 0, fmt.Errorf("winapi: DXGI output not found for monitor %q", mon.DeviceName)
	}
	defer matchedAdapter.release()
	defer matchedOutput.release()

	out5, qhr := matchedOutput.queryInterface(&iidIDXGIOutput5)
	if int32(qhr) < 0 || out5 == nil {
		return nil, nil, 0, fmt.Errorf("winapi: QueryInterface(IDXGIOutput5) failed: 0x%08X", qhr)
	}
	defer out5.release()

	var device, ctx *comObj
	hr, _, _ = procD3D11CreateDevice.Call(
		uintptr(unsafe.Pointer(matchedAdapter)),
		d3dDriverTypeUnknown,
		0,
		d3d11CreateDeviceBGRA,
		0,
		0,
		d3d11SDKVersion,
		uintptr(unsafe.Pointer(&device)),
		0,
		uintptr(unsafe.Pointer(&ctx)),
	)
	if int32(uint32(hr)) < 0 || device == nil || ctx == nil {
		if device != nil {
			device.release()
		}
		if ctx != nil {
			ctx.release()
		}
		return nil, nil, 0, fmt.Errorf("winapi: D3D11CreateDevice failed: 0x%08X", uint32(hr))
	}
	defer ctx.release()
	defer device.release()

	dupl, rd := createOutputDuplication(out5, device, formats)
	if int32(rd) < 0 || dupl == nil {
		return nil, nil, 0, fmt.Errorf("winapi: DuplicateOutput1 failed: 0x%08X", rd)
	}
	defer func() {
		if dupl != nil {
			dupl.release()
		}
	}()

	// Acquire the desktop surface. On a freshly created duplication (especially when
	// a fullscreen/borderless DirectX game is transitioning out of DirectFlip / MPO
	// back into DWM composition), Windows often delivers an initial zeroed (all-black)
	// frame with LastPresentTime==0 or a blank transition frame before presenting the
	// real desktop image 1–3 VSyncs later. Inspect each acquired surface before
	// accepting it so we never freeze on a blank frame while adding zero extra latency
	// on ordinary non-black captures.
	var stagingTex *comObj
	var desc d3d11Texture2DDesc
	defer func() {
		if stagingTex != nil {
			stagingTex.release()
		}
	}()

	copyAcquiredFrame := func(res *comObj) error {
		srcTex, thr := res.queryInterface(&iidID3D11Texture2D)
		if int32(thr) < 0 || srcTex == nil {
			return fmt.Errorf("winapi: QueryInterface(ID3D11Texture2D) failed: 0x%08X", thr)
		}
		defer srcTex.release()

		var curDesc d3d11Texture2DDesc
		syscall.SyscallN(
			srcTex.vtblSlot(vtTex2DGetDesc),
			uintptr(unsafe.Pointer(srcTex)),
			uintptr(unsafe.Pointer(&curDesc)),
		)
		if curDesc.Width == 0 || curDesc.Height == 0 {
			return fmt.Errorf("winapi: empty DXGI desktop surface (%dx%d)", curDesc.Width, curDesc.Height)
		}
		if stagingTex == nil || curDesc.Width != desc.Width || curDesc.Height != desc.Height || curDesc.Format != desc.Format {
			if stagingTex != nil {
				stagingTex.release()
				stagingTex = nil
			}
			stagingDesc := d3d11Texture2DDesc{
				Width:          curDesc.Width,
				Height:         curDesc.Height,
				MipLevels:      1,
				ArraySize:      1,
				Format:         curDesc.Format,
				SampleCount:    1,
				SampleQuality:  0,
				Usage:          d3d11UsageStaging,
				BindFlags:      0,
				CPUAccessFlags: d3d11CPUAccessRead,
				MiscFlags:      0,
			}
			var st *comObj
			rc, _, _ := syscall.SyscallN(
				device.vtblSlot(vtDeviceCreateTexture2D),
				uintptr(unsafe.Pointer(device)),
				uintptr(unsafe.Pointer(&stagingDesc)),
				0,
				uintptr(unsafe.Pointer(&st)),
			)
			if int32(uint32(rc)) < 0 || st == nil {
				return fmt.Errorf("winapi: CreateTexture2D(staging) failed: 0x%08X", uint32(rc))
			}
			stagingTex = st
			desc = curDesc
		}
		syscall.SyscallN(
			ctx.vtblSlot(vtCtxCopyResource),
			uintptr(unsafe.Pointer(ctx)),
			uintptr(unsafe.Pointer(stagingTex)),
			uintptr(unsafe.Pointer(srcTex)),
		)
		return nil
	}

	recreateDupl := func() bool {
		if dupl != nil {
			dupl.release()
			dupl = nil
		}
		if stagingTex != nil {
			stagingTex.release()
			stagingTex = nil
		}
		time.Sleep(25 * time.Millisecond)
		nextDupl, rNext := createOutputDuplication(out5, device, formats)
		if int32(rNext) < 0 || nextDupl == nil {
			return false
		}
		dupl = nextDupl
		return true
	}

	deadline := time.Now().Add(480 * time.Millisecond)
	duplRecreates := 0
	blackPresented := 0
	sawAnyFrame := false
	var (
		fallbackHDR *HDRFrame
		fallbackSDR *image.RGBA
		fallbackFmt uint32
		hasFallback bool
	)

	for attempt := 0; attempt < 16; attempt++ {
		rem := time.Until(deadline)
		if attempt > 0 && rem <= 0 {
			break
		}

		var timeoutMs uintptr
		switch {
		case hasFallback:
			timeoutMs = 25
		case attempt == 0:
			timeoutMs = 120
		default:
			ms := rem.Milliseconds()
			if ms > 80 {
				ms = 80
			}
			if ms < 16 {
				ms = 16
			}
			timeoutMs = uintptr(ms)
		}

		var frameInfo dxgiOutDuplFrameInfo
		var res *comObj
		ra, _, _ := syscall.SyscallN(
			dupl.vtblSlot(vtDuplAcquireNextFrame),
			uintptr(unsafe.Pointer(dupl)),
			timeoutMs,
			uintptr(unsafe.Pointer(&frameInfo)),
			uintptr(unsafe.Pointer(&res)),
		)
		raCode := uint32(ra)
		if raCode == dxgiErrorWaitTimeout {
			if hasFallback {
				return fallbackHDR, fallbackSDR, fallbackFmt, nil
			}
			continue
		}
		if raCode == dxgiErrorAccessLost {
			if duplRecreates < 2 && time.Now().Before(deadline) && recreateDupl() {
				duplRecreates++
				blackPresented = 0
				continue
			}
			if hasFallback {
				return fallbackHDR, fallbackSDR, fallbackFmt, nil
			}
			return nil, nil, 0, fmt.Errorf("winapi: AcquireNextFrame failed: 0x%08X", raCode)
		}
		if int32(raCode) < 0 || res == nil {
			if hasFallback {
				return fallbackHDR, fallbackSDR, fallbackFmt, nil
			}
			return nil, nil, 0, fmt.Errorf("winapi: AcquireNextFrame failed: 0x%08X", raCode)
		}

		copyErr := copyAcquiredFrame(res)
		res.release()
		syscall.SyscallN(dupl.vtblSlot(vtDuplReleaseFrame), uintptr(unsafe.Pointer(dupl)))
		if copyErr != nil {
			if hasFallback {
				return fallbackHDR, fallbackSDR, fallbackFmt, nil
			}
			return nil, nil, desc.Format, copyErr
		}
		sawAnyFrame = true

		var mapped d3d11MappedSubresource
		rm, _, _ := syscall.SyscallN(
			ctx.vtblSlot(vtCtxMap),
			uintptr(unsafe.Pointer(ctx)),
			uintptr(unsafe.Pointer(stagingTex)),
			0,
			d3d11MapRead,
			0,
			uintptr(unsafe.Pointer(&mapped)),
		)
		if int32(uint32(rm)) < 0 || mapped.Data == 0 {
			if hasFallback {
				return fallbackHDR, fallbackSDR, fallbackFmt, nil
			}
			return nil, nil, desc.Format, fmt.Errorf("winapi: ID3D11DeviceContext::Map failed: 0x%08X", uint32(rm))
		}

		basePtr := *(*unsafe.Pointer)(unsafe.Pointer(&mapped.Data))
		w, h := int(desc.Width), int(desc.Height)
		nonBlack := false
		switch desc.Format {
		case dxgiFormatR16G16B16A16Float:
			if mapped.RowPitch >= uint32(w*8) && mapped.RowPitch%2 == 0 {
				nonBlack = mappedFloat16HasNonBlack(basePtr, w, h, mapped.RowPitch, mon.SDRWhiteNits)
			}
		case dxgiFormatB8G8R8A8Unorm:
			if mapped.RowPitch >= uint32(w*4) {
				nonBlack = mappedBGRAHasNonBlack(basePtr, w, h, mapped.RowPitch)
			}
		default:
			syscall.SyscallN(ctx.vtblSlot(vtCtxUnmap), uintptr(unsafe.Pointer(ctx)), uintptr(unsafe.Pointer(stagingTex)), 0)
			return nil, nil, desc.Format, nil
		}

		isPresented := frameInfo.LastPresentTime != 0 || frameInfo.AccumulatedFrames > 0
		if nonBlack {
			hdrOut, sdrOut, extErr := extractMappedDXGIFrame(basePtr, desc, mapped.RowPitch, mon.SDRWhiteNits)
			syscall.SyscallN(ctx.vtblSlot(vtCtxUnmap), uintptr(unsafe.Pointer(ctx)), uintptr(unsafe.Pointer(stagingTex)), 0)
			if extErr != nil {
				return nil, nil, desc.Format, extErr
			}
			if isPresented || attempt >= 1 {
				return hdrOut, sdrOut, desc.Format, nil
			}
			// Static desktop frame 0 already holds valid pixels; keep it as a verified
			// fallback and give DWM one brief 25ms check for a fresher presented frame.
			fallbackHDR, fallbackSDR, fallbackFmt, hasFallback = hdrOut, sdrOut, desc.Format, true
			continue
		}

		syscall.SyscallN(ctx.vtblSlot(vtCtxUnmap), uintptr(unsafe.Pointer(ctx)), uintptr(unsafe.Pointer(stagingTex)), 0)
		if hasFallback {
			return fallbackHDR, fallbackSDR, fallbackFmt, nil
		}
		if isPresented {
			blackPresented++
			if blackPresented >= 2 && frameInfo.ProtectedContentMaskedOut == 0 && duplRecreates < 1 && time.Now().Before(deadline) {
				if recreateDupl() {
					duplRecreates++
					blackPresented = 0
					continue
				}
			}
		}
		time.Sleep(12 * time.Millisecond)
	}

	if hasFallback {
		return fallbackHDR, fallbackSDR, fallbackFmt, nil
	}
	if sawAnyFrame {
		return nil, nil, desc.Format, errDXGIAllBlack
	}
	return nil, nil, 0, fmt.Errorf("winapi: AcquireNextFrame timed out")
}

// dxgiHDRGrabber holds a persistent DXGI Desktop Duplication session for a
// single HDR monitor so live scrolling capture grabs tone-mapped SDR frames at
// 25 fps with zero per-frame COM/heap churn.
type dxgiHDRGrabber struct {
	mu          sync.Mutex
	mon         Monitor
	relRect     image.Rectangle // capture sub-rect relative to mon.Bounds.Min
	device      *comObj
	ctx         *comObj
	dupl        *comObj
	stagingTex  *comObj
	texDesc     d3d11Texture2DDesc
	cropFloat16 []uint16
	lastPix     []byte
	sessionPeak float32 // locked on first HDR frame so scrolling never pumps white levels
	haveFrame   bool
	closed      bool
}

func (g *dxgiHDRGrabber) ResetPeak() {
	g.mu.Lock()
	g.sessionPeak = 0
	g.mu.Unlock()
}

func newDXGIHDRGrabber(mon Monitor, physRect image.Rectangle) (*dxgiHDRGrabber, error) {
	if mon.Handle == 0 && mon.DeviceName == "" {
		return nil, fmt.Errorf("winapi: missing monitor handle/device name for HDR grabber")
	}
	inter := physRect.Canon().Intersect(mon.Bounds)
	if inter != physRect.Canon() || inter.Empty() {
		return nil, fmt.Errorf("winapi: grabber rect %v not contained in HDR monitor %v", physRect, mon.Bounds)
	}
	relRect := inter.Sub(mon.Bounds.Min)

	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	var prevDPI uintptr
	if procSetThreadDpiAwarenessCtx.Find() == nil {
		prevDPI, _, _ = procSetThreadDpiAwarenessCtx.Call(dpiAwarenessContextPerMonitorAwareV2)
		if prevDPI != 0 {
			defer procSetThreadDpiAwarenessCtx.Call(prevDPI)
		}
	}

	var factory *comObj
	hr, _, _ := procCreateDXGIFactory1.Call(
		uintptr(unsafe.Pointer(&iidIDXGIFactory1)),
		uintptr(unsafe.Pointer(&factory)),
	)
	if int32(uint32(hr)) < 0 || factory == nil {
		return nil, fmt.Errorf("winapi: CreateDXGIFactory1 failed: 0x%08X", uint32(hr))
	}
	defer factory.release()

	targetDev := strings.ToUpper(mon.DeviceName)
	var matchedAdapter, matchedOutput *comObj
	for ai := uintptr(0); ; ai++ {
		var adapter *comObj
		r, _, _ := syscall.SyscallN(
			factory.vtblSlot(vtFactoryEnumAdapters1),
			uintptr(unsafe.Pointer(factory)),
			ai,
			uintptr(unsafe.Pointer(&adapter)),
		)
		if uint32(r) == dxgiErrorNotFound || int32(uint32(r)) < 0 || adapter == nil {
			break
		}
		for oi := uintptr(0); ; oi++ {
			var output *comObj
			ro, _, _ := syscall.SyscallN(
				adapter.vtblSlot(vtAdapterEnumOutputs),
				uintptr(unsafe.Pointer(adapter)),
				oi,
				uintptr(unsafe.Pointer(&output)),
			)
			if uint32(ro) == dxgiErrorNotFound || int32(uint32(ro)) < 0 || output == nil {
				break
			}
			var desc dxgiOutputDesc
			rd, _, _ := syscall.SyscallN(
				output.vtblSlot(vtOutputGetDesc),
				uintptr(unsafe.Pointer(output)),
				uintptr(unsafe.Pointer(&desc)),
			)
			if int32(uint32(rd)) >= 0 {
				devName := strings.ToUpper(windows.UTF16ToString(desc.DeviceName[:]))
				if (mon.Handle != 0 && desc.Monitor == mon.Handle) || (targetDev != "" && devName == targetDev) {
					matchedAdapter = adapter
					matchedOutput = output
					break
				}
			}
			output.release()
		}
		if matchedOutput != nil {
			break
		}
		adapter.release()
	}
	if matchedAdapter == nil || matchedOutput == nil {
		return nil, fmt.Errorf("winapi: DXGI output not found for HDR monitor %q", mon.DeviceName)
	}
	defer matchedAdapter.release()
	defer matchedOutput.release()

	out5, qhr := matchedOutput.queryInterface(&iidIDXGIOutput5)
	if int32(qhr) < 0 || out5 == nil {
		return nil, fmt.Errorf("winapi: QueryInterface(IDXGIOutput5) failed: 0x%08X", qhr)
	}
	defer out5.release()

	var device, ctx *comObj
	hr, _, _ = procD3D11CreateDevice.Call(
		uintptr(unsafe.Pointer(matchedAdapter)),
		d3dDriverTypeUnknown,
		0,
		d3d11CreateDeviceBGRA,
		0,
		0,
		d3d11SDKVersion,
		uintptr(unsafe.Pointer(&device)),
		0,
		uintptr(unsafe.Pointer(&ctx)),
	)
	if int32(uint32(hr)) < 0 || device == nil || ctx == nil {
		if device != nil {
			device.release()
		}
		if ctx != nil {
			ctx.release()
		}
		return nil, fmt.Errorf("winapi: D3D11CreateDevice failed: 0x%08X", uint32(hr))
	}

	formats := []uint32{dxgiFormatR16G16B16A16Float, dxgiFormatB8G8R8A8Unorm}
	var dupl *comObj
	rd, _, _ := syscall.SyscallN(
		out5.vtblSlot(vtOutput5DuplicateOut1),
		uintptr(unsafe.Pointer(out5)),
		uintptr(unsafe.Pointer(device)),
		0,
		uintptr(len(formats)),
		uintptr(unsafe.Pointer(&formats[0])),
		uintptr(unsafe.Pointer(&dupl)),
	)
	if int32(uint32(rd)) < 0 || dupl == nil {
		ctx.release()
		device.release()
		return nil, fmt.Errorf("winapi: DuplicateOutput1 failed: 0x%08X", uint32(rd))
	}

	w, h := relRect.Dx(), relRect.Dy()
	mon.SDRWhiteNits = effectiveSDRWhiteNits(mon.SDRWhiteNits)
	return &dxgiHDRGrabber{
		mon:         mon,
		relRect:     relRect,
		device:      device,
		ctx:         ctx,
		dupl:        dupl,
		cropFloat16: make([]uint16, w*h*4),
		lastPix:     make([]byte, w*h*4),
	}, nil
}

func (g *dxgiHDRGrabber) GrabInto(dst *image.RGBA) (*image.RGBA, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.closed || g.dupl == nil {
		return nil, fmt.Errorf("winapi: dxgiHDRGrabber is closed")
	}

	w, h := g.relRect.Dx(), g.relRect.Dy()
	byteLen := w * h * 4
	if dst == nil || dst.Bounds().Dx() != w || dst.Bounds().Dy() != h || dst.Bounds().Min != (image.Point{}) || dst.Stride != w*4 || len(dst.Pix) < byteLen {
		dst = image.NewRGBA(image.Rect(0, 0, w, h))
	}

	// Non-blocking poll once the first desktop frame has been acquired so static
	// pauses never stall the 25fps capture ticker.
	maxAttempts := 1
	timeoutMs := uintptr(0)
	if !g.haveFrame {
		maxAttempts = 3
		timeoutMs = 100
	}

	gotNew := false
	gotPresented := false
	for attempt := 0; attempt < maxAttempts; attempt++ {
		var frameInfo dxgiOutDuplFrameInfo
		var res *comObj
		ra, _, _ := syscall.SyscallN(
			g.dupl.vtblSlot(vtDuplAcquireNextFrame),
			uintptr(unsafe.Pointer(g.dupl)),
			timeoutMs,
			uintptr(unsafe.Pointer(&frameInfo)),
			uintptr(unsafe.Pointer(&res)),
		)
		if uint32(ra) == dxgiErrorWaitTimeout {
			if g.haveFrame {
				copy(dst.Pix, g.lastPix)
				return dst, nil
			}
			if gotNew {
				// Static desktop: inspect the frame 0 already copied into stagingTex below.
				break
			}
			timeoutMs = 40
			continue
		}
		if int32(uint32(ra)) < 0 || res == nil {
			if gotNew {
				break
			}
			return nil, fmt.Errorf("winapi: AcquireNextFrame failed: 0x%08X", uint32(ra))
		}

		copyErr := g.copyToStagingLocked(res)
		res.release()
		syscall.SyscallN(g.dupl.vtblSlot(vtDuplReleaseFrame), uintptr(unsafe.Pointer(g.dupl)))
		if copyErr != nil {
			return nil, copyErr
		}
		gotNew = true
		if frameInfo.LastPresentTime != 0 || frameInfo.AccumulatedFrames > 0 {
			gotPresented = true
			break
		}
		if g.haveFrame {
			break
		}
		timeoutMs = 40
	}

	if !gotNew {
		if g.haveFrame {
			copy(dst.Pix, g.lastPix)
			return dst, nil
		}
		return nil, errHDRNoFrameYet
	}

	var mapped d3d11MappedSubresource
	rm, _, _ := syscall.SyscallN(
		g.ctx.vtblSlot(vtCtxMap),
		uintptr(unsafe.Pointer(g.ctx)),
		uintptr(unsafe.Pointer(g.stagingTex)),
		0,
		d3d11MapRead,
		0,
		uintptr(unsafe.Pointer(&mapped)),
	)
	if int32(uint32(rm)) < 0 || mapped.Data == 0 {
		return nil, fmt.Errorf("winapi: ID3D11DeviceContext::Map failed: 0x%08X", uint32(rm))
	}
	defer syscall.SyscallN(
		g.ctx.vtblSlot(vtCtxUnmap),
		uintptr(unsafe.Pointer(g.ctx)),
		uintptr(unsafe.Pointer(g.stagingTex)),
		0,
	)

	texW, texH := int(g.texDesc.Width), int(g.texDesc.Height)
	if g.relRect.Max.X > texW || g.relRect.Max.Y > texH {
		return nil, fmt.Errorf("winapi: HDR subrect %v exceeds surface %dx%d", g.relRect, texW, texH)
	}

	basePtr := *(*unsafe.Pointer)(unsafe.Pointer(&mapped.Data))
	switch g.texDesc.Format {
	case dxgiFormatR16G16B16A16Float:
		minRowPitch := uint32(g.relRect.Max.X) * 8
		if mapped.RowPitch < minRowPitch || mapped.RowPitch%2 != 0 {
			return nil, fmt.Errorf("winapi: unexpected HDR RowPitch %d < %d", mapped.RowPitch, minRowPitch)
		}
		rowElems := w * 4
		minXBytes := uintptr(g.relRect.Min.X) * 8
		for y := 0; y < h; y++ {
			srcPtr := unsafe.Add(basePtr, uintptr(g.relRect.Min.Y+y)*uintptr(mapped.RowPitch)+minXBytes)
			srcRow := unsafe.Slice((*uint16)(srcPtr), rowElems)
			dstOff := y * rowElems
			copy(g.cropFloat16[dstOff:dstOff+rowElems], srcRow)
		}
		frame := &HDRFrame{
			Width:        w,
			Height:       h,
			SDRWhiteNits: g.mon.SDRWhiteNits,
			Float16:      g.cropFloat16,
		}
		// Never accept an unpresented all-black initial duplication surface as Frame 0
		// (which would poison lastPix and lock sessionPeak on a blank buffer).
		if !g.haveFrame && !gotPresented && IsHDRFrameAllBlack(frame) {
			return nil, errHDRNoFrameYet
		}
		if g.sessionPeak <= 0 {
			g.sessionPeak = DetectHDRPeak(frame)
		}
		ToneMapHDRToSDRWithPeakInto(frame, dst, g.sessionPeak)

	case dxgiFormatB8G8R8A8Unorm:
		minRowPitch := uint32(g.relRect.Max.X) * 4
		if mapped.RowPitch < minRowPitch {
			return nil, fmt.Errorf("winapi: unexpected BGRA RowPitch %d < %d", mapped.RowPitch, minRowPitch)
		}
		minXBytes := uintptr(g.relRect.Min.X) * 4
		rowBytes := w * 4
		for y := 0; y < h; y++ {
			srcPtr := unsafe.Add(basePtr, uintptr(g.relRect.Min.Y+y)*uintptr(mapped.RowPitch)+minXBytes)
			srcRow := unsafe.Slice((*byte)(srcPtr), rowBytes)
			dstRow := dst.Pix[y*dst.Stride : y*dst.Stride+rowBytes]
			for i := 0; i < rowBytes; i += 4 {
				dstRow[i+0] = srcRow[i+2]
				dstRow[i+1] = srcRow[i+1]
				dstRow[i+2] = srcRow[i+0]
				dstRow[i+3] = 255
			}
		}
		if !g.haveFrame && !gotPresented && IsRGBAAllBlack(dst) {
			return nil, errHDRNoFrameYet
		}

	default:
		return nil, fmt.Errorf("winapi: unsupported DXGI scroll format %d", g.texDesc.Format)
	}

	copy(g.lastPix, dst.Pix)
	g.haveFrame = true
	return dst, nil
}

func (g *dxgiHDRGrabber) copyToStagingLocked(res *comObj) error {
	srcTex, thr := res.queryInterface(&iidID3D11Texture2D)
	if int32(thr) < 0 || srcTex == nil {
		return fmt.Errorf("winapi: QueryInterface(ID3D11Texture2D) failed: 0x%08X", thr)
	}
	defer srcTex.release()

	var curDesc d3d11Texture2DDesc
	syscall.SyscallN(
		srcTex.vtblSlot(vtTex2DGetDesc),
		uintptr(unsafe.Pointer(srcTex)),
		uintptr(unsafe.Pointer(&curDesc)),
	)
	if curDesc.Width == 0 || curDesc.Height == 0 {
		return fmt.Errorf("winapi: empty DXGI desktop surface (%dx%d)", curDesc.Width, curDesc.Height)
	}
	if g.stagingTex == nil || curDesc.Width != g.texDesc.Width || curDesc.Height != g.texDesc.Height || curDesc.Format != g.texDesc.Format {
		if g.stagingTex != nil {
			g.stagingTex.release()
			g.stagingTex = nil
		}
		stagingDesc := d3d11Texture2DDesc{
			Width:          curDesc.Width,
			Height:         curDesc.Height,
			MipLevels:      1,
			ArraySize:      1,
			Format:         curDesc.Format,
			SampleCount:    1,
			SampleQuality:  0,
			Usage:          d3d11UsageStaging,
			BindFlags:      0,
			CPUAccessFlags: d3d11CPUAccessRead,
			MiscFlags:      0,
		}
		var st *comObj
		rc, _, _ := syscall.SyscallN(
			g.device.vtblSlot(vtDeviceCreateTexture2D),
			uintptr(unsafe.Pointer(g.device)),
			uintptr(unsafe.Pointer(&stagingDesc)),
			0,
			uintptr(unsafe.Pointer(&st)),
		)
		if int32(uint32(rc)) < 0 || st == nil {
			return fmt.Errorf("winapi: CreateTexture2D(staging) failed: 0x%08X", uint32(rc))
		}
		g.stagingTex = st
		g.texDesc = curDesc
	}
	syscall.SyscallN(
		g.ctx.vtblSlot(vtCtxCopyResource),
		uintptr(unsafe.Pointer(g.ctx)),
		uintptr(unsafe.Pointer(g.stagingTex)),
		uintptr(unsafe.Pointer(srcTex)),
	)
	return nil
}

func (g *dxgiHDRGrabber) Close() {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.closed {
		return
	}
	g.closed = true
	if g.stagingTex != nil {
		g.stagingTex.release()
		g.stagingTex = nil
	}
	if g.dupl != nil {
		g.dupl.release()
		g.dupl = nil
	}
	if g.ctx != nil {
		g.ctx.release()
		g.ctx = nil
	}
	if g.device != nil {
		g.device.release()
		g.device = nil
	}
	g.cropFloat16 = nil
	g.lastPix = nil
}
