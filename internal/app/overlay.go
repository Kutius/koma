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
	"koma/internal/ocr"
	"koma/internal/plugin"
	"koma/internal/qr"
	"koma/internal/winapi"
)

type overlayCaptureMode uint8

const (
	captureModeArea overlayCaptureMode = iota
	captureModeLong
	captureModeOCR
	captureModeRepeatLast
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
	seededHover    bool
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
	rootHandle    ui.Handle
	surfaceHandle ui.Handle
	hadSnapTarget bool
	lastViewW     float32
	lastViewH     float32

	// Release-gated exit state: defer window destruction until the paired mouse/key
	// release arrives so WM_RBUTTONUP (WM_CONTEXTMENU), WM_LBUTTONUP, and WM_KEYUP
	// never leak through to the underlying desktop or application window.
	pendingRightExit      bool
	pendingDblClickCopy   bool
	lastKeyDown           ui.Key
	lastKeyCode           ui.KeyCode
	pendingKeyCloseKey    ui.Key
	pendingKeyCloseCode   ui.KeyCode
	pendingKeyCloseAction func()

	// In-place QQ-style annotation state (monitor physical pixels)
	activeTool canvas.Tool
	annotSession

	// Offline smart redaction & in-place Live Text OCR state (scoped to current selection)
	smartRedactState
	redactNotice        string
	redactUntil         time.Time
	liveOCR             liveTextState
	liveOCRSkipAutoCopy bool
	pluginMenuOpen      bool

	// Silent background QR code detection state (scoped to current selection)
	qrMu          sync.Mutex
	qrGen         uint64
	qrCancel      context.CancelFunc
	qrScannedRect image.Rectangle
	qrResult      qr.Result
	qrFound       bool
	qrPending     *pendingQROutcome
	measuredQRW   float32

	undoStack [][]canvas.Annotation
	redoStack [][]canvas.Annotation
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

	s.app.LogEvent("overlay", "close panes=%d", len(panes))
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

func (s *overlaySession) getCaptureMode() overlayCaptureMode {
	if s == nil {
		return captureModeArea
	}
	s.closedMu.Lock()
	m := s.captureMode
	s.closedMu.Unlock()
	return m
}

func (s *overlaySession) setCaptureMode(m overlayCaptureMode) {
	if s == nil {
		return
	}
	s.closedMu.Lock()
	s.captureMode = m
	s.closedMu.Unlock()
}

// triggerOCRReentry handles pressing the global OCR hotkey while a capture overlay
// is already open: if a selection already exists, launch Live Text OCR immediately;
// otherwise promote the session to direct OCR capture mode.
func (s *overlaySession) triggerOCRReentry() {
	if s == nil {
		return
	}
	s.closedMu.Lock()
	if s.closed {
		s.closedMu.Unlock()
		return
	}
	panes := append([]*overlayPane(nil), s.panes...)
	hover := s.hoverPane
	s.closedMu.Unlock()

	var selected *overlayPane
	for _, p := range panes {
		if p.hasSelection {
			selected = p
			break
		}
	}
	if selected != nil {
		run := func() {
			if s.isClosed() || !selected.hasSelection || selected.textEditing {
				return
			}
			vw, vh := selected.lastViewW, selected.lastViewH
			if vw <= 0 || vh <= 0 {
				vw = float32(selected.display.Bounds.Width)
				vh = float32(selected.display.Bounds.Height)
			}
			selected.liveOCRSkipAutoCopy = false
			selected.toggleLiveOCR(vw, vh)
		}
		if selected.win != nil {
			selected.win.Update(run)
		} else {
			run()
		}
		return
	}

	s.setCaptureMode(captureModeOCR)
	if hover != nil {
		hover.invalidateWin()
	}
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
	changed := p.mouseInside || p.seededHover || p.hoveredWinIdx >= 0 || len(p.snapStack) > 0 || p.hadSnapTarget || p.lastMeasure.Valid
	p.mouseInside = false
	p.seededHover = false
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

func (p *overlayPane) seedInitialCursorFromScreen(cur mygo.Point, physPt image.Point, hasPhys bool) {
	if p == nil {
		return
	}
	viewW := float32(p.display.Bounds.Width)
	viewH := float32(p.display.Bounds.Height)
	if (viewW <= 0 || viewH <= 0) && p.capture.Image != nil {
		scale := float32(p.display.ScaleFactor)
		if scale <= 0 {
			scale = 1
		}
		viewW = float32(p.capture.Image.Bounds().Dx()) / scale
		viewH = float32(p.capture.Image.Bounds().Dy()) / scale
	}
	if viewW <= 0 || viewH <= 0 {
		return
	}
	monB := p.capture.Monitor.Bounds
	var lx, ly float32
	if hasPhys && !monB.Empty() && physPt.In(monB) {
		lx = float32(physPt.X-monB.Min.X) * viewW / float32(monB.Dx())
		ly = float32(physPt.Y-monB.Min.Y) * viewH / float32(monB.Dy())
	} else {
		lx = float32(cur.X - p.display.Bounds.X)
		ly = float32(cur.Y - p.display.Bounds.Y)
	}
	p.seedInitialCursor(lx, ly, viewW, viewH)
}

func (p *overlayPane) seedInitialCursor(localX, localY, viewW, viewH float32) {
	if p == nil || viewW <= 0 || viewH <= 0 {
		return
	}
	p.mouseX = clamp32(localX, 0, viewW)
	p.mouseY = clamp32(localY, 0, viewH)
	p.mouseInside = true
	p.seededHover = true
	p.lastViewW, p.lastViewH = viewW, viewH
	if p.snapEnabled {
		p.refreshSnapStack(p.mouseX, p.mouseY, viewW, viewH)
	}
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
	p.pendingRightExit = false
	p.pendingDblClickCopy = false
	p.pendingKeyCloseKey = 0
	p.pendingKeyCloseCode = 0
	p.pendingKeyCloseAction = nil
	p.clearRedactCache()
	p.resetQRState()
}

func (p *overlayPane) armKeyClose(c *ui.Context, fallbackKey ui.Key, fn func()) {
	if fn == nil {
		return
	}
	// Only defer until InputKeyUp when an element inside root holds focus so
	// root.ObserveInput is guaranteed to receive the matching release event.
	if !p.rootHandle.FocusWithin(c) {
		fn()
		return
	}
	key := p.lastKeyDown
	if key == 0 {
		key = fallbackKey
	}
	if key == 0 && p.lastKeyCode == 0 {
		fn()
		return
	}
	p.pendingKeyCloseKey = key
	p.pendingKeyCloseCode = p.lastKeyCode
	p.pendingKeyCloseAction = fn
}

func (p *overlayPane) matchesPendingKeyClose(ev ui.InputEvent) bool {
	if p.pendingKeyCloseAction == nil {
		return false
	}
	if p.pendingKeyCloseKey != 0 && ev.Key == p.pendingKeyCloseKey {
		return true
	}
	return p.pendingKeyCloseCode != 0 && ev.Code == p.pendingKeyCloseCode
}

func (p *overlayPane) flushPendingKeyClose() {
	fn := p.pendingKeyCloseAction
	p.pendingKeyCloseAction = nil
	p.pendingKeyCloseKey = 0
	p.pendingKeyCloseCode = 0
	if fn != nil {
		fn()
	}
}

func (p *overlayPane) clearRedactCache() {
	p.clearSmartRedact()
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
// If a capture overlay is already open, it triggers OCR directly on the active selection
// (or promotes the open session to direct OCR mode if not yet selected).
func (a *App) StartOCRCapture(hideEditorFirst bool) {
	a.mu.Lock()
	ov := a.activeOverlay
	a.mu.Unlock()
	if ov != nil {
		ov.triggerOCRReentry()
		return
	}
	a.startAreaCaptureMode(hideEditorFirst, captureModeOCR)
}

// RepeatLastAreaCapture launches the capture overlay pre-framed to the exact last committed
// pixel selection so repeated before/after comparisons take a single keystroke.
func (a *App) RepeatLastAreaCapture(hideEditorFirst bool) {
	if !a.HasLastCaptureRegion() {
		a.StartAreaCapture(hideEditorFirst)
		return
	}
	a.startAreaCaptureMode(hideEditorFirst, captureModeRepeatLast)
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

		// Run monitor pixel capture, top-level window enumeration, and display/cursor
		// discovery concurrently so window snapping metadata adds zero serial latency.
		var (
			captures []winapi.MonitorCapture
			capErr   error
			winList  []winapi.WindowInfo
			displays []mygo.Display
			cur      mygo.Point
			physPt   image.Point
			hasPhys  bool
			wg       sync.WaitGroup
		)
		wg.Add(3)
		go func() {
			defer wg.Done()
			captures, capErr = winapi.CaptureAllMonitors()
		}()
		go func() {
			defer wg.Done()
			winList = winapi.ListVisibleWindows()
		}()
		go func() {
			defer wg.Done()
			displays = mygo.Screen.Displays()
			cur = mygo.Screen.CursorScreenPoint()
			if px, py, ok := winapi.GetCursorPosPx(); ok {
				physPt, hasPhys = image.Pt(px, py), true
			}
		}()
		wg.Wait()

		if capErr != nil || len(captures) == 0 {
			if hideEditorFirst && wasEditorVisible {
				a.ShowEditor()
			}
			return
		}

		session := &overlaySession{
			app:         a,
			windows:     winList,
			captureMode: mode,
		}
		a.mu.Lock()
		a.activeOverlay = session
		a.mu.Unlock()

		pairs := matchDisplaysToCaptures(displays, captures)
		a.LogEvent("overlay", "open mode=%d displays=%d captures=%d", mode, len(displays), len(captures))
		for _, pair := range pairs {
			pane := newOverlayPane(session, pair.display, pair.capture, winList)
			session.panes = append(session.panes, pane)
		}

		// Pre-seed the active monitor's cursor & snap target BEFORE creating its window
		// so Frame 0 already renders the snapped selection frame and pixel loupe without
		// waiting for a follow-up WM_MOUSEMOVE, and open the active monitor first.
		active := nearestOverlayPane(session.panes, cur)
		if mode == captureModeRepeatLast {
			if lastRect, lastMon, ok := a.LastCaptureRegion(); ok {
				target := active
				if lastMon != "" {
					for _, pane := range session.panes {
						if pane.capture.Monitor.DeviceName == lastMon {
							target = pane
							break
						}
					}
				}
				if target != nil && target.applyPixelSelection(lastRect, float32(target.display.Bounds.Width), float32(target.display.Bounds.Height)) {
					active = target
				}
			}
		}
		if active != nil {
			session.hoverPane = active
			if !active.hasSelection {
				active.seedInitialCursorFromScreen(cur, physPt, hasPhys)
			}
		}

		openPane := func(p *overlayPane, inactive bool) {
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
				Hidden:        inactive,
				Content:       ui.View(p.view),
			})
			p.win = w
			if inactive {
				w.ShowInactive()
			}
			w.OnBlur(func() {
				p.flushPendingKeyClose()
			})
			w.OnClosed(func() {
				session.closeAll()
			})
		}

		if active != nil {
			openPane(active, false)
		}
		for _, pane := range session.panes {
			if pane == active {
				continue
			}
			openPane(pane, true)
		}
		if active != nil && active.win != nil {
			active.win.Focus()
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
	return h.pane.applyAndCache(h.pane.sessionApp(), h.pane.capture.Image, words, h.pane.capture.Image.Bounds(), h.pane.activeTool, h.pane.mosaicStyle, int(math.Round(h.pane.blockSize)), &h.pane.annotSession)
}
func (h *TestOverlayHandle) LiveOCRActive() bool        { return h.pane.liveOCR.Active }
func (h *TestOverlayHandle) LiveOCRSelectedText() string { return h.pane.liveOCR.SelectedText() }
func (h *TestOverlayHandle) LiveOCRAllText() string      { return h.pane.liveOCR.AllText() }
func (h *TestOverlayHandle) Closed() bool                { return h.pane.session.isClosed() }

// AttachActiveOverlayForTest registers this test overlay as a.activeOverlay so tests can
// verify global HotkeyOCR re-entry while an overlay is open.
func (h *TestOverlayHandle) AttachActiveOverlayForTest() {
	if app := h.pane.sessionApp(); app != nil {
		app.mu.Lock()
		app.activeOverlay = h.pane.session
		app.mu.Unlock()
	}
}

// DeliverLiveOCRResultForTest injects a finished async OCR job so the next frame drains
// it through the real production completion path (including auto-copy).
func (h *TestOverlayHandle) DeliverLiveOCRResultForTest(res winapi.OCRResult, errMsg string) {
	sel := h.pane.selectionPxRect(h.pane.lastViewW, h.pane.lastViewH)
	if sel.Empty() && h.pane.capture.Image != nil {
		sel = h.pane.capture.Image.Bounds()
	}
	eng := ocr.EngineSystem
	if app := h.pane.sessionApp(); app != nil {
		eng = app.OCREngine()
	}
	if !h.pane.liveOCR.Active {
		h.pane.liveOCR.BeginLoading(eng, false)
	}
	h.pane.liveOCR.mu.Lock()
	h.pane.liveOCR.gen++
	gen := h.pane.liveOCR.gen
	h.pane.liveOCR.pending = &pendingLiveOCRJob{
		gen:    gen,
		region: sel,
		res:    res,
		eng:    eng,
		errMsg: errMsg,
	}
	h.pane.liveOCR.mu.Unlock()
}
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
	h.pane.selectedIdx = -1
	h.pane.liveOCR.CacheResult(res, eng, sel)
	h.pane.cacheSmartRedactWords(h.pane.capture.Image, res.Words, sel)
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
	h.pane.selectedIdx = -1
	h.pane.liveOCR.BeginLoading(ocr.EngineSystem, darkBg)
	h.pane.liveOCR.ScanStart = time.Now().Add(-520 * time.Millisecond)
}
func (h *TestOverlayHandle) SelectedAnnIdx() int { return h.pane.selectedIdx }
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

func newTestOverlayPane(a *App, img *image.RGBA, mode overlayCaptureMode) *overlayPane {
	session := &overlaySession{app: a, captureMode: mode}
	w, h := img.Bounds().Dx(), img.Bounds().Dy()
	disp := mygo.Display{Bounds: mygo.Rectangle{Width: w, Height: h}, ScaleFactor: 1, Primary: true}
	cap := winapi.MonitorCapture{
		Monitor: winapi.Monitor{Bounds: image.Rect(0, 0, w, h), DPI: 96, Scale: 1, Primary: true},
		Image:   img,
	}
	p := newOverlayPane(session, disp, cap, nil)
	session.panes = []*overlayPane{p}
	return p
}

// NewTestOverlayView builds a headless-testable overlay view with a preselected
// region and tool state for visual QA and automated click verification.
func NewTestOverlayView(a *App, img *image.RGBA, activeTool canvas.Tool) *TestOverlayHandle {
	p := newTestOverlayPane(a, img, captureModeArea)
	p.hasSelection = true
	p.selX0, p.selY0, p.selX1, p.selY1 = 140, 70, 740, 410
	p.activeTool = activeTool
	p.annotations = []canvas.Annotation{
		{ID: 1, Kind: canvas.ToolPixelate, Start: canvas.PointF{X: 658, Y: 126}, End: canvas.PointF{X: 735, Y: 158}, BlockSize: 10},
		{ID: 2, Kind: canvas.ToolArrow, Start: canvas.PointF{X: 540, Y: 132}, End: canvas.PointF{X: 642, Y: 140}, Color: ui.Hex("#FF3B30"), StrokeWidth: 4},
		{ID: 3, Kind: canvas.ToolRect, Start: canvas.PointF{X: 238, Y: 80}, End: canvas.PointF{X: 430, Y: 192}, Color: ui.Hex("#007AFF"), StrokeWidth: 3, Rounded: true},
		{ID: 4, Kind: canvas.ToolCounter, Start: canvas.PointF{X: 242, Y: 84}, Color: ui.Hex("#007AFF"), CounterNum: 1},
	}
	p.effectDirty = true
	return &TestOverlayHandle{pane: p, View: p.view}
}

// NewTestOCROverlayView builds a headless-testable overlay view in direct OCR
// capture mode (no initial selection) so tests can verify drag-to-OCR behavior.
func NewTestOCROverlayView(a *App, img *image.RGBA) *TestOverlayHandle {
	p := newTestOverlayPane(a, img, captureModeOCR)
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

	p := &overlayPane{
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
	}
	p.annotSession = newAnnotSession(32, p.pushUndo, func() { p.effectDirty = true })
	return p
}

func (p *overlayPane) beginInlineTextEdit(idx int) {
	if p.annotSession.beginInlineTextEdit(idx) {
		p.activeTool = canvas.ToolText
	}
}

func (p *overlayPane) toggleTool(t canvas.Tool) {
	p.commitTextEdit()
	p.exitLiveOCR()
	p.cancelEyedropper()
	p.resetResizeState()
	if p.activeTool == t || (t == canvas.ToolArrow && p.activeTool == canvas.ToolLine) {
		p.activeTool = canvas.ToolSelect
	} else {
		p.activeTool = t
		p.selectedIdx = -1
	}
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

func (p *overlayPane) normSel() (float32, float32, float32, float32) {
	return normRectF(p.selX0, p.selY0, p.selX1, p.selY1)
}

func (p *overlayPane) dipToPxF(dx, dy, viewW, viewH float32) (float32, float32) {
	if p.capture.Image == nil || viewW <= 0 || viewH <= 0 {
		return 0, 0
	}
	iw := float32(p.capture.Image.Bounds().Dx())
	ih := float32(p.capture.Image.Bounds().Dy())
	return dx * iw / viewW, dy * ih / viewH
}

func (p *overlayPane) dipToPx(dx, dy, viewW, viewH float32) (int, int) {
	if p.capture.Image == nil {
		return 0, 0
	}
	px, py := p.dipToPxF(dx, dy, viewW, viewH)
	iw, ih := p.capture.Image.Bounds().Dx(), p.capture.Image.Bounds().Dy()
	if iw <= 0 || ih <= 0 {
		return 0, 0
	}
	return winapi.ClampInt(int(math.Round(float64(px))), 0, iw-1),
		winapi.ClampInt(int(math.Round(float64(py))), 0, ih-1)
}

func (p *overlayPane) dipRectToPx(r ui.Rect, viewW, viewH float32) image.Rectangle {
	if p.capture.Image == nil {
		return image.Rectangle{}
	}
	x0, y0 := p.dipToPx(r.X, r.Y, viewW, viewH)
	x1, y1 := p.dipToPx(r.X+r.W, r.Y+r.H, viewW, viewH)
	return image.Rect(x0, y0, max(x0+1, x1), max(y0+1, y1))
}

// adaptGlassForRect runs Glasswork's 5x3 adapt.js sampler on the frozen desktop
// region directly behind a floating surface (accounting for the 42% dark veil
// outside the selection), picking Light or Dark crystal glass with WCAG 4.5:1 ink legibility!
func (p *overlayPane) adaptGlassForRect(r ui.Rect, viewW, viewH float32, prev *glasswork.Kind, hasPrev *bool) (glasswork.Surface, glasswork.InkColors) {
	if p.capture.Image == nil {
		return glasswork.Dark(), glasswork.KindDark.Inks()
	}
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
	if p.capture.Image == nil || viewW <= 0 || viewH <= 0 {
		return image.Rectangle{}
	}
	x0, y0, x1, y1 := p.normSel()
	iw, ih := p.capture.Image.Bounds().Dx(), p.capture.Image.Bounds().Dy()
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
	// pointer-move frame while dragging/resizing the selection or moving/resizing a raster annotation.
	if p.dragMode != dragNone || p.movingAnn || p.isResizingAnn() {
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

func (p *overlayPane) applyHistoryStep(from, to *[][]canvas.Annotation) {
	p.cancelTextEdit()
	if len(*from) == 0 {
		return
	}
	*to = append(*to, canvas.CloneAnnotations(p.annotations))
	p.annotations = (*from)[len(*from)-1]
	*from = (*from)[:len(*from)-1]
	p.selectedIdx = -1
	p.effectDirty = true
}

func (p *overlayPane) undo() { p.applyHistoryStep(&p.undoStack, &p.redoStack) }
func (p *overlayPane) redo() { p.applyHistoryStep(&p.redoStack, &p.undoStack) }

func (p *overlayPane) rememberSelection(viewW, viewH float32) {
	if app := p.sessionApp(); app != nil {
		if r := p.selectionPxRect(viewW, viewH); r.Dx() >= 4 && r.Dy() >= 4 {
			app.RecordLastCaptureRegion(p.capture.Monitor.DeviceName, r)
		}
	}
}

func (p *overlayPane) applyPixelSelection(pxRect image.Rectangle, viewW, viewH float32) bool {
	if p.capture.Image == nil || viewW <= 0 || viewH <= 0 {
		return false
	}
	imgB := p.capture.Image.Bounds()
	clamped := pxRect.Intersect(image.Rect(0, 0, imgB.Dx(), imgB.Dy()))
	if clamped.Dx() < 4 || clamped.Dy() < 4 {
		return false
	}
	iw := float32(max(1, imgB.Dx()))
	ih := float32(max(1, imgB.Dy()))
	sx, sy := viewW/iw, viewH/ih
	p.selX0 = clamp32(float32(clamped.Min.X)*sx, 0, viewW)
	p.selY0 = clamp32(float32(clamped.Min.Y)*sy, 0, viewH)
	p.selX1 = clamp32(float32(clamped.Max.X)*sx, 0, viewW)
	p.selY1 = clamp32(float32(clamped.Max.Y)*sy, 0, viewH)
	if p.selX1-p.selX0 < 4 || p.selY1-p.selY0 < 4 {
		return false
	}
	p.hasSelection = true
	p.dragMode = dragNone
	p.effectDirty = true
	return true
}

func (p *overlayPane) applyLastCaptureRegion(viewW, viewH float32) bool {
	app := p.sessionApp()
	if app == nil {
		return false
	}
	rect, mon, ok := app.LastCaptureRegion()
	if !ok {
		return false
	}
	if mon != "" && p.capture.Monitor.DeviceName != "" && mon != p.capture.Monitor.DeviceName {
		// Different monitor than last capture; still allow if rect fits cleanly inside this monitor.
		b := p.capture.Image.Bounds()
		if rect.Max.X > b.Dx() || rect.Max.Y > b.Dy() {
			return false
		}
	}
	return p.applyPixelSelection(rect, viewW, viewH)
}

func (p *overlayPane) commitCopy(viewW, viewH float32) {
	p.commitTextEdit()
	p.rememberSelection(viewW, viewH)
	finalImg := p.renderFinalSelection(viewW, viewH)
	if finalImg == nil {
		return
	}
	app := p.session.app
	p.session.closeAll()
	pngBytes, err := canvas.EncodePNG(finalImg)
	if err == nil {
		_ = app.writeClipboardImage(pngBytes)
	}
	app.AddHistoryEntryWithPNG(finalImg, pngBytes, "快捷截图")
	app.NotifyToast(fmt.Sprintf("已复制 %d × %d 到剪贴板", finalImg.Bounds().Dx(), finalImg.Bounds().Dy()))
}

func (p *overlayPane) commitEdit(viewW, viewH float32) {
	p.commitTextEdit()
	p.rememberSelection(viewW, viewH)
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
	p.rememberSelection(viewW, viewH)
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
	p.rememberSelection(viewW, viewH)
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
	p.rememberSelection(viewW, viewH)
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
	p.selectedIdx = -1
	eng := ocr.EngineSystem
	if p.session != nil && p.session.app != nil {
		eng = p.session.app.OCREngine()
	}
	p.startLiveOCR(viewW, viewH, eng, false)
}

func (p *overlayPane) exitLiveOCR() {
	p.liveOCRSkipAutoCopy = false
	p.liveOCR.Exit()
}

func (p *overlayPane) startLiveOCR(viewW, viewH float32, eng ocr.Engine, force bool) {
	if !p.hasSelection || p.capture.Image == nil {
		return
	}
	relPx := p.selectionPxRect(viewW, viewH)
	winRef := p.win
	if p.liveOCR.StartAsync(p.session.app, p.capture.Image, relPx, eng, force, func() {
		if winRef != nil {
			winRef.Update(func() {})
		}
	}) {
		p.maybeAutoCopyLiveOCR()
	}
}

func (p *overlayPane) drainPendingLiveOCR() (closed bool) {
	if !p.liveOCR.Drain(p.capture.Image, func(res winapi.OCRResult, region image.Rectangle) {
		p.cacheSmartRedactWords(p.capture.Image, res.Words, region)
	}) {
		return false
	}
	return p.maybeAutoCopyLiveOCR()
}

func (p *overlayPane) maybeAutoCopyLiveOCR() (closed bool) {
	if p.liveOCRSkipAutoCopy || !p.liveOCR.Active || p.liveOCR.Loading || !p.liveOCR.HasText() {
		return false
	}
	app := p.sessionApp()
	if app == nil || !app.OCRAutoCopy() {
		return false
	}
	p.copyLiveOCRTextOpts(true, true)
	return p.session.isClosed()
}

func (p *overlayPane) copyLiveOCRText(closeAfter bool) {
	p.copyLiveOCRTextOpts(closeAfter, false)
}

func (p *overlayPane) copyLiveOCRTextOpts(closeAfter, autoCopy bool) {
	txt, _ := p.liveOCR.TextForCopy()
	if strings.TrimSpace(txt) == "" {
		return
	}
	n := len([]rune(txt))
	app := p.sessionApp()
	if app != nil {
		app.writeClipboardText(txt)
	} else {
		mygo.Clipboard.WriteText(txt)
	}
	if closeAfter {
		if app != nil {
			app.LogEvent("ocr", "overlay copy chars=%d auto=%v", n, autoCopy)
		}
		p.session.closeAll()
		if app != nil {
			if autoCopy {
				app.NotifyToast(fmt.Sprintf("已识别并复制 %d 字到剪贴板", n))
			} else {
				app.NotifyToast(fmt.Sprintf("已复制 %d 字到剪贴板", n))
			}
		}
		return
	}
	p.setRedactNotice(fmt.Sprintf("已复制 %d 字", n))
}

func (p *overlayPane) openLiveOCRURL(u string) {
	if u == "" {
		return
	}
	app := p.sessionApp()
	if err := mygo.Shell.OpenExternal(u); err != nil {
		if app != nil {
			app.writeClipboardText(u)
		} else {
			mygo.Clipboard.WriteText(u)
		}
		p.session.closeAll()
		if app != nil {
			app.NotifyToast("打开链接失败，已复制链接")
		}
		return
	}
	p.session.closeAll()
	if app != nil {
		app.NotifyToast("已打开链接")
	}
}

func (p *overlayPane) redactLiveOCRSelection() {
	if p.capture.Image == nil {
		return
	}
	rects := p.liveOCR.SelectedRectsPx()
	if n := p.redactPixelRects(rects, p.capture.Image.Bounds()); n > 0 {
		p.exitLiveOCR()
		p.activeTool = canvas.ToolPixelate
		p.setRedactNotice(fmt.Sprintf("已打码 %d 处", n))
	}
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
	p.resetMoveState()
	p.resetResizeState()
	p.cancelEyedropper()
	p.selectedIdx = -1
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
	p.liveOCRSkipAutoCopy = false
	p.clearRedactCache()
	p.resetQRState()
}

func (p *overlayPane) setRedactNotice(msg string) {
	p.redactNotice = msg
	p.redactUntil = time.Now().Add(2600 * time.Millisecond)
}

func (p *overlayPane) sessionApp() *App {
	if p.session != nil {
		return p.session.app
	}
	return nil
}

func (p *overlayPane) drainPendingRedact() {
	if msg, ok := p.drainSmartRedact(p.sessionApp(), p.capture.Image, &p.annotSession, &p.liveOCR,
		"未发现敏感信息 · 点击文字可单独打码", "已智能打码 %d 处"); ok {
		p.setRedactNotice(msg)
	}
}

func (p *overlayPane) runOverlayPlugin(pl plugin.InstalledPlugin, slot plugin.Slot, viewW, viewH float32) {
	p.commitTextEdit()
	p.rememberSelection(viewW, viewH)
	finalImg := p.renderFinalSelection(viewW, viewH)
	ocrText := p.liveOCR.AllText()
	selText := p.liveOCR.SelectedText()
	app := p.sessionApp()
	if app == nil {
		return
	}
	p.pluginMenuOpen = false
	p.session.closeAll()
	timeout := time.Duration(pl.Manifest.EffectiveTimeoutMS())*time.Millisecond + 5*time.Second
	useCardTransition := slot == plugin.SlotLiveOCRAction || slot == plugin.SlotOverlayAction
	ctx, seq := app.beginPluginRun(pl.Manifest.ID, pl.Manifest.Name, timeout, !useCardTransition)
	if useCardTransition {
		preview := strings.TrimSpace(selText)
		if preview == "" {
			preview = strings.TrimSpace(ocrText)
		}
		app.OpenPluginLoadingCard(pl.Manifest.Name, preview, time.Now(), app.CancelActivePluginRun)
	}
	go func() {
		res, err := app.InvokePlugin(ctx, pl.Manifest.ID, slot, finalImg, ocrText, selText)
		app.endPluginRun(seq)
		if err != nil {
			if errors.Is(err, context.Canceled) {
				app.ClosePluginLoadingCardIfIdle()
				return
			}
			if useCardTransition {
				app.OpenPluginResultCard(pl.Manifest.Name, "", "运行失败："+err.Error())
			} else {
				app.NotifyToast("插件「" + pl.Manifest.Name + "」失败：" + err.Error())
			}
			return
		}
		if res.ReplaceImagePath != "" {
			if raw, readErr := os.ReadFile(res.ReplaceImagePath); readErr == nil && len(raw) > 0 {
				if img := decodeImageRGBA(raw); img != nil {
					app.AddHistoryEntryWithPNG(img, raw, pl.Manifest.Name)
					app.OpenImageInEditorWithAnnotations(img, nil, pl.Manifest.Name)
				}
			}
		}
		app.ApplyPluginResult(res)
	}()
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
	winRef := p.win
	if msg, ok := p.startSmartRedact(p.sessionApp(), p.capture.Image, p.selectionPxRect(viewW, viewH),
		kind, p.mosaicStyle, int(math.Round(p.blockSize)), &p.annotSession,
		"已智能打码 %d 处", "未发现新的敏感信息",
		func() {
			if winRef != nil {
				winRef.Update(func() {})
			}
		}); ok {
		p.setRedactNotice(msg)
	}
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
