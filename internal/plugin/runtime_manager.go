package plugin

import (
	"archive/zip"
	"bufio"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	defaultReleaseBaseURL = "https://github.com/Kutius/koma/releases/download"
	defaultDownloadStall  = 60 * time.Second
	maxRuntimeZipBytes    = 64 << 20
	maxChecksumBytes      = 1 << 20
)

// JSHostState tracks versioned on-demand koma-js-host binaries per OS/arch,
// mirroring Magpie's current/previous/bad[] rollback state machine.
type JSHostState struct {
	Current  string    `json:"current,omitempty"`
	Previous string    `json:"previous,omitempty"`
	Bad      []string  `json:"bad,omitempty"`
	Checked  time.Time `json:"checked,omitempty"`
}

// RuntimeDownloadProgress reports live progress while fetching koma-js-host.
type RuntimeDownloadProgress struct {
	Stage      string
	Percent    float64
	Downloaded int64
	Total      int64
}

// JSHostStatus summarizes the current on-demand JS micro-host status for Settings UI.
type JSHostStatus struct {
	Installed       bool
	Managed         bool
	Version         string
	TargetVersion   string
	UpdateAvailable bool
	ExecutablePath  string
	Arch            string
	Downloading     bool
	Stage           string
	Percent         float64
	Error           string
}

// RuntimeManager manages dual-arch (amd64/arm64) versioned downloads, SHA-256
// verification, --self-test smoke checks, automatic rollback on bad versions,
// and graceful upgrades for koma-js-host.
type RuntimeManager struct {
	mu sync.Mutex

	searchDirs     []string // ordered runtime root dirs (portable first, AppData second)
	installRoot    string   // writable runtime root dir (e.g. AppData/Koma/runtimes)
	targetVersion  string   // Koma app version (e.g. "0.9.1")
	goos           string
	goarch         string
	releaseBaseURL    string
	mirrorPrefixes    []string
	preferMirrorFirst bool
	stallTimeout      time.Duration
	httpClient     *http.Client
	http1Client    *http.Client
	selfTestFn     func(ctx context.Context, exePath, wantVersion string) error

	// Singleflight download state
	downloading bool
	dlCancel    context.CancelFunc
	dlStage     string
	dlPercent   float64
	dlErr       string
}

// RuntimeManagerOptions configures a RuntimeManager.
type RuntimeManagerOptions struct {
	SearchDirs     []string
	InstallRoot    string
	TargetVersion  string
	ReleaseBaseURL string
	MirrorPrefixes []string
	StallTimeout   time.Duration
	HTTPClient     *http.Client
}

// NewRuntimeManager creates a versioned multi-arch runtime manager for koma-js-host.
func NewRuntimeManager(opts RuntimeManagerOptions) *RuntimeManager {
	dirs := cleanUniquePaths(opts.SearchDirs)
	installRoot := strings.TrimSpace(opts.InstallRoot)
	if installRoot == "" && len(dirs) > 0 {
		installRoot = dirs[len(dirs)-1]
	}
	baseURL := strings.TrimRight(strings.TrimSpace(opts.ReleaseBaseURL), "/")
	if baseURL == "" {
		baseURL = defaultReleaseBaseURL
	}
	stall := opts.StallTimeout
	if stall <= 0 {
		stall = defaultDownloadStall
	}
	cli := opts.HTTPClient
	if cli == nil {
		cli = &http.Client{}
	}
	// Dedicated HTTP/1.1 client for automatic fallback when proxies break HTTP/2 streams.
	h1Transport := &http.Transport{
		Proxy:             http.ProxyFromEnvironment,
		ForceAttemptHTTP2: false,
		TLSNextProto:      map[string]func(string, *tls.Conn) http.RoundTripper{},
	}
	if opts.HTTPClient != nil && opts.HTTPClient.Transport != nil {
		h1Transport = nil
	}
	h1Cli := cli
	if h1Transport != nil {
		h1Cli = &http.Client{Transport: h1Transport}
	}

	rm := &RuntimeManager{
		searchDirs:     dirs,
		installRoot:    installRoot,
		targetVersion:  normalizeSemver(opts.TargetVersion),
		goos:           runtime.GOOS,
		goarch:         runtime.GOARCH,
		releaseBaseURL: baseURL,
		mirrorPrefixes: append([]string(nil), opts.MirrorPrefixes...),
		stallTimeout:   stall,
		httpClient:     cli,
		http1Client:    h1Cli,
	}
	rm.selfTestFn = rm.defaultSelfTest
	return rm
}

