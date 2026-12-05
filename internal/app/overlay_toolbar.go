package app

import (
	"fmt"
	"image"
	"math"

	"github.com/egoist/mygo/ui"

	"koma/internal/canvas"
	"koma/internal/glasswork"
	"koma/internal/icons"
	"koma/internal/ocr"
	"koma/internal/winapi"
)

func (p *overlayPane) renderInlineTextEditor(c *ui.Context, viewW, viewH float32) {
	iw := float32(max(1, p.capture.Image.Bounds().Dx()))
	ih := float32(max(1, p.capture.Image.Bounds().Dy()))
	pxToDipX := viewW / iw
	pxToDipY := viewH / ih
	scale := (pxToDipX + pxToDipY) * 0.5

	dipX := p.textEditPx.X * pxToDipX
	dipY := p.textEditPx.Y * pxToDipY
	fs := canvas.ClampFontSize(float32(p.fontSize)) * scale
	if fs < 12 {
		fs = 12
	}

	boxW := clamp32(fs*10.5, 210, 420)
	const gripW float32 = 16
	minH := max(float32(34), fs*1.55)
	x0, y0, x1, y1 := p.normSel()
	if avail := x1 - x0 - gripW - 24; avail > 140 && boxW > avail {
		boxW = avail
	}
	maxLeft := max(x0, min(viewW-(boxW+gripW+12)-12, x1-96))
	maxTop := max(y0, min(viewH-minH-12, y1-minH))
	left := clamp32(dipX-gripW-6, 8, max(8, maxLeft))
	top := clamp32(dipY-6, 8, max(8, maxTop))

	accentCol := p.activeColor()
	txtCol := accentCol
	bgCol := canvas.InlineEditorBackdrop(accentCol)
	if p.filled {
		bgCol = accentCol.Alpha(0.95)
		txtCol = canvas.ContrastInk(accentCol)
	}

	wrap := ui.Row(c.Key("qq-inline-text-wrap")).
		Absolute().Left(left).Top(top).MinWidth(164).MaxWidth(max(240, x1-left-4)).
		Padding(4, 6, 4, 4).Gap(2).
		Radius(8).Background(bgCol).Border(1.5, glasswork.KindDark.Inks().Accent).
		AlignItems(ui.Center).
		Cursor(ui.CursorMove)

	wrap.HandleInput(func(ev ui.InputEvent) bool {
		switch ev.Kind {
		case ui.InputPointerDown:
			if ev.Button != 0 {
				return false
			}
			p.textEditDragging = true
			p.textEditDragStartX = left + ev.X
			p.textEditDragStartY = top + ev.Y
			p.textEditDragOrigPx = p.textEditPx
			return true
		case ui.InputPointerMove:
			if !p.textEditDragging {
				return false
			}
			curX := left + ev.X
			curY := top + ev.Y
			dxPx, dyPx := p.dipToPxF(curX-p.textEditDragStartX, curY-p.textEditDragStartY, viewW, viewH)
			selPx := p.selectionPxRect(viewW, viewH)
			minPxX, minPxY := float32(selPx.Min.X), float32(selPx.Min.Y)
			maxPxX := max(minPxX, float32(selPx.Max.X)-24)
			maxPxY := max(minPxY, float32(selPx.Max.Y)-24)
			p.textEditPx = canvas.PointF{
				X: clamp32(p.textEditDragOrigPx.X+dxPx, minPxX, maxPxX),
				Y: clamp32(p.textEditDragOrigPx.Y+dyPx, minPxY, maxPxY),
			}
			return true
		case ui.InputPointerUp:
			if p.textEditDragging {
				p.textEditDragging = false
				p.textEditNeedFocus = true
				return true
			}
		}
		return false
	})

	wrap.Children(func() {
		// Subtle 2×3 dot drag handle so users can reposition text even while typing.
		dotCol := txtCol.Alpha(0.55)
		ui.Box(c.Key("qq-inline-text-grip")).Size(gripW, 24).Shrink(0).PassThrough().Draw(func(pt *ui.Painter, r ui.Rect) {
			cx := r.X + r.W*0.5
			cy := r.Y + r.H*0.5
			for _, dy := range []float32{-5, 0, 5} {
				for _, dx := range []float32{-2.5, 2.5} {
					pt.Fill(ui.Rect{X: cx + dx - 1.2, Y: cy + dy - 1.2, W: 2.4, H: 2.4}, dotCol, 1.2)
				}
			}
		})

		ta := ui.TextArea(c.Key("qq-inline-text"), &p.textEditVal).
			Bind(&p.textEditHandle).
			Width(boxW).MinHeight(minH).
			Padding(2, 6, 2, 4).
			FontSize(fs).FontWeight(700).TextColor(txtCol).
			Background(ui.Transparent).Border(0, ui.Transparent).
			Cursor(ui.CursorText).
			Placeholder("输入文字… (Enter 确认，Shift+Enter 换行)").
			PlaceholderColor(txtCol.Alpha(0.55))

		ta.OnTextKey(func(k ui.TextKey) bool {
			if k.Key == ui.KeyEscape {
				p.cancelTextEdit()
				return true
			}
			if k.Mods&ui.Ctrl != 0 && (k.Key == ui.KeyMinus || k.Key == ui.KeyBracketLeft) {
				p.applyFontSize(canvas.StepFontSize(float32(p.fontSize), -1), false)
				return true
			}
			if k.Mods&ui.Ctrl != 0 && (k.Key == ui.KeyEqual || k.Key == ui.KeyBracketRight) {
				p.applyFontSize(canvas.StepFontSize(float32(p.fontSize), 1), false)
				return true
			}
			if k.Key == ui.KeyEnter && k.Mods&ui.Shift == 0 {
				p.textEditVal = k.Text()
				p.commitTextEdit()
				return true
			}
			return false
		})
	})

	if p.textEditNeedFocus && !p.textEditDragging {
		p.textEditHandle.Focus(c)
		p.textEditNeedFocus = false
	}
}

