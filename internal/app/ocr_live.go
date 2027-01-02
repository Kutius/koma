package app

import (
	"cmp"
	"fmt"
	"image"
	"math"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"koma/internal/glasswork"
	"koma/internal/icons"
	"koma/internal/ocr"
	"koma/internal/redact"
	"koma/internal/translate"
	"koma/internal/winapi"
)

const (
	liveOCRRevealDuration = 280 * time.Millisecond
	liveOCRScanPeriod     = 1450 * time.Millisecond
)

// liveTextLine is one visual reading line reconstructed from OCRWord boxes while
// preserving all punctuation, spaces, and exact characters for crisp copy fidelity.
type liveTextLine struct {
	Text        string
	Runes       []rune
	RuneBoxes   []ocr.RuneBox
	Bounds      image.Rectangle   // ink-tightened line bounds in target image pixel space
	VisualRects []image.Rectangle // contiguous highlight segments (avoids bridging wide column gutters)
	WordSpans   [][2]int          // semantic click-word rune spans [start, end)
}

// liveTextPos identifies a character boundary (Line, Rune) in reading order.
type liveTextPos struct {
	Line int
	Rune int
}

func cmpLivePos(a, b liveTextPos) int {
	if c := cmp.Compare(a.Line, b.Line); c != 0 {
		return c
	}
	return cmp.Compare(a.Rune, b.Rune)
}

func orderedRange(a, b liveTextPos) (liveTextRange, bool) {
	if cmpLivePos(a, b) > 0 {
		a, b = b, a
	}
	return liveTextRange{Start: a, End: b}, cmpLivePos(a, b) < 0
}

// liveTextRange represents a half-open [Start, End) reading-order selection range.
type liveTextRange struct {
	Start liveTextPos
	End   liveTextPos
}

type pendingLiveOCRJob struct {
	gen         int
	region      image.Rectangle
	coordOffset image.Point
	res         winapi.OCRResult
	eng         ocr.Engine
	errMsg      string
}

// liveTextState manages Apple Live Text–style in-place OCR lifecycle, async job
// coordination, result caching (shared with Smart Redact), optical scanning &
// reveal rendering, and click/double-click/drag/multi text selection.
type liveTextState struct {
	Active       bool
	Loading      bool
	Engine       ocr.Engine
	ErrMsg       string
	FallbackText string // used only if engine returned text without word boxes

	Lines      []liveTextLine
	TotalRunes int
	DarkBg     bool

	ScanStart   time.Time
	RevealStart time.Time

	Ranges      []liveTextRange
	Anchor      liveTextPos
	HasAnchor   bool
	Dragging    bool
	DragMoved   bool
	DragStartPx [2]float32
	DragRange   liveTextRange
	HasDragRng  bool

	HoverValid bool
	HoverLine  int
	HoverSpan  [2]int

	// Reusable per-frame scratch buffers to keep Draw() allocation-free
	dragRangeBuf    [1]liveTextRange
	selRectsScratch []image.Rectangle

	// Integrated non-destructive AI Translation Lens & inline micro-selection translate
	tx translateState

	// Selection/document-scoped raw OCR cache & async worker state
	mu         sync.Mutex
	gen        int
	pending    *pendingLiveOCRJob
	cachedRes    winapi.OCRResult
	cachedEng    ocr.Engine
	cachedRect   image.Rectangle
	cachedOffset image.Point
}

// Reset clears both UI state and cached OCR results, cancelling any in-flight job.
func (s *liveTextState) Reset() {
	s.mu.Lock()
	s.gen++
	s.pending = nil
	s.mu.Unlock()

	s.Active = false
	s.Loading = false
	s.Engine = ""
	s.ErrMsg = ""
	s.FallbackText = ""
	s.Lines = nil
	s.TotalRunes = 0
	s.DarkBg = false
	s.ScanStart = time.Time{}
	s.RevealStart = time.Time{}
	s.ClearSelection()
	s.ClearHover()
	s.tx.Reset()
	s.selRectsScratch = nil
	s.cachedRes = winapi.OCRResult{}
	s.cachedEng = ""
	s.cachedRect = image.Rectangle{}
	s.cachedOffset = image.Point{}
}

// Exit leaves Live Text OCR mode while retaining the cached OCR result so
// re-entering OCR or running Smart Redact on the same region stays instant.
func (s *liveTextState) Exit() {
	if !s.Active {
		return
	}
	s.mu.Lock()
	s.gen++
	s.pending = nil
	s.mu.Unlock()

	s.Active = false
	s.Loading = false
	s.ClearSelection()
	s.ClearHover()
	s.tx.Exit()
}

// CacheResult stores a raw OCR result (e.g. produced by Smart Redact) so
// entering Live Text OCR on the same region reuses it immediately.
func (s *liveTextState) CacheResult(res winapi.OCRResult, eng ocr.Engine, region image.Rectangle) {
	s.CacheResultWithOffset(res, eng, region, image.Point{})
}

func (s *liveTextState) CacheResultWithOffset(res winapi.OCRResult, eng ocr.Engine, region image.Rectangle, coordOffset image.Point) {
	if len(res.Words) == 0 && strings.TrimSpace(res.Text) == "" {
		return
	}
	s.cachedRes = res
	s.cachedEng = eng
	s.cachedRect = region
	s.cachedOffset = coordOffset
}

// StartAsync enters Live Text OCR mode for region inside srcImg. It serves
// directly from cache when region & engine match (unless force is true) and
// reports cacheHit=true; otherwise it launches an async offline OCR worker and
// calls notify on completion.
func (s *liveTextState) StartAsync(
	appRef *App,
	srcImg *image.RGBA,
	region image.Rectangle,
	eng ocr.Engine,
	force bool,
	notify func(),
) (cacheHit bool) {
	return s.StartAsyncWithOffset(appRef, srcImg, region, image.Point{}, eng, force, notify)
}

func (s *liveTextState) StartAsyncWithOffset(
	appRef *App,
	srcImg *image.RGBA,
	region image.Rectangle,
	coordOffset image.Point,
	eng ocr.Engine,
	force bool,
	notify func(),
) (cacheHit bool) {
	if srcImg == nil || region.Dx() < 6 || region.Dy() < 6 {
		return false
	}
	if eng == "" && appRef != nil {
		eng = appRef.OCREngine()
	}
	if eng == ocr.EnginePPOCRv6 && (appRef == nil || !appRef.PPOCRInstalled()) {
		eng = ocr.EngineSystem
	}

	if !force && s.cachedRect == region && s.cachedOffset == coordOffset && s.cachedEng == eng &&
		(len(s.cachedRes.Words) > 0 || strings.TrimSpace(s.cachedRes.Text) != "") {
		s.SetResultWithOffset(s.cachedRes, eng, region.Min, coordOffset, srcImg, region)
		return true
	}

	darkBg := false
	if samp, ok := glasswork.SampleRegion(srcImg, region); ok {
		darkBg = samp.Luminance < 0.45
	}
	s.BeginLoading(eng, darkBg)

	s.mu.Lock()
	s.gen++
	gen := s.gen
	s.pending = nil
	s.mu.Unlock()

	var target *image.RGBA
	if region == srcImg.Bounds() {
		target = srcImg
	} else {
		target = winapi.CropRGBA(srcImg, region)
	}

	go func() {
		out := pendingLiveOCRJob{gen: gen, region: region, coordOffset: coordOffset, eng: eng}
		if appRef == nil {
			out.errMsg = "离线识别不可用"
		} else {
			res, usedEng, err := appRef.RecognizeOCRWithEngine(target, eng)
			out.eng = usedEng
			if err != nil {
				out.errMsg = err.Error()
			} else {
				out.res = res
			}
		}
		s.mu.Lock()
		if s.gen == gen {
			s.pending = &out
		}
		s.mu.Unlock()
		if notify != nil {
			notify()
		}
	}()
	return false
}

// Drain applies a finished background OCR job on the UI thread and reports
// whether a completed job was applied. When a result arrives, onResult (if
// non-nil) receives the raw OCRResult & region so the caller can warm Smart
// Redact's interactive token cache at the same time.
func (s *liveTextState) Drain(srcImg *image.RGBA, onResult func(res winapi.OCRResult, region image.Rectangle)) bool {
	return s.DrainWithOffset(srcImg, func(res winapi.OCRResult, region image.Rectangle, _ image.Point) {
		if onResult != nil {
			onResult(res, region)
		}
	})
}

func (s *liveTextState) DrainWithOffset(srcImg *image.RGBA, onResult func(res winapi.OCRResult, region image.Rectangle, coordOffset image.Point)) bool {
	if !s.Active {
		return false
	}
	s.mu.Lock()
	out := s.pending
	gen := s.gen
	s.pending = nil
	s.mu.Unlock()
	if out == nil || out.gen != gen || !s.Active {
		return false
	}
	if out.errMsg != "" {
		s.SetError(out.eng, out.errMsg)
		return true
	}
	s.CacheResultWithOffset(out.res, out.eng, out.region, out.coordOffset)
	if onResult != nil {
		onResult(out.res, out.region, out.coordOffset)
	}
	s.SetResultWithOffset(out.res, out.eng, out.region.Min, out.coordOffset, srcImg, out.region)
	return true
}

func (s *liveTextState) BeginLoading(eng ocr.Engine, darkBg bool) {
	s.Active = true
	s.Loading = true
	s.Engine = eng
	s.ErrMsg = ""
	s.FallbackText = ""
	s.Lines = nil
	s.TotalRunes = 0
	s.DarkBg = darkBg
	s.ScanStart = time.Now()
	s.RevealStart = time.Time{}
	s.ClearSelection()
	s.ClearHover()
}

func (s *liveTextState) SetError(eng ocr.Engine, msg string) {
	s.Loading = false
	s.Engine = eng
	s.ErrMsg = msg
	s.FallbackText = ""
	s.Lines = nil
	s.TotalRunes = 0
	s.ClearSelection()
	s.ClearHover()
}

// SetResult populates reading lines from raw OCRResult, shifted by offset into
// target image coordinates (monitor pixels for overlay, document pixels for Studio).
func (s *liveTextState) SetResult(res winapi.OCRResult, eng ocr.Engine, offset image.Point, srcImg *image.RGBA, region image.Rectangle) {
	s.SetResultWithOffset(res, eng, offset, image.Point{}, srcImg, region)
}

func (s *liveTextState) SetResultWithOffset(res winapi.OCRResult, eng ocr.Engine, srcOffset, coordOffset image.Point, srcImg *image.RGBA, region image.Rectangle) {
	s.Active = true
	s.Loading = false
	s.Engine = eng
	s.ErrMsg = ""
	s.FallbackText = ""
	s.ClearSelection()
	s.ClearHover()

	if srcImg != nil && !region.Empty() {
		if samp, ok := glasswork.SampleRegion(srcImg, region); ok {
			s.DarkBg = samp.Luminance < 0.45
		}
	}

	s.Lines = buildLiveTextLinesWithOffset(res.Words, srcOffset, coordOffset, srcImg)
	total := 0
	for _, ln := range s.Lines {
		total += len(ln.Runes)
	}
	s.TotalRunes = total

	if len(s.Lines) == 0 {
		trimmed := strings.TrimSpace(res.Text)
		if trimmed != "" {
			s.FallbackText = trimmed
			s.TotalRunes = len([]rune(trimmed))
		} else {
			s.ErrMsg = "未识别到文字"
		}
	}
	s.RevealStart = time.Now()
}

func (s *liveTextState) HasText() bool {
	return len(s.Lines) > 0 || strings.TrimSpace(s.FallbackText) != ""
}

func (s *liveTextState) LineCount() int {
	if len(s.Lines) > 0 {
		return len(s.Lines)
	}
	if strings.TrimSpace(s.FallbackText) != "" {
		return len(strings.Split(s.FallbackText, "\n"))
	}
	return 0
}

