package app

import (
	"fmt"
	"html"
	"image"
	"math"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf16"

	"github.com/egoist/mygo/ui"

	"koma/internal/canvas"
	"koma/internal/ocr"
)

// inPlacePatchStyle caches the lightweight sampled background/foreground colors and
// typical source line height for one OCR TextBlock in WeChat-style in-place cover mode.
type inPlacePatchStyle struct {
	Bg         ui.Color
	Fg         ui.Color
	Border     ui.Color
	LineHPx    float32
	IsDarkBg   bool
	HasSampled bool
}

// sampleInPlaceBlockStyles samples a simple median perimeter background color from
// srcImg around each clustered block so in-place cover patches blend naturally without
// retaining any image pointer or running heavy inpainting.
func sampleInPlaceBlockStyles(srcImg *image.RGBA, coordOffset image.Point, blocks []ocr.TextBlock, fallbackDark bool) []inPlacePatchStyle {
	out := make([]inPlacePatchStyle, len(blocks))
	for i, blk := range blocks {
		out[i] = sampleOneInPlaceBlockStyle(srcImg, coordOffset, blk, fallbackDark)
	}
	return out
}

func sampleOneInPlaceBlockStyle(srcImg *image.RGBA, coordOffset image.Point, blk ocr.TextBlock, fallbackDark bool) inPlacePatchStyle {
	lineH := estimateBlockLineHeightPx(blk)

	// Default clean neutral matte if srcImg is unavailable.
	bg := ui.RGB(246, 247, 249)
	if fallbackDark {
		bg = ui.RGB(28, 31, 38)
	}
	sampled := false

	if srcImg != nil && !srcImg.Bounds().Empty() {
		b := srcImg.Bounds()
		rc := blk.Rect.Sub(coordOffset)
		if !rc.Empty() {
			// Sample ~28 pixels along a 3px outer perimeter ring around the text block
			// and take per-channel median so adjacent UI strokes/text glyphs don't skew bg.
			var rs, gs, bs []uint8
			addPt := func(x, y int) {
				if x < b.Min.X {
					x = b.Min.X
				} else if x >= b.Max.X {
					x = b.Max.X - 1
				}
				if y < b.Min.Y {
					y = b.Min.Y
				} else if y >= b.Max.Y {
					y = b.Max.Y - 1
				}
				off := (y-b.Min.Y)*srcImg.Stride + (x-b.Min.X)*4
				if off >= 0 && off+3 < len(srcImg.Pix) {
					rs = append(rs, srcImg.Pix[off])
					gs = append(gs, srcImg.Pix[off+1])
					bs = append(bs, srcImg.Pix[off+2])
				}
			}

			pad := 3
			x0, x1 := rc.Min.X-pad, rc.Max.X+pad
			y0, y1 := rc.Min.Y-pad, rc.Max.Y+pad
			const steps = 8
			for s := 0; s <= steps; s++ {
				fx := x0 + (x1-x0)*s/steps
				addPt(fx, y0)
				addPt(fx, y1)
			}
			for s := 1; s < 4; s++ {
				fy := y0 + (y1-y0)*s/4
				addPt(x0, fy)
				addPt(x1, fy)
			}
			if len(rs) > 0 {
				slices.Sort(rs)
				slices.Sort(gs)
				slices.Sort(bs)
				mid := len(rs) / 2
				bg = ui.RGB(rs[mid], gs[mid], bs[mid])
				sampled = true
			}
		}
	}

	lum := (0.2126*float64(bg.R) + 0.7152*float64(bg.G) + 0.0722*float64(bg.B)) / 255.0
	isDark := lum < 0.50
	fg := ui.Hex("#141416")
	border := ui.RGBA(0, 0, 0, 0.08)
	if isDark {
		fg = ui.Hex("#F5F5F7")
		border = ui.RGBA(255, 255, 255, 0.11)
	}
	return inPlacePatchStyle{
		Bg:         bg,
		Fg:         fg,
		Border:     border,
		LineHPx:    lineH,
		IsDarkBg:   isDark,
		HasSampled: sampled,
	}
}

