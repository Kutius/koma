package app

import (
	"context"
	"fmt"
	"image"
	"math"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"koma/internal/canvas"
	"koma/internal/glasswork"
	"koma/internal/icons"
	"koma/internal/ocr"
	"koma/internal/qr"
	"koma/internal/winapi"
)

// PinWindow represents a frameless, always-on-top floating screenshot, text, or color card
// pinned on the desktop. Image pins retain only compressed PNG bytes on the CPU and release
// decoded CPU pixels after the GPU uploads its texture (and whenever in-place Live Text exits).
type PinWindow struct {
	app            *App
	win            *mygo.Window
	kind           pinKind
	pngBytes       []byte
	bmp            *ui.Bitmap
	imgW           int
	imgH           int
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
	collapsed      bool
	savedBounds    mygo.Rectangle
	viewW          float32
	viewH          float32
	mouseX         float32
	mouseY         float32
	mouseInside    bool
	colorFmt       int
	hudText        string
	hudUntil       time.Time
	onContextMenu  func()
	rootHandle     ui.Handle
	pendingEscClose bool

	// In-place Live Text OCR state (image pins only; ocrImg is lazily decoded & released on exit)
	liveOCR liveTextState
	ocrImg  *image.RGBA

	// Silent background QR detection state (image pins only)
	qrMu     sync.Mutex
	qrGen    uint64
	qrFound  bool
	qrResult qr.Result

	// Text / Color pin payload
	noteText     string
	noteFontSize float32
	swatchColor  ui.Color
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
		kind:       pinKindImage,
		pngBytes:   pngBytes,
		bmp:        bmp,
		imgW:       iw,
		imgH:       ih,
		baseW:      place.baseW,
		baseH:      place.baseH,
		imgAspect:  imgAspect,
		tallScroll: place.tallScroll,
		scale:      1.0,
		opacity:    1.0,
	}
	a.registerPinWindow(pw, "Koma 贴图", place.x, place.y, place.winW, place.winH)
	pw.startQRScanAsync()
}

func (p *PinWindow) releaseResources() {
	p.qrMu.Lock()
	p.qrGen++
	p.qrFound = false
	p.qrResult = qr.Result{}
	p.qrMu.Unlock()

	p.liveOCR.Reset()
	p.ocrImg = nil
	p.pngBytes = nil
	p.bmp = nil
	p.win = nil
}

func (p *PinWindow) startQRScanAsync() {
	if p.kind != pinKindImage || len(p.pngBytes) == 0 || (p.app != nil && p.app.skipPinNativeWindowForTest) {
		return
	}
	raw := append([]byte(nil), p.pngBytes...)
	p.qrMu.Lock()
	p.qrGen++
	gen := p.qrGen
	p.qrFound = false
	p.qrResult = qr.Result{}
	p.qrMu.Unlock()

	go func() {
		decoded := decodeImageRGBA(raw)
		if decoded == nil {
			return
		}
		res, ok := qr.DecodeContext(context.Background(), decoded)
		p.qrMu.Lock()
		if p.qrGen == gen {
			p.qrFound = ok && res.Text != ""
			if p.qrFound {
				p.qrResult = res
			}
		}
		w := p.win
		p.qrMu.Unlock()
		if ok && w != nil {
			w.Update(func() {})
		}
	}()
}

func (p *PinWindow) qrSnapshot() (qr.Result, bool) {
	p.qrMu.Lock()
	defer p.qrMu.Unlock()
	return p.qrResult, p.qrFound
}

func (p *PinWindow) activateQR() {
	res, ok := p.qrSnapshot()
	if !ok || res.Text == "" {
		return
	}
	if res.IsURL() {
		if err := mygo.Shell.OpenExternal(res.URL); err == nil {
			p.flashHUD("已打开二维码链接")
			return
		}
	}
	p.copyTextValue(res.Text)
	p.flashHUD("已复制二维码内容")
}

func computeExpandedPinBounds(cur, saved, workArea mygo.Rectangle) mygo.Rectangle {
	w, h := saved.Width, saved.Height
	if w <= 0 {
		w = cur.Width
	}
	if h <= 0 {
		h = cur.Height
	}
	x, y := cur.X, cur.Y
	if workArea.Width > 0 && workArea.Height > 0 {
		maxX := workArea.X + max(0, workArea.Width-w)
		maxY := workArea.Y + max(0, workArea.Height-h)
		x = winapi.ClampInt(x, workArea.X, maxX)
		y = winapi.ClampInt(y, workArea.Y, maxY)
	}
	return mygo.Rectangle{X: x, Y: y, Width: w, Height: h}
}

