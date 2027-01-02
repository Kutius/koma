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
	"koma/internal/translate"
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

func (p *overlayPane) openToolbarCustomizer(viewW, viewH float32) {
	p.moreMenuOpen = false
	p.barCtxOpen = false
	app := p.sessionApp()
	if app == nil {
		return
	}
	if len(p.annotations) > 0 || p.splicedImg != nil {
		p.commitEdit(viewW, viewH)
		app.ShowSettingsTab(settingsTabToolbar)
		return
	}
	p.session.closeAll()
	app.ShowSettingsTab(settingsTabToolbar)
}

func (p *overlayPane) overlayActionTooltip(appRef *App, spec overlayToolbarItemSpec, stripCnt int) string {
	switch spec.ID {
	case ToolbarItemLongCapture:
		return FormatHotkeyTooltip("滚动长截图", appRef.LocalShortcut(LocalActionLongCapture))
	case ToolbarItemStrip:
		stripAcc := appRef.LocalShortcut(LocalActionStripFrame)
		if stripCnt > 0 {
			return FormatHotkeyTooltip(fmt.Sprintf("继续加入拼图（已选 %d/%d 张）", stripCnt, maxStripFrames), stripAcc)
		}
		return FormatHotkeyTooltip("加入多图拼接", stripAcc) + " · 连续框选多处拼成一张图"
	case ToolbarItemOCR:
		ocrTip := FormatHotkeyTooltip("提取文字", appRef.LocalShortcut(LocalActionOCR))
		if appRef != nil && appRef.OCRAutoCopy() {
			ocrTip += " · 自动复制（按住 " + altModLabel + " 点击留在画面选字）"
		}
		return ocrTip
	case ToolbarItemTranslate:
		return FormatHotkeyTooltip("截图翻译", appRef.LocalShortcut(LocalActionTranslate))
	case ToolbarItemPin:
		return FormatHotkeyTooltip("贴图到桌面", appRef.LocalShortcut(LocalActionPin))
	case ToolbarItemEditStudio:
		return FormatHotkeyTooltip("在工作台继续编辑", appRef.LocalShortcut(LocalActionEditStudio))
	case ToolbarItemSave:
		return primaryShortcutTip("保存", "S")
	default:
		return spec.MenuLabel
	}
}

func (p *overlayPane) runOverlayToolbarAction(c *ui.Context, id OverlayToolbarItem, viewW, viewH float32, stripCnt int) (closed bool) {
	switch id {
	case ToolbarItemLongCapture:
		if p.splicedImg == nil {
			p.commitLongCapture(viewW, viewH)
			return true
		}
	case ToolbarItemStrip:
		p.collectStripFrame(viewW, viewH)
		return true
	case ToolbarItemOCR:
		p.liveOCRSkipAutoCopy = c.Modifiers()&ui.Alt != 0
		p.toggleLiveOCR(viewW, viewH)
		return p.session.isClosed()
	case ToolbarItemTranslate:
		p.toggleLiveTranslate(viewW, viewH)
		return p.session.isClosed()
	case ToolbarItemPin:
		if stripCnt > 0 {
			p.commitStrip(viewW, viewH, true, stripFinishPin)
		} else {
			p.commitPin(viewW, viewH)
		}
		return true
	case ToolbarItemEditStudio:
		if stripCnt > 0 {
			p.commitStrip(viewW, viewH, true, stripFinishStudio)
		} else {
			p.commitEdit(viewW, viewH)
		}
		return true
	case ToolbarItemSave:
		if stripCnt > 0 {
			p.commitStrip(viewW, viewH, true, stripFinishSave)
		} else {
			p.commitSave(viewW, viewH)
		}
		return true
	}
	return false
}

