package smartsnap

import (
	"image"
	"image/color"
	"math"
	"testing"
	"time"

	"koma/internal/winapi"
)

// --- Synthetic Scene Rendering Helpers ---

func newSolidRGBA(w, h int, bg color.RGBA) *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	fillRect(img, img.Bounds(), bg)
	return img
}

func blendRGBA(dst *image.RGBA, x, y int, src color.RGBA, alpha float64) {
	if !image.Pt(x, y).In(dst.Bounds()) || alpha <= 0 {
		return
	}
	if alpha >= 1 {
		dst.SetRGBA(x, y, src)
		return
	}
	cur := dst.RGBAAt(x, y)
	inv := 1.0 - alpha
	dst.SetRGBA(x, y, color.RGBA{
		R: uint8(math.Round(float64(cur.R)*inv + float64(src.R)*alpha)),
		G: uint8(math.Round(float64(cur.G)*inv + float64(src.G)*alpha)),
		B: uint8(math.Round(float64(cur.B)*inv + float64(src.B)*alpha)),
		A: 255,
	})
}

func fillRect(img *image.RGBA, rc image.Rectangle, c color.RGBA) {
	rc = rc.Intersect(img.Bounds())
	for y := rc.Min.Y; y < rc.Max.Y; y++ {
		for x := rc.Min.X; x < rc.Max.X; x++ {
			img.SetRGBA(x, y, c)
		}
	}
}

func fillRoundedRectAA(img *image.RGBA, rc image.Rectangle, radius float64, fill color.RGBA) {
	drawRoundedRect(img, rc, radius, fill, color.RGBA{}, 0)
}

func drawRoundedRect(img *image.RGBA, rc image.Rectangle, radius float64, fill, stroke color.RGBA, strokeW float64) {
	b := img.Bounds()
	x0, y0 := float64(rc.Min.X), float64(rc.Min.Y)
	x1, y1 := float64(rc.Max.X), float64(rc.Max.Y)
	w, h := x1-x0, y1-y0
	r := math.Min(radius, math.Min(w, h)*0.5)
	cx, cy := (x0+x1)*0.5, (y0+y1)*0.5
	hw, hh := w*0.5, h*0.5

	sdRoundedBox := func(px, py float64) float64 {
		qx := math.Abs(px-cx) - (hw - r)
		qy := math.Abs(py-cy) - (hh - r)
		ox := math.Max(qx, 0)
		oy := math.Max(qy, 0)
		return math.Hypot(ox, oy) + math.Min(math.Max(qx, qy), 0) - r
	}

	minX := max(b.Min.X, rc.Min.X-2)
	maxX := min(b.Max.X, rc.Max.X+2)
	minY := max(b.Min.Y, rc.Min.Y-2)
	maxY := min(b.Max.Y, rc.Max.Y+2)

	for y := minY; y < maxY; y++ {
		for x := minX; x < maxX; x++ {
			d := sdRoundedBox(float64(x)+0.5, float64(y)+0.5)
			if d > 0.5 {
				continue
			}
			outerAlpha := math.Min(1.0, math.Max(0.0, 0.5-d))
			if strokeW > 0 && stroke.A > 0 {
				// Stroke occupies [ -strokeW, 0 ] inside perimeter.
				if d >= -strokeW-0.5 {
					inFillAlpha := math.Min(1.0, math.Max(0.0, -d-strokeW+0.5))
					if fill.A > 0 && inFillAlpha > 0 {
						blendRGBA(img, x, y, fill, inFillAlpha)
					}
					strokeCov := outerAlpha * (1.0 - inFillAlpha)
					if strokeCov > 0 {
						blendRGBA(img, x, y, stroke, strokeCov*float64(stroke.A)/255.0)
					}
					continue
				}
			}
			if fill.A > 0 {
				blendRGBA(img, x, y, fill, outerAlpha*float64(fill.A)/255.0)
			}
		}
	}
}

func fillVerticalGradientRounded(img *image.RGBA, rc image.Rectangle, radius float64, topCol, botCol color.RGBA) {
	h := max(1, rc.Dy()-1)
	b := img.Bounds()
	x0, y0 := float64(rc.Min.X), float64(rc.Min.Y)
	x1, y1 := float64(rc.Max.X), float64(rc.Max.Y)
	w, fh := x1-x0, y1-y0
	r := math.Min(radius, math.Min(w, fh)*0.5)
	cx, cy := (x0+x1)*0.5, (y0+y1)*0.5
	hw, hh := w*0.5, fh*0.5

	for y := max(b.Min.Y, rc.Min.Y-1); y < min(b.Max.Y, rc.Max.Y+1); y++ {
		t := clamp01(float64(y-rc.Min.Y) / float64(h))
		col := color.RGBA{
			R: uint8(math.Round(float64(topCol.R)*(1-t) + float64(botCol.R)*t)),
			G: uint8(math.Round(float64(topCol.G)*(1-t) + float64(botCol.G)*t)),
			B: uint8(math.Round(float64(topCol.B)*(1-t) + float64(botCol.B)*t)),
			A: 255,
		}
		for x := max(b.Min.X, rc.Min.X-1); x < min(b.Max.X, rc.Max.X+1); x++ {
			qx := math.Abs(float64(x)+0.5-cx) - (hw - r)
			qy := math.Abs(float64(y)+0.5-cy) - (hh - r)
			d := math.Hypot(math.Max(qx, 0), math.Max(qy, 0)) + math.Min(math.Max(qx, qy), 0) - r
			if d <= 0.5 {
				blendRGBA(img, x, y, col, math.Min(1.0, math.Max(0.0, 0.5-d)))
			}
		}
	}
}

func clamp01(v float64) float64 {
	if v < 0 {
		return 0
	}
	if v > 1 {
		return 1
	}
	return v
}

