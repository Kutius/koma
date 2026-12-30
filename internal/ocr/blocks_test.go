package ocr

import (
	"fmt"
	"image"
	"strings"
	"testing"

	"koma/internal/winapi"
)

func TestGroupLinesIntoBlocksPreservesColumnsAndXYCutOrder(t *testing.T) {
	// Simulate a GitHub-style 2-column webpage with a full-width top header bar,
	// a left sidebar, and a main content column with a 2-line paragraph.
	words := []winapi.OCRWord{
		// Top header bar (full width)
		{Text: "Kutius", Rect: image.Rect(40, 16, 100, 34)},
		{Text: "/", Rect: image.Rect(104, 16, 112, 34)},
		{Text: "koma", Rect: image.Rect(116, 16, 164, 34)},
		{Text: "Issues", Rect: image.Rect(300, 16, 360, 34)},

		// Left sidebar (X = 40..170)
		{Text: "Assigned", Rect: image.Rect(40, 90, 120, 108)},
		{Text: "Created", Rect: image.Rect(40, 114, 114, 132)},

		// Main column heading (X = 280..540, taller height 28px -> separate from body!)
		{Text: "Open", Rect: image.Rect(280, 84, 355, 112)},
		{Text: "Issues", Rect: image.Rect(365, 84, 455, 112)},

		// Main column 2-line paragraph (X = 280..620, height 18px)
		{Text: "Support", Rect: image.Rect(280, 126, 350, 144)},
		{Text: "screenshot", Rect: image.Rect(356, 126, 450, 144)},
		{Text: "translation", Rect: image.Rect(456, 126, 550, 144)},
		{Text: "with", Rect: image.Rect(280, 150, 318, 168)},
		{Text: "local", Rect: image.Rect(324, 150, 364, 168)},
		{Text: "OCR.", Rect: image.Rect(370, 150, 412, 168)},
	}

	lines := GroupWordsIntoLines(words)
	blocks := GroupLinesIntoBlocks(lines)

	if len(blocks) < 4 {
		t.Fatalf("expected at least 4 distinct semantic blocks (header, sidebar, heading, body), got %d: %+v", len(blocks), blocks)
	}

	// Verify 1-based sequential IDs.
	for i, b := range blocks {
		if b.ID != i+1 {
			t.Fatalf("block %d has ID=%d, want %d", i, b.ID, i+1)
		}
	}

	// Header comes first before sidebar and main content.
	if !strings.Contains(blocks[0].Text, "Kutius") {
		t.Fatalf("expected top header block first, got %q", blocks[0].Text)
	}

	// Find sidebar block and main paragraph block: sidebar must not merge into main column!
	var foundSidebar, foundPara bool
	for _, b := range blocks {
		if strings.Contains(b.Text, "Assigned") {
			foundSidebar = true
			if strings.Contains(b.Text, "Support") || strings.Contains(b.Text, "Open") {
				t.Fatalf("sidebar leaked across column gutter into main content: %q", b.Text)
			}
		}
		if strings.Contains(b.Text, "Support screenshot translation") {
			foundPara = true
			if !strings.Contains(b.Text, "with local OCR.") {
				t.Fatalf("expected wrapped paragraph lines to merge cleanly, got %q", b.Text)
			}
		}
	}
	if !foundSidebar || !foundPara {
		t.Fatalf("missing expected blocks: sidebar=%v para=%v blocks=%+v", foundSidebar, foundPara, blocks)
	}
}

func TestGroupLinesIntoBlocksReadsSideBySideCardsColumnFirst(t *testing.T) {
	// Two side-by-side KPI cards above a full-width chart title:
	// Card 1 must read completely before Card 2, followed by the full-width title below.
	words := []winapi.OCRWord{
		{Text: "P99", Rect: image.Rect(260, 100, 285, 114)},
		{Text: "LATENCY", Rect: image.Rect(289, 100, 344, 114)},
		{Text: "14.2", Rect: image.Rect(260, 124, 318, 152)},
		{Text: "ms", Rect: image.Rect(324, 124, 364, 152)},
		{Text: "-18.4%", Rect: image.Rect(260, 162, 304, 176)},

		{Text: "THROUGHPUT", Rect: image.Rect(462, 100, 548, 114)},
		{Text: "48.9k/s", Rect: image.Rect(462, 124, 564, 152)},
		{Text: "99.99%", Rect: image.Rect(462, 162, 504, 176)},

		{Text: "Frame", Rect: image.Rect(264, 226, 308, 244)},
		{Text: "Render", Rect: image.Rect(312, 226, 364, 244)},
		{Text: "Time", Rect: image.Rect(368, 226, 404, 244)},
		{Text: "(D3D11)", Rect: image.Rect(408, 226, 520, 244)},
	}
	blocks := GroupLinesIntoBlocks(GroupWordsIntoLines(words))
	var texts []string
	for _, b := range blocks {
		texts = append(texts, b.Text)
	}
	idxOf := func(sub string) int {
		for i, s := range texts {
			if strings.Contains(s, sub) {
				return i
			}
		}
		return -1
	}
	p99 := idxOf("P99")
	ms := idxOf("14.2")
	pct := idxOf("-18.4%")
	tp := idxOf("THROUGHPUT")
	rate := idxOf("48.9k/s")
	frame := idxOf("Frame")
	if !(p99 >= 0 && p99 < ms && ms < pct && pct < tp && tp < rate && rate < frame) {
		t.Fatalf("expected Card 1 before Card 2 before bottom banner, got order: %q", texts)
	}
}

