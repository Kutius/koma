package app

import (
	"math"
	"time"

	"github.com/egoist/mygo/ui"

	"koma/internal/canvas"
	"koma/internal/cutout"
	"koma/internal/redact"
	"koma/internal/winapi"
)

func snapConstrainedEndpoint(kind canvas.Tool, start canvas.PointF, ex, ey float32) (float32, float32) {
	dx, dy := ex-start.X, ey-start.Y
	switch kind {
	case canvas.ToolRect, canvas.ToolEllipse, canvas.ToolLoupe:
		side := float32(math.Max(math.Abs(float64(dx)), math.Abs(float64(dy))))
		if dx < 0 {
			ex = start.X - side
		} else {
			ex = start.X + side
		}
		if dy < 0 {
			ey = start.Y - side
		} else {
			ey = start.Y + side
		}
	case canvas.ToolLine, canvas.ToolArrow:
		ang := math.Atan2(float64(dy), float64(dx))
		snapped := math.Round(ang/(math.Pi/4)) * (math.Pi / 4)
		dist := math.Hypot(float64(dx), float64(dy))
		ex = start.X + float32(math.Cos(snapped)*dist)
		ey = start.Y + float32(math.Sin(snapped)*dist)
	}
	return ex, ey
}

func findRedactWordAt(words, lines []winapi.OCRWord, altLine bool, x, y float32) (winapi.OCRWord, bool, bool) {
	if altLine && len(lines) > 0 {
		if lineW, ok := redact.FindLineAt(lines, x, y); ok {
			return lineW, true, true
		}
		return winapi.OCRWord{}, false, false
	}
	if len(words) > 0 {
		if word, ok := redact.FindWordAt(words, x, y); ok {
			return word, true, false
		}
	}
	return winapi.OCRWord{}, false, false
}

func drawInlineTextGrip(pt *ui.Painter, r ui.Rect, dotCol ui.Color) {
	cx, cy := r.X+r.W*0.5, r.Y+r.H*0.5
	for _, dy := range []float32{-4.2, 0, 4.2} {
		for _, dx := range []float32{-2.1, 2.1} {
			pt.Fill(ui.Rect{X: cx + dx - 0.95, Y: cy + dy - 0.95, W: 1.9, H: 1.9}, dotCol, 0.95)
		}
	}
}

func (e *EditorState) canvasSnapInput(tool canvas.Tool, ix, iy float32, mods ui.Modifiers, suppress bool) snapDetectInput {
	return snapDetectInput{
		img:      e.baseImg,
		px:       ix,
		py:       iy,
		tool:     tool,
		mods:     mods,
		ocrWords: e.ocrWords,
		ocrLines: e.ocrLines,
		suppress: suppress,
	}
}

