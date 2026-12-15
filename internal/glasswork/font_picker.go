package glasswork

import (
	"strings"
	"sync"

	"github.com/egoist/mygo/ui"

	"koma/internal/icons"
)

var (
	sysFontsOnce sync.Once
	sysFontsList []string
)

// SystemFontFamilies returns the deduplicated list of usable system font families
// installed on the machine (excluding Windows internal '@' vertical-writing aliases).
func SystemFontFamilies() []string {
	sysFontsOnce.Do(func() {
		raw := ui.FontFamilies()
		seen := make(map[string]struct{}, len(raw))
		out := make([]string, 0, len(raw))
		for _, f := range raw {
			name := strings.TrimSpace(f.Name)
			if name == "" || strings.HasPrefix(name, "@") || strings.HasPrefix(name, ".") {
				continue
			}
			low := strings.ToLower(name)
			if _, ok := seen[low]; ok {
				continue
			}
			seen[low] = struct{}{}
			out = append(out, name)
		}
		sysFontsList = out
	})
	return sysFontsList
}

// FontPickerProps configures glasswork.FontPicker, a Liquid Glass trigger pill
// that opens a searchable popover of system font families.
type FontPickerProps struct {
	Key          string
	Selected     *string // "" means system default
	Fonts        []string
	DefaultLabel string // label for "" (default: "跟随系统")
	Label        string // accessibility label
	Tooltip      string
	Kind         Kind
	Accent       ui.Color
	Width        float32 // trigger width (default 156)
	Height       float32 // trigger height (default 28)
	PopupWidth   float32 // popover width (default 248)
	AlignEnd     bool    // right-align popover with trigger right edge
	Compact      bool    // slightly tighter pill radius/padding for floating sub-bars
	Open         *bool   // optional external open-state sync (for Escape priority / external close)
}

type fontPickerState struct {
	open              bool
	wasOpen           bool
	lastExtSet        bool
	needFocus         bool
	suppressNextClick bool
	query             string
}

type fontPickerChevronKey struct{}

