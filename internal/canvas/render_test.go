package canvas

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"math"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
)

func TestRenderComposite(t *testing.T) {
	base := image.NewRGBA(image.Rect(0, 0, 320, 200))
	for y := 0; y < 200; y++ {
		for x := 0; x < 320; x++ {
			base.SetRGBA(x, y, color.RGBA{uint8(x % 256), uint8(y % 256), 140, 255})
		}
	}

	anns := []Annotation{
		{ID: 1, Kind: ToolPixelate, Start: PointF{10, 10}, End: PointF{80, 60}, BlockSize: 10},
		{ID: 2, Kind: ToolPixelate, MosaicStyle: MosaicBlur, Start: PointF{90, 10}, End: PointF{160, 60}, BlockSize: 8},
		{ID: 3, Kind: ToolArrow, Start: PointF{20, 120}, End: PointF{140, 160}, Color: ui.Hex("#EF4444"), StrokeWidth: 4},
		{ID: 4, Kind: ToolCounter, Start: PointF{200, 100}, Color: ui.Hex("#0EA5E9"), CounterNum: 1},
		{ID: 5, Kind: ToolText, Start: PointF{180, 140}, Color: ui.Hex("#10B981"), Text: "Koma 截图测试", FontSize: 18, Filled: true},
		{ID: 6, Kind: ToolMeasure, Start: PointF{250, 50}, Color: ui.Hex("#F59E0B"), MeasLeft: 210, MeasRight: 290, MeasTop: 20, MeasBottom: 80},
	}

	raw := RenderComposite(base, anns)
	if raw == nil || raw.Bounds().Dx() != 320 || raw.Bounds().Dy() != 200 {
		t.Fatalf("unexpected composite size: %v", raw)
	}

	pngBytes, err := EncodePNG(raw)
	if err != nil || len(pngBytes) < 500 {
		t.Fatalf("EncodePNG failed: err=%v len=%d", err, len(pngBytes))
	}
}

func TestOptimizedBlurAccuracyAndEdges(t *testing.T) {
	// Uniform mid-tone and pure white at max radius (40) must not drift or wrap uint8.
	for _, tc := range []struct {
		name   string
		col    color.RGBA
		radius int
	}{
		{"midtone", color.RGBA{120, 180, 60, 255}, 16},
		{"white_max_radius", color.RGBA{255, 255, 255, 255}, 40},
		{"black_max_radius", color.RGBA{0, 0, 0, 255}, 40},
	} {
		img := image.NewRGBA(image.Rect(0, 0, 128, 96))
		for i := 0; i < len(img.Pix); i += 4 {
			img.Pix[i], img.Pix[i+1], img.Pix[i+2], img.Pix[i+3] = tc.col.R, tc.col.G, tc.col.B, 255
		}
		applyBlur(img, image.Rect(10, 10, 118, 86), tc.radius)
		px := img.RGBAAt(64, 48)
		if absDiffU8(px.R, tc.col.R) > 1 || absDiffU8(px.G, tc.col.G) > 1 || absDiffU8(px.B, tc.col.B) > 1 {
			t.Fatalf("%s: blur drifted to %+v, want ~%+v", tc.name, px, tc.col)
		}
	}

	// Narrow 2x2 region with radius larger than width/height must not panic.
	tiny := image.NewRGBA(image.Rect(0, 0, 16, 16))
	applyBlur(tiny, image.Rect(4, 4, 6, 6), 40)
}

