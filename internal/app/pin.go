package app

import (
	"context"
	"fmt"
	"image"
	"math"
	"sync"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"koma/internal/canvas"
	"koma/internal/glasswork"
	"koma/internal/icons"
	"koma/internal/qr"
	"koma/internal/winapi"
)

// PinWindow represents a frameless, always-on-top floating screenshot, text, or color card
// pinned on the desktop. Image pins retain only compressed PNG bytes on the CPU and release
// decoded CPU pixels after the GPU uploads its texture (and whenever in-place Live Text exits).
type PinWindow struct {
	app             *App
	win             *mygo.Window
	kind            pinKind
	pngBytes        []byte
	bmp             *ui.Bitmap
	imgW            int
	imgH            int
	displayScale    float64
	drawnFrames     int
	pixelsReleased  bool
	baseW           float64
	baseH           float64
	imgAspect       float64
	tallScroll      bool
	scrollY         float32
	scale           float64
	opacity         float64
	style           PinStyle
	hasAlpha        bool
	autoCutout      bool
	lockAspect      bool
	clickThrough    bool
	hidden          bool
	collapsed       bool
	savedBounds     mygo.Rectangle
	lastWinW        int
	lastWinH        int
	resizingUntil   time.Time
	viewW           float32
	viewH           float32
	mouseX          float32
	mouseY          float32
	mouseInside     bool
	colorFmt        int
	hudText         string
	hudUntil        time.Time
	hudSwatch       ui.Color
	hudHasSwatch    bool
	onContextMenu   func()
	rootHandle          ui.Handle
	pendingEscClose     bool
	nativeTitle         string
	nativeShadowApplied bool

	// In-place Live Text OCR state (image pins only; ocrImg is lazily decoded & released on exit)
	liveOCR liveTextState
	ocrImg  *image.RGBA

	// Silent background QR detection state (image pins only)
	qrMu     sync.Mutex
	qrGen    uint64
	qrFound  bool
	qrResult qr.Result

	// Text / Color / Bilingual Translate pin payload
	noteText       string
	noteFontSize   float32
	fontWheelAccum float32
	swatchColor    ui.Color
	txTranslated   string
	txSource       string
	txDirLabel     string
	txShowImage    bool
	txShowSource   bool
	txStreaming    bool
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
		pngBytes, err = canvas.EncodePNGWithScale(img, scaleFactor)
		if err != nil {
			return
		}
	}
	iw, ih := img.Bounds().Dx(), img.Bounds().Dy()
	imgAspect := float64(ih) / math.Max(1, float64(iw))
	hasPos := !(x == 0 && y == 0 && scaleFactor <= 0)
	placeScale := scaleFactor
	if placeScale <= 0 {
		if inferred := canvas.ReadPNGScale(pngBytes); inferred > 1.05 {
			placeScale = inferred
		}
	}
	targetDisp := displayForPoint(x, y, hasPos)
	place := computePinPlacement(iw, ih, x, y, hasPos, placeScale, targetDisp)

	bmp, err := ui.DecodeBitmap(pngBytes)
	if err != nil || bmp == nil {
		bmp = ui.NewBitmap(img)
	}

	style := a.PinStyle()
	hasAlpha, cutout := analyzeImageAlpha(img)
	if cutout {
		// Transparent die-cut stickers, icons, and pre-shadowed window captures float
		// cleanly without wrapping a second rectangular card frame or shadow around empty air.
		style = PinStyleSeamless
	}

	pw := &PinWindow{
		app:          a,
		kind:         pinKindImage,
		pngBytes:     pngBytes,
		bmp:          bmp,
		imgW:         iw,
		imgH:         ih,
		displayScale: place.scale,
		baseW:        place.baseW,
		baseH:        place.baseH,
		imgAspect:    imgAspect,
		tallScroll:   place.tallScroll,
		scale:        1.0,
		opacity:      1.0,
		style:        style,
		hasAlpha:     hasAlpha,
		autoCutout:   cutout,
		lockAspect:   a.PinLockAspectRatio(),
	}
	a.registerPinWindow(pw, "Koma 贴图", place.x, place.y, place.winW, place.winH)
	pw.startQRScanAsync()
}

// analyzeImageAlpha checks in O(1) whether all four outer corners are transparent
// alongside visible interior pixels (die-cut stickers, icons, or pre-shadowed captures),
// and samples a sparse grid to detect any translucent pixels.
func analyzeImageAlpha(img *image.RGBA) (hasAlpha, transparentCutout bool) {
	if img == nil {
		return false, false
	}
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	if w <= 0 || h <= 0 {
		return false, false
	}
	alphaAt := func(x, y int) uint8 {
		return img.Pix[(y-b.Min.Y)*img.Stride+(x-b.Min.X)*4+3]
	}
	cornersClear := alphaAt(b.Min.X, b.Min.Y) < 16 &&
		alphaAt(b.Max.X-1, b.Min.Y) < 16 &&
		alphaAt(b.Min.X, b.Max.Y-1) < 16 &&
		alphaAt(b.Max.X-1, b.Max.Y-1) < 16

	stepX := max(1, w/24)
	stepY := max(1, h/24)
	hasOpaqueInterior := false
	for y := b.Min.Y; y < b.Max.Y; y += stepY {
		row := (y - b.Min.Y) * img.Stride
		for x := b.Min.X; x < b.Max.X; x += stepX {
			a := img.Pix[row+(x-b.Min.X)*4+3]
			if a < 255 {
				hasAlpha = true
			}
			if a >= 32 {
				hasOpaqueInterior = true
			}
			if !cornersClear && hasAlpha {
				return true, false
			}
			if cornersClear && hasOpaqueInterior {
				return true, true
			}
		}
	}
	return hasAlpha, cornersClear && hasOpaqueInterior
}

