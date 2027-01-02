package glasswork

import (
	"sync"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/shader"
)

// kageCommon provides shared SDF, optical grain, 3D bevel height-field optics,
// press-glow, and diagonal specular rim helpers compiled into all Liquid Glass shaders.
const kageCommon = `
func roundRect(p vec2, b vec2, r float) float {
	q := abs(p) - b + vec2(r, r)
	return length(max(q, vec2(0.0, 0.0))) + min(max(q.x, q.y), 0.0) - r
}

func glassGrain(p vec2) float {
	p3 := fract(vec3(p.x, p.y, p.x) * 0.1031)
	p3 += dot(p3, p3.yzx+33.33)
	return fract((p3.x+p3.y)*p3.z) - 0.5
}

func dimF(k float) float {
	return pow(clamp(k, 0.0, 1.0), 1.0/2.2)
}

func dimV3(k vec3) vec3 {
	return pow(clamp(k, vec3(0.0), vec3(1.0)), vec3(1.0/2.2))
}

func bevelHeight(dist float, bevel float) float {
	t := pow(clamp(-dist/max(bevel, 1.0), 0.0, 1.0), 1.0/1.4)
	return sqrt(max(0.0, 1.0-(1.0-t)*(1.0-t)))
}

func applyPressGlow(glass vec3, sz vec2, localDip vec2, pressPos vec2, pressAmt float, pressSpread float, isDark float, glowGain float, whiteLight float, whiteDark float, maxWhite float) vec3 {
	if pressAmt <= 0.004 {
		return glass
	}
	baseSpan := clamp(max(sz.x, sz.y)*0.90, 36.0, 180.0)
	span := baseSpan * (0.48 + 0.62*clamp(pressSpread, 0.0, 1.0))
	pd := length(localDip-pressPos) / max(span, 1.0)
	glowHere := pressAmt * glowGain * exp(-pd*pd*2.0)
	glassL := max(dot(glass, vec3(0.2126, 0.7152, 0.0722)), 0.001)
	glass *= pow(glassL, 1.0/(1.0+glowHere)) / glassL
	whiteStrength := whiteLight
	if isDark > 0.5 {
		whiteStrength = whiteDark
	}
	return mix(glass, vec3(1.0), clamp(pressAmt*whiteStrength*max(1.0-pd, 0.0), 0.0, maxWhite))
}

// applyLiquidBevelLighting applies subtle, halo-free optical depth to a Liquid Glass body:
// a whisper of directional top sky attenuation and gentle internal curvature shading,
// without adding wide perimeter white halos that clash with the central glass tone.
func applyLiquidBevelLighting(
	glass vec3,
	localDip vec2,
	hb vec2,
	distDip float,
	out vec2,
	bevel float,
	unit float,
	pxDip float,
	h float,
	nz float,
	lightPos vec2,
	lightMix float,
	topRefl float,
	topBase float,
	innerStr float,
	rimStr float,
	fresnelStr float,
	causticStr float,
	seamFade float,
) vec3 {
	if seamFade <= 0.001 {
		return glass
	}

	// 1. Whisper-subtle vertical dome gradient (no bright/dark bands).
	ny := localDip.y / max(hb.y, 1.0)
	nx := localDip.x / max(hb.x, 1.0)
	top := ((1.0-smoothstep(-0.15, 0.85, ny))*(1.0-nx*0.10)*topRefl*0.5 + topBase) * seamFade
	if top > 0.0005 {
		glass *= dimV3(vec3(1.0) - vec3(1.0, 1.0, 0.78)*top)
	}

	// 2. Very gentle internal bevel thickness (wide, seamless falloff, zero dark trench).
	up := clamp(-out.y, 0.0, 1.0)
	right := clamp(out.x, 0.0, 1.0)
	left := clamp(-out.x, 0.0, 1.0)
	down := clamp(out.y, 0.0, 1.0)
	inner := innerStr * seamFade
	if inner > 0.0005 {
		wall := smoothstep(-bevel*0.55, 0.0, distDip)
		glass *= dimF(1.0 - wall*(up*0.65+left*0.40+right*0.25+down*0.15)*inner*0.85)
	}

	// 3. Strictly razor-thin optical edge sheen (<= 1.2px) + whisper Fresnel (no wide halo).
	fresnel := pow(clamp(1.0-nz, 0.0, 1.0), 7.0)
	rimW := max(pxDip*0.95, 0.85)
	rimLine := 1.0 - smoothstep(0.0, rimW*1.35, max(-distDip, 0.0))

	key := max(0.0, -(out.x+out.y)*0.7071)
	fill := max(0.0, (out.x+out.y)*0.7071) * 0.65
	studio := max(key*key, fill*fill)

	lightLen := length(lightPos)
	lightDir := vec2(-0.7071, -0.7071)
	if lightLen > 0.5 {
		lightDir = lightPos / lightLen
	}
	facing := clamp(dot(out, lightDir), 0.0, 1.0)
	lean := clamp(lightMix, 0.0, 1.0) * 0.40
	rimDir := mix(studio, facing*facing, lean)

	if rimStr > 0.001 || fresnelStr > 0.001 {
		glass += vec3(1.0) * (rimLine*rimDir*rimStr + fresnel*max(key, facing*lean)*fresnelStr) * seamFade
	}

	// 4. Barely-there warm bottom caustic confined strictly inside the lower 2px lip.
	if causticStr > 0.001 {
		lowerLip := 1.0 - smoothstep(0.0, max(2.2, pxDip*2.0), max(-distDip, 0.0))
		glass += vec3(1.0, 0.94, 0.88) * lowerLip * down * causticStr * seamFade
	}

	return glass
}

// applyGlisseRim applies crisp outer-lip diagonal specular lighting (iOS 26 / Glisse):
// a hairline edge definition beneath a tight 1.15px diagonal specular rim from upper-left
// (with a subtle lower-right echo), fading cleanly to zero on unlit corners with zero halo.
func applyGlisseRim(glass vec3, out vec2, depth float, pxDip float, rimShine float, edgeAlpha float, isDark float, seamFade float) vec3 {
	if seamFade <= 0.001 {
		return glass
	}
	key := max(0.0, -(out.x+out.y))
	fill := max(0.0, out.x+out.y) * 0.72
	facing := max(key, fill)
	rimW := 1.15 * sqrt(max(1.0, facing))
	along := clamp(depth/rimW, 0.0, 1.0)
	rimLight := 0.0
	if along < 1.0 && rimShine > 0.001 {
		rimLight = rimShine * pow(min(1.0, facing), 1.65) * (1.0 - pow(along, 1.5)) * seamFade
	}
	edgeW := max(0.55, pxDip*0.75)
	edgeLine := 1.0 - smoothstep(edgeW-pxDip*0.5, edgeW+pxDip*0.5, depth)
	edgeCol := vec3(0.0)
	if isDark > 0.5 {
		edgeCol = vec3(1.0)
	}
	edgeA := edgeAlpha * edgeLine * (1.0 - rimLight) * seamFade
	glass = mix(glass, edgeCol, clamp(edgeA, 0.0, 1.0))
	glass = mix(glass, vec3(1.0), clamp(rimLight, 0.0, 1.0))
	return glass
}
`

