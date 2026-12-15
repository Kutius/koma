package app

import (
	"image"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"

	"koma/internal/canvas"
	"koma/internal/ocr"
	"koma/internal/winapi"
)

func TestLiveTextLineReconstructionAndPunctuation(t *testing.T) {
	words := []winapi.OCRWord{
		{Text: "地址：", Rect: image.Rect(10, 10, 60, 30)},
		{Text: "北京市朝阳区", Rect: image.Rect(62, 10, 180, 30)},
		{Text: "https://koma.dev/docs", Rect: image.Rect(10, 44, 220, 64)},
		{Text: "(v1.2)", Rect: image.Rect(232, 44, 290, 64)},
	}
	var st liveTextState
	st.SetResult(winapi.OCRResult{Words: words}, ocr.EngineSystem, image.Point{}, nil, image.Rectangle{})

	if len(st.Lines) != 2 {
		t.Fatalf("expected 2 reading lines, got %d", len(st.Lines))
	}
	// Exact punctuation (colon, parentheses, URL slashes/dots) MUST be preserved!
	wantAll := "地址：北京市朝阳区\nhttps://koma.dev/docs (v1.2)"
	if got := st.AllText(); got != wantAll {
		t.Fatalf("AllText() = %q, want %q", got, wantAll)
	}
}

func TestLiveTextVisualSegmentsAvoidBridgingColumnGutters(t *testing.T) {
	words := []winapi.OCRWord{
		{Text: "14.2", Rect: image.Rect(120, 54, 178, 82)},
		{Text: "ms", Rect: image.Rect(184, 54, 224, 82)},
		// Separate KPI card 98px to the right on the exact same row
		{Text: "48.9k/s", Rect: image.Rect(322, 54, 424, 82)},
	}
	var st liveTextState
	st.SetResult(winapi.OCRResult{Words: words}, ocr.EngineSystem, image.Point{}, nil, image.Rectangle{})
	if len(st.Lines) != 1 {
		t.Fatalf("expected 1 visual row, got %d", len(st.Lines))
	}
	segs := st.Lines[0].VisualRects
	if len(segs) != 2 {
		t.Fatalf("expected 2 highlight segments split at column gutter, got %d: %+v", len(segs), segs)
	}
	if segs[0].Max.X >= 260 || segs[1].Min.X <= 300 {
		t.Fatalf("expected segments to stay tight around each card without bridging gutter: %+v", segs)
	}
}

func TestLiveTextClickDoubleClickDragShiftCtrlSelect(t *testing.T) {
	words := []winapi.OCRWord{
		{Text: "Hello", Rect: image.Rect(20, 20, 90, 44)},
		{Text: "alice@koma.dev", Rect: image.Rect(105, 20, 275, 44)},
		{Text: "一帧清光", Rect: image.Rect(20, 60, 120, 84)},
		{Text: "恰如其分。", Rect: image.Rect(132, 60, 250, 84)},
	}
	var st liveTextState
	st.SetResult(winapi.OCRResult{Words: words}, ocr.EngineSystem, image.Point{}, nil, image.Rectangle{})

	// 1. Single-click atomic email token selects the entire email address cleanly
	st.PointerDown(190, 32, 1, 0)
	st.PointerUp(190, 32, 0, false)
	if got := st.SelectedText(); got != "alice@koma.dev" {
		t.Fatalf("single-click email = %q, want %q", got, "alice@koma.dev")
	}

	// 2. PrimaryMod+Click adds a second disjoint token in reading order
	st.PointerDown(60, 72, 1, primaryMod)
	st.PointerUp(60, 72, primaryMod, false)
	if got := st.SelectedText(); got != "alice@koma.dev\n一帧清光" {
		t.Fatalf("PrimaryMod+Click multi-select = %q, want %q", got, "alice@koma.dev\n一帧清光")
	}

	// 3. Double-click selects the entire reading line
	st.PointerDown(50, 32, 2, 0)
	if got := st.SelectedText(); got != "Hello alice@koma.dev" {
		t.Fatalf("double-click whole line = %q, want %q", got, "Hello alice@koma.dev")
	}

	// 4. Drag across multiple lines selects reading-order character span
	st.PointerDown(22, 32, 1, 0)
	st.PointerMove(120, 72)
	st.PointerUp(120, 72, 0, false)
	gotDrag := st.SelectedText()
	if !strings.Contains(gotDrag, "Hello alice@koma.dev\n") || !strings.Contains(gotDrag, "一帧清光") {
		t.Fatalf("multi-line drag selection = %q, expected first line + 一帧清光", gotDrag)
	}

	// 5. SelectAll selects everything and SelectionBoundsPx is non-empty
	st.SelectAll()
	if !st.IsAllSelected() {
		t.Fatalf("expected IsAllSelected() true after SelectAll")
	}
	if _, ok := st.SelectionBoundsPx(); !ok {
		t.Fatalf("expected non-empty SelectionBoundsPx after SelectAll")
	}

	// 6. Clicking empty space clears selection
	st.PointerDown(400, 200, 1, 0)
	st.PointerUp(400, 200, 0, false)
	if st.HasSelection() {
		t.Fatalf("expected clicking empty space to clear selection, got %q", st.SelectedText())
	}
}

