package app

import (
	"context"
	"errors"
	"fmt"
	"image"
	"image/color"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/egoist/mygo"

	"koma/internal/canvas"
	"koma/internal/plugin"
)

// initPlugins initializes Koma's hot-pluggable plugin manager (zero-launch discovery).
func (a *App) initPlugins() {
	a.mu.Lock()
	if a.plugins != nil {
		a.mu.Unlock()
		return
	}
	settingsFile := a.settingsPath
	a.mu.Unlock()

	stateDir := ""
	if settingsFile != "" {
		stateDir = filepath.Dir(settingsFile)
	}
	if stateDir == "" {
		if cfg, err := os.UserConfigDir(); err == nil && cfg != "" {
			stateDir = filepath.Join(cfg, "Koma")
		}
	}

	var pluginDirs, runtimeDirs []string
	if exe, err := os.Executable(); err == nil && exe != "" {
		exeDir := filepath.Dir(exe)
		pluginDirs = append(pluginDirs, filepath.Join(exeDir, "plugins"))
		runtimeDirs = append(runtimeDirs, filepath.Join(exeDir, "runtimes"))
	}
	if stateDir != "" {
		pluginDirs = append(pluginDirs, filepath.Join(stateDir, "plugins"))
		runtimeDirs = append(runtimeDirs, filepath.Join(stateDir, "runtimes"))
	}

	mgr := plugin.NewManager(plugin.Options{
		PluginDirs:    pluginDirs,
		RuntimeDirs:   runtimeDirs,
		TargetVersion: a.AppVersion(),
		StateDir:      stateDir,
	})
	a.mu.Lock()
	if a.plugins == nil {
		a.plugins = mgr
		mgr = nil
	}
	a.mu.Unlock()
	if mgr != nil {
		mgr.Shutdown()
	}
}

// PluginsManager returns the active plugin manager, initializing lazily when needed.
func (a *App) PluginsManager() *plugin.Manager {
	if a == nil {
		return nil
	}
	a.mu.Lock()
	mgr := a.plugins
	a.mu.Unlock()
	if mgr != nil {
		return mgr
	}
	a.initPlugins()
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.plugins
}

// SetPluginManagerForTest injects an isolated plugin Manager for headless tests.
func (a *App) SetPluginManagerForTest(mgr *plugin.Manager) {
	a.mu.Lock()
	old := a.plugins
	a.plugins = mgr
	a.mu.Unlock()
	if old != nil && old != mgr {
		old.Shutdown()
	}
}

// ShutdownPlugins terminates any warm JS micro-host, directory watcher, or daemon sidecar cleanly.
func (a *App) ShutdownPlugins() {
	if a == nil {
		return
	}
	a.mu.Lock()
	mgr := a.plugins
	stopWatch := a.pluginWatchStop
	a.pluginWatchStop = nil
	a.mu.Unlock()
	if stopWatch != nil {
		stopWatch()
	}
	if mgr != nil {
		if rm := mgr.Runtime(); rm != nil {
			rm.CancelDownload()
		}
		mgr.Shutdown()
	}
}

