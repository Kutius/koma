package app

import (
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
