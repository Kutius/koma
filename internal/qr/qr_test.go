package qr

import (
	"context"
	"image"
	"image/color"
	"testing"

	goqr "github.com/piglig/go-qr/v2"
)

func makeTestQR(t *testing.T, text string, quietZone int, invert bool, rounded bool) *image.RGBA {
	t.Helper()
	code, err := goqr.Encode(text)
	if err != nil {
		t.Fatalf("encode QR %q: %v", text, err)
	}
	fg := color.RGBA{18, 18, 22, 255}
	bg := color.RGBA{255, 255, 255, 255}
	if invert {
		fg, bg = color.RGBA{244, 244, 248, 255}, color.RGBA{18, 18, 22, 255}
	}
	opts := []goqr.RenderOption{
		goqr.WithScale(6),
		goqr.WithQuietZone(quietZone),
		goqr.WithForeground(fg),
		goqr.WithBackground(bg),
	}
	if rounded {
		opts = append(opts, goqr.WithModuleShape(goqr.ModuleRounded))
	}
	img, err := code.Image(opts...)
	if err != nil {
		t.Fatalf("render QR %q: %v", text, err)
	}
	return img
}

func TestDecodeStandardURLTightCropAndStyled(t *testing.T) {
	want := "https://github.com/Kutius/koma"

	// Standard margin
	res, ok := Decode(makeTestQR(t, want, 4, false, false))
	if !ok {
		t.Fatalf("expected standard URL QR to decode")
	}
	if res.Text != want || !res.IsURL() || res.URL != want {
		t.Fatalf("got %+v, want URL %q", res, want)
	}
	if disp := res.DisplayText(32); disp != "github.com/Kutius/koma" {
		t.Fatalf("unexpected DisplayText: %q", disp)
	}

	// Zero-margin tight crop (common when users drag right to the QR corners)
	resTight, ok := Decode(makeTestQR(t, want, 0, false, false))
	if !ok || resTight.Text != want {
		t.Fatalf("expected zero-margin tight crop QR to decode, got ok=%v res=%+v", ok, resTight)
	}

	// Styled rounded modules
	resStyled, ok := Decode(makeTestQR(t, want, 3, false, true))
	if !ok || resStyled.Text != want {
		t.Fatalf("expected rounded-module styled QR to decode, got ok=%v res=%+v", ok, resStyled)
	}
}

func TestDecodeDarkModeInvertedAndUTF8Text(t *testing.T) {
	want := "一帧清光，恰如其分"
	res, ok := Decode(makeTestQR(t, want, 2, true, false))
	if !ok {
		t.Fatalf("expected dark-mode inverted UTF-8 QR to decode")
	}
	if res.Text != want {
		t.Fatalf("got %q, want %q", res.Text, want)
	}
	if res.IsURL() {
		t.Fatalf("plain Chinese text should not be classified as URL: %+v", res)
	}

	// Tightly cropped inverted dark-mode QR
	resTightDark, ok := Decode(makeTestQR(t, want, 0, true, false))
	if !ok || resTightDark.Text != want {
		t.Fatalf("expected tightly cropped inverted QR to decode, got ok=%v res=%+v", ok, resTightDark)
	}
}

func TestUnsafeSchemesNeverClassifiedAsURL(t *testing.T) {
	for _, raw := range []string{
		"javascript:alert(1)",
		"file:///C:/Windows/win.ini",
		"cmd://calc.exe",
		"https://example.com/has space",
	} {
		res, ok := Decode(makeTestQR(t, raw, 2, false, false))
		if !ok {
			t.Fatalf("expected payload %q to decode as text", raw)
		}
		if res.IsURL() {
			t.Fatalf("unsafe payload %q must NOT be classified as openable URL", raw)
		}
	}
}

func TestDecodeCanceledContextAndNonQR(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, ok := DecodeContext(ctx, makeTestQR(t, "https://github.com/Kutius/koma", 2, false, false)); ok {
		t.Fatalf("expected canceled context to return false immediately")
	}

	blank := image.NewRGBA(image.Rect(0, 0, 200, 200))
	for i := 0; i < len(blank.Pix); i += 4 {
		blank.Pix[i], blank.Pix[i+1], blank.Pix[i+2], blank.Pix[i+3] = 240, 240, 242, 255
	}
	if res, ok := Decode(blank); ok {
		t.Fatalf("expected blank image not to decode, got %+v", res)
	}
	if _, ok := Decode(image.NewRGBA(image.Rect(0, 0, 10, 10))); ok {
		t.Fatalf("expected tiny image not to decode")
	}
	if _, ok := Decode(nil); ok {
		t.Fatalf("expected nil image not to decode")
	}
}
