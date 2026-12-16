package glasswork

import (
	"math"
	"sync"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/shader"

	"koma/internal/icons"
)

// Physical spring presets for Liquid Glass Select & meniscus neck stretch.
var (
	SpringSelectOpen    = springAnim(250, 0, false, false)
	SpringSelectClose   = springAnim(165, 0, false, false)
	SpringNeckAttach    = springAnim(140, 0, false, false)
	SpringNeckSnap      = springAnim(210, 0, false, false)
	SpringSelectChevron = springAnim(210, 0.10, false, false)
)

// liquidSelectPopupShader renders a Liquid Glass popup surface with an optional
// polynomial smooth-minimum (smin) meniscus neck bridging back to its trigger pill.
var liquidSelectPopupShader = shader.MustCompile(`package main

var PanelRect vec4
var AnchorRect vec4
var PanelRadius float
var AnchorRadius float
var NeckK float
var NeckWidth float
var IsDark float
var Frost float
var BorderAlpha float
var TintColor vec4
` + kageCommon + `
func evalPopupDist(pos vec2, pCenter vec2, pHalf vec2, pRad float, aCenter vec2, aHalf vec2, aRad float) float {
	dPanel := roundRect(pos-pCenter, pHalf, pRad)
	if NeckK <= 0.05 {
		return dPanel
	}
	dAnchor := roundRect(pos-aCenter, aHalf, aRad)
	nx := (pos.x - aCenter.x) / max(NeckWidth, 8.0)
	kLocal := NeckK * exp(-nx*nx)
	if kLocal <= 0.02 {
		return min(dPanel, dAnchor)
	}
	h := clamp(0.5+0.5*(dAnchor-dPanel)/kLocal, 0.0, 1.0)
	return mix(dAnchor, dPanel, h) - kLocal*h*(1.0-h)
}

func Fragment(dst vec4, pos vec2) vec4 {
	pHalf := max(PanelRect.zw*0.5, vec2(1.0, 1.0))
	pCenter := PanelRect.xy + pHalf
	pRad := min(PanelRadius, min(pHalf.x, pHalf.y))

	aHalf := max(AnchorRect.zw*0.5, vec2(1.0, 1.0))
	aCenter := AnchorRect.xy + aHalf
	aRad := min(AnchorRadius, min(aHalf.x, aHalf.y))

	dist := evalPopupDist(pos, pCenter, pHalf, pRad, aCenter, aHalf, aRad)
	pxDip := 1.0 / max(pixelScale(), 0.5)
	mask := clamp(0.5-dist*pixelScale(), 0.0, 1.0)
	if mask <= 0.001 {
		return vec4(0.0)
	}

	eps := 0.75
	ndir := normalize(vec2(
		evalPopupDist(pos+vec2(eps, 0.0), pCenter, pHalf, pRad, aCenter, aHalf, aRad)-dist,
		evalPopupDist(pos+vec2(0.0, eps), pCenter, pHalf, pRad, aCenter, aHalf, aRad)-dist,
	) + vec2(1e-5, 1e-5))

	depth := max(0.0, -dist)
	minSide := max(min(PanelRect.z, PanelRect.w), 1.0)
	bevel := clamp(min(18.0, minSide*0.30), 6.0, 20.0)
	x := clamp(depth/bevel, 0.0, 1.0)
	rimProfile := 1.0 - sqrt(max(0.0, (2.0-x)*x))
	pull := 0.62 * bevel * rimProfile
	bendDip := -ndir * pull

	dPanel := roundRect(pos-pCenter, pHalf, pRad)
	inNeck := 0.0
	if NeckK > 0.05 && dPanel > -2.0 {
		inNeck = smoothstep(-2.0, 4.0, dPanel)
		bendDip += -ndir * (5.0 * inNeck * smoothstep(0.0, 10.0, depth+4.0))
	}

	// Smooth spectral chromatic dispersion along the curved bevel & meniscus neck.
	bendLen := length(bendDip)
	var glass vec3
	if bendLen > 0.35 {
		sp := bendDip * 0.11
		s0 := backdropSample(pos + bendDip + sp).rgb
		s1 := backdropSample(pos + bendDip + sp*0.5).rgb
		s2 := backdropSample(pos + bendDip).rgb
		s3 := backdropSample(pos + bendDip - sp*0.5).rgb
		s4 := backdropSample(pos + bendDip - sp).rgb
		glass = vec3(
			s0.r*0.52+s1.r*0.33+s2.r*0.15,
			s1.g*0.18+s2.g*0.64+s3.g*0.18,
			s2.b*0.15+s3.b*0.33+s4.b*0.52,
		)
	} else {
		glass = backdropSample(pos + bendDip).rgb
	}
	luma := dot(glass, vec3(0.2126, 0.7152, 0.0722))
	sat := 1.50
	if IsDark > 0.5 {
		sat = 1.44
	}
	glass = max(mix(vec3(luma), glass, sat), vec3(0.0))

	// Uniform optical tint across the popup body (slight thinning only inside the meniscus neck).
	localFrost := mix(Frost, Frost*0.72, inNeck*0.55)
	glass = mix(glass, TintColor.rgb, localFrost)
	if IsDark > 0.5 {
		glass += vec3(glassGrain(pos) * (0.60 / 255.0))
	}

	seamFade := 1.0
	if NeckK > 0.05 {
		seamFade = smoothstep(0.0, 4.0, roundRect(pos-aCenter, aHalf, aRad))
	}
	h := bevelHeight(dist, bevel)
	hx := bevelHeight(evalPopupDist(pos+vec2(eps, 0.0), pCenter, pHalf, pRad, aCenter, aHalf, aRad), bevel) - h
	hy := bevelHeight(evalPopupDist(pos+vec2(0.0, eps), pCenter, pHalf, pRad, aCenter, aHalf, aRad), bevel) - h
	selUnit := clamp(bevel/46.0, 0.28, 0.72)
	nVec := normalize(vec3(-(hx/eps)*40.0*selUnit, -(hy/eps)*40.0*selUnit, 1.0))

	sTopRefl, sInner, sRim, sFresnel, sCaustic, rimShine := 0.03, 0.018, 0.04, 0.02, 0.015, 0.40
	if IsDark > 0.5 {
		sTopRefl, sInner, sRim, sFresnel, sCaustic, rimShine = 0.015, 0.012, 0.04, 0.025, 0.012, 0.28
	}
	glass = applyLiquidBevelLighting(
		glass, pos-pCenter, pHalf, dist, ndir, bevel, selUnit, pxDip, h, nVec.z,
		vec2(0.0, 0.0), 0.0, sTopRefl, 0.0, sInner, sRim, sFresnel, sCaustic, seamFade,
	)
	glass = applyGlisseRim(glass, ndir, depth, pxDip, rimShine, BorderAlpha, IsDark, seamFade)
	glass = clamp(glass, vec3(0.0), vec3(1.0))
	return vec4(glass*mask, mask)
}
`)

