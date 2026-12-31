package app

import (
	"fmt"
	"image"
	"strings"
	"sync"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"koma/internal/glasswork"
	"koma/internal/icons"
	"koma/internal/ocr"
	"koma/internal/winapi"
)

// ocrResultWindow is a lightweight, transient Liquid Glass card presenting
// offline OCR results (PP-OCRv6 or enhanced Windows native OCR) with
// selectable/editable text, one-click engine switch, and one-click copy.
// Closing the window drops all buffers and triggers immediate memory reclaim.
type ocrResultWindow struct {
	mu      sync.Mutex
	app     *App
	win     *mygo.Window
	srcImg  *image.RGBA
	engine  ocr.Engine
	loading bool
	text    string
	errMsg  string
	lines   int
}

// RecognizeOCR runs Koma's configured offline OCR engine (PP-OCRv6 with automatic
// fallback to Windows native OCR) and returns lines plus per-word pixel bounding boxes.
func (a *App) RecognizeOCR(img *image.RGBA) (winapi.OCRResult, ocr.Engine, error) {
	return a.RecognizeOCRWithEngine(img, a.OCREngine())
}

// RecognizeOCRWithEngine runs the specified offline OCR engine for interactive user
// actions (overlay, Studio, Pin, OCR window, or history copy-text), prioritizing
// foreground recognition ahead of background history indexing.
func (a *App) RecognizeOCRWithEngine(img *image.RGBA, eng ocr.Engine) (winapi.OCRResult, ocr.Engine, error) {
	a.interactiveOCRActive.Add(1)
	defer a.interactiveOCRActive.Add(-1)
	return a.recognizeOCRInternal(img, eng)
}

func (a *App) recognizeOCRInternal(img *image.RGBA, eng ocr.Engine) (winapi.OCRResult, ocr.Engine, error) {
	if img == nil {
		return winapi.OCRResult{}, ocr.EngineSystem, fmt.Errorf("图像为空")
	}
	if eng == "" {
		eng = a.OCREngine()
	}
	a.mu.Lock()
	hook := a.ocrRecognizeHook
	a.mu.Unlock()
	if hook != nil {
		return hook(img, eng)
	}
	if eng == ocr.EnginePPOCRv6 && !a.PPOCRInstalled() {
		eng = ocr.EngineSystem
	}
	if eng == ocr.EnginePPOCRv6 && a.ppocr != nil {
		a.ppocr.SetDir(a.OCRDataDir())
		res, err := a.ppocr.Recognize(img)
		if err == nil {
			return res, ocr.EnginePPOCRv6, nil
		}
		if sysRes, sysErr := winapi.RecognizeText(img); sysErr == nil {
			return sysRes, ocr.EngineSystem, nil
		}
		return winapi.OCRResult{}, ocr.EnginePPOCRv6, err
	}
	res, err := winapi.RecognizeText(img)
	return res, ocr.EngineSystem, err
}

// RecognizeTextFromImage opens the floating OCR text window and runs offline OCR
// (PP-OCRv6 when selected & installed, otherwise enhanced Windows native OCR) asynchronously.
func (a *App) RecognizeTextFromImage(img *image.RGBA) {
	if img == nil {
		return
	}
	eng := a.OCREngine()
	if eng == ocr.EnginePPOCRv6 && !a.PPOCRInstalled() {
		eng = ocr.EngineSystem
	}
	ow := a.openOCRWindow()
	ow.runRecognition(img, eng)
}

// OpenOCRTextWindow presents already-recognized OCR text in the editable floating
// text window without re-running recognition (while still allowing engine switching).
func (a *App) OpenOCRTextWindow(img *image.RGBA, text string, lines int, eng ocr.Engine) {
	if eng == "" {
		eng = a.OCREngine()
	}
	ow := a.openOCRWindow()
	ow.mu.Lock()
	ow.srcImg = img
	ow.engine = eng
	ow.loading = false
	ow.text = text
	ow.lines = max(1, lines)
	if strings.TrimSpace(text) == "" {
		ow.errMsg = "未识别到文字"
		ow.lines = 0
	} else {
		ow.errMsg = ""
	}
	w := ow.win
	ow.mu.Unlock()
	if w != nil {
		w.Update(func() {})
	}
}

