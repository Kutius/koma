package app

import (
	"math"
	"os"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"koma/internal/canvas"
)

func TestStudioUnifiedConsoleDirectToolsAndClearance(t *testing.T) {
	a := New()
	ed := NewEditorState(a)
	ed.LoadImage(GenerateSampleCanvas(), "console-direct-test")
	ed.selectTool(canvas.ToolSelect)

	tt := newFastUITester(ed.View, 1220, 780)
	tt.Frame()

	// 1. All 14 direct tools are immediately visible with zero hidden hover submenus.
	for _, item := range studioConsoleTools {
		if _, ok := tt.Find(item.tool.Name()); !ok {
			t.Fatalf("expected direct tool %q immediately visible on Unified Bottom Console", item.tool.Name())
		}
	}

	// 2. Direct 1-click switching across formerly-nested tools (椭圆, 荧光笔, 序号, 放大镜, 抽帧).
	for _, tc := range []struct {
		label string
		want  canvas.Tool
	}{
		{"椭圆", canvas.ToolEllipse},
		{"荧光笔", canvas.ToolHighlighter},
		{"序号", canvas.ToolCounter},
		{"放大镜", canvas.ToolLoupe},
		{"抽帧", canvas.ToolCutout},
		{"箭头", canvas.ToolArrow},
	} {
		if err := tt.Click(tc.label); err != nil {
			t.Fatalf("direct click %q failed: %v", tc.label, err)
		}
		if ed.ActiveTool() != tc.want {
			t.Fatalf("after clicking %q, tool=%v, want %v", tc.label, ed.ActiveTool(), tc.want)
		}
	}

	// 3. Arrow contextual bar exposes 直线 switcher (consistent with capture overlay).
	if err := tt.Click("直线"); err != nil {
		t.Fatalf("click 直线 in Arrow contextual bar failed: %v", err)
	}
	if ed.ActiveTool() != canvas.ToolLine {
		t.Fatalf("expected ToolLine after clicking 直线, got %v", ed.ActiveTool())
	}

	// 4. Unified Console (ending at 复制 CTA) maintains clean horizontal breathing space from Bottom-Right utility strip.
	rCopy, ok := tt.Find("复制")
	if !ok {
		t.Fatalf("expected 复制 CTA inside Unified Bottom Console")
	}
	rSettings, ok := tt.Find("设置")
	if !ok {
		t.Fatalf("expected 设置 in Bottom-Right utility strip")
	}
	if rCopy.Y < 700 {
		t.Fatalf("expected 复制 CTA co-located on bottom console (Y>=700), got %+v", rCopy)
	}
	if rCopy.X+rCopy.W+32 > rSettings.X {
		t.Fatalf("expected >=32px air between bottom console 复制 (right=%.1f) and bottom-right 设置 (left=%.1f)",
			rCopy.X+rCopy.W, rSettings.X)
	}
}