func estimateBlockLineHeightPx(blk ocr.TextBlock) float32 {
	var lineH float32
	if blk.MedianLineH > 0 {
		lineH = float32(blk.MedianLineH)
	} else if len(blk.SegRects) > 0 {
		hs := make([]int, 0, len(blk.SegRects))
		for _, sr := range blk.SegRects {
			if d := sr.Dy(); d > 0 {
				hs = append(hs, d)
			}
		}
		if len(hs) > 0 {
			slices.Sort(hs)
			lineH = float32(hs[len(hs)/2])
		}
	}
	if lineH <= 0 {
		lineH = float32(blk.Rect.Dy())
	}

	// Sanity guard against vertically fused or DBNet-unclipped single-line OCR boxes
	// (e.g. a 23-37px box around 10-14px sidebar/list text): compare against typical
	// single-line glyph width (~0.52*F for Latin, ~1.0*F for CJK). Checking from >=4
	// runes catches short bloated labels ("Filter", "Large", "Wide", "Guides") while
	// normalizing by line count prevents wrapped prose paragraphs from shrinking!
	trimmed := strings.TrimSpace(blk.Text)
	lineCnt := max(1, len(blk.SegRects))
	runesPerLine := float32(len([]rune(trimmed))) / float32(lineCnt)
	if runesPerLine >= 4 && blk.Rect.Dx() > 0 {
		avgCharW := float32(blk.Rect.Dx()) / runesPerLine
		widthScale := float32(2.15)
		targetScale := float32(1.85)
		if hasCJKRunes(trimmed) {
			widthScale = 1.45
			targetScale = 1.15
		}
		maxPlausible := clamp32(avgCharW*widthScale, 11, 44)
		if lineH > maxPlausible*1.22 {
			lineH = clamp32(avgCharW*targetScale, 10, 38)
		}
	}
	// For multi-line wrapped prose blocks, line-to-line center pitch is far more
	// stable than individual TightenRectToInk box heights (which jitter by ±4px
	// depending on ascenders/descenders). Anchor lineH near pitch*0.64 (~1/1.55
	// typical web line-height) so consecutive paragraphs share one uniform font size.
	if len(blk.SegRects) >= 2 {
		var pitches []int
		for i := 0; i+1 < len(blk.SegRects); i++ {
			midA := (blk.SegRects[i].Min.Y + blk.SegRects[i].Max.Y) / 2
			midB := (blk.SegRects[i+1].Min.Y + blk.SegRects[i+1].Max.Y) / 2
			if d := midB - midA; d >= 11 && d <= 64 {
				pitches = append(pitches, d)
			}
		}
		if len(pitches) > 0 {
			slices.Sort(pitches)
			pitch := float32(pitches[len(pitches)/2])
			estFromPitch := clamp32(pitch*0.64, 12, 34)
			lineH = clamp32(lineH, estFromPitch*0.92, estFromPitch*1.08)
		}
	}
	return clamp32(lineH, 10, 44)
}

func hasCJKRunes(s string) bool {
	for _, r := range s {
		if unicode.In(r, unicode.Han, unicode.Hiragana, unicode.Katakana, unicode.Hangul) {
			return true
		}
	}
	return false
}

type inPlaceBlockLayout struct {
	idx        int
	rect       ui.Rect // Full background cover patch (erases all original ink)
	textRect   ui.Rect // Non-overlapping vertical text slot inside/matching rect
	text       string
	span       ui.Span
	textW      float32
	textH      float32
	padX       float32
	padY       float32
	singleLine bool
	style      inPlacePatchStyle
	loaded     bool
}

type inPlaceTextMeasurer func(maxW float32, text string, size float32, weight int) (w, h float32)

