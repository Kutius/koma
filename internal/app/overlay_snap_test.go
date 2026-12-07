package app

import (
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"testing"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"koma/internal/canvas"
	"koma/internal/winapi"
)

func makeSnapHierarchyTestPane(t *testing.T) (*overlaySession, *overlayPane, *ui.Tester) {
	t.Helper()
	a := New()
	mon := winapi.Monitor{
		Handle:     0x3001,
		DeviceName: `\\.\DISPLAY1`,
		Bounds:     image.Rect(0, 0, 1200, 800),
		DPI:        144,
		Scale:      1.5,
		Primary:    true,
	}
	disp := mygo.Display{
		ID:          int64(mon.Handle),
		Label:       mon.DeviceName,
		Bounds:      mygo.Rectangle{X: 0, Y: 0, Width: 800, Height: 533},
		ScaleFactor: 1.5,
		Primary:     true,
	}
	win := winapi.WindowInfo{
		Handle:       0x7777,
		Title:        "Koma Studio",
		Bounds:       image.Rect(150, 90, 1050, 690), // DIP: (100,60)-(700,460)
		CornerRadius: 8,
		Maximized:    false,
	}
	capImg := solidTestRGBA(1200, 800, color.RGBA{R: 238, G: 242, B: 248, A: 255})
	sess := &overlaySession{
		app:     a,
		windows: []winapi.WindowInfo{win},
	}
	sess.SetWindowElementsForTest(win.Handle, []winapi.SnapRect{
		// Sidebar panel: DIP (100,90)-(280,460)
		{Title: "侧边栏", Bounds: image.Rect(150, 135, 420, 690), Depth: 1},
		// Specific card inside sidebar: DIP (110,120)-(270,240)
		{Title: "导航卡片", Bounds: image.Rect(165, 180, 405, 360), Depth: 2},
		// Right main content area: DIP (280,90)-(700,460)
		{Title: "主内容区", Bounds: image.Rect(420, 135, 1050, 690), Depth: 1},
	})

	pane := newOverlayPane(sess, disp, winapi.MonitorCapture{Monitor: mon, Image: capImg}, []winapi.WindowInfo{win})
	sess.panes = []*overlayPane{pane}

	tt := ui.NewTesterWith(pane.view, disp.Bounds.Width, disp.Bounds.Height, ui.TesterOptions{
		Preferences: ui.Preferences{
			ReduceMotion:       true,
			ReduceTransparency: true,
		},
	})
	return sess, pane, tt
}

