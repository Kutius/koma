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

// AppIconPNG generates Koma's Kubai-inspired "Corner-Peeking Optical Frame" (A3)
// Liquid Glass squircle app icon PNG (size×size) with supersampling and straight-alpha NRGBA encoding.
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
	ss := 2
	if size <= 128 {
		ss = 4
	}
	invSS := 1.0 / float64(ss)
	invSamples := 1.0 / float64(ss*ss)

	for y := range size {
		for x := range size {
			var acc rgb
			var accA float64
			for sy := range ss {
				oy := (float64(sy) + 0.5) * invSS
				v := ((float64(y)+oy)*invSize - 0.5) * 2.0
				for sx := range ss {
					ox := (float64(sx) + 0.5) * invSS
					u := ((float64(x)+ox)*invSize - 0.5) * 2.0
					c, a := evalKomaIconSample(u, v, fs)
					acc = acc.add(c.scale(a))
					accA += a
				}
			}
			a := accA * invSamples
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

// cornerSlabEdgeSDF returns the exact Euclidean signed distance to the lower-right
// rounded quadrant {u >= m, v >= m} with top-left corner radius r.
// Values < 0 lie inside the luminous glass frame slab; values > 0 lie outside.
func cornerSlabEdgeSDF(u, v, m, r float64) float64 {
	dx := (m + r) - u
	dy := (m + r) - v
	return math.Hypot(max(dx, 0), max(dy, 0)) + min(max(dx, dy), 0) - r
}

// cornerSlabNormal returns the outward unit normal of cornerSlabEdgeSDF(u, v, m, r).
func cornerSlabNormal(u, v, m, r float64) (float64, float64) {
	dx := (m + r) - u
	dy := (m + r) - v
	if dx > 0 && dy > 0 {
		l := math.Hypot(dx, dy)
		if l < 1e-6 {
			return -0.70710678, -0.70710678
		}
		return -dx / l, -dy / l
	}
	if dx > dy {
		return -1, 0
	}
	return 0, -1
}

// segmentSDF returns the unsigned distance from (u, v) to the line segment (ax, ay)-(bx, by).
func segmentSDF(u, v, ax, ay, bx, by float64) float64 {
	pax, pay := u-ax, v-ay
	bax, bay := bx-ax, by-ay
	h := clamp01((pax*bax + pay*bay) / max(bax*bax+bay*bay, 1e-9))
	return math.Hypot(pax-bax*h, pay-bay*h)
}

// lBracketSDF returns the signed distance to a modern concentric rounded-corner
// top-left crop bracket anchored at spine (pos, pos), extending to endPos, with
// centerline corner radius cr and stroke half-thickness halfT.
func lBracketSDF(u, v, pos, endPos, cr, halfT float64) float64 {
	// Horizontal straight segment: (pos+cr, pos) -> (endPos, pos)
	dH := segmentSDF(u, v, pos+cr, pos, endPos, pos)
	// Vertical straight segment: (pos, pos+cr) -> (pos, endPos)
	dV := segmentSDF(u, v, pos, pos+cr, pos, endPos)
	d := min(dH, dV)
	// Concentric quarter-circle bend centered at (pos+cr, pos+cr) in quadrant u <= cx, v <= cy
	cx, cy := pos+cr, pos+cr
	if u <= cx && v <= cy {
		dArc := math.Abs(math.Hypot(u-cx, v-cy) - cr)
		d = min(d, dArc)
	}
	return d - halfT
}

func smoothstep(e0, e1, x float64) float64 {
	t := clamp01((x - e0) / (e1 - e0))
	return t * t * (3 - 2*t)
}

// evalDarkFlutedBase evaluates Koma's signature space-black vertical fluted glass substrate.
func evalDarkFlutedBase(u, v, detailFade float64) rgb {
	// Rich deep obsidian optical housing gradient lit softly from top-left
	base := rgb{0.132, 0.138, 0.154}.mix(rgb{0.044, 0.047, 0.056}, clamp01(0.45+0.42*v+0.36*u))
	// Subtle top-left studio wash
	wash := math.Exp(-((u+0.58)*(u+0.58)*1.05 + (v+0.58)*(v+0.58)*1.05)) * 0.055
	base = base.add(rgb{wash * 0.94, wash * 0.97, wash * 1.05})

	if detailFade <= 0.001 {
		return base
	}
	// Fine cylindrical vertical optical glass flutes (~30 reeds across squircle width)
	const pitch = 0.062
	phase := (u + 1.0) / pitch
	frac := phase - math.Floor(phase) - 0.5 // [-0.5, 0.5]
	reedNormalX := math.Sin(frac * math.Pi)
	spec := math.Pow(max(0.0, -reedNormalX*0.84+0.26), 2.8) * 0.062
	bodyGrad := (0.5 - frac) * 0.020
	groove := smoothstep(0.36, 0.495, math.Abs(frac)) * 0.044
	litFactor := lerp(0.50, 1.15, clamp01(0.55-0.40*u-0.36*v))
	delta := (spec + bodyGrad - groove) * detailFade * litFactor
	return base.add(rgb{delta * 0.94, delta * 0.98, delta * 1.06}).clamp()
}

// evalCobaltCore evaluates the luminous electric royal-cobalt optical light field inside the frame.
func evalCobaltCore(u, v, slabMin, detailFade float64) rgb {
	// Normalized coordinates inside the lower-right slab [0, 1]
	tu := clamp01((u - slabMin) / (0.94 - slabMin))
	tv := clamp01((v - slabMin) / (0.94 - slabMin))

	// Authoritative Koma Electric Royal Cobalt palette (#1E62F0 core, rich sapphire depth, silky top-left light bloom)
	deepSapphire := rgb{0.068, 0.245, 0.845}
	royalCobalt := rgb{0.125, 0.395, 0.960}
	luminousBlue := rgb{0.275, 0.585, 1.000}

	diag := clamp01(0.54*tu + 0.46*tv)
	col := luminousBlue.mix(royalCobalt, smoothstep(0.02, 0.46, diag))
	col = col.mix(deepSapphire, smoothstep(0.54, 1.0, diag)*0.42)

	// Concentrated silky sky-white optical light pool entering behind the top-left curved shoulder
	bloomDist := math.Hypot((tu-0.17)*1.25, (tv-0.17)*1.25)
	bloom := math.Exp(-bloomDist*bloomDist*4.6) * 0.30
	col = col.add(rgb{bloom * 0.78, bloom * 0.92, bloom * 1.04})

	// Gentle deep sapphire vignette toward lower-right center, lifting slightly right at the outer glass curve
	brEdge := smoothstep(0.68, 1.0, math.Hypot(tu, tv)*0.76) * 0.14
	col = col.add(rgb{brEdge * 0.28, brEdge * 0.56, brEdge * 0.98})

	// Subtle magnified translucent vertical flutes softly continuing through the blue optical glass
	if detailFade > 0.001 {
		const bluePitch = 0.074 // subtly magnified relative to 0.062 dark flutes
		p := (u + 1.015) / bluePitch
		f := p - math.Floor(p) - 0.5
		fluteWave := math.Cos(f * math.Pi * 2.0)
		fluteBoost := fluteWave * 0.024 * detailFade * lerp(0.45, 1.0, 1.0-0.45*diag)
		col = col.add(rgb{fluteBoost * 0.65, fluteBoost * 0.84, fluteBoost * 1.0})
	}
	return col.clamp()
}

func evalKomaIconSample(u, v, sizePx float64) (rgb, float64) {
	aa := 2.2 / max(sizePx, 16)
	const bodyR, bodyN = 0.94, 4.6
	sd := squircleSDF(u, v, bodyR, bodyN)
	bodyMask := 1.0 - smoothstep(-aa, aa, sd)
	if bodyMask <= 0.0005 {
		return rgb{}, 0
	}

	// Outer squircle outward unit normal
	gx := math.Copysign(math.Pow(math.Abs(u)/bodyR+1e-6, bodyN-1), u)
	gy := math.Copysign(math.Pow(math.Abs(v)/bodyR+1e-6, bodyN-1), v)
	glen := math.Hypot(gx, gy)
	nx, ny := gx/glen, gy/glen

	// Size-adaptive micro-detail fades so 16-32px Windows tray icons stay razor crisp
	fluteFade := smoothstep(26.0, 80.0, sizePx)
	rulerFade := smoothstep(40.0, 96.0, sizePx)
	smallBoost := 1.0 - smoothstep(20.0, 64.0, sizePx)

	// 1. Dark vertical-fluted frozen-screen baseplate
	col := evalDarkFlutedBase(u, v, fluteFade)
	col = col.scale(1.0 - smoothstep(-0.055, -0.004, sd)*0.36)

	// 2. Minimal precision silver optical ruler ticks along top and left dark margins
	if rulerFade > 0.001 {
		tickHalfW := max(0.0058, aa*0.90)
		tickPositions := [3]float64{-0.30, 0.12, 0.54}
		tickAlpha := 0.0
		for _, tp := range tickPositions {
			dTop := segmentSDF(u, v, tp, -0.842, tp, -0.742) - tickHalfW
			tickAlpha = max(tickAlpha, 1.0-smoothstep(-aa, aa, dTop))
			dLeft := segmentSDF(u, v, -0.842, tp, -0.742, tp) - tickHalfW
			tickAlpha = max(tickAlpha, 1.0-smoothstep(-aa, aa, dLeft))
		}
		if tickAlpha > 0.001 {
			col = col.mix(rgb{0.62, 0.65, 0.72}, tickAlpha*0.54*rulerFade)
		}
	}

	// 3. Delicate hairline crosshair extension guides radiating from the white crop bracket
	const brPos = -0.535
	const brEnd = -0.055
	if rulerFade > 0.001 {
		guideHalfW := max(0.0040, aa*0.70)
		if u > brEnd {
			dH := math.Abs(v-brPos) - guideHalfW
			fadeH := (1.0 - smoothstep(0.10, 0.88, u)) * 0.40 * rulerFade
			col = col.mix(rgb{0.74, 0.78, 0.86}, (1.0-smoothstep(-aa, aa, dH))*fadeH)
		}
		if v > brEnd {
			dV := math.Abs(u-brPos) - guideHalfW
			fadeV := (1.0 - smoothstep(0.10, 0.88, v)) * 0.40 * rulerFade
			col = col.mix(rgb{0.74, 0.78, 0.86}, (1.0-smoothstep(-aa, aa, dV))*fadeV)
		}
	}

	// 4. Bottom-right luminous Royal-Cobalt Liquid Glass Frame Slab (Corner-Peeking Frame)
	const slabMin = -0.285
	const slabCornerR = 0.355
	slabSD := cornerSlabEdgeSDF(u, v, slabMin, slabCornerR)
	snx, sny := cornerSlabNormal(u, v, slabMin, slabCornerR)

	// Ambient grounded shadow + restrained royal-cobalt optical glow spill onto dark flutes
	if slabSD > -0.01 {
		dOut := max(slabSD, 0.0)
		shadow := math.Exp(-dOut*34.0) * 0.44
		col = col.scale(1.0 - shadow)
		spill := math.Exp(-dOut*6.4) * 0.22
		col = col.add(rgb{0.12, 0.40, 1.00}.scale(spill)).clamp()
	}

	slabMask := 1.0 - smoothstep(-aa, aa, slabSD)
	if slabMask > 0.0005 {
		bevelW := lerp(0.118, 0.095, smallBoost)
		inward := clamp01(-slabSD / bevelW)

		coreCol := evalCobaltCore(u, v, slabMin, fluteFade)
		bevelZone := 1.0 - smoothstep(0.0, bevelW, -slabSD)
		glassCol := coreCol

		if bevelZone > 0.001 {
			// Taper outer glass wall gloss gently right where it merges into the outer squircle rim
			outerFade := smoothstep(-0.004, -0.065, sd)
			domeSlope := math.Cos(inward * math.Pi)
			refractMag := 0.088 * (1.0 - inward*0.50)

			// Real RGB chromatic-dispersion refraction sampling the fluted background & cobalt interior
			sampleChannel := func(shift float64, ch int) float64 {
				su := u + snx*shift
				sv := v + sny*shift
				subSD := cornerSlabEdgeSDF(su, sv, slabMin, slabCornerR)
				bg := evalDarkFlutedBase(su, sv, fluteFade)
				fg := evalCobaltCore(su, sv, slabMin, fluteFade)
				t := 1.0 - smoothstep(-0.035, 0.042, subSD)
				c := bg.mix(fg, t*0.80+0.12)
				return c[ch]
			}
			sR := refractMag * (0.86 + 0.34*domeSlope)
			sG := refractMag * (1.05 + 0.34*domeSlope)
			sB := refractMag * (1.28 + 0.34*domeSlope)
			refracted := rgb{
				sampleChannel(sR, 0),
				sampleChannel(sG, 1),
				sampleChannel(sB, 2),
			}

			// Smoky crystal bevel wall: clearly shows refracted dark glass depth before melting into luminous cobalt
			wallMix := (1.0 - smoothstep(0.55, 0.99, inward)) * 0.90
			glassCol = coreCol.mix(refracted, wallMix)

			// Dark crystal internal total-reflection trough inside the thick bezel wall (creates true 3D glass thickness)
			tirTrough := math.Exp(-math.Pow((inward-0.46)/0.22, 2.0)) * 0.42
			glassCol = glassCol.scale(1.0 - tirTrough)

			// Top-left studio light & C∞-smooth Gaussian curvature focus centered on the top-left bend
			// (avoids any C0 tangent pinch where the curved shoulder meets the straight top/left edges)
			lightDot := max(0.0, -snx*0.72-sny*0.69)
			bendU := slabMin + slabCornerR*0.293
			bendV := slabMin + slabCornerR*0.293
			bendDist := math.Hypot(u-bendU, v-bendV)
			cornerArc := math.Exp(-(bendDist * bendDist) / (0.30 * 0.30))
			cornerWide := math.Exp(-(bendDist * bendDist) / (0.48 * 0.48))

			// 1) Razor-crisp outer crystal bevel specular (white-silver, strongest around curved shoulder)
			outerLip := math.Exp(-math.Pow((inward-0.06)/0.075, 2.0)) * (0.20 + 0.52*lightDot*lightDot + 0.24*cornerWide) * outerFade
			// 2) Silky directional specular reflection crest concentrated smoothly on the top-left curved shoulder
			shoulderGlint := math.Exp(-math.Pow((inward-0.27)/0.16, 2.0)) * (0.06 + 0.72*cornerArc) * outerFade
			// 3) Subtle, refined translucent inner bevel transition (silky white-blue, NOT harsh neon cyan)
			innerEdge := math.Exp(-math.Pow((inward-0.90)/0.088, 2.0)) * (0.14 + 0.44*cornerWide + 0.16*lightDot) * outerFade

			glassCol = glassCol.add(rgb{0.94, 0.97, 1.00}.scale(outerLip * 0.76))
			glassCol = glassCol.add(rgb{0.98, 0.99, 1.00}.scale(shoulderGlint * 0.62))
			glassCol = glassCol.add(rgb{0.84, 0.92, 1.00}.scale(innerEdge * 0.46))

			// Signature Kubai restrained chromatic dispersion: jewel-like warm amber-gold prism streak
			// nestled smoothly inside the high-curvature top-left bend, paired with a whisper of ice-cyan
			amberPeak := math.Exp(-math.Pow((inward-0.57)/0.17, 2.0)) * cornerArc * outerFade
			cyanPeak := math.Exp(-math.Pow((inward-0.21)/0.11, 2.0)) * (0.16*lightDot + 0.84*cornerWide) * outerFade
			glassCol = glassCol.add(rgb{1.00, 0.58, 0.16}.scale(amberPeak * 0.54))
			glassCol = glassCol.add(rgb{0.18, 0.84, 1.00}.scale(cyanPeak * 0.22))
		}

		// Soft luminous cobalt refraction glow along the outer bottom-right squircle edge
		brRim := (1.0 - smoothstep(-0.09, 0.0, sd)) * smoothstep(-0.10, 0.78, u+v) * 0.20
		glassCol = glassCol.add(rgb{0.34, 0.68, 1.00}.scale(brRim)).clamp()

		col = col.mix(glassCol, slabMask)
	}

	// 5. Modern Concentric Rounded Ivory-White Crop Bracket `⌜` + Vertex Alignment Origin Dot
	brHalfT := lerp(0.041, 0.058, smallBoost)
	const brCornerR = 0.148
	dotCenter := -0.605
	dotR := lerp(0.035, 0.048, smallBoost)

	// Grounded soft drop shadow beneath the rounded bracket & alignment dot
	shU, shV := u-0.015, v-0.024
	shBracketSD := lBracketSDF(shU, shV, brPos, brEnd, brCornerR, brHalfT)
	shDotSD := math.Hypot(shU-dotCenter, shV-dotCenter) - dotR
	shSD := min(shBracketSD, shDotSD)
	if shSD < 0.085 {
		shMask := (1.0 - smoothstep(-0.01, 0.075, shSD)) * 0.54
		col = col.scale(1.0 - shMask)
	}

	// Sculpted pure porcelain-ivory rounded L-bracket
	brSD := lBracketSDF(u, v, brPos, brEnd, brCornerR, brHalfT)
	if brMask := 1.0 - smoothstep(-aa, aa, brSD); brMask > 0.0005 {
		ceramic := rgb{0.992, 0.994, 1.000}.mix(rgb{0.845, 0.865, 0.905}, clamp01((v-brPos+0.12)/0.65))
		// Subtle 3D chamfer edge bevel darkening near outer edge of stroke
		edgeBevel := smoothstep(-brHalfT*0.42, 0.0, brSD)
		ceramic = ceramic.scale(1.0 - edgeBevel*0.10)
		col = col.mix(ceramic, brMask)
	}

	// Crisp vertex alignment origin dot
	dotSD := math.Hypot(u-dotCenter, v-dotCenter) - dotR
	if dotMask := 1.0 - smoothstep(-aa, aa, dotSD); dotMask > 0.0005 {
		dotCol := rgb{0.995, 0.996, 1.000}.mix(rgb{0.87, 0.89, 0.93}, clamp01((v-dotCenter+dotR)/(2*dotR))*0.52)
		col = col.mix(dotCol, dotMask)
	}

	// 6. Outer Squircle Specular Bevel Rim (graphite-silver on dark margin, luminous ice-cobalt on blue slab)
	rimW := max(0.013, aa*1.40)
	rimLine := 1.0 - smoothstep(0.0, rimW*1.35, math.Abs(sd+rimW*1.20))
	tlDot, brDot := max(0.0, -nx*0.72-ny*0.69), max(0.0, nx*0.72+ny*0.69)
	rimAmt := rimLine * (0.12 + tlDot*tlDot*0.56 + brDot*brDot*0.24 + max(0.0, -ny)*0.12) * 0.64
	rimTint := rgb{0.88, 0.91, 0.96}.mix(rgb{0.52, 0.78, 1.00}, slabMask*0.78)
	col = col.add(rimTint.scale(rimAmt)).clamp()

	return col.clamp(), bodyMask
}

func clamp01(v float64) float64   { return min(1, max(0, v)) }
func lerp(a, b, t float64) float64 { return a + (b-a)*t }