func TestMakeThumbnailExtremeAspectAndSubImage(t *testing.T) {
	// Extreme narrow/tall strip where dw clamps to 1 (sw*scale < 0.5) must not
	// underflow fixed-point weight (256 - fx).
	for _, dims := range [][2]int{{50, 16000}, {16000, 50}} {
		src := image.NewRGBA(image.Rect(0, 0, dims[0], dims[1]))
		for i := 0; i < len(src.Pix); i += 4 {
			src.Pix[i], src.Pix[i+1], src.Pix[i+2], src.Pix[i+3] = 40, 140, 220, 255
		}
		th := MakeThumbnail(src, 240, 150)
		if th == nil {
			t.Fatalf("MakeThumbnail(%dx%d) returned nil", dims[0], dims[1])
		}
		px := th.RGBAAt(0, 0)
		if px.R != 40 || px.G != 140 || px.B != 220 || px.A != 255 {
			t.Fatalf("MakeThumbnail(%dx%d) corrupted uniform pixel: got %+v, want (40,140,220,255)", dims[0], dims[1], px)
		}
	}

	// SubImage with non-zero Rect.Min must work cleanly in CloneRGBA and MakeThumbnail.
	parent := image.NewRGBA(image.Rect(0, 0, 200, 200))
	for y := 0; y < 200; y++ {
		for x := 0; x < 200; x++ {
			c := color.RGBA{10, 20, 30, 255}
			if x >= 60 && x < 180 && y >= 50 && y < 170 {
				c = color.RGBA{200, 100, 50, 255}
			}
			parent.SetRGBA(x, y, c)
		}
	}
	sub := parent.SubImage(image.Rect(60, 50, 180, 170)).(*image.RGBA)
	cloned := CloneRGBA(sub)
	if cloned.Bounds().Dx() != 120 || cloned.Bounds().Dy() != 120 {
		t.Fatalf("CloneRGBA(sub) bounds = %v", cloned.Bounds())
	}
	if px := cloned.RGBAAt(0, 0); px != (color.RGBA{200, 100, 50, 255}) {
		t.Fatalf("CloneRGBA(sub) pixel (0,0) = %+v, want (200,100,50,255)", px)
	}
	th := MakeThumbnail(sub, 40, 40)
	if px := th.RGBAAt(20, 20); px != (color.RGBA{200, 100, 50, 255}) {
		t.Fatalf("MakeThumbnail(sub) pixel = %+v, want (200,100,50,255)", px)
	}
}

func TestApplySpotlightsOver16Intervals(t *testing.T) {
	img := image.NewRGBA(image.Rect(0, 0, 420, 40))
	for i := 0; i < len(img.Pix); i += 4 {
		img.Pix[i], img.Pix[i+1], img.Pix[i+2], img.Pix[i+3] = 200, 200, 200, 255
	}
	// Place 20 distinct spotlights across the same scanline (exceeds 16-slot stack fast path).
	var rects []image.Rectangle
	for i := 0; i < 20; i++ {
		x0 := 5 + i*20
		rects = append(rects, image.Rect(x0, 5, x0+10, 35))
	}
	applySpotlights(img, rects)

	// Spotlight #19 (index 18, x=365..375) must remain undimmed!
	if px := img.RGBAAt(370, 20); px.R != 200 {
		t.Fatalf("spotlight #19 was unexpectedly dimmed: got %+v, want R=200", px)
	}
	// Outside region must be dimmed (~75).
	if px := img.RGBAAt(0, 20); px.R < 70 || px.R > 82 {
		t.Fatalf("exterior dim unexpected: got %+v, want R~75", px)
	}
}

func TestBlendOverExactDiv255(t *testing.T) {
	dst := image.NewRGBA(image.Rect(0, 0, 256, 1))
	src := image.NewRGBA(image.Rect(0, 0, 256, 1))
	for a := 0; a < 256; a++ {
		dst.SetRGBA(a, 0, color.RGBA{180, 120, 60, 255})
		src.SetRGBA(a, 0, color.RGBA{uint8(a / 2), uint8(a / 3), uint8(a / 4), uint8(a)})
	}
	blendOver(dst, src)
	for a := 1; a < 255; a++ {
		inv := uint32(255 - a)
		wantR := min(255, uint32(a/2)+(180*inv)/255)
		wantG := min(255, uint32(a/3)+(120*inv)/255)
		wantB := min(255, uint32(a/4)+(60*inv)/255)
		got := dst.RGBAAt(a, 0)
		if uint32(got.R) != wantR || uint32(got.G) != wantG || uint32(got.B) != wantB {
			t.Fatalf("alpha=%d: got %+v, want (%d,%d,%d)", a, got, wantR, wantG, wantB)
		}
	}
}

