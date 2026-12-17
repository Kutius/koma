// Package cutout implements Koma's pure-Go Optical Fold / Cutout Splicing Engine
// ("折叠抽帧 / Koma Cut"): smart drag-axis inference, interior band splicing,
// optical seam rendering, annotation coordinate remapping, and live drag previews.
package cutout

import (
	"fmt"
	"image"
	"math"

	"github.com/egoist/mygo/ui"

	"koma/internal/canvas"
)

// Axis identifies whether a cutout removes a horizontal band of rows or a vertical band of columns.
type Axis uint8

const (
	AxisHorizontal Axis = iota // Removes a horizontal row band [Start, End) (pulls bottom up to meet top)
	AxisVertical               // Removes a vertical column band [Start, End) (pulls right leftwards to meet left)
)

// AxisMode controls how ResolveBand chooses between horizontal and vertical cuts.
type AxisMode uint8

const (
	AxisAuto       AxisMode = iota // Smart inference from drag geometry & image dimensions
	AxisForceHoriz                 // Always remove horizontal row band [y0, y1)
	AxisForceVert                  // Always remove vertical column band [x0, x1)
)

// SeamStyle selects the visual join treatment rendered along a fold cutout.
type SeamStyle uint8

const (
	SeamTear   SeamStyle = iota // "撕线" (Default): anti-aliased fine micro-sawtooth tear line (amplitude ~2.2px*scale, period ~8px*scale) + soft shadow
	SeamCrease                  // "折痕": refined 3px optical paper/glass fold crease + adaptive hairline + 4px outer V-notches
	SeamNone                    // "无痕": pure 0px seamless pixel splice
)

var seamStyleNames = [...]string{
	SeamTear:   "撕线",
	SeamCrease: "折痕",
	SeamNone:   "无痕",
}

// Name returns the localized display name of the seam style.
func (s SeamStyle) Name() string {
	if int(s) >= 0 && int(s) < len(seamStyleNames) {
		return seamStyleNames[s]
	}
	return "撕线"
}

// Band represents a validated interior row or column interval [Start, End) to splice out.
type Band struct {
	Valid bool
	Axis  Axis
	Start int // inclusive pixel coordinate in [0, span) (relative to local 0..W or 0..H)
	End   int // exclusive pixel coordinate in (Start, span)
}

const (
	minCutThickness  = 8
	minAxisSpan      = 24
	minSurvivingSpan = 16
	wideSweepFrac    = 0.70
	maxSweepCross    = 0.85
)

// ResolveBand converts a user drag from (x0, y0) to (x1, y1) in local image coordinates [0..imgW, 0..imgH]
// into a validated interior cutout Band.
// flipAxis (e.g. holding Alt while dragging) inverts the auto-inferred axis when mode == AxisAuto.
func ResolveBand(imgW, imgH int, x0, y0, x1, y1 float32, mode AxisMode, flipAxis bool) Band {
	if imgW <= 0 || imgH <= 0 || !isFinite32(x0) || !isFinite32(y0) || !isFinite32(x1) || !isFinite32(y1) {
		return Band{}
	}

	minX := clamp32(min(x0, x1), 0, float32(imgW))
	maxX := clamp32(max(x0, x1), 0, float32(imgW))
	minY := clamp32(min(y0, y1), 0, float32(imgH))
	maxY := clamp32(max(y0, y1), 0, float32(imgH))

	dx := float64(maxX - minX)
	dy := float64(maxY - minY)

	var axis Axis
	switch mode {
	case AxisForceHoriz:
		axis = AxisHorizontal
	case AxisForceVert:
		axis = AxisVertical
	default:
		axis = inferAutoAxis(imgW, imgH, dx, dy)
	}

	buildFor := func(a Axis) Band {
		if a == AxisHorizontal {
			return buildValidatedBand(AxisHorizontal, imgH, minY, maxY)
		}
		return buildValidatedBand(AxisVertical, imgW, minX, maxX)
	}

	primary := buildFor(axis)
	if mode == AxisAuto && flipAxis {
		flippedAxis := AxisVertical
		if axis == AxisVertical {
			flippedAxis = AxisHorizontal
		}
		if flipped := buildFor(flippedAxis); flipped.Valid {
			return flipped
		}
	}
	return primary
}