// SetTargetVersion updates the desired Koma-aligned runtime version.
func (r *RuntimeManager) SetTargetVersion(v string) {
	r.mu.Lock()
	r.targetVersion = normalizeSemver(v)
	r.mu.Unlock()
}

// SetMirrorPrefixes configures optional download mirror prefixes (e.g. for China mirror mode).
// Checksums are still verified against the official release manifest; mirrors only accelerate
// fetching the verified zip archive, with automatic fallback to GitHub direct.
func (r *RuntimeManager) SetMirrorPrefixes(prefixes []string, preferMirrorFirst bool) {
	r.mu.Lock()
	r.mirrorPrefixes = append([]string(nil), prefixes...)
	r.preferMirrorFirst = preferMirrorFirst
	r.mu.Unlock()
}

// TargetAssetName returns the platform+arch zip archive name (e.g. koma-js-host-windows-amd64.zip).
func (r *RuntimeManager) TargetAssetName() string {
	return fmt.Sprintf("koma-js-host-%s-%s.zip", r.goos, r.goarch)
}

func (r *RuntimeManager) archDir(root string) string {
	return filepath.Join(root, "js-host", fmt.Sprintf("%s-%s", r.goos, r.goarch))
}

func (r *RuntimeManager) statePath(root string) string {
	return filepath.Join(r.archDir(root), "state.json")
}

func (r *RuntimeManager) versionExePath(root, ver string) string {
	return filepath.Join(r.archDir(root), ver, jsHostBinaryName())
}

func (r *RuntimeManager) readState(root string) JSHostState {
	var st JSHostState
	if raw, err := os.ReadFile(r.statePath(root)); err == nil {
		_ = json.Unmarshal(raw, &st)
	}
	return st
}

func (r *RuntimeManager) writeState(root string, st JSHostState) error {
	raw, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return err
	}
	return writeFileAtomic(r.statePath(root), raw, 0o644)
}

// ResolveExecutable locates the best usable koma-js-host executable without launching it:
// 1. KOMA_JS_HOST env override
// 2. Arch-scoped versioned state.json (current, falling back to previous if bad/missing)
// 3. Flat legacy <runtimeDir>/koma-js-host.exe (local dev build)
func (r *RuntimeManager) ResolveExecutable() (exePath, version string, managed bool) {
	if envPath := strings.TrimSpace(os.Getenv("KOMA_JS_HOST")); envPath != "" {
		if st, err := os.Stat(envPath); err == nil && !st.IsDir() {
			return envPath, "env", false
		}
	}
	r.mu.Lock()
	roots := append([]string(nil), r.searchDirs...)
	if r.installRoot != "" && !slices.Contains(roots, r.installRoot) {
		roots = append(roots, r.installRoot)
	}
	r.mu.Unlock()

	for _, root := range roots {
		st := r.readState(root)
		for _, ver := range []string{st.Current, st.Previous} {
			if ver == "" || slices.Contains(st.Bad, ver) {
				continue
			}
			cand := r.versionExePath(root, ver)
			if fi, err := os.Stat(cand); err == nil && !fi.IsDir() {
				return cand, ver, true
			}
		}
	}
	// Fallback to flat binary in runtime dirs (e.g., local `runtimes/koma-js-host.exe`).
	if flat := FindJSHost(roots...); flat != "" {
		return flat, "local", false
	}
	return "", "", false
}