func (p *overlayPane) renderCleanWindowCornerChip(c *ui.Context, viewW, viewH float32) {
	label := "直角"
	fg := ui.RGBA(255, 255, 255, 0.72)
	if p.cleanWindow && p.cleanWindowShadow {
		label = "圆角+投影"
		fg = glasswork.KindDark.Inks().Accent
	} else if p.cleanWindow {
		label = "圆角"
		fg = ui.Hex("#FFFFFF")
	}

	br := p.lastBadgeRect
	chipH := br.H
	if chipH < 24 {
		chipH = 26
	}
	estW := float32(62)
	if p.cleanWindow && p.cleanWindowShadow {
		estW = 88
	}

	var chipX, chipY float32
	if br.W > 10 {
		chipX = br.X + br.W + 6
		chipY = br.Y
		if chipX+estW > viewW-10 {
			chipX = clamp32(br.X, 10, max(10, viewW-estW-10))
			chipY = br.Y + br.H + 6
			if chipY+chipH > viewH-10 {
				chipY = max(10, br.Y-chipH-6)
			}
		}
	} else {
		x0, y0, _, _ := p.normSel()
		chipX = clamp32(x0+98, 10, max(10, viewW-estW-10))
		chipY = y0 - chipH - 10
		if chipY < 10 {
			chipY = y0 + 10
		}
		c.Invalidate()
	}

	chip := ui.Row(c.Key("qq-clean-window-chip")).
		Absolute().Left(chipX).Top(chipY).Height(chipH).
		Padding(0, 10, 0, 10).
		Radius(chipH / 2).
		Material(glasswork.Pill(glasswork.KindDark)).
		AlignItems(ui.Center).
		Role(ui.RoleButton).Label("切换窗口样式").
		Cursor(ui.CursorPointer).
		Tooltip("点击切换：圆角 / 圆角+投影 / 直角 (W)")
	if chip.Hovered() {
		chip.Border(1, glasswork.KindDark.Inks().Accent.Alpha(0.75))
	}
	glasswork.ApplyLiquidButton(chip, glasswork.CompactButtonOpts())
	chip.Children(func() {
		ui.Text(c, label).FontSize(11.5).FontWeight(600).TextColor(fg).SingleLine().Shrink(0)
	})
	if chip.Clicked() {
		p.cycleCleanWindowMode()
	}
}

