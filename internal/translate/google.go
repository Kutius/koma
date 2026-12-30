package translate

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

const (
	googleMaxChunkBlocks = 10
	googleMaxChunkRunes  = 2200
	googleMaxConcurrency = 3
	googleUserAgent      = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/134.0.0.0 Safari/537.36"
)

func googleBaseURL(cfg Config) string {
	b := strings.TrimRight(strings.TrimSpace(cfg.BaseURL), "/")
	if b == "" {
		b = MetaForProvider(ProviderGoogleFree).DefaultBaseURL
	}
	// Accept users pasting a full endpoint path as well as a clean origin.
	for _, suf := range []string{"/translate_a/t", "/translate_a/single"} {
		if strings.HasSuffix(strings.ToLower(b), suf) {
			b = b[:len(b)-len(suf)]
			break
		}
	}
	return strings.TrimRight(b, "/")
}

func googleTargetCode(lang TargetLang) string {
	switch NormalizeTargetLang(string(lang)) {
	case LangEN:
		return "en"
	case LangJA:
		return "ja"
	case LangKO:
		return "ko"
	case LangZHTW:
		return "zh-TW"
	default:
		return "zh-CN"
	}
}

// translateGoogleBlocks translates numbered OCR blocks via Google Translate's free
// batch endpoint (/translate_a/t), chunking large pages so blocks stream into the UI
// progressively while keeping exact 1-to-1 block alignment.
func translateGoogleBlocks(
	ctx context.Context,
	cfg Config,
	sources []string,
	target TargetLang,
	onUpdate func(StreamUpdate),
) (StreamUpdate, error) {
	if len(sources) == 0 {
		return StreamUpdate{Done: true}, errors.New("没有可翻译的文字")
	}

	// Trim inputs cleanly within the overall MaxInputRunes budget.
	prepared := make([]string, len(sources))
	budget := MaxInputRunes
	for i, raw := range sources {
		s := strings.TrimSpace(raw)
		if s == "" {
			continue
		}
		rs := []rune(s)
		if len(rs) > budget {
			if budget > 20 {
				s = string(rs[:budget]) + "…"
				budget = 0
			} else {
				s = ""
			}
		} else {
			budget -= len(rs)
		}
		prepared[i] = s
	}

	blocks := make([]string, len(sources))
	buildUpdate := func(done bool) StreamUpdate {
		cp := make([]string, len(blocks))
		copy(cp, blocks)
		u := StreamUpdate{
			Blocks:         cp,
			MatchedMarkers: true,
			Done:           done,
		}
		u.RawText = u.EffectiveFullText()
		return u
	}

	// Partition non-empty block indices into compact chunks for fast progressive updates.
	type chunk struct {
		indices []int
		texts   []string
	}
	var chunks []chunk
	var cur chunk
	curRunes := 0
	flushChunk := func() {
		if len(cur.indices) > 0 {
			chunks = append(chunks, cur)
			cur = chunk{}
			curRunes = 0
		}
	}
	for i, txt := range prepared {
		if txt == "" {
			continue
		}
		n := len([]rune(txt))
		if len(cur.indices) >= googleMaxChunkBlocks || (len(cur.indices) > 0 && curRunes+n > googleMaxChunkRunes) {
			flushChunk()
		}
		cur.indices = append(cur.indices, i)
		cur.texts = append(cur.texts, txt)
		curRunes += n
	}
	flushChunk()

	if len(chunks) == 0 {
		return StreamUpdate{Blocks: blocks, MatchedMarkers: true, Done: true}, errors.New("没有可翻译的文字")
	}

	base := googleBaseURL(cfg)
	tl := googleTargetCode(target)

	// Run up to googleMaxConcurrency chunk requests concurrently while preserving
	// exact 1-to-1 block alignment and emitting progressive updates as chunks finish.
	chunkCtx, cancelChunks := context.WithCancel(ctx)
	defer cancelChunks()

	var (
		mu       sync.Mutex
		wg       sync.WaitGroup
		firstErr error
		doneCnt  int
		sem      = make(chan struct{}, googleMaxConcurrency)
	)

	for _, ch := range chunks {
		ch := ch
		wg.Add(1)
		go func() {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
				defer func() { <-sem }()
			case <-chunkCtx.Done():
				return
			}

			translated, err := requestGoogleBatchExact(chunkCtx, base, tl, ch.texts)
			mu.Lock()
			if err != nil {
				if firstErr == nil {
					firstErr = err
					cancelChunks()
				}
				mu.Unlock()
				return
			}
			for k, idx := range ch.indices {
				if k < len(translated) {
					blocks[idx] = strings.TrimSpace(translated[k])
				}
			}
			doneCnt++
			isLast := doneCnt == len(chunks)
			snap := buildUpdate(isLast)
			mu.Unlock()

			if onUpdate != nil {
				onUpdate(snap)
			}
		}()
	}

	wg.Wait()
	if firstErr != nil {
		return buildUpdate(true), firstErr
	}
	if ctx.Err() != nil {
		return buildUpdate(true), ctx.Err()
	}
	return buildUpdate(true), nil
}

