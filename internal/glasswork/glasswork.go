package glasswork

import (
	"fmt"
	"sync"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/shader"
)

// Physical Liquid Glass GPU backdrop shader synthesized directly from
// bilalgursen/liquid-glass (engine.ts + glass-card.tsx + glass-layer.tsx)
// and kubai087/glasswork (adapt.js legibility):
//   - Curved optical dome bevel height field: h = sqrt(1 - (1 - t)^2), t = (-d/bevel)^(1/1.4)
//   - 3D surface normal from height gradient + grazing-angle Fresnel (pow(1 - n.z, 6))
//   - Dual optical modes:
//       * Lens / Pill (Mode=0): curved meniscus refraction + chromatic split + studio rim light
//         + neighbor rim mirroring + 3-band gamma-correct inner meniscus shading + warm bottom caustic
//       * Card / Drawer (Mode=1): radial center-pulling edge refraction + frosted glass + crisp rim border
//       * Tinted Prominent Glass (Mode=2): vivid accent glass with edgeClear thinning + full 3D dome optics
//   - Interactive internal press glow (L^(1/(1+glow)) + soft white press light) + cursor-leaning rim light
var liquidGlassShader = shader.MustCompile(`package main

var Radius float
var Mode float          // 0 = clear lens/pill, 1 = frosted card/drawer, 2 = tinted prominent glass
var IsDark float        // 0 = light glass, 1 = dark glass
var Frost float         // tint cover amount (0..1)
var Refract float       // refraction displacement in design units
var BendCurve float     // bend falloff exponent (1.6 lens, 9.75 card)
var EdgeBand float      // bend reach fraction of bevel (0.35 default)
var Dispersion float    // chromatic split amount
var Saturation float    // vibrancy boost
var RimStrength float   // rim light intensity (0.55)
var InnerStrength float // 3-band meniscus inner shading (0.10)
var TopRefl float       // top optical reflection (0.30)
var Caustic float       // warm bottom caustic (0.08)
var MirrorAmt float     // rim mirroring of surrounding colors (0..1)
var BorderAlpha float   // crisp inset border line opacity
var BorderWidth float   // border line width in DIPs
var TintColor vec4      // tint or prominent accent color
var LightPos vec2       // spring-smoothed cursor position in local DIPs from center
var LightMix float      // 0..1 smooth hover presence for localized cursor rim glint
var PressPos vec2       // press position in local DIPs from center
var PressAmt float      // 0..1 interactive internal press glow
var PressSpread float   // 0..1 spreading halo radius as press glow blooms & fades

func roundRect(p vec2, b vec2, r float) float {
	q := abs(p) - b + vec2(r, r)
	return length(max(q, vec2(0.0, 0.0))) + min(max(q.x, q.y), 0.0) - r
}

func dim1(k float) float {
	return pow(clamp(k, 0.0, 1.0), 1.0/2.2)
}

func dim3(k vec3) vec3 {
	return pow(clamp(k, vec3(0.0), vec3(1.0)), vec3(1.0/2.2))
}

func glassGrain(p vec2) float {
	p3 := fract(vec3(p.x, p.y, p.x) * 0.1031)
	p3 += dot(p3, p3.yzx+33.33)
	return fract((p3.x+p3.y)*p3.z) - 0.5
}

func Fragment(dst vec4, pos vec2) vec4 {
	sz := rectSize()
	hb := sz * 0.5
	localDip := pos - hb

	// Map to bilalgursen/liquid-glass 120-unit optical design space (anchored on short side,
	// capped so tall drawers/panels keep refined bezel proportions rather than giant domes).
	refH := clamp(min(sz.x, sz.y), 24.0, 72.0)
	unit := refH / 120.0
	local := localDip / unit
	halfU := hb / unit
	rU := min(Radius/unit, min(halfU.x, halfU.y)-0.5)
	if rU < 0.0 {
		rU = 0.0
	}

	dist := roundRect(local, halfU, rU)
	aa := max(1.0/(unit*pixelScale()), 0.5)
	mask := 1.0 - smoothstep(-aa, aa, dist)
	if mask <= 0.001 {
		return vec4(0.0)
	}

	// Bevel width in design units: 42% of 120 = 50.4 for pills, bounded by corner radius for cards.
	bevel := 50.4
	if rU < halfU.y*0.85 {
		bevel = min(bevel, max(12.0, rU*1.2))
	}

	// Analytical curved dome height field & 3D surface normal via chain rule:
	// h(d) = sqrt(1 - (1 - t)^2), t = (-d/bevel)^(1/1.4).
	// Reusing dist and SDF gradient dir cuts 3 full roundRect evaluations per pixel!
	eps := 1.25
	gx := roundRect(local+vec2(eps, 0.0), halfU, rU) - dist
	gy := roundRect(local+vec2(0.0, eps), halfU, rU) - dist
	dir := normalize(vec2(gx, gy) + vec2(1e-5, 1e-5))

	invBevel := 1.0 / max(bevel, 1.0)
	u := clamp(-dist*invBevel, 0.0, 1.0)
	t := pow(u, 1.0/1.4)
	omt := 1.0 - t
	h := sqrt(max(0.0, 1.0-omt*omt))
	depth := clamp(1.0-h, 0.0, 1.0)

	// dh/dd = -(omt / max(h, 0.08)) * (1/1.4) * pow(max(u, 1e-4), 1/1.4 - 1) * invBevel
	dhdd := 0.0
	if u > 0.0002 && u < 0.999 {
		dtdU := (1.0 / 1.4) * pow(u, (1.0/1.4)-1.0)
		dhdd = -(omt / max(h, 0.08)) * dtdU * invBevel
	}
	normal := normalize(vec3(-dir.x*dhdd*42.0, -dir.y*dhdd*42.0, 1.0))

	edge := 1.0 - smoothstep(0.0, bevel*EdgeBand, -dist)
	ny := local.y / max(halfU.y, 1.0)
	nx := local.x / max(halfU.x, 1.0)
	ly := local.y

	var glass vec3
	if Mode > 1.5 {
		// Mode 2: Tinted prominent glass (GlassButton material="tinted"):
		// Vivid accent color in the center, thinning slightly toward the curved meniscus rim.
		bg := backdropSample(pos - dir*Refract*pow(edge, BendCurve)*unit*0.45).rgb
		glass = mix(bg, TintColor.rgb, 1.0-edge*0.22)
	} else if Mode > 0.5 {
		// Mode 1: Frosted Card / Drawer (glass-card.tsx):
		// Radial center-pulling edge bend fading as (1 - |d|/(bendDepth * minHalf))^bendCurve.
		minHalf := min(halfU.x, halfU.y)
		ratio := clamp(1.0-abs(dist)/max(minHalf*1.35, 1.0), 0.0, 1.0)
		kRad := pow(ratio, BendCurve) * smoothstep(1.5/unit, -0.5/unit, dist)
		radDir := -local / max(length(local), 0.001)
		bendDip := radDir * kRad * (min(sz.x, sz.y) * 0.14)
		glass = backdropSample(pos + bendDip).rgb
		if Saturation != 1.0 {
			luma := dot(glass, vec3(0.2126, 0.7152, 0.0722))
			glass = max(mix(vec3(luma), glass, Saturation), vec3(0.0))
		}
		// Layered architectural smoked-glass body: subtle top-to-bottom density gradient
		// gives dark frosted slabs physical weight & figure-ground presence over obsidian walls.
		bodyTint := TintColor.rgb
		if IsDark > 0.5 {
			vF := clamp(0.5+0.5*ny, 0.0, 1.0)
			bodyTint = mix(TintColor.rgb+vec3(0.022, 0.022, 0.025), TintColor.rgb*0.86, vF)
		}
		glass = mix(glass, bodyTint, Frost)
		if IsDark > 0.5 {
			// Tactile satin micro-etched dark frosted glass grain (breaks flat digital feel)
			glass += vec3(glassGrain(pos) * (2.6 / 255.0))
			// Soft 4px internal light-catching bevel thickness just inside the frosted slab rim
			devPxC := 1.0 / (unit * pixelScale())
			slabRim := exp(-pow((dist+devPxC*3.5)/max(devPxC*3.0, 1.8), 2.0)) * smoothstep(0.0, devPxC*1.2, -dist)
			glass += vec3(0.048, 0.048, 0.052) * slabRim * (0.60 + clamp(-dir.y, 0.0, 1.0)*0.65)
		}
	} else {
		// Mode 0: Clear Optical Lens / Floating Toolbar Pill (bilalgursen GlassLayer clear):
		// Slight center magnification + curved meniscus inward refraction + subtle chromatic split.
		bendDip := -dir * (Refract * pow(edge, BendCurve) * unit)
		split := Dispersion * 0.35
		if split > 0.001 && edge > 0.01 {
			cR := backdropSample(pos + bendDip*(1.0+split)).r
			cG := backdropSample(pos + bendDip).g
			cB := backdropSample(pos + bendDip*(1.0-split)).b
			glass = vec3(cR, cG, cB)
		} else {
			glass = backdropSample(pos + bendDip).rgb
		}
		if Saturation != 1.0 {
			luma := dot(glass, vec3(0.2126, 0.7152, 0.0722))
			glass = max(mix(vec3(luma), glass, Saturation), vec3(0.0))
		}
	}

	// Architectural cut-crystal upper reflection: razor-restrained neutral studio sheen
	// along the upper bevel shoulder (never cloudy or plastic).
	if TopRefl > 0.001 {
		topArc := (1.0 - smoothstep(-0.94, 0.10, ny)) * (1.0 - abs(nx)*0.16)
		domeShoulder := smoothstep(-0.96, -0.45, ny) * (1.0 - smoothstep(-0.45, 0.12, ny))
		if IsDark > 0.5 {
			glass += vec3(1.0) * (topArc*0.18 + domeShoulder*0.12) * TopRefl
		} else {
			glass = mix(glass, vec3(1.0), clamp((topArc*0.48+domeShoulder*0.20)*TopRefl, 0.0, 0.38))
		}
	}

	// Clear lens veil: optically clearer right along the cut outer chamfer so refracted architectural lines pop!
	if Mode < 0.5 {
		frostHere := Frost * (1.0 - edge*0.35)
		lensTint := TintColor.rgb
		if IsDark > 0.5 {
			vL := clamp(0.5+0.5*ny, 0.0, 1.0)
			lensTint = mix(TintColor.rgb+vec3(0.020, 0.020, 0.024), TintColor.rgb*0.85, vL)
		}
		glass = mix(glass, lensTint, frostHere)
		if IsDark > 0.5 {
			glass += vec3(glassGrain(pos) * (1.4 / 255.0))
		}
	}

	// 3-band gamma-correct optical inner meniscus shading:
	// gentle cool optical depth on light glass (never muddy gray), richer sculptural depth on dark glass.
	up := clamp(-dir.y, 0.0, 1.0)
	right := clamp(dir.x, 0.0, 1.0)
	left := clamp(-dir.x, 0.0, 1.0)
	down := clamp(dir.y, 0.0, 1.0)

	if InnerStrength > 0.001 {
		innerBand := smoothstep(bevel*-0.19, bevel*-0.024, dist)
		innerWeight := up*0.55 + left*0.50 + right*0.35 + down*0.25
		if IsDark > 0.5 {
			innerWeight = up*0.95 + left*0.60 + right*0.32 + down*0.18
		}
		glass *= dim1(1.0 - innerBand*innerWeight*InnerStrength*1.55)

		deepBand := smoothstep(bevel*-0.73, bevel*-0.13, dist)
		glass *= dim1(1.0 - deepBand*left*InnerStrength*1.25)

		ringU := (dist + bevel*0.45) / max(bevel*0.26, 1.0)
		ring := exp(-ringU * ringU)
		glass *= dim1(1.0 - ring*(right*0.75+up*0.35+left*0.35+down*0.25)*InnerStrength*1.10)
	}

	// Precision ground-crystal chamfer rim + sharp 3D Fresnel + diagonal bevel glints + color mirroring.
	if RimStrength > 0.001 {
		fresnel := pow(clamp(1.0-normal.z, 0.0, 1.0), 4.6)
		devPxU := 1.0 / (unit * pixelScale())
		rimW := max(devPxU*0.92, 0.80)
		// Crisp knife-edge 1px specular chamfer cut
		rimLine := 1.0 - smoothstep(0.0, rimW*1.22, abs(dist+rimW*1.25))
		// Tight inner total-internal-reflection shadow groove (gives hard machined crystal thickness!)
		tirGroove := exp(-pow((dist+rimW*3.2)/max(rimW*1.5, 1.1), 2.0)) * smoothstep(0.0, rimW*1.2, -dist)

		// Hard-edged diagonal architectural specular arcs peaking tightly on curved corners & pill endcaps:
		fall := exp(-(ly / 28.0) * (ly / 28.0))
		cornerCurv := pow(clamp(abs(dir.x)*abs(dir.y)*2.0, 0.0, 1.0), 0.85)
		tlSpec := pow(max(dot(dir, normalize(vec2(-0.72, -0.69))), 0.0), 2.6) * (0.24 + 0.90*cornerCurv)
		brSpec := pow(max(dot(dir, normalize(vec2(0.72, 0.69))), 0.0), 3.0) * (0.18 + 0.80*cornerCurv)
		endBias := smoothstep(0.45, 0.96, abs(nx))
		studio := right*right*fall*0.80 + left*left*fall*0.58 + down*down*0.14 + tlSpec*1.05 + brSpec*0.68 + endBias*0.12

		cursorSpot := 0.0
		if LightMix > 0.001 {
			cReach := clamp(min(sz.x, sz.y)*1.75, 52.0, 120.0)
			cDist := length(localDip-LightPos) / cReach
			cursorSpot = exp(-cDist*cDist*1.6) * LightMix * 0.36
		}
		rimDir := studio + cursorSpot
		front := right
		back := left

		rimCol := vec3(1.0)
		mirrorDepth := min(halfU.x, halfU.y) * 0.56
		if MirrorAmt > 0.01 && Mode < 0.5 && -dist < mirrorDepth {
			into := clamp(-dist/max(mirrorDepth, 1.0), 0.0, 1.0)
			reachDip := clamp(sz.y*0.48, 18.0, 54.0)
			lookDip := reachDip * (1.0 - into)
			rimAtDip := pos - dir*(dist*unit)
			seen1 := backdropSample(rimAtDip + dir*(lookDip*0.45)).rgb
			seen2 := backdropSample(rimAtDip + dir*(lookDip*0.85)).rgb
			seen := seen1*0.55 + seen2*0.45

			seenMax := max(max(seen.r, seen.g), seen.b)
			bounce := mix(vec3(1.0), seen/max(seenMax, 0.001), smoothstep(0.10, 0.55, seenMax))
			rimCol = mix(vec3(1.0), bounce, down*0.48)
			rimCol = mix(rimCol, bounce*0.72, back*0.68)

			band := pow(1.0-into, 1.55) * 0.42 * smoothstep(0.0, rimW*1.6, -dist)
			mirror := min(max(rimLine*0.65, band), 1.0) * MirrorAmt
			lumaS := dot(seen, vec3(0.2126, 0.7152, 0.0722))
			chromaS := seenMax - min(min(seen.r, seen.g), seen.b)
			if chromaS > 0.06 {
				glass = mix(glass, max(glass, seen*1.10), mirror*clamp(chromaS*1.9, 0.0, 0.68))
			} else if lumaS > 0.72 {
				glass += vec3(0.09) * mirror
			}
		}

		// Subtle crisp dark internal-reflection groove inside the bright cut edge
		if Mode < 0.5 {
			grooveAmt := 0.075
			if IsDark > 0.5 {
				grooveAmt = 0.14
			}
			glass *= 1.0 - tirGroove*grooveAmt
		}

		rimScale := RimStrength
		fresnelAmt := 0.11
		if IsDark > 0.5 {
			rimScale = RimStrength * 0.68
			fresnelAmt = 0.09
		}
		glass += rimCol * (rimLine*rimDir*rimScale + fresnel*(0.35+front*0.35+cornerCurv*0.42)*fresnelAmt)

		// Crisp optical thickness outer edge definition so clear crystal capsules separate sharply
		if Mode < 0.5 {
			outerHair := smoothstep(-devPxU*1.15-aa, -devPxU*0.10, dist) * (0.58 + down*0.42)
			if IsDark < 0.5 {
				glass = mix(glass, vec3(0.08, 0.08, 0.07), outerHair*0.16)
			} else {
				glass = mix(glass, vec3(0.0), outerHair*0.30)
			}
		}
	}

	// Subtle colorless internal caustic gathering along the bottom curved meniscus.
	if Caustic > 0.001 {
		causticTint := vec3(1.0)
		if IsDark > 0.5 {
			causticTint = vec3(0.92, 0.92, 0.94)
		}
		glass += causticTint * smoothstep(0.68, 0.98, depth) * down * Caustic
	}

	// Interactive internal press glow (starts focused at press point, spreads smoothly outward).
	if PressAmt > 0.004 {
		baseSpan := clamp(max(sz.x, sz.y)*0.90, 36.0, 180.0)
		span := baseSpan * (0.48 + 0.62*clamp(PressSpread, 0.0, 1.0))
		pd := length(localDip-PressPos) / max(span, 1.0)
		glowHere := PressAmt * 1.55 * exp(-pd*pd*2.0)
		glassL := max(dot(glass, vec3(0.2126, 0.7152, 0.0722)), 0.001)
		glass *= pow(glassL, 1.0/(1.0+glowHere)) / glassL

		whiteStrength := 0.26
		if IsDark > 0.5 {
			whiteStrength = 0.15
		}
		whiteGlow := PressAmt * whiteStrength * max(1.0-pd, 0.0)
		glass = mix(glass, vec3(1.0), clamp(whiteGlow, 0.0, 0.55))
	}

	// Directional crisp 1px optical hairline border (pure colorless white catchlight at top, softer sides/bottom).
	if BorderAlpha > 0.001 && BorderWidth > 0.0 {
		bwU := BorderWidth / unit
		bLine := smoothstep(-bwU-aa, -bwU+aa, dist)
		borderDir := 0.68 + up*0.65 - down*0.26
		glass = mix(glass, vec3(1.0), clamp(bLine*BorderAlpha*borderDir, 0.0, 0.90))
		// Razor-thin hardware outer contact seal on both Light & Dark slabs for crisp cut-glass edge contrast
		devPxU := 1.0 / (unit * pixelScale())
		outSep := smoothstep(-devPxU*0.95-aa, -devPxU*0.1, dist)
		if IsDark < 0.5 {
			glass = mix(glass, vec3(0.08, 0.08, 0.09), outSep*0.085)
		} else {
			glass = mix(glass, vec3(0.0), outSep*0.52)
		}
	}

	glass = clamp(glass, vec3(0.0), vec3(1.0))
	return vec4(glass*mask, mask)
}
`)

