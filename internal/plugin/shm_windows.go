//go:build windows

package plugin

import (
	"crypto/rand"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"image"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	shmHeaderBytes = 16
	shmMagic       = 0x4B4D5348 // "KMSH"
)

// SharedImage holds a Windows named shared-memory mapping carrying raw RGBA pixels
// for zero-copy high-throughput transfer to local image processor plugins.
type SharedImage struct {
	Name   string
	Width  int
	Height int
	Stride int
	handle windows.Handle
	addr   uintptr
	size   int
}

func mappedSlice(addr uintptr, n int) []byte {
	p := *(*unsafe.Pointer)(unsafe.Pointer(&addr))
	return unsafe.Slice((*byte)(p), n)
}

// NewSharedImage copies an *image.RGBA into a freshly created named file mapping.
// Layout: [4B magic "KMSH"][4B width LE][4B height LE][4B stride LE][raw RGBA pixels].
func NewSharedImage(img *image.RGBA) (*SharedImage, error) {
	if img == nil || img.Bounds().Empty() {
		return nil, errors.New("empty image")
	}
	w, h := img.Bounds().Dx(), img.Bounds().Dy()
	stride := w * 4
	pixBytes := stride * h
	total := shmHeaderBytes + pixBytes

	var rnd [8]byte
	_, _ = rand.Read(rnd[:])
	name := "Local\\KomaSHM_" + hex.EncodeToString(rnd[:])
	namePtr, err := windows.UTF16PtrFromString(name)
	if err != nil {
		return nil, err
	}
	sizeHi := uint32(uint64(total) >> 32)
	sizeLo := uint32(uint64(total) & 0xFFFFFFFF)
	hMap, err := windows.CreateFileMapping(windows.InvalidHandle, nil, windows.PAGE_READWRITE, sizeHi, sizeLo, namePtr)
	if err != nil {
		return nil, fmt.Errorf("CreateFileMapping: %w", err)
	}
	addr, err := windows.MapViewOfFile(hMap, windows.FILE_MAP_WRITE, 0, 0, uintptr(total))
	if err != nil {
		_ = windows.CloseHandle(hMap)
		return nil, fmt.Errorf("MapViewOfFile: %w", err)
	}
	dst := mappedSlice(addr, total)
	binary.LittleEndian.PutUint32(dst[0:4], shmMagic)
	binary.LittleEndian.PutUint32(dst[4:8], uint32(w))
	binary.LittleEndian.PutUint32(dst[8:12], uint32(h))
	binary.LittleEndian.PutUint32(dst[12:16], uint32(stride))

	if img.Stride == stride && img.Rect.Min == (image.Point{}) && len(img.Pix) >= pixBytes {
		copy(dst[shmHeaderBytes:], img.Pix[:pixBytes])
	} else {
		rowDst := shmHeaderBytes
		for y := img.Rect.Min.Y; y < img.Rect.Max.Y; y++ {
			off := img.PixOffset(img.Rect.Min.X, y)
			copy(dst[rowDst:rowDst+stride], img.Pix[off:off+stride])
			rowDst += stride
		}
	}

	return &SharedImage{
		Name:   name,
		Width:  w,
		Height: h,
		Stride: stride,
		handle: hMap,
		addr:   addr,
		size:   total,
	}, nil
}

// ReadSharedImage reads back an *image.RGBA from a named shared memory mapping.
func ReadSharedImage(name string) (*image.RGBA, error) {
	namePtr, err := windows.UTF16PtrFromString(name)
	if err != nil {
		return nil, err
	}
	// OpenFileMappingW via kernel32
	procOpen := modKernel32.NewProc("OpenFileMappingW")
	hRaw, _, callErr := procOpen.Call(
		uintptr(windows.FILE_MAP_READ),
		0,
		uintptr(unsafe.Pointer(namePtr)),
	)
	if hRaw == 0 {
		return nil, fmt.Errorf("OpenFileMappingW(%s): %w", name, callErr)
	}
	hMap := windows.Handle(hRaw)
	defer windows.CloseHandle(hMap)

	hdrAddr, err := windows.MapViewOfFile(hMap, windows.FILE_MAP_READ, 0, 0, shmHeaderBytes)
	if err != nil {
		return nil, fmt.Errorf("MapViewOfFile header: %w", err)
	}
	hdr := mappedSlice(hdrAddr, shmHeaderBytes)
	magic := binary.LittleEndian.Uint32(hdr[0:4])
	w := int(binary.LittleEndian.Uint32(hdr[4:8]))
	h := int(binary.LittleEndian.Uint32(hdr[8:12]))
	stride := int(binary.LittleEndian.Uint32(hdr[12:16]))
	_ = windows.UnmapViewOfFile(hdrAddr)

	if magic != shmMagic || w <= 0 || h <= 0 || stride < w*4 {
		return nil, errors.New("invalid shared image header")
	}
	total := shmHeaderBytes + stride*h
	fullAddr, err := windows.MapViewOfFile(hMap, windows.FILE_MAP_READ, 0, 0, uintptr(total))
	if err != nil {
		return nil, fmt.Errorf("MapViewOfFile pixels: %w", err)
	}
	defer windows.UnmapViewOfFile(fullAddr)

	src := mappedSlice(fullAddr, total)
	out := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		sOff := shmHeaderBytes + y*stride
		dOff := y * out.Stride
		copy(out.Pix[dOff:dOff+w*4], src[sOff:sOff+w*4])
	}
	return out, nil
}

// Close unmaps the shared memory view and releases the OS mapping handle.
func (s *SharedImage) Close() {
	if s == nil {
		return
	}
	if s.addr != 0 {
		_ = windows.UnmapViewOfFile(s.addr)
		s.addr = 0
	}
	if s.handle != 0 {
		_ = windows.CloseHandle(s.handle)
		s.handle = 0
	}
}
