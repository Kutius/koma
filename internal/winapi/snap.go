package winapi

import (
	"image"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"
)

// SnapRect represents a structural UI element or sub-region inside a top-level
// window in virtual-desktop physical pixel coordinates.
type SnapRect struct {
	Title  string
	Bounds image.Rectangle
	Depth  int
}

// WindowSnapTarget represents a resolved candidate in the element-to-window
// snap hierarchy at a cursor point.
type WindowSnapTarget struct {
	Title        string
	Bounds       image.Rectangle
	IsWindow     bool
	CornerRadius int // logical DIP corner radius when IsWindow is true (0, 4, or 8)
	Maximized    bool
}

const (
	minSnapElemW = 20
	minSnapElemH = 18
	snapDedupePx = 4
)

func rectsNearEqual(a, b image.Rectangle, tol int) bool {
	return absInt(a.Min.X-b.Min.X) <= tol &&
		absInt(a.Min.Y-b.Min.Y) <= tol &&
		absInt(a.Max.X-b.Max.X) <= tol &&
		absInt(a.Max.Y-b.Max.Y) <= tol
}

func absInt(v int) int {
	if v < 0 {
		return -v
	}
	return v
}

// DedupeSnapRects clamps candidate element rectangles to parentBounds, filters
// degenerate/tiny fragments, and removes near-duplicate boxes within 4px.
func DedupeSnapRects(parentBounds image.Rectangle, rects []SnapRect) []SnapRect {
	if parentBounds.Empty() || len(rects) == 0 {
		return nil
	}
	out := make([]SnapRect, 0, len(rects))
	for _, r := range rects {
		inter := r.Bounds.Intersect(parentBounds)
		if inter.Dx() < minSnapElemW || inter.Dy() < minSnapElemH {
			continue
		}
		if rectsNearEqual(inter, parentBounds, snapDedupePx) {
			continue
		}
		title := sanitizeSnapTitle(r.Title)
		dupIdx := -1
		for i := range out {
			if rectsNearEqual(out[i].Bounds, inter, snapDedupePx) {
				dupIdx = i
				break
			}
		}
		if dupIdx >= 0 {
			// Prefer a non-empty descriptive label or shallower container on ties.
			if out[dupIdx].Title == "" && title != "" {
				out[dupIdx].Title = title
			}
			if r.Depth > out[dupIdx].Depth {
				out[dupIdx].Depth = r.Depth
			}
			continue
		}
		out = append(out, SnapRect{
			Title:  title,
			Bounds: inter,
			Depth:  r.Depth,
		})
	}
	return out
}

func sanitizeSnapTitle(s string) string {
	if s == "" {
		return ""
	}
	// Fast path: already-sanitized single-line titles require zero allocations.
	needsClean := strings.IndexByte(s, '\r') >= 0 || strings.IndexByte(s, '\n') >= 0
	if !needsClean {
		first, _ := utf8.DecodeRuneInString(s)
		last, _ := utf8.DecodeLastRuneInString(s)
		if unicode.IsSpace(first) || unicode.IsSpace(last) {
			needsClean = true
		}
	}
	if needsClean {
		s = strings.TrimSpace(strings.ReplaceAll(strings.ReplaceAll(s, "\r", " "), "\n", " "))
		if s == "" {
			return ""
		}
	}
	if utf8.RuneCountInString(s) > 36 {
		runes := []rune(s)
		return string(runes[:35]) + "…"
	}
	return s
}

// BuildSnapStack builds the ordered containment hierarchy at physical point pt
// inside top-level window win, from the most specific inner element (index 0)
// outward to the full top-level window (last index).
func BuildSnapStack(win WindowInfo, elems []SnapRect, pt image.Point) []WindowSnapTarget {
	return BuildSnapStackSlices(win, elems, nil, pt)
}

// BuildSnapStackSlices builds the snap containment hierarchy from two read-only
// candidate slices (e.g. shallow + point-probed caches) without requiring the
// caller to allocate a merged intermediate slice.
func BuildSnapStackSlices(win WindowInfo, a, b []SnapRect, pt image.Point) []WindowSnapTarget {
	if win.Bounds.Empty() || !pt.In(win.Bounds) {
		return nil
	}

	var containing []SnapRect
	collect := func(elems []SnapRect) {
		for _, e := range elems {
			inter := e.Bounds.Intersect(win.Bounds)
			if inter.Dx() < minSnapElemW || inter.Dy() < minSnapElemH {
				continue
			}
			if !pt.In(inter) {
				continue
			}
			if rectsNearEqual(inter, win.Bounds, snapDedupePx) {
				continue
			}
			containing = append(containing, SnapRect{
				Title:  sanitizeSnapTitle(e.Title),
				Bounds: inter,
				Depth:  e.Depth,
			})
		}
	}
	collect(a)
	collect(b)

	sort.Slice(containing, func(i, j int) bool {
		ai := int64(containing[i].Bounds.Dx()) * int64(containing[i].Bounds.Dy())
		aj := int64(containing[j].Bounds.Dx()) * int64(containing[j].Bounds.Dy())
		if ai != aj {
			return ai < aj
		}
		return containing[i].Depth > containing[j].Depth
	})

	stack := make([]WindowSnapTarget, 0, len(containing)+1)
	for _, c := range containing {
		if len(stack) > 0 && rectsNearEqual(stack[len(stack)-1].Bounds, c.Bounds, snapDedupePx) {
			if stack[len(stack)-1].Title == "" && c.Title != "" {
				stack[len(stack)-1].Title = c.Title
			}
			continue
		}
		stack = append(stack, WindowSnapTarget{
			Title:    c.Title,
			Bounds:   c.Bounds,
			IsWindow: false,
		})
	}
	for i := range stack {
		if stack[i].Title == "" {
			stack[i].Title = win.Title
		}
	}

	// Outermost target is always the full top-level window itself.
	stack = append(stack, WindowSnapTarget{
		Title:        win.Title,
		Bounds:       win.Bounds,
		IsWindow:     true,
		CornerRadius: win.CornerRadius,
		Maximized:    win.Maximized,
	})
	return stack
}
