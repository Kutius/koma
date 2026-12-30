package ocr

import (
	"cmp"
	"image"
	"math"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"koma/internal/winapi"
)

const (
	// MaxTranslateBlocks caps clustered blocks for LLM translation prompts so
	// streaming stays fast, scannable, and immune to prompt bloat.
	MaxTranslateBlocks = 24
	// MaxInPlaceBlocks allows fine per-row / per-cell granularity for WeChat-style
	// in-place cover so dense tables, nav bars, and sidebars keep exact row alignment.
	MaxInPlaceBlocks = 120
)

// TextBlock represents one semantic reading unit (paragraph, heading, button group,
// or card cell) clustered from OCR TextLines without bridging across column gutters.
type TextBlock struct {
	ID          int
	Text        string
	Rect        image.Rectangle
	SegRects    []image.Rectangle
	LineIndices []int
	MedianLineH int // Typical single-line pixel height of constituent OCR segments
}

type lineSegment struct {
	text    string
	rect    image.Rectangle
	lineIdx int
	lineH   int
}

// GroupLinesIntoBlocks splits OCR lines across wide column gutters, clusters
// vertically adjacent lines into Gestalt reading paragraphs, orders them via
// column-aware recursive XY-cut, and consolidates dense captures to MaxTranslateBlocks.
func GroupLinesIntoBlocks(lines []TextLine) []TextBlock {
	return GroupLinesIntoBlocksLimit(lines, MaxTranslateBlocks)
}

