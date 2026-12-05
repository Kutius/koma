package app

import (
	"context"
	"image"
	"math"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"koma/internal/canvas"
	"koma/internal/glasswork"
	"koma/internal/icons"
	"koma/internal/qr"
	"koma/internal/winapi"
)

type pendingQROutcome struct {
	gen  uint64
	rect image.Rectangle
	res  qr.Result
	ok   bool
}

func (p *overlayPane) resetQRState() {
	p.qrMu.Lock()
	p.qrGen++
	cancel := p.qrCancel
	p.qrCancel = nil
	p.qrPending = nil
	p.qrMu.Unlock()
	if cancel != nil {
		cancel()
	}
	p.qrScannedRect = image.Rectangle{}
	p.qrFound = false
	p.qrResult = qr.Result{}
	p.measuredQRW = 0
}

// syncQRScan drains completed async QR decodes and silently starts a background
// scan whenever the user settles a selection containing at least 24x24 pixels.
// When no QR code is present, nothing is displayed (zero UI noise).
func (p *overlayPane) syncQRScan(viewW, viewH float32) {
	p.qrMu.Lock()
	pending := p.qrPending
	p.qrPending = nil
	curGen := p.qrGen
	p.qrMu.Unlock()

	if pending != nil && pending.gen == curGen {
		p.qrFound = pending.ok
		if pending.ok {
			p.qrResult = pending.res
		} else {
			p.qrResult = qr.Result{}
		}
	}

	if !p.hasSelection || p.dragMode != dragNone || p.capture.Image == nil {
		if p.qrFound || !p.qrScannedRect.Empty() {
			p.resetQRState()
		}
		return
	}
	if p.liveOCR.Active || p.textEditing {
		return
	}

	selPx := p.selectionPxRect(viewW, viewH)
	if selPx.Dx() < 24 || selPx.Dy() < 24 {
		if p.qrFound || !p.qrScannedRect.Empty() {
			p.resetQRState()
		}
		return
	}
	if selPx == p.qrScannedRect {
		return
	}

	crop := winapi.CropRGBA(p.capture.Image, selPx)
	if crop == nil {
		return
	}

	ctx, cancel := context.WithCancel(context.Background())

	p.qrMu.Lock()
	p.qrGen++
	gen := p.qrGen
	prevCancel := p.qrCancel
	p.qrCancel = cancel
	p.qrPending = nil
	p.qrMu.Unlock()
	if prevCancel != nil {
		prevCancel()
	}

	p.qrScannedRect = selPx
	p.qrFound = false
	p.qrResult = qr.Result{}
	p.measuredQRW = 0

	win := p.win
	go func() {
		defer cancel()
		res, ok := qr.DecodeContext(ctx, crop)
		p.qrMu.Lock()
		if p.qrGen == gen && ctx.Err() == nil {
			p.qrPending = &pendingQROutcome{
				gen:  gen,
				rect: selPx,
				res:  res,
				ok:   ok,
			}
		}
		p.qrMu.Unlock()
		if win != nil && ctx.Err() == nil {
			win.Update(func() {})
		}
	}()
}

