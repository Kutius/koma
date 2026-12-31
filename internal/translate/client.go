package translate

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
)

const (
	// MaxInputRunes caps single-request text length so huge full-desktop captures
	// stay fast and predictable without blowing up context windows.
	MaxInputRunes = 6000
)

// StreamUpdate delivers incremental per-block translation progress to the UI thread.
type StreamUpdate struct {
	Blocks         []string // Per-block translated text (length == len(sources))
	RawText        string   // Full accumulated output from the model
	MatchedMarkers bool     // True once at least one [[N]] block marker was parsed
	Thinking       bool     // True while a reasoning model is actively thinking before output tokens
	Done           bool     // True on final emission after stream EOF
}

// EffectiveFullText joins translated blocks in reading order, or falls back to
// cleaned RawText when a local/custom model omitted [[N]] markers.
func (u StreamUpdate) EffectiveFullText() string {
	if u.MatchedMarkers {
		parts := make([]string, 0, len(u.Blocks))
		for _, b := range u.Blocks {
			if t := strings.TrimSpace(b); t != "" {
				parts = append(parts, t)
			}
		}
		if len(parts) > 0 {
			return strings.Join(parts, "\n\n")
		}
	}
	return strings.TrimSpace(stripOuterCodeFence(u.RawText))
}

var sharedHTTPClient = &http.Client{
	Transport: &http.Transport{
		Proxy:                 systemProxyFunc,
		MaxIdleConns:          8,
		IdleConnTimeout:       60 * time.Second,
		TLSHandshakeTimeout:   10 * time.Second,
		ResponseHeaderTimeout: 28 * time.Second,
	},
}

var clientUserAgent atomic.Pointer[string]

// SetClientVersion configures the User-Agent sent to OpenAI-compatible LLM gateways
// (e.g. "Koma/0.12.1") so routing dashboards identify Koma instead of Go-http-client.
func SetClientVersion(ver string) {
	v := strings.TrimPrefix(strings.TrimSpace(ver), "v")
	ua := "Koma"
	if v != "" {
		ua = "Koma/" + v
	}
	clientUserAgent.Store(&ua)
}

// ClientUserAgent returns the active User-Agent sent to OpenAI-compatible LLM endpoints.
func ClientUserAgent() string {
	if p := clientUserAgent.Load(); p != nil && *p != "" {
		return *p
	}
	return "Koma"
}

func applyLLMClientHeaders(req *http.Request, apiKey string) {
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "text/event-stream, application/json")
	req.Header.Set("User-Agent", ClientUserAgent())
	req.Header.Set("X-Title", "Koma")
	if apiKey != "" {
		req.Header.Set("Authorization", "Bearer "+apiKey)
	}
}

type chatMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

type chatCompletionReq struct {
	Model       string        `json:"model"`
	Messages    []chatMessage `json:"messages"`
	Stream      bool          `json:"stream"`
	Temperature *float64      `json:"temperature,omitempty"`
	MaxTokens   int           `json:"max_tokens,omitempty"`
}

type chatStreamChunk struct {
	Choices []struct {
		Delta struct {
			Content          string `json:"content"`
			ReasoningContent string `json:"reasoning_content"`
			Reasoning        string `json:"reasoning"`
		} `json:"delta"`
		Message struct {
			Content string `json:"content"`
		} `json:"message"`
		FinishReason string `json:"finish_reason"`
	} `json:"choices"`
	Error *struct {
		Message string `json:"message"`
	} `json:"error,omitempty"`
}

// chatCompletionsURL resolves the OpenAI-compatible /chat/completions endpoint.
func chatCompletionsURL(baseURL string) string {
	b := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	low := strings.ToLower(b)
	if strings.HasSuffix(low, "/chat/completions") {
		return b
	}
	if strings.HasSuffix(low, "/responses") {
		b = b[:len(b)-len("/responses")]
	}
	return b + "/chat/completions"
}

