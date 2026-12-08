package plugin

import (
	"archive/zip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

const (
	maxPluginArchiveBytes = 32 << 20 // 32 MiB zip/download hard cap
	maxPluginFileBytes    = 16 << 20 // 16 MiB per extracted file cap
	maxPluginFileCount    = 512      // max files per plugin package
)

// PluginOrigin tracks where an installed plugin came from so Koma can display
// transparent provenance and check/apply updates reliably.
type PluginOrigin struct {
	Kind        string    `json:"kind"` // "registry", "github", "url", "local"
	Spec        string    `json:"spec,omitempty"`
	Repo        string    `json:"repo,omitempty"`
	Subpath     string    `json:"subpath,omitempty"`
	Ref         string    `json:"ref,omitempty"`
	Commit      string    `json:"commit,omitempty"`
	URL         string    `json:"url,omitempty"`
	SourcePath  string    `json:"source_path,omitempty"`
	Official    bool      `json:"official,omitempty"`
	Homepage    string    `json:"homepage,omitempty"`
	InstalledAt time.Time `json:"installed_at,omitzero"`
	UpdatedAt   time.Time `json:"updated_at,omitzero"`
}

// ShortCommit returns the 7-character git SHA prefix when present.
func (o PluginOrigin) ShortCommit() string {
	if len(o.Commit) > 7 {
		return o.Commit[:7]
	}
	return o.Commit
}

// PluginUpdateInfo records the honest outcome of checking one plugin for updates
// (inspired by Magpie's Look model: a failed check never claims "up to date").
type PluginUpdateInfo struct {
	PluginID       string    `json:"plugin_id"`
	Status         string    `json:"status"` // "available", "up_to_date", "unknown"
	CurrentVersion string    `json:"current_version,omitempty"`
	LatestVersion  string    `json:"latest_version,omitempty"`
	CurrentCommit  string    `json:"current_commit,omitempty"`
	LatestCommit   string    `json:"latest_commit,omitempty"`
	CheckedAt      time.Time `json:"checked_at,omitzero"`
	Error          string    `json:"error,omitempty"`
}

// InstallResult describes a freshly installed or updated plugin.
type InstallResult struct {
	Plugin          InstalledPlugin
	Updated         bool
	NeedsJSHost     bool
	PermissionsGrow bool
}

type githubSpec struct {
	Repo    string // "owner/repo"
	Subpath string // optional subpath inside repo
	Ref     string // branch, tag, or commit (optional, defaults to repo default branch)
}

var ghRepoRe = regexp.MustCompile(`^[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+$`)

// ParseGitHubSpec parses "github:owner/repo[/subpath][@ref]", "owner/repo", or
// "https://github.com/owner/repo[/tree/<ref>/<subpath>]".
func ParseGitHubSpec(raw string) (githubSpec, bool) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return githubSpec{}, false
	}

	// 1. github:owner/repo[/subpath][@ref]
	if strings.HasPrefix(strings.ToLower(s), "github:") {
		rest := strings.TrimSpace(s[len("github:"):])
		return splitGitHubPath(rest)
	}

	// 2. Full GitHub URL
	if strings.HasPrefix(strings.ToLower(s), "https://github.com/") ||
		strings.HasPrefix(strings.ToLower(s), "http://github.com/") {
		u, err := url.Parse(s)
		if err != nil {
			return githubSpec{}, false
		}
		segs := strings.Split(strings.Trim(u.Path, "/"), "/")
		if len(segs) < 2 {
			return githubSpec{}, false
		}
		owner := segs[0]
		repo := strings.TrimSuffix(segs[1], ".git")
		if !ghRepoRe.MatchString(owner + "/" + repo) {
			return githubSpec{}, false
		}
		out := githubSpec{Repo: owner + "/" + repo}
		if len(segs) >= 4 && (segs[2] == "tree" || segs[2] == "blob") {
			out.Ref = segs[3]
			if len(segs) > 4 {
				out.Subpath = path.Clean(strings.Join(segs[4:], "/"))
			}
		}
		return out, true
	}

	// 3. Bare owner/repo (no drive letter, no leading dot/slash, no spaces)
	if !strings.Contains(s, "://") && !strings.Contains(s, "\\") && !strings.HasPrefix(s, ".") && !strings.HasPrefix(s, "/") {
		if gs, ok := splitGitHubPath(s); ok {
			return gs, true
		}
	}
	return githubSpec{}, false
}

