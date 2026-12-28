package app

import (
	"image"
	"image/color"
	"math"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"koma/internal/canvas"
	"koma/internal/smartsnap"
	"koma/internal/winapi"
)

func TestFormatPickedColorFormats(t *testing.T) {
	if got := FormatPickedColor(255, 59, 48, ColorFormatHEX); got != "#FF3B30" {
		t.Fatalf("HEX = %q, want #FF3B30", got)
	}
	if got := FormatPickedColor(255, 59, 48, ColorFormatRGB); got != "rgb(255, 59, 48)" {
		t.Fatalf("RGB = %q, want rgb(255, 59, 48)", got)
	}
	if got := FormatPickedColor(255, 59, 48, ColorFormatHSL); got != "hsl(3, 100%, 59%)" {
		t.Fatalf("HSL = %q, want hsl(3, 100%%, 59%%)", got)
	}
}

func TestPhase1OverlayHandleResizeDuplicateEyedropperAndCounter(t *testing.T) {
	a := New()
	img := makeTwoToneTestImage(860, 520)
	h := NewTestOverlayView(a, img, canvas.ToolRect)
	h.pane.annotations = nil
	h.pane.selectedIdx = -1

	tt := newFastUITester(h.View, 860, 520)

	// 1. Draw a rectangle inside selection (140,70)-(740,410)
	dragPoints(tt, 200, 120, 320, 200)
	if len(h.pane.annotations) != 1 {
		t.Fatalf("expected 1 rect annotation, got %d", len(h.pane.annotations))
	}
	if h.pane.selectedIdx != 0 {
		t.Fatalf("newly drawn annotation should be selected, got %d", h.pane.selectedIdx)
	}

	// 2. While STILL in ToolRect, drag the SE handle at (320,200) -> (380,250) (handle precedence!)
	dragPoints(tt, 320, 200, 380, 250)
	if len(h.pane.annotations) != 1 {
		t.Fatalf("dragging selected handle while in ToolRect should resize instead of creating a new rect, got %d anns", len(h.pane.annotations))
	}
	ann := h.pane.annotations[0]
	if math.Abs(float64(ann.End.X-380)) > 2 || math.Abs(float64(ann.End.Y-250)) > 2 {
		t.Fatalf("expected resized End near (380,250), got (%.1f,%.1f)", ann.End.X, ann.End.Y)
	}

	// 3. PrimaryMod+D duplicates selected annotation with +16px offset
	tt.Key(primaryMod, ui.KeyD)
	if len(h.pane.annotations) != 2 {
		t.Fatalf("expected %sD to duplicate annotation, got %d", primaryModPrefix, len(h.pane.annotations))
	}
	if h.pane.selectedIdx != 1 {
		t.Fatalf("expected duplicated annotation to be selected, got %d", h.pane.selectedIdx)
	}
	if math.Abs(float64(h.pane.annotations[1].Start.X-216)) > 2 {
		t.Fatalf("expected duplicated Start.X ~216, got %.1f", h.pane.annotations[1].Start.X)
	}

	// 4. Press I to activate eyedropper, click pixel (450, 250) -> picks RGB(220,112,44)
	tt.Key(0, ui.KeyI)
	if !h.pane.eyedropperActive {
		t.Fatalf("expected I to activate eyedropper")
	}
	tt.ClickAt(450, 250)
	if h.pane.eyedropperActive {
		t.Fatalf("expected click to complete eyedropper sampling")
	}
	picked := h.pane.activeColor()
	if picked.R != 220 || picked.G != 112 || picked.B != 44 {
		t.Fatalf("expected sampled color (220,112,44), got (%d,%d,%d)", picked.R, picked.G, picked.B)
	}
	if h.pane.annotations[1].Color != picked {
		t.Fatalf("expected selected annotation color to update to sampled color")
	}

	// 5. Press S to toggle ToolSpotlight in overlay
	tt.Key(0, ui.KeyS)
	if h.pane.activeTool != canvas.ToolSpotlight {
		t.Fatalf("expected S to activate ToolSpotlight in overlay, got %v", h.pane.activeTool)
	}

	// 6. Counter auto-decrement when deleting the latest stamped counter
	h.pane.toggleTool(canvas.ToolCounter)
	h.pane.placeCounter(220, 150) // #1
	h.pane.placeCounter(260, 150) // #2
	if h.pane.nextCounter != 3 {
		t.Fatalf("expected nextCounter=3, got %d", h.pane.nextCounter)
	}
	h.pane.deleteAnnotationAt(len(h.pane.annotations) - 1)
	if h.pane.nextCounter != 2 {
		t.Fatalf("expected deleting latest counter #2 to decrement nextCounter back to 2, got %d", h.pane.nextCounter)
	}
}

func TestPhase1StudioArrowEndpointHandleAndDuplicate(t *testing.T) {
	a := New()
	img := makeTwoToneTestImage(800, 500)
	a.editor.LoadImage(img, "phase1-test")
	a.editor.selectTool(canvas.ToolArrow)

	tt := newFastUITester(a.editor.View, 1000, 700)
	tt.Frame()

	imgToView := func(ix, iy float32) (float32, float32) {
		return a.editor.panX + ix*a.editor.zoom, a.editor.panY + iy*a.editor.zoom
	}

	sx, sy := imgToView(120, 120)
	ex, ey := imgToView(280, 120)
	dragPoints(tt, sx, sy, ex, ey)
	if len(a.editor.annotations) != 1 {
		t.Fatalf("expected 1 arrow annotation in Studio, got %d", len(a.editor.annotations))
	}
	if a.editor.selectedIdx != 0 {
		t.Fatalf("expected new Studio arrow to be selected, got %d", a.editor.selectedIdx)
	}

	// Drag arrow End handle to (340, 220)
	nx, ny := imgToView(340, 220)
	dragPoints(tt, ex, ey, nx, ny)
	if len(a.editor.annotations) != 1 {
		t.Fatalf("dragging arrow endpoint handle should redirect instead of creating a new arrow, got %d", len(a.editor.annotations))
	}
	arr := a.editor.annotations[0]
	if math.Abs(float64(arr.End.X-340)) > 4 || math.Abs(float64(arr.End.Y-220)) > 4 {
		t.Fatalf("expected redirected arrow End near (340,220), got (%.1f,%.1f)", arr.End.X, arr.End.Y)
	}

	// PrimaryMod+D duplicate in Studio
	tt.Key(primaryMod, ui.KeyD)
	if len(a.editor.annotations) != 2 {
		t.Fatalf("expected %sD in Studio to duplicate arrow, got %d", primaryModPrefix, len(a.editor.annotations))
	}
}

func TestPhase2OverlayLoupeDrawDetachAndZoomStep(t *testing.T) {
	a := New()
	img := makeTwoToneTestImage(860, 520)
	h := NewTestOverlayView(a, img, canvas.ToolSelect)
	h.pane.annotations = nil
	h.pane.selectedIdx = -1

	tt := newFastUITester(h.View, 860, 520)

	// Press Z to activate ToolLoupe
	tt.Key(0, ui.KeyZ)
	if h.pane.activeTool != canvas.ToolLoupe {
		t.Fatalf("expected Z to activate ToolLoupe, got %v", h.pane.activeTool)
	}

	// Drag out a circular loupe lens at (200,120)-(300,220) (center 250,170)
	dragPoints(tt, 200, 120, 300, 220)
	if len(h.pane.annotations) != 1 || h.pane.annotations[0].Kind != canvas.ToolLoupe {
		t.Fatalf("expected 1 ToolLoupe annotation, got %+v", h.pane.annotations)
	}
	if h.pane.annotations[0].LoupeZoom != 2.0 {
		t.Fatalf("expected default loupe zoom 2.0, got %.1f", h.pane.annotations[0].LoupeZoom)
	}

	// Press ']' to step magnification 2x -> 3x
	tt.Key(0, ui.KeyBracketRight)
	if h.pane.annotations[0].LoupeZoom != 3.0 {
		t.Fatalf("expected ']' to step loupe zoom to 3.0, got %.1f", h.pane.annotations[0].LoupeZoom)
	}

	// Drag focal target handle from lens center (250,170) -> (450,250)
	dragPoints(tt, 250, 170, 450, 250)
	lp := h.pane.annotations[0]
	if !lp.HasLoupeTarget || math.Abs(float64(lp.LoupeTarget.X-450)) > 4 || math.Abs(float64(lp.LoupeTarget.Y-250)) > 4 {
		t.Fatalf("expected detached loupe target near (450,250), got Has=%v Target=%+v", lp.HasLoupeTarget, lp.LoupeTarget)
	}
}