// responsesURL resolves the OpenAI Responses API /responses endpoint.
func responsesURL(baseURL string) string {
	b := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	low := strings.ToLower(b)
	if strings.HasSuffix(low, "/responses") {
		return b
	}
	if strings.HasSuffix(low, "/chat/completions") {
		b = b[:len(b)-len("/chat/completions")]
	}
	return b + "/responses"
}

type apiHTTPError struct {
	status int
	detail string
	msg    string
}

func (e apiHTTPError) Error() string { return e.msg }

func isReasoningModelWithoutTemp(model string) bool {
	m := strings.ToLower(strings.TrimSpace(model))
	if idx := strings.LastIndexByte(m, '/'); idx >= 0 {
		m = m[idx+1:]
	}
	for _, pref := range []string{"o1", "o3", "o4", "gpt-5", "deepseek-r1"} {
		if m == pref || strings.HasPrefix(m, pref+"-") || strings.HasPrefix(m, pref+".") {
			return true
		}
	}
	return false
}

func defaultTranslateTemperature(model string) *float64 {
	if isReasoningModelWithoutTemp(model) {
		return nil
	}
	v := 0.2
	return &v
}

func isTemperatureUnsupportedErr(err error) bool {
	var he apiHTTPError
	if !errors.As(err, &he) || he.status != http.StatusBadRequest {
		return false
	}
	return strings.Contains(strings.ToLower(he.detail), "temperature")
}

func streamLLMCompletion(
	ctx context.Context,
	cfg Config,
	systemPrompt, userPrompt string,
	maxTokens int,
	onReasoning func(),
	onDelta func(string),
) error {
	temp := defaultTranslateTemperature(cfg.Model)
	run := func(t *float64) error {
		if cfg.Provider == ProviderOpenAIResponses {
			return streamResponsesCompletion(ctx, cfg, systemPrompt, userPrompt, t, maxTokens, onReasoning, onDelta)
		}
		return streamChatCompletion(ctx, cfg, systemPrompt, userPrompt, t, maxTokens, onReasoning, onDelta)
	}
	err := run(temp)
	if err != nil && temp != nil && isTemperatureUnsupportedErr(err) && ctx.Err() == nil {
		// Retry once without temperature for custom-aliased reasoning models that reject temperature.
		return run(nil)
	}
	return err
}