func (p *PinWindow) toggleCollapse() {
	if p.collapsed {
		p.collapsed = false
		if p.win != nil && p.savedBounds.Width > 0 && p.savedBounds.Height > 0 {
			cur := p.win.Bounds()
			wa := displayWorkArea(displayForPoint(cur.X+cur.Width/2, cur.Y+cur.Height/2, true))
			p.win.SetBounds(computeExpandedPinBounds(cur, p.savedBounds, wa))
		}
		return
	}
	p.exitLiveOCR()
	p.collapsed = true
	if p.win != nil {
		b := p.win.Bounds()
		p.savedBounds = b
		cw := winapi.ClampInt(b.Width, 180, 260)
		p.win.SetBounds(mygo.Rectangle{X: b.X, Y: b.Y, Width: cw, Height: 36})
	}
}

func (p *PinWindow) toggleLiveOCR() {
	if p.kind != pinKindImage || len(p.pngBytes) == 0 {
		return
	}
	if p.collapsed {
		p.toggleCollapse()
	}
	if p.liveOCR.Active {
		p.exitLiveOCR()
		return
	}
	eng := ocr.EngineSystem
	if p.app != nil {
		eng = p.app.OCREngine()
	}
	p.startLiveOCR(eng, false)
}

func (p *PinWindow) startLiveOCR(eng ocr.Engine, force bool) {
	if p.kind != pinKindImage || len(p.pngBytes) == 0 {
		return
	}
	if p.ocrImg == nil {
		p.ocrImg = decodeImageRGBA(p.pngBytes)
	}
	if p.ocrImg == nil {
		return
	}
	p.imgW, p.imgH = p.ocrImg.Bounds().Dx(), p.ocrImg.Bounds().Dy()
	w := p.win
	p.liveOCR.StartAsync(p.app, p.ocrImg, p.ocrImg.Bounds(), eng, force, func() {
		if w != nil {
			w.Update(func() {})
		}
	})
}

func (p *PinWindow) exitLiveOCR() {
	if !p.liveOCR.Active && p.ocrImg == nil {
		return
	}
	p.liveOCR.Exit()
	if p.ocrImg != nil {
		p.ocrImg = nil
		reclaimMemoryAsync()
	}
}

func (p *PinWindow) copyLiveOCRText() {
	txt, _ := p.liveOCR.TextForCopy()
	if strings.TrimSpace(txt) == "" {
		return
	}
	p.copyTextValue(txt)
	p.flashHUD(fmt.Sprintf("已复制 %d 字", len([]rune(txt))))
}

func (p *PinWindow) openLiveOCRTextWindow() {
	if p.app == nil {
		return
	}
	if txt := p.liveOCR.AllText(); strings.TrimSpace(txt) != "" {
		var imgCopy *image.RGBA
		if p.ocrImg != nil {
			imgCopy = canvas.CloneRGBA(p.ocrImg)
		} else {
			imgCopy = decodeImageRGBA(p.pngBytes)
		}
		p.app.OpenOCRTextWindow(imgCopy, txt, p.liveOCR.LineCount(), p.liveOCR.Engine)
		return
	}
	p.withDecodedImage(p.app.RecognizeTextFromImage)
}

func (p *PinWindow) dipToImgPx(dx, dy float32) (float32, float32) {
	if p.viewW <= 0 || p.viewH <= 0 || p.imgW <= 0 || p.imgH <= 0 {
		return 0, 0
	}
	if p.tallScroll {
		contentH := p.viewW * float32(p.imgAspect)
		scaleX := float32(p.imgW) / p.viewW
		scaleY := float32(p.imgH) / max(1, contentH)
		return clamp32(dx*scaleX, 0, float32(p.imgW)), clamp32((dy+p.scrollY)*scaleY, 0, float32(p.imgH))
	}
	return clamp32(dx*float32(p.imgW)/p.viewW, 0, float32(p.imgW)), clamp32(dy*float32(p.imgH)/p.viewH, 0, float32(p.imgH))
}

