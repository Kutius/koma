package plugin

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

// PluginStats records live invocation metrics per plugin (inspired by Magpie middleware stats).
type PluginStats struct {
	Calls       int64     `json:"calls"`
	Failures    int64     `json:"failures"`
	TotalMS     int64     `json:"total_ms"`
	LastError   string    `json:"last_error,omitempty"`
	LastRunAt   time.Time `json:"last_run_at,omitempty"`
}

// AvgMS returns the average invocation latency in milliseconds.
func (s PluginStats) AvgMS() int64 {
	if s.Calls <= 0 {
		return 0
	}
	return s.TotalMS / s.Calls
}

// InstalledPlugin represents one discovered plugin along with its live enablement,
// consent state, non-secret settings, presence flags for DPAPI-protected secrets,
// and runtime call statistics.
type InstalledPlugin struct {
	Manifest         Manifest          `json:"manifest"`
	Dir              string            `json:"dir"`
	Source           string            `json:"source"` // "portable" or "appdata"
	Origin           *PluginOrigin     `json:"origin,omitempty"`
	Update           *PluginUpdateInfo `json:"update,omitempty"`
	Enabled          bool              `json:"enabled"`
	ApprovedPermHash string            `json:"approved_perm_hash,omitempty"`
	Settings         map[string]any    `json:"settings,omitempty"`
	SecretSet        map[string]bool   `json:"secret_set,omitempty"`
	Stats            PluginStats       `json:"stats"`
	LoadErr          string            `json:"load_err,omitempty"`
}

// NeedsPermissionConsent reports whether enabling or running this plugin requires
// fresh user consent because permissions were never approved or expanded on disk.
func (p InstalledPlugin) NeedsPermissionConsent() bool {
	if p.LoadErr != "" {
		return false
	}
	return p.ApprovedPermHash != p.Manifest.EffectivePermissionHash()
}

// EffectiveNetworkHosts returns the full ordered, deduplicated list of allowed network
// hosts for this plugin across two sources:
//  1. Static hosts declared in manifest.permissions.network ("manifest")
//  2. Exact hostnames derived from user-configured URL settings marked grants_network_host ("setting:<title>")
func (p InstalledPlugin) EffectiveNetworkHosts() []NetworkHostGrant {
	seen := map[string]bool{}
	var out []NetworkHostGrant
	add := func(host, source string) {
		h := strings.ToLower(strings.TrimSpace(host))
		if h == "" || seen[h] {
			return
		}
		seen[h] = true
		out = append(out, NetworkHostGrant{Host: h, Source: source})
	}
	for _, h := range p.Manifest.Permissions.Network {
		add(h, "manifest")
	}
	for _, f := range p.Manifest.Settings {
		if !f.GrantsNetworkHost {
			continue
		}
		rawVal, _ := p.Settings[f.Key].(string)
		if host := ExtractURLHost(rawVal); host != "" {
			title := f.Title
			if title == "" {
				title = f.Key
			}
			add(host, "setting:"+title)
		}
	}
	return out
}

type pluginStateRow struct {
	Enabled          bool           `json:"enabled"`
	ApprovedPermHash string         `json:"approved_perm_hash,omitempty"`
	Settings         map[string]any `json:"settings,omitempty"`
	Origin           *PluginOrigin  `json:"origin,omitempty"`
}

type persistedState struct {
	Version     int                       `json:"version"`
	ChinaMirror bool                      `json:"china_mirror,omitempty"`
	Plugins     map[string]pluginStateRow `json:"plugins"`
}

// NoteEntry is the zero-launch metadata index persisted to plugins-index.json.
type NoteEntry struct {
	ID      string      `json:"id"`
	Name    string      `json:"name"`
	Runtime RuntimeKind `json:"runtime"`
	Slots   []Slot      `json:"slots"`
	Enabled bool        `json:"enabled"`
}

type persistedSecrets struct {
	Version int                          `json:"version"`
	Secrets map[string]map[string]string `json:"secrets"` // pluginID -> key -> base64(DPAPI(plain))
}

// Manager owns plugin discovery, hot-reload, persisted settings/DPAPI secrets,
// Note index caching, and lifecycle of warm JS/Sidecar host processes.
type Manager struct {
	mu sync.Mutex

	pluginDirs  []string // ordered by priority: portable first, then AppData
	runtimeDirs []string // ordered by priority for locating koma-js-host.exe
	stateDir    string   // directory for plugins.json, plugins-index.json, plugin-secrets.json
	idleTTL     time.Duration

	state   persistedState
	secrets persistedSecrets
	plugins []InstalledPlugin
	byID    map[string]int
	stats   map[string]PluginStats
	updates map[string]PluginUpdateInfo
	market  marketState

	marketURL      string
	ghAPIBase      string
	ghRawBase      string
	ghCodeloadBase string
	httpClient     *http.Client

	jsHostPath string
	jsHostVer  string
	jsHost     *sidecarHost
	runtimeMgr *RuntimeManager
	daemons    map[string]*sidecarHost
}