// Physical Liquid Glass GPU backdrop shader:
//   - Mode 0 (PresetLens): crystal-clear curved lens with subtle center magnification,
//     rounded-field rim refraction, 5-tap spectral chromatic dispersion, 3D bevel height-field
//     inner shading, studio + cursor-aimed specular rim, Fresnel sheen, and warm bottom caustic.
//   - Mode 1 (PresetCard): translucent thick-slab liquid glass panel with wide circular-bezel
//     perimeter refraction, edge-clear thinning, chromatic dispersion, internal bevel depth,
//     and crisp diagonal specular rim.
var liquidGlassShader = shader.MustCompile(`package main

var Radius float
var Mode float          // 0 = lens/toolbar, 1 = liquid card/drawer
var IsDark float
var Frost float
var Refract float
var BendCurve float
var EdgeBand float
var Dispersion float
var Saturation float
var Brightness float
var Keep float
var RimStrength float
var InnerStrength float
var BorderAlpha float
var TintColor vec4
var LightPos vec2
var LightMix float
var PressPos vec2
var PressAmt float
var PressSpread float
` + kageCommon + `
func saturateBy(c vec3, s float) vec3 {
	return vec3(
		(0.213+0.787*s)*c.r+(0.715-0.715*s)*c.g+(0.072-0.072*s)*c.b,
		(0.213-0.213*s)*c.r+(0.715+0.285*s)*c.g+(0.072-0.072*s)*c.b,
		(0.213-0.213*s)*c.r+(0.715-0.715*s)*c.g+(0.072+0.928*s)*c.b,
	)
}

// sampleDispersed performs smooth 5-tap spectral chromatic dispersion along the bend vector
// (red refracted farthest, green centered, blue nearest) matching real crown glass dispersion.
func sampleDispersed(pos vec2, bend vec2, split float) vec3 {
	bendLen := length(bend)
	if split > 0.001 && bendLen > 0.35 {
		sp := bend * split
		s0 := backdropSample(pos + bend + sp).rgb
		s1 := backdropSample(pos + bend + sp*0.5).rgb
		s2 := backdropSample(pos + bend).rgb
		s3 := backdropSample(pos + bend - sp*0.5).rgb
		s4 := backdropSample(pos + bend - sp).rgb
		return vec3(
			s0.r*0.52+s1.r*0.33+s2.r*0.15,
			s1.g*0.18+s2.g*0.64+s3.g*0.18,
			s2.b*0.15+s3.b*0.33+s4.b*0.52,
		)
	}
	return backdropSample(pos + bend).rgb
}

func Fragment(dst vec4, pos vec2) vec4 {
	sz := rectSize()
	hb := sz * 0.5
	localDip := pos - hb
	pxDip := 1.0 / max(pixelScale(), 0.5)

	// Mode 0: PresetLens (crystal curved optical toolbars & capsules)
	if Mode < 0.5 {
		radDip := clamp(Radius, 0.0, min(hb.x, hb.y))
		distDip := roundRect(localDip, hb, radDip)
		maskDip := clamp(0.5-distDip*pixelScale(), 0.0, 1.0)
		if maskDip <= 0.001 {
			return vec4(0.0)
		}

		minSide := max(min(sz.x, sz.y), 8.0)
		refH := clamp(minSide, 24.0, 72.0)
		unit := refH / 120.0
		// Keep bevel within corner radius so rectangular cards never develop diagonal seams.
		bevel := min(refH*0.42, max(radDip*1.2, 6.0))

		eDip := max(0.55, 1.1*unit)
		gradDip := vec2(
			roundRect(localDip+vec2(eDip, 0.0), hb, radDip)-roundRect(localDip-vec2(eDip, 0.0), hb, radDip),
			roundRect(localDip+vec2(0.0, eDip), hb, radDip)-roundRect(localDip-vec2(0.0, eDip), hb, radDip),
		)
		out := gradDip / max(length(gradDip), 1e-5)

		// 3D bevel height field and surface normal (for Fresnel & center lens magnification).
		h := bevelHeight(distDip, bevel)
		hx := bevelHeight(roundRect(localDip+vec2(eDip, 0.0), hb, radDip), bevel) - h
		hy := bevelHeight(roundRect(localDip+vec2(0.0, eDip), hb, radDip), bevel) - h
		nVec := normalize(vec3(-(hx/eDip)*42.0*unit, -(hy/eDip)*42.0*unit, 1.0))

		// Rounded refraction field: turns bend vectors smoothly around tighter corners.
		band := clamp(min(EdgeBand, minSide*0.44), 6.0, max(EdgeBand, 6.0))
		fieldRad := min(max(radDip, band), min(hb.x, hb.y))
		fDist := roundRect(localDip, hb, fieldRad)
		fGrad := vec2(
			roundRect(localDip+vec2(eDip, 0.0), hb, fieldRad)-roundRect(localDip-vec2(eDip, 0.0), hb, fieldRad),
			roundRect(localDip+vec2(0.0, eDip), hb, fieldRad)-roundRect(localDip-vec2(0.0, eDip), hb, fieldRad),
		)
		bendOut := fGrad / max(length(fGrad), 1e-5)
		bendEdge := 1.0 - smoothstep(0.0, band, -fDist)

		// Subtle convex center magnification + gentle inward edge refraction.
		magnified := localDip / (1.0 + 0.022*h)
		samplePos := hb + magnified
		pull := Refract * min(band*0.90, 18.0) * pow(bendEdge, BendCurve)
		bend := -bendOut * pull

		glass := sampleDispersed(samplePos, bend, Dispersion)
		glass = saturateBy(glass, Saturation)
		// Optical contrast & tone grading: deep velvety obsidian in dark mode, clean bright crystal in light mode.
		if IsDark > 0.5 {
			glass = (glass-vec3(0.48))*1.15 + vec3(0.48)
			glass *= Brightness
			// Subtle cool obsidian lift so shadows stay rich and readable without crushing to pitch black.
			glass += vec3(0.016, 0.019, 0.026)
		} else {
			glass = (glass-vec3(0.50))*1.08 + vec3(0.50)
			glass *= Brightness
			glass += vec3(0.045, 0.047, 0.050)
		}
		glass = clamp(saturateBy(glass, Keep), vec3(0.0), vec3(1.0))

		// Uniform optical tint from center to edge so the perimeter never shows a bright/color-shifted ring.
		glass = mix(glass, TintColor.rgb, Frost)
		if IsDark > 0.5 {
			glass += vec3(glassGrain(pos) * (0.55 / 255.0))
		}

		// Restrained halo-free optical depth + crisp 1.15px directional glass lip.
		topRefl, topBase, innerK, rimK, fresnelK, causticK, lipShine := 0.025, 0.0, 0.022*InnerStrength, 0.05*RimStrength, 0.022*RimStrength, 0.020, 0.44*RimStrength
		if IsDark > 0.5 {
			topRefl, topBase, innerK, rimK, fresnelK, causticK, lipShine = 0.02, 0.0, 0.015*InnerStrength, 0.06*RimStrength, 0.032*RimStrength, 0.020, 0.36*RimStrength
		}
		glass = applyLiquidBevelLighting(
			glass, localDip, hb, distDip, out, bevel, unit, pxDip, h, nVec.z,
			LightPos, LightMix, topRefl, topBase, innerK, rimK, fresnelK, causticK, 1.0,
		)

		// Crisp upper-left / lower-right specular glass lip catchlight + cursor glint.
		depthDip := max(0.0, -distDip)
		glass = applyGlisseRim(glass, out, depthDip, pxDip, lipShine, BorderAlpha, IsDark, 1.0)
		if LightMix > 0.001 {
			rimBand := 1.0 - smoothstep(0.0, 2.2, abs(distDip+1.0))
			cReach := clamp(min(sz.x, sz.y)*1.85, 56.0, 140.0)
			cDist := length(localDip-LightPos) / cReach
			glintA := 0.34
			if IsDark > 0.5 {
				glintA = 0.28
			}
			glass = mix(glass, vec3(1.0), clamp(rimBand*exp(-cDist*cDist*1.65)*LightMix*glintA, 0.0, 0.55))
		}

		glass = applyPressGlow(glass, sz, localDip, PressPos, PressAmt, PressSpread, IsDark, 1.50, 0.24, 0.14, 0.50)
		glass = clamp(glass, vec3(0.0), vec3(1.0))
		return vec4(glass*maskDip, maskDip)
	}

	// Mode 1: PresetCard (thick-slab translucent Liquid Glass sheets & drawers)
	// Wide circular-bezel perimeter refraction with spectral dispersion, edge-clear thinning,
	// subtle sculpted inner bevel wall, warm bottom caustic, and crisp diagonal specular lip.
	radDip := clamp(Radius, 0.0, min(hb.x, hb.y))
	distDip := roundRect(localDip, hb, radDip)
	mask := clamp(0.5-distDip*pixelScale(), 0.0, 1.0)
	if mask <= 0.001 {
		return vec4(0.0)
	}

	eDip := 0.75
	gradDip := vec2(
		roundRect(localDip+vec2(eDip, 0.0), hb, radDip)-roundRect(localDip-vec2(eDip, 0.0), hb, radDip),
		roundRect(localDip+vec2(0.0, eDip), hb, radDip)-roundRect(localDip-vec2(0.0, eDip), hb, radDip),
	)
	out := gradDip / max(length(gradDip), 1e-5)

	depth := max(0.0, -distDip)
	bevel := clamp(min(EdgeBand, min(sz.x, sz.y)*0.26), 10.0, 36.0)
	x := clamp(depth/bevel, 0.0, 1.0)
	// Circular convex bezel refraction profile: strong optical pull along the rounded perimeter.
	rimProfile := 1.0 - sqrt(max(0.0, (2.0-x)*x))
	pull := Refract * bevel * rimProfile
	bend := -out * pull

	glass := sampleDispersed(pos, bend, Dispersion*step(0.01, pull))
	if Saturation != 1.0 {
		luma := dot(glass, vec3(0.2126, 0.7152, 0.0722))
		glass = max(mix(vec3(luma), glass, Saturation), vec3(0.0))
	}

	// Uniform optical tint from center to edge so large cards stay completely halo-free.
	glass = mix(glass, TintColor.rgb, Frost)
	if IsDark > 0.5 {
		glass += vec3(glassGrain(pos) * (0.60 / 255.0))
	}

	// Restrained optical bevel depth + razor-clean diagonal rim.
	h := bevelHeight(distDip, bevel)
	hx := bevelHeight(roundRect(localDip+vec2(eDip, 0.0), hb, radDip), bevel) - h
	hy := bevelHeight(roundRect(localDip+vec2(0.0, eDip), hb, radDip), bevel) - h
	cardUnit := clamp(bevel/46.0, 0.28, 0.78)
	nVec := normalize(vec3(-(hx/eDip)*40.0*cardUnit, -(hy/eDip)*40.0*cardUnit, 1.0))

	cTopRefl, cInner, cRim, cFresnel, cCaustic := 0.03, 0.018, 0.04, 0.02, 0.015
	if IsDark > 0.5 {
		cTopRefl, cInner, cRim, cFresnel, cCaustic = 0.015, 0.012, 0.04, 0.025, 0.012
	}
	glass = applyLiquidBevelLighting(
		glass, localDip, hb, distDip, out, bevel, cardUnit, pxDip, h, nVec.z,
		LightPos, LightMix, cTopRefl, 0.0, cInner, cRim, cFresnel, cCaustic, 1.0,
	)

	glass = applyPressGlow(glass, sz, localDip, PressPos, PressAmt, PressSpread, IsDark, 1.45, 0.20, 0.10, 0.45)
	glass = applyGlisseRim(glass, out, depth, pxDip, RimStrength, BorderAlpha, IsDark, 1.0)
	glass = clamp(glass, vec3(0.0), vec3(1.0))
	return vec4(glass*mask, mask)
}
`)

