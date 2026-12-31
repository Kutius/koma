package app

import (
	"fmt"
	"image"
	"math"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/egoist/mygo/ui"

	"koma/internal/canvas"
	"koma/internal/cutout"
	"koma/internal/glasswork"
	"koma/internal/icons"
	"koma/internal/ocr"
	"koma/internal/winapi"
)

// EditorState holds all state for Koma's Glasswork Liquid Glass Companion Studio.
type EditorState struct {
	app *App

	baseImg         *image.RGBA
	basePNG         []byte // compressed backing copy so ParkForTray drops uncompressed RGBA cleanly
	activeHistoryID int    // history entry ID currently open in Studio (0 when detached)
	annotSession

	undoStack []canvas.Snapshot
	redoStack []canvas.Snapshot

	rasterImg       *image.RGBA
	rasterBmp       *ui.Bitmap
	rasterBmpOnBase bool
	rasterDirty     bool

	tool        canvas.Tool
	measureSens float64

	// Offline smart redaction & in-place Live Text OCR state (scoped to current document)
	smartRedactState
	liveOCR             liveTextState
	liveOCRSkipAutoCopy bool

	panning          bool
	panPending       bool
	panButton        int
	panPendingClicks int
	panStartX        float32
	panStartY        float32
	panLastX         float32
	panLastY         float32
	lastPanAt        time.Time

	hasCrop        bool
	cropAspect     cropAspectPreset
	cropX0         float32
	cropY0         float32
	cropX1         float32
	cropY1         float32
	cropDrag       bool
	cropDragMode   dragMode
	cropDragStartX float32
	cropDragStartY float32
	cropOrigX0     float32
	cropOrigY0     float32
	cropOrigX1     float32
	cropOrigY1     float32

	zoom       float32
	panX, panY float32
	fitPending bool
	lastViewW  float32
	lastViewH  float32

	hoverValid  bool
	hoverViewX  float32
	hoverViewY  float32
	hoverImgX   int
	hoverImgY   int
	hoverR      uint8
	hoverG      uint8
	hoverB      uint8
	colorFmt    int
	loupe       pixelLoupeCache
	liveMeasure winapi.MeasureResult
	lastMeasX   int
	lastMeasY   int

	historyOpen            bool
	rollQuery              string
	rollCategory           HistoryCategory
	rollStripMode          bool
	rollStripIDs           []int
	rollSearchHandle       ui.Handle
	pendingFocusRollSearch bool
	confirmClearRollUntil  time.Time
	stripFrames            []canvas.StripFrame
	stripOpts        canvas.StripOptions
	captureOpen      bool
	captureBtnHandle ui.Handle
	zoomReveal       intentRevealState
	settingsSheetState
	toastMsg       string
	toastUntil     time.Time
	toastSwatch    ui.Color
	toastHasSwatch bool
	pendingToastMu sync.Mutex
	pendingToast   string
	historyOCRCopy struct {
		mu   sync.Mutex
		gen  atomic.Uint64
		done chan struct{}
	}
	brandBmp *ui.Bitmap
}

// NewEditorState creates an initialized Glasswork Liquid Glass Studio editor.
func NewEditorState(a *App) *EditorState {
	brandBmp, _ := ui.DecodeBitmap(icons.AppIconPNG(128))
	e := &EditorState{
		app:                a,
		tool:               canvas.ToolSelect,
		measureSens:        28,
		zoom:               1.0,
		loupe:              newPixelLoupeCache(),
		lastMeasX:          -1,
		lastMeasY:          -1,
		settingsSheetState: newSettingsSheetState(),
		brandBmp:           brandBmp,
	}
	e.annotSession = newAnnotSession(36, e.pushUndo, func() { e.rasterDirty = true })
	e.annotSession.fontFamily = e.app.AnnotationFont()
	e.annotSession.shapeFilled = e.app.ShapeFilled()
	if e.app != nil {
		e.annotSession.onShapeFilledChange = e.app.SetShapeFilled
	}
	return e
}

func (e *EditorState) selectTool(t canvas.Tool) {
	e.commitTextEdit()
	e.exitLiveOCR()
	e.cancelEyedropper()
	e.resetResizeState()
	e.cutoutDragging = false
	e.invalidateSnapHover()
	e.captureOpen = false
	e.tool = t
	if t != canvas.ToolSelect {
		e.setSelectedAnnotation(-1)
	}
}

// toggleTool mirrors the capture overlay's tool toggle semantics: clicking or pressing
// the already-active drawing tool returns cleanly to ToolSelect, clears selection, and
// collapses the contextual property ribbon so the user can inspect or drag-pan unobstructed.
func (e *EditorState) toggleTool(t canvas.Tool) {
	if t == canvas.ToolSelect {
		wasSelect := e.tool == canvas.ToolSelect && !e.liveOCR.Active
		e.selectTool(canvas.ToolSelect)
		if wasSelect {
			e.setSelectedAnnotation(-1)
		}
		return
	}
	if !e.liveOCR.Active && (e.tool == t || (t == canvas.ToolArrow && e.tool == canvas.ToolLine)) {
		e.selectTool(canvas.ToolSelect)
		e.setSelectedAnnotation(-1)
		return
	}
	e.selectTool(t)
}

func (e *EditorState) beginInlineTextEdit(idx int) {
	if e.annotSession.beginInlineTextEdit(idx) {
		e.tool = canvas.ToolText
	}
}

func (e *EditorState) clearRedactCache() {
	e.clearSmartRedact()
	e.liveOCR.Reset()
}