// requestGoogleBatchExact guarantees len(result) == len(texts) with exact 1-to-1
// block alignment. If /translate_a/t drops/merges entries or rejects a batch, it
// splits the batch cleanly and falls back to /translate_a/single for single items.
func requestGoogleBatchExact(ctx context.Context, baseURL, tl string, texts []string) ([]string, error) {
	if len(texts) == 0 {
		return nil, nil
	}
	res, err := requestGoogleBatch(ctx, baseURL, tl, texts)
	if err == nil && len(res) == len(texts) {
		return res, nil
	}
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if len(texts) == 1 {
		if single, err2 := requestGoogleSingle(ctx, baseURL, tl, texts[0]); err2 == nil {
			return []string{single}, nil
		}
		if err != nil {
			return nil, err
		}
		return []string{texts[0]}, nil
	}
	// Count mismatch or partial batch error: bisect so misaligned items can never shift neighbors.
	mid := len(texts) / 2
	left, errL := requestGoogleBatchExact(ctx, baseURL, tl, texts[:mid])
	if errL != nil {
		return nil, errL
	}
	right, errR := requestGoogleBatchExact(ctx, baseURL, tl, texts[mid:])
	if errR != nil {
		return nil, errR
	}
	return append(left, right...), nil
}

func translateGoogleText(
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
	if rs := []rune(trimmed); len(rs) > MaxInputRunes {
		trimmed = string(rs[:MaxInputRunes]) + "…"
	}

	base := googleBaseURL(cfg)
	tl := googleTargetCode(target)
	batch, err := requestGoogleBatch(ctx, base, tl, []string{trimmed})
	var res string
	if err == nil && len(batch) > 0 && strings.TrimSpace(batch[0]) != "" {
		res = strings.TrimSpace(batch[0])
	} else if ctx.Err() == nil {
		// Fall back cleanly to /translate_a/single.
		single, err2 := requestGoogleSingle(ctx, base, tl, trimmed)
		if err2 != nil {
			if err != nil {
				return "", err
			}
			return "", err2
		}
		res = strings.TrimSpace(single)
	} else {
		return "", ctx.Err()
	}

	if onUpdate != nil {
		onUpdate(res)
	}
	return res, nil
}

func testGoogleConnection(ctx context.Context, cfg Config) (time.Duration, error) {
	t0 := time.Now()
	res, err := translateGoogleText(ctx, cfg, "Hello", LangZHCN, nil)
	elapsed := time.Since(t0)
	if err != nil {
		return elapsed, err
	}
	if strings.TrimSpace(res) == "" {
		return elapsed, errors.New("Google 翻译返回为空，请检查网络或代理设置")
	}
	return elapsed, nil
}

func requestGoogleBatch(ctx context.Context, baseURL, tl string, texts []string) ([]string, error) {
	endpoint := fmt.Sprintf("%s/translate_a/t?client=gtx&sl=auto&tl=%s", baseURL, url.QueryEscape(tl))
	form := url.Values{}
	for _, t := range texts {
		form.Add("q", t)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return nil, fmt.Errorf("无效的翻译接口地址：%w", err)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded; charset=utf-8")
	req.Header.Set("User-Agent", googleUserAgent)
	req.Header.Set("Accept", "application/json, text/plain, */*")

	resp, err := sharedHTTPClient.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, friendlyGoogleNetError(err)
	}
	defer resp.Body.Close()

	body, readErr := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	if readErr != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, fmt.Errorf("读取 Google 翻译响应失败：%w", readErr)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, friendlyGoogleHTTPError(resp.StatusCode)
	}

	parsed, err := parseGoogleBatchResponse(body, len(texts))
	if err != nil {
		return nil, err
	}
	return parsed, nil
}

