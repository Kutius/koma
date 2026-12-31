package translate

import (
	"net/url"
	"strings"

	"koma/internal/ocr"
)

// Provider identifies a text translation backend preset:
// free Microsoft Edge Translate, free Google Translate, OpenAI Chat Completions compatible, or OpenAI Responses compatible.
type Provider string

const (
	ProviderMicrosoftFree   Provider = "microsoft_free"
	ProviderGoogleFree      Provider = "google_free"
	ProviderOpenAIChat      Provider = "openai_chat"
	ProviderOpenAIResponses Provider = "openai_responses"
)

// TargetLang identifies a supported target translation language.
type TargetLang string

const (
	LangZHCN TargetLang = "zh-CN"
	LangEN   TargetLang = "en"
	LangJA   TargetLang = "ja"
	LangKO   TargetLang = "ko"
	LangZHTW TargetLang = "zh-TW"
)

// ProviderMeta holds static defaults and UI metadata for one provider preset.
type ProviderMeta struct {
	ID             Provider
	Label          string
	DefaultBaseURL string
	DefaultModel   string
	NeedsAPIKey    bool
	FreeWeb        bool
	KeyPlaceholder string
}

// ProviderOrder defines the canonical UI display order of translation providers.
var ProviderOrder = []ProviderMeta{
	{
		ID:             ProviderMicrosoftFree,
		Label:          "微软翻译",
		DefaultBaseURL: "https://edge.microsoft.com",
		DefaultModel:   "",
		NeedsAPIKey:    false,
		FreeWeb:        true,
		KeyPlaceholder: "",
	},
	{
		ID:             ProviderGoogleFree,
		Label:          "Google 翻译",
		DefaultBaseURL: "https://translate.googleapis.com",
		DefaultModel:   "",
		NeedsAPIKey:    false,
		FreeWeb:        true,
		KeyPlaceholder: "",
	},
	{
		ID:             ProviderOpenAIChat,
		Label:          "OpenAI 兼容 · Chat",
		DefaultBaseURL: "https://api.openai.com/v1",
		DefaultModel:   "gpt-4o-mini",
		NeedsAPIKey:    true,
		KeyPlaceholder: "sk-...（本地服务可留空或任意填写）",
	},
	{
		ID:             ProviderOpenAIResponses,
		Label:          "OpenAI 兼容 · Responses",
		DefaultBaseURL: "https://api.openai.com/v1",
		DefaultModel:   "gpt-4o-mini",
		NeedsAPIKey:    true,
		KeyPlaceholder: "sk-...（本地服务可留空或任意填写）",
	},
}

// TargetLangMeta holds display and prompt names for a supported target language.
type TargetLangMeta struct {
	Code       TargetLang
	Label      string // Full UI label
	ShortLabel string // Compact pill label
	PromptName string // Unambiguous name for the LLM prompt
}

// TargetLangOrder defines the canonical UI display order of target languages.
var TargetLangOrder = []TargetLangMeta{
	{Code: LangZHCN, Label: "简体中文", ShortLabel: "简中", PromptName: "Simplified Chinese (简体中文)"},
	{Code: LangEN, Label: "English", ShortLabel: "EN", PromptName: "natural, idiomatic English"},
	{Code: LangJA, Label: "日本語", ShortLabel: "日语", PromptName: "natural Japanese (日本語)"},
	{Code: LangKO, Label: "한국어", ShortLabel: "韩语", PromptName: "natural Korean (한국어)"},
	{Code: LangZHTW, Label: "繁體中文", ShortLabel: "繁中", PromptName: "Traditional Chinese (繁體中文)"},
}

// NormalizeProvider maps persisted/raw provider strings to a known Provider value,
// smoothly migrating legacy OpenAI-compatible provider IDs to ProviderOpenAIChat.
func NormalizeProvider(raw string) Provider {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case string(ProviderMicrosoftFree), "microsoft", "edge", "bing", "ms":
		return ProviderMicrosoftFree
	case string(ProviderGoogleFree), "google":
		return ProviderGoogleFree
	case string(ProviderOpenAIResponses), "responses", "openai-responses", "openai_response":
		return ProviderOpenAIResponses
	case string(ProviderOpenAIChat), "openai", "openai-chat", "chat", "chat_completions",
		"deepseek", "gemini", "openrouter", "ollama", "custom":
		return ProviderOpenAIChat
	default:
		return ProviderMicrosoftFree
	}
}

// MetaForProvider returns preset metadata for p (falling back to Microsoft Translate Free).
func MetaForProvider(p Provider) ProviderMeta {
	norm := NormalizeProvider(string(p))
	for _, m := range ProviderOrder {
		if m.ID == norm {
			return m
		}
	}
	return ProviderOrder[0]
}

// NormalizeTargetLang maps persisted/raw target language codes to a known TargetLang.
func NormalizeTargetLang(raw string) TargetLang {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "en", "en-us", "en-gb", "english":
		return LangEN
	case "ja", "jp", "japanese":
		return LangJA
	case "ko", "kr", "korean":
		return LangKO
	case "zh-tw", "zh-hk", "zh_tw":
		return LangZHTW
	default:
		return LangZHCN
	}
}

