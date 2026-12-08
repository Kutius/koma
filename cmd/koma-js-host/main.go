package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/MoeForge/moejs"
	"github.com/MoeForge/moejs/eventloop"
	"github.com/MoeForge/moejs/webapi"
)

const (
	maxWireLineBytes = 32 << 20
	maxReadFileBytes = 24 << 20
)

// hostVersion is stamped at release build time via -ldflags "-X main.hostVersion=...".
var hostVersion = "dev"

type rpcRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      int64           `json:"id"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type rpcResponse struct {
	JSONRPC string    `json:"jsonrpc"`
	ID      int64     `json:"id"`
	Result  any       `json:"result,omitempty"`
	Error   *rpcError `json:"error,omitempty"`
}

type permissions struct {
	Network   []string `json:"network,omitempty"`
	Clipboard []string `json:"clipboard,omitempty"`
	Secrets   []string `json:"secrets,omitempty"`
	FSRead    bool     `json:"fs_read,omitempty"`
}

type imagePayload struct {
	PNGPath string `json:"png_path,omitempty"`
	SHMName string `json:"shm_name,omitempty"`
	Width   int    `json:"width,omitempty"`
	Height  int    `json:"height,omitempty"`
	Stride  int    `json:"stride,omitempty"`
}

type invokeParams struct {
	PluginID      string            `json:"plugin_id"`
	PluginDir     string            `json:"plugin_dir"`
	Entry         string            `json:"entry"`
	Slot          string            `json:"slot"`
	Text          string            `json:"text,omitempty"`
	SelectedText  string            `json:"selected_text,omitempty"`
	Image         *imagePayload     `json:"image,omitempty"`
	Settings      map[string]any    `json:"settings,omitempty"`
	Secrets       map[string]string `json:"secrets,omitempty"`
	Permissions   permissions       `json:"permissions,omitempty"`
	TimeoutMS     int               `json:"timeout_ms,omitempty"`
	MemoryLimitMB int               `json:"memory_limit_mb,omitempty"`
	Locale        string            `json:"locale,omitempty"`
}

// slotHookNames maps each Koma slot to its Magpie-style named export hook.
var slotHookNames = map[string]string{
	"overlay.action":  "onOverlayAction",
	"live_ocr.action": "onLiveOCR",
	"export.target":   "onExport",
	"image.processor": "onProcessImage",
	"redact.detector": "onRedact",
	"capture.mode":    "onCaptureMode",
}

type cachedModule struct {
	stamp string
	mod   *moejs.Module
}

type jsHost struct {
	mu       sync.Mutex
	cache    map[string]cachedModule
	clientFn func(timeout time.Duration) *http.Client
}

func newJSHost() *jsHost {
	return &jsHost{
		cache: map[string]cachedModule{},
		clientFn: func(timeout time.Duration) *http.Client {
			return &http.Client{Timeout: timeout}
		},
	}
}

func compileSource(absPath string, src []byte) (*moejs.Module, error) {
	ext := strings.ToLower(filepath.Ext(absPath))
	if ext == ".ts" || ext == ".mts" {
		return moejs.CompileTS(absPath, string(src))
	}
	return moejs.Compile(absPath, string(src))
}

// compileLinkedModule compiles the entry module and any relative imports (./ or ../)
// strictly confined inside pluginDir — modeled directly after Magpie's internal/jsmod.
func compileLinkedModule(pluginDir, entryFile string) (*moejs.Module, []string, error) {
	src, err := os.ReadFile(entryFile)
	if err != nil {
		return nil, nil, fmt.Errorf("读取插件入口失败: %w", err)
	}
	entryMod, err := compileSource(entryFile, src)
	if err != nil {
		return nil, nil, fmt.Errorf("编译插件 %s 失败: %w", filepath.Base(entryFile), err)
	}

	rootAbs, err := filepath.Abs(pluginDir)
	if err != nil {
		rootAbs = filepath.Clean(pluginDir)
	}
	mods := map[string]*moejs.Module{entryFile: entryMod}
	files := []string{entryFile}

	linked, err := moejs.Link(entryMod, func(ref moejs.Referrer, spec string) (*moejs.Module, error) {
		if !strings.HasPrefix(spec, "./") && !strings.HasPrefix(spec, "../") {
			return nil, fmt.Errorf("%q: 插件仅支持相对路径导入同目录内文件，第三方依赖请打包进插件", spec)
		}
		from := entryFile
		if ref != nil && ref.Name() != "" {
			from = ref.Name()
		}
		target := filepath.Clean(filepath.Join(filepath.Dir(from), filepath.FromSlash(spec)))
		targetAbs, err := filepath.Abs(target)
		if err != nil {
			return nil, err
		}
		rel, err := filepath.Rel(rootAbs, targetAbs)
		if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return nil, fmt.Errorf("%q 超出插件目录边界，已拦截", spec)
		}
		if existing, ok := mods[targetAbs]; ok {
			return existing, nil
		}
		depSrc, err := os.ReadFile(targetAbs)
		if err != nil {
			return nil, fmt.Errorf("读取依赖模块 %q 失败: %w", spec, err)
		}
		depMod, err := compileSource(targetAbs, depSrc)
		if err != nil {
			return nil, fmt.Errorf("编译依赖模块 %q 失败: %w", spec, err)
		}
		mods[targetAbs] = depMod
		files = append(files, targetAbs)
		return depMod, nil
	})
	if err != nil {
		return nil, nil, err
	}
	return linked, files, nil
}

func filesStamp(paths []string) string {
	var b strings.Builder
	for _, p := range paths {
		if st, err := os.Stat(p); err == nil {
			fmt.Fprintf(&b, "%s:%d:%d|", p, st.ModTime().UnixNano(), st.Size())
		}
	}
	return b.String()
}

func resolveSlotHook(mod *moejs.Module, slot string) (moejs.Hook, error) {
	if named, ok := slotHookNames[slot]; ok {
		if h, err := mod.Hook(named); err == nil {
			return h, nil
		}
	}
	if h, err := mod.Hook("run"); err == nil {
		return h, nil
	}
	if h, err := mod.Hook("default"); err == nil {
		return h, nil
	}
	want := "run / default"
	if named, ok := slotHookNames[slot]; ok {
		want = named + " / " + want
	}
	return moejs.Hook{}, fmt.Errorf("插件未导出对应的钩子函数（需导出 %s）", want)
}

func (h *jsHost) loadModule(pluginDir, entry, slot string) (*moejs.Module, moejs.Hook, error) {
	if strings.TrimSpace(pluginDir) == "" || strings.TrimSpace(entry) == "" {
		return nil, moejs.Hook{}, errors.New("缺少 plugin_dir 或 entry")
	}
	cleanEntry := filepath.Clean(entry)
	if filepath.IsAbs(cleanEntry) || strings.HasPrefix(cleanEntry, "..") {
		return nil, moejs.Hook{}, fmt.Errorf("非法插件入口路径: %s", entry)
	}
	absPath, err := filepath.Abs(filepath.Join(pluginDir, cleanEntry))
	if err != nil {
		return nil, moejs.Hook{}, err
	}
	st, err := os.Stat(absPath)
	if err != nil {
		return nil, moejs.Hook{}, fmt.Errorf("读取插件入口失败: %w", err)
	}
	if st.IsDir() {
		return nil, moejs.Hook{}, fmt.Errorf("入口不能是目录: %s", entry)
	}

	entryStamp := fmt.Sprintf("%s:%d:%d", absPath, st.ModTime().UnixNano(), st.Size())
	h.mu.Lock()
	if c, ok := h.cache[absPath]; ok && strings.HasPrefix(c.stamp, entryStamp+"|") {
		// Re-verify all linked files haven't changed on disk.
		parts := strings.Split(strings.TrimSuffix(c.stamp, "|"), "|")
		paths := make([]string, 0, len(parts))
		for _, part := range parts {
			if idx := strings.LastIndex(part, ":"); idx > 0 {
				if idx2 := strings.LastIndex(part[:idx], ":"); idx2 > 0 {
					paths = append(paths, part[:idx2])
				}
			}
		}
		if filesStamp(paths) == c.stamp {
			mod := c.mod
			h.mu.Unlock()
			hook, err := resolveSlotHook(mod, slot)
			return mod, hook, err
		}
	}
	h.mu.Unlock()

	mod, files, err := compileLinkedModule(pluginDir, absPath)
	if err != nil {
		return nil, moejs.Hook{}, err
	}
	hook, err := resolveSlotHook(mod, slot)
	if err != nil {
		return nil, moejs.Hook{}, err
	}

	h.mu.Lock()
	h.cache[absPath] = cachedModule{
		stamp: filesStamp(files),
		mod:   mod,
	}
	h.mu.Unlock()
	return mod, hook, nil
}

func makeAllowFunc(hosts []string) func(*http.Request) error {
	var cleaned []string
	for _, h := range hosts {
		h = strings.TrimSpace(h)
		if h != "" {
			cleaned = append(cleaned, h)
		}
	}
	if len(cleaned) == 0 {
		return func(req *http.Request) error {
			host := ""
			if req != nil && req.URL != nil {
				host = req.URL.Hostname()
			}
			return fmt.Errorf("插件未声明网络权限，已拦截对 %s 的访问", host)
		}
	}
	allowHosts := webapi.AllowHosts(cleaned...)
	return func(req *http.Request) error {
		if err := allowHosts(req); err != nil {
			host := ""
			if req != nil && req.URL != nil {
				host = req.URL.Hostname()
			}
			return fmt.Errorf("目标域名 %s 不在插件声明的白名单中", host)
		}
		return nil
	}
}

func (h *jsHost) invoke(params invokeParams) (any, error) {
	mod, hook, err := h.loadModule(params.PluginDir, params.Entry, params.Slot)
	if err != nil {
		return nil, err
	}

	memMB := params.MemoryLimitMB
	if memMB <= 0 {
		memMB = 32
	}
	if memMB > 256 {
		memMB = 256
	}
	timeoutMS := params.TimeoutMS
	if timeoutMS <= 0 {
		timeoutMS = 20000
	}
	if timeoutMS > 120000 {
		timeoutMS = 120000
	}
	timeout := time.Duration(timeoutMS) * time.Millisecond
	locale := params.Locale
	if locale == "" {
		locale = "zh-CN"
	}

	rt := moejs.NewRuntime(moejs.Options{
		MemoryLimit:        int64(memMB) << 20,
		DisableDynamicCode: true,
		Locale:             locale,
	})
	defer rt.ReleaseCallData()

	loop, err := eventloop.New(rt, eventloop.Options{})
	if err != nil {
		return nil, fmt.Errorf("创建事件循环失败: %w", err)
	}

	httpClient := h.clientFn(timeout)
	allowFn := makeAllowFunc(params.Permissions.Network)
	api, err := webapi.Install(loop, webapi.Options{
		Client: httpClient,
		Allow:  allowFn,
	})
	if err != nil {
		return nil, fmt.Errorf("初始化 WebAPI 沙箱失败: %w", err)
	}
	defer api.Close()

	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()

	// Install Koma host helper APIs (multipart upload & bounded image file reading).
	allowedPNGPath := ""
	if params.Image != nil && params.Image.PNGPath != "" {
		allowedPNGPath = filepath.Clean(params.Image.PNGPath)
	}
	komaObj, err := buildKomaBridge(rt, ctx, httpClient, allowFn, allowedPNGPath)
	if err != nil {
		return nil, err
	}
	if err := rt.SetGlobal("koma", komaObj); err != nil {
		return nil, err
	}

	// Hard watchdog to interrupt infinite loops or stalled async tasks.
	watchdog := time.AfterFunc(timeout, func() {
		loop.Interrupt(context.DeadlineExceeded)
	})
	defer watchdog.Stop()

	settingsMap := params.Settings
	if settingsMap == nil {
		settingsMap = map[string]any{}
	}
	secretsMap := params.Secrets
	if secretsMap == nil {
		secretsMap = map[string]string{}
	}

	inputMap := map[string]any{
		"plugin_id":     params.PluginID,
		"slot":          params.Slot,
		"text":          params.Text,
		"selected_text": params.SelectedText,
		"selectedText":  params.SelectedText,
		"settings":      settingsMap,
		"locale":        locale,
	}
	if params.Image != nil {
		inputMap["image"] = map[string]any{
			"png_path": params.Image.PNGPath,
			"pngPath":  params.Image.PNGPath,
			"shm_name": params.Image.SHMName,
			"width":    params.Image.Width,
			"height":   params.Image.Height,
			"stride":   params.Image.Stride,
		}
	}

	// Magpie-style second parameter `ctx`: cleanly separates options, secrets, host helpers, and reject().
	var rejectedMsg string
	rejectFn := rt.Function("reject", 1, func(_ *moejs.Realm, _ moejs.Value, args []moejs.Value) (moejs.Value, error) {
		msg := "插件主动拒绝本次操作"
		if len(args) > 0 {
			if s, err := rt.ToGo(args[0]); err == nil && fmt.Sprint(s) != "" {
				msg = fmt.Sprint(s)
			}
		}
		rejectedMsg = msg
		return moejs.Value{}, errors.New(msg)
	})
	ctxMap := map[string]any{
		"pluginId": params.PluginID,
		"slot":     params.Slot,
		"locale":   locale,
		"options":  settingsMap,
		"secrets":  secretsMap,
		"http":     komaObj["http"],
		"image":    komaObj["image"],
		"reject":   rejectFn,
	}

	var rawOut moejs.Value
	runErr := loop.Run(func(rt *moejs.Runtime) error {
		if err := rt.Load(mod); err != nil {
			return err
		}
		argInput, err := rt.FromGo(inputMap)
		if err != nil {
			return err
		}
		argCtx, err := rt.FromGo(ctxMap)
		if err != nil {
			return err
		}
		rawOut, err = rt.Call(hook, argInput, argCtx)
		return err
	})
	if rejectedMsg != "" {
		return nil, errors.New(rejectedMsg)
	}
	if runErr != nil {
		if errors.Is(runErr, moejs.ErrMemoryLimit) {
			return nil, fmt.Errorf("插件超出内存上限 (%d MiB)", memMB)
		}
		if errors.Is(runErr, context.DeadlineExceeded) {
			return nil, fmt.Errorf("插件执行超时 (%dms)", timeoutMS)
		}
		return nil, runErr
	}

	finalVal := rawOut
	if state, pVal, isProm := moejs.PromiseResult(rawOut); isProm {
		switch state {
		case moejs.PromiseFulfilled:
			finalVal = pVal
		case moejs.PromiseRejected:
			if rejectedMsg != "" {
				return nil, errors.New(rejectedMsg)
			}
			return nil, fmt.Errorf("插件异步执行失败: %s", formatJSRejection(rt, pVal))
		default:
			return nil, errors.New("插件返回的 Promise 未在退出前完成")
		}
	}

	// Returning undefined / null is valid (no-op, matching Magpie hook ergonomics).
	goVal, _ := rt.ToGo(finalVal)
	if goVal == nil {
		return map[string]any{}, nil
	}
	var out map[string]any
	if err := rt.Unmarshal(finalVal, &out); err != nil {
		return nil, fmt.Errorf("插件返回值不是合法对象: %w", err)
	}
	return out, nil
}

// formatJSRejection extracts a human-readable error description (including name,
// message, and nested Error.cause chain) from any rejected JS Promise value.
// Without this, non-enumerable Error properties serialize via rt.ToGo as "map[]".
func formatJSRejection(rt *moejs.Runtime, v moejs.Value) string {
	var out string
	_ = rt.RunContext(context.Background(), func(rt *moejs.Runtime) error {
		out = describeJSValue(rt, v, 0)
		return nil
	})
	if strings.TrimSpace(out) == "" {
		return "未知错误"
	}
	return out
}

func describeJSValue(rt *moejs.Runtime, v moejs.Value, depth int) string {
	if depth > 3 {
		return ""
	}
	readStrProp := func(key string) string {
		prop, err := rt.Get(v, key)
		if err != nil {
			return ""
		}
		gv, err := rt.ToGo(prop)
		if err != nil || gv == nil {
			return ""
		}
		if s, ok := gv.(string); ok {
			return strings.TrimSpace(s)
		}
		return ""
	}

	name := readStrProp("name")
	msg := readStrProp("message")
	causeStr := ""
	if causeVal, err := rt.Get(v, "cause"); err == nil {
		if gv, gerr := rt.ToGo(causeVal); gerr == nil && gv != nil {
			causeStr = describeJSValue(rt, causeVal, depth+1)
		}
	}

	if msg != "" || name != "" {
		base := msg
		if name != "" && msg != "" {
			base = name + ": " + msg
		} else if name != "" {
			base = name
		}
		if causeStr != "" && causeStr != base {
			return base + " (" + causeStr + ")"
		}
		return base
	}

	if gv, err := rt.ToGo(v); err == nil && gv != nil {
		if m, ok := gv.(map[string]any); ok && len(m) == 0 {
			return "未知错误对象"
		}
		return fmt.Sprint(gv)
	}
	return "未知错误"
}

func buildKomaBridge(
	rt *moejs.Runtime,
	ctx context.Context,
	client *http.Client,
	allowFn func(*http.Request) error,
	allowedPNGPath string,
) (map[string]any, error) {
	validateAllowedFile := func(path string) (string, error) {
		if allowedPNGPath == "" {
			return "", errors.New("当前调用没有可访问的截图文件")
		}
		clean := filepath.Clean(path)
		if !strings.EqualFold(clean, allowedPNGPath) {
			return "", errors.New("沙箱拒绝访问非当前截图文件")
		}
		return clean, nil
	}

	multipartFn := rt.Function("multipart", 2, func(_ *moejs.Realm, _ moejs.Value, args []moejs.Value) (moejs.Value, error) {
		if len(args) < 2 {
			return moejs.Value{}, errors.New("koma.http.multipart 需要 (url, options)")
		}
		rawURLAny, err := rt.ToGo(args[0])
		if err != nil {
			return moejs.Value{}, err
		}
		rawURL, _ := rawURLAny.(string)
		u, err := url.Parse(strings.TrimSpace(rawURL))
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			return moejs.Value{}, fmt.Errorf("非法上传 URL: %s", rawURL)
		}

		var opts struct {
			FileField string            `json:"fileField"`
			FilePath  string            `json:"filePath"`
			FileName  string            `json:"fileName"`
			Headers   map[string]string `json:"headers"`
			Fields    map[string]string `json:"fields"`
		}
		if err := rt.Unmarshal(args[1], &opts); err != nil {
			return moejs.Value{}, fmt.Errorf("解析 multipart 参数失败: %w", err)
		}
		filePath, err := validateAllowedFile(opts.FilePath)
		if err != nil {
			return moejs.Value{}, err
		}
		if opts.FileField == "" {
			opts.FileField = "file"
		}
		if opts.FileName == "" {
			opts.FileName = "koma-capture.png"
		}

		// Pre-check domain allow-list before opening the file.
		probeReq, err := http.NewRequestWithContext(ctx, http.MethodPost, u.String(), nil)
		if err != nil {
			return moejs.Value{}, err
		}
		if err := allowFn(probeReq); err != nil {
			return moejs.Value{}, err
		}

		fileBytes, err := readLimitedFile(filePath, maxReadFileBytes)
		if err != nil {
			return moejs.Value{}, err
		}

		var body bytes.Buffer
		mw := multipart.NewWriter(&body)
		for k, v := range opts.Fields {
			_ = mw.WriteField(k, v)
		}
		part, err := mw.CreateFormFile(opts.FileField, opts.FileName)
		if err != nil {
			return moejs.Value{}, err
		}
		if _, err := part.Write(fileBytes); err != nil {
			return moejs.Value{}, err
		}
		if err := mw.Close(); err != nil {
			return moejs.Value{}, err
		}

		req, err := http.NewRequestWithContext(ctx, http.MethodPost, u.String(), &body)
		if err != nil {
			return moejs.Value{}, err
		}
		req.Header.Set("Content-Type", mw.FormDataContentType())
		for k, v := range opts.Headers {
			req.Header.Set(k, v)
		}
		if err := allowFn(req); err != nil {
			return moejs.Value{}, err
		}

		resp, err := client.Do(req)
		if err != nil {
			return moejs.Value{}, err
		}
		defer resp.Body.Close()
		respBody, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
		if err != nil {
			return moejs.Value{}, err
		}
		return rt.FromGo(map[string]any{
			"status": resp.StatusCode,
			"body":   string(respBody),
		})
	})

	readBase64Fn := rt.Function("readBase64", 1, func(_ *moejs.Realm, _ moejs.Value, args []moejs.Value) (moejs.Value, error) {
		if len(args) < 1 {
			return moejs.Value{}, errors.New("koma.image.readBase64 需要 filePath")
		}
		pAny, err := rt.ToGo(args[0])
		if err != nil {
			return moejs.Value{}, err
		}
		pStr, _ := pAny.(string)
		filePath, err := validateAllowedFile(pStr)
		if err != nil {
			return moejs.Value{}, err
		}
		data, err := readLimitedFile(filePath, maxReadFileBytes)
		if err != nil {
			return moejs.Value{}, err
		}
		return rt.FromGo(base64.StdEncoding.EncodeToString(data))
	})

	return map[string]any{
		"http": map[string]any{
			"multipart": multipartFn,
		},
		"image": map[string]any{
			"readBase64": readBase64Fn,
		},
	}, nil
}

func readLimitedFile(path string, maxBytes int64) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, maxBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > maxBytes {
		return nil, fmt.Errorf("文件超出沙箱读取上限 (%d MiB)", maxBytes>>20)
	}
	return data, nil
}

func readBoundedLine(r *bufio.Reader, maxBytes int) ([]byte, error) {
	var buf bytes.Buffer
	for {
		chunk, isPrefix, err := r.ReadLine()
		if err != nil {
			if errors.Is(err, io.EOF) && buf.Len() > 0 {
				return buf.Bytes(), nil
			}
			return nil, err
		}
		if buf.Len()+len(chunk) > maxBytes {
			return nil, fmt.Errorf("单行请求超出上限 (%d bytes)", maxBytes)
		}
		buf.Write(chunk)
		if !isPrefix {
			return buf.Bytes(), nil
		}
	}
}

func runSelfTest() error {
	mod, err := moejs.CompileTS("selftest.ts", `export function run(x: number): number { return x * 2 + 1; }`)
	if err != nil {
		return fmt.Errorf("CompileTS failed: %w", err)
	}
	hook, err := mod.Hook("run")
	if err != nil {
		return err
	}
	rt := moejs.NewRuntime(moejs.Options{MemoryLimit: 8 << 20, DisableDynamicCode: true})
	defer rt.ReleaseCallData()
	if err := rt.Load(mod); err != nil {
		return err
	}
	arg, err := rt.FromGo(20)
	if err != nil {
		return err
	}
	res, err := rt.Call(hook, arg)
	if err != nil {
		return err
	}
	var got int
	if err := rt.Unmarshal(res, &got); err != nil || got != 41 {
		return fmt.Errorf("unexpected self-test result: got=%d err=%v", got, err)
	}
	return nil
}

func main() {
	if len(os.Args) > 1 {
		switch os.Args[1] {
		case "--version", "-v":
			fmt.Println(hostVersion)
			return
		case "--self-test":
			if err := runSelfTest(); err != nil {
				fmt.Fprintln(os.Stderr, err)
				os.Exit(1)
			}
			fmt.Printf("ok:%s\n", hostVersion)
			return
		}
	}

	host := newJSHost()
	in := bufio.NewReaderSize(os.Stdin, 64<<10)
	out := bufio.NewWriterSize(os.Stdout, 64<<10)

	writeResp := func(resp rpcResponse) {
		b, _ := json.Marshal(resp)
		_, _ = out.Write(b)
		_ = out.WriteByte('\n')
		_ = out.Flush()
	}

	for {
		line, err := readBoundedLine(in, maxWireLineBytes)
		if err != nil {
			if errors.Is(err, io.EOF) {
				return
			}
			writeResp(rpcResponse{
				JSONRPC: "2.0",
				Error:   &rpcError{Code: -32700, Message: err.Error()},
			})
			return
		}
		if len(bytes.TrimSpace(line)) == 0 {
			continue
		}
		var req rpcRequest
		if err := json.Unmarshal(line, &req); err != nil {
			writeResp(rpcResponse{
				JSONRPC: "2.0",
				Error:   &rpcError{Code: -32700, Message: "无效 JSON-RPC 请求"},
			})
			continue
		}
		switch req.Method {
		case "host.shutdown":
			writeResp(rpcResponse{JSONRPC: "2.0", ID: req.ID, Result: map[string]bool{"ok": true}})
			return
		case "plugin.invoke":
			var p invokeParams
			if err := json.Unmarshal(req.Params, &p); err != nil {
				writeResp(rpcResponse{
					JSONRPC: "2.0",
					ID:      req.ID,
					Error:   &rpcError{Code: -32602, Message: "无效 invoke 参数: " + err.Error()},
				})
				continue
			}
			res, invokeErr := host.invoke(p)
			if invokeErr != nil {
				writeResp(rpcResponse{
					JSONRPC: "2.0",
					ID:      req.ID,
					Error:   &rpcError{Code: -32000, Message: invokeErr.Error()},
				})
				continue
			}
			writeResp(rpcResponse{JSONRPC: "2.0", ID: req.ID, Result: res})
		default:
			writeResp(rpcResponse{
				JSONRPC: "2.0",
				ID:      req.ID,
				Error:   &rpcError{Code: -32601, Message: "未知方法: " + req.Method},
			})
		}
	}
}
