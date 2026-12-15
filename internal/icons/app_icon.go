package icons

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"math"
	"slices"
	"sync"

	"koma/resources"
)

var (
	appIconPNGCache      sync.Map // map[int][]byte
	trayTemplatePNGCache sync.Map // map[int][]byte
)

// TrayTemplatePNG returns a crisp monochrome black-and-alpha optical viewfinder
// template icon sized for the macOS menu bar (IconIsTemplate: true), cached per size.
func TrayTemplatePNG(size int) []byte {
	if size <= 0 {
		size = 36
	}
	if cached, ok := trayTemplatePNGCache.Load(size); ok {
		return slices.Clone(cached.([]byte))
	}

	img := image.NewNRGBA(image.Rect(0, 0, size, size))
	s := float64(size)
	cx, cy := s*0.5, s*0.5
	stroke := max(1.8, s*0.095)

	// Rounded viewfinder square frame + centered precision optical aperture ring + lens dot.
	halfFrame := s * 0.37
	cornerR := s * 0.13
	ringR := s * 0.19
	dotR := s * 0.065

	roundedBoxSDF := func(px, py, hx, hy, r float64) float64 {
		qx := math.Abs(px) - (hx - r)
		qy := math.Abs(py) - (hy - r)
		ox := max(0.0, qx)
		oy := max(0.0, qy)
		return math.Hypot(ox, oy) + min(max(qx, qy), 0.0) - r
	}

	for y := range size {
		py := (float64(y) + 0.5) - cy
		for x := range size {
			px := (float64(x) + 0.5) - cx

			// Outer rounded viewfinder border (with subtle corner-bracket optical breaks at cardinal midpoints).
			dBox := math.Abs(roundedBoxSDF(px, py, halfFrame, halfFrame, cornerR)) - stroke*0.5
			// Leave small 20% optical crosshair notches on top/bottom/left/right midpoints for a crisp camera-frame silhouette.
			gapHalf := s * 0.075
			if (math.Abs(px) < gapHalf && math.Abs(py) > halfFrame-stroke*1.5) ||
				(math.Abs(py) < gapHalf && math.Abs(px) > halfFrame-stroke*1.5) {
				dBox = max(dBox, gapHalf-min(math.Abs(px), math.Abs(py)))
			}

			// Inner precision lens ring and center dot.
			dist := math.Hypot(px, py)
			dRing := math.Abs(dist-ringR) - stroke*0.44
			dDot := dist - dotR

			d := min(dBox, min(dRing, dDot))
			cov := min(1.0, max(0.0, 0.5-d))
			if cov > 0.002 {
				img.SetNRGBA(x, y, color.NRGBA{R: 0, G: 0, B: 0, A: clampU8(cov * 255.0)})
			}
		}
	}

	var buf bytes.Buffer
	_ = png.Encode(&buf, img)
	out := buf.Bytes()
	trayTemplatePNGCache.Store(size, out)
	return slices.Clone(out)
}

// AppIconPNG returns Koma's embedded resources/icon.png scaled to size×size as a
// straight-alpha NRGBA PNG, cached per size for zero-overhead reuse.
func AppIconPNG(size int) []byte {
	if size <= 0 {
		size = 128
	}
	if cached, ok := appIconPNGCache.Load(size); ok {
		return slices.Clone(cached.([]byte))
	}

	src, err := png.Decode(bytes.NewReader(resources.IconPNG))
	if err != nil {
		return slices.Clone(resources.IconPNG)
	}
	b := src.Bounds()
	if b.Dx() == size && b.Dy() == size && src.ColorModel() == color.NRGBAModel {
		appIconPNGCache.Store(size, resources.IconPNG)
		return slices.Clone(resources.IconPNG)
	}

	dst := resizeNRGBA(src, size, size)
	var buf bytes.Buffer
	_ = png.Encode(&buf, dst)
	out := buf.Bytes()
	appIconPNGCache.Store(size, out)
	return slices.Clone(out)
}

// resizeNRGBA scales src to dstW×dstH using premultiplied area averaging so
// transparent icon corners stay crisp without dark edge fringing.
func resizeNRGBA(src image.Image, dstW, dstH int) *image.NRGBA {
	sb := src.Bounds()
	sw, sh := sb.Dx(), sb.Dy()
	dst := image.NewNRGBA(image.Rect(0, 0, dstW, dstH))
	if sw <= 0 || sh <= 0 || dstW <= 0 || dstH <= 0 {
		return dst
	}
	scaleX := float64(sw) / float64(dstW)
	scaleY := float64(sh) / float64(dstH)

	for dy := range dstH {
		sy0 := float64(dy) * scaleY
		sy1 := float64(dy+1) * scaleY
		iy0 := max(0, int(math.Floor(sy0)))
		iy1 := min(sh, int(math.Ceil(sy1)))
		for dx := range dstW {
			sx0 := float64(dx) * scaleX
			sx1 := float64(dx+1) * scaleX
			ix0 := max(0, int(math.Floor(sx0)))
			ix1 := min(sw, int(math.Ceil(sx1)))

			var sumR, sumG, sumB, sumA, sumW float64
			for y := iy0; y < iy1; y++ {
				wy := min(sy1, float64(y+1)) - max(sy0, float64(y))
				if wy <= 0 {
					continue
				}
				for x := ix0; x < ix1; x++ {
					wx := min(sx1, float64(x+1)) - max(sx0, float64(x))
					if wx <= 0 {
						continue
					}
					w := wx * wy
					r16, g16, b16, a16 := src.At(sb.Min.X+x, sb.Min.Y+y).RGBA()
					// RGBA() returns premultiplied 16-bit channels in [0, 65535].
					sumR += float64(r16) * w
					sumG += float64(g16) * w
					sumB += float64(b16) * w
					sumA += float64(a16) * w
					sumW += w
				}
			}
			if sumW <= 0 || sumA <= 0 {
				continue
			}
			a := sumA / (sumW * 65535.0)
			if a <= 0.0005 {
				continue
			}
			dst.SetNRGBA(dx, dy, color.NRGBA{
				R: clampU8(sumR / sumA * 255.0),
				G: clampU8(sumG / sumA * 255.0),
				B: clampU8(sumB / sumA * 255.0),
				A: clampU8(a * 255.0),
			})
		}
	}
	return dst
}

func clampU8(v float64) uint8 {
	if v <= 0 {
		return 0
	}
	if v >= 255 {
		return 255
	}
	return uint8(math.Round(v))
}
