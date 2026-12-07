//go:build windows

package winapi

import (
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"math"
	"runtime"
	"strings"
	"syscall"
	"time"
	"unicode"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	combase = windows.NewLazySystemDLL("combase.dll")

	procRoInitialize              = combase.NewProc("RoInitialize")
	procRoUninitialize            = combase.NewProc("RoUninitialize")
	procRoGetActivationFactory    = combase.NewProc("RoGetActivationFactory")
	procWindowsCreateString       = combase.NewProc("WindowsCreateString")
	procWindowsDeleteString       = combase.NewProc("WindowsDeleteString")
	procWindowsGetStringRawBuffer = combase.NewProc("WindowsGetStringRawBuffer")
)

const (
	roInitMultithreaded    = 1
	hrOK                   = 0
	hrFalse                = 1
	hrRPCChangedMode       = 0x80010106
	bitmapPixelFormatBgra8 = 87
	bitmapAlphaModeIgnore  = 2
	asyncStatusCompleted   = 1
	asyncStatusCanceled    = 2
	asyncStatusError       = 3
)

var (
	iidIBufferFactory         = windows.GUID{Data1: 0x71AF914D, Data2: 0xC10F, Data3: 0x484B, Data4: [8]byte{0xBC, 0x50, 0x14, 0xBC, 0x62, 0x3B, 0x3A, 0x27}}
	iidIBufferByteAccess      = windows.GUID{Data1: 0x905A0FEF, Data2: 0xBC53, Data3: 0x11DF, Data4: [8]byte{0x8C, 0x49, 0x00, 0x1E, 0x4F, 0xC6, 0x86, 0xDA}}
	iidISoftwareBitmapStatics = windows.GUID{Data1: 0xDF0385DB, Data2: 0x672F, Data3: 0x4A9D, Data4: [8]byte{0x80, 0x6E, 0xC2, 0x44, 0x2F, 0x34, 0x3E, 0x86}}
	iidIOcrEngineStatics      = windows.GUID{Data1: 0x5BFFA85A, Data2: 0x3384, Data3: 0x3540, Data4: [8]byte{0x99, 0x40, 0x69, 0x91, 0x20, 0xD4, 0x28, 0xA8}}
	iidIAsyncInfo             = windows.GUID{Data1: 0x00000036, Data2: 0x0000, Data3: 0x0000, Data4: [8]byte{0xC0, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x46}}
	iidIClosable              = windows.GUID{Data1: 0x30D5A829, Data2: 0x7FA4, Data3: 0x4026, Data4: [8]byte{0x83, 0xBB, 0xD7, 0x5B, 0xAE, 0x4E, 0xA9, 0x9E}}
)

// ErrOCRNoLanguage indicates Windows has no OCR language pack installed.
var ErrOCRNoLanguage = errors.New("未检测到可用的 Windows OCR 语言包，请在系统「设置 → 时间和语言 → 语言」中安装中文或英文语言功能")

type OCRWord struct {
	Text string
	Rect image.Rectangle
}

type OCRResult struct {
	Text  string
	Lines []string
	Words []OCRWord
}

type winrtRectF struct{ X, Y, W, H float32 }

type comObj struct{ vtbl *uintptr }

func (o *comObj) vtblSlot(slot int) uintptr {
	return *(*uintptr)(unsafe.Add(unsafe.Pointer(o.vtbl), uintptr(slot)*unsafe.Sizeof(uintptr(0))))
}

func (o *comObj) call(slot int, args ...uintptr) uint32 {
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
	var out *comObj
	hr := o.call(slot, append(args, uintptr(unsafe.Pointer(&out)))...)
	return out, hr
}

func (o *comObj) getHString(slot int) (string, bool) {
	var hs uintptr
	if o.call(slot, uintptr(unsafe.Pointer(&hs))) != hrOK || hs == 0 {
		return "", false
	}
	s := hstringToGo(hs)
	procWindowsDeleteString.Call(hs)
	return s, true
}

func (o *comObj) closeClosable() {
	if o == nil {
		return
	}
	if cl, hr := o.queryInterface(&iidIClosable); hr == hrOK && cl != nil {
		cl.call(6) // IClosable::Close
		cl.release()
	}
}

