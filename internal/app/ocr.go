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
	"koma/internal/icons"
	"koma/internal/ocr"
	"koma/internal/redact"
	"koma/internal/winapi"
)

// ocrResultWindow is a lightweight, transient Liquid Glass card presenting
// offline OCR results (PP-OCRv6 or enhanced Windows native OCR) with
// selectable/editable text, one-click engine switch, and one-click copy.
// Closing the window drops all buffers and triggers immediate memory reclaim.
type ocrResultWindow struct {
	mu            sync.Mutex
	app           *App
	win           *mygo.Window
	srcImg        *image.RGBA
	engine        ocr.Engine
	loading       bool
	pluginMode    bool
	pluginTitle   string
	loadingMsg    string
	sourcePreview string
	startedAt     time.Time
	onCancel      func()
	text          string
	errMsg        string
	lines         int
}

// RecognizeOCR runs Koma's configured offline OCR engine (PP-OCRv6 with automatic
// fallback to Windows native OCR) and returns lines plus per-word pixel bounding boxes.
func (a *App) RecognizeOCR(img *image.RGBA) (winapi.OCRResult, ocr.Engine, error) {
	return a.RecognizeOCRWithEngine(img, a.OCREngine())
}

// RecognizeOCRWithEngine runs the specified offline OCR engine (falling back to
// Windows native OCR if PP-OCRv6 is unavailable or fails) and returns lines plus
// per-word pixel bounding boxes.
func (a *App) RecognizeOCRWithEngine(img *image.RGBA, eng ocr.Engine) (winapi.OCRResult, ocr.Engine, error) {
	if img == nil {
		return winapi.OCRResult{}, ocr.EngineSystem, fmt.Errorf("图像为空")
	}
	if eng == "" {
		eng = a.OCREngine()
	}
	if eng == ocr.EnginePPOCRv6 && !a.PPOCRInstalled() {
		eng = ocr.EngineSystem
	}
	if eng == ocr.EnginePPOCRv6 && a.ppocr != nil {
		a.ppocr.SetDir(a.OCRDataDir())
		res, err := a.ppocr.Recognize(img)
		if err == nil {
			return res, ocr.EnginePPOCRv6, nil
		}
		if sysRes, sysErr := winapi.RecognizeText(img); sysErr == nil {
			return sysRes, ocr.EngineSystem, nil
		}
		return winapi.OCRResult{}, ocr.EnginePPOCRv6, err
	}
	res, err := winapi.RecognizeText(img)
	return res, ocr.EngineSystem, err
}

func makeRedactAnnotation(
	rc, clipBounds image.Rectangle,
	padX, padY int,
	kind canvas.Tool,
	style canvas.MosaicStyle,
	blockSize, id int,
) (canvas.Annotation, bool) {
	if kind != canvas.ToolBlur {
		kind = canvas.ToolPixelate
	}
	rc = image.Rect(rc.Min.X-padX, rc.Min.Y-padY, rc.Max.X+padX, rc.Max.Y+padY).Intersect(clipBounds)
	if rc.Dx() < 4 || rc.Dy() < 4 {
		return canvas.Annotation{}, false
	}
	return canvas.Annotation{
		ID:          id,
		Kind:        kind,
		Start:       canvas.PointF{X: float32(rc.Min.X), Y: float32(rc.Min.Y)},
		End:         canvas.PointF{X: float32(rc.Max.X), Y: float32(rc.Max.Y)},
		BlockSize:   blockSize,
		MosaicStyle: style,
	}, true
}

// buildRedactionAnnotations detects sensitive regions inside words and converts
// them into standard, non-destructive Mosaic or Blur annotations shifted by (offsetX, offsetY).
// When srcImg is non-nil, each box is ink-tightened to crisp glyph bounds with clean padding.
func buildRedactionAnnotations(
	words []winapi.OCRWord,
	imgBounds image.Rectangle,
	srcImg *image.RGBA,
	offsetX, offsetY int,
	customKeywords []string,
	kind canvas.Tool,
	style canvas.MosaicStyle,
	blockSize int,
	nextID *int,
) []canvas.Annotation {
	findings := redact.Detect(words, imgBounds, customKeywords)
	if len(findings) == 0 {
		return nil
	}
	anns := make([]canvas.Annotation, 0, len(findings))
	for _, f := range findings {
		rc := f.Rect.Add(image.Pt(offsetX, offsetY))
		clip := rc
		padX, padY := 0, 0
		if srcImg != nil {
			rc = redact.TightenRectToInk(srcImg, rc)
			h := max(1, rc.Dy())
			padX, padY = max(3, h/6), max(2, h/8)
			clip = srcImg.Bounds()
		}
		ann, ok := makeRedactAnnotation(rc, clip, padX, padY, kind, style, blockSize, *nextID+1)
		if !ok {
			continue
		}
		*nextID++
		anns = append(anns, ann)
	}
	return anns
}

