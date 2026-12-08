package plugin

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const (
	defaultHostIdleTTL = 60 * time.Second
	jsHostBinaryWin    = "koma-js-host.exe"
	jsHostBinaryOther  = "koma-js-host"
)

func jsHostBinaryName() string {
	if runtime.GOOS == "windows" {
		return jsHostBinaryWin
	}
	return jsHostBinaryOther
}

// FindJSHost locates the optional moejs micro-host binary without launching it.
func FindJSHost(searchDirs ...string) string {
	if envPath := strings.TrimSpace(os.Getenv("KOMA_JS_HOST")); envPath != "" {
		if st, err := os.Stat(envPath); err == nil && !st.IsDir() {
			return envPath
		}
	}
	bin := jsHostBinaryName()
	for _, dir := range searchDirs {
		if strings.TrimSpace(dir) == "" {
			continue
		}
		cand := filepath.Join(dir, bin)
		if st, err := os.Stat(cand); err == nil && !st.IsDir() {
			return cand
		}
	}
	return ""
}

// sidecarHost manages one warm NDJSON JSON-RPC 2.0 child process bound to a Windows
// Job Object, with automatic idle reaping (default 60s) and EcoQoS efficiency mode.
type sidecarHost struct {
	mu      sync.Mutex
	exePath string
	workDir string
	idleTTL time.Duration

	cmd       *exec.Cmd
	stdin     io.WriteCloser
	reader    *bufio.Reader
	tree      *processTree
	idleTimer *time.Timer
	reqID     atomic.Int64
	callMu    sync.Mutex // serializes stdio request/response on this host
}

func newSidecarHost(exePath, workDir string, idleTTL time.Duration) *sidecarHost {
	if idleTTL <= 0 {
		idleTTL = defaultHostIdleTTL
	}
	return &sidecarHost{
		exePath: exePath,
		workDir: workDir,
		idleTTL: idleTTL,
	}
}

func (h *sidecarHost) ensureStartedLocked() error {
	if h.cmd != nil && h.cmd.Process != nil {
		return nil
	}
	cmd := exec.Command(h.exePath)
	if h.workDir != "" {
		cmd.Dir = h.workDir
	}
	prepareHiddenCommand(cmd)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return fmt.Errorf("stdin pipe: %w", err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		_ = stdin.Close()
		return fmt.Errorf("stdout pipe: %w", err)
	}
	var stderrBuf bytes.Buffer
	cmd.Stderr = &limitedWriter{w: &stderrBuf, limit: 8192}

	if err := cmd.Start(); err != nil {
		_ = stdin.Close()
		return fmt.Errorf("启动宿主进程 %s 失败: %w", filepath.Base(h.exePath), err)
	}
	tree := attachProcessTree(cmd.Process.Pid)
	h.cmd = cmd
	h.stdin = stdin
	h.reader = bufio.NewReaderSize(stdout, 64<<10)
	h.tree = tree
	return nil
}

func (h *sidecarHost) resetIdleTimerLocked() {
	if h.idleTimer != nil {
		h.idleTimer.Stop()
	}
	if h.tree != nil {
		h.tree.SetEfficiencyMode(true)
	}
	h.idleTimer = time.AfterFunc(h.idleTTL, func() {
		h.Shutdown()
	})
}

// Invoke sends one plugin.invoke JSON-RPC 2.0 request and waits for the matching reply.
func (h *sidecarHost) Invoke(ctx context.Context, params InvokeParams) (InvokeResult, error) {
	h.callMu.Lock()
	defer h.callMu.Unlock()

	h.mu.Lock()
	if h.idleTimer != nil {
		h.idleTimer.Stop()
		h.idleTimer = nil
	}
	if err := h.ensureStartedLocked(); err != nil {
		h.mu.Unlock()
		return InvokeResult{}, err
	}
	if h.tree != nil {
		h.tree.SetEfficiencyMode(false)
	}
	stdin := h.stdin
	reader := h.reader
	h.mu.Unlock()

	id := h.reqID.Add(1)
	req := RPCRequest{
		JSONRPC: "2.0",
		ID:      id,
		Method:  RPCMethodInvoke,
		Params:  params,
	}
	wire, err := json.Marshal(req)
	if err != nil {
		return InvokeResult{}, err
	}
	wire = append(wire, '\n')

	type ioResult struct {
		line []byte
		err  error
	}
	done := make(chan ioResult, 1)
	go func() {
		if _, err := stdin.Write(wire); err != nil {
			done <- ioResult{err: err}
			return
		}
		line, err := readBoundedLine(reader, MaxWireLineBytes)
		done <- ioResult{line: line, err: err}
	}()

	var res ioResult
	select {
	case res = <-done:
	case <-ctx.Done():
		// Terminate the stuck process so the blocked reader exits immediately.
		h.forceKill()
		<-done
		return InvokeResult{}, fmt.Errorf("插件执行超时或已取消: %w", ctx.Err())
	}

	if res.err != nil {
		h.forceKill()
		return InvokeResult{}, fmt.Errorf("插件宿主通信中断: %w", res.err)
	}

	var resp RPCResponse
	if err := json.Unmarshal(res.line, &resp); err != nil {
		h.forceKill()
		return InvokeResult{}, fmt.Errorf("插件返回了无效的 JSON-RPC 响应: %w", err)
	}
	if resp.Error != nil {
		h.mu.Lock()
		h.resetIdleTimerLocked()
		h.mu.Unlock()
		return InvokeResult{}, resp.Error
	}
	var out InvokeResult
	if len(resp.Result) > 0 && string(bytes.TrimSpace(resp.Result)) != "null" {
		if err := json.Unmarshal(resp.Result, &out); err != nil {
			h.mu.Lock()
			h.resetIdleTimerLocked()
			h.mu.Unlock()
			return InvokeResult{}, fmt.Errorf("解析插件结果失败: %w", err)
		}
	}

	h.mu.Lock()
	h.resetIdleTimerLocked()
	h.mu.Unlock()
	return out, nil
}