func TestModernMosaicStyles(t *testing.T) {
	base := image.NewRGBA(image.Rect(0, 0, 260, 120))
	for y := 0; y < 120; y++ {
		for x := 0; x < 260; x++ {
			// High-contrast stripe pattern simulating crisp text on light UI.
			if (x/3+y/5)%2 == 0 {
				base.SetRGBA(x, y, color.RGBA{245, 247, 250, 255})
			} else {
				base.SetRGBA(x, y, color.RGBA{25, 45, 95, 255})
			}
		}
	}

	anns := []Annotation{
		{ID: 1, Kind: ToolPixelate, MosaicStyle: MosaicCrystal, Start: PointF{10, 14}, End: PointF{84, 52}, BlockSize: 12},
		{ID: 2, Kind: ToolPixelate, MosaicStyle: MosaicPixel, Start: PointF{94, 14}, End: PointF{168, 52}, BlockSize: 12},
		{ID: 3, Kind: ToolPixelate, MosaicStyle: MosaicRedact, Start: PointF{178, 14}, End: PointF{250, 52}, BlockSize: 12},
	}

	out := RenderRasterEffects(base, anns)
	if out == nil {
		t.Fatalf("RenderRasterEffects returned nil")
	}

	// Verify corner anti-aliasing keeps the very corner outside the rounded capsule untouched.
	cornerOrig := base.RGBAAt(178, 14)
	cornerGot := out.RGBAAt(178, 14)
	if cornerGot != cornerOrig {
		t.Fatalf("expected rounded redact corner (178,14) to stay untouched, got %+v vs orig %+v", cornerGot, cornerOrig)
	}

	// Verify redact center is deeply obscured matte charcoal (low luminance, completely destroys pattern).
	centerRedact := out.RGBAAt(214, 33)
	if centerRedact.R > 70 || centerRedact.G > 75 || centerRedact.B > 85 {
		t.Fatalf("expected dark matte redact center on light bg, got %+v", centerRedact)
	}

	// Verify crystal mosaic actually modifies pixels inside its center.
	diffCount := 0
	for y := 20; y < 46; y++ {
		for x := 16; x < 78; x++ {
			if out.RGBAAt(x, y) != base.RGBAAt(x, y) {
				diffCount++
			}
		}
	}
	if diffCount < 200 {
		t.Fatalf("expected crystal mosaic to visibly transform pixels, diffCount=%d", diffCount)
	}
}

func TestAnnotationWCAGContrastInks(t *testing.T) {
	// Every curated swatch in DefaultPalette MUST pass WCAG AA (>= 4.5:1) with ContrastInk.
	for _, sw := range DefaultPalette {
		ink := ContrastInk(sw.Color)
		if cr := ContrastRatio(sw.Color, ink); cr < 4.5 {
			t.Fatalf("DefaultPalette[%s] %+v contrast with %+v = %.2f, want >= 4.5", sw.Name, sw.Color, ink, cr)
		}
	}
	// Bright fills (Amber, Yellow, Emerald, White) MUST choose dark ink (#0F172A) for >= 7:1 contrast!
	brightFills := []ui.Color{
		DefaultPalette[1].Color, // 琥珀
		DefaultPalette[2].Color, // 明黄
		DefaultPalette[3].Color, // 翡翠
		DefaultPalette[7].Color, // 纯白
	}
	for _, bg := range brightFills {
		ink := ContrastInk(bg)
		if ink != ui.Hex("#0F172A") {
			t.Fatalf("bright fill %+v picked ink %+v, want dark ink #0F172A", bg, ink)
		}
		if cr := ContrastRatio(bg, ink); cr < 7.0 {
			t.Fatalf("contrast ratio for bright fill %+v = %.2f, want >= 7.0", bg, cr)
		}
	}
	// Rich/dark fills MUST choose white ink (#FFFFFF)
	richFills := []ui.Color{
		DefaultPalette[0].Color, // 绯红
		DefaultPalette[4].Color, // 晴空
		DefaultPalette[5].Color, // 鸢尾
		DefaultPalette[6].Color, // 玫瑰
		DefaultPalette[8].Color, // 石墨
	}
	for _, bg := range richFills {
		ink := ContrastInk(bg)
		if ink != ui.Hex("#FFFFFF") {
			t.Fatalf("rich fill %+v picked ink %+v, want white ink #FFFFFF", bg, ink)
		}
	}
	// Font size stepping covers full 12..72px range smoothly
	fs := MinFontSize
	steps := 0
	for fs < MaxFontSize && steps < 30 {
		next := StepFontSize(fs, 1)
		if next <= fs {
			t.Fatalf("StepFontSize(%v, +1) did not advance: got %v", fs, next)
		}
		fs = next
		steps++
	}
	if fs != MaxFontSize {
		t.Fatalf("expected StepFontSize to reach %v, ended at %v", MaxFontSize, fs)
	}
}

