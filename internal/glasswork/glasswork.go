package glasswork

import (
	"sync"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/shader"
)

// kageCommon provides shared SDF, optical grain, press-glow, and directional hairline border
// helpers compiled into all three Liquid Glass shaders.
const kageCommon = `
func roundRect(p vec2, b vec2, r float) float {
	q := abs(p) - b + vec2(r, r)
	return length(max(q, vec2(0.0, 0.0))) + min(max(q.x, q.y), 0.0) - r
}

func dim1(k float) float {
	return pow(clamp(k, 0.0, 1.0), 1.0/2.2)
}

func glassGrain(p vec2) float {
	p3 := fract(vec3(p.x, p.y, p.x) * 0.1031)
	p3 += dot(p3, p3.yzx+33.33)
	return fract((p3.x+p3.y)*p3.z) - 0.5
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

func applyDirBorder(glass vec3, dir vec2, dist float, bw float, aa float, devPx float, borderAlpha float, isDark float, seamFade float, sepAlpha float) vec3 {
	if borderAlpha <= 0.001 || bw <= 0.0 {
		return glass
	}
	bLine := smoothstep(-bw-aa, -bw+aa, dist)
	cornerB := pow(clamp(abs(dir.x)*abs(dir.y)*2.0, 0.0, 1.0), 0.75)
	tlB := pow(max(dot(dir, normalize(vec2(-0.70, -0.71))), 0.0), 2.2) * (0.22 + 0.56*cornerB)
	brB := pow(max(dot(dir, normalize(vec2(0.70, 0.71))), 0.0), 2.6) * (0.16 + 0.44*cornerB)
	up := clamp(-dir.y, 0.0, 1.0)
	down := clamp(dir.y, 0.0, 1.0)
	borderDir := 0.48 + up*0.38 + tlB*0.48 + brB*0.30 - down*0.16
	bCol := vec3(1.0)
	if isDark > 0.5 {
		bCol = vec3(0.95, 0.97, 1.0)
	}
	glass = mix(glass, bCol, clamp(bLine*borderAlpha*borderDir*seamFade, 0.0, 0.94))
	if isDark < 0.5 {
		outSep := smoothstep(-devPx*0.90-aa, -devPx*0.08, dist) * (0.45 + down*0.55)
		glass = mix(glass, vec3(0.12, 0.14, 0.18), outSep*sepAlpha*seamFade)
	}
	return glass
}
`

