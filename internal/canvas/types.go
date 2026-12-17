package canvas

import (
	"image"
	"math"
	"slices"
	"strings"

	"github.com/egoist/mygo/ui"
)

// Tool identifies the active interactive tool in the Koma editor.
type Tool int

const (
	ToolSelect Tool = iota
	ToolArrow
	ToolLine
	ToolRect
	ToolEllipse
	ToolPen
	ToolHighlighter
	ToolText
	ToolCounter
	ToolPixelate
	ToolSpotlight
	ToolLoupe
	ToolMeasure
	ToolCrop
	ToolCutout
)

var toolMeta = [...]struct {
	name     string
	shortcut string
}{
	ToolSelect:      {"选择", "V"},
	ToolArrow:       {"箭头", "A"},
	ToolLine:        {"直线", "L"},
	ToolRect:        {"矩形", "R"},
	ToolEllipse:     {"椭圆", "O"},
	ToolPen:         {"画笔", "P"},
	ToolHighlighter: {"荧光笔", "H"},
	ToolText:        {"文字", "T"},
	ToolCounter:     {"序号", "N"},
	ToolPixelate:    {"马赛克", "X"},
	ToolSpotlight:   {"聚光灯", "S"},
	ToolLoupe:       {"放大镜", "Z"},
	ToolMeasure:     {"测距", "M"},
	ToolCrop:        {"裁剪", "C"},
	ToolCutout:      {"抽帧", "K"},
}

func (t Tool) Name() string {
	if int(t) >= 0 && int(t) < len(toolMeta) {
		return toolMeta[t].name
	}
	return "工具"
}

func (t Tool) Shortcut() string {
	if int(t) >= 0 && int(t) < len(toolMeta) {
		return toolMeta[t].shortcut
	}
	return ""
}

// ToolCount returns the total number of defined annotation/editor tools.
func ToolCount() int { return len(toolMeta) }

// PointF is a 2D point in image pixel coordinates.
type PointF struct {
	X, Y float32
}

// MosaicStyle selects the visual finish of ToolPixelate redaction regions.
type MosaicStyle int

const (
	MosaicCrystal MosaicStyle = iota // 晶格：现代琉璃压花磨砂马赛克（默认）
	MosaicBlur                       // 模糊：液态圆角高斯模糊
	MosaicPixel                      // 像素：经典圆角像素马赛克
	MosaicRedact                     // 遮盖：不可逆净色磨砂脱敏胶囊
)

var mosaicStyleNames = [...]string{
	MosaicCrystal: "晶格",
	MosaicBlur:    "模糊",
	MosaicPixel:   "像素",
	MosaicRedact:  "遮盖",
}

func (s MosaicStyle) Name() string {
	if int(s) >= 0 && int(s) < len(mosaicStyleNames) {
		return mosaicStyleNames[s]
	}
	return "晶格"
}

// Annotation represents a single vector or raster-region annotation in image coordinates.
type Annotation struct {
	ID             int
	Kind           Tool
	Start          PointF
	End            PointF
	Points         []PointF // used by ToolPen, ToolHighlighter
	Color          ui.Color
	StrokeWidth    float32
	Filled         bool        // Rect/Ellipse filled translucent; Text pill background
	Rounded        bool        // Rect rounded corners
	CornerRadius   float32     // Custom image-pixel corner radius for ToolRect/ToolSpotlight (0 = default)
	Text           string      // ToolText
	FontFamily     string      // ToolText custom font family ("" = system default)
	FontSize       float32     // ToolText / ToolCounter radius
	CounterNum     int         // ToolCounter
	BlockSize      int         // ToolPixelate intensity (px)
	MosaicStyle    MosaicStyle // ToolPixelate visual finish
	LoupeZoom      float32     // ToolLoupe magnification (2.0 / 3.0 / 4.0)
	LoupeRect      bool        // ToolLoupe: false = circular lens, true = rounded rect
	LoupePixelated bool        // ToolLoupe: nearest-neighbor pixel grid vs smooth
	LoupeTarget    PointF      // ToolLoupe detached focal center when HasLoupeTarget is true
	HasLoupeTarget bool        // ToolLoupe detached callout mode
	MeasLeft       int
	MeasRight      int
	MeasTop        int
	MeasBottom     int
}

