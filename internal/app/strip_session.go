package app

import (
	"fmt"
	"image"
	"math"
	"strings"

	"github.com/egoist/mygo/ui"

	"koma/internal/canvas"
	"koma/internal/glasswork"
	"koma/internal/icons"
)

const maxStripFrames = 6

type stripFinishTarget int

const (
	stripFinishCopy stripFinishTarget = iota
	stripFinishStudio
	stripFinishPin
	stripFinishSave
)

// overlayStripFrame stores one collected frame inside a live capture overlay
// Koma Strip multi-frame session.
type overlayStripFrame struct {
	img     *image.RGBA
	thumb   *ui.Bitmap
	caption string
	meta    HistoryMeta
}

func (s *overlaySession) stripFrameCount() int {
	if s == nil {
		return 0
	}
	s.stripMu.Lock()
	n := len(s.stripFrames)
	s.stripMu.Unlock()
	return n
}

func (s *overlaySession) stripLayout() canvas.StripLayout {
	if s == nil {
		return canvas.StripLayoutAuto
	}
	s.stripMu.Lock()
	l := s.stripLay
	s.stripMu.Unlock()
	if l == "" {
		return canvas.StripLayoutAuto
	}
	return l
}

func (s *overlaySession) cycleStripLayout() canvas.StripLayout {
	if s == nil {
		return canvas.StripLayoutAuto
	}
	s.stripMu.Lock()
	cur := s.stripLay
	if cur == "" {
		cur = canvas.StripLayoutAuto
	}
	next := canvas.StripLayoutOrder[0]
	for i, l := range canvas.StripLayoutOrder {
		if l == cur {
			next = canvas.StripLayoutOrder[(i+1)%len(canvas.StripLayoutOrder)]
			break
		}
	}
	s.stripLay = next
	s.stripMu.Unlock()
	s.invalidateAllPanes()
	return next
}

func (s *overlaySession) addStripFrame(img *image.RGBA, meta HistoryMeta) (int, bool) {
	return s.addStripFrameOpts(img, meta, false)
}

func (s *overlaySession) addStripFrameOpts(img *image.RGBA, meta HistoryMeta, allowFinalOverflow bool) (int, bool) {
	if s == nil || img == nil {
		return 0, false
	}
	thumbRGBA := canvas.MakeThumbnail(img, 96, 64)
	var thumbBmp *ui.Bitmap
	if thumbRGBA != nil {
		thumbBmp = ui.NewBitmap(thumbRGBA)
	}
	caption := strings.TrimSpace(friendlyAppName(meta.SourceApp))
	if caption == "" {
		caption = strings.TrimSpace(meta.SourceTitle)
	}

	s.stripMu.Lock()
	if !allowFinalOverflow && len(s.stripFrames) >= maxStripFrames {
		n := len(s.stripFrames)
		s.stripMu.Unlock()
		return n, false
	}
	s.stripFrames = append(s.stripFrames, overlayStripFrame{
		img:     img,
		thumb:   thumbBmp,
		caption: caption,
		meta:    meta,
	})
	n := len(s.stripFrames)
	s.stripMu.Unlock()
	s.invalidateAllPanes()
	return n, true
}

func (s *overlaySession) removeStripFrame(idx int) {
	if s == nil {
		return
	}
	s.stripMu.Lock()
	if idx >= 0 && idx < len(s.stripFrames) {
		s.stripFrames[idx].img = nil
		s.stripFrames[idx].thumb = nil
		s.stripFrames = append(s.stripFrames[:idx], s.stripFrames[idx+1:]...)
	}
	s.stripMu.Unlock()
	s.invalidateAllPanes()
}

func (s *overlaySession) popLastStripFrame() (int, bool) {
	if s == nil {
		return 0, false
	}
	s.stripMu.Lock()
	n := len(s.stripFrames)
	if n == 0 {
		s.stripMu.Unlock()
		return 0, false
	}
	last := n - 1
	s.stripFrames[last].img = nil
	s.stripFrames[last].thumb = nil
	s.stripFrames = s.stripFrames[:last]
	rem := len(s.stripFrames)
	s.stripMu.Unlock()
	s.invalidateAllPanes()
	return rem, true
}