func (p *PinWindow) window() *mygo.Window {
	p.qrMu.Lock()
	w := p.win
	p.qrMu.Unlock()
	return w
}

func (p *PinWindow) setWindow(w *mygo.Window) {
	p.qrMu.Lock()
	p.win = w
	p.qrMu.Unlock()
}

func (p *PinWindow) closeWindow() {
	if w := p.window(); w != nil {
		w.Close()
	}
}

func (p *PinWindow) isClickThrough() bool {
	if p.app == nil {
		return p.clickThrough
	}
	p.app.mu.Lock()
	v := p.clickThrough
	p.app.mu.Unlock()
	return v
}

func (p *PinWindow) isLockAspect() bool {
	if p.app == nil {
		return p.lockAspect
	}
	p.app.mu.Lock()
	v := p.lockAspect
	p.app.mu.Unlock()
	return v
}

func (p *PinWindow) pinStyle() PinStyle {
	if p.app == nil {
		return normalizePinStyle(string(p.style))
	}
	p.app.mu.Lock()
	st := normalizePinStyle(string(p.style))
	p.app.mu.Unlock()
	return st
}

// effectiveStyle returns the active visual frame style of the pin window.
// Collapsed pills and text/color cards always render as rounded shadowed cards.
func (p *PinWindow) effectiveStyle() PinStyle {
	if p.collapsed || p.kind != pinKindImage {
		return PinStyleCard
	}
	return p.pinStyle()
}

func (p *PinWindow) effectiveHasShadow() bool {
	return p.effectiveStyle() != PinStyleSeamless
}

// effectiveNativeShadow reports whether the native window chrome should cast an
// OS drop shadow. On Windows 10, rounded cards disable DWM's square shadow/frame
// so transparent rounded corners stay artifact-free.
func (p *PinWindow) effectiveNativeShadow() bool {
	if !p.effectiveHasShadow() {
		return false
	}
	if p.effectiveStyle() == PinStyleCard && !winapi.SupportsRoundedWindowShadow() {
		return false
	}
	return true
}

// effectiveCornerRadius returns the concentric corner radius in DIPs:
// 0 for rectangular styles, 8 on Windows (matching Windows 11 DWM DWMWCP_ROUND),
// and 11 on macOS (matching AppKit continuous corner curve).
func (p *PinWindow) effectiveCornerRadius() float32 {
	if p.effectiveStyle() != PinStyleCard {
		return 0
	}
	if isMacOS {
		return 11
	}
	return 8
}

func (p *PinWindow) isHidden() bool {
	if p.app == nil {
		return p.hidden
	}
	p.app.mu.Lock()
	v := p.hidden
	p.app.mu.Unlock()
	return v
}

func (p *PinWindow) getNativeShadowApplied() bool {
	p.qrMu.Lock()
	v := p.nativeShadowApplied
	p.qrMu.Unlock()
	return v
}

func (p *PinWindow) setNativeShadowApplied(v bool) {
	p.qrMu.Lock()
	p.nativeShadowApplied = v
	p.qrMu.Unlock()
}

// needsPinWindowChromeRebuild reports whether toggling native OS shadow state on
// an existing pin window requires recreating its HWND before Show(). On Windows 10,
// DWM cannot round corners and toggling DWMNCRP_DISABLED -> DWMNCRP_USEWINDOWSTYLE
// on a live HWND leaves the non-client frame offset by the 7px resize inset until moved.
func needsPinWindowChromeRebuild(supportsRoundedShadow, prevNativeShadow, nextNativeShadow bool) bool {
	return !supportsRoundedShadow && prevNativeShadow != nextNativeShadow
}

func (p *PinWindow) applyNativeWindowChrome(w *mygo.Window) {
	if w == nil {
		return
	}
	st := p.effectiveStyle()
	rounded := st == PinStyleCard
	shadow := st != PinStyleSeamless
	nativeShadow := p.effectiveNativeShadow()
	p.setNativeShadowApplied(nativeShadow)
	w.SetHasShadow(nativeShadow)
	if mygo.App.IsReady() {
		mygo.RunOnMain(func() {
			if h := w.NativeHandle(); h != 0 {
				winapi.ConfigurePinWindow(h, rounded, shadow)
			}
		})
	}
}

func (p *PinWindow) syncNativeWindowChrome() {
	w := p.window()
	if w == nil {
		return
	}
	if needsPinWindowChromeRebuild(winapi.SupportsRoundedWindowShadow(), p.getNativeShadowApplied(), p.effectiveNativeShadow()) {
		if mygo.App.IsReady() {
			go mygo.RunOnMain(p.recreateNativeWindowIfNeeded)
		} else {
			p.recreateNativeWindowIfNeeded()
		}
		return
	}
	p.applyNativeWindowChrome(w)
}

func (p *PinWindow) setStyle(style PinStyle, announce bool) {
	if p.kind != pinKindImage {
		return
	}
	style = normalizePinStyle(string(style))
	if p.app != nil {
		p.app.mu.Lock()
		p.style = style
		p.autoCutout = false
		p.app.mu.Unlock()
	} else {
		p.style = style
		p.autoCutout = false
	}
	p.syncNativeWindowChrome()
	if announce {
		p.flashHUD("样式：" + pinStyleLabel(style))
		return
	}
	if w := p.window(); w != nil {
		w.Update(func() {})
	}
}

func (p *PinWindow) cycleStyle() {
	if p.kind != pinKindImage {
		return
	}
	p.setStyle(nextPinStyle(p.pinStyle()), true)
}

func (p *PinWindow) contentBounds() mygo.Rectangle {
	if w := p.window(); w != nil {
		return w.ContentBounds()
	}
	return mygo.Rectangle{}
}

func (p *PinWindow) setContentBounds(r mygo.Rectangle) {
	p.lastWinW, p.lastWinH = r.Width, r.Height
	if w := p.window(); w != nil {
		w.SetContentBounds(r)
	}
}