// ClampLoupeZoom normalizes a ToolLoupe magnification factor to [1.5, 6.0] (default 2.0).
func ClampLoupeZoom(z float32) float32 {
	if z <= 0 {
		return 2.0
	}
	return min(float32(6.0), max(float32(1.5), z))
}

// LoupeFocusCenter returns the image-pixel center point magnified by a ToolLoupe annotation.
func LoupeFocusCenter(a Annotation) PointF {
	if a.HasLoupeTarget {
		return a.LoupeTarget
	}
	minX, minY, maxX, maxY := a.Bounds()
	return PointF{X: (minX + maxX) * 0.5, Y: (minY + maxY) * 0.5}
}

// LoupeZoomSteps lists the curated optical magnification stops.
var LoupeZoomSteps = []float32{2.0, 3.0, 4.0}

// Bounds returns the normalized bounding box of the annotation in image pixel coordinates.
func (a Annotation) Bounds() (minX, minY, maxX, maxY float32) {
	switch a.Kind {
	case ToolPen, ToolHighlighter:
		if len(a.Points) == 0 {
			return a.Start.X, a.Start.Y, a.End.X, a.End.Y
		}
		minX, maxX = a.Points[0].X, a.Points[0].X
		minY, maxY = a.Points[0].Y, a.Points[0].Y
		for _, pt := range a.Points[1:] {
			minX, maxX = min(minX, pt.X), max(maxX, pt.X)
			minY, maxY = min(minY, pt.Y), max(maxY, pt.Y)
		}
		pad := a.StrokeWidth * 0.6
		return minX - pad, minY - pad, maxX + pad, maxY + pad
	case ToolCounter:
		r := CounterRadius(a) + 1.5
		return a.Start.X - r, a.Start.Y - r, a.Start.X + r, a.Start.Y + r
	case ToolText:
		fs := ClampFontSizePx(a.FontSize)
		lines := strings.Split(strings.ReplaceAll(a.Text, "\r\n", "\n"), "\n")
		maxW := fs * 1.6
		for _, line := range lines {
			maxW = max(maxW, estimateTextWidth(line, fs))
		}
		_, padX, padY, _, pillW, pillH := computeTextPillMetrics(fs, maxW, len(lines))
		px, py := a.Start.X-padX, a.Start.Y-padY
		return px, py, px + pillW, py + pillH
	case ToolMeasure:
		return float32(a.MeasLeft), float32(a.MeasTop), float32(a.MeasRight), float32(a.MeasBottom)
	default:
		return min(a.Start.X, a.End.X), min(a.Start.Y, a.End.Y), max(a.Start.X, a.End.X), max(a.Start.Y, a.End.Y)
	}
}

// Translate moves an annotation by (dx, dy) in image pixel coordinates.
func (a *Annotation) Translate(dx, dy float32) {
	a.Start.X += dx
	a.Start.Y += dy
	a.End.X += dx
	a.End.Y += dy
	for i := range a.Points {
		a.Points[i].X += dx
		a.Points[i].Y += dy
	}
	if a.Kind == ToolLoupe && a.HasLoupeTarget {
		a.LoupeTarget.X += dx
		a.LoupeTarget.Y += dy
	}
	if a.Kind == ToolMeasure {
		a.MeasLeft += int(dx)
		a.MeasRight += int(dx)
		a.MeasTop += int(dy)
		a.MeasBottom += int(dy)
	}
}

// Clone deep-copies an annotation.
func (a Annotation) Clone() Annotation {
	out := a
	out.Points = slices.Clone(a.Points)
	return out
}

