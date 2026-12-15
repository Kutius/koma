package glasswork

import (
	"fmt"
	"math"
	"time"
	"unicode"

	"github.com/egoist/mygo/ui"
)

const (
	// defaultTooltipDelay prevents accidental tooltips when casually passing across a bar.
	defaultTooltipDelay = 520 * time.Millisecond
	// defaultTooltipWarm allows instant re-open shortly after a bar tooltip closes.
	defaultTooltipWarm = 400 * time.Millisecond
	// tooltipInBarGapGrace keeps an open tooltip alive while crossing gaps or separators inside the bar.
	tooltipInBarGapGrace = 260 * time.Millisecond
	// tooltipOutBarExitGrace tolerates brief curved mouse arcs that dip slightly outside the bar.
	tooltipOutBarExitGrace = 140 * time.Millisecond
	// tooltipEntryGapTolerance preserves cold-entry hover intent across brief micro-twitches into a gap.
	tooltipEntryGapTolerance = 100 * time.Millisecond
	// tooltipSwitchSlidePx is the directional horizontal shift applied to switching tooltip labels.
	tooltipSwitchSlidePx float32 = 10
)

var (
	// SpringTooltipMove smoothly glides the shared tooltip capsule horizontally across side-by-side triggers.
	SpringTooltipMove = springAnim(190, 0, false, false)
	// SpringTooltipContent slides incoming/outgoing tooltip text along the pointer sweep direction.
	SpringTooltipContent = springAnim(180, 0, false, false)
)

type tipCenterXKey struct{}

type tooltipItem struct {
	key      string
	text     string
	bounds   ui.Rect
	hovered  bool
	pressed  bool
	disabled bool
}

type tooltipGroupFrame struct {
	key   string
	items []tooltipItem
}

type tooltipGroupState struct {
	visible       bool
	activeKey     string
	activeText    string
	activeAnchor  ui.Rect
	prevCenterX   float32
	dir           int // -1 (right->left), 0 (cold open), +1 (left->right)
	switchSeq     uint64
	placedBelow   bool
	hasPlacedSide bool

	pendingKey   string
	pendingSince time.Time
	pendingLost  time.Time

	leaveSince time.Time

	warmUntil    time.Time
	dismissedKey string

	lastRenderedText string
	measuredText     string
	measuredW        float32
	measuredH        float32
}

type tooltipWindowState struct {
	stack []*tooltipGroupFrame
	owner string
}

func windowTooltipState(c *ui.Context) *tooltipWindowState {
	return ui.Local(c.Root(), "glasswork-tooltip-window", func() tooltipWindowState {
		return tooltipWindowState{}
	})
}

func pushTooltipGroup(c *ui.Context, f *tooltipGroupFrame) {
	ws := windowTooltipState(c)
	ws.stack = append(ws.stack, f)
}

func popTooltipGroup(c *ui.Context) {
	ws := windowTooltipState(c)
	if n := len(ws.stack); n > 0 {
		ws.stack[n-1] = nil
		ws.stack = ws.stack[:n-1]
	}
}

func currentTooltipGroup(c *ui.Context) *tooltipGroupFrame {
	ws := windowTooltipState(c)
	if n := len(ws.stack); n > 0 {
		return ws.stack[n-1]
	}
	return nil
}

func claimWindowTooltipOwner(c *ui.Context, key string) {
	windowTooltipState(c).owner = key
}

func releaseWindowTooltipOwner(c *ui.Context, key string) {
	ws := windowTooltipState(c)
	if ws.owner == key {
		ws.owner = ""
	}
}

func isWindowTooltipOwner(c *ui.Context, key string) bool {
	owner := windowTooltipState(c).owner
	return owner == "" || owner == key
}

// HasActiveTooltip reports whether any TooltipGroup in the current window is
// currently showing a tooltip (including during its brief gap/arc exit grace).
// Container elements outside the group can check this to avoid fighting an
// active bar tooltip during curved pointer sweeps.
func HasActiveTooltip(c *ui.Context) bool {
	return windowTooltipState(c).owner != ""
}

// ReleaseTooltipGroup clears window tooltip ownership if it was held by key.
// Call this when a conditionally-mounted TooltipGroup (such as hover-revealed
// card actions) is unmounted so it does not leave a stale owner behind.
func ReleaseTooltipGroup(c *ui.Context, key string) {
	ws := windowTooltipState(c)
	if ws.owner == key {
		ws.owner = ""
		c.Invalidate()
	}
}