func TestPhase2RepeatLastRegionViaRShortcut(t *testing.T) {
	a := New()
	img := makeTwoToneTestImage(860, 520)
	want := image.Rect(160, 90, 520, 330)
	a.RecordLastCaptureRegion("", want)
	if !a.HasLastCaptureRegion() {
		t.Fatalf("expected HasLastCaptureRegion() to be true")
	}

	p := newTestOverlayPane(a, img, captureModeArea)
	tt := newFastUITester(p.view, 860, 520)
	if p.hasSelection {
		t.Fatalf("expected no initial selection before pressing R")
	}

	tt.Key(0, ui.KeyR)
	if !p.hasSelection {
		t.Fatalf("expected pressing R before selection to restore last capture region")
	}
	got := p.selectionPxRect(860, 520)
	if got != want {
		t.Fatalf("restored selection = %v, want %v", got, want)
	}
}

func TestOverlayInlineTextSelectionMoveAndNudge(t *testing.T) {
	a := New()
	img := GenerateSampleCanvas()
	ov := NewTestOverlayView(a, img, canvas.ToolText)
	tt := newFastUITester(ov.View, 860, 520)

	initCount := len(ov.Annotations())

	// 1. Clicking inside selection with ToolText opens inline text editor at canvas point
	tt.ClickAt(320, 220)
	if !ov.TextEditing() {
		t.Fatalf("expected inline text editor to open after clicking canvas with ToolText")
	}
	tt.Type("Hello Koma")

	// 1b. Dragging the inline text editor's left grip moves the text position while still typing!
	// Inline wrap left is dipX - inlineTextOriginOffX(36) = 284, top is dipY - inlineTextOriginOffY(7) = 213.
	tt.Press(299, 228)
	tt.Move(349, 258)
	tt.Release(349, 258)
	if !ov.TextEditing() {
		t.Fatalf("dragging inline text grip should keep inline text editor open")
	}

	tt.Key(0, ui.KeyEnter)
	if ov.TextEditing() {
		t.Fatalf("expected Enter to commit inline text editor")
	}
	anns := ov.Annotations()
	if len(anns) != initCount+1 {
		t.Fatalf("expected %d annotations after inline text commit, got %d", initCount+1, len(anns))
	}
	last := anns[len(anns)-1]
	if last.Kind != canvas.ToolText || last.Text != "Hello Koma" {
		t.Fatalf("unexpected committed text annotation: %+v", last)
	}
	if last.Start.X < 365 || last.Start.Y < 245 {
		t.Fatalf("expected inline drag to move text before commit (from 320,220 by +50,+30), got Start=%+v", last.Start)
	}

	// 1c. While still in ToolText mode, dragging the committed text annotation moves it directly!
	beforeX, beforeY := last.Start.X, last.Start.Y
	dragX, dragY := beforeX+20, beforeY+12
	tt.Press(dragX, dragY)
	tt.Move(dragX+40, dragY+25)
	tt.Release(dragX+40, dragY+25)
	if ov.TextEditing() {
		t.Fatalf("dragging committed text in ToolText mode should move it, not open inline editor")
	}
	anns = ov.Annotations()
	moved := anns[len(anns)-1]
	if moved.Start.X < beforeX+35 || moved.Start.Y < beforeY+20 {
		t.Fatalf("expected committed text drag in ToolText to move annotation by ~(+40,+25): before=(%.1f,%.1f) after=(%.1f,%.1f)",
			beforeX, beforeY, moved.Start.X, moved.Start.Y)
	}

	// 1d. Clicking already-selected text without dragging re-opens inline text edit; clicking inline confirm button commits cleanly
	tt.ClickAt(moved.Start.X+20, moved.Start.Y+12)
	if !ov.TextEditing() {
		t.Fatalf("expected single click on selected text without dragging to re-open inline editor")
	}
	if err := tt.Click("确认文字"); err != nil {
		t.Fatalf("clicking inline text confirm button failed: %v", err)
	}
	if ov.TextEditing() {
		t.Fatalf("clicking inline text confirm button should commit cleanly")
	}
	// Re-open and verify clicking empty canvas commits without spawning a second text box
	tt.ClickAt(moved.Start.X+20, moved.Start.Y+12)
	if !ov.TextEditing() {
		t.Fatalf("expected re-open of inline editor")
	}
	tt.ClickAt(200, 350)
	if ov.TextEditing() {
		t.Fatalf("clicking empty canvas while editing should commit cleanly without immediately opening a second text box")
	}

	// 1e. Bracket keys ] / [ step font size cleanly across wide typographic range (12..72px) and live-update selected text
	beforeFS := ov.Annotations()[len(ov.Annotations())-1].FontSize
	tt.Key(0, ui.KeyBracketRight)
	tt.Key(0, ui.KeyBracketRight)
	afterFS := ov.Annotations()[len(ov.Annotations())-1].FontSize
	if afterFS <= beforeFS+4 {
		t.Fatalf("expected ] key to enlarge selected text font size: before=%.1f after=%.1f", beforeFS, afterFS)
	}
	tt.Key(0, ui.KeyBracketLeft)
	steppedBack := ov.Annotations()[len(ov.Annotations())-1].FontSize
	if steppedBack >= afterFS {
		t.Fatalf("expected [ key to shrink selected text font size: before=%.1f after=%.1f", afterFS, steppedBack)
	}

	// 2. Delete removes the currently selected annotation
	tt.Key(0, ui.KeyDelete)
	if got := len(ov.Annotations()); got != initCount {
		t.Fatalf("expected Delete to remove selected text annotation: got %d, want %d", got, initCount)
	}

	// 2b. Counter tool (folded into "更多" by default): activate from overflow menu,
	// verify temporary active slot appears on main bar, and verify dragging moves without duplicating!
	if err := tt.Click("更多"); err != nil {
		t.Fatalf("overlay click 更多 failed: %v", err)
	}
	if err := tt.Click("序号"); err != nil {
		t.Fatalf("overlay overflow click 序号 failed: %v", err)
	}
	beforeCounters := len(ov.Annotations())
	// Existing demo counter #1 is at (242, 84)
	tt.Press(242, 84)
	tt.Move(282, 114)
	tt.Release(282, 114)
	afterCounterAnns := ov.Annotations()
	if len(afterCounterAnns) != beforeCounters {
		t.Fatalf("dragging existing counter in ToolCounter should move it without creating duplicate: got %d want %d", len(afterCounterAnns), beforeCounters)
	}
	if afterCounterAnns[3].Start.X < 275 || afterCounterAnns[3].Start.Y < 108 {
		t.Fatalf("expected dragged counter to move to ~(282,114), got %+v", afterCounterAnns[3].Start)
	}
	// Reset selection back to none via the temporary active 序号 slot on main bar for nudge test below
	tt.Click("序号")
	tt.ClickAt(500, 300)

	// 3. Keyboard 1px selection nudge & Shift resize
	x0, y0, x1, y1 := ov.SelectionBounds()
	tt.Key(0, ui.KeyRight)
	nx0, ny0, nx1, ny1 := ov.SelectionBounds()
	if nx0 <= x0 || nx1 <= x1 || ny0 != y0 || ny1 != y1 {
		t.Fatalf("expected Right arrow to move selection right: before=(%.1f,%.1f,%.1f,%.1f) after=(%.1f,%.1f,%.1f,%.1f)",
			x0, y0, x1, y1, nx0, ny0, nx1, ny1)
	}
	tt.Key(ui.Shift, ui.KeyDown)
	sx0, sy0, sx1, sy1 := ov.SelectionBounds()
	if sx0 != nx0 || sy0 != ny0 || sx1 != nx1 || sy1 <= ny1 {
		t.Fatalf("expected Shift+Down to expand selection bottom: before=(%.1f,%.1f,%.1f,%.1f) after=(%.1f,%.1f,%.1f,%.1f)",
			nx0, ny0, nx1, ny1, sx0, sy0, sx1, sy1)
	}
}

