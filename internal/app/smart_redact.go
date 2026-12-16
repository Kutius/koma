package app

import (
	"fmt"
	"image"
	"sync"

	"github.com/egoist/mygo/ui"

	"koma/internal/canvas"
	"koma/internal/ocr"
	"koma/internal/redact"
	"koma/internal/winapi"
)

func makeRedactAnnotation(
	rc, clipBounds image.Rectangle,
	padX, padY int,
	kind canvas.Tool,
	style canvas.MosaicStyle,
	blockSize, id int,
) (canvas.Annotation, bool) {
	kind = canvas.ToolPixelate
	rc = image.Rect(rc.Min.X-padX, rc.Min.Y-padY, rc.Max.X+padX, rc.Max.Y+padY)
	if !clipBounds.Empty() {
		rc = rc.Intersect(clipBounds)
	}
	if rc.Dx() < 4 || rc.Dy() < 4 {
		return canvas.Annotation{}, false
	}
	return canvas.Annotation{
		ID:          id,
		Kind:        kind,
		Start:       canvas.PointF{X: float32(rc.Min.X), Y: float32(rc.Min.Y)},
		End:         canvas.PointF{X: float32(rc.Max.X), Y: float32(rc.Max.Y)},
		BlockSize:   blockSize,
		MosaicStyle: style,
	}, true
}

// buildRedactionAnnotations detects sensitive regions inside words and converts
// them into standard, non-destructive Mosaic or Blur annotations shifted by (offsetX, offsetY).
// When srcImg is non-nil, each box is ink-tightened to crisp glyph bounds with clean padding.
func buildRedactionAnnotations(
	words []winapi.OCRWord,
	imgBounds image.Rectangle,
	srcImg *image.RGBA,
	offsetX, offsetY int,
	customKeywords []string,
	kind canvas.Tool,
	style canvas.MosaicStyle,
	blockSize int,
	nextID *int,
) []canvas.Annotation {
	findings := redact.Detect(words, imgBounds, customKeywords)
	if len(findings) == 0 {
		return nil
	}
	anns := make([]canvas.Annotation, 0, len(findings))
	for _, f := range findings {
		rc := f.Rect.Add(image.Pt(offsetX, offsetY))
		clip := rc
		padX, padY := 0, 0
		if srcImg != nil {
			rc = redact.TightenRectToInk(srcImg, rc)
			h := max(1, rc.Dy())
			padX, padY = max(3, h/6), max(2, h/8)
			clip = srcImg.Bounds()
		}
		ann, ok := makeRedactAnnotation(rc, clip, padX, padY, kind, style, blockSize, *nextID+1)
		if !ok {
			continue
		}
		*nextID++
		anns = append(anns, ann)
	}
	return anns
}

// makeWordRedactionAnnotation builds a tightly fitted Mosaic/Blur annotation
// around a single clicked OCR word (with comfortable glyph padding).
func makeWordRedactionAnnotation(
	word winapi.OCRWord,
	clipBounds image.Rectangle,
	kind canvas.Tool,
	style canvas.MosaicStyle,
	blockSize int,
	id int,
) (canvas.Annotation, bool) {
	h := max(1, word.Rect.Dy())
	return makeRedactAnnotation(word.Rect, clipBounds, max(4, h/5), max(2, h/8), kind, style, blockSize, id)
}

// hitRedactionAnnotation finds the top-most mosaic or blur annotation containing
// image pixel (px, py) with a tiny tolerance so clicking an existing redaction
// cleanly toggles it off without stealing clicks from adjacent words.
func hitRedactionAnnotation(anns []canvas.Annotation, px, py float32) int {
	const tol float32 = 2.0
	for i := len(anns) - 1; i >= 0; i-- {
		a := anns[i]
		if a.Kind != canvas.ToolPixelate {
			continue
		}
		minX, minY, maxX, maxY := a.Bounds()
		if px >= minX-tol && px <= maxX+tol && py >= minY-tol && py <= maxY+tol {
			return i
		}
	}
	return -1
}