func (s *liveTextState) ClearSelection() {
	s.Ranges = nil
	s.HasAnchor = false
	s.Dragging = false
	s.DragMoved = false
	s.HasDragRng = false
	if s.tx.MicroActive {
		s.tx.ResetMicro()
	}
}

func (s *liveTextState) ClearHover() {
	s.HoverValid = false
	s.HoverLine = -1
	s.HoverSpan = [2]int{}
}

func (s *liveTextState) HasSelection() bool {
	return len(s.Ranges) > 0 || (s.HasDragRng && cmpLivePos(s.DragRange.Start, s.DragRange.End) < 0)
}

func (s *liveTextState) SelectAll() {
	if len(s.Lines) == 0 {
		return
	}
	last := len(s.Lines) - 1
	s.Ranges = []liveTextRange{{
		Start: liveTextPos{Line: 0, Rune: 0},
		End:   liveTextPos{Line: last, Rune: len(s.Lines[last].Runes)},
	}}
	s.Anchor = liveTextPos{Line: 0, Rune: 0}
	s.HasAnchor = true
	s.Dragging = false
	s.HasDragRng = false
}

func (s *liveTextState) IsAllSelected() bool {
	if len(s.Lines) == 0 || len(s.Ranges) != 1 {
		return false
	}
	last := len(s.Lines) - 1
	r := s.Ranges[0]
	return r.Start == (liveTextPos{Line: 0, Rune: 0}) &&
		r.End == (liveTextPos{Line: last, Rune: len(s.Lines[last].Runes)})
}

func (s *liveTextState) effectiveRanges() []liveTextRange {
	if s.HasDragRng && cmpLivePos(s.DragRange.Start, s.DragRange.End) < 0 {
		s.dragRangeBuf[0] = s.DragRange
		return s.dragRangeBuf[:]
	}
	return s.Ranges
}

// AllText returns the complete recognized text in reading order.
func (s *liveTextState) AllText() string {
	if len(s.Lines) == 0 {
		return s.FallbackText
	}
	out := make([]string, 0, len(s.Lines))
	for _, ln := range s.Lines {
		if t := strings.TrimSpace(ln.Text); t != "" {
			out = append(out, t)
		}
	}
	return strings.Join(out, "\n")
}

func (s *liveTextState) forEachSelectedLineSpan(fn func(rangeIdx, lineIdx, r0, r1 int, rg liveTextRange)) {
	ranges := s.effectiveRanges()
	if len(ranges) == 0 || len(s.Lines) == 0 {
		return
	}
	for ri, rg := range ranges {
		if cmpLivePos(rg.Start, rg.End) >= 0 {
			continue
		}
		for li := rg.Start.Line; li <= rg.End.Line && li < len(s.Lines); li++ {
			n := len(s.Lines[li].Runes)
			r0, r1 := 0, n
			if li == rg.Start.Line {
				r0 = winapi.ClampInt(rg.Start.Rune, 0, n)
			}
			if li == rg.End.Line {
				r1 = winapi.ClampInt(rg.End.Rune, 0, n)
			}
			fn(ri, li, r0, r1, rg)
		}
	}
}

// SelectedText returns the currently selected text in reading order (or "" if none).
func (s *liveTextState) SelectedText() string {
	var sb strings.Builder
	prevRange, prevEndLine := -1, -1
	s.forEachSelectedLineSpan(func(ri, li, r0, r1 int, rg liveTextRange) {
		if ri != prevRange {
			if prevRange >= 0 && sb.Len() > 0 {
				if rg.Start.Line > prevEndLine {
					sb.WriteByte('\n')
				} else {
					sb.WriteByte(' ')
				}
			}
			prevRange = ri
			prevEndLine = rg.End.Line
		} else {
			sb.WriteByte('\n')
		}
		if r1 > r0 {
			sb.WriteString(string(s.Lines[li].Runes[r0:r1]))
		}
	})
	return strings.TrimSpace(sb.String())
}

// TextForCopy returns SelectedText when a selection exists, otherwise AllText.
func (s *liveTextState) TextForCopy() (text string, fromSelection bool) {
	if sel := s.SelectedText(); sel != "" {
		return sel, true
	}
	return s.AllText(), false
}

func (s *liveTextState) SelectedRuneCount() int {
	return len([]rune(s.SelectedText()))
}

// SelectionBoundsPx returns the union pixel bounding box of all active selections.
func (s *liveTextState) SelectionBoundsPx() (image.Rectangle, bool) {
	rects := s.selectionPixelRects()
	if len(rects) == 0 {
		return image.Rectangle{}, false
	}
	u := rects[0]
	for _, rc := range rects[1:] {
		u = u.Union(rc)
	}
	return u, !u.Empty()
}

func (s *liveTextState) selectionPixelRects() []image.Rectangle {
	out := s.selRectsScratch[:0]
	s.forEachSelectedLineSpan(func(_, li, r0, r1 int, _ liveTextRange) {
		if rc, ok := s.Lines[li].spanRect(r0, r1); ok {
			out = append(out, rc)
		}
	})
	s.selRectsScratch = out
	if len(out) == 0 {
		return nil
	}
	return out
}

func (ln liveTextLine) spanRect(r0, r1 int) (image.Rectangle, bool) {
	rc, ok := ocr.UnionRuneBoxes(ln.RuneBoxes, r0, r1, image.Rectangle{})
	if !ok {
		return image.Rectangle{}, false
	}
	rc.Min.Y, rc.Max.Y = ln.Bounds.Min.Y, ln.Bounds.Max.Y
	if rc.Empty() {
		return image.Rectangle{}, false
	}
	return rc, true
}

func (s *liveTextState) hitWordAt(px, py float32) (lineIdx int, span [2]int, ok bool) {
	const tolX float32 = 5.0
	const tolY float32 = 4.0
	bestLine := -1
	bestSpan := [2]int{}
	bestDist := float32(math.MaxFloat32)

	for li, ln := range s.Lines {
		if px < float32(ln.Bounds.Min.X)-tolX || px > float32(ln.Bounds.Max.X)+tolX ||
			py < float32(ln.Bounds.Min.Y)-tolY || py > float32(ln.Bounds.Max.Y)+tolY {
			continue
		}
		cy := float32(ln.Bounds.Min.Y+ln.Bounds.Max.Y) * 0.5
		dy := float32(math.Abs(float64(py - cy)))
		for _, sp := range ln.WordSpans {
			rc, valid := ln.spanRect(sp[0], sp[1])
			if !valid {
				continue
			}
			if px >= float32(rc.Min.X)-tolX && px <= float32(rc.Max.X)+tolX {
				cx := float32(rc.Min.X+rc.Max.X) * 0.5
				d := dy*3.0 + float32(math.Abs(float64(px-cx)))*0.15
				if d < bestDist {
					bestDist = d
					bestLine = li
					bestSpan = sp
				}
			}
		}
		if bestLine < 0 && len(ln.Runes) > 0 && dy < bestDist {
			ri := ln.nearestRuneIndex(px)
			bestDist = dy
			bestLine = li
			bestSpan = [2]int{ri, min(len(ln.Runes), ri+1)}
		}
	}
	if bestLine < 0 {
		return -1, [2]int{}, false
	}
	return bestLine, bestSpan, true
}

func (s *liveTextState) nearestBoundaryAt(px, py float32) (liveTextPos, bool) {
	if len(s.Lines) == 0 {
		return liveTextPos{}, false
	}
	bestLine := 0
	bestScore := float32(math.MaxFloat32)
	for li, ln := range s.Lines {
		var dy float32
		if py < float32(ln.Bounds.Min.Y) {
			dy = float32(ln.Bounds.Min.Y) - py
		} else if py > float32(ln.Bounds.Max.Y) {
			dy = py - float32(ln.Bounds.Max.Y)
		}
		var dx float32
		if px < float32(ln.Bounds.Min.X) {
			dx = float32(ln.Bounds.Min.X) - px
		} else if px > float32(ln.Bounds.Max.X) {
			dx = px - float32(ln.Bounds.Max.X)
		}
		score := dy*6.0 + dx
		if score < bestScore {
			bestScore = score
			bestLine = li
		}
	}

	ln := s.Lines[bestLine]
	if len(ln.RuneBoxes) == 0 {
		return liveTextPos{Line: bestLine, Rune: 0}, true
	}
	fx := float64(px)
	if fx <= ln.RuneBoxes[0].X0 {
		return liveTextPos{Line: bestLine, Rune: 0}, true
	}
	last := len(ln.RuneBoxes) - 1
	if fx >= ln.RuneBoxes[last].X1 {
		return liveTextPos{Line: bestLine, Rune: len(ln.Runes)}, true
	}
	for i, b := range ln.RuneBoxes {
		mid := (b.X0 + b.X1) * 0.5
		if fx < mid {
			return liveTextPos{Line: bestLine, Rune: i}, true
		}
		if fx <= b.X1 {
			return liveTextPos{Line: bestLine, Rune: i + 1}, true
		}
	}
	return liveTextPos{Line: bestLine, Rune: len(ln.Runes)}, true
}

func (ln liveTextLine) nearestRuneIndex(px float32) int {
	if len(ln.RuneBoxes) == 0 {
		return 0
	}
	best := 0
	bestD := math.MaxFloat64
	fx := float64(px)
	for i, b := range ln.RuneBoxes {
		d := math.Abs(fx - (b.X0+b.X1)*0.5)
		if d < bestD {
			bestD = d
			best = i
		}
	}
	return best
}

// UpdateHover updates the hovered word/token under image pixel (px, py).
func (s *liveTextState) UpdateHover(px, py float32) bool {
	if !s.Active || s.Loading || len(s.Lines) == 0 {
		s.ClearHover()
		return false
	}
	if s.tx.Active {
		s.ClearHover()
		if !s.tx.lensHoverActive {
			s.tx.HoveredBlock = s.tx.BlockIndexAtPixel(px, py)
		}
		return s.tx.HoveredBlock >= 0
	}
	li, sp, ok := s.hitWordAt(px, py)
	if !ok {
		s.ClearHover()
		return false
	}
	s.HoverValid = true
	s.HoverLine = li
	s.HoverSpan = sp
	return true
}

// PointerDown handles left mouse press in Live Text mode.
func (s *liveTextState) PointerDown(px, py float32, clicks int, mods ui.Modifiers) bool {
	if !s.Active || s.Loading || len(s.Lines) == 0 {
		return false
	}
	if s.tx.Active {
		if idx := s.tx.BlockIndexAtPixel(px, py); idx >= 0 {
			s.tx.HoveredBlock = idx
			if s.tx.InPlace {
				s.tx.PendingCopyBlock = idx
			} else {
				s.tx.JumpToBlock = idx
			}
			return true
		}
		return false
	}
	if clicks >= 3 {
		s.SelectAll()
		return true
	}
	if clicks == 2 {
		if li, _, ok := s.hitWordAt(px, py); ok {
			ln := s.Lines[li]
			rg := liveTextRange{
				Start: liveTextPos{Line: li, Rune: 0},
				End:   liveTextPos{Line: li, Rune: len(ln.Runes)},
			}
			if hasPrimaryMod(mods) {
				s.toggleRange(rg)
			} else {
				s.Ranges = []liveTextRange{rg}
			}
			s.Anchor = rg.Start
			s.HasAnchor = true
			s.Dragging = false
			s.HasDragRng = false
			return true
		}
	}
	if mods&ui.Shift != 0 && s.HasAnchor {
		if pos, ok := s.nearestBoundaryAt(px, py); ok {
			if li, sp, hit := s.hitWordAt(px, py); hit {
				if cmpLivePos(liveTextPos{Line: li, Rune: sp[1]}, s.Anchor) >= 0 {
					pos = liveTextPos{Line: li, Rune: sp[1]}
				} else {
					pos = liveTextPos{Line: li, Rune: sp[0]}
				}
			}
			if rg, ok := orderedRange(s.Anchor, pos); ok {
				s.Ranges = []liveTextRange{rg}
			}
			s.Dragging = false
			s.HasDragRng = false
			return true
		}
	}
	anchor, ok := s.nearestBoundaryAt(px, py)
	if !ok {
		return false
	}
	s.Dragging = true
	s.DragMoved = false
	s.DragStartPx = [2]float32{px, py}
	s.Anchor = anchor
	s.HasAnchor = true
	s.HasDragRng = false
	return true
}

