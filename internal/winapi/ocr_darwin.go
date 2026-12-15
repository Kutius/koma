//go:build darwin

package winapi

import (
	"cmp"
	"errors"
	"fmt"
	"image"
	"math"
	"runtime"
	"slices"
	"strings"
	"unicode"
	"unicode/utf16"
	"unsafe"

	"github.com/ebitengine/purego/objc"
)

// ErrOCRNoLanguage indicates macOS Vision OCR could not initialize.
var ErrOCRNoLanguage = errors.New("系统文字识别不可用")

// RecognizeText performs high-accuracy offline OCR on img using macOS Vision Framework
// (VNRecognizeTextRequest), returning reading-order lines and per-word bounding boxes
// in img's pixel coordinate space.
func RecognizeText(img *image.RGBA) (OCRResult, error) {
	if img == nil || img.Bounds().Dx() < 2 || img.Bounds().Dy() < 2 {
		return OCRResult{}, errors.New("winapi: image too small for OCR")
	}
	initDarwinLibs()
	if libVis == 0 || objc.GetClass("VNRecognizeTextRequest") == 0 || objc.GetClass("VNImageRequestHandler") == 0 {
		return OCRResult{}, ErrOCRNoLanguage
	}

	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	// Pack into a contiguous top-down RGBA buffer so CGDataProvider sees exact stride w*4.
	var pix []byte
	if b.Min == (image.Point{}) && img.Stride == w*4 && len(img.Pix) >= w*h*4 {
		pix = img.Pix[:w*h*4]
	} else {
		pix = make([]byte, w*h*4)
		for y := range h {
			srcOff := y * img.Stride
			copy(pix[y*w*4:(y+1)*w*4], img.Pix[srcOff:srcOff+w*4])
		}
	}

	cs := createSRGBColorSpace()
	if cs == 0 {
		return OCRResult{}, errors.New("winapi: Vision OCR color space creation failed")
	}
	defer cgColorSpaceRelease(cs)

	// Keep pix alive until AFTER cgImageRelease and cgDataProviderRelease run (LIFO defer order).
	defer runtime.KeepAlive(pix)

	provider := cgDataProviderCreateWithData(0, unsafe.Pointer(&pix[0]), uintptr(len(pix)), 0)
	if provider == 0 {
		return OCRResult{}, errors.New("winapi: Vision OCR data provider creation failed")
	}
	defer cgDataProviderRelease(provider)

	cgImg := cgImageCreate(
		uintptr(w), uintptr(h),
		8, 32, uintptr(w*4),
		cs,
		uint32(kCGImageAlphaPremultipliedLast|kCGBitmapByteOrder32Big),
		provider, 0, true, 0,
	)
	if cgImg == 0 {
		return OCRResult{}, errors.New("winapi: Vision OCR CGImage creation failed")
	}
	defer cgImageRelease(cgImg)

	var (
		items  []ocrLineItem
		runErr error
	)

	withAutoreleasePool(func() {
		req := objc.ID(objc.GetClass("VNRecognizeTextRequest")).
			Send(sel("alloc")).
			Send(sel("init"))
		if req == 0 {
			runErr = ErrOCRNoLanguage
			return
		}
		defer req.Send(sel("release"))

		// VNRequestTextRecognitionLevelAccurate = 0, VNRequestTextRecognitionLevelFast = 1.
		req.Send(sel("setRecognitionLevel:"), uintptr(0))
		req.Send(sel("setUsesLanguageCorrection:"), uintptr(1))
		langs := nsArrayFromIDs(
			nsString("zh-Hans"),
			nsString("en-US"),
			nsString("zh-Hant"),
			nsString("ja-JP"),
		)
		req.Send(sel("setRecognitionLanguages:"), langs)

		emptyDict := objc.ID(objc.GetClass("NSDictionary")).Send(sel("dictionary"))
		handler := objc.ID(objc.GetClass("VNImageRequestHandler")).
			Send(sel("alloc")).
			Send(sel("initWithCGImage:options:"), cgImg, emptyDict)
		if handler == 0 {
			runErr = errors.New("winapi: VNImageRequestHandler init failed")
			return
		}
		defer handler.Send(sel("release"))

		var nsErr objc.ID
		ok := objcMsgPerformRequests(handler, sel("performRequests:error:"), nsArrayFromIDs(req), &nsErr)
		if !ok {
			if nsErr != 0 {
				msg := goStringFromNS(nsErr.Send(sel("localizedDescription")))
				if msg != "" {
					runErr = fmt.Errorf("Vision OCR: %s", msg)
					return
				}
			}
			runErr = errors.New("winapi: Vision OCR performRequests failed")
			return
		}

		results := nsArrayItems(req.Send(sel("results")))
		selTop := sel("topCandidates:")
		selStr := sel("string")
		selBBox := sel("boundingBox")
		selBoxForRange := sel("boundingBoxForRange:error:")

		for _, obs := range results {
			cands := nsArrayItems(obs.Send(selTop, uintptr(1)))
			if len(cands) == 0 {
				continue
			}
			cand := cands[0]
			rawStr := goStringFromNS(cand.Send(selStr))
			cleaned := CleanOCRLine(rawStr)
			if cleaned == "" {
				continue
			}
			lineRect := visionRectToPixels(objcMsgRect(obs, selBBox), w, h)
			if lineRect.Empty() {
				continue
			}
			words := extractVisionWords(cand, rawStr, lineRect, w, h, selBoxForRange, selBBox)
			items = append(items, ocrLineItem{
				text:  cleaned,
				rect:  lineRect,
				words: words,
			})
		}
	})

	if runErr != nil {
		return OCRResult{}, runErr
	}
	if len(items) == 0 {
		return OCRResult{}, nil
	}

	// Sort observations into natural reading order using strictly transitive comparators:
	// first sort by vertical center, cluster into visual rows, then sort each row left-to-right.
	sortOCRLineItems(items)

	lines := make([]string, 0, len(items))
	words := make([]OCRWord, 0, len(items)*4)
	for _, it := range items {
		lines = append(lines, it.text)
		words = append(words, it.words...)
	}
	return OCRResult{
		Text:  strings.Join(lines, "\n"),
		Lines: lines,
		Words: words,
	}, nil
}

