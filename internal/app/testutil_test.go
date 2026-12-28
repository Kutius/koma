package app

import (
	"image"
	"image/color"
	"math"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"koma/internal/canvas"
	"koma/internal/glasswork"
	"koma/internal/ocr"
	"koma/internal/qr"
	"koma/internal/stitch"
	"koma/internal/winapi"
)

// newFastUITester creates a headless ui.Tester with ReduceMotion and ReduceTransparency
// enabled to avoid multi-frame CPU Kage shader stalls on CI.
func newFastUITester(view func(*ui.Context), w, h int) *ui.Tester {
	return ui.NewTesterWith(view, w, h, ui.TesterOptions{
		Preferences: ui.Preferences{ReduceMotion: true, ReduceTransparency: true},
	})
}

func makeSolidTestImage(w, h int, c color.RGBA) *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.SetRGBA(x, y, c)
		}
	}
	return img
}

func makeTwoToneTestImage(w, h int) *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			col := color.RGBA{R: 28, G: 36, B: 52, A: 255}
			if x > 400 && y > 200 {
				col = color.RGBA{R: 220, G: 112, B: 44, A: 255}
			}
			img.SetRGBA(x, y, col)
		}
	}
	return img
}

func dragPoints(tt *ui.Tester, x0, y0, x1, y1 float32) {
	tt.Press(x0, y0)
	tt.Move((x0+x1)*0.5, (y0+y1)*0.5)
	tt.Move(x1, y1)
	tt.Release(x1, y1)
}

// --- App test helpers ---

// SetSystemDarkForTest simulates an OS-level light/dark theme change in headless tests.
func (a *App) SetSystemDarkForTest(dark bool) {
	a.mu.Lock()
	a.systemDark = dark
	a.darkMode = a.resolveDarkLocked()
	a.mu.Unlock()
	a.invalidateThemedWindows()
}

// SetDarkMode sets an explicit light/dark appearance in headless tests.
func (a *App) SetDarkMode(dark bool) {
	if dark {
		a.SetThemeMode(ThemeModeDark)
	} else {
		a.SetThemeMode(ThemeModeLight)
	}
}

// SetLogDir overrides where Koma writes crash and diagnostic logs in tests.
func (a *App) SetLogDir(dir string) {
	a.mu.Lock()
	a.logDir = dir
	a.mu.Unlock()
}

// SetHistoryDataDir overrides where optional persisted history PNGs are stored in tests.
func (a *App) SetHistoryDataDir(dir string) {
	a.mu.Lock()
	a.historyDataDir = strings.TrimSpace(dir)
	a.mu.Unlock()
}

// EnsureHistoryThumb synchronously builds and caches the preview thumbnail bitmap
// for a history entry (hot or cold on-disk) in deterministic tests.
func (a *App) EnsureHistoryThumb(id int) *ui.Bitmap {
	a.mu.Lock()
	var needLoad bool
	if idx := a.findHistoryIndexLocked(id); idx >= 0 {
		h := &a.history[idx]
		if h.Thumb != nil {
			bmp := h.Thumb
			a.mu.Unlock()
			return bmp
		}
		needLoad = !h.thumbFailed
	}
	a.mu.Unlock()

	if !needLoad {
		return nil
	}
	pngBytes := a.LoadHistoryPNG(id)
	if len(pngBytes) == 0 {
		return nil
	}
	bmp := buildHistoryThumbBitmap(pngBytes)

	a.mu.Lock()
	res := a.storeHistoryThumbLocked(id, bmp, false)
	a.mu.Unlock()
	return res
}

// SetOCRDataDir overrides where on-demand PP-OCRv6 models are stored in tests.
func (a *App) SetOCRDataDir(dir string) {
	a.mu.Lock()
	a.ocrDataDir = strings.TrimSpace(dir)
	p := a.ppocr
	a.mu.Unlock()
	if p != nil {
		p.SetDir(a.OCRDataDir())
	}
}

// SetTestUpdateState configures updater UI state and a click callback for headless tests.
func (a *App) SetTestUpdateState(available string, onCheck func()) {
	a.mu.Lock()
	a.availableUpdate = strings.TrimPrefix(strings.TrimSpace(available), "v")
	a.checkUpdatesHook = onCheck
	a.mu.Unlock()
}

// --- EditorState test helpers ---

// LoadImage replaces the active document with an independent copy of img for tests.
func (e *EditorState) LoadImage(img *image.RGBA, title string) {
	if img == nil {
		return
	}
	e.loadOwnedImage(canvas.CloneRGBA(img), nil, title)
}

