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
)

func (p *overlayPane) renderInlineTextEditor(c *ui.Context, viewW, viewH float32) {
	iw := float32(max(1, p.capture.Image.Bounds().Dx()))
	ih := float32(max(1, p.capture.Image.Bounds().Dy()))
	pxToDipX, pxToDipY := viewW/iw, viewH/ih
	scale := (pxToDipX + pxToDipY) * 0.5

	dipX, dipY := p.textEditPt.X*pxToDipX, p.textEditPt.Y*pxToDipY
	fs := max(float32(8), canvas.ClampFontSizePx(canvas.ClampFontSize(float32(p.fontSize))*p.pxScale())*scale)
	singleLineH := p.inlineTextSingleLineH(fs)
	minWrapW := inlineTextMinWrapWidth(fs)
	wrapH := singleLineH + (inlineTextWrapBorder+inlineTextWrapPadTop+inlineTextWrapPadBot)*2
	maxLeft := max(float32(8), viewW-minWrapW-12)
	maxTop := max(float32(8), viewH-wrapH-12)
	rawLeft := dipX - inlineTextOriginOffX
	rawTop := dipY - inlineTextOriginOffY
	left := clamp32(rawLeft, 8, maxLeft)
	top := clamp32(rawTop, 8, maxTop)
	if p.textEditIdx < 0 && !p.textEditDragging && (abs32(left-rawLeft) > 0.5 || abs32(top-rawTop) > 0.5) {
		px, py := p.dipToPxF(left+inlineTextOriginOffX, top+inlineTextOriginOffY, viewW, viewH)
		p.textEditPt = canvas.PointF{X: px, Y: py}
	}

	p.renderInlineTextEditorWidget(c, inlineTextEditorConfig{
		keyPrefix: "qq-inline-text",
		left:      left,
		top:       top,
		maxWrapW:  max(minWrapW, viewW-left-12),
		fontSize:  fs,
		accent:    glasswork.KindDark.Inks().Accent,
		clampDrag: func(orig canvas.PointF, dxDip, dyDip float32) canvas.PointF {
			dxPx, dyPx := p.dipToPxF(dxDip, dyDip, viewW, viewH)
			selPx := p.selectionPxRect(viewW, viewH)
			minPxX, minPxY := float32(selPx.Min.X), float32(selPx.Min.Y)
			return canvas.PointF{
				X: clamp32(orig.X+dxPx, minPxX, max(minPxX, float32(selPx.Max.X)-24)),
				Y: clamp32(orig.Y+dyPx, minPxY, max(minPxY, float32(selPx.Max.Y)-24)),
			}
		},
	})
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
		Tooltip(FormatHotkeyTooltip("点击切换：圆角 / 圆角+投影 / 直角", p.sessionApp().LocalShortcut(LocalActionWindowStyle)))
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

func (p *overlayPane) hasOverlaySubBar() bool {
	return p.activeTool != canvas.ToolSelect || p.liveOCR.Active || p.selectedAnn() != nil
}

func (p *overlayPane) renderQQGlassToolbar(c *ui.Context, viewW, viewH float32) {
	if p.session.isClosed() || p.capture.Image == nil {
		return
	}
	x0, y0, x1, y1 := p.normSel()
	const mainBarH float32 = 44
	const subBarH float32 = 40

	mainW := p.measuredMainW
	if mainW < 520 {
		mainW = 746
	}
	subW := p.measuredSubW
	if subW < 180 {
		subW = 540
	}

	showSub := p.hasOverlaySubBar()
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

	glasswork.WithTooltipGroup(c, mainBar, "qq-main-bar", func() {
		for _, item := range overlayToolbarTools {
			active := p.activeTool == item.t || (item.t == canvas.ToolArrow && p.activeTool == canvas.ToolLine)
			tip := fmt.Sprintf("%s (%s)", item.t.Name(), item.t.Shortcut())
			if glassToolBtnScoped(c, inks, item.ic, item.t.Name(), tip, active, false, "qq-tool") {
				p.toggleTool(item.t)
			}
		}

		glassSep(c, inks)

		if glassToolBtnDisabled(c, inks, icons.Undo, "撤销", primaryShortcutTip("撤销", "Z"), len(p.undoStack) == 0) {
			p.undo()
		}
		if glassToolBtnDisabled(c, inks, icons.Redo, "重做", "重做 ("+redoShortcutLabel+")", len(p.redoStack) == 0) {
			p.redo()
		}

		glassSep(c, inks)

		appRef := p.sessionApp()
		if p.splicedImg == nil {
			if glassToolBtn(c, inks, icons.LongCapture, "长截图", FormatHotkeyTooltip("滚动长截图", appRef.LocalShortcut(LocalActionLongCapture)), false, false) {
				p.commitLongCapture(viewW, viewH)
				return
			}
		}
		stripCnt := p.session.stripFrameCount()
		stripAcc := appRef.LocalShortcut(LocalActionStripFrame)
		stripTip := FormatHotkeyTooltip("加入多图拼接", stripAcc) + " · 连续框选多处拼成一张图"
		if stripCnt > 0 {
			stripTip = FormatHotkeyTooltip(fmt.Sprintf("继续加入拼图（已选 %d/%d 张）", stripCnt, maxStripFrames), stripAcc)
		}
		if glassToolBtn(c, inks, icons.Strip, "加入拼图", stripTip, stripCnt > 0, false) {
			p.collectStripFrame(viewW, viewH)
			return
		}
		ocrTip := FormatHotkeyTooltip("提取文字", appRef.LocalShortcut(LocalActionOCR))
		if appRef != nil && appRef.OCRAutoCopy() {
			ocrTip += " · 自动复制（按住 " + altModLabel + " 点击留在画面选字）"
		}
		if glassToolBtn(c, inks, icons.OCR, "提取文字", ocrTip, p.liveOCR.Active, false) {
			p.liveOCRSkipAutoCopy = c.Modifiers()&ui.Alt != 0
			p.toggleLiveOCR(viewW, viewH)
			if p.session.isClosed() {
				return
			}
		}
		if glassToolBtn(c, inks, icons.Pin, "贴图", FormatHotkeyTooltip("贴图到桌面", appRef.LocalShortcut(LocalActionPin)), false, false) {
			if stripCnt > 0 {
				p.commitStrip(viewW, viewH, true, stripFinishPin)
			} else {
				p.commitPin(viewW, viewH)
			}
			return
		}
		if glassToolBtn(c, inks, icons.EditStudio, "编辑", FormatHotkeyTooltip("在工作台继续编辑", appRef.LocalShortcut(LocalActionEditStudio)), false, false) {
			if stripCnt > 0 {
				p.commitStrip(viewW, viewH, true, stripFinishStudio)
			} else {
				p.commitEdit(viewW, viewH)
			}
			return
		}
		if glassToolBtn(c, inks, icons.Save, "保存", primaryShortcutTip("保存", "S"), false, false) {
			if stripCnt > 0 {
				p.commitStrip(viewW, viewH, true, stripFinishSave)
			} else {
				p.commitSave(viewW, viewH)
			}
			return
		}
		if p.capture.HDR != nil && p.splicedImg == nil && stripCnt == 0 {
			hdrBtn := ui.Row(c.Key("qq-save-hdr-btn")).
				Height(28).Padding(0, 8, 0, 8).Margin(0, 2, 0, 2).
				Radius(14).AlignItems(ui.Center).Shrink(0).
				Role(ui.RoleButton).Label("保存 HDR 原图").
				Cursor(ui.CursorPointer)
			glasswork.AttachTooltip(c, hdrBtn, "保存无损 16-bit HDR 原图 (BT.2020 PQ PNG · Shift+S)")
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
				return
			}
		}
		if glassToolBtn(c, inks, icons.Close, "取消", "取消 (Esc)", false, true) {
			p.session.closeAll()
			return
		}

		doneText := "完成"
		doneTip := "完成并复制到剪贴板 (" + enterKeyLabel + " / 双击选区)"
		doneGlyph := icons.Check.Idle
		if stripCnt > 0 {
			doneText = fmt.Sprintf("拼合 %d 张", stripCnt+1)
			doneTip = fmt.Sprintf("将已选 %d 张与当前选区拼成一张图并复制 (%s / 双击选区)", stripCnt, enterKeyLabel)
			doneGlyph = icons.Strip.Active
		}
		if glassCTABtn(c, "qq-done-btn", doneText, "完成", doneTip, doneGlyph, 32, 17, 12.5, 14, 11, 5, 4, inks, false) {
			if stripCnt > 0 {
				p.commitStrip(viewW, viewH, true, stripFinishCopy)
			} else {
				p.commitCopy(viewW, viewH)
			}
			return
		}
	})

	if p.session.isClosed() {
		return
	}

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

		glasswork.WithTooltipGroup(c, subBar, "qq-sub-bar", func() {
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
			propTool := p.propertyBarTool(p.activeTool)
			subTheme := subBarTheme{
				inks:           inks,
				scopePrefix:    "qq",
				smartRedactAcc: p.sessionApp().LocalShortcut(LocalActionSmartRedact),
				onSwitchTool: func(next canvas.Tool) {
					if p.activeTool == canvas.ToolArrow || p.activeTool == canvas.ToolLine {
						p.activeTool = next
					}
				},
			}
			switch propTool {
			case canvas.ToolPixelate:
				p.renderMosaicControls(c, subTheme, 92, p.isRedactBusy(), func(_ canvas.MosaicStyle) {
					if p.selectedAnn() == nil {
						p.activeTool = canvas.ToolPixelate
					}
				}, func() {
					p.triggerSmartRedact(viewW, viewH)
				})
			case canvas.ToolSpotlight:
				ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
					ui.Icon(c, icons.Spotlight.Active).Size(14, 14).TextColor(inks.Accent).Shrink(0)
					ui.Text(c, "聚光灯").FontSize(11.5).FontWeight(600).TextColor(inks.Primary).SingleLine().Shrink(0)
				})
				if p.selectedAnn() == nil && glassChip(c, inks, "马赛克", false) {
					p.activeTool = canvas.ToolPixelate
				}
			case canvas.ToolCutout:
				p.renderCutoutControls(c, subTheme)
			case canvas.ToolLoupe:
				p.renderLoupeControls(c, subTheme)
			case canvas.ToolText:
				p.renderTextControls(c, subTheme, 84)
			case canvas.ToolCounter:
				p.renderCounterControls(c, subTheme)
			case canvas.ToolMeasure:
				p.renderColorDots(c, subTheme)
			default:
				p.renderStrokeDots(c, subTheme)
				glassSep(c, inks)
				p.renderColorDots(c, subTheme)
				p.renderShapeOptionChips(c, subTheme, propTool)
			}
			if !p.textEditing && p.selectedAnn() != nil {
				glassSep(c, inks)
				if glassToolBtnSized(c, inks, 26, 14.5, icons.Trash, "删除标注", "删除选中标注 ("+deleteKeyLabel+")", false, true, "") {
					p.deleteAnnotationAt(p.selectedIdx)
				}
			}
		})
	}
}

