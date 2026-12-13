package app

import (
	"fmt"
	"math"
	"time"
	"unicode/utf8"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"koma/internal/canvas"
	"koma/internal/glasswork"
	"koma/internal/winapi"
)

func (p *overlayPane) hitHandle(mx, my float32) dragMode {
	if !p.hasSelection {
		return dragNone
	}
	x0, y0, x1, y1 := p.normSel()
	cx, cy := (x0+x1)/2, (y0+y1)/2
	const tol = 9
	near := func(ax, ay float32) bool {
		return math.Abs(float64(mx-ax)) <= tol && math.Abs(float64(my-ay)) <= tol
	}
	switch {
	case near(x0, y0):
		return dragResizeNW
	case near(x1, y0):
		return dragResizeNE
	case near(x0, y1):
		return dragResizeSW
	case near(x1, y1):
		return dragResizeSE
	case near(cx, y0):
		return dragResizeN
	case near(cx, y1):
		return dragResizeS
	case near(x0, cy):
		return dragResizeW
	case near(x1, cy):
		return dragResizeE
	case mx >= x0 && mx <= x1 && my >= y0 && my <= y1:
		return dragMove
	default:
		return dragNone
	}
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

func resizeCursorForMode(m dragMode, fallback ui.Cursor) ui.Cursor {
	switch m {
	case dragResizeNW, dragResizeSE:
		return ui.CursorResizeNWSE
	case dragResizeNE, dragResizeSW:
		return ui.CursorResizeNESW
	case dragResizeN, dragResizeS:
		return ui.CursorResizeNS
	case dragResizeE, dragResizeW:
		return ui.CursorResizeEW
	default:
		return fallback
	}
}

func (p *overlayPane) startSelectionDrag(mode dragMode, mx, my float32) {
	p.selectedIdx = -1
	p.selX0, p.selY0, p.selX1, p.selY1 = p.normSel()
	p.origX0, p.origY0, p.origX1, p.origY1 = p.selX0, p.selY0, p.selX1, p.selY1
	p.dragStartX, p.dragStartY = mx, my
	p.dragMode = mode
}

func (p *overlayPane) applySelectionResizeDrag(mx, my, viewW, viewH float32, shift, alt bool) {
	ex, ey := clamp32(mx, 0, viewW), clamp32(my, 0, viewH)
	ox0, oy0, ox1, oy1 := p.origX0, p.origY0, p.origX1, p.origY1
	ow := max(float32(1), ox1-ox0)
	oh := max(float32(1), oy1-oy0)
	cx, cy := (ox0+ox1)*0.5, (oy0+oy1)*0.5
	aspect := ow / oh
	if aspect < 0.05 || aspect > 20 {
		aspect = 1
	}

	constrainCorner := func(ax, ay, curX, curY float32) (float32, float32) {
		dx, dy := curX-ax, curY-ay
		adx := float32(math.Abs(float64(dx)))
		ady := float32(math.Abs(float64(dy)))
		if adx/aspect >= ady {
			ady = adx / aspect
		} else {
			adx = ady * aspect
		}
		if dx < 0 {
			curX = ax - adx
		} else {
			curX = ax + adx
		}
		if dy < 0 {
			curY = ay - ady
		} else {
			curY = ay + ady
		}
		return clamp32(curX, 0, viewW), clamp32(curY, 0, viewH)
	}

	x0, y0, x1, y1 := ox0, oy0, ox1, oy1
	switch p.dragMode {
	case dragResizeNW:
		x0, y0 = ex, ey
		if shift {
			x0, y0 = constrainCorner(ox1, oy1, x0, y0)
		}
		if alt {
			x1, y1 = clamp32(2*cx-x0, 0, viewW), clamp32(2*cy-y0, 0, viewH)
		}
	case dragResizeNE:
		x1, y0 = ex, ey
		if shift {
			x1, y0 = constrainCorner(ox0, oy1, x1, y0)
		}
		if alt {
			x0, y1 = clamp32(2*cx-x1, 0, viewW), clamp32(2*cy-y0, 0, viewH)
		}
	case dragResizeSW:
		x0, y1 = ex, ey
		if shift {
			x0, y1 = constrainCorner(ox1, oy0, x0, y1)
		}
		if alt {
			x1, y0 = clamp32(2*cx-x0, 0, viewW), clamp32(2*cy-y1, 0, viewH)
		}
	case dragResizeSE:
		x1, y1 = ex, ey
		if shift {
			x1, y1 = constrainCorner(ox0, oy0, x1, y1)
		}
		if alt {
			x0, y0 = clamp32(2*cx-x1, 0, viewW), clamp32(2*cy-y1, 0, viewH)
		}
	case dragResizeN:
		y0 = ey
		if alt {
			y1 = clamp32(2*cy-y0, 0, viewH)
		}
	case dragResizeS:
		y1 = ey
		if alt {
			y0 = clamp32(2*cy-y1, 0, viewH)
		}
	case dragResizeW:
		x0 = ex
		if alt {
			x1 = clamp32(2*cx-x0, 0, viewW)
		}
	case dragResizeE:
		x1 = ex
		if alt {
			x0 = clamp32(2*cx-x1, 0, viewW)
		}
	}
	p.selX0, p.selY0, p.selX1, p.selY1 = x0, y0, x1, y1
}

func (p *overlayPane) refreshHoverAfterRightClick(mx, my, viewW, viewH float32) {
	p.mouseX, p.mouseY = mx, my
	p.mouseInside = true
	p.hadSnapTarget = false
	if p.snapEnabled {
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
	c.SetTheme(ui.DarkTheme().WithAccent(glasswork.KindDark.Inks().Accent))
	viewW, viewH := c.Size()
	p.lastViewW, p.lastViewH = viewW, viewH
	p.drainPendingRedact()
	if p.drainPendingLiveOCR() {
		return
	}
	p.syncQRScan(viewW, viewH)
	if !p.hasSelection && p.snapEnabled && p.mouseInside && p.snapPolicy == snapPolicyElement && p.session != nil && p.session.currentElemVersion() != p.lastElemVer {
		p.refreshSnapStack(p.mouseX, p.mouseY, viewW, viewH)
	}

	otherHasSelection := p.session != nil && p.session.otherSelectionPane(p) != nil

	// Keyboard shortcuts (instant, zero animation delay).
	// Shortcuts that dismiss the overlay defer closing until the paired InputKeyUp
	// arrives so WM_KEYUP (and held key-repeat WM_KEYDOWN) never leak through to
	// the underlying window.
	if p.pendingKeyCloseAction == nil {
		if c.Shortcut(0, ui.KeyEscape) {
			if p.eyedropperActive {
				p.cancelEyedropper()
				return
			}
			if p.textEditing {
				p.cancelTextEdit()
				return
			}
			if p.liveOCR.Active {
				p.exitLiveOCR()
				return
			}
			p.armKeyClose(c, ui.KeyEscape, func() {
				p.session.closeAll()
			})
			if p.session.isClosed() {
				return
			}
		} else if !p.hasSelection && !otherHasSelection {
			if c.Shortcut(0, ui.KeySpace) {
				p.snapEnabled = !p.snapEnabled
				if !p.snapEnabled {
					p.hoveredWinIdx = -1
					p.snapStack = nil
					p.snapLevel = 0
					p.snapPinned = false
					p.snapWantInner = false
					p.hadSnapTarget = false
				} else if p.mouseInside {
					p.refreshSnapStack(p.mouseX, p.mouseY, viewW, viewH)
				}
				p.session.syncPreSelectionPrefs(p)
			}
			if c.Shortcut(ui.Shift, ui.KeyTab) {
				p.stepSnapHierarchy(1, false, viewW, viewH)
			} else if c.Shortcut(0, ui.KeyTab) {
				if !p.stepSnapHierarchy(-1, true, viewW, viewH) {
					p.colorFmt = (p.colorFmt + 1) % 3
					p.session.syncPreSelectionPrefs(p)
				}
			}
			if c.Shortcut(0, ui.KeyM) {
				p.rulerMode = !p.rulerMode
				p.lastMeasurePxX = -1
				p.lastMeasure = winapi.MeasureResult{}
				p.session.syncPreSelectionPrefs(p)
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
						colStr := FormatPickedColor(r, g, b, target.colorFmt)
						app := p.sessionApp()
						p.armKeyClose(c, ui.KeyC, func() {
							if app != nil {
								app.writeClipboardText(colStr)
								app.NotifyToast("已复制色号 " + colStr)
							} else {
								mygo.Clipboard.WriteText(colStr)
							}
							p.session.closeAll()
						})
						if p.session.isClosed() {
							return
						}
					}
				}
			}
		} else if p.hasSelection {
			app := p.sessionApp()
			switch {
			case !c.FocusTakesText() && app.MatchLocalShortcut(c, LocalActionOCR):
				p.liveOCRSkipAutoCopy = false
				p.toggleLiveOCR(viewW, viewH)
				return
			case p.liveOCR.Active && !c.FocusTakesText() && c.Shortcut(ui.Ctrl, ui.KeyA) && !p.liveOCR.Loading:
				p.liveOCR.SelectAll()
				return
			case p.liveOCR.Active && !c.FocusTakesText() && (c.Shortcut(0, ui.KeyEnter) || c.Shortcut(ui.Ctrl, ui.KeyC)) && !p.liveOCR.Loading && p.liveOCR.HasText():
				p.armKeyClose(c, ui.KeyEnter, func() {
					p.copyLiveOCRText(true)
				})
				if p.session.isClosed() {
					return
				}
			case c.Shortcut(0, ui.KeyEnter) && !c.FocusTakesText():
				p.armKeyClose(c, ui.KeyEnter, func() {
					p.commitCopy(viewW, viewH)
				})
				if p.session.isClosed() {
					return
				}
			case c.Shortcut(ui.Ctrl, ui.KeyC) && !c.FocusTakesText():
				p.armKeyClose(c, ui.KeyC, func() {
					p.commitCopy(viewW, viewH)
				})
				if p.session.isClosed() {
					return
				}
			case c.Shortcut(ui.Ctrl, ui.KeyS):
				p.armKeyClose(c, ui.KeyS, func() {
					p.commitSave(viewW, viewH)
				})
				if p.session.isClosed() {
					return
				}
			case !c.FocusTakesText() && app.MatchLocalShortcut(c, LocalActionPin):
				p.armKeyClose(c, 0, func() {
					p.commitPin(viewW, viewH)
				})
				if p.session.isClosed() {
					return
				}
			case p.capture.HDR != nil && c.Shortcut(ui.Shift, ui.KeyS) && !c.FocusTakesText():
				p.armKeyClose(c, ui.KeyS, func() {
					p.commitSaveHDR(viewW, viewH)
				})
				if p.session.isClosed() {
					return
				}
			case !c.FocusTakesText() && app.MatchLocalShortcut(c, LocalActionEditStudio):
				p.armKeyClose(c, 0, func() {
					p.commitEdit(viewW, viewH)
				})
				if p.session.isClosed() {
					return
				}
			case !c.FocusTakesText() && app.MatchLocalShortcut(c, LocalActionLongCapture):
				p.armKeyClose(c, 0, func() {
					p.commitLongCapture(viewW, viewH)
				})
				if p.session.isClosed() {
					return
				}
			default:
				if c.Shortcut(ui.Ctrl, ui.KeyZ) && !c.FocusTakesText() {
					p.undo()
				}
				if (c.Shortcut(ui.Ctrl, ui.KeyY) || c.Shortcut(ui.Ctrl|ui.Shift, ui.KeyZ)) && !c.FocusTakesText() {
					p.redo()
				}
				if !c.FocusTakesText() && app.MatchLocalShortcut(c, LocalActionSmartRedact) {
					p.triggerSmartRedact(viewW, viewH)
				}
				if !c.FocusTakesText() && app.MatchLocalShortcut(c, LocalActionWindowStyle) {
					p.cycleCleanWindowMode()
				}
				if !c.FocusTakesText() {
					if c.Shortcut(ui.Ctrl, ui.KeyD) && p.selectedAnn() != nil {
						p.duplicateSelectedAnn(16, 16)
					}
					if c.Shortcut(0, ui.KeyI) && p.activeTool != canvas.ToolSelect && !p.liveOCR.Active {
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
				}
			}
		}
	}

	p.ensureRasterCache(viewW, viewH)

	altLineMode := c.Modifiers()&ui.Alt != 0
	hoverRemoveIdx := -1
	var hoverWord winapi.OCRWord
	hasHoverWord := false
	hoverWordIsLine := false

	cur := ui.CursorCrosshair
	if p.hasSelection && p.dragMode == dragNone {
		switch {
		case p.eyedropperActive:
			cur = ui.CursorCrosshair
		case p.isResizingAnn():
			cur = canvas.HandleCursor(p.resizingHandle)
		case p.liveOCR.Active:
			m := p.hitHandle(p.mouseX, p.mouseY)
			fallback := ui.CursorDefault
			if m == dragMove && (p.liveOCR.Dragging || p.liveOCR.HoverValid) {
				fallback = ui.CursorText
			}
			cur = resizeCursorForMode(m, fallback)
		case p.movingAnn:
			cur = ui.CursorMove
		default:
			if p.mouseInside && !p.drawing && p.selectedAnn() != nil {
				mpx, mpy := p.dipToPxF(p.mouseX, p.mouseY, viewW, viewH)
				if hk := p.selectedHandleAt(mpx, mpy, p.hitTolPx(10, viewW), p.pxToDipScale(viewW, viewH)); hk != canvas.HandleNone {
					cur = canvas.HandleCursor(hk)
					break
				}
			}
			switch {
			case p.activeTool == canvas.ToolText:
				cur = ui.CursorText
				if !p.textEditing && p.mouseInside && len(p.annotations) > 0 {
					mpx, mpy := p.dipToPxF(p.mouseX, p.mouseY, viewW, viewH)
					if canvas.HitTestAnnotationKind(p.annotations, canvas.ToolText, mpx, mpy, p.hitTolPx(10, viewW)) >= 0 {
						cur = ui.CursorMove
					}
				}
			case p.activeTool == canvas.ToolCounter:
				if p.mouseInside && len(p.annotations) > 0 {
					mpx, mpy := p.dipToPxF(p.mouseX, p.mouseY, viewW, viewH)
					if canvas.HitTestAnnotationKind(p.annotations, canvas.ToolCounter, mpx, mpy, p.hitTolPx(10, viewW)) >= 0 {
						cur = ui.CursorMove
					}
				}
			case p.activeTool == canvas.ToolPixelate && !p.drawing && p.mouseInside:
				mpx, mpy := p.dipToPxF(p.mouseX, p.mouseY, viewW, viewH)
				if hit := hitRedactionAnnotation(p.annotations, mpx, mpy); hit >= 0 {
					hoverRemoveIdx = hit
					cur = ui.CursorPointer
				} else if w, ok, isLine := findRedactWordAt(p.ocrWords, p.ocrLines, altLineMode, mpx, mpy); ok {
					hoverWord, hasHoverWord, hoverWordIsLine = w, true, isLine
					cur = ui.CursorPointer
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
	}

	// CRITICAL ARCHITECTURE FIX:
	// `surface` (which calls HandleInput) and `renderQQGlassToolbar` are SIBLINGS
	// inside the root container! That way clicking ANY button on the QQ toolbar is
	// never intercepted or reset by `surface.HandleInput` on pointer-down!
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

		var snapGoalX0, snapGoalY0, snapGoalX1, snapGoalY1 float32
		var snapTarget localSnapTarget
		hasSnapTarget := false
		if !p.hasSelection && !otherHasSelection && p.dragMode == dragNone {
			snapTarget, hasSnapTarget = p.activeSnapTarget()
		}
		if hasSnapTarget {
			snapGoalX0, snapGoalY0, snapGoalX1, snapGoalY1 = snapTarget.x0, snapTarget.y0, snapTarget.x1, snapTarget.y1
		}
		var animSnapX0, animSnapY0, animSnapX1, animSnapY1 float32
		if hasSnapTarget {
			if !p.hadSnapTarget {
				// First window acquisition: appear directly on the hovered window rather than
				// sweeping in from (0,0) at the top-left corner of the monitor.
				animSnapX0 = surface.Jump("snapX0", snapGoalX0)
				animSnapY0 = surface.Jump("snapY0", snapGoalY0)
				animSnapX1 = surface.Jump("snapX1", snapGoalX1)
				animSnapY1 = surface.Jump("snapY1", snapGoalY1)
			} else {
				animSnapX0 = surface.AnimateTo("snapX0", snapGoalX0, glasswork.SpringSnap)
				animSnapY0 = surface.AnimateTo("snapY0", snapGoalY0, glasswork.SpringSnap)
				animSnapX1 = surface.AnimateTo("snapX1", snapGoalX1, glasswork.SpringSnap)
				animSnapY1 = surface.AnimateTo("snapY1", snapGoalY1, glasswork.SpringSnap)
			}
		}
		p.hadSnapTarget = hasSnapTarget

		surface.HandleInput(func(ev ui.InputEvent) bool {
			if p.pendingKeyCloseAction != nil {
				return ev.Kind != ui.InputPointerMove
			}
			switch ev.Kind {
			case ui.InputScroll:
				if !p.hasSelection && !otherHasSelection && p.dragMode == dragNone && p.snapEnabled {
					if ev.DY < 0 {
						p.stepSnapHierarchy(1, false, viewW, viewH)
					} else if ev.DY > 0 {
						p.stepSnapHierarchy(-1, false, viewW, viewH)
					}
					return true
				}
				return false

			case ui.InputKeyDown:
				if !p.hasSelection && !otherHasSelection && !ev.Repeat && (ev.Code == ui.CodeShiftLeft || ev.Code == ui.CodeShiftRight) {
					p.colorFmt = (p.colorFmt + 1) % 3
					p.session.syncPreSelectionPrefs(p)
					return true
				}
				return false

			case ui.InputPointerMove:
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
					cx := clamp32(ev.X, x0, x1)
					cy := clamp32(ev.Y, y0, y1)
					px, py := p.dipToPxF(cx, cy, viewW, viewH)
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

				if p.drawing {
					x0, y0, x1, y1 := p.normSel()
					px, py := p.dipToPxF(clamp32(ev.X, x0, x1), clamp32(ev.Y, y0, y1), viewW, viewH)
					p.updateDraft(px, py, ev.Mods&ui.Shift != 0)
					return true
				}

				switch p.dragMode {
				case dragNone:
					if !p.hasSelection {
						if p.snapEnabled {
							p.refreshSnapStack(ev.X, ev.Y, viewW, viewH)
						} else {
							p.hoveredWinIdx = -1
							p.snapStack = nil
							p.snapLevel = 0
							p.snapPinned = false
						}
						if p.rulerMode {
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
							p.lastMeasure = winapi.MeasureEdges(p.capture.Image, px, py, 28)
							p.lastMeasurePxX, p.lastMeasurePxY = px, py
						}
					}
				case dragCreate:
					nx, ny := clamp32(ev.X, 0, viewW), clamp32(ev.Y, 0, viewH)
					if ev.Mods&ui.Shift != 0 {
						dx, dy := nx-p.dragStartX, ny-p.dragStartY
						side := float32(math.Max(math.Abs(float64(dx)), math.Abs(float64(dy))))
						if dx < 0 {
							nx = clamp32(p.dragStartX-side, 0, viewW)
						} else {
							nx = clamp32(p.dragStartX+side, 0, viewW)
						}
						if dy < 0 {
							ny = clamp32(p.dragStartY-side, 0, viewH)
						} else {
							ny = clamp32(p.dragStartY+side, 0, viewH)
						}
					}
					if ev.Mods&ui.Alt != 0 {
						p.selX0 = clamp32(2*p.dragStartX-nx, 0, viewW)
						p.selY0 = clamp32(2*p.dragStartY-ny, 0, viewH)
						p.selX1, p.selY1 = nx, ny
					} else {
						p.selX0, p.selY0 = p.dragStartX, p.dragStartY
						p.selX1, p.selY1 = nx, ny
					}
				case dragMove:
					dx := ev.X - p.dragStartX
					dy := ev.Y - p.dragStartY
					w := p.origX1 - p.origX0
					h := p.origY1 - p.origY0
					nx0 := clamp32(p.origX0+dx, 0, viewW-w)
					ny0 := clamp32(p.origY0+dy, 0, viewH-h)
					p.selX0, p.selY0, p.selX1, p.selY1 = nx0, ny0, nx0+w, ny0+h
					p.effectDirty = true
				case dragResizeNW, dragResizeNE, dragResizeSW, dragResizeSE, dragResizeN, dragResizeS, dragResizeW, dragResizeE:
					p.applySelectionResizeDrag(ev.X, ev.Y, viewW, viewH, ev.Mods&ui.Shift != 0, ev.Mods&ui.Alt != 0)
					p.effectDirty = true
				}
				return true

			case ui.InputPointerDown:
				p.seededHover = false
				p.pendingRightExit = false
				p.pendingDblClickCopy = false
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
					if canvas.HitTestAnnotationKind(p.annotations, canvas.ToolText, px, py, p.hitTolPx(10, viewW)) < 0 {
						return true
					}
				}

				if p.hasSelection {
					if p.eyedropperActive && p.capture.Image != nil {
						ipx, ipy := p.dipToPx(ev.X, ev.Y, viewW, viewH)
						if r, g, b, ok := winapi.ColorAt(p.capture.Image, ipx, ipy); ok {
							p.setCustomColor(ui.RGB(r, g, b))
						} else {
							p.cancelEyedropper()
						}
						return true
					}
					x0, y0, x1, y1 := p.normSel()
					insideSel := ev.X >= x0 && ev.X <= x1 && ev.Y >= y0 && ev.Y <= y1

					if !p.liveOCR.Active && p.selectedAnn() != nil {
						px, py := p.dipToPxF(ev.X, ev.Y, viewW, viewH)
						if p.tryStartSelectedHandleDrag(px, py, p.hitTolPx(10, viewW), p.pxToDipScale(viewW, viewH)) {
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
							return true
						}
					}

					if p.activeTool != canvas.ToolSelect && insideSel {
						px, py := p.dipToPxF(ev.X, ev.Y, viewW, viewH)
						tol := p.hitTolPx(10, viewW)
						switch p.activeTool {
						case canvas.ToolCounter:
							if hit := canvas.HitTestAnnotationKind(p.annotations, canvas.ToolCounter, px, py, tol); hit >= 0 {
								p.setSelectedAnnotation(hit)
								p.startMovingAnn(false, false, false, px, py)
								return true
							}
							p.placeCounter(px, py)
							return true

						case canvas.ToolText:
							if hit := canvas.HitTestAnnotationKind(p.annotations, canvas.ToolText, px, py, tol); hit >= 0 {
								if ev.Clicks >= 2 {
									p.beginInlineTextEdit(hit)
									return true
								}
								wasSel := p.selectedIdx == hit
								p.setSelectedAnnotation(hit)
								p.startMovingAnn(false, true, wasSel, px, py)
							} else {
								p.beginInlineTextNew(px, py)
							}
							return true

						case canvas.ToolMeasure:
							ipx, ipy := p.dipToPx(ev.X, ev.Y, viewW, viewH)
							p.placeMeasure(p.capture.Image, ipx, ipy, 28, true)
							return true

						default:
							p.beginDraft(p.activeTool, px, py, true)
							return true
						}
					}

					mode := p.hitHandle(ev.X, ev.Y)
					// When in ToolSelect inside selection (not grabbing a resize handle), allow
					// selecting/dragging/editing existing annotations directly on the overlay!
					if p.activeTool == canvas.ToolSelect && mode == dragMove && len(p.annotations) > 0 {
						px, py := p.dipToPxF(ev.X, ev.Y, viewW, viewH)
						if hit := canvas.HitTestAnnotation(p.annotations, px, py, p.hitTolPx(10, viewW)); hit >= 0 {
							if ev.Clicks >= 2 && p.annotations[hit].Kind == canvas.ToolText {
								p.beginInlineTextEdit(hit)
								return true
							}
							if ev.Mods&ui.Alt != 0 {
								p.cloneAndStartMovingAnn(hit, px, py)
								return true
							}
							p.setSelectedAnnotation(hit)
							p.startMovingAnn(false, false, false, px, py)
							return true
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

			case ui.InputPointerUp:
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
						p.commitCopy(viewW, viewH)
					}
					return true
				}
				if p.liveOCR.Active && p.liveOCR.Dragging {
					x0, y0, x1, y1 := p.normSel()
					cx := clamp32(ev.X, x0, x1)
					cy := clamp32(ev.Y, y0, y1)
					px, py := p.dipToPxF(cx, cy, viewW, viewH)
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
				if p.drawing {
					p.finishDraftOrClickRedact(ev.Canceled, ev.Mods&ui.Alt != 0, p.capture.Image.Bounds(), p.ocrWords, p.ocrLines, true)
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
					prevEng := p.liveOCR.Engine
					p.clearRedactCache()
					if wasLiveOCR {
						p.startLiveOCR(viewW, viewH, prevEng, true)
					}
				}
				return true
			}
			return false
		})

		surface.Draw(func(pt *ui.Painter, r ui.Rect) {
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
			} else if hasSnapTarget {
				bx0, by0, bx1, by1 = animSnapX0, animSnapY0, animSnapX1, animSnapY1
				winSnapTitle = snapTarget.title
				showBox = true
			}

			if showBox && bx1-bx0 >= 2 && by1-by0 >= 2 {
				selRect := ui.Rect{X: bx0, Y: by0, W: bx1 - bx0, H: by1 - by0}

				var boxRadius float32
				if p.hasSelection && p.cleanWindow && p.cleanWindowRadius > 0 {
					boxRadius = min(p.cleanWindowRadius, min(selRect.W, selRect.H)*0.5)
				} else if !p.hasSelection && hasSnapTarget && snapTarget.isWindow && !snapTarget.maximized && snapTarget.cornerRadius > 0 {
					boxRadius = min(float32(snapTarget.cornerRadius), min(selRect.W, selRect.H)*0.5)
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
					}
					p.drawAnnotationsAndRedactHints(pt, 0, 0, pxToDipX, pxToDipY, p.activeTool, p.liveOCR.Active, p.mouseInside, hoverRemoveIdx, hoverWord, hasHoverWord, hoverWordIsLine)
					if p.liveOCR.Active {
						p.liveOCR.Draw(pt, selRect, 0, 0, pxToDipX, pxToDipY, c.Preferences().ReduceMotion)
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
				}

				needSelOverlay := p.hasSelection && (p.selEffectBmp != nil ||
					len(p.annotations) > 0 ||
					p.drawing ||
					p.liveOCR.Active ||
					((p.activeTool == canvas.ToolPixelate || p.activeTool == canvas.ToolMeasure) && p.mouseInside))

				// Skip live drop-shadow blur during any active drag/draw interaction so
				// 120Hz cursor tracking stays zero-jank.
				showLiveShadow := boxRadius > 0.5 &&
					p.hasSelection && p.cleanWindow && p.cleanWindowShadow &&
					p.dragMode == dragNone && !p.drawing && !p.movingAnn && !p.liveOCR.Dragging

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

				outerStrokeR := float32(2)
				innerStrokeR := float32(1)
				if boxRadius > 0.5 {
					outerStrokeR = boxRadius + 1
					innerStrokeR = boxRadius
				}
				// Pure Dual-Contrast Leica EVF Viewfinder Frame: deep obsidian outer hairline + razor-crisp pure white core
				// (color-neutral so it never collides with red, blue, or green annotations on any background!)
				pt.Stroke(ui.Rect{X: selRect.X - 1.5, Y: selRect.Y - 1.5, W: selRect.W + 3, H: selRect.H + 3}, ui.RGBA(0, 0, 0, 0.52), outerStrokeR+0.5, 1.5)
				pt.Stroke(selRect, ui.Hex("#FFFFFF").Alpha(0.96), innerStrokeR, 1.5)

				// Pre-selection window/element snap: luminous corner viewfinder brackets with subtle vermilion lock glow
				if !p.hasSelection && hasSnapTarget && selRect.W >= 36 && selRect.H >= 36 {
					arm := min(float32(16), min(selRect.W, selRect.H)*0.22)
					cr := min(max(boxRadius, 3), arm*0.55)
					drawCornerBrackets(pt, bx0, by0, bx1, by1, arm, cr, 4.2, glasswork.KindDark.Inks().Accent.Alpha(0.38))
					drawCornerBrackets(pt, bx0, by0, bx1, by1, arm, cr, 2.2, ui.Hex("#FFFFFF").Alpha(0.98))
				}

				if p.hasSelection && p.dragMode == dragNone && !p.drawing && !p.liveOCR.Dragging {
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
				badge := fmt.Sprintf("%d × %d", pxW, pxH)
				if winSnapTitle != "" {
					if utf8.RuneCountInString(winSnapTitle) > 30 {
						runes := []rune(winSnapTitle)
						winSnapTitle = string(runes[:29]) + "…"
					}
					badge = fmt.Sprintf("%s  ·  %d × %d", winSnapTitle, pxW, pxH)
				}
				switch p.session.captureMode {
				case captureModeLong:
					badge = "长截图 · " + badge
				case captureModeOCR:
					badge = "文字识别 · " + badge
				}
				if p.redactNotice != "" && time.Now().Before(p.redactUntil) {
					badge = badge + "  ·  " + p.redactNotice
				}
				var spanBuf [2]ui.Span
				spanBuf[0] = ui.Span{Text: badge, Size: 12, Weight: 600, Color: ui.Hex("#FFFFFF")}
				spans := spanBuf[:1]
				if !p.hasSelection && hasSnapTarget && p.session.captureMode != captureModeLong {
					if p.snapPolicy == snapPolicyElement && len(p.snapStack) > 1 {
						spans = append(spans, ui.Span{
							Text:  fmt.Sprintf("  ·  %d/%d", p.snapLevel+1, len(p.snapStack)),
							Size:  11,
							Weight: 600,
							Color: ui.RGBA(255, 255, 255, 0.68),
						})
					} else if snapTarget.isWindow && !snapTarget.isScreen {
						spans = append(spans, ui.Span{
							Text:  "  ·  Tab 细选",
							Size:  11,
							Weight: 500,
							Color: ui.RGBA(255, 255, 255, 0.56),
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
			} else {
				pt.Fill(r, veil, 0)
			}

			if p.rulerMode && !p.hasSelection && !otherHasSelection && p.mouseInside && p.lastMeasure.Valid {
				m := p.lastMeasure
				iw := float32(p.capture.Image.Bounds().Dx())
				ih := float32(p.capture.Image.Bounds().Dy())
				sx, sy := r.W/max(1, iw), r.H/max(1, ih)
				lx, rx := float32(m.Left)*sx, float32(m.Right)*sx
				ty, by := float32(m.Top)*sy, float32(m.Bottom)*sy
				cx, cy := float32(m.OriginX)*sx, float32(m.OriginY)*sy
				rc := ui.Hex("#FF3B30")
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

			if p.mouseInside && !otherHasSelection && (!p.hasSelection || p.dragMode != dragNone || p.eyedropperActive) {
				if p.dragMode == dragNone && !p.snapEnabled && !p.eyedropperActive {
					guide := ui.RGBA(255, 255, 255, 0.35)
					pt.Line(0, p.mouseY, r.W, p.mouseY, 1, guide)
					pt.Line(p.mouseX, 0, p.mouseX, r.H, 1, guide)
				}
				p.drawGlassworkLoupe(pt, r)
			}
		})

		// SIBLING layer above `surface`: Inline canvas text editor (click-to-type directly on selection)
		if p.hasSelection && p.textEditing {
			p.renderInlineTextEditor(c, viewW, viewH)
		}

		// SIBLING layer above `surface`: Floating quick-copy pill beside active Live Text selection
		if p.hasSelection && p.liveOCR.Active && !p.liveOCR.Loading && p.liveOCR.HasSelection() && !p.liveOCR.Dragging && p.dragMode == dragNone {
			p.renderLiveOCRSelectionPill(c, viewW, viewH)
			if p.session.isClosed() {
				return
			}
		}

		// SIBLING layer above `surface`: Compact top-left window style chip (圆角 / 圆角+投影 / 直角)
		if p.hasSelection && p.cleanWindowBadge && p.dragMode == dragNone && !p.drawing && !p.liveOCR.Dragging && !p.textEditing {
			p.renderCleanWindowCornerChip(c, viewW, viewH)
			if p.session.isClosed() {
				return
			}
		}

		// SIBLING layer above `surface`: Silent zero-friction QR code action pill (only when a QR code is found)
		if p.hasSelection && p.qrFound && p.dragMode == dragNone && !p.drawing && !p.liveOCR.Active && !p.textEditing {
			p.renderQRPill(c, viewW, viewH)
			if p.session.isClosed() {
				return
			}
		}

		// SIBLING layer above `surface`: QQ-style Glasswork Liquid Glass Toolbar!
		if p.hasSelection && p.dragMode == dragNone && !p.drawing && !p.liveOCR.Dragging {
			p.renderQQGlassToolbar(c, viewW, viewH)
		}
	})
}