// PointerMove updates character-granular range selection while dragging.
func (s *liveTextState) PointerMove(px, py float32) bool {
	if !s.Dragging {
		s.UpdateHover(px, py)
		return false
	}
	if !s.DragMoved {
		if float32(math.Hypot(float64(px-s.DragStartPx[0]), float64(py-s.DragStartPx[1]))) < 4.0 {
			return true
		}
		s.DragMoved = true
	}
	cur, ok := s.nearestBoundaryAt(px, py)
	if !ok {
		return true
	}
	s.DragRange, s.HasDragRng = orderedRange(s.Anchor, cur)
	return true
}

// PointerUp finalizes either a drag range or a smart single-click token selection.
func (s *liveTextState) PointerUp(px, py float32, mods ui.Modifiers, canceled bool) bool {
	if !s.Dragging {
		return false
	}
	moved := s.DragMoved
	dragRng := s.DragRange
	hasDrag := s.HasDragRng
	s.Dragging = false
	s.DragMoved = false
	s.HasDragRng = false

	if canceled {
		return true
	}
	if moved {
		if hasDrag && cmpLivePos(dragRng.Start, dragRng.End) < 0 {
			if hasPrimaryMod(mods) {
				s.mergeAddRange(dragRng)
			} else {
				s.Ranges = []liveTextRange{dragRng}
			}
		} else {
			s.Ranges = nil
		}
		return true
	}

	li, sp, ok := s.hitWordAt(px, py)
	if !ok {
		if !hasPrimaryMod(mods) {
			s.ClearSelection()
		}
		return true
	}
	rg := liveTextRange{
		Start: liveTextPos{Line: li, Rune: sp[0]},
		End:   liveTextPos{Line: li, Rune: sp[1]},
	}
	s.Anchor = rg.Start
	s.HasAnchor = true
	if hasPrimaryMod(mods) {
		s.toggleRange(rg)
	} else {
		s.Ranges = []liveTextRange{rg}
	}
	return true
}

func (s *liveTextState) toggleRange(target liveTextRange) {
	for i, rg := range s.Ranges {
		if rg == target {
			s.Ranges = append(s.Ranges[:i], s.Ranges[i+1:]...)
			return
		}
	}
	s.mergeAddRange(target)
}

func (s *liveTextState) mergeAddRange(add liveTextRange) {
	if cmpLivePos(add.Start, add.End) >= 0 {
		return
	}
	s.Ranges = append(s.Ranges, add)
	sort.Slice(s.Ranges, func(i, j int) bool {
		if c := cmpLivePos(s.Ranges[i].Start, s.Ranges[j].Start); c != 0 {
			return c < 0
		}
		return cmpLivePos(s.Ranges[i].End, s.Ranges[j].End) < 0
	})
	merged := s.Ranges[:0]
	for _, rg := range s.Ranges {
		if len(merged) == 0 {
			merged = append(merged, rg)
			continue
		}
		last := &merged[len(merged)-1]
		if cmpLivePos(rg.Start, last.End) <= 0 {
			if cmpLivePos(rg.End, last.End) > 0 {
				last.End = rg.End
			}
		} else {
			merged = append(merged, rg)
		}
	}
	s.Ranges = merged
}

// Draw paints Apple-style ambient optical scanning while loading, a silky
// top-to-bottom reveal shimmer, and clean borderless highlights over recognized,
// hovered, and selected text regions.
func (s *liveTextState) Draw(pt *ui.Painter, regionDip ui.Rect, ox, oy, sx, sy float32, reduceMotion bool) {
	if !s.Active {
		return
	}

	if s.Loading {
		s.drawScanningAura(pt, regionDip, reduceMotion)
		return
	}
	if len(s.Lines) == 0 {
		return
	}

	revealElapsed := time.Since(s.RevealStart)
	animatingReveal := !reduceMotion && !s.RevealStart.IsZero() && revealElapsed < liveOCRRevealDuration

	toDip := func(rc image.Rectangle, padX, padY float32) ui.Rect {
		return ui.Rect{
			X: ox + float32(rc.Min.X)*sx - padX,
			Y: oy + float32(rc.Min.Y)*sy - padY,
			W: float32(rc.Dx())*sx + padX*2,
			H: float32(rc.Dy())*sy + padY*2,
		}
	}

	// When Translation is active:
	// - InPlace mode: WeChat-style simple background-covered translated text over original blocks.
	// - Lens mode: non-destructive whisper-clean optical spotlight coupled with side Lens.
	if s.tx.Active && len(s.tx.Blocks) > 0 {
		if s.tx.InPlace {
			s.drawInPlaceTranslations(pt, regionDip, ox, oy, sx, sy, reduceMotion)
			return
		}
		hovIdx := s.tx.HoveredBlock
		idleFill := ui.Hex("#1E62F0").Alpha(0.08)
		spotFill := ui.Hex("#1E62F0").Alpha(0.22)
		spotRim := ui.Hex("#1A56DB").Alpha(0.92)
		spotOuter := ui.RGBA(255, 255, 255, 0.65)
		if s.DarkBg {
			idleFill = ui.Hex("#DBEAFE").Alpha(0.09)
			spotFill = ui.Hex("#2667F5").Alpha(0.28)
			spotRim = ui.Hex("#7FB0FF").Alpha(0.95)
			spotOuter = ui.RGBA(0, 0, 0, 0.36)
		}
		for bi, blk := range s.tx.Blocks {
			rects := blk.SegRects
			if len(rects) == 0 {
				rects = []image.Rectangle{blk.Rect}
			}
			isSpot := bi == hovIdx
			for _, seg := range rects {
				sr := toDip(seg, 3.0, 2.0)
				if sr.W < 2 || sr.H < 2 {
					continue
				}
				rad := clamp32(min(sr.W, sr.H)*0.24, 3.5, 6.0)
				if isSpot {
					pt.Fill(sr, spotFill, rad)
					pt.Stroke(ui.Rect{X: sr.X - 1, Y: sr.Y - 1, W: sr.W + 2, H: sr.H + 2}, spotOuter, rad+1, 1.0)
					pt.Stroke(sr, spotRim, rad, 1.5)
				} else if hovIdx < 0 {
					pt.Fill(sr, idleFill, rad)
				}
			}
		}
		return
	}

	// 1. Clean, borderless translucent highlights on all recognized text regions.
	//    When a selection is active, unselected highlights recede gently so the
	//    selected span commands immediate visual hierarchy (Apple "Dim to Focus").
	hasSel := s.HasSelection()
	idleTint := ui.Hex("#1E62F0")
	shimmerTint := ui.Hex("#5B95FF")
	baseAlpha := float32(0.17)
	if s.DarkBg {
		idleTint = ui.Hex("#DBEAFE")
		shimmerTint = ui.Hex("#FFFFFF")
		baseAlpha = 0.20
	}
	if hasSel && !animatingReveal {
		baseAlpha *= 0.48
	}

	for _, ln := range s.Lines {
		segs := ln.VisualRects
		if len(segs) == 0 {
			segs = []image.Rectangle{ln.Bounds}
		}
		for _, seg := range segs {
			r := toDip(seg, 2.5, 1.5)
			if r.W < 2 || r.H < 2 {
				continue
			}
			rad := clamp32(min(r.W, r.H)*0.24, 3.0, 5.5)

			p := float32(1.0)
			shimmer := float32(0.0)
			if animatingReveal {
				relY := float32(0)
				if regionDip.H > 1 {
					relY = clamp32((r.Y-regionDip.Y)/regionDip.H, 0, 1)
				}
				delay := relY * 0.32
				tNorm := float32(revealElapsed) / float32(liveOCRRevealDuration)
				local := clamp32((tNorm-delay)/(1.0-delay), 0, 1)
				inv := 1.0 - local
				p = 1.0 - inv*inv*inv
				shimmer = float32(math.Sin(float64(local) * math.Pi))
			}
			if p <= 0.01 {
				continue
			}

			fillCol := idleTint
			alpha := baseAlpha * p
			if shimmer > 0.01 {
				fillCol = idleTint.MixOklab(shimmerTint, shimmer*0.55)
				alpha += shimmer * 0.16
			}
			pt.Fill(r, fillCol.Alpha(alpha), rad)
		}
	}

	if animatingReveal {
		pt.After(16 * time.Millisecond)
	}

	// 2. Crisp hover lift under I-beam cursor
	if s.HoverValid && !s.Dragging && s.HoverLine >= 0 && s.HoverLine < len(s.Lines) {
		if rc, ok := s.Lines[s.HoverLine].spanRect(s.HoverSpan[0], s.HoverSpan[1]); ok {
			hr := toDip(rc, 2.5, 1.5)
			rad := clamp32(min(hr.W, hr.H)*0.24, 3.0, 5.5)
			if s.DarkBg {
				pt.Fill(hr, ui.Hex("#5B95FF").Alpha(0.28), rad)
			} else {
				pt.Fill(hr, ui.Hex("#1E62F0").Alpha(0.24), rad)
			}
		}
	}

	// 3. High-contrast active selection highlight:
	//    Keep fill alpha balanced so bitmap glyphs stay razor-sharp underneath,
	//    paired with a luminous halo and crisp optical rim so selected text pops
	//    unmistakably against light, dark, and saturated backgrounds alike.
	selRects := s.selectionPixelRects()
	if len(selRects) > 0 {
		selFill := ui.Hex("#1E62F0").Alpha(0.30)
		selGlow := ui.Hex("#1E62F0").Alpha(0.30)
		selRim := ui.Hex("#1A56DB").Alpha(0.95)
		selOuter := ui.RGBA(255, 255, 255, 0.72)
		if s.DarkBg {
			selFill = ui.Hex("#2667F5").Alpha(0.36)
			selGlow = ui.Hex("#5B95FF").Alpha(0.45)
			selRim = ui.Hex("#8CB4FF").Alpha(0.96)
			selOuter = ui.RGBA(0, 0, 0, 0.42)
		}
		// Skip per-line blurred shadow passes during active drag or large multi-line
		// selections (e.g. Ctrl+A on dense code/docs) to avoid dozens of GPU blurs/frame.
		drawGlow := !s.Dragging && len(selRects) <= 12
		for _, rc := range selRects {
			sr := toDip(rc, 3.0, 2.0)
			rad := clamp32(min(sr.W, sr.H)*0.24, 3.5, 6.0)
			if drawGlow {
				pt.Shadow(sr, rad, 0, 1, 8, 0, selGlow)
			}
			pt.Fill(sr, selFill, rad)
			pt.Stroke(ui.Rect{X: sr.X - 1, Y: sr.Y - 1, W: sr.W + 2, H: sr.H + 2}, selOuter, rad+1, 1.0)
			pt.Stroke(sr, selRim, rad, 1.6)
		}
	}
}

