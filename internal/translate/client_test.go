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
		if ua := r.Header.Get("User-Agent"); !strings.HasPrefix(ua, "Koma") {
			t.Errorf("User-Agent = %q, want Koma prefix", ua)
		}
		if title := r.Header.Get("X-Title"); title != "Koma" {
			t.Errorf("X-Title = %q, want Koma", title)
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
		Provider:   ProviderOpenAIChat,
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
		Provider: ProviderOpenAIChat,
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
		Provider: ProviderOpenAIChat,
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

func TestOpenAIResponsesStreamingAndFallback(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/responses" {
			t.Errorf("unexpected path %q, want /v1/responses", r.URL.Path)
		}
		if ua := r.Header.Get("User-Agent"); !strings.HasPrefix(ua, "Koma") {
			t.Errorf("User-Agent = %q, want Koma prefix", ua)
		}
		if title := r.Header.Get("X-Title"); title != "Koma" {
			t.Errorf("X-Title = %q, want Koma", title)
		}
		var reqBody responsesReq
		if err := json.NewDecoder(r.Body).Decode(&reqBody); err != nil {
			t.Errorf("decode responses req: %v", err)
		}
		if reqBody.Model != "auto/hy4.1-flash" || reqBody.Instructions == "" || reqBody.Input == "" {
			t.Errorf("unexpected responses payload: %+v", reqBody)
		}
		if r.Header.Get("X-Test-Mode") == "json" {
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprint(w, `{"status":"completed","output":[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"[[1]]\n非流式响应"}]}]}`)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		flusher, _ := w.(http.Flusher)
		events := []string{
			"event: response.created\ndata: {\"type\":\"response.created\",\"response\":{\"id\":\"resp_1\"}}\n\n",
			"event: response.output_text.delta\ndata: {\"type\":\"response.output_text.delta\",\"delta\":\"[[1]]\\n硬件\"}\n\n",
			"event: response.output_text.delta\ndata: {\"type\":\"response.output_text.delta\",\"delta\":\"加速\\n[[\"}\n\n",
			"event: response.output_text.delta\ndata: {\"type\":\"response.output_text.delta\",\"delta\":\"2]]\\n低延迟渲染\"}\n\n",
			"event: response.completed\ndata: {\"type\":\"response.completed\",\"response\":{\"status\":\"completed\"}}\n\n",
		}
		for _, ev := range events {
			fmt.Fprint(w, ev)
			if flusher != nil {
				flusher.Flush()
			}
		}
	}))
	defer srv.Close()

	// Local loopback endpoint must work cleanly without requiring an API key.
	cfg := Config{
		Provider: ProviderOpenAIResponses,
		BaseURL:  srv.URL + "/v1",
		Model:    "auto/hy4.1-flash",
		APIKey:   "",
	}
	if !cfg.IsLocal() || !cfg.IsConfigured() {
		t.Fatalf("expected local loopback Responses config to be IsLocal && IsConfigured without key: %+v", cfg)
	}

	final, err := TranslateBlocksStream(context.Background(), cfg, []string{"Hardware Acceleration", "Low-Latency Rendering"}, LangZHCN, nil)
	if err != nil {
		t.Fatalf("TranslateBlocksStream(responses) failed: %v", err)
	}
	if !final.MatchedMarkers || len(final.Blocks) != 2 || final.Blocks[0] != "硬件加速" || final.Blocks[1] != "低延迟渲染" {
		t.Fatalf("unexpected Responses stream blocks: %+v", final)
	}

	// Verify TestConnection works on Responses endpoint as well.
	if _, err := TestConnection(context.Background(), cfg); err != nil {
		t.Fatalf("TestConnection(responses) failed: %v", err)
	}

	// Verify provider URL cross-normalization & legacy provider migration.
	if got := responsesURL("http://127.0.0.1:3425/v1/chat/completions"); got != "http://127.0.0.1:3425/v1/responses" {
		t.Errorf("responsesURL(chat url) = %q", got)
	}
	if got := chatCompletionsURL("http://127.0.0.1:3425/v1/responses"); got != "http://127.0.0.1:3425/v1/chat/completions" {
		t.Errorf("chatCompletionsURL(responses url) = %q", got)
	}
	if len(ProviderOrder) != 4 {
		t.Fatalf("expected exactly 4 providers in ProviderOrder, got %d", len(ProviderOrder))
	}
	if ProviderOrder[0].ID != ProviderMicrosoftFree || ProviderOrder[1].ID != ProviderGoogleFree {
		t.Fatalf("unexpected built-in provider order: [0]=%q [1]=%q", ProviderOrder[0].ID, ProviderOrder[1].ID)
	}
	for _, msAlias := range []string{"", "microsoft_free", "microsoft", "edge", "bing", "ms"} {
		if got := NormalizeProvider(msAlias); got != ProviderMicrosoftFree {
			t.Errorf("NormalizeProvider(%q) = %q, want %q", msAlias, got, ProviderMicrosoftFree)
		}
	}
	for _, gAlias := range []string{"google_free", "google"} {
		if got := NormalizeProvider(gAlias); got != ProviderGoogleFree {
			t.Errorf("NormalizeProvider(%q) = %q, want %q", gAlias, got, ProviderGoogleFree)
		}
	}
	for _, legacy := range []string{"openai", "deepseek", "gemini", "openrouter", "ollama", "custom"} {
		if got := NormalizeProvider(legacy); got != ProviderOpenAIChat {
			t.Errorf("NormalizeProvider(%q) = %q, want %q", legacy, got, ProviderOpenAIChat)
		}
	}
	if got := NormalizeProvider("openai_responses"); got != ProviderOpenAIResponses {
		t.Errorf("NormalizeProvider(openai_responses) = %q, want %q", got, ProviderOpenAIResponses)
	}
}