// makeWordRedactionAnnotation builds a tightly fitted Mosaic/Blur annotation
// around a single clicked OCR word (with comfortable glyph padding).
func makeWordRedactionAnnotation(
	word winapi.OCRWord,
	clipBounds image.Rectangle,
	kind canvas.Tool,
	style canvas.MosaicStyle,
	blockSize int,
	id int,
) (canvas.Annotation, bool) {
	h := max(1, word.Rect.Dy())
	return makeRedactAnnotation(word.Rect, clipBounds, max(4, h/5), max(2, h/8), kind, style, blockSize, id)
}

// hitRedactionAnnotation finds the top-most mosaic or blur annotation containing
// image pixel (px, py) with a tiny tolerance so clicking an existing redaction
// cleanly toggles it off without stealing clicks from adjacent words.
func hitRedactionAnnotation(anns []canvas.Annotation, px, py float32) int {
	const tol float32 = 2.0
	for i := len(anns) - 1; i >= 0; i-- {
		a := anns[i]
		if a.Kind != canvas.ToolPixelate && a.Kind != canvas.ToolBlur {
			continue
		}
		minX, minY, maxX, maxY := a.Bounds()
		if px >= minX-tol && px <= maxX+tol && py >= minY-tol && py <= maxY+tol {
			return i
		}
	}
	return -1
}

// drawRedactionRemoveHint paints a subtle crimson outline and corner close badge
// over a hovered mosaic/blur block to signal one-click removal.
func drawRedactionRemoveHint(pt *ui.Painter, r ui.Rect) {
	if r.W < 2 || r.H < 2 {
		return
	}
	rad := min(float32(10), min(r.W, r.H)*0.28)
	if rad < 3 {
		rad = 3
	}
	pt.Fill(r, ui.Hex("#FF3B30").Alpha(0.14), rad)
	pt.StrokeDashed(r, ui.Hex("#FF453A").Alpha(0.85), rad, 1.4)

	const badge float32 = 14
	bx := r.X + r.W - badge*0.55
	by := r.Y - badge*0.45
	br := ui.Rect{X: bx, Y: by, W: badge, H: badge}
	pt.Shadow(br, badge/2, 0, 1, 4, 0, ui.RGBA(0, 0, 0, 0.30))
	pt.Fill(br, ui.Hex("#FF3B30"), badge/2)
	cx, cy := bx+badge*0.5, by+badge*0.5
	const arm float32 = 3.0
	pt.Line(cx-arm, cy-arm, cx+arm, cy+arm, 1.5, ui.Hex("#FFFFFF"))
	pt.Line(cx+arm, cy-arm, cx-arm, cy+arm, 1.5, ui.Hex("#FFFFFF"))
}

// drawWordRedactHint paints the hover preview box for one-click word or Alt+whole-line redaction.
func drawWordRedactHint(pt *ui.Painter, r ui.Rect, wholeLine bool) {
	if r.W < 2 || r.H < 2 {
		return
	}
	rad := max(float32(3), min(float32(8), min(r.W, r.H)*0.26))
	fill, stroke, w := ui.Hex("#2667F5").Alpha(0.16), ui.Hex("#5B95FF").Alpha(0.84), float32(1.25)
	if wholeLine {
		fill, stroke, w = ui.Hex("#5B95FF").Alpha(0.18), ui.Hex("#8CB4FF").Alpha(0.92), 1.4
	}
	pt.Fill(r, fill, rad)
	pt.StrokeDashed(r, stroke, rad, w)
}

type pendingRedactJob struct {
	gen         int
	selRect     image.Rectangle
	res         winapi.OCRResult
	eng         ocr.Engine
	words       []winapi.OCRWord
	pluginRects []image.Rectangle
	kind        canvas.Tool
	style       canvas.MosaicStyle
	blockSize   int
	errMsg      string
}

// smartRedactState coordinates offline OCR token caching and async sensitive-info
// redaction shared by both Companion Studio and the capture overlay.
type smartRedactState struct {
	redactMu      sync.Mutex
	redactBusy    bool
	redactGen     int
	pendingRedact *pendingRedactJob
	ocrWords      []winapi.OCRWord
	ocrLines      []winapi.OCRWord
	ocrSelRect    image.Rectangle
}

