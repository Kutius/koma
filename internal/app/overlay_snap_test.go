package app

import (
	"image"
	"image/color"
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

func TestElementSnapHierarchyWheelAndTab(t *testing.T) {
	_, p, tt := makeSnapHierarchyTestPane(t)

	// 1. Hover over the inner navigation card (DIP 180, 180 -> px 270, 270).
	tt.Move(180, 180)
	if len(p.snapStack) != 3 {
		t.Fatalf("expected 3 hierarchy levels (card -> sidebar -> window), got %d: %+v", len(p.snapStack), p.snapStack)
	}
	if p.snapLevel != 0 || p.snapStack[0].title != "导航卡片" {
		t.Fatalf("expected deepest element '导航卡片' at level 0, got level=%d title=%q", p.snapLevel, p.snapStack[p.snapLevel].title)
	}

	// 2. Scroll up expands outward: card -> sidebar -> full window, clamping at window.
	tt.Wheel(180, 180, 0, -120)
	if p.snapLevel != 1 || p.snapStack[p.snapLevel].title != "侧边栏" {
		t.Fatalf("expected wheel up to expand to '侧边栏', got level=%d title=%q", p.snapLevel, p.snapStack[p.snapLevel].title)
	}
	tt.Wheel(180, 180, 0, -120)
	if p.snapLevel != 2 || !p.snapStack[p.snapLevel].isWindow {
		t.Fatalf("expected wheel up to expand to window root, got level=%d %+v", p.snapLevel, p.snapStack[p.snapLevel])
	}
	tt.Wheel(180, 180, 0, -120)
	if p.snapLevel != 2 {
		t.Fatalf("expected wheel up to clamp at outermost window level 2, got %d", p.snapLevel)
	}

	// 3. Scroll down drills back inward: window -> sidebar.
	tt.Wheel(180, 180, 0, 120)
	if p.snapLevel != 1 || p.snapStack[p.snapLevel].title != "侧边栏" {
		t.Fatalf("expected wheel down to return to '侧边栏', got level=%d", p.snapLevel)
	}

	// 4. Tab wraps outward (1 -> 2 -> 0); Shift+Tab wraps inward (0 -> 2).
	tt.Key(0, ui.KeyTab)
	if p.snapLevel != 2 {
		t.Fatalf("expected Tab to advance to level 2, got %d", p.snapLevel)
	}
	tt.Key(0, ui.KeyTab)
	if p.snapLevel != 0 {
		t.Fatalf("expected Tab to wrap to level 0, got %d", p.snapLevel)
	}
	tt.Key(ui.Shift, ui.KeyTab)
	if p.snapLevel != 2 {
		t.Fatalf("expected Shift+Tab to wrap back to level 2, got %d", p.snapLevel)
	}

	// 5. Moving cursor to another area unlocks hierarchy and snaps directly to '主内容区'.
	tt.Move(460, 260)
	if p.snapLevel != 0 || p.snapStack[0].title != "主内容区" {
		t.Fatalf("expected moving to main area to snap to '主内容区', got level=%d stack=%+v", p.snapLevel, p.snapStack)
	}
}

func TestCleanRoundedWindowAutoAndToolbarFlow(t *testing.T) {
	_, p, tt := makeSnapHierarchyTestPane(t)

	// 1. Click inner element ('导航卡片') -> normal rectangular selection, cleanWindow OFF.
	tt.Move(180, 180)
	tt.ClickAt(180, 180)
	if !p.hasSelection {
		t.Fatalf("expected click on element to confirm selection")
	}
	if p.cleanWindow {
		t.Fatalf("clicking an inner element must NOT auto-enable cleanWindow")
	}

	// 2. Right-click to reset, step outward to rounded top-level window, single-click to select.
	tt.RightClickAt(180, 180)
	if p.hasSelection {
		t.Fatalf("expected right-click to clear selection")
	}
	tt.Move(180, 180)
	tt.Key(ui.Shift, ui.KeyTab) // wrap straight from 0 -> outermost window (level 2)
	if !p.snapStack[p.snapLevel].isWindow {
		t.Fatalf("expected window level active")
	}
	tt.ClickAt(180, 180)
	if !p.hasSelection {
		t.Fatalf("expected click on window to confirm selection")
	}
	if !p.cleanWindow || !p.cleanWindowAuto || p.cleanWindowRadius != 8 || p.cleanWindowShadow || p.cleanWindowPanel {
		t.Fatalf("expected auto rounded window (r=8, shadow=false, panel=false), got clean=%v auto=%v r=%.1f shadow=%v panel=%v",
			p.cleanWindow, p.cleanWindowAuto, p.cleanWindowRadius, p.cleanWindowShadow, p.cleanWindowPanel)
	}

	// Verify rounded-only export keeps exact WxH and clears outer corner pixels to transparent.
	roundedOut := p.renderFinalSelection(800, 533)
	if roundedOut == nil || roundedOut.Bounds().Dx() != 900 || roundedOut.Bounds().Dy() != 600 {
		t.Fatalf("expected exact 900x600 clean rounded export, got %v", roundedOut.Bounds())
	}
	if c := roundedOut.RGBAAt(0, 0); c.A != 0 {
		t.Fatalf("expected transparent corner pixel on rounded window export, got %+v", c)
	}
	if c := roundedOut.RGBAAt(450, 300); c.A != 255 {
		t.Fatalf("expected opaque window interior, got %+v", c)
	}

	// 3. Clicking the '纯净窗口' button opens its compact sub-pill without turning off cleanWindow.
	tt.Click("纯净窗口")
	if !p.cleanWindow || !p.cleanWindowPanel {
		t.Fatalf("expected clicking 纯净窗口 when auto-active to open sub-pill, got clean=%v panel=%v", p.cleanWindow, p.cleanWindowPanel)
	}
	// Click '12 px' and '自然投影' inside the sub-pill.
	tt.Click("12 px")
	tt.Click("自然投影")
	if p.cleanWindowRadius != 12 || !p.cleanWindowShadow {
		t.Fatalf("expected radius=12 and shadow=true, got r=%.1f shadow=%v", p.cleanWindowRadius, p.cleanWindowShadow)
	}

	// Verify shadowed export adds transparent padding + soft shadow beneath window.
	shadowOut := p.renderFinalSelection(800, 533)
	padX, padTop, padBottom := canvas.CleanWindowShadowPadding(1.5)
	if shadowOut.Bounds().Dx() != 900+padX*2 || shadowOut.Bounds().Dy() != 600+padTop+padBottom {
		t.Fatalf("unexpected shadowed window dimensions: %v", shadowOut.Bounds())
	}
	if below := shadowOut.RGBAAt(padX+450, padTop+600+6); below.A == 0 || below.A >= 160 {
		t.Fatalf("expected soft translucent shadow beneath window, got %+v", below)
	}

	// Pin export omits shadow padding so PinWindow doesn't get double borders.
	pinOut := p.renderFinalSelectionOpts(800, 533, false)
	if pinOut.Bounds().Dx() != 900 || pinOut.Bounds().Dy() != 600 {
		t.Fatalf("expected pin export to omit shadow padding (900x600), got %v", pinOut.Bounds())
	}

	// 4. Switching to Rect tool closes cleanWindowPanel while keeping cleanWindow active.
	tt.Key(0, ui.KeyR)
	if p.activeTool != canvas.ToolRect || p.cleanWindowPanel || !p.cleanWindow {
		t.Fatalf("expected Rect tool to close cleanWindowPanel while keeping cleanWindow=true, got tool=%v panel=%v clean=%v",
			p.activeTool, p.cleanWindowPanel, p.cleanWindow)
	}

	// 5. Shift+W toggles shadow off directly.
	tt.Key(ui.Shift, ui.KeyW)
	if p.cleanWindowShadow {
		t.Fatalf("expected Shift+W to toggle shadow off")
	}
}
