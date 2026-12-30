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
	// MaxTranslateBlocks caps clustered blocks on full-desktop/webpage captures so
	// streaming translation stays fast, scannable, and immune to prompt bloat.
	MaxTranslateBlocks = 24
)

// TextBlock represents one semantic reading unit (paragraph, heading, button group,
// or card cell) clustered from OCR TextLines without bridging across column gutters.
type TextBlock struct {
	ID          int
	Text        string
	Rect        image.Rectangle
	SegRects    []image.Rectangle
	LineIndices []int
}

type lineSegment struct {
	text    string
	rect    image.Rectangle
	lineIdx int
	lineH   int
}

// GroupLinesIntoBlocks splits OCR lines across wide column gutters, clusters
// vertically adjacent lines into Gestalt reading paragraphs, orders them via
// column-aware recursive XY-cut, and consolidates dense full-page captures.
func GroupLinesIntoBlocks(lines []TextLine) []TextBlock {
	if len(lines) == 0 {
		return nil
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
		segRects  []image.Rectangle
		lineSet   map[int]struct{}
	}

	var accs []blockAccum
	for _, seg := range segs {
		bestIdx := -1
		bestGap := math.MaxFloat64

		for bi := range accs {
			b := &accs[bi]
			avgH := float64(b.lastLineH+seg.lineH) * 0.5
			if avgH < 6 {
				avgH = 12
			}
			minH := float64(min(b.lastLineH, seg.lineH))
			maxH := float64(max(b.lastLineH, seg.lineH))
			if minH <= 0 || maxH/minH > 1.55 {
				continue
			}

			gapY := float64(seg.rect.Min.Y - b.lastRect.Max.Y)
			if gapY < -minH*0.25 || gapY > max(10.0, avgH*0.88) {
				continue
			}

			if !segmentsShareColumn(b.rect, b.lastRect, seg.rect, avgH, gapY) {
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
			b.segRects = append(b.segRects, seg.rect)
			b.lineSet[seg.lineIdx] = struct{}{}
		} else {
			accs = append(accs, blockAccum{
				texts:     []string{seg.text},
				rect:      seg.rect,
				lastRect:  seg.rect,
				lastLineH: seg.lineH,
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
		blocks = append(blocks, TextBlock{
			Text:        txt,
			Rect:        a.rect,
			SegRects:    a.segRects,
			LineIndices: lineIdx,
		})
	}
	if len(blocks) == 0 {
		return nil
	}

	blocks = orderBlocksXYCut(blocks)
	if len(blocks) > MaxTranslateBlocks {
		blocks = consolidateBlocks(blocks, MaxTranslateBlocks)
	}
	for i := range blocks {
		blocks[i].ID = i + 1
	}
	return blocks
}

func splitLinesIntoColumnSegments(lines []TextLine) []lineSegment {
	var out []lineSegment
	for li, ln := range lines {
		if len(ln.Runes) == 0 || len(ln.Boxes) == 0 {
			continue
		}
		bounds := ln.Bounds()
		if bounds.Empty() {
			continue
		}
		lineH := max(1, bounds.Dy())
		gutter := math.Max(18.0, float64(lineH)*1.65)

		startIdx := -1
		segX0, segX1 := 0.0, 0.0
		flush := func(endIdx int) {
			if startIdx < 0 || endIdx <= startIdx {
				startIdx = -1
				return
			}
			txt := strings.TrimSpace(string(ln.Runes[startIdx:endIdx]))
			if txt != "" && segX1 > segX0 {
				rc := image.Rect(int(math.Floor(segX0)), bounds.Min.Y, int(math.Ceil(segX1)), bounds.Max.Y)
				if !rc.Empty() {
					out = append(out, lineSegment{
						text:    txt,
						rect:    rc,
						lineIdx: li,
						lineH:   lineH,
					})
				}
			}
			startIdx = -1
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
			if startIdx < 0 {
				startIdx = i
				segX0, segX1 = b.X0, b.X1
				continue
			}
			if b.X0-segX1 > gutter {
				flush(i)
				startIdx = i
				segX0, segX1 = b.X0, b.X1
			} else if b.X1 > segX1 {
				segX1 = b.X1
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

		out[bestIdx] = TextBlock{
			Text:        a.Text + "\n" + b.Text,
			Rect:        a.Rect.Union(b.Rect),
			SegRects:    append(slices.Clone(a.SegRects), b.SegRects...),
			LineIndices: mergedLines,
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
