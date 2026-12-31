package app

import (
	"fmt"
	"image"
	"math"
	"time"
	"unicode/utf8"

	"github.com/egoist/mygo/ui"

	"koma/internal/canvas"
	"koma/internal/cutout"
	"koma/internal/glasswork"
	"koma/internal/winapi"
)

type overlayRedactHover struct {
	removeIdx int
	word      winapi.OCRWord
	hasWord   bool
	isLine    bool
}

type overlaySnapVisual struct {
	active         bool
	target         localSnapTarget
	x0, y0, x1, y1 float32
}

func (p *overlayPane) hitHandle(mx, my float32) dragMode {
	if !p.hasSelection {
		return dragNone
	}
	if p.splicedImg != nil {
		x0, y0, x1, y1 := p.normSel()
		if mx >= x0 && mx <= x1 && my >= y0 && my <= y1 {
			return dragMove
		}
		return dragNone
	}
	return hitRect8Handle(p.selX0, p.selY0, p.selX1, p.selY1, mx, my, 9)
}

func (p *overlayPane) findHoveredWindow(mx, my float32) int {
	for i, lw := range p.localWins {
		if mx >= lw.x0 && mx <= lw.x1 && my >= lw.y0 && my <= lw.y1 {
			return i
		}
	}
	return -1
}

var overlayToolKeys = []struct {
	k ui.Key
	t canvas.Tool
}{
	{ui.KeyR, canvas.ToolRect},
	{ui.KeyO, canvas.ToolEllipse},
	{ui.KeyA, canvas.ToolArrow},
	{ui.KeyP, canvas.ToolPen},
	{ui.KeyH, canvas.ToolHighlighter},
	{ui.KeyX, canvas.ToolPixelate},
	{ui.KeyS, canvas.ToolSpotlight},
	{ui.KeyZ, canvas.ToolLoupe},
	{ui.KeyT, canvas.ToolText},
	{ui.KeyN, canvas.ToolCounter},
	{ui.KeyK, canvas.ToolCutout},
	{ui.KeyM, canvas.ToolMeasure},
}

func (p *overlayPane) hitTolPx(dipTol, viewW float32) float32 {
	if p.capture.Image == nil {
		return dipTol
	}
	iw := float32(max(1, p.capture.Image.Bounds().Dx()))
	return dipTol * iw / max(1, viewW)
}

func (p *overlayPane) pxToDipScale(viewW, viewH float32) float32 {
	if p.capture.Image == nil {
		return 1
	}
	b := p.capture.Image.Bounds()
	pxToDipX := viewW / float32(max(1, b.Dx()))
	pxToDipY := viewH / float32(max(1, b.Dy()))
	return (pxToDipX + pxToDipY) * 0.5
}

func (p *overlayPane) startSelectionDrag(mode dragMode, mx, my float32) {
	p.selectedIdx = -1
	p.selX0, p.selY0, p.selX1, p.selY1 = p.normSel()
	p.origX0, p.origY0, p.origX1, p.origY1 = p.selX0, p.selY0, p.selX1, p.selY1
	p.dragStartX, p.dragStartY = mx, my
	p.dragMode = mode
}

func (p *overlayPane) refreshHoverAfterRightClick(mx, my, viewW, viewH float32) {
	p.mouseX, p.mouseY = mx, my
	p.mouseInside = true
	p.hadSnapTarget = false
	if p.isSnapEnabled() {
		p.refreshSnapStack(mx, my, viewW, viewH)
	} else {
		p.hoveredWinIdx = -1
		p.snapStack = nil
	}
}

func (p *overlayPane) dispatchCaptureModeAction(viewW, viewH float32) {
	switch p.session.getCaptureMode() {
	case captureModeLong:
		p.commitLongCapture(viewW, viewH)
	case captureModeOCR:
		p.liveOCRSkipAutoCopy = false
		p.toggleLiveOCR(viewW, viewH)
	case captureModeTranslate:
		p.enterLiveTranslate(viewW, viewH, false)
	}
}

func drawSelectionHandle(pt *ui.Painter, hr ui.Rect, rad float32, stroke ui.Color, strokeW float32) {
	pt.Shadow(hr, rad, 0, 1, 4, 0, ui.RGBA(0, 0, 0, 0.36))
	pt.Fill(hr, ui.Hex("#FFFFFF"), rad)
	pt.Stroke(hr, stroke, rad, strokeW)
}

func (p *overlayPane) view(c *ui.Context) {
	if p.bmp == nil || p.capture.Image == nil {
		return
	}
	c.SetTheme(p.sessionApp().applyThemeFont(ui.DarkTheme().WithAccent(glasswork.KindDark.Inks().Accent)))
	viewW, viewH := c.Size()
	p.lastViewW, p.lastViewH = viewW, viewH
	p.drainPendingRedact()
	if p.drainPendingLiveOCR() {
		return
	}
	p.syncQRScan(viewW, viewH)
	if !p.hasSelection && p.isSnapEnabled() && p.mouseInside && p.currentSnapPolicy() == snapPolicyElement && p.session != nil && p.session.currentElemVersion() != p.lastElemVer {
		p.refreshSnapStack(p.mouseX, p.mouseY, viewW, viewH)
	}

	otherHasSelection := p.session != nil && p.session.otherSelectionPane(p) != nil
	if p.handleOverlayShortcuts(c, viewW, viewH, otherHasSelection) {
		return
	}

	p.ensureRasterCache(viewW, viewH)
	cur, redactHover := p.resolveOverlayCursorAndRedactHover(c, viewW, viewH)

	// CRITICAL ARCHITECTURE FIX:
	// `surface` (which calls HandleInput) and `renderQQGlassToolbar` are SIBLINGS
	// inside the root container! That way clicking ANY button on the QQ toolbar is
	// never intercepted or reset by `surface.HandleInput` on pointer-down!
	// Sync Space hold-to-peek every frame from live key state (matching Studio) so
	// losing focus while Space is held never leaves Peeking stuck true.
	if p.hasSelection && p.liveOCR.Active && p.liveOCR.tx.Active && !p.textEditing && p.rootHandle.FocusWithin(c) {
		p.liveOCR.tx.Peeking = c.KeyDown(ui.KeySpace)
	} else if p.liveOCR.tx.Peeking {
		p.liveOCR.tx.Peeking = false
	}

	root := ui.Box(c.Key("overlay-root")).Fill().Bind(&p.rootHandle)
	root.ObserveInput(func(ev ui.InputEvent) {
		switch ev.Kind {
		case ui.InputKeyDown:
			if p.pendingKeyCloseAction == nil && !ev.Repeat {
				p.lastKeyDown = ev.Key
				p.lastKeyCode = ev.Code
			}
		case ui.InputKeyUp:
			if p.matchesPendingKeyClose(ev) {
				p.flushPendingKeyClose()
			}
		}
	})
	if !root.Hovered() && !p.seededHover && p.mouseInside && p.dragMode == dragNone && !p.drawing && !p.movingAnn && !p.textEditing {
		p.clearHoverState()
	}
	root.Children(func() {
		surface := ui.Box(c.Key("overlay-surface")).Absolute().Fill().Focusable().Bind(&p.surfaceHandle).Cursor(cur)
		if !p.textEditing && !p.rootHandle.FocusWithin(c) {
			p.surfaceHandle.Focus(c)
		}

		snapVis := p.computeOverlaySnapVisual(surface, otherHasSelection)
		surface.HandleInput(func(ev ui.InputEvent) bool {
			return p.handleOverlaySurfaceInput(ev, viewW, viewH, otherHasSelection)
		})
		surface.Draw(func(pt *ui.Painter, r ui.Rect) {
			p.paintOverlaySurface(pt, r, otherHasSelection, snapVis, redactHover, c.Modifiers())
		})

		// SIBLING layer above `surface`: Inline canvas text editor (click-to-type directly on selection)
		if p.hasSelection && p.textEditing {
			p.renderInlineTextEditor(c, viewW, viewH)
		}

		// SIBLING layer above `surface`: Floating quick-copy pill beside active Live Text selection
		if p.hasSelection && p.liveOCR.Active && !p.liveOCR.tx.Active && !p.liveOCR.Loading && p.liveOCR.HasSelection() && !p.liveOCR.Dragging && p.dragMode == dragNone {
			p.renderLiveOCRSelectionPill(c, viewW, viewH)
			if p.session.isClosed() {
				return
			}
		}

		// SIBLING layer above `surface`: Non-destructive Magnetic Liquid Glass Translation Lens
		if p.hasSelection && p.liveOCR.Active && p.liveOCR.tx.Active && p.dragMode == dragNone && !p.drawing && !p.cutoutDragging && !p.textEditing {
			p.renderOverlayTranslateLens(c, viewW, viewH)
			if p.session.isClosed() {
				return
			}
		}

		// SIBLING layer above `surface`: Compact top-left window style chip (圆角 / 圆角+投影 / 直角)
		if p.hasSelection && p.cleanWindowBadge && p.dragMode == dragNone && !p.drawing && !p.cutoutDragging && !p.liveOCR.Dragging && !p.textEditing {
			p.renderCleanWindowCornerChip(c, viewW, viewH)
			if p.session.isClosed() {
				return
			}
		}

		// SIBLING layer above `surface`: Silent zero-friction QR code action pill (only when a QR code is found)
		if p.hasSelection && p.qrFound && p.dragMode == dragNone && !p.drawing && !p.cutoutDragging && !p.liveOCR.Active && !p.textEditing {
			p.renderQRPill(c, viewW, viewH)
			if p.session.isClosed() {
				return
			}
		}

		// SIBLING layer above `surface`: QQ-style Glasswork Liquid Glass Toolbar!
		if p.hasSelection && p.dragMode == dragNone && !p.drawing && !p.cutoutDragging && !p.liveOCR.Dragging {
			p.renderQQGlassToolbar(c, viewW, viewH)
		}

		// SIBLING layer above `surface`: Koma Strip live filmstrip dock (only visible after collecting >= 1 frame)
		if p.session != nil && p.session.stripFrameCount() > 0 && p.dragMode == dragNone && !p.drawing && !p.cutoutDragging && !p.liveOCR.Dragging {
			p.renderOverlayStripDock(c, viewW, viewH)
		}
	})
}