func inferAutoAxis(imgW, imgH int, dx, dy float64) Axis {
	w, h := float64(imgW), float64(imgH)
	wideSweep := dx > wideSweepFrac*w && dy < maxSweepCross*h
	tallSweep := dy > wideSweepFrac*h && dx < maxSweepCross*w

	switch {
	case wideSweep && !tallSweep:
		return AxisHorizontal
	case tallSweep && !wideSweep:
		return AxisVertical
	case wideSweep && tallSweep:
		if dy/h <= dx/w {
			return AxisHorizontal
		}
		return AxisVertical
	case dy >= dx:
		return AxisHorizontal
	default:
		return AxisVertical
	}
}

func buildValidatedBand(axis Axis, span int, lo, hi float32) Band {
	if span < minAxisSpan {
		return Band{}
	}
	minMargin := max(4, min(8, span/6))
	start := int(math.Round(float64(lo)))
	end := int(math.Round(float64(hi)))

	if start < minMargin {
		start = minMargin
	}
	if end > span-minMargin {
		end = span - minMargin
	}
	maxCut := span - minSurvivingSpan
	if end-start > maxCut {
		excess := (end - start) - maxCut
		trimLeft := excess / 2
		start += trimLeft
		end -= excess - trimLeft
	}
	if end-start < minCutThickness {
		return Band{}
	}
	return Band{
		Valid: true,
		Axis:  axis,
		Start: start,
		End:   end,
	}
}

// Apply splices out band [band.Start, band.End) from src and renders the optical seam
// along the join line at `band.Start` (scaled by `scale`, default 1.0 if <= 0).
// Returns a newly allocated *image.RGBA with Origin (0,0). If !band.Valid or src == nil, returns nil.
func Apply(src *image.RGBA, band Band, seam SeamStyle, scale float32) *image.RGBA {
	if src == nil || !band.Valid {
		return nil
	}
	sb := src.Bounds()
	srcW, srcH := sb.Dx(), sb.Dy()
	if srcW <= 0 || srcH <= 0 {
		return nil
	}

	span := srcH
	if band.Axis == AxisVertical {
		span = srcW
	}
	cutLen := band.End - band.Start
	if band.Start < 0 || cutLen <= 0 || band.End > span || span-cutLen <= 0 {
		return nil
	}

	sc := float64(scale)
	if !isFinite64(sc) || sc <= 0 {
		sc = 1.0
	}

	dstW, dstH := srcW, srcH-cutLen
	if band.Axis == AxisVertical {
		dstW, dstH = srcW-cutLen, srcH
	}
	dst := image.NewRGBA(image.Rect(0, 0, dstW, dstH))
	copySplicedPixels(dst, src, sb, band, cutLen, dstW, dstH)

	switch seam {
	case SeamNone:
		return dst
	case SeamCrease:
		renderCreaseSeam(dst, band, sc)
	default:
		renderTearSeam(dst, src, sb, band, cutLen, sc)
	}
	return dst
}

func srcPixOffset(src *image.RGBA, sb image.Rectangle, lx, ly int) int {
	return (sb.Min.Y+ly-src.Rect.Min.Y)*src.Stride + (sb.Min.X+lx-src.Rect.Min.X)*4
}

func copySplicedPixels(dst, src *image.RGBA, sb image.Rectangle, band Band, cutLen, dstW, dstH int) {
	if band.Axis == AxisHorizontal {
		rowBytes := dstW * 4
		for y := range band.Start {
			sOff := srcPixOffset(src, sb, 0, y)
			dOff := y * dst.Stride
			copy(dst.Pix[dOff:dOff+rowBytes], src.Pix[sOff:sOff+rowBytes])
		}
		for y := band.Start; y < dstH; y++ {
			sOff := srcPixOffset(src, sb, 0, y+cutLen)
			dOff := y * dst.Stride
			copy(dst.Pix[dOff:dOff+rowBytes], src.Pix[sOff:sOff+rowBytes])
		}
		return
	}

	leftBytes := band.Start * 4
	rightCount := dstW - band.Start
	rightBytes := rightCount * 4
	for y := range dstH {
		dRow := y * dst.Stride
		if leftBytes > 0 {
			sLeft := srcPixOffset(src, sb, 0, y)
			copy(dst.Pix[dRow:dRow+leftBytes], src.Pix[sLeft:sLeft+leftBytes])
		}
		if rightBytes > 0 {
			sRight := srcPixOffset(src, sb, band.End, y)
			copy(dst.Pix[dRow+leftBytes:dRow+leftBytes+rightBytes], src.Pix[sRight:sRight+rightBytes])
		}
	}
}

type seamView struct {
	pix       []byte
	stride    int
	alongLen  int
	acrossLen int
	cutPos    float64
	horiz     bool
}