func (e *EditorState) renderCanvasViewport(c *ui.Context, tk appleTokens) {
	vp := ui.Box(c.Key("studio-canvas-viewport")).Absolute().Fill().Background(tk.canvasBg)
	vpHovered := vp.Hovered()
	mods := c.Modifiers()
	altLineMode := mods&ui.Alt != 0
	e.snapImmediate = c.Preferences().ReduceMotion
	hoverRemoveIdx := -1
	var hoverWord winapi.OCRWord
	hasHoverWord := false
	hoverWordIsLine := false

	hoverAnnOrHandle := false
	cur := ui.CursorCrosshair
	if e.liveOCR.Active && e.liveOCR.tx.Active && !c.FocusTakesText() && !e.panning {
		e.liveOCR.tx.Peeking = c.KeyDown(ui.KeySpace)
	} else if e.liveOCR.tx.Peeking {
		e.liveOCR.tx.Peeking = false
	}
	spacePanHold := !c.FocusTakesText() && !e.drawing && !e.movingAnn && !e.isResizingAnn() && !e.cropDrag && !e.cutoutDragging && !e.liveOCR.tx.Active && c.KeyDown(ui.KeySpace)
	switch {
	case e.panning:
		cur = ui.CursorGrabbing
	case spacePanHold:
		cur = ui.CursorGrab
	case e.eyedropperActive:
		cur = ui.CursorCrosshair
	case e.isResizingAnn():
		cur = canvas.HandleCursor(e.resizingHandle)
	case e.liveOCR.Active:
		if e.liveOCR.Dragging || e.liveOCR.HoverValid {
			cur = ui.CursorText
		} else {
			cur = ui.CursorDefault
		}
	case e.movingAnn:
		cur = ui.CursorMove
	default:
		if e.hoverValid && !e.drawing && !e.cutoutDragging && e.selectedAnn() != nil && e.tool != canvas.ToolCrop && e.tool != canvas.ToolCutout {
			if hk := e.selectedHandleAt(float32(e.hoverImgX), float32(e.hoverImgY), handleHitTolDip/max(float32(0.15), e.zoom), e.zoom); hk != canvas.HandleNone {
				cur = canvas.HandleCursor(hk)
				hoverAnnOrHandle = true
				e.clearSnapHoverState()
				break
			}
		}
		if e.hoverValid && !e.drawing && !e.cutoutDragging && !e.textEditing && toolAllowsDirectAnnotHit(e.tool) && len(e.annotations) > 0 {
			if canvas.HitTestAnnotation(e.annotations, float32(e.hoverImgX), float32(e.hoverImgY), directHitTolDip(e.tool)/max(float32(0.15), e.zoom)) >= 0 {
				cur = ui.CursorMove
				hoverAnnOrHandle = true
				e.clearSnapHoverState()
				break
			}
		}
		switch {
		case e.tool == canvas.ToolSelect:
			if e.canPanViewport() {
				cur = ui.CursorGrab
			} else {
				cur = ui.CursorDefault
			}
		case e.tool == canvas.ToolText:
			cur = ui.CursorText
		case e.tool == canvas.ToolCrop && e.hasCrop && e.hoverValid:
			m := e.hitCropHandle(float32(e.hoverImgX), float32(e.hoverImgY), 10/max(float32(0.15), e.zoom))
			if m == dragMove {
				cur = ui.CursorMove
			} else if m != dragNone {
				cur = resizeCursorForMode(m, ui.CursorCrosshair)
			}
		case e.tool == canvas.ToolPixelate && !e.drawing && e.hoverValid:
			hx, hy := float32(e.hoverImgX), float32(e.hoverImgY)
			if hit := hitRedactionAnnotation(e.annotations, hx, hy); hit >= 0 {
				hoverRemoveIdx = hit
				cur = ui.CursorPointer
			} else if w, ok, isLine := findRedactWordAt(e.ocrWords, e.ocrLines, altLineMode, hx, hy); ok {
				hoverWord, hasHoverWord, hoverWordIsLine = w, true, isLine
				cur = ui.CursorPointer
			}
		case toolSupportsSnapHover(e.tool) && !e.drawing && e.hoverValid:
			e.updateSnapHover(e.canvasSnapInput(e.tool, float32(e.hoverImgX), float32(e.hoverImgY), mods, false))
			if delay := e.snapHoverPendingDelay(time.Now()); delay > 0 {
				c.After(delay + 12*time.Millisecond)
			}
		}
	}
	if e.stepSnapVisual(time.Now(), e.tool, !e.liveOCR.Active && e.hoverValid && !hoverAnnOrHandle, c.Preferences().ReduceMotion) {
		c.Invalidate()
	}
	vp.Cursor(cur)

	viewToImg := func(vx, vy float32) (float32, float32) {
		return (vx - e.panX) / e.zoom, (vy - e.panY) / e.zoom
	}

	vp.HandleInput(func(ev ui.InputEvent) bool {
		bw := float32(e.baseImg.Bounds().Dx())
		bh := float32(e.baseImg.Bounds().Dy())

		switch ev.Kind {
		case ui.InputZoom:
			if ev.Scale > 0 {
				e.zoomAround(ev.X, ev.Y, ev.Scale)
			}
			return true

		case ui.InputScroll:
			dw, dh := e.docSize()
			tallScroll := !hasPrimaryMod(ev.Mods) && !ev.Precise && dh > dw*2 && float32(dh)*e.zoom > e.lastViewH-160
			if tallScroll {
				e.panY -= ev.DY
				e.clampViewport(e.lastViewW, e.lastViewH)
				e.lastPanAt = c.Now()
			} else if hasPrimaryMod(ev.Mods) || !ev.Precise {
				if ev.Precise {
					e.zoomAround(ev.X, ev.Y, float32(math.Exp(-float64(ev.DY)*0.006)))
				} else if ev.DY < 0 {
					e.zoomAround(ev.X, ev.Y, 1.15)
				} else if ev.DY > 0 {
					e.zoomAround(ev.X, ev.Y, 1.0/1.15)
				}
			} else {
				e.panX -= ev.DX
				e.panY -= ev.DY
				e.clampViewport(e.lastViewW, e.lastViewH)
				e.lastPanAt = c.Now()
			}
			return true

		case ui.InputPointerDown:
			e.captureOpen = false
			if !e.rollStripMode {
				e.historyOpen = false
			}
			if ev.Button == 1 && e.cutoutDragging {
				e.cutoutDragging = false
				return true
			}
			if ev.Button == 1 && e.eyedropperActive {
				e.cancelEyedropper()
				return true
			}
			if ev.Button == 1 && e.textEditing {
				e.cancelTextEdit()
				return true
			}
			if ev.Button == 1 && e.liveOCR.Active {
				e.exitLiveOCR()
				return true
			}
			if ev.Button == 2 || (ev.Button == 0 && !c.FocusTakesText() && c.KeyDown(ui.KeySpace)) {
				e.panning = true
				e.panPending = false
				e.panButton = ev.Button
				e.panLastX, e.panLastY = ev.X, ev.Y
				e.lastPanAt = c.Now()
				return true
			}
			if ev.Button == 1 && e.canPanViewport() {
				e.panPending = true
				e.panButton = 1
				e.panStartX, e.panStartY = ev.X, ev.Y
				e.panLastX, e.panLastY = ev.X, ev.Y
				return true
			}
			if ev.Button != 0 {
				return false
			}
			ix, iy := viewToImg(ev.X, ev.Y)

			if e.liveOCR.Active {
				if ix >= 0 && ix <= bw && iy >= 0 && iy <= bh {
					e.liveOCR.PointerDown(ix, iy, ev.Clicks, ev.Mods)
					if clickedTx := e.liveOCR.tx.TakeClickedBlockText(); clickedTx != "" {
						e.liveOCRHost().CopyExplicitText(clickedTx, false, "已复制此段译文 (%d 字)")
					}
				} else {
					e.liveOCR.ClearSelection()
				}
				return true
			}

			if e.eyedropperActive {
				px, py := int(math.Floor(float64(ix))), int(math.Floor(float64(iy)))
				if r, g, b, ok := winapi.ColorAt(e.baseImg, px, py); ok {
					col := ui.RGB(r, g, b)
					e.setCustomColor(col)
					e.SetToastColor("已吸取色值 "+FormatPickedColor(r, g, b, e.colorFmt), col)
				} else {
					e.cancelEyedropper()
				}
				return true
			}

			if e.textEditing {
				e.commitTextEdit()
				if e.tool != canvas.ToolText || canvas.HitTestAnnotation(e.annotations, ix, iy, directHitTolDip(e.tool)/max(float32(0.15), e.zoom)) < 0 {
					return true
				}
			}

			if e.tool != canvas.ToolCrop && e.tool != canvas.ToolCutout && e.selectedAnn() != nil {
				if e.tryStartSelectedHandleDrag(ix, iy, handleHitTolDip/max(float32(0.15), e.zoom), e.zoom) {
					return true
				}
			}

			if toolAllowsDirectAnnotHit(e.tool) && len(e.annotations) > 0 {
				if hit := canvas.HitTestAnnotation(e.annotations, ix, iy, directHitTolDip(e.tool)/max(float32(0.15), e.zoom)); hit >= 0 {
					return e.beginDirectAnnotationInteract(hit, ix, iy, ev.Clicks, ev.Mods, e.tool, e.beginInlineTextEdit)
				}
			}

			switch e.tool {
			case canvas.ToolSelect:
				if e.canPanViewport() {
					e.panPending = true
					e.panButton = 0
					e.panPendingClicks = ev.Clicks
					e.panStartX, e.panStartY = ev.X, ev.Y
					e.panLastX, e.panLastY = ev.X, ev.Y
					return true
				}
				e.setSelectedAnnotation(-1)
				if ev.Clicks == 2 {
					e.fitPending = true
				}
				return true

			case canvas.ToolCounter:
				e.placeCounter(clamp32(ix, 0, bw), clamp32(iy, 0, bh))
				return true

			case canvas.ToolText:
				e.beginInlineTextNew(clamp32(ix, 0, bw), clamp32(iy, 0, bh))
				return true

			case canvas.ToolMeasure:
				e.placeMeasure(e.baseImg, int(math.Round(float64(ix))), int(math.Round(float64(iy))), e.measureSens, false)
				return true

			case canvas.ToolCrop:
				cx, cy := clamp32(ix, 0, bw), clamp32(iy, 0, bh)
				if e.hasCrop {
					if mode := e.hitCropHandle(ix, iy, 10/max(float32(0.15), e.zoom)); mode != dragNone {
						x0, y0, x1, y1 := normRectF(e.cropX0, e.cropY0, e.cropX1, e.cropY1)
						e.cropX0, e.cropY0, e.cropX1, e.cropY1 = x0, y0, x1, y1
						e.cropOrigX0, e.cropOrigY0, e.cropOrigX1, e.cropOrigY1 = x0, y0, x1, y1
						e.cropDragStartX, e.cropDragStartY = cx, cy
						e.cropDragMode = mode
						e.cropDrag = true
						return true
					}
				}
				e.cropDrag = true
				e.cropDragMode = dragCreate
				e.cropDragStartX, e.cropDragStartY = cx, cy
				e.hasCrop = true
				e.cropX0, e.cropY0 = cx, cy
				e.cropX1, e.cropY1 = cx, cy
				return true

			case canvas.ToolCutout:
				cx, cy := clamp32(ix, 0, bw), clamp32(iy, 0, bh)
				e.cutoutDragging = true
				e.cutoutStartX, e.cutoutStartY = cx, cy
				e.cutoutCurX, e.cutoutCurY = cx, cy
				e.setSelectedAnnotation(-1)
				return true

			default:
				outsideImg := ix < 0 || ix > bw || iy < 0 || iy > bh
				cx, cy := clamp32(ix, 0, bw), clamp32(iy, 0, bh)
				e.beginDraftWithSnap(e.tool, cx, cy, ev.X, ev.Y, ev.Mods, true, e.canvasSnapInput(e.tool, cx, cy, ev.Mods, outsideImg))
				return true
			}

		case ui.InputPointerMove:
			handled := e.handleCanvasPointerMove(ev, bw, bh)
			if e.panning {
				e.lastPanAt = c.Now()
			}
			return handled

		case ui.InputPointerUp:
			if e.panPending {
				wasSelect := e.panButton == 0
				clicks := e.panPendingClicks
				e.panPending = false
				e.panPendingClicks = 0
				if wasSelect && !ev.Canceled {
					e.setSelectedAnnotation(-1)
					if clicks >= 2 {
						e.fitPending = true
					}
				}
				return true
			}
			if e.panning {
				e.panning = false
				e.lastPanAt = c.Now()
				return true
			}
			if e.liveOCR.Active && e.liveOCR.Dragging {
				ix, iy := viewToImg(ev.X, ev.Y)
				e.liveOCR.PointerUp(clamp32(ix, 0, bw), clamp32(iy, 0, bh), ev.Mods, ev.Canceled)
				return true
			}
			if e.isResizingAnn() {
				e.finishHandleResize(ev.Canceled)
				return true
			}
			if e.movingAnn {
				if idx := e.finishMovingAnn(ev.Canceled); idx >= 0 {
					e.beginInlineTextEdit(idx)
				}
				return true
			}
			if e.cropDrag {
				e.cropDrag = false
				e.cropDragMode = dragNone
				e.cropX0, e.cropY0, e.cropX1, e.cropY1 = normRectF(e.cropX0, e.cropY0, e.cropX1, e.cropY1)
				if e.cropX1-e.cropX0 < 6 || e.cropY1-e.cropY0 < 6 {
					e.hasCrop = false
				}
				return true
			}
			if e.cutoutDragging {
				e.cutoutDragging = false
				if !ev.Canceled && e.baseImg != nil {
					band := cutout.ResolveBand(int(bw), int(bh), e.cutoutStartX, e.cutoutStartY, e.cutoutCurX, e.cutoutCurY, e.cutoutAxisMode, ev.Mods&ui.Alt != 0)
					if band.Valid {
						e.applyCutout(band)
					}
				}
				return true
			}
			if e.drawing {
				e.finishDraftOrClickWithSnap(ev.Canceled, ev.Mods&ui.Alt != 0, ev.Mods, e.baseImg.Bounds(), e.ocrWords, e.ocrLines, true)
				return true
			}
		}
		return false
	})

	vp.Draw(func(pt *ui.Painter, r ui.Rect) {
		prevW, prevH := e.lastViewW, e.lastViewH
		e.lastViewW, e.lastViewH = r.W, r.H
		if e.fitPending {
			e.fitToViewport(r.W, r.H)
		} else if prevW > 0 && prevH > 0 && (math.Abs(float64(r.W-prevW)) > 0.5 || math.Abs(float64(r.H-prevH)) > 0.5) {
			e.panX += (r.W - prevW) * 0.5
			e.panY += (r.H - prevH) * 0.5
			e.clampViewport(r.W, r.H)
		}

		pt.Clip(r, 0, func() {
			drawStudioCanvasBackdrop(pt, r, tk.dark)

			dw, dh := e.docSize()
			ox, oy := r.X+e.panX, r.Y+e.panY
			docRect := ui.Rect{X: ox, Y: oy, W: float32(dw) * e.zoom, H: float32(dh) * e.zoom}

			// Gallery archival print elevation shadow (calm, crisp contact + wide soft ambient)
			const plateRad float32 = 4
			if tk.dark {
				pt.Shadow(docRect, plateRad, 0, 20, 48, 0, ui.RGBA(0, 0, 0, 0.52))
				pt.Shadow(docRect, plateRad, 0, 2, 10, 0, ui.RGBA(0, 0, 0, 0.34))
			} else {
				pt.Shadow(docRect, plateRad, 0, 16, 40, 0, ui.RGBA(24, 24, 24, 0.11))
				pt.Shadow(docRect, plateRad, 0, 2, 8, 0, ui.RGBA(24, 24, 24, 0.06))
			}

			if e.rasterBmp != nil {
				pt.Clip(docRect, plateRad, func() {
					pt.Image(e.rasterBmp, docRect, ui.FillBox)
				})
				frameStroke := ui.RGBA(24, 24, 24, 0.10)
				if tk.dark {
					frameStroke = ui.RGBA(255, 255, 255, 0.10)
				}
				pt.Stroke(docRect, frameStroke, plateRad, 1)
			}

			e.drawAnnotationsAndRedactHints(pt, ox, oy, e.zoom, e.zoom, e.tool, e.liveOCR.Active, e.hoverValid, hoverRemoveIdx, hoverWord, hasHoverWord, hoverWordIsLine)

			if e.liveOCR.Active {
				pt.Clip(docRect, 8, func() {
					e.liveOCR.Draw(pt, docRect, ox, oy, e.zoom, e.zoom, c.Preferences().ReduceMotion)
				})
			}

			if !e.liveOCR.Active && e.tool == canvas.ToolMeasure && e.hoverValid && e.liveMeasure.Valid {
				m := e.liveMeasure
				canvas.DrawAnnotationLive(pt, canvas.Annotation{
					Kind:       canvas.ToolMeasure,
					Start:      canvas.PointF{X: float32(m.OriginX), Y: float32(m.OriginY)},
					Color:      e.activeColor(),
					MeasLeft:   m.Left,
					MeasRight:  m.Right,
					MeasTop:    m.Top,
					MeasBottom: m.Bottom,
				}, ox, oy, e.zoom, false, true)
			}

			if !e.liveOCR.Active && e.tool == canvas.ToolCutout && e.cutoutDragging && dw > 0 && dh > 0 {
				band := cutout.ResolveBand(dw, dh, e.cutoutStartX, e.cutoutStartY, e.cutoutCurX, e.cutoutCurY, e.cutoutAxisMode, mods&ui.Alt != 0)
				cutout.DrawPreview(pt, docRect, dw, dh, band, tk.accent)
			}

			if !e.liveOCR.Active && e.tool == canvas.ToolCrop && e.hasCrop {
				x0, y0, x1, y1 := normRectF(e.cropX0, e.cropY0, e.cropX1, e.cropY1)
				cr := ui.Rect{X: ox + x0*e.zoom, Y: oy + y0*e.zoom, W: (x1 - x0) * e.zoom, H: (y1 - y0) * e.zoom}
				veil := ui.RGBA(0, 0, 0, 0.48)
				pt.Fill(ui.Rect{X: docRect.X, Y: docRect.Y, W: docRect.W, H: cr.Y - docRect.Y}, veil, 0)
				pt.Fill(ui.Rect{X: docRect.X, Y: cr.Y + cr.H, W: docRect.W, H: docRect.Y + docRect.H - (cr.Y + cr.H)}, veil, 0)
				pt.Fill(ui.Rect{X: docRect.X, Y: cr.Y, W: cr.X - docRect.X, H: cr.H}, veil, 0)
				pt.Fill(ui.Rect{X: cr.X + cr.W, Y: cr.Y, W: docRect.X + docRect.W - (cr.X + cr.W), H: cr.H}, veil, 0)

				// Quiet optical rule-of-thirds viewfinder grid inside crop frame
				if cr.W >= 48 && cr.H >= 48 {
					thirdCol := ui.RGBA(255, 255, 255, 0.28)
					for _, f := range [2]float32{1.0 / 3.0, 2.0 / 3.0} {
						pt.Line(cr.X+cr.W*f, cr.Y, cr.X+cr.W*f, cr.Y+cr.H, 1, thirdCol)
						pt.Line(cr.X, cr.Y+cr.H*f, cr.X+cr.W, cr.Y+cr.H*f, 1, thirdCol)
					}
				}
				pt.Stroke(ui.Rect{X: cr.X - 1, Y: cr.Y - 1, W: cr.W + 2, H: cr.H + 2}, ui.RGBA(0, 0, 0, 0.45), 0, 1.5)
				pt.Stroke(cr, ui.Hex("#FFFFFF").Alpha(0.96), 0, 1.5)

				// 8-way precision resize handles
				cx, cy := cr.X+cr.W*0.5, cr.Y+cr.H*0.5
				hStroke := tk.accent
				for _, hp := range [4][2]float32{{cr.X, cr.Y}, {cr.X + cr.W, cr.Y}, {cr.X + cr.W, cr.Y + cr.H}, {cr.X, cr.Y + cr.H}} {
					drawSelectionHandle(pt, ui.Rect{X: hp[0] - 4.25, Y: hp[1] - 4.25, W: 8.5, H: 8.5}, 4.25, hStroke, 1.5)
				}
				if cr.W >= 44 {
					for _, ey := range [2]float32{cr.Y, cr.Y + cr.H} {
						drawSelectionHandle(pt, ui.Rect{X: cx - 7, Y: ey - 2.6, W: 14, H: 5.2}, 2.6, hStroke, 1.4)
					}
				}
				if cr.H >= 44 {
					for _, ex := range [2]float32{cr.X, cr.X + cr.W} {
						drawSelectionHandle(pt, ui.Rect{X: ex - 2.6, Y: cy - 7, W: 5.2, H: 14}, 2.6, hStroke, 1.4)
					}
				}
			}
			if e.eyedropperActive && e.hoverValid && vpHovered && e.baseImg != nil {
				card := computeLoupeCardRect(r.X+e.hoverViewX, r.Y+e.hoverViewY, r.W, r.H)
				drawPixelLoupeCard(pt, &e.loupe, pixelLoupeDrawSpec{
					card: card,
					px:   e.hoverImgX,
					py:   e.hoverImgY,
					imgW: e.baseImg.Bounds().Dx(),
					imgH: e.baseImg.Bounds().Dy(),
					samplePixel: func(x, y int) (uint8, uint8, uint8, uint8) {
						off := y*e.baseImg.Stride + x*4
						pix := e.baseImg.Pix[off : off+4]
						return pix[0], pix[1], pix[2], pix[3]
					},
					cr:            e.hoverR,
					cg:            e.hoverG,
					cb:            e.hoverB,
					colorFmt:      e.colorFmt,
					isDark:        tk.dark,
					accent:        tk.accent,
					leftKey:       "C",
					leftLabel:     "复制",
					showShiftHint: true,
				})
			}

			e.drawViewportScrollIndicators(c, pt, r, tk.dark)
		})
	})
}

