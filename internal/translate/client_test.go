package translate

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestTranslateBlocksStreamSplitsMarkersAcrossChunks(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/chat/completions" {
			t.Errorf("unexpected path %q", r.URL.Path)
		}
		if got := r.Header.Get("Authorization"); got != "Bearer sk-test-123" {
			t.Errorf("Authorization = %q, want Bearer sk-test-123", got)
		}
		w.Header().Set("Content-Type", "text/event-stream")
		flusher, _ := w.(http.Flusher)

		// Intentionally split "[[2]]" across 3 separate SSE chunks to test parser resilience!
		chunks := []string{
			"[[1]]\n硬件加速",
			"与渲染管线\n[",
			"[2",
			"]]\n自动保证 [WCAG] 对比度",
		}
		for _, ch := range chunks {
			fmt.Fprintf(w, "data: {\"choices\":[{\"delta\":{\"content\":%q}}]}\n\n", ch)
			if flusher != nil {
				flusher.Flush()
			}
		}
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer srv.Close()

	cfg := Config{
		Provider:   ProviderOpenAI,
		BaseURL:    srv.URL + "/v1",
		Model:      "gpt-4o-mini",
		APIKey:     "sk-test-123",
		TargetLang: LangZHCN,
	}

	var updates int
	final, err := TranslateBlocksStream(context.Background(), cfg, []string{
		"Hardware Acceleration & Pipeline",
		"Automatically ensures [WCAG] contrast",
	}, LangZHCN, func(_ StreamUpdate) {
		updates++
	})
	if err != nil {
		t.Fatalf("TranslateBlocksStream failed: %v", err)
	}
	if updates == 0 {
		t.Fatalf("expected at least one streaming callback")
	}
	if !final.MatchedMarkers || !final.Done {
		t.Fatalf("expected MatchedMarkers=true Done=true, got %+v", final)
	}
	if len(final.Blocks) != 2 {
		t.Fatalf("expected 2 blocks, got %d", len(final.Blocks))
	}
	if final.Blocks[0] != "硬件加速与渲染管线" {
		t.Errorf("block[0] = %q, want %q", final.Blocks[0], "硬件加速与渲染管线")
	}
	if final.Blocks[1] != "自动保证 [WCAG] 对比度" {
		t.Errorf("block[1] = %q, want %q", final.Blocks[1], "自动保证 [WCAG] 对比度")
	}
}

