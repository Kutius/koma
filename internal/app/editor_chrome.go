package app

import (
	"fmt"
	"math"
	"sync"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/shader"

	"koma/internal/canvas"
	"koma/internal/glasswork"
	"koma/internal/icons"
	"koma/internal/ocr"
	"koma/internal/plugin"
)

// tahoeOpticalBackdropShader renders Koma's signature Architectural Fluted-Prism
// optical light-field (硬朗长虹光学棱镜与建筑天光切面):
//   - Home (IsStudio=0): crisp diagonal architectural skylight beam cutting through
//     precision vertical cylindrical fluted crystal ribs (22px columns with analytical
//     Fresnel catchlights and fine caustic grooves), dissolving cleanly into bead-blasted
//     matte obsidian (Dark) or warm Kyoto museum alabaster (Light) with fine tactile grain.
//   - Studio (IsStudio=1): color-accurate Hasselblad/Leica inspection light-table with
//     whisper-quiet 32px precision optical cross-ticks (+) so screenshots remain 100%
//     color-faithful while floating bevel-cut crystal docks refract crisp geometric structure.
var tahoeOpticalBackdropShader = shader.MustCompile(`package main

var IsDark float   // 0 = Kyoto Sunlit Alabaster, 1 = Wetzlar Matte Obsidian
var IsStudio float // 0 = Home architectural fluted glass, 1 = color-accurate Studio light-table

func hash12(p vec2) float {
	p3 := fract(vec3(p.x, p.y, p.x) * 0.1031)
	p3 += dot(p3, p3.yzx+33.33)
	return fract((p3.x + p3.y) * p3.z)
}

func Fragment(dst vec4, pos vec2) vec4 {
	sz := max(rectSize(), vec2(1.0, 1.0))
	uv := pos / sz
	aspect := sz.x / sz.y
	p := vec2((uv.x-0.5)*aspect, uv.y-0.5)

	// Fine bead-blasted anodized aluminum / archival washi paper micro-grain (eliminates banding too)
	grain := (hash12(pos) - 0.5)

	if IsStudio > 0.5 {
		// Precision Inspection Light-Table: strictly neutral matte + razor-fine 32px optical cross-ticks (+)
		cell := mod(pos, vec2(32.0, 32.0)) - vec2(16.0, 16.0)
		ax := abs(cell.x)
		ay := abs(cell.y)
		// 5px-wide hairline precision calibration "+" mark at every 32px intersection
		crossH := (1.0 - smoothstep(0.35, 1.05, ay)) * (1.0 - smoothstep(2.6, 3.4, ax))
		crossV := (1.0 - smoothstep(0.35, 1.05, ax)) * (1.0 - smoothstep(2.6, 3.4, ay))
		cross := max(crossH, crossV)
		// Gentle radial falloff so the grid breathes subtly around the workspace perimeter
		rad := length(p * vec2(0.75, 1.0))
		gridFade := 0.55 + 0.45*smoothstep(0.18, 0.95, rad)

		var col vec3
		if IsDark > 0.5 {
			col = mix(vec3(0.064, 0.064, 0.068), vec3(0.036, 0.036, 0.039), uv.y)
			// Subtle overhead darkroom inspection light falloff
			spot := exp(-pow(length((uv-vec2(0.50, 0.42))*vec2(1.0, 1.25)), 2.0) * 1.4)
			col += vec3(0.022, 0.022, 0.024) * spot
			col += vec3(0.075, 0.074, 0.072) * cross * gridFade
		} else {
			col = mix(vec3(0.945, 0.941, 0.925), vec3(0.902, 0.896, 0.876), uv.y)
			spot := exp(-pow(length((uv-vec2(0.50, 0.40))*vec2(1.0, 1.25)), 2.0) * 1.5)
			col = mix(col, vec3(0.976, 0.973, 0.962), spot*0.42)
			col -= vec3(0.055, 0.053, 0.048) * cross * gridFade
		}
		col = clamp(col+vec3(grain*(1.1/255.0)), vec3(0.0), vec3(1.0))
		return vec4(col, 1.0)
	}

	// HOME STAGE: Crisp Architectural Diagonal Skylight Beam + Vertical Fluted Optical Glass Ribs (长虹玻璃)
	// Two hard-edged architectural light planes slicing diagonally across the studio wall (~32 deg):
	// Primary wide skylight shaft crossing behind top-left capsule, center action dock, and bottom-right pill
	diag := p.x*0.54 + p.y*0.84
	beamPrimary := smoothstep(-0.56, -0.44, diag) * (1.0 - smoothstep(0.14, 0.30, diag))
	// Crisp secondary parallel louver reflection strip (architectural venetian/glass slat shadow!)
	beamSlave := smoothstep(0.38, 0.45, diag) * (1.0 - smoothstep(0.56, 0.68, diag))
	lightShaft := clamp(beamPrimary + beamSlave*0.58, 0.0, 1.0)

	// Analytical vertical cylindrical fluted crystal ribs (pitch = 22 DIPs — razor sharp, architectural!)
	const pitch = 22.0
	phase := fract(pos.x / pitch)
	nx := (phase - 0.5) * 2.0 // [-1, 1] across cylindrical flute
	nz := sqrt(max(0.04, 1.0-nx*nx))
	// Directional grazing skylight from upper-left illuminating each vertical optical flute
	fluteSpec := pow(clamp(nx*0.62+nz*0.78, 0.0, 1.0), 6.5)
	fluteBody := clamp(0.5+0.5*nx, 0.0, 1.0)
	// Crisp optical caustic seam right where two cylindrical flutes meet
	seamDist := min(phase, 1.0-phase)
	fluteSeam := exp(-pow(seamDist*18.0, 2.0))
	// Fine razor specular edge on the lit left side of each glass flute
	fluteKnife := exp(-pow((phase-0.16)*15.0, 2.0))

	// Calm architectural vignette + gentle softening right behind the center title so typography stays crisp
	rad := length(p * vec2(0.74, 1.02))
	centerCalm := smoothstep(0.10, 0.44, length(p-vec2(0.0, -0.04)))
	fluteMask := lightShaft * (0.28 + 0.72*centerCalm)

	var col vec3
	if IsDark > 0.5 {
		// Wetzlar Bead-Blasted Matte Obsidian: strictly achromatic carbon & brushed titanium light flutes
		col = mix(vec3(0.052, 0.052, 0.056), vec3(0.026, 0.026, 0.029), clamp(uv.y*1.05, 0.0, 1.0))

		// Hard-edged architectural moonlight cut across the matte obsidian wall
		col += vec3(0.042, 0.042, 0.044) * lightShaft
		// Cylindrical fluted crystal modulation inside the architectural beam
		col += vec3(0.068, 0.068, 0.072) * (fluteBody*0.42 + fluteSpec*0.65) * fluteMask
		// Crisp razor-sharp vertical knife-edge speculars along each optical glass flute
		col += vec3(0.135, 0.134, 0.136) * fluteKnife * fluteMask
		// Crisp dark caustic groove separating adjacent flutes
		col *= 1.0 - fluteSeam*0.36*fluteMask
		// Subtle warm-neutral overhead architectural vignette
		col *= 0.88 + 0.12*smoothstep(1.25, 0.25, rad)
	} else {
		// Kyoto Sunlit Museum Alabaster: warm archival mineral paper + crisp sunlit fluted architectural glass
		col = mix(vec3(0.952, 0.948, 0.932), vec3(0.902, 0.896, 0.875), clamp(uv.y*1.05, 0.0, 1.0))

		// Architectural sunlit skylight plane vs cool gallery plaster shadow
		col = mix(col, vec3(0.988, 0.985, 0.976), lightShaft*0.58)
		// Subtle shadow cast by each vertical glass flute + crisp sunlit crystal highlight
		col -= vec3(0.044, 0.042, 0.038) * (1.0-fluteBody) * fluteMask
		col = mix(col, vec3(1.0, 0.998, 0.992), clamp((fluteSpec*0.42+fluteKnife*0.65)*fluteMask, 0.0, 0.82))
		// Crisp dark optical caustic hairline between adjacent glass flutes
		col -= vec3(0.056, 0.054, 0.049) * fluteSeam * fluteMask
	}

	col = clamp(col+vec3(grain*(1.35/255.0)), vec3(0.0), vec3(1.0))
	return vec4(col, 1.0)
}
`)