// drawRedactionRemoveHint paints a subtle crimson outline and corner close badge
// over a hovered mosaic/blur block to signal one-click removal.
func drawRedactionRemoveHint(pt *ui.Painter, r ui.Rect) {
	if r.W < 2 || r.H < 2 {
		return
	}
	rad := min(float32(10), min(r.W, r.H)*0.28)
	if rad < 3 {
		rad = 3
	}
	pt.Fill(r, ui.Hex("#FF3B30").Alpha(0.14), rad)
	pt.StrokeDashed(r, ui.Hex("#FF453A").Alpha(0.85), rad, 1.4)

	const badge float32 = 14
	bx := r.X + r.W - badge*0.55
	by := r.Y - badge*0.45
	br := ui.Rect{X: bx, Y: by, W: badge, H: badge}
	pt.Shadow(br, badge/2, 0, 1, 4, 0, ui.RGBA(0, 0, 0, 0.30))
	pt.Fill(br, ui.Hex("#FF3B30"), badge/2)
	cx, cy := bx+badge*0.5, by+badge*0.5
	const arm float32 = 3.0
	pt.Line(cx-arm, cy-arm, cx+arm, cy+arm, 1.5, ui.Hex("#FFFFFF"))
	pt.Line(cx+arm, cy-arm, cx-arm, cy+arm, 1.5, ui.Hex("#FFFFFF"))
}

// drawWordRedactHint paints the hover preview box for one-click word or Alt+whole-line redaction.
func drawWordRedactHint(pt *ui.Painter, r ui.Rect, wholeLine bool) {
	if r.W < 2 || r.H < 2 {
		return
	}
	rad := max(float32(3), min(float32(8), min(r.W, r.H)*0.26))
	fill, stroke, w := ui.Hex("#2667F5").Alpha(0.16), ui.Hex("#5B95FF").Alpha(0.84), float32(1.25)
	if wholeLine {
		fill, stroke, w = ui.Hex("#5B95FF").Alpha(0.18), ui.Hex("#8CB4FF").Alpha(0.92), 1.4
	}
	pt.Fill(r, fill, rad)
	pt.StrokeDashed(r, stroke, rad, w)
}

type pendingRedactJob struct {
	gen         int
	selRect     image.Rectangle
	coordOffset image.Point
	res         winapi.OCRResult
	eng         ocr.Engine
	words       []winapi.OCRWord
	kind        canvas.Tool
	style       canvas.MosaicStyle
	blockSize   int
	errMsg      string
}

// smartRedactState coordinates offline OCR token caching and async sensitive-info
// redaction shared by both Companion Studio and the capture overlay.
type smartRedactState struct {
	redactMu      sync.Mutex
	redactBusy    bool
	redactGen     int
	pendingRedact *pendingRedactJob
	rawOCRWords   []winapi.OCRWord // unsplit OCR words in ocrSelRect-local coords for cache-hit parity
	ocrWords      []winapi.OCRWord
	ocrLines      []winapi.OCRWord
	ocrSelRect    image.Rectangle
	ocrOffset     image.Point
}

func (s *smartRedactState) clearSmartRedact() {
	s.redactMu.Lock()
	s.redactGen++
	s.redactBusy = false
	s.pendingRedact = nil
	s.redactMu.Unlock()
	s.rawOCRWords = nil
	s.ocrWords = nil
	s.ocrLines = nil
	s.ocrSelRect = image.Rectangle{}
	s.ocrOffset = image.Point{}
}

func (s *smartRedactState) isRedactBusy() bool {
	s.redactMu.Lock()
	defer s.redactMu.Unlock()
	return s.redactBusy
}

func (s *smartRedactState) cacheSmartRedactWords(srcImg *image.RGBA, words []winapi.OCRWord, selRect image.Rectangle) {
	s.cacheSmartRedactWordsWithOffset(srcImg, words, selRect, image.Point{})
}

