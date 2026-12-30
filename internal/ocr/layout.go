package ocr

import (
	"cmp"
	"image"
	"math"
	"slices"
	"strings"
	"unicode"

	"koma/internal/winapi"
)

// RuneBox stores a single character's horizontal pixel span inside a visual text line.
type RuneBox struct {
	X0, X1 float64
	Y0, Y1 int
}

// TextLine represents one reading-order line reconstructed from OCRWord boxes.
type TextLine struct {
	Text   string
	Runes  []rune
	Boxes  []RuneBox
	Y0, Y1 int
}

// Bounds returns the tight bounding rectangle enclosing all character boxes in ln.
func (ln TextLine) Bounds() image.Rectangle {
	if len(ln.Boxes) == 0 {
		return image.Rectangle{}
	}
	minX, maxX := ln.Boxes[0].X0, ln.Boxes[0].X1
	for _, b := range ln.Boxes[1:] {
		minX, maxX = min(minX, b.X0), max(maxX, b.X1)
	}
	return image.Rect(int(minX), ln.Y0, int(maxX+0.9999), ln.Y1)
}

// UnionRuneBoxes computes the bounding rectangle enclosing boxes[r0:r1],
// clamped to clip when clip is non-empty.
func UnionRuneBoxes(boxes []RuneBox, r0, r1 int, clip image.Rectangle) (image.Rectangle, bool) {
	if r0 < 0 || r1 <= r0 || r1 > len(boxes) {
		return image.Rectangle{}, false
	}
	b := boxes[r0]
	minX, maxX, minY, maxY := b.X0, b.X1, b.Y0, b.Y1
	for _, bx := range boxes[r0+1 : r1] {
		minX, maxX = min(minX, bx.X0), max(maxX, bx.X1)
		minY, maxY = min(minY, bx.Y0), max(maxY, bx.Y1)
	}
	if maxX <= minX {
		return image.Rectangle{}, false
	}
	rc := image.Rect(int(math.Floor(minX)), minY, int(math.Ceil(maxX)), maxY)
	if !clip.Empty() {
		rc = rc.Intersect(clip)
	}
	if rc.Empty() {
		return image.Rectangle{}, false
	}
	return rc, true
}

// SpanRect returns the bounding rectangle enclosing ln.Boxes[r0:r1],
// clamped to clip when clip is non-empty.
func (ln TextLine) SpanRect(r0, r1 int, clip image.Rectangle) (image.Rectangle, bool) {
	return UnionRuneBoxes(ln.Boxes, r0, r1, clip)
}

// GroupWordsIntoLines clusters raw OCRWord boxes into top-to-bottom, left-to-right reading lines.
func GroupWordsIntoLines(words []winapi.OCRWord) []TextLine {
	valid := make([]winapi.OCRWord, 0, len(words))
	for _, w := range words {
		if strings.TrimSpace(w.Text) != "" && !w.Rect.Empty() {
			valid = append(valid, w)
		}
	}
	if len(valid) == 0 {
		return nil
	}
	slices.SortFunc(valid, func(a, b winapi.OCRWord) int {
		if c := cmp.Compare(a.Rect.Min.Y+a.Rect.Max.Y, b.Rect.Min.Y+b.Rect.Max.Y); c != 0 {
			return c
		}
		return cmp.Compare(a.Rect.Min.X, b.Rect.Min.X)
	})

	type rowBucket struct {
		y0, y1     int
		refY0, refY1 int
		words      []winapi.OCRWord
	}
	var buckets []rowBucket
	for _, w := range valid {
		placed := false
		wH := w.Rect.Dy()
		wMid := float64(w.Rect.Min.Y+w.Rect.Max.Y) * 0.5
		for bi := range buckets {
			bk := &buckets[bi]
			// Compare against the bucket's seed/reference row span (not its unioned
			// y0..y1) so a tall or slightly offset box can never snowball multiple
			// vertical rows across columns into a single giant TextLine.
			refH := bk.refY1 - bk.refY0
			ov := min(bk.refY1, w.Rect.Max.Y) - max(bk.refY0, w.Rect.Min.Y)
			minH := min(refH, wH)
			maxH := max(refH, wH)
			refMid := float64(bk.refY0+bk.refY1) * 0.5
			if minH > 0 &&
				float64(ov)/float64(minH) >= 0.56 &&
				float64(maxH)/float64(minH) <= 1.75 &&
				math.Abs(wMid-refMid) <= float64(minH)*0.45 {
				bk.words = append(bk.words, w)
				bk.y0, bk.y1 = min(bk.y0, w.Rect.Min.Y), max(bk.y1, w.Rect.Max.Y)
				placed = true
				break
			}
		}
		if !placed {
			buckets = append(buckets, rowBucket{
				y0: w.Rect.Min.Y, y1: w.Rect.Max.Y,
				refY0: w.Rect.Min.Y, refY1: w.Rect.Max.Y,
				words: []winapi.OCRWord{w},
			})
		}
	}
	slices.SortFunc(buckets, func(a, b rowBucket) int { return cmp.Compare(a.y0, b.y0) })

	out := make([]TextLine, 0, len(buckets))
	for _, bk := range buckets {
		slices.SortFunc(bk.words, func(a, b winapi.OCRWord) int { return cmp.Compare(a.Rect.Min.X, b.Rect.Min.X) })
		var runes []rune
		var boxes []RuneBox
		for wi, w := range bk.words {
			wr := []rune(w.Text)
			if len(wr) == 0 {
				continue
			}
			if wi > 0 && len(runes) > 0 {
				prev := bk.words[wi-1]
				gap := w.Rect.Min.X - prev.Rect.Max.X
				avgH := float64(prev.Rect.Dy()+w.Rect.Dy()) * 0.5
				if shouldJoinWithSpace(runes[len(runes)-1], wr[0], gap, avgH) {
					gx0 := float64(prev.Rect.Max.X)
					runes = append(runes, ' ')
					boxes = append(boxes, RuneBox{gx0, max(gx0, float64(w.Rect.Min.X)), bk.y0, bk.y1})
				}
			}
			runes = append(runes, wr...)
			boxes = append(boxes, InterpolateRuneBoxes(wr, w.Rect)...)
		}
		if len(runes) > 0 {
			out = append(out, TextLine{Text: string(runes), Runes: runes, Boxes: boxes, Y0: bk.y0, Y1: bk.y1})
		}
	}
	return out
}