// MetaForTargetLang returns display and prompt metadata for lang.
func MetaForTargetLang(lang TargetLang) TargetLangMeta {
	norm := NormalizeTargetLang(string(lang))
	for _, m := range TargetLangOrder {
		if m.Code == norm {
			return m
		}
	}
	return TargetLangOrder[0]
}

// NextTargetLang cycles to the next supported target language.
func NextTargetLang(cur TargetLang) TargetLang {
	norm := NormalizeTargetLang(string(cur))
	for i, m := range TargetLangOrder {
		if m.Code == norm {
			return TargetLangOrder[(i+1)%len(TargetLangOrder)].Code
		}
	}
	return LangZHCN
}

// DisplayMode controls how screenshot translations are presented on screen.
type DisplayMode string

const (
	DisplayModeLens    DisplayMode = "lens"    // Non-destructive Magnetic Liquid Glass companion lens
	DisplayModeInPlace DisplayMode = "inplace" // WeChat-style simple in-place cover directly over screenshot
)

// NormalizeDisplayMode maps persisted/raw display mode strings to a known DisplayMode.
func NormalizeDisplayMode(raw string) DisplayMode {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case string(DisplayModeInPlace), "overlay", "cover":
		return DisplayModeInPlace
	default:
		return DisplayModeLens
	}
}

// Config holds the user's text translation settings.
// APIKey is kept in plaintext only in memory and encrypted before persistence.
type Config struct {
	Provider    Provider
	BaseURL     string
	Model       string
	APIKey      string
	TargetLang  TargetLang
	SmartFlip   bool
	DisplayMode DisplayMode
}

// DefaultConfig returns Koma's zero-config default translation configuration
// powered by free Microsoft Translate so screenshot translation works out of the box.
func DefaultConfig() Config {
	m := MetaForProvider(ProviderMicrosoftFree)
	return Config{
		Provider:    m.ID,
		BaseURL:     m.DefaultBaseURL,
		Model:       m.DefaultModel,
		TargetLang:  LangZHCN,
		SmartFlip:   true,
		DisplayMode: DisplayModeLens,
	}
}

// Resolved fills empty BaseURL/Model from the selected provider preset and normalizes fields.
func (c Config) Resolved() Config {
	c.Provider = NormalizeProvider(string(c.Provider))
	c.TargetLang = NormalizeTargetLang(string(c.TargetLang))
	c.DisplayMode = NormalizeDisplayMode(string(c.DisplayMode))
	meta := MetaForProvider(c.Provider)
	c.BaseURL = strings.TrimRight(strings.TrimSpace(c.BaseURL), "/")
	if c.BaseURL == "" {
		c.BaseURL = meta.DefaultBaseURL
	}
	c.Model = strings.TrimSpace(c.Model)
	if c.Model == "" {
		c.Model = meta.DefaultModel
	}
	c.APIKey = strings.TrimSpace(c.APIKey)
	return c
}

// IsConfigured reports whether c has the minimum fields required to send a translation request.
// Local loopback endpoints (127.0.0.1 / localhost / ::1) do not require an API key.
func (c Config) IsConfigured() bool {
	r := c.Resolved()
	if r.BaseURL == "" {
		return false
	}
	meta := MetaForProvider(r.Provider)
	if meta.FreeWeb {
		return true
	}
	if r.Model == "" {
		return false
	}
	if meta.NeedsAPIKey && !r.IsLocal() && r.APIKey == "" {
		return false
	}
	return true
}

// IsFreeWeb reports whether c uses a zero-key free web translation backend.
func (c Config) IsFreeWeb() bool {
	return MetaForProvider(c.Provider).FreeWeb
}

// IsLocal reports whether c points at a local loopback endpoint (zero cloud upload).
func (c Config) IsLocal() bool {
	r := c.Resolved()
	u, err := url.Parse(strings.TrimSpace(r.BaseURL))
	if err != nil || u == nil {
		return false
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return false
	}
	host := u.Hostname()
	return host != "" && isLoopbackHost(host)
}

// SmartResolveTarget determines the effective target language for sourceText.
// When SmartFlip is enabled and both the preferred target and source text are
// predominantly Chinese, it automatically flips the target to English.
func (c Config) SmartResolveTarget(sourceText string) (target TargetLang, flipped bool) {
	pref := NormalizeTargetLang(string(c.TargetLang))
	if !c.SmartFlip {
		return pref, false
	}
	isChineseTarget := pref == LangZHCN || pref == LangZHTW
	if isChineseTarget && ocr.AnalyzeScripts(sourceText).IsPredominantlyChinese() {
		return LangEN, true
	}
	return pref, false
}

// DirectionBadge returns a concise directional pill string (e.g. "自动 → 简中" or "中 → EN").
func DirectionBadge(target TargetLang, flipped bool) string {
	meta := MetaForTargetLang(target)
	if flipped {
		return "中 → " + meta.ShortLabel
	}
	return "自动 → " + meta.ShortLabel
}
