package glasswork

import (
	"math"
	"time"

	"github.com/egoist/mygo/ui"
)

func springAnim(ms int, bounce float64, oklab, nonMotion bool) ui.Animation {
	return ui.Animation{
		Spring:    ui.SpringOptions{Duration: time.Duration(ms) * time.Millisecond, Bounce: bounce},
		Oklab:     oklab,
		NonMotion: nonMotion,
	}
}

// Physical spring presets calibrated with Apple's Fluid Interfaces timing
// (critically damped by default, subtle bounce reserved for tactile/momentum actions).
var (
	SpringSnap        = springAnim(180, 0, false, false)
	SpringPress       = springAnim(210, 0.22, false, false)
	SpringSlide       = springAnim(220, 0.12, true, false)
	SpringToolbar     = springAnim(200, 0, true, false)
	SpringPanel       = springAnim(240, 0, true, false)
	SpringCursor      = springAnim(180, 0, false, false)
	SpringGlowRise    = springAnim(150, 0.12, false, true)
	SpringGlowFade    = springAnim(280, 0, false, true)
	SpringGlowSpread  = springAnim(240, 0, false, true)
	SpringPullFollow  = springAnim(110, 0, false, false)
	SpringPullRelease = springAnim(340, 0.32, false, false)
	SpringContent     = springAnim(220, 0, false, false)

	// Out-of-phase hover swell springs (omega=26/zeta=0.62 vs omega=19/zeta=0.52) for droplet wobble.
	SpringHoverX = ui.Animation{Spring: ui.SpringOptions{Mass: 1, Stiffness: 676, Damping: 32.24}}
	SpringHoverY = ui.Animation{Spring: ui.SpringOptions{Mass: 1, Stiffness: 361, Damping: 19.76}}

	AnimColorFade = ui.Animation{
		Duration:  115 * time.Millisecond,
		Ease:      ui.EaseOut,
		Oklab:     true,
		NonMotion: true,
	}

	ContentIcon        = ui.ContentTransition{Animation: &SpringContent}
	ContentNumeric     = ui.ContentTransition{Numeric: true, Animation: &SpringContent}
	ContentNumericDown = ui.ContentTransition{Numeric: true, Down: true, Animation: &SpringContent}
)

// LensMatch identifies a shared sliding liquid-glass selection pill within a scope.
type LensMatch struct {
	Scope string
}

// LiquidButtonOpts tunes liquid droplet wobble and gel-pull stretch on interactive glass controls.
type LiquidButtonOpts struct {
	HoverScale float32
	PressScale float32
	Wobble     float32
	MaxGrowPx  float32
	Pull       bool
}

func PrimaryButtonOpts() LiquidButtonOpts {
	return LiquidButtonOpts{HoverScale: 1.035, PressScale: 1.055, Wobble: 0.028, MaxGrowPx: 5.5, Pull: true}
}

func CompactButtonOpts() LiquidButtonOpts {
	return LiquidButtonOpts{HoverScale: 1.03, PressScale: 0.93, Wobble: 0.018, MaxGrowPx: 2.5}
}

func CardHoverOpts() LiquidButtonOpts {
	return LiquidButtonOpts{HoverScale: 1.022, PressScale: 0.975, Wobble: 0.014, MaxGrowPx: 4.5}
}

type pullAnchorState struct {
	wasPressed   bool
	downX, downY float32
}

type (
	liquidKeyX     struct{}
	liquidKeyY     struct{}
	liquidKeyScale struct{}
	liquidPullX    struct{}
	liquidPullY    struct{}
	liquidStretchX struct{}
	liquidStretchY struct{}
)

