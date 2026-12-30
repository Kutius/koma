package app

import (
	"context"
	"fmt"
	"image"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo/ui"

	"koma/internal/glasswork"
	"koma/internal/icons"
	"koma/internal/ocr"
	"koma/internal/translate"
)

// translateState manages the non-destructive Magnetic Liquid Glass Translation Lens
// and inline Live Text micro-selection translation, sharing liveTextState's OCR cache.
type translateState struct {
	Active          bool
	PendingAfterOCR bool
	Loading         bool
	Streaming       bool
	NotConfigured   bool
	ErrMsg          string

	TargetLang   translate.TargetLang
	OverrideLang translate.TargetLang
	Flipped      bool
	InPlace      bool // true = WeChat-style simple in-place cover directly over screenshot
	ShowSource   bool
	Collapsed    bool
	Peeking      bool // Hold Space to hide in-place cover / ghost floating lens and inspect original image

	// Interactive header-drag offset for large-webpage / fullscreen docked sheets
	DragOffX        float32
	DragOffY        float32
	dragging        bool
	dragOrigX       float32
	dragOrigY       float32
	dragAccX        float32
	dragAccY        float32
	lensHoverActive bool

	// Clustered semantic OCR blocks and streamed per-block translations
	Blocks         []ocr.TextBlock
	InPlaceStyles  []inPlacePatchStyle
	Translated     []string
	RawFallback    string
	MatchedMarkers bool
	SourceAllText  string

	// Bidirectional optical spotlight coupling (Lens <-> Screenshot)
	HoveredBlock     int // -1 if none
	JumpToBlock      int // >= 0 triggers ScrollIntoView on the next frame, then resets to -1
	PendingCopyBlock int // >= 0 after clicking a translated block in InPlace mode
	LastLensRect     ui.Rect

	// Inline micro-selection translation inside Live Text floating quick pill
	MicroActive  bool
	MicroLoading bool
	MicroSource  string
	MicroResult  string
	MicroErr     string
	MicroTarget  translate.TargetLang
	MicroFlipped bool

	// Async SSE worker coordination
	mu             sync.Mutex
	gen            int
	cancel         context.CancelFunc
	pendingUpdate  *translate.StreamUpdate
	pendingErr     string
	pendingDone    bool
	probingOllama  bool
	ollamaProbeErr string
	ollamaReady    bool

	microMu     sync.Mutex
	microGen    int
	microCancel context.CancelFunc
	microPend   *string
	microErrP   string
	microDoneP  bool

	// Per-selection/language translation cache so toggling [原文 | 译文] is instant (0ms)
	cacheRegion     image.Rectangle
	cacheTarget     translate.TargetLang
	cacheFlipped    bool
	cacheBlocks     []ocr.TextBlock
	cacheTranslated []string
	cacheRaw        string
	cacheMatched    bool
	cacheSource     string
}

func (ts *translateState) initDefaults() {
	if !ts.Active && !ts.MicroActive && ts.HoveredBlock == 0 && len(ts.Blocks) == 0 {
		ts.HoveredBlock = -1
		ts.JumpToBlock = -1
		ts.PendingCopyBlock = -1
	}
}

// ShowsFloatingLens reports whether the side Magnetic Liquid Glass Lens should be mounted.
// In WeChat-style InPlace mode, the Lens stays hidden unless an error or setup card needs display.
func (ts *translateState) ShowsFloatingLens() bool {
	if !ts.Active {
		return false
	}
	if !ts.InPlace {
		return true
	}
	return ts.NotConfigured || (ts.ErrMsg != "" && !ts.HasTranslatedText())
}

// TakeClickedBlockText returns and clears the translated text of a block clicked
// directly on the screenshot in InPlace mode.
func (ts *translateState) TakeClickedBlockText() string {
	idx := ts.PendingCopyBlock
	ts.PendingCopyBlock = -1
	if idx < 0 || !ts.Active {
		return ""
	}
	if ts.MatchedMarkers && idx < len(ts.Translated) {
		return strings.TrimSpace(ts.Translated[idx])
	}
	if idx == 0 {
		return strings.TrimSpace(ts.RawFallback)
	}
	return ""
}

// CancelStreams stops any in-flight SSE HTTP requests immediately so closing an
// overlay, changing selection, or switching languages never wastes tokens or bandwidth.
func (ts *translateState) CancelStreams() {
	ts.mu.Lock()
	ts.gen++
	cancel := ts.cancel
	ts.cancel = nil
	ts.pendingUpdate = nil
	ts.pendingErr = ""
	ts.pendingDone = false
	ts.mu.Unlock()
	if cancel != nil {
		cancel()
	}

	ts.cancelMicroStream()
}

func (ts *translateState) cancelMicroStream() {
	ts.microMu.Lock()
	ts.microGen++
	cancel := ts.microCancel
	ts.microCancel = nil
	ts.microPend = nil
	ts.microErrP = ""
	ts.microDoneP = false
	ts.microMu.Unlock()
	if cancel != nil {
		cancel()
	}
}

// Reset clears both live translation state and cached results (on selection reset or close).
func (ts *translateState) Reset() {
	ts.CancelStreams()
	ts.Active = false
	ts.PendingAfterOCR = false
	ts.Loading = false
	ts.Streaming = false
	ts.NotConfigured = false
	ts.ErrMsg = ""
	ts.TargetLang = ""
	ts.OverrideLang = ""
	ts.Flipped = false
	ts.Collapsed = false
	ts.Peeking = false
	ts.DragOffX = 0
	ts.DragOffY = 0
	ts.dragging = false
	ts.Blocks = nil
	ts.InPlaceStyles = nil
	ts.Translated = nil
	ts.RawFallback = ""
	ts.MatchedMarkers = false
	ts.SourceAllText = ""
	ts.HoveredBlock = -1
	ts.JumpToBlock = -1
	ts.PendingCopyBlock = -1
	ts.LastLensRect = ui.Rect{}
	ts.ResetMicro()

	ts.cacheRegion = image.Rectangle{}
	ts.cacheTarget = ""
	ts.cacheFlipped = false
	ts.cacheBlocks = nil
	ts.cacheTranslated = nil
	ts.cacheRaw = ""
	ts.cacheMatched = false
	ts.cacheSource = ""
}