// Options configures a plugin Manager.
type Options struct {
	PluginDirs         []string
	RuntimeDirs        []string
	RuntimeInstall     string
	TargetVersion      string
	ReleaseBaseURL     string
	StateDir           string
	IdleTTL            time.Duration
	MarketURL          string
	GitHubAPIBase      string
	GitHubRawBase      string
	GitHubCodeloadBase string
	HTTPClient         *http.Client
}

// NewManager creates a plugin Manager and loads persisted state + initial manifest discovery.
func NewManager(opts Options) *Manager {
	idle := opts.IdleTTL
	if idle <= 0 {
		idle = defaultHostIdleTTL
	}
	rtDirs := cleanUniquePaths(opts.RuntimeDirs)
	installRoot := strings.TrimSpace(opts.RuntimeInstall)
	if installRoot == "" && len(rtDirs) > 0 {
		installRoot = rtDirs[len(rtDirs)-1]
	}
	rm := NewRuntimeManager(RuntimeManagerOptions{
		SearchDirs:     rtDirs,
		InstallRoot:    installRoot,
		TargetVersion:  opts.TargetVersion,
		ReleaseBaseURL: opts.ReleaseBaseURL,
	})
	m := &Manager{
		pluginDirs:     cleanUniquePaths(opts.PluginDirs),
		runtimeDirs:    rtDirs,
		stateDir:       opts.StateDir,
		idleTTL:        idle,
		state:          persistedState{Version: 1, Plugins: map[string]pluginStateRow{}},
		secrets:        persistedSecrets{Version: 1, Secrets: map[string]map[string]string{}},
		byID:           map[string]int{},
		stats:          map[string]PluginStats{},
		updates:        map[string]PluginUpdateInfo{},
		marketURL:      opts.MarketURL,
		ghAPIBase:      opts.GitHubAPIBase,
		ghRawBase:      opts.GitHubRawBase,
		ghCodeloadBase: opts.GitHubCodeloadBase,
		httpClient:     opts.HTTPClient,
		runtimeMgr:     rm,
		daemons:        map[string]*sidecarHost{},
	}
	m.loadPersistedLocked()
	m.syncRuntimeMirrorsLocked()
	if cached := m.loadMarketCache(); len(cached) > 0 {
		m.market.official = cached
	}
	m.reloadLocked()
	return m
}

var defaultChinaMirrorPrefixes = []string{
	"https://gh-proxy.org",
	"https://ghfast.top",
}

func (m *Manager) syncRuntimeMirrorsLocked() {
	if m.runtimeMgr == nil {
		return
	}
	if m.state.ChinaMirror {
		m.runtimeMgr.SetMirrorPrefixes(defaultChinaMirrorPrefixes, true)
	} else {
		m.runtimeMgr.SetMirrorPrefixes(nil, false)
	}
}

// UseChinaMirror reports whether the user enabled China mirrors (jsDelivr + GitHub proxy) for plugin discovery & downloads.
func (m *Manager) UseChinaMirror() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.state.ChinaMirror
}

// SetUseChinaMirror toggles China-friendly mirror acceleration across market, plugin installs,
// and koma-js-host runtime downloads, and persists the preference.
func (m *Manager) SetUseChinaMirror(on bool) error {
	m.mu.Lock()
	m.state.ChinaMirror = on
	m.syncRuntimeMirrorsLocked()
	err := m.saveStateLocked()
	m.mu.Unlock()
	return err
}

// UpdateCount returns the number of installed plugins currently known to have updates available.
func (m *Manager) UpdateCount() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	n := 0
	for _, u := range m.updates {
		if u.Status == "available" {
			n++
		}
	}
	return n
}

// UpdatesSnapshot returns a copy of the latest per-plugin update check statuses.
func (m *Manager) UpdatesSnapshot() map[string]PluginUpdateInfo {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make(map[string]PluginUpdateInfo, len(m.updates))
	for k, v := range m.updates {
		out[k] = v
	}
	return out
}

// Runtime returns the versioned multi-arch JS micro-host RuntimeManager.
func (m *Manager) Runtime() *RuntimeManager {
	return m.runtimeMgr
}

// JSHostStatus returns live installation, version, update, and download progress info.
func (m *Manager) JSHostStatus() JSHostStatus {
	if m.runtimeMgr == nil {
		return JSHostStatus{}
	}
	return m.runtimeMgr.Status()
}

