package app

import (
	"fmt"
	"math"
	"sync"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"koma/internal/glasswork"
	"koma/internal/icons"
)

type hudBase struct {
	mu       sync.Mutex
	app      *App
	win      *mygo.Window
	lastRect mygo.Rectangle
}

func (b *hudBase) attach(nw *mygo.Window, rect mygo.Rectangle, onClosed func()) {
	nw.SetContentProtection(true)
	nw.OnClosed(func() {
		b.mu.Lock()
		if b.win == nw {
			b.win = nil
		}
		if onClosed != nil {
			onClosed()
		}
		b.mu.Unlock()
		reclaimMemoryAsync()
		b.app.scheduleTrayTrim()
	})
	b.mu.Lock()
	b.win = nw
	b.lastRect = rect
	b.mu.Unlock()
	nw.ShowInactive()
}

func (b *hudBase) closeWith(cleanup func()) {
	b.mu.Lock()
	w := b.win
	b.win = nil
	if cleanup != nil {
		cleanup()
	}
	b.mu.Unlock()
	if w != nil {
		w.Close()
	}
}

func (b *hudBase) Active() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.win != nil
}

// globalToastHUD manages a transient, non-activating, click-through Liquid Glass
// toast window shown when Studio is closed to the tray.
type globalToastHUD struct {
	hudBase
	msg       string
	loading   bool
	startedAt time.Time
	seq       uint64
	timer     *time.Timer
}

func newGlobalToastHUD(a *App) *globalToastHUD {
	return &globalToastHUD{hudBase: hudBase{app: a}}
}

func (h *globalToastHUD) stopTimerLocked() {
	if h.timer != nil {
		h.timer.Stop()
		h.timer = nil
	}
}

func (h *globalToastHUD) Show(msg string) {
	if msg == "" || !mygo.App.IsReady() {
		return
	}
	h.mu.Lock()
	h.msg = msg
	h.loading = false
	h.startedAt = time.Time{}
	h.seq++
	seq := h.seq
	h.mu.Unlock()

	// Dispatch off the caller's stack so calling NotifyToast right after closing an
	// overlay inside its ui.View never creates/shows a new native window mid-frame.
	go mygo.RunOnMain(func() {
		h.showOnMain(seq)
	})
}

// ShowLoading displays a persistent Liquid Glass waiting capsule (with live elapsed
// seconds) that stays visible until HideLoading or a subsequent Show(resultMsg).
func (h *globalToastHUD) ShowLoading(msg string, startedAt time.Time) {
	if msg == "" || !mygo.App.IsReady() {
		return
	}
	if startedAt.IsZero() {
		startedAt = time.Now()
	}
	h.mu.Lock()
	h.msg = msg
	h.loading = true
	h.startedAt = startedAt
	h.seq++
	seq := h.seq
	h.mu.Unlock()

	go mygo.RunOnMain(func() {
		h.showOnMain(seq)
	})
}

// HideLoading closes the HUD only if it is still displaying a loading state
// (leaving any result toast that already replaced it untouched).
func (h *globalToastHUD) HideLoading() {
	h.mu.Lock()
	stillLoading := h.loading
	h.mu.Unlock()
	if stillLoading {
		h.Close()
	}
}

