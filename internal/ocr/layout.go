package ocr

import (
	"cmp"
	"image"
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
		y0, y1 int
		words  []winapi.OCRWord
	}
	var buckets []rowBucket
	for _, w := range valid {
		placed := false
		for bi := range buckets {
			bk := &buckets[bi]
			ov := min(bk.y1, w.Rect.Max.Y) - max(bk.y0, w.Rect.Min.Y)
			if minH := min(bk.y1-bk.y0, w.Rect.Dy()); minH > 0 && float64(ov)/float64(minH) >= 0.45 {
				bk.words = append(bk.words, w)
				bk.y0, bk.y1 = min(bk.y0, w.Rect.Min.Y), max(bk.y1, w.Rect.Max.Y)
				placed = true
				break
			}
		}
		if !placed {
			buckets = append(buckets, rowBucket{w.Rect.Min.Y, w.Rect.Max.Y, []winapi.OCRWord{w}})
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
	if unicode.In(prevLast, unicode.Han, unicode.Hiragana, unicode.Katakana) &&
		unicode.In(nextFirst, unicode.Han, unicode.Hiragana, unicode.Katakana) {
		return false
	}
	if strings.ContainsRune("@.-_/:", prevLast) || strings.ContainsRune("@.-_/:", nextFirst) {
		return float64(gapPx) > avgH*0.45
	}
	return float64(gapPx) > avgH*0.18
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
