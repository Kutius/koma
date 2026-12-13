package redact

import (
	"cmp"
	"image"
	"math"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"koma/internal/ocr"
	"koma/internal/winapi"
)

// Ordered longest-first so "收货地址" matches before "地址".
var cnFieldPrefixes = []string{
	"身份证号码", "银行卡号", "收货地址", "联系地址", "联系电话", "手机号码", "电子邮箱",
	"身份证号", "微信号码", "登录账号", "公司名称", "企业名称", "订单编号", "快递单号",
	"收件人", "寄件人", "联系人", "用户名", "微信号", "手机号", "订单号", "运单号",
	"身份证", "银行卡", "开户行", "密码", "口令", "密钥", "姓名", "昵称", "称呼",
	"电话", "手机", "邮箱", "地址", "账号", "账户", "公司", "机构", "部门", "卡号",
}

// BuildInteractiveTokens normalizes raw OCR words into semantically split clickable tokens
// and whole-line boxes (both ink-tightened when img != nil).
func BuildInteractiveTokens(words []winapi.OCRWord, img *image.RGBA) (tokens []winapi.OCRWord, lines []winapi.OCRWord) {
	if len(words) == 0 {
		return nil, nil
	}
	var bounds image.Rectangle
	if img != nil {
		bounds = img.Bounds()
	}
	tight := func(rc image.Rectangle) image.Rectangle {
		if img != nil {
			return TightenRectToInk(img, rc)
		}
		return rc
	}
	for _, ln := range ocr.GroupWordsIntoLines(words) {
		if len(ln.Runes) == 0 || len(ln.Boxes) == 0 {
			continue
		}
		if rc, ok := spanRect(ln, 0, len(ln.Runes), bounds, false); ok {
			lines = append(lines, winapi.OCRWord{Text: strings.TrimSpace(ln.Text), Rect: tight(rc)})
		}
		for _, sp := range segmentLineIntoTokens(ln) {
			rc, ok := spanRect(ln, sp[0], sp[1], bounds, false)
			txt := strings.TrimSpace(string(ln.Runes[sp[0]:sp[1]]))
			if ok && txt != "" {
				tokens = append(tokens, winapi.OCRWord{Text: txt, Rect: tight(rc)})
			}
		}
	}
	return tokens, lines
}

// FindLineAt locates the reading-line box under (px, py) for Alt+Click whole-line redaction.
func FindLineAt(lines []winapi.OCRWord, px, py float32) (winapi.OCRWord, bool) {
	bestIdx, bestDist := -1, float32(math.MaxFloat32)
	for i, ln := range lines {
		if ln.Rect.Empty() || !hitRect(ln.Rect, px, py, 5) {
			continue
		}
		d := float32(math.Abs(float64(py - float32(ln.Rect.Min.Y+ln.Rect.Max.Y)*0.5)))
		if d < bestDist {
			bestDist, bestIdx = d, i
		}
	}
	if bestIdx < 0 {
		return winapi.OCRWord{}, false
	}
	return lines[bestIdx], true
}

func segmentLineIntoTokens(ln ocr.TextLine) [][2]int {
	n := len(ln.Runes)
	if n == 0 {
		return nil
	}
	var out [][2]int
	cursor := 0
	for _, a := range FindAtomicEntitySpans(ln.Text, n) {
		if a[0] > cursor {
			out = append(out, splitNormalSubspan(ln, cursor, a[0])...)
		}
		out = append(out, a)
		cursor = a[1]
	}
	if cursor < n {
		out = append(out, splitNormalSubspan(ln, cursor, n)...)
	}
	return out
}

// FindAtomicEntitySpans returns sorted, non-overlapping rune spans [r0, r1) for
// atomic entities (URLs, emails, IPv4s, phones, secrets, IDs, bank cards) that
// should remain intact during interactive click-to-select or click-to-redact.
func FindAtomicEntitySpans(line string, totalRunes int) [][2]int {
	var raw [][2]int
	emit := func(b0, b1 int) {
		if r0, r1 := byteRangeToRunes(line, b0, b1); r1 > r0 && r1 <= totalRunes {
			raw = append(raw, [2]int{r0, r1})
		}
	}
	for _, m := range reAtomicURL.FindAllStringIndex(line, -1) {
		emit(m[0], m[1])
	}
	for _, rule := range sensitiveRules {
		if rule.atomic {
			matchRule(line, rule, rule.cat != CategoryIP, emit)
		}
	}
	if len(raw) <= 1 {
		return raw
	}
	slices.SortFunc(raw, func(a, b [2]int) int {
		if c := cmp.Compare(a[0], b[0]); c != 0 {
			return c
		}
		return cmp.Compare(b[1]-b[0], a[1]-a[0])
	})
	var disjoint [][2]int
	for _, sp := range raw {
		if len(disjoint) == 0 || sp[0] >= disjoint[len(disjoint)-1][1] {
			disjoint = append(disjoint, sp)
		}
	}
	return disjoint
}

const hardTokenDelims = `:：=,，、;；|｜()（）[]【】{}「」『』<>《》"'“”‘’` + "`" + `/\。！!？?`

func isHardTokenDelim(r rune) bool {
	return unicode.IsSpace(r) || strings.ContainsRune(hardTokenDelims, r)
}

func splitNormalSubspan(ln ocr.TextLine, start, end int) [][2]int {
	var chunks [][2]int
	gapThresh := max(5.0, float64(max(1, ln.Y1-ln.Y0))*0.32)
	for i := start; i < end; {
		for i < end && isHardTokenDelim(ln.Runes[i]) {
			i++
		}
		if i >= end {
			break
		}
		j := i + 1
		for j < end && !isHardTokenDelim(ln.Runes[j]) {
			if j < len(ln.Boxes) && ln.Boxes[j].X0-ln.Boxes[j-1].X1 > gapThresh {
				break
			}
			j++
		}
		chunks = append(chunks, splitSemanticRun(ln.Runes, i, j)...)
		i = j
	}
	return chunks
}