func (e *EditorState) drawViewportScrollIndicators(c *ui.Context, pt *ui.Painter, r ui.Rect, dark bool) {
	overX, overY := e.viewportOverflow()
	if !overX && !overY {
		return
	}
	var alpha float32
	if e.panning {
		alpha = 1
	} else if !e.lastPanAt.IsZero() {
		elapsed := c.Now().Sub(e.lastPanAt)
		const hold = 550 * time.Millisecond
		const fade = 320 * time.Millisecond
		switch {
		case elapsed < hold:
			alpha = 1
			c.After(hold - elapsed + 16*time.Millisecond)
		case elapsed < hold+fade:
			if c.Preferences().ReduceMotion {
				alpha = 0
			} else {
				alpha = 1 - float32(elapsed-hold)/float32(fade)
				c.Invalidate()
			}
		}
	}
	if alpha <= 0.01 {
		return
	}

	dw, dh := e.docSize()
	docW, docH := float32(dw)*e.zoom, float32(dh)*e.zoom
	thumbCol := ui.RGBA(24, 24, 24, 0.28*alpha)
	if dark {
		thumbCol = ui.RGBA(255, 255, 255, 0.30*alpha)
	}
	const thick float32 = 3.5

	if overY {
		padBottom := e.activeStagePadBottom()
		trackTop := r.Y + studioStagePadTop
		trackH := max(float32(48), r.H-studioStagePadTop-padBottom)
		availH := max(float32(120), r.H-studioStagePadTop-padBottom)
		minPanY := r.H - padBottom - docH
		maxPanY := studioStagePadTop
		span := max(float32(1), maxPanY-minPanY)
		prog := clamp32((maxPanY-e.panY)/span, 0, 1)
		thumbH := clamp32(trackH*(availH/docH), 28, trackH*0.85)
		ty := trackTop + (trackH-thumbH)*prog
		pt.Fill(ui.Rect{X: r.X + r.W - 8 - thick, Y: ty, W: thick, H: thumbH}, thumbCol, thick*0.5)
	}
	if overX {
		trackLeft := r.X + studioStagePadX
		trackW := max(float32(48), r.W-studioStagePadX*2)
		availW := max(float32(120), r.W-studioStagePadX*2)
		minPanX := r.W - studioStagePadX - docW
		maxPanX := studioStagePadX
		span := max(float32(1), maxPanX-minPanX)
		prog := clamp32((maxPanX-e.panX)/span, 0, 1)
		thumbW := clamp32(trackW*(availW/docW), 28, trackW*0.85)
		tx := trackLeft + (trackW-thumbW)*prog
		pt.Fill(ui.Rect{X: tx, Y: r.Y + r.H - 7 - thick, W: thumbW, H: thick}, thumbCol, thick*0.5)
	}
}