// drawGlyphWord renders crisp 1-2px bitmap-like strokes of a simulated word string
// (with realistic vertical stems, crossbars, 'i' dots, CJK multi-bars, and inter-letter gaps)
// and returns its exact rendered bounding box.
func drawGlyphWord(img *image.RGBA, x, y, glyphH int, text string, fg color.RGBA) image.Rectangle {
	curX := x
	minX, minY := math.MaxInt, math.MaxInt
	maxX, maxY := math.MinInt, math.MinInt

	setInk := func(px, py int) {
		if image.Pt(px, py).In(img.Bounds()) {
			img.SetRGBA(px, py, fg)
			minX = min(minX, px)
			minY = min(minY, py)
			maxX = max(maxX, px+1)
			maxY = max(maxY, py+1)
		}
	}

	strokeW := max(1, glyphH/10)
	charW := max(6, glyphH*55/100)
	gap := max(2, glyphH/6)

	for _, r := range text {
		if r == ' ' {
			curX += max(4, glyphH*38/100)
			continue
		}
		top := y
		bot := y + glyphH
		midY := y + glyphH/2

		switch {
		case r == 'i' || r == 'j':
			// Detached dot + vertical stem (tests diacritic gap bridging).
			for dy := 0; dy < max(2, strokeW); dy++ {
				for dx := 0; dx < max(2, strokeW); dx++ {
					setInk(curX+2+dx, top+dy)
				}
			}
			for py := top + max(4, glyphH/3); py < bot; py++ {
				for dx := 0; dx < strokeW; dx++ {
					setInk(curX+2+dx, py)
				}
			}
			curX += strokeW + 3 + gap
		case r == '三' || r == '保' || r == '存' || r == '更' || r == '改':
			// Dense CJK-style multi-bar glyph with 3 horizontal bars and vertical cross-strokes.
			cw := max(10, glyphH*85/100)
			for _, barY := range []int{top + 1, midY, bot - strokeW - 1} {
				for dy := 0; dy < strokeW; dy++ {
					for px := curX; px < curX+cw; px++ {
						setInk(px, barY+dy)
					}
				}
			}
			for py := top + 1; py < bot; py++ {
				for dx := 0; dx < strokeW; dx++ {
					setInk(curX+cw/2+dx, py)
					if r != '三' {
						setInk(curX+1+dx, py)
					}
				}
			}
			curX += cw + gap
		default:
			// Generic Latin/symbol glyph with left/right stems and top/mid/bottom bars.
			for py := top + 2; py < bot-1; py++ {
				for dx := 0; dx < strokeW; dx++ {
					setInk(curX+dx, py)
					if int(r)%2 == 0 {
						setInk(curX+charW-strokeW+dx, py)
					}
				}
			}
			for px := curX; px < curX+charW; px++ {
				for dy := 0; dy < strokeW; dy++ {
					if int(r)%3 != 0 {
						setInk(px, top+2+dy)
					}
					setInk(px, midY+dy)
					if int(r)%2 == 1 {
						setInk(px, bot-1-strokeW+dy)
					}
				}
			}
			curX += charW + gap
		}
	}

	if maxX <= minX {
		return image.Rectangle{}
	}
	return image.Rect(minX, minY, maxX, maxY)
}

func assertRectClose(t *testing.T, name string, got, want image.Rectangle, tol int) {
	t.Helper()
	if absInt(got.Min.X-want.Min.X) > tol ||
		absInt(got.Min.Y-want.Min.Y) > tol ||
		absInt(got.Max.X-want.Max.X) > tol ||
		absInt(got.Max.Y-want.Max.Y) > tol {
		t.Fatalf("%s rect mismatch: got %v (size %dx%d), want %v (size %dx%d) within ±%dpx",
			name, got, got.Dx(), got.Dy(), want, want.Dx(), want.Dy(), tol)
	}
}

// --- Tests ---

