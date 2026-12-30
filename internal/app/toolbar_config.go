package app

import (
	"slices"
	"strings"

	"koma/internal/canvas"
	"koma/internal/icons"
)

// OverlayToolbarItem identifies one customizable tool or action slot on the
// capture overlay toolbar (qq-main-bar). Unpinned items remain 1 click away in
// the unified "更多 (···)" popover and always keep their keyboard shortcuts.
type OverlayToolbarItem string

const (
	ToolbarItemRect        OverlayToolbarItem = "rect"
	ToolbarItemEllipse     OverlayToolbarItem = "ellipse"
	ToolbarItemArrow       OverlayToolbarItem = "arrow"
	ToolbarItemPen         OverlayToolbarItem = "pen"
	ToolbarItemHighlighter OverlayToolbarItem = "highlighter"
	ToolbarItemPixelate    OverlayToolbarItem = "pixelate"
	ToolbarItemSpotlight   OverlayToolbarItem = "spotlight"
	ToolbarItemLoupe       OverlayToolbarItem = "loupe"
	ToolbarItemText        OverlayToolbarItem = "text"
	ToolbarItemCounter     OverlayToolbarItem = "counter"
	ToolbarItemCutout      OverlayToolbarItem = "cutout"
	ToolbarItemMeasure     OverlayToolbarItem = "measure"

	ToolbarItemLongCapture OverlayToolbarItem = "long_capture"
	ToolbarItemStrip       OverlayToolbarItem = "strip"
	ToolbarItemOCR         OverlayToolbarItem = "ocr"
	ToolbarItemTranslate   OverlayToolbarItem = "translate"
	ToolbarItemPin         OverlayToolbarItem = "pin"
	ToolbarItemEditStudio  OverlayToolbarItem = "edit_studio"
	ToolbarItemSave        OverlayToolbarItem = "save"
)

// OverlayToolbarPreset selects a curated preset or custom item whitelist for
// the capture overlay toolbar.
type OverlayToolbarPreset string

const (
	OverlayToolbarPresetMinimal  OverlayToolbarPreset = "minimal"
	OverlayToolbarPresetStandard OverlayToolbarPreset = "standard"
	OverlayToolbarPresetFull     OverlayToolbarPreset = "full"
	OverlayToolbarPresetCustom   OverlayToolbarPreset = "custom"
)

type overlayToolbarGroup uint8

const (
	toolbarGroupTool overlayToolbarGroup = iota
	toolbarGroupAction
)

type overlayToolbarItemSpec struct {
	ID          OverlayToolbarItem
	Group       overlayToolbarGroup
	Tool        canvas.Tool // valid when Group == toolbarGroupTool
	LocalAction LocalAction // optional configurable shortcut for action items
	Icon        icons.IconPair
	Label       string // compact toolbar button & accessibility label
	MenuLabel   string // descriptive label in More popover & Settings
}

// overlayToolbarItemOrder defines the fixed canonical semantic order of all
// customizable overlay toolbar items (12 annotation tools + 6 workflow/output actions).
var overlayToolbarItemOrder = []overlayToolbarItemSpec{
	{ID: ToolbarItemRect, Group: toolbarGroupTool, Tool: canvas.ToolRect, Icon: icons.Rect, Label: "矩形", MenuLabel: "矩形"},
	{ID: ToolbarItemEllipse, Group: toolbarGroupTool, Tool: canvas.ToolEllipse, Icon: icons.Ellipse, Label: "椭圆", MenuLabel: "椭圆"},
	{ID: ToolbarItemArrow, Group: toolbarGroupTool, Tool: canvas.ToolArrow, Icon: icons.Arrow, Label: "箭头", MenuLabel: "箭头"},
	{ID: ToolbarItemPen, Group: toolbarGroupTool, Tool: canvas.ToolPen, Icon: icons.Pen, Label: "画笔", MenuLabel: "画笔"},
	{ID: ToolbarItemHighlighter, Group: toolbarGroupTool, Tool: canvas.ToolHighlighter, Icon: icons.Highlighter, Label: "荧光笔", MenuLabel: "荧光笔"},
	{ID: ToolbarItemPixelate, Group: toolbarGroupTool, Tool: canvas.ToolPixelate, Icon: icons.Pixelate, Label: "马赛克", MenuLabel: "马赛克"},
	{ID: ToolbarItemSpotlight, Group: toolbarGroupTool, Tool: canvas.ToolSpotlight, Icon: icons.Spotlight, Label: "聚光灯", MenuLabel: "聚光灯"},
	{ID: ToolbarItemLoupe, Group: toolbarGroupTool, Tool: canvas.ToolLoupe, Icon: icons.Loupe, Label: "放大镜", MenuLabel: "放大镜"},
	{ID: ToolbarItemText, Group: toolbarGroupTool, Tool: canvas.ToolText, Icon: icons.Text, Label: "文字", MenuLabel: "文字"},
	{ID: ToolbarItemCounter, Group: toolbarGroupTool, Tool: canvas.ToolCounter, Icon: icons.Counter, Label: "序号", MenuLabel: "序号"},
	{ID: ToolbarItemCutout, Group: toolbarGroupTool, Tool: canvas.ToolCutout, Icon: icons.Cutout, Label: "抽帧", MenuLabel: "抽帧"},
	{ID: ToolbarItemMeasure, Group: toolbarGroupTool, Tool: canvas.ToolMeasure, Icon: icons.Measure, Label: "测距", MenuLabel: "测距"},

	{ID: ToolbarItemLongCapture, Group: toolbarGroupAction, LocalAction: LocalActionLongCapture, Icon: icons.LongCapture, Label: "长截图", MenuLabel: "滚动长截图"},
	{ID: ToolbarItemStrip, Group: toolbarGroupAction, LocalAction: LocalActionStripFrame, Icon: icons.Strip, Label: "加入拼图", MenuLabel: "加入拼图"},
	{ID: ToolbarItemOCR, Group: toolbarGroupAction, LocalAction: LocalActionOCR, Icon: icons.OCR, Label: "提取文字", MenuLabel: "提取文字"},
	{ID: ToolbarItemTranslate, Group: toolbarGroupAction, LocalAction: LocalActionTranslate, Icon: icons.Translate, Label: "翻译", MenuLabel: "截图翻译"},
	{ID: ToolbarItemPin, Group: toolbarGroupAction, LocalAction: LocalActionPin, Icon: icons.Pin, Label: "贴图", MenuLabel: "贴图到桌面"},
	{ID: ToolbarItemEditStudio, Group: toolbarGroupAction, LocalAction: LocalActionEditStudio, Icon: icons.EditStudio, Label: "编辑", MenuLabel: "在工作台编辑"},
	{ID: ToolbarItemSave, Group: toolbarGroupAction, Icon: icons.Save, Label: "保存", MenuLabel: "保存"},
}