func (e *EditorState) liveOCRHost() liveOCRHost {
	appRef := e.app
	return liveOCRHost{
		App:          appRef,
		State:        &e.liveOCR,
		SkipAutoCopy: &e.liveOCRSkipAutoCopy,
		PrepareImage: func() (*image.RGBA, image.Rectangle) {
			if e.baseImg == nil {
				return nil, image.Rectangle{}
			}
			return e.baseImg, e.baseImg.Bounds()
		},
		Invalidate: func() {
			if appRef != nil {
				appRef.invalidateEditor()
			}
		},
		OnBeforeEnter: func() {
			e.selectedIdx = -1
		},
		OnOCRResult: func(srcImg *image.RGBA, res winapi.OCRResult, region image.Rectangle) {
			e.cacheSmartRedactWords(srcImg, res.Words, region)
			e.invalidateSnapHover()
		},
		Notify:         e.SetToast,
		CopyNotice:     "已复制 %d 字到剪贴板",
		AutoCopyNotice: "已识别并复制 %d 字到剪贴板",
		OpenURLErrMsg:  "打开链接失败，已复制链接",
		Annot:          &e.annotSession,
		OnAfterRedact: func(n int) {
			e.tool = canvas.ToolPixelate
			e.SetToast(fmt.Sprintf("已打码 %d 处", n))
		},
		ExportWindowImage: func(_ bool) *image.RGBA {
			if e.app == nil {
				return nil
			}
			return e.ExportComposite()
		},
		OnOpenTranslateSettings: func() {
			e.OpenSettingsTab(settingsTabTranslate)
		},
		OnPinTranslated: func(translated, source, dirLabel string) {
			if e.app == nil {
				return
			}
			// Keep the Desktop Bilingual Text Card's flip-to-image preview unbaked
			// so pressing Space ("原图") reveals the authentic original screenshot.
			comp := e.exportCompositeOpts(false)
			e.app.OpenTranslatePin(comp, nil, translated, source, dirLabel, float64(e.pxScale()))
		},
	}
}

func (e *EditorState) toggleLiveOCR() {
	if e.baseImg == nil {
		return
	}
	e.commitTextEdit()
	e.liveOCRHost().Toggle()
}

func (e *EditorState) toggleLiveTranslate() {
	if e.baseImg == nil {
		return
	}
	e.commitTextEdit()
	e.liveOCRSkipAutoCopy = true
	e.liveOCRHost().ToggleTranslate()
}

func (e *EditorState) enterLiveTranslate(force bool) {
	if e.baseImg == nil {
		return
	}
	e.commitTextEdit()
	e.liveOCRSkipAutoCopy = true
	e.liveOCRHost().EnterTranslate(force)
}

func (e *EditorState) copyLiveTranslateText() {
	e.liveOCRHost().CopyTranslated(false)
}

func (e *EditorState) pinLiveTranslate() {
	e.liveOCRHost().PinTranslated()
}

func (e *EditorState) exitLiveOCR() {
	e.liveOCRHost().Exit()
}

func (e *EditorState) startLiveOCR(eng ocr.Engine, force bool) {
	e.liveOCRHost().Start(eng, force)
}

func (e *EditorState) drainPendingLiveOCR() {
	if !e.liveOCR.Active {
		return
	}
	wasLoading := e.liveOCR.Loading
	e.liveOCRHost().Drain(e.baseImg)
	if wasLoading && !e.liveOCR.Loading && e.activeHistoryID > 0 && e.liveOCR.HasText() {
		if txt := strings.TrimSpace(e.liveOCR.AllText()); txt != "" {
			e.app.UpdateHistoryOCR(e.activeHistoryID, txt)
		}
	}
}

func (e *EditorState) postWorkerToast(msg string) {
	e.pendingToastMu.Lock()
	e.pendingToast = msg
	e.pendingToastMu.Unlock()
	if e.app != nil {
		e.app.invalidateEditor()
	}
}

func (e *EditorState) drainPendingToast() {
	e.pendingToastMu.Lock()
	msg := e.pendingToast
	e.pendingToast = ""
	e.pendingToastMu.Unlock()
	if msg != "" {
		e.SetToast(msg)
	}
}

// copyHistoryCardOCRText runs Koma's configured OCR engine (e.g. PP-OCRv6) on demand
// for a history drawer card so the copied text preserves full multi-line accuracy
// without truncation, and writes the improved text back into the history search index.
func (e *EditorState) copyHistoryCardOCRText(id int, cachedText string) {
	if e.app == nil || id <= 0 {
		return
	}
	gen := e.historyOCRCopy.gen.Add(1)
	done := make(chan struct{})
	e.historyOCRCopy.mu.Lock()
	e.historyOCRCopy.done = done
	e.historyOCRCopy.mu.Unlock()

	go func() {
		defer close(done)
		loadingTimer := time.AfterFunc(160*time.Millisecond, func() {
			if e.historyOCRCopy.gen.Load() == gen {
				e.postWorkerToast("正在识别图中文字…")
			}
		})
		img := e.app.DecodeHistoryImage(id)
		var (
			txt string
			err error
		)
		if img != nil {
			var res winapi.OCRResult
			res, _, err = e.app.RecognizeOCR(img)
			txt = strings.TrimSpace(res.Text)
			img = nil
		}
		loadingTimer.Stop()
		if e.historyOCRCopy.gen.Load() != gen {
			return
		}
		if err == nil && txt != "" {
			e.app.writeClipboardText(txt)
			e.app.UpdateHistoryOCR(id, txt)
			e.postWorkerToast("已复制图中识别文字")
			return
		}
		if fb := strings.TrimSpace(cachedText); fb != "" {
			e.app.writeClipboardText(fb)
			e.postWorkerToast("已复制图中识别文字")
			return
		}
		e.postWorkerToast("未识别到图中文字")
	}()
}

// WaitHistoryCopyOCR blocks until the latest on-demand history card OCR copy finishes (used in tests).
func (e *EditorState) WaitHistoryCopyOCR() {
	e.historyOCRCopy.mu.Lock()
	done := e.historyOCRCopy.done
	e.historyOCRCopy.mu.Unlock()
	if done != nil {
		<-done
	}
}

func (e *EditorState) copyLiveOCRText() {
	e.liveOCRHost().CopyText(false, false)
}

func (e *EditorState) redactLiveOCRSelection() {
	if e.baseImg == nil {
		return
	}
	e.liveOCRHost().RedactSelection(e.baseImg.Bounds())
}

func (e *EditorState) openLiveOCRTextWindow() {
	e.liveOCRHost().OpenTextWindow()
}

func (e *EditorState) drainPendingRedact() {
	if msg, ok := e.drainSmartRedact(e.app, e.baseImg, &e.annotSession, &e.liveOCR,
		"未发现敏感信息 · 点击文字可单独打码", "已智能打码 %d 处敏感信息"); ok {
		e.invalidateSnapHover()
		e.SetToast(msg)
	}
}