// imageAspectRatio returns width/height for normal image pins, or 0 for pins
// whose content reflows or scrolls independently of window proportions.
func (p *PinWindow) imageAspectRatio() float64 {
	if p.kind != pinKindImage || p.tallScroll {
		return 0
	}
	if p.imgW > 0 && p.imgH > 0 {
		return float64(p.imgW) / float64(p.imgH)
	}
	if p.baseW > 0 && p.baseH > 0 {
		return p.baseW / p.baseH
	}
	return 0
}

// effectiveAspectRatio returns the interactive resize aspect ratio (width/height)
// currently enforced on the native window, or 0 for unconstrained resizing.
func (p *PinWindow) effectiveAspectRatio() float64 {
	if p.collapsed || !p.isLockAspect() {
		return 0
	}
	return p.imageAspectRatio()
}

// minWindowSize computes safe minimum interactive resize bounds that prevent
// Windows' default track width from breaking aspect ratio at small sizes while
// never forcing extreme-aspect strips to jump larger than their natural size.
func (p *PinWindow) minWindowSize() (int, int) {
	if p.collapsed {
		return 0, 0
	}
	if p.kind != pinKindImage || p.tallScroll {
		return 80, 54
	}
	minW, minH := 80, 54
	if p.baseW > 0 {
		minW = min(minW, max(16, int(math.Floor(p.baseW))))
	}
	if p.baseH > 0 {
		minH = min(minH, max(16, int(math.Floor(p.baseH))))
	}
	if ratio := p.effectiveAspectRatio(); ratio > 0 {
		natW := max(minW, int(math.Round(p.baseW)))
		natH := max(minH, int(math.Round(p.baseH)))
		if float64(minH)*ratio > float64(natW) {
			minH = max(16, int(math.Floor(float64(minW)/ratio)))
		}
		if float64(minW)/ratio > float64(natH) {
			minW = max(16, int(math.Floor(float64(minH)*ratio)))
		}
	}
	return minW, minH
}

func (p *PinWindow) syncWindowConstraints() {
	w := p.window()
	if w == nil {
		return
	}
	minW, minH := p.minWindowSize()
	if minW > 0 || minH > 0 {
		// MyGo's SetMinimumSize constrains outer window MinTrackSize; add any invisible
		// non-client resize frame thickness so content minimum matches (minW, minH).
		ob, cb := w.Bounds(), w.ContentBounds()
		if cb.Width > 0 && cb.Height > 0 {
			minW += max(0, ob.Width-cb.Width)
			minH += max(0, ob.Height-cb.Height)
		}
	}
	w.SetMinimumSize(minW, minH)
	w.SetAspectRatio(p.effectiveAspectRatio())
}

func computeAspectLockedBounds(cur mygo.Rectangle, ratio float64, minW, minH int, workArea mygo.Rectangle) (mygo.Rectangle, bool) {
	if cur.Width <= 0 || cur.Height <= 0 || ratio <= 0 || math.IsNaN(ratio) || math.IsInf(ratio, 0) {
		return cur, false
	}
	w := max(minW, cur.Width)
	h := int(math.Round(float64(w) / ratio))
	if minH > 0 && h < minH {
		h = minH
		w = max(minW, int(math.Round(float64(h)*ratio)))
	}
	if w <= 0 || h <= 0 {
		return cur, false
	}
	dw := w - cur.Width
	if dw < 0 {
		dw = -dw
	}
	dh := h - cur.Height
	if dh < 0 {
		dh = -dh
	}
	if dw <= 2 && dh <= 2 {
		return cur, false
	}
	x, y := cur.X, cur.Y
	if workArea.Width > 0 && workArea.Height > 0 {
		maxX := workArea.X + max(0, workArea.Width-w)
		maxY := workArea.Y + max(0, workArea.Height-h)
		x = winapi.ClampInt(x, workArea.X, maxX)
		y = winapi.ClampInt(y, workArea.Y, maxY)
	}
	return mygo.Rectangle{X: x, Y: y, Width: w, Height: h}, true
}

func (p *PinWindow) setLockAspect(on bool) {
	if p.kind != pinKindImage || p.tallScroll {
		return
	}
	if p.app != nil {
		p.app.mu.Lock()
		p.lockAspect = on
		p.app.mu.Unlock()
	} else {
		p.lockAspect = on
	}
	p.syncWindowConstraints()
	if on {
		p.setHUD("已锁定纵横比")
		snapped := false
		if w := p.window(); w != nil && !p.collapsed {
			if ratio := p.imageAspectRatio(); ratio > 0 {
				cur := p.contentBounds()
				minW, minH := p.minWindowSize()
				wa := displayWorkArea(displayForPoint(cur.X+cur.Width/2, cur.Y+cur.Height/2, true))
				if next, changed := computeAspectLockedBounds(cur, ratio, minW, minH, wa); changed {
					p.setContentBounds(next)
					p.syncScaleFromSize(next.Width, next.Height)
					snapped = true
				}
			}
		}
		if !snapped {
			if w := p.window(); w != nil {
				w.Update(func() {})
			}
		}
		return
	}
	p.flashHUD("已解锁自由缩放")
}

func (p *PinWindow) syncScaleFromSize(w, h int) {
	if p.collapsed || p.kind != pinKindImage || p.baseW <= 0 || w <= 0 || h <= 0 {
		return
	}
	if math.Abs(float64(w)-p.baseW*p.scale) <= 1.5 {
		return
	}
	next := float64(w) / p.baseW
	if next > 0 && !math.IsNaN(next) && !math.IsInf(next, 0) {
		p.scale = next
	}
}

func (p *PinWindow) markResizing() {
	p.resizingUntil = time.Now().Add(220 * time.Millisecond)
}

