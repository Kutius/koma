package app

import (
	"fmt"
	"image"
	"math"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"koma/internal/canvas"
	"koma/internal/glasswork"
	"koma/internal/icons"
)

// PinWindow represents a frameless, always-on-top floating screenshot card pinned on the desktop.
// It retains only compressed PNG bytes on the CPU and releases decoded CPU pixels after the GPU
// uploads its texture, cutting per-pin RAM from 15-35 MB to ~200-500 KB.
type PinWindow struct {
	app            *App
	win            *mygo.Window
	pngBytes       []byte
	bmp            *ui.Bitmap
	drawnFrames    int
	pixelsReleased bool
	baseW          float64
	baseH          float64
	imgAspect      float64
	tallScroll     bool
	scrollY        float32
	scale          float64
	opacity        float64
	clickThrough   bool
	hidden         bool
	viewW          float32
	viewH          float32
	hudText         string
	hudUntil        time.Time
	onContextMenu   func()
	rootHandle      ui.Handle
	pendingEscClose bool
}

// OpenPin spawns a frameless, always-on-top floating screenshot card at (x, y) in DIPs.
func (a *App) OpenPin(img *image.RGBA, x, y int, scaleFactor float64) {
	a.OpenPinWithPNG(img, nil, x, y, scaleFactor)
}

// OpenPinWithPNG spawns a floating pin window reusing pre-encoded PNG bytes when available.
func (a *App) OpenPinWithPNG(img *image.RGBA, pngBytes []byte, x, y int, scaleFactor float64) {
	if img == nil {
		return
	}
	if len(pngBytes) == 0 {
		var err error
		pngBytes, err = canvas.EncodePNG(img)
		if err != nil {
			return
		}
	}
	iw, ih := img.Bounds().Dx(), img.Bounds().Dy()
	imgAspect := float64(ih) / math.Max(1, float64(iw))
	hasPos := !(x == 0 && y == 0 && scaleFactor <= 0)
	targetDisp := displayForPoint(x, y, hasPos)
	place := computePinPlacement(iw, ih, x, y, hasPos, scaleFactor, targetDisp)

	bmp, err := ui.DecodeBitmap(pngBytes)
	if err != nil || bmp == nil {
		bmp = ui.NewBitmap(img)
	}

	pw := &PinWindow{
		app:        a,
		pngBytes:   pngBytes,
		bmp:        bmp,
		baseW:      place.baseW,
		baseH:      place.baseH,
		imgAspect:  imgAspect,
		tallScroll: place.tallScroll,
		scale:      1.0,
		opacity:    1.0,
	}

	w := mygo.NewWindow(mygo.WindowOptions{
		Title:        "Koma 贴图",
		X:            place.x,
		Y:            place.y,
		Width:        place.winW,
		Height:       place.winH,
		Frameless:    true,
		AlwaysOnTop:  true,
		SkipTaskbar:  true,
		CornerRadius: 12,
		Content:      ui.View(pw.view),
	})
	pw.win = w

	a.mu.Lock()
	a.pins = append(a.pins, pw)
	a.mu.Unlock()
	a.refreshTrayMenu()

	w.OnBlur(func() {
		if pw.pendingEscClose {
			pw.pendingEscClose = false
			if pw.win != nil {
				pw.win.Close()
			}
		}
	})

	w.OnClosed(func() {
		a.mu.Lock()
		for i, p := range a.pins {
			if p == pw {
				a.pins = append(a.pins[:i], a.pins[i+1:]...)
				break
			}
		}
		a.mu.Unlock()
		a.refreshTrayMenu()
		pw.pngBytes = nil
		pw.bmp = nil
		pw.win = nil
		reclaimMemoryAsync()
		a.scheduleTrayTrim()
	})
}

func (p *PinWindow) saveImage() {
	if len(p.pngBytes) == 0 {
		return
	}
	img := decodeImageRGBA(p.pngBytes)
	if img == nil {
		return
	}
	pngCopy := append([]byte(nil), p.pngBytes...)
	win := p.win
	go p.app.SaveImagePreferred(img, pngCopy, win)
}

