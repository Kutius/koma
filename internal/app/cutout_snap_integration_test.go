package app

import (
	"image"
	"image/color"
	"math"
	"os"
	"testing"

	"github.com/egoist/mygo/ui"

	"koma/internal/canvas"
	"koma/internal/cutout"
	"koma/internal/ocr"
	"koma/internal/winapi"
)

func fillRoundedRectForTest(img *image.RGBA, x0, y0, x1, y1, r float64, c color.RGBA) {
	b := img.Bounds()
	for y := max(b.Min.Y, int(math.Floor(y0))); y < min(b.Max.Y, int(math.Ceil(y1))); y++ {
		for x := max(b.Min.X, int(math.Floor(x0))); x < min(b.Max.X, int(math.Ceil(x1))); x++ {
			px, py := float64(x)+0.5, float64(y)+0.5
			cx := max(x0+r, min(x1-r, px))
			cy := max(y0+r, min(y1-r, py))
			dx, dy := px-cx, py-cy
			if dx*dx+dy*dy <= r*r+0.25 {
				img.SetRGBA(x, y, c)
			}
		}
	}
}

func strokeRoundedRectForTest(img *image.RGBA, x0, y0, x1, y1, r, thick float64, c color.RGBA) {
	b := img.Bounds()
	for y := max(b.Min.Y, int(math.Floor(y0))); y < min(b.Max.Y, int(math.Ceil(y1))); y++ {
		for x := max(b.Min.X, int(math.Floor(x0))); x < min(b.Max.X, int(math.Ceil(x1))); x++ {
			px, py := float64(x)+0.5, float64(y)+0.5
			cx := max(x0+r, min(x1-r, px))
			cy := max(y0+r, min(y1-r, py))
			dist := math.Hypot(px-cx, py-cy) - r
			if px >= x0+r && px <= x1-r {
				dist = max(y0-py, py-y1)
			} else if py >= y0+r && py <= y1-r {
				dist = max(x0-px, px-x1)
			}
			if dist <= 0.3 && dist >= -thick {
				img.SetRGBA(x, y, c)
			}
		}
	}
}

func drawSyntheticWordForTest(img *image.RGBA, x0, y0, count, glyphW, glyphH, gap int, c color.RGBA) {
	for i := range count {
		gx := x0 + i*(glyphW+gap)
		for dy := range glyphH {
			for dx := range glyphW {
				// Dense ink stem/bars with clear internal glyph contrast
				if dy < 2 || dy >= glyphH-2 || dy == glyphH/2 || dx < 2 || dx >= glyphW-2 {
					img.SetRGBA(gx+dx, y0+dy, c)
				}
			}
		}
	}
}

func makeSnapFixtureImage(w, h int) *image.RGBA {
	img := makeSolidTestImage(w, h, color.RGBA{R: 248, G: 250, B: 252, A: 255})

	// 1. Rounded blue pill button at (160, 100)..(320, 136), corner radius 14
	fillRoundedRectForTest(img, 160, 100, 320, 136, 14, color.RGBA{R: 37, G: 99, B: 235, A: 255})
	drawSyntheticWordForTest(img, 204, 112, 6, 7, 12, 3, color.RGBA{R: 255, G: 255, B: 255, A: 255})

	// 2. Standalone dark text phrase & second phrase on same line at y=220..234
	ink := color.RGBA{R: 15, G: 23, B: 42, A: 255}
	drawSyntheticWordForTest(img, 160, 220, 5, 8, 14, 2, ink)
	drawSyntheticWordForTest(img, 238, 220, 5, 8, 14, 2, ink)

	// 3. Outer white card (380, 90)..(580, 250) containing an inner green button (420, 120)..(520, 152)
	fillRoundedRectForTest(img, 380, 90, 580, 250, 10, color.RGBA{R: 255, G: 255, B: 255, A: 255})
	strokeRoundedRectForTest(img, 380, 90, 580, 250, 10, 2, color.RGBA{R: 148, G: 163, B: 184, A: 255})
	fillRoundedRectForTest(img, 420, 120, 520, 152, 8, color.RGBA{R: 16, G: 185, B: 129, A: 255})

	return img
}

func makeBandedCutoutImage(w, h int) *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	topCol := color.RGBA{R: 30, G: 64, B: 175, A: 255}
	midCol := color.RGBA{R: 220, G: 38, B: 38, A: 255}
	botCol := color.RGBA{R: 22, G: 163, B: 74, A: 255}
	for y := range h {
		c := botCol
		if y < h/3 {
			c = topCol
		} else if y < 2*h/3 {
			c = midCol
		}
		for x := range w {
			img.SetRGBA(x, y, c)
		}
	}
	return img
}

