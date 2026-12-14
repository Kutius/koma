package canvas

import (
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
)

func TestTextAnnotationSVGFontFamily(t *testing.T) {
	t.Run("DefaultFallback", func(t *testing.T) {
		ann := Annotation{
			ID:       1,
			Kind:     ToolText,
			Start:    PointF{X: 40, Y: 40},
			Color:    ui.Hex("#EF4444"),
			FontSize: 22,
			Text:     "默认字体",
		}
		svg := string(buildAnnotationsSVG(320, 200, []Annotation{ann}))
		if !strings.Contains(svg, `font-family="Segoe UI, Microsoft YaHei UI, sans-serif"`) {
			t.Fatalf("expected default font-family fallback in SVG, got:\n%s", svg)
		}
	})

	t.Run("CustomFontFilledAndOutline", func(t *testing.T) {
		for _, filled := range []bool{false, true} {
			ann := Annotation{
				ID:         2,
				Kind:       ToolText,
				Start:      PointF{X: 40, Y: 40},
				Color:      ui.Hex("#2563EB"),
				FontFamily: `Maple "Mono"`,
				FontSize:   24,
				Filled:     filled,
				Text:       "自定义字体",
			}
			svg := string(buildAnnotationsSVG(320, 200, []Annotation{ann}))
			want := `font-family="Maple Mono, Segoe UI, Microsoft YaHei UI, sans-serif"`
			if !strings.Contains(svg, want) {
				t.Fatalf("filled=%v: expected %s in SVG, got:\n%s", filled, want, svg)
			}
		}
	})
}
