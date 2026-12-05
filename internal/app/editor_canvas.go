package app

import (
	"math"
	"sync"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/shader"

	"koma/internal/canvas"
	"koma/internal/redact"
	"koma/internal/winapi"
)

var (
	dotGridShader = shader.MustCompile(`package main

var DotColor vec4

func Fragment(dst vec4, pos vec2) vec4 {
	cell := mod(pos, vec2(24.0, 24.0)) - vec2(12.0, 12.0)
	d := length(cell)
	aa := max(0.75/pixelScale(), 0.35)
	a := 1.0 - smoothstep(0.68-aa, 0.68+aa, d)
	alpha := a * DotColor.a
	return vec4(DotColor.rgb*alpha, alpha)
}
`)
	uDotColor         = dotGridShader.Uniform("DotColor")
	dotGridValuesPool = sync.Pool{
		New: func() any { return dotGridShader.NewValues() },
	}
)

func (e *EditorState) renderCanvasViewport(c *ui.Context, tk appleTokens) {
	vp := ui.Box(c).Absolute().Fill().Background(tk.canvasBg)
	altLineMode := c.Modifiers()&ui.Alt != 0
	hoverRemoveIdx := -1
	var hoverWord winapi.OCRWord
	hasHoverWord := false
	hoverWordIsLine := false

	cur := ui.CursorCrosshair
	switch {
	case e.panning:
		cur = ui.CursorGrabbing
	case e.liveOCR.Active:
		if e.liveOCR.Dragging || e.liveOCR.HoverValid {
			cur = ui.CursorText
		} else {
			cur = ui.CursorDefault
		}
	case e.movingAnn:
		cur = ui.CursorMove
	case e.tool == canvas.ToolSelect:
		cur = ui.CursorDefault
		if e.hoverValid && len(e.annotations) > 0 && canvas.HitTestAnnotation(e.annotations, float32(e.hoverImgX), float32(e.hoverImgY), 8/e.zoom) >= 0 {
			cur = ui.CursorMove
		}
	case e.tool == canvas.ToolText:
		cur = ui.CursorText
		if !e.textEditing && e.hoverValid && len(e.annotations) > 0 && canvas.HitTestAnnotationKind(e.annotations, canvas.ToolText, float32(e.hoverImgX), float32(e.hoverImgY), 10/e.zoom) >= 0 {
			cur = ui.CursorMove
		}
	case e.tool == canvas.ToolCounter:
		cur = ui.CursorCrosshair
		if e.hoverValid && len(e.annotations) > 0 && canvas.HitTestAnnotationKind(e.annotations, canvas.ToolCounter, float32(e.hoverImgX), float32(e.hoverImgY), 10/e.zoom) >= 0 {
			cur = ui.CursorMove
		}
	case (e.tool == canvas.ToolPixelate || e.tool == canvas.ToolBlur) && !e.drawing && e.hoverValid:
		if hit := hitRedactionAnnotation(e.annotations, float32(e.hoverImgX), float32(e.hoverImgY)); hit >= 0 {
			hoverRemoveIdx = hit
			cur = ui.CursorPointer
		} else if altLineMode && len(e.ocrLines) > 0 {
			if lineW, ok := redact.FindLineAt(e.ocrLines, float32(e.hoverImgX), float32(e.hoverImgY)); ok {
				hoverWord = lineW
				hasHoverWord = true
				hoverWordIsLine = true
				cur = ui.CursorPointer
			}
		} else if len(e.ocrWords) > 0 {
			if word, ok := redact.FindWordAt(e.ocrWords, float32(e.hoverImgX), float32(e.hoverImgY)); ok {
				hoverWord = word
				hasHoverWord = true
				cur = ui.CursorPointer
			}
		}
	}
	vp.Cursor(cur)

	_, _, imgOffX, imgOffY := e.docDisplaySize()
	viewToImg := func(vx, vy float32) (float32, float32) {
		return (vx-e.panX)/e.zoom - float32(imgOffX), (vy-e.panY)/e.zoom - float32(imgOffY)
	}
	imgOriginOnView := func() (float32, float32) {
		return e.panX + float32(imgOffX)*e.zoom, e.panY + float32(imgOffY)*e.zoom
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
			dw, dh, _, _ := e.docDisplaySize()
			tallScroll := ev.Mods&ui.Ctrl == 0 && !ev.Precise && dh > dw*2 && float32(dh)*e.zoom > e.lastViewH-160
			if tallScroll {
				e.panY -= ev.DY
				minPanY := e.lastViewH - 140 - float32(dh)*e.zoom
				maxPanY := float32(92)
				e.panY = clamp32(e.panY, minPanY, maxPanY)
			} else if ev.Mods&ui.Ctrl != 0 || !ev.Precise {
				if ev.DY < 0 {
					e.zoomAround(ev.X, ev.Y, 1.15)
				} else if ev.DY > 0 {
					e.zoomAround(ev.X, ev.Y, 1.0/1.15)
				}
			} else {
				e.panX -= ev.DX
				e.panY -= ev.DY
			}
			return true

		case ui.InputPointerDown:
			if ev.Button == 1 && e.textEditing {
				e.cancelTextEdit()
				return true
			}
			if ev.Button == 1 && e.liveOCR.Active {
				e.exitLiveOCR()
				return true
			}
			if ev.Button == 2 || (ev.Button == 0 && c.KeyDown(ui.KeySpace)) {
				e.panning = true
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
				} else {
					e.liveOCR.ClearSelection()
				}
				return true
			}

			if e.textEditing {
				e.commitTextEdit()
				if e.tool != canvas.ToolText {
					return true
				}
				if canvas.HitTestAnnotationKind(e.annotations, canvas.ToolText, ix, iy, 10/e.zoom) < 0 {
					return true
				}
			}

			switch e.tool {
			case canvas.ToolSelect:
				hit := canvas.HitTestAnnotation(e.annotations, ix, iy, 8/e.zoom)
				e.setSelectedAnnotation(hit)
				if hit >= 0 {
					if e.annotations[hit].Kind == canvas.ToolText && ev.Clicks >= 2 {
						e.beginInlineTextEdit(hit)
						return true
					}
					e.movingAnn = true
					e.moveAnnUndoPushed = false
					e.moveAnnMoved = false
					e.moveAnnFromTextTool = false
					e.moveAnnWasSelected = false
					e.moveStartImgX, e.moveStartImgY = ix, iy
					e.moveLastImgX, e.moveLastImgY = ix, iy
				}
				return true

			case canvas.ToolCounter:
				if hit := canvas.HitTestAnnotationKind(e.annotations, canvas.ToolCounter, ix, iy, 10/e.zoom); hit >= 0 {
					e.setSelectedAnnotation(hit)
					e.movingAnn = true
					e.moveAnnUndoPushed = false
					e.moveAnnMoved = false
					e.moveAnnFromTextTool = false
					e.moveAnnWasSelected = false
					e.moveStartImgX, e.moveStartImgY = ix, iy
					e.moveLastImgX, e.moveLastImgY = ix, iy
					return true
				}
				e.pushUndo()
				e.nextAnnID++
				cx, cy := clamp32(ix, 0, bw), clamp32(iy, 0, bh)
				e.annotations = append(e.annotations, canvas.Annotation{
					ID:         e.nextAnnID,
					Kind:       canvas.ToolCounter,
					Start:      canvas.PointF{X: cx, Y: cy},
					Color:      e.activeColor(),
					FontSize:   e.counterSize,
					CounterNum: e.nextCounter,
				})
				e.nextCounter++
				e.setSelectedAnnotation(len(e.annotations) - 1)
				e.movingAnn = true
				e.moveAnnUndoPushed = true
				e.moveAnnMoved = false
				e.moveAnnFromTextTool = false
				e.moveAnnWasSelected = false
				e.moveStartImgX, e.moveStartImgY = ix, iy
				e.moveLastImgX, e.moveLastImgY = ix, iy
				return true

			case canvas.ToolText:
				if hit := canvas.HitTestAnnotationKind(e.annotations, canvas.ToolText, ix, iy, 10/e.zoom); hit >= 0 {
					if ev.Clicks >= 2 {
						e.beginInlineTextEdit(hit)
						return true
					}
					e.moveAnnWasSelected = e.selectedIdx == hit
					e.setSelectedAnnotation(hit)
					e.movingAnn = true
					e.moveAnnUndoPushed = false
					e.moveAnnMoved = false
					e.moveAnnFromTextTool = true
					e.moveStartImgX, e.moveStartImgY = ix, iy
					e.moveLastImgX, e.moveLastImgY = ix, iy
					return true
				}
				e.beginInlineTextNew(clamp32(ix, 0, bw), clamp32(iy, 0, bh))
				return true

			case canvas.ToolMeasure:
				px, py := int(math.Round(float64(ix))), int(math.Round(float64(iy)))
				m := winapi.MeasureEdges(e.baseImg, px, py, e.measureSens)
				if m.Valid {
					e.pushUndo()
					e.nextAnnID++
					e.annotations = append(e.annotations, canvas.Annotation{
						ID:         e.nextAnnID,
						Kind:       canvas.ToolMeasure,
						Start:      canvas.PointF{X: float32(m.OriginX), Y: float32(m.OriginY)},
						Color:      e.activeColor(),
						MeasLeft:   m.Left,
						MeasRight:  m.Right,
						MeasTop:    m.Top,
						MeasBottom: m.Bottom,
					})
				}
				return true

			case canvas.ToolCrop:
				e.cropDrag = true
				e.hasCrop = true
				cx, cy := clamp32(ix, 0, bw), clamp32(iy, 0, bh)
				e.cropX0, e.cropY0 = cx, cy
				e.cropX1, e.cropY1 = cx, cy
				return true

			default:
				e.drawing = true
				e.nextAnnID++
				pt := canvas.PointF{X: clamp32(ix, 0, bw), Y: clamp32(iy, 0, bh)}
				e.draftAnn = canvas.Annotation{
					ID:          e.nextAnnID,
					Kind:        e.tool,
					Start:       pt,
					End:         pt,
					Color:       e.activeColor(),
					StrokeWidth: e.strokeWidth,
					Filled:      e.filled,
					Rounded:     e.rounded,
					BlockSize:   int(math.Round(e.blockSize)),
					MosaicStyle: e.mosaicStyle,
				}
				if e.tool == canvas.ToolPen || e.tool == canvas.ToolHighlighter {
					e.draftAnn.Points = []canvas.PointF{pt}
				}
				return true
			}

		case ui.InputPointerMove:
			if e.panning {
				e.panX += ev.X - e.panLastX
				e.panY += ev.Y - e.panLastY
				e.panLastX, e.panLastY = ev.X, ev.Y
				return true
			}
			ix, iy := viewToImg(ev.X, ev.Y)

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
			}

			px, py := int(math.Floor(float64(ix))), int(math.Floor(float64(iy)))
			if r, g, b, ok := winapi.ColorAt(e.baseImg, px, py); ok {
				e.hoverValid = true
				e.hoverImgX, e.hoverImgY = px, py
				e.hoverR, e.hoverG, e.hoverB = r, g, b
				if !e.liveOCR.Active && e.tool == canvas.ToolMeasure && (px != e.lastMeasX || py != e.lastMeasY) {
					e.liveMeasure = winapi.MeasureEdges(e.baseImg, px, py, e.measureSens)
					e.lastMeasX, e.lastMeasY = px, py
				}
			} else {
				e.hoverValid = false
			}

			if e.movingAnn && e.selectedIdx >= 0 && e.selectedIdx < len(e.annotations) {
				if !e.moveAnnMoved {
					thresh := 3 / max(float32(0.15), e.zoom)
					if float32(math.Hypot(float64(ix-e.moveStartImgX), float64(iy-e.moveStartImgY))) < thresh {
						return true
					}
					e.moveAnnMoved = true
				}
				dx, dy := ix-e.moveLastImgX, iy-e.moveLastImgY
				if math.Abs(float64(dx)) >= 0.5 || math.Abs(float64(dy)) >= 0.5 {
					if !e.moveAnnUndoPushed {
						e.pushUndo()
						e.moveAnnUndoPushed = true
					}
					e.annotations[e.selectedIdx].Translate(dx, dy)
					e.moveLastImgX, e.moveLastImgY = ix, iy
				}
				// Defer expensive CPU blur/pixelate re-bake until pointer-up so dragging stays 60-144fps!
				return true
			}

			if e.cropDrag {
				e.cropX1 = clamp32(ix, 0, bw)
				e.cropY1 = clamp32(iy, 0, bh)
				return true
			}

			if e.drawing {
				ex, ey := clamp32(ix, 0, bw), clamp32(iy, 0, bh)
				if ev.Mods&ui.Shift != 0 {
					dx, dy := ex-e.draftAnn.Start.X, ey-e.draftAnn.Start.Y
					switch e.draftAnn.Kind {
					case canvas.ToolRect, canvas.ToolEllipse:
						side := float32(math.Max(math.Abs(float64(dx)), math.Abs(float64(dy))))
						if dx < 0 {
							ex = e.draftAnn.Start.X - side
						} else {
							ex = e.draftAnn.Start.X + side
						}
						if dy < 0 {
							ey = e.draftAnn.Start.Y - side
						} else {
							ey = e.draftAnn.Start.Y + side
						}
					case canvas.ToolLine, canvas.ToolArrow:
						ang := math.Atan2(float64(dy), float64(dx))
						snapped := math.Round(ang/(math.Pi/4)) * (math.Pi / 4)
						dist := math.Hypot(float64(dx), float64(dy))
						ex = e.draftAnn.Start.X + float32(math.Cos(snapped)*dist)
						ey = e.draftAnn.Start.Y + float32(math.Sin(snapped)*dist)
					}
				}
				e.draftAnn.End = canvas.PointF{X: ex, Y: ey}
				if e.draftAnn.Kind == canvas.ToolPen || e.draftAnn.Kind == canvas.ToolHighlighter {
					pts := e.draftAnn.Points
					last := pts[len(pts)-1]
					if math.Hypot(float64(ex-last.X), float64(ey-last.Y)) >= 2.0 {
						e.draftAnn.Points = append(pts, canvas.PointF{X: ex, Y: ey})
					}
				}
				return true
			}
			return false

		case ui.InputPointerUp:
			if e.panning {
				e.panning = false
				return true
			}
			if e.liveOCR.Active && e.liveOCR.Dragging {
				ix, iy := viewToImg(ev.X, ev.Y)
				e.liveOCR.PointerUp(clamp32(ix, 0, bw), clamp32(iy, 0, bh), ev.Mods, ev.Canceled)
				return true
			}
			if e.movingAnn {
				moved := e.moveAnnMoved
				fromText := e.moveAnnFromTextTool
				wasSel := e.moveAnnWasSelected
				idx := e.selectedIdx
				e.movingAnn = false
				e.moveAnnMoved = false
				e.moveAnnUndoPushed = false
				e.moveAnnFromTextTool = false
				e.moveAnnWasSelected = false
				if idx >= 0 && idx < len(e.annotations) {
					if k := e.annotations[idx].Kind; k == canvas.ToolPixelate || k == canvas.ToolBlur || k == canvas.ToolSpotlight {
						e.rasterDirty = true
					}
					if !ev.Canceled && !moved && fromText && wasSel && e.annotations[idx].Kind == canvas.ToolText {
						e.beginInlineTextEdit(idx)
					}
				}
				return true
			}
			if e.cropDrag {
				e.cropDrag = false
				if math.Abs(float64(e.cropX1-e.cropX0)) < 6 || math.Abs(float64(e.cropY1-e.cropY0)) < 6 {
					e.hasCrop = false
				}
				return true
			}
			if e.drawing {
				e.drawing = false
				if ev.Canceled {
					return true
				}
				minX, minY, maxX, maxY := e.draftAnn.Bounds()
				isRedactTool := e.draftAnn.Kind == canvas.ToolPixelate || e.draftAnn.Kind == canvas.ToolBlur
				clickTol := float32(3)
				if isRedactTool {
					clickTol = 5
				}
				if maxX-minX >= clickTol || maxY-minY >= clickTol || len(e.draftAnn.Points) >= 2 {
					e.pushUndo()
					e.annotations = append(e.annotations, e.draftAnn)
					if isRedactTool || e.draftAnn.Kind == canvas.ToolSpotlight {
						e.rasterDirty = true
					}
				} else if isRedactTool {
					// One-click toggle: clicking an existing mosaic/blur block removes it;
					// otherwise clicking a recognized OCR word tightly redacts that token.
					if hit := hitRedactionAnnotation(e.annotations, e.draftAnn.Start.X, e.draftAnn.Start.Y); hit >= 0 {
						e.pushUndo()
						e.annotations = append(e.annotations[:hit], e.annotations[hit+1:]...)
						if e.selectedIdx == hit {
							e.selectedIdx = -1
						} else if e.selectedIdx > hit {
							e.selectedIdx--
						}
						e.rasterDirty = true
					} else if (ev.Mods&ui.Alt != 0) && len(e.ocrLines) > 0 {
						if lineW, ok := redact.FindLineAt(e.ocrLines, e.draftAnn.Start.X, e.draftAnn.Start.Y); ok {
							e.nextAnnID++
							if ann, valid := makeWordRedactionAnnotation(lineW, e.baseImg.Bounds(), e.draftAnn.Kind, e.mosaicStyle, int(math.Round(e.blockSize)), e.nextAnnID); valid {
								e.pushUndo()
								e.annotations = append(e.annotations, ann)
								e.rasterDirty = true
							}
						}
					} else if len(e.ocrWords) > 0 {
						if word, ok := redact.FindWordAt(e.ocrWords, e.draftAnn.Start.X, e.draftAnn.Start.Y); ok {
							e.nextAnnID++
							if ann, valid := makeWordRedactionAnnotation(word, e.baseImg.Bounds(), e.draftAnn.Kind, e.mosaicStyle, int(math.Round(e.blockSize)), e.nextAnnID); valid {
								e.pushUndo()
								e.annotations = append(e.annotations, ann)
								e.rasterDirty = true
							}
						}
					}
				}
				return true
			}
		}
		return false
	})

	vp.Draw(func(pt *ui.Painter, r ui.Rect) {
		e.lastViewW, e.lastViewH = r.W, r.H
		if e.fitPending {
			e.fitToViewport(r.W, r.H)
		}

		pt.Clip(r, 0, func() {
			drawStudioCanvasBackdrop(pt, r, tk.dark)
			drawSubtleDotGrid(pt, r, tk.dotColor)

			dw, dh, _, _ := e.docDisplaySize()
			docRect := ui.Rect{
				X: r.X + e.panX,
				Y: r.Y + e.panY,
				W: float32(dw) * e.zoom,
				H: float32(dh) * e.zoom,
			}

			// Multi-layered gallery print elevation shadow (deep ambient + crisp contact)
			if tk.dark {
				pt.Shadow(docRect, 10, 0, 24, 56, 0, ui.RGBA(0, 0, 0, 0.56))
				pt.Shadow(docRect, 10, 0, 4, 14, 0, ui.RGBA(0, 0, 0, 0.36))
			} else {
				pt.Shadow(docRect, 10, 0, 20, 46, 0, ui.RGBA(15, 23, 42, 0.16))
				pt.Shadow(docRect, 10, 0, 4, 12, 0, ui.RGBA(15, 23, 42, 0.08))
			}

			if e.rasterBmp != nil {
				pt.Clip(docRect, 9, func() {
					pt.Image(e.rasterBmp, docRect, ui.FillBox)
				})
				frameStroke := ui.RGBA(15, 23, 42, 0.12)
				if tk.dark {
					frameStroke = ui.RGBA(255, 255, 255, 0.12)
				}
				pt.Stroke(docRect, frameStroke, 9, 1)
			}

			ox, oy := imgOriginOnView()
			ox += r.X
			oy += r.Y

			for i, a := range e.annotations {
				if e.textEditing && i == e.textEditIdx {
					continue
				}
				canvas.DrawAnnotationLive(pt, a, ox, oy, e.zoom, i == e.selectedIdx, false)
			}
			if e.drawing {
				canvas.DrawAnnotationLive(pt, e.draftAnn, ox, oy, e.zoom, false, true)
			}
			if !e.liveOCR.Active && !e.drawing && (e.tool == canvas.ToolPixelate || e.tool == canvas.ToolBlur) && e.hoverValid {
				if hoverRemoveIdx >= 0 && hoverRemoveIdx < len(e.annotations) {
					minX, minY, maxX, maxY := e.annotations[hoverRemoveIdx].Bounds()
					hr := ui.Rect{
						X: ox + minX*e.zoom,
						Y: oy + minY*e.zoom,
						W: (maxX - minX) * e.zoom,
						H: (maxY - minY) * e.zoom,
					}
					drawRedactionRemoveHint(pt, hr)
				} else if hasHoverWord {
					wr := ui.Rect{
						X: ox + float32(hoverWord.Rect.Min.X-3)*e.zoom,
						Y: oy + float32(hoverWord.Rect.Min.Y-2)*e.zoom,
						W: float32(hoverWord.Rect.Dx()+6) * e.zoom,
						H: float32(hoverWord.Rect.Dy()+4) * e.zoom,
					}
					drawWordRedactHint(pt, wr, hoverWordIsLine)
				}
			}

			if e.liveOCR.Active {
				pt.Clip(docRect, 8, func() {
					e.liveOCR.Draw(pt, docRect, ox, oy, e.zoom, e.zoom, c.Preferences().ReduceMotion)
				})
			}

			if !e.liveOCR.Active && e.tool == canvas.ToolMeasure && e.hoverValid && e.liveMeasure.Valid {
				m := e.liveMeasure
				preview := canvas.Annotation{
					Kind:       canvas.ToolMeasure,
					Start:      canvas.PointF{X: float32(m.OriginX), Y: float32(m.OriginY)},
					Color:      e.activeColor(),
					MeasLeft:   m.Left,
					MeasRight:  m.Right,
					MeasTop:    m.Top,
					MeasBottom: m.Bottom,
				}
				canvas.DrawAnnotationLive(pt, preview, ox, oy, e.zoom, false, true)
			}

			if !e.liveOCR.Active && e.tool == canvas.ToolCrop && e.hasCrop {
				bw := float32(e.baseImg.Bounds().Dx())
				bh := float32(e.baseImg.Bounds().Dy())
				x0, x1 := e.cropX0, e.cropX1
				if x0 > x1 {
					x0, x1 = x1, x0
				}
				y0, y1 := e.cropY0, e.cropY1
				if y0 > y1 {
					y0, y1 = y1, y0
				}
				imgR := ui.Rect{X: ox, Y: oy, W: bw * e.zoom, H: bh * e.zoom}
				cr := ui.Rect{X: ox + x0*e.zoom, Y: oy + y0*e.zoom, W: (x1 - x0) * e.zoom, H: (y1 - y0) * e.zoom}
				veil := ui.RGBA(0, 0, 0, 0.48)
				pt.Fill(ui.Rect{X: imgR.X, Y: imgR.Y, W: imgR.W, H: cr.Y - imgR.Y}, veil, 0)
				pt.Fill(ui.Rect{X: imgR.X, Y: cr.Y + cr.H, W: imgR.W, H: imgR.Y + imgR.H - (cr.Y + cr.H)}, veil, 0)
				pt.Fill(ui.Rect{X: imgR.X, Y: cr.Y, W: cr.X - imgR.X, H: cr.H}, veil, 0)
				pt.Fill(ui.Rect{X: cr.X + cr.W, Y: cr.Y, W: imgR.X + imgR.W - (cr.X + cr.W), H: cr.H}, veil, 0)
				pt.Stroke(cr, tk.accent, 0, 2)
			}
		})
	})
}