func (s *smartRedactState) clearSmartRedact() {
	s.redactMu.Lock()
	s.redactGen++
	s.redactBusy = false
	s.pendingRedact = nil
	s.redactMu.Unlock()
	s.ocrWords = nil
	s.ocrLines = nil
	s.ocrSelRect = image.Rectangle{}
}

func (s *smartRedactState) isRedactBusy() bool {
	s.redactMu.Lock()
	defer s.redactMu.Unlock()
	return s.redactBusy
}

func (s *smartRedactState) cacheSmartRedactWords(srcImg *image.RGBA, words []winapi.OCRWord, selRect image.Rectangle) {
	if srcImg == nil || len(words) == 0 {
		return
	}
	shifted := words
	if selRect.Min != (image.Point{}) {
		shifted = make([]winapi.OCRWord, len(words))
		for i, w := range words {
			shifted[i] = winapi.OCRWord{Text: w.Text, Rect: w.Rect.Add(selRect.Min)}
		}
	}
	s.ocrWords, s.ocrLines = redact.BuildInteractiveTokens(shifted, srcImg)
	s.ocrSelRect = selRect
}

func (s *smartRedactState) applyWords(
	appRef *App,
	srcImg *image.RGBA,
	words []winapi.OCRWord,
	bounds image.Rectangle,
	offX, offY int,
	kind canvas.Tool,
	style canvas.MosaicStyle,
	blockSize int,
	annot *annotSession,
) int {
	if srcImg == nil {
		return 0
	}
	var customKWs []string
	if appRef != nil {
		customKWs = redact.ParseKeywords(appRef.RedactKeywords())
	}
	candidates := buildRedactionAnnotations(words, bounds, srcImg, offX, offY, customKWs, kind, style, blockSize, &annot.nextAnnID)
	added := filterNonOverlappingRedactions(annot.annotations, candidates)
	if len(added) == 0 {
		return 0
	}
	annot.pushUndo()
	annot.annotations = append(annot.annotations, added...)
	annot.selectedIdx = -1
	annot.markDirty()
	return len(added)
}

func (s *smartRedactState) applyAndCache(
	appRef *App,
	srcImg *image.RGBA,
	words []winapi.OCRWord,
	selRect image.Rectangle,
	kind canvas.Tool,
	style canvas.MosaicStyle,
	blockSize int,
	annot *annotSession,
) int {
	if srcImg == nil {
		return 0
	}
	s.cacheSmartRedactWords(srcImg, words, selRect)
	localBounds := image.Rect(0, 0, selRect.Dx(), selRect.Dy())
	return s.applyWords(appRef, srcImg, words, localBounds, selRect.Min.X, selRect.Min.Y, kind, style, blockSize, annot)
}

func (s *smartRedactState) drainSmartRedact(
	appRef *App,
	srcImg *image.RGBA,
	annot *annotSession,
	live *liveTextState,
	emptyNotice string,
	foundFmt string,
) (string, bool) {
	s.redactMu.Lock()
	out := s.pendingRedact
	gen := s.redactGen
	s.pendingRedact = nil
	s.redactMu.Unlock()
	if out == nil || out.gen != gen {
		return "", false
	}
	if out.errMsg != "" {
		return out.errMsg, true
	}
	if srcImg != nil {
		live.CacheResult(out.res, out.eng, out.selRect)
	}
	n := s.applyAndCache(appRef, srcImg, out.words, out.selRect, out.kind, out.style, out.blockSize, annot)
	if len(out.pluginRects) > 0 && srcImg != nil {
		shifted := make([]image.Rectangle, 0, len(out.pluginRects))
		for _, rc := range out.pluginRects {
			shifted = append(shifted, rc.Add(out.selRect.Min))
		}
		n += annot.redactPixelRects(shifted, out.selRect)
	}
	if n > 0 {
		return fmt.Sprintf(foundFmt, n), true
	}
	return emptyNotice, true
}

