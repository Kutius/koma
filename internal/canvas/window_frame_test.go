package canvas

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"testing"
)

func solidOpaqueRGBA(w, h int, c color.RGBA) *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.SetRGBA(x, y, c)
		}
	}
	return img
}

func TestRenderCleanWindowRoundedOnly(t *testing.T) {
	src := solidOpaqueRGBA(240, 160, color.RGBA{R: 245, G: 248, B: 252, A: 255})
	out := RenderCleanWindowInPlace(CloneRGBA(src), CleanWindowOptions{
		CornerRadiusPx: 12,
		Shadow:         false,
		Scale:          1.5,
	})
	if out.Bounds().Dx() != 240 || out.Bounds().Dy() != 160 {
		t.Fatalf("rounded-only clean window must preserve exact WxH, got %v", out.Bounds())
	}

	// Extreme corners must be completely transparent (desktop bleed removed).
	for _, pt := range []image.Point{{0, 0}, {239, 0}, {0, 159}, {239, 159}} {
		c := out.RGBAAt(pt.X, pt.Y)
		if c.A != 0 || c.R != 0 || c.G != 0 || c.B != 0 {
			t.Fatalf("expected transparent corner at %v, got %+v", pt, c)
		}
	}
	// Center must remain untouched and opaque.
	center := out.RGBAAt(120, 80)
	if center != (color.RGBA{R: 245, G: 248, B: 252, A: 255}) {
		t.Fatalf("unexpected center pixel: %+v", center)
	}
	// Verify premultiplied invariant and clean PNG encode/decode round-trip.
	assertValidPremultipliedPNG(t, out)
}

func TestRenderCleanWindowWithNaturalShadow(t *testing.T) {
	src := solidOpaqueRGBA(220, 140, color.RGBA{R: 255, G: 255, B: 255, A: 255})
	out := RenderCleanWindowInPlace(src, CleanWindowOptions{
		CornerRadiusPx: 12,
		Shadow:         true,
		Scale:          1.5,
	})
	padX, padTop, padBottom := CleanWindowShadowPadding(1.5)
	if out.Bounds().Dx() != 220+padX*2 || out.Bounds().Dy() != 140+padTop+padBottom {
		t.Fatalf("unexpected shadowed bounds %v", out.Bounds())
	}
	// Outer canvas corner must remain fully transparent.
	if c := out.RGBAAt(0, 0); c.A != 0 {
		t.Fatalf("expected transparent outer corner, got %+v", c)
	}
	// Directly beneath window bottom center should carry soft translucent shadow (0 < A < 140).
	below := out.RGBAAt(padX+110, padTop+140+6)
	if below.A == 0 || below.A >= 140 || below.R != 0 || below.G != 0 || below.B != 0 {
		t.Fatalf("expected soft black shadow beneath window, got %+v", below)
	}
	// Window center must remain crisp opaque white.
	center := out.RGBAAt(padX+110, padTop+70)
	if center != (color.RGBA{R: 255, G: 255, B: 255, A: 255}) {
		t.Fatalf("expected crisp opaque center, got %+v", center)
	}
	assertValidPremultipliedPNG(t, out)
}

func assertValidPremultipliedPNG(t *testing.T, img *image.RGBA) {
	t.Helper()
	for i := 0; i < len(img.Pix); i += 4 {
		r, g, b, a := img.Pix[i], img.Pix[i+1], img.Pix[i+2], img.Pix[i+3]
		if r > a || g > a || b > a {
			t.Fatalf("premultiplied alpha violation at pixel %d: RGBA=(%d,%d,%d,%d)", i/4, r, g, b, a)
		}
	}
	encoded, err := EncodePNG(img)
	if err != nil {
		t.Fatalf("EncodePNG failed: %v", err)
	}
	decoded, err := png.Decode(bytes.NewReader(encoded))
	if err != nil {
		t.Fatalf("png.Decode round-trip failed: %v", err)
	}
	if decoded.Bounds() != img.Bounds() {
		t.Fatalf("decoded bounds mismatch: %v != %v", decoded.Bounds(), img.Bounds())
	}
}

func BenchmarkRenderCleanWindow_1080p_Rounded(b *testing.B) {
	src := solidOpaqueRGBA(1920, 1080, color.RGBA{R: 245, G: 248, B: 252, A: 255})
	opts := CleanWindowOptions{CornerRadiusPx: 12, Shadow: false, Scale: 1.5}
	b.ResetTimer()
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		_ = RenderCleanWindowInPlace(CloneRGBA(src), opts)
	}
}

func BenchmarkRenderCleanWindowInPlace_1080p_Rounded(b *testing.B) {
	src := solidOpaqueRGBA(1920, 1080, color.RGBA{R: 245, G: 248, B: 252, A: 255})
	opts := CleanWindowOptions{CornerRadiusPx: 12, Shadow: false, Scale: 1.5}
	b.ResetTimer()
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		_ = RenderCleanWindowInPlace(src, opts)
	}
}

func TestRenderCleanWindowInPlaceZeroCopyRounded(t *testing.T) {
	src := solidOpaqueRGBA(240, 160, color.RGBA{R: 240, G: 244, B: 250, A: 255})
	out := RenderCleanWindowInPlace(src, CleanWindowOptions{CornerRadiusPx: 12, Shadow: false, Scale: 1.5})
	if out != src {
		t.Fatalf("expected RenderCleanWindowInPlace without shadow to mutate and return src directly")
	}
	if c := out.RGBAAt(0, 0); c.A != 0 {
		t.Fatalf("expected transparent corner pixel, got %+v", c)
	}
	if c := out.RGBAAt(120, 80); c.A != 255 {
		t.Fatalf("expected opaque interior pixel, got %+v", c)
	}
	assertValidPremultipliedPNG(t, out)
}

func BenchmarkRenderCleanWindow_1080p_Shadow(b *testing.B) {
	src := solidOpaqueRGBA(1920, 1080, color.RGBA{R: 245, G: 248, B: 252, A: 255})
	opts := CleanWindowOptions{CornerRadiusPx: 12, Shadow: true, Scale: 1.5}
	b.ResetTimer()
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		_ = RenderCleanWindowInPlace(src, opts)
	}
}
