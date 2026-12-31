package app

import (
	"fmt"
	"image"
	"image/color"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"koma/internal/ocr"
	"koma/internal/winapi"
)

func TestRuleClassifierAndFullTextSearch(t *testing.T) {
	clf := RuleClassifier{}

	cases := []struct {
		name string
		meta HistoryMeta
		w, h int
		want HistoryCategory
	}{
		{
			name: "vscode app",
			meta: HistoryMeta{SourceApp: "Code", SourceTitle: "app.go - koma - Visual Studio Code"},
			w:    800, h: 600,
			want: CategoryCode,
		},
		{
			name: "chrome github tab classifies as code",
			meta: HistoryMeta{SourceApp: "chrome", SourceTitle: "Pull Request #42 - github.com"},
			w:    1200, h: 800,
			want: CategoryCode,
		},
		{
			name: "chrome article classifies as web",
			meta: HistoryMeta{SourceApp: "chrome", SourceTitle: "Liquid Glass Design Notes"},
			w:    1200, h: 800,
			want: CategoryWeb,
		},
		{
			name: "wechat classifies as chat",
			meta: HistoryMeta{SourceApp: "WeChat", SourceTitle: "研发群"},
			w:    600, h: 500,
			want: CategoryChat,
		},
		{
			name: "normalized chinese app name classifies as chat",
			meta: HistoryMeta{SourceApp: friendlyAppName("WeChat"), SourceTitle: "研发群"},
			w:    600, h: 500,
			want: CategoryChat,
		},
		{
			name: "figma classifies as design",
			meta: HistoryMeta{SourceApp: "Figma", SourceTitle: "Koma Icons"},
			w:    1000, h: 700,
			want: CategoryDesign,
		},
		{
			name: "qr payload takes priority",
			meta: HistoryMeta{SourceApp: "chrome", QRText: "https://example.com/pay"},
			w:    300, h: 300,
			want: CategoryQR,
		},
		{
			name: "ocr code snippet fallback",
			meta: HistoryMeta{OCRText: "func main() {\n panic: runtime error\n}"},
			w:    400, h: 200,
			want: CategoryCode,
		},
		{
			name: "ocr receipt without qr stays general instead of mislabeling qr",
			meta: HistoryMeta{OCRText: "快递单号 SF1234567890 取件码 8842"},
			w:    400, h: 200,
			want: CategoryGeneral,
		},
		{
			name: "short app token substring false positives avoided",
			meta: HistoryMeta{SourceApp: "QuickTime Player", SourceTitle: "Screen Recording"},
			w:    800, h: 600,
			want: CategoryGeneral,
		},
		{
			name: "qqmusic not misclassified as qq chat",
			meta: HistoryMeta{SourceApp: "QQMusic", SourceTitle: "Playlist"},
			w:    800, h: 600,
			want: CategoryGeneral,
		},
		{
			name: "qqbrowser classified as web instead of qq chat",
			meta: HistoryMeta{SourceApp: "QQBrowser", SourceTitle: "News"},
			w:    1000, h: 700,
			want: CategoryWeb,
		},
		{
			name: "rawtherapee not misclassified as wt terminal",
			meta: HistoryMeta{SourceApp: "RawTherapee", SourceTitle: "photo.cr3"},
			w:    1000, h: 700,
			want: CategoryGeneral,
		},
		{
			name: "hxd hex editor not misclassified as adobe xd",
			meta: HistoryMeta{SourceApp: "HxD", SourceTitle: "dump.bin"},
			w:    800, h: 600,
			want: CategoryGeneral,
		},
		{
			name: "tall long capture fallback",
			meta: HistoryMeta{},
			w:    600, h: 1600,
			want: CategoryWeb,
		},
	}

	for _, tc := range cases {
		if got := clf.Classify(tc.meta, tc.w, tc.h); got != tc.want {
			t.Errorf("%s: Classify() = %q, want %q", tc.name, got, tc.want)
		}
	}

	entry := HistoryEntry{
		Title:       "快捷截图",
		SourceApp:   "VS Code",
		SourceTitle: "history_store.go - koma",
		OCRText:     "HTTP 502 Bad Gateway upstream timeout",
		Category:    CategoryCode,
		Starred:     true,
	}
	if !MatchesHistoryFilter(entry, CategoryCode, "502 vscode") {
		t.Fatalf("expected multi-token OCR + app query to match")
	}
	if !MatchesHistoryFilter(entry, CategoryStarred, "gateway") {
		t.Fatalf("expected starred filter + OCR query to match")
	}
	if MatchesHistoryFilter(entry, CategoryChat, "502") {
		t.Fatalf("expected wrong category to exclude entry")
	}
	if MatchesHistoryFilter(entry, CategoryAll, "nonexistent") {
		t.Fatalf("expected non-matching query to exclude entry")
	}
}