// TranslateBlocksStream streams translations for numbered OCR reading blocks
// using a single full-page context request. Calls onUpdate as tokens arrive.
func TranslateBlocksStream(
	ctx context.Context,
	cfg Config,
	sources []string,
	target TargetLang,
	onUpdate func(StreamUpdate),
) (StreamUpdate, error) {
	if len(sources) == 0 {
		return StreamUpdate{Done: true}, errors.New("没有可翻译的文字")
	}
	r := cfg.Resolved()
	switch r.Provider {
	case ProviderMicrosoftFree:
		return translateMicrosoftBlocks(ctx, r, sources, target, onUpdate)
	case ProviderGoogleFree:
		return translateGoogleBlocks(ctx, r, sources, target, onUpdate)
	}
	if !r.IsConfigured() {
		return StreamUpdate{}, errors.New("请先在「设置 › 翻译」配置服务，或切换为微软翻译")
	}

	// Single-block fast path: simpler prompt, higher compliance on small local models.
	if len(sources) == 1 {
		out := StreamUpdate{Blocks: make([]string, 1)}
		full, err := TranslateTextStreamWithStatus(ctx, r, sources[0], target, func(thinking bool) {
			if thinking && onUpdate != nil {
				onUpdate(StreamUpdate{
					Blocks:   make([]string, 1),
					Thinking: true,
				})
			}
		}, func(partial string) {
			out.Blocks[0] = partial
			out.RawText = partial
			out.MatchedMarkers = true
			if onUpdate != nil {
				onUpdate(StreamUpdate{
					Blocks:         []string{partial},
					RawText:        partial,
					MatchedMarkers: true,
				})
			}
		})
		out.Blocks[0] = strings.TrimSpace(full)
		out.RawText = out.Blocks[0]
		out.MatchedMarkers = true
		out.Done = true
		if err == nil && onUpdate != nil {
			onUpdate(out)
		}
		return out, err
	}

	langMeta := MetaForTargetLang(target)

	var userPrompt strings.Builder
	runeBudget := MaxInputRunes
	for i, src := range sources {
		cleaned := strings.TrimSpace(src)
		if cleaned == "" {
			cleaned = "-"
		}
		if rs := []rune(cleaned); len(rs) > runeBudget {
			if runeBudget > 20 {
				cleaned = string(rs[:runeBudget]) + "…"
				runeBudget = 0
			} else {
				cleaned = ""
			}
		} else {
			runeBudget -= len(rs)
		}
		fmt.Fprintf(&userPrompt, "[[%d]]\n%s\n\n", i+1, cleaned)
	}

	sysPrompt := fmt.Sprintf(
		"You are a precision desktop UI and document translator. Translate each numbered block into %s.\n"+
			"Rules:\n"+
			"1. Output ONLY the translated blocks using the exact same markers [[1]], [[2]], ... in order.\n"+
			"2. Never merge, skip, or reorder markers; never add explanations, notes, or markdown code fences.\n"+
			"3. Keep code identifiers, URLs, file paths, keyboard shortcuts, version numbers, and brand names intact.\n"+
			"4. Keep short UI button/menu labels crisp and natural.",
		langMeta.PromptName,
	)

	parser := newBlockStreamParser(len(sources))
	var lastEmit time.Time
	thinkingSent := false
	gotOutput := false

	emit := func(done bool) StreamUpdate {
		snap := parser.Snapshot(done)
		if onUpdate != nil {
			onUpdate(snap)
		}
		return snap
	}

	onReasoning := func() {
		if gotOutput || thinkingSent {
			return
		}
		thinkingSent = true
		if onUpdate != nil {
			snap := parser.Snapshot(false)
			snap.Thinking = true
			onUpdate(snap)
		}
	}

	err := streamLLMCompletion(ctx, r, sysPrompt, userPrompt.String(), 0, onReasoning, func(delta string) {
		if delta == "" {
			return
		}
		gotOutput = true
		parser.Write(delta)
		now := time.Now()
		if now.Sub(lastEmit) >= 32*time.Millisecond {
			lastEmit = now
			emit(false)
		}
	})
	parser.Flush()
	final := parser.Snapshot(true)
	if err != nil {
		if onUpdate != nil {
			onUpdate(final)
		}
		return final, err
	}
	if strings.TrimSpace(final.EffectiveFullText()) == "" {
		return final, errors.New("接口返回为空，请检查模型名称或稍后重试")
	}
	if onUpdate != nil {
		onUpdate(final)
	}
	return final, nil
}

// TranslateTextStream translates a single selected phrase or sentence with SSE streaming.
func TranslateTextStream(
	ctx context.Context,
	cfg Config,
	text string,
	target TargetLang,
	onUpdate func(partial string),
) (string, error) {
	return TranslateTextStreamWithStatus(ctx, cfg, text, target, nil, onUpdate)
}