func TestOverlayLiveOCREndToEndHeadless(t *testing.T) {
	a := New()
	a.SetOCRDataDir(t.TempDir())
	img := GenerateSampleCanvas()
	ov := NewTestOverlayView(a, img, canvas.ToolSelect)
	tt := newFastUITester(ov.View, 860, 520)

	// Inject synthetic OCR results in selection-local coordinates (selection is 140,70 -> 740,410)
	ov.ApplyLiveOCRResultForTest(winapi.OCRResult{
		Text:  "Koma Live Text\nhello@koma.dev",
		Lines: []string{"Koma Live Text", "hello@koma.dev"},
		Words: []winapi.OCRWord{
			{Text: "Koma", Rect: image.Rect(40, 40, 120, 66)},
			{Text: "Live", Rect: image.Rect(132, 40, 195, 66)},
			{Text: "Text", Rect: image.Rect(208, 40, 275, 66)},
			{Text: "hello@koma.dev", Rect: image.Rect(40, 96, 250, 122)},
		},
	})
	tt.Frame()

	if !ov.LiveOCRActive() {
		t.Fatalf("expected overlay Live OCR to be active in-place")
	}
	if !ov.HasSelection() {
		t.Fatalf("expected overlay selection to stay intact in Live OCR mode")
	}
	if !tt.HasText("复制全部") || !tt.HasText("文本窗口") || !tt.HasText("全选") {
		t.Fatalf("expected Live OCR secondary toolbar controls, got texts: %q", tt.Texts())
	}

	// Click directly on "hello@koma.dev" (selection origin 140,70 + word 40..250, 96..122 => ~260, 179)
	tt.ClickAt(260, 179)
	if got := ov.LiveOCRSelectedText(); got != "hello@koma.dev" {
		t.Fatalf("clicking recognized email on overlay selected %q, want %q", got, "hello@koma.dev")
	}
	if _, ok := tt.Find("复制文字"); !ok {
		t.Fatalf("expected floating quick-copy pill (复制文字) to appear beside selection")
	}
	if tt.HasText("复制选中") || tt.HasText("复制全部") {
		t.Fatalf("expected secondary toolbar to yield copy CTA while floating quick-copy pill is visible, got texts: %q", tt.Texts())
	}
	if !tt.HasText("已选 14 字") {
		t.Fatalf("expected secondary toolbar to show selected char count, got texts: %q", tt.Texts())
	}

	// Double-click "Koma" (140+80=220, 70+53=123) selects the entire line
	tt.ClickAt(220, 123)
	tt.ClickAt(220, 123)
	if got := ov.LiveOCRSelectedText(); got != "Koma Live Text" {
		t.Fatalf("double-clicking line selected %q, want %q", got, "Koma Live Text")
	}

	// Click "全选" chip selects all recognized text
	if err := tt.Click("全选"); err != nil {
		t.Fatalf("click 全选 failed: %v", err)
	}
	if got := ov.LiveOCRSelectedText(); got != "Koma Live Text\nhello@koma.dev" {
		t.Fatalf("after 全选 selected %q", got)
	}

	// Esc exits Live OCR mode cleanly while preserving the screenshot selection
	tt.Key(0, ui.KeyEscape)
	if ov.LiveOCRActive() {
		t.Fatalf("expected Esc to exit Live OCR mode")
	}
	if !ov.HasSelection() {
		t.Fatalf("expected exiting Live OCR mode via Esc to keep screenshot selection")
	}
}