var (
	uTahoeIsDark   = tahoeOpticalBackdropShader.Uniform("IsDark")
	uTahoeIsStudio = tahoeOpticalBackdropShader.Uniform("IsStudio")
	tahoeValsPool  = sync.Pool{
		New: func() any { return tahoeOpticalBackdropShader.NewValues() },
	}
)

func (e *EditorState) renderFloatingTopChrome(c *ui.Context, tk appleTokens) {
	tb := c.TitleBar()
	topY := float32(10)
	leftX := tb.Left + 14
	rightX := tb.Right + 14

	e.app.mu.Lock()
	histCount := len(e.app.history)
	countdown := e.app.delayCountdown
	e.app.mu.Unlock()

	// Top-Left Glasswork Liquid Glass Capsule
	// On Home stage, keep it calm and uncluttered (brand + history + active countdown)
	// so it never duplicates the central capture CTA and action bar; in Studio mode,
	// surface the full quick-capture shortcuts cleanly.
	leftCap := ui.Row(c).
		Absolute().Top(topY).Left(leftX).Height(40).
		Padding(4, 10, 4, 8).Gap(4).
		Radius(20).
		Material(tk.glass).
		AlignItems(ui.Center)
	leftCap.Clicked()
	leftCap.Children(func() {
		brand := ui.Row(c).Gap(7).Padding(0, 4, 0, 2).AlignItems(ui.Center).
			Role(ui.RoleButton).Label("Koma 首页").
			Cursor(ui.CursorPointer).Tooltip("返回首页")
		brand.Children(func() {
			if e.brandBmp != nil {
				ui.Image(c, e.brandBmp).Size(22, 22)
			}
			ui.Text(c, "Koma").FontSize(13.5).FontWeight(700).LetterSpacing(-0.25).TextColor(tk.textPrimary)
		})
		if brand.Clicked() {
			if e.pluginsPageOpen {
				e.ClosePluginsPage()
			} else if e.baseImg != nil {
				e.ClearDocument()
			}
		}

		appleGlassDivider(c, tk)

		histTip := fmt.Sprintf("最近截图 (%d)", histCount)
		if appleIconBtn(c, tk, icons.History, "最近截图", histTip, e.historyOpen) {
			e.historyOpen = !e.historyOpen
		}
		plugUpdates := 0
		if e.app != nil {
			if mgr := e.app.PluginsManager(); mgr != nil {
				plugUpdates = mgr.UpdateCount()
			}
		}
		plugTip := "管理热插拔扩展与权限"
		if plugUpdates > 0 {
			plugTip = fmt.Sprintf("扩展插件（%d 个可用更新）", plugUpdates)
		}
		ui.Box(c.Key("top-plug-wrap")).Size(30, 30).Children(func() {
			if appleIconBtn(c, tk, icons.Plugin, "扩展插件", plugTip, e.pluginsPageOpen) {
				if e.pluginsPageOpen {
					e.ClosePluginsPage()
				} else {
					e.OpenPluginsPage()
				}
			}
			if plugUpdates > 0 && !e.pluginsPageOpen {
				ui.Box(c).Absolute().Top(3).Right(3).Size(6, 6).Radius(3).
					Background(tk.inks.Accent).PassThrough()
			}
		})
		if e.baseImg != nil && !e.pluginsPageOpen {
			if appleIconBtn(c, tk, icons.CaptureArea, "区域截图", FormatHotkeyTooltip("区域截图", e.app.Hotkey(HotkeyArea)), false) {
				e.app.StartAreaCapture(true)
			}
			if appleIconBtn(c, tk, icons.LongCapture, "长截图", FormatHotkeyTooltip("滚动长截图", e.app.Hotkey(HotkeyLong)), false) {
				e.app.StartLongCapture(true)
			}
			if appleIconBtn(c, tk, icons.CaptureScreen, "全屏截图", FormatHotkeyTooltip("全屏截图", e.app.Hotkey(HotkeyFull)), false) {
				e.app.CaptureFullscreen(true)
			}
		}
		if countdown > 0 {
			ui.Row(c).Height(26).Padding(0, 8, 0, 8).Radius(13).
				Background(ui.Hex("#FF9500").Alpha(0.20)).AlignItems(ui.Center).Children(func() {
				ui.Textf(c, "%d 秒…", countdown).FontSize(11.5).FontWeight(700).TextColor(ui.Hex("#FF9500")).
					ContentTransition(glasswork.ContentNumericDown)
			})
		} else if e.baseImg != nil && !e.pluginsPageOpen && appleIconBtn(c, tk, icons.CaptureDelay, "延时截图", FormatHotkeyTooltip("延时 3 秒截图", e.app.Hotkey(HotkeyDelay)), false) {
			e.app.StartDelayedCapture(3)
		}
	})

	// Top-Right Glasswork Liquid Glass Capsule (when editing an image)
	if e.baseImg != nil && !e.pluginsPageOpen {
		rightCap := ui.Row(c.Key("studio-top-right")).
			Absolute().Top(topY).Right(rightX).Height(40).
			Padding(4, 6, 4, 8).Gap(4).
			Radius(20).
			Material(tk.glass).
			AlignItems(ui.Center).
			Transition(glasswork.PanelTransition(10, 0))
		rightCap.Clicked()
		rightCap.Children(func() {
			if appleIconBtnDisabled(c, tk, icons.Undo, "撤销", "撤销 (Ctrl+Z)", len(e.undoStack) == 0) {
				e.undo()
			}
			if appleIconBtnDisabled(c, tk, icons.Redo, "重做", "重做 (Ctrl+Y)", len(e.redoStack) == 0) {
				e.redo()
			}
			appleGlassDivider(c, tk)

			ocrTip := FormatHotkeyTooltip("提取文字", e.app.OCRShortcut())
			if e.app.OCRAutoCopy() {
				ocrTip += " · 识别后自动复制（Alt+点击原位选字）"
			}
			if appleIconBtn(c, tk, icons.OCR, "提取文字", ocrTip, e.liveOCR.Active) {
				e.liveOCRSkipAutoCopy = c.Modifiers()&ui.Alt != 0
				e.toggleLiveOCR()
			}
			if appleIconBtn(c, tk, icons.Pin, "贴图", FormatHotkeyTooltip("贴图到桌面", e.app.LocalShortcut(LocalActionPin)), false) {
				e.pinComposite()
			}
			if appleIconBtn(c, tk, icons.Save, "保存", "保存 (Ctrl+S)", false) {
				e.saveComposite()
			}
			if e.app != nil && e.app.HasOverlayPlugins() {
				if appleIconBtn(c, tk, icons.Plugin, "插件", "运行已启用的扩展插件", e.pluginMenuOpen) {
					e.pluginMenuOpen = !e.pluginMenuOpen
					if e.pluginMenuOpen {
						e.exitLiveOCR()
					}
				}
			}

			if glassCTABtn(c, "studio-copy-btn", "复制", "复制", "复制成品图到剪贴板 (Ctrl+C)", icons.Copy.Idle, 30, 15.5, 12.5, 14, 11, 5, 2, tk.inks, false) {
				e.copyComposite()
			}
		})
	}
}

