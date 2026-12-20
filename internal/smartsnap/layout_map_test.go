package smartsnap

import (
	"image"
	"image/color"
	"runtime"
	"testing"
	"weak"
)

// makeDarkChatFixture creates a synthetic dark-mode app scene with:
// - Left sidebar (x=0..180, RGB 17,17,20) containing a multi-item list and a small single-line label
// - Main chat pane (x=180..900, RGB 7,7,8) containing:
//   - Small single-line meta label ("Thought for 14s", ~90px wide -> must be filtered out)
//   - Two-line intro paragraph (y=90..124, w=480 -> must be kept as one continuous paragraph)
//   - Heading + 2 indented bullet lines (y=150..226 -> must be grouped into one section block)
//   - Dark elevated bottom composer card (x=280..800, y=420..486, RGB 21,21,26 -> must be kept)
func makeDarkChatFixture() *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, 900, 520))
	fill := func(x0, y0, x1, y1 int, c color.RGBA) {
		for y := y0; y < y1; y++ {
			for x := x0; x < x1; x++ {
				img.SetRGBA(x, y, c)
			}
		}
	}
	drawFakeText := func(x0, y0, width, height int, fg color.RGBA) {
		for x := x0; x < x0+width; x += 6 {
			for dy := 0; dy < height; dy++ {
				for dx := 0; dx < 4 && x+dx < x0+width; dx++ {
					img.SetRGBA(x+dx, y0+dy, fg)
				}
			}
		}
	}
	drawBullet := func(x0, y0 int, fg color.RGBA) {
		fill(x0, y0+3, x0+4, y0+7, fg)
	}

	sidebarBg := color.RGBA{17, 17, 20, 255}
	mainBg := color.RGBA{7, 7, 8, 255}
	cardBg := color.RGBA{21, 21, 26, 255}
	textFg := color.RGBA{225, 228, 234, 255}
	mutedFg := color.RGBA{145, 150, 160, 255}

	fill(0, 0, 180, 520, sidebarBg)
	fill(180, 0, 900, 520, mainBg)

	// Sidebar list (5 uniform items)
	for i := range 5 {
		drawFakeText(16, 120+i*22, 140, 10, mutedFg)
	}
	// Small single-line bottom settings label in sidebar (should be filtered out)
	drawFakeText(16, 480, 64, 10, mutedFg)

	// Main pane: small single-line meta label ("Thought for 14s") -> filtered out
	drawFakeText(280, 46, 90, 10, mutedFg)

	// Main pane: 2-line intro paragraph (gap = 5px) -> merged into one paragraph block
	drawFakeText(280, 90, 480, 11, textFg)
	drawFakeText(280, 106, 320, 11, textFg)

	// Main pane: Section heading + 2 indented bullets (gap = 12px & 6px) -> merged into one section block
	drawFakeText(280, 150, 260, 11, textFg)
	drawBullet(308, 173, textFg)
	drawFakeText(318, 173, 420, 11, textFg)
	drawBullet(308, 190, textFg)
	drawFakeText(318, 190, 440, 11, textFg)

	// Main pane: dark elevated composer card
	fill(280, 420, 800, 486, cardBg)
	drawFakeText(298, 436, 220, 10, mutedFg)

	return img
}