func TestHitTestTextInsideHollowRect(t *testing.T) {
	anns := []Annotation{
		{ID: 1, Kind: ToolText, Start: PointF{X: 200, Y: 200}, FontSize: 20, Text: "标注文字"},
		{ID: 2, Kind: ToolRect, Start: PointF{X: 100, Y: 100}, End: PointF{X: 400, Y: 350}, StrokeWidth: 3, Filled: false},
	}
	// Clicking text inside an unfilled rect drawn on top must still hit the text!
	if got := HitTestAnnotation(anns, 220, 212, 8); got != 0 {
		t.Fatalf("expected HitTestAnnotation inside hollow rect to hit text (0), got %d", got)
	}
	// Clicking the hollow rect's border still hits the rect!
	if got := HitTestAnnotation(anns, 100, 200, 8); got != 1 {
		t.Fatalf("expected HitTestAnnotation on hollow rect border to hit rect (1), got %d", got)
	}
}

func TestHitTestSmallHollowRectSpotlightAndMeasure(t *testing.T) {
	// 1. Compact hollow rect (32x28) allows grabbing its interior so tiny boxes remain movable.
	smallRect := []Annotation{
		{ID: 1, Kind: ToolRect, Start: PointF{X: 100, Y: 100}, End: PointF{X: 132, Y: 128}, StrokeWidth: 3, Filled: false},
	}
	if got := HitTestAnnotation(smallRect, 116, 114, 10); got != 0 {
		t.Fatalf("expected compact hollow rect center to be hittable, got %d", got)
	}

	// 2. Thick-stroke hollow rect (StrokeWidth=12 -> edgeTol=18) hits outside edge within stroke tolerance.
	thickRect := []Annotation{
		{ID: 2, Kind: ToolRect, Start: PointF{X: 100, Y: 100}, End: PointF{X: 300, Y: 240}, StrokeWidth: 12, Filled: false},
	}
	if got := HitTestAnnotation(thickRect, 85, 160, 10); got != 0 {
		t.Fatalf("expected thick-stroke outer margin to hit rect, got %d", got)
	}

	// 3. Large ToolSpotlight hits on its border but leaves its interior open for inner annotations.
	spot := []Annotation{
		{ID: 3, Kind: ToolSpotlight, Start: PointF{X: 100, Y: 100}, End: PointF{X: 360, Y: 280}},
	}
	if got := HitTestAnnotation(spot, 230, 190, 10); got != -1 {
		t.Fatalf("expected large spotlight interior to remain open, got %d", got)
	}
	if got := HitTestAnnotation(spot, 100, 190, 10); got != 0 {
		t.Fatalf("expected spotlight border to be hittable, got %d", got)
	}

	// 4. ToolMeasure hits its crosshair lines and dimension pill without swallowing unrelated interior quadrants.
	meas := []Annotation{
		{ID: 4, Kind: ToolMeasure, Start: PointF{X: 200, Y: 200}, MeasLeft: 50, MeasRight: 450, MeasTop: 40, MeasBottom: 380},
	}
	if got := HitTestAnnotation(meas, 100, 100, 10); got != -1 {
		t.Fatalf("expected empty quadrant inside ToolMeasure bounds not to hit, got %d", got)
	}
	if got := HitTestAnnotation(meas, 320, 200, 10); got != 0 {
		t.Fatalf("expected horizontal ToolMeasure line to hit, got %d", got)
	}
	if got := HitTestAnnotation(meas, 200, 120, 10); got != 0 {
		t.Fatalf("expected vertical ToolMeasure line to hit, got %d", got)
	}
}