func (p *overlayPane) renderQQGlassToolbar(c *ui.Context, viewW, viewH float32) {
	x0, y0, x1, y1 := p.normSel()
	const mainBarH float32 = 44
	const subBarH float32 = 40

	mainW := p.measuredMainW
	if mainW < 520 {
		mainW = 706
	}
	subW := p.measuredSubW
	if subW < 180 {
		subW = 540
	}

	showSub := p.activeTool != canvas.ToolSelect || p.liveOCR.Active
	barX, barY, subX, subY, placeSubBelow := ComputeToolbarLayout(x0, y0, x1, y1, viewW, viewH, mainW, subW, showSub)

	// Sample adaptive glass surface once per bar placement so it never flickers between Light/Dark!
	barRect := ui.Rect{X: barX, Y: barY, W: mainW, H: mainBarH}
	movedFar := math.Abs(float64(barRect.X-p.lastBarRect.X)) > 32 || math.Abs(float64(barRect.Y-p.lastBarRect.Y)) > 32
	if !p.hasBarKind || movedFar {
		p.barSurf, p.barInks = p.adaptGlassForRect(barRect, viewW, viewH, &p.barKind, &p.hasBarKind)
		p.lastBarRect = barRect
	}
	barSurf, inks := p.barSurf, p.barInks

	// Main Glasswork Liquid Glass Toolbar Capsule (flicker-free rise+fade entrance)
	mainBar := ui.Row(c.Key("qq-main-bar")).
		Absolute().Left(barX).Top(barY).Height(mainBarH).
		Padding(5, 8, 5, 8).Gap(2).
		Radius(22).
		Material(barSurf).
		AlignItems(ui.Center).
		Transition(glasswork.ToolbarAppearTransition(6))
	if mb := mainBar.Bounds(); mb.W > 100 {
		if math.Abs(float64(mb.W-p.measuredMainW)) > 1 {
			p.measuredMainW = mb.W
			c.Invalidate()
		}
	} else if p.measuredMainW == 0 {
		c.Invalidate()
	}
	// Absorb clicks on gaps inside the bar so clicks never leak through to `surface`!
	mainBar.Clicked()

	mainBar.Children(func() {
		tools := []struct {
			t  canvas.Tool
			ic icons.IconPair
		}{
			{canvas.ToolRect, icons.Rect},
			{canvas.ToolEllipse, icons.Ellipse},
			{canvas.ToolArrow, icons.Arrow},
			{canvas.ToolPen, icons.Pen},
			{canvas.ToolHighlighter, icons.Highlighter},
			{canvas.ToolPixelate, icons.Pixelate},
			{canvas.ToolText, icons.Text},
			{canvas.ToolCounter, icons.Counter},
			{canvas.ToolMeasure, icons.Measure},
		}
		for _, item := range tools {
			active := p.activeTool == item.t
			tip := fmt.Sprintf("%s (%s)", item.t.Name(), item.t.Shortcut())
			if glassToolBtnScoped(c, inks, item.ic, item.t.Name(), tip, active, false, "qq-tool") {
				p.commitTextEdit()
				p.exitLiveOCR()
				if active {
					p.activeTool = canvas.ToolSelect
				} else {
					p.activeTool = item.t
					p.selectedAnnIdx = -1
				}
			}
		}

		glassSep(c, inks)

		if glassToolBtnDisabled(c, inks, icons.Undo, "撤销", "撤销 (Ctrl+Z)", len(p.undoStack) == 0) {
			p.undo()
		}
		if glassToolBtnDisabled(c, inks, icons.Redo, "重做", "重做 (Ctrl+Y)", len(p.redoStack) == 0) {
			p.redo()
		}

		glassSep(c, inks)

		if glassToolBtn(c, inks, icons.LongCapture, "长截图", "滚动长截图 (L)", false, false) {
			p.commitLongCapture(viewW, viewH)
		}
		if glassToolBtn(c, inks, icons.OCR, "提取文字", "提取文字 (Shift+O)", p.liveOCR.Active, false) {
			p.toggleLiveOCR(viewW, viewH)
		}
		if glassToolBtn(c, inks, icons.Pin, "贴图", "贴图到桌面 (Ctrl+T)", false, false) {
			p.commitPin(viewW, viewH)
		}
		if glassToolBtn(c, inks, icons.EditStudio, "编辑", "在工作台继续编辑 (E)", false, false) {
			p.commitEdit(viewW, viewH)
		}
		if glassToolBtn(c, inks, icons.Save, "保存", "保存 (Ctrl+S)", false, false) {
			p.commitSave(viewW, viewH)
		}
		if p.capture.HDR != nil {
			hdrBtn := ui.Row(c.Key("qq-save-hdr-btn")).
				Height(28).Padding(0, 8, 0, 8).Margin(0, 2, 0, 2).
				Radius(14).AlignItems(ui.Center).Shrink(0).
				Role(ui.RoleButton).Label("保存 HDR 原图").
				Cursor(ui.CursorPointer).
				Tooltip("保存无损 16-bit HDR 原图 (BT.2020 PQ PNG · Shift+S)")
			hFg := inks.Accent
			if hdrBtn.Hovered() || hdrBtn.Pressed() {
				hdrBtn.Background(inks.AccentFill).Border(1, inks.AccentBorder)
			} else {
				hdrBtn.Background(inks.AccentFill.Alpha(0.55)).Border(1, inks.AccentBorder.Alpha(0.75))
			}
			hdrBtn.Transition(ui.ElementTransition{Colors: true, Animation: &glasswork.AnimColorFade})
			glasswork.ApplyLiquidButton(hdrBtn, glasswork.CompactButtonOpts())
			hdrBtn.Children(func() {
				ui.Text(c, "HDR").FontSize(11).FontWeight(700).TextColor(hFg).SingleLine().Shrink(0)
			})
			if hdrBtn.Clicked() {
				p.commitSaveHDR(viewW, viewH)
			}
		}
		if glassToolBtn(c, inks, icons.Close, "取消", "取消 (Esc)", false, true) {
			p.session.closeAll()
		}

		// Unified Mint-Jade Primary Commit CTA ("完成"):
		// Always derives from barSurf.Kind.Inks() so overlay matches Home, Studio, Settings & OCR.
		doneBtn := ui.Row(c.Key("qq-done-btn")).
			Height(32).Padding(0, 14, 0, 11).Gap(5).Margin(0, 0, 0, 4).
			Radius(16).AlignItems(ui.Center).
			Role(ui.RoleButton).Label("完成").
			Material(glasswork.Tinted(inks.CTABg)).
			Cursor(ui.CursorPointer).Tooltip("完成并复制到剪贴板 (Enter / 双击选区)")
		glasswork.ApplyLiquidButton(doneBtn, glasswork.PrimaryButtonOpts())
		doneBtn.Children(func() {
			ui.Icon(c, icons.Check.Idle).Size(17, 17).TextColor(inks.CTAFg).Shrink(0)
			ui.Text(c, "完成").FontSize(12.5).FontWeight(600).TextColor(inks.CTAFg).SingleLine().Shrink(0)
		})
		if doneBtn.Clicked() {
			p.commitCopy(viewW, viewH)
		}
	})

	// Secondary Glasswork Liquid Glass Property Pill (QQ截图二级参数条)
	if showSub {
		subEnterY := float32(-6)
		if !placeSubBelow {
			subEnterY = 6
		}
		subBar := ui.Row(c.Key("qq-sub-bar")).
			Absolute().Left(subX).Top(subY).Height(subBarH).
			Padding(4, 14, 4, 14).Gap(10).
			Radius(20).
			Material(barSurf).
			AlignItems(ui.Center).
			Transition(glasswork.MorphBarTransition(subEnterY))
		if sb := subBar.Bounds(); sb.W > 60 {
			if math.Abs(float64(sb.W-p.measuredSubW)) > 1 {
				p.measuredSubW = sb.W
				c.Invalidate()
			}
		} else if p.measuredSubW == 0 {
			c.Invalidate()
		}
		subBar.Clicked()

		subBar.Children(func() {
			if p.liveOCR.Active {
				renderLiveOCRSubControls(c, p.session.app, &p.liveOCR, inks, liveOCRBarCallbacks{
					KeyPrefix: "qq-ocr",
					OnSwitchEngine: func(next ocr.Engine) {
						p.startLiveOCR(viewW, viewH, next, true)
					},
					OnOpenSettings: func() {
						app := p.session.app
						p.session.closeAll()
						if app != nil {
							app.ShowSettings()
						}
					},
					OnCopy: func() {
						p.copyLiveOCRText(true)
					},
					OnOpenTextWindow: func() {
						p.openLiveOCRTextWindow(viewW, viewH)
					},
				})
				return
			}
			switch p.activeTool {
			case canvas.ToolPixelate, canvas.ToolBlur:
				styles := []canvas.MosaicStyle{
					canvas.MosaicCrystal,
					canvas.MosaicBlur,
					canvas.MosaicPixel,
					canvas.MosaicRedact,
				}
				ui.Row(c).Gap(4).AlignItems(ui.Center).Children(func() {
					for _, st := range styles {
						if glassChipScoped(c, inks, st.Name(), p.mosaicStyle == st, "qq-mosaic-style") {
							p.activeTool = canvas.ToolPixelate
							p.mosaicStyle = st
							if p.selectedAnnIdx >= 0 && p.selectedAnnIdx < len(p.annotations) {
								if k := p.annotations[p.selectedAnnIdx].Kind; k == canvas.ToolPixelate || k == canvas.ToolBlur {
									p.annotations[p.selectedAnnIdx].Kind = canvas.ToolPixelate
									p.annotations[p.selectedAnnIdx].MosaicStyle = st
									p.effectDirty = true
								}
							}
						}
					}
				})
				if p.mosaicStyle != canvas.MosaicRedact {
					glassSep(c, inks)
					tip := "马赛克粒度"
					if p.mosaicStyle == canvas.MosaicBlur {
						tip = "模糊强度"
					}
					prevBS := int(math.Round(p.blockSize))
					ui.Slider(c, &p.blockSize, 6, 32).Width(92).Label(tip).Tooltip(tip)
					if curBS := int(math.Round(p.blockSize)); curBS != prevBS {
						p.applyBlockSize(curBS, true)
					}
					ui.Textf(c, "%d px", int(math.Round(p.blockSize))).
						FontSize(11.5).FontWeight(600).TextColor(inks.Primary).SingleLine().Shrink(0).
						ContentTransition(glasswork.ContentNumeric)
				}
				glassSep(c, inks)
				busy := p.isRedactBusy()
				smartLabel := "智能打码"
				if busy {
					smartLabel = "扫描中…"
				}
				smartBtn := ui.Row(c.Key("qq-smart-redact")).
					Height(26).Padding(0, 10, 0, 8).Gap(5).Radius(13).
					AlignItems(ui.Center).Shrink(0).
					Role(ui.RoleButton).Label("智能打码").
					Cursor(ui.CursorPointer).Tooltip("离线识别并打码敏感信息 (Shift+X)")
				fg := inks.Accent
				if busy {
					smartBtn.Background(inks.AccentFill).Border(1, inks.AccentBorder).Opacity(0.75)
				} else if smartBtn.Hovered() {
					smartBtn.Background(inks.AccentFill).Border(1, inks.AccentBorder)
				} else {
					smartBtn.Background(inks.Hover).Border(1, inks.Hairline)
					fg = inks.Primary
				}
				smartBtn.Transition(ui.ElementTransition{Colors: true, Animation: &glasswork.AnimColorFade})
				glasswork.ApplyLiquidButton(smartBtn, glasswork.CompactButtonOpts())
				smartBtn.Children(func() {
					ui.Icon(c, icons.SmartRedact.For(busy || smartBtn.Hovered() || smartBtn.Pressed())).
						Size(14.5, 14.5).TextColor(fg).Shrink(0).ContentTransition(glasswork.ContentIcon)
					ui.Text(c, smartLabel).FontSize(11.5).FontWeight(600).TextColor(fg).SingleLine().Shrink(0)
				})
				if smartBtn.Clicked() && !busy {
					p.triggerSmartRedact(viewW, viewH)
				}

			case canvas.ToolText:
				if glassStepBtn(c, inks, "−", "减小字号", "减小字号 ([)") {
					p.applyFontSize(canvas.StepFontSize(float32(p.fontSize), -1), false)
					if p.textEditing {
						p.textEditNeedFocus = true
					}
				}
				prevFS := int(math.Round(p.fontSize))
				ui.Slider(c, &p.fontSize, float64(canvas.MinFontSize), float64(canvas.MaxFontSize)).
					Width(84).Label("字号").Tooltip("调整字号 (12–72 px，快捷键 [ / ])")
				if curFS := int(math.Round(p.fontSize)); curFS != prevFS {
					p.applyFontSize(float32(curFS), true)
				}
				if glassStepBtn(c, inks, "+", "增大字号", "增大字号 (])") {
					p.applyFontSize(canvas.StepFontSize(float32(p.fontSize), 1), false)
					if p.textEditing {
						p.textEditNeedFocus = true
					}
				}
				ui.Textf(c, "%d px", int(math.Round(p.fontSize))).
					FontSize(11.5).FontWeight(600).TextColor(inks.Primary).SingleLine().Shrink(0).
					ContentTransition(glasswork.ContentNumeric)
				glassSep(c, inks)
				if glassChip(c, inks, "底色", p.filled) {
					p.filled = !p.filled
					if !p.textEditing && p.selectedAnnIdx >= 0 && p.selectedAnnIdx < len(p.annotations) && p.annotations[p.selectedAnnIdx].Kind == canvas.ToolText {
						p.pushUndo()
						p.annotations[p.selectedAnnIdx].Filled = p.filled
					}
					if p.textEditing {
						p.textEditNeedFocus = true
					}
				}
				glassSep(c, inks)
				p.renderOverlayColorDots(c, inks)

			case canvas.ToolCounter:
				ui.Row(c).Gap(4).AlignItems(ui.Center).Children(func() {
					for _, st := range canvas.CounterSizeSteps {
						active := math.Abs(float64(p.counterSize-st.Radius)) < 1.5
						if glassChipScoped(c, inks, st.Label, active, "qq-counter-size") {
							p.applyCounterSize(st.Radius)
						}
					}
				})
				glassSep(c, inks)
				ui.Textf(c, "#%d", p.nextCounter).
					FontSize(12).FontWeight(700).TextColor(inks.Primary).SingleLine().Shrink(0).
					ContentTransition(glasswork.ContentNumeric)
				if glassChip(c, inks, "重置", false) {
					p.nextCounter = 1
				}
				glassSep(c, inks)
				p.renderOverlayColorDots(c, inks)

			case canvas.ToolMeasure:
				p.renderOverlayColorDots(c, inks)

			default:
				ui.Row(c).Gap(4).AlignItems(ui.Center).Children(func() {
					for _, s := range canvas.StrokeWidthSteps {
						active := math.Abs(float64(p.strokeWidth-s.Width)) < 0.3
						btn := ui.Box(c).Size(24, 24).Radius(12).Center().
							Role(ui.RoleButton).Label(s.Label).
							Cursor(ui.CursorPointer).Tooltip(fmt.Sprintf("%s (%.0fpx · [ / ])", s.Label, s.Width))
						if !active && btn.Hovered() {
							btn.Background(inks.Hover)
						}
						btn.Transition(ui.ElementTransition{Colors: true, Animation: &glasswork.AnimColorFade})
						glasswork.ApplyLiquidButton(btn, glasswork.CompactButtonOpts())
						btn.Children(func() {
							if active {
								glasswork.SlidingAccentLens(c, "qq-stroke", 12, inks.AccentFill, inks.AccentBorder)
							}
							dotCol := inks.Secondary
							if active {
								dotCol = inks.Accent
							}
							ui.Box(c).Size(s.Dot, s.Dot).Radius(s.Dot / 2).Background(dotCol)
						})
						if btn.Clicked() {
							p.applyStrokeWidth(s.Width)
						}
					}
				})
				glassSep(c, inks)
				p.renderOverlayColorDots(c, inks)
				if p.activeTool == canvas.ToolRect || p.activeTool == canvas.ToolEllipse {
					glassSep(c, inks)
					if glassChip(c, inks, "填充", p.filled) {
						p.filled = !p.filled
						if p.selectedAnnIdx >= 0 && p.selectedAnnIdx < len(p.annotations) {
							if k := p.annotations[p.selectedAnnIdx].Kind; k == canvas.ToolRect || k == canvas.ToolEllipse {
								p.pushUndo()
								p.annotations[p.selectedAnnIdx].Filled = p.filled
							}
						}
					}
					if p.activeTool == canvas.ToolRect {
						if glassChip(c, inks, "圆角", p.rounded) {
							p.rounded = !p.rounded
							if p.selectedAnnIdx >= 0 && p.selectedAnnIdx < len(p.annotations) && p.annotations[p.selectedAnnIdx].Kind == canvas.ToolRect {
								p.pushUndo()
								p.annotations[p.selectedAnnIdx].Rounded = p.rounded
							}
						}
					}
				}
			}
		})
	}
}