// EnsurePluginDirWatcher starts a cheap, debounced OS watcher on the primary writable
// plugins directory (once the desktop window is running) so dropping a .koma.ts file or
// editing manifest.json externally hot-reloads Koma automatically without clicking Reload.
func (a *App) EnsurePluginDirWatcher() {
	if a == nil {
		return
	}
	a.mu.Lock()
	if a.pluginWatchStop != nil || a.editorWin == nil {
		a.mu.Unlock()
		return
	}
	mgr := a.plugins
	a.mu.Unlock()
	if mgr == nil {
		return
	}
	dir := mgr.PrimaryPluginDir()
	if dir == "" {
		return
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	a.mu.Lock()
	if a.pluginWatchStop != nil {
		a.mu.Unlock()
		cancel()
		return
	}
	a.pluginWatchStop = cancel
	a.mu.Unlock()

	go func() {
		w, err := mygo.WatchFiles(ctx, dir, mygo.FileWatchOptions{
			Recursive: true,
			HintsOnly: true,
			Debounce:  250 * time.Millisecond,
			MaxDelay:  750 * time.Millisecond,
			Ignore: func(rel string, isDir bool) bool {
				base := filepath.Base(rel)
				return strings.HasPrefix(base, ".") ||
					strings.Contains(base, ".koma-bak-") ||
					base == "node_modules"
			},
		})
		if err != nil {
			return
		}
		defer w.Close()
		for {
			events, err := w.Next(ctx)
			if err != nil {
				return
			}
			if len(events) == 0 {
				continue
			}
			mgr.Reload()
			a.runOnEditorUI(func() {
				if a.editor != nil {
					a.editor.pluginFieldDrafts = nil
				}
			})
		}
	}()
}

// JSHostStatus returns live installation, version, update, and download progress info.
func (a *App) JSHostStatus() plugin.JSHostStatus {
	mgr := a.PluginsManager()
	if mgr == nil {
		return plugin.JSHostStatus{}
	}
	return mgr.JSHostStatus()
}

// runOnEditorUI executes fn on the main window's UI thread when a live window is open,
// or directly in headless test environments, eliminating cross-goroutine state races.
func (a *App) runOnEditorUI(fn func()) {
	if a == nil || fn == nil {
		return
	}
	a.mu.Lock()
	edWin := a.editorWin
	a.mu.Unlock()
	if edWin != nil {
		edWin.Update(fn)
		return
	}
	fn()
}

// invalidateEditorWin triggers a non-blocking UI refresh on the main window if open.
func (a *App) invalidateEditorWin() {
	a.runOnEditorUI(func() {})
}

// StartJSHostInstallOrUpdate triggers an asynchronous, SHA-256 verified download and
// --self-test upgrade of koma-js-host for the current OS/architecture.
func (a *App) StartJSHostInstallOrUpdate(version string) {
	mgr := a.PluginsManager()
	if mgr == nil {
		return
	}
	go func() {
		_, err := mgr.InstallOrUpdateJSHost(context.Background(), version, func(_ plugin.RuntimeDownloadProgress) {
			a.invalidateEditorWin()
		})
		a.invalidateEditorWin()
		if err != nil {
			a.NotifyToast("JS 微宿主安装失败：" + err.Error())
			return
		}
		st := mgr.JSHostStatus()
		if st.Version != "" {
			a.NotifyToast("JS 微宿主 v" + st.Version + " 已就绪")
		} else {
			a.NotifyToast("JS 微宿主已就绪")
		}
	}()
}

// CancelJSHostDownload cancels an active JS micro-host download.
func (a *App) CancelJSHostDownload() {
	mgr := a.PluginsManager()
	if mgr == nil || mgr.Runtime() == nil {
		return
	}
	mgr.Runtime().CancelDownload()
}

// CaptureModePlugins returns enabled capture.mode plugins exposed in the system tray.
func (a *App) CaptureModePlugins() []plugin.InstalledPlugin {
	if a == nil {
		return nil
	}
	a.mu.Lock()
	mgr := a.plugins
	a.mu.Unlock()
	if mgr == nil {
		return nil
	}
	return mgr.PluginsForSlot(plugin.SlotCaptureMode)
}

type activePluginRun struct {
	seq       uint64
	pluginID  string
	name      string
	startedAt time.Time
	cancel    context.CancelFunc
}

// ActivePluginRun reports the currently executing plugin invocation, if any.
func (a *App) ActivePluginRun() (pluginID, name string, startedAt time.Time, active bool) {
	if a == nil {
		return "", "", time.Time{}, false
	}
	a.mu.Lock()
	run := a.activePlugin
	a.mu.Unlock()
	if run == nil {
		return "", "", time.Time{}, false
	}
	return run.pluginID, run.name, run.startedAt, true
}

// beginPluginRun registers a live cancellable plugin invocation so Studio, the Plugins
// workspace, and the floating global HUD all display live elapsed waiting feedback.
// When showHUD is true, the AlwaysOnTop global loading HUD is shown even if Studio is
// open behind other desktop windows (e.g. when triggered from the capture overlay or tray).
func (a *App) beginPluginRun(pluginID, name string, timeout time.Duration, showHUD bool) (context.Context, uint64) {
	if timeout <= 0 {
		timeout = 45 * time.Second
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	now := time.Now()

	a.mu.Lock()
	if prev := a.activePlugin; prev != nil && prev.cancel != nil {
		prev.cancel()
	}
	a.pluginRunSeq++
	seq := a.pluginRunSeq
	a.activePlugin = &activePluginRun{
		seq:       seq,
		pluginID:  pluginID,
		name:      name,
		startedAt: now,
		cancel:    cancel,
	}
	edWin := a.editorWin
	hidden := a.editorHidden
	hud := a.toastHUD
	a.mu.Unlock()

	if showHUD && hud != nil {
		hud.ShowLoading("正在等待「"+name+"」响应", now)
	} else if edWin != nil && !hidden {
		a.invalidateEditorWin()
	} else if hud != nil {
		hud.ShowLoading("正在等待「"+name+"」响应", now)
	}
	return ctx, seq
}

// endPluginRun clears the active plugin run tracker once finished.
func (a *App) endPluginRun(seq uint64) {
	if a == nil {
		return
	}
	a.mu.Lock()
	var cancel context.CancelFunc
	cleared := false
	if a.activePlugin != nil && a.activePlugin.seq == seq {
		cancel = a.activePlugin.cancel
		a.activePlugin = nil
		cleared = true
	}
	hud := a.toastHUD
	a.mu.Unlock()

	if cancel != nil {
		cancel()
	}
	if cleared {
		if hud != nil {
			hud.HideLoading()
		}
		a.invalidateEditorWin()
	}
}

// CancelActivePluginRun aborts the currently running plugin invocation immediately.
func (a *App) CancelActivePluginRun() {
	if a == nil {
		return
	}
	a.mu.Lock()
	run := a.activePlugin
	a.activePlugin = nil
	hud := a.toastHUD
	a.mu.Unlock()
	if run == nil {
		return
	}
	if run.cancel != nil {
		run.cancel()
	}
	if hud != nil {
		hud.HideLoading()
	}
	a.invalidateEditorWin()
	a.NotifyToast("已取消「" + run.name + "」")
}

// RunCaptureModePlugin runs an enabled capture.mode plugin asynchronously from the tray.
func (a *App) RunCaptureModePlugin(pl plugin.InstalledPlugin) {
	if a == nil {
		return
	}
	timeout := time.Duration(pl.Manifest.EffectiveTimeoutMS())*time.Millisecond + 5*time.Second
	ctx, seq := a.beginPluginRun(pl.Manifest.ID, pl.Manifest.Name, timeout, true)
	go func() {
		res, err := a.InvokePlugin(ctx, pl.Manifest.ID, plugin.SlotCaptureMode, nil, "", "")
		a.endPluginRun(seq)
		if err != nil {
			if errors.Is(err, context.Canceled) {
				return
			}
			a.NotifyToast("插件「" + pl.Manifest.Name + "」失败：" + err.Error())
			return
		}
		if res.ReplaceImagePath != "" {
			if raw, readErr := os.ReadFile(res.ReplaceImagePath); readErr == nil && len(raw) > 0 {
				if img := decodeImageRGBA(raw); img != nil {
					a.AddHistoryEntryWithPNG(img, raw, pl.Manifest.Name)
					a.OpenImageInEditorWithAnnotations(img, nil, pl.Manifest.Name)
				}
			}
		}
		a.ApplyPluginResult(res)
	}()
}

// HasOverlayPlugins reports whether any overlay, export, or image processor plugin is enabled.
func (a *App) HasOverlayPlugins() bool {
	if a == nil {
		return false
	}
	a.mu.Lock()
	mgr := a.plugins
	a.mu.Unlock()
	if mgr == nil {
		return false
	}
	return mgr.HasOverlayPlugins()
}

// OverlayPlugins returns enabled plugins applicable to the capture overlay plugin pill.
func (a *App) OverlayPlugins() []plugin.InstalledPlugin {
	mgr := a.PluginsManager()
	if mgr == nil {
		return nil
	}
	seen := map[string]bool{}
	var out []plugin.InstalledPlugin
	for _, slot := range []plugin.Slot{plugin.SlotOverlayAction, plugin.SlotExportTarget, plugin.SlotImageProcessor} {
		for _, p := range mgr.PluginsForSlot(slot) {
			if seen[p.Manifest.ID] {
				continue
			}
			seen[p.Manifest.ID] = true
			out = append(out, p)
		}
	}
	return out
}

// LiveOCRPlugins returns enabled plugins attached to the in-place Live Text OCR bar.
func (a *App) LiveOCRPlugins() []plugin.InstalledPlugin {
	if a == nil {
		return nil
	}
	a.mu.Lock()
	mgr := a.plugins
	a.mu.Unlock()
	if mgr == nil {
		return nil
	}
	return mgr.PluginsForSlot(plugin.SlotLiveOCRAction)
}

// OpenPluginDir opens the primary writable plugin directory in Windows Explorer.
func (a *App) OpenPluginDir() error {
	mgr := a.PluginsManager()
	if mgr == nil {
		return fmt.Errorf("插件管理器尚未初始化")
	}
	dir := mgr.PrimaryPluginDir()
	if dir == "" {
		return fmt.Errorf("无法定位插件目录")
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	return mygo.Shell.OpenExternal(dir)
}

// RefreshPluginMarket refreshes both the official registry and community GitHub
// discovery listings in the background, invalidating the main window as data arrives.
func (a *App) RefreshPluginMarket(force bool) {
	mgr := a.PluginsManager()
	if mgr == nil {
		return
	}
	mgr.RefreshMarketAsync(force, a.invalidateEditorWin)
}

// InstallPluginAsync installs or updates a plugin from a registry ID, GitHub spec/URL,
// direct URL, or local path, automatically starting koma-js-host download if needed.
// onDone always runs safely on the UI thread via runOnEditorUI.
func (a *App) InstallPluginAsync(spec string, onDone func(plugin.InstallResult, error)) {
	mgr := a.PluginsManager()
	if mgr == nil {
		if onDone != nil {
			a.runOnEditorUI(func() { onDone(plugin.InstallResult{}, fmt.Errorf("插件管理器尚未初始化")) })
		}
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
		defer cancel()
		res, err := mgr.Install(ctx, spec)
		if err == nil && res.NeedsJSHost && !mgr.JSHostStatus().Downloading {
			a.StartJSHostInstallOrUpdate(a.AppVersion())
		}
		a.runOnEditorUI(func() {
			if onDone != nil {
				onDone(res, err)
			}
		})
	}()
}

// CheckPluginUpdatesAsync checks all remotely-installed plugins for newer versions/commits.
func (a *App) CheckPluginUpdatesAsync(onDone func(available int)) {
	mgr := a.PluginsManager()
	if mgr == nil {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		mgr.CheckUpdates(ctx)
		avail := mgr.UpdateCount()
		a.runOnEditorUI(func() {
			if onDone != nil {
				onDone(avail)
			}
		})
	}()
}

// UpdatePluginAsync updates one installed plugin from its recorded remote origin.
func (a *App) UpdatePluginAsync(id string, onDone func(plugin.InstallResult, error)) {
	mgr := a.PluginsManager()
	if mgr == nil {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
		defer cancel()
		res, err := mgr.UpdatePlugin(ctx, id)
		a.runOnEditorUI(func() {
			if onDone != nil {
				onDone(res, err)
			}
		})
	}()
}

// UpdateAllPluginsAsync updates all plugins currently marked as having an update available.
func (a *App) UpdateAllPluginsAsync(onDone func(updated int, errs []string)) {
	mgr := a.PluginsManager()
	if mgr == nil {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
		defer cancel()
		updated, errs := mgr.UpdateAll(ctx)
		a.runOnEditorUI(func() {
			if onDone != nil {
				onDone(updated, errs)
			}
		})
	}()
}

// PickLocalPluginFolderAsync opens a native OS folder picker on a background goroutine.
func (a *App) PickLocalPluginFolderAsync(onPicked func(dir string)) {
	a.mu.Lock()
	parent := a.editorWin
	a.mu.Unlock()
	go func() {
		paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{
			Parent:      parent,
			Title:       "选择本地 Koma 插件文件夹",
			ButtonLabel: "选择此目录",
			Directory:   true,
		})
		if err != nil || len(paths) == 0 || strings.TrimSpace(paths[0]) == "" {
			return
		}
		picked := paths[0]
		a.runOnEditorUI(func() {
			if onPicked != nil {
				onPicked(picked)
			}
		})
	}()
}

// PickLocalPluginFileAsync opens a native OS file picker for .zip / .koma.ts / .koma.js plugins.
func (a *App) PickLocalPluginFileAsync(onPicked func(path string)) {
	a.mu.Lock()
	parent := a.editorWin
	a.mu.Unlock()
	go func() {
		paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{
			Parent:      parent,
			Title:       "选择 Koma 插件压缩包或单文件",
			ButtonLabel: "安装此插件",
			Filters: []mygo.FileFilter{
				{Name: "Koma 插件 (*.zip, *.ts, *.js)", Extensions: []string{"zip", "ts", "js"}},
			},
		})
		if err != nil || len(paths) == 0 || strings.TrimSpace(paths[0]) == "" {
			return
		}
		picked := paths[0]
		a.runOnEditorUI(func() {
			if onPicked != nil {
				onPicked(picked)
			}
		})
	}()
}

// OpenExternalURL opens a safe http/https URL in the user's default browser.
func (a *App) OpenExternalURL(rawURL string) {
	u := strings.TrimSpace(rawURL)
	if strings.HasPrefix(u, "https://") || strings.HasPrefix(u, "http://") {
		_ = mygo.Shell.OpenExternal(u)
	}
}

// TestRunPluginAsync invokes an enabled plugin with synthetic test text and a lightweight
// test capture image so users can immediately verify API keys, endpoints, and behavior.
func (a *App) TestRunPluginAsync(p plugin.InstalledPlugin, onDone func(summary string, err error)) {
	if !p.Enabled {
		if onDone != nil {
			onDone("", fmt.Errorf("请先启用「%s」后再进行测试运行", p.Manifest.Name))
		}
		return
	}
	if len(p.Manifest.Slots) == 0 {
		if onDone != nil {
			onDone("", fmt.Errorf("插件未声明有效扩展槽位"))
		}
		return
	}
	slot := p.Manifest.Slots[0]
	timeout := time.Duration(p.Manifest.EffectiveTimeoutMS())*time.Millisecond + 5*time.Second
	ctx, seq := a.beginPluginRun(p.Manifest.ID, p.Manifest.Name, timeout, false)
	go func() {
		start := time.Now()

		var sampleImg *image.RGBA
		if slot != plugin.SlotLiveOCRAction {
			sampleImg = buildPluginTestSampleImage()
		}
		sampleText := "Koma是一款2026年发布的Windows截图工具\n支持OCR实况文字识别与智能打码。https://github.com/Kutius/koma"
		res, err := a.InvokePlugin(ctx, p.Manifest.ID, slot, sampleImg, sampleText, sampleText)
		elapsed := time.Since(start).Milliseconds()
		a.endPluginRun(seq)
		if err != nil {
			a.runOnEditorUI(func() {
				if onDone != nil {
					if errors.Is(err, context.Canceled) {
						onDone("已取消测试运行", nil)
					} else {
						onDone("", err)
					}
				}
			})
			return
		}
		a.ApplyPluginResult(res)
		detail := strings.TrimSpace(res.Toast)
		if detail == "" && strings.TrimSpace(res.CardTitle) != "" {
			detail = res.CardTitle
		}
		if detail == "" && strings.TrimSpace(res.CopyText) != "" {
			detail = "已输出文本并写入剪贴板"
		}
		if detail == "" {
			detail = "执行成功（无输出内容）"
		}
		summary := fmt.Sprintf("测试通过 (%d ms) · %s", elapsed, detail)
		a.runOnEditorUI(func() {
			if onDone != nil {
				onDone(summary, nil)
			}
		})
	}()
}

func buildPluginTestSampleImage() *image.RGBA {
	const w, h = 240, 120
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.SetRGBA(x, y, color.RGBA{
				R: uint8(34 + x*40/w),
				G: uint8(72 + y*60/h),
				B: uint8(168 + x*40/w),
				A: 255,
			})
		}
	}
	return img
}