// Exit leaves translation mode while retaining cached translations for instant re-entry.
func (ts *translateState) Exit() {
	ts.CancelStreams()
	ts.Active = false
	ts.PendingAfterOCR = false
	ts.Loading = false
	ts.Streaming = false
	ts.Peeking = false
	ts.dragging = false
	ts.HoveredBlock = -1
	ts.JumpToBlock = -1
	ts.PendingCopyBlock = -1
	ts.ResetMicro()
}

// ResetMicro closes the inline Live Text micro-translation bubble and cancels its stream.
func (ts *translateState) ResetMicro() {
	ts.cancelMicroStream()
	ts.MicroActive = false
	ts.MicroLoading = false
	ts.MicroSource = ""
	ts.MicroResult = ""
	ts.MicroErr = ""
	ts.MicroTarget = ""
	ts.MicroFlipped = false
}

// FullTranslatedText returns the complete translated copy ready for clipboard or Pin.
func (ts *translateState) FullTranslatedText() string {
	if ts.MatchedMarkers && len(ts.Translated) > 0 {
		parts := make([]string, 0, len(ts.Translated))
		for _, t := range ts.Translated {
			if s := strings.TrimSpace(t); s != "" {
				parts = append(parts, s)
			}
		}
		if len(parts) > 0 {
			return strings.Join(parts, "\n\n")
		}
	}
	return strings.TrimSpace(ts.RawFallback)
}

// HasTranslatedText reports whether any translated text has arrived.
func (ts *translateState) HasTranslatedText() bool {
	return ts.FullTranslatedText() != ""
}

// StartBlocks launches (or serves from cache) per-block streaming translation
// for the recognized Live Text lines in region.
func (ts *translateState) StartBlocks(
	appRef *App,
	lines []liveTextLine,
	fallbackText string,
	region image.Rectangle,
	srcImg *image.RGBA,
	coordOffset image.Point,
	fallbackDark bool,
	force bool,
	notify func(),
) {
	ts.initDefaults()
	ts.CancelStreams()
	ts.Active = true
	ts.PendingAfterOCR = false
	ts.Collapsed = false
	ts.Peeking = false
	ts.HoveredBlock = -1
	ts.JumpToBlock = -1
	ts.PendingCopyBlock = -1
	ts.ErrMsg = ""
	ts.NotConfigured = false
	ts.ResetMicro()

	cfg := translate.DefaultConfig()
	if appRef != nil {
		cfg = appRef.TranslateConfig()
	}
	ts.InPlace = cfg.DisplayMode == translate.DisplayModeInPlace

	// Cluster Live Text lines into column-aware Gestalt reading blocks.
	// Free web batch translation & InPlace cover allow finer per-row granularity
	// (up to MaxInPlaceBlocks) so dense lists/tables never collapse into giant blobs.
	ocrLines := make([]ocr.TextLine, 0, len(lines))
	for _, ln := range lines {
		if len(ln.Runes) == 0 || len(ln.RuneBoxes) == 0 {
			continue
		}
		ocrLines = append(ocrLines, ocr.TextLine{
			Text:  ln.Text,
			Runes: ln.Runes,
			Boxes: ln.RuneBoxes,
			Y0:    ln.Bounds.Min.Y,
			Y1:    ln.Bounds.Max.Y,
		})
	}
	var blocks []ocr.TextBlock
	if ts.InPlace {
		blocks = ocr.GroupLinesForInPlace(ocrLines)
	} else {
		maxBlocks := ocr.MaxTranslateBlocks
		if cfg.IsFreeWeb() {
			maxBlocks = 40
		}
		blocks = ocr.GroupLinesIntoBlocksLimit(ocrLines, maxBlocks)
	}
	if len(blocks) == 0 && strings.TrimSpace(fallbackText) != "" {
		blocks = []ocr.TextBlock{{ID: 1, Text: strings.TrimSpace(fallbackText), Rect: region}}
	}

	// Clean residual UI-icon OCR noise (for both PP-OCRv6 & native OCR) and drop
	// blocks that reduce to empty pure-icon artifacts so we never cover standalone icons.
	cleanedBlocks := make([]ocr.TextBlock, 0, len(blocks))
	for _, b := range blocks {
		cleanTxt := ocr.CleanTranslateBlockText(b.Text)
		if cleanTxt == "" {
			continue
		}
		b.Text = cleanTxt
		b.ID = len(cleanedBlocks) + 1
		cleanedBlocks = append(cleanedBlocks, b)
	}
	blocks = cleanedBlocks

	ts.Blocks = blocks
	ts.InPlaceStyles = sampleInPlaceBlockStyles(srcImg, coordOffset, blocks, fallbackDark)

	if len(blocks) == 0 {
		ts.Loading = false
		ts.Streaming = false
		ts.ErrMsg = "未识别到可翻译的文字"
		return
	}

	sources := make([]string, len(blocks))
	var allSrc strings.Builder
	for i, b := range blocks {
		sources[i] = b.Text
		if i > 0 {
			allSrc.WriteString("\n\n")
		}
		allSrc.WriteString(b.Text)
	}
	ts.SourceAllText = allSrc.String()

	target, flipped := cfg.SmartResolveTarget(ts.SourceAllText)
	if ts.OverrideLang != "" {
		target = translate.NormalizeTargetLang(string(ts.OverrideLang))
		flipped = false
	}
	ts.TargetLang = target
	ts.Flipped = flipped

	// Serve instantaneously from cache if selection, display grouping, & target language match.
	if !force && region != (image.Rectangle{}) && ts.cacheRegion == region && ts.cacheTarget == target &&
		len(ts.cacheBlocks) == len(blocks) && (len(ts.cacheTranslated) > 0 || ts.cacheRaw != "") {
		ts.Blocks = append([]ocr.TextBlock(nil), ts.cacheBlocks...)
		ts.InPlaceStyles = sampleInPlaceBlockStyles(srcImg, coordOffset, ts.Blocks, fallbackDark)
		ts.Translated = append([]string(nil), ts.cacheTranslated...)
		ts.RawFallback = ts.cacheRaw
		ts.MatchedMarkers = ts.cacheMatched
		ts.Flipped = ts.cacheFlipped
		ts.Loading = false
		ts.Streaming = false
		return
	}

	// Check configuration before firing network request (test hooks bypass config check).
	hasHook := false
	if appRef != nil {
		appRef.mu.Lock()
		hasHook = appRef.translateBlocksHook != nil
		appRef.mu.Unlock()
	}
	if !hasHook && !cfg.IsConfigured() {
		ts.Loading = false
		ts.Streaming = false
		ts.NotConfigured = true
		return
	}

	ts.Loading = true
	ts.Streaming = true
	ts.Translated = make([]string, len(blocks))
	ts.RawFallback = ""
	ts.MatchedMarkers = false

	ctx, cancel := context.WithCancel(context.Background())
	ts.mu.Lock()
	ts.gen++
	gen := ts.gen
	ts.cancel = cancel
	ts.pendingUpdate = nil
	ts.pendingErr = ""
	ts.pendingDone = false
	ts.mu.Unlock()

	blocksCopy := append([]ocr.TextBlock(nil), blocks...)
	go func() {
		defer cancel()
		onUpd := func(u translate.StreamUpdate) {
			cp := u
			cp.Blocks = append([]string(nil), u.Blocks...)
			ts.mu.Lock()
			if ts.gen == gen {
				ts.pendingUpdate = &cp
			}
			ts.mu.Unlock()
			if notify != nil {
				notify()
			}
		}

		final, err := appRef.TranslateBlocksStream(ctx, sources, target, onUpd)
		ts.mu.Lock()
		if ts.gen == gen {
			if err != nil && ctx.Err() == nil {
				ts.pendingErr = err.Error()
			} else if ctx.Err() == nil {
				cp := final
				cp.Blocks = append([]string(nil), final.Blocks...)
				cp.Done = true
				ts.pendingUpdate = &cp
				ts.cacheRegion = region
				ts.cacheTarget = target
				ts.cacheFlipped = flipped
				ts.cacheBlocks = blocksCopy
				ts.cacheTranslated = append([]string(nil), cp.Blocks...)
				ts.cacheRaw = cp.RawText
				ts.cacheMatched = cp.MatchedMarkers
				ts.cacheSource = ts.SourceAllText
			}
			ts.pendingDone = true
			ts.cancel = nil
		}
		ts.mu.Unlock()
		if notify != nil {
			notify()
		}
	}()
}