func (p *overlayPane) renderQQGlassToolbar(c *ui.Context, viewW, viewH float32) {
	if p.session.isClosed() || p.capture.Image == nil {
		return
	}
	x0, y0, x1, y1 := p.normSel()
	const mainBarH float32 = 44
	const subBarH float32 = 40

	appRef := p.sessionApp()
	cfg := appRef.OverlayToolbarConfig()
	stripCnt := p.session.stripFrameCount()
	excludeLong := p.splicedImg != nil

	// Resolve visible annotation tools (pinned + temporary active folded tool).
	pinnedTools := make([]overlayToolbarItemSpec, 0, 12)
	var tempActiveTool *overlayToolbarItemSpec
	activeToolID, hasActiveToolID := overlayToolbarItemByTool[p.activeTool]
	for _, spec := range overlayToolbarItemOrder {
		if spec.Group != toolbarGroupTool {
			continue
		}
		if cfg.IsPinned(spec.ID) {
			pinnedTools = append(pinnedTools, spec)
		} else if p.activeTool != canvas.ToolSelect && hasActiveToolID && spec.ID == activeToolID {
			cp := spec
			tempActiveTool = &cp
		}
	}

	// Resolve visible Undo/Redo (contextual zero-noise hiding when AutoHideUndo is on).
	showUndo := !cfg.AutoHideUndo || len(p.undoStack) > 0
	showRedo := !cfg.AutoHideUndo || len(p.redoStack) > 0
	showHistory := showUndo || showRedo

	// Resolve visible actions (pinned + temporary active Strip/OCR state so state is never blind).
	visibleActions := make([]overlayToolbarItemSpec, 0, 6)
	for _, spec := range overlayToolbarItemOrder {
		if spec.Group != toolbarGroupAction {
			continue
		}
		if excludeLong && spec.ID == ToolbarItemLongCapture {
			continue
		}
		txActive := p.liveOCR.Active && (p.liveOCR.tx.Active || p.liveOCR.tx.PendingAfterOCR)
		tempVisible := (spec.ID == ToolbarItemStrip && stripCnt > 0) ||
			(spec.ID == ToolbarItemOCR && p.liveOCR.Active && !txActive) ||
			(spec.ID == ToolbarItemTranslate && txActive)
		if cfg.IsPinned(spec.ID) || tempVisible {
			visibleActions = append(visibleActions, spec)
		}
	}

	foldedTools, foldedActions := cfg.FoldedItems(excludeLong)
	hasFolded := len(foldedTools) > 0 || len(foldedActions) > 0
	hasHDR := p.capture.HDR != nil && p.splicedImg == nil && stripCnt == 0

	// Compute a deterministic layout signature so measuredMainW resets promptly when
	// items are pinned/unpinned or Undo/Redo dynamically appear.
	var layoutSig uint64
	for i, spec := range overlayToolbarItemOrder {
		if cfg.IsPinned(spec.ID) {
			layoutSig |= 1 << uint(i)
		}
	}
	if tempActiveTool != nil {
		layoutSig |= 1 << 20
		layoutSig ^= uint64(tempActiveTool.Tool+1) << 28
	}
	if showUndo {
		layoutSig |= 1 << 21
	}
	if showRedo {
		layoutSig |= 1 << 22
	}
	if excludeLong {
		layoutSig |= 1 << 23
	}
	if hasHDR {
		layoutSig |= 1 << 24
	}
	if stripCnt > 0 {
		layoutSig |= 1 << 25
	}
	if p.liveOCR.Active && !cfg.IsPinned(ToolbarItemOCR) {
		layoutSig |= 1 << 26
	}
	if p.liveOCR.Active && (p.liveOCR.tx.Active || p.liveOCR.tx.PendingAfterOCR) && !cfg.IsPinned(ToolbarItemTranslate) {
		layoutSig |= 1 << 27
	}

	iconCount := len(pinnedTools) + 1 + len(visibleActions) + 1 // tools + More + actions + Close
	if tempActiveTool != nil {
		iconCount++
	}
	if showUndo {
		iconCount++
	}
	if showRedo {
		iconCount++
	}
	sepCount := 1 // separator before actions/exit
	if showHistory {
		sepCount++
	}
	estMainW := estimateOverlayMainBarWidth(iconCount, sepCount, hasHDR, stripCnt > 0)
	if layoutSig != p.lastMainLayoutSig {
		p.lastMainLayoutSig = layoutSig
		p.measuredMainW = estMainW
		c.Invalidate()
	}

	mainW := p.measuredMainW
	if mainW < 120 {
		mainW = estMainW
	}
	subW := p.measuredSubW
	if subW < 120 {
		subW = 480
	}

	hasSub := p.hasOverlaySubBar()
	barX, barY, subX, subY, placeSubBelow := ComputeToolbarLayout(x0, y0, x1, y1, viewW, viewH, mainW, subW, hasSub)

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
	// Absorb left & right clicks on gaps/padding inside the bar so nothing leaks through to `surface`!
	mainBar.Clicked()
	barRightClicked := mainBar.RightClicked()

	var (
		moreBtnBounds    ui.Rect
		itemRightClicked bool
	)

	openItemCtx := func(id OverlayToolbarItem, r ui.Rect) {
		itemRightClicked = true
		p.moreMenuOpen = false
		p.barCtxOpen = true
		p.barCtxItem = id
		p.barCtxHasItem = true
		if r.W > 0 {
			p.barCtxX = r.X + r.W*0.5
		} else {
			p.barCtxX = barX + mainW*0.5
		}
		p.barCtxY = barY
	}

	glasswork.WithTooltipGroup(c, mainBar, "qq-main-bar", func() {
		renderToolSlot := func(spec overlayToolbarItemSpec) {
			active := p.activeTool == spec.Tool || (spec.Tool == canvas.ToolArrow && p.activeTool == canvas.ToolLine)
			tip := fmt.Sprintf("%s (%s)", spec.Tool.Name(), spec.Tool.Shortcut())
			clicked, rClicked, bounds := glassToolBtnSizedInteract(c.Key("qq-tool-"+string(spec.ID)), inks, 32, 17, spec.Icon, spec.Label, tip, active, false, "qq-tool")
			if clicked {
				p.moreMenuOpen = false
				p.barCtxOpen = false
				p.toggleTool(spec.Tool)
			}
			if rClicked {
				openItemCtx(spec.ID, bounds)
			}
		}

		for _, spec := range pinnedTools {
			renderToolSlot(spec)
		}
		if tempActiveTool != nil {
			renderToolSlot(*tempActiveTool)
		}

		// Unified Overflow & Customize Trigger (···)
		moreTip := "更多工具与操作"
		if !hasFolded {
			moreTip = "自定义工具栏"
		}
		moreClicked, moreRClicked, mBounds := glassToolBtnSizedInteract(c.Key("qq-more"), inks, 32, 17, icons.More, "更多", moreTip, p.moreMenuOpen, false, "")
		moreBtnBounds = mBounds
		if moreClicked {
			p.barCtxOpen = false
			p.moreMenuOpen = !p.moreMenuOpen
			p.moreMenuHasSide = false
		}
		if moreRClicked {
			itemRightClicked = true
			p.moreMenuOpen = false
			p.barCtxOpen = true
			p.barCtxHasItem = false
			if mBounds.W > 0 {
				p.barCtxX = mBounds.X + mBounds.W*0.5
			} else {
				p.barCtxX = barX + mainW*0.5
			}
			p.barCtxY = barY
		}

		if showHistory {
			glassSep(c.Key("qq-sep-hist"), inks)
			if showUndo {
				if glassToolBtnDisabled(c.Key("qq-undo"), inks, icons.Undo, "撤销", primaryShortcutTip("撤销", "Z"), len(p.undoStack) == 0) {
					p.moreMenuOpen = false
					p.barCtxOpen = false
					p.undo()
				}
			}
			if showRedo {
				if glassToolBtnDisabled(c.Key("qq-redo"), inks, icons.Redo, "重做", "重做 ("+redoShortcutLabel+")", len(p.redoStack) == 0) {
					p.moreMenuOpen = false
					p.barCtxOpen = false
					p.redo()
				}
			}
		}

		glassSep(c.Key("qq-sep-act"), inks)

		for _, spec := range visibleActions {
			txActive := p.liveOCR.Active && (p.liveOCR.tx.Active || p.liveOCR.tx.PendingAfterOCR)
			active := (spec.ID == ToolbarItemStrip && stripCnt > 0) ||
				(spec.ID == ToolbarItemOCR && p.liveOCR.Active && !txActive) ||
				(spec.ID == ToolbarItemTranslate && txActive)
			tip := p.overlayActionTooltip(appRef, spec, stripCnt)
			clicked, rClicked, bounds := glassToolBtnSizedInteract(c.Key("qq-act-"+string(spec.ID)), inks, 32, 17, spec.Icon, spec.Label, tip, active, false, "")
			if clicked {
				p.moreMenuOpen = false
				p.barCtxOpen = false
				if p.runOverlayToolbarAction(c, spec.ID, viewW, viewH, stripCnt) {
					return
				}
			}
			if rClicked {
				openItemCtx(spec.ID, bounds)
			}
		}

		if hasHDR {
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
		if glassToolBtn(c.Key("qq-close"), inks, icons.Close, "取消", "取消 (Esc)", false, true) {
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

	if barRightClicked && !itemRightClicked {
		p.moreMenuOpen = false
		p.barCtxOpen = true
		p.barCtxHasItem = false
		p.barCtxX = barX + mainW*0.5
		p.barCtxY = barY
	}

	if p.session.isClosed() {
		return
	}

	// Unified Overflow Popover ("···") — mutually exclusive with secondary property pill
	if p.moreMenuOpen {
		anchorX := barX + mainW*0.5
		if moreBtnBounds.W > 0 {
			anchorX = moreBtnBounds.X + moreBtnBounds.W*0.5
		}
		p.renderOverlayMorePopover(c, appRef, viewW, viewH, anchorX, barY, mainBarH, placeSubBelow, foldedTools, foldedActions, stripCnt)
		if p.session.isClosed() {
			return
		}
	} else {
		p.moreMenuHasSide = false
	}

	// Compact Right-Click Micro-Menu on main bar buttons
	if p.barCtxOpen {
		p.renderOverlayBarContextMenu(c, appRef, cfg, viewW, viewH, mainBarH, placeSubBelow)
		if p.session.isClosed() {
			return
		}
	}

	// Secondary Glasswork Liquid Glass Property Pill (QQ截图二级参数条)
	showSub := hasSub && !p.moreMenuOpen && !p.barCtxOpen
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
		subBar.RightClicked()

		glasswork.WithTooltipGroup(c, subBar, "qq-sub-bar", func() {
			if p.liveOCR.Active {
				renderLiveOCRSubControls(c, p.session.app, &p.liveOCR, inks, liveOCRBarCallbacks{
					KeyPrefix: "qq-ocr",
					Dark:      p.barKind == glasswork.KindDark,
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
					OnEnterOCR: func() {
						p.liveOCRHost(viewW, viewH).EnterOCRMode()
					},
					OnEnterTranslate: func() {
						p.enterLiveTranslate(viewW, viewH, false)
					},
					OnSetDisplayMode: func(mode translate.DisplayMode) {
						p.liveOCRHost(viewW, viewH).SetTranslateDisplayMode(mode)
					},
					OnCycleTarget: func() {
						p.liveOCRHost(viewW, viewH).CycleTranslateTarget()
					},
					OnCopyTranslated: func() {
						p.copyLiveTranslateText(true)
					},
					OnPinTranslated: func() {
						p.pinLiveTranslate(viewW, viewH)
					},
					OnOpenTranslateSettings: func() {
						app := p.session.app
						p.session.closeAll()
						if app != nil {
							app.ShowSettingsTab(settingsTabTranslate)
						}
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

func computeOverlayPopupRect(anchorX, barY, mainBarH, popW, popH, viewW, viewH float32, preferBelow bool) (x, y float32, below bool) {
	const (
		margin float32 = 16
		gap    float32 = 8
	)
	x = clamp32(anchorX-popW*0.5, margin, max(margin, viewW-popW-margin))
	belowY := barY + mainBarH + gap
	aboveY := barY - popH - gap
	fitsBelow := belowY+popH <= viewH-margin
	fitsAbove := aboveY >= margin

	switch {
	case preferBelow && fitsBelow:
		return x, belowY, true
	case !preferBelow && fitsAbove:
		return x, aboveY, false
	case fitsBelow:
		return x, belowY, true
	case fitsAbove:
		return x, aboveY, false
	default:
		spaceBelow := viewH - margin - belowY
		spaceAbove := barY - gap - margin
		if spaceAbove > spaceBelow {
			return x, clamp32(aboveY, margin, max(margin, viewH-popH-margin)), false
		}
		return x, clamp32(belowY, margin, max(margin, viewH-popH-margin)), true
	}
}

const overlayMoreOuterFixedH float32 = 16 + 8 + 5 + 30 // Padding(8)*2 + Column Gap(4)*2 + divider(1+2+2) + customize row(30)

func estimateOverlayMorePopoverHeight(foldedToolsCount, foldedActionsCount int, maxPopH float32) float32 {
	const (
		emptyRowH   float32 = 30
		sectionHdrH float32 = 20
		itemRowH    float32 = 30
		innerDivH   float32 = 9 // Height(1) + Margin(4, 6, 4, 6)
		scrollGap   float32 = 2
	)
	if foldedToolsCount == 0 && foldedActionsCount == 0 {
		return min(overlayMoreOuterFixedH+emptyRowH, maxPopH)
	}
	var contentH float32
	var children int
	if foldedToolsCount > 0 {
		contentH += sectionHdrH + float32(foldedToolsCount)*itemRowH
		children += 1 + foldedToolsCount
	}
	if foldedToolsCount > 0 && foldedActionsCount > 0 {
		contentH += innerDivH
		children++
	}
	if foldedActionsCount > 0 {
		contentH += sectionHdrH + float32(foldedActionsCount)*itemRowH
		children += 1 + foldedActionsCount
	}
	if children > 1 {
		contentH += float32(children-1) * scrollGap
	}
	maxScrollH := max(float32(96), maxPopH-overlayMoreOuterFixedH)
	return min(overlayMoreOuterFixedH+min(contentH, maxScrollH), maxPopH)
}

func computeOverlayPopupRectForSide(anchorX, barY, mainBarH, popW, popH, viewW, viewH float32, placeBelow bool) (x, y float32) {
	const (
		margin float32 = 16
		gap    float32 = 8
	)
	x = clamp32(anchorX-popW*0.5, margin, max(margin, viewW-popW-margin))
	if placeBelow {
		y = barY + mainBarH + gap
	} else {
		y = barY - popH - gap
	}
	y = clamp32(y, margin, max(margin, viewH-popH-margin))
	return x, y
}

func (p *overlayPane) renderOverlayMorePopover(
	c *ui.Context,
	appRef *App,
	viewW, viewH, anchorX, barY, mainBarH float32,
	preferBelow bool,
	foldedTools, foldedActions []overlayToolbarItemSpec,
	stripCnt int,
) {
	const popW float32 = 240
	inks := p.barInks
	popSurf := studioPopoverGlass(p.barKind)

	maxPopH := max(float32(140), viewH-32)
	estH := estimateOverlayMorePopoverHeight(len(foldedTools), len(foldedActions), maxPopH)
	moreSig := uint32(len(foldedTools))<<16 | uint32(len(foldedActions))
	if moreSig != p.measuredMoreSig {
		p.measuredMoreSig = moreSig
		p.measuredMoreH = 0
	}
	popH := estH
	if p.measuredMoreH > 40 && math.Abs(float64(p.measuredMoreH-estH)) < 80 {
		popH = min(p.measuredMoreH, maxPopH)
	}

	var (
		popX, popY  float32
		placedBelow bool
	)
	if p.moreMenuHasSide {
		placedBelow = p.moreMenuPlacedBelow
		popX, popY = computeOverlayPopupRectForSide(anchorX, barY, mainBarH, popW, popH, viewW, viewH, placedBelow)
	} else {
		popX, popY, placedBelow = computeOverlayPopupRect(anchorX, barY, mainBarH, popW, popH, viewW, viewH, preferBelow)
		p.moreMenuPlacedBelow = placedBelow
		p.moreMenuHasSide = true
	}
	enterY := float32(-6)
	if !placedBelow {
		enterY = 6
	}

	pop := ui.Column(c.Key("qq-more-popover")).
		Absolute().Left(popX).Top(popY).Width(popW).
		Padding(8).Gap(4).Radius(16).
		Material(popSurf).
		Transition(glasswork.PanelTransition(0, enterY))
	// Only record settled unscaled bounds (pb.W == popW) so the PanelTransition
	// entrance/exit Scale (< 1.0) never shrinks measuredMoreH and triggers a flip.
	if pb := pop.Bounds(); pb.H > 40 && math.Abs(float64(pb.W-popW)) < 0.5 && math.Abs(float64(pb.H-p.measuredMoreH)) > 1 {
		p.measuredMoreH = pb.H
		c.Invalidate()
	}
	pop.Clicked()
	pop.RightClicked()

	maxScrollH := max(float32(96), maxPopH-overlayMoreOuterFixedH)
	renderSectionTitle := func(title string) {
		ui.Row(c).Height(20).Padding(0, 8, 0, 8).AlignItems(ui.Center).Children(func() {
			ui.Text(c, title).FontSize(10.5).FontWeight(700).LetterSpacing(0.3).
				TextColor(inks.Secondary).SingleLine()
		})
	}

	renderItemRow := func(spec overlayToolbarItemSpec) bool {
		isActive := (spec.Group == toolbarGroupTool && (p.activeTool == spec.Tool || (spec.Tool == canvas.ToolArrow && p.activeTool == canvas.ToolLine))) ||
			(spec.ID == ToolbarItemOCR && p.liveOCR.Active) ||
			(spec.ID == ToolbarItemStrip && stripCnt > 0)
		row := ui.Row(c.Key("qq-more-item-"+string(spec.ID))).
			Height(30).Padding(0, 4, 0, 8).Gap(8).Radius(9).
			AlignItems(ui.Center).
			Role(ui.RoleButton).Label(spec.Label).
			Cursor(ui.CursorPointer)
		hov := row.Hovered()
		fg := inks.Primary
		icCol := inks.Secondary
		if isActive {
			row.Background(inks.AccentFill)
			fg = inks.Accent
			icCol = inks.Accent
		} else if hov {
			row.Background(inks.Hover)
			icCol = inks.Primary
		}
		row.Transition(ui.ElementTransition{Colors: true, Animation: &glasswork.AnimColorFade})

		pinClicked := false
		row.Children(func() {
			ui.Icon(c, spec.Icon.For(isActive || hov || row.Pressed())).Size(15, 15).TextColor(icCol).Shrink(0)
			ui.Text(c, spec.MenuLabel).FontSize(12.5).FontWeight(500).TextColor(fg).Grow(1).SingleLine()
			if sc := spec.ShortcutDisplay(appRef); sc != "" {
				ui.Text(c, sc).FontSize(10.5).FontWeight(600).TextColor(inks.Secondary).SingleLine().Shrink(0)
			}
			pinBtn := ui.Box(c.Key("qq-more-pin-"+string(spec.ID))).
				Size(22, 22).Radius(11).Center().Shrink(0).
				Role(ui.RoleButton).Label("固定 " + spec.Label).
				Cursor(ui.CursorPointer).Tooltip("固定到工具栏")
			pinHov := pinBtn.Hovered()
			pCol := inks.Secondary.Alpha(0.45)
			if hov {
				pCol = inks.Secondary.Alpha(0.85)
			}
			if pinHov {
				pinBtn.Background(inks.AccentFill)
				pCol = inks.Accent
			}
			pinBtn.Transition(ui.ElementTransition{Colors: true, Animation: &glasswork.AnimColorFade})
			glasswork.ApplyLiquidButton(pinBtn, glasswork.CompactButtonOpts())
			pinBtn.Children(func() {
				ui.Icon(c, icons.Pin.For(pinHov || pinBtn.Pressed())).Size(12.5, 12.5).TextColor(pCol)
			})
			if pinBtn.Clicked() {
				pinClicked = true
				if appRef != nil {
					appRef.SetOverlayToolbarItemPinned(spec.ID, true)
				}
				p.setRedactNotice("已将「" + spec.Label + "」固定到工具栏")
				if len(foldedTools)+len(foldedActions) <= 1 {
					p.moreMenuOpen = false
				}
			}
		})
		if row.Clicked() && !pinClicked {
			p.moreMenuOpen = false
			if spec.Group == toolbarGroupTool {
				p.toggleTool(spec.Tool)
				return false
			}
			return p.runOverlayToolbarAction(c, spec.ID, viewW, viewH, stripCnt)
		}
		return false
	}

	pop.Children(func() {
		if len(foldedTools) == 0 && len(foldedActions) == 0 {
			ui.Row(c).Height(30).Padding(0, 8, 0, 8).AlignItems(ui.Center).Children(func() {
				ui.Text(c, "全部功能已显示在工具栏").FontSize(12).TextColor(inks.Secondary).SingleLine()
			})
		} else {
			ui.Scroll(c.Key("qq-more-scroll")).MaxHeight(maxScrollH).Gap(2).Children(func() {
				if len(foldedTools) > 0 {
					renderSectionTitle("标注工具")
					for _, spec := range foldedTools {
						if renderItemRow(spec) {
							return
						}
					}
				}
				if len(foldedTools) > 0 && len(foldedActions) > 0 {
					ui.Box(c).Height(1).Margin(4, 6, 4, 6).Background(inks.Hairline)
				}
				if len(foldedActions) > 0 {
					renderSectionTitle("截图操作")
					for _, spec := range foldedActions {
						if renderItemRow(spec) {
							return
						}
					}
				}
			})
		}

		ui.Box(c).Height(1).Margin(2, 4, 2, 4).Background(inks.Hairline)

		custRow := ui.Row(c.Key("qq-more-customize")).
			Height(30).Padding(0, 8, 0, 8).Gap(8).Radius(9).
			AlignItems(ui.Center).
			Role(ui.RoleButton).Label("自定义工具栏").
			Cursor(ui.CursorPointer).Tooltip("打开设置自定义截屏工具栏")
		cHov := custRow.Hovered()
		cFg := inks.Secondary
		if cHov {
			custRow.Background(inks.Hover)
			cFg = inks.Primary
		}
		custRow.Transition(ui.ElementTransition{Colors: true, Animation: &glasswork.AnimColorFade})
		custRow.Children(func() {
			ui.Icon(c, icons.Settings.For(cHov || custRow.Pressed())).Size(14.5, 14.5).TextColor(cFg).Shrink(0)
			ui.Text(c, "自定义工具栏…").FontSize(12.5).FontWeight(500).TextColor(cFg).Grow(1).SingleLine()
		})
		if custRow.Clicked() {
			p.openToolbarCustomizer(viewW, viewH)
			return
		}
	})
}

func (p *overlayPane) renderOverlayBarContextMenu(
	c *ui.Context,
	appRef *App,
	cfg OverlayToolbarConfig,
	viewW, viewH, mainBarH float32,
	preferBelow bool,
) {
	const menuW float32 = 172
	menuH := float32(46)
	if p.barCtxHasItem {
		menuH = 83
	}
	mx, my, placedBelow := computeOverlayPopupRect(p.barCtxX, p.barCtxY, mainBarH, menuW, menuH, viewW, viewH, preferBelow)
	enterY := float32(-5)
	if !placedBelow {
		enterY = 5
	}
	inks := p.barInks
	menu := ui.Column(c.Key("qq-bar-ctx")).
		Absolute().Left(mx).Top(my).Width(menuW).
		Padding(6).Gap(2).Radius(14).
		Material(studioPopoverGlass(p.barKind)).
		Transition(glasswork.PanelTransition(0, enterY))
	menu.Clicked()
	menu.RightClicked()

	menu.Children(func() {
		if p.barCtxHasItem {
			if spec, ok := overlayToolbarSpecByID[p.barCtxItem]; ok {
				pinned := cfg.IsPinned(spec.ID)
				rowLabel, btnText, ic := "收纳到更多", "收纳到「更多」", icons.More
				if !pinned {
					rowLabel, btnText, ic = "固定到工具栏", "固定到工具栏", icons.Pin
				}
				row := ui.Row(c.Key("qq-bar-ctx-toggle")).
					Height(30).Padding(0, 8, 0, 8).Gap(8).Radius(8).
					AlignItems(ui.Center).
					Role(ui.RoleButton).Label(rowLabel).
					Cursor(ui.CursorPointer)
				hov := row.Hovered()
				fg := inks.Primary
				icCol := inks.Secondary
				if hov {
					row.Background(inks.Hover)
					icCol = inks.Primary
				}
				row.Transition(ui.ElementTransition{Colors: true, Animation: &glasswork.AnimColorFade})
				row.Children(func() {
					ui.Icon(c, ic.For(hov || row.Pressed())).Size(14.5, 14.5).TextColor(icCol).Shrink(0)
					ui.Text(c, btnText).FontSize(12.5).FontWeight(500).TextColor(fg).Grow(1).SingleLine()
				})
				if row.Clicked() {
					p.barCtxOpen = false
					if appRef != nil {
						appRef.SetOverlayToolbarItemPinned(spec.ID, !pinned)
					}
					if pinned {
						p.setRedactNotice("已将「" + spec.Label + "」收纳到「更多」")
					} else {
						p.setRedactNotice("已将「" + spec.Label + "」固定到工具栏")
					}
					return
				}
				ui.Box(c).Height(1).Margin(2, 4, 2, 4).Background(inks.Hairline)
			}
		}

		custRow := ui.Row(c.Key("qq-bar-ctx-customize")).
			Height(30).Padding(0, 8, 0, 8).Gap(8).Radius(8).
			AlignItems(ui.Center).
			Role(ui.RoleButton).Label("自定义工具栏").
			Cursor(ui.CursorPointer)
		hov := custRow.Hovered()
		fg := inks.Primary
		icCol := inks.Secondary
		if hov {
			custRow.Background(inks.Hover)
			icCol = inks.Primary
		}
		custRow.Transition(ui.ElementTransition{Colors: true, Animation: &glasswork.AnimColorFade})
		custRow.Children(func() {
			ui.Icon(c, icons.Settings.For(hov || custRow.Pressed())).Size(14.5, 14.5).TextColor(icCol).Shrink(0)
			ui.Text(c, "自定义工具栏…").FontSize(12.5).FontWeight(500).TextColor(fg).Grow(1).SingleLine()
		})
		if custRow.Clicked() {
			p.openToolbarCustomizer(viewW, viewH)
			return
		}
	})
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
	if mainW < 120 {
		mainW = 524
	}
	subW := p.measuredSubW
	if subW < 120 {
		subW = 480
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

func (p *overlayPane) renderOverlayTranslateLens(c *ui.Context, viewW, viewH float32) {
	if p.capture.Image == nil || viewW <= 0 || viewH <= 0 {
		return
	}
	x0, y0, x1, y1 := p.normSel()
	selDip := ui.Rect{X: x0, Y: y0, W: x1 - x0, H: y1 - y0}

	mainW := p.measuredMainW
	if mainW < 120 {
		mainW = 524
	}
	subW := p.measuredSubW
	if subW < 120 {
		subW = 480
	}
	barX, barY, subX, subY, _ := ComputeToolbarLayout(x0, y0, x1, y1, viewW, viewH, mainW, subW, true)
	avoid := []ui.Rect{
		{X: barX, Y: barY, W: mainW, H: 44},
		{X: subX, Y: subY, W: subW, H: 40},
	}

	if !p.hasBarKind {
		barRect := ui.Rect{X: barX, Y: barY, W: mainW, H: 44}
		p.barSurf, p.barInks = p.adaptGlassForRect(barRect, viewW, viewH, &p.barKind, &p.hasBarKind)
		p.lastBarRect = barRect
	}
	kind := p.barKind

	lensRect, _ := ComputeTranslateLensLayout(
		selDip, viewW, viewH, avoid,
		p.liveOCR.tx.DragOffX, p.liveOCR.tx.DragOffY, p.liveOCR.tx.Collapsed,
	)
	movedFar := math.Abs(float64(lensRect.X-p.lastLensRect.X)) > 32 ||
		math.Abs(float64(lensRect.Y-p.lastLensRect.Y)) > 32 ||
		math.Abs(float64(lensRect.W-p.lastLensRect.W)) > 32 ||
		math.Abs(float64(lensRect.H-p.lastLensRect.H)) > 32
	if !p.hasLensSurf || p.lensKind != kind || movedFar {
		p.lensSurf = p.adaptLensCardForRect(lensRect, viewW, viewH, kind)
		p.lensKind = kind
		p.hasLensSurf = true
		p.lastLensRect = lensRect
	}
	p.liveOCRHost(viewW, viewH).RenderTranslateLens(
		c, "qq-tx", selDip, viewW, viewH, avoid, p.lensSurf, true,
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