// drawScanningAura paints an Apple-inspired diffused luminous optical wash
// (drifting Oklab radial blooms + soft diagonal pearlescent sheen + calm
// breathing inner halo) — avoiding mechanical barcode/laser scanlines.
func (s *liveTextState) drawScanningAura(pt *ui.Painter, regionDip ui.Rect, reduceMotion bool) {
	if regionDip.W < 4 || regionDip.H < 4 {
		return
	}

	sapphire := ui.Hex("#2667F5")
	sky := ui.Hex("#5B95FF")
	iris := ui.Hex("#818CF8")
	pearl := ui.Hex("#FFFFFF")

	veilAlpha := float32(0.035)
	if s.DarkBg {
		veilAlpha = 0.055
	}
	pt.Fill(regionDip, sapphire.Alpha(veilAlpha), 0)

	innerR := ui.Rect{
		X: regionDip.X + 1.5,
		Y: regionDip.Y + 1.5,
		W: max(0, regionDip.W-3),
		H: max(0, regionDip.H-3),
	}
	if reduceMotion {
		pt.Stroke(innerR, sky.Alpha(0.32), 2, 1.5)
		return
	}

	if s.ScanStart.IsZero() {
		s.ScanStart = time.Now()
	}
	cycle := float64(time.Since(s.ScanStart)) / float64(liveOCRScanPeriod)
	angle := cycle * 2.0 * math.Pi
	breath := float32(0.5 + 0.5*math.Sin(angle))

	// Two slow counter-drifting Oklab radial light blooms (Apple Intelligence / Live Text feel)
	rad := max(regionDip.W, regionDip.H) * 0.64
	bloom1, bloom2 := float32(0.13), float32(0.10)
	if s.DarkBg {
		bloom1, bloom2 = 0.17, 0.13
	}
	drawBloom := func(cx, cy, r float32, c0, c1 ui.Color, midAt float32) {
		pt.FillRadialGradient(regionDip, ui.RadialGradient{
			Center: ui.Point{X: cx, Y: cy},
			Radius: r,
			Oklab:  true,
			Stops:  []ui.GradientStop{{Color: c0, At: 0}, {Color: c1, At: midAt}, {Color: ui.Transparent, At: 1}},
		}, 0)
	}
	drawBloom(float32(0.50+0.30*math.Cos(angle)), float32(0.48+0.26*math.Sin(angle*0.85)), rad, sky.Alpha(bloom1), sapphire.Alpha(bloom1*0.45), 0.45)
	drawBloom(float32(0.50-0.28*math.Cos(angle*0.75+1.1)), float32(0.52-0.24*math.Sin(angle*0.95+0.6)), rad*0.88, iris.Alpha(bloom2), pearl.Alpha(bloom2*0.35), 0.42)

	// Broad, ultra-feathered diagonal pearlescent caustic sheen (zero hard edge)
	sweepPhase := float32(math.Mod(cycle, 1.0))
	smooth := sweepPhase * sweepPhase * (3 - 2*sweepPhase)
	center := -0.22 + smooth*1.44
	const halfW float32 = 0.24
	sheenPeak := float32(0.14)
	if s.DarkBg {
		sheenPeak = 0.18
	}
	s0, s4 := clamp32(center-halfW, 0, 1), clamp32(center+halfW, 0, 1)
	if s4 > s0+0.01 {
		pt.FillGradient(regionDip, ui.LinearGradient{
			Angle: 122,
			Oklab: true,
			Stops: []ui.GradientStop{
				{Color: ui.Transparent, At: s0},
				{Color: sky.Alpha(sheenPeak * 0.48), At: clamp32(center-halfW*0.38, 0, 1)},
				{Color: pearl.Alpha(sheenPeak), At: clamp32(center, 0, 1)},
				{Color: sky.Alpha(sheenPeak * 0.48), At: clamp32(center+halfW*0.38, 0, 1)},
				{Color: ui.Transparent, At: s4},
			},
		}, 0)
	}

	// Calm breathing luminous inner halo around the active region
	rimAlpha := 0.18 + 0.16*breath
	pt.Stroke(innerR, sky.Alpha(rimAlpha*0.55), 3, 3.0)
	pt.Stroke(innerR, pearl.Alpha(rimAlpha*0.85), 2, 1.0)

	pt.After(16 * time.Millisecond)
}

// buildLiveTextLines builds punctuation-preserving reading lines from raw OCR
// words using the shared ocr.GroupWordsIntoLines layout engine.
func buildLiveTextLines(words []winapi.OCRWord, offset image.Point, srcImg *image.RGBA) []liveTextLine {
	return buildLiveTextLinesWithOffset(words, offset, image.Point{}, srcImg)
}

func buildLiveTextLinesWithOffset(words []winapi.OCRWord, srcOffset, coordOffset image.Point, srcImg *image.RGBA) []liveTextLine {
	if len(words) == 0 {
		return nil
	}
	shifted := words
	if srcOffset != (image.Point{}) {
		shifted = make([]winapi.OCRWord, len(words))
		for i, w := range words {
			shifted[i] = winapi.OCRWord{Text: w.Text, Rect: w.Rect.Add(srcOffset)}
		}
	}

	grouped := ocr.GroupWordsIntoLines(shifted)
	out := make([]liveTextLine, 0, len(grouped))
	for _, ln := range grouped {
		if len(ln.Runes) == 0 || len(ln.Boxes) == 0 {
			continue
		}
		bounds := ln.Bounds()
		if srcImg != nil && !bounds.Empty() {
			tight := redact.TightenRectToInk(srcImg, bounds)
			if !tight.Empty() {
				bounds.Min.Y = tight.Min.Y
				bounds.Max.Y = tight.Max.Y
			}
		}
		// Keep RuneBoxes at their original OCR coordinates (required by Live Text / KomaCut
		// contracts) while tightening each horizontal column segment's VisualRect to its own
		// true ink height so multi-column rows don't cross-pollute vertical bounds.
		vis := buildVisualSegments(ln.Runes, ln.Boxes, bounds, srcImg)
		boxes := ln.Boxes
		if coordOffset != (image.Point{}) {
			dx := float64(coordOffset.X)
			shiftedBoxes := make([]ocr.RuneBox, len(boxes))
			for i, b := range boxes {
				b.X0 += dx
				b.X1 += dx
				b.Y0 += coordOffset.Y
				b.Y1 += coordOffset.Y
				shiftedBoxes[i] = b
			}
			boxes = shiftedBoxes
			bounds = bounds.Add(coordOffset)
			for i := range vis {
				vis[i] = vis[i].Add(coordOffset)
			}
		}
		out = append(out, liveTextLine{
			Text:        ln.Text,
			Runes:       ln.Runes,
			RuneBoxes:   boxes,
			Bounds:      bounds,
			VisualRects: vis,
			WordSpans:   segmentLiveWordSpans(ln.Text, ln.Runes, boxes, bounds.Dy()),
		})
	}
	return out
}

// buildVisualSegments splits a reading line into contiguous highlight rectangles
// whenever a wide column gutter separates blocks (e.g. side-by-side KPI cards or
// table columns), tightening each segment's Y independently against srcImg when
// available while keeping normal word spaces merged into one smooth band.
func buildVisualSegments(runes []rune, boxes []ocr.RuneBox, bounds image.Rectangle, srcImg *image.RGBA) []image.Rectangle {
	if len(boxes) == 0 || bounds.Empty() {
		return nil
	}
	gutter := math.Max(14.0, math.Min(24.0, float64(bounds.Dy())*1.15))
	var segs []image.Rectangle
	segX0 := -1.0
	segX1 := -1.0
	segY0 := bounds.Max.Y
	segY1 := bounds.Min.Y
	flush := func() {
		if segX1 > segX0 && segX0 >= 0 {
			y0, y1 := segY0, segY1
			if y1 <= y0 {
				y0, y1 = bounds.Min.Y, bounds.Max.Y
			}
			rc := image.Rect(int(math.Floor(segX0)), y0, int(math.Ceil(segX1)), y1)
			if srcImg != nil && !rc.Empty() {
				if tight := redact.TightenRectToInk(srcImg, rc); !tight.Empty() && tight.Dy() >= 6 {
					rc.Min.Y = tight.Min.Y
					rc.Max.Y = tight.Max.Y
				}
			} else {
				rc.Min.Y = bounds.Min.Y
				rc.Max.Y = bounds.Max.Y
			}
			segs = append(segs, rc)
		}
		segX0, segX1 = -1, -1
		segY0, segY1 = bounds.Max.Y, bounds.Min.Y
	}
	for i, b := range boxes {
		if i < len(runes) && unicode.IsSpace(runes[i]) {
			if b.X1-b.X0 > gutter {
				flush()
			}
			continue
		}
		by0, by1 := b.Y0, b.Y1
		if by1 <= by0 {
			by0, by1 = bounds.Min.Y, bounds.Max.Y
		}
		if segX0 < 0 {
			segX0, segX1 = b.X0, b.X1
			segY0, segY1 = by0, by1
			continue
		}
		if b.X0-segX1 > gutter {
			flush()
			segX0, segX1 = b.X0, b.X1
			segY0, segY1 = by0, by1
		} else {
			if b.X1 > segX1 {
				segX1 = b.X1
			}
			if by0 < segY0 {
				segY0 = by0
			}
			if by1 > segY1 {
				segY1 = by1
			}
		}
	}
	flush()
	if len(segs) == 0 {
		return []image.Rectangle{bounds}
	}
	return segs
}

// segmentLiveWordSpans splits a reading line into clean clickable tokens for
// single-click selection (keeping URLs, emails, IPs, phones, English words, and
// contiguous Chinese phrases whole, without ever dropping characters from the line).
func segmentLiveWordSpans(line string, runes []rune, boxes []ocr.RuneBox, lineH int) [][2]int {
	n := len(runes)
	if n == 0 {
		return nil
	}
	atomic := redact.FindAtomicEntitySpans(line, n)

	splitGap := func(start, end int) [][2]int {
		var spans [][2]int
		i := start
		h := float64(max(1, lineH))
		for i < end {
			for i < end && isLiveWordBreak(runes[i]) {
				i++
			}
			if i >= end {
				break
			}
			j := i + 1
			for j < end && !isLiveWordBreak(runes[j]) {
				if j < len(boxes) && boxes[j].X0-boxes[j-1].X1 > math.Max(5.0, h*0.35) {
					break
				}
				j++
			}
			spans = append(spans, [2]int{i, j})
			i = j
		}
		return spans
	}

	var out [][2]int
	cursor := 0
	for _, a := range atomic {
		if a[0] > cursor {
			out = append(out, splitGap(cursor, a[0])...)
		}
		out = append(out, a)
		cursor = a[1]
	}
	if cursor < n {
		out = append(out, splitGap(cursor, n)...)
	}
	if len(out) == 0 {
		out = append(out, [2]int{0, n})
	}
	return out
}

func isLiveWordBreak(r rune) bool {
	if unicode.IsSpace(r) {
		return true
	}
	switch r {
	case ',', '，', '、', ';', '；', '|', '｜',
		'(', ')', '（', '）', '[', ']', '【', '】', '{', '}', '「', '」', '『', '』',
		'<', '>', '《', '》', '"', '\'', '“', '”', '‘', '’', '`',
		'。', '！', '!', '？', '?', '：':
		return true
	}
	return false
}

type liveOCRBarCallbacks struct {
	KeyPrefix               string
	Dark                    bool
	OnSwitchEngine          func(next ocr.Engine)
	OnOpenSettings          func()
	OnCopy                  func()
	OnOpenTextWindow        func()
	OnEnterOCR              func()
	OnEnterTranslate        func()
	OnSetDisplayMode        func(mode translate.DisplayMode)
	OnCycleTarget           func()
	OnCopyTranslated        func()
	OnPinTranslated         func()
	OnOpenTranslateSettings func()
}