// Status returns a complete snapshot of installed version, update availability, and download progress.
func (r *RuntimeManager) Status() JSHostStatus {
	exe, ver, managed := r.ResolveExecutable()
	r.mu.Lock()
	target := r.targetVersion
	arch := r.goos + "/" + r.goarch
	dl := r.downloading
	stage := r.dlStage
	pct := r.dlPercent
	dlErr := r.dlErr
	bad := r.readState(r.installRoot).Bad
	r.mu.Unlock()

	updateAvail := false
	if managed && target != "" && ver != "" && !slices.Contains(bad, target) {
		updateAvail = compareSemver(target, ver) > 0
	}
	return JSHostStatus{
		Installed:       exe != "",
		Managed:         managed,
		Version:         ver,
		TargetVersion:   target,
		UpdateAvailable: updateAvail,
		ExecutablePath:  exe,
		Arch:            arch,
		Downloading:     dl,
		Stage:           stage,
		Percent:         pct,
		Error:           dlErr,
	}
}

// CancelDownload cancels any in-flight runtime download.
func (r *RuntimeManager) CancelDownload() {
	r.mu.Lock()
	cancel := r.dlCancel
	r.mu.Unlock()
	if cancel != nil {
		cancel()
	}
}

// SetAsideAndFallback marks the currently broken version in state.Bad, removes its directory,
// and rolls back state.Current to state.Previous (Magpie setAside/fallBack pattern).
func (r *RuntimeManager) SetAsideAndFallback(badVer string) (fallbackExe string, fallbackVer string) {
	badVer = normalizeSemver(badVer)
	if badVer == "" {
		return "", ""
	}
	r.mu.Lock()
	root := r.installRoot
	if root == "" {
		r.mu.Unlock()
		return "", ""
	}
	st := r.readState(root)
	if !slices.Contains(st.Bad, badVer) {
		st.Bad = append(st.Bad, badVer)
	}
	if st.Current == badVer {
		st.Current, st.Previous = st.Previous, ""
	}
	_ = r.writeState(root, st)
	_ = os.RemoveAll(filepath.Join(r.archDir(root), badVer))
	r.mu.Unlock()

	exe, ver, _ := r.ResolveExecutable()
	return exe, ver
}