func (p *overlayPane) computeOverlaySnapVisual(surface ui.Element, otherHasSelection bool) overlaySnapVisual {
	var vis overlaySnapVisual
	if !p.hasSelection && !otherHasSelection && p.dragMode == dragNone {
		vis.target, vis.active = p.activeSnapTarget()
	}
	if vis.active {
		if !p.hadSnapTarget {
			// First window acquisition: appear directly on the hovered window rather than
			// sweeping in from (0,0) at the top-left corner of the monitor.
			vis.x0 = surface.Jump("snapX0", vis.target.x0)
			vis.y0 = surface.Jump("snapY0", vis.target.y0)
			vis.x1 = surface.Jump("snapX1", vis.target.x1)
			vis.y1 = surface.Jump("snapY1", vis.target.y1)
		} else {
			vis.x0 = surface.AnimateTo("snapX0", vis.target.x0, glasswork.SpringSnap)
			vis.y0 = surface.AnimateTo("snapY0", vis.target.y0, glasswork.SpringSnap)
			vis.x1 = surface.AnimateTo("snapX1", vis.target.x1, glasswork.SpringSnap)
			vis.y1 = surface.AnimateTo("snapY1", vis.target.y1, glasswork.SpringSnap)
		}
	}
	p.hadSnapTarget = vis.active
	return vis
}

// handleOverlayShortcuts processes instant overlay keyboard shortcuts (deferring
// dismissal until InputKeyUp so WM_KEYUP never leaks to the underlying window).
// Returns true when the view should stop building for this frame.
func (p *overlayPane) handleOverlayShortcuts(c *ui.Context, viewW, viewH float32, otherHasSelection bool) bool {
	if p.pendingKeyCloseAction != nil {
		return false
	}
	if c.Shortcut(0, ui.KeyEscape) {
		if p.eyedropperActive {
			p.cancelEyedropper()
			return true
		}
		if p.textEditing {
			p.cancelTextEdit()
			return true
		}
		if p.moreMenuOpen || p.barCtxOpen {
			p.moreMenuOpen = false
			p.barCtxOpen = false
			return true
		}
		if p.liveOCR.Active {
			p.exitLiveOCR()
			return true
		}
		if p.cutoutDragging {
			p.cutoutDragging = false
			return true
		}
		p.armKeyClose(c, ui.KeyEscape, func() {
			p.session.closeAll()
		})
		return p.session.isClosed()
	}
	if !p.hasSelection && !otherHasSelection {
		return p.handlePreSelectionShortcuts(c, viewW, viewH)
	}
	if p.hasSelection {
		return p.handleSelectionShortcuts(c, viewW, viewH)
	}
	return false
}

func (p *overlayPane) handlePreSelectionShortcuts(c *ui.Context, viewW, viewH float32) bool {
	if p.session != nil && p.session.stripFrameCount() > 0 {
		app := p.sessionApp()
		switch {
		case c.Shortcut(0, ui.KeyEnter):
			p.armKeyClose(c, ui.KeyEnter, func() {
				p.commitStrip(viewW, viewH, false, stripFinishCopy)
			})
			return p.session.isClosed()
		case matchPrimaryShortcut(c, ui.KeyC):
			p.armKeyClose(c, ui.KeyC, func() {
				p.commitStrip(viewW, viewH, false, stripFinishCopy)
			})
			return p.session.isClosed()
		case matchPrimaryShortcut(c, ui.KeyS):
			p.armKeyClose(c, ui.KeyS, func() {
				p.commitStrip(viewW, viewH, false, stripFinishSave)
			})
			return p.session.isClosed()
		case app.MatchLocalShortcut(c, LocalActionPin):
			p.armKeyClose(c, 0, func() {
				p.commitStrip(viewW, viewH, false, stripFinishPin)
			})
			return p.session.isClosed()
		case app.MatchLocalShortcut(c, LocalActionEditStudio):
			p.armKeyClose(c, 0, func() {
				p.commitStrip(viewW, viewH, false, stripFinishStudio)
			})
			return p.session.isClosed()
		case matchPrimaryShortcut(c, ui.KeyZ) || c.Shortcut(0, ui.KeyBackspace) || c.Shortcut(0, ui.KeyDelete):
			if rem, ok := p.session.popLastStripFrame(); ok {
				if rem > 0 {
					p.setRedactNotice(fmt.Sprintf("已移除上一张 · 剩余 %d 张", rem))
				} else {
					p.setRedactNotice("已退出多图拼接")
				}
			}
			return false
		}
	}
	if c.Shortcut(0, ui.KeySpace) {
		p.session.toggleSnap(p, viewW, viewH)
	}
	if c.Shortcut(ui.Shift, ui.KeyTab) {
		p.stepSnapHierarchy(1, false, viewW, viewH)
	} else if c.Shortcut(0, ui.KeyTab) {
		if !p.stepSnapHierarchy(-1, true, viewW, viewH) {
			p.session.cycleColorFmt(p)
		}
	}
	if c.Shortcut(0, ui.KeyM) {
		p.session.toggleRulerMode(p)
	}
	if c.Shortcut(0, ui.KeyR) {
		p.applyLastCaptureRegion(viewW, viewH)
	}
	if c.Shortcut(0, ui.KeyC) {
		target := p
		if !target.mouseInside && p.session != nil && p.session.hoverPane != nil && p.session.hoverPane.mouseInside {
			target = p.session.hoverPane
		}
		if target.mouseInside && target.capture.Image != nil {
			tw, th := target.lastViewW, target.lastViewH
			if tw <= 0 || th <= 0 {
				tw, th = viewW, viewH
			}
			px, py := target.dipToPx(target.mouseX, target.mouseY, tw, th)
			if r, g, b, ok := winapi.ColorAt(target.capture.Image, px, py); ok {
				colStr := FormatPickedColor(r, g, b, target.currentColorFmt())
				pickedCol := ui.RGB(r, g, b)
				app := p.sessionApp()
				p.armKeyClose(c, ui.KeyC, func() {
					p.session.closeAll()
					app.writeClipboardText(colStr)
					if app != nil {
						app.ShowGlobalToastColor("已复制色值 "+colStr, pickedCol)
					}
				})
				if p.session.isClosed() {
					return true
				}
			}
		}
	}
	return false
}