func TestOverlayKomaCutWorkflow(t *testing.T) {
	a := New()
	img := makeBandedCutoutImage(860, 520)
	ov := NewTestOverlayView(a, img, canvas.ToolSelect)
	ov.SetSelectionBounds(100, 60, 700, 420) // 600 x 360 selection
	ov.pane.annotations = []canvas.Annotation{
		{ID: 1, Kind: canvas.ToolRect, Start: canvas.PointF{X: 140, Y: 80}, End: canvas.PointF{X: 240, Y: 120}, Color: ui.Hex("#FFFFFF"), StrokeWidth: 3},
		{ID: 2, Kind: canvas.ToolRect, Start: canvas.PointF{X: 140, Y: 220}, End: canvas.PointF{X: 240, Y: 250}, Color: ui.Hex("#FFFFFF"), StrokeWidth: 3},
		{ID: 3, Kind: canvas.ToolRect, Start: canvas.PointF{X: 140, Y: 360}, End: canvas.PointF{X: 240, Y: 390}, Color: ui.Hex("#FFFFFF"), StrokeWidth: 3},
	}

	tt := newFastUITester(ov.View, 860, 520)
	tt.Frame()

	// Shortcut K activates ToolCutout and surfaces seam & axis chips in secondary bar.
	tt.Key(0, ui.KeyK)
	if ov.ActiveTool() != canvas.ToolCutout {
		t.Fatalf("expected K shortcut to activate ToolCutout, got %v", ov.ActiveTool())
	}
	for _, chip := range []string{"折痕", "撕线", "无痕", "自动", "横折", "竖折"} {
		if _, ok := tt.Find(chip); !ok {
			t.Fatalf("expected %q chip in ToolCutout sub-bar", chip)
		}
	}
	// Verify 完成 still fits inside the 860px viewport even with the added 抽帧 toolbar button.
	rDone, ok := tt.Find("完成")
	if !ok {
		t.Fatalf("expected 完成 CTA button on overlay toolbar")
	}
	if rDone.X+rDone.W > 860 {
		t.Fatalf("expected 完成 button inside 860 DIP viewport, got X=%.1f W=%.1f", rDone.X, rDone.W)
	}

	// Switch to seamless splice ("无痕") via chip click.
	if err := tt.Click("无痕"); err != nil {
		t.Fatalf("click 无痕 chip: %v", err)
	}
	if ov.pane.cutoutSeam != cutout.SeamNone {
		t.Fatalf("expected SeamNone after clicking 无痕, got %v", ov.pane.cutoutSeam)
	}

	// Right-click during cutout drag cancels without modifying selection.
	tt.Press(160, 200)
	tt.Move(620, 280)
	if !ov.pane.cutoutDragging {
		t.Fatalf("expected cutoutDragging=true during drag")
	}
	tt.RightClickAt(620, 280)
	if ov.pane.cutoutDragging {
		t.Fatalf("expected right-click to cancel cutoutDragging")
	}
	tt.CancelPress()
	if ov.pane.splicedImg != nil {
		t.Fatalf("canceled cutout should not create splicedImg")
	}

	// Esc during cutout drag also cancels without splicing.
	tt.Press(160, 200)
	tt.Move(620, 280)
	tt.Key(0, ui.KeyEscape)
	if ov.pane.cutoutDragging || ov.pane.splicedImg != nil {
		t.Fatalf("Esc during cutout drag should cancel without splicing or closing")
	}
	tt.CancelPress()
	if ov.Closed() {
		t.Fatalf("Esc during cutout drag should not close overlay")
	}

	// Drag a wide interior horizontal band across [160..620, 200..280] (local y=[140..220]).
	dragPoints(tt, 160, 200, 620, 280)

	if ov.pane.splicedImg == nil {
		t.Fatalf("expected splicedImg to be created after ToolCutout drag")
	}
	gotW, gotH := ov.pane.splicedImg.Bounds().Dx(), ov.pane.splicedImg.Bounds().Dy()
	wantCut := 80
	if gotW != 600 || gotH != 360-wantCut {
		t.Fatalf("expected spliced dimensions 600x%d, got %dx%d", 360-wantCut, gotW, gotH)
	}
	if ov.ActiveTool() != canvas.ToolCutout {
		t.Fatalf("expected to stay in ToolCutout for consecutive folds, got %v", ov.ActiveTool())
	}

	// Long screenshot & outer 8 resize handles must be disabled once spliced.
	if _, ok := tt.Find("长截图"); ok {
		t.Fatalf("expected 长截图 button hidden once splicedImg is active")
	}
	x0, y0, x1, y1 := ov.SelectionBounds()
	if m := ov.pane.hitHandle(x0-4, y0-4); m != dragNone {
		t.Fatalf("expected outer resize halo hit on spliced selection to be dragNone, got %v", m)
	}
	if m := ov.pane.hitHandle(x0, y0); m == dragResizeNW {
		t.Fatalf("expected corner hit on spliced selection never to return dragResizeNW")
	}
	if m := ov.pane.hitHandle(x0+20, y0+20); m != dragMove {
		t.Fatalf("expected interior hit on spliced selection to be dragMove, got %v", m)
	}

	// Annotations: ID=1 above stays at Y=80..120; ID=2 inside cut is removed; ID=3 below shifts -80 to Y=280..310.
	anns := ov.Annotations()
	if len(anns) != 2 || anns[0].ID != 1 || anns[1].ID != 3 {
		t.Fatalf("expected surviving annotations [ID=1, ID=3], got %+v", anns)
	}
	if anns[0].Start.Y != 80 || anns[1].Start.Y != float32(360-wantCut) {
		t.Fatalf("expected remapped Y=(80, %d), got (%.1f, %.1f)", 360-wantCut, anns[0].Start.Y, anns[1].Start.Y)
	}

	// Pressing K again toggles back to ToolSelect; dragMove moves selection and translates annotations identically while keeping dimensions intact.
	tt.Key(0, ui.KeyK)
	if ov.ActiveTool() != canvas.ToolSelect {
		t.Fatalf("expected pressing K again to toggle back to ToolSelect, got %v", ov.ActiveTool())
	}
	dragPoints(tt, x0+20, y0+20, x0+50, y0+40)
	nx0, ny0, nx1, ny1 := ov.SelectionBounds()
	if int(math.Round(float64(nx0-x0))) != 30 || int(math.Round(float64(ny0-y0))) != 20 ||
		int(math.Round(float64(nx1-x1))) != 30 || int(math.Round(float64(ny1-y1))) != 20 {
		t.Fatalf("expected spliced dragMove by (+30,+20), got (%.1f,%.1f,%.1f,%.1f)->(%.1f,%.1f,%.1f,%.1f)", x0, y0, x1, y1, nx0, ny0, nx1, ny1)
	}
	movedAnns := ov.Annotations()
	if movedAnns[0].Start.X != 170 || movedAnns[0].Start.Y != 100 {
		t.Fatalf("expected annotations glued to moved spliced selection (+30,+20), got %+v", movedAnns[0])
	}
	// Restore original position so subsequent undo/redo checks align cleanly.
	dragPoints(tt, nx0+20, ny0+20, x0+20, y0+20)

	// Final rendered export must match the exact compacted size.
	exported := ov.pane.renderFinalSelection(860, 520)
	if exported == nil || exported.Bounds().Dx() != 600 || exported.Bounds().Dy() != 360-wantCut {
		t.Fatalf("expected exported size 600x%d, got %v", 360-wantCut, exported.Bounds())
	}

	// Undo restores unspliced image, height 360, and all 3 original annotations.
	tt.Key(primaryMod, ui.KeyZ)
	if ov.pane.splicedImg != nil {
		t.Fatalf("expected Ctrl+Z to unfold splicedImg back to nil")
	}
	_, sy0, _, sy1 := ov.SelectionBounds()
	if int(math.Round(float64(sy1-sy0))) != 360 {
		t.Fatalf("expected unfolded selection height=360, got %.1f", sy1-sy0)
	}
	if len(ov.Annotations()) != 3 {
		t.Fatalf("expected Undo to restore all 3 annotations, got %d", len(ov.Annotations()))
	}

	// Redo refolds cleanly to 600x280 with 2 surviving annotations.
	tt.Key(primaryMod, ui.KeyY)
	if ov.pane.splicedImg == nil || ov.pane.splicedImg.Bounds().Dy() != 360-wantCut {
		t.Fatalf("expected Redo to refold height to %d", 360-wantCut)
	}
	if len(ov.Annotations()) != 2 {
		t.Fatalf("expected Redo to restore 2 remapped annotations, got %d", len(ov.Annotations()))
	}

	// Verify Live Text OCR host CoordOffset maps splicedImg-local words accurately into monitor pixels.
	host := ov.pane.liveOCRHost(860, 520)
	prepImg, prepReg := host.PrepareImage()
	if prepImg != ov.pane.splicedImg || prepReg != ov.pane.splicedImg.Bounds() {
		t.Fatalf("expected PrepareImage on spliced overlay to return splicedImg bounds, got %v", prepReg)
	}
	if off := host.CoordOffset(); off != image.Pt(100, 60) {
		t.Fatalf("expected CoordOffset=(100,60), got %v", off)
	}
	ov.pane.liveOCR.BeginLoading(ocr.EngineSystem, true)
	ov.pane.liveOCR.mu.Lock()
	ov.pane.liveOCR.gen++
	gen := ov.pane.liveOCR.gen
	ov.pane.liveOCR.pending = &pendingLiveOCRJob{
		gen:         gen,
		region:      prepReg,
		coordOffset: host.CoordOffset(),
		eng:         ocr.EngineSystem,
		res: winapi.OCRResult{
			Text:  "CutoutLine",
			Lines: []string{"CutoutLine"},
			Words: []winapi.OCRWord{{Text: "CutoutLine", Rect: image.Rect(20, 40, 140, 62)}},
		},
	}
	ov.pane.liveOCR.mu.Unlock()
	if closed := ov.pane.drainPendingLiveOCR(); closed {
		t.Fatalf("unexpected overlay close draining synthetic OCR")
	}
	if len(ov.pane.liveOCR.Lines) != 1 {
		t.Fatalf("expected 1 spliced Live OCR line, got %+v", ov.pane.liveOCR.Lines)
	}
	ln := ov.pane.liveOCR.Lines[0]
	if len(ln.RuneBoxes) == 0 || math.Abs(ln.RuneBoxes[0].X0-120) > 0.5 || ln.RuneBoxes[0].Y0 != 100 {
		t.Fatalf("expected RuneBoxes[0] shifted by (100,60) to (120,100), got %+v", ln.RuneBoxes)
	}
	if ln.Bounds.Min.X != 120 || ln.Bounds.Min.Y < 100 || ln.Bounds.Max.Y > 122 {
		t.Fatalf("expected tightened Bounds shifted inside [120.., 100..122], got %v", ln.Bounds)
	}
}