func TestSnapHierarchyWindowFirstStickyAndLazyUIA(t *testing.T) {
	sess, p, tt := makeSnapHierarchyTestPane(t)

	// 1. Default hover over window MUST snap to the full top-level window (NOT inner child controls)
	// and MUST NOT lazily spawn the COM UIA prober in Window mode!
	tt.Move(180, 180)
	target, ok := p.activeSnapTarget()
	if !ok || !target.isWindow || target.title != "Koma Studio" {
		t.Fatalf("expected calm default top-level window snap, got ok=%v target=%+v", ok, target)
	}
	if sess.prober != nil {
		t.Fatalf("expected lazy UIA prober to remain nil during default Window mode")
	}

	// Moving mouse around inside the window stays calmly on the full window.
	tt.Move(220, 210)
	target, _ = p.activeSnapTarget()
	if !target.isWindow || p.snapPolicy != snapPolicyWindow {
		t.Fatalf("expected mouse move to stay on full window, got policy=%v target=%+v", p.snapPolicy, target)
	}

	// 2. When snapped on the full top-level window, Shift+Tab and Wheel Up MUST NOT expand
	// past the window (e.g. to Full Screen / parent desktop).
	tt.Key(ui.Shift, ui.KeyTab)
	target, _ = p.activeSnapTarget()
	if !target.isWindow || target.isScreen || p.snapPolicy != snapPolicyWindow {
		t.Fatalf("Shift+Tab on full window must stay on window, got policy=%v target=%+v", p.snapPolicy, target)
	}
	tt.Wheel(220, 210, 0, -120)
	target, _ = p.activeSnapTarget()
	if !target.isWindow || target.isScreen || p.snapPolicy != snapPolicyWindow {
		t.Fatalf("Wheel Up on full window must stay on window, got policy=%v target=%+v", p.snapPolicy, target)
	}

	// 3. Pressing Tab on full window drills INWARD into child elements (never outward to parent/screen),
	// cycling: Window -> Sidebar -> Card -> Window.
	tt.Move(180, 180)
	tt.Key(0, ui.KeyTab) // Window -> Sidebar
	target, _ = p.activeSnapTarget()
	if target.title != "侧边栏" || target.isScreen || p.snapPolicy != snapPolicyElement {
		t.Fatalf("expected Tab from Window to drill into '侧边栏', got policy=%v target=%+v", p.snapPolicy, target)
	}

	// 4. Moving mouse inside '侧边栏' (even across '导航卡片') MUST HOLD '侧边栏' steady!
	tt.Move(195, 195)
	tt.Move(160, 210)
	target, _ = p.activeSnapTarget()
	if target.title != "侧边栏" {
		t.Fatalf("expected pinned parent container '侧边栏' to stay steady while cursor remains inside it, got %+v", target)
	}

	// 5. Tab again drills deeper into '导航卡片', and Tab once more wraps cleanly back to 'Koma Studio' (Window).
	tt.Key(0, ui.KeyTab)
	target, _ = p.activeSnapTarget()
	if target.title != "导航卡片" {
		t.Fatalf("expected second Tab to reach '导航卡片', got %+v", target)
	}
	tt.Key(0, ui.KeyTab)
	target, _ = p.activeSnapTarget()
	if !target.isWindow || p.snapPolicy != snapPolicyWindow {
		t.Fatalf("expected Tab from deepest child to wrap back to full Window, got policy=%v target=%+v", p.snapPolicy, target)
	}

	// 6. Wheel Down drills in (Window -> Sidebar -> Card), Wheel Up steps back out to Window and stops there!
	tt.Wheel(160, 210, 0, 120) // Window -> Sidebar
	tt.Wheel(160, 210, 0, 120) // Sidebar -> Card
	target, _ = p.activeSnapTarget()
	if target.title != "导航卡片" {
		t.Fatalf("expected wheel down to reach '导航卡片', got %+v", target)
	}
	tt.Wheel(160, 210, 0, -120) // Card -> Sidebar
	tt.Wheel(160, 210, 0, -120) // Sidebar -> Window
	tt.Wheel(160, 210, 0, -120) // Clamps at Window (never expands to Full Screen)
	if p.snapPolicy != snapPolicyWindow {
		t.Fatalf("expected scrolling back up to Window to restore snapPolicyWindow, got %v", p.snapPolicy)
	}
	tt.Move(220, 220)
	tt.Move(480, 280)
	target, _ = p.activeSnapTarget()
	if !target.isWindow {
		t.Fatalf("after returning to Window, moving mouse must stay on Window (not drop back to sub-element), got %+v", target)
	}

	// 7. Hovering empty desktop outside any window snaps cleanly to Full Screen.
	tt.Move(30, 30)
	target, ok = p.activeSnapTarget()
	if !ok || !target.isScreen {
		t.Fatalf("expected empty desktop hover to snap to Full Screen, got ok=%v target=%+v", ok, target)
	}
}

