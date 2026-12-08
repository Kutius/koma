package app

import (
	"context"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"koma/internal/plugin"
)

func writeAppTestPlugins(t *testing.T, plugDir string) {
	t.Helper()
	trDir := filepath.Join(plugDir, "koma-ai-translate")
	clDir := filepath.Join(plugDir, "koma-text-cleaner")
	if err := os.MkdirAll(trDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(clDir, 0o755); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(trDir, "manifest.json"), []byte(`{
		"id": "koma-ai-translate",
		"api": "^1.0",
		"name": "AI 划词翻译",
		"version": "1.0.0",
		"description": "将实况文字选中内容或整段 OCR 文本调用任意 OpenAI 兼容或本地 Ollama 接口翻译",
		"runtime": "js",
		"entry": "main.ts",
		"slots": ["live_ocr.action", "overlay.action"],
		"permissions": {"network": ["api.openai.com"], "clipboard": ["write"], "secrets": ["apiKey"]},
		"settings": [
			{"key": "endpoint", "type": "string", "title": "API 地址", "default": "https://api.openai.com/v1/chat/completions", "grants_network_host": true, "required": true},
			{"key": "model", "type": "string", "title": "模型名称", "default": "gpt-4o-mini"},
			{"key": "apiKey", "type": "secret", "title": "API Key"},
			{"key": "targetLang", "type": "select", "title": "目标语言", "default": "简体中文", "options": ["简体中文", "English", "日本語"]},
			{"key": "autoCopy", "type": "bool", "title": "自动复制译文", "default": true}
		]
	}`), 0o644)
	_ = os.WriteFile(filepath.Join(trDir, "main.ts"), []byte(`export function onLiveOCR() { return { toast: "ok" }; }`), 0o644)

	_ = os.WriteFile(filepath.Join(clDir, "manifest.json"), []byte(`{
		"id": "koma-text-cleaner",
		"api": "^1.0",
		"name": "OCR 排版整理",
		"version": "1.0.0",
		"description": "纯离线整理 OCR 文本：合并断行、中英文加空格",
		"runtime": "js",
		"entry": "main.ts",
		"slots": ["live_ocr.action"],
		"permissions": {"clipboard": ["write"]},
		"settings": [
			{"key": "mode", "type": "select", "title": "整理模式", "default": "智能排版", "options": ["智能排版", "合并为单段"]}
		]
	}`), 0o644)
	_ = os.WriteFile(filepath.Join(clDir, "main.ts"), []byte(`export function onLiveOCR() { return { toast: "整理完成" }; }`), 0o644)
}

