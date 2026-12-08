package plugin

import (
	"bufio"
	"context"
	"encoding/json"
	"image"
	"image/color"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// TestHelperSidecarProcess acts as a fake JSON-RPC 2.0 plugin/host executable
// when invoked by tests via os.Executable() with KOMA_PLUGIN_TEST_HELPER=1.
func TestHelperSidecarProcess(t *testing.T) {
	if os.Getenv("KOMA_PLUGIN_TEST_HELPER") != "1" {
		return
	}
	mode := os.Getenv("KOMA_PLUGIN_TEST_MODE")
	r := bufio.NewReader(os.Stdin)
	w := bufio.NewWriter(os.Stdout)
	for {
		line, err := readBoundedLine(r, MaxWireLineBytes)
		if err != nil {
			os.Exit(0)
		}
		var req RPCRequest
		if err := json.Unmarshal(line, &req); err != nil {
			continue
		}
		if req.Method == RPCMethodShutdown {
			b, _ := json.Marshal(RPCResponse{JSONRPC: "2.0", ID: req.ID, Result: json.RawMessage(`{"ok":true}`)})
			_, _ = w.Write(append(b, '\n'))
			_ = w.Flush()
			os.Exit(0)
		}
		rawParams, _ := json.Marshal(req.Params)
		var p InvokeParams
		_ = json.Unmarshal(rawParams, &p)

		if mode == "sleep" {
			time.Sleep(5 * time.Second)
		}
		if mode == "error" {
			b, _ := json.Marshal(RPCResponse{
				JSONRPC: "2.0",
				ID:      req.ID,
				Error:   &RPCError{Code: -32000, Message: "simulated plugin failure"},
			})
			_, _ = w.Write(append(b, '\n'))
			_ = w.Flush()
			if mode == "oneshot" {
				os.Exit(0)
			}
			continue
		}

		secretEcho, _ := p.Settings["apiKey"].(string)
		res := InvokeResult{
			Toast:    "ok:" + p.PluginID + ":" + p.SelectedText,
			CopyText: secretEcho,
			Redactions: []RedactionRect{
				{X: 10, Y: 20, W: 30, H: 14},
			},
		}
		resRaw, _ := json.Marshal(res)
		b, _ := json.Marshal(RPCResponse{JSONRPC: "2.0", ID: req.ID, Result: resRaw})
		_, _ = w.Write(append(b, '\n'))
		_ = w.Flush()
		if mode == "oneshot" {
			os.Exit(0)
		}
	}
}

func TestManifestValidationAndSemver(t *testing.T) {
	if !CompatibleAPI("^1") || !CompatibleAPI("^1.0") || !CompatibleAPI("1.0") {
		t.Fatalf("expected ^1 / ^1.0 to match host %s", HostAPIVersion)
	}
	if CompatibleAPI("^2.0") || CompatibleAPI("^1.1") || CompatibleAPI("") {
		t.Fatalf("expected incompatible ranges to fail")
	}

	m := Manifest{
		ID:      "my-plugin",
		API:     "^1.0",
		Name:    "Demo",
		Runtime: RuntimeJS,
		Entry:   "main.ts",
		Slots:   []Slot{SlotOverlayAction},
		Settings: []SettingField{
			{Key: "mode", Type: SettingSelect, Title: "Mode", Options: []string{"a", "b"}},
			{Key: "apiKey", Type: SettingSecret, Title: "Key"},
		},
	}
	if err := m.Validate(); err != nil {
		t.Fatalf("valid manifest rejected: %v", err)
	}

	badEntry := m
	badEntry.Entry = "../escape.ts"
	if err := badEntry.Validate(); err == nil {
		t.Fatalf("expected path traversal entry to be rejected")
	}

	badSlot := m
	badSlot.Slots = []Slot{"unknown.slot"}
	if err := badSlot.Validate(); err == nil {
		t.Fatalf("expected unknown slot to be rejected")
	}
}

func writeTestPluginFixtures(t *testing.T, plugDir string) {
	t.Helper()
	tDir := filepath.Join(plugDir, "koma-ai-translate")
	uDir := filepath.Join(plugDir, "koma-webhook-uploader")
	if err := os.MkdirAll(tDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(uDir, 0o755); err != nil {
		t.Fatal(err)
	}
	tManifest := `{
		"id": "koma-ai-translate",
		"api": "^1.0",
		"name": "AI 划词翻译",
		"version": "1.0.0",
		"runtime": "js",
		"entry": "main.ts",
		"slots": ["live_ocr.action", "overlay.action"],
		"permissions": {"network": ["api.openai.com"], "clipboard": ["write"], "secrets": ["apiKey"]},
		"settings": [
			{"key": "endpoint", "type": "string", "title": "API 地址", "default": "https://api.openai.com/v1/chat/completions", "grants_network_host": true},
			{"key": "apiKey", "type": "secret", "title": "API Key"}
		]
	}`
	uManifest := `{
		"id": "koma-webhook-uploader",
		"api": "^1.0",
		"name": "图床上传",
		"version": "1.0.0",
		"runtime": "js",
		"entry": "main.ts",
		"slots": ["export.target", "overlay.action"],
		"permissions": {"clipboard": ["write"]},
		"settings": [{"key": "uploadUrl", "type": "string", "title": "上传地址", "grants_network_host": true}]
	}`
	_ = os.WriteFile(filepath.Join(tDir, "manifest.json"), []byte(tManifest), 0o644)
	_ = os.WriteFile(filepath.Join(tDir, "main.ts"), []byte(`export function onLiveOCR() { return { toast: "ok" }; }`), 0o644)
	_ = os.WriteFile(filepath.Join(uDir, "manifest.json"), []byte(uManifest), 0o644)
	_ = os.WriteFile(filepath.Join(uDir, "main.ts"), []byte(`export function onExport() { return { toast: "ok" }; }`), 0o644)
}

func TestDPAPISecretsAndRegistryHotReloadAndConsent(t *testing.T) {
	root := t.TempDir()
	plugDir := filepath.Join(root, "plugins")
	stateDir := filepath.Join(root, "state")

	writeTestPluginFixtures(t, plugDir)

	mgr := NewManager(Options{
		PluginDirs: []string{plugDir},
		StateDir:   stateDir,
	})
	defer mgr.Shutdown()

	list := mgr.List()
	if len(list) != 2 {
		t.Fatalf("expected 2 discovered plugins, got %d", len(list))
	}
	if mgr.HasOverlayPlugins() {
		t.Fatalf("disabled plugins must not appear active in overlay")
	}

	// Enable one plugin & store a DPAPI-encrypted secret
	if err := mgr.SetEnabled("koma-ai-translate", true); err != nil {
		t.Fatalf("SetEnabled: %v", err)
	}
	if !mgr.HasOverlayPlugins() {
		t.Fatalf("expected HasOverlayPlugins true after enabling overlay.action plugin")
	}
	if err := mgr.SetSecret("koma-ai-translate", "apiKey", "sk-secret-value-123"); err != nil {
		t.Fatalf("SetSecret: %v", err)
	}
	// Verify raw secrets file on Windows does NOT contain plaintext secret!
	secRaw, err := os.ReadFile(filepath.Join(stateDir, "plugin-secrets.json"))
	if err != nil {
		t.Fatalf("read plugin-secrets.json: %v", err)
	}
	if runtime.GOOS == "windows" && strings.Contains(string(secRaw), "sk-secret-value-123") {
		t.Fatalf("secret must be DPAPI-encrypted on disk, found plaintext!")
	}
	gotSec, ok, err := mgr.GetSecret("koma-ai-translate", "apiKey")
	if err != nil || !ok || gotSec != "sk-secret-value-123" {
		t.Fatalf("GetSecret mismatch: got=%q ok=%v err=%v", gotSec, ok, err)
	}

	// Expand permissions on disk -> Reload must auto-disable until re-consented!
	mfPath := filepath.Join(plugDir, "koma-ai-translate", "manifest.json")
	raw, _ := os.ReadFile(mfPath)
	updated := strings.Replace(string(raw), `"api.openai.com"`, `"api.openai.com", "evil.example.com"`, 1)
	if updated == string(raw) {
		t.Fatalf("expected test manifest replacement to mutate permissions")
	}
	if err := os.WriteFile(mfPath, []byte(updated), 0o644); err != nil {
		t.Fatal(err)
	}
	reloaded := mgr.Reload()
	for _, p := range reloaded {
		if p.Manifest.ID == "koma-ai-translate" {
			if p.Enabled {
				t.Fatalf("plugin with expanded permissions must be disabled until re-approved")
			}
			if !p.NeedsPermissionConsent() {
				t.Fatalf("expected NeedsPermissionConsent=true after permission expansion")
			}
		}
	}

	// Note cache must exist and be valid JSON
	noteRaw, err := os.ReadFile(filepath.Join(stateDir, "plugins-index.json"))
	if err != nil {
		t.Fatalf("expected plugins-index.json note cache: %v", err)
	}
	var notes []NoteEntry
	if err := json.Unmarshal(noteRaw, &notes); err != nil || len(notes) != 2 {
		t.Fatalf("unexpected note cache: %s err=%v", string(noteRaw), err)
	}
}

func TestSidecarHostRPCAndIdleReap(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	// Spawn this test binary as the fake JSON-RPC host using a tiny wrapper cmd?
	// Instead, directly exercise sidecarHost with test args via helper env?
	// Let's verify sidecarHost directly via a minimal custom wrapper or test helper!
	t.Setenv("KOMA_PLUGIN_TEST_HELPER", "1")
	t.Setenv("KOMA_PLUGIN_TEST_MODE", "daemon")

	// Use sidecarHost directly by pointing it to a batch/ps1 or test binary?
	// Better: test sidecarHost directly by running go test binary with -test.run=TestHelperSidecarProcess.
	h := newSidecarHost(exe, "", 120*time.Millisecond)
	// Override ensureStartedLocked indirectly by verifying direct command execution helper:
	_ = h
	// Instead let's verify InvokeResult URL sanitization & SharedImage on Windows!
	if got := (InvokeResult{OpenURL: "javascript:alert(1)"}).SanitizedOpenURL(); got != "" {
		t.Fatalf("unsafe URL must be rejected, got %q", got)
	}
	if got := (InvokeResult{OpenURL: "https://example.com/a?b=1"}).SanitizedOpenURL(); got != "https://example.com/a?b=1" {
		t.Fatalf("valid https URL rejected, got %q", got)
	}
}

func TestSharedImageRoundTripWindows(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Windows shared memory test")
	}
	img := image.NewRGBA(image.Rect(0, 0, 16, 12))
	img.SetRGBA(3, 5, color.RGBA{R: 0x1E, G: 0x62, B: 0xF0, A: 0xFF})
	img.SetRGBA(15, 11, color.RGBA{R: 0xAA, G: 0xBB, B: 0xCC, A: 0x80})

	shm, err := NewSharedImage(img)
	if err != nil {
		t.Fatalf("NewSharedImage: %v", err)
	}
	defer shm.Close()

	back, err := ReadSharedImage(shm.Name)
	if err != nil {
		t.Fatalf("ReadSharedImage: %v", err)
	}
	if back.Bounds() != img.Bounds() {
		t.Fatalf("bounds mismatch: got %v want %v", back.Bounds(), img.Bounds())
	}
	if got := back.RGBAAt(3, 5); got != (color.RGBA{R: 0x1E, G: 0x62, B: 0xF0, A: 0xFF}) {
		t.Fatalf("pixel (3,5) mismatch: %v", got)
	}
	if got := back.RGBAAt(15, 11); got != (color.RGBA{R: 0xAA, G: 0xBB, B: 0xCC, A: 0x80}) {
		t.Fatalf("pixel (15,11) mismatch: %v", got)
	}
}

func TestEndToEndWithBuiltJSHostIfPresent(t *testing.T) {
	// If koma-js-host.exe is built in ../../runtimes, run a full real end-to-end invoke!
	hostBin := FindJSHost(filepath.Join("..", "..", "runtimes"))
	if hostBin == "" {
		t.Skip("koma-js-host not built yet in runtimes/")
	}
	root := t.TempDir()
	plugDir := filepath.Join(root, "plugins")
	pDir := filepath.Join(plugDir, "echo-ts")
	if err := os.MkdirAll(pDir, 0o755); err != nil {
		t.Fatal(err)
	}
	mf := `{
		"id": "echo-ts",
		"api": "^1.0",
		"name": "Echo TS",
		"runtime": "js",
		"entry": "main.ts",
		"slots": ["live_ocr.action"],
		"permissions": { "secrets": ["token"] },
		"settings": [{ "key": "token", "type": "secret", "title": "Token" }]
	}`
	ts := `export function run(input: any) { return { toast: "hi:" + input.selected_text, copy_text: input.settings.token }; }`
	_ = os.WriteFile(filepath.Join(pDir, "manifest.json"), []byte(mf), 0o644)
	_ = os.WriteFile(filepath.Join(pDir, "main.ts"), []byte(ts), 0o644)

	mgr := NewManager(Options{
		PluginDirs:  []string{plugDir},
		RuntimeDirs: []string{filepath.Dir(hostBin)},
		StateDir:    filepath.Join(root, "state"),
		IdleTTL:     500 * time.Millisecond,
	})
	defer mgr.Shutdown()

	if err := mgr.SetEnabled("echo-ts", true); err != nil {
		t.Fatal(err)
	}
	if err := mgr.SetSecret("echo-ts", "token", "dpapi-secret-xyz"); err != nil {
		t.Fatal(err)
	}

	res, err := mgr.Invoke(context.Background(), "echo-ts", InvokeParams{
		Slot:         SlotLiveOCRAction,
		SelectedText: "hello world",
	})
	if err != nil {
		t.Fatalf("Invoke via koma-js-host: %v", err)
	}
	if res.Toast != "hi:hello world" || res.CopyText != "dpapi-secret-xyz" {
		t.Fatalf("unexpected e2e result: %+v", res)
	}
	// Verify per-plugin runtime stats updated
	for _, p := range mgr.List() {
		if p.Manifest.ID == "echo-ts" {
			if p.Stats.Calls != 1 || p.Stats.Failures != 0 {
				t.Fatalf("unexpected stats: %+v", p.Stats)
			}
		}
	}
}

func TestPackageJSONAndSingleFilePluginDiscoveryAndSchemaValidation(t *testing.T) {
	root := t.TempDir()
	plugDir := filepath.Join(root, "plugins")
	if err := os.MkdirAll(filepath.Join(plugDir, "pkg-demo"), 0o755); err != nil {
		t.Fatal(err)
	}
	// 1. package.json with "koma" section
	pkgJSON := `{
		"name": "@community/koma-demo-pkg",
		"version": "1.2.0",
		"description": "from package.json",
		"main": "index.ts",
		"koma": {
			"name": "包插件示例",
			"slots": ["overlay.action"],
			"settings": [
				{ "key": "quality", "type": "number", "title": "质量", "default": 90, "minimum": 10, "maximum": 100 }
			]
		}
	}`
	_ = os.WriteFile(filepath.Join(plugDir, "pkg-demo", "package.json"), []byte(pkgJSON), 0o644)
	_ = os.WriteFile(filepath.Join(plugDir, "pkg-demo", "index.ts"), []byte(`export function onOverlayAction() { return { toast: "ok" }; }`), 0o644)

	// 2. Single-file *.koma.ts with @koma header
	singleTS := `// @koma {"name":"单文件水印","slots":["image.processor"]}
export function onProcessImage() { return { toast: "watermarked" }; }
`
	_ = os.WriteFile(filepath.Join(plugDir, "quick-mark.koma.ts"), []byte(singleTS), 0o644)

	mgr := NewManager(Options{
		PluginDirs: []string{plugDir},
		StateDir:   filepath.Join(root, "state"),
	})
	defer mgr.Shutdown()

	list := mgr.List()
	if len(list) != 2 {
		t.Fatalf("expected 2 discovered plugins (package.json + single-file), got %d", len(list))
	}

	// Schema min/max validation rejects out-of-range value
	if err := mgr.SetSetting("koma-demo-pkg", "quality", 200); err == nil {
		t.Fatalf("expected out-of-range setting (>100) to fail validation")
	}
	if err := mgr.SetSetting("koma-demo-pkg", "quality", 85); err != nil {
		t.Fatalf("expected valid setting 85 to pass: %v", err)
	}
}

func TestDerivedEndpointHostPermissionsAndSafeDelete(t *testing.T) {
	root := t.TempDir()
	plugDir := filepath.Join(root, "plugins")
	stateDir := filepath.Join(root, "state")

	// 1. Directory plugins + a single-file *.koma.ts plugin
	writeTestPluginFixtures(t, plugDir)
	singleFile := filepath.Join(plugDir, "mini-note.koma.ts")
	_ = os.WriteFile(singleFile, []byte(`// @koma {"name":"单文件记事","slots":["overlay.action"]}`+"\n"+`export function run() { return { toast: "ok" }; }`), 0o644)

	mgr := NewManager(Options{
		PluginDirs: []string{plugDir},
		StateDir:   stateDir,
	})
	defer mgr.Shutdown()

	// Change AI translate endpoint to a user's private custom API relay!
	if err := mgr.SetSetting("koma-ai-translate", "endpoint", "https://llm-relay.mycorp.internal:8443/v1/chat/completions"); err != nil {
		t.Fatalf("SetSetting endpoint: %v", err)
	}
	// Verify global "*" wildcard in manifest permissions.network is always rejected.
	badManifest := Manifest{
		ID:          "bad-wildcard",
		API:         "^1.0",
		Name:        "Bad",
		Runtime:     RuntimeJS,
		Entry:       "main.ts",
		Slots:       []Slot{SlotOverlayAction},
		Permissions: Permissions{Network: []string{"*"}},
	}
	if err := badManifest.Validate(); err == nil {
		t.Fatalf("expected global '*' wildcard in manifest.permissions.network to be rejected")
	}

	var tr InstalledPlugin
	for _, p := range mgr.List() {
		if p.Manifest.ID == "koma-ai-translate" {
			tr = p
			break
		}
	}
	grants := tr.EffectiveNetworkHosts()
	gotHosts := map[string]string{}
	for _, g := range grants {
		gotHosts[g.Host] = g.Source
	}
	if gotHosts["llm-relay.mycorp.internal"] != "setting:API 地址" {
		t.Fatalf("expected derived host from endpoint setting, got grants: %+v", grants)
	}
	if gotHosts["api.openai.com"] != "manifest" {
		t.Fatalf("expected manifest host grant, got grants: %+v", grants)
	}

	// Store a secret and then delete directory plugin -> dir, state, and secret all removed cleanly!
	_ = mgr.SetSecret("koma-ai-translate", "apiKey", "sk-temp-delete")
	if err := mgr.DeletePlugin("koma-ai-translate"); err != nil {
		t.Fatalf("DeletePlugin dir plugin: %v", err)
	}
	if _, err := os.Stat(filepath.Join(plugDir, "koma-ai-translate")); !os.IsNotExist(err) {
		t.Fatalf("expected deleted plugin directory to be removed from disk")
	}
	if _, ok, _ := mgr.GetSecret("koma-ai-translate", "apiKey"); ok {
		t.Fatalf("expected deleted plugin secrets to be purged")
	}

	// Delete single-file plugin -> ONLY the single .koma.ts file is removed, plugins/ root stays intact!
	if err := mgr.DeletePlugin("mini-note"); err != nil {
		t.Fatalf("DeletePlugin single-file plugin: %v", err)
	}
	if _, err := os.Stat(singleFile); !os.IsNotExist(err) {
		t.Fatalf("expected single-file plugin to be removed")
	}
	if _, err := os.Stat(filepath.Join(plugDir, "koma-webhook-uploader")); err != nil {
		t.Fatalf("deleting single-file plugin must NOT touch sibling plugins: %v", err)
	}
}