// renderLiveOCRSubControls populates the secondary Liquid Glass bar when in-place
// Live Text OCR or AI Translation Lens mode is active in Overlay or Companion Studio.
func renderLiveOCRSubControls(
	c *ui.Context,
	appRef *App,
	live *liveTextState,
	inks glasswork.InkColors,
	cb liveOCRBarCallbacks,
) {
	txMode := live.tx.Active || live.tx.PendingAfterOCR

	// Unified Apple-style [ 原文 | 译文 ] sliding segment switcher
	if cb.OnEnterTranslate != nil && cb.OnEnterOCR != nil {
		trackBg := ui.RGBA(18, 20, 26, 0.08)
		if cb.Dark {
			trackBg = ui.RGBA(255, 255, 255, 0.09)
		}
		ui.Row(c.Key(cb.KeyPrefix+"-mode-seg")).
			Height(26).Padding(2).Gap(2).Radius(13).
			Background(trackBg).AlignItems(ui.Center).Shrink(0).Children(func() {
			for _, tab := range []struct {
				id     string
				label  string
				tip    string
				active bool
				onTap  func()
			}{
				{"ocr", "原文", FormatHotkeyTooltip("识别并选取图片文字", appRef.LocalShortcut(LocalActionOCR)), !txMode, cb.OnEnterOCR},
				{"tx", "译文", FormatHotkeyTooltip("翻译选区文字", appRef.LocalShortcut(LocalActionTranslate)), txMode, cb.OnEnterTranslate},
			} {
				btn := ui.Row(c.Key(cb.KeyPrefix+"-seg-"+tab.id)).
					Height(22).Padding(0, 10, 0, 10).Radius(11).
					AlignItems(ui.Center).Justify(ui.Center).Shrink(0).
					Role(ui.RoleButton).Label(tab.label).
					Cursor(ui.CursorPointer)
				glasswork.AttachTooltip(c, btn, tab.tip)
				fg := inks.Secondary
				if tab.active {
					fg = inks.Primary
					if cb.Dark {
						fg = ui.Hex("#FFFFFF")
					}
				} else if btn.Hovered() {
					fg = inks.Primary
				}
				btn.Transition(ui.ElementTransition{Colors: true, Animation: &glasswork.AnimColorFade})
				glasswork.ApplyLiquidButton(btn, glasswork.CompactButtonOpts())
				btn.Children(func() {
					if tab.active {
						glasswork.SlidingSegmentLens(c, cb.KeyPrefix+"-mode-lens", 11, cb.Dark)
					}
					ui.Text(c, tab.label).FontSize(11.5).FontWeight(600).TextColor(fg).SingleLine()
				})
				if btn.Clicked() && !tab.active && tab.onTap != nil {
					tab.onTap()
				}
			}
		})
		glassSep(c, inks)
	}

	if txMode {
		if live.Loading {
			ui.Row(c).Gap(5).AlignItems(ui.Center).Shrink(0).Children(func() {
				ui.Icon(c, icons.Translate.Active).Size(14, 14).TextColor(inks.Accent).Shrink(0)
				ui.Text(c, "正在识别并准备翻译…").FontSize(11.5).FontWeight(600).TextColor(inks.Secondary).SingleLine().Shrink(0)
			})
			return
		}
		if live.tx.NotConfigured {
			ui.Text(c, "请配置翻译服务").FontSize(11.5).FontWeight(600).TextColor(inks.Secondary).SingleLine().Shrink(0)
			if cb.OnOpenTranslateSettings != nil {
				if glassCTABtn(c, cb.KeyPrefix+"-tx-cfg", "前往设置", "打开翻译设置", "打开设置 › 翻译", icons.Settings.Active, 26, 13.5, 11.5, 10, 8, 4, 0, inks, true) {
					cb.OnOpenTranslateSettings()
				}
			}
			return
		}

		if cb.OnSetDisplayMode != nil {
			trackBg := ui.RGBA(18, 20, 26, 0.08)
			if cb.Dark {
				trackBg = ui.RGBA(255, 255, 255, 0.09)
			}
			ui.Row(c.Key(cb.KeyPrefix+"-tx-disp-seg")).
				Height(26).Padding(2).Gap(2).Radius(13).
				Background(trackBg).AlignItems(ui.Center).Shrink(0).Children(func() {
				for _, dm := range []struct {
					id     string
					label  string
					tip    string
					mode   translate.DisplayMode
					active bool
				}{
					{"lens", "浮窗", "在浮窗中查看译文（支持原文对照与定位高亮）", translate.DisplayModeLens, !live.tx.InPlace},
					{"inplace", "覆盖", "直接覆盖原图文字（按住 Space 查看原图）", translate.DisplayModeInPlace, live.tx.InPlace},
				} {
					btn := ui.Row(c.Key(cb.KeyPrefix+"-tx-disp-"+dm.id)).
						Height(22).Padding(0, 9, 0, 9).Radius(11).
						AlignItems(ui.Center).Justify(ui.Center).Shrink(0).
						Role(ui.RoleButton).Label(dm.label).
						Cursor(ui.CursorPointer)
					glasswork.AttachTooltip(c, btn, dm.tip)
					fg := inks.Secondary
					if dm.active {
						fg = inks.Primary
						if cb.Dark {
							fg = ui.Hex("#FFFFFF")
						}
					} else if btn.Hovered() {
						fg = inks.Primary
					}
					btn.Transition(ui.ElementTransition{Colors: true, Animation: &glasswork.AnimColorFade})
					glasswork.ApplyLiquidButton(btn, glasswork.CompactButtonOpts())
					btn.Children(func() {
						if dm.active {
							glasswork.SlidingSegmentLens(c, cb.KeyPrefix+"-tx-disp-lens", 11, cb.Dark)
						}
						ui.Text(c, dm.label).FontSize(11.5).FontWeight(600).TextColor(fg).SingleLine()
					})
					if btn.Clicked() && !dm.active {
						cb.OnSetDisplayMode(dm.mode)
					}
				}
			})
			glassSep(c, inks)
		}

		dirLabel := translate.DirectionBadge(live.tx.TargetLang, live.tx.Flipped)
		if cb.OnCycleTarget != nil && glassChipTip(c, inks, dirLabel, "点击切换目标语言", false) {
			cb.OnCycleTarget()
		}
		glassSep(c, inks)

		switch {
		case live.tx.Loading || live.tx.Streaming:
			if !c.Preferences().ReduceMotion {
				c.After(500 * time.Millisecond)
			}
			ui.Row(c).Gap(6).AlignItems(ui.Center).Shrink(0).Children(func() {
				renderTranslateBreathingDot(c, cb.KeyPrefix+"-tx-sub-dot", inks, live.tx.Thinking)
				statusCol := inks.Accent
				if live.tx.Thinking {
					statusCol = ui.Hex("#818CF8")
				}
				ui.Text(c, live.tx.LoadingStatusLabel(c.Now(), true)).
					FontSize(11.5).FontWeight(600).TextColor(statusCol).SingleLine().Shrink(0).
					ContentTransition(glasswork.ContentNumeric)
				if live.tx.InPlace || live.tx.Collapsed {
					if glassChipTip(c, inks, "停止", "停止当前翻译，保留已译出内容", false) {
						live.tx.StopStreaming()
					}
				}
			})
		case live.tx.HasTranslatedText():
			if !live.tx.InPlace {
				ui.Textf(c, "%d 段 · %d 字", max(1, len(live.tx.Blocks)), len([]rune(live.tx.FullTranslatedText()))).
					FontSize(11.5).FontWeight(600).TextColor(inks.Primary).SingleLine().Shrink(0).
					ContentTransition(glasswork.ContentNumeric)
			}
		case live.tx.ErrMsg != "":
			ui.Text(c, "翻译失败").FontSize(11.5).FontWeight(600).TextColor(inks.Danger).SingleLine().Shrink(0)
		}

		// Keep the secondary bar quiet while the expanded Translation Lens already owns
		// the single primary blue "复制译文" CTA and "贴图" button; surface quick copy/pin
		// here when in InPlace mode (no floating Lens) or when the Lens is collapsed.
		if live.tx.HasTranslatedText() && (live.tx.InPlace || live.tx.Collapsed) {
			if !live.tx.InPlace {
				glassSep(c, inks)
				if glassChipTip(c, inks, "展开浮窗", "展开翻译浮窗", false) {
					live.tx.Collapsed = false
				}
			}
			if cb.OnPinTranslated != nil {
				pinBtn := ui.Row(c.Key(cb.KeyPrefix+"-tx-pin")).
					Height(24).Padding(0, 9, 0, 8).Gap(4).Radius(12).
					AlignItems(ui.Center).Shrink(0).
					Role(ui.RoleButton).Label("贴出译文卡").
					Cursor(ui.CursorPointer)
				glasswork.AttachTooltip(c, pinBtn, FormatHotkeyTooltip("贴出译文卡", appRef.LocalShortcut(LocalActionPin)))
				if pinBtn.Hovered() {
					pinBtn.Background(inks.Active)
				} else {
					pinBtn.Background(inks.Hover)
				}
				pinBtn.Transition(ui.ElementTransition{Colors: true, Animation: &glasswork.AnimColorFade})
				glasswork.ApplyLiquidButton(pinBtn, glasswork.CompactButtonOpts())
				pinBtn.Children(func() {
					ui.Icon(c, icons.Pin.For(pinBtn.Hovered() || pinBtn.Pressed())).Size(13.5, 13.5).TextColor(inks.Primary).Shrink(0)
					ui.Text(c, "贴出").FontSize(11.5).FontWeight(600).TextColor(inks.Primary).SingleLine().Shrink(0)
				})
				if pinBtn.Clicked() {
					cb.OnPinTranslated()
					return
				}
			}
			if cb.OnCopyTranslated != nil {
				if glassCTABtn(c, cb.KeyPrefix+"-tx-copy", "复制译文", "复制全部译文", primaryShortcutTip("复制全部译文", "C"), icons.Copy.Idle, 26, 14, 11.5, 11, 9, 5, 0, inks, false) {
					cb.OnCopyTranslated()
				}
			}
		}
		return
	}
	eng := live.Engine
	if eng == "" && appRef != nil {
		eng = appRef.OCREngine()
	}
	if eng == "" {
		eng = ocr.EngineSystem
	}
	ppInstalled := appRef != nil && appRef.PPOCRInstalled()
	engTip := "前往设置下载 PP-OCRv6"
	if ppInstalled {
		if eng == ocr.EnginePPOCRv6 {
			engTip = "切换为系统原生"
		} else {
			engTip = "切换为 PP-OCRv6"
		}
	}

	engBtn := ui.Row(c.Key(cb.KeyPrefix+"-engine")).
		Height(24).Padding(0, 9, 0, 9).Radius(12).
		AlignItems(ui.Center).Shrink(0).
		Role(ui.RoleButton).Label("切换识别引擎").
		Cursor(ui.CursorPointer)
	glasswork.AttachTooltip(c, engBtn, engTip)
	engFg := inks.Primary
	if eng == ocr.EnginePPOCRv6 {
		engBtn.Background(inks.AccentFill).Border(1, inks.AccentBorder)
		engFg = inks.Accent
	} else if engBtn.Hovered() {
		engBtn.Background(inks.Active)
	} else {
		engBtn.Background(inks.Hover)
	}
	engBtn.Transition(ui.ElementTransition{Colors: true, Animation: &glasswork.AnimColorFade})
	glasswork.ApplyLiquidButton(engBtn, glasswork.CompactButtonOpts())
	engBtn.Children(func() {
		ui.Text(c, eng.DisplayName()).FontSize(11.5).FontWeight(600).TextColor(engFg).SingleLine().Shrink(0)
	})
	if engBtn.Clicked() && !live.Loading {
		if ppInstalled && cb.OnSwitchEngine != nil {
			next := ocr.EnginePPOCRv6
			if eng == ocr.EnginePPOCRv6 {
				next = ocr.EngineSystem
			}
			if appRef != nil {
				appRef.SetOCREngine(next)
			}
			cb.OnSwitchEngine(next)
		} else if cb.OnOpenSettings != nil {
			cb.OnOpenSettings()
		}
	}

	glassSep(c, inks)

	if live.Loading {
		ui.Row(c).Gap(5).AlignItems(ui.Center).Shrink(0).Children(func() {
			ui.Icon(c, icons.OCR.Active).Size(14, 14).TextColor(inks.Accent).Shrink(0)
			ui.Text(c, "正在识别文字…").FontSize(11.5).FontWeight(600).TextColor(inks.Secondary).SingleLine().Shrink(0)
		})
		return
	}

	if live.ErrMsg != "" && !live.HasText() {
		ui.Text(c, live.ErrMsg).FontSize(11.5).FontWeight(600).TextColor(inks.Secondary).SingleLine().Shrink(0)
		return
	}

	hasSel := live.HasSelection()
	if hasSel {
		selCount := live.SelectedRuneCount()
		ui.Textf(c.Key(cb.KeyPrefix+"-sel-count"), "已选 %d 字", selCount).
			FontSize(11.5).FontWeight(700).TextColor(inks.Accent).SingleLine().Shrink(0).
			ContentTransition(glasswork.ContentNumeric)
	} else {
		ui.Textf(c.Key(cb.KeyPrefix+"-total-count"), "%d 行 · %d 字", max(1, live.LineCount()), live.TotalRunes).
			FontSize(11.5).FontWeight(600).TextColor(inks.Primary).SingleLine().Shrink(0).
			ContentTransition(glasswork.ContentNumeric)
	}

	glassSep(c, inks)

	if len(live.Lines) > 0 {
		allSel := live.IsAllSelected()
		selLabel := "全选"
		if allSel {
			selLabel = "取消全选"
		}
		if glassChip(c, inks, selLabel, allSel) {
			if allSel {
				live.ClearSelection()
			} else {
				live.SelectAll()
			}
		}
	}

	if cb.OnOpenTextWindow != nil {
		txtBtn := ui.Row(c.Key(cb.KeyPrefix+"-text-win")).
			Height(24).Padding(0, 9, 0, 8).Gap(4).Radius(12).
			AlignItems(ui.Center).Shrink(0).
			Role(ui.RoleButton).Label("文本窗口").
			Cursor(ui.CursorPointer)
		glasswork.AttachTooltip(c, txtBtn, "在窗口中编辑文本")
		if txtBtn.Hovered() {
			txtBtn.Background(inks.Active)
		} else {
			txtBtn.Background(inks.Hover)
		}
		txtBtn.Transition(ui.ElementTransition{Colors: true, Animation: &glasswork.AnimColorFade})
		glasswork.ApplyLiquidButton(txtBtn, glasswork.CompactButtonOpts())
		txtBtn.Children(func() {
			ui.Icon(c, icons.EditStudio.For(txtBtn.Hovered() || txtBtn.Pressed())).
				Size(13.5, 13.5).TextColor(inks.Primary).Shrink(0)
			ui.Text(c, "文本窗口").FontSize(11.5).FontWeight(600).TextColor(inks.Primary).SingleLine().Shrink(0)
		})
		if txtBtn.Clicked() {
			cb.OnOpenTextWindow()
		}
	}

	// When text is selected, the floating quick-copy pill directly beside the
	// selection owns the primary Copy CTA so two competing blue copy buttons never
	// appear on screen at once. When nothing is selected, the bottom bar provides
	// the primary "复制全部" action.
	if !hasSel && cb.OnCopy != nil && live.HasText() {
		if glassCTABtn(c, cb.KeyPrefix+"-copy", "复制全部", "复制全部", primaryShortcutTip("复制全部", "C"), icons.Copy.Idle, 26, 14, 11.5, 11, 9, 5, 0, inks, false) {
			cb.OnCopy()
		}
	}
}