// StartMicro translates the currently selected Live Text span inline inside the
// floating quick-action pill.
func (ts *translateState) StartMicro(appRef *App, selectedText string, notify func()) {
	src := strings.TrimSpace(selectedText)
	if src == "" {
		return
	}
	ts.cancelMicroStream()
	ts.MicroActive = true
	ts.MicroSource = src
	ts.MicroResult = ""
	ts.MicroErr = ""

	cfg := translate.DefaultConfig()
	if appRef != nil {
		cfg = appRef.TranslateConfig()
	}
	target, flipped := cfg.SmartResolveTarget(src)
	ts.MicroTarget = target
	ts.MicroFlipped = flipped

	hasHook := false
	if appRef != nil {
		appRef.mu.Lock()
		hasHook = appRef.translateTextHook != nil
		appRef.mu.Unlock()
	}
	if !hasHook && !cfg.IsConfigured() {
		ts.MicroLoading = false
		ts.MicroErr = "请先在「设置 › 翻译」配置密钥，或切回免费 Google 翻译"
		return
	}

	ts.MicroLoading = true
	ctx, cancel := context.WithCancel(context.Background())
	ts.microMu.Lock()
	ts.microGen++
	gen := ts.microGen
	ts.microCancel = cancel
	ts.microPend = nil
	ts.microErrP = ""
	ts.microDoneP = false
	ts.microMu.Unlock()

	go func() {
		defer cancel()
		onUpd := func(partial string) {
			p := partial
			ts.microMu.Lock()
			if ts.microGen == gen {
				ts.microPend = &p
			}
			ts.microMu.Unlock()
			if notify != nil {
				notify()
			}
		}
		final, err := appRef.TranslateTextStream(ctx, src, target, onUpd)
		ts.microMu.Lock()
		if ts.microGen == gen {
			if err != nil && ctx.Err() == nil {
				ts.microErrP = err.Error()
			} else if ctx.Err() == nil {
				p := final
				ts.microPend = &p
			}
			ts.microDoneP = true
			ts.microCancel = nil
		}
		ts.microMu.Unlock()
		if notify != nil {
			notify()
		}
	}()
}

