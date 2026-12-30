package ocr

import (
	"strings"
	"unicode"
	"unicode/utf8"
)

// isIconGlyphRune reports whether r is a geometric/UI symbol glyph commonly
// hallucinated by OCR from web icons (stars, circled numbers, chevrons,
// checkboxes, menu bars, radio dots, WinRT chevron "丷", etc.).
func isIconGlyphRune(r rune) bool {
	if r >= '①' && r <= '⑳' {
		return true
	}
	if r >= 'ⓐ' && r <= 'ⓩ' {
		return true
	}
	switch r {
	case '☆', '★', '✩', '✪', '✦', '✧', '❖',
		'▲', '▼', '◀', '▶', '▸', '►', '◂', '◄', '▴', '▾', '△', '▽',
		'◆', '◇', '○', '●', '◎', '◌', '◉', '◯',
		'□', '■', '▪', '▫', '⊞', '⊡', '☐', '☑', '☒',
		'☰', '≡', '⌘', '⌖', '⚙', '🔍', '🔎',
		'⊕', '⊗', '⊙', '⊘', '⊚', '⊛', '⊜', '⊝',
		'✓', '✔', '✕', '✖', '✗', '✘',
		'∆', '丷', '¤':
		return true
	}
	return false
}

// isLeadingUnmatchedIconPunct reports punctuation that almost never starts a real
// English/UI word when glued onto a letter or icon box (e.g. GitHub ")Issues",
// Hacker News "￥Hacker News").
func isLeadingUnmatchedIconPunct(r rune) bool {
	switch r {
	case ')', ']', '}', '>', '|', '\\', '￥', '¥':
		return true
	}
	return false
}

// isPureIconToken reports whether an isolated whitespace-delimited token consists
// exclusively of UI icon artifacts (e.g. "<>", "①", "☆", "∆", "Δ", "￥", ")").
func isPureIconToken(s string) bool {
	t := strings.TrimSpace(s)
	if t == "" {
		return false
	}
	if t == "<>" || t == "><" || t == "Δ" || t == "∆" || t == "￥" || t == "¥" ||
		t == ")" || t == "]" || t == "}" || t == "丷" {
		return true
	}
	allIcon := true
	for _, r := range t {
		if !isIconGlyphRune(r) {
			allIcon = false
			break
		}
	}
	return allIcon
}

// isNumberedListToken reports whether tok is a real numbered list marker like "1.", "7.", "12)".
func isNumberedListToken(tok string) bool {
	t := strings.TrimSpace(tok)
	if len(t) < 2 || len(t) > 4 {
		return false
	}
	last := t[len(t)-1]
	if last != '.' && last != ')' {
		return false
	}
	for i := 0; i < len(t)-1; i++ {
		if t[i] < '0' || t[i] > '9' {
			return false
		}
	}
	return true
}

// isCommonShortWord reports whether tok is a genuine 1-2 letter English word that
// must never be pruned by low-confidence leading icon filtering.
func isCommonShortWord(tok string) bool {
	switch strings.ToLower(strings.TrimSpace(tok)) {
	case "a", "i",
		"am", "an", "as", "at", "be", "by", "do", "go", "he", "hi",
		"if", "in", "is", "it", "me", "my", "no", "of", "ok", "on",
		"or", "so", "to", "up", "us", "vs", "we":
		return true
	}
	return false
}

// CleanTranslateBlockText strips deterministic UI-icon OCR artifacts from a
// recognized text block before sending it to translation (works for both
// PP-OCRv6 and Windows/macOS native OCR), while preserving authentic Chinese/CJK
// prose, numbers, URLs, and numbered list markers.
func CleanTranslateBlockText(raw string) string {
	raw = strings.ReplaceAll(raw, "\r\n", "\n")
	rawLines := strings.Split(raw, "\n")
	outLines := make([]string, 0, len(rawLines))
	for _, line := range rawLines {
		cleaned := cleanTranslateLine(line)
		if cleaned != "" {
			outLines = append(outLines, cleaned)
		}
	}
	return strings.Join(outLines, "\n")
}