func requestGoogleSingle(ctx context.Context, baseURL, tl, text string) (string, error) {
	endpoint := fmt.Sprintf("%s/translate_a/single?client=gtx&sl=auto&tl=%s&dt=t", baseURL, url.QueryEscape(tl))
	form := url.Values{}
	form.Set("q", text)

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return "", fmt.Errorf("无效的翻译接口地址：%w", err)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded; charset=utf-8")
	req.Header.Set("User-Agent", googleUserAgent)
	req.Header.Set("Accept", "application/json, text/plain, */*")

	resp, err := sharedHTTPClient.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		return "", friendlyGoogleNetError(err)
	}
	defer resp.Body.Close()

	body, readErr := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	if readErr != nil {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		return "", fmt.Errorf("读取 Google 翻译响应失败：%w", readErr)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", friendlyGoogleHTTPError(resp.StatusCode)
	}

	return parseGoogleSingleResponse(body)
}

// parseGoogleBatchResponse parses all known JSON shapes returned by /translate_a/t:
//   - [["译文1","en"], ["译文2","en"], ...] (standard sl=auto batch & single)
//   - ["译文1", "译文2", ...]               (explicit sl batch)
//   - ["译文1", "en"]                       (legacy single flat pair)
func parseGoogleBatchResponse(raw []byte, expected int) ([]string, error) {
	var outer []json.RawMessage
	if err := json.Unmarshal(raw, &outer); err != nil {
		return nil, fmt.Errorf("解析 Google 翻译结果失败：%w", err)
	}
	if len(outer) == 0 {
		return nil, errors.New("Google 翻译返回结果为空")
	}

	// Shape 1: array of [translatedText, detectedSourceLang] pairs (or mixed elements).
	var pairs [][]any
	if err := json.Unmarshal(raw, &pairs); err == nil && len(pairs) > 0 {
		out := make([]string, len(pairs))
		for i, pair := range pairs {
			if len(pair) > 0 {
				if s, ok := pair[0].(string); ok {
					out[i] = s
				}
			}
		}
		return out, nil
	}

	// Shape 2 / 3: flat []string.
	var flat []string
	if err := json.Unmarshal(raw, &flat); err == nil && len(flat) > 0 {
		if expected == 1 {
			return []string{flat[0]}, nil
		}
		return flat, nil
	}

	return nil, errors.New("无法识别 Google 翻译响应格式")
}

// parseGoogleSingleResponse parses /translate_a/single?dt=t JSON:
// [[[translatedChunk, sourceChunk, ...], ...], null, "en", ...]
func parseGoogleSingleResponse(raw []byte) (string, error) {
	var root []any
	if err := json.Unmarshal(raw, &root); err != nil || len(root) == 0 {
		return "", errors.New("解析 Google 翻译结果失败")
	}
	sentences, ok := root[0].([]any)
	if !ok {
		return "", errors.New("Google 翻译返回格式异常")
	}
	var sb strings.Builder
	for _, item := range sentences {
		pair, ok := item.([]any)
		if !ok || len(pair) == 0 {
			continue
		}
		if seg, ok := pair[0].(string); ok {
			sb.WriteString(seg)
		}
	}
	res := strings.TrimSpace(sb.String())
	if res == "" {
		return "", errors.New("Google 翻译返回结果为空")
	}
	return res, nil
}

func friendlyGoogleNetError(err error) error {
	msg := strings.ToLower(err.Error())
	if strings.Contains(msg, "timeout") || strings.Contains(msg, "deadline") {
		return errors.New("连接 Google 翻译超时，请检查网络/系统代理，或在设置中切换服务商")
	}
	return errors.New("无法连接 Google 翻译，请检查网络/系统代理，或在设置中切换服务商")
}

func friendlyGoogleHTTPError(status int) error {
	switch status {
	case http.StatusTooManyRequests:
		return errors.New("Google 翻译请求过于频繁（429），请稍后重试")
	case http.StatusForbidden:
		return errors.New("Google 翻译访问受限（403），请检查代理或稍后重试")
	default:
		return fmt.Errorf("Google 翻译返回错误（HTTP %d）", status)
	}
}