func (s *overlaySession) clearStripFrames() {
	if s == nil {
		return
	}
	s.stripMu.Lock()
	had := len(s.stripFrames) > 0
	for i := range s.stripFrames {
		s.stripFrames[i].img = nil
		s.stripFrames[i].thumb = nil
	}
	s.stripFrames = nil
	s.stripMu.Unlock()
	if had && !s.isClosed() {
		s.invalidateAllPanes()
	}
}

func (s *overlaySession) takeStripFrames() ([]canvas.StripFrame, HistoryMeta, canvas.StripLayout) {
	if s == nil {
		return nil, HistoryMeta{}, canvas.StripLayoutAuto
	}
	s.stripMu.Lock()
	raw := s.stripFrames
	lay := s.stripLay
	s.stripFrames = nil
	s.stripMu.Unlock()

	if lay == "" {
		lay = canvas.StripLayoutAuto
	}
	frames := make([]canvas.StripFrame, 0, len(raw))
	var firstMeta HistoryMeta
	for i, f := range raw {
		if f.img != nil {
			frames = append(frames, canvas.StripFrame{
				Image:   f.img,
				Caption: f.caption,
			})
			if i == 0 {
				firstMeta = f.meta
			}
		}
		raw[i].thumb = nil
	}
	return frames, firstMeta, lay
}

func (s *overlaySession) snapshotStripThumbnails() ([]*ui.Bitmap, canvas.StripLayout) {
	if s == nil {
		return nil, canvas.StripLayoutAuto
	}
	s.stripMu.Lock()
	thumbs := make([]*ui.Bitmap, len(s.stripFrames))
	for i, f := range s.stripFrames {
		thumbs[i] = f.thumb
	}
	lay := s.stripLay
	s.stripMu.Unlock()
	if lay == "" {
		lay = canvas.StripLayoutAuto
	}
	return thumbs, lay
}

func (s *overlaySession) invalidateAllPanes() {
	if s == nil {
		return
	}
	for _, p := range s.panes {
		if p != nil && p.win != nil {
			p.win.Update(func() {})
		}
	}
}

// shouldRenderStripDock ensures the floating Koma Strip filmstrip dock appears
// only on the active monitor in multi-monitor setups (the pane holding the active
// selection, or the hovered pane when pre-selection).
func (p *overlayPane) shouldRenderStripDock() bool {
	if p == nil || p.session == nil {
		return false
	}
	if p.hasSelection {
		return true
	}
	if p.session.otherSelectionPane(p) != nil {
		return false
	}
	if len(p.session.panes) <= 1 {
		return true
	}
	if p.session.hoverPane != nil {
		return p.session.hoverPane == p
	}
	return p.session.panes[0] == p
}

// collectStripFrame captures the current selection (with annotations) into the
// active overlay Koma Strip filmstrip and clears the selection so the user can
// immediately drag the next panel.
func (p *overlayPane) collectStripFrame(viewW, viewH float32) bool {
	if !p.hasSelection || p.session == nil {
		return false
	}
	p.commitTextEdit()
	p.rememberSelection(viewW, viewH)
	meta := p.captureHistoryMeta(viewW, viewH)
	finalImg := p.renderFinalSelection(viewW, viewH)
	if finalImg == nil {
		return false
	}
	count, added := p.session.addStripFrame(finalImg, meta)
	if !added {
		p.setRedactNotice(fmt.Sprintf("单次最多拼接 %d 张", maxStripFrames))
		return false
	}
	p.resetSelection()
	p.setRedactNotice(fmt.Sprintf("已加入第 %d 张 · 继续框选下一处，按 %s 完成拼图", count, enterKeyLabel))
	return true
}