func (e *EditorState) ActiveTool() canvas.Tool         { return e.tool }
func (e *EditorState) MosaicStyle() canvas.MosaicStyle { return e.mosaicStyle }
func (e *EditorState) TextEditing() bool               { return e.textEditing }
func (e *EditorState) LiveOCRActive() bool             { return e.liveOCR.Active }
func (e *EditorState) LiveOCRSelectedText() string     { return e.liveOCR.SelectedText() }
func (e *EditorState) SettingsOpen() bool              { return e.settingsOpen }
func (e *EditorState) SettingsOnShortcutsTab() bool {
	return e.settingsOpen && e.settingsTab == settingsTabShortcuts
}
func (e *EditorState) RecordingHotkey() HotkeyAction     { return e.recordingHotkey }
func (e *EditorState) RecordingLocalAction() LocalAction { return e.recordingLocalAction }

func (e *EditorState) Annotations() []canvas.Annotation {
	return canvas.CloneAnnotations(e.annotations)
}

// ApplyOCRWordsForTest injects recognized OCR words and runs smart redaction synchronously.
func (e *EditorState) ApplyOCRWordsForTest(words []winapi.OCRWord) int {
	if e.baseImg == nil {
		return 0
	}
	return e.applyAndCache(e.app, e.baseImg, words, e.baseImg.Bounds(), e.tool, e.mosaicStyle, int(math.Round(e.blockSize)), &e.annotSession)
}

// ApplyLiveOCRResultForTest enters Studio Live Text OCR mode with synthetic results.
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

// --- PinWindow & OCR result window test helpers ---

// ApplyLiveOCRResultForTest injects synthetic Live Text OCR results onto a PinWindow in headless tests.
func (p *PinWindow) ApplyLiveOCRResultForTest(res winapi.OCRResult) {
	if p.ocrImg == nil && len(p.pngBytes) > 0 {
		p.ocrImg = decodeImageRGBA(p.pngBytes)
	}
	if p.ocrImg == nil {
		return
	}
	p.imgW, p.imgH = p.ocrImg.Bounds().Dx(), p.ocrImg.Bounds().Dy()
	eng := ocr.EngineSystem
	if p.app != nil {
		eng = p.app.OCREngine()
	}
	b := p.ocrImg.Bounds()
	p.liveOCR.CacheResult(res, eng, b)
	p.liveOCR.SetResult(res, eng, image.Point{}, p.ocrImg, b)
}

// NewTestOCRView builds a headless-testable OCR result view for automated UI testing.
func NewTestOCRView(a *App, text string, lines int) func(*ui.Context) {
	ow := &ocrResultWindow{
		app:     a,
		engine:  a.OCREngine(),
		loading: false,
		text:    text,
		lines:   lines,
	}
	return ow.view
}

// --- Overlay test handle & helpers ---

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
func (h *TestOverlayHandle) LiveOCRActive() bool         { return h.pane.liveOCR.Active }
func (h *TestOverlayHandle) LiveOCRSelectedText() string { return h.pane.liveOCR.SelectedText() }
func (h *TestOverlayHandle) Closed() bool                { return h.pane.session.isClosed() }
func (h *TestOverlayHandle) TextEditing() bool           { return h.pane.textEditing }
func (h *TestOverlayHandle) SelectionBounds() (x0, y0, x1, y1 float32) {
	return h.pane.normSel()
}

// SetSelectionBounds overrides the test overlay's selected region (e.g. fullscreen testing).
func (h *TestOverlayHandle) SetSelectionBounds(x0, y0, x1, y1 float32) {
	h.pane.selX0, h.pane.selY0, h.pane.selX1, h.pane.selY1 = x0, y0, x1, y1
	h.pane.hasSelection = true
	h.pane.hasBarKind = false
}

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

// ApplyQRResultForTest injects a decoded QR result directly into a headless test overlay.
func (h *TestOverlayHandle) ApplyQRResultForTest(res qr.Result) {
	if h == nil || h.pane == nil {
		return
	}
	h.pane.qrMu.Lock()
	h.pane.qrGen++
	h.pane.qrPending = nil
	h.pane.qrMu.Unlock()
	h.pane.qrScannedRect = h.pane.selectionPxRect(860, 520)
	h.pane.qrFound = res.Text != ""
	h.pane.qrResult = res
	h.pane.measuredQRW = 0
}

// SetWindowElementsForTest injects deterministic element rectangles for a
// window handle so headless UI tests can verify element-level snapping and
// parent/child hierarchy stepping without relying on live desktop windows.
func (s *overlaySession) SetWindowElementsForTest(hwnd uintptr, elems []winapi.SnapRect) {
	if s == nil || hwnd == 0 {
		return
	}
	s.elemMu.Lock()
	s.initElemMapsLocked()
	s.elemShallow[hwnd] = append([]winapi.SnapRect(nil), elems...)
	s.elemShallowGo[hwnd] = true
	s.elemVersion++
	s.elemMu.Unlock()
}