func TestStudioKomaCutWorkflow(t *testing.T) {
	a := New()
	ed := NewEditorState(a)
	img := makeBandedCutoutImage(640, 480)
	ed.loadOwnedImage(img, nil, "cutout-studio")
	ed.annotations = []canvas.Annotation{
		{ID: 1, Kind: canvas.ToolRect, Start: canvas.PointF{X: 40, Y: 40}, End: canvas.PointF{X: 120, Y: 80}, Color: ui.Hex("#FF3B30"), StrokeWidth: 3},
		{ID: 2, Kind: canvas.ToolRect, Start: canvas.PointF{X: 40, Y: 200}, End: canvas.PointF{X: 120, Y: 240}, Color: ui.Hex("#FF3B30"), StrokeWidth: 3},
		{ID: 3, Kind: canvas.ToolRect, Start: canvas.PointF{X: 40, Y: 380}, End: canvas.PointF{X: 120, Y: 420}, Color: ui.Hex("#FF3B30"), StrokeWidth: 3},
	}

	tt := newFastUITester(ed.View, 1120, 720)
	tt.Frame()

	// Shortcut K selects ToolCutout and displays secondary chips.
	tt.Key(0, ui.KeyK)
	if ed.ActiveTool() != canvas.ToolCutout {
		t.Fatalf("expected K shortcut to select ToolCutout, got %v", ed.ActiveTool())
	}
	for _, chip := range []string{"折痕", "撕线", "无痕"} {
		if _, ok := tt.Find(chip); !ok {
			t.Fatalf("expected %q chip in Studio ToolCutout bar", chip)
		}
	}

	toView := func(ix, iy float32) (float32, float32) {
		return ed.panX + ix*ed.zoom, ed.panY + iy*ed.zoom
	}

	// Esc while dragging cutout cancels without altering document.
	sx, sy := toView(80, 180)
	ex, ey := toView(540, 260)
	tt.Press(sx, sy)
	tt.Move(ex, ey)
	if !ed.cutoutDragging {
		t.Fatalf("expected cutoutDragging=true in Studio")
	}
	tt.Key(0, ui.KeyEscape)
	if ed.cutoutDragging || ed.baseImg.Bounds().Dy() != 480 {
		t.Fatalf("Esc should cancel cutout drag without altering 480px height")
	}
	tt.CancelPress()

	// Drag cutout band [80..540, 180..260] (removes 80 rows).
	sx, sy = toView(80, 180)
	ex, ey = toView(540, 260)
	dragPoints(tt, sx, sy, ex, ey)

	if ed.baseImg.Bounds().Dx() != 640 || ed.baseImg.Bounds().Dy() != 400 {
		t.Fatalf("expected Studio baseImg folded to 640x400, got %v", ed.baseImg.Bounds())
	}
	comp := ed.ExportComposite()
	if comp == nil || comp.Bounds().Dx() != 640 || comp.Bounds().Dy() != 400 {
		t.Fatalf("expected Studio ExportComposite=640x400, got %v", comp.Bounds())
	}
	anns := ed.Annotations()
	if len(anns) != 2 || anns[0].ID != 1 || anns[1].ID != 3 || anns[1].Start.Y != 300 {
		t.Fatalf("expected Studio remapped annotations [ID=1@Y=40, ID=3@Y=300], got %+v", anns)
	}

	// Undo/Redo restores baseImg & annotations symmetrically.
	tt.Key(primaryMod, ui.KeyZ)
	if ed.baseImg.Bounds().Dy() != 480 || len(ed.Annotations()) != 3 {
		t.Fatalf("expected Studio Undo to restore 480px height and 3 annotations, got h=%d anns=%d", ed.baseImg.Bounds().Dy(), len(ed.Annotations()))
	}
	tt.Key(primaryMod, ui.KeyY)
	if ed.baseImg.Bounds().Dy() != 400 || len(ed.Annotations()) != 2 {
		t.Fatalf("expected Studio Redo to refold to 400px and 2 annotations, got h=%d anns=%d", ed.baseImg.Bounds().Dy(), len(ed.Annotations()))
	}
}

