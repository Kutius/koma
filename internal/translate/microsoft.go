package translate

import (
	"bytes"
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
	microsoftMaxChunkBlocks = 10
	microsoftMaxChunkRunes  = 2200
	microsoftMaxConcurrency = 3
	microsoftUserAgent      = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/134.0.0.0 Safari/537.36 Edg/134.0.0.0"
)

func microsoftBaseURL(cfg Config) string {
	b := strings.TrimRight(strings.TrimSpace(cfg.BaseURL), "/")
	if b == "" {
		b = MetaForProvider(ProviderMicrosoftFree).DefaultBaseURL
	}
	// Accept users pasting a full endpoint path as well as a clean origin.
	const suf = "/translate/translatetext"
	if strings.HasSuffix(strings.ToLower(b), suf) {
		b = b[:len(b)-len(suf)]
	}
	return strings.TrimRight(b, "/")
}

func microsoftTargetCode(lang TargetLang) string {
	switch NormalizeTargetLang(string(lang)) {
	case LangEN:
		return "en"
	case LangJA:
		return "ja"
	case LangKO:
		return "ko"
	case LangZHTW:
		return "zh-Hant"
	default:
		return "zh-Hans"
	}
}

// translateMicrosoftBlocks translates numbered OCR blocks via Microsoft Edge's
// free keyless batch endpoint (/translate/translatetext), chunking large pages so
// blocks stream into the UI progressively while keeping exact 1-to-1 alignment.
func translateMicrosoftBlocks(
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
		if len(cur.indices) >= microsoftMaxChunkBlocks || (len(cur.indices) > 0 && curRunes+n > microsoftMaxChunkRunes) {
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

	base := microsoftBaseURL(cfg)
	tl := microsoftTargetCode(target)

	// Run up to microsoftMaxConcurrency chunk requests concurrently while preserving
	// exact 1-to-1 block alignment and emitting strictly serialized, monotonic updates
	// on the collector goroutine.
	chunkCtx, cancelChunks := context.WithCancel(ctx)
	defer cancelChunks()

	type chunkResult struct {
		indices    []int
		translated []string
		err        error
	}
	resCh := make(chan chunkResult, len(chunks))
	sem := make(chan struct{}, microsoftMaxConcurrency)
	var wg sync.WaitGroup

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
			translated, err := requestMicrosoftBatchExact(chunkCtx, base, tl, ch.texts)
			resCh <- chunkResult{indices: ch.indices, translated: translated, err: err}
		}()
	}

	go func() {
		wg.Wait()
		close(resCh)
	}()

	var firstErr error
	doneCnt := 0
	for r := range resCh {
		if r.err != nil {
			if firstErr == nil {
				firstErr = r.err
				cancelChunks()
			}
			continue
		}
		if firstErr != nil {
			continue
		}
		for k, idx := range r.indices {
			if k < len(r.translated) {
				blocks[idx] = strings.TrimSpace(r.translated[k])
			}
		}
		doneCnt++
		if onUpdate != nil {
			onUpdate(buildUpdate(doneCnt == len(chunks)))
		}
	}

	if firstErr != nil {
		return buildUpdate(true), firstErr
	}
	if ctx.Err() != nil {
		return buildUpdate(true), ctx.Err()
	}
	return buildUpdate(true), nil
}

// shouldBisectMicrosoftBatchErr reports whether a batch failure warrants splitting
// into smaller batches (count mismatch or explicit HTTP 400/413/414 batch rejection).
// Network, timeout, 403, 429, and 5xx errors must fail fast without amplifying requests.
func shouldBisectMicrosoftBatchErr(err error) bool {
	if err == nil {
		return true
	}
	var he microsoftHTTPError
	if errors.As(err, &he) {
		return he.status == http.StatusBadRequest ||
			he.status == http.StatusRequestEntityTooLarge ||
			he.status == http.StatusRequestURITooLong
	}
	return false
}

// requestMicrosoftBatchExact guarantees len(result) == len(texts) with exact 1-to-1
// block alignment. If /translate/translatetext drops/merges entries or rejects an
// oversized batch (400/413/414), it splits cleanly; network/timeout/403/429/5xx errors
// fail fast without amplifying traffic.
func requestMicrosoftBatchExact(ctx context.Context, baseURL, tl string, texts []string) ([]string, error) {
	if len(texts) == 0 {
		return nil, nil
	}
	res, err := requestMicrosoftBatch(ctx, baseURL, tl, texts)
	if err == nil && len(res) == len(texts) {
		return res, nil
	}
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if err != nil && !shouldBisectMicrosoftBatchErr(err) {
		return nil, err
	}
	if len(texts) == 1 {
		if err != nil {
			return nil, err
		}
		if len(res) > 0 {
			return []string{res[0]}, nil
		}
		return nil, errors.New("微软翻译返回结果为空")
	}
	// Count mismatch or batch-size rejection: bisect so misaligned items can never shift neighbors.
	mid := len(texts) / 2
	left, errL := requestMicrosoftBatchExact(ctx, baseURL, tl, texts[:mid])
	if errL != nil {
		return nil, errL
	}
	right, errR := requestMicrosoftBatchExact(ctx, baseURL, tl, texts[mid:])
	if errR != nil {
		return nil, errR
	}
	return append(left, right...), nil
}

