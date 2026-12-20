package canvas

import (
	"math"
	"strings"
	"sync"

	"github.com/egoist/mygo/ui"
)

const (
	// TextLineHeightFactor is the unified line-height multiplier shared by the inline
	// TextArea editor, live Painter rendering, Annotation.Bounds, and SVG/PNG export.
	// 1.36 accommodates both Latin and CJK ascender+descender spans without mid-typing shifts.
	TextLineHeightFactor float32 = 1.36

	// TextAnnotationWeight is the unified font weight across inline editing, plain text,
	// pill-backed text, and exported SVG/PNG so toggling 底色 never shifts glyph advances.
	TextAnnotationWeight int = 600
)

// TextMetrics holds exact shaped geometry for a ToolText annotation at a given pixel size.
// All coordinates (InkTop, InkBot, PillX, PillY, and Lines[i]) are relative to the
// annotation's invariant top-left text origin (Start.X, Start.Y).
type TextMetrics struct {
	Lines  []ui.TextLine
	Width  float32
	Height float32
	InkTop float32
	InkBot float32
	PadX   float32
	PadY   float32
	Rad    float32
	PillX  float32
	PillY  float32
	PillW  float32
	PillH  float32
}

type plainTextCacheKey struct {
	text       string
	family     string
	sizeBits   uint32
	weight     int
	lineHBits  uint32
}

type plainTextCacheEntry struct {
	layout *ui.TextLayout
	lines  []ui.TextLine
	width  float32
	height float32
}

type richTextCacheKey struct {
	text      string
	family    string
	sizeBits  uint32
	weight    int
	lineHBits uint32
	color     ui.Color
	stroke    ui.TextStroke
	shadow    ui.TextShadow
}

const textLayoutCacheMax = 64

var (
	plainTextCacheMu sync.Mutex
	plainTextCache   = make(map[plainTextCacheKey]plainTextCacheEntry, 16)

	richTextCacheMu sync.Mutex
	richTextCache   = make(map[richTextCacheKey]*ui.TextLayout, 16)
)

func normalizeAnnotationText(raw string) string {
	txt := strings.ReplaceAll(raw, "\r\n", "\n")
	txt = strings.TrimRight(txt, "\n")
	if txt == "" {
		return "Text"
	}
	return txt
}

func shapePlainTextCached(txt, family string, size float32) plainTextCacheEntry {
	if size < 1 {
		size = 1
	}
	key := plainTextCacheKey{
		text:      txt,
		family:    family,
		sizeBits:  math.Float32bits(size),
		weight:    TextAnnotationWeight,
		lineHBits: math.Float32bits(TextLineHeightFactor),
	}
	plainTextCacheMu.Lock()
	if ent, ok := plainTextCache[key]; ok {
		plainTextCacheMu.Unlock()
		return ent
	}
	plainTextCacheMu.Unlock()

	font := ui.Font{
		Family:     family,
		Size:       size,
		Weight:     TextAnnotationWeight,
		LineHeight: TextLineHeightFactor,
	}
	l := ui.ShapeText(txt, font, 0)
	w, h := l.Size()
	ent := plainTextCacheEntry{
		layout: l,
		lines:  l.Lines(),
		width:  w,
		height: h,
	}

	plainTextCacheMu.Lock()
	if len(plainTextCache) >= textLayoutCacheMax {
		clear(plainTextCache)
	}
	plainTextCache[key] = ent
	plainTextCacheMu.Unlock()
	return ent
}