func (e *EditorState) renderAppleHomeStage(c *ui.Context, tk appleTokens) {
	e.app.mu.Lock()
	recent := append([]HistoryEntry(nil), e.app.history...)
	e.app.mu.Unlock()

	// Gallery-grade Apple Tahoe optical Home stage: serene architectural light field,
	// whisper-quiet viewfinder reticle geometry, focal sapphire CTA, and clean action capsule.
	ui.Column(c).Absolute().Fill().Center().Padding(40).Gap(22).Draw(func(pt *ui.Painter, r ui.Rect) {
		drawAppleMeshWallpaper(pt, r, tk.dark)
		drawHomeOpticalReticle(pt, r, tk.dark)
	}).Children(func() {
		ui.Column(c).AlignItems(ui.Center).Gap(12).Children(func() {
			if e.brandBmp != nil {
				ui.Box(c).Size(84, 84).Center().Draw(func(pt *ui.Painter, r ui.Rect) {
					sr := ui.Rect{X: r.X + 3, Y: r.Y + 3, W: r.W - 6, H: r.H - 6}
					if tk.dark {
						pt.Shadow(sr, 19, 0, 16, 36, 0, ui.RGBA(0, 0, 0, 0.72))
						pt.Shadow(sr, 19, 0, 3, 10, 0, ui.RGBA(0, 0, 0, 0.45))
					} else {
						pt.Shadow(sr, 19, 0, 14, 30, 0, ui.RGBA(20, 19, 16, 0.22))
						pt.Shadow(sr, 19, 0, 3, 9, 0, ui.RGBA(20, 19, 16, 0.12))
					}
					pt.Image(e.brandBmp, r, ui.Contain)
				})
			}
			ui.Text(c, "Koma").FontSize(36).FontWeight(700).LetterSpacing(-1.15).TextColor(tk.textPrimary)
		})

		// High-Contrast Architectural Primary CTA (Machined Obsidian on Light / Luminous Ceramic Ivory on Dark)
		homeCTABg := ui.Hex("#151517")
		homeCTAFg := ui.Hex("#FFFFFF")
		homeKeyBg := ui.RGBA(255, 255, 255, 0.14)
		homeKeyBorder := ui.RGBA(255, 255, 255, 0.22)
		if tk.dark {
			homeCTABg = ui.Hex("#F4F3EE")
			homeCTAFg = ui.Hex("#121214")
			homeKeyBg = ui.RGBA(18, 18, 20, 0.10)
			homeKeyBorder = ui.RGBA(18, 18, 20, 0.16)
		}
		primaryCTA := ui.Row(c.Key("home-primary-cta")).
			Height(48).Padding(0, 18, 0, 20).Gap(10).
			Radius(24).AlignItems(ui.Center).
			Role(ui.RoleButton).Label("区域截图").
			Material(glasswork.Tinted(homeCTABg)).
			Cursor(ui.CursorPointer)
		glasswork.ApplyLiquidButton(primaryCTA, glasswork.PrimaryButtonOpts())
		primaryCTA.Children(func() {
			ui.Icon(c, icons.CaptureArea.Active).Size(20, 20).TextColor(homeCTAFg)
			ui.Text(c, "区域截图").FontSize(15).FontWeight(600).LetterSpacing(-0.15).TextColor(homeCTAFg).SingleLine()
			if hkArea := e.app.Hotkey(HotkeyArea); hkArea != "" {
				ui.Row(c).Height(22).Padding(0, 8, 0, 8).Radius(7).
					Background(homeKeyBg).
					Border(1, homeKeyBorder).
					AlignItems(ui.Center).Children(func() {
					ui.Text(c, FormatHotkeyDisplay(hkArea)).FontSize(11).FontWeight(600).LetterSpacing(0.2).TextColor(homeCTAFg.Alpha(0.92)).SingleLine()
				})
			}
		})
		if primaryCTA.Clicked() {
			e.app.StartAreaCapture(true)
		}

		// Compact Secondary Glasswork Action Capsule (essential capture & open actions only)
		ui.Row(c).
			Height(44).Padding(5, 8, 5, 8).Gap(3).
			Radius(22).
			Material(tk.glass).
			AlignItems(ui.Center).
			Children(func() {
				if appleDockPillBtn(c, tk, icons.LongCapture, "长截图") {
					e.app.StartLongCapture(true)
				}
				if appleDockPillBtn(c, tk, icons.OCR, "文字识别") {
					e.app.StartOCRCapture(true)
				}
				if appleDockPillBtn(c, tk, icons.CaptureScreen, "全屏") {
					e.app.CaptureFullscreen(true)
				}
				if appleDockPillBtn(c, tk, icons.CaptureDelay, "3s 延时") {
					e.app.StartDelayedCapture(3)
				}
				appleGlassDivider(c, tk)
				if appleDockPillBtn(c, tk, icons.ClipboardIn, "粘贴") {
					e.app.PasteFromClipboard()
				}
				if appleDockPillBtn(c, tk, icons.FolderOpen, "打开") {
					e.app.OpenImageFromDisk()
				}
			})

		if len(recent) > 0 {
			limit := min(4, len(recent))
			ui.Row(c).Gap(14).Margin(10, 0, 0, 0).AlignItems(ui.Center).Children(func() {
				for i := 0; i < limit; i++ {
					it := recent[i]
					tip := fmt.Sprintf("%s · %d×%d", it.Title, it.Width, it.Height)
					card := ui.Column(c.Key(it.ID)).
						Width(156).Padding(6).Gap(5).Radius(16).
						Role(ui.RoleButton).Label(tip).Tooltip(tip).
						Material(tk.glass).Cursor(ui.CursorPointer).
						Transition(glasswork.StaggeredEnterTransition(i))
					hov := card.Hovered()
					if hov {
						card.Border(1, tk.accent.Alpha(0.65))
					}
					glasswork.ApplyLiquidButton(card, glasswork.CardHoverOpts())
					actionClicked := false
					card.Children(func() {
						e.renderHistoryThumb(c, tk, it, 88, 10)
						ui.Row(c).Height(20).Padding(0, 4, 0, 4).Gap(3).AlignItems(ui.Center).Children(func() {
							ui.Textf(c, "%d × %d", it.Width, it.Height).FontSize(10.5).FontWeight(600).TextColor(tk.textSecondary).Grow(1)
							if hov {
								if appleMiniBtn(c, tk, icons.Copy, "复制") {
									actionClicked = true
									if len(it.PNG) > 0 {
										_ = e.app.writeClipboardImage(it.PNG)
										e.SetToast(fmt.Sprintf("已复制 %d × %d 到剪贴板", it.Width, it.Height))
									}
								}
								if appleMiniBtn(c, tk, icons.Pin, "贴图") {
									actionClicked = true
									if img := it.DecodeImage(); img != nil {
										e.app.OpenPinWithPNG(img, it.PNG, 0, 0, 0)
									}
								}
							} else {
								ui.Text(c, it.CapturedAt.Format("15:04")).FontSize(10.5).TextColor(tk.textTertiary)
							}
						})
					})
					if card.Clicked() && !actionClicked {
						if img := it.DecodeImage(); img != nil {
							e.loadOwnedImage(img, it.PNG, it.Title)
						}
					}
				}
			})
		}
	})
}