func classifyTokenRune(r rune) int {
	if unicode.In(r, unicode.Han, unicode.Hiragana, unicode.Katakana) {
		return 1 // CJK
	}
	if unicode.IsLetter(r) || unicode.IsDigit(r) || strings.ContainsRune("_-.+#@", r) {
		return 2 // Latin/Num
	}
	return 0
}

func splitSemanticRun(runes []rune, start, end int) [][2]int {
	if end <= start {
		return nil
	}
	var segs, out [][2]int
	segStart, prev := start, classifyTokenRune(runes[start])
	for i := start + 1; i < end; i++ {
		cls := classifyTokenRune(runes[i])
		if prev > 0 && cls > 0 && prev != cls {
			segs = append(segs, [2]int{segStart, i})
			segStart = i
		}
		prev = cls
	}
	segs = append(segs, [2]int{segStart, end})

	for _, s := range segs {
		a, b := s[0], s[1]
		for a < b && strings.ContainsRune(".-_~·•", runes[a]) {
			a++
		}
		for b > a && strings.ContainsRune(".-_~·•", runes[b-1]) {
			b--
		}
		if b <= a {
			continue
		}
		if b-a >= 4 && !slices.ContainsFunc(runes[a:b], func(r rune) bool { return !unicode.In(r, unicode.Han) }) {
			str := string(runes[a:b])
			if idx := slices.IndexFunc(cnFieldPrefixes, func(p string) bool { return strings.HasPrefix(str, p) }); idx >= 0 {
				if cut := utf8.RuneCountInString(cnFieldPrefixes[idx]); (b-a)-cut >= 2 {
					out = append(out, [2]int{a, a + cut}, [2]int{a + cut, b})
					continue
				}
			}
		}
		out = append(out, [2]int{a, b})
	}
	return out
}

// TightenRectToInk trims excess background margin around an OCR bounding box by
// measuring foreground ink contrast against the surrounding border pixels.
func TightenRectToInk(img *image.RGBA, rc image.Rectangle) image.Rectangle {
	if img == nil || rc.Empty() {
		return rc
	}
	bounds := img.Bounds()
	rc = rc.Intersect(bounds)
	w, h := rc.Dx(), rc.Dy()
	if w < 6 || h < 8 {
		return rc
	}

	bgR, bgG, bgB := sampleRectBorderRGB(img, rc)
	pix, stride := img.Pix, img.Stride
	const inkDelta = 42

	hasInk := func(x0, y0, x1, y1, minCount int) bool {
		cnt := 0
		for y := y0; y < y1; y++ {
			row := y * stride
			for x := x0; x < x1; x++ {
				o := row + x*4
				dr, dg, db := int(pix[o])-bgR, int(pix[o+1])-bgG, int(pix[o+2])-bgB
				if dr < 0 {
					dr = -dr
				}
				if dg < 0 {
					dg = -dg
				}
				if db < 0 {
					db = -db
				}
				if dr+dg+db >= inkDelta {
					if cnt++; cnt >= minCount {
						return true
					}
				}
			}
		}
		return false
	}

	minRowInk := max(1, w/64)
	maxTrimY := min(max(0, (h-8)/2), h*24/100)
	top, bot := rc.Min.Y, rc.Max.Y
	for t := 0; t < maxTrimY && !hasInk(rc.Min.X, rc.Min.Y+t, rc.Max.X, rc.Min.Y+t+1, minRowInk); t++ {
		top = rc.Min.Y + t + 1
	}
	for t := 0; t < maxTrimY && rc.Max.Y-1-t > top+7 && !hasInk(rc.Min.X, rc.Max.Y-1-t, rc.Max.X, rc.Max.Y-t, minRowInk); t++ {
		bot = rc.Max.Y - 1 - t
	}

	maxTrimX := min(min(18, h), max(0, (w-6)/3))
	left, right := rc.Min.X, rc.Max.X
	for t := 0; t < maxTrimX && !hasInk(rc.Min.X+t, top, rc.Min.X+t+1, bot, 1); t++ {
		left = rc.Min.X + t + 1
	}
	for t := 0; t < maxTrimX && rc.Max.X-1-t > left+5 && !hasInk(rc.Max.X-1-t, top, rc.Max.X-t, bot, 1); t++ {
		right = rc.Max.X - 1 - t
	}

	if refined := image.Rect(left, top, right, bot).Intersect(bounds); refined.Dx() >= 4 && refined.Dy() >= 6 {
		return refined
	}
	return rc
}

func sampleRectBorderRGB(img *image.RGBA, rc image.Rectangle) (int, int, int) {
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	var sr, sg, sb, cnt int
	add := func(x, y int) {
		x = min(max(x, 0), w-1)
		y = min(max(y, 0), h-1)
		o := y*img.Stride + x*4
		sr += int(img.Pix[o])
		sg += int(img.Pix[o+1])
		sb += int(img.Pix[o+2])
		cnt++
	}
	for x := rc.Min.X; x < rc.Max.X; x += max(1, rc.Dx()/12) {
		add(x, rc.Min.Y-1)
		add(x, rc.Max.Y)
	}
	for y := rc.Min.Y; y < rc.Max.Y; y += max(1, rc.Dy()/6) {
		add(rc.Min.X-1, y)
		add(rc.Max.X, y)
	}
	if cnt == 0 {
		return 255, 255, 255
	}
	return sr / cnt, sg / cnt, sb / cnt
}