func (p *overlayPane) renderLiveOCRSelectionPill(c *ui.Context, viewW, viewH float32) {
	if p.capture.Image == nil || viewW <= 0 || viewH <= 0 {
		return
	}
	selPx, ok := p.liveOCR.SelectionBoundsPx()
	if !ok {
		return
	}
	iw := float32(max(1, p.capture.Image.Bounds().Dx()))
	ih := float32(max(1, p.capture.Image.Bounds().Dy()))
	pxToDipX := viewW / iw
	pxToDipY := viewH / ih
	selDip := ui.Rect{
		X: float32(selPx.Min.X) * pxToDipX,
		Y: float32(selPx.Min.Y) * pxToDipY,
		W: float32(selPx.Dx()) * pxToDipX,
		H: float32(selPx.Dy()) * pxToDipY,
	}

	// Compute toolbar rects to avoid overlapping qq-main-bar / qq-sub-bar.
	x0, y0, x1, y1 := p.normSel()
	mainW := p.measuredMainW
	if mainW < 520 {
		mainW = 706
	}
	subW := p.measuredSubW
	if subW < 180 {
		subW = 540
	}
	barX, barY, subX, subY, _ := ComputeToolbarLayout(x0, y0, x1, y1, viewW, viewH, mainW, subW, true)
	avoid := []ui.Rect{
		{X: barX, Y: barY, W: mainW, H: 44},
		{X: subX, Y: subY, W: subW, H: 40},
	}

	surf, inks := p.barSurf, p.barInks
	if !p.hasBarKind {
		surf, inks = glasswork.Dark(), glasswork.KindDark.Inks()
	}
	renderLiveOCRQuickCopyPill(
		c,
		"qq-ocr-copy-pill",
		selDip,
		viewW, viewH,
		avoid,
		surf, inks,
		p.liveOCR.SelectedText(),
		func() { p.copyLiveOCRText(true) },
		func() { p.liveOCR.ClearSelection() },
	)
}