func TestDetectFilledRoundedAndPillButtons_GlyphAndGapImmune(t *testing.T) {
	img := newSolidRGBA(800, 500, color.RGBA{248, 250, 252, 255})

	// 1. Rounded button (rx = 8), size 120x36.
	roundedBtn := image.Rect(80, 100, 200, 136)
	fillRoundedRectAA(img, roundedBtn, 8, color.RGBA{37, 99, 235, 255})
	word1 := drawGlyphWord(img, 96, 111, 14, "Save", color.RGBA{255, 255, 255, 255})
	word2 := drawGlyphWord(img, word1.Max.X+5, 111, 14, "Now", color.RGBA{255, 255, 255, 255})

	// 2. Full pill CTA (rx = 18), size 140x36 with smooth gradient.
	pillBtn := image.Rect(240, 100, 380, 136)
	fillVerticalGradientRounded(img, pillBtn, 18, color.RGBA{59, 130, 246, 255}, color.RGBA{29, 78, 216, 255})
	pillText := drawGlyphWord(img, 265, 111, 14, "保存更改", color.RGBA{255, 255, 255, 255})

	// 3. Sharp rect button (rx = 0), size 88x36.
	sharpBtn := image.Rect(420, 100, 508, 136)
	fillRect(img, sharpBtn, color.RGBA{15, 23, 42, 255})
	drawGlyphWord(img, 444, 111, 14, "Cancel", color.RGBA{248, 250, 252, 255})

	// Find an actual white glyph pixel inside roundedBtn.
	glyphPx, glyphPy := word1.Min.X, (word1.Min.Y+word1.Max.Y)/2
	foundGlyph := false
	for y := word1.Min.Y; y < word1.Max.Y && !foundGlyph; y++ {
		for x := word1.Min.X; x < word1.Max.X; x++ {
			if img.RGBAAt(x, y).R > 220 {
				glyphPx, glyphPy = x, y
				foundGlyph = true
				break
			}
		}
	}
	if !foundGlyph {
		t.Fatalf("expected rendered white glyph pixel in rounded button")
	}

	// (a) Cursor directly ON a 1-2px bright glyph stroke inside the rounded button.
	gotGlyph := Detect(img, glyphPx, glyphPy, DetectOptions{})
	if !gotGlyph.Valid || gotGlyph.Kind != TargetControl {
		t.Fatalf("glyph click on rounded button: got Valid=%v Kind=%v, want TargetControl", gotGlyph.Valid, gotGlyph.Kind)
	}
	assertRectClose(t, "roundedBtn (glyph hit)", gotGlyph.TightRect, roundedBtn, 2)
	if gotGlyph.CornerRadius < 5 || gotGlyph.CornerRadius > 14 {
		t.Fatalf("roundedBtn CornerRadius=%v, expected rounded (~8..12 including 2px optical expansion)", gotGlyph.CornerRadius)
	}

	// (b) Cursor in the 5px whitespace gap between "Save" and "Now".
	gapX := (word1.Max.X + word2.Min.X) / 2
	gapY := (word1.Min.Y + word1.Max.Y) / 2
	gotGap := Detect(img, gapX, gapY, DetectOptions{})
	if !gotGap.Valid || gotGap.Kind != TargetControl {
		t.Fatalf("gap click on rounded button: got Valid=%v Kind=%v, want TargetControl", gotGap.Valid, gotGap.Kind)
	}
	assertRectClose(t, "roundedBtn (gap hit)", gotGap.TightRect, roundedBtn, 2)

	// (c) Cursor on CJK glyph inside gradient full pill CTA.
	gotPill := Detect(img, pillText.Min.X+2, (pillText.Min.Y+pillText.Max.Y)/2, DetectOptions{})
	if !gotPill.Valid || gotPill.Kind != TargetControl {
		t.Fatalf("pill CTA click: got Valid=%v Kind=%v, want TargetControl", gotPill.Valid, gotPill.Kind)
	}
	assertRectClose(t, "pillBtn", gotPill.TightRect, pillBtn, 2)
	if gotPill.CornerRadius < 15 {
		t.Fatalf("pillBtn CornerRadius=%v, expected pill radius near H/2 (~18..20)", gotPill.CornerRadius)
	}

	// (d) Sharp button must report near-zero corner radius, distinct from rounded & pill.
	gotSharp := Detect(img, 464, 118, DetectOptions{})
	if !gotSharp.Valid || gotSharp.Kind != TargetControl {
		t.Fatalf("sharp button click: got Valid=%v Kind=%v, want TargetControl", gotSharp.Valid, gotSharp.Kind)
	}
	assertRectClose(t, "sharpBtn", gotSharp.TightRect, sharpBtn, 2)
	if gotSharp.CornerRadius > 1.5 {
		t.Fatalf("sharpBtn CornerRadius=%v, want <= 1.5", gotSharp.CornerRadius)
	}
	if !(gotSharp.CornerRadius < gotGlyph.CornerRadius && gotGlyph.CornerRadius < gotPill.CornerRadius) {
		t.Fatalf("expected strict ordering sharp (%v) < rounded (%v) < pill (%v)",
			gotSharp.CornerRadius, gotGlyph.CornerRadius, gotPill.CornerRadius)
	}
}

func TestDetectSubtleOutlinedInputs_LightAndDark(t *testing.T) {
	// Light theme: #FFFFFF interior on #FFFFFF page with 1px #CBD5E1 border.
	lightImg := newSolidRGBA(700, 400, color.RGBA{255, 255, 255, 255})
	inputRect := image.Rect(120, 140, 400, 178) // 280x38
	drawRoundedRect(lightImg, inputRect, 6, color.RGBA{255, 255, 255, 255}, color.RGBA{203, 213, 225, 255}, 1.0)
	placeholder := drawGlyphWord(lightImg, 134, 152, 13, "Search files...", color.RGBA{100, 116, 139, 255})

	// Click on empty white space inside input box.
	gotEmpty := Detect(lightImg, 350, 159, DetectOptions{})
	if !gotEmpty.Valid || gotEmpty.Kind != TargetControl {
		t.Fatalf("outlined light input (padding): got Valid=%v Kind=%v, want TargetControl", gotEmpty.Valid, gotEmpty.Kind)
	}
	assertRectClose(t, "outlined light input (padding)", gotEmpty.TightRect, inputRect, 2)

	// Click directly on placeholder text inside the outlined input box.
	gotText := Detect(lightImg, placeholder.Min.X+3, (placeholder.Min.Y+placeholder.Max.Y)/2, DetectOptions{})
	if !gotText.Valid || gotText.Kind != TargetControl {
		t.Fatalf("outlined light input (on text): got Valid=%v Kind=%v, want TargetControl", gotText.Valid, gotText.Kind)
	}
	assertRectClose(t, "outlined light input (on text)", gotText.TightRect, inputRect, 2)

	// Ultra-subtle rgba(0,0,0,0.08) -> #EBEBEB border on #FFFFFF.
	subtleBox := image.Rect(120, 220, 320, 256)
	drawRoundedRect(lightImg, subtleBox, 0, color.RGBA{255, 255, 255, 255}, color.RGBA{235, 235, 235, 255}, 1.0)
	gotSubtle := Detect(lightImg, 220, 238, DetectOptions{})
	if !gotSubtle.Valid || gotSubtle.Kind != TargetControl {
		t.Fatalf("subtle rgba(0,0,0,0.08) outlined box: got Valid=%v Kind=%v", gotSubtle.Valid, gotSubtle.Kind)
	}
	assertRectClose(t, "subtle 8% border box", gotSubtle.TightRect, subtleBox, 2)

	// Dark theme: #09090B page & interior with 1px #27272A border.
	darkImg := newSolidRGBA(700, 400, color.RGBA{9, 9, 11, 255})
	darkInput := image.Rect(100, 120, 380, 158)
	drawRoundedRect(darkImg, darkInput, 6, color.RGBA{9, 9, 11, 255}, color.RGBA{39, 39, 42, 255}, 1.0)
	drawGlyphWord(darkImg, 116, 132, 13, "sk-token", color.RGBA{228, 228, 231, 255})

	gotDark := Detect(darkImg, 240, 139, DetectOptions{})
	if !gotDark.Valid || gotDark.Kind != TargetControl {
		t.Fatalf("dark outlined input: got Valid=%v Kind=%v", gotDark.Valid, gotDark.Kind)
	}
	assertRectClose(t, "dark outlined input", gotDark.TightRect, darkInput, 2)
}