func (h *globalToastHUD) showOnMain(seq uint64) {
	if !mygo.App.IsReady() {
		return
	}
	if h.app != nil {
		h.app.mu.Lock()
		quitting := h.app.quitting
		h.app.mu.Unlock()
		if quitting {
			return
		}
	}
	const (
		winW    = 380
		winH    = 68
		showDur = 2100 * time.Millisecond
	)
	x, y := toastHUDPosition(displayWorkArea(activeDisplay()), winW, winH)
	targetRect := mygo.Rectangle{X: x, Y: y, Width: winW, Height: winH}

	h.mu.Lock()
	if h.seq != seq || h.msg == "" {
		h.mu.Unlock()
		return
	}
	w, prevRect := h.win, h.lastRect
	loading := h.loading
	h.stopTimerLocked()
	if !loading {
		h.timer = time.AfterFunc(showDur, h.Close)
	}
	h.mu.Unlock()

	if w != nil {
		if prevRect != targetRect {
			h.mu.Lock()
			if h.win == w {
				h.lastRect = targetRect
			}
			h.mu.Unlock()
			w.SetBounds(targetRect)
		}
		w.Update(func() {})
		return
	}

	nw := mygo.NewWindow(mygo.WindowOptions{
		Title:             "Koma 提示",
		X:                 x,
		Y:                 y,
		Width:             winW,
		Height:            winH,
		Frameless:         true,
		Transparent:       true,
		AlwaysOnTop:       true,
		SkipTaskbar:       true,
		DisableShadow:     true,
		DisableResize:     true,
		DisableMove:       true,
		IgnoreMouseEvents: true,
		Hidden:            true,
		Content:           ui.View(h.view),
	})
	h.attach(nw, targetRect, h.stopTimerLocked)
}

func (h *globalToastHUD) Close() {
	h.closeWith(func() {
		h.seq++
		h.stopTimerLocked()
	})
}

func (h *globalToastHUD) view(c *ui.Context) {
	dark := h.app.IsDarkMode()
	if dark {
		c.SetTheme(ui.DarkTheme())
	} else {
		c.SetTheme(ui.LightTheme())
	}
	// Transparent windows MUST clear root background immediately after SetTheme.
	c.Root().Background(ui.Transparent)

	h.mu.Lock()
	msg := h.msg
	loading := h.loading
	startedAt := h.startedAt
	h.mu.Unlock()

	kind, fg := glasswork.KindDark, ui.Hex("#F5F5F7")
	if !dark {
		kind, fg = glasswork.KindLight, ui.Hex("#1D1D1F")
	}
	inks := kind.Inks()

	ui.Box(c).Fill().Center().Padding(8).Children(func() {
		ui.Row(c.Key("global-toast-pill")).
			Height(40).Padding(0, 17, 0, 14).Gap(8).
			Radius(20).Material(glasswork.Pill(kind)).AlignItems(ui.Center).
			Transition(glasswork.ToolbarAppearTransition(8)).
			Children(func() {
				if loading {
					elapsed := time.Since(startedAt)
					if elapsed < 0 {
						elapsed = 0
					}
					reduceMotion := c.Preferences().ReduceMotion
					drawOpticalSpinnerDot(c, inks.Accent, elapsed, reduceMotion)
					ui.Text(c, fmt.Sprintf("%s · %.1fs", msg, elapsed.Seconds())).
						FontSize(12.5).FontWeight(600).TextColor(fg).SingleLine()
					if reduceMotion {
						c.After(500 * time.Millisecond)
					} else {
						c.After(100 * time.Millisecond)
					}
				} else {
					ui.Icon(c, icons.Check.Active).Size(15.5, 15.5).TextColor(ui.Hex("#34C759")).Shrink(0)
					ui.Text(c, msg).FontSize(12.5).FontWeight(600).TextColor(fg).SingleLine()
				}
			})
	})
}

// drawOpticalSpinnerDot draws a quiet Apple-style pulsing sapphire activity indicator.
func drawOpticalSpinnerDot(c *ui.Context, accent ui.Color, elapsed time.Duration, reduceMotion bool) {
	ui.Box(c).Size(14, 14).Shrink(0).Draw(func(pt *ui.Painter, r ui.Rect) {
		cx := r.X + r.W/2
		cy := r.Y + r.H/2
		if reduceMotion {
			pt.Fill(ui.Rect{X: cx - 4, Y: cy - 4, W: 8, H: 8}, accent, 4)
			return
		}
		phase := math.Mod(elapsed.Seconds()*1.35, 1.0)
		// Soft expanding halo ring
		haloR := float32(3.2 + phase*3.8)
		haloAlpha := float32((1.0 - phase) * 0.45)
		pt.Fill(ui.Rect{X: cx - haloR, Y: cy - haloR, W: haloR * 2, H: haloR * 2}, accent.Alpha(haloAlpha), haloR)
		// Crisp inner optical core
		coreR := float32(3.3 + 0.45*math.Sin(elapsed.Seconds()*6.0))
		pt.Fill(ui.Rect{X: cx - coreR, Y: cy - coreR, W: coreR * 2, H: coreR * 2}, accent, coreR)
	})
}