func TestOpenAIResponsesNonStreamingAndErrorEvent(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/json/responses":
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprint(w, `{"status":"completed","output":[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"本地测试成功"}]}]}`)
		case "/err/responses":
			w.Header().Set("Content-Type", "text/event-stream")
			fmt.Fprint(w, "event: response.failed\ndata: {\"type\":\"response.failed\",\"response\":{\"error\":{\"message\":\"model overloaded\"}}}\n\n")
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	got, err := TranslateTextStream(context.Background(), Config{
		Provider: ProviderOpenAIResponses,
		BaseURL:  srv.URL + "/json",
		Model:    "auto/hy4.1-flash",
	}, "local test ok", LangZHCN, nil)
	if err != nil || got != "本地测试成功" {
		t.Fatalf("non-streaming Responses fallback: got=%q err=%v", got, err)
	}

	_, err = TranslateTextStream(context.Background(), Config{
		Provider: ProviderOpenAIResponses,
		BaseURL:  srv.URL + "/err",
		Model:    "auto/hy4.1-flash",
	}, "trigger error", LangZHCN, nil)
	if err == nil || !strings.Contains(err.Error(), "model overloaded") {
		t.Fatalf("expected response.failed error, got %v", err)
	}
}

func TestReasoningModelThinkingPhaseNotification(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		flusher, _ := w.(http.Flusher)
		switch r.URL.Path {
		case "/v1/chat/completions":
			fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"reasoning_content\":\"thinking about translation...\"}}]}\n\n")
			if flusher != nil {
				flusher.Flush()
			}
			fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"[[1]]\\n测试一\\n[[2]]\\n测试二\"}}]}\n\n")
			fmt.Fprint(w, "data: [DONE]\n\n")
		case "/v1/responses":
			fmt.Fprint(w, "event: response.reasoning_summary_text.delta\ndata: {\"type\":\"response.reasoning_summary_text.delta\",\"delta\":\"thinking...\"}\n\n")
			if flusher != nil {
				flusher.Flush()
			}
			fmt.Fprint(w, "event: response.output_text.delta\ndata: {\"type\":\"response.output_text.delta\",\"delta\":\"[[1]]\\n测试一\\n[[2]]\\n测试二\"}\n\n")
			fmt.Fprint(w, "event: response.completed\ndata: {\"type\":\"response.completed\",\"response\":{\"status\":\"completed\"}}\n\n")
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	for _, prov := range []Provider{ProviderOpenAIChat, ProviderOpenAIResponses} {
		t.Run(string(prov), func(t *testing.T) {
			var sawThinking, sawClearedAfterOutput bool
			final, err := TranslateBlocksStream(context.Background(), Config{
				Provider: prov,
				BaseURL:  srv.URL + "/v1",
				Model:    "auto/hy4.1-flash",
			}, []string{"Test one", "Test two"}, LangZHCN, func(u StreamUpdate) {
				if u.Thinking {
					sawThinking = true
				}
				if u.MatchedMarkers && !u.Thinking {
					sawClearedAfterOutput = true
				}
			})
			if err != nil {
				t.Fatalf("%s failed: %v", prov, err)
			}
			if !sawThinking || !sawClearedAfterOutput {
				t.Fatalf("%s expected Thinking=true then cleared on output: sawThinking=%v sawCleared=%v", prov, sawThinking, sawClearedAfterOutput)
			}
			if len(final.Blocks) != 2 || final.Blocks[0] != "测试一" || final.Blocks[1] != "测试二" {
				t.Fatalf("%s unexpected final blocks: %+v", prov, final.Blocks)
			}
		})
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

func TestDefaultConfigIsZeroKeyMicrosoftFree(t *testing.T) {
	cfg := DefaultConfig()
	if cfg.Provider != ProviderMicrosoftFree {
		t.Fatalf("DefaultConfig().Provider = %q, want %q", cfg.Provider, ProviderMicrosoftFree)
	}
	if cfg.BaseURL != "https://edge.microsoft.com" {
		t.Fatalf("DefaultConfig().BaseURL = %q, want https://edge.microsoft.com", cfg.BaseURL)
	}
	if !cfg.IsConfigured() || !cfg.IsFreeWeb() {
		t.Fatalf("expected DefaultConfig() to be configured and FreeWeb out of the box: %+v", cfg)
	}
	if p, ok := ParseKnownProvider("unknown_future_provider"); ok || p != "" {
		t.Fatalf("ParseKnownProvider(unknown) = (%q, %v), want (\"\", false)", p, ok)
	}
	// Built-in free web providers must strip LLM model/key fields and detect custom mirrors.
	freeProf := ProviderProfile{BaseURL: "https://edge.microsoft.com/", Model: "gpt-4o-mini", APIKey: "sk-x"}.Resolved(ProviderMicrosoftFree)
	if freeProf.Model != "" || freeProf.APIKey != "" || freeProf.IsCustom(ProviderMicrosoftFree) {
		t.Fatalf("expected default free profile to clear model/key and be non-custom: %+v", freeProf)
	}
	mirrorProf := ProviderProfile{BaseURL: "https://edge-mirror.example.com"}.Resolved(ProviderMicrosoftFree)
	if !mirrorProf.IsCustom(ProviderMicrosoftFree) {
		t.Fatalf("expected custom mirror URL to mark free profile as custom: %+v", mirrorProf)
	}
}

func TestMicrosoftFreeBatchChunkingAndProgressiveUpdates(t *testing.T) {
	var reqCount atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/translate/translatetext" {
			http.NotFound(w, r)
			return
		}
		if gotTo := r.URL.Query().Get("to"); gotTo != "zh-Hans" {
			http.Error(w, "unexpected to="+gotTo, http.StatusBadRequest)
			return
		}
		if gotEnt := r.URL.Query().Get("isEnterpriseClient"); gotEnt != "false" {
			http.Error(w, "unexpected isEnterpriseClient="+gotEnt, http.StatusBadRequest)
			return
		}
		var inputs []string
		if err := json.NewDecoder(r.Body).Decode(&inputs); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		reqCount.Add(1)
		out := make([]map[string]any, len(inputs))
		for i, s := range inputs {
			out[i] = map[string]any{
				"detectedLanguage": map[string]any{"language": "en", "score": 1.0},
				"translations":     []map[string]any{{"text": "微:" + s, "to": "zh-Hans"}},
			}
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
		Provider: ProviderMicrosoftFree,
		BaseURL:  srv.URL + "/translate/translatetext",
	}
	var updates []StreamUpdate
	final, err := TranslateBlocksStream(context.Background(), cfg, sources, LangZHCN, func(u StreamUpdate) {
		updates = append(updates, u)
	})
	if err != nil {
		t.Fatalf("TranslateBlocksStream(microsoft_free) failed: %v", err)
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
	if final.Blocks[0] != "微:Block_01" || final.Blocks[13] != "微:Block_14" {
		t.Fatalf("block mapping mismatch: first=%q last=%q", final.Blocks[0], final.Blocks[13])
	}
}

func TestMicrosoftFreeTextTargetLangsAndTestConnection(t *testing.T) {
	var seenTo []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/translate/translatetext" {
			http.NotFound(w, r)
			return
		}
		to := r.URL.Query().Get("to")
		seenTo = append(seenTo, to)
		var inputs []string
		if err := json.NewDecoder(r.Body).Decode(&inputs); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		out := make([]map[string]any, len(inputs))
		for i, s := range inputs {
			out[i] = map[string]any{
				"translations": []map[string]any{{"text": to + ":" + s, "to": to}},
			}
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(out)
	}))
	defer srv.Close()

	cfg := Config{Provider: ProviderMicrosoftFree, BaseURL: srv.URL}
	cases := []struct {
		lang TargetLang
		want string
	}{
		{LangZHCN, "zh-Hans"},
		{LangZHTW, "zh-Hant"},
		{LangEN, "en"},
		{LangJA, "ja"},
		{LangKO, "ko"},
	}
	for _, tc := range cases {
		got, err := TranslateTextStream(context.Background(), cfg, "Koma", tc.lang, nil)
		if err != nil {
			t.Fatalf("TranslateTextStream(%s) failed: %v", tc.lang, err)
		}
		if got != tc.want+":Koma" {
			t.Fatalf("TranslateTextStream(%s) = %q, want %q", tc.lang, got, tc.want+":Koma")
		}
	}
	if _, err := TestConnection(context.Background(), cfg); err != nil {
		t.Fatalf("TestConnection(microsoft_free) failed: %v", err)
	}
	if len(seenTo) != len(cases)+1 || seenTo[len(seenTo)-1] != "zh-Hans" {
		t.Fatalf("unexpected target query params: %v", seenTo)
	}
}