func TestDetectPlainUnborderedText_ZeroOCR_DarkAndLight(t *testing.T) {
	// 1. Dark terminal (#0F172A) with multi-token line & second column across a wide gap.
	darkImg := newSolidRGBA(800, 400, color.RGBA{15, 23, 42, 255})
	w1 := drawGlyphWord(darkImg, 80, 150, 15, "Error: connection refused", color.RGBA{248, 113, 113, 255})
	w2 := drawGlyphWord(darkImg, w1.Max.X+22, 150, 15, "502", color.RGBA{148, 163, 184, 255})
	fullLine := w1.Union(w2)

	// Hovering over "connection" with NO OCRWords -> tight phrase "Error: connection refused".
	gotPhrase := Detect(darkImg, (w1.Min.X+w1.Max.X)/2, (w1.Min.Y+w1.Max.Y)/2, DetectOptions{})
	if !gotPhrase.Valid || gotPhrase.Kind != TargetTextPhrase {
		t.Fatalf("dark terminal phrase: got Valid=%v Kind=%v, want TargetTextPhrase", gotPhrase.Valid, gotPhrase.Kind)
	}
	assertRectClose(t, "dark terminal phrase", gotPhrase.TightRect, w1, 3)

	// ExpandParent: true -> expands across the 22px gap to include full line.
	gotLine := Detect(darkImg, (w1.Min.X+w1.Max.X)/2, (w1.Min.Y+w1.Max.Y)/2, DetectOptions{ExpandParent: true})
	if !gotLine.Valid || gotLine.Kind != TargetTextLine {
		t.Fatalf("dark terminal ExpandParent line: got Valid=%v Kind=%v, want TargetTextLine", gotLine.Valid, gotLine.Kind)
	}
	assertRectClose(t, "dark terminal full line", gotLine.TightRect, fullLine, 3)

	// 2. Light doc (#FFFFFF) with multiple stacked lines (ensure lines don't vertically bleed into each other).
	lightImg := newSolidRGBA(800, 400, color.RGBA{255, 255, 255, 255})
	lineA := drawGlyphWord(lightImg, 90, 100, 15, "First paragraph line", color.RGBA{15, 23, 42, 255})
	_ = drawGlyphWord(lightImg, 90, 126, 15, "Second paragraph line", color.RGBA{15, 23, 42, 255})

	gotLight := Detect(lightImg, lineA.Min.X+15, (lineA.Min.Y+lineA.Max.Y)/2, DetectOptions{})
	if !gotLight.Valid || (gotLight.Kind != TargetTextPhrase && gotLight.Kind != TargetTextLine) {
		t.Fatalf("light doc text: got Valid=%v Kind=%v", gotLight.Valid, gotLight.Kind)
	}
	assertRectClose(t, "light doc single line", gotLight.TightRect, lineA, 3)
	if gotLight.Rect.Dx() <= gotLight.TightRect.Dx() || gotLight.Rect.Dy() <= gotLight.TightRect.Dy() {
		t.Fatalf("expected optical Rect %v to pad TightRect %v", gotLight.Rect, gotLight.TightRect)
	}
	if gotLight.CornerRadius < 4 || gotLight.CornerRadius > 6 {
		t.Fatalf("expected text CornerRadius ~5, got %v", gotLight.CornerRadius)
	}
}

func TestDetectNestedCardHierarchy_AndExpandParent(t *testing.T) {
	img := newSolidRGBA(900, 700, color.RGBA{241, 245, 249, 255})

	// 500x320 card (#FFFFFF with 1px #CBD5E1 border).
	card := image.Rect(160, 120, 660, 440)
	drawRoundedRect(img, card, 12, color.RGBA{255, 255, 255, 255}, color.RGBA{203, 213, 225, 255}, 1.0)

	// Heading text inside card.
	title := drawGlyphWord(img, 196, 154, 16, "Workspace Settings", color.RGBA{15, 23, 42, 255})

	// Compact blue button inside card.
	btn := image.Rect(196, 360, 326, 396) // 130x36
	fillRoundedRectAA(img, btn, 8, color.RGBA{37, 99, 235, 255})
	btnText := drawGlyphWord(img, 220, 371, 14, "Confirm", color.RGBA{255, 255, 255, 255})

	// 1. Hovering button -> default selects button (TargetControl).
	gotBtn := Detect(img, (btnText.Min.X+btnText.Max.X)/2, (btnText.Min.Y+btnText.Max.Y)/2, DetectOptions{})
	if !gotBtn.Valid || gotBtn.Kind != TargetControl {
		t.Fatalf("nested button default: got Valid=%v Kind=%v, want TargetControl", gotBtn.Valid, gotBtn.Kind)
	}
	assertRectClose(t, "nested button", gotBtn.TightRect, btn, 2)

	// 2. Hovering button with ExpandParent: true -> steps up to 500x320 card (TargetContainer).
	gotBtnParent := Detect(img, (btnText.Min.X+btnText.Max.X)/2, (btnText.Min.Y+btnText.Max.Y)/2, DetectOptions{ExpandParent: true})
	if !gotBtnParent.Valid || gotBtnParent.Kind != TargetContainer {
		t.Fatalf("nested button ExpandParent: got Valid=%v Kind=%v, want TargetContainer", gotBtnParent.Valid, gotBtnParent.Kind)
	}
	assertRectClose(t, "nested button parent card", gotBtnParent.TightRect, card, 3)

	// 3. Hovering text inside card -> default selects tight text.
	gotText := Detect(img, title.Min.X+12, (title.Min.Y+title.Max.Y)/2, DetectOptions{})
	if !gotText.Valid || (gotText.Kind != TargetTextPhrase && gotText.Kind != TargetTextLine) {
		t.Fatalf("nested text default: got Valid=%v Kind=%v, want Text", gotText.Valid, gotText.Kind)
	}
	assertRectClose(t, "nested text", gotText.TightRect, title, 3)

	// 4. Hovering text inside card with ExpandParent: true -> steps up to 500x320 card.
	gotTextParent := Detect(img, title.Min.X+12, (title.Min.Y+title.Max.Y)/2, DetectOptions{ExpandParent: true})
	if !gotTextParent.Valid || gotTextParent.Kind != TargetContainer {
		t.Fatalf("nested text ExpandParent: got Valid=%v Kind=%v, want TargetContainer", gotTextParent.Valid, gotTextParent.Kind)
	}
	assertRectClose(t, "nested text parent card", gotTextParent.TightRect, card, 3)

	// 5. Hovering empty padding inside card -> selects the card itself.
	gotPad := Detect(img, 500, 280, DetectOptions{})
	if !gotPad.Valid || gotPad.Kind != TargetContainer {
		t.Fatalf("card empty padding: got Valid=%v Kind=%v, want TargetContainer", gotPad.Valid, gotPad.Kind)
	}
	assertRectClose(t, "card padding", gotPad.TightRect, card, 3)
}

