package app

import (
	"image"
	"math"
	"net/url"
	"regexp"
	"strings"

	"koma/internal/canvas"
	"koma/internal/winapi"
)

var (
	reActionableURL = regexp.MustCompile(`(?i)^(?:https?://[^\s"'` + "`" + `<>()\[\]{}，。；、]+|www\.[A-Za-z0-9.\-]+\.[A-Za-z]{2,12}(?:/[^\s"'` + "`" + `<>()\[\]{}，。；、]*)?)$`)
)

// ExtractActionableURL returns a clean openable http/https URL when the selected text is a single URL.
func ExtractActionableURL(raw string) (string, bool) {
	s := strings.TrimSpace(raw)
	if s == "" || strings.ContainsAny(s, " \t\r\n") {
		return "", false
	}
	s = strings.TrimRight(s, ".,;:!?)]}，。；：！？）】」》")
	if !reActionableURL.MatchString(s) {
		return "", false
	}
	if strings.HasPrefix(strings.ToLower(s), "www.") {
		s = "https://" + s
	}
	u, err := url.Parse(s)
	if err != nil || u.Host == "" || u.Hostname() == "" {
		return "", false
	}
	if scheme := strings.ToLower(u.Scheme); scheme != "http" && scheme != "https" {
		return "", false
	}
	return s, true
}

// SelectedRectsPx returns the tight pixel bounding rectangles for every active Live Text
// selection range, suitable for turning selected OCR text directly into redaction blocks.
func (s *liveTextState) SelectedRectsPx() []image.Rectangle {
	rects := s.selectionPixelRects()
	if len(rects) == 0 {
		return nil
	}
	out := make([]image.Rectangle, 0, len(rects))
	for _, rc := range rects {
		if rc.Dx() >= 2 && rc.Dy() >= 2 {
			out = append(out, rc)
		}
	}
	if len(out) == 0 {
		return nil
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
	bs = winapi.ClampInt(bs, 6, 36)
	col := s.activeColor()
	var added []canvas.Annotation
	for _, rc := range rects {
		ann, ok := makeRedactAnnotation(rc, clip, 3, 2, canvas.ToolPixelate, s.mosaicStyle, bs, s.nextAnnID+1)
		if !ok {
			continue
		}
		s.nextAnnID++
		ann.Color = col
		added = append(added, ann)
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
