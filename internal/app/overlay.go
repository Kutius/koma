package app

import (
	"context"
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
	"koma/internal/ocr"
	"koma/internal/qr"
	"koma/internal/redact"
	"koma/internal/winapi"
)

type overlayCaptureMode uint8

const (
	captureModeArea overlayCaptureMode = iota
	captureModeLong
	captureModeOCR
)

type overlaySession struct {
	app         *App
	panes       []*overlayPane
	windows     []winapi.WindowInfo
	captureMode overlayCaptureMode
	hoverPane   *overlayPane
	prober      *winapi.ElementProber

	elemMu         sync.Mutex
	elemShallow    map[uintptr][]winapi.SnapRect
	elemShallowGo  map[uintptr]bool
	elemPoint      map[uintptr][]winapi.SnapRect
	elemPointPt    map[uintptr]image.Point
	elemPointTimer *time.Timer
	elemPointSeq   uint64
	elemVersion    uint64

	closedMu sync.Mutex
	closed   bool
}

type dragMode int

const (
	dragNone dragMode = iota
	dragCreate
	dragMove
	dragResizeNW
	dragResizeN
	dragResizeNE
	dragResizeE
	dragResizeSE
	dragResizeS
	dragResizeSW
	dragResizeW
)

// overlayPane represents one Per-Monitor DPI-aligned fullscreen frozen desktop
// layer with QQ-screenshot-style in-place Glasswork liquid glass tools.
type overlayPane struct {
	session *overlaySession
	win     *mygo.Window
	display mygo.Display
	capture winapi.MonitorCapture
	bmp     *ui.Bitmap

	loupeRGBA   *image.RGBA
	loupeBmp    *ui.Bitmap
	lastLoupeSX int
	lastLoupeSY int

	selEffectRect image.Rectangle
	selEffectBmp  *ui.Bitmap
	effectDirty   bool

	localWins []localWinRect

	mouseX, mouseY float32
	mouseInside    bool
	snapEnabled    bool
	rulerMode      bool

	hasSelection   bool
	selX0, selY0   float32
	selX1, selY1   float32
	dragMode       dragMode
	dragStartX     float32
	dragStartY     float32
	origX0, origY0 float32
	origX1, origY1 float32
	hoveredWinIdx  int

	// Element-level snap hierarchy state (default: calm window-level snap)
	snapPolicy      snapPolicy
	snapStack       []localSnapTarget
	snapLevel       int
	snapPinned      bool
	snapPinnedRect  ui.Rect
	snapWantInner   bool
	lastElemVer     uint64

	// Clean rounded window capture state (configured via Settings or cycled via corner chip / W)
	cleanWindow       bool
	cleanWindowAuto   bool
	cleanWindowBadge  bool
	cleanWindowShadow bool
	cleanWindowRadius float32
	lastBadgeRect     ui.Rect

	// Adaptive Glasswork kind cache & measured bar widths so toolbar never flickers or overflows
	barKind       glasswork.Kind
	hasBarKind    bool
	barSurf       glasswork.Surface
	barInks       glasswork.InkColors
	lastBarRect   ui.Rect
	measuredMainW float32
	measuredSubW  float32
	loupeKind     glasswork.Kind
	hasLoupeKnd   bool
	loupeSurf     glasswork.Surface
	loupeInks     glasswork.InkColors
	lastLoupeAdX  float32
	lastLoupeAdY  float32

	lastMeasure    winapi.MeasureResult
	lastMeasurePxX int
	lastMeasurePxY int

	// Color picker format cycled via Shift before selection (0=HEX, 1=RGB, 2=HSL)
	colorFmt      int
	surfaceHandle ui.Handle
	hadSnapTarget bool
	lastViewW     float32
	lastViewH     float32

	// In-place QQ-style annotation state (monitor physical pixels)
	activeTool      canvas.Tool
	mosaicStyle     canvas.MosaicStyle
	colorIdx        int
	strokeWidth     float32
	filled          bool
	rounded         bool
	fontSize        float64
	counterSize     float32
	blockSize       float64
	sliderUndoAnnID int
	nextAnnID       int
	nextCounter     int

	// Offline smart redaction & in-place Live Text OCR state (scoped to current selection)
	redactMu      sync.Mutex
	redactBusy    bool
	redactGen     int
	ocrWords      []winapi.OCRWord
	ocrLines      []winapi.OCRWord
	ocrSelRect    image.Rectangle
	pendingRedact *pendingRedactOutcome
	redactNotice  string
	redactUntil   time.Time
	liveOCR       liveTextState

	// Silent background QR code detection state (scoped to current selection)
	qrMu          sync.Mutex
	qrGen         uint64
	qrCancel      context.CancelFunc
	qrScannedRect image.Rectangle
	qrResult      qr.Result
	qrFound       bool
	qrPending     *pendingQROutcome
	measuredQRW   float32

	annotations []canvas.Annotation
	undoStack   [][]canvas.Annotation
	redoStack   [][]canvas.Annotation

	drawing  bool
	draftAnn canvas.Annotation

	// In-place annotation selection & drag-move state
	selectedAnnIdx      int
	movingAnn           bool
	moveAnnStartPx      canvas.PointF
	moveAnnLastPx       canvas.PointF
	moveAnnMoved        bool
	moveAnnUndoPushed   bool
	moveAnnFromTextTool bool
	moveAnnWasSelected  bool

	// Inline canvas text editor state (sibling of surface so typing never fights selection input)
	textEditing        bool
	textEditIdx        int // -1 for a new text annotation, >= 0 when editing annotations[textEditIdx]
	textEditPx         canvas.PointF
	textEditVal        string
	textEditHandle     ui.Handle
	textEditNeedFocus  bool
	textEditDragging   bool
	textEditDragStartX float32
	textEditDragStartY float32
	textEditDragOrigPx canvas.PointF
}

type localWinRect struct {
	handle         uintptr
	title          string
	x0, y0, x1, y1 float32
	pxRect         image.Rectangle
	winBounds      image.Rectangle
	cornerRadius   int
	maximized      bool
}

type localSnapTarget struct {
	title          string
	x0, y0, x1, y1 float32
	isWindow       bool
	isScreen       bool
	cornerRadius   int
	maximized      bool
}

func (s *overlaySession) closeAll() {
	s.closedMu.Lock()
	if s.closed {
		s.closedMu.Unlock()
		return
	}
	s.closed = true
	panes := s.panes
	s.panes = nil
	s.windows = nil
	s.hoverPane = nil
	prober := s.prober
	s.prober = nil
	s.closedMu.Unlock()

	s.elemMu.Lock()
	if s.elemPointTimer != nil {
		s.elemPointTimer.Stop()
		s.elemPointTimer = nil
	}
	s.elemShallow = nil
	s.elemShallowGo = nil
	s.elemPoint = nil
	s.elemPointPt = nil
	s.elemMu.Unlock()
	if prober != nil {
		prober.Close()
	}

	s.app.clearOverlaySession(s)
	for _, p := range panes {
		w := p.win
		p.win = nil
		if w != nil {
			w.Close()
		}
		p.releaseBuffers()
	}
	reclaimMemoryAsync()
	s.app.scheduleTrayTrim()
}

func (s *overlaySession) isClosed() bool {
	if s == nil {
		return true
	}
	s.closedMu.Lock()
	closed := s.closed
	s.closedMu.Unlock()
	return closed
}

// otherSelectionPane returns another monitor's overlay pane that currently owns
// an active selection or drag operation, if any.
func (s *overlaySession) otherSelectionPane(self *overlayPane) *overlayPane {
	if s == nil {
		return nil
	}
	for _, op := range s.panes {
		if op != self && (op.hasSelection || op.dragMode != dragNone) {
			return op
		}
	}
	return nil
}