func (p *overlayPane) handleSelectionShortcuts(c *ui.Context, viewW, viewH float32) bool {
	app := p.sessionApp()
	switch {
	case !c.FocusTakesText() && app.MatchLocalShortcut(c, LocalActionOCR):
		p.liveOCRSkipAutoCopy = false
		p.toggleLiveOCR(viewW, viewH)
		return true
	case !c.FocusTakesText() && app.MatchLocalShortcut(c, LocalActionTranslate):
		p.toggleLiveTranslate(viewW, viewH)
		return true
	case p.liveOCR.Active && p.liveOCR.tx.Active && !c.FocusTakesText() && (c.Shortcut(0, ui.KeyEnter) || matchPrimaryShortcut(c, ui.KeyC)) && p.liveOCR.tx.HasTranslatedText():
		p.armKeyClose(c, ui.KeyEnter, func() {
			p.copyLiveTranslateText(true)
		})
		return p.session.isClosed()
	case p.liveOCR.Active && p.liveOCR.tx.Active && !c.FocusTakesText() && app.MatchLocalShortcut(c, LocalActionPin) && p.liveOCR.tx.HasTranslatedText():
		p.armKeyClose(c, 0, func() {
			p.pinLiveTranslate(viewW, viewH)
		})
		return p.session.isClosed()
	case p.liveOCR.Active && !p.liveOCR.tx.Active && !c.FocusTakesText() && matchPrimaryShortcut(c, ui.KeyA) && !p.liveOCR.Loading:
		p.liveOCR.SelectAll()
		return true
	case p.liveOCR.Active && !p.liveOCR.tx.Active && !c.FocusTakesText() && (c.Shortcut(0, ui.KeyEnter) || matchPrimaryShortcut(c, ui.KeyC)) && !p.liveOCR.Loading && p.liveOCR.HasText():
		p.armKeyClose(c, ui.KeyEnter, func() {
			p.copyLiveOCRText(true)
		})
		return p.session.isClosed()
	case c.Shortcut(0, ui.KeyEnter) && !c.FocusTakesText():
		p.armKeyClose(c, ui.KeyEnter, func() {
			if p.session != nil && p.session.stripFrameCount() > 0 {
				p.commitStrip(viewW, viewH, true, stripFinishCopy)
				return
			}
			p.commitCopy(viewW, viewH)
		})
		return p.session.isClosed()
	case !c.FocusTakesText() && !p.liveOCR.Active && app.MatchLocalShortcut(c, LocalActionStripFrame):
		p.collectStripFrame(viewW, viewH)
		return true
	case matchPrimaryShortcut(c, ui.KeyC) && !c.FocusTakesText():
		p.armKeyClose(c, ui.KeyC, func() {
			if p.session != nil && p.session.stripFrameCount() > 0 {
				p.commitStrip(viewW, viewH, true, stripFinishCopy)
				return
			}
			p.commitCopy(viewW, viewH)
		})
		return p.session.isClosed()
	case matchPrimaryShortcut(c, ui.KeyS):
		p.armKeyClose(c, ui.KeyS, func() {
			if p.session != nil && p.session.stripFrameCount() > 0 {
				p.commitStrip(viewW, viewH, true, stripFinishSave)
				return
			}
			p.commitSave(viewW, viewH)
		})
		return p.session.isClosed()
	case !c.FocusTakesText() && app.MatchLocalShortcut(c, LocalActionPin):
		p.armKeyClose(c, 0, func() {
			if p.session != nil && p.session.stripFrameCount() > 0 {
				p.commitStrip(viewW, viewH, true, stripFinishPin)
				return
			}
			p.commitPin(viewW, viewH)
		})
		return p.session.isClosed()
	case p.capture.HDR != nil && p.splicedImg == nil && (p.session == nil || p.session.stripFrameCount() == 0) && c.Shortcut(ui.Shift, ui.KeyS) && !c.FocusTakesText():
		p.armKeyClose(c, ui.KeyS, func() {
			p.commitSaveHDR(viewW, viewH)
		})
		return p.session.isClosed()
	case !c.FocusTakesText() && app.MatchLocalShortcut(c, LocalActionEditStudio):
		p.armKeyClose(c, 0, func() {
			if p.session != nil && p.session.stripFrameCount() > 0 {
				p.commitStrip(viewW, viewH, true, stripFinishStudio)
				return
			}
			p.commitEdit(viewW, viewH)
		})
		return p.session.isClosed()
	case !c.FocusTakesText() && p.splicedImg == nil && app.MatchLocalShortcut(c, LocalActionLongCapture):
		p.armKeyClose(c, 0, func() {
			p.commitLongCapture(viewW, viewH)
		})
		return p.session.isClosed()
	}

	if c.FocusTakesText() {
		return false
	}
	if matchPrimaryShortcut(c, ui.KeyZ) {
		p.undo()
	}
	if matchRedoShortcut(c) {
		p.redo()
	}
	if app.MatchLocalShortcut(c, LocalActionSmartRedact) {
		p.triggerSmartRedact(viewW, viewH)
	}
	if app.MatchLocalShortcut(c, LocalActionWindowStyle) {
		p.cycleCleanWindowMode()
	}
	if matchPrimaryShortcut(c, ui.KeyD) && p.selectedAnn() != nil {
		p.duplicateSelectedAnn(16, 16)
	}
	if (p.eyedropperActive || p.dragMode != dragNone) && p.mouseInside && p.capture.Image != nil && c.Shortcut(0, ui.KeyC) {
		px, py := p.dipToPx(p.mouseX, p.mouseY, viewW, viewH)
		if r, g, b, ok := p.sampleOverlayColorAt(px, py, viewW, viewH); ok {
			colStr := FormatPickedColor(r, g, b, p.currentColorFmt())
			app.writeClipboardText(colStr)
			if p.eyedropperActive {
				p.cancelEyedropper()
			}
			p.setRedactNotice("已复制色值 " + colStr)
			if app != nil {
				app.ShowGlobalToastColor("已复制色值 "+colStr, ui.RGB(r, g, b))
			}
		}
		return false
	}
	if c.Shortcut(0, ui.KeyI) && (p.activeTool != canvas.ToolSelect || p.selectedAnn() != nil) && p.activeTool != canvas.ToolCutout && !p.liveOCR.Active {
		p.toggleEyedropper()
	}
	if (c.Shortcut(0, ui.KeyDelete) || c.Shortcut(0, ui.KeyBackspace)) && p.selectedAnn() != nil {
		p.deleteAnnotationAt(p.selectedIdx)
	}

	// Pixel-precise keyboard nudging for selected annotation or selection box
	for _, d := range arrowNudgeDirs {
		if c.Shortcut(0, d.key) {
			if ann := p.selectedAnn(); ann != nil {
				p.pushUndo()
				ann.Translate(float32(d.dx), float32(d.dy))
				p.effectDirty = true
			} else {
				p.nudgeSelection(d.dx, d.dy, false, false, viewW, viewH)
			}
			break
		}
		if c.Shortcut(ui.Shift, d.key) {
			if ann := p.selectedAnn(); ann != nil {
				p.pushUndo()
				ann.Translate(float32(d.dx*10), float32(d.dy*10))
				p.effectDirty = true
			} else {
				p.nudgeSelection(d.dx, d.dy, true, false, viewW, viewH)
			}
			break
		}
		if c.Shortcut(ui.Alt, d.key) && p.selectedIdx < 0 {
			p.nudgeSelection(d.dx, d.dy, false, true, viewW, viewH)
			break
		}
	}

	if c.Shortcut(0, ui.KeyBracketLeft) {
		p.stepActiveSize(p.activeTool, -1)
	}
	if c.Shortcut(0, ui.KeyBracketRight) {
		p.stepActiveSize(p.activeTool, 1)
	}
	if c.Shortcut(0, ui.KeyB) {
		p.commitTextEdit()
		p.exitLiveOCR()
		if p.activeTool == canvas.ToolPixelate && p.mosaicStyle == canvas.MosaicBlur {
			p.activeTool = canvas.ToolSelect
		} else {
			p.activeTool = canvas.ToolPixelate
			p.mosaicStyle = canvas.MosaicBlur
			p.selectedIdx = -1
		}
	}
	for _, sk := range overlayToolKeys {
		if c.Shortcut(0, sk.k) {
			p.toggleTool(sk.t)
			break
		}
	}
	return false
}

