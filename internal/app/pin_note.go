package app

import (
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"koma/internal/canvas"
	"koma/internal/glasswork"
	"koma/internal/icons"
	"koma/internal/winapi"
)

type pinKind uint8

const (
	pinKindImage pinKind = iota
	pinKindText
	pinKindColor
)

var (
	reHexColor3 = regexp.MustCompile(`^#([0-9a-fA-F]{3})$`)
	reHexColor6 = regexp.MustCompile(`^#([0-9a-fA-F]{6})$`)
	reRGBColor  = regexp.MustCompile(`(?i)^rgba?\(\s*(\d{1,3})\s*,\s*(\d{1,3})\s*,\s*(\d{1,3})(?:\s*,\s*[0-9.]+)?\s*\)$`)
	reHSLColor  = regexp.MustCompile(`(?i)^hsla?\(\s*(\d{1,3})\s*,\s*(\d{1,3})%\s*,\s*(\d{1,3})%(?:\s*,\s*[0-9.]+)?\s*\)$`)
)

// ParseClipboardColor parses a strict CSS color token (#RGB, #RRGGBB, rgb(...), hsl(...)).
func ParseClipboardColor(raw string) (ui.Color, bool) {
	s := strings.TrimSpace(raw)
	if len(s) < 4 || len(s) > 48 || strings.ContainsAny(s, "\r\n") {
		return ui.Color{}, false
	}
	if m := reHexColor6.FindStringSubmatch(s); m != nil {
		v, err := strconv.ParseUint(m[1], 16, 32)
		if err != nil {
			return ui.Color{}, false
		}
		return ui.RGB(uint8(v>>16), uint8((v>>8)&0xFF), uint8(v&0xFF)), true
	}
	if m := reHexColor3.FindStringSubmatch(s); m != nil {
		v, err := strconv.ParseUint(m[1], 16, 16)
		if err != nil {
			return ui.Color{}, false
		}
		r := uint8((v >> 8) & 0xF)
		g := uint8((v >> 4) & 0xF)
		b := uint8(v & 0xF)
		return ui.RGB(r*17, g*17, b*17), true
	}
	if m := reRGBColor.FindStringSubmatch(s); m != nil {
		r, err1 := strconv.Atoi(m[1])
		g, err2 := strconv.Atoi(m[2])
		b, err3 := strconv.Atoi(m[3])
		if err1 != nil || err2 != nil || err3 != nil || r > 255 || g > 255 || b > 255 {
			return ui.Color{}, false
		}
		return ui.RGB(uint8(r), uint8(g), uint8(b)), true
	}
	if m := reHSLColor.FindStringSubmatch(s); m != nil {
		h, err1 := strconv.Atoi(m[1])
		sat, err2 := strconv.Atoi(m[2])
		lit, err3 := strconv.Atoi(m[3])
		if err1 != nil || err2 != nil || err3 != nil || h > 360 || sat > 100 || lit > 100 {
			return ui.Color{}, false
		}
		r, g, b := hslToRGB(float64(h%360), float64(sat)/100.0, float64(lit)/100.0)
		return ui.RGB(r, g, b), true
	}
	return ui.Color{}, false
}

func hslToRGB(h, s, l float64) (uint8, uint8, uint8) {
	c := (1 - math.Abs(2*l-1)) * s
	x := c * (1 - math.Abs(math.Mod(h/60.0, 2)-1))
	m := l - c/2
	var r1, g1, b1 float64
	switch {
	case h < 60:
		r1, g1, b1 = c, x, 0
	case h < 120:
		r1, g1, b1 = x, c, 0
	case h < 180:
		r1, g1, b1 = 0, c, x
	case h < 240:
		r1, g1, b1 = 0, x, c
	case h < 300:
		r1, g1, b1 = x, 0, c
	default:
		r1, g1, b1 = c, 0, x
	}
	toU8 := func(v float64) uint8 {
		return uint8(winapi.ClampInt(int(math.Round((v+m)*255)), 0, 255))
	}
	return toU8(r1), toU8(g1), toU8(b1)
}

func (pw *PinWindow) createNativeWindow(title string, x, y, w, h int) *mygo.Window {
	return mygo.NewWindow(mygo.WindowOptions{
		Title:          title,
		X:              x,
		Y:              y,
		Width:          w,
		Height:         h,
		UseContentSize: true,
		Frameless:      true,
		Transparent:    true,
		AlwaysOnTop:    true,
		Panel:          isMacOS,
		SkipTaskbar:    true,
		DisableShadow:  !pw.effectiveHasShadow(),
		CornerRadius:   0,
		Hidden:         true,
		Content:        ui.View(pw.view),
	})
}