func shapeRichTextCached(txt, family string, size float32, col ui.Color, stroke ui.TextStroke, shadow ui.TextShadow) *ui.TextLayout {
	if size < 1 {
		size = 1
	}
	key := richTextCacheKey{
		text:      txt,
		family:    family,
		sizeBits:  math.Float32bits(size),
		weight:    TextAnnotationWeight,
		lineHBits: math.Float32bits(TextLineHeightFactor),
		color:     col,
		stroke:    stroke,
		shadow:    shadow,
	}
	richTextCacheMu.Lock()
	if l, ok := richTextCache[key]; ok {
		richTextCacheMu.Unlock()
		return l
	}
	richTextCacheMu.Unlock()

	font := ui.Font{
		Family:     family,
		Size:       size,
		Weight:     TextAnnotationWeight,
		LineHeight: TextLineHeightFactor,
	}
	span := ui.Span{
		Text:   txt,
		Font:   family,
		Size:   size,
		Weight: TextAnnotationWeight,
		Color:  col,
		Stroke: stroke,
		Shadow: shadow,
	}
	l := ui.ShapeRichText([]ui.Span{span}, font, 0)

	richTextCacheMu.Lock()
	if len(richTextCache) >= textLayoutCacheMax {
		clear(richTextCache)
	}
	richTextCache[key] = l
	richTextCacheMu.Unlock()
	return l
}

// MeasureTextBlock shapes arbitrary text using Koma's unified annotation font settings
// and returns its exact rendered width and height in DIPs.
func MeasureTextBlock(txt, family string, size float32) (width, height float32) {
	if txt == "" {
		ent := shapePlainTextCached(" ", family, size)
		return 0, ent.height
	}
	ent := shapePlainTextCached(strings.ReplaceAll(txt, "\r\n", "\n"), family, size)
	return ent.width, ent.height
}

// TextLineHeight returns the single-line logical height for Koma's unified text annotation style.
func TextLineHeight(family string, size float32) float32 {
	ent := shapePlainTextCached(" ", family, size)
	if len(ent.lines) > 0 && ent.lines[0].Rect.H > 0 {
		return ent.lines[0].Rect.H
	}
	return max(1, size) * TextLineHeightFactor
}

// MeasureTextAnnotation returns exact shaped metrics for a ToolText annotation in image-pixel space.
func MeasureTextAnnotation(a Annotation) TextMetrics {
	return MeasureTextAnnotationAtScale(a, 1.0)
}

// MeasureTextAnnotationAtScale returns exact shaped metrics for a ToolText annotation at the given zoom.
// The pill rectangle wraps the font's optical ink bounds [InkTop, InkBot] symmetrically with (PadX, PadY),
// so toggling Filled never shifts the text origin (Start.X, Start.Y) and every font centers naturally.
func MeasureTextAnnotationAtScale(a Annotation, zoom float32) TextMetrics {
	if zoom <= 0 {
		zoom = 1.0
	}
	fs := ClampFontSizePx(a.FontSize)
	size := max(float32(1), fs*zoom)
	txt := normalizeAnnotationText(a.Text)
	ent := shapePlainTextCached(txt, a.FontFamily, size)

	inkTop := float32(0)
	inkBot := ent.height
	if len(ent.lines) > 0 {
		first := ent.lines[0]
		last := ent.lines[len(ent.lines)-1]
		inkTop = first.Baseline - first.Ascent
		if inkTop < 0 {
			inkTop = 0
		} else if inkTop > first.Rect.H*0.5 {
			inkTop = first.Rect.H * 0.5
		}
		inkBot = last.Baseline + last.Descent
		if minBot := inkTop + size*0.8; inkBot < minBot {
			inkBot = minBot
		}
	}

	padX := max(float32(10), fs*0.48) * zoom
	padY := max(float32(5.5), fs*0.28) * zoom
	rad := min(float32(10), max(float32(6), fs*0.34)) * zoom

	contentW := max(ent.width, size*0.5)
	return TextMetrics{
		Lines:  ent.lines,
		Width:  ent.width,
		Height: ent.height,
		InkTop: inkTop,
		InkBot: inkBot,
		PadX:   padX,
		PadY:   padY,
		Rad:    rad,
		PillX:  -padX,
		PillY:  inkTop - padY,
		PillW:  contentW + padX*2,
		PillH:  (inkBot - inkTop) + padY*2,
	}
}