func (e *EditorState) renderHistoryThumb(c *ui.Context, tk appleTokens, it HistoryEntry, h, rad float32) {
	if it.Thumb == nil && !it.thumbFailed {
		e.app.RequestHistoryThumb(it.ID)
	}
	ui.Box(c).Height(h).Radius(rad).Background(tk.canvasBg).Center().Children(func() {
		if it.Thumb != nil {
			ui.Image(c, it.Thumb).Fill().Fit(ui.Contain).Radius(rad)
		}
	})
}

func drawOpticalBackdrop(pt *ui.Painter, r ui.Rect, dark, isStudio bool) {
	if pt.Preferences().ReduceTransparency {
		flat := ui.Hex("#F0F2F5")
		if isStudio {
			flat = ui.Hex("#ECECEF")
			if dark {
				flat = ui.Hex("#0E0E10")
			}
		} else if dark {
			flat = ui.Hex("#0D0D0E")
		}
		pt.Fill(r, flat, 0)
		return
	}
	v := tahoeValsPool.Get().(*shader.Values)
	defer tahoeValsPool.Put(v)
	if dark {
		v.Float(uTahoeIsDark, 1.0)
	} else {
		v.Float(uTahoeIsDark, 0.0)
	}
	if isStudio {
		v.Float(uTahoeIsStudio, 1.0)
	} else {
		v.Float(uTahoeIsStudio, 0.0)
	}
	tahoeOpticalBackdropShader.Draw(pt, r, shader.Options{Values: v})
}

func drawAppleMeshWallpaper(pt *ui.Painter, r ui.Rect, dark bool) {
	drawOpticalBackdrop(pt, r, dark, false)
}

func drawStudioCanvasBackdrop(pt *ui.Painter, r ui.Rect, dark bool) {
	drawOpticalBackdrop(pt, r, dark, true)
}

// drawHomeOpticalReticle draws Leica-inspired precision rangefinder viewfinder geometry:
// razor-sharp architectural corner crop brackets, calibrated vernier millimeter ticks along
// cardinal axes, etched optical aperture circles, and a single 5px Leica Vermilion tally dot.
func drawHomeOpticalReticle(pt *ui.Painter, r ui.Rect, dark bool) {
	if r.W < 480 || r.H < 360 {
		return
	}
	cx := r.X + r.W*0.5
	cy := r.Y + r.H*0.5

	ringCol := ui.RGBA(20, 19, 16, 0.065)
	bracketCol := ui.RGBA(20, 19, 16, 0.18)
	tickMajor := ui.RGBA(20, 19, 16, 0.22)
	tickMinor := ui.RGBA(20, 19, 16, 0.095)
	tallyCol := glasswork.KindLight.Inks().Accent
	if dark {
		ringCol = ui.RGBA(255, 255, 255, 0.065)
		bracketCol = ui.RGBA(255, 255, 255, 0.22)
		tickMajor = ui.RGBA(255, 255, 255, 0.26)
		tickMinor = ui.RGBA(255, 255, 255, 0.11)
		tallyCol = glasswork.KindDark.Inks().Accent
	}

	// Concentric precision optical aperture rings
	for _, rad := range []float32{176, 260} {
		rr := ui.Rect{X: cx - rad, Y: cy - rad, W: rad * 2, H: rad * 2}
		pt.Stroke(rr, ringCol, rad, 1)
	}

	// Hard-edged architectural Leica viewfinder framing brackets
	fw := min(r.W-140, float32(680))
	fh := min(r.H-140, float32(420))
	fx0, fy0 := cx-fw*0.5, cy-fh*0.5
	fx1, fy1 := cx+fw*0.5, cy+fh*0.5
	drawCornerBrackets(pt, fx0, fy0, fx1, fy1, 20, 3, 1.35, bracketCol)

	// Calibrated rangefinder vernier millimeter scale along cardinal points
	for _, s := range []float32{-36, -24, -12, 12, 24, 36} {
		pt.Line(cx+s, fy0-3, cx+s, fy0+3, 1.0, tickMinor)
		pt.Line(cx+s, fy1-3, cx+s, fy1+3, 1.0, tickMinor)
		pt.Line(fx0-3, cy+s, fx0+3, cy+s, 1.0, tickMinor)
		pt.Line(fx1-3, cy+s, fx1+3, cy+s, 1.0, tickMinor)
	}
	const tick float32 = 7
	pt.Line(cx, fy0-tick, cx, fy0+tick, 1.2, tickMajor)
	pt.Line(cx, fy1-tick, cx, fy1+tick, 1.2, tickMajor)
	pt.Line(fx0-tick, cy, fx0+tick, cy, 1.2, tickMajor)
	pt.Line(fx1-tick, cy, fx1+tick, cy, 1.2, tickMajor)

	// Signature 5px Leica Vermilion optical calibration dot seated at top-center reticle notch
	pt.Fill(ui.Rect{X: cx - 2.5, Y: fy0 - 15.5, W: 5, H: 5}, tallyCol, 2.5)
}

func (e *EditorState) hasContextualControls() bool {
	if e.liveOCR.Active || e.pluginMenuOpen {
		return true
	}
	switch e.tool {
	case canvas.ToolSelect:
		return len(e.annotations) > 0
	case canvas.ToolSpotlight:
		return false
	case canvas.ToolCrop:
		return e.hasCrop
	default:
		return true
	}
}

