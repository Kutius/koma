package app

import (
	"fmt"
	"math"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"koma/internal/canvas"
	"koma/internal/glasswork"
	"koma/internal/icons"
	"koma/internal/ocr"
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
			ui.Text(c, "Koma").FontSize(13.5).FontWeight(700).TextColor(tk.textPrimary)
		})
		if brand.Clicked() && e.baseImg != nil {
			e.ClearDocument()
		}

		appleGlassDivider(c, tk)

		histTip := fmt.Sprintf("最近截图 (%d)", histCount)
		if appleIconBtn(c, tk, icons.History, "最近截图", histTip, e.historyOpen) {
			e.historyOpen = !e.historyOpen
		}
		if appleIconBtn(c, tk, icons.CaptureArea, "区域截图", FormatHotkeyTooltip("区域截图", e.app.Hotkey(HotkeyArea)), false) {
			e.app.StartAreaCapture(true)
		}
		if appleIconBtn(c, tk, icons.LongCapture, "长截图", FormatHotkeyTooltip("滚动长截图", e.app.Hotkey(HotkeyLong)), false) {
			e.app.StartLongCapture(true)
		}
		if appleIconBtn(c, tk, icons.CaptureScreen, "全屏截图", FormatHotkeyTooltip("全屏截图", e.app.Hotkey(HotkeyFull)), false) {
			e.app.CaptureFullscreen(true)
		}
		if countdown > 0 {
			ui.Row(c).Height(26).Padding(0, 8, 0, 8).Radius(13).
				Background(ui.Hex("#FF9500").Alpha(0.20)).AlignItems(ui.Center).Children(func() {
				ui.Textf(c, "%d 秒…", countdown).FontSize(11.5).FontWeight(700).TextColor(ui.Hex("#FF9500")).
					ContentTransition(glasswork.ContentNumericDown)
			})
		} else if appleIconBtn(c, tk, icons.CaptureDelay, "延时截图", FormatHotkeyTooltip("延时 3 秒截图", e.app.Hotkey(HotkeyDelay)), false) {
			e.app.StartDelayedCapture(3)
		}
	})

	// Top-Right Glasswork Liquid Glass Capsule (when editing an image)
	if e.baseImg != nil {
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

			if appleIconBtn(c, tk, icons.OCR, "提取文字", "提取文字 (Shift+O)", e.liveOCR.Active) {
				e.toggleLiveOCR()
			}
			if appleIconBtn(c, tk, icons.Pin, "贴图", "贴图到桌面 (Ctrl+P)", false) {
				e.pinComposite()
			}
			if appleIconBtn(c, tk, icons.Save, "保存", "保存 (Ctrl+S)", false) {
				e.saveComposite()
			}

			copyBtn := ui.Row(c.Key("studio-copy-btn")).
				Height(30).Padding(0, 14, 0, 11).Gap(5).Margin(0, 0, 0, 2).
				Radius(15).AlignItems(ui.Center).
				Role(ui.RoleButton).Label("复制").
				Material(glasswork.Tinted(tk.accent)).
				Cursor(ui.CursorPointer).Tooltip("复制成品图到剪贴板 (Ctrl+C)")
			glasswork.ApplyLiquidButton(copyBtn, glasswork.PrimaryButtonOpts())
			copyBtn.Children(func() {
				ui.Icon(c, icons.Copy.Active).Size(16, 16).TextColor(ui.Hex("#FFFFFF")).Shrink(0)
				ui.Text(c, "复制").FontSize(12.5).FontWeight(600).TextColor(ui.Hex("#FFFFFF")).SingleLine().Shrink(0)
			})
			if copyBtn.Clicked() {
				e.copyComposite()
			}
		})
	}
}