func TestDetectBlankBackground_RegionClamp_And_OCRUIAFusion(t *testing.T) {
	// 1. Blank uniform light and dark backgrounds -> Invalid.
	blankLight := newSolidRGBA(800, 600, color.RGBA{255, 255, 255, 255})
	if got := Detect(blankLight, 400, 300, DetectOptions{}); got.Valid {
		t.Fatalf("expected Valid=false on blank light background, got %+v", got)
	}
	blankDark := newSolidRGBA(800, 600, color.RGBA{15, 23, 42, 255})
	if got := Detect(blankDark, 400, 300, DetectOptions{}); got.Valid {
		t.Fatalf("expected Valid=false on blank dark background, got %+v", got)
	}

	// 2. Non-zero Img.Bounds() + Region clamping.
	offsetImg := image.NewRGBA(image.Rect(100, 100, 700, 500))
	fillRect(offsetImg, offsetImg.Bounds(), color.RGBA{248, 250, 252, 255})
	btn := image.Rect(200, 200, 320, 236)
	fillRoundedRectAA(offsetImg, btn, 8, color.RGBA{37, 99, 235, 255})
	region := image.Rect(210, 200, 350, 300)
	gotClamped := Detect(offsetImg, 260, 218, DetectOptions{Region: region})
	if !gotClamped.Valid {
		t.Fatalf("expected valid clamped target in offset image")
	}
	if !gotClamped.Rect.In(region) || !gotClamped.TightRect.In(region) {
		t.Fatalf("expected Rect %v and TightRect %v inside Region %v", gotClamped.Rect, gotClamped.TightRect, region)
	}
	if gotOutside := Detect(offsetImg, 150, 150, DetectOptions{Region: region}); gotOutside.Valid {
		t.Fatalf("expected Valid=false for cursor outside Region")
	}

	// 3. OCRWords & UIARects fusion: bloated UIA shadow rect trimmed to crisp pixel edge.
	scene := newSolidRGBA(700, 400, color.RGBA{255, 255, 255, 255})
	realBox := image.Rect(100, 100, 240, 138)
	fillRect(scene, realBox, color.RGBA{241, 245, 249, 255})
	bloatedUIA := image.Rect(95, 95, 245, 143) // 5px invisible margin on all sides

	trimmed := trimUIARectToPixelEdges(scene, scene.Bounds(), bloatedUIA, 170, 119, 1.0)
	assertRectClose(t, "trimmed UIA rect", trimmed, realBox, 1)

	// OCR word subdividing a line when provided.
	lineImg := newSolidRGBA(700, 300, color.RGBA{255, 255, 255, 255})
	wA := drawGlyphWord(lineImg, 80, 120, 15, "Token", color.RGBA{15, 23, 42, 255})
	wB := drawGlyphWord(lineImg, wA.Max.X+6, 120, 15, "Expired", color.RGBA{15, 23, 42, 255})
	ocrWords := []winapi.OCRWord{
		{Text: "Token", Rect: wA.Inset(-3)}, // slightly padded OCR rect
		{Text: "Expired", Rect: wB.Inset(-3)},
	}
	gotOCR := Detect(lineImg, (wB.Min.X+wB.Max.X)/2, (wB.Min.Y+wB.Max.Y)/2, DetectOptions{OCRWords: ocrWords})
	if !gotOCR.Valid || gotOCR.Kind != TargetTextPhrase {
		t.Fatalf("OCR word snap: got Valid=%v Kind=%v", gotOCR.Valid, gotOCR.Kind)
	}
	assertRectClose(t, "OCR refined word", gotOCR.TightRect, wB, 2)
}