// InstallOrUpdateJSHost downloads, verifies, self-tests, and activates the target
// koma-js-host version, gracefully swapping the warm host without interrupting in-flight calls.
func (m *Manager) InstallOrUpdateJSHost(
	ctx context.Context,
	version string,
	onProgress func(RuntimeDownloadProgress),
) (string, error) {
	if m.runtimeMgr == nil {
		return "", errors.New("运行时管理器未初始化")
	}
	exe, err := m.runtimeMgr.InstallVersion(ctx, version, onProgress)
	if err != nil {
		return "", err
	}
	m.mu.Lock()
	resolved, ver, _ := m.runtimeMgr.ResolveExecutable()
	m.jsHostPath = resolved
	m.jsHostVer = ver
	oldHost := m.jsHost
	if oldHost != nil && oldHost.exePath != resolved {
		m.jsHost = nil
	} else {
		oldHost = nil
	}
	m.mu.Unlock()
	if oldHost != nil {
		// Graceful drain: wait for any in-flight call on oldHost before shutting it down.
		go oldHost.Shutdown()
	}
	return exe, nil
}

// PrimaryPluginDir returns the writable user plugin directory (creating it if needed).
func (m *Manager) PrimaryPluginDir() string {
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.pluginDirs) == 0 {
		return ""
	}
	// Prefer the last dir (AppData) unless only one exists, or portable dir if it already exists.
	if len(m.pluginDirs) > 1 {
		if st, err := os.Stat(m.pluginDirs[0]); err == nil && st.IsDir() {
			return m.pluginDirs[0]
		}
		return m.pluginDirs[len(m.pluginDirs)-1]
	}
	return m.pluginDirs[0]
}

// JSHostPath returns the resolved koma-js-host executable path ("" if not installed).
func (m *Manager) JSHostPath() string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.jsHostPath
}

// Reload rescans plugin directories and runtime locations without restarting Koma.
func (m *Manager) Reload() []InstalledPlugin {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.reloadLocked()
	return m.snapshotLocked()
}

// List returns a copy of all discovered plugins sorted by name/ID.
func (m *Manager) List() []InstalledPlugin {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.snapshotLocked()
}

// PluginsForSlot returns enabled, valid plugins registered for the given slot.
func (m *Manager) PluginsForSlot(slot Slot) []InstalledPlugin {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []InstalledPlugin
	for _, p := range m.plugins {
		if p.Enabled && p.LoadErr == "" && p.Manifest.HasSlot(slot) {
			out = append(out, cloneInstalled(p))
		}
	}
	return out
}

// HasOverlayPlugins reports whether any overlay.action, export.target, or image.processor
// plugin is currently enabled and ready.
func (m *Manager) HasOverlayPlugins() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, p := range m.plugins {
		if !p.Enabled || p.LoadErr != "" {
			continue
		}
		if p.Manifest.HasSlot(SlotOverlayAction) ||
			p.Manifest.HasSlot(SlotExportTarget) ||
			p.Manifest.HasSlot(SlotImageProcessor) {
			return true
		}
	}
	return false
}

// SetEnabled toggles a plugin on/off at runtime, persisting approval of its current permissions.
// Disabling a daemon exec plugin immediately terminates its process to release OS file locks.
func (m *Manager) SetEnabled(id string, on bool) error {
	m.mu.Lock()
	idx, ok := m.byID[id]
	if !ok {
		m.mu.Unlock()
		return fmt.Errorf("未找到插件 %q", id)
	}
	p := m.plugins[idx]
	if on && p.LoadErr != "" {
		m.mu.Unlock()
		return fmt.Errorf("插件清单有误，无法启用: %s", p.LoadErr)
	}
	row := m.state.Plugins[id]
	row.Enabled = on
	if on {
		row.ApprovedPermHash = p.Manifest.EffectivePermissionHash()
	}
	m.state.Plugins[id] = row
	m.plugins[idx].Enabled = on
	if on {
		m.plugins[idx].ApprovedPermHash = row.ApprovedPermHash
	}
	var stopDaemon *sidecarHost
	if !on {
		if d, exists := m.daemons[id]; exists {
			stopDaemon = d
			delete(m.daemons, id)
		}
	}
	saveErr := m.saveStateLocked()
	_ = m.writeNoteCacheLocked()
	m.mu.Unlock()

	if stopDaemon != nil {
		stopDaemon.Shutdown()
	}
	return saveErr
}

// SetSetting validates and updates one non-secret configuration value and persists it immediately.
func (m *Manager) SetSetting(id, key string, val any) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	idx, ok := m.byID[id]
	if !ok {
		return fmt.Errorf("未找到插件 %q", id)
	}
	if field, found := m.plugins[idx].Manifest.FindSetting(key); found {
		if field.Type == SettingSecret {
			return fmt.Errorf("密钥配置项 %q 请使用 SetSecret 存储", key)
		}
		norm, err := field.ValidateValue(val)
		if err != nil {
			return err
		}
		val = norm
	}
	row := m.state.Plugins[id]
	if row.Settings == nil {
		row.Settings = map[string]any{}
	}
	row.Settings[key] = val
	m.state.Plugins[id] = row
	if m.plugins[idx].Settings == nil {
		m.plugins[idx].Settings = map[string]any{}
	}
	m.plugins[idx].Settings[key] = val
	return m.saveStateLocked()
}