var overlayToolbarTools = []struct {
	t  canvas.Tool
	ic icons.IconPair
}{
	{canvas.ToolRect, icons.Rect},
	{canvas.ToolEllipse, icons.Ellipse},
	{canvas.ToolArrow, icons.Arrow},
	{canvas.ToolPen, icons.Pen},
	{canvas.ToolHighlighter, icons.Highlighter},
	{canvas.ToolPixelate, icons.Pixelate},
	{canvas.ToolLoupe, icons.Loupe},
	{canvas.ToolText, icons.Text},
	{canvas.ToolCounter, icons.Counter},
	{canvas.ToolCutout, icons.Cutout},
	{canvas.ToolMeasure, icons.Measure},
}

func (p *overlayPane) renderLiveOCRSelectionPill(c *ui.Context, viewW, viewH float32) {
	if p.capture.Image == nil || viewW <= 0 || viewH <= 0 {
		return
	}
	iw := float32(max(1, p.capture.Image.Bounds().Dx()))
	ih := float32(max(1, p.capture.Image.Bounds().Dy()))

	// Compute toolbar rects to avoid overlapping qq-main-bar / qq-sub-bar.
	x0, y0, x1, y1 := p.normSel()
	mainW := p.measuredMainW
	if mainW < 520 {
		mainW = 746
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
	p.liveOCRHost(viewW, viewH).RenderSelectionPill(
		c, "qq-ocr-copy-pill", 0, 0, viewW/iw, viewH/ih, viewW, viewH,
		avoid, surf, inks, p.capture.Image.Bounds(),
	)
}

func (p *overlayPane) drawGlassworkLoupe(pt *ui.Painter, r ui.Rect) {
	card := computeLoupeCardRect(p.mouseX, p.mouseY, r.W, r.H)
	if !p.hasLoupeKnd || math.Abs(float64(card.X-p.lastLoupeAdX)) >= 20 || math.Abs(float64(card.Y-p.lastLoupeAdY)) >= 20 {
		_, p.loupeInks = p.adaptGlassForRect(card, r.W, r.H, &p.loupeKind, &p.hasLoupeKnd)
		p.lastLoupeAdX, p.lastLoupeAdY = card.X, card.Y
	}
	inks := p.loupeInks
	isDark := p.loupeKind == glasswork.KindDark

	px, py := p.dipToPx(p.mouseX, p.mouseY, r.W, r.H)
	iw, ih := p.capture.Image.Bounds().Dx(), p.capture.Image.Bounds().Dy()
	var selPx image.Rectangle
	if p.splicedImg != nil && p.hasSelection {
		selPx = p.selectionPxRect(r.W, r.H)
	}
	cr, cg, cb, _ := p.sampleOverlayColorAt(px, py, r.W, r.H)

	drawPixelLoupeCard(pt, &p.loupe, pixelLoupeDrawSpec{
		card: card,
		px:   px,
		py:   py,
		imgW: iw,
		imgH: ih,
		samplePixel: func(x, y int) (uint8, uint8, uint8, uint8) {
			if p.splicedImg != nil && p.hasSelection && image.Pt(x, y).In(selPx) {
				off := (y-selPx.Min.Y)*p.splicedImg.Stride + (x-selPx.Min.X)*4
				pix := p.splicedImg.Pix[off : off+4]
				return pix[0], pix[1], pix[2], pix[3]
			}
			off := y*p.capture.Image.Stride + x*4
			pix := p.capture.Image.Pix[off : off+4]
			return pix[0], pix[1], pix[2], pix[3]
		},
		cr:            cr,
		cg:            cg,
		cb:            cb,
		colorFmt:      p.currentColorFmt(),
		isDark:        isDark,
		accent:        inks.Accent,
		leftKey:       "C",
		leftLabel:     "复制",
		showShiftHint: !p.hasSelection || p.eyedropperActive,
	})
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