func TestStandalonePluginsPageDiscoverConsentAndDelete(t *testing.T) {
	root := t.TempDir()
	plugDir := filepath.Join(root, "plugins")
	stateDir := filepath.Join(root, "state")

	a := New()
	mgr := plugin.NewManager(plugin.Options{
		PluginDirs:    []string{plugDir},
		StateDir:      stateDir,
		TargetVersion: "0.9.1",
		MarketURL:     "off",
	})
	defer mgr.Shutdown()
	a.SetPluginManagerForTest(mgr)

	// 1. Opening Plugins page with 0 installed defaults cleanly to Discover tab (zero hardcoded "创建示例" button!)
	a.editor.OpenPluginsPage()
	tt := ui.NewTesterWith(a.editor.View, 1220, 780, ui.TesterOptions{
		Preferences: ui.Preferences{ReduceMotion: true, ReduceTransparency: true},
	})
	if !tt.HasText("官方精选") || !tt.HasText("AI 划词翻译") || !tt.HasText("从外部源安装") {
		t.Fatalf("expected Discover tab with official registry and external installer, got %q", tt.Texts())
	}
	if tt.HasText("创建示例") {
		t.Fatalf("Discover page must never contain hardcoded '创建示例' scaffold button")
	}

	if dumpDir := os.Getenv("KOMA_PREVIEW_DIR"); dumpDir != "" {
		_ = os.MkdirAll(dumpDir, 0o755)
		savePNG := func(name string, img image.Image) {
			f, err := os.Create(filepath.Join(dumpDir, name))
			if err != nil {
				t.Fatalf("create preview %s: %v", name, err)
			}
			_ = png.Encode(f, img)
			_ = f.Close()
		}
		ttLight := ui.NewTester(a.editor.View, 1220, 780)
		savePNG("plugins_discover_light.png", ttLight.Image())
		a.SetDarkMode(true)
		ttDark := ui.NewTester(a.editor.View, 1220, 780)
		savePNG("plugins_discover_dark.png", ttDark.Image())
		a.SetDarkMode(false)
	}

	// 2. Install two local plugins via real Manager.Install and switch to Installed tab
	srcDir := filepath.Join(root, "local-src")
	writeAppTestPlugins(t, srcDir)
	trRes, err := mgr.Install(context.Background(), filepath.Join(srcDir, "koma-ai-translate"))
	if err != nil {
		t.Fatalf("install local translate plugin: %v", err)
	}
	if trRes.Plugin.Enabled {
		t.Fatalf("sensitive network/secret plugin must stay disabled until user consent")
	}
	clRes, err := mgr.Install(context.Background(), filepath.Join(srcDir, "koma-text-cleaner"))
	if err != nil {
		t.Fatalf("install local text-cleaner plugin: %v", err)
	}
	if !clRes.Plugin.Enabled {
		t.Fatalf("zero-sensitive-permission offline plugin should auto-enable on explicit user install")
	}
	a.editor.pluginsTab = "installed"
	a.editor.selectedPluginID = "koma-ai-translate"
	a.editor.pluginFieldDrafts = nil

	ttInst := ui.NewTesterWith(a.editor.View, 1220, 780, ui.TesterOptions{
		Preferences: ui.Preferences{ReduceMotion: true, ReduceTransparency: true},
	})
	if !ttInst.HasText("AI 划词翻译") || !ttInst.HasText("自动放行此域名") || !ttInst.HasText("测试") {
		t.Fatalf("expected Installed Master-Detail inspector with Test Run and dynamic host badge, got %q", ttInst.Texts())
	}

	// 3. Toggling a network/secret plugin opens inline consent first (does NOT enable before approval!)
	if err := ttInst.Click("启用 AI 划词翻译"); err != nil {
		t.Fatalf("click 启用 AI 划词翻译 failed: %v", err)
	}
	if a.HasOverlayPlugins() {
		t.Fatalf("sensitive plugin must require inline consent before enabling")
	}
	if err := ttInst.Click("确认权限并启用 AI 划词翻译"); err != nil {
		t.Fatalf("click 确认权限并启用 failed: %v", err)
	}
	if !a.HasOverlayPlugins() {
		t.Fatalf("expected HasOverlayPlugins() true after approving inline consent")
	}

	if dumpDir := os.Getenv("KOMA_PREVIEW_DIR"); dumpDir != "" {
		_ = os.MkdirAll(dumpDir, 0o755)
		savePNG := func(name string, img image.Image) {
			f, err := os.Create(filepath.Join(dumpDir, name))
			if err != nil {
				t.Fatalf("create preview %s: %v", name, err)
			}
			_ = png.Encode(f, img)
			_ = f.Close()
		}
		_ = mgr.SetSetting("koma-ai-translate", "endpoint", "https://my-gateway.example.com/v1/chat/completions")
		a.editor.pluginFieldDrafts = nil
		ttLight := ui.NewTester(a.editor.View, 1220, 780)
		savePNG("plugins_installed_light.png", ttLight.Image())
		a.SetDarkMode(true)
		ttDark := ui.NewTester(a.editor.View, 1220, 780)
		savePNG("plugins_installed_dark.png", ttDark.Image())
		a.SetDarkMode(false)
	}

	// 4. Two-step safe delete flow: first click arms confirm, second click deletes plugin!
	if err := ttInst.Click("删除插件 AI 划词翻译"); err != nil {
		t.Fatalf("click 删除插件 failed: %v", err)
	}
	if len(mgr.List()) != 2 {
		t.Fatalf("first click on delete must only ask for confirmation, not delete immediately")
	}
	if err := ttInst.Click("确认删除 AI 划词翻译"); err != nil {
		t.Fatalf("click 确认删除 failed: %v", err)
	}
	if len(mgr.List()) != 1 {
		t.Fatalf("expected 1 remaining plugin after confirmed delete, got %d", len(mgr.List()))
	}
}

func TestRedactDetectorPluginFailsClosed(t *testing.T) {
	root := t.TempDir()
	plugDir := filepath.Join(root, "plugins")
	pDir := filepath.Join(plugDir, "broken-redact")
	if err := os.MkdirAll(pDir, 0o755); err != nil {
		t.Fatal(err)
	}
	mf := `{
		"id": "broken-redact",
		"api": "^1.0",
		"name": "企业脱敏规则",
		"runtime": "js",
		"entry": "main.ts",
		"slots": ["redact.detector"]
	}`
	_ = os.WriteFile(filepath.Join(pDir, "manifest.json"), []byte(mf), 0o644)
	_ = os.WriteFile(filepath.Join(pDir, "main.ts"), []byte(`export function onRedact(_i: any, ctx: any) { return ctx.reject("策略库不可用"); }`), 0o644)

	a := New()
	mgr := plugin.NewManager(plugin.Options{
		PluginDirs: []string{plugDir},
		StateDir:   filepath.Join(root, "state"),
		MarketURL:  "off",
	})
	defer mgr.Shutdown()
	if err := mgr.SetEnabled("broken-redact", true); err != nil {
		t.Fatal(err)
	}
	a.SetPluginManagerForTest(mgr)

	img := image.NewRGBA(image.Rect(0, 0, 32, 32))
	_, err := a.RunRedactDetectorPlugins(context.Background(), img, "secret text")
	if err == nil || !strings.Contains(err.Error(), "已安全阻断") {
		t.Fatalf("expected Fail-Closed error from redact.detector plugin, got: %v", err)
	}
}