// InvokePlugin runs an enabled plugin asynchronously or synchronously with an optional
// capture image (written to a transient PNG file removed automatically on return).
func (a *App) InvokePlugin(
	ctx context.Context,
	pluginID string,
	slot plugin.Slot,
	img *image.RGBA,
	ocrText string,
	selectedText string,
) (plugin.InvokeResult, error) {
	mgr := a.PluginsManager()
	if mgr == nil {
		return plugin.InvokeResult{}, fmt.Errorf("插件管理器未就绪")
	}

	var imgPayload *plugin.ImagePayload
	var tmpPath string
	if img != nil && !img.Bounds().Empty() {
		pngBytes, err := canvas.EncodePNG(img)
		if err != nil {
			return plugin.InvokeResult{}, fmt.Errorf("编码插件输入图像失败: %w", err)
		}
		f, err := os.CreateTemp("", "koma-plugin-*.png")
		if err != nil {
			return plugin.InvokeResult{}, fmt.Errorf("创建临时截图文件失败: %w", err)
		}
		tmpPath = f.Name()
		_, wErr := f.Write(pngBytes)
		_ = f.Close()
		if wErr != nil {
			_ = os.Remove(tmpPath)
			return plugin.InvokeResult{}, wErr
		}
		defer os.Remove(tmpPath)
		imgPayload = &plugin.ImagePayload{
			PNGPath: tmpPath,
			Width:   img.Bounds().Dx(),
			Height:  img.Bounds().Dy(),
		}
	}

	return mgr.Invoke(ctx, pluginID, plugin.InvokeParams{
		Slot:         slot,
		Text:         ocrText,
		SelectedText: selectedText,
		Image:        imgPayload,
	})
}