func (a *App) registerPinWindow(pw *PinWindow, title string, x, y, w, h int) {
	pw.lastWinW, pw.lastWinH = w, h
	if a.skipPinNativeWindowForTest {
		a.mu.Lock()
		a.pins = append(a.pins, pw)
		a.mu.Unlock()
		return
	}
	// Always construct and wire the native window on the main thread so pw.setWindow
	// completes before pw.view ever executes its first frame, even when invoked from
	// background goroutines such as scrollSession.finishPin.
	mountOnMain := func() {
		win := pw.createNativeWindow(title, x, y, w, h)
		pw.setWindow(win)
		win.SetContentBounds(mygo.Rectangle{X: x, Y: y, Width: w, Height: h})
		pw.syncWindowConstraints()
		pw.syncNativeWindowChrome()
		configureFloatingWindow(win, false)
		win.OnResize(pw.handleWindowResize)

		a.mu.Lock()
		a.pins = append(a.pins, pw)
		a.mu.Unlock()
		a.refreshTrayMenu()

		win.OnBlur(func() {
			if pw.pendingEscClose {
				pw.pendingEscClose = false
				pw.closeWindow()
			}
		})

		win.OnClosed(func() {
			a.mu.Lock()
			for i, p := range a.pins {
				if p == pw {
					a.pins = append(a.pins[:i], a.pins[i+1:]...)
					break
				}
			}
			a.mu.Unlock()
			a.refreshTrayMenu()
			pw.releaseResources()
			reclaimMemoryAsync()
			a.scheduleTrayTrim()
		})
		win.Show()
	}
	if mygo.App.IsReady() {
		mygo.RunOnMain(mountOnMain)
	} else {
		mountOnMain()
	}
}

// OpenColorPin spawns a precision Liquid Glass optical color swatch card on the desktop.
func (a *App) OpenColorPin(col ui.Color) *PinWindow {
	col.A = 255
	const cardW, cardH = 248, 174
	x, y := centeredWindowPosition(displayWorkArea(activeDisplay()), cardW, cardH)

	pw := &PinWindow{
		app:         a,
		kind:        pinKindColor,
		swatchColor: col,
		baseW:       cardW,
		baseH:       cardH,
		scale:       1.0,
		opacity:     1.0,
	}
	a.registerPinWindow(pw, "Koma 色卡", x, y, cardW, cardH)
	return pw
}

// OpenTextPin spawns a Liquid Glass floating reference card for clipboard text or code snippets.
func (a *App) OpenTextPin(text string) *PinWindow {
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return nil
	}
	if len(trimmed) > 32<<10 {
		trimmed = trimmed[:32<<10]
	}
	lines := strings.Split(strings.ReplaceAll(trimmed, "\r\n", "\n"), "\n")
	maxRunes := 0
	for _, ln := range lines {
		if n := utf8.RuneCountInString(ln); n > maxRunes {
			maxRunes = n
		}
	}
	cardW := winapi.ClampInt(maxRunes*9+44, 260, 460)
	estLines := max(len(lines), int(math.Ceil(float64(utf8.RuneCountInString(trimmed))/float64(max(18, (cardW-36)/8)))))
	cardH := winapi.ClampInt(estLines*22+38, 108, 420)
	x, y := centeredWindowPosition(displayWorkArea(activeDisplay()), cardW, cardH)

	pw := &PinWindow{
		app:          a,
		kind:         pinKindText,
		noteText:     trimmed,
		noteFontSize: 13.5,
		baseW:        float64(cardW),
		baseH:        float64(cardH),
		scale:        1.0,
		opacity:      1.0,
	}
	a.registerPinWindow(pw, "Koma 便签", x, y, cardW, cardH)
	return pw
}

func (p *PinWindow) collapsedTitle() string {
	switch p.kind {
	case pinKindColor:
		return FormatPickedColor(p.swatchColor.R, p.swatchColor.G, p.swatchColor.B, ColorFormatHEX)
	case pinKindText:
		one := strings.Join(strings.Fields(p.noteText), " ")
		if rs := []rune(one); len(rs) > 18 {
			return string(rs[:17]) + "…"
		}
		return one
	default:
		if p.imgW > 0 && p.imgH > 0 {
			return fmt.Sprintf("%d × %d", p.imgW, p.imgH)
		}
		return "贴图"
	}
}