func (e *EditorState) triggerSmartRedact() {
	if e.baseImg == nil {
		return
	}
	e.exitLiveOCR()
	e.tool = canvas.ToolPixelate
	appRef := e.app
	if msg, ok := e.startSmartRedact(appRef, e.baseImg, e.baseImg.Bounds(), canvas.ToolPixelate, e.mosaicStyle,
		max(6, int(math.Round(e.blockSize*float64(e.pxScale())))), &e.annotSession,
		"已智能打码 %d 处敏感信息", "未发现新的敏感信息 · 点击文字可单独打码",
		func() {
			if appRef != nil {
				appRef.invalidateEditor()
			}
		}); ok {
		e.SetToast(msg)
	}
}

func (e *EditorState) resetDocumentState(clearAnnotations bool) {
	e.clearRedactCache()
	e.invalidateSnapHover()
	e.rasterImg = nil
	e.rasterBmpOnBase = false
	e.rasterDirty = true
	e.undoStack = nil
	e.redoStack = nil
	e.selectedIdx = -1
	e.drawing = false
	e.panning = false
	e.panPending = false
	e.lastPanAt = time.Time{}
	e.cutoutDragging = false
	e.hasCrop = false
	e.loupe.invalidate()
	if clearAnnotations {
		e.annotations = nil
		e.nextCounter = 1
		e.magneticSnap = true
		e.cropAspect = cropAspectFree
	}
}

// loadOwnedImage takes ownership of an already-fresh *image.RGBA without cloning it a second time.
func (e *EditorState) loadOwnedImage(img *image.RGBA, pngBytes []byte, title string) {
	if img == nil {
		return
	}
	e.cancelTextEdit()
	e.activeHistoryID = 0
	e.clearStripDocState()
	e.resetDocumentState(true)
	e.tool = canvas.ToolSelect
	e.displayScale = float32(canvas.ReadPNGScale(pngBytes))
	e.baseImg = img
	e.basePNG = pngBytes
	e.fitPending = true
	e.lastMeasX, e.lastMeasY = -1, -1
	e.rebuildCaches()
}

func (e *EditorState) clearStripDocState() {
	for i := range e.stripFrames {
		e.stripFrames[i].Image = nil
	}
	e.stripFrames = nil
}

// ClearDocument releases active document buffers when returning to Home stage.
func (e *EditorState) ClearDocument() {
	e.cancelTextEdit()
	e.captureOpen = false
	e.activeHistoryID = 0
	e.clearStripDocState()
	e.resetDocumentState(true)
	e.baseImg = nil
	e.basePNG = nil
	e.rasterBmp = nil
	e.loupe.release()
	reclaimMemoryAsync()
}

// CloseToTray dismisses the active Studio document and transient overlays when
// closing the Studio window to the system tray so reopening Koma from the tray
// opens cleanly on the Home stage rather than resurrecting a closed session.
func (e *EditorState) CloseToTray() {
	e.ClearDocument()
	e.historyOpen = false
	e.rollQuery = ""
	e.rollCategory = CategoryAll
	e.rollStripMode = false
	e.rollStripIDs = nil
	e.pendingFocusRollSearch = false
	e.confirmClearRollUntil = time.Time{}
	if e.app != nil {
		e.app.ReleaseColdHistoryThumbs(4)
	}
	e.CloseSettings()
	e.toastMsg = ""
	e.toastUntil = time.Time{}
	e.toastHasSwatch = false
	e.tool = canvas.ToolSelect
}

// ParkForTray releases uncompressed RGBA buffers, GPU bitmaps, and undo snapshots
// when the Studio window is closed to the system tray, keeping only compressed PNG
// bytes (~200-500 KB) so reopening Studio restores the document and annotations seamlessly.
func (e *EditorState) ParkForTray() {
	e.commitTextEdit()
	if e.baseImg != nil && len(e.basePNG) == 0 {
		if encoded, err := canvas.EncodePNG(e.baseImg); err == nil {
			e.basePNG = encoded
		}
	}
	e.clearStripDocState()
	e.resetDocumentState(false)
	e.baseImg = nil
	e.rasterBmp = nil
	e.loupe.release()
}

// RestoreFromTray inflates the parked compressed PNG back into baseImg when Studio reopens.
func (e *EditorState) RestoreFromTray() {
	if e.baseImg != nil || len(e.basePNG) == 0 {
		return
	}
	if img := decodeImageRGBA(e.basePNG); img != nil {
		e.baseImg = img
		e.rasterImg = nil
		e.rasterBmp = nil
		e.rasterBmpOnBase = false
		e.rasterDirty = true
		e.fitPending = true
	}
}

// SetToast displays a floating Glasswork confirmation pill.
func (e *EditorState) SetToast(msg string) {
	e.toastMsg = msg
	e.toastHasSwatch = false
	e.toastUntil = time.Now().Add(2200 * time.Millisecond)
}

// SetToastColor displays a floating Glasswork confirmation pill with a live color swatch.
func (e *EditorState) SetToastColor(msg string, col ui.Color) {
	col.A = 255
	e.toastMsg = msg
	e.toastSwatch = col
	e.toastHasSwatch = true
	e.toastUntil = time.Now().Add(2200 * time.Millisecond)
}

func (e *EditorState) pushUndo() {
	if e.baseImg == nil {
		return
	}
	// Share the immutable baseImg & strip frame pointers (only applyCrop / ComposeStrip
	// allocate a new composite image) so undo snapshots never duplicate RGBA pixels!
	snap := canvas.Snapshot{
		Image:       e.baseImg,
		Annotations: canvas.CloneAnnotations(e.annotations),
		NextCounter: e.nextCounter,
		StripFrames: slices.Clone(e.stripFrames),
		StripOpts:   e.stripOpts,
	}
	e.undoStack = append(e.undoStack, snap)
	if len(e.undoStack) > 24 {
		e.undoStack = e.undoStack[len(e.undoStack)-24:]
	}
	e.redoStack = nil
}