func splitGitHubPath(rest string) (githubSpec, bool) {
	rest = strings.Trim(rest, "/")
	ref := ""
	if at := strings.LastIndex(rest, "@"); at > 0 {
		ref = strings.TrimSpace(rest[at+1:])
		rest = rest[:at]
	}
	if hash := strings.LastIndex(rest, "#"); hash > 0 && ref == "" {
		ref = strings.TrimSpace(rest[hash+1:])
		rest = rest[:hash]
	}
	segs := strings.Split(strings.Trim(rest, "/"), "/")
	if len(segs) < 2 {
		return githubSpec{}, false
	}
	repo := segs[0] + "/" + strings.TrimSuffix(segs[1], ".git")
	if !ghRepoRe.MatchString(repo) {
		return githubSpec{}, false
	}
	sub := ""
	if len(segs) > 2 {
		sub = path.Clean(strings.Join(segs[2:], "/"))
		if sub == "." || strings.HasPrefix(sub, "..") {
			return githubSpec{}, false
		}
	}
	return githubSpec{Repo: repo, Subpath: sub, Ref: ref}, true
}

// Install installs or updates a plugin from a registry ID/short-name, GitHub spec/URL,
// direct HTTP(S) .zip/.koma.ts URL, or local directory/.zip/.koma.ts path.
// Existing settings and DPAPI secrets are preserved across upgrades; if installation
// fails halfway, any previous version is restored atomically.
func (m *Manager) Install(ctx context.Context, rawSpec string) (InstallResult, error) {
	spec := strings.TrimSpace(rawSpec)
	if spec == "" {
		return InstallResult{}, errors.New("请输入插件名称、GitHub 仓库、下载地址或本地路径")
	}
	targetRoot := m.PrimaryPluginDir()
	if targetRoot == "" {
		return InstallResult{}, errors.New("未配置可写的插件目录")
	}
	if err := os.MkdirAll(targetRoot, 0o755); err != nil {
		return InstallResult{}, fmt.Errorf("创建插件目录失败: %w", err)
	}

	// Stage into a sibling temp directory so final rename is atomic on the same volume.
	stageParent, err := os.MkdirTemp(targetRoot, ".koma-stage-*")
	if err != nil {
		return InstallResult{}, fmt.Errorf("创建临时安装目录失败: %w", err)
	}
	defer os.RemoveAll(stageParent)

	var (
		stagedDir  string
		singleFile string
		origin     PluginOrigin
	)

	// 1. Check local filesystem path first if it exists on disk.
	if st, statErr := os.Stat(spec); statErr == nil {
		stagedDir, singleFile, origin, err = m.stageLocal(spec, st, stageParent)
		if err != nil {
			return InstallResult{}, err
		}
	} else if listing, ok := m.resolveRegistryListing(ctx, spec); ok {
		// 2. Known official or community market listing by ID or short name.
		stagedDir, singleFile, origin, err = m.stageFromListing(ctx, listing, stageParent)
		if err != nil {
			return InstallResult{}, err
		}
	} else if gs, ok := ParseGitHubSpec(spec); ok {
		// 3. GitHub repo spec or URL.
		stagedDir, singleFile, origin, err = m.stageFromGitHub(ctx, gs, spec, false, "", stageParent)
		if err != nil {
			return InstallResult{}, err
		}
	} else if isHTTPURL(spec) {
		// 4. Direct HTTP(S) .zip or .koma.ts/.koma.js URL.
		stagedDir, singleFile, origin, err = m.stageFromURL(ctx, spec, stageParent)
		if err != nil {
			return InstallResult{}, err
		}
	} else {
		return InstallResult{}, fmt.Errorf("无法识别插件来源 %q（支持官方插件名、github:owner/repo、https:// 链接或本地目录）", spec)
	}

	// Validate staged package strictly before touching user's live plugins directory.
	var (
		mf      Manifest
		loadErr string
	)
	if singleFile != "" {
		mf, loadErr = loadSingleFileManifest(filepath.Dir(singleFile), filepath.Base(singleFile))
	} else {
		var found bool
		mf, found, loadErr = loadDirManifest(stagedDir, filepath.Base(stagedDir))
		if !found {
			// Also check if the folder contains a single *.koma.ts / *.koma.js plugin file.
			if entries, rerr := os.ReadDir(stagedDir); rerr == nil {
				var singles []string
				for _, ent := range entries {
					if !ent.IsDir() && isSingleFilePlugin(ent.Name()) {
						singles = append(singles, filepath.Join(stagedDir, ent.Name()))
					}
				}
				if len(singles) == 1 {
					singleFile = singles[0]
					mf, loadErr = loadSingleFileManifest(filepath.Dir(singleFile), filepath.Base(singleFile))
					found = true
				}
			}
		}
		if !found {
			return InstallResult{}, errors.New("未找到合法插件清单（需包含 manifest.json、package.json#koma 或 *.koma.ts 单文件）")
		}
	}
	if loadErr != "" {
		return InstallResult{}, fmt.Errorf("插件校验未通过: %s", loadErr)
	}
	if err := mf.Validate(); err != nil {
		return InstallResult{}, fmt.Errorf("插件清单无效: %w", err)
	}
	if singleFile == "" {
		entryAbs := filepath.Join(stagedDir, filepath.FromSlash(mf.Entry))
		if st, err := os.Stat(entryAbs); err != nil || st.IsDir() {
			return InstallResult{}, fmt.Errorf("插件入口文件不存在: %s", mf.Entry)
		}
	}

	// Commit into targetRoot with atomic swap & rollback if updating an existing plugin.
	now := time.Now()
	origin.UpdatedAt = now

	var (
		existed         bool
		prevPermHash    string
		prevInstalledAt time.Time
	)
	m.mu.Lock()
	if idx, ok := m.byID[mf.ID]; ok {
		existed = true
		prevPermHash = m.plugins[idx].ApprovedPermHash
		if m.plugins[idx].Origin != nil {
			prevInstalledAt = m.plugins[idx].Origin.InstalledAt
		}
	}
	// Stop any running daemon for this plugin so Windows unlocks files cleanly.
	if h, ok := m.daemons[mf.ID]; ok {
		h.Shutdown()
		delete(m.daemons, mf.ID)
	}
	m.mu.Unlock()

	if prevInstalledAt.IsZero() {
		origin.InstalledAt = now
	} else {
		origin.InstalledAt = prevInstalledAt
	}

	if singleFile != "" {
		ext := ".koma.ts"
		if strings.HasSuffix(strings.ToLower(singleFile), ".koma.js") {
			ext = ".koma.js"
		}
		destFile := filepath.Join(targetRoot, mf.ID+ext)
		if err := commitSingleFileAtomic(singleFile, destFile); err != nil {
			return InstallResult{}, fmt.Errorf("安装单文件插件失败: %w", err)
		}
	} else {
		destDir := filepath.Join(targetRoot, mf.ID)
		if err := commitDirAtomic(stagedDir, destDir); err != nil {
			return InstallResult{}, fmt.Errorf("安装插件目录失败: %w", err)
		}
	}

	// Persist origin metadata & preserve settings/secrets.
	// Auto-enable brand-new zero-sensitive-permission offline plugins immediately upon
	// explicit user install so they work out of the box with zero extra clicks.
	m.mu.Lock()
	row := m.state.Plugins[mf.ID]
	originCopy := origin
	row.Origin = &originCopy
	permGrew := existed && prevPermHash != "" && prevPermHash != mf.EffectivePermissionHash()
	if permGrew {
		row.Enabled = false
	} else if !existed && !mf.HasSensitivePermissions() {
		row.Enabled = true
		row.ApprovedPermHash = mf.EffectivePermissionHash()
	}
	m.state.Plugins[mf.ID] = row
	delete(m.updates, mf.ID)
	_ = m.saveStateLocked()
	m.reloadLocked()
	var installed InstalledPlugin
	if idx, ok := m.byID[mf.ID]; ok {
		installed = cloneInstalled(m.plugins[idx])
	}
	m.mu.Unlock()

	needsJS := mf.Runtime == RuntimeJS && !m.JSHostStatus().Installed
	return InstallResult{
		Plugin:          installed,
		Updated:         existed,
		NeedsJSHost:     needsJS,
		PermissionsGrow: permGrew,
	}, nil
}

