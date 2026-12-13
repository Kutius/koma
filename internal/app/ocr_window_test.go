package app

import (
	"image"
	"testing"

	"koma/internal/canvas"
	"koma/internal/winapi"
)

func TestOCRResultWindowHeadless(t *testing.T) {
	a := New()
	a.SetOCRDataDir(t.TempDir())
	view := NewTestOCRView(a, "Koma 截图工具\n一帧清光，恰如其分。", 2)
	tt := newFastUITester(view, 480, 380)
	if !tt.HasText("文字识别") || !tt.HasText("复制并关闭") {
		t.Fatalf("expected OCR card header and CTA, got texts: %q", tt.Texts())
	}
	if !tt.HasText("系统原生") {
		t.Fatalf("expected OCR engine badge in result header, got texts: %q", tt.Texts())
	}
	if _, ok := tt.Find("仅复制"); !ok {
		t.Fatalf("expected 仅复制 button in OCR result window")
	}
	if _, ok := tt.Find("关闭"); !ok {
		t.Fatalf("expected 关闭 button in OCR result window")
	}
	// Clicking inside the TextArea must remain editable even though the outer
	// ocr-card is a DragWindow handle (rune count badge increases from 20 to 21).
	if !tt.HasText("2 行 · 20 字") {
		t.Fatalf("expected initial OCR rune count badge '2 行 · 20 字', got texts: %q", tt.Texts())
	}
	tt.ClickAt(200, 140)
	tt.Type("!")
	if !tt.HasText("2 行 · 21 字") {
		t.Fatalf("expected OCR textarea to stay editable inside DragWindow card (21 chars), got texts: %q", tt.Texts())
	}
}

func TestPhase4ExtractActionableURL(t *testing.T) {
	cases := []struct {
		in   string
		want string
		ok   bool
	}{
		{"https://github.com/Kutius/koma", "https://github.com/Kutius/koma", true},
		{"www.example.com/docs.", "https://www.example.com/docs", true},
		{"http://localhost:8080/health", "http://localhost:8080/health", true},
		{"https:///", "", false},
		{"http://:8080/health", "", false},
		{"https://bad%zz.example.com", "", false},
		{"javascript:alert(1)", "", false},
		{"file:///C:/Windows/win.ini", "", false},
		{"not a url", "", false},
		{"https://a.com https://b.com", "", false},
	}
	for _, tc := range cases {
		got, ok := ExtractActionableURL(tc.in)
		if ok != tc.ok || got != tc.want {
			t.Errorf("ExtractActionableURL(%q) = (%q, %v), want (%q, %v)", tc.in, got, ok, tc.want, tc.ok)
		}
	}
}

func TestPhase4LiveTextSelectionOneClickRedact(t *testing.T) {
	a := New()
	img := makeTwoToneTestImage(640, 360)
	a.editor.LoadImage(img, "redact-link")
	a.editor.ApplyLiveOCRResultForTest(winapi.OCRResult{
		Text: "Token sk-secret-123",
		Words: []winapi.OCRWord{
			{Text: "Token", Rect: image.Rect(40, 60, 110, 86)},
			{Text: "sk-secret-123", Rect: image.Rect(124, 60, 280, 86)},
		},
	})
	// Select second word "sk-secret-123"
	a.editor.liveOCR.PointerDown(180, 72, 1, 0)
	a.editor.liveOCR.PointerUp(180, 72, 0, false)
	if got := a.editor.LiveOCRSelectedText(); got != "sk-secret-123" {
		t.Fatalf("expected selected token 'sk-secret-123', got %q", got)
	}

	a.editor.redactLiveOCRSelection()
	if a.editor.LiveOCRActive() {
		t.Fatalf("expected redactLiveOCRSelection to exit Live Text mode")
	}
	if a.editor.ActiveTool() != canvas.ToolPixelate {
		t.Fatalf("expected tool to switch to ToolPixelate, got %v", a.editor.ActiveTool())
	}
	anns := a.editor.Annotations()
	if len(anns) != 1 || anns[0].Kind != canvas.ToolPixelate {
		t.Fatalf("expected 1 ToolPixelate redaction block, got %+v", anns)
	}
}