// computeInPlaceLayouts resolves cover-patch rectangles, column-smoothed font sizes,
// and collision-safe heights in DIP space. Shared by both on-screen Painter rendering
// and offline exported-image baking so exported PNGs match screen typography.
func computeInPlaceLayouts(
	ts *translateState,
	fallbackDark bool,
	regionDip ui.Rect,
	ox, oy, sx, sy float32,
	measure inPlaceTextMeasurer,
) []inPlaceBlockLayout {
	if ts == nil || len(ts.Blocks) == 0 {
		return nil
	}

	// Precompute raw DIP rects with height-proportional padding so dense 10px lists
	// (e.g. Hacker News) retain crisp row separation while headings still cover fully.
	rawRects := make([]ui.Rect, len(ts.Blocks))
	for bi, blk := range ts.Blocks {
		blkHDip := float32(blk.Rect.Dy()) * sy
		coverPadX := clamp32(blkHDip*0.18, 2.0, 3.5)
		coverPadY := clamp32(blkHDip*0.10, 0.8, 2.0)
		rawRects[bi] = clampRectInside(ui.Rect{
			X: ox + float32(blk.Rect.Min.X)*sx - coverPadX,
			Y: oy + float32(blk.Rect.Min.Y)*sy - coverPadY,
			W: float32(blk.Rect.Dx())*sx + coverPadX*2,
			H: float32(blk.Rect.Dy())*sy + coverPadY*2,
		}, regionDip)
	}

	type candidate struct {
		idx      int
		blk      ocr.TextBlock
		rect     ui.Rect
		style    inPlacePatchStyle
		txText   string
		padX     float32
		padY     float32
		minFont  float32
		isSingle bool
		effLineH float32
		baseSize float32
	}

	cands := make([]candidate, 0, len(ts.Blocks))
	for bi, blk := range ts.Blocks {
		var style inPlacePatchStyle
		if bi < len(ts.InPlaceStyles) {
			style = ts.InPlaceStyles[bi]
		} else {
			style = sampleOneInPlaceBlockStyle(nil, image.Point{}, blk, fallbackDark)
		}

		r := rawRects[bi]
		if r.W < 6 || r.H < 6 {
			continue
		}

		txText := ""
		if ts.MatchedMarkers && bi < len(ts.Translated) {
			txText = strings.TrimSpace(ts.Translated[bi])
		} else if !ts.MatchedMarkers && bi == 0 && strings.TrimSpace(ts.RawFallback) != "" {
			txText = strings.TrimSpace(ts.RawFallback)
		}

		// Keep original crisp pixels untouched when the source block is pure code,
		// a filename/path/URL/domain, a pure number/hash, or unchanged by translation.
		if shouldSkipInPlaceTranslation(blk.Text) {
			continue
		}
		if txText != "" && strings.EqualFold(txText, strings.TrimSpace(blk.Text)) {
			continue
		}

		lineHDip := style.LineHPx * sy
		blkHDip := float32(blk.Rect.Dy()) * sy
		// A block with a single OCR line segment is always single-line even when DBNet
		// vertical unclip padding inflated blkHDip above the width-clamped lineHDip.
		isSingle := len(blk.SegRects) == 1 || (len(blk.SegRects) == 0 && blkHDip <= lineHDip*1.95)
		effLineH := min(lineHDip, blkHDip)

		padX := clamp32(r.W*0.025, 2.0, 5.5)
		padY := clamp32(r.H*0.04, 1.0, 3.0)
		isCJKTx := hasCJKRunes(txText)
		minFont := float32(9.5)
		if isCJKTx {
			minFont = 10.5
		}
		if isSingle && blkHDip <= 16 {
			padY = clamp32(r.H*0.03, 0.5, 1.2)
			minFont = 8.5
		}
		// TightenRectToInk trims Latin OCR boxes down to tight ink height (~0.75-0.88x
		// of CSS font-size), whereas CJK glyphs occupy a compact square em-box with taller
		// DirectWrite line-box leading. Scale CJK target size cleanly to match the source
		// optical height instead of double-shrinking English -> Chinese text.
		sizeRatio := float32(0.84)
		if isCJKTx {
			sizeRatio = 0.92
			// Latin lines without descenders (e.g. "Code", "Using the Fetch API", ALL CAPS)
			// tighten shorter (~0.72x CSS font-size), so give a modest optical boost when
			// not on ultra-dense 10px lists.
			if isSingle && blkHDip >= 15 && !hasLatinDescender(blk.Text) {
				sizeRatio = 0.97
			}
		}
		baseSize := clamp32(effLineH*sizeRatio, minFont, 32)

		cands = append(cands, candidate{
			idx:      bi,
			blk:      blk,
			rect:     r,
			style:    style,
			txText:   txText,
			padX:     padX,
			padY:     padY,
			minFont:  minFont,
			isSingle: isSingle,
			effLineH: effLineH,
			baseSize: baseSize,
		})
	}

	// Same-column unimodal font-size smoothing: eliminates random DBNet box-height
	// spikes on uniform table/sidebar columns (e.g. GitHub "3周前" / "17小时前" jumping
	// larger than sibling rows), while leaving headings and bimodal title+metadata lists
	// (e.g. Hacker News) completely intact via a >=65% unimodal peer consensus check.
	if len(cands) >= 3 {
		rawSizes := make([]float32, len(cands))
		for i, c := range cands {
			rawSizes[i] = c.baseSize
		}
		var peers []float32
		for i := range cands {
			ci := &cands[i]
			si := rawSizes[i]
			cyi := ci.rect.Y + ci.rect.H*0.5
			riRight := ci.rect.X + ci.rect.W

			peers = peers[:0]
			for j := range cands {
				cj := &cands[j]
				sj := rawSizes[j]
				// Keep single-line labels/headings separate from multi-line prose paragraphs,
				// and cap peer ratio at 1.60x so H1/H2 headings are never flattened to body
				// size while noisy single-line table/sidebar outliers still smooth cleanly.
				if ci.isSingle != cj.isSingle {
					continue
				}
				if max(si, sj)/max(float32(1), min(si, sj)) > 1.60 {
					continue
				}
				cyj := cj.rect.Y + cj.rect.H*0.5
				if math.Abs(float64(cyj-cyi)) > 360 {
					continue
				}
				rjRight := cj.rect.X + cj.rect.W
				aligned := rectsOverlapHoriz(ci.rect, cj.rect) ||
					math.Abs(float64(ci.rect.X-cj.rect.X)) <= 28 ||
					math.Abs(float64(riRight-rjRight)) <= 28
				if !aligned {
					continue
				}
				peers = append(peers, sj)
			}
			if len(peers) < 3 {
				continue
			}
			slices.Sort(peers)
			med := peers[len(peers)/2]
			inBand := 0
			for _, v := range peers {
				if v >= med*0.85 && v <= med*1.15 {
					inBand++
				}
			}
			if float64(inBand)/float64(len(peers)) >= 0.65 {
				ci.baseSize = clamp32(si, max(ci.minFont, med*0.92), min(float32(32), med*1.08))
			}
		}
	}

	layouts := make([]inPlaceBlockLayout, 0, len(cands))
	for _, c := range cands {
		r := c.rect
		lay := inPlaceBlockLayout{
			idx:        c.idx,
			rect:       r,
			text:       c.txText,
			padX:       c.padX,
			padY:       c.padY,
			singleLine: c.isSingle,
			style:      c.style,
			loaded:     c.txText != "",
		}

		if c.txText != "" {
			weight := 450
			if c.isSingle && c.baseSize >= 21.0 && len([]rune(c.blk.Text)) <= 60 {
				weight = 650
			} else if c.isSingle && c.baseSize >= 18.0 && len([]rune(c.blk.Text)) <= 48 {
				weight = 500
			}

			innerW := max(float32(20), r.W-c.padX*2)
			span := ui.Span{Text: c.txText, Size: c.baseSize, Weight: weight, Color: c.style.Fg}
			tw, th := measure(innerW, span.Text, span.Size, span.Weight)
			_, oneLineH := measure(1e6, "测", span.Size, span.Weight)
			if oneLineH < span.Size {
				oneLineH = span.Size * 1.25
			}

			// For single-line labels that wrapped horizontally, try modest rightward expansion
			// into empty neighbor space FIRST before shrinking the font size, leaving room
			// for any icon sitting just left of the neighbor column!
			if c.isSingle && th > oneLineH*1.35 {
				maxRight := regionDip.X + regionDip.W - 4
				for oi, other := range rawRects {
					if oi == c.idx || other.W <= 0 {
						continue
					}
					if other.X >= r.X+r.W-2 && other.Y < r.Y+r.H && other.Y+other.H > r.Y {
						maxRight = min(maxRight, other.X-20)
					}
				}
				availW := maxRight - r.X
				desiredW := min(availW, max(r.W, min(r.W*1.40, r.W+56)))
				if desiredW > r.W+4 {
					newInner := max(float32(20), desiredW-c.padX*2)
					tw2, th2 := measure(newInner, span.Text, span.Size, span.Weight)
					if th2 < th {
						r.W = min(desiredW, max(r.W, tw2+c.padX*2+4))
						innerW = max(float32(20), r.W-c.padX*2)
						tw, th = tw2, th2
					}
				}
			}

			// Compute vertical fit budget:
			// - Single-line CJK blocks should NOT shrink just because DirectWrite's line-box
			//   leading (~1.33x em) is 2-3px taller than the ink-tightened Latin OCR box;
			//   shrink only if the label actually wrapped onto multiple lines!
			// - Multi-line blocks get a small leading slack (0.28 * oneLineH) so 2-line CJK
			//   paragraphs keep full readable size inside 2-line English boxes.
			fitsBox := func(curH, lineH float32) bool {
				if c.isSingle {
					return curH <= lineH*1.35
				}
				return curH <= r.H-c.padY*2+lineH*0.28
			}

			for _, scale := range []float32{0.90, 0.82, 0.74, 0.66} {
				if fitsBox(th, oneLineH) {
					break
				}
				nextSz := max(c.minFont, c.baseSize*scale)
				if nextSz >= span.Size-0.2 {
					break
				}
				span.Size = nextSz
				tw, th = measure(innerW, span.Text, span.Size, span.Weight)
				_, oneLineH = measure(1e6, "测", span.Size, span.Weight)
				if oneLineH < span.Size {
					oneLineH = span.Size * 1.25
				}
			}

			// Expand patch height slightly if needed so translated lines never get sliced off
			// (vertical collision guard below trims any extra expansion against lower neighbors).
			if needH := th + c.padY*2; needH > r.H {
				maxH := max(r.H, regionDip.Y+regionDip.H-r.Y-3)
				r.H = min(needH, maxH)
			}

			lay.rect = clampRectInside(r, regionDip)
			lay.textRect = lay.rect
			lay.span = span
			lay.textW = tw
			lay.textH = th
		} else {
			lay.textRect = lay.rect
		}

		layouts = append(layouts, lay)
	}

	// Vertical separation pass:
	// 1) Trim EXTRA expanded height above a block's original OCR box when it collides below.
	// 2) If two dense single-line rows (e.g. Hacker News title + metadata) already had
	//    overlapping DBNet boxes, keep their full cover patches (Pass 1) while splitting
	//    their text slots cleanly at the vertical midpoint so text glyphs never collide!
	for i := range layouts {
		for j := i + 1; j < len(layouts); j++ {
			a, b := &layouts[i], &layouts[j]
			if !rectsOverlapHoriz(a.rect, b.rect) {
				continue
			}
			// Ensure upper/lower ordering by Y.
			upper, lower := a, b
			if b.rect.Y < a.rect.Y {
				upper, lower = b, a
			}
			origH := rawRects[upper.idx].H
			if upper.rect.H > origH+0.5 && upper.rect.Y+upper.rect.H > lower.rect.Y-2 {
				gapH := max(origH, lower.rect.Y-2-upper.rect.Y)
				if gapH < upper.rect.H {
					upper.rect.H = gapH
					upper.textRect.H = min(upper.textRect.H, gapH)
					minSz := float32(9.5)
					if upper.singleLine && origH <= 16 {
						minSz = 8.5
					}
					if upper.loaded && upper.textH > gapH-upper.padY*2 && upper.span.Size > minSz {
						innerW := max(float32(16), upper.rect.W-upper.padX*2)
						for upper.span.Size > minSz {
							upper.span.Size = max(minSz, upper.span.Size-1.0)
							upper.textW, upper.textH = measure(innerW, upper.span.Text, upper.span.Size, upper.span.Weight)
							if upper.textH <= gapH-upper.padY*2 {
								break
							}
						}
					}
				}
			}

			// Split overlapping text slots cleanly between stacked dense rows using their
			// original OCR box centers so expanded cover height never skews the split line.
			uBot := upper.textRect.Y + upper.textRect.H
			lTop := lower.textRect.Y
			if uBot > lTop-1.0 && upper.singleLine && lower.singleLine {
				origU := rawRects[upper.idx]
				origL := rawRects[lower.idx]
				uMid := origU.Y + origU.H*0.5
				lMid := origL.Y + origL.H*0.5
				if lMid-uMid >= 5 {
					splitY := (uMid + lMid) * 0.5
					newUH := max(float32(7.5), splitY-upper.textRect.Y-0.5)
					newLTop := min(lower.textRect.Y+lower.textRect.H-7.5, splitY+0.5)
					newLH := max(float32(7.5), lower.textRect.Y+lower.textRect.H-newLTop)
					upper.textRect.H = newUH
					lower.textRect.Y = newLTop
					lower.textRect.H = newLH
					shrinkToSlot := func(lay *inPlaceBlockLayout) {
						if !lay.loaded {
							return
						}
						innerW := max(float32(16), lay.textRect.W-lay.padX*2)
						// DirectWrite CJK line-box height (~1.33x em) includes ~22% blank top/bottom
						// leading, so allowing textH <= slotH*1.12 keeps actual glyph ink comfortably
						// separated while preventing dense lists from collapsing into tiny ants.
						availH := max(float32(8.0), lay.textRect.H*1.12)
						for lay.textH > availH && lay.span.Size > 7.5 {
							lay.span.Size = max(float32(7.5), lay.span.Size-0.6)
							lay.textW, lay.textH = measure(innerW, lay.span.Text, lay.span.Size, lay.span.Weight)
						}
					}
					shrinkToSlot(upper)
					shrinkToSlot(lower)
				}
			}
		}
	}

	return layouts
}