// Physical Liquid Glass GPU backdrop shader:
//   - Mode 0 (PresetLens): thick-rim inward refraction with flat crystal center, tone grading,
//     adaptive tint wash, 7-layer analytical inset catchlights/bevel, and hover/press glow.
//   - Mode 1 (PresetCard): radial-pulling frosted pane with dispersion, thick-glass bevel, and 1px hairline.
var liquidGlassShader = shader.MustCompile(`package main

var Radius float
var Mode float          // 0 = lens/toolbar, 1 = frosted card/drawer
var IsDark float
var Frost float
var Refract float
var BendCurve float
var EdgeBand float
var Dispersion float
var Saturation float
var Brightness float
var Contrast float
var Keep float
var RimStrength float
var InnerStrength float
var TopRefl float
var Caustic float
var BorderAlpha float
var BorderWidth float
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

func insetBoxShadow(p vec2, hb vec2, r float, offset vec2, blur float, spread float) float {
	cutHB := max(hb-vec2(spread), vec2(0.5))
	cutR := clamp(r-spread, 0.0, min(cutHB.x, cutHB.y))
	dCut := roundRect(p-offset, cutHB, cutR)
	if blur <= 0.01 {
		px := max(0.75/pixelScale(), 0.4)
		return smoothstep(-px, px, dCut)
	}
	sigma := max(blur*0.5, 0.35)
	return 1.0 / (1.0 + exp(-clamp(1.702*dCut/sigma, -12.0, 12.0)))
}

func sampleDispersed(pos vec2, bend vec2, split float) vec3 {
	if split > 0.001 && length(bend) > 0.01 {
		return vec3(
			backdropSample(pos+bend*(1.0+split)).r,
			backdropSample(pos+bend).g,
			backdropSample(pos+bend*(1.0-split)).b,
		)
	}
	return backdropSample(pos + bend).rgb
}

func Fragment(dst vec4, pos vec2) vec4 {
	sz := rectSize()
	hb := sz * 0.5
	localDip := pos - hb

	// Mode 0: PresetLens (floating toolbars & capsules)
	if Mode < 0.5 {
		radDip := clamp(Radius, 0.0, min(hb.x, hb.y))
		distDip := roundRect(localDip, hb, radDip)
		maskDip := clamp(0.5-distDip*pixelScale(), 0.0, 1.0)
		if maskDip <= 0.001 {
			return vec4(0.0)
		}

		eDip := 0.5
		gradDip := vec2(
			roundRect(localDip+vec2(eDip, 0.0), hb, radDip)-roundRect(localDip-vec2(eDip, 0.0), hb, radDip),
			roundRect(localDip+vec2(0.0, eDip), hb, radDip)-roundRect(localDip-vec2(0.0, eDip), hb, radDip),
		)
		inward := -gradDip / max(length(gradDip), 1e-5)
		rim := clamp(min(EdgeBand, min(sz.x, sz.y)/3.5), 4.0, max(EdgeBand, 4.0))
		depth := clamp(-distDip/rim, 0.0, 1.0)
		amount := Refract * rim * pow(1.0-depth, BendCurve)

		glass := sampleDispersed(pos, inward*amount, Dispersion)
		glass = saturateBy(glass, Saturation)
		glass = (glass-vec3(0.5))*Contrast + vec3(0.5)
		glass *= Brightness
		glass = clamp(saturateBy(glass, Keep), vec3(0.0), vec3(1.0))
		glass = mix(glass, TintColor.rgb, Frost)

		// 7-layer analytical inset bevel + rim catchlights
		bBot := insetBoxShadow(localDip, hb, radDip, vec2(0.0, -6.0), 8.0, -6.0)
		bRight := insetBoxShadow(localDip, hb, radDip, vec2(-4.0, 0.0), 8.0, -6.0)
		bLeft := insetBoxShadow(localDip, hb, radDip, vec2(4.0, 0.0), 8.0, -6.0)
		bTop := insetBoxShadow(localDip, hb, radDip, vec2(0.0, 6.0), 8.0, -6.0)
		rimEven := insetBoxShadow(localDip, hb, radDip, vec2(0.0, 0.0), 0.0, 0.5)

		catchK, bevelK := RimStrength, InnerStrength
		if IsDark > 0.5 {
			glass = mix(glass, vec3(0.0), clamp(bBot*0.08*bevelK, 0.0, 0.45))
			glass = mix(glass, vec3(1.0), clamp(bRight*0.04*bevelK, 0.0, 0.45))
			glass = mix(glass, vec3(1.0), clamp(bLeft*0.07*bevelK, 0.0, 0.45))
			glass = mix(glass, vec3(1.0), clamp(bTop*0.18*bevelK, 0.0, 0.50))
			rimBR := insetBoxShadow(localDip, hb, radDip, vec2(-1.0, -1.0), 0.5, -0.5)
			rimTL := insetBoxShadow(localDip, hb, radDip, vec2(1.0, 1.0), 0.5, -0.5)
			glass = mix(glass, vec3(1.0), clamp(rimEven*0.06*catchK, 0.0, 0.65))
			glass = mix(glass, vec3(1.0), clamp(rimBR*0.18*catchK, 0.0, 0.70))
			glass = mix(glass, vec3(1.0), clamp(rimTL*0.46*catchK, 0.0, 0.85))
		} else {
			glass = mix(glass, vec3(0.0), clamp(bBot*0.06*bevelK, 0.0, 0.35))
			glass = mix(glass, vec3(1.0), clamp(bRight*0.12*bevelK, 0.0, 0.50))
			glass = mix(glass, vec3(1.0), clamp(bLeft*0.22*bevelK, 0.0, 0.55))
			glass = mix(glass, vec3(1.0), clamp(bTop*0.50*bevelK, 0.0, 0.72))
			rimBR := insetBoxShadow(localDip, hb, radDip, vec2(-1.5, -1.5), 1.0, -1.0)
			rimTL := insetBoxShadow(localDip, hb, radDip, vec2(1.5, 1.5), 1.0, -1.0)
			glass = mix(glass, vec3(1.0), clamp(rimEven*0.30*catchK, 0.0, 0.80))
			glass = mix(glass, vec3(1.0), clamp(rimBR*0.60*catchK, 0.0, 0.90))
			glass = mix(glass, vec3(1.0), clamp(rimTL*1.00*catchK, 0.0, 0.96))
		}

		if LightMix > 0.001 {
			rimBand := 1.0 - smoothstep(0.0, 1.8, abs(distDip+0.9))
			cReach := clamp(min(sz.x, sz.y)*1.75, 52.0, 120.0)
			cDist := length(localDip-LightPos) / cReach
			glintA := 0.24
			if IsDark > 0.5 {
				glintA = 0.22
			}
			glass = mix(glass, vec3(1.0), clamp(rimBand*exp(-cDist*cDist*1.8)*LightMix*glintA, 0.0, 0.45))
		}
		glass = applyPressGlow(glass, sz, localDip, PressPos, PressAmt, PressSpread, IsDark, 1.45, 0.22, 0.12, 0.48)
		glass = clamp(glass, vec3(0.0), vec3(1.0))
		return vec4(glass*maskDip, maskDip)
	}

	// Mode 1: PresetCard (frosted drawers, sheets, popovers)
	refH := clamp(min(sz.x, sz.y), 24.0, 72.0)
	unit := refH / 120.0
	local := localDip / unit
	halfU := hb / unit
	rU := max(0.0, min(Radius/unit, min(halfU.x, halfU.y)-0.5))

	dist := roundRect(local, halfU, rU)
	devPxU := 1.0 / (unit * pixelScale())
	aa := max(devPxU, 0.5)
	mask := 1.0 - smoothstep(-aa, aa, dist)
	if mask <= 0.001 {
		return vec4(0.0)
	}

	bevel := 50.4
	if rU < halfU.y*0.85 {
		bevel = min(bevel, max(12.0, rU*1.2))
	}
	eps := 1.25
	dir := normalize(vec2(
		roundRect(local+vec2(eps, 0.0), halfU, rU)-dist,
		roundRect(local+vec2(0.0, eps), halfU, rU)-dist,
	) + vec2(1e-5, 1e-5))

	invBevel := 1.0 / max(bevel, 1.0)
	u := clamp(-dist*invBevel, 0.0, 1.0)
	omt := 1.0 - pow(u, 1.0/1.4)
	h := sqrt(max(0.0, 1.0-omt*omt))
	depth := clamp(1.0-h, 0.0, 1.0)
	dhdd := 0.0
	if u > 0.0002 && u < 0.999 {
		dhdd = -(omt / max(h, 0.08)) * (1.0 / 1.4) * pow(u, (1.0/1.4)-1.0) * invBevel
	}
	normal := normalize(vec3(-dir.x*dhdd*42.0, -dir.y*dhdd*42.0, 1.0))

	edge := 1.0 - smoothstep(0.0, bevel*EdgeBand, -dist)
	nx, ny, ly := local.x/max(halfU.x, 1.0), local.y/max(halfU.y, 1.0), local.y

	minHalf := min(halfU.x, halfU.y)
	ratio := clamp(1.0-abs(dist)/max(minHalf*1.35, 1.0), 0.0, 1.0)
	kRad := pow(ratio, BendCurve) * smoothstep(1.5/unit, -0.5/unit, dist)
	radDir := -local / max(length(local), 0.001)
	totalBend := radDir*kRad*(min(sz.x, sz.y)*0.085) - dir*(Refract*pow(edge, 1.75)*unit*0.55)
	glass := sampleDispersed(pos, totalBend, Dispersion*0.35*step(0.01, edge))

	if Saturation != 1.0 {
		luma := dot(glass, vec3(0.2126, 0.7152, 0.0722))
		glass = max(mix(vec3(luma), glass, Saturation), vec3(0.0))
	}
	vF := clamp(0.5+0.5*ny, 0.0, 1.0)
	bodyTint := mix(min(TintColor.rgb+vec3(0.02), vec3(1.0)), TintColor.rgb*0.97, vF)
	if IsDark > 0.5 {
		bodyTint = mix(TintColor.rgb+vec3(0.036, 0.040, 0.048), TintColor.rgb*0.84, vF)
	}
	glass = mix(glass, bodyTint, Frost*(1.0-edge*0.24))

	slabRim := exp(-pow((dist+devPxU*4.0)/max(devPxU*3.4, 2.0), 2.0)) * smoothstep(0.0, devPxU*1.2, -dist)
	bevelCatch := 0.40 + clamp(-dir.y, 0.0, 1.0)*0.36 + pow(clamp(abs(dir.x)*abs(dir.y)*2.0, 0.0, 1.0), 0.75)*0.32
	if IsDark > 0.5 {
		glass += vec3(glassGrain(pos)*(1.1/255.0)) + vec3(0.056, 0.060, 0.068)*slabRim*bevelCatch
	} else {
		glass = mix(glass, vec3(1.0), clamp(slabRim*bevelCatch*0.22, 0.0, 0.30))
	}

	if TopRefl > 0.001 {
		topArc := (1.0 - smoothstep(-0.96, 0.14, ny)) * (1.0 - abs(nx)*0.18)
		domeShoulder := smoothstep(-0.96, -0.48, ny) * (1.0 - smoothstep(-0.48, 0.16, ny))
		if IsDark > 0.5 {
			glass += vec3(0.95, 0.97, 1.0) * (topArc*0.24 + domeShoulder*0.16) * TopRefl
		} else {
			glass = mix(glass, vec3(1.0), clamp((topArc*0.54+domeShoulder*0.24)*TopRefl, 0.0, 0.44))
		}
	}

	up, right, left, down := clamp(-dir.y, 0.0, 1.0), clamp(dir.x, 0.0, 1.0), clamp(-dir.x, 0.0, 1.0), clamp(dir.y, 0.0, 1.0)
	if InnerStrength > 0.001 {
		innerBand := smoothstep(bevel*-0.20, bevel*-0.024, dist)
		innerWeight := up*0.48 + left*0.45 + right*0.32 + down*0.28
		if IsDark > 0.5 {
			innerWeight = up*0.80 + left*0.55 + right*0.30 + down*0.20
		}
		glass *= dim1(1.0 - innerBand*innerWeight*InnerStrength*1.35)
		glass *= dim1(1.0 - smoothstep(bevel*-0.73, bevel*-0.13, dist)*left*InnerStrength*1.05)
		ringU := (dist + bevel*0.45) / max(bevel*0.26, 1.0)
		glass *= dim1(1.0 - exp(-ringU*ringU)*(right*0.65+up*0.30+left*0.30+down*0.25)*InnerStrength*0.95)
	}

	if RimStrength > 0.001 {
		fresnel := pow(clamp(1.0-normal.z, 0.0, 1.0), 3.6)
		rimW := max(devPxU*1.02, 0.85)
		rimLine := 1.0 - smoothstep(0.0, rimW*1.52, abs(dist+rimW*1.15))
		fall := exp(-(ly / 30.0) * (ly / 30.0))
		cornerCurv := pow(clamp(abs(dir.x)*abs(dir.y)*2.0, 0.0, 1.0), 0.72)
		tlSpec := pow(max(dot(dir, normalize(vec2(-0.70, -0.71))), 0.0), 2.6) * (0.10 + 0.72*cornerCurv)
		brSpec := pow(max(dot(dir, normalize(vec2(0.70, 0.71))), 0.0), 2.9) * (0.07 + 0.60*cornerCurv)
		studio := 0.04 + right*right*fall*0.66 + left*left*fall*0.52 + down*down*0.12 + tlSpec*0.82 + brSpec*0.58 + smoothstep(0.46, 0.96, abs(nx))*0.12
		cursorSpot := 0.0
		if LightMix > 0.001 {
			cDist := length(localDip-LightPos) / clamp(min(sz.x, sz.y)*1.75, 52.0, 120.0)
			cursorSpot = exp(-cDist*cDist*1.6) * LightMix * 0.42
		}
		rimCol, rimScale, fresnelAmt := vec3(1.0), RimStrength, 0.14
		if IsDark > 0.5 {
			rimCol, rimScale, fresnelAmt = vec3(0.95, 0.975, 1.0), RimStrength*0.68, 0.11
		}
		glass += rimCol * (rimLine*(studio+cursorSpot)*rimScale*0.20 + fresnel*(0.32+right*0.30+cornerCurv*0.34)*fresnelAmt)
	}

	if Caustic > 0.001 {
		causticTint := vec3(1.0)
		if IsDark > 0.5 {
			causticTint = vec3(0.92, 0.95, 1.0)
		}
		glass += causticTint * smoothstep(0.64, 0.98, depth) * down * Caustic
	}

	glass = applyPressGlow(glass, sz, localDip, PressPos, PressAmt, PressSpread, IsDark, 1.55, 0.26, 0.15, 0.55)
	glass = applyDirBorder(glass, dir, dist, BorderWidth/unit, aa, devPxU, BorderAlpha, IsDark, 1.0, 0.055)
	glass = clamp(glass, vec3(0.0), vec3(1.0))
	return vec4(glass*mask, mask)
}
`)