// delayCountdownHUD displays a compact floating Liquid Glass countdown capsule
// on screen during delayed capture even when Studio is closed in the tray.
type delayCountdownHUD struct {
	hudBase
	seconds  int
	onCancel func()
}

func newDelayCountdownHUD(a *App) *delayCountdownHUD {
	return &delayCountdownHUD{hudBase: hudBase{app: a}}
}

func (d *delayCountdownHUD) Show(seconds int, onCancel func()) {
	if !mygo.App.IsReady() {
		return
	}
	const winW, winH = 196, 66
	d.mu.Lock()
	d.seconds = seconds
	d.onCancel = onCancel
	w := d.win
	d.mu.Unlock()

	if w != nil {
		w.Update(func() {})
		return
	}

	x, y := delayHUDPosition(displayWorkArea(activeDisplay()), winW, winH)
	nw := mygo.NewWindow(mygo.WindowOptions{
		Title:         "Koma 延时截屏",
		X:             x,
		Y:             y,
		Width:         winW,
		Height:        winH,
		Frameless:     true,
		Transparent:   true,
		AlwaysOnTop:   true,
		SkipTaskbar:   true,
		DisableShadow: true,
		DisableResize: true,
		DisableMove:   true,
		Hidden:        true,
		Content:       ui.View(d.view),
	})
	d.attach(nw, mygo.Rectangle{X: x, Y: y, Width: winW, Height: winH}, nil)
}

func (d *delayCountdownHUD) Close() {
	d.closeWith(nil)
}

func (d *delayCountdownHUD) view(c *ui.Context) {
	c.SetTheme(ui.DarkTheme())
	c.Root().Background(ui.Transparent)

	d.mu.Lock()
	sec := d.seconds
	cancel := d.onCancel
	d.mu.Unlock()

	if c.Shortcut(0, ui.KeyEscape) {
		if cancel != nil {
			cancel()
		}
		return
	}

	ui.Box(c).Fill().Center().Padding(8).Children(func() {
		pill := ui.Row(c.Key("delay-hud-pill")).
			Height(42).Padding(0, 10, 0, 14).Gap(9).
			Radius(21).Material(glasswork.Pill(glasswork.KindDark)).AlignItems(ui.Center).
			Transition(glasswork.ToolbarAppearTransition(-6))
		pill.Clicked()
		pill.Children(func() {
			ui.Icon(c, icons.CaptureDelay.Active).Size(17, 17).TextColor(ui.Hex("#FF9500")).Shrink(0)
			ui.Text(c, fmt.Sprintf("%d 秒后截屏", sec)).
				FontSize(12.5).FontWeight(700).TextColor(ui.Hex("#FFFFFF")).SingleLine().
				ContentTransition(glasswork.ContentNumericDown)

			closeBtn := ui.Box(c.Key("delay-hud-cancel")).
				Size(24, 24).Radius(12).Center().
				Role(ui.RoleButton).Label("取消延时截图").
				Cursor(ui.CursorPointer).Tooltip("取消延时截图 (Esc)")
			if closeBtn.Hovered() {
				closeBtn.Background(ui.RGBA(255, 69, 58, 0.28))
			}
			glasswork.ApplyLiquidButton(closeBtn, glasswork.CompactButtonOpts())
			closeBtn.Children(func() {
				ui.Icon(c, icons.Close.For(closeBtn.Hovered() || closeBtn.Pressed())).
					Size(14, 14).TextColor(ui.RGBA(255, 255, 255, 0.85))
			})
			if closeBtn.Clicked() && cancel != nil {
				cancel()
			}
		})
	})
}