func (e *EditorState) applyHistoryStep(from, to *[]canvas.Snapshot) {
	e.cancelTextEdit()
	if len(*from) == 0 {
		return
	}
	*to = append(*to, canvas.Snapshot{
		Image:       e.baseImg,
		Annotations: canvas.CloneAnnotations(e.annotations),
		NextCounter: e.nextCounter,
		StripFrames: slices.Clone(e.stripFrames),
		StripOpts:   e.stripOpts,
	})
	snap := (*from)[len(*from)-1]
	*from = (*from)[:len(*from)-1]
	prevImg := e.baseImg
	if snap.Image != e.baseImg {
		e.basePNG = nil
		e.rasterBmpOnBase = false
		e.hasCrop = false
		e.clearRedactCache()
		e.invalidateSnapHover()
	}
	e.baseImg = snap.Image
	e.annotations = snap.Annotations
	e.nextCounter = snap.NextCounter
	e.stripFrames = slices.Clone(snap.StripFrames)
	e.stripOpts = snap.StripOpts
	e.selectedIdx = -1
	e.cutoutDragging = false
	e.rasterDirty = true
	if prevImg != nil && e.baseImg != nil && !e.fitPending {
		oldW, oldH := prevImg.Bounds().Dx(), prevImg.Bounds().Dy()
		newW, newH := e.baseImg.Bounds().Dx(), e.baseImg.Bounds().Dy()
		if oldW != newW || oldH != newH {
			e.panX += float32(oldW-newW) * 0.5 * e.zoom
			e.panY += float32(oldH-newH) * 0.5 * e.zoom
			e.clampViewport(e.lastViewW, e.lastViewH)
		}
	}
}

func (e *EditorState) undo() { e.applyHistoryStep(&e.undoStack, &e.redoStack) }
func (e *EditorState) redo() { e.applyHistoryStep(&e.redoStack, &e.undoStack) }

func (e *EditorState) setRasterBitmap(src *image.RGBA) {
	if src == nil {
		e.rasterBmp = nil
		return
	}
	if e.rasterBmp != nil {
		bw, bh := e.rasterBmp.Size()
		if bw == src.Bounds().Dx() && bh == src.Bounds().Dy() {
			e.rasterBmp.Update(src)
			return
		}
	}
	e.rasterBmp = ui.NewBitmap(src)
}

func (e *EditorState) rebuildCaches() {
	if e.baseImg == nil {
		return
	}
	if !e.rasterDirty && e.rasterBmp != nil {
		return
	}
	if !canvas.HasRasterAnnotations(e.annotations) {
		// No pixel-modifying effects: share baseImg directly instead of keeping
		// a duplicate 10-35 MB full-resolution RGBA copy in e.rasterImg!
		e.rasterImg = nil
		if !e.rasterBmpOnBase || e.rasterBmp == nil {
			e.setRasterBitmap(e.baseImg)
			e.rasterBmpOnBase = true
		}
		e.rasterDirty = false
		return
	}
	e.rasterImg = canvas.RenderRasterEffects(e.baseImg, e.annotations)
	e.setRasterBitmap(e.rasterImg)
	e.rasterBmpOnBase = false
	e.rasterDirty = false
}

// ExportComposite returns the final export-ready image with raster effects, vector annotations,
// and active WeChat-style in-place translations (when visible).
func (e *EditorState) ExportComposite() *image.RGBA {
	return e.exportCompositeOpts(true)
}

func (e *EditorState) exportCompositeOpts(allowInPlaceBake bool) *image.RGBA {
	e.commitTextEdit()
	base := e.baseImg
	if base == nil && len(e.basePNG) > 0 {
		base = decodeImageRGBA(e.basePNG)
	}
	if base == nil {
		return nil
	}
	out := canvas.RenderComposite(base, e.annotations)
	if allowInPlaceBake && shouldBakeInPlaceTranslations(&e.liveOCR) {
		out = BakeInPlaceTranslations(out, image.Point{}, e.pxScale(), &e.liveOCR.tx, e.liveOCR.DarkBg)
	}
	return out
}

func (e *EditorState) copyComposite() {
	comp := e.ExportComposite()
	if comp == nil {
		e.SetToast("当前没有可复制的截图")
		return
	}
	pngBytes, err := canvas.EncodePNGWithScale(comp, float64(e.pxScale()))
	if err != nil {
		e.SetToast("图片编码失败")
		return
	}
	if err := e.app.writeClipboardImage(pngBytes); err != nil {
		e.SetToast("写入剪贴板失败")
		return
	}
	e.SetToast(fmt.Sprintf("已复制 %d × %d 到剪贴板", comp.Bounds().Dx(), comp.Bounds().Dy()))
}

func (e *EditorState) saveComposite() {
	comp := e.ExportComposite()
	if comp == nil {
		return
	}
	scale := float64(e.pxScale())
	histID := e.activeHistoryID
	e.app.mu.Lock()
	parent := e.app.editorWin
	e.app.mu.Unlock()
	go e.app.SaveImagePreferredForHistory(comp, nil, scale, parent, histID)
}

func (e *EditorState) pinComposite() {
	comp := e.ExportComposite()
	if comp == nil {
		return
	}
	pngBytes, _ := canvas.EncodePNGWithScale(comp, float64(e.pxScale()))
	e.app.OpenPinWithPNG(comp, pngBytes, 0, 0, 0)
	e.SetToast("已贴图至桌面顶层")
}

func normRectF(x0, y0, x1, y1 float32) (float32, float32, float32, float32) {
	if x0 > x1 {
		x0, x1 = x1, x0
	}
	if y0 > y1 {
		y0, y1 = y1, y0
	}
	return x0, y0, x1, y1
}

func (e *EditorState) applyCrop() {
	if e.baseImg == nil || !e.hasCrop {
		return
	}
	x0, y0, x1, y1 := normRectF(e.cropX0, e.cropY0, e.cropX1, e.cropY1)
	r := image.Rect(int(math.Round(float64(x0))), int(math.Round(float64(y0))),
		int(math.Round(float64(x1))), int(math.Round(float64(y1)))).Intersect(e.baseImg.Bounds())
	if r.Dx() < 8 || r.Dy() < 8 {
		e.SetToast("裁剪区域过小")
		return
	}
	e.pushUndo()
	e.clearRedactCache()
	e.invalidateSnapHover()
	e.baseImg = winapi.CropRGBA(e.baseImg, r)
	e.basePNG = nil
	e.rasterBmpOnBase = false
	dx, dy := -float32(r.Min.X), -float32(r.Min.Y)
	for i := range e.annotations {
		e.annotations[i].Translate(dx, dy)
	}
	e.hasCrop = false
	e.tool = canvas.ToolSelect
	e.rasterDirty = true
	e.fitPending = true
	e.SetToast(fmt.Sprintf("已裁剪为 %d × %d", r.Dx(), r.Dy()))
}