// GroupLinesForInPlace produces layout-faithful blocks for WeChat-style in-place
// cover translation: keeps tabs, buttons, table cells, and sidebar items strictly
// in their original slots, while still merging genuine wide wrapped prose paragraphs
// so sentences translate naturally instead of breaking mid-sentence.
func GroupLinesForInPlace(lines []TextLine) []TextBlock {
	if len(lines) == 0 {
		return nil
	}
	segs := splitLinesIntoColumnSegmentsWithFactor(lines, 1.15, 13.0, 32.0)
	if len(segs) == 0 {
		return nil
	}

	slices.SortFunc(segs, func(a, b lineSegment) int {
		if c := cmp.Compare(a.rect.Min.Y, b.rect.Min.Y); c != 0 {
			return c
		}
		return cmp.Compare(a.rect.Min.X, b.rect.Min.X)
	})

	type blockAccum struct {
		texts     []string
		rect      image.Rectangle
		lastRect  image.Rectangle
		lastLineH int
		lineHs    []int
		segRects  []image.Rectangle
		lineSet   map[int]struct{}
	}

	var accs []blockAccum
	for _, seg := range segs {
		bestIdx := -1
		bestGap := math.MaxFloat64
		startsList := looksLikeListItemStart(seg.text)

		for bi := range accs {
			b := &accs[bi]
			if startsList || len(b.segRects) >= 8 {
				continue
			}

			avgH := float64(b.lastLineH+seg.lineH) * 0.5
			if avgH < 6 {
				avgH = 12
			}
			minH := float64(min(b.lastLineH, seg.lineH))
			maxH := float64(max(b.lastLineH, seg.lineH))
			leftDelta := math.Abs(float64(seg.rect.Min.X - b.rect.Min.X))

			// CRITICAL for preserving tables, sidebars, and menus:
			// Only merge vertically when the previous line is a genuinely WIDE wrapped
			// prose line (not a short filename, sidebar link, date, or menu label) and
			// the next line shares nearly the same left margin!
			if b.lastRect.Dx() < max(220, int(avgH*13)) {
				continue
			}
			if len(b.segRects) >= 1 && float64(b.lastRect.Dx()) < float64(b.rect.Dx())*0.72 {
				continue
			}
			if leftDelta > max(12.0, avgH*0.75) {
				continue
			}

			// TightenRectToInk trims descender-free English lines ~25-35% shorter than
			// sibling lines of the exact same font, and CSS line-height 1.5-1.8 leaves
			// ~0.8-1.05*avgH whitespace between tightened ink boxes.
			if minH <= 0 || maxH/minH > 1.52 {
				continue
			}
			gapY := float64(seg.rect.Min.Y - b.lastRect.Max.Y)
			if gapY < -minH*0.25 || gapY > max(12.0, avgH*1.05) {
				continue
			}
			// Reject merging a tiny standalone badge (e.g. "JS") beneath a wide paragraph
			// across a noticeable gap, and enforce intra-paragraph line-pitch consistency
			// so full-width paragraph endings never fuse with the next paragraph.
			if float64(seg.rect.Dx()) < float64(b.rect.Dx())*0.15 && gapY > avgH*0.55 {
				continue
			}
			if exceedsParagraphPitch(b.segRects, b.lastRect, seg.rect) {
				continue
			}

			// Reject merging across an intervening block in the same horizontal band.
			blocked := false
			for oi := range accs {
				if oi == bi {
					continue
				}
				o := accs[oi].lastRect
				if o.Max.X > min(b.lastRect.Min.X, seg.rect.Min.X) && o.Min.X < max(b.lastRect.Max.X, seg.rect.Max.X) {
					oMid := (o.Min.Y + o.Max.Y) / 2
					if oMid > (b.lastRect.Min.Y+b.lastRect.Max.Y)/2 && oMid < (seg.rect.Min.Y+seg.rect.Max.Y)/2 {
						blocked = true
						break
					}
				}
			}
			if blocked {
				continue
			}

			if gapY < bestGap {
				bestGap = gapY
				bestIdx = bi
			}
		}

		if bestIdx >= 0 {
			b := &accs[bestIdx]
			b.texts = append(b.texts, seg.text)
			b.rect = b.rect.Union(seg.rect)
			b.lastRect = seg.rect
			b.lastLineH = seg.lineH
			b.lineHs = append(b.lineHs, seg.lineH)
			b.segRects = append(b.segRects, seg.rect)
			b.lineSet[seg.lineIdx] = struct{}{}
		} else {
			accs = append(accs, blockAccum{
				texts:     []string{seg.text},
				rect:      seg.rect,
				lastRect:  seg.rect,
				lastLineH: seg.lineH,
				lineHs:    []int{seg.lineH},
				segRects:  []image.Rectangle{seg.rect},
				lineSet:   map[int]struct{}{seg.lineIdx: {}},
			})
		}
	}

	blocks := make([]TextBlock, 0, len(accs))
	for _, a := range accs {
		txt := joinBlockLines(a.texts)
		if txt == "" {
			continue
		}
		lineIdx := make([]int, 0, len(a.lineSet))
		for li := range a.lineSet {
			lineIdx = append(lineIdx, li)
		}
		slices.Sort(lineIdx)
		medH := medianInt(a.lineHs)
		if medH <= 0 {
			medH = max(12, a.rect.Dy())
		}
		blocks = append(blocks, TextBlock{
			Text:        txt,
			Rect:        a.rect,
			SegRects:    a.segRects,
			LineIndices: lineIdx,
			MedianLineH: medH,
		})
	}
	if len(blocks) == 0 {
		return nil
	}
	blocks = orderBlocksXYCut(blocks)
	if len(blocks) > MaxInPlaceBlocks {
		blocks = consolidateBlocks(blocks, MaxInPlaceBlocks)
	}
	for i := range blocks {
		blocks[i].ID = i + 1
	}
	return blocks
}

