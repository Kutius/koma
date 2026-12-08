package plugin

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// HostAPIVersion is the semantic version of Koma's plugin host contract.
const HostAPIVersion = "1.0"

// Slot identifies a bounded UI or pipeline extension point in Koma.
type Slot string

const (
	SlotOverlayAction  Slot = "overlay.action"
	SlotLiveOCRAction  Slot = "live_ocr.action"
	SlotExportTarget   Slot = "export.target"
	SlotImageProcessor Slot = "image.processor"
	SlotRedactDetector Slot = "redact.detector"
	SlotCaptureMode    Slot = "capture.mode"
)

var validSlots = map[Slot]string{
	SlotOverlayAction:  "选区动作",
	SlotLiveOCRAction:  "实况文字",
	SlotExportTarget:   "导出/图床",
	SlotImageProcessor: "图像处理",
	SlotRedactDetector: "智能打码",
	SlotCaptureMode:    "截图模式",
}

// DisplayName returns a concise Chinese label for the slot badge in Settings.
func (s Slot) DisplayName() string {
	if label, ok := validSlots[s]; ok {
		return label
	}
	return string(s)
}

// RuntimeKind selects which execution engine runs a plugin.
type RuntimeKind string

const (
	RuntimeJS   RuntimeKind = "js"
	RuntimeExec RuntimeKind = "exec"
)

// SettingType enumerates supported native form control types for plugin settings.
type SettingType string

const (
	SettingString SettingType = "string"
	SettingSecret SettingType = "secret"
	SettingBool   SettingType = "bool"
	SettingSelect SettingType = "select"
	SettingNumber SettingType = "number"
)

// SettingField declares one setting rendered natively by Koma's Liquid Glass UI.
// Mirrors Magpie's schema.go discipline: ordered fields, enum/min/max validation, and defaults.
type SettingField struct {
	Key               string      `json:"key"`
	Type              SettingType `json:"type"`
	Title             string      `json:"title"`
	Description       string      `json:"description,omitempty"`
	Default           any         `json:"default,omitempty"`
	Required          bool        `json:"required,omitempty"`
	Options           []string    `json:"options,omitempty"`
	Minimum           *float64    `json:"minimum,omitempty"`
	Maximum           *float64    `json:"maximum,omitempty"`
	Placeholder       string      `json:"placeholder,omitempty"`
	GrantsNetworkHost bool        `json:"grants_network_host,omitempty"` // URL entered by user automatically grants exact hostname access
}

// ValidateValue validates and normalizes one setting value against the field's schema.
func (f SettingField) ValidateValue(v any) (any, error) {
	switch f.Type {
	case SettingBool:
		b, ok := v.(bool)
		if !ok {
			return nil, fmt.Errorf("配置项 %q 必须是布尔值", f.Key)
		}
		return b, nil
	case SettingString, SettingSecret:
		s, ok := v.(string)
		if !ok {
			return nil, fmt.Errorf("配置项 %q 必须是文本", f.Key)
		}
		return s, nil
	case SettingSelect:
		s, ok := v.(string)
		if !ok {
			return nil, fmt.Errorf("配置项 %q 必须是选项文本", f.Key)
		}
		if len(f.Options) > 0 && !slices.Contains(f.Options, s) {
			return nil, fmt.Errorf("配置项 %q 的值 %q 不在允许列表 %v 中", f.Key, s, f.Options)
		}
		return s, nil
	case SettingNumber:
		var num float64
		switch n := v.(type) {
		case int:
			num = float64(n)
		case int64:
			num = float64(n)
		case float64:
			num = n
		case string:
			parsed, err := strconv.ParseFloat(strings.TrimSpace(n), 64)
			if err != nil {
				return nil, fmt.Errorf("配置项 %q 不是有效数字", f.Key)
			}
			num = parsed
		default:
			return nil, fmt.Errorf("配置项 %q 必须是数字", f.Key)
		}
		if f.Minimum != nil && num < *f.Minimum {
			return nil, fmt.Errorf("配置项 %q 不能小于 %v", f.Key, *f.Minimum)
		}
		if f.Maximum != nil && num > *f.Maximum {
			return nil, fmt.Errorf("配置项 %q 不能大于 %v", f.Key, *f.Maximum)
		}
		return num, nil
	default:
		return v, nil
	}
}

// Permissions declares explicit capabilities required by a plugin.
// By default a plugin receives zero network, clipboard, or secret access.
type Permissions struct {
	Network   []string `json:"network,omitempty"`
	Clipboard []string `json:"clipboard,omitempty"` // "read", "write"
	Secrets   []string `json:"secrets,omitempty"`
	FSRead    bool     `json:"fs_read,omitempty"`
}

// Hash returns a stable fingerprint of the plugin's requested permissions so
// expanding permissions requires fresh user consent before execution.
func (p Permissions) Hash() string {
	norm := Permissions{
		Network:   slices.Clone(p.Network),
		Clipboard: slices.Clone(p.Clipboard),
		Secrets:   slices.Clone(p.Secrets),
		FSRead:    p.FSRead,
	}
	slices.Sort(norm.Network)
	slices.Sort(norm.Clipboard)
	slices.Sort(norm.Secrets)
	b, _ := json.Marshal(norm)
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:8])
}

