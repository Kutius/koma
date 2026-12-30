//go:build windows

package translate

import (
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"golang.org/x/sys/windows/registry"
)

type winProxySnapshot struct {
	checkedAt time.Time
	enabled   bool
	server    string
	override  string
}

var (
	winProxyMu    sync.Mutex
	winProxyCache winProxySnapshot
)

// systemProxyFunc resolves HTTP proxy settings using standard environment variables
// first (HTTP_PROXY/HTTPS_PROXY/NO_PROXY), then falling back to Windows Internet
// Settings so system proxies (e.g. Clash/v2rayN/corporate proxy) work out of the box
// while strictly bypassing loopback hosts (local Ollama).
func systemProxyFunc(req *http.Request) (*url.URL, error) {
	if req == nil || req.URL == nil {
		return nil, nil
	}
	if u, err := http.ProxyFromEnvironment(req); u != nil || err != nil {
		return u, err
	}
	host := req.URL.Hostname()
	if isLoopbackHost(host) {
		return nil, nil
	}

	snap := readWindowsProxySnapshot()
	if !snap.enabled || snap.server == "" {
		return nil, nil
	}
	if shouldBypassWindowsProxy(host, snap.override) {
		return nil, nil
	}
	return parseWindowsProxyServer(snap.server, req.URL.Scheme), nil
}

func readWindowsProxySnapshot() winProxySnapshot {
	winProxyMu.Lock()
	defer winProxyMu.Unlock()
	if time.Since(winProxyCache.checkedAt) < 3*time.Second {
		return winProxyCache
	}
	snap := winProxySnapshot{checkedAt: time.Now()}
	k, err := registry.OpenKey(registry.CURRENT_USER, `Software\Microsoft\Windows\CurrentVersion\Internet Settings`, registry.QUERY_VALUE)
	if err == nil {
		defer k.Close()
		if en, _, err := k.GetIntegerValue("ProxyEnable"); err == nil && en != 0 {
			snap.enabled = true
		}
		if srv, _, err := k.GetStringValue("ProxyServer"); err == nil {
			snap.server = strings.TrimSpace(srv)
		}
		if ov, _, err := k.GetStringValue("ProxyOverride"); err == nil {
			snap.override = strings.TrimSpace(ov)
		}
	}
	winProxyCache = snap
	return snap
}
