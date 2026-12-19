package app

import (
	"time"

	"koma/internal/canvas"
	"koma/internal/icons"
)

const (
	// zoomIntentCloseDelay keeps hover-revealed zoom controls open while reaching for - / + / Fit.
	zoomIntentCloseDelay = 260 * time.Millisecond
)

// studioConsoleTool defines one directly-visible, zero-hover-delay tool button on Koma Studio's
// Unified Bottom Command Console (Arrow shares its slot with Line via the contextual property bar,
// matching Koma's capture overlay muscle memory 1:1).
type studioConsoleTool struct {
	tool       canvas.Tool
	ic         icons.IconPair
	groupBreak bool // inserts subtle spatial breathing room before this tool
}

var studioConsoleTools = []studioConsoleTool{
	{tool: canvas.ToolSelect, ic: icons.Select},
	{tool: canvas.ToolRect, ic: icons.Rect, groupBreak: true},
	{tool: canvas.ToolEllipse, ic: icons.Ellipse},
	{tool: canvas.ToolArrow, ic: icons.Arrow},
	{tool: canvas.ToolPen, ic: icons.Pen},
	{tool: canvas.ToolHighlighter, ic: icons.Highlighter},
	{tool: canvas.ToolText, ic: icons.Text},
	{tool: canvas.ToolCounter, ic: icons.Counter},
	{tool: canvas.ToolPixelate, ic: icons.Pixelate, groupBreak: true},
	{tool: canvas.ToolSpotlight, ic: icons.Spotlight},
	{tool: canvas.ToolLoupe, ic: icons.Loupe},
	{tool: canvas.ToolMeasure, ic: icons.Measure, groupBreak: true},
	{tool: canvas.ToolCrop, ic: icons.Crop},
	{tool: canvas.ToolCutout, ic: icons.Cutout},
}

// intentRevealState implements progressive disclosure ("Show controls by intent") with
// a calm close grace so secondary controls stay hidden at rest and never snap shut mid-reach.
type intentRevealState struct {
	open       bool
	leaveSince time.Time
}

func (r *intentRevealState) step(now time.Time, active bool, closeDelay time.Duration) (bool, time.Duration) {
	if active {
		r.open = true
		r.leaveSince = time.Time{}
		return true, 0
	}
	if !r.open {
		return false, 0
	}
	if r.leaveSince.IsZero() {
		r.leaveSince = now
		return true, closeDelay
	}
	elapsed := now.Sub(r.leaveSince)
	if elapsed >= closeDelay {
		r.open = false
		r.leaveSince = time.Time{}
		return false, 0
	}
	return true, closeDelay - elapsed
}
