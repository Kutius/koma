package app

import (
	"context"
	"errors"
	"fmt"
	"image"
	"math"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"koma/internal/canvas"
	"koma/internal/cutout"
	"koma/internal/glasswork"
	"koma/internal/ocr"
	"koma/internal/qr"
	"koma/internal/winapi"
)

type overlayCaptureMode uint8

const (
	captureModeArea overlayCaptureMode = iota
	captureModeLong
	captureModeOCR
	captureModeTranslate
	captureModeRepeatLast
)

type overlaySession struct {
	app         *App
	panes       []*overlayPane
	captureMode overlayCaptureMode
	hoverPane   *overlayPane
	prober      *winapi.ElementProber

	// Pre-selection preferences shared across all monitor panes.
	snapEnabled bool
	snapPolicy  snapPolicy
	rulerMode   bool
	colorFmt    int

	elemMu         sync.Mutex
	elemShallow    map[uintptr][]winapi.SnapRect
	elemShallowGo  map[uintptr]bool
	elemPoint      map[uintptr][]winapi.SnapRect
	elemPointPt    map[uintptr]image.Point
	elemPointTimer *time.Timer
	elemPointSeq   uint64
	elemVersion    uint64

	stripMu     sync.Mutex
	stripFrames []overlayStripFrame
	stripLay    canvas.StripLayout

	closedMu sync.Mutex
	closed   bool
}

func newOverlaySession(a *App, mode overlayCaptureMode) *overlaySession {
	return &overlaySession{
		app:         a,
		captureMode: mode,
		snapEnabled: true,
	}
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

	loupe pixelLoupeCache

	selEffectRect image.Rectangle
	selEffectBmp  *ui.Bitmap
	effectDirty   bool

	localWins []localWinRect

	mouseX, mouseY float32
	mouseInside    bool
	seededHover    bool

	hasSelection   bool
	selX0, selY0   float32
	selX1, selY1   float32
	dragMode       dragMode
	dragStartX     float32
	dragStartY     float32
	origX0, origY0 float32
	origX1, origY1 float32
	hoveredWinIdx  int

	// Per-pane derived snap hierarchy cache (policy & toggle live on overlaySession)
	snapStack      []localSnapTarget
	snapLevel      int
	snapPinned     bool
	snapPinnedRect ui.Rect
	snapWantInner  bool
	snapWheelAccum float32
	lastElemVer    uint64

	// Clean rounded window capture state (configured via Settings or cycled via corner chip / W)
	cleanWindow       bool
	cleanWindowAuto   bool
	cleanWindowBadge  bool
	cleanWindowShadow bool
	cleanWindowRadius float32
	lastBadgeRect     ui.Rect

	// Adaptive Glasswork kind cache & measured bar widths so toolbar never flickers or overflows
	barKind           glasswork.Kind
	hasBarKind        bool
	barSurf           glasswork.Surface
	barInks           glasswork.InkColors
	lastBarRect       ui.Rect
	lensKind          glasswork.Kind
	hasLensSurf       bool
	lensSurf          glasswork.Surface
	lastLensRect      ui.Rect
	measuredMainW     float32
	measuredSubW      float32
	lastMainLayoutSig uint64
	moreMenuOpen        bool
	moreMenuHasSide     bool
	moreMenuPlacedBelow bool
	measuredMoreSig     uint32
	measuredMoreH       float32
	barCtxOpen        bool
	barCtxItem        OverlayToolbarItem
	barCtxHasItem     bool
	barCtxX           float32
	barCtxY           float32
	loupeKind         glasswork.Kind
	hasLoupeKnd   bool
	loupeInks     glasswork.InkColors
	lastLoupeAdX  float32
	lastLoupeAdY  float32

	stripDockKind       glasswork.Kind
	hasStripDockKind    bool
	stripDockSurf       glasswork.Surface
	stripDockInks       glasswork.InkColors
	lastStripDockBottom bool
	measuredStripDockW  float32

	lastMeasure    winapi.MeasureResult
	lastMeasurePxX int
	lastMeasurePxY int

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

	// Silent background QR code detection state (scoped to current selection)
	qrMu          sync.Mutex
	qrGen         uint64
	qrCancel      context.CancelFunc
	qrScannedRect image.Rectangle
	qrResult      qr.Result
	qrFound       bool
	qrPending     *pendingQROutcome
	measuredQRW   float32

	// In-place cutout spliced buffer (nil until first Koma Cut is applied)
	splicedImg *image.RGBA
	splicedBmp *ui.Bitmap

	undoStack []overlayUndoEntry
	redoStack []overlayUndoEntry
}

