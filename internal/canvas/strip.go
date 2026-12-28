package canvas

import (
	"fmt"
	"html"
	"image"
	"image/color"
	"math"
	"strings"

	"github.com/egoist/mygo/ui"
)

// StripLayout controls how Koma Strip arranges multiple captured frames into
// a clean, comic-panel / storyboard composite.
type StripLayout string

const (
	StripLayoutAuto       StripLayout = "auto"
	StripLayoutHorizontal StripLayout = "horizontal"
	StripLayoutVertical   StripLayout = "vertical"
	StripLayoutGrid2x2    StripLayout = "grid2x2"
)

// StripLayoutOrder lists the user-selectable layout presets in toolbar order.
var StripLayoutOrder = []StripLayout{
	StripLayoutAuto,
	StripLayoutHorizontal,
	StripLayoutVertical,
	StripLayoutGrid2x2,
}

// Label returns a concise Chinese name for the strip layout preset.
func (l StripLayout) Label() string {
	switch l {
	case StripLayoutHorizontal:
		return "横排"
	case StripLayoutVertical:
		return "竖排"
	case StripLayoutGrid2x2:
		return "宫格"
	default:
		return "自动"
	}
}

// StripFrame is one input frame for Koma Strip composition.
type StripFrame struct {
	Image   *image.RGBA
	Caption string
}

// StripOptions configures Koma Strip's storyboard rendering.
type StripOptions struct {
	Layout       StripLayout
	Dark         bool
	ShowNumbers  bool
	ShowCaptions bool
	Scale        float64 // HiDPI scale factor (0 = auto-detect from frame dimensions)
	Gap          int     // 0 = auto
	Padding      int     // 0 = auto
	CornerRadius int     // 0 = auto
}

// DefaultStripOptions returns balanced optical storyboard defaults.
func DefaultStripOptions(dark bool) StripOptions {
	return StripOptions{
		Layout:      StripLayoutAuto,
		Dark:        dark,
		ShowNumbers: true,
	}
}

// ResolveStripLayout picks the concrete non-auto layout for frames.
func ResolveStripLayout(layout StripLayout, frames []StripFrame) StripLayout {
	if layout != "" && layout != StripLayoutAuto {
		if layout == StripLayoutGrid2x2 && len(frames) < 3 {
			return StripLayoutHorizontal
		}
		return layout
	}
	n := len(frames)
	if n >= 4 {
		return StripLayoutGrid2x2
	}
	if n <= 1 {
		return StripLayoutHorizontal
	}
	var sumAspect float64
	var valid int
	for _, f := range frames {
		if f.Image == nil {
			continue
		}
		b := f.Image.Bounds()
		if b.Dx() > 0 && b.Dy() > 0 {
			sumAspect += float64(b.Dx()) / float64(b.Dy())
			valid++
		}
	}
	avgAspect := 1.4
	if valid > 0 {
		avgAspect = sumAspect / float64(valid)
	}
	// Wide banners/code strips stack cleanly top-to-bottom; normal/portrait pairs read side-by-side.
	if n == 2 {
		if avgAspect >= 2.1 {
			return StripLayoutVertical
		}
		return StripLayoutHorizontal
	}
	// 3 frames: portrait/square frames align horizontally; landscape frames stack vertically.
	if avgAspect <= 1.05 {
		return StripLayoutHorizontal
	}
	return StripLayoutVertical
}

type stripPlacedFrame struct {
	frame   StripFrame
	imgRect image.Rectangle // scaled frame placement on output canvas
	capRect image.Rectangle // optional caption slot underneath imgRect
	index   int             // 1-based panel index
}

func effectiveStripScale(opts StripOptions, frames []StripFrame) float64 {
	if opts.Scale >= 0.95 {
		return min(2.5, max(1.0, opts.Scale))
	}
	medLong := max(medianWidth(frames), medianHeight(frames))
	switch {
	case medLong >= 1500:
		return 1.75
	case medLong >= 960:
		return 1.35
	default:
		return 1.0
	}
}