// zeroBackdropGlassShader renders tinted CTAs & nested pills inline (zero D3D11 backdrop copy/blur).
var zeroBackdropGlassShader = shader.MustCompile(`package main

var Radius float
var IsDark float
var BaseAlpha float
var RimStrength float
var InnerStrength float
var TopRefl float
var Caustic float
var BorderAlpha float
var BorderWidth float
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

	refH := clamp(min(sz.x, sz.y), 24.0, 72.0)
	unit := refH / 120.0
	local := localDip / unit
	halfU := hb / unit
	rU := max(0.0, min(Radius/unit, min(halfU.x, halfU.y)-0.5))

	dist := roundRect(local, halfU, rU)
	devPxU := 1.0 / (unit * pixelScale())
	aa := max(devPxU, 0.5)
	mask := 1.0 - smoothstep(-aa, aa, dist)
	if mask <= 0.001 {
		return vec4(0.0)
	}

	bevel := 50.4
	if rU < halfU.y*0.85 {
		bevel = min(bevel, max(12.0, rU*1.2))
	}
	eps := 1.25
	dir := normalize(vec2(
		roundRect(local+vec2(eps, 0.0), halfU, rU)-dist,
		roundRect(local+vec2(0.0, eps), halfU, rU)-dist,
	) + vec2(1e-5, 1e-5))

	invBevel := 1.0 / max(bevel, 1.0)
	u := clamp(-dist*invBevel, 0.0, 1.0)
	omt := 1.0 - pow(u, 1.0/1.4)
	h := sqrt(max(0.0, 1.0-omt*omt))
	depth := clamp(1.0-h, 0.0, 1.0)
	dhdd := 0.0
	if u > 0.0002 && u < 0.999 {
		dhdd = -(omt / max(h, 0.08)) * (1.0 / 1.4) * pow(u, (1.0/1.4)-1.0) * invBevel
	}
	normal := normalize(vec3(-dir.x*dhdd*42.0, -dir.y*dhdd*42.0, 1.0))

	edge := 1.0 - smoothstep(0.0, bevel*0.35, -dist)
	nx, ny, ly := local.x/max(halfU.x, 1.0), local.y/max(halfU.y, 1.0), local.y
	alpha := BaseAlpha * (1.0 - edge*0.12)

	tintChroma := max(max(TintColor.r, TintColor.g), TintColor.b) - min(min(TintColor.r, TintColor.g), TintColor.b)
	tintLuma := dot(TintColor.rgb, vec3(0.2126, 0.7152, 0.0722))
	isTintedCTA := tintChroma > 0.18
	isCeramicCTA := !isTintedCTA && tintLuma > 0.78 && BorderAlpha < 0.01
	isObsidianCTA := !isTintedCTA && tintLuma < 0.20 && BorderAlpha < 0.01

	vGrad := clamp(0.5+0.5*ny, 0.0, 1.0)
	var glass vec3
	if isTintedCTA {
		glass = mix(mix(TintColor.rgb, vec3(1.0), 0.12), TintColor.rgb*0.86, vGrad)
	} else if isCeramicCTA {
		glass = mix(min(TintColor.rgb+vec3(0.045, 0.045, 0.040), vec3(1.0)), TintColor.rgb*0.935, vGrad)
	} else if isObsidianCTA {
		glass = mix(TintColor.rgb+vec3(0.075, 0.075, 0.082), TintColor.rgb*0.76, vGrad)
	} else if IsDark > 0.5 {
		glass = mix(TintColor.rgb+vec3(0.036, 0.040, 0.048), TintColor.rgb*0.78, vGrad)
	} else {
		glass = mix(min(TintColor.rgb+vec3(0.025), vec3(1.0)), TintColor.rgb*0.955, vGrad)
	}

	if TopRefl > 0.001 {
		topArc := (1.0 - smoothstep(-0.94, 0.10, ny)) * (1.0 - abs(nx)*0.20)
		domeShoulder := smoothstep(-0.94, -0.45, ny) * (1.0 - smoothstep(-0.45, 0.14, ny))
		if isCeramicCTA {
			glass = mix(glass, vec3(1.0), clamp(topArc*TopRefl*0.55, 0.0, 0.26))
		} else if isObsidianCTA {
			glass += vec3(0.95, 0.97, 1.0) * (topArc*0.18 + domeShoulder*0.10) * TopRefl
		} else if isTintedCTA {
			glass = mix(glass, vec3(1.0), clamp((topArc*0.32+domeShoulder*0.14)*TopRefl, 0.0, 0.18))
		} else if IsDark > 0.5 {
			glass += vec3(0.94, 0.97, 1.0) * (topArc*0.24 + domeShoulder*0.16) * TopRefl
		} else {
			glass = mix(glass, vec3(1.0), clamp((topArc*0.50+domeShoulder*0.22)*TopRefl, 0.0, 0.34))
		}
	}

	up, right, left, down := clamp(-dir.y, 0.0, 1.0), clamp(dir.x, 0.0, 1.0), clamp(-dir.x, 0.0, 1.0), clamp(dir.y, 0.0, 1.0)
	if InnerStrength > 0.001 {
		innerBand := smoothstep(bevel*-0.19, bevel*-0.024, dist)
		glass *= dim1(1.0 - innerBand*(up*0.35+left*0.42+right*0.28+down*0.24)*InnerStrength*0.95)
		glass *= dim1(1.0 - smoothstep(bevel*-0.73, bevel*-0.13, dist)*left*InnerStrength*0.72)
	}

	if RimStrength > 0.001 {
		fresnel := pow(clamp(1.0-normal.z, 0.0, 1.0), 3.6)
		rimW := max(devPxU*0.98, 0.82)
		rimLine := 1.0 - smoothstep(0.0, rimW*1.38, abs(dist+rimW*1.20))
		fall := exp(-(ly / 32.0) * (ly / 32.0))
		cornerCurv := pow(clamp(abs(dir.x)*abs(dir.y)*2.0, 0.0, 1.0), 0.72)
		tlSpec := pow(max(dot(dir, normalize(vec2(-0.70, -0.71))), 0.0), 2.6) * (0.10 + 0.68*cornerCurv)
		brSpec := pow(max(dot(dir, normalize(vec2(0.70, 0.71))), 0.0), 2.9) * (0.07 + 0.56*cornerCurv)
		studio := 0.04 + right*right*fall*0.64 + down*down*0.14 + left*left*fall*0.50 + tlSpec*0.76 + brSpec*0.54
		if isTintedCTA {
			studio += up * up * 0.24 * (1.0 - abs(nx)*0.30)
		}
		cursorSpot := 0.0
		if LightMix > 0.001 {
			cDist := length(localDip-LightPos) / clamp(min(sz.x, sz.y)*1.75, 52.0, 120.0)
			cursorSpot = exp(-cDist*cDist*1.6) * LightMix * 0.38
		}
		rimScale := RimStrength
		if IsDark > 0.5 && !isTintedCTA && !isObsidianCTA && !isCeramicCTA {
			rimScale = RimStrength * 0.82
		}
		if isObsidianCTA {
			rimScale = RimStrength * 0.56
		}
		if isCeramicCTA || (isTintedCTA && tintLuma > 0.48) {
			outerHair := smoothstep(-devPxU*1.0-aa, -devPxU*0.12, dist)
			glass = mix(glass, vec3(0.04, 0.09, 0.07), outerHair*0.15)
		}
		rimAdd := rimLine*(studio+cursorSpot)*rimScale + fresnel*(0.06+right*0.05+cornerCurv*0.07)
		rimTint := vec3(1.0)
		if IsDark > 0.5 && !isCeramicCTA {
			rimTint = vec3(0.95, 0.97, 1.0)
		}
		glass += rimTint * rimAdd
		alpha = clamp(alpha+rimAdd*0.48, 0.0, 1.0)
	}

	if Caustic > 0.001 {
		causticCol := vec3(1.0)
		if isTintedCTA {
			causticCol = mix(TintColor.rgb, vec3(1.0), 0.45)
		} else if IsDark > 0.5 {
			causticCol = vec3(0.90, 0.94, 1.0)
		}
		glass += causticCol * smoothstep(0.64, 0.98, depth) * down * Caustic
	}

	glass = applyPressGlow(glass, sz, localDip, PressPos, PressAmt, PressSpread, IsDark, 1.55, 0.26, 0.14, 0.55)
	if BorderAlpha > 0.001 && BorderWidth > 0.0 {
		bwU := BorderWidth / unit
		bLine := smoothstep(-bwU-aa, -bwU+aa, dist)
		glass = applyDirBorder(glass, dir, dist, bwU, aa, devPxU, BorderAlpha, IsDark, 1.0, 0.06)
		alpha = clamp(alpha+bLine*BorderAlpha*0.42, 0.0, 1.0)
	}

	glass = clamp(glass, vec3(0.0), vec3(1.0))
	a := clamp(alpha, 0.0, 1.0) * mask
	return vec4(glass*a, a)
}
`)