// Summary returns a short human-readable summary of permissions for consent UI.
func (p Permissions) Summary() string {
	var parts []string
	if len(p.Network) > 0 {
		parts = append(parts, "网络: "+strings.Join(p.Network, ", "))
	}
	if len(p.Clipboard) > 0 {
		parts = append(parts, "剪贴板("+strings.Join(p.Clipboard, "/")+")")
	}
	if len(p.Secrets) > 0 {
		parts = append(parts, fmt.Sprintf("密钥(%d项)", len(p.Secrets)))
	}
	if p.FSRead {
		parts = append(parts, "只读插件目录")
	}
	if len(parts) == 0 {
		return "无敏感权限（纯离线本地运行）"
	}
	return strings.Join(parts, " · ")
}

// Manifest is the declarative contract loaded from manifest.json without executing plugin code.
type Manifest struct {
	ID            string         `json:"id"`
	API           string         `json:"api"`
	Name          string         `json:"name"`
	Version       string         `json:"version,omitempty"`
	Description   string         `json:"description,omitempty"`
	Runtime       RuntimeKind    `json:"runtime"`
	Entry         string         `json:"entry"`
	Daemon        bool           `json:"daemon,omitempty"` // For runtime:"exec": keep warm up to 60s
	Slots         []Slot         `json:"slots"`
	TimeoutMS     int            `json:"timeout_ms,omitempty"`
	MemoryLimitMB int            `json:"memory_limit_mb,omitempty"`
	Permissions   Permissions    `json:"permissions,omitempty"`
	Settings      []SettingField `json:"settings,omitempty"`
}

