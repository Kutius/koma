package glasswork

import (
	"cmp"
	"image"
	"math"
	"slices"

	"github.com/egoist/mygo/ui"
)

// Kind selects Glasswork's two physical materials:
//   - KindLight: crystal clear glass with dark ink
//   - KindDark: smoky clear glass with light ink
type Kind uint8

const (
	KindLight Kind = iota
	KindDark
)

// Sample summarizes the desktop region directly under a glass surface.
type Sample struct {
	Luminance float64
	Texture   float64
	Color     [3]float64
}

// Adaptation holds per-surface parameters computed by Glasswork's adaptation model.
type Adaptation struct {
	Kind    Kind
	Density float32
	Keep    float32
	Floor   float32
}

// InkColors defines Koma's adaptive ink palette for a glass Kind.
type InkColors struct {
	Primary      ui.Color
	Secondary    ui.Color
	Hover        ui.Color
	Active       ui.Color
	Hairline     ui.Color
	Accent       ui.Color
	AccentFill   ui.Color
	AccentBorder ui.Color
	CTABg        ui.Color
	CTAFg        ui.Color
	Danger       ui.Color
	DangerFill   ui.Color
}

var (
	darkInks = InkColors{
		Primary:      ui.RGBA(252, 252, 255, 0.98),
		Secondary:    ui.RGBA(236, 238, 244, 0.74),
		Hover:        ui.RGBA(255, 255, 255, 0.11),
		Active:       ui.RGBA(255, 255, 255, 0.18),
		Hairline:     ui.RGBA(255, 255, 255, 0.16),
		Accent:       ui.Hex("#5B95FF"),
		AccentFill:   ui.Hex("#2667F5").Alpha(0.28),
		AccentBorder: ui.Hex("#5B95FF").Alpha(0.56),
		CTABg:        ui.Hex("#2667F5"),
		CTAFg:        ui.Hex("#FFFFFF"),
		Danger:       ui.Hex("#FF6961"),
		DangerFill:   ui.Hex("#FF453A").Alpha(0.20),
	}
	lightInks = InkColors{
		Primary:      ui.RGBA(14, 15, 18, 0.96),
		Secondary:    ui.RGBA(56, 58, 64, 0.78),
		Hover:        ui.RGBA(18, 20, 26, 0.065),
		Active:       ui.RGBA(18, 20, 26, 0.115),
		Hairline:     ui.RGBA(18, 20, 26, 0.14),
		Accent:       ui.Hex("#1A56DB"),
		AccentFill:   ui.Hex("#1E62F0").Alpha(0.14),
		AccentBorder: ui.Hex("#1A56DB").Alpha(0.38),
		CTABg:        ui.Hex("#1E62F0"),
		CTAFg:        ui.Hex("#FFFFFF"),
		Danger:       ui.Hex("#D70015"),
		DangerFill:   ui.Hex("#FF3B30").Alpha(0.14),
	}
	gridXS = [11]float64{0.08, 0.16, 0.25, 0.33, 0.42, 0.50, 0.58, 0.67, 0.75, 0.84, 0.92}
	gridYS = [5]float64{0.18, 0.34, 0.50, 0.66, 0.82}
)

// Inks returns Koma's unified Optical Monolith ink palette for k.
func (k Kind) Inks() InkColors {
	if k == KindDark {
		return darkInks
	}
	return lightInks
}

// SampleRegion samples an 11x5 grid under box on img, trimming outliers for mean tone
// while measuring both global luminance spread and local high-frequency stroke contrast
// so dense thin text under a toolbar is reliably detected.
func SampleRegion(img *image.RGBA, box image.Rectangle) (Sample, bool) {
	return SampleRegionWithVeil(img, box, image.Rectangle{}, 0)
}

// SampleRegionWithVeil samples an 11x5 grid under box while accounting for a dark overlay veil
// of opacity veilAlpha painted outside clearRect.
func SampleRegionWithVeil(img *image.RGBA, box, clearRect image.Rectangle, veilAlpha float64) (Sample, bool) {
	if img == nil {
		return Sample{}, false
	}
	w, h := img.Bounds().Dx(), img.Bounds().Dy()
	if w <= 0 || h <= 0 || box.Dx() <= 0 || box.Dy() <= 0 {
		return Sample{}, false
	}

	dimFactor := 1.0 - min(1.0, max(0.0, veilAlpha))
	hasClear := !clearRect.Empty()
	sampleAt := func(px, py int) ([3]float64, float64) {
		px = min(w-1, max(0, px))
		py = min(h-1, max(0, py))
		off := py*img.Stride + px*4
		rgb := [3]float64{float64(img.Pix[off]), float64(img.Pix[off+1]), float64(img.Pix[off+2])}
		if veilAlpha > 0 && (!hasClear || !image.Pt(px, py).In(clearRect)) {
			rgb[0] *= dimFactor
			rgb[1] *= dimFactor
			rgb[2] *= dimFactor
		}
		return rgb, luma(rgb)
	}

	type pt struct {
		rgb [3]float64
		lum float64
	}
	pts := make([]pt, 0, len(gridXS)*len(gridYS))
	var localContrastSum float64
	var localContrastPeak float64
	for _, fy := range gridYS {
		for _, fx := range gridXS {
			px := min(w-1, max(0, int(math.Round(float64(box.Min.X)+float64(box.Dx())*fx))))
			py := min(h-1, max(0, int(math.Round(float64(box.Min.Y)+float64(box.Dy())*fy))))
			rgb, lum := sampleAt(px, py)
			pts = append(pts, pt{rgb: rgb, lum: lum})

			// Probe immediate 2px cross-neighborhood to catch 1-2px text strokes and crisp UI hairlines.
			_, lL := sampleAt(px-2, py)
			_, lR := sampleAt(px+2, py)
			_, lU := sampleAt(px, py-2)
			_, lD := sampleAt(px, py+2)
			lo := min(lum, min(min(lL, lR), min(lU, lD)))
			hi := max(lum, max(max(lL, lR), max(lU, lD)))
			diff := hi - lo
			localContrastSum += diff
			if diff > localContrastPeak {
				localContrastPeak = diff
			}
		}
	}

	slices.SortFunc(pts, func(a, b pt) int { return cmp.Compare(a.lum, b.lum) })
	globalSpread := pts[len(pts)-1].lum - pts[0].lum
	meanLocal := localContrastSum / float64(len(pts))
	// Combine global range with high-frequency stroke contrast so dense text on dark/light
	// pages raises Texture without skewing flat solid patches.
	texture := min(1.0, max(globalSpread, localContrastPeak*0.85+meanLocal*1.8))

	trim := len(pts) / 7
	kept := pts[trim : len(pts)-trim]
	var meanLum float64
	var meanRGB [3]float64
	for _, p := range kept {
		meanLum += p.lum
		meanRGB[0] += p.rgb[0]
		meanRGB[1] += p.rgb[1]
		meanRGB[2] += p.rgb[2]
	}
	n := float64(len(kept))
	return Sample{
		Luminance: meanLum / n,
		Texture:   texture,
		Color:     [3]float64{meanRGB[0] / n, meanRGB[1] / n, meanRGB[2] / n},
	}, true
}