// StartInlineOllamaProbe tries detecting a running local Ollama daemon directly
// from the unconfigured Lens setup card and immediately runs translation on success.
func (ts *translateState) StartInlineOllamaProbe(appRef *App, notify func()) {
	ts.mu.Lock()
	if ts.probingOllama {
		ts.mu.Unlock()
		return
	}
	ts.probingOllama = true
	ts.ollamaProbeErr = ""
	ts.ollamaReady = false
	ts.mu.Unlock()
	if notify != nil {
		notify()
	}

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 1800*time.Millisecond)
		defer cancel()
		models, err := translate.DetectLocalOllama(ctx, "")
		if err == nil && len(models) > 0 && appRef != nil {
			cfg := appRef.TranslateConfig()
			cfg.Provider = translate.ProviderOllama
			cfg.BaseURL = translate.MetaForProvider(translate.ProviderOllama).DefaultBaseURL
			cfg.Model = models[0]
			cfg.APIKey = ""
			appRef.SetTranslateConfig(cfg)
		}
		ts.mu.Lock()
		ts.probingOllama = false
		if err != nil {
			ts.ollamaProbeErr = err.Error()
		} else {
			ts.ollamaReady = true
		}
		ts.mu.Unlock()
		if notify != nil {
			notify()
		}
	}()
}

// Drain applies pending SSE chunks and micro-translation updates on the UI thread.
// Reports autoStartNeeded=true when inline Ollama detection succeeded and the caller
// should immediately launch StartBlocks.
func (ts *translateState) Drain() (changed bool, autoStartNeeded bool) {
	ts.mu.Lock()
	upd := ts.pendingUpdate
	errMsg := ts.pendingErr
	done := ts.pendingDone
	ready := ts.ollamaReady
	ts.pendingUpdate = nil
	ts.pendingErr = ""
	ts.pendingDone = false
	ts.ollamaReady = false
	ts.mu.Unlock()

	if ready {
		ts.NotConfigured = false
		autoStartNeeded = true
		changed = true
	}

	if upd != nil {
		if len(upd.Blocks) > 0 {
			if len(ts.Translated) != len(upd.Blocks) {
				ts.Translated = make([]string, len(upd.Blocks))
			}
			copy(ts.Translated, upd.Blocks)
		}
		ts.RawFallback = upd.RawText
		ts.MatchedMarkers = upd.MatchedMarkers
		ts.Loading = false
		changed = true
	}
	if errMsg != "" {
		ts.ErrMsg = errMsg
		ts.Loading = false
		ts.Streaming = false
		changed = true
	}
	if done {
		ts.Loading = false
		ts.Streaming = false
		changed = true
	}

	ts.microMu.Lock()
	mUpd := ts.microPend
	mErr := ts.microErrP
	mDone := ts.microDoneP
	ts.microPend = nil
	ts.microErrP = ""
	ts.microDoneP = false
	ts.microMu.Unlock()

	if mUpd != nil {
		ts.MicroResult = *mUpd
		ts.MicroLoading = false
		changed = true
	}
	if mErr != "" {
		ts.MicroErr = mErr
		ts.MicroLoading = false
		changed = true
	}
	if mDone {
		ts.MicroLoading = false
		changed = true
	}
	return changed, autoStartNeeded
}

// BlockIndexAtPixel maps an image-pixel coordinate (px, py) on the screenshot to
// the matching clustered TextBlock index (-1 if none), tolerating ±6px OCR jitter.
func (ts *translateState) BlockIndexAtPixel(px, py float32) int {
	if !ts.Active || len(ts.Blocks) == 0 {
		return -1
	}
	const tol float32 = 6.0
	for bi, b := range ts.Blocks {
		rects := b.SegRects
		if len(rects) == 0 {
			rects = []image.Rectangle{b.Rect}
		}
		for _, rc := range rects {
			if px >= float32(rc.Min.X)-tol && px <= float32(rc.Max.X)+tol &&
				py >= float32(rc.Min.Y)-tol && py <= float32(rc.Max.Y)+tol {
				return bi
			}
		}
	}
	return -1
}