func newSeamView(dst *image.RGBA, band Band) seamView {
	b := dst.Bounds()
	if band.Axis == AxisHorizontal {
		return seamView{
			pix:       dst.Pix,
			stride:    dst.Stride,
			alongLen:  b.Dx(),
			acrossLen: b.Dy(),
			cutPos:    float64(band.Start),
			horiz:     true,
		}
	}
	return seamView{
		pix:       dst.Pix,
		stride:    dst.Stride,
		alongLen:  b.Dy(),
		acrossLen: b.Dx(),
		cutPos:    float64(band.Start),
		horiz:     false,
	}
}

func (sv seamView) offset(u, v int) int {
	if sv.horiz {
		return v*sv.stride + u*4
	}
	return u*sv.stride + v*4
}

// localSeamLuminance computes a smoothed [0, 1] sRGB perceptual luminance profile along u
// by averaging pixels within ±2px across the seam and a ±12*scale sliding window along u.
func (sv seamView) localSeamLuminance(scale float64) []float64 {
	n := sv.alongLen
	lum := make([]float64, n)
	if n <= 0 || sv.acrossLen <= 0 {
		return lum
	}

	vLo := max(0, int(sv.cutPos)-2)
	vHi := min(sv.acrossLen, int(sv.cutPos)+2)
	colLum := make([]float64, n)
	for u := range n {
		var sum float64
		var cnt int
		for v := vLo; v < vHi; v++ {
			off := sv.offset(u, v)
			sum += (0.2126*float64(sv.pix[off]) + 0.7152*float64(sv.pix[off+1]) + 0.0722*float64(sv.pix[off+2])) / 255.0
			cnt++
		}
		if cnt > 0 {
			colLum[u] = sum / float64(cnt)
		}
	}

	prefix := make([]float64, n+1)
	for i := range n {
		prefix[i+1] = prefix[i] + colLum[i]
	}
	rad := max(4, int(math.Round(12.0*scale)))
	for u := range n {
		lo := max(0, u-rad)
		hi := min(n, u+rad+1)
		lum[u] = (prefix[hi] - prefix[lo]) / float64(hi-lo)
	}
	return lum
}

func renderCreaseSeam(dst *image.RGBA, band Band, scale float64) {
	sv := newSeamView(dst, band)
	if sv.alongLen <= 0 || sv.acrossLen <= 0 {
		return
	}
	lumProfile := sv.localSeamLuminance(scale)

	bandHalf := max(2, int(math.Ceil(2.8*scale)))
	notchLen := min(float64(sv.alongLen)*0.25, 4.5*scale)
	notchHalfH := 2.6 * scale
	notchInvHyp := 1.0 / math.Hypot(notchLen, notchHalfH)
	if notchLen < 1.5 {
		notchLen = 0
	}
	if notchLen > 0 {
		bandHalf = max(bandHalf, int(math.Ceil(notchHalfH+1.2)))
	}

	vStart := max(0, band.Start-bandHalf)
	vEnd := min(sv.acrossLen, band.Start+bandHalf)

	creaseR, creaseG, creaseB := 15.0, 23.0, 42.0
	glintR, glintG, glintB := 248.0, 250.0, 252.0
	ambientSpan := 2.5 * scale

	for u := range sv.alongLen {
		lum := lumProfile[u]
		lightMix := smoothstep(0.25, 0.78, lum)
		darkMix := 1.0 - lightMix
		distIn := min(float64(u)+0.5, float64(sv.alongLen)-(float64(u)+0.5))

		for v := vStart; v < vEnd; v++ {
			d := (float64(v) + 0.5) - sv.cutPos
			off := sv.offset(u, v)

			// 1. Directional paper-fold ambient shading within ±2.5*scale.
			if d < 0 && -d < ambientSpan {
				t := 1.0 - (-d)/ambientSpan
				darken := t * t * (0.072 + 0.026*lightMix)
				scalePixelRGB(sv.pix, off, 1.0-darken)
			} else if d > 0 && d < ambientSpan {
				t := 1.0 - d/ambientSpan
				if lightMix < 0.72 {
					lift := t * t * (0.088 * darkMix)
					blendOverPremul(sv.pix, off, glintR, glintG, glintB, lift)
				} else {
					softShadow := t * t * (0.042 * lightMix)
					scalePixelRGB(sv.pix, off, 1.0-softShadow)
				}
			}

			// 2. Razor-crisp 1px*scale adaptive dual-tone optical hairline right along cutPos.
			upperCov := intervalCoverage(d, -0.75*scale, 0.25*scale)
			if upperCov > 0 {
				alpha := upperCov * (0.20 + 0.06*lightMix)
				blendOverPremul(sv.pix, off, creaseR, creaseG, creaseB, alpha)
			}
			lowerCov := intervalCoverage(d, 0.05*scale, 1.05*scale)
			if lowerCov > 0 {
				alpha := lowerCov * (0.11 + 0.16*darkMix)
				blendOverPremul(sv.pix, off, glintR, glintG, glintB, alpha)
			}

			// 3. Anti-aliased ~4.5*scale inward optical V-notches at both outer seam ends.
			if notchLen > 0 && distIn <= notchLen+1.0 && math.Abs(d) <= notchHalfH+1.0 {
				edgeDist := ((distIn)*notchHalfH + (math.Abs(d)-notchHalfH)*notchLen) * notchInvHyp
				cov := clamp01(0.5 - edgeDist)
				if cov > 0 {
					// Subtle architectural dual-contrast notch matching the hairline contrast.
					nr := creaseR*lightMix + glintR*darkMix
					ng := creaseG*lightMix + glintG*darkMix
					nb := creaseB*lightMix + glintB*darkMix
					na := cov * (0.28*lightMix + 0.26*darkMix)
					if darkMix > 0.45 && d > 0 {
						na = cov * (0.26 + 0.08*darkMix)
					}
					blendOverPremul(sv.pix, off, nr, ng, nb, na)
				}
			}
		}
	}
}

