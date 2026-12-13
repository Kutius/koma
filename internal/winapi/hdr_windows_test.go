//go:build windows

package winapi

import (
	"image"
	"syscall"
	"testing"
	"unsafe"
)

func TestDisplayConfigAndMonitorHDRMetadataLive(t *testing.T) {
	mons := ListMonitors()
	if len(mons) == 0 {
		t.Skip("no active monitors in headless environment")
	}
	for _, m := range mons {
		if m.DeviceName == "" {
			t.Errorf("expected non-empty DeviceName for monitor %+v", m)
		}
		if m.SDRWhiteNits < 80 || m.SDRWhiteNits > 1000 {
			t.Errorf("unexpected SDRWhiteNits %.1f for monitor %q", m.SDRWhiteNits, m.DeviceName)
		}
		t.Logf("monitor %q bounds=%v dpi=%d hdr=%v sdrWhite=%.1f nits",
			m.DeviceName, m.Bounds, m.DPI, m.HDREnabled, m.SDRWhiteNits)
	}
}

func TestDXGIHDRCaptureSmokeOnWindows(t *testing.T) {
	mons := ListMonitors()
	if len(mons) == 0 {
		t.Skip("no active monitors")
	}
	// Exercise the full COM vtable path (IDXGIFactory1 -> IDXGIAdapter1 -> IDXGIOutput5 ->
	// D3D11CreateDevice -> DuplicateOutput1 -> AcquireNextFrame -> Staging CopyResource -> Map/Unmap)
	// requesting BOTH R16G16B16A16_FLOAT (HDR) and B8G8R8A8_UNORM (SDR) so the entire
	// COM/D3D11 pipeline executes end-to-end on both HDR and SDR Windows machines!
	hdr, gotFmt, err := captureMonitorDXGI(mons[0], []uint32{dxgiFormatR16G16B16A16Float, dxgiFormatB8G8R8A8Unorm})
	if err != nil {
		// In headless CI / RDP sessions Desktop Duplication is unavailable and CaptureMonitor falls back to GDI.
		t.Logf("DXGI duplication unavailable in this session (GDI fallback path): %v", err)
		return
	}
	t.Logf("live DXGI DuplicateOutput1 succeeded end-to-end: format=%d hdr=%v (sdrWhite=%.1f nits)",
		gotFmt, hdr != nil, mons[0].SDRWhiteNits)
	if hdr != nil {
		sdr := ToneMapHDRToSDR(hdr)
		if sdr == nil || sdr.Bounds().Dx() != hdr.Width || sdr.Bounds().Dy() != hdr.Height {
			t.Fatalf("ToneMapHDRToSDR failed on live DXGI HDR frame")
		}
	}
}