func (e *EditorState) handleCanvasPointerMove(ev ui.InputEvent, bw, bh float32) bool {
	if e.panPending {
		dx, dy := ev.X-e.panStartX, ev.Y-e.panStartY
		if dx*dx+dy*dy >= 9 {
			e.panPending = false
			e.panPendingClicks = 0
			e.panning = true
			e.panX += ev.X - e.panLastX
			e.panY += ev.Y - e.panLastY
			e.clampViewport(e.lastViewW, e.lastViewH)
			e.panLastX, e.panLastY = ev.X, ev.Y
		}
		return true
	}
	if e.panning {
		e.panX += ev.X - e.panLastX
		e.panY += ev.Y - e.panLastY
		e.clampViewport(e.lastViewW, e.lastViewH)
		e.panLastX, e.panLastY = ev.X, ev.Y
		return true
	}
	ix, iy := (ev.X-e.panX)/e.zoom, (ev.Y-e.panY)/e.zoom

	hoverChanged := false
	if e.liveOCR.Active {
		if e.liveOCR.Dragging {
			e.liveOCR.PointerMove(clamp32(ix, 0, bw), clamp32(iy, 0, bh))
			return true
		}
		if ix >= 0 && ix <= bw && iy >= 0 && iy <= bh {
			e.liveOCR.UpdateHover(ix, iy)
		} else {
			e.liveOCR.ClearHover()
		}
		hoverChanged = true
	}

	prevHoverValid := e.hoverValid
	prevViewX, prevViewY := e.hoverViewX, e.hoverViewY
	prevImgX, prevImgY := e.hoverImgX, e.hoverImgY
	prevR, prevG, prevB := e.hoverR, e.hoverG, e.hoverB
	px, py := int(math.Floor(float64(ix))), int(math.Floor(float64(iy)))
	if r, g, b, ok := winapi.ColorAt(e.baseImg, px, py); ok {
		e.hoverValid = true
		e.hoverViewX, e.hoverViewY = ev.X, ev.Y
		e.hoverImgX, e.hoverImgY = px, py
		e.hoverR, e.hoverG, e.hoverB = r, g, b
		if !e.liveOCR.Active && e.tool == canvas.ToolMeasure && (px != e.lastMeasX || py != e.lastMeasY) {
			e.liveMeasure = winapi.MeasureEdges(e.baseImg, px, py, e.measureSens)
			e.lastMeasX, e.lastMeasY = px, py
			hoverChanged = true
		}
	} else {
		e.hoverValid = false
	}

	if e.hoverValid != prevHoverValid {
		hoverChanged = true
	} else if e.hoverValid {
		if e.eyedropperActive && (e.hoverViewX != prevViewX || e.hoverViewY != prevViewY || e.hoverImgX != prevImgX || e.hoverImgY != prevImgY) {
			hoverChanged = true
		} else if e.hoverR != prevR || e.hoverG != prevG || e.hoverB != prevB {
			hoverChanged = true
		} else if (e.hoverImgX != prevImgX || e.hoverImgY != prevImgY) &&
			(len(e.annotations) > 0 || (e.tool == canvas.ToolCrop && e.hasCrop) || e.tool == canvas.ToolPixelate) {
			hoverChanged = true
		}
	}

	// Defer expensive CPU blur/pixelate re-bake until pointer-up so dragging stays 60-144fps!
	if e.updateHandleResize(clamp32(ix, 0, bw), clamp32(iy, 0, bh), ev.Mods&ui.Shift != 0, ev.Mods&ui.Alt != 0, false) {
		return true
	}
	if e.moveSelectedAnn(ix, iy, 3/max(float32(0.15), e.zoom), false) {
		return true
	}

	if e.cropDrag {
		e.updateCropDrag(clamp32(ix, 0, bw), clamp32(iy, 0, bh), bw, bh, ev.Mods&ui.Shift != 0, ev.Mods&ui.Alt != 0)
		return true
	}

	if e.cutoutDragging {
		e.cutoutCurX, e.cutoutCurY = clamp32(ix, 0, bw), clamp32(iy, 0, bh)
		return true
	}

	if e.drawing {
		cx, cy := clamp32(ix, 0, bw), clamp32(iy, 0, bh)
		e.updateDraftWithSnap(cx, cy, ev.X, ev.Y, ev.Mods&ui.Shift != 0)
		return true
	}
	if e.hoverValid && !e.liveOCR.Active && !e.eyedropperActive && toolSupportsSnapHover(e.tool) {
		overExisting := e.selectedHandleAt(ix, iy, handleHitTolDip/max(float32(0.15), e.zoom), e.zoom) != canvas.HandleNone ||
			(toolAllowsDirectAnnotHit(e.tool) && len(e.annotations) > 0 &&
				canvas.HitTestAnnotation(e.annotations, ix, iy, directHitTolDip(e.tool)/max(float32(0.15), e.zoom)) >= 0)
		if overExisting {
			if e.snapHoverTarget.Valid || e.hasSnapPending() {
				hoverChanged = true
			}
			e.clearSnapHoverState()
			return hoverChanged
		}
		prev := e.snapHoverTarget
		next := e.updateSnapHover(e.canvasSnapInput(e.tool, ix, iy, ev.Mods, false))
		if next != prev || e.hasSnapPending() {
			return true
		}
	}
	return hoverChanged
}

