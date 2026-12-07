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
func (r Result) IsURL() bool { return r.URL != "" }

// DisplayText returns a compact single-line preview of the payload suitable for floating glass pills.
func (r Result) DisplayText(maxRunes int) string {
	s := r.Text
	if r.URL != "" {
		s = strings.TrimSuffix(strings.TrimPrefix(strings.TrimPrefix(s, "https://"), "http://"), "/")
	}
	s = strings.Join(strings.Fields(s), " ")
	runes := []rune(s)
	if maxRunes <= 0 || len(runes) <= maxRunes {
		return s
	}
	if maxRunes == 1 {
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
func Decode(img image.Image) (Result, bool) { return DecodeContext(context.Background(), img) }

// DecodeContext detects and decodes a QR code inside img and stops promptly when ctx is canceled.
// If the direct pass misses (e.g. tight crop missing quiet zone), it retries with light then dark borders.
func DecodeContext(ctx context.Context, img image.Image) (Result, bool) {
	if img == nil || ctx.Err() != nil {
		return Result{}, false
	}
	b := img.Bounds()
	if b.Dx() < minQRDim || b.Dy() < minQRDim {
		return Result{}, false
	}

	scanImg := maybeDownscale(img)
	borders := []*color.RGBA{nil, {R: 255, G: 255, B: 255, A: 255}, {R: 18, G: 18, B: 22, A: 255}}
	for _, border := range borders {
		if ctx.Err() != nil {
			return Result{}, false
		}
		cand := scanImg
		if border != nil {
			cand = padBorder(scanImg, *border)
		}
		if res, err := goqr.DecodeContext(ctx, cand); err == nil && res != nil {
			if text := strings.TrimSpace(res.Text); text != "" {
				return Result{Text: text, URL: safeHTTPURL(text)}, true
			}
		}
	}
	return Result{}, false
}

func safeHTTPURL(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" || strings.ContainsAny(s, "\r\n\t ") {
		return ""
	}
	u, err := url.Parse(s)
	if err != nil || u.Host == "" {
		return ""
	}
	if scheme := strings.ToLower(u.Scheme); scheme != "http" && scheme != "https" {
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
	for y := range dstH {
		sy := b.Min.Y + y*h/dstH
		dOff := y * out.Stride
		for x := range dstW {
			sx := b.Min.X + x*w/dstW
			p := dOff + x*4
			if isRGBA {
				sOff := (sy-rgbaSrc.Rect.Min.Y)*rgbaSrc.Stride + (sx-rgbaSrc.Rect.Min.X)*4
				copy(out.Pix[p:p+4], rgbaSrc.Pix[sOff:sOff+4])
			} else {
				c := color.RGBAModel.Convert(img.At(sx, sy)).(color.RGBA)
				out.Pix[p], out.Pix[p+1], out.Pix[p+2], out.Pix[p+3] = c.R, c.G, c.B, c.A
			}
		}
	}
	return out
}

func padBorder(img image.Image, border color.RGBA) *image.RGBA {
	b := img.Bounds()
	out := image.NewRGBA(image.Rect(0, 0, b.Dx()+quietZonePx*2, b.Dy()+quietZonePx*2))
	draw.Draw(out, out.Bounds(), &image.Uniform{C: border}, image.Point{}, draw.Src)
	draw.Draw(out, image.Rect(quietZonePx, quietZonePx, quietZonePx+b.Dx(), quietZonePx+b.Dy()), img, b.Min, draw.Src)
	return out
}