// ComposeStrip renders 1..6 captured frames into a crisp, archival-mounted
// storyboard composite with anti-aliased downsampling, soft elevation shadows,
// optional 01/02/03 panel indices, and captions.
func ComposeStrip(frames []StripFrame, opts StripOptions) *image.RGBA {
	valid := make([]StripFrame, 0, len(frames))
	for _, f := range frames {
		if f.Image != nil && f.Image.Bounds().Dx() >= 2 && f.Image.Bounds().Dy() >= 2 {
			valid = append(valid, f)
		}
	}
	if len(valid) == 0 {
		return nil
	}
	if len(valid) > 6 {
		valid = valid[:6]
	}

	resolved := ResolveStripLayout(opts.Layout, valid)
	hasCaptions := false
	if opts.ShowCaptions {
		for _, f := range valid {
			if strings.TrimSpace(f.Caption) != "" {
				hasCaptions = true
				break
			}
		}
	}

	uiScale := effectiveStripScale(opts, valid)
	const (
		maxOutputSide = 3840
		minCellSide   = 120
	)
	gap := opts.Gap
	if gap <= 0 {
		gap = int(math.Round(20 * uiScale))
	}
	pad := opts.Padding
	if pad <= 0 {
		pad = int(math.Round(28 * uiScale))
	}
	radius := opts.CornerRadius
	if radius <= 0 {
		radius = int(math.Round(10 * uiScale))
	}
	capGap := int(math.Round(6 * uiScale))
	capH := 0
	if hasCaptions {
		capH = int(math.Round(26 * uiScale))
	}

	var placed []stripPlacedFrame
	var outW, outH int

	switch resolved {
	case StripLayoutHorizontal:
		targetH := clampInt(medianHeight(valid), minCellSide, int(math.Round(1360*uiScale)))
		widths := make([]int, len(valid))
		sumW := 0
		for i, f := range valid {
			b := f.Image.Bounds()
			w := max(minCellSide, int(math.Round(float64(b.Dx())*float64(targetH)/float64(b.Dy()))))
			widths[i] = w
			sumW += w
		}
		availW := maxOutputSide - pad*2 - gap*(len(valid)-1)
		if sumW > availW && availW > 64*len(valid) {
			sc := float64(availW) / float64(sumW)
			targetH = max(64, int(math.Round(float64(targetH)*sc)))
			sumW = 0
			for i, f := range valid {
				b := f.Image.Bounds()
				w := max(64, int(math.Round(float64(b.Dx())*float64(targetH)/float64(b.Dy()))))
				widths[i] = w
				sumW += w
			}
		}
		outW = pad*2 + sumW + gap*(len(valid)-1)
		outH = pad*2 + targetH + capH
		x := pad
		for i, f := range valid {
			w := widths[i]
			ir := image.Rect(x, pad, x+w, pad+targetH)
			var cr image.Rectangle
			if capH > 0 {
				cr = image.Rect(x, ir.Max.Y+capGap, x+w, ir.Max.Y+capH)
			}
			placed = append(placed, stripPlacedFrame{frame: f, imgRect: ir, capRect: cr, index: i + 1})
			x += w + gap
		}

	case StripLayoutVertical:
		targetW := clampInt(medianWidth(valid), minCellSide, int(math.Round(1680*uiScale)))
		heights := make([]int, len(valid))
		sumH := 0
		for i, f := range valid {
			b := f.Image.Bounds()
			h := max(64, int(math.Round(float64(b.Dy())*float64(targetW)/float64(b.Dx()))))
			heights[i] = h
			sumH += h
		}
		availH := maxOutputSide - pad*2 - (gap+capH)*(len(valid)-1) - capH
		if sumH > availH && availH > 48*len(valid) {
			sc := float64(availH) / float64(sumH)
			targetW = max(96, int(math.Round(float64(targetW)*sc)))
			sumH = 0
			for i, f := range valid {
				b := f.Image.Bounds()
				h := max(48, int(math.Round(float64(b.Dy())*float64(targetW)/float64(b.Dx()))))
				heights[i] = h
				sumH += h
			}
		}
		outW = pad*2 + targetW
		outH = pad*2 + sumH + capH*len(valid) + gap*(len(valid)-1)
		y := pad
		for i, f := range valid {
			h := heights[i]
			ir := image.Rect(pad, y, pad+targetW, y+h)
			var cr image.Rectangle
			if capH > 0 {
				cr = image.Rect(pad, ir.Max.Y+capGap, pad+targetW, ir.Max.Y+capH)
			}
			placed = append(placed, stripPlacedFrame{frame: f, imgRect: ir, capRect: cr, index: i + 1})
			y += h + capH + gap
		}

	default: // StripLayoutGrid2x2 (2 columns x N rows)
		cols := 2
		rows := (len(valid) + cols - 1) / cols
		cellW := clampInt(medianWidth(valid), 240, int(math.Round(1240*uiScale)))
		cellH := clampInt(medianHeight(valid), 180, int(math.Round(920*uiScale)))
		if pad*2+cellW*cols+gap*(cols-1) > maxOutputSide {
			cellW = (maxOutputSide - pad*2 - gap*(cols-1)) / cols
		}
		if pad*2+(cellH+capH)*rows+gap*(rows-1) > maxOutputSide {
			cellH = max(120, (maxOutputSide-pad*2-gap*(rows-1))/rows-capH)
		}
		outW = pad*2 + cellW*cols + gap*(cols-1)
		outH = pad*2 + (cellH+capH)*rows + gap*(rows-1)

		for i, f := range valid {
			col := i % cols
			row := i / cols
			cx := pad + col*(cellW+gap)
			cy := pad + row*(cellH+capH+gap)
			b := f.Image.Bounds()
			sc := min(float64(cellW)/float64(b.Dx()), float64(cellH)/float64(b.Dy()))
			fw := max(32, int(math.Round(float64(b.Dx())*sc)))
			fh := max(32, int(math.Round(float64(b.Dy())*sc)))
			fx := cx + (cellW-fw)/2
			fy := cy + (cellH-fh)/2
			ir := image.Rect(fx, fy, fx+fw, fy+fh)
			var cr image.Rectangle
			if capH > 0 {
				// Anchor caption right below the fitted image (within the cell) so portrait/landscape cells look tight.
				capTop := ir.Max.Y + capGap
				cr = image.Rect(fx, capTop, fx+fw, min(cy+cellH+capH, capTop+capH-capGap))
			}
			placed = append(placed, stripPlacedFrame{frame: f, imgRect: ir, capRect: cr, index: i + 1})
		}
	}

	out := image.NewRGBA(image.Rect(0, 0, outW, outH))
	bgCol := color.RGBA{R: 244, G: 243, B: 239, A: 255} // Kyoto archival alabaster
	if opts.Dark {
		bgCol = color.RGBA{R: 18, G: 19, B: 23, A: 255} // Wetzlar matte obsidian
	}
	fillSolidRGBA(out, bgCol)

	// 1. Paint subtle archival print elevation shadows & anti-aliased panels.
	for _, pf := range placed {
		w, h := pf.imgRect.Dx(), pf.imgRect.Dy()
		rPx := min(float64(radius), float64(min(w, h))*0.25)
		drawPanelShadowRGBA(out, pf.imgRect, rPx, uiScale, opts.Dark)

		scaled := resizeHighQualityRGBA(pf.frame.Image, w, h)
		if rPx >= 1 {
			applyRoundedRectMask(scaled, rPx)
		}
		blendOverAt(out, scaled, pf.imgRect.Min)
	}

	// 2. Composite crisp vector borders, smoked optical panel badges (01..06), and captions.
	if svg := buildStripOverlaySVG(outW, outH, placed, radius, uiScale, opts); len(svg) > 0 {
		if parsed, err := ui.ParseSVG(svg); err == nil {
			if ov := parsed.Image(outW, outH, color.White); ov != nil {
				blendOver(out, ov)
			}
		}
	}
	return out
}