func (m *Manager) resolveRegistryListing(ctx context.Context, spec string) (MarketListing, bool) {
	key := strings.ToLower(strings.TrimSpace(spec))
	if key == "" {
		return MarketListing{}, false
	}
	snap := m.MarketSnapshot()
	all := append(snap.Official, snap.Community...)
	for _, l := range all {
		short := strings.TrimPrefix(strings.ToLower(l.ID), "koma-")
		if strings.ToLower(l.ID) == key || short == key || strings.ToLower(l.Name) == key {
			return l, true
		}
	}
	return MarketListing{}, false
}

func (m *Manager) stageFromListing(ctx context.Context, l MarketListing, stageParent string) (string, string, PluginOrigin, error) {
	if l.Repo != "" {
		gs := githubSpec{Repo: l.Repo, Subpath: l.Subpath, Ref: l.Ref}
		dir, sf, origin, err := m.stageFromGitHub(ctx, gs, l.InstallSpec(), l.Official, l.Homepage, stageParent)
		if err != nil {
			return "", "", PluginOrigin{}, err
		}
		if l.Official {
			origin.Kind = "registry"
		}
		return dir, sf, origin, nil
	}
	if l.DownloadURL != "" {
		dir, sf, origin, err := m.stageFromURL(ctx, l.DownloadURL, stageParent)
		if err != nil {
			return "", "", PluginOrigin{}, err
		}
		origin.Official = l.Official
		origin.Homepage = l.Homepage
		return dir, sf, origin, nil
	}
	return "", "", PluginOrigin{}, fmt.Errorf("插件清单项 %q 缺少下载源", l.ID)
}

