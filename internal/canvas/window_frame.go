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

// RenderCleanWindow masks src with anti-aliased rounded corners (stripping
// background bleed behind Win11 rounded windows) and optionally composites a
// restrained, macOS-style dual-layer drop shadow on a transparent RGBA canvas.
func RenderCleanWindow(src *image.RGBA, opts CleanWindowOptions) *image.RGBA {
	if src == nil {
		return nil
	}
	w, h := src.Bounds().Dx(), src.Bounds().Dy()
	if w <= 0 || h <= 0 {
		return CloneRGBA(src)
	}

	radius := opts.CornerRadiusPx
	maxR := float64(min(w, h)) * 0.5
	if radius < 0 {
		radius = 0
	} else if radius > maxR {
		radius = maxR
	}

	if radius < 0.5 && !opts.Shadow {
		return CloneRGBA(src)
	}

	scale := opts.Scale
	if scale < 1 {
		scale = 1
	} else if scale > 3 {
		scale = 3
	}

	if !opts.Shadow {
		dst := CloneRGBA(src)
		applyRoundedRectMask(dst, radius)
		return dst
	}

	padX, padTop, padBottom := CleanWindowShadowPadding(scale)
	outW := w + padX*2
	outH := h + padTop + padBottom

	// Build single-channel rounded window silhouette mask at (padX, padTop).
	baseMask := buildRoundedRectAlphaMask(outW, outH, padX, padTop, w, h, radius)

	// Layer 1: tight contact shadow grounding the window edge.
	r1 := max(2, int(math.Round(3.5*scale)))
	offY1 := int(math.Round(2 * scale))
	contactMask := shiftAlphaMaskY(baseMask, outW, outH, offY1)
	boxBlurAlpha3Pass(contactMask, outW, outH, r1)

	// Layer 2: broad directional ambient shadow for natural float.
	r2 := max(4, int(math.Round(11.5*scale)))
	offY2 := int(math.Round(10 * scale))
	keyMask := shiftAlphaMaskY(baseMask, outW, outH, offY2)
	boxBlurAlpha3Pass(keyMask, outW, outH, r2)

	dst := image.NewRGBA(image.Rect(0, 0, outW, outH))
	const (
		contactAlpha = 0.14
		keyAlpha     = 0.24
	)

	// Fill premultiplied black shadow (R=0, G=0, B=0, A=combined).
	for i := 0; i < outW*outH; i++ {
		a1 := float64(contactMask[i]) * contactAlpha
		a2 := float64(keyMask[i]) * keyAlpha
		// SrcOver: a1 + a2*(1 - a1/255)
		comb := a1 + a2*(1.0-a1/255.0)
		if comb > 0.5 {
			if comb > 255 {
				comb = 255
			}
			dst.Pix[i*4+3] = uint8(math.Round(comb))
		}
	}

	// Composite rounded window foreground onto shadow canvas with crisp SrcOver.
	srcOffX, srcOffY := src.Bounds().Min.X, src.Bounds().Min.Y
	rCeil := int(math.Ceil(radius)) + 2
	if rCeil > w/2 {
		rCeil = w / 2
	}
	if rCeil > h/2 {
		rCeil = h / 2
	}

	for y := 0; y < h; y++ {
		sRow := (y)*src.Stride + (0)*4
		dRow := (y+padTop)*dst.Stride + padX*4
		inCornerY := radius >= 0.5 && (y < rCeil || y >= h-rCeil)

		if !inCornerY {
			// Fast path: interior horizontal scanlines are fully opaque across width.
			copy(dst.Pix[dRow:dRow+w*4], src.Pix[sRow:sRow+w*4])
			// Ensure alpha=255 for opaque window pixels if source had full alpha.
			continue
		}

		for x := 0; x < w; x++ {
			so := (y)*src.Stride + (x)*4
			do := dRow + x*4
			cov := 1.0
			if x < rCeil || x >= w-rCeil {
				cov = roundedCornerCoverage(x, y, w, h, radius)
			}
			if cov <= 0 {
				continue
			}
			sr := float64(src.Pix[so+0]) * cov
			sg := float64(src.Pix[so+1]) * cov
			sb := float64(src.Pix[so+2]) * cov
			sa := float64(src.Pix[so+3]) * cov

			if sa >= 254.5 {
				dst.Pix[do+0] = clampByteFloat(sr)
				dst.Pix[do+1] = clampByteFloat(sg)
				dst.Pix[do+2] = clampByteFloat(sb)
				dst.Pix[do+3] = 255
				continue
			}
			// Premultiplied SrcOver onto black shadow (dst RGB is 0).
			da := float64(dst.Pix[do+3])
			outA := sa + da*(1.0-sa/255.0)
			if outA > 255 {
				outA = 255
			}
			aByte := clampByteFloat(outA)
			dst.Pix[do+0] = min(aByte, clampByteFloat(sr))
			dst.Pix[do+1] = min(aByte, clampByteFloat(sg))
			dst.Pix[do+2] = min(aByte, clampByteFloat(sb))
			dst.Pix[do+3] = aByte
		}
		_ = srcOffX
		_ = srcOffY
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

func buildRoundedRectAlphaMask(outW, outH, offX, offY, w, h int, radius float64) []uint8 {
	mask := make([]uint8, outW*outH)
	rCeil := int(math.Ceil(radius)) + 2
	if rCeil > w/2 {
		rCeil = w / 2
	}
	if rCeil > h/2 {
		rCeil = h / 2
	}
	for y := 0; y < h; y++ {
		dy := y + offY
		if dy < 0 || dy >= outH {
			continue
		}
		row := dy * outW
		inCornerY := radius >= 0.5 && (y < rCeil || y >= h-rCeil)
		if !inCornerY {
			start := row + offX
			for x := 0; x < w; x++ {
				mask[start+x] = 255
			}
			continue
		}
		for x := 0; x < w; x++ {
			cov := 1.0
			if x < rCeil || x >= w-rCeil {
				cov = roundedCornerCoverage(x, y, w, h, radius)
			}
			if cov > 0 {
				mask[row+offX+x] = clampByteFloat(255.0 * cov)
			}
		}
	}
	return mask
}

func shiftAlphaMaskY(src []uint8, w, h, dy int) []uint8 {
	dst := make([]uint8, w*h)
	for y := 0; y < h; y++ {
		sy := y - dy
		if sy < 0 || sy >= h {
			continue
		}
		copy(dst[y*w:(y+1)*w], src[sy*w:(sy+1)*w])
	}
	return dst
}

// boxBlurAlpha3Pass runs a 3-pass separable O(W*H) running-sum box blur on a
// single-channel alpha plane, closely approximating a smooth Gaussian shadow.
func boxBlurAlpha3Pass(buf []uint8, w, h, radius int) {
	if radius <= 0 || w <= 1 || h <= 1 {
		return
	}
	tmp := make([]uint8, w*h)
	for pass := 0; pass < 3; pass++ {
		boxBlurAlphaH(buf, tmp, w, h, radius)
		boxBlurAlphaV(tmp, buf, w, h, radius)
	}
}

func boxBlurAlphaH(src, dst []uint8, w, h, r int) {
	win := 2*r + 1
	half := win / 2
	for y := 0; y < h; y++ {
		row := y * w
		sum := int(src[row]) * (r + 1)
		for i := 1; i <= r; i++ {
			ix := i
			if ix >= w {
				ix = w - 1
			}
			sum += int(src[row+ix])
		}
		for x := 0; x < w; x++ {
			dst[row+x] = uint8((sum + half) / win)
			remX := x - r
			if remX < 0 {
				remX = 0
			}
			addX := x + r + 1
			if addX >= w {
				addX = w - 1
			}
			sum += int(src[row+addX]) - int(src[row+remX])
		}
	}
}

func boxBlurAlphaV(src, dst []uint8, w, h, r int) {
	win := 2*r + 1
	half := win / 2
	for x := 0; x < w; x++ {
		sum := int(src[x]) * (r + 1)
		for i := 1; i <= r; i++ {
			iy := i
			if iy >= h {
				iy = h - 1
			}
			sum += int(src[iy*w+x])
		}
		for y := 0; y < h; y++ {
			dst[y*w+x] = uint8((sum + half) / win)
			remY := y - r
			if remY < 0 {
				remY = 0
			}
			addY := y + r + 1
			if addY >= h {
				addY = h - 1
			}
			sum += int(src[addY*w+x]) - int(src[remY*w+x])
		}
	}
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