func TestStudioPluginButtonAndTrayCaptureModeSlot(t *testing.T) {
	root := t.TempDir()
	plugDir := filepath.Join(root, "plugins")
	stateDir := filepath.Join(root, "state")

	writeAppTestPlugins(t, plugDir)
	capDir := filepath.Join(plugDir, "koma-gif-rec")
	_ = os.MkdirAll(capDir, 0o755)
	_ = os.WriteFile(filepath.Join(capDir, "manifest.json"), []byte(`{
		"id": "koma-gif-rec",
		"api": "^1.0",
		"name": "GIF 录屏",
		"runtime": "exec",
		"entry": "rec.exe",
		"slots": ["capture.mode"]
	}`), 0o644)
	_ = os.WriteFile(filepath.Join(capDir, "rec.exe"), []byte("placeholder"), 0o644)

	a := New()
	mgr := plugin.NewManager(plugin.Options{
		PluginDirs:    []string{plugDir},
		StateDir:      stateDir,
		TargetVersion: "0.9.1",
		MarketURL:     "off",
	})
	defer mgr.Shutdown()
	a.SetPluginManagerForTest(mgr)

	// Load sample image into Companion Studio
	a.editor.LoadImage(GenerateSampleCanvas(), "测试截图")

	// With 0 enabled plugins, Studio top bar must NOT show the "插件" button (zero clutter!)
	tt := ui.NewTesterWith(a.editor.View, 1220, 780, ui.TesterOptions{
		Preferences: ui.Preferences{ReduceMotion: true, ReduceTransparency: true},
	})
	if _, found := tt.Find("插件"); found {
		t.Fatalf("expected Studio to hide 插件 button when no plugins are enabled")
	}
	if len(a.CaptureModePlugins()) != 0 {
		t.Fatalf("expected 0 capture.mode plugins before enabling")
	}

	// Enable both overlay plugin & capture.mode plugin
	if err := mgr.SetEnabled("koma-ai-translate", true); err != nil {
		t.Fatal(err)
	}
	if err := mgr.SetEnabled("koma-gif-rec", true); err != nil {
		t.Fatal(err)
	}
	if got := a.CaptureModePlugins(); len(got) != 1 || got[0].Manifest.ID != "koma-gif-rec" {
		t.Fatalf("expected koma-gif-rec in CaptureModePlugins, got %+v", got)
	}

	// Re-render Studio: 插件 button must now appear and open the secondary plugin pill!
	tt2 := ui.NewTesterWith(a.editor.View, 1220, 780, ui.TesterOptions{
		Preferences: ui.Preferences{ReduceMotion: true, ReduceTransparency: true},
	})
	if err := tt2.Click("插件"); err != nil {
		t.Fatalf("expected Studio 插件 button to be clickable when enabled: %v", err)
	}
	if !tt2.HasText("AI 划词翻译") {
		t.Fatalf("expected Studio plugin sub-pill to display AI 划词翻译, got %q", tt2.Texts())
	}

	if dumpDir := os.Getenv("KOMA_PREVIEW_DIR"); dumpDir != "" {
		_ = os.MkdirAll(dumpDir, 0o755)
		ttSnap := ui.NewTester(a.editor.View, 1220, 780)
		f, err := os.Create(filepath.Join(dumpDir, "studio_plugins_pill.png"))
		if err == nil {
			_ = png.Encode(f, ttSnap.Image())
			_ = f.Close()
		}
	}
}