func (m *Manager) stageFromGitHub(
	ctx context.Context,
	gs githubSpec,
	rawSpec string,
	official bool,
	homepage string,
	stageParent string,
) (string, string, PluginOrigin, error) {
	ref := gs.Ref
	commitSHA := ""

	// Resolve default branch & latest commit SHA (best-effort: falls back to "main" if API rate-limited).
	branch, sha, _ := m.queryGitHubHead(ctx, gs.Repo, ref)
	if ref == "" {
		if branch != "" {
			ref = branch
		} else {
			ref = "main"
		}
	}
	commitSHA = sha

	zipPath := filepath.Join(stageParent, "repo.zip")
	if err := m.downloadGitHubZip(ctx, gs.Repo, ref, zipPath); err != nil {
		// If user didn't specify a ref and "main" failed, try "master" before giving up.
		if gs.Ref == "" && ref == "main" {
			if err2 := m.downloadGitHubZip(ctx, gs.Repo, "master", zipPath); err2 == nil {
				ref = "master"
			} else {
				return "", "", PluginOrigin{}, fmt.Errorf("下载 GitHub 仓库 %s 失败: %w", gs.Repo, err)
			}
		} else {
			return "", "", PluginOrigin{}, fmt.Errorf("下载 GitHub 仓库 %s 失败: %w", gs.Repo, err)
		}
	}

	extracted := filepath.Join(stageParent, "extracted")
	if err := extractZipSafe(zipPath, extracted, true); err != nil {
		return "", "", PluginOrigin{}, fmt.Errorf("解压仓库归档失败: %w", err)
	}

	plugRoot := extracted
	if gs.Subpath != "" {
		plugRoot = filepath.Join(extracted, filepath.FromSlash(gs.Subpath))
		st, err := os.Stat(plugRoot)
		if err != nil || !st.IsDir() {
			return "", "", PluginOrigin{}, fmt.Errorf("仓库 %s 中未找到子目录 %q", gs.Repo, gs.Subpath)
		}
	}

	if homepage == "" {
		homepage = "https://github.com/" + gs.Repo
		if gs.Subpath != "" {
			homepage += "/tree/" + ref + "/" + gs.Subpath
		}
	}

	origin := PluginOrigin{
		Kind:     "github",
		Spec:     rawSpec,
		Repo:     gs.Repo,
		Subpath:  gs.Subpath,
		Ref:      ref,
		Commit:   commitSHA,
		Official: official,
		Homepage: homepage,
	}
	return plugRoot, "", origin, nil
}

func (m *Manager) stageFromURL(ctx context.Context, rawURL, stageParent string) (string, string, PluginOrigin, error) {
	u, err := url.Parse(rawURL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return "", "", PluginOrigin{}, fmt.Errorf("无效下载链接: %s", rawURL)
	}
	lowerPath := strings.ToLower(u.Path)
	origin := PluginOrigin{
		Kind:     "url",
		Spec:     rawURL,
		URL:      rawURL,
		Homepage: rawURL,
	}

	if strings.HasSuffix(lowerPath, ".koma.ts") || strings.HasSuffix(lowerPath, ".koma.js") {
		base := path.Base(u.Path)
		if base == "" || base == "." || base == "/" {
			base = "plugin.koma.ts"
		}
		dst := filepath.Join(stageParent, base)
		if err := m.downloadToFile(ctx, rawURL, dst, maxPluginFileBytes); err != nil {
			return "", "", PluginOrigin{}, fmt.Errorf("下载插件文件失败: %w", err)
		}
		return "", dst, origin, nil
	}

	// Default: treat as zip archive
	zipPath := filepath.Join(stageParent, "download.zip")
	if err := m.downloadToFile(ctx, rawURL, zipPath, maxPluginArchiveBytes); err != nil {
		return "", "", PluginOrigin{}, fmt.Errorf("下载插件压缩包失败: %w", err)
	}
	extracted := filepath.Join(stageParent, "extracted")
	if err := extractZipSafe(zipPath, extracted, false); err != nil {
		return "", "", PluginOrigin{}, fmt.Errorf("解压插件压缩包失败: %w", err)
	}
	plugRoot := unwrapSingleRootDir(extracted)
	return plugRoot, "", origin, nil
}