// drawPanelShadowRGBA paints a whisper-quiet analytical dual-layer rounded drop
// shadow around panelRect so light screenshots on light mats (and dark terminals
// on dark mats) lift cleanly with zero colorbleed.
func drawPanelShadowRGBA(dst *image.RGBA, panelRect image.Rectangle, radius, scale float64, dark bool) {
	if dst == nil || panelRect.Empty() {
		return
	}
	s := min(2.5, max(1.0, scale))
	contactA := 0.075 * 255.0
	keyA := 0.115 * 255.0
	if dark {
		contactA = 0.24 * 255.0
		keyA = 0.36 * 255.0
	}

	x0, x1 := float64(panelRect.Min.X), float64(panelRect.Max.X)
	y0c, y1c := float64(panelRect.Min.Y)+1.2*s, float64(panelRect.Max.Y)+1.2*s
	y0k, y1k := float64(panelRect.Min.Y)+4.5*s, float64(panelRect.Max.Y)+4.5*s
	invSig1 := 1.0 / (2.2 * s * math.Sqrt2)
	invSig2 := 1.0 / (7.0 * s * math.Sqrt2)
	rKey := radius + s

	spread := int(math.Ceil(22 * s))
	bounds := dst.Bounds()
	minX := max(bounds.Min.X, panelRect.Min.X-spread)
	maxX := min(bounds.Max.X, panelRect.Max.X+spread)
	minY := max(bounds.Min.Y, panelRect.Min.Y-spread)
	maxY := min(bounds.Max.Y, panelRect.Max.Y+spread)

	// Interior rectangle strictly inside rounded corners can be skipped because the
	// panel itself covers it (saves >85% of SDF evaluations on large panels).
	rInset := int(math.Ceil(radius)) + 2
	inX0, inX1 := panelRect.Min.X+rInset, panelRect.Max.X-rInset
	inY0, inY1 := panelRect.Min.Y+rInset, panelRect.Max.Y-rInset

	for y := minY; y < maxY; y++ {
		py := float64(y) + 0.5
		rowOff := (y - dst.Rect.Min.Y) * dst.Stride
		skipMid := y >= inY0 && y < inY1 && inX1 > inX0
		for x := minX; x < maxX; x++ {
			if skipMid && x == inX0 {
				x = inX1 - 1
				continue
			}
			px := float64(x) + 0.5
			a1 := fastHalfErfc(roundedRectSDF(px, py, x0, y0c, x1, y1c, radius)*invSig1) * contactA
			a2 := fastHalfErfc(roundedRectSDF(px, py, x0, y0k, x1, y1k, rKey)*invSig2) * keyA
			sa := uint32(clampByteF(a1 + a2*(1.0-a1/255.0)))
			if sa == 0 {
				continue
			}
			inv := 255 - sa
			o := rowOff + (x-dst.Rect.Min.X)*4
			dst.Pix[o] = uint8((uint32(dst.Pix[o])*inv + 127) / 255)
			dst.Pix[o+1] = uint8((uint32(dst.Pix[o+1])*inv + 127) / 255)
			dst.Pix[o+2] = uint8((uint32(dst.Pix[o+2])*inv + 127) / 255)
		}
	}
}