func TestAnchorArrowTip(t *testing.T) {
	img := newSolidRGBA(800, 500, color.RGBA{248, 250, 252, 255})

	// Sharp control button for exact perimeter gap check.
	sharpBtn := image.Rect(300, 200, 420, 236)
	fillRect(img, sharpBtn, color.RGBA{37, 99, 235, 255})
	drawGlyphWord(img, 326, 211, 14, "Submit", color.RGBA{255, 255, 255, 255})

	// Full pill button for rounded-arc corner ray check.
	pillBtn := image.Rect(300, 320, 440, 356)
	fillRoundedRectAA(img, pillBtn, 18, color.RGBA{16, 185, 129, 255})
	drawGlyphWord(img, 336, 331, 14, "Approve", color.RGBA{255, 255, 255, 255})

	// 1. Arrow dragged from outside left into button center -> kisses left perimeter with ~3px gap.
	ax, ay, target, snapped := AnchorArrowTip(img, 180, 218, 350, 218, DetectOptions{})
	if !snapped || !target.Valid || target.Kind != TargetControl {
		t.Fatalf("expected arrow snap to button, got snapped=%v target=%+v", snapped, target)
	}
	assertRectClose(t, "arrow target", target.TightRect, sharpBtn, 1)
	if ax >= float32(target.TightRect.Min.X) || math.Abs(float64(ax-float32(target.TightRect.Min.X-3))) > 1.5 {
		t.Fatalf("expected anchoredX ≈ %d (TightRect.Min.X - 3), got %v", target.TightRect.Min.X-3, ax)
	}
	if math.Abs(float64(ay-218)) > 1.0 {
		t.Fatalf("expected anchoredY ≈ 218, got %v", ay)
	}

	// 2. Arrow dragged from outside stopping 6px short of button -> still snaps cleanly outside perimeter.
	axNear, _, _, snappedNear := AnchorArrowTip(img, 180, 218, 294, 218, DetectOptions{})
	if !snappedNear {
		t.Fatalf("expected near-miss arrow (6px short) to snap to button")
	}
	if math.Abs(float64(axNear-float32(target.TightRect.Min.X-3))) > 1.5 {
		t.Fatalf("near-miss anchoredX=%v, want ≈ %d", axNear, target.TightRect.Min.X-3)
	}

	// 3. Diagonal arrow aimed at pill button's top-left corner center -> kisses rounded outer arc (~R+3 from corner center).
	cx, cy := float32(pillBtn.Min.X+18), float32(pillBtn.Min.Y+18)
	px, py, pillTarget, snappedPill := AnchorArrowTip(img, cx-80, cy-80, cx, cy, DetectOptions{})
	if !snappedPill || !pillTarget.Valid {
		t.Fatalf("expected diagonal arrow to snap to pill")
	}
	distFromCenter := math.Hypot(float64(px-cx), float64(py-cy))
	if distFromCenter < 19.0 || distFromCenter > 23.0 {
		t.Fatalf("expected diagonal pill tip at corner arc distance ~21px (18+3), got %.2f at (%.1f, %.1f)", distFromCenter, px, py)
	}

	// 4. Arrow starting INSIDE the button must NOT falsely self-snap.
	sx, sy, _, selfSnapped := AnchorArrowTip(img, 330, 218, 390, 218, DetectOptions{})
	if selfSnapped {
		t.Fatalf("expected no self-snap when arrow starts inside button, got (%.1f, %.1f)", sx, sy)
	}

	// 5. Arrow onto blank area far from controls -> snapped == false.
	_, _, _, blankSnapped := AnchorArrowTip(img, 20, 20, 120, 120, DetectOptions{})
	if blankSnapped {
		t.Fatalf("expected no snap on blank area")
	}
}

func TestDetectAdjacentSameColorButtons_And_NestedOutlinedInput(t *testing.T) {
	img := newSolidRGBA(900, 650, color.RGBA{241, 245, 249, 255})
	card := image.Rect(120, 100, 620, 420) // 500x320 card
	drawRoundedRect(img, card, 10, color.RGBA{255, 255, 255, 255}, color.RGBA{203, 213, 225, 255}, 1.0)

	// Outlined white input box inside the white card (#FFFFFF interior on #FFFFFF card).
	input := image.Rect(160, 150, 440, 188)
	drawRoundedRect(img, input, 6, color.RGBA{255, 255, 255, 255}, color.RGBA{203, 213, 225, 255}, 1.0)
	drawGlyphWord(img, 174, 162, 13, "api-key", color.RGBA{71, 85, 105, 255})

	// Two adjacent blue buttons separated by a 10px white gap.
	btn1 := image.Rect(160, 340, 260, 376)
	btn2 := image.Rect(270, 340, 370, 376)
	fillRoundedRectAA(img, btn1, 8, color.RGBA{37, 99, 235, 255})
	fillRoundedRectAA(img, btn2, 8, color.RGBA{37, 99, 235, 255})
	drawGlyphWord(img, 186, 351, 14, "Save", color.RGBA{255, 255, 255, 255})
	drawGlyphWord(img, 290, 351, 14, "Cancel", color.RGBA{255, 255, 255, 255})

	// 1. Outlined input inside white card -> default input, ExpandParent -> card.
	gotIn := Detect(img, 220, 169, DetectOptions{})
	if !gotIn.Valid || gotIn.Kind != TargetControl {
		t.Fatalf("nested outlined input: got Valid=%v Kind=%v", gotIn.Valid, gotIn.Kind)
	}
	assertRectClose(t, "nested outlined input", gotIn.TightRect, input, 2)

	gotInParent := Detect(img, 220, 169, DetectOptions{ExpandParent: true})
	if !gotInParent.Valid || gotInParent.Kind != TargetContainer {
		t.Fatalf("nested outlined input ExpandParent: got Valid=%v Kind=%v", gotInParent.Valid, gotInParent.Kind)
	}
	assertRectClose(t, "nested outlined input parent card", gotInParent.TightRect, card, 3)

	// 2. Adjacent same-color buttons -> selects btn1 only, ExpandParent -> enclosing card (not btn1+btn2 merged!).
	gotB1 := Detect(img, 200, 358, DetectOptions{})
	if !gotB1.Valid || gotB1.Kind != TargetControl {
		t.Fatalf("adjacent btn1: got Valid=%v Kind=%v", gotB1.Valid, gotB1.Kind)
	}
	assertRectClose(t, "adjacent btn1", gotB1.TightRect, btn1, 2)

	gotB1Parent := Detect(img, 200, 358, DetectOptions{ExpandParent: true})
	if !gotB1Parent.Valid || gotB1Parent.Kind != TargetContainer {
		t.Fatalf("adjacent btn1 ExpandParent: got Valid=%v Kind=%v, TightRect=%v", gotB1Parent.Valid, gotB1Parent.Kind, gotB1Parent.TightRect)
	}
	assertRectClose(t, "adjacent btn1 parent card", gotB1Parent.TightRect, card, 3)
}

