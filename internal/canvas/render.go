package canvas

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"hash/crc32"
	"html"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"math"
	"runtime"
	"strings"
	"sync"

	"github.com/egoist/mygo/ui"
)

type pngBufPool struct{ pool sync.Pool }

func (p *pngBufPool) Get() *png.EncoderBuffer {
	if v := p.pool.Get(); v != nil {
		return v.(*png.EncoderBuffer)
	}
	return nil
}

func (p *pngBufPool) Put(b *png.EncoderBuffer) {
	if b != nil {
		p.pool.Put(b)
	}
}

var sharedPNGBufPool = &pngBufPool{}

type blurScratch struct {
	bufA, bufB []uint8
	colSum     []int32
}

var blurScratchPool = sync.Pool{New: func() any { return &blurScratch{} }}

func growSlice[T any](s []T, n int) []T {
	if cap(s) < n {
		return make([]T, n)
	}
	return s[:n]
}

func getBlurScratch(pixels, width int) *blurScratch {
	sc := blurScratchPool.Get().(*blurScratch)
	sc.bufA = growSlice(sc.bufA, pixels*3)
	sc.bufB = growSlice(sc.bufB, pixels*3)
	sc.colSum = growSlice(sc.colSum, width*3)
	return sc
}

func putBlurScratch(sc *blurScratch) {
	const maxPooledBytes = 6 << 20
	if cap(sc.bufA) > maxPooledBytes || cap(sc.bufB) > maxPooledBytes {
		sc.bufA, sc.bufB, sc.colSum = nil, nil, nil
		return
	}
	blurScratchPool.Put(sc)
}

// CloneRGBA returns an independent copy of src.
func CloneRGBA(src *image.RGBA) *image.RGBA {
	if src == nil {
		return nil
	}
	w, h := src.Bounds().Dx(), src.Bounds().Dy()
	dst := image.NewRGBA(image.Rect(0, 0, w, h))
	if w <= 0 || h <= 0 {
		return dst
	}
	if src.Stride == dst.Stride {
		copy(dst.Pix, src.Pix[:h*dst.Stride])
		return dst
	}
	rowBytes := w * 4
	for y := range h {
		copy(dst.Pix[y*dst.Stride:y*dst.Stride+rowBytes], src.Pix[y*src.Stride:y*src.Stride+rowBytes])
	}
	return dst
}

// HasRasterAnnotations reports whether anns contains any pixel-modifying effect.
func HasRasterAnnotations(anns []Annotation) bool {
	for _, a := range anns {
		if a.Kind == ToolPixelate || a.Kind == ToolSpotlight || a.Kind == ToolLoupe {
			return true
		}
	}
	return false
}

// RenderRasterEffects applies all pixel-level annotations (Pixelate, Blur, Spotlight, Loupe) onto a copy of base.
func RenderRasterEffects(base *image.RGBA, anns []Annotation) *image.RGBA {
	if base == nil {
		return nil
	}
	out := CloneRGBA(base)
	bounds := image.Rect(0, 0, out.Bounds().Dx(), out.Bounds().Dy())
	var spotlights []spotlightRegion
	var loupes []Annotation

	for _, a := range anns {
		if a.Kind == ToolLoupe {
			loupes = append(loupes, a)
			continue
		}
		minX, minY, maxX, maxY := a.Bounds()
		r := image.Rect(
			int(math.Floor(float64(minX))),
			int(math.Floor(float64(minY))),
			int(math.Ceil(float64(maxX))),
			int(math.Ceil(float64(maxY))),
		).Intersect(bounds)
		if r.Empty() {
			continue
		}
		switch a.Kind {
		case ToolPixelate:
			bs := a.BlockSize
			if bs < 4 {
				bs = 12
			}
			applyMosaic(out, r, bs, a.MosaicStyle)
		case ToolSpotlight:
			spotlights = append(spotlights, spotlightRegion{
				x0:    float64(minX),
				y0:    float64(minY),
				x1:    float64(maxX),
				y1:    float64(maxY),
				rad:   float64(EffectiveCornerRadius(a, maxX-minX, maxY-minY)),
				iRect: r,
			})
		}
	}
	if len(spotlights) > 0 {
		applySpotlightRegions(out, spotlights)
	}
	for _, lp := range loupes {
		applyLoupe(out, base, lp)
	}
	return out
}

// BlendSVGOverlay parses an SVG document, rasterizes it at dst's pixel dimensions,
// and alpha-composites it directly onto dst.
func BlendSVGOverlay(dst *image.RGBA, svgData []byte) {
	if dst == nil || len(svgData) == 0 {
		return
	}
	w, h := dst.Bounds().Dx(), dst.Bounds().Dy()
	if w <= 0 || h <= 0 {
		return
	}
	if parsed, err := ui.ParseSVG(svgData); err == nil {
		if overlay := parsed.Image(w, h, color.White); overlay != nil {
			blendOver(dst, overlay)
		}
	}
}

// RenderComposite produces the final export-ready *image.RGBA with raster effects and vector annotations.
func RenderComposite(base *image.RGBA, anns []Annotation) *image.RGBA {
	if base == nil {
		return nil
	}
	out := RenderRasterEffects(base, anns)
	w, h := out.Bounds().Dx(), out.Bounds().Dy()
	if svgData := buildAnnotationsSVG(w, h, anns); len(svgData) > 0 {
		BlendSVGOverlay(out, svgData)
	}
	return out
}