func renderTearSeam(dst, src *image.RGBA, sb image.Rectangle, band Band, cutLen int, scale float64) {
	sv := newSeamView(dst, band)
	if sv.alongLen <= 0 || sv.acrossLen <= 0 {
		return
	}
	lumProfile := sv.localSeamLuminance(scale)

	period := 8.0 * scale
	halfP := period * 0.5
	amp := 2.2 * scale
	srcSpan := sb.Dy()
	if band.Axis == AxisVertical {
		srcSpan = sb.Dx()
	}

	bandHalf := max(4, int(math.Ceil(amp+3.2*scale)))
	vStart := max(0, band.Start-bandHalf)
	vEnd := min(sv.acrossLen, band.Start+bandHalf)

	creaseR, creaseG, creaseB := 15.0, 23.0, 42.0
	glintR, glintG, glintB := 248.0, 250.0, 252.0
	lineHalfW := 0.55 * scale // 1.1px*scale hairline width
	shadowDepth := 2.0 * scale

	for u := range sv.alongLen {
		uPos := float64(u) + 0.5
		lum := lumProfile[u]
		lightMix := smoothstep(0.25, 0.78, lum)
		darkMix := 1.0 - lightMix

		// Compute exact signed distance to the micro-sawtooth polyline at uPos.
		k := int(math.Floor(uPos / halfP))
		x0, y0 := float64(k-1)*halfP, sv.cutPos+toothVertexSign(k-1)*amp
		x1, y1 := float64(k)*halfP, sv.cutPos+toothVertexSign(k)*amp
		x2, y2 := float64(k+1)*halfP, sv.cutPos+toothVertexSign(k+1)*amp
		x3, y3 := float64(k+2)*halfP, sv.cutPos+toothVertexSign(k+2)*amp

		// Linear interpolation on active segment [k, k+1] determines above vs below wave.
		segT := clamp01((uPos - x1) / halfP)
		waveV := y1 + (y2-y1)*segT

		for v := vStart; v < vEnd; v++ {
			vPos := float64(v) + 0.5
			d1 := distPointToSeg(uPos, vPos, x0, y0, x1, y1)
			d2 := distPointToSeg(uPos, vPos, x1, y1, x2, y2)
			d3 := distPointToSeg(uPos, vPos, x2, y2, x3, y3)
			minD := min(d1, min(d2, d3))

			signedD := minD
			if vPos < waveV {
				signedD = -minD
			}

			// Sample top/left half pixel and bottom/right half pixel from src cleanly across the sawtooth.
			topV := min(max(v, 0), max(0, band.Start-1))
			botV := min(max(v+cutLen, band.End), srcSpan-1)
			var topOff, botOff int
			if band.Axis == AxisHorizontal {
				topOff = srcPixOffset(src, sb, u, topV)
				botOff = srcPixOffset(src, sb, u, botV)
			} else {
				topOff = srcPixOffset(src, sb, topV, u)
				botOff = srcPixOffset(src, sb, botV, u)
			}

			botCov := clamp01(0.5 + signedD)
			topCov := 1.0 - botCov
			dOff := sv.offset(u, v)
			sv.pix[dOff] = clampByte(float64(src.Pix[topOff])*topCov + float64(src.Pix[botOff])*botCov)
			sv.pix[dOff+1] = clampByte(float64(src.Pix[topOff+1])*topCov + float64(src.Pix[botOff+1])*botCov)
			sv.pix[dOff+2] = clampByte(float64(src.Pix[topOff+2])*topCov + float64(src.Pix[botOff+2])*botCov)
			sv.pix[dOff+3] = clampByte(float64(src.Pix[topOff+3])*topCov + float64(src.Pix[botOff+3])*botCov)

			// Soft 2px*scale ambient drop-shadow immediately below/right of the torn upper edge.
			if signedD > 0 && signedD < shadowDepth {
				t := 1.0 - signedD/shadowDepth
				darken := t * t * (0.14 + 0.10*lightMix)
				scalePixelRGB(sv.pix, dOff, 1.0-darken)
			}

			// Subtle deckle glint on the upper lip right above the cut for dark scenes.
			if signedD < 0 && -signedD < 1.1*scale && darkMix > 0.25 {
				glintCov := clamp01(1.0 - (-signedD)/(1.1*scale))
				blendOverPremul(sv.pix, dOff, glintR, glintG, glintB, glintCov*0.14*darkMix)
			}

			// Crisp 1.1px*scale adaptive dual-contrast hairline right along the sawtooth edge.
			lineCov := clamp01(lineHalfW + 0.5 - math.Abs(signedD))
			if lineCov > 0 {
				if lum > 0.48 {
					blendOverPremul(sv.pix, dOff, creaseR, creaseG, creaseB, lineCov*(0.24+0.06*lightMix))
				} else {
					blendOverPremul(sv.pix, dOff, glintR, glintG, glintB, lineCov*(0.22+0.08*darkMix))
				}
			}
		}
	}
}

