package plugin

import (
	"encoding/json"
	"image"
	"net/url"
	"strings"
)

const (
	// MaxWireLineBytes caps one NDJSON RPC line from a child process (32 MiB)
	// so a misbehaving plugin cannot force unbounded host allocation.
	MaxWireLineBytes = 32 << 20

	RPCMethodInvoke   = "plugin.invoke"
	RPCMethodShutdown = "host.shutdown"
)

// RPCRequest is a line-delimited JSON-RPC 2.0 request over stdio.
type RPCRequest struct {
	JSONRPC string `json:"jsonrpc"`
	ID      int64  `json:"id"`
	Method  string `json:"method"`
	Params  any    `json:"params,omitempty"`
}

// RPCError carries a structured JSON-RPC 2.0 error payload.
type RPCError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

func (e *RPCError) Error() string {
	if e == nil {
		return ""
	}
	return e.Message
}

// RPCResponse is a line-delimited JSON-RPC 2.0 response over stdio.
type RPCResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      int64           `json:"id"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *RPCError       `json:"error,omitempty"`
}

// ImagePayload describes a captured or edited image passed to a plugin.
// Simple plugins consume PNGPath; high-throughput image processors may read
// raw RGBA pixels directly from Windows named shared memory (SHMName).
type ImagePayload struct {
	PNGPath string `json:"png_path,omitempty"`
	SHMName string `json:"shm_name,omitempty"`
	Width   int    `json:"width,omitempty"`
	Height  int    `json:"height,omitempty"`
	Stride  int    `json:"stride,omitempty"`
}

// InvokeParams is sent to a plugin (or to koma-js-host for JS/TS plugins).
type InvokeParams struct {
	PluginID      string            `json:"plugin_id"`
	PluginDir     string            `json:"plugin_dir"`
	Entry         string            `json:"entry"`
	Slot          Slot              `json:"slot"`
	Text          string            `json:"text,omitempty"`
	SelectedText  string            `json:"selected_text,omitempty"`
	Image         *ImagePayload     `json:"image,omitempty"`
	Settings      map[string]any    `json:"settings,omitempty"`
	Secrets       map[string]string `json:"secrets,omitempty"`
	Permissions   Permissions       `json:"permissions,omitempty"`
	TimeoutMS     int               `json:"timeout_ms,omitempty"`
	MemoryLimitMB int               `json:"memory_limit_mb,omitempty"`
	Locale        string            `json:"locale,omitempty"`
}

// RedactionRect is a pixel-space bounding box returned by redact.detector plugins.
type RedactionRect struct {
	X int `json:"x"`
	Y int `json:"y"`
	W int `json:"w"`
	H int `json:"h"`
}

// ToImageRect converts a RedactionRect into a standard image.Rectangle.
func (r RedactionRect) ToImageRect() image.Rectangle {
	if r.W <= 0 || r.H <= 0 {
		return image.Rectangle{}
	}
	return image.Rect(r.X, r.Y, r.X+r.W, r.Y+r.H)
}

// InvokeResult defines Host-Owned UI actions returned by a plugin.
// Plugins never draw directly onto MyGo/D3D11; Koma interprets these declarative outputs.
type InvokeResult struct {
	Toast            string          `json:"toast,omitempty"`
	CopyText         string          `json:"copy_text,omitempty"`
	CopyImagePath    string          `json:"copy_image_path,omitempty"`
	ReplaceImagePath string          `json:"replace_image_path,omitempty"`
	OpenURL          string          `json:"open_url,omitempty"`
	CardTitle        string          `json:"card_title,omitempty"`
	CardText         string          `json:"card_text,omitempty"`
	Redactions       []RedactionRect `json:"redactions,omitempty"`
}

// SanitizedOpenURL returns a validated http/https URL or "" if unsafe.
func (r InvokeResult) SanitizedOpenURL() string {
	raw := strings.TrimSpace(r.OpenURL)
	if raw == "" {
		return ""
	}
	u, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	switch strings.ToLower(u.Scheme) {
	case "http", "https":
		if u.Host == "" {
			return ""
		}
		return u.String()
	default:
		return ""
	}
}
