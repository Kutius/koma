package app

import (
	"context"
	"errors"
	"fmt"
	"image"
	"math"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"koma/internal/canvas"
	"koma/internal/glasswork"
	"koma/internal/icons"
	"koma/internal/ocr"
	"koma/internal/plugin"
	"koma/internal/winapi"
)

// EditorState holds all state for Koma's Glasswork Liquid Glass Companion Studio.
type EditorState struct {
	app *App

	title   string
	baseImg *image.RGBA
	basePNG []byte // compressed backing copy so ParkForTray drops uncompressed RGBA cleanly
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
	pluginMenuOpen      bool

	panning  bool
	panLastX float32
	panLastY float32

	hasCrop        bool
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
	hoverImgX   int
	hoverImgY   int
	hoverR      uint8
	hoverG      uint8
	hoverB      uint8
	liveMeasure winapi.MeasureResult
	lastMeasX   int
	lastMeasY   int

	historyOpen            bool
	settingsOpen           bool
	settingsTab            settingsTab
	settingsHasCrashLog    bool
	openAtLoginToggle      bool
	autoCheckUpdatesToggle bool
	quickSaveToggle        bool
	persistHistoryToggle   bool
	themeChoice            ThemeMode
	themeChoiceSynced      ThemeMode
	themeSelectOpen        bool
	formatChoice            string
	formatChoiceSynced      string
	formatSelectOpen        bool
	winStyleChoice          WindowCaptureStyle
	winStyleSynced          WindowCaptureStyle
	winStyleSelectOpen      bool
	ocrEngineChoice         ocr.Engine
	ocrEngineSynced         ocr.Engine
	ocrEngineSelectOpen     bool
	ocrAutoCopyToggle       bool
	redactKeywordsInput     string
	recordingHotkey         HotkeyAction
	recordingLocalAction    LocalAction
	settingsErr             string
	pluginsPageOpen         bool
	pluginsTab              string // "discover" or "installed"
	pluginsFilterEnabled    bool
	pluginsPageErr          string
	selectedPluginID        string
	confirmDeletePluginID   string
	pluginConsentPendingID  string
	pluginSearchQuery       string
	pluginSlotFilter        string
	pluginInstallSpec       string
	pluginMirrorBuf         bool
	pluginUIMu              sync.Mutex
	pluginBusyIDs           map[string]string
	pluginCheckingUpdates   bool
	pluginTestRunningID     string
	pluginTestFeedback      map[string]string
	pluginTestFeedbackErr   map[string]bool
	pluginToggleBuf         map[string]*bool
	pluginFieldDrafts       map[string]*string
	pluginBoolDrafts        map[string]*bool
	hotkeyRecHandles        []ui.Handle
	localRecHandles         []ui.Handle
	toastMsg                string
	toastUntil             time.Time
	brandBmp               *ui.Bitmap
}

// NewEditorState creates an initialized Glasswork Liquid Glass Studio editor.
func NewEditorState(a *App) *EditorState {
	brandBmp, _ := ui.DecodeBitmap(icons.AppIconPNG(128))
	e := &EditorState{
		app:              a,
		tool:             canvas.ToolArrow,
		measureSens:      28,
		zoom:             1.0,
		lastMeasX:        -1,
		lastMeasY:        -1,
		hotkeyRecHandles: make([]ui.Handle, len(hotkeyOrder)),
		localRecHandles:  make([]ui.Handle, len(localActionOrder)),
		brandBmp:         brandBmp,
	}
	e.annotSession = newAnnotSession(36, e.pushUndo, func() { e.rasterDirty = true })
	return e
}

// ActiveTool exposes the selected tool for automated testing.
func (e *EditorState) ActiveTool() canvas.Tool { return e.tool }

// Annotations returns a deep copy of the active editor annotations (used by tests).
func (e *EditorState) Annotations() []canvas.Annotation {
	return canvas.CloneAnnotations(e.annotations)
}