func forEachVectorView(view *comObj, fn func(i uint32, elem *comObj)) {
	var count uint32
	if view == nil || view.call(7, uintptr(unsafe.Pointer(&count))) != hrOK {
		return
	}
	for i := range count {
		if elem, hr := view.getObj(6, uintptr(i)); hr == hrOK && elem != nil {
			fn(i, elem)
			elem.release()
		}
	}
}

func createHString(s string) (uintptr, error) {
	u16, err := windows.UTF16FromString(s)
	if err != nil {
		return 0, err
	}
	var hs uintptr
	r, _, _ := procWindowsCreateString.Call(uintptr(unsafe.Pointer(&u16[0])), uintptr(len(u16)-1), uintptr(unsafe.Pointer(&hs)))
	if uint32(r) != hrOK {
		return 0, fmt.Errorf("WindowsCreateString(%q): 0x%08X", s, uint32(r))
	}
	return hs, nil
}

func hstringToGo(hs uintptr) string {
	if hs == 0 {
		return ""
	}
	var length uint32
	ptr, _, _ := procWindowsGetStringRawBuffer.Call(hs, uintptr(unsafe.Pointer(&length)))
	if ptr == 0 || length == 0 {
		return ""
	}
	u16 := make([]uint16, length)
	copy(u16, unsafe.Slice((*uint16)(*(*unsafe.Pointer)(unsafe.Pointer(&ptr))), length))
	return windows.UTF16ToString(u16)
}

func getActivationFactory(className string, iid *windows.GUID) (*comObj, error) {
	hs, err := createHString(className)
	if err != nil {
		return nil, err
	}
	defer procWindowsDeleteString.Call(hs)
	var factory *comObj
	r, _, _ := procRoGetActivationFactory.Call(hs, uintptr(unsafe.Pointer(iid)), uintptr(unsafe.Pointer(&factory)))
	if uint32(r) != hrOK || factory == nil {
		return nil, fmt.Errorf("RoGetActivationFactory(%s): 0x%08X", className, uint32(r))
	}
	return factory, nil
}

// RecognizeText runs Windows 10/11 built-in offline OCR (Windows.Media.Ocr) on img.
func RecognizeText(img *image.RGBA) (OCRResult, error) {
	if img == nil || img.Bounds().Dx() < 2 || img.Bounds().Dy() < 2 {
		return OCRResult{}, errors.New("图像为空或尺寸过小")
	}
	type ocrOut struct {
		res OCRResult
		err error
	}
	ch := make(chan ocrOut, 1)
	go func() {
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		res, err := recognizeTextOnThread(img)
		ch <- ocrOut{res, err}
	}()
	out := <-ch
	return out.res, out.err
}