// zeroBackdropGlassShader renders tinted Liquid Glass CTAs & zero-backdrop optical pills
// (zero D3D11 backdrop copy/blur): full 3D bevel height-field optics, edge-clear thinning,
// 3-band internal glass thickness, studio + cursor-aimed specular rim, Fresnel sheen,
// warm bottom caustic, and tactile press glow.
var zeroBackdropGlassShader = shader.MustCompile(`package main

var Radius float
var IsDark float
var BaseAlpha float
var RimStrength float
var BorderAlpha float
var TintColor vec4
var LightPos vec2
var LightMix float
var PressPos vec2
var PressAmt float
var PressSpread float
` + kageCommon + `
func Fragment(dst vec4, pos vec2) vec4 {
	sz := rectSize()
	hb := sz * 0.5
	localDip := pos - hb

	radDip := clamp(Radius, 0.0, min(hb.x, hb.y))
	distDip := roundRect(localDip, hb, radDip)
	pxDip := 1.0 / max(pixelScale(), 0.5)
	mask := clamp(0.5-distDip*pixelScale(), 0.0, 1.0)
	if mask <= 0.001 {
		return vec4(0.0)
	}

	minSide := max(min(sz.x, sz.y), 8.0)
	refH := clamp(minSide, 22.0, 64.0)
	unit := refH / 120.0
	bevel := min(refH*0.42, max(radDip*1.2, 6.0))

	eDip := max(0.55, 1.1*unit)
	gradDip := vec2(
		roundRect(localDip+vec2(eDip, 0.0), hb, radDip)-roundRect(localDip-vec2(eDip, 0.0), hb, radDip),
		roundRect(localDip+vec2(0.0, eDip), hb, radDip)-roundRect(localDip-vec2(0.0, eDip), hb, radDip),
	)
	out := gradDip / max(length(gradDip), 1e-5)
	depth := max(0.0, -distDip)

	h := bevelHeight(distDip, bevel)
	hx := bevelHeight(roundRect(localDip+vec2(eDip, 0.0), hb, radDip), bevel) - h
	hy := bevelHeight(roundRect(localDip+vec2(0.0, eDip), hb, radDip), bevel) - h
	nVec := normalize(vec3(-(hx/eDip)*42.0*unit, -(hy/eDip)*42.0*unit, 1.0))

	tintChroma := max(max(TintColor.r, TintColor.g), TintColor.b) - min(min(TintColor.r, TintColor.g), TintColor.b)
	tintLuma := dot(TintColor.rgb, vec3(0.2126, 0.7152, 0.0722))
	isTintedCTA := tintChroma > 0.18
	isCeramicCTA := !isTintedCTA && tintLuma > 0.78 && BorderAlpha < 0.01
	isObsidianCTA := !isTintedCTA && tintLuma < 0.20 && BorderAlpha < 0.01

	vGrad := clamp(0.5+0.5*(localDip.y/max(hb.y, 1.0)), 0.0, 1.0)

	var glass vec3
	rimShine := RimStrength
	edgeA := BorderAlpha
	edgeDark := IsDark
	topRefl, topBase, innerK, rimK, fresnelK, causticK := 0.14, 0.008, 0.075, 0.42, 0.08, 0.065

	if isTintedCTA {
		// Translucent liquid jewel CTA: rich core with subtle vertical sheen, zero bright outer halo.
		glass = mix(mix(TintColor.rgb, vec3(1.0), 0.08), TintColor.rgb*0.88, vGrad)
		rimShine = 0.36
		edgeA = 0.0
		topRefl, topBase, innerK, rimK, fresnelK, causticK = 0.06, 0.0, 0.028, 0.06, 0.030, 0.025
	} else if isCeramicCTA {
		// Luminous liquid porcelain CTA (dark mode hero).
		glass = mix(min(TintColor.rgb+vec3(0.025, 0.025, 0.022), vec3(1.0)), TintColor.rgb*0.94, vGrad)
		rimShine = 0.38
		edgeA = 0.06
		edgeDark = 0.0
		topRefl, topBase, innerK, rimK, fresnelK, causticK = 0.06, 0.0, 0.030, 0.06, 0.025, 0.022
	} else if isObsidianCTA {
		// Machined liquid obsidian CTA (light mode hero): uniform body with crisp diagonal edge.
		glass = mix(TintColor.rgb+vec3(0.032, 0.035, 0.042), TintColor.rgb*0.90, vGrad)
		rimShine = 0.30
		edgeA = 0.0
		topRefl, topBase, innerK, rimK, fresnelK, causticK = 0.03, 0.0, 0.018, 0.05, 0.030, 0.018
	} else if IsDark > 0.5 {
		// Deep smoked obsidian optical pill (scroll overlay bar, dimension badge, pin pills).
		glass = mix(TintColor.rgb+vec3(0.018, 0.022, 0.034), TintColor.rgb*0.86, vGrad)
		glass += vec3(glassGrain(pos) * (0.55 / 255.0))
		rimShine = 0.34
		topRefl, topBase, innerK, rimK, fresnelK, causticK = 0.02, 0.0, 0.015, 0.05, 0.030, 0.018
	} else {
		// Bright crystal light pill (zero-backdrop fallback / toast).
		glass = mix(min(TintColor.rgb+vec3(0.015, 0.015, 0.015), vec3(1.0)), TintColor.rgb*0.985, vGrad)
		rimShine = 0.40
		topRefl, topBase, innerK, rimK, fresnelK, causticK = 0.025, 0.0, 0.020, 0.05, 0.022, 0.018
	}

	glass = applyLiquidBevelLighting(
		glass, localDip, hb, distDip, out, bevel, unit, pxDip, h, nVec.z,
		LightPos, LightMix, topRefl, topBase, innerK, rimK, fresnelK, causticK, 1.0,
	)

	if LightMix > 0.001 {
		rimBand := 1.0 - smoothstep(0.0, 2.0, depth)
		cReach := clamp(min(sz.x, sz.y)*1.80, 52.0, 130.0)
		cDist := length(localDip-LightPos) / cReach
		glintA := 0.28
		if isObsidianCTA || (IsDark > 0.5 && !isTintedCTA && !isCeramicCTA) {
			glintA = 0.24
		}
		glass = mix(glass, vec3(1.0), clamp(rimBand*exp(-cDist*cDist*1.65)*LightMix*glintA, 0.0, 0.44))
	}

	glass = applyPressGlow(glass, sz, localDip, PressPos, PressAmt, PressSpread, IsDark, 1.50, 0.22, 0.14, 0.48)
	glass = applyGlisseRim(glass, out, depth, pxDip, rimShine, edgeA, edgeDark, 1.0)
	glass = clamp(glass, vec3(0.0), vec3(1.0))

	a := clamp(BaseAlpha, 0.0, 1.0) * mask
	return vec4(glass*a, a)
}
`)