// activateHoverPane ensures only a single monitor displays a hover snap box,
// loupe, or edge ruler at any moment, clearing stale hover visuals on all other
// monitors and moving keyboard focus to the newly entered monitor.
func (s *overlaySession) activateHoverPane(target *overlayPane) {
	if s == nil || target == nil {
		return
	}
	prev := s.hoverPane
	s.hoverPane = target
	for _, op := range s.panes {
		if op == target {
			continue
		}
		if op.clearHoverState() {
			op.invalidateWin()
		}
	}
	if prev != target && target.win != nil {
		w := target.win
		w.Update(func() {
			if !s.isClosed() && s.hoverPane == target && target.win == w && !w.IsFocused() {
				w.Focus()
			}
		})
	}
}

// clearOtherSelections resets any confirmed/in-progress selection and hover
// visuals on monitors other than keep, returning true if another monitor had an
// active selection.
func (s *overlaySession) clearOtherSelections(keep *overlayPane) bool {
	if s == nil {
		return false
	}
	cleared := false
	for _, op := range s.panes {
		if op == keep {
			continue
		}
		changed := false
		if op.hasSelection || op.dragMode != dragNone || op.textEditing {
			op.resetSelection()
			changed = true
			cleared = true
		}
		if op.clearHoverState() {
			changed = true
		}
		if changed {
			op.invalidateWin()
		}
	}
	return cleared
}

// syncPreSelectionPrefs propagates pre-selection toggles (snap, ruler, color
// format) across all monitor panes so cross-monitor movement feels seamless.
func (s *overlaySession) syncPreSelectionPrefs(from *overlayPane) {
	if s == nil || from == nil {
		return
	}
	for _, op := range s.panes {
		if op == from {
			continue
		}
		op.snapEnabled = from.snapEnabled
		op.snapPolicy = from.snapPolicy
		if !op.snapEnabled {
			op.hoveredWinIdx = -1
			op.snapStack = nil
			op.snapLevel = 0
			op.snapPinned = false
			op.snapWantInner = false
			op.hadSnapTarget = false
		}
		if op.rulerMode != from.rulerMode {
			op.rulerMode = from.rulerMode
			op.lastMeasurePxX = -1
			op.lastMeasure = winapi.MeasureResult{}
		}
		op.colorFmt = from.colorFmt
		if op == s.hoverPane {
			op.invalidateWin()
		}
	}
}

func (p *overlayPane) invalidateWin() {
	if p.win != nil {
		p.win.Invalidate()
	}
}

func (p *overlayPane) clearHoverState() bool {
	changed := p.mouseInside || p.hoveredWinIdx >= 0 || len(p.snapStack) > 0 || p.hadSnapTarget || p.lastMeasure.Valid
	p.mouseInside = false
	p.hoveredWinIdx = -1
	p.snapStack = nil
	p.snapLevel = 0
	p.snapPinned = false
	p.snapWantInner = false
	p.hadSnapTarget = false
	p.lastMeasure = winapi.MeasureResult{}
	p.lastMeasurePxX = -1
	p.lastMeasurePxY = -1
	return changed
}

type pendingRedactOutcome struct {
	gen       int
	selRect   image.Rectangle
	res       winapi.OCRResult
	eng       ocr.Engine
	words     []winapi.OCRWord
	kind      canvas.Tool
	style     canvas.MosaicStyle
	blockSize int
	errMsg    string
}

func (p *overlayPane) releaseBuffers() {
	p.bmp = nil
	p.loupeRGBA = nil
	p.loupeBmp = nil
	p.selEffectBmp = nil
	p.capture.Image = nil
	p.capture.HDR = nil
	p.localWins = nil
	p.snapStack = nil
	p.annotations = nil
	p.undoStack = nil
	p.redoStack = nil
	p.clearRedactCache()
	p.resetQRState()
}

func (p *overlayPane) clearRedactCache() {
	p.redactMu.Lock()
	p.redactGen++
	p.redactBusy = false
	p.pendingRedact = nil
	p.redactMu.Unlock()
	p.ocrWords = nil
	p.ocrLines = nil
	p.ocrSelRect = image.Rectangle{}
	p.liveOCR.Reset()
	p.redactNotice = ""
	p.redactUntil = time.Time{}
}

// StartAreaCapture freezes all monitors instantaneously, detects desktop windows
// via DWM, and launches Glasswork Liquid Glass QQ-style capture overlays.
func (a *App) StartAreaCapture(hideEditorFirst bool) {
	a.startAreaCaptureMode(hideEditorFirst, captureModeArea)
}

// StartLongCapture opens the capture overlay in direct long-screenshot mode:
// once a window or region is selected, it transitions straight into live scrolling capture.
func (a *App) StartLongCapture(hideEditorFirst bool) {
	a.startAreaCaptureMode(hideEditorFirst, captureModeLong)
}

// StartOCRCapture opens the capture overlay in direct OCR mode:
// once a window, element, or region is selected, it immediately launches in-place Live Text OCR.
func (a *App) StartOCRCapture(hideEditorFirst bool) {
	a.startAreaCaptureMode(hideEditorFirst, captureModeOCR)
}

func (a *App) startAreaCaptureMode(hideEditorFirst bool, mode overlayCaptureMode) {
	a.mu.Lock()
	if a.activeOverlay != nil || a.activeScroll != nil {
		a.mu.Unlock()
		return
	}
	wasEditorVisible := a.editorWin != nil && !a.editorHidden
	if hideEditorFirst && a.editorWin != nil {
		a.editorWin.Hide()
		a.editorHidden = true
	}
	a.mu.Unlock()

	go func() {
		if hideEditorFirst && wasEditorVisible {
			sleepMs(180)
		}
		captures, err := winapi.CaptureAllMonitors()
		if err != nil || len(captures) == 0 {
			if hideEditorFirst && wasEditorVisible {
				a.ShowEditor()
			}
			return
		}
		winList := winapi.ListVisibleWindows()
		displays := mygo.Screen.Displays()

		session := &overlaySession{
			app:         a,
			windows:     winList,
			captureMode: mode,
		}
		a.mu.Lock()
		a.activeOverlay = session
		a.mu.Unlock()

		pairs := matchDisplaysToCaptures(displays, captures)
		for _, pair := range pairs {
			pane := newOverlayPane(session, pair.display, pair.capture, winList)
			session.panes = append(session.panes, pane)
		}

		for _, pane := range session.panes {
			p := pane
			w := mygo.NewWindow(mygo.WindowOptions{
				Title:         "Koma Capture",
				X:             p.display.Bounds.X,
				Y:             p.display.Bounds.Y,
				Width:         p.display.Bounds.Width,
				Height:        p.display.Bounds.Height,
				Frameless:     true,
				AlwaysOnTop:   true,
				SkipTaskbar:   true,
				DisableShadow: true,
				DisableResize: true,
				DisableMove:   true,
				Content:       ui.View(p.view),
			})
			p.win = w
			w.OnClosed(func() {
				session.closeAll()
			})
		}

		cur := mygo.Screen.CursorScreenPoint()
		if active := nearestOverlayPane(session.panes, cur); active != nil {
			session.hoverPane = active
			if active.win != nil {
				active.win.Focus()
			}
		}
	}()
}

// TestOverlayHandle exposes overlay state for automated UI click & render tests.
type TestOverlayHandle struct {
	pane *overlayPane
	View func(*ui.Context)
}