func cleanTranslateLine(line string) string {
	s := strings.TrimSpace(line)
	if s == "" {
		return ""
	}

	// 1. Replace geometric/UI icon glyphs with spaces (preserving word boundaries).
	var sb strings.Builder
	sb.Grow(len(s))
	runes := []rune(s)
	for i, r := range runes {
		if isIconGlyphRune(r) {
			sb.WriteByte(' ')
			continue
		}
		// Greek capital Delta 'Δ' used as experimental beaker icon at token edge
		// (preserve math expressions like "Δx" or "ΔT" where followed directly by a letter).
		if r == 'Δ' {
			nextIsLetter := i+1 < len(runes) && unicode.IsLetter(runes[i+1])
			prevIsLetter := i > 0 && unicode.IsLetter(runes[i-1])
			if !nextIsLetter && !prevIsLetter {
				sb.WriteByte(' ')
				continue
			}
		}
		sb.WriteRune(r)
	}
	s = collapseHorizontalSpaces(sb.String())
	if s == "" {
		return ""
	}

	// 2. Strip isolated single CJK icon-lookalike glyphs embedded in overwhelmingly
	// English UI labels (e.g. GitHub "Actions田Projects", "克master", "田 Projects").
	s = stripIsolatedIconHanInEnglish(s)
	s = collapseHorizontalSpaces(s)
	if s == "" {
		return ""
	}

	// 3. Clean token-level leading/trailing icon prefixes.
	tokens := strings.Fields(s)
	for len(tokens) > 0 && isPureIconToken(tokens[0]) {
		tokens = tokens[1:]
	}
	for len(tokens) > 0 && isPureIconToken(tokens[len(tokens)-1]) {
		tokens = tokens[:len(tokens)-1]
	}
	if len(tokens) == 0 {
		return ""
	}

	// Leading attached punctuation icon on first token (e.g. ")Issues" -> "Issues",
	// "<>Code" -> "Code", "￥Hacker" -> "Hacker", while keeping "￥99" intact).
	tokens[0] = stripLeadingAttachedIcon(tokens[0])
	if tokens[0] == "" {
		tokens = tokens[1:]
	}
	if len(tokens) == 0 {
		return ""
	}

	// Leading magnifying-glass icon "Q" before search placeholders
	// ("Q Search Wikipedia", "QSearch", "Q Type to search", "Q Go to file").
	tokens = stripSearchMagnifierQ(tokens)
	if len(tokens) == 0 {
		return ""
	}

	// MDN language-switcher icon "A English (US)" -> "English (US)" (at start or after a tab label).
	for i := 0; i+1 < len(tokens); i++ {
		if tokens[i] == "A" && isLanguageNameToken(tokens[i+1]) {
			tokens = append(tokens[:i], tokens[i+1:]...)
			break
		}
	}

	// Leading radio-button circle misread as "O" / "OO" / "OL" before short UI options
	// (e.g. Wikipedia Appearance panel: "O Light", "O Dark", "O Standard", "O Large").
	if len(tokens) == 2 && (tokens[0] == "O" || tokens[0] == "OO" || tokens[0] == "OL") && isRadioOptionLabel(tokens[1]) {
		tokens = tokens[1:]
	}

	return strings.TrimSpace(strings.Join(tokens, " "))
}

func stripLeadingAttachedIcon(tok string) string {
	for strings.HasPrefix(tok, "<>") && len(tok) > 2 {
		tok = tok[2:]
	}
	for len(tok) >= 2 {
		r0, sz := utf8.DecodeRuneInString(tok)
		r1, _ := utf8.DecodeRuneInString(tok[sz:])
		if isLeadingUnmatchedIconPunct(r0) && unicode.IsLetter(r1) {
			tok = tok[sz:]
			continue
		}
		break
	}
	return tok
}