func (s *smartRedactState) startSmartRedact(
	appRef *App,
	srcImg *image.RGBA,
	selRect image.Rectangle,
	kind canvas.Tool,
	style canvas.MosaicStyle,
	blockSize int,
	annot *annotSession,
	foundFmt, emptyCachedNotice string,
	notify func(),
) (string, bool) {
	if srcImg == nil || selRect.Dx() < 8 || selRect.Dy() < 8 {
		return "", false
	}
	if len(s.ocrWords) > 0 && s.ocrSelRect == selRect {
		if n := s.applyWords(appRef, srcImg, s.ocrWords, srcImg.Bounds(), 0, 0, kind, style, blockSize, annot); n > 0 {
			return fmt.Sprintf(foundFmt, n), true
		}
		return emptyCachedNotice, true
	}

	s.redactMu.Lock()
	if s.redactBusy {
		s.redactMu.Unlock()
		return "", false
	}
	s.redactBusy = true
	s.redactGen++
	gen := s.redactGen
	s.redactMu.Unlock()

	target := srcImg
	if selRect != srcImg.Bounds() {
		target = winapi.CropRGBA(srcImg, selRect)
	}
	go func() {
		out := pendingRedactJob{gen: gen, selRect: selRect, kind: kind, style: style, blockSize: blockSize}
		if appRef == nil {
			out.errMsg = "离线识别不可用"
		} else if res, usedEng, err := appRef.RecognizeOCR(target); err != nil {
			out.errMsg = "识别失败：" + err.Error()
		} else {
			out.res, out.eng, out.words = res, usedEng, res.Words
			// Fail-Closed privacy contract: any enabled redact.detector plugin error aborts redaction.
			if pRects, pErr := appRef.RunRedactDetectorPlugins(context.Background(), target, res.Text); pErr != nil {
				out.errMsg = pErr.Error()
			} else {
				out.pluginRects = pRects
			}
		}
		s.redactMu.Lock()
		if s.redactGen == gen {
			s.redactBusy = false
			s.pendingRedact = &out
		}
		s.redactMu.Unlock()
		if notify != nil {
			notify()
		}
	}()
	return "", false
}

// RecognizeTextFromImage runs offline OCR (PP-OCRv6 when selected & installed,
// otherwise enhanced Windows native OCR) asynchronously. When OCRAutoCopy is
// enabled, recognized text is copied straight to the clipboard with a quiet toast
// without opening a blocking text popup; otherwise results open in a Liquid Glass card.
func (a *App) RecognizeTextFromImage(img *image.RGBA) {
	if img == nil {
		return
	}
	eng := a.OCREngine()
	if eng == ocr.EnginePPOCRv6 && !a.PPOCRInstalled() {
		eng = ocr.EngineSystem
	}
	if a.OCRAutoCopy() {
		go func() {
			res, _, err := a.RecognizeOCRWithEngine(img, eng)
			if err != nil {
				a.NotifyToast("文字识别失败")
				return
			}
			txt := strings.TrimSpace(res.Text)
			if txt == "" {
				a.NotifyToast("未识别到可提取的文字")
				return
			}
			a.writeClipboardText(res.Text)
			a.NotifyToast(fmt.Sprintf("已识别并复制 %d 字到剪贴板", len([]rune(res.Text))))
		}()
		return
	}
	ow := a.openOCRWindow()
	ow.runRecognition(img, eng)
}

// OpenOCRTextWindow presents already-recognized OCR text in the editable floating
// text window without re-running recognition (while still allowing engine switching).
func (a *App) OpenOCRTextWindow(img *image.RGBA, text string, lines int, eng ocr.Engine) {
	if eng == "" {
		eng = a.OCREngine()
	}
	ow := a.openOCRWindow()
	ow.mu.Lock()
	ow.srcImg = img
	ow.engine = eng
	ow.pluginMode = false
	ow.pluginTitle = ""
	ow.loadingMsg = ""
	ow.sourcePreview = ""
	ow.startedAt = time.Time{}
	ow.onCancel = nil
	ow.loading = false
	ow.text = text
	ow.lines = max(1, lines)
	if strings.TrimSpace(text) == "" {
		ow.errMsg = "未在选区中识别到可提取的文字"
		ow.lines = 0
	} else {
		ow.errMsg = ""
	}
	w := ow.win
	ow.mu.Unlock()
	if w != nil {
		w.Update(func() {})
	}
}

// OpenPluginLoadingCard opens (or transitions) the floating Liquid Glass result card
// directly into a live waiting state with elapsed timer, optional source text preview,
// and Cancel action so clicking Translate/Vision in Live OCR has zero blank gap.
func (a *App) OpenPluginLoadingCard(title, sourcePreview string, startedAt time.Time, onCancel func()) {
	if startedAt.IsZero() {
		startedAt = time.Now()
	}
	preview := strings.TrimSpace(sourcePreview)
	if r := []rune(preview); len(r) > 120 {
		preview = string(r[:120]) + "…"
	}
	open := func() {
		ow := a.openOCRWindow()
		ow.mu.Lock()
		ow.srcImg = nil
		ow.pluginMode = true
		ow.pluginTitle = title
		ow.loadingMsg = "正在等待「" + title + "」响应"
		ow.sourcePreview = preview
		ow.startedAt = startedAt
		ow.onCancel = onCancel
		ow.loading = true
		ow.text = ""
		ow.errMsg = ""
		ow.lines = 0
		w := ow.win
		ow.mu.Unlock()
		if w != nil {
			w.Update(func() {})
		}
	}
	if mygo.App.IsReady() {
		go mygo.RunOnMain(open)
	} else {
		open()
	}
}