func TestStudioToolToggleAndCleanContextualRibbon(t *testing.T) {
	a := New()
	ed := NewEditorState(a)
	ed.LoadImage(GenerateSampleCanvas(), "toggle-ribbon-test")

	tt := newFastUITester(ed.View, 1220, 780)
	tt.Frame()

	// 1. Freshly loaded Studio document starts calmly in ToolSelect with no secondary ribbon.
	if ed.ActiveTool() != canvas.ToolSelect {
		t.Fatalf("expected initial Studio tool ToolSelect, got %v", ed.ActiveTool())
	}
	if ed.hasContextualControls() {
		t.Fatalf("expected no contextual ribbon at idle ToolSelect")
	}
	fittedPanY := ed.panY

	// 2. Clicking 箭头 activates ToolArrow and reveals its contextual ribbon without shifting fitted panY.
	if err := tt.Click("箭头"); err != nil {
		t.Fatalf("click 箭头 failed: %v", err)
	}
	if ed.ActiveTool() != canvas.ToolArrow || !ed.hasContextualControls() {
		t.Fatalf("expected ToolArrow + contextual ribbon, got tool=%v sub=%v", ed.ActiveTool(), ed.hasContextualControls())
	}
	if _, ok := tt.Find("直线"); !ok {
		t.Fatalf("expected 直线 chip in Arrow contextual ribbon")
	}
	if math.Abs(float64(ed.panY-fittedPanY)) > 0.5 {
		t.Fatalf("toggling Arrow ribbon should not shift fitted image vertically: before=%.1f after=%.1f", fittedPanY, ed.panY)
	}

	// 3. Clicking active 箭头 again toggles back to ToolSelect and collapses the contextual ribbon.
	if err := tt.Click("箭头"); err != nil {
		t.Fatalf("second click 箭头 failed: %v", err)
	}
	if ed.ActiveTool() != canvas.ToolSelect || ed.hasContextualControls() {
		t.Fatalf("expected second click on 箭头 to return to ToolSelect and hide ribbon, got tool=%v sub=%v",
			ed.ActiveTool(), ed.hasContextualControls())
	}
	if _, ok := tt.Find("直线"); ok {
		t.Fatalf("expected 直线 chip hidden after collapsing Arrow ribbon")
	}

	// 4. Switching to ToolLine then clicking the shared Arrow/Line slot also toggles back to ToolSelect.
	if err := tt.Click("箭头"); err != nil {
		t.Fatalf("re-open 箭头 failed: %v", err)
	}
	if err := tt.Click("直线"); err != nil {
		t.Fatalf("click 直线 failed: %v", err)
	}
	if ed.ActiveTool() != canvas.ToolLine {
		t.Fatalf("expected ToolLine, got %v", ed.ActiveTool())
	}
	if err := tt.Click("箭头"); err != nil {
		t.Fatalf("click active Arrow/Line slot failed: %v", err)
	}
	if ed.ActiveTool() != canvas.ToolSelect {
		t.Fatalf("expected active Arrow/Line slot click to toggle back to ToolSelect, got %v", ed.ActiveTool())
	}

	// 5. Keyboard tool shortcut also toggles off when pressed twice.
	tt.Key(0, ui.KeyR)
	if ed.ActiveTool() != canvas.ToolRect {
		t.Fatalf("expected R to activate ToolRect, got %v", ed.ActiveTool())
	}
	tt.Key(0, ui.KeyR)
	if ed.ActiveTool() != canvas.ToolSelect {
		t.Fatalf("expected second R press to toggle back to ToolSelect, got %v", ed.ActiveTool())
	}

	// 6. ToolSelect stays ribbon-free even when annotations exist until one is explicitly selected.
	ed.annotations = []canvas.Annotation{
		{ID: 1, Kind: canvas.ToolRect, Start: canvas.PointF{X: 80, Y: 80}, End: canvas.PointF{X: 220, Y: 160}, Color: ui.Hex("#FF3B30"), StrokeWidth: 3},
	}
	ed.setSelectedAnnotation(-1)
	tt.Frame()
	if ed.hasContextualControls() {
		t.Fatalf("expected ToolSelect with no selected annotation to stay ribbon-free even with existing annotations")
	}
	if _, ok := tt.Find("清空标注"); ok {
		t.Fatalf("expected 清空标注 hidden when nothing is selected in ToolSelect")
	}

	// 7. ToolSpotlight has no adjustable parameters so it should not render an empty shell ribbon.
	if err := tt.Click("聚光灯"); err != nil {
		t.Fatalf("click 聚光灯 failed: %v", err)
	}
	if ed.ActiveTool() != canvas.ToolSpotlight || ed.hasContextualControls() {
		t.Fatalf("expected ToolSpotlight without empty contextual ribbon, got tool=%v sub=%v", ed.ActiveTool(), ed.hasContextualControls())
	}
	if err := tt.Click("聚光灯"); err != nil {
		t.Fatalf("second click 聚光灯 failed: %v", err)
	}
	if ed.ActiveTool() != canvas.ToolSelect {
		t.Fatalf("expected second click on 聚光灯 to toggle back to ToolSelect, got %v", ed.ActiveTool())
	}
}