// AttachTooltip binds a hover tooltip to el. Inside a WithTooltipGroup bar it
// participates in the bar's shared sliding tooltip (with gap/entry tolerance and
// directional displacement); outside a group it falls back to MyGo's el.Tooltip.
func AttachTooltip(c *ui.Context, el ui.Element, tip string) {
	attachTooltip(c, el, tip, false)
}

// AttachTooltipDisabled binds a hover tooltip to a disabled/non-interactive element
// without marking it clickable (never calls el.Pressed()).
func AttachTooltipDisabled(c *ui.Context, el ui.Element, tip string) {
	attachTooltip(c, el, tip, true)
}

func attachTooltip(c *ui.Context, el ui.Element, tip string, disabled bool) {
	if tip == "" {
		return
	}
	el.Description(tip)
	grp := currentTooltipGroup(c)
	if grp == nil {
		el.Tooltip(tip)
		return
	}
	var pressed bool
	if !disabled {
		pressed = el.Pressed()
	}
	grp.items = append(grp.items, tooltipItem{
		key:      fmt.Sprintf("%d", len(grp.items)),
		text:     tip,
		bounds:   el.Bounds(),
		hovered:  el.Hovered(),
		pressed:  pressed,
		disabled: disabled,
	})
}

// WithTooltipGroup builds bar's children inside a shared horizontal tooltip scope.
// When hovering across side-by-side controls in bar, the tooltip stays continuously
// visible across small gaps/separators (with hover-intent entry and arc-sweep grace),
// glides smoothly to the new anchor, and shifts text along the sweep direction.
func WithTooltipGroup(c *ui.Context, bar ui.Element, key string, body func()) {
	st := ui.Local(bar, "glasswork-tooltip-group", func() tooltipGroupState {
		return tooltipGroupState{}
	})
	frame := &tooltipGroupFrame{key: key}
	pushTooltipGroup(c, frame)
	bar.Children(func() {
		defer popTooltipGroup(c)
		body()
	})

	updateAndRenderTooltipGroup(c, bar, key, st, frame.items)
}

func tooltipTiming(c *ui.Context) (delay, warm time.Duration) {
	if th := c.Theme(); th != nil {
		if d := th.TooltipDelay; d < 0 {
			return 0, 0
		} else if d > 0 {
			return d, d * 2 / 3
		}
	}
	return defaultTooltipDelay, defaultTooltipWarm
}

func rectCenterX(r ui.Rect) float32 {
	return r.X + r.W*0.5
}

