package redact

import (
	"cmp"
	"image"
	"math"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"koma/internal/ocr"
	"koma/internal/winapi"
)

// Category classifies a detected sensitive span.
type Category string

const (
	CategorySecret   Category = "密钥"
	CategoryPhone    Category = "手机号"
	CategoryEmail    Category = "邮箱"
	CategoryIDCard   Category = "身份证"
	CategoryBankCard Category = "银行卡"
	CategoryIP       Category = "IP"
	CategoryKeyword  Category = "关键词"
)

// Finding describes one sensitive region detected in image pixel coordinates.
type Finding struct {
	Category Category
	Text     string
	Rect     image.Rectangle
}

type ruleSpec struct {
	cat    Category
	re     *regexp.Regexp
	group  int  // 0 = full match, 1 = first capture group
	atomic bool // keep intact as a single interactive token
	accept func(line string, b0, b1 int) bool
}

var (
	reAtomicURL = regexp.MustCompile(`(?i)\bhttps?://[^\s"'` + "`" + `<>()\[\]{}，。；、]+`)

	// Shared detection & atomic-entity rules.
	sensitiveRules = []ruleSpec{
		{CategorySecret, regexp.MustCompile(`(?i)\b(?:sk-(?:proj-|ant-|live-|test-|or-v1-)?[A-Za-z0-9_-]{16,}|gh[pousr]_[A-Za-z0-9]{20,}|github_pat_[A-Za-z0-9_]{24,}|glpat-[A-Za-z0-9_-]{16,}|xox[baprs]-[A-Za-z0-9-]{16,}|AKIA[0-9A-Z]{16}|ASIA[0-9A-Z]{16}|LTAI[A-Za-z0-9]{12,}|AKID[A-Za-z0-9]{20,}|AIza[0-9A-Za-z_-]{35})\b`), 0, true, nil},
		{CategorySecret, regexp.MustCompile(`\beyJ[A-Za-z0-9_-]{8,}\.eyJ[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]{8,}\b`), 0, true, nil},
		{CategorySecret, regexp.MustCompile(`(?i)\bBearer\s+([A-Za-z0-9._~+/=-]{12,})`), 1, false, nil},
		{CategorySecret, regexp.MustCompile(`(?i)\b[a-z][a-z0-9+.-]{1,12}://([^\s/@:]+:[^\s/@]+)@`), 1, false, nil},
		{CategorySecret, regexp.MustCompile(`-----BEGIN [A-Z0-9 ]*PRIVATE KEY-----`), 0, false, nil},
		{CategorySecret, regexp.MustCompile("(?i)(?:密码|口令|密钥|私钥|令牌|订单号|运单号|银行卡号?|身份证号?|password|passwd|pwd|api[_ -]?key|app[_ -]?secret|client[_ -]?secret|access[_ -]?key|secret[_ -]?key|access[_ -]?token|refresh[_ -]?token|private[_ -]?key|token|secret|cookie)\\s*[:：=]\\s*[\"'`]?([^\\s\"'`,;；，]{4,})[\"'`]?"), 1, false, acceptKVValue},
		{CategoryEmail, regexp.MustCompile(`\b[A-Za-z0-9._%+\-]{1,64}@[A-Za-z0-9.\-]{1,128}\.[A-Za-z]{2,12}\b`), 0, true, nil},
		{CategoryPhone, regexp.MustCompile(`(?:(?:\+?86[\s\-]?)?1[3-9]\d[\s\-]?\d{4}[\s\-]?\d{4})`), 0, true, isDigitBoundary},
		{CategoryIDCard, regexp.MustCompile(`\b[1-9]\d{5}(?:19|20)\d{2}(?:0[1-9]|1[0-2])(?:0[1-9]|[12]\d|3[01])\d{3}[\dXx]\b`), 0, true, func(s string, a, b int) bool { return validCNIDChecksum(s[a:b]) }},
		{CategoryBankCard, regexp.MustCompile(`\b[3-6]\d{3}(?:[\s\-]?\d{4}){3}(?:[\s\-]?\d{1,3})?\b`), 0, true, func(s string, a, b int) bool { return isDigitBoundary(s, a, b) && validLuhnDigits(s[a:b]) }},
		{CategoryIP, regexp.MustCompile(`\b(?:25[0-5]|2[0-4]\d|1\d\d|[1-9]?\d)(?:\.(?:25[0-5]|2[0-4]\d|1\d\d|[1-9]?\d)){3}\b`), 0, true, acceptIPv4},
	}
)

func acceptKVValue(line string, a, b int) bool {
	switch strings.ToLower(line[a:b]) {
	case "true", "false", "null", "none", "required":
		return false
	}
	return true
}