// InstallVersion downloads, verifies SHA-256, extracts atomically, runs --self-test,
// and promotes version to state.Current (retaining previous for instant rollback).
func (r *RuntimeManager) InstallVersion(
	ctx context.Context,
	version string,
	onProgress func(RuntimeDownloadProgress),
) (string, error) {
	ver := normalizeSemver(version)
	if ver == "" {
		r.mu.Lock()
		ver = r.targetVersion
		r.mu.Unlock()
	}
	if ver == "" {
		return "", errors.New("未指定微宿主版本号")
	}

	r.mu.Lock()
	if r.downloading {
		r.mu.Unlock()
		return "", errors.New("JS 微宿主正在下载中，请稍候")
	}
	root := r.installRoot
	if root == "" {
		r.mu.Unlock()
		return "", errors.New("未配置可写的运行时目录")
	}
	st := r.readState(root)
	if slices.Contains(st.Bad, ver) {
		r.mu.Unlock()
		return "", fmt.Errorf("版本 v%s 曾在该设备自检失败并已隔离，已跳过安装", ver)
	}
	dlCtx, cancel := context.WithCancel(ctx)
	r.downloading = true
	r.dlCancel = cancel
	r.dlStage = "获取校验清单…"
	r.dlPercent = 0
	r.dlErr = ""
	baseURL := r.releaseBaseURL
	mirrors := append([]string(nil), r.mirrorPrefixes...)
	preferMirror := r.preferMirrorFirst
	r.mu.Unlock()

	report := func(stage string, pct float64, dl, total int64) {
		r.mu.Lock()
		r.dlStage = stage
		r.dlPercent = pct
		r.mu.Unlock()
		if onProgress != nil {
			onProgress(RuntimeDownloadProgress{Stage: stage, Percent: pct, Downloaded: dl, Total: total})
		}
	}

	finish := func(err error) {
		cancel()
		r.mu.Lock()
		r.downloading = false
		r.dlCancel = nil
		if err != nil {
			r.dlErr = err.Error()
		} else {
			r.dlErr = ""
			r.dlPercent = 1
			r.dlStage = "已就绪"
		}
		r.mu.Unlock()
	}

	assetName := r.TargetAssetName()
	releaseDir := fmt.Sprintf("%s/v%s", baseURL, ver)

	// 1. Always fetch official SHA-256 checksums directly (never trust mirrors for checksums).
	report("获取校验清单…", 0.04, 0, 0)
	wantHash, err := r.fetchOfficialChecksum(dlCtx, releaseDir+"/koma-js-host-SHA256SUMS", assetName)
	if err != nil {
		finish(err)
		return "", err
	}

	// 2. Stream zip to a temp file in the SAME directory (zero memory spike, same-volume rename).
	verDir := filepath.Join(r.archDir(root), ver)
	if err := os.MkdirAll(verDir, 0o755); err != nil {
		finish(err)
		return "", err
	}
	zf, err := os.CreateTemp(verDir, ".js-host-*.zip")
	if err != nil {
		finish(err)
		return "", err
	}
	zipPath := zf.Name()
	defer func() {
		_ = zf.Close()
		_ = os.Remove(zipPath)
	}()

	directURL := releaseDir + "/" + assetName
	var mirrorURLs []string
	for _, pfx := range mirrors {
		pfx = strings.TrimRight(strings.TrimSpace(pfx), "/")
		if pfx != "" {
			mirrorURLs = append(mirrorURLs, pfx+"/"+directURL)
		}
	}
	var candidateURLs []string
	if preferMirror && len(mirrorURLs) > 0 {
		candidateURLs = append(candidateURLs, mirrorURLs...)
		candidateURLs = append(candidateURLs, directURL)
	} else {
		candidateURLs = append(candidateURLs, directURL)
		candidateURLs = append(candidateURLs, mirrorURLs...)
	}

	report("正在下载 JS 微宿主…", 0.08, 0, 0)
	var zipSize int64
	var dlErr error
	for _, u := range candidateURLs {
		zipSize, dlErr = r.downloadToFileWithFallback(dlCtx, u, zf, func(done, total int64) {
			pct := 0.10
			if total > 0 {
				pct = 0.08 + 0.72*(float64(done)/float64(total))
			}
			report("正在下载 JS 微宿主…", pct, done, total)
		})
		if dlErr == nil {
			break
		}
		if dlCtx.Err() != nil {
			break
		}
	}
	if dlErr != nil {
		finish(dlErr)
		return "", dlErr
	}

	// 3. Verify SHA-256 directly from file via SectionReader (never loads zip into RAM).
	report("校验 SHA-256…", 0.84, zipSize, zipSize)
	h := sha256.New()
	if _, err := io.Copy(h, io.NewSectionReader(zf, 0, zipSize)); err != nil {
		finish(err)
		return "", err
	}
	gotHash := hex.EncodeToString(h.Sum(nil))
	if !strings.EqualFold(gotHash, wantHash) {
		err := fmt.Errorf("微宿主校验失败（期望 %s，实际 %s）", wantHash[:12], gotHash[:12])
		finish(err)
		return "", err
	}

	// 4. Extract binary to .part and atomically rename into place.
	report("正在解压安装…", 0.90, zipSize, zipSize)
	exePath := r.versionExePath(root, ver)
	if err := extractBinaryFromZip(zf, zipSize, jsHostBinaryName(), exePath); err != nil {
		finish(err)
		return "", err
	}

	// 5. Run --self-test smoke verification BEFORE promoting to state.Current.
	report("正在自检运行环境…", 0.95, zipSize, zipSize)
	if err := r.selfTestFn(dlCtx, exePath, ver); err != nil {
		if dlCtx.Err() == nil {
			// Quarantine broken version so we never retry a binary incompatible with this machine.
			r.mu.Lock()
			st := r.readState(root)
			if !slices.Contains(st.Bad, ver) {
				st.Bad = append(st.Bad, ver)
			}
			_ = r.writeState(root, st)
			r.mu.Unlock()
			_ = os.RemoveAll(verDir)
		}
		err = fmt.Errorf("微宿主自检失败（已自动回滚）: %w", err)
		finish(err)
		return "", err
	}

	// 6. Promote to Current, retain Previous for rollback, and prune older versions.
	r.mu.Lock()
	curState := r.readState(root)
	if curState.Current != "" && curState.Current != ver {
		curState.Previous = curState.Current
	}
	curState.Current = ver
	curState.Checked = time.Now().UTC().Truncate(time.Second)
	saveErr := r.writeState(root, curState)
	if saveErr == nil {
		r.pruneOldVersionsLocked(root, curState)
	}
	r.mu.Unlock()
	if saveErr != nil {
		finish(saveErr)
		return "", saveErr
	}

	finish(nil)
	report("已就绪", 1.0, zipSize, zipSize)
	return exePath, nil
}