func TestStudioBlankClickDeselectAndToggleCollapseWithSelection(t *testing.T) {
	a := New()
	ed := NewEditorState(a)
	ed.LoadImage(makeTwoToneTestImage(800, 500), "issue16-deselect-toggle")

	tt := newFastUITester(ed.View, 1220, 780)
	tt.Frame()

	toView := func(ix, iy float32) (float32, float32) {
		return ed.panX + ix*ed.zoom, ed.panY + iy*ed.zoom
	}

	// 1. Activate Rect tool and draw a rectangle -> newly drawn rect is auto-selected.
	if err := tt.Click("矩形"); err != nil {
		t.Fatalf("click 矩形 failed: %v", err)
	}
	x0, y0 := toView(100, 100)
	x1, y1 := toView(260, 200)
	dragPoints(tt, x0, y0, x1, y1)
	if len(ed.annotations) != 1 || ed.selectedIdx != 0 {
		t.Fatalf("expected 1 auto-selected rect, got len=%d sel=%d", len(ed.annotations), ed.selectedIdx)
	}
	if _, ok := tt.Find("克隆"); !ok {
		t.Fatalf("expected selection quick pill visible for selected rect")
	}

	// 2. Clicking blank space while still in ToolRect must clear selection immediately (no quick-pill flicker).
	bx, by := toView(620, 380)
	tt.ClickAt(bx, by)
	if ed.selectedIdx != -1 {
		t.Fatalf("expected clicking blank space in ToolRect to clear selection, got sel=%d", ed.selectedIdx)
	}
	if _, ok := tt.Find("克隆"); ok {
		t.Fatalf("expected selection quick pill hidden after blank-space deselect")
	}
	if ed.ActiveTool() != canvas.ToolRect {
		t.Fatalf("blank-space deselect should stay in ToolRect, got %v", ed.ActiveTool())
	}

	// 3. Re-select the rect, then click 矩形 again to collapse the secondary ribbon in one click.
	rx, ry := toView(180, 100)
	tt.ClickAt(rx, ry)
	if ed.selectedIdx != 0 {
		t.Fatalf("expected clicking rect border to re-select it, got sel=%d", ed.selectedIdx)
	}
	if err := tt.Click("矩形"); err != nil {
		t.Fatalf("second click 矩形 failed: %v", err)
	}
	if ed.ActiveTool() != canvas.ToolSelect {
		t.Fatalf("expected toggling off 矩形 to return to ToolSelect, got %v", ed.ActiveTool())
	}
	if ed.selectedIdx != -1 {
		t.Fatalf("expected toggling off 矩形 to clear selectedIdx so secondary ribbon collapses, got sel=%d", ed.selectedIdx)
	}
	if ed.hasContextualControls() {
		t.Fatalf("expected secondary contextual ribbon collapsed immediately after toggling off 矩形")
	}
	if _, ok := tt.Find("填充"); ok {
		t.Fatalf("expected 填充 hidden after collapsing 矩形 ribbon")
	}

	// 4. Overlay toggleTool must also clear selection and collapse sub-bar when toggling off active tool.
	ov := NewTestOverlayView(a, makeTwoToneTestImage(800, 500), canvas.ToolRect)
	ov.pane.magneticSnap = false
	ov.pane.annotations = []canvas.Annotation{
		{ID: 1, Kind: canvas.ToolRect, Start: canvas.PointF{X: 120, Y: 120}, End: canvas.PointF{X: 280, Y: 220}, Color: ui.Hex("#FF3B30"), StrokeWidth: 3},
	}
	ov.pane.setSelectedAnnotation(0)
	ov.pane.toggleTool(canvas.ToolRect)
	if ov.pane.activeTool != canvas.ToolSelect || ov.pane.selectedIdx != -1 || ov.pane.hasOverlaySubBar() {
		t.Fatalf("expected overlay toggleTool off to collapse sub-bar and clear selection, got tool=%v sel=%d sub=%v",
			ov.pane.activeTool, ov.pane.selectedIdx, ov.pane.hasOverlaySubBar())
	}
}