func (m *Manager) stageLocal(localPath string, st os.FileInfo, stageParent string) (string, string, PluginOrigin, error) {
	absPath, err := filepath.Abs(localPath)
	if err != nil {
		absPath = localPath
	}
	origin := PluginOrigin{
		Kind:       "local",
		Spec:       absPath,
		SourcePath: absPath,
	}

	if st.IsDir() {
		dst := filepath.Join(stageParent, "local-dir")
		if err := copyDirSafe(absPath, dst); err != nil {
			return "", "", PluginOrigin{}, fmt.Errorf("复制本地插件目录失败: %w", err)
		}
		return dst, "", origin, nil
	}

	lower := strings.ToLower(absPath)
	if strings.HasSuffix(lower, ".koma.ts") || strings.HasSuffix(lower, ".koma.js") {
		dst := filepath.Join(stageParent, filepath.Base(absPath))
		if err := copyFileSafe(absPath, dst, maxPluginFileBytes); err != nil {
			return "", "", PluginOrigin{}, fmt.Errorf("复制本地插件文件失败: %w", err)
		}
		return "", dst, origin, nil
	}
	if strings.HasSuffix(lower, ".zip") {
		extracted := filepath.Join(stageParent, "local-zip")
		if err := extractZipSafe(absPath, extracted, false); err != nil {
			return "", "", PluginOrigin{}, fmt.Errorf("解压本地插件包失败: %w", err)
		}
		return unwrapSingleRootDir(extracted), "", origin, nil
	}
	return "", "", PluginOrigin{}, errors.New("仅支持选择插件文件夹、.zip 压缩包或 .koma.ts / .koma.js 单文件")
}

// CheckUpdates checks every installed plugin that has a remote origin (registry or github)
// and records honest per-plugin update status (available / up_to_date / unknown).
func (m *Manager) CheckUpdates(ctx context.Context) map[string]PluginUpdateInfo {
	// Refresh official registry first so registry-sourced plugins see newest versions.
	_ = m.RefreshOfficialMarket(ctx, true)
	snap := m.MarketSnapshot()
	byID := make(map[string]MarketListing, len(snap.Official))
	for _, l := range snap.Official {
		byID[l.ID] = l
	}

	installed := m.List()
	now := time.Now()
	results := make(map[string]PluginUpdateInfo)

	for _, p := range installed {
		if p.Origin == nil || p.Origin.Kind == "local" || p.Origin.Kind == "url" {
			continue
		}
		info := PluginUpdateInfo{
			PluginID:       p.Manifest.ID,
			CurrentVersion: p.Manifest.Version,
			CurrentCommit:  p.Origin.ShortCommit(),
			CheckedAt:      now,
		}

		// 1. Official registry plugin: compare semver first, then commit if available.
		if l, ok := byID[p.Manifest.ID]; ok && l.Version != "" {
			info.LatestVersion = l.Version
			if semverNewer(l.Version, p.Manifest.Version) {
				info.Status = "available"
			} else if p.Origin.Repo != "" && p.Origin.Commit != "" {
				_, latestSHA, err := m.queryGitHubHead(ctx, p.Origin.Repo, p.Origin.Ref)
				if err != nil {
					info.Status = "up_to_date" // Registry itself succeeded and version matches
				} else if latestSHA != "" && !strings.EqualFold(latestSHA, p.Origin.Commit) {
					info.LatestCommit = shortSHA(latestSHA)
					info.Status = "available"
				} else {
					info.Status = "up_to_date"
				}
			} else {
				info.Status = "up_to_date"
			}
			results[p.Manifest.ID] = info
			continue
		}

		// 2. GitHub-sourced plugin: compare HEAD commit SHA.
		if p.Origin.Repo != "" {
			_, latestSHA, err := m.queryGitHubHead(ctx, p.Origin.Repo, p.Origin.Ref)
			if err != nil {
				info.Status = "unknown"
				info.Error = err.Error()
			} else if latestSHA == "" {
				info.Status = "unknown"
				info.Error = "未获取到远端最新提交"
			} else if p.Origin.Commit != "" && !strings.EqualFold(latestSHA, p.Origin.Commit) {
				info.LatestCommit = shortSHA(latestSHA)
				info.Status = "available"
			} else {
				info.LatestCommit = shortSHA(latestSHA)
				info.Status = "up_to_date"
			}
			results[p.Manifest.ID] = info
		}
	}

	m.mu.Lock()
	for id, inf := range results {
		m.updates[id] = inf
	}
	for i := range m.plugins {
		if inf, ok := m.updates[m.plugins[i].Manifest.ID]; ok {
			uc := inf
			m.plugins[i].Update = &uc
		}
	}
	m.mu.Unlock()
	return results
}