func (e *EditorState) applyCutout(band cutout.Band) {
	if e.baseImg == nil || !band.Valid {
		return
	}
	oldW, oldH := e.baseImg.Bounds().Dx(), e.baseImg.Bounds().Dy()
	e.pushUndo()
	spliced := cutout.Apply(e.baseImg, band, e.cutoutSeam, e.pxScale())
	if spliced == nil {
		if len(e.undoStack) > 0 {
			e.undoStack = e.undoStack[:len(e.undoStack)-1]
		}
		return
	}
	e.clearRedactCache()
	e.invalidateSnapHover()
	e.annotations = cutout.RemapAnnotations(e.annotations, 0, 0, band)
	e.baseImg = spliced
	e.basePNG = nil
	e.rasterBmpOnBase = false
	e.selectedIdx = -1
	e.rasterDirty = true
	newW, newH := spliced.Bounds().Dx(), spliced.Bounds().Dy()
	if !e.fitPending {
		e.panX += float32(oldW-newW) * 0.5 * e.zoom
		e.panY += float32(oldH-newH) * 0.5 * e.zoom
		e.clampViewport(e.lastViewW, e.lastViewH)
	}
	e.SetToast(fmt.Sprintf("已抽帧折叠为 %d × %d", newW, newH))
}

func (e *EditorState) docSize() (int, int) {
	if e.baseImg == nil {
		return 0, 0
	}
	return e.baseImg.Bounds().Dx(), e.baseImg.Bounds().Dy()
}

const (
	studioStagePadX          float32 = 32
	studioStageFitPadX       float32 = 48
	studioStagePadTop        float32 = 56
	studioStageCenterBottom  float32 = 128 // matches sub-ribbon height so fitted/small images stay centered without vertical jump
	studioStagePadBottomIdle float32 = 80  // clears 48px unified bottom console
	studioStagePadBottomSub  float32 = 128 // clears bottom console + 40px contextual ribbon
)

func (e *EditorState) activeStagePadTop() float32 {
	if len(e.stripFrames) >= 2 {
		return studioStagePadTop + 44
	}
	return studioStagePadTop
}

func (e *EditorState) activeStagePadBottom() float32 {
	if e.hasContextualControls() {
		return studioStagePadBottomSub
	}
	return studioStagePadBottomIdle
}

func (e *EditorState) safeStageCenter(viewW, viewH float32) (float32, float32) {
	padTop := e.activeStagePadTop()
	availH := max(float32(120), viewH-padTop-studioStageCenterBottom)
	return viewW * 0.5, padTop + availH*0.5
}

func (e *EditorState) viewportOverflow() (overX, overY bool) {
	dw, dh := e.docSize()
	if dw <= 0 || dh <= 0 || e.lastViewW <= 80 || e.lastViewH <= 140 {
		return false, false
	}
	availW := max(float32(120), e.lastViewW-studioStagePadX*2)
	availH := max(float32(120), e.lastViewH-e.activeStagePadTop()-e.activeStagePadBottom())
	return float32(dw)*e.zoom > availW+0.5, float32(dh)*e.zoom > availH+0.5
}

func (e *EditorState) canPanViewport() bool {
	ox, oy := e.viewportOverflow()
	return ox || oy
}

// clampViewport keeps small/fitted artwork centered in the clear optical stage (never drifting
// behind the top telemetry bar or bottom console) and bounds panned/zoomed artwork so every edge
// stays reachable without getting lost off-screen.
func (e *EditorState) clampViewport(viewW, viewH float32) {
	dw, dh := e.docSize()
	if dw <= 0 || dh <= 0 || viewW <= 80 || viewH <= 140 {
		return
	}
	docW := float32(dw) * e.zoom
	docH := float32(dh) * e.zoom

	availW := max(float32(120), viewW-studioStagePadX*2)
	if docW <= availW {
		e.panX = (viewW - docW) * 0.5
	} else {
		minPanX := viewW - studioStagePadX - docW
		maxPanX := studioStagePadX
		e.panX = clamp32(e.panX, minPanX, maxPanX)
	}

	padTop := e.activeStagePadTop()
	padBottom := e.activeStagePadBottom()
	availH := max(float32(120), viewH-padTop-padBottom)
	if docH <= availH {
		stableAvailH := max(float32(120), viewH-padTop-studioStageCenterBottom)
		centeredY := padTop + (stableAvailH-docH)*0.5
		minY := padTop
		maxY := max(minY, viewH-padBottom-docH)
		e.panY = clamp32(centeredY, minY, maxY)
	} else {
		minPanY := viewH - padBottom - docH
		maxPanY := padTop
		e.panY = clamp32(e.panY, minPanY, maxPanY)
	}
}

func (e *EditorState) fitToViewport(viewW, viewH float32) {
	dw, dh := e.docSize()
	if dw <= 0 || dh <= 0 || viewW <= 80 || viewH <= 140 {
		return
	}
	// Symmetric archival matting on left & right (no left rail!), slim 48px borderless top header,
	// and unified bottom command console + single contextual ribbon.
	padTop := e.activeStagePadTop()
	availW := max(float32(120), viewW-studioStageFitPadX*2)
	availH := max(float32(120), viewH-padTop-studioStageCenterBottom)

	// Tall long screenshots fit comfortably to width and align to the top so text stays crisp
	// and immediately readable instead of shrinking into a thin vertical strip.
	fitW := min(float32(1.0), availW/float32(dw))
	if float32(dh) > float32(dw)*2.0 && float32(dh)*fitW > availH*1.35 {
		z := clamp32(min(float32(1.0), (availW*0.72)/float32(dw)), 0.25, 1.0)
		e.zoom = z
		e.panX = (viewW - float32(dw)*z) * 0.5
		e.panY = padTop
		e.fitPending = false
		return
	}

	z := clamp32(min(availW/float32(dw), availH/float32(dh)), 0.15, 1.0)
	e.zoom = z
	e.panX = (viewW - float32(dw)*z) * 0.5
	e.panY = padTop + (availH-float32(dh)*z)*0.5
	e.fitPending = false
}