func (p *PinWindow) setClickThrough(on bool) {
	p.clickThrough = on
	if p.win != nil {
		p.win.SetIgnoreMouseEvents(on)
		if on && p.opacity > 0.92 {
			p.opacity = 0.78
			p.win.SetOpacity(p.opacity)
		}
	}
	p.app.refreshTrayMenu()
	if on {
		p.app.NotifyToast("贴图已开启鼠标穿透（可在托盘菜单中恢复）")
	} else {
		p.flashHUD("已恢复贴图交互")
	}
}

func (p *PinWindow) recenterToScale() {
	if p.win == nil {
		return
	}
	b := p.win.Bounds()
	nw := max(80, int(math.Round(p.baseW*p.scale)))
	nh := max(54, int(math.Round(p.baseH*p.scale)))
	cx, cy := b.X+b.Width/2, b.Y+b.Height/2
	p.win.SetBounds(mygo.Rectangle{X: cx - nw/2, Y: cy - nh/2, Width: nw, Height: nh})
}

func (p *PinWindow) withDecodedImage(fn func(*image.RGBA)) {
	if img := decodeImageRGBA(p.pngBytes); img != nil {
		fn(img)
	}
}

func (p *PinWindow) transformImage(fn func(*image.RGBA) *image.RGBA, hudLabel string) {
	src := decodeImageRGBA(p.pngBytes)
	if src == nil {
		return
	}
	dst := fn(src)
	if dst == nil {
		return
	}
	encoded, err := canvas.EncodePNG(dst)
	if err != nil {
		return
	}
	bmp, err := ui.DecodeBitmap(encoded)
	if err != nil || bmp == nil {
		bmp = ui.NewBitmap(dst)
	}
	p.pngBytes = encoded
	p.bmp = bmp
	p.drawnFrames = 0
	p.pixelsReleased = false

	iw, ih := dst.Bounds().Dx(), dst.Bounds().Dy()
	newAspect := float64(ih) / math.Max(1, float64(iw))
	if math.Abs(newAspect-p.imgAspect) > 0.01 {
		p.baseW, p.baseH = p.baseH, p.baseW
		p.imgAspect = newAspect
		p.recenterToScale()
	}
	p.scrollY = 0
	p.flashHUD(hudLabel)
}

func (p *PinWindow) resetTransform() {
	p.scale = 1.0
	p.opacity = 1.0
	p.scrollY = 0
	if p.win != nil {
		p.win.SetOpacity(1.0)
		b := p.win.Bounds()
		p.win.SetBounds(mygo.Rectangle{X: b.X, Y: b.Y, Width: int(math.Round(p.baseW)), Height: int(math.Round(p.baseH))})
	}
	p.flashHUD("重置 100%")
}

func (p *PinWindow) popupContextMenu() {
	if p.onContextMenu != nil {
		p.onContextMenu()
		return
	}
	if p.win == nil {
		return
	}
	clickThroughLabel := "开启鼠标穿透"
	if p.clickThrough {
		clickThroughLabel = "关闭鼠标穿透"
	}
	menu := mygo.NewMenu([]*mygo.MenuItem{
		trayItem("复制图片", "Ctrl+C", p.copyImage),
		trayItem("保存图片", "Ctrl+S", p.saveImage),
		trayItem("提取文字 (OCR)", "", func() { p.withDecodedImage(p.app.RecognizeTextFromImage) }),
		trayItem("在工作台编辑", "", func() { p.withDecodedImage(func(img *image.RGBA) { p.app.OpenImageInEditor(img, "贴图编辑") }) }),
		mygo.Separator(),
		trayItem("向右旋转 90°", "", func() { p.transformImage(rotateRGBA90CW, "已旋转 90°") }),
		trayItem("水平翻转", "", func() { p.transformImage(flipRGBAHorizontal, "已水平翻转") }),
		trayItem(clickThroughLabel, "", func() { p.setClickThrough(!p.clickThrough) }),
		trayItem("重置 100%", "0", p.resetTransform),
		mygo.Separator(),
		trayItem("隐藏全部贴图", "", func() { p.app.SetAllPinsVisible(false) }),
		trayItem("关闭当前贴图", "Esc", func() {
			if p.win != nil {
				p.win.Close()
			}
		}),
		trayItem("关闭全部贴图", "", p.app.CloseAllPins),
	})
	menu.Popup(p.win)
}