// UpdatePlugin updates a single installed plugin from its recorded origin.
func (m *Manager) UpdatePlugin(ctx context.Context, id string) (InstallResult, error) {
	m.mu.Lock()
	idx, ok := m.byID[id]
	if !ok {
		m.mu.Unlock()
		return InstallResult{}, fmt.Errorf("未找到插件 %q", id)
	}
	p := cloneInstalled(m.plugins[idx])
	m.mu.Unlock()

	if p.Origin == nil {
		return InstallResult{}, errors.New("该插件为手动放置，无远端更新源")
	}
	var spec string
	switch p.Origin.Kind {
	case "registry":
		spec = p.Manifest.ID
	case "github":
		spec = "github:" + p.Origin.Repo
		if p.Origin.Subpath != "" {
			spec += "/" + strings.Trim(p.Origin.Subpath, "/")
		}
		if p.Origin.Ref != "" {
			spec += "@" + p.Origin.Ref
		}
	case "url":
		spec = p.Origin.URL
	case "local":
		if p.Origin.SourcePath != "" {
			spec = p.Origin.SourcePath
		}
	}
	if spec == "" {
		return InstallResult{}, errors.New("插件缺少可更新的来源信息")
	}
	return m.Install(ctx, spec)
}

// UpdateAll updates every installed plugin currently marked Status == "available".
func (m *Manager) UpdateAll(ctx context.Context) (updated int, errs []string) {
	m.mu.Lock()
	var ids []string
	for id, u := range m.updates {
		if u.Status == "available" {
			ids = append(ids, id)
		}
	}
	m.mu.Unlock()

	for _, id := range ids {
		if _, err := m.UpdatePlugin(ctx, id); err != nil {
			errs = append(errs, fmt.Sprintf("%s: %v", id, err))
		} else {
			updated++
		}
	}
	return updated, errs
}

func (m *Manager) queryGitHubHead(ctx context.Context, repo, ref string) (branch string, commitSHA string, err error) {
	client := m.marketHTTPClient()
	// If no ref specified, ask repo metadata for default_branch first.
	if ref == "" {
		repoURL := fmt.Sprintf("%s/repos/%s", m.githubAPIBase(), repo)
		req, rerr := http.NewRequestWithContext(ctx, http.MethodGet, repoURL, nil)
		if rerr == nil {
			req.Header.Set("User-Agent", "Koma-Plugin-Market/1.0")
			req.Header.Set("Accept", "application/vnd.github+json")
			if tok := strings.TrimSpace(os.Getenv("GITHUB_TOKEN")); tok != "" {
				req.Header.Set("Authorization", "Bearer "+tok)
			}
			if resp, derr := client.Do(req); derr == nil {
				if resp.StatusCode == http.StatusOK {
					var info struct {
						DefaultBranch string `json:"default_branch"`
					}
					if b, _ := io.ReadAll(io.LimitReader(resp.Body, 256<<10)); len(b) > 0 {
						_ = json.Unmarshal(b, &info)
					}
					branch = info.DefaultBranch
				}
				resp.Body.Close()
			}
		}
		if branch == "" {
			branch = "main"
		}
		ref = branch
	} else {
		branch = ref
	}

	commitURL := fmt.Sprintf("%s/repos/%s/commits/%s", m.githubAPIBase(), repo, url.PathEscape(ref))
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, commitURL, nil)
	if err != nil {
		return branch, "", err
	}
	req.Header.Set("User-Agent", "Koma-Plugin-Market/1.0")
	req.Header.Set("Accept", "application/vnd.github+json")
	if tok := strings.TrimSpace(os.Getenv("GITHUB_TOKEN")); tok != "" {
		req.Header.Set("Authorization", "Bearer "+tok)
	}
	resp, err := client.Do(req)
	if err != nil {
		return branch, "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusForbidden || resp.StatusCode == http.StatusTooManyRequests {
		return branch, "", errors.New("GitHub API 限流，暂无法查询最新提交")
	}
	if resp.StatusCode != http.StatusOK {
		return branch, "", fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, 256<<10))
	if err != nil {
		return branch, "", err
	}
	var c struct {
		SHA string `json:"sha"`
	}
	if err := json.Unmarshal(b, &c); err != nil {
		return branch, "", err
	}
	return branch, strings.TrimSpace(c.SHA), nil
}