// SelectedIdx returns the index of the currently selected annotation, or -1.
func (e *EditorState) SelectedIdx() int { return e.selectedIdx }

// TextEditing reports whether Studio's inline canvas text editor is open.
func (e *EditorState) TextEditing() bool { return e.textEditing }

func (e *EditorState) selectTool(t canvas.Tool) {
	e.commitTextEdit()
	e.exitLiveOCR()
	e.cancelEyedropper()
	e.resetResizeState()
	e.tool = t
	if t != canvas.ToolSelect {
		e.setSelectedAnnotation(-1)
	}
}

func (e *EditorState) beginInlineTextEdit(idx int) {
	if e.annotSession.beginInlineTextEdit(idx) {
		e.tool = canvas.ToolText
	}
}

// MosaicStyle returns the active mosaic visual style.
func (e *EditorState) MosaicStyle() canvas.MosaicStyle { return e.mosaicStyle }

// SetMosaicStyle updates the active mosaic visual style.
func (e *EditorState) SetMosaicStyle(s canvas.MosaicStyle) { e.mosaicStyle = s }

// ApplyOCRWordsForTest injects recognized OCR words and runs smart redaction synchronously (used by tests).
func (e *EditorState) ApplyOCRWordsForTest(words []winapi.OCRWord) int {
	if e.baseImg == nil {
		return 0
	}
	return e.applyAndCache(e.app, e.baseImg, words, e.baseImg.Bounds(), e.tool, e.mosaicStyle, int(math.Round(e.blockSize)), &e.annotSession)
}

// LiveOCRActive reports whether Studio's in-place Live Text OCR mode is active.
func (e *EditorState) LiveOCRActive() bool { return e.liveOCR.Active }

// LiveOCRSelectedText returns the currently selected Live Text OCR snippet in Studio.
func (e *EditorState) LiveOCRSelectedText() string { return e.liveOCR.SelectedText() }

// ApplyLiveOCRResultForTest enters Studio Live Text OCR mode with synthetic results for headless UI tests.
func (e *EditorState) ApplyLiveOCRResultForTest(res winapi.OCRResult) {
	if e.baseImg == nil {
		return
	}
	eng := ocr.EngineSystem
	if e.app != nil {
		eng = e.app.OCREngine()
	}
	b := e.baseImg.Bounds()
	e.liveOCR.CacheResult(res, eng, b)
	e.cacheSmartRedactWords(e.baseImg, res.Words, b)
	e.liveOCR.SetResult(res, eng, image.Point{}, e.baseImg, b)
}

// LoadImage replaces the active document with an independent copy of img and fits it cleanly to viewport.
func (e *EditorState) LoadImage(img *image.RGBA, title string) {
	if img == nil {
		return
	}
	e.loadOwnedImage(canvas.CloneRGBA(img), nil, title)
}

func (e *EditorState) clearRedactCache() {
	e.clearSmartRedact()
	e.liveOCR.Reset()
}

func (e *EditorState) toggleLiveOCR() {
	if e.baseImg == nil {
		return
	}
	e.commitTextEdit()
	if e.liveOCR.Active {
		e.exitLiveOCR()
		return
	}
	e.selectedIdx = -1
	eng := ocr.EngineSystem
	if e.app != nil {
		eng = e.app.OCREngine()
	}
	e.startLiveOCR(eng, false)
}

func (e *EditorState) exitLiveOCR() {
	e.liveOCRSkipAutoCopy = false
	e.liveOCR.Exit()
}

func (e *EditorState) startLiveOCR(eng ocr.Engine, force bool) {
	if e.baseImg == nil {
		return
	}
	appRef := e.app
	if e.liveOCR.StartAsync(appRef, e.baseImg, e.baseImg.Bounds(), eng, force, func() {
		if appRef != nil {
			appRef.invalidateEditor()
		}
	}) {
		e.maybeAutoCopyLiveOCR()
	}
}