func TestTextPillMetricsAndBoundsConsistency(t *testing.T) {
	cases := []struct {
		name     string
		text     string
		fontSize float32
	}{
		{"single_ascii", "Hello Koma", 20},
		{"single_cjk", "截图高亮标注", 24},
		{"multiline_mixed", "Koma 截图\nSecond line 123\n第三行测试", 18},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			annFilled := Annotation{
				ID:       1,
				Kind:     ToolText,
				Start:    PointF{X: 120, Y: 80},
				Color:    ui.Hex("#007AFF"),
				Text:     tc.text,
				FontSize: tc.fontSize,
				Filled:   true,
			}
			annPlain := annFilled
			annPlain.Filled = false

			m := MeasureTextAnnotation(annFilled)
			lines := strings.Split(annFilled.Text, "\n")
			if len(m.Lines) != len(lines) {
				t.Fatalf("shaped line count = %d, want %d", len(m.Lines), len(lines))
			}

			minX, minY, maxX, maxY := annFilled.Bounds()
			checkNear := func(label string, got, want float32) {
				t.Helper()
				if math.Abs(float64(got-want)) > 1e-3 {
					t.Fatalf("%s: got %.4f, want %.4f", label, got, want)
				}
			}
			checkNear("minX", minX, annFilled.Start.X+m.PillX)
			checkNear("minY", minY, annFilled.Start.Y+m.PillY)
			checkNear("boundsW", maxX-minX, m.PillW)
			checkNear("boundsH", maxY-minY, m.PillH)

			// Pill must wrap optical ink bounds [InkTop, InkBot] symmetrically with PadY.
			checkNear("topPad", m.InkTop-m.PillY, m.PadY)
			checkNear("botPad", (m.PillY+m.PillH)-m.InkBot, m.PadY)

			// Toggling Filled must not shift text origin, bounds, or exported line baselines.
			pMinX, pMinY, pMaxX, pMaxY := annPlain.Bounds()
			checkNear("plainMinX", pMinX, minX)
			checkNear("plainMinY", pMinY, minY)
			checkNear("plainMaxX", pMaxX, maxX)
			checkNear("plainMaxY", pMaxY, maxY)

			svgFilled := string(buildAnnotationsSVG(640, 480, []Annotation{annFilled}))
			svgPlain := string(buildAnnotationsSVG(640, 480, []Annotation{annPlain}))
			wantRect := fmt.Sprintf(`x="%.1f" y="%.1f" width="%.1f" height="%.1f" rx="%.1f"`,
				annFilled.Start.X+m.PillX, annFilled.Start.Y+m.PillY, m.PillW, m.PillH, m.Rad)
			if !strings.Contains(svgFilled, wantRect) {
				t.Fatalf("SVG pill rect missing %s\nsvg=%s", wantRect, svgFilled)
			}
			for i := range lines {
				wantLinePos := fmt.Sprintf(`x="%.1f" y="%.1f"`, annFilled.Start.X, annFilled.Start.Y+m.Lines[i].Baseline)
				if !strings.Contains(svgFilled, wantLinePos) {
					t.Fatalf("filled SVG line %d missing %s\nsvg=%s", i, wantLinePos, svgFilled)
				}
				if !strings.Contains(svgPlain, wantLinePos) {
					t.Fatalf("plain SVG line %d missing %s\nsvg=%s", i, wantLinePos, svgPlain)
				}
			}
		})
	}
}

func TestStepStrokeWidthMatchesSteps(t *testing.T) {
	cur := StrokeWidthSteps[0].Width
	for i := 1; i < len(StrokeWidthSteps); i++ {
		next := StepStrokeWidth(cur, +1)
		if next != StrokeWidthSteps[i].Width {
			t.Fatalf("StepStrokeWidth(%v, +1) = %v, want %v", cur, next, StrokeWidthSteps[i].Width)
		}
		cur = next
	}
	for i := len(StrokeWidthSteps) - 2; i >= 0; i-- {
		prev := StepStrokeWidth(cur, -1)
		if prev != StrokeWidthSteps[i].Width {
			t.Fatalf("StepStrokeWidth(%v, -1) = %v, want %v", cur, prev, StrokeWidthSteps[i].Width)
		}
		cur = prev
	}
}