// GroupLinesIntoBlocksLimit clusters OCR lines with an explicit maximum block cap
// (e.g. MaxInPlaceBlocks for fine-grained in-place webpage translation).
func GroupLinesIntoBlocksLimit(lines []TextLine, maxBlocks int) []TextBlock {
	if len(lines) == 0 {
		return nil
	}
	if maxBlocks < 1 {
		maxBlocks = MaxTranslateBlocks
	}
	segs := splitLinesIntoColumnSegments(lines)
	if len(segs) == 0 {
		return nil
	}

	// Process top-to-bottom so paragraph accumulation is strictly causal.
	slices.SortFunc(segs, func(a, b lineSegment) int {
		if c := cmp.Compare(a.rect.Min.Y, b.rect.Min.Y); c != 0 {
			return c
		}
		return cmp.Compare(a.rect.Min.X, b.rect.Min.X)
	})

	type blockAccum struct {
		texts     []string
		rect      image.Rectangle
		lastRect  image.Rectangle
		lastLineH int
		lineHs    []int
		segRects  []image.Rectangle
		lineSet   map[int]struct{}
	}

	var accs []blockAccum
	for _, seg := range segs {
		bestIdx := -1
		bestGap := math.MaxFloat64
		startsList := looksLikeListItemStart(seg.text)

		for bi := range accs {
			b := &accs[bi]
			// Keep paragraphs bounded and never fold a new numbered/bulleted list item
			// into the previous item.
			if startsList || len(b.segRects) >= 10 {
				continue
			}

			avgH := float64(b.lastLineH+seg.lineH) * 0.5
			if avgH < 6 {
				avgH = 12
			}
			minH := float64(min(b.lastLineH, seg.lineH))
			maxH := float64(max(b.lastLineH, seg.lineH))
			leftDelta := math.Abs(float64(seg.rect.Min.X - b.rect.Min.X))
			wideAlignedProse := b.lastRect.Dx() >= max(200, int(avgH*11)) &&
				leftDelta <= max(12.0, avgH*0.75)

			// Wrapped lines inside the same paragraph share the same font size; however,
			// TightenRectToInk trims descender-free English lines ~25-35% shorter and
			// leaves ~0.8-1.15*avgH vertical gap on typical CSS line-height 1.5-1.8.
			// Keep strict 1.30 / 0.72 on short/indented lines (headings, HN titles vs meta)
			// while allowing wide left-aligned prose lines to stay cleanly grouped.
			maxHRatio := 1.30
			maxGapFactor := 0.72
			minGapFloor := 8.0
			if wideAlignedProse {
				maxHRatio = 1.55
				maxGapFactor = 1.05
				minGapFloor = 12.0
			}
			if minH <= 0 || maxH/minH > maxHRatio {
				continue
			}

			gapY := float64(seg.rect.Min.Y - b.lastRect.Max.Y)
			if gapY < -minH*0.25 || gapY > max(minGapFloor, avgH*maxGapFactor) {
				continue
			}
			if wideAlignedProse && float64(seg.rect.Dx()) < float64(b.rect.Dx())*0.15 && gapY > avgH*0.55 {
				continue
			}
			if exceedsParagraphPitch(b.segRects, b.lastRect, seg.rect) {
				continue
			}

			// If the previous line was noticeably shorter than the block's full width,
			// it likely terminated a paragraph or list item — start a fresh block.
			if len(b.segRects) >= 1 && b.rect.Dx() > int(avgH*10) && float64(b.lastRect.Dx()) < float64(b.rect.Dx())*0.68 {
				continue
			}

			if !segmentsShareColumn(b.rect, b.lastRect, seg.rect, avgH, gapY) {
				continue
			}

			// Never leapfrog across another block lying vertically between b and seg
			// in the same horizontal band (e.g. Hacker News metadata lines separated
			// by intervening post titles).
			blocked := false
			for oi := range accs {
				if oi == bi {
					continue
				}
				o := accs[oi].lastRect
				if o.Max.X > min(b.lastRect.Min.X, seg.rect.Min.X) && o.Min.X < max(b.lastRect.Max.X, seg.rect.Max.X) {
					oMid := (o.Min.Y + o.Max.Y) / 2
					if oMid > (b.lastRect.Min.Y+b.lastRect.Max.Y)/2 && oMid < (seg.rect.Min.Y+seg.rect.Max.Y)/2 {
						blocked = true
						break
					}
				}
			}
			if blocked {
				continue
			}

			if gapY < bestGap {
				bestGap = gapY
				bestIdx = bi
			}
		}

		if bestIdx >= 0 {
			b := &accs[bestIdx]
			b.texts = append(b.texts, seg.text)
			b.rect = b.rect.Union(seg.rect)
			b.lastRect = seg.rect
			b.lastLineH = seg.lineH
			b.lineHs = append(b.lineHs, seg.lineH)
			b.segRects = append(b.segRects, seg.rect)
			b.lineSet[seg.lineIdx] = struct{}{}
		} else {
			accs = append(accs, blockAccum{
				texts:     []string{seg.text},
				rect:      seg.rect,
				lastRect:  seg.rect,
				lastLineH: seg.lineH,
				lineHs:    []int{seg.lineH},
				segRects:  []image.Rectangle{seg.rect},
				lineSet:   map[int]struct{}{seg.lineIdx: {}},
			})
		}
	}

	blocks := make([]TextBlock, 0, len(accs))
	for _, a := range accs {
		txt := joinBlockLines(a.texts)
		if txt == "" {
			continue
		}
		lineIdx := make([]int, 0, len(a.lineSet))
		for li := range a.lineSet {
			lineIdx = append(lineIdx, li)
		}
		slices.Sort(lineIdx)
		medH := medianInt(a.lineHs)
		if medH <= 0 {
			medH = max(12, a.rect.Dy())
		}
		blocks = append(blocks, TextBlock{
			Text:        txt,
			Rect:        a.rect,
			SegRects:    a.segRects,
			LineIndices: lineIdx,
			MedianLineH: medH,
		})
	}
	if len(blocks) == 0 {
		return nil
	}

	blocks = orderBlocksXYCut(blocks)
	if len(blocks) > maxBlocks {
		blocks = consolidateBlocks(blocks, maxBlocks)
	}
	for i := range blocks {
		blocks[i].ID = i + 1
	}
	return blocks
}