var (
	uSelPanelRect    = liquidSelectPopupShader.Uniform("PanelRect")
	uSelAnchorRect   = liquidSelectPopupShader.Uniform("AnchorRect")
	uSelPanelRadius  = liquidSelectPopupShader.Uniform("PanelRadius")
	uSelAnchorRadius = liquidSelectPopupShader.Uniform("AnchorRadius")
	uSelNeckK        = liquidSelectPopupShader.Uniform("NeckK")
	uSelNeckWidth    = liquidSelectPopupShader.Uniform("NeckWidth")
	uSelIsDark       = liquidSelectPopupShader.Uniform("IsDark")
	uSelFrost        = liquidSelectPopupShader.Uniform("Frost")
	uSelBorderAlpha  = liquidSelectPopupShader.Uniform("BorderAlpha")
	uSelTintColor    = liquidSelectPopupShader.Uniform("TintColor")

	liquidSelectValuesPool = sync.Pool{New: func() any { return liquidSelectPopupShader.NewValues() }}
)

// SelectOption describes one selectable choice in a Liquid Glass Select menu.
type SelectOption[T comparable] struct {
	Value    T
	Label    string
	Badge    string
	Disabled bool
}

// SelectProps configures a Liquid Glass Select dropdown.
type SelectProps[T comparable] struct {
	Key         string
	Label       string
	Placeholder string
	Tooltip     string
	Options     []SelectOption[T]
	Selected    *T
	Open        *bool
	Width       float32
	Height      float32
	Kind        Kind
	Accent      ui.Color
	AlignEnd    bool
	Disabled    bool
	OnSelect    func(value T)
}