type overlayUndoEntry struct {
	anns                     []canvas.Annotation
	splicedImg               *image.RGBA
	selX0, selY0, selX1, selY1 float32
	nextCounter              int
}

type localWinRect struct {
	handle         uintptr
	title          string
	appName        string
	isGame         bool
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

	s.clearStripFrames()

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

// triggerTranslateReentry handles pressing the global Translate hotkey while a capture
// overlay is already open: launches Translation Lens immediately if a selection exists,
// or promotes the open session to direct Translate capture mode.
func (s *overlaySession) triggerTranslateReentry() {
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
			selected.liveOCRSkipAutoCopy = true
			selected.toggleLiveTranslate(vw, vh)
		}
		if selected.win != nil {
			selected.win.Update(run)
		} else {
			run()
		}
		return
	}

	s.setCaptureMode(captureModeTranslate)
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

func (s *overlaySession) invalidateOtherHoverPane(from *overlayPane) {
	if s != nil && s.hoverPane != nil && s.hoverPane != from {
		s.hoverPane.invalidateWin()
	}
}

func (s *overlaySession) toggleSnap(from *overlayPane, viewW, viewH float32) {
	if s == nil {
		return
	}
	s.snapEnabled = !s.snapEnabled
	if !s.snapEnabled {
		for _, op := range s.panes {
			op.clearSnapCache()
		}
	} else if from != nil && from.mouseInside {
		from.refreshSnapStack(from.mouseX, from.mouseY, viewW, viewH)
	}
	s.invalidateOtherHoverPane(from)
}

func (s *overlaySession) toggleRulerMode(from *overlayPane) {
	if s == nil {
		return
	}
	s.rulerMode = !s.rulerMode
	for _, op := range s.panes {
		op.lastMeasurePxX = -1
		op.lastMeasure = winapi.MeasureResult{}
	}
	s.invalidateOtherHoverPane(from)
}

func (s *overlaySession) cycleColorFmt(from *overlayPane) {
	if s == nil {
		return
	}
	s.colorFmt = (s.colorFmt + 1) % 3
	s.invalidateOtherHoverPane(from)
}

func (p *overlayPane) isSnapEnabled() bool {
	return p.session != nil && p.session.snapEnabled
}

func (p *overlayPane) currentSnapPolicy() snapPolicy {
	if p.session == nil {
		return snapPolicyWindow
	}
	return p.session.snapPolicy
}

func (p *overlayPane) setSnapPolicy(pol snapPolicy) {
	if p.session != nil {
		p.session.snapPolicy = pol
	}
}

func (p *overlayPane) isRulerMode() bool {
	return p.session != nil && p.session.rulerMode
}

func (p *overlayPane) currentColorFmt() int {
	if p.session == nil {
		return ColorFormatHEX
	}
	return p.session.colorFmt
}

func (p *overlayPane) clearSnapCache() {
	p.hoveredWinIdx = -1
	p.snapStack = nil
	p.snapLevel = 0
	p.snapPinned = false
	p.snapWantInner = false
	p.hadSnapTarget = false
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
	if p.isSnapEnabled() {
		p.refreshSnapStack(p.mouseX, p.mouseY, viewW, viewH)
	}
}