func (e *EditorState) renderAppleHomeStage(c *ui.Context, tk appleTokens) {
	e.app.mu.Lock()
	recent := append([]HistoryEntry(nil), e.app.history...)
	e.app.mu.Unlock()

	// Clean, uncluttered Apple-style Home stage: let the focal CTA and layout speak.
	ui.Column(c).Absolute().Fill().Center().Padding(40).Gap(20).Draw(func(pt *ui.Painter, r ui.Rect) {
		drawAppleMeshWallpaper(pt, r, tk.dark)
	}).Children(func() {
		ui.Column(c).AlignItems(ui.Center).Gap(10).Children(func() {
			if e.brandBmp != nil {
				ui.Box(c).Size(76, 76).Center().Draw(func(pt *ui.Painter, r ui.Rect) {
					sr := ui.Rect{X: r.X + 2.5, Y: r.Y + 2.5, W: r.W - 5, H: r.H - 5}
					pt.Shadow(sr, 17, 0, 10, 24, 0, ui.Hex("#007AFF").Alpha(0.26))
					pt.Image(e.brandBmp, r, ui.Contain)
				})
			}
			ui.Text(c, "Koma").FontSize(32).FontWeight(700).TextColor(tk.textPrimary)
		})

		// Primary Tinted Glasswork Liquid Glass CTA with droplet wobble + gel-pull stretch
		primaryCTA := ui.Row(c.Key("home-primary-cta")).
			Height(46).Padding(0, 22, 0, 18).Gap(9).
			Radius(23).AlignItems(ui.Center).
			Role(ui.RoleButton).Label("区域截图").
			Material(glasswork.Tinted(tk.accent)).
			Cursor(ui.CursorPointer)
		glasswork.ApplyLiquidButton(primaryCTA, glasswork.PrimaryButtonOpts())
		primaryCTA.Children(func() {
			ui.Icon(c, icons.CaptureArea.Active).Size(19.5, 19.5).TextColor(ui.Hex("#FFFFFF"))
			ui.Text(c, "区域截图").FontSize(14.5).FontWeight(600).TextColor(ui.Hex("#FFFFFF"))
			if hkArea := e.app.Hotkey(HotkeyArea); hkArea != "" {
				ui.Row(c).Padding(2, 8, 2, 8).Radius(9).Background(ui.RGBA(255, 255, 255, 0.22)).Children(func() {
					ui.Text(c, FormatHotkeyDisplay(hkArea)).FontSize(11).FontWeight(600).TextColor(ui.Hex("#FFFFFF"))
				})
			}
		})
		if primaryCTA.Clicked() {
			e.app.StartAreaCapture(true)
		}

		// Compact Secondary Glasswork Action Capsule (essential capture & open actions only)
		ui.Row(c).
			Padding(5, 8, 5, 8).Gap(4).
			Radius(22).
			Material(tk.glass).
			AlignItems(ui.Center).
			Children(func() {
				if appleDockPillBtn(c, tk, icons.LongCapture, "长截图") {
					e.app.StartLongCapture(true)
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
			ui.Row(c).Gap(12).Margin(8, 0, 0, 0).AlignItems(ui.Center).Children(func() {
				for i := 0; i < limit; i++ {
					it := recent[i]
					tip := fmt.Sprintf("%s · %d×%d", it.Title, it.Width, it.Height)
					cardBg := ui.RGBA(255, 255, 255, 0.58)
					cardBorder := ui.RGBA(255, 255, 255, 0.65)
					if tk.dark {
						cardBg = ui.RGBA(30, 34, 43, 0.72)
						cardBorder = ui.RGBA(255, 255, 255, 0.14)
					}
					card := ui.Column(c.Key(it.ID)).
						Width(148).Padding(6).Radius(16).
						Role(ui.RoleButton).Label(tip).Tooltip(tip).
						Background(cardBg).Border(1, cardBorder).Cursor(ui.CursorPointer).
						Transition(glasswork.StaggeredEnterTransition(i))
					glasswork.ApplyLiquidButton(card, glasswork.CardHoverOpts())
					card.Children(func() {
						thumb := it.Thumb
						if thumb == nil && !it.thumbFailed {
							e.app.RequestHistoryThumb(it.ID)
						}
						ui.Box(c).Height(84).Radius(10).Background(tk.canvasBg).Center().Children(func() {
							if thumb != nil {
								ui.Image(c, thumb).Fill().Fit(ui.Contain).Radius(10)
							}
						})
					})
					if card.Clicked() {
						if img := it.DecodeImage(); img != nil {
							e.loadOwnedImage(img, it.PNG, it.Title)
						}
					}
				}
			})
		}
	})
}

func drawAppleMeshWallpaper(pt *ui.Painter, r ui.Rect, dark bool) {
	radBig := max(r.W, r.H) * 0.60
	if dark {
		// High-contrast Space Graphite backdrop: crisp white Windows controls & bright dark glass
		pt.FillGradient(r, ui.LinearGradient{
			Angle: 140,
			Oklab: true,
			Stops: []ui.GradientStop{
				{Color: ui.Hex("#0E1117"), At: 0},
				{Color: ui.Hex("#131823"), At: 0.55},
				{Color: ui.Hex("#171522"), At: 1},
			},
		}, 0)
		pt.FillRadialGradient(r, ui.RadialGradient{
			Center: ui.Point{X: 0.22, Y: 0.22},
			Radius: radBig,
			Stops:  []ui.GradientStop{{Color: ui.Hex("#0A84FF").Alpha(0.24), At: 0}, {Color: ui.Transparent, At: 1}},
			Oklab:  true,
		}, 0)
		pt.FillRadialGradient(r, ui.RadialGradient{
			Center: ui.Point{X: 0.78, Y: 0.76},
			Radius: radBig,
			Stops:  []ui.GradientStop{{Color: ui.Hex("#8B5CF6").Alpha(0.20), At: 0}, {Color: ui.Transparent, At: 1}},
			Oklab:  true,
		}, 0)
		return
	}

	// Crisp Cool-Slate Light backdrop: strong contrast for dark ink, glass capsules, and dark Windows controls!
	pt.FillGradient(r, ui.LinearGradient{
		Angle: 135,
		Oklab: true,
		Stops: []ui.GradientStop{
			{Color: ui.Hex("#D5E1F2"), At: 0},
			{Color: ui.Hex("#E3E9F3"), At: 0.52},
			{Color: ui.Hex("#E3DCEB"), At: 1},
		},
	}, 0)
	pt.FillRadialGradient(r, ui.RadialGradient{
		Center: ui.Point{X: 0.20, Y: 0.22},
		Radius: radBig,
		Stops:  []ui.GradientStop{{Color: ui.Hex("#60A5FA").Alpha(0.32), At: 0}, {Color: ui.Transparent, At: 1}},
		Oklab:  true,
	}, 0)
	pt.FillRadialGradient(r, ui.RadialGradient{
		Center: ui.Point{X: 0.78, Y: 0.72},
		Radius: radBig * 0.88,
		Stops:  []ui.GradientStop{{Color: ui.Hex("#C084FC").Alpha(0.20), At: 0}, {Color: ui.Transparent, At: 1}},
		Oklab:  true,
	}, 0)
	pt.FillRadialGradient(r, ui.RadialGradient{
		Center: ui.Point{X: 0.42, Y: 0.88},
		Radius: radBig * 0.82,
		Stops:  []ui.GradientStop{{Color: ui.Hex("#38BDF8").Alpha(0.22), At: 0}, {Color: ui.Transparent, At: 1}},
		Oklab:  true,
	}, 0)
}

func (e *EditorState) hasContextualControls() bool {
	if e.liveOCR.Active {
		return true
	}
	switch e.tool {
	case canvas.ToolSelect:
		return (e.selectedIdx >= 0 && e.selectedIdx < len(e.annotations)) || len(e.annotations) > 0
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
					Height(40).Padding(4, 14, 4, 14).Gap(10).
					Radius(20).
					Material(tk.glass).
					AlignItems(ui.Center).
					ClipX().
					Transition(glasswork.MorphBarTransition(8))
				sub.Clicked()

				sub.Children(func() {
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
						})
						return
					}
					switch e.tool {
					case canvas.ToolSelect:
						if e.selectedIdx >= 0 && e.selectedIdx < len(e.annotations) {
							if appleSubChip(c, tk, "删除", false) {
								e.pushUndo()
								e.annotations = append(e.annotations[:e.selectedIdx], e.annotations[e.selectedIdx+1:]...)
								e.selectedIdx = -1
								e.rasterDirty = true
							}
						}
						if len(e.annotations) > 0 {
							if e.selectedIdx >= 0 && e.selectedIdx < len(e.annotations) {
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
						ui.Row(c).Gap(4).AlignItems(ui.Center).Children(func() {
							for _, st := range []canvas.MosaicStyle{canvas.MosaicCrystal, canvas.MosaicBlur, canvas.MosaicPixel, canvas.MosaicRedact} {
								if appleSubChipScoped(c, tk, st.Name(), e.mosaicStyle == st, "studio-mosaic-style") {
									e.tool = canvas.ToolPixelate
									e.mosaicStyle = st
									if e.selectedIdx >= 0 && e.selectedIdx < len(e.annotations) {
										if k := e.annotations[e.selectedIdx].Kind; k == canvas.ToolPixelate || k == canvas.ToolBlur {
											e.annotations[e.selectedIdx].Kind = canvas.ToolPixelate
											e.annotations[e.selectedIdx].MosaicStyle = st
											e.rasterDirty = true
										}
									}
								}
							}
						})
						if e.mosaicStyle != canvas.MosaicRedact {
							appleGlassDivider(c, tk)
							tip := "马赛克粒度"
							if e.mosaicStyle == canvas.MosaicBlur {
								tip = "模糊强度"
							}
							prevBS := int(math.Round(e.blockSize))
							ui.Slider(c, &e.blockSize, 6, 36).Width(100).Label(tip).Tooltip(tip)
							if curBS := int(math.Round(e.blockSize)); curBS != prevBS {
								e.applyBlockSize(curBS, true)
							}
							ui.Textf(c, "%d px", int(math.Round(e.blockSize))).
								FontSize(12).FontWeight(600).TextColor(tk.textPrimary).SingleLine().Shrink(0).
								ContentTransition(glasswork.ContentNumeric)
						}
						appleGlassDivider(c, tk)
						busy := e.isRedactBusy()
						smartLabel := "智能打码"
						if busy {
							smartLabel = "扫描中…"
						}
						smartBtn := ui.Row(c.Key("studio-smart-redact")).
							Height(26).Padding(0, 10, 0, 8).Gap(5).Radius(13).
							AlignItems(ui.Center).Shrink(0).
							Role(ui.RoleButton).Label("智能打码").
							Cursor(ui.CursorPointer).Tooltip("离线识别并打码敏感信息 (Shift+X)")
						sFg := tk.inks.Accent
						if busy {
							smartBtn.Background(tk.inks.AccentFill).Border(1, tk.inks.AccentBorder).Opacity(0.75)
						} else if smartBtn.Hovered() {
							smartBtn.Background(tk.inks.AccentFill).Border(1, tk.inks.AccentBorder)
						} else {
							smartBtn.Background(tk.hoverFill).Border(1, tk.hairline)
							sFg = tk.textPrimary
						}
						smartBtn.Transition(ui.ElementTransition{Colors: true, Animation: &glasswork.AnimColorFade})
						glasswork.ApplyLiquidButton(smartBtn, glasswork.CompactButtonOpts())
						smartBtn.Children(func() {
							ui.Icon(c, icons.SmartRedact.For(busy || smartBtn.Hovered() || smartBtn.Pressed())).
								Size(14.5, 14.5).TextColor(sFg).Shrink(0).ContentTransition(glasswork.ContentIcon)
							ui.Text(c, smartLabel).FontSize(11.5).FontWeight(600).TextColor(sFg).SingleLine().Shrink(0)
						})
						if smartBtn.Clicked() && !busy {
							e.triggerSmartRedact()
						}

					case canvas.ToolMeasure:
						e.renderAppleColorDots(c, tk)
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

					default:
						if e.tool == canvas.ToolText {
							if glassStepBtn(c, tk.inks, "−", "减小字号", "减小字号 ([)") {
								e.applyFontSize(canvas.StepFontSize(float32(e.fontSize), -1), false)
								if e.textEditing {
									e.textEditNeedFocus = true
								}
							}
							prevFS := int(math.Round(e.fontSize))
							ui.Slider(c, &e.fontSize, float64(canvas.MinFontSize), float64(canvas.MaxFontSize)).
								Width(88).Label("字号").Tooltip("调整字号 (12–72 px，快捷键 [ / ])")
							if curFS := int(math.Round(e.fontSize)); curFS != prevFS {
								e.applyFontSize(float32(curFS), true)
							}
							if glassStepBtn(c, tk.inks, "+", "增大字号", "增大字号 (])") {
								e.applyFontSize(canvas.StepFontSize(float32(e.fontSize), 1), false)
								if e.textEditing {
									e.textEditNeedFocus = true
								}
							}
							ui.Textf(c, "%d px", int(math.Round(e.fontSize))).
								FontSize(11.5).FontWeight(600).TextColor(tk.textPrimary).SingleLine().Shrink(0).
								ContentTransition(glasswork.ContentNumeric)
							appleGlassDivider(c, tk)
							if appleSubChip(c, tk, "底色", e.filled) {
								e.filled = !e.filled
								if !e.textEditing && e.selectedIdx >= 0 && e.selectedIdx < len(e.annotations) && e.annotations[e.selectedIdx].Kind == canvas.ToolText {
									e.pushUndo()
									e.annotations[e.selectedIdx].Filled = e.filled
								}
								if e.textEditing {
									e.textEditNeedFocus = true
								}
							}
							appleGlassDivider(c, tk)
							e.renderAppleColorDots(c, tk)
						} else if e.tool == canvas.ToolCounter {
							ui.Row(c).Gap(4).AlignItems(ui.Center).Children(func() {
								for _, st := range canvas.CounterSizeSteps {
									active := math.Abs(float64(e.counterSize-st.Radius)) < 1.5
									if appleSubChipScoped(c, tk, st.Label, active, "studio-counter-size") {
										e.applyCounterSize(st.Radius)
									}
								}
							})
							appleGlassDivider(c, tk)
							ui.Textf(c, "#%d", e.nextCounter).
								FontSize(12).FontWeight(700).TextColor(tk.textPrimary).SingleLine().Shrink(0).
								ContentTransition(glasswork.ContentNumeric)
							if appleSubChip(c, tk, "重置", false) {
								e.nextCounter = 1
							}
							appleGlassDivider(c, tk)
							e.renderAppleColorDots(c, tk)
						} else {
							e.renderAppleColorDots(c, tk)
							appleGlassDivider(c, tk)
							ui.Row(c).Gap(4).AlignItems(ui.Center).Children(func() {
								for _, s := range canvas.StrokeWidthSteps {
									active := math.Abs(float64(e.strokeWidth-s.Width)) < 0.3
									btn := ui.Box(c).Size(24, 24).Radius(12).Center().
										Role(ui.RoleButton).Label(s.Label).
										Cursor(ui.CursorPointer).Tooltip(fmt.Sprintf("%s (%.0fpx · [ / ])", s.Label, s.Width))
									if !active && btn.Hovered() {
										btn.Background(tk.hoverFill)
									}
									btn.Transition(ui.ElementTransition{Colors: true, Animation: &glasswork.AnimColorFade})
									glasswork.ApplyLiquidButton(btn, glasswork.CompactButtonOpts())
									btn.Children(func() {
										if active {
											glasswork.SlidingAccentLens(c, "studio-stroke", 12, tk.inks.AccentFill, tk.inks.AccentBorder)
										}
										dotCol := tk.textSecondary
										if active {
											dotCol = tk.inks.Accent
										}
										ui.Box(c).Size(s.Dot, s.Dot).Radius(s.Dot / 2).Background(dotCol)
									})
									if btn.Clicked() {
										e.applyStrokeWidth(s.Width)
									}
								}
							})
							if e.tool == canvas.ToolRect || e.tool == canvas.ToolEllipse {
								appleGlassDivider(c, tk)
								if appleSubChip(c, tk, "填充", e.filled) {
									e.filled = !e.filled
									if e.selectedIdx >= 0 && e.selectedIdx < len(e.annotations) {
										if k := e.annotations[e.selectedIdx].Kind; k == canvas.ToolRect || k == canvas.ToolEllipse {
											e.pushUndo()
											e.annotations[e.selectedIdx].Filled = e.filled
										}
									}
								}
								if e.tool == canvas.ToolRect {
									if appleSubChip(c, tk, "圆角", e.rounded) {
										e.rounded = !e.rounded
										if e.selectedIdx >= 0 && e.selectedIdx < len(e.annotations) && e.annotations[e.selectedIdx].Kind == canvas.ToolRect {
											e.pushUndo()
											e.annotations[e.selectedIdx].Rounded = e.rounded
										}
									}
								}
							}
						}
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
				tools := []struct {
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
					{canvas.ToolMeasure, icons.Measure},
					{canvas.ToolCrop, icons.Crop},
				}
				for idx, item := range tools {
					if idx == 1 || idx == 9 || idx == 11 {
						appleGlassDivider(c, tk)
					}
					active := !e.liveOCR.Active && e.tool == item.tool
					tip := fmt.Sprintf("%s (%s)", item.tool.Name(), item.tool.Shortcut())
					if appleDockToolBtn(c, tk, item.ic, item.tool.Name(), tip, active) {
						e.commitTextEdit()
						e.exitLiveOCR()
						e.tool = item.tool
						if item.tool != canvas.ToolSelect {
							e.setSelectedAnnotation(-1)
						}
					}
				}
			})
		})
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
	_, _, imgOffX, imgOffY := e.docDisplaySize()
	ox := e.panX + float32(imgOffX)*e.zoom
	oy := e.panY + float32(imgOffY)*e.zoom
	selDip := ui.Rect{
		X: ox + float32(selPx.Min.X)*e.zoom,
		Y: oy + float32(selPx.Min.Y)*e.zoom,
		W: float32(selPx.Dx()) * e.zoom,
		H: float32(selPx.Dy()) * e.zoom,
	}
	avoid := []ui.Rect{
		{X: 0, Y: 0, W: viewW, H: 60},
		{X: 0, Y: viewH - 122, W: viewW, H: 122},
	}
	renderLiveOCRQuickCopyPill(
		c,
		"studio-ocr-copy-pill",
		selDip,
		viewW, viewH,
		avoid,
		tk.glass, tk.inks,
		e.liveOCR.SelectedText(),
		func() { e.copyLiveOCRText() },
		func() { e.liveOCR.ClearSelection() },
	)
}

func (e *EditorState) renderAppleColorDots(c *ui.Context, tk appleTokens) {
	ui.Row(c).Gap(5).AlignItems(ui.Center).Children(func() {
		for i, sw := range canvas.DefaultPalette {
			active := e.colorIdx == i
			ring := ui.Box(c).Size(22, 22).Radius(11).Center().
				Role(ui.RoleButton).Label(sw.Name).
				Cursor(ui.CursorPointer).Tooltip(sw.Name)
			glasswork.ApplyLiquidButton(ring, glasswork.CompactButtonOpts())
			ring.Children(func() {
				if active {
					glasswork.SlidingRingLens(c, "studio-color", 11, tk.inks.Accent)
				}
				ui.Box(c).Size(14, 14).Radius(7).Background(sw.Color).Border(1, canvas.PillBorderColor(sw.Color))
			})
			if ring.Clicked() {
				e.colorIdx = i
				if e.textEditing {
					e.textEditNeedFocus = true
				} else if e.selectedIdx >= 0 && e.selectedIdx < len(e.annotations) {
					e.pushUndo()
					e.annotations[e.selectedIdx].Color = sw.Color
				}
			}
		}
	})
}

func (e *EditorState) renderFloatingCornerPills(c *ui.Context, tk appleTokens) {
	leftPill := ui.Row(c).
		Absolute().Bottom(18).Left(16).Height(34).
		Padding(0, 12, 0, 12).Gap(10).
		Radius(17).
		Material(tk.glass).
		AlignItems(ui.Center)
	leftPill.Clicked()
	leftPill.Children(func() {
		bw, bh := e.baseImg.Bounds().Dx(), e.baseImg.Bounds().Dy()
		ui.Textf(c, "%d × %d", bw, bh).FontSize(11.5).FontWeight(600).TextColor(tk.textSecondary)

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
				ui.Text(c, hex).FontSize(11).FontWeight(600).TextColor(tk.textPrimary)
			})
			if chip.Clicked() {
				mygo.Clipboard.WriteText(hex)
				e.SetToast("已复制色号 " + hex)
			}
		}
	})

	rightPill := ui.Row(c).
		Absolute().Bottom(18).Right(16).Height(34).
		Padding(0, 8, 0, 8).Gap(2).
		Radius(17).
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
			e.zoom = 1.0
			dw, dh, _, _ := e.docDisplaySize()
			e.panX = (e.lastViewW - float32(dw)) * 0.5
			e.panY = (e.lastViewH - float32(dh)) * 0.5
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
		Absolute().Bottom(18).Right(18).Height(34).
		Padding(0, 8, 0, 8).Gap(4).
		Radius(17).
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
	settingsBtn := ui.Box(c.Key("settings-toggle-btn")).Size(24, 24).Center().Radius(12).
		Role(ui.RoleButton).Label("设置").
		Cursor(ui.CursorPointer).Tooltip(settingsTip)
	sCol := tk.textSecondary
	if e.settingsOpen {
		settingsBtn.Background(tk.inks.AccentFill).Border(1, tk.inks.AccentBorder)
		sCol = tk.inks.Accent
	} else if settingsBtn.Hovered() {
		settingsBtn.Background(tk.hoverFill)
		sCol = tk.textPrimary
	}
	settingsBtn.Transition(ui.ElementTransition{Colors: true, Animation: &glasswork.AnimColorFade})
	glasswork.ApplyLiquidButton(settingsBtn, glasswork.CompactButtonOpts())
	sGlyph := icons.Settings.For(e.settingsOpen || settingsBtn.Hovered() || settingsBtn.Pressed())
	settingsBtn.Children(func() {
		ui.Icon(c, sGlyph).Size(15, 15).TextColor(sCol).ContentTransition(glasswork.ContentIcon)
		if availUpdate != "" && !e.settingsOpen {
			ui.Box(c).Absolute().Top(2).Right(2).Size(6, 6).Radius(3).
				Background(tk.accent).PassThrough()
		}
	})
	if settingsBtn.Clicked() {
		if e.settingsOpen {
			e.CloseSettings()
		} else {
			e.OpenSettings()
		}
	}
	if appleMiniBtn(c, tk, icons.Help, "快捷键说明 (F1)") {
		e.helpOpen = !e.helpOpen
	}
}