// ComputeQRPillLayout places the floating QR action pill cleanly above the
// top-right corner of the selection (opposite the top-left size/style badges),
// falling back inside the top-right corner when near the top viewport edge or
// colliding with the main toolbar / left badges.
func ComputeQRPillLayout(x0, y0, x1, y1, viewW, viewH, pillW float32, leftBadgeRight float32, toolbarRect ui.Rect) (float32, float32) {
	const (
		margin = float32(16)
		pillH  = float32(36)
		gap    = float32(8)
	)
	px := clamp32(x1-pillW, margin, max(margin, viewW-pillW-margin))

	overlapsToolbar := func(rx, ry float32) bool {
		if toolbarRect.W <= 0 || toolbarRect.H <= 0 {
			return false
		}
		const pad = float32(6)
		return rx < toolbarRect.X+toolbarRect.W+pad &&
			rx+pillW+pad > toolbarRect.X &&
			ry < toolbarRect.Y+toolbarRect.H+pad &&
			ry+pillH+pad > toolbarRect.Y
	}

	// Priority 1: Above the selection top-right (avoiding top-left size/style badge and toolbar)
	aboveY := y0 - pillH - gap
	aboveClearLeft := leftBadgeRight <= 0 || px >= leftBadgeRight+8
	if aboveY >= margin && aboveClearLeft && !overlapsToolbar(px, aboveY) {
		return px, aboveY
	}

	// Priority 2: Inside the selection top-right corner
	insideY := clamp32(y0+10, margin, max(margin, viewH-pillH-margin))
	if !overlapsToolbar(px, insideY) {
		return px, insideY
	}

	// Priority 3: Below the selection bottom-right (if toolbar is above/inside top)
	belowY := y1 + gap
	if belowY+pillH <= viewH-margin && !overlapsToolbar(px, belowY) {
		return px, belowY
	}

	return px, insideY
}

func (p *overlayPane) copyQRResult() {
	if !p.qrFound || p.qrResult.Text == "" {
		return
	}
	text := p.qrResult.Text
	mygo.Clipboard.WriteText(text)
	if p.session != nil && p.session.app != nil {
		p.session.app.NotifyToast("已复制二维码内容")
	}
	if p.session != nil {
		p.session.closeAll()
	}
}

func (p *overlayPane) openQRURL() {
	if !p.qrFound || !p.qrResult.IsURL() {
		return
	}
	u := p.qrResult.URL
	if err := mygo.Shell.OpenExternal(u); err != nil {
		mygo.Clipboard.WriteText(u)
		if p.session != nil && p.session.app != nil {
			p.session.app.NotifyToast("打开链接失败，已复制链接")
		}
	} else if p.session != nil && p.session.app != nil {
		p.session.app.NotifyToast("已打开二维码链接")
	}
	if p.session != nil {
		p.session.closeAll()
	}
}