type (
	selectOpenKey    struct{}
	selectBridgeKey  struct{}
	selectChevronKey struct{}
)

type selectLocalState struct {
	open       bool
	closing    bool
	wasShown   bool
	openProg   float32
	bridgeProg float32
	lastExtSet bool
}

func SelectTriggerOpts() LiquidButtonOpts {
	return LiquidButtonOpts{HoverScale: 1.028, PressScale: 0.965, Wobble: 0.018, MaxGrowPx: 3.0}
}

func animOrJump(e ui.Element, key any, target float32, anim ui.Animation, immediate bool) float32 {
	if immediate {
		return e.Jump(key, target)
	}
	return e.AnimateTo(key, target, anim)
}

// Select renders a Liquid Glass dropdown built on MyGo's accessible ui.SelectBaseOpen.
func Select[T comparable](c *ui.Context, props SelectProps[T]) bool {
	if props.Selected == nil {
		return false
	}
	w, h := props.Width, props.Height
	if w <= 0 {
		w = 132
	}
	if h <= 0 {
		h = 28
	}
	inks := props.Kind.Inks()
	accent := props.Accent
	if accent.A == 0 {
		accent = inks.Accent
	}
	reduceMotion := c.Preferences().ReduceMotion
	const popupGap, panelCorner float32 = 8, 18

	changed := false
	wrap := ui.Box(c.Key(props.Key + "-wrap")).Shrink(0)
	st := ui.Local(wrap, "glass-select-state", func() selectLocalState { return selectLocalState{} })

	// Allow caller to force-close externally.
	if props.Open != nil && !*props.Open && st.lastExtSet && st.open && !st.closing {
		if reduceMotion || st.openProg <= 0.04 {
			st.open, st.closing, st.wasShown = false, false, false
		} else {
			st.closing = true
		}
	}

	// Keep popup mounted during reverse liquid-retraction unless ReduceMotion is active.
	if !st.open && st.wasShown {
		if !st.closing && !reduceMotion && st.openProg > 0.04 {
			st.open, st.closing = true, true
		} else {
			st.closing, st.wasShown = false, false
		}
	}

	wrap.Children(func() {
		sel := ui.SelectBaseOpen(c.Key(props.Key), props.Selected, &st.open)
		if st.closing && sel.Trigger.Clicked() {
			st.closing, st.open = false, true
		}
		if props.Disabled {
			sel.Trigger.Disabled(true)
			st.open, st.closing = false, false
		}

		isActivelyOpen := st.open && !st.closing
		openTarget, openAnim := float32(0), SpringSelectClose
		if isActivelyOpen {
			openTarget, openAnim = 1, SpringSelectOpen
		}
		st.openProg = clamp32(animOrJump(sel.Trigger, selectOpenKey{}, openTarget, openAnim, reduceMotion), 0, 1.05)

		bridgeTarget, bridgeAnim := float32(0), SpringNeckSnap
		if !reduceMotion {
			if isActivelyOpen && st.openProg > 0.01 && st.openProg < 0.44 {
				bridgeTarget, bridgeAnim = 1.0, SpringNeckAttach
			} else if st.closing && st.openProg > 0.12 && st.openProg < 0.58 {
				bridgeTarget, bridgeAnim = 0.68, SpringNeckAttach
			}
		}
		bridge := clamp32(animOrJump(sel.Trigger, selectBridgeKey{}, bridgeTarget, bridgeAnim, reduceMotion), 0, 1)
		st.bridgeProg = bridge

		if st.closing && st.openProg <= 0.02 {
			st.open, st.closing, st.wasShown, isActivelyOpen = false, false, false, false
			st.openProg = sel.Trigger.Jump(selectOpenKey{}, 0)
			st.bridgeProg = sel.Trigger.Jump(selectBridgeKey{}, 0)
		}

		var chevTarget float32
		if isActivelyOpen {
			chevTarget = 180
		}
		chevDeg := animOrJump(sel.Trigger, selectChevronKey{}, chevTarget, SpringSelectChevron, reduceMotion)

		currentLabel := props.Placeholder
		for _, opt := range props.Options {
			if opt.Value == *props.Selected {
				currentLabel = opt.Label
				break
			}
		}

		trigBg, trigBorder := ui.RGBA(255, 255, 255, 0.78), ui.RGBA(15, 23, 42, 0.10)
		if props.Kind == KindDark {
			trigBg, trigBorder = ui.RGBA(255, 255, 255, 0.065), ui.RGBA(255, 255, 255, 0.10)
		}
		trig := sel.Trigger
		trig.Width(w).Height(h).Padding(0, 10, 0, 12).Gap(6).
			Radius(10).AlignItems(ui.Center).
			Background(trigBg).Border(1, trigBorder).
			Label(props.Label).Cursor(ui.CursorPointer)
		if isActivelyOpen {
			trig.Border(1, inks.AccentBorder)
		} else if trig.Hovered() {
			if props.Kind == KindDark {
				trig.Background(ui.RGBA(255, 255, 255, 0.11)).Border(1, ui.RGBA(255, 255, 255, 0.16))
			} else {
				trig.Background(ui.RGBA(255, 255, 255, 0.95)).Border(1, ui.RGBA(15, 23, 42, 0.16))
			}
		}
		trig.Transition(ui.ElementTransition{Colors: true, Animation: &AnimColorFade})
		if props.Tooltip != "" {
			trig.Tooltip(props.Tooltip)
		}
		if props.Disabled {
			trig.Opacity(0.45).Cursor(ui.CursorDefault)
		}
		if !isActivelyOpen && !st.closing && !props.Disabled {
			ApplyLiquidButton(trig, SelectTriggerOpts())
		} else if !reduceMotion && bridge > 0.01 {
			trig.Translate(0, 1.5*bridge)
		}

		chevCol := inks.Secondary
		if isActivelyOpen || trig.Hovered() || trig.Pressed() {
			chevCol = inks.Accent
		}
		trig.Children(func() {
			ui.Text(c, currentLabel).FontSize(12).FontWeight(600).TextColor(inks.Primary).SingleLine().Grow(1)
			ui.Icon(c, icons.ChevronDown.For(isActivelyOpen || trig.Pressed())).
				Size(13, 13).Shrink(0).TextColor(chevCol).Rotate(chevDeg).ContentTransition(ContentIcon)
		})

		panel := sel.Popup(func(panel ui.Element) {
			if props.AlignEnd {
				panel.AttachTo(trig, ui.AnchorBottomEnd, ui.AnchorTopEnd)
			}
			at, _ := panel.AttachedAnchors()
			dir := float32(1)
			if at == ui.AnchorTopStart || at == ui.AnchorTop || at == ui.AnchorTopEnd {
				dir = -1
			}
			panel.Margin(popupGap, 0, 0, 0).MinWidth(max(w, trig.Bounds().W)).
				Padding(5).Gap(2).Radius(panelCorner).IgnoreInput(st.closing)

			pKind, pOpen, pBridge, pDir, pClosing := props.Kind, clamp32(st.openProg, 0, 1), bridge, dir, st.closing
			trigW, trigH := trig.Bounds().W, trig.Bounds().H
			if trigW <= 1 {
				trigW = w
			}
			if trigH <= 1 {
				trigH = h
			}
			panel.Draw(func(pt *ui.Painter, r ui.Rect) {
				if r.W > 1 && r.H > 1 && pOpen > 0.005 {
					drawSelectPopupGlass(pt, r, trigW, trigH, popupGap, panelCorner, pDir, pOpen, pBridge, pKind)
				}
			})

			highlightFill := ui.RGBA(15, 23, 42, 0.08)
			if props.Kind == KindDark {
				highlightFill = ui.RGBA(255, 255, 255, 0.13)
			}
			listOpacity := float32(1)
			if pClosing {
				listOpacity = smoothstep32(0.45, 0.90, pOpen)
			}

			lensScope := "glass-select-hl-" + props.Key
			for i, opt := range props.Options {
				item := sel.Item(opt.Value)
				isSelected := opt.Value == *props.Selected
				isHL := item.Highlighted()

				item.Height(32).Padding(0, 10, 0, 10).Gap(8).Radius(12).AlignItems(ui.Center).Label(opt.Label)
				if opt.Disabled {
					item.Disabled(true).Opacity(0.40).Cursor(ui.CursorDefault)
				} else {
					item.Cursor(ui.CursorPointer)
				}

				itemAlpha := listOpacity
				var itemY float32
				if !reduceMotion && !pClosing {
					start := 0.10 + float32(min(i, 6))*0.06
					inT := smoothstep32(start, min(start+0.34, 0.96), pOpen)
					itemAlpha *= inT
					itemY = pDir * (1.0 - inT) * 4.0
				}
				if itemAlpha < 0.999 {
					item.Opacity(itemAlpha)
				}
				if math.Abs(float64(itemY)) > 0.05 {
					item.Translate(0, itemY)
				}
				item.Transition(ui.ElementTransition{Colors: true, Animation: &AnimColorFade})

				weight := 500
				if isSelected {
					weight = 600
				}
				item.Children(func() {
					if isHL && !opt.Disabled {
						SlidingSoftLens(c, lensScope, 12, highlightFill)
					}
					ui.Text(c, opt.Label).FontSize(12.5).FontWeight(weight).TextColor(inks.Primary).SingleLine().Grow(1)
					if opt.Badge != "" && !isSelected {
						ui.Text(c, opt.Badge).FontSize(10.5).FontWeight(500).TextColor(inks.Secondary).SingleLine().Shrink(0)
					}
					if isSelected {
						ui.Icon(c, icons.CheckMark.Active).Size(13.5, 13.5).Shrink(0).TextColor(accent)
					}
				})
			}
		})

		if trig.Changed() {
			changed = true
			if props.OnSelect != nil {
				props.OnSelect(*props.Selected)
			}
		}
		if panel.Valid() {
			st.wasShown = true
		}
		if props.Open != nil {
			*props.Open = st.open && !st.closing
			st.lastExtSet = *props.Open
		}
	})
	return changed
}