func acceptIPv4(line string, a, b int) bool {
	return line[a:b] != "0.0.0.0" && (a == 0 || (line[a-1] != 'v' && line[a-1] != 'V'))
}

// ParseKeywords splits a user-configured keyword string into deduplicated normalized terms.
func ParseKeywords(raw string) []string {
	parts := strings.FieldsFunc(raw, func(r rune) bool {
		return strings.ContainsRune(",，、;；\n\r", r)
	})
	seen := make(map[string]struct{}, len(parts))
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		t := strings.TrimSpace(p)
		if t == "" {
			continue
		}
		k := strings.ToLower(t)
		if _, dup := seen[k]; dup {
			continue
		}
		seen[k] = struct{}{}
		out = append(out, t)
	}
	return out
}

// Detect scans OCR words (grouped into visual reading lines) for sensitive information and custom keywords.
func Detect(words []winapi.OCRWord, imgBounds image.Rectangle, customKeywords []string) []Finding {
	if len(words) == 0 || imgBounds.Empty() {
		return nil
	}
	var rawFindings []Finding
	for _, ln := range ocr.GroupWordsIntoLines(words) {
		if len(ln.Runes) == 0 {
			continue
		}
		for _, sp := range detectSpansInLine(ln.Text, customKeywords) {
			if rect, ok := spanRect(ln, sp.r0, sp.r1, imgBounds, true); ok {
				rawFindings = append(rawFindings, Finding{Category: sp.cat, Text: string(ln.Runes[sp.r0:sp.r1]), Rect: rect})
			}
		}
	}
	return mergeFindings(rawFindings, imgBounds)
}

// FindWordAt locates a tight word/token rectangle under pixel point (px, py) for one-click redaction.
func FindWordAt(words []winapi.OCRWord, px, py float32) (winapi.OCRWord, bool) {
	bestIdx, bestArea := -1, math.MaxInt
	for i, w := range words {
		if w.Rect.Empty() || strings.TrimSpace(w.Text) == "" {
			continue
		}
		if hitRect(w.Rect, px, py, 4) {
			if area := w.Rect.Dx() * w.Rect.Dy(); area < bestArea {
				bestArea, bestIdx = area, i
			}
		}
	}
	if bestIdx < 0 {
		return winapi.OCRWord{}, false
	}
	return narrowWordTokenAt(words[bestIdx], float64(px)), true
}

func hitRect(r image.Rectangle, px, py, tol float32) bool {
	return px >= float32(r.Min.X)-tol && px <= float32(r.Max.X)+tol &&
		py >= float32(r.Min.Y)-tol && py <= float32(r.Max.Y)+tol
}

func narrowWordTokenAt(w winapi.OCRWord, px float64) winapi.OCRWord {
	// Zero-alloc fast path: interactive tokens already split on spaces/colons/equals.
	if !strings.ContainsAny(w.Text, " \t\r\n:：=") {
		return w
	}
	runes := []rune(w.Text)
	if len(runes) <= 2 {
		return w
	}
	boxes := ocr.InterpolateRuneBoxes(runes, w.Rect)
	hit := len(boxes) - 1
	if px < boxes[0].X0 {
		hit = 0
	} else {
		for i, b := range boxes {
			if px >= b.X0 && px <= b.X1 {
				hit = i
				break
			}
		}
	}
	isSep := func(r rune) bool { return unicode.IsSpace(r) || strings.ContainsRune(":：=,，;；", r) }
	if isSep(runes[hit]) {
		return w
	}
	lo, hi := hit, hit+1
	for lo > 0 && !isSep(runes[lo-1]) {
		lo--
	}
	for hi < len(runes) && !isSep(runes[hi]) {
		hi++
	}
	x0, x1 := int(math.Floor(boxes[lo].X0)), int(math.Ceil(boxes[hi-1].X1))
	if x1 <= x0 {
		return w
	}
	return winapi.OCRWord{Text: string(runes[lo:hi]), Rect: image.Rect(x0, w.Rect.Min.Y, x1, w.Rect.Max.Y)}
}

type lineSpan struct {
	cat    Category
	r0, r1 int
}

func byteRangeToRunes(s string, b0, b1 int) (int, int) {
	r0 := utf8.RuneCountInString(s[:b0])
	return r0, r0 + utf8.RuneCountInString(s[b0:b1])
}

func matchRule(line string, rule ruleSpec, applyFilter bool, emit func(b0, b1 int)) {
	if rule.group == 0 {
		for _, m := range rule.re.FindAllStringIndex(line, -1) {
			if !applyFilter || rule.accept == nil || rule.accept(line, m[0], m[1]) {
				emit(m[0], m[1])
			}
		}
		return
	}
	for _, m := range rule.re.FindAllStringSubmatchIndex(line, -1) {
		if len(m) >= 4 && m[2] >= 0 && (!applyFilter || rule.accept == nil || rule.accept(line, m[2], m[3])) {
			emit(m[2], m[3])
		}
	}
}

