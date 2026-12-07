package canvas

import (
	"image"
	"math"
)

// CleanWindowOptions configures clean rounded-corner window capture export.
type CleanWindowOptions struct {
	CornerRadiusPx float64 // physical pixel corner radius (e.g. 8*scale on Win11)
	Shadow         bool    // add subtle natural dual-layer drop shadow on transparent canvas
	Scale          float64 // display scale factor (for DPI-consistent shadow softness & offset)
}

// CleanWindowShadowPadding returns the transparent canvas padding (left/right, top, bottom)
// in physical pixels added when opts.Shadow is enabled.
func CleanWindowShadowPadding(scale float64) (padX, padTop, padBottom int) {
	s := min(3.0, max(1.0, scale))
	return int(math.Round(28 * s)), int(math.Round(18 * s)), int(math.Round(38 * s))
}

// Precomputed LUT for 0.5*erfc(t) over [-3.5, 3.5] to avoid per-pixel math.Erfc.
const (
	erfcLUTMin  = -3.5
	erfcLUTMax  = 3.5
	erfcLUTSize = 512
	erfcLUTStep = (erfcLUTMax - erfcLUTMin) / float64(erfcLUTSize-1)
	erfcInvStep = float64(erfcLUTSize-1) / (erfcLUTMax - erfcLUTMin)
)

var erfcLUT [erfcLUTSize]float64

func init() {
	for i := range erfcLUTSize {
		erfcLUT[i] = 0.5 * math.Erfc(erfcLUTMin+float64(i)*erfcLUTStep)
	}
}

func fastHalfErfc(t float64) float64 {
	if t <= erfcLUTMin {
		return 1.0
	}
	if t >= erfcLUTMax {
		return 0.0
	}
	pos := (t - erfcLUTMin) * erfcInvStep
	idx := int(pos)
	if idx >= erfcLUTSize-1 {
		return erfcLUT[erfcLUTSize-1]
	}
	return erfcLUT[idx] + (erfcLUT[idx+1]-erfcLUT[idx])*(pos-float64(idx))
}

// RenderCleanWindow masks src with anti-aliased rounded corners and optionally composites
// a dual-layer drop shadow on a transparent canvas without mutating src.
func RenderCleanWindow(src *image.RGBA, opts CleanWindowOptions) *image.RGBA {
	if src == nil {
		return nil
	}
	if src.Bounds().Dx() <= 0 || src.Bounds().Dy() <= 0 || !opts.Shadow {
		return RenderCleanWindowInPlace(CloneRGBA(src), opts)
	}
	return RenderCleanWindowInPlace(src, opts)
}

