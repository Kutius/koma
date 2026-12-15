package winapi

import (
	"errors"
	"image"
	"image/color"
	"runtime"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
)

func TestCleanOCRLine(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"你 好 世 界", "你好世界"},
		{"Hello World", "Hello World"},
		{"Koma 截 图 工 具 v0.3", "Koma 截图工具 v0.3"},
		{"  第 一 行 ， 第 二 句 。 ", "第一行，第二句。"},
		{"", ""},
	}
	for _, tc := range cases {
		if got := CleanOCRLine(tc.in); got != tc.want {
			t.Errorf("CleanOCRLine(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestWindowsNativeOCREndToEnd(t *testing.T) {
	if runtime.GOOS != "windows" && runtime.GOOS != "darwin" {
		t.Skip("Native OS OCR test only runs on Windows or macOS")
	}

	// Render crisp high-contrast black text on white background via MyGo's SVG rasterizer.
	svg := `<svg xmlns="http://www.w3.org/2000/svg" width="520" height="160" viewBox="0 0 520 160">
		<rect width="520" height="160" fill="#ffffff"/>
		<text x="36" y="72" fill="#111111" font-family="Segoe UI, Arial, sans-serif" font-size="40" font-weight="700">KOMA 2026</text>
		<text x="36" y="128" fill="#111111" font-family="Segoe UI, Arial, sans-serif" font-size="34" font-weight="600">HELLO WORLD</text>
	</svg>`
	parsed, err := ui.ParseSVG([]byte(svg))
	if err != nil {
		t.Fatalf("ParseSVG failed: %v", err)
	}
	img := parsed.Image(520, 160, color.White)
	if img == nil {
		t.Fatalf("SVG rasterized nil image")
	}

	res, err := RecognizeText(img)
	if errors.Is(err, ErrOCRNoLanguage) {
		t.Skipf("skipping live OCR assertion (no OCR language pack installed): %v", err)
	}
	if err != nil {
		t.Fatalf("RecognizeText failed: %v", err)
	}
	upper := strings.ToUpper(res.Text)
	t.Logf("Native Windows OCR output (%d lines): %q", len(res.Lines), res.Text)
	if !strings.Contains(upper, "KOMA") && !strings.Contains(upper, "HELLO") {
		t.Fatalf("expected OCR output to contain KOMA or HELLO, got %q", res.Text)
	}
	if len(res.Lines) < 2 {
		t.Fatalf("expected at least 2 recognized lines, got %d (%q)", len(res.Lines), res.Text)
	}
	if len(res.Words) < 2 {
		t.Fatalf("expected OCR word bounding boxes, got %d words", len(res.Words))
	}
	for _, wd := range res.Words {
		if wd.Rect.Empty() || !wd.Rect.In(img.Bounds()) {
			t.Fatalf("word %q has invalid rect %v outside %v", wd.Text, wd.Rect, img.Bounds())
		}
	}

	// Dark background UI screenshot (auto-inverted + 2x bilinear upscaled + padded).
	darkSVG := `<svg xmlns="http://www.w3.org/2000/svg" width="480" height="120" viewBox="0 0 480 120">
		<rect width="480" height="120" fill="#18181b"/>
		<text x="28" y="72" fill="#f4f4f5" font-family="Segoe UI, Arial, sans-serif" font-size="34" font-weight="600">DARK MODE OCR</text>
	</svg>`
	darkParsed, err := ui.ParseSVG([]byte(darkSVG))
	if err != nil {
		t.Fatalf("ParseSVG dark failed: %v", err)
	}
	darkImg := darkParsed.Image(480, 120, color.RGBA{0x18, 0x18, 0x1b, 0xff})
	darkRes, err := RecognizeText(darkImg)
	if err != nil {
		t.Fatalf("RecognizeText(dark) failed: %v", err)
	}
	t.Logf("Native Windows OCR Dark output: %q", darkRes.Text)
	if !strings.Contains(strings.ToUpper(darkRes.Text), "DARK") && !strings.Contains(strings.ToUpper(darkRes.Text), "MODE") {
		t.Fatalf("expected dark-mode OCR to recognize DARK or MODE, got %q", darkRes.Text)
	}
}

func TestRecognizeTextRejectsTinyOrNil(t *testing.T) {
	if _, err := RecognizeText(nil); err == nil {
		t.Fatalf("expected error for nil image")
	}
	tiny := image.NewRGBA(image.Rect(0, 0, 1, 1))
	if _, err := RecognizeText(tiny); err == nil {
		t.Fatalf("expected error for 1x1 image")
	}
}