type ocrLineItem struct {
	text  string
	rect  image.Rectangle
	words []OCRWord
}

func sortOCRLineItems(items []ocrLineItem) {
	if len(items) < 2 {
		return
	}
	midY := func(r image.Rectangle) int { return (r.Min.Y + r.Max.Y) / 2 }
	slices.SortFunc(items, func(a, b ocrLineItem) int {
		if c := cmp.Compare(midY(a.rect), midY(b.rect)); c != 0 {
			return c
		}
		if c := cmp.Compare(a.rect.Min.X, b.rect.Min.X); c != 0 {
			return c
		}
		return cmp.Compare(a.rect.Min.Y, b.rect.Min.Y)
	})

	rowStart := 0
	rowRefY := midY(items[0].rect)
	rowMinH := items[0].rect.Dy()
	flushRow := func(end int) {
		if end-rowStart > 1 {
			slices.SortFunc(items[rowStart:end], func(a, b ocrLineItem) int {
				if c := cmp.Compare(a.rect.Min.X, b.rect.Min.X); c != 0 {
					return c
				}
				return cmp.Compare(a.rect.Min.Y, b.rect.Min.Y)
			})
		}
	}
	for i := 1; i < len(items); i++ {
		y := midY(items[i].rect)
		h := items[i].rect.Dy()
		tol := max(6, min(rowMinH, h)/2)
		if absInt(y-rowRefY) <= tol {
			if h < rowMinH {
				rowMinH = h
			}
			continue
		}
		flushRow(i)
		rowStart = i
		rowRefY = y
		rowMinH = h
	}
	flushRow(len(items))
}