func (p *PinWindow) isActivelyResizing() bool {
	return !p.resizingUntil.IsZero() && time.Now().Before(p.resizingUntil)
}

func (p *PinWindow) scheduleResizeEndIfNeeded(pt *ui.Painter) {
	if p.resizingUntil.IsZero() {
		return
	}
	if rem := time.Until(p.resizingUntil); rem > 0 {
		pt.After(rem + 16*time.Millisecond)
	} else {
		p.resizingUntil = time.Time{}
	}
}

func (p *PinWindow) handleWindowResize() {
	w := p.window()
	if w == nil || p.collapsed {
		return
	}
	b := w.ContentBounds()
	if b.Width <= 0 || b.Height <= 0 {
		return
	}
	if b.Width == p.lastWinW && b.Height == p.lastWinH {
		return
	}
	p.lastWinW, p.lastWinH = b.Width, b.Height
	p.syncScaleFromSize(b.Width, b.Height)
	p.markResizing()
}

func (p *PinWindow) releaseResources() {
	p.qrMu.Lock()
	p.qrGen++
	p.qrFound = false
	p.qrResult = qr.Result{}
	p.win = nil
	p.qrMu.Unlock()

	p.liveOCR.Reset()
	p.ocrImg = nil
	p.pngBytes = nil
	p.bmp = nil
	p.txTranslated = ""
	p.txSource = ""
	p.txDirLabel = ""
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
		if p.window() != nil && p.savedBounds.Width > 0 && p.savedBounds.Height > 0 {
			cur := p.contentBounds()
			wa := displayWorkArea(displayForPoint(cur.X+cur.Width/2, cur.Y+cur.Height/2, true))
			next := computeExpandedPinBounds(cur, p.savedBounds, wa)
			p.setContentBounds(next)
		}
		p.syncWindowConstraints()
		p.syncNativeWindowChrome()
		return
	}
	if p.kind == pinKindImage {
		p.exitLiveOCR()
	}
	p.collapsed = true
	p.syncWindowConstraints()
	if p.window() != nil {
		b := p.contentBounds()
		p.savedBounds = b
		cw := winapi.ClampInt(b.Width, 180, 260)
		p.setContentBounds(mygo.Rectangle{X: b.X, Y: b.Y, Width: cw, Height: 36})
	}
	p.syncNativeWindowChrome()
}

func (p *PinWindow) liveOCRHost() liveOCRHost {
	return liveOCRHost{
		App:   p.app,
		State: &p.liveOCR,
		PrepareImage: func() (*image.RGBA, image.Rectangle) {
			if (p.kind != pinKindImage && p.kind != pinKindTranslate) || len(p.pngBytes) == 0 {
				return nil, image.Rectangle{}
			}
			if p.ocrImg == nil {
				p.ocrImg = decodeImageRGBA(p.pngBytes)
			}
			if p.ocrImg == nil {
				return nil, image.Rectangle{}
			}
			p.imgW, p.imgH = p.ocrImg.Bounds().Dx(), p.ocrImg.Bounds().Dy()
			return p.ocrImg, p.ocrImg.Bounds()
		},
		Invalidate: func() {
			if w := p.window(); w != nil {
				w.Update(func() {})
			}
		},
		OnAfterExit: func() {
			if p.ocrImg != nil {
				p.ocrImg = nil
				reclaimMemoryAsync()
			}
		},
		Notify:        p.flashHUD,
		CopyNotice:    "已复制 %d 字",
		OpenURLErrMsg: "打开失败，已复制链接",
		ExportWindowImage: func(hasText bool) *image.RGBA {
			if p.app == nil {
				return nil
			}
			if hasText && p.ocrImg != nil {
				return canvas.CloneRGBA(p.ocrImg)
			}
			return decodeImageRGBA(p.pngBytes)
		},
	}
}

func (p *PinWindow) toggleLiveOCR() {
	if p.kind != pinKindImage || len(p.pngBytes) == 0 {
		return
	}
	if p.collapsed {
		p.toggleCollapse()
	}
	p.liveOCRHost().Toggle()
}

func (p *PinWindow) exitLiveOCR() {
	p.liveOCRHost().Exit()
}

func (p *PinWindow) copyLiveOCRText() {
	p.liveOCRHost().CopyText(false, false)
}

func (p *PinWindow) openLiveOCRTextWindow() {
	p.liveOCRHost().OpenTextWindow()
}

func (p *PinWindow) openTranslateFromImagePin() {
	if p.kind != pinKindImage || len(p.pngBytes) == 0 || p.app == nil {
		return
	}
	pngCopy := append([]byte(nil), p.pngBytes...)
	anchor := p.contentBounds()
	scale := p.displayScale
	if scale <= 0 {
		scale = 1
	}
	p.app.OpenTranslatePinFromImage(nil, pngCopy, anchor, scale)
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
	p.app.writeClipboardText(colStr)
	p.flashHUDColor("已复制色值 "+colStr, ui.RGB(r, g, b))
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
	win := p.window()
	go p.app.SaveImagePreferred(img, pngCopy, win)
}

func (p *PinWindow) setClickThrough(on bool) {
	if p.app != nil {
		p.app.mu.Lock()
		p.clickThrough = on
		p.app.mu.Unlock()
	} else {
		p.clickThrough = on
	}
	if w := p.window(); w != nil {
		w.SetIgnoreMouseEvents(on)
		if on && p.opacity > 0.92 {
			p.opacity = 0.78
			w.SetOpacity(p.opacity)
		}
	}
	if p.app != nil {
		p.app.refreshTrayMenu()
		p.app.invalidateEditor()
		if on {
			p.app.NotifyToast(p.app.clickThroughRecoveryHint())
		} else {
			p.flashHUD("已恢复贴图交互")
		}
	}
}