func (p *overlayPane) resolveOverlayCursorAndRedactHover(c *ui.Context, viewW, viewH float32) (ui.Cursor, overlayRedactHover) {
	hover := overlayRedactHover{removeIdx: -1}
	cur := ui.CursorCrosshair
	if !p.hasSelection || p.dragMode != dragNone {
		return cur, hover
	}

	switch {
	case p.eyedropperActive:
		return ui.CursorCrosshair, hover
	case p.isResizingAnn():
		return canvas.HandleCursor(p.resizingHandle), hover
	case p.liveOCR.Active:
		m := p.hitHandle(p.mouseX, p.mouseY)
		fallback := ui.CursorDefault
		if m == dragMove && (p.liveOCR.Dragging || p.liveOCR.HoverValid) {
			fallback = ui.CursorText
		}
		return resizeCursorForMode(m, fallback), hover
	case p.movingAnn:
		return ui.CursorMove, hover
	}

	hoverAnnOrHandle := false
	if p.mouseInside && !p.drawing && !p.cutoutDragging && p.selectedAnn() != nil && p.activeTool != canvas.ToolCutout {
		mpx, mpy := p.dipToPxF(p.mouseX, p.mouseY, viewW, viewH)
		if hk := p.selectedHandleAt(mpx, mpy, p.hitTolPx(handleHitTolDip, viewW), p.pxToDipScale(viewW, viewH)); hk != canvas.HandleNone {
			p.clearSnapHoverState()
			if p.stepSnapVisual(time.Now(), p.activeTool, false, c.Preferences().ReduceMotion) {
				c.Invalidate()
			}
			return canvas.HandleCursor(hk), hover
		}
	}

	if p.mouseInside && !p.drawing && !p.cutoutDragging && !p.textEditing &&
		p.activeTool != canvas.ToolSelect && toolAllowsDirectAnnotHit(p.activeTool) && len(p.annotations) > 0 {
		x0, y0, x1, y1 := p.normSel()
		if p.mouseX >= x0 && p.mouseX <= x1 && p.mouseY >= y0 && p.mouseY <= y1 {
			mpx, mpy := p.dipToPxF(p.mouseX, p.mouseY, viewW, viewH)
			if canvas.HitTestAnnotation(p.annotations, mpx, mpy, p.hitTolPx(directHitTolDip(p.activeTool), viewW)) >= 0 {
				hoverAnnOrHandle = true
				cur = ui.CursorMove
				p.clearSnapHoverState()
			}
		}
	}

	mods := c.Modifiers()
	altLineMode := mods&ui.Alt != 0
	if !hoverAnnOrHandle {
		switch {
		case p.activeTool == canvas.ToolText:
			cur = ui.CursorText
		case p.activeTool == canvas.ToolCutout:
			cur = ui.CursorCrosshair
		case p.activeTool == canvas.ToolPixelate && !p.drawing && p.mouseInside:
			mpx, mpy := p.dipToPxF(p.mouseX, p.mouseY, viewW, viewH)
			if hit := hitRedactionAnnotation(p.annotations, mpx, mpy); hit >= 0 {
				hover.removeIdx = hit
				cur = ui.CursorPointer
			} else if w, ok, isLine := findRedactWordAt(p.ocrWords, p.ocrLines, altLineMode, mpx, mpy); ok {
				hover.word, hover.hasWord, hover.isLine = w, true, isLine
				cur = ui.CursorPointer
			}
		case toolSupportsSnapHover(p.activeTool) && !p.drawing && p.mouseInside:
			p.snapImmediate = c.Preferences().ReduceMotion
			mpx, mpy := p.dipToPxF(p.mouseX, p.mouseY, viewW, viewH)
			p.updateSnapHover(p.overlaySnapInput(p.activeTool, mpx, mpy, viewW, viewH, mods, false))
			if delay := p.snapHoverPendingDelay(time.Now()); delay > 0 {
				c.After(delay + 12*time.Millisecond)
			}
		case p.activeTool == canvas.ToolSelect:
			m := p.hitHandle(p.mouseX, p.mouseY)
			fallback := ui.CursorCrosshair
			if m == dragMove {
				fallback = ui.CursorMove
			}
			cur = resizeCursorForMode(m, fallback)
		}
	}
	if p.stepSnapVisual(time.Now(), p.activeTool, p.hasSelection && !p.liveOCR.Active && !p.eyedropperActive && p.mouseInside && !hoverAnnOrHandle, c.Preferences().ReduceMotion) {
		c.Invalidate()
	}
	return cur, hover
}

func (p *overlayPane) handleOverlaySurfaceInput(ev ui.InputEvent, viewW, viewH float32, otherHasSelection bool) bool {
	if p.pendingKeyCloseAction != nil {
		return ev.Kind != ui.InputPointerMove
	}
	switch ev.Kind {
	case ui.InputScroll:
		if !p.hasSelection && !otherHasSelection && p.dragMode == dragNone && p.isSnapEnabled() {
			if step := stepScrollWheel(&p.snapWheelAccum, ev, 28); step < 0 {
				p.stepSnapHierarchy(1, false, viewW, viewH)
			} else if step > 0 {
				p.stepSnapHierarchy(-1, false, viewW, viewH)
			}
			return true
		}
		return false

	case ui.InputKeyDown:
		if ((!p.hasSelection && !otherHasSelection) || p.eyedropperActive) && !ev.Repeat && (ev.Code == ui.CodeShiftLeft || ev.Code == ui.CodeShiftRight) {
			p.session.cycleColorFmt(p)
			return true
		}
		return false

	case ui.InputPointerMove:
		return p.handleOverlayPointerMove(ev, viewW, viewH)

	case ui.InputPointerDown:
		return p.handleOverlayPointerDown(ev, viewW, viewH)

	case ui.InputPointerUp:
		return p.handleOverlayPointerUp(ev, viewW, viewH)
	}
	return false
}