func TestMicrosoftFreeBatchBisectionAndFailFast(t *testing.T) {
	// 1. Batch > 2 rejected with 413 must bisect cleanly and preserve exact order.
	srvBisect := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var inputs []string
		if err := json.NewDecoder(r.Body).Decode(&inputs); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		if len(inputs) > 2 {
			w.WriteHeader(http.StatusRequestEntityTooLarge)
			return
		}
		out := make([]map[string]any, len(inputs))
		for i, s := range inputs {
			out[i] = map[string]any{
				"translations": []map[string]any{{"text": "译:" + s, "to": "zh-Hans"}},
			}
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(out)
	}))
	defer srvBisect.Close()

	cfg := Config{Provider: ProviderMicrosoftFree, BaseURL: srvBisect.URL}
	sources := []string{"A", "B", "C", "D", "E"}
	upd, err := TranslateBlocksStream(context.Background(), cfg, sources, LangZHCN, nil)
	if err != nil {
		t.Fatalf("bisected Microsoft batch failed: %v", err)
	}
	want := []string{"译:A", "译:B", "译:C", "译:D", "译:E"}
	for i := range want {
		if upd.Blocks[i] != want[i] {
			t.Fatalf("block[%d] = %q, want %q", i, upd.Blocks[i], want[i])
		}
	}

	// 2. 429 and 403 must fail fast with 1 request (no bisection storm).
	for _, status := range []int{http.StatusTooManyRequests, http.StatusForbidden} {
		t.Run(fmt.Sprintf("HTTP_%d", status), func(t *testing.T) {
			var hits atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				hits.Add(1)
				w.WriteHeader(status)
			}))
			defer srv.Close()

			cfg := Config{Provider: ProviderMicrosoftFree, BaseURL: srv.URL, TargetLang: LangZHCN}
			items := make([]string, 8)
			for i := range items {
				items[i] = fmt.Sprintf("Paragraph %d text", i+1)
			}
			_, err := TranslateBlocksStream(context.Background(), cfg, items, LangZHCN, nil)
			if err == nil {
				t.Fatalf("expected error on HTTP %d", status)
			}
			if got := hits.Load(); got != 1 {
				t.Fatalf("expected fail-fast with 1 request on HTTP %d (no bisection storm), got %d requests", status, got)
			}
		})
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

