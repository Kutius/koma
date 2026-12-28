package app

import (
	"regexp"
	"strings"
)

// HistoryCategory represents a zero-config semantic bucket assigned to every
// Koma Roll frame using capture-time window context, QR detection, and OCR text.
type HistoryCategory string

const (
	CategoryAll     HistoryCategory = ""        // filter sentinel: show all frames
	CategoryStarred HistoryCategory = "starred" // filter sentinel: show starred keepsakes
	CategoryGame    HistoryCategory = "game"
	CategoryCode    HistoryCategory = "code"
	CategoryWeb     HistoryCategory = "web"
	CategoryChat    HistoryCategory = "chat"
	CategoryDesign  HistoryCategory = "design"
	CategoryQR      HistoryCategory = "qr"
	CategoryGeneral HistoryCategory = "general"
)

// rollFilterOrder defines the stable display order of filter pills in Koma Roll.
var rollFilterOrder = []HistoryCategory{
	CategoryAll,
	CategoryStarred,
	CategoryGame,
	CategoryCode,
	CategoryWeb,
	CategoryChat,
	CategoryDesign,
	CategoryQR,
	CategoryGeneral,
}

// Label returns the concise Chinese display name for a Roll category pill.
func (c HistoryCategory) Label() string {
	switch c {
	case CategoryAll:
		return "全部"
	case CategoryStarred:
		return "收藏"
	case CategoryGame:
		return "游戏"
	case CategoryCode:
		return "代码"
	case CategoryWeb:
		return "网页"
	case CategoryChat:
		return "聊天"
	case CategoryDesign:
		return "设计"
	case CategoryQR:
		return "二维码"
	default:
		return "其他"
	}
}

func normalizeHistoryCategory(raw string) HistoryCategory {
	switch HistoryCategory(strings.ToLower(strings.TrimSpace(raw))) {
	case CategoryGame:
		return CategoryGame
	case CategoryCode:
		return CategoryCode
	case CategoryWeb:
		return CategoryWeb
	case CategoryChat:
		return CategoryChat
	case CategoryDesign:
		return CategoryDesign
	case CategoryQR:
		return CategoryQR
	default:
		return CategoryGeneral
	}
}

// HistoryMeta carries lightweight capture context attached to a Koma Roll frame.
type HistoryMeta struct {
	SourceApp    string
	SourceTitle  string
	QRText       string
	OCRText      string
	SavedPath    string
	IsGame       bool
	IsFullscreen bool
	Category     HistoryCategory
	Starred      bool
}

// HistoryClassifier classifies a capture from its metadata and optional OCR text.
// Keeping this behind an interface lets Koma ship zero-config offline rule
// classification today while leaving a clean seam for optional local/remote AI
// taggers (e.g. Ollama or OpenAI-compatible endpoints) later.
type HistoryClassifier interface {
	Classify(meta HistoryMeta, width, height int) HistoryCategory
}

// RuleClassifier provides fast, 100% offline heuristic classification combining
// capture-time application/window context, QR detection, and OCR signals.
type RuleClassifier struct{}

var (
	codeSyntaxRe = regexp.MustCompile(`(?m)(\bfunc\s+\w+|\bimport\s+["'(]|\bconst\s+\w+|\bclass\s+\w+|\bdef\s+\w+|\bSELECT\s+.+\s+FROM\b|^\s*[$#>]\s*(git|go|npm|pnpm|cargo|docker|kubectl|python|curl)\b|panic:|Traceback\s*\(|Error:|Exception:|:[0-9]+:[0-9]+)`)
	urlSignalRe  = regexp.MustCompile(`(?i)\bhttps?://[^\s]+|\bwww\.[a-z0-9.-]+\.[a-z]{2,}\b`)
)