func (e *EditorState) renderStudioInlineTextEditor(c *ui.Context, tk appleTokens) {
	if e.baseImg == nil {
		return
	}
	viewW, viewH := c.Size()
	bw, bh := float32(e.baseImg.Bounds().Dx()), float32(e.baseImg.Bounds().Dy())
	dipX := e.panX + e.textEditPt.X*e.zoom
	dipY := e.panY + e.textEditPt.Y*e.zoom
	fs := max(float32(8), canvas.ClampFontSizePx(canvas.ClampFontSize(float32(e.fontSize))*e.pxScale())*e.zoom)
	singleLineH := e.inlineTextSingleLineH(fs)
	minWrapW := inlineTextMinWrapWidth(fs)
	rawLeft := dipX - inlineTextOriginOffX
	rawTop := dipY - inlineTextOriginOffY
	left := clamp32(rawLeft, 16, max(16, viewW-minWrapW-16))
	top := clamp32(rawTop, 56, max(56, viewH-singleLineH-128))
	invZ := 1 / max(float32(0.15), e.zoom)
	if e.textEditIdx < 0 && !e.textEditDragging && (abs32(left-rawLeft) > 0.5 || abs32(top-rawTop) > 0.5) {
		e.textEditPt = canvas.PointF{
			X: clamp32((left+inlineTextOriginOffX-e.panX)*invZ, 0, max(0, bw-24)),
			Y: clamp32((top+inlineTextOriginOffY-e.panY)*invZ, 0, max(0, bh-24)),
		}
	}

	e.renderInlineTextEditorWidget(c, inlineTextEditorConfig{
		keyPrefix: "studio-inline-text",
		left:      left,
		top:       top,
		maxWrapW:  max(minWrapW, viewW-left-16),
		fontSize:  fs,
		accent:    tk.accent,
		clampDrag: func(orig canvas.PointF, dxDip, dyDip float32) canvas.PointF {
			return canvas.PointF{
				X: clamp32(orig.X+dxDip*invZ, 0, max(0, bw-24)),
				Y: clamp32(orig.Y+dyDip*invZ, 0, max(0, bh-24)),
			}
		},
	})
}

