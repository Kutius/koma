package winapi

import (
	"image"
	"math"
)

// MeasureResult holds pixel distances from a probe point to the nearest contrasting edges.
type MeasureResult struct {
	OriginX, OriginY        int
	Left, Right, Top, Bottom int
	Width, Height           int
	Valid                   bool
}

// MeasureEdges casts four rays from (x, y) on img to find the nearest contrasting pixel boundaries.
func MeasureEdges(img *image.RGBA, x, y int, sensitivity float64) MeasureResult {
	if img == nil {
		return MeasureResult{}
	}
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	if w <= 0 || h <= 0 || x < 0 || y < 0 || x >= w || y >= h {
		return MeasureResult{}
	}
	if sensitivity <= 0 {
		sensitivity = 28
	}

	pxAt := func(px, py int) (uint8, uint8, uint8) {
		off := (py-b.Min.Y)*img.Stride + (px-b.Min.X)*4
		return img.Pix[off], img.Pix[off+1], img.Pix[off+2]
	}
	r0, g0, b0 := pxAt(x, y)
	weightedThresh := sensitivity * sensitivity * 3.0

	colorDiffSq := func(r1, g1, b1, r2, g2, b2 uint8) float64 {
		rmean := 0.5 * (float64(r1) + float64(r2))
		dr, dg, db := float64(r1)-float64(r2), float64(g1)-float64(g2), float64(b1)-float64(b2)
		return (2+rmean/256.0)*dr*dr + 4*dg*dg + (2+(255-rmean)/256.0)*db*db
	}
	castRay := func(dx, dy int) (int, int) {
		cx, cy := x, y
		for {
			nx, ny := cx+dx, cy+dy
			if nx < 0 || nx >= w || ny < 0 || ny >= h {
				return cx, cy
			}
			r, g, bl := pxAt(nx, ny)
			pr, pg, pb := pxAt(cx, cy)
			if colorDiffSq(r0, g0, b0, r, g, bl) > weightedThresh || colorDiffSq(pr, pg, pb, r, g, bl) > weightedThresh*0.85 {
				return cx, cy
			}
			cx, cy = nx, ny
		}
	}

	left, _ := castRay(-1, 0)
	right, _ := castRay(1, 0)
	_, top := castRay(0, -1)
	_, bottom := castRay(0, 1)

	return MeasureResult{
		OriginX: x, OriginY: y,
		Left: left, Right: right, Top: top, Bottom: bottom,
		Width: right - left + 1, Height: bottom - top + 1,
		Valid: true,
	}
}

func ColorAt(img *image.RGBA, x, y int) (r, g, b uint8, ok bool) {
	if img == nil || x < 0 || y < 0 || x >= img.Bounds().Dx() || y >= img.Bounds().Dy() {
		return 0, 0, 0, false
	}
	off := y*img.Stride + x*4
	return img.Pix[off], img.Pix[off+1], img.Pix[off+2], true
}

func CropRGBA(src *image.RGBA, rect image.Rectangle) *image.RGBA {
	if src == nil {
		return nil
	}
	clamped := rect.Canon().Intersect(src.Bounds())
	if clamped.Empty() {
		return nil
	}
	w, h := clamped.Dx(), clamped.Dy()
	dst := image.NewRGBA(image.Rect(0, 0, w, h))
	for row := range h {
		sOff := (clamped.Min.Y+row-src.Bounds().Min.Y)*src.Stride + (clamped.Min.X-src.Bounds().Min.X)*4
		copy(dst.Pix[row*dst.Stride:row*dst.Stride+w*4], src.Pix[sOff:sOff+w*4])
	}
	return dst
}

func ContrastTextLight(r, g, b uint8) bool {
	return 0.2126*float64(r)+0.7152*float64(g)+0.0722*float64(b) < 145
}

func ClampInt(v, lo, hi int) int       { return min(hi, max(lo, v)) }
func Distance2D(x1, y1, x2, y2 float64) float64 { return math.Hypot(x2-x1, y2-y1) }