func (p *PinWindow) renderCollapsedPinView(c *ui.Context, hovered bool) {
	dark := p.app == nil || p.app.IsDarkMode()
	kind := glasswork.KindDark
	bg := ui.Hex("#1A1B20")
	if !dark {
		kind = glasswork.KindLight
		bg = ui.Hex("#F7F7F9")
	}
	inks := kind.Inks()
	effR := p.effectiveCornerRadius()

	// Pure DragWindow background pill (never call Material/Clicked/RightClicked on DragWindow,
	// because glasswork.Surface.BuildMaterial calls PointerPosition() which sets flagTrackPointer
	// and disables MyGo's native DragWindow drag check!)
	card := ui.Box(c.Key("pin-collapsed-drag")).Absolute().Fill().
		Radius(effR).Clip().Background(bg).DragWindow().Cursor(ui.CursorMove)
	if card.WindowDoubleClicked() {
		p.toggleCollapse()
	}
	card.HandleInput(func(ev ui.InputEvent) bool {
		switch ev.Kind {
		case ui.InputPointerDown:
			return ev.Button == 1
		case ui.InputPointerUp:
			if ev.Button == 1 && !ev.Canceled {
				p.popupContextMenu()
				return true
			}
		}
		return false
	})
	card.Draw(func(pt *ui.Painter, r ui.Rect) {
		glasswork.Paint(pt, r, effR, glasswork.Pill(kind))
		rimCol := inks.Hairline
		if hovered {
			rimCol = inks.Accent.Alpha(0.85)
		}
		pt.Stroke(r, rimCol, effR, 1.3)

		// Leading mini visual identifier
		leadR := ui.Rect{X: 8, Y: (r.H - 20) * 0.5, W: 20, H: 20}
		switch p.kind {
		case pinKindColor:
			pt.Fill(leadR, p.swatchColor, 6)
			pt.Stroke(leadR, canvas.PillBorderColor(p.swatchColor), 6, 1)
		case pinKindImage:
			if p.bmp != nil {
				pt.Clip(leadR, 5, func() {
					pt.Image(p.bmp, leadR, ui.Cover)
				})
				pt.Stroke(leadR, inks.Hairline, 5, 1)
			}
		default:
			pt.Fill(leadR, inks.AccentFill, 6)
			sp := ui.Span{Text: "T", Size: 11, Weight: 700, Color: inks.Accent}
			tw, th := pt.MeasureText(0, sp)
			pt.RichText(leadR.X+(leadR.W-tw)*0.5, leadR.Y+(leadR.H-th)*0.5, 0, sp)
		}

		title := ui.Span{Text: p.collapsedTitle(), Size: 12, Weight: 600, Color: inks.Primary}
		_, th := pt.MeasureText(0, title)
		pt.RichText(36, (r.H-th)*0.5, 0, title)
	})

	// Sibling micro expand & close controls
	actions := ui.Row(c.Key("pin-collapsed-actions")).
		Absolute().Top(6).Right(6).Gap(3).AlignItems(ui.Center)
	actions.Clicked()
	glasswork.WithTooltipGroup(c, actions, "pin-collapsed-actions", func() {
		if glassMiniBtn(c, inks, icons.ChevronDown, "展开贴图 (H)", false, false) {
			p.toggleCollapse()
		}
		if glassMiniBtn(c, inks, icons.Close, "关闭 (Esc)", false, true) {
			p.closeWindow()
		}
	})
}

