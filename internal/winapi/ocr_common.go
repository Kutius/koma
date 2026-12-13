package winapi

import (
	"image"
	"strings"
	"unicode"
)

// OCRWord represents a single recognized text token/segment with its bounding
// box in the original input image's pixel coordinate space.
type OCRWord struct {
	Text string
	Rect image.Rectangle
}

// OCRResult holds recognized text lines and optional per-word bounding boxes.
type OCRResult struct {
	Text  string
	Lines []string
	Words []OCRWord
}

// CleanOCRLine removes spurious spaces Windows OCR inserts between adjacent CJK characters.
func CleanOCRLine(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	runes := []rune(s)
	out := make([]rune, 0, len(runes))
	for i, r := range runes {
		if r == ' ' && len(out) > 0 && i+1 < len(runes) && IsCJKOrPunct(out[len(out)-1]) && IsCJKOrPunct(runes[i+1]) {
			continue
		}
		out = append(out, r)
	}
	return string(out)
}

// IsCJKOrPunct reports whether r is a CJK ideograph/kana or CJK/fullwidth punctuation character.
func IsCJKOrPunct(r rune) bool {
	return unicode.In(r, unicode.Han, unicode.Hiragana, unicode.Katakana) ||
		(r >= 0x3000 && r <= 0x303F) || (r >= 0xFF00 && r <= 0xFFEF)
}