// RotateRGBA90CW rotates an RGBA image 90 degrees clockwise.
func rotateRGBA90CW(src *image.RGBA) *image.RGBA {
	if src == nil {
		return nil
	}
	sw, sh := src.Bounds().Dx(), src.Bounds().Dy()
	dst := image.NewRGBA(image.Rect(0, 0, sh, sw))
	for y := 0; y < sh; y++ {
		sRow := y * src.Stride
		dstX := sh - 1 - y
		for x := 0; x < sw; x++ {
			so := sRow + x*4
			do := x*dst.Stride + dstX*4
			copy(dst.Pix[do:do+4], src.Pix[so:so+4])
		}
	}
	return dst
}

// flipRGBAHorizontal mirrors an RGBA image horizontally.
func flipRGBAHorizontal(src *image.RGBA) *image.RGBA {
	if src == nil {
		return nil
	}
	sw, sh := src.Bounds().Dx(), src.Bounds().Dy()
	dst := image.NewRGBA(image.Rect(0, 0, sw, sh))
	for y := 0; y < sh; y++ {
		sRow := y * src.Stride
		dRow := y * dst.Stride
		for x := 0; x < sw; x++ {
			so := sRow + x*4
			do := dRow + (sw-1-x)*4
			copy(dst.Pix[do:do+4], src.Pix[so:so+4])
		}
	}
	return dst
}

// HasPins reports whether any floating pin windows are currently open.
func (a *App) HasPins() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return len(a.pins) > 0
}

// HasClickThroughPins reports whether any open pin is currently ignoring mouse input.
func (a *App) HasClickThroughPins() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	for _, p := range a.pins {
		if p.clickThrough {
			return true
		}
	}
	return false
}

// AllPinsHidden reports whether all open pins are currently hidden.
func (a *App) AllPinsHidden() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	if len(a.pins) == 0 {
		return false
	}
	for _, p := range a.pins {
		if !p.hidden {
			return false
		}
	}
	return true
}

func (a *App) snapshotPins() []*PinWindow {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]*PinWindow(nil), a.pins...)
}

// SetAllPinsVisible shows or hides every open pin window without destroying it.
func (a *App) SetAllPinsVisible(visible bool) {
	for _, p := range a.snapshotPins() {
		p.hidden = !visible
		if p.win != nil {
			if visible {
				p.win.ShowInactive()
			} else {
				p.win.Hide()
			}
		}
	}
	a.refreshTrayMenu()
}

// RestoreAllPinsClickThrough re-enables mouse interaction on every click-through pin.
func (a *App) RestoreAllPinsClickThrough() {
	for _, p := range a.snapshotPins() {
		if p.clickThrough {
			p.clickThrough = false
			if p.win != nil {
				p.win.SetIgnoreMouseEvents(false)
			}
		}
	}
	a.refreshTrayMenu()
	a.NotifyToast("已恢复全部贴图交互")
}

// CloseAllPins closes all open desktop pin windows.
func (a *App) CloseAllPins() {
	for _, p := range a.snapshotPins() {
		if p.win != nil {
			p.win.Close()
		}
	}
}

func (p *PinWindow) flashHUD(text string) {
	p.hudText = text
	p.hudUntil = time.Now().Add(1300 * time.Millisecond)
	if p.win != nil {
		p.win.Update(func() {})
	}
}

func (p *PinWindow) applyZoom(factor float64) {
	next := math.Max(0.25, math.Min(4.0, p.scale*factor))
	if math.Abs(next-p.scale) < 0.005 {
		return
	}
	p.scale = next
	p.recenterToScale()
	p.flashHUD(fmt.Sprintf("%d%%", int(math.Round(p.scale*100))))
}

func (p *PinWindow) applyOpacityDelta(delta float64) {
	p.opacity = math.Max(0.2, math.Min(1.0, p.opacity+delta))
	if p.win != nil {
		p.win.SetOpacity(p.opacity)
	}
	p.flashHUD(fmt.Sprintf("不透明度 %d%%", int(math.Round(p.opacity*100))))
}

func (p *PinWindow) copyImage() {
	if len(p.pngBytes) > 0 {
		_ = mygo.Clipboard.WriteImage(p.pngBytes)
		p.flashHUD("已复制到剪贴板")
	}
}