func (r *RuntimeManager) pruneOldVersionsLocked(root string, st JSHostState) {
	entries, err := os.ReadDir(r.archDir(root))
	if err != nil {
		return
	}
	for _, ent := range entries {
		if !ent.IsDir() {
			continue
		}
		name := ent.Name()
		if name == st.Current || name == st.Previous {
			continue
		}
		_ = os.RemoveAll(filepath.Join(r.archDir(root), name))
	}
}

func (r *RuntimeManager) defaultSelfTest(ctx context.Context, exePath, wantVersion string) error {
	tctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(tctx, exePath, "--self-test")
	prepareHiddenCommand(cmd)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("%w (%s)", err, strings.TrimSpace(string(out)))
	}
	txt := strings.TrimSpace(string(out))
	if !strings.HasPrefix(txt, "ok:") {
		return fmt.Errorf("异常自检输出: %q", txt)
	}
	reported := normalizeSemver(strings.TrimPrefix(txt, "ok:"))
	if wantVersion != "" && reported != "" && reported != "dev" && reported != wantVersion {
		return fmt.Errorf("版本不匹配（期望 %s，实际 %s）", wantVersion, reported)
	}
	return nil
}

func (r *RuntimeManager) fetchOfficialChecksum(ctx context.Context, url, assetName string) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return "", err
	}
	resp, err := r.httpClient.Do(req)
	if err != nil {
		return "", fmt.Errorf("拉取官方校验清单失败: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("拉取校验清单失败: HTTP %d", resp.StatusCode)
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxChecksumBytes))
	if err != nil {
		return "", err
	}
	sc := bufio.NewScanner(strings.NewReader(string(raw)))
	for sc.Scan() {
		fields := strings.Fields(sc.Text())
		if len(fields) >= 2 && strings.TrimPrefix(fields[1], "*") == assetName {
			return strings.ToLower(fields[0]), nil
		}
	}
	return "", fmt.Errorf("校验清单中未找到 %s", assetName)
}

func (r *RuntimeManager) downloadToFileWithFallback(
	ctx context.Context,
	url string,
	f *os.File,
	onBytes func(done, total int64),
) (int64, error) {
	n, err := r.downloadOnce(ctx, r.httpClient, url, f, onBytes)
	if err == nil || ctx.Err() != nil {
		return n, err
	}
	// Retry once over HTTP/1.1 in case a proxy truncated the HTTP/2 stream mid-download.
	if r.http1Client != nil && r.http1Client != r.httpClient {
		return r.downloadOnce(ctx, r.http1Client, url, f, onBytes)
	}
	return n, err
}