func TestWindowCaptureStyleSettingsAndSilentWCycling(t *testing.T) {
	sess, p, tt := makeSnapHierarchyTestPane(t)

	// 1. Default setting (WindowCaptureRounded): clicking top-level rounded window enables
	// transparent rounded corners and displays the compact top-left corner chip (zero toolbar clutter).
	tt.Move(180, 180)
	tt.ClickAt(180, 180)
	if !p.hasSelection || !p.cleanWindow || !p.cleanWindowBadge || p.cleanWindowShadow || p.cleanWindowRadius != 8 {
		t.Fatalf("expected default rounded window (r=8, shadow=false, badge=true), got sel=%v clean=%v badge=%v shadow=%v r=%.1f",
			p.hasSelection, p.cleanWindow, p.cleanWindowBadge, p.cleanWindowShadow, p.cleanWindowRadius)
	}
	roundedOut := p.renderFinalSelection(800, 533)
	if roundedOut.Bounds().Dx() != 900 || roundedOut.Bounds().Dy() != 600 {
		t.Fatalf("expected exact 900x600 rounded export, got %v", roundedOut.Bounds())
	}
	if c := roundedOut.RGBAAt(0, 0); c.A != 0 {
		t.Fatalf("expected transparent corner pixel, got %+v", c)
	}

	// 2. Clicking the top-left corner style chip cycles: rounded -> rounded+shadow -> plain rect.
	tt.Click("切换窗口样式")
	if !p.cleanWindow || !p.cleanWindowShadow {
		t.Fatalf("expected clicking corner style chip to advance rounded -> rounded+shadow")
	}
	shadowOut := p.renderFinalSelection(800, 533)
	padX, padTop, padBottom := canvas.CleanWindowShadowPadding(1.5)
	if shadowOut.Bounds().Dx() != 900+padX*2 || shadowOut.Bounds().Dy() != 600+padTop+padBottom {
		t.Fatalf("unexpected shadowed export bounds %v", shadowOut.Bounds())
	}
	if below := shadowOut.RGBAAt(padX+450, padTop+600+6); below.A == 0 || below.A >= 160 {
		t.Fatalf("expected soft shadow beneath window, got %+v", below)
	}

	// Pin export omits shadow padding cleanly.
	pinOut := p.renderFinalSelectionOpts(800, 533, false)
	if pinOut.Bounds().Dx() != 900 || pinOut.Bounds().Dy() != 600 {
		t.Fatalf("expected pin export to omit shadow padding, got %v", pinOut.Bounds())
	}

	// Keyboard W also cycles from rounded+shadow -> plain rectangle.
	tt.Key(0, ui.KeyW)
	if p.cleanWindow || p.cleanWindowShadow {
		t.Fatalf("expected W to cycle from rounded+shadow to plain rectangle")
	}

	// 3. Configuring WindowCaptureShadow in Settings auto-applies rounded+shadow on next window click.
	cfgPath := filepath.Join(t.TempDir(), "settings.json")
	sess.app.SetSettingsPath(cfgPath)
	sess.app.SetWindowCaptureStyle(WindowCaptureShadow)

	// Verify persistence across reload.
	reloaded := New()
	reloaded.SetSettingsPath(cfgPath)
	if err := reloaded.LoadSettings(); err != nil {
		t.Fatalf("LoadSettings failed: %v", err)
	}
	if reloaded.WindowCaptureStyle() != WindowCaptureShadow {
		t.Fatalf("expected persisted WindowCaptureShadow, got %q", reloaded.WindowCaptureStyle())
	}

	tt.RightClickAt(180, 180)
	tt.Move(180, 180)
	tt.ClickAt(180, 180)
	if !p.cleanWindow || !p.cleanWindowShadow {
		t.Fatalf("expected WindowCaptureShadow setting to auto-enable rounded+shadow")
	}

	// 4. Configuring WindowCaptureRect disables auto-rounding completely.
	sess.app.SetWindowCaptureStyle(WindowCaptureRect)
	tt.RightClickAt(180, 180)
	tt.Move(180, 180)
	tt.ClickAt(180, 180)
	if p.cleanWindow || p.cleanWindowShadow {
		t.Fatalf("expected WindowCaptureRect to keep plain rectangle")
	}
}

