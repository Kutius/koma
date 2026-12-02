package ocr

import (
	"image"
	"sort"
	"strings"
	"unicode"

	"koma/internal/winapi"
)

// RuneBox stores a single character's horizontal pixel span inside a visual text line.
type RuneBox struct {
	X0, X1 float64
	Y0, Y1 int
}

// TextLine represents one reading-order line reconstructed from OCRWord boxes,
// preserving all original punctuation, spaces, and per-character geometry.
type TextLine struct {
	Text  string
	Runes []rune
	Boxes []RuneBox
	Y0    int
	Y1    int
}

// Bounds returns the tight bounding rectangle enclosing all character boxes in ln.
func (ln TextLine) Bounds() image.Rectangle {
	if len(ln.Boxes) == 0 {
		return image.Rectangle{}
	}
	minX := ln.Boxes[0].X0
	maxX := ln.Boxes[0].X1
	for _, b := range ln.Boxes[1:] {
		if b.X0 < minX {
			minX = b.X0
		}
		if b.X1 > maxX {
			maxX = b.X1
		}
	}
	return image.Rect(int(minX), ln.Y0, int(maxX+0.9999), ln.Y1)
}

// GroupWordsIntoLines clusters raw OCRWord boxes into top-to-bottom, left-to-right
// reading lines with interpolated per-rune horizontal boxes and smart CJK/Latin spacing.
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

	sort.Slice(valid, func(i, j int) bool {
		ci := valid[i].Rect.Min.Y + valid[i].Rect.Max.Y
		cj := valid[j].Rect.Min.Y + valid[j].Rect.Max.Y
		if ci != cj {
			return ci < cj
		}
		return valid[i].Rect.Min.X < valid[j].Rect.Min.X
	})

	type rowBucket struct {
		y0, y1 int
		words  []winapi.OCRWord
	}
	var buckets []rowBucket
	for _, w := range valid {
		placed := false
		for bi := range buckets {
			ov := min(buckets[bi].y1, w.Rect.Max.Y) - max(buckets[bi].y0, w.Rect.Min.Y)
			minH := min(buckets[bi].y1-buckets[bi].y0, w.Rect.Dy())
			if minH > 0 && float64(ov)/float64(minH) >= 0.45 {
				buckets[bi].words = append(buckets[bi].words, w)
				buckets[bi].y0 = min(buckets[bi].y0, w.Rect.Min.Y)
				buckets[bi].y1 = max(buckets[bi].y1, w.Rect.Max.Y)
				placed = true
				break
			}
		}
		if !placed {
			buckets = append(buckets, rowBucket{y0: w.Rect.Min.Y, y1: w.Rect.Max.Y, words: []winapi.OCRWord{w}})
		}
	}

	sort.Slice(buckets, func(i, j int) bool { return buckets[i].y0 < buckets[j].y0 })

	out := make([]TextLine, 0, len(buckets))
	for _, bk := range buckets {
		sort.Slice(bk.words, func(i, j int) bool { return bk.words[i].Rect.Min.X < bk.words[j].Rect.Min.X })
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
					gx1 := float64(w.Rect.Min.X)
					if gx1 < gx0 {
						gx1 = gx0
					}
					runes = append(runes, ' ')
					boxes = append(boxes, RuneBox{X0: gx0, X1: gx1, Y0: bk.y0, Y1: bk.y1})
				}
			}
			wBoxes := InterpolateRuneBoxes(wr, w.Rect)
			runes = append(runes, wr...)
			boxes = append(boxes, wBoxes...)
		}
		if len(runes) == 0 {
			continue
		}
		out = append(out, TextLine{
			Text:  string(runes),
			Runes: runes,
			Boxes: boxes,
			Y0:    bk.y0,
			Y1:    bk.y1,
		})
	}
	return out
}

// InterpolateRuneBoxes distributes a word rectangle across its runes proportionally
// to each character's visual glyph width (CJK full-width vs narrow/wide Latin).
func InterpolateRuneBoxes(runes []rune, rect image.Rectangle) []RuneBox {
	n := len(runes)
	boxes := make([]RuneBox, n)
	if n == 0 {
		return boxes
	}
	totalW := 0.0
	weights := make([]float64, n)
	for i, r := range runes {
		w := runeVisualWeight(r)
		weights[i] = w
		totalW += w
	}
	if totalW <= 0 {
		totalW = float64(n)
	}
	rx0 := float64(rect.Min.X)
	rw := float64(rect.Dx())
	acc := 0.0
	for i := 0; i < n; i++ {
		x0 := rx0 + rw*(acc/totalW)
		acc += weights[i]
		x1 := rx0 + rw*(acc/totalW)
		boxes[i] = RuneBox{X0: x0, X1: x1, Y0: rect.Min.Y, Y1: rect.Max.Y}
	}
	return boxes
}

func shouldJoinWithSpace(prevLast, nextFirst rune, gapPx int, avgH float64) bool {
	if float64(gapPx) > avgH*0.28 {
		return true
	}
	if isCJK(prevLast) && isCJK(nextFirst) {
		return false
	}
	// Avoid breaking contiguous emails / tokens / paths split at punctuation by WinRT OCR.
	if nextFirst == '@' || prevLast == '@' || nextFirst == '.' || prevLast == '.' ||
		nextFirst == '-' || prevLast == '-' || nextFirst == '_' || prevLast == '_' ||
		nextFirst == '/' || prevLast == '/' || nextFirst == ':' || prevLast == ':' {
		return float64(gapPx) > avgH*0.45
	}
	return float64(gapPx) > avgH*0.18
}

func isCJK(r rune) bool {
	return unicode.In(r, unicode.Han, unicode.Hiragana, unicode.Katakana)
}

func runeVisualWeight(r rune) float64 {
	if unicode.IsSpace(r) {
		return 0.36
	}
	if r >= 0x2E80 && r <= 0x9FFF || r >= 0xF900 && r <= 0xFAFF || r >= 0xFF00 && r <= 0xFFEF {
		return 1.0
	}
	switch r {
	case 'i', 'l', 'I', '!', '|', '.', ',', ':', ';', '\'', '`':
		return 0.34
	case 'm', 'w', 'M', 'W', '@', '%':
		return 0.78
	default:
		return 0.56
	}
}
