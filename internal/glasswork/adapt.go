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
		Primary:      ui.RGBA(244, 243, 239, 0.96),
		Secondary:    ui.RGBA(228, 226, 220, 0.62),
		Hover:        ui.RGBA(255, 255, 255, 0.09),
		Active:       ui.RGBA(255, 255, 255, 0.15),
		Hairline:     ui.RGBA(255, 255, 255, 0.11),
		Accent:       ui.Hex("#5B95FF"),
		AccentFill:   ui.Hex("#2667F5").Alpha(0.24),
		AccentBorder: ui.Hex("#5B95FF").Alpha(0.46),
		CTABg:        ui.Hex("#2667F5"),
		CTAFg:        ui.Hex("#FFFFFF"),
		Danger:       ui.Hex("#FF6961"),
		DangerFill:   ui.Hex("#FF453A").Alpha(0.18),
	}
	lightInks = InkColors{
		Primary:      ui.RGBA(20, 20, 19, 0.94),
		Secondary:    ui.RGBA(68, 66, 61, 0.70),
		Hover:        ui.RGBA(20, 19, 16, 0.055),
		Active:       ui.RGBA(20, 19, 16, 0.095),
		Hairline:     ui.RGBA(20, 19, 16, 0.095),
		Accent:       ui.Hex("#1A56DB"),
		AccentFill:   ui.Hex("#1E62F0").Alpha(0.12),
		AccentBorder: ui.Hex("#1A56DB").Alpha(0.32),
		CTABg:        ui.Hex("#1E62F0"),
		CTAFg:        ui.Hex("#FFFFFF"),
		Danger:       ui.Hex("#D70015"),
		DangerFill:   ui.Hex("#FF3B30").Alpha(0.12),
	}
	gridXS = [5]float64{0.18, 0.34, 0.50, 0.66, 0.82}
	gridYS = [3]float64{0.24, 0.50, 0.76}
)

// Inks returns Koma's unified Optical Monolith ink palette for k.
func (k Kind) Inks() InkColors {
	if k == KindDark {
		return darkInks
	}
	return lightInks
}

// SampleRegion samples a 5x3 grid under box on img, dropping the 2 darkest and 2 brightest points.
func SampleRegion(img *image.RGBA, box image.Rectangle) (Sample, bool) {
	return SampleRegionWithVeil(img, box, image.Rectangle{}, 0)
}

// SampleRegionWithVeil samples a 5x3 grid under box while accounting for a dark overlay veil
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
	type pt struct {
		rgb [3]float64
		lum float64
	}
	pts := make([]pt, 0, 15)
	for _, fy := range gridYS {
		for _, fx := range gridXS {
			px := min(w-1, max(0, int(math.Round(float64(box.Min.X)+float64(box.Dx())*fx))))
			py := min(h-1, max(0, int(math.Round(float64(box.Min.Y)+float64(box.Dy())*fy))))
			off := py*img.Stride + px*4
			rgb := [3]float64{float64(img.Pix[off]), float64(img.Pix[off+1]), float64(img.Pix[off+2])}
			if veilAlpha > 0 && (!hasClear || !image.Pt(px, py).In(clearRect)) {
				rgb[0] *= dimFactor
				rgb[1] *= dimFactor
				rgb[2] *= dimFactor
			}
			pts = append(pts, pt{rgb: rgb, lum: luma(rgb)})
		}
	}

	slices.SortFunc(pts, func(a, b pt) int { return cmp.Compare(a.lum, b.lum) })
	texture := pts[len(pts)-1].lum - pts[0].lum
	kept := pts[2 : len(pts)-2]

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
func Adapt(s Sample, kind Kind) Adaptation {
	near := smoothstep((0.8 - s.Luminance) / 0.35)
	tintLevel := 1.0
	if kind == KindDark {
		near = smoothstep((s.Luminance - 0.12) / 0.40)
		tintLevel = 30.0 / 255.0
	}
	c := chroma(s.Color)
	return Adaptation{
		Kind:    kind,
		Density: float32(min(1.0, max(0.0, near*0.55+s.Texture*0.7+c*0.3))),
		Keep:    float32(min(1.0, max(0.45, 1.0-c*0.75))),
		Floor:   float32(tintFloor(s.Luminance, s.Texture, kind, tintLevel)),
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