// RenderCleanWindowInPlace applies rounded-corner masking in place when opts.Shadow is false,
// or allocates a padded canvas with analytical dual-layer drop shadow when opts.Shadow is true.
func RenderCleanWindowInPlace(src *image.RGBA, opts CleanWindowOptions) *image.RGBA {
	if src == nil {
		return nil
	}
	w, h := src.Bounds().Dx(), src.Bounds().Dy()
	if w <= 0 || h <= 0 {
		return src
	}

	maxR := float64(min(w, h)) * 0.5
	radius := min(maxR, max(0.0, opts.CornerRadiusPx))
	if radius < 0.5 && !opts.Shadow {
		return src
	}

	scale := min(3.0, max(1.0, opts.Scale))
	if !opts.Shadow {
		applyRoundedRectMask(src, radius)
		return src
	}

	padX, padTop, padBottom := CleanWindowShadowPadding(scale)
	outW, outH := w+padX*2, h+padTop+padBottom
	dst := image.NewRGBA(image.Rect(0, 0, outW, outH))

	// Dual-layer macOS-inspired shadow parameters (contact + airy directional key).
	const (
		contactAlpha = 0.14 * 255.0
		keyAlpha     = 0.24 * 255.0
	)
	x0, x1 := float64(padX), float64(padX+w)
	y0Contact, y1Contact := float64(padTop)+2.0*scale, float64(padTop+h)+2.0*scale
	y0Key, y1Key := float64(padTop)+10.0*scale, float64(padTop+h)+10.0*scale
	invSig1 := 1.0 / (3.8 * scale * math.Sqrt2)
	invSig2 := 1.0 / (12.5 * scale * math.Sqrt2)
	rKey := min(maxR, radius+scale*1.5)

	shadowAlphaAt := func(px, py float64) uint8 {
		a1 := fastHalfErfc(roundedRectSDF(px, py, x0, y0Contact, x1, y1Contact, radius)*invSig1) * contactAlpha
		a2 := fastHalfErfc(roundedRectSDF(px, py, x0, y0Key, x1, y1Key, rKey)*invSig2) * keyAlpha
		return clampByteF(a1 + a2*(1.0-a1/255.0))
	}
	fillShadowSpan := func(dRow int, startX, endX int, py float64) {
		for x := startX; x < endX; x++ {
			if sa := shadowAlphaAt(float64(x)+0.5, py); sa > 0 {
				dst.Pix[dRow+x*4+3] = sa
			}
		}
	}

	rCeil := cornerBandCeil(w, h, radius)
	for y := range outH {
		py := float64(y) + 0.5
		dRow := y * dst.Stride
		if y < padTop || y >= padTop+h {
			fillShadowSpan(dRow, 0, outW, py)
			continue
		}

		fillShadowSpan(dRow, 0, padX, py)
		fillShadowSpan(dRow, padX+w, outW, py)

		sy := y - padTop
		sRow := sy * src.Stride
		if rCeil == 0 || (sy >= rCeil && sy < h-rCeil) {
			copy(dst.Pix[dRow+padX*4:dRow+(padX+w)*4], src.Pix[sRow:sRow+w*4])
			continue
		}

		// Corner rows: fast copy flat middle span, blend only left & right corner bands.
		if midEnd := w - rCeil; midEnd > rCeil {
			copy(dst.Pix[dRow+(padX+rCeil)*4:dRow+(padX+midEnd)*4], src.Pix[sRow+rCeil*4:sRow+midEnd*4])
		}
		blendCornerPixel := func(sx int) {
			so, do := sRow+sx*4, dRow+(padX+sx)*4
			cov := roundedCornerCoverage(sx, sy, w, h, radius)
			if cov >= 1.0 {
				copy(dst.Pix[do:do+4], src.Pix[so:so+4])
				return
			}
			shA := shadowAlphaAt(float64(padX+sx)+0.5, py)
			if cov <= 0 {
				dst.Pix[do+3] = shA
				return
			}
			sa := float64(src.Pix[so+3]) * cov
			aByte := clampByteF(sa + float64(shA)*(1.0-sa/255.0))
			dst.Pix[do+0] = min(aByte, clampByteF(float64(src.Pix[so+0])*cov))
			dst.Pix[do+1] = min(aByte, clampByteF(float64(src.Pix[so+1])*cov))
			dst.Pix[do+2] = min(aByte, clampByteF(float64(src.Pix[so+2])*cov))
			dst.Pix[do+3] = aByte
		}
		for sx := range rCeil {
			blendCornerPixel(sx)
		}
		for sx := w - rCeil; sx < w; sx++ {
			blendCornerPixel(sx)
		}
	}
	return dst
}

func cornerBandCeil(w, h int, radius float64) int {
	if radius < 0.5 {
		return 0
	}
	return min(min(w/2, h/2), int(math.Ceil(radius))+2)
}

func roundedCornerCoverage(x, y, w, h int, radius float64) float64 {
	if radius < 0.5 {
		return 1.0
	}
	sdf := roundedRectSDF(float64(x)+0.5, float64(y)+0.5, 0, 0, float64(w), float64(h), radius)
	return min(1.0, max(0.0, 0.5-sdf))
}

func applyRoundedRectMask(img *image.RGBA, radius float64) {
	if img == nil || radius < 0.5 {
		return
	}
	w, h := img.Bounds().Dx(), img.Bounds().Dy()
	rCeil := cornerBandCeil(w, h, radius)
	maskCorner := func(x0, y0, x1, y1 int) {
		for y := y0; y < y1; y++ {
			row := y * img.Stride
			for x := x0; x < x1; x++ {
				cov := roundedCornerCoverage(x, y, w, h, radius)
				if cov >= 1.0 {
					continue
				}
				o := row + x*4
				if cov <= 0 {
					clear(img.Pix[o : o+4])
					continue
				}
				a := clampByteF(float64(img.Pix[o+3]) * cov)
				img.Pix[o+0] = min(a, clampByteF(float64(img.Pix[o+0])*cov))
				img.Pix[o+1] = min(a, clampByteF(float64(img.Pix[o+1])*cov))
				img.Pix[o+2] = min(a, clampByteF(float64(img.Pix[o+2])*cov))
				img.Pix[o+3] = a
			}
		}
	}
	maskCorner(0, 0, rCeil, rCeil)
	maskCorner(w-rCeil, 0, w, rCeil)
	maskCorner(0, h-rCeil, rCeil, h)
	maskCorner(w-rCeil, h-rCeil, w, h)
}