func TestStudioToolbarNoFlickerOnCanvasPressAndRelease(t *testing.T) {
	a := New()
	ed := NewEditorState(a)
	ed.LoadImage(makeTwoToneTestImage(800, 500), "issue16-toolbar-flicker")
	// Pre-existing annotation on canvas (selected, with undo already enabled as after drawing #1).
	ed.pushUndo()
	ed.annotations = []canvas.Annotation{
		{
			ID:          1,
			Kind:        canvas.ToolArrow,
			Start:       canvas.PointF{X: 120, Y: 120},
			End:         canvas.PointF{X: 260, Y: 180},
			Color:       ui.Hex("#FF3B30"),
			StrokeWidth: 3,
		},
	}
	ed.selectTool(canvas.ToolArrow)
	ed.setSelectedAnnotation(0)

	// Keep animations enabled (ReduceMotion: false) so any accidental remount of
	// studio-command-console or studio-sub-pill visibly replays PanelTransition/MorphBarTransition!
	tt := ui.NewTesterWith(ed.View, 1220, 780, ui.TesterOptions{
		Preferences: ui.Preferences{ReduceMotion: false, ReduceTransparency: true},
	})
	tt.Frame()
	tt.Advance(600 * time.Millisecond)

	// Snapshot settled rendered pixels of the bottom console + contextual ribbon region.
	const barTopY = 668
	snapshotBottomBars := func() []byte {
		img := tt.Image()
		b := img.Bounds()
		startOff := (barTopY - b.Min.Y) * img.Stride
		cp := make([]byte, len(img.Pix)-startOff)
		copy(cp, img.Pix[startOff:])
		return cp
	}
	maxChannelDiff := func(a, b []byte) int {
		maxD := 0
		for i := range a {
			d := int(a[i]) - int(b[i])
			if d < 0 {
				d = -d
			}
			if d > maxD {
				maxD = d
			}
		}
		return maxD
	}

	settledBars := snapshotBottomBars()
	copyBefore, ok := tt.Find("复制")
	if !ok {
		t.Fatalf("expected 复制 button in settled bottom console")
	}

	toView := func(ix, iy float32) (float32, float32) {
		return ed.panX + ix*ed.zoom, ed.panY + iy*ed.zoom
	}

	// 1. Press on canvas while an existing annotation is selected -> quick-pill disappears,
	//    but the bottom console and Arrow contextual ribbon MUST NOT remount or fade/slide!
	px0, py0 := toView(420, 260)
	tt.Press(px0, py0)
	tt.Advance(16 * time.Millisecond)
	copyOnPress, ok := tt.Find("复制")
	if !ok {
		t.Fatalf("expected 复制 button on press")
	}
	if math.Abs(float64(copyOnPress.Y-copyBefore.Y)) > 0.5 {
		t.Fatalf("bottom console jumped on canvas press: beforeY=%.2f pressY=%.2f", copyBefore.Y, copyOnPress.Y)
	}
	if diff := maxChannelDiff(settledBars, snapshotBottomBars()); diff > 8 {
		t.Fatalf("bottom console / contextual ribbon flickered on canvas press (max pixel diff=%d)", diff)
	}

	// 2. Drag and release to create a second arrow -> quick-pill reappears for the new arrow,
	//    and the bottom console + contextual ribbon MUST STILL NOT remount or flicker!
	px1, py1 := toView(560, 320)
	tt.Move(px1, py1)
	tt.Release(px1, py1)
	tt.Advance(16 * time.Millisecond)
	copyOnRelease, ok := tt.Find("复制")
	if !ok {
		t.Fatalf("expected 复制 button on release")
	}
	if math.Abs(float64(copyOnRelease.Y-copyBefore.Y)) > 0.5 {
		t.Fatalf("bottom console jumped on canvas release: beforeY=%.2f releaseY=%.2f", copyBefore.Y, copyOnRelease.Y)
	}
	if diff := maxChannelDiff(settledBars, snapshotBottomBars()); diff > 8 {
		t.Fatalf("bottom console / contextual ribbon flickered on canvas release (max pixel diff=%d)", diff)
	}
}