func TestStudioTextAnnotationDragMove(t *testing.T) {
	a := New()
	ed := NewEditorState(a)
	ed.LoadImage(GenerateSampleCanvas(), "文本移动测试")
	tt := newFastUITester(ed.View, 1220, 780)

	if err := tt.Click("文字"); err != nil {
		t.Fatalf("studio click 文字 failed: %v", err)
	}
	if ed.ActiveTool() != canvas.ToolText {
		t.Fatalf("expected ToolText active, got %v", ed.ActiveTool())
	}

	// Clicking canvas in Studio ToolText opens inline WYSIWYG text editor (matching overlay UX!)
	tt.ClickAt(600, 360)
	if !ed.TextEditing() {
		t.Fatalf("expected Studio inline text editor to open on canvas click with ToolText")
	}
	tt.Type("Studio 文字")
	tt.Key(0, ui.KeyEnter)
	if ed.TextEditing() {
		t.Fatalf("expected Enter to commit Studio inline text editor")
	}

	anns := ed.Annotations()
	if len(anns) != 1 || anns[0].Kind != canvas.ToolText || anns[0].Text != "Studio 文字" {
		t.Fatalf("expected 1 committed ToolText annotation, got %+v", anns)
	}
	origX, origY := anns[0].Start.X, anns[0].Start.Y

	// Dragging the placed text while STILL in ToolText mode moves it instead of opening a duplicate!
	tt.Press(620, 372)
	tt.Move(680, 412)
	tt.Release(680, 412)

	anns = ed.Annotations()
	if len(anns) != 1 || ed.TextEditing() {
		t.Fatalf("dragging existing text in Studio ToolText should move it cleanly: count=%d editing=%v", len(anns), ed.TextEditing())
	}
	if anns[0].Start.X <= origX+30 || anns[0].Start.Y <= origY+20 {
		t.Fatalf("expected Studio text annotation to move on drag: before=(%.1f,%.1f) after=(%.1f,%.1f)",
			origX, origY, anns[0].Start.X, anns[0].Start.Y)
	}

	// Arrow key nudges the selected text annotation by 1px, and ] steps font size up
	nudgedBaseX := anns[0].Start.X
	baseFS := anns[0].FontSize
	tt.Key(0, ui.KeyRight)
	tt.Key(0, ui.KeyBracketRight)
	anns = ed.Annotations()
	if anns[0].Start.X != nudgedBaseX+1 {
		t.Fatalf("expected Right arrow to nudge Studio text by +1px: before=%.1f after=%.1f", nudgedBaseX, anns[0].Start.X)
	}
	if anns[0].FontSize <= baseFS {
		t.Fatalf("expected ] key to enlarge Studio text font size: before=%.1f after=%.1f", baseFS, anns[0].FontSize)
	}
}

func TestOverlayRetina2xTextAnnotationSizeParity(t *testing.T) {
	a := New()
	// Simulate a macOS Retina 2x display: 860x520 logical DIPs backed by 1720x1040 physical pixels.
	retinaImg := makeTwoToneTestImage(1720, 1040)
	disp := mygo.Display{
		ID:          1,
		Bounds:      mygo.Rectangle{X: 0, Y: 0, Width: 860, Height: 520},
		WorkArea:    mygo.Rectangle{X: 0, Y: 0, Width: 860, Height: 520},
		ScaleFactor: 2.0,
		Primary:     true,
	}
	cap := winapi.MonitorCapture{
		Monitor: winapi.Monitor{
			Handle:  1,
			Bounds:  image.Rect(0, 0, 1720, 1040),
			Work:    image.Rect(0, 0, 1720, 1040),
			Scale:   2.0,
			DPI:     192,
			Primary: true,
		},
		Image: retinaImg,
	}
	sess := &overlaySession{app: a}
	pane := newOverlayPane(sess, disp, cap, nil)
	sess.panes = []*overlayPane{pane}
	pane.hasSelection = true
	pane.selX0, pane.selY0, pane.selX1, pane.selY1 = 120, 60, 740, 440
	pane.activeTool = canvas.ToolText
	pane.fontSize = 22

	if math.Abs(float64(pane.pxScale()-2.0)) > 0.01 {
		t.Fatalf("expected Retina 2x displayScale=2.0, got %.2f", pane.pxScale())
	}

	tt := newFastUITester(pane.view, 860, 520)

	// Click inside the selection to open the inline WYSIWYG text editor, type, and commit with Enter.
	tt.ClickAt(300, 200)
	if !pane.textEditing {
		t.Fatalf("expected inline text editor to open on click in ToolText mode")
	}
	tt.Type("Retina 测试")
	tt.Key(0, ui.KeyEnter)
	if pane.textEditing {
		t.Fatalf("expected Enter to commit inline text editor")
	}

	if len(pane.annotations) != 1 || pane.annotations[0].Kind != canvas.ToolText {
		t.Fatalf("expected 1 committed ToolText annotation, got %+v", pane.annotations)
	}
	ann := pane.annotations[0]
	// Physical pixel font size must be 22 * 2.0 = 44 so rendered DIP size is 44 * 0.5 = 22pt (no 2x shrink!).
	if math.Abs(float64(ann.FontSize-44)) > 0.01 {
		t.Fatalf("expected physical FontSize=44 on Retina 2x (22pt logical), got %.1f", ann.FontSize)
	}
	if math.Abs(pane.fontSize-22) > 0.01 {
		t.Fatalf("expected UI logical fontSize slider to stay 22, got %.1f", pane.fontSize)
	}

	// Selecting the committed annotation must sync logical DIP size (22), not raw physical pixels (44).
	pane.fontSize = 14
	pane.syncPropsFromAnnotation(ann)
	if math.Abs(pane.fontSize-22) > 0.01 {
		t.Fatalf("syncPropsFromAnnotation should restore logical fontSize=22, got %.1f", pane.fontSize)
	}

	// Stepping font size up with ] must advance logical size +4 and physical size +8.
	tt.Key(0, ui.KeyBracketRight)
	if math.Abs(pane.fontSize-26) > 0.01 || math.Abs(float64(pane.annotations[0].FontSize-52)) > 0.01 {
		t.Fatalf("expected ] to step logical=26 / physical=52, got logical=%.1f physical=%.1f",
			pane.fontSize, pane.annotations[0].FontSize)
	}

	// Opening the Retina 2x capture in Studio must preserve displayScale=2.0 so
	// overlay annotations and subsequent Studio edits stay 1:1 in physical size.
	a.OpenImageInEditorWithAnnotationsScale(makeTwoToneTestImage(800, 600), pane.annotations, "截图编辑", pane.pxScale())
	if math.Abs(float64(a.editor.pxScale()-2.0)) > 0.01 {
		t.Fatalf("expected Studio displayScale=2.0 after Retina overlay transfer, got %.2f", a.editor.pxScale())
	}
	a.editor.fontSize = 14
	a.editor.syncPropsFromAnnotation(a.editor.annotations[0])
	if math.Abs(a.editor.fontSize-26) > 0.01 {
		t.Fatalf("Studio syncPropsFromAnnotation should restore logical fontSize=26, got %.1f", a.editor.fontSize)
	}
}