func toothVertexSign(k int) float64 {
	if k&1 == 0 {
		return -1.0
	}
	return 1.0
}

func distPointToSeg(px, py, x1, y1, x2, y2 float64) float64 {
	dx, dy := x2-x1, y2-y1
	l2 := dx*dx + dy*dy
	if l2 <= 1e-12 {
		return math.Hypot(px-x1, py-y1)
	}
	t := clamp01(((px-x1)*dx + (py-y1)*dy) / l2)
	return math.Hypot(px-(x1+t*dx), py-(y1+t*dy))
}

func intervalCoverage(d, lo, hi float64) float64 {
	left := clamp01((d - lo) + 0.5)
	right := clamp01((hi - d) + 0.5)
	return min(left, right)
}

func scalePixelRGB(pix []byte, off int, factor float64) {
	pix[off] = clampByte(float64(pix[off]) * factor)
	pix[off+1] = clampByte(float64(pix[off+1]) * factor)
	pix[off+2] = clampByte(float64(pix[off+2]) * factor)
}

func blendOverPremul(pix []byte, off int, r, g, b, alpha float64) {
	if alpha <= 0 {
		return
	}
	if alpha >= 1 {
		alpha = 1
	}
	inv := 1.0 - alpha
	pix[off] = clampByte(r*alpha + float64(pix[off])*inv)
	pix[off+1] = clampByte(g*alpha + float64(pix[off+1])*inv)
	pix[off+2] = clampByte(b*alpha + float64(pix[off+2])*inv)
	pix[off+3] = clampByte(255.0*alpha + float64(pix[off+3])*inv)
}