func (e *EditorState) drainPendingLiveOCR() {
	if e.liveOCR.Drain(e.baseImg, func(res winapi.OCRResult, region image.Rectangle) {
		e.cacheSmartRedactWords(e.baseImg, res.Words, region)
	}) {
		e.maybeAutoCopyLiveOCR()
	}
}

func (e *EditorState) maybeAutoCopyLiveOCR() {
	if e.liveOCRSkipAutoCopy || !e.liveOCR.Active || e.liveOCR.Loading || !e.liveOCR.HasText() {
		return
	}
	if e.app == nil || !e.app.OCRAutoCopy() {
		return
	}
	e.copyLiveOCRTextOpts(true)
}

func (e *EditorState) copyLiveOCRText() {
	e.copyLiveOCRTextOpts(false)
}

func (e *EditorState) copyLiveOCRTextOpts(autoCopy bool) {
	txt, _ := e.liveOCR.TextForCopy()
	if strings.TrimSpace(txt) == "" {
		return
	}
	if e.app != nil {
		e.app.writeClipboardText(txt)
	} else {
		mygo.Clipboard.WriteText(txt)
	}
	n := len([]rune(txt))
	if autoCopy {
		e.SetToast(fmt.Sprintf("已识别并复制 %d 字到剪贴板", n))
	} else {
		e.SetToast(fmt.Sprintf("已复制 %d 字到剪贴板", n))
	}
}

func (e *EditorState) openLiveOCRURL(u string) {
	if u == "" {
		return
	}
	if err := mygo.Shell.OpenExternal(u); err != nil {
		if e.app != nil {
			e.app.writeClipboardText(u)
		} else {
			mygo.Clipboard.WriteText(u)
		}
		e.SetToast("打开链接失败，已复制链接")
		return
	}
	e.SetToast("已打开链接")
}

func (e *EditorState) redactLiveOCRSelection() {
	if e.baseImg == nil {
		return
	}
	rects := e.liveOCR.SelectedRectsPx()
	if n := e.redactPixelRects(rects, e.baseImg.Bounds()); n > 0 {
		e.exitLiveOCR()
		e.tool = canvas.ToolPixelate
		e.SetToast(fmt.Sprintf("已打码 %d 处", n))
	}
}

// DeliverLiveOCRResultForTest injects a finished async Studio OCR job so headless tests
// exercise the real production completion & auto-copy path.
func (e *EditorState) DeliverLiveOCRResultForTest(res winapi.OCRResult, errMsg string) {
	if e.baseImg == nil {
		return
	}
	eng := ocr.EngineSystem
	if e.app != nil {
		eng = e.app.OCREngine()
	}
	if !e.liveOCR.Active {
		e.liveOCR.BeginLoading(eng, false)
	}
	e.liveOCR.mu.Lock()
	e.liveOCR.gen++
	gen := e.liveOCR.gen
	e.liveOCR.pending = &pendingLiveOCRJob{
		gen:    gen,
		region: e.baseImg.Bounds(),
		res:    res,
		eng:    eng,
		errMsg: errMsg,
	}
	e.liveOCR.mu.Unlock()
}

func (e *EditorState) openLiveOCRTextWindow() {
	if e.app == nil {
		return
	}
	txt, lines, eng := e.liveOCR.AllText(), e.liveOCR.LineCount(), e.liveOCR.Engine
	comp := e.ExportComposite()
	if strings.TrimSpace(txt) != "" {
		e.app.OpenOCRTextWindow(comp, txt, lines, eng)
		return
	}
	if comp != nil {
		e.app.RecognizeTextFromImage(comp)
	}
}

func (e *EditorState) drainPendingRedact() {
	if msg, ok := e.drainSmartRedact(e.app, e.baseImg, &e.annotSession, &e.liveOCR,
		"未检测到敏感信息 · 单击文字可精准打码", "已智能打码 %d 处敏感信息"); ok {
		e.SetToast(msg)
	}
}