// PickKind chooses KindDark below 0.50 luminance and KindLight above, with ±0.05 hysteresis.
func PickKind(luminance float64, previous Kind, hasPrev bool) Kind {
	threshold := 0.50
	if hasPrev {
		if previous == KindDark {
			threshold += 0.05
		} else {
			threshold -= 0.05
		}
	}
	if luminance < threshold {
		return KindDark
	}
	return KindLight
}

// Adapt computes Density, Keep (saturation retention), and WCAG 4.5:1 Floor from s.
// For KindLight sitting over mid-luminance veiled backdrops (such as the 42%-dimmed
// capture overlay outside the selection), Floor also lifts smoothly so Light glass
// stays luminous frosted crystal instead of reading as muddy gray.
func Adapt(s Sample, kind Kind) Adaptation {
	near := smoothstep((0.8 - s.Luminance) / 0.35)
	tintLevel := 1.0
	if kind == KindDark {
		near = smoothstep((s.Luminance - 0.12) / 0.40)
		tintLevel = 30.0 / 255.0
	}
	c := chroma(s.Color)
	floor := tintFloor(s.Luminance, s.Texture, kind, tintLevel)
	if kind == KindLight {
		veilLift := smoothstep((0.78 - s.Luminance) / 0.28)
		if veilLift > 0 {
			floor = max(floor, 0.38+0.36*veilLift)
		}
	}
	return Adaptation{
		Kind:    kind,
		Density: float32(min(1.0, max(0.0, near*0.55+s.Texture*0.7+c*0.3))),
		Keep:    float32(min(1.0, max(0.45, 1.0-c*0.75))),
		Floor:   float32(floor),
	}
}

func luma(rgb [3]float64) float64 {
	return (rgb[0]*0.299 + rgb[1]*0.587 + rgb[2]*0.114) / 255.0
}

func chroma(rgb [3]float64) float64 {
	return (max(rgb[0], rgb[1], rgb[2]) - min(rgb[0], rgb[1], rgb[2])) / 255.0
}

func relLum(rgb [3]float64) float64 {
	lin := func(v float64) float64 {
		c := v / 255.0
		if c <= 0.03928 {
			return c / 12.92
		}
		return math.Pow((c+0.055)/1.055, 2.4)
	}
	return 0.2126*lin(rgb[0]) + 0.7152*lin(rgb[1]) + 0.0722*lin(rgb[2])
}

func contrastRatio(a, b [3]float64) float64 {
	la, lb := relLum(a), relLum(b)
	return (max(la, lb) + 0.05) / (min(la, lb) + 0.05)
}

func tintFloor(luminance, texture float64, kind Kind, tintLevel float64) float64 {
	const (
		targetContrast = 4.5
		maxFloor       = 0.88
	)
	spread := min(1.0, max(0.0, texture)) * 0.5
	mean := min(1.0, max(0.0, luminance))
	ink := [3]float64{29, 29, 31}
	backdrop := max(0.0, mean-spread)
	if kind == KindDark {
		ink = [3]float64{245, 245, 247}
		backdrop = min(1.0, mean+spread)
	}

	reads := func(alpha float64) bool {
		g := min(1.0, max(0.0, backdrop+(tintLevel-backdrop)*alpha)) * 255.0
		return contrastRatio(ink, [3]float64{g, g, g}) >= targetContrast
	}
	if reads(0) {
		return 0
	}
	if !reads(maxFloor) {
		return maxFloor
	}
	lo, hi := 0.0, maxFloor
	for range 16 {
		mid := (lo + hi) * 0.5
		if reads(mid) {
			hi = mid
		} else {
			lo = mid
		}
	}
	return hi
}

func smoothstep(v float64) float64 {
	a := min(1.0, max(0.0, v))
	return a * a * (3 - 2*a)
}