// ComputeTranslateLensLayout computes a strictly viewport-clamped, toolbar-avoiding
// geometry for the Magnetic Liquid Glass Translation Lens across small UI dialogs,
// wide strips, and 100% fullscreen webpage captures.
func ComputeTranslateLensLayout(
	sel ui.Rect,
	viewW, viewH float32,
	avoid []ui.Rect,
	dragOffX, dragOffY float32,
	collapsed bool,
) (rect ui.Rect, dockedInside bool) {
	const (
		margin float32 = 16
		gap    float32 = 12
	)
	if viewW <= margin*2+40 || viewH <= margin*2+40 {
		return ui.Rect{X: margin, Y: margin, W: max(40, viewW-margin*2), H: max(40, viewH-margin*2)}, true
	}

	if collapsed {
		const cw, ch float32 = 216, 36
		w := min(cw, viewW-margin*2)
		x := clamp32(min(sel.X+sel.W-w-12, viewW-w-margin), margin, max(margin, viewW-w-margin))
		y := clamp32(max(sel.Y+12, margin), margin, max(margin, viewH-ch-margin))
		x = clamp32(x+dragOffX, margin, max(margin, viewW-w-margin))
		y = clamp32(y+dragOffY, margin, max(margin, viewH-ch-margin))
		return ui.Rect{X: x, Y: y, W: w, H: ch}, true
	}

	lensW := clamp32(viewW*0.29, 316, 420)
	lensW = min(lensW, max(220, viewW-margin*2))

	// Find safe vertical envelope clear of top/bottom toolbars.
	topSafe := margin
	bottomSafe := viewH - margin
	for _, a := range avoid {
		if a.W <= 0 || a.H <= 0 {
			continue
		}
		if a.Y+a.H*0.5 >= viewH*0.5 {
			bottomSafe = min(bottomSafe, a.Y-gap)
		} else {
			topSafe = max(topSafe, a.Y+a.H+gap)
		}
	}
	safeSpanH := max(float32(160), bottomSafe-topSafe)
	maxH := min(float32(540), safeSpanH)
	prefH := clamp32(max(sel.H, 270), min(220, maxH), maxH)

	overlapsAvoid := func(r ui.Rect) bool {
		for _, a := range avoid {
			if a.W <= 0 || a.H <= 0 {
				continue
			}
			if r.X < a.X+a.W+4 && r.X+r.W+4 > a.X && r.Y < a.Y+a.H+4 && r.Y+r.H+4 > a.Y {
				return true
			}
		}
		return false
	}

	var base ui.Rect
	switch {
	case sel.X+sel.W+gap+lensW <= viewW-margin:
		// 1. Exterior Right (preferred reading flow: left original -> right translation)
		x := sel.X + sel.W + gap
		y := clamp32(sel.Y, margin, max(margin, viewH-prefH-margin))
		cand := ui.Rect{X: x, Y: y, W: lensW, H: prefH}
		if overlapsAvoid(cand) {
			y = clamp32(sel.Y, topSafe, max(topSafe, bottomSafe-prefH))
			cand = ui.Rect{X: x, Y: y, W: lensW, H: min(prefH, safeSpanH)}
		}
		base = cand
		dockedInside = false

	case sel.X-gap-lensW >= margin:
		// 2. Exterior Left
		x := sel.X - gap - lensW
		y := clamp32(sel.Y, margin, max(margin, viewH-prefH-margin))
		cand := ui.Rect{X: x, Y: y, W: lensW, H: prefH}
		if overlapsAvoid(cand) {
			y = clamp32(sel.Y, topSafe, max(topSafe, bottomSafe-prefH))
			cand = ui.Rect{X: x, Y: y, W: lensW, H: min(prefH, safeSpanH)}
		}
		base = cand
		dockedInside = false

	default:
		// 3. Wide short capture (subtitle strip / banner): try clean exterior band opposite toolbar
		wideW := clamp32(sel.W, min(320, viewW-margin*2), min(540, viewW-margin*2))
		wideX := clamp32(sel.X+(sel.W-wideW)*0.5, margin, max(margin, viewW-wideW-margin))
		placedWide := false
		if sel.H < viewH*0.48 {
			belowY := sel.Y + sel.H + gap
			for _, a := range avoid {
				if a.W > 0 && a.H > 0 && a.Y+a.H > sel.Y+sel.H && a.Y < viewH*0.65 {
					belowY = max(belowY, a.Y+a.H+gap)
				}
			}
			if belowH := bottomSafe - belowY; belowH >= 190 {
				cand := ui.Rect{X: wideX, Y: belowY, W: wideW, H: min(belowH, 320)}
				if !overlapsAvoid(cand) {
					base = cand
					dockedInside = false
					placedWide = true
				}
			}
			if !placedWide {
				aboveLimit := sel.Y - gap
				for _, a := range avoid {
					if a.W > 0 && a.H > 0 && a.Y < sel.Y && a.Y+a.H > viewH*0.35 {
						aboveLimit = min(aboveLimit, a.Y-gap)
					}
				}
				if aboveAvail := aboveLimit - topSafe; aboveAvail >= 190 {
					h := min(aboveAvail, 320)
					cand := ui.Rect{X: wideX, Y: aboveLimit - h, W: wideW, H: h}
					if !overlapsAvoid(cand) {
						base = cand
						dockedInside = false
						placedWide = true
					}
				}
			}
		}

		// 4. Large Webpage / Fullscreen Capture: dock elevated Liquid Glass drawer inside
		// the right edge of selection, leaving both the top dimension pill and bottom
		// toolbars completely unobstructed.
		if !placedWide {
			dockedInside = true
			x := clamp32(min(sel.X+sel.W-lensW-14, viewW-lensW-margin), margin, max(margin, viewW-lensW-margin))
			topY := max(topSafe, sel.Y+14)
			if sel.Y < 48 {
				// Leave breathing room below top-left dimension badge if wide selection hugs top edge.
				topY = max(topY, 50)
			}
			availH := max(float32(160), bottomSafe-topY)
			h := min(maxH, availH)
			y := clamp32(topY, margin, max(margin, bottomSafe-h))
			base = ui.Rect{X: x, Y: y, W: lensW, H: h}
		}
	}

	// Apply user header drag offset while keeping the entire lens strictly inside the viewport.
	base.X = clamp32(base.X+dragOffX, margin, max(margin, viewW-base.W-margin))
	base.Y = clamp32(base.Y+dragOffY, margin, max(margin, viewH-base.H-margin))
	return base, dockedInside
}

// translateLensCallbacks supplies host actions for the floating Magnetic Glass Lens.
type translateLensCallbacks struct {
	KeyPrefix      string
	OnCycleTarget  func()
	OnRetry        func()
	OnOpenSettings func()
	OnCopyAll      func()
	OnCopyBlock    func(text string)
	OnPin          func()
	OnClose        func()
	Invalidate     func()
}

