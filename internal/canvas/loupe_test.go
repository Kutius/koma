package canvas

import (
	"image"
	"image/color"
	"math"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
)

func TestLoupeDetachedMagnificationAndRenderComposite(t *testing.T) {
	// Dark slate image with a bright coral 12x12 patch centered at (60, 60)
	base := image.NewRGBA(image.Rect(0, 0, 300, 200))
	for y := 0; y < 200; y++ {
		for x := 0; x < 300; x++ {
			col := color.RGBA{R: 20, G: 24, B: 32, A: 255}
			if x >= 54 && x < 66 && y >= 54 && y < 66 {
				col = color.RGBA{R: 240, G: 60, B: 50, A: 255}
			}
			base.SetRGBA(x, y, col)
		}
	}

	loupe := Annotation{
		ID:             1,
		Kind:           ToolLoupe,
		Start:          PointF{X: 170, Y: 60},
		End:            PointF{X: 250, Y: 140}, // 80x80 circle centered at (210, 100)
		Color:          ui.Hex("#1E62F0"),
		LoupeZoom:      3.0,
		LoupeRect:      false,
		LoupePixelated: true,
		HasLoupeTarget: true,
		LoupeTarget:    PointF{X: 60, Y: 60},
	}

	if !HasRasterAnnotations([]Annotation{loupe}) {
		t.Fatalf("expected HasRasterAnnotations to be true for ToolLoupe")
	}

	out := RenderComposite(base, []Annotation{loupe})
	// Center of lens (210, 100) should now contain the magnified coral patch from (60, 60)!
	c := out.RGBAAt(210, 100)
	if c.R < 200 || c.G > 90 || c.B > 90 {
		t.Fatalf("expected magnified coral pixel at lens center (210,100), got %+v", c)
	}
	// Far corner outside the lens must remain untouched dark slate
	bg := out.RGBAAt(10, 10)
	if bg.R != 20 || bg.G != 24 || bg.B != 32 {
		t.Fatalf("expected untouched exterior pixel at (10,10), got %+v", bg)
	}
}

func TestLoupeTargetHandleDetachAndSnapBack(t *testing.T) {
	loupe := Annotation{
		ID:        1,
		Kind:      ToolLoupe,
		Start:     PointF{X: 100, Y: 100},
		End:       PointF{X: 180, Y: 180}, // center (140, 140)
		LoupeZoom: 2.0,
	}

	if hk := HitTestAnnotationHandle(loupe, 140, 140, 8); hk != HandleLoupeTarget {
		t.Fatalf("expected HandleLoupeTarget at lens center (140,140), got %v", hk)
	}

	detached := ApplyHandleDrag(loupe, HandleLoupeTarget, 60, 70, false, false)
	if !detached.HasLoupeTarget || math.Abs(float64(detached.LoupeTarget.X-60)) > 0.5 || math.Abs(float64(detached.LoupeTarget.Y-70)) > 0.5 {
		t.Fatalf("expected detached target at (60,70), got Has=%v Target=%+v", detached.HasLoupeTarget, detached.LoupeTarget)
	}

	// Dragging target back within 10px of lens center snaps back to in-place loupe
	snapped := ApplyHandleDrag(detached, HandleLoupeTarget, 143, 142, false, false)
	if snapped.HasLoupeTarget {
		t.Fatalf("expected target dragged near lens center to snap back to in-place mode")
	}
}

func TestLoupeZeroAlphaExportUsesWhiteFallback(t *testing.T) {
	if got := loupeAccentColor(ui.Color{}); got != ui.Hex("#FFFFFF") {
		t.Fatalf("loupeAccentColor(zero) = %+v, want #FFFFFF", got)
	}

	loupe := Annotation{
		ID:             2,
		Kind:           ToolLoupe,
		Start:          PointF{X: 140, Y: 40},
		End:            PointF{X: 220, Y: 120},
		Color:          ui.Color{}, // zero alpha must fall back to #FFFFFF in both live and SVG export
		LoupeZoom:      2.0,
		LoupeRect:      true,
		HasLoupeTarget: true,
		LoupeTarget:    PointF{X: 60, Y: 60},
	}

	svg := strings.ToLower(string(buildAnnotationsSVG(300, 200, []Annotation{loupe})))
	if !strings.Contains(svg, `stroke="#ffffff"`) {
		t.Fatalf("expected zero-alpha loupe SVG to use #ffffff fallback stroke, got: %s", svg)
	}
	if strings.Contains(svg, `stroke="#000000"`) {
		t.Fatalf("zero-alpha loupe SVG must not emit #000000 stroke, got: %s", svg)
	}

	// Also exercise rounded-rect loupe raster path (roundedRectSDF reuse) end-to-end.
	base := image.NewRGBA(image.Rect(0, 0, 300, 200))
	for y := 0; y < 200; y++ {
		for x := 0; x < 300; x++ {
			col := color.RGBA{R: 24, G: 28, B: 36, A: 255}
			if x >= 50 && x < 70 && y >= 50 && y < 70 {
				col = color.RGBA{R: 50, G: 210, B: 110, A: 255}
			}
			base.SetRGBA(x, y, col)
		}
	}
	out := RenderComposite(base, []Annotation{loupe})
	center := out.RGBAAt(180, 80)
	if center.G < 180 || center.R > 90 {
		t.Fatalf("expected magnified green patch inside rounded-rect loupe center, got %+v", center)
	}
}