func (p *PinWindow) recenterToScale() bool {
	if p.window() == nil {
		return false
	}
	b := p.contentBounds()
	minW, minH := p.minWindowSize()
	nw := max(max(16, minW), int(math.Round(p.baseW*p.scale)))
	nh := max(max(16, minH), int(math.Round(p.baseH*p.scale)))
	if nw == b.Width && nh == b.Height {
		return false
	}
	cx, cy := b.X+b.Width/2, b.Y+b.Height/2
	p.setContentBounds(mygo.Rectangle{X: cx - nw/2, Y: cy - nh/2, Width: nw, Height: nh})
	return true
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
	encoded, err := canvas.EncodePNGWithScale(dst, p.displayScale)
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
	p.scrollY = 0
	p.setHUD(hudLabel)
	resized := false
	if math.Abs(newAspect-p.imgAspect) > 0.01 {
		p.baseW, p.baseH = p.baseH, p.baseW
		p.imgAspect = newAspect
		p.syncWindowConstraints()
		resized = p.recenterToScale()
	} else {
		p.syncWindowConstraints()
	}
	p.startQRScanAsync()
	if !resized {
		if w := p.window(); w != nil {
			w.Update(func() {})
		}
	}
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
	p.setHUD("已重置为 100%")
	resized := false
	if w := p.window(); w != nil {
		w.SetOpacity(1.0)
		b := p.contentBounds()
		nw, nh := int(math.Round(p.baseW)), int(math.Round(p.baseH))
		if nw != b.Width || nh != b.Height {
			p.setContentBounds(mygo.Rectangle{X: b.X, Y: b.Y, Width: nw, Height: nh})
			resized = true
		}
	}
	p.syncWindowConstraints()
	if !resized {
		if w := p.window(); w != nil {
			w.Update(func() {})
		}
	}
}