func looksLikeListItemStart(s string) bool {
	t := strings.TrimSpace(s)
	if t == "" {
		return false
	}
	r, size := utf8.DecodeRuneInString(t)
	switch r {
	case '•', '·', '▪', '▸', '►', '▲', '●', '○', '-', '—':
		return len(t) > size
	}
	// Numbered list item like "1. ...", "12. ...", "1．...", "2) ..."
	i := 0
	for i < len(t) && i < 3 && t[i] >= '0' && t[i] <= '9' {
		i++
	}
	if i > 0 && i < len(t) {
		rest := t[i:]
		if strings.HasPrefix(rest, ".") || strings.HasPrefix(rest, ")") || strings.HasPrefix(rest, "．") || strings.HasPrefix(rest, "、") {
			return true
		}
	}
	return false
}

func medianInt(vals []int) int {
	if len(vals) == 0 {
		return 0
	}
	cp := slices.Clone(vals)
	slices.Sort(cp)
	return cp[len(cp)/2]
}

// exceedsParagraphPitch detects real paragraph breaks even when the previous
// paragraph's final line happens to be nearly full width: once a block has >= 2
// lines, its center-to-center line pitch is invariant to box tightening/unclipping,
// so a jump > 1.28x of the paragraph's own pitch signals a new paragraph.
func exceedsParagraphPitch(segRects []image.Rectangle, lastRect, nextRect image.Rectangle) bool {
	if len(segRects) < 2 {
		return false
	}
	var pitches []int
	for i := 0; i+1 < len(segRects); i++ {
		midA := (segRects[i].Min.Y + segRects[i].Max.Y) / 2
		midB := (segRects[i+1].Min.Y + segRects[i+1].Max.Y) / 2
		if d := midB - midA; d > 4 {
			pitches = append(pitches, d)
		}
	}
	if len(pitches) == 0 {
		return false
	}
	prevPitch := float64(medianInt(pitches))
	curPitch := float64((nextRect.Min.Y+nextRect.Max.Y)/2 - (lastRect.Min.Y+lastRect.Max.Y)/2)
	return curPitch > prevPitch*1.28
}

func splitLinesIntoColumnSegments(lines []TextLine) []lineSegment {
	return splitLinesIntoColumnSegmentsWithFactor(lines, 1.55, 16.0, 46.0)
}