func detectSpansInLine(line string, customKeywords []string) []lineSpan {
	var spans []lineSpan
	for _, rule := range sensitiveRules {
		matchRule(line, rule, true, func(b0, b1 int) {
			if r0, r1 := byteRangeToRunes(line, b0, b1); r1 > r0 {
				spans = append(spans, lineSpan{rule.cat, r0, r1})
			}
		})
	}
	if len(customKeywords) > 0 {
		lowerLine := strings.ToLower(line)
		for _, kw := range customKeywords {
			q := strings.ToLower(strings.TrimSpace(kw))
			if q == "" {
				continue
			}
			for off := 0; off <= len(lowerLine)-len(q); {
				idx := strings.Index(lowerLine[off:], q)
				if idx < 0 {
					break
				}
				b0, b1 := off+idx, off+idx+len(q)
				if r0, r1 := byteRangeToRunes(lowerLine, b0, b1); r1 > r0 {
					spans = append(spans, lineSpan{CategoryKeyword, r0, r1})
				}
				off = b1
			}
		}
	}
	return spans
}

func isDigitBoundary(s string, b0, b1 int) bool {
	return (b0 == 0 || s[b0-1] < '0' || s[b0-1] > '9') && (b1 >= len(s) || s[b1] < '0' || s[b1] > '9')
}

func validCNIDChecksum(id string) bool {
	if len(id) != 18 {
		return false
	}
	weights := [17]int{7, 9, 10, 5, 8, 4, 2, 1, 6, 3, 7, 9, 10, 5, 8, 4, 2}
	const checkMap = "10X98765432"
	sum := 0
	for i, w := range weights {
		if id[i] < '0' || id[i] > '9' {
			return false
		}
		sum += int(id[i]-'0') * w
	}
	return strings.ToUpper(id[17:18])[0] == checkMap[sum%11]
}

func validLuhnDigits(s string) bool {
	var sum, n int
	alt := false
	for i := len(s) - 1; i >= 0; i-- {
		if s[i] < '0' || s[i] > '9' {
			continue
		}
		d := int(s[i] - '0')
		if alt {
			if d *= 2; d > 9 {
				d -= 9
			}
		}
		sum += d
		alt = !alt
		n++
	}
	return n >= 16 && n <= 19 && sum%10 == 0
}

func spanRect(ln ocr.TextLine, r0, r1 int, bounds image.Rectangle, pad bool) (image.Rectangle, bool) {
	if r0 < 0 || r1 <= r0 || r1 > len(ln.Boxes) {
		return image.Rectangle{}, false
	}
	b := ln.Boxes[r0]
	minX, maxX, minY, maxY := b.X0, b.X1, b.Y0, b.Y1
	for _, bx := range ln.Boxes[r0+1 : r1] {
		minX, maxX = min(minX, bx.X0), max(maxX, bx.X1)
		minY, maxY = min(minY, bx.Y0), max(maxY, bx.Y1)
	}
	padX, padY, minDim := 0, 0, 2
	if pad {
		h := max(1, maxY-minY)
		padX, padY, minDim = max(4, h/5), max(2, h/8), 4
	}
	rc := image.Rect(int(math.Floor(minX))-padX, minY-padY, int(math.Ceil(maxX))+padX, maxY+padY)
	if !bounds.Empty() {
		rc = rc.Intersect(bounds)
	}
	if rc.Dx() < minDim || rc.Dy() < minDim {
		return image.Rectangle{}, false
	}
	return rc, true
}

func mergeFindings(in []Finding, bounds image.Rectangle) []Finding {
	if len(in) <= 1 {
		return in
	}
	slices.SortFunc(in, func(a, b Finding) int {
		if c := cmp.Compare(a.Rect.Min.Y, b.Rect.Min.Y); c != 0 {
			return c
		}
		return cmp.Compare(a.Rect.Min.X, b.Rect.Min.X)
	})
	var merged []Finding
	for _, f := range in {
		idx := slices.IndexFunc(merged, func(m Finding) bool {
			return image.Rect(m.Rect.Min.X-3, m.Rect.Min.Y-2, m.Rect.Max.X+3, m.Rect.Max.Y+2).Overlaps(f.Rect)
		})
		if idx >= 0 {
			merged[idx].Rect = merged[idx].Rect.Union(f.Rect).Intersect(bounds)
		} else {
			merged = append(merged, f)
		}
	}
	return merged
}
