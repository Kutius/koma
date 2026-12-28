package app

import (
	"github.com/egoist/mygo/ui"

	"koma/internal/glasswork"
	"koma/internal/icons"
)

// glassToolBtnSizedInteract renders Koma's standard circular Liquid Glass icon button
// and reports left-click, right-click, and committed layout bounds.
func glassToolBtnSizedInteract(
	c *ui.Context,
	inks glasswork.InkColors,
	size, iconSize float32,
	ic icons.IconPair,
	label, tip string,
	active, danger bool,
	lensScope string,
) (clicked, rightClicked bool, bounds ui.Rect) {
	rad := size / 2
	btn := ui.Box(c).Size(size, size).Center().Radius(rad).
		Role(ui.RoleButton).Label(label).
		Cursor(ui.CursorPointer)
	glasswork.AttachTooltip(c, btn, tip)
	iconCol := inks.Primary
	if active {
		if lensScope == "" {
			btn.Background(inks.AccentFill).Border(1, inks.AccentBorder)
		}
		iconCol = inks.Accent
	} else if btn.Hovered() {
		if danger {
			btn.Background(inks.DangerFill)
			iconCol = inks.Danger
		} else {
			btn.Background(inks.Hover)
		}
	}
	btn.Transition(ui.ElementTransition{Colors: true, Animation: &glasswork.AnimColorFade})
	glasswork.ApplyLiquidButton(btn, glasswork.CompactButtonOpts())
	glyph := ic.For(active || btn.Pressed() || (danger && btn.Hovered()))
	btn.Children(func() {
		if active && lensScope != "" {
			glasswork.SlidingAccentLens(c, lensScope, rad, inks.AccentFill, inks.AccentBorder)
		}
		ui.Icon(c, glyph).Size(iconSize, iconSize).TextColor(iconCol).ContentTransition(glasswork.ContentIcon)
	})
	return btn.Clicked(), btn.RightClicked(), btn.Bounds()
}

// glassToolBtnSized renders Koma's standard circular Liquid Glass icon button
// (adopted from the capture overlay toolbar) at the given diameter and icon size.
func glassToolBtnSized(
	c *ui.Context,
	inks glasswork.InkColors,
	size, iconSize float32,
	ic icons.IconPair,
	label, tip string,
	active, danger bool,
	lensScope string,
) bool {
	clicked, _, _ := glassToolBtnSizedInteract(c, inks, size, iconSize, ic, label, tip, active, danger, lensScope)
	return clicked
}

// glassToolBtn renders the standard 32×32 (17px icon) toolbar icon button.
func glassToolBtn(c *ui.Context, inks glasswork.InkColors, ic icons.IconPair, label, tip string, active, danger bool) bool {
	return glassToolBtnSized(c, inks, 32, 17, ic, label, tip, active, danger, "")
}

// glassToolBtnScoped renders the standard 32×32 toolbar icon button with a sliding accent lens.
func glassToolBtnScoped(c *ui.Context, inks glasswork.InkColors, ic icons.IconPair, label, tip string, active, danger bool, lensScope string) bool {
	return glassToolBtnSized(c, inks, 32, 17, ic, label, tip, active, danger, lensScope)
}

// glassToolBtnSizedDisabled renders a muted placeholder when disabled or glassToolBtnSized when enabled.
func glassToolBtnSizedDisabled(c *ui.Context, inks glasswork.InkColors, size, iconSize float32, ic icons.IconPair, label, tip string, disabled bool) bool {
	if disabled {
		disBox := ui.Box(c).Size(size, size).Center().Radius(size / 2).Opacity(0.32)
		glasswork.AttachTooltipDisabled(c, disBox, tip)
		disBox.Children(func() {
			ui.Icon(c, ic.Idle).Size(iconSize, iconSize).TextColor(inks.Primary)
		})
		return false
	}
	return glassToolBtnSized(c, inks, size, iconSize, ic, label, tip, false, false, "")
}

// glassToolBtnDisabled renders the standard 32×32 toolbar icon button with a disabled state.
func glassToolBtnDisabled(c *ui.Context, inks glasswork.InkColors, ic icons.IconPair, label, tip string, disabled bool) bool {
	return glassToolBtnSizedDisabled(c, inks, 32, 17, ic, label, tip, disabled)
}

// glassMiniBtn renders a compact 24×24 (15px icon) Liquid Glass icon button
// shared by Pin floating bars, collapsed pin pills, Studio corner pills, and history cards.
func glassMiniBtn(c *ui.Context, inks glasswork.InkColors, ic icons.IconPair, tip string, active, danger bool) bool {
	return glassToolBtnSized(c, inks, 24, 15, ic, tip, tip, active, danger, "")
}