func (e *EditorState) renderFloatingBottomDock(c *ui.Context, tk appleTokens) {
	// Secondary Contextual Glasswork Pill — only appears when the active tool has actionable controls!
	if e.hasContextualControls() {
		ui.Row(c).
			Absolute().Bottom(70).Left(0).Right(0).
			Justify(ui.Center).PassThrough().
			Children(func() {
				sub := ui.Row(c.Key("studio-sub-pill")).
					Height(40).Padding(4, 16, 4, 16).Gap(10).
					Radius(20).
					Material(tk.glass).
					AlignItems(ui.Center).
					Transition(glasswork.MorphBarTransition(8))
				sub.Clicked()

				sub.Children(func() {
					if e.pluginMenuOpen && e.app != nil {
						pls := e.app.OverlayPlugins()
						if len(pls) == 0 {
							ui.Text(c, "暂无已启用的扩展插件").FontSize(11.5).TextColor(tk.textSecondary).SingleLine()
							return
						}
						for _, pl := range pls {
							btn := ui.Row(c.Key("studio-plug-"+pl.Manifest.ID)).
								Height(26).Padding(0, 10, 0, 9).Gap(5).Radius(13).
								AlignItems(ui.Center).Shrink(0).
								Role(ui.RoleButton).Label(pl.Manifest.Name).
								Cursor(ui.CursorPointer).Tooltip(pl.Manifest.Description)
							fg := tk.textPrimary
							if btn.Hovered() {
								btn.Background(tk.inks.AccentFill).Border(1, tk.inks.AccentBorder)
								fg = tk.inks.Accent
							} else {
								btn.Background(tk.hoverFill)
							}
							btn.Transition(ui.ElementTransition{Colors: true, Animation: &glasswork.AnimColorFade})
							glasswork.ApplyLiquidButton(btn, glasswork.CompactButtonOpts())
							btn.Children(func() {
								ui.Icon(c, icons.Plugin.For(btn.Hovered() || btn.Pressed())).Size(13.5, 13.5).TextColor(fg).Shrink(0)
								ui.Text(c, pl.Manifest.Name).FontSize(11.5).FontWeight(600).TextColor(fg).SingleLine().Shrink(0)
							})
							if btn.Clicked() {
								slot := plugin.SlotOverlayAction
								if pl.Manifest.HasSlot(plugin.SlotExportTarget) && !pl.Manifest.HasSlot(plugin.SlotOverlayAction) {
									slot = plugin.SlotExportTarget
								} else if pl.Manifest.HasSlot(plugin.SlotImageProcessor) && !pl.Manifest.HasSlot(plugin.SlotOverlayAction) {
									slot = plugin.SlotImageProcessor
								}
								e.runStudioPlugin(pl, slot)
								return
							}
						}
						return
					}
					if e.liveOCR.Active {
						renderLiveOCRSubControls(c, e.app, &e.liveOCR, tk.inks, liveOCRBarCallbacks{
							KeyPrefix: "studio-ocr",
							OnSwitchEngine: func(next ocr.Engine) {
								e.startLiveOCR(next, true)
							},
							OnOpenSettings: func() {
								e.OpenSettings()
							},
							OnCopy: func() {
								e.copyLiveOCRText()
							},
							OnOpenTextWindow: func() {
								e.openLiveOCRTextWindow()
							},
							OnRunPlugin: func(pl plugin.InstalledPlugin) {
								e.runStudioPlugin(pl, plugin.SlotLiveOCRAction)
							},
						})
						return
					}
					subTheme := subBarTheme{
						inks:           tk.inks,
						textPrimary:    tk.textPrimary,
						textSec:        tk.textSecondary,
						hoverFill:      tk.hoverFill,
						hairline:       tk.hairline,
						scopePrefix:    "studio",
						smartRedactAcc: e.app.LocalShortcut(LocalActionSmartRedact),
						chip: func(c *ui.Context, label string, active bool, scope string) bool {
							return appleSubChipScoped(c, tk, label, active, scope)
						},
						sep: func(c *ui.Context) { appleGlassDivider(c, tk) },
					}
					switch e.tool {
					case canvas.ToolSelect:
						if e.selectedAnn() != nil {
							if appleSubChip(c, tk, "复制", false) {
								e.duplicateSelectedAnn(16, 16)
							}
							if appleSubChip(c, tk, "删除", false) {
								e.deleteAnnotationAt(e.selectedIdx)
							}
						}
						if len(e.annotations) > 0 {
							if e.selectedAnn() != nil {
								appleGlassDivider(c, tk)
							}
							if appleSubChip(c, tk, "清空标注", false) {
								e.pushUndo()
								e.annotations = nil
								e.selectedIdx = -1
								e.rasterDirty = true
							}
						}

					case canvas.ToolPixelate, canvas.ToolBlur:
						e.renderMosaicControls(c, subTheme, 100, e.isRedactBusy(), func(_ canvas.MosaicStyle) {
							e.tool = canvas.ToolPixelate
						}, e.triggerSmartRedact)

					case canvas.ToolMeasure:
						e.renderColorDots(c, subTheme)
						appleGlassDivider(c, tk)
						ui.Slider(c, &e.measureSens, 10, 75).Width(110).Label("边缘灵敏度").Tooltip("边缘灵敏度").Shrink(0)
						ui.Textf(c, "%d", int(math.Round(e.measureSens))).
							FontSize(11.5).FontWeight(600).TextColor(tk.textPrimary).SingleLine().Shrink(0).
							ContentTransition(glasswork.ContentNumeric)

					case canvas.ToolCrop:
						w := int(math.Abs(float64(e.cropX1 - e.cropX0)))
						h := int(math.Abs(float64(e.cropY1 - e.cropY0)))
						ui.Textf(c, "%d × %d", w, h).
							FontSize(12).FontWeight(600).TextColor(tk.textPrimary).SingleLine().Shrink(0).
							ContentTransition(glasswork.ContentNumeric)
						if appleSubChip(c, tk, "裁剪", true) {
							e.applyCrop()
						}
						if appleSubChip(c, tk, "取消", false) {
							e.hasCrop = false
						}

					case canvas.ToolLoupe:
						e.renderLoupeControls(c, subTheme)

					case canvas.ToolText:
						e.renderTextControls(c, subTheme, 88)

					case canvas.ToolCounter:
						e.renderCounterControls(c, subTheme)

					default:
						e.renderColorDots(c, subTheme)
						appleGlassDivider(c, tk)
						e.renderStrokeDots(c, subTheme)
						e.renderShapeOptionChips(c, subTheme, e.tool)
					}
				})
			})
	}

	// Primary Floating Glasswork Liquid Glass Bottom Tool Dock
	ui.Row(c).
		Absolute().Bottom(16).Left(0).Right(0).
		Justify(ui.Center).PassThrough().
		Children(func() {
			dock := ui.Row(c.Key("studio-bottom-dock")).
				Height(46).Padding(5, 8, 5, 8).Gap(3).
				Radius(23).
				Material(tk.glass).
				AlignItems(ui.Center).
				Transition(glasswork.PanelTransition(0, 14))
			dock.Clicked()
			dock.Children(func() {
				for idx, item := range studioDockTools {
					if idx == 1 || idx == 9 || idx == 12 {
						appleGlassDivider(c, tk)
					}
					active := !e.liveOCR.Active && e.tool == item.tool
					tip := fmt.Sprintf("%s (%s)", item.tool.Name(), item.tool.Shortcut())
					if appleDockToolBtn(c, tk, item.ic, item.tool.Name(), tip, active) {
						e.selectTool(item.tool)
					}
				}
			})
		})
}