// commitStrip composes collected frames (plus the active selection when includeCurrent
// is true) into a multi-image strip and routes it to Copy, Studio, Pin, or Save.
// If only a single frame exists, it commits cleanly as a plain single screenshot
// without baking a strip border or 01 corner badge.
func (p *overlayPane) commitStrip(viewW, viewH float32, includeCurrent bool, target stripFinishTarget) {
	if p.session == nil {
		return
	}
	if includeCurrent && p.hasSelection {
		p.commitTextEdit()
		p.rememberSelection(viewW, viewH)
		meta := p.captureHistoryMeta(viewW, viewH)
		if finalImg := p.renderFinalSelection(viewW, viewH); finalImg != nil {
			_, _ = p.session.addStripFrameOpts(finalImg, meta, true)
		}
	}
	frames, firstMeta, lay := p.session.takeStripFrames()
	if len(frames) == 0 {
		return
	}
	app := p.session.app
	scale := p.effectiveScale(viewW)
	if scale <= 0 {
		scale = 1
	}
	pinX := p.display.Bounds.X + int(math.Round(float64(viewW)*0.5)) - 220
	pinY := p.display.Bounds.Y + int(math.Round(float64(viewH)*0.5)) - 160
	if p.hasSelection {
		x0, y0, _, _ := p.normSel()
		pinX = p.display.Bounds.X + int(math.Round(float64(x0)))
		pinY = p.display.Bounds.Y + int(math.Round(float64(y0)))
	}
	p.session.closeAll()

	if len(frames) == 1 {
		single := frames[0].Image
		if single == nil {
			return
		}
		if target == stripFinishStudio {
			app.openImageInEditorWithMeta(single, nil, "截图编辑", float32(scale), canvas.ToolSelect, firstMeta)
			return
		}
		pngBytes, err := canvas.EncodePNGWithScale(single, scale)
		histID := app.AddHistoryEntryWithMeta(single, pngBytes, "快捷截图", firstMeta)
		switch target {
		case stripFinishPin:
			pinScale := p.display.ScaleFactor
			if pinScale <= 0 {
				pinScale = 1
			}
			app.OpenPinWithPNG(single, pngBytes, pinX, pinY, pinScale)
		case stripFinishSave:
			go app.SaveImagePreferredForHistory(single, pngBytes, scale, nil, histID)
		default:
			if err == nil {
				_ = app.writeClipboardImage(pngBytes)
			}
			app.NotifyToast(fmt.Sprintf("已复制 %d × %d 到剪贴板", single.Bounds().Dx(), single.Bounds().Dy()))
		}
		return
	}

	opts := canvas.DefaultStripOptions(app != nil && app.IsDarkMode())
	opts.Layout = lay
	opts.Scale = scale
	title := fmt.Sprintf("多图拼接 (%d 张)", len(frames))

	if target == stripFinishStudio {
		app.OpenStripInEditor(frames, opts, title, float32(scale), firstMeta)
		return
	}

	composed := canvas.ComposeStrip(frames, opts)
	if composed == nil {
		return
	}
	pngBytes, err := canvas.EncodePNGWithScale(composed, scale)
	histID := app.AddHistoryEntryWithMeta(composed, pngBytes, title, firstMeta)

	switch target {
	case stripFinishPin:
		pinScale := p.display.ScaleFactor
		if pinScale <= 0 {
			pinScale = 1
		}
		app.OpenPinWithPNG(composed, pngBytes, pinX, pinY, pinScale)
	case stripFinishSave:
		go app.SaveImagePreferredForHistory(composed, pngBytes, scale, nil, histID)
	default: // stripFinishCopy
		if err == nil {
			_ = app.writeClipboardImage(pngBytes)
		}
		app.NotifyToast(fmt.Sprintf("已拼合 %d 张截图并复制到剪贴板", len(frames)))
	}
}