// Classify assigns a semantic HistoryCategory using capture context and OCR text.
func (RuleClassifier) Classify(meta HistoryMeta, width, height int) HistoryCategory {
	if strings.TrimSpace(meta.QRText) != "" {
		return CategoryQR
	}
	if meta.IsGame {
		return CategoryGame
	}

	appLower := strings.ToLower(strings.TrimSpace(meta.SourceApp))
	titleLower := strings.ToLower(strings.TrimSpace(meta.SourceTitle))
	ocrText := strings.TrimSpace(meta.OCRText)

	// 1. Direct application signals (highest precision, zero AI cost).
	if isCodeApp(appLower, titleLower) {
		return CategoryCode
	}
	if isChatApp(appLower, titleLower) {
		return CategoryChat
	}
	if isDesignApp(appLower, titleLower) {
		return CategoryDesign
	}
	if isWebOrDocApp(appLower, titleLower) {
		// Browser tabs hosting code/repos/terminals classify cleanly as Code.
		if hasCodeWindowTitle(titleLower) || (ocrText != "" && codeSyntaxRe.MatchString(ocrText)) {
			return CategoryCode
		}
		return CategoryWeb
	}
	// True taskbar-covering fullscreen surfaces that are not browsers/IDEs/chat/design tools
	// (e.g. standalone DirectX/OpenGL/Metal games outside launcher folders).
	if meta.IsFullscreen && appLower != "" && appLower != "explorer" && appLower != "资源管理器" && appLower != "finder" {
		return CategoryGame
	}

	// 2. OCR / content fallback when source app is generic or unknown (e.g. pasted images).
	if ocrText != "" {
		if codeSyntaxRe.MatchString(ocrText) {
			return CategoryCode
		}
		if urlSignalRe.MatchString(ocrText) {
			return CategoryWeb
		}
	}

	// 3. Long vertical captures usually come from articles/webpages/documents.
	if width > 0 && height >= width*2 && height >= 1200 {
		return CategoryWeb
	}
	return CategoryGeneral
}

func matchAppNameTokens(appLower string, exactOrWordTokens, substrTokens []string) bool {
	if appLower == "" {
		return false
	}
	for _, sub := range substrTokens {
		if strings.Contains(appLower, sub) {
			return true
		}
	}
	if len(exactOrWordTokens) == 0 {
		return false
	}
	for _, k := range exactOrWordTokens {
		if appLower == k {
			return true
		}
	}
	words := strings.FieldsFunc(appLower, func(r rune) bool {
		return (r < 'a' || r > 'z') && (r < '0' || r > '9') && (r < 0x4e00 || r > 0x9fff)
	})
	for _, w := range words {
		for _, k := range exactOrWordTokens {
			if w == k {
				return true
			}
		}
	}
	return false
}

func isCodeApp(appLower, titleLower string) bool {
	exactTokens := []string{"code", "vs code", "zed", "wt", "cmd", "pwsh", "idea", "rider", "kitty"}
	substrTokens := []string{
		"cursor", "windsurf", "antigravity", "windowsterminal", "powershell",
		"alacritty", "wezterm", "iterm", "terminal", "goland", "pycharm", "webstorm",
		"clion", "datagrip", "android studio", "studio64", "devenv", "xcode",
		"sublime_text", "notepad++", "neovide", "postman", "insomnia", "dbeaver",
	}
	if matchAppNameTokens(appLower, exactTokens, substrTokens) {
		return true
	}
	return hasCodeWindowTitle(titleLower)
}

func hasCodeWindowTitle(titleLower string) bool {
	if titleLower == "" {
		return false
	}
	signals := []string{
		"visual studio code", "github.com", "gitlab", "stack overflow", "pull request",
		"localhost:", "127.0.0.1:", ".go —", ".ts —", ".tsx —", ".py —", ".rs —",
	}
	for _, s := range signals {
		if strings.Contains(titleLower, s) {
			return true
		}
	}
	return false
}

func isChatApp(appLower, titleLower string) bool {
	exactTokens := []string{"qq", "tim", "lark", "line", "mail", "teams", "messages"}
	substrTokens := []string{
		"wechat", "weixin", "微信", "dingtalk", "钉钉", "feishu", "飞书",
		"slack", "discord", "telegram", "whatsapp", "outlook", "thunderbird",
	}
	if matchAppNameTokens(appLower, exactTokens, substrTokens) {
		return true
	}
	for _, s := range []string{"微信", "飞书", "钉钉", "slack", "discord", "telegram"} {
		if strings.Contains(titleLower, s) {
			return true
		}
	}
	return false
}

