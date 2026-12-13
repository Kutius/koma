package icons

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"math"
	"slices"
	"sync"
)

var appIconPNGCache sync.Map // map[int][]byte

type rgb [3]float64

func (c rgb) mix(to rgb, t float64) rgb {
	return rgb{c[0] + (to[0]-c[0])*t, c[1] + (to[1]-c[1])*t, c[2] + (to[2]-c[2])*t}
}

func (c rgb) add(d rgb) rgb     { return rgb{c[0] + d[0], c[1] + d[1], c[2] + d[2]} }
func (c rgb) scale(s float64) rgb { return rgb{c[0] * s, c[1] * s, c[2] * s} }
func (c rgb) clamp() rgb        { return rgb{clamp01(c[0]), clamp01(c[1]), clamp01(c[2])} }

// AppIconPNG generates Koma's Liquid Glass + Solar squircle app icon PNG (size×size)
// with 2×2 supersampling and straight-alpha NRGBA encoding.
func AppIconPNG(size int) []byte {
	if size <= 0 {
		size = 128
	}
	if cached, ok := appIconPNGCache.Load(size); ok {
		return slices.Clone(cached.([]byte))
	}
	img := image.NewNRGBA(image.Rect(0, 0, size, size))
	fs := float64(size)
	invSize := 1.0 / fs
	sub := [4][2]float64{{0.25, 0.25}, {0.75, 0.25}, {0.25, 0.75}, {0.75, 0.75}}

	for y := range size {
		for x := range size {
			var acc rgb
			var accA float64
			for _, o := range sub {
				u := ((float64(x)+o[0])*invSize - 0.5) * 2.0
				v := ((float64(y)+o[1])*invSize - 0.5) * 2.0
				c, a := evalKomaIconSample(u, v, fs)
				acc = acc.add(c.scale(a))
				accA += a
			}
			a := accA * 0.25
			if a <= 0.0005 {
				continue
			}
			c := acc.scale(1.0 / accA).clamp()
			img.SetNRGBA(x, y, color.NRGBA{
				R: uint8(math.Round(c[0] * 255)),
				G: uint8(math.Round(c[1] * 255)),
				B: uint8(math.Round(c[2] * 255)),
				A: uint8(math.Round(clamp01(a) * 255)),
			})
		}
	}

	var buf bytes.Buffer
	_ = png.Encode(&buf, img)
	out := buf.Bytes()
	appIconPNGCache.Store(size, out)
	return slices.Clone(out)
}

func squircleSDF(u, v, radius, power float64) float64 {
	return (math.Pow(math.Pow(math.Abs(u)/radius, power)+math.Pow(math.Abs(v)/radius, power), 1.0/power) - 1.0) * radius
}

func roundedRectSDF(u, v, half, r float64) float64 {
	qx, qy := math.Abs(u)-(half-r), math.Abs(v)-(half-r)
	return math.Hypot(max(qx, 0), max(qy, 0)) + min(max(qx, qy), 0) - r
}

func smoothstep(e0, e1, x float64) float64 {
	t := clamp01((x - e0) / (e1 - e0))
	return t * t * (3 - 2*t)
}