// renderOverlayStripDock renders a whisper-light Liquid Glass filmstrip dock at
// top-center (auto-dodging to bottom-center when an active selection occupies the
// top edge) once the user has collected >= 1 frame via F / 收格.
func (p *overlayPane) renderOverlayStripDock(c *ui.Context, viewW, viewH float32) {
	if !p.shouldRenderStripDock() {
		return
	}
	thumbs, lay := p.session.snapshotStripThumbnails()
	if len(thumbs) == 0 {
		return
	}

	estW := p.measuredStripDockW
	if estW < 220 {
		estW = float32(236 + len(thumbs)*50)
	}
	const dockH float32 = 48

	// Auto-dodge: default Top(16), flip to Bottom(18) if active selection or its toolbar overlaps top-center.
	placeBottom := false
	if p.hasSelection {
		x0, y0, x1, y1 := p.normSel()
		dockLeft := viewW*0.5 - estW*0.5 - 16
		dockRight := viewW*0.5 + estW*0.5 + 16
		horizOverlap := x1 >= dockLeft && x0 <= dockRight
		topCrowded := y0 < 84 && horizOverlap
		if !topCrowded && p.lastBarRect.W > 0 && p.lastBarRect.Y < 80 &&
			p.lastBarRect.X+p.lastBarRect.W >= dockLeft && p.lastBarRect.X <= dockRight {
			topCrowded = true
		}
		if topCrowded && y1 < viewH-88 {
			placeBottom = true
		}
	}

	sampleY := float32(16)
	enterDY := float32(-10)
	if placeBottom {
		sampleY = max(16, viewH-dockH-18)
		enterDY = 10
	}
	sampleRect := ui.Rect{X: max(8, viewW*0.5-estW*0.5), Y: sampleY, W: min(viewW-16, estW), H: dockH}
	if !p.hasStripDockKind || p.lastStripDockBottom != placeBottom {
		p.stripDockSurf, p.stripDockInks = p.adaptGlassForRect(sampleRect, viewW, viewH, &p.stripDockKind, &p.hasStripDockKind)
		p.lastStripDockBottom = placeBottom
	}
	barSurf, inks := p.stripDockSurf, p.stripDockInks

	wrap := ui.Row(c.Key("overlay-strip-dock-wrap")).
		Absolute().Left(0).Right(0).
		Justify(ui.Center).PassThrough()
	if placeBottom {
		wrap.Bottom(18)
	} else {
		wrap.Top(16)
	}
	wrap.Children(func() {
		dock := ui.Row(c.Key("overlay-strip-dock")).
			Height(dockH).Padding(6, 10, 6, 10).Gap(6).
			Radius(24).
			Material(barSurf).
			AlignItems(ui.Center).
			Transition(glasswork.PanelTransition(0, enterDY))
		if db := dock.Bounds(); db.W > 120 {
			p.measuredStripDockW = db.W
		}
		dock.Clicked()

		glasswork.WithTooltipGroup(c, dock, "overlay-strip-dock", func() {
			ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
				for i, tb := range thumbs {
					idx := i
					cell := ui.Box(c.Key(fmt.Sprintf("strip-cell-%d", idx))).
						Size(44, 34).Radius(7).Clip().
						Background(inks.Hover).
						Border(1, inks.Hairline).
						Role(ui.RoleButton).Label(fmt.Sprintf("移除第 %d 张", idx+1)).
						Cursor(ui.CursorPointer)
					glasswork.AttachTooltip(c, cell, fmt.Sprintf("第 %d 张（点击移除）", idx+1))
					cell.Children(func() {
						if tb != nil {
							ui.Image(c, tb).Fill().Fit(ui.Cover).Radius(7)
						}
						ui.Box(c).Absolute().Top(2).Left(2).Padding(0, 4, 0, 4).Height(14).Radius(7).
							Background(ui.RGBA(18, 20, 26, 0.76)).Center().PassThrough().Children(func() {
							ui.Textf(c, "%02d", idx+1).FontSize(9).FontWeight(700).TextColor(ui.Hex("#FFFFFF")).SingleLine()
						})
					})
					if cell.Clicked() {
						p.session.removeStripFrame(idx)
					}
				}
			})

			glassSep(c, inks)

			if glassChipTip(c, inks, lay.Label(), "切换拼图排版（自动 / 横排 / 竖排 / 宫格）", false) {
				p.session.cycleStripLayout()
			}

			appRef := p.sessionApp()
			if glassToolBtn(c, inks, icons.EditStudio, "在工作台编辑拼图", FormatHotkeyTooltip("在工作台调整拼图排版并标注", appRef.LocalShortcut(LocalActionEditStudio)), false, false) {
				p.commitStrip(viewW, viewH, p.hasSelection, stripFinishStudio)
				return
			}
			if glassToolBtn(c, inks, icons.Close, "清空拼图", "清空已选截图（返回普通单张截图）", false, true) {
				p.session.clearStripFrames()
				return
			}

			totalPanels := len(thumbs)
			if p.hasSelection {
				totalPanels++
			}
			doneLabel := "完成"
			doneTip := "完成并复制到剪贴板 (" + enterKeyLabel + ")"
			if totalPanels >= 2 {
				doneLabel = fmt.Sprintf("拼合 %d 张", totalPanels)
				doneTip = "拼合图片并复制到剪贴板 (" + enterKeyLabel + ")"
			}
			if glassCTABtn(c, "overlay-strip-done", doneLabel, doneLabel, doneTip, icons.Strip.Active, 32, 16, 12, 12, 10, 5, 2, inks, false) {
				p.commitStrip(viewW, viewH, p.hasSelection, stripFinishCopy)
				return
			}
		})
	})
}