func TestCornerRadiusLiveAndExportParity(t *testing.T) {
	// 1. ToolRect: sharp vs default micro-rounded (5) vs custom pill CornerRadius (clamped to min(w,h)*0.5)
	rectSharp := Annotation{Kind: ToolRect, Start: PointF{10, 10}, End: PointF{110, 50}, Color: DefaultPalette[4].Color, StrokeWidth: 2, Rounded: false, CornerRadius: 18}
	rectDefault := Annotation{Kind: ToolRect, Start: PointF{10, 10}, End: PointF{110, 50}, Color: DefaultPalette[4].Color, StrokeWidth: 2, Rounded: true}
	rectTiny := Annotation{Kind: ToolRect, Start: PointF{10, 10}, End: PointF{22, 22}, Color: DefaultPalette[4].Color, StrokeWidth: 2, Rounded: true}
	rectPill := Annotation{Kind: ToolRect, Start: PointF{10, 10}, End: PointF{110, 50}, Color: DefaultPalette[4].Color, StrokeWidth: 2, Rounded: true, CornerRadius: 28}
	if got := EffectiveCornerRadius(rectSharp, 100, 40); got != 0 {
		t.Fatalf("unrounded rect radius = %v, want 0", got)
	}
	if got := EffectiveCornerRadius(rectDefault, 100, 40); got != 5 {
		t.Fatalf("default micro-rounded rect radius = %v, want 5", got)
	}
	if got := EffectiveCornerRadius(rectTiny, 12, 12); math.Abs(float64(got-12*0.26)) > 0.01 {
		t.Fatalf("tiny micro-rounded rect radius = %v, want %.2f (tapered, not pill)", got, 12*0.26)
	}
	if got := EffectiveCornerRadius(rectPill, 100, 40); got != 20 {
		t.Fatalf("pill rect radius clamped to min(100,40)*0.5 = %v, want 20", got)
	}

	svgPill := string(buildAnnotationsSVG(200, 100, []Annotation{rectPill}))
	if !strings.Contains(svgPill, `rx="20.0"`) {
		t.Fatalf("expected SVG rect pill radius rx=\"20.0\", got %s", svgPill)
	}
	svgSharp := string(buildAnnotationsSVG(200, 100, []Annotation{rectSharp}))
	if !strings.Contains(svgSharp, `rx="0.0"`) {
		t.Fatalf("expected SVG unrounded rect rx=\"0.0\", got %s", svgSharp)
	}

	// 2. ToolSpotlight: custom pill CornerRadius dims corner exterior pixels while keeping interior lit
	spot := Annotation{Kind: ToolSpotlight, Start: PointF{20, 20}, End: PointF{140, 60}, CornerRadius: 20}
	if got := EffectiveCornerRadius(spot, 120, 40); got != 20 {
		t.Fatalf("spotlight CornerRadius = %v, want 20", got)
	}
	svgSpot := string(buildAnnotationsSVG(200, 100, []Annotation{spot}))
	if !strings.Contains(svgSpot, `rx="20.0"`) {
		t.Fatalf("expected SVG spotlight rx=\"20.0\", got %s", svgSpot)
	}
	base := image.NewRGBA(image.Rect(0, 0, 200, 100))
	for i := 0; i < len(base.Pix); i += 4 {
		base.Pix[i], base.Pix[i+1], base.Pix[i+2], base.Pix[i+3] = 240, 240, 240, 255
	}
	out := RenderRasterEffects(base, []Annotation{spot})
	if px := out.RGBAAt(80, 40); px.R != 240 {
		t.Fatalf("spotlight center pixel should stay undimmed (240), got %+v", px)
	}
	// Outer corner (21, 21) is inside bounding rect [20,140]x[20,60] but outside r=20 pill arc -> must be dimmed!
	if px := out.RGBAAt(21, 21); px.R >= 120 {
		t.Fatalf("pixel outside rounded spotlight pill corner (21,21) must be dimmed, got %+v", px)
	}
}