var studioDockTools = []struct {
	tool canvas.Tool
	ic   icons.IconPair
}{
	{canvas.ToolSelect, icons.Select},
	{canvas.ToolRect, icons.Rect},
	{canvas.ToolEllipse, icons.Ellipse},
	{canvas.ToolArrow, icons.Arrow},
	{canvas.ToolLine, icons.Line},
	{canvas.ToolPen, icons.Pen},
	{canvas.ToolHighlighter, icons.Highlighter},
	{canvas.ToolText, icons.Text},
	{canvas.ToolCounter, icons.Counter},
	{canvas.ToolPixelate, icons.Pixelate},
	{canvas.ToolSpotlight, icons.Spotlight},
	{canvas.ToolLoupe, icons.Loupe},
	{canvas.ToolMeasure, icons.Measure},
	{canvas.ToolCrop, icons.Crop},
}

func (e *EditorState) renderStudioLiveOCRSelectionPill(c *ui.Context, tk appleTokens) {
	if e.baseImg == nil {
		return
	}
	selPx, ok := e.liveOCR.SelectionBoundsPx()
	if !ok {
		return
	}
	viewW, viewH := c.Size()
	if viewW <= 0 || viewH <= 0 {
		return
	}
	selDip := ui.Rect{
		X: e.panX + float32(selPx.Min.X)*e.zoom,
		Y: e.panY + float32(selPx.Min.Y)*e.zoom,
		W: float32(selPx.Dx()) * e.zoom,
		H: float32(selPx.Dy()) * e.zoom,
	}
	avoid := []ui.Rect{
		{X: 0, Y: 0, W: viewW, H: 60},
		{X: 0, Y: viewH - 122, W: viewW, H: 122},
	}
	renderLiveOCRQuickCopyPill(
		c, "studio-ocr-copy-pill", selDip, viewW, viewH, avoid, tk.glass, tk.inks,
		e.liveOCR.SelectedText(), e.copyLiveOCRText, e.liveOCR.ClearSelection,
		liveOCRQuickPillActions{
			OnOpenURL: e.openLiveOCRURL,
			OnRedact:  e.redactLiveOCRSelection,
		},
	)
}

func (e *EditorState) renderFloatingCornerPills(c *ui.Context, tk appleTokens) {
	// Vertically centered with the 46px bottom dock (Bottom 16 + 23 = 39 -> Bottom 21 + 18 = 39)
	leftPill := ui.Row(c).
		Absolute().Bottom(21).Left(16).Height(36).
		Padding(0, 13, 0, 13).Gap(10).
		Radius(18).
		Material(tk.glass).
		AlignItems(ui.Center)
	leftPill.Clicked()
	leftPill.Children(func() {
		bw, bh := e.baseImg.Bounds().Dx(), e.baseImg.Bounds().Dy()
		ui.Textf(c, "%d × %d", bw, bh).FontSize(11.5).FontWeight(600).TextColor(tk.textSecondary).SingleLine()

		if e.hoverValid {
			hex := fmt.Sprintf("#%02X%02X%02X", e.hoverR, e.hoverG, e.hoverB)
			chip := ui.Row(c).Gap(5).Padding(2, 6, 2, 4).Radius(10).AlignItems(ui.Center).
				Role(ui.RoleButton).Label(hex).
				Cursor(ui.CursorPointer).Tooltip("点击复制 " + hex)
			if chip.Hovered() {
				chip.Background(tk.hoverFill)
			}
			chip.Children(func() {
				ui.Box(c).Size(10, 10).Radius(5).Background(ui.RGB(e.hoverR, e.hoverG, e.hoverB)).Border(1, tk.hairline)
				ui.Text(c, hex).FontSize(11).FontWeight(600).TextColor(tk.textPrimary).SingleLine()
			})
			if chip.Clicked() {
				mygo.Clipboard.WriteText(hex)
				e.SetToast("已复制色号 " + hex)
			}
		}
	})

	rightPill := ui.Row(c).
		Absolute().Bottom(21).Right(16).Height(36).
		Padding(0, 8, 0, 8).Gap(2).
		Radius(18).
		Material(tk.glass).
		AlignItems(ui.Center)
	rightPill.Clicked()
	rightPill.Children(func() {
		if appleMiniBtn(c, tk, icons.ZoomOut, "缩小") {
			e.zoomAround(e.lastViewW/2, e.lastViewH/2, 1.0/1.25)
		}
		zBtn := ui.Box(c).Padding(2, 6, 2, 6).Radius(8).
			Role(ui.RoleButton).Label("100%").
			Cursor(ui.CursorPointer).Tooltip("100% 原始尺寸 (Ctrl+1)")
		if zBtn.Hovered() {
			zBtn.Background(tk.hoverFill)
		}
		zBtn.Transition(ui.ElementTransition{Colors: true, Animation: &glasswork.AnimColorFade})
		glasswork.ApplyLiquidButton(zBtn, glasswork.CompactButtonOpts())
		zBtn.Children(func() {
			ui.Textf(c, "%d%%", int(math.Round(float64(e.zoom*100)))).
				FontSize(11).FontWeight(600).TextColor(tk.textPrimary).
				ContentTransition(glasswork.ContentNumeric)
		})
		if zBtn.Clicked() {
			e.resetZoomActual()
		}
		if appleMiniBtn(c, tk, icons.ZoomIn, "放大") {
			e.zoomAround(e.lastViewW/2, e.lastViewH/2, 1.25)
		}
		if appleMiniBtn(c, tk, icons.FitScreen, "适应窗口 (Ctrl+0)") {
			e.fitPending = true
		}
		appleGlassDivider(c, tk)
		e.renderThemeAndHelpBtns(c, tk)
	})
}

func (e *EditorState) renderHomeCornerControls(c *ui.Context, tk appleTokens) {
	pill := ui.Row(c).
		Absolute().Bottom(18).Right(18).Height(36).
		Padding(0, 8, 0, 8).Gap(4).
		Radius(18).
		Material(tk.glass).
		AlignItems(ui.Center)
	pill.Clicked()
	pill.Children(func() {
		e.renderThemeAndHelpBtns(c, tk)
	})
}