func (s *smartRedactState) cacheSmartRedactWordsWithOffset(srcImg *image.RGBA, words []winapi.OCRWord, selRect image.Rectangle, coordOffset image.Point) {
	if srcImg == nil || len(words) == 0 {
		return
	}
	s.rawOCRWords = words
	shifted := words
	if selRect.Min != (image.Point{}) {
		shifted = make([]winapi.OCRWord, len(words))
		for i, w := range words {
			shifted[i] = winapi.OCRWord{Text: w.Text, Rect: w.Rect.Add(selRect.Min)}
		}
	}
	wOut, lOut := redact.BuildInteractiveTokens(shifted, srcImg)
	if coordOffset != (image.Point{}) {
		wOut = shiftOCRWords(wOut, coordOffset)
		lOut = shiftOCRWords(lOut, coordOffset)
	}
	s.ocrWords, s.ocrLines = wOut, lOut
	s.ocrSelRect = selRect
	s.ocrOffset = coordOffset
}

func (s *smartRedactState) applyWordsWithOffset(
	appRef *App,
	srcImg *image.RGBA,
	words []winapi.OCRWord,
	bounds image.Rectangle,
	offX, offY int,
	coordOffset image.Point,
	kind canvas.Tool,
	style canvas.MosaicStyle,
	blockSize int,
	annot *annotSession,
) int {
	if srcImg == nil {
		return 0
	}
	var customKWs []string
	if appRef != nil {
		customKWs = redact.ParseKeywords(appRef.RedactKeywords())
	}
	candidates := buildRedactionAnnotations(words, bounds, srcImg, offX, offY, customKWs, kind, style, blockSize, &annot.nextAnnID)
	if coordOffset != (image.Point{}) {
		dx, dy := float32(coordOffset.X), float32(coordOffset.Y)
		for i := range candidates {
			candidates[i].Translate(dx, dy)
		}
	}
	added := filterNonOverlappingRedactions(annot.annotations, candidates)
	if len(added) == 0 {
		return 0
	}
	annot.pushUndo()
	annot.annotations = append(annot.annotations, added...)
	annot.selectedIdx = -1
	annot.markDirty()
	return len(added)
}

func (s *smartRedactState) applyWords(
	appRef *App,
	srcImg *image.RGBA,
	words []winapi.OCRWord,
	bounds image.Rectangle,
	offX, offY int,
	kind canvas.Tool,
	style canvas.MosaicStyle,
	blockSize int,
	annot *annotSession,
) int {
	return s.applyWordsWithOffset(appRef, srcImg, words, bounds, offX, offY, image.Point{}, kind, style, blockSize, annot)
}

func (s *smartRedactState) applyAndCache(
	appRef *App,
	srcImg *image.RGBA,
	words []winapi.OCRWord,
	selRect image.Rectangle,
	kind canvas.Tool,
	style canvas.MosaicStyle,
	blockSize int,
	annot *annotSession,
) int {
	return s.applyAndCacheWithOffset(appRef, srcImg, words, selRect, image.Point{}, kind, style, blockSize, annot)
}

func (s *smartRedactState) applyAndCacheWithOffset(
	appRef *App,
	srcImg *image.RGBA,
	words []winapi.OCRWord,
	selRect image.Rectangle,
	coordOffset image.Point,
	kind canvas.Tool,
	style canvas.MosaicStyle,
	blockSize int,
	annot *annotSession,
) int {
	if srcImg == nil {
		return 0
	}
	s.cacheSmartRedactWordsWithOffset(srcImg, words, selRect, coordOffset)
	localBounds := image.Rect(0, 0, selRect.Dx(), selRect.Dy())
	return s.applyWordsWithOffset(appRef, srcImg, words, localBounds, selRect.Min.X, selRect.Min.Y, coordOffset, kind, style, blockSize, annot)
}

func (s *smartRedactState) drainSmartRedact(
	appRef *App,
	srcImg *image.RGBA,
	annot *annotSession,
	live *liveTextState,
	emptyNotice string,
	foundFmt string,
) (string, bool) {
	s.redactMu.Lock()
	out := s.pendingRedact
	gen := s.redactGen
	s.pendingRedact = nil
	s.redactMu.Unlock()
	if out == nil || out.gen != gen {
		return "", false
	}
	if out.errMsg != "" {
		return out.errMsg, true
	}
	if srcImg != nil {
		live.CacheResultWithOffset(out.res, out.eng, out.selRect, out.coordOffset)
	}
	if n := s.applyAndCacheWithOffset(appRef, srcImg, out.words, out.selRect, out.coordOffset, out.kind, out.style, out.blockSize, annot); n > 0 {
		return fmt.Sprintf(foundFmt, n), true
	}
	return emptyNotice, true
}