// RemapAnnotations shifts, shrinks, or drops existing canvas.Annotations when `band` (defined in
// local coordinates relative to `(originX, originY)` in annotation space) is folded out.
// - In Studio, originX=0, originY=0.
// - In Overlay, originX=float32(selPx.Min.X), originY=float32(selPx.Min.Y).
func RemapAnnotations(anns []canvas.Annotation, originX, originY float32, band Band) []canvas.Annotation {
	if len(anns) == 0 {
		return nil
	}
	if !band.Valid || band.End <= band.Start {
		return canvas.CloneAnnotations(anns)
	}

	bandStart := float32(band.Start)
	bandEnd := float32(band.End)
	cut := float32(band.End - band.Start)

	origin := originX
	if band.Axis == AxisHorizontal {
		origin = originY
	}
	loCut := origin + bandStart
	hiCut := origin + bandEnd

	mapAxis := func(v float32) float32 {
		local := v - origin
		if local <= bandStart {
			return v
		}
		if local >= bandEnd {
			return v - cut
		}
		return origin + bandStart
	}

	mapPoint := func(pt canvas.PointF) canvas.PointF {
		if band.Axis == AxisHorizontal {
			pt.Y = mapAxis(pt.Y)
		} else {
			pt.X = mapAxis(pt.X)
		}
		return pt
	}

	axisVal := func(pt canvas.PointF) float32 {
		if band.Axis == AxisHorizontal {
			return pt.Y
		}
		return pt.X
	}

	out := make([]canvas.Annotation, 0, len(anns))
	for _, orig := range anns {
		a := orig.Clone()
		kept := true

		switch a.Kind {
		case canvas.ToolText, canvas.ToolCounter:
			u := axisVal(a.Start)
			if u > loCut && u < hiCut {
				kept = false
			} else {
				a.Start = mapPoint(a.Start)
				a.End = mapPoint(a.End)
			}

		case canvas.ToolPen, canvas.ToolHighlighter:
			if len(a.Points) > 0 {
				origMin := axisVal(a.Points[0])
				origMax := origMin
				for _, pt := range a.Points[1:] {
					v := axisVal(pt)
					origMin = min(origMin, v)
					origMax = max(origMax, v)
				}
				if origMin > loCut && origMax < hiCut {
					kept = false
					break
				}
				for i := range a.Points {
					a.Points[i] = mapPoint(a.Points[i])
				}
				newMin := axisVal(a.Points[0])
				newMax := newMin
				for _, pt := range a.Points[1:] {
					v := axisVal(pt)
					newMin = min(newMin, v)
					newMax = max(newMax, v)
				}
				if origMax-origMin >= 2 && newMax-newMin < 2 {
					kept = false
					break
				}
				a.Start = mapPoint(a.Start)
				a.End = mapPoint(a.End)
			} else {
				minU := min(axisVal(a.Start), axisVal(a.End))
				maxU := max(axisVal(a.Start), axisVal(a.End))
				if minU > loCut && maxU < hiCut {
					kept = false
					break
				}
				a.Start = mapPoint(a.Start)
				a.End = mapPoint(a.End)
			}

		case canvas.ToolLine, canvas.ToolArrow:
			minU := min(axisVal(a.Start), axisVal(a.End))
			maxU := max(axisVal(a.Start), axisVal(a.End))
			if minU > loCut && maxU < hiCut {
				kept = false
				break
			}
			a.Start = mapPoint(a.Start)
			a.End = mapPoint(a.End)
			if math.Hypot(float64(a.End.X-a.Start.X), float64(a.End.Y-a.Start.Y)) < 2 {
				kept = false
			}

		case canvas.ToolMeasure:
			var origMinU, origMaxU float32
			if band.Axis == AxisHorizontal {
				origMinU, origMaxU = float32(a.MeasTop), float32(a.MeasBottom)
			} else {
				origMinU, origMaxU = float32(a.MeasLeft), float32(a.MeasRight)
			}
			if origMinU > loCut && origMaxU < hiCut {
				kept = false
				break
			}
			a.Start = mapPoint(a.Start)
			a.End = mapPoint(a.End)
			if band.Axis == AxisHorizontal {
				a.MeasTop = int(math.Round(float64(mapAxis(float32(a.MeasTop)))))
				a.MeasBottom = int(math.Round(float64(mapAxis(float32(a.MeasBottom)))))
				if a.MeasBottom-a.MeasTop < 2 || a.MeasRight-a.MeasLeft < 2 {
					kept = false
				}
			} else {
				a.MeasLeft = int(math.Round(float64(mapAxis(float32(a.MeasLeft)))))
				a.MeasRight = int(math.Round(float64(mapAxis(float32(a.MeasRight)))))
				if a.MeasRight-a.MeasLeft < 2 || a.MeasBottom-a.MeasTop < 2 {
					kept = false
				}
			}

		default:
			// ToolRect, ToolEllipse, ToolPixelate, ToolSpotlight, ToolLoupe, etc.
			minU := min(axisVal(a.Start), axisVal(a.End))
			maxU := max(axisVal(a.Start), axisVal(a.End))
			if minU > loCut && maxU < hiCut {
				kept = false
				break
			}
			a.Start = mapPoint(a.Start)
			a.End = mapPoint(a.End)
			if a.Kind == canvas.ToolLoupe && a.HasLoupeTarget {
				a.LoupeTarget = mapPoint(a.LoupeTarget)
			}
			if math.Abs(float64(a.End.X-a.Start.X)) < 2 || math.Abs(float64(a.End.Y-a.Start.Y)) < 2 {
				kept = false
			}
		}

		if kept {
			out = append(out, a)
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// DrawPreview renders the live Koma Cut fold preview onto `pt` inside `imgViewRect`
// (where `imgViewRect` is the selection/canvas rect in viewport DIPs, and `imgW, imgH` are the pixel dimensions of the image being cut).
func DrawPreview(pt *ui.Painter, imgViewRect ui.Rect, imgW, imgH int, band Band, accent ui.Color) {
	if pt == nil || !band.Valid || imgW <= 0 || imgH <= 0 || imgViewRect.W <= 0 || imgViewRect.H <= 0 {
		return
	}
	cutPx := band.End - band.Start
	if cutPx <= 0 {
		return
	}
	if accent.A == 0 {
		accent = ui.Hex("#1E62F0")
	}

	var bandRect ui.Rect
	if band.Axis == AxisHorizontal {
		sy := imgViewRect.H / float32(imgH)
		y0 := imgViewRect.Y + float32(band.Start)*sy
		y1 := imgViewRect.Y + float32(band.End)*sy
		bandRect = ui.Rect{X: imgViewRect.X, Y: y0, W: imgViewRect.W, H: max(float32(1), y1-y0)}
	} else {
		sx := imgViewRect.W / float32(imgW)
		x0 := imgViewRect.X + float32(band.Start)*sx
		x1 := imgViewRect.X + float32(band.End)*sx
		bandRect = ui.Rect{X: x0, Y: imgViewRect.Y, W: max(float32(1), x1-x0), H: imgViewRect.H}
	}

	// 1. Frosted/dimmed cutout veil + subtle diagonal optical hatch lines inside bandRect.
	pt.Fill(bandRect, ui.RGBA(15, 23, 42, 0.38), 0)
	pt.Clip(bandRect, 0, func() {
		const hatchStep float32 = 12
		hatchCol := ui.RGBA(255, 255, 255, 0.14)
		hatch := &ui.Path{}
		for d := -bandRect.H; d < bandRect.W; d += hatchStep {
			hatch.MoveTo(bandRect.X+d, bandRect.Y+bandRect.H).LineTo(bandRect.X+d+bandRect.H, bandRect.Y)
		}
		pt.StrokePath(hatch, 1.1, hatchCol)
	})

	// 2. Crisp dual-contrast boundary hairlines (1.25px white backing + accent core) along Start and End.
	whiteEdge := ui.RGBA(255, 255, 255, 0.92)
	if band.Axis == AxisHorizontal {
		x0, x1 := bandRect.X, bandRect.X+bandRect.W
		yStart, yEnd := bandRect.Y, bandRect.Y+bandRect.H
		pt.Line(x0, yStart, x1, yStart, 2.75, whiteEdge)
		pt.Line(x0, yStart, x1, yStart, 1.25, accent)
		pt.Line(x0, yEnd, x1, yEnd, 2.75, whiteEdge)
		pt.Line(x0, yEnd, x1, yEnd, 1.25, accent)
	} else {
		y0, y1 := bandRect.Y, bandRect.Y+bandRect.H
		xStart, xEnd := bandRect.X, bandRect.X+bandRect.W
		pt.Line(xStart, y0, xStart, y1, 2.75, whiteEdge)
		pt.Line(xStart, y0, xStart, y1, 1.25, accent)
		pt.Line(xEnd, y0, xEnd, y1, 2.75, whiteEdge)
		pt.Line(xEnd, y0, xEnd, y1, 1.25, accent)
	}

	// 3. Measure center glass pill ("−N px").
	label := fmt.Sprintf("−%d px", cutPx)
	span := ui.Span{Text: label, Size: 11.5, Weight: 600, Color: ui.Hex("#FFFFFF")}
	tw, th := pt.MeasureText(0, span)
	const padX, padY float32 = 8, 4
	pillW, pillH := tw+padX*2, th+padY*2
	cx := bandRect.X + bandRect.W*0.5
	cy := bandRect.Y + bandRect.H*0.5
	pill := ui.Rect{X: cx - pillW*0.5, Y: cy - pillH*0.5, W: pillW, H: pillH}
	if imgViewRect.W >= pillW+8 {
		pill.X = clamp32(pill.X, imgViewRect.X+4, imgViewRect.X+imgViewRect.W-pillW-4)
	}
	if imgViewRect.H >= pillH+8 {
		pill.Y = clamp32(pill.Y, imgViewRect.Y+4, imgViewRect.Y+imgViewRect.H-pillH-4)
	}
	pillCx, pillCy := pill.X+pill.W*0.5, pill.Y+pill.H*0.5

	// 4. Two small inward collapse chevrons pointing toward the center of the band.
	drawCollapseChevrons(pt, bandRect, pill, pillCx, pillCy, band.Axis)

	// 5. Compact dark glass pill centered in the band.
	rad := pill.H * 0.5
	pt.Shadow(pill, rad, 0, 2, 8, 0, ui.RGBA(0, 0, 0, 0.36))
	pt.Fill(pill, ui.RGBA(15, 23, 42, 0.84), rad)
	pt.Stroke(pill, ui.RGBA(255, 255, 255, 0.22), rad, 1)
	pt.RichText(pill.X+padX, pill.Y+padY, 0, span)
}

func drawCollapseChevrons(pt *ui.Painter, bandRect, pill ui.Rect, pillCx, pillCy float32, axis Axis) {
	const arm float32 = 4.5
	const depth float32 = 3.5

	drawChevron := func(path *ui.Path) {
		path.Cap(ui.RoundCap).Join(ui.RoundJoin)
		pt.StrokePath(path, 2.8, ui.RGBA(0, 0, 0, 0.45))
		pt.StrokePath(path, 1.6, ui.RGBA(255, 255, 255, 0.94))
	}

	if axis == AxisHorizontal {
		if bandRect.H >= pill.H+24 {
			drawChevron((&ui.Path{}).MoveTo(pillCx-arm, bandRect.Y+7).LineTo(pillCx, bandRect.Y+7+depth).LineTo(pillCx+arm, bandRect.Y+7))
			drawChevron((&ui.Path{}).MoveTo(pillCx-arm, bandRect.Y+bandRect.H-7).LineTo(pillCx, bandRect.Y+bandRect.H-7-depth).LineTo(pillCx+arm, bandRect.Y+bandRect.H-7))
		} else if bandRect.W >= pill.W+44 && bandRect.H >= 12 {
			lx := pill.X - 14
			rx := pill.X + pill.W + 14
			drawChevron((&ui.Path{}).MoveTo(lx-arm, pillCy-depth*0.6).LineTo(lx, pillCy+depth*0.4).LineTo(lx+arm, pillCy-depth*0.6))
			drawChevron((&ui.Path{}).MoveTo(rx-arm, pillCy+depth*0.6).LineTo(rx, pillCy-depth*0.4).LineTo(rx+arm, pillCy+depth*0.6))
		}
		return
	}

	if bandRect.W >= pill.W+24 {
		drawChevron((&ui.Path{}).MoveTo(bandRect.X+7, pillCy-arm).LineTo(bandRect.X+7+depth, pillCy).LineTo(bandRect.X+7, pillCy+arm))
		drawChevron((&ui.Path{}).MoveTo(bandRect.X+bandRect.W-7, pillCy-arm).LineTo(bandRect.X+bandRect.W-7-depth, pillCy).LineTo(bandRect.X+bandRect.W-7, pillCy+arm))
	} else if bandRect.H >= pill.H+44 && bandRect.W >= 12 {
		ty := pill.Y - 14
		by := pill.Y + pill.H + 14
		drawChevron((&ui.Path{}).MoveTo(pillCx-depth*0.6, ty-arm).LineTo(pillCx+depth*0.4, ty).LineTo(pillCx-depth*0.6, ty+arm))
		drawChevron((&ui.Path{}).MoveTo(pillCx+depth*0.6, by-arm).LineTo(pillCx-depth*0.4, by).LineTo(pillCx+depth*0.6, by+arm))
	}
}

func isFinite32(v float32) bool {
	f := float64(v)
	return !math.IsNaN(f) && !math.IsInf(f, 0)
}

func isFinite64(v float64) bool {
	return !math.IsNaN(v) && !math.IsInf(v, 0)
}

func clamp32(v, lo, hi float32) float32 {
	return min(hi, max(lo, v))
}

func clamp01(v float64) float64 {
	if v <= 0 {
		return 0
	}
	if v >= 1 {
		return 1
	}
	return v
}

func smoothstep(edge0, edge1, x float64) float64 {
	t := clamp01((x - edge0) / (edge1 - edge0))
	return t * t * (3.0 - 2.0*t)
}

func clampByte(v float64) uint8 {
	if v <= 0 {
		return 0
	}
	if v >= 255 {
		return 255
	}
	return uint8(v + 0.5)
}
