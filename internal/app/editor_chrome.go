package app

import (
	"fmt"
	"math"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/shader"

	"koma/internal/canvas"
	"koma/internal/glasswork"
	"koma/internal/icons"
	"koma/internal/ocr"
	"koma/internal/translate"
)

// studioPopoverGlass returns a high-legibility frosted Liquid Glass surface for
// floating popovers, flyout submenus, and contact sheets that can overlap arbitrary
// dark or colorful screenshots while keeping typography WCAG-crisp.
func studioPopoverGlass(kind glasswork.Kind) glasswork.Surface {
	g := glasswork.Composer(kind)
	g.Density = 0.88
	g.Floor = 0.84
	g.Keep = 0.72
	g.Blur = 10.0
	return g
}

// tahoeOpticalBackdropShader renders Koma's optical light-field surfaces:
//   - Home (IsStudio=0): crisp diagonal architectural skylight beam cutting through
//     precision vertical cylindrical fluted crystal ribs, dissolving into bead-blasted
//     matte obsidian (Dark) or warm Kyoto museum alabaster (Light).
//   - Studio (IsStudio=1): pure color-accurate archival light-table with whisper-quiet
//     32px precision calibration hair-crosses (+) and subtle overhead gallery falloff,
//     free of competing grids so screenshots stay 100% the visual hero.
var tahoeOpticalBackdropShader = shader.MustCompile(`package main

var IsDark float   // 0 = Kyoto Archival Alabaster, 1 = Wetzlar Matte Obsidian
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

	// Fine bead-blasted anodized aluminum / archival washi micro-grain (eliminates banding)
	grain := (hash12(pos) - 0.5)

	if IsStudio > 0.5 {
		// Archival Inspection Light-Table: strictly neutral matte + whisper-quiet 32px optical "+" ticks
		cell := mod(pos, vec2(32.0, 32.0)) - vec2(16.0, 16.0)
		ax := abs(cell.x)
		ay := abs(cell.y)
		crossH := (1.0 - smoothstep(0.35, 1.0, ay)) * (1.0 - smoothstep(2.2, 3.0, ax))
		crossV := (1.0 - smoothstep(0.35, 1.0, ax)) * (1.0 - smoothstep(2.2, 3.0, ay))
		cross := max(crossH, crossV)
		// Quieter near center, softly breathing around the perimeter
		rad := length(p * vec2(0.75, 1.0))
		gridFade := 0.35 + 0.65*smoothstep(0.24, 0.92, rad)

		var col vec3
		if IsDark > 0.5 {
			col = mix(vec3(0.055, 0.055, 0.059), vec3(0.036, 0.036, 0.040), uv.y)
			spot := exp(-pow(length((uv-vec2(0.50, 0.44))*vec2(1.0, 1.25)), 2.0) * 1.45)
			col += vec3(0.016, 0.016, 0.018) * spot
			col += vec3(0.046, 0.046, 0.048) * cross * gridFade
		} else {
			col = mix(vec3(0.964, 0.963, 0.955), vec3(0.942, 0.940, 0.929), uv.y)
			spot := exp(-pow(length((uv-vec2(0.50, 0.42))*vec2(1.0, 1.25)), 2.0) * 1.5)
			col = mix(col, vec3(0.978, 0.977, 0.971), spot*0.36)
			col -= vec3(0.034, 0.033, 0.030) * cross * gridFade
		}
		col = clamp(col+vec3(grain*(0.9/255.0)), vec3(0.0), vec3(1.0))
		return vec4(col, 1.0)
	}

	// HOME STAGE: Architectural Diagonal Skylight Beam + Vertical Fluted Optical Glass Ribs
	diag := p.x*0.54 + p.y*0.84
	beamPrimary := smoothstep(-0.56, -0.44, diag) * (1.0 - smoothstep(0.14, 0.30, diag))
	beamSlave := smoothstep(0.38, 0.45, diag) * (1.0 - smoothstep(0.56, 0.68, diag))
	lightShaft := clamp(beamPrimary+beamSlave*0.58, 0.0, 1.0)

	const pitch = 22.0
	phase := fract(pos.x / pitch)
	nx := (phase - 0.5) * 2.0
	nz := sqrt(max(0.04, 1.0-nx*nx))
	fluteSpec := pow(clamp(nx*0.62+nz*0.78, 0.0, 1.0), 6.5)
	fluteBody := clamp(0.5+0.5*nx, 0.0, 1.0)
	seamDist := min(phase, 1.0-phase)
	fluteSeam := exp(-pow(seamDist*18.0, 2.0))
	fluteKnife := exp(-pow((phase-0.16)*15.0, 2.0))

	rad := length(p * vec2(0.74, 1.02))
	centerCalm := smoothstep(0.10, 0.44, length(p-vec2(0.0, -0.04)))
	fluteMask := lightShaft * (0.28 + 0.72*centerCalm)

	var col vec3
	if IsDark > 0.5 {
		col = mix(vec3(0.052, 0.052, 0.056), vec3(0.026, 0.026, 0.029), clamp(uv.y*1.05, 0.0, 1.0))
		col += vec3(0.042, 0.042, 0.044) * lightShaft
		col += vec3(0.068, 0.068, 0.072) * (fluteBody*0.42 + fluteSpec*0.65) * fluteMask
		col += vec3(0.135, 0.134, 0.136) * fluteKnife * fluteMask
		col *= 1.0 - fluteSeam*0.36*fluteMask
		col *= 0.88 + 0.12*smoothstep(1.25, 0.25, rad)
	} else {
		col = mix(vec3(0.958, 0.956, 0.946), vec3(0.916, 0.912, 0.896), clamp(uv.y*1.05, 0.0, 1.0))
		col = mix(col, vec3(0.990, 0.988, 0.982), lightShaft*0.58)
		col -= vec3(0.040, 0.038, 0.035) * (1.0-fluteBody) * fluteMask
		col = mix(col, vec3(1.0, 0.998, 0.994), clamp((fluteSpec*0.42+fluteKnife*0.65)*fluteMask, 0.0, 0.82))
		col -= vec3(0.050, 0.048, 0.044) * fluteSeam * fluteMask
	}

	col = clamp(col+vec3(grain*(1.25/255.0)), vec3(0.0), vec3(1.0))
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

// renderFloatingTopChrome renders Studio's calm, borderless 48px architectural header:
//   - Left: naked Koma mark, History trigger, and intent-revealed "+ 新建" capture menu
//   - Center (Studio): unboxed optical telemetry (dimensions + live pixel color swatch)
//   - Right: intentionally clear so editing/export never requires corner-to-corner sprints
func (e *EditorState) renderFloatingTopChrome(c *ui.Context, tk appleTokens) {
	tb := c.TitleBar()
	const topY float32 = 8
	leftX := tb.Left + 16

	e.app.mu.Lock()
	histCount := len(e.app.history)
	countdown := e.app.delayCountdown
	e.app.mu.Unlock()
	hasClickThroughPins := e.app.HasClickThroughPins()
	allPinsHidden := e.app.AllPinsHidden()

	// Top-Left: Borderless Identity, History & Intent-Driven Capture Trigger
	viewW, _ := c.Size()
	dw, _ := e.docSize()
	docLeft, docRight := e.panX, e.panX+float32(dw)*e.zoom
	topHeaderOverlap := e.baseImg != nil && e.panY < 46
	leftOverlap := topHeaderOverlap && docLeft < leftX+240 && docRight > leftX
	hudOverlapBg := ui.RGBA(248, 248, 246, 0.88)
	hudOverlapBorder := ui.RGBA(24, 24, 24, 0.10)
	if tk.dark {
		hudOverlapBg = ui.RGBA(18, 18, 22, 0.84)
		hudOverlapBorder = ui.RGBA(255, 255, 255, 0.12)
	}

	leftGroup := ui.Row(c.Key("studio-top-left")).
		Absolute().Top(topY).Left(leftX).Height(32).
		Padding(0, 6, 0, 4).Radius(16).
		Gap(4).AlignItems(ui.Center)
	if leftOverlap {
		leftGroup.Background(hudOverlapBg).Border(1, hudOverlapBorder)
	}
	leftGroup.Transition(ui.ElementTransition{Colors: true, Animation: &glasswork.AnimColorFade})
	leftGroup.Clicked()
	glasswork.WithTooltipGroup(c, leftGroup, "studio-top-left", func() {
		brand := ui.Row(c.Key("studio-brand")).
			Height(32).Gap(8).Padding(0, 8, 0, 4).Radius(8).
			AlignItems(ui.Center).
			Role(ui.RoleButton).Label("Koma 首页")
		if e.baseImg != nil {
			brand.Cursor(ui.CursorPointer)
			glasswork.AttachTooltip(c, brand, "返回首页")
			if brand.Hovered() {
				brand.Background(tk.hoverFill)
			}
			brand.Transition(ui.ElementTransition{Colors: true, Animation: &glasswork.AnimColorFade})
		}
		brand.Children(func() {
			if e.brandBmp != nil {
				ui.Image(c, e.brandBmp).Size(20, 20)
			}
			ui.Text(c, "Koma").FontSize(14).FontWeight(700).LetterSpacing(-0.3).TextColor(tk.textPrimary).SingleLine()
		})
		if brand.Clicked() && e.baseImg != nil {
			e.ClearDocument()
		}

		// History trigger (clean icon + tabular count, no nested badge box)
		histTip := primaryShortcutTip(fmt.Sprintf("历史截图 (%d)", histCount), "F")
		histBtn := ui.Row(c.Key("studio-history-btn")).
			Height(32).Padding(0, 8, 0, 8).Gap(4).Radius(8).
			AlignItems(ui.Center).
			Role(ui.RoleButton).Label("最近截图").
			Cursor(ui.CursorPointer)
		glasswork.AttachTooltip(c, histBtn, histTip)
		hFg := tk.textSecondary
		if e.historyOpen {
			histBtn.Background(tk.inks.AccentFill)
			hFg = tk.inks.Accent
		} else if histBtn.Hovered() {
			histBtn.Background(tk.hoverFill)
			hFg = tk.textPrimary
		}
		histBtn.Transition(ui.ElementTransition{Colors: true, Animation: &glasswork.AnimColorFade})
		glasswork.ApplyLiquidButton(histBtn, glasswork.CompactButtonOpts())
		histBtn.Children(func() {
			ui.Icon(c, icons.History.For(e.historyOpen || histBtn.Pressed())).Size(18, 18).TextColor(hFg).ContentTransition(glasswork.ContentIcon)
			if histCount > 0 {
				ui.Textf(c, "%d", histCount).FontSize(12).FontWeight(600).TextColor(hFg).SingleLine().
					ContentTransition(glasswork.ContentNumeric)
			}
		})
		if histBtn.Clicked() {
			e.historyOpen = !e.historyOpen
			if e.historyOpen {
				e.captureOpen = false
			}
		}

		// Studio-only intent-driven Capture Menu trigger ("新建") or active delay countdown
		if countdown > 0 {
			ui.Row(c.Key("studio-countdown")).Height(28).Padding(0, 12, 0, 12).Radius(14).
				Background(ui.Hex("#FF9500").Alpha(0.16)).AlignItems(ui.Center).Children(func() {
				ui.Textf(c, "%d 秒…", countdown).FontSize(12).FontWeight(600).TextColor(ui.Hex("#FF9500")).
					ContentTransition(glasswork.ContentNumericDown)
			})
		} else if e.baseImg != nil {
			capBtn := ui.Row(c.Key("studio-new-capture")).
				Bind(&e.captureBtnHandle).
				Height(32).Padding(0, 10, 0, 8).Gap(6).Radius(8).
				AlignItems(ui.Center).
				Role(ui.RoleButton).Label("新建截图").
				Cursor(ui.CursorPointer)
			glasswork.AttachTooltip(c, capBtn, FormatHotkeyTooltip("新建截图", e.app.Hotkey(HotkeyArea)))
			cFg := tk.textSecondary
			if e.captureOpen {
				capBtn.Background(tk.inks.AccentFill)
				cFg = tk.inks.Accent
			} else if capBtn.Hovered() {
				capBtn.Background(tk.hoverFill)
				cFg = tk.textPrimary
			}
			capBtn.Transition(ui.ElementTransition{Colors: true, Animation: &glasswork.AnimColorFade})
			glasswork.ApplyLiquidButton(capBtn, glasswork.CompactButtonOpts())
			capBtn.Children(func() {
				ui.Icon(c, icons.CaptureArea.For(e.captureOpen || capBtn.Pressed())).Size(16, 16).TextColor(cFg).ContentTransition(glasswork.ContentIcon)
				ui.Text(c, "新建").FontSize(12.5).FontWeight(500).TextColor(cFg).SingleLine()
			})
			if capBtn.Clicked() {
				e.captureOpen = !e.captureOpen
				if e.captureOpen {
					e.historyOpen = false
				}
			}
		}

		if hasClickThroughPins {
			pill := ui.Row(c.Key("studio-restore-clickthrough")).
				Height(28).Padding(0, 12, 0, 12).Radius(14).Margin(0, 0, 0, 4).
				AlignItems(ui.Center).Shrink(0).
				Background(ui.Hex("#FF9500").Alpha(0.16)).
				Role(ui.RoleButton).Label("关闭全部贴图鼠标穿透").
				Cursor(ui.CursorPointer)
			glasswork.AttachTooltip(c, pill, "恢复所有鼠标穿透贴图的点击交互")
			glasswork.ApplyLiquidButton(pill, glasswork.CompactButtonOpts())
			pill.Children(func() {
				ui.Text(c, "恢复穿透").FontSize(12).FontWeight(600).TextColor(ui.Hex("#FF9500")).SingleLine()
			})
			if pill.Clicked() {
				e.app.RestoreAllPinsClickThrough()
			}
		}
		if allPinsHidden {
			pill := ui.Row(c.Key("studio-show-pins")).
				Height(28).Padding(0, 12, 0, 12).Radius(14).Margin(0, 0, 0, 4).
				AlignItems(ui.Center).Shrink(0).
				Background(tk.inks.AccentFill).
				Role(ui.RoleButton).Label("显示全部贴图").
				Cursor(ui.CursorPointer)
			glasswork.AttachTooltip(c, pill, "重新显示所有已隐藏的桌面贴图")
			glasswork.ApplyLiquidButton(pill, glasswork.CompactButtonOpts())
			pill.Children(func() {
				ui.Text(c, "显示贴图").FontSize(12).FontWeight(600).TextColor(tk.inks.Accent).SingleLine()
			})
			if pill.Clicked() {
				e.app.SetAllPinsVisible(true)
			}
		}
	})

	// Top-Center (Studio only): Pure unboxed optical telemetry (dimensions + intent-revealed zoom + live pixel swatch)
	if e.baseImg != nil {
		if viewW >= 680 {
			centerOverlap := topHeaderOverlap && docRight > viewW*0.5-190 && docLeft < viewW*0.5+190
			ui.Row(c.Key("studio-doc-meta-wrap")).
				Absolute().Top(topY).Left(0).Right(0).Height(32).
				Justify(ui.Center).AlignItems(ui.Center).PassThrough().
				Children(func() {
					metaRow := ui.Row(c.Key("studio-doc-meta")).
						Height(32).Padding(0, 10, 0, 10).Radius(16).Gap(8).AlignItems(ui.Center)
					if centerOverlap {
						metaRow.Background(hudOverlapBg).Border(1, hudOverlapBorder)
					}
					metaRow.Transition(ui.ElementTransition{Colors: true, Animation: &glasswork.AnimColorFade})
					metaRow.Clicked()
					glasswork.WithTooltipGroup(c, metaRow, "studio-doc-meta", func() {
						bw, bh := e.baseImg.Bounds().Dx(), e.baseImg.Bounds().Dy()
						ui.Textf(c, "%d × %d", bw, bh).
							FontSize(12).FontWeight(500).TextColor(tk.textSecondary).SingleLine()

						// Intent-revealed Zoom Controls right beside dimensions in the wide-open top center
						zoomZone := ui.Row(c.Key("studio-zoom-zone")).Height(28).Gap(4).AlignItems(ui.Center)
						zoomExpanded, wake := e.zoomReveal.step(c.Now(), zoomZone.Hovered(), zoomIntentCloseDelay)
						if wake > 0 {
							c.After(wake + 12*time.Millisecond)
						}
						zoomZone.Children(func() {
							if zoomExpanded {
								if studioQuietMiniBtn(c, tk, icons.ZoomOut, "缩小") {
									e.zoomAroundCenter(1.0 / 1.25)
								}
							}
							zBtn := ui.Row(c.Key("studio-zoom-readout")).
								Height(24).Padding(0, 8, 0, 8).Radius(8).
								AlignItems(ui.Center).
								Role(ui.RoleButton).Label("100%").
								Cursor(ui.CursorPointer)
							glasswork.AttachTooltip(c, zBtn, primaryShortcutTip("100% 原始尺寸", "1"))
							zFg := tk.textSecondary
							if zBtn.Hovered() || zoomExpanded {
								zFg = tk.textPrimary
							}
							if zBtn.Hovered() {
								zBtn.Background(tk.hoverFill)
							}
							zBtn.Transition(ui.ElementTransition{Colors: true, Animation: &glasswork.AnimColorFade})
							glasswork.ApplyLiquidButton(zBtn, glasswork.CompactButtonOpts())
							zBtn.Children(func() {
								ui.Textf(c, "%d%%", int(math.Round(float64(e.zoom*100)))).
									FontSize(12).FontWeight(600).TextColor(zFg).SingleLine().
									ContentTransition(glasswork.ContentNumeric)
							})
							if zBtn.Clicked() {
								e.resetZoomActual()
							}
							if zoomExpanded {
								if studioQuietMiniBtn(c, tk, icons.ZoomIn, "放大") {
									e.zoomAroundCenter(1.25)
								}
								if studioQuietMiniBtn(c, tk, icons.FitScreen, primaryShortcutTip("适应窗口", "0")) {
									e.fitPending = true
								}
							}
						})

						if e.hoverValid {
							colStr := FormatPickedColor(e.hoverR, e.hoverG, e.hoverB, e.colorFmt)
							chip := ui.Row(c.Key("studio-live-color")).
								Height(24).Gap(6).Padding(0, 8, 0, 6).Radius(8).
								AlignItems(ui.Center).
								Role(ui.RoleButton).Label(colStr).
								Cursor(ui.CursorPointer).
								Tooltip("点击复制 " + colStr + "（右键切换 HEX / RGB / HSL）")
							if chip.Hovered() {
								chip.Background(tk.hoverFill)
							}
							chip.Children(func() {
								ui.Box(c).Size(10, 10).Radius(5).
									Background(ui.RGB(e.hoverR, e.hoverG, e.hoverB)).
									Border(1, tk.hairline)
								ui.Text(c, colStr).FontSize(12).FontWeight(600).TextColor(tk.textPrimary).SingleLine()
							})
							if chip.Clicked() {
								e.app.writeClipboardText(colStr)
								e.SetToastColor("已复制色值 "+colStr, ui.RGB(e.hoverR, e.hoverG, e.hoverB))
							}
							if chip.RightClicked() {
								e.colorFmt = (e.colorFmt + 1) % 3
							}
						}
					})
				})
		}
	}
}

// renderCaptureIntentPopover displays the secondary capture modes only when the user
// expresses intent by clicking "新建" in Studio's top-left header.
func (e *EditorState) renderCaptureIntentPopover(c *ui.Context, tk appleTokens) {
	tb := c.TitleBar()
	leftX := tb.Left + 116
	if b := e.captureBtnHandle.Bounds(c); b.W > 0 {
		leftX = b.X
	}

	pop := ui.Column(c.Key("studio-capture-popover")).
		Absolute().Top(48).Left(leftX).Width(240).
		Padding(8).Gap(4).Radius(16).
		Material(studioPopoverGlass(tk.glass.Kind)).
		Transition(glasswork.PanelTransition(0, -8))
	pop.Clicked()

	type capItem struct {
		key   string
		ic    icons.IconPair
		label string
		hk    string
		run   func()
	}
	items := []capItem{
		{"cap-area", icons.CaptureArea, "区域截图", e.app.Hotkey(HotkeyArea), func() { e.app.StartAreaCapture(true) }},
		{"cap-long", icons.LongCapture, "长截图", e.app.Hotkey(HotkeyLong), func() { e.app.StartLongCapture(true) }},
		{"cap-screen", icons.CaptureScreen, "全屏截图", e.app.Hotkey(HotkeyFull), func() { e.app.CaptureFullscreen(true) }},
		{"cap-delay", icons.CaptureDelay, "延时 3 秒", e.app.Hotkey(HotkeyDelay), func() { e.app.StartDelayedCapture(3) }},
	}

	pop.Children(func() {
		for _, it := range items {
			row := ui.Row(c.Key(it.key)).
				Height(32).Padding(0, 12, 0, 8).Gap(8).Radius(8).
				AlignItems(ui.Center).
				Role(ui.RoleButton).Label(it.label).
				Cursor(ui.CursorPointer)
			hov := row.Hovered()
			fg := tk.textPrimary
			icCol := tk.textSecondary
			if hov {
				row.Background(tk.hoverFill)
				icCol = tk.textPrimary
			}
			row.Transition(ui.ElementTransition{Colors: true, Animation: &glasswork.AnimColorFade})
			row.Children(func() {
				ui.Icon(c, it.ic.For(hov || row.Pressed())).Size(16, 16).TextColor(icCol).Shrink(0)
				ui.Text(c, it.label).FontSize(13).FontWeight(500).TextColor(fg).Grow(1).SingleLine()
				if it.hk != "" {
					ui.Text(c, FormatHotkeyDisplay(it.hk)).FontSize(11).FontWeight(500).TextColor(tk.textTertiary).SingleLine()
				}
			})
			if row.Clicked() {
				e.captureOpen = false
				it.run()
			}
		}
	})
}

// renderStudioCommandConsole renders Koma Studio's Single Gravity Center at Bottom Center:
//   - Row 1 (Bottom 16, 48px): Unified Precision Console with all 14 direct tools clearly visible
//     (zero hidden hover submenus!), Undo/Redo, OCR/Pin/Save, and the 10% sapphire Copy CTA.
//     Eliminates left -> bottom -> top-right diagonal pointer sprints while keeping every tool 1-click.
//   - Row 2 (Bottom 72, 40px): Calm, steady Contextual Property Ribbon directly above the tools.
func (e *EditorState) renderStudioCommandConsole(c *ui.Context, tk appleTokens) {
	viewW, _ := c.Size()
	compact := viewW > 0 && viewW < 920

	consoleH := float32(48)
	consolePadV := float32(8)
	consolePadL := float32(8)
	consolePadR := float32(10)
	consoleRad := float32(24)
	btnSize := float32(32)
	btnIcon := float32(17.5)
	itemGap := float32(2)
	sepMargin := float32(4)
	ctaH := float32(32)
	if compact {
		consoleH = 40
		consolePadV = 4
		consolePadL = 6
		consolePadR = 6
		consoleRad = 20
		btnSize = 26
		btnIcon = 15
		itemGap = 1
		sepMargin = 2
		ctaH = 28
	}

	// Row 1: Unified Precision Command Console (Bottom Center)
	ui.Row(c.Key("studio-command-console-wrap")).
		Absolute().Bottom(16).Left(0).Right(0).
		Justify(ui.Center).PassThrough().
		Children(func() {
			console := ui.Row(c.Key("studio-command-console")).
				Height(consoleH).Padding(consolePadV, consolePadR, consolePadV, consolePadL).
				Gap(itemGap).Radius(consoleRad).
				Material(tk.glass).
				AlignItems(ui.Center).
				Transition(glasswork.PanelTransition(0, 12))
			console.Clicked()

			glasswork.WithTooltipGroup(c, console, "studio-command-console", func() {
				// Cluster 1: All 14 direct tools — zero hidden submenus, clear hairline group dividers
				for _, item := range studioConsoleTools {
					if item.groupBreak {
						ui.Box(c).Size(1, 14).Background(tk.inks.Hairline).Margin(0, sepMargin, 0, sepMargin)
					}
					active := !e.liveOCR.Active && (e.tool == item.tool || (item.tool == canvas.ToolArrow && e.tool == canvas.ToolLine))
					ic := item.ic
					label := item.tool.Name()
					tip := fmt.Sprintf("%s (%s)", item.tool.Name(), item.tool.Shortcut())
					if item.tool == canvas.ToolArrow && e.tool == canvas.ToolLine {
						ic = icons.Line
						tip = "直线 (L) · 可在上方切换箭头"
					}
					if glassToolBtnSized(c, tk.inks, btnSize, btnIcon, ic, label, tip, active, false, "studio-tool-console") {
						e.toggleTool(item.tool)
					}
				}

				glassSep(c, tk.inks)

				// Cluster 2: Immediate Undo / Redo (zero trip to top-right!)
				if glassToolBtnSizedDisabled(c, tk.inks, btnSize, btnIcon-0.5, icons.Undo, "撤销", primaryShortcutTip("撤销", "Z"), len(e.undoStack) == 0) {
					e.undo()
				}
				if glassToolBtnSizedDisabled(c, tk.inks, btnSize, btnIcon-0.5, icons.Redo, "重做", "重做 ("+redoShortcutLabel+")", len(e.redoStack) == 0) {
					e.redo()
				}

				glassSep(c, tk.inks)

				// Cluster 3: Output & Finish (OCR / Translate / Pin / Save / 10% Sapphire Copy CTA)
				txActive := e.liveOCR.Active && (e.liveOCR.tx.Active || e.liveOCR.tx.PendingAfterOCR)
				ocrTip := FormatHotkeyTooltip("提取文字", e.app.LocalShortcut(LocalActionOCR))
				if e.app.OCRAutoCopy() {
					ocrTip += " · 自动复制（按住 " + altModLabel + " 点击留在画面选字）"
				}
				if glassToolBtnSized(c, tk.inks, btnSize, btnIcon-0.5, icons.OCR, "提取文字", ocrTip, e.liveOCR.Active && !txActive, false, "") {
					e.liveOCRSkipAutoCopy = c.Modifiers()&ui.Alt != 0
					e.toggleLiveOCR()
				}
				if glassToolBtnSized(c, tk.inks, btnSize, btnIcon-0.5, icons.Translate, "翻译", FormatHotkeyTooltip("截图翻译", e.app.LocalShortcut(LocalActionTranslate)), txActive, false, "") {
					e.toggleLiveTranslate()
				}
				if glassToolBtnSized(c, tk.inks, btnSize, btnIcon-0.5, icons.Pin, "贴图", FormatHotkeyTooltip("贴图到桌面", e.app.LocalShortcut(LocalActionPin)), false, false, "") {
					e.pinComposite()
				}
				if glassToolBtnSized(c, tk.inks, btnSize, btnIcon-0.5, icons.Save, "保存", primaryShortcutTip("保存", "S"), false, false, "") {
					e.saveComposite()
				}

				ui.Box(c).Size(4, 1)

				if glassCTABtn(c, "studio-copy-btn", "复制", "复制", primaryShortcutTip("复制图片到剪贴板", "C"), icons.Copy.Active, ctaH, 15.5, 12.5, 14, 12, 6, 0, tk.inks, compact) {
					e.copyComposite()
				}
			})
		})

	// Row 2 (Bottom 72): Calm, rock-steady Contextual Property Ribbon (zero hover interruption)
	subBottom := float32(16) + consoleH + 8
	e.renderStudioContextualRibbon(c, tk, subBottom)
}

// renderStudioSelectionQuickPill floats a whisper-light frosted action pill directly above
// the currently selected annotation on canvas (12px away from the pointer) so Clone & Delete
// require zero mouse travel down to the bottom console.
func (e *EditorState) renderStudioSelectionQuickPill(c *ui.Context, tk appleTokens) {
	ann := e.selectedAnn()
	if ann == nil || e.baseImg == nil {
		return
	}
	viewW, viewH := c.Size()
	if viewW <= 0 || viewH <= 0 {
		return
	}
	minX, minY, maxX, maxY := ann.Bounds()
	sx0 := e.panX + minX*e.zoom
	sy0 := e.panY + minY*e.zoom
	sx1 := e.panX + maxX*e.zoom
	sy1 := e.panY + maxY*e.zoom

	const pillW, pillH float32 = 64, 32
	px := clamp32((sx0+sx1)*0.5-pillW*0.5, 16, max(16, viewW-pillW-16))
	py := sy0 - pillH - 12
	if py < 56 {
		py = sy1 + 12
	}
	maxBottomY := viewH - 124 - pillH
	if py > maxBottomY {
		py = max(56, maxBottomY)
	}

	pill := ui.Row(c.Key("studio-selection-quick-pill")).
		Absolute().Left(px).Top(py).Height(pillH).
		Padding(4, 6, 4, 6).Gap(4).Radius(16).
		Material(studioPopoverGlass(tk.glass.Kind)).
		AlignItems(ui.Center).
		Transition(glasswork.ToolbarAppearTransition(4))
	pill.Clicked()
	glasswork.WithTooltipGroup(c, pill, "studio-selection-quick-pill", func() {
		if glassToolBtnSized(c, tk.inks, 24, 14.5, icons.Copy, "克隆", primaryShortcutTip("克隆选中标注", "D"), false, false, "") {
			e.duplicateSelectedAnn(16, 16)
		}
		if glassToolBtnSized(c, tk.inks, 24, 14.5, icons.Trash, "删除", "删除选中标注 ("+deleteKeyLabel+")", false, true, "") {
			e.deleteAnnotationAt(e.selectedIdx)
		}
	})
}

func (e *EditorState) renderAppleHomeStage(c *ui.Context, tk appleTokens) {
	e.app.mu.Lock()
	recent := append([]HistoryEntry(nil), e.app.history...)
	e.app.mu.Unlock()

	// Serene architectural Home stage on a strict 4px grid:
	// fluted skylight field, precision reticle, focal obsidian/ceramic CTA,
	// airy action ribbon, and borderless recent contact frames.
	ui.Column(c.Key("studio-home-stage")).Absolute().Fill().Center().Padding(40).Gap(24).Draw(func(pt *ui.Painter, r ui.Rect) {
		drawAppleMeshWallpaper(pt, r, tk.dark)
		drawHomeOpticalReticle(pt, r, tk.dark)
	}).Children(func() {
		ui.Column(c).AlignItems(ui.Center).Gap(12).Children(func() {
			if e.brandBmp != nil {
				ui.Box(c).Size(80, 80).Center().Draw(func(pt *ui.Painter, r ui.Rect) {
					sr := ui.Rect{X: r.X + 4, Y: r.Y + 4, W: r.W - 8, H: r.H - 8}
					if tk.dark {
						pt.Shadow(sr, 18, 0, 16, 36, 0, ui.RGBA(0, 0, 0, 0.68))
						pt.Shadow(sr, 18, 0, 2, 8, 0, ui.RGBA(0, 0, 0, 0.42))
					} else {
						pt.Shadow(sr, 18, 0, 12, 28, 0, ui.RGBA(24, 24, 24, 0.18))
						pt.Shadow(sr, 18, 0, 2, 8, 0, ui.RGBA(24, 24, 24, 0.10))
					}
					pt.Image(e.brandBmp, r, ui.Contain)
				})
			}
			ui.Text(c, "Koma").FontSize(32).FontWeight(700).LetterSpacing(-1.0).TextColor(tk.textPrimary)
		})

		// High-Contrast Architectural Primary CTA (Machined Obsidian on Light / Ceramic Ivory on Dark)
		homeCTABg := ui.Hex("#181818")
		homeCTAFg := ui.Hex("#FFFFFF")
		homeKeyBg := ui.RGBA(255, 255, 255, 0.14)
		if tk.dark {
			homeCTABg = ui.Hex("#F2F2F0")
			homeCTAFg = ui.Hex("#141416")
			homeKeyBg = ui.RGBA(20, 20, 22, 0.10)
		}
		primaryCTA := ui.Row(c.Key("home-primary-cta")).
			Height(48).Padding(0, 20, 0, 20).Gap(12).
			Radius(24).AlignItems(ui.Center).
			Role(ui.RoleButton).Label("区域截图").
			Material(glasswork.Tinted(homeCTABg)).
			Cursor(ui.CursorPointer)
		glasswork.ApplyLiquidButton(primaryCTA, glasswork.PrimaryButtonOpts())
		primaryCTA.Children(func() {
			ui.Icon(c, icons.CaptureArea.Active).Size(20, 20).TextColor(homeCTAFg)
			ui.Text(c, "区域截图").FontSize(15).FontWeight(600).LetterSpacing(-0.15).TextColor(homeCTAFg).SingleLine()
			if hkArea := e.app.Hotkey(HotkeyArea); hkArea != "" {
				ui.Row(c).Height(24).Padding(0, 8, 0, 8).Radius(8).
					Background(homeKeyBg).
					AlignItems(ui.Center).Children(func() {
					ui.Text(c, FormatHotkeyDisplay(hkArea)).FontSize(11).FontWeight(600).LetterSpacing(0.2).TextColor(homeCTAFg.Alpha(0.88)).SingleLine()
				})
			}
		})
		if primaryCTA.Clicked() {
			e.app.StartAreaCapture(true)
		}

		// Compact Secondary Glasswork Action Strip (strict 4px spacing)
		homeBar := ui.Row(c.Key("home-action-bar")).
			Height(44).Padding(4, 8, 4, 8).Gap(4).
			Radius(22).
			Material(tk.glass).
			AlignItems(ui.Center)
		glasswork.WithTooltipGroup(c, homeBar, "home-action-bar", func() {
			if appleDockPillBtn(c, tk, icons.LongCapture, "长截图", FormatHotkeyTooltip("滚动长截图", e.app.Hotkey(HotkeyLong))) {
				e.app.StartLongCapture(true)
			}
			if appleDockPillBtn(c, tk, icons.OCR, "文字识别", FormatHotkeyTooltip("文字识别", e.app.Hotkey(HotkeyOCR))) {
				e.app.StartOCRCapture(true)
			}
			if appleDockPillBtn(c, tk, icons.CaptureScreen, "全屏", FormatHotkeyTooltip("全屏截图", e.app.Hotkey(HotkeyFull))) {
				e.app.CaptureFullscreen(true)
			}
			if appleDockPillBtn(c, tk, icons.CaptureDelay, "3 秒延时", FormatHotkeyTooltip("延时 3 秒截图", e.app.Hotkey(HotkeyDelay))) {
				e.app.StartDelayedCapture(3)
			}
			glassSep(c, tk.inks)
			if appleDockPillBtn(c, tk, icons.ClipboardIn, "粘贴", primaryShortcutTip("粘贴剪贴板图片", "V")) {
				e.app.PasteFromClipboard()
			}
			if appleDockPillBtn(c, tk, icons.FolderOpen, "打开", primaryShortcutTip("打开本地图片", "O")) {
				e.app.OpenImageFromDisk()
			}
		})

		// De-boxed Recent Contact Strip (clean hover-lifted plates, zero nested card frames)
		if len(recent) > 0 {
			limit := min(4, len(recent))
			ui.Row(c).Gap(16).Margin(8, 0, 0, 0).AlignItems(ui.Center).Children(func() {
				for i := 0; i < limit; i++ {
					it := recent[i]
					tip := fmt.Sprintf("%s · %d×%d", it.Title, it.Width, it.Height)
					card := ui.Column(c.Key(it.ID)).
						Width(160).Padding(8).Gap(8).Radius(12).
						Role(ui.RoleButton).Label(tip).
						Cursor(ui.CursorPointer).
						Transition(glasswork.StaggeredEnterTransition(i))
					hov := card.Hovered()
					if hov {
						card.Background(tk.hoverFill)
					}
					glasswork.ApplyLiquidButton(card, glasswork.CardHoverOpts())
					actionClicked := false
					actionsKey := fmt.Sprintf("home-recent-actions-%d", it.ID)
					card.Children(func() {
						e.renderHistoryThumb(c, tk, it, 92, 8, tip)
						ui.Row(c).Height(24).Padding(0, 4, 0, 4).Gap(4).AlignItems(ui.Center).Children(func() {
							metaLabel := fmt.Sprintf("%d × %d", it.Width, it.Height)
							if it.SourceApp != "" {
								metaLabel = it.SourceApp
							}
							ui.Text(c, metaLabel).FontSize(11).FontWeight(500).TextColor(tk.textSecondary).SingleLine().Grow(1)
							if hov {
								actionsRow := ui.Row(c.Key("actions")).Gap(4).AlignItems(ui.Center)
								if actionsRow.Clicked() {
									actionClicked = true
								}
								glasswork.WithTooltipGroup(c, actionsRow, actionsKey, func() {
									if strings.TrimSpace(it.SavedPath) != "" {
										if glassMiniBtn(c, tk.inks, icons.FolderOpen, "在文件夹中显示", false, false) {
											actionClicked = true
											if !e.app.RevealHistoryFile(it.ID) {
												e.SetToast("原文件已移动或删除")
											}
										}
									}
									if glassMiniBtn(c, tk.inks, icons.Copy, "复制", false, false) {
										actionClicked = true
										if pngBytes := e.app.LoadHistoryPNG(it.ID); len(pngBytes) > 0 {
											_ = e.app.writeClipboardImage(pngBytes)
											e.SetToast(fmt.Sprintf("已复制 %d × %d 到剪贴板", it.Width, it.Height))
										}
									}
									if glassMiniBtn(c, tk.inks, icons.Pin, "贴图", false, false) {
										actionClicked = true
										if pngBytes := e.app.LoadHistoryPNG(it.ID); len(pngBytes) > 0 {
											if img := decodeImageRGBA(pngBytes); img != nil {
												e.app.OpenPinWithPNG(img, pngBytes, 0, 0, 0)
											}
										}
									}
								})
							} else {
								glasswork.ReleaseTooltipGroup(c, actionsKey)
								ui.Text(c, it.CapturedAt.Format("15:04")).FontSize(11).TextColor(tk.textTertiary)
							}
						})
					})
					if card.Clicked() && !actionClicked {
						if pngBytes := e.app.LoadHistoryPNG(it.ID); len(pngBytes) > 0 {
							if img := decodeImageRGBA(pngBytes); img != nil {
								e.loadOwnedImage(img, pngBytes, it.Title)
								e.activeHistoryID = it.ID
							}
						}
					}
				}
			})
		}
	})
}

func (e *EditorState) renderHistoryThumb(c *ui.Context, tk appleTokens, it HistoryEntry, h, rad float32, tip string) {
	if it.Thumb == nil && !it.thumbFailed {
		e.app.RequestHistoryThumb(it.ID)
	}
	thumbBg := ui.RGBA(24, 24, 24, 0.04)
	if tk.dark {
		thumbBg = ui.RGBA(255, 255, 255, 0.04)
	}
	thumbBox := ui.Box(c).Height(h).Radius(rad).Background(thumbBg).Center()
	if tip != "" && !glasswork.HasActiveTooltip(c) {
		thumbBox.Tooltip(tip)
	}
	thumbBox.Children(func() {
		if it.Thumb != nil {
			ui.Image(c, it.Thumb).Fill().Fit(ui.Contain).Radius(rad)
		}
	})
}

func drawOpticalBackdrop(pt *ui.Painter, r ui.Rect, dark, isStudio bool) {
	if pt.Preferences().ReduceTransparency {
		flat := ui.Hex("#F5F5F3")
		if isStudio {
			if dark {
				flat = ui.Hex("#0B0B0D")
			}
		} else if dark {
			flat = ui.Hex("#0C0C0E")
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

// drawHomeOpticalReticle draws Leica-inspired precision rangefinder viewfinder geometry.
func drawHomeOpticalReticle(pt *ui.Painter, r ui.Rect, dark bool) {
	if r.W < 480 || r.H < 360 {
		return
	}
	cx := r.X + r.W*0.5
	cy := r.Y + r.H*0.5

	ringCol := ui.RGBA(24, 24, 24, 0.055)
	bracketCol := ui.RGBA(24, 24, 24, 0.16)
	tickMajor := ui.RGBA(24, 24, 24, 0.20)
	tickMinor := ui.RGBA(24, 24, 24, 0.085)
	tallyCol := glasswork.KindLight.Inks().Accent
	if dark {
		ringCol = ui.RGBA(255, 255, 255, 0.055)
		bracketCol = ui.RGBA(255, 255, 255, 0.18)
		tickMajor = ui.RGBA(255, 255, 255, 0.22)
		tickMinor = ui.RGBA(255, 255, 255, 0.095)
		tallyCol = glasswork.KindDark.Inks().Accent
	}

	for _, rad := range []float32{176, 260} {
		rr := ui.Rect{X: cx - rad, Y: cy - rad, W: rad * 2, H: rad * 2}
		pt.Stroke(rr, ringCol, rad, 1)
	}

	fw := min(r.W-140, float32(680))
	fh := min(r.H-140, float32(420))
	fx0, fy0 := cx-fw*0.5, cy-fh*0.5
	fx1, fy1 := cx+fw*0.5, cy+fh*0.5
	drawCornerBrackets(pt, fx0, fy0, fx1, fy1, 20, 3, 1.25, bracketCol)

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

	pt.Fill(ui.Rect{X: cx - 2.5, Y: fy0 - 16, W: 5, H: 5}, tallyCol, 2.5)
}

func (e *EditorState) hasContextualControls() bool {
	if e.liveOCR.Active {
		return true
	}
	switch e.tool {
	case canvas.ToolSelect:
		return e.selectedAnn() != nil
	case canvas.ToolSpotlight:
		return false
	default:
		return true
	}
}

// renderStudioContextualRibbon renders the slim 40px contextual property ribbon directly
// above the Unified Command Console (only 48px away from the tool you just picked!).
// Includes an inline 2-way family switcher for paired tools so sibling switching is 1 click.
func (e *EditorState) renderStudioContextualRibbon(c *ui.Context, tk appleTokens, bottomOffset float32) {
	if !e.hasContextualControls() {
		return
	}
	ui.Row(c.Key("studio-sub-pill-wrap")).
		Absolute().Bottom(bottomOffset).Left(0).Right(0).
		Justify(ui.Center).PassThrough().
		Children(func() {
			sub := ui.Row(c.Key("studio-sub-pill")).
				Height(40).Padding(4, 16, 4, 16).Gap(12).
				Radius(20).
				Material(tk.glass).
				AlignItems(ui.Center).
				Transition(glasswork.MorphBarTransition(8))
			sub.Clicked()

			glasswork.WithTooltipGroup(c, sub, "studio-sub-pill", func() {
				if e.liveOCR.Active {
					renderLiveOCRSubControls(c, e.app, &e.liveOCR, tk.inks, liveOCRBarCallbacks{
						KeyPrefix: "studio-ocr",
						Dark:      tk.dark,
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
						OnEnterOCR: func() {
							e.liveOCRHost().EnterOCRMode()
						},
						OnEnterTranslate: func() {
							e.enterLiveTranslate(false)
						},
						OnSetDisplayMode: func(mode translate.DisplayMode) {
							e.liveOCRHost().SetTranslateDisplayMode(mode)
						},
						OnCycleTarget: func() {
							e.liveOCRHost().CycleTranslateTarget()
						},
						OnCopyTranslated: func() {
							e.copyLiveTranslateText()
						},
						OnPinTranslated: func() {
							e.pinLiveTranslate()
						},
						OnOpenTranslateSettings: func() {
							e.OpenSettingsTab(settingsTabTranslate)
						},
					})
					return
				}

				propTool := e.propertyBarTool(e.tool)
				subTheme := subBarTheme{
					inks:           tk.inks,
					scopePrefix:    "studio",
					smartRedactAcc: e.app.LocalShortcut(LocalActionSmartRedact),
					onSwitchTool:   e.selectTool,
				}
				renderToolProps := func(kind canvas.Tool) {
					switch kind {
					case canvas.ToolPixelate:
						e.renderMosaicControls(c, subTheme, 104, e.isRedactBusy(), func(_ canvas.MosaicStyle) {
							if e.selectedAnn() == nil {
								e.tool = canvas.ToolPixelate
							}
						}, e.triggerSmartRedact)

					case canvas.ToolMeasure:
						e.renderColorDots(c, subTheme)
						if e.tool == canvas.ToolMeasure {
							glassSep(c, tk.inks)
							mSlider := ui.Slider(c, &e.measureSens, 10, 75).Width(112).Label("边缘灵敏度").Shrink(0)
							glasswork.AttachTooltip(c, mSlider, "边缘灵敏度")
							ui.Textf(c, "%d", int(math.Round(e.measureSens))).
								FontSize(12).FontWeight(600).TextColor(tk.textPrimary).SingleLine().Shrink(0).
								ContentTransition(glasswork.ContentNumeric)
						}

					case canvas.ToolCrop:
						ui.Row(c).Gap(4).AlignItems(ui.Center).Children(func() {
							for _, p := range cropAspectOrder {
								if glassChipScopedTip(c, tk.inks, p.label(), p.tip(), e.cropAspect == p, "studio-crop-aspect") {
									e.setCropAspect(p)
								}
							}
						})
						if e.hasCrop {
							glassSep(c, tk.inks)
							w := int(math.Round(math.Abs(float64(e.cropX1 - e.cropX0))))
							h := int(math.Round(math.Abs(float64(e.cropY1 - e.cropY0))))
							ui.Textf(c, "%d × %d", w, h).
								FontSize(12).FontWeight(600).TextColor(tk.textPrimary).SingleLine().Shrink(0).
								ContentTransition(glasswork.ContentNumeric)
							if glassChipTip(c, tk.inks, "裁剪", "应用裁剪 (Enter)", true) {
								e.applyCrop()
							}
							if glassChipTip(c, tk.inks, "取消", "清除裁剪框 (Esc)", false) {
								e.hasCrop = false
							}
						}

					case canvas.ToolCutout:
						e.renderCutoutControls(c, subTheme)

					case canvas.ToolSpotlight:
						ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
							ui.Icon(c, icons.Spotlight.Active).Size(16, 16).TextColor(tk.inks.Accent).Shrink(0)
							ui.Text(c, "聚光灯").FontSize(12).FontWeight(600).TextColor(tk.textPrimary).SingleLine().Shrink(0)
						})

					case canvas.ToolLoupe:
						e.renderLoupeControls(c, subTheme)

					case canvas.ToolText:
						e.renderTextControls(c, subTheme, 88)

					case canvas.ToolCounter:
						e.renderCounterControls(c, subTheme)

					default:
						e.renderColorDots(c, subTheme)
						glassSep(c, tk.inks)
						e.renderStrokeDots(c, subTheme)
						e.renderShapeOptionChips(c, subTheme, kind)
					}
				}

				if e.tool == canvas.ToolSelect {
					if e.selectedAnn() != nil {
						renderToolProps(propTool)
					}
					if len(e.annotations) > 0 {
						if e.selectedAnn() != nil {
							glassSep(c, tk.inks)
						}
						if glassChipTip(c, tk.inks, "清空标注", "清除画布上的全部标注", false) {
							e.pushUndo()
							e.annotations = nil
							e.selectedIdx = -1
							e.rasterDirty = true
						}
					}
				} else {
					renderToolProps(propTool)
				}
			})
		})
}

func (e *EditorState) renderStudioLiveOCRSelectionPill(c *ui.Context, tk appleTokens) {
	if e.baseImg == nil {
		return
	}
	viewW, viewH := c.Size()
	if viewW <= 0 || viewH <= 0 {
		return
	}
	avoid := []ui.Rect{
		{X: 0, Y: 0, W: viewW, H: 52},
		{X: 0, Y: viewH - 120, W: viewW, H: 120},
	}
	e.liveOCRHost().RenderSelectionPill(
		c, "studio-ocr-copy-pill", e.panX, e.panY, e.zoom, e.zoom, viewW, viewH,
		avoid, tk.glass, tk.inks, e.baseImg.Bounds(),
	)
}

func (e *EditorState) renderStudioTranslateLens(c *ui.Context, tk appleTokens) {
	if e.baseImg == nil {
		return
	}
	viewW, viewH := c.Size()
	if viewW <= 0 || viewH <= 0 {
		return
	}
	dw, dh := e.docSize()
	docRect := ui.Rect{X: e.panX, Y: e.panY, W: float32(dw) * e.zoom, H: float32(dh) * e.zoom}
	avoid := []ui.Rect{
		{X: 0, Y: 0, W: viewW, H: 60},
		{X: 0, Y: viewH - 124, W: viewW, H: 124},
	}
	e.liveOCRHost().RenderTranslateLens(
		c, "studio-tx", docRect, viewW, viewH, avoid, tk.glass.Kind, false,
	)
}

// renderFloatingCornerPills renders Studio's compact unboxed Bottom-Right utility strip
// (Theme / Settings / Shortcuts only, leaving generous clearance beside the Bottom Console).
func (e *EditorState) renderFloatingCornerPills(c *ui.Context, tk appleTokens) {
	rightStrip := ui.Row(c.Key("studio-corner-right")).
		Absolute().Bottom(20).Right(16).Height(32).
		Gap(4).AlignItems(ui.Center)
	rightStrip.Clicked()

	glasswork.WithTooltipGroup(c, rightStrip, "studio-corner-right", func() {
		e.renderThemeAndHelpBtns(c, tk)
	})
}

func studioQuietMiniBtn(c *ui.Context, tk appleTokens, ic icons.IconPair, tip string) bool {
	btn := ui.Box(c).Size(28, 28).Center().Radius(8).
		Role(ui.RoleButton).Label(tip).
		Cursor(ui.CursorPointer)
	glasswork.AttachTooltip(c, btn, tip)
	hov := btn.Hovered()
	fg := tk.textSecondary
	if hov {
		btn.Background(tk.hoverFill)
		fg = tk.textPrimary
	}
	btn.Transition(ui.ElementTransition{Colors: true, Animation: &glasswork.AnimColorFade})
	glasswork.ApplyLiquidButton(btn, glasswork.CompactButtonOpts())
	btn.Children(func() {
		ui.Icon(c, ic.For(hov || btn.Pressed())).Size(16, 16).TextColor(fg).ContentTransition(glasswork.ContentIcon)
	})
	return btn.Clicked()
}

func (e *EditorState) renderHomeCornerControls(c *ui.Context, tk appleTokens) {
	strip := ui.Row(c.Key("home-corner-right")).
		Absolute().Bottom(16).Right(16).Height(32).
		Gap(4).AlignItems(ui.Center)
	strip.Clicked()
	glasswork.WithTooltipGroup(c, strip, "home-corner-right", func() {
		e.renderThemeAndHelpBtns(c, tk)
	})
}

func (e *EditorState) renderThemeAndHelpBtns(c *ui.Context, tk appleTokens) {
	themeIcon := icons.Moon.Active
	themeTip := "切换深色外观"
	if e.app.IsDarkMode() {
		themeIcon = icons.Sun.Active
		themeTip = "切换浅色外观"
	}
	themeBtn := ui.Box(c.Key("theme-toggle-btn")).Size(28, 28).Center().Radius(8).
		Role(ui.RoleButton).Label(themeTip).
		Cursor(ui.CursorPointer)
	glasswork.AttachTooltip(c, themeBtn, themeTip)
	col := tk.textSecondary
	if themeBtn.Hovered() {
		themeBtn.Background(tk.hoverFill)
		col = tk.textPrimary
	}
	themeBtn.Transition(ui.ElementTransition{Colors: true, Animation: &glasswork.AnimColorFade})
	glasswork.ApplyLiquidButton(themeBtn, glasswork.CompactButtonOpts())
	themeBtn.Children(func() {
		ui.Icon(c, themeIcon).Size(16, 16).TextColor(col).ContentTransition(glasswork.ContentIcon)
	})
	if themeBtn.Clicked() {
		e.app.ToggleDarkMode()
	}

	availUpdate := e.app.AvailableUpdate()
	settingsTip := primaryShortcutTip("设置", ",")
	if availUpdate != "" {
		settingsTip = primaryShortcutTip(fmt.Sprintf("设置 · 发现新版本 v%s", availUpdate), ",")
	}
	settingsGeneralActive := e.settingsOpen && e.settingsTab != settingsTabShortcuts
	settingsBtn := ui.Box(c.Key("settings-toggle-btn")).Size(28, 28).Center().Radius(8).
		Role(ui.RoleButton).Label("设置").
		Cursor(ui.CursorPointer)
	glasswork.AttachTooltip(c, settingsBtn, settingsTip)
	sCol := tk.textSecondary
	if settingsGeneralActive {
		settingsBtn.Background(tk.inks.AccentFill)
		sCol = tk.inks.Accent
	} else if settingsBtn.Hovered() {
		settingsBtn.Background(tk.hoverFill)
		sCol = tk.textPrimary
	}
	settingsBtn.Transition(ui.ElementTransition{Colors: true, Animation: &glasswork.AnimColorFade})
	glasswork.ApplyLiquidButton(settingsBtn, glasswork.CompactButtonOpts())
	sGlyph := icons.Settings.For(settingsGeneralActive || settingsBtn.Pressed())
	settingsBtn.Children(func() {
		ui.Icon(c, sGlyph).Size(16, 16).TextColor(sCol).ContentTransition(glasswork.ContentIcon)
		if availUpdate != "" && !e.settingsOpen {
			ui.Box(c).Absolute().Top(4).Right(4).Size(6, 6).Radius(3).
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
	helpBtn := ui.Box(c.Key("shortcuts-toggle-btn")).Size(28, 28).Center().Radius(8).
		Role(ui.RoleButton).Label("快捷键").
		Cursor(ui.CursorPointer)
	glasswork.AttachTooltip(c, helpBtn, "快捷键 ("+shortcutsHelpKey+")")
	hCol := tk.textSecondary
	if shortcutsActive {
		helpBtn.Background(tk.inks.AccentFill)
		hCol = tk.inks.Accent
	} else if helpBtn.Hovered() {
		helpBtn.Background(tk.hoverFill)
		hCol = tk.textPrimary
	}
	helpBtn.Transition(ui.ElementTransition{Colors: true, Animation: &glasswork.AnimColorFade})
	glasswork.ApplyLiquidButton(helpBtn, glasswork.CompactButtonOpts())
	hGlyph := icons.Help.For(shortcutsActive || helpBtn.Pressed())
	helpBtn.Children(func() {
		ui.Icon(c, hGlyph).Size(16, 16).TextColor(hCol).ContentTransition(glasswork.ContentIcon)
	})
	if helpBtn.Clicked() {
		if shortcutsActive {
			e.CloseSettings()
		} else {
			e.OpenSettingsTab(settingsTabShortcuts)
		}
	}
}

func (e *EditorState) rollStripOrderOf(id int) int {
	for i, sid := range e.rollStripIDs {
		if sid == id {
			return i + 1
		}
	}
	return 0
}

func (e *EditorState) toggleRollStripSelection(id int) {
	for i, sid := range e.rollStripIDs {
		if sid == id {
			e.rollStripIDs = append(e.rollStripIDs[:i], e.rollStripIDs[i+1:]...)
			return
		}
	}
	if len(e.rollStripIDs) >= maxStripFrames {
		e.SetToast(fmt.Sprintf("单次最多选择 %d 张截图", maxStripFrames))
		return
	}
	e.rollStripIDs = append(e.rollStripIDs, id)
}

func (e *EditorState) pruneRollStripSelection(items []HistoryEntry) {
	if len(e.rollStripIDs) == 0 {
		return
	}
	present := make(map[int]struct{}, len(items))
	for _, it := range items {
		present[it.ID] = struct{}{}
	}
	kept := e.rollStripIDs[:0]
	for _, id := range e.rollStripIDs {
		if _, ok := present[id]; ok {
			kept = append(kept, id)
		}
	}
	e.rollStripIDs = kept
}

// renderFloatingHistoryDrawer renders Koma Roll: a lightweight, searchable,
// auto-categorized contact-sheet film roll with keepsake stars and multi-frame
// Koma Strip composition.
func (e *EditorState) renderFloatingHistoryDrawer(c *ui.Context, tk appleTokens) {
	e.app.mu.Lock()
	allItems := append([]HistoryEntry(nil), e.app.history...)
	e.app.mu.Unlock()
	e.pruneRollStripSelection(allItems)

	// Build available category counts so we only show non-empty category pills.
	catCounts := make(map[HistoryCategory]int, len(rollFilterOrder))
	starredCount := 0
	for _, it := range allItems {
		cat := it.Category
		if cat == "" {
			cat = CategoryGeneral
		}
		catCounts[cat]++
		if it.Starred {
			starredCount++
		}
	}
	// Reset category filter to All if the previously selected bucket is now empty.
	if e.rollCategory == CategoryStarred && starredCount == 0 {
		e.rollCategory = CategoryAll
	} else if e.rollCategory != CategoryAll && e.rollCategory != CategoryStarred && catCounts[e.rollCategory] == 0 {
		e.rollCategory = CategoryAll
	}

	items := make([]HistoryEntry, 0, len(allItems))
	for _, it := range allItems {
		if MatchesHistoryFilter(it, e.rollCategory, e.rollQuery) {
			items = append(items, it)
		}
	}

	drawer := ui.Column(c.Key("history-drawer")).
		Absolute().Top(56).Bottom(16).Left(16).Width(312).
		Padding(14).Gap(10).Radius(20).
		Material(studioPopoverGlass(tk.glass.Kind)).
		Transition(glasswork.PanelTransition(-24, 0))
	drawer.Clicked()

	drawer.Children(func() {
		// Header: Title + Count + Strip Mode Toggle + Close
		ui.Row(c).Padding(0, 0, 0, 2).Gap(6).AlignItems(ui.Center).Children(func() {
			ui.Text(c, "历史截图").FontSize(14).FontWeight(700).TextColor(tk.textPrimary).SingleLine()
			if len(allItems) > 0 {
				if len(items) != len(allItems) {
					ui.Textf(c, "%d/%d", len(items), len(allItems)).FontSize(11.5).FontWeight(600).TextColor(tk.textSecondary).SingleLine()
				} else {
					ui.Textf(c, "%d", len(allItems)).FontSize(11.5).FontWeight(600).TextColor(tk.textSecondary).SingleLine()
				}
			}
			ui.Box(c).Grow(1)
			unstarredCount := len(allItems) - starredCount
			if len(allItems) >= 2 && unstarredCount > 0 && !e.rollStripMode {
				confirming := !e.confirmClearRollUntil.IsZero() && time.Now().Before(e.confirmClearRollUntil)
				clearText := "清理"
				clearLabel := "清理历史"
				clearTip := "清理未收藏截图（保留 ★ 收藏）"
				if starredCount == 0 {
					clearTip = "清空全部历史截图"
				}
				if confirming {
					clearText = "确认清理"
					clearLabel = "确认清理历史"
					clearTip = "再次点击以确认删除"
				}
				clrAllBtn := ui.Row(c.Key("roll-clear-unstarred-btn")).
					Height(26).Padding(0, 8, 0, 8).Radius(13).
					AlignItems(ui.Center).
					Role(ui.RoleButton).Label(clearLabel).
					Cursor(ui.CursorPointer).Tooltip(clearTip)
				cFg := tk.textTertiary
				if confirming || clrAllBtn.Hovered() {
					clrAllBtn.Background(tk.inks.DangerFill)
					cFg = tk.inks.Danger
				}
				clrAllBtn.Transition(ui.ElementTransition{Colors: true, Animation: &glasswork.AnimColorFade})
				glasswork.ApplyLiquidButton(clrAllBtn, glasswork.CompactButtonOpts())
				clrAllBtn.Children(func() {
					ui.Text(c, clearText).FontSize(11.5).FontWeight(600).TextColor(cFg).SingleLine()
				})
				if confirming {
					clrAllBtn.Draw(func(pt *ui.Painter, _ ui.Rect) {
						pt.After(time.Until(e.confirmClearRollUntil) + 20*time.Millisecond)
					})
				}
				if clrAllBtn.Clicked() {
					if !confirming {
						e.confirmClearRollUntil = time.Now().Add(3 * time.Second)
					} else {
						e.confirmClearRollUntil = time.Time{}
						if removed := e.app.ClearUnstarredHistory(); removed > 0 {
							if starredCount > 0 {
								e.SetToast(fmt.Sprintf("已清理 %d 张未收藏截图", removed))
							} else {
								e.SetToast("已清空历史截图")
							}
						}
					}
				}
			}
			if len(allItems) >= 2 {
				stripBtn := ui.Row(c.Key("roll-strip-mode-btn")).
					Height(26).Padding(0, 8, 0, 8).Gap(4).Radius(13).
					AlignItems(ui.Center).
					Role(ui.RoleButton).Label("多图拼接").
					Cursor(ui.CursorPointer).
					Tooltip("勾选 2–6 张截图拼成一张图")
				sFg := tk.textSecondary
				if e.rollStripMode {
					stripBtn.Background(tk.inks.AccentFill).Border(1, tk.inks.AccentBorder)
					sFg = tk.inks.Accent
				} else if stripBtn.Hovered() {
					stripBtn.Background(tk.hoverFill)
					sFg = tk.textPrimary
				}
				stripBtn.Transition(ui.ElementTransition{Colors: true, Animation: &glasswork.AnimColorFade})
				glasswork.ApplyLiquidButton(stripBtn, glasswork.CompactButtonOpts())
				stripBtn.Children(func() {
					ui.Icon(c, icons.Strip.For(e.rollStripMode || stripBtn.Pressed())).Size(14, 14).TextColor(sFg).ContentTransition(glasswork.ContentIcon)
					ui.Text(c, "拼图").FontSize(11.5).FontWeight(600).TextColor(sFg).SingleLine()
				})
				if stripBtn.Clicked() {
					e.rollStripMode = !e.rollStripMode
					if !e.rollStripMode {
						e.rollStripIDs = nil
					}
				}
			}
			if applePanelCloseBtn(c, tk, "关闭") {
				e.historyOpen = false
				e.rollStripMode = false
				e.rollStripIDs = nil
				e.confirmClearRollUntil = time.Time{}
			}
		})

		if len(allItems) == 0 {
			e.pendingFocusRollSearch = false
			ui.Column(c).Grow(1).Center().Children(func() {
				ui.Icon(c, icons.History.Idle).Size(28, 28).TextColor(tk.textTertiary)
			})
			return
		}

		// Compact full-text search input (matches OCR text, app name, window title, QR text)
		inpBg, inpBorder := ui.RGBA(255, 255, 255, 0.78), ui.RGBA(0, 0, 0, 0.08)
		if tk.dark {
			inpBg, inpBorder = ui.RGBA(0, 0, 0, 0.24), ui.RGBA(255, 255, 255, 0.09)
		}
		ui.Row(c.Key("roll-search-row")).
			Height(30).Padding(0, 6, 0, 8).Gap(6).Radius(11).
			Background(inpBg).Border(1, inpBorder).
			AlignItems(ui.Center).Children(func() {
			ui.Icon(c, icons.Search.Idle).Size(14, 14).TextColor(tk.textTertiary).Shrink(0)
			inp := ui.TextInput(c.Key("roll-search-input"), &e.rollQuery).
				Bind(&e.rollSearchHandle).
				Grow(1).Height(26).Padding(0, 2, 0, 2).
				FontSize(12).TextColor(tk.textPrimary).
				Background(ui.Transparent).Border(0, ui.Transparent).
				Placeholder("搜图内文字、应用或标题…").
				Label("搜索历史截图").Tooltip(primaryShortcutTip("按图内文字、来源应用、窗口标题或分类实时筛选", "F"))
			_ = inp
			if e.pendingFocusRollSearch {
				e.pendingFocusRollSearch = false
				e.rollSearchHandle.SelectAll(c)
			}
			if strings.TrimSpace(e.rollQuery) != "" {
				clr := ui.Box(c.Key("roll-search-clear")).
					Size(20, 20).Center().Radius(10).
					Role(ui.RoleButton).Label("清空搜索").
					Cursor(ui.CursorPointer).Tooltip("清空搜索关键词")
				if clr.Hovered() {
					clr.Background(tk.hoverFill)
				}
				clr.Children(func() {
					ui.Icon(c, icons.Close.Idle).Size(12, 12).TextColor(tk.textSecondary)
				})
				if clr.Clicked() {
					e.rollQuery = ""
				}
			}
		})

		// Dynamic auto-category filter pills (only show populated buckets)
		visibleCats := make([]HistoryCategory, 0, len(rollFilterOrder))
		visibleCats = append(visibleCats, CategoryAll)
		if starredCount > 0 {
			visibleCats = append(visibleCats, CategoryStarred)
		}
		for _, cat := range rollFilterOrder {
			if cat == CategoryAll || cat == CategoryStarred {
				continue
			}
			if catCounts[cat] > 0 {
				visibleCats = append(visibleCats, cat)
			}
		}
		if len(visibleCats) > 1 {
			ui.Row(c.Key("roll-cat-pills")).Wrap().Gap(4).AlignItems(ui.Center).Children(func() {
				for _, cat := range visibleCats {
					active := e.rollCategory == cat
					label := cat.Label()
					if cat == CategoryStarred {
						label = fmt.Sprintf("★ %d", starredCount)
					}
					if glassChipScopedTip(c, tk.inks, label, "筛选分类："+cat.Label(), active, "roll-cat-filter") {
						e.rollCategory = cat
					}
				}
			})
		}

		if len(items) == 0 {
			ui.Column(c).Grow(1).Center().Gap(8).Children(func() {
				ui.Icon(c, icons.Search.Idle).Size(24, 24).TextColor(tk.textTertiary)
				ui.Text(c, "未找到匹配的截图").FontSize(12).TextColor(tk.textSecondary)
			})
		} else {
			ui.Scroll(c.Key("apple-history-scroll")).Grow(1).Gap(8).Children(func() {
				for idx, item := range items {
					it := item
					order := e.rollStripOrderOf(it.ID)
					tip := fmt.Sprintf("%s · %d×%d · %s", it.Title, it.Width, it.Height, it.CapturedAt.Format("15:04:05"))
					if it.SourceApp != "" {
						tip = fmt.Sprintf("%s · %s · %d×%d", it.SourceApp, it.Category.Label(), it.Width, it.Height)
					}
					card := ui.Column(c.Key(it.ID)).
						Padding(8).Gap(6).Radius(12).
						Role(ui.RoleButton).Label(tip).
						Cursor(ui.CursorPointer).
						Transition(glasswork.StaggeredEnterTransition(idx))
					hov := card.Hovered()
					if e.rollStripMode && order > 0 {
						card.Background(tk.inks.AccentFill).Border(1.5, tk.inks.Accent)
					} else if hov {
						card.Background(tk.hoverFill)
					}
					glasswork.ApplyLiquidButton(card, glasswork.CardHoverOpts())
					actionClicked := false
					actionsKey := fmt.Sprintf("hist-drawer-actions-%d", it.ID)
					card.Children(func() {
						ui.Box(c).Height(104).Children(func() {
							e.renderHistoryThumb(c, tk, it, 104, 8, tip)
							if e.rollStripMode && order > 0 {
								ui.Box(c).Absolute().Top(6).Left(6).
									Padding(0, 7, 0, 7).Height(20).Radius(10).
									Background(tk.inks.Accent).Center().PassThrough().Children(func() {
									ui.Textf(c, "%02d", order).FontSize(10.5).FontWeight(700).TextColor(ui.Hex("#FFFFFF")).SingleLine()
								})
							}
							if !e.rollStripMode && (it.Starred || hov) {
								starLabel, starTip := "收藏截图", "收藏（清理时保留）"
								if it.Starred {
									starLabel, starTip = "取消收藏", "取消收藏"
								}
								starBtn := ui.Box(c.Key(fmt.Sprintf("roll-star-%d", it.ID))).
									Absolute().Top(6).Right(6).Size(24, 24).Radius(12).Center().
									Background(ui.RGBA(18, 20, 26, 0.56)).
									Role(ui.RoleButton).Label(starLabel).
									Cursor(ui.CursorPointer).Tooltip(starTip)
								starCol := ui.Hex("#FFFFFF")
								if it.Starred {
									starCol = ui.Hex("#FBBF24")
								}
								starBtn.Children(func() {
									ui.Icon(c, icons.Star.For(it.Starred || starBtn.Pressed())).Size(13, 13).TextColor(starCol)
								})
								if starBtn.Clicked() {
									actionClicked = true
									e.app.ToggleHistoryStar(it.ID)
								}
							}
						})
						ui.Row(c).Height(22).Padding(0, 2, 0, 2).AlignItems(ui.Center).Gap(6).Children(func() {
							subMeta := it.Category.Label()
							if it.SourceApp != "" {
								subMeta = it.SourceApp + " · " + it.Category.Label()
							}
							ui.Text(c, subMeta).FontSize(11).FontWeight(600).TextColor(tk.textPrimary).SingleLine().Grow(1)
							if hov && !e.rollStripMode {
								actionsRow := ui.Row(c.Key("actions")).Gap(4).AlignItems(ui.Center)
								if actionsRow.Clicked() {
									actionClicked = true
								}
								glasswork.WithTooltipGroup(c, actionsRow, actionsKey, func() {
									if strings.TrimSpace(it.SavedPath) != "" {
										if glassMiniBtn(c, tk.inks, icons.FolderOpen, "在文件夹中显示", false, false) {
											actionClicked = true
											if !e.app.RevealHistoryFile(it.ID) {
												e.SetToast("原文件已移动或删除")
											}
										}
									}
									if txt := strings.TrimSpace(it.QRText); txt != "" {
										if glassMiniBtn(c, tk.inks, icons.QRCode, "复制二维码内容", false, false) {
											actionClicked = true
											e.app.writeClipboardText(txt)
											e.SetToast("已复制二维码内容")
										}
									} else if txt := strings.TrimSpace(it.OCRText); txt != "" {
										if glassMiniBtn(c, tk.inks, icons.OCR, "复制文字", false, false) {
											actionClicked = true
											e.app.writeClipboardText(txt)
											e.SetToast("已复制图中识别文字")
										}
									}
									if glassMiniBtn(c, tk.inks, icons.Copy, "复制", false, false) {
										actionClicked = true
										if pngBytes := e.app.LoadHistoryPNG(it.ID); len(pngBytes) > 0 {
											_ = e.app.writeClipboardImage(pngBytes)
											e.SetToast(fmt.Sprintf("已复制 %d × %d 到剪贴板", it.Width, it.Height))
										}
									}
									if glassMiniBtn(c, tk.inks, icons.Pin, "贴图", false, false) {
										actionClicked = true
										if pngBytes := e.app.LoadHistoryPNG(it.ID); len(pngBytes) > 0 {
											if img := decodeImageRGBA(pngBytes); img != nil {
												e.app.OpenPinWithPNG(img, pngBytes, 0, 0, 0)
											}
										}
									}
									if glassMiniBtn(c, tk.inks, icons.Trash, "移除", false, true) {
										actionClicked = true
										e.app.DeleteHistoryEntry(it.ID)
									}
								})
							} else {
								glasswork.ReleaseTooltipGroup(c, actionsKey)
								ui.Text(c, it.CapturedAt.Format("15:04")).FontSize(10.5).FontWeight(500).TextColor(tk.textTertiary).SingleLine()
							}
						})
						if it.OCRText != "" && strings.TrimSpace(e.rollQuery) != "" {
							ui.Text(c, it.OCRText).FontSize(10.5).TextColor(tk.textSecondary).SingleLine()
						}
					})
					if card.Clicked() && !actionClicked {
						if e.rollStripMode {
							e.toggleRollStripSelection(it.ID)
						} else if pngBytes := e.app.LoadHistoryPNG(it.ID); len(pngBytes) > 0 {
							if img := decodeImageRGBA(pngBytes); img != nil {
								e.loadOwnedImage(img, pngBytes, it.Title)
								e.activeHistoryID = it.ID
							}
						}
					}
				}
			})
		}

		// Strip multi-select footer bar
		if e.rollStripMode {
			ui.Row(c.Key("roll-strip-footer")).
				Height(36).Padding(4, 4, 4, 6).Gap(6).Radius(14).
				Background(tk.hoverFill).AlignItems(ui.Center).Children(func() {
				ui.Textf(c, "已选 %d/%d 张", len(e.rollStripIDs), maxStripFrames).
					FontSize(11.5).FontWeight(600).TextColor(tk.textPrimary).SingleLine().Grow(1)
				if len(e.rollStripIDs) > 0 {
					if glassChipTip(c, tk.inks, "清空", "清空已选截图", false) {
						e.rollStripIDs = nil
					}
				}
				if len(e.rollStripIDs) >= 2 {
					if glassCTABtn(c, "roll-compose-strip-btn", "开始拼图", "开始拼图", "将选中的截图按顺序拼成一张图", icons.Strip.Active, 28, 14, 11.5, 10, 8, 4, 0, tk.inks, false) {
						ids := append([]int(nil), e.rollStripIDs...)
						e.rollStripMode = false
						e.rollStripIDs = nil
						e.historyOpen = false
						e.app.ComposeStripFromHistory(ids)
					}
				}
			})
		}
	})
}

func applePanelCloseBtn(c *ui.Context, tk appleTokens, tip string) bool {
	btn := ui.Box(c).Size(28, 28).Center().Radius(8).
		Role(ui.RoleButton).Label(tip).
		Cursor(ui.CursorPointer).Tooltip(tip)
	hov := btn.Hovered()
	col := tk.textSecondary
	if hov {
		btn.Background(tk.hoverFill)
		col = tk.textPrimary
	}
	btn.Transition(ui.ElementTransition{Colors: true, Animation: &glasswork.AnimColorFade})
	glasswork.ApplyLiquidButton(btn, glasswork.CompactButtonOpts())
	btn.Children(func() {
		ui.Icon(c, icons.Close.For(hov || btn.Pressed())).Size(16, 16).TextColor(col).ContentTransition(glasswork.ContentIcon)
	})
	return btn.Clicked()
}

func appleDockPillBtn(c *ui.Context, tk appleTokens, ic icons.IconPair, label, tip string) bool {
	btn := ui.Row(c).Height(36).Padding(0, 12, 0, 12).Gap(8).Radius(18).AlignItems(ui.Center).
		Role(ui.RoleButton).Label(label).Cursor(ui.CursorPointer)
	if tip != "" {
		glasswork.AttachTooltip(c, btn, tip)
	}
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
		ui.Icon(c, glyph).Size(16, 16).TextColor(col).ContentTransition(glasswork.ContentIcon)
		ui.Text(c, label).FontSize(13).FontWeight(500).TextColor(tk.textPrimary)
	})
	return btn.Clicked()
}

func appleHelpRow(c *ui.Context, tk appleTokens, key, desc string) {
	keyBg := ui.RGBA(24, 24, 24, 0.05)
	keyBorder := ui.RGBA(24, 24, 24, 0.08)
	if tk.dark {
		keyBg = ui.RGBA(255, 255, 255, 0.065)
		keyBorder = ui.RGBA(255, 255, 255, 0.09)
	}
	ui.Row(c).Height(36).Padding(0, 12, 0, 12).AlignItems(ui.Center).Gap(12).Children(func() {
		ui.Text(c, desc).FontSize(12.5).FontWeight(500).TextColor(tk.textPrimary).Grow(1).SingleLine()
		ui.Row(c).Height(24).Padding(0, 8, 0, 8).Radius(8).
			Background(keyBg).Border(1, keyBorder).AlignItems(ui.Center).Shrink(0).Children(func() {
			ui.Text(c, key).FontSize(11).FontWeight(600).TextColor(tk.textSecondary).SingleLine()
		})
	})
}