// OpenStripInEditor composes a Koma Strip storyboard and opens it in Studio with
// live non-destructive layout switching (自动 / 横排 / 竖排 / 四格 / 倒序 / 编号 / 注脚 / 底板).
func (a *App) OpenStripInEditor(frames []canvas.StripFrame, opts canvas.StripOptions, title string, displayScale float32, meta HistoryMeta) {
	if len(frames) == 0 {
		return
	}
	if displayScale <= 0 {
		displayScale = 1
	}
	if opts.Scale <= 0 {
		opts.Scale = float64(displayScale)
	}
	composed := canvas.ComposeStrip(frames, opts)
	if composed == nil {
		return
	}
	pngBytes, _ := canvas.EncodePNGWithScale(composed, float64(displayScale))
	histID := a.AddHistoryEntryWithMeta(composed, pngBytes, title, meta)

	w := a.ensureEditorWindow()
	a.mu.Lock()
	a.editorHidden = false
	a.mu.Unlock()

	apply := func() {
		a.editor.loadOwnedImage(composed, pngBytes, title)
		a.editor.activeHistoryID = histID
		a.editor.displayScale = displayScale
		a.editor.stripFrames = frames
		a.editor.stripOpts = opts
		a.editor.rebuildCaches()
	}
	if w != nil {
		w.Update(apply)
		w.Show()
		w.Focus()
	} else {
		apply()
	}
}

// ComposeStripFromHistory composes the selected Koma Roll entry IDs (in click
// order) into a live-editable Koma Strip inside Studio, preserving HiDPI scale.
func (a *App) ComposeStripFromHistory(ids []int) bool {
	if len(ids) < 2 {
		return false
	}
	if len(ids) > maxStripFrames {
		ids = ids[:maxStripFrames]
	}

	frames := make([]canvas.StripFrame, 0, len(ids))
	var firstMeta HistoryMeta
	maxScale := 1.0
	for _, id := range ids {
		a.mu.Lock()
		idx := a.findHistoryIndexLocked(id)
		var entry HistoryEntry
		found := idx >= 0
		if found {
			entry = a.history[idx]
		}
		a.mu.Unlock()
		if !found {
			continue
		}
		pngBytes := a.LoadHistoryPNG(id)
		if len(pngBytes) == 0 {
			continue
		}
		if sc := canvas.ReadPNGScale(pngBytes); sc > maxScale {
			maxScale = sc
		}
		img := decodeImageRGBA(pngBytes)
		if img == nil {
			continue
		}
		caption := strings.TrimSpace(entry.SourceApp)
		if caption == "" {
			caption = strings.TrimSpace(entry.Title)
		}
		if len(frames) == 0 {
			firstMeta = HistoryMeta{
				SourceApp:   entry.SourceApp,
				SourceTitle: entry.SourceTitle,
				Category:    entry.Category,
			}
		}
		frames = append(frames, canvas.StripFrame{
			Image:   img,
			Caption: caption,
		})
	}
	if len(frames) < 2 {
		return false
	}
	opts := canvas.DefaultStripOptions(a.IsDarkMode())
	opts.Scale = maxScale
	title := fmt.Sprintf("多图拼接 (%d 张)", len(frames))
	a.OpenStripInEditor(frames, opts, title, float32(maxScale), firstMeta)
	return true
}