var (
	uZRadius        = zeroBackdropGlassShader.Uniform("Radius")
	uZIsDark        = zeroBackdropGlassShader.Uniform("IsDark")
	uZBaseAlpha     = zeroBackdropGlassShader.Uniform("BaseAlpha")
	uZRimStrength   = zeroBackdropGlassShader.Uniform("RimStrength")
	uZInnerStrength = zeroBackdropGlassShader.Uniform("InnerStrength")
	uZTopRefl       = zeroBackdropGlassShader.Uniform("TopRefl")
	uZCaustic       = zeroBackdropGlassShader.Uniform("Caustic")
	uZBorderAlpha   = zeroBackdropGlassShader.Uniform("BorderAlpha")
	uZBorderWidth   = zeroBackdropGlassShader.Uniform("BorderWidth")
	uZTintColor     = zeroBackdropGlassShader.Uniform("TintColor")
	uZLightPos      = zeroBackdropGlassShader.Uniform("LightPos")
	uZLightMix      = zeroBackdropGlassShader.Uniform("LightMix")
	uZPressPos      = zeroBackdropGlassShader.Uniform("PressPos")
	uZPressAmt      = zeroBackdropGlassShader.Uniform("PressAmt")
	uZPressSpread   = zeroBackdropGlassShader.Uniform("PressSpread")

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
	uContrast      = liquidGlassShader.Uniform("Contrast")
	uKeep          = liquidGlassShader.Uniform("Keep")
	uRimStrength   = liquidGlassShader.Uniform("RimStrength")
	uInnerStrength = liquidGlassShader.Uniform("InnerStrength")
	uTopRefl       = liquidGlassShader.Uniform("TopRefl")
	uCaustic       = liquidGlassShader.Uniform("Caustic")
	uBorderAlpha   = liquidGlassShader.Uniform("BorderAlpha")
	uBorderWidth   = liquidGlassShader.Uniform("BorderWidth")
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
	return Surface{Kind: KindLight, Preset: PresetLens, Density: 0.35, Keep: 1.0, Blur: 3.6, Shadow: true, CursorLite: true}
}