func buildStripOverlaySVG(w, h int, placed []stripPlacedFrame, radius int, scale float64, opts StripOptions) []byte {
	var sb strings.Builder
	fmt.Fprintf(&sb, `<svg xmlns="http://www.w3.org/2000/svg" width="%d" height="%d" viewBox="0 0 %d %d">`, w, h, w, h)

	s := min(2.5, max(1.0, scale))
	borderCol := "rgba(24,24,28,0.11)"
	captionCol := "#52525B"
	// Smoked obsidian glass badge with crisp bright ring stays legible over white, dark, AND blue UI!
	badgeBg := "rgba(18,20,26,0.82)"
	badgeRing := "rgba(255,255,255,0.82)"
	badgeFg := "#FFFFFF"
	if opts.Dark {
		borderCol = "rgba(255,255,255,0.14)"
		captionCol = "#A1A1AA"
		badgeBg = "rgba(30,98,240,0.92)"
		badgeRing = "rgba(255,255,255,0.75)"
	}

	fontFam := defaultSVGUIFontFamily()
	strokeW := 1.1 * s
	for _, pf := range placed {
		ir := pf.imgRect
		r := min(float64(radius), float64(min(ir.Dx(), ir.Dy()))*0.25)
		half := strokeW * 0.5
		fmt.Fprintf(&sb, `<rect x="%.2f" y="%.2f" width="%.2f" height="%.2f" rx="%.2f" fill="none" stroke="%s" stroke-width="%.2f"/>`,
			float64(ir.Min.X)+half, float64(ir.Min.Y)+half,
			max(1, float64(ir.Dx())-strokeW), max(1, float64(ir.Dy())-strokeW),
			r, borderCol, strokeW)

		if opts.ShowNumbers {
			bw := 28.0 * s
			bh := 19.0 * s
			brad := bh * 0.5
			inset := 8.0 * s
			if float64(ir.Dx()) < 96*s || float64(ir.Dy()) < 64*s {
				inset = 4.0 * s
			}
			bx := float64(ir.Min.X) + inset
			by := float64(ir.Min.Y) + inset
			fmt.Fprintf(&sb, `<rect x="%.2f" y="%.2f" width="%.2f" height="%.2f" rx="%.2f" fill="rgba(0,0,0,0.20)"/>`,
				bx, by+1.4*s, bw, bh, brad)
			fmt.Fprintf(&sb, `<rect x="%.2f" y="%.2f" width="%.2f" height="%.2f" rx="%.2f" fill="%s" stroke="%s" stroke-width="%.2f"/>`,
				bx, by, bw, bh, brad, badgeBg, badgeRing, 1.2*s)
			fmt.Fprintf(&sb, `<text x="%.2f" y="%.2f" fill="%s" font-family="%s" font-size="%.2f" font-weight="700" letter-spacing="0.3" text-anchor="middle" dominant-baseline="central">%02d</text>`,
				bx+bw*0.5, by+bh*0.5+0.15*s, badgeFg, fontFam, 10.5*s, pf.index)
		}

		if opts.ShowCaptions && !pf.capRect.Empty() {
			capText := strings.TrimSpace(pf.frame.Caption)
			if capText != "" {
				capFontSize := 12.0 * s
				runes := []rune(capText)
				maxChars := max(8, int(float64(pf.capRect.Dx())/(10.5*s)))
				if len(runes) > maxChars {
					capText = string(runes[:maxChars-1]) + "…"
				}
				cx := float64(pf.capRect.Min.X+pf.capRect.Max.X) * 0.5
				cy := float64(pf.capRect.Min.Y+pf.capRect.Max.Y) * 0.5
				fmt.Fprintf(&sb, `<text x="%.2f" y="%.2f" fill="%s" font-family="%s" font-size="%.2f" font-weight="500" text-anchor="middle" dominant-baseline="central">%s</text>`,
					cx, cy, captionCol, fontFam, capFontSize, html.EscapeString(capText))
			}
		}
	}

	sb.WriteString(`</svg>`)
	return []byte(sb.String())
}