func recognizeTextOnThread(img *image.RGBA) (OCRResult, error) {
	if err := combase.Load(); err != nil {
		return OCRResult{}, fmt.Errorf("无法加载系统组件 combase.dll: %w", err)
	}
	rInit, _, _ := procRoInitialize.Call(roInitMultithreaded)
	hrInit := uint32(rInit)
	if hrInit == hrOK || hrInit == hrFalse {
		defer procRoUninitialize.Call()
	} else if hrInit != hrRPCChangedMode {
		return OCRResult{}, fmt.Errorf("RoInitialize 失败: 0x%08X", hrInit)
	}

	ocrStatics, err := getActivationFactory("Windows.Media.Ocr.OcrEngine", &iidIOcrEngineStatics)
	if err != nil {
		return OCRResult{}, fmt.Errorf("当前系统不支持 Windows 原生 OCR: %w", err)
	}
	defer ocrStatics.release()

	var maxDim uint32
	if ocrStatics.call(6, uintptr(unsafe.Pointer(&maxDim))) != hrOK || maxDim == 0 {
		maxDim = 4096
	}
	engine := tryCreatePreferredOcrEngine(ocrStatics)
	if engine == nil {
		var hr uint32
		if engine, hr = ocrStatics.getObj(10); hr != hrOK || engine == nil {
			return OCRResult{}, ErrOCRNoLanguage
		}
	}
	defer engine.release()

	origW, origH := img.Bounds().Dx(), img.Bounds().Dy()
	prep, prepScale, prepPad := prepareOCRImage(img, int(maxDim))
	w, h := prep.Bounds().Dx(), prep.Bounds().Dy()

	softBmp, err := createSoftwareBitmapBGRA(prep, w, h)
	if err != nil {
		return OCRResult{}, err
	}
	defer func() {
		softBmp.closeClosable()
		softBmp.release()
	}()

	asyncOp, hr := engine.getObj(6, uintptr(unsafe.Pointer(softBmp)))
	if hr != hrOK || asyncOp == nil {
		return OCRResult{}, fmt.Errorf("OcrEngine.RecognizeAsync 失败: 0x%08X", hr)
	}
	defer asyncOp.release()

	ocrRes, err := awaitWinRTAsyncObj(asyncOp, 15*time.Second)
	if err != nil {
		return OCRResult{}, err
	}
	defer ocrRes.release()

	var lines []string
	var words []OCRWord
	if linesView, hr := ocrRes.getObj(6); hr == hrOK && linesView != nil {
		defer linesView.release()
		forEachVectorView(linesView, func(_ uint32, lineObj *comObj) {
			if txt, ok := lineObj.getHString(7); ok {
				if cleaned := CleanOCRLine(txt); cleaned != "" {
					lines = append(lines, cleaned)
				}
			}
			if wordsView, hr := lineObj.getObj(6); hr == hrOK && wordsView != nil {
				forEachVectorView(wordsView, func(_ uint32, wordObj *comObj) {
					var rc winrtRectF
					rBR := wordObj.call(6, uintptr(unsafe.Pointer(&rc)))
					wTxt, _ := wordObj.getHString(7)
					wTxt = strings.TrimSpace(wTxt)
					if rBR == hrOK && wTxt != "" && rc.W > 0 && rc.H > 0 && prepScale > 0 {
						x0 := ClampInt(int(math.Floor((float64(rc.X)-float64(prepPad))/prepScale)), 0, max(0, origW-1))
						y0 := ClampInt(int(math.Floor((float64(rc.Y)-float64(prepPad))/prepScale)), 0, max(0, origH-1))
						x1 := ClampInt(int(math.Ceil((float64(rc.X+rc.W)-float64(prepPad))/prepScale)), x0+1, origW)
						y1 := ClampInt(int(math.Ceil((float64(rc.Y+rc.H)-float64(prepPad))/prepScale)), y0+1, origH)
						if x1 > x0 && y1 > y0 {
							words = append(words, OCRWord{Text: wTxt, Rect: image.Rect(x0, y0, x1, y1)})
						}
					}
				})
				wordsView.release()
			}
		})
	}
	if len(lines) == 0 {
		if txt, ok := ocrRes.getHString(8); ok {
			if cleaned := CleanOCRLine(txt); cleaned != "" {
				lines = []string{cleaned}
			}
		}
	}
	return OCRResult{Text: strings.Join(lines, "\n"), Lines: lines, Words: words}, nil
}