func TestStudioLiveOCREndToEndHeadless(t *testing.T) {
	a := New()
	a.SetOCRDataDir(t.TempDir())
	ed := NewEditorState(a)
	ed.LoadImage(GenerateSampleCanvas(), "实况文本测试")
	tt := newFastUITester(ed.View, 1220, 780)

	ed.ApplyLiveOCRResultForTest(winapi.OCRResult{
		Text:  "Koma Studio\ncontact@koma.dev",
		Lines: []string{"Koma Studio", "contact@koma.dev"},
		Words: []winapi.OCRWord{
			{Text: "Koma", Rect: image.Rect(160, 120, 260, 150)},
			{Text: "Studio", Rect: image.Rect(276, 120, 390, 150)},
			{Text: "contact@koma.dev", Rect: image.Rect(160, 180, 420, 210)},
		},
	})
	tt.Frame()

	if !ed.LiveOCRActive() {
		t.Fatalf("expected Studio Live OCR mode to be active")
	}
	if !tt.HasText("复制全部") || !tt.HasText("文本窗口") {
		t.Fatalf("expected Studio bottom contextual bar to show OCR controls, got texts: %q", tt.Texts())
	}

	// Click "contact@koma.dev" in viewport coordinates (panX + imgX*zoom, panY + imgY*zoom)
	vx := ed.panX + 260*ed.zoom
	vy := ed.panY + 195*ed.zoom
	tt.ClickAt(vx, vy)
	if got := ed.LiveOCRSelectedText(); got != "contact@koma.dev" {
		t.Fatalf("clicking recognized email in Studio selected %q, want %q", got, "contact@koma.dev")
	}
	if _, ok := tt.Find("复制文字"); !ok {
		t.Fatalf("expected Studio floating quick-copy pill to appear beside selected text")
	}
	if tt.HasText("复制选中") || tt.HasText("复制全部") {
		t.Fatalf("expected Studio bottom bar to omit duplicate copy CTA while selection pill is visible, got texts: %q", tt.Texts())
	}

	// Esc exits Studio Live OCR mode cleanly
	tt.Key(0, ui.KeyEscape)
	if ed.LiveOCRActive() {
		t.Fatalf("expected Esc to exit Studio Live OCR mode")
	}
}

func TestOverlayCustomOCRShortcutAutoCopyAndGlobalReentry(t *testing.T) {
	// 1. Custom local OCR shortcut triggers Live OCR in overlay & Studio, while old Shift+O does not
	a := New()
	a.SetOCRDataDir(t.TempDir())
	if err := a.SetLocalShortcut(LocalActionOCR, "F"); err != nil {
		t.Fatalf("SetLocalShortcut(LocalActionOCR, F): %v", err)
	}
	img := GenerateSampleCanvas()
	ov := NewTestOverlayView(a, img, canvas.ToolSelect)
	tt := newFastUITester(ov.View, 860, 520)

	tt.Key(ui.Shift, ui.KeyO)
	if ov.LiveOCRActive() {
		t.Fatalf("old Shift+O should not trigger OCR when customized to F")
	}
	tt.Key(0, ui.KeyF)
	if !ov.LiveOCRActive() {
		t.Fatalf("custom shortcut F should trigger Live OCR in overlay")
	}

	// 2. OCRAutoCopy=true: non-empty OCR result auto-copies and closes overlay
	var copied string
	a2 := New()
	a2.SetOCRDataDir(t.TempDir())
	a2.SetOCRAutoCopy(true)
	a2.clipboardWriteHook = func(s string) { copied = s }
	ov2 := NewTestOverlayView(a2, img, canvas.ToolSelect)
	tt2 := newFastUITester(ov2.View, 860, 520)

	ov2.DeliverLiveOCRResultForTest(winapi.OCRResult{
		Text:  "自动复制测试",
		Lines: []string{"自动复制测试"},
		Words: []winapi.OCRWord{{Text: "自动复制测试", Rect: image.Rect(20, 20, 140, 44)}},
	}, "")
	tt2.Frame()
	if copied != "自动复制测试" {
		t.Fatalf("auto-copied text = %q, want %q", copied, "自动复制测试")
	}
	if !ov2.Closed() {
		t.Fatalf("expected overlay to close automatically after auto-copying OCR text")
	}

	// 3. OCRAutoCopy=true: empty OCR result must NOT close overlay so user can retry/switch engine
	copied = ""
	ov3 := NewTestOverlayView(a2, img, canvas.ToolSelect)
	tt3 := newFastUITester(ov3.View, 860, 520)
	ov3.DeliverLiveOCRResultForTest(winapi.OCRResult{}, "")
	tt3.Frame()
	if copied != "" {
		t.Fatalf("expected nothing copied on empty OCR result, got %q", copied)
	}
	if ov3.Closed() {
		t.Fatalf("expected overlay to stay open when OCR finds no text")
	}

	// 4. OCRAutoCopy=true in Studio: auto-copies text while keeping Live Text open
	copied = ""
	ed := NewEditorState(a2)
	ed.LoadImage(img, "自动复制工作台")
	ttEd := newFastUITester(ed.View, 1220, 780)
	ed.DeliverLiveOCRResultForTest(winapi.OCRResult{
		Text:  "Studio Auto Copy",
		Lines: []string{"Studio Auto Copy"},
		Words: []winapi.OCRWord{{Text: "Studio", Rect: image.Rect(20, 20, 100, 44)}, {Text: "Auto", Rect: image.Rect(110, 20, 160, 44)}, {Text: "Copy", Rect: image.Rect(170, 20, 220, 44)}},
	}, "")
	ttEd.Frame()
	if copied != "Studio Auto Copy" {
		t.Fatalf("Studio auto-copied text = %q, want %q", copied, "Studio Auto Copy")
	}
	if !ed.LiveOCRActive() {
		t.Fatalf("expected Studio to keep Live Text active after auto-copying")
	}

	// 5. Global HotkeyOCR re-entry while overlay already has a selection launches Live OCR
	a3 := New()
	a3.SetOCRDataDir(t.TempDir())
	ov4 := NewTestOverlayView(a3, img, canvas.ToolSelect)
	ov4.AttachActiveOverlayForTest()
	tt4 := newFastUITester(ov4.View, 860, 520)
	tt4.Frame()
	a3.StartOCRCapture(false)
	if !ov4.LiveOCRActive() {
		t.Fatalf("expected StartOCRCapture while overlay has selection to trigger Live OCR directly")
	}

	// 6. Global HotkeyOCR re-entry while overlay has NO selection promotes captureModeOCR
	a4 := New()
	a4.SetOCRDataDir(t.TempDir())
	p := newTestOverlayPane(a4, img, captureModeArea)
	ov5 := &TestOverlayHandle{pane: p, View: p.view}
	ov5.AttachActiveOverlayForTest()
	tt5 := newFastUITester(ov5.View, 860, 520)
	a4.StartOCRCapture(false)
	tt5.Press(120, 80)
	tt5.Move(420, 240)
	tt5.Release(420, 240)
	if !ov5.LiveOCRActive() {
		t.Fatalf("expected StartOCRCapture before selection to promote session to direct OCR mode")
	}
}