func (p *PinWindow) imgToDipTransform(r ui.Rect) (ox, oy, scaleX, scaleY float32) {
	iw := float32(max(1, p.imgW))
	ih := float32(max(1, p.imgH))
	if p.tallScroll {
		contentH := r.W * float32(p.imgAspect)
		maxScroll := max(float32(0), contentH-r.H)
		sy := clamp32(p.scrollY, 0, maxScroll)
		return r.X, r.Y - sy, r.W / iw, contentH / ih
	}
	return r.X, r.Y, r.W / iw, r.H / ih
}

func (p *PinWindow) pickColorAtHover() bool {
	if p.kind != pinKindImage || !p.mouseInside || len(p.pngBytes) == 0 {
		return false
	}
	img := p.ocrImg
	if img == nil {
		img = decodeImageRGBA(p.pngBytes)
	}
	if img == nil {
		return false
	}
	p.imgW, p.imgH = img.Bounds().Dx(), img.Bounds().Dy()
	ix, iy := p.dipToImgPx(p.mouseX, p.mouseY)
	r, g, b, ok := winapi.ColorAt(img, int(math.Floor(float64(ix))), int(math.Floor(float64(iy))))
	if !ok {
		return false
	}
	colStr := FormatPickedColor(r, g, b, p.colorFmt)
	if p.app != nil {
		p.app.writeClipboardText(colStr)
	} else {
		mygo.Clipboard.WriteText(colStr)
	}
	p.flashHUD("已复制色号 " + colStr)
	return true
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
	p.exitLiveOCR()
	p.liveOCR.Reset()
	p.pngBytes = encoded
	p.bmp = bmp
	p.drawnFrames = 0
	p.pixelsReleased = false

	iw, ih := dst.Bounds().Dx(), dst.Bounds().Dy()
	p.imgW, p.imgH = iw, ih
	newAspect := float64(ih) / math.Max(1, float64(iw))
	if math.Abs(newAspect-p.imgAspect) > 0.01 {
		p.baseW, p.baseH = p.baseH, p.baseW
		p.imgAspect = newAspect
		p.recenterToScale()
	}
	p.scrollY = 0
	p.startQRScanAsync()
	p.flashHUD(hudLabel)
}