func TestEncodePNGWithScaleRetinaPhysChunk(t *testing.T) {
	img := image.NewRGBA(image.Rect(0, 0, 32, 24))
	img.SetRGBA(5, 6, color.RGBA{12, 128, 240, 255})

	// 1x, NaN, and Inf scales must not inject a pHYs chunk.
	for _, sc := range []float64{0, 1.0, 1.04, math.NaN(), math.Inf(1)} {
		raw, err := EncodePNGWithScale(img, sc)
		if err != nil {
			t.Fatalf("EncodePNGWithScale(%v) failed: %v", sc, err)
		}
		if bytes.Contains(raw, []byte("pHYs")) {
			t.Fatalf("did not expect pHYs chunk for scale=%v", sc)
		}
		if got := ReadPNGScale(raw); got != 1.0 {
			t.Fatalf("ReadPNGScale(scale=%v) = %v, want 1.0", sc, got)
		}
	}

	// Explicit DPI round-trip across macOS (144 DPI = 2x@72) and Windows (120/144/192 DPI = 1.25x/1.5x/2x@96).
	for _, tc := range []struct {
		dpi     float64
		wantPPU uint32
	}{
		{120.0, 4724},
		{144.0, 5669},
		{192.0, 7559},
	} {
		b, err := EncodePNGWithDPI(img, tc.dpi)
		if err != nil {
			t.Fatalf("EncodePNGWithDPI(%v) failed: %v", tc.dpi, err)
		}
		idx := bytes.Index(b, []byte("pHYs"))
		if idx < 4 || idx+13 > len(b) {
			t.Fatalf("expected pHYs chunk for dpi=%v", tc.dpi)
		}
		xPPU := binary.BigEndian.Uint32(b[idx+4 : idx+8])
		yPPU := binary.BigEndian.Uint32(b[idx+8 : idx+12])
		unit := b[idx+12]
		if xPPU != tc.wantPPU || yPPU != tc.wantPPU || unit != 1 {
			t.Fatalf("dpi=%v pHYs=(%d,%d,unit=%d), want (%d,%d,unit=1)", tc.dpi, xPPU, yPPU, unit, tc.wantPPU, tc.wantPPU)
		}
		if gotDPI := ReadPNGDPI(b); math.Abs(gotDPI-tc.dpi) > 0.1 {
			t.Fatalf("ReadPNGDPI(dpi=%v) = %.3f", tc.dpi, gotDPI)
		}
		decoded, err := png.Decode(bytes.NewReader(b))
		if err != nil {
			t.Fatalf("png.Decode failed for dpi=%v: %v", tc.dpi, err)
		}
		r, g, bl, a := decoded.At(5, 6).RGBA()
		if uint8(r>>8) != 12 || uint8(g>>8) != 128 || uint8(bl>>8) != 240 || uint8(a>>8) != 255 {
			t.Fatalf("decoded pixel mismatch: (%d,%d,%d,%d)", r>>8, g>>8, bl>>8, a>>8)
		}
	}

	// Platform-relative EncodePNGWithScale -> ReadPNGScale round-trip and upper clamp.
	for _, sc := range []float64{1.25, 1.5, 2.0} {
		b, err := EncodePNGWithScale(img, sc)
		if err != nil {
			t.Fatalf("EncodePNGWithScale(%v) failed: %v", sc, err)
		}
		if got := ReadPNGScale(b); math.Abs(got-sc) > 0.02 {
			t.Fatalf("ReadPNGScale(EncodePNGWithScale(%v)) = %.3f", sc, got)
		}
	}
	clamped, err := EncodePNGWithScale(img, 100.0)
	if err != nil {
		t.Fatalf("EncodePNGWithScale(100) failed: %v", err)
	}
	if got := ReadPNGScale(clamped); math.Abs(got-8.0) > 0.02 {
		t.Fatalf("expected extreme scale clamped to 8.0, got %.3f", got)
	}
}