// OpenPluginResultCard transitions the open floating plugin card in place (or opens it)
// to present a plugin's returned card text or error message cleanly.
func (a *App) OpenPluginResultCard(title, text, errMsg string) {
	if strings.TrimSpace(title) == "" {
		title = "插件结果"
	}
	show := func() {
		ow := a.openOCRWindow()
		ow.mu.Lock()
		ow.srcImg = nil
		ow.pluginMode = true
		ow.pluginTitle = title
		ow.loadingMsg = ""
		ow.onCancel = nil
		ow.loading = false
		ow.text = text
		ow.errMsg = errMsg
		if strings.TrimSpace(text) != "" {
			ow.lines = max(1, strings.Count(text, "\n")+1)
		} else {
			ow.lines = 0
		}
		w := ow.win
		ow.mu.Unlock()
		if w != nil {
			w.Update(func() {})
		}
	}
	if mygo.App.IsReady() {
		go mygo.RunOnMain(show)
	} else {
		show()
	}
}

// ClosePluginLoadingCardIfIdle closes the floating card only if it is still showing
// a plugin loading state (e.g. plugin finished with only a toast or was canceled).
func (a *App) ClosePluginLoadingCardIfIdle() {
	if a == nil {
		return
	}
	a.mu.Lock()
	ow := a.ocrWin
	a.mu.Unlock()
	if ow == nil {
		return
	}
	ow.mu.Lock()
	shouldClose := ow.pluginMode && ow.loading
	ow.onCancel = nil
	ow.mu.Unlock()
	if shouldClose {
		if mygo.App.IsReady() {
			go mygo.RunOnMain(ow.Close)
		} else {
			ow.Close()
		}
	}
}

func (o *ocrResultWindow) runRecognition(img *image.RGBA, eng ocr.Engine) {
	o.mu.Lock()
	o.srcImg = img
	o.engine = eng
	o.pluginMode = false
	o.pluginTitle = ""
	o.loadingMsg = ""
	o.sourcePreview = ""
	o.startedAt = time.Time{}
	o.onCancel = nil
	o.loading = true
	o.text = ""
	o.errMsg = ""
	o.lines = 0
	w := o.win
	o.mu.Unlock()
	if w != nil {
		w.Update(func() {})
	}

	go func() {
		res, used, err := o.app.RecognizeOCRWithEngine(img, eng)

		o.mu.Lock()
		o.engine = used
		o.loading = false
		if err != nil {
			o.errMsg = err.Error()
		} else if strings.TrimSpace(res.Text) == "" {
			o.errMsg = "未在选区中识别到可提取的文字"
		} else {
			o.text = res.Text
			o.lines = len(res.Lines)
		}
		win := o.win
		o.mu.Unlock()
		if win != nil {
			win.Update(func() {})
		}
	}()
}

func (a *App) openOCRWindow() *ocrResultWindow {
	a.mu.Lock()
	if a.ocrWin != nil && (a.ocrWin.win != nil || !mygo.App.IsReady()) {
		ow := a.ocrWin
		w := ow.win
		a.mu.Unlock()
		if w != nil {
			w.Show()
			w.Focus()
		}
		return ow
	}
	a.mu.Unlock()

	ow := &ocrResultWindow{
		app:     a,
		loading: true,
	}

	if !mygo.App.IsReady() {
		a.mu.Lock()
		a.ocrWin = ow
		a.mu.Unlock()
		return ow
	}

	const (
		winW = 480
		winH = 380
	)
	work := displayWorkArea(activeDisplay())
	x, y := centeredWindowPosition(work, winW, winH)

	w := mygo.NewWindow(mygo.WindowOptions{
		Title:           "Koma · 文字识别",
		X:               x,
		Y:               y,
		Width:           winW,
		Height:          winH,
		MinWidth:        360,
		MinHeight:       240,
		Frameless:       true,
		AlwaysOnTop:     true,
		SkipTaskbar:     true,
		DisableMinimize: true,
		DisableMaximize: true,
		CornerRadius:    12,
		BackgroundColor: "light-dark(#F7F9FC, #1B1E26)",
		Content:         ui.View(ow.view),
	})
	ow.win = w

	a.mu.Lock()
	a.ocrWin = ow
	a.mu.Unlock()

	w.OnClosed(func() {
		a.mu.Lock()
		if a.ocrWin == ow {
			a.ocrWin = nil
		}
		a.mu.Unlock()
		ow.mu.Lock()
		cancelFn := ow.onCancel
		wasLoading := ow.pluginMode && ow.loading
		ow.srcImg = nil
		ow.text = ""
		ow.errMsg = ""
		ow.onCancel = nil
		ow.win = nil
		ow.mu.Unlock()
		if wasLoading && cancelFn != nil {
			cancelFn()
		}
		reclaimMemoryAsync()
		a.scheduleTrayTrim()
	})
	w.Focus()
	return ow
}

