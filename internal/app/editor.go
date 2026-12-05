package app

import (
	"fmt"
	"image"
	"math"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"koma/internal/canvas"
	"koma/internal/glasswork"
	"koma/internal/icons"
	"koma/internal/ocr"
	"koma/internal/redact"
	"koma/internal/winapi"
)

// EditorState holds all state for Koma's Glasswork Liquid Glass Companion Studio.
type EditorState struct {
	app *App

	title       string
	baseImg     *image.RGBA
	basePNG     []byte // compressed backing copy so ParkForTray drops uncompressed RGBA cleanly
	annotations []canvas.Annotation
	nextAnnID   int
	nextCounter int

	undoStack []canvas.Snapshot
	redoStack []canvas.Snapshot

	rasterImg       *image.RGBA
	rasterBmp       *ui.Bitmap
	rasterBmpOnBase bool
	rasterDirty     bool

	tool            canvas.Tool
	mosaicStyle     canvas.MosaicStyle
	colorIdx        int
	strokeWidth     float32
	filled          bool
	rounded         bool
	fontSize        float64
	counterSize     float32
	blockSize       float64
	measureSens     float64
	sliderUndoAnnID int

	// Offline smart redaction & in-place Live Text OCR state (scoped to current document)
	redactMu      sync.Mutex
	redactBusy    bool
	redactGen     int
	ocrWords      []winapi.OCRWord
	ocrLines      []winapi.OCRWord
	pendingRedact *pendingEditorRedact
	liveOCR       liveTextState

	selectedIdx         int
	drawing             bool
	draftAnn            canvas.Annotation
	movingAnn           bool
	moveAnnUndoPushed   bool
	moveAnnMoved        bool
	moveAnnFromTextTool bool
	moveAnnWasSelected  bool
	moveStartImgX       float32
	moveStartImgY       float32
	moveLastImgX        float32
	moveLastImgY        float32

	// Inline WYSIWYG canvas text editor (sibling of viewport, mirrors overlay UX)
	textEditing         bool
	textEditIdx         int
	textEditImg         canvas.PointF
	textEditVal         string
	textEditHandle      ui.Handle
	textEditNeedFocus   bool
	textEditDragging    bool
	textEditDragStartX  float32
	textEditDragStartY  float32
	textEditDragOrigImg canvas.PointF

	panning  bool
	panLastX float32
	panLastY float32

	hasCrop  bool
	cropX0   float32
	cropY0   float32
	cropX1   float32
	cropY1   float32
	cropDrag bool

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
	helpOpen               bool
	settingsOpen           bool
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
	ocrEngineSynced        ocr.Engine
	ocrEngineSelectOpen    bool
	redactKeywordsInput    string
	recordingHotkey        HotkeyAction
	settingsErr            string
	hotkeyRecHandles       []ui.Handle
	toastMsg               string
	toastUntil             time.Time
	brandBmp               *ui.Bitmap
}