func (m *Manager) downloadGitHubZip(ctx context.Context, repo, ref, dst string) error {
	direct := fmt.Sprintf("%s/%s/zip/%s", m.githubCodeloadBase(), repo, url.PathEscape(ref))
	var urls []string
	if m.ghCodeloadBase == "" && m.UseChinaMirror() {
		for _, pfx := range defaultChinaMirrorPrefixes {
			urls = append(urls, strings.TrimRight(pfx, "/")+"/"+direct)
		}
	}
	urls = append(urls, direct)

	var lastErr error
	for _, u := range urls {
		if err := m.downloadToFile(ctx, u, dst, maxPluginArchiveBytes); err == nil {
			return nil
		} else {
			lastErr = err
		}
	}
	return lastErr
}

func (m *Manager) downloadToFile(ctx context.Context, rawURL, dst string, maxBytes int64) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", "Koma-Plugin-Installer/1.0")
	resp, err := m.marketHTTPClient().Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	f, err := os.Create(dst)
	if err != nil {
		return err
	}
	n, err := io.Copy(f, io.LimitReader(resp.Body, maxBytes+1))
	cerr := f.Close()
	if err != nil {
		_ = os.Remove(dst)
		return err
	}
	if cerr != nil {
		_ = os.Remove(dst)
		return cerr
	}
	if n > maxBytes {
		_ = os.Remove(dst)
		return fmt.Errorf("插件包体积超过安全上限 (%d MiB)", maxBytes>>20)
	}
	return nil
}

// extractZipSafe extracts a zip archive into dstDir with Zip Slip protection,
// total size limit, and file count limit. If stripTopDir is true, the single
// top-level GitHub archive prefix directory is stripped.
func extractZipSafe(zipPath, dstDir string, stripTopDir bool) error {
	zr, err := zip.OpenReader(zipPath)
	if err != nil {
		return err
	}
	defer zr.Close()
	if len(zr.File) > maxPluginFileCount {
		return fmt.Errorf("压缩包包含过多文件 (%d > %d)", len(zr.File), maxPluginFileCount)
	}
	if err := os.MkdirAll(dstDir, 0o755); err != nil {
		return err
	}
	absDst, err := filepath.Abs(dstDir)
	if err != nil {
		return err
	}

	var totalWritten int64
	for _, f := range zr.File {
		rawName := strings.ReplaceAll(f.Name, "\\", "/")
		if strings.HasPrefix(rawName, "/") || strings.Contains(rawName, ":") {
			return fmt.Errorf("压缩包包含越界路径: %s", f.Name)
		}
		for _, seg := range strings.Split(rawName, "/") {
			if seg == ".." {
				return fmt.Errorf("压缩包包含越界路径: %s", f.Name)
			}
		}
		name := rawName
		if stripTopDir {
			if idx := strings.Index(name, "/"); idx >= 0 {
				name = name[idx+1:]
			} else {
				continue
			}
		}
		name = strings.TrimPrefix(path.Clean("/"+name), "/")
		if name == "" || name == "." {
			continue
		}
		// Skip symlinks for sandbox safety.
		if f.Mode()&os.ModeSymlink != 0 {
			continue
		}
		target := filepath.Join(absDst, filepath.FromSlash(name))
		rel, err := filepath.Rel(absDst, target)
		if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return fmt.Errorf("压缩包包含越界路径: %s", f.Name)
		}
		if f.FileInfo().IsDir() {
			if err := os.MkdirAll(target, 0o755); err != nil {
				return err
			}
			continue
		}
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return err
		}
		rc, err := f.Open()
		if err != nil {
			return err
		}
		out, err := os.OpenFile(target, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o644)
		if err != nil {
			rc.Close()
			return err
		}
		n, copyErr := io.Copy(out, io.LimitReader(rc, maxPluginFileBytes+1))
		closeErr := out.Close()
		rc.Close()
		if copyErr != nil {
			return copyErr
		}
		if closeErr != nil {
			return closeErr
		}
		if n > maxPluginFileBytes {
			return fmt.Errorf("插件内单文件超过 %d MiB 上限: %s", maxPluginFileBytes>>20, name)
		}
		totalWritten += n
		if totalWritten > maxPluginArchiveBytes {
			return fmt.Errorf("插件解压总大小超过 %d MiB 上限", maxPluginArchiveBytes>>20)
		}
	}
	return nil
}