func visionRectToPixels(r cgRect, imgW, imgH int) image.Rectangle {
	if r.Size.Width <= 0 || r.Size.Height <= 0 || imgW <= 0 || imgH <= 0 {
		return image.Rectangle{}
	}
	x0 := ClampInt(int(math.Floor(r.Origin.X*float64(imgW))), 0, imgW)
	x1 := ClampInt(int(math.Ceil((r.Origin.X+r.Size.Width)*float64(imgW))), x0, imgW)
	// Vision uses normalized bottom-left origin; invert Y to top-left pixel coordinates.
	y0 := ClampInt(int(math.Floor((1.0-(r.Origin.Y+r.Size.Height))*float64(imgH))), 0, imgH)
	y1 := ClampInt(int(math.Ceil((1.0-r.Origin.Y)*float64(imgH))), y0, imgH)
	if x1 <= x0 || y1 <= y0 {
		return image.Rectangle{}
	}
	return image.Rect(x0, y0, x1, y1)
}

type utf16Token struct {
	text       string
	utf16Start int
	utf16Len   int
}

// splitVisionTokens breaks a recognized line into word-level tokens (whitespace-separated
// runs for Latin/numbers/identifiers, and individual CJK characters so in-place Live Text
// selection and click-to-redact work with character-level precision on Chinese/Japanese text).
func splitVisionTokens(s string) []utf16Token {
	var out []utf16Token
	utf16Pos := 0
	var cur strings.Builder
	curStart := 0
	curLen := 0

	flush := func() {
		if cur.Len() > 0 {
			out = append(out, utf16Token{text: cur.String(), utf16Start: curStart, utf16Len: curLen})
			cur.Reset()
			curLen = 0
		}
	}

	for _, r := range s {
		rLen := utf16.RuneLen(r)
		if rLen < 0 {
			rLen = 1
		}
		if unicode.IsSpace(r) {
			flush()
			utf16Pos += rLen
			continue
		}
		if IsCJKOrPunct(r) {
			flush()
			out = append(out, utf16Token{
				text:       string(r),
				utf16Start: utf16Pos,
				utf16Len:   rLen,
			})
			utf16Pos += rLen
			continue
		}
		if cur.Len() == 0 {
			curStart = utf16Pos
		}
		cur.WriteRune(r)
		curLen += rLen
		utf16Pos += rLen
	}
	flush()
	return out
}

func extractVisionWords(
	cand objc.ID,
	rawStr string,
	lineRect image.Rectangle,
	imgW, imgH int,
	selBoxForRange, selBBox objc.SEL,
) []OCRWord {
	tokens := splitVisionTokens(rawStr)
	if len(tokens) == 0 {
		return []OCRWord{{Text: CleanOCRLine(rawStr), Rect: lineRect}}
	}
	totalU16 := 0
	for _, r := range rawStr {
		n := utf16.RuneLen(r)
		if n < 0 {
			n = 1
		}
		totalU16 += n
	}
	if totalU16 <= 0 {
		totalU16 = 1
	}

	words := make([]OCRWord, 0, len(tokens))
	for _, tok := range tokens {
		var rect image.Rectangle
		var boxErr objc.ID
		if obs := objcMsgRangeErrID(cand, selBoxForRange, nsRange{
			Location: uintptr(tok.utf16Start),
			Length:   uintptr(tok.utf16Len),
		}, &boxErr); obs != 0 {
			rect = visionRectToPixels(objcMsgRect(obs, selBBox), imgW, imgH)
		}
		if rect.Empty() {
			// Proportional fallback inside lineRect so no recognized token is ever lost.
			f0 := float64(tok.utf16Start) / float64(totalU16)
			f1 := float64(tok.utf16Start+tok.utf16Len) / float64(totalU16)
			x0 := lineRect.Min.X + int(math.Floor(f0*float64(lineRect.Dx())))
			x1 := max(x0+1, lineRect.Min.X+int(math.Ceil(f1*float64(lineRect.Dx()))))
			rect = image.Rect(x0, lineRect.Min.Y, min(lineRect.Max.X, x1), lineRect.Max.Y)
		}
		words = append(words, OCRWord{Text: tok.text, Rect: rect})
	}
	return words
}