func TestStudioViewportZoomClampCenterAndPan(t *testing.T) {
	a := New()
	ed := NewEditorState(a)
	ed.LoadImage(makeTwoToneTestImage(1336, 829), "viewport-camera-test")

	tt := newFastUITester(ed.View, 1134, 717)
	tt.Frame()

	// 1. Repro issue #16 (image 2): zooming out to 15% with pointer hovering right above the bottom dock
	// must keep the artwork centered in the clear optical stage (never buried under the console).
	for i := 0; i < 16; i++ {
		tt.Wheel(567, 650, 0, 120)
	}
	if math.Abs(float64(ed.zoom-0.15)) > 0.01 {
		t.Fatalf("expected min zoom ~0.15, got %.3f", ed.zoom)
	}
	docW := 1336 * ed.zoom
	docH := 829 * ed.zoom
	wantX := (1134 - docW) * 0.5
	if math.Abs(float64(ed.panX-wantX)) > 1.5 {
		t.Fatalf("15%% artwork drifted horizontally: panX=%.1f want=%.1f", ed.panX, wantX)
	}
	if ed.panY < studioStagePadTop || ed.panY+docH > 717-studioStagePadBottomSub {
		t.Fatalf("15%% artwork not safely centered clear of top/bottom chrome: panY=%.1f bottom=%.1f", ed.panY, ed.panY+docH)
	}

	// 2. Repro issue #16 (image 1): zooming in at top-left then zooming back out at bottom-right
	// inside a wide window (1509x967) must recenter whenever artwork fits the safe stage.
	tt.SetSize(1509, 967)
	ed.fitPending = true
	tt.Frame()
	for i := 0; i < 6; i++ {
		tt.Wheel(300, 200, 0, -120)
	}
	for i := 0; i < 7; i++ {
		tt.Wheel(1200, 760, 0, 120)
	}
	docW = 1336 * ed.zoom
	docH = 829 * ed.zoom
	if docW <= 1509-studioStagePadX*2 {
		wantCenterX := (1509 - docW) * 0.5
		if math.Abs(float64(ed.panX-wantCenterX)) > 1.5 {
			t.Fatalf("expected fitted-width artwork recentered horizontally: panX=%.1f want=%.1f (zoom=%.2f)", ed.panX, wantCenterX, ed.zoom)
		}
	}
	if ed.panY < studioStagePadTop {
		t.Fatalf("expected artwork clear of top HUD after zoom out, got panY=%.1f", ed.panY)
	}

	// 3. Zooming in to 200% enables intuitive ToolSelect left-drag pan (with Grab cursor) and clamped edges.
	ed.zoomAroundCenter(2.0 / ed.zoom)
	tt.Frame()
	if !ed.canPanViewport() {
		t.Fatalf("expected canPanViewport() == true at 200%% zoom")
	}
	tt.Move(750, 460)
	if got := tt.Cursor(); got != ui.CursorGrab {
		t.Fatalf("expected CursorGrab over empty zoomed canvas in ToolSelect, got %v", got)
	}

	panBeforeX, panBeforeY := ed.panX, ed.panY
	tt.Press(750, 460)
	tt.Move(630, 380)
	tt.Release(630, 380)
	if ed.panX >= panBeforeX-20 || ed.panY >= panBeforeY-20 {
		t.Fatalf("expected ToolSelect left-drag to pan canvas: before=(%.1f,%.1f) after=(%.1f,%.1f)",
			panBeforeX, panBeforeY, ed.panX, ed.panY)
	}

	// Extreme pan stays clamped so bottom edge remains reachable above console and top edge clears header.
	tt.Press(750, 460)
	tt.Move(750, 460+5000)
	tt.Release(750, 460+5000)
	if math.Abs(float64(ed.panY-studioStagePadTop)) > 1.5 {
		t.Fatalf("expected downward pan clamped to top safe edge %.1f, got %.1f", studioStagePadTop, ed.panY)
	}

	// 4. Right-click drag while a drawing tool (ToolArrow) is active pans without creating an annotation,
	// and holding Space previews CursorGrab.
	ed.selectTool(canvas.ToolArrow)
	tt.Frame()
	tt.KeyDown(ui.KeySpace)
	tt.Move(750, 460)
	if got := tt.Cursor(); got != ui.CursorGrab {
		t.Fatalf("expected Space hold in ToolArrow to preview CursorGrab, got %v", got)
	}
	tt.KeyUp(ui.KeySpace)

	panBeforeX, panBeforeY = ed.panX, ed.panY
	tt.PressButton(1, 750, 460)
	tt.Move(690, 410)
	tt.ReleaseButton(1, 690, 410)
	if len(ed.annotations) != 0 {
		t.Fatalf("expected right-drag pan in ToolArrow to create 0 annotations, got %d", len(ed.annotations))
	}
	if ed.panX >= panBeforeX-10 && ed.panY >= panBeforeY-10 {
		t.Fatalf("expected right-drag pan in ToolArrow to move viewport: before=(%.1f,%.1f) after=(%.1f,%.1f)",
			panBeforeX, panBeforeY, ed.panX, ed.panY)
	}

	// 5. Clicking empty space without dragging in ToolSelect still clears selection; double-click resets to Fit.
	ed.annotations = []canvas.Annotation{
		{ID: 1, Kind: canvas.ToolRect, Start: canvas.PointF{X: 10, Y: 10}, End: canvas.PointF{X: 60, Y: 60}, Color: ui.Hex("#FF3B30"), StrokeWidth: 3},
	}
	ed.selectTool(canvas.ToolSelect)
	ed.setSelectedAnnotation(0)
	tt.Frame()
	tt.ClickAt(750, 460)
	if ed.selectedIdx != -1 {
		t.Fatalf("expected single empty click in zoomed ToolSelect to clear selection, got %d", ed.selectedIdx)
	}
	tt.ClickAt(750, 460) // second rapid click -> double-click resets to Fit
	tt.Frame()
	if ed.zoom >= 1.5 {
		t.Fatalf("expected double-click on empty canvas in ToolSelect to Fit-to-Window, got zoom=%.2f", ed.zoom)
	}
}

