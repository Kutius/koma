package translate

import (
	"strings"

	"koma/internal/ocr"
)

// Provider identifies a text translation backend preset (free web translator,
// cloud OpenAI-compatible LLM, or local offline Ollama).
type Provider string

const (
	ProviderGoogleFree Provider = "google_free"
	ProviderDeepSeek   Provider = "deepseek"
	ProviderOpenAI     Provider = "openai"
	ProviderGemini     Provider = "gemini"
	ProviderOpenRouter Provider = "openrouter"
	ProviderOllama     Provider = "ollama"
	ProviderCustom     Provider = "custom"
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
	LocalOnly      bool
	KeyPlaceholder string
}

// ProviderOrder defines the canonical UI display order of provider presets.
var ProviderOrder = []ProviderMeta{
	{
		ID:             ProviderGoogleFree,
		Label:          "Google 翻译（免费）",
		DefaultBaseURL: "https://translate.googleapis.com",
		DefaultModel:   "",
		NeedsAPIKey:    false,
		FreeWeb:        true,
		KeyPlaceholder: "免费免密钥",
	},
	{
		ID:             ProviderDeepSeek,
		Label:          "DeepSeek",
		DefaultBaseURL: "https://api.deepseek.com/v1",
		DefaultModel:   "deepseek-chat",
		NeedsAPIKey:    true,
		KeyPlaceholder: "sk-...",
	},
	{
		ID:             ProviderOpenAI,
		Label:          "OpenAI",
		DefaultBaseURL: "https://api.openai.com/v1",
		DefaultModel:   "gpt-4o-mini",
		NeedsAPIKey:    true,
		KeyPlaceholder: "sk-...",
	},
	{
		ID:             ProviderGemini,
		Label:          "Google Gemini",
		DefaultBaseURL: "https://generativelanguage.googleapis.com/v1beta/openai",
		DefaultModel:   "gemini-2.5-flash",
		NeedsAPIKey:    true,
		KeyPlaceholder: "AIza...",
	},
	{
		ID:             ProviderOpenRouter,
		Label:          "OpenRouter",
		DefaultBaseURL: "https://openrouter.ai/api/v1",
		DefaultModel:   "google/gemini-2.5-flash",
		NeedsAPIKey:    true,
		KeyPlaceholder: "sk-or-...",
	},
	{
		ID:             ProviderOllama,
		Label:          "Ollama（本地离线）",
		DefaultBaseURL: "http://localhost:11434/v1",
		DefaultModel:   "qwen2.5:7b",
		NeedsAPIKey:    false,
		LocalOnly:      true,
		KeyPlaceholder: "本地模型无需密钥",
	},
	{
		ID:             ProviderCustom,
		Label:          "自定义兼容接口",
		DefaultBaseURL: "",
		DefaultModel:   "",
		NeedsAPIKey:    false,
		KeyPlaceholder: "可选，按接口要求填写",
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

// NormalizeProvider maps persisted/raw provider strings to a known Provider value.
func NormalizeProvider(raw string) Provider {
	switch Provider(strings.ToLower(strings.TrimSpace(raw))) {
	case ProviderGoogleFree, "google":
		return ProviderGoogleFree
	case ProviderDeepSeek:
		return ProviderDeepSeek
	case ProviderOpenAI:
		return ProviderOpenAI
	case ProviderGemini:
		return ProviderGemini
	case ProviderOpenRouter:
		return ProviderOpenRouter
	case ProviderOllama:
		return ProviderOllama
	case ProviderCustom:
		return ProviderCustom
	default:
		return ProviderGoogleFree
	}
}

// MetaForProvider returns preset metadata for p (falling back to Google Translate Free).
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
// powered by free Google Translate so screenshot translation works out of the box.
func DefaultConfig() Config {
	m := MetaForProvider(ProviderGoogleFree)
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
	if meta.NeedsAPIKey && r.APIKey == "" {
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
	if r.Provider == ProviderOllama {
		return true
	}
	lower := strings.ToLower(r.BaseURL)
	return strings.HasPrefix(lower, "http://localhost") ||
		strings.HasPrefix(lower, "http://127.0.0.1") ||
		strings.HasPrefix(lower, "http://[::1]")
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