func (e *EditorState) renderThemeAndHelpBtns(c *ui.Context, tk appleTokens) {
	themeIcon := icons.Moon.Active
	themeTip := "切换深色石墨外观"
	if e.app.IsDarkMode() {
		themeIcon = icons.Sun.Active
		themeTip = "切换浅色瓷白外观"
	}
	themeBtn := ui.Box(c.Key("theme-toggle-btn")).Size(24, 24).Center().Radius(12).
		Role(ui.RoleButton).Label(themeTip).
		Cursor(ui.CursorPointer).Tooltip(themeTip)
	col := tk.textSecondary
	if themeBtn.Hovered() {
		themeBtn.Background(tk.hoverFill)
		col = tk.textPrimary
	}
	themeBtn.Transition(ui.ElementTransition{Colors: true, Animation: &glasswork.AnimColorFade})
	glasswork.ApplyLiquidButton(themeBtn, glasswork.CompactButtonOpts())
	themeBtn.Children(func() {
		ui.Icon(c, themeIcon).Size(15.5, 15.5).TextColor(col).ContentTransition(glasswork.ContentIcon)
	})
	if themeBtn.Clicked() {
		e.app.ToggleDarkMode()
	}
	availUpdate := e.app.AvailableUpdate()
	settingsTip := "设置 (Ctrl+,)"
	if availUpdate != "" {
		settingsTip = fmt.Sprintf("设置 · 发现新版本 v%s (Ctrl+,)", availUpdate)
	}
	settingsGeneralActive := e.settingsOpen && e.settingsTab == settingsTabGeneral
	settingsBtn := ui.Box(c.Key("settings-toggle-btn")).Size(24, 24).Center().Radius(12).
		Role(ui.RoleButton).Label("设置").
		Cursor(ui.CursorPointer).Tooltip(settingsTip)
	sCol := tk.textSecondary
	if settingsGeneralActive {
		settingsBtn.Background(tk.inks.AccentFill).Border(1, tk.inks.AccentBorder)
		sCol = tk.inks.Accent
	} else if settingsBtn.Hovered() {
		settingsBtn.Background(tk.hoverFill)
		sCol = tk.textPrimary
	}
	settingsBtn.Transition(ui.ElementTransition{Colors: true, Animation: &glasswork.AnimColorFade})
	glasswork.ApplyLiquidButton(settingsBtn, glasswork.CompactButtonOpts())
	sGlyph := icons.Settings.For(settingsGeneralActive || settingsBtn.Hovered() || settingsBtn.Pressed())
	settingsBtn.Children(func() {
		ui.Icon(c, sGlyph).Size(15, 15).TextColor(sCol).ContentTransition(glasswork.ContentIcon)
		if availUpdate != "" && !e.settingsOpen {
			ui.Box(c).Absolute().Top(2).Right(2).Size(6, 6).Radius(3).
				Background(tk.accent).PassThrough()
		}
	})
	if settingsBtn.Clicked() {
		if settingsGeneralActive {
			e.CloseSettings()
		} else {
			e.OpenSettingsTab(settingsTabGeneral)
		}
	}

	shortcutsActive := e.settingsOpen && e.settingsTab == settingsTabShortcuts
	helpBtn := ui.Box(c.Key("shortcuts-toggle-btn")).Size(24, 24).Center().Radius(12).
		Role(ui.RoleButton).Label("快捷键").
		Cursor(ui.CursorPointer).Tooltip("快捷键 (F1)")
	hCol := tk.textSecondary
	if shortcutsActive {
		helpBtn.Background(tk.inks.AccentFill).Border(1, tk.inks.AccentBorder)
		hCol = tk.inks.Accent
	} else if helpBtn.Hovered() {
		helpBtn.Background(tk.hoverFill)
		hCol = tk.textPrimary
	}
	helpBtn.Transition(ui.ElementTransition{Colors: true, Animation: &glasswork.AnimColorFade})
	glasswork.ApplyLiquidButton(helpBtn, glasswork.CompactButtonOpts())
	hGlyph := icons.Help.For(shortcutsActive || helpBtn.Hovered() || helpBtn.Pressed())
	helpBtn.Children(func() {
		ui.Icon(c, hGlyph).Size(15, 15).TextColor(hCol).ContentTransition(glasswork.ContentIcon)
	})
	if helpBtn.Clicked() {
		if shortcutsActive {
			e.CloseSettings()
		} else {
			e.OpenSettingsTab(settingsTabShortcuts)
		}
	}
}

func (e *EditorState) renderFloatingHistoryDrawer(c *ui.Context, tk appleTokens) {
	e.app.mu.Lock()
	items := append([]HistoryEntry(nil), e.app.history...)
	e.app.mu.Unlock()

	drawer := ui.Column(c.Key("history-drawer")).
		Absolute().Top(62).Bottom(68).Left(14).Width(252).
		Padding(12).Gap(10).Radius(24).
		Material(glasswork.Card(tk.glass.Kind)).
		Transition(glasswork.PanelTransition(-24, 0))
	drawer.Clicked()

	drawer.Children(func() {
		ui.Row(c).Padding(2, 4, 2, 6).Gap(6).AlignItems(ui.Center).Children(func() {
			ui.Text(c, "历史").FontSize(13.5).FontWeight(700).TextColor(tk.textPrimary)
			if len(items) > 0 {
				ui.Box(c).Padding(1, 7, 1, 7).Radius(8).
					Background(tk.inks.AccentFill).Children(func() {
					ui.Textf(c, "%d", len(items)).FontSize(11).FontWeight(700).TextColor(tk.inks.Accent).SingleLine()
				})
			}
			ui.Box(c).Grow(1)
			if appleMiniBtn(c, tk, icons.Close, "关闭") {
				e.historyOpen = false
			}
		})
		if len(items) == 0 {
			ui.Column(c).Grow(1).Center().Children(func() {
				ui.Icon(c, icons.History.Idle).Size(28, 28).TextColor(tk.textTertiary)
			})
			return
		}
		ui.Scroll(c.Key("apple-history-scroll")).Grow(1).Gap(8).Children(func() {
			for idx, item := range items {
				it := item
				tip := fmt.Sprintf("%s · %d×%d · %s", it.Title, it.Width, it.Height, it.CapturedAt.Format("15:04:05"))
				card := ui.Column(c.Key(it.ID)).
					Padding(6).Gap(5).Radius(14).
					Role(ui.RoleButton).Label(tip).Tooltip(tip).
					Background(tk.groupBg).Border(1, tk.groupBorder).
					Cursor(ui.CursorPointer).
					Transition(glasswork.StaggeredEnterTransition(idx))
				hov := card.Hovered()
				if hov {
					card.Border(1, tk.accent.Alpha(0.72))
				}
				glasswork.ApplyLiquidButton(card, glasswork.CardHoverOpts())
				actionClicked := false
				card.Children(func() {
					e.renderHistoryThumb(c, tk, it, 96, 9)
					ui.Row(c).Height(22).Padding(0, 3, 0, 3).AlignItems(ui.Center).Gap(4).Children(func() {
						ui.Textf(c, "%d×%d · %s", it.Width, it.Height, it.CapturedAt.Format("15:04")).
							FontSize(10.5).FontWeight(500).TextColor(tk.textSecondary).Grow(1)
						if hov {
							if appleMiniBtn(c, tk, icons.Copy, "复制") {
								actionClicked = true
								if len(it.PNG) > 0 {
									_ = e.app.writeClipboardImage(it.PNG)
									e.SetToast(fmt.Sprintf("已复制 %d × %d 到剪贴板", it.Width, it.Height))
								}
							}
							if appleMiniBtn(c, tk, icons.Pin, "贴图") {
								actionClicked = true
								if img := it.DecodeImage(); img != nil {
									e.app.OpenPinWithPNG(img, it.PNG, 0, 0, 0)
								}
							}
							if appleMiniBtn(c, tk, icons.Trash, "移除") {
								actionClicked = true
								e.app.DeleteHistoryEntry(it.ID)
							}
						}
					})
				})
				if card.Clicked() && !actionClicked {
					if img := it.DecodeImage(); img != nil {
						e.loadOwnedImage(img, it.PNG, it.Title)
					}
				}
			}
		})
	})
}