var (
	uZRadius      = zeroBackdropGlassShader.Uniform("Radius")
	uZIsDark      = zeroBackdropGlassShader.Uniform("IsDark")
	uZBaseAlpha   = zeroBackdropGlassShader.Uniform("BaseAlpha")
	uZRimStrength = zeroBackdropGlassShader.Uniform("RimStrength")
	uZBorderAlpha = zeroBackdropGlassShader.Uniform("BorderAlpha")
	uZTintColor   = zeroBackdropGlassShader.Uniform("TintColor")
	uZLightPos    = zeroBackdropGlassShader.Uniform("LightPos")
	uZLightMix    = zeroBackdropGlassShader.Uniform("LightMix")
	uZPressPos    = zeroBackdropGlassShader.Uniform("PressPos")
	uZPressAmt    = zeroBackdropGlassShader.Uniform("PressAmt")
	uZPressSpread = zeroBackdropGlassShader.Uniform("PressSpread")

	zeroBackdropValuesPool = sync.Pool{New: func() any { return zeroBackdropGlassShader.NewValues() }}

	uRadius        = liquidGlassShader.Uniform("Radius")
	uMode          = liquidGlassShader.Uniform("Mode")
	uIsDark        = liquidGlassShader.Uniform("IsDark")
	uFrost         = liquidGlassShader.Uniform("Frost")
	uRefract       = liquidGlassShader.Uniform("Refract")
	uBendCurve     = liquidGlassShader.Uniform("BendCurve")
	uEdgeBand      = liquidGlassShader.Uniform("EdgeBand")
	uDispersion    = liquidGlassShader.Uniform("Dispersion")
	uSaturation    = liquidGlassShader.Uniform("Saturation")
	uBrightness    = liquidGlassShader.Uniform("Brightness")
	uKeep          = liquidGlassShader.Uniform("Keep")
	uRimStrength   = liquidGlassShader.Uniform("RimStrength")
	uInnerStrength = liquidGlassShader.Uniform("InnerStrength")
	uBorderAlpha   = liquidGlassShader.Uniform("BorderAlpha")
	uTintColor     = liquidGlassShader.Uniform("TintColor")
	uLightPos      = liquidGlassShader.Uniform("LightPos")
	uLightMix      = liquidGlassShader.Uniform("LightMix")
	uPressPos      = liquidGlassShader.Uniform("PressPos")
	uPressAmt      = liquidGlassShader.Uniform("PressAmt")
	uPressSpread   = liquidGlassShader.Uniform("PressSpread")

	liquidGlassValuesPool = sync.Pool{New: func() any { return liquidGlassShader.NewValues() }}
)