func (h *TestOverlayHandle) ActiveTool() canvas.Tool             { return h.pane.activeTool }
func (h *TestOverlayHandle) MosaicStyle() canvas.MosaicStyle     { return h.pane.mosaicStyle }
func (h *TestOverlayHandle) SetMosaicStyle(s canvas.MosaicStyle) { h.pane.mosaicStyle = s }
func (h *TestOverlayHandle) HasSelection() bool                  { return h.pane.hasSelection }
func (h *TestOverlayHandle) ColorIdx() int                       { return h.pane.colorIdx }
func (h *TestOverlayHandle) Annotations() []canvas.Annotation {
	return canvas.CloneAnnotations(h.pane.annotations)
}
func (h *TestOverlayHandle) ApplyOCRWordsForTest(words []winapi.OCRWord) int {
	return h.pane.applySmartRedactWords(words, h.pane.capture.Image.Bounds(), h.pane.activeTool, h.pane.mosaicStyle, int(math.Round(h.pane.blockSize)))
}
func (h *TestOverlayHandle) LiveOCRActive() bool        { return h.pane.liveOCR.Active }
func (h *TestOverlayHandle) LiveOCRSelectedText() string { return h.pane.liveOCR.SelectedText() }
func (h *TestOverlayHandle) LiveOCRAllText() string      { return h.pane.liveOCR.AllText() }
func (h *TestOverlayHandle) ApplyLiveOCRResultForTest(res winapi.OCRResult) {
	sel := h.pane.selectionPxRect(h.pane.lastViewW, h.pane.lastViewH)
	if sel.Empty() && h.pane.capture.Image != nil {
		sel = h.pane.capture.Image.Bounds()
	}
	eng := ocr.EngineSystem
	if h.pane.session != nil && h.pane.session.app != nil {
		eng = h.pane.session.app.OCREngine()
	}
	h.pane.activeTool = canvas.ToolSelect
	h.pane.selectedAnnIdx = -1
	h.pane.liveOCR.CacheResult(res, eng, sel)
	h.pane.cacheSmartRedactWords(res.Words, sel)
	h.pane.liveOCR.SetResult(res, eng, sel.Min, h.pane.capture.Image, sel)
}

func (h *TestOverlayHandle) BeginLiveOCRScanForTest() {
	sel := h.pane.selectionPxRect(h.pane.lastViewW, h.pane.lastViewH)
	if sel.Empty() && h.pane.capture.Image != nil {
		sel = h.pane.capture.Image.Bounds()
	}
	darkBg := false
	if h.pane.capture.Image != nil {
		if samp, ok := glasswork.SampleRegion(h.pane.capture.Image, sel); ok {
			darkBg = samp.Luminance < 0.45
		}
	}
	h.pane.activeTool = canvas.ToolSelect
	h.pane.selectedAnnIdx = -1
	h.pane.liveOCR.BeginLoading(ocr.EngineSystem, darkBg)
	h.pane.liveOCR.ScanStart = time.Now().Add(-520 * time.Millisecond)
}
func (h *TestOverlayHandle) SelectedAnnIdx() int { return h.pane.selectedAnnIdx }
func (h *TestOverlayHandle) TextEditing() bool   { return h.pane.textEditing }
func (h *TestOverlayHandle) SelectionBounds() (x0, y0, x1, y1 float32) {
	return h.pane.normSel()
}

// ColorFormat identifies the loupe color-picker display & clipboard format.
const (
	ColorFormatHEX = 0
	ColorFormatRGB = 1
	ColorFormatHSL = 2
)

// FormatPickedColor formats an RGB pixel in HEX, RGB, or HSL notation.
func FormatPickedColor(r, g, b uint8, fmtIdx int) string {
	switch fmtIdx % 3 {
	case ColorFormatRGB:
		return fmt.Sprintf("rgb(%d, %d, %d)", r, g, b)
	case ColorFormatHSL:
		h, s, l := rgbToHSL(r, g, b)
		return fmt.Sprintf("hsl(%d, %d%%, %d%%)", h, s, l)
	default:
		return fmt.Sprintf("#%02X%02X%02X", r, g, b)
	}
}

func rgbToHSL(r, g, b uint8) (h, s, l int) {
	rf := float64(r) / 255.0
	gf := float64(g) / 255.0
	bf := float64(b) / 255.0
	mx := math.Max(rf, math.Max(gf, bf))
	mn := math.Min(rf, math.Min(gf, bf))
	lf := (mx + mn) * 0.5
	var hf, sf float64
	if mx != mn {
		d := mx - mn
		if lf > 0.5 {
			sf = d / (2.0 - mx - mn)
		} else {
			sf = d / (mx + mn)
		}
		switch mx {
		case rf:
			hf = (gf - bf) / d
			if gf < bf {
				hf += 6
			}
		case gf:
			hf = (bf-rf)/d + 2
		default:
			hf = (rf-gf)/d + 4
		}
		hf *= 60
	}
	return int(math.Round(hf)) % 360, int(math.Round(sf * 100)), int(math.Round(lf * 100))
}

// SetSelectionBounds overrides the test overlay's selected region (e.g. fullscreen testing).
func (h *TestOverlayHandle) SetSelectionBounds(x0, y0, x1, y1 float32) {
	h.pane.selX0, h.pane.selY0, h.pane.selX1, h.pane.selY1 = x0, y0, x1, y1
	h.pane.hasSelection = true
	h.pane.hasBarKind = false
}

// ComputeToolbarLayout determines the floating QQ toolbar coordinates so BOTH the main bar
// and secondary bar stay strictly inside the viewport even on 100% fullscreen selections.
func ComputeToolbarLayout(x0, y0, x1, y1, viewW, viewH, mainW, subW float32, showSub bool) (barX, barY, subX, subY float32, placeSubBelow bool) {
	const (
		mainBarH float32 = 44
		subBarH  float32 = 40
		margin   float32 = 16
		gap      float32 = 8
	)
	if mainW < 520 {
		mainW = 740
	}
	if subW < 180 {
		subW = 420
	}

	totalH := mainBarH
	if showSub {
		totalH += gap + subBarH
	}

	maxBarX := max(margin, viewW-mainW-margin)
	barX = clamp32(x1-mainW, margin, maxBarX)

	maxSubX := max(margin, viewW-subW-margin)
	subX = clamp32(barX, margin, maxSubX)

	switch {
	case y1+margin+totalH <= viewH-margin:
		// 1. Classic QQ position: below selection
		barY = y1 + margin
		placeSubBelow = true
	case y0-margin-totalH >= margin:
		// 2. Above selection (with secondary bar stacked above main bar)
		barY = y0 - mainBarH - margin
		placeSubBelow = false
	default:
		// 3. Near-fullscreen or fullscreen selection: dock cleanly INSIDE the bottom of selection
		barY = y1 - totalH - margin
		placeSubBelow = true
	}

	if placeSubBelow {
		barY = clamp32(barY, margin, max(margin, viewH-totalH-margin))
		subY = clamp32(barY+mainBarH+gap, margin, max(margin, viewH-subBarH-margin))
	} else {
		minMainY := margin
		if showSub {
			minMainY = margin + subBarH + gap
		}
		barY = clamp32(barY, minMainY, max(minMainY, viewH-mainBarH-margin))
		subY = clamp32(barY-subBarH-gap, margin, max(margin, viewH-subBarH-margin))
	}
	return barX, barY, subX, subY, placeSubBelow
}

// NewTestOverlayView builds a headless-testable overlay view with a preselected
// region and tool state for visual QA and automated click verification.
func NewTestOverlayView(a *App, img *image.RGBA, activeTool canvas.Tool) *TestOverlayHandle {
	session := &overlaySession{app: a}
	w, h := img.Bounds().Dx(), img.Bounds().Dy()
	disp := mygo.Display{
		Bounds:      mygo.Rectangle{Width: w, Height: h},
		ScaleFactor: 1,
		Primary:     true,
	}
	cap := winapi.MonitorCapture{
		Monitor: winapi.Monitor{Bounds: image.Rect(0, 0, w, h), DPI: 96, Scale: 1, Primary: true},
		Image:   img,
	}
	p := newOverlayPane(session, disp, cap, nil)
	p.hasSelection = true
	p.selX0, p.selY0, p.selX1, p.selY1 = 140, 70, 740, 410
	p.activeTool = activeTool
	p.annotations = []canvas.Annotation{
		{
			ID:        1,
			Kind:      canvas.ToolPixelate,
			Start:     canvas.PointF{X: 658, Y: 126},
			End:       canvas.PointF{X: 735, Y: 158},
			BlockSize: 10,
		},
		{
			ID:          2,
			Kind:        canvas.ToolArrow,
			Start:       canvas.PointF{X: 540, Y: 132},
			End:         canvas.PointF{X: 642, Y: 140},
			Color:       ui.Hex("#FF3B30"),
			StrokeWidth: 4,
		},
		{
			ID:          3,
			Kind:        canvas.ToolRect,
			Start:       canvas.PointF{X: 238, Y: 80},
			End:         canvas.PointF{X: 430, Y: 192},
			Color:       ui.Hex("#007AFF"),
			StrokeWidth: 3,
			Rounded:     true,
		},
		{
			ID:         4,
			Kind:       canvas.ToolCounter,
			Start:      canvas.PointF{X: 242, Y: 84},
			Color:      ui.Hex("#007AFF"),
			CounterNum: 1,
		},
	}
	p.effectDirty = true
	return &TestOverlayHandle{pane: p, View: p.view}
}