func TestOverlayColorCopyShowsGlobalSwatchToast(t *testing.T) {
	a := New()
	var copied string
	a.clipboardWriteHook = func(txt string) { copied = txt }
	img := makeSolidTestImage(860, 520, color.RGBA{R: 220, G: 112, B: 44, A: 255})

	// 1. Pre-selection overlay: press C copies color, closes overlay, and records swatch toast
	// on toastHUD even when Studio is not hidden (e.g. open in the background).
	hPre := NewTestOverlayView(a, img, canvas.ToolSelect)
	hPre.pane.hasSelection = false
	ttPre := newFastUITester(hPre.View, 860, 520)
	ttPre.Move(300, 200)
	ttPre.Key(0, ui.KeyC)
	if copied != "#DC702C" {
		t.Fatalf("expected pre-selection C to copy #DC702C, got %q", copied)
	}
	if !hPre.pane.session.isClosed() {
		t.Fatalf("expected pre-selection C to close overlay session")
	}

	// 2. Post-selection overlay with eyedropper active: Shift cycles format, C copies color
	// without closing overlay and shows inline notice.
	copied = ""
	hSel := NewTestOverlayView(a, img, canvas.ToolRect)
	ttSel := newFastUITester(hSel.View, 860, 520)
	ttSel.Move(300, 200)
	ttSel.Key(0, ui.KeyI)
	if !hSel.pane.eyedropperActive {
		t.Fatalf("expected I to activate overlay eyedropper")
	}
	hSel.pane.session.cycleColorFmt(hSel.pane) // HEX -> RGB
	ttSel.Key(0, ui.KeyC)
	if copied != "rgb(220, 112, 44)" {
		t.Fatalf("expected eyedropper C to copy rgb(220, 112, 44), got %q", copied)
	}
	if hSel.pane.eyedropperActive {
		t.Fatalf("expected eyedropper to deactivate after C copy")
	}
	if hSel.pane.session.isClosed() {
		t.Fatalf("expected post-selection eyedropper C to keep overlay open")
	}
	if hSel.pane.redactNotice == "" {
		t.Fatalf("expected overlay badge notice after eyedropper C copy")
	}

	// 3. Global toast HUD with swatch renders cleanly with transparent corners.
	toast := newGlobalToastHUD(a)
	toast.msg = "已复制色值 #DC702C"
	toast.swatch = ui.RGB(220, 112, 44)
	toast.hasSwatch = true
	ttToast := newFastUITester(toast.view, 380, 68)
	if got := ttToast.Image().RGBAAt(0, 0).A; got != 0 {
		t.Fatalf("swatch globalToastHUD corner alpha=%d, want 0", got)
	}
}

func TestStudioEyedropperLoupeAndColorFormatAndRelease(t *testing.T) {
	a := New()
	var copied string
	a.clipboardWriteHook = func(txt string) { copied = txt }
	img := makeTwoToneTestImage(800, 500)
	a.editor.LoadImage(img, "loupe-test")
	a.editor.selectTool(canvas.ToolRect)

	tt := newFastUITester(a.editor.View, 1000, 700)
	tt.Frame()

	// Activate eyedropper via I and hover inside the right half (RGB 220,112,44)
	tt.Key(0, ui.KeyI)
	if !a.editor.eyedropperActive {
		t.Fatalf("expected I to activate Studio eyedropper")
	}
	vx := a.editor.panX + 520*a.editor.zoom
	vy := a.editor.panY + 250*a.editor.zoom
	tt.Move(vx, vy)
	tt.Frame()

	if !a.editor.hoverValid {
		t.Fatalf("expected hoverValid after moving over Studio image")
	}
	if a.editor.loupe.bmp == nil || a.editor.loupe.rgba == nil {
		t.Fatalf("expected Studio eyedropper to render and populate 13x13 pixel loupe bitmap")
	}

	// Switch color format to RGB and press C to copy in RGB format with swatch toast
	a.editor.colorFmt = ColorFormatRGB
	tt.Key(0, ui.KeyC)
	if copied != "rgb(220, 112, 44)" {
		t.Fatalf("expected copied RGB string rgb(220, 112, 44), got %q", copied)
	}
	if !a.editor.toastHasSwatch || a.editor.toastSwatch != ui.RGB(220, 112, 44) {
		t.Fatalf("expected swatch toast for RGB(220,112,44), got has=%v col=%v msg=%q",
			a.editor.toastHasSwatch, a.editor.toastSwatch, a.editor.toastMsg)
	}
	if a.editor.tool != canvas.ToolRect {
		t.Fatalf("pressing C while eyedropper active should copy color rather than switching to ToolCrop, got tool=%v", a.editor.tool)
	}

	// Parking for tray must release loupe buffers cleanly.
	a.editor.ParkForTray()
	if a.editor.loupe.bmp != nil || a.editor.loupe.rgba != nil {
		t.Fatalf("expected ParkForTray to release Studio loupe cache")
	}
}

func TestStudioPointerMoveRequestsFramesForEyedropperAndLiveColor(t *testing.T) {
	a := New()
	img := makeTwoToneTestImage(800, 500)
	a.editor.LoadImage(img, "move-redraw-test")
	a.editor.selectTool(canvas.ToolSelect)

	tt := newFastUITester(a.editor.View, 1000, 700)
	tt.Frame()

	bw, bh := float32(img.Bounds().Dx()), float32(img.Bounds().Dy())
	toView := func(ix, iy float32) ui.InputEvent {
		return ui.InputEvent{
			Kind: ui.InputPointerMove,
			X:    a.editor.panX + ix*a.editor.zoom,
			Y:    a.editor.panY + iy*a.editor.zoom,
		}
	}

	// 1. Eyedropper active: moving across uniform color pixels, across a color boundary,
	// and off the image onto the matte margin must all return true so MyGo requests a frame.
	a.editor.eyedropperActive = true
	if !a.editor.handleCanvasPointerMove(toView(100, 200), bw, bh) {
		t.Fatalf("expected initial eyedropper enter-image move to request frame")
	}
	if !a.editor.handleCanvasPointerMove(toView(120, 200), bw, bh) {
		t.Fatalf("expected eyedropper move within uniform color region to request frame")
	}
	if !a.editor.handleCanvasPointerMove(toView(520, 250), bw, bh) {
		t.Fatalf("expected eyedropper move across color boundary to request frame")
	}
	if a.editor.hoverR != 220 || a.editor.hoverG != 112 || a.editor.hoverB != 44 {
		t.Fatalf("expected sampled right-half color (220,112,44), got (%d,%d,%d)", a.editor.hoverR, a.editor.hoverG, a.editor.hoverB)
	}
	if !a.editor.handleCanvasPointerMove(toView(-20, -20), bw, bh) {
		t.Fatalf("expected leaving image onto matte margin to request frame")
	}
	if a.editor.handleCanvasPointerMove(toView(-30, -20), bw, bh) {
		t.Fatalf("expected idle move strictly outside image margin not to request redundant frame")
	}

	// 2. Eyedropper inactive: crossing into the image or across color boundaries must still
	// return true so the top-center live color chip never freezes after animations settle.
	a.editor.eyedropperActive = false
	if !a.editor.handleCanvasPointerMove(toView(100, 250), bw, bh) {
		t.Fatalf("expected entering image to request frame for live color chip")
	}
	if !a.editor.handleCanvasPointerMove(toView(520, 250), bw, bh) {
		t.Fatalf("expected color change on image to request frame for live color chip")
	}

	// 3. Measure tool: moving across pixels must request frames for live distance guides.
	a.editor.selectTool(canvas.ToolMeasure)
	if !a.editor.handleCanvasPointerMove(toView(530, 210), bw, bh) {
		t.Fatalf("expected ToolMeasure move to request frame")
	}
}