// computePullStretch translates pointer drag delta into rubberbanded displacement
// and volume-preserving anisotropic gel stretch.
func computePullStretch(dx, dy, boxW, boxH float32) (tx, ty, sx, sy float32) {
	boxW, boxH = max(float32(8), boxW), max(float32(8), boxH)
	longer := max(boxW, boxH)
	limit, stretchMax := min(float32(10.0), 3.0+0.04*longer), float32(0.11)
	if longer <= 72 {
		limit, stretchMax = 4.0+0.15*longer, 0.18
	}

	tx = rubberBandPull(dx, limit)
	ty = rubberBandPull(dy, limit)
	ex := min(stretchMax, float32(math.Abs(float64(tx)))/boxW*0.55)
	ey := min(stretchMax, float32(math.Abs(float64(ty)))/boxH*0.55)
	sx = (1.0 + ex) / float32(math.Sqrt(float64(1.0+ey)))
	sy = (1.0 + ey) / float32(math.Sqrt(float64(1.0+ex)))
	return tx, ty, sx, sy
}

func rubberBandPull(offset, limit float32) float32 {
	if limit <= 0 || offset == 0 {
		return 0
	}
	const resistance = 0.55
	sign := float32(1)
	a := offset
	if a < 0 {
		sign, a = -1, -a
	}
	return sign * (a * limit * resistance) / (limit + resistance*a)
}

// ApplyLiquidButton attaches droplet hover wobble, press spring response, and optional gel-pull stretch.
func ApplyLiquidButton(e ui.Element, opts LiquidButtonOpts) {
	if opts.MaxGrowPx <= 0 {
		opts.MaxGrowPx = 5.0
	}
	b := e.Bounds()
	if b.W <= 1 || b.H <= 1 {
		return
	}
	w, h := max(float32(24), b.W), max(float32(20), b.H)
	maxUniform := min(1.0+(2.0*opts.MaxGrowPx)/w, 1.0+(2.0*opts.MaxGrowPx)/h)

	hovered, pressed := e.Hovered(), e.Pressed()
	var hovTarget float32
	if hovered {
		hovTarget = 1
	}
	wx := e.AnimateTo(liquidKeyX{}, hovTarget, SpringHoverX)
	wy := e.AnimateTo(liquidKeyY{}, hovTarget, SpringHoverY)

	baseTarget := float32(1.0)
	if pressed {
		if opts.PressScale > 1.0 {
			baseTarget = min(opts.PressScale, maxUniform)
		} else if opts.PressScale > 0 {
			baseTarget = opts.PressScale
		}
	} else if hovered && opts.HoverScale > 0 {
		baseTarget = min(opts.HoverScale, maxUniform)
	}
	baseScale := e.AnimateTo(liquidKeyScale{}, baseTarget, SpringPress)

	sx := baseScale * clamp32(1.0+opts.Wobble*(wx-hovTarget), 0.94, 1.06)
	sy := baseScale * clamp32(1.0+opts.Wobble*(wy-hovTarget), 0.94, 1.06)
	var tx, ty float32

	if opts.Pull {
		anchor := ui.Local(e, "liquid-pull-anchor", func() pullAnchorState { return pullAnchorState{} })
		px, py, hasPt := e.PointerPosition()
		var goalTX, goalTY float32
		goalSX, goalSY := float32(1), float32(1)
		anim := SpringPullRelease

		if pressed && hasPt {
			if !anchor.wasPressed {
				anchor.wasPressed = true
				anchor.downX, anchor.downY = px, py
			}
			goalTX, goalTY, goalSX, goalSY = computePullStretch(px-anchor.downX, py-anchor.downY, w, h)
			anim = SpringPullFollow
		} else {
			anchor.wasPressed = false
		}

		tx = e.AnimateTo(liquidPullX{}, goalTX, anim)
		ty = e.AnimateTo(liquidPullY{}, goalTY, anim)
		sx *= e.AnimateTo(liquidStretchX{}, goalSX, anim)
		sy *= e.AnimateTo(liquidStretchY{}, goalSY, anim)
	}

	if math.Abs(float64(sx-1)) > 0.0005 || math.Abs(float64(sy-1)) > 0.0005 {
		e.Scale(sx, sy)
	}
	if math.Abs(float64(tx)) > 0.05 || math.Abs(float64(ty)) > 0.05 {
		e.Translate(tx, ty)
	}
}