// TranslateTextStreamWithStatus behaves like TranslateTextStream and also notifies
// onThinking(true) when a reasoning model streams thinking tokens prior to output text.
func TranslateTextStreamWithStatus(
	ctx context.Context,
	cfg Config,
	text string,
	target TargetLang,
	onThinking func(thinking bool),
	onUpdate func(partial string),
) (string, error) {
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return "", errors.New("没有可翻译的文字")
	}
	r := cfg.Resolved()
	switch r.Provider {
	case ProviderMicrosoftFree:
		return translateMicrosoftText(ctx, r, trimmed, target, onUpdate)
	case ProviderGoogleFree:
		return translateGoogleText(ctx, r, trimmed, target, onUpdate)
	}
	if !r.IsConfigured() {
		return "", errors.New("请先在「设置 › 翻译」配置服务，或切换为微软翻译")
	}
	if rs := []rune(trimmed); len(rs) > MaxInputRunes {
		trimmed = string(rs[:MaxInputRunes]) + "…"
	}

	langMeta := MetaForTargetLang(target)
	sysPrompt := fmt.Sprintf(
		"You are a precision translator. Translate the user's text into %s.\n"+
			"Output ONLY the translation with no preamble, quotes, notes, or markdown fences. Keep code identifiers, URLs, and product names intact.",
		langMeta.PromptName,
	)

	var sb strings.Builder
	var lastEmit time.Time
	thinkingSent := false
	gotOutput := false
	onReasoning := func() {
		if gotOutput || thinkingSent {
			return
		}
		thinkingSent = true
		if onThinking != nil {
			onThinking(true)
		}
	}
	err := streamLLMCompletion(ctx, r, sysPrompt, trimmed, 0, onReasoning, func(delta string) {
		if delta == "" {
			return
		}
		if !gotOutput {
			gotOutput = true
			if thinkingSent && onThinking != nil {
				onThinking(false)
			}
		}
		sb.WriteString(delta)
		now := time.Now()
		if onUpdate != nil && now.Sub(lastEmit) >= 32*time.Millisecond {
			lastEmit = now
			onUpdate(strings.TrimSpace(stripOuterCodeFence(sb.String())))
		}
	})
	res := strings.TrimSpace(stripOuterCodeFence(sb.String()))
	if err != nil {
		return res, err
	}
	if res == "" {
		return "", errors.New("接口返回为空，请检查模型名称或稍后重试")
	}
	if onUpdate != nil {
		onUpdate(res)
	}
	return res, nil
}

// TestConnection verifies endpoint reachability, credentials, and model availability.
func TestConnection(ctx context.Context, cfg Config) (time.Duration, error) {
	r := cfg.Resolved()
	switch r.Provider {
	case ProviderMicrosoftFree:
		return testMicrosoftConnection(ctx, r)
	case ProviderGoogleFree:
		return testGoogleConnection(ctx, r)
	}
	if !r.IsConfigured() {
		return 0, errors.New("请先填写接口地址、模型名称及 API Key")
	}
	t0 := time.Now()
	var got strings.Builder
	// Omit max_tokens (0) so reasoning/thinking models (e.g. hy4.1-flash, o4-mini,
	// gemini-2.5-flash, qwen3) are not truncated during reasoning before emitting "OK".
	err := streamLLMCompletion(ctx, r, "Reply with OK.", "ping", 0, nil, func(delta string) {
		got.WriteString(delta)
	})
	elapsed := time.Since(t0)
	if err != nil {
		return elapsed, err
	}
	if strings.TrimSpace(got.String()) == "" {
		return elapsed, errors.New("接口返回为空，请检查模型名称是否正确")
	}
	return elapsed, nil
}

type responsesReq struct {
	Model           string   `json:"model"`
	Instructions    string   `json:"instructions,omitempty"`
	Input           string   `json:"input"`
	Stream          bool     `json:"stream"`
	Temperature     *float64 `json:"temperature,omitempty"`
	MaxOutputTokens int      `json:"max_output_tokens,omitempty"`
}