var (
	presetMinimalItems = []OverlayToolbarItem{
		ToolbarItemRect,
		ToolbarItemArrow,
		ToolbarItemPixelate,
		ToolbarItemText,
		ToolbarItemPin,
		ToolbarItemSave,
	}
	presetStandardItems = []OverlayToolbarItem{
		ToolbarItemRect,
		ToolbarItemEllipse,
		ToolbarItemArrow,
		ToolbarItemPen,
		ToolbarItemPixelate,
		ToolbarItemText,
		ToolbarItemLongCapture,
		ToolbarItemOCR,
		ToolbarItemPin,
		ToolbarItemSave,
	}
)

var (
	overlayToolbarSpecByID   map[OverlayToolbarItem]overlayToolbarItemSpec
	overlayToolbarItemByTool map[canvas.Tool]OverlayToolbarItem
)

func init() {
	overlayToolbarSpecByID = make(map[OverlayToolbarItem]overlayToolbarItemSpec, len(overlayToolbarItemOrder))
	overlayToolbarItemByTool = make(map[canvas.Tool]OverlayToolbarItem, 13)
	for _, spec := range overlayToolbarItemOrder {
		overlayToolbarSpecByID[spec.ID] = spec
		if spec.Group == toolbarGroupTool {
			overlayToolbarItemByTool[spec.Tool] = spec.ID
		}
	}
	// Line shares the Arrow slot (switching via the secondary property bar).
	overlayToolbarItemByTool[canvas.ToolLine] = ToolbarItemArrow
}

// OverlayToolbarConfig holds the immutable snapshot of the user's capture
// overlay toolbar preferences.
type OverlayToolbarConfig struct {
	Preset       OverlayToolbarPreset
	Pinned       map[OverlayToolbarItem]bool
	AutoHideUndo bool
}

func defaultOverlayToolbarConfig() OverlayToolbarConfig {
	return overlayToolbarConfigForPreset(OverlayToolbarPresetStandard, false)
}

func overlayToolbarItemsForPreset(preset OverlayToolbarPreset) []OverlayToolbarItem {
	switch preset {
	case OverlayToolbarPresetMinimal:
		return slices.Clone(presetMinimalItems)
	case OverlayToolbarPresetFull:
		out := make([]OverlayToolbarItem, len(overlayToolbarItemOrder))
		for i, s := range overlayToolbarItemOrder {
			out[i] = s.ID
		}
		return out
	default:
		return slices.Clone(presetStandardItems)
	}
}

func overlayToolbarConfigForPreset(preset OverlayToolbarPreset, autoHideUndo bool) OverlayToolbarConfig {
	switch preset {
	case OverlayToolbarPresetMinimal, OverlayToolbarPresetStandard, OverlayToolbarPresetFull:
	default:
		preset = OverlayToolbarPresetStandard
	}
	items := overlayToolbarItemsForPreset(preset)
	pinned := make(map[OverlayToolbarItem]bool, len(items))
	for _, id := range items {
		pinned[id] = true
	}
	return OverlayToolbarConfig{
		Preset:       preset,
		Pinned:       pinned,
		AutoHideUndo: autoHideUndo,
	}
}