func (p *overlayPane) handleOverlayPointerMove(ev ui.InputEvent, viewW, viewH float32) bool {
	p.seededHover = false
	p.mouseX, p.mouseY = ev.X, ev.Y
	if p.session != nil && p.session.otherSelectionPane(p) != nil {
		p.clearHoverState()
		return true
	}
	p.mouseInside = true
	if p.session != nil && !p.hasSelection && p.dragMode == dragNone {
		p.session.activateHoverPane(p)
	}

	if p.liveOCR.Active && p.liveOCR.Dragging {
		x0, y0, x1, y1 := p.normSel()
		px, py := p.dipToPxF(clamp32(ev.X, x0, x1), clamp32(ev.Y, y0, y1), viewW, viewH)
		p.liveOCR.PointerMove(px, py)
		return true
	}

	if p.isResizingAnn() {
		x0, y0, x1, y1 := p.normSel()
		px, py := p.dipToPxF(clamp32(ev.X, x0, x1), clamp32(ev.Y, y0, y1), viewW, viewH)
		if p.updateHandleResize(px, py, ev.Mods&ui.Shift != 0, ev.Mods&ui.Alt != 0, false) {
			return true
		}
	}

	if p.movingAnn {
		px, py := p.dipToPxF(ev.X, ev.Y, viewW, viewH)
		if p.moveSelectedAnn(px, py, p.hitTolPx(3, viewW), true) {
			return true
		}
	}

	if p.cutoutDragging {
		p.cutoutCurX, p.cutoutCurY = p.viewToLocalSelPx(ev.X, ev.Y, viewW, viewH)
		return true
	}

	if p.drawing {
		x0, y0, x1, y1 := p.normSel()
		px, py := p.dipToPxF(clamp32(ev.X, x0, x1), clamp32(ev.Y, y0, y1), viewW, viewH)
		p.updateDraftWithSnap(px, py, ev.X, ev.Y, ev.Mods&ui.Shift != 0)
		return true
	}

	if p.dragMode == dragNone {
		if !p.hasSelection {
			if p.isSnapEnabled() {
				p.refreshSnapStack(ev.X, ev.Y, viewW, viewH)
			} else {
				p.hoveredWinIdx = -1
				p.snapStack = nil
				p.snapLevel = 0
				p.snapPinned = false
			}
			if p.isRulerMode() {
				px, py := p.dipToPx(ev.X, ev.Y, viewW, viewH)
				if px != p.lastMeasurePxX || py != p.lastMeasurePxY {
					p.lastMeasure = winapi.MeasureEdges(p.capture.Image, px, py, 28)
					p.lastMeasurePxX, p.lastMeasurePxY = px, py
				}
			}
		} else if p.liveOCR.Active {
			x0, y0, x1, y1 := p.normSel()
			if ev.X >= x0 && ev.X <= x1 && ev.Y >= y0 && ev.Y <= y1 {
				px, py := p.dipToPxF(ev.X, ev.Y, viewW, viewH)
				p.liveOCR.UpdateHover(px, py)
			} else {
				p.liveOCR.ClearHover()
			}
		} else if p.activeTool == canvas.ToolMeasure {
			px, py := p.dipToPx(ev.X, ev.Y, viewW, viewH)
			if px != p.lastMeasurePxX || py != p.lastMeasurePxY {
				img, region, off := p.activeContentImageAndOffset(viewW, viewH)
				lx, ly := px-off.X, py-off.Y
				if img != nil && image.Pt(lx, ly).In(region) {
					m := winapi.MeasureEdges(img, lx, ly, 28)
					if m.Valid {
						m.OriginX += off.X
						m.OriginY += off.Y
						m.Left += off.X
						m.Right += off.X
						m.Top += off.Y
						m.Bottom += off.Y
					}
					p.lastMeasure = m
				} else {
					p.lastMeasure = winapi.MeasureResult{}
				}
				p.lastMeasurePxX, p.lastMeasurePxY = px, py
			}
		} else if toolSupportsSnapHover(p.activeTool) && !p.eyedropperActive && !p.isResizingAnn() && !p.movingAnn {
			mpx, mpy := p.dipToPxF(ev.X, ev.Y, viewW, viewH)
			overExisting := p.selectedHandleAt(mpx, mpy, p.hitTolPx(handleHitTolDip, viewW), p.pxToDipScale(viewW, viewH)) != canvas.HandleNone ||
				(toolAllowsDirectAnnotHit(p.activeTool) && len(p.annotations) > 0 &&
					canvas.HitTestAnnotation(p.annotations, mpx, mpy, p.hitTolPx(directHitTolDip(p.activeTool), viewW)) >= 0)
			if overExisting {
				p.clearSnapHoverState()
			} else {
				p.updateSnapHover(p.overlaySnapInput(p.activeTool, mpx, mpy, viewW, viewH, ev.Mods, false))
			}
		}
		return true
	}

	var oldPx image.Rectangle
	if p.splicedImg != nil && p.dragMode == dragMove {
		oldPx = p.selectionPxRect(viewW, viewH)
	}
	p.selX0, p.selY0, p.selX1, p.selY1 = applyRect8Drag(
		p.dragMode,
		p.origX0, p.origY0, p.origX1, p.origY1,
		p.dragStartX, p.dragStartY, ev.X, ev.Y,
		viewW, viewH, ev.Mods&ui.Shift != 0, ev.Mods&ui.Alt != 0,
	)
	if p.splicedImg != nil && p.dragMode == dragMove {
		newPx := p.selectionPxRect(viewW, viewH)
		adx := float32(newPx.Min.X - oldPx.Min.X)
		ady := float32(newPx.Min.Y - oldPx.Min.Y)
		if adx != 0 || ady != 0 {
			for i := range p.annotations {
				p.annotations[i].Translate(adx, ady)
			}
			p.loupe.invalidate()
		}
	}
	if p.dragMode != dragCreate {
		p.effectDirty = true
	}
	return true
}

func (p *overlayPane) handleOverlayPointerDown(ev ui.InputEvent, viewW, viewH float32) bool {
	p.seededHover = false
	p.pendingRightExit = false
	p.pendingDblClickCopy = false
	if (ev.Button == 0 || ev.Button == 1) && (p.moreMenuOpen || p.barCtxOpen) {
		p.moreMenuOpen = false
		p.barCtxOpen = false
		return true
	}
	if ev.Button == 1 {
		if p.eyedropperActive {
			p.cancelEyedropper()
			return true
		}
		if p.textEditing {
			p.cancelTextEdit()
			return true
		}
		if p.liveOCR.Active {
			p.exitLiveOCR()
			return true
		}
		if p.cutoutDragging {
			p.cutoutDragging = false
			return true
		}
		if p.hasSelection {
			p.resetSelection()
			p.refreshHoverAfterRightClick(ev.X, ev.Y, viewW, viewH)
		} else if p.session != nil && p.session.clearOtherSelections(p) {
			p.session.activateHoverPane(p)
			p.refreshHoverAfterRightClick(ev.X, ev.Y, viewW, viewH)
		} else {
			// Defer closing until InputPointerUp so this overlay holds mouse capture
			// and swallows WM_RBUTTONUP (preventing the underlying window's context menu).
			p.pendingRightExit = true
		}
		return true
	}
	if ev.Button != 0 {
		return false
	}

	hadOtherSel := false
	if p.session != nil {
		hadOtherSel = p.session.clearOtherSelections(p)
		p.session.activateHoverPane(p)
	}
	p.mouseX, p.mouseY = ev.X, ev.Y
	p.mouseInside = true

	// Clicking anywhere on the canvas while inline text is open commits it first.
	if p.textEditing {
		p.commitTextEdit()
		if p.activeTool != canvas.ToolText || !p.hasSelection {
			return true
		}
		x0, y0, x1, y1 := p.normSel()
		if ev.X < x0 || ev.X > x1 || ev.Y < y0 || ev.Y > y1 {
			return true
		}
		px, py := p.dipToPxF(ev.X, ev.Y, viewW, viewH)
		if canvas.HitTestAnnotation(p.annotations, px, py, p.hitTolPx(directHitTolDip(p.activeTool), viewW)) < 0 {
			return true
		}
	}

	if p.hasSelection && p.handleOverlaySelectionPointerDown(ev, viewW, viewH) {
		return true
	}

	hadSel := p.hasSelection || hadOtherSel
	p.resetSelection()
	if hadSel {
		p.hoveredWinIdx = -1
		p.hadSnapTarget = false
	}
	p.dragMode = dragCreate
	p.dragStartX, p.dragStartY = ev.X, ev.Y
	p.selX0, p.selY0 = ev.X, ev.Y
	p.selX1, p.selY1 = ev.X, ev.Y
	return true
}