func TestOverlaySmartMagneticSnapWorkflow(t *testing.T) {
	a := New()
	img := makeSnapFixtureImage(860, 520)
	ov := NewTestOverlayView(a, img, canvas.ToolRect)
	ov.SetSelectionBounds(100, 60, 740, 420)
	ov.pane.annotations = nil

	tt := newFastUITester(ov.View, 860, 520)
	tt.Frame()

	// Magnetic Snap defaults to ON and shows "磁吸" chip in ToolRect sub-bar.
	if !ov.pane.magneticSnap {
		t.Fatalf("expected magneticSnap default true")
	}
	if _, ok := tt.Find("磁吸"); !ok {
		t.Fatalf("expected 磁吸 chip in ToolRect sub-bar")
	}

	// 1. Single-click inside rounded pill button padding (174, 118) creates snapped rounded ToolRect.
	tt.ClickAt(174, 118)
	anns := ov.Annotations()
	if len(anns) != 1 || anns[0].Kind != canvas.ToolRect {
		t.Fatalf("expected single-click snap ToolRect, got %+v", anns)
	}
	if !anns[0].Rounded || anns[0].CornerRadius < 6 {
		t.Fatalf("expected snapped pill rect to carry Rounded=true CornerRadius>=6, got rounded=%v cr=%.1f", anns[0].Rounded, anns[0].CornerRadius)
	}
	if math.Abs(float64(anns[0].Start.X-160)) > 6 || math.Abs(float64(anns[0].End.X-320)) > 6 {
		t.Fatalf("expected snapped X bounds near [160..320], got [%.1f..%.1f]", anns[0].Start.X, anns[0].End.X)
	}

	// 2. Dragging >= 10px in ToolRect performs normal freehand drag without snapping.
	dragPoints(tt, 600, 300, 680, 350)
	anns = ov.Annotations()
	if len(anns) != 2 || anns[1].Kind != canvas.ToolRect {
		t.Fatalf("expected freehand drag to add 2nd ToolRect, got %+v", anns)
	}
	if math.Abs(float64(anns[1].Start.X-600)) > 2 || math.Abs(float64(anns[1].End.X-680)) > 2 {
		t.Fatalf("expected freehand ToolRect [600..680], got [%.1f..%.1f]", anns[1].Start.X, anns[1].End.X)
	}

	// Holding primaryMod suppresses snap even while magneticSnap is enabled.
	beforeCtrl := len(ov.Annotations())
	tt.ClickAtWith(primaryMod, 174, 118)
	if len(ov.Annotations()) != beforeCtrl {
		t.Fatalf("expected Ctrl/Cmd+click to suppress magnetic snap")
	}

	// Verify already-cached UIA child rects participate cleanly without COM calls
	// (placed at (600,200)-(710,270), cleanly clear of the bottom qq-main-bar).
	ov.pane.localWins = []localWinRect{
		{handle: 0xABCD, x0: 0, y0: 0, x1: 860, y1: 520, pxRect: image.Rect(0, 0, 860, 520)},
	}
	ov.pane.session.SetWindowElementsForTest(0xABCD, []winapi.SnapRect{
		{Title: "Group", Bounds: image.Rect(600, 200, 710, 270), Depth: 1},
	})
	uia := ov.pane.cachedUIARectsForSelection(655, 235, 860, 520)
	if len(uia) != 1 || uia[0] != image.Rect(600, 200, 710, 270) {
		t.Fatalf("expected cached UIA rect (600,200)-(710,270) intersecting selection, got %v", uia)
	}
	tt.ClickAt(655, 235)
	anns = ov.Annotations()
	if len(anns) != beforeCtrl+1 || anns[len(anns)-1].Start.X < 595 || anns[len(anns)-1].End.X > 715 {
		t.Fatalf("expected ToolRect to fuse cached UIA target near [600..710], got %+v", anns)
	}
	beforeCtrl = len(anns)

	// 4. ToolSpotlight single-click on pill snaps tightly with CornerRadius >= 6.
	tt.Key(0, ui.KeyS)
	if ov.ActiveTool() != canvas.ToolSpotlight {
		t.Fatalf("expected S to select ToolSpotlight")
	}
	tt.ClickAt(174, 118)
	anns = ov.Annotations()
	last := anns[len(anns)-1]
	if len(anns) != beforeCtrl+1 || last.Kind != canvas.ToolSpotlight || last.CornerRadius < 6 {
		t.Fatalf("expected ToolSpotlight snap with CornerRadius>=6, got %+v", last)
	}

	// 5. ToolHighlighter single-click on standalone text line (190, 227) creates 2-point horizontal highlight.
	tt.Key(0, ui.KeyH)
	beforeHL := len(ov.Annotations())
	tt.ClickAt(190, 227)
	anns = ov.Annotations()
	if len(anns) != beforeHL+1 || anns[len(anns)-1].Kind != canvas.ToolHighlighter || len(anns[len(anns)-1].Points) != 2 {
		t.Fatalf("expected ToolHighlighter magnetic snap with 2 horizontal points, got %+v", anns)
	}
	hl := anns[len(anns)-1]
	if math.Abs(float64(hl.Points[0].Y-hl.Points[1].Y)) > 0.5 || math.Abs(float64(hl.Points[1].X-hl.Points[0].X)) < 20 {
		t.Fatalf("expected clean horizontal highlighter stroke, got points=%+v", hl.Points)
	}

	// 6. ToolPixelate single-click on second text phrase (255, 227) with ZERO prior OCR redacts tightly.
	tt.Key(0, ui.KeyX)
	if len(ov.pane.ocrWords) != 0 {
		t.Fatalf("precondition failed: expected zero prior OCR words")
	}
	beforePx := len(ov.Annotations())
	tt.ClickAt(255, 227)
	anns = ov.Annotations()
	if len(anns) != beforePx+1 || anns[len(anns)-1].Kind != canvas.ToolPixelate {
		t.Fatalf("expected zero-OCR ToolPixelate snap on click, got %+v", anns)
	}

	// 7. ToolArrow drag aiming into pill perimeter anchors arrow tip outside/near left edge.
	tt.Key(0, ui.KeyA)
	beforeArrow := len(ov.Annotations())
	dragPoints(tt, 120, 118, 174, 118)
	anns = ov.Annotations()
	if len(anns) != beforeArrow+1 || anns[len(anns)-1].Kind != canvas.ToolArrow {
		t.Fatalf("expected ToolArrow annotation, got %+v", anns)
	}
	if anns[len(anns)-1].End.X >= 170 {
		t.Fatalf("expected ToolArrow tip anchored cleanly at pill perimeter (X<170), got X=%.1f", anns[len(anns)-1].End.X)
	}

	// 8. Toggling "磁吸" chip off disables single-click snap.
	tt.Key(0, ui.KeyR)
	if err := tt.Click("磁吸"); err != nil {
		t.Fatalf("click 磁吸 chip: %v", err)
	}
	if ov.pane.magneticSnap {
		t.Fatalf("expected clicking 磁吸 chip to toggle magneticSnap=false")
	}
	beforeOff := len(ov.Annotations())
	tt.ClickAt(174, 118)
	if len(ov.Annotations()) != beforeOff {
		t.Fatalf("expected no annotation on single-click when magneticSnap=false")
	}
}