// EffectiveCornerRadius returns the clamped image-pixel corner radius for box
// annotations (ToolRect and ToolSpotlight), matching live and export rendering 1:1.
func EffectiveCornerRadius(a Annotation, w, h float32) float32 {
	if w <= 0 || h <= 0 {
		return 0
	}
	maxR := min(w, h) * 0.5
	switch a.Kind {
	case ToolRect:
		if !a.Rounded {
			return 0
		}
		if a.CornerRadius > 0 {
			return min(a.CornerRadius, maxR)
		}
		// Modern micro-rounded default (5 px), smoothly tapering on small boxes so tiny
		// callout rectangles never collapse into pills or circles.
		return min(float32(5), min(w, h)*0.26)
	case ToolSpotlight:
		rad := a.CornerRadius
		if rad <= 0 {
			rad = 6
		}
		return min(rad, maxR)
	default:
		return 0
	}
}

// computeTextPillMetrics returns unified symmetric layout metrics in image-pixel space
// for ToolText bounds, live painter rendering, and SVG/PNG export.
func computeTextPillMetrics(fs, maxLineW float32, lineCount int) (lineH, padX, padY, rad, pillW, pillH float32) {
	lineCount = max(1, lineCount)
	lineH = fs * 1.32
	padX = max(float32(10), fs*0.48)
	padY = max(float32(5.5), fs*0.28)
	rad = min(float32(10), max(float32(6), fs*0.34))
	pillW = maxLineW + padX*2
	contentH := float32(lineCount-1)*lineH + fs*1.18
	pillH = contentH + padY*2
	return lineH, padX, padY, rad, pillW, pillH
}

// PaletteSwatch is a curated color swatch for annotation tools.
type PaletteSwatch struct {
	Name  string
	Color ui.Color
}

var FontSizeSteps = []float32{12, 14, 16, 18, 20, 22, 26, 30, 36, 44, 54, 64, 72}

// StrokeWidthStep defines a single curated stroke-width stop for annotation tools.
type StrokeWidthStep struct {
	Dot   float32
	Width float32
	Label string
}

var StrokeWidthSteps = []StrokeWidthStep{
	{4, 1.5, "极细"},
	{6, 3, "细"},
	{8, 5, "中"},
	{10, 8, "粗"},
	{12, 12, "特粗"},
}

var CounterSizeSteps = []struct {
	Radius float32
	Label  string
}{
	{11, "小"},
	{14, "中"},
	{19, "大"},
}

const (
	MinFontSize         float32 = 12
	MaxFontSize         float32 = 72
	MaxPhysicalFontSize float32 = 240
)

func ClampFontSize(fs float32) float32 {
	if fs <= 0 {
		return 22
	}
	return min(MaxFontSize, max(MinFontSize, fs))
}

// ClampFontSizePx normalizes physical image-pixel font sizes (supporting HiDPI / Retina 2x–3x).
func ClampFontSizePx(fs float32) float32 {
	if fs <= 0 {
		return 22
	}
	return min(MaxPhysicalFontSize, max(MinFontSize, fs))
}

func stepStop[T any](stops []T, val func(T) float32, cur, eps float32, delta int) float32 {
	if len(stops) == 0 {
		return cur
	}
	if delta > 0 {
		for _, s := range stops {
			if v := val(s); v > cur+eps {
				return v
			}
		}
		return val(stops[len(stops)-1])
	}
	for i := len(stops) - 1; i >= 0; i-- {
		if v := val(stops[i]); v < cur-eps {
			return v
		}
	}
	return val(stops[0])
}

func StepFontSize(cur float32, delta int) float32 {
	return stepStop(FontSizeSteps, func(v float32) float32 { return v }, ClampFontSize(cur), 0.5, delta)
}

func StepStrokeWidth(cur float32, delta int) float32 {
	return stepStop(StrokeWidthSteps, func(s StrokeWidthStep) float32 { return s.Width }, cur, 0.25, delta)
}

func CounterRadius(a Annotation) float32 {
	if a.FontSize <= 0 {
		return 14
	}
	return min(float32(78), max(float32(10), a.FontSize))
}