func fillSolidRGBA(dst *image.RGBA, col color.RGBA) {
	w, h := dst.Bounds().Dx(), dst.Bounds().Dy()
	if w <= 0 || h <= 0 {
		return
	}
	row := make([]byte, w*4)
	for x := 0; x < w; x++ {
		off := x * 4
		row[off] = col.R
		row[off+1] = col.G
		row[off+2] = col.B
		row[off+3] = col.A
	}
	for y := 0; y < h; y++ {
		copy(dst.Pix[y*dst.Stride:y*dst.Stride+len(row)], row)
	}
}

// downsample2xRGBA halves an RGBA image using a 2x2 box filter so large downscales
// (>2x) preserve crisp UI typography without bilinear aliasing or moiré.
func downsample2xRGBA(src *image.RGBA) *image.RGBA {
	sb := src.Bounds()
	sw, sh := sb.Dx(), sb.Dy()
	dw, dh := max(1, sw/2), max(1, sh/2)
	dst := image.NewRGBA(image.Rect(0, 0, dw, dh))
	sPix, dPix := src.Pix, dst.Pix

	for y := range dh {
		sy0 := sb.Min.Y + y*2 - src.Rect.Min.Y
		sy1 := min(sy0+1, sb.Max.Y-1-src.Rect.Min.Y)
		r0 := sy0 * src.Stride
		r1 := sy1 * src.Stride
		dRow := y * dst.Stride
		for x := range dw {
			sx0 := (sb.Min.X + x*2 - src.Rect.Min.X) * 4
			sx1 := (min(sb.Min.X+x*2+1, sb.Max.X-1) - src.Rect.Min.X) * 4
			o00, o10 := r0+sx0, r0+sx1
			o01, o11 := r1+sx0, r1+sx1
			do := dRow + x*4
			for c := range 4 {
				sum := uint32(sPix[o00+c]) + uint32(sPix[o10+c]) + uint32(sPix[o01+c]) + uint32(sPix[o11+c])
				dPix[do+c] = uint8((sum + 2) >> 2)
			}
		}
	}
	return dst
}