func TestMicrosoftFreeLiveSmoke(t *testing.T) {
	if os.Getenv("KOMA_LIVE_TRANSLATE_TEST") == "" {
		t.Skip("set KOMA_LIVE_TRANSLATE_TEST=1 to run live Microsoft Translate network smoke check")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cfg := DefaultConfig()
	dur, err := TestConnection(ctx, cfg)
	if err != nil {
		t.Fatalf("live Microsoft TestConnection failed: %v", err)
	}
	t.Logf("Microsoft Free TestConnection OK in %s", dur)

	upd, err := TranslateBlocksStream(ctx, cfg, []string{
		"Hardware Acceleration & Pipeline",
		"Adaptive Optical Contrast",
		"Frame Render Time (D3D11 Native GPU)",
	}, LangZHCN, nil)
	if err != nil {
		t.Fatalf("live Microsoft TranslateBlocksStream failed: %v", err)
	}
	if len(upd.Blocks) != 3 || upd.Blocks[0] == "" || upd.Blocks[1] == "" || upd.Blocks[2] == "" {
		t.Fatalf("unexpected live Microsoft blocks: %+v", upd.Blocks)
	}
	t.Logf("Microsoft Free blocks: %q", upd.Blocks)
}

func TestGoogleFreeLiveSmoke(t *testing.T) {
	if os.Getenv("KOMA_LIVE_TRANSLATE_TEST") == "" {
		t.Skip("set KOMA_LIVE_TRANSLATE_TEST=1 to run live Google Translate network smoke check")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cfg := Config{Provider: ProviderGoogleFree}.Resolved()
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

func TestOpenAICompatibleLiveSmoke(t *testing.T) {
	baseURL := strings.TrimSpace(os.Getenv("KOMA_LIVE_LLM_BASE_URL"))
	model := strings.TrimSpace(os.Getenv("KOMA_LIVE_LLM_MODEL"))
	if baseURL == "" || model == "" {
		t.Skip("set KOMA_LIVE_LLM_BASE_URL and KOMA_LIVE_LLM_MODEL to run live OpenAI Chat & Responses smoke checks")
	}
	apiKey := os.Getenv("KOMA_LIVE_LLM_API_KEY")

	for _, prov := range []Provider{ProviderOpenAIChat, ProviderOpenAIResponses} {
		t.Run(string(prov), func(t *testing.T) {
			cfg := Config{
				Provider:   prov,
				BaseURL:    baseURL,
				Model:      model,
				APIKey:     apiKey,
				TargetLang: LangZHCN,
			}
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()

			dur, err := TestConnection(ctx, cfg)
			if err != nil {
				t.Fatalf("%s TestConnection failed (%s): %v", prov, dur, err)
			}
			t.Logf("%s TestConnection OK in %s", prov, dur.Round(time.Millisecond))

			t0 := time.Now()
			var microUpdates int
			micro, err := TranslateTextStream(ctx, cfg, "The Go programming language", LangZHCN, func(_ string) {
				microUpdates++
			})
			if err != nil {
				t.Fatalf("%s TranslateTextStream failed: %v", prov, err)
			}
			t.Logf("%s Micro (%s, %d updates): %q", prov, time.Since(t0).Round(time.Millisecond), microUpdates, micro)

			t1 := time.Now()
			var blkUpdates int
			upd, err := TranslateBlocksStream(ctx, cfg, []string{
				"Hardware Acceleration & Pipeline",
				"Adaptive Optical Contrast",
				"Frame Render Time (D3D11 Native GPU)",
			}, LangZHCN, func(_ StreamUpdate) {
				blkUpdates++
			})
			if err != nil {
				t.Fatalf("%s TranslateBlocksStream failed: %v", prov, err)
			}
			t.Logf("%s Blocks (%s, %d updates, matched=%v): %q", prov, time.Since(t1).Round(time.Millisecond), blkUpdates, upd.MatchedMarkers, upd.Blocks)
			if !upd.MatchedMarkers || len(upd.Blocks) != 3 || upd.Blocks[0] == "" || upd.Blocks[1] == "" || upd.Blocks[2] == "" {
				t.Fatalf("%s unexpected block translation output: %+v", prov, upd)
			}
		})
	}
}

func TestGoogleFreeBatchFailsFastOn429And403WithoutAmplifyingRequests(t *testing.T) {
	for _, status := range []int{http.StatusTooManyRequests, http.StatusForbidden} {
		t.Run(fmt.Sprintf("HTTP_%d", status), func(t *testing.T) {
			var hits atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				hits.Add(1)
				w.WriteHeader(status)
			}))
			defer srv.Close()

			cfg := Config{Provider: ProviderGoogleFree, BaseURL: srv.URL, TargetLang: LangZHCN}
			sources := make([]string, 8)
			for i := range sources {
				sources[i] = fmt.Sprintf("Paragraph %d text", i+1)
			}
			_, err := TranslateBlocksStream(context.Background(), cfg, sources, LangZHCN, nil)
			if err == nil {
				t.Fatalf("expected error on HTTP %d", status)
			}
			if got := hits.Load(); got != 1 {
				t.Fatalf("expected fail-fast with 1 request on HTTP %d (no bisection storm), got %d requests", status, got)
			}
		})
	}
}