// NewTestOCROverlayView builds a headless-testable overlay view in direct OCR
// capture mode (no initial selection) so tests can verify drag-to-OCR behavior.
func NewTestOCROverlayView(a *App, img *image.RGBA) *TestOverlayHandle {
	session := &overlaySession{app: a, captureMode: captureModeOCR}
	w, h := img.Bounds().Dx(), img.Bounds().Dy()
	disp := mygo.Display{
		Bounds:      mygo.Rectangle{Width: w, Height: h},
		ScaleFactor: 1,
		Primary:     true,
	}
	cap := winapi.MonitorCapture{
		Monitor: winapi.Monitor{Bounds: image.Rect(0, 0, w, h), DPI: 96, Scale: 1, Primary: true},
		Image:   img,
	}
	p := newOverlayPane(session, disp, cap, nil)
	return &TestOverlayHandle{pane: p, View: p.view}
}

type displayCapturePair struct {
	display mygo.Display
	capture winapi.MonitorCapture
}

func matchDisplaysToCaptures(displays []mygo.Display, captures []winapi.MonitorCapture) []displayCapturePair {
	if len(displays) == 0 {
		c := captures[0]
		scale := c.Monitor.Scale
		if scale <= 0 {
			scale = 1
		}
		return []displayCapturePair{{
			display: mygo.Display{
				Bounds: mygo.Rectangle{
					Width:  int(math.Round(float64(c.Monitor.Bounds.Dx()) / scale)),
					Height: int(math.Round(float64(c.Monitor.Bounds.Dy()) / scale)),
				},
				ScaleFactor: scale,
				Primary:     true,
			},
			capture: c,
		}}
	}

	minDPI := 96
	for i, c := range captures {
		dpi := c.Monitor.DPI
		if dpi <= 0 {
			dpi = 96
		}
		if i == 0 || dpi < minDPI {
			minDPI = dpi
		}
	}

	used := make([]bool, len(captures))
	pairs := make([]displayCapturePair, 0, len(displays))
	for _, d := range displays {
		bestIdx := -1
		// Prefer exact OS HMONITOR handle or device name match (immune to mixed-DPI layout shifts).
		if d.ID != 0 {
			for i, c := range captures {
				if !used[i] && c.Monitor.Handle != 0 && int64(c.Monitor.Handle) == d.ID {
					bestIdx = i
					break
				}
			}
		}
		if bestIdx < 0 && d.Label != "" {
			for i, c := range captures {
				if !used[i] && c.Monitor.DeviceName != "" && strings.EqualFold(d.Label, c.Monitor.DeviceName) {
					bestIdx = i
					break
				}
			}
		}
		if bestIdx < 0 {
			bestScore := math.MaxFloat64
			for i, c := range captures {
				if used[i] {
					continue
				}
				expX := float64(c.Monitor.Bounds.Min.X) * 96.0 / float64(minDPI)
				expY := float64(c.Monitor.Bounds.Min.Y) * 96.0 / float64(minDPI)
				dpi := float64(c.Monitor.DPI)
				if dpi <= 0 {
					dpi = 96
				}
				expW := float64(c.Monitor.Bounds.Dx()) * 96.0 / dpi
				expH := float64(c.Monitor.Bounds.Dy()) * 96.0 / dpi
				score := math.Abs(expX-float64(d.Bounds.X)) +
					math.Abs(expY-float64(d.Bounds.Y)) +
					math.Abs(expW-float64(d.Bounds.Width)) +
					math.Abs(expH-float64(d.Bounds.Height))
				if d.Primary != c.Monitor.Primary {
					score += 500
				}
				if score < bestScore {
					bestScore = score
					bestIdx = i
				}
			}
		}
		if bestIdx >= 0 {
			used[bestIdx] = true
			pairs = append(pairs, displayCapturePair{display: d, capture: captures[bestIdx]})
		}
	}
	return pairs
}

func newOverlayPane(session *overlaySession, d mygo.Display, cap winapi.MonitorCapture, wins []winapi.WindowInfo) *overlayPane {
	scaleX := float32(cap.Monitor.Bounds.Dx()) / max(float32(1), float32(d.Bounds.Width))
	scaleY := float32(cap.Monitor.Bounds.Dy()) / max(float32(1), float32(d.Bounds.Height))

	var local []localWinRect
	monB := cap.Monitor.Bounds
	for _, w := range wins {
		inter := w.Bounds.Intersect(monB)
		if inter.Dx() < 24 || inter.Dy() < 24 {
			continue
		}
		relPx := image.Rect(
			inter.Min.X-monB.Min.X,
			inter.Min.Y-monB.Min.Y,
			inter.Max.X-monB.Min.X,
			inter.Max.Y-monB.Min.Y,
		)
		local = append(local, localWinRect{
			handle:       w.Handle,
			title:        w.Title,
			x0:           float32(relPx.Min.X) / scaleX,
			y0:           float32(relPx.Min.Y) / scaleY,
			x1:           float32(relPx.Max.X) / scaleX,
			y1:           float32(relPx.Max.Y) / scaleY,
			pxRect:       relPx,
			winBounds:    w.Bounds,
			cornerRadius: w.CornerRadius,
			maximized:    w.Maximized,
		})
	}

	return &overlayPane{
		session:        session,
		display:        d,
		capture:        cap,
		bmp:            ui.NewBitmap(cap.Image),
		lastLoupeSX:    -1,
		lastLoupeSY:    -1,
		localWins:      local,
		snapEnabled:    true,
		hoveredWinIdx:  -1,
		lastMeasurePxX: -1,
		lastMeasurePxY: -1,
		activeTool:     canvas.ToolSelect,
		colorIdx:       0,
		strokeWidth:    3,
		rounded:        true,
		fontSize:       22,
		counterSize:    14,
		blockSize:      14,
		nextCounter:    1,
		selectedAnnIdx: -1,
		textEditIdx:    -1,
	}
}

func (p *overlayPane) findPaletteIndex(col ui.Color) int {
	for i, sw := range canvas.DefaultPalette {
		if sw.Color == col {
			return i
		}
	}
	return p.colorIdx
}

func (p *overlayPane) syncPropsFromAnnotation(ann canvas.Annotation) {
	p.colorIdx = p.findPaletteIndex(ann.Color)
	switch ann.Kind {
	case canvas.ToolText:
		p.fontSize = float64(canvas.ClampFontSize(ann.FontSize))
		p.filled = ann.Filled
	case canvas.ToolCounter:
		p.counterSize = canvas.CounterRadius(ann)
	case canvas.ToolPixelate, canvas.ToolBlur:
		p.mosaicStyle = ann.MosaicStyle
		if ann.Kind == canvas.ToolBlur {
			p.mosaicStyle = canvas.MosaicBlur
		}
		if ann.BlockSize >= 6 {
			p.blockSize = float64(ann.BlockSize)
		}
	case canvas.ToolRect, canvas.ToolEllipse:
		if ann.StrokeWidth > 0 {
			p.strokeWidth = ann.StrokeWidth
		}
		p.filled = ann.Filled
		p.rounded = ann.Rounded
	case canvas.ToolArrow, canvas.ToolLine, canvas.ToolPen, canvas.ToolHighlighter:
		if ann.StrokeWidth > 0 {
			p.strokeWidth = ann.StrokeWidth
		}
	}
}