func (s *smartRedactState) startSmartRedact(
	appRef *App,
	srcImg *image.RGBA,
	selRect image.Rectangle,
	kind canvas.Tool,
	style canvas.MosaicStyle,
	blockSize int,
	annot *annotSession,
	foundFmt, emptyCachedNotice string,
	notify func(),
) (string, bool) {
	return s.startSmartRedactWithOffset(appRef, srcImg, selRect, image.Point{}, kind, style, blockSize, annot, foundFmt, emptyCachedNotice, notify)
}

func (s *smartRedactState) startSmartRedactWithOffset(
	appRef *App,
	srcImg *image.RGBA,
	selRect image.Rectangle,
	coordOffset image.Point,
	kind canvas.Tool,
	style canvas.MosaicStyle,
	blockSize int,
	annot *annotSession,
	foundFmt, emptyCachedNotice string,
	notify func(),
) (string, bool) {
	if srcImg == nil || selRect.Dx() < 8 || selRect.Dy() < 8 {
		return "", false
	}
	if (len(s.rawOCRWords) > 0 || len(s.ocrWords) > 0) && s.ocrSelRect == selRect && s.ocrOffset == coordOffset {
		words := s.rawOCRWords
		bounds := image.Rect(0, 0, selRect.Dx(), selRect.Dy())
		offX, offY := selRect.Min.X, selRect.Min.Y
		extraOff := coordOffset
		if len(words) == 0 {
			words, bounds, offX, offY, extraOff = s.ocrWords, srcImg.Bounds(), 0, 0, image.Point{}
		}
		if n := s.applyWordsWithOffset(appRef, srcImg, words, bounds, offX, offY, extraOff, kind, style, blockSize, annot); n > 0 {
			return fmt.Sprintf(foundFmt, n), true
		}
		return emptyCachedNotice, true
	}

	s.redactMu.Lock()
	if s.redactBusy {
		s.redactMu.Unlock()
		return "", false
	}
	s.redactBusy = true
	s.redactGen++
	gen := s.redactGen
	s.redactMu.Unlock()

	target := srcImg
	if selRect != srcImg.Bounds() {
		target = winapi.CropRGBA(srcImg, selRect)
	}
	go func() {
		out := pendingRedactJob{gen: gen, selRect: selRect, coordOffset: coordOffset, kind: kind, style: style, blockSize: blockSize}
		if appRef == nil {
			out.errMsg = "离线识别不可用"
		} else if res, usedEng, err := appRef.RecognizeOCR(target); err != nil {
			out.errMsg = "识别失败：" + err.Error()
		} else {
			out.res, out.eng, out.words = res, usedEng, res.Words
		}
		s.redactMu.Lock()
		if s.redactGen == gen {
			s.redactBusy = false
			s.pendingRedact = &out
		}
		s.redactMu.Unlock()
		if notify != nil {
			notify()
		}
	}()
	return "", false
}

func filterNonOverlappingRedactions(existing, candidates []canvas.Annotation) []canvas.Annotation {
	if len(candidates) == 0 {
		return nil
	}
	out := make([]canvas.Annotation, 0, len(candidates))
	for _, cand := range candidates {
		cMinX, cMinY, cMaxX, cMaxY := cand.Bounds()
		cr := image.Rect(int(cMinX), int(cMinY), int(cMaxX), int(cMaxY))
		cArea := cr.Dx() * cr.Dy()
		if cArea <= 0 {
			continue
		}
		dup := false
		for _, ex := range existing {
			if ex.Kind != canvas.ToolPixelate {
				continue
			}
			eMinX, eMinY, eMaxX, eMaxY := ex.Bounds()
			er := image.Rect(int(eMinX), int(eMinY), int(eMaxX), int(eMaxY))
			inter := cr.Intersect(er)
			if !inter.Empty() && float64(inter.Dx()*inter.Dy())/float64(cArea) >= 0.72 {
				dup = true
				break
			}
		}
		if !dup {
			out = append(out, cand)
		}
	}
	return out
}