func TestOpenAIReasoningModelOmitsTemperatureAndRetriesOnTemp400(t *testing.T) {
	for _, prov := range []Provider{ProviderOpenAIChat, ProviderOpenAIResponses} {
		t.Run("known_reasoning_"+string(prov), func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var body map[string]any
				if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
					t.Fatalf("decode body: %v", err)
				}
				if _, hasTemp := body["temperature"]; hasTemp {
					t.Errorf("reasoning model %q should omit temperature, got payload=%v", body["model"], body)
				}
				w.Header().Set("Content-Type", "application/json")
				if prov == ProviderOpenAIResponses {
					_, _ = w.Write([]byte(`{"status":"completed","output_text":"测试成功"}`))
				} else {
					_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"测试成功"}}]}`))
				}
			}))
			defer srv.Close()

			cfg := Config{Provider: prov, BaseURL: srv.URL + "/v1", Model: "o4-mini", APIKey: "sk-test", TargetLang: LangZHCN}
			got, err := TranslateTextStream(context.Background(), cfg, "Test OK", LangZHCN, nil)
			if err != nil || got != "测试成功" {
				t.Fatalf("got=(%q, %v), want (测试成功, nil)", got, err)
			}
		})

		t.Run("custom_alias_retry_on_temp_400_"+string(prov), func(t *testing.T) {
			var calls atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				var body map[string]any
				_ = json.NewDecoder(r.Body).Decode(&body)
				if _, hasTemp := body["temperature"]; hasTemp {
					w.WriteHeader(http.StatusBadRequest)
					_, _ = w.Write([]byte(`{"error":{"message":"Unsupported parameter: 'temperature' is not supported with this model"}}`))
					return
				}
				w.Header().Set("Content-Type", "application/json")
				if prov == ProviderOpenAIResponses {
					_, _ = w.Write([]byte(`{"status":"completed","output_text":"重试成功"}`))
				} else {
					_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"重试成功"}}]}`))
				}
			}))
			defer srv.Close()

			cfg := Config{Provider: prov, BaseURL: srv.URL + "/v1", Model: "custom/my-thinker", APIKey: "sk-test", TargetLang: LangZHCN}
			got, err := TranslateTextStream(context.Background(), cfg, "Retry OK", LangZHCN, nil)
			if err != nil || got != "重试成功" {
				t.Fatalf("got=(%q, %v), want (重试成功, nil)", got, err)
			}
			if calls.Load() != 2 {
				t.Fatalf("expected 2 calls (initial + retry without temperature), got %d", calls.Load())
			}
		})
	}
}