func (e *EditorState) triggerSmartRedact() {
	if e.baseImg == nil {
		return
	}
	e.exitLiveOCR()
	kind := e.tool
	if kind != canvas.ToolBlur {
		kind = canvas.ToolPixelate
		e.tool = canvas.ToolPixelate
	}
	appRef := e.app
	if msg, ok := e.startSmartRedact(appRef, e.baseImg, e.baseImg.Bounds(), kind, e.mosaicStyle,
		int(math.Round(e.blockSize)), &e.annotSession,
		"已智能打码 %d 处敏感信息", "未发现新的敏感信息 · 单击文字可精准打码",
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
	e.rasterImg = nil
	e.rasterBmpOnBase = false
	e.rasterDirty = true
	e.undoStack = nil
	e.redoStack = nil
	e.selectedIdx = -1
	e.drawing = false
	e.hasCrop = false
	if clearAnnotations {
		e.annotations = nil
		e.nextCounter = 1
	}
}

// loadOwnedImage takes ownership of an already-fresh *image.RGBA without cloning it a second time.
func (e *EditorState) loadOwnedImage(img *image.RGBA, pngBytes []byte, title string) {
	if img == nil {
		return
	}
	e.cancelTextEdit()
	e.ClosePluginsPage()
	e.resetDocumentState(true)
	e.title = title
	e.baseImg = img
	e.basePNG = pngBytes
	e.fitPending = true
	e.lastMeasX, e.lastMeasY = -1, -1
	e.rebuildCaches()
}

// ClearDocument releases active document buffers when returning to Home stage.
func (e *EditorState) ClearDocument() {
	e.cancelTextEdit()
	e.ClosePluginsPage()
	e.resetDocumentState(true)
	e.baseImg = nil
	e.basePNG = nil
	e.rasterBmp = nil
	reclaimMemoryAsync()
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
	e.resetDocumentState(false)
	e.baseImg = nil
	e.rasterBmp = nil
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
	e.toastUntil = time.Now().Add(2200 * time.Millisecond)
}

func (e *EditorState) pushUndo() {
	if e.baseImg == nil {
		return
	}
	// Share the immutable baseImg pointer (only applyCrop allocates a new image)
	// so drawing annotations never duplicates 15–35 MB of RGBA pixels per step!
	snap := canvas.Snapshot{
		Image:       e.baseImg,
		Annotations: canvas.CloneAnnotations(e.annotations),
		NextCounter: e.nextCounter,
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
	})
	snap := (*from)[len(*from)-1]
	*from = (*from)[:len(*from)-1]
	if snap.Image != e.baseImg {
		e.basePNG = nil
		e.rasterBmpOnBase = false
	}
	e.baseImg = snap.Image
	e.annotations = snap.Annotations
	e.nextCounter = snap.NextCounter
	e.selectedIdx = -1
	e.rasterDirty = true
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

// ExportComposite returns the final export-ready image with raster effects and vector annotations.
func (e *EditorState) ExportComposite() *image.RGBA {
	e.commitTextEdit()
	base := e.baseImg
	if base == nil && len(e.basePNG) > 0 {
		base = decodeImageRGBA(e.basePNG)
	}
	if base == nil {
		return nil
	}
	return canvas.RenderComposite(base, e.annotations)
}

func (e *EditorState) runStudioPlugin(pl plugin.InstalledPlugin, slot plugin.Slot) {
	if e.app == nil {
		return
	}
	e.commitTextEdit()
	comp := e.ExportComposite()
	ocrText := e.liveOCR.AllText()
	selText := e.liveOCR.SelectedText()
	e.pluginMenuOpen = false
	appRef := e.app
	timeout := time.Duration(pl.Manifest.EffectiveTimeoutMS())*time.Millisecond + 5*time.Second
	useCardTransition := slot == plugin.SlotLiveOCRAction || slot == plugin.SlotOverlayAction
	ctx, seq := appRef.beginPluginRun(pl.Manifest.ID, pl.Manifest.Name, timeout, false)
	if useCardTransition {
		preview := strings.TrimSpace(selText)
		if preview == "" {
			preview = strings.TrimSpace(ocrText)
		}
		appRef.OpenPluginLoadingCard(pl.Manifest.Name, preview, time.Now(), appRef.CancelActivePluginRun)
	}
	go func() {
		res, err := appRef.InvokePlugin(ctx, pl.Manifest.ID, slot, comp, ocrText, selText)
		appRef.endPluginRun(seq)
		if err != nil {
			if errors.Is(err, context.Canceled) {
				appRef.ClosePluginLoadingCardIfIdle()
				return
			}
			if useCardTransition {
				appRef.OpenPluginResultCard(pl.Manifest.Name, "", "运行失败："+err.Error())
			} else {
				appRef.NotifyToast("插件「" + pl.Manifest.Name + "」失败：" + err.Error())
			}
			return
		}
		if res.ReplaceImagePath != "" {
			if raw, readErr := os.ReadFile(res.ReplaceImagePath); readErr == nil && len(raw) > 0 {
				if img := decodeImageRGBA(raw); img != nil {
					appRef.AddHistoryEntryWithPNG(img, raw, pl.Manifest.Name)
					appRef.OpenImageInEditorWithAnnotations(img, nil, pl.Manifest.Name)
				}
			}
		}
		appRef.ApplyPluginResult(res)
	}()
}

func (e *EditorState) copyComposite() {
	comp := e.ExportComposite()
	if comp == nil {
		e.SetToast("当前没有可复制的截图")
		return
	}
	pngBytes, err := canvas.EncodePNG(comp)
	if err != nil {
		e.SetToast("图片编码失败")
		return
	}
	if err := mygo.Clipboard.WriteImage(pngBytes); err != nil {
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
	e.app.mu.Lock()
	parent := e.app.editorWin
	e.app.mu.Unlock()
	go e.app.SaveImagePreferred(comp, nil, parent)
}

func (e *EditorState) pinComposite() {
	comp := e.ExportComposite()
	if comp == nil {
		return
	}
	e.app.OpenPin(comp, 0, 0, 0)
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

func (e *EditorState) docSize() (int, int) {
	if e.baseImg == nil {
		return 0, 0
	}
	return e.baseImg.Bounds().Dx(), e.baseImg.Bounds().Dy()
}

func (e *EditorState) fitToViewport(viewW, viewH float32) {
	dw, dh := e.docSize()
	if dw <= 0 || dh <= 0 || viewW <= 80 || viewH <= 140 {
		return
	}
	const padX, padTop, padBottom = float32(64), float32(76), float32(126)
	availW := max(float32(120), viewW-padX*2)
	availH := max(float32(120), viewH-padTop-padBottom)

	// Tall long screenshots fit comfortably to width and align to the top so text stays crisp
	// and immediately readable instead of shrinking into a thin vertical strip.
	fitW := min(float32(1.0), availW/float32(dw))
	if float32(dh) > float32(dw)*2.0 && float32(dh)*fitW > availH*1.35 {
		z := clamp32(min(float32(1.0), (availW*0.72)/float32(dw)), 0.25, 1.0)
		e.zoom = z
		e.panX = (viewW - float32(dw)*z) * 0.5
		e.panY = padTop + 16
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
	ratio := newZ / oldZ
	e.panX = viewX - (viewX-e.panX)*ratio
	e.panY = viewY - (viewY-e.panY)*ratio
	e.zoom = newZ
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
	ctaFg         ui.Color
	ctaKeyBg      ui.Color
	ctaKeyBorder  ui.Color
	hoverFill     ui.Color
	hairline      ui.Color
	cardBg        ui.Color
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
		dark:         dark,
		glass:        g,
		inks:         inks,
		accent:       inks.Accent,
		ctaBg:        inks.CTABg,
		ctaFg:        inks.CTAFg,
		ctaKeyBg:     ui.RGBA(255, 255, 255, 0.18),
		ctaKeyBorder: ui.RGBA(255, 255, 255, 0.28),
	}
	if dark {
		tk.canvasBg = ui.Hex("#09090B")
		tk.dotColor = ui.RGBA(255, 255, 255, 0.055)
		tk.textPrimary = ui.Hex("#F4F3EF")
		tk.textSecondary = ui.Hex("#9E9D98")
		tk.textTertiary = ui.Hex("#6F6E6A")
		tk.hoverFill = ui.RGBA(255, 255, 255, 0.095)
		tk.hairline = ui.RGBA(255, 255, 255, 0.12)
		tk.cardBg = ui.Hex("#171921")
		tk.groupBg = ui.RGBA(255, 255, 255, 0.062)
		tk.groupBorder = ui.RGBA(255, 255, 255, 0.125)
		tk.scrim = ui.RGBA(0, 0, 0, 0.34)
		return tk
	}
	tk.canvasBg = ui.Hex("#F4F3EE")
	tk.dotColor = ui.RGBA(20, 19, 16, 0.065)
	tk.textPrimary = ui.Hex("#141413")
	tk.textSecondary = ui.Hex("#64635E")
	tk.textTertiary = ui.Hex("#8C8A83")
	tk.hoverFill = ui.RGBA(20, 19, 16, 0.055)
	tk.hairline = ui.RGBA(20, 19, 16, 0.09)
	tk.cardBg = ui.Hex("#FFFFFF")
	tk.groupBg = ui.RGBA(255, 255, 255, 0.50)
	tk.groupBorder = ui.RGBA(255, 255, 255, 0.72)
	tk.scrim = ui.RGBA(18, 20, 26, 0.10)
	return tk
}

// View renders the full-bleed canvas with floating Glasswork liquid glass chrome.
func (e *EditorState) View(c *ui.Context) {
	if e.app.IsDarkMode() {
		c.SetTheme(ui.DarkTheme().WithAccent(glasswork.KindDark.Inks().CTABg))
	} else {
		c.SetTheme(ui.LightTheme().WithAccent(glasswork.KindLight.Inks().CTABg))
	}
	tk := e.tokens()
	e.drainPendingRedact()
	e.drainPendingLiveOCR()
	e.handleShortcuts(c)

	if e.baseImg != nil {
		e.rebuildCaches()
	}

	root := ui.Box(c).Fill().Background(tk.canvasBg)
	if files := root.DroppedFiles(); len(files) > 0 {
		if e.pluginsPageOpen {
			e.triggerPluginInstall("manual", files[0], files[0])
		} else {
			go e.app.LoadFilePath(files[0])
		}
	}

	root.Children(func() {
		// Layer 1: Edge-to-edge Workspace (Plugins Stage OR Wallpaper Home Stage OR Full-Bleed Canvas)
		if e.pluginsPageOpen {
			e.renderPluginsPage(c, tk)
		} else if e.baseImg == nil {
			e.renderAppleHomeStage(c, tk)
		} else {
			e.renderCanvasViewport(c, tk)
			if e.liveOCR.Active && !e.liveOCR.Loading && e.liveOCR.HasSelection() && !e.liveOCR.Dragging {
				e.renderStudioLiveOCRSelectionPill(c, tk)
			}
			if e.textEditing {
				e.renderStudioInlineTextEditor(c, tk)
			}
		}

		// Layer 2: Top drag strip (sits BELOW the top glass capsules so capsule buttons
		// take all clicks first while empty middle top space drags the window cleanly!)
		tb := c.TitleBar()
		dragH := max(float32(46), tb.Height)
		ui.Box(c).Absolute().Top(0).Left(0).Right(0).Height(dragH).DragWindow()

		// Layer 3: Floating Glasswork Top Header Capsules
		e.renderFloatingTopChrome(c, tk)

		// Layer 4: Floating Glasswork History Drawer (left)
		if e.historyOpen {
			e.renderFloatingHistoryDrawer(c, tk)
		}

		// Layer 5: Floating Glasswork Bottom Tool Dock + Corner Pills
		if e.baseImg != nil && !e.pluginsPageOpen {
			e.renderFloatingBottomDock(c, tk)
			e.renderFloatingCornerPills(c, tk)
		} else {
			e.renderHomeCornerControls(c, tk)
		}
	})

	if e.settingsOpen {
		e.renderSettingsSheet(c, tk)
	}

	// Persistent live plugin progress capsule when an AI / remote plugin is running
	// (keeps Studio & Home visibly responsive until completion or explicit cancellation).
	_, runName, runStarted, pluginRunning := e.app.ActivePluginRun()
	if pluginRunning && !e.pluginsPageOpen {
		elapsed := time.Since(runStarted)
		if elapsed < 0 {
			elapsed = 0
		}
		reduceMotion := c.Preferences().ReduceMotion
		ui.Overlay(c, func() {
			ui.Row(c).
				Absolute().Top(64).Left(0).Right(0).
				Justify(ui.Center).PassThrough().
				Children(func() {
					pill := ui.Row(c.Key("glasswork-plugin-busy")).
						Padding(7, 10, 7, 14).Gap(8).
						Radius(20).
						Material(tk.glass).
						AlignItems(ui.Center).
						Transition(glasswork.PanelTransition(0, -10))
					pill.Clicked()
					pill.Children(func() {
						drawOpticalSpinnerDot(c, tk.inks.Accent, elapsed, reduceMotion)
						ui.Text(c, fmt.Sprintf("正在等待「%s」响应 · %.1fs", runName, elapsed.Seconds())).
							FontSize(12.5).FontWeight(600).TextColor(tk.textPrimary).SingleLine()
						cancelBtn := ui.Box(c.Key("glasswork-plugin-cancel")).
							Height(22).Padding(0, 8, 0, 8).Radius(11).Center().
							Role(ui.RoleButton).Label("取消当前插件运行").
							Cursor(ui.CursorPointer).Tooltip("立即中止等待")
						fg := tk.textSecondary
						if cancelBtn.Hovered() {
							cancelBtn.Background(tk.inks.DangerFill)
							fg = tk.inks.Danger
						} else {
							cancelBtn.Background(tk.hoverFill)
						}
						cancelBtn.Children(func() {
							ui.Text(c, "取消").FontSize(11).FontWeight(600).TextColor(fg)
						})
						if cancelBtn.Clicked() {
							e.app.CancelActivePluginRun()
						}
					})
				})
		})
		if reduceMotion {
			c.After(500 * time.Millisecond)
		} else {
			c.After(100 * time.Millisecond)
		}
	} else if e.toastMsg != "" && time.Now().Before(e.toastUntil) {
		// Calm floating Glasswork Toast with liquid materialize enter/exit
		toastTop := float32(64)
		if e.pluginsPageOpen {
			toastTop = 12
		}
		ui.Overlay(c, func() {
			ui.Row(c).
				Absolute().Top(toastTop).Left(0).Right(0).
				Justify(ui.Center).PassThrough().
				Children(func() {
					ui.Row(c.Key("glasswork-toast")).
						Padding(8, 16, 8, 14).Gap(7).
						Radius(20).
						Material(tk.glass).
						AlignItems(ui.Center).
						Transition(glasswork.PanelTransition(0, -12)).
						Children(func() {
							ui.Icon(c, icons.Check.Active).Size(16, 16).TextColor(tk.inks.Accent)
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
	if c.Shortcut(ui.Ctrl, ui.KeyComma) {
		if e.settingsOpen && e.settingsTab == settingsTabGeneral {
			e.CloseSettings()
		} else {
			e.OpenSettingsTab(settingsTabGeneral)
		}
		return
	}
	if c.Shortcut(0, ui.KeyF1) {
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
		if e.liveOCR.Active {
			e.exitLiveOCR()
			return
		}
		if e.settingsOpen {
			e.CloseSettings()
			return
		}
		if e.pluginsPageOpen {
			if strings.TrimSpace(e.pluginSearchQuery) != "" {
				e.pluginSearchQuery = ""
				return
			}
			e.ClosePluginsPage()
			return
		}
		if e.historyOpen {
			e.historyOpen = false
			return
		}
		if e.hasCrop {
			e.hasCrop = false
			return
		}
		e.selectedIdx = -1
		return
	}
	if e.settingsOpen || e.pluginsPageOpen {
		return
	}

	if e.baseImg != nil && !c.FocusTakesText() && e.app.MatchLocalShortcut(c, LocalActionOCR) {
		e.liveOCRSkipAutoCopy = false
		e.toggleLiveOCR()
		return
	}
	if e.liveOCR.Active && !c.FocusTakesText() {
		if c.Shortcut(ui.Ctrl, ui.KeyA) && !e.liveOCR.Loading {
			e.liveOCR.SelectAll()
			return
		}
		if (c.Shortcut(ui.Ctrl, ui.KeyC) || c.Shortcut(0, ui.KeyEnter)) && !e.liveOCR.Loading && e.liveOCR.HasText() {
			e.copyLiveOCRText()
			return
		}
	}
	if c.Shortcut(ui.Ctrl, ui.KeyC) && !c.FocusTakesText() {
		e.copyComposite()
		return
	}
	if c.Shortcut(ui.Ctrl, ui.KeyV) && !c.FocusTakesText() {
		e.app.PasteFromClipboard()
		return
	}
	if c.Shortcut(ui.Ctrl, ui.KeyS) {
		e.saveComposite()
		return
	}
	if c.Shortcut(ui.Ctrl, ui.KeyO) {
		e.app.OpenImageFromDisk()
		return
	}
	if !c.FocusTakesText() && (e.app.MatchLocalShortcut(c, LocalActionPin) || (e.app.LocalShortcut(LocalActionPin) == DefaultLocalPin && c.Shortcut(ui.Ctrl, ui.KeyP))) {
		e.pinComposite()
		return
	}
	if c.Shortcut(ui.Ctrl, ui.KeyZ) && !c.FocusTakesText() {
		e.undo()
		return
	}
	if (c.Shortcut(ui.Ctrl|ui.Shift, ui.KeyZ) || c.Shortcut(ui.Ctrl, ui.KeyY)) && !c.FocusTakesText() {
		e.redo()
		return
	}
	if c.Shortcut(ui.Ctrl, ui.Key0) && e.baseImg != nil {
		e.fitPending = true
		return
	}
	if c.Shortcut(ui.Ctrl, ui.Key1) && e.baseImg != nil {
		e.resetZoomActual()
		return
	}

	if c.FocusTakesText() || e.baseImg == nil {
		return
	}

	if e.tool == canvas.ToolCrop && e.hasCrop && c.Shortcut(0, ui.KeyEnter) {
		e.applyCrop()
		return
	}
	if c.Shortcut(ui.Ctrl, ui.KeyD) && e.selectedAnn() != nil {
		e.duplicateSelectedAnn(16, 16)
		return
	}
	if c.Shortcut(0, ui.KeyI) && !e.liveOCR.Active && e.tool != canvas.ToolSelect && e.tool != canvas.ToolCrop {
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
			e.selectTool(item.tool)
			return
		}
	}
}

func (e *EditorState) resetZoomActual() {
	e.zoom = 1.0
	dw, dh := e.docSize()
	e.panX = (e.lastViewW - float32(dw)) * 0.5
	e.panY = (e.lastViewH - float32(dh)) * 0.5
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
}
