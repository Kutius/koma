package app

import (
	"math"
	"time"

	"github.com/egoist/mygo/ui"

	"koma/internal/glasswork"
)

const (
	translateShimmerPeriod  = 1650 * time.Millisecond
	translateProgressPeriod = 1900 * time.Millisecond
	translateAuraPeriod     = 3400 * time.Millisecond
)

func translatePhaseColors(inks glasswork.InkColors, thinking bool) (primary, secondary ui.Color) {
	if thinking {
		// Subtle iris-violet optical tint while a reasoning model is actively thinking.
		return ui.Hex("#818CF8"), ui.Hex("#6366F1")
	}
	return inks.Accent, ui.Hex("#5B95FF")
}

// renderTranslateBreathingDot paints a tiny 8x8 optical status indicator with a
// calm concentric halo while waiting for or streaming LLM translations.
// Strictly static (zero timer ticks) when ReduceMotion is enabled.
func renderTranslateBreathingDot(c *ui.Context, key string, inks glasswork.InkColors, thinking bool) {
	dot := ui.Box(c.Key(key)).Size(10, 10).Shrink(0)
	dot.Draw(func(pt *ui.Painter, r ui.Rect) {
		col, _ := translatePhaseColors(inks, thinking)
		cx, cy := r.X+r.W*0.5, r.Y+r.H*0.5
		if pt.Preferences().ReduceMotion {
			pt.Fill(ui.Rect{X: cx - 3, Y: cy - 3, W: 6, H: 6}, col, 3)
			return
		}
		t := float64(time.Now().UnixMilli()) / 1400.0
		breath := float32(0.5 + 0.5*math.Sin(t*2.0*math.Pi))
		haloR := 3.2 + 2.2*breath
		pt.Fill(ui.Rect{X: cx - haloR, Y: cy - haloR, W: haloR * 2, H: haloR * 2}, col.Alpha(0.32*(1.0-breath*0.55)), haloR)
		coreR := float32(2.6 + 0.4*breath)
		pt.Fill(ui.Rect{X: cx - coreR, Y: cy - coreR, W: coreR * 2, H: coreR * 2}, col, coreR)
		pt.After(33 * time.Millisecond)
	})
}

// renderTranslateProgressBar paints a whisper-thin 2.5px luminous progress hairline.
// progress <= 0 renders an indeterminate Oklab comet sweep; progress > 0 renders a
// determinate fill bar with a softly lit leading edge.
func renderTranslateProgressBar(c *ui.Context, key string, inks glasswork.InkColors, progress float32, thinking bool) {
	bar := ui.Box(c.Key(key)).Height(2.5).Shrink(0)
	bar.Draw(func(pt *ui.Painter, r ui.Rect) {
		if r.W < 8 {
			return
		}
		primary, secondary := translatePhaseColors(inks, thinking)
		pt.Fill(r, inks.Hairline, 0)

		reduceMotion := pt.Preferences().ReduceMotion
		if progress > 0 {
			frac := clamp32(progress, 0.08, 1.0)
			fillW := r.W * frac
			fillR := ui.Rect{X: r.X, Y: r.Y, W: fillW, H: r.H}
			if reduceMotion {
				pt.Fill(fillR, primary, 1.25)
				return
			}
			t := float64(time.Now().UnixMilli()) / float64(translateShimmerPeriod.Milliseconds())
			pulse := float32(0.5 + 0.5*math.Sin(t*2.0*math.Pi))
			pt.FillGradient(fillR, ui.LinearGradient{
				Angle: 90,
				Oklab: true,
				Stops: []ui.GradientStop{
					{Color: primary.Alpha(0.72), At: 0},
					{Color: secondary.Alpha(0.95), At: 0.78},
					{Color: ui.Hex("#FFFFFF").Alpha(0.75 + 0.20*pulse), At: 1},
				},
			}, 1.25)
			pt.After(33 * time.Millisecond)
			return
		}

		// Indeterminate waiting / thinking comet
		if reduceMotion {
			segW := r.W * 0.36
			pt.Fill(ui.Rect{X: r.X + (r.W-segW)*0.5, Y: r.Y, W: segW, H: r.H}, primary.Alpha(0.72), 1.25)
			return
		}
		cycle := math.Mod(float64(time.Now().UnixMilli())/float64(translateProgressPeriod.Milliseconds()), 1.0)
		// Smooth ping-pong cosine easing across the track
		pos := float32(0.5 - 0.5*math.Cos(cycle*2.0*math.Pi))
		cometW := clamp32(r.W*0.36, 48, 160)
		cx := r.X - cometW*0.15 + pos*(r.W-cometW*0.70)
		cometR := ui.Rect{X: max(r.X, cx), Y: r.Y, W: min(r.X+r.W, cx+cometW) - max(r.X, cx), H: r.H}
		if cometR.W > 2 {
			pt.FillGradient(cometR, ui.LinearGradient{
				Angle: 90,
				Oklab: true,
				Stops: []ui.GradientStop{
					{Color: ui.Transparent, At: 0},
					{Color: primary.Alpha(0.85), At: 0.42},
					{Color: ui.Hex("#FFFFFF").Alpha(0.90), At: 0.56},
					{Color: secondary.Alpha(0.78), At: 0.72},
					{Color: ui.Transparent, At: 1},
				},
			}, 1.25)
		}
		pt.After(33 * time.Millisecond)
	})
}