// PanelTransition returns an asymmetric, flicker-free enter/exit transition for drawers and sheets.
func PanelTransition(enterX, enterY float32) ui.ElementTransition {
	anim := SpringPanel
	return ui.ElementTransition{
		Animation:    &anim,
		ExitDuration: 100 * time.Millisecond,
		ExitEase:     ui.EaseOut,
		Enter:        &ui.Motion{X: enterX, Y: enterY, Scale: 0.97},
		Exit:         &ui.Motion{X: enterX * 0.5, Y: enterY * 0.5, Scale: 0.98},
	}
}

// ToolbarAppearTransition returns a zero-flicker fade+rise entrance for capture toolbars & HUDs.
func ToolbarAppearTransition(enterY float32) ui.ElementTransition {
	anim := SpringToolbar
	return ui.ElementTransition{
		Animation:    &anim,
		ExitDuration: 85 * time.Millisecond,
		ExitEase:     ui.EaseOut,
		Enter:        &ui.Motion{Y: enterY},
		Exit:         &ui.Motion{Y: enterY * 0.5},
	}
}

// MorphBarTransition smoothly positions and reveals a floating secondary tool bar.
func MorphBarTransition(enterY float32) ui.ElementTransition {
	anim := SpringToolbar
	return ui.ElementTransition{
		Position:     true,
		Animation:    &anim,
		ExitDuration: 95 * time.Millisecond,
		ExitEase:     ui.EaseOut,
		Enter:        &ui.Motion{Y: enterY},
		Exit:         &ui.Motion{Y: enterY * 0.5},
	}
}

func slidingLensBox(c *ui.Context, scope string, radius float32) ui.Element {
	anim := SpringSlide
	return ui.Box(c).
		Absolute().Fill().PassThrough().ZIndex(-1).
		Radius(radius).
		Transition(ui.ElementTransition{
			Animation: &anim,
			Match:     LensMatch{Scope: scope},
		})
}

func SlidingLens(c *ui.Context, scope string, radius float32, accent ui.Color) {
	surf := Tinted(accent)
	surf.Shadow = false
	slidingLensBox(c, scope, radius).Material(surf)
}

func SlidingSoftLens(c *ui.Context, scope string, radius float32, fill ui.Color) {
	SlidingAccentLens(c, scope, radius, fill, ui.Color{})
}

func SlidingAccentLens(c *ui.Context, scope string, radius float32, fill, border ui.Color) {
	b := slidingLensBox(c, scope, radius).Background(fill)
	if border.A > 0 {
		b.Border(1, border)
	}
}

// SlidingSegmentLens paints a Glisse / macOS Tahoe elevated segmented-control thumb
// (crisp white elevated pill in light mode; frosted neutral pill with subtle edge in dark mode).
func SlidingSegmentLens(c *ui.Context, scope string, radius float32, dark bool) {
	slidingLensBox(c, scope, radius).Draw(func(pt *ui.Painter, r ui.Rect) {
		rad := min(radius, min(r.W, r.H)*0.5)
		if dark {
			pt.Shadow(r, rad, 0, 1, 4, 0, ui.RGBA(0, 0, 0, 0.28))
			pt.Fill(r, ui.RGBA(255, 255, 255, 0.16), rad)
			pt.Stroke(r, ui.RGBA(255, 255, 255, 0.12), rad, 1)
			return
		}
		pt.Shadow(r, rad, 0, 1, 4, 0, ui.RGBA(0, 0, 0, 0.10))
		pt.Shadow(r, rad, 0, 0.5, 1.5, 0, ui.RGBA(0, 0, 0, 0.06))
		pt.Fill(r, ui.Hex("#FFFFFF"), rad)
		pt.Stroke(r, ui.RGBA(0, 0, 0, 0.05), rad, 1)
	})
}

func SlidingRingLens(c *ui.Context, scope string, radius float32, stroke ui.Color) {
	slidingLensBox(c, scope, radius).Border(2, stroke)
}

// StaggeredEnterTransition returns a brisk cascading entrance for list/history cards.
func StaggeredEnterTransition(index int) ui.ElementTransition {
	anim := SpringPanel
	anim.Delay = time.Duration(min(index, 5)) * 18 * time.Millisecond
	return ui.ElementTransition{
		Animation: &anim,
		ExitDelay: -1,
		Enter:     &ui.Motion{Y: 8, Scale: 0.97},
	}
}