func drawSelectPopupGlass(pt *ui.Painter, r ui.Rect, trigW, trigH, gap, cornerR, dir, openProg, bridge float32, kind Kind) {
	t := clamp32(openProg, 0, 1)
	curW := lerp32(min(trigW*0.92, r.W), r.W, smoothstep32(0, 1, t))
	curH := lerp32(min(trigH*0.85, r.H), r.H, t)
	curX := r.X + (r.W-curW)*0.5
	neckPull := float32(4.0) * bridge

	var curY float32
	if dir > 0 {
		nearEdge := lerp32(r.Y-gap, r.Y-neckPull, smoothstep32(0, 0.38, t))
		farEdge := lerp32(r.Y-gap+curH, r.Y+r.H, t)
		curY, curH = nearEdge, max(farEdge-nearEdge, 8)
	} else {
		nearEdge := lerp32(r.Y+r.H+gap, r.Y+r.H+neckPull, smoothstep32(0, 0.38, t))
		farEdge := lerp32(r.Y+r.H+gap-curH, r.Y, t)
		curY, curH = farEdge, max(nearEdge-farEdge, 8)
	}

	animRect := ui.Rect{X: curX, Y: curY, W: curW, H: curH}
	dynRad := min(lerp32(cornerR, cornerR*1.45, bridge), min(curW, curH)*0.5)

	if pt.Preferences().ReduceTransparency {
		tint := ui.Hex("#FFFFFF")
		if kind == KindDark {
			tint = ui.Hex("#1A1B1F")
		}
		pt.Shadow(animRect, dynRad, 0, 10, 26, 0, ui.RGBA(0, 0, 0, 0.14*t))
		pt.Fill(animRect, tint.Alpha(0.96*t), dynRad)
		pt.Stroke(animRect, ui.RGBA(0, 0, 0, 0.14*t), dynRad, 1)
		return
	}

	if shadowAlpha := smoothstep32(0.08, 0.65, t); shadowAlpha > 0.01 {
		if kind == KindDark {
			pt.Shadow(animRect, dynRad, 0, 14, 34, 0, ui.RGBA(0, 0, 0, 0.24*shadowAlpha))
			pt.Shadow(animRect, dynRad, 0, 4, 12, 0, ui.RGBA(0, 0, 0, 0.16*shadowAlpha))
		} else {
			pt.Shadow(animRect, dynRad, 0, 12, 30, 0, ui.RGBA(0, 0, 0, 0.09*shadowAlpha))
			pt.Shadow(animRect, dynRad, 0, 3, 10, 0, ui.RGBA(0, 0, 0, 0.05*shadowAlpha))
		}
	}

	shaderBox := animRect
	anchorX := r.X + (r.W-trigW)*0.5
	var anchorAbs ui.Rect
	if dir > 0 {
		triggerBottom := r.Y - gap
		anchorAbs = ui.Rect{X: anchorX, Y: triggerBottom - trigH, W: trigW, H: trigH}
		if bridge > 0.01 && shaderBox.Y > triggerBottom {
			shaderBox.H += shaderBox.Y - triggerBottom
			shaderBox.Y = triggerBottom
		}
	} else {
		triggerTop := r.Y + r.H + gap
		anchorAbs = ui.Rect{X: anchorX, Y: triggerTop, W: trigW, H: trigH}
		if bridge > 0.01 && shaderBox.Y+shaderBox.H < triggerTop {
			shaderBox.H = triggerTop - shaderBox.Y
		}
	}

	neckK := float32(22.0) * bridge * smoothstep32(0.02, 0.25, t)
	neckW := max(trigW*lerp32(0.24, 0.56, bridge), trigH*0.75)

	isDark, tint, frost, borderAlpha := float32(0), ui.RGB(251, 252, 254), float32(0.62), float32(0.06)
	if kind == KindDark {
		isDark, tint, frost, borderAlpha = 1, ui.RGB(24, 25, 30), 0.64, 0.08
	}

	vals := liquidSelectValuesPool.Get().(*shader.Values)
	defer liquidSelectValuesPool.Put(vals)
	vals.Vec4(uSelPanelRect, animRect.X-shaderBox.X, animRect.Y-shaderBox.Y, animRect.W, animRect.H)
	vals.Vec4(uSelAnchorRect, anchorAbs.X-shaderBox.X, anchorAbs.Y-shaderBox.Y, anchorAbs.W, anchorAbs.H)
	vals.Float(uSelPanelRadius, dynRad)
	vals.Float(uSelAnchorRadius, 10)
	vals.Float(uSelNeckK, neckK)
	vals.Float(uSelNeckWidth, neckW)
	vals.Float(uSelIsDark, isDark)
	vals.Float(uSelFrost, frost)
	vals.Float(uSelBorderAlpha, borderAlpha)
	vals.Color(uSelTintColor, tint)

	liquidSelectPopupShader.Draw(pt, shaderBox, shader.Options{BackdropBlur: 6.0, Values: vals})
}

func lerp32(a, b, t float32) float32 { return a + (b-a)*t }

func smoothstep32(edge0, edge1, x float32) float32 {
	if edge1 <= edge0 {
		if x >= edge1 {
			return 1
		}
		return 0
	}
	t := clamp32((x-edge0)/(edge1-edge0), 0, 1)
	return t * t * (3 - 2*t)
}
