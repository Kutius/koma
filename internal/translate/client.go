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
	"net/url"
	"slices"
	"strconv"
	"strings"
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

type chatMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

type chatCompletionReq struct {
	Model       string        `json:"model"`
	Messages    []chatMessage `json:"messages"`
	Stream      bool          `json:"stream"`
	Temperature float64       `json:"temperature"`
	MaxTokens   int           `json:"max_tokens,omitempty"`
}

type chatStreamChunk struct {
	Choices []struct {
		Delta struct {
			Content string `json:"content"`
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

// chatCompletionsURL resolves the OpenAI-compatible chat/completions endpoint.
func chatCompletionsURL(baseURL string) string {
	b := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if strings.HasSuffix(strings.ToLower(b), "/chat/completions") {
		return b
	}
	return b + "/chat/completions"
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
	if r.Provider == ProviderGoogleFree {
		return translateGoogleBlocks(ctx, r, sources, target, onUpdate)
	}
	if !r.IsConfigured() {
		return StreamUpdate{}, errors.New("请先在「设置 › 翻译」配置模型，或改用免费 Google 翻译")
	}

	// Single-block fast path: simpler prompt, higher compliance on small local models.
	if len(sources) == 1 {
		out := StreamUpdate{Blocks: make([]string, 1)}
		full, err := TranslateTextStream(ctx, r, sources[0], target, func(partial string) {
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

	emit := func(done bool) StreamUpdate {
		snap := parser.Snapshot(done)
		if onUpdate != nil {
			onUpdate(snap)
		}
		return snap
	}

	err := streamChatCompletion(ctx, r, sysPrompt, userPrompt.String(), 0, func(delta string) {
		if delta == "" {
			return
		}
		parser.Write(delta)
		now := time.Now()
		if now.Sub(lastEmit) >= 32*time.Millisecond {
			lastEmit = now
			emit(false)
		}
	})
	parser.Flush()
	final := emit(true)
	if err != nil {
		return final, err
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
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return "", errors.New("没有可翻译的文字")
	}
	r := cfg.Resolved()
	if r.Provider == ProviderGoogleFree {
		return translateGoogleText(ctx, r, trimmed, target, onUpdate)
	}
	if !r.IsConfigured() {
		return "", errors.New("请先在「设置 › 翻译」配置模型，或改用免费 Google 翻译")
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
	err := streamChatCompletion(ctx, r, sysPrompt, trimmed, 0, func(delta string) {
		if delta == "" {
			return
		}
		sb.WriteString(delta)
		now := time.Now()
		if onUpdate != nil && now.Sub(lastEmit) >= 32*time.Millisecond {
			lastEmit = now
			onUpdate(strings.TrimSpace(stripOuterCodeFence(sb.String())))
		}
	})
	res := strings.TrimSpace(stripOuterCodeFence(sb.String()))
	if err == nil && onUpdate != nil {
		onUpdate(res)
	}
	return res, err
}

// TestConnection verifies endpoint reachability, credentials, and model availability.
func TestConnection(ctx context.Context, cfg Config) (time.Duration, error) {
	r := cfg.Resolved()
	if r.Provider == ProviderGoogleFree {
		return testGoogleConnection(ctx, r)
	}
	if !r.IsConfigured() {
		return 0, errors.New("请先填写接口地址、模型名称及 API Key")
	}
	t0 := time.Now()
	var got strings.Builder
	err := streamChatCompletion(ctx, r, "Reply with OK.", "ping", 16, func(delta string) {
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

// DetectLocalOllama probes a local Ollama daemon's /api/tags endpoint and returns
// installed model names sorted with strong general/translation models first.
func DetectLocalOllama(ctx context.Context, baseURL string) ([]string, error) {
	root := ollamaRootURL(baseURL)
	probeCtx, cancel := context.WithTimeout(ctx, 1200*time.Millisecond)
	defer cancel()

	req, err := http.NewRequestWithContext(probeCtx, http.MethodGet, root+"/api/tags", nil)
	if err != nil {
		return nil, err
	}
	resp, err := sharedHTTPClient.Do(req)
	if err != nil {
		return nil, errors.New("未检测到正在运行的本地 Ollama（请确认 Ollama 已启动）")
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("本地 Ollama 返回状态 %d", resp.StatusCode)
	}
	var payload struct {
		Models []struct {
			Name string `json:"name"`
		} `json:"models"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&payload); err != nil {
		return nil, fmt.Errorf("解析 Ollama 模型列表失败：%w", err)
	}
	models := make([]string, 0, len(payload.Models))
	for _, m := range payload.Models {
		if name := strings.TrimSpace(m.Name); name != "" {
			models = append(models, name)
		}
	}
	if len(models) == 0 {
		return nil, errors.New("已连接本机 Ollama，但尚未拉取任何模型（可运行 ollama pull qwen2.5:7b）")
	}
	slices.SortFunc(models, func(a, b string) int {
		pa, pb := ollamaModelPriority(a), ollamaModelPriority(b)
		if pa != pb {
			if pa > pb {
				return -1
			}
			return 1
		}
		return strings.Compare(a, b)
	})
	return models, nil
}

func ollamaRootURL(baseURL string) string {
	raw := strings.TrimSpace(baseURL)
	if raw == "" {
		return "http://localhost:11434"
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme == "" || u.Host == "" {
		return "http://localhost:11434"
	}
	return u.Scheme + "://" + u.Host
}

func ollamaModelPriority(name string) int {
	l := strings.ToLower(name)
	switch {
	case strings.Contains(l, "embed") || strings.Contains(l, "bge") || strings.Contains(l, "nomic"):
		return -10 // never pick embedding models as translator
	case strings.Contains(l, "qwen3") || strings.Contains(l, "qwen2.5"):
		return 100
	case strings.Contains(l, "qwen"):
		return 90
	case strings.Contains(l, "deepseek"):
		return 85
	case strings.Contains(l, "gemma"):
		return 75
	case strings.Contains(l, "llama"):
		return 70
	default:
		return 50
	}
}

func streamChatCompletion(
	ctx context.Context,
	cfg Config,
	systemPrompt, userPrompt string,
	maxTokens int,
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
		Temperature: 0.2,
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
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "text/event-stream, application/json")
	if cfg.APIKey != "" {
		req.Header.Set("Authorization", "Bearer "+cfg.APIKey)
	}
	if cfg.Provider == ProviderOpenRouter {
		req.Header.Set("X-Title", "Koma")
	}

	resp, err := sharedHTTPClient.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if cfg.IsLocal() {
			return errors.New("无法连接本地模型服务，请检查 Ollama 是否已启动")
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
		if delta != "" && onDelta != nil {
			onDelta(delta)
		}
	}
	if err := scanner.Err(); err != nil && !errors.Is(err, io.EOF) {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return fmt.Errorf("读取流式翻译中断：%w", err)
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
	if len(msg) > 120 {
		msg = msg[:120] + "…"
	}
	return msg
}

func friendlyHTTPError(status int, body []byte) error {
	detail := extractAPIErrorMessage(body)
	switch status {
	case http.StatusUnauthorized:
		return errors.New("API Key 无效或已过期（401），请前往设置检查")
	case http.StatusForbidden:
		if detail != "" {
			return fmt.Errorf("无访问权限（403）：%s", detail)
		}
		return errors.New("无访问权限或余额不足（403）")
	case http.StatusNotFound:
		return errors.New("接口地址或模型名称不存在（404），请检查 Base URL 与模型名")
	case http.StatusTooManyRequests:
		return errors.New("请求过于频繁或额度不足（429），请稍后重试")
	default:
		if detail != "" {
			return fmt.Errorf("服务返回错误（%d）：%s", status, detail)
		}
		return fmt.Errorf("服务返回错误（HTTP %d）", status)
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
		if consumed > 0 && blockNum >= 1 && blockNum <= len(p.blocks) {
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
