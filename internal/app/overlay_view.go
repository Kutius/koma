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
	"koma/internal/redact"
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

func (p *overlayPane) view(c *ui.Context) {
	if p.bmp == nil || p.capture.Image == nil {
		return
	}
	c.SetTheme(ui.DarkTheme().WithAccent(glasswork.KindDark.Inks().Accent))
	viewW, viewH := c.Size()
	p.lastViewW, p.lastViewH = viewW, viewH
	p.drainPendingRedact()
	p.drainPendingLiveOCR()
	p.syncQRScan(viewW, viewH)
	if !p.hasSelection && p.snapEnabled && p.mouseInside && p.snapPolicy == snapPolicyElement && p.session != nil && p.session.currentElemVersion() != p.lastElemVer {
		p.refreshSnapStack(p.mouseX, p.mouseY, viewW, viewH)
	}

	otherHasSelection := p.session != nil && p.session.otherSelectionPane(p) != nil

	// Keyboard shortcuts (instant, zero animation delay)
	if c.Shortcut(0, ui.KeyEscape) {
		if p.textEditing {
			p.cancelTextEdit()
			return
		}
		if p.liveOCR.Active {
			p.exitLiveOCR()
			return
		}
		p.session.closeAll()
		return
	}
	if !p.hasSelection && !otherHasSelection {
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
					mygo.Clipboard.WriteText(colStr)
					p.session.app.NotifyToast("已复制色号 " + colStr)
					p.session.closeAll()
					return
				}
			}
		}
	} else if p.hasSelection {
		if c.Shortcut(ui.Shift, ui.KeyO) && !c.FocusTakesText() {
			p.toggleLiveOCR(viewW, viewH)
			return
		}
		if p.liveOCR.Active && !c.FocusTakesText() {
			if c.Shortcut(ui.Ctrl, ui.KeyA) && !p.liveOCR.Loading {
				p.liveOCR.SelectAll()
				return
			}
			if (c.Shortcut(0, ui.KeyEnter) || c.Shortcut(ui.Ctrl, ui.KeyC)) && !p.liveOCR.Loading && p.liveOCR.HasText() {
				p.copyLiveOCRText(true)
				return
			}
		}
		if c.Shortcut(0, ui.KeyEnter) && !c.FocusTakesText() {
			p.commitCopy(viewW, viewH)
			return
		}
		if c.Shortcut(ui.Ctrl, ui.KeyC) && !c.FocusTakesText() {
			p.commitCopy(viewW, viewH)
			return
		}
		if c.Shortcut(ui.Ctrl, ui.KeyS) {
			p.commitSave(viewW, viewH)
			return
		}
		if (c.Shortcut(ui.Ctrl, ui.KeyT) || c.Shortcut(ui.Ctrl, ui.KeyP)) && !c.FocusTakesText() {
			p.commitPin(viewW, viewH)
			return
		}
		if p.capture.HDR != nil && c.Shortcut(ui.Shift, ui.KeyS) && !c.FocusTakesText() {
			p.commitSaveHDR(viewW, viewH)
			return
		}
		if c.Shortcut(0, ui.KeyE) && !c.FocusTakesText() {
			p.commitEdit(viewW, viewH)
			return
		}
		if c.Shortcut(0, ui.KeyL) && !c.FocusTakesText() {
			p.commitLongCapture(viewW, viewH)
			return
		}
		if c.Shortcut(ui.Ctrl, ui.KeyZ) && !c.FocusTakesText() {
			p.undo()
		}
		if (c.Shortcut(ui.Ctrl, ui.KeyY) || c.Shortcut(ui.Ctrl|ui.Shift, ui.KeyZ)) && !c.FocusTakesText() {
			p.redo()
		}
		if c.Shortcut(ui.Shift, ui.KeyX) && !c.FocusTakesText() {
			p.triggerSmartRedact(viewW, viewH)
		}
		if c.Shortcut(0, ui.KeyW) && !c.FocusTakesText() {
			p.cycleCleanWindowMode()
		}
		if !c.FocusTakesText() {
			if (c.Shortcut(0, ui.KeyDelete) || c.Shortcut(0, ui.KeyBackspace)) && p.selectedAnnIdx >= 0 && p.selectedAnnIdx < len(p.annotations) {
				p.pushUndo()
				p.annotations = append(p.annotations[:p.selectedAnnIdx], p.annotations[p.selectedAnnIdx+1:]...)
				p.selectedAnnIdx = -1
				p.effectDirty = true
			}

			// Pixel-precise keyboard nudging for selected annotation or selection box
			nudgeDirs := []struct {
				key    ui.Key
				dx, dy int
			}{
				{ui.KeyLeft, -1, 0},
				{ui.KeyRight, 1, 0},
				{ui.KeyUp, 0, -1},
				{ui.KeyDown, 0, 1},
			}
			for _, d := range nudgeDirs {
				if c.Shortcut(0, d.key) {
					if p.selectedAnnIdx >= 0 && p.selectedAnnIdx < len(p.annotations) {
						p.pushUndo()
						p.annotations[p.selectedAnnIdx].Translate(float32(d.dx), float32(d.dy))
						p.effectDirty = true
					} else {
						p.nudgeSelection(d.dx, d.dy, false, false, viewW, viewH)
					}
					break
				}
				if c.Shortcut(ui.Shift, d.key) {
					if p.selectedAnnIdx >= 0 && p.selectedAnnIdx < len(p.annotations) {
						p.pushUndo()
						p.annotations[p.selectedAnnIdx].Translate(float32(d.dx*10), float32(d.dy*10))
						p.effectDirty = true
					} else {
						p.nudgeSelection(d.dx, d.dy, true, false, viewW, viewH)
					}
					break
				}
				if c.Shortcut(ui.Alt, d.key) && p.selectedAnnIdx < 0 {
					p.nudgeSelection(d.dx, d.dy, false, true, viewW, viewH)
					break
				}
			}

			if c.Shortcut(0, ui.KeyBracketLeft) {
				p.stepActiveSize(-1)
			}
			if c.Shortcut(0, ui.KeyBracketRight) {
				p.stepActiveSize(1)
			}

			if c.Shortcut(0, ui.KeyB) {
				p.commitTextEdit()
				p.exitLiveOCR()
				if p.activeTool == canvas.ToolPixelate && p.mosaicStyle == canvas.MosaicBlur {
					p.activeTool = canvas.ToolSelect
				} else {
					p.activeTool = canvas.ToolPixelate
					p.mosaicStyle = canvas.MosaicBlur
					p.selectedAnnIdx = -1
				}
			}

			shortcuts := []struct {
				k ui.Key
				t canvas.Tool
			}{
				{ui.KeyR, canvas.ToolRect},
				{ui.KeyO, canvas.ToolEllipse},
				{ui.KeyA, canvas.ToolArrow},
				{ui.KeyP, canvas.ToolPen},
				{ui.KeyH, canvas.ToolHighlighter},
				{ui.KeyX, canvas.ToolPixelate},
				{ui.KeyT, canvas.ToolText},
				{ui.KeyN, canvas.ToolCounter},
				{ui.KeyM, canvas.ToolMeasure},
			}
			for _, sk := range shortcuts {
				if c.Shortcut(0, sk.k) {
					p.commitTextEdit()
					p.exitLiveOCR()
					if p.activeTool == sk.t {
						p.activeTool = canvas.ToolSelect
					} else {
						p.activeTool = sk.t
						p.selectedAnnIdx = -1
					}
					break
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
		if p.liveOCR.Active {
			switch p.hitHandle(p.mouseX, p.mouseY) {
			case dragResizeNW, dragResizeSE:
				cur = ui.CursorResizeNWSE
			case dragResizeNE, dragResizeSW:
				cur = ui.CursorResizeNESW
			case dragResizeN, dragResizeS:
				cur = ui.CursorResizeNS
			case dragResizeE, dragResizeW:
				cur = ui.CursorResizeEW
			case dragMove:
				if p.liveOCR.Dragging || p.liveOCR.HoverValid {
					cur = ui.CursorText
				} else {
					cur = ui.CursorDefault
				}
			default:
				cur = ui.CursorDefault
			}
		} else if p.movingAnn {
			cur = ui.CursorMove
		} else if p.activeTool == canvas.ToolText {
			cur = ui.CursorText
			if !p.textEditing && p.mouseInside && len(p.annotations) > 0 {
				mpx, mpy := p.dipToPxF(p.mouseX, p.mouseY, viewW, viewH)
				iw := float32(max(1, p.capture.Image.Bounds().Dx()))
				tol := 10 * iw / max(1, viewW)
				if canvas.HitTestAnnotationKind(p.annotations, canvas.ToolText, mpx, mpy, tol) >= 0 {
					cur = ui.CursorMove
				}
			}
		} else if p.activeTool == canvas.ToolCounter {
			cur = ui.CursorCrosshair
			if p.mouseInside && len(p.annotations) > 0 {
				mpx, mpy := p.dipToPxF(p.mouseX, p.mouseY, viewW, viewH)
				iw := float32(max(1, p.capture.Image.Bounds().Dx()))
				tol := 10 * iw / max(1, viewW)
				if canvas.HitTestAnnotationKind(p.annotations, canvas.ToolCounter, mpx, mpy, tol) >= 0 {
					cur = ui.CursorMove
				}
			}
		} else if (p.activeTool == canvas.ToolPixelate || p.activeTool == canvas.ToolBlur) && !p.drawing && p.mouseInside {
			mpx, mpy := p.dipToPxF(p.mouseX, p.mouseY, viewW, viewH)
			if hit := hitRedactionAnnotation(p.annotations, mpx, mpy); hit >= 0 {
				hoverRemoveIdx = hit
				cur = ui.CursorPointer
			} else if altLineMode && len(p.ocrLines) > 0 {
				if lineW, ok := redact.FindLineAt(p.ocrLines, mpx, mpy); ok {
					hoverWord = lineW
					hasHoverWord = true
					hoverWordIsLine = true
					cur = ui.CursorPointer
				}
			} else if len(p.ocrWords) > 0 {
				if word, ok := redact.FindWordAt(p.ocrWords, mpx, mpy); ok {
					hoverWord = word
					hasHoverWord = true
					cur = ui.CursorPointer
				}
			}
		} else if p.activeTool == canvas.ToolSelect {
			switch p.hitHandle(p.mouseX, p.mouseY) {
			case dragResizeNW, dragResizeSE:
				cur = ui.CursorResizeNWSE
			case dragResizeNE, dragResizeSW:
				cur = ui.CursorResizeNESW
			case dragResizeN, dragResizeS:
				cur = ui.CursorResizeNS
			case dragResizeE, dragResizeW:
				cur = ui.CursorResizeEW
			case dragMove:
				cur = ui.CursorMove
			}
		}
	}

	// CRITICAL ARCHITECTURE FIX:
	// `surface` (which calls HandleInput) and `renderQQGlassToolbar` are SIBLINGS
	// inside the root container! That way clicking ANY button on the QQ toolbar is
	// never intercepted or reset by `surface.HandleInput` on pointer-down!
	root := ui.Box(c.Key("overlay-root")).Fill()
	if !root.Hovered() && p.mouseInside && p.dragMode == dragNone && !p.drawing && !p.movingAnn && !p.textEditing {
		p.clearHoverState()
	}
	root.Children(func() {
		surface := ui.Box(c.Key("overlay-surface")).Absolute().Fill().Focusable().Bind(&p.surfaceHandle).Cursor(cur)
		if !p.hasSelection && !otherHasSelection && !p.textEditing && !p.surfaceHandle.Focused(c) {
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

				if p.movingAnn && p.selectedAnnIdx >= 0 && p.selectedAnnIdx < len(p.annotations) {
					px, py := p.dipToPxF(ev.X, ev.Y, viewW, viewH)
					if !p.moveAnnMoved {
						iw := float32(max(1, p.capture.Image.Bounds().Dx()))
						thresh := 3 * iw / max(1, viewW)
						if float32(math.Hypot(float64(px-p.moveAnnStartPx.X), float64(py-p.moveAnnStartPx.Y))) < thresh {
							return true
						}
						p.moveAnnMoved = true
					}
					dx := px - p.moveAnnLastPx.X
					dy := py - p.moveAnnLastPx.Y
					if math.Abs(float64(dx)) >= 0.5 || math.Abs(float64(dy)) >= 0.5 {
						if !p.moveAnnUndoPushed {
							p.pushUndo()
							p.moveAnnUndoPushed = true
						}
						p.annotations[p.selectedAnnIdx].Translate(dx, dy)
						p.moveAnnLastPx = canvas.PointF{X: px, Y: py}
						k := p.annotations[p.selectedAnnIdx].Kind
						if k == canvas.ToolPixelate || k == canvas.ToolBlur || k == canvas.ToolSpotlight {
							p.effectDirty = true
						}
					}
					return true
				}

				if p.drawing {
					x0, y0, x1, y1 := p.normSel()
					cx := clamp32(ev.X, x0, x1)
					cy := clamp32(ev.Y, y0, y1)
					px, py := p.dipToPxF(cx, cy, viewW, viewH)
					if ev.Mods&ui.Shift != 0 {
						dx, dy := px-p.draftAnn.Start.X, py-p.draftAnn.Start.Y
						switch p.draftAnn.Kind {
						case canvas.ToolRect, canvas.ToolEllipse:
							side := float32(math.Max(math.Abs(float64(dx)), math.Abs(float64(dy))))
							if dx < 0 {
								px = p.draftAnn.Start.X - side
							} else {
								px = p.draftAnn.Start.X + side
							}
							if dy < 0 {
								py = p.draftAnn.Start.Y - side
							} else {
								py = p.draftAnn.Start.Y + side
							}
						case canvas.ToolArrow, canvas.ToolLine:
							ang := math.Atan2(float64(dy), float64(dx))
							snapped := math.Round(ang/(math.Pi/4)) * (math.Pi / 4)
							dist := math.Hypot(float64(dx), float64(dy))
							px = p.draftAnn.Start.X + float32(math.Cos(snapped)*dist)
							py = p.draftAnn.Start.Y + float32(math.Sin(snapped)*dist)
						}
					}
					p.draftAnn.End = canvas.PointF{X: px, Y: py}
					if p.draftAnn.Kind == canvas.ToolPen || p.draftAnn.Kind == canvas.ToolHighlighter {
						pts := p.draftAnn.Points
						last := pts[len(pts)-1]
						if math.Hypot(float64(px-last.X), float64(py-last.Y)) >= 2.0 {
							p.draftAnn.Points = append(pts, canvas.PointF{X: px, Y: py})
						}
					}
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
					p.selX1 = clamp32(ev.X, 0, viewW)
					p.selY1 = clamp32(ev.Y, 0, viewH)
				case dragMove:
					dx := ev.X - p.dragStartX
					dy := ev.Y - p.dragStartY
					w := p.origX1 - p.origX0
					h := p.origY1 - p.origY0
					nx0 := clamp32(p.origX0+dx, 0, viewW-w)
					ny0 := clamp32(p.origY0+dy, 0, viewH-h)
					p.selX0, p.selY0, p.selX1, p.selY1 = nx0, ny0, nx0+w, ny0+h
					p.effectDirty = true
				case dragResizeNW:
					p.selX0, p.selY0 = clamp32(ev.X, 0, viewW), clamp32(ev.Y, 0, viewH)
					p.effectDirty = true
				case dragResizeNE:
					p.selX1, p.selY0 = clamp32(ev.X, 0, viewW), clamp32(ev.Y, 0, viewH)
					p.effectDirty = true
				case dragResizeSW:
					p.selX0, p.selY1 = clamp32(ev.X, 0, viewW), clamp32(ev.Y, 0, viewH)
					p.effectDirty = true
				case dragResizeSE:
					p.selX1, p.selY1 = clamp32(ev.X, 0, viewW), clamp32(ev.Y, 0, viewH)
					p.effectDirty = true
				case dragResizeN:
					p.selY0 = clamp32(ev.Y, 0, viewH)
					p.effectDirty = true
				case dragResizeS:
					p.selY1 = clamp32(ev.Y, 0, viewH)
					p.effectDirty = true
				case dragResizeW:
					p.selX0 = clamp32(ev.X, 0, viewW)
					p.effectDirty = true
				case dragResizeE:
					p.selX1 = clamp32(ev.X, 0, viewW)
					p.effectDirty = true
				}
				return true

			case ui.InputPointerDown:
				if ev.Button == 1 {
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
						p.mouseX, p.mouseY = ev.X, ev.Y
						p.mouseInside = true
						p.hadSnapTarget = false
						if p.snapEnabled {
							p.refreshSnapStack(ev.X, ev.Y, viewW, viewH)
						} else {
							p.hoveredWinIdx = -1
							p.snapStack = nil
						}
					} else if p.session != nil && p.session.clearOtherSelections(p) {
						p.session.activateHoverPane(p)
						p.mouseX, p.mouseY = ev.X, ev.Y
						p.mouseInside = true
						p.hadSnapTarget = false
						if p.snapEnabled {
							p.refreshSnapStack(ev.X, ev.Y, viewW, viewH)
						} else {
							p.hoveredWinIdx = -1
							p.snapStack = nil
						}
					} else {
						p.session.closeAll()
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
					if p.activeTool != canvas.ToolText {
						return true
					}
					// If the user clicked empty canvas, stop after committing instead of
					// immediately spawning a second empty text box; if they clicked directly
					// on a text annotation (e.g. to drag it), fall through to handle it.
					if !p.hasSelection {
						return true
					}
					x0, y0, x1, y1 := p.normSel()
					if ev.X < x0 || ev.X > x1 || ev.Y < y0 || ev.Y > y1 {
						return true
					}
					px, py := p.dipToPxF(ev.X, ev.Y, viewW, viewH)
					iw := float32(max(1, p.capture.Image.Bounds().Dx()))
					tol := 10 * iw / max(1, viewW)
					if canvas.HitTestAnnotationKind(p.annotations, canvas.ToolText, px, py, tol) < 0 {
						return true
					}
				}

				if p.hasSelection {
					x0, y0, x1, y1 := p.normSel()
					insideSel := ev.X >= x0 && ev.X <= x1 && ev.Y >= y0 && ev.Y <= y1

					if p.liveOCR.Active {
						mode := p.hitHandle(ev.X, ev.Y)
						if mode != dragNone && mode != dragMove {
							p.selectedAnnIdx = -1
							p.selX0, p.selY0, p.selX1, p.selY1 = p.normSel()
							p.origX0, p.origY0, p.origX1, p.origY1 = p.selX0, p.selY0, p.selX1, p.selY1
							p.dragStartX, p.dragStartY = ev.X, ev.Y
							p.dragMode = mode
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
						switch p.activeTool {
						case canvas.ToolCounter:
							iw := float32(max(1, p.capture.Image.Bounds().Dx()))
							tol := 10 * iw / max(1, viewW)
							if hit := canvas.HitTestAnnotationKind(p.annotations, canvas.ToolCounter, px, py, tol); hit >= 0 {
								p.setSelectedAnnotation(hit)
								p.movingAnn = true
								p.moveAnnStartPx = canvas.PointF{X: px, Y: py}
								p.moveAnnLastPx = canvas.PointF{X: px, Y: py}
								p.moveAnnMoved = false
								p.moveAnnUndoPushed = false
								p.moveAnnFromTextTool = false
								p.moveAnnWasSelected = false
								return true
							}
							p.pushUndo()
							p.nextAnnID++
							p.annotations = append(p.annotations, canvas.Annotation{
								ID:         p.nextAnnID,
								Kind:       canvas.ToolCounter,
								Start:      canvas.PointF{X: px, Y: py},
								Color:      p.activeColor(),
								FontSize:   p.counterSize,
								CounterNum: p.nextCounter,
							})
							p.nextCounter++
							p.setSelectedAnnotation(len(p.annotations) - 1)
							p.movingAnn = true
							p.moveAnnStartPx = canvas.PointF{X: px, Y: py}
							p.moveAnnLastPx = canvas.PointF{X: px, Y: py}
							p.moveAnnMoved = false
							p.moveAnnUndoPushed = true
							p.moveAnnFromTextTool = false
							p.moveAnnWasSelected = false
							return true

						case canvas.ToolText:
							iw := float32(max(1, p.capture.Image.Bounds().Dx()))
							tol := 10 * iw / max(1, viewW)
							if hit := canvas.HitTestAnnotationKind(p.annotations, canvas.ToolText, px, py, tol); hit >= 0 {
								if ev.Clicks >= 2 {
									p.beginInlineTextEdit(hit)
									return true
								}
								p.moveAnnWasSelected = p.selectedAnnIdx == hit
								p.setSelectedAnnotation(hit)
								p.movingAnn = true
								p.moveAnnStartPx = canvas.PointF{X: px, Y: py}
								p.moveAnnLastPx = canvas.PointF{X: px, Y: py}
								p.moveAnnMoved = false
								p.moveAnnUndoPushed = false
								p.moveAnnFromTextTool = true
							} else {
								p.beginInlineTextNew(px, py)
							}
							return true

						case canvas.ToolMeasure:
							ipx, ipy := p.dipToPx(ev.X, ev.Y, viewW, viewH)
							m := winapi.MeasureEdges(p.capture.Image, ipx, ipy, 28)
							if m.Valid {
								p.pushUndo()
								p.nextAnnID++
								p.annotations = append(p.annotations, canvas.Annotation{
									ID:         p.nextAnnID,
									Kind:       canvas.ToolMeasure,
									Start:      canvas.PointF{X: float32(m.OriginX), Y: float32(m.OriginY)},
									Color:      p.activeColor(),
									MeasLeft:   m.Left,
									MeasRight:  m.Right,
									MeasTop:    m.Top,
									MeasBottom: m.Bottom,
								})
								p.selectedAnnIdx = len(p.annotations) - 1
							}
							return true

						default:
							p.drawing = true
							p.selectedAnnIdx = -1
							p.nextAnnID++
							pt := canvas.PointF{X: px, Y: py}
							p.draftAnn = canvas.Annotation{
								ID:          p.nextAnnID,
								Kind:        p.activeTool,
								Start:       pt,
								End:         pt,
								Color:       p.activeColor(),
								StrokeWidth: p.strokeWidth,
								Filled:      p.filled,
								Rounded:     p.rounded,
								BlockSize:   int(math.Round(p.blockSize)),
								MosaicStyle: p.mosaicStyle,
							}
							if p.activeTool == canvas.ToolPen || p.activeTool == canvas.ToolHighlighter {
								p.draftAnn.Points = []canvas.PointF{pt}
							}
							return true
						}
					}

					mode := p.hitHandle(ev.X, ev.Y)
					// When in ToolSelect inside selection (not grabbing a resize handle), allow
					// selecting/dragging/editing existing annotations directly on the overlay!
					if p.activeTool == canvas.ToolSelect && mode == dragMove && len(p.annotations) > 0 {
						px, py := p.dipToPxF(ev.X, ev.Y, viewW, viewH)
						iw := float32(max(1, p.capture.Image.Bounds().Dx()))
						tol := 10 * iw / max(1, viewW)
						if hit := canvas.HitTestAnnotation(p.annotations, px, py, tol); hit >= 0 {
							if ev.Clicks >= 2 && p.annotations[hit].Kind == canvas.ToolText {
								p.beginInlineTextEdit(hit)
								return true
							}
							p.setSelectedAnnotation(hit)
							p.movingAnn = true
							p.moveAnnStartPx = canvas.PointF{X: px, Y: py}
							p.moveAnnLastPx = canvas.PointF{X: px, Y: py}
							p.moveAnnMoved = false
							p.moveAnnUndoPushed = false
							p.moveAnnFromTextTool = false
							p.moveAnnWasSelected = false
							return true
						}
						p.selectedAnnIdx = -1
					}

					if mode == dragMove && ev.Clicks >= 2 && p.activeTool == canvas.ToolSelect {
						p.commitCopy(viewW, viewH)
						return true
					}
					if mode != dragNone && (p.activeTool == canvas.ToolSelect || mode != dragMove) {
						p.selectedAnnIdx = -1
						p.selX0, p.selY0, p.selX1, p.selY1 = p.normSel()
						p.origX0, p.origY0, p.origX1, p.origY1 = p.selX0, p.selY0, p.selX1, p.selY1
						p.dragStartX, p.dragStartY = ev.X, ev.Y
						p.dragMode = mode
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
				if ev.Button != 0 {
					return false
				}
				if p.liveOCR.Active && p.liveOCR.Dragging {
					x0, y0, x1, y1 := p.normSel()
					cx := clamp32(ev.X, x0, x1)
					cy := clamp32(ev.Y, y0, y1)
					px, py := p.dipToPxF(cx, cy, viewW, viewH)
					p.liveOCR.PointerUp(px, py, ev.Mods, ev.Canceled)
					return true
				}
				if p.movingAnn {
					moved := p.moveAnnMoved
					fromText := p.moveAnnFromTextTool
					wasSel := p.moveAnnWasSelected
					idx := p.selectedAnnIdx
					p.movingAnn = false
					p.moveAnnMoved = false
					p.moveAnnUndoPushed = false
					p.moveAnnFromTextTool = false
					p.moveAnnWasSelected = false
					if !ev.Canceled && !moved && fromText && wasSel && idx >= 0 && idx < len(p.annotations) && p.annotations[idx].Kind == canvas.ToolText {
						p.beginInlineTextEdit(idx)
					}
					return true
				}
				if p.drawing {
					p.drawing = false
					if !ev.Canceled {
						minX, minY, maxX, maxY := p.draftAnn.Bounds()
						isRedactTool := p.draftAnn.Kind == canvas.ToolPixelate || p.draftAnn.Kind == canvas.ToolBlur
						clickTol := float32(3)
						if isRedactTool {
							clickTol = 5
						}
						if maxX-minX >= clickTol || maxY-minY >= clickTol || len(p.draftAnn.Points) >= 2 {
							p.pushUndo()
							p.annotations = append(p.annotations, p.draftAnn)
							p.selectedAnnIdx = len(p.annotations) - 1
							if isRedactTool || p.draftAnn.Kind == canvas.ToolSpotlight {
								p.effectDirty = true
							}
						} else if isRedactTool {
							// One-click toggle: clicking an existing mosaic/blur block removes it;
							// otherwise clicking a recognized OCR word tightly redacts that token.
							if hit := hitRedactionAnnotation(p.annotations, p.draftAnn.Start.X, p.draftAnn.Start.Y); hit >= 0 {
								p.pushUndo()
								p.annotations = append(p.annotations[:hit], p.annotations[hit+1:]...)
								if p.selectedAnnIdx == hit {
									p.selectedAnnIdx = -1
								} else if p.selectedAnnIdx > hit {
									p.selectedAnnIdx--
								}
								p.effectDirty = true
							} else if (ev.Mods&ui.Alt != 0) && len(p.ocrLines) > 0 {
								if lineW, ok := redact.FindLineAt(p.ocrLines, p.draftAnn.Start.X, p.draftAnn.Start.Y); ok {
									p.nextAnnID++
									if ann, valid := makeWordRedactionAnnotation(lineW, p.capture.Image.Bounds(), p.draftAnn.Kind, p.mosaicStyle, int(math.Round(p.blockSize)), p.nextAnnID); valid {
										p.pushUndo()
										p.annotations = append(p.annotations, ann)
										p.selectedAnnIdx = len(p.annotations) - 1
										p.effectDirty = true
									}
								}
							} else if len(p.ocrWords) > 0 {
								if word, ok := redact.FindWordAt(p.ocrWords, p.draftAnn.Start.X, p.draftAnn.Start.Y); ok {
									p.nextAnnID++
									if ann, valid := makeWordRedactionAnnotation(word, p.capture.Image.Bounds(), p.draftAnn.Kind, p.mosaicStyle, int(math.Round(p.blockSize)), p.nextAnnID); valid {
										p.pushUndo()
										p.annotations = append(p.annotations, ann)
										p.selectedAnnIdx = len(p.annotations) - 1
										p.effectDirty = true
									}
								}
							}
						}
					}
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
							switch p.session.captureMode {
							case captureModeLong:
								p.commitLongCapture(viewW, viewH)
							case captureModeOCR:
								p.toggleLiveOCR(viewW, viewH)
							}
							return true
						}
						p.hasSelection = false
						return true
					}
					p.selX0, p.selY0, p.selX1, p.selY1 = x0, y0, x1, y1
					p.hasSelection = true
					switch p.session.captureMode {
					case captureModeLong:
						p.commitLongCapture(viewW, viewH)
					case captureModeOCR:
						p.toggleLiveOCR(viewW, viewH)
					}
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
					for i, a := range p.annotations {
						if p.textEditing && i == p.textEditIdx {
							continue
						}
						canvas.DrawAnnotationLive(pt, a, 0, 0, scale, i == p.selectedAnnIdx, false)
					}
					if p.drawing {
						canvas.DrawAnnotationLive(pt, p.draftAnn, 0, 0, scale, false, true)
					}
					if !p.liveOCR.Active && !p.drawing && (p.activeTool == canvas.ToolPixelate || p.activeTool == canvas.ToolBlur) && p.mouseInside {
						if hoverRemoveIdx >= 0 && hoverRemoveIdx < len(p.annotations) {
							minX, minY, maxX, maxY := p.annotations[hoverRemoveIdx].Bounds()
							hr := ui.Rect{
								X: minX * pxToDipX,
								Y: minY * pxToDipY,
								W: (maxX - minX) * pxToDipX,
								H: (maxY - minY) * pxToDipY,
							}
							drawRedactionRemoveHint(pt, hr)
						} else if hasHoverWord {
							wr := ui.Rect{
								X: float32(hoverWord.Rect.Min.X-3) * pxToDipX,
								Y: float32(hoverWord.Rect.Min.Y-2) * pxToDipY,
								W: float32(hoverWord.Rect.Dx()+6) * pxToDipX,
								H: float32(hoverWord.Rect.Dy()+4) * pxToDipY,
							}
							drawWordRedactHint(pt, wr, hoverWordIsLine)
						}
					}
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
					((p.activeTool == canvas.ToolPixelate || p.activeTool == canvas.ToolBlur || p.activeTool == canvas.ToolMeasure) && p.mouseInside))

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
					drawBracket := func(x0, y0, dx, dy float32) {
						var path ui.Path
						path.MoveTo(x0+dx*arm, y0)
						path.LineTo(x0+dx*cr, y0)
						path.QuadTo(x0, y0, x0, y0+dy*cr)
						path.LineTo(x0, y0+dy*arm)
						pt.StrokePath(&path, 4.2, glasswork.KindDark.Inks().Accent.Alpha(0.38))
						pt.StrokePath(&path, 2.2, ui.Hex("#FFFFFF").Alpha(0.98))
					}
					drawBracket(bx0, by0, 1, 1)
					drawBracket(bx1, by0, -1, 1)
					drawBracket(bx0, by1, 1, -1)
					drawBracket(bx1, by1, -1, -1)
				}

				if p.hasSelection && p.dragMode == dragNone && !p.drawing && !p.liveOCR.Dragging {
					cx, cy := (bx0+bx1)/2, (by0+by1)/2
					handleStroke := ui.Hex("#141416").Alpha(0.85)
					// Crisp machined ceramic corner handles
					corners := [4][2]float32{
						{bx0, by0}, {bx1, by0}, {bx1, by1}, {bx0, by1},
					}
					for _, hp := range corners {
						hr := ui.Rect{X: hp[0] - 4.25, Y: hp[1] - 4.25, W: 8.5, H: 8.5}
						pt.Shadow(hr, 4.25, 0, 1.5, 4.5, 0, ui.RGBA(0, 0, 0, 0.38))
						pt.Fill(hr, ui.Hex("#FFFFFF"), 4.25)
						pt.Stroke(hr, handleStroke, 4.25, 1.45)
					}
					// Sleek machined edge pill grips (or compact pearls on narrow selections)
					if selRect.W >= 56 {
						for _, ey := range [2]float32{by0, by1} {
							hr := ui.Rect{X: cx - 7, Y: ey - 2.6, W: 14, H: 5.2}
							pt.Shadow(hr, 2.6, 0, 1, 4, 0, ui.RGBA(0, 0, 0, 0.36))
							pt.Fill(hr, ui.Hex("#FFFFFF"), 2.6)
							pt.Stroke(hr, handleStroke, 2.6, 1.35)
						}
					} else {
						for _, ey := range [2]float32{by0, by1} {
							hr := ui.Rect{X: cx - 3.5, Y: ey - 3.5, W: 7, H: 7}
							pt.Shadow(hr, 3.5, 0, 1, 4, 0, ui.RGBA(0, 0, 0, 0.36))
							pt.Fill(hr, ui.Hex("#FFFFFF"), 3.5)
							pt.Stroke(hr, handleStroke, 3.5, 1.35)
						}
					}
					if selRect.H >= 56 {
						for _, ex := range [2]float32{bx0, bx1} {
							hr := ui.Rect{X: ex - 2.6, Y: cy - 7, W: 5.2, H: 14}
							pt.Shadow(hr, 2.6, 0, 1, 4, 0, ui.RGBA(0, 0, 0, 0.36))
							pt.Fill(hr, ui.Hex("#FFFFFF"), 2.6)
							pt.Stroke(hr, handleStroke, 2.6, 1.35)
						}
					} else {
						for _, ex := range [2]float32{bx0, bx1} {
							hr := ui.Rect{X: ex - 3.5, Y: cy - 3.5, W: 7, H: 7}
							pt.Shadow(hr, 3.5, 0, 1, 4, 0, ui.RGBA(0, 0, 0, 0.36))
							pt.Fill(hr, ui.Hex("#FFFFFF"), 3.5)
							pt.Stroke(hr, handleStroke, 3.5, 1.35)
						}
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

			if p.mouseInside && !otherHasSelection && (!p.hasSelection || p.dragMode != dragNone) {
				if p.dragMode == dragNone && !p.snapEnabled {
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
		}

		// SIBLING layer above `surface`: Compact top-left window style chip (圆角 / 圆角+投影 / 直角)
		if p.hasSelection && p.cleanWindowBadge && p.dragMode == dragNone && !p.drawing && !p.liveOCR.Dragging && !p.textEditing {
			p.renderCleanWindowCornerChip(c, viewW, viewH)
		}

		// SIBLING layer above `surface`: Silent zero-friction QR code action pill (only when a QR code is found)
		if p.hasSelection && p.qrFound && p.dragMode == dragNone && !p.drawing && !p.liveOCR.Active && !p.textEditing {
			p.renderQRPill(c, viewW, viewH)
		}

		// SIBLING layer above `surface`: QQ-style Glasswork Liquid Glass Toolbar!
		if p.hasSelection && p.dragMode == dragNone && !p.drawing && !p.liveOCR.Dragging {
			p.renderQQGlassToolbar(c, viewW, viewH)
		}
	})
}