// drawInPlaceTranslations paints WeChat-style simple background-covered translated text
// blocks directly in place over the screenshot region. While waiting for a slow/thinking
// LLM's first token, it preserves full legibility of the original screenshot underneath
// a calm optical shimmer aura and top progress hairline, then reveals each block smoothly
// as streamed translations arrive.
func (s *liveTextState) drawInPlaceTranslations(pt *ui.Painter, regionDip ui.Rect, ox, oy, sx, sy float32, reduceMotion bool) {
	ts := &s.tx
	if !ts.Active || ts.Peeking || len(ts.Blocks) == 0 {
		return
	}

	// If translation hasn't started or failed with no text, leave original image untouched.
	if ts.NotConfigured || (ts.ErrMsg != "" && !ts.HasTranslatedText()) {
		return
	}

	isBusy := ts.Loading || ts.Streaming

	// Phase 1 (waiting / thinking before first token): keep the original screenshot 100%
	// readable instead of covering the screen with opaque gray boxes for 5-15 seconds.
	if isBusy && !ts.HasTranslatedText() {
		drawTranslateWaitingAura(pt, regionDip, s.DarkBg, ts.Thinking, reduceMotion, ts.StartedAt)

		// Soft translucent accent whisper over recognized text blocks so the user sees
		// which regions are queued while still able to read the original page cleanly.
		tint := ui.Hex("#2667F5")
		if ts.Thinking {
			tint = ui.Hex("#6366F1")
		} else if s.DarkBg {
			tint = ui.Hex("#93C5FD")
		}
		cycle := float64(0)
		if !reduceMotion {
			started := ts.StartedAt
			if started.IsZero() {
				started = time.Now()
			}
			cycle = math.Mod(float64(time.Since(started))/float64(translateShimmerPeriod), 1.0)
		}
		for _, blk := range ts.Blocks {
			if shouldSkipInPlaceTranslation(blk.Text) {
				continue
			}
			r := clampRectInside(ui.Rect{
				X: ox + float32(blk.Rect.Min.X)*sx - 2,
				Y: oy + float32(blk.Rect.Min.Y)*sy - 1,
				W: float32(blk.Rect.Dx())*sx + 4,
				H: float32(blk.Rect.Dy())*sy + 2,
			}, regionDip)
			if r.W < 6 || r.H < 6 {
				continue
			}
			rad := clamp32(min(r.W, r.H)*0.20, 2.5, 5.5)
			alpha := float32(0.09)
			if !reduceMotion && regionDip.H > 1 {
				relY := float64(clamp32((r.Y-regionDip.Y)/regionDip.H, 0, 1))
				wave := float32(0.5 + 0.5*math.Sin((cycle-relY*0.65)*2.0*math.Pi))
				alpha = 0.055 + 0.085*wave
			}
			pt.Fill(r, tint.Alpha(alpha), rad)
		}

		drawInPlaceProgressHairline(pt, regionDip, 0, s.DarkBg, ts.Thinking, reduceMotion, ts.StartedAt)
		return
	}

	layouts := computeInPlaceLayouts(ts, s.DarkBg, regionDip, ox, oy, sx, sy, func(maxW float32, text string, size float32, weight int) (float32, float32) {
		return pt.MeasureText(maxW, ui.Span{Text: text, Size: size, Weight: weight})
	})

	hovIdx := ts.HoveredBlock
	accentRim := ui.Hex("#1A56DB").Alpha(0.90)
	if s.DarkBg {
		accentRim = ui.Hex("#7FB0FF").Alpha(0.95)
	}

	const revealDuration = 220 * time.Millisecond
	now := time.Now()
	anyRevealing := false
	blockReveal := func(idx int) float32 {
		if reduceMotion || idx < 0 || idx >= len(ts.blockRevealAt) || ts.blockRevealAt[idx].IsZero() {
			return 1
		}
		dt := now.Sub(ts.blockRevealAt[idx])
		if dt <= 0 {
			anyRevealing = true
			return 0
		}
		if dt >= revealDuration {
			return 1
		}
		anyRevealing = true
		u := float32(dt) / float32(revealDuration)
		inv := 1 - u
		return 1 - inv*inv*inv
	}

	// Pass 1: Paint ALL background cover patches first so adjacent overlapping OCR
	// boxes (common on dense lists like Hacker News) never erase each other's text.
	// Unloaded trailing blocks during streaming stay softly translucent so original text
	// remains faintly visible until each translated block lands; newly arrived blocks
	// solidify smoothly over 220ms.
	for _, lay := range layouts {
		r := lay.rect
		rad := clamp32(min(r.W, r.H)*0.18, 2.0, 6.0)
		if lay.loaded {
			p := blockReveal(lay.idx)
			bgAlpha := p
			if isBusy {
				bgAlpha = 0.52 + 0.48*p
			}
			if bgAlpha >= 0.999 {
				pt.Fill(r, lay.style.Bg, rad)
			} else if bgAlpha > 0.01 {
				pt.Fill(r, lay.style.Bg.Alpha(bgAlpha), rad)
			}
		} else {
			pt.Fill(r, lay.style.Bg.Alpha(0.52), rad)
			pt.Stroke(r, lay.style.Border, rad, 1.0)
		}
	}

	// Pass 2: Paint ALL translated text (and live shimmer on remaining blocks) on top.
	hasUnloaded := false
	shimmerCycle := float64(0)
	if !reduceMotion && isBusy {
		shimmerCycle = math.Mod(float64(now.UnixMilli())/float64(translateShimmerPeriod.Milliseconds()), 1.0)
	}
	for i, lay := range layouts {
		r := lay.rect
		rad := clamp32(min(r.W, r.H)*0.18, 2.0, 6.0)
		if lay.loaded {
			p := blockReveal(lay.idx)
			if p <= 0.02 {
				continue
			}
			tr := lay.textRect
			if tr.W <= 0 || tr.H <= 0 {
				tr = r
			}
			innerW := max(float32(12), tr.W-lay.padX*2)
			tx := tr.X + lay.padX
			ty := tr.Y + lay.padY
			clipR := r
			if lay.singleLine {
				ty = tr.Y + (tr.H-lay.textH)*0.5
				// Ensure single-line ascenders/descenders shifted by vertical slot splitting
				// are never sliced horizontally by r's top/bottom edge while keeping horizontal clip.
				cTop := min(r.Y, ty-1)
				cBot := max(r.Y+r.H, ty+lay.textH+1)
				clipR = ui.Rect{X: r.X, Y: cTop, W: r.W, H: cBot - cTop}
			}
			span := lay.span
			if p < 0.999 {
				ty += (1 - p) * 2.5
				span.Color = span.Color.Alpha(p)
			}
			pt.Clip(clipR, rad, func() {
				pt.RichText(tx, ty, innerW, span)
			})
			if lay.idx == hovIdx {
				pt.Stroke(r, accentRim, rad, 1.5)
			}
		} else if isBusy {
			hasUnloaded = true
			// Glide a gentle full-box diagonal shimmer across the translucent frost
			// (avoiding a narrow mid-height bar that looks like a strikethrough over original text).
			if !reduceMotion && r.W > 14 {
				phase := math.Mod(shimmerCycle-float64(i%6)*0.12, 1.0)
				if phase < 0 {
					phase += 1.0
				}
				sw := float32(phase * phase * (3 - 2*phase))
				center := -0.25 + sw*1.50
				const hw float32 = 0.28
				p0, p4 := clamp32(center-hw, 0, 1), clamp32(center+hw, 0, 1)
				if p4 > p0+0.01 {
					pt.FillGradient(r, ui.LinearGradient{
						Angle: 105,
						Oklab: true,
						Stops: []ui.GradientStop{
							{Color: ui.Transparent, At: p0},
							{Color: accentRim.Alpha(0.18), At: clamp32(center, 0, 1)},
							{Color: ui.Transparent, At: p4},
						},
					}, rad)
				}
			}
		}
	}

	if isBusy {
		drawInPlaceProgressHairline(pt, regionDip, ts.ProgressFraction(), s.DarkBg, ts.Thinking, reduceMotion, ts.StartedAt)
	}
	if !reduceMotion {
		if anyRevealing {
			pt.After(16 * time.Millisecond)
		} else if isBusy && hasUnloaded {
			pt.After(33 * time.Millisecond)
		}
	}
}