func TestStudioSelectionQuickPillOnCanvas(t *testing.T) {
	a := New()
	ed := NewEditorState(a)
	ed.LoadImage(GenerateSampleCanvas(), "quick-pill-test")
	ed.annotations = []canvas.Annotation{
		{
			ID:          1,
			Kind:        canvas.ToolRect,
			Start:       canvas.PointF{X: 160, Y: 140},
			End:         canvas.PointF{X: 340, Y: 240},
			Color:       ui.Hex("#FF3B30"),
			StrokeWidth: 3,
			Rounded:     true,
		},
	}
	ed.selectTool(canvas.ToolSelect)
	ed.setSelectedAnnotation(0)

	tt := newFastUITester(ed.View, 1220, 780)
	tt.Frame()

	rClone, ok := tt.Find("克隆")
	if !ok {
		t.Fatalf("expected on-canvas 克隆 quick action button above selected annotation")
	}
	rDel, ok := tt.Find("删除")
	if !ok {
		t.Fatalf("expected on-canvas 删除 quick action button above selected annotation")
	}
	// Quick-action pill must float near the annotation on canvas (well above bottom console!)
	if rClone.Y > 400 || rDel.Y > 400 {
		t.Fatalf("expected quick-action pill near selected annotation on canvas, got clone=%+v del=%+v", rClone, rDel)
	}

	if err := tt.Click("克隆"); err != nil {
		t.Fatalf("click on-canvas 克隆 failed: %v", err)
	}
	if len(ed.annotations) != 2 {
		t.Fatalf("expected 2 annotations after on-canvas clone, got %d", len(ed.annotations))
	}

	if err := tt.Click("删除"); err != nil {
		t.Fatalf("click on-canvas 删除 failed: %v", err)
	}
	if len(ed.annotations) != 1 {
		t.Fatalf("expected 1 annotation after on-canvas delete, got %d", len(ed.annotations))
	}
}