func (p *overlayPane) renderOverlayColorDots(c *ui.Context, inks glasswork.InkColors) {
	ui.Row(c).Gap(5).AlignItems(ui.Center).Children(func() {
		for i, sw := range canvas.DefaultPalette {
			active := p.colorIdx == i
			ring := ui.Box(c).Size(22, 22).Radius(11).Center().
				Role(ui.RoleButton).Label(sw.Name).
				Cursor(ui.CursorPointer).Tooltip(sw.Name)
			glasswork.ApplyLiquidButton(ring, glasswork.CompactButtonOpts())
			ring.Children(func() {
				if active {
					glasswork.SlidingRingLens(c, "qq-color", 11, inks.Accent)
				}
				ui.Box(c).Size(14, 14).Radius(7).Background(sw.Color).Border(1, canvas.PillBorderColor(sw.Color))
			})
			if ring.Clicked() {
				p.colorIdx = i
				if p.textEditing {
					p.textEditNeedFocus = true
				} else if p.selectedAnnIdx >= 0 && p.selectedAnnIdx < len(p.annotations) {
					p.pushUndo()
					p.annotations[p.selectedAnnIdx].Color = sw.Color
				}
			}
		}
	})
}

func glassStepBtn(c *ui.Context, inks glasswork.InkColors, glyph, label, tip string) bool {
	btn := ui.Box(c).Size(22, 22).Radius(11).Center().Shrink(0).
		Role(ui.RoleButton).Label(label).
		Cursor(ui.CursorPointer).Tooltip(tip)
	fg := inks.Primary
	if btn.Hovered() {
		btn.Background(inks.Hover)
		fg = inks.Accent
	}
	btn.Transition(ui.ElementTransition{Colors: true, Animation: &glasswork.AnimColorFade})
	glasswork.ApplyLiquidButton(btn, glasswork.CompactButtonOpts())
	btn.Children(func() {
		ui.Text(c, glyph).FontSize(13).FontWeight(700).TextColor(fg).SingleLine()
	})
	return btn.Clicked()
}