func stripSearchMagnifierQ(tokens []string) []string {
	if len(tokens) == 0 {
		return tokens
	}
	if tokens[0] == "Q" && len(tokens) >= 2 && isSearchPromptWord(tokens[1]) {
		return tokens[1:]
	}
	if strings.HasPrefix(tokens[0], "Q") && len(tokens[0]) > 2 {
		rest := tokens[0][1:]
		if isSearchPromptWord(rest) {
			tokens[0] = rest
		}
	}
	return tokens
}

func isSearchPromptWord(tok string) bool {
	low := strings.ToLower(strings.TrimRight(tok, ".:/"))
	switch low {
	case "search", "type", "filter", "find", "go":
		return true
	}
	// Glued OCR variants like "SearchWikipedia" or "Typetosearch"
	return strings.HasPrefix(tok, "Search") || strings.HasPrefix(tok, "Type") || strings.HasPrefix(tok, "Filter")
}

func isLanguageNameToken(tok string) bool {
	switch strings.Trim(tok, "(),.:") {
	case "English", "Français", "Deutsch", "Español", "Italiano", "Português", "Русский", "中文", "日本語", "한국어":
		return true
	}
	return false
}

func isRadioOptionLabel(tok string) bool {
	switch strings.ToLower(strings.TrimRight(tok, ".:")) {
	case "light", "dark", "automatic", "auto", "system", "standard", "wide", "small", "medium", "large", "default":
		return true
	}
	return false
}

// stripIsolatedIconHanInEnglish removes a lone Han glyph misread from a square/branch
// UI icon inside an overwhelmingly English line (e.g. "Actions田Projects" -> "Actions Projects",
// "克master" -> "master", "田 Projects" -> "Projects"), while leaving genuine Chinese or
// bilingual prose untouched.
func stripIsolatedIconHanInEnglish(s string) string {
	rs := []rune(s)
	latinCnt, hanCnt := 0, 0
	for _, r := range rs {
		if unicode.In(r, unicode.Latin) {
			latinCnt++
		} else if unicode.In(r, unicode.Han) {
			hanCnt++
		}
	}
	if hanCnt == 0 || latinCnt < 4 || hanCnt > 2 || float64(hanCnt)/float64(latinCnt) > 0.22 {
		return s
	}

	var sb strings.Builder
	sb.Grow(len(s))
	for i, r := range rs {
		if !unicode.In(r, unicode.Han) {
			sb.WriteRune(r)
			continue
		}
		prevIsHan := i > 0 && unicode.In(rs[i-1], unicode.Han)
		nextIsHan := i+1 < len(rs) && unicode.In(rs[i+1], unicode.Han)
		if prevIsHan || nextIsHan {
			sb.WriteRune(r)
			continue
		}
		prevASCII := i > 0 && isASCIILetter(rs[i-1])
		nextASCII := i+1 < len(rs) && isASCIILetter(rs[i+1])
		// Glued directly onto or between ASCII letters (e.g. "Actions田Projects", "克master")
		if prevASCII || nextASCII {
			if prevASCII && nextASCII {
				sb.WriteByte(' ')
			}
			continue
		}
		// Standalone classic square/symbol Han icon before an English label ("田 Projects")
		if isIconLookalikeHan(r) {
			sb.WriteByte(' ')
			continue
		}
		sb.WriteRune(r)
	}
	return sb.String()
}

func isASCIILetter(r rune) bool {
	return (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z')
}

func isIconLookalikeHan(r rune) bool {
	switch r {
	case '田', '口', '回', '日', '木', '克', '羽', '丨', '丬', '十', '艹', '王', '工', '目', '自', '曲', '山', '中', '串':
		return true
	}
	return false
}

func collapseHorizontalSpaces(s string) string {
	var sb strings.Builder
	sb.Grow(len(s))
	inSpace := false
	for _, r := range strings.TrimSpace(s) {
		if r == ' ' || r == '\t' {
			if !inSpace {
				sb.WriteByte(' ')
				inSpace = true
			}
			continue
		}
		inSpace = false
		sb.WriteRune(r)
	}
	return sb.String()
}