// ApplyPluginResult executes Koma's Host-Owned UI actions returned by a plugin.
func (a *App) ApplyPluginResult(res plugin.InvokeResult) {
	if a == nil {
		return
	}
	if strings.TrimSpace(res.CopyText) != "" {
		a.writeClipboardText(res.CopyText)
	}
	if strings.TrimSpace(res.CopyImagePath) != "" {
		if raw, err := os.ReadFile(res.CopyImagePath); err == nil && len(raw) > 0 {
			a.writeClipboardImage(raw)
		}
	}
	if safeURL := res.SanitizedOpenURL(); safeURL != "" {
		_ = mygo.Shell.OpenExternal(safeURL)
	}
	if strings.TrimSpace(res.CardText) != "" {
		a.OpenPluginResultCard(res.CardTitle, res.CardText, "")
	} else {
		a.ClosePluginLoadingCardIfIdle()
	}
	if strings.TrimSpace(res.Toast) != "" {
		a.NotifyToast(res.Toast)
	}
}

// RunRedactDetectorPlugins runs all enabled redact.detector plugins with strict
// Fail-Closed semantics: if any detector plugin errors or rejects, the error is
// propagated so Koma never silently skips privacy redaction.
func (a *App) RunRedactDetectorPlugins(ctx context.Context, img *image.RGBA, ocrText string) ([]image.Rectangle, error) {
	if a == nil {
		return nil, nil
	}
	a.mu.Lock()
	mgr := a.plugins
	a.mu.Unlock()
	if mgr == nil {
		return nil, nil
	}
	detectors := mgr.PluginsForSlot(plugin.SlotRedactDetector)
	if len(detectors) == 0 {
		return nil, nil
	}
	var rects []image.Rectangle
	for _, p := range detectors {
		res, err := a.InvokePlugin(ctx, p.Manifest.ID, plugin.SlotRedactDetector, img, ocrText, "")
		if err != nil {
			return nil, fmt.Errorf("脱敏插件「%s」失败（已安全阻断）: %w", p.Manifest.Name, err)
		}
		for _, rr := range res.Redactions {
			if rc := rr.ToImageRect(); !rc.Empty() {
				rects = append(rects, rc)
			}
		}
	}
	return rects, nil
}
