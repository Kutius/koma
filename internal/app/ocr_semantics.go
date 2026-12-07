package app

import (
	"image"
	"math"
	"regexp"
	"strings"

	"koma/internal/canvas"
	"koma/internal/winapi"
)

var (
	reActionableURL = regexp.MustCompile(`(?i)^(?:https?://[^\s"'` + "`" + `<>()\[\]{}，。；、]+|www\.[A-Za-z0-9.\-]+\.[A-Za-z]{2,12}(?:/[^\s"'` + "`" + `<>()\[\]{}，。；、]*)?)$`)
)

// ExtractActionableURL returns a clean openable URL when the selected text is a single URL.
func ExtractActionableURL(raw string) (string, bool) {
	s := strings.TrimSpace(raw)
	if s == "" || strings.ContainsAny(s, " \t\r\n") {
		return "", false
	}
	s = strings.TrimRight(s, ".,;:!?)]}，。；：！？）】」》")
	if !reActionableURL.MatchString(s) {
		return "", false
	}
	lower := strings.ToLower(s)
	if strings.HasPrefix(lower, "www.") {
		return "https://" + s, true
	}
	return s, true
}

// SelectedRectsPx returns the tight pixel bounding rectangles for every active Live Text
// selection range, suitable for turning selected OCR text directly into redaction blocks.
func (s *liveTextState) SelectedRectsPx() []image.Rectangle {
	ranges := s.effectiveRanges()
	if len(ranges) == 0 || len(s.Lines) == 0 {
		return nil
	}
	var out []image.Rectangle
	for _, rg := range ranges {
		for li := rg.Start.Line; li <= rg.End.Line && li < len(s.Lines); li++ {
			ln := s.Lines[li]
			r0 := 0
			if li == rg.Start.Line {
				r0 = rg.Start.Rune
			}
			r1 := len(ln.Runes)
			if li == rg.End.Line {
				r1 = rg.End.Rune
			}
			if rc, ok := ln.spanRect(r0, r1); ok && rc.Dx() >= 2 && rc.Dy() >= 2 {
				out = append(out, rc)
			}
		}
	}
	return out
}

// redactPixelRects converts Live Text selection rectangles into tight mosaic/blur redaction
// annotations in a single undo step, using the session's active mosaic style and block size.
func (s *annotSession) redactPixelRects(rects []image.Rectangle, clip image.Rectangle) int {
	if len(rects) == 0 {
		return 0
	}
	bs := int(math.Round(s.blockSize))
	if bs < 6 {
		bs = 14
	}
	var added []canvas.Annotation
	for _, rc := range rects {
		pad := image.Rect(rc.Min.X-3, rc.Min.Y-2, rc.Max.X+3, rc.Max.Y+2)
		if !clip.Empty() {
			pad = pad.Intersect(clip)
		}
		if pad.Dx() < 4 || pad.Dy() < 4 {
			continue
		}
		s.nextAnnID++
		added = append(added, canvas.Annotation{
			ID:          s.nextAnnID,
			Kind:        canvas.ToolPixelate,
			Start:       canvas.PointF{X: float32(pad.Min.X), Y: float32(pad.Min.Y)},
			End:         canvas.PointF{X: float32(pad.Max.X), Y: float32(pad.Max.Y)},
			Color:       s.activeColor(),
			BlockSize:   winapi.ClampInt(bs, 6, 36),
			MosaicStyle: s.mosaicStyle,
		})
	}
	if len(added) == 0 {
		return 0
	}
	s.pushUndo()
	s.annotations = append(s.annotations, added...)
	s.selectedIdx = len(s.annotations) - 1
	s.markDirty()
	return len(added)
}