// EncodePNG encodes img to PNG bytes using a pooled encoder buffer.
func EncodePNG(img image.Image) ([]byte, error) {
	var buf bytes.Buffer
	if b := img.Bounds(); b.Dx() > 0 && b.Dy() > 0 {
		buf.Grow(min(b.Dx()*b.Dy()/8, 256<<10))
	}
	enc := png.Encoder{
		CompressionLevel: png.DefaultCompression,
		BufferPool:       sharedPNGBufPool,
	}
	if err := enc.Encode(&buf, img); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func platformBaseDPI() float64 {
	if runtime.GOOS == "darwin" {
		return 72.0
	}
	return 96.0
}

// EncodePNGWithDPI encodes img to PNG and embeds a standard PNG pHYs chunk with the given
// pixels-per-inch resolution when dpi is finite and within [1, 4800].
func EncodePNGWithDPI(img image.Image, dpi float64) ([]byte, error) {
	raw, err := EncodePNG(img)
	if err != nil || math.IsNaN(dpi) || math.IsInf(dpi, 0) || dpi < 1 || dpi > 4800 {
		return raw, err
	}
	// Standard PNG signature (8) + IHDR chunk (4 len + 4 type + 13 data + 4 crc = 25) = 33 bytes.
	const ihdrEnd = 8 + 4 + 4 + 13 + 4
	if len(raw) < ihdrEnd || string(raw[12:16]) != "IHDR" {
		return raw, nil
	}
	ppu := uint32(math.Round(dpi / 0.0254))
	if ppu == 0 {
		return raw, nil
	}
	// pHYs chunk: 4-byte length (9), 4-byte type ("pHYs"), 9-byte payload (X ppu, Y ppu, unit=1 meter), 4-byte CRC.
	var chunk [21]byte
	binary.BigEndian.PutUint32(chunk[0:4], 9)
	copy(chunk[4:8], "pHYs")
	binary.BigEndian.PutUint32(chunk[8:12], ppu)
	binary.BigEndian.PutUint32(chunk[12:16], ppu)
	chunk[16] = 1 // meter
	binary.BigEndian.PutUint32(chunk[17:21], crc32.ChecksumIEEE(chunk[4:17]))

	out := make([]byte, 0, len(raw)+len(chunk))
	out = append(out, raw[:ihdrEnd]...)
	out = append(out, chunk[:]...)
	out = append(out, raw[ihdrEnd:]...)
	return out, nil
}

// EncodePNGWithScale encodes img to PNG and, for HiDPI / Retina displays (scale > 1.05),
// embeds a standard PNG pHYs DPI metadata chunk using the platform's logical DPI baseline
// (72 DPI on macOS -> 144 DPI / 5669 px/m on 2x Retina; 96 DPI on Windows -> 144 DPI at 150%,
// 192 DPI at 200%) so apps display the screenshot at true 1:1 size while keeping full sharpness.
func EncodePNGWithScale(img image.Image, scale float64) ([]byte, error) {
	if math.IsNaN(scale) || math.IsInf(scale, 0) || scale <= 1.05 {
		return EncodePNG(img)
	}
	if scale > 8.0 {
		scale = 8.0
	}
	return EncodePNGWithDPI(img, platformBaseDPI()*scale)
}

var pngMagic = []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'}

// ReadPNGDPI extracts the horizontal DPI from a PNG pHYs chunk (meter unit), returning 0 if absent.
func ReadPNGDPI(raw []byte) float64 {
	if len(raw) < 33 || !bytes.Equal(raw[:8], pngMagic) {
		return 0
	}
	pos := 8
	for pos+12 <= len(raw) {
		length := int(binary.BigEndian.Uint32(raw[pos : pos+4]))
		typ := string(raw[pos+4 : pos+8])
		dataStart := pos + 8
		dataEnd := dataStart + length
		if length < 0 || dataEnd+4 > len(raw) {
			break
		}
		if typ == "pHYs" && length == 9 {
			if raw[dataStart+8] == 1 {
				ppu := binary.BigEndian.Uint32(raw[dataStart : dataStart+4])
				if ppu > 0 {
					return float64(ppu) * 0.0254
				}
			}
			return 0
		}
		if typ == "IDAT" || typ == "IEND" {
			break
		}
		pos = dataEnd + 4
	}
	return 0
}

// ReadPNGScale infers the display scale factor from a PNG's pHYs chunk relative to the
// platform's logical DPI baseline, returning 1.0 when absent or near 1x.
func ReadPNGScale(raw []byte) float64 {
	dpi := ReadPNGDPI(raw)
	if dpi <= 0 {
		return 1.0
	}
	scale := dpi / platformBaseDPI()
	if scale <= 1.05 {
		return 1.0
	}
	if scale > 8.0 {
		return 8.0
	}
	return scale
}

// EncodeJPEG encodes img to high-quality JPEG bytes.
func EncodeJPEG(img image.Image, quality int) ([]byte, error) {
	if quality <= 0 || quality > 100 {
		quality = 92
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: quality}); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// MakeThumbnail creates a crisp bilinear-downsampled thumbnail fitting inside maxW x maxH
// using precomputed fixed-point horizontal lookup tables.
func MakeThumbnail(src *image.RGBA, maxW, maxH int) *image.RGBA {
	if src == nil || maxW <= 0 || maxH <= 0 {
		return nil
	}
	sw, sh := src.Bounds().Dx(), src.Bounds().Dy()
	if sw <= 0 || sh <= 0 {
		return nil
	}
	scale := min(float64(maxW)/float64(sw), float64(maxH)/float64(sh))
	if scale >= 1 {
		return CloneRGBA(src)
	}
	dw := max(1, int(math.Round(float64(sw)*scale)))
	dh := max(1, int(math.Round(float64(sh)*scale)))
	dst := image.NewRGBA(image.Rect(0, 0, dw, dh))

	x0Tab := make([]int, dw)
	x1Tab := make([]int, dw)
	fxTab := make([]uint32, dw)
	invScale := 1.0 / scale
	maxSX, maxSY := float64(sw-1), float64(sh-1)
	for x := range dw {
		sx := min(maxSX, max(0.0, (float64(x)+0.5)*invScale))
		ix := int(sx)
		x0Tab[x] = ix * 4
		x1Tab[x] = min(ix+1, sw-1) * 4
		fxTab[x] = uint32(math.Round((sx - float64(ix)) * 256))
	}

	sPix, dPix := src.Pix, dst.Pix
	for y := range dh {
		sy := min(maxSY, max(0.0, (float64(y)+0.5)*invScale))
		iy := int(sy)
		fy := uint32(math.Round((sy - float64(iy)) * 256))
		ify := 256 - fy
		sRow0, sRow1, dRow := iy*src.Stride, min(iy+1, sh-1)*src.Stride, y*dst.Stride

		for x := range dw {
			fx := fxTab[x]
			ifx := 256 - fx
			w00, w10, w01, w11 := ifx*ify, fx*ify, ifx*fy, fx*fy
			o00, o10 := sRow0+x0Tab[x], sRow0+x1Tab[x]
			o01, o11 := sRow1+x0Tab[x], sRow1+x1Tab[x]
			do := dRow + x*4

			for ch := range 3 {
				v := uint32(sPix[o00+ch])*w00 + uint32(sPix[o10+ch])*w10 +
					uint32(sPix[o01+ch])*w01 + uint32(sPix[o11+ch])*w11
				dPix[do+ch] = uint8((v + 32768) >> 16)
			}
			dPix[do+3] = 255
		}
	}
	return dst
}

// roundedMask caches rounded-rectangle SDF geometry for fast interior/edge checks.
type roundedMask struct {
	x0, y0, x1, y1 float64
	rad            float64
	radInt         int
	w, h           int
}

func newRoundedMask(r image.Rectangle) roundedMask {
	w, h := r.Dx(), r.Dy()
	short := float64(min(w, h))
	rad := min(10.0, short*0.28)
	if rad < 2.0 && short >= 6 {
		rad = 2.0
	}
	return roundedMask{
		x0: float64(r.Min.X), y0: float64(r.Min.Y),
		x1: float64(r.Max.X), y1: float64(r.Max.Y),
		rad:    rad,
		radInt: int(math.Ceil(rad)) + 2,
		w:      w, h: h,
	}
}

func (m roundedMask) eval(x, y, lx, ly int, edgeMargin int) (sdf, cov float64, needSDF bool) {
	nearCorner := (ly < m.radInt || ly >= m.h-m.radInt) && (lx < m.radInt || lx >= m.w-m.radInt)
	nearEdge := edgeMargin > 0 && (ly < edgeMargin || ly >= m.h-edgeMargin || lx < edgeMargin || lx >= m.w-edgeMargin)
	if !nearCorner && !nearEdge {
		return -10.0, 1.0, false
	}
	sdf = roundedRectSDF(float64(x)+0.5, float64(y)+0.5, m.x0, m.y0, m.x1, m.y1, m.rad)
	return sdf, sdfCoverage(sdf), true
}

// roundedRectSDF returns the signed distance from (px, py) to [x0, x1] x [y0, y1] with corner radius rad.
func roundedRectSDF(px, py, x0, y0, x1, y1, rad float64) float64 {
	cx, cy := (x0+x1)*0.5, (y0+y1)*0.5
	hx := max(0.0, (x1-x0)*0.5-rad)
	hy := max(0.0, (y1-y0)*0.5-rad)
	dx := math.Abs(px-cx) - hx
	dy := math.Abs(py-cy) - hy
	return math.Hypot(max(0.0, dx), max(0.0, dy)) + min(0.0, max(dx, dy)) - rad
}

func sdfCoverage(sdf float64) float64 {
	if sdf <= -0.75 {
		return 1.0
	}
	if sdf >= 0.75 {
		return 0.0
	}
	t := (0.75 - sdf) / 1.5
	return t * t * (3.0 - 2.0*t)
}

func clampByteF(v float64) uint8 {
	if v <= 0 {
		return 0
	}
	if v >= 255 {
		return 255
	}
	return uint8(v + 0.5)
}

func writeMaskedPixel(pix []byte, off int, cr, cg, cb, cov float64) {
	if cov >= 0.999 {
		pix[off] = clampByteF(cr)
		pix[off+1] = clampByteF(cg)
		pix[off+2] = clampByteF(cb)
		pix[off+3] = 255
		return
	}
	inv := 1.0 - cov
	pix[off] = clampByteF(cr*cov + float64(pix[off])*inv)
	pix[off+1] = clampByteF(cg*cov + float64(pix[off+1])*inv)
	pix[off+2] = clampByteF(cb*cov + float64(pix[off+2])*inv)
	pix[off+3] = 255
}

func fastHashNoise(x, y int) float64 {
	h := uint32(x)*374761393 + uint32(y)*668265263
	h = (h ^ (h >> 13)) * 1274126177
	h ^= h >> 16
	return (float64(h&0xFF)/255.0 - 0.5) * 2.0
}

func sampleBorderLuminance(img *image.RGBA, r image.Rectangle) float64 {
	w, h := img.Bounds().Dx(), img.Bounds().Dy()
	if w <= 0 || h <= 0 {
		return 128
	}
	var sum float64
	var cnt int
	add := func(x, y int) {
		x = min(max(x, 0), w-1)
		y = min(max(y, 0), h-1)
		off := y*img.Stride + x*4
		sum += 0.2126*float64(img.Pix[off]) + 0.7152*float64(img.Pix[off+1]) + 0.0722*float64(img.Pix[off+2])
		cnt++
	}
	for x := r.Min.X; x < r.Max.X; x += max(1, r.Dx()/16) {
		add(x, r.Min.Y-2)
		add(x, r.Max.Y+1)
	}
	for y := r.Min.Y; y < r.Max.Y; y += max(1, r.Dy()/16) {
		add(r.Min.X-2, y)
		add(r.Max.X+1, y)
	}
	if cnt == 0 {
		return 128
	}
	return sum / float64(cnt)
}

func applyMosaic(img *image.RGBA, r image.Rectangle, blockSize int, style MosaicStyle) {
	switch style {
	case MosaicBlur:
		applyBlur(img, r, blockSize)
	case MosaicPixel:
		applyPixelate(img, r, blockSize)
	case MosaicRedact:
		applyRedactBar(img, r)
	default:
		applyCrystalMosaic(img, r, blockSize)
	}
}

// applyCrystalMosaic renders a Liquid Glass frosted prism tile mosaic with rounded silhouette.
func applyCrystalMosaic(img *image.RGBA, r image.Rectangle, blockSize int) {
	w, h := r.Dx(), r.Dy()
	if w <= 0 || h <= 0 {
		return
	}
	tile := max(6, blockSize)
	if h < tile*2 && h >= 12 {
		tile = max(6, (h+1)/2)
	}
	cols := (w + tile - 1) / tile
	rows := (h + tile - 1) / tile
	type rgbF struct{ r, g, b float64 }
	grid := make([]rgbF, cols*rows)
	pix, stride := img.Pix, img.Stride

	for gy := range rows {
		y0, y1 := r.Min.Y+gy*tile, min(r.Min.Y+(gy+1)*tile, r.Max.Y)
		for gx := range cols {
			x0, x1 := r.Min.X+gx*tile, min(r.Min.X+(gx+1)*tile, r.Max.X)
			var sr, sg, sb, cnt int
			for y := y0; y < y1; y++ {
				row := y * stride
				for x := x0; x < x1; x++ {
					off := row + x*4
					sr += int(pix[off])
					sg += int(pix[off+1])
					sb += int(pix[off+2])
					cnt++
				}
			}
			if cnt > 0 {
				inv := 1.0 / float64(cnt)
				grid[gy*cols+gx] = rgbF{float64(sr) * inv, float64(sg) * inv, float64(sb) * inv}
			}
		}
	}

	// Cross-blend neighboring tiles + subtle deterministic jitter to dissolve sharp glyph edges.
	soft := make([]rgbF, len(grid))
	for gy := range rows {
		for gx := range cols {
			c := grid[gy*cols+gx]
			wr, wg, wb, wSum := c.r*0.64, c.g*0.64, c.b*0.64, 0.64
			for _, d := range [4][2]int{{-1, 0}, {1, 0}, {0, -1}, {0, 1}} {
				nx, ny := gx+d[0], gy+d[1]
				if nx >= 0 && nx < cols && ny >= 0 && ny < rows {
					nb := grid[ny*cols+nx]
					wr += nb.r * 0.09
					wg += nb.g * 0.09
					wb += nb.b * 0.09
					wSum += 0.09
				}
			}
			inv := 1.0 / wSum
			j := fastHashNoise(gx*7+r.Min.X, gy*11+r.Min.Y) * 3.0
			soft[gy*cols+gx] = rgbF{wr*inv + j, wg*inv + j, wb*inv + j}
		}
	}

	mask := newRoundedMask(r)
	darkBg := sampleBorderLuminance(img, r) < 128
	invTile := 1.0 / float64(tile)

	for y := r.Min.Y; y < r.Max.Y; y++ {
		ly := y - r.Min.Y
		gy := ly / tile
		v := (float64(ly-gy*tile) + 0.5) * invTile
		row, rowBase := y*stride, gy*cols
		for x := r.Min.X; x < r.Max.X; x++ {
			lx := x - r.Min.X
			sdf, cov, needSDF := mask.eval(x, y, lx, ly, 2)
			if cov <= 0 {
				continue
			}
			gx := lx / tile
			u := (float64(lx-gx*tile) + 0.5) * invTile
			col := soft[rowBase+gx]

			sheen := (0.48 - (u*0.58 + v*0.42)) * 20.0
			if edge := min(min(u, 1.0-u), min(v, 1.0-v)); edge < 0.14 {
				t := 1.0 - edge/0.14
				if u+v < 1.0 {
					sheen += t * 9.0
				} else {
					sheen -= t * 8.0
				}
			}
			delta := sheen + fastHashNoise(x, y)*2.8
			cr, cg, cb := col.r+delta, col.g+delta, col.b+delta

			if needSDF && sdf > -1.8 && sdf < -0.1 {
				if rimT := 1.0 - math.Abs(sdf+0.95)/0.85; rimT > 0 {
					if darkBg {
						cr, cg, cb = cr+rimT*28, cg+rimT*32, cb+rimT*38
					} else {
						cr, cg, cb = cr-rimT*18, cg-rimT*18, cb-rimT*16
					}
				}
			}
			writeMaskedPixel(pix, row+x*4, cr, cg, cb, cov)
		}
	}
}

// applyRedactBar renders an irreversible rounded matte redaction capsule.
func applyRedactBar(img *image.RGBA, r image.Rectangle) {
	w, h := r.Dx(), r.Dy()
	if w <= 0 || h <= 0 {
		return
	}
	mask := newRoundedMask(r)
	darkBg := sampleBorderLuminance(img, r) < 128
	baseR, baseG, baseB := 28.0, 31.0, 38.0
	if darkBg {
		baseR, baseG, baseB = 54.0, 60.0, 72.0
	}

	pix, stride := img.Pix, img.Stride
	invH := 1.0 / float64(max(1, h))
	for y := r.Min.Y; y < r.Max.Y; y++ {
		ly := y - r.Min.Y
		lift := (0.5 - float64(ly)*invH) * 8.0
		row := y * stride
		for x := r.Min.X; x < r.Max.X; x++ {
			lx := x - r.Min.X
			sdf, cov, needSDF := mask.eval(x, y, lx, ly, 2)
			if cov <= 0 {
				continue
			}
			stripe := 0.0
			if (x+y)&7 < 2 {
				stripe = 5.5
			}
			delta := lift + stripe + fastHashNoise(x, y)*1.6
			cr, cg, cb := baseR+delta, baseG+delta, baseB+delta
			if needSDF && sdf > -1.7 && sdf < -0.1 {
				if rimT := 1.0 - math.Abs(sdf+0.9)/0.8; rimT > 0 {
					if darkBg {
						cr, cg, cb = cr+rimT*36, cg+rimT*40, cb+rimT*48
					} else {
						cr, cg, cb = cr+rimT*22, cg+rimT*24, cb+rimT*28
					}
				}
			}
			writeMaskedPixel(pix, row+x*4, cr, cg, cb, cov)
		}
	}
}

func applyPixelate(img *image.RGBA, r image.Rectangle, blockSize int) {
	if r.Empty() {
		return
	}
	mask := newRoundedMask(r)
	pix, stride := img.Pix, img.Stride

	for by := r.Min.Y; by < r.Max.Y; by += blockSize {
		yEnd := min(by+blockSize, r.Max.Y)
		for bx := r.Min.X; bx < r.Max.X; bx += blockSize {
			xEnd := min(bx+blockSize, r.Max.X)
			var sr, sg, sb, cnt int
			for y := by; y < yEnd; y++ {
				row := y * stride
				for x := bx; x < xEnd; x++ {
					off := row + x*4
					sr += int(pix[off])
					sg += int(pix[off+1])
					sb += int(pix[off+2])
					cnt++
				}
			}
			if cnt == 0 {
				continue
			}
			ar, ag, ab := float64(uint8(sr/cnt)), float64(uint8(sg/cnt)), float64(uint8(sb/cnt))
			for y := by; y < yEnd; y++ {
				row := y * stride
				for x := bx; x < xEnd; x++ {
					_, cov, _ := mask.eval(x, y, x-r.Min.X, y-r.Min.Y, 0)
					if cov > 0 {
						writeMaskedPixel(pix, row+x*4, ar, ag, ab, cov)
					}
				}
			}
		}
	}
}

// applyBlur runs a pooled 3-pass separable box blur inside r (Gaussian approximation)
// with fixed-point reciprocal scaling and cache-friendly row-major vertical passes.
func applyBlur(img *image.RGBA, r image.Rectangle, radius int) {
	w, h := r.Dx(), r.Dy()
	if w <= 1 || h <= 1 || radius <= 0 {
		return
	}
	radius = min(radius, 40)

	sc := getBlurScratch(w*h, w)
	defer putBlurScratch(sc)
	bufA, bufB, colSum := sc.bufA, sc.bufB, sc.colSum

	rowW3 := w * 3
	pix, stride := img.Pix, img.Stride

	for y := range h {
		sRow, dRow := (r.Min.Y+y)*stride+r.Min.X*4, y*rowW3
		for x := range w {
			so, do := sRow+x*4, dRow+x*3
			bufA[do], bufA[do+1], bufA[do+2] = pix[so], pix[so+1], pix[so+2]
		}
	}

	rad := max(1, radius/2)
	win := rad*2 + 1
	invWin := int32((1<<16 + win/2) / win)

	for range 3 {
		// Horizontal pass: bufA -> bufB
		for y := range h {
			srcRow := bufA[y*rowW3 : (y+1)*rowW3]
			dstRow := bufB[y*rowW3 : (y+1)*rowW3]

			sr := int32(srcRow[0]) * int32(rad+1)
			sg := int32(srcRow[1]) * int32(rad+1)
			sb := int32(srcRow[2]) * int32(rad+1)
			for k := 1; k <= rad; k++ {
				o := min(k, w-1) * 3
				sr += int32(srcRow[o])
				sg += int32(srcRow[o+1])
				sb += int32(srcRow[o+2])
			}
			for x := range w {
				do := x * 3
				dstRow[do] = uint8((sr*invWin + 32768) >> 16)
				dstRow[do+1] = uint8((sg*invWin + 32768) >> 16)
				dstRow[do+2] = uint8((sb*invWin + 32768) >> 16)
				oo := max(0, x-rad) * 3
				no := min(w-1, x+rad+1) * 3
				sr += int32(srcRow[no]) - int32(srcRow[oo])
				sg += int32(srcRow[no+1]) - int32(srcRow[oo+1])
				sb += int32(srcRow[no+2]) - int32(srcRow[oo+2])
			}
		}

		// Vertical pass: bufB -> bufA in row-major streaming order.
		firstRow := bufB[:rowW3]
		radPlus1 := int32(rad + 1)
		for i := range rowW3 {
			colSum[i] = int32(firstRow[i]) * radPlus1
		}
		for k := 1; k <= rad; k++ {
			rSlice := bufB[min(k, h-1)*rowW3 : (min(k, h-1)+1)*rowW3]
			for i := range rowW3 {
				colSum[i] += int32(rSlice[i])
			}
		}
		for y := range h {
			dSlice := bufA[y*rowW3 : (y+1)*rowW3]
			oldY, newY := max(0, y-rad), min(h-1, y+rad+1)
			oldRow := bufB[oldY*rowW3 : (oldY+1)*rowW3]
			newRow := bufB[newY*rowW3 : (newY+1)*rowW3]
			for i := range rowW3 {
				v := colSum[i]
				dSlice[i] = uint8((v*invWin + 32768) >> 16)
				colSum[i] = v + int32(newRow[i]) - int32(oldRow[i])
			}
		}
	}

	mask := newRoundedMask(r)
	for y := range h {
		dRow, sRow := (r.Min.Y+y)*stride+r.Min.X*4, y*rowW3
		for x := range w {
			_, cov, _ := mask.eval(r.Min.X+x, r.Min.Y+y, x, y, 0)
			if cov > 0 {
				so := sRow + x*3
				writeMaskedPixel(pix, dRow+x*4, float64(bufA[so]), float64(bufA[so+1]), float64(bufA[so+2]), cov)
			}
		}
	}
}

type spotlightRegion struct {
	x0, y0, x1, y1 float64
	rad            float64
	iRect          image.Rectangle
}

func applySpotlights(img *image.RGBA, rects []image.Rectangle) {
	spots := make([]spotlightRegion, len(rects))
	for i, r := range rects {
		spots[i] = spotlightRegion{
			x0:    float64(r.Min.X),
			y0:    float64(r.Min.Y),
			x1:    float64(r.Max.X),
			y1:    float64(r.Max.Y),
			iRect: r,
		}
	}
	applySpotlightRegions(img, spots)
}

func applySpotlightRegions(img *image.RGBA, spots []spotlightRegion) {
	w, h := img.Bounds().Dx(), img.Bounds().Dy()
	pix, stride := img.Pix, img.Stride
	const dimNum uint32 = 97 // 97/256 ≈ 0.379
	const dimFrac = float64(dimNum) / 256.0

	var activeBuf [16]spotlightRegion
	for y := range h {
		row := y * stride
		py := float64(y) + 0.5
		active := activeBuf[:0]
		for _, sp := range spots {
			if y >= sp.iRect.Min.Y && y < sp.iRect.Max.Y {
				active = append(active, sp)
			}
		}
		for x := range w {
			px := float64(x) + 0.5
			maxCov := 0.0
			for _, sp := range active {
				if x < sp.iRect.Min.X || x >= sp.iRect.Max.X {
					continue
				}
				if sp.rad <= 0.5 {
					if px >= sp.x0 && px <= sp.x1 && py >= sp.y0 && py <= sp.y1 {
						maxCov = 1.0
						break
					}
					continue
				}
				if (px >= sp.x0+sp.rad && px <= sp.x1-sp.rad && py >= sp.y0+0.75 && py <= sp.y1-0.75) ||
					(py >= sp.y0+sp.rad && py <= sp.y1-sp.rad && px >= sp.x0+0.75 && px <= sp.x1-0.75) {
					maxCov = 1.0
					break
				}
				cov := sdfCoverage(roundedRectSDF(px, py, sp.x0, sp.y0, sp.x1, sp.y1, sp.rad))
				if cov > maxCov {
					maxCov = cov
					if maxCov >= 0.999 {
						break
					}
				}
			}
			if maxCov >= 0.999 {
				continue
			}
			off := row + x*4
			if maxCov <= 0.001 {
				pix[off] = uint8((uint32(pix[off]) * dimNum) >> 8)
				pix[off+1] = uint8((uint32(pix[off+1]) * dimNum) >> 8)
				pix[off+2] = uint8((uint32(pix[off+2]) * dimNum) >> 8)
			} else {
				sc := dimFrac + (1.0-dimFrac)*maxCov
				pix[off] = clampByteF(float64(pix[off]) * sc)
				pix[off+1] = clampByteF(float64(pix[off+1]) * sc)
				pix[off+2] = clampByteF(float64(pix[off+2]) * sc)
			}
		}
	}
}

// blendOver alpha-composites premultiplied src over opaque dst using exact /255 arithmetic.
func blendOver(dst, src *image.RGBA) {
	w := min(dst.Bounds().Dx(), src.Bounds().Dx())
	h := min(dst.Bounds().Dy(), src.Bounds().Dy())
	dPix, sPix := dst.Pix, src.Pix
	for y := range h {
		dRow, sRow := y*dst.Stride, y*src.Stride
		for x := range w {
			so := sRow + x*4
			sa := uint32(sPix[so+3])
			if sa == 0 {
				continue
			}
			do := dRow + x*4
			if sa == 255 {
				copy(dPix[do:do+3], sPix[so:so+3])
				dPix[do+3] = 255
				continue
			}
			inv := 255 - sa
			for ch := range 3 {
				t := uint32(dPix[do+ch]) * inv
				v := uint32(sPix[so+ch]) + ((t + 1 + (t >> 8)) >> 8)
				dPix[do+ch] = uint8(min(uint32(255), v))
			}
			dPix[do+3] = 255
		}
	}
}

func hexColor(c ui.Color) string { return fmt.Sprintf("#%02x%02x%02x", c.R, c.G, c.B) }

func rgbaCSS(c ui.Color) string {
	return fmt.Sprintf("rgba(%d,%d,%d,%.2f)", c.R, c.G, c.B, float64(c.A)/255.0)
}

func buildAnnotationsSVG(w, h int, anns []Annotation) []byte {
	hasVector := false
	for _, a := range anns {
		if a.Kind != ToolPixelate {
			hasVector = true
			break
		}
	}
	if !hasVector {
		return nil
	}

	var sb strings.Builder
	sb.Grow(len(anns)*160 + 128)
	fmt.Fprintf(&sb, `<svg xmlns="http://www.w3.org/2000/svg" width="%d" height="%d" viewBox="0 0 %d %d">`, w, h, w, h)

	writeLine := func(x1, y1, x2, y2 float32, stroke string, width float32) {
		fmt.Fprintf(&sb, `<line x1="%.1f" y1="%.1f" x2="%.1f" y2="%.1f" stroke="%s" stroke-width="%.1f" stroke-linecap="round"/>`,
			x1, y1, x2, y2, stroke, width)
	}

	for _, a := range anns {
		col := hexColor(a.Color)
		sw := a.StrokeWidth
		if sw <= 0 {
			sw = 3
		}
		fill := "none"
		if a.Filled {
			fill = fmt.Sprintf("rgba(%d,%d,%d,0.14)", a.Color.R, a.Color.G, a.Color.B)
		}
		halo, hasHalo := strokeContrastHalo(a.Color)

		switch a.Kind {
		case ToolSpotlight:
			minX, minY, maxX, maxY := a.Bounds()
			rw, rh := maxX-minX, maxY-minY
			rx := EffectiveCornerRadius(a, rw, rh)
			fmt.Fprintf(&sb, `<rect x="%.1f" y="%.1f" width="%.1f" height="%.1f" rx="%.1f" fill="none" stroke="rgba(255,255,255,0.88)" stroke-width="2"/>`,
				minX, minY, rw, rh, rx)

		case ToolLine:
			writeLine(a.Start.X, a.Start.Y+1.2, a.End.X, a.End.Y+1.2, "rgba(0,0,0,0.07)", sw+2)
			writeLine(a.Start.X, a.Start.Y+1.2, a.End.X, a.End.Y+1.2, "rgba(0,0,0,0.14)", sw)
			if hasHalo {
				writeLine(a.Start.X, a.Start.Y, a.End.X, a.End.Y, rgbaCSS(halo), sw+2)
			}
			writeLine(a.Start.X, a.Start.Y, a.End.X, a.End.Y, col, sw)

		case ToolArrow:
			if d := taperedArrowSVGPath(a.Start.X, a.Start.Y, a.End.X, a.End.Y, sw); d != "" {
				fmt.Fprintf(&sb, `<path d="%s" transform="translate(0,1.6)" fill="rgba(0,0,0,0.14)" stroke="rgba(0,0,0,0.08)" stroke-width="3.0" stroke-linejoin="round"/>`, d)
				if hasHalo {
					fmt.Fprintf(&sb, `<path d="%s" fill="%s" stroke="%s" stroke-width="1.8" stroke-linejoin="round" paint-order="stroke fill"/>`, d, col, rgbaCSS(halo))
				} else {
					fmt.Fprintf(&sb, `<path d="%s" fill="%s"/>`, d, col)
				}
			}

		case ToolRect:
			minX, minY, maxX, maxY := a.Bounds()
			rw, rh := maxX-minX, maxY-minY
			rx := EffectiveCornerRadius(a, rw, rh)
			fmt.Fprintf(&sb, `<rect x="%.1f" y="%.1f" width="%.1f" height="%.1f" rx="%.1f" fill="none" stroke="rgba(0,0,0,0.08)" stroke-width="%.1f"/>`,
				minX, minY+1.4, rw, rh, rx, sw+2.2)
			fmt.Fprintf(&sb, `<rect x="%.1f" y="%.1f" width="%.1f" height="%.1f" rx="%.1f" fill="none" stroke="rgba(0,0,0,0.13)" stroke-width="%.1f"/>`,
				minX, minY+1.4, rw, rh, rx, sw)
			if hasHalo {
				fmt.Fprintf(&sb, `<rect x="%.1f" y="%.1f" width="%.1f" height="%.1f" rx="%.1f" fill="none" stroke="%s" stroke-width="%.1f"/>`,
					minX, minY, rw, rh, rx, rgbaCSS(halo), sw+2)
			}
			fmt.Fprintf(&sb, `<rect x="%.1f" y="%.1f" width="%.1f" height="%.1f" rx="%.1f" fill="%s" stroke="%s" stroke-width="%.1f"/>`,
				minX, minY, rw, rh, rx, fill, col, sw)

		case ToolEllipse:
			minX, minY, maxX, maxY := a.Bounds()
			cx, cy, rx, ry := (minX+maxX)/2, (minY+maxY)/2, (maxX-minX)/2, (maxY-minY)/2
			fmt.Fprintf(&sb, `<ellipse cx="%.1f" cy="%.1f" rx="%.1f" ry="%.1f" fill="none" stroke="rgba(0,0,0,0.07)" stroke-width="%.1f"/>`,
				cx, cy+1.4, rx, ry, sw+2)
			fmt.Fprintf(&sb, `<ellipse cx="%.1f" cy="%.1f" rx="%.1f" ry="%.1f" fill="none" stroke="rgba(0,0,0,0.14)" stroke-width="%.1f"/>`,
				cx, cy+1.4, rx, ry, sw)
			if hasHalo {
				fmt.Fprintf(&sb, `<ellipse cx="%.1f" cy="%.1f" rx="%.1f" ry="%.1f" fill="none" stroke="%s" stroke-width="%.1f"/>`,
					cx, cy, rx, ry, rgbaCSS(halo), sw+2)
			}
			fmt.Fprintf(&sb, `<ellipse cx="%.1f" cy="%.1f" rx="%.1f" ry="%.1f" fill="%s" stroke="%s" stroke-width="%.1f"/>`,
				cx, cy, rx, ry, fill, col, sw)

		case ToolPen:
			if len(a.Points) >= 2 {
				d := smoothPathSVG(a.Points)
				fmt.Fprintf(&sb, `<path d="%s" transform="translate(0,1.2)" fill="none" stroke="rgba(0,0,0,0.07)" stroke-width="%.1f" stroke-linecap="round" stroke-linejoin="round"/>`, d, sw+2)
				fmt.Fprintf(&sb, `<path d="%s" transform="translate(0,1.2)" fill="none" stroke="rgba(0,0,0,0.14)" stroke-width="%.1f" stroke-linecap="round" stroke-linejoin="round"/>`, d, sw)
				if hasHalo {
					fmt.Fprintf(&sb, `<path d="%s" fill="none" stroke="%s" stroke-width="%.1f" stroke-linecap="round" stroke-linejoin="round"/>`, d, rgbaCSS(halo), sw+2)
				}
				fmt.Fprintf(&sb, `<path d="%s" fill="none" stroke="%s" stroke-width="%.1f" stroke-linecap="round" stroke-linejoin="round"/>`, d, col, sw)
			}

		case ToolHighlighter:
			if len(a.Points) >= 2 {
				fmt.Fprintf(&sb, `<path d="%s" fill="none" stroke="%s" stroke-opacity="%.2f" stroke-width="%.1f" stroke-linecap="round" stroke-linejoin="round"/>`,
					smoothPathSVG(a.Points), col, HighlighterAlpha(a.Color), max(float32(16), sw*4.8))
			}

		case ToolCounter:
			r := CounterRadius(a)
			cx, cy := a.Start.X, a.Start.Y
			ring := counterRingColor(a.Color)
			ringCol := hexColor(ring)
			if ring.A < 255 {
				ringCol = rgbaCSS(ring)
			}
			fmt.Fprintf(&sb, `<circle cx="%.1f" cy="%.1f" r="%.1f" fill="rgba(0,0,0,0.10)"/>`, cx, cy+2.4, r+2.2)
			fmt.Fprintf(&sb, `<circle cx="%.1f" cy="%.1f" r="%.1f" fill="rgba(0,0,0,0.18)"/>`, cx, cy+1.4, r+0.6)
			fmt.Fprintf(&sb, `<circle cx="%.1f" cy="%.1f" r="%.1f" fill="none" stroke="rgba(15,23,42,0.14)" stroke-width="0.9"/>`, cx, cy, r+0.9)
			fmt.Fprintf(&sb, `<circle cx="%.1f" cy="%.1f" r="%.1f" fill="%s" stroke="%s" stroke-width="2"/>`, cx, cy, r, col, ringCol)
			fmt.Fprintf(&sb, `<text x="%.1f" y="%.1f" fill="%s" font-family="%s" font-size="%.1f" font-weight="700" text-anchor="middle" dominant-baseline="central">%d</text>`,
				cx, cy, hexColor(ContrastInk(a.Color)), defaultSVGUIFontFamily(), r*1.04, a.CounterNum)

		case ToolText:
			writeTextAnnotationSVG(&sb, a, col)

		case ToolLoupe:
			writeLoupeAnnotationSVG(&sb, a)
		case ToolMeasure:
			writeMeasureAnnotationSVG(&sb, a, w, col, halo, hasHalo, writeLine)
		}
	}

	sb.WriteString(`</svg>`)
	return []byte(sb.String())
}

func clamp01(v float64) float64 { return min(1.0, max(0.0, v)) }

// applyLoupe rasterizes an optical magnified lens callout directly from unmodified src into dst.
func applyLoupe(dst, src *image.RGBA, a Annotation) {
	if dst == nil || src == nil {
		return
	}
	minX, minY, maxX, maxY := a.Bounds()
	w := maxX - minX
	h := maxY - minY
	if w < 6 || h < 6 {
		return
	}
	sb := src.Bounds()
	sw, sh := sb.Dx(), sb.Dy()
	if sw <= 0 || sh <= 0 {
		return
	}
	bounds := image.Rect(0, 0, dst.Bounds().Dx(), dst.Bounds().Dy())
	r := image.Rect(
		int(math.Floor(float64(minX))),
		int(math.Floor(float64(minY))),
		int(math.Ceil(float64(maxX))),
		int(math.Ceil(float64(maxY))),
	).Intersect(bounds)
	if r.Empty() {
		return
	}

	zoom := float64(ClampLoupeZoom(a.LoupeZoom))
	invZoom := 1.0 / zoom
	lcx, lcy := float64(minX+maxX)*0.5, float64(minY+maxY)*0.5
	lrx, lry := max(1.0, float64(w)*0.5), max(1.0, float64(h)*0.5)
	fc := LoupeFocusCenter(a)
	fx, fy := float64(fc.X), float64(fc.Y)

	rad := float64(loupeCornerRadius(w, h, a.LoupeRect))
	pix, stride := dst.Pix, dst.Stride
	spix, sstride := src.Pix, src.Stride

	sampleNearest := func(sx, sy float64) (float64, float64, float64) {
		ix := int(math.Floor(sx))
		iy := int(math.Floor(sy))
		if ix < 0 {
			ix = 0
		} else if ix >= sw {
			ix = sw - 1
		}
		if iy < 0 {
			iy = 0
		} else if iy >= sh {
			iy = sh - 1
		}
		o := iy*sstride + ix*4
		return float64(spix[o]), float64(spix[o+1]), float64(spix[o+2])
	}

	sampleBilinear := func(sx, sy float64) (float64, float64, float64) {
		sx = min(float64(sw-1), max(0.0, sx-0.5))
		sy = min(float64(sh-1), max(0.0, sy-0.5))
		x0 := int(math.Floor(sx))
		y0 := int(math.Floor(sy))
		x1 := min(sw-1, x0+1)
		y1 := min(sh-1, y0+1)
		tx, ty := sx-float64(x0), sy-float64(y0)
		w00 := (1 - tx) * (1 - ty)
		w10 := tx * (1 - ty)
		w01 := (1 - tx) * ty
		w11 := tx * ty
		o00 := y0*sstride + x0*4
		o10 := y0*sstride + x1*4
		o01 := y1*sstride + x0*4
		o11 := y1*sstride + x1*4
		cr := float64(spix[o00])*w00 + float64(spix[o10])*w10 + float64(spix[o01])*w01 + float64(spix[o11])*w11
		cg := float64(spix[o00+1])*w00 + float64(spix[o10+1])*w10 + float64(spix[o01+1])*w01 + float64(spix[o11+1])*w11
		cb := float64(spix[o00+2])*w00 + float64(spix[o10+2])*w10 + float64(spix[o01+2])*w01 + float64(spix[o11+2])*w11
		return cr, cg, cb
	}

	for y := r.Min.Y; y < r.Max.Y; y++ {
		dy := float64(y) + 0.5 - lcy
		row := y * stride
		for x := r.Min.X; x < r.Max.X; x++ {
			dx := float64(x) + 0.5 - lcx
			var sd float64
			if !a.LoupeRect {
				// Approximate Euclidean SDF for ellipse/circle
				nx, ny := dx/lrx, dy/lry
				ell := math.Hypot(nx, ny)
				if ell <= 1e-6 {
					sd = -min(lrx, lry)
				} else {
					grad := math.Hypot(nx/lrx, ny/lry)
					sd = (ell - 1.0) / max(1e-6, grad)
				}
			} else {
				sd = roundedRectSDF(float64(x)+0.5, float64(y)+0.5, float64(minX), float64(minY), float64(maxX), float64(maxY), rad)
			}
			if sd >= 0.75 {
				continue
			}
			cov := 1.0
			if sd > -0.75 {
				cov = clamp01((0.75 - sd) / 1.5)
			}

			sx := fx + dx*invZoom
			sy := fy + dy*invZoom
			var cr, cg, cb float64
			if a.LoupePixelated {
				cr, cg, cb = sampleNearest(sx, sy)
				if zoom >= 3.0 {
					// Subtle optical pixel-grid etching when inspecting at >= 3x
					fxFrac := sx - math.Floor(sx)
					fyFrac := sy - math.Floor(sy)
					if fxFrac < invZoom || fyFrac < invZoom {
						cr = cr*0.88 + 255*0.06
						cg = cg*0.88 + 255*0.06
						cb = cb*0.88 + 255*0.06
					}
				}
			} else {
				cr, cg, cb = sampleBilinear(sx, sy)
			}
			// Subtle top-left glass specular sheen near inner rim
			if sd > -2.4 && sd < -0.2 && dy < 0 {
				rim := (1.0 - math.Abs(sd+1.3)/1.1) * clamp01(-dy/lry) * 26.0
				cr, cg, cb = min(255, cr+rim), min(255, cg+rim), min(255, cb+rim)
			}
			writeMaskedPixel(pix, row+x*4, cr, cg, cb, cov)
		}
	}
}

func writeLoupeAnnotationSVG(sb *strings.Builder, a Annotation) {
	minX, minY, maxX, maxY := a.Bounds()
	w, h := maxX-minX, maxY-minY
	if w < 6 || h < 6 {
		return
	}
	col := hexColor(loupeAccentColor(a.Color))
	z := ClampLoupeZoom(a.LoupeZoom)
	if a.HasLoupeTarget {
		lcx, lcy := (minX+maxX)*0.5, (minY+maxY)*0.5
		fx, fy := a.LoupeTarget.X, a.LoupeTarget.Y
		if math.Hypot(float64(fx-lcx), float64(fy-lcy)) > 8 {
			tw, th := w/z, h/z
			if x0, y0, x1, y1, ok := loupeLeaderSegment(minX, minY, maxX, maxY, fx, fy, z, a.LoupeRect); ok {
				fmt.Fprintf(sb, `<line x1="%.1f" y1="%.1f" x2="%.1f" y2="%.1f" stroke="rgba(0,0,0,0.34)" stroke-width="3.2" stroke-linecap="round"/>`, x0, y0, x1, y1)
				fmt.Fprintf(sb, `<line x1="%.1f" y1="%.1f" x2="%.1f" y2="%.1f" stroke="%s" stroke-width="1.8" stroke-linecap="round"/>`, x0, y0, x1, y1, col)
			}
			if !a.LoupeRect {
				fmt.Fprintf(sb, `<ellipse cx="%.1f" cy="%.1f" rx="%.1f" ry="%.1f" fill="none" stroke="rgba(0,0,0,0.36)" stroke-width="3.0"/>`, fx, fy, tw*0.5, th*0.5)
				fmt.Fprintf(sb, `<ellipse cx="%.1f" cy="%.1f" rx="%.1f" ry="%.1f" fill="none" stroke="%s" stroke-width="1.6"/>`, fx, fy, tw*0.5, th*0.5, col)
			} else {
				tRad := loupeCornerRadius(tw, th, true)
				fmt.Fprintf(sb, `<rect x="%.1f" y="%.1f" width="%.1f" height="%.1f" rx="%.1f" fill="none" stroke="rgba(0,0,0,0.36)" stroke-width="3.0"/>`, fx-tw*0.5, fy-th*0.5, tw, th, tRad)
				fmt.Fprintf(sb, `<rect x="%.1f" y="%.1f" width="%.1f" height="%.1f" rx="%.1f" fill="none" stroke="%s" stroke-width="1.6"/>`, fx-tw*0.5, fy-th*0.5, tw, th, tRad, col)
			}
		}
	}
	if !a.LoupeRect {
		cx, cy := (minX+maxX)*0.5, (minY+maxY)*0.5
		rx, ry := w*0.5, h*0.5
		fmt.Fprintf(sb, `<ellipse cx="%.1f" cy="%.1f" rx="%.1f" ry="%.1f" fill="none" stroke="rgba(0,0,0,0.28)" stroke-width="4.2"/>`, cx, cy+1.5, rx+0.5, ry+0.5)
		fmt.Fprintf(sb, `<ellipse cx="%.1f" cy="%.1f" rx="%.1f" ry="%.1f" fill="none" stroke="%s" stroke-width="2.4"/>`, cx, cy, rx, ry, col)
		if rx > 6 && ry > 6 {
			fmt.Fprintf(sb, `<ellipse cx="%.1f" cy="%.1f" rx="%.1f" ry="%.1f" fill="none" stroke="rgba(255,255,255,0.42)" stroke-width="1.0"/>`, cx, cy, rx-1.5, ry-1.5)
		}
	} else {
		rad := loupeCornerRadius(w, h, true)
		fmt.Fprintf(sb, `<rect x="%.1f" y="%.1f" width="%.1f" height="%.1f" rx="%.1f" fill="none" stroke="rgba(0,0,0,0.28)" stroke-width="4.2"/>`, minX-0.5, minY+1.0, w+1, h+1, rad+0.5)
		fmt.Fprintf(sb, `<rect x="%.1f" y="%.1f" width="%.1f" height="%.1f" rx="%.1f" fill="none" stroke="%s" stroke-width="2.4"/>`, minX, minY, w, h, rad, col)
		if w > 12 && h > 12 {
			fmt.Fprintf(sb, `<rect x="%.1f" y="%.1f" width="%.1f" height="%.1f" rx="%.1f" fill="none" stroke="rgba(255,255,255,0.42)" stroke-width="1.0"/>`, minX+1.5, minY+1.5, w-3, h-3, max(0, rad-1.5))
		}
	}
}

func defaultSVGUIFontFamily() string {
	if runtime.GOOS == "darwin" {
		return "SF Pro Text, Helvetica Neue, sans-serif"
	}
	return "Segoe UI, sans-serif"
}

func defaultSVGTextFontFallback() string {
	if runtime.GOOS == "darwin" {
		return "SF Pro Text, PingFang SC, Helvetica Neue, sans-serif"
	}
	return "Segoe UI, Microsoft YaHei UI, sans-serif"
}

func defaultSVGMonoFontFamily() string {
	if runtime.GOOS == "darwin" {
		return "SF Mono, Menlo, monospace"
	}
	return "Segoe UI, Consolas, monospace"
}

// SVGTextFontFamily returns an SVG-safe font-family fallback list suitable for CJK + Latin text.
func SVGTextFontFamily(custom string) string {
	return svgTextFontFamily(custom)
}

func svgTextFontFamily(custom string) string {
	fallback := defaultSVGTextFontFallback()
	f := strings.TrimSpace(custom)
	f = strings.ReplaceAll(f, `"`, "")
	f = strings.ReplaceAll(f, `'`, "")
	if f == "" {
		return fallback
	}
	return html.EscapeString(f) + ", " + fallback
}

func writeTextAnnotationSVG(sb *strings.Builder, a Annotation, col string) {
	txt := strings.TrimRight(strings.ReplaceAll(a.Text, "\r\n", "\n"), "\n")
	if strings.TrimSpace(txt) == "" {
		return
	}
	fs := ClampFontSizePx(a.FontSize)
	fontFam := svgTextFontFamily(a.FontFamily)
	lines := strings.Split(txt, "\n")
	m := MeasureTextAnnotation(a)
	lineBaselineY := func(i int) float32 {
		if i < len(m.Lines) {
			return a.Start.Y + m.Lines[i].Baseline
		}
		return a.Start.Y + float32(i)*fs*TextLineHeightFactor + fs*0.85
	}

	if a.Filled {
		px, py := a.Start.X+m.PillX, a.Start.Y+m.PillY
		pillW, pillH, rad := m.PillW, m.PillH, m.Rad
		txtCol := hexColor(ContrastInk(a.Color))
		fmt.Fprintf(sb, `<rect x="%.1f" y="%.1f" width="%.1f" height="%.1f" rx="%.1f" fill="rgba(0,0,0,0.10)"/>`, px-1, py+3.0, pillW+2, pillH+2, rad+1)
		fmt.Fprintf(sb, `<rect x="%.1f" y="%.1f" width="%.1f" height="%.1f" rx="%.1f" fill="rgba(0,0,0,0.16)"/>`, px, py+1.5, pillW, pillH, rad)
		fmt.Fprintf(sb, `<rect x="%.1f" y="%.1f" width="%.1f" height="%.1f" rx="%.1f" fill="%s" stroke="%s" stroke-width="1.0"/>`, px, py, pillW, pillH, rad, col, rgbaCSS(PillBorderColor(a.Color)))
		if !IsLightColor(a.Color) && pillW > 6 && pillH > 6 {
			fmt.Fprintf(sb, `<rect x="%.1f" y="%.1f" width="%.1f" height="%.1f" rx="%.1f" fill="none" stroke="rgba(255,255,255,0.16)" stroke-width="0.75"/>`, px+0.8, py+0.8, pillW-1.6, pillH-1.6, max(0, rad-0.8))
		}
		for i, line := range lines {
			if line != "" {
				fmt.Fprintf(sb, `<text x="%.1f" y="%.1f" fill="%s" font-family="%s" font-size="%.1f" font-weight="%d" dominant-baseline="alphabetic">%s</text>`,
					a.Start.X, lineBaselineY(i), txtCol, fontFam, fs, TextAnnotationWeight, html.EscapeString(line))
			}
		}
		return
	}
	haloCSS := rgbaCSS(TextHaloColor(a.Color))
	haloW := min(float32(4.4), max(float32(2.2), fs*0.14))
	for i, line := range lines {
		if line != "" {
			by := lineBaselineY(i)
			escaped := html.EscapeString(line)
			fmt.Fprintf(sb, `<text x="%.1f" y="%.1f" fill="rgba(0,0,0,0.12)" stroke="rgba(0,0,0,0.09)" stroke-width="%.1f" stroke-linejoin="round" paint-order="stroke fill" font-family="%s" font-size="%.1f" font-weight="%d" dominant-baseline="alphabetic">%s</text>`,
				a.Start.X, by+1.4, haloW+0.8, fontFam, fs, TextAnnotationWeight, escaped)
			fmt.Fprintf(sb, `<text x="%.1f" y="%.1f" fill="%s" stroke="%s" stroke-width="%.1f" stroke-linejoin="round" paint-order="stroke fill" font-family="%s" font-size="%.1f" font-weight="%d" dominant-baseline="alphabetic">%s</text>`,
				a.Start.X, by, col, haloCSS, haloW, fontFam, fs, TextAnnotationWeight, escaped)
		}
	}
}

func writeMeasureAnnotationSVG(sb *strings.Builder, a Annotation, w int, col string, halo ui.Color, hasHalo bool, writeLine func(x1, y1, x2, y2 float32, stroke string, width float32)) {
	sc := a.StrokeWidth
	if sc < 1 || sc > 4 {
		sc = 1
	}
	ox, oy := a.Start.X, a.Start.Y
	lx, rx := float32(a.MeasLeft), float32(a.MeasRight)
	ty, by := float32(a.MeasTop), float32(a.MeasBottom)
	tick := 5 * sc
	if hasHalo {
		writeLine(lx, oy, rx, oy, rgbaCSS(halo), 3.0*sc)
		writeLine(lx, oy-tick, lx, oy+tick, rgbaCSS(halo), 3.0*sc)
		writeLine(rx, oy-tick, rx, oy+tick, rgbaCSS(halo), 3.0*sc)
		writeLine(ox, ty, ox, by, rgbaCSS(halo), 3.0*sc)
		writeLine(ox-tick, ty, ox+tick, ty, rgbaCSS(halo), 3.0*sc)
		writeLine(ox-tick, by, ox+tick, by, rgbaCSS(halo), 3.0*sc)
	}
	writeLine(lx, oy, rx, oy, col, 1.5*sc)
	writeLine(lx, oy-tick, lx, oy+tick, col, 1.5*sc)
	writeLine(rx, oy-tick, rx, oy+tick, col, 1.5*sc)
	writeLine(ox, ty, ox, by, col, 1.5*sc)
	writeLine(ox-tick, ty, ox+tick, ty, col, 1.5*sc)
	writeLine(ox-tick, by, ox+tick, by, col, 1.5*sc)

	label := fmt.Sprintf("%d × %d px", a.MeasRight-a.MeasLeft+1, a.MeasBottom-a.MeasTop+1)
	bw := (float32(len(label))*7.4 + 16) * sc
	bh := 22 * sc
	bx, pillY := ox+8*sc, oy-bh-4*sc
	if bx+bw > float32(w) {
		bx = ox - bw - 8*sc
	}
	if pillY < 4*sc {
		pillY = oy + 8*sc
	}
	pr := bh * 0.5
	fmt.Fprintf(sb, `<rect x="%.1f" y="%.1f" width="%.1f" height="%.1f" rx="%.1f" fill="rgba(0,0,0,0.16)"/>`, bx, pillY+1.5*sc, bw, bh, pr)
	fmt.Fprintf(sb, `<rect x="%.1f" y="%.1f" width="%.1f" height="%.1f" rx="%.1f" fill="%s" stroke="%s" stroke-width="%.1f"/>`, bx, pillY, bw, bh, pr, col, rgbaCSS(PillBorderColor(a.Color)), sc)
	fmt.Fprintf(sb, `<text x="%.1f" y="%.1f" fill="%s" font-family="%s" font-size="%.1f" font-weight="600" text-anchor="middle" dominant-baseline="central">%s</text>`,
		bx+bw/2, pillY+bh/2, hexColor(ContrastInk(a.Color)), defaultSVGMonoFontFamily(), 11.5*sc, label)
}

// taperedArrowGeom holds the smooth Bezier control points of a modern sculpted tapered arrow
// (semicircular rounded tail cap, graceful tapered shaft, swept-back chevron barbs with micro-fillets).
type taperedArrowGeom struct {
	tailL, tailR         [2]float32
	tailLCtrl, tailRCtrl [2]float32
	tailApex             [2]float32
	neckL, neckR         [2]float32
	wingLIn, wingL       [2]float32
	wingLOut             [2]float32
	tipL, tip, tipR      [2]float32
	wingROut, wingR      [2]float32
	wingRIn              [2]float32
}

func lerpPt2(a, b [2]float32, t float32) [2]float32 {
	return [2]float32{a[0] + (b[0]-a[0])*t, a[1] + (b[1]-a[1])*t}
}

func computeTaperedArrow(x0, y0, x1, y1, sw float32) (taperedArrowGeom, bool) {
	dx, dy := float64(x1-x0), float64(y1-y0)
	length := math.Hypot(dx, dy)
	if length < 4 {
		return taperedArrowGeom{}, false
	}
	ux, uy := dx/length, dy/length
	px, py := -uy, ux

	headLen := min(length*0.40, max(14.5, float64(sw)*4.2))
	headHalfW := headLen * 0.43
	neckHalfW := max(1.9, float64(sw)*0.58)
	tailHalfW := max(1.0, float64(sw)*0.24)

	nx, ny := float64(x0)+ux*(length-headLen*0.78), float64(y0)+uy*(length-headLen*0.78)
	baseX, baseY := float64(x0)+ux*(length-headLen), float64(y0)+uy*(length-headLen)

	tailL := [2]float32{float32(float64(x0) + px*tailHalfW), float32(float64(y0) + py*tailHalfW)}
	tailR := [2]float32{float32(float64(x0) - px*tailHalfW), float32(float64(y0) - py*tailHalfW)}
	tailApex := [2]float32{float32(float64(x0) - ux*tailHalfW), float32(float64(y0) - uy*tailHalfW)}
	tailLCtrl := [2]float32{float32(float64(tailL[0]) - ux*tailHalfW), float32(float64(tailL[1]) - uy*tailHalfW)}
	tailRCtrl := [2]float32{float32(float64(tailR[0]) - ux*tailHalfW), float32(float64(tailR[1]) - uy*tailHalfW)}

	neckL := [2]float32{float32(nx + px*neckHalfW), float32(ny + py*neckHalfW)}
	neckR := [2]float32{float32(nx - px*neckHalfW), float32(ny - py*neckHalfW)}
	wingL := [2]float32{float32(baseX + px*headHalfW), float32(baseY + py*headHalfW)}
	wingR := [2]float32{float32(baseX - px*headHalfW), float32(baseY - py*headHalfW)}
	tip := [2]float32{x1, y1}

	// Micro-fillets at wingtips & tip keep the silhouette crisp and machined without jagged spikes.
	barbLen := max(1.0, math.Hypot(float64(wingL[0]-neckL[0]), float64(wingL[1]-neckL[1])))
	edgeLen := max(1.0, math.Hypot(float64(tip[0]-wingL[0]), float64(tip[1]-wingL[1])))
	wingRad := min(2.0, min(barbLen*0.32, edgeLen*0.18))
	tipRad := min(1.3, edgeLen*0.08)

	tWingIn := float32(wingRad / barbLen)
	tWingOut := float32(wingRad / edgeLen)
	tTip := float32(tipRad / edgeLen)

	return taperedArrowGeom{
		tailL:     tailL,
		tailR:     tailR,
		tailLCtrl: tailLCtrl,
		tailRCtrl: tailRCtrl,
		tailApex:  tailApex,
		neckL:     neckL,
		neckR:     neckR,
		wingLIn:   lerpPt2(wingL, neckL, tWingIn),
		wingL:     wingL,
		wingLOut:  lerpPt2(wingL, tip, tWingOut),
		tipL:      lerpPt2(tip, wingL, tTip),
		tip:       tip,
		tipR:      lerpPt2(tip, wingR, tTip),
		wingROut:  lerpPt2(wingR, tip, tWingOut),
		wingR:     wingR,
		wingRIn:   lerpPt2(wingR, neckR, tWingIn),
	}, true
}

func taperedArrowSVGPath(x0, y0, x1, y1, sw float32) string {
	g, ok := computeTaperedArrow(x0, y0, x1, y1, sw)
	if !ok {
		return ""
	}
	var sb strings.Builder
	sb.Grow(220)
	fmt.Fprintf(&sb, "M%.1f %.1f L%.1f %.1f L%.1f %.1f Q%.1f %.1f %.1f %.1f L%.1f %.1f Q%.1f %.1f %.1f %.1f L%.1f %.1f Q%.1f %.1f %.1f %.1f L%.1f %.1f L%.1f %.1f Q%.1f %.1f %.1f %.1f Q%.1f %.1f %.1f %.1f Z",
		g.tailL[0], g.tailL[1],
		g.neckL[0], g.neckL[1],
		g.wingLIn[0], g.wingLIn[1],
		g.wingL[0], g.wingL[1], g.wingLOut[0], g.wingLOut[1],
		g.tipL[0], g.tipL[1],
		g.tip[0], g.tip[1], g.tipR[0], g.tipR[1],
		g.wingROut[0], g.wingROut[1],
		g.wingR[0], g.wingR[1], g.wingRIn[0], g.wingRIn[1],
		g.neckR[0], g.neckR[1],
		g.tailR[0], g.tailR[1],
		g.tailRCtrl[0], g.tailRCtrl[1], g.tailApex[0], g.tailApex[1],
		g.tailLCtrl[0], g.tailLCtrl[1], g.tailL[0], g.tailL[1],
	)
	return sb.String()
}

func smoothPathSVG(pts []PointF) string {
	if len(pts) == 0 {
		return ""
	}
	var sb strings.Builder
	sb.Grow(len(pts) * 24)
	fmt.Fprintf(&sb, "M%.1f %.1f", pts[0].X, pts[0].Y)
	if len(pts) == 2 {
		fmt.Fprintf(&sb, " L%.1f %.1f", pts[1].X, pts[1].Y)
		return sb.String()
	}
	for i := 1; i < len(pts)-1; i++ {
		mx := (pts[i].X + pts[i+1].X) * 0.5
		my := (pts[i].Y + pts[i+1].Y) * 0.5
		fmt.Fprintf(&sb, " Q%.1f %.1f %.1f %.1f", pts[i].X, pts[i].Y, mx, my)
	}
	last := pts[len(pts)-1]
	fmt.Fprintf(&sb, " L%.1f %.1f", last.X, last.Y)
	return sb.String()
}