type responsesPayload struct {
	Status     string `json:"status"`
	OutputText string `json:"output_text"`
	Error      *struct {
		Message string `json:"message"`
	} `json:"error,omitempty"`
	Output []struct {
		Type    string `json:"type"`
		Role    string `json:"role"`
		Content []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"content"`
	} `json:"output"`
}

type responsesStreamEvent struct {
	Type    string          `json:"type"`
	Delta   json.RawMessage `json:"delta"`
	Text    string          `json:"text"`
	Message string          `json:"message"`
	Item    *struct {
		Type string `json:"type"`
	} `json:"item,omitempty"`
	Error *struct {
		Message string `json:"message"`
	} `json:"error,omitempty"`
	Response *responsesPayload `json:"response,omitempty"`
}

func extractResponsesDelta(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var s string
	if err := json.Unmarshal(raw, &s); err == nil {
		return s
	}
	var obj struct {
		Text string `json:"text"`
	}
	if err := json.Unmarshal(raw, &obj); err == nil {
		return obj.Text
	}
	return ""
}

func extractResponsesPayloadText(p *responsesPayload) string {
	if p == nil {
		return ""
	}
	if p.OutputText != "" {
		return p.OutputText
	}
	var sb strings.Builder
	for _, item := range p.Output {
		for _, c := range item.Content {
			if c.Text != "" && (c.Type == "" || c.Type == "output_text" || c.Type == "text") {
				sb.WriteString(c.Text)
			}
		}
	}
	return sb.String()
}

func streamResponsesCompletion(
	ctx context.Context,
	cfg Config,
	systemPrompt, userPrompt string,
	temperature *float64,
	maxTokens int,
	onReasoning func(),
	onDelta func(string),
) error {
	endpoint := responsesURL(cfg.BaseURL)
	payload := responsesReq{
		Model:           cfg.Model,
		Instructions:    systemPrompt,
		Input:           userPrompt,
		Stream:          true,
		Temperature:     temperature,
		MaxOutputTokens: maxTokens,
	}
	bodyBytes, err := json.Marshal(payload)
	if err != nil {
		return err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(bodyBytes))
	if err != nil {
		return fmt.Errorf("无效的接口地址：%w", err)
	}
	applyLLMClientHeaders(req, cfg.APIKey)

	resp, err := sharedHTTPClient.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if cfg.IsLocal() {
			return errors.New("无法连接本地模型服务，请检查服务地址与端口是否已启动")
		}
		return fmt.Errorf("网络请求失败：%s", summarizeNetErr(err))
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		errBody, _ := io.ReadAll(io.LimitReader(resp.Body, 16<<10))
		return friendlyHTTPError(resp.StatusCode, errBody)
	}

	// Non-streaming JSON fallback for gateways that ignore stream:true.
	ct := strings.ToLower(resp.Header.Get("Content-Type"))
	if strings.Contains(ct, "application/json") && !strings.Contains(ct, "event-stream") {
		raw, readErr := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
		if readErr != nil {
			return readErr
		}
		var single responsesPayload
		if err := json.Unmarshal(raw, &single); err != nil {
			return fmt.Errorf("解析翻译响应失败：%w", err)
		}
		if single.Error != nil && single.Error.Message != "" {
			return errors.New(single.Error.Message)
		}
		if txt := extractResponsesPayloadText(&single); txt != "" && onDelta != nil {
			onDelta(txt)
		}
		return nil
	}

	scanner := bufio.NewScanner(resp.Body)
	scanner.Buffer(make([]byte, 0, 16<<10), 1<<20)
	currentEvent := ""
	emittedAny := false
	for scanner.Scan() {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			currentEvent = ""
			continue
		}
		if strings.HasPrefix(line, ":") {
			continue
		}
		if strings.HasPrefix(line, "event:") {
			currentEvent = strings.TrimSpace(strings.TrimPrefix(line, "event:"))
			continue
		}
		if !strings.HasPrefix(line, "data:") {
			continue
		}
		data := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
		if data == "" {
			continue
		}
		if data == "[DONE]" {
			break
		}
		var ev responsesStreamEvent
		if err := json.Unmarshal([]byte(data), &ev); err != nil {
			continue
		}
		evType := ev.Type
		if evType == "" {
			evType = currentEvent
		}
		switch evType {
		case "response.reasoning_summary_text.delta", "response.reasoning_text.delta", "response.reasoning_summary_part.added":
			if onReasoning != nil {
				onReasoning()
			}
		case "response.output_item.added":
			if ev.Item != nil && ev.Item.Type == "reasoning" && onReasoning != nil {
				onReasoning()
			}
		case "response.output_text.delta":
			if d := extractResponsesDelta(ev.Delta); d != "" {
				emittedAny = true
				if onDelta != nil {
					onDelta(d)
				}
			}
		case "response.output_text.done":
			if !emittedAny && ev.Text != "" {
				emittedAny = true
				if onDelta != nil {
					onDelta(ev.Text)
				}
			}
		case "response.completed", "response.incomplete":
			if ev.Response != nil && ev.Response.Error != nil && ev.Response.Error.Message != "" {
				return errors.New(ev.Response.Error.Message)
			}
			if !emittedAny && ev.Response != nil {
				if txt := extractResponsesPayloadText(ev.Response); txt != "" {
					emittedAny = true
					if onDelta != nil {
						onDelta(txt)
					}
				}
			}
			return nil
		case "response.failed", "error":
			if ev.Error != nil && ev.Error.Message != "" {
				return errors.New(ev.Error.Message)
			}
			if ev.Response != nil && ev.Response.Error != nil && ev.Response.Error.Message != "" {
				return errors.New(ev.Response.Error.Message)
			}
			if ev.Message != "" {
				return errors.New(ev.Message)
			}
			return errors.New("翻译接口返回错误")
		default:
			if ev.Error != nil && ev.Error.Message != "" {
				return errors.New(ev.Error.Message)
			}
		}
	}
	if err := scanner.Err(); err != nil && !errors.Is(err, io.EOF) {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return fmt.Errorf("翻译传输中断：%w", err)
	}
	return nil
}

func streamChatCompletion(
	ctx context.Context,
	cfg Config,
	systemPrompt, userPrompt string,
	temperature *float64,
	maxTokens int,
	onReasoning func(),
	onDelta func(string),
) error {
	endpoint := chatCompletionsURL(cfg.BaseURL)
	payload := chatCompletionReq{
		Model: cfg.Model,
		Messages: []chatMessage{
			{Role: "system", Content: systemPrompt},
			{Role: "user", Content: userPrompt},
		},
		Stream:      true,
		Temperature: temperature,
		MaxTokens:   maxTokens,
	}
	bodyBytes, err := json.Marshal(payload)
	if err != nil {
		return err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(bodyBytes))
	if err != nil {
		return fmt.Errorf("无效的接口地址：%w", err)
	}
	applyLLMClientHeaders(req, cfg.APIKey)

	resp, err := sharedHTTPClient.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if cfg.IsLocal() {
			return errors.New("无法连接本地模型服务，请检查服务地址与端口是否已启动")
		}
		return fmt.Errorf("网络请求失败：%s", summarizeNetErr(err))
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		errBody, _ := io.ReadAll(io.LimitReader(resp.Body, 16<<10))
		return friendlyHTTPError(resp.StatusCode, errBody)
	}

	// Non-streaming JSON fallback for gateways that ignore stream:true.
	ct := strings.ToLower(resp.Header.Get("Content-Type"))
	if strings.Contains(ct, "application/json") && !strings.Contains(ct, "event-stream") {
		raw, readErr := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
		if readErr != nil {
			return readErr
		}
		var single chatStreamChunk
		if err := json.Unmarshal(raw, &single); err != nil {
			return fmt.Errorf("解析翻译响应失败：%w", err)
		}
		if single.Error != nil && single.Error.Message != "" {
			return errors.New(single.Error.Message)
		}
		if len(single.Choices) > 0 {
			content := single.Choices[0].Message.Content
			if content == "" {
				content = single.Choices[0].Delta.Content
			}
			if content != "" && onDelta != nil {
				onDelta(content)
			}
		}
		return nil
	}

	scanner := bufio.NewScanner(resp.Body)
	scanner.Buffer(make([]byte, 0, 16<<10), 1<<20)
	for scanner.Scan() {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, ":") {
			continue
		}
		if !strings.HasPrefix(line, "data:") {
			continue
		}
		data := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
		if data == "" {
			continue
		}
		if data == "[DONE]" {
			break
		}
		var chunk chatStreamChunk
		if err := json.Unmarshal([]byte(data), &chunk); err != nil {
			continue
		}
		if chunk.Error != nil && chunk.Error.Message != "" {
			return errors.New(chunk.Error.Message)
		}
		if len(chunk.Choices) == 0 {
			continue
		}
		delta := chunk.Choices[0].Delta.Content
		if delta == "" {
			delta = chunk.Choices[0].Message.Content
		}
		if delta == "" && (chunk.Choices[0].Delta.ReasoningContent != "" || chunk.Choices[0].Delta.Reasoning != "") {
			if onReasoning != nil {
				onReasoning()
			}
			continue
		}
		if delta != "" && onDelta != nil {
			onDelta(delta)
		}
	}
	if err := scanner.Err(); err != nil && !errors.Is(err, io.EOF) {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return fmt.Errorf("翻译传输中断：%w", err)
	}
	return nil
}

func summarizeNetErr(err error) string {
	msg := err.Error()
	if strings.Contains(strings.ToLower(msg), "timeout") {
		return "请求超时，请检查网络或代理设置"
	}
	if strings.Contains(strings.ToLower(msg), "connection refused") {
		return "连接被拒绝，请检查接口地址与端口"
	}
	if rs := []rune(msg); len(rs) > 120 {
		msg = string(rs[:119]) + "…"
	}
	return msg
}

func friendlyHTTPError(status int, body []byte) error {
	detail := extractAPIErrorMessage(body)
	switch status {
	case http.StatusUnauthorized:
		return apiHTTPError{status: status, detail: detail, msg: "API Key 无效或已过期（401），请前往设置检查"}
	case http.StatusForbidden:
		if detail != "" {
			return apiHTTPError{status: status, detail: detail, msg: fmt.Sprintf("无访问权限（403）：%s", detail)}
		}
		return apiHTTPError{status: status, detail: detail, msg: "无访问权限或余额不足（403）"}
	case http.StatusNotFound:
		return apiHTTPError{status: status, detail: detail, msg: "接口地址或模型名称不存在（404），请检查接口地址与模型名称"}
	case http.StatusTooManyRequests:
		return apiHTTPError{status: status, detail: detail, msg: "请求过于频繁或额度不足（429），请稍后重试"}
	default:
		if detail != "" {
			return apiHTTPError{status: status, detail: detail, msg: fmt.Sprintf("服务返回错误（%d）：%s", status, detail)}
		}
		return apiHTTPError{status: status, detail: detail, msg: fmt.Sprintf("服务返回错误（HTTP %d）", status)}
	}
}

func extractAPIErrorMessage(body []byte) string {
	var wrap struct {
		Error struct {
			Message string `json:"message"`
		} `json:"error"`
		Message string `json:"message"`
	}
	if err := json.Unmarshal(body, &wrap); err == nil {
		msg := strings.TrimSpace(wrap.Error.Message)
		if msg == "" {
			msg = strings.TrimSpace(wrap.Message)
		}
		if len([]rune(msg)) > 96 {
			msg = string([]rune(msg)[:95]) + "…"
		}
		return msg
	}
	return ""
}

func stripOuterCodeFence(s string) string {
	t := strings.TrimSpace(s)
	if !strings.HasPrefix(t, "```") {
		return s
	}
	if nl := strings.IndexByte(t, '\n'); nl >= 0 {
		t = t[nl+1:]
	}
	t = strings.TrimSuffix(strings.TrimSpace(t), "```")
	return strings.TrimSpace(t)
}