// RelativeLuminance returns WCAG 2.1 relative luminance in [0, 1] for an sRGB color.
func RelativeLuminance(c ui.Color) float64 {
	lin := func(u uint8) float64 {
		v := float64(u) / 255.0
		if v <= 0.03928 {
			return v / 12.92
		}
		return math.Pow((v+0.055)/1.055, 2.4)
	}
	return 0.2126*lin(c.R) + 0.7152*lin(c.G) + 0.0722*lin(c.B)
}

// ContrastRatio computes the WCAG 2.1 contrast ratio in [1, 21] between a and b.
func ContrastRatio(a, b ui.Color) float64 {
	la, lb := RelativeLuminance(a), RelativeLuminance(b)
	return (max(la, lb) + 0.05) / (min(la, lb) + 0.05)
}

func IsLightColor(c ui.Color) bool { return RelativeLuminance(c) > 0.34 }

func ContrastInk(bg ui.Color) ui.Color {
	if IsLightColor(bg) {
		return ui.Hex("#0F172A")
	}
	return ui.Hex("#FFFFFF")
}

func TextHaloColor(fg ui.Color) ui.Color {
	if IsLightColor(fg) {
		return ui.RGBA(14, 18, 28, 0.88)
	}
	return ui.RGBA(255, 255, 255, 0.94)
}

func PillBorderColor(bg ui.Color) ui.Color {
	lum := RelativeLuminance(bg)
	switch {
	case lum > 0.72:
		return ui.RGBA(15, 23, 42, 0.18)
	case lum < 0.08:
		return ui.RGBA(255, 255, 255, 0.22)
	case lum > 0.34:
		return ui.RGBA(15, 23, 42, 0.12)
	default:
		return ui.RGBA(255, 255, 255, 0.18)
	}
}

func InlineEditorBackdrop(fg ui.Color) ui.Color {
	if IsLightColor(fg) {
		return ui.RGBA(18, 20, 26, 0.88)
	}
	return ui.RGBA(252, 252, 254, 0.94)
}

// HighlighterAlpha tunes translucent marker opacity by luminance so underlying
// text stays effortlessly legible while bright inks remain vivid.
func HighlighterAlpha(c ui.Color) float32 {
	if IsLightColor(c) {
		return 0.34
	}
	return 0.26
}

func loupeAccentColor(c ui.Color) ui.Color {
	if c.A == 0 {
		return ui.Hex("#FFFFFF")
	}
	return c
}

func counterRingColor(c ui.Color) ui.Color {
	if RelativeLuminance(c) > 0.72 {
		return ui.RGBA(15, 23, 42, 0.28)
	}
	return ui.Hex("#FFFFFF")
}

// DefaultPalette provides a curated, optically balanced modern editorial palette
// (Apple/Linear/CleanShot inspired) tuned for crisp legibility on both light and dark UIs.
var DefaultPalette = []PaletteSwatch{
	{Name: "绯红", Color: ui.Hex("#DA353B")},
	{Name: "琥珀", Color: ui.Hex("#F59B23")},
	{Name: "明黄", Color: ui.Hex("#F2C94C")},
	{Name: "翡翠", Color: ui.Hex("#2CC278")},
	{Name: "晴空", Color: ui.Hex("#286CF0")},
	{Name: "鸢尾", Color: ui.Hex("#7B5AF0")},
	{Name: "玫瑰", Color: ui.Hex("#D6356C")},
	{Name: "纯白", Color: ui.Hex("#FFFFFF")},
	{Name: "石墨", Color: ui.Hex("#1E2028")},
}

// Snapshot stores an undoable state of the document.
type Snapshot struct {
	Image       *image.RGBA
	Annotations []Annotation
	NextCounter int
}

func CloneAnnotations(in []Annotation) []Annotation {
	if len(in) == 0 {
		return nil
	}
	out := make([]Annotation, len(in))
	for i, a := range in {
		out[i] = a.Clone()
	}
	return out
}