func TestOverlayLiveOCRFloatingCopyPillClosesSafely(t *testing.T) {
	for _, tc := range []struct {
		name           string
		resetBarBefore bool
	}{
		{name: "steady_toolbar", resetBarBefore: false},
		{name: "toolbar_resample_needed", resetBarBefore: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var copied string
			a := New()
			a.SetOCRDataDir(t.TempDir())
			a.clipboardWriteHook = func(s string) { copied = s }
			img := GenerateSampleCanvas()
			ov := NewTestOverlayView(a, img, canvas.ToolSelect)
			tt := newFastUITester(ov.View, 860, 520)

			ov.ApplyLiveOCRResultForTest(winapi.OCRResult{
				Text:  "Koma Live Text\nhello@koma.dev",
				Lines: []string{"Koma Live Text", "hello@koma.dev"},
				Words: []winapi.OCRWord{
					{Text: "Koma", Rect: image.Rect(40, 40, 120, 66)},
					{Text: "hello@koma.dev", Rect: image.Rect(40, 96, 250, 122)},
				},
			})
			tt.Frame()

			// Select "hello@koma.dev" to reveal the floating quick-copy pill.
			tt.ClickAt(260, 179)
			if got := ov.LiveOCRSelectedText(); got != "hello@koma.dev" {
				t.Fatalf("selected text = %q, want %q", got, "hello@koma.dev")
			}

			if tc.resetBarBefore {
				// Force renderQQGlassToolbar's adaptGlassForRect branch to trigger if
				// overlay_view ever falls through after closeAll() nils p.capture.Image.
				ov.pane.hasBarKind = false
			}

			if err := tt.Click("复制文字"); err != nil {
				t.Fatalf("clicking floating copy pill failed: %v", err)
			}
			if copied != "hello@koma.dev" {
				t.Fatalf("copied = %q, want %q", copied, "hello@koma.dev")
			}
			if !ov.Closed() {
				t.Fatalf("expected overlay session to close after clicking floating copy pill")
			}
			// Extra frames after teardown must remain safe no-ops.
			tt.Frame()
		})
	}
}
