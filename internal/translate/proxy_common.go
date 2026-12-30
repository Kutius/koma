package translate

import (
	"net"
	"net/url"
	"strings"
)

func isLoopbackHost(host string) bool {
	h := strings.ToLower(strings.TrimSpace(host))
	if h == "" || h == "localhost" || h == "127.0.0.1" || h == "::1" {
		return true
	}
	if ip := net.ParseIP(h); ip != nil && ip.IsLoopback() {
		return true
	}
	return false
}

// parseWindowsProxyServer parses both single-proxy ("127.0.0.1:7890") and
// per-scheme ("http=127.0.0.1:7890;https=127.0.0.1:7890;socks=127.0.0.1:7891")
// values from Windows Internet Settings.
func parseWindowsProxyServer(server, reqScheme string) *url.URL {
	raw := strings.TrimSpace(server)
	if raw == "" {
		return nil
	}
	reqScheme = strings.ToLower(strings.TrimSpace(reqScheme))
	if reqScheme == "" {
		reqScheme = "https"
	}

	var chosen string
	if strings.Contains(raw, "=") {
		byScheme := map[string]string{}
		for _, part := range strings.Split(raw, ";") {
			part = strings.TrimSpace(part)
			k, v, ok := strings.Cut(part, "=")
			if !ok {
				continue
			}
			byScheme[strings.ToLower(strings.TrimSpace(k))] = strings.TrimSpace(v)
		}
		if v := byScheme[reqScheme]; v != "" {
			chosen = v
		} else if v := byScheme["https"]; v != "" {
			chosen = v
		} else if v := byScheme["http"]; v != "" {
			chosen = v
		} else if v := byScheme["socks"]; v != "" {
			chosen = "socks5://" + strings.TrimPrefix(v, "socks5://")
		}
	} else {
		chosen = raw
	}

	chosen = strings.TrimSpace(chosen)
	if chosen == "" {
		return nil
	}
	if !strings.Contains(chosen, "://") {
		chosen = "http://" + chosen
	}
	u, err := url.Parse(chosen)
	if err != nil || u.Host == "" {
		return nil
	}
	return u
}

// shouldBypassWindowsProxy evaluates Windows ProxyOverride semicolon-separated rules
// such as "localhost;127.*;192.168.*;*.corp.local;<local>".
func shouldBypassWindowsProxy(host, override string) bool {
	h := strings.ToLower(strings.TrimSpace(host))
	if h == "" || isLoopbackHost(h) {
		return true
	}
	if strings.TrimSpace(override) == "" {
		return false
	}
	for _, rawRule := range strings.Split(override, ";") {
		rule := strings.ToLower(strings.TrimSpace(rawRule))
		if rule == "" {
			continue
		}
		if rule == "<local>" {
			if !strings.Contains(h, ".") {
				return true
			}
			continue
		}
		if wildcardMatch(rule, h) {
			return true
		}
	}
	return false
}

func wildcardMatch(pattern, s string) bool {
	if pattern == "*" {
		return true
	}
	parts := strings.Split(pattern, "*")
	if len(parts) == 1 {
		return pattern == s
	}
	if parts[0] != "" && !strings.HasPrefix(s, parts[0]) {
		return false
	}
	s = s[len(parts[0]):]
	last := parts[len(parts)-1]
	if last != "" {
		if !strings.HasSuffix(s, last) {
			return false
		}
		s = s[:len(s)-len(last)]
	}
	for _, mid := range parts[1 : len(parts)-1] {
		if mid == "" {
			continue
		}
		idx := strings.Index(s, mid)
		if idx < 0 {
			return false
		}
		s = s[idx+len(mid):]
	}
	return true
}