// unwrapSingleRootDir detects a zip archive that wrapped its plugin inside a single subfolder.
func unwrapSingleRootDir(dir string) string {
	if _, err := os.Stat(filepath.Join(dir, "manifest.json")); err == nil {
		return dir
	}
	if _, err := os.Stat(filepath.Join(dir, "package.json")); err == nil {
		return dir
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return dir
	}
	var subdirs []string
	for _, ent := range entries {
		name := ent.Name()
		if strings.HasPrefix(name, ".") || name == "__MACOSX" {
			continue
		}
		if ent.IsDir() {
			subdirs = append(subdirs, filepath.Join(dir, name))
		} else {
			return dir
		}
	}
	if len(subdirs) == 1 {
		return subdirs[0]
	}
	return dir
}

func copyDirSafe(src, dst string) error {
	var fileCount int
	var totalBytes int64
	return filepath.WalkDir(src, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		name := d.Name()
		if d.IsDir() && (name == ".git" || name == "node_modules") {
			return filepath.SkipDir
		}
		if d.Type()&os.ModeSymlink != 0 {
			return nil
		}
		rel, err := filepath.Rel(src, p)
		if err != nil {
			return err
		}
		target := filepath.Join(dst, rel)
		if d.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		fileCount++
		if fileCount > maxPluginFileCount {
			return fmt.Errorf("插件目录文件数超过上限 (%d)", maxPluginFileCount)
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		totalBytes += info.Size()
		if totalBytes > maxPluginArchiveBytes {
			return fmt.Errorf("插件目录总大小超过上限 (%d MiB)", maxPluginArchiveBytes>>20)
		}
		return copyFileSafe(p, target, maxPluginFileBytes)
	})
}

func copyFileSafe(src, dst string, maxBytes int64) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	n, err := io.Copy(out, io.LimitReader(in, maxBytes+1))
	cerr := out.Close()
	if err != nil {
		_ = os.Remove(dst)
		return err
	}
	if cerr != nil {
		_ = os.Remove(dst)
		return cerr
	}
	if n > maxBytes {
		_ = os.Remove(dst)
		return fmt.Errorf("文件超出 %d MiB 安全上限", maxBytes>>20)
	}
	return nil
}

// commitDirAtomic swaps stagedDir into destDir atomically, restoring the old
// directory if moving the new one fails.
func commitDirAtomic(stagedDir, destDir string) error {
	backupDir := ""
	if _, err := os.Stat(destDir); err == nil {
		backupDir = destDir + fmt.Sprintf(".koma-bak-%d", time.Now().UnixNano())
		if err := os.Rename(destDir, backupDir); err != nil {
			return err
		}
	}
	if err := os.Rename(stagedDir, destDir); err != nil {
		if backupDir != "" {
			_ = os.Rename(backupDir, destDir)
		}
		return err
	}
	if backupDir != "" {
		_ = os.RemoveAll(backupDir)
	}
	return nil
}

func commitSingleFileAtomic(stagedFile, destFile string) error {
	data, err := os.ReadFile(stagedFile)
	if err != nil {
		return err
	}
	return writeFileAtomic(destFile, data, 0o644)
}

func isHTTPURL(s string) bool {
	u, err := url.Parse(strings.TrimSpace(s))
	return err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.Host != ""
}

func shortSHA(sha string) string {
	if len(sha) > 7 {
		return sha[:7]
	}
	return sha
}

// semverNewer reports whether candidate is strictly newer than current (e.g. "1.1.0" > "1.0.0").
func semverNewer(candidate, current string) bool {
	parse := func(v string) ([3]int, bool) {
		v = strings.TrimPrefix(strings.TrimSpace(v), "v")
		if idx := strings.IndexAny(v, "-+"); idx >= 0 {
			v = v[:idx]
		}
		parts := strings.Split(v, ".")
		if len(parts) == 0 || len(parts) > 3 {
			return [3]int{}, false
		}
		var out [3]int
		for i, p := range parts {
			n, err := strconv.Atoi(p)
			if err != nil || n < 0 {
				return [3]int{}, false
			}
			out[i] = n
		}
		return out, true
	}
	a, okA := parse(candidate)
	b, okB := parse(current)
	if !okA {
		return false
	}
	if !okB {
		return strings.TrimSpace(candidate) != "" && strings.TrimSpace(candidate) != strings.TrimSpace(current)
	}
	for i := 0; i < 3; i++ {
		if a[i] != b[i] {
			return a[i] > b[i]
		}
	}
	return false
}