func (r *RuntimeManager) downloadOnce(
	ctx context.Context,
	client *http.Client,
	url string,
	f *os.File,
	onBytes func(done, total int64),
) (int64, error) {
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return 0, err
	}
	if err := f.Truncate(0); err != nil {
		return 0, err
	}

	reqCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	// Stall watchdog: no hard total timeout, cancels only when no bytes flow for stallTimeout.
	var stalled bool
	var stallMu sync.Mutex
	timer := time.AfterFunc(r.stallTimeout, func() {
		stallMu.Lock()
		stalled = true
		stallMu.Unlock()
		cancel()
	})
	defer timer.Stop()

	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, url, nil)
	if err != nil {
		return 0, err
	}
	resp, err := client.Do(req)
	if err != nil {
		stallMu.Lock()
		wasStall := stalled
		stallMu.Unlock()
		if wasStall {
			return 0, fmt.Errorf("下载卡顿超时 (%v 无数据流动)", r.stallTimeout)
		}
		return 0, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return 0, fmt.Errorf("下载失败: HTTP %d", resp.StatusCode)
	}

	total := resp.ContentLength
	var written int64
	buf := make([]byte, 32<<10)
	limited := io.LimitReader(resp.Body, maxRuntimeZipBytes+1)
	for {
		nr, rErr := limited.Read(buf)
		if nr > 0 {
			timer.Reset(r.stallTimeout)
			nw, wErr := f.Write(buf[:nr])
			written += int64(nw)
			if wErr != nil {
				return written, wErr
			}
			if written > maxRuntimeZipBytes {
				return written, fmt.Errorf("微宿主压缩包超过体积上限 (%d MiB)", maxRuntimeZipBytes>>20)
			}
			if onBytes != nil {
				onBytes(written, total)
			}
		}
		if rErr != nil {
			if errors.Is(rErr, io.EOF) {
				return written, nil
			}
			stallMu.Lock()
			wasStall := stalled
			stallMu.Unlock()
			if wasStall {
				return written, fmt.Errorf("下载卡顿超时 (%v 无数据流动)", r.stallTimeout)
			}
			return written, rErr
		}
	}
}

func extractBinaryFromZip(zf *os.File, zipSize int64, wantBase, destExe string) error {
	zr, err := zip.NewReader(zf, zipSize)
	if err != nil {
		return fmt.Errorf("解压微宿主压缩包失败: %w", err)
	}
	for _, f := range zr.File {
		if f.FileInfo().IsDir() || !strings.EqualFold(filepath.Base(f.Name), wantBase) {
			continue
		}
		rc, err := f.Open()
		if err != nil {
			return err
		}
		tmp := destExe + ".part"
		out, err := os.OpenFile(tmp, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o755)
		if err != nil {
			_ = rc.Close()
			return err
		}
		_, copyErr := io.Copy(out, io.LimitReader(rc, maxRuntimeZipBytes))
		_ = rc.Close()
		closeErr := out.Close()
		if copyErr != nil {
			_ = os.Remove(tmp)
			return copyErr
		}
		if closeErr != nil {
			_ = os.Remove(tmp)
			return closeErr
		}
		if err := os.Rename(tmp, destExe); err != nil {
			_ = os.Remove(destExe)
			if err2 := os.Rename(tmp, destExe); err2 != nil {
				_ = os.Remove(tmp)
				return err2
			}
		}
		return nil
	}
	return fmt.Errorf("压缩包中未找到 %s", wantBase)
}

func normalizeSemver(v string) string {
	return strings.TrimPrefix(strings.TrimSpace(v), "v")
}

// compareSemver compares two dotted numeric semantic versions (a > b => 1, a < b => -1, equal => 0).
func compareSemver(a, b string) int {
	pa := strings.Split(normalizeSemver(a), ".")
	pb := strings.Split(normalizeSemver(b), ".")
	n := max(len(pa), len(pb))
	for i := 0; i < n; i++ {
		var va, vb int
		if i < len(pa) {
			va, _ = strconv.Atoi(strings.SplitN(pa[i], "-", 2)[0])
		}
		if i < len(pb) {
			vb, _ = strconv.Atoi(strings.SplitN(pb[i], "-", 2)[0])
		}
		if va > vb {
			return 1
		}
		if va < vb {
			return -1
		}
	}
	return 0
}