func splitLinesIntoColumnSegmentsWithFactor(lines []TextLine, heightFactor, minGutter, maxGutter float64) []lineSegment {
	var out []lineSegment
	for li, ln := range lines {
		if len(ln.Runes) == 0 || len(ln.Boxes) == 0 {
			continue
		}
		bounds := ln.Bounds()
		if bounds.Empty() {
			continue
		}
		// Prefer tightened line bounds (Y0..Y1) clamped against constituent rune heights
		// so DBNet unclip bloat never inflates column gutter thresholds.
		var hs []int
		lineSpanH := bounds.Dy()
		for i, b := range ln.Boxes {
			if i < len(ln.Runes) && !unicode.IsSpace(ln.Runes[i]) && b.Y1 > b.Y0 {
				h := b.Y1 - b.Y0
				if lineSpanH > 0 && h > lineSpanH {
					h = lineSpanH
				}
				hs = append(hs, h)
			}
		}
		medH := medianInt(hs)
		if medH <= 0 {
			medH = max(1, lineSpanH)
		}
		gutter := math.Min(maxGutter, math.Max(minGutter, float64(medH)*heightFactor))

		startIdx := -1
		segX0, segX1 := 0.0, 0.0
		segY0, segY1 := bounds.Max.Y, bounds.Min.Y
		var segHs []int
		clampBoxY := func(b RuneBox) (int, int) {
			y0, y1 := b.Y0, b.Y1
			if bounds.Min.Y > y0 {
				y0 = bounds.Min.Y
			}
			if bounds.Max.Y < y1 {
				y1 = bounds.Max.Y
			}
			if y1 <= y0 {
				return bounds.Min.Y, bounds.Max.Y
			}
			return y0, y1
		}
		flush := func(endIdx int) {
			if startIdx < 0 || endIdx <= startIdx {
				startIdx = -1
				return
			}
			txt := strings.TrimSpace(string(ln.Runes[startIdx:endIdx]))
			if txt != "" && segX1 > segX0 {
				y0, y1 := segY0, segY1
				if y1 <= y0 {
					y0, y1 = bounds.Min.Y, bounds.Max.Y
				}
				rc := image.Rect(int(math.Floor(segX0)), y0, int(math.Ceil(segX1)), y1)
				if !rc.Empty() {
					lh := medianInt(segHs)
					if lh <= 0 {
						lh = max(1, rc.Dy())
					}
					out = append(out, lineSegment{
						text:    txt,
						rect:    rc,
						lineIdx: li,
						lineH:   lh,
					})
				}
			}
			startIdx = -1
			segY0, segY1 = bounds.Max.Y, bounds.Min.Y
			segHs = segHs[:0]
		}

		for i, b := range ln.Boxes {
			if i >= len(ln.Runes) {
				break
			}
			if unicode.IsSpace(ln.Runes[i]) {
				if b.X1-b.X0 > gutter {
					flush(i)
				}
				continue
			}
			by0, by1 := clampBoxY(b)
			if startIdx < 0 {
				startIdx = i
				segX0, segX1 = b.X0, b.X1
				segY0, segY1 = by0, by1
				segHs = append(segHs, by1-by0)
				continue
			}
			if b.X0-segX1 > gutter {
				flush(i)
				startIdx = i
				segX0, segX1 = b.X0, b.X1
				segY0, segY1 = by0, by1
				segHs = append(segHs, by1-by0)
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
				segHs = append(segHs, by1-by0)
			}
		}
		flush(len(ln.Runes))
	}
	return out
}

func segmentsShareColumn(blockRect, lastRect, segRect image.Rectangle, avgH, gapY float64) bool {
	ovX := min(blockRect.Max.X, segRect.Max.X) - max(blockRect.Min.X, segRect.Min.X)
	minW := min(blockRect.Dx(), segRect.Dx())
	maxW := max(blockRect.Dx(), segRect.Dx())

	// Reject merging a tiny floating badge into a wide paragraph across a noticeable gap
	// unless it is cleanly left-aligned (typical short final line of a paragraph).
	leftDelta := math.Abs(float64(segRect.Min.X - blockRect.Min.X))
	leftAligned := leftDelta <= math.Max(18.0, avgH*1.8)
	if gapY > avgH*0.42 && maxW > 0 && float64(minW)/float64(maxW) < 0.22 && !leftAligned {
		return false
	}

	if minW > 0 && float64(ovX)/float64(minW) >= 0.28 {
		// Prevent merging across a shifted right column that only grazes the block tail.
		if leftDelta <= math.Max(28.0, float64(lastRect.Dx())*0.35) || float64(ovX)/float64(max(1, segRect.Dx())) >= 0.50 {
			return true
		}
	}
	return leftAligned && segRect.Min.X <= blockRect.Max.X+int(math.Ceil(avgH))
}