func updateAndRenderTooltipGroup(c *ui.Context, bar ui.Element, key string, st *tooltipGroupState, items []tooltipItem) {
	now := c.Now()
	delay, warm := tooltipTiming(c)
	barHovered := bar.Hovered()
	barBounds := bar.Bounds()
	wasVisible := st.visible

	var hit *tooltipItem
	for i := range items {
		if items[i].hovered {
			hit = &items[i]
			break
		}
	}

	// Pressing any active item dismisses its tooltip immediately so clicks stay unobstructed.
	if hit != nil && !hit.disabled && hit.pressed {
		st.dismissedKey = hit.key
		st.visible = false
		st.activeKey = ""
		st.leaveSince = time.Time{}
		st.pendingKey = ""
		st.pendingLost = time.Time{}
		st.hasPlacedSide = false
		st.warmUntil = time.Time{}
		releaseWindowTooltipOwner(c, key)
		return
	}

	if st.dismissedKey != "" {
		if hit == nil || hit.key != st.dismissedKey {
			st.dismissedKey = ""
		} else {
			hit = nil
		}
	}

	// If another horizontal bar in the same window claimed the tooltip while we are
	// only lingering in exit grace, yield immediately so two tooltips never overlap.
	if st.visible && hit == nil && !isWindowTooltipOwner(c, key) {
		st.visible = false
		st.activeKey = ""
		st.leaveSince = time.Time{}
		st.hasPlacedSide = false
		return
	}

	if hit != nil {
		st.leaveSince = time.Time{}
		st.pendingLost = time.Time{}

		if st.visible {
			claimWindowTooltipOwner(c, key)
			if hit.bounds.W > 0 {
				st.activeAnchor = hit.bounds
			}
			newCX := rectCenterX(st.activeAnchor)
			if hit.key != st.activeKey {
				dx := newCX - st.prevCenterX
				switch {
				case dx > 1:
					st.dir = 1
				case dx < -1:
					st.dir = -1
				default:
					st.dir = 0
				}
				st.prevCenterX = newCX
				st.activeKey = hit.key
				st.activeText = hit.text
				st.switchSeq++
			} else {
				st.activeText = hit.text
				st.prevCenterX = newCX
			}
		} else {
			isWarm := !st.warmUntil.IsZero() && !now.After(st.warmUntil)
			openNow := delay <= 0 || isWarm
			if !openNow {
				if st.pendingKey != hit.key {
					st.pendingKey = hit.key
					st.pendingSince = now
				}
				elapsed := now.Sub(st.pendingSince)
				if elapsed >= delay {
					openNow = true
				} else {
					c.After(delay - elapsed)
				}
			}
			if openNow {
				claimWindowTooltipOwner(c, key)
				st.visible = true
				st.activeKey = hit.key
				st.activeText = hit.text
				st.activeAnchor = hit.bounds
				st.prevCenterX = rectCenterX(hit.bounds)
				st.dir = 0 // Cold entrance: calm vertical rise, no horizontal sweep.
				st.switchSeq++
				st.pendingKey = ""
				st.hasPlacedSide = false
			}
		}
	} else {
		if st.visible {
			if len(items) == 0 || st.activeText == "" {
				st.visible = false
				st.activeKey = ""
				st.leaveSince = time.Time{}
				st.hasPlacedSide = false
				releaseWindowTooltipOwner(c, key)
			} else {
				grace := tooltipOutBarExitGrace
				if barHovered {
					grace = tooltipInBarGapGrace
				}
				if st.leaveSince.IsZero() {
					st.leaveSince = now
				}
				leftFor := now.Sub(st.leaveSince)
				if leftFor >= grace {
					st.visible = false
					st.activeKey = ""
					st.leaveSince = time.Time{}
					st.hasPlacedSide = false
					if warm > 0 {
						st.warmUntil = now.Add(warm)
					}
					releaseWindowTooltipOwner(c, key)
				} else {
					c.After(grace - leftFor)
				}
			}
		} else if st.pendingKey != "" {
			if barHovered {
				if st.pendingLost.IsZero() {
					st.pendingLost = now
				}
				lostFor := now.Sub(st.pendingLost)
				if lostFor >= tooltipEntryGapTolerance {
					st.pendingKey = ""
					st.pendingLost = time.Time{}
				} else {
					c.After(tooltipEntryGapTolerance - lostFor)
				}
			} else {
				st.pendingKey = ""
				st.pendingLost = time.Time{}
			}
		}
	}

	if !st.visible || st.activeText == "" {
		st.lastRenderedText = ""
		return
	}

	renderSharedTooltip(c, bar, key, st, barBounds, wasVisible)
}

func estimateTooltipWidth(s string) float32 {
	var w float32
	for _, r := range s {
		switch {
		case r == ' ':
			w += 3.6
		case r > 0x7F && !unicode.IsSpace(r):
			w += 11.8
		default:
			w += 6.6
		}
	}
	return max(float32(20), w)
}