func (p *PinWindow) renderColorPinView(c *ui.Context, hovered bool) {
	col := p.swatchColor
	hexStr := FormatPickedColor(col.R, col.G, col.B, ColorFormatHEX)
	rgbStr := FormatPickedColor(col.R, col.G, col.B, ColorFormatRGB)
	hslStr := FormatPickedColor(col.R, col.G, col.B, ColorFormatHSL)
	crWhite := canvas.ContrastRatio(col, ui.Hex("#FFFFFF"))
	crDark := canvas.ContrastRatio(col, ui.Hex("#0F172A"))
	onSwatch := canvas.ContrastInk(col)

	dark := p.app == nil || p.app.IsDarkMode()
	bg := ui.Hex("#1A1B20")
	fg := ui.Hex("#F4F5F7")
	subFg := ui.RGBA(235, 238, 245, 0.62)
	rowHover := ui.RGBA(255, 255, 255, 0.08)
	if !dark {
		bg = ui.Hex("#F9F9FB")
		fg = ui.Hex("#16181D")
		subFg = ui.RGBA(22, 24, 29, 0.56)
		rowHover = ui.RGBA(15, 23, 42, 0.06)
	}

	// Pure DragWindow base layer
	effR := p.effectiveCornerRadius()
	card := ui.Box(c.Key("pin-color-drag")).Absolute().Fill().Radius(effR).Clip().Background(bg).DragWindow().Cursor(ui.CursorMove)
	if card.WindowDoubleClicked() {
		p.copyTextValue(hexStr)
	}
	card.HandleInput(func(ev ui.InputEvent) bool {
		switch ev.Kind {
		case ui.InputPointerDown:
			return ev.Button == 1
		case ui.InputPointerUp:
			if ev.Button == 1 && !ev.Canceled {
				p.popupContextMenu()
				return true
			}
		case ui.InputScroll:
			if ev.Mods&ui.Alt != 0 || hasPrimaryMod(ev.Mods) {
				p.applyOpacityWheel(ev)
				return true
			}
		}
		return false
	})
	card.Draw(func(pt *ui.Painter, r ui.Rect) {
		swatchR := ui.Rect{X: 0, Y: 0, W: r.W, H: 66}
		pt.Fill(swatchR, col, 0)
		// Crisp WCAG contrast readouts anchored inside swatch bottom
		wcagTxt := fmt.Sprintf("白字 %.1f:1  ·  黑字 %.1f:1", crWhite, crDark)
		ws := ui.Span{Text: wcagTxt, Size: 10.5, Weight: 600, Color: onSwatch.Alpha(0.86)}
		_, wh := pt.MeasureText(0, ws)
		pt.RichText(12, swatchR.H-wh-8, 0, ws)

		rimCol := ui.RGBA(0, 0, 0, 0.24)
		if hovered {
			rimCol = glasswork.KindDark.Inks().Accent.Alpha(0.90)
		}
		pt.Stroke(r, rimCol, effR, 1.5)
		p.drawHUDIfActive(pt, r)
		p.scheduleResizeEndIfNeeded(pt)
	})

	// Sibling interactive color format rows
	rows := ui.Column(c.Key("pin-color-rows")).
		Absolute().Top(72).Left(8).Right(8).Gap(2)
	rows.Children(func() {
		for _, item := range []struct {
			k, tag, val string
		}{
			{"hex", "HEX", hexStr},
			{"rgb", "RGB", rgbStr},
			{"hsl", "HSL", hslStr},
		} {
			row := ui.Row(c.Key("pin-col-"+item.k)).
				Height(28).Padding(0, 8, 0, 8).Radius(7).AlignItems(ui.Center).
				Role(ui.RoleButton).Label("复制 " + item.val).
				Cursor(ui.CursorPointer).Tooltip("点击复制 " + item.val)
			if row.Hovered() {
				row.Background(rowHover)
			}
			row.Children(func() {
				ui.Text(c, item.tag).FontSize(10.5).FontWeight(700).TextColor(subFg).Width(32).SingleLine()
				ui.Text(c, item.val).FontSize(12).FontWeight(600).TextColor(fg).SingleLine().Grow(1)
			})
			if row.Clicked() {
				p.copyTextValue(item.val)
			}
		}
	})

	if hovered && !p.isActivelyResizing() {
		p.renderSimplePinHoverBar(c, func() { p.copyTextValue(hexStr) })
	}
}