func (p *PinWindow) view(c *ui.Context) {
	c.SetTheme(ui.DarkTheme())

	if !p.pendingEscClose {
		if c.Shortcut(0, ui.KeyEscape) {
			if !p.rootHandle.FocusWithin(c) {
				if p.win != nil {
					p.win.Close()
				}
				return
			}
			p.pendingEscClose = true
		}
		if c.Shortcut(ui.Ctrl, ui.KeyC) {
			p.copyImage()
		}
		if c.Shortcut(ui.Ctrl, ui.KeyS) {
			p.saveImage()
		}
		if c.Shortcut(0, ui.Key0) || c.Shortcut(ui.Ctrl, ui.Key0) {
			p.resetTransform()
		}
	}

	outer := ui.Box(c.Key("pin-root")).Fill().Focusable().Bind(&p.rootHandle)
	outer.ObserveInput(func(ev ui.InputEvent) {
		if ev.Kind == ui.InputKeyUp && ev.Key == ui.KeyEscape && p.pendingEscClose {
			p.pendingEscClose = false
			if p.win != nil {
				p.win.Close()
			}
		}
	})
	if !p.rootHandle.FocusWithin(c) {
		p.rootHandle.Focus(c)
	}
	hovered := outer.Hovered()
	p.viewW, p.viewH = c.Size()

	outer.Children(func() {
		// IMPORTANT: Never call RightClicked() or Clicked() on this DragWindow element!
		// In MyGo, RightClicked() sets flagClickable, which disables DragWindow's native
		// window drag (ui/input.go requires flags&(interactive&^flagDragWindow) == 0).
		// Right-click is handled inside HandleInput so left-drag moves the pin smoothly.
		card := ui.Box(c.Key("pin-drag-card")).Absolute().Fill().Background(ui.Hex("#1C1C1E")).DragWindow().Cursor(ui.CursorMove)

		if card.WindowDoubleClicked() {
			p.copyImage()
		}

		card.HandleInput(func(ev ui.InputEvent) bool {
			switch ev.Kind {
			case ui.InputPointerDown:
				if ev.Button == 1 {
					return true
				}
				return false
			case ui.InputPointerUp:
				if ev.Button == 1 {
					if !ev.Canceled {
						p.popupContextMenu()
					}
					return true
				}
				return false
			case ui.InputScroll:
				if ev.Mods&ui.Alt != 0 {
					if ev.DY < 0 {
						p.applyOpacityDelta(0.08)
					} else if ev.DY > 0 {
						p.applyOpacityDelta(-0.08)
					}
				} else if p.tallScroll && ev.Mods&ui.Ctrl == 0 {
					contentH := p.viewW * float32(p.imgAspect)
					maxScroll := max(float32(0), contentH-p.viewH)
					p.scrollY = clamp32(p.scrollY+ev.DY, 0, maxScroll)
				} else if ev.Mods&ui.Ctrl != 0 && !p.tallScroll {
					if ev.DY < 0 {
						p.applyOpacityDelta(0.08)
					} else if ev.DY > 0 {
						p.applyOpacityDelta(-0.08)
					}
				} else {
					if ev.DY < 0 {
						p.applyZoom(1.1)
					} else if ev.DY > 0 {
						p.applyZoom(1.0 / 1.1)
					}
				}
				return true
			case ui.InputZoom:
				if ev.Scale > 0 {
					p.applyZoom(float64(ev.Scale))
				}
				return true
			}
			return false
		})

		card.Draw(func(pt *ui.Painter, r ui.Rect) {
			if p.bmp != nil {
				if p.tallScroll {
					contentH := r.W * float32(p.imgAspect)
					maxScroll := max(float32(0), contentH-r.H)
					sy := clamp32(p.scrollY, 0, maxScroll)
					pt.Clip(r, 11, func() {
						pt.Image(p.bmp, ui.Rect{X: r.X, Y: r.Y - sy, W: r.W, H: contentH}, ui.FillBox)
						if maxScroll > 4 && r.H > 40 {
							ratio := clamp32(r.H/contentH, 0.08, 1.0)
							thumbH := max(24, r.H*ratio)
							thumbY := r.Y + 6 + (r.H-thumbH-12)*(sy/maxScroll)
							thumbR := ui.Rect{X: r.X + r.W - 8, Y: thumbY, W: 4.5, H: thumbH}
							pt.Fill(ui.Rect{X: thumbR.X - 1, Y: thumbR.Y - 1, W: thumbR.W + 2, H: thumbR.H + 2}, ui.RGBA(0, 0, 0, 0.34), 3.2)
							pt.Fill(thumbR, ui.RGBA(255, 255, 255, 0.86), 2.25)
						}
					})
				} else {
					pt.Image(p.bmp, r, ui.FillBox)
				}
				if pt.Accelerated() && !p.pixelsReleased {
					if p.drawnFrames >= 1 {
						p.bmp.ReleasePixels()
						p.pixelsReleased = true
					} else {
						p.drawnFrames++
					}
				}
			}
			rimCol := ui.RGBA(0, 0, 0, 0.28)
			if hovered {
				rimCol = glasswork.KindDark.Inks().Accent.Alpha(0.92)
			}
			pt.Stroke(r, rimCol, 11, 1.5)
			pt.Stroke(ui.Rect{X: r.X + 1, Y: r.Y + 1, W: r.W - 2, H: r.H - 2}, ui.RGBA(255, 255, 255, 0.26), 10, 1)

			if p.hudText != "" && time.Now().Before(p.hudUntil) {
				span := ui.Span{Text: p.hudText, Size: 12, Weight: 600, Color: ui.Hex("#FFFFFF")}
				tw, th := pt.MeasureText(0, span)
				pill := ui.Rect{
					X: r.X + (r.W-(tw+24))/2,
					Y: r.Y + r.H - th - 22,
					W: tw + 24,
					H: th + 12,
				}
				glasswork.Paint(pt, pill, pill.H/2, glasswork.Pill(glasswork.KindDark))
				pt.RichText(pill.X+12, pill.Y+6, 0, span)
				pt.After(200 * time.Millisecond)
			}
		})

		// Sibling floating Glasswork action pill (isolated from DragWindow card!)
		if hovered {
			bar := ui.Row(c.Key("pin-action-bar")).
				Absolute().Top(10).Right(10).
				Padding(4, 6, 4, 6).Gap(3).
				Radius(16).
				Material(glasswork.Dark()).
				AlignItems(ui.Center).
				Transition(glasswork.ToolbarAppearTransition(-6))
			bar.Clicked()
			bar.Children(func() {
				if pinIconBtn(c, icons.Copy, "复制 (Ctrl+C)", false) {
					p.copyImage()
				}
				if pinIconBtn(c, icons.Save, "保存 (Ctrl+S)", false) {
					p.saveImage()
				}
				if pinIconBtn(c, icons.OCR, "提取文字 (OCR)", false) {
					p.withDecodedImage(p.app.RecognizeTextFromImage)
				}
				if pinIconBtn(c, icons.Pen, "在工作台编辑", false) {
					p.withDecodedImage(func(img *image.RGBA) { p.app.OpenImageInEditor(img, "贴图编辑") })
				}
				if pinIconBtn(c, icons.Close, "关闭 (Esc / 右键菜单)", true) {
					if p.win != nil {
						p.win.Close()
					}
				}
			})
		}
	})
}

func pinIconBtn(c *ui.Context, ic icons.IconPair, tip string, danger bool) bool {
	inks := glasswork.KindDark.Inks()
	btn := ui.Box(c).Size(24, 24).Center().Radius(12).
		Role(ui.RoleButton).Label(tip).
		Cursor(ui.CursorPointer).Tooltip(tip)
	hov := btn.Hovered()
	col := inks.Primary
	if hov {
		if danger {
			btn.Background(inks.DangerFill)
			col = inks.Danger
		} else {
			btn.Background(inks.AccentFill)
			col = inks.Accent
		}
	}
	btn.Transition(ui.ElementTransition{Colors: true, Animation: &glasswork.AnimColorFade})
	glasswork.ApplyLiquidButton(btn, glasswork.CompactButtonOpts())
	glyph := ic.For(hov || btn.Pressed())
	btn.Children(func() {
		ui.Icon(c, glyph).Size(15, 15).TextColor(col).ContentTransition(glasswork.ContentIcon)
	})
	return btn.Clicked()
}