func TestActivePluginRunLoadingStateAndCancel(t *testing.T) {
	root := t.TempDir()
	plugDir := filepath.Join(root, "plugins")
	stateDir := filepath.Join(root, "state")
	writeAppTestPlugins(t, plugDir)

	a := New()
	mgr := plugin.NewManager(plugin.Options{
		PluginDirs:    []string{plugDir},
		StateDir:      stateDir,
		TargetVersion: "0.9.1",
		MarketURL:     "off",
	})
	defer mgr.Shutdown()
	a.SetPluginManagerForTest(mgr)

	// 1. Studio floating progress capsule with Cancel
	a.editor.LoadImage(GenerateSampleCanvas(), "测试截图")
	ctx, seq := a.beginPluginRun("koma-ai-translate", "AI 划词翻译", 30*time.Second, false)
	defer a.endPluginRun(seq)

	// 1b. Floating Plugin Loading Card -> seamless in-place Result Card transition
	a.OpenPluginLoadingCard("AI 划词翻译", "Hello Koma, seamless translation transition.", time.Now().Add(-1400*time.Millisecond), a.CancelActivePluginRun)
	a.mu.Lock()
	ow := a.ocrWin
	a.mu.Unlock()
	if ow == nil {
		t.Fatalf("expected floating plugin loading card window state")
	}
	ttCardLoad := ui.NewTesterWith(ow.view, 480, 380, ui.TesterOptions{
		Preferences: ui.Preferences{ReduceMotion: true, ReduceTransparency: true},
	})
	if !ttCardLoad.HasText("AI 划词翻译") || !ttCardLoad.HasText("正在等待「AI 划词翻译」响应") || !ttCardLoad.HasText("取消") {
		t.Fatalf("expected plugin loading card with title, timer, and cancel, got %q", ttCardLoad.Texts())
	}
	if ttCardLoad.HasText("文字识别") {
		t.Fatalf("plugin result card must NOT display OCR header '文字识别'")
	}
	if dumpDir := os.Getenv("KOMA_PREVIEW_DIR"); dumpDir != "" {
		_ = os.MkdirAll(dumpDir, 0o755)
		ttCardSnap := ui.NewTester(ow.view, 480, 380)
		if f, err := os.Create(filepath.Join(dumpDir, "plugin_card_loading_light.png")); err == nil {
			_ = png.Encode(f, ttCardSnap.Image())
			_ = f.Close()
		}
		a.SetDarkMode(true)
		ttCardDark := ui.NewTester(ow.view, 480, 380)
		if f, err := os.Create(filepath.Join(dumpDir, "plugin_card_loading_dark.png")); err == nil {
			_ = png.Encode(f, ttCardDark.Image())
			_ = f.Close()
		}
		a.SetDarkMode(false)
	}
	// Transition same card seamlessly to translated result!
	a.OpenPluginResultCard("译文 · 简体中文", "你好，Koma，无缝翻译过渡。", "")
	ttCardDone := ui.NewTesterWith(ow.view, 480, 380, ui.TesterOptions{
		Preferences: ui.Preferences{ReduceMotion: true, ReduceTransparency: true},
	})
	if !ttCardDone.HasText("译文 · 简体中文") || !ttCardDone.HasText("复制并关闭") {
		t.Fatalf("expected in-place plugin result card with custom title and copy CTA, got %q", ttCardDone.Texts())
	}

	ttStudio := ui.NewTesterWith(a.editor.View, 1220, 780, ui.TesterOptions{
		Preferences: ui.Preferences{ReduceMotion: true, ReduceTransparency: true},
	})
	if !ttStudio.HasText("正在等待「AI 划词翻译」响应") {
		t.Fatalf("expected Studio live loading capsule, got %q", ttStudio.Texts())
	}

	// 2. Plugins page inline live progress banner with sweeping hairline + Cancel
	a.editor.OpenPluginsPage()
	a.editor.pluginsTab = "installed"
	a.editor.selectedPluginID = "koma-ai-translate"
	ttPlug := ui.NewTesterWith(a.editor.View, 1220, 780, ui.TesterOptions{
		Preferences: ui.Preferences{ReduceMotion: true, ReduceTransparency: true},
	})
	if !ttPlug.HasText("正在等待「AI 划词翻译」响应") {
		t.Fatalf("expected Plugins page inline live loading banner, got %q", ttPlug.Texts())
	}

	if dumpDir := os.Getenv("KOMA_PREVIEW_DIR"); dumpDir != "" {
		_ = os.MkdirAll(dumpDir, 0o755)
		ttPreview := ui.NewTester(a.editor.View, 1220, 780)
		if f, err := os.Create(filepath.Join(dumpDir, "plugins_loading_light.png")); err == nil {
			_ = png.Encode(f, ttPreview.Image())
			_ = f.Close()
		}
		a.SetDarkMode(true)
		ttDark := ui.NewTester(a.editor.View, 1220, 780)
		if f, err := os.Create(filepath.Join(dumpDir, "plugins_loading_dark.png")); err == nil {
			_ = png.Encode(f, ttDark.Image())
			_ = f.Close()
		}
		a.SetDarkMode(false)
	}

	// 3. Clicking Cancel must abort ctx immediately and clear active run state!
	if err := ttPlug.Click("取消等待 AI 划词翻译"); err != nil {
		t.Fatalf("click cancel loading failed: %v", err)
	}
	if ctx.Err() == nil {
		t.Fatalf("expected active plugin run context to be canceled")
	}
	if _, _, _, active := a.ActivePluginRun(); active {
		t.Fatalf("expected ActivePluginRun() == false after clicking cancel")
	}
}