func normalizeOverlayToolbarPreset(raw string) OverlayToolbarPreset {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case string(OverlayToolbarPresetMinimal):
		return OverlayToolbarPresetMinimal
	case string(OverlayToolbarPresetFull):
		return OverlayToolbarPresetFull
	case string(OverlayToolbarPresetCustom):
		return OverlayToolbarPresetCustom
	default:
		return OverlayToolbarPresetStandard
	}
}

func canonicalOverlayToolbarItems(pinned map[OverlayToolbarItem]bool) []OverlayToolbarItem {
	out := make([]OverlayToolbarItem, 0, len(pinned))
	for _, spec := range overlayToolbarItemOrder {
		if pinned[spec.ID] {
			out = append(out, spec.ID)
		}
	}
	return out
}

func matchOverlayToolbarPreset(pinned map[OverlayToolbarItem]bool) OverlayToolbarPreset {
	cur := canonicalOverlayToolbarItems(pinned)
	if slices.Equal(cur, presetMinimalItems) {
		return OverlayToolbarPresetMinimal
	}
	if slices.Equal(cur, presetStandardItems) {
		return OverlayToolbarPresetStandard
	}
	if len(cur) == len(overlayToolbarItemOrder) {
		return OverlayToolbarPresetFull
	}
	return OverlayToolbarPresetCustom
}

func overlayToolbarConfigFromPersisted(presetRaw string, itemsRaw []string, hasItems bool, autoHideUndo bool) OverlayToolbarConfig {
	preset := normalizeOverlayToolbarPreset(presetRaw)
	if preset != OverlayToolbarPresetCustom {
		return overlayToolbarConfigForPreset(preset, autoHideUndo)
	}
	if !hasItems {
		return overlayToolbarConfigForPreset(OverlayToolbarPresetStandard, autoHideUndo)
	}
	pinned := make(map[OverlayToolbarItem]bool, len(itemsRaw))
	for _, raw := range itemsRaw {
		id := OverlayToolbarItem(strings.ToLower(strings.TrimSpace(raw)))
		if _, ok := overlayToolbarSpecByID[id]; ok {
			pinned[id] = true
		}
	}
	return OverlayToolbarConfig{
		Preset:       matchOverlayToolbarPreset(pinned),
		Pinned:       pinned,
		AutoHideUndo: autoHideUndo,
	}
}

func (cfg OverlayToolbarConfig) Clone() OverlayToolbarConfig {
	pinned := make(map[OverlayToolbarItem]bool, len(cfg.Pinned))
	for k, v := range cfg.Pinned {
		if v {
			pinned[k] = true
		}
	}
	return OverlayToolbarConfig{
		Preset:       cfg.Preset,
		Pinned:       pinned,
		AutoHideUndo: cfg.AutoHideUndo,
	}
}

func (cfg OverlayToolbarConfig) IsPinned(id OverlayToolbarItem) bool {
	return cfg.Pinned[id]
}

func (cfg OverlayToolbarConfig) PinnedCounts() (tools, actions int) {
	for _, spec := range overlayToolbarItemOrder {
		if !cfg.Pinned[spec.ID] {
			continue
		}
		if spec.Group == toolbarGroupTool {
			tools++
		} else {
			actions++
		}
	}
	return tools, actions
}

func (cfg OverlayToolbarConfig) FoldedItems(excludeLongCapture bool) (tools, actions []overlayToolbarItemSpec) {
	for _, spec := range overlayToolbarItemOrder {
		if cfg.Pinned[spec.ID] {
			continue
		}
		if excludeLongCapture && spec.ID == ToolbarItemLongCapture {
			continue
		}
		if spec.Group == toolbarGroupTool {
			tools = append(tools, spec)
		} else {
			actions = append(actions, spec)
		}
	}
	return tools, actions
}

func (s overlayToolbarItemSpec) ShortcutDisplay(a *App) string {
	if s.Group == toolbarGroupTool {
		return s.Tool.Shortcut()
	}
	if s.ID == ToolbarItemSave {
		if isMacOS {
			return FormatHotkeyDisplay("Super+S")
		}
		return FormatHotkeyDisplay("Ctrl+S")
	}
	if s.LocalAction != "" && a != nil {
		if acc := a.LocalShortcut(s.LocalAction); acc != "" {
			return FormatHotkeyDisplay(acc)
		}
	}
	return ""
}

// estimateOverlayMainBarWidth predicts qq-main-bar's rendered DIP width before
// first-frame measurement so narrow customized toolbars align accurately to x1.
func estimateOverlayMainBarWidth(iconButtons, separators int, hasHDR, hasStripCount bool) float32 {
	// Horizontal padding (8+8) + icon buttons (32 + 2 gap each) + separators (9 + 4 gap each) + Done CTA (~86).
	w := float32(16) + float32(iconButtons)*34 + float32(separators)*13 + 86
	if hasHDR {
		w += 48
	}
	if hasStripCount {
		w += 22
	}
	return max(float32(170), w)
}

func overlayToolbarPresetLabel(p OverlayToolbarPreset) string {
	switch p {
	case OverlayToolbarPresetMinimal:
		return "极简"
	case OverlayToolbarPresetFull:
		return "全部"
	case OverlayToolbarPresetCustom:
		return "自定义"
	default:
		return "标准"
	}
}
