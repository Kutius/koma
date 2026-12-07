package app

import (
	"image"
	"math"
	"testing"

	"koma/internal/canvas"
	"koma/internal/winapi"
)

func TestPhase4ExtractActionableURL(t *testing.T) {
	cases := []struct {
		in   string
		want string
		ok   bool
	}{
		{"https://github.com/Kutius/koma", "https://github.com/Kutius/koma", true},
		{"www.example.com/docs.", "https://www.example.com/docs", true},
		{"http://localhost:8080/health", "http://localhost:8080/health", true},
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
	img := makePhase1TestImage(640, 360)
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

func TestPhase4Studio8WayPrecisionCropResizeAndMove(t *testing.T) {
	a := New()
	img := makePhase1TestImage(800, 500)
	a.editor.LoadImage(img, "crop-test")
	a.editor.selectTool(canvas.ToolCrop)

	tt := newFastUITester(a.editor.View, 1000, 700)
	tt.Frame()

	imgToView := func(ix, iy float32) (float32, float32) {
		return a.editor.panX + ix*a.editor.zoom, a.editor.panY + iy*a.editor.zoom
	}

	// 1. Draw initial crop box (100,100)-(300,250)
	x0, y0 := imgToView(100, 100)
	x1, y1 := imgToView(300, 250)
	dragPoints(tt, x0, y0, x1, y1)
	if !a.editor.hasCrop {
		t.Fatalf("expected crop box to be active")
	}

	// 2. Drag SE handle from (300,250) -> (420,330)
	nx, ny := imgToView(420, 330)
	dragPoints(tt, x1, y1, nx, ny)
	if math.Abs(float64(a.editor.cropX1-420)) > 4 || math.Abs(float64(a.editor.cropY1-330)) > 4 {
		t.Fatalf("expected SE crop handle resize to ~(420,330), got (%.1f,%.1f)", a.editor.cropX1, a.editor.cropY1)
	}

	// 3. Drag inside crop box from (250,200) -> (310,240) to move crop box (+60,+40)
	mx0, my0 := imgToView(250, 200)
	mx1, my1 := imgToView(310, 240)
	dragPoints(tt, mx0, my0, mx1, my1)
	if math.Abs(float64(a.editor.cropX0-160)) > 5 || math.Abs(float64(a.editor.cropY0-140)) > 5 {
		t.Fatalf("expected crop move to ~(160,140), got (%.1f,%.1f)", a.editor.cropX0, a.editor.cropY0)
	}
}
