package app

import (
	"context"
	"errors"
	"fmt"
	"image"
	"math"
	"slices"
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
	Thinking        bool // True while a reasoning model is thinking prior to output tokens
	StartedAt       time.Time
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
	CopiedBlock      int // >= 0 briefly highlights checkmark confirmation on a copied Lens card
	CopiedBlockAt    time.Time
	LastLensRect     ui.Rect

	// Per-block arrival timestamps for smooth InPlace optical reveal transitions
	blockRevealAt []time.Time

	// Inline micro-selection translation inside Live Text floating quick pill
	MicroActive    bool
	MicroLoading   bool
	MicroThinking  bool
	MicroStartedAt time.Time
	MicroSource    string
	MicroResult    string
	MicroErr       string
	MicroTarget    translate.TargetLang
	MicroFlipped   bool

	// Async SSE worker coordination
	mu            sync.Mutex
	gen           int
	cancel        context.CancelFunc
	pendingUpdate *translate.StreamUpdate
	pendingErr    string
	pendingDone   bool

	microMu       sync.Mutex
	microGen      int
	microCancel   context.CancelFunc
	microPend     *string
	microThinking *bool
	microErrP     string
	microDoneP    bool

	// Per-(region, source, target, mode, endpoint) translation cache so toggling
	// [原文 | 译文], [原位 | 译镜], or cycling languages back is instant (0ms).
	caches map[translateCacheKey]translateCacheEntry
}

type translateCacheKey struct {
	region   image.Rectangle
	source   string
	target   translate.TargetLang
	inPlace  bool
	provider translate.Provider
	baseURL  string
	model    string
}

type translateCacheEntry struct {
	blocks     []ocr.TextBlock
	translated []string
	raw        string
	matched    bool
	flipped    bool
}

func (ts *translateState) initDefaults() {
	if !ts.Active && !ts.MicroActive && ts.HoveredBlock == 0 && len(ts.Blocks) == 0 {
		ts.HoveredBlock = -1
		ts.JumpToBlock = -1
		ts.PendingCopyBlock = -1
		ts.CopiedBlock = -1
	}
}

func (ts *translateState) stampStaggeredBlockReveals(count int) {
	if count <= 0 {
		ts.blockRevealAt = nil
		return
	}
	now := time.Now()
	ts.blockRevealAt = make([]time.Time, count)
	for i := range count {
		ts.blockRevealAt[i] = now.Add(time.Duration(min(i, 6)) * 16 * time.Millisecond)
	}
}

// ShowsFloatingLens reports whether the side Magnetic Liquid Glass Lens should be mounted.
// In WeChat-style InPlace mode, the Lens stays hidden unless an error/setup card needs
// display or a model omitted [[N]] markers (falling back to a readable Lens document).
func (ts *translateState) ShowsFloatingLens() bool {
	if !ts.Active {
		return false
	}
	if !ts.InPlace {
		return true
	}
	return ts.NotConfigured ||
		(ts.ErrMsg != "" && !ts.HasTranslatedText()) ||
		(!ts.MatchedMarkers && ts.HasTranslatedText())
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
	ts.microThinking = nil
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
	ts.Thinking = false
	ts.StartedAt = time.Time{}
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
	ts.CopiedBlock = -1
	ts.CopiedBlockAt = time.Time{}
	ts.blockRevealAt = nil
	ts.LastLensRect = ui.Rect{}
	ts.ResetMicro()

	ts.mu.Lock()
	ts.caches = nil
	ts.mu.Unlock()
}

// Exit leaves translation mode while retaining cached translations for instant re-entry.
func (ts *translateState) Exit() {
	ts.CancelStreams()
	ts.Active = false
	ts.PendingAfterOCR = false
	ts.Loading = false
	ts.Streaming = false
	ts.Thinking = false
	ts.StartedAt = time.Time{}
	ts.Peeking = false
	ts.dragging = false
	ts.HoveredBlock = -1
	ts.JumpToBlock = -1
	ts.PendingCopyBlock = -1
	ts.CopiedBlock = -1
	ts.CopiedBlockAt = time.Time{}
	ts.blockRevealAt = nil
	ts.ResetMicro()
}

// ResetMicro closes the inline Live Text micro-translation bubble and cancels its stream.
func (ts *translateState) ResetMicro() {
	ts.cancelMicroStream()
	ts.MicroActive = false
	ts.MicroLoading = false
	ts.MicroThinking = false
	ts.MicroStartedAt = time.Time{}
	ts.MicroSource = ""
	ts.MicroResult = ""
	ts.MicroErr = ""
	ts.MicroTarget = ""
	ts.MicroFlipped = false
}

// CompletedBlockCount returns how many clustered blocks have received non-empty translations.
func (ts *translateState) CompletedBlockCount() int {
	if !ts.MatchedMarkers || len(ts.Translated) == 0 {
		return 0
	}
	n := 0
	limit := min(len(ts.Translated), len(ts.Blocks))
	for i := range limit {
		if strings.TrimSpace(ts.Translated[i]) != "" {
			n++
		}
	}
	return n
}

// ProgressFraction returns a determinate [0, 1] streaming progress fraction once
// multi-block markers start arriving, or 0 when in the indeterminate waiting/thinking phase.
func (ts *translateState) ProgressFraction() float32 {
	if len(ts.Blocks) <= 1 || !ts.MatchedMarkers {
		return 0
	}
	done := ts.CompletedBlockCount()
	if done <= 0 {
		return 0
	}
	return clamp32(float32(done)/float32(len(ts.Blocks)), 0, 1)
}

// LoadingStatusLabel formats a calm, phase-aware status string with elapsed seconds
// (hidden below 2s to avoid jitter on fast Google Translate, reassuring on slow LLMs).
func (ts *translateState) LoadingStatusLabel(now time.Time, compact bool) string {
	secs := 0
	if !ts.StartedAt.IsZero() && now.After(ts.StartedAt) {
		secs = int(now.Sub(ts.StartedAt).Seconds())
	}
	secSuffix := ""
	if secs >= 2 {
		secSuffix = fmt.Sprintf(" · %ds", secs)
	}

	if ts.HasTranslatedText() {
		if len(ts.Blocks) > 1 && ts.MatchedMarkers {
			done := ts.CompletedBlockCount()
			if compact {
				return fmt.Sprintf("译出 %d/%d%s", done, len(ts.Blocks), secSuffix)
			}
			return fmt.Sprintf("已译出 %d / %d 段%s", done, len(ts.Blocks), secSuffix)
		}
		runes := len([]rune(ts.FullTranslatedText()))
		if compact {
			return fmt.Sprintf("译出 %d 字%s", runes, secSuffix)
		}
		return fmt.Sprintf("已译出 %d 字%s", runes, secSuffix)
	}

	if ts.Thinking {
		if secSuffix == "" {
			return "思考中…"
		}
		return "思考中" + secSuffix
	}

	if secs >= 3 {
		return "等待响应" + secSuffix
	}
	if compact {
		return "翻译中…"
	}
	return "正在翻译…"
}

