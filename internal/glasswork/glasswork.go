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
		// Mode 1: Apple Frosted Liquid Glass Pane (visionOS / macOS Tahoe sheet, drawer, popover):
		// Smooth thick-glass perimeter refraction + subtle corner dispersion + vibrant luminous frost.
		minHalf := min(halfU.x, halfU.y)
		ratio := clamp(1.0-abs(dist)/max(minHalf*1.35, 1.0), 0.0, 1.0)
		kRad := pow(ratio, BendCurve) * smoothstep(1.5/unit, -0.5/unit, dist)
		radDir := -local / max(length(local), 0.001)
		bendDip := radDir * kRad * (min(sz.x, sz.y) * 0.085)
		// Add convex meniscus inward pull along the curved pane perimeter
		edgeBend := -dir * (Refract * pow(edge, 1.75) * unit * 0.55)
		totalBend := bendDip + edgeBend
		split := Dispersion * 0.35
		if split > 0.001 && edge > 0.01 {
			cR := backdropSample(pos + totalBend*(1.0+split)).r
			cG := backdropSample(pos + totalBend).g
			cB := backdropSample(pos + totalBend*(1.0-split)).b
			glass = vec3(cR, cG, cB)
		} else {
			glass = backdropSample(pos + totalBend).rgb
		}
		if Saturation != 1.0 {
			luma := dot(glass, vec3(0.2126, 0.7152, 0.0722))
			glass = max(mix(vec3(luma), glass, Saturation), vec3(0.0))
		}
		// Luminous Apple glass body tint: airy crystal on Light, translucent smoked skylight on Dark.
		vF := clamp(0.5+0.5*ny, 0.0, 1.0)
		bodyTint := TintColor.rgb
		if IsDark > 0.5 {
			bodyTint = mix(TintColor.rgb+vec3(0.036, 0.040, 0.048), TintColor.rgb*0.84, vF)
		} else {
			bodyTint = mix(min(TintColor.rgb+vec3(0.02, 0.02, 0.02), vec3(1.0)), TintColor.rgb*0.97, vF)
		}
		// Optically clearer right inside the outer beveled edge so refracted perimeter light glows through
		frostHere := Frost * (1.0 - edge*0.24)
		glass = mix(glass, bodyTint, frostHere)
		// Soft internal light-catching bevel thickness just inside the glass pane edge (visionOS thick-glass feel)
		devPxC := 1.0 / (unit * pixelScale())
		slabRim := exp(-pow((dist+devPxC*4.0)/max(devPxC*3.4, 2.0), 2.0)) * smoothstep(0.0, devPxC*1.2, -dist)
		bevelCatch := 0.40 + clamp(-dir.y, 0.0, 1.0)*0.36 + pow(clamp(abs(dir.x)*abs(dir.y)*2.0, 0.0, 1.0), 0.75)*0.32
		if IsDark > 0.5 {
			glass += vec3(glassGrain(pos) * (1.1 / 255.0))
			glass += vec3(0.056, 0.060, 0.068) * slabRim * bevelCatch
		} else {
			glass = mix(glass, vec3(1.0), clamp(slabRim*bevelCatch*0.22, 0.0, 0.30))
		}
	} else {
		// Mode 0: Apple Clear Liquid Glass Pill / Floating Capsule (iOS 26 / macOS Tahoe):
		// Subtle convex center lens magnification + smooth curved meniscus refraction + prismatic dispersion.
		interior := smoothstep(0.0, bevel*0.65, -dist)
		magDip := -clamp(localDip*0.026, vec2(-4.5), vec2(4.5)) * interior
		bendDip := -dir*(Refract*pow(edge, BendCurve)*unit) + magDip
		split := Dispersion * 0.44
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

	// Apple curved dome upper specular sheen: silky overhead studio skylight across the upper shoulder
	// (curved 3D volume, never a flat opaque white bar).
	if TopRefl > 0.001 {
		topArc := (1.0 - smoothstep(-0.96, 0.14, ny)) * (1.0 - abs(nx)*0.18)
		domeShoulder := smoothstep(-0.96, -0.48, ny) * (1.0 - smoothstep(-0.48, 0.16, ny))
		if IsDark > 0.5 {
			glass += vec3(0.95, 0.97, 1.0) * (topArc*0.24 + domeShoulder*0.16) * TopRefl
		} else {
			glass = mix(glass, vec3(1.0), clamp((topArc*0.54+domeShoulder*0.24)*TopRefl, 0.0, 0.44))
		}
	}

	// Clear lens veil: optically clearer along the curved outer meniscus so refracted lines & dispersion pop.
	if Mode < 0.5 {
		frostHere := Frost * (1.0 - edge*0.52)
		lensTint := TintColor.rgb
		if IsDark > 0.5 {
			vL := clamp(0.5+0.5*ny, 0.0, 1.0)
			lensTint = mix(TintColor.rgb+vec3(0.032, 0.036, 0.044), TintColor.rgb*0.84, vL)
		}
		glass = mix(glass, lensTint, frostHere)
	}

	// 3-band gamma-correct optical inner meniscus shading:
	// subtle liquid crystal volume (keeps light glass crystal-bright, dark glass richly dimensional).
	up := clamp(-dir.y, 0.0, 1.0)
	right := clamp(dir.x, 0.0, 1.0)
	left := clamp(-dir.x, 0.0, 1.0)
	down := clamp(dir.y, 0.0, 1.0)

	if InnerStrength > 0.001 {
		innerBand := smoothstep(bevel*-0.20, bevel*-0.024, dist)
		innerWeight := up*0.48 + left*0.45 + right*0.32 + down*0.28
		if IsDark > 0.5 {
			innerWeight = up*0.80 + left*0.55 + right*0.30 + down*0.20
		}
		glass *= dim1(1.0 - innerBand*innerWeight*InnerStrength*1.35)

		deepBand := smoothstep(bevel*-0.73, bevel*-0.13, dist)
		glass *= dim1(1.0 - deepBand*left*InnerStrength*1.05)

		ringU := (dist + bevel*0.45) / max(bevel*0.26, 1.0)
		ring := exp(-ringU * ringU)
		glass *= dim1(1.0 - ring*(right*0.65+up*0.30+left*0.30+down*0.25)*InnerStrength*0.95)
	}

	// Signature Apple Liquid Glass specular rim + grazing 3D Fresnel + diagonal bevel glints + color mirroring.
	if RimStrength > 0.001 {
		fresnel := pow(clamp(1.0-normal.z, 0.0, 1.0), 3.6)
		devPxU := 1.0 / (unit * pixelScale())
		rimW := max(devPxU*1.02, 0.85)
		// Silky continuous optical meniscus specular catchlight (tapered on straight spans, gleaming on curves)
		rimLine := 1.0 - smoothstep(0.0, rimW*1.52, abs(dist+rimW*1.15))
		// Subtle inner total-internal-reflection thickness band inset inside the luminous rim
		tirGroove := exp(-pow((dist+rimW*3.4)/max(rimW*1.6, 1.2), 2.0)) * smoothstep(0.0, rimW*1.3, -dist)

		// Apple diagonal dual-shoulder speculars concentrated on curved corners & pill endcaps,
		// tapering gracefully to a whisper along straight top/bottom spans (never a flat wireframe stroke!).
		fall := exp(-(ly / 30.0) * (ly / 30.0))
		cornerCurv := pow(clamp(abs(dir.x)*abs(dir.y)*2.0, 0.0, 1.0), 0.72)
		tlSpec := pow(max(dot(dir, normalize(vec2(-0.70, -0.71))), 0.0), 2.6) * (0.10 + 0.72*cornerCurv)
		brSpec := pow(max(dot(dir, normalize(vec2(0.70, 0.71))), 0.0), 2.9) * (0.07 + 0.60*cornerCurv)
		endBias := smoothstep(0.46, 0.96, abs(nx))
		studio := 0.04 + right*right*fall*0.66 + left*left*fall*0.52 + down*down*0.12 + tlSpec*0.82 + brSpec*0.58 + endBias*0.12

		cursorSpot := 0.0
		if LightMix > 0.001 {
			cReach := clamp(min(sz.x, sz.y)*1.75, 52.0, 120.0)
			cDist := length(localDip-LightPos) / cReach
			cursorSpot = exp(-cDist*cDist*1.6) * LightMix * 0.42
		}
		rimDir := studio + cursorSpot
		front := right
		back := left

		rimCol := vec3(1.0)
		if IsDark > 0.5 {
			rimCol = vec3(0.95, 0.975, 1.0)
		}
		mirrorDepth := min(halfU.x, halfU.y) * 0.58
		if MirrorAmt > 0.01 && Mode < 0.5 && -dist < mirrorDepth {
			into := clamp(-dist/max(mirrorDepth, 1.0), 0.0, 1.0)
			reachDip := clamp(sz.y*0.50, 18.0, 56.0)
			lookDip := reachDip * (1.0 - into)
			rimAtDip := pos - dir*(dist*unit)
			seen1 := backdropSample(rimAtDip + dir*(lookDip*0.45)).rgb
			seen2 := backdropSample(rimAtDip + dir*(lookDip*0.85)).rgb
			seen := seen1*0.55 + seen2*0.45

			seenMax := max(max(seen.r, seen.g), seen.b)
			bounce := mix(vec3(1.0), seen/max(seenMax, 0.001), smoothstep(0.10, 0.52, seenMax))
			rimCol = mix(rimCol, bounce, down*0.46)
			rimCol = mix(rimCol, bounce*0.78, back*0.60)

			band := pow(1.0-into, 1.45) * 0.46 * smoothstep(0.0, rimW*1.6, -dist)
			mirror := min(max(rimLine*0.68, band), 1.0) * MirrorAmt
			lumaS := dot(seen, vec3(0.2126, 0.7152, 0.0722))
			chromaS := seenMax - min(min(seen.r, seen.g), seen.b)
			if chromaS > 0.05 {
				glass = mix(glass, max(glass, seen*1.16), mirror*clamp(chromaS*2.1, 0.0, 0.72))
			} else if lumaS > 0.70 {
				glass += vec3(0.11) * mirror
			}
		}

		// Delicate inner optical-thickness refraction band (inset inside the bright rim, never a dark outer border!)
		if Mode < 0.5 {
			grooveAmt := 0.042
			if IsDark > 0.5 {
				grooveAmt = 0.075
			}
			glass *= 1.0 - tirGroove*grooveAmt
		}

		rimScale := RimStrength
		fresnelAmt := 0.14
		if IsDark > 0.5 {
			rimScale = RimStrength * 0.68
			fresnelAmt = 0.11
		}
		// On PresetCard (Mode 1), BorderAlpha renders the crisp 1px outer specular hairline;
		// RimStrength contributes only smooth grazing 3D Fresnel + soft shoulder glow (zero double-stroke).
		rimLineWeight := 1.0
		if Mode > 0.5 && Mode < 1.5 {
			rimLineWeight = 0.20
		}
		glass += rimCol * (rimLine*rimDir*rimScale*rimLineWeight + fresnel*(0.32+front*0.30+cornerCurv*0.34)*fresnelAmt)
	}

	// Luminous internal caustic gathering along the bottom curved meniscus (light transmitted through glass).
	if Caustic > 0.001 {
		causticTint := vec3(1.0)
		if IsDark > 0.5 {
			causticTint = vec3(0.92, 0.95, 1.0)
		}
		glass += causticTint * smoothstep(0.64, 0.98, depth) * down * Caustic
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

	// Apple visionOS / macOS Tahoe directional 1px luminous specular border for frosted glass panes.
	if BorderAlpha > 0.001 && BorderWidth > 0.0 {
		bwU := BorderWidth / unit
		bLine := smoothstep(-bwU-aa, -bwU+aa, dist)
		cornerB := pow(clamp(abs(dir.x)*abs(dir.y)*2.0, 0.0, 1.0), 0.75)
		tlB := pow(max(dot(dir, normalize(vec2(-0.70, -0.71))), 0.0), 2.2) * (0.22 + 0.56*cornerB)
		brB := pow(max(dot(dir, normalize(vec2(0.70, 0.71))), 0.0), 2.6) * (0.16 + 0.44*cornerB)
		borderDir := 0.48 + up*0.38 + tlB*0.48 + brB*0.30 - down*0.16
		bCol := vec3(1.0)
		if IsDark > 0.5 {
			bCol = vec3(0.95, 0.97, 1.0)
		}
		glass = mix(glass, bCol, clamp(bLine*BorderAlpha*borderDir, 0.0, 0.94))
		// Whisper-thin neutral contact edge on Light panes only so white crystal separates from pure white
		if IsDark < 0.5 {
			devPxU := 1.0 / (unit * pixelScale())
			outSep := smoothstep(-devPxU*0.90-aa, -devPxU*0.08, dist) * (0.45 + down*0.55)
			glass = mix(glass, vec3(0.12, 0.14, 0.18), outSep*0.055)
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
	alpha := BaseAlpha * (1.0 - edge*0.12)

	// Apple Liquid Glass inline finish for floating HUD pills & primary CTAs:
	//   1. Luminous Ceramic Ivory CTA (luma > 0.78, no border)
	//   2. Machined Anodized Obsidian CTA (luma < 0.20, no border)
	//   3. Saturated Tinted CTA (chroma > 0.18) or Smoked/Crystal Translucent Glass Pill
	tintMax := max(max(TintColor.r, TintColor.g), TintColor.b)
	tintMin := min(min(TintColor.r, TintColor.g), TintColor.b)
	tintChroma := tintMax - tintMin
	tintLuma := dot(TintColor.rgb, vec3(0.2126, 0.7152, 0.0722))
	isTintedCTA := tintChroma > 0.18
	isCeramicCTA := !isTintedCTA && tintLuma > 0.78 && BorderAlpha < 0.01
	isObsidianCTA := !isTintedCTA && tintLuma < 0.20 && BorderAlpha < 0.01
	vGrad := clamp(0.5+0.5*ny, 0.0, 1.0)
	if isTintedCTA {
		topLift := mix(TintColor.rgb, vec3(1.0), 0.12)
		botDeep := TintColor.rgb * 0.86
		glass = mix(topLift, botDeep, vGrad)
	} else if isCeramicCTA {
		topCer := min(TintColor.rgb+vec3(0.045, 0.045, 0.040), vec3(1.0))
		botCer := TintColor.rgb * 0.935
		glass = mix(topCer, botCer, vGrad)
	} else if isObsidianCTA {
		topObs := TintColor.rgb + vec3(0.075, 0.075, 0.082)
		botObs := TintColor.rgb * 0.76
		glass = mix(topObs, botObs, vGrad)
	} else if IsDark > 0.5 {
		topCarb := TintColor.rgb + vec3(0.036, 0.040, 0.048)
		botCarb := TintColor.rgb * 0.78
		glass = mix(topCarb, botCarb, vGrad)
	} else {
		topCer := min(TintColor.rgb+vec3(0.025, 0.025, 0.025), vec3(1.0))
		botCer := TintColor.rgb * 0.955
		glass = mix(topCer, botCer, vGrad)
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

	up := clamp(-dir.y, 0.0, 1.0)
	right := clamp(dir.x, 0.0, 1.0)
	left := clamp(-dir.x, 0.0, 1.0)
	down := clamp(dir.y, 0.0, 1.0)

	if InnerStrength > 0.001 {
		innerBand := smoothstep(bevel*-0.19, bevel*-0.024, dist)
		wInner := up*0.35 + left*0.42 + right*0.28 + down*0.24
		glass *= dim1(1.0 - innerBand*wInner*InnerStrength*0.95)
		deepBand := smoothstep(bevel*-0.73, bevel*-0.13, dist)
		glass *= dim1(1.0 - deepBand*left*InnerStrength*0.72)
	}

	if RimStrength > 0.001 {
		fresnel := pow(clamp(1.0-normal.z, 0.0, 1.0), 3.6)
		devPxU := 1.0 / (unit * pixelScale())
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
			cReach := clamp(min(sz.x, sz.y)*1.75, 52.0, 120.0)
			cDist := length(localDip-LightPos) / cReach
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
		cornerB := pow(clamp(abs(dir.x)*abs(dir.y)*2.0, 0.0, 1.0), 0.75)
		tlB := pow(max(dot(dir, normalize(vec2(-0.70, -0.71))), 0.0), 2.2) * (0.20 + 0.54*cornerB)
		brB := pow(max(dot(dir, normalize(vec2(0.70, 0.71))), 0.0), 2.6) * (0.14 + 0.42*cornerB)
		borderDir := 0.46 + up*0.40 + tlB*0.44 + brB*0.28 - down*0.16
		bTint := vec3(1.0)
		if IsDark > 0.5 {
			bTint = vec3(0.95, 0.97, 1.0)
		}
		glass = mix(glass, bTint, clamp(bLine*BorderAlpha*borderDir, 0.0, 0.90))
		if IsDark < 0.5 {
			devPxU := 1.0 / (unit * pixelScale())
			outSep := smoothstep(-devPxU*0.90-aa, -devPxU*0.08, dist) * (0.45 + down*0.55)
			glass = mix(glass, vec3(0.12, 0.14, 0.18), outSep*0.06)
		}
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

// Light creates a crystal-clear Apple Liquid Glass lens for light themes (dark ink).
func Light() Surface {
	return Surface{
		Kind:       KindLight,
		Preset:     PresetLens,
		Density:    0.26,
		Keep:       1.0,
		Blur:       1.8,
		Shadow:     true,
		CursorLite: true,
	}
}

// Dark creates a luminous smoked Apple Liquid Glass lens for dark themes (light ink).
func Dark() Surface {
	return Surface{
		Kind:       KindDark,
		Preset:     PresetLens,
		Density:    0.28,
		Keep:       1.0,
		Blur:       2.2,
		Shadow:     true,
		CursorLite: true,
	}
}

// Card creates a deep frosted Apple Liquid Glass pane (visionOS / macOS Tahoe sheet, drawer, popover).
func Card(kind Kind) Surface {
	s := Light()
	if kind == KindDark {
		s = Dark()
	}
	s.Preset = PresetCard
	s.Blur = 22.0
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
				zTint = ui.Hex("#2667F5")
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
				zTint = ui.Hex("#13151C")
				zAlpha = 0.83
				zRim = 0.52
				zInner = 0.06
				zTopRefl = 0.24
				zCaustic = 0.085
				zBorderA = 0.26
				zBorderW = 1.0
			} else {
				zIsDark = 0.0
				zTint = ui.Hex("#FFFFFF")
				zAlpha = 0.82
				zRim = 0.62
				zInner = 0.045
				zTopRefl = 0.36
				zCaustic = 0.08
				zBorderA = 0.78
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
		tintRGB = ui.Hex("#16181F")
		if s.Preset == PresetCard {
			tintRGB = ui.Hex("#171921")
		}
	} else {
		isDark = 0.0
		tintRGB = ui.Hex("#FFFFFF")
	}

	switch s.Preset {
	case PresetTinted:
		mode = 2.0
		tintRGB = s.Tint
		if tintRGB.A == 0 {
			tintRGB = ui.Hex("#2667F5")
		}
		frost = 0.0
		refract = 20.0
		bendCurve = 1.6
		edgeBand = 0.35
		dispersion = 0.0
		saturation = 1.0
		rimStrength = 0.48
		innerStr = 0.06
		topRefl = 0.28
		caustic = 0.09
		mirrorAmt = 0.0
		borderAlpha = 0.0
		borderW = 0.0
		blur = 2.2

	case PresetCard:
		// Apple visionOS / macOS Tahoe luminous frosted Liquid Glass pane:
		// silky 22px blur + high vibrancy + visible perimeter bevel refraction + 2-tier specular rim.
		mode = 1.0
		if s.Kind == KindDark {
			frost = 0.44
			borderAlpha = 0.34
			innerStr = 0.045
			topRefl = 0.32
			rimStrength = 0.28
			saturation = 1.46
		} else {
			frost = 0.48
			borderAlpha = 0.86
			innerStr = 0.022
			topRefl = 0.38
			rimStrength = 0.28
			saturation = 1.54
		}
		refract = 26.0
		bendCurve = 4.2
		edgeBand = 0.34
		dispersion = 0.16
		caustic = 0.065
		mirrorAmt = 0.0
		borderW = 1.0
		blur = s.Blur
		if blur <= 0 {
			blur = 22.0
		}

	default:
		// PresetLens: Apple iOS 26 / macOS Tahoe clear convex Liquid Glass pill —
		// crystal-clear core with noticeable meniscus lensing, subtle chromatic dispersion,
		// diagonal specular shoulders, and zero dark outline choking the glass edge.
		mode = 0.0
		if s.Kind == KindDark {
			frost = clamp32(max(s.Floor, 0.10+0.14*s.Density), 0.10, 0.46)
			saturation = 1.42
			innerStr = 0.072
			topRefl = 0.34
			rimStrength = 0.72
			caustic = 0.095
		} else {
			frost = clamp32(max(s.Floor, 0.10+0.14*s.Density), 0.10, 0.48)
			saturation = 1.48
			innerStr = 0.038
			topRefl = 0.46
			rimStrength = 0.78
			caustic = 0.095
		}
		borderAlpha = 0.0
		borderW = 0.0
		refract = 46.0
		bendCurve = 1.50
		edgeBand = 0.44
		dispersion = 0.38
		mirrorAmt = 0.92
		blur = s.Blur
		if blur <= 0 {
			if s.Kind == KindDark {
				blur = 2.2
			} else {
				blur = 1.8
			}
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

	// 1. Twin-layer airy Apple optical drop shadow (separates crystal-clear glass cleanly without dark borders)
	if s.Shadow {
		if s.Preset == PresetCard {
			if s.Kind == KindDark {
				p.Shadow(box, rad, 0, 26, 62, 0, ui.RGBA(0, 0, 0, 0.56))
				p.Shadow(box, rad, 0, 6, 18, 0, ui.RGBA(0, 0, 0, 0.32))
			} else {
				p.Shadow(box, rad, 0, 22, 52, 0, ui.RGBA(12, 16, 28, 0.14))
				p.Shadow(box, rad, 0, 4, 14, 0, ui.RGBA(12, 16, 28, 0.07))
			}
		} else if s.Preset == PresetTinted {
			p.Shadow(box, rad, 0, 4, 14, 0, tintRGB.Alpha(0.22))
			p.Shadow(box, rad, 0, 1, 4, 0, ui.RGBA(0, 0, 0, 0.18))
		} else if s.Kind == KindDark {
			p.Shadow(box, rad, 0, 12, 32, 0, ui.RGBA(0, 0, 0, 0.46))
			p.Shadow(box, rad, 0, 2, 8, 0, ui.RGBA(0, 0, 0, 0.28))
		} else {
			p.Shadow(box, rad, 0, 8, 24, 0, ui.RGBA(12, 16, 28, 0.11))
			p.Shadow(box, rad, 0, 2, 6, 0, ui.RGBA(12, 16, 28, 0.065))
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