// InterpolateRuneBoxes distributes a word rectangle across its runes proportionally to glyph width.
func InterpolateRuneBoxes(runes []rune, rect image.Rectangle) []RuneBox {
	n := len(runes)
	boxes := make([]RuneBox, n)
	if n == 0 {
		return boxes
	}
	weights := make([]float64, n)
	totalW := 0.0
	for i, r := range runes {
		weights[i] = runeVisualWeight(r)
		totalW += weights[i]
	}
	if totalW <= 0 {
		totalW = float64(n)
	}
	rx0, rw, acc := float64(rect.Min.X), float64(rect.Dx()), 0.0
	for i, w := range weights {
		x0 := rx0 + rw*(acc/totalW)
		acc += w
		boxes[i] = RuneBox{x0, rx0 + rw*(acc/totalW), rect.Min.Y, rect.Max.Y}
	}
	return boxes
}

func shouldJoinWithSpace(prevLast, nextFirst rune, gapPx int, avgH float64) bool {
	if float64(gapPx) > avgH*0.28 {
		return true
	}
	if winapi.IsCJKOrPunct(prevLast) && winapi.IsCJKOrPunct(nextFirst) {
		return false
	}
	// Keep paths, emails, and tight punctuation attachments glued (e.g. "Kutius/koma", "a.b"),
	// while still preserving true word spaces after list/sentence dots & colons ("7. Beating", "cfg: add").
	if strings.ContainsRune("@-_/", prevLast) || strings.ContainsRune("@.-_/:", nextFirst) {
		return float64(gapPx) > avgH*0.45
	}
	if strings.ContainsRune(".:", prevLast) {
		if unicode.IsLetter(nextFirst) && gapPx >= 4 && float64(gapPx) > avgH*0.14 {
			return true
		}
		return float64(gapPx) > avgH*0.45
	}
	// DBNet unclip vertically inflates 10-14px web text to ~22-28px box height, so real
	// inter-word spaces are often ~10-17% of avgH (3-5px). Join any distinct non-CJK words
	// with a genuine positive visual gap.
	return gapPx >= 2 && float64(gapPx) > avgH*0.09
}

func runeVisualWeight(r rune) float64 {
	if unicode.IsSpace(r) {
		return 0.36
	}
	if r >= 0x2E80 && r <= 0x9FFF || r >= 0xF900 && r <= 0xFAFF || r >= 0xFF00 && r <= 0xFFEF {
		return 1.0
	}
	if strings.ContainsRune("ilI!|.,:;'`", r) {
		return 0.34
	}
	if strings.ContainsRune("mwMW@%", r) {
		return 0.78
	}
	return 0.56
}