// DeletePlugin safely stops any running daemon for id, removes the plugin files from disk
// (handling both directory packages and single-file *.koma.ts plugins safely without ever
// touching parent plugin roots), clears persisted settings & DPAPI secrets, and reloads.
func (m *Manager) DeletePlugin(id string) error {
	m.mu.Lock()
	idx, ok := m.byID[id]
	if !ok {
		m.mu.Unlock()
		return fmt.Errorf("未找到插件 %q", id)
	}
	p := cloneInstalled(m.plugins[idx])
	var stopDaemon *sidecarHost
	if d, exists := m.daemons[id]; exists {
		stopDaemon = d
		delete(m.daemons, id)
	}
	pluginRoots := append([]string(nil), m.pluginDirs...)
	m.mu.Unlock()

	// Stop running process first so Windows releases all file locks before removal.
	if stopDaemon != nil {
		stopDaemon.Shutdown()
	}

	if err := removePluginOnDisk(p, pluginRoots); err != nil {
		return err
	}

	m.mu.Lock()
	delete(m.state.Plugins, id)
	delete(m.updates, id)
	if m.secrets.Secrets != nil {
		delete(m.secrets.Secrets, id)
	}
	delete(m.stats, id)
	saveErr := m.saveStateLocked()
	secErr := m.saveSecretsLocked()
	m.reloadLocked()
	m.mu.Unlock()

	if saveErr != nil {
		return saveErr
	}
	return secErr
}

func removePluginOnDisk(p InstalledPlugin, roots []string) error {
	dirClean := filepath.Clean(p.Dir)
	for _, r := range roots {
		rootClean := filepath.Clean(r)
		// Case 1: Single-file plugin directly inside plugins root (*.koma.ts / *.koma.js)
		if strings.EqualFold(dirClean, rootClean) {
			if !isSingleFilePlugin(p.Manifest.Entry) {
				return errors.New("安全保护：拒绝删除非单文件插件根目录")
			}
			target := filepath.Join(rootClean, filepath.Base(p.Manifest.Entry))
			if err := os.Remove(target); err != nil && !os.IsNotExist(err) {
				return fmt.Errorf("删除插件文件失败: %w", err)
			}
			return nil
		}
		// Case 2: Standard directory plugin — must be a direct child of a configured plugins root
		parentClean := filepath.Clean(filepath.Dir(dirClean))
		if strings.EqualFold(parentClean, rootClean) {
			if err := os.RemoveAll(dirClean); err != nil {
				return fmt.Errorf("删除插件目录失败: %w", err)
			}
			return nil
		}
	}
	return fmt.Errorf("安全保护：插件路径 %q 不在已知插件目录下，已拒绝删除", p.Dir)
}

// SetSecret encrypts and stores a plugin secret via Windows DPAPI.
// Passing an empty string deletes the stored secret.
func (m *Manager) SetSecret(id, key, plain string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	idx, ok := m.byID[id]
	if !ok {
		return fmt.Errorf("未找到插件 %q", id)
	}
	if m.secrets.Secrets == nil {
		m.secrets.Secrets = map[string]map[string]string{}
	}
	if strings.TrimSpace(plain) == "" {
		if bucket := m.secrets.Secrets[id]; bucket != nil {
			delete(bucket, key)
		}
		if m.plugins[idx].SecretSet != nil {
			delete(m.plugins[idx].SecretSet, key)
		}
		return m.saveSecretsLocked()
	}
	enc, err := protectSecret([]byte(plain))
	if err != nil {
		return fmt.Errorf("DPAPI 加密密钥失败: %w", err)
	}
	if m.secrets.Secrets[id] == nil {
		m.secrets.Secrets[id] = map[string]string{}
	}
	m.secrets.Secrets[id][key] = base64.StdEncoding.EncodeToString(enc)
	if m.plugins[idx].SecretSet == nil {
		m.plugins[idx].SecretSet = map[string]bool{}
	}
	m.plugins[idx].SecretSet[key] = true
	return m.saveSecretsLocked()
}

// GetSecret decrypts a single stored secret for the given plugin and key.
func (m *Manager) GetSecret(id, key string) (string, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	bucket := m.secrets.Secrets[id]
	if bucket == nil {
		return "", false, nil
	}
	b64, ok := bucket[key]
	if !ok || b64 == "" {
		return "", false, nil
	}
	raw, err := base64.StdEncoding.DecodeString(b64)
	if err != nil {
		return "", false, err
	}
	plain, err := unprotectSecret(raw)
	if err != nil {
		return "", false, err
	}
	return string(plain), true, nil
}