func shouldBakeInPlaceTranslations(s *liveTextState) bool {
	return s != nil && s.Active && s.tx.Active && s.tx.InPlace && s.tx.MatchedMarkers && !s.tx.Peeking && s.tx.HasTranslatedText()
}

// sanitizeXMLText strips XML 1.0 illegal control runes so an unexpected control byte
// from an LLM response never causes ui.ParseSVG to fail and drop baked translations.
func sanitizeXMLText(s string) string {
	return strings.Map(func(r rune) rune {
		if (r < 0x20 && r != '\t' && r != '\n' && r != '\r') || r == 0x7F || r == 0xFFFE || r == 0xFFFF {
			return -1
		}
		return r
	}, s)
}

// BakeInPlaceTranslations renders active WeChat-style in-place cover patches and
// translated text directly onto a cloned copy of base for Clipboard Copy, Save, and Pin.
// origin is the top-left pixel origin of base inside the OCR/block coordinate space
// (selectionPxRect.Min in Overlay; image.Point{} in Studio).
func BakeInPlaceTranslations(base *image.RGBA, origin image.Point, pxScale float32, ts *translateState, fallbackDark bool) *image.RGBA {
	if base == nil || ts == nil || !ts.Active || !ts.InPlace || !ts.MatchedMarkers || ts.Peeking || !ts.HasTranslatedText() || len(ts.Blocks) == 0 {
		return base
	}
	w, h := base.Bounds().Dx(), base.Bounds().Dy()
	if w <= 0 || h <= 0 {
		return base
	}
	scale := pxScale
	if scale <= 0 {
		scale = 1
	}

	regionDip := ui.Rect{X: 0, Y: 0, W: float32(w) / scale, H: float32(h) / scale}
	ox := -float32(origin.X) / scale
	oy := -float32(origin.Y) / scale
	invScale := 1.0 / scale

	layouts := computeInPlaceLayouts(ts, fallbackDark, regionDip, ox, oy, invScale, invScale, func(maxW float32, text string, size float32, weight int) (float32, float32) {
		return ui.ShapeText(text, ui.Font{Size: size, Weight: weight}, maxW).Size()
	})

	loadedCount := 0
	for _, lay := range layouts {
		if lay.loaded {
			loadedCount++
		}
	}
	if loadedCount == 0 {
		return base
	}

	fontFam := canvas.SVGTextFontFamily("")
	var sb strings.Builder
	sb.Grow(loadedCount * 320)
	fmt.Fprintf(&sb, `<svg xmlns="http://www.w3.org/2000/svg" width="%d" height="%d" viewBox="0 0 %d %d">`, w, h, w, h)

	// Define per-block clip paths matching drawInPlaceTranslations so long unbroken tokens
	// and descenders can never spill outside their cover patch onto adjacent UI rows.
	sb.WriteString(`<defs>`)
	for i, lay := range layouts {
		if !lay.loaded {
			continue
		}
		r := lay.rect
		tr := lay.textRect
		if tr.W <= 0 || tr.H <= 0 {
			tr = r
		}
		clipR := r
		if lay.singleLine {
			ty := tr.Y + (tr.H-lay.textH)*0.5
			cTop := min(r.Y, ty-1)
			cBot := max(r.Y+r.H, ty+lay.textH+1)
			clipR = ui.Rect{X: r.X, Y: cTop, W: r.W, H: cBot - cTop}
		}
		rad := clamp32(min(r.W, r.H)*0.18, 2.0, 6.0)
		fmt.Fprintf(&sb, `<clipPath id="txc%d"><rect x="%.1f" y="%.1f" width="%.1f" height="%.1f" rx="%.1f"/></clipPath>`,
			i, clipR.X*scale, clipR.Y*scale, clipR.W*scale, clipR.H*scale, rad*scale)
	}
	sb.WriteString(`</defs>`)

	// Pass 1: Opaque background cover patches
	for _, lay := range layouts {
		if !lay.loaded {
			continue
		}
		r := lay.rect
		rad := clamp32(min(r.W, r.H)*0.18, 2.0, 6.0)
		fmt.Fprintf(&sb, `<rect x="%.1f" y="%.1f" width="%.1f" height="%.1f" rx="%.1f" fill="#%02x%02x%02x"/>`,
			r.X*scale, r.Y*scale, r.W*scale, r.H*scale, rad*scale,
			lay.style.Bg.R, lay.style.Bg.G, lay.style.Bg.B)
	}

	// Pass 2: Wrapped translated text shaped with the exact same DirectWrite/CoreText engine
	for i, lay := range layouts {
		if !lay.loaded {
			continue
		}
		r := lay.textRect
		if r.W <= 0 || r.H <= 0 {
			r = lay.rect
		}
		innerW := max(float32(12), r.W-lay.padX*2)
		tx := r.X + lay.padX
		ty := r.Y + lay.padY
		if lay.singleLine {
			ty = r.Y + (r.H-lay.textH)*0.5
		}
		cleanText := sanitizeXMLText(lay.text)
		if strings.TrimSpace(cleanText) == "" {
			continue
		}
		shaped := ui.ShapeText(cleanText, ui.Font{Size: lay.span.Size, Weight: lay.span.Weight}, innerW)
		u16 := utf16.Encode([]rune(cleanText))
		fgHex := fmt.Sprintf("#%02x%02x%02x", lay.style.Fg.R, lay.style.Fg.G, lay.style.Fg.B)
		fsPx := lay.span.Size * scale
		fmt.Fprintf(&sb, `<g clip-path="url(#txc%d)">`, i)
		for li, ln := range shaped.Lines() {
			start := max(0, min(len(u16), ln.Start))
			end := max(start, min(len(u16), ln.End))
			if start >= end {
				continue
			}
			lineStr := strings.TrimRight(string(utf16.Decode(u16[start:end])), "\r\n")
			if strings.TrimSpace(lineStr) == "" {
				continue
			}
			// Guard against trailing multi-line overflow past patch bottom edge.
			if !lay.singleLine && li > 0 && ty+ln.Baseline+ln.Descent > r.Y+r.H+1.5 {
				break
			}
			fmt.Fprintf(&sb, `<text x="%.1f" y="%.1f" fill="%s" font-family="%s" font-size="%.1f" font-weight="%d" dominant-baseline="alphabetic">%s</text>`,
				(tx+ln.Rect.X)*scale, (ty+ln.Baseline)*scale, fgHex, fontFam, fsPx, lay.span.Weight, html.EscapeString(lineStr))
		}
		sb.WriteString(`</g>`)
	}
	sb.WriteString(`</svg>`)

	out := canvas.CloneRGBA(base)
	canvas.BlendSVGOverlay(out, []byte(sb.String()))
	return out
}