// blockStreamParser incrementally routes streamed tokens prefixed with [[N]]
// markers into fixed block slots, safely handling markers split across SSE chunks.
type blockStreamParser struct {
	blocks     []strings.Builder
	raw        strings.Builder
	pending    string
	activeIdx  int
	matchedAny bool
}

func newBlockStreamParser(count int) *blockStreamParser {
	return &blockStreamParser{
		blocks:    make([]strings.Builder, count),
		activeIdx: -1,
	}
}

func (p *blockStreamParser) Write(delta string) {
	p.raw.WriteString(delta)
	p.pending += delta
	p.consume(false)
}

func (p *blockStreamParser) Flush() {
	p.consume(true)
	// Strip a trailing standalone markdown code fence from the final block if the model
	// wrapped its [[1]]...[[N]] response inside ```...```.
	if p.matchedAny && strings.HasPrefix(strings.TrimSpace(p.raw.String()), "```") {
		for i := len(p.blocks) - 1; i >= 0; i-- {
			txt := strings.TrimSpace(p.blocks[i].String())
			if txt == "" {
				continue
			}
			if cleaned, ok := trimTrailingFence(txt); ok {
				p.blocks[i].Reset()
				p.blocks[i].WriteString(cleaned)
			}
			break
		}
	}
}