// zeroBackdropGlassShader renders optical Liquid Glass pills and tinted prominent CTAs
// WITHOUT calling backdropSample, so D3D11 executes them inline in the active render pass
// (zero render-target switches, zero backbuffer copies, zero Gaussian blur passes!).
// Ideal for tinted CTA buttons, nested Select triggers inside already-frosted cards, and
// 120Hz moving overlay badges.
var zeroBackdropGlassShader = shader.MustCompile(`package main

var Radius float
var IsDark float
var BaseAlpha float     // translucent body alpha (e.g. 0.92 tinted CTA, 0.62 nested pill)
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

func roundRect(p vec2, b vec2, r float) float {
	q := abs(p) - b + vec2(r, r)
	return length(max(q, vec2(0.0, 0.0))) + min(max(q.x, q.y), 0.0) - r
}

func dim1(k float) float {
	return pow(clamp(k, 0.0, 1.0), 1.0/2.2)
}

func dim3(k vec3) vec3 {
	return pow(clamp(k, vec3(0.0), vec3(1.0)), vec3(1.0/2.2))
}

func glassGrain(p vec2) float {
	p3 := fract(vec3(p.x, p.y, p.x) * 0.1031)
	p3 += dot(p3, p3.yzx+33.33)
	return fract((p3.x+p3.y)*p3.z) - 0.5
}

func Fragment(dst vec4, pos vec2) vec4 {
	sz := rectSize()
	hb := sz * 0.5
	localDip := pos - hb

	refH := clamp(min(sz.x, sz.y), 24.0, 72.0)
	unit := refH / 120.0
	local := localDip / unit
	halfU := hb / unit
	rU := min(Radius/unit, min(halfU.x, halfU.y)-0.5)
	if rU < 0.0 {
		rU = 0.0
	}

	dist := roundRect(local, halfU, rU)
	aa := max(1.0/(unit*pixelScale()), 0.5)
	mask := 1.0 - smoothstep(-aa, aa, dist)
	if mask <= 0.001 {
		return vec4(0.0)
	}

	bevel := 50.4
	if rU < halfU.y*0.85 {
		bevel = min(bevel, max(12.0, rU*1.2))
	}

	eps := 1.25
	gx := roundRect(local+vec2(eps, 0.0), halfU, rU) - dist
	gy := roundRect(local+vec2(0.0, eps), halfU, rU) - dist
	dir := normalize(vec2(gx, gy) + vec2(1e-5, 1e-5))

	invBevel := 1.0 / max(bevel, 1.0)
	u := clamp(-dist*invBevel, 0.0, 1.0)
	t := pow(u, 1.0/1.4)
	omt := 1.0 - t
	h := sqrt(max(0.0, 1.0-omt*omt))
	depth := clamp(1.0-h, 0.0, 1.0)
	dhdd := 0.0
	if u > 0.0002 && u < 0.999 {
		dtdU := (1.0 / 1.4) * pow(u, (1.0/1.4)-1.0)
		dhdd = -(omt / max(h, 0.08)) * dtdU * invBevel
	}
	normal := normalize(vec3(-dir.x*dhdd*42.0, -dir.y*dhdd*42.0, 1.0))

	edge := 1.0 - smoothstep(0.0, bevel*0.35, -dist)
	ny := local.y / max(halfU.y, 1.0)
	nx := local.x / max(halfU.x, 1.0)
	ly := local.y

	glass := TintColor.rgb
	alpha := BaseAlpha * (1.0 - edge*0.08)

	// Architectural Primary CTA & Floating Pill Optical Depth:
	// Supports 3 distinct precision finishes:
	//   1. Luminous Ceramic Ivory CTA (luma > 0.78, e.g. #F4F3EE on Dark obsidian)
	//   2. Machined Anodized Obsidian CTA (luma < 0.22 & low chroma, e.g. #151517 on Light alabaster)
	//   3. Saturated Tinted CTA (chroma > 0.18) or Neutral Dark/Light Floating Pill
	tintMax := max(max(TintColor.r, TintColor.g), TintColor.b)
	tintMin := min(min(TintColor.r, TintColor.g), TintColor.b)
	tintChroma := tintMax - tintMin
	tintLuma := dot(TintColor.rgb, vec3(0.2126, 0.7152, 0.0722))
	isTintedCTA := tintChroma > 0.18
	isCeramicCTA := !isTintedCTA && tintLuma > 0.78 && BorderAlpha < 0.01
	isObsidianCTA := !isTintedCTA && tintLuma < 0.20 && BorderAlpha < 0.01
	vGrad := clamp(0.5+0.5*ny, 0.0, 1.0)
	if isTintedCTA {
		topLift := mix(TintColor.rgb, vec3(1.0), 0.10)
		botDeep := TintColor.rgb * 0.86
		glass = mix(topLift, botDeep, vGrad)
	} else if isCeramicCTA {
		topCer := min(TintColor.rgb+vec3(0.045, 0.045, 0.040), vec3(1.0))
		botCer := TintColor.rgb * 0.935
		glass = mix(topCer, botCer, vGrad)
	} else if isObsidianCTA {
		topObs := TintColor.rgb + vec3(0.075, 0.075, 0.080)
		botObs := TintColor.rgb * 0.76
		glass = mix(topObs, botObs, vGrad)
	} else if IsDark > 0.5 {
		topCarb := TintColor.rgb + vec3(0.028, 0.028, 0.030)
		botCarb := TintColor.rgb * 0.82
		glass = mix(topCarb, botCarb, vGrad)
	} else {
		topCer := min(TintColor.rgb+vec3(0.025, 0.025, 0.022), vec3(1.0))
		botCer := TintColor.rgb * 0.96
		glass = mix(topCer, botCer, vGrad)
	}

	if TopRefl > 0.001 {
		topArc := (1.0 - smoothstep(-0.92, 0.04, ny)) * (1.0 - abs(nx)*0.22)
		if isCeramicCTA {
			glass = mix(glass, vec3(1.0), clamp(topArc*TopRefl*0.55, 0.0, 0.26))
		} else if isObsidianCTA {
			glass += vec3(1.0) * topArc * TopRefl * 0.16
		} else if isTintedCTA {
			glass = mix(glass, vec3(1.0), clamp(topArc*TopRefl*0.28, 0.0, 0.14))
		} else if IsDark > 0.5 {
			glass += vec3(1.0) * topArc * TopRefl * 0.11
		} else {
			glass = mix(glass, vec3(1.0), clamp(topArc*TopRefl*0.42, 0.0, 0.24))
		}
	}

	up := clamp(-dir.y, 0.0, 1.0)
	right := clamp(dir.x, 0.0, 1.0)
	left := clamp(-dir.x, 0.0, 1.0)
	down := clamp(dir.y, 0.0, 1.0)

	if InnerStrength > 0.001 {
		innerBand := smoothstep(bevel*-0.19, bevel*-0.024, dist)
		wInner := up*0.35 + left*0.45 + right*0.30 + down*0.25
		glass *= dim1(1.0 - innerBand*wInner*InnerStrength*1.05)
		deepBand := smoothstep(bevel*-0.73, bevel*-0.13, dist)
		glass *= dim1(1.0 - deepBand*left*InnerStrength*0.80)
	}

	if RimStrength > 0.001 {
		fresnel := pow(clamp(1.0-normal.z, 0.0, 1.0), 4.0)
		devPxU := 1.0 / (unit * pixelScale())
		rimW := max(devPxU*1.0, 0.85)
		rimLine := 1.0 - smoothstep(0.0, rimW*1.45, abs(dist+rimW*1.35))
		fall := exp(-(ly / 32.0) * (ly / 32.0))
		cornerCurv := pow(clamp(abs(dir.x)*abs(dir.y)*2.0, 0.0, 1.0), 0.75)
		tlSpec := pow(max(dot(dir, normalize(vec2(-0.72, -0.69))), 0.0), 2.2) * (0.28 + 0.82*cornerCurv)
		brSpec := pow(max(dot(dir, normalize(vec2(0.72, 0.69))), 0.0), 2.6) * (0.20 + 0.72*cornerCurv)
		studio := right*right*fall*0.85 + down*down*0.18 + left*left*fall*0.55 + tlSpec*0.90 + brSpec*0.62
		if isTintedCTA {
			studio += up * up * 0.24 * (1.0 - abs(nx)*0.30)
		}
		cursorSpot := 0.0
		if LightMix > 0.001 {
			cReach := clamp(min(sz.x, sz.y)*1.75, 52.0, 120.0)
			cDist := length(localDip-LightPos) / cReach
			cursorSpot = exp(-cDist*cDist*1.6) * LightMix * 0.34
		}
		rimScale := RimStrength
		if IsDark > 0.5 && !isTintedCTA && !isObsidianCTA && !isCeramicCTA {
			rimScale = RimStrength * 0.58
		}
		if isObsidianCTA {
			rimScale = RimStrength * 0.52
		}
		if isCeramicCTA {
			// Crisp machined dark outer rim + bright upper polish on ceramic ivory CTA
			outerHair := smoothstep(-devPxU*1.1-aa, -devPxU*0.12, dist)
			glass = mix(glass, vec3(0.08, 0.08, 0.07), outerHair*0.14)
		}
		rimAdd := rimLine*(studio+cursorSpot)*rimScale + fresnel*(0.05+right*0.05+cornerCurv*0.07)
		glass += vec3(1.0) * rimAdd
		alpha = clamp(alpha+rimAdd*0.42, 0.0, 1.0)
	}

	if Caustic > 0.001 {
		causticCol := vec3(1.0)
		if isTintedCTA {
			causticCol = mix(TintColor.rgb, vec3(1.0), 0.45)
		} else if IsDark > 0.5 {
			causticCol = vec3(0.92, 0.92, 0.94)
		}
		glass += causticCol * smoothstep(0.68, 0.98, depth) * down * Caustic
	}

	if PressAmt > 0.004 {
		baseSpan := clamp(max(sz.x, sz.y)*0.90, 36.0, 180.0)
		span := baseSpan * (0.48 + 0.62*clamp(PressSpread, 0.0, 1.0))
		pd := length(localDip-PressPos) / max(span, 1.0)
		glowHere := PressAmt * 1.55 * exp(-pd*pd*2.0)
		glassL := max(dot(glass, vec3(0.2126, 0.7152, 0.0722)), 0.001)
		glass *= pow(glassL, 1.0/(1.0+glowHere)) / glassL
		whiteStrength := 0.26
		if IsDark > 0.5 {
			whiteStrength = 0.14
		}
		whiteGlow := PressAmt * whiteStrength * max(1.0-pd, 0.0)
		glass = mix(glass, vec3(1.0), clamp(whiteGlow, 0.0, 0.55))
	}

	if BorderAlpha > 0.001 && BorderWidth > 0.0 {
		bwU := BorderWidth / unit
		bLine := smoothstep(-bwU-aa, -bwU+aa, dist)
		borderDir := 0.62 + up*0.72 - down*0.28
		glass = mix(glass, vec3(1.0), clamp(bLine*BorderAlpha*borderDir, 0.0, 0.88))
		// Razor-thin neutral outer seal on both light & dark floating pills for crisp hardware edge separation
		devPxU := 1.0 / (unit * pixelScale())
		outSep := smoothstep(-devPxU*0.95-aa, -devPxU*0.1, dist)
		if IsDark > 0.5 {
			glass = mix(glass, vec3(0.0), outSep*0.35)
		} else {
			glass = mix(glass, vec3(0.08, 0.08, 0.09), outSep*0.095)
		}
		alpha = clamp(alpha+bLine*BorderAlpha*0.35, 0.0, 1.0)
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

	zeroBackdropValuesPool = sync.Pool{
		New: func() any { return zeroBackdropGlassShader.NewValues() },
	}
)

var (
	uRadius        = liquidGlassShader.Uniform("Radius")
	uMode          = liquidGlassShader.Uniform("Mode")
	uIsDark        = liquidGlassShader.Uniform("IsDark")
	uFrost         = liquidGlassShader.Uniform("Frost")
	uRefract       = liquidGlassShader.Uniform("Refract")
	uBendCurve     = liquidGlassShader.Uniform("BendCurve")
	uEdgeBand      = liquidGlassShader.Uniform("EdgeBand")
	uDispersion    = liquidGlassShader.Uniform("Dispersion")
	uSaturation    = liquidGlassShader.Uniform("Saturation")
	uRimStrength   = liquidGlassShader.Uniform("RimStrength")
	uInnerStrength = liquidGlassShader.Uniform("InnerStrength")
	uTopRefl       = liquidGlassShader.Uniform("TopRefl")
	uCaustic       = liquidGlassShader.Uniform("Caustic")
	uMirrorAmt     = liquidGlassShader.Uniform("MirrorAmt")
	uBorderAlpha   = liquidGlassShader.Uniform("BorderAlpha")
	uBorderWidth   = liquidGlassShader.Uniform("BorderWidth")
	uTintColor     = liquidGlassShader.Uniform("TintColor")
	uLightPos      = liquidGlassShader.Uniform("LightPos")
	uLightMix      = liquidGlassShader.Uniform("LightMix")
	uPressPos      = liquidGlassShader.Uniform("PressPos")
	uPressAmt      = liquidGlassShader.Uniform("PressAmt")
	uPressSpread   = liquidGlassShader.Uniform("PressSpread")

	liquidGlassValuesPool = sync.Pool{
		New: func() any { return liquidGlassShader.NewValues() },
	}
)

// Preset distinguishes interactive optical pills/toolbars, frosted content cards, and tinted CTA glass.
type Preset uint8

const (
	PresetLens   Preset = iota // Clear curved optical lens (floating toolbars, capsules, pills)
	PresetCard                 // Frosted radial-bend content panel (history drawer, shortcut sheet)
	PresetTinted               // Vivid tinted liquid glass (primary Apple Blue buttons; zero-backdrop inline pass)
	PresetPill                 // Nested optical glass pill (Select triggers inside frosted cards, moving badges; zero-backdrop inline pass)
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
	CursorLite bool // lean rim highlight toward hovered cursor
}

type pressAnimKey struct{}
type pressSpreadKey struct{}
type hoverAnimKey struct{}
type lightXAnimKey struct{}
type lightYAnimKey struct{}

type pressSpotState struct {
	x, y       float32
	hasSpot    bool
	wasPressed bool
	wasHovered bool
	lastLX     float32
	lastLY     float32
	hasLightPt bool
}

// interactiveSurface carries per-frame press glow & cursor light state bound to an element.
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

// Light creates a precision cut-crystal lens for light themes (dark archival ink).
func Light() Surface {
	return Surface{
		Kind:       KindLight,
		Preset:     PresetLens,
		Density:    0.34,
		Keep:       1.0,
		Blur:       3.2,
		Shadow:     true,
		CursorLite: true,
	}
}

// Dark creates a precision smoked-crystal lens for dark themes (ceramic light ink).
func Dark() Surface {
	return Surface{
		Kind:       KindDark,
		Preset:     PresetLens,
		Density:    0.34,
		Keep:       1.0,
		Blur:       3.2,
		Shadow:     true,
		CursorLite: true,
	}
}

// Card creates a thick architectural frosted cut-crystal panel for drawers & sheets.
func Card(kind Kind) Surface {
	s := Light()
	if kind == KindDark {
		s = Dark()
	}
	s.Preset = PresetCard
	s.Blur = 16.0
	s.Shadow = true
	s.CursorLite = false
	return s
}

// FromAdaptation constructs a crystal optical lens tuned from adapt.js background sampling.
func FromAdaptation(a Adaptation) Surface {
	s := Light()
	if a.Kind == KindDark {
		s = Dark()
	}
	s.Density = a.Density
	s.Keep = a.Keep
	s.Floor = a.Floor
	return s
}

// Tinted creates a bilalgursen tinted prominent glass button with full 3D dome optics & press glow.
// Uses zeroBackdropGlassShader so CTAs nested inside glass toolbars never force an extra GPU blur pass.
func Tinted(c ui.Color) Surface {
	return Surface{
		Kind:       KindDark,
		Preset:     PresetTinted,
		Tint:       c,
		Shadow:     true,
		CursorLite: true,
	}
}

// Pill creates a lightweight inline Liquid Glass pill (zero D3D11 backdrop-copy / blur pass)
// for interactive controls nested inside an already-frosted glass surface (such as Select triggers
// inside the Settings card) or high-frequency moving overlay badges.
func Pill(kind Kind) Surface {
	return Surface{
		Kind:       kind,
		Preset:     PresetPill,
		Shadow:     true,
		CursorLite: true,
	}
}

// BuildMaterial tracks pointer press and hover for bilalgursen's asymmetric internal press glow
// (fast luminous rise, slow calm fade, anchored where press landed, spreading outward) and
// spring-smoothed cursor-leaning optical rim light.
func (s Surface) BuildMaterial(e ui.Element) ui.Material {
	if !s.CursorLite && s.Preset == PresetCard {
		return s
	}
	isPressed := e.Pressed()
	isHovered := e.Hovered()

	pressTarget := float32(0)
	pressAnim := SpringGlowFade
	if isPressed {
		pressTarget = 1
		pressAnim = SpringGlowRise
	}
	pAmt := e.AnimateTo(pressAnimKey{}, pressTarget, pressAnim)

	// Spread grows smoothly from focused press point outward as the glow blooms & fades.
	spreadTarget := float32(0)
	if isPressed || pAmt > 0.01 {
		spreadTarget = 1
	}
	pSpread := e.AnimateTo(pressSpreadKey{}, spreadTarget, SpringGlowSpread)

	hoverTarget := float32(0)
	if isHovered {
		hoverTarget = 1
	}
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
	cx, cy := b.W*0.5, b.H*0.5
	anchorX, anchorY := cx, cy
	if spot.hasSpot {
		anchorX, anchorY = spot.x, spot.y
	}

	// Localized cursor rim glint: jump immediately to cursor entry point on hover enter
	// (while LightMix is still 0) so the highlight never sweeps across the top edge,
	// and keep it parked at the last pointer position while LightMix fades out on leave.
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
		lx, ly = cx, cy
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

func (s Surface) NativeGlass() (ui.NativeGlassSpec, bool) { return ui.NativeGlassSpec{}, false }
func (interactiveSurface) NativeGlass() (ui.NativeGlassSpec, bool) {
	return ui.NativeGlassSpec{}, false
}

func (s Surface) String() string {
	k := "light"
	if s.Kind == KindDark {
		k = "dark"
	}
	return fmt.Sprintf("liquid-glass(%s)", k)
}

// Paint draws a physical Liquid Glass surface inside Painter.Draw callbacks.
func Paint(p *ui.Painter, box ui.Rect, radius float32, s Surface) {
	s.PaintMaterial(p, box, [4]float32{radius, radius, radius, radius})
}

func (s Surface) PaintMaterial(p *ui.Painter, box ui.Rect, radii [4]float32) {
	paintOptical(p, box, radii, interactiveSurface{Surface: s})
}

func (is interactiveSurface) PaintMaterial(p *ui.Painter, box ui.Rect, radii [4]float32) {
	paintOptical(p, box, radii, is)
}

func paintOptical(p *ui.Painter, box ui.Rect, radii [4]float32, is interactiveSurface) {
	if box.W <= 0 || box.H <= 0 {
		return
	}
	s := is.Surface
	rad := max(max(radii[0], radii[1]), max(radii[2], radii[3]))
	rad = min(rad, min(box.W, box.H)*0.5)

	// Fast path: PresetTinted and PresetPill use zeroBackdropGlassShader (inline D3D11 draw,
	// ZERO render-target switch, ZERO backbuffer copy, ZERO Gaussian blur pass!).
	if s.Preset == PresetTinted || s.Preset == PresetPill {
		var (
			zTint       ui.Color
			zIsDark     float32
			zAlpha      float32
			zRim        float32
			zInner      float32
			zTopRefl    float32
			zCaustic    float32
			zBorderA    float32
			zBorderW    float32
		)
		if s.Preset == PresetTinted {
			zTint = s.Tint
			if zTint.A == 0 {
				zTint = ui.Hex("#007AFF")
			}
			zIsDark = 1.0
			zAlpha = 0.94
			zRim = 0.56
			zInner = 0.075
			zTopRefl = 0.34
			zCaustic = 0.13
		} else {
			if s.Kind == KindDark {
				zIsDark = 1.0
				zTint = ui.Hex("#1C1C1E")
				zAlpha = 0.91
				zRim = 0.36
				zInner = 0.05
				zTopRefl = 0.20
				zCaustic = 0.055
				zBorderA = 0.20
				zBorderW = 1.0
			} else {
				zIsDark = 0.0
				zTint = ui.Hex("#FAFAFC")
				zAlpha = 0.92
				zRim = 0.44
				zInner = 0.04
				zTopRefl = 0.24
				zCaustic = 0.05
				zBorderA = 0.58
				zBorderW = 1.0
			}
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
				// Grounded machined architectural shadow (works cleanly for Obsidian, Ceramic Ivory, & Tinted CTAs)
				luma := 0.2126*float32(zTint.R)/255.0 + 0.7152*float32(zTint.G)/255.0 + 0.0722*float32(zTint.B)/255.0
				if luma > 0.75 {
					p.Shadow(box, rad, 0, 8, 24, 0, ui.RGBA(0, 0, 0, 0.44))
					p.Shadow(box, rad, 0, 1, 5, 0, ui.RGBA(255, 255, 255, 0.14))
				} else if luma < 0.22 {
					p.Shadow(box, rad, 0, 8, 22, 0, ui.RGBA(0, 0, 0, 0.22))
					p.Shadow(box, rad, 0, 2, 5, 0, ui.RGBA(0, 0, 0, 0.14))
				} else {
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

		lightLocalX := is.lightX - box.W*0.5
		lightLocalY := is.lightY - box.H*0.5
		pressLocalX := is.pressX - box.W*0.5
		pressLocalY := is.pressY - box.H*0.5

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
		zv.Vec2(uZLightPos, lightLocalX, lightLocalY)
		zv.Float(uZLightMix, is.lightMix)
		zv.Vec2(uZPressPos, pressLocalX, pressLocalY)
		zv.Float(uZPressAmt, is.pressAmt)
		zv.Float(uZPressSpread, is.pressSpread)

		zeroBackdropGlassShader.Draw(p, box, shader.Options{
			Radius: rad,
			Values: zv,
		})
		return
	}

	var (
		mode        float32
		isDark      float32
		tintRGB     ui.Color
		frost       float32
		refract     float32
		bendCurve   float32
		edgeBand    float32
		dispersion  float32
		saturation  float32
		rimStrength float32
		innerStr    float32
		topRefl     float32
		caustic     float32
		mirrorAmt   float32
		borderAlpha float32
		borderW     float32
		blur        float32
	)

	if s.Kind == KindDark {
		isDark = 1.0
		tintRGB = ui.Hex("#1C1C20")
		if s.Preset == PresetCard {
			tintRGB = ui.Hex("#202024")
		}
	} else {
		isDark = 0.0
		tintRGB = ui.Hex("#FAF9F5")
	}

	switch s.Preset {
	case PresetTinted:
		mode = 2.0
		tintRGB = s.Tint
		if tintRGB.A == 0 {
			tintRGB = ui.Hex("#007AFF")
		}
		frost = 0.0
		refract = 20.0
		bendCurve = 1.6
		edgeBand = 0.35
		dispersion = 0.0
		saturation = 1.0
		rimStrength = 0.44
		innerStr = 0.06
		topRefl = 0.24
		caustic = 0.08
		mirrorAmt = 0.0
		borderAlpha = 0.0
		borderW = 0.0
		blur = 2.2

	case PresetCard:
		// Architectural thick cut-crystal frosted slab: rhythmic fluted light columns softly glow
		// behind the sheet while dark smoked glass carries rich tactile mass & satin mineral grain.
		mode = 1.0
		if s.Kind == KindDark {
			frost = 0.72
			borderAlpha = 0.26
			innerStr = 0.05
			topRefl = 0.28
			rimStrength = 0.40
		} else {
			frost = 0.68
			borderAlpha = 0.80
			innerStr = 0.02
			topRefl = 0.30
			rimStrength = 0.36
		}
		refract = 20.0
		bendCurve = 8.8
		edgeBand = 0.32
		dispersion = 0.08
		saturation = 1.24
		caustic = 0.045
		mirrorAmt = 0.0
		borderW = 1.0
		blur = s.Blur
		if blur <= 0 {
			blur = 20.0
		}

	default:
		// PresetLens: precision bevel-cut optical crystal — razor-clear core with crisp chamfered
		// refraction bending straight architectural flutes & micro-grids cleanly around the rim.
		mode = 0.0
		if s.Kind == KindDark {
			frost = clamp32(max(s.Floor, 0.14+0.15*s.Density), 0.12, 0.56)
			saturation = 1.24
			innerStr = 0.085
			topRefl = 0.26
			rimStrength = 0.62
			caustic = 0.065
		} else {
			frost = clamp32(max(s.Floor, 0.14+0.15*s.Density), 0.12, 0.58)
			saturation = 1.26
			innerStr = 0.048
			topRefl = 0.34
			rimStrength = 0.66
			caustic = 0.075
		}
		borderAlpha = 0.0
		borderW = 0.0
		refract = 36.0
		bendCurve = 2.0
		edgeBand = 0.28
		dispersion = 0.28
		mirrorAmt = 0.88
		blur = s.Blur
		if blur <= 0 {
			blur = 3.2
		}
	}

	// Accessibility: ReduceTransparency renders a clean solid surface
	if p.Preferences().ReduceTransparency {
		if s.Shadow {
			p.Shadow(box, rad, 0, 8, 22, 0, ui.RGBA(0, 0, 0, 0.14))
		}
		p.Fill(box, tintRGB.Alpha(0.96), rad)
		p.Stroke(box, ui.RGBA(0, 0, 0, 0.14), rad, 1)
		return
	}

	// 1. Twin-layer soft optical drop shadow (pure neutral shadow, never glowing neon)
	if s.Shadow {
		if s.Preset == PresetCard {
			if s.Kind == KindDark {
				p.Shadow(box, rad, 0, 24, 58, 0, ui.RGBA(0, 0, 0, 0.52))
				p.Shadow(box, rad, 0, 5, 16, 0, ui.RGBA(0, 0, 0, 0.30))
			} else {
				p.Shadow(box, rad, 0, 20, 48, 0, ui.RGBA(0, 0, 0, 0.11))
				p.Shadow(box, rad, 0, 4, 12, 0, ui.RGBA(0, 0, 0, 0.06))
			}
		} else if s.Preset == PresetTinted {
			p.Shadow(box, rad, 0, 4, 14, 0, tintRGB.Alpha(0.22))
			p.Shadow(box, rad, 0, 1, 4, 0, ui.RGBA(0, 0, 0, 0.18))
		} else if s.Kind == KindDark {
			p.Shadow(box, rad, 0, 12, 30, 0, ui.RGBA(0, 0, 0, 0.44))
			p.Shadow(box, rad, 0, 2, 7, 0, ui.RGBA(0, 0, 0, 0.26))
		} else {
			p.Shadow(box, rad, 0, 8, 24, 0, ui.RGBA(0, 0, 0, 0.08))
			p.Shadow(box, rad, 0, 2, 6, 0, ui.RGBA(0, 0, 0, 0.045))
		}
	}

	// Resolve local cursor light & press coordinates relative to box center
	lightLocalX := is.lightX - box.W*0.5
	lightLocalY := is.lightY - box.H*0.5
	pressLocalX := is.pressX - box.W*0.5
	pressLocalY := is.pressY - box.H*0.5

	// 2. Render physical Liquid Glass GPU shader (reusing pooled Values — Draw copies immediately).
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
	vals.Float(uRimStrength, rimStrength)
	vals.Float(uInnerStrength, innerStr)
	vals.Float(uTopRefl, topRefl)
	vals.Float(uCaustic, caustic)
	vals.Float(uMirrorAmt, mirrorAmt)
	vals.Float(uBorderAlpha, borderAlpha)
	vals.Float(uBorderWidth, borderW)
	vals.Color(uTintColor, tintRGB)
	vals.Vec2(uLightPos, lightLocalX, lightLocalY)
	vals.Float(uLightMix, is.lightMix)
	vals.Vec2(uPressPos, pressLocalX, pressLocalY)
	vals.Float(uPressAmt, is.pressAmt)
	vals.Float(uPressSpread, is.pressSpread)

	liquidGlassShader.Draw(p, box, shader.Options{
		BackdropBlur: blur,
		Radius:       rad,
		Values:       vals,
	})
}

func clamp32(v, lo, hi float32) float32 {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}