// renderTranslateShimmerBar renders a rounded skeleton placeholder pill with a calm
// staggered diagonal Oklab shimmer sweep while waiting for LLM tokens.
func renderTranslateShimmerBar(c *ui.Context, key string, w, h float32, inks glasswork.InkColors, phaseOffset float64) {
	box := ui.Box(c.Key(key)).Height(h).Width(w).Radius(h * 0.5)
	box.Draw(func(pt *ui.Painter, r ui.Rect) {
		rad := r.H * 0.5
		pt.Fill(r, inks.Hover, rad)
		if pt.Preferences().ReduceMotion || r.W < 12 {
			return
		}
		cycle := math.Mod(float64(time.Now().UnixMilli())/float64(translateShimmerPeriod.Milliseconds())-phaseOffset, 1.0)
		if cycle < 0 {
			cycle += 1.0
		}
		// Smooth ease-in-out sweep across [-0.30 .. 1.30]
		s := float32(cycle * cycle * (3 - 2*cycle))
		center := -0.28 + s*1.56
		const halfW float32 = 0.28
		p0, p4 := clamp32(center-halfW, 0, 1), clamp32(center+halfW, 0, 1)
		if p4 > p0+0.01 {
			sheen := inks.Accent.Alpha(0.22)
			peak := ui.Hex("#FFFFFF").Alpha(0.26)
			if inks.Primary.R < 80 {
				// Light glass surface: crisp subtle sapphire-white gloss
				sheen = inks.Accent.Alpha(0.16)
				peak = ui.Hex("#FFFFFF").Alpha(0.58)
			}
			pt.FillGradient(r, ui.LinearGradient{
				Angle: 105,
				Oklab: true,
				Stops: []ui.GradientStop{
					{Color: ui.Transparent, At: p0},
					{Color: sheen, At: clamp32(center-halfW*0.42, 0, 1)},
					{Color: peak, At: clamp32(center, 0, 1)},
					{Color: sheen, At: clamp32(center+halfW*0.42, 0, 1)},
					{Color: ui.Transparent, At: p4},
				},
			}, rad)
		}
		pt.After(33 * time.Millisecond)
	})
}

// drawTranslateWaitingAura paints a whisper-quiet ambient optical shimmer over the
// selection region while waiting for a slow/thinking LLM's first token in InPlace mode,
// keeping the original screenshot completely legible underneath.
func drawTranslateWaitingAura(pt *ui.Painter, regionDip ui.Rect, darkBg, thinking, reduceMotion bool, startedAt time.Time) {
	if regionDip.W < 8 || regionDip.H < 8 {
		return
	}
	primary := ui.Hex("#2667F5")
	secondary := ui.Hex("#5B95FF")
	if thinking {
		primary = ui.Hex("#6366F1")
		secondary = ui.Hex("#A5B4FC")
	}

	innerR := ui.Rect{
		X: regionDip.X + 1.5,
		Y: regionDip.Y + 1.5,
		W: max(0, regionDip.W-3),
		H: max(0, regionDip.H-3),
	}
	if reduceMotion {
		pt.Stroke(innerR, secondary.Alpha(0.30), 2, 1.5)
		return
	}

	if startedAt.IsZero() {
		startedAt = time.Now()
	}
	cycle := float64(time.Since(startedAt)) / float64(translateAuraPeriod)
	angle := cycle * 2.0 * math.Pi
	breath := float32(0.5 + 0.5*math.Sin(angle))

	// Subtle diagonal pearlescent light sweep (ultra-low opacity so original text stays crisp)
	sweepPhase := float32(math.Mod(cycle, 1.0))
	smooth := sweepPhase * sweepPhase * (3 - 2*sweepPhase)
	center := -0.20 + smooth*1.40
	const halfW float32 = 0.20
	peak := float32(0.085)
	if darkBg {
		peak = 0.115
	}
	s0, s4 := clamp32(center-halfW, 0, 1), clamp32(center+halfW, 0, 1)
	if s4 > s0+0.01 {
		pt.FillGradient(regionDip, ui.LinearGradient{
			Angle: 120,
			Oklab: true,
			Stops: []ui.GradientStop{
				{Color: ui.Transparent, At: s0},
				{Color: primary.Alpha(peak * 0.45), At: clamp32(center-halfW*0.40, 0, 1)},
				{Color: secondary.Alpha(peak), At: clamp32(center, 0, 1)},
				{Color: primary.Alpha(peak * 0.45), At: clamp32(center+halfW*0.40, 0, 1)},
				{Color: ui.Transparent, At: s4},
			},
		}, 0)
	}

	rimAlpha := 0.16 + 0.16*breath
	pt.Stroke(innerR, primary.Alpha(rimAlpha*0.55), 3, 2.5)
	pt.Stroke(innerR, secondary.Alpha(rimAlpha*0.85), 2, 1.0)
	pt.After(20 * time.Millisecond)
}