// Shutdown asks the warm process to exit cleanly, then force-kills the job object if needed.
func (h *sidecarHost) Shutdown() {
	h.mu.Lock()
	if h.idleTimer != nil {
		h.idleTimer.Stop()
		h.idleTimer = nil
	}
	cmd := h.cmd
	stdin := h.stdin
	tree := h.tree
	h.cmd = nil
	h.stdin = nil
	h.reader = nil
	h.tree = nil
	h.mu.Unlock()

	if cmd == nil {
		return
	}
	if stdin != nil {
		msg, _ := json.Marshal(RPCRequest{JSONRPC: "2.0", ID: h.reqID.Add(1), Method: RPCMethodShutdown})
		_, _ = stdin.Write(append(msg, '\n'))
		_ = stdin.Close()
	}
	waitDone := make(chan struct{})
	go func() {
		_ = cmd.Wait()
		close(waitDone)
	}()
	select {
	case <-waitDone:
		if tree != nil {
			tree.Close()
		}
	case <-time.After(400 * time.Millisecond):
		if tree != nil {
			tree.Kill()
		} else if cmd.Process != nil {
			_ = cmd.Process.Kill()
		}
		<-waitDone
	}
}

func (h *sidecarHost) forceKill() {
	h.mu.Lock()
	cmd := h.cmd
	stdin := h.stdin
	tree := h.tree
	if h.idleTimer != nil {
		h.idleTimer.Stop()
		h.idleTimer = nil
	}
	h.cmd = nil
	h.stdin = nil
	h.reader = nil
	h.tree = nil
	h.mu.Unlock()

	if stdin != nil {
		_ = stdin.Close()
	}
	if tree != nil {
		tree.Kill()
	} else if cmd != nil && cmd.Process != nil {
		_ = cmd.Process.Kill()
	}
	if cmd != nil {
		_ = cmd.Wait()
	}
}

// invokeOneshot runs a runtime:"exec" non-daemon binary for a single JSON-RPC call
// and immediately terminates its Job Object on return (zero idle RAM).
func invokeOneshot(ctx context.Context, exePath, workDir string, params InvokeParams) (InvokeResult, error) {
	cmd := exec.Command(exePath)
	cmd.Dir = workDir
	prepareHiddenCommand(cmd)

	stdin, err := cmd.StdinPipe()
	if err != nil {
		return InvokeResult{}, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		_ = stdin.Close()
		return InvokeResult{}, err
	}
	var stderrBuf bytes.Buffer
	cmd.Stderr = &limitedWriter{w: &stderrBuf, limit: 8192}

	if err := cmd.Start(); err != nil {
		_ = stdin.Close()
		return InvokeResult{}, fmt.Errorf("启动插件进程失败: %w", err)
	}
	tree := attachProcessTree(cmd.Process.Pid)
	defer func() {
		if tree != nil {
			tree.Kill()
		}
	}()

	wire, err := json.Marshal(RPCRequest{
		JSONRPC: "2.0",
		ID:      1,
		Method:  RPCMethodInvoke,
		Params:  params,
	})
	if err != nil {
		return InvokeResult{}, err
	}
	wire = append(wire, '\n')

	type callOut struct {
		line []byte
		err  error
	}
	done := make(chan callOut, 1)
	go func() {
		if _, err := stdin.Write(wire); err != nil {
			_ = stdin.Close()
			done <- callOut{err: err}
			return
		}
		_ = stdin.Close()
		line, err := readBoundedLine(bufio.NewReaderSize(stdout, 64<<10), MaxWireLineBytes)
		_ = cmd.Wait()
		done <- callOut{line: line, err: err}
	}()

	var out callOut
	select {
	case out = <-done:
	case <-ctx.Done():
		if tree != nil {
			tree.Kill()
		} else if cmd.Process != nil {
			_ = cmd.Process.Kill()
		}
		<-done
		return InvokeResult{}, fmt.Errorf("插件执行超时或已取消: %w", ctx.Err())
	}

	if out.err != nil {
		msg := strings.TrimSpace(stderrBuf.String())
		if msg != "" {
			return InvokeResult{}, fmt.Errorf("插件执行失败: %s", msg)
		}
		return InvokeResult{}, fmt.Errorf("读取插件输出失败: %w", out.err)
	}
	var resp RPCResponse
	if err := json.Unmarshal(out.line, &resp); err != nil {
		return InvokeResult{}, fmt.Errorf("插件输出非合法 JSON-RPC: %w", err)
	}
	if resp.Error != nil {
		return InvokeResult{}, resp.Error
	}
	var res InvokeResult
	if len(resp.Result) > 0 && string(bytes.TrimSpace(resp.Result)) != "null" {
		if err := json.Unmarshal(resp.Result, &res); err != nil {
			return InvokeResult{}, fmt.Errorf("解析插件返回结果失败: %w", err)
		}
	}
	return res, nil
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
			return nil, fmt.Errorf("响应单行超过上限 (%d bytes)", maxBytes)
		}
		buf.Write(chunk)
		if !isPrefix {
			return buf.Bytes(), nil
		}
	}
}

type limitedWriter struct {
	w     *bytes.Buffer
	limit int
}

func (l *limitedWriter) Write(p []byte) (int, error) {
	remain := l.limit - l.w.Len()
	if remain <= 0 {
		return len(p), nil
	}
	if len(p) > remain {
		_, _ = l.w.Write(p[:remain])
		return len(p), nil
	}
	_, _ = l.w.Write(p)
	return len(p), nil
}