// liveOCRQuickPillActions supplies optional semantic actions rendered alongside Copy
// inside the floating Live Text quick-action pill.
type liveOCRQuickPillActions struct {
	OnOpenURL        func(u string)
	OnRedact         func()
	OnTranslate      func()
	OnCopyTranslated func(text string)
	OnOpenTxSettings func()
	Tx               *translateState
	IsClosed         func() bool
}

// renderLiveOCRQuickCopyPill renders a compact floating Liquid Glass action pill
// directly above (or below) the active text selection for immediate one-click copy,
// inline micro-translation, URL open, inline color swatch preview, and one-click redaction.
func renderLiveOCRQuickCopyPill(
	c *ui.Context,
	key string,
	selDip ui.Rect,
	viewW, viewH float32,
	avoidRects []ui.Rect,
	surf glasswork.Surface,
	inks glasswork.InkColors,
	selectedText string,
	onCopy func(),
	onClear func(),
	extra ...liveOCRQuickPillActions,
) {
	var act liveOCRQuickPillActions
	if len(extra) > 0 {
		act = extra[0]
	}

	// Automatically reset inline micro-translation if the user changed their selection span.
	microOpen := false
	if act.Tx != nil && act.Tx.MicroActive {
		if strings.TrimSpace(selectedText) != act.Tx.MicroSource {
			act.Tx.ResetMicro()
		} else {
			microOpen = true
		}
	}

	if microOpen {
		tx := act.Tx
		const margin float32 = 12
		const gap float32 = 8
		cardW := min(float32(336), max(220, viewW-margin*2))
		estH := float32(116)
		if len([]rune(tx.MicroResult)) > 64 {
			estH = 156
		}
		px := clamp32(selDip.X+(selDip.W-cardW)*0.5, margin, max(margin, viewW-cardW-margin))
		py := selDip.Y + selDip.H + gap
		overlaps := func(y float32) bool {
			r := ui.Rect{X: px, Y: y, W: cardW, H: estH}
			for _, a := range avoidRects {
				if a.W <= 0 || a.H <= 0 {
					continue
				}
				if r.X < a.X+a.W+4 && r.X+r.W+4 > a.X && r.Y < a.Y+a.H+4 && r.Y+r.H+4 > a.Y {
					return true
				}
			}
			return false
		}
		if py+estH > viewH-margin || overlaps(py) {
			altY := selDip.Y - estH - gap
			if altY >= margin && !overlaps(altY) {
				py = altY
			} else {
				py = clamp32(py, margin, max(margin, viewH-estH-margin))
			}
		}

		card := ui.Column(c.Key(key+"-micro")).
			Absolute().Left(px).Top(py).Width(cardW).
			Padding(10, 12, 10, 12).Gap(7).Radius(16).
			Material(glasswork.CardFromSurface(surf)).
			Transition(glasswork.PanelTransition(0, 4))
		card.Clicked()
		card.RightClicked()
		glasswork.WithTooltipGroup(c, card, key+"-micro", func() {
			microBusy := tx.MicroLoading && tx.MicroResult == ""
			if microBusy && !c.Preferences().ReduceMotion {
				c.After(500 * time.Millisecond)
			}
			ui.Row(c).AlignItems(ui.Center).Gap(6).Children(func() {
				if microBusy {
					renderTranslateBreathingDot(c, key+"-micro-dot", inks, tx.MicroThinking)
				} else {
					ui.Icon(c, icons.Translate.Active).Size(14, 14).TextColor(inks.Accent).Shrink(0)
				}
				ui.Text(c, translate.DirectionBadge(tx.MicroTarget, tx.MicroFlipped)).
					FontSize(11).FontWeight(700).TextColor(inks.Accent).SingleLine().Shrink(0)
				if microBusy {
					ui.Text(c, tx.MicroStatusLabel(c.Now())).
						FontSize(11).FontWeight(600).TextColor(inks.Secondary).SingleLine().Shrink(0).
						ContentTransition(glasswork.ContentNumeric)
				}
				ui.Box(c).Grow(1)
				if tx.MicroResult != "" && act.OnCopyTranslated != nil {
					if glassCTABtn(c, key+"-micro-copy", "复制译文", "复制选中译文", "复制这段译文", icons.Copy.Idle, 24, 12.5, 11, 9, 7, 4, 0, inks, true) {
						act.OnCopyTranslated(tx.MicroResult)
						if act.IsClosed != nil && act.IsClosed() {
							return
						}
					}
				}
				if glassMiniBtn(c, inks, icons.Close, "关闭翻译", false, false) {
					tx.ResetMicro()
				}
			})

			switch {
			case microBusy:
				renderTranslateProgressBar(c, key+"-micro-prog", inks, 0, tx.MicroThinking)
				renderTranslateShimmerBar(c, key+"-micro-sh-0", cardW*0.78, 11, inks, 0)
				renderTranslateShimmerBar(c, key+"-micro-sh-1", cardW*0.52, 10, inks, 0.14)
			case tx.MicroErr != "":
				ui.Text(c, tx.MicroErr).FontSize(12).FontWeight(600).TextColor(inks.Danger).Wrap()
				if act.OnOpenTxSettings != nil && glassChipTip(c, inks, "前往设置", "打开设置 › 翻译", true) {
					act.OnOpenTxSettings()
				}
			default:
				microAnim := glasswork.SpringContent
				ui.Scroll(c.Key(key+"-micro-scroll")).MaxHeight(160).Children(func() {
					ui.Box(c.Key(key+"-micro-res-wrap")).
						Transition(ui.ElementTransition{
							Animation: &microAnim,
							Enter:     &ui.Motion{Y: 5},
						}).Children(func() {
						resTxt := ui.Text(c.Key(key+"-micro-res-txt"), tx.MicroResult).
							FontSize(12.5).FontWeight(500).TextColor(inks.Primary).Wrap()
						if !tx.MicroLoading {
							resTxt.ContentTransition(ui.ContentTransition{Animation: &glasswork.SpringContent})
						}
					})
				})
			}
		})
		return
	}

	actionURL, isURL := ExtractActionableURL(selectedText)
	swatchCol, isColor := ParseClipboardColor(selectedText)

	estW := float32(104)
	if isColor {
		estW += 18
	}
	if act.OnTranslate != nil {
		estW += 48
	}
	if isURL && act.OnOpenURL != nil {
		estW += 62
	}
	if act.OnRedact != nil {
		estW += 28
	}
	const (
		pillH  float32 = 34
		gap    float32 = 8
		margin float32 = 12
	)
	px := clamp32(selDip.X+(selDip.W-estW)*0.5, margin, max(margin, viewW-estW-margin))
	py := selDip.Y - pillH - gap

	overlapsAvoid := func(y float32) bool {
		r := ui.Rect{X: px, Y: y, W: estW, H: pillH}
		for _, a := range avoidRects {
			if a.W <= 0 || a.H <= 0 {
				continue
			}
			if r.X < a.X+a.W+4 && r.X+r.W+4 > a.X && r.Y < a.Y+a.H+4 && r.Y+r.H+4 > a.Y {
				return true
			}
		}
		return false
	}

	if py < margin || overlapsAvoid(py) {
		altY := selDip.Y + selDip.H + gap
		if altY+pillH <= viewH-margin && !overlapsAvoid(altY) {
			py = altY
		} else {
			py = clamp32(py, margin, max(margin, viewH-pillH-margin))
		}
	}

	pill := ui.Row(c.Key(key)).
		Absolute().Left(px).Top(py).Height(pillH).
		Padding(4, 5, 4, 5).Gap(4).
		Radius(17).
		Material(surf).
		AlignItems(ui.Center).
		Transition(glasswork.ToolbarAppearTransition(4))
	pill.Clicked()
	glasswork.WithTooltipGroup(c, pill, key, func() {
		if isColor {
			ui.Box(c.Key(key+"-swatch")).Size(12, 12).Radius(4).Margin(0, 0, 0, 4).
				Background(swatchCol).Border(1, inks.Hairline).Shrink(0)
		}
		copyTip := primaryShortcutTip("复制", "C")
		if preview := strings.ReplaceAll(strings.TrimSpace(selectedText), "\n", " "); preview != "" {
			if rs := []rune(preview); len(rs) > 24 {
				preview = string(rs[:23]) + "…"
			}
			copyTip = "复制「" + preview + "」"
		}
		if glassCTABtn(c, key+"-copy", "复制", "复制文字", copyTip, icons.Copy.Idle, 26, 13.5, 11.5, 10, 8, 4, 0, inks, false) && onCopy != nil {
			onCopy()
			if act.IsClosed != nil && act.IsClosed() {
				return
			}
		}

		if act.OnTranslate != nil {
			txBtn := ui.Row(c.Key(key+"-translate")).
				Height(24).Padding(0, 8, 0, 7).Gap(4).Radius(12).AlignItems(ui.Center).Shrink(0).
				Role(ui.RoleButton).Label("翻译选中文字").
				Cursor(ui.CursorPointer)
			glasswork.AttachTooltip(c, txBtn, "翻译选中文字")
			fg := inks.Primary
			if txBtn.Hovered() {
				txBtn.Background(inks.AccentFill)
				fg = inks.Accent
			} else {
				txBtn.Background(inks.Hover)
			}
			txBtn.Transition(ui.ElementTransition{Colors: true, Animation: &glasswork.AnimColorFade})
			glasswork.ApplyLiquidButton(txBtn, glasswork.CompactButtonOpts())
			txBtn.Children(func() {
				ui.Icon(c, icons.Translate.For(txBtn.Hovered() || txBtn.Pressed())).Size(13.5, 13.5).TextColor(fg).Shrink(0)
				ui.Text(c, "翻译").FontSize(11.5).FontWeight(600).TextColor(fg).SingleLine().Shrink(0)
			})
			if txBtn.Clicked() {
				act.OnTranslate()
			}
		}

		if isURL && act.OnOpenURL != nil {
			openBtn := ui.Row(c.Key(key+"-open")).
				Height(24).Padding(0, 8, 0, 7).Gap(4).Radius(12).AlignItems(ui.Center).Shrink(0).
				Role(ui.RoleButton).Label("打开链接").
				Cursor(ui.CursorPointer)
			glasswork.AttachTooltip(c, openBtn, "在浏览器打开 "+actionURL)
			fg := inks.Primary
			if openBtn.Hovered() {
				openBtn.Background(inks.AccentFill)
				fg = inks.Accent
			} else {
				openBtn.Background(inks.Hover)
			}
			openBtn.Transition(ui.ElementTransition{Colors: true, Animation: &glasswork.AnimColorFade})
			glasswork.ApplyLiquidButton(openBtn, glasswork.CompactButtonOpts())
			openBtn.Children(func() {
				ui.Icon(c, icons.ExternalLink.For(openBtn.Hovered() || openBtn.Pressed())).Size(13, 13).TextColor(fg).Shrink(0)
				ui.Text(c, "打开").FontSize(11).FontWeight(600).TextColor(fg).SingleLine().Shrink(0)
			})
			if openBtn.Clicked() {
				act.OnOpenURL(actionURL)
				if act.IsClosed != nil && act.IsClosed() {
					return
				}
			}
		}

		if act.OnRedact != nil {
			redBtn := ui.Box(c.Key(key+"-redact")).
				Size(24, 24).Radius(12).Center().Shrink(0).
				Role(ui.RoleButton).Label("打码选中文字").
				Cursor(ui.CursorPointer)
			glasswork.AttachTooltip(c, redBtn, "打码选中文字")
			fg := inks.Primary
			if redBtn.Hovered() {
				redBtn.Background(inks.AccentFill)
				fg = inks.Accent
			}
			redBtn.Transition(ui.ElementTransition{Colors: true, Animation: &glasswork.AnimColorFade})
			glasswork.ApplyLiquidButton(redBtn, glasswork.CompactButtonOpts())
			redBtn.Children(func() {
				ui.Icon(c, icons.SmartRedact.For(redBtn.Hovered() || redBtn.Pressed())).
					Size(14, 14).TextColor(fg)
			})
			if redBtn.Clicked() {
				act.OnRedact()
			}
		}

		clearBtn := ui.Box(c.Key(key+"-clear")).
			Size(24, 24).Radius(12).Center().Shrink(0).
			Role(ui.RoleButton).Label("取消选择").
			Cursor(ui.CursorPointer)
		glasswork.AttachTooltip(c, clearBtn, "取消选择")
		if clearBtn.Hovered() {
			clearBtn.Background(inks.Hover)
		}
		clearBtn.Transition(ui.ElementTransition{Colors: true, Animation: &glasswork.AnimColorFade})
		glasswork.ApplyLiquidButton(clearBtn, glasswork.CompactButtonOpts())
		clearBtn.Children(func() {
			ui.Icon(c, icons.Close.For(clearBtn.Hovered() || clearBtn.Pressed())).
				Size(13, 13).TextColor(inks.Secondary)
		})
		if clearBtn.Clicked() && onClear != nil {
			onClear()
		}
	})
}