func Dark() Surface {
	return Surface{Kind: KindDark, Preset: PresetLens, Density: 0.35, Keep: 1.0, Blur: 3.6, Shadow: true, CursorLite: true}
}

func Card(kind Kind) Surface {
	return Surface{Kind: kind, Preset: PresetCard, Density: 0.35, Keep: 1.0, Blur: 22.0, Shadow: true}
}

func FromAdaptation(a Adaptation) Surface {
	s := Surface{
		Kind:       a.Kind,
		Preset:     PresetLens,
		Density:    a.Density,
		Keep:       a.Keep,
		Floor:      a.Floor,
		Blur:       3.6 + 3.6*clamp32(a.Density, 0, 1),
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

func (Surface) NativeGlass() (ui.NativeGlassSpec, bool)            { return ui.NativeGlassSpec{}, false }
func (interactiveSurface) NativeGlass() (ui.NativeGlassSpec, bool) { return ui.NativeGlassSpec{}, false }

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
	var zIsDark, zAlpha, zRim, zInner, zTopRefl, zCaustic, zBorderA, zBorderW float32

	if s.Preset == PresetTinted {
		zTint = s.Tint
		if zTint.A == 0 {
			zTint = ui.Hex("#2667F5")
		}
		zIsDark, zAlpha, zRim, zInner, zTopRefl, zCaustic = 1.0, 0.94, 0.56, 0.075, 0.34, 0.13
	} else if s.Kind == KindDark {
		zIsDark, zTint = 1.0, ui.Hex("#1E1E22")
		zAlpha, zRim, zInner, zTopRefl, zCaustic, zBorderA, zBorderW = 0.84, 0.46, 0.045, 0.20, 0.05, 0.22, 0.85
	} else {
		zIsDark, zTint = 0.0, ui.Hex("#FFFFFF")
		zAlpha, zRim, zInner, zTopRefl, zCaustic, zBorderA, zBorderW = 0.84, 0.64, 0.03, 0.28, 0.04, 0.72, 0.85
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
				p.Shadow(box, rad, 0, 8, 24, 0, ui.RGBA(0, 0, 0, 0.44))
				p.Shadow(box, rad, 0, 1, 5, 0, ui.RGBA(255, 255, 255, 0.14))
			case luma < 0.22:
				p.Shadow(box, rad, 0, 8, 22, 0, ui.RGBA(0, 0, 0, 0.22))
				p.Shadow(box, rad, 0, 2, 5, 0, ui.RGBA(0, 0, 0, 0.14))
			default:
				p.Shadow(box, rad, 0, 4, 14, 0, zTint.Alpha(0.22))
				p.Shadow(box, rad, 0, 1, 4, 0, ui.RGBA(0, 0, 0, 0.18))
			}
		} else if s.Kind == KindDark {
			p.Shadow(box, rad, 0, 14, 34, 0, ui.RGBA(0, 0, 0, 0.52))
			p.Shadow(box, rad, 0, 3, 9, 0, ui.RGBA(0, 0, 0, 0.30))
		} else {
			p.Shadow(box, rad, 0, 6, 18, 0, ui.RGBA(0, 0, 0, 0.10))
			p.Shadow(box, rad, 0, 1, 4, 0, ui.RGBA(0, 0, 0, 0.06))
		}
	}

	zv := zeroBackdropValuesPool.Get().(*shader.Values)
	defer zeroBackdropValuesPool.Put(zv)
	zv.Float(uZRadius, rad)
	zv.Float(uZIsDark, zIsDark)
	zv.Float(uZBaseAlpha, zAlpha)
	zv.Float(uZRimStrength, zRim)
	zv.Float(uZInnerStrength, zInner)
	zv.Float(uZTopRefl, zTopRefl)
	zv.Float(uZCaustic, zCaustic)
	zv.Float(uZBorderAlpha, zBorderA)
	zv.Float(uZBorderWidth, zBorderW)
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
		saturation, rimStrength, innerStr, topRefl, caustic           float32
		borderAlpha, borderW, blur                                    float32
	)
	brightness, contrast := float32(1.0), float32(1.0)
	keep := s.Keep
	if keep <= 0 {
		keep = 1.0
	}
	tintRGB := ui.Hex("#FFFFFF")
	if s.Kind == KindDark {
		isDark = 1.0
		tintRGB = ui.Hex("#1E1E22")
		if s.Preset == PresetCard {
			tintRGB = ui.Hex("#171921")
		}
	}

	switch s.Preset {
	case PresetTinted:
		borderAlpha = 0.0
		borderW = 0.0
	case PresetCard:
		mode = 1.0
		if s.Kind == KindDark {
			frost, borderAlpha, innerStr, topRefl, rimStrength, saturation = 0.44, 0.34, 0.045, 0.32, 0.28, 1.46
		} else {
			frost, borderAlpha, innerStr, topRefl, rimStrength, saturation = 0.48, 0.86, 0.022, 0.38, 0.28, 1.54
		}
		refract, bendCurve, edgeBand, dispersion, caustic, borderW = 26.0, 4.2, 0.34, 0.16, 0.065, 1.0
		blur = s.Blur
		if blur <= 0 {
			blur = 22.0
		}
	default:
		mode = 0.0
		density := clamp32(s.Density, 0.0, 1.0)
		if s.Kind == KindDark {
			frost = clamp32(max(s.Floor, 0.16+(0.38-0.16)*density), 0.16, 0.92)
			saturation, brightness = 1.60, 0.80
		} else {
			frost = clamp32(max(s.Floor, 0.06+(0.22-0.06)*density), 0.06, 0.92)
			saturation, brightness = 1.80, 1.06
		}
		refract, bendCurve, edgeBand, dispersion = 1.10, 2.60, 40.0, 0.15
		rimStrength, innerStr = 1.0, 1.0
		borderAlpha = 0.0
		borderW = 0.0
		blur = s.Blur
		if blur <= 0 {
			blur = 2.0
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
	vals.Float(uContrast, contrast)
	vals.Float(uKeep, keep)
	vals.Float(uRimStrength, rimStrength)
	vals.Float(uInnerStrength, innerStr)
	vals.Float(uTopRefl, topRefl)
	vals.Float(uCaustic, caustic)
	vals.Float(uBorderAlpha, borderAlpha)
	vals.Float(uBorderWidth, borderW)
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
			p.Shadow(box, rad, 0, 26, 62, 0, ui.RGBA(0, 0, 0, 0.56))
			p.Shadow(box, rad, 0, 6, 18, 0, ui.RGBA(0, 0, 0, 0.32))
		} else {
			p.Shadow(box, rad, 0, 22, 52, 0, ui.RGBA(12, 16, 28, 0.14))
			p.Shadow(box, rad, 0, 4, 14, 0, ui.RGBA(12, 16, 28, 0.07))
		}
		return
	}
	if kind == KindDark {
		p.Shadow(box, rad, 0, 10, 26, 0, ui.RGBA(0, 0, 0, 0.28))
		p.Shadow(box, rad, 0, 4, 14, 0, ui.RGBA(0, 0, 0, 0.22))
		p.Shadow(box, rad, 0, 0, 0, 0.5, ui.RGBA(0, 0, 0, 0.28))
		return
	}
	p.Shadow(box, rad, 0, 10, 26, 0, ui.RGBA(0, 0, 0, 0.055))
	p.Shadow(box, rad, 0, 4, 16, 0, ui.RGBA(0, 0, 0, 0.10))
	p.Shadow(box, rad, 0, 0, 0, 0.5, ui.RGBA(0, 0, 0, 0.12))
}

func clamp32(v, lo, hi float32) float32 { return min(hi, max(lo, v)) }