func clampRectInside(r, bounds ui.Rect) ui.Rect {
	if bounds.W <= 0 || bounds.H <= 0 {
		return r
	}
	x0 := clamp32(r.X, bounds.X+1, max(bounds.X+1, bounds.X+bounds.W-2))
	y0 := clamp32(r.Y, bounds.Y+1, max(bounds.Y+1, bounds.Y+bounds.H-2))
	x1 := clamp32(r.X+r.W, x0+1, bounds.X+bounds.W-1)
	y1 := clamp32(r.Y+r.H, y0+1, bounds.Y+bounds.H-1)
	return ui.Rect{X: x0, Y: y0, W: x1 - x0, H: y1 - y0}
}

func rectsOverlapHoriz(a, b ui.Rect) bool {
	ov := min(a.X+a.W, b.X+b.W) - max(a.X, b.X)
	return ov > 4
}

// shouldSkipInPlaceTranslation leaves non-prose code, filenames, paths, URLs, and
// short directory/identifier tokens untouched so developer pages (GitHub, MDN) keep
// their authentic filenames and syntax-highlighted code blocks intact.
func shouldSkipInPlaceTranslation(raw string) bool {
	s := strings.TrimSpace(raw)
	if s == "" {
		return true
	}
	// Pure numbers / counts / symbols without letters (e.g. "138.7k", "962", "5k+")
	letters := 0
	for _, r := range s {
		if unicode.IsLetter(r) {
			letters++
		}
	}
	if letters == 0 {
		return true
	}
	// Single-token technical identifiers (no spaces): dotfiles, paths, URLs, filenames, short dirs, short CamelCase
	if !strings.ContainsAny(s, " \t\n") {
		if strings.HasPrefix(s, ".") || strings.Contains(s, "://") || strings.Contains(s, "_") || strings.Contains(s, "/") {
			return true
		}
		if hasKnownCodeOrDomainExt(s) || strings.Contains(s, "()") {
			return true
		}
		// Short lowercase directory/repo names like "api", "doc", "lib", "misc", "src", "test", "go"
		if len(s) <= 4 && s == strings.ToLower(s) {
			return true
		}
		// Short pure-alnum CamelCase API identifiers like "DeferredRequestInit", "RequestInit", "XMLHttpRequest"
		// (bounded to <= 22 chars with zero punctuation so long English sentences whose spaces
		// were dropped by OCR are never mistaken for code identifiers).
		if len(s) <= 22 && isPureASCIIAlphaNum(s) {
			hasLower, hasInnerUpper := false, false
			for i, r := range s {
				if unicode.IsLower(r) {
					hasLower = true
				} else if i > 0 && unicode.IsUpper(r) && hasLower {
					hasInnerUpper = true
					break
				}
			}
			if hasInnerUpper {
				return true
			}
		}
	} else {
		// Handle OCR-icon-prefixed filenames like "M CONTRIBUTING.md" or "1 codereview.cfg"
		fields := strings.Fields(s)
		if len(fields) == 2 && len([]rune(fields[0])) <= 2 && hasKnownCodeOrDomainExt(fields[1]) {
			return true
		}
	}
	// Obvious code statements inside code blocks (JS/Go/Python/C)
	if strings.Contains(s, "=>") || strings.Contains(s, "===") || strings.Contains(s, "!==") ||
		strings.Contains(s, "console.") || (strings.HasPrefix(s, "async") && strings.Contains(s, "(")) ||
		strings.HasPrefix(s, "const ") || strings.HasPrefix(s, "let ") || strings.HasPrefix(s, "var ") ||
		strings.HasPrefix(s, "if (") || strings.HasPrefix(s, "if(") || strings.HasPrefix(s, "throw ") ||
		strings.HasPrefix(s, "} catch") || strings.Contains(s, "catch (") || strings.Contains(s, "catch(") ||
		strings.HasPrefix(s, "func ") || strings.HasPrefix(s, "return ") ||
		(strings.HasSuffix(s, ";") && (strings.Contains(s, "=") || strings.Contains(s, "("))) {
		return true
	}
	return false
}

func hasKnownCodeOrDomainExt(tok string) bool {
	dot := strings.LastIndexByte(tok, '.')
	if dot <= 0 || dot >= len(tok)-1 {
		return false
	}
	ext := strings.ToLower(tok[dot+1:])
	switch ext {
	case "md", "go", "js", "ts", "tsx", "jsx", "py", "rs", "c", "h", "cpp", "json", "yaml", "yml", "toml", "cfg", "env", "txt", "sh", "bat", "css", "html", "xml", "dev", "com", "org", "io", "net", "cn":
		return true
	}
	return false
}

func isPureASCIIAlphaNum(s string) bool {
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9')) {
			return false
		}
	}
	return len(s) > 0
}

func hasLatinDescender(s string) bool {
	return strings.ContainsAny(s, "gjpqy")
}