// Preset distinguishes interactive optical toolbars, frosted content cards, and inline glass pills.
type Preset uint8

const (
	PresetLens   Preset = iota // Clear curved optical lens (floating toolbars, capsules)
	PresetCard                 // Frosted radial-bend content panel (drawers, sheets)
	PresetTinted               // Vivid tinted liquid glass CTA (zero-backdrop inline pass)
	PresetPill                 // Nested optical glass pill (zero-backdrop inline pass)
)

// Surface configures the physical Liquid Glass material for a MyGo UI element.
type Surface struct {
	Kind       Kind
	Preset     Preset
	Tint       ui.Color
	Density    float32
	Keep       float32
	Floor      float32
	Blur       float32
	Shadow     bool
	CursorLite bool
}

type (
	pressAnimKey   struct{}
	pressSpreadKey struct{}
	hoverAnimKey   struct{}
	lightXAnimKey  struct{}
	lightYAnimKey  struct{}
)

type pressSpotState struct {
	x, y       float32
	hasSpot    bool
	wasPressed bool
	wasHovered bool
	lastLX     float32
	lastLY     float32
	hasLightPt bool
}

type interactiveSurface struct {
	Surface
	pressAmt    float32
	pressSpread float32
	pressX      float32
	pressY      float32
	lightX      float32
	lightY      float32
	lightMix    float32
}