// drawInPlaceProgressHairline draws a crisp 2.5px luminous progress bar along the top
// edge of the selection region while InPlace translation is connecting, thinking, or streaming.
func drawInPlaceProgressHairline(pt *ui.Painter, regionDip ui.Rect, progress float32, darkBg, thinking, reduceMotion bool, startedAt time.Time) {
	if regionDip.W < 16 || regionDip.H < 12 {
		return
	}
	track := ui.Rect{X: regionDip.X, Y: regionDip.Y, W: regionDip.W, H: 2.5}
	primary := ui.Hex("#2667F5")
	secondary := ui.Hex("#60A5FA")
	if thinking {
		primary = ui.Hex("#6366F1")
		secondary = ui.Hex("#A5B4FC")
	}
	trackBg := ui.RGBA(0, 0, 0, 0.10)
	if darkBg {
		trackBg = ui.RGBA(255, 255, 255, 0.12)
	}
	pt.Fill(track, trackBg, 0)

	if progress > 0 {
		frac := clamp32(progress, 0.06, 1.0)
		fillR := ui.Rect{X: track.X, Y: track.Y, W: track.W * frac, H: track.H}
		if reduceMotion {
			pt.Fill(fillR, primary, 1.25)
			return
		}
		pt.FillGradient(fillR, ui.LinearGradient{
			Angle: 90,
			Oklab: true,
			Stops: []ui.GradientStop{
				{Color: primary.Alpha(0.85), At: 0},
				{Color: secondary, At: 0.85},
				{Color: ui.Hex("#FFFFFF").Alpha(0.92), At: 1},
			},
		}, 1.25)
		pt.After(33 * time.Millisecond)
		return
	}

	if reduceMotion {
		segW := track.W * 0.32
		pt.Fill(ui.Rect{X: track.X + (track.W-segW)*0.5, Y: track.Y, W: segW, H: track.H}, primary.Alpha(0.82), 1.25)
		return
	}
	if startedAt.IsZero() {
		startedAt = time.Now()
	}
	cycle := math.Mod(float64(time.Since(startedAt))/float64(translateProgressPeriod), 1.0)
	pos := float32(0.5 - 0.5*math.Cos(cycle*2.0*math.Pi))
	cometW := clamp32(track.W*0.30, 64, 240)
	cx := track.X - cometW*0.15 + pos*(track.W-cometW*0.70)
	cometR := ui.Rect{X: max(track.X, cx), Y: track.Y, W: min(track.X+track.W, cx+cometW) - max(track.X, cx), H: track.H}
	if cometR.W > 2 {
		pt.FillGradient(cometR, ui.LinearGradient{
			Angle: 90,
			Oklab: true,
			Stops: []ui.GradientStop{
				{Color: ui.Transparent, At: 0},
				{Color: primary.Alpha(0.90), At: 0.42},
				{Color: ui.Hex("#FFFFFF").Alpha(0.95), At: 0.56},
				{Color: secondary.Alpha(0.85), At: 0.72},
				{Color: ui.Transparent, At: 1},
			},
		}, 1.25)
	}
	pt.After(33 * time.Millisecond)
}