// resizeHighQualityRGBA scales src to dstW x dstH using progressive 2x box-prefiltering
// followed by fixed-point LUT bilinear interpolation across all 4 premultiplied channels.
func resizeHighQualityRGBA(src *image.RGBA, dstW, dstH int) *image.RGBA {
	if src == nil || dstW <= 0 || dstH <= 0 {
		return nil
	}
	cur := src
	for cur.Bounds().Dx() >= dstW*2 && cur.Bounds().Dy() >= dstH*2 && dstW >= 8 && dstH >= 8 {
		cur = downsample2xRGBA(cur)
	}
	sb := cur.Bounds()
	sw, sh := sb.Dx(), sb.Dy()
	if sw == dstW && sh == dstH {
		if cur == src {
			return CloneRGBA(src)
		}
		return cur
	}

	dst := image.NewRGBA(image.Rect(0, 0, dstW, dstH))
	x0Tab := make([]int, dstW)
	x1Tab := make([]int, dstW)
	fxTab := make([]uint32, dstW)
	xRatio := float64(sw) / float64(dstW)
	yRatio := float64(sh) / float64(dstH)
	maxSX, maxSY := float64(sw-1), float64(sh-1)
	baseX := sb.Min.X - cur.Rect.Min.X
	baseY := sb.Min.Y - cur.Rect.Min.Y

	for x := range dstW {
		sx := min(maxSX, max(0.0, (float64(x)+0.5)*xRatio-0.5))
		ix := int(sx)
		x0Tab[x] = (baseX + ix) * 4
		x1Tab[x] = (baseX + min(ix+1, sw-1)) * 4
		fxTab[x] = uint32(math.Round((sx - float64(ix)) * 256))
	}

	sPix, dPix := cur.Pix, dst.Pix
	for y := range dstH {
		sy := min(maxSY, max(0.0, (float64(y)+0.5)*yRatio-0.5))
		iy := int(sy)
		fy := uint32(math.Round((sy - float64(iy)) * 256))
		ify := 256 - fy
		sRow0 := (baseY + iy) * cur.Stride
		sRow1 := (baseY + min(iy+1, sh-1)) * cur.Stride
		dRow := y * dst.Stride

		for x := range dstW {
			fx := fxTab[x]
			ifx := 256 - fx
			w00, w10, w01, w11 := ifx*ify, fx*ify, ifx*fy, fx*fy
			o00, o10 := sRow0+x0Tab[x], sRow0+x1Tab[x]
			o01, o11 := sRow1+x0Tab[x], sRow1+x1Tab[x]
			do := dRow + x*4
			for c := range 4 {
				v := uint32(sPix[o00+c])*w00 + uint32(sPix[o10+c])*w10 +
					uint32(sPix[o01+c])*w01 + uint32(sPix[o11+c])*w11
				dPix[do+c] = uint8((v + 32768) >> 16)
			}
		}
	}
	return dst
}

func blendOverAt(dst, src *image.RGBA, origin image.Point) {
	if dst == nil || src == nil {
		return
	}
	db := dst.Bounds()
	sb := src.Bounds()
	for sy := 0; sy < sb.Dy(); sy++ {
		dy := origin.Y + sy
		if dy < db.Min.Y || dy >= db.Max.Y {
			continue
		}
		for sx := 0; sx < sb.Dx(); sx++ {
			dx := origin.X + sx
			if dx < db.Min.X || dx >= db.Max.X {
				continue
			}
			so := (sb.Min.Y+sy-src.Rect.Min.Y)*src.Stride + (sb.Min.X+sx-src.Rect.Min.X)*4
			sa := uint32(src.Pix[so+3])
			if sa == 0 {
				continue
			}
			do := (dy-dst.Rect.Min.Y)*dst.Stride + (dx-dst.Rect.Min.X)*4
			if sa == 255 {
				copy(dst.Pix[do:do+4], src.Pix[so:so+4])
				continue
			}
			inv := 255 - sa
			dst.Pix[do] = uint8(min(uint32(255), uint32(src.Pix[so])+(uint32(dst.Pix[do])*inv+127)/255))
			dst.Pix[do+1] = uint8(min(uint32(255), uint32(src.Pix[so+1])+(uint32(dst.Pix[do+1])*inv+127)/255))
			dst.Pix[do+2] = uint8(min(uint32(255), uint32(src.Pix[so+2])+(uint32(dst.Pix[do+2])*inv+127)/255))
			dst.Pix[do+3] = uint8(min(uint32(255), sa+(uint32(dst.Pix[do+3])*inv+127)/255))
		}
	}
}

func medianWidth(frames []StripFrame) int {
	vals := make([]int, 0, len(frames))
	for _, f := range frames {
		if f.Image != nil {
			vals = append(vals, f.Image.Bounds().Dx())
		}
	}
	return medianInt(vals)
}

func medianHeight(frames []StripFrame) int {
	vals := make([]int, 0, len(frames))
	for _, f := range frames {
		if f.Image != nil {
			vals = append(vals, f.Image.Bounds().Dy())
		}
	}
	return medianInt(vals)
}

func medianInt(vals []int) int {
	if len(vals) == 0 {
		return 400
	}
	for i := 1; i < len(vals); i++ {
		v := vals[i]
		j := i - 1
		for j >= 0 && vals[j] > v {
			vals[j+1] = vals[j]
			j--
		}
		vals[j+1] = v
	}
	return vals[len(vals)/2]
}

func clampInt(v, lo, hi int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}