func Light() Surface {
	return Surface{Kind: KindLight, Preset: PresetLens, Density: 0.35, Keep: 1.0, Blur: 2.8, Shadow: true, CursorLite: true}
}

func Dark() Surface {
	return Surface{Kind: KindDark, Preset: PresetLens, Density: 0.35, Keep: 1.0, Blur: 2.8, Shadow: true, CursorLite: true}
}

func Card(kind Kind) Surface {
	blur := float32(6.0)
	if kind == KindDark {
		blur = 6.5
	}
	return Surface{Kind: kind, Preset: PresetCard, Density: 0.35, Keep: 1.0, Blur: blur, Shadow: true}
}

// CardFromAdaptation constructs a PresetCard surface from a backdrop Adaptation.
// Dark cards retain their fixed obsidian material; Light cards lift frost and blur
// over mid-tone veiled backdrops so dense text panels remain bright and legible.
func CardFromAdaptation(a Adaptation) Surface {
	if a.Kind == KindDark {
		return Card(KindDark)
	}
	s := Card(KindLight)
	s.Density = a.Density
	s.Keep = a.Keep
	if a.Floor > 0 {
		s.Floor = clamp32(a.Floor+0.10, 0.50, 0.84)
		s.Blur = 6.0 + 3.0*clamp32(a.Density, 0, 1)
	}
	return s
}

// CardFromSurface derives a matching PresetCard surface from an existing glass Surface,
// preserving Light-mode veil floor/blur elevation while keeping Dark cards unchanged.
func CardFromSurface(src Surface) Surface {
	if src.Kind == KindDark {
		return Card(KindDark)
	}
	s := Card(KindLight)
	s.Density = src.Density
	s.Keep = src.Keep
	if src.Floor > 0 {
		s.Floor = clamp32(src.Floor+0.10, 0.50, 0.84)
		s.Blur = 6.0 + 3.0*clamp32(src.Density, 0, 1)
	}
	return s
}

func FromAdaptation(a Adaptation) Surface {
	s := Surface{
		Kind:       a.Kind,
		Preset:     PresetLens,
		Density:    a.Density,
		Keep:       a.Keep,
		Floor:      a.Floor,
		Blur:       3.2 + 2.8*clamp32(a.Density, 0, 1),
		Shadow:     true,
		CursorLite: true,
	}
	return s
}

func Tinted(c ui.Color) Surface {
	return Surface{Kind: KindDark, Preset: PresetTinted, Tint: c, Shadow: true, CursorLite: true}
}

func Pill(kind Kind) Surface {
	return Surface{Kind: kind, Preset: PresetPill, Shadow: true, CursorLite: true}
}

// Composer returns a high-legibility frosted Liquid Glass surface tuned for
// floating inline text inputs over arbitrary busy desktop screenshots.
func Composer(kind Kind) Surface {
	return Surface{
		Kind:       kind,
		Preset:     PresetLens,
		Density:    0.82,
		Floor:      0.78,
		Keep:       0.84,
		Blur:       8.5,
		Shadow:     true,
		CursorLite: true,
	}
}

// BuildMaterial tracks press glow and spring-smoothed cursor rim light for an element.
func (s Surface) BuildMaterial(e ui.Element) ui.Material {
	if !s.CursorLite && s.Preset == PresetCard {
		return s
	}
	isPressed, isHovered := e.Pressed(), e.Hovered()

	pressTarget, pressAnim := float32(0), SpringGlowFade
	if isPressed {
		pressTarget, pressAnim = 1, SpringGlowRise
	}
	pAmt := e.AnimateTo(pressAnimKey{}, pressTarget, pressAnim)

	var spreadTarget, hoverTarget float32
	if isPressed || pAmt > 0.01 {
		spreadTarget = 1
	}
	if isHovered {
		hoverTarget = 1
	}
	pSpread := e.AnimateTo(pressSpreadKey{}, spreadTarget, SpringGlowSpread)
	hAmt := e.AnimateTo(hoverAnimKey{}, hoverTarget, AnimColorFade)

	px, py, hasPt := e.PointerPosition()
	spot := ui.Local(e, "glass-press-spot", func() pressSpotState { return pressSpotState{} })
	if isPressed && !spot.wasPressed {
		spot.wasPressed = true
		if hasPt {
			spot.x, spot.y, spot.hasSpot = px, py, true
		}
	} else if !isPressed {
		spot.wasPressed = false
	}

	b := e.Bounds()
	anchorX, anchorY := b.W*0.5, b.H*0.5
	if spot.hasSpot {
		anchorX, anchorY = spot.x, spot.y
	}

	// Jump immediately to cursor entry point on hover enter to avoid top-edge sweep.
	var lx, ly float32
	if isHovered && hasPt {
		spot.lastLX, spot.lastLY, spot.hasLightPt = px, py, true
		if !spot.wasHovered {
			lx = e.Jump(lightXAnimKey{}, px)
			ly = e.Jump(lightYAnimKey{}, py)
		} else {
			lx = e.AnimateTo(lightXAnimKey{}, px, SpringCursor)
			ly = e.AnimateTo(lightYAnimKey{}, py, SpringCursor)
		}
	} else if spot.hasLightPt {
		lx = e.AnimateTo(lightXAnimKey{}, spot.lastLX, SpringCursor)
		ly = e.AnimateTo(lightYAnimKey{}, spot.lastLY, SpringCursor)
	} else {
		lx, ly = b.W*0.5, b.H*0.5
	}
	spot.wasHovered = isHovered

	return interactiveSurface{
		Surface:     s,
		pressAmt:    clamp32(pAmt, 0, 1.25),
		pressSpread: clamp32(pSpread, 0, 1),
		pressX:      anchorX,
		pressY:      anchorY,
		lightX:      lx,
		lightY:      ly,
		lightMix:    hAmt,
	}
}