func joinBlockLines(lines []string) string {
	var sb strings.Builder
	for _, raw := range lines {
		t := strings.TrimSpace(raw)
		if t == "" {
			continue
		}
		if sb.Len() > 0 {
			prev := sb.String()
			lastR, _ := utf8.DecodeLastRuneInString(prev)
			firstR, _ := utf8.DecodeRuneInString(t)
			if !(winapi.IsCJKOrPunct(lastR) && winapi.IsCJKOrPunct(firstR)) {
				sb.WriteByte(' ')
			}
		}
		sb.WriteString(t)
	}
	return sb.String()
}

// orderBlocksXYCut orders blocks in human reading order across multi-column webpages
// and complex UI layouts (top banners -> left column -> main column -> right column).
func orderBlocksXYCut(blocks []TextBlock) []TextBlock {
	if len(blocks) <= 1 {
		return blocks
	}
	out := make([]TextBlock, len(blocks))
	copy(out, blocks)
	xyCutSort(out)
	return out
}

func xyCutSort(blocks []TextBlock) {
	if len(blocks) <= 1 {
		return
	}

	// Compare the widest horizontal band cut vs widest vertical column gutter so
	// side-by-side cards/columns (wide vertical gutter) read column-by-column
	// rather than interleaving row-by-row across cards, while full-width headers
	// and footers still slice horizontally first.
	hSplit, hGap := findAxisCut(blocks, false, 4)
	vSplit, vGap := findAxisCut(blocks, true, 14)

	if vSplit > 0 && vSplit < len(blocks) && (hSplit <= 0 || float64(vGap) > math.Max(float64(hGap)*1.35, 18.0)) {
		sortBlocksByAxis(blocks, true)
		xyCutSort(blocks[:vSplit])
		xyCutSort(blocks[vSplit:])
		return
	}

	if hSplit > 0 && hSplit < len(blocks) {
		sortBlocksByAxis(blocks, false)
		xyCutSort(blocks[:hSplit])
		xyCutSort(blocks[hSplit:])
		return
	}

	if vSplit > 0 && vSplit < len(blocks) {
		sortBlocksByAxis(blocks, true)
		xyCutSort(blocks[:vSplit])
		xyCutSort(blocks[vSplit:])
		return
	}

	// Fallback: natural top-to-bottom, left-to-right order.
	sortBlocksByAxis(blocks, false)
}

func sortBlocksByAxis(blocks []TextBlock, vertical bool) {
	slices.SortFunc(blocks, func(a, b TextBlock) int {
		if vertical {
			if c := cmp.Compare(a.Rect.Min.X, b.Rect.Min.X); c != 0 {
				return c
			}
			return cmp.Compare(a.Rect.Min.Y, b.Rect.Min.Y)
		}
		if c := cmp.Compare(a.Rect.Min.Y, b.Rect.Min.Y); c != 0 {
			return c
		}
		return cmp.Compare(a.Rect.Min.X, b.Rect.Min.X)
	})
}

func findAxisCut(blocks []TextBlock, vertical bool, minGap int) (bestSplit, bestGap int) {
	sortBlocksByAxis(blocks, vertical)

	bestSplit = -1
	bestGap = minGap - 1
	maxEnd := 0
	for i := 0; i < len(blocks)-1; i++ {
		end := blocks[i].Rect.Max.Y
		nextStart := blocks[i+1].Rect.Min.Y
		if vertical {
			end = blocks[i].Rect.Max.X
			nextStart = blocks[i+1].Rect.Min.X
		}
		if i == 0 || end > maxEnd {
			maxEnd = end
		}
		if gap := nextStart - maxEnd; gap > bestGap {
			bestGap = gap
			bestSplit = i + 1
		}
	}
	return bestSplit, bestGap
}