func isDesignApp(appLower, titleLower string) bool {
	exactTokens := []string{"xd", "sketch", "gimp", "krita"}
	substrTokens := []string{
		"figma", "photoshop", "illustrator", "blender",
		"affinity", "inkscape", "aseprite", "pixso", "mastergo", "jsdesign",
	}
	if matchAppNameTokens(appLower, exactTokens, substrTokens) {
		return true
	}
	for _, s := range []string{"figma", "mastergo", "pixso", "dribbble", "behance"} {
		if strings.Contains(titleLower, s) {
			return true
		}
	}
	return false
}

func isWebOrDocApp(appLower, titleLower string) bool {
	exactTokens := []string{"arc", "edge", "wps", "opera", "brave", "excel", "preview"}
	substrTokens := []string{
		"chrome", "msedge", "firefox", "safari", "vivaldi", "chromium", "qqbrowser",
		"notion", "obsidian", "typora", "winword", "powerpnt", "acrobat", "foxit",
	}
	if matchAppNameTokens(appLower, exactTokens, substrTokens) {
		return true
	}
	return strings.Contains(titleLower, "http://") || strings.Contains(titleLower, "https://")
}

// friendlyAppName normalizes raw process names (e.g. "msedge", "WindowsTerminal")
// into compact labels suitable for Koma Roll cards.
func friendlyAppName(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	switch strings.ToLower(s) {
	case "code":
		return "VS Code"
	case "msedge":
		return "Edge"
	case "chrome":
		return "Chrome"
	case "firefox":
		return "Firefox"
	case "windowsterminal", "wt":
		return "Terminal"
	case "powershell", "pwsh":
		return "PowerShell"
	case "wechat", "weixin":
		return "微信"
	case "feishu", "lark":
		return "飞书"
	case "dingtalk":
		return "钉钉"
	case "winword":
		return "Word"
	case "powerpnt":
		return "PowerPoint"
	case "explorer":
		return "资源管理器"
	default:
		return s
	}
}

// MatchesHistoryQuery reports whether entry matches all whitespace-separated
// search tokens across title, source app, window title, OCR text, QR payload,
// and category label (case-insensitive).
func MatchesHistoryQuery(entry HistoryEntry, query string) bool {
	query = strings.TrimSpace(query)
	if query == "" {
		return true
	}
	tokens := strings.Fields(strings.ToLower(query))
	if len(tokens) == 0 {
		return true
	}
	haystack := strings.ToLower(strings.Join([]string{
		entry.Title,
		entry.SourceApp,
		entry.SourceTitle,
		entry.OCRText,
		entry.QRText,
		entry.Category.Label(),
		string(entry.Category),
	}, "\n"))
	compactHay := strings.ReplaceAll(haystack, " ", "")
	for _, tok := range tokens {
		if !strings.Contains(haystack, tok) && !strings.Contains(compactHay, tok) {
			return false
		}
	}
	return true
}

// MatchesHistoryFilter reports whether entry belongs to the active category filter
// and matches the search query.
func MatchesHistoryFilter(entry HistoryEntry, cat HistoryCategory, query string) bool {
	switch cat {
	case CategoryAll:
	case CategoryStarred:
		if !entry.Starred {
			return false
		}
	default:
		if entry.Category != cat {
			return false
		}
	}
	return MatchesHistoryQuery(entry, query)
}

// compactOCRText trims excess whitespace and bounds stored OCR index text so
// index.json remains small and instant to parse across restarts.
func compactOCRText(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	fields := strings.Fields(s)
	joined := strings.Join(fields, " ")
	runes := []rune(joined)
	const maxRunes = 1200
	if len(runes) > maxRunes {
		return string(runes[:maxRunes])
	}
	return joined
}