var pluginIDRe = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{1,63}$`)

// Validate checks manifest integrity, API compatibility, entry path safety, and schema fields.
func (m Manifest) Validate() error {
	if !pluginIDRe.MatchString(m.ID) {
		return fmt.Errorf("无效插件 ID %q（需 2-64 位小写字母、数字、点、横杠或下划线）", m.ID)
	}
	if strings.TrimSpace(m.Name) == "" {
		return errors.New("插件 name 不能为空")
	}
	if !CompatibleAPI(m.API) {
		return fmt.Errorf("插件 API 版本 %q 与当前宿主 %s 不兼容", m.API, HostAPIVersion)
	}
	switch m.Runtime {
	case RuntimeJS, RuntimeExec:
	default:
		return fmt.Errorf("不支持的运行时 %q（仅支持 js 或 exec）", m.Runtime)
	}
	if strings.TrimSpace(m.Entry) == "" {
		return errors.New("插件 entry 不能为空")
	}
	cleanEntry := filepath.Clean(m.Entry)
	if filepath.IsAbs(cleanEntry) || cleanEntry == "." || strings.HasPrefix(cleanEntry, "..") {
		return fmt.Errorf("插件 entry 路径 %q 必须位于插件目录内", m.Entry)
	}
	if len(m.Slots) == 0 {
		return errors.New("插件至少需要声明一个有效 slot")
	}
	for _, s := range m.Slots {
		if _, ok := validSlots[s]; !ok {
			return fmt.Errorf("未知扩展槽位 %q", s)
		}
	}
	for _, h := range m.Permissions.Network {
		t := strings.TrimSpace(h)
		if t == "*" || t == "*.*" {
			return fmt.Errorf("出于安全限制，permissions.network 不允许全局通配符 %q", h)
		}
	}
	seenKeys := make(map[string]bool, len(m.Settings))
	for _, f := range m.Settings {
		if strings.TrimSpace(f.Key) == "" {
			return errors.New("settings 存在空 key")
		}
		if seenKeys[f.Key] {
			return fmt.Errorf("settings key %q 重复", f.Key)
		}
		seenKeys[f.Key] = true
		switch f.Type {
		case SettingString, SettingSecret, SettingBool, SettingNumber:
		case SettingSelect:
			if len(f.Options) == 0 {
				return fmt.Errorf("select 配置项 %q 缺少 options", f.Key)
			}
		default:
			return fmt.Errorf("未知配置项类型 %q", f.Type)
		}
	}
	return nil
}

// EffectiveTimeoutMS returns the bounded execution timeout in milliseconds.
func (m Manifest) EffectiveTimeoutMS() int {
	if m.TimeoutMS <= 0 {
		return 20000
	}
	if m.TimeoutMS < 500 {
		return 500
	}
	if m.TimeoutMS > 120000 {
		return 120000
	}
	return m.TimeoutMS
}

// EffectiveMemoryLimitMB returns the bounded JS sandbox memory cap in MiB.
func (m Manifest) EffectiveMemoryLimitMB() int {
	if m.MemoryLimitMB <= 0 {
		return 32
	}
	if m.MemoryLimitMB < 4 {
		return 4
	}
	if m.MemoryLimitMB > 256 {
		return 256
	}
	return m.MemoryLimitMB
}

// ShortName returns a compact display identifier (stripping optional "koma-" prefix),
// inspired by Magpie's plugin.ShortName convention.
func (m Manifest) ShortName() string {
	s := strings.TrimPrefix(m.ID, "koma-")
	if s == "" {
		return m.ID
	}
	return s
}

// FindSetting looks up a declared SettingField by key.
func (m Manifest) FindSetting(key string) (SettingField, bool) {
	for _, f := range m.Settings {
		if f.Key == key {
			return f, true
		}
	}
	return SettingField{}, false
}

// NetworkHostGrant describes one effective allowed hostname and where the grant originated.
type NetworkHostGrant struct {
	Host   string `json:"host"`
	Source string `json:"source"` // "manifest" or "setting:<title>"
}

// ExtractURLHost parses an http/https URL string and returns its lowercase hostname.
func ExtractURLHost(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	u, err := parseHTTPURL(raw)
	if err != nil {
		return ""
	}
	return strings.ToLower(u)
}

func parseHTTPURL(raw string) (string, error) {
	u, err := url.Parse(raw)
	if err != nil {
		return "", err
	}
	switch strings.ToLower(u.Scheme) {
	case "http", "https":
		host := strings.TrimSpace(u.Hostname())
		if host == "" {
			return "", errors.New("empty hostname")
		}
		return host, nil
	default:
		return "", errors.New("unsupported scheme")
	}
}

// EffectivePermissionHash includes both static permissions and any setting fields
// that dynamically derive network hosts from user-configured URLs.
func (m Manifest) EffectivePermissionHash() string {
	var derived []string
	for _, f := range m.Settings {
		if f.GrantsNetworkHost {
			derived = append(derived, f.Key)
		}
	}
	slices.Sort(derived)
	payload := struct {
		Perm    Permissions `json:"perm"`
		Derived []string    `json:"derived,omitempty"`
	}{
		Perm:    m.Permissions,
		Derived: derived,
	}
	b, _ := json.Marshal(payload)
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:8])
}

// HasSlot reports whether the manifest declares the given slot.
func (m Manifest) HasSlot(slot Slot) bool {
	return slices.Contains(m.Slots, slot)
}

// HasSensitivePermissions reports whether enabling the plugin grants network access
// (static or URL-derived), DPAPI secret access, or filesystem read access.
func (m Manifest) HasSensitivePermissions() bool {
	if len(m.Permissions.Network) > 0 || len(m.Permissions.Secrets) > 0 || m.Permissions.FSRead {
		return true
	}
	for _, f := range m.Settings {
		if f.GrantsNetworkHost {
			return true
		}
	}
	return false
}

// MissingRequiredSettings returns the display titles of any required settings
// (including required DPAPI secrets) that are currently empty.
func (m Manifest) MissingRequiredSettings(settings map[string]any, secretSet map[string]bool) []string {
	var missing []string
	for _, f := range m.Settings {
		if !f.Required {
			continue
		}
		title := f.Title
		if title == "" {
			title = f.Key
		}
		switch f.Type {
		case SettingSecret:
			if !secretSet[f.Key] {
				missing = append(missing, title)
			}
		case SettingBool, SettingNumber:
			// Always have valid zero/default values
		default:
			v, _ := settings[f.Key].(string)
			if strings.TrimSpace(v) == "" {
				missing = append(missing, title)
			}
		}
	}
	return missing
}

// DefaultSettings returns a map populated with declared non-secret field defaults.
func (m Manifest) DefaultSettings() map[string]any {
	out := make(map[string]any, len(m.Settings))
	for _, f := range m.Settings {
		if f.Type == SettingSecret {
			continue
		}
		if f.Default != nil {
			out[f.Key] = f.Default
		} else {
			switch f.Type {
			case SettingBool:
				out[f.Key] = false
			case SettingNumber:
				out[f.Key] = 0.0
			case SettingSelect:
				if len(f.Options) > 0 {
					out[f.Key] = f.Options[0]
				}
			default:
				out[f.Key] = ""
			}
		}
	}
	return out
}

// CompatibleAPI checks a caret range (e.g. "^1", "^1.0") against HostAPIVersion.
// Same major and required minor <= host minor is compatible.
func CompatibleAPI(req string) bool {
	req = strings.TrimSpace(req)
	if req == "" {
		return false
	}
	req = strings.TrimPrefix(req, "^")
	reqMaj, reqMin, ok := parseMajorMinor(req)
	if !ok {
		return false
	}
	hostMaj, hostMin, ok := parseMajorMinor(HostAPIVersion)
	if !ok {
		return false
	}
	return reqMaj == hostMaj && reqMin <= hostMin
}

func parseMajorMinor(v string) (int, int, bool) {
	parts := strings.Split(strings.TrimPrefix(strings.TrimSpace(v), "v"), ".")
	if len(parts) == 0 || len(parts) > 3 {
		return 0, 0, false
	}
	maj, err := strconv.Atoi(parts[0])
	if err != nil || maj < 0 {
		return 0, 0, false
	}
	min := 0
	if len(parts) >= 2 {
		min, err = strconv.Atoi(parts[1])
		if err != nil || min < 0 {
			return 0, 0, false
		}
	}
	return maj, min, true
}