// glassChip renders Koma's standard compact pill chip button.
func glassChip(c *ui.Context, inks glasswork.InkColors, label string, active bool) bool {
	return glassChipScopedTip(c, inks, label, "", active, "")
}

// glassChipTip renders a compact pill chip button with a hover tooltip.
func glassChipTip(c *ui.Context, inks glasswork.InkColors, label, tip string, active bool) bool {
	return glassChipScopedTip(c, inks, label, tip, active, "")
}

// glassChipScoped renders Koma's standard compact pill chip button with an optional sliding accent lens.
func glassChipScoped(c *ui.Context, inks glasswork.InkColors, label string, active bool, lensScope string) bool {
	return glassChipScopedTip(c, inks, label, "", active, lensScope)
}

// glassChipScopedTip renders a compact pill chip button with an optional tooltip and sliding accent lens.
func glassChipScopedTip(c *ui.Context, inks glasswork.InkColors, label, tip string, active bool, lensScope string) bool {
	btn := ui.Row(c).Height(24).Padding(0, 9, 0, 9).Radius(12).AlignItems(ui.Center).Shrink(0).
		Role(ui.RoleButton).Label(label).Cursor(ui.CursorPointer)
	if tip != "" {
		glasswork.AttachTooltip(c, btn, tip)
	}
	fg := inks.Primary
	if active {
		if lensScope == "" {
			btn.Background(inks.AccentFill).Border(1, inks.AccentBorder)
		}
		fg = inks.Accent
	} else if btn.Hovered() {
		btn.Background(inks.Active)
	} else {
		btn.Background(inks.Hover)
	}
	btn.Transition(ui.ElementTransition{Colors: true, Animation: &glasswork.AnimColorFade})
	glasswork.ApplyLiquidButton(btn, glasswork.CompactButtonOpts())
	btn.Children(func() {
		if active && lensScope != "" {
			glasswork.SlidingAccentLens(c, lensScope, 12, inks.AccentFill, inks.AccentBorder)
		}
		ui.Text(c, label).FontSize(11.5).FontWeight(600).TextColor(fg).SingleLine()
	})
	return btn.Clicked()
}

// glassSep renders Koma's standard 1×18 vertical hairline divider inside floating glass bars.
func glassSep(c *ui.Context, inks glasswork.InkColors) {
	ui.Box(c).Size(1, 18).Background(inks.Hairline).Margin(0, 4, 0, 4)
}

// glassStepBtn renders a compact 22×22 glyph stepper button (e.g. font size − / +).
func glassStepBtn(c *ui.Context, inks glasswork.InkColors, glyph, label, tip string) bool {
	btn := ui.Box(c).Size(22, 22).Radius(11).Center().Shrink(0).
		Role(ui.RoleButton).Label(label).
		Cursor(ui.CursorPointer)
	glasswork.AttachTooltip(c, btn, tip)
	fg := inks.Primary
	if btn.Hovered() {
		btn.Background(inks.Hover)
		fg = inks.Accent
	}
	btn.Transition(ui.ElementTransition{Colors: true, Animation: &glasswork.AnimColorFade})
	glasswork.ApplyLiquidButton(btn, glasswork.CompactButtonOpts())
	btn.Children(func() {
		ui.Text(c, glyph).FontSize(13).FontWeight(700).TextColor(fg).SingleLine()
	})
	return btn.Clicked()
}

// glassCTABtn renders Koma's tinted primary Liquid Glass pill CTA button.
func glassCTABtn(
	c *ui.Context,
	key, text, label, tip string,
	ic *ui.SVG,
	h, iconSize, fontSize, padR, padL, gap, marginL float32,
	inks glasswork.InkColors,
	compact bool,
) bool {
	btn := ui.Row(c.Key(key)).
		Height(h).Padding(0, padR, 0, padL).Gap(gap).
		Radius(h / 2).AlignItems(ui.Center).Shrink(0).
		Role(ui.RoleButton).Label(label).
		Material(glasswork.Tinted(inks.CTABg)).
		Cursor(ui.CursorPointer)
	glasswork.AttachTooltip(c, btn, tip)
	if marginL > 0 {
		btn.Margin(0, 0, 0, marginL)
	}
	if compact {
		glasswork.ApplyLiquidButton(btn, glasswork.CompactButtonOpts())
	} else {
		glasswork.ApplyLiquidButton(btn, glasswork.PrimaryButtonOpts())
	}
	btn.Children(func() {
		ui.Icon(c, ic).Size(iconSize, iconSize).TextColor(inks.CTAFg).Shrink(0)
		ui.Text(c, text).FontSize(fontSize).FontWeight(600).TextColor(inks.CTAFg).SingleLine().Shrink(0)
	})
	return btn.Clicked()
}