func (p *overlayPane) drawGlassworkLoupe(pt *ui.Painter, r ui.Rect) {
	const (
		gridCells = 13
		cellSize  = 11
		gridDim   = gridCells * cellSize // 143 DIPs
		pad       = 6                    // Tight Linear-style frame padding
		row1H     = 26                   // Color swatch + value readout
		row2H     = 23                   // Restrained Linear keycap strip
		cardW     = gridDim + pad*2      // 155 DIPs
		cardH     = pad + gridDim + row1H + 1 + row2H
		cardR     = 10
		gridR     = 6
	)

	lx := p.mouseX + 24
	ly := p.mouseY + 24
	if lx+cardW > r.W-12 {
		lx = p.mouseX - cardW - 24
	}
	if ly+cardH > r.H-12 {
		ly = p.mouseY - cardH - 24
	}
	lx = clamp32(lx, 12, r.W-cardW-12)
	ly = clamp32(ly, 12, r.H-cardH-12)

	card := ui.Rect{X: lx, Y: ly, W: cardW, H: cardH}
	if !p.hasLoupeKnd || math.Abs(float64(lx-p.lastLoupeAdX)) >= 20 || math.Abs(float64(ly-p.lastLoupeAdY)) >= 20 {
		p.loupeSurf, p.loupeInks = p.adaptGlassForRect(card, r.W, r.H, &p.loupeKind, &p.hasLoupeKnd)
		p.loupeSurf = glasswork.Pill(p.loupeKind)
		p.lastLoupeAdX, p.lastLoupeAdY = lx, ly
	}
	inks := p.loupeInks
	isDark := p.loupeKind == glasswork.KindDark

	// Linear-inspired precision surface: crisp 1px structural hairline, disciplined
	// geometry, zero bubbly glow or coordinate/format clutter.
	var (
		bgCol       ui.Color
		footerBg    ui.Color
		borderCol   ui.Color
		dividerCol  ui.Color
		kbdBg       ui.Color
		kbdBorder   ui.Color
		kbdText     ui.Color
		hintText    ui.Color
		primaryText ui.Color
	)
	if isDark {
		pt.Shadow(card, cardR, 0, 12, 28, 0, ui.RGBA(0, 0, 0, 0.48))
		pt.Shadow(card, cardR, 0, 2, 6, 0, ui.RGBA(0, 0, 0, 0.30))
		bgCol = ui.RGBA(20, 21, 24, 0.95)
		footerBg = ui.RGBA(255, 255, 255, 0.028)
		borderCol = ui.RGBA(255, 255, 255, 0.115)
		dividerCol = ui.RGBA(255, 255, 255, 0.08)
		kbdBg = ui.RGBA(255, 255, 255, 0.065)
		kbdBorder = ui.RGBA(255, 255, 255, 0.14)
		kbdText = ui.RGBA(238, 239, 242, 0.90)
		hintText = ui.RGBA(168, 171, 178, 0.78)
		primaryText = ui.RGBA(244, 245, 247, 0.96)
	} else {
		pt.Shadow(card, cardR, 0, 10, 24, 0, ui.RGBA(15, 18, 26, 0.12))
		pt.Shadow(card, cardR, 0, 2, 6, 0, ui.RGBA(15, 18, 26, 0.06))
		bgCol = ui.RGBA(252, 252, 253, 0.97)
		footerBg = ui.RGBA(15, 18, 26, 0.026)
		borderCol = ui.RGBA(15, 18, 26, 0.105)
		dividerCol = ui.RGBA(15, 18, 26, 0.075)
		kbdBg = ui.RGBA(255, 255, 255, 0.92)
		kbdBorder = ui.RGBA(15, 18, 26, 0.14)
		kbdText = ui.RGBA(28, 30, 34, 0.88)
		hintText = ui.RGBA(96, 100, 110, 0.85)
		primaryText = ui.RGBA(20, 21, 24, 0.95)
	}

	dividerY := ly + pad + gridDim + row1H
	pt.Clip(card, cardR, func() {
		pt.Fill(card, bgCol, cardR)
		pt.Fill(ui.Rect{X: lx, Y: dividerY, W: cardW, H: cardH - (dividerY - ly)}, footerBg, 0)
		pt.Line(lx, dividerY+0.5, lx+cardW, dividerY+0.5, 1, dividerCol)
	})
	pt.Stroke(card, borderCol, cardR, 1)

	px, py := p.dipToPx(p.mouseX, p.mouseY, r.W, r.H)
	iw, ih := p.capture.Image.Bounds().Dx(), p.capture.Image.Bounds().Dy()

	half := gridCells / 2
	sx := winapi.ClampInt(px-half, 0, max(0, iw-gridCells))
	sy := winapi.ClampInt(py-half, 0, max(0, ih-gridCells))
	dstGrid := ui.Rect{X: lx + pad, Y: ly + pad, W: gridDim, H: gridDim}

	if p.loupeRGBA == nil {
		p.loupeRGBA = image.NewRGBA(image.Rect(0, 0, gridCells, gridCells))
	}
	if p.loupeBmp == nil || sx != p.lastLoupeSX || sy != p.lastLoupeSY {
		srcImg := p.capture.Image
		for row := 0; row < gridCells; row++ {
			srcY := winapi.ClampInt(sy+row, 0, ih-1)
			dOff := row * p.loupeRGBA.Stride
			for col := 0; col < gridCells; col++ {
				srcX := winapi.ClampInt(sx+col, 0, iw-1)
				sOff := srcY*srcImg.Stride + srcX*4
				copy(p.loupeRGBA.Pix[dOff+col*4:dOff+col*4+4], srcImg.Pix[sOff:sOff+4])
			}
		}
		if p.loupeBmp == nil {
			p.loupeBmp = ui.NewBitmap(p.loupeRGBA).Pixelated()
		} else {
			p.loupeBmp.Update(p.loupeRGBA)
		}
		p.lastLoupeSX, p.lastLoupeSY = sx, sy
	}

	pt.Clip(dstGrid, gridR, func() {
		pt.Image(p.loupeBmp, dstGrid, ui.FillBox)
		gridLine := ui.RGBA(255, 255, 255, 0.12)
		for i := 1; i < gridCells; i++ {
			off := float32(i * cellSize)
			pt.Line(dstGrid.X+off, dstGrid.Y, dstGrid.X+off, dstGrid.Y+gridDim, 0.75, gridLine)
			pt.Line(dstGrid.X, dstGrid.Y+off, dstGrid.X+gridDim, dstGrid.Y+off, 0.75, gridLine)
		}
		cxCell := px - sx
		cyCell := py - sy
		// Quiet neutral optical axis guides leading to the exact sampled pixel
		axisTint := ui.RGBA(255, 255, 255, 0.10)
		pt.Fill(ui.Rect{X: dstGrid.X + float32(cxCell*cellSize), Y: dstGrid.Y, W: cellSize, H: gridDim}, axisTint, 0)
		pt.Fill(ui.Rect{X: dstGrid.X, Y: dstGrid.Y + float32(cyCell*cellSize), W: gridDim, H: cellSize}, axisTint, 0)

		cellR := ui.Rect{
			X: dstGrid.X + float32(cxCell*cellSize),
			Y: dstGrid.Y + float32(cyCell*cellSize),
			W: cellSize,
			H: cellSize,
		}
		pt.Stroke(ui.Rect{X: cellR.X - 1, Y: cellR.Y - 1, W: cellR.W + 2, H: cellR.H + 2}, ui.RGBA(255, 255, 255, 0.92), 2, 1.1)
		pt.Stroke(cellR, inks.Accent, 1.5, 1.6)
	})
	pt.Stroke(dstGrid, borderCol, gridR, 1)

	cr, cg, cb, _ := winapi.ColorAt(p.capture.Image, px, py)
	colStr := FormatPickedColor(cr, cg, cb, p.colorFmt)

	// Row 1: Rounded-square swatch + pure color value (zero coordinates, zero format label)
	colSize := float32(11.5)
	if len(colStr) > 14 {
		colSize = 9.2
	} else if len(colStr) > 9 {
		colSize = 10.0
	}
	colSpan := ui.Span{Text: colStr, Size: colSize, Weight: 600, Color: primaryText}
	_, colTH := pt.MeasureText(0, colSpan)
	row1MidY := dstGrid.Y + gridDim + row1H*0.5
	swatchR := ui.Rect{X: lx + 9, Y: row1MidY - 5, W: 10, H: 10}
	pt.Fill(swatchR, ui.RGB(cr, cg, cb), 3)
	pt.Stroke(swatchR, borderCol, 3, 1)
	pt.RichText(lx+25, row1MidY-colTH*0.5-0.5, 0, colSpan)

	// Row 2: Restrained Linear micro keycap strip — [C] 复制  (left)  [Shift] 切换 (right)
	row2MidY := dividerY + 1 + row2H*0.5
	drawMicroKbd := func(x float32, keyLabel string) float32 {
		ks := ui.Span{Text: keyLabel, Size: 8.8, Weight: 600, Color: kbdText}
		kw, kh := pt.MeasureText(0, ks)
		boxW := max(14, kw+7)
		boxH := float32(14)
		kr := ui.Rect{X: x, Y: row2MidY - boxH*0.5, W: boxW, H: boxH}
		pt.Fill(kr, kbdBg, 3.5)
		pt.Stroke(kr, kbdBorder, 3.5, 1)
		pt.RichText(x+(boxW-kw)*0.5, row2MidY-kh*0.5-0.4, 0, ks)
		return boxW
	}

	cW := drawMicroKbd(lx+9, "C")
	copySpan := ui.Span{Text: "复制", Size: 9.2, Weight: 500, Color: hintText}
	_, copyH := pt.MeasureText(0, copySpan)
	pt.RichText(lx+9+cW+4.5, row2MidY-copyH*0.5-0.4, 0, copySpan)

	if !p.hasSelection {
		switchSpan := ui.Span{Text: "切换", Size: 9.2, Weight: 500, Color: hintText}
		swW, swH := pt.MeasureText(0, switchSpan)
		shiftSpan := ui.Span{Text: "Shift", Size: 8.8, Weight: 600, Color: kbdText}
		shTextW, _ := pt.MeasureText(0, shiftSpan)
		shBoxW := max(26, shTextW+7)
		rightStartX := lx + cardW - 9 - swW - 4.5 - shBoxW
		drawMicroKbd(rightStartX, "Shift")
		pt.RichText(rightStartX+shBoxW+4.5, row2MidY-swH*0.5-0.4, 0, switchSpan)
	}
}