func TestPinColorHUDShowsSwatchAndClearsOnPlainFlash(t *testing.T) {
	a := New()
	var copied string
	a.clipboardWriteHook = func(txt string) { copied = txt }
	img := makeSolidTestImage(120, 80, color.RGBA{R: 220, G: 112, B: 44, A: 255})
	pngBytes, err := canvas.EncodePNG(img)
	if err != nil {
		t.Fatalf("encode png: %v", err)
	}
	pw := &PinWindow{
		app:         a,
		kind:        pinKindImage,
		pngBytes:    pngBytes,
		imgW:        120,
		imgH:        80,
		viewW:       120,
		viewH:       80,
		mouseX:      60,
		mouseY:      40,
		mouseInside: true,
	}
	if !pw.pickColorAtHover() {
		t.Fatalf("expected pickColorAtHover to succeed")
	}
	if copied != "#DC702C" {
		t.Fatalf("expected copied HEX #DC702C, got %q", copied)
	}
	if !pw.hudHasSwatch || pw.hudSwatch != ui.RGB(220, 112, 44) {
		t.Fatalf("expected Pin color HUD swatch RGB(220,112,44), got has=%v col=%v text=%q",
			pw.hudHasSwatch, pw.hudSwatch, pw.hudText)
	}
	pw.flashHUD("已复制到剪贴板")
	if pw.hudHasSwatch {
		t.Fatalf("expected plain flashHUD to clear hudHasSwatch")
	}
}

func TestOverlayRectMoveAndReeditPreviousAnnotations(t *testing.T) {
	a := New()
	img := makeTwoToneTestImage(860, 520)
	h := NewTestOverlayView(a, img, canvas.ToolRect)
	h.pane.annotations = nil
	h.pane.selectedIdx = -1
	h.pane.magneticSnap = false

	tt := newFastUITester(h.View, 860, 520)

	// 1. Draw Rect #1 inside selection (140,70)-(740,410).
	dragPoints(tt, 180, 100, 300, 180)
	if len(h.pane.annotations) != 1 || h.pane.selectedIdx != 0 {
		t.Fatalf("expected 1 selected rect, got len=%d sel=%d", len(h.pane.annotations), h.pane.selectedIdx)
	}

	// 2. While STILL in ToolRect, drag Rect #1's top border between NW(180,100) and N(240,100) -> moves Rect #1!
	dragPoints(tt, 210, 100, 250, 130)
	if len(h.pane.annotations) != 1 {
		t.Fatalf("dragging rect border while in ToolRect should move it instead of drawing a new rect, got %d", len(h.pane.annotations))
	}
	r0 := h.pane.annotations[0]
	if math.Abs(float64(r0.Start.X-220)) > 2 || math.Abs(float64(r0.Start.Y-130)) > 2 ||
		math.Abs(float64(r0.End.X-340)) > 2 || math.Abs(float64(r0.End.Y-210)) > 2 {
		t.Fatalf("expected moved rect ~(220,130)-(340,210), got (%.1f,%.1f)-(%.1f,%.1f)", r0.Start.X, r0.Start.Y, r0.End.X, r0.End.Y)
	}

	// 3. Undo & Redo cleanly reverse and reapply the move.
	tt.Key(primaryMod, ui.KeyZ)
	if math.Abs(float64(h.pane.annotations[0].Start.X-180)) > 2 {
		t.Fatalf("expected Undo to restore Start.X~180, got %.1f", h.pane.annotations[0].Start.X)
	}
	tt.Key(primaryMod, ui.KeyY)
	if math.Abs(float64(h.pane.annotations[0].Start.X-220)) > 2 {
		t.Fatalf("expected Redo to restore Start.X~220, got %.1f", h.pane.annotations[0].Start.X)
	}

	// 4. Draw Rect #2 -> Rect #2 becomes selected; clicking Rect #1's border re-selects Rect #1!
	dragPoints(tt, 420, 120, 540, 200)
	if len(h.pane.annotations) != 2 || h.pane.selectedIdx != 1 {
		t.Fatalf("expected 2 rects with #2 selected, got len=%d sel=%d", len(h.pane.annotations), h.pane.selectedIdx)
	}
	tt.ClickAt(250, 130) // on Rect #1's top border (clear of NW=220 and N=280 handles)
	if len(h.pane.annotations) != 2 || h.pane.selectedIdx != 0 {
		t.Fatalf("expected clicking Rect #1 border to re-select #0 without adding a rect, got len=%d sel=%d", len(h.pane.annotations), h.pane.selectedIdx)
	}

	// Resize re-selected Rect #1 via its SE handle (340,210) -> (370,235).
	dragPoints(tt, 340, 210, 370, 235)
	if math.Abs(float64(h.pane.annotations[0].End.X-370)) > 2 || math.Abs(float64(h.pane.annotations[0].End.Y-235)) > 2 {
		t.Fatalf("expected re-selected Rect #1 resized to ~(370,235), got (%.1f,%.1f)", h.pane.annotations[0].End.X, h.pane.annotations[0].End.Y)
	}

	// 5. Switch to ToolArrow and insert Arrow #3; while STILL in ToolArrow, re-select and edit Rect #1!
	tt.Key(0, ui.KeyA)
	dragPoints(tt, 460, 260, 580, 300)
	if len(h.pane.annotations) != 3 || h.pane.selectedIdx != 2 {
		t.Fatalf("expected Arrow #3 selected, got len=%d sel=%d", len(h.pane.annotations), h.pane.selectedIdx)
	}
	tt.ClickAt(250, 130) // click Rect #1 border while activeTool == ToolArrow
	if h.pane.selectedIdx != 0 || h.pane.activeTool != canvas.ToolArrow {
		t.Fatalf("expected Rect #1 selected while keeping ToolArrow active, got sel=%d tool=%v", h.pane.selectedIdx, h.pane.activeTool)
	}
	// Sub-bar must adapt to the selected ToolRect and expose the 填充 toggle!
	if err := tt.Click("填充"); err != nil {
		t.Fatalf("expected 填充 chip in adaptive sub-bar for selected Rect #1: %v", err)
	}
	if !h.pane.annotations[0].Filled {
		t.Fatalf("expected clicking 填充 to fill re-selected Rect #1")
	}

	// Now that Rect #1 is filled, dragging its interior moves it directly even while ToolArrow is active.
	dragPoints(tt, 290, 180, 320, 200)
	if len(h.pane.annotations) != 3 {
		t.Fatalf("dragging filled Rect #1 interior while in ToolArrow should move it, not create an arrow, got %d", len(h.pane.annotations))
	}
	if math.Abs(float64(h.pane.annotations[0].Start.X-250)) > 2 || math.Abs(float64(h.pane.annotations[0].Start.Y-150)) > 2 {
		t.Fatalf("expected filled Rect #1 moved to ~(250,150), got (%.1f,%.1f)", h.pane.annotations[0].Start.X, h.pane.annotations[0].Start.Y)
	}

	// 6. Insert a Text annotation in empty space, switch back to ToolRect, then click & re-edit that Text annotation!
	tt.Key(0, ui.KeyT)
	tt.ClickAt(600, 150)
	if !h.pane.textEditing {
		t.Fatalf("expected clicking empty canvas in ToolText to open inline text editor")
	}
	tt.Type("旧标注")
	tt.Key(0, ui.KeyEnter)
	if len(h.pane.annotations) != 4 || h.pane.annotations[3].Kind != canvas.ToolText {
		t.Fatalf("expected Text annotation #4 committed, got %+v", h.pane.annotations)
	}
	tt.Key(0, ui.KeyR)
	// First click selects Text #4 and adapts sub-bar to ToolText (exposing 底色).
	tt.ClickAt(615, 160)
	if h.pane.selectedIdx != 3 {
		t.Fatalf("expected clicking Text #4 while in ToolRect to select it, got sel=%d", h.pane.selectedIdx)
	}
	if _, ok := tt.Find("底色"); !ok {
		t.Fatalf("expected sub-bar to adapt to ToolText controls (底色) when Text #4 is selected in ToolRect")
	}
	// Second click on already-selected Text #4 opens inline editor to edit its content.
	tt.ClickAt(615, 160)
	if !h.pane.textEditing {
		t.Fatalf("expected clicking already-selected Text #4 to re-open inline text editor")
	}
	tt.Key(0, ui.KeyEnter)

	// 7. In ToolSelect, clicking Rect #1 surfaces the adaptive sub-bar + 删除标注 button and deletes cleanly.
	h.pane.activeTool = canvas.ToolSelect
	h.pane.selectedIdx = -1
	tt.Frame()
	if h.pane.hasOverlaySubBar() {
		t.Fatalf("expected no overlay sub-bar in ToolSelect when nothing is selected")
	}
	tt.ClickAt(290, 190) // inside filled Rect #1
	if h.pane.selectedIdx != 0 || !h.pane.hasOverlaySubBar() {
		t.Fatalf("expected selecting Rect #1 in ToolSelect to show adaptive sub-bar, sel=%d", h.pane.selectedIdx)
	}
	if err := tt.Click("删除标注"); err != nil {
		t.Fatalf("expected 删除标注 button in overlay sub-bar when annotation is selected: %v", err)
	}
	if len(h.pane.annotations) != 3 || h.pane.selectedIdx != -1 {
		t.Fatalf("expected 删除标注 to remove Rect #1, got len=%d sel=%d", len(h.pane.annotations), h.pane.selectedIdx)
	}
}