// NewEditorState creates an initialized Glasswork Liquid Glass Studio editor.
func NewEditorState(a *App) *EditorState {
	brandBmp, _ := ui.DecodeBitmap(icons.AppIconPNG(128))
	return &EditorState{
		app:         a,
		tool:        canvas.ToolArrow,
		colorIdx:    0,
		strokeWidth: 3,
		filled:      false,
		rounded:     true,
		fontSize:    22,
		counterSize: 14,
		blockSize:   14,
		measureSens: 28,
		nextCounter: 1,
		selectedIdx: -1,
		textEditIdx: -1,
		zoom:        1.0,
		lastMeasX:        -1,
		lastMeasY:        -1,
		hotkeyRecHandles: make([]ui.Handle, len(hotkeyOrder)),
		brandBmp:         brandBmp,
	}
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

func (e *EditorState) findPaletteIndex(col ui.Color) int {
	for i, sw := range canvas.DefaultPalette {
		if sw.Color == col {
			return i
		}
	}
	return e.colorIdx
}

func (e *EditorState) syncPropsFromAnnotation(ann canvas.Annotation) {
	e.colorIdx = e.findPaletteIndex(ann.Color)
	switch ann.Kind {
	case canvas.ToolText:
		e.fontSize = float64(canvas.ClampFontSize(ann.FontSize))
		e.filled = ann.Filled
	case canvas.ToolCounter:
		e.counterSize = canvas.CounterRadius(ann)
	case canvas.ToolPixelate, canvas.ToolBlur:
		e.mosaicStyle = ann.MosaicStyle
		if ann.Kind == canvas.ToolBlur {
			e.mosaicStyle = canvas.MosaicBlur
		}
		if ann.BlockSize >= 6 {
			e.blockSize = float64(ann.BlockSize)
		}
	case canvas.ToolRect, canvas.ToolEllipse:
		if ann.StrokeWidth > 0 {
			e.strokeWidth = ann.StrokeWidth
		}
		e.filled = ann.Filled
		e.rounded = ann.Rounded
	case canvas.ToolArrow, canvas.ToolLine, canvas.ToolPen, canvas.ToolHighlighter:
		if ann.StrokeWidth > 0 {
			e.strokeWidth = ann.StrokeWidth
		}
	}
}

func (e *EditorState) setSelectedAnnotation(idx int) {
	if e.selectedIdx != idx {
		e.sliderUndoAnnID = 0
	}
	e.selectedIdx = idx
	if idx >= 0 && idx < len(e.annotations) {
		e.syncPropsFromAnnotation(e.annotations[idx])
	}
}

func (e *EditorState) applyFontSize(fs float32, fromSlider bool) {
	fs = canvas.ClampFontSize(float32(math.Round(float64(fs))))
	e.fontSize = float64(fs)
	if !e.textEditing && e.selectedIdx >= 0 && e.selectedIdx < len(e.annotations) && e.annotations[e.selectedIdx].Kind == canvas.ToolText {
		ann := &e.annotations[e.selectedIdx]
		if ann.FontSize != fs {
			if !fromSlider || e.sliderUndoAnnID != ann.ID {
				e.pushUndo()
				if fromSlider {
					e.sliderUndoAnnID = ann.ID
				} else {
					e.sliderUndoAnnID = 0
				}
			}
			ann.FontSize = fs
		}
	}
}

func (e *EditorState) applyBlockSize(bs int, fromSlider bool) {
	bs = winapi.ClampInt(bs, 6, 36)
	e.blockSize = float64(bs)
	if e.selectedIdx >= 0 && e.selectedIdx < len(e.annotations) {
		ann := &e.annotations[e.selectedIdx]
		if (ann.Kind == canvas.ToolPixelate || ann.Kind == canvas.ToolBlur) && ann.BlockSize != bs {
			if !fromSlider || e.sliderUndoAnnID != ann.ID {
				e.pushUndo()
				if fromSlider {
					e.sliderUndoAnnID = ann.ID
				} else {
					e.sliderUndoAnnID = 0
				}
			}
			ann.BlockSize = bs
			e.rasterDirty = true
		}
	}
}

func (e *EditorState) applyStrokeWidth(sw float32) {
	e.strokeWidth = sw
	e.sliderUndoAnnID = 0
	if e.selectedIdx >= 0 && e.selectedIdx < len(e.annotations) {
		ann := &e.annotations[e.selectedIdx]
		switch ann.Kind {
		case canvas.ToolRect, canvas.ToolEllipse, canvas.ToolArrow, canvas.ToolLine, canvas.ToolPen, canvas.ToolHighlighter:
			if ann.StrokeWidth != sw {
				e.pushUndo()
				ann.StrokeWidth = sw
			}
		}
	}
}

func (e *EditorState) applyCounterSize(r float32) {
	e.counterSize = r
	e.sliderUndoAnnID = 0
	if e.selectedIdx >= 0 && e.selectedIdx < len(e.annotations) && e.annotations[e.selectedIdx].Kind == canvas.ToolCounter {
		ann := &e.annotations[e.selectedIdx]
		if canvas.CounterRadius(*ann) != r {
			e.pushUndo()
			ann.FontSize = r
		}
	}
}

func (e *EditorState) stepActiveSize(delta int) {
	targetTool := e.tool
	if targetTool == canvas.ToolSelect && e.selectedIdx >= 0 && e.selectedIdx < len(e.annotations) {
		targetTool = e.annotations[e.selectedIdx].Kind
	}
	switch targetTool {
	case canvas.ToolText:
		e.applyFontSize(canvas.StepFontSize(float32(e.fontSize), delta), false)
	case canvas.ToolCounter:
		steps := canvas.CounterSizeSteps
		curIdx := 1
		for i, st := range steps {
			if math.Abs(float64(e.counterSize-st.Radius)) < 1.5 {
				curIdx = i
				break
			}
		}
		nextIdx := winapi.ClampInt(curIdx+delta, 0, len(steps)-1)
		e.applyCounterSize(steps[nextIdx].Radius)
	case canvas.ToolPixelate, canvas.ToolBlur:
		e.applyBlockSize(int(math.Round(e.blockSize))+delta*2, false)
	case canvas.ToolRect, canvas.ToolEllipse, canvas.ToolArrow, canvas.ToolLine, canvas.ToolPen, canvas.ToolHighlighter:
		e.applyStrokeWidth(canvas.StepStrokeWidth(e.strokeWidth, delta))
	}
}

func (e *EditorState) beginInlineTextNew(ix, iy float32) {
	e.commitTextEdit()
	e.setSelectedAnnotation(-1)
	e.textEditing = true
	e.textEditIdx = -1
	e.textEditImg = canvas.PointF{X: ix, Y: iy}
	e.textEditVal = ""
	e.textEditNeedFocus = true
	e.textEditDragging = false
}

func (e *EditorState) beginInlineTextEdit(idx int) {
	if idx < 0 || idx >= len(e.annotations) || e.annotations[idx].Kind != canvas.ToolText {
		return
	}
	e.commitTextEdit()
	ann := e.annotations[idx]
	e.tool = canvas.ToolText
	e.setSelectedAnnotation(-1)
	e.textEditing = true
	e.textEditIdx = idx
	e.textEditImg = ann.Start
	e.textEditVal = ann.Text
	e.syncPropsFromAnnotation(ann)
	e.textEditNeedFocus = true
	e.textEditDragging = false
}

func (e *EditorState) commitTextEdit() {
	if !e.textEditing {
		return
	}
	val := strings.TrimRight(e.textEditVal, "\r\n")
	idx := e.textEditIdx
	pos := e.textEditImg
	fs := canvas.ClampFontSize(float32(math.Round(e.fontSize)))

	e.textEditing = false
	e.textEditIdx = -1
	e.textEditVal = ""
	e.textEditNeedFocus = false
	e.textEditDragging = false

	if strings.TrimSpace(val) == "" {
		if idx >= 0 && idx < len(e.annotations) {
			e.pushUndo()
			e.annotations = append(e.annotations[:idx], e.annotations[idx+1:]...)
			e.setSelectedAnnotation(-1)
		}
		return
	}

	e.pushUndo()
	if idx >= 0 && idx < len(e.annotations) {
		e.annotations[idx].Start = pos
		e.annotations[idx].Text = val
		e.annotations[idx].FontSize = fs
		e.annotations[idx].Filled = e.filled
		e.annotations[idx].Color = e.activeColor()
		e.setSelectedAnnotation(idx)
		return
	}

	e.nextAnnID++
	e.annotations = append(e.annotations, canvas.Annotation{
		ID:       e.nextAnnID,
		Kind:     canvas.ToolText,
		Start:    pos,
		Color:    e.activeColor(),
		FontSize: fs,
		Filled:   e.filled,
		Text:     val,
	})
	e.setSelectedAnnotation(len(e.annotations) - 1)
}

func (e *EditorState) cancelTextEdit() {
	if !e.textEditing {
		return
	}
	e.textEditing = false
	e.textEditIdx = -1
	e.textEditVal = ""
	e.textEditNeedFocus = false
	e.textEditDragging = false
}

// MosaicStyle returns the active mosaic visual style.
func (e *EditorState) MosaicStyle() canvas.MosaicStyle { return e.mosaicStyle }

// SetMosaicStyle updates the active mosaic visual style.
func (e *EditorState) SetMosaicStyle(s canvas.MosaicStyle) { e.mosaicStyle = s }

// ApplyOCRWordsForTest injects recognized OCR words and runs smart redaction synchronously (used by tests).
func (e *EditorState) ApplyOCRWordsForTest(words []winapi.OCRWord) int {
	return e.applySmartRedactWords(words, e.tool, e.mosaicStyle, int(math.Round(e.blockSize)))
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
	e.liveOCR.CacheResult(res, eng, e.baseImg.Bounds())
	e.ocrWords, e.ocrLines = redact.BuildInteractiveTokens(res.Words, e.baseImg)
	e.liveOCR.SetResult(res, eng, image.Point{}, e.baseImg, e.baseImg.Bounds())
}

// LoadImage replaces the active document with an independent copy of img and fits it cleanly to viewport.
func (e *EditorState) LoadImage(img *image.RGBA, title string) {
	if img == nil {
		return
	}
	e.loadOwnedImage(canvas.CloneRGBA(img), nil, title)
}

type pendingEditorRedact struct {
	gen       int
	res       winapi.OCRResult
	eng       ocr.Engine
	words     []winapi.OCRWord
	kind      canvas.Tool
	style     canvas.MosaicStyle
	blockSize int
	errMsg    string
}

func (e *EditorState) clearRedactCache() {
	e.redactMu.Lock()
	e.redactGen++
	e.redactBusy = false
	e.pendingRedact = nil
	e.redactMu.Unlock()
	e.ocrWords = nil
	e.ocrLines = nil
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
	e.liveOCR.Exit()
}

func (e *EditorState) startLiveOCR(eng ocr.Engine, force bool) {
	if e.baseImg == nil {
		return
	}
	appRef := e.app
	e.liveOCR.StartAsync(appRef, e.baseImg, e.baseImg.Bounds(), eng, force, func() {
		if appRef == nil {
			return
		}
		appRef.mu.Lock()
		w := appRef.editorWin
		appRef.mu.Unlock()
		if w != nil {
			w.Update(func() {})
		}
	})
}

func (e *EditorState) drainPendingLiveOCR() {
	e.liveOCR.Drain(e.baseImg, func(res winapi.OCRResult, _ image.Rectangle) {
		if e.baseImg != nil && len(res.Words) > 0 {
			e.ocrWords, e.ocrLines = redact.BuildInteractiveTokens(res.Words, e.baseImg)
		}
	})
}

func (e *EditorState) copyLiveOCRText() {
	txt, _ := e.liveOCR.TextForCopy()
	if strings.TrimSpace(txt) == "" {
		return
	}
	mygo.Clipboard.WriteText(txt)
	e.SetToast(fmt.Sprintf("已复制 %d 字到剪贴板", len([]rune(txt))))
}

func (e *EditorState) openLiveOCRTextWindow() {
	if e.app == nil {
		return
	}
	txt := e.liveOCR.AllText()
	lines := e.liveOCR.LineCount()
	eng := e.liveOCR.Engine
	comp := e.ExportComposite()
	if strings.TrimSpace(txt) != "" {
		e.app.OpenOCRTextWindow(comp, txt, lines, eng)
		return
	}
	if comp != nil {
		e.app.RecognizeTextFromImage(comp)
	}
}

func (e *EditorState) isRedactBusy() bool {
	e.redactMu.Lock()
	busy := e.redactBusy
	e.redactMu.Unlock()
	return busy
}

func (e *EditorState) drainPendingRedact() {
	e.redactMu.Lock()
	out := e.pendingRedact
	gen := e.redactGen
	e.pendingRedact = nil
	e.redactMu.Unlock()
	if out == nil || out.gen != gen {
		return
	}
	if out.errMsg != "" {
		e.SetToast(out.errMsg)
		return
	}
	if e.baseImg != nil {
		e.liveOCR.CacheResult(out.res, out.eng, e.baseImg.Bounds())
	}
	n := e.applySmartRedactWords(out.words, out.kind, out.style, out.blockSize)
	if n > 0 {
		e.SetToast(fmt.Sprintf("已智能打码 %d 处敏感信息", n))
	} else {
		e.SetToast("未检测到敏感信息 · 单击文字可精准打码")
	}
}

func (e *EditorState) applySmartRedactWords(words []winapi.OCRWord, kind canvas.Tool, style canvas.MosaicStyle, blockSize int) int {
	if e.baseImg == nil {
		return 0
	}
	e.ocrWords, e.ocrLines = redact.BuildInteractiveTokens(words, e.baseImg)
	return e.applySmartRedactFromWords(words, kind, style, blockSize)
}

func (e *EditorState) applySmartRedactFromCached(kind canvas.Tool, style canvas.MosaicStyle, blockSize int) int {
	return e.applySmartRedactFromWords(e.ocrWords, kind, style, blockSize)
}

func (e *EditorState) applySmartRedactFromWords(words []winapi.OCRWord, kind canvas.Tool, style canvas.MosaicStyle, blockSize int) int {
	if e.baseImg == nil {
		return 0
	}
	var customKWs []string
	if e.app != nil {
		customKWs = redact.ParseKeywords(e.app.RedactKeywords())
	}
	candidates := buildRedactionAnnotations(words, e.baseImg.Bounds(), e.baseImg, 0, 0, customKWs, kind, style, blockSize, &e.nextAnnID)
	added := filterNonOverlappingRedactions(e.annotations, candidates)
	if len(added) == 0 {
		return 0
	}
	e.pushUndo()
	e.annotations = append(e.annotations, added...)
	e.selectedIdx = -1
	e.rasterDirty = true
	return len(added)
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
	style := e.mosaicStyle
	bs := int(math.Round(e.blockSize))

	if len(e.ocrWords) > 0 {
		n := e.applySmartRedactFromCached(kind, style, bs)
		if n > 0 {
			e.SetToast(fmt.Sprintf("已智能打码 %d 处敏感信息", n))
		} else {
			e.SetToast("未发现新的敏感信息 · 单击文字可精准打码")
		}
		return
	}

	e.redactMu.Lock()
	if e.redactBusy {
		e.redactMu.Unlock()
		return
	}
	e.redactBusy = true
	e.redactGen++
	gen := e.redactGen
	e.redactMu.Unlock()

	// baseImg is immutable during an edit session (applyCrop replaces the pointer),
	// so passing it read-only avoids an extra 15-35 MB full-resolution CloneRGBA.
	src := e.baseImg
	appRef := e.app
	go func() {
		var out pendingEditorRedact
		out.gen = gen
		out.kind = kind
		out.style = style
		out.blockSize = bs
		if appRef == nil {
			out.errMsg = "离线识别不可用"
		} else {
			res, usedEng, err := appRef.RecognizeOCR(src)
			if err != nil {
				out.errMsg = "识别失败：" + err.Error()
			} else {
				out.res = res
				out.eng = usedEng
				out.words = res.Words
			}
		}
		e.redactMu.Lock()
		if e.redactGen == gen {
			e.redactBusy = false
			e.pendingRedact = &out
		}
		e.redactMu.Unlock()
		if appRef != nil {
			appRef.mu.Lock()
			w := appRef.editorWin
			appRef.mu.Unlock()
			if w != nil {
				w.Update(func() {})
			}
		}
	}()
}

// loadOwnedImage takes ownership of an already-fresh *image.RGBA without cloning it a second time.
func (e *EditorState) loadOwnedImage(img *image.RGBA, pngBytes []byte, title string) {
	if img == nil {
		return
	}
	e.cancelTextEdit()
	e.clearRedactCache()
	e.title = title
	e.baseImg = img
	e.basePNG = pngBytes
	e.annotations = nil
	e.undoStack = nil
	e.redoStack = nil
	e.nextCounter = 1
	e.selectedIdx = -1
	e.drawing = false
	e.hasCrop = false
	e.rasterImg = nil
	e.rasterBmpOnBase = false
	e.rasterDirty = true
	e.fitPending = true
	e.lastMeasX, e.lastMeasY = -1, -1
	e.rebuildCaches()
}

// ClearDocument releases active document buffers when returning to Home stage.
func (e *EditorState) ClearDocument() {
	e.cancelTextEdit()
	e.clearRedactCache()
	e.baseImg = nil
	e.basePNG = nil
	e.rasterImg = nil
	e.rasterBmp = nil
	e.rasterBmpOnBase = false
	e.annotations = nil
	e.undoStack = nil
	e.redoStack = nil
	e.selectedIdx = -1
	e.drawing = false
	e.hasCrop = false
	reclaimMemoryAsync()
}

// ParkForTray releases uncompressed RGBA buffers, GPU bitmaps, and undo snapshots
// when the Studio window is closed to the system tray, keeping only compressed PNG
// bytes (~200-500 KB) so reopening Studio restores the document and annotations seamlessly.
func (e *EditorState) ParkForTray() {
	e.commitTextEdit()
	e.clearRedactCache()
	if e.baseImg != nil && len(e.basePNG) == 0 {
		if encoded, err := canvas.EncodePNG(e.baseImg); err == nil {
			e.basePNG = encoded
		}
	}
	e.baseImg = nil
	e.rasterImg = nil
	e.rasterBmp = nil
	e.rasterBmpOnBase = false
	e.rasterDirty = true
	e.undoStack = nil
	e.redoStack = nil
	e.selectedIdx = -1
	e.drawing = false
	e.hasCrop = false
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

func (e *EditorState) activeColor() ui.Color {
	if e.colorIdx < 0 || e.colorIdx >= len(canvas.DefaultPalette) {
		return canvas.DefaultPalette[0].Color
	}
	return canvas.DefaultPalette[e.colorIdx].Color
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

func (e *EditorState) undo() {
	e.cancelTextEdit()
	if len(e.undoStack) == 0 {
		return
	}
	cur := canvas.Snapshot{
		Image:       e.baseImg,
		Annotations: canvas.CloneAnnotations(e.annotations),
		NextCounter: e.nextCounter,
	}
	e.redoStack = append(e.redoStack, cur)
	prev := e.undoStack[len(e.undoStack)-1]
	e.undoStack = e.undoStack[:len(e.undoStack)-1]
	if prev.Image != e.baseImg {
		e.basePNG = nil
		e.rasterBmpOnBase = false
	}
	e.baseImg = prev.Image
	e.annotations = prev.Annotations
	e.nextCounter = prev.NextCounter
	e.selectedIdx = -1
	e.rasterDirty = true
}

func (e *EditorState) redo() {
	e.cancelTextEdit()
	if len(e.redoStack) == 0 {
		return
	}
	cur := canvas.Snapshot{
		Image:       e.baseImg,
		Annotations: canvas.CloneAnnotations(e.annotations),
		NextCounter: e.nextCounter,
	}
	e.undoStack = append(e.undoStack, cur)
	next := e.redoStack[len(e.redoStack)-1]
	e.redoStack = e.redoStack[:len(e.redoStack)-1]
	if next.Image != e.baseImg {
		e.basePNG = nil
		e.rasterBmpOnBase = false
	}
	e.baseImg = next.Image
	e.annotations = next.Annotations
	e.nextCounter = next.NextCounter
	e.selectedIdx = -1
	e.rasterDirty = true
}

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

func (e *EditorState) applyCrop() {
	if e.baseImg == nil || !e.hasCrop {
		return
	}
	x0, x1 := e.cropX0, e.cropX1
	if x0 > x1 {
		x0, x1 = x1, x0
	}
	y0, y1 := e.cropY0, e.cropY1
	if y0 > y1 {
		y0, y1 = y1, y0
	}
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

func (e *EditorState) docDisplaySize() (w, h, imgOffX, imgOffY int) {
	if e.baseImg == nil {
		return 0, 0, 0, 0
	}
	return e.baseImg.Bounds().Dx(), e.baseImg.Bounds().Dy(), 0, 0
}

func (e *EditorState) fitToViewport(viewW, viewH float32) {
	dw, dh, _, _ := e.docDisplaySize()
	if dw <= 0 || dh <= 0 || viewW <= 80 || viewH <= 140 {
		return
	}
	padX := float32(64)
	padTop := float32(76)
	padBottom := float32(126)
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

	z := min(availW/float32(dw), availH/float32(dh))
	if z > 1.0 {
		z = 1.0
	}
	if z < 0.15 {
		z = 0.15
	}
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
	if e.app.IsDarkMode() {
		g := glasswork.Dark()
		g.Density = 0.35
		g.Floor = 0
		g.Blur = 3.6
		inks := glasswork.KindDark.Inks()
		return appleTokens{
			dark:          true,
			glass:         g,
			inks:          inks,
			canvasBg:      ui.Hex("#09090B"),
			dotColor:      ui.RGBA(255, 255, 255, 0.055),
			textPrimary:   ui.Hex("#F4F3EF"),
			textSecondary: ui.Hex("#9E9D98"),
			textTertiary:  ui.Hex("#6F6E6A"),
			accent:        inks.Accent,
			ctaBg:         inks.CTABg,
			ctaFg:         inks.CTAFg,
			ctaKeyBg:      ui.RGBA(255, 255, 255, 0.18),
			ctaKeyBorder:  ui.RGBA(255, 255, 255, 0.28),
			hoverFill:     ui.RGBA(255, 255, 255, 0.095),
			hairline:      ui.RGBA(255, 255, 255, 0.12),
			cardBg:        ui.Hex("#171921"),
			groupBg:       ui.RGBA(255, 255, 255, 0.062),
			groupBorder:   ui.RGBA(255, 255, 255, 0.125),
			scrim:         ui.RGBA(0, 0, 0, 0.34),
		}
	}
	g := glasswork.Light()
	g.Density = 0.35
	g.Floor = 0
	g.Blur = 3.6
	inks := glasswork.KindLight.Inks()
	return appleTokens{
		dark:          false,
		glass:         g,
		inks:          inks,
		canvasBg:      ui.Hex("#F4F3EE"),
		dotColor:      ui.RGBA(20, 19, 16, 0.065),
		textPrimary:   ui.Hex("#141413"),
		textSecondary: ui.Hex("#64635E"),
		textTertiary:  ui.Hex("#8C8A83"),
		accent:        inks.Accent,
		ctaBg:         inks.CTABg,
		ctaFg:         inks.CTAFg,
		ctaKeyBg:      ui.RGBA(255, 255, 255, 0.18),
		ctaKeyBorder:  ui.RGBA(255, 255, 255, 0.28),
		hoverFill:     ui.RGBA(20, 19, 16, 0.055),
		hairline:      ui.RGBA(20, 19, 16, 0.09),
		cardBg:        ui.Hex("#FFFFFF"),
		groupBg:       ui.RGBA(255, 255, 255, 0.50),
		groupBorder:   ui.RGBA(255, 255, 255, 0.72),
		scrim:         ui.RGBA(18, 20, 26, 0.10),
	}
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
		go e.app.LoadFilePath(files[0])
	}

	root.Children(func() {
		// Layer 1: Edge-to-edge Workspace (Wallpaper Home Stage OR Full-Bleed Canvas)
		if e.baseImg == nil {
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
		if e.baseImg != nil {
			e.renderFloatingBottomDock(c, tk)
			e.renderFloatingCornerPills(c, tk)
		} else {
			e.renderHomeCornerControls(c, tk)
		}
	})

	if e.helpOpen {
		e.renderHelpSheet(c, tk)
	}
	if e.settingsOpen {
		e.renderSettingsSheet(c, tk)
	}

	// Calm floating Glasswork Toast with liquid materialize enter/exit
	if e.toastMsg != "" && time.Now().Before(e.toastUntil) {
		ui.Overlay(c, func() {
			ui.Row(c).
				Absolute().Top(64).Left(0).Right(0).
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
	// While recording a global shortcut, let the focused recorder receive every keystroke.
	if e.recordingHotkey != "" {
		return
	}
	// While a Settings Liquid Glass Select popup is open, let it handle Escape / Arrow / Enter keys
	// without closing the Settings sheet underneath.
	if e.settingsOpen && e.anySettingsSelectOpen() {
		return
	}
	if c.Shortcut(ui.Ctrl, ui.KeyComma) {
		if e.settingsOpen {
			e.CloseSettings()
		} else {
			e.OpenSettings()
		}
		return
	}
	if c.Shortcut(0, ui.KeyEscape) {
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
		if e.helpOpen {
			e.helpOpen = false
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
	if e.settingsOpen {
		return
	}

	if e.baseImg != nil && c.Shortcut(ui.Shift, ui.KeyO) && !c.FocusTakesText() {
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
	if c.Shortcut(ui.Ctrl, ui.KeyT) || c.Shortcut(ui.Ctrl, ui.KeyP) {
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
		e.zoom = 1.0
		dw, dh, _, _ := e.docDisplaySize()
		e.panX = (e.lastViewW - float32(dw)) * 0.5
		e.panY = (e.lastViewH - float32(dh)) * 0.5
		return
	}
	if c.Shortcut(0, ui.KeyF1) {
		e.helpOpen = !e.helpOpen
		return
	}

	if c.FocusTakesText() || e.baseImg == nil {
		return
	}

	if e.tool == canvas.ToolCrop && e.hasCrop && c.Shortcut(0, ui.KeyEnter) {
		e.applyCrop()
		return
	}
	if (c.Shortcut(0, ui.KeyDelete) || c.Shortcut(0, ui.KeyBackspace)) && e.selectedIdx >= 0 && e.selectedIdx < len(e.annotations) {
		e.pushUndo()
		e.annotations = append(e.annotations[:e.selectedIdx], e.annotations[e.selectedIdx+1:]...)
		e.selectedIdx = -1
		e.rasterDirty = true
		return
	}

	if e.selectedIdx >= 0 && e.selectedIdx < len(e.annotations) {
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
				e.pushUndo()
				e.annotations[e.selectedIdx].Translate(float32(d.dx), float32(d.dy))
				e.rasterDirty = true
				return
			}
			if c.Shortcut(ui.Shift, d.key) {
				e.pushUndo()
				e.annotations[e.selectedIdx].Translate(float32(d.dx*10), float32(d.dy*10))
				e.rasterDirty = true
				return
			}
		}
	}

	if c.Shortcut(0, ui.KeyBracketLeft) {
		e.stepActiveSize(-1)
		return
	}
	if c.Shortcut(0, ui.KeyBracketRight) {
		e.stepActiveSize(1)
		return
	}

	if c.Shortcut(ui.Shift, ui.KeyX) {
		e.commitTextEdit()
		e.triggerSmartRedact()
		return
	}
	if c.Shortcut(0, ui.KeyB) {
		e.commitTextEdit()
		e.exitLiveOCR()
		e.tool = canvas.ToolPixelate
		e.mosaicStyle = canvas.MosaicBlur
		e.setSelectedAnnotation(-1)
		return
	}

	toolKeys := []struct {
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
		{ui.KeyM, canvas.ToolMeasure},
		{ui.KeyC, canvas.ToolCrop},
	}
	for _, item := range toolKeys {
		if c.Shortcut(0, item.key) {
			e.commitTextEdit()
			e.exitLiveOCR()
			e.tool = item.tool
			if item.tool != canvas.ToolSelect {
				e.setSelectedAnnotation(-1)
			}
			return
		}
	}
}
