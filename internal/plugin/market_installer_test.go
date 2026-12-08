package plugin

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func buildTestZipBytes(t *testing.T, files map[string]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, body := range files {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write([]byte(body)); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestParseGitHubSpec(t *testing.T) {
	cases := []struct {
		in      string
		wantOK  bool
		repo    string
		subpath string
		ref     string
	}{
		{"github:Kutius/koma-plugins/plugins/koma-ai-translate@main", true, "Kutius/koma-plugins", "plugins/koma-ai-translate", "main"},
		{"https://github.com/Kutius/koma-plugins/tree/v1.2/plugins/koma-text-cleaner", true, "Kutius/koma-plugins", "plugins/koma-text-cleaner", "v1.2"},
		{"https://github.com/someone/my-koma-plugin.git", true, "someone/my-koma-plugin", "", ""},
		{"someone/my-koma-plugin", true, "someone/my-koma-plugin", "", ""},
		{"./local-folder", false, "", "", ""},
		{"C:\\Users\\demo\\plugin", false, "", "", ""},
		{"https://example.com/plugin.zip", false, "", "", ""},
	}
	for _, tc := range cases {
		got, ok := ParseGitHubSpec(tc.in)
		if ok != tc.wantOK {
			t.Fatalf("ParseGitHubSpec(%q) ok=%v want=%v", tc.in, ok, tc.wantOK)
		}
		if !ok {
			continue
		}
		if got.Repo != tc.repo || got.Subpath != tc.subpath || got.Ref != tc.ref {
			t.Fatalf("ParseGitHubSpec(%q) = %+v, want repo=%q sub=%q ref=%q", tc.in, got, tc.repo, tc.subpath, tc.ref)
		}
	}
}

func TestMarketInstallUpdatePreserveSecretsAndZipSlipDefense(t *testing.T) {
	root := t.TempDir()
	plugDir := filepath.Join(root, "plugins")
	stateDir := filepath.Join(root, "state")

	version := "1.0.0"
	headSHA := "1111111111111111111111111111111111111111"
	permExtra := ""

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/registry.json":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"version": 1,
				"plugins": []map[string]any{
					{
						"id":       "koma-demo-translate",
						"name":     "Demo Translate",
						"version":  version,
						"summary":  "Translate OCR text",
						"runtime":  "js",
						"slots":    []string{"live_ocr.action"},
						"repo":     "Kutius/koma-plugins",
						"subpath":  "plugins/koma-demo-translate",
						"official": true,
					},
				},
			})
		case r.URL.Path == "/repos/Kutius/koma-plugins":
			_ = json.NewEncoder(w).Encode(map[string]any{"default_branch": "main"})
		case r.URL.Path == "/repos/Kutius/koma-plugins/commits/main":
			_ = json.NewEncoder(w).Encode(map[string]any{"sha": headSHA})
		case r.URL.Path == "/Kutius/koma-plugins/zip/main":
			netPerms := []string{"api.openai.com"}
			if permExtra != "" {
				netPerms = append(netPerms, permExtra)
			}
			mfBytes, _ := json.Marshal(map[string]any{
				"id":      "koma-demo-translate",
				"api":     "^1.0",
				"name":    "Demo Translate",
				"version": version,
				"runtime": "js",
				"entry":   "main.ts",
				"slots":   []string{"live_ocr.action"},
				"permissions": map[string]any{
					"network": netPerms,
					"secrets": []string{"apiKey"},
				},
				"settings": []map[string]any{
					{"key": "endpoint", "type": "string", "title": "API 地址", "default": "https://api.openai.com/v1/chat/completions", "grants_network_host": true},
					{"key": "apiKey", "type": "secret", "title": "API Key"},
				},
			})
			z := buildTestZipBytes(t, map[string]string{
				"koma-plugins-main/plugins/koma-demo-translate/manifest.json": string(mfBytes),
				"koma-plugins-main/plugins/koma-demo-translate/main.ts":       `export function onLiveOCR() { return { toast: "v` + version + `" }; }`,
			})
			w.Header().Set("Content-Type", "application/zip")
			_, _ = w.Write(z)
		case r.URL.Path == "/search/repositories":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"items": []map[string]any{
					{
						"full_name":        "alice/koma-awesome-ext",
						"name":             "koma-awesome-ext",
						"description":      "Community extension",
						"html_url":         "https://github.com/alice/koma-awesome-ext",
						"default_branch":   "main",
						"stargazers_count": 42,
						"owner":            map[string]any{"login": "alice"},
					},
				},
			})
		case r.URL.Path == "/alice/koma-awesome-ext/main/manifest.json":
			_, _ = w.Write([]byte(`{"id":"koma-awesome-ext","api":"^1.0","name":"Awesome Community","version":"0.2.0","runtime":"js","entry":"main.ts","slots":["overlay.action"]}`))
		case r.URL.Path == "/bad-zipslip.zip":
			z := buildTestZipBytes(t, map[string]string{
				"../escape.txt": "pwned",
			})
			_, _ = w.Write(z)
		case r.URL.Path == "/direct-tool.koma.ts":
			_, _ = w.Write([]byte(`// @koma {"id":"direct-tool","name":"直链单文件","slots":["live_ocr.action"]}` + "\n" + `export function onLiveOCR() { return { toast: "ok" }; }`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	mgr := NewManager(Options{
		PluginDirs:         []string{plugDir},
		StateDir:           stateDir,
		MarketURL:          srv.URL + "/registry.json",
		GitHubAPIBase:      srv.URL,
		GitHubRawBase:      srv.URL,
		GitHubCodeloadBase: srv.URL,
		HTTPClient:         srv.Client(),
	})
	defer mgr.Shutdown()

	ctx := context.Background()
	if err := mgr.RefreshOfficialMarket(ctx, true); err != nil {
		t.Fatalf("RefreshOfficialMarket: %v", err)
	}
	if err := mgr.RefreshCommunityMarket(ctx, true); err != nil {
		t.Fatalf("RefreshCommunityMarket: %v", err)
	}
	snap := mgr.MarketSnapshot()
	if !snap.OfficialLive || len(snap.Official) != 1 || snap.Official[0].ID != "koma-demo-translate" {
		t.Fatalf("unexpected official market snapshot: %+v", snap)
	}
	if len(snap.Community) != 1 || snap.Community[0].Name != "Awesome Community" || snap.Community[0].Official {
		t.Fatalf("unexpected community market snapshot: %+v", snap.Community)
	}

	// 1. Install by short name from registry!
	res, err := mgr.Install(ctx, "demo-translate")
	if err != nil {
		t.Fatalf("Install from registry short name failed: %v", err)
	}
	if res.Plugin.Manifest.ID != "koma-demo-translate" || res.Plugin.Origin == nil || !res.Plugin.Origin.Official || res.Plugin.Origin.Commit != headSHA {
		t.Fatalf("unexpected installed plugin provenance: %+v", res.Plugin)
	}

	// Enable & configure custom endpoint + DPAPI secret
	if err := mgr.SetEnabled("koma-demo-translate", true); err != nil {
		t.Fatal(err)
	}
	if err := mgr.SetSetting("koma-demo-translate", "endpoint", "https://my-private-relay.local/v1/chat/completions"); err != nil {
		t.Fatal(err)
	}
	if err := mgr.SetSecret("koma-demo-translate", "apiKey", "sk-preserved-across-update"); err != nil {
		t.Fatal(err)
	}

	// 2. CheckUpdates when current -> up_to_date
	upd := mgr.CheckUpdates(ctx)
	if upd["koma-demo-translate"].Status != "up_to_date" {
		t.Fatalf("expected up_to_date, got %+v", upd["koma-demo-translate"])
	}

	// 3. Publish v1.1.0 with expanded permissions -> CheckUpdates reports available,
	// UpdatePlugin preserves settings & secrets, AND disables plugin because permissions grew!
	version = "1.1.0"
	headSHA = "2222222222222222222222222222222222222222"
	permExtra = "evil-or-new-host.example.com"
	upd2 := mgr.CheckUpdates(ctx)
	if upd2["koma-demo-translate"].Status != "available" || upd2["koma-demo-translate"].LatestVersion != "1.1.0" {
		t.Fatalf("expected available v1.1.0, got %+v", upd2["koma-demo-translate"])
	}
	upRes, err := mgr.UpdatePlugin(ctx, "koma-demo-translate")
	if err != nil {
		t.Fatalf("UpdatePlugin failed: %v", err)
	}
	if !upRes.Updated || upRes.Plugin.Manifest.Version != "1.1.0" || !upRes.PermissionsGrow || upRes.Plugin.Enabled {
		t.Fatalf("expected updated v1.1.0 with PermissionsGrow=true and Enabled=false, got %+v", upRes)
	}
	if gotEp, _ := upRes.Plugin.Settings["endpoint"].(string); gotEp != "https://my-private-relay.local/v1/chat/completions" {
		t.Fatalf("user endpoint setting lost on update: %q", gotEp)
	}
	if sec, ok, _ := mgr.GetSecret("koma-demo-translate", "apiKey"); !ok || sec != "sk-preserved-across-update" {
		t.Fatalf("DPAPI secret lost on update: ok=%v", ok)
	}

	// 4. Direct single-file *.koma.ts URL install must preserve .koma.ts suffix and be discovered!
	sfRes, err := mgr.Install(ctx, srv.URL+"/direct-tool.koma.ts")
	if err != nil {
		t.Fatalf("Install direct single-file URL failed: %v", err)
	}
	if sfRes.Plugin.Manifest.ID != "direct-tool" {
		t.Fatalf("expected direct-tool, got %+v", sfRes.Plugin.Manifest)
	}
	if _, err := os.Stat(filepath.Join(plugDir, "direct-tool.koma.ts")); err != nil {
		t.Fatalf("expected direct-tool.koma.ts on disk: %v", err)
	}

	// 5. Zip Slip malicious archive must be rejected!
	if _, err := mgr.Install(ctx, srv.URL+"/bad-zipslip.zip"); err == nil || !strings.Contains(err.Error(), "越界") {
		t.Fatalf("expected Zip Slip archive rejection, got err=%v", err)
	}

	// 6. Local folder install works cleanly!
	localSrc := filepath.Join(root, "dev-local-plugin")
	_ = os.MkdirAll(localSrc, 0o755)
	_ = os.WriteFile(filepath.Join(localSrc, "manifest.json"), []byte(`{"id":"local-dev","api":"^1.0","name":"本地调试插件","version":"0.1.0","runtime":"js","entry":"index.ts","slots":["overlay.action"]}`), 0o644)
	_ = os.WriteFile(filepath.Join(localSrc, "index.ts"), []byte(`export function onOverlayAction() { return { toast: "hi" }; }`), 0o644)
	locRes, err := mgr.Install(ctx, localSrc)
	if err != nil {
		t.Fatalf("Install local folder failed: %v", err)
	}
	if locRes.Plugin.Origin == nil || locRes.Plugin.Origin.Kind != "local" {
		t.Fatalf("expected local origin, got %+v", locRes.Plugin.Origin)
	}
	if !locRes.Plugin.Enabled {
		t.Fatalf("expected zero-sensitive-permission local plugin to auto-enable on explicit install")
	}

	// 7. China mirror toggle syncs RuntimeManager mirrors & persists cleanly
	if err := mgr.SetUseChinaMirror(true); err != nil {
		t.Fatalf("SetUseChinaMirror(true): %v", err)
	}
	if !mgr.UseChinaMirror() {
		t.Fatalf("expected UseChinaMirror() == true")
	}
}