func newTestOverlayPane(a *App, img *image.RGBA, mode overlayCaptureMode) *overlayPane {
	session := newOverlaySession(a, mode)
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
		{ID: 2, Kind: canvas.ToolArrow, Start: canvas.PointF{X: 540, Y: 132}, End: canvas.PointF{X: 642, Y: 140}, Color: canvas.DefaultPalette[0].Color, StrokeWidth: 4},
		{ID: 3, Kind: canvas.ToolRect, Start: canvas.PointF{X: 238, Y: 80}, End: canvas.PointF{X: 430, Y: 192}, Color: canvas.DefaultPalette[4].Color, StrokeWidth: 3, Rounded: true},
		{ID: 4, Kind: canvas.ToolCounter, Start: canvas.PointF{X: 242, Y: 84}, Color: canvas.DefaultPalette[4].Color, CounterNum: 1},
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

// --- Scroll overlay test handle & composite view ---

// TestScrollHandle exposes scrolling capture overlay state for headless UI click & render tests.
type TestScrollHandle struct {
	session *scrollSession
	View    func(*ui.Context)
}

func (h *TestScrollHandle) AutoScrolling() bool {
	h.session.uiMu.Lock()
	defer h.session.uiMu.Unlock()
	return h.session.autoScroll
}

func (h *TestScrollHandle) StitchedHeight() int {
	h.session.uiMu.Lock()
	defer h.session.uiMu.Unlock()
	return h.session.stitchedH
}

func (h *TestScrollHandle) Closed() bool {
	h.session.uiMu.Lock()
	defer h.session.uiMu.Unlock()
	return h.session.closed
}

// testCompositeView renders frame + preview + control bar together on one canvas
// for headless ui.Tester click, transparency, and visual QA verification.
func (s *scrollSession) testCompositeView(c *ui.Context) {
	c.SetTheme(ui.DarkTheme())
	c.Root().Background(ui.Transparent)
	if s.handleCommonShortcuts(c) {
		return
	}
	viewW, viewH := c.Size()

	s.uiMu.Lock()
	if s.closed {
		s.uiMu.Unlock()
		return
	}
	stW, stH := s.stitchedW, s.stitchedH
	isAuto := s.autoScroll
	state := s.state
	scrollFrac := s.previewScrollFrac
	s.uiMu.Unlock()

	barR, prevR, showPrev := ComputeScrollOverlayLayout(
		s.selDip.X, s.selDip.Y, s.selDip.X+s.selDip.W, s.selDip.Y+s.selDip.H,
		viewW, viewH, 392,
	)

	ui.Box(c).Fill().Children(func() {
		ui.Box(c).Absolute().Fill().PassThrough().Draw(func(pt *ui.Painter, _ ui.Rect) {
			drawScrollCaptureFrame(pt, s.selDip, state)
		})
		if showPrev {
			s.renderPreviewCard(c, prevR, stW, stH, state, scrollFrac)
		}
		ui.Box(c).Absolute().Left(barR.X).Top(barR.Y).Children(func() {
			s.renderControlBar(c, isAuto)
		})
	})
}

// NewTestScrollView builds a headless-testable live scroll capture overlay with
// pre-stitched frames for automated click, layout, and visual QA verification.
func NewTestScrollView(a *App, frames []*image.RGBA) *TestScrollHandle {
	if len(frames) == 0 {
		frames = []*image.RGBA{GenerateSampleCanvas()}
	}
	fw, fh := frames[0].Bounds().Dx(), frames[0].Bounds().Dy()
	disp := mygo.Display{
		Bounds:      mygo.Rectangle{Width: 1120, Height: 680},
		ScaleFactor: 1,
		Primary:     true,
	}
	selDip := ui.Rect{X: 140, Y: 72, W: float32(min(580, fw)), H: float32(min(460, fh))}
	params := ScrollCaptureParams{
		Display:    disp,
		SelDip:     selDip,
		PhysRect:   image.Rect(140, 72, 140+fw, 72+fh),
		FirstFrame: frames[0],
	}
	s := newScrollSession(a, params, frames[0])
	for _, f := range frames[1:] {
		res := s.stitcher.Feed(f)
		if res.Status == stitch.StatusStitched || res.Status == stitch.StatusMaxHeight {
			s.stitchedW = s.stitcher.Width()
			s.stitchedH = res.TotalHeight
		}
	}
	scaledH, _ := s.stitcher.RenderPreview(s.previewReady, 1.0)
	s.previewScaledH = scaledH
	s.previewVer++
	return &TestScrollHandle{session: s, View: s.testCompositeView}
}