func TestStudioRectMoveAndReeditPreviousAnnotations(t *testing.T) {
	a := New()
	img := makeTwoToneTestImage(800, 500)
	a.editor.LoadImage(img, "studio-direct-edit")
	a.editor.selectTool(canvas.ToolRect)
	a.editor.magneticSnap = false

	tt := newFastUITester(a.editor.View, 1120, 720)
	tt.Frame()

	toView := func(ix, iy float32) (float32, float32) {
		return a.editor.panX + ix*a.editor.zoom, a.editor.panY + iy*a.editor.zoom
	}

	// 1. Draw Rect #1 (100,100)-(240,180) in ToolRect.
	x0, y0 := toView(100, 100)
	x1, y1 := toView(240, 180)
	dragPoints(tt, x0, y0, x1, y1)
	if len(a.editor.annotations) != 1 || a.editor.selectedIdx != 0 {
		t.Fatalf("expected 1 selected Studio rect, got len=%d sel=%d", len(a.editor.annotations), a.editor.selectedIdx)
	}

	// 2. While STILL in ToolRect, drag Rect #1's top border (135,100) -> (185,130) to move it!
	bx0, by0 := toView(135, 100)
	bx1, by1 := toView(185, 130)
	dragPoints(tt, bx0, by0, bx1, by1)
	if len(a.editor.annotations) != 1 {
		t.Fatalf("dragging Studio rect border while in ToolRect should move it, got %d annotations", len(a.editor.annotations))
	}
	r0 := a.editor.annotations[0]
	if math.Abs(float64(r0.Start.X-150)) > 3 || math.Abs(float64(r0.Start.Y-130)) > 3 {
		t.Fatalf("expected Studio rect moved to ~(150,130), got (%.1f,%.1f)", r0.Start.X, r0.Start.Y)
	}

	// 3. Switch to ToolArrow and insert Arrow #2; click Rect #1 border while still in ToolArrow -> selects & adapts sub-bar!
	a.editor.selectTool(canvas.ToolArrow)
	ax0, ay0 := toView(380, 150)
	ax1, ay1 := toView(520, 220)
	dragPoints(tt, ax0, ay0, ax1, ay1)
	if len(a.editor.annotations) != 2 || a.editor.selectedIdx != 1 {
		t.Fatalf("expected Arrow #2 selected, got len=%d sel=%d", len(a.editor.annotations), a.editor.selectedIdx)
	}
	rx, ry := toView(185, 130)
	tt.ClickAt(rx, ry)
	if a.editor.selectedIdx != 0 || a.editor.tool != canvas.ToolArrow {
		t.Fatalf("expected Studio Rect #1 re-selected while ToolArrow stays active, got sel=%d tool=%v", a.editor.selectedIdx, a.editor.tool)
	}
	if err := tt.Click("填充"); err != nil {
		t.Fatalf("expected Studio sub-bar to adapt to selected ToolRect (填充): %v", err)
	}
	if !a.editor.annotations[0].Filled {
		t.Fatalf("expected clicking Studio 填充 to update re-selected Rect #1")
	}

	// 4. Switch to ToolSelect and click Rect #1 -> both property controls (填充) and select actions (克隆/删除) appear.
	a.editor.selectTool(canvas.ToolSelect)
	cx, cy := toView(210, 170)
	tt.ClickAt(cx, cy)
	if a.editor.selectedIdx != 0 {
		t.Fatalf("expected Rect #1 selected in ToolSelect, got %d", a.editor.selectedIdx)
	}
	for _, label := range []string{"填充", "克隆", "删除", "清空标注"} {
		if _, ok := tt.Find(label); !ok {
			t.Fatalf("expected %q in Studio ToolSelect sub-bar for selected rect", label)
		}
	}
}

func TestInlineTextOriginExactAlignmentOnEditAndCommit(t *testing.T) {
	// 1. Capture Overlay: TextArea content origin must equal the clicked canvas point (dipX, dipY)
	//    with zero jump across typing, toggling 底色, and committing with Enter.
	a := New()
	ov := NewTestOverlayView(a, makeTwoToneTestImage(860, 520), canvas.ToolText)
	var taRect ui.Rect
	tt := newFastUITester(func(c *ui.Context) {
		ov.View(c)
		if ov.pane.textEditing {
			taRect = ov.pane.textEditHandle.Bounds(c)
		}
	}, 860, 520)
	tt.Frame()

	const clickX, clickY float32 = 300, 210
	tt.ClickAt(clickX, clickY)
	tt.Frame() // commit TextArea layout bounds
	if !ov.TextEditing() {
		t.Fatalf("expected overlay inline text editor open")
	}
	originX := taRect.X + inlineTextTAPadH
	originY := taRect.Y + inlineTextTAPadV
	if math.Abs(float64(originX-clickX)) > 0.5 || math.Abs(float64(originY-clickY)) > 0.5 {
		t.Fatalf("overlay inline text content origin=(%.2f,%.2f), want (%.2f,%.2f) (taRect=%+v)",
			originX, originY, clickX, clickY, taRect)
	}

	// Typing mixed ASCII + CJK and toggling 底色 while editing must not shift text origin.
	tt.Type("Hello 中文 123")
	tt.Frame()
	if math.Abs(float64((taRect.X+inlineTextTAPadH)-clickX)) > 0.5 || math.Abs(float64((taRect.Y+inlineTextTAPadV)-clickY)) > 0.5 {
		t.Fatalf("overlay inline origin shifted after typing: got (%.2f,%.2f), want (%.2f,%.2f)",
			taRect.X+inlineTextTAPadH, taRect.Y+inlineTextTAPadV, clickX, clickY)
	}
	if err := tt.Click("底色"); err != nil {
		t.Fatalf("overlay click 底色 while typing failed: %v", err)
	}
	tt.Frame()
	if math.Abs(float64((taRect.X+inlineTextTAPadH)-clickX)) > 0.5 || math.Abs(float64((taRect.Y+inlineTextTAPadV)-clickY)) > 0.5 {
		t.Fatalf("overlay inline origin shifted after toggling 底色: got (%.2f,%.2f), want (%.2f,%.2f)",
			taRect.X+inlineTextTAPadH, taRect.Y+inlineTextTAPadV, clickX, clickY)
	}

	// Committing must preserve exact origin (zero jump from editor to canvas).
	initCount := len(ov.Annotations())
	tt.Key(0, ui.KeyEnter)
	anns := ov.Annotations()
	if len(anns) != initCount+1 {
		t.Fatalf("expected %d overlay annotations after commit, got %d", initCount+1, len(anns))
	}
	last := anns[len(anns)-1]
	if math.Abs(float64(last.Start.X-clickX)) > 0.5 || math.Abs(float64(last.Start.Y-clickY)) > 0.5 {
		t.Fatalf("overlay committed Start=(%.2f,%.2f), want (%.2f,%.2f)", last.Start.X, last.Start.Y, clickX, clickY)
	}

	// 2. Near-left-edge new text: clamping wrap must sync textEditPt so commit matches displayed text origin!
	ovEdge := NewTestOverlayView(a, makeTwoToneTestImage(860, 520), canvas.ToolText)
	ovEdge.pane.annotations = nil
	ovEdge.pane.selX0, ovEdge.pane.selY0, ovEdge.pane.selX1, ovEdge.pane.selY1 = 0, 0, 860, 520
	var edgeRect ui.Rect
	ttEdge := newFastUITester(func(c *ui.Context) {
		ovEdge.View(c)
		if ovEdge.pane.textEditing {
			edgeRect = ovEdge.pane.textEditHandle.Bounds(c)
		}
	}, 860, 520)
	ttEdge.Frame()
	ttEdge.ClickAt(12, 180)
	ttEdge.Frame()
	ttEdge.Type("Edge")
	ttEdge.Frame()
	dispX, dispY := edgeRect.X+inlineTextTAPadH, edgeRect.Y+inlineTextTAPadV
	ttEdge.Key(0, ui.KeyEnter)
	edgeAnns := ovEdge.Annotations()
	if len(edgeAnns) != 1 {
		t.Fatalf("expected 1 committed edge text annotation, got %d", len(edgeAnns))
	}
	if math.Abs(float64(edgeAnns[0].Start.X-dispX)) > 0.5 || math.Abs(float64(edgeAnns[0].Start.Y-dispY)) > 0.5 {
		t.Fatalf("edge-clamped text jumped on commit: displayed=(%.2f,%.2f) committed=(%.2f,%.2f)",
			dispX, dispY, edgeAnns[0].Start.X, edgeAnns[0].Start.Y)
	}

	// 3. Studio (zoomed): TextArea content origin must align to view-projected Start and commit identically.
	ed := NewEditorState(a)
	ed.LoadImage(makeTwoToneTestImage(800, 500), "studio-text-align")
	ed.selectTool(canvas.ToolText)
	var studioRect ui.Rect
	ttStudio := newFastUITester(func(c *ui.Context) {
		ed.View(c)
		if ed.textEditing {
			studioRect = ed.textEditHandle.Bounds(c)
		}
	}, 1120, 720)
	ttStudio.Frame()

	sClickX := ed.panX + 260*ed.zoom
	sClickY := ed.panY + 180*ed.zoom
	ttStudio.ClickAt(sClickX, sClickY)
	ttStudio.Frame()
	if !ed.TextEditing() {
		t.Fatalf("expected Studio inline text editor open")
	}
	sOriginX := studioRect.X + inlineTextTAPadH
	sOriginY := studioRect.Y + inlineTextTAPadV
	if math.Abs(float64(sOriginX-sClickX)) > 0.5 || math.Abs(float64(sOriginY-sClickY)) > 0.5 {
		t.Fatalf("Studio inline text origin=(%.2f,%.2f), want (%.2f,%.2f) (rect=%+v)",
			sOriginX, sOriginY, sClickX, sClickY, studioRect)
	}
	ttStudio.Type("Studio 对齐")
	ttStudio.Key(0, ui.KeyEnter)
	if len(ed.annotations) != 1 {
		t.Fatalf("expected 1 committed Studio text annotation, got %d", len(ed.annotations))
	}
	landedDipX := ed.panX + ed.annotations[0].Start.X*ed.zoom
	landedDipY := ed.panY + ed.annotations[0].Start.Y*ed.zoom
	if math.Abs(float64(landedDipX-sClickX)) > 0.5 || math.Abs(float64(landedDipY-sClickY)) > 0.5 {
		t.Fatalf("Studio committed text jumped: clicked=(%.2f,%.2f) landed=(%.2f,%.2f)",
			sClickX, sClickY, landedDipX, landedDipY)
	}
}