func (e *EditorState) zoomAround(viewX, viewY, factor float32) {
	oldZ := e.zoom
	newZ := clamp32(oldZ*factor, 0.15, 8.0)
	if math.Abs(float64(newZ-oldZ)) < 0.001 {
		return
	}
	anchorX, anchorY := viewX, viewY
	dw, dh := e.docSize()
	if dw > 0 && dh > 0 && e.lastViewW > 80 && e.lastViewH > 140 {
		docW := float32(dw) * oldZ
		docH := float32(dh) * oldZ
		insideDoc := viewX >= e.panX && viewX <= e.panX+docW && viewY >= e.panY && viewY <= e.panY+docH
		if !insideDoc {
			anchorX, anchorY = e.safeStageCenter(e.lastViewW, e.lastViewH)
		}
	}
	ratio := newZ / oldZ
	e.panX = anchorX - (anchorX-e.panX)*ratio
	e.panY = anchorY - (anchorY-e.panY)*ratio
	e.zoom = newZ
	e.clampViewport(e.lastViewW, e.lastViewH)
}

func (e *EditorState) zoomAroundCenter(factor float32) {
	cx, cy := e.safeStageCenter(e.lastViewW, e.lastViewH)
	e.zoomAround(cx, cy, factor)
}

// appleTokens ties Koma's light/dark modes directly to Koma's Optical Monolith palette.
type appleTokens struct {
	dark          bool
	glass         glasswork.Surface
	inks          glasswork.InkColors
	canvasBg      ui.Color
	dotColor      ui.Color
	textPrimary   ui.Color
	textSecondary ui.Color
	textTertiary  ui.Color
	accent        ui.Color
	ctaBg         ui.Color
	hoverFill     ui.Color
	hairline      ui.Color
	groupBg       ui.Color
	groupBorder   ui.Color
	scrim         ui.Color
}

func (e *EditorState) tokens() appleTokens {
	dark := e.app.IsDarkMode()
	kind := glasswork.KindLight
	g := glasswork.Light()
	if dark {
		kind = glasswork.KindDark
		g = glasswork.Dark()
	}
	g.Density, g.Floor, g.Blur = 0.35, 0, 3.6
	inks := kind.Inks()
	tk := appleTokens{
		dark:   dark,
		glass:  g,
		inks:   inks,
		accent: inks.Accent,
		ctaBg:  inks.CTABg,
	}
	if dark {
		tk.canvasBg = ui.Hex("#0B0B0D")
		tk.dotColor = ui.RGBA(255, 255, 255, 0.045)
		tk.textPrimary = ui.Hex("#F2F2F0")
		tk.textSecondary = ui.Hex("#8E8E93")
		tk.textTertiary = ui.Hex("#636366")
		tk.hoverFill = ui.RGBA(255, 255, 255, 0.085)
		tk.hairline = ui.RGBA(255, 255, 255, 0.08)
		tk.groupBg = ui.RGBA(255, 255, 255, 0.048)
		tk.groupBorder = ui.RGBA(255, 255, 255, 0.08)
		tk.scrim = ui.RGBA(0, 0, 0, 0.42)
		return tk
	}
	tk.canvasBg = ui.Hex("#F5F5F3")
	tk.dotColor = ui.RGBA(24, 24, 24, 0.05)
	tk.textPrimary = ui.Hex("#181818")
	tk.textSecondary = ui.Hex("#6A6A6A")
	tk.textTertiary = ui.Hex("#949490")
	tk.hoverFill = ui.RGBA(24, 24, 24, 0.055)
	tk.hairline = ui.RGBA(24, 24, 24, 0.08)
	tk.groupBg = ui.RGBA(255, 255, 255, 0.50)
	tk.groupBorder = ui.RGBA(255, 255, 255, 0.72)
	tk.scrim = ui.RGBA(18, 20, 26, 0.10)
	return tk
}