func TestOverlayRoundedCutoutCornerPixelsSeamless(t *testing.T) {
	_, p, tt := makeSnapHierarchyTestPane(t)
	// 1. Pre-selection hover on rounded window (DIP 100..700, 60..460, r=8): no resize handles
	//    cover the corner vertices, so we can verify the 4-corner scissor-clipped rounded cutout
	//    pixel-for-pixel.
	tt.Move(180, 180)
	hoverImg := tt.Image()
	if hoverImg == nil {
		t.Fatalf("expected non-nil rendered hover overlay image")
	}
	inner := hoverImg.RGBAAt(400, 260)
	if inner.R < 230 || inner.G < 235 || inner.B < 240 {
		t.Fatalf("expected un-veiled bright interior pixel, got %+v", inner)
	}
	outer := hoverImg.RGBAAt(20, 20)
	if outer.R > 160 || outer.R < 115 {
		t.Fatalf("expected veiled outer backdrop pixel (~138), got %+v", outer)
	}
	// Top-left outer triangle outside the r=8 arc at (100, 60) must be veiled like outer backdrop.
	cornerOut := hoverImg.RGBAAt(100, 60)
	if cornerOut.R > 165 || cornerOut.R < 115 {
		t.Fatalf("expected corner outside rounded arc to be veiled (~138), got %+v", cornerOut)
	}
	// Just inside the rounded corner arc and right across the corner scissor tile boundary (~109, 116)
	// must stay un-veiled with zero double-veil or seam.
	cornerIn := hoverImg.RGBAAt(109, 69)
	if cornerIn.R < 225 {
		t.Fatalf("expected pixel inside rounded corner to stay un-veiled, got %+v", cornerIn)
	}
	pastCornerTile := hoverImg.RGBAAt(116, 65)
	if pastCornerTile.R < 225 {
		t.Fatalf("expected pixel past corner scissor tile to stay un-veiled with zero seam, got %+v", pastCornerTile)
	}

	// 2. Click to select (WindowCaptureRounded, no shadow) -> verify selection interior stays crisp.
	tt.ClickAt(180, 180)
	if !p.hasSelection || !p.cleanWindow || p.cleanWindowShadow {
		t.Fatalf("expected rounded window selection without shadow")
	}
	selImg := tt.Image()
	if selInner := selImg.RGBAAt(400, 260); selInner.R < 230 || selInner.G < 235 || selInner.B < 240 {
		t.Fatalf("expected selected rounded window interior un-veiled, got %+v", selInner)
	}
	if selPast := selImg.RGBAAt(116, 65); selPast.R < 225 {
		t.Fatalf("expected selected rounded window past corner tile un-veiled, got %+v", selPast)
	}
}