func (e *EditorState) renderFloatingHistoryDrawer(c *ui.Context, tk appleTokens) {
	e.app.mu.Lock()
	items := append([]HistoryEntry(nil), e.app.history...)
	e.app.mu.Unlock()

	drawer := ui.Column(c.Key("history-drawer")).
		Absolute().Top(62).Bottom(64).Left(14).Width(244).
		Padding(10).Gap(8).Radius(24).
		Material(glasswork.Card(tk.glass.Kind)).
		Transition(glasswork.PanelTransition(-24, 0))
	drawer.Clicked()

	drawer.Children(func() {
		ui.Row(c).Padding(2, 6, 4, 6).AlignItems(ui.Center).Children(func() {
			ui.Text(c, "历史").FontSize(13).FontWeight(700).TextColor(tk.textPrimary).Grow(1)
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
					Padding(6).Gap(4).Radius(12).
					Role(ui.RoleButton).Label(tip).Tooltip(tip).
					Background(tk.cardBg.Alpha(0.75)).Border(1, tk.hairline).
					Cursor(ui.CursorPointer).
					Transition(glasswork.StaggeredEnterTransition(idx))
				hov := card.Hovered()
				if hov {
					card.Border(1, tk.accent.Alpha(0.7))
				}
				glasswork.ApplyLiquidButton(card, glasswork.CardHoverOpts())
				card.Children(func() {
					thumb := it.Thumb
					if thumb == nil && !it.thumbFailed {
						e.app.RequestHistoryThumb(it.ID)
					}
					ui.Box(c).Height(96).Radius(8).Background(tk.canvasBg).Center().Children(func() {
						if thumb != nil {
							ui.Image(c, thumb).Fill().Fit(ui.Contain).Radius(8)
						}
					})
					ui.Row(c).Padding(0, 3, 0, 3).AlignItems(ui.Center).Gap(4).Children(func() {
						ui.Textf(c, "%d×%d · %s", it.Width, it.Height, it.CapturedAt.Format("15:04")).
							FontSize(10.5).TextColor(tk.textSecondary).Grow(1)
						if hov {
							if appleMiniBtn(c, tk, icons.Pin, "贴图") {
								if img := it.DecodeImage(); img != nil {
									e.app.OpenPinWithPNG(img, it.PNG, 0, 0, 0)
								}
							}
							if appleMiniBtn(c, tk, icons.Trash, "移除") {
								e.app.DeleteHistoryEntry(it.ID)
							}
						}
					})
				})
				if card.Clicked() {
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

func appleIconBtn(c *ui.Context, tk appleTokens, ic icons.IconPair, label, tip string, active bool) bool {
	btn := ui.Box(c).Size(30, 30).Center().Radius(15).
		Role(ui.RoleButton).Label(label).
		Cursor(ui.CursorPointer).Tooltip(tip)
	col := tk.textSecondary
	if active {
		btn.Background(tk.inks.AccentFill).Border(1, tk.inks.AccentBorder)
		col = tk.inks.Accent
	} else if btn.Hovered() {
		btn.Background(tk.hoverFill)
		col = tk.textPrimary
	}
	btn.Transition(ui.ElementTransition{Colors: true, Animation: &glasswork.AnimColorFade})
	glasswork.ApplyLiquidButton(btn, glasswork.CompactButtonOpts())
	glyph := ic.For(active || btn.Pressed())
	btn.Children(func() {
		ui.Icon(c, glyph).Size(17, 17).TextColor(col).ContentTransition(glasswork.ContentIcon)
	})
	return btn.Clicked()
}

func appleIconBtnDisabled(c *ui.Context, tk appleTokens, ic icons.IconPair, label, tip string, disabled bool) bool {
	if disabled {
		ui.Box(c).Size(28, 28).Center().Radius(14).Opacity(0.30).Tooltip(tip).Children(func() {
			ui.Icon(c, ic.Idle).Size(16.5, 16.5).TextColor(tk.textSecondary)
		})
		return false
	}
	return appleIconBtn(c, tk, ic, label, tip, false)
}

func appleDockToolBtn(c *ui.Context, tk appleTokens, ic icons.IconPair, label, tip string, active bool) bool {
	btn := ui.Box(c).Size(34, 34).Center().Radius(17).
		Role(ui.RoleButton).Label(label).
		Cursor(ui.CursorPointer).Tooltip(tip)
	col := tk.textSecondary
	if active {
		col = tk.inks.Accent
	} else if btn.Hovered() {
		btn.Background(tk.hoverFill)
		col = tk.textPrimary
	}
	btn.Transition(ui.ElementTransition{Colors: true, Animation: &glasswork.AnimColorFade})
	glasswork.ApplyLiquidButton(btn, glasswork.CompactButtonOpts())
	glyph := ic.For(active || btn.Pressed())
	btn.Children(func() {
		if active {
			glasswork.SlidingAccentLens(c, "studio-tool", 17, tk.inks.AccentFill, tk.inks.AccentBorder)
		}
		ui.Icon(c, glyph).Size(17.5, 17.5).TextColor(col).ContentTransition(glasswork.ContentIcon)
	})
	return btn.Clicked()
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

func appleMiniBtn(c *ui.Context, tk appleTokens, ic icons.IconPair, tip string) bool {
	btn := ui.Box(c).Size(24, 24).Center().Radius(12).
		Role(ui.RoleButton).Label(tip).
		Cursor(ui.CursorPointer).Tooltip(tip)
	col := tk.textSecondary
	hov := btn.Hovered()
	if hov {
		btn.Background(tk.hoverFill)
		col = tk.textPrimary
	}
	btn.Transition(ui.ElementTransition{Colors: true, Animation: &glasswork.AnimColorFade})
	glasswork.ApplyLiquidButton(btn, glasswork.CompactButtonOpts())
	glyph := ic.For(hov || btn.Pressed())
	btn.Children(func() {
		ui.Icon(c, glyph).Size(15, 15).TextColor(col).ContentTransition(glasswork.ContentIcon)
	})
	return btn.Clicked()
}

func appleHelpRow(c *ui.Context, tk appleTokens, key, desc string) {
	ui.Row(c).AlignItems(ui.Center).Gap(8).Children(func() {
		ui.Row(c).Padding(2, 7, 2, 7).Radius(7).Background(tk.hoverFill).Children(func() {
			ui.Text(c, key).FontSize(11).FontWeight(600).TextColor(tk.textPrimary)
		})
		ui.Text(c, desc).FontSize(12).TextColor(tk.textSecondary).Grow(1)
	})
}