// Invoke runs an enabled plugin on its configured runtime with timeout, permission,
// and secret injection enforced by the host.
func (m *Manager) Invoke(ctx context.Context, id string, req InvokeParams) (InvokeResult, error) {
	m.mu.Lock()
	idx, ok := m.byID[id]
	if !ok {
		m.mu.Unlock()
		return InvokeResult{}, fmt.Errorf("未找到插件 %q", id)
	}
	p := cloneInstalled(m.plugins[idx])
	if p.LoadErr != "" {
		m.mu.Unlock()
		return InvokeResult{}, fmt.Errorf("插件 %q 无法运行: %s", id, p.LoadErr)
	}
	if !p.Enabled {
		m.mu.Unlock()
		return InvokeResult{}, fmt.Errorf("插件 %q 未启用", p.Manifest.Name)
	}
	if p.NeedsPermissionConsent() {
		m.mu.Unlock()
		return InvokeResult{}, fmt.Errorf("插件 %q 权限已变更，请在「设置 › 插件」重新启用授权", p.Manifest.Name)
	}

	// Merge declared defaults + user settings (non-secret) and separate decrypted DPAPI secrets.
	mergedSettings := p.Manifest.DefaultSettings()
	for k, v := range p.Settings {
		mergedSettings[k] = v
	}
	decryptedSecrets := map[string]string{}
	for _, field := range p.Manifest.Settings {
		if field.Type != SettingSecret {
			continue
		}
		if bucket := m.secrets.Secrets[id]; bucket != nil {
			if b64 := bucket[field.Key]; b64 != "" {
				raw, err := base64.StdEncoding.DecodeString(b64)
				if err != nil {
					m.mu.Unlock()
					return InvokeResult{}, fmt.Errorf("解密插件密钥 %s 失败: %w", field.Key, err)
				}
				plain, err := unprotectSecret(raw)
				if err != nil {
					m.mu.Unlock()
					return InvokeResult{}, fmt.Errorf("DPAPI 解密密钥 %s 失败: %w", field.Key, err)
				}
				decryptedSecrets[field.Key] = string(plain)
				// Also populate mergedSettings for backwards compatibility with older plugins.
				mergedSettings[field.Key] = string(plain)
			}
		}
	}

	req.PluginID = p.Manifest.ID
	req.PluginDir = p.Dir
	req.Entry = p.Manifest.Entry
	req.Settings = mergedSettings
	req.Secrets = decryptedSecrets
	effPerm := p.Manifest.Permissions
	grants := p.EffectiveNetworkHosts()
	effNet := make([]string, 0, len(grants))
	for _, g := range grants {
		effNet = append(effNet, g.Host)
	}
	effPerm.Network = effNet
	req.Permissions = effPerm
	req.TimeoutMS = p.Manifest.EffectiveTimeoutMS()
	req.MemoryLimitMB = p.Manifest.EffectiveMemoryLimitMB()
	if req.Locale == "" {
		req.Locale = "zh-CN"
	}

	timeout := time.Duration(req.TimeoutMS) * time.Millisecond
	if deadline, has := ctx.Deadline(); !has || time.Until(deadline) > timeout {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, timeout)
		defer cancel()
	}

	start := time.Now()
	var res InvokeResult
	var invokeErr error

	switch p.Manifest.Runtime {
	case RuntimeJS:
		if m.runtimeMgr != nil {
			exe, ver, _ := m.runtimeMgr.ResolveExecutable()
			m.jsHostPath = exe
			m.jsHostVer = ver
		} else if m.jsHostPath == "" {
			m.jsHostPath = FindJSHost(m.runtimeDirs...)
		}
		if m.jsHostPath == "" {
			m.mu.Unlock()
			invokeErr = errors.New("未安装 JS 微宿主（请在「设置 › 插件」点击「安装微宿主」按需下载）")
			m.recordStats(id, time.Since(start), invokeErr)
			return InvokeResult{}, invokeErr
		}
		curExe := m.jsHostPath
		curVer := m.jsHostVer
		if m.jsHost == nil || m.jsHost.exePath != curExe {
			old := m.jsHost
			m.jsHost = newSidecarHost(curExe, "", m.idleTTL)
			if old != nil {
				go old.Shutdown()
			}
		}
		host := m.jsHost
		m.mu.Unlock()
		res, invokeErr = host.Invoke(ctx, req)
		// If a newly promoted managed version fails to start, quarantine & roll back to previous automatically.
		if invokeErr != nil && m.runtimeMgr != nil && curVer != "" && curVer != "local" && curVer != "env" &&
			strings.Contains(invokeErr.Error(), "启动宿主进程") {
			if fbExe, fbVer := m.runtimeMgr.SetAsideAndFallback(curVer); fbExe != "" && fbExe != curExe {
				m.mu.Lock()
				m.jsHostPath = fbExe
				m.jsHostVer = fbVer
				m.jsHost = newSidecarHost(fbExe, "", m.idleTTL)
				fbHost := m.jsHost
				m.mu.Unlock()
				res, invokeErr = fbHost.Invoke(ctx, req)
			}
		}

	case RuntimeExec:
		entryPath := filepath.Join(p.Dir, filepath.FromSlash(p.Manifest.Entry))
		if p.Manifest.Daemon {
			d, exists := m.daemons[id]
			if !exists || d.exePath != entryPath {
				old := d
				d = newSidecarHost(entryPath, p.Dir, m.idleTTL)
				m.daemons[id] = d
				if old != nil {
					go old.Shutdown()
				}
			}
			m.mu.Unlock()
			res, invokeErr = d.Invoke(ctx, req)
		} else {
			m.mu.Unlock()
			res, invokeErr = invokeOneshot(ctx, entryPath, p.Dir, req)
		}

	default:
		m.mu.Unlock()
		invokeErr = fmt.Errorf("不支持的插件运行时 %q", p.Manifest.Runtime)
	}
	m.recordStats(id, time.Since(start), invokeErr)
	return res, invokeErr
}