func TestHistoryBackgroundOCRRefinesCategoryAndPersists(t *testing.T) {
	tmp := t.TempDir()
	histDir := filepath.Join(tmp, "history")

	a := New()
	a.SetSettingsPath(filepath.Join(tmp, "settings.json"))
	a.SetHistoryDataDir(histDir)
	a.SetPersistHistory(true)
	a.mu.Lock()
	a.historyAutoOCR = true
	a.historyOCRHook = func(*image.RGBA) string {
		return "panic: nil pointer dereference in server.go:42:10"
	}
	a.mu.Unlock()

	img := makeSolidTestImage(120, 80, color.RGBA{R: 30, G: 40, B: 50, A: 255})
	id := a.AddHistoryEntryWithMeta(img, nil, "未分类截图", HistoryMeta{})
	a.WaitHistoryOCR()
	a.WaitHistoryIO()

	a.mu.Lock()
	idx := a.findHistoryIndexLocked(id)
	if idx < 0 {
		a.mu.Unlock()
		t.Fatalf("expected entry %d in history", id)
	}
	gotCat := a.history[idx].Category
	gotOCR := a.history[idx].OCRText
	a.mu.Unlock()

	if gotCat != CategoryCode {
		t.Fatalf("expected OCR refinement to reclassify as CategoryCode, got %q", gotCat)
	}
	if gotOCR == "" {
		t.Fatalf("expected indexed OCR text to be stored")
	}

	// Simulate restart and verify v2 metadata (category, OCRText, starred) survives round-trip.
	a.ToggleHistoryStar(id)
	a.WaitHistoryIO()

	b := New()
	b.SetSettingsPath(filepath.Join(tmp, "settings.json"))
	b.SetHistoryDataDir(histDir)
	if err := b.LoadSettings(); err != nil {
		t.Fatalf("LoadSettings: %v", err)
	}
	if err := b.LoadPersistedHistory(); err != nil {
		t.Fatalf("LoadPersistedHistory: %v", err)
	}
	if len(b.history) != 1 {
		t.Fatalf("restored count = %d, want 1", len(b.history))
	}
	if !b.history[0].Starred || b.history[0].Category != CategoryCode || b.history[0].OCRText == "" {
		t.Fatalf("restored v2 metadata mismatch: %+v", b.history[0])
	}
}

func TestHistoryOCRUsesConfiguredPPOCRv6AndYieldsToInteractive(t *testing.T) {
	a := New()
	a.SetOCREngine(ocr.EnginePPOCRv6)

	var (
		mu          sync.Mutex
		seenEngines []ocr.Engine
		ranWhileInt atomic.Bool
	)
	a.mu.Lock()
	a.historyAutoOCR = true
	a.historyOCRDelay = 20 * time.Millisecond
	a.ocrRecognizeHook = func(_ *image.RGBA, eng ocr.Engine) (winapi.OCRResult, ocr.Engine, error) {
		if a.interactiveOCRActive.Load() > 0 {
			ranWhileInt.Store(true)
		}
		mu.Lock()
		seenEngines = append(seenEngines, eng)
		mu.Unlock()
		return winapi.OCRResult{Text: "func main() {\n\tprintln(\"ppocr\")\n}"}, eng, nil
	}
	a.mu.Unlock()

	// Hold interactive OCR active while adding a history capture; background indexer must wait.
	a.interactiveOCRActive.Add(1)
	img := makeSolidTestImage(120, 80, color.RGBA{R: 30, G: 40, B: 50, A: 255})
	id := a.AddHistoryEntryWithMeta(img, nil, "PPOCR测试", HistoryMeta{})
	time.Sleep(80 * time.Millisecond)
	mu.Lock()
	premature := len(seenEngines)
	mu.Unlock()
	if premature != 0 {
		a.interactiveOCRActive.Add(-1)
		t.Fatalf("expected background history OCR to yield while interactive OCR is active, ran %d times", premature)
	}
	a.interactiveOCRActive.Add(-1)

	a.WaitHistoryOCR()

	if ranWhileInt.Load() {
		t.Fatalf("background history OCR ran concurrently with active interactive OCR")
	}
	mu.Lock()
	engines := append([]ocr.Engine(nil), seenEngines...)
	mu.Unlock()
	if len(engines) != 1 || engines[0] != ocr.EnginePPOCRv6 {
		t.Fatalf("expected background history OCR to use EnginePPOCRv6, got %v", engines)
	}

	a.mu.Lock()
	idx := a.findHistoryIndexLocked(id)
	gotText := a.history[idx].OCRText
	gotCat := a.history[idx].Category
	a.mu.Unlock()
	if gotCat != CategoryCode || gotText == "" {
		t.Fatalf("expected PP-OCRv6 background result to populate OCRText & CategoryCode, got cat=%q text=%q", gotCat, gotText)
	}

	// Verify redundant background OCR is skipped when OCRText is populated during the grace delay.
	a.mu.Lock()
	a.historyOCRDelay = 120 * time.Millisecond
	a.mu.Unlock()
	id2 := a.AddHistoryEntryWithMeta(img, nil, "已识别截图", HistoryMeta{})
	a.UpdateHistoryOCR(id2, "https://koma.app")
	a.WaitHistoryOCR()

	mu.Lock()
	callsAfterSkip := len(seenEngines)
	mu.Unlock()
	if callsAfterSkip != 1 {
		t.Fatalf("expected background OCR to skip entry already populated during grace delay, total calls=%d", callsAfterSkip)
	}
}