func (o *ocrResultWindow) runRecognition(img *image.RGBA, eng ocr.Engine) {
	o.mu.Lock()
	o.srcImg = img
	o.engine = eng
	o.loading = true
	o.text = ""
	o.errMsg = ""
	o.lines = 0
	w := o.win
	o.mu.Unlock()
	if w != nil {
		w.Update(func() {})
	}

	go func() {
		res, used, err := o.app.RecognizeOCRWithEngine(img, eng)

		o.mu.Lock()
		o.engine = used
		o.loading = false
		if err != nil {
			o.errMsg = err.Error()
		} else if strings.TrimSpace(res.Text) == "" {
			o.errMsg = "未识别到文字"
		} else {
			o.text = res.Text
			o.lines = len(res.Lines)
		}
		win := o.win
		o.mu.Unlock()
		if win != nil {
			win.Update(func() {})
		}
	}()
}

func (a *App) openOCRWindow() *ocrResultWindow {
	a.mu.Lock()
	if a.ocrWin != nil && a.ocrWin.win != nil {
		ow := a.ocrWin
		a.mu.Unlock()
		ow.win.Show()
		ow.win.Focus()
		return ow
	}
	a.mu.Unlock()

	ow := &ocrResultWindow{
		app:     a,
		loading: true,
	}

	if !mygo.App.IsReady() {
		a.mu.Lock()
		a.ocrWin = ow
		a.mu.Unlock()
		return ow
	}

	const (
		winW = 480
		winH = 380
	)
	work := displayWorkArea(activeDisplay())
	x, y := centeredWindowPosition(work, winW, winH)

	w := mygo.NewWindow(mygo.WindowOptions{
		Title:           "Koma · 文字识别",
		X:               x,
		Y:               y,
		Width:           winW,
		Height:          winH,
		MinWidth:        360,
		MinHeight:       240,
		Frameless:       true,
		AlwaysOnTop:     true,
		Panel:           isMacOS,
		SkipTaskbar:     true,
		DisableMinimize: true,
		DisableMaximize: true,
		CornerRadius:    12,
		BackgroundColor: "light-dark(#F7F9FC, #1B1E26)",
		Content:         ui.View(ow.view),
	})
	ow.win = w
	configureFloatingWindow(w, false)

	a.mu.Lock()
	a.ocrWin = ow
	a.mu.Unlock()

	w.OnClosed(func() {
		a.mu.Lock()
		if a.ocrWin == ow {
			a.ocrWin = nil
		}
		a.mu.Unlock()
		ow.mu.Lock()
		ow.srcImg = nil
		ow.text = ""
		ow.errMsg = ""
		ow.win = nil
		ow.mu.Unlock()
		reclaimMemoryAsync()
		a.scheduleTrayTrim()
	})
	w.Focus()
	return ow
}

func (o *ocrResultWindow) Close() {
	o.mu.Lock()
	w := o.win
	o.mu.Unlock()
	if w != nil {
		w.Close()
	}
}

func (o *ocrResultWindow) copyText(closeAfter bool) {
	o.mu.Lock()
	txt := o.text
	o.mu.Unlock()
	if strings.TrimSpace(txt) == "" {
		return
	}
	o.app.writeClipboardText(txt)
	o.app.NotifyToast(fmt.Sprintf("已复制 %d 字到剪贴板", len([]rune(txt))))
	if closeAfter {
		o.Close()
	}
}

