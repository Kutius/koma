package glasswork

import (
	"sync"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/shader"
)

// kageCommon provides shared SDF, optical grain, press-glow, and Glisse diagonal rim
// lighting helpers compiled into all Liquid Glass shaders.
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

// applyGlisseRim applies Glisse / iOS 26.1 .glassEffect() edge lighting:
// a 0.5px–0.75px neutral edge hairline beneath a crisp 1.25px diagonal specular rim
// from upper-left (with a softer lower-right echo), fading cleanly to zero on the
// unlit corners (TR / BL) and widening slightly around the lit corners (TL / BR).
func applyGlisseRim(glass vec3, out vec2, depth float, pxDip float, rimShine float, edgeAlpha float, isDark float, seamFade float) vec3 {
	if seamFade <= 0.001 {
		return glass
	}
	key := max(0.0, -(out.x+out.y))
	fill := max(0.0, out.x+out.y) * 0.78
	facing := max(key, fill)
	rimW := 1.25 * sqrt(max(1.0, facing))
	along := clamp(depth/rimW, 0.0, 1.0)
	rimLight := 0.0
	if along < 1.0 && rimShine > 0.001 {
		rimLight = rimShine * pow(min(1.0, facing), 1.5) * (1.0 - pow(along, 1.5)) * seamFade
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
//   - Mode 0 (PresetLens): thick-rim inward refraction with flat crystal center, tone grading,
//     adaptive tint wash, 7-layer analytical inset catchlights/bevel, and hover/press glow.
//   - Mode 1 (PresetCard): Glisse-inspired frosted panel with perimeter-only circular-bezel
//     refraction, uniform neutral tint, subtle 0.5px edge, and restrained diagonal rim light.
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

	// Mode 1: PresetCard (Glisse-inspired frosted sheets & drawers)
	// Clean perimeter-only circular-bezel refraction, uniform frosted tint (no milky top dome
	// wash, no mid-edge blobs, no bottom caustic stripe), and restrained iOS 26.1 diagonal rim.
	radDip := clamp(Radius, 0.0, min(hb.x, hb.y))
	distDip := roundRect(localDip, hb, radDip)
	pxDip := 1.0 / max(pixelScale(), 0.5)
	mask := clamp(0.5-distDip*pixelScale(), 0.0, 1.0)
	if mask <= 0.001 {
		return vec4(0.0)
	}

	eDip := 0.5
	gradDip := vec2(
		roundRect(localDip+vec2(eDip, 0.0), hb, radDip)-roundRect(localDip-vec2(eDip, 0.0), hb, radDip),
		roundRect(localDip+vec2(0.0, eDip), hb, radDip)-roundRect(localDip-vec2(0.0, eDip), hb, radDip),
	)
	out := gradDip / max(length(gradDip), 1e-5)

	depth := max(0.0, -distDip)
	bevel := clamp(min(EdgeBand, min(sz.x, sz.y)*0.30), 6.0, 36.0)
	x := clamp(depth/bevel, 0.0, 1.0)
	pull := Refract * bevel * (1.0 - sqrt(max(0.0, (2.0-x)*x)))
	bend := -out * pull

	glass := sampleDispersed(pos, bend, Dispersion*step(0.01, pull))
	if Saturation != 1.0 {
		luma := dot(glass, vec3(0.2126, 0.7152, 0.0722))
		glass = max(mix(vec3(luma), glass, Saturation), vec3(0.0))
	}
	glass = mix(glass, TintColor.rgb, Frost)
	if IsDark > 0.5 {
		glass += vec3(glassGrain(pos) * (0.75 / 255.0))
	}

	glass = applyPressGlow(glass, sz, localDip, PressPos, PressAmt, PressSpread, IsDark, 1.45, 0.20, 0.10, 0.45)
	glass = applyGlisseRim(glass, out, depth, pxDip, RimStrength, BorderAlpha, IsDark, 1.0)
	glass = clamp(glass, vec3(0.0), vec3(1.0))
	return vec4(glass*mask, mask)
}
`)

// zeroBackdropGlassShader renders Glisse-style filled CTAs & floating pills inline
// (zero D3D11 backdrop copy/blur): clean uniform or softly graded body, restrained
// iOS 26.1 diagonal specular rim, subtle hover glint, and tactile press glow.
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

	eDip := 0.5
	gradDip := vec2(
		roundRect(localDip+vec2(eDip, 0.0), hb, radDip)-roundRect(localDip-vec2(eDip, 0.0), hb, radDip),
		roundRect(localDip+vec2(0.0, eDip), hb, radDip)-roundRect(localDip-vec2(0.0, eDip), hb, radDip),
	)
	out := gradDip / max(length(gradDip), 1e-5)
	depth := max(0.0, -distDip)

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
	if isTintedCTA {
		glass = mix(mix(TintColor.rgb, vec3(1.0), 0.05), TintColor.rgb*0.92, vGrad)
		rimShine = 0.22
		edgeA = 0.0
	} else if isCeramicCTA {
		glass = mix(min(TintColor.rgb+vec3(0.025, 0.025, 0.022), vec3(1.0)), TintColor.rgb*0.955, vGrad)
		rimShine = 0.20
		edgeA = 0.08
		edgeDark = 0.0
	} else if isObsidianCTA {
		glass = mix(TintColor.rgb+vec3(0.026, 0.026, 0.030), TintColor.rgb*0.92, vGrad)
		rimShine = 0.15
		edgeA = 0.0
	} else {
		glass = TintColor.rgb
		if IsDark > 0.5 {
			glass += vec3(glassGrain(pos) * (0.75 / 255.0))
		}
	}

	if LightMix > 0.001 {
		rimBand := 1.0 - smoothstep(0.0, 1.6, depth)
		cReach := clamp(min(sz.x, sz.y)*1.75, 48.0, 120.0)
		cDist := length(localDip-LightPos) / cReach
		glintA := 0.18
		if isObsidianCTA || (IsDark > 0.5 && !isTintedCTA && !isCeramicCTA) {
			glintA = 0.14
		}
		glass = mix(glass, vec3(1.0), clamp(rimBand*exp(-cDist*cDist*1.8)*LightMix*glintA, 0.0, 0.30))
	}

	glass = applyPressGlow(glass, sz, localDip, PressPos, PressAmt, PressSpread, IsDark, 1.45, 0.20, 0.12, 0.44)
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
	blur := float32(22.0)
	if kind == KindDark {
		blur = 24.0
	}
	return Surface{Kind: kind, Preset: PresetCard, Density: 0.35, Keep: 1.0, Blur: blur, Shadow: true}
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
	var zIsDark, zAlpha, zRim, zBorderA float32

	if s.Preset == PresetTinted {
		zTint = s.Tint
		if zTint.A == 0 {
			zTint = ui.Hex("#2667F5")
		}
		zIsDark, zAlpha, zRim, zBorderA = 1.0, 0.96, 0.22, 0.0
	} else if s.Kind == KindDark {
		zIsDark, zTint = 1.0, ui.RGB(28, 28, 31)
		zAlpha, zRim, zBorderA = 0.88, 0.13, 0.08
	} else {
		zIsDark, zTint = 0.0, ui.RGB(250, 250, 252)
		zAlpha, zRim, zBorderA = 0.88, 0.30, 0.08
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
		saturation, rimStrength, innerStr, topRefl, caustic           float32
		borderAlpha, borderW, blur                                    float32
	)
	brightness, contrast := float32(1.0), float32(1.0)
	keep := s.Keep
	if keep <= 0 {
		keep = 1.0
	}
	tintRGB := ui.Hex("#FFFFFF")
	if s.Preset == PresetCard {
		tintRGB = ui.RGB(250, 250, 252)
	}
	if s.Kind == KindDark {
		isDark = 1.0
		tintRGB = ui.Hex("#1E1E22")
		if s.Preset == PresetCard {
			tintRGB = ui.RGB(28, 28, 31)
		}
	}

	switch s.Preset {
	case PresetTinted:
		borderAlpha = 0.0
		borderW = 0.0
	case PresetCard:
		mode = 1.0
		if s.Kind == KindDark {
			frost, borderAlpha, rimStrength, saturation = 0.72, 0.08, 0.13, 1.28
		} else {
			frost, borderAlpha, rimStrength, saturation = 0.68, 0.08, 0.30, 1.40
		}
		refract, edgeBand, dispersion = 0.65, 20.0, 0.12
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
			p.Shadow(box, rad, 0, 18, 48, 0, ui.RGBA(0, 0, 0, 0.44))
			p.Shadow(box, rad, 0, 3, 12, 0, ui.RGBA(0, 0, 0, 0.24))
		} else {
			p.Shadow(box, rad, 0, 14, 40, 0, ui.RGBA(25, 25, 35, 0.12))
			p.Shadow(box, rad, 0, 3, 10, 0, ui.RGBA(25, 25, 35, 0.06))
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