func TestStudioSmartMagneticSnapWorkflow(t *testing.T) {
	a := New()
	ed := NewEditorState(a)
	img := makeSnapFixtureImage(640, 480)
	ed.loadOwnedImage(img, nil, "snap-studio")

	tt := newFastUITester(ed.View, 1120, 720)
	tt.Frame()

	toView := func(ix, iy float32) (float32, float32) {
		return ed.panX + ix*ed.zoom, ed.panY + iy*ed.zoom
	}

	// ToolRect: single-click rounded pill button (174, 118).
	tt.Key(0, ui.KeyR)
	if _, ok := tt.Find("磁吸"); !ok {
		t.Fatalf("expected 磁吸 chip in Studio ToolRect bar")
	}
	px, py := toView(174, 118)
	tt.ClickAt(px, py)
	anns := ed.Annotations()
	if len(anns) != 1 || anns[0].Kind != canvas.ToolRect || !anns[0].Rounded || anns[0].CornerRadius < 6 {
		t.Fatalf("expected Studio ToolRect snap onto pill button, got %+v", anns)
	}

	// Alt-expand on inner green button (440, 136) expands snap to enclosing card (~380..580).
	gx, gy := toView(440, 136)
	tt.ClickAtWith(ui.Alt, gx, gy)
	anns = ed.Annotations()
	if len(anns) != 2 || anns[1].End.X-anns[1].Start.X < 150 {
		t.Fatalf("expected Alt+click to expand snap to outer card width >=150, got %+v", anns)
	}

	// ToolSpotlight single-click on pill creates rounded spotlight annotation.
	tt.Key(0, ui.KeyS)
	if _, ok := tt.Find("聚光灯"); !ok {
		t.Fatalf("expected Studio ToolSpotlight bar")
	}
	tt.ClickAt(px, py)
	anns = ed.Annotations()
	if len(anns) != 3 || anns[2].Kind != canvas.ToolSpotlight || anns[2].CornerRadius < 6 {
		t.Fatalf("expected Studio ToolSpotlight snap, got %+v", anns)
	}

	// ToolHighlighter single-click on text line creates 2-point horizontal stroke.
	tt.Key(0, ui.KeyH)
	hx, hy := toView(190, 227)
	tt.ClickAt(hx, hy)
	anns = ed.Annotations()
	if len(anns) != 4 || anns[3].Kind != canvas.ToolHighlighter || len(anns[3].Points) != 2 {
		t.Fatalf("expected Studio ToolHighlighter snap, got %+v", anns)
	}

	// ToolPixelate single-click with zero prior OCR redacts tightly.
	tt.Key(0, ui.KeyX)
	rx, ry := toView(255, 227)
	tt.ClickAt(rx, ry)
	anns = ed.Annotations()
	if len(anns) != 5 || anns[4].Kind != canvas.ToolPixelate {
		t.Fatalf("expected Studio zero-OCR ToolPixelate snap, got %+v", anns)
	}

	// Turning 磁吸 off disables single-click snap, while freehand drag >= 15px still draws.
	tt.Key(0, ui.KeyR)
	if err := tt.Click("磁吸"); err != nil {
		t.Fatalf("Studio click 磁吸 chip: %v", err)
	}
	if ed.magneticSnap {
		t.Fatalf("expected Studio magneticSnap=false after chip click")
	}
	tt.ClickAt(px, py)
	if len(ed.Annotations()) != 5 {
		t.Fatalf("expected no annotation when Studio magneticSnap=false, got %d", len(ed.Annotations()))
	}
	fx0, fy0 := toView(50, 320)
	fx1, fy1 := toView(140, 380)
	dragPoints(tt, fx0, fy0, fx1, fy1)
	if len(ed.Annotations()) != 6 {
		t.Fatalf("expected freehand drag to work while magneticSnap=false")
	}
}

