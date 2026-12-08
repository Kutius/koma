package plugin

import (
	"context"
	_ "embed"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
)

//go:embed market_builtin.json
var builtinMarketJSON []byte

const (
	// DefaultMarketURL is Koma's official plugin registry on GitHub.
	// Override with KOMA_PLUGIN_MARKET (or set "off" for offline-only builtin metadata).
	DefaultMarketURL = "https://raw.githubusercontent.com/Kutius/koma-plugins/main/registry.json"
	// DefaultMarketMirrorURL is the China-friendly jsDelivr mirror of DefaultMarketURL.
	DefaultMarketMirrorURL = "https://cdn.jsdelivr.net/gh/Kutius/koma-plugins@main/registry.json"
	// DefaultPluginsRepoHomepage is the external developer documentation link shown in Discover.
	DefaultPluginsRepoHomepage = "https://github.com/Kutius/koma-plugins#readme"

	defaultGitHubAPIBase      = "https://api.github.com"
	defaultGitHubRawBase      = "https://raw.githubusercontent.com"
	defaultGitHubCodeloadBase = "https://codeload.github.com"
	defaultJSDelivrGHBase     = "https://cdn.jsdelivr.net/gh"
)

// MarketListing is one discoverable plugin entry from either the official registry
// or GitHub community topic discovery ("koma-plugin").
type MarketListing struct {
	ID              string      `json:"id"`
	Name            string      `json:"name"`
	Version         string      `json:"version,omitempty"`
	Summary         string      `json:"summary,omitempty"`
	Runtime         RuntimeKind `json:"runtime,omitempty"`
	Slots           []Slot      `json:"slots,omitempty"`
	Repo            string      `json:"repo,omitempty"`    // "owner/repo"
	Subpath         string      `json:"subpath,omitempty"` // optional subdir inside repo
	Ref             string      `json:"ref,omitempty"`     // optional branch/tag (default "main")
	DownloadURL     string      `json:"download_url,omitempty"`
	Author          string      `json:"author,omitempty"`
	Official        bool        `json:"official,omitempty"`
	Tags            []string    `json:"tags,omitempty"`
	PermissionsHint string      `json:"permissions_hint,omitempty"`
	Homepage        string      `json:"homepage,omitempty"`
	Stars           int         `json:"stars,omitempty"`
	UpdatedAt       string      `json:"updated_at,omitempty"`
}

// InstallSpec returns the canonical spec string passed to Manager.Install.
func (l MarketListing) InstallSpec() string {
	if l.Official && l.ID != "" && l.Repo != "" {
		return l.ID
	}
	if l.Repo != "" {
		spec := "github:" + l.Repo
		if sp := strings.Trim(l.Subpath, "/"); sp != "" {
			spec += "/" + sp
		}
		if ref := strings.TrimSpace(l.Ref); ref != "" && ref != "main" {
			spec += "@" + ref
		}
		return spec
	}
	if l.DownloadURL != "" {
		return l.DownloadURL
	}
	return l.ID
}

type marketRegistryDoc struct {
	Version int             `json:"version"`
	Plugins []MarketListing `json:"plugins"`
}

// MarketSnapshot is a read-only UI-safe view of both the official registry
// and community GitHub discovery state.
type MarketSnapshot struct {
	Official         []MarketListing `json:"official"`
	Community        []MarketListing `json:"community"`
	LoadingOfficial  bool            `json:"loading_official"`
	LoadingCommunity bool            `json:"loading_community"`
	OfficialLive     bool            `json:"official_live"`
	OfficialErr      string          `json:"official_err,omitempty"`
	CommunityErr     string          `json:"community_err,omitempty"`
	RateLimitedUntil time.Time       `json:"rate_limited_until,omitzero"`
	LastFetched      time.Time       `json:"last_fetched,omitzero"`
}

type marketState struct {
	mu               sync.Mutex
	official         []MarketListing
	community        []MarketListing
	loadingOfficial  bool
	loadingCommunity bool
	officialLive     bool
	officialErr      string
	communityErr     string
	rateLimitedUntil time.Time
	lastOfficialAt   time.Time
	lastCommunityAt  time.Time
}

var builtinMarketOnce = sync.OnceValue(func() []MarketListing {
	var doc marketRegistryDoc
	if err := json.Unmarshal(builtinMarketJSON, &doc); err != nil {
		return nil
	}
	return doc.Plugins
})

// BuiltinMarketListings returns a cloned copy of the lightweight offline fallback metadata.
func BuiltinMarketListings() []MarketListing {
	return cloneMarketListings(builtinMarketOnce())
}