func (p *overlayPane) setSelectedAnnotation(idx int) {
	if p.selectedAnnIdx != idx {
		p.sliderUndoAnnID = 0
	}
	p.selectedAnnIdx = idx
	if idx >= 0 && idx < len(p.annotations) {
		p.syncPropsFromAnnotation(p.annotations[idx])
	}
}

func (p *overlayPane) applyFontSize(fs float32, fromSlider bool) {
	fs = canvas.ClampFontSize(float32(math.Round(float64(fs))))
	p.fontSize = float64(fs)
	if !p.textEditing && p.selectedAnnIdx >= 0 && p.selectedAnnIdx < len(p.annotations) && p.annotations[p.selectedAnnIdx].Kind == canvas.ToolText {
		ann := &p.annotations[p.selectedAnnIdx]
		if ann.FontSize != fs {
			if !fromSlider || p.sliderUndoAnnID != ann.ID {
				p.pushUndo()
				if fromSlider {
					p.sliderUndoAnnID = ann.ID
				} else {
					p.sliderUndoAnnID = 0
				}
			}
			ann.FontSize = fs
		}
	}
}

func (p *overlayPane) applyBlockSize(bs int, fromSlider bool) {
	bs = winapi.ClampInt(bs, 6, 32)
	p.blockSize = float64(bs)
	if p.selectedAnnIdx >= 0 && p.selectedAnnIdx < len(p.annotations) {
		ann := &p.annotations[p.selectedAnnIdx]
		if (ann.Kind == canvas.ToolPixelate || ann.Kind == canvas.ToolBlur) && ann.BlockSize != bs {
			if !fromSlider || p.sliderUndoAnnID != ann.ID {
				p.pushUndo()
				if fromSlider {
					p.sliderUndoAnnID = ann.ID
				} else {
					p.sliderUndoAnnID = 0
				}
			}
			ann.BlockSize = bs
			p.effectDirty = true
		}
	}
}

func (p *overlayPane) applyStrokeWidth(sw float32) {
	p.strokeWidth = sw
	p.sliderUndoAnnID = 0
	if p.selectedAnnIdx >= 0 && p.selectedAnnIdx < len(p.annotations) {
		ann := &p.annotations[p.selectedAnnIdx]
		switch ann.Kind {
		case canvas.ToolRect, canvas.ToolEllipse, canvas.ToolArrow, canvas.ToolLine, canvas.ToolPen, canvas.ToolHighlighter:
			if ann.StrokeWidth != sw {
				p.pushUndo()
				ann.StrokeWidth = sw
			}
		}
	}
}

func (p *overlayPane) applyCounterSize(r float32) {
	p.counterSize = r
	p.sliderUndoAnnID = 0
	if p.selectedAnnIdx >= 0 && p.selectedAnnIdx < len(p.annotations) && p.annotations[p.selectedAnnIdx].Kind == canvas.ToolCounter {
		ann := &p.annotations[p.selectedAnnIdx]
		if canvas.CounterRadius(*ann) != r {
			p.pushUndo()
			ann.FontSize = r
		}
	}
}

func (p *overlayPane) stepActiveSize(delta int) {
	targetTool := p.activeTool
	if targetTool == canvas.ToolSelect && p.selectedAnnIdx >= 0 && p.selectedAnnIdx < len(p.annotations) {
		targetTool = p.annotations[p.selectedAnnIdx].Kind
	}
	switch targetTool {
	case canvas.ToolText:
		p.applyFontSize(canvas.StepFontSize(float32(p.fontSize), delta), false)
	case canvas.ToolCounter:
		steps := canvas.CounterSizeSteps
		curIdx := 1
		for i, st := range steps {
			if math.Abs(float64(p.counterSize-st.Radius)) < 1.5 {
				curIdx = i
				break
			}
		}
		nextIdx := winapi.ClampInt(curIdx+delta, 0, len(steps)-1)
		p.applyCounterSize(steps[nextIdx].Radius)
	case canvas.ToolPixelate, canvas.ToolBlur:
		p.applyBlockSize(int(math.Round(p.blockSize))+delta*2, false)
	case canvas.ToolRect, canvas.ToolEllipse, canvas.ToolArrow, canvas.ToolLine, canvas.ToolPen, canvas.ToolHighlighter:
		p.applyStrokeWidth(canvas.StepStrokeWidth(p.strokeWidth, delta))
	}
}

func (p *overlayPane) beginInlineTextNew(px, py float32) {
	p.commitTextEdit()
	p.setSelectedAnnotation(-1)
	p.textEditing = true
	p.textEditIdx = -1
	p.textEditPx = canvas.PointF{X: px, Y: py}
	p.textEditVal = ""
	p.textEditNeedFocus = true
	p.textEditDragging = false
}

func (p *overlayPane) beginInlineTextEdit(idx int) {
	if idx < 0 || idx >= len(p.annotations) || p.annotations[idx].Kind != canvas.ToolText {
		return
	}
	p.commitTextEdit()
	ann := p.annotations[idx]
	p.activeTool = canvas.ToolText
	p.setSelectedAnnotation(-1)
	p.textEditing = true
	p.textEditIdx = idx
	p.textEditPx = ann.Start
	p.textEditVal = ann.Text
	p.syncPropsFromAnnotation(ann)
	p.textEditNeedFocus = true
	p.textEditDragging = false
}

func (p *overlayPane) commitTextEdit() {
	if !p.textEditing {
		return
	}
	val := strings.TrimRight(p.textEditVal, "\r\n")
	idx := p.textEditIdx
	pos := p.textEditPx
	fs := canvas.ClampFontSize(float32(math.Round(p.fontSize)))

	p.textEditing = false
	p.textEditIdx = -1
	p.textEditVal = ""
	p.textEditNeedFocus = false
	p.textEditDragging = false

	if strings.TrimSpace(val) == "" {
		// Clearing an existing text annotation removes it cleanly.
		if idx >= 0 && idx < len(p.annotations) {
			p.pushUndo()
			p.annotations = append(p.annotations[:idx], p.annotations[idx+1:]...)
			p.setSelectedAnnotation(-1)
		}
		return
	}

	p.pushUndo()
	if idx >= 0 && idx < len(p.annotations) {
		p.annotations[idx].Start = pos
		p.annotations[idx].Text = val
		p.annotations[idx].FontSize = fs
		p.annotations[idx].Filled = p.filled
		p.annotations[idx].Color = p.activeColor()
		p.setSelectedAnnotation(idx)
		return
	}

	p.nextAnnID++
	p.annotations = append(p.annotations, canvas.Annotation{
		ID:       p.nextAnnID,
		Kind:     canvas.ToolText,
		Start:    pos,
		Color:    p.activeColor(),
		FontSize: fs,
		Filled:   p.filled,
		Text:     val,
	})
	p.setSelectedAnnotation(len(p.annotations) - 1)
}

func (p *overlayPane) cancelTextEdit() {
	if !p.textEditing {
		return
	}
	p.textEditing = false
	p.textEditIdx = -1
	p.textEditVal = ""
	p.textEditNeedFocus = false
	p.textEditDragging = false
}

func (p *overlayPane) nudgeSelection(dxPx, dyPx int, resizeEnd, resizeStart bool, viewW, viewH float32) {
	if !p.hasSelection || viewW <= 0 || viewH <= 0 || p.capture.Image == nil {
		return
	}
	iw := float32(max(1, p.capture.Image.Bounds().Dx()))
	ih := float32(max(1, p.capture.Image.Bounds().Dy()))
	dx := float32(dxPx) * viewW / iw
	dy := float32(dyPx) * viewH / ih

	x0, y0, x1, y1 := p.normSel()
	const minDim float32 = 8
	switch {
	case resizeEnd:
		x1 = clamp32(x1+dx, x0+minDim, viewW)
		y1 = clamp32(y1+dy, y0+minDim, viewH)
	case resizeStart:
		x0 = clamp32(x0+dx, 0, x1-minDim)
		y0 = clamp32(y0+dy, 0, y1-minDim)
	default:
		w, h := x1-x0, y1-y0
		x0 = clamp32(x0+dx, 0, max(0, viewW-w))
		y0 = clamp32(y0+dy, 0, max(0, viewH-h))
		x1, y1 = x0+w, y0+h
	}
	p.selX0, p.selY0, p.selX1, p.selY1 = x0, y0, x1, y1
	p.effectDirty = true
	p.clearRedactCache()
	p.resetQRState()
}