func (e *EditorState) hitCropHandle(ix, iy, tol float32) dragMode {
	if !e.hasCrop {
		return dragNone
	}
	return hitRect8Handle(e.cropX0, e.cropY0, e.cropX1, e.cropY1, ix, iy, tol)
}

func (e *EditorState) updateCropDrag(ix, iy, bw, bh float32, shift, alt bool) {
	e.cropX0, e.cropY0, e.cropX1, e.cropY1 = applyRect8DragWithAspect(
		e.cropDragMode,
		e.cropOrigX0, e.cropOrigY0, e.cropOrigX1, e.cropOrigY1,
		e.cropDragStartX, e.cropDragStartY, ix, iy,
		bw, bh, shift, alt, e.cropAspect.ratio(),
	)
}

type cropAspectPreset int

const (
	cropAspectFree cropAspectPreset = iota
	cropAspect1x1
	cropAspect16x9
	cropAspect4x3
)

var cropAspectOrder = []cropAspectPreset{
	cropAspectFree,
	cropAspect1x1,
	cropAspect16x9,
	cropAspect4x3,
}

func (p cropAspectPreset) label() string {
	switch p {
	case cropAspect1x1:
		return "1:1"
	case cropAspect16x9:
		return "16:9"
	case cropAspect4x3:
		return "4:3"
	default:
		return "自由"
	}
}

