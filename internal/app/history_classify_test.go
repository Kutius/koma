package app

import (
	"image"
	"image/color"
	"path/filepath"
	"testing"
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