// FontPicker renders a Liquid Glass searchable system font picker and returns true
// on the frame the user picks a new font family (or resets to system default "").
func FontPicker(c *ui.Context, props FontPickerProps) bool {
	if props.Selected == nil {
		return false
	}
	w, h := props.Width, props.Height
	if w <= 0 {
		w = 156
	}
	if h <= 0 {
		h = 28
	}
	popupW := props.PopupWidth
	if popupW <= 0 {
		popupW = max(float32(248), w)
	}
	defaultLabel := props.DefaultLabel
	if defaultLabel == "" {
		defaultLabel = "跟随系统"
	}
	fonts := props.Fonts
	if fonts == nil {
		fonts = SystemFontFamilies()
	}

	inks := props.Kind.Inks()
	accent := props.Accent
	if accent.A == 0 {
		accent = inks.Accent
	}
	reduceMotion := c.Preferences().ReduceMotion

	changed := false
	wrap := ui.Box(c.Key(props.Key + "-wrap")).Shrink(0)
	st := ui.Local(wrap, "glass-font-picker-state", func() fontPickerState {
		return fontPickerState{}
	})

	if props.Open != nil && !*props.Open && st.lastExtSet && st.open {
		st.open = false
		st.query = ""
	}

	wrap.Children(func() {
		trigBg, trigBorder := ui.RGBA(255, 255, 255, 0.78), ui.RGBA(15, 23, 42, 0.10)
		if props.Kind == KindDark {
			trigBg, trigBorder = ui.RGBA(255, 255, 255, 0.065), ui.RGBA(255, 255, 255, 0.10)
		}
		rad := float32(10)
		padL, padR := float32(12), float32(10)
		if props.Compact {
			rad = h / 2
			padL, padR = 10, 8
		}

		trig := ui.Row(c.Key(props.Key)).
			Width(w).Height(h).Padding(0, padR, 0, padL).Gap(6).
			Radius(rad).AlignItems(ui.Center).
			Background(trigBg).Border(1, trigBorder).
			Role(ui.RoleButton).Label(props.Label).
			Cursor(ui.CursorPointer)
		if st.open {
			trig.Border(1, inks.AccentBorder)
		} else if trig.Hovered() {
			if props.Kind == KindDark {
				trig.Background(ui.RGBA(255, 255, 255, 0.11)).Border(1, ui.RGBA(255, 255, 255, 0.16))
			} else {
				trig.Background(ui.RGBA(255, 255, 255, 0.95)).Border(1, ui.RGBA(15, 23, 42, 0.16))
			}
		}
		trig.Transition(ui.ElementTransition{Colors: true, Animation: &AnimColorFade})
		if props.Tooltip != "" && !st.open {
			AttachTooltip(c, trig, props.Tooltip)
		}
		if !st.open {
			ApplyLiquidButton(trig, SelectTriggerOpts())
		}

		var chevTarget float32
		if st.open {
			chevTarget = 180
		}
		chevDeg := animOrJump(trig, fontPickerChevronKey{}, chevTarget, SpringSelectChevron, reduceMotion)

		displayLabel := defaultLabel
		if cur := strings.TrimSpace(*props.Selected); cur != "" {
			displayLabel = cur
		}
		chevCol := inks.Secondary
		if st.open || trig.Hovered() || trig.Pressed() {
			chevCol = inks.Accent
		}

		trig.Children(func() {
			ui.Text(c, displayLabel).FontSize(12).FontWeight(600).
				TextColor(inks.Primary).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
			ui.Icon(c, icons.ChevronDown.For(st.open || trig.Pressed())).
				Size(13, 13).Shrink(0).TextColor(chevCol).Rotate(chevDeg).ContentTransition(ContentIcon)
		})

		if trig.Clicked() {
			if st.suppressNextClick {
				st.suppressNextClick = false
			} else {
				st.open = !st.open
				if st.open {
					st.query = ""
					st.needFocus = true
				}
			}
		}
		if !trig.Pressed() && !st.open {
			st.suppressNextClick = false
		}

		panel := ui.PopoverBase(c, trig, &st.open, func(panel ui.Element) {
			if props.AlignEnd {
				panel.AttachTo(trig, ui.AnchorBottomEnd, ui.AnchorTopEnd)
			}
			panel.Width(popupW).Margin(6, 0, 6, 0).
				Padding(8).Gap(6).Radius(16).
				Material(Card(props.Kind)).
				Transition(PanelTransition(0, 6))

			inpBg, inpBorder := ui.RGBA(255, 255, 255, 0.88), ui.RGBA(15, 23, 42, 0.10)
			if props.Kind == KindDark {
				inpBg, inpBorder = ui.RGBA(0, 0, 0, 0.28), ui.RGBA(255, 255, 255, 0.12)
			}

			// Search row
			ui.Row(c.Key(props.Key+"-search-row")).Height(30).
				Padding(0, 6, 0, 10).Gap(4).Radius(10).AlignItems(ui.Center).
				Background(inpBg).Border(1, inpBorder).Children(func() {
				inp := ui.TextInput(c.Key(props.Key+"-search"), &st.query).
					Grow(1).MinWidth(0).Height(26).Padding(0).
					Background(ui.Color{}).Border(0, ui.Color{}).
					FontSize(12).TextColor(inks.Primary).
					Placeholder("搜索字体…").Label("搜索字体")
				if st.needFocus {
					inp.Focus()
					st.needFocus = false
				}
				if st.query != "" {
					clr := ui.Box(c.Key(props.Key+"-search-clear")).Size(20, 20).Center().Radius(10).
						Role(ui.RoleButton).Label("清空搜索").Cursor(ui.CursorPointer)
					if clr.Hovered() {
						clr.Background(inks.Hover)
					}
					clr.Children(func() {
						ui.Icon(c, icons.Close.Idle).Size(12, 12).TextColor(inks.Secondary)
					})
					if clr.Clicked() {
						st.query = ""
						st.needFocus = true
					}
				}
			})

			entries := filterFontEntries(fonts, strings.TrimSpace(*props.Selected), defaultLabel, st.query)

			// Press Enter to pick the top filtered font quickly.
			if panel.Shortcut(0, ui.KeyEnter) && len(entries) > 0 {
				pick := entries[0].value
				if *props.Selected != pick {
					*props.Selected = pick
					changed = true
				}
				st.open = false
				st.query = ""
				return
			}

			if len(entries) == 0 {
				ui.Box(c.Key(props.Key + "-empty")).Height(56).Center().Children(func() {
					ui.Text(c, "无匹配字体").FontSize(12).TextColor(inks.Secondary).SingleLine()
				})
				return
			}

			hoverBg := ui.RGBA(15, 23, 42, 0.075)
			if props.Kind == KindDark {
				hoverBg = ui.RGBA(255, 255, 255, 0.12)
			}

			ui.Scroll(c.Key(props.Key + "-scroll")).MaxHeight(240).Gap(2).Children(func() {
				for _, ent := range entries {
					isSelected := ent.value == strings.TrimSpace(*props.Selected)
					row := ui.Row(c.Key("font-opt-"+ent.value)).
						Height(30).Padding(0, 10, 0, 10).Gap(8).Radius(10).
						AlignItems(ui.Center).
						Role(ui.RoleButton).Label(ent.label).
						Cursor(ui.CursorPointer)
					if isSelected {
						row.Background(inks.AccentFill)
					} else if row.Hovered() {
						row.Background(hoverBg)
					}
					row.Transition(ui.ElementTransition{Colors: true, Animation: &AnimColorFade})
					weight := 500
					if isSelected {
						weight = 600
					}
					row.Children(func() {
						ui.Text(c, ent.label).FontSize(12).FontWeight(weight).
							TextColor(inks.Primary).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
						if ent.value != "" {
							ui.Text(c, "Aa").Font(ent.value).FontSize(12).FontWeight(500).
								TextColor(inks.Secondary).SingleLine().Shrink(0)
						}
						if isSelected {
							ui.Icon(c, icons.Check.Active).Size(14, 14).Shrink(0).TextColor(accent)
						}
					})
					if row.Clicked() {
						if *props.Selected != ent.value {
							*props.Selected = ent.value
							changed = true
						}
						st.open = false
						st.query = ""
					}
				}
			})
		})

		if panel.Dismissed() && trig.Pressed() {
			st.suppressNextClick = true
		}
		if st.wasOpen && !st.open {
			st.query = ""
		}
		st.wasOpen = st.open
		if props.Open != nil {
			*props.Open = st.open
			st.lastExtSet = st.open
		}
	})

	return changed
}

type fontPickerEntry struct {
	value string
	label string
}

func filterFontEntries(fonts []string, current, defaultLabel, rawQuery string) []fontPickerEntry {
	q := strings.ToLower(strings.TrimSpace(rawQuery))
	out := make([]fontPickerEntry, 0, min(len(fonts)+2, 64))

	if q == "" ||
		strings.Contains(strings.ToLower(defaultLabel), q) ||
		strings.Contains("系统默认 system default", q) {
		out = append(out, fontPickerEntry{value: "", label: defaultLabel})
	}

	pinned := ""
	if q == "" && current != "" {
		out = append(out, fontPickerEntry{value: current, label: current})
		pinned = strings.ToLower(current)
	}

	for _, name := range fonts {
		low := strings.ToLower(name)
		if pinned != "" && low == pinned {
			continue
		}
		if q != "" && !strings.Contains(low, q) {
			continue
		}
		out = append(out, fontPickerEntry{value: name, label: name})
	}
	return out
}