func createSoftwareBitmapBGRA(prep *image.RGBA, w, h int) (*comObj, error) {
	byteLen := uint32(w * h * 4)
	bufFactory, err := getActivationFactory("Windows.Storage.Streams.Buffer", &iidIBufferFactory)
	if err != nil {
		return nil, err
	}
	defer bufFactory.release()

	ibuf, hr := bufFactory.getObj(6, uintptr(byteLen))
	if hr != hrOK || ibuf == nil {
		return nil, fmt.Errorf("Buffer.Create 失败: 0x%08X", hr)
	}
	defer ibuf.release()
	if hr := ibuf.call(8, uintptr(byteLen)); hr != hrOK {
		return nil, fmt.Errorf("Buffer.put_Length 失败: 0x%08X", hr)
	}

	byteAccess, hr := ibuf.queryInterface(&iidIBufferByteAccess)
	if hr != hrOK || byteAccess == nil {
		return nil, fmt.Errorf("QueryInterface(IBufferByteAccess) 失败: 0x%08X", hr)
	}
	var rawPtr unsafe.Pointer
	hr = byteAccess.call(3, uintptr(unsafe.Pointer(&rawPtr)))
	byteAccess.release()
	if hr != hrOK || rawPtr == nil {
		return nil, fmt.Errorf("IBufferByteAccess.Buffer 失败: 0x%08X", hr)
	}

	dst := unsafe.Slice((*byte)(rawPtr), byteLen)
	for y := range h {
		copyBGRAToRGBA(dst[y*w*4:(y+1)*w*4], prep.Pix[y*prep.Stride:y*prep.Stride+w*4])
	}

	sbStatics, err := getActivationFactory("Windows.Graphics.Imaging.SoftwareBitmap", &iidISoftwareBitmapStatics)
	if err != nil {
		return nil, err
	}
	defer sbStatics.release()

	softBmp, hr := sbStatics.getObj(10, uintptr(unsafe.Pointer(ibuf)), bitmapPixelFormatBgra8, uintptr(w), uintptr(h), bitmapAlphaModeIgnore)
	if hr != hrOK || softBmp == nil {
		return nil, fmt.Errorf("SoftwareBitmap.CreateCopyWithAlphaFromBuffer 失败: 0x%08X", hr)
	}
	return softBmp, nil
}