func glassToolBtn(c *ui.Context, inks glasswork.InkColors, ic icons.IconPair, label, tip string, active, danger bool) bool {
	return glassToolBtnScoped(c, inks, ic, label, tip, active, danger, "")
}

func glassToolBtnScoped(c *ui.Context, inks glasswork.InkColors, ic icons.IconPair, label, tip string, active, danger bool, lensScope string) bool {
	btn := ui.Box(c).Size(32, 32).Center().Radius(16).
		Role(ui.RoleButton).Label(label).
		Cursor(ui.CursorPointer).Tooltip(tip)
	iconCol := inks.Primary
	if active {
		if lensScope == "" {
			btn.Background(inks.AccentFill).Border(1, inks.AccentBorder)
		}
		iconCol = inks.Accent
	} else if btn.Hovered() {
		if danger {
			btn.Background(inks.DangerFill)
			iconCol = inks.Danger
		} else {
			btn.Background(inks.Hover)
		}
	}
	btn.Transition(ui.ElementTransition{Colors: true, Animation: &glasswork.AnimColorFade})
	glasswork.ApplyLiquidButton(btn, glasswork.CompactButtonOpts())
	glyph := ic.For(active || btn.Pressed() || (danger && btn.Hovered()))
	btn.Children(func() {
		if active && lensScope != "" {
			glasswork.SlidingAccentLens(c, lensScope, 16, inks.AccentFill, inks.AccentBorder)
		}
		ui.Icon(c, glyph).Size(17, 17).TextColor(iconCol).ContentTransition(glasswork.ContentIcon)
	})
	return btn.Clicked()
}