func (o *ocrResultWindow) Close() {
	o.mu.Lock()
	w := o.win
	o.mu.Unlock()
	if w != nil {
		w.Close()
	}
}

func (o *ocrResultWindow) copyText(closeAfter bool) {
	o.mu.Lock()
	txt := o.text
	o.mu.Unlock()
	if strings.TrimSpace(txt) == "" {
		return
	}
	o.app.writeClipboardText(txt)
	o.app.NotifyToast(fmt.Sprintf("已复制 %d 字到剪贴板", len([]rune(txt))))
	if closeAfter {
		o.Close()
	}
}

func (o *ocrResultWindow) view(c *ui.Context) {
	dark := o.app.IsDarkMode()
	if dark {
		c.SetTheme(ui.DarkTheme().WithAccent(glasswork.KindDark.Inks().Accent))
	} else {
		c.SetTheme(ui.LightTheme().WithAccent(glasswork.KindLight.Inks().Accent))
	}

	if c.Shortcut(0, ui.KeyEscape) {
		o.Close()
		return
	}
	if c.Shortcut(ui.Ctrl, ui.KeyEnter) {
		o.copyText(true)
		return
	}

	o.mu.Lock()
	loading := o.loading
	pluginMode := o.pluginMode
	pluginTitle := o.pluginTitle
	loadingMsg := o.loadingMsg
	sourcePreview := o.sourcePreview
	startedAt := o.startedAt
	onCancel := o.onCancel
	errMsg := o.errMsg
	lines := o.lines
	eng := o.engine
	srcImg := o.srcImg
	textLen := len([]rune(o.text))
	o.mu.Unlock()
	if eng == "" {
		eng = o.app.OCREngine()
	}

	kind := glasswork.KindLight
	cardBg := ui.Hex("#F4F3EE")
	textPrimary := ui.Hex("#141413")
	textSecondary := ui.Hex("#64635E")
	fieldBg := ui.Hex("#FAF9F5")
	secBtnBg := ui.Hex("#FAF9F5")
	hairline := ui.RGBA(20, 19, 16, 0.09)
	if dark {
		kind = glasswork.KindDark
		cardBg = ui.Hex("#111113")
		textPrimary = ui.Hex("#F4F3EF")
		textSecondary = ui.Hex("#9E9D98")
		fieldBg = ui.Hex("#18181A")
		secBtnBg = ui.Hex("#222225")
		hairline = ui.RGBA(255, 255, 255, 0.10)
	}
	c.Root().Background(cardBg)
	inks := kind.Inks()

	// Make the whole card surface a native DragWindow handle so dragging from the
	// top margin, header, side padding, or footer moves the popup smoothly.
	// Interactive children (buttons, TextArea) appear earlier in MyGo's hit chain
	// and keep full click/edit behavior. Never call Clicked/RightClicked on card.
	card := ui.Column(c.Key("ocr-card")).
		Fill().Padding(18, 20, 16, 20).Gap(14).
		DragWindow().Draw(func(pt *ui.Painter, r ui.Rect) {
		drawStudioCanvasBackdrop(pt, r, dark)
	})
	_ = card.WindowDoubleClicked()
	card.Children(func() {
		// Header bar
		ui.Row(c.Key("ocr-header")).AlignItems(ui.Center).Gap(9).Shrink(0).Children(func() {
			headerIcon := icons.OCR.Active
			headerTitle := "文字识别"
			if pluginMode {
				headerIcon = icons.Plugin.Active
				if strings.TrimSpace(pluginTitle) != "" {
					headerTitle = pluginTitle
				} else {
					headerTitle = "扩展插件"
				}
			}
			ui.Box(c).Size(28, 28).Radius(9).Center().
				Background(inks.AccentFill).Border(1, inks.AccentBorder).Children(func() {
				ui.Icon(c, headerIcon).Size(15.5, 15.5).TextColor(inks.Accent).Shrink(0)
			})
			ui.Text(c, headerTitle).FontSize(15.5).FontWeight(700).LetterSpacing(-0.25).TextColor(textPrimary).SingleLine()

			if !pluginMode {
				// Interactive engine pill: switch engines immediately if PP-OCRv6 is installed,
				// or jump straight to Settings to download PP-OCRv6 on demand.
				ppInstalled := o.app.PPOCRInstalled()
				engTip := "点击前往「设置 → 文字识别」按需下载高精度 PP-OCRv6"
				if ppInstalled {
					if eng == ocr.EnginePPOCRv6 {
						engTip = "当前使用 PP-OCRv6，点击切换为系统原生重识别"
					} else {
						engTip = "当前使用系统原生，点击切换为 PP-OCRv6 重识别"
					}
				}
				engPill := ui.Row(c.Key("ocr-engine-pill")).
					Height(24).Padding(0, 9, 0, 9).Radius(12).AlignItems(ui.Center).Shrink(0).
					Background(secBtnBg).Border(1, hairline).
					Role(ui.RoleButton).Label("切换识别引擎").
					Cursor(ui.CursorPointer).Tooltip(engTip)
				if eng == ocr.EnginePPOCRv6 {
					engPill.Background(inks.AccentFill).Border(1, inks.AccentBorder)
				}
				engCol := textSecondary
				if eng == ocr.EnginePPOCRv6 {
					engCol = inks.Accent
				}
				glasswork.ApplyLiquidButton(engPill, glasswork.CompactButtonOpts())
				engPill.Children(func() {
					ui.Text(c, eng.DisplayName()).FontSize(11).FontWeight(600).TextColor(engCol).SingleLine()
				})
				if engPill.Clicked() && !loading {
					if ppInstalled && srcImg != nil {
						next := ocr.EnginePPOCRv6
						if eng == ocr.EnginePPOCRv6 {
							next = ocr.EngineSystem
						}
						o.app.SetOCREngine(next)
						o.runRecognition(srcImg, next)
					} else {
						o.app.ShowSettings()
					}
				}
			}

			ui.Box(c).Grow(1)
			closeBtn := ui.Box(c.Key("ocr-close")).
				Size(26, 26).Center().Radius(13).
				Role(ui.RoleButton).Label("关闭").
				Cursor(ui.CursorPointer).Tooltip("关闭 (Esc)")
			if closeBtn.Hovered() {
				closeBtn.Background(inks.Hover)
			}
			glasswork.ApplyLiquidButton(closeBtn, glasswork.CompactButtonOpts())
			closeBtn.Children(func() {
				ui.Icon(c, icons.Close.For(closeBtn.Hovered() || closeBtn.Pressed())).Size(15, 15).TextColor(textSecondary)
			})
			if closeBtn.Clicked() {
				o.Close()
			}
		})

		// Body
		if loading {
			if pluginMode {
				elapsed := time.Since(startedAt)
				if startedAt.IsZero() || elapsed < 0 {
					elapsed = 0
				}
				reduceMotion := c.Preferences().ReduceMotion
				msg := loadingMsg
				if msg == "" {
					msg = "正在等待插件响应"
				}
				ui.Column(c.Key("plugin-card-loading")).Grow(1).Center().Padding(20, 24, 20, 24).Gap(12).
					Radius(14).Background(fieldBg).Border(1, hairline).Children(func() {
					ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
						drawOpticalSpinnerDot(c, inks.Accent, elapsed, reduceMotion)
						ui.Text(c, fmt.Sprintf("%s… %.1fs", msg, elapsed.Seconds())).
							FontSize(13.5).FontWeight(600).TextColor(textPrimary).SingleLine()
					})
					ui.Box(c).Width(240).Height(3).Radius(1.5).Draw(func(pt *ui.Painter, r ui.Rect) {
						pt.Fill(r, inks.Accent.Alpha(0.16), 1.5)
						if reduceMotion {
							pt.Fill(ui.Rect{X: r.X, Y: r.Y, W: r.W * 0.45, H: r.H}, inks.Accent.Alpha(0.75), 1.5)
							return
						}
						pos := float32(math.Mod(elapsed.Seconds()*0.68, 1.35)) - 0.35
						segW := r.W * 0.35
						x0 := max(r.X, r.X+pos*r.W)
						x1 := min(r.X+r.W, r.X+pos*r.W+segW)
						if x1 > x0 {
							pt.Fill(ui.Rect{X: x0, Y: r.Y, W: x1 - x0, H: r.H}, inks.Accent, 1.5)
						}
					})
					if sourcePreview != "" {
						ui.Box(c).MaxWidth(380).Padding(8, 12, 8, 12).Radius(10).
							Background(inks.Hover).Border(1, hairline).Children(func() {
							ui.Text(c, sourcePreview).FontSize(11.5).TextColor(textSecondary).LineHeight(1.4)
						})
					}
				})
				if reduceMotion {
					c.After(500 * time.Millisecond)
				} else {
					c.After(100 * time.Millisecond)
				}
			} else {
				ui.Column(c).Grow(1).Center().Gap(10).Radius(14).Background(fieldBg).Border(1, hairline).Children(func() {
					ui.Icon(c, icons.OCR.Active).Size(28, 28).TextColor(inks.Accent)
					ui.Text(c, "正在识别文字…").FontSize(13).FontWeight(600).TextColor(textSecondary)
				})
			}
		} else if errMsg != "" {
			ui.Column(c).Grow(1).Center().Padding(16).Gap(8).Radius(14).Background(fieldBg).Border(1, hairline).Children(func() {
				ui.Text(c, errMsg).FontSize(13).FontWeight(500).TextColor(textSecondary)
			})
		} else {
			ui.TextArea(c.Key("ocr-textarea"), &o.text).
				Grow(1).Padding(14, 16, 14, 16).Radius(14).
				Background(fieldBg).Border(1, hairline).
				FontSize(13.5).TextColor(textPrimary)
		}

		// Footer actions
		ui.Row(c.Key("ocr-footer")).AlignItems(ui.Center).Gap(8).Shrink(0).Children(func() {
			if loading && pluginMode && onCancel != nil {
				ui.Box(c).Grow(1)
				cancelBtn := ui.Row(c.Key("plugin-card-cancel")).
					Height(32).Padding(0, 14, 0, 14).Radius(16).AlignItems(ui.Center).
					Background(secBtnBg).Border(1, hairline).
					Role(ui.RoleButton).Label("取消插件请求").
					Cursor(ui.CursorPointer).Tooltip("取消等待并关闭 (Esc)")
				fg := textSecondary
				if cancelBtn.Hovered() {
					cancelBtn.Background(inks.DangerFill).Border(1, inks.Danger.Alpha(0.35))
					fg = inks.Danger
				}
				glasswork.ApplyLiquidButton(cancelBtn, glasswork.CompactButtonOpts())
				cancelBtn.Children(func() {
					ui.Text(c, "取消").FontSize(12.5).FontWeight(600).TextColor(fg)
				})
				if cancelBtn.Clicked() {
					onCancel()
					o.Close()
				}
				return
			}
			if !loading && errMsg == "" && textLen > 0 {
				ui.Box(c).Padding(3, 9, 3, 9).Radius(9).
					Background(inks.Hover).Border(1, hairline).Children(func() {
					ui.Textf(c, "%d 行 · %d 字", max(1, lines), textLen).
						FontSize(11.5).FontWeight(600).TextColor(textSecondary).SingleLine()
				})
			}
			ui.Box(c).Grow(1)
			if !loading && errMsg == "" && textLen > 0 {
				copyOnly := ui.Row(c.Key("ocr-copy-keep")).
					Height(34).Padding(0, 14, 0, 12).Gap(6).Radius(17).
					AlignItems(ui.Center).Role(ui.RoleButton).Label("仅复制").
					Background(secBtnBg).Border(1, hairline).
					Cursor(ui.CursorPointer).Tooltip("复制全部文本并保持窗口打开")
				if copyOnly.Hovered() {
					copyOnly.Border(1, inks.AccentBorder)
				}
				glasswork.ApplyLiquidButton(copyOnly, glasswork.CompactButtonOpts())
				copyOnly.Children(func() {
					ui.Icon(c, icons.Copy.Idle).Size(15.5, 15.5).TextColor(textPrimary)
					ui.Text(c, "复制").FontSize(12.5).FontWeight(600).TextColor(textPrimary).SingleLine()
				})
				if copyOnly.Clicked() {
					o.copyText(false)
				}

				if glassCTABtn(c, "ocr-copy-close", "复制并关闭", "复制并关闭", "复制全部文本并关闭 (Ctrl+Enter)", icons.Check.Active, 34, 15.5, 12.5, 16, 13, 6, 0, inks, false) {
					o.copyText(true)
				}
			}
		})
	})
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