func TestGroupLinesSeparatesInterleavedListAndPreventsSnowball(t *testing.T) {
	// Simulate Hacker News interleaved titles (15px) + metadata (11px) AND a tall
	// sidebar box beside multi-line main prose (must not snowball across columns).
	words := []winapi.OCRWord{
		{Text: "1.", Rect: image.Rect(100, 40, 114, 55)},
		{Text: "First", Rect: image.Rect(118, 40, 152, 55)},
		{Text: "Headline", Rect: image.Rect(156, 40, 224, 55)},
		{Text: "486", Rect: image.Rect(118, 59, 140, 70)},
		{Text: "points", Rect: image.Rect(144, 59, 180, 70)},
		{Text: "2.", Rect: image.Rect(100, 76, 114, 91)},
		{Text: "Second", Rect: image.Rect(118, 76, 170, 91)},
		{Text: "Headline", Rect: image.Rect(174, 76, 240, 91)},
		{Text: "1210", Rect: image.Rect(118, 95, 146, 106)},
		{Text: "points", Rect: image.Rect(150, 95, 186, 106)},
	}
	blocks := GroupLinesIntoBlocksLimit(GroupWordsIntoLines(words), MaxInPlaceBlocks)
	if len(blocks) != 4 {
		t.Fatalf("expected 4 separated title/meta blocks (no leapfrog merge), got %d: %+v", len(blocks), blocks)
	}
	for _, b := range blocks {
		if strings.Contains(b.Text, "486") && strings.Contains(b.Text, "1210") {
			t.Fatalf("metadata lines leapfrogged across intervening title: %q", b.Text)
		}
	}
}

func TestGroupLinesIntoBlocksConsolidatesHugeWebpage(t *testing.T) {
	// Generate 40 separated blocks across a tall full-page capture; consolidation must cap at MaxTranslateBlocks.
	var words []winapi.OCRWord
	for i := range 40 {
		y := 20 + i*60
		words = append(words, winapi.OCRWord{
			Text: fmt.Sprintf("Item_%02d_description", i+1),
			Rect: image.Rect(40, y, 280, y+18),
		})
	}
	lines := GroupWordsIntoLines(words)
	blocks := GroupLinesIntoBlocks(lines)
	if len(blocks) > MaxTranslateBlocks {
		t.Fatalf("expected blocks capped at <= %d, got %d", MaxTranslateBlocks, len(blocks))
	}
	if len(blocks) == 0 {
		t.Fatalf("expected non-empty consolidated blocks")
	}
	// Every original line must remain represented in the merged text.
	var all strings.Builder
	for _, b := range blocks {
		all.WriteString(b.Text)
		all.WriteByte('\n')
	}
	joined := all.String()
	for _, probe := range []string{"Item_01_description", "Item_20_description", "Item_40_description"} {
		if !strings.Contains(joined, probe) {
			t.Fatalf("consolidated blocks dropped %q", probe)
		}
	}
}

func TestAnalyzeScriptsSmartChineseDetection(t *testing.T) {
	cases := []struct {
		text      string
		isChinese bool
	}{
		{"Hardware Acceleration & Direct3D 11 Pipeline", false},
		{"第四章 · 硝子越しの夕暮れ。光の屈折は見えない。", false}, // Japanese with Kana
		{"스크린샷 번역 기능을 지원합니다", false},                      // Korean Hangul
		{"开启 Direct3D 11 硬件加速渲染管线", true},                   // Chinese with mixed tech terms
		{"这是一段纯中文测试段落，用于验证双向智能翻转。", true},
	}
	for _, tc := range cases {
		p := AnalyzeScripts(tc.text)
		if got := p.IsPredominantlyChinese(); got != tc.isChinese {
			t.Errorf("AnalyzeScripts(%q).IsPredominantlyChinese() = %v, want %v (profile=%+v)", tc.text, got, tc.isChinese, p)
		}
	}
}