func TestBlockStreamParserMonotonicAndStripsTrailingFence(t *testing.T) {
	p := newBlockStreamParser(3)
	p.Write("```text\n[[1]] 第一段\n[[2]] 引用了 [[1]] 而不应回跳\n[[3]] 第三段\n```")
	p.Flush()
	snap := p.Snapshot(true)
	if !snap.MatchedMarkers {
		t.Fatalf("expected MatchedMarkers=true")
	}
	if snap.Blocks[0] != "第一段" {
		t.Fatalf("block 0 corrupted by backwards [[1]] jump: %q", snap.Blocks[0])
	}
	if !strings.Contains(snap.Blocks[1], "[[1]]") {
		t.Fatalf("block 1 dropped literal [[1]] citation: %q", snap.Blocks[1])
	}
	if snap.Blocks[2] != "第三段" {
		t.Fatalf("block 2 kept trailing fence: %q", snap.Blocks[2])
	}
}

func TestEmptyHTTP200StreamReturnsError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":""}}]}`))
	}))
	defer srv.Close()

	cfg := Config{Provider: ProviderOpenAIChat, BaseURL: srv.URL + "/v1", Model: "gpt-4o-mini", APIKey: "sk-test"}
	if _, err := TranslateBlocksStream(context.Background(), cfg, []string{"Hello", "World"}, LangZHCN, nil); err == nil {
		t.Fatalf("expected explicit error for empty HTTP 200 blocks response")
	}
	if _, err := TranslateTextStream(context.Background(), cfg, "Hello", LangZHCN, nil); err == nil {
		t.Fatalf("expected explicit error for empty HTTP 200 text response")
	}
}

func TestConfigIsLocalParsesHostnameStrictly(t *testing.T) {
	cases := []struct {
		url  string
		want bool
	}{
		{"http://127.0.0.1:3425/v1", true},
		{"http://127.0.0.2:8000/v1", true},
		{"http://localhost:11434/v1", true},
		{"http://[::1]:8080/v1", true},
		{"https://localhost/v1", true},
		{"https://localhost.example.com/v1", false},
		{"http://127.0.0.1.nip.io/v1", false},
		{"https://api.openai.com/v1", false},
		{"ftp://localhost/v1", false},
		{"", false},
	}
	for _, tc := range cases {
		cfg := Config{Provider: ProviderOpenAIChat, BaseURL: tc.url, Model: "test"}
		if got := cfg.IsLocal(); got != tc.want {
			t.Errorf("Config{BaseURL: %q}.IsLocal() = %v, want %v", tc.url, got, tc.want)
		}
	}
}