func (e *EditorState) renderStudioInlineTextEditor(c *ui.Context, tk appleTokens) {
	if e.baseImg == nil {
		return
	}
	viewW, viewH := c.Size()
	bw := float32(e.baseImg.Bounds().Dx())
	bh := float32(e.baseImg.Bounds().Dy())
	_, _, imgOffX, imgOffY := e.docDisplaySize()
	ox := e.panX + float32(imgOffX)*e.zoom
	oy := e.panY + float32(imgOffY)*e.zoom

	dipX := ox + e.textEditImg.X*e.zoom
	dipY := oy + e.textEditImg.Y*e.zoom
	fs := canvas.ClampFontSize(float32(e.fontSize)) * e.zoom
	if fs < 12 {
		fs = 12
	}

	boxW := clamp32(fs*10.5, 210, 420)
	const gripW float32 = 16
	minH := max(float32(34), fs*1.55)
	left := clamp32(dipX-gripW-6, 16, max(16, viewW-boxW-gripW-28))
	top := clamp32(dipY-6, 62, max(62, viewH-minH-128))

	accentCol := e.activeColor()
	txtCol := accentCol
	bgCol := canvas.InlineEditorBackdrop(accentCol)
	if e.filled {
		bgCol = accentCol.Alpha(0.95)
		txtCol = canvas.ContrastInk(accentCol)
	}

	wrap := ui.Row(c.Key("studio-inline-text-wrap")).
		Absolute().Left(left).Top(top).MinWidth(164).MaxWidth(max(240, viewW-left-20)).
		Padding(4, 6, 4, 4).Gap(2).
		Radius(8).Background(bgCol).Border(1.5, tk.accent).
		AlignItems(ui.Center).
		Cursor(ui.CursorMove)

	wrap.HandleInput(func(ev ui.InputEvent) bool {
		switch ev.Kind {
		case ui.InputPointerDown:
			if ev.Button != 0 {
				return false
			}
			e.textEditDragging = true
			e.textEditDragStartX = left + ev.X
			e.textEditDragStartY = top + ev.Y
			e.textEditDragOrigImg = e.textEditImg
			return true
		case ui.InputPointerMove:
			if !e.textEditDragging {
				return false
			}
			curX := left + ev.X
			curY := top + ev.Y
			invZ := 1 / max(float32(0.15), e.zoom)
			dxImg := (curX - e.textEditDragStartX) * invZ
			dyImg := (curY - e.textEditDragStartY) * invZ
			e.textEditImg = canvas.PointF{
				X: clamp32(e.textEditDragOrigImg.X+dxImg, 0, max(0, bw-24)),
				Y: clamp32(e.textEditDragOrigImg.Y+dyImg, 0, max(0, bh-24)),
			}
			return true
		case ui.InputPointerUp:
			if e.textEditDragging {
				e.textEditDragging = false
				e.textEditNeedFocus = true
				return true
			}
		}
		return false
	})

	wrap.Children(func() {
		dotCol := txtCol.Alpha(0.55)
		ui.Box(c.Key("studio-inline-text-grip")).Size(gripW, 24).Shrink(0).PassThrough().Draw(func(pt *ui.Painter, r ui.Rect) {
			cx := r.X + r.W*0.5
			cy := r.Y + r.H*0.5
			for _, dy := range []float32{-5, 0, 5} {
				for _, dx := range []float32{-2.5, 2.5} {
					pt.Fill(ui.Rect{X: cx + dx - 1.2, Y: cy + dy - 1.2, W: 2.4, H: 2.4}, dotCol, 1.2)
				}
			}
		})

		ta := ui.TextArea(c.Key("studio-inline-text"), &e.textEditVal).
			Bind(&e.textEditHandle).
			Width(boxW).MinHeight(minH).
			Padding(2, 6, 2, 4).
			FontSize(fs).FontWeight(700).TextColor(txtCol).
			Background(ui.Transparent).Border(0, ui.Transparent).
			Cursor(ui.CursorText).
			Placeholder("输入文字… (Enter 确认，Shift+Enter 换行)").
			PlaceholderColor(txtCol.Alpha(0.55))

		ta.OnTextKey(func(k ui.TextKey) bool {
			if k.Key == ui.KeyEscape {
				e.cancelTextEdit()
				return true
			}
			if k.Mods&ui.Ctrl != 0 && (k.Key == ui.KeyMinus || k.Key == ui.KeyBracketLeft) {
				e.applyFontSize(canvas.StepFontSize(float32(e.fontSize), -1), false)
				return true
			}
			if k.Mods&ui.Ctrl != 0 && (k.Key == ui.KeyEqual || k.Key == ui.KeyBracketRight) {
				e.applyFontSize(canvas.StepFontSize(float32(e.fontSize), 1), false)
				return true
			}
			if k.Key == ui.KeyEnter && k.Mods&ui.Shift == 0 {
				e.textEditVal = k.Text()
				e.commitTextEdit()
				return true
			}
			return false
		})
	})

	if e.textEditNeedFocus && !e.textEditDragging {
		e.textEditHandle.Focus(c)
		e.textEditNeedFocus = false
	}
}

func drawSubtleDotGrid(pt *ui.Painter, r ui.Rect, col ui.Color) {
	// On GPU, render the entire dot grid in a single shader draw op instead of
	// emitting 1,200-4,600 separate Fill ops into Scene/Differ every frame.
	if pt.Accelerated() {
		vals := dotGridValuesPool.Get().(*shader.Values)
		defer dotGridValuesPool.Put(vals)
		vals.Color(uDotColor, col)
		dotGridShader.Draw(pt, r, shader.Options{Values: vals})
		return
	}
	const step float32 = 24
	for y := r.Y + 12; y < r.Y+r.H; y += step {
		for x := r.X + 12; x < r.X+r.W; x += step {
			pt.Fill(ui.Rect{X: x, Y: y, W: 1.35, H: 1.35}, col, 0.7)
		}
	}
}