func (p *overlayPane) handleOverlaySelectionPointerDown(ev ui.InputEvent, viewW, viewH float32) bool {
	if p.eyedropperActive && p.capture.Image != nil {
		ipx, ipy := p.dipToPx(ev.X, ev.Y, viewW, viewH)
		if r, g, b, ok := p.sampleOverlayColorAt(ipx, ipy, viewW, viewH); ok {
			p.setCustomColor(ui.RGB(r, g, b))
		} else {
			p.cancelEyedropper()
		}
		return true
	}

	x0, y0, x1, y1 := p.normSel()
	insideSel := ev.X >= x0 && ev.X <= x1 && ev.Y >= y0 && ev.Y <= y1

	if !p.liveOCR.Active && p.activeTool != canvas.ToolCutout && p.selectedAnn() != nil {
		px, py := p.dipToPxF(ev.X, ev.Y, viewW, viewH)
		if p.tryStartSelectedHandleDrag(px, py, p.hitTolPx(handleHitTolDip, viewW), p.pxToDipScale(viewW, viewH)) {
			return true
		}
	}

	if p.liveOCR.Active {
		mode := p.hitHandle(ev.X, ev.Y)
		if mode != dragNone && mode != dragMove {
			p.startSelectionDrag(mode, ev.X, ev.Y)
			return true
		}
		if insideSel {
			px, py := p.dipToPxF(ev.X, ev.Y, viewW, viewH)
			p.liveOCR.PointerDown(px, py, ev.Clicks, ev.Mods)
			if clickedTx := p.liveOCR.tx.TakeClickedBlockText(); clickedTx != "" {
				p.liveOCRHost(viewW, viewH).CopyExplicitText(clickedTx, false, "已复制此段译文 (%d 字)")
			}
			return true
		}
	}

	if p.activeTool != canvas.ToolSelect && insideSel {
		px, py := p.dipToPxF(ev.X, ev.Y, viewW, viewH)
		if toolAllowsDirectAnnotHit(p.activeTool) && len(p.annotations) > 0 {
			if hit := canvas.HitTestAnnotation(p.annotations, px, py, p.hitTolPx(directHitTolDip(p.activeTool), viewW)); hit >= 0 {
				return p.beginDirectAnnotationInteract(hit, px, py, ev.Clicks, ev.Mods, p.activeTool, p.beginInlineTextEdit)
			}
		}
		switch p.activeTool {
		case canvas.ToolCounter:
			p.placeCounter(px, py)
			return true

		case canvas.ToolText:
			p.beginInlineTextNew(px, py)
			return true

		case canvas.ToolMeasure:
			ipx, ipy := p.dipToPx(ev.X, ev.Y, viewW, viewH)
			img, _, off := p.activeContentImageAndOffset(viewW, viewH)
			p.placeMeasureAt(img, ipx, ipy, off, 28, true)
			return true

		case canvas.ToolCutout:
			lx, ly := p.viewToLocalSelPx(ev.X, ev.Y, viewW, viewH)
			p.cutoutDragging = true
			p.cutoutStartX, p.cutoutStartY = lx, ly
			p.cutoutCurX, p.cutoutCurY = lx, ly
			p.selectedIdx = -1
			return true

		default:
			p.beginDraftWithSnap(p.activeTool, px, py, ev.X, ev.Y, ev.Mods, true, p.overlaySnapInput(p.activeTool, px, py, viewW, viewH, ev.Mods, false))
			return true
		}
	}

	mode := p.hitHandle(ev.X, ev.Y)
	// When in ToolSelect inside selection (not grabbing a resize handle), allow
	// selecting/dragging/editing existing annotations directly on the overlay!
	if p.activeTool == canvas.ToolSelect && mode == dragMove && len(p.annotations) > 0 {
		px, py := p.dipToPxF(ev.X, ev.Y, viewW, viewH)
		if hit := canvas.HitTestAnnotation(p.annotations, px, py, p.hitTolPx(directHitTolDip(p.activeTool), viewW)); hit >= 0 {
			return p.beginDirectAnnotationInteract(hit, px, py, ev.Clicks, ev.Mods, p.activeTool, p.beginInlineTextEdit)
		}
		p.selectedIdx = -1
	}

	if mode == dragMove && ev.Clicks >= 2 && p.activeTool == canvas.ToolSelect {
		p.pendingDblClickCopy = true
		return true
	}
	if mode != dragNone && (p.activeTool == canvas.ToolSelect || mode != dragMove) {
		p.startSelectionDrag(mode, ev.X, ev.Y)
		return true
	}
	return false
}

func (p *overlayPane) handleOverlayPointerUp(ev ui.InputEvent, viewW, viewH float32) bool {
	if ev.Button == 1 {
		shouldExit := p.pendingRightExit
		p.pendingRightExit = false
		if shouldExit && !ev.Canceled {
			p.session.closeAll()
		}
		return true
	}
	if ev.Button != 0 {
		return false
	}
	if p.pendingDblClickCopy {
		p.pendingDblClickCopy = false
		if !ev.Canceled {
			if p.session != nil && p.session.stripFrameCount() > 0 {
				p.commitStrip(viewW, viewH, true, stripFinishCopy)
			} else {
				p.commitCopy(viewW, viewH)
			}
		}
		return true
	}
	if p.liveOCR.Active && p.liveOCR.Dragging {
		x0, y0, x1, y1 := p.normSel()
		px, py := p.dipToPxF(clamp32(ev.X, x0, x1), clamp32(ev.Y, y0, y1), viewW, viewH)
		p.liveOCR.PointerUp(px, py, ev.Mods, ev.Canceled)
		return true
	}
	if p.isResizingAnn() {
		p.finishHandleResize(ev.Canceled)
		return true
	}
	if p.movingAnn {
		if idx := p.finishMovingAnn(ev.Canceled); idx >= 0 {
			p.beginInlineTextEdit(idx)
		}
		return true
	}
	if p.cutoutDragging {
		p.cutoutDragging = false
		if !ev.Canceled {
			curImg, region, _ := p.activeContentImageAndOffset(viewW, viewH)
			if curImg != nil && !region.Empty() {
				band := cutout.ResolveBand(region.Dx(), region.Dy(), p.cutoutStartX, p.cutoutStartY, p.cutoutCurX, p.cutoutCurY, p.cutoutAxisMode, ev.Mods&ui.Alt != 0)
				if band.Valid {
					p.applyCutout(viewW, viewH, band)
				}
			}
		}
		return true
	}
	if p.drawing {
		_, region, offset := p.activeContentImageAndOffset(viewW, viewH)
		p.finishDraftOrClickWithSnap(ev.Canceled, ev.Mods&ui.Alt != 0, ev.Mods, region.Add(offset), p.ocrWords, p.ocrLines, true)
		return true
	}

	mode := p.dragMode
	p.dragMode = dragNone
	if ev.Canceled {
		return true
	}
	if mode == dragCreate {
		x0, y0, x1, y1 := p.normSel()
		if x1-x0 < 5 && y1-y0 < 5 {
			if target, ok := p.activeSnapTarget(); ok {
				p.selX0, p.selY0, p.selX1, p.selY1 = target.x0, target.y0, target.x1, target.y1
				p.hasSelection = true
				p.applyWindowCaptureStyleForSelection(target)
				p.dispatchCaptureModeAction(viewW, viewH)
				return true
			}
			p.hasSelection = false
			return true
		}
		p.selX0, p.selY0, p.selX1, p.selY1 = x0, y0, x1, y1
		p.hasSelection = true
		p.dispatchCaptureModeAction(viewW, viewH)
	} else if mode != dragNone {
		p.selX0, p.selY0, p.selX1, p.selY1 = p.normSel()
		if mode != dragMove && p.cleanWindowAuto {
			p.cleanWindow = false
			p.cleanWindowAuto = false
			p.cleanWindowBadge = false
			p.cleanWindowShadow = false
		}
		wasLiveOCR := p.liveOCR.Active
		wasTranslate := p.liveOCR.tx.Active || p.liveOCR.tx.PendingAfterOCR
		prevEng := p.liveOCR.Engine
		p.clearRedactCache()
		p.invalidateSnapHover()
		if p.splicedImg != nil && mode == dragMove {
			p.resetQRState()
		}
		if wasTranslate {
			p.liveOCR.tx.DragOffX = 0
			p.liveOCR.tx.DragOffY = 0
			p.enterLiveTranslate(viewW, viewH, true)
		} else if wasLiveOCR {
			p.startLiveOCR(viewW, viewH, prevEng, true)
		}
	}
	return true
}