func cloneMarketListings(in []MarketListing) []MarketListing {
	if len(in) == 0 {
		return nil
	}
	out := make([]MarketListing, len(in))
	for i, l := range in {
		cp := l
		cp.Slots = slices.Clone(l.Slots)
		cp.Tags = slices.Clone(l.Tags)
		out[i] = cp
	}
	return out
}

func (m *Manager) marketHTTPClient() *http.Client {
	if m.httpClient != nil {
		return m.httpClient
	}
	return &http.Client{Timeout: 15 * time.Second}
}

func (m *Manager) githubAPIBase() string {
	if m.ghAPIBase != "" {
		return strings.TrimRight(m.ghAPIBase, "/")
	}
	return defaultGitHubAPIBase
}

func (m *Manager) githubRawBase() string {
	if m.ghRawBase != "" {
		return strings.TrimRight(m.ghRawBase, "/")
	}
	return defaultGitHubRawBase
}

func (m *Manager) githubCodeloadBase() string {
	if m.ghCodeloadBase != "" {
		return strings.TrimRight(m.ghCodeloadBase, "/")
	}
	return defaultGitHubCodeloadBase
}

// MarketSnapshot returns the current market listings (immediately populated with
// cached or builtin metadata so UI never blocks on startup).
func (m *Manager) MarketSnapshot() MarketSnapshot {
	m.market.mu.Lock()
	defer m.market.mu.Unlock()
	off := m.market.official
	if len(off) == 0 {
		off = builtinMarketOnce()
	}
	return MarketSnapshot{
		Official:         cloneMarketListings(off),
		Community:        cloneMarketListings(m.market.community),
		LoadingOfficial:  m.market.loadingOfficial,
		LoadingCommunity: m.market.loadingCommunity,
		OfficialLive:     m.market.officialLive,
		OfficialErr:      m.market.officialErr,
		CommunityErr:     m.market.communityErr,
		RateLimitedUntil: m.market.rateLimitedUntil,
		LastFetched:      m.market.lastOfficialAt,
	}
}

// RefreshMarketAsync refreshes both the official registry and community GitHub
// topic listings in the background when stale (or unconditionally when force=true).
func (m *Manager) RefreshMarketAsync(force bool, onChange func()) {
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		_ = m.RefreshOfficialMarket(ctx, force)
		if onChange != nil {
			onChange()
		}
		_ = m.RefreshCommunityMarket(ctx, force)
		if onChange != nil {
			onChange()
		}
	}()
}

// RefreshOfficialMarket fetches the live registry.json (trying China mirror first
// when enabled, falling back to GitHub raw, and caching to disk on success).
func (m *Manager) RefreshOfficialMarket(ctx context.Context, force bool) error {
	m.market.mu.Lock()
	if m.market.loadingOfficial {
		m.market.mu.Unlock()
		return nil
	}
	if !force && m.market.officialLive && time.Since(m.market.lastOfficialAt) < 10*time.Minute {
		m.market.mu.Unlock()
		return nil
	}
	m.market.loadingOfficial = true
	m.market.mu.Unlock()

	defer func() {
		m.market.mu.Lock()
		m.market.loadingOfficial = false
		m.market.mu.Unlock()
	}()

	urls := m.officialMarketURLs()
	if len(urls) == 0 {
		// Explicitly offline ("off")
		m.market.mu.Lock()
		m.market.official = cloneMarketListings(builtinMarketOnce())
		m.market.officialLive = false
		m.market.officialErr = ""
		m.market.lastOfficialAt = time.Now()
		m.market.mu.Unlock()
		return nil
	}

	var lastErr error
	for _, u := range urls {
		listings, err := m.fetchRegistryURL(ctx, u)
		if err == nil && len(listings) > 0 {
			m.market.mu.Lock()
			m.market.official = listings
			m.market.officialLive = true
			m.market.officialErr = ""
			m.market.lastOfficialAt = time.Now()
			m.market.mu.Unlock()
			m.saveMarketCache(listings)
			return nil
		}
		lastErr = err
	}

	m.market.mu.Lock()
	if len(m.market.official) == 0 {
		if cached := m.loadMarketCache(); len(cached) > 0 {
			m.market.official = cached
		} else {
			m.market.official = cloneMarketListings(builtinMarketOnce())
		}
	}
	m.market.officialLive = false
	if lastErr != nil {
		m.market.officialErr = lastErr.Error()
	}
	m.market.mu.Unlock()
	return lastErr
}

func (m *Manager) officialMarketURLs() []string {
	if custom := strings.TrimSpace(m.marketURL); custom != "" {
		if strings.EqualFold(custom, "off") {
			return nil
		}
		return []string{custom}
	}
	if env := strings.TrimSpace(os.Getenv("KOMA_PLUGIN_MARKET")); env != "" {
		if strings.EqualFold(env, "off") {
			return nil
		}
		return []string{env}
	}
	if m.UseChinaMirror() {
		return []string{DefaultMarketMirrorURL, DefaultMarketURL}
	}
	return []string{DefaultMarketURL, DefaultMarketMirrorURL}
}