func (p *overlayPane) renderQRPill(c *ui.Context, viewW, viewH float32) {
	if !p.qrFound || p.qrResult.Text == "" {
		return
	}
	x0, y0, x1, y1 := p.normSel()

	// Estimate pill width on frame 0 until Bounds().W settles.
	estW := p.measuredQRW
	if estW < 140 {
		if p.qrResult.IsURL() {
			estW = 310
		} else {
			estW = 270
		}
	}

	// Compute main toolbar bounds so the QR pill never overlaps it.
	mainW := p.measuredMainW
	if mainW < 520 {
		mainW = 740
	}
	subW := p.measuredSubW
	if subW < 160 {
		subW = 340
	}
	showSub := p.activeTool != canvas.ToolSelect || p.liveOCR.Active
	barX, barY, _, _, _ := ComputeToolbarLayout(x0, y0, x1, y1, viewW, viewH, mainW, subW, showSub)
	barRect := ui.Rect{X: barX, Y: barY, W: mainW, H: 44}

	leftBadgeRight := x0 + 96
	if p.cleanWindowBadge && p.lastBadgeRect.W > 0 {
		leftBadgeRight = max(leftBadgeRight, p.lastBadgeRect.X+p.lastBadgeRect.W)
	}

	px, py := ComputeQRPillLayout(x0, y0, x1, y1, viewW, viewH, estW, leftBadgeRight, barRect)
	pillRect := ui.Rect{X: px, Y: py, W: estW, H: 36}

	surf, inks := p.barSurf, p.barInks
	if !p.hasBarKind {
		surf, inks = p.adaptGlassForRect(pillRect, viewW, viewH, &p.barKind, &p.hasBarKind)
	}

	preview := p.qrResult.DisplayText(28)
	pill := ui.Row(c.Key("qq-qr-pill")).
		Absolute().Left(px).Top(py).Height(36).
		Padding(0, 6, 0, 12).Gap(7).AlignItems(ui.Center).
		Radius(18).Material(surf).
		Transition(glasswork.ToolbarAppearTransition(-4))
	// Absorb stray clicks on pill padding so they never reset the selection underneath.
	pill.Clicked()

	pill.Children(func() {
		ui.Icon(c, icons.QRCode.Idle).Size(15, 15).TextColor(inks.Accent).Shrink(0)
		ui.Text(c, preview).
			FontSize(12).FontWeight(500).TextColor(inks.Primary).
			SingleLine().Shrink(0).
			Tooltip(p.qrResult.Text)

		ui.Box(c).Size(1, 14).Background(inks.Hairline).Margin(0, 2, 0, 2).Shrink(0)

		if p.qrResult.IsURL() {
			openBtn := ui.Row(c.Key("qq-qr-open")).
				Height(24).Padding(0, 9, 0, 8).Gap(4).AlignItems(ui.Center).
				Radius(12).Material(glasswork.Tinted(inks.CTABg)).
				Role(ui.RoleButton).Label("打开链接").
				Cursor(ui.CursorPointer).Tooltip("在浏览器打开二维码链接").Shrink(0)
			glasswork.ApplyLiquidButton(openBtn, glasswork.CompactButtonOpts())
			openBtn.Children(func() {
				ui.Icon(c, icons.ExternalLink.Active).Size(12.5, 12.5).TextColor(inks.CTAFg)
				ui.Text(c, "打开").FontSize(11.5).FontWeight(600).TextColor(inks.CTAFg).SingleLine()
			})
			if openBtn.Clicked() {
				p.openQRURL()
			}

			copyBtn := ui.Box(c.Key("qq-qr-copy")).
				Size(24, 24).Center().Radius(12).
				Role(ui.RoleButton).Label("复制二维码").
				Cursor(ui.CursorPointer).Tooltip("复制链接").Shrink(0)
			copyFg := inks.Primary
			if copyBtn.Hovered() {
				copyBtn.Background(inks.Hover)
				copyFg = inks.Accent
			}
			copyBtn.Transition(ui.ElementTransition{Colors: true, Animation: &glasswork.AnimColorFade})
			glasswork.ApplyLiquidButton(copyBtn, glasswork.CompactButtonOpts())
			copyBtn.Children(func() {
				ui.Icon(c, icons.Copy.For(copyBtn.Pressed())).Size(14, 14).TextColor(copyFg)
			})
			if copyBtn.Clicked() {
				p.copyQRResult()
			}
		} else {
			copyBtn := ui.Row(c.Key("qq-qr-copy")).
				Height(24).Padding(0, 9, 0, 8).Gap(4).AlignItems(ui.Center).
				Radius(12).Material(glasswork.Tinted(inks.CTABg)).
				Role(ui.RoleButton).Label("复制二维码").
				Cursor(ui.CursorPointer).Tooltip("复制二维码文本").Shrink(0)
			glasswork.ApplyLiquidButton(copyBtn, glasswork.CompactButtonOpts())
			copyBtn.Children(func() {
				ui.Icon(c, icons.Copy.Active).Size(12.5, 12.5).TextColor(inks.CTAFg)
				ui.Text(c, "复制").FontSize(11.5).FontWeight(600).TextColor(inks.CTAFg).SingleLine()
			})
			if copyBtn.Clicked() {
				p.copyQRResult()
			}
		}
	})

	if bw := pill.Bounds().W; bw > 100 && math.Abs(float64(bw-p.measuredQRW)) > 1.0 {
		p.measuredQRW = bw
		c.Invalidate()
	}
}

// ApplyQRResultForTest injects a decoded QR result directly into a headless test overlay.
func (h *TestOverlayHandle) ApplyQRResultForTest(res qr.Result) {
	if h == nil || h.pane == nil {
		return
	}
	h.pane.qrMu.Lock()
	h.pane.qrGen++
	h.pane.qrPending = nil
	h.pane.qrMu.Unlock()
	h.pane.qrScannedRect = h.pane.selectionPxRect(860, 520)
	h.pane.qrFound = res.Text != ""
	h.pane.qrResult = res
	h.pane.measuredQRW = 0
}