func (p *overlayPane) paintOverlaySurface(pt *ui.Painter, r ui.Rect, otherHasSelection bool, snap overlaySnapVisual, hover overlayRedactHover, mods ui.Modifiers) {
	if p.bmp == nil || p.capture.Image == nil {
		return
	}
	pt.Image(p.bmp, r, ui.FillBox)
	veil := ui.RGBA(0, 0, 0, 0.42)

	showBox := p.dragMode == dragCreate || p.hasSelection
	var bx0, by0, bx1, by1 float32
	winSnapTitle := ""

	if showBox {
		bx0, by0, bx1, by1 = p.normSel()
	} else if snap.active {
		bx0, by0, bx1, by1 = snap.x0, snap.y0, snap.x1, snap.y1
		winSnapTitle = snap.target.title
		showBox = true
	}

	if showBox && bx1-bx0 >= 2 && by1-by0 >= 2 {
		p.paintOverlaySelectionBox(pt, r, veil, bx0, by0, bx1, by1, winSnapTitle, snap, hover, mods)
	} else {
		pt.Fill(r, veil, 0)
	}

	if p.isRulerMode() && !p.hasSelection && !otherHasSelection && p.mouseInside && p.lastMeasure.Valid {
		p.paintOverlayPreSelectionRuler(pt, r)
	}

	if p.mouseInside && !otherHasSelection && (!p.hasSelection || p.dragMode != dragNone || p.eyedropperActive) {
		if p.dragMode == dragNone && !p.isSnapEnabled() && !p.eyedropperActive {
			guide := ui.RGBA(255, 255, 255, 0.35)
			pt.Line(0, p.mouseY, r.W, p.mouseY, 1, guide)
			pt.Line(p.mouseX, 0, p.mouseX, r.H, 1, guide)
		}
		p.drawGlassworkLoupe(pt, r)
	}
}