func (Surface) NativeGlass() (ui.NativeGlassSpec, bool) { return ui.NativeGlassSpec{}, false }
func (interactiveSurface) NativeGlass() (ui.NativeGlassSpec, bool) {
	return ui.NativeGlassSpec{}, false
}

func (s Surface) String() string {
	if s.Kind == KindDark {
		return "liquid-glass(dark)"
	}
	return "liquid-glass(light)"
}

func Paint(p *ui.Painter, box ui.Rect, radius float32, s Surface) {
	s.PaintMaterial(p, box, [4]float32{radius, radius, radius, radius})
}

func (s Surface) PaintMaterial(p *ui.Painter, box ui.Rect, radii [4]float32) {
	paintOptical(p, box, radii, interactiveSurface{Surface: s})
}

func (is interactiveSurface) PaintMaterial(p *ui.Painter, box ui.Rect, radii [4]float32) {
	paintOptical(p, box, radii, is)
}

func paintZeroBackdrop(p *ui.Painter, box ui.Rect, rad float32, is interactiveSurface) {
	s := is.Surface
	var zTint ui.Color
	var zIsDark, zAlpha, zRim, zBorderA float32

	if s.Preset == PresetTinted {
		zTint = s.Tint
		if zTint.A == 0 {
			zTint = ui.Hex("#2667F5")
		}
		zIsDark, zAlpha, zRim, zBorderA = 1.0, 0.96, 0.56, 0.0
	} else if s.Kind == KindDark {
		zIsDark, zTint = 1.0, ui.RGB(22, 25, 34)
		zAlpha, zRim, zBorderA = 0.88, 0.36, 0.09
	} else {
		zIsDark, zTint = 0.0, ui.RGB(254, 254, 255)
		zAlpha, zRim, zBorderA = 0.88, 0.40, 0.07
	}

	if p.Preferences().ReduceTransparency {
		if s.Shadow {
			p.Shadow(box, rad, 0, 4, 14, 0, ui.RGBA(0, 0, 0, 0.14))
		}
		p.Fill(box, zTint.Alpha(0.96), rad)
		p.Stroke(box, ui.RGBA(0, 0, 0, 0.14), rad, 1)
		return
	}

	if s.Shadow {
		if s.Preset == PresetTinted {
			luma := 0.2126*float32(zTint.R)/255.0 + 0.7152*float32(zTint.G)/255.0 + 0.0722*float32(zTint.B)/255.0
			switch {
			case luma > 0.75:
				p.Shadow(box, rad, 0, 6, 20, 0, ui.RGBA(0, 0, 0, 0.36))
				p.Shadow(box, rad, 0, 1, 4, 0, ui.RGBA(0, 0, 0, 0.18))
			case luma < 0.22:
				p.Shadow(box, rad, 0, 6, 18, 0, ui.RGBA(0, 0, 0, 0.18))
				p.Shadow(box, rad, 0, 1, 4, 0, ui.RGBA(0, 0, 0, 0.12))
			default:
				p.Shadow(box, rad, 0, 4, 14, 0, zTint.Alpha(0.20))
				p.Shadow(box, rad, 0, 1, 4, 0, ui.RGBA(0, 0, 0, 0.16))
			}
		} else if s.Kind == KindDark {
			p.Shadow(box, rad, 0, 12, 32, 0, ui.RGBA(0, 0, 0, 0.38))
			p.Shadow(box, rad, 0, 2, 8, 0, ui.RGBA(0, 0, 0, 0.22))
		} else {
			p.Shadow(box, rad, 0, 8, 24, 0, ui.RGBA(25, 25, 35, 0.12))
			p.Shadow(box, rad, 0, 1, 4, 0, ui.RGBA(25, 25, 35, 0.06))
		}
	}

	zv := zeroBackdropValuesPool.Get().(*shader.Values)
	defer zeroBackdropValuesPool.Put(zv)
	zv.Float(uZRadius, rad)
	zv.Float(uZIsDark, zIsDark)
	zv.Float(uZBaseAlpha, zAlpha)
	zv.Float(uZRimStrength, zRim)
	zv.Float(uZBorderAlpha, zBorderA)
	zv.Color(uZTintColor, zTint)
	zv.Vec2(uZLightPos, is.lightX-box.W*0.5, is.lightY-box.H*0.5)
	zv.Float(uZLightMix, is.lightMix)
	zv.Vec2(uZPressPos, is.pressX-box.W*0.5, is.pressY-box.H*0.5)
	zv.Float(uZPressAmt, is.pressAmt)
	zv.Float(uZPressSpread, is.pressSpread)

	zeroBackdropGlassShader.Draw(p, box, shader.Options{Radius: rad, Values: zv})
}