func trimTrailingFence(s string) (string, bool) {
	if !strings.HasSuffix(s, "```") {
		return s, false
	}
	trimmed := strings.TrimSpace(strings.TrimSuffix(s, "```"))
	return trimmed, true
}

func (p *blockStreamParser) consume(eof bool) {
	for len(p.pending) > 0 {
		idx := strings.IndexByte(p.pending, '[')
		if idx < 0 {
			p.appendActive(p.pending)
			p.pending = ""
			return
		}
		if idx > 0 {
			p.appendActive(p.pending[:idx])
			p.pending = p.pending[idx:]
		}

		// p.pending starts with '[': inspect if it is a [[N]] marker or an incomplete prefix.
		consumed, blockNum, needMore := matchBlockMarkerPrefix(p.pending, len(p.blocks))
		if needMore && !eof {
			return
		}
		// Require strictly monotonic forward block progression so literal [[1]] citations
		// inside later blocks never jump backwards and corrupt earlier translations.
		if consumed > 0 && blockNum >= 1 && blockNum <= len(p.blocks) && blockNum-1 > p.activeIdx {
			p.activeIdx = blockNum - 1
			p.matchedAny = true
			p.pending = p.pending[consumed:]
			continue
		}

		// Not a block marker: emit the literal '[' and advance.
		p.appendActive("[")
		p.pending = p.pending[1:]
	}
}