func TestShapeFilledPreferencePersistsAcrossOverlayStudioAndReload(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "settings.json")
	img := makeTwoToneTestImage(860, 520)

	// 1. Fresh app defaults to hollow shapes (ShapeFilled == false).
	a := New()
	a.SetSettingsPath(cfgPath)
	if a.ShapeFilled() {
		t.Fatalf("expected default ShapeFilled() == false")
	}

	// Legacy settings.json without shape_filled also defaults to false.
	legacyPath := filepath.Join(dir, "legacy.json")
	if err := os.WriteFile(legacyPath, []byte(`{"save_format":"png"}`), 0o644); err != nil {
		t.Fatalf("write legacy settings: %v", err)
	}
	leg := New()
	leg.SetSettingsPath(legacyPath)
	if err := leg.LoadSettings(); err != nil {
		t.Fatalf("LoadSettings(legacy) failed: %v", err)
	}
	if leg.ShapeFilled() {
		t.Fatalf("expected legacy settings without shape_filled to default to false")
	}

	// 2. Toggle 填充 ON in Overlay -> persists to settings.json, syncs Studio, applies to new rects.
	h1 := NewTestOverlayView(a, img, canvas.ToolRect)
	h1.pane.annotations = nil
	h1.pane.selectedIdx = -1
	h1.pane.magneticSnap = false
	tt1 := newFastUITester(h1.View, 860, 520)

	if err := tt1.Click("填充"); err != nil {
		t.Fatalf("click 填充 in Overlay failed: %v", err)
	}
	if !a.ShapeFilled() || !a.editor.shapeFilled {
		t.Fatalf("expected 填充 toggle to persist and sync Studio: app=%v editor=%v", a.ShapeFilled(), a.editor.shapeFilled)
	}
	dragPoints(tt1, 180, 100, 300, 180)
	if len(h1.pane.annotations) != 1 || !h1.pane.annotations[0].Filled {
		t.Fatalf("expected newly drawn rect after 填充 ON to be filled, got %+v", h1.pane.annotations)
	}

	// 3. ToolText (底色) remains independent of shape 填充 preference.
	tt1.Key(0, ui.KeyT)
	tt1.ClickAt(420, 150)
	tt1.Type("纯文本")
	tt1.Key(0, ui.KeyEnter)
	if len(h1.pane.annotations) != 2 || h1.pane.annotations[1].Filled {
		t.Fatalf("expected new ToolText not to inherit shapeFilled, got %+v", h1.pane.annotations)
	}
	if err := tt1.Click("底色"); err != nil {
		t.Fatalf("click 底色 for ToolText failed: %v", err)
	}
	if !h1.pane.annotations[1].Filled || !a.ShapeFilled() {
		t.Fatalf("expected toggling ToolText 底色 to affect text only, textFilled=%v appShapeFilled=%v",
			h1.pane.annotations[1].Filled, a.ShapeFilled())
	}

	// 4. Selecting an existing hollow rect must NOT overwrite the remembered ShapeFilled=true preference.
	h1.pane.annotations = append(h1.pane.annotations, canvas.Annotation{
		ID:          99,
		Kind:        canvas.ToolRect,
		Start:       canvas.PointF{X: 460, Y: 220},
		End:         canvas.PointF{X: 580, Y: 300},
		Color:       canvas.DefaultPalette[0].Color,
		StrokeWidth: 3,
		Filled:      false,
		Rounded:     true,
	})
	tt1.Key(0, ui.KeyR)
	tt1.ClickAt(500, 220) // border of hollow rect #99
	if h1.pane.selectedIdx != 2 {
		t.Fatalf("expected hollow rect #99 selected, got sel=%d", h1.pane.selectedIdx)
	}
	if !a.ShapeFilled() || !h1.pane.shapeFilled {
		t.Fatalf("selecting an existing hollow rect must not clobber remembered shapeFilled preference")
	}
	dragPoints(tt1, 180, 240, 300, 320)
	if len(h1.pane.annotations) != 4 || !h1.pane.annotations[3].Filled {
		t.Fatalf("expected new rect drawn after inspecting hollow rect to stay filled, got %+v", h1.pane.annotations)
	}

	// 5. Next capture overlay (fresh pane) and restarted App both restore ShapeFilled=true.
	h2 := NewTestOverlayView(a, img, canvas.ToolRect)
	h2.pane.annotations = nil
	h2.pane.selectedIdx = -1
	h2.pane.magneticSnap = false
	tt2 := newFastUITester(h2.View, 860, 520)
	dragPoints(tt2, 200, 120, 340, 220)
	if len(h2.pane.annotations) != 1 || !h2.pane.annotations[0].Filled {
		t.Fatalf("expected next capture overlay to remember Filled=true, got %+v", h2.pane.annotations)
	}
	if snapped, ok := h2.pane.makeSnappedAnnotation(canvas.ToolRect, smartsnap.Target{
		Valid: true,
		Rect:  image.Rect(100, 100, 220, 160),
	}); !ok || !snapped.Filled {
		t.Fatalf("expected smart-snapped rect to inherit remembered Filled=true, ok=%v ann=%+v", ok, snapped)
	}

	reloaded := New()
	reloaded.SetSettingsPath(cfgPath)
	if err := reloaded.LoadSettings(); err != nil {
		t.Fatalf("LoadSettings failed: %v", err)
	}
	if !reloaded.ShapeFilled() || !reloaded.editor.shapeFilled {
		t.Fatalf("expected reloaded app & Studio to restore ShapeFilled=true: app=%v editor=%v",
			reloaded.ShapeFilled(), reloaded.editor.shapeFilled)
	}

	// 6. Toggling 填充 OFF in Studio persists false and propagates to subsequent captures.
	reloaded.editor.LoadImage(img, "studio-fill-pref")
	reloaded.editor.selectTool(canvas.ToolRect)
	reloaded.editor.magneticSnap = false
	ttStudio := newFastUITester(reloaded.editor.View, 1120, 720)
	ttStudio.Frame()
	if err := ttStudio.Click("填充"); err != nil {
		t.Fatalf("click 填充 in Studio failed: %v", err)
	}
	if reloaded.ShapeFilled() {
		t.Fatalf("expected Studio 填充 toggle to persist ShapeFilled=false")
	}

	reloaded2 := New()
	reloaded2.SetSettingsPath(cfgPath)
	if err := reloaded2.LoadSettings(); err != nil {
		t.Fatalf("second LoadSettings failed: %v", err)
	}
	if reloaded2.ShapeFilled() {
		t.Fatalf("expected second reload to restore ShapeFilled=false")
	}
	h3 := NewTestOverlayView(reloaded2, img, canvas.ToolRect)
	h3.pane.annotations = nil
	h3.pane.selectedIdx = -1
	h3.pane.magneticSnap = false
	tt3 := newFastUITester(h3.View, 860, 520)
	dragPoints(tt3, 200, 120, 340, 220)
	if len(h3.pane.annotations) != 1 || h3.pane.annotations[0].Filled {
		t.Fatalf("expected overlay after disabling 填充 to draw hollow rect, got %+v", h3.pane.annotations)
	}
}