func paintOptical(p *ui.Painter, box ui.Rect, radii [4]float32, is interactiveSurface) {
	if box.W <= 0 || box.H <= 0 {
		return
	}
	s := is.Surface
	rad := min(max(radii[0], radii[1], radii[2], radii[3]), min(box.W, box.H)*0.5)

	if s.Preset == PresetTinted || s.Preset == PresetPill {
		paintZeroBackdrop(p, box, rad, is)
		return
	}

	var (
		mode, isDark, frost, refract, bendCurve, edgeBand, dispersion float32
		saturation, rimStrength, innerStr, borderAlpha, blur          float32
	)
	brightness := float32(1.0)
	keep := s.Keep
	if keep <= 0 {
		keep = 1.0
	}
	tintRGB := ui.Hex("#FFFFFF")
	if s.Preset == PresetCard {
		tintRGB = ui.RGB(249, 250, 253)
	}
	if s.Kind == KindDark {
		isDark = 1.0
		tintRGB = ui.Hex("#151822")
		if s.Preset == PresetCard {
			tintRGB = ui.RGB(22, 24, 30)
		}
	}

	switch s.Preset {
	case PresetCard:
		mode = 1.0
		if s.Kind == KindDark {
			frost, borderAlpha, rimStrength, saturation = 0.48, 0.08, 0.30, 1.48
		} else {
			frost = clamp32(max(s.Floor, 0.50), 0.50, 0.86)
			borderAlpha, rimStrength, saturation = 0.06, 0.42, 1.50
		}
		refract, edgeBand, dispersion = 0.82, 26.0, 0.13
		blur = s.Blur
		if blur <= 0 {
			blur = 6.0
		}
	default:
		mode = 0.0
		density := clamp32(s.Density, 0.0, 1.0)
		if s.Kind == KindDark {
			frost = clamp32(max(s.Floor, 0.34+(0.50-0.34)*density), 0.34, 0.86)
			saturation, brightness = 1.46, 1.02
		} else {
			frost = clamp32(max(s.Floor, 0.38+(0.54-0.38)*density), 0.38, 0.86)
			saturation, brightness = 1.38, 1.12
		}
		refract, bendCurve, edgeBand, dispersion = 0.76, 1.85, 28.0, 0.11
		rimStrength, innerStr = 1.0, 1.0
		borderAlpha = 0.0
		blur = s.Blur
		if blur <= 0 {
			blur = 2.8
		}
	}

	if p.Preferences().ReduceTransparency {
		if s.Shadow {
			p.Shadow(box, rad, 0, 8, 22, 0, ui.RGBA(0, 0, 0, 0.14))
		}
		p.Fill(box, tintRGB.Alpha(0.96), rad)
		p.Stroke(box, ui.RGBA(0, 0, 0, 0.14), rad, 1)
		return
	}

	if s.Shadow {
		drawBackdropShadow(p, box, rad, s.Preset, s.Kind)
	}

	vals := liquidGlassValuesPool.Get().(*shader.Values)
	defer liquidGlassValuesPool.Put(vals)
	vals.Float(uRadius, rad)
	vals.Float(uMode, mode)
	vals.Float(uIsDark, isDark)
	vals.Float(uFrost, frost)
	vals.Float(uRefract, refract)
	vals.Float(uBendCurve, bendCurve)
	vals.Float(uEdgeBand, edgeBand)
	vals.Float(uDispersion, dispersion)
	vals.Float(uSaturation, saturation)
	vals.Float(uBrightness, brightness)
	vals.Float(uKeep, keep)
	vals.Float(uRimStrength, rimStrength)
	vals.Float(uInnerStrength, innerStr)
	vals.Float(uBorderAlpha, borderAlpha)
	vals.Color(uTintColor, tintRGB)
	vals.Vec2(uLightPos, is.lightX-box.W*0.5, is.lightY-box.H*0.5)
	vals.Float(uLightMix, is.lightMix)
	vals.Vec2(uPressPos, is.pressX-box.W*0.5, is.pressY-box.H*0.5)
	vals.Float(uPressAmt, is.pressAmt)
	vals.Float(uPressSpread, is.pressSpread)

	liquidGlassShader.Draw(p, box, shader.Options{BackdropBlur: blur, Radius: rad, Values: vals})
}

func drawBackdropShadow(p *ui.Painter, box ui.Rect, rad float32, preset Preset, kind Kind) {
	if preset == PresetCard {
		if kind == KindDark {
			p.Shadow(box, rad, 0, 18, 48, 0, ui.RGBA(0, 0, 0, 0.44))
			p.Shadow(box, rad, 0, 3, 12, 0, ui.RGBA(0, 0, 0, 0.24))
		} else {
			p.Shadow(box, rad, 0, 14, 40, 0, ui.RGBA(25, 25, 35, 0.12))
			p.Shadow(box, rad, 0, 3, 10, 0, ui.RGBA(25, 25, 35, 0.06))
		}
		return
	}
	if kind == KindDark {
		p.Shadow(box, rad, 0, 10, 28, 0, ui.RGBA(0, 0, 0, 0.36))
		p.Shadow(box, rad, 0, 4, 14, 0, ui.RGBA(0, 0, 0, 0.26))
		p.Shadow(box, rad, 0, 0, 0, 0.5, ui.RGBA(0, 0, 0, 0.34))
		return
	}
	p.Shadow(box, rad, 0, 10, 28, 0, ui.RGBA(0, 0, 0, 0.075))
	p.Shadow(box, rad, 0, 4, 16, 0, ui.RGBA(0, 0, 0, 0.125))
	p.Shadow(box, rad, 0, 0, 0, 0.5, ui.RGBA(0, 0, 0, 0.16))
}

func clamp32(v, lo, hi float32) float32 { return min(hi, max(lo, v)) }