func TestSmartRedactCacheHitMatchesCacheMiss(t *testing.T) {
	a := New()
	img := makeTwoToneTestImage(640, 260)
	rawWords := []winapi.OCRWord{
		{Text: "密码：MyS3cret!Pass", Rect: image.Rect(24, 30, 260, 56)},
		{Text: "API", Rect: image.Rect(24, 80, 62, 106)},
		{Text: "Key:", Rect: image.Rect(68, 80, 114, 106)},
		{Text: "sk-proj-9a8b7c6d5e4f3a2b1c0d9e8f", Rect: image.Rect(122, 80, 480, 106)},
		{Text: "手机号：13800138000", Rect: image.Rect(24, 130, 240, 156)},
	}

	// 1. Studio: cache-miss vs cache-hit (warmed via cacheSmartRedactWords as Live Text does)
	missEd := NewEditorState(a)
	missEd.LoadImage(img, "miss")
	if n := missEd.ApplyOCRWordsForTest(rawWords); n != 3 {
		t.Fatalf("cache-miss expected 3 redactions, got %d: %+v", n, missEd.Annotations())
	}

	hitEd := NewEditorState(a)
	hitEd.LoadImage(img, "hit")
	hitEd.cacheSmartRedactWords(hitEd.baseImg, rawWords, hitEd.baseImg.Bounds())
	msg, ok := hitEd.startSmartRedact(a, hitEd.baseImg, hitEd.baseImg.Bounds(),
		canvas.ToolPixelate, hitEd.mosaicStyle, int(hitEd.blockSize), &hitEd.annotSession,
		"已智能打码 %d 处", "无", nil)
	if !ok {
		t.Fatalf("expected cache-hit startSmartRedact to complete synchronously")
	}
	missAnns, hitAnns := missEd.Annotations(), hitEd.Annotations()
	if len(hitAnns) != len(missAnns) {
		t.Fatalf("cache-hit produced %d redactions (%q), want %d matching cache-miss\nmiss=%+v\nhit=%+v",
			len(hitAnns), msg, len(missAnns), missAnns, hitAnns)
	}
	for i := range missAnns {
		if missAnns[i].Start != hitAnns[i].Start || missAnns[i].End != hitAnns[i].End {
			t.Fatalf("redaction[%d] mismatch: cache-hit (%v..%v) != cache-miss (%v..%v)",
				i, hitAnns[i].Start, hitAnns[i].End, missAnns[i].Start, missAnns[i].End)
		}
	}

	// 2. Overlay (non-zero selection offset): cache-miss vs cache-hit
	ovImg := makeTwoToneTestImage(860, 520)
	missOv := NewTestOverlayView(a, ovImg, canvas.ToolPixelate)
	sel := missOv.pane.selectionPxRect(860, 520)
	if n := missOv.pane.applyAndCache(a, missOv.pane.capture.Image, rawWords, sel,
		canvas.ToolPixelate, missOv.pane.mosaicStyle, int(missOv.pane.blockSize), &missOv.pane.annotSession); n != 3 {
		t.Fatalf("overlay cache-miss expected 3 redactions, got %d", n)
	}

	hitOv := NewTestOverlayView(a, ovImg, canvas.ToolPixelate)
	hitOv.pane.cacheSmartRedactWords(hitOv.pane.capture.Image, rawWords, sel)
	if _, ok := hitOv.pane.startSmartRedact(a, hitOv.pane.capture.Image, sel,
		canvas.ToolPixelate, hitOv.pane.mosaicStyle, int(hitOv.pane.blockSize), &hitOv.pane.annotSession,
		"已智能打码 %d 处", "无", nil); !ok {
		t.Fatalf("expected overlay cache-hit startSmartRedact to complete synchronously")
	}
	if len(hitOv.pane.annotations) != len(missOv.pane.annotations) {
		t.Fatalf("overlay cache-hit produced %d redactions, want %d",
			len(hitOv.pane.annotations), len(missOv.pane.annotations))
	}
	for i := range missOv.pane.annotations {
		a0, a1 := missOv.pane.annotations[i], hitOv.pane.annotations[i]
		if a0.Start != a1.Start || a0.End != a1.End {
			t.Fatalf("overlay redaction[%d] mismatch: cache-hit (%v..%v) != cache-miss (%v..%v)",
				i, a1.Start, a1.End, a0.Start, a0.End)
		}
	}
}