func (p *PinWindow) buildContextMenuItems() []*mygo.MenuItem {
	clickThroughLabel := "开启鼠标穿透"
	if p.isClickThrough() {
		clickThroughLabel = "关闭鼠标穿透"
	}
	collapseLabel := "收起为标题条"
	if p.collapsed {
		collapseLabel = "展开贴图"
	}

	var items []*mygo.MenuItem
	switch p.kind {
	case pinKindColor:
		hexStr := FormatPickedColor(p.swatchColor.R, p.swatchColor.G, p.swatchColor.B, ColorFormatHEX)
		items = append(items,
			trayItem("复制 HEX ("+hexStr+")", primaryModAcc+"+C", func() { p.copyTextValue(hexStr) }),
			trayItem(collapseLabel, "H", p.toggleCollapse),
			trayItem(clickThroughLabel, "", func() { p.setClickThrough(!p.isClickThrough()) }),
		)
	case pinKindText:
		items = append(items,
			trayItem("复制全部文本", primaryModAcc+"+C", func() { p.copyTextValue(p.noteText) }),
			trayItem(collapseLabel, "H", p.toggleCollapse),
			trayItem(clickThroughLabel, "", func() { p.setClickThrough(!p.isClickThrough()) }),
			trayItem("重置字号与透明度", "0", p.resetTransform),
		)
	case pinKindTranslate:
		copyTx := func() { p.copyTextValue(p.effectiveTranslateText()) }
		items = append(items,
			trayItem("复制全部译文", primaryModAcc+"+C", copyTx),
		)
		if src := p.effectiveTranslateSource(); src != "" {
			items = append(items, trayItem("复制原文", "", func() { p.copyTextValue(src) }))
		}
		if len(p.pngBytes) > 0 {
			items = append(items, trayItem("复制原图", "", p.copyImage))
			toggleImgLbl := "查看原图"
			if p.txShowImage {
				toggleImgLbl = "返回译文"
			}
			items = append(items, trayItem(toggleImgLbl, "Space", func() { p.toggleTranslatePinImage() }))
		}
		srcToggleLbl := "显示原文对照"
		if p.txShowSource {
			srcToggleLbl = "隐藏原文对照"
		}
		items = append(items,
			trayItem(srcToggleLbl, "", func() {
				p.txShowSource = !p.txShowSource
				if w := p.window(); w != nil {
					w.Update(func() {})
				}
			}),
			trayItem(collapseLabel, "H", p.toggleCollapse),
			trayItem(clickThroughLabel, "", func() { p.setClickThrough(!p.isClickThrough()) }),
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
		ocrLabel := "提取文字"
		if p.liveOCR.Active {
			ocrLabel = "退出选字"
		}
		items = append(items,
			trayItem("复制图片", primaryModAcc+"+C", p.copyImage),
			trayItem("保存图片", primaryModAcc+"+S", p.saveImage),
			trayItem(ocrLabel, p.app.LocalShortcut(LocalActionOCR), p.toggleLiveOCR),
			trayItem("翻译文字", p.app.LocalShortcut(LocalActionTranslate), p.openTranslateFromImagePin),
			trayItem("复制光标处色值", "C", func() { p.pickColorAtHover() }),
			trayItem("在工作台编辑", "", func() {
				p.withDecodedImage(func(img *image.RGBA) {
					p.app.OpenImageInEditorWithAnnotationsScale(img, nil, "贴图编辑", float32(p.displayScale))
				})
			}),
			mygo.Separator(),
			trayItem("向右旋转 90°", "", func() { p.transformImage(rotateRGBA90CW, "已旋转 90°") }),
			trayItem("水平翻转", "", func() { p.transformImage(flipRGBAHorizontal, "已水平翻转") }),
		)
		if !p.tallScroll {
			locked := p.isLockAspect()
			items = append(items, &mygo.MenuItem{
				Label:   "锁定纵横比",
				Type:    mygo.MenuItemCheckbox,
				Checked: locked,
				Click:   func(*mygo.MenuItem, *mygo.Window) { p.setLockAspect(!locked) },
			})
		}
		curStyle := p.pinStyle()
		styleSub := make([]*mygo.MenuItem, 0, 3)
		for _, st := range []PinStyle{PinStyleCard, PinStyleShadow, PinStyleSeamless} {
			s := st
			styleSub = append(styleSub, &mygo.MenuItem{
				Label:   pinStyleLabel(s),
				Type:    mygo.MenuItemRadio,
				Checked: curStyle == s,
				Click:   func(*mygo.MenuItem, *mygo.Window) { p.setStyle(s, true) },
			})
		}
		items = append(items,
			&mygo.MenuItem{
				Label:   "贴图样式",
				Submenu: styleSub,
			},
			trayItem(collapseLabel, "H", p.toggleCollapse),
			trayItem(clickThroughLabel, "", func() { p.setClickThrough(!p.isClickThrough()) }),
			trayItem("重置缩放与透明度", "0", p.resetTransform),
		)
	}
	items = append(items,
		mygo.Separator(),
		trayItem("隐藏全部贴图", "", func() { p.app.SetAllPinsVisible(false) }),
		trayItem("关闭当前贴图", "Esc", p.closeWindow),
		trayItem("关闭全部贴图", "", p.app.CloseAllPins),
	)
	return items
}

func (p *PinWindow) popupContextMenu() {
	if p.onContextMenu != nil {
		p.onContextMenu()
		return
	}
	w := p.window()
	if w == nil {
		return
	}
	menu := mygo.NewMenu(p.buildContextMenuItems())
	menu.Popup(w)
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
	a.mu.Lock()
	wins := make([]*mygo.Window, 0, len(a.pins))
	for _, p := range a.pins {
		p.hidden = !visible
		if w := p.window(); w != nil {
			wins = append(wins, w)
		}
	}
	a.mu.Unlock()
	for _, w := range wins {
		if visible {
			w.ShowInactive()
		} else {
			w.Hide()
		}
	}
	a.refreshTrayMenu()
	a.invalidateEditor()
}

// RestoreAllPinsClickThrough re-enables mouse interaction on every click-through pin.
func (a *App) RestoreAllPinsClickThrough() {
	a.mu.Lock()
	wins := make([]*mygo.Window, 0, len(a.pins))
	for _, p := range a.pins {
		if p.clickThrough {
			p.clickThrough = false
			if w := p.window(); w != nil {
				wins = append(wins, w)
			}
		}
	}
	a.mu.Unlock()
	for _, w := range wins {
		w.SetIgnoreMouseEvents(false)
	}
	a.refreshTrayMenu()
	a.invalidateEditor()
	a.NotifyToast("已恢复全部贴图交互")
}

func (a *App) clickThroughRecoveryHint() string {
	if !isMacOS || a.ShowMenuBarIcon() {
		return "已开启鼠标穿透，可在" + traySurfaceName + "菜单或工作台顶部关闭"
	}
	if a.ShowDockIcon() {
		return "已开启鼠标穿透，可在程序坞菜单或工作台顶部关闭"
	}
	return "已开启鼠标穿透，可在工作台顶部关闭"
}

// CloseAllPins closes all open desktop pin windows.
func (a *App) CloseAllPins() {
	a.mu.Lock()
	wins := make([]*mygo.Window, 0, len(a.pins))
	for _, p := range a.pins {
		if w := p.window(); w != nil {
			wins = append(wins, w)
		}
	}
	a.mu.Unlock()
	for _, w := range wins {
		w.Close()
	}
}

func (p *PinWindow) setHUD(text string) {
	p.hudText = text
	p.hudHasSwatch = false
	p.hudUntil = time.Now().Add(1300 * time.Millisecond)
}

func (p *PinWindow) flashHUD(text string) {
	p.setHUD(text)
	if w := p.window(); w != nil {
		w.Update(func() {})
	}
}

func (p *PinWindow) flashHUDColor(text string, col ui.Color) {
	col.A = 255
	p.hudText = text
	p.hudSwatch = col
	p.hudHasSwatch = true
	p.hudUntil = time.Now().Add(1300 * time.Millisecond)
	if w := p.window(); w != nil {
		w.Update(func() {})
	}
}

func (p *PinWindow) applyZoom(factor float64) {
	minScale := math.Min(0.25, p.scale)
	maxScale := math.Max(4.0, p.scale)
	next := math.Max(minScale, math.Min(maxScale, p.scale*factor))
	if math.Abs(next-p.scale) < 0.005 {
		return
	}
	p.scale = next
	p.markResizing()
	p.setHUD(fmt.Sprintf("%d%%", int(math.Round(p.scale*100))))
	if !p.recenterToScale() {
		if w := p.window(); w != nil {
			w.Update(func() {})
		}
	}
}

// stepScrollWheel normalizes both discrete mouse wheels and high-resolution
// trackpad deltas into a single step (-1 scroll up, +1 scroll down, 0 none).
func stepScrollWheel(accum *float32, ev ui.InputEvent, threshold float32) int {
	if !ev.Precise {
		if ev.DY < 0 {
			return -1
		}
		if ev.DY > 0 {
			return 1
		}
		return 0
	}
	if (*accum > 0 && ev.DY < 0) || (*accum < 0 && ev.DY > 0) {
		*accum = 0
	}
	*accum += ev.DY
	if *accum <= -threshold {
		*accum = 0
		return -1
	}
	if *accum >= threshold {
		*accum = 0
		return 1
	}
	return 0
}

func (p *PinWindow) applyOpacityWheel(ev ui.InputEvent) {
	if ev.Precise {
		p.applyOpacityDelta(-float64(ev.DY) * 0.0025)
	} else if ev.DY < 0 {
		p.applyOpacityDelta(0.08)
	} else if ev.DY > 0 {
		p.applyOpacityDelta(-0.08)
	}
}

func (p *PinWindow) applyOpacityDelta(delta float64) {
	p.opacity = math.Max(0.2, math.Min(1.0, p.opacity+delta))
	if w := p.window(); w != nil {
		w.SetOpacity(p.opacity)
	}
	p.flashHUD(fmt.Sprintf("不透明度 %d%%", int(math.Round(p.opacity*100))))
}

func (p *PinWindow) copyImage() {
	if len(p.pngBytes) > 0 {
		_ = p.app.writeClipboardImage(p.pngBytes)
		p.flashHUD("已复制到剪贴板")
	}
}

func (p *PinWindow) view(c *ui.Context) {
	c.SetTheme(p.app.applyThemeFont(ui.DarkTheme()))
	// Transparent windows MUST clear root background immediately after SetTheme.
	c.Root().Background(ui.Transparent)
	if p.kind == pinKindImage && p.liveOCR.Active && p.ocrImg != nil {
		p.liveOCR.Drain(p.ocrImg, nil)
	}
	if p.kind == pinKindTranslate && p.txStreaming {
		p.drainTranslatePinStream()
	}

	if !p.pendingEscClose {
		if matchPrimaryShortcut(c, ui.KeyW) {
			p.closeWindow()
			return
		}
		if c.Shortcut(0, ui.KeyEscape) {
			if p.kind == pinKindImage && p.liveOCR.Active {
				p.exitLiveOCR()
				return
			}
			if !p.rootHandle.FocusWithin(c) {
				p.closeWindow()
				return
			}
			p.pendingEscClose = true
		}
		if p.kind == pinKindImage && !p.collapsed && p.app != nil && p.app.MatchLocalShortcut(c, LocalActionOCR) {
			p.toggleLiveOCR()
		}
		if p.kind == pinKindImage && !p.collapsed && p.app != nil && p.app.MatchLocalShortcut(c, LocalActionTranslate) {
			p.openTranslateFromImagePin()
		}
		if p.kind == pinKindTranslate && !p.collapsed && len(p.pngBytes) > 0 && c.Shortcut(0, ui.KeySpace) {
			p.toggleTranslatePinImage()
		}
		if p.kind == pinKindImage && p.liveOCR.Active && !p.liveOCR.Loading {
			if matchPrimaryShortcut(c, ui.KeyA) {
				p.liveOCR.SelectAll()
			}
			if (matchPrimaryShortcut(c, ui.KeyC) || c.Shortcut(0, ui.KeyEnter)) && p.liveOCR.HasText() {
				p.copyLiveOCRText()
			}
		} else {
			if matchPrimaryShortcut(c, ui.KeyC) {
				switch p.kind {
				case pinKindColor:
					p.copyTextValue(FormatPickedColor(p.swatchColor.R, p.swatchColor.G, p.swatchColor.B, ColorFormatHEX))
				case pinKindText:
					p.copyTextValue(p.noteText)
				case pinKindTranslate:
					p.copyTextValue(p.effectiveTranslateText())
				default:
					p.copyImage()
				}
			}
			if p.kind == pinKindImage && matchPrimaryShortcut(c, ui.KeyS) {
				p.saveImage()
			}
			if c.Shortcut(0, ui.Key0) || matchPrimaryShortcut(c, ui.Key0) {
				p.resetTransform()
			}
			if c.Shortcut(0, ui.KeyH) {
				p.toggleCollapse()
			}
			if p.kind == pinKindImage && !p.collapsed && c.Shortcut(0, ui.KeyB) {
				p.cycleStyle()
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
			p.closeWindow()
		}
		if p.kind == pinKindImage && !p.liveOCR.Active && !p.collapsed && ev.Kind == ui.InputKeyDown && !ev.Repeat && (ev.Code == ui.CodeShiftLeft || ev.Code == ui.CodeShiftRight) {
			p.colorFmt = (p.colorFmt + 1) % 3
			fmtNames := [3]string{"HEX", "RGB", "HSL"}
			p.flashHUD("取色格式：" + fmtNames[p.colorFmt])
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
		case pinKindTranslate:
			p.renderTranslatePinView(c, hovered)
			return
		}

		// IMPORTANT: Never call RightClicked() or Clicked() on this DragWindow element!
		// In MyGo, RightClicked() sets flagClickable, which disables DragWindow's native
		// window drag (ui/input.go requires flags&(interactive&^flagDragWindow) == 0).
		// Right-click is handled inside HandleInput so left-drag moves the pin smoothly.
		card := ui.Box(c.Key("pin-drag-card")).Absolute().Fill().DragWindow().Cursor(ui.CursorMove)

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
				if ev.Mods&ui.Alt != 0 || (hasPrimaryMod(ev.Mods) && !p.tallScroll) {
					p.applyOpacityWheel(ev)
				} else if p.tallScroll && !hasPrimaryMod(ev.Mods) {
					contentH := p.viewW * float32(p.imgAspect)
					maxScroll := max(float32(0), contentH-p.viewH)
					p.scrollY = clamp32(p.scrollY+ev.DY, 0, maxScroll)
				} else {
					if ev.Precise {
						p.applyZoom(math.Exp(-float64(ev.DY) * 0.006))
					} else if ev.DY < 0 {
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
			style := p.effectiveStyle()
			effR := p.effectiveCornerRadius()
			if p.hasAlpha && pt.Accelerated() {
				// Imperceptible 1/255 alpha backing keeps DirectComposition pointer hit-testing
				// solid across transparent gaps inside die-cut stickers without altering appearance.
				pt.Fill(r, ui.RGBA(0, 0, 0, 1.0/255.0), effR)
			}
			if p.bmp != nil {
				if p.tallScroll {
					contentH := r.W * float32(p.imgAspect)
					maxScroll := max(float32(0), contentH-r.H)
					sy := clamp32(p.scrollY, 0, maxScroll)
					pt.Clip(r, effR, func() {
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
				} else if effR > 0 {
					pt.Clip(r, effR, func() {
						pt.Image(p.bmp, r, ui.FillBox)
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
			activeFocus := (hovered && !p.isActivelyResizing()) || p.liveOCR.Active
			if activeFocus {
				pt.Stroke(r, glasswork.KindDark.Inks().Accent.Alpha(0.92), effR, 1.5)
			} else if style == PinStyleCard {
				pt.Stroke(r, ui.RGBA(0, 0, 0, 0.26), effR, 1.2)
				pt.Stroke(ui.Rect{X: r.X + 1, Y: r.Y + 1, W: r.W - 2, H: r.H - 2}, ui.RGBA(255, 255, 255, 0.22), max(0, effR-1), 1)
			}
			p.drawHUDIfActive(pt, r)
			p.scheduleResizeEndIfNeeded(pt)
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
				pt.Clip(r, p.effectiveCornerRadius(), func() {
					p.liveOCR.Draw(pt, r, ox, oy, sx, sy, c.Preferences().ReduceMotion)
				})
				p.drawHUDIfActive(pt, r)
			})

			// Floating quick-copy pill when user selects text in Pin Live Text mode
			if !p.liveOCR.Loading && p.liveOCR.HasSelection() && !p.liveOCR.Dragging {
				ox, oy, sx, sy := p.imgToDipTransform(ui.Rect{W: p.viewW, H: p.viewH})
				p.liveOCRHost().RenderSelectionPill(
					c, "pin-ocr-copy-pill", ox, oy, sx, sy, p.viewW, p.viewH,
					[]ui.Rect{{X: p.viewW - 180, Y: 0, W: 180, H: 46}},
					glasswork.Dark(), glasswork.KindDark.Inks(), image.Rectangle{},
				)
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
					glasswork.WithTooltipGroup(c, bar, "pin-ocr-bar", func() {
						inks := glasswork.KindDark.Inks()
						if p.liveOCR.Loading {
							ui.Text(c, "正在识别文字…").FontSize(11).FontWeight(600).TextColor(inks.Secondary).SingleLine()
						} else if p.liveOCR.HasText() {
							if p.liveOCR.HasSelection() {
								ui.Textf(c, "已选 %d 字", p.liveOCR.SelectedRuneCount()).
									FontSize(11).FontWeight(700).TextColor(inks.Accent).SingleLine().Shrink(0).
									ContentTransition(glasswork.ContentNumeric)
							} else if glassCTABtn(c, "pin-ocr-copy-btn", "复制全部", "复制全部", primaryShortcutTip("复制全部", "C"), icons.Copy.Idle, 22, 12, 11, 8, 7, 4, 0, inks, true) {
								p.copyLiveOCRText()
							}
							if glassMiniBtn(c, inks, icons.EditStudio, "在文本窗口编辑", false, false) {
								p.openLiveOCRTextWindow()
							}
						} else if p.liveOCR.ErrMsg != "" {
							ui.Text(c, p.liveOCR.ErrMsg).FontSize(11).TextColor(inks.Secondary).SingleLine()
						}
						if glassMiniBtn(c, inks, icons.Close, "退出选字 (Esc)", false, false) {
							p.exitLiveOCR()
						}
					})
				})
		}

		// Sibling floating Glasswork action pill (isolated from DragWindow card!)
		// Suppress backdrop-blur glass bar during active resize/zoom so each frame stays a pure textured quad,
		// and adapt density on small in-place pins so the pill never clips or obscures tiny UI diffs.
		if ((hovered && !p.isActivelyResizing()) || p.liveOCR.Active) && p.viewW >= 76 && p.viewH >= 38 {
			compactBar := p.viewW < 196 || p.viewH < 48
			inset := float32(10)
			if compactBar {
				inset = 4
			}
			qrRes, hasQR := p.qrSnapshot()
			bar := ui.Row(c.Key("pin-action-bar")).
				Absolute().Top(inset).Right(inset).
				Padding(4, 6, 4, 6).Gap(3).
				Radius(16).
				Material(glasswork.Dark()).
				AlignItems(ui.Center).
				Transition(glasswork.ToolbarAppearTransition(-6))
			bar.Clicked()
			glasswork.WithTooltipGroup(c, bar, "pin-action-bar", func() {
				inks := glasswork.KindDark.Inks()
				if !compactBar && hasQR {
					tip := "复制二维码内容"
					if qrRes.IsURL() {
						tip = "打开二维码链接"
					}
					if glassMiniBtn(c, inks, icons.QRCode, tip, false, false) {
						p.activateQR()
					}
				}
				if glassMiniBtn(c, inks, icons.Copy, primaryShortcutTip("复制", "C"), false, false) {
					p.copyImage()
				}
				if !compactBar {
					if glassMiniBtn(c, inks, icons.Save, primaryShortcutTip("保存", "S"), false, false) {
						p.saveImage()
					}
					if glassMiniBtn(c, inks, icons.OCR, "提取文字", p.liveOCR.Active, false) {
						p.toggleLiveOCR()
					}
					if glassMiniBtn(c, inks, icons.Pen, "在工作台编辑", false, false) {
						p.withDecodedImage(func(img *image.RGBA) {
							p.app.OpenImageInEditorWithAnnotationsScale(img, nil, "贴图编辑", float32(p.displayScale))
						})
					}
					if glassMiniBtn(c, inks, icons.Collapse, "收起为标题条 (H)", false, false) {
						p.toggleCollapse()
					}
				}
				if glassMiniBtn(c, inks, icons.Close, "关闭贴图 (Esc)", false, true) {
					p.closeWindow()
				}
			})
		}
	})
}