func (p *overlayPane) activeColor() ui.Color {
	if p.colorIdx < 0 || p.colorIdx >= len(canvas.DefaultPalette) {
		return canvas.DefaultPalette[0].Color
	}
	return canvas.DefaultPalette[p.colorIdx].Color
}

func (p *overlayPane) normSel() (x0, y0, x1, y1 float32) {
	x0, x1 = p.selX0, p.selX1
	if x0 > x1 {
		x0, x1 = x1, x0
	}
	y0, y1 = p.selY0, p.selY1
	if y0 > y1 {
		y0, y1 = y1, y0
	}
	return x0, y0, x1, y1
}

func (p *overlayPane) dipToPxF(dx, dy, viewW, viewH float32) (float32, float32) {
	iw := float32(p.capture.Image.Bounds().Dx())
	ih := float32(p.capture.Image.Bounds().Dy())
	if viewW <= 0 || viewH <= 0 {
		return 0, 0
	}
	return dx * iw / viewW, dy * ih / viewH
}

func (p *overlayPane) dipToPx(dx, dy, viewW, viewH float32) (int, int) {
	px, py := p.dipToPxF(dx, dy, viewW, viewH)
	iw, ih := p.capture.Image.Bounds().Dx(), p.capture.Image.Bounds().Dy()
	return winapi.ClampInt(int(math.Round(float64(px))), 0, iw-1),
		winapi.ClampInt(int(math.Round(float64(py))), 0, ih-1)
}

func (p *overlayPane) dipRectToPx(r ui.Rect, viewW, viewH float32) image.Rectangle {
	x0, y0 := p.dipToPx(r.X, r.Y, viewW, viewH)
	x1, y1 := p.dipToPx(r.X+r.W, r.Y+r.H, viewW, viewH)
	return image.Rect(x0, y0, max(x0+1, x1), max(y0+1, y1))
}

// adaptGlassForRect runs Glasswork's 5x3 adapt.js sampler on the frozen desktop
// region directly behind a floating surface (accounting for the 42% dark veil
// outside the selection), picking Light or Dark crystal glass with WCAG 4.5:1 ink legibility!
func (p *overlayPane) adaptGlassForRect(r ui.Rect, viewW, viewH float32, prev *glasswork.Kind, hasPrev *bool) (glasswork.Surface, glasswork.InkColors) {
	pxBox := p.dipRectToPx(r, viewW, viewH)
	var clearRect image.Rectangle
	if p.hasSelection || p.dragMode == dragCreate {
		clearRect = p.selectionPxRect(viewW, viewH)
	}
	samp, ok := glasswork.SampleRegionWithVeil(p.capture.Image, pxBox, clearRect, 0.42)
	if !ok {
		return glasswork.Dark(), glasswork.KindDark.Inks()
	}
	kind := glasswork.PickKind(samp.Luminance, *prev, *hasPrev)
	*prev = kind
	*hasPrev = true
	ad := glasswork.Adapt(samp, kind)
	return glasswork.FromAdaptation(ad), kind.Inks()
}

func (p *overlayPane) selectionPxRect(viewW, viewH float32) image.Rectangle {
	x0, y0, x1, y1 := p.normSel()
	iw, ih := p.capture.Image.Bounds().Dx(), p.capture.Image.Bounds().Dy()
	if viewW <= 0 || viewH <= 0 {
		return image.Rectangle{}
	}
	px0 := winapi.ClampInt(int(math.Round(float64(x0)*float64(iw)/float64(viewW))), 0, iw)
	py0 := winapi.ClampInt(int(math.Round(float64(y0)*float64(ih)/float64(viewH))), 0, ih)
	px1 := winapi.ClampInt(int(math.Round(float64(x1)*float64(iw)/float64(viewW))), 0, iw)
	py1 := winapi.ClampInt(int(math.Round(float64(y1)*float64(ih)/float64(viewH))), 0, ih)
	return image.Rect(px0, py0, px1, py1).Canon()
}

func (p *overlayPane) shiftedAnnotations(selPx image.Rectangle) []canvas.Annotation {
	if len(p.annotations) == 0 {
		return nil
	}
	out := canvas.CloneAnnotations(p.annotations)
	dx, dy := -float32(selPx.Min.X), -float32(selPx.Min.Y)
	for i := range out {
		out[i].Translate(dx, dy)
	}
	return out
}

func (p *overlayPane) hasRasterAnnotations() bool {
	return canvas.HasRasterAnnotations(p.annotations)
}

func (p *overlayPane) ensureRasterCache(viewW, viewH float32) {
	if !p.hasSelection || !p.hasRasterAnnotations() {
		p.selEffectBmp = nil
		p.effectDirty = false
		return
	}
	// Avoid thrashing full-selection CropRGBA + blur/pixelate allocations on every
	// pointer-move frame while dragging/resizing the selection or moving a raster annotation.
	if p.dragMode != dragNone || p.movingAnn {
		return
	}
	r := p.selectionPxRect(viewW, viewH)
	if r.Dx() < 2 || r.Dy() < 2 {
		p.selEffectBmp = nil
		return
	}
	if !p.effectDirty && p.selEffectBmp != nil && p.selEffectRect == r {
		return
	}
	cropped := winapi.CropRGBA(p.capture.Image, r)
	if cropped == nil {
		return
	}
	processed := canvas.RenderRasterEffects(cropped, p.shiftedAnnotations(r))
	if p.selEffectBmp != nil {
		bw, bh := p.selEffectBmp.Size()
		if bw == processed.Bounds().Dx() && bh == processed.Bounds().Dy() {
			p.selEffectBmp.Update(processed)
		} else {
			p.selEffectBmp = ui.NewBitmap(processed)
		}
	} else {
		p.selEffectBmp = ui.NewBitmap(processed)
	}
	p.selEffectRect = r
	p.effectDirty = false
}

func (p *overlayPane) renderFinalSelection(viewW, viewH float32) *image.RGBA {
	return p.renderFinalSelectionOpts(viewW, viewH, true)
}

func (p *overlayPane) renderFinalSelectionOpts(viewW, viewH float32, allowShadow bool) *image.RGBA {
	r := p.selectionPxRect(viewW, viewH)
	if r.Dx() < 2 || r.Dy() < 2 {
		return nil
	}
	cropped := winapi.CropRGBA(p.capture.Image, r)
	if cropped == nil {
		return nil
	}
	out := cropped
	if len(p.annotations) > 0 {
		out = canvas.RenderComposite(cropped, p.shiftedAnnotations(r))
	}
	if p.cleanWindow {
		out = canvas.RenderCleanWindowInPlace(out, p.cleanWindowOptions(viewW, allowShadow))
	}
	return out
}

func (p *overlayPane) pushUndo() {
	p.undoStack = append(p.undoStack, canvas.CloneAnnotations(p.annotations))
	if len(p.undoStack) > 24 {
		p.undoStack = p.undoStack[len(p.undoStack)-24:]
	}
	p.redoStack = nil
}

func (p *overlayPane) undo() {
	p.cancelTextEdit()
	if len(p.undoStack) == 0 {
		return
	}
	p.redoStack = append(p.redoStack, canvas.CloneAnnotations(p.annotations))
	p.annotations = p.undoStack[len(p.undoStack)-1]
	p.undoStack = p.undoStack[:len(p.undoStack)-1]
	p.selectedAnnIdx = -1
	p.effectDirty = true
}