func TestPreSelectionLoupeShiftFormatHint(t *testing.T) {
	a := New()
	sample := GenerateSampleCanvas()
	w, h := sample.Bounds().Dx(), sample.Bounds().Dy()
	mon := winapi.Monitor{
		Handle:     0x4001,
		DeviceName: `\\.\DISPLAY1`,
		Bounds:     image.Rect(0, 0, w, h),
		DPI:        96,
		Scale:      1.0,
		Primary:    true,
	}
	disp := mygo.Display{
		ID:          int64(mon.Handle),
		Label:       mon.DeviceName,
		Bounds:      mygo.Rectangle{X: 0, Y: 0, Width: w, Height: h},
		ScaleFactor: 1.0,
		Primary:     true,
	}
	sess := &overlaySession{app: a}
	pane := newOverlayPane(sess, disp, winapi.MonitorCapture{Monitor: mon, Image: sample}, nil)
	sess.panes = []*overlayPane{pane}

	dumpDir := os.Getenv("KOMA_PREVIEW_DIR")
	opts := ui.TesterOptions{
		Preferences: ui.Preferences{
			ReduceMotion:       true,
			ReduceTransparency: dumpDir == "",
		},
	}
	tt := ui.NewTesterWith(pane.view, w, h, opts)
	tt.Move(495, 290)

	dump := func(name string, img image.Image) {
		if dumpDir == "" || img == nil {
			return
		}
		_ = os.MkdirAll(dumpDir, 0o755)
		f, err := os.Create(filepath.Join(dumpDir, name))
		if err != nil {
			return
		}
		defer f.Close()
		_ = png.Encode(f, img)
	}

	if pane.colorFmt != ColorFormatHEX {
		t.Fatalf("expected initial colorFmt=HEX, got %d", pane.colorFmt)
	}
	dump("v5_loupe_hex.png", tt.Image())

	// Switch to RGB and HSL via direct cycle matching Shift keydown
	pane.colorFmt = ColorFormatRGB
	tt.Move(496, 290)
	dump("v5_loupe_rgb.png", tt.Image())

	pane.colorFmt = ColorFormatHSL
	tt.Move(497, 290)
	dump("v5_loupe_hsl.png", tt.Image())

	if dumpDir != "" {
		aDark := New()
		aDark.SetThemeMode(ThemeModeDark)
		edDark := NewEditorState(aDark)
		ttHomeDark := ui.NewTesterWith(edDark.View, 1220, 780, opts)
		dump("v6_home_dark.png", ttHomeDark.Image())

		edDark.OpenSettings()
		ttSetDark := ui.NewTesterWith(edDark.View, 1220, 780, opts)
		dump("v6_settings_dark.png", ttSetDark.Image())
		edDark.CloseSettings()

		edDark.LoadImage(sample, "暗色看片台")
		edDark.AddDemoAnnotations()
		edDark.tool = canvas.ToolMeasure
		ttStudioDark := ui.NewTesterWith(edDark.View, 1220, 780, opts)
		dump("v6_studio_dark.png", ttStudioDark.Image())

		aLight := New()
		aLight.SetThemeMode(ThemeModeLight)
		edLight := NewEditorState(aLight)
		ttHomeLight := ui.NewTesterWith(edLight.View, 1220, 780, opts)
		dump("v6_home_light.png", ttHomeLight.Image())

		edLight.OpenSettings()
		ttSetLight := ui.NewTesterWith(edLight.View, 1220, 780, opts)
		dump("v6_settings_light.png", ttSetLight.Image())
		edLight.CloseSettings()

		ov := NewTestOverlayView(aDark, sample, canvas.ToolArrow)
		ttOv := ui.NewTesterWith(ov.View, w, h, opts)
		dump("v6_overlay_dark.png", ttOv.Image())

		ov.ApplyLiveOCRResultForTest(winapi.OCRResult{
			Text:  "P99 LATENCY\n14.2 ms",
			Lines: []string{"P99 LATENCY", "14.2 ms"},
			Words: []winapi.OCRWord{
				{Text: "P99", Rect: image.Rect(120, 30, 145, 44)},
				{Text: "LATENCY", Rect: image.Rect(149, 30, 204, 44)},
				{Text: "14.2", Rect: image.Rect(120, 54, 178, 82)},
				{Text: "ms", Rect: image.Rect(184, 54, 224, 82)},
			},
		})
		ttOCR := ui.NewTesterWith(ov.View, w, h, opts)
		ttOCR.Key(ui.Ctrl, ui.KeyA)
		dump("v6_overlay_live_ocr.png", ttOCR.Image())
	}
}

