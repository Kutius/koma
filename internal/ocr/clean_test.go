package ocr

import (
	"image"
	"testing"

	"koma/internal/winapi"
)

func TestCTCSpansToWordsPreservesEnglishSpaces(t *testing.T) {
	// Simulate PP-OCRv6 CTC output on a 243x33 DBNet-unclipped box holding
	// "The Go language" where explicit space tokens sit between words.
	box := textBox{X0: 16, Y0: 36, X1: 259, Y1: 69, Score: 0.99}
	chars := []ctcChar{
		{Text: "T", TStart: 0, TEnd: 1, Score: 1.0},
		{Text: "h", TStart: 2, TEnd: 3, Score: 1.0},
		{Text: "e", TStart: 3, TEnd: 4, Score: 1.0},
		{Text: " ", TStart: 5, TEnd: 6, Score: 1.0},
		{Text: "G", TStart: 6, TEnd: 7, Score: 1.0},
		{Text: "o", TStart: 8, TEnd: 9, Score: 1.0},
		{Text: " ", TStart: 9, TEnd: 10, Score: 1.0},
		{Text: "l", TStart: 10, TEnd: 11, Score: 1.0},
		{Text: "a", TStart: 11, TEnd: 12, Score: 1.0},
		{Text: "n", TStart: 12, TEnd: 13, Score: 1.0},
		{Text: "g", TStart: 14, TEnd: 15, Score: 1.0},
	}
	words := ctcSpansToWords(box, 16, 400, 200, 243, 243, 18, chars)
	if len(words) != 3 {
		t.Fatalf("expected 3 words, got %d: %+v", len(words), words)
	}
	if words[1].Rect.Min.X <= words[0].Rect.Max.X {
		t.Fatalf("explicit space collapsed to zero gap: w0=%v w1=%v", words[0].Rect, words[1].Rect)
	}

	// Feeding emitted words into GroupWordsIntoLines must keep spaces intact!
	lines := GroupWordsIntoLines(words)
	if len(lines) != 1 || lines[0].Text != "The Go lang" {
		t.Fatalf("GroupWordsIntoLines lost spaces: got %+v", lines)
	}
}

