package app

import (
	"image"
	"slices"
	"strings"
	"unicode"

	"github.com/egoist/mygo/ui"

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
			// Sample ~28 pixels along a 2px outer perimeter ring around the text block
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

	// Sanity guard against vertically fused multi-line OCR boxes (e.g. a 150px-tall
	// box holding 80 characters cannot have 150px font height): compare against
	// typical glyph width of a single line.
	runeCnt := len([]rune(strings.TrimSpace(blk.Text)))
	if runeCnt >= 10 && blk.Rect.Dx() > 0 {
		avgCharW := float32(blk.Rect.Dx()) / float32(runeCnt)
		maxPlausible := clamp32(avgCharW*2.4, 14, 28)
		if lineH > maxPlausible*1.35 {
			lineH = clamp32(avgCharW*1.85, 13, 24)
		}
	}
	return clamp32(lineH, 11, 36)
}

type inPlaceBlockLayout struct {
	idx        int
	rect       ui.Rect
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

// drawInPlaceTranslations paints WeChat-style simple background-covered translated text
// blocks directly in place over the screenshot region.
func (s *liveTextState) drawInPlaceTranslations(pt *ui.Painter, regionDip ui.Rect, ox, oy, sx, sy float32) {
	ts := &s.tx
	if !ts.Active || ts.Peeking || len(ts.Blocks) == 0 {
		return
	}

	// If translation hasn't started or failed with no text, show subtle block outlines only.
	if ts.NotConfigured || (ts.ErrMsg != "" && !ts.HasTranslatedText()) {
		return
	}

	// Precompute raw DIP rects so horizontal expansion never invades a neighbor block.
	rawRects := make([]ui.Rect, len(ts.Blocks))
	const coverPadX float32 = 3.5
	const coverPadY float32 = 2.0
	for bi, blk := range ts.Blocks {
		rawRects[bi] = clampRectInside(ui.Rect{
			X: ox + float32(blk.Rect.Min.X)*sx - coverPadX,
			Y: oy + float32(blk.Rect.Min.Y)*sy - coverPadY,
			W: float32(blk.Rect.Dx())*sx + coverPadX*2,
			H: float32(blk.Rect.Dy())*sy + coverPadY*2,
		}, regionDip)
	}

	layouts := make([]inPlaceBlockLayout, 0, len(ts.Blocks))
	for bi, blk := range ts.Blocks {
		var style inPlacePatchStyle
		if bi < len(ts.InPlaceStyles) {
			style = ts.InPlaceStyles[bi]
		} else {
			style = sampleOneInPlaceBlockStyle(nil, image.Point{}, blk, s.DarkBg)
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
		// a filename/path/URL/domain, a pure number/hash, or when translation didn't change it.
		if shouldSkipInPlaceTranslation(blk.Text) {
			continue
		}
		if txText != "" && strings.EqualFold(txText, strings.TrimSpace(blk.Text)) {
			continue
		}

		padX := clamp32(r.W*0.03, 2.5, 6)
		padY := clamp32(r.H*0.06, 1.5, 4)
		isSingle := len(blk.SegRects) <= 1 && r.H <= style.LineHPx*sy*1.9
		lay := inPlaceBlockLayout{
			idx:        bi,
			rect:       r,
			text:       txText,
			padX:       padX,
			padY:       padY,
			singleLine: isSingle,
			style:      style,
			loaded:     txText != "",
		}

		if txText != "" {
			lineHDip := style.LineHPx * sy
			// Keep font size tightly anchored to the actual box height so minor OCR
			// vertical jitter on table rows never makes one cell jump to giant bold text.
			effLineH := min(lineHDip, r.H)
			baseSize := clamp32(effLineH*0.76, 10.5, 22)
			weight := 450
			if isSingle && effLineH >= 25 && len([]rune(blk.Text)) <= 48 {
				weight = 650
			} else if isSingle && effLineH >= 19 {
				weight = 500
			}

			innerW := max(float32(20), r.W-padX*2)
			span := ui.Span{Text: txText, Size: baseSize, Weight: weight, Color: style.Fg}
			tw, th := pt.MeasureText(innerW, span)

			// Step down font size cleanly if text overflows vertically inside the OCR box.
			for _, scale := range []float32{0.88, 0.78, 0.70, 0.62} {
				if th <= r.H-padY*2+1 {
					break
				}
				nextSz := max(float32(9.5), baseSize*scale)
				if nextSz >= span.Size-0.2 {
					break
				}
				span.Size = nextSz
				tw, th = pt.MeasureText(innerW, span)
			}

			// For short single-line labels, try modest rightward expansion bounded by neighbors.
			if th > r.H-padY*2+1 && isSingle {
				maxRight := regionDip.X + regionDip.W - 4
				for oi, other := range rawRects {
					if oi == bi || other.W <= 0 {
						continue
					}
					if other.X >= r.X+r.W-2 && other.Y < r.Y+r.H && other.Y+other.H > r.Y {
						maxRight = min(maxRight, other.X-4)
					}
				}
				availW := maxRight - r.X
				desiredW := min(availW, max(r.W, min(r.W*1.6, r.W+100)))
				if desiredW > r.W+4 {
					newInner := max(float32(20), desiredW-padX*2)
					tw2, th2 := pt.MeasureText(newInner, span)
					if th2 < th {
						r.W = min(desiredW, max(r.W, tw2+padX*2+4))
						innerW = max(float32(20), r.W-padX*2)
						tw, th = tw2, th2
					}
				}
			}

			// Expand patch height slightly if needed so translated lines never get sliced off.
			if needH := th + padY*2; needH > r.H {
				maxH := max(r.H, regionDip.Y+regionDip.H-r.Y-3)
				r.H = min(needH, maxH)
			}

			lay.rect = clampRectInside(r, regionDip)
			lay.span = span
			lay.textW = tw
			lay.textH = th
		}

		layouts = append(layouts, lay)
	}

	// Lightweight vertical collision guard: only trim EXTRA expanded height above a
	// block's original OCR box (never slice away a block's own original OCR rect!).
	for i := range layouts {
		for j := i + 1; j < len(layouts); j++ {
			a, b := &layouts[i], &layouts[j]
			if !rectsOverlapHoriz(a.rect, b.rect) {
				continue
			}
			origH := rawRects[a.idx].H
			if a.rect.H <= origH+0.5 {
				continue
			}
			if a.rect.Y < b.rect.Y && a.rect.Y+a.rect.H > b.rect.Y-2 {
				gapH := max(origH, b.rect.Y-2-a.rect.Y)
				if gapH < a.rect.H {
					a.rect.H = gapH
					if a.loaded && a.textH > gapH-a.padY*2 && a.span.Size > 9.5 {
						innerW := max(float32(16), a.rect.W-a.padX*2)
						for a.span.Size > 9.5 {
							a.span.Size = max(float32(9.5), a.span.Size-1.0)
							a.textW, a.textH = pt.MeasureText(innerW, a.span)
							if a.textH <= gapH-a.padY*2 {
								break
							}
						}
					}
				}
			}
		}
	}

	hovIdx := ts.HoveredBlock
	accentRim := ui.Hex("#1A56DB").Alpha(0.90)
	if s.DarkBg {
		accentRim = ui.Hex("#7FB0FF").Alpha(0.95)
	}

	// Pass 1: Paint ALL background cover patches first so adjacent overlapping OCR
	// boxes (common on dense lists like Hacker News) never erase each other's text.
	for _, lay := range layouts {
		r := lay.rect
		rad := clamp32(min(r.W, r.H)*0.18, 2.5, 6.0)
		patchCol := lay.style.Bg
		if !lay.loaded {
			patchCol = lay.style.Bg.Alpha(0.84)
		}
		pt.Fill(r, patchCol, rad)
		if !lay.loaded {
			pt.Stroke(r, lay.style.Border, rad, 1.0)
		}
	}

	// Pass 2: Paint ALL translated text (and hover outline) cleanly on top.
	for _, lay := range layouts {
		r := lay.rect
		rad := clamp32(min(r.W, r.H)*0.18, 2.5, 6.0)
		if lay.loaded {
			innerW := max(float32(12), r.W-lay.padX*2)
			tx := r.X + lay.padX
			ty := r.Y + lay.padY
			if lay.singleLine && lay.textH < r.H-lay.padY*2 {
				ty = r.Y + (r.H-lay.textH)*0.5
			}
			pt.Clip(r, rad, func() {
				pt.RichText(tx, ty, innerW, lay.span)
			})
			if lay.idx == hovIdx {
				pt.Stroke(r, accentRim, rad, 1.5)
			}
		} else {
			barH := clamp32(r.H*0.36, 6, 12)
			barW := max(float32(18), (r.W-lay.padX*2)*0.72)
			barCol := lay.style.Fg.Alpha(0.16)
			pt.Fill(ui.Rect{
				X: r.X + lay.padX,
				Y: r.Y + (r.H-barH)*0.5,
				W: barW,
				H: barH,
			}, barCol, barH*0.5)
		}
	}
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
		strings.HasPrefix(s, "} catch") || strings.HasPrefix(s, "func ") || strings.HasPrefix(s, "return ") ||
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