func TestCopyMappedDXGIRectSubrectAndBufferReuse(t *testing.T) {
	// 1. Float16 subrect with padded rowPitch and caller buffer reuse.
	const surfW, surfH = 6, 4
	const hdrPitch = surfW*8 + 16 // padded by 16 bytes
	hdrBuf := make([]byte, surfH*hdrPitch)
	for y := range surfH {
		row := unsafe.Slice((*uint16)(unsafe.Add(unsafe.Pointer(&hdrBuf[0]), uintptr(y)*hdrPitch)), surfW*4)
		for x := range surfW {
			off := x * 4
			row[off+0] = Float32ToHalfBits(float32(x + 1))
			row[off+1] = Float32ToHalfBits(float32(y + 1))
			row[off+2] = Float32ToHalfBits(float32(x + y))
			row[off+3] = Float32ToHalfBits(1.0)
		}
	}
	sub := image.Rect(2, 1, 5, 3) // 3x2
	reuseF16 := make([]uint16, sub.Dx()*sub.Dy()*4)
	descHDR := d3d11Texture2DDesc{Width: surfW, Height: surfH, Format: dxgiFormatR16G16B16A16Float}
	frame, sdr, err := copyMappedDXGIRect(unsafe.Pointer(&hdrBuf[0]), descHDR, hdrPitch, sub, 240, reuseF16, nil)
	if err != nil || frame == nil || sdr != nil {
		t.Fatalf("float16 copyMappedDXGIRect failed: frame=%v sdr=%v err=%v", frame, sdr, err)
	}
	if &frame.Float16[0] != &reuseF16[0] {
		t.Fatalf("expected float16Dst slice to be reused in place")
	}
	if frame.Width != 3 || frame.Height != 2 || frame.Float16[0] != Float32ToHalfBits(3) || frame.Float16[1] != Float32ToHalfBits(2) {
		t.Fatalf("unexpected float16 pixel (0,0): %+v", frame.Float16[:4])
	}

	// 2. BGRA subrect with padded rowPitch and caller RGBA reuse.
	const bgraPitch = surfW*4 + 12
	bgraBuf := make([]byte, surfH*bgraPitch)
	for y := range surfH {
		row := bgraBuf[y*bgraPitch : y*bgraPitch+surfW*4]
		for x := range surfW {
			off := x * 4
			row[off+0] = byte(x * 10)  // B
			row[off+1] = byte(y * 20)  // G
			row[off+2] = byte(100 + x) // R
			row[off+3] = 0             // A (must become 255)
		}
	}
	reuseRGBA := image.NewRGBA(image.Rect(0, 0, sub.Dx(), sub.Dy()))
	descBGRA := d3d11Texture2DDesc{Width: surfW, Height: surfH, Format: dxgiFormatB8G8R8A8Unorm}
	frame, sdr, err = copyMappedDXGIRect(unsafe.Pointer(&bgraBuf[0]), descBGRA, bgraPitch, sub, 80, nil, reuseRGBA)
	if err != nil || frame != nil || sdr != reuseRGBA {
		t.Fatalf("BGRA copyMappedDXGIRect failed: frame=%v reused=%v err=%v", frame, sdr == reuseRGBA, err)
	}
	if c := sdr.RGBAAt(0, 0); c.R != 102 || c.G != 20 || c.B != 20 || c.A != 255 {
		t.Fatalf("unexpected BGRA->RGBA pixel (0,0): %+v, want (102,20,20,255)", c)
	}

	// 3. Error guards: out-of-bounds subrect, undersized pitch, unsupported format.
	if _, _, err := copyMappedDXGIRect(unsafe.Pointer(&bgraBuf[0]), descBGRA, bgraPitch, image.Rect(0, 0, surfW+1, surfH), 80, nil, nil); err == nil {
		t.Fatalf("expected error for out-of-bounds subrect")
	}
	if _, _, err := copyMappedDXGIRect(unsafe.Pointer(&hdrBuf[0]), descHDR, 4, sub, 80, nil, nil); err == nil {
		t.Fatalf("expected error for undersized HDR rowPitch")
	}
	if _, _, err := copyMappedDXGIRect(unsafe.Pointer(&bgraBuf[0]), d3d11Texture2DDesc{Width: surfW, Height: surfH, Format: 999}, bgraPitch, sub, 80, nil, nil); err == nil {
		t.Fatalf("expected error for unsupported format")
	}
}

func TestComObjGetObjZeroAllocAndArgLimit(t *testing.T) {
	var target comObj
	cb := syscall.NewCallback(func(this, a1, a2, outPtr uintptr) uintptr {
		if a1 != 11 || a2 != 22 {
			return uintptr(hrInvalidArg)
		}
		*(**comObj)(*(*unsafe.Pointer)(unsafe.Pointer(&outPtr))) = &target
		return hrOK
	})
	vtbl := [4]uintptr{0, 0, 0, cb}
	obj := comObj{vtbl: &vtbl[0]}

	got, hr := obj.getObj(3, 11, 22)
	if hr != hrOK || got != &target {
		t.Fatalf("getObj failed: got=%p want=%p hr=0x%08X", got, &target, hr)
	}

	// Verify 0 heap allocations on repeated getObj calls.
	allocs := testing.AllocsPerRun(200, func() {
		g, h := obj.getObj(3, 11, 22)
		if h != hrOK || g != &target {
			t.Fatalf("unexpected getObj result: %p 0x%08X", g, h)
		}
	})
	if allocs != 0 {
		t.Fatalf("comObj.getObj allocated %.1f times/op, want 0", allocs)
	}

	// Verify arg-limit guard fails cleanly with E_INVALIDARG instead of silently truncating.
	if g, h := obj.getObj(3, 1, 2, 3, 4, 5, 6, 7, 8, 9, 10); g != nil || h != hrInvalidArg {
		t.Fatalf("getObj(>9 args) = (%p, 0x%08X), want (nil, 0x%08X)", g, h, hrInvalidArg)
	}
	if h := obj.call(3, 1, 2, 3, 4, 5, 6, 7, 8, 9, 10); h != hrInvalidArg {
		t.Fatalf("call(>9 args) = 0x%08X, want 0x%08X", h, hrInvalidArg)
	}
	var nilObj *comObj
	if g, h := nilObj.getObj(3); g != nil || h != hrInvalidArg {
		t.Fatalf("nil.getObj = (%p, 0x%08X), want (nil, 0x%08X)", g, h, hrInvalidArg)
	}
}