func TestHistoryCardCopyTextUsesPPOCRv6PreservesNewlinesAndUpdatesIndex(t *testing.T) {
	a := New()
	a.SetOCREngine(ocr.EnginePPOCRv6)

	var (
		copied   string
		usedEng  ocr.Engine
		mu       sync.Mutex
		fullText = "第一行识别内容\n第二行 func main() {}"
	)
	a.clipboardWriteHook = func(s string) {
		mu.Lock()
		copied = s
		mu.Unlock()
	}
	a.mu.Lock()
	a.ocrRecognizeHook = func(_ *image.RGBA, eng ocr.Engine) (winapi.OCRResult, ocr.Engine, error) {
		mu.Lock()
		usedEng = eng
		mu.Unlock()
		return winapi.OCRResult{Text: fullText}, eng, nil
	}
	a.mu.Unlock()

	img := makeSolidTestImage(160, 100, color.RGBA{R: 24, G: 32, B: 48, A: 255})
	id := a.AddHistoryEntryWithMeta(img, nil, "旧截图", HistoryMeta{OCRText: "旧系统OCR错字"})

	ed := NewEditorState(a)
	ed.historyOpen = true
	a.mu.Lock()
	it := a.history[0]
	a.mu.Unlock()
	cardTip := fmt.Sprintf("%s · %d×%d · %s", it.Title, it.Width, it.Height, it.CapturedAt.Format("15:04:05"))

	tt := newFastUITester(ed.View, 1120, 720)
	rCard, ok := tt.Find(cardTip)
	if !ok {
		t.Fatalf("missing history card %q", cardTip)
	}
	tt.Move(rCard.X+rCard.W/2, rCard.Y+rCard.H-14)
	rCopyOCR, ok := tt.Find("复制文字")
	if !ok {
		t.Fatalf("expected 复制文字 button on hovered history card")
	}
	tt.ClickAt(rCopyOCR.X+rCopyOCR.W/2, rCopyOCR.Y+rCopyOCR.H/2)
	ed.WaitHistoryCopyOCR()
	tt.Frame()

	mu.Lock()
	gotCopied := copied
	gotEng := usedEng
	mu.Unlock()
	if gotEng != ocr.EnginePPOCRv6 {
		t.Fatalf("expected history card 复制文字 to invoke EnginePPOCRv6, got %q", gotEng)
	}
	if gotCopied != fullText {
		t.Fatalf("copied text = %q, want full multi-line %q", gotCopied, fullText)
	}

	a.mu.Lock()
	idx := a.findHistoryIndexLocked(id)
	gotIndexed := a.history[idx].OCRText
	gotCat := a.history[idx].Category
	a.mu.Unlock()
	if gotCat != CategoryCode || gotIndexed == "旧系统OCR错字" {
		t.Fatalf("expected history card OCR copy to refresh index & category, got cat=%q text=%q", gotCat, gotIndexed)
	}
}

func TestStudioLiveOCRSyncsBackToActiveHistoryEntry(t *testing.T) {
	a := New()
	img := makeSolidTestImage(200, 120, color.RGBA{R: 20, G: 24, B: 30, A: 255})
	id := a.AddHistoryEntryWithMeta(img, nil, "工作台历史图", HistoryMeta{OCRText: "旧文本"})

	ed := NewEditorState(a)
	ed.loadOwnedImage(img, nil, "工作台历史图")
	ed.activeHistoryID = id
	ed.liveOCR.BeginLoading(ocr.EnginePPOCRv6, true)
	ed.liveOCR.mu.Lock()
	gen := ed.liveOCR.gen
	ed.liveOCR.pending = &pendingLiveOCRJob{
		gen:    gen,
		region: img.Bounds(),
		eng:    ocr.EnginePPOCRv6,
		res: winapi.OCRResult{
			Text: "func Build() error { return nil }",
			Words: []winapi.OCRWord{
				{Text: "func", Rect: image.Rect(10, 10, 50, 30)},
				{Text: "Build()", Rect: image.Rect(55, 10, 120, 30)},
			},
		},
	}
	ed.liveOCR.mu.Unlock()

	ed.drainPendingLiveOCR()

	a.mu.Lock()
	idx := a.findHistoryIndexLocked(id)
	gotText := a.history[idx].OCRText
	gotCat := a.history[idx].Category
	a.mu.Unlock()
	if gotCat != CategoryCode || gotText == "旧文本" {
		t.Fatalf("expected Studio Live OCR completion to sync back to active history entry, got cat=%q text=%q", gotCat, gotText)
	}
}