func (p *overlayPane) redo() {
	p.cancelTextEdit()
	if len(p.redoStack) == 0 {
		return
	}
	p.undoStack = append(p.undoStack, canvas.CloneAnnotations(p.annotations))
	p.annotations = p.redoStack[len(p.redoStack)-1]
	p.redoStack = p.redoStack[:len(p.redoStack)-1]
	p.selectedAnnIdx = -1
	p.effectDirty = true
}

func (p *overlayPane) commitCopy(viewW, viewH float32) {
	p.commitTextEdit()
	finalImg := p.renderFinalSelection(viewW, viewH)
	if finalImg == nil {
		return
	}
	app := p.session.app
	p.session.closeAll()
	pngBytes, err := canvas.EncodePNG(finalImg)
	if err == nil {
		_ = mygo.Clipboard.WriteImage(pngBytes)
	}
	app.AddHistoryEntryWithPNG(finalImg, pngBytes, "快捷截图")
	app.NotifyToast(fmt.Sprintf("已复制 %d × %d 到剪贴板", finalImg.Bounds().Dx(), finalImg.Bounds().Dy()))
}

func (p *overlayPane) commitEdit(viewW, viewH float32) {
	p.commitTextEdit()
	r := p.selectionPxRect(viewW, viewH)
	if r.Dx() < 2 || r.Dy() < 2 {
		return
	}
	cropped := winapi.CropRGBA(p.capture.Image, r)
	anns := p.shiftedAnnotations(r)
	if p.cleanWindow && cropped != nil {
		opts := p.cleanWindowOptions(viewW, true)
		cropped = canvas.RenderCleanWindowInPlace(cropped, opts)
		if opts.Shadow {
			padX, padTop, _ := canvas.CleanWindowShadowPadding(opts.Scale)
			for i := range anns {
				anns[i].Translate(float32(padX), float32(padTop))
			}
		}
	}
	app := p.session.app
	p.session.closeAll()
	app.OpenImageInEditorWithAnnotations(cropped, anns, "截图编辑")
}

func (p *overlayPane) commitPin(viewW, viewH float32) {
	p.commitTextEdit()
	// Pin windows already supply their own frameless rounded card and native shadow.
	finalImg := p.renderFinalSelectionOpts(viewW, viewH, false)
	if finalImg == nil {
		return
	}
	x0, y0, _, _ := p.normSel()
	pinX := p.display.Bounds.X + int(math.Round(float64(x0)))
	pinY := p.display.Bounds.Y + int(math.Round(float64(y0)))
	scale := p.display.ScaleFactor
	if scale <= 0 {
		scale = 1
	}
	app := p.session.app
	p.session.closeAll()
	pngBytes, _ := canvas.EncodePNG(finalImg)
	app.AddHistoryEntryWithPNG(finalImg, pngBytes, "桌面贴图")
	app.OpenPinWithPNG(finalImg, pngBytes, pinX, pinY, scale)
}

func (p *overlayPane) commitSave(viewW, viewH float32) {
	p.commitTextEdit()
	finalImg := p.renderFinalSelection(viewW, viewH)
	if finalImg == nil {
		return
	}
	app := p.session.app
	p.session.closeAll()
	app.AddHistoryEntry(finalImg, "已保存截图")
	go app.SaveImagePreferred(finalImg, nil, nil)
}

func (p *overlayPane) commitSaveHDR(viewW, viewH float32) {
	if p.capture.HDR == nil {
		p.commitSave(viewW, viewH)
		return
	}
	p.commitTextEdit()
	r := p.selectionPxRect(viewW, viewH)
	if r.Dx() < 2 || r.Dy() < 2 {
		return
	}
	hdrCrop := p.capture.HDR.Crop(r)
	if hdrCrop == nil {
		p.commitSave(viewW, viewH)
		return
	}
	sdrPreview := winapi.CropRGBA(p.capture.Image, r)
	app := p.session.app
	p.session.closeAll()
	if sdrPreview != nil {
		app.AddHistoryEntry(sdrPreview, "HDR 原图")
	}
	go app.SaveHDRPreferred(hdrCrop, nil)
}

func (p *overlayPane) toggleLiveOCR(viewW, viewH float32) {
	p.commitTextEdit()
	if p.liveOCR.Active {
		p.exitLiveOCR()
		return
	}
	p.activeTool = canvas.ToolSelect
	p.selectedAnnIdx = -1
	eng := ocr.EngineSystem
	if p.session != nil && p.session.app != nil {
		eng = p.session.app.OCREngine()
	}
	p.startLiveOCR(viewW, viewH, eng, false)
}

func (p *overlayPane) exitLiveOCR() {
	p.liveOCR.Exit()
}

func (p *overlayPane) startLiveOCR(viewW, viewH float32, eng ocr.Engine, force bool) {
	if !p.hasSelection || p.capture.Image == nil {
		return
	}
	relPx := p.selectionPxRect(viewW, viewH)
	winRef := p.win
	p.liveOCR.StartAsync(p.session.app, p.capture.Image, relPx, eng, force, func() {
		if winRef != nil {
			winRef.Update(func() {})
		}
	})
}

func (p *overlayPane) drainPendingLiveOCR() {
	p.liveOCR.Drain(p.capture.Image, func(res winapi.OCRResult, region image.Rectangle) {
		p.cacheSmartRedactWords(res.Words, region)
	})
}

func (p *overlayPane) cacheSmartRedactWords(words []winapi.OCRWord, selRect image.Rectangle) {
	if p.capture.Image == nil || len(words) == 0 {
		return
	}
	shifted := make([]winapi.OCRWord, 0, len(words))
	for _, w := range words {
		shifted = append(shifted, winapi.OCRWord{
			Text: w.Text,
			Rect: w.Rect.Add(selRect.Min),
		})
	}
	p.ocrWords, p.ocrLines = redact.BuildInteractiveTokens(shifted, p.capture.Image)
	p.ocrSelRect = selRect
}

func (p *overlayPane) copyLiveOCRText(closeAfter bool) {
	txt, _ := p.liveOCR.TextForCopy()
	if strings.TrimSpace(txt) == "" {
		return
	}
	n := len([]rune(txt))
	mygo.Clipboard.WriteText(txt)
	if closeAfter {
		app := p.session.app
		p.session.closeAll()
		if app != nil {
			app.NotifyToast(fmt.Sprintf("已复制 %d 字到剪贴板", n))
		}
		return
	}
	p.setRedactNotice(fmt.Sprintf("已复制 %d 字", n))
}

func (p *overlayPane) openLiveOCRTextWindow(viewW, viewH float32) {
	txt := p.liveOCR.AllText()
	lines := p.liveOCR.LineCount()
	eng := p.liveOCR.Engine
	finalImg := p.renderFinalSelection(viewW, viewH)
	app := p.session.app
	p.session.closeAll()
	if app == nil {
		return
	}
	if strings.TrimSpace(txt) != "" {
		app.OpenOCRTextWindow(finalImg, txt, lines, eng)
		return
	}
	if finalImg != nil {
		app.RecognizeTextFromImage(finalImg)
	}
}

func (p *overlayPane) commitLongCapture(viewW, viewH float32) {
	p.commitTextEdit()
	relPx := p.selectionPxRect(viewW, viewH)
	if relPx.Dx() < 24 || relPx.Dy() < 24 {
		return
	}
	x0, y0, x1, y1 := p.normSel()
	var firstFrame *image.RGBA
	if p.capture.HDR != nil {
		// Tone-map the selected sub-region directly so Frame 0 uses the selection's
		// own peak rather than an unrelated HDR highlight elsewhere on the monitor.
		if hdrCrop := p.capture.HDR.Crop(relPx); hdrCrop != nil {
			firstFrame = winapi.ToneMapHDRToSDR(hdrCrop)
		}
	}
	if firstFrame == nil {
		firstFrame = winapi.CropRGBA(p.capture.Image, relPx)
	}
	physRect := relPx.Add(p.capture.Monitor.Bounds.Min)
	selDip := ui.Rect{X: x0, Y: y0, W: x1 - x0, H: y1 - y0}
	disp := p.display
	app := p.session.app

	// Hand foreground focus directly to the target window underneath the selected
	// region WHILE Koma's overlay still holds the Windows foreground lock!
	cx := (physRect.Min.X + physRect.Max.X) / 2
	cy := (physRect.Min.Y + physRect.Max.Y) / 2
	winapi.ActivateWindowAt(cx, cy)

	p.session.closeAll()
	go func() {
		sleepMs(40)
		app.StartScrollCapture(ScrollCaptureParams{
			Display:    disp,
			SelDip:     selDip,
			PhysRect:   physRect,
			FirstFrame: firstFrame,
		})
	}()
}