// liveOCRHost encapsulates window-specific callbacks to drive Live Text OCR
// uniformly across the Capture Overlay, Companion Studio, and Floating Pin windows.
type liveOCRHost struct {
	App          *App
	State        *liveTextState
	SkipAutoCopy *bool // nil disables OCRAutoCopy (e.g. Floating Pin)

	PrepareImage       func() (*image.RGBA, image.Rectangle)
	CoordOffset        func() image.Point
	Invalidate         func()

	OnBeforeEnter         func()
	OnAfterExit           func()
	OnOCRResult           func(srcImg *image.RGBA, res winapi.OCRResult, region image.Rectangle)
	OnOCRResultWithOffset func(srcImg *image.RGBA, res winapi.OCRResult, region image.Rectangle, coordOffset image.Point)
	OnClose       func()
	IsClosed      func() bool

	Notify         func(msg string)
	CopyNotice     string
	AutoCopyNotice string
	OpenURLErrMsg  string
	LogCopy        func(chars int, auto bool)

	Annot         *annotSession
	OnAfterRedact func(count int)

	ExportWindowImage       func(hasText bool) *image.RGBA
	OnOpenTranslateSettings func()
	OnPinTranslated         func(translated, source string, dirLabel string)
}

func (h liveOCRHost) writeClipboard(text string) {
	h.App.writeClipboardText(text)
}

func (h liveOCRHost) Toggle() {
	if h.State.Active && !h.State.tx.Active && !h.State.tx.PendingAfterOCR {
		h.Exit()
		return
	}
	if h.State.Active && (h.State.tx.Active || h.State.tx.PendingAfterOCR) {
		h.EnterOCRMode()
		return
	}
	if h.OnBeforeEnter != nil {
		h.OnBeforeEnter()
	}
	eng := ocr.EngineSystem
	if h.App != nil {
		eng = h.App.OCREngine()
	}
	h.Start(eng, false)
}

// EnterOCRMode switches an active Live Text session from Translation Lens back to
// plain Live Text selection without discarding cached OCR or translation data.
func (h liveOCRHost) EnterOCRMode() {
	h.State.tx.Exit()
	if !h.State.Active {
		h.Toggle()
	}
}

// ToggleTranslate enters AI Translation Lens mode (running local OCR first if needed),
// or exits back to normal mode if Translation Lens is already active.
func (h liveOCRHost) ToggleTranslate() {
	if h.State.Active && (h.State.tx.Active || h.State.tx.PendingAfterOCR) {
		h.Exit()
		return
	}
	h.EnterTranslate(false)
}

func (h liveOCRHost) prepareImageForTranslate() (*image.RGBA, image.Point) {
	var srcImg *image.RGBA
	if h.PrepareImage != nil {
		srcImg, _ = h.PrepareImage()
	}
	var off image.Point
	if h.CoordOffset != nil {
		off = h.CoordOffset()
	}
	return srcImg, off
}

// SetTranslateDisplayMode switches between WeChat-style InPlace cover and
// Magnetic Liquid Glass Lens, persisting preference while maximizing cache reuse:
// - Switching InPlace -> Lens reuses existing translations instantaneously (0ms) or
//   restores a previously cached Lens result without re-requesting the model.
// - Switching Lens -> InPlace reuses blocks instantaneously when structure matches or
//   when InPlace is already cached, only re-translating once if finer row grouping is needed.
func (h liveOCRHost) SetTranslateDisplayMode(mode translate.DisplayMode) {
	mode = translate.NormalizeDisplayMode(string(mode))
	wantInPlace := mode == translate.DisplayModeInPlace
	prevInPlace := h.State.tx.InPlace
	h.State.tx.InPlace = wantInPlace
	h.State.tx.Collapsed = false
	if h.App != nil {
		h.App.SetTranslateDisplayMode(mode)
	}
	if h.State.tx.Active && prevInPlace != wantInPlace && len(h.State.Lines) > 0 {
		cfg := translate.DefaultConfig()
		if h.App != nil {
			cfg = h.App.TranslateConfig()
		}
		target := h.State.tx.TargetLang
		if target == "" {
			target = cfg.TargetLang
		}
		targetBlocks := buildTranslateBlocks(h.State.Lines, h.State.FallbackText, h.State.cachedRect, wantInPlace, cfg.IsFreeWeb())
		_, targetSrc := joinTranslateSources(targetBlocks)
		key := makeTranslateCacheKey(h.State.cachedRect, targetSrc, target, wantInPlace, cfg)

		// 1) Exact cached translation for the destination display mode -> instant 0ms swap!
		if ent, ok := h.State.tx.lookupCache(key); ok && len(ent.blocks) == len(targetBlocks) {
			srcImg, off := h.prepareImageForTranslate()
			h.State.tx.CancelStreams()
			h.State.tx.SourceAllText = targetSrc
			h.State.tx.applyCacheEntry(ent, srcImg, off, h.State.DarkBg)
			return
		}

		// 2) InPlace -> Lens: reuse existing translations at 0ms (never re-request LLM!),
		// consolidating dense >MaxTranslateBlocks row lists into scannable Lens cards in memory.
		if !wantInPlace && (h.State.tx.HasTranslatedText() || h.State.tx.Loading || h.State.tx.Streaming) {
			if !h.State.tx.Loading && !h.State.tx.Streaming && h.State.tx.MatchedMarkers && len(h.State.tx.Blocks) > ocr.MaxTranslateBlocks {
				cBlocks, cTx := consolidateTranslatedBlocksForLens(h.State.tx.Blocks, h.State.tx.Translated, ocr.MaxTranslateBlocks)
				h.State.tx.Blocks = cBlocks
				h.State.tx.Translated = cTx
				_, h.State.tx.SourceAllText = joinTranslateSources(cBlocks)
			}
			return
		}

		// 3) Lens -> InPlace: only re-translate when InPlace truly requires finer row splitting.
		blocksMatch := len(targetBlocks) == len(h.State.tx.Blocks)
		if blocksMatch {
			for i := range targetBlocks {
				if targetBlocks[i].Text != h.State.tx.Blocks[i].Text {
					blocksMatch = false
					break
				}
			}
		}
		if !blocksMatch {
			srcImg, off := h.prepareImageForTranslate()
			h.State.tx.StartBlocks(h.App, h.State.Lines, h.State.FallbackText, h.State.cachedRect, srcImg, off, h.State.DarkBg, false, h.Invalidate)
			return
		}
	}
	if h.State.tx.InPlace && len(h.State.tx.Blocks) > 0 && len(h.State.tx.InPlaceStyles) != len(h.State.tx.Blocks) {
		srcImg, off := h.prepareImageForTranslate()
		h.State.tx.InPlaceStyles = sampleInPlaceBlockStyles(srcImg, off, h.State.tx.Blocks, h.State.DarkBg)
	}
}

