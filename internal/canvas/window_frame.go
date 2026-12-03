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

// CleanWindowShadowPadding returns the transparent canvas padding (left/right,
// top, bottom) in physical pixels added when opts.Shadow is enabled.
func CleanWindowShadowPadding(scale float64) (padX, padTop, padBottom int) {
	if scale < 1 {
		scale = 1
	} else if scale > 3 {
		scale = 3
	}
	return int(math.Round(28 * scale)), int(math.Round(18 * scale)), int(math.Round(38 * scale))
}

// Precomputed LUT for 0.5*erfc(t) over t in [-3.5, 3.5] (outside that range
// Gaussian coverage is < 0.000001 or > 0.999999). Eliminates per-pixel math.Erfc
// while keeping smooth band-free 8-bit shadow gradients.
const (
	erfcLUTMin  = -3.5
	erfcLUTMax  = 3.5
	erfcLUTSize = 512
	erfcLUTStep = (erfcLUTMax - erfcLUTMin) / float64(erfcLUTSize-1)
	erfcInvStep = float64(erfcLUTSize-1) / (erfcLUTMax - erfcLUTMin)
)

var erfcLUT [erfcLUTSize]float64

func init() {
	for i := 0; i < erfcLUTSize; i++ {
		t := erfcLUTMin + float64(i)*erfcLUTStep
		erfcLUT[i] = 0.5 * math.Erfc(t)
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
	frac := pos - float64(idx)
	return erfcLUT[idx] + (erfcLUT[idx+1]-erfcLUT[idx])*frac
}

func windowRoundedSDF(px, py, cx, cy, hx, hy, r float64) float64 {
	qx := math.Abs(px-cx) - (hx - r)
	qy := math.Abs(py-cy) - (hy - r)
	if qx > 0 && qy > 0 {
		return math.Hypot(qx, qy) - r
	}
	if qx > qy {
		return qx - r
	}
	return qy - r
}

// RenderCleanWindow masks src with anti-aliased rounded corners (stripping
// background bleed behind Win11 rounded windows) and optionally composites a
// restrained, macOS-style dual-layer drop shadow on a transparent RGBA canvas.
// It never mutates src; callers that already own an exclusive RGBA buffer should
// prefer RenderCleanWindowInPlace to avoid an unnecessary full-frame copy when
// opts.Shadow is false.
func RenderCleanWindow(src *image.RGBA, opts CleanWindowOptions) *image.RGBA {
	if src == nil {
		return nil
	}
	w, h := src.Bounds().Dx(), src.Bounds().Dy()
	if w <= 0 || h <= 0 {
		return CloneRGBA(src)
	}
	if !opts.Shadow {
		return RenderCleanWindowInPlace(CloneRGBA(src), opts)
	}
	return RenderCleanWindowInPlace(src, opts)
}

// RenderCleanWindowInPlace applies rounded-corner masking directly to src when
// opts.Shadow is false (zero extra full-frame allocation), or allocates a padded
// canvas with analytical dual-layer drop shadow when opts.Shadow is true.
func RenderCleanWindowInPlace(src *image.RGBA, opts CleanWindowOptions) *image.RGBA {
	if src == nil {
		return nil
	}
	w, h := src.Bounds().Dx(), src.Bounds().Dy()
	if w <= 0 || h <= 0 {
		return src
	}

	radius := opts.CornerRadiusPx
	maxR := float64(min(w, h)) * 0.5
	if radius < 0 {
		radius = 0
	} else if radius > maxR {
		radius = maxR
	}

	if radius < 0.5 && !opts.Shadow {
		return src
	}

	scale := opts.Scale
	if scale < 1 {
		scale = 1
	} else if scale > 3 {
		scale = 3
	}

	if !opts.Shadow {
		applyRoundedRectMask(src, radius)
		return src
	}

	padX, padTop, padBottom := CleanWindowShadowPadding(scale)
	outW := w + padX*2
	outH := h + padTop + padBottom
	dst := image.NewRGBA(image.Rect(0, 0, outW, outH))

	hx := float64(w) * 0.5
	hy := float64(h) * 0.5
	cx := float64(padX) + hx
	cy := float64(padTop) + hy

	// Dual-layer macOS-inspired shadow parameters (contact + airy directional key).
	const (
		contactAlpha = 0.14 * 255.0
		keyAlpha     = 0.24 * 255.0
	)
	cy1 := cy + 2.0*scale
	invSig1 := 1.0 / (3.8 * scale * math.Sqrt2)
	cy2 := cy + 10.0*scale
	invSig2 := 1.0 / (12.5 * scale * math.Sqrt2)

	// Slight effective radius expansion under broad blur keeps corners organic.
	rKey := math.Min(maxR, radius+scale*1.5)

	shadowAlphaAt := func(px, py float64) uint8 {
		sdf1 := windowRoundedSDF(px, py, cx, cy1, hx, hy, radius)
		a1 := fastHalfErfc(sdf1*invSig1) * contactAlpha
		sdf2 := windowRoundedSDF(px, py, cx, cy2, hx, hy, rKey)
		a2 := fastHalfErfc(sdf2*invSig2) * keyAlpha
		comb := a1 + a2*(1.0-a1/255.0)
		if comb <= 0.5 {
			return 0
		}
		if comb >= 255.0 {
			return 255
		}
		return uint8(comb + 0.5)
	}

	rCeil := 0
	if radius >= 0.5 {
		rCeil = int(math.Ceil(radius)) + 2
		if rCeil > w/2 {
			rCeil = w / 2
		}
		if rCeil > h/2 {
			rCeil = h / 2
		}
	}

	// Render scanlines: pure shadow in top/bottom margins, shadow + fast interior copy in window rows.
	for y := 0; y < outH; y++ {
		py := float64(y) + 0.5
		dRow := y * dst.Stride

		if y < padTop || y >= padTop+h {
			for x := 0; x < outW; x++ {
				if sa := shadowAlphaAt(float64(x)+0.5, py); sa > 0 {
					dst.Pix[dRow+x*4+3] = sa
				}
			}
			continue
		}

		// Left transparent shadow margin.
		for x := 0; x < padX; x++ {
			if sa := shadowAlphaAt(float64(x)+0.5, py); sa > 0 {
				dst.Pix[dRow+x*4+3] = sa
			}
		}
		// Right transparent shadow margin.
		for x := padX + w; x < outW; x++ {
			if sa := shadowAlphaAt(float64(x)+0.5, py); sa > 0 {
				dst.Pix[dRow+x*4+3] = sa
			}
		}

		// Window scanline.
		sy := y - padTop
		sRow := sy * src.Stride
		inCornerY := rCeil > 0 && (sy < rCeil || sy >= h-rCeil)

		if !inCornerY {
			// Fast path: interior horizontal span copies straight over with zero shadow math.
			copy(dst.Pix[dRow+padX*4:dRow+(padX+w)*4], src.Pix[sRow:sRow+w*4])
			continue
		}

		// Corner rows: copy flat opaque middle span, blend only left & right rCeil corner pixels.
		midStart := rCeil
		midEnd := w - rCeil
		if midEnd > midStart {
			copy(
				dst.Pix[dRow+(padX+midStart)*4:dRow+(padX+midEnd)*4],
				src.Pix[sRow+midStart*4:sRow+midEnd*4],
			)
		}

		blendCornerPixel := func(sx int) {
			so := sRow + sx*4
			do := dRow + (padX+sx)*4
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
			sr := float64(src.Pix[so+0]) * cov
			sg := float64(src.Pix[so+1]) * cov
			sb := float64(src.Pix[so+2]) * cov
			sa := float64(src.Pix[so+3]) * cov
			outA := sa + float64(shA)*(1.0-sa/255.0)
			if outA > 255 {
				outA = 255
			}
			aByte := clampByteFloat(outA)
			dst.Pix[do+0] = min(aByte, clampByteFloat(sr))
			dst.Pix[do+1] = min(aByte, clampByteFloat(sg))
			dst.Pix[do+2] = min(aByte, clampByteFloat(sb))
			dst.Pix[do+3] = aByte
		}

		for sx := 0; sx < rCeil; sx++ {
			blendCornerPixel(sx)
		}
		for sx := w - rCeil; sx < w; sx++ {
			blendCornerPixel(sx)
		}
	}

	return dst
}

func roundedCornerCoverage(x, y, w, h int, radius float64) float64 {
	if radius < 0.5 {
		return 1.0
	}
	px := float64(x) + 0.5
	py := float64(y) + 0.5

	var cx, cy float64
	switch {
	case px < radius && py < radius:
		cx, cy = radius, radius
	case px > float64(w)-radius && py < radius:
		cx, cy = float64(w)-radius, radius
	case px < radius && py > float64(h)-radius:
		cx, cy = radius, float64(h)-radius
	case px > float64(w)-radius && py > float64(h)-radius:
		cx, cy = float64(w)-radius, float64(h)-radius
	default:
		return 1.0
	}

	sdf := math.Hypot(px-cx, py-cy) - radius
	cov := 0.5 - sdf
	if cov <= 0 {
		return 0
	}
	if cov >= 1 {
		return 1
	}
	return cov
}

func applyRoundedRectMask(img *image.RGBA, radius float64) {
	if img == nil || radius < 0.5 {
		return
	}
	w, h := img.Bounds().Dx(), img.Bounds().Dy()
	rCeil := int(math.Ceil(radius)) + 2
	if rCeil > w/2 {
		rCeil = w / 2
	}
	if rCeil > h/2 {
		rCeil = h / 2
	}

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
					img.Pix[o+0] = 0
					img.Pix[o+1] = 0
					img.Pix[o+2] = 0
					img.Pix[o+3] = 0
					continue
				}
				a := clampByteFloat(float64(img.Pix[o+3]) * cov)
				img.Pix[o+0] = min(a, clampByteFloat(float64(img.Pix[o+0])*cov))
				img.Pix[o+1] = min(a, clampByteFloat(float64(img.Pix[o+1])*cov))
				img.Pix[o+2] = min(a, clampByteFloat(float64(img.Pix[o+2])*cov))
				img.Pix[o+3] = a
			}
		}
	}

	maskCorner(0, 0, rCeil, rCeil)
	maskCorner(w-rCeil, 0, w, rCeil)
	maskCorner(0, h-rCeil, rCeil, h)
	maskCorner(w-rCeil, h-rCeil, w, h)
}

func clampByteFloat(v float64) uint8 {
	if v <= 0 {
		return 0
	}
	if v >= 255 {
		return 255
	}
	return uint8(math.Round(v))
}