func (p *overlayPane) resetSelection() {
	p.cancelTextEdit()
	p.hasSelection = false
	p.hasBarKind = false
	p.dragMode = dragNone
	p.drawing = false
	p.movingAnn = false
	p.moveAnnMoved = false
	p.moveAnnUndoPushed = false
	p.moveAnnFromTextTool = false
	p.moveAnnWasSelected = false
	p.selectedAnnIdx = -1
	p.activeTool = canvas.ToolSelect
	p.cleanWindow = false
	p.cleanWindowAuto = false
	p.cleanWindowBadge = false
	p.cleanWindowShadow = false
	p.cleanWindowRadius = 0
	p.lastBadgeRect = ui.Rect{}
	p.annotations = nil
	p.undoStack = nil
	p.redoStack = nil
	p.nextCounter = 1
	p.selEffectBmp = nil
	p.clearRedactCache()
	p.resetQRState()
}

func (p *overlayPane) setRedactNotice(msg string) {
	p.redactNotice = msg
	p.redactUntil = time.Now().Add(2600 * time.Millisecond)
}

func (p *overlayPane) isRedactBusy() bool {
	p.redactMu.Lock()
	busy := p.redactBusy
	p.redactMu.Unlock()
	return busy
}

func (p *overlayPane) drainPendingRedact() {
	p.redactMu.Lock()
	out := p.pendingRedact
	gen := p.redactGen
	p.pendingRedact = nil
	p.redactMu.Unlock()
	if out == nil || out.gen != gen {
		return
	}
	if out.errMsg != "" {
		p.setRedactNotice(out.errMsg)
		return
	}
	p.liveOCR.CacheResult(out.res, out.eng, out.selRect)
	n := p.applySmartRedactWords(out.words, out.selRect, out.kind, out.style, out.blockSize)
	if n > 0 {
		p.setRedactNotice(fmt.Sprintf("已智能打码 %d 处", n))
	} else {
		p.setRedactNotice("未发现敏感信息 · 点击文字可单独打码")
	}
}

func (p *overlayPane) applySmartRedactWords(words []winapi.OCRWord, selRect image.Rectangle, kind canvas.Tool, style canvas.MosaicStyle, blockSize int) int {
	if p.capture.Image == nil {
		return 0
	}
	// Shift OCR words from selection-local coords into full monitor pixel space and
	// build semantically split, ink-tightened interactive word & whole-line caches.
	shifted := make([]winapi.OCRWord, 0, len(words))
	for _, w := range words {
		shifted = append(shifted, winapi.OCRWord{
			Text: w.Text,
			Rect: w.Rect.Add(selRect.Min),
		})
	}
	p.ocrWords, p.ocrLines = redact.BuildInteractiveTokens(shifted, p.capture.Image)
	p.ocrSelRect = selRect

	var customKWs []string
	if p.session != nil && p.session.app != nil {
		customKWs = redact.ParseKeywords(p.session.app.RedactKeywords())
	}
	localBounds := image.Rect(0, 0, selRect.Dx(), selRect.Dy())
	candidates := buildRedactionAnnotations(words, localBounds, p.capture.Image, selRect.Min.X, selRect.Min.Y, customKWs, kind, style, blockSize, &p.nextAnnID)
	added := filterNonOverlappingRedactions(p.annotations, candidates)
	if len(added) == 0 {
		return 0
	}
	p.pushUndo()
	p.annotations = append(p.annotations, added...)
	p.selectedAnnIdx = -1
	p.effectDirty = true
	return len(added)
}

func (p *overlayPane) triggerSmartRedact(viewW, viewH float32) {
	if !p.hasSelection || p.capture.Image == nil {
		return
	}
	p.commitTextEdit()
	p.exitLiveOCR()
	kind := p.activeTool
	if kind != canvas.ToolBlur {
		kind = canvas.ToolPixelate
		p.activeTool = canvas.ToolPixelate
	}
	style := p.mosaicStyle
	bs := int(math.Round(p.blockSize))
	relPx := p.selectionPxRect(viewW, viewH)
	if relPx.Dx() < 8 || relPx.Dy() < 8 {
		return
	}

	// Fast path: reuse already-refined cached OCR words without re-running token/ink passes.
	if len(p.ocrWords) > 0 && p.ocrSelRect == relPx {
		var customKWs []string
		if p.session != nil && p.session.app != nil {
			customKWs = redact.ParseKeywords(p.session.app.RedactKeywords())
		}
		candidates := buildRedactionAnnotations(p.ocrWords, p.capture.Image.Bounds(), p.capture.Image, 0, 0, customKWs, kind, style, bs, &p.nextAnnID)
		added := filterNonOverlappingRedactions(p.annotations, candidates)
		if len(added) > 0 {
			p.pushUndo()
			p.annotations = append(p.annotations, added...)
			p.selectedAnnIdx = -1
			p.effectDirty = true
			p.setRedactNotice(fmt.Sprintf("已智能打码 %d 处", len(added)))
		} else {
			p.setRedactNotice("未发现新的敏感信息")
		}
		return
	}

	p.redactMu.Lock()
	if p.redactBusy {
		p.redactMu.Unlock()
		return
	}
	p.redactBusy = true
	p.redactGen++
	gen := p.redactGen
	p.redactMu.Unlock()

	crop := winapi.CropRGBA(p.capture.Image, relPx)
	appRef := p.session.app
	winRef := p.win
	go func() {
		var out pendingRedactOutcome
		out.gen = gen
		out.selRect = relPx
		out.kind = kind
		out.style = style
		out.blockSize = bs
		if appRef == nil {
			out.errMsg = "离线识别不可用"
		} else {
			res, usedEng, err := appRef.RecognizeOCR(crop)
			if err != nil {
				out.errMsg = "识别失败"
			} else {
				out.res = res
				out.eng = usedEng
				out.words = res.Words
			}
		}
		p.redactMu.Lock()
		if p.redactGen == gen {
			p.redactBusy = false
			p.pendingRedact = &out
		}
		p.redactMu.Unlock()
		if winRef != nil {
			winRef.Update(func() {})
		}
	}()
}

func filterNonOverlappingRedactions(existing, candidates []canvas.Annotation) []canvas.Annotation {
	if len(candidates) == 0 {
		return nil
	}
	out := make([]canvas.Annotation, 0, len(candidates))
	for _, cand := range candidates {
		cMinX, cMinY, cMaxX, cMaxY := cand.Bounds()
		cr := image.Rect(int(cMinX), int(cMinY), int(cMaxX), int(cMaxY))
		cArea := cr.Dx() * cr.Dy()
		if cArea <= 0 {
			continue
		}
		dup := false
		for _, ex := range existing {
			if ex.Kind != canvas.ToolPixelate && ex.Kind != canvas.ToolBlur {
				continue
			}
			eMinX, eMinY, eMaxX, eMaxY := ex.Bounds()
			er := image.Rect(int(eMinX), int(eMinY), int(eMaxX), int(eMaxY))
			inter := cr.Intersect(er)
			if !inter.Empty() && float64(inter.Dx()*inter.Dy())/float64(cArea) >= 0.72 {
				dup = true
				break
			}
		}
		if !dup {
			out = append(out, cand)
		}
	}
	return out
}