func (o *ocrResultWindow) view(c *ui.Context) {
	dark := o.app.IsDarkMode()
	if dark {
		c.SetTheme(o.app.applyThemeFont(ui.DarkTheme().WithAccent(glasswork.KindDark.Inks().Accent)))
	} else {
		c.SetTheme(o.app.applyThemeFont(ui.LightTheme().WithAccent(glasswork.KindLight.Inks().Accent)))
	}

	if c.Shortcut(0, ui.KeyEscape) || matchPrimaryShortcut(c, ui.KeyW) {
		o.Close()
		return
	}
	if matchPrimaryShortcut(c, ui.KeyEnter) {
		o.copyText(true)
		return
	}

	o.mu.Lock()
	loading := o.loading
	errMsg := o.errMsg
	lines := o.lines
	eng := o.engine
	srcImg := o.srcImg
	textLen := len([]rune(o.text))
	o.mu.Unlock()
	if eng == "" {
		eng = o.app.OCREngine()
	}

	kind := glasswork.KindLight
	cardBg := ui.Hex("#F4F3EE")
	textPrimary := ui.Hex("#141413")
	textSecondary := ui.Hex("#64635E")
	fieldBg := ui.Hex("#FAF9F5")
	secBtnBg := ui.Hex("#FAF9F5")
	hairline := ui.RGBA(20, 19, 16, 0.09)
	if dark {
		kind = glasswork.KindDark
		cardBg = ui.Hex("#111113")
		textPrimary = ui.Hex("#F4F3EF")
		textSecondary = ui.Hex("#9E9D98")
		fieldBg = ui.Hex("#18181A")
		secBtnBg = ui.Hex("#222225")
		hairline = ui.RGBA(255, 255, 255, 0.10)
	}
	c.Root().Background(cardBg)
	inks := kind.Inks()

	// Make the whole card surface a native DragWindow handle so dragging from the
	// top margin, header, side padding, or footer moves the popup smoothly.
	// Interactive children (buttons, TextArea) appear earlier in MyGo's hit chain
	// and keep full click/edit behavior. Never call Clicked/RightClicked on card.
	card := ui.Column(c.Key("ocr-card")).
		Fill().Padding(18, 20, 16, 20).Gap(14).
		DragWindow().Draw(func(pt *ui.Painter, r ui.Rect) {
		drawStudioCanvasBackdrop(pt, r, dark)
	})
	_ = card.WindowDoubleClicked()
	card.Children(func() {
		// Header bar
		ui.Row(c.Key("ocr-header")).AlignItems(ui.Center).Gap(9).Shrink(0).Children(func() {
			ui.Box(c).Size(28, 28).Radius(9).Center().
				Background(inks.AccentFill).Border(1, inks.AccentBorder).Children(func() {
				ui.Icon(c, icons.OCR.Active).Size(15.5, 15.5).TextColor(inks.Accent).Shrink(0)
			})
			ui.Text(c, "文字识别").FontSize(15.5).FontWeight(700).LetterSpacing(-0.25).TextColor(textPrimary).SingleLine()

			// Interactive engine pill: switch engines immediately if PP-OCRv6 is installed,
			// or jump straight to Settings to download PP-OCRv6 on demand.
			ppInstalled := o.app.PPOCRInstalled()
			engTip := "未下载 PP-OCRv6，点击前往「设置 › 文字识别」下载"
			if ppInstalled {
				if eng == ocr.EnginePPOCRv6 {
					engTip = "当前使用 PP-OCRv6，点击切回系统原生重新识别"
				} else {
					engTip = "当前使用系统原生，点击切换为 PP-OCRv6 重新识别"
				}
			}
			engPill := ui.Row(c.Key("ocr-engine-pill")).
				Height(24).Padding(0, 9, 0, 9).Radius(12).AlignItems(ui.Center).Shrink(0).
				Background(secBtnBg).Border(1, hairline).
				Role(ui.RoleButton).Label("切换识别引擎").
				Cursor(ui.CursorPointer).Tooltip(engTip)
			if eng == ocr.EnginePPOCRv6 {
				engPill.Background(inks.AccentFill).Border(1, inks.AccentBorder)
			}
			engCol := textSecondary
			if eng == ocr.EnginePPOCRv6 {
				engCol = inks.Accent
			}
			glasswork.ApplyLiquidButton(engPill, glasswork.CompactButtonOpts())
			engPill.Children(func() {
				ui.Text(c, eng.DisplayName()).FontSize(11).FontWeight(600).TextColor(engCol).SingleLine()
			})
			if engPill.Clicked() && !loading {
				if ppInstalled && srcImg != nil {
					next := ocr.EnginePPOCRv6
					if eng == ocr.EnginePPOCRv6 {
						next = ocr.EngineSystem
					}
					o.app.SetOCREngine(next)
					o.runRecognition(srcImg, next)
				} else {
					o.app.ShowSettings()
				}
			}

			ui.Box(c).Grow(1)
			closeBtn := ui.Box(c.Key("ocr-close")).
				Size(26, 26).Center().Radius(13).
				Role(ui.RoleButton).Label("关闭").
				Cursor(ui.CursorPointer).Tooltip("关闭 (Esc)")
			if closeBtn.Hovered() {
				closeBtn.Background(inks.Hover)
			}
			glasswork.ApplyLiquidButton(closeBtn, glasswork.CompactButtonOpts())
			closeBtn.Children(func() {
				ui.Icon(c, icons.Close.For(closeBtn.Hovered() || closeBtn.Pressed())).Size(15, 15).TextColor(textSecondary)
			})
			if closeBtn.Clicked() {
				o.Close()
			}
		})

		// Body
		if loading {
			ui.Column(c).Grow(1).Center().Gap(10).Radius(14).Background(fieldBg).Border(1, hairline).Children(func() {
				ui.Icon(c, icons.OCR.Active).Size(28, 28).TextColor(inks.Accent)
				ui.Text(c, "正在识别文字…").FontSize(13).FontWeight(600).TextColor(textSecondary)
			})
		} else if errMsg != "" {
			ui.Column(c).Grow(1).Center().Padding(16).Gap(8).Radius(14).Background(fieldBg).Border(1, hairline).Children(func() {
				ui.Text(c, errMsg).FontSize(13).FontWeight(500).TextColor(textSecondary)
			})
		} else {
			ui.TextArea(c.Key("ocr-textarea"), &o.text).
				Grow(1).Padding(14, 16, 14, 16).Radius(14).
				Background(fieldBg).Border(1, hairline).
				FontSize(13.5).TextColor(textPrimary)
		}

		// Footer actions
		ui.Row(c.Key("ocr-footer")).AlignItems(ui.Center).Gap(8).Shrink(0).Children(func() {
			if !loading && errMsg == "" && textLen > 0 {
				ui.Box(c).Padding(3, 9, 3, 9).Radius(9).
					Background(inks.Hover).Border(1, hairline).Children(func() {
					ui.Textf(c, "%d 行 · %d 字", max(1, lines), textLen).
						FontSize(11.5).FontWeight(600).TextColor(textSecondary).SingleLine()
				})
			}
			ui.Box(c).Grow(1)
			if !loading && errMsg == "" && textLen > 0 {
				copyOnly := ui.Row(c.Key("ocr-copy-keep")).
					Height(34).Padding(0, 14, 0, 12).Gap(6).Radius(17).
					AlignItems(ui.Center).Role(ui.RoleButton).Label("仅复制").
					Background(secBtnBg).Border(1, hairline).
					Cursor(ui.CursorPointer).Tooltip("复制全部文本并保持窗口打开")
				if copyOnly.Hovered() {
					copyOnly.Border(1, inks.AccentBorder)
				}
				glasswork.ApplyLiquidButton(copyOnly, glasswork.CompactButtonOpts())
				copyOnly.Children(func() {
					ui.Icon(c, icons.Copy.Idle).Size(15.5, 15.5).TextColor(textPrimary)
					ui.Text(c, "复制").FontSize(12.5).FontWeight(600).TextColor(textPrimary).SingleLine()
				})
				if copyOnly.Clicked() {
					o.copyText(false)
				}

				if glassCTABtn(c, "ocr-copy-close", "复制并关闭", "复制并关闭", primaryShortcutTip("复制全部文本并关闭", "Enter"), icons.Check.Active, 34, 15.5, 12.5, 16, 13, 6, 0, inks, false) {
					o.copyText(true)
				}
			}
		})
	})
}