// EnterTranslate switches into screenshot translation mode.
// If OCR lines are already loaded, starts translation immediately (0ms OCR wait);
// otherwise triggers local OCR and chains translation as soon as OCR completes.
func (h liveOCRHost) EnterTranslate(force bool) {
	if h.State.Active && !h.State.Loading && h.State.HasText() {
		h.State.ClearSelection()
		srcImg, off := h.prepareImageForTranslate()
		h.State.tx.StartBlocks(h.App, h.State.Lines, h.State.FallbackText, h.State.cachedRect, srcImg, off, h.State.DarkBg, force, h.Invalidate)
		return
	}
	if h.OnBeforeEnter != nil {
		h.OnBeforeEnter()
	}
	h.State.tx.Active = false
	h.State.tx.PendingAfterOCR = true
	eng := ocr.EngineSystem
	if h.App != nil {
		eng = h.App.OCREngine()
	}
	h.Start(eng, false)
	// If Start hit the OCR cache synchronously, fire translation immediately!
	if h.State.Active && !h.State.Loading && h.State.tx.PendingAfterOCR {
		h.State.ClearSelection()
		srcImg, off := h.prepareImageForTranslate()
		h.State.tx.StartBlocks(h.App, h.State.Lines, h.State.FallbackText, h.State.cachedRect, srcImg, off, h.State.DarkBg, force, h.Invalidate)
	}
}

// CycleTranslateTarget switches to the next target language, serving cached results
// immediately if that target language was already translated for the current selection.
func (h liveOCRHost) CycleTranslateTarget() {
	cur := h.State.tx.TargetLang
	if cur == "" && h.App != nil {
		cur = h.App.TranslateConfig().TargetLang
	}
	next := translate.NextTargetLang(cur)
	h.State.tx.OverrideLang = next
	srcImg, off := h.prepareImageForTranslate()
	h.State.tx.StartBlocks(h.App, h.State.Lines, h.State.FallbackText, h.State.cachedRect, srcImg, off, h.State.DarkBg, false, h.Invalidate)
}

// CopyTranslated copies the complete translated text to clipboard (optionally closing overlay).
func (h liveOCRHost) CopyTranslated(closeAfter bool) {
	txt := h.State.tx.FullTranslatedText()
	if strings.TrimSpace(txt) == "" {
		return
	}
	h.CopyExplicitText(txt, closeAfter, "已复制译文 (%d 字)")
}

// CopyExplicitText copies an arbitrary text string (e.g. single block or micro-translation).
func (h liveOCRHost) CopyExplicitText(txt string, closeAfter bool, noticeFmt string) {
	txt = strings.TrimSpace(txt)
	if txt == "" {
		return
	}
	n := len([]rune(txt))
	h.writeClipboard(txt)
	if noticeFmt == "" {
		noticeFmt = "已复制 %d 字"
	}
	if closeAfter && h.OnClose != nil {
		app := h.App
		h.OnClose()
		if app != nil {
			app.NotifyToast(fmt.Sprintf(noticeFmt, n))
		}
		return
	}
	if h.Notify != nil {
		h.Notify(fmt.Sprintf(noticeFmt, n))
	}
}

// PinTranslated detaches the current translation into a floating desktop Bilingual Pin.
func (h liveOCRHost) PinTranslated() {
	txt := h.State.tx.FullTranslatedText()
	if strings.TrimSpace(txt) == "" || h.OnPinTranslated == nil {
		return
	}
	src := h.State.tx.SourceAllText
	if strings.TrimSpace(src) == "" {
		src = h.State.AllText()
	}
	dir := translate.DirectionBadge(h.State.tx.TargetLang, h.State.tx.Flipped)
	h.OnPinTranslated(txt, src, dir)
}

func (h liveOCRHost) Exit() {
	if h.SkipAutoCopy != nil {
		*h.SkipAutoCopy = false
	}
	h.State.Exit()
	if h.OnAfterExit != nil {
		h.OnAfterExit()
	}
}

func (h liveOCRHost) Start(eng ocr.Engine, force bool) {
	if h.PrepareImage == nil {
		return
	}
	img, region := h.PrepareImage()
	if img == nil {
		return
	}
	var off image.Point
	if h.CoordOffset != nil {
		off = h.CoordOffset()
	}
	if h.State.StartAsyncWithOffset(h.App, img, region, off, eng, force, h.Invalidate) {
		h.MaybeAutoCopy()
	}
}

func (h liveOCRHost) Drain(srcImg *image.RGBA) (closed bool) {
	if !h.State.Active {
		return false
	}
	_, autoStartTx := h.State.tx.Drain()
	if autoStartTx && !h.State.Loading && h.State.HasText() {
		var off image.Point
		if h.CoordOffset != nil {
			off = h.CoordOffset()
		}
		h.State.tx.StartBlocks(h.App, h.State.Lines, h.State.FallbackText, h.State.cachedRect, srcImg, off, h.State.DarkBg, true, h.Invalidate)
	}

	var onResult func(res winapi.OCRResult, region image.Rectangle, coordOffset image.Point)
	if h.OnOCRResultWithOffset != nil || h.OnOCRResult != nil {
		onResult = func(res winapi.OCRResult, region image.Rectangle, coordOffset image.Point) {
			if h.OnOCRResultWithOffset != nil {
				h.OnOCRResultWithOffset(srcImg, res, region, coordOffset)
			} else if h.OnOCRResult != nil {
				h.OnOCRResult(srcImg, res, region)
			}
		}
	}
	if !h.State.DrainWithOffset(srcImg, onResult) {
		return false
	}
	if h.State.tx.PendingAfterOCR {
		h.State.tx.PendingAfterOCR = false
		h.State.ClearSelection()
		var off image.Point
		if h.CoordOffset != nil {
			off = h.CoordOffset()
		}
		h.State.tx.StartBlocks(h.App, h.State.Lines, h.State.FallbackText, h.State.cachedRect, srcImg, off, h.State.DarkBg, false, h.Invalidate)
		return false
	}
	return h.MaybeAutoCopy()
}

func (h liveOCRHost) MaybeAutoCopy() (closed bool) {
	if h.SkipAutoCopy == nil || *h.SkipAutoCopy || !h.State.Active || h.State.Loading || !h.State.HasText() {
		return false
	}
	if h.State.tx.Active || h.State.tx.PendingAfterOCR {
		return false
	}
	if h.App == nil || !h.App.OCRAutoCopy() {
		return false
	}
	h.CopyText(h.OnClose != nil, true)
	if h.IsClosed != nil {
		return h.IsClosed()
	}
	return false
}

func (h liveOCRHost) CopyText(closeAfter, autoCopy bool) {
	txt, _ := h.State.TextForCopy()
	if strings.TrimSpace(txt) == "" {
		return
	}
	n := len([]rune(txt))
	h.writeClipboard(txt)
	if closeAfter && h.OnClose != nil {
		if h.LogCopy != nil {
			h.LogCopy(n, autoCopy)
		}
		app := h.App
		h.OnClose()
		if app != nil {
			if autoCopy {
				app.NotifyToast(fmt.Sprintf("已识别并复制 %d 字到剪贴板", n))
			} else {
				app.NotifyToast(fmt.Sprintf("已复制 %d 字到剪贴板", n))
			}
		}
		return
	}
	if h.Notify != nil {
		noticeFmt := h.CopyNotice
		if autoCopy && h.AutoCopyNotice != "" {
			noticeFmt = h.AutoCopyNotice
		}
		if noticeFmt != "" {
			h.Notify(fmt.Sprintf(noticeFmt, n))
		}
	}
}

func (h liveOCRHost) OpenURL(u string) {
	if u == "" {
		return
	}
	err := mygo.Shell.OpenExternal(u)
	if err != nil {
		h.writeClipboard(u)
	}
	errMsg := h.OpenURLErrMsg
	if errMsg == "" {
		errMsg = "打开链接失败，已复制链接"
	}
	if h.OnClose != nil {
		app := h.App
		h.OnClose()
		if app != nil {
			if err != nil {
				app.NotifyToast(errMsg)
			} else {
				app.NotifyToast("已打开链接")
			}
		}
		return
	}
	if h.Notify != nil {
		if err != nil {
			h.Notify(errMsg)
		} else {
			h.Notify("已打开链接")
		}
	}
}

func (h liveOCRHost) RedactSelection(clip image.Rectangle) {
	if h.Annot == nil || clip.Empty() {
		return
	}
	rects := h.State.SelectedRectsPx()
	if n := h.Annot.redactPixelRects(rects, clip); n > 0 {
		h.Exit()
		if h.OnAfterRedact != nil {
			h.OnAfterRedact(n)
		}
	}
}

func (h liveOCRHost) OpenTextWindow() {
	txt := h.State.AllText()
	lines := h.State.LineCount()
	eng := h.State.Engine
	hasText := strings.TrimSpace(txt) != ""
	var img *image.RGBA
	if h.ExportWindowImage != nil {
		img = h.ExportWindowImage(hasText)
	}
	app := h.App
	if h.OnClose != nil {
		h.OnClose()
	}
	if app == nil {
		return
	}
	if hasText {
		app.OpenOCRTextWindow(img, txt, lines, eng)
		return
	}
	if img != nil {
		app.RecognizeTextFromImage(img)
	}
}

func (h liveOCRHost) RenderSelectionPill(
	c *ui.Context,
	key string,
	ox, oy, sx, sy float32,
	viewW, viewH float32,
	avoid []ui.Rect,
	surf glasswork.Surface,
	inks glasswork.InkColors,
	redactClip image.Rectangle,
) {
	if viewW <= 0 || viewH <= 0 {
		return
	}
	selPx, ok := h.State.SelectionBoundsPx()
	if !ok {
		return
	}
	selDip := ui.Rect{
		X: ox + float32(selPx.Min.X)*sx,
		Y: oy + float32(selPx.Min.Y)*sy,
		W: float32(selPx.Dx()) * sx,
		H: float32(selPx.Dy()) * sy,
	}
	act := liveOCRQuickPillActions{
		OnOpenURL: h.OpenURL,
		OnTranslate: func() {
			h.State.tx.StartMicro(h.App, h.State.SelectedText(), h.Invalidate)
		},
		OnCopyTranslated: func(txt string) {
			h.CopyExplicitText(txt, h.OnClose != nil, "已复制译文 (%d 字)")
		},
		OnOpenTxSettings: h.OnOpenTranslateSettings,
		Tx:               &h.State.tx,
		IsClosed:         h.IsClosed,
	}
	if h.Annot != nil && !redactClip.Empty() {
		act.OnRedact = func() { h.RedactSelection(redactClip) }
	}
	renderLiveOCRQuickCopyPill(
		c, key, selDip, viewW, viewH, avoid, surf, inks,
		h.State.SelectedText(),
		func() { h.CopyText(h.OnClose != nil, false) },
		h.State.ClearSelection,
		act,
	)
}

// RenderTranslateLens renders the floating Magnetic Liquid Glass Translation Lens
// when Translation mode is active on h.State.
func (h liveOCRHost) RenderTranslateLens(
	c *ui.Context,
	keyPrefix string,
	selDip ui.Rect,
	viewW, viewH float32,
	avoid []ui.Rect,
	surf glasswork.Surface,
	closeOnCopyAll bool,
) {
	if !h.State.Active || !h.State.tx.Active {
		return
	}
	renderTranslateLens(c, h.App, &h.State.tx, selDip, viewW, viewH, avoid, surf, translateLensCallbacks{
		KeyPrefix:     keyPrefix,
		OnCycleTarget: h.CycleTranslateTarget,
		OnRetry: func() {
			srcImg, off := h.prepareImageForTranslate()
			h.State.tx.StartBlocks(h.App, h.State.Lines, h.State.FallbackText, h.State.cachedRect, srcImg, off, h.State.DarkBg, true, h.Invalidate)
		},
		OnOpenSettings: h.OnOpenTranslateSettings,
		OnCopyAll: func() {
			h.CopyTranslated(closeOnCopyAll)
		},
		OnCopyBlock: func(txt string) {
			h.CopyExplicitText(txt, false, "已复制此段译文 (%d 字)")
		},
		OnPin:      h.PinTranslated,
		OnClose:    h.Exit,
		Invalidate: h.Invalidate,
	})
}