func TestSignatureFeaturesVisualPreview(t *testing.T) {
	dumpDir := os.Getenv("KOMA_PREVIEW_DIR")
	if dumpDir == "" {
		return
	}
	a := New()
	sample := GenerateSampleCanvas()

	// 1. Live Koma Cut drag preview + ToolCutout sub-bar on QQ overlay
	ovCut := NewTestOverlayView(a, sample, canvas.ToolCutout)
	ovCut.SetSelectionBounds(120, 40, 820, 430)
	ovCut.pane.annotations = nil
	ttCut := newGlassPreviewTester(ovCut.View, 860, 520)
	ttCut.Frame()
	ttCut.Press(160, 145)
	ttCut.Move(780, 255)
	savePreview(t, dumpDir, "v3_12_koma_cut_live_preview.png", ttCut.Image())
	ttCut.Release(780, 255)
	savePreview(t, dumpDir, "v3_12b_koma_cut_spliced_overlay.png", ttCut.Image())
	if exp := ovCut.pane.renderFinalSelection(860, 520); exp != nil {
		savePreview(t, dumpDir, "v3_12c_koma_cut_exported_crease.png", exp)
	}

	// Also render SeamTear on a clean light document/table card
	lightTableSVG := ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" width="640" height="420" viewBox="0 0 640 420">
  <rect width="640" height="420" fill="#F8FAFC"/>
  <rect x="24" y="20" width="592" height="380" rx="12" fill="#FFFFFF" stroke="#E2E8F0" stroke-width="1.5"/>
  <rect x="25" y="21" width="590" height="44" rx="11" fill="#F1F5F9"/>
  <text x="48" y="48" fill="#0F172A" font-family="Consolas, monospace" font-size="14" font-weight="700">$ go test -race ./...   (Row 1: Command)</text>
  <text x="48" y="96" fill="#94A3B8" font-family="Consolas, monospace" font-size="13">ok   koma/internal/winapi    0.412s  [42 noisy lines...]</text>
  <text x="48" y="136" fill="#94A3B8" font-family="Consolas, monospace" font-size="13">ok   koma/internal/glasswork 0.188s  [compiling shaders...]</text>
  <text x="48" y="176" fill="#94A3B8" font-family="Consolas, monospace" font-size="13">ok   koma/internal/stitch    0.531s  [verbose output...]</text>
  <text x="48" y="216" fill="#94A3B8" font-family="Consolas, monospace" font-size="13">ok   koma/internal/ocr       0.744s  [loading models...]</text>
  <rect x="40" y="294" width="560" height="42" rx="8" fill="#FEF2F2" stroke="#FECACA" stroke-width="1"/>
  <text x="56" y="320" fill="#DC2626" font-family="Consolas, monospace" font-size="14" font-weight="700">FAIL: panic at sync_worker.go:184 — deadlock detected</text>
  <text x="48" y="368" fill="#475569" font-family="Consolas, monospace" font-size="13">exit status 1</text>
</svg>`))
	lightImg := lightTableSVG.Image(640, 420, color.White)
	for i := 3; i < len(lightImg.Pix); i += 4 {
		lightImg.Pix[i] = 255
	}
	band := cutout.ResolveBand(640, 420, 40, 72, 600, 276, cutout.AxisForceHoriz, false)
	savePreview(t, dumpDir, "v3_12d_koma_cut_light_crease.png", cutout.Apply(lightImg, band, cutout.SeamCrease, 1.0))
	savePreview(t, dumpDir, "v3_12e_koma_cut_light_tear.png", cutout.Apply(lightImg, band, cutout.SeamTear, 1.0))

	// 2. Smart Magnetic Snap hover preview + one-click snapped result on Studio
	ed := NewEditorState(a)
	ed.LoadImage(sample, "磁吸预览")
	ed.tool = canvas.ToolRect
	ttSnap := newGlassPreviewTester(ed.View, 1220, 780)
	ttSnap.Frame()
	// Hover over "Deploy Now" button at ~(760, 42) in sample (860x520)
	vx := ed.panX + 760*ed.zoom
	vy := ed.panY + 42*ed.zoom
	ttSnap.Move(vx, vy)
	ttSnap.Frame()
	savePreview(t, dumpDir, "v3_13_smart_snap_hover_studio.png", ttSnap.Image())
	// Click to snap onto "Deploy Now" button, then hover "14.2 ms" text at ~(310, 140)
	ttSnap.ClickAt(vx, vy)
	ttSnap.Move(ed.panX+310*ed.zoom, ed.panY+140*ed.zoom)
	ttSnap.Frame()
	savePreview(t, dumpDir, "v3_13b_smart_snap_clicked_studio.png", ttSnap.Image())
}