func TestDetectHiDPI_GradientText_And_DegenerateSafety(t *testing.T) {
	// 1. HiDPI Scale: 2.0 scene.
	img := newSolidRGBA(1200, 800, color.RGBA{248, 250, 252, 255})
	pill := image.Rect(160, 160, 400, 232) // 240x72 physical (120x36 DIP @ 2x)
	fillRoundedRectAA(img, pill, 36, color.RGBA{37, 99, 235, 255})
	drawGlyphWord(img, 220, 182, 28, "Deploy", color.RGBA{255, 255, 255, 255})

	gotHiDPI := Detect(img, 250, 196, DetectOptions{Scale: 2.0})
	if !gotHiDPI.Valid || gotHiDPI.Kind != TargetControl {
		t.Fatalf("HiDPI pill: got Valid=%v Kind=%v", gotHiDPI.Valid, gotHiDPI.Kind)
	}
	assertRectClose(t, "HiDPI pill", gotHiDPI.TightRect, pill, 3)
	if gotHiDPI.CornerRadius < 32 {
		t.Fatalf("HiDPI pill CornerRadius=%v, expected near 36+4=40", gotHiDPI.CornerRadius)
	}
	if gotHiDPI.Rect.Min.X > pill.Min.X-3 || gotHiDPI.Rect.Max.X < pill.Max.X+3 {
		t.Fatalf("HiDPI pill Rect=%v expected ~4px (2*scale) optical expansion around %v", gotHiDPI.Rect, pill)
	}

	// 2. Unbordered text on a vertical gradient background (tests per-row BG estimation).
	gradBanner := image.Rect(120, 340, 760, 460)
	fillVerticalGradientRounded(img, gradBanner, 10, color.RGBA{15, 23, 42, 255}, color.RGBA{51, 65, 85, 255})
	gradText := drawGlyphWord(img, 180, 386, 16, "Gradient Header Line", color.RGBA{248, 250, 252, 255})

	gotGradText := Detect(img, gradText.Min.X+20, (gradText.Min.Y+gradText.Max.Y)/2, DetectOptions{})
	if !gotGradText.Valid || (gotGradText.Kind != TargetTextPhrase && gotGradText.Kind != TargetTextLine) {
		t.Fatalf("gradient background text: got Valid=%v Kind=%v", gotGradText.Valid, gotGradText.Kind)
	}
	assertRectClose(t, "gradient background text", gotGradText.TightRect, gradText, 3)

	// 3. Arrow anchoring to unbordered text line from above.
	ax, ay, tTarget, snapped := AnchorArrowTip(img, float32(gradText.Min.X+40), float32(gradText.Min.Y-40), float32(gradText.Min.X+40), float32(gradText.Min.Y+4), DetectOptions{})
	if !snapped || !tTarget.Valid || (tTarget.Kind != TargetTextPhrase && tTarget.Kind != TargetTextLine) {
		t.Fatalf("arrow anchor to text: snapped=%v target=%+v", snapped, tTarget)
	}
	if ay >= float32(tTarget.TightRect.Min.Y) || math.Abs(float64(ax-float32(gradText.Min.X+40))) > 2.0 {
		t.Fatalf("arrow anchor to text landed at (%.1f, %.1f), want above TightRect %v", ax, ay, tTarget.TightRect)
	}

	// 4. Nil / empty / out-of-bounds inputs must return invalid safely without panicking.
	if got := Detect(nil, 10, 10, DetectOptions{}); got.Valid {
		t.Fatalf("nil img should return invalid")
	}
	if got := Detect(img, -5, 10, DetectOptions{}); got.Valid {
		t.Fatalf("negative coords should return invalid")
	}
	if got := Detect(&image.RGBA{}, 0, 0, DetectOptions{}); got.Valid {
		t.Fatalf("empty img should return invalid")
	}
	if _, _, _, s := AnchorArrowTip(nil, 0, 0, 10, 10, DetectOptions{}); s {
		t.Fatalf("nil img AnchorArrowTip should not snap")
	}
}