// View renders the full-bleed canvas with floating Glasswork liquid glass chrome.
func (e *EditorState) View(c *ui.Context) {
	if e.app.IsDarkMode() {
		c.SetTheme(e.app.applyThemeFont(ui.DarkTheme().WithAccent(glasswork.KindDark.Inks().CTABg)))
	} else {
		c.SetTheme(e.app.applyThemeFont(ui.LightTheme().WithAccent(glasswork.KindLight.Inks().CTABg)))
	}
	tk := e.tokens()
	e.drainPendingToast()
	e.drainPendingRedact()
	e.drainPendingLiveOCR()
	e.handleShortcuts(c)

	if e.baseImg != nil {
		e.rebuildCaches()
	}

	root := ui.Box(c.Key("studio-root")).Fill().Background(tk.canvasBg)
	root.ObserveInput(func(ev ui.InputEvent) {
		if e.baseImg != nil && e.eyedropperActive && !e.settingsOpen && !c.FocusTakesText() &&
			ev.Kind == ui.InputKeyDown && !ev.Repeat && (ev.Code == ui.CodeShiftLeft || ev.Code == ui.CodeShiftRight) {
			e.colorFmt = (e.colorFmt + 1) % 3
		}
	})
	if files := root.DroppedFiles(); len(files) > 0 {
		go e.app.LoadFilePath(files[0])
	}

	root.Children(func() {
		// Layer 1: Edge-to-edge Workspace (Wallpaper Home Stage OR Full-Bleed Archival Light-Table)
		if e.baseImg == nil {
			e.renderAppleHomeStage(c, tk)
		} else {
			e.renderCanvasViewport(c, tk)
			if e.liveOCR.Active && !e.liveOCR.tx.Active && !e.liveOCR.Loading && e.liveOCR.HasSelection() && !e.liveOCR.Dragging {
				e.renderStudioLiveOCRSelectionPill(c, tk)
			}
			if e.liveOCR.Active && e.liveOCR.tx.Active && !e.textEditing {
				e.renderStudioTranslateLens(c, tk)
			}
			if e.textEditing {
				e.renderStudioInlineTextEditor(c, tk)
			}
			if !e.liveOCR.Active && !e.textEditing && !e.drawing && !e.movingAnn && !e.isResizingAnn() && e.selectedAnn() != nil {
				e.renderStudioSelectionQuickPill(c, tk)
			}
		}

		// Layer 2: Top drag strip (sits BELOW top interactive controls so buttons
		// take all clicks first while empty top space drags the window natively!)
		tb := c.TitleBar()
		dragH := max(float32(48), tb.Height)
		ui.Box(c.Key("studio-titlebar-drag")).Absolute().Top(0).Left(0).Right(0).Height(dragH).DragWindow()

		// Layer 3: Borderless Architectural Top Header (navigation & optical telemetry only)
		e.renderFloatingTopChrome(c, tk)
		if len(e.stripFrames) >= 2 && e.baseImg != nil {
			e.renderStudioStripBar(c, tk)
		}

		// Layer 4: Unified Bottom Command Console (single gravity center for tools + properties + undo + export)
		//          + Quiet Unboxed Bottom-Right Utility Strip
		if e.baseImg != nil {
			e.renderStudioCommandConsole(c, tk)
			e.renderFloatingCornerPills(c, tk)
		} else {
			e.renderHomeCornerControls(c, tk)
		}

		// Layer 5: Floating Popovers & Contact Sheet Drawer
		if e.historyOpen {
			e.renderFloatingHistoryDrawer(c, tk)
		}
		if e.captureOpen && e.baseImg != nil {
			e.renderCaptureIntentPopover(c, tk)
		}
	})

	if e.settingsOpen {
		e.renderSettingsSheet(c, tk)
	}

	// Calm floating Glasswork Toast with liquid materialize enter/exit
	if e.toastMsg != "" && time.Now().Before(e.toastUntil) {
		ui.Overlay(c, func() {
			ui.Row(c.Key("glasswork-toast-wrap")).
				Absolute().Top(64).Left(0).Right(0).
				Justify(ui.Center).PassThrough().
				Children(func() {
					ui.Row(c.Key("glasswork-toast")).
						Padding(8, 16, 8, 14).Gap(7).
						Radius(20).
						Material(tk.glass).
						AlignItems(ui.Center).
						PassThrough().
						Transition(glasswork.PanelTransition(0, -12)).
						Children(func() {
							if e.toastHasSwatch {
								ui.Box(c).Size(12, 12).Radius(4).Background(e.toastSwatch).Border(1, tk.hairline).Shrink(0)
							} else {
								ui.Icon(c, icons.Check.Active).Size(16, 16).TextColor(tk.inks.Accent)
							}
							ui.Text(c, e.toastMsg).FontSize(12.5).FontWeight(600).TextColor(tk.textPrimary)
						})
				})
		})
		if rem := time.Until(e.toastUntil); rem > 0 {
			c.After(rem + 20*time.Millisecond)
		}
	}
}