func (m *Manager) recordStats(id string, dur time.Duration, err error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	st := m.stats[id]
	st.Calls++
	st.TotalMS += dur.Milliseconds()
	st.LastRunAt = time.Now()
	if err != nil {
		st.Failures++
		st.LastError = err.Error()
	} else {
		st.LastError = ""
	}
	m.stats[id] = st
	if idx, ok := m.byID[id]; ok {
		m.plugins[idx].Stats = st
	}
}

// Shutdown terminates the JS micro-host and all warm daemon sidecars cleanly.
func (m *Manager) Shutdown() {
	m.mu.Lock()
	js := m.jsHost
	m.jsHost = nil
	daemons := make([]*sidecarHost, 0, len(m.daemons))
	for _, d := range m.daemons {
		daemons = append(daemons, d)
	}
	m.daemons = map[string]*sidecarHost{}
	m.mu.Unlock()

	if js != nil {
		js.Shutdown()
	}
	for _, d := range daemons {
		d.Shutdown()
	}
}

func (m *Manager) reloadLocked() {
	if m.runtimeMgr != nil {
		m.jsHostPath, m.jsHostVer, _ = m.runtimeMgr.ResolveExecutable()
	} else {
		m.jsHostPath = FindJSHost(m.runtimeDirs...)
	}
	seen := map[string]bool{}
	var found []InstalledPlugin

	for i, root := range m.pluginDirs {
		source := "appdata"
		if i == 0 && len(m.pluginDirs) > 1 {
			source = "portable"
		}
		entries, err := os.ReadDir(root)
		if err != nil {
			continue
		}
		for _, ent := range entries {
			if strings.HasPrefix(ent.Name(), ".") || strings.Contains(ent.Name(), ".koma-bak-") {
				continue
			}
			var mf Manifest
			var loadErr string
			var dir string

			if ent.IsDir() {
				dir = filepath.Join(root, ent.Name())
				var foundManifest bool
				mf, foundManifest, loadErr = loadDirManifest(dir, ent.Name())
				if !foundManifest {
					continue
				}
			} else if isSingleFilePlugin(ent.Name()) {
				// Magpie-inspired zero-boilerplate single-file plugin: *.koma.ts / *.koma.js
				dir = root
				mf, loadErr = loadSingleFileManifest(root, ent.Name())
			} else {
				continue
			}

			if loadErr == "" {
				if err := mf.Validate(); err != nil {
					loadErr = err.Error()
				} else {
					entryAbs := filepath.Join(dir, filepath.FromSlash(mf.Entry))
					if st, statErr := os.Stat(entryAbs); statErr != nil || st.IsDir() {
						loadErr = fmt.Sprintf("入口文件不存在: %s", mf.Entry)
					}
				}
			}
			if mf.ID == "" {
				mf.ID = ent.Name()
			}
			if seen[mf.ID] {
				continue
			}
			seen[mf.ID] = true

			row := m.state.Plugins[mf.ID]
			settings := mf.DefaultSettings()
			for k, v := range row.Settings {
				settings[k] = v
			}
			secretSet := map[string]bool{}
			if bucket := m.secrets.Secrets[mf.ID]; bucket != nil {
				for k, v := range bucket {
					if v != "" {
						secretSet[k] = true
					}
				}
			}
			enabled := row.Enabled && loadErr == ""
			if enabled && row.ApprovedPermHash != mf.EffectivePermissionHash() {
				// Permissions changed on disk: require fresh consent before running.
				enabled = false
			}
			var originCopy *PluginOrigin
			if row.Origin != nil {
				oc := *row.Origin
				originCopy = &oc
			}
			var updateCopy *PluginUpdateInfo
			if u, ok := m.updates[mf.ID]; ok {
				uc := u
				updateCopy = &uc
			}
			found = append(found, InstalledPlugin{
				Manifest:         mf,
				Dir:              dir,
				Source:           source,
				Origin:           originCopy,
				Update:           updateCopy,
				Enabled:          enabled,
				ApprovedPermHash: row.ApprovedPermHash,
				Settings:         settings,
				SecretSet:        secretSet,
				Stats:            m.stats[mf.ID],
				LoadErr:          loadErr,
			})
		}
	}

	sort.Slice(found, func(i, j int) bool {
		if found[i].Manifest.Name != found[j].Manifest.Name {
			return found[i].Manifest.Name < found[j].Manifest.Name
		}
		return found[i].Manifest.ID < found[j].Manifest.ID
	})

	m.plugins = found
	m.byID = make(map[string]int, len(found))
	for i, p := range found {
		m.byID[p.Manifest.ID] = i
	}
	_ = m.writeNoteCacheLocked()
}