func TestLayoutOnlySnapsCardsAndIgnoresTextAndSmallControls(t *testing.T) {
	img := newSolidRGBA(900, 600, color.RGBA{241, 245, 249, 255})

	// 1. Standalone pill button (small control outside any card) -> must be ignored in LayoutOnly.
	pill := image.Rect(60, 80, 220, 116)
	fillRoundedRectAA(img, pill, 18, color.RGBA{37, 99, 235, 255})
	drawGlyphWord(img, 96, 91, 14, "Submit", color.RGBA{255, 255, 255, 255})

	// 2. Standalone text line on blank background -> must be ignored in LayoutOnly.
	drawGlyphWord(img, 60, 180, 16, "Plain paragraph line", color.RGBA{15, 23, 42, 255})

	// 3. White card (300, 80)..(660, 320) containing text AND a small green button (340, 180)..(460, 214).
	card := image.Rect(300, 80, 660, 320)
	drawRoundedRect(img, card, 12, color.RGBA{255, 255, 255, 255}, color.RGBA{203, 213, 225, 255}, 1.0)
	drawGlyphWord(img, 340, 120, 16, "Latency Budget", color.RGBA{15, 23, 42, 255})
	btn := image.Rect(340, 180, 460, 214)
	fillRoundedRectAA(img, btn, 8, color.RGBA{16, 185, 129, 255})
	drawGlyphWord(img, 366, 190, 14, "Deploy", color.RGBA{255, 255, 255, 255})

	opts := DetectOptions{LayoutOnly: true}

	// Standalone pill button -> no layout snap.
	if got := Detect(img, 140, 98, opts); got.Valid {
		t.Fatalf("LayoutOnly should ignore standalone small pill button, got %+v", got)
	}
	// Standalone text line -> no layout snap.
	if got := Detect(img, 120, 188, opts); got.Valid {
		t.Fatalf("LayoutOnly should ignore standalone text line, got %+v", got)
	}
	// Hovering text INSIDE card -> snaps directly to the enclosing card (TargetContainer), NOT the text line!
	gotTextInCard := Detect(img, 390, 128, opts)
	if !gotTextInCard.Valid || gotTextInCard.Kind != TargetContainer {
		t.Fatalf("LayoutOnly on text inside card: got Valid=%v Kind=%v, want TargetContainer", gotTextInCard.Valid, gotTextInCard.Kind)
	}
	assertRectClose(t, "LayoutOnly text inside card -> card", gotTextInCard.TightRect, card, 4)

	// Hovering small button INSIDE card -> climbs out to the enclosing card, NOT the small button!
	gotBtnInCard := Detect(img, 400, 197, opts)
	if !gotBtnInCard.Valid || gotBtnInCard.Kind != TargetContainer {
		t.Fatalf("LayoutOnly on small button inside card: got Valid=%v Kind=%v, want TargetContainer", gotBtnInCard.Valid, gotBtnInCard.Kind)
	}
	assertRectClose(t, "LayoutOnly button inside card -> card", gotBtnInCard.TightRect, card, 4)

	// 4. Chart card with tall interior bars -> hovering between bars snaps to the FULL chart card,
	//    never a phantom slice bounded by bar columns!
	chartCard := image.Rect(100, 350, 740, 560)
	drawRoundedRect(img, chartCard, 12, color.RGBA{30, 41, 59, 255}, color.RGBA{51, 65, 85, 255}, 1.0)
	for i, barH := range []int{110, 140, 95, 130} {
		bx := 200 + i*100
		fillRoundedRectAA(img, image.Rect(bx, 530-barH, bx+40, 530), 6, color.RGBA{14, 165, 233, 255})
	}
	gotChart := Detect(img, 360, 460, opts)
	if !gotChart.Valid || gotChart.Kind != TargetContainer {
		t.Fatalf("LayoutOnly inside chart card: got Valid=%v Kind=%v, want TargetContainer", gotChart.Valid, gotChart.Kind)
	}
	assertRectClose(t, "LayoutOnly chart card -> full card", gotChart.TightRect, chartCard, 5)
}

func build2560x1440Scene() *image.RGBA {
	img := newSolidRGBA(2560, 1440, color.RGBA{241, 245, 249, 255})

	// Large dialog card 800x520.
	card := image.Rect(400, 260, 1200, 780)
	drawRoundedRect(img, card, 12, color.RGBA{255, 255, 255, 255}, color.RGBA{203, 213, 225, 255}, 1.0)

	// Outlined input field inside card.
	input := image.Rect(460, 360, 820, 400)
	drawRoundedRect(img, input, 8, color.RGBA{255, 255, 255, 255}, color.RGBA{203, 213, 225, 255}, 1.0)
	drawGlyphWord(img, 476, 372, 15, "https://api.example.com", color.RGBA{100, 116, 139, 255})

	// Pill CTA inside card.
	pill := image.Rect(460, 440, 600, 476)
	fillRoundedRectAA(img, pill, 18, color.RGBA{37, 99, 235, 255})
	drawGlyphWord(img, 492, 451, 14, "Deploy", color.RGBA{255, 255, 255, 255})

	// Dark terminal panel 720x420 with plain text lines.
	term := image.Rect(1320, 300, 2040, 720)
	drawRoundedRect(img, term, 10, color.RGBA{15, 23, 42, 255}, color.RGBA{51, 65, 85, 255}, 1.0)
	drawGlyphWord(img, 1360, 360, 16, "Error: connection refused", color.RGBA{248, 113, 113, 255})
	drawGlyphWord(img, 1360, 396, 16, "Retrying in 3 seconds...", color.RGBA{226, 232, 240, 255})

	return img
}

func TestDetectLatencyUnder2msOn2560x1440(t *testing.T) {
	img := build2560x1440Scene()
	queries := []struct {
		x, y   int
		expand bool
	}{
		{520, 458, false}, // pill CTA
		{520, 458, true},  // pill -> parent card
		{600, 380, false}, // outlined input
		{1420, 368, false}, // unbordered dark terminal text
		{1420, 368, true},  // text -> terminal card
		{200, 200, false}, // blank wallpaper
	}

	// Warm up once, then measure 120 invocations.
	for _, q := range queries {
		_ = Detect(img, q.x, q.y, DetectOptions{ExpandParent: q.expand})
	}

	const rounds = 20
	start := time.Now()
	for r := 0; r < rounds; r++ {
		for _, q := range queries {
			_ = Detect(img, q.x, q.y, DetectOptions{ExpandParent: q.expand})
		}
	}
	elapsed := time.Since(start)
	avg := elapsed / time.Duration(rounds*len(queries))
	t.Logf("2560x1440 average Detect latency: %v across %d queries", avg, rounds*len(queries))
	if avg >= 2*time.Millisecond {
		t.Fatalf("Detect average latency %v exceeded 2ms budget", avg)
	}
}

func BenchmarkDetect2560x1440(b *testing.B) {
	img := build2560x1440Scene()
	pts := [][2]int{
		{520, 458},
		{600, 380},
		{1420, 368},
		{200, 200},
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		pt := pts[i%len(pts)]
		_ = Detect(img, pt[0], pt[1], DetectOptions{ExpandParent: i%5 == 0})
	}
}