func TestOverlayInitialCursorSeedRendersSnapBoxOnFirstFrame(t *testing.T) {
	a := New()
	mon := winapi.Monitor{
		Handle:     0x3001,
		DeviceName: `\\.\DISPLAY1`,
		Bounds:     image.Rect(0, 0, 1200, 800),
		DPI:        144,
		Scale:      1.5,
		Primary:    true,
	}
	disp := mygo.Display{
		ID:          int64(mon.Handle),
		Label:       mon.DeviceName,
		Bounds:      mygo.Rectangle{X: 0, Y: 0, Width: 800, Height: 533},
		ScaleFactor: 1.5,
		Primary:     true,
	}
	win := winapi.WindowInfo{
		Handle:       0x7777,
		Title:        "Koma Studio",
		Bounds:       image.Rect(150, 90, 1050, 690), // DIP: (100,60)-(700,460)
		CornerRadius: 8,
	}
	capImg := solidTestRGBA(1200, 800, color.RGBA{R: 230, G: 235, B: 242, A: 255})
	sess := &overlaySession{
		app:     a,
		windows: []winapi.WindowInfo{win},
	}
	pane := newOverlayPane(sess, disp, winapi.MonitorCapture{Monitor: mon, Image: capImg}, []winapi.WindowInfo{win})
	sess.panes = []*overlayPane{pane}
	sess.hoverPane = pane

	// Seed cursor inside the window BEFORE Frame 0 is ever built (no PointerMove yet).
	pane.seedInitialCursorFromScreen(mygo.Point{X: 300, Y: 200}, image.Pt(450, 300), true)

	tt := ui.NewTesterWith(pane.view, disp.Bounds.Width, disp.Bounds.Height, ui.TesterOptions{
		Preferences: ui.Preferences{
			ReduceMotion:       true,
			ReduceTransparency: true,
		},
	})

	// Frame 0 must preserve the seeded snap target even though root.Hovered() is false before WM_MOUSEMOVE.
	if !pane.mouseInside || !pane.seededHover {
		t.Fatalf("expected seeded hover active on Frame 0, got mouseInside=%v seededHover=%v", pane.mouseInside, pane.seededHover)
	}
	target, ok := pane.activeSnapTarget()
	if !ok || !target.isWindow || target.title != "Koma Studio" {
		t.Fatalf("expected Frame 0 snap target 'Koma Studio', got ok=%v target=%+v", ok, target)
	}

	// Verify rendered Frame 0 already cuts out the bright window interior vs veiled background.
	frame0 := tt.Image()
	inside := frame0.RGBAAt(250, 200)
	outside := frame0.RGBAAt(20, 20)
	if int(inside.R)-int(outside.R) < 40 {
		t.Fatalf("expected Frame 0 to render bright window cutout vs veiled backdrop: inside=%v outside=%v", inside, outside)
	}

	// First real pointer move clears seededHover and normal pointer leave still clears hover state.
	tt.Move(250, 200)
	if pane.seededHover {
		t.Fatalf("expected real pointer move to clear seededHover")
	}
	tt.Move(-20, -20)
	tt.Frame()
	if pane.mouseInside || pane.hoveredWinIdx != -1 {
		t.Fatalf("expected pointer leave to clear hover after seededHover cleared, got mouseInside=%v hoveredWinIdx=%d", pane.mouseInside, pane.hoveredWinIdx)
	}
}

func BenchmarkRefreshSnapStackWindowMode(b *testing.B) {
	a := New()
	mon := winapi.Monitor{
		Handle:     0x3001,
		DeviceName: `\\.\DISPLAY1`,
		Bounds:     image.Rect(0, 0, 1920, 1080),
		DPI:        144,
		Scale:      1.5,
		Primary:    true,
	}
	disp := mygo.Display{
		ID:          int64(mon.Handle),
		Label:       mon.DeviceName,
		Bounds:      mygo.Rectangle{X: 0, Y: 0, Width: 1280, Height: 720},
		ScaleFactor: 1.5,
		Primary:     true,
	}
	win := winapi.WindowInfo{
		Handle:       0x7777,
		Title:        "Bench Window",
		Bounds:       image.Rect(150, 90, 1500, 900),
		CornerRadius: 8,
	}
	sess := &overlaySession{app: a, windows: []winapi.WindowInfo{win}}
	pane := newOverlayPane(sess, disp, winapi.MonitorCapture{Monitor: mon, Image: solidTestRGBA(64, 64, color.RGBA{A: 255})}, []winapi.WindowInfo{win})
	pane.mouseInside = true
	pane.refreshSnapStack(400, 300, 1280, 720)

	b.ResetTimer()
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		pane.refreshSnapStack(400+float32(i%50), 300+float32(i%40), 1280, 720)
	}
}