func (m *Manager) fetchRegistryURL(ctx context.Context, targetURL string) ([]MarketListing, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, targetURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "Koma-Plugin-Market/1.0")
	req.Header.Set("Accept", "application/json")
	resp, err := m.marketHTTPClient().Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	if err != nil {
		return nil, err
	}
	var doc marketRegistryDoc
	if err := json.Unmarshal(body, &doc); err != nil {
		return nil, fmt.Errorf("解析插件清单失败: %w", err)
	}
	for i := range doc.Plugins {
		if doc.Plugins[i].Runtime == "" {
			doc.Plugins[i].Runtime = RuntimeJS
		}
	}
	return doc.Plugins, nil
}

// RefreshCommunityMarket discovers community GitHub repositories tagged with
// topic "koma-plugin" (excluding the official registry repo to avoid duplicates).
func (m *Manager) RefreshCommunityMarket(ctx context.Context, force bool) error {
	if strings.EqualFold(strings.TrimSpace(m.marketURL), "off") ||
		strings.EqualFold(strings.TrimSpace(os.Getenv("KOMA_PLUGIN_MARKET")), "off") {
		return nil
	}

	m.market.mu.Lock()
	if m.market.loadingCommunity {
		m.market.mu.Unlock()
		return nil
	}
	if !force && time.Since(m.market.lastCommunityAt) < 15*time.Minute && m.market.communityErr == "" {
		m.market.mu.Unlock()
		return nil
	}
	if !m.market.rateLimitedUntil.IsZero() && time.Now().Before(m.market.rateLimitedUntil) {
		m.market.mu.Unlock()
		return fmt.Errorf("GitHub API 限流中，请于 %s 后重试", m.market.rateLimitedUntil.Format("15:04"))
	}
	m.market.loadingCommunity = true
	m.market.mu.Unlock()

	defer func() {
		m.market.mu.Lock()
		m.market.loadingCommunity = false
		m.market.mu.Unlock()
	}()

	searchURL := m.githubAPIBase() + "/search/repositories?q=" + url.QueryEscape("topic:koma-plugin archived:false") + "&sort=stars&per_page=20"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, searchURL, nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", "Koma-Plugin-Market/1.0")
	req.Header.Set("Accept", "application/vnd.github+json")
	if tok := strings.TrimSpace(os.Getenv("GITHUB_TOKEN")); tok != "" {
		req.Header.Set("Authorization", "Bearer "+tok)
	}

	resp, err := m.marketHTTPClient().Do(req)
	if err != nil {
		m.market.mu.Lock()
		m.market.communityErr = "无法连接 GitHub 搜索社区插件"
		m.market.mu.Unlock()
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusForbidden || resp.StatusCode == http.StatusTooManyRequests {
		resetAt := time.Now().Add(10 * time.Minute)
		if hdr := resp.Header.Get("X-RateLimit-Reset"); hdr != "" {
			if sec, err := parseUnixInt64(hdr); err == nil && sec > 0 {
				resetAt = time.Unix(sec, 0)
			}
		}
		msg := fmt.Sprintf("GitHub API 触发限流，将于 %s 恢复", resetAt.Format("15:04"))
		m.market.mu.Lock()
		m.market.rateLimitedUntil = resetAt
		m.market.communityErr = msg
		m.market.mu.Unlock()
		return fmt.Errorf("%s", msg)
	}
	if resp.StatusCode != http.StatusOK {
		msg := fmt.Sprintf("社区发现查询失败 (HTTP %d)", resp.StatusCode)
		m.market.mu.Lock()
		m.market.communityErr = msg
		m.market.mu.Unlock()
		return fmt.Errorf("%s", msg)
	}

	body, err := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	if err != nil {
		return err
	}
	var sr struct {
		Items []struct {
			FullName      string `json:"full_name"`
			Name          string `json:"name"`
			Description   string `json:"description"`
			HTMLURL       string `json:"html_url"`
			DefaultBranch string `json:"default_branch"`
			Stars         int    `json:"stargazers_count"`
			UpdatedAt     string `json:"pushed_at"`
			Owner         struct {
				Login string `json:"login"`
			} `json:"owner"`
			Topics []string `json:"topics"`
		} `json:"items"`
	}
	if err := json.Unmarshal(body, &sr); err != nil {
		return err
	}

	// Build a set of official repos/IDs to avoid duplicating official listings.
	m.market.mu.Lock()
	officialRepos := map[string]bool{"kutius/koma-plugins": true}
	for _, l := range m.market.official {
		if l.Repo != "" && l.Subpath == "" {
			officialRepos[strings.ToLower(l.Repo)] = true
		}
	}
	m.market.mu.Unlock()

	var community []MarketListing
	for _, item := range sr.Items {
		if officialRepos[strings.ToLower(item.FullName)] {
			continue
		}
		branch := item.DefaultBranch
		if branch == "" {
			branch = "main"
		}
		listing := MarketListing{
			ID:              strings.ToLower(item.Name),
			Name:            item.Name,
			Summary:         strings.TrimSpace(item.Description),
			Runtime:         RuntimeJS,
			Repo:            item.FullName,
			Ref:             branch,
			Author:          item.Owner.Login,
			Official:        false,
			Homepage:        item.HTMLURL,
			Stars:           item.Stars,
			UpdatedAt:       item.UpdatedAt,
			PermissionsHint: "第三方开源仓库 · 安装前请确认可信",
		}
		// Best-effort fetch of root manifest.json so Discover shows real plugin name, version, and slots.
		if mf, ok := m.fetchRepoRootManifest(ctx, item.FullName, branch); ok {
			if mf.ID != "" {
				listing.ID = mf.ID
			}
			if mf.Name != "" {
				listing.Name = mf.Name
			}
			if mf.Version != "" {
				listing.Version = mf.Version
			}
			if mf.Description != "" {
				listing.Summary = mf.Description
			}
			listing.Runtime = mf.Runtime
			listing.Slots = mf.Slots
			listing.PermissionsHint = mf.Permissions.Summary()
		}
		community = append(community, listing)
	}

	m.market.mu.Lock()
	m.market.community = community
	m.market.communityErr = ""
	m.market.rateLimitedUntil = time.Time{}
	m.market.lastCommunityAt = time.Now()
	m.market.mu.Unlock()
	return nil
}

func (m *Manager) fetchRepoRootManifest(ctx context.Context, repo, ref string) (Manifest, bool) {
	urls := m.rawFileURLs(repo, ref, "manifest.json")
	for _, u := range urls {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
		if err != nil {
			continue
		}
		req.Header.Set("User-Agent", "Koma-Plugin-Market/1.0")
		resp, err := m.marketHTTPClient().Do(req)
		if err != nil {
			continue
		}
		if resp.StatusCode != http.StatusOK {
			resp.Body.Close()
			continue
		}
		b, err := io.ReadAll(io.LimitReader(resp.Body, 256<<10))
		resp.Body.Close()
		if err != nil {
			continue
		}
		var mf Manifest
		if err := json.Unmarshal(b, &mf); err == nil && mf.Validate() == nil {
			return mf, true
		}
	}
	return Manifest{}, false
}

func (m *Manager) rawFileURLs(repo, ref, filePath string) []string {
	cleanPath := strings.TrimPrefix(filePath, "/")
	rawURL := fmt.Sprintf("%s/%s/%s/%s", m.githubRawBase(), repo, ref, cleanPath)
	if m.ghRawBase != "" {
		return []string{rawURL}
	}
	mirrorURL := fmt.Sprintf("%s/%s@%s/%s", defaultJSDelivrGHBase, repo, ref, cleanPath)
	if m.UseChinaMirror() {
		return []string{mirrorURL, rawURL}
	}
	return []string{rawURL, mirrorURL}
}

func (m *Manager) marketCachePath() string {
	if m.stateDir == "" {
		return ""
	}
	return filepath.Join(m.stateDir, "market-cache.json")
}

func (m *Manager) saveMarketCache(listings []MarketListing) {
	p := m.marketCachePath()
	if p == "" || len(listings) == 0 {
		return
	}
	_ = os.MkdirAll(filepath.Dir(p), 0o755)
	b, err := json.MarshalIndent(marketRegistryDoc{Version: 1, Plugins: listings}, "", "  ")
	if err == nil {
		_ = writeFileAtomic(p, b, 0o644)
	}
}

func (m *Manager) loadMarketCache() []MarketListing {
	p := m.marketCachePath()
	if p == "" {
		return nil
	}
	b, err := os.ReadFile(p)
	if err != nil {
		return nil
	}
	var doc marketRegistryDoc
	if err := json.Unmarshal(b, &doc); err != nil {
		return nil
	}
	return doc.Plugins
}

func parseUnixInt64(s string) (int64, error) {
	var v int64
	for _, r := range strings.TrimSpace(s) {
		if r < '0' || r > '9' {
			return 0, fmt.Errorf("invalid int %q", s)
		}
		v = v*10 + int64(r-'0')
	}
	return v, nil
}