func (p cropAspectPreset) tip() string {
	switch p {
	case cropAspect1x1:
		return "锁定 1:1 正方形比例"
	case cropAspect16x9:
		return "锁定 16:9 宽屏比例"
	case cropAspect4x3:
		return "锁定 4:3 标准比例"
	default:
		return "自由比例裁剪（按住 Shift 锁定正方形）"
	}
}

func (p cropAspectPreset) ratio() float32 {
	switch p {
	case cropAspect1x1:
		return 1.0
	case cropAspect16x9:
		return 16.0 / 9.0
	case cropAspect4x3:
		return 4.0 / 3.0
	default:
		return 0
	}
}

func (e *EditorState) setCropAspect(preset cropAspectPreset) {
	e.cropAspect = preset
	ratio := preset.ratio()
	if ratio <= 0 || e.baseImg == nil {
		return
	}
	bw := float32(e.baseImg.Bounds().Dx())
	bh := float32(e.baseImg.Bounds().Dy())
	if bw < 8 || bh < 8 {
		return
	}
	if e.hasCrop {
		x0, y0, x1, y1 := normRectF(e.cropX0, e.cropY0, e.cropX1, e.cropY1)
		cx, cy := (x0+x1)*0.5, (y0+y1)*0.5
		e.cropX0, e.cropY0, e.cropX1, e.cropY1 = fitAspectRectCentered(cx, cy, x1-x0, y1-y0, bw, bh, ratio)
		return
	}
	e.hasCrop = true
	e.cropX0, e.cropY0, e.cropX1, e.cropY1 = fitAspectRectCentered(bw*0.5, bh*0.5, bw*0.84, bh*0.84, bw, bh, ratio)
}
