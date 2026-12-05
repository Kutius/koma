package qr

import (
	"context"
	"image"
	"image/color"
	"image/draw"
	"net/url"
	"strings"

	goqr "github.com/piglig/go-qr/v2"
)

// Result holds a decoded QR code payload and safe URL classification.
type Result struct {
	Text string // Full decoded payload (trimmed)
	URL  string // Non-empty only for validated http/https URLs
}

// IsURL reports whether the decoded payload is a safe http/https URL.
func (r Result) IsURL() bool {
	return r.URL != ""
}

// DisplayText returns a compact single-line preview of the payload suitable for
// floating glass pills.
func (r Result) DisplayText(maxRunes int) string {
	s := r.Text
	if r.URL != "" {
		s = strings.TrimPrefix(s, "https://")
		s = strings.TrimPrefix(s, "http://")
		s = strings.TrimSuffix(s, "/")
	}
	s = strings.Join(strings.Fields(s), " ")
	if maxRunes <= 0 {
		return s
	}
	runes := []rune(s)
	if len(runes) <= maxRunes {
		return s
	}
	if maxRunes <= 1 {
		return "…"
	}
	return string(runes[:maxRunes-1]) + "…"
}

const (
	minQRDim       = 24
	maxScanLongDim = 1600
	quietZonePx    = 16
)

// Decode detects and decodes a QR code inside img completely offline using pure Go.
func Decode(img image.Image) (Result, bool) {
	return DecodeContext(context.Background(), img)
}

// DecodeContext detects and decodes a QR code inside img using piglig/go-qr/v2
// (zero external dependencies, native inverted/styled/soft-decision support) and
// stops promptly when ctx is canceled. If the first pass misses (for example on a
// zero-margin tightly cropped screenshot), it retries with a synthetic quiet zone.
func DecodeContext(ctx context.Context, img image.Image) (Result, bool) {
	if img == nil || ctx.Err() != nil {
		return Result{}, false
	}
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	if w < minQRDim || h < minQRDim {
		return Result{}, false
	}

	// Fast path: decode directly (downscaled only if oversized) with zero extra border copy.
	scanImg := maybeDownscale(img)
	if res, err := goqr.DecodeContext(ctx, scanImg); err == nil && res != nil {
		if text := strings.TrimSpace(res.Text); text != "" {
			return classifyResult(text), true
		}
	}
	if ctx.Err() != nil {
		return Result{}, false
	}

	// Fallback for tight crops that clipped the QR quiet zone: pad a light border
	// (normal dark-on-light QR) and, if needed, a dark border (inverted dark-mode QR).
	paddedLight := padBorder(scanImg, color.RGBA{255, 255, 255, 255})
	if res, err := goqr.DecodeContext(ctx, paddedLight); err == nil && res != nil {
		if text := strings.TrimSpace(res.Text); text != "" {
			return classifyResult(text), true
		}
	}
	if ctx.Err() != nil {
		return Result{}, false
	}

	paddedDark := padBorder(scanImg, color.RGBA{18, 18, 22, 255})
	if res, err := goqr.DecodeContext(ctx, paddedDark); err == nil && res != nil {
		if text := strings.TrimSpace(res.Text); text != "" {
			return classifyResult(text), true
		}
	}
	return Result{}, false
}

func classifyResult(text string) Result {
	return Result{
		Text: text,
		URL:  safeHTTPURL(text),
	}
}

// safeHTTPURL returns text if and only if it is a well-formed http/https URL
// with a non-empty host. All other schemes (file, javascript, custom protocols)
// are rejected so opening a scanned QR link can never execute local commands.
func safeHTTPURL(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" || strings.ContainsAny(s, "\r\n\t ") {
		return ""
	}
	u, err := url.Parse(s)
	if err != nil {
		return ""
	}
	scheme := strings.ToLower(u.Scheme)
	if (scheme != "http" && scheme != "https") || u.Host == "" {
		return ""
	}
	return s
}

func maybeDownscale(img image.Image) image.Image {
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	long := max(w, h)
	if long <= maxScanLongDim {
		return img
	}
	scale := float64(maxScanLongDim) / float64(long)
	dstW := max(minQRDim, int(float64(w)*scale+0.5))
	dstH := max(minQRDim, int(float64(h)*scale+0.5))
	out := image.NewRGBA(image.Rect(0, 0, dstW, dstH))
	rgbaSrc, isRGBA := img.(*image.RGBA)
	for y := 0; y < dstH; y++ {
		sy := b.Min.Y + y*h/dstH
		dOff := y * out.Stride
		if isRGBA {
			sRow := (sy - rgbaSrc.Rect.Min.Y) * rgbaSrc.Stride
			for x := 0; x < dstW; x++ {
				sx := b.Min.X + x*w/dstW
				sOff := sRow + (sx-rgbaSrc.Rect.Min.X)*4
				copy(out.Pix[dOff+x*4:dOff+x*4+4], rgbaSrc.Pix[sOff:sOff+4])
			}
		} else {
			for x := 0; x < dstW; x++ {
				sx := b.Min.X + x*w/dstW
				c := color.RGBAModel.Convert(img.At(sx, sy)).(color.RGBA)
				p := dOff + x*4
				out.Pix[p], out.Pix[p+1], out.Pix[p+2], out.Pix[p+3] = c.R, c.G, c.B, c.A
			}
		}
	}
	return out
}

func padBorder(img image.Image, border color.RGBA) *image.RGBA {
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	out := image.NewRGBA(image.Rect(0, 0, w+quietZonePx*2, h+quietZonePx*2))
	draw.Draw(out, out.Bounds(), &image.Uniform{C: border}, image.Point{}, draw.Src)
	draw.Draw(out, image.Rect(quietZonePx, quietZonePx, quietZonePx+w, quietZonePx+h), img, b.Min, draw.Src)
	return out
}