// consolidateBlocks merges the tightest vertically-adjacent same-column pairs when
// a full-desktop/webpage capture exceeds maxBlocks, preserving separate SegRects so
// hover spotlighting stays accurate without bridging gutters.
func consolidateBlocks(blocks []TextBlock, maxBlocks int) []TextBlock {
	if len(blocks) <= maxBlocks || maxBlocks < 1 {
		return blocks
	}
	out := slices.Clone(blocks)
	for len(out) > maxBlocks {
		bestIdx := -1
		bestCost := math.MaxFloat64
		for i := 0; i < len(out)-1; i++ {
			a, b := out[i], out[i+1]
			ovX := min(a.Rect.Max.X, b.Rect.Max.X) - max(a.Rect.Min.X, b.Rect.Min.X)
			minW := max(1, min(a.Rect.Dx(), b.Rect.Dx()))
			gapY := float64(b.Rect.Min.Y - a.Rect.Max.Y)
			if gapY < 0 {
				gapY = math.Abs(gapY) + 120
			}
			colPenalty := 0.0
			if float64(ovX)/float64(minW) < 0.2 {
				colPenalty = 500.0
			}
			sizePenalty := float64(len(a.Text)+len(b.Text)) * 0.15
			cost := gapY + colPenalty + sizePenalty
			if cost < bestCost {
				bestCost = cost
				bestIdx = i
			}
		}
		if bestIdx < 0 {
			break
		}
		a, b := out[bestIdx], out[bestIdx+1]
		mergedLines := append(slices.Clone(a.LineIndices), b.LineIndices...)
		slices.Sort(mergedLines)
		mergedLines = slices.Compact(mergedLines)

		medH := a.MedianLineH
		if medH <= 0 || (b.MedianLineH > 0 && b.MedianLineH < medH) {
			medH = b.MedianLineH
		}
		out[bestIdx] = TextBlock{
			Text:        a.Text + "\n" + b.Text,
			Rect:        a.Rect.Union(b.Rect),
			SegRects:    append(slices.Clone(a.SegRects), b.SegRects...),
			LineIndices: mergedLines,
			MedianLineH: medH,
		}
		out = append(out[:bestIdx+1], out[bestIdx+2:]...)
	}
	return out
}

// ScriptProfile summarizes the Unicode writing systems present in text for instant
// offline language direction heuristics (e.g. Smart Flip ZH <-> EN).
type ScriptProfile struct {
	Han          int
	JapaneseKana int
	Hangul       int
	Latin        int
	TotalLetters int
}

// AnalyzeScripts counts script runes in text using pure stdlib Unicode tables.
func AnalyzeScripts(text string) ScriptProfile {
	var p ScriptProfile
	for _, r := range text {
		switch {
		case unicode.In(r, unicode.Hiragana, unicode.Katakana):
			p.JapaneseKana++
			p.TotalLetters++
		case unicode.In(r, unicode.Hangul):
			p.Hangul++
			p.TotalLetters++
		case unicode.In(r, unicode.Han):
			p.Han++
			p.TotalLetters++
		case unicode.In(r, unicode.Latin):
			p.Latin++
			p.TotalLetters++
		case unicode.IsLetter(r):
			p.TotalLetters++
		}
	}
	return p
}

// IsPredominantlyChinese reports whether text is primarily Chinese (Han script
// without Japanese Kana or Korean Hangul dominance).
func (p ScriptProfile) IsPredominantlyChinese() bool {
	if p.Han == 0 || p.TotalLetters == 0 {
		return false
	}
	if p.JapaneseKana >= 2 || (p.JapaneseKana > 0 && float64(p.JapaneseKana)/float64(p.Han+p.JapaneseKana) >= 0.12) {
		return false
	}
	if p.Hangul >= 2 {
		return false
	}
	// Chinese technical/code UI often mixes English identifiers (e.g. "开启 Direct3D 11 渲染");
	// Han >= 35% of letters or Han >= 6 with more Han characters than English words signals Chinese prose.
	ratio := float64(p.Han) / float64(p.TotalLetters)
	return ratio >= 0.35
}