func (m *Manager) snapshotLocked() []InstalledPlugin {
	out := make([]InstalledPlugin, len(m.plugins))
	for i, p := range m.plugins {
		out[i] = cloneInstalled(p)
	}
	return out
}

func cloneInstalled(p InstalledPlugin) InstalledPlugin {
	cp := p
	cp.Settings = maps.Clone(p.Settings)
	cp.SecretSet = maps.Clone(p.SecretSet)
	if p.Origin != nil {
		oc := *p.Origin
		cp.Origin = &oc
	}
	if p.Update != nil {
		uc := *p.Update
		cp.Update = &uc
	}
	return cp
}

func (m *Manager) statePath() string {
	if m.stateDir == "" {
		return ""
	}
	return filepath.Join(m.stateDir, "plugins.json")
}

func (m *Manager) noteCachePath() string {
	if m.stateDir == "" {
		return ""
	}
	return filepath.Join(m.stateDir, "plugins-index.json")
}

func (m *Manager) secretsPath() string {
	if m.stateDir == "" {
		return ""
	}
	return filepath.Join(m.stateDir, "plugin-secrets.json")
}

func (m *Manager) loadPersistedLocked() {
	if p := m.statePath(); p != "" {
		if raw, err := os.ReadFile(p); err == nil {
			var st persistedState
			if json.Unmarshal(raw, &st) == nil && st.Plugins != nil {
				m.state = st
			}
		}
	}
	if p := m.secretsPath(); p != "" {
		if raw, err := os.ReadFile(p); err == nil {
			var sec persistedSecrets
			if json.Unmarshal(raw, &sec) == nil && sec.Secrets != nil {
				m.secrets = sec
			}
		}
	}
}

func (m *Manager) saveStateLocked() error {
	p := m.statePath()
	if p == "" {
		return nil
	}
	raw, err := json.MarshalIndent(m.state, "", "  ")
	if err != nil {
		return err
	}
	return writeFileAtomic(p, raw, 0o600)
}

func (m *Manager) saveSecretsLocked() error {
	p := m.secretsPath()
	if p == "" {
		return nil
	}
	raw, err := json.MarshalIndent(m.secrets, "", "  ")
	if err != nil {
		return err
	}
	return writeFileAtomic(p, raw, 0o600)
}

func (m *Manager) writeNoteCacheLocked() error {
	p := m.noteCachePath()
	if p == "" {
		return nil
	}
	notes := make([]NoteEntry, 0, len(m.plugins))
	for _, pl := range m.plugins {
		if pl.LoadErr != "" {
			continue
		}
		notes = append(notes, NoteEntry{
			ID:      pl.Manifest.ID,
			Name:    pl.Manifest.Name,
			Runtime: pl.Manifest.Runtime,
			Slots:   pl.Manifest.Slots,
			Enabled: pl.Enabled,
		})
	}
	raw, err := json.MarshalIndent(notes, "", "  ")
	if err != nil {
		return err
	}
	return writeFileAtomic(p, raw, 0o644)
}

func writeFileAtomic(path string, data []byte, perm os.FileMode) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, perm); err != nil {
		return err
	}
	// Preserve previous known-good copy as .bak (Magpie plugins.yml.bak pattern).
	if prev, err := os.ReadFile(path); err == nil && len(prev) > 0 {
		_ = os.WriteFile(path+".bak", prev, perm)
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(path)
		if err2 := os.Rename(tmp, path); err2 != nil {
			_ = os.Remove(tmp)
			return err2
		}
	}
	return nil
}