func appleGlassDivider(c *ui.Context, tk appleTokens) {
	ui.Box(c).Size(1, 18).Background(tk.hairline).Margin(0, 3, 0, 3)
}

func appleCircleBtn(c *ui.Context, tk appleTokens, size, iconSize float32, ic icons.IconPair, label, tip string, active, hoverBold bool, lensScope string) bool {
	rad := size / 2
	btn := ui.Box(c).Size(size, size).Center().Radius(rad).
		Role(ui.RoleButton).Label(label).
		Cursor(ui.CursorPointer).Tooltip(tip)
	hov := btn.Hovered()
	col := tk.textSecondary
	if active {
		if lensScope == "" {
			btn.Background(tk.inks.AccentFill).Border(1, tk.inks.AccentBorder)
		}
		col = tk.inks.Accent
	} else if hov {
		btn.Background(tk.hoverFill)
		col = tk.textPrimary
	}
	btn.Transition(ui.ElementTransition{Colors: true, Animation: &glasswork.AnimColorFade})
	glasswork.ApplyLiquidButton(btn, glasswork.CompactButtonOpts())
	bold := active || btn.Pressed() || (hoverBold && hov)
	btn.Children(func() {
		if active && lensScope != "" {
			glasswork.SlidingAccentLens(c, lensScope, rad, tk.inks.AccentFill, tk.inks.AccentBorder)
		}
		ui.Icon(c, ic.For(bold)).Size(iconSize, iconSize).TextColor(col).ContentTransition(glasswork.ContentIcon)
	})
	return btn.Clicked()
}

func appleIconBtn(c *ui.Context, tk appleTokens, ic icons.IconPair, label, tip string, active bool) bool {
	return appleCircleBtn(c, tk, 30, 17, ic, label, tip, active, false, "")
}

func appleIconBtnDisabled(c *ui.Context, tk appleTokens, ic icons.IconPair, label, tip string, disabled bool) bool {
	if disabled {
		op := float32(0.42)
		if tk.dark {
			op = 0.36
		}
		ui.Box(c).Size(30, 30).Center().Radius(15).Opacity(op).Tooltip(tip).Children(func() {
			ui.Icon(c, ic.Idle).Size(16.5, 16.5).TextColor(tk.textSecondary)
		})
		return false
	}
	return appleIconBtn(c, tk, ic, label, tip, false)
}

func appleDockToolBtn(c *ui.Context, tk appleTokens, ic icons.IconPair, label, tip string, active bool) bool {
	return appleCircleBtn(c, tk, 34, 17.5, ic, label, tip, active, false, "studio-tool")
}

func appleMiniBtn(c *ui.Context, tk appleTokens, ic icons.IconPair, tip string) bool {
	return appleCircleBtn(c, tk, 24, 15, ic, tip, tip, false, true, "")
}

func appleDockPillBtn(c *ui.Context, tk appleTokens, ic icons.IconPair, label string) bool {
	btn := ui.Row(c).Height(32).Padding(0, 12, 0, 10).Gap(6).Radius(16).AlignItems(ui.Center).
		Role(ui.RoleButton).Label(label).Cursor(ui.CursorPointer)
	hov := btn.Hovered()
	col := tk.textSecondary
	if hov {
		btn.Background(tk.hoverFill)
		col = tk.textPrimary
	}
	btn.Transition(ui.ElementTransition{Colors: true, Animation: &glasswork.AnimColorFade})
	glasswork.ApplyLiquidButton(btn, glasswork.CompactButtonOpts())
	glyph := ic.For(hov || btn.Pressed())
	btn.Children(func() {
		ui.Icon(c, glyph).Size(16.5, 16.5).TextColor(col).ContentTransition(glasswork.ContentIcon)
		ui.Text(c, label).FontSize(12.5).FontWeight(500).TextColor(tk.textPrimary)
	})
	return btn.Clicked()
}

func appleSubChip(c *ui.Context, tk appleTokens, label string, active bool) bool {
	return appleSubChipScoped(c, tk, label, active, "")
}

func appleSubChipScoped(c *ui.Context, tk appleTokens, label string, active bool, lensScope string) bool {
	btn := ui.Row(c).Height(24).Padding(0, 10, 0, 10).Radius(12).AlignItems(ui.Center).Shrink(0).
		Role(ui.RoleButton).Label(label).Cursor(ui.CursorPointer)
	fg := tk.textSecondary
	if active {
		if lensScope == "" {
			btn.Background(tk.inks.AccentFill).Border(1, tk.inks.AccentBorder)
		}
		fg = tk.inks.Accent
	} else if btn.Hovered() {
		btn.Background(tk.hoverFill)
		fg = tk.textPrimary
	}
	btn.Transition(ui.ElementTransition{Colors: true, Animation: &glasswork.AnimColorFade})
	glasswork.ApplyLiquidButton(btn, glasswork.CompactButtonOpts())
	btn.Children(func() {
		if active && lensScope != "" {
			glasswork.SlidingAccentLens(c, lensScope, 12, tk.inks.AccentFill, tk.inks.AccentBorder)
		}
		ui.Text(c, label).FontSize(11.5).FontWeight(600).TextColor(fg).SingleLine()
	})
	return btn.Clicked()
}

func appleHelpRow(c *ui.Context, tk appleTokens, key, desc string) {
	keyBg := ui.RGBA(15, 23, 42, 0.055)
	keyBorder := ui.RGBA(15, 23, 42, 0.11)
	if tk.dark {
		keyBg = ui.RGBA(255, 255, 255, 0.09)
		keyBorder = ui.RGBA(255, 255, 255, 0.14)
	}
	ui.Row(c).Height(34).Padding(0, 12, 0, 12).AlignItems(ui.Center).Gap(10).Children(func() {
		ui.Text(c, desc).FontSize(12.5).FontWeight(500).TextColor(tk.textPrimary).Grow(1).SingleLine()
		ui.Row(c).Height(22).Padding(0, 8, 0, 8).Radius(6).
			Background(keyBg).Border(1, keyBorder).AlignItems(ui.Center).Shrink(0).Children(func() {
			ui.Text(c, key).FontSize(11).FontWeight(600).TextColor(tk.textSecondary).SingleLine()
		})
	})
}