func evalKomaIconSample(u, v, sizePx float64) (rgb, float64) {
	aa := 2.4 / max(sizePx, 16)
	const bodyR, bodyN = 0.94, 4.6
	sd := squircleSDF(u, v, bodyR, bodyN)
	bodyMask := 1.0 - smoothstep(-aa, aa, sd)
	if bodyMask <= 0.0005 {
		return rgb{}, 0
	}

	gx := math.Copysign(math.Pow(math.Abs(u)/bodyR+1e-6, bodyN-1), u)
	gy := math.Copysign(math.Pow(math.Abs(v)/bodyR+1e-6, bodyN-1), v)
	glen := math.Hypot(gx, gy)
	nx, ny := gx/glen, gy/glen

	// Machined Space-Black housing + top sheen + beveled chamfer rim
	col := rgb{0.145, 0.147, 0.155}.mix(rgb{0.055, 0.056, 0.062}, clamp01(0.5+0.42*v+0.22*u))
	sheen := (1.0 - smoothstep(-0.90, 0.15, v)) * (1.0 - math.Abs(u)*0.22) * 0.085
	col = col.add(rgb{sheen, sheen, sheen * 1.04})
	col = col.scale(1.0 - smoothstep(-0.042, -0.004, sd)*0.42)

	rimW := max(0.016, aa*1.55)
	rimLine := 1.0 - smoothstep(0.0, rimW*1.35, math.Abs(sd+rimW*1.35))
	tlDot, brDot := max(0.0, -nx*0.72-ny*0.69), max(0.0, nx*0.72+ny*0.69)
	rimAmt := rimLine * (0.14 + tlDot*tlDot*0.62 + brDot*brDot*0.26 + max(0.0, -ny)*0.14) * 0.72
	col = col.add(rgb{0.95, 0.96, 0.98}.scale(rimAmt)).clamp()

	// Recessed optical lens barrel & aperture ring
	distC := math.Hypot(u, v)
	if barrelMask := 1.0 - smoothstep(-aa, aa, distC-0.61); barrelMask > 0.001 {
		cav := rgb{0.042, 0.044, 0.050}.mix(rgb{0.088, 0.090, 0.098}, clamp01(0.5+0.5*v))
		col = col.mix(cav, barrelMask*0.85)
		lipMask := 1.0 - smoothstep(-aa, aa, math.Abs(distC-0.60)-0.014)
		lipL := lerp(0.08, 0.42, clamp01(0.5+0.55*v+0.25*u))
		col = col.mix(rgb{lipL, lipL, lipL * 1.02}, lipMask*0.85)
	}

	// Inner multi-coated optical glass element
	if lensMask := 1.0 - smoothstep(-aa, aa, distC-0.34); lensMask > 0.001 {
		d1, d2 := math.Hypot(u+0.13, v+0.14), math.Hypot(u-0.14, v-0.15)
		lens := rgb{0.030, 0.036, 0.052}.
			add(rgb{0.16, 0.42, 0.98}.scale(math.Exp(-d1 * d1 * 24.0))).
			add(rgb{0.14, 0.24, 0.72}.scale(math.Exp(-d2 * d2 * 26.0)))
		col = col.mix(lens, lensMask*0.96)
		lRim := 1.0 - smoothstep(-aa, aa, math.Abs(distC-0.335)-0.012)
		rimL := lerp(0.52, 0.16, clamp01(0.5+0.5*v))
		col = col.mix(rgb{rimL, rimL * 1.02, rimL * 1.06}, lRim*0.78)
	}

	// Center optical pupil & specular catchlight
	col = col.mix(rgb{0.96, 0.955, 0.94}, (1.0-smoothstep(-aa, aa, distC-0.115))*0.96)
	glintMask := (1.0 - smoothstep(-aa, aa, math.Hypot(u+0.155, v+0.155)-0.030)) * 0.85
	col = col.mix(rgb{1, 1, 1}, glintMask)

	// Corner framing brackets
	const halfB, radB, thickB, gap = 0.49, 0.14, 0.048, 0.20
	au, av := math.Abs(u), math.Abs(v)
	bracketSD := math.Abs(roundedRectSDF(u, v, halfB, radB)) - thickB
	if au < gap || av < gap {
		bracketSD = min(math.Hypot(au-gap, av-halfB), math.Hypot(au-halfB, av-gap)) - thickB
	}
	brTone := lerp(0.98, 0.88, clamp01(0.5+0.5*v))
	col = col.mix(rgb{brTone, brTone * 0.995, brTone * 0.985}, (1.0-smoothstep(-aa, aa, bracketSD))*0.98)

	// Top-right royal-cobalt ready jewel dot
	if dotMask := 1.0 - smoothstep(-aa, aa, math.Hypot(u-0.635, v+0.635)-0.072); dotMask > 0.001 {
		dotCol := rgb{0.16, 0.42, 0.96}.mix(rgb{0.44, 0.68, 1.00}, clamp01(1.0-(v+0.635)/0.08)*0.55)
		col = col.mix(dotCol, dotMask)
	}
	return col.clamp(), bodyMask
}

func clamp01(v float64) float64   { return min(1, max(0, v)) }
func lerp(a, b, t float64) float64 { return a + (b-a)*t }