func glassToolBtnDisabled(c *ui.Context, inks glasswork.InkColors, ic icons.IconPair, label, tip string, disabled bool) bool {
	if disabled {
		ui.Box(c).Size(30, 30).Center().Radius(15).Opacity(0.32).Tooltip(tip).Children(func() {
			ui.Icon(c, ic.Idle).Size(16.5, 16.5).TextColor(inks.Primary)
		})
		return false
	}
	return glassToolBtn(c, inks, ic, label, tip, false, false)
}

func glassChip(c *ui.Context, inks glasswork.InkColors, label string, active bool) bool {
	return glassChipScoped(c, inks, label, active, "")
}

func glassChipScoped(c *ui.Context, inks glasswork.InkColors, label string, active bool, lensScope string) bool {
	btn := ui.Row(c).Height(24).Padding(0, 9, 0, 9).Radius(12).AlignItems(ui.Center).Shrink(0).
		Role(ui.RoleButton).Label(label).Cursor(ui.CursorPointer)
	fg := inks.Primary
	if active {
		if lensScope == "" {
			btn.Background(inks.AccentFill).Border(1, inks.AccentBorder)
		}
		fg = inks.Accent
	} else if btn.Hovered() {
		btn.Background(inks.Active)
	} else {
		btn.Background(inks.Hover)
	}
	btn.Transition(ui.ElementTransition{Colors: true, Animation: &glasswork.AnimColorFade})
	glasswork.ApplyLiquidButton(btn, glasswork.CompactButtonOpts())
	btn.Children(func() {
		if active && lensScope != "" {
			glasswork.SlidingAccentLens(c, lensScope, 12, inks.AccentFill, inks.AccentBorder)
		}
		ui.Text(c, label).FontSize(11.5).FontWeight(600).TextColor(fg).SingleLine()
	})
	return btn.Clicked()
}

func glassSep(c *ui.Context, inks glasswork.InkColors) {
	ui.Box(c).Size(1, 18).Background(inks.Hairline).Margin(0, 4, 0, 4)
}

func clamp32(v, lo, hi float32) float32 {
	if hi < lo {
		return lo
	}
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}