func TestStudioIntentControlsCaptureMenuAndZoomReveal(t *testing.T) {
	a := New()
	ed := NewEditorState(a)
	ed.LoadImage(GenerateSampleCanvas(), "intent-test")
	ed.selectTool(canvas.ToolSelect)

	tt := ui.NewTesterWith(ed.View, 1220, 780, ui.TesterOptions{
		Preferences: ui.Preferences{ReduceMotion: true, ReduceTransparency: true},
	})
	tt.Frame()

	// 1. At rest: secondary capture modes and zoom buttons are hidden.
	if _, ok := tt.Find("区域截图"); ok {
		t.Fatalf("expected secondary capture modes hidden until 新建 is clicked")
	}
	if _, ok := tt.Find("缩小"); ok {
		t.Fatalf("expected secondary zoom buttons hidden at rest")
	}

	// 2. Clicking "新建" reveals the Capture Intent Popover; Escape dismisses it.
	if err := tt.Click("新建截图"); err != nil {
		t.Fatalf("click 新建截图 failed: %v", err)
	}
	if !ed.captureOpen {
		t.Fatalf("expected captureOpen == true after clicking 新建截图")
	}
	for _, label := range []string{"区域截图", "长截图", "全屏截图", "延时 3 秒"} {
		if _, ok := tt.Find(label); !ok {
			t.Fatalf("expected %q in Capture Intent Popover", label)
		}
	}
	tt.Key(0, ui.KeyEscape)
	if ed.captureOpen {
		t.Fatalf("expected Escape to dismiss Capture Intent Popover")
	}

	// 3. Hovering the top-center "100%" zoom readout reveals 缩小 / 放大 / 适应窗口 by intent.
	rZoom, ok := tt.Find("100%")
	if !ok {
		t.Fatalf("expected 100%% zoom readout in top-center telemetry bar")
	}
	if rZoom.Y > 60 {
		t.Fatalf("expected 100%% zoom readout in top-center telemetry bar (Y<=60), got %+v", rZoom)
	}
	tt.Move(rZoom.X+rZoom.W*0.5, rZoom.Y+rZoom.H*0.5)
	tt.Frame()
	if _, ok := tt.Find("缩小"); !ok {
		t.Fatalf("expected 缩小 to appear when hovering zoom readout")
	}
	if _, ok := tt.Find("放大"); !ok {
		t.Fatalf("expected 放大 to appear when hovering zoom readout")
	}
	tt.Move(600, 360)
	tt.Advance(320 * time.Millisecond)
	if _, ok := tt.Find("缩小"); ok {
		t.Fatalf("expected secondary zoom buttons to hide again after leaving zoom strip")
	}
}

func TestStudioRedesignVisualSnapshots(t *testing.T) {
	dumpDir := os.Getenv("KOMA_PREVIEW_DIR")
	if dumpDir == "" {
		return
	}
	sample := GenerateSampleCanvas()

	// 1. Studio Light with 14-tool Direct Unified Console + Arrow Contextual Ribbon
	a := New()
	ed := NewEditorState(a)
	a.AddHistoryEntry(sample, "示例画布")
	ed.LoadImage(sample, "示例画布")
	ed.AddDemoAnnotations()
	ed.selectTool(canvas.ToolArrow)

	ttLight := newGlassPreviewTester(ed.View, 1220, 780)
	ttLight.Frame()
	savePreview(t, dumpDir, "v6_01_studio_light_direct_console.png", ttLight.Image())

	// 2. Studio Dark with 14-tool Direct Unified Console + Arrow Contextual Ribbon
	a.SetDarkMode(true)
	ttDark := newGlassPreviewTester(ed.View, 1220, 780)
	ttDark.Frame()
	savePreview(t, dumpDir, "v6_02_studio_dark_direct_console.png", ttDark.Image())
	a.SetDarkMode(false)

	// 3. Studio Light with On-Canvas Selection Quick-Action Pill (克隆 / 删除)
	ed.selectTool(canvas.ToolSelect)
	ed.setSelectedAnnotation(0)
	ttSel := newGlassPreviewTester(ed.View, 1220, 780)
	ttSel.Frame()
	savePreview(t, dumpDir, "v6_03_studio_light_selection_pill.png", ttSel.Image())

	// 4. Studio Light Pure Clean Idle (ToolSelect, zero annotations -> ONLY ONE sleek 48px console!)
	edClean := NewEditorState(a)
	edClean.LoadImage(sample, "纯净检视")
	edClean.selectTool(canvas.ToolSelect)
	ttClean := newGlassPreviewTester(edClean.View, 1220, 780)
	ttClean.Frame()
	savePreview(t, dumpDir, "v6_04_studio_light_clean_idle.png", ttClean.Image())
}