func (e *EditorState) handleShortcuts(c *ui.Context) {
	// While recording a shortcut, let the focused recorder receive every keystroke.
	if e.recordingHotkey != "" || e.recordingLocalAction != "" {
		return
	}
	// While a Settings Liquid Glass Select popup is open, let it handle Escape / Arrow / Enter keys
	// without closing the Settings sheet underneath.
	if e.settingsOpen && e.anySettingsSelectOpen() {
		return
	}
	if matchPrimaryShortcut(c, ui.KeyComma) {
		if e.settingsOpen && e.settingsTab == settingsTabGeneral {
			e.CloseSettings()
		} else {
			e.OpenSettingsTab(settingsTabGeneral)
		}
		return
	}
	if c.Shortcut(0, ui.KeyF1) || matchPrimaryShortcut(c, ui.KeySlash) {
		if e.settingsOpen && e.settingsTab == settingsTabShortcuts {
			e.CloseSettings()
		} else {
			e.OpenSettingsTab(settingsTabShortcuts)
		}
		return
	}
	if c.Shortcut(0, ui.KeyEscape) {
		if e.eyedropperActive {
			e.cancelEyedropper()
			return
		}
		if e.textEditing {
			e.cancelTextEdit()
			return
		}
		if e.settingsOpen {
			e.CloseSettings()
			return
		}
		if e.liveOCR.Active {
			e.exitLiveOCR()
			return
		}
		if e.captureOpen {
			e.captureOpen = false
			return
		}
		if e.historyOpen {
			if e.rollStripMode {
				e.rollStripMode = false
				e.rollStripIDs = nil
				return
			}
			if strings.TrimSpace(e.rollQuery) != "" {
				e.rollQuery = ""
				e.rollSearchHandle.CancelFocus(c)
				return
			}
			e.rollSearchHandle.CancelFocus(c)
			e.historyOpen = false
			return
		}
		if e.cutoutDragging {
			e.cutoutDragging = false
			return
		}
		if e.hasCrop {
			e.hasCrop = false
			return
		}
		e.selectedIdx = -1
		return
	}
	if e.settingsOpen {
		return
	}

	if matchPrimaryShortcut(c, ui.KeyF) {
		e.captureOpen = false
		e.historyOpen = true
		e.pendingFocusRollSearch = true
		return
	}
	if e.baseImg != nil && !c.FocusTakesText() && e.app.MatchLocalShortcut(c, LocalActionOCR) {
		e.liveOCRSkipAutoCopy = false
		e.toggleLiveOCR()
		return
	}
	if e.baseImg != nil && !c.FocusTakesText() && e.app.MatchLocalShortcut(c, LocalActionTranslate) {
		e.toggleLiveTranslate()
		return
	}
	if e.liveOCR.Active && e.liveOCR.tx.Active && !c.FocusTakesText() {
		if (matchPrimaryShortcut(c, ui.KeyC) || c.Shortcut(0, ui.KeyEnter)) && e.liveOCR.tx.HasTranslatedText() {
			e.copyLiveTranslateText()
			return
		}
		if e.app.MatchLocalShortcut(c, LocalActionPin) && e.liveOCR.tx.HasTranslatedText() {
			e.pinLiveTranslate()
			return
		}
	}
	if e.liveOCR.Active && !e.liveOCR.tx.Active && !c.FocusTakesText() {
		if matchPrimaryShortcut(c, ui.KeyA) && !e.liveOCR.Loading {
			e.liveOCR.SelectAll()
			return
		}
		if (matchPrimaryShortcut(c, ui.KeyC) || c.Shortcut(0, ui.KeyEnter)) && !e.liveOCR.Loading && e.liveOCR.HasText() {
			e.copyLiveOCRText()
			return
		}
	}
	if matchPrimaryShortcut(c, ui.KeyC) && !c.FocusTakesText() {
		e.copyComposite()
		return
	}
	if matchPrimaryShortcut(c, ui.KeyV) && !c.FocusTakesText() {
		e.app.PasteFromClipboard()
		return
	}
	if matchPrimaryShortcut(c, ui.KeyS) {
		e.saveComposite()
		return
	}
	if matchPrimaryShortcut(c, ui.KeyO) {
		e.app.OpenImageFromDisk()
		return
	}
	if !c.FocusTakesText() && e.app.MatchLocalShortcut(c, LocalActionPin) {
		e.pinComposite()
		return
	}
	if matchPrimaryShortcut(c, ui.KeyZ) && !c.FocusTakesText() {
		e.undo()
		return
	}
	if matchRedoShortcut(c) && !c.FocusTakesText() {
		e.redo()
		return
	}
	if matchPrimaryShortcut(c, ui.Key0) && e.baseImg != nil {
		e.fitPending = true
		return
	}
	if matchPrimaryShortcut(c, ui.Key1) && e.baseImg != nil {
		e.resetZoomActual()
		return
	}
	if matchPrimaryShortcut(c, ui.KeyEqual) && e.baseImg != nil {
		e.zoomAroundCenter(1.25)
		return
	}
	if matchPrimaryShortcut(c, ui.KeyMinus) && e.baseImg != nil {
		e.zoomAroundCenter(1.0 / 1.25)
		return
	}

	if c.FocusTakesText() || e.baseImg == nil {
		return
	}

	if e.tool == canvas.ToolCrop && e.hasCrop && c.Shortcut(0, ui.KeyEnter) {
		e.applyCrop()
		return
	}
	if matchPrimaryShortcut(c, ui.KeyD) && e.selectedAnn() != nil {
		e.duplicateSelectedAnn(16, 16)
		return
	}
	if e.eyedropperActive && e.hoverValid && c.Shortcut(0, ui.KeyC) {
		colStr := FormatPickedColor(e.hoverR, e.hoverG, e.hoverB, e.colorFmt)
		e.app.writeClipboardText(colStr)
		e.SetToastColor("已复制色值 "+colStr, ui.RGB(e.hoverR, e.hoverG, e.hoverB))
		return
	}
	if c.Shortcut(0, ui.KeyI) && !e.liveOCR.Active && (e.tool != canvas.ToolSelect || e.selectedAnn() != nil) && e.tool != canvas.ToolCrop && e.tool != canvas.ToolCutout {
		e.toggleEyedropper()
		return
	}
	if (c.Shortcut(0, ui.KeyDelete) || c.Shortcut(0, ui.KeyBackspace)) && e.selectedAnn() != nil {
		e.deleteAnnotationAt(e.selectedIdx)
		return
	}

	if ann := e.selectedAnn(); ann != nil {
		for _, d := range arrowNudgeDirs {
			if c.Shortcut(0, d.key) {
				e.pushUndo()
				ann.Translate(float32(d.dx), float32(d.dy))
				e.rasterDirty = true
				return
			}
			if c.Shortcut(ui.Shift, d.key) {
				e.pushUndo()
				ann.Translate(float32(d.dx*10), float32(d.dy*10))
				e.rasterDirty = true
				return
			}
		}
	}

	if c.Shortcut(0, ui.KeyBracketLeft) {
		e.stepActiveSize(e.tool, -1)
		return
	}
	if c.Shortcut(0, ui.KeyBracketRight) {
		e.stepActiveSize(e.tool, 1)
		return
	}
	if e.app.MatchLocalShortcut(c, LocalActionSmartRedact) {
		e.commitTextEdit()
		e.triggerSmartRedact()
		return
	}
	if c.Shortcut(0, ui.KeyB) {
		e.selectTool(canvas.ToolPixelate)
		e.mosaicStyle = canvas.MosaicBlur
		return
	}
	for _, item := range editorToolKeys {
		if c.Shortcut(0, item.key) {
			e.toggleTool(item.tool)
			return
		}
	}
}

func (e *EditorState) resetZoomActual() {
	e.zoom = 1.0
	dw, dh := e.docSize()
	cx, cy := e.safeStageCenter(e.lastViewW, e.lastViewH)
	e.panX = cx - float32(dw)*0.5
	e.panY = cy - float32(dh)*0.5
	e.clampViewport(e.lastViewW, e.lastViewH)
}

var arrowNudgeDirs = []struct {
	key    ui.Key
	dx, dy int
}{
	{ui.KeyLeft, -1, 0},
	{ui.KeyRight, 1, 0},
	{ui.KeyUp, 0, -1},
	{ui.KeyDown, 0, 1},
}

var editorToolKeys = []struct {
	key  ui.Key
	tool canvas.Tool
}{
	{ui.KeyV, canvas.ToolSelect},
	{ui.KeyA, canvas.ToolArrow},
	{ui.KeyL, canvas.ToolLine},
	{ui.KeyR, canvas.ToolRect},
	{ui.KeyO, canvas.ToolEllipse},
	{ui.KeyP, canvas.ToolPen},
	{ui.KeyH, canvas.ToolHighlighter},
	{ui.KeyT, canvas.ToolText},
	{ui.KeyN, canvas.ToolCounter},
	{ui.KeyX, canvas.ToolPixelate},
	{ui.KeyS, canvas.ToolSpotlight},
	{ui.KeyZ, canvas.ToolLoupe},
	{ui.KeyM, canvas.ToolMeasure},
	{ui.KeyC, canvas.ToolCrop},
	{ui.KeyK, canvas.ToolCutout},
}