func (p *blockStreamParser) appendActive(s string) {
	if p.activeIdx < 0 || p.activeIdx >= len(p.blocks) || s == "" {
		return
	}
	b := &p.blocks[p.activeIdx]
	if b.Len() == 0 {
		s = strings.TrimLeft(s, " \t\r\n")
		if s == "" {
			return
		}
	}
	b.WriteString(s)
}

func (p *blockStreamParser) Snapshot(done bool) StreamUpdate {
	out := make([]string, len(p.blocks))
	for i := range p.blocks {
		out[i] = strings.TrimSpace(p.blocks[i].String())
	}
	return StreamUpdate{
		Blocks:         out,
		RawText:        p.raw.String(),
		MatchedMarkers: p.matchedAny,
		Done:           done,
	}
}

// matchBlockMarkerPrefix matches "[[<1..maxBlock>]]" (plus optional immediate spaces/newline)
// at the start of s. Returns needMore=true when s could still complete into a valid marker.
func matchBlockMarkerPrefix(s string, maxBlock int) (consumed int, blockNum int, needMore bool) {
	if len(s) == 0 || s[0] != '[' {
		return 0, 0, false
	}
	if len(s) == 1 {
		return 0, 0, true
	}
	if s[1] != '[' {
		return 0, 0, false
	}
	i := 2
	for i < len(s) && s[i] >= '0' && s[i] <= '9' && i-2 < 3 {
		i++
	}
	if i == 2 {
		if len(s) == 2 {
			return 0, 0, true
		}
		return 0, 0, false
	}
	if i == len(s) {
		return 0, 0, true
	}
	if s[i] != ']' {
		return 0, 0, false
	}
	if i+1 == len(s) {
		return 0, 0, true
	}
	if s[i+1] != ']' {
		return 0, 0, false
	}
	n, err := strconv.Atoi(s[2:i])
	if err != nil || n < 1 || n > maxBlock {
		return 0, 0, false
	}
	end := i + 2
	// Skip single trailing colon/space/newline immediately following [[N]].
	if end < len(s) && (s[end] == ':' || s[end] == ' ') {
		end++
	}
	for end < len(s) && (s[end] == ' ' || s[end] == '\t' || s[end] == '\r' || s[end] == '\n') {
		end++
	}
	return end, n, false
}