func TestTranslateBlocksStreamFallbackWithoutMarkers(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"choices":[{"message":{"content":"第一段译文。\n\n第二段译文。"}}]}`)
	}))
	defer srv.Close()

	cfg := Config{
		Provider: ProviderOllama,
		BaseURL:  srv.URL + "/v1",
		Model:    "qwen2.5:7b",
	}
	final, err := TranslateBlocksStream(context.Background(), cfg, []string{"Para 1", "Para 2"}, LangZHCN, nil)
	if err != nil {
		t.Fatalf("fallback failed: %v", err)
	}
	if final.MatchedMarkers {
		t.Fatalf("expected MatchedMarkers=false when model omits markers")
	}
	if got := final.EffectiveFullText(); got != "第一段译文。\n\n第二段译文。" {
		t.Fatalf("EffectiveFullText() = %q", got)
	}
}

func TestTranslateFriendlyErrorsAndCancellation(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		fmt.Fprint(w, `{"error":{"message":"invalid api key"}}`)
	}))
	defer srv.Close()

	cfg := Config{
		Provider: ProviderDeepSeek,
		BaseURL:  srv.URL + "/v1",
		Model:    "deepseek-chat",
		APIKey:   "bad-key",
	}
	_, err := TranslateTextStream(context.Background(), cfg, "Hello world", LangZHCN, nil)
	if err == nil || !strings.Contains(err.Error(), "401") {
		t.Fatalf("expected friendly 401 error, got %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err = TranslateTextStream(ctx, cfg, "Hello world", LangZHCN, nil)
	if err == nil {
		t.Fatalf("expected cancellation error")
	}
}

func TestDetectLocalOllamaPrioritizesQwen(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/tags" {
			http.NotFound(w, r)
			return
		}
		fmt.Fprint(w, `{"models":[{"name":"nomic-embed-text:latest"},{"name":"llama3.2:3b"},{"name":"qwen2.5:7b"}]}`)
	}))
	defer srv.Close()

	models, err := DetectLocalOllama(context.Background(), srv.URL+"/v1")
	if err != nil {
		t.Fatalf("DetectLocalOllama failed: %v", err)
	}
	if len(models) != 3 || models[0] != "qwen2.5:7b" {
		t.Fatalf("expected qwen2.5:7b prioritized first, got %v", models)
	}
}

func TestSmartResolveTargetAndSecretRoundTrip(t *testing.T) {
	cfg := DefaultConfig()
	if target, flipped := cfg.SmartResolveTarget("开启 Direct3D 11 渲染"); target != LangEN || !flipped {
		t.Fatalf("expected Chinese source to smart-flip to EN, got target=%q flipped=%v", target, flipped)
	}
	if target, flipped := cfg.SmartResolveTarget("Enable Direct3D 11 pipeline"); target != LangZHCN || flipped {
		t.Fatalf("expected English source to stay ZH-CN, got target=%q flipped=%v", target, flipped)
	}

	secret := "sk-live-secret-koma-987654321"
	protected := ProtectSecret(secret)
	if protected == "" || protected == secret {
		t.Fatalf("expected protected secret to differ from plaintext, got %q", protected)
	}
	if restored := UnprotectSecret(protected); restored != secret {
		t.Fatalf("UnprotectSecret() = %q, want %q", restored, secret)
	}
	// Plaintext manual fallback still passes through safely.
	if plain := UnprotectSecret("sk-manual"); plain != "sk-manual" {
		t.Fatalf("UnprotectSecret(plain) = %q, want sk-manual", plain)
	}
}

func TestDefaultConfigIsZeroKeyGoogleFree(t *testing.T) {
	cfg := DefaultConfig()
	if cfg.Provider != ProviderGoogleFree {
		t.Fatalf("DefaultConfig().Provider = %q, want %q", cfg.Provider, ProviderGoogleFree)
	}
	if !cfg.IsConfigured() || !cfg.IsFreeWeb() {
		t.Fatalf("expected DefaultConfig() to be configured and FreeWeb out of the box: %+v", cfg)
	}
}

func TestGoogleFreeBatchChunkingAndProgressiveUpdates(t *testing.T) {
	var reqCount atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/translate_a/t" {
			http.NotFound(w, r)
			return
		}
		if err := r.ParseForm(); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		qs := r.PostForm["q"]
		reqCount.Add(1)
		out := make([][]string, len(qs))
		for i, q := range qs {
			out[i] = []string{"译:" + q, "en"}
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(out)
	}))
	defer srv.Close()

	// 14 blocks must split cleanly into 2 chunks (10 + 4) and emit 2 progressive updates.
	sources := make([]string, 14)
	for i := range sources {
		sources[i] = fmt.Sprintf("Block_%02d", i+1)
	}
	cfg := Config{
		Provider: ProviderGoogleFree,
		BaseURL:  srv.URL,
	}
	var updates []StreamUpdate
	final, err := TranslateBlocksStream(context.Background(), cfg, sources, LangZHCN, func(u StreamUpdate) {
		updates = append(updates, u)
	})
	if err != nil {
		t.Fatalf("TranslateBlocksStream(google_free) failed: %v", err)
	}
	if reqCount.Load() != 2 {
		t.Fatalf("expected 2 chunked batch requests for 14 blocks, got %d", reqCount.Load())
	}
	if len(updates) != 2 || updates[0].Done || !updates[1].Done {
		t.Fatalf("expected 2 progressive updates (Done: false then true), got %d", len(updates))
	}
	if !final.MatchedMarkers || len(final.Blocks) != 14 {
		t.Fatalf("unexpected final update: %+v", final)
	}
	if final.Blocks[0] != "译:Block_01" || final.Blocks[13] != "译:Block_14" {
		t.Fatalf("block mapping mismatch: first=%q last=%q", final.Blocks[0], final.Blocks[13])
	}
}

func TestGoogleFreeSingleFallbackAndTestConnection(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/translate_a/t":
			// Simulate /translate_a/t rejection to verify clean fallback to /translate_a/single
			w.WriteHeader(http.StatusServiceUnavailable)
		case "/translate_a/single":
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprint(w, `[[["硬件加速","Hardware Acceleration",null,null,3],["管线"," Pipeline",null,null,3]],null,"en"]`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	cfg := Config{Provider: ProviderGoogleFree, BaseURL: srv.URL}
	got, err := TranslateTextStream(context.Background(), cfg, "Hardware Acceleration Pipeline", LangZHCN, nil)
	if err != nil {
		t.Fatalf("fallback TranslateTextStream failed: %v", err)
	}
	if got != "硬件加速管线" {
		t.Fatalf("fallback result = %q, want %q", got, "硬件加速管线")
	}
	if _, err := TestConnection(context.Background(), cfg); err != nil {
		t.Fatalf("TestConnection(google_free) failed: %v", err)
	}
}

func TestWindowsProxyParsingAndBypassRules(t *testing.T) {
	if u := parseWindowsProxyServer("127.0.0.1:7890", "https"); u == nil || u.String() != "http://127.0.0.1:7890" {
		t.Fatalf("single proxy parse = %v", u)
	}
	if u := parseWindowsProxyServer("http=127.0.0.1:8080;https=127.0.0.1:8443", "https"); u == nil || u.String() != "http://127.0.0.1:8443" {
		t.Fatalf("per-scheme https proxy parse = %v", u)
	}
	if u := parseWindowsProxyServer("socks=127.0.0.1:1080", "https"); u == nil || u.String() != "socks5://127.0.0.1:1080" {
		t.Fatalf("socks proxy parse = %v", u)
	}

	ov := "localhost;127.*;192.168.*;*.corp.local;<local>"
	for _, bypass := range []string{"localhost", "127.0.0.1", "::1", "192.168.1.5", "api.corp.local", "intranet"} {
		if !shouldBypassWindowsProxy(bypass, ov) {
			t.Errorf("expected %q to bypass proxy with override %q", bypass, ov)
		}
	}
	for _, proxied := range []string{"translate.googleapis.com", "api.deepseek.com"} {
		if shouldBypassWindowsProxy(proxied, ov) {
			t.Errorf("expected %q to use proxy with override %q", proxied, ov)
		}
	}
}

func TestGoogleFreeLiveSmoke(t *testing.T) {
	if os.Getenv("KOMA_LIVE_TRANSLATE_TEST") == "" {
		t.Skip("set KOMA_LIVE_TRANSLATE_TEST=1 to run live Google Translate network smoke check")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cfg := DefaultConfig()
	dur, err := TestConnection(ctx, cfg)
	if err != nil {
		t.Fatalf("live TestConnection failed: %v", err)
	}
	t.Logf("Google Free TestConnection OK in %s", dur)

	upd, err := TranslateBlocksStream(ctx, cfg, []string{
		"Hardware Acceleration & Pipeline",
		"Adaptive Optical Contrast",
		"Frame Render Time (D3D11 Native GPU)",
	}, LangZHCN, nil)
	if err != nil {
		t.Fatalf("live TranslateBlocksStream failed: %v", err)
	}
	if len(upd.Blocks) != 3 || upd.Blocks[0] == "" || upd.Blocks[1] == "" || upd.Blocks[2] == "" {
		t.Fatalf("unexpected live blocks: %+v", upd.Blocks)
	}
	t.Logf("Google Free blocks: %q", upd.Blocks)
}