func (e *EditorState) mutateStrip(fn func()) {
	if len(e.stripFrames) < 2 || fn == nil {
		return
	}
	if e.baseImg != nil {
		e.pushUndo()
	}
	fn()
	e.recomputeStripDocument(false)
}

func (e *EditorState) reverseStripFrames() {
	e.mutateStrip(func() {
		for l, r := 0, len(e.stripFrames)-1; l < r; l, r = l+1, r-1 {
			e.stripFrames[l], e.stripFrames[r] = e.stripFrames[r], e.stripFrames[l]
		}
	})
}

func (e *EditorState) recomputeStripDocument(recordUndo bool) {
	if len(e.stripFrames) < 2 {
		return
	}
	composed := canvas.ComposeStrip(e.stripFrames, e.stripOpts)
	if composed == nil {
		return
	}
	if recordUndo && e.baseImg != nil {
		e.pushUndo()
	}
	pngBytes, _ := canvas.EncodePNGWithScale(composed, float64(max(float32(1), e.displayScale)))
	e.baseImg = composed
	e.basePNG = pngBytes
	e.rasterImg = nil
	e.rasterBmpOnBase = false
	e.rasterDirty = true
	e.fitPending = true
	e.hasCrop = false
	e.clearRedactCache()
	e.invalidateSnapHover()
	e.rebuildCaches()
}

// renderStudioStripBar floats a compact, quiet storyboard layout ribbon below
// Studio's top header whenever the active document was composed with Koma Strip.
func (e *EditorState) renderStudioStripBar(c *ui.Context, tk appleTokens) {
	if len(e.stripFrames) < 2 || e.baseImg == nil {
		return
	}
	ui.Row(c.Key("studio-strip-bar-wrap")).
		Absolute().Top(52).Left(0).Right(0).
		Justify(ui.Center).PassThrough().
		Children(func() {
			bar := ui.Row(c.Key("studio-strip-bar")).
				Height(36).Padding(4, 12, 4, 12).Gap(6).
				Radius(18).
				Material(tk.glass).
				AlignItems(ui.Center).
				Transition(glasswork.PanelTransition(0, -8))
			bar.Clicked()

			glasswork.WithTooltipGroup(c, bar, "studio-strip-bar", func() {
				ui.Icon(c, icons.Strip.Active).Size(15, 15).TextColor(tk.inks.Accent).Shrink(0)
				ui.Textf(c, "%d 张", len(e.stripFrames)).FontSize(12).FontWeight(600).TextColor(tk.textPrimary).SingleLine().Shrink(0)
				glassSep(c, tk.inks)

				for _, lay := range canvas.StripLayoutOrder {
					l := lay
					if glassChipScopedTip(c, tk.inks, l.Label(), "拼图排版："+l.Label(), e.stripOpts.Layout == l, "studio-strip-layout") {
						if e.stripOpts.Layout != l {
							e.mutateStrip(func() { e.stripOpts.Layout = l })
						}
					}
				}

				glassSep(c, tk.inks)

				if glassChipTip(c, tk.inks, "倒序", "反转图片先后顺序", false) {
					e.reverseStripFrames()
				}
				if glassChipTip(c, tk.inks, "编号", "显示或隐藏左上角 01 / 02 序号", e.stripOpts.ShowNumbers) {
					e.mutateStrip(func() { e.stripOpts.ShowNumbers = !e.stripOpts.ShowNumbers })
				}
				if glassChipTip(c, tk.inks, "来源", "显示或隐藏每张图下方的来源名称", e.stripOpts.ShowCaptions) {
					e.mutateStrip(func() { e.stripOpts.ShowCaptions = !e.stripOpts.ShowCaptions })
				}
				matLabel := "浅底"
				if e.stripOpts.Dark {
					matLabel = "深底"
				}
				if glassChipTip(c, tk.inks, matLabel, "切换拼图背景底色（浅色 / 深色）", e.stripOpts.Dark) {
					e.mutateStrip(func() { e.stripOpts.Dark = !e.stripOpts.Dark })
				}
			})
		})
}