// renderTranslateLens renders the non-destructive Magnetic Liquid Glass Translation Lens
// as a sibling overlay above the canvas (isolated from surface input!).
func renderTranslateLens(
	c *ui.Context,
	appRef *App,
	ts *translateState,
	selDip ui.Rect,
	viewW, viewH float32,
	avoid []ui.Rect,
	kind glasswork.Kind,
	cb translateLensCallbacks,
) {
	if !ts.ShowsFloatingLens() || viewW <= 0 || viewH <= 0 {
		return
	}

	rect, dockedInside := ComputeTranslateLensLayout(selDip, viewW, viewH, avoid, ts.DragOffX, ts.DragOffY, ts.Collapsed)
	ts.LastLensRect = rect
	inks := kind.Inks()
	surf := glasswork.Card(kind)

	// Hold Space ghosts the floating lens cleanly so large-webpage users can inspect
	// any pixel behind the sheet without dismissing or moving it.
	if ts.Peeking {
		ghost := ui.Box(c.Key(cb.KeyPrefix+"-lens-ghost")).
			Absolute().Left(rect.X).Top(rect.Y).Width(rect.W).Height(rect.H).
			Radius(18).Opacity(0.10).PassThrough().
			Material(surf)
		_ = ghost
		return
	}

	if ts.Collapsed {
		pill := ui.Row(c.Key(cb.KeyPrefix+"-lens-collapsed")).
			Absolute().Left(rect.X).Top(rect.Y).Width(rect.W).Height(rect.H).
			Padding(0, 8, 0, 12).Gap(7).Radius(18).
			Material(glasswork.Pill(kind)).
			AlignItems(ui.Center).
			Transition(glasswork.ToolbarAppearTransition(-4))
		pill.Clicked()
		pill.RightClicked()
		glasswork.WithTooltipGroup(c, pill, cb.KeyPrefix+"-lens-collapsed", func() {
			ui.Icon(c, icons.Translate.Active).Size(15, 15).TextColor(inks.Accent).Shrink(0)
			title := translate.DirectionBadge(ts.TargetLang, ts.Flipped)
			if ts.Loading || ts.Streaming {
				title = "正在翻译…"
			}
			ui.Text(c, title).FontSize(12).FontWeight(600).TextColor(inks.Primary).Grow(1).SingleLine()
			if glassMiniBtn(c, inks, icons.ChevronDown, "展开译镜", false, false) {
				ts.Collapsed = false
			}
			if glassMiniBtn(c, inks, icons.Close, "退出翻译 (Esc)", false, true) && cb.OnClose != nil {
				cb.OnClose()
			}
		})
		return
	}

	lens := ui.Column(c.Key(cb.KeyPrefix+"-lens")).
		Absolute().Left(rect.X).Top(rect.Y).Width(rect.W).Height(rect.H).
		Radius(18).Clip().
		Material(surf).
		Transition(glasswork.PanelTransition(10, 0))
	lens.Clicked()
	lens.RightClicked()

	cardBg := ui.RGBA(255, 255, 255, 0.055)
	cardHoverBg := ui.RGBA(255, 255, 255, 0.10)
	if kind == glasswork.KindLight {
		cardBg = ui.RGBA(18, 20, 26, 0.04)
		cardHoverBg = ui.RGBA(18, 20, 26, 0.075)
	}

	glasswork.WithTooltipGroup(c, lens, cb.KeyPrefix+"-lens", func() {
		// 1. Draggable Glass Header Bar (reposition freely on large webpages!)
		headerTip := "拖动标题空白处可挪动译镜位置（按住 Space 透明穿透看原图）"
		if !dockedInside {
			headerTip = "拖动标题空白处可自由移动译镜位置"
		}
		header := ui.Row(c.Key(cb.KeyPrefix+"-lens-hdr")).
			Height(42).Padding(0, 10, 0, 12).Gap(7).Shrink(0).
			AlignItems(ui.Center)
		header.Children(func() {
			ui.Box(c).Size(24, 24).Radius(8).Center().Shrink(0).
				Background(inks.AccentFill).Border(1, inks.AccentBorder).Children(func() {
				ui.Icon(c, icons.Translate.Active).Size(14, 14).TextColor(inks.Accent)
			})

			// Interactive target language direction chip (1-click cycles target language)
			dirLabel := translate.DirectionBadge(ts.TargetLang, ts.Flipped)
			if glassChipTip(c, inks, dirLabel, "点击切换目标语言", false) && cb.OnCycleTarget != nil {
				cb.OnCycleTarget()
			}

			// Dedicated drag grip spacer in the middle of header using MyGo's Dragged() primitive
			grip := ui.Box(c.Key(cb.KeyPrefix+"-lens-drag-grip")).
				Grow(1).Height(28).Cursor(ui.CursorMove)
			glasswork.AttachTooltip(c, grip, headerTip)
			dx, dy, dragging := grip.Dragged()
			if dragging {
				if !ts.dragging {
					ts.dragging = true
					ts.dragOrigX, ts.dragOrigY = ts.DragOffX, ts.DragOffY
					ts.dragAccX, ts.dragAccY = 0, 0
				}
				if dx != 0 || dy != 0 {
					ts.dragAccX += dx
					ts.dragAccY += dy
					ts.DragOffX = ts.dragOrigX + ts.dragAccX
					ts.DragOffY = ts.dragOrigY + ts.dragAccY
				}
			} else if ts.dragging {
				ts.dragging = false
			}

			// Source comparison micro-toggle
			if len(ts.Blocks) > 0 && !ts.NotConfigured {
				srcTip := "显示原文对照"
				if ts.ShowSource {
					srcTip = "隐藏原文对照"
				}
				if glassChipTip(c, inks, "对照", srcTip, ts.ShowSource) {
					ts.ShowSource = !ts.ShowSource
				}
			}

			if cb.OnPin != nil && ts.HasTranslatedText() {
				if glassMiniBtn(c, inks, icons.Pin, "贴出译文卡 ("+FormatHotkeyDisplay(appRef.LocalShortcut(LocalActionPin))+")", false, false) {
					cb.OnPin()
					return
				}
			}

			if dockedInside {
				if glassMiniBtn(c, inks, icons.Collapse, "收起译镜", false, false) {
					ts.Collapsed = true
				}
			}

			if glassMiniBtn(c, inks, icons.Close, "退出翻译 (Esc)", false, true) && cb.OnClose != nil {
				cb.OnClose()
				return
			}
		})

		ui.Box(c).Height(1).Background(inks.Hairline).Shrink(0)

		// 2. Scrollable Body (Not Configured / Loading / Error / Streaming Per-Block Cards)
		bodyH := max(float32(90), rect.H-42-1-1-42)
		ui.Scroll(c.Key(cb.KeyPrefix+"-lens-scroll")).Height(bodyH).Padding(10, 10, 10, 10).Gap(7).Children(func() {
			switch {
			case ts.NotConfigured:
				renderTranslateUnconfiguredBody(c, appRef, ts, inks, cardBg, cb)

			case ts.ErrMsg != "" && !ts.HasTranslatedText():
				ui.Column(c.Key(cb.KeyPrefix+"-lens-err")).
					Padding(14).Gap(10).Radius(12).
					Background(inks.DangerFill).Border(1, inks.Danger.Alpha(0.32)).Children(func() {
					ui.Text(c, ts.ErrMsg).FontSize(12.5).FontWeight(600).TextColor(inks.Danger).Wrap()
					ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
						if cb.OnRetry != nil && glassChipTip(c, inks, "重试", "重新发起翻译", false) {
							cb.OnRetry()
						}
						if cb.OnOpenSettings != nil && glassChipTip(c, inks, "检查设置", "打开设置 › 翻译", true) {
							cb.OnOpenSettings()
						}
					})
				})
				if ts.SourceAllText != "" {
					ui.Column(c).Padding(10, 12, 10, 12).Gap(4).Radius(12).
						Background(cardBg).Border(1, inks.Hairline).Children(func() {
						ui.Text(c, "已识别的本地原文").FontSize(11).FontWeight(700).TextColor(inks.Secondary).SingleLine()
						ui.Text(c, ts.SourceAllText).FontSize(12).TextColor(inks.Primary).Wrap()
					})
				}

			case ts.Loading && !ts.HasTranslatedText():
				// Calm skeleton blocks matching the exact clustered OCR count (zero layout jump!)
				skelCount := min(max(1, len(ts.Blocks)), 6)
				for i := range skelCount {
					w1 := float32(0.86)
					w2 := float32(0.58)
					if i%2 == 1 {
						w1, w2 = 0.74, 0.46
					}
					ui.Column(c.Key(fmt.Sprintf("%s-skel-%d", cb.KeyPrefix, i))).
						Padding(10, 12, 10, 12).Gap(7).Radius(12).
						Background(cardBg).Border(1, inks.Hairline).Children(func() {
						ui.Box(c).Height(11).Width(max(80, (rect.W-52)*w1)).Radius(5.5).Background(inks.Active)
						ui.Box(c).Height(10).Width(max(60, (rect.W-52)*w2)).Radius(5).Background(inks.Hover)
					})
				}

			case !ts.MatchedMarkers && strings.TrimSpace(ts.RawFallback) != "":
				// Graceful fallback when a smaller local model omits [[N]] block markers
				ui.Column(c.Key(cb.KeyPrefix+"-fallback-doc")).
					Padding(11, 12, 11, 12).Gap(6).Radius(12).
					Background(cardBg).Border(1, inks.Hairline).Children(func() {
					ui.Text(c, strings.TrimSpace(ts.RawFallback)).
						FontSize(13).FontWeight(500).TextColor(inks.Primary).Wrap()
				})

			default:
				showIndex := len(ts.Blocks) > 3
				lensHoverIdx := -1
				for i, blk := range ts.Blocks {
					txText := ""
					if i < len(ts.Translated) {
						txText = strings.TrimSpace(ts.Translated[i])
					}
					blkCard := ui.Column(c.Key(fmt.Sprintf("%s-blk-%d", cb.KeyPrefix, i))).
						Padding(10, 11, 10, 11).Gap(5).Radius(12).
						Role(ui.RoleButton).Label(fmt.Sprintf("译文段落 %d", i+1)).
						Cursor(ui.CursorPointer)
					if ts.JumpToBlock == i {
						blkCard.ScrollIntoView()
						ts.JumpToBlock = -1
					}

					cardHovered := blkCard.Hovered()
					if cardHovered {
						lensHoverIdx = i
					}
					isHovered := ts.HoveredBlock == i || cardHovered

					if isHovered {
						blkCard.Background(inks.AccentFill).Border(1, inks.AccentBorder)
					} else {
						blkCard.Background(cardBg).Border(1, inks.Hairline)
					}
					blkCard.Transition(ui.ElementTransition{Colors: true, Animation: &glasswork.AnimColorFade})

					copySubClicked := false
					blkCard.Children(func() {
						if showIndex || cardHovered {
							ui.Row(c).AlignItems(ui.Center).Gap(6).Children(func() {
								if showIndex {
									ui.Box(c).Padding(1, 6, 1, 6).Radius(7).
										Background(inks.Hover).Children(func() {
										ui.Textf(c, "%d", i+1).FontSize(10.5).FontWeight(700).TextColor(inks.Secondary).SingleLine()
									})
								}
								ui.Box(c).Grow(1)
								if txText != "" && cardHovered && cb.OnCopyBlock != nil {
									if glassMiniBtn(c, inks, icons.Copy, "复制此段译文", false, false) {
										copySubClicked = true
										cb.OnCopyBlock(txText)
									}
								}
							})
						}

						if txText != "" {
							ui.Text(c, txText).FontSize(13).FontWeight(500).TextColor(inks.Primary).Wrap()
						} else if ts.Streaming {
							ui.Box(c).Height(11).Width(max(72, (rect.W-60)*0.72)).Radius(5.5).Background(inks.Active)
						}

						if ts.ShowSource && strings.TrimSpace(blk.Text) != "" {
							ui.Box(c).Height(1).Margin(2, 0, 2, 0).Background(inks.Hairline)
							ui.Text(c, blk.Text).FontSize(11.5).FontWeight(400).TextColor(inks.Secondary).Wrap()
						}
					})
					if blkCard.Clicked() && !copySubClicked && txText != "" && cb.OnCopyBlock != nil {
						cb.OnCopyBlock(txText)
					}
				}
				if lensHoverIdx >= 0 {
					ts.HoveredBlock = lensHoverIdx
					ts.lensHoverActive = true
				} else if ts.lensHoverActive {
					ts.HoveredBlock = -1
					ts.lensHoverActive = false
				}
				if ts.ErrMsg != "" {
					ui.Row(c).Padding(8, 10, 8, 10).Radius(10).Background(inks.DangerFill).Children(func() {
						ui.Text(c, ts.ErrMsg).FontSize(11.5).FontWeight(600).TextColor(inks.Danger).Wrap()
					})
				}
			}
		})

		ui.Box(c).Height(1).Background(inks.Hairline).Shrink(0)

		// 3. Compact Action Footer
		ui.Row(c.Key(cb.KeyPrefix+"-lens-ftr")).
			Height(42).Padding(0, 10, 0, 12).Gap(8).Shrink(0).
			AlignItems(ui.Center).Children(func() {
			statusText := ""
			switch {
			case ts.NotConfigured:
				statusText = "需先配置模型"
			case ts.Loading || ts.Streaming:
				statusText = fmt.Sprintf("流式翻译中 · %d 段", max(1, len(ts.Blocks)))
			case ts.HasTranslatedText():
				statusText = fmt.Sprintf("%d 段 · %d 字", max(1, len(ts.Blocks)), len([]rune(ts.FullTranslatedText())))
			case ts.ErrMsg != "":
				statusText = "翻译中断"
			}
			ui.Text(c, statusText).FontSize(11.5).FontWeight(600).TextColor(inks.Secondary).SingleLine().Grow(1).
				ContentTransition(glasswork.ContentNumeric)

			if ts.HasTranslatedText() && cb.OnCopyAll != nil {
				if glassCTABtn(c, cb.KeyPrefix+"-lens-copy-all", "复制译文", "复制全部译文", primaryShortcutTip("复制全部译文", "C"), icons.Copy.Idle, 28, 13.5, 11.5, 11, 9, 5, 0, inks, true) {
					cb.OnCopyAll()
				}
			}
		})
	})

	_ = cardHoverBg
}