func (p *overlayPane) releaseBuffers() {
	p.bmp = nil
	p.splicedImg = nil
	p.splicedBmp = nil
	p.loupe.release()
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

// StartTranslateCapture opens the capture overlay in direct AI Translation mode:
// once a window, element, or region is selected, it runs local OCR and immediately
// streams the translation in Koma's non-destructive Magnetic Liquid Glass Lens.
func (a *App) StartTranslateCapture(hideEditorFirst bool) {
	a.mu.Lock()
	ov := a.activeOverlay
	a.mu.Unlock()
	if ov != nil {
		ov.triggerTranslateReentry()
		return
	}
	a.startAreaCaptureMode(hideEditorFirst, captureModeTranslate)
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
		// On macOS with ScreenCaptureKit, SCContentFilter already excludes Koma's
		// own windows so there is no need to wait for compositor hide animations.
		if hideEditorFirst && wasEditorVisible && !(isMacOS && winapi.HasScreenCaptureKit()) {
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
			if errors.Is(capErr, winapi.ErrScreenCapturePermissionDenied) {
				a.handleScreenCapturePermissionDenied()
			}
			if hideEditorFirst && wasEditorVisible {
				a.ShowEditor()
			}
			return
		}

		session := newOverlaySession(a, mode)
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
				Title:         "Koma 截图",
				X:             p.display.Bounds.X,
				Y:             p.display.Bounds.Y,
				Width:         p.display.Bounds.Width,
				Height:        p.display.Bounds.Height,
				Frameless:     true,
				AlwaysOnTop:   true,
				Panel:         isMacOS,
				SkipTaskbar:   true,
				DisableShadow: true,
				DisableResize: true,
				DisableMove:   true,
				// On macOS, keep hidden until configureOverlayWindow strips styleTitled
				// and re-applies full display bounds so the window never flashes below the Menu Bar.
				Hidden:  inactive || isMacOS,
				Content: ui.View(p.view),
			})
			p.win = w
			configureOverlayWindow(w, p.display.Bounds)
			if inactive {
				w.ShowInactive()
			} else if isMacOS {
				w.Show()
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

// ComputeToolbarLayout determines the floating QQ toolbar coordinates so BOTH the main bar
// and secondary bar stay strictly inside the viewport even on 100% fullscreen selections.
func ComputeToolbarLayout(x0, y0, x1, y1, viewW, viewH, mainW, subW float32, showSub bool) (barX, barY, subX, subY float32, placeSubBelow bool) {
	const (
		mainBarH float32 = 44
		subBarH  float32 = 40
		margin   float32 = 16
		gap      float32 = 8
	)
	if mainW < 120 {
		mainW = 524
	}
	if subW < 120 {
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
	if session == nil {
		session = newOverlaySession(nil, captureModeArea)
	}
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
			appName:      w.AppName,
			isGame:       w.IsGame,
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
		loupe:          newPixelLoupeCache(),
		localWins:      local,
		hoveredWinIdx:  -1,
		lastMeasurePxX: -1,
		lastMeasurePxY: -1,
		activeTool:     canvas.ToolSelect,
	}
	p.annotSession = newAnnotSession(32, p.pushUndo, func() { p.effectDirty = true })
	p.annotSession.displayScale = max(float32(1), (scaleX+scaleY)*0.5)
	if app := p.sessionApp(); app != nil {
		p.annotSession.fontFamily = app.AnnotationFont()
		p.annotSession.shapeFilled = app.ShapeFilled()
		p.annotSession.onShapeFilledChange = app.SetShapeFilled
	}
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
	p.cutoutDragging = false
	p.invalidateSnapHover()
	if p.activeTool == t || (t == canvas.ToolArrow && p.activeTool == canvas.ToolLine) {
		p.activeTool = canvas.ToolSelect
		p.setSelectedAnnotation(-1)
	} else {
		p.activeTool = t
		p.setSelectedAnnotation(-1)
	}
}

func (p *overlayPane) nudgeSelection(dxPx, dyPx int, resizeEnd, resizeStart bool, viewW, viewH float32) {
	if !p.hasSelection || viewW <= 0 || viewH <= 0 || p.capture.Image == nil {
		return
	}
	if p.splicedImg != nil && (resizeEnd || resizeStart) {
		return
	}
	oldPx := p.selectionPxRect(viewW, viewH)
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
	if p.splicedImg != nil {
		newPx := p.selectionPxRect(viewW, viewH)
		adx := float32(newPx.Min.X - oldPx.Min.X)
		ady := float32(newPx.Min.Y - oldPx.Min.Y)
		if adx != 0 || ady != 0 {
			for i := range p.annotations {
				p.annotations[i].Translate(adx, ady)
			}
			p.invalidateSnapHover()
			p.loupe.invalidate()
		}
	}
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

// adaptLensCardForRect adapts a PresetCard surface for the floating overlay
// Translation Lens while keeping its Light/Dark polarity unified with the toolbar.
// Dark cards stay unchanged; Light cards adapt to the veiled backdrop behind the lens.
func (p *overlayPane) adaptLensCardForRect(r ui.Rect, viewW, viewH float32, kind glasswork.Kind) glasswork.Surface {
	if kind == glasswork.KindDark || p.capture.Image == nil {
		return glasswork.Card(kind)
	}
	pxBox := p.dipRectToPx(r, viewW, viewH)
	var clearRect image.Rectangle
	if p.hasSelection || p.dragMode == dragCreate {
		clearRect = p.selectionPxRect(viewW, viewH)
	}
	samp, ok := glasswork.SampleRegionWithVeil(p.capture.Image, pxBox, clearRect, 0.42)
	if !ok {
		return glasswork.Card(kind)
	}
	return glasswork.CardFromAdaptation(glasswork.Adapt(samp, kind))
}

func (p *overlayPane) selectionPxRect(viewW, viewH float32) image.Rectangle {
	if p.capture.Image == nil || viewW <= 0 || viewH <= 0 {
		return image.Rectangle{}
	}
	x0, y0, x1, y1 := p.normSel()
	iw, ih := p.capture.Image.Bounds().Dx(), p.capture.Image.Bounds().Dy()
	if p.splicedImg != nil {
		sw, sh := p.splicedImg.Bounds().Dx(), p.splicedImg.Bounds().Dy()
		px0 := winapi.ClampInt(int(math.Round(float64(x0)*float64(iw)/float64(viewW))), 0, max(0, iw-sw))
		py0 := winapi.ClampInt(int(math.Round(float64(y0)*float64(ih)/float64(viewH))), 0, max(0, ih-sh))
		return image.Rect(px0, py0, min(iw, px0+sw), min(ih, py0+sh))
	}
	px0 := winapi.ClampInt(int(math.Round(float64(x0)*float64(iw)/float64(viewW))), 0, iw)
	py0 := winapi.ClampInt(int(math.Round(float64(y0)*float64(ih)/float64(viewH))), 0, ih)
	px1 := winapi.ClampInt(int(math.Round(float64(x1)*float64(iw)/float64(viewW))), 0, iw)
	py1 := winapi.ClampInt(int(math.Round(float64(y1)*float64(ih)/float64(viewH))), 0, ih)
	return image.Rect(px0, py0, px1, py1).Canon()
}

func (p *overlayPane) activeContentImageAndOffset(viewW, viewH float32) (*image.RGBA, image.Rectangle, image.Point) {
	if p.capture.Image == nil {
		return nil, image.Rectangle{}, image.Point{}
	}
	selPx := p.selectionPxRect(viewW, viewH)
	if p.splicedImg != nil {
		return p.splicedImg, p.splicedImg.Bounds(), selPx.Min
	}
	return p.capture.Image, selPx, image.Point{}
}

func (p *overlayPane) sampleOverlayColorAt(px, py int, viewW, viewH float32) (uint8, uint8, uint8, bool) {
	if p.splicedImg != nil && p.hasSelection {
		selPx := p.selectionPxRect(viewW, viewH)
		if image.Pt(px, py).In(selPx) {
			return winapi.ColorAt(p.splicedImg, px-selPx.Min.X, py-selPx.Min.Y)
		}
	}
	return winapi.ColorAt(p.capture.Image, px, py)
}

func (p *overlayPane) viewToLocalSelPx(vx, vy, viewW, viewH float32) (float32, float32) {
	if !p.hasSelection || p.capture.Image == nil || viewW <= 0 || viewH <= 0 {
		return 0, 0
	}
	curImg, region, _ := p.activeContentImageAndOffset(viewW, viewH)
	if curImg == nil || region.Empty() {
		return 0, 0
	}
	cw, ch := float32(region.Dx()), float32(region.Dy())
	x0, y0, x1, y1 := p.normSel()
	w := max(float32(1), x1-x0)
	h := max(float32(1), y1-y0)
	return clamp32((vx-x0)*cw/w, 0, cw), clamp32((vy-y0)*ch/h, 0, ch)
}

func (p *overlayPane) updateSplicedBitmap() {
	if p.splicedImg == nil {
		p.splicedBmp = nil
		return
	}
	if p.splicedBmp != nil {
		bw, bh := p.splicedBmp.Size()
		if bw == p.splicedImg.Bounds().Dx() && bh == p.splicedImg.Bounds().Dy() {
			p.splicedBmp.Update(p.splicedImg)
			return
		}
	}
	p.splicedBmp = ui.NewBitmap(p.splicedImg)
}

func (p *overlayPane) applyCutout(viewW, viewH float32, band cutout.Band) {
	if !p.hasSelection || p.capture.Image == nil || !band.Valid || viewW <= 0 || viewH <= 0 {
		return
	}
	selPx := p.selectionPxRect(viewW, viewH)
	var curImg *image.RGBA
	if p.splicedImg != nil {
		curImg = p.splicedImg
	} else {
		curImg = winapi.CropRGBA(p.capture.Image, selPx)
	}
	if curImg == nil {
		return
	}
	p.pushUndo()
	nextImg := cutout.Apply(curImg, band, p.cutoutSeam, p.pxScale())
	if nextImg == nil {
		if len(p.undoStack) > 0 {
			p.undoStack = p.undoStack[:len(p.undoStack)-1]
		}
		return
	}

	p.annotations = cutout.RemapAnnotations(p.annotations, float32(selPx.Min.X), float32(selPx.Min.Y), band)
	p.splicedImg = nextImg
	p.updateSplicedBitmap()

	iw := float32(max(1, p.capture.Image.Bounds().Dx()))
	ih := float32(max(1, p.capture.Image.Bounds().Dy()))
	x0, y0, _, _ := p.normSel()
	nextW, nextH := nextImg.Bounds().Dx(), nextImg.Bounds().Dy()
	p.selX0, p.selY0 = x0, y0
	p.selX1 = x0 + float32(nextW)*viewW/iw
	p.selY1 = y0 + float32(nextH)*viewH/ih

	p.clearRedactCache()
	p.resetQRState()
	p.invalidateSnapHover()
	p.loupe.invalidate()
	p.selectedIdx = -1
	p.effectDirty = true
	p.setRedactNotice(fmt.Sprintf("已抽帧折叠为 %d × %d", nextW, nextH))
}

func (p *overlayPane) cachedUIARectsForSelection(px, py, viewW, viewH float32) []image.Rectangle {
	if p.splicedImg != nil || p.session == nil || p.capture.Image == nil || viewW <= 0 || viewH <= 0 {
		return nil
	}
	selPx := p.selectionPxRect(viewW, viewH)
	if selPx.Empty() {
		return nil
	}
	vx := px * viewW / float32(max(1, p.capture.Image.Bounds().Dx()))
	vy := py * viewH / float32(max(1, p.capture.Image.Bounds().Dy()))
	winIdx := p.findHoveredWindow(vx, vy)
	if winIdx < 0 || winIdx >= len(p.localWins) {
		return nil
	}
	lw := p.localWins[winIdx]
	if lw.handle == 0 || !lw.pxRect.Overlaps(selPx) {
		return nil
	}
	sh, pt := p.session.windowElementSlices(lw.handle)
	if len(sh) == 0 && len(pt) == 0 {
		return nil
	}
	monB := p.capture.Monitor.Bounds
	var out []image.Rectangle
	for _, list := range [][]winapi.SnapRect{sh, pt} {
		for _, sr := range list {
			inter := sr.Bounds.Sub(monB.Min).Intersect(selPx)
			if inter.Dx() >= 8 && inter.Dy() >= 8 && inter != selPx {
				out = append(out, inter)
			}
		}
	}
	return out
}

func (p *overlayPane) overlaySnapInput(tool canvas.Tool, px, py, viewW, viewH float32, mods ui.Modifiers, suppress bool) snapDetectInput {
	img, region, offset := p.activeContentImageAndOffset(viewW, viewH)
	return snapDetectInput{
		img:      img,
		region:   region,
		offset:   offset,
		px:       px,
		py:       py,
		tool:     tool,
		mods:     mods,
		ocrWords: p.ocrWords,
		ocrLines: p.ocrLines,
		uiaRects: p.cachedUIARectsForSelection(px, py, viewW, viewH),
		suppress: suppress,
	}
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
	var cropped *image.RGBA
	if p.splicedImg != nil {
		cropped = p.splicedImg
	} else {
		cropped = winapi.CropRGBA(p.capture.Image, r)
	}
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
	return p.renderFinalSelectionFull(viewW, viewH, true, true)
}

func (p *overlayPane) renderFinalSelectionOpts(viewW, viewH float32, allowShadow bool) *image.RGBA {
	return p.renderFinalSelectionFull(viewW, viewH, allowShadow, true)
}

func (p *overlayPane) renderFinalSelectionFull(viewW, viewH float32, allowShadow, allowInPlaceBake bool) *image.RGBA {
	r := p.selectionPxRect(viewW, viewH)
	if r.Dx() < 2 || r.Dy() < 2 {
		return nil
	}
	var cropped *image.RGBA
	if p.splicedImg != nil {
		cropped = canvas.CloneRGBA(p.splicedImg)
	} else {
		cropped = winapi.CropRGBA(p.capture.Image, r)
	}
	if cropped == nil {
		return nil
	}
	out := cropped
	if len(p.annotations) > 0 {
		out = canvas.RenderComposite(cropped, p.shiftedAnnotations(r))
	}
	if allowInPlaceBake && shouldBakeInPlaceTranslations(&p.liveOCR) {
		out = BakeInPlaceTranslations(out, r.Min, float32(p.effectiveScale(viewW)), &p.liveOCR.tx, p.liveOCR.DarkBg)
	}
	if p.cleanWindow {
		out = canvas.RenderCleanWindowInPlace(out, p.cleanWindowOptions(viewW, allowShadow))
	}
	return out
}

func (p *overlayPane) pushUndo() {
	p.undoStack = append(p.undoStack, overlayUndoEntry{
		anns:        canvas.CloneAnnotations(p.annotations),
		splicedImg:  p.splicedImg,
		selX0:       p.selX0,
		selY0:       p.selY0,
		selX1:       p.selX1,
		selY1:       p.selY1,
		nextCounter: p.nextCounter,
	})
	if len(p.undoStack) > 24 {
		p.undoStack = p.undoStack[len(p.undoStack)-24:]
	}
	p.redoStack = nil
}

func (p *overlayPane) applyHistoryStep(from, to *[]overlayUndoEntry) {
	p.cancelTextEdit()
	if len(*from) == 0 {
		return
	}
	*to = append(*to, overlayUndoEntry{
		anns:        canvas.CloneAnnotations(p.annotations),
		splicedImg:  p.splicedImg,
		selX0:       p.selX0,
		selY0:       p.selY0,
		selX1:       p.selX1,
		selY1:       p.selY1,
		nextCounter: p.nextCounter,
	})
	entry := (*from)[len(*from)-1]
	*from = (*from)[:len(*from)-1]

	splicedChanged := entry.splicedImg != p.splicedImg
	p.annotations = entry.anns
	p.splicedImg = entry.splicedImg
	p.nextCounter = entry.nextCounter
	if splicedChanged {
		p.selX0, p.selY0, p.selX1, p.selY1 = entry.selX0, entry.selY0, entry.selX1, entry.selY1
		p.updateSplicedBitmap()
		p.clearRedactCache()
		p.resetQRState()
		p.invalidateSnapHover()
		p.loupe.invalidate()
	}
	p.cutoutDragging = false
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

func (p *overlayPane) captureHistoryMeta(viewW, viewH float32) HistoryMeta {
	selPx := p.selectionPxRect(viewW, viewH)
	meta := HistoryMeta{}
	if p.qrFound && strings.TrimSpace(p.qrResult.Text) != "" {
		meta.QRText = p.qrResult.Text
	}
	if txt := strings.TrimSpace(p.liveOCR.AllText()); txt != "" {
		meta.OCRText = txt
	} else if len(p.ocrWords) > 0 {
		words := make([]string, 0, len(p.ocrWords))
		for _, w := range p.ocrWords {
			if t := strings.TrimSpace(w.Text); t != "" {
				words = append(words, t)
			}
		}
		if len(words) > 0 {
			meta.OCRText = strings.Join(words, " ")
		}
	}
	if selPx.Empty() || len(p.localWins) == 0 {
		return meta
	}
	wins := make([]winapi.WindowInfo, len(p.localWins))
	for i, lw := range p.localWins {
		wins[i] = winapi.WindowInfo{
			Handle:  lw.handle,
			Title:   lw.title,
			AppName: lw.appName,
			IsGame:  lw.isGame,
			Bounds:  lw.pxRect,
		}
	}
	if matched, ok := winapi.ResolveSourceWindowInfo(wins, selPx); ok {
		meta.SourceApp = matched.AppName
		meta.SourceTitle = matched.Title
		meta.IsGame = matched.IsGame
	}
	return meta
}

func (p *overlayPane) commitCopy(viewW, viewH float32) {
	p.commitTextEdit()
	p.rememberSelection(viewW, viewH)
	meta := p.captureHistoryMeta(viewW, viewH)
	finalImg := p.renderFinalSelection(viewW, viewH)
	if finalImg == nil {
		return
	}
	app := p.session.app
	scale := p.effectiveScale(viewW)
	p.session.closeAll()
	pngBytes, err := canvas.EncodePNGWithScale(finalImg, scale)
	if err == nil {
		_ = app.writeClipboardImage(pngBytes)
	}
	app.AddHistoryEntryWithMeta(finalImg, pngBytes, "快捷截图", meta)
	app.NotifyToast(fmt.Sprintf("已复制 %d × %d 到剪贴板", finalImg.Bounds().Dx(), finalImg.Bounds().Dy()))
}

func (p *overlayPane) commitEdit(viewW, viewH float32) {
	p.commitTextEdit()
	p.rememberSelection(viewW, viewH)
	meta := p.captureHistoryMeta(viewW, viewH)
	r := p.selectionPxRect(viewW, viewH)
	if r.Dx() < 2 || r.Dy() < 2 {
		return
	}
	var cropped *image.RGBA
	if p.splicedImg != nil {
		cropped = canvas.CloneRGBA(p.splicedImg)
	} else {
		cropped = winapi.CropRGBA(p.capture.Image, r)
	}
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
	scale := p.pxScale()
	tool := p.activeTool
	p.session.closeAll()
	app.openImageInEditorWithMeta(cropped, anns, "截图编辑", scale, tool, meta)
}

func (p *overlayPane) commitPin(viewW, viewH float32) {
	p.commitTextEdit()
	p.rememberSelection(viewW, viewH)
	meta := p.captureHistoryMeta(viewW, viewH)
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
	pngBytes, _ := canvas.EncodePNGWithScale(finalImg, scale)
	app.AddHistoryEntryWithMeta(finalImg, pngBytes, "桌面贴图", meta)
	app.OpenPinWithPNG(finalImg, pngBytes, pinX, pinY, scale)
}

func (p *overlayPane) commitSave(viewW, viewH float32) {
	p.commitTextEdit()
	p.rememberSelection(viewW, viewH)
	meta := p.captureHistoryMeta(viewW, viewH)
	finalImg := p.renderFinalSelection(viewW, viewH)
	if finalImg == nil {
		return
	}
	app := p.session.app
	scale := p.effectiveScale(viewW)
	p.session.closeAll()
	pngBytes, _ := canvas.EncodePNGWithScale(finalImg, scale)
	histID := app.AddHistoryEntryWithMeta(finalImg, pngBytes, "已保存截图", meta)
	go app.SaveImagePreferredForHistory(finalImg, pngBytes, scale, nil, histID)
}

func (p *overlayPane) commitSaveHDR(viewW, viewH float32) {
	if p.capture.HDR == nil {
		p.commitSave(viewW, viewH)
		return
	}
	p.commitTextEdit()
	p.rememberSelection(viewW, viewH)
	meta := p.captureHistoryMeta(viewW, viewH)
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
		app.AddHistoryEntryWithMeta(sdrPreview, nil, "HDR 原图", meta)
	}
	go app.SaveHDRPreferred(hdrCrop, nil)
}

func (p *overlayPane) liveOCRHost(viewW, viewH float32) liveOCRHost {
	app := p.sessionApp()
	winRef := p.win
	var onClose func()
	var isClosed func() bool
	if p.session != nil {
		onClose = p.session.closeAll
		isClosed = p.session.isClosed
	}
	return liveOCRHost{
		App:          app,
		State:        &p.liveOCR,
		SkipAutoCopy: &p.liveOCRSkipAutoCopy,
		PrepareImage: func() (*image.RGBA, image.Rectangle) {
			if !p.hasSelection || p.capture.Image == nil {
				return nil, image.Rectangle{}
			}
			img, region, _ := p.activeContentImageAndOffset(viewW, viewH)
			return img, region
		},
		CoordOffset: func() image.Point {
			_, _, off := p.activeContentImageAndOffset(viewW, viewH)
			return off
		},
		Invalidate: func() {
			if winRef != nil {
				winRef.Update(func() {})
			}
		},
		OnBeforeEnter: func() {
			p.activeTool = canvas.ToolSelect
			p.selectedIdx = -1
		},
		OnOCRResultWithOffset: func(srcImg *image.RGBA, res winapi.OCRResult, region image.Rectangle, coordOffset image.Point) {
			p.cacheSmartRedactWordsWithOffset(srcImg, res.Words, region, coordOffset)
			p.invalidateSnapHover()
		},
		OnClose:        onClose,
		IsClosed:       isClosed,
		Notify:         p.setRedactNotice,
		CopyNotice:     "已复制 %d 字",
		AutoCopyNotice: "已识别并复制 %d 字到剪贴板",
		OpenURLErrMsg:  "打开链接失败，已复制链接",
		LogCopy: func(chars int, auto bool) {
			if app != nil {
				app.LogEvent("ocr", "overlay copy chars=%d auto=%v", chars, auto)
			}
		},
		Annot: &p.annotSession,
		OnAfterRedact: func(n int) {
			p.activeTool = canvas.ToolPixelate
			p.setRedactNotice(fmt.Sprintf("已打码 %d 处", n))
		},
		ExportWindowImage: func(_ bool) *image.RGBA {
			return p.renderFinalSelection(viewW, viewH)
		},
		OnOpenTranslateSettings: func() {
			if onClose != nil {
				onClose()
			}
			if app != nil {
				app.ShowSettingsTab(settingsTabTranslate)
			}
		},
		OnPinTranslated: func(translated, source, dirLabel string) {
			vw, vh := viewW, viewH
			if vw <= 0 || vh <= 0 {
				vw, vh = p.lastViewW, p.lastViewH
			}
			// Keep the Desktop Bilingual Text Card's flip-to-image preview unbaked
			// so pressing Space ("原图") reveals the authentic original screenshot.
			img := p.renderFinalSelectionFull(vw, vh, true, false)
			scale := p.capture.Monitor.Scale
			if scale <= 0 {
				scale = 1
			}
			if onClose != nil {
				onClose()
			}
			if app != nil {
				app.OpenTranslatePin(img, nil, translated, source, dirLabel, scale)
			}
		},
	}
}

func (p *overlayPane) toggleLiveOCR(viewW, viewH float32) {
	p.commitTextEdit()
	p.liveOCRHost(viewW, viewH).Toggle()
}

func (p *overlayPane) toggleLiveTranslate(viewW, viewH float32) {
	p.commitTextEdit()
	p.liveOCRSkipAutoCopy = true
	p.liveOCRHost(viewW, viewH).ToggleTranslate()
}

func (p *overlayPane) enterLiveTranslate(viewW, viewH float32, force bool) {
	p.commitTextEdit()
	p.liveOCRSkipAutoCopy = true
	p.liveOCRHost(viewW, viewH).EnterTranslate(force)
}

func (p *overlayPane) exitLiveOCR() {
	p.liveOCRHost(0, 0).Exit()
}

func (p *overlayPane) startLiveOCR(viewW, viewH float32, eng ocr.Engine, force bool) {
	p.liveOCRHost(viewW, viewH).Start(eng, force)
}

func (p *overlayPane) drainPendingLiveOCR() (closed bool) {
	if !p.liveOCR.Active {
		return false
	}
	srcImg := p.capture.Image
	if p.splicedImg != nil {
		srcImg = p.splicedImg
	}
	return p.liveOCRHost(p.lastViewW, p.lastViewH).Drain(srcImg)
}

func (p *overlayPane) copyLiveOCRText(closeAfter bool) {
	p.liveOCRHost(0, 0).CopyText(closeAfter, false)
}

func (p *overlayPane) copyLiveTranslateText(closeAfter bool) {
	p.liveOCRHost(0, 0).CopyTranslated(closeAfter)
}

func (p *overlayPane) pinLiveTranslate(viewW, viewH float32) {
	p.liveOCRHost(viewW, viewH).PinTranslated()
}

func (p *overlayPane) openLiveOCRTextWindow(viewW, viewH float32) {
	p.liveOCRHost(viewW, viewH).OpenTextWindow()
}

func (p *overlayPane) commitLongCapture(viewW, viewH float32) {
	if p.splicedImg != nil {
		return
	}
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
	p.hasLensSurf = false
	p.moreMenuOpen = false
	p.barCtxOpen = false
	p.dragMode = dragNone
	p.drawing = false
	p.cutoutDragging = false
	p.splicedImg = nil
	p.splicedBmp = nil
	p.invalidateSnapHover()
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
	srcImg := p.capture.Image
	if p.splicedImg != nil {
		srcImg = p.splicedImg
	}
	if msg, ok := p.drainSmartRedact(p.sessionApp(), srcImg, &p.annotSession, &p.liveOCR,
		"未发现敏感信息 · 点击文字可单独打码", "已智能打码 %d 处"); ok {
		p.invalidateSnapHover()
		p.setRedactNotice(msg)
	}
}

func (p *overlayPane) triggerSmartRedact(viewW, viewH float32) {
	if !p.hasSelection || p.capture.Image == nil {
		return
	}
	p.commitTextEdit()
	p.exitLiveOCR()
	p.activeTool = canvas.ToolPixelate
	srcImg, selRegion, coordOff := p.activeContentImageAndOffset(viewW, viewH)
	winRef := p.win
	if msg, ok := p.startSmartRedactWithOffset(p.sessionApp(), srcImg, selRegion, coordOff,
		canvas.ToolPixelate, p.mosaicStyle, max(6, int(math.Round(p.blockSize*float64(p.pxScale())))), &p.annotSession,
		"已智能打码 %d 处", "未发现新的敏感信息",
		func() {
			if winRef != nil {
				winRef.Update(func() {})
			}
		}); ok {
		p.setRedactNotice(msg)
	}
}