// loadDirManifest supports both manifest.json and package.json ("koma" section),
// matching Magpie's package.json convention for community packages.
func loadDirManifest(dir, folderName string) (Manifest, bool, string) {
	if raw, err := os.ReadFile(filepath.Join(dir, "manifest.json")); err == nil {
		var mf Manifest
		if err := json.Unmarshal(raw, &mf); err != nil {
			return Manifest{ID: folderName, Name: folderName}, true, fmt.Sprintf("manifest.json 解析失败: %v", err)
		}
		return mf, true, ""
	}
	raw, err := os.ReadFile(filepath.Join(dir, "package.json"))
	if err != nil {
		return Manifest{}, false, ""
	}
	var pkg struct {
		Name        string          `json:"name"`
		Version     string          `json:"version"`
		Description string          `json:"description"`
		Main        string          `json:"main"`
		Koma        json.RawMessage `json:"koma"`
	}
	if err := json.Unmarshal(raw, &pkg); err != nil {
		return Manifest{ID: folderName, Name: folderName}, true, fmt.Sprintf("package.json 解析失败: %v", err)
	}
	if len(pkg.Koma) == 0 || string(pkg.Koma) == "null" {
		return Manifest{}, false, ""
	}
	var mf Manifest
	if err := json.Unmarshal(pkg.Koma, &mf); err != nil {
		return Manifest{ID: folderName, Name: folderName}, true, fmt.Sprintf("package.json#koma 解析失败: %v", err)
	}
	if mf.ID == "" {
		mf.ID = sanitizeIDFromPackageName(pkg.Name, folderName)
	}
	if mf.Name == "" {
		mf.Name = mf.ID
	}
	if mf.Version == "" {
		mf.Version = pkg.Version
	}
	if mf.Description == "" {
		mf.Description = pkg.Description
	}
	if mf.Entry == "" && pkg.Main != "" {
		mf.Entry = pkg.Main
	}
	if mf.Runtime == "" {
		mf.Runtime = RuntimeJS
	}
	if mf.API == "" {
		mf.API = "^1.0"
	}
	return mf, true, ""
}

func sanitizeIDFromPackageName(pkgName, fallback string) string {
	s := strings.TrimSpace(pkgName)
	if idx := strings.LastIndex(s, "/"); idx >= 0 {
		s = s[idx+1:]
	}
	s = strings.ToLower(s)
	if pluginIDRe.MatchString(s) {
		return s
	}
	return strings.ToLower(fallback)
}

func isSingleFilePlugin(name string) bool {
	low := strings.ToLower(name)
	return strings.HasSuffix(low, ".koma.ts") ||
		strings.HasSuffix(low, ".koma.js") ||
		strings.HasSuffix(low, ".koma.mjs")
}

// loadSingleFileManifest discovers a standalone *.koma.ts / *.koma.js plugin
// without spawning the JS host by reading an optional leading `// @koma { ... }` JSON header.
func loadSingleFileManifest(root, fileName string) (Manifest, string) {
	base := fileName
	for _, suf := range []string{".koma.ts", ".koma.js", ".koma.mjs"} {
		if strings.HasSuffix(strings.ToLower(base), suf) {
			base = base[:len(base)-len(suf)]
			break
		}
	}
	id := strings.ToLower(base)
	mf := Manifest{
		ID:      id,
		API:     "^1.0",
		Name:    base,
		Runtime: RuntimeJS,
		Entry:   fileName,
		Slots:   []Slot{SlotOverlayAction},
	}
	raw, err := os.ReadFile(filepath.Join(root, fileName))
	if err != nil {
		return mf, err.Error()
	}
	// Scan top lines for `// @koma { ... }` single-line or multi-line block header.
	lines := strings.Split(strings.ReplaceAll(string(raw), "\r\n", "\n"), "\n")
	for i, ln := range lines {
		if i > 40 {
			break
		}
		trimmed := strings.TrimSpace(ln)
		if strings.HasPrefix(trimmed, "// @koma ") {
			jsonPart := strings.TrimSpace(strings.TrimPrefix(trimmed, "// @koma "))
			if err := json.Unmarshal([]byte(jsonPart), &mf); err != nil {
				return mf, fmt.Sprintf("@koma 头解析失败: %v", err)
			}
			if mf.ID == "" {
				mf.ID = id
			}
			if mf.Name == "" {
				mf.Name = base
			}
			if mf.API == "" {
				mf.API = "^1.0"
			}
			if mf.Runtime == "" {
				mf.Runtime = RuntimeJS
			}
			mf.Entry = fileName
			break
		}
	}
	return mf, ""
}

func cleanUniquePaths(in []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, p := range in {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		c := filepath.Clean(p)
		k := strings.ToLower(c)
		if seen[k] {
			continue
		}
		seen[k] = true
		out = append(out, c)
	}
	return out
}