func TestLiveAndExportTextRenderingZeroShiftOnFillToggle(t *testing.T) {
	annPlain := Annotation{
		ID:       1,
		Kind:     ToolText,
		Start:    PointF{X: 60, Y: 70},
		Color:    ui.Hex("#111827"),
		Text:     "Koma 标注 123\n第二行对齐",
		FontSize: 22,
		Filled:   false,
	}
	annFilled := annPlain
	annFilled.Filled = true
	annFilled.Color = ui.Hex("#1D4ED8") // white ContrastInk on blue pill

	m := MeasureTextAnnotation(annPlain)

	renderLive := func(ann Annotation) *image.RGBA {
		tt := ui.NewTesterWith(func(c *ui.Context) {
			ui.Box(c).Fill().Background(ui.Hex("#808080")).Draw(func(p *ui.Painter, _ ui.Rect) {
				DrawAnnotationLive(p, ann, 0, 0, 1.0, false, false)
			})
		}, 360, 220, ui.TesterOptions{
			Preferences: ui.Preferences{ReduceMotion: true, ReduceTransparency: true},
		})
		tt.Frame()
		return tt.Image()
	}

	// Find ink bounding box for dark text on white background (plain) or white text on blue pill (filled).
	findInkYRange := func(img *image.RGBA, x0, x1 int, pred func(r, g, b uint8) bool) (minY, maxY int) {
		b := img.Bounds()
		minY, maxY = b.Max.Y, b.Min.Y-1
		for y := b.Min.Y; y < b.Max.Y; y++ {
			for x := max(b.Min.X, x0); x < min(b.Max.X, x1); x++ {
				off := (y-b.Min.Y)*img.Stride + (x-b.Min.X)*4
				if pred(img.Pix[off], img.Pix[off+1], img.Pix[off+2]) {
					if y < minY {
						minY = y
					}
					if y > maxY {
						maxY = y
					}
				}
			}
		}
		return minY, maxY
	}

	xStart := int(annPlain.Start.X)
	xEnd := int(annPlain.Start.X + m.Width + 4)

	livePlainImg := renderLive(annPlain)
	liveFilledImg := renderLive(annFilled)
	plainMinY, plainMaxY := findInkYRange(livePlainImg, xStart, xEnd, func(r, g, b uint8) bool {
		return r < 80 && g < 80 && b < 90
	})
	filledMinY, filledMaxY := findInkYRange(liveFilledImg, xStart, xEnd, func(r, g, b uint8) bool {
		return r > 220 && g > 220 && b > 220
	})
	if plainMinY > plainMaxY || filledMinY > filledMaxY {
		t.Fatalf("expected non-empty rendered text ink: plain=[%d..%d] filled=[%d..%d]", plainMinY, plainMaxY, filledMinY, filledMaxY)
	}
	if abs := math.Abs(float64(plainMinY - filledMinY)); abs > 1.5 {
		t.Fatalf("live text top shifted when toggling 底色: plainMinY=%d filledMinY=%d", plainMinY, filledMinY)
	}
	if abs := math.Abs(float64(plainMaxY - filledMaxY)); abs > 1.5 {
		t.Fatalf("live text bottom shifted when toggling 底色: plainMaxY=%d filledMaxY=%d", plainMaxY, filledMaxY)
	}

	// Verify exported PNG via RenderComposite matches live text vertical placement closely (within <= 3px across SVG/live rasterizers).
	base := image.NewRGBA(image.Rect(0, 0, 360, 220))
	for i := 0; i < len(base.Pix); i += 4 {
		base.Pix[i], base.Pix[i+1], base.Pix[i+2], base.Pix[i+3] = 128, 128, 128, 255
	}
	expFilledImg := RenderComposite(base, []Annotation{annFilled})
	expMinY, expMaxY := findInkYRange(expFilledImg, xStart, xEnd, func(r, g, b uint8) bool {
		return r > 220 && g > 220 && b > 220
	})
	if expMinY > expMaxY {
		t.Fatalf("expected non-empty exported text ink in RenderComposite")
	}
	if math.Abs(float64(expMinY-filledMinY)) > 3 || math.Abs(float64(expMaxY-filledMaxY)) > 3 {
		t.Fatalf("exported PNG text drifted vs live canvas: live=[%d..%d] export=[%d..%d]",
			filledMinY, filledMaxY, expMinY, expMaxY)
	}
}

func absDiffU8(a, b uint8) uint8 {
	if a >= b {
		return a - b
	}
	return b - a
}