func (p *PinWindow) resetTransform() {
	if p.collapsed {
		p.toggleCollapse()
	}
	p.scale = 1.0
	p.opacity = 1.0
	p.scrollY = 0
	if p.kind == pinKindText {
		p.noteFontSize = 13.5
	}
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
	collapseLabel := "折叠为胶囊"
	if p.collapsed {
		collapseLabel = "展开贴图"
	}

	var items []*mygo.MenuItem
	switch p.kind {
	case pinKindColor:
		hexStr := FormatPickedColor(p.swatchColor.R, p.swatchColor.G, p.swatchColor.B, ColorFormatHEX)
		items = append(items,
			trayItem("复制 HEX ("+hexStr+")", "Ctrl+C", func() { p.copyTextValue(hexStr) }),
			trayItem(collapseLabel, "H", p.toggleCollapse),
			trayItem(clickThroughLabel, "", func() { p.setClickThrough(!p.clickThrough) }),
		)
	case pinKindText:
		items = append(items,
			trayItem("复制全部文本", "Ctrl+C", func() { p.copyTextValue(p.noteText) }),
			trayItem(collapseLabel, "H", p.toggleCollapse),
			trayItem(clickThroughLabel, "", func() { p.setClickThrough(!p.clickThrough) }),
			trayItem("重置字号与透明度", "0", p.resetTransform),
		)
	default:
		if qrRes, ok := p.qrSnapshot(); ok {
			if qrRes.IsURL() {
				items = append(items, trayItem("打开二维码链接", "", p.activateQR))
			}
			items = append(items, trayItem("复制二维码内容", "", func() { p.copyTextValue(qrRes.Text) }))
			items = append(items, mygo.Separator())
		}
		ocrLabel := "原位提取文字 (Live Text)"
		if p.liveOCR.Active {
			ocrLabel = "退出原位选字"
		}
		items = append(items,
			trayItem("复制图片", "Ctrl+C", p.copyImage),
			trayItem("保存图片", "Ctrl+S", p.saveImage),
			trayItem(ocrLabel, p.app.LocalShortcut(LocalActionOCR), p.toggleLiveOCR),
			trayItem("复制当前像素色号", "C", func() { p.pickColorAtHover() }),
			trayItem("在工作台编辑", "", func() { p.withDecodedImage(func(img *image.RGBA) { p.app.OpenImageInEditor(img, "贴图编辑") }) }),
			mygo.Separator(),
			trayItem("向右旋转 90°", "", func() { p.transformImage(rotateRGBA90CW, "已旋转 90°") }),
			trayItem("水平翻转", "", func() { p.transformImage(flipRGBAHorizontal, "已水平翻转") }),
			trayItem(collapseLabel, "H", p.toggleCollapse),
			trayItem(clickThroughLabel, "", func() { p.setClickThrough(!p.clickThrough) }),
			trayItem("重置 100%", "0", p.resetTransform),
		)
	}
	items = append(items,
		mygo.Separator(),
		trayItem("隐藏全部贴图", "", func() { p.app.SetAllPinsVisible(false) }),
		trayItem("关闭当前贴图", "Esc", func() {
			if p.win != nil {
				p.win.Close()
			}
		}),
		trayItem("关闭全部贴图", "", p.app.CloseAllPins),
	)
	menu := mygo.NewMenu(items)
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

// ApplyLiveOCRResultForTest injects synthetic Live Text OCR results onto a PinWindow in headless tests.
func (p *PinWindow) ApplyLiveOCRResultForTest(res winapi.OCRResult) {
	if p.ocrImg == nil && len(p.pngBytes) > 0 {
		p.ocrImg = decodeImageRGBA(p.pngBytes)
	}
	if p.ocrImg == nil {
		return
	}
	p.imgW, p.imgH = p.ocrImg.Bounds().Dx(), p.ocrImg.Bounds().Dy()
	eng := ocr.EngineSystem
	if p.app != nil {
		eng = p.app.OCREngine()
	}
	b := p.ocrImg.Bounds()
	p.liveOCR.CacheResult(res, eng, b)
	p.liveOCR.SetResult(res, eng, image.Point{}, p.ocrImg, b)
}

func (p *PinWindow) view(c *ui.Context) {
	c.SetTheme(ui.DarkTheme())
	if p.kind == pinKindImage && p.liveOCR.Active && p.ocrImg != nil {
		p.liveOCR.Drain(p.ocrImg, nil)
	}

	if !p.pendingEscClose {
		if c.Shortcut(0, ui.KeyEscape) {
			if p.liveOCR.Active {
				p.exitLiveOCR()
				return
			}
			if !p.rootHandle.FocusWithin(c) {
				if p.win != nil {
					p.win.Close()
				}
				return
			}
			p.pendingEscClose = true
		}
		if p.kind == pinKindImage && !p.collapsed && p.app != nil && p.app.MatchLocalShortcut(c, LocalActionOCR) {
			p.toggleLiveOCR()
		}
		if p.liveOCR.Active && !p.liveOCR.Loading {
			if c.Shortcut(ui.Ctrl, ui.KeyA) {
				p.liveOCR.SelectAll()
			}
			if (c.Shortcut(ui.Ctrl, ui.KeyC) || c.Shortcut(0, ui.KeyEnter)) && p.liveOCR.HasText() {
				p.copyLiveOCRText()
			}
		} else {
			if c.Shortcut(ui.Ctrl, ui.KeyC) {
				switch p.kind {
				case pinKindColor:
					p.copyTextValue(FormatPickedColor(p.swatchColor.R, p.swatchColor.G, p.swatchColor.B, ColorFormatHEX))
				case pinKindText:
					p.copyTextValue(p.noteText)
				default:
					p.copyImage()
				}
			}
			if p.kind == pinKindImage && c.Shortcut(ui.Ctrl, ui.KeyS) {
				p.saveImage()
			}
			if c.Shortcut(0, ui.Key0) || c.Shortcut(ui.Ctrl, ui.Key0) {
				p.resetTransform()
			}
			if c.Shortcut(0, ui.KeyH) {
				p.toggleCollapse()
			}
			if p.kind == pinKindImage && !p.collapsed && c.Shortcut(0, ui.KeyC) {
				p.pickColorAtHover()
			}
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
		if p.kind == pinKindImage && !p.liveOCR.Active && !p.collapsed && ev.Kind == ui.InputKeyDown && !ev.Repeat && (ev.Code == ui.CodeShiftLeft || ev.Code == ui.CodeShiftRight) {
			p.colorFmt = (p.colorFmt + 1) % 3
			fmtNames := [3]string{"HEX", "RGB", "HSL"}
			p.flashHUD("取色格式: " + fmtNames[p.colorFmt])
		}
	})
	if !p.rootHandle.FocusWithin(c) {
		p.rootHandle.Focus(c)
	}
	hovered := outer.Hovered()
	p.viewW, p.viewH = c.Size()

	outer.Children(func() {
		if p.collapsed {
			p.renderCollapsedPinView(c, hovered)
			return
		}
		switch p.kind {
		case pinKindColor:
			p.renderColorPinView(c, hovered)
			return
		case pinKindText:
			p.renderTextPinView(c, hovered)
			return
		}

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
			case ui.InputPointerMove:
				p.mouseX, p.mouseY = ev.X, ev.Y
				p.mouseInside = true
				return false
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
			if hovered || p.liveOCR.Active {
				rimCol = glasswork.KindDark.Inks().Accent.Alpha(0.92)
			}
			pt.Stroke(r, rimCol, 11, 1.5)
			pt.Stroke(ui.Rect{X: r.X + 1, Y: r.Y + 1, W: r.W - 2, H: r.H - 2}, ui.RGBA(255, 255, 255, 0.26), 10, 1)
			p.drawHUDIfActive(pt, r)
		})

		// Conditionally mounted SIBLING Live Text layer (never mixes with DragWindow!)
		if p.liveOCR.Active {
			ocrCur := ui.CursorDefault
			if p.liveOCR.Dragging || p.liveOCR.HoverValid {
				ocrCur = ui.CursorText
			}
			ocrLayer := ui.Box(c.Key("pin-live-ocr")).Absolute().Fill().Cursor(ocrCur)
			ocrLayer.HandleInput(func(ev ui.InputEvent) bool {
				switch ev.Kind {
				case ui.InputPointerDown:
					if ev.Button == 1 {
						p.exitLiveOCR()
						return true
					}
					if ev.Button != 0 {
						return false
					}
					ix, iy := p.dipToImgPx(ev.X, ev.Y)
					p.liveOCR.PointerDown(ix, iy, ev.Clicks, ev.Mods)
					return true
				case ui.InputPointerMove:
					ix, iy := p.dipToImgPx(ev.X, ev.Y)
					if p.liveOCR.Dragging {
						p.liveOCR.PointerMove(ix, iy)
					} else {
						p.liveOCR.UpdateHover(ix, iy)
					}
					return true
				case ui.InputPointerUp:
					if ev.Button == 0 && p.liveOCR.Dragging {
						ix, iy := p.dipToImgPx(ev.X, ev.Y)
						p.liveOCR.PointerUp(ix, iy, ev.Mods, ev.Canceled)
						return true
					}
					return false
				case ui.InputScroll:
					if p.tallScroll {
						contentH := p.viewW * float32(p.imgAspect)
						maxScroll := max(float32(0), contentH-p.viewH)
						p.scrollY = clamp32(p.scrollY+ev.DY, 0, maxScroll)
						return true
					}
				}
				return false
			})
			ocrLayer.Draw(func(pt *ui.Painter, r ui.Rect) {
				ox, oy, sx, sy := p.imgToDipTransform(r)
				pt.Clip(r, 11, func() {
					p.liveOCR.Draw(pt, r, ox, oy, sx, sy, c.Preferences().ReduceMotion)
				})
				p.drawHUDIfActive(pt, r)
			})

			// Floating quick-copy pill when user selects text in Pin Live Text mode
			if !p.liveOCR.Loading && p.liveOCR.HasSelection() && !p.liveOCR.Dragging {
				if selPx, ok := p.liveOCR.SelectionBoundsPx(); ok {
					ox, oy, sx, sy := p.imgToDipTransform(ui.Rect{W: p.viewW, H: p.viewH})
					selDip := ui.Rect{
						X: ox + float32(selPx.Min.X)*sx,
						Y: oy + float32(selPx.Min.Y)*sy,
						W: float32(selPx.Dx()) * sx,
						H: float32(selPx.Dy()) * sy,
					}
					renderLiveOCRQuickCopyPill(
						c,
						"pin-ocr-copy-pill",
						selDip,
						p.viewW, p.viewH,
						[]ui.Rect{{X: p.viewW - 180, Y: 0, W: 180, H: 46}},
						glasswork.Dark(), glasswork.KindDark.Inks(),
						p.liveOCR.SelectedText(),
						p.copyLiveOCRText,
						p.liveOCR.ClearSelection,
						liveOCRQuickPillActions{
							OnOpenURL: func(u string) {
								if err := mygo.Shell.OpenExternal(u); err != nil {
									p.copyTextValue(u)
									p.flashHUD("打开失败，已复制链接")
								} else {
									p.flashHUD("已打开链接")
								}
							},
						},
					)
				}
			}

			// Compact bottom Live Text status & copy pill
			ui.Row(c.Key("pin-ocr-bar-wrap")).
				Absolute().Bottom(10).Left(0).Right(0).Justify(ui.Center).PassThrough().
				Children(func() {
					bar := ui.Row(c.Key("pin-ocr-bar")).
						Height(32).Padding(0, 8, 0, 10).Gap(6).Radius(16).
						Material(glasswork.Dark()).AlignItems(ui.Center).
						Transition(glasswork.ToolbarAppearTransition(5))
					bar.Clicked()
					bar.Children(func() {
						inks := glasswork.KindDark.Inks()
						if p.liveOCR.Loading {
							ui.Text(c, "正在识别文字…").FontSize(11).FontWeight(600).TextColor(inks.Secondary).SingleLine()
						} else if p.liveOCR.HasText() {
							if p.liveOCR.HasSelection() {
								ui.Textf(c, "已选 %d 字", p.liveOCR.SelectedRuneCount()).
									FontSize(11).FontWeight(700).TextColor(inks.Accent).SingleLine().Shrink(0).
									ContentTransition(glasswork.ContentNumeric)
							} else if glassCTABtn(c, "pin-ocr-copy-btn", "复制全部", "复制全部", "复制全部 (Ctrl+C)", icons.Copy.Idle, 22, 12, 11, 8, 7, 4, 0, inks, true) {
								p.copyLiveOCRText()
							}
							if pinIconBtn(c, icons.EditStudio, "在文本窗口编辑", false) {
								p.openLiveOCRTextWindow()
							}
						} else if p.liveOCR.ErrMsg != "" {
							ui.Text(c, p.liveOCR.ErrMsg).FontSize(11).TextColor(inks.Secondary).SingleLine()
						}
						if pinIconBtn(c, icons.Close, "退出选字 (Esc)", false) {
							p.exitLiveOCR()
						}
					})
				})
		}

		// Sibling floating Glasswork action pill (isolated from DragWindow card!)
		if hovered || p.liveOCR.Active {
			qrRes, hasQR := p.qrSnapshot()
			bar := ui.Row(c.Key("pin-action-bar")).
				Absolute().Top(10).Right(10).
				Padding(4, 6, 4, 6).Gap(3).
				Radius(16).
				Material(glasswork.Dark()).
				AlignItems(ui.Center).
				Transition(glasswork.ToolbarAppearTransition(-6))
			bar.Clicked()
			bar.Children(func() {
				if hasQR {
					tip := "复制二维码内容"
					if qrRes.IsURL() {
						tip = "打开二维码链接"
					}
					if pinIconBtn(c, icons.QRCode, tip, false) {
						p.activateQR()
					}
				}
				if pinIconBtn(c, icons.Copy, "复制 (Ctrl+C)", false) {
					p.copyImage()
				}
				if pinIconBtn(c, icons.Save, "保存 (Ctrl+S)", false) {
					p.saveImage()
				}
				if pinIconBtnActive(c, icons.OCR, "原位提取文字 (Live Text)", p.liveOCR.Active, false) {
					p.toggleLiveOCR()
				}
				if pinIconBtn(c, icons.Pen, "在工作台编辑", false) {
					p.withDecodedImage(func(img *image.RGBA) { p.app.OpenImageInEditor(img, "贴图编辑") })
				}
				if pinIconBtn(c, icons.Collapse, "折叠为胶囊 (H)", false) {
					p.toggleCollapse()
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
	return pinIconBtnActive(c, ic, tip, false, danger)
}

func pinIconBtnActive(c *ui.Context, ic icons.IconPair, tip string, active, danger bool) bool {
	inks := glasswork.KindDark.Inks()
	btn := ui.Box(c).Size(24, 24).Center().Radius(12).
		Role(ui.RoleButton).Label(tip).
		Cursor(ui.CursorPointer).Tooltip(tip)
	hov := btn.Hovered()
	col := inks.Primary
	if active {
		btn.Background(inks.AccentFill).Border(1, inks.AccentBorder)
		col = inks.Accent
	} else if hov {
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
	glyph := ic.For(active || hov || btn.Pressed())
	btn.Children(func() {
		ui.Icon(c, glyph).Size(15, 15).TextColor(col).ContentTransition(glasswork.ContentIcon)
	})
	return btn.Clicked()
}