func renderSharedTooltip(c *ui.Context, bar ui.Element, key string, st *tooltipGroupState, barBounds ui.Rect, wasVisible bool) {
	viewW, viewH := c.Size()
	if viewW <= 0 || viewH <= 0 {
		return
	}
	const (
		tipPadX    float32 = 9
		tipPadY    float32 = 4.5
		tipGap     float32 = 6
		edgeMargin float32 = 4
	)

	maxW := max(float32(72), min(float32(340), viewW-edgeMargin*2))
	estW := estimateTooltipWidth(st.activeText) + tipPadX*2
	tipW := min(estW, maxW)
	tipH := float32(24)
	if st.measuredText == st.activeText && st.measuredW > 10 && st.measuredH > 10 {
		tipW = min(st.measuredW, maxW)
		tipH = st.measuredH
	}

	refR := barBounds
	if refR.H <= 1 {
		refR = st.activeAnchor
	}
	if refR.W <= 1 && refR.H <= 1 {
		return
	}

	if !st.hasPlacedSide {
		spaceAbove := refR.Y - edgeMargin
		spaceBelow := viewH - (refR.Y + refR.H) - edgeMargin
		need := tipGap + tipH
		switch {
		case spaceAbove >= need:
			st.placedBelow = false
		case spaceBelow >= need:
			st.placedBelow = true
		default:
			st.placedBelow = spaceBelow > spaceAbove
		}
		st.hasPlacedSide = true
	}

	var tipY float32
	if st.placedBelow {
		tipY = refR.Y + refR.H + tipGap
	} else {
		tipY = refR.Y - tipGap - tipH
	}
	tipY = clamp32(tipY, edgeMargin, max(edgeMargin, viewH-tipH-edgeMargin))

	targetCX := rectCenterX(st.activeAnchor)
	if st.activeAnchor.W <= 1 {
		targetCX = rectCenterX(refR)
	}
	reduceMotion := c.Preferences().ReduceMotion
	var animCX float32
	if !wasVisible || reduceMotion {
		animCX = bar.Jump(tipCenterXKey{}, targetCX)
	} else {
		animCX = bar.AnimateTo(tipCenterXKey{}, targetCX, SpringTooltipMove)
	}
	tipX := clamp32(animCX-tipW*0.5, edgeMargin, max(edgeMargin, viewW-tipW-edgeMargin))

	// High-contrast crisp optical tooltip surface adapting cleanly to dark/light themes.
	fill := ui.RGBA(22, 23, 27, 0.95)
	border := ui.RGBA(255, 255, 255, 0.14)
	fg := ui.Hex("#F5F5F7")
	shadowCol := ui.RGBA(0, 0, 0, 0.28)
	if th := c.Theme(); th != nil && th.Background.R < 80 && th.Background.G < 80 && th.Background.B < 80 {
		fill = ui.RGBA(30, 31, 36, 0.96)
		border = ui.RGBA(255, 255, 255, 0.18)
		shadowCol = ui.RGBA(0, 0, 0, 0.42)
	}

	enterY := float32(4)
	if st.placedBelow {
		enterY = -4
	}
	slideX := float32(st.dir) * tooltipSwitchSlidePx
	needsWrap := estW > maxW

	ui.Overlay(c, func() {
		tip := ui.Box(c.Key("glasswork-tip-"+key)).
			Absolute().Left(tipX).Top(tipY).MaxWidth(maxW).
			Padding(tipPadY, tipPadX).Radius(8).Clip().
			Background(fill).Border(1, border).
			Shadow(0, 4, 14, 0, shadowCol).
			IgnoreInput(true).Role(ui.RoleTooltip)

		if !reduceMotion {
			anim := SpringTooltipMove
			tip.Transition(ui.ElementTransition{
				Colors:       true,
				Animation:    &anim,
				ExitDuration: 85 * time.Millisecond,
				ExitEase:     ui.EaseOut,
				Enter:        &ui.Motion{Y: enterY, Scale: 0.96},
				Exit:         &ui.Motion{Y: enterY * 0.5, Scale: 0.97},
			})
			if st.dir != 0 {
				tip.ChildExit(ui.Motion{X: -slideX})
			}
		}

		tip.Children(func() {
			lbl := ui.Box(c.Key(st.switchSeq))
			if !reduceMotion {
				cAnim := SpringTooltipContent
				tr := ui.ElementTransition{
					Colors:       true,
					Animation:    &cAnim,
					ExitDuration: 90 * time.Millisecond,
					ExitEase:     ui.EaseOut,
					Exit:         &ui.Motion{X: -slideX},
				}
				if st.dir != 0 {
					tr.Enter = &ui.Motion{X: slideX}
				}
				lbl.Transition(tr)
			}
			lbl.Children(func() {
				t := ui.Text(c, st.activeText).FontSize(11.5).FixedLineHeight(15).FontWeight(500).TextColor(fg)
				if !needsWrap {
					t.SingleLine()
				}
			})
		})

		// tip.Bounds() reflects the previous frame's layout, so only commit it as
		// activeText's measured size once activeText has already been rendered for a frame.
		if st.lastRenderedText == st.activeText {
			if b := tip.Bounds(); b.W > 10 && b.H > 10 {
				changed := st.measuredText != st.activeText ||
					math.Abs(float64(b.W-st.measuredW)) > 1.5 ||
					math.Abs(float64(b.H-st.measuredH)) > 1.5
				st.measuredText = st.activeText
				st.measuredW = b.W
				st.measuredH = b.H
				if changed {
					c.Invalidate()
				}
			}
		} else {
			st.lastRenderedText = st.activeText
			c.Invalidate()
		}
	})
}