func TestCTCSpansToWordsPrunesIconsAndShrinksRect(t *testing.T) {
	box := textBox{X0: 16, Y0: 36, X1: 120, Y1: 65, Score: 0.94}
	cases := []struct {
		name      string
		chars     []ctcChar
		wantText  string
		wantShift bool
	}{
		{
			name: "leading_low_conf_digit_activity",
			chars: []ctcChar{
				{Text: "4", TStart: 0, TEnd: 1, Score: 0.40},
				{Text: " ", TStart: 3, TEnd: 4, Score: 0.87},
				{Text: "A", TStart: 5, TEnd: 6, Score: 1.00},
				{Text: "c", TStart: 6, TEnd: 7, Score: 1.00},
				{Text: "t", TStart: 7, TEnd: 8, Score: 1.00},
			},
			wantText:  "Act",
			wantShift: true,
		},
		{
			name: "leading_attached_paren_issues",
			chars: []ctcChar{
				{Text: ")", TStart: 0, TEnd: 1, Score: 0.55},
				{Text: "I", TStart: 3, TEnd: 4, Score: 1.00},
				{Text: "s", TStart: 4, TEnd: 5, Score: 1.00},
				{Text: "s", TStart: 5, TEnd: 6, Score: 1.00},
			},
			wantText:  "Iss",
			wantShift: true,
		},
		{
			name: "leading_star_glyph",
			chars: []ctcChar{
				{Text: "☆", TStart: 0, TEnd: 1, Score: 0.99},
				{Text: "S", TStart: 4, TEnd: 5, Score: 1.00},
				{Text: "t", TStart: 5, TEnd: 6, Score: 1.00},
				{Text: "a", TStart: 6, TEnd: 7, Score: 1.00},
				{Text: "r", TStart: 7, TEnd: 8, Score: 1.00},
			},
			wantText:  "Star",
			wantShift: true,
		},
		{
			name: "trailing_beaker_delta",
			chars: []ctcChar{
				{Text: "F", TStart: 0, TEnd: 1, Score: 1.00},
				{Text: "e", TStart: 1, TEnd: 2, Score: 1.00},
				{Text: "t", TStart: 2, TEnd: 3, Score: 1.00},
				{Text: " ", TStart: 4, TEnd: 5, Score: 0.93},
				{Text: "∆", TStart: 5, TEnd: 6, Score: 0.35},
			},
			wantText:  "Fet",
			wantShift: false,
		},
		{
			name: "real_high_conf_count_preserved",
			chars: []ctcChar{
				{Text: "4", TStart: 0, TEnd: 1, Score: 1.00},
				{Text: "8", TStart: 1, TEnd: 2, Score: 1.00},
				{Text: " ", TStart: 3, TEnd: 4, Score: 1.00},
				{Text: "p", TStart: 4, TEnd: 5, Score: 1.00},
				{Text: "t", TStart: 5, TEnd: 6, Score: 1.00},
				{Text: "s", TStart: 6, TEnd: 7, Score: 1.00},
			},
			wantText:  "48 pts",
			wantShift: false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			words := ctcSpansToWords(box, 16, 400, 200, 104, 104, 10, tc.chars)
			lines := GroupWordsIntoLines(words)
			if len(lines) != 1 || lines[0].Text != tc.wantText {
				t.Fatalf("got lines %+v, want %q", lines, tc.wantText)
			}
			if tc.wantShift && words[0].Rect.Min.X <= 10 {
				t.Fatalf("expected pruned icon to shift word Min.X right past icon, got rect=%v", words[0].Rect)
			}
		})
	}
}

func TestCleanTranslateBlockText(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"<> Code", "Code"},
		{")Issues", "Issues"},
		{"☆Star 139k", "Star 139k"},
		{"① Theme", "Theme"},
		{"￥ Hacker News", "Hacker News"},
		{"Window.fetchLater() ∆", "Window.fetchLater()"},
		{"Actions田Projects", "Actions Projects"},
		{"克master", "master"},
		{"Q Search Wikipedia", "Search Wikipedia"},
		{"Q Type ⑦ to search", "Type to search"},
		{"A English (US)", "English (US)"},
		{"O Dark", "Dark"},
		{"HTML 丷 CSS", "HTML CSS"},
		// Must preserve real numbers, prices, numbered lists, math, and Chinese prose!
		{"7. Beating Neural Nets with Code", "7. Beating Neural Nets with Code"},
		{"486 points by amarlearning 7 hours ago", "486 points by amarlearning 7 hours ago"},
		{"￥99 优惠券", "￥99 优惠券"},
		{"开启 Direct3D 11 硬件加速", "开启 Direct3D 11 硬件加速"},
		{"在GitHub上发布", "在GitHub上发布"},
		{"用PostgreSQL", "用PostgreSQL"},
		{"Δx = 12.5", "Δx = 12.5"},
		// Pure icon blocks reduce cleanly to empty string.
		{"☆", ""},
		{"①", ""},
		{"<>", ""},
	}
	for _, tc := range cases {
		if got := CleanTranslateBlockText(tc.in); got != tc.want {
			t.Errorf("CleanTranslateBlockText(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}

	// Sanity check: list-item number spacing works through GroupWordsIntoLines.
	lines := GroupWordsIntoLines([]winapi.OCRWord{
		{Text: "7.", Rect: image.Rect(10, 10, 24, 34)},
		{Text: "Beating", Rect: image.Rect(29, 10, 82, 34)},
	})
	if len(lines) != 1 || lines[0].Text != "7. Beating" {
		t.Fatalf("numbered list spacing failed: %+v", lines)
	}
}