// MicroStatusLabel formats a compact waiting/thinking label for inline micro-translation.
func (ts *translateState) MicroStatusLabel(now time.Time) string {
	secs := 0
	if !ts.MicroStartedAt.IsZero() && now.After(ts.MicroStartedAt) {
		secs = int(now.Sub(ts.MicroStartedAt).Seconds())
	}
	secSuffix := ""
	if secs >= 2 {
		secSuffix = fmt.Sprintf(" · %ds", secs)
	}
	if ts.MicroThinking {
		if secSuffix == "" {
			return "思考中…"
		}
		return "思考中" + secSuffix
	}
	if secs >= 3 {
		return "等待响应" + secSuffix
	}
	return "翻译中…"
}

// StopStreaming cancels the active network request while preserving any partial
// translated blocks that have already arrived so the user can still read or copy them.
func (ts *translateState) StopStreaming() {
	if !ts.Loading && !ts.Streaming {
		return
	}
	ts.CancelStreams()
	ts.Loading = false
	ts.Streaming = false
	ts.Thinking = false
	if !ts.HasTranslatedText() {
		ts.ErrMsg = "已停止翻译"
	}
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

// buildTranslateBlocks clusters OCR lines for the requested display mode and strips
// residual UI-icon artifacts so StartBlocks and SetTranslateDisplayMode share identical blocks.
func buildTranslateBlocks(lines []liveTextLine, fallbackText string, region image.Rectangle, inPlace, freeWeb bool) []ocr.TextBlock {
	ocrLines := make([]ocr.TextLine, 0, len(lines))
	for _, ln := range lines {
		if len(ln.Runes) == 0 || len(ln.RuneBoxes) == 0 {
			continue
		}
		boxes := ln.RuneBoxes
		y0, y1 := ln.Bounds.Min.Y, ln.Bounds.Max.Y
		// Project each RuneBox onto its column segment's independently ink-tightened Y
		// bounds (VisualRects) so cross-column lines keep crisp per-column heights and
		// realistic column gutter thresholds without mutating Live Text RuneBoxes.
		if len(ln.VisualRects) > 0 {
			refined := make([]ocr.RuneBox, len(boxes))
			copy(refined, boxes)
			segY0, segY1 := ln.VisualRects[0].Min.Y, ln.VisualRects[0].Max.Y
			for _, vr := range ln.VisualRects[1:] {
				segY0 = min(segY0, vr.Min.Y)
				segY1 = max(segY1, vr.Max.Y)
			}
			for i := range refined {
				midX := int(math.Round((refined[i].X0 + refined[i].X1) * 0.5))
				for _, vr := range ln.VisualRects {
					if midX >= vr.Min.X-2 && midX <= vr.Max.X+2 && !vr.Empty() {
						refined[i].Y0 = vr.Min.Y
						refined[i].Y1 = vr.Max.Y
						break
					}
				}
			}
			boxes = refined
			if segY1 > segY0 {
				y0, y1 = segY0, segY1
			}
		}
		ocrLines = append(ocrLines, ocr.TextLine{
			Text:  ln.Text,
			Runes: ln.Runes,
			Boxes: boxes,
			Y0:    y0,
			Y1:    y1,
		})
	}
	var blocks []ocr.TextBlock
	if inPlace {
		blocks = ocr.GroupLinesForInPlace(ocrLines)
	} else {
		maxBlocks := ocr.MaxTranslateBlocks
		if freeWeb {
			maxBlocks = 40
		}
		blocks = ocr.GroupLinesIntoBlocksLimit(ocrLines, maxBlocks)
	}
	if len(blocks) == 0 && strings.TrimSpace(fallbackText) != "" {
		blocks = []ocr.TextBlock{{ID: 1, Text: strings.TrimSpace(fallbackText), Rect: region}}
	}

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
	return cleanedBlocks
}

func joinTranslateSources(blocks []ocr.TextBlock) ([]string, string) {
	sources := make([]string, len(blocks))
	var allSrc strings.Builder
	for i, b := range blocks {
		sources[i] = b.Text
		if i > 0 {
			allSrc.WriteString("\n\n")
		}
		allSrc.WriteString(b.Text)
	}
	return sources, allSrc.String()
}

func makeTranslateCacheKey(region image.Rectangle, source string, target translate.TargetLang, inPlace bool, cfg translate.Config) translateCacheKey {
	r := cfg.Resolved()
	return translateCacheKey{
		region:   region,
		source:   source,
		target:   target,
		inPlace:  inPlace,
		provider: r.Provider,
		baseURL:  r.BaseURL,
		model:    r.Model,
	}
}

func (ent translateCacheEntry) hasContent() bool {
	if strings.TrimSpace(ent.raw) != "" {
		return true
	}
	for _, s := range ent.translated {
		if strings.TrimSpace(s) != "" {
			return true
		}
	}
	return false
}

func (ts *translateState) lookupCache(key translateCacheKey) (translateCacheEntry, bool) {
	ts.mu.Lock()
	defer ts.mu.Unlock()
	if len(ts.caches) == 0 {
		return translateCacheEntry{}, false
	}
	ent, ok := ts.caches[key]
	if !ok || !ent.hasContent() {
		return translateCacheEntry{}, false
	}
	return ent, true
}

// consolidateTranslatedBlocksForLens locally merges dense fine-grained InPlace blocks
// (e.g. 50-100 webpage rows/nav items) down to maxCards scannable Lens cards in 0ms
// without re-calling the translator, preserving all constituent SegRects for hover spotlighting.
func consolidateTranslatedBlocksForLens(blocks []ocr.TextBlock, translated []string, maxCards int) ([]ocr.TextBlock, []string) {
	if len(blocks) <= maxCards || maxCards < 1 || len(translated) < len(blocks) {
		return append([]ocr.TextBlock(nil), blocks...), append([]string(nil), translated...)
	}
	bOut := make([]ocr.TextBlock, len(blocks))
	copy(bOut, blocks)
	tOut := make([]string, len(blocks))
	copy(tOut, translated[:len(blocks)])

	for len(bOut) > maxCards {
		bestIdx := -1
		bestCost := math.MaxFloat64
		for i := 0; i < len(bOut)-1; i++ {
			a, b := bOut[i], bOut[i+1]
			ovX := min(a.Rect.Max.X, b.Rect.Max.X) - max(a.Rect.Min.X, b.Rect.Min.X)
			ovY := min(a.Rect.Max.Y, b.Rect.Max.Y) - max(a.Rect.Min.Y, b.Rect.Min.Y)
			minW := max(1, min(a.Rect.Dx(), b.Rect.Dx()))
			minH := max(1, min(a.Rect.Dy(), b.Rect.Dy()))

			sameRow := float64(ovY)/float64(minH) >= 0.45 && b.Rect.Min.X >= a.Rect.Max.X-8
			gapY := float64(b.Rect.Min.Y - a.Rect.Max.Y)
			var cost float64
			if sameRow {
				// Prefer grouping tiny horizontal nav tabs/badges ("HTML", "CSS", "JS") cleanly on one card.
				gapX := float64(max(0, b.Rect.Min.X-a.Rect.Max.X))
				cost = gapX*0.8 + float64(len(a.Text)+len(b.Text))*0.25
			} else {
				if gapY < 0 {
					gapY = math.Abs(gapY) + 120
				}
				colPenalty := 0.0
				if float64(ovX)/float64(minW) < 0.2 {
					colPenalty = 500.0
				}
				cost = gapY + colPenalty + float64(len(a.Text)+len(b.Text))*0.15
			}
			if cost < bestCost {
				bestCost = cost
				bestIdx = i
			}
		}
		if bestIdx < 0 {
			break
		}
		a, b := bOut[bestIdx], bOut[bestIdx+1]
		ovY := min(a.Rect.Max.Y, b.Rect.Max.Y) - max(a.Rect.Min.Y, b.Rect.Min.Y)
		minH := max(1, min(a.Rect.Dy(), b.Rect.Dy()))
		sep := "\n"
		if float64(ovY)/float64(minH) >= 0.45 && b.Rect.Min.X >= a.Rect.Max.X-8 {
			sep = " · "
		}

		mergedLines := append(slices.Clone(a.LineIndices), b.LineIndices...)
		slices.Sort(mergedLines)
		mergedLines = slices.Compact(mergedLines)
		segsA := a.SegRects
		if len(segsA) == 0 {
			segsA = []image.Rectangle{a.Rect}
		}
		segsB := b.SegRects
		if len(segsB) == 0 {
			segsB = []image.Rectangle{b.Rect}
		}
		bOut[bestIdx] = ocr.TextBlock{
			Text:        a.Text + sep + b.Text,
			Rect:        a.Rect.Union(b.Rect),
			SegRects:    append(slices.Clone(segsA), segsB...),
			LineIndices: mergedLines,
			MedianLineH: min(max(1, a.MedianLineH), max(1, b.MedianLineH)),
		}
		ta, tb := strings.TrimSpace(tOut[bestIdx]), strings.TrimSpace(tOut[bestIdx+1])
		switch {
		case ta == "":
			tOut[bestIdx] = tb
		case tb == "":
			tOut[bestIdx] = ta
		default:
			tOut[bestIdx] = ta + sep + tb
		}
		bOut = append(bOut[:bestIdx+1], bOut[bestIdx+2:]...)
		tOut = append(tOut[:bestIdx+1], tOut[bestIdx+2:]...)
	}
	for i := range bOut {
		bOut[i].ID = i + 1
	}
	return bOut, tOut
}

func (ts *translateState) applyCacheEntry(ent translateCacheEntry, srcImg *image.RGBA, coordOffset image.Point, fallbackDark bool) {
	ts.Blocks = append([]ocr.TextBlock(nil), ent.blocks...)
	ts.InPlaceStyles = sampleInPlaceBlockStyles(srcImg, coordOffset, ts.Blocks, fallbackDark)
	ts.Translated = append([]string(nil), ent.translated...)
	ts.RawFallback = ent.raw
	ts.MatchedMarkers = ent.matched
	ts.Flipped = ent.flipped
	ts.Loading = false
	ts.Streaming = false
	ts.Thinking = false
	ts.StartedAt = time.Time{}
	ts.CopiedBlock = -1
	ts.CopiedBlockAt = time.Time{}
	ts.stampStaggeredBlockReveals(len(ts.Blocks))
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
	ts.CopiedBlock = -1
	ts.CopiedBlockAt = time.Time{}
	ts.blockRevealAt = nil
	ts.ErrMsg = ""
	ts.NotConfigured = false
	ts.ResetMicro()

	cfg := translate.DefaultConfig()
	if appRef != nil {
		cfg = appRef.TranslateConfig()
	}
	ts.InPlace = cfg.DisplayMode == translate.DisplayModeInPlace

	blocks := buildTranslateBlocks(lines, fallbackText, region, ts.InPlace, cfg.IsFreeWeb())
	ts.Blocks = blocks
	ts.InPlaceStyles = sampleInPlaceBlockStyles(srcImg, coordOffset, blocks, fallbackDark)

	if len(blocks) == 0 {
		ts.Loading = false
		ts.Streaming = false
		ts.ErrMsg = "未识别到可翻译的文字"
		return
	}

	sources, allSourceText := joinTranslateSources(blocks)
	ts.SourceAllText = allSourceText

	target, flipped := cfg.SmartResolveTarget(ts.SourceAllText)
	if ts.OverrideLang != "" {
		target = translate.NormalizeTargetLang(string(ts.OverrideLang))
		flipped = false
	}
	ts.TargetLang = target
	ts.Flipped = flipped

	cacheKey := makeTranslateCacheKey(region, ts.SourceAllText, target, ts.InPlace, cfg)

	// Serve instantaneously from cache if selection, source text, mode, target, and model match.
	// When entering Lens mode (!ts.InPlace), also reuse an existing InPlace cache for the same
	// region/target so switching 原位 -> 原文 -> 译文(译镜) never triggers a redundant LLM call.
	if !force {
		if ent, ok := ts.lookupCache(cacheKey); ok && len(ent.blocks) == len(blocks) {
			ts.applyCacheEntry(ent, srcImg, coordOffset, fallbackDark)
			return
		}
		if !ts.InPlace {
			inPlaceBlocks := buildTranslateBlocks(lines, fallbackText, region, true, cfg.IsFreeWeb())
			_, inPlaceSrc := joinTranslateSources(inPlaceBlocks)
			altKey := makeTranslateCacheKey(region, inPlaceSrc, target, true, cfg)
			if ent, ok := ts.lookupCache(altKey); ok && len(ent.blocks) == len(inPlaceBlocks) {
				if ent.matched && len(ent.blocks) > ocr.MaxTranslateBlocks {
					cBlocks, cTx := consolidateTranslatedBlocksForLens(ent.blocks, ent.translated, ocr.MaxTranslateBlocks)
					ent.blocks = cBlocks
					ent.translated = cTx
				}
				_, ts.SourceAllText = joinTranslateSources(ent.blocks)
				ts.applyCacheEntry(ent, srcImg, coordOffset, fallbackDark)
				return
			}
		}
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
	ts.Thinking = false
	ts.StartedAt = time.Now()
	ts.Translated = make([]string, len(blocks))
	ts.blockRevealAt = make([]time.Time, len(blocks))
	ts.RawFallback = ""
	ts.MatchedMarkers = false

	const blocksTimeout = 120 * time.Second
	ctx, cancel := context.WithTimeout(context.Background(), blocksTimeout)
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
			switch {
			case errors.Is(ctx.Err(), context.DeadlineExceeded):
				ts.pendingErr = "翻译超时，请检查网络或服务响应速度"
			case ctx.Err() != nil:
				// User canceled; leave silent.
			case err != nil:
				ts.pendingErr = err.Error()
			case strings.TrimSpace(final.EffectiveFullText()) == "":
				ts.pendingErr = "接口返回为空，请检查模型名称或稍后重试"
			default:
				cp := final
				cp.Blocks = append([]string(nil), final.Blocks...)
				cp.Done = true
				ts.pendingUpdate = &cp
				if ts.caches == nil {
					ts.caches = make(map[translateCacheKey]translateCacheEntry, 4)
				}
				ts.caches[cacheKey] = translateCacheEntry{
					blocks:     blocksCopy,
					translated: append([]string(nil), cp.Blocks...),
					raw:        cp.RawText,
					matched:    cp.MatchedMarkers,
					flipped:    flipped,
				}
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
		ts.MicroErr = "请先在「设置 › 翻译」配置服务，或切换为 Google 翻译"
		return
	}

	ts.MicroLoading = true
	ts.MicroThinking = false
	ts.MicroStartedAt = time.Now()
	const microTimeout = 45 * time.Second
	ctx, cancel := context.WithTimeout(context.Background(), microTimeout)
	ts.microMu.Lock()
	ts.microGen++
	gen := ts.microGen
	ts.microCancel = cancel
	ts.microPend = nil
	ts.microThinking = nil
	ts.microErrP = ""
	ts.microDoneP = false
	ts.microMu.Unlock()

	go func() {
		defer cancel()
		onThinking := func(thinking bool) {
			th := thinking
			ts.microMu.Lock()
			if ts.microGen == gen {
				ts.microThinking = &th
			}
			ts.microMu.Unlock()
			if notify != nil {
				notify()
			}
		}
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
		final, err := appRef.TranslateTextStreamWithStatus(ctx, src, target, onThinking, onUpd)
		ts.microMu.Lock()
		if ts.microGen == gen {
			switch {
			case errors.Is(ctx.Err(), context.DeadlineExceeded):
				ts.microErrP = "翻译超时，请检查网络或服务响应速度"
			case ctx.Err() != nil:
				// User canceled.
			case err != nil:
				ts.microErrP = err.Error()
			case strings.TrimSpace(final) == "":
				ts.microErrP = "接口返回为空，请检查模型名称或稍后重试"
			default:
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

// Drain applies pending SSE chunks and micro-translation updates on the UI thread.
func (ts *translateState) Drain() (changed bool, autoStartNeeded bool) {
	ts.mu.Lock()
	upd := ts.pendingUpdate
	errMsg := ts.pendingErr
	done := ts.pendingDone
	ts.pendingUpdate = nil
	ts.pendingErr = ""
	ts.pendingDone = false
	ts.mu.Unlock()

	if upd != nil {
		now := time.Now()
		if len(upd.Blocks) > 0 {
			if len(ts.Translated) != len(upd.Blocks) {
				ts.Translated = make([]string, len(upd.Blocks))
			}
			if len(ts.blockRevealAt) != len(upd.Blocks) {
				ts.blockRevealAt = make([]time.Time, len(upd.Blocks))
			}
			newlyRevealed := 0
			for i, nextTxt := range upd.Blocks {
				wasEmpty := strings.TrimSpace(ts.Translated[i]) == ""
				nowNonEmpty := strings.TrimSpace(nextTxt) != ""
				ts.Translated[i] = nextTxt
				if wasEmpty && nowNonEmpty && ts.blockRevealAt[i].IsZero() {
					ts.blockRevealAt[i] = now.Add(time.Duration(min(newlyRevealed, 6)) * 16 * time.Millisecond)
					newlyRevealed++
				}
			}
		} else if strings.TrimSpace(ts.RawFallback) == "" && strings.TrimSpace(upd.RawText) != "" {
			if len(ts.blockRevealAt) == 0 && len(ts.Blocks) > 0 {
				ts.blockRevealAt = make([]time.Time, len(ts.Blocks))
			}
			if len(ts.blockRevealAt) > 0 && ts.blockRevealAt[0].IsZero() {
				ts.blockRevealAt[0] = now
			}
		}
		ts.RawFallback = upd.RawText
		ts.MatchedMarkers = upd.MatchedMarkers
		ts.Thinking = upd.Thinking && !ts.HasTranslatedText()
		if upd.Done || ts.HasTranslatedText() {
			ts.Loading = false
		}
		changed = true
	}
	if errMsg != "" {
		ts.ErrMsg = errMsg
		ts.Loading = false
		ts.Streaming = false
		ts.Thinking = false
		changed = true
	}
	if done {
		ts.Loading = false
		ts.Streaming = false
		ts.Thinking = false
		changed = true
	}

	ts.microMu.Lock()
	mUpd := ts.microPend
	mThink := ts.microThinking
	mErr := ts.microErrP
	mDone := ts.microDoneP
	ts.microPend = nil
	ts.microThinking = nil
	ts.microErrP = ""
	ts.microDoneP = false
	ts.microMu.Unlock()

	if mThink != nil {
		ts.MicroThinking = *mThink
		changed = true
	}
	if mUpd != nil {
		ts.MicroResult = *mUpd
		ts.MicroLoading = false
		ts.MicroThinking = false
		changed = true
	}
	if mErr != "" {
		ts.MicroErr = mErr
		ts.MicroLoading = false
		ts.MicroThinking = false
		changed = true
	}
	if mDone {
		ts.MicroLoading = false
		ts.MicroThinking = false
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

	// bestVerticalSlot finds the best free vertical interval [y0, y1] inside
	// [margin, viewH-margin] for a Lens occupying horizontal span [colX, colX+colW],
	// avoiding ONLY avoid rects that actually overlap that column horizontally.
	// This prevents centered toolbars (which sit below a small selection around
	// viewH*0.5) from pinching an exterior Lens down to a tiny 160px strip.
	bestVerticalSlot := func(colX, colW, preferY float32) (y0, y1 float32) {
		type span struct{ a, b float32 }
		var blocked []span
		for _, a := range avoid {
			if a.W <= 0 || a.H <= 0 {
				continue
			}
			if colX < a.X+a.W+4 && colX+colW+4 > a.X {
				b0 := max(margin, a.Y-gap)
				b1 := min(viewH-margin, a.Y+a.H+gap)
				if b1 > b0 {
					blocked = append(blocked, span{b0, b1})
				}
			}
		}
		if len(blocked) == 0 {
			return margin, viewH - margin
		}
		slices.SortFunc(blocked, func(u, v span) int {
			if u.a < v.a {
				return -1
			}
			if u.a > v.a {
				return 1
			}
			return 0
		})
		merged := blocked[:0]
		for _, s := range blocked {
			if len(merged) == 0 || s.a > merged[len(merged)-1].b {
				merged = append(merged, s)
			} else if s.b > merged[len(merged)-1].b {
				merged[len(merged)-1].b = s.b
			}
		}

		var free []span
		cur := margin
		for _, blk := range merged {
			if blk.a > cur {
				free = append(free, span{cur, blk.a})
			}
			if blk.b > cur {
				cur = blk.b
			}
		}
		if cur < viewH-margin {
			free = append(free, span{cur, viewH - margin})
		}
		if len(free) == 0 {
			return margin, viewH - margin
		}

		best := free[0]
		bestScore := float32(-1e9)
		for _, f := range free {
			h := f.b - f.a
			// Prefer a slot that is comfortably readable (>= 300px) and vertically aligned with sel.Y.
			score := h
			if h >= 300 {
				score += 400
			}
			if preferY >= f.a-24 && preferY <= f.b {
				score += 120
			}
			if score > bestScore {
				bestScore = score
				best = f
			}
		}
		return best.a, best.b
	}

	// Give small local selections a generous, comfortable reading height (at least
	// ~380 DIP when viewport allows) instead of shrinking to match a tiny selection box.
	fullAvailH := max(float32(180), viewH-margin*2)
	idealH := clamp32(max(sel.H+48, 380), min(320, fullAvailH), min(float32(600), fullAvailH))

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

	placeInColumn := func(x float32) ui.Rect {
		sTop, sBot := bestVerticalSlot(x, lensW, sel.Y)
		slotH := max(float32(160), sBot-sTop)
		h := min(idealH, slotH)
		y := clamp32(sel.Y, sTop, max(sTop, sBot-h))
		return ui.Rect{X: x, Y: y, W: lensW, H: h}
	}

	var base ui.Rect
	switch {
	case sel.X+sel.W+gap+lensW <= viewW-margin:
		// 1. Exterior Right (preferred reading flow: left original -> right translation)
		base = placeInColumn(sel.X + sel.W + gap)
		dockedInside = false

	case sel.X-gap-lensW >= margin:
		// 2. Exterior Left
		base = placeInColumn(sel.X - gap - lensW)
		dockedInside = false

	default:
		// 3. Wide short capture (subtitle strip / banner): try clean exterior band opposite toolbar
		wideW := clamp32(sel.W, min(320, viewW-margin*2), min(540, viewW-margin*2))
		wideX := clamp32(sel.X+(sel.W-wideW)*0.5, margin, max(margin, viewW-wideW-margin))
		topSafe, bottomSafe := bestVerticalSlot(wideX, wideW, sel.Y)
		placedWide := false
		if sel.H < viewH*0.48 {
			belowY := sel.Y + sel.H + gap
			for _, a := range avoid {
				if a.W > 0 && a.H > 0 && a.Y+a.H > sel.Y+sel.H && a.Y < viewH*0.65 {
					belowY = max(belowY, a.Y+a.H+gap)
				}
			}
			if belowH := bottomSafe - belowY; belowH >= 190 {
				cand := ui.Rect{X: wideX, Y: belowY, W: wideW, H: min(belowH, 360)}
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
					h := min(aboveAvail, 360)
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
			sTop, sBot := bestVerticalSlot(x, lensW, sel.Y+14)
			topY := max(sTop, sel.Y+14)
			if sel.Y < 48 {
				// Leave breathing room below top-left dimension badge if wide selection hugs top edge.
				topY = max(topY, 50)
			}
			availH := max(float32(160), sBot-topY)
			h := min(min(float32(580), fullAvailH), availH)
			y := clamp32(topY, sTop, max(sTop, sBot-h))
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

type (
	lensCopyAlphaKey struct{}
	lensCopyScaleKey struct{}
)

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
			if ts.Loading || ts.Streaming {
				renderTranslateBreathingDot(c, cb.KeyPrefix+"-lens-collapsed-dot", inks, ts.Thinking)
				if !c.Preferences().ReduceMotion {
					c.After(500 * time.Millisecond)
				}
			} else {
				ui.Icon(c, icons.Translate.Active).Size(15, 15).TextColor(inks.Accent).Shrink(0)
			}
			title := translate.DirectionBadge(ts.TargetLang, ts.Flipped)
			if ts.Loading || ts.Streaming {
				title = ts.LoadingStatusLabel(c.Now(), true)
			}
			ui.Text(c, title).FontSize(12).FontWeight(600).TextColor(inks.Primary).Grow(1).SingleLine().
				ContentTransition(glasswork.ContentNumeric)
			if glassMiniBtn(c, inks, icons.ChevronDown, "展开浮窗", false, false) {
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
		headerTip := "拖动可移动位置，按住 Space 查看原图"
		if !dockedInside {
			headerTip = "拖动可移动位置"
		}
		header := ui.Row(c.Key(cb.KeyPrefix+"-lens-hdr")).
			Height(42).Padding(0, 10, 0, 12).Gap(7).Shrink(0).
			AlignItems(ui.Center)
		header.Children(func() {
			ui.Box(c).Size(24, 24).Radius(8).Center().Shrink(0).
				Background(inks.AccentFill).Border(1, inks.AccentBorder).Children(func() {
				ui.Icon(c, icons.Translate.Active).Size(14, 14).TextColor(inks.Accent)
			})

			// Interactive target language direction chip (1-click cycles target language with smooth text crossfade)
			dirLabel := translate.DirectionBadge(ts.TargetLang, ts.Flipped)
			dirBtn := ui.Row(c.Key(cb.KeyPrefix+"-lens-dir")).
				Height(24).Padding(0, 9, 0, 9).Radius(12).AlignItems(ui.Center).Shrink(0).
				Role(ui.RoleButton).Label(dirLabel).Cursor(ui.CursorPointer)
			glasswork.AttachTooltip(c, dirBtn, "点击切换目标语言")
			if dirBtn.Hovered() {
				dirBtn.Background(inks.Active)
			} else {
				dirBtn.Background(inks.Hover)
			}
			dirBtn.Transition(ui.ElementTransition{Colors: true, Animation: &glasswork.AnimColorFade})
			glasswork.ApplyLiquidButton(dirBtn, glasswork.CompactButtonOpts())
			dirBtn.Children(func() {
				ui.Text(c, dirLabel).FontSize(11.5).FontWeight(600).TextColor(inks.Primary).SingleLine().
					ContentTransition(ui.ContentTransition{Animation: &glasswork.SpringContent})
			})
			if dirBtn.Clicked() && cb.OnCycleTarget != nil {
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
					baseRect, _ := ComputeTranslateLensLayout(selDip, viewW, viewH, avoid, 0, 0, ts.Collapsed)
					const dragMargin float32 = 16
					minOffX := dragMargin - baseRect.X
					maxOffX := max(minOffX, viewW-dragMargin-baseRect.W-baseRect.X)
					minOffY := dragMargin - baseRect.Y
					maxOffY := max(minOffY, viewH-dragMargin-baseRect.H-baseRect.Y)
					ts.DragOffX = clamp32(ts.dragOrigX+ts.dragAccX, minOffX, maxOffX)
					ts.DragOffY = clamp32(ts.dragOrigY+ts.dragAccY, minOffY, maxOffY)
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
				if glassChipTip(c.Key(cb.KeyPrefix+"-lens-src"), inks, "对照", srcTip, ts.ShowSource) {
					ts.ShowSource = !ts.ShowSource
				}
			}

			if cb.OnPin != nil && ts.HasTranslatedText() {
				if glassMiniBtn(c.Key(cb.KeyPrefix+"-lens-pin"), inks, icons.Pin, "贴出译文卡 ("+FormatHotkeyDisplay(appRef.LocalShortcut(LocalActionPin))+")", false, false) {
					cb.OnPin()
					return
				}
			}

			if dockedInside {
				if glassMiniBtn(c.Key(cb.KeyPrefix+"-lens-collapse"), inks, icons.Collapse, "收起浮窗", false, false) {
					ts.Collapsed = true
				}
			}

			if glassMiniBtn(c.Key(cb.KeyPrefix+"-lens-close"), inks, icons.Close, "退出翻译 (Esc)", false, true) && cb.OnClose != nil {
				cb.OnClose()
				return
			}
		})

		isBusy := ts.Loading || ts.Streaming
		if isBusy {
			renderTranslateProgressBar(c, cb.KeyPrefix+"-lens-prog", inks, ts.ProgressFraction(), ts.Thinking)
			if !c.Preferences().ReduceMotion {
				c.After(500 * time.Millisecond)
			}
		} else {
			ui.Box(c).Height(1).Background(inks.Hairline).Shrink(0)
		}

		// 2. Scrollable Body (Not Configured / Loading / Error / Streaming Per-Block Cards)
		topSepH := float32(1)
		if isBusy {
			topSepH = 2.5
		}
		bodyH := max(float32(90), rect.H-42-topSepH-1-42)
		ui.Scroll(c.Key(cb.KeyPrefix+"-lens-scroll")).Height(bodyH).Padding(10, 10, 10, 10).Gap(7).Children(func() {
			switch {
			case ts.NotConfigured:
				renderTranslateUnconfiguredBody(c, appRef, ts, inks, cardBg, cb)

			case ts.ErrMsg != "" && !ts.HasTranslatedText():
				errAnim := glasswork.SpringPanel
				ui.Column(c.Key(cb.KeyPrefix+"-lens-err")).
					Padding(14).Gap(10).Radius(12).
					Background(inks.DangerFill).Border(1, inks.Danger.Alpha(0.32)).
					Transition(ui.ElementTransition{
						Animation: &errAnim,
						Enter:     &ui.Motion{Y: 6},
					}).Children(func() {
					ui.Text(c, ts.ErrMsg).FontSize(12.5).FontWeight(600).TextColor(inks.Danger).Wrap()
					ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
						if cb.OnRetry != nil && glassChipTip(c, inks, "重试", "重新发起翻译", false) {
							cb.OnRetry()
						}
						if cb.OnOpenSettings != nil && glassChipTip(c, inks, "前往设置", "打开设置 › 翻译", true) {
							cb.OnOpenSettings()
						}
					})
				})
				if ts.SourceAllText != "" {
					ui.Column(c).Padding(10, 12, 10, 12).Gap(4).Radius(12).
						Background(cardBg).Border(1, inks.Hairline).Children(func() {
						ui.Text(c, "已识别原文").FontSize(11).FontWeight(700).TextColor(inks.Secondary).SingleLine()
						ui.Text(c, ts.SourceAllText).FontSize(12).TextColor(inks.Primary).Wrap()
					})
				}

			case ts.Loading && !ts.HasTranslatedText():
				// Staggered optical shimmer skeletons matching clustered OCR count (zero layout jump!)
				skelCount := min(max(1, len(ts.Blocks)), 6)
				for i := range skelCount {
					w1 := float32(0.86)
					w2 := float32(0.58)
					if i%2 == 1 {
						w1, w2 = 0.74, 0.46
					}
					phase := float64(i) * 0.14
					ui.Column(c.Key(fmt.Sprintf("%s-skel-%d", cb.KeyPrefix, i))).
						Padding(10, 12, 10, 12).Gap(7).Radius(12).
						Background(cardBg).Border(1, inks.Hairline).
						Transition(ui.ElementTransition{
							ExitDuration: 110 * time.Millisecond,
							ExitEase:     ui.EaseOut,
							Exit:         &ui.Motion{Opacity: 0},
						}).Children(func() {
						renderTranslateShimmerBar(c, fmt.Sprintf("%s-skel-%d-a", cb.KeyPrefix, i), max(80, (rect.W-52)*w1), 11, inks, phase)
						renderTranslateShimmerBar(c, fmt.Sprintf("%s-skel-%d-b", cb.KeyPrefix, i), max(60, (rect.W-52)*w2), 10, inks, phase+0.06)
					})
				}

			case !ts.MatchedMarkers && strings.TrimSpace(ts.RawFallback) != "":
				// Graceful fallback when a smaller local model omits [[N]] block markers
				fbAnim := glasswork.SpringPanel
				ui.Column(c.Key(cb.KeyPrefix+"-fallback-doc")).
					Padding(11, 12, 11, 12).Gap(6).Radius(12).
					Background(cardBg).Border(1, inks.Hairline).
					Transition(ui.ElementTransition{
						Animation: &fbAnim,
						Enter:     &ui.Motion{Y: 6},
					}).Children(func() {
					fbTxt := ui.Text(c.Key(cb.KeyPrefix+"-fallback-text"), strings.TrimSpace(ts.RawFallback)).
						FontSize(13).FontWeight(500).TextColor(inks.Primary).Wrap()
					if !ts.Streaming {
						fbTxt.ContentTransition(ui.ContentTransition{Animation: &glasswork.SpringContent})
					}
				})

			default:
				showIndex := len(ts.Blocks) > 3
				lensHoverIdx := -1
				now := c.Now()
				if ts.CopiedBlock >= 0 && !ts.CopiedBlockAt.IsZero() {
					if rem := 1150*time.Millisecond - now.Sub(ts.CopiedBlockAt); rem > 0 {
						if !c.Preferences().ReduceMotion {
							c.After(rem)
						}
					} else {
						ts.CopiedBlock = -1
						ts.CopiedBlockAt = time.Time{}
					}
				}
				cardAnim := glasswork.SpringToolbar
				srcAnim := glasswork.SpringPanel
				checkColor := ui.Hex("#34C759")
				if kind == glasswork.KindLight {
					checkColor = ui.Hex("#16A34A")
				}

				for i, blk := range ts.Blocks {
					txText := ""
					if i < len(ts.Translated) {
						txText = strings.TrimSpace(ts.Translated[i])
					}
					// Keep card height 100% invariant on hover:
					// - With index badges (>3 blocks): header row always reserves Height(20) while
					//   the 22x22 copy micro-button floats at Absolute Top(8) Right(8).
					// - Without index badges (<=3 blocks): no header row is inserted on hover;
					//   right padding reserves 34 DIP for the floating top-right copy micro-button.
					padTop, padRight := float32(10), float32(34)
					if showIndex {
						padTop, padRight = 9, 11
					}
					cardWrap := ui.Box(c.Key(fmt.Sprintf("%s-blk-%d", cb.KeyPrefix, i))).
						Transition(ui.ElementTransition{
							Position:  true,
							Animation: &cardAnim,
							Enter:     &ui.Motion{Y: 6, Scale: 0.985},
						})
					if ts.JumpToBlock == i {
						cardWrap.ScrollIntoView()
						ts.JumpToBlock = -1
					}

					cardHovered := cardWrap.Hovered()
					if cardHovered {
						lensHoverIdx = i
					}
					isHovered := ts.HoveredBlock == i || cardHovered
					justCopied := ts.CopiedBlock == i && !ts.CopiedBlockAt.IsZero() && now.Sub(ts.CopiedBlockAt) < 1150*time.Millisecond

					cardWrap.Children(func() {
						blkCard := ui.Column(c.Key(fmt.Sprintf("%s-blk-body-%d", cb.KeyPrefix, i))).
							Padding(padTop, padRight, 10, 11).Gap(5).Radius(12).
							Role(ui.RoleButton).Label(fmt.Sprintf("译文段落 %d", i+1)).
							Cursor(ui.CursorPointer)
						if isHovered {
							blkCard.Background(inks.AccentFill).Border(1, inks.AccentBorder)
						} else {
							blkCard.Background(cardBg).Border(1, inks.Hairline)
						}
						blkCard.Transition(ui.ElementTransition{
							Colors:    true,
							Animation: &glasswork.AnimColorFade,
						})

						blkCard.Children(func() {
							if showIndex {
								ui.Row(c).Height(20).AlignItems(ui.Center).Gap(6).Children(func() {
									ui.Box(c).Padding(1, 6, 1, 6).Radius(7).
										Background(inks.Hover).Children(func() {
										ui.Textf(c, "%d", i+1).FontSize(10.5).FontWeight(700).TextColor(inks.Secondary).SingleLine()
									})
								})
							}

							if txText != "" {
								txAnim := glasswork.SpringContent
								txAnim.Delay = time.Duration(min(i, 5)) * 16 * time.Millisecond
								txWrap := ui.Box(c.Key(fmt.Sprintf("%s-blk-tx-wrap-%d", cb.KeyPrefix, i))).
									Transition(ui.ElementTransition{
										Animation: &txAnim,
										ExitDelay: -1,
										Enter:     &ui.Motion{Y: 5},
									})
								txWrap.Children(func() {
									txEl := ui.Text(c.Key(fmt.Sprintf("%s-blk-tx-%d", cb.KeyPrefix, i)), txText).
										FontSize(13).FontWeight(500).TextColor(inks.Primary).Wrap()
									if !ts.Streaming {
										txEl.ContentTransition(ui.ContentTransition{Animation: &glasswork.SpringContent})
									}
								})
							} else if ts.Streaming {
								renderTranslateShimmerBar(c, fmt.Sprintf("%s-blk-sh-%d", cb.KeyPrefix, i), max(72, (rect.W-60)*0.72), 11, inks, float64(i%5)*0.14)
							}

							if ts.ShowSource && strings.TrimSpace(blk.Text) != "" {
								ui.Column(c.Key(fmt.Sprintf("%s-blk-src-%d", cb.KeyPrefix, i))).
									Gap(4).
									Transition(ui.ElementTransition{
										Animation:    &srcAnim,
										ExitDuration: 130 * time.Millisecond,
										ExitEase:     ui.EaseOut,
										Enter:        &ui.Motion{Collapse: true, Y: -4},
										Exit:         &ui.Motion{Collapse: true, Y: -3},
									}).Children(func() {
									ui.Box(c).Height(1).Margin(2, 0, 0, 0).Background(inks.Hairline)
									ui.Text(c, blk.Text).FontSize(11.5).FontWeight(400).TextColor(inks.Secondary).Wrap()
								})
							}
						})

						if blkCard.Clicked() && txText != "" && cb.OnCopyBlock != nil {
							ts.CopiedBlock = i
							ts.CopiedBlockAt = now
							if !c.Preferences().ReduceMotion {
								c.After(1150 * time.Millisecond)
							}
							cb.OnCopyBlock(txText)
						}

						// Always-mounted sibling top-right copy micro-button: smooth opacity+scale
						// hover reveal with zero layout shift, clean accessibility tree, and zero flicker.
						if txText != "" && cb.OnCopyBlock != nil {
							showCopy := cardHovered || justCopied
							copyBtn := ui.Box(c.Key(fmt.Sprintf("%s-blk-copy-%d", cb.KeyPrefix, i))).
								Absolute().Top(8).Right(8).Size(22, 22).Radius(7).Center().
								Role(ui.RoleButton).Label(fmt.Sprintf("复制第 %d 段译文", i+1)).
								Cursor(ui.CursorPointer)
							copyTip := "复制此段译文"
							if justCopied {
								copyTip = "已复制此段译文"
							}
							glasswork.AttachTooltip(c, copyBtn, copyTip)

							var targetAlpha float32
							targetScale := float32(0.86)
							if showCopy {
								targetAlpha = 1
								targetScale = 1
							}
							alpha := copyBtn.AnimateTo(lensCopyAlphaKey{}, targetAlpha, glasswork.AnimColorFade)
							scale := copyBtn.AnimateTo(lensCopyScaleKey{}, targetScale, glasswork.SpringSnap)
							copyBtn.Opacity(alpha)
							if math.Abs(float64(scale-1)) > 0.001 {
								copyBtn.Scale(scale, scale)
							}
							if !showCopy && alpha < 0.05 {
								copyBtn.PassThrough()
							}

							copyGlyph := icons.Copy.For(copyBtn.Hovered() || copyBtn.Pressed())
							copyFg := inks.Secondary
							switch {
							case justCopied:
								copyGlyph = icons.CheckMark.Active
								copyFg = checkColor
								copyBtn.Background(checkColor.Alpha(0.16)).Border(1, checkColor.Alpha(0.32))
							case copyBtn.Hovered() || copyBtn.Pressed():
								copyFg = inks.Accent
								copyBtn.Background(inks.Active)
							default:
								copyBtn.Background(inks.Hover)
							}
							copyBtn.Transition(ui.ElementTransition{Colors: true, Animation: &glasswork.AnimColorFade})
							copyBtn.Children(func() {
								ui.Icon(c, copyGlyph).Size(13.5, 13.5).TextColor(copyFg).
									ContentTransition(glasswork.ContentIcon)
							})
							if copyBtn.Clicked() {
								ts.CopiedBlock = i
								ts.CopiedBlockAt = now
								if !c.Preferences().ReduceMotion {
									c.After(1150 * time.Millisecond)
								}
								cb.OnCopyBlock(txText)
							}
						}
					})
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
				statusText = "未配置翻译服务"
			case isBusy:
				statusText = ts.LoadingStatusLabel(c.Now(), false)
			case ts.HasTranslatedText():
				statusText = fmt.Sprintf("%d 段 · %d 字", max(1, len(ts.Blocks)), len([]rune(ts.FullTranslatedText())))
			case ts.ErrMsg != "":
				statusText = "翻译中断"
			}
			ui.Row(c).AlignItems(ui.Center).Gap(6).Grow(1).Children(func() {
				if isBusy {
					renderTranslateBreathingDot(c, cb.KeyPrefix+"-lens-ftr-dot", inks, ts.Thinking)
				}
				ui.Text(c, statusText).FontSize(11.5).FontWeight(600).TextColor(inks.Secondary).SingleLine().Grow(1).
					ContentTransition(glasswork.ContentNumeric)
			})

			if isBusy {
				if glassChipTip(c, inks, "停止", "停止当前翻译，保留已译出内容", false) {
					ts.StopStreaming()
				}
			}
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
	ui.Column(c.Key(cb.KeyPrefix+"-setup-card")).
		Padding(14).Gap(10).Radius(13).
		Background(cardBg).Border(1, inks.Hairline).Children(func() {
		ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Icon(c, icons.Translate.Active).Size(18, 18).TextColor(inks.Accent).Shrink(0)
			ui.Text(c, "当前翻译服务尚未配置").FontSize(13.5).FontWeight(700).TextColor(inks.Primary).SingleLine()
		})
		ui.Text(c, "可直接使用 Google 翻译，或在设置中配置 OpenAI 兼容接口。").
			FontSize(12).TextColor(inks.Secondary).Wrap()

		ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
			if glassCTABtn(c, cb.KeyPrefix+"-use-google-free", "使用 Google 翻译", "使用 Google 翻译", "切换为 Google 翻译并立即翻译", icons.Translate.Active, 26, 13, 11.5, 11, 9, 4, 0, inks, true) {
				if appRef != nil {
					appRef.SetTranslateProvider(translate.ProviderGoogleFree)
				}
				ts.NotConfigured = false
				if cb.OnRetry != nil {
					cb.OnRetry()
				}
			}
			if cb.OnOpenSettings != nil && glassChipTip(c, inks, "前往设置", "打开设置 › 翻译", false) {
				cb.OnOpenSettings()
			}
		})
	})

	if ts.SourceAllText != "" {
		ui.Column(c).Padding(10, 12, 10, 12).Gap(4).Radius(12).
			Background(cardBg).Border(1, inks.Hairline).Children(func() {
			ui.Text(c, "已识别原文").FontSize(11).FontWeight(700).TextColor(inks.Secondary).SingleLine()
			ui.Text(c, ts.SourceAllText).FontSize(12).TextColor(inks.Primary).Wrap()
		})
	}
}