func (p *overlayPane) paintOverlaySelectionBox(
	pt *ui.Painter,
	r ui.Rect,
	veil ui.Color,
	bx0, by0, bx1, by1 float32,
	winSnapTitle string,
	snap overlaySnapVisual,
	hover overlayRedactHover,
	mods ui.Modifiers,
) {
	selRect := ui.Rect{X: bx0, Y: by0, W: bx1 - bx0, H: by1 - by0}

	var boxRadius float32
	if p.hasSelection && p.cleanWindow && p.cleanWindowRadius > 0 {
		boxRadius = min(p.cleanWindowRadius, min(selRect.W, selRect.H)*0.5)
	} else if !p.hasSelection && snap.active && snap.target.isWindow && !snap.target.maximized && snap.target.cornerRadius > 0 {
		boxRadius = min(float32(snap.target.cornerRadius), min(selRect.W, selRect.H)*0.5)
	}

	drawSelectionOverlay := func() {
		iw := float32(p.capture.Image.Bounds().Dx())
		ih := float32(p.capture.Image.Bounds().Dy())
		pxToDipX := r.W / max(1, iw)
		pxToDipY := r.H / max(1, ih)
		scale := (pxToDipX + pxToDipY) * 0.5

		if p.selEffectBmp != nil {
			er := p.selEffectRect
			dstR := ui.Rect{
				X: float32(er.Min.X) * pxToDipX,
				Y: float32(er.Min.Y) * pxToDipY,
				W: float32(er.Dx()) * pxToDipX,
				H: float32(er.Dy()) * pxToDipY,
			}
			pt.Image(p.selEffectBmp, dstR, ui.FillBox)
		} else if p.splicedBmp != nil {
			pt.Image(p.splicedBmp, selRect, ui.FillBox)
		}
		p.drawAnnotationsAndRedactHints(pt, 0, 0, pxToDipX, pxToDipY, p.activeTool, p.liveOCR.Active, p.mouseInside, hover.removeIdx, hover.word, hover.hasWord, hover.isLine)
		if p.liveOCR.Active {
			p.liveOCR.Draw(pt, selRect, 0, 0, pxToDipX, pxToDipY, pt.Preferences().ReduceMotion)
		}
		if !p.liveOCR.Active && p.activeTool == canvas.ToolMeasure && p.mouseInside && p.lastMeasure.Valid {
			m := p.lastMeasure
			preview := canvas.Annotation{
				Kind:       canvas.ToolMeasure,
				Start:      canvas.PointF{X: float32(m.OriginX), Y: float32(m.OriginY)},
				Color:      p.activeColor(),
				MeasLeft:   m.Left,
				MeasRight:  m.Right,
				MeasTop:    m.Top,
				MeasBottom: m.Bottom,
			}
			canvas.DrawAnnotationLive(pt, preview, 0, 0, scale, false, true)
		}
		if !p.liveOCR.Active && p.activeTool == canvas.ToolCutout && p.cutoutDragging {
			curImg, region, _ := p.activeContentImageAndOffset(r.W, r.H)
			if curImg != nil && !region.Empty() {
				cw, ch := region.Dx(), region.Dy()
				band := cutout.ResolveBand(cw, ch, p.cutoutStartX, p.cutoutStartY, p.cutoutCurX, p.cutoutCurY, p.cutoutAxisMode, mods&ui.Alt != 0)
				cutout.DrawPreview(pt, selRect, cw, ch, band, glasswork.KindDark.Inks().Accent)
			}
		}
	}

	needSelOverlay := p.hasSelection && (p.splicedBmp != nil ||
		p.selEffectBmp != nil ||
		len(p.annotations) > 0 ||
		p.drawing ||
		p.cutoutDragging ||
		p.liveOCR.Active ||
		(p.snapVis.active && p.snapVis.alpha.val > 0.015) ||
		(p.mouseInside && (p.activeTool == canvas.ToolPixelate || p.activeTool == canvas.ToolMeasure || (p.magneticSnap && toolSupportsSnapHover(p.activeTool)))))

	// Skip live drop-shadow blur during any active drag/draw interaction so
	// 120Hz cursor tracking stays zero-jank.
	showLiveShadow := boxRadius > 0.5 &&
		p.hasSelection && p.cleanWindow && p.cleanWindowShadow &&
		p.dragMode == dragNone && !p.drawing && !p.cutoutDragging && !p.movingAnn && !p.liveOCR.Dragging

	if showLiveShadow {
		pt.Fill(r, veil, 0)
		pt.Shadow(selRect, boxRadius, 0, 10, 26, 0, ui.RGBA(0, 0, 0, 0.36))
		pt.Clip(selRect, boxRadius, func() {
			pt.Image(p.bmp, r, ui.FillBox)
			if needSelOverlay {
				drawSelectionOverlay()
			}
		})
	} else {
		// Veil the 4 non-overlapping outer strips around selRect (zero overdraw
		// inside the selection interior).
		pt.Fill(ui.Rect{X: 0, Y: 0, W: r.W, H: by0}, veil, 0)
		pt.Fill(ui.Rect{X: 0, Y: by1, W: r.W, H: r.H - by1}, veil, 0)
		pt.Fill(ui.Rect{X: 0, Y: by0, W: bx0, H: by1 - by0}, veil, 0)
		pt.Fill(ui.Rect{X: bx1, Y: by0, W: r.W - bx1, H: by1 - by0}, veil, 0)

		if boxRadius > 0.5 {
			// Scissor-clip only the 4 tiny corner tiles (typically ~9x9 DIP each)
			// instead of overdrawing the entire screen bitmap a second time.
			cr := min(float32(math.Ceil(float64(boxRadius)))+1, min(selRect.W, selRect.H)*0.5)
			corners := [4]ui.Rect{
				{X: bx0, Y: by0, W: cr, H: cr},
				{X: bx1 - cr, Y: by0, W: cr, H: cr},
				{X: bx0, Y: by1 - cr, W: cr, H: cr},
				{X: bx1 - cr, Y: by1 - cr, W: cr, H: cr},
			}
			for _, cRect := range corners {
				pt.Clip(cRect, 0, func() {
					pt.Fill(cRect, veil, 0)
					pt.Clip(selRect, boxRadius, func() {
						pt.Image(p.bmp, r, ui.FillBox)
					})
				})
			}
		}

		if needSelOverlay {
			pt.Clip(selRect, boxRadius, drawSelectionOverlay)
		}
	}

	outerStrokeR := float32(4)
	innerStrokeR := float32(3)
	if boxRadius > 0.5 {
		outerStrokeR = boxRadius + 1
		innerStrokeR = boxRadius
	}
	// Pure Dual-Contrast Leica EVF Viewfinder Frame: deep obsidian outer hairline + razor-crisp pure white core
	// (color-neutral so it never collides with red, blue, or green annotations on any background!)
	pt.Stroke(ui.Rect{X: selRect.X - 1.5, Y: selRect.Y - 1.5, W: selRect.W + 3, H: selRect.H + 3}, ui.RGBA(0, 0, 0, 0.52), outerStrokeR+0.5, 1.5)
	pt.Stroke(selRect, ui.Hex("#FFFFFF").Alpha(0.96), innerStrokeR, 1.5)

	// Pre-selection window/element snap: luminous corner viewfinder brackets with subtle vermilion lock glow
	if !p.hasSelection && snap.active && selRect.W >= 36 && selRect.H >= 36 {
		arm := min(float32(16), min(selRect.W, selRect.H)*0.22)
		cr := min(max(boxRadius, 3), arm*0.55)
		drawCornerBrackets(pt, bx0, by0, bx1, by1, arm, cr, 4.2, glasswork.KindDark.Inks().Accent.Alpha(0.38))
		drawCornerBrackets(pt, bx0, by0, bx1, by1, arm, cr, 2.2, ui.Hex("#FFFFFF").Alpha(0.98))
	}

	if p.hasSelection && p.splicedImg == nil && p.dragMode == dragNone && !p.drawing && !p.cutoutDragging && !p.liveOCR.Dragging {
		cx, cy := (bx0+bx1)/2, (by0+by1)/2
		handleStroke := ui.Hex("#141416").Alpha(0.85)
		for _, hp := range [4][2]float32{{bx0, by0}, {bx1, by0}, {bx1, by1}, {bx0, by1}} {
			drawSelectionHandle(pt, ui.Rect{X: hp[0] - 4.25, Y: hp[1] - 4.25, W: 8.5, H: 8.5}, 4.25, handleStroke, 1.45)
		}
		ew, eh, erad := float32(7), float32(7), float32(3.5)
		if selRect.W >= 56 {
			ew, eh, erad = 14, 5.2, 2.6
		}
		for _, ey := range [2]float32{by0, by1} {
			drawSelectionHandle(pt, ui.Rect{X: cx - ew/2, Y: ey - eh/2, W: ew, H: eh}, erad, handleStroke, 1.35)
		}
		vw, vh, vrad := float32(7), float32(7), float32(3.5)
		if selRect.H >= 56 {
			vw, vh, vrad = 5.2, 14, 2.6
		}
		for _, ex := range [2]float32{bx0, bx1} {
			drawSelectionHandle(pt, ui.Rect{X: ex - vw/2, Y: cy - vh/2, W: vw, H: vh}, vrad, handleStroke, 1.35)
		}
	}

	iw, ih := p.capture.Image.Bounds().Dx(), p.capture.Image.Bounds().Dy()
	pxW := int(math.Round(float64(selRect.W) * float64(iw) / max(1, float64(r.W))))
	pxH := int(math.Round(float64(selRect.H) * float64(ih) / max(1, float64(r.H))))
	if p.hasSelection && p.splicedImg != nil {
		pxW, pxH = p.splicedImg.Bounds().Dx(), p.splicedImg.Bounds().Dy()
	}
	badge := fmt.Sprintf("%d × %d", pxW, pxH)
	if winSnapTitle != "" {
		if utf8.RuneCountInString(winSnapTitle) > 30 {
			runes := []rune(winSnapTitle)
			winSnapTitle = string(runes[:29]) + "…"
		}
		badge = fmt.Sprintf("%s  ·  %d × %d", winSnapTitle, pxW, pxH)
	}
	captureMode := p.session.getCaptureMode()
	switch captureMode {
	case captureModeLong:
		badge = "长截图 · " + badge
	case captureModeOCR:
		badge = "文字识别 · " + badge
	case captureModeTranslate:
		badge = "截图翻译 · " + badge
	}
	if p.redactNotice != "" && time.Now().Before(p.redactUntil) {
		badge = badge + "  ·  " + p.redactNotice
	}
	var spanBuf [2]ui.Span
	spanBuf[0] = ui.Span{Text: badge, Size: 12, Weight: 600, Color: ui.Hex("#FFFFFF")}
	spans := spanBuf[:1]
	if !p.hasSelection && snap.active && captureMode != captureModeLong {
		if p.currentSnapPolicy() == snapPolicyElement && len(p.snapStack) > 1 {
			spans = append(spans, ui.Span{
				Text:   fmt.Sprintf("  ·  %d/%d", p.snapLevel+1, len(p.snapStack)),
				Size:   11,
				Weight: 600,
				Color:  ui.RGBA(255, 255, 255, 0.68),
			})
		} else if snap.target.isWindow && !snap.target.isScreen {
			spans = append(spans, ui.Span{
				Text:   "  ·  Tab 选控件",
				Size:   11,
				Weight: 500,
				Color:  ui.RGBA(255, 255, 255, 0.56),
			})
		}
	}
	tw, th := pt.MeasureText(0, spans...)
	badgeW, badgeH := tw+22, th+10
	badgeX := clamp32(bx0, 10, r.W-badgeW-10)
	badgeY := by0 - badgeH - 10
	if badgeY < 10 {
		badgeY = by0 + 10
	}
	badgeR := ui.Rect{X: badgeX, Y: badgeY, W: badgeW, H: badgeH}
	if p.hasSelection {
		p.lastBadgeRect = badgeR
	}
	glasswork.Paint(pt, badgeR, badgeH/2, glasswork.Pill(glasswork.KindDark))
	pt.RichText(badgeR.X+11, badgeR.Y+5, 0, spans...)
}

func (p *overlayPane) paintOverlayPreSelectionRuler(pt *ui.Painter, r ui.Rect) {
	m := p.lastMeasure
	iw := float32(p.capture.Image.Bounds().Dx())
	ih := float32(p.capture.Image.Bounds().Dy())
	sx, sy := r.W/max(1, iw), r.H/max(1, ih)
	lx, rx := float32(m.Left)*sx, float32(m.Right)*sx
	ty, by := float32(m.Top)*sy, float32(m.Bottom)*sy
	cx, cy := float32(m.OriginX)*sx, float32(m.OriginY)*sy
	rc := canvas.DefaultPalette[0].Color
	pt.Line(lx, cy, rx, cy, 1.5, rc)
	pt.Line(lx, cy-5, lx, cy+5, 1.5, rc)
	pt.Line(rx, cy-5, rx, cy+5, 1.5, rc)
	pt.Line(cx, ty, cx, by, 1.5, rc)
	pt.Line(cx-5, ty, cx+5, ty, 1.5, rc)
	pt.Line(cx-5, by, cx+5, by, 1.5, rc)

	mlabel := fmt.Sprintf("%d × %d px", m.Width, m.Height)
	mspan := ui.Span{Text: mlabel, Size: 12, Weight: 700, Color: ui.Hex("#FFFFFF")}
	mtw, mth := pt.MeasureText(0, mspan)
	mpill := ui.Rect{X: clamp32(cx+12, 8, r.W-mtw-24), Y: clamp32(cy-mth-18, 8, r.H-mth-16), W: mtw + 18, H: mth + 10}
	glasswork.Paint(pt, mpill, mpill.H/2, glasswork.Tinted(rc))
	pt.RichText(mpill.X+9, mpill.Y+5, 0, mspan)
}
