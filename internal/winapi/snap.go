package winapi

import (
	"cmp"
	"image"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

// SnapRect represents a structural UI element inside a top-level window in physical pixels.
type SnapRect struct {
	Title  string
	Bounds image.Rectangle
	Depth  int
}

// WindowSnapTarget represents a resolved candidate in the element-to-window snap hierarchy.
type WindowSnapTarget struct {
	Title        string
	Bounds       image.Rectangle
	IsWindow     bool
	CornerRadius int
	Maximized    bool
}

const (
	minSnapElemW = 20
	minSnapElemH = 18
	snapDedupePx = 4
)

func absInt(v int) int {
	if v < 0 {
		return -v
	}
	return v
}

func rectsNearEqual(a, b image.Rectangle, tol int) bool {
	return absInt(a.Min.X-b.Min.X) <= tol &&
		absInt(a.Min.Y-b.Min.Y) <= tol &&
		absInt(a.Max.X-b.Max.X) <= tol &&
		absInt(a.Max.Y-b.Max.Y) <= tol
}

// DedupeSnapRects clamps candidate rectangles to parentBounds, filters tiny fragments, and dedupes within 4px.
func DedupeSnapRects(parentBounds image.Rectangle, rects []SnapRect) []SnapRect {
	if parentBounds.Empty() || len(rects) == 0 {
		return nil
	}
	out := make([]SnapRect, 0, len(rects))
	for _, r := range rects {
		inter := r.Bounds.Intersect(parentBounds)
		if inter.Dx() < minSnapElemW || inter.Dy() < minSnapElemH || rectsNearEqual(inter, parentBounds, snapDedupePx) {
			continue
		}
		title := sanitizeSnapTitle(r.Title)
		if idx := slices.IndexFunc(out, func(o SnapRect) bool { return rectsNearEqual(o.Bounds, inter, snapDedupePx) }); idx >= 0 {
			if out[idx].Title == "" && title != "" {
				out[idx].Title = title
			}
			out[idx].Depth = max(out[idx].Depth, r.Depth)
			continue
		}
		out = append(out, SnapRect{Title: title, Bounds: inter, Depth: r.Depth})
	}
	return out
}

func sanitizeSnapTitle(s string) string {
	if s == "" {
		return ""
	}
	first, _ := utf8.DecodeRuneInString(s)
	last, _ := utf8.DecodeLastRuneInString(s)
	if strings.ContainsAny(s, "\r\n") || unicode.IsSpace(first) || unicode.IsSpace(last) {
		s = strings.TrimSpace(strings.ReplaceAll(strings.ReplaceAll(s, "\r", " "), "\n", " "))
		if s == "" {
			return ""
		}
	}
	if utf8.RuneCountInString(s) > 36 {
		return string([]rune(s)[:35]) + "…"
	}
	return s
}

func BuildSnapStack(win WindowInfo, elems []SnapRect, pt image.Point) []WindowSnapTarget {
	return BuildSnapStackSlices(win, elems, nil, pt)
}

func BuildSnapStackSlices(win WindowInfo, a, b []SnapRect, pt image.Point) []WindowSnapTarget {
	if win.Bounds.Empty() || !pt.In(win.Bounds) {
		return nil
	}
	var containing []SnapRect
	for _, list := range [][]SnapRect{a, b} {
		for _, e := range list {
			inter := e.Bounds.Intersect(win.Bounds)
			if inter.Dx() < minSnapElemW || inter.Dy() < minSnapElemH || !pt.In(inter) || rectsNearEqual(inter, win.Bounds, snapDedupePx) {
				continue
			}
			containing = append(containing, SnapRect{Title: sanitizeSnapTitle(e.Title), Bounds: inter, Depth: e.Depth})
		}
	}
	slices.SortFunc(containing, func(x, y SnapRect) int {
		ax := int64(x.Bounds.Dx()) * int64(x.Bounds.Dy())
		ay := int64(y.Bounds.Dx()) * int64(y.Bounds.Dy())
		if c := cmp.Compare(ax, ay); c != 0 {
			return c
		}
		return cmp.Compare(y.Depth, x.Depth)
	})

	stack := make([]WindowSnapTarget, 0, len(containing)+1)
	for _, c := range containing {
		if len(stack) > 0 && rectsNearEqual(stack[len(stack)-1].Bounds, c.Bounds, snapDedupePx) {
			if stack[len(stack)-1].Title == "" && c.Title != "" {
				stack[len(stack)-1].Title = c.Title
			}
			continue
		}
		stack = append(stack, WindowSnapTarget{Title: c.Title, Bounds: c.Bounds})
	}
	for i := range stack {
		if stack[i].Title == "" {
			stack[i].Title = win.Title
		}
	}
	return append(stack, WindowSnapTarget{
		Title: win.Title, Bounds: win.Bounds, IsWindow: true,
		CornerRadius: win.CornerRadius, Maximized: win.Maximized,
	})
}
