package canvas

import (
	"image"
	"image/color"
	"testing"
)

func makeStripTestFrame(w, h int, col color.RGBA, caption string) StripFrame {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	fillSolidRGBA(img, col)
	return StripFrame{Image: img, Caption: caption}
}

func TestResolveStripLayoutHeuristics(t *testing.T) {
	twoNormal := []StripFrame{
		makeStripTestFrame(400, 300, color.RGBA{R: 30, G: 90, B: 200, A: 255}, "A"),
		makeStripTestFrame(420, 300, color.RGBA{R: 200, G: 90, B: 30, A: 255}, "B"),
	}
	if got := ResolveStripLayout(StripLayoutAuto, twoNormal); got != StripLayoutHorizontal {
		t.Fatalf("2 normal frames auto layout = %q, want horizontal", got)
	}

	twoWide := []StripFrame{
		makeStripTestFrame(900, 260, color.RGBA{R: 30, G: 90, B: 200, A: 255}, "A"),
		makeStripTestFrame(900, 260, color.RGBA{R: 200, G: 90, B: 30, A: 255}, "B"),
	}
	if got := ResolveStripLayout(StripLayoutAuto, twoWide); got != StripLayoutVertical {
		t.Fatalf("2 wide frames auto layout = %q, want vertical", got)
	}

	four := append(append([]StripFrame(nil), twoNormal...), twoNormal...)
	if got := ResolveStripLayout(StripLayoutAuto, four); got != StripLayoutGrid2x2 {
		t.Fatalf("4 frames auto layout = %q, want grid2x2", got)
	}
}

func TestComposeStripLayoutsHiDPIAndDownsampling(t *testing.T) {
	frames := []StripFrame{
		makeStripTestFrame(1600, 1000, color.RGBA{R: 24, G: 112, B: 240, A: 255}, "VS Code"),
		makeStripTestFrame(1600, 1000, color.RGBA{R: 255, G: 255, B: 255, A: 255}, "Chrome"),
		makeStripTestFrame(1200, 900, color.RGBA{R: 245, G: 158, B: 11, A: 255}, "Terminal"),
		makeStripTestFrame(1440, 900, color.RGBA{R: 239, G: 68, B: 68, A: 255}, "Figma"),
	}

	for _, layout := range StripLayoutOrder {
		for _, dark := range []bool{false, true} {
			opts := DefaultStripOptions(dark)
			opts.Layout = layout
			opts.ShowCaptions = true
			opts.Scale = 2.0
			out := ComposeStrip(frames, opts)
			if out == nil {
				t.Fatalf("ComposeStrip(%q, dark=%v) returned nil", layout, dark)
			}
			b := out.Bounds()
			if b.Dx() < 200 || b.Dy() < 150 || b.Dx() > 3840 || b.Dy() > 3840 {
				t.Fatalf("ComposeStrip(%q, dark=%v) unexpected bounds %v", layout, dark, b)
			}
			if corner := out.RGBAAt(0, 0); corner.A != 255 {
				t.Fatalf("ComposeStrip(%q, dark=%v) expected opaque mat corner, got alpha=%d", layout, dark, corner.A)
			}
		}
	}
}