func awaitWinRTAsyncObj(asyncOp *comObj, timeout time.Duration) (*comObj, error) {
	info, hr := asyncOp.queryInterface(&iidIAsyncInfo)
	if hr != hrOK || info == nil {
		return nil, fmt.Errorf("QueryInterface(IAsyncInfo) 失败: 0x%08X", hr)
	}
	defer func() {
		info.call(10) // Close after GetResults
		info.release()
	}()

	deadline := time.Now().Add(timeout)
	for {
		var status int32
		if hr := info.call(7, uintptr(unsafe.Pointer(&status))); hr != hrOK {
			return nil, fmt.Errorf("IAsyncInfo.get_Status 失败: 0x%08X", hr)
		}
		switch status {
		case asyncStatusCompleted:
			res, hr := asyncOp.getObj(8) // IAsyncOperation::GetResults
			if hr != hrOK || res == nil {
				return nil, fmt.Errorf("GetResults 失败: 0x%08X", hr)
			}
			return res, nil
		case asyncStatusCanceled:
			return nil, errors.New("文字识别已取消")
		case asyncStatusError:
			var errCode uint32
			info.call(8, uintptr(unsafe.Pointer(&errCode)))
			return nil, fmt.Errorf("OCR 识别出错: 0x%08X", errCode)
		}
		if time.Now().After(deadline) {
			info.call(9) // Cancel
			return nil, errors.New("文字识别超时")
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func tryCreatePreferredOcrEngine(ocrStatics *comObj) *comObj {
	langs, hr := ocrStatics.getObj(7)
	if hr != hrOK || langs == nil {
		return nil
	}
	defer langs.release()

	bestIdx, bestPrio := int32(-1), -1
	forEachVectorView(langs, func(i uint32, lang *comObj) {
		tag, _ := lang.getHString(6)
		tag = strings.ToLower(tag)
		prio := 1
		switch {
		case strings.HasPrefix(tag, "zh-hans") || tag == "zh-cn":
			prio = 100
		case strings.HasPrefix(tag, "zh-hant") || tag == "zh-tw" || tag == "zh-hk":
			prio = 80
		case strings.HasPrefix(tag, "zh"):
			prio = 70
		case strings.HasPrefix(tag, "en"):
			prio = 40
		}
		if prio > bestPrio {
			bestPrio, bestIdx = prio, int32(i)
		}
	})
	if bestIdx < 0 {
		return nil
	}
	lang, hr := langs.getObj(6, uintptr(bestIdx))
	if hr != hrOK || lang == nil {
		return nil
	}
	defer lang.release()
	if engine, hr := ocrStatics.getObj(9, uintptr(unsafe.Pointer(lang))); hr == hrOK {
		return engine
	}
	return nil
}

// prepareOCRImage upscales small UI text, inverts dark-mode captures, and adds background-matched padding.
func prepareOCRImage(src *image.RGBA, maxDim int) (*image.RGBA, float64, int) {
	if maxDim < 256 {
		maxDim = 4096
	}
	sw, sh := src.Bounds().Dx(), src.Bounds().Dy()
	const pad = 24

	bgR, bgG, bgB := sampleEdgeColor(src)
	darkBg := (0.2126*float64(bgR) + 0.7152*float64(bgG) + 0.0722*float64(bgB)) < 115.0

	scale := 2.0
	if sw < 160 || sh < 64 {
		scale = 2.5
	}
	maxContent := float64(maxDim - pad*2)
	scale = min(scale, maxContent/float64(sw), maxContent/float64(sh))
	if scale <= 0 {
		scale = 1.0
	}

	cw, ch := max(1, int(float64(sw)*scale+0.5)), max(1, int(float64(sh)*scale+0.5))
	dst := image.NewRGBA(image.Rect(0, 0, cw+pad*2, ch+pad*2))
	padCol := color.RGBA{R: bgR, G: bgG, B: bgB, A: 255}
	if darkBg {
		padCol = color.RGBA{R: 255 - bgR, G: 255 - bgG, B: 255 - bgB, A: 255}
	}
	draw.Draw(dst, dst.Bounds(), &image.Uniform{C: padCol}, image.Point{}, draw.Src)

	invScale := 1.0 / scale
	for y := range ch {
		sy := (float64(y)+0.5)*invScale - 0.5
		y0 := ClampInt(int(sy), 0, sh-1)
		y1 := ClampInt(y0+1, 0, sh-1)
		fy := max(0.0, sy-float64(y0))
		dRow, sRow0, sRow1 := (y+pad)*dst.Stride, y0*src.Stride, y1*src.Stride
		for x := range cw {
			sx := (float64(x)+0.5)*invScale - 0.5
			x0 := ClampInt(int(sx), 0, sw-1)
			x1 := ClampInt(x0+1, 0, sw-1)
			fx := max(0.0, sx-float64(x0))
			o00, o10, o01, o11 := sRow0+x0*4, sRow0+x1*4, sRow1+x0*4, sRow1+x1*4
			do := dRow + (x+pad)*4
			for c := range 3 {
				top := float64(src.Pix[o00+c])*(1-fx) + float64(src.Pix[o10+c])*fx
				bot := float64(src.Pix[o01+c])*(1-fx) + float64(src.Pix[o11+c])*fx
				v := uint8(ClampInt(int(top*(1-fy)+bot*fy+0.5), 0, 255))
				if darkBg {
					v = 255 - v
				}
				dst.Pix[do+c] = v
			}
			dst.Pix[do+3] = 255
		}
	}
	return dst, scale, pad
}

func sampleEdgeColor(src *image.RGBA) (r, g, b uint8) {
	sw, sh := src.Bounds().Dx(), src.Bounds().Dy()
	if sw <= 0 || sh <= 0 {
		return 255, 255, 255
	}
	var sr, sg, sb, n int
	add := func(x, y int) {
		o := y*src.Stride + x*4
		sr += int(src.Pix[o])
		sg += int(src.Pix[o+1])
		sb += int(src.Pix[o+2])
		n++
	}
	for x := 0; x < sw; x += max(1, sw/24) {
		add(x, 0)
		add(x, sh-1)
	}
	for y := 0; y < sh; y += max(1, sh/24) {
		add(0, y)
		add(sw-1, y)
	}
	if n == 0 {
		return 255, 255, 255
	}
	return uint8(sr / n), uint8(sg / n), uint8(sb / n)
}

// CleanOCRLine removes spurious spaces Windows OCR inserts between adjacent CJK characters.
func CleanOCRLine(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	runes := []rune(s)
	out := make([]rune, 0, len(runes))
	for i, r := range runes {
		if r == ' ' && len(out) > 0 && i+1 < len(runes) && isCJKOrPunct(out[len(out)-1]) && isCJKOrPunct(runes[i+1]) {
			continue
		}
		out = append(out, r)
	}
	return string(out)
}

func isCJKOrPunct(r rune) bool {
	return unicode.In(r, unicode.Han, unicode.Hiragana, unicode.Katakana) ||
		(r >= 0x3000 && r <= 0x303F) || (r >= 0xFF00 && r <= 0xFFEF)
}