func translateMicrosoftText(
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

	base := microsoftBaseURL(cfg)
	tl := microsoftTargetCode(target)
	batch, err := requestMicrosoftBatch(ctx, base, tl, []string{trimmed})
	if err != nil {
		return "", err
	}
	if len(batch) == 0 || strings.TrimSpace(batch[0]) == "" {
		return "", errors.New("微软翻译返回结果为空")
	}
	res := strings.TrimSpace(batch[0])
	if onUpdate != nil {
		onUpdate(res)
	}
	return res, nil
}

func testMicrosoftConnection(ctx context.Context, cfg Config) (time.Duration, error) {
	t0 := time.Now()
	res, err := translateMicrosoftText(ctx, cfg, "Hello", LangZHCN, nil)
	elapsed := time.Since(t0)
	if err != nil {
		return elapsed, err
	}
	if strings.TrimSpace(res) == "" {
		return elapsed, errors.New("微软翻译返回为空，请检查网络或代理设置")
	}
	return elapsed, nil
}

func requestMicrosoftBatch(ctx context.Context, baseURL, tl string, texts []string) ([]string, error) {
	endpoint := fmt.Sprintf("%s/translate/translatetext?to=%s&isEnterpriseClient=false", baseURL, url.QueryEscape(tl))
	payload, err := json.Marshal(texts)
	if err != nil {
		return nil, fmt.Errorf("编码微软翻译请求失败：%w", err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(payload))
	if err != nil {
		return nil, fmt.Errorf("无效的翻译接口地址：%w", err)
	}
	req.Header.Set("Content-Type", "application/json; charset=utf-8")
	req.Header.Set("User-Agent", microsoftUserAgent)
	req.Header.Set("Accept", "application/json, text/plain, */*")

	resp, err := sharedHTTPClient.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, friendlyMicrosoftNetError(err)
	}
	defer resp.Body.Close()

	body, readErr := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	if readErr != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, fmt.Errorf("读取微软翻译响应失败：%w", readErr)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, friendlyMicrosoftHTTPError(resp.StatusCode)
	}

	return parseMicrosoftBatchResponse(body)
}

type microsoftBatchItem struct {
	Translations []struct {
		Text string `json:"text"`
		To   string `json:"to"`
	} `json:"translations"`
}

// parseMicrosoftBatchResponse parses the JSON response returned by
// /translate/translatetext:
//
//	[{"detectedLanguage":{...},"translations":[{"text":"译文","to":"zh-Hans",...}]}, ...]
func parseMicrosoftBatchResponse(raw []byte) ([]string, error) {
	var items []microsoftBatchItem
	if err := json.Unmarshal(raw, &items); err != nil {
		return nil, fmt.Errorf("解析微软翻译结果失败：%w", err)
	}
	if len(items) == 0 {
		return nil, errors.New("微软翻译返回结果为空")
	}
	out := make([]string, len(items))
	for i, item := range items {
		if len(item.Translations) > 0 {
			out[i] = item.Translations[0].Text
		}
	}
	return out, nil
}

func friendlyMicrosoftNetError(err error) error {
	msg := strings.ToLower(err.Error())
	if strings.Contains(msg, "timeout") || strings.Contains(msg, "deadline") {
		return errors.New("连接微软翻译超时，请检查网络或代理设置，或在设置中切换服务商")
	}
	return errors.New("无法连接微软翻译，请检查网络或代理设置，或在设置中切换服务商")
}

type microsoftHTTPError struct {
	status int
	msg    string
}

func (e microsoftHTTPError) Error() string { return e.msg }

func friendlyMicrosoftHTTPError(status int) error {
	switch status {
	case http.StatusTooManyRequests:
		return microsoftHTTPError{status: status, msg: "微软翻译请求过于频繁（429），请稍后重试"}
	case http.StatusForbidden:
		return microsoftHTTPError{status: status, msg: "微软翻译访问受限（403），请检查网络或稍后重试"}
	default:
		return microsoftHTTPError{status: status, msg: fmt.Sprintf("微软翻译返回错误（HTTP %d）", status)}
	}
}