func (p *PinWindow) renderTextPinView(c *ui.Context, hovered bool) {
	dark := p.app == nil || p.app.IsDarkMode()
	bg := ui.Hex("#181A20")
	fg := ui.Hex("#F3F4F6")
	if !dark {
		bg = ui.Hex("#FAF9F6")
		fg = ui.Hex("#18181B")
	}
	fs := p.noteFontSize
	if fs < 10 {
		fs = 13.5
	}

	// Pure DragWindow surface for dragging + scrolling text + right-click menu
	effR := p.effectiveCornerRadius()
	card := ui.Box(c.Key("pin-text-drag")).Absolute().Fill().Radius(effR).Clip().Background(bg).DragWindow().Cursor(ui.CursorMove)
	if card.WindowDoubleClicked() {
		p.copyTextValue(p.noteText)
	}
	card.HandleInput(func(ev ui.InputEvent) bool {
		switch ev.Kind {
		case ui.InputPointerDown:
			return ev.Button == 1
		case ui.InputPointerUp:
			if ev.Button == 1 && !ev.Canceled {
				p.popupContextMenu()
				return true
			}
		case ui.InputScroll:
			if ev.Mods&ui.Alt != 0 {
				p.applyOpacityWheel(ev)
				return true
			}
			if hasPrimaryMod(ev.Mods) {
				if step := stepScrollWheel(&p.fontWheelAccum, ev, 28); step != 0 {
					if step < 0 {
						p.noteFontSize = min(float32(28), fs+1.5)
					} else {
						p.noteFontSize = max(float32(10), fs-1.5)
					}
					p.flashHUD(fmt.Sprintf("字号 %.0f px", p.noteFontSize))
				}
				return true
			}
			p.scrollY = max(float32(0), p.scrollY+ev.DY)
			return true
		}
		return false
	})
	card.Draw(func(pt *ui.Painter, r ui.Rect) {
		pad := float32(14)
		innerW := max(float32(40), r.W-pad*2)
		sp := ui.Span{Text: p.noteText, Size: fs, Weight: 500, Color: fg}
		_, th := pt.MeasureText(innerW, sp)
		maxScroll := max(float32(0), th-(r.H-pad*2))
		sy := clamp32(p.scrollY, 0, maxScroll)
		p.scrollY = sy

		pt.Clip(ui.Rect{X: 2, Y: 2, W: r.W - 4, H: r.H - 4}, max(0, effR-1), func() {
			pt.RichText(pad, pad-sy, innerW, sp)
			if maxScroll > 4 && r.H > 40 {
				ratio := clamp32((r.H-pad*2)/max(1, th), 0.1, 1.0)
				thumbH := max(20, (r.H-16)*ratio)
				thumbY := 8 + (r.H-16-thumbH)*(sy/maxScroll)
				pt.Fill(ui.Rect{X: r.W - 7, Y: thumbY, W: 3.5, H: thumbH}, fg.Alpha(0.35), 2)
			}
		})

		rimCol := ui.RGBA(0, 0, 0, 0.24)
		if hovered {
			rimCol = glasswork.KindDark.Inks().Accent.Alpha(0.90)
		}
		pt.Stroke(r, rimCol, effR, 1.5)
		p.drawHUDIfActive(pt, r)
		p.scheduleResizeEndIfNeeded(pt)
	})

	if hovered && !p.isActivelyResizing() {
		p.renderSimplePinHoverBar(c, func() { p.copyTextValue(p.noteText) })
	}
}

func (p *PinWindow) renderSimplePinHoverBar(c *ui.Context, onCopy func()) {
	bar := ui.Row(c.Key("pin-simple-bar")).
		Absolute().Top(8).Right(8).
		Padding(4, 6, 4, 6).Gap(3).
		Radius(15).
		Material(glasswork.Dark()).
		AlignItems(ui.Center).
		Transition(glasswork.ToolbarAppearTransition(-5))
	bar.Clicked()
	glasswork.WithTooltipGroup(c, bar, "pin-simple-bar", func() {
		inks := glasswork.KindDark.Inks()
		if glassMiniBtn(c, inks, icons.Copy, primaryShortcutTip("复制", "C"), false, false) && onCopy != nil {
			onCopy()
		}
		if glassMiniBtn(c, inks, icons.Collapse, "收起为标题条 (H)", false, false) {
			p.toggleCollapse()
		}
		if glassMiniBtn(c, inks, icons.Close, "关闭 (Esc)", false, true) {
			p.closeWindow()
		}
	})
}

func (p *PinWindow) copyTextValue(txt string) {
	if txt == "" {
		return
	}
	p.app.writeClipboardText(txt)
	p.flashHUD("已复制到剪贴板")
}

func (p *PinWindow) drawHUDIfActive(pt *ui.Painter, r ui.Rect) {
	if p.hudText != "" && time.Now().Before(p.hudUntil) {
		span := ui.Span{Text: p.hudText, Size: 12, Weight: 600, Color: ui.Hex("#FFFFFF")}
		tw, th := pt.MeasureText(0, span)
		swatchExtra := float32(0)
		if p.hudHasSwatch {
			swatchExtra = 18
		}
		pillW := tw + 24 + swatchExtra
		pillH := th + 12
		pill := ui.Rect{
			X: r.X + (r.W-pillW)/2,
			Y: r.Y + r.H - th - 18,
			W: pillW,
			H: pillH,
		}
		glasswork.Paint(pt, pill, pill.H/2, glasswork.Pill(glasswork.KindDark))
		textX := pill.X + 12
		if p.hudHasSwatch {
			const swDim float32 = 11
			swR := ui.Rect{X: pill.X + 11, Y: pill.Y + (pillH-swDim)*0.5, W: swDim, H: swDim}
			pt.Fill(swR, p.hudSwatch, 3.5)
			pt.Stroke(swR, ui.RGBA(255, 255, 255, 0.28), 3.5, 1)
			textX += swatchExtra
		}
		pt.RichText(textX, pill.Y+6, 0, span)
		pt.After(200 * time.Millisecond)
	}
}