func TestLayoutMapDarkModeBlocksGapStabilityAndNoiseFilter(t *testing.T) {
	img := makeDarkChatFixture()
	lm := BuildLayoutMap(img, img.Bounds(), 1.0, nil)

	// 1. Small single-line meta label ("Thought for 14s") is filtered out (宁缺毋滥).
	if got := lm.Query(320, 51, false); got.Valid {
		t.Fatalf("expected small single-line meta label to be filtered out, got %+v", got)
	}

	// 2. Two-line intro paragraph snaps cleanly both on line 1 AND inside the 5px inter-line gap!
	pLine1 := lm.Query(420, 95, false)
	pGap := lm.Query(420, 103, false)
	if !pLine1.Valid || !pGap.Valid || pLine1.Rect != pGap.Rect {
		t.Fatalf("expected continuous paragraph block across inter-line gap: line1=%+v gap=%+v", pLine1, pGap)
	}
	if pLine1.Rect.Min.Y > 90 || pLine1.Rect.Max.Y < 117 || pLine1.Rect.Dx() < 460 {
		t.Fatalf("expected intro paragraph to span both lines, got %v", pLine1.Rect)
	}

	// 3. Heading + 2 indented bullets merge into one cohesive Section block, stable across bullet gap.
	secHead := lm.Query(340, 155, false)
	secGap := lm.Query(400, 186, false)
	if !secHead.Valid || !secGap.Valid || secHead.Rect != secGap.Rect {
		t.Fatalf("expected cohesive section across heading & bullet gap: head=%+v gap=%+v", secHead, secGap)
	}
	if secHead.Rect.Min.Y > 150 || secHead.Rect.Max.Y < 201 {
		t.Fatalf("expected section rect to cover heading through last bullet, got %v", secHead.Rect)
	}

	// 4. Low-contrast dark elevated composer card is detected accurately.
	comp := lm.Query(520, 452, false)
	if !comp.Valid || comp.Rect.Dx() < 500 || comp.Rect.Dy() < 60 {
		t.Fatalf("expected dark composer card (~520x66), got %+v", comp)
	}

	// 5. Sidebar list is grouped cleanly, and Alt steps up to enclosing sidebar panel.
	sbList := lm.Query(80, 165, false)
	if !sbList.Valid || sbList.Rect.Dy() < 90 {
		t.Fatalf("expected grouped sidebar list block, got %+v", sbList)
	}
	sbParent := lm.Query(80, 165, true)
	if !sbParent.Valid || sbParent.Rect.Dy() < 480 || sbParent.Rect.Max.X > 186 {
		t.Fatalf("expected Alt expandParent to step up to full sidebar panel, got %+v", sbParent)
	}

	// 6. Blank main margin stays quiet on default hover (freehand-friendly), while Alt selects main pane.
	if blank := lm.Query(220, 320, false); blank.Valid {
		t.Fatalf("expected empty main margin to stay quiet without Alt, got %+v", blank)
	}
	if mainPane := lm.Query(220, 320, true); !mainPane.Valid || mainPane.Rect.Dx() < 680 {
		t.Fatalf("expected Alt on main margin to select main pane, got %+v", mainPane)
	}

	// 7. Hysteresis keeps locked block steady inside 6px exit margin without dropping out.
	held := lm.QueryWithHysteresis(420, pLine1.Rect.Max.Y+4, false, pLine1)
	if !held.Valid || held.Rect != pLine1.Rect {
		t.Fatalf("expected hysteresis to hold paragraph within 4px exit margin, got %+v", held)
	}
	released := lm.QueryWithHysteresis(420, pLine1.Rect.Max.Y+20, false, pLine1)
	if released.Valid {
		t.Fatalf("expected hysteresis to release once cursor moves 20px into empty gap, got %+v", released)
	}
}

func TestLayoutMapReleasesSourceImageForGC(t *testing.T) {
	var wp weak.Pointer[image.RGBA]
	var lm *LayoutMap
	func() {
		img := makeDarkChatFixture()
		wp = weak.Make(img)
		lm = BuildLayoutMap(img, img.Bounds(), 1.0, nil)
	}()
	if lm == nil || !lm.Query(520, 452, false).Valid {
		t.Fatalf("expected valid cached LayoutMap")
	}
	for range 8 {
		runtime.GC()
		if wp.Value() == nil {
			return
		}
	}
	t.Fatalf("LayoutMap retained a strong reference to source *image.RGBA")
}

func TestLayoutMapAndDetectHighDPINoPanic(t *testing.T) {
	// Repro for #19 (macOS Retina scale=2.0 panic when selecting ToolRect):
	// contrasting header/top-edge pixels at y=0..3 caused gy-vOff < 0 in detectSurfaceCardsInPanel.
	img := makeDarkChatFixture()
	// Paint a bright high-contrast strip right at the top edge (y=0..5) and bottom/left/right edges.
	b := img.Bounds()
	for y := 0; y < 6; y++ {
		for x := 0; x < b.Dx(); x++ {
			off := y*img.Stride + x*4
			img.Pix[off] = 240
			img.Pix[off+1] = 240
			img.Pix[off+2] = 245
			img.Pix[off+3] = 255
		}
	}
	regions := []image.Rectangle{
		b,
		image.Rect(0, 0, 240, 160),
		image.Rect(40, 20, 440, 320),
	}
	for _, scale := range []float32{1.0, 1.25, 1.5, 2.0, 3.0, 4.0} {
		for _, reg := range regions {
			lm := BuildLayoutMap(img, reg, scale, nil)
			if lm == nil {
				t.Fatalf("scale=%.2f reg=%v: nil LayoutMap", scale, reg)
			}
			cx, cy := (reg.Min.X+reg.Max.X)/2, (reg.Min.Y+reg.Max.Y)/2
			_ = lm.Query(cx, cy, false)
			_ = lm.Query(reg.Min.X+1, reg.Min.Y+1, true)
			_ = Detect(img, cx, cy, DetectOptions{Region: reg, LayoutOnly: true, LayoutMap: lm, Scale: scale})
			_ = Detect(img, cx, cy, DetectOptions{Region: reg, LayoutOnly: false, Scale: scale})
		}
	}
}