func TestInlineTextGripDragTracksPointerOneToOneWithMotion(t *testing.T) {
	// Regression test: with animations enabled (ReduceMotion: false), multi-step
	// dragging of the inline text composer's grip handle must track the pointer
	// 1:1 with zero spring-lag feedback oscillation, and restore typing focus on release.
	runOverlay := func(name string, imgW, imgH, viewW, viewH int) {
		t.Run(name, func(t *testing.T) {
			a := New()
			img := makeTwoToneTestImage(imgW, imgH)
			session := newOverlaySession(a, captureModeArea)
			scale := float64(imgW) / float64(viewW)
			disp := mygo.Display{Bounds: mygo.Rectangle{Width: viewW, Height: viewH}, ScaleFactor: scale, Primary: true}
			cap := winapi.MonitorCapture{
				Monitor: winapi.Monitor{Bounds: img.Bounds(), DPI: int(96 * scale), Scale: scale, Primary: true},
				Image:   img,
			}
			p := newOverlayPane(session, disp, cap, nil)
			session.panes = []*overlayPane{p}
			p.hasSelection = true
			p.selX0, p.selY0, p.selX1, p.selY1 = 80, 50, float32(viewW-80), float32(viewH-50)
			p.activeTool = canvas.ToolText

			tt := ui.NewTesterWith(p.view, viewW, viewH, ui.TesterOptions{
				Preferences: ui.Preferences{ReduceMotion: false, ReduceTransparency: true},
			})
			tt.Frame()
			tt.ClickAt(320, 220)
			if !p.textEditing {
				t.Fatalf("expected inline text editor open")
			}
			tt.Type("Hello")
			startPt := p.textEditPt

			// Grab the leading grip immediately (while Enter animation may still be active)
			// and drag right-down then back left-up across multiple frames.
			gx, gy := float32(320-inlineTextOriginOffX+15), float32(220-inlineTextOriginOffY+15)
			tt.Press(gx, gy)
			deltas := [][2]float32{
				{15, 8}, {30, 16}, {55, 28}, {90, 44}, {135, 64},
				{100, 40}, {60, 10}, {20, -25}, {-30, -40},
			}
			var lastX, lastY float32
			for i, d := range deltas {
				tt.Advance(16 * time.Millisecond)
				lastX, lastY = gx+d[0], gy+d[1]
				tt.Move(lastX, lastY)
				wantX := startPt.X + d[0]*float32(scale)
				wantY := startPt.Y + d[1]*float32(scale)
				if math.Abs(float64(p.textEditPt.X-wantX)) > 1.0 || math.Abs(float64(p.textEditPt.Y-wantY)) > 1.0 {
					t.Fatalf("step %d: textEditPt=(%.2f,%.2f), want (%.2f,%.2f)",
						i, p.textEditPt.X, p.textEditPt.Y, wantX, wantY)
				}
			}
			tt.Release(lastX, lastY)
			if p.textEditDragging || !p.textEditing {
				t.Fatalf("expected drag ended while staying in text editing: dragging=%v editing=%v", p.textEditDragging, p.textEditing)
			}
			// Focus must return to the TextArea so typing continues seamlessly.
			tt.Type("!")
			tt.Key(0, ui.KeyEnter)
			if len(p.annotations) != 1 || p.annotations[0].Text != "Hello!" {
				t.Fatalf("expected committed text 'Hello!' after grip drag, got %+v", p.annotations)
			}
		})
	}

	runOverlay("Overlay_1x", 860, 520, 860, 520)
	runOverlay("Overlay_2x_HiDPI", 1720, 1040, 860, 520)

	t.Run("Studio_Zoomed", func(t *testing.T) {
		a := New()
		ed := NewEditorState(a)
		ed.LoadImage(makeTwoToneTestImage(800, 500), "studio-grip-drag")
		ed.selectTool(canvas.ToolText)

		tt := ui.NewTesterWith(ed.View, 1120, 720, ui.TesterOptions{
			Preferences: ui.Preferences{ReduceMotion: false, ReduceTransparency: true},
		})
		tt.Frame()
		ed.zoom = 1.5
		tt.Frame()

		cx := ed.panX + 220*ed.zoom
		cy := ed.panY + 150*ed.zoom
		tt.ClickAt(cx, cy)
		if !ed.textEditing {
			t.Fatalf("expected Studio inline text editor open")
		}
		tt.Type("Studio")
		startPt := ed.textEditPt

		gx, gy := cx-inlineTextOriginOffX+15, cy-inlineTextOriginOffY+15
		tt.Press(gx, gy)
		deltas := [][2]float32{{18, 9}, {42, 24}, {78, 45}, {120, 66}, {60, 30}}
		var lastX, lastY float32
		for i, d := range deltas {
			tt.Advance(16 * time.Millisecond)
			lastX, lastY = gx+d[0], gy+d[1]
			tt.Move(lastX, lastY)
			wantX := startPt.X + d[0]/ed.zoom
			wantY := startPt.Y + d[1]/ed.zoom
			if math.Abs(float64(ed.textEditPt.X-wantX)) > 1.0 || math.Abs(float64(ed.textEditPt.Y-wantY)) > 1.0 {
				t.Fatalf("Studio step %d: textEditPt=(%.2f,%.2f), want (%.2f,%.2f)",
					i, ed.textEditPt.X, ed.textEditPt.Y, wantX, wantY)
			}
		}
		tt.Release(lastX, lastY)
		tt.Type(" OK")
		tt.Key(0, ui.KeyEnter)
		if len(ed.annotations) != 1 || ed.annotations[0].Text != "Studio OK" {
			t.Fatalf("expected committed Studio text 'Studio OK', got %+v", ed.annotations)
		}
	})
}
