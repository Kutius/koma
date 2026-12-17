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

func TestLoupeLiveLeaderLineRendersTrueDiagonalAndAxes(t *testing.T) {
	col := ui.Hex("#DA353B")
	cases := []struct {
		name      string
		loupeRect bool
		target    PointF
		lensStart PointF
		lensEnd   PointF
	}{
		{
			name:      "diagonal_circle",
			loupeRect: false,
			target:    PointF{X: 60, Y: 60},
			lensStart: PointF{X: 180, Y: 140},
			lensEnd:   PointF{X: 260, Y: 220},
		},
		{
			name:      "diagonal_rounded_rect",
			loupeRect: true,
			target:    PointF{X: 60, Y: 180},
			lensStart: PointF{X: 180, Y: 30},
			lensEnd:   PointF{X: 260, Y: 110},
		},
		{
			name:      "horizontal",
			loupeRect: false,
			target:    PointF{X: 50, Y: 120},
			lensStart: PointF{X: 180, Y: 80},
			lensEnd:   PointF{X: 260, Y: 160},
		},
		{
			name:      "vertical",
			loupeRect: true,
			target:    PointF{X: 160, Y: 40},
			lensStart: PointF{X: 120, Y: 150},
			lensEnd:   PointF{X: 200, Y: 230},
		},
	}

	hasRed := func(img *image.RGBA, cx, cy int) bool {
		for dy := -2; dy <= 2; dy++ {
			for dx := -2; dx <= 2; dx++ {
				c := img.RGBAAt(cx+dx, cy+dy)
				if c.R > 160 && c.R > c.G+60 && c.R > c.B+60 {
					return true
				}
			}
		}
		return false
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ann := Annotation{
				ID:             1,
				Kind:           ToolLoupe,
				Start:          tc.lensStart,
				End:            tc.lensEnd,
				Color:          col,
				LoupeZoom:      2.0,
				LoupeRect:      tc.loupeRect,
				HasLoupeTarget: true,
				LoupeTarget:    tc.target,
			}
			minX, minY, maxX, maxY := ann.Bounds()
			x0, y0, x1, y1, ok := loupeLeaderSegment(minX, minY, maxX, maxY, tc.target.X, tc.target.Y, 2.0, tc.loupeRect)
			if !ok {
				t.Fatalf("expected valid leader segment for %s", tc.name)
			}

			tt := ui.NewTesterWith(func(c *ui.Context) {
				c.Root().Background(ui.Hex("#141820"))
				ui.Box(c).Fill().Draw(func(p *ui.Painter, _ ui.Rect) {
					DrawAnnotationLive(p, ann, 0, 0, 1.0, false, false)
				})
			}, 320, 260, ui.TesterOptions{
				Preferences: ui.Preferences{ReduceMotion: true, ReduceTransparency: true},
			})
			tt.Frame()
			img := tt.Image()

			midX := int(math.Round(float64((x0 + x1) * 0.5)))
			midY := int(math.Round(float64((y0 + y1) * 0.5)))
			if !hasRed(img, midX, midY) {
				t.Fatalf("expected leader line stroke at midpoint (%d,%d) for segment (%.1f,%.1f)->(%.1f,%.1f), pixel=%+v",
					midX, midY, x0, y0, x1, y1, img.RGBAAt(midX, midY))
			}

			// For diagonal cases, ensure the leader did NOT collapse into a horizontal/vertical axis bar (Painter.Line bug).
			if math.Abs(float64(x1-x0)) > 24 && math.Abs(float64(y1-y0)) > 24 {
				bugX := midX
				bugY := int(math.Round(float64(min(y0, y1))))
				if hasRed(img, bugX, bugY) {
					t.Fatalf("detected collapsed horizontal axis line at (%d,%d) instead of true diagonal", bugX, bugY)
				}
				bugX2 := int(math.Round(float64(min(x0, x1))))
				bugY2 := midY
				if hasRed(img, bugX2, bugY2) {
					t.Fatalf("detected collapsed vertical axis line at (%d,%d) instead of true diagonal", bugX2, bugY2)
				}
			}

			// For diagonal rounded-rect loupe, verify endpoints sit on the rounded perimeter rather than floating at sharp corners.
			if tc.loupeRect && math.Abs(float64(x1-x0)) > 24 && math.Abs(float64(y1-y0)) > 24 {
				lcx, lcy := (minX+maxX)*0.5, (minY+maxY)*0.5
				rx, ry := (maxX-minX)*0.5, (maxY-minY)*0.5
				cr := loupeCornerRadius(maxX-minX, maxY-minY, true)
				dx := float64(math.Abs(float64(x1-lcx))) - float64(rx-cr)
				dy := float64(math.Abs(float64(y1-lcy))) - float64(ry-cr)
				if dx > 0 && dy > 0 {
					gotR := math.Hypot(dx, dy)
					if math.Abs(gotR-float64(cr)) > 0.6 {
						t.Fatalf("rounded-rect leader endpoint does not touch corner arc: dist=%.2f want=%.2f", gotR, cr)
					}
				}
			}
		})
	}
}