func renderTranslateUnconfiguredBody(
	c *ui.Context,
	appRef *App,
	ts *translateState,
	inks glasswork.InkColors,
	cardBg ui.Color,
	cb translateLensCallbacks,
) {
	ts.mu.Lock()
	probing := ts.probingOllama
	probeErr := ts.ollamaProbeErr
	ts.mu.Unlock()

	ui.Column(c.Key(cb.KeyPrefix+"-setup-card")).
		Padding(14).Gap(10).Radius(13).
		Background(cardBg).Border(1, inks.Hairline).Children(func() {
		ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Icon(c, icons.Translate.Active).Size(18, 18).TextColor(inks.Accent).Shrink(0)
			ui.Text(c, "当前翻译服务尚未配置").FontSize(13.5).FontWeight(700).TextColor(inks.Primary).SingleLine()
		})
		ui.Text(c, "可一键改用免费 Google 翻译（免密钥），或前往设置填写模型 API Key / 探测本机 Ollama。").
			FontSize(12).TextColor(inks.Secondary).Wrap()

		if probeErr != "" {
			ui.Text(c, probeErr).FontSize(11.5).FontWeight(600).TextColor(inks.Danger).Wrap()
		}

		ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
			if glassCTABtn(c, cb.KeyPrefix+"-use-google-free", "改用免费 Google 翻译", "改用免费 Google 翻译", "切换为免费免密钥的 Google 翻译并立即翻译", icons.Translate.Active, 26, 13, 11.5, 11, 9, 4, 0, inks, true) {
				if appRef != nil {
					appRef.SetTranslateProvider(translate.ProviderGoogleFree)
				}
				ts.NotConfigured = false
				if cb.OnRetry != nil {
					cb.OnRetry()
				}
			}
		})

		ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
			ollamaLabel := "探测本机 Ollama"
			if probing {
				ollamaLabel = "探测中…"
			}
			if glassChipTip(c, inks, ollamaLabel, "自动探测本机运行中的 Ollama 离线模型", false) && !probing {
				ts.StartInlineOllamaProbe(appRef, cb.Invalidate)
			}
			if cb.OnOpenSettings != nil && glassChipTip(c, inks, "前往设置", "打开设置 › 翻译", false) {
				cb.OnOpenSettings()
			}
		})
	})

	if ts.SourceAllText != "" {
		ui.Column(c).Padding(10, 12, 10, 12).Gap(4).Radius(12).
			Background(cardBg).Border(1, inks.Hairline).Children(func() {
			ui.Text(c, "本地 OCR 原文（可直接切回「原文」复制）").FontSize(11).FontWeight(700).TextColor(inks.Secondary).SingleLine()
			ui.Text(c, ts.SourceAllText).FontSize(12).TextColor(inks.Primary).Wrap()
		})
	}
}
