package app

import (
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	goqr "github.com/piglig/go-qr/v2"

	"koma/internal/canvas"
	"koma/internal/qr"
)

func TestComputeQRPillLayoutNeverOverlapsToolbarOrExitsViewport(t *testing.T) {
	cases := []struct {
		name           string
		x0, y0, x1, y1 float32
		viewW, viewH   float32
		pillW          float32
		leftBadgeRight float32
		toolbar        ui.Rect
	}{
		{"normal_above_right", 140, 70, 740, 410, 860, 520, 290, 236, ui.Rect{X: 60, Y: 420, W: 740, H: 44}},
		{"near_top_edge", 140, 10, 740, 410, 860, 520, 290, 236, ui.Rect{X: 60, Y: 420, W: 740, H: 44}},
		{"narrow_selection_avoids_left_badge", 200, 90, 420, 320, 860, 520, 290, 296, ui.Rect{X: 60, Y: 330, W: 740, H: 44}},
		{"toolbar_above_selection", 140, 90, 740, 500, 860, 520, 290, 236, ui.Rect{X: 60, Y: 36, W: 740, H: 44}},
	}

	for _, tc := range cases {
		px, py := ComputeQRPillLayout(tc.x0, tc.y0, tc.x1, tc.y1, tc.viewW, tc.viewH, tc.pillW, tc.leftBadgeRight, tc.toolbar)
		if px < 16 || px+tc.pillW > tc.viewW-15 {
			t.Errorf("%s: pill X=[%.1f, %.1f] outside [16, %.1f]", tc.name, px, px+tc.pillW, tc.viewW-16)
		}
		if py < 16 || py+36 > tc.viewH-15 {
			t.Errorf("%s: pill Y=[%.1f, %.1f] outside [16, %.1f]", tc.name, py, py+36, tc.viewH-16)
		}
		overlapX := px < tc.toolbar.X+tc.toolbar.W && px+tc.pillW > tc.toolbar.X
		overlapY := py < tc.toolbar.Y+tc.toolbar.H && py+36 > tc.toolbar.Y
		if overlapX && overlapY {
			t.Errorf("%s: pill (%.1f,%.1f,%.1f,36) overlaps toolbar %+v", tc.name, px, py, tc.pillW, tc.toolbar)
		}
	}
}

func makeSampleWithQR(t *testing.T, payload string, lightBg bool) *image.RGBA {
	t.Helper()
	var base *image.RGBA
	if lightBg {
		base = image.NewRGBA(image.Rect(0, 0, 860, 520))
		for y := 0; y < 520; y++ {
			for x := 0; x < 860; x++ {
				base.SetRGBA(x, y, color.RGBA{246, 247, 249, 255})
			}
		}
	} else {
		base = GenerateSampleCanvas()
	}

	code, err := goqr.Encode(payload)
	if err != nil {
		t.Fatalf("encode QR: %v", err)
	}
	qrImg, err := code.Image(
		goqr.WithScale(6),
		goqr.WithQuietZone(2),
		goqr.WithForeground(color.RGBA{18, 18, 22, 255}),
		goqr.WithBackground(color.RGBA{255, 255, 255, 255}),
	)
	if err != nil {
		t.Fatalf("render QR: %v", err)
	}
	ox, oy := 345, 145
	qb := qrImg.Bounds()
	for y := 0; y < qb.Dy(); y++ {
		for x := 0; x < qb.Dx(); x++ {
			base.SetRGBA(ox+x, oy+y, qrImg.RGBAAt(x, y))
		}
	}
	return base
}

func TestOverlayQRPillAutoDetectsAndRendersActions(t *testing.T) {
	a := New()
	urlPayload := "https://github.com/Kutius/koma"
	img := makeSampleWithQR(t, urlPayload, false)
	ov := NewTestOverlayView(a, img, canvas.ToolSelect)
	opts := ui.TesterOptions{
		Preferences: ui.Preferences{ReduceMotion: true, ReduceTransparency: true},
	}
	if os.Getenv("KOMA_QR_QA_DIR") != "" {
		opts.Preferences.ReduceTransparency = false
	}

	tt := ui.NewTesterWith(ov.View, 860, 520, opts)

	// Wait briefly for the silent background QR goroutine to complete and drain on next frame.
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		tt.Move(10, 10)
		if _, ok := tt.Find("打开链接"); ok {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if _, ok := tt.Find("打开链接"); !ok {
		t.Fatalf("expected URL QR pill with 打开链接 button, got texts: %q", tt.Texts())
	}
	if _, ok := tt.Find("复制二维码"); !ok {
		t.Fatalf("expected URL QR pill with 复制二维码 button, got texts: %q", tt.Texts())
	}

	if dumpDir := os.Getenv("KOMA_QR_QA_DIR"); dumpDir != "" {
		saveQA := func(name string, im image.Image) {
			f, err := os.Create(filepath.Join(dumpDir, name))
			if err != nil {
				t.Fatalf("create %s: %v", name, err)
			}
			defer f.Close()
			_ = png.Encode(f, im)
		}
		tt.Move(12, 12) // let measuredQRW settle
		tt.Advance(250 * time.Millisecond)
		saveQA("qr_overlay_dark_url.png", tt.Image())

		// Light background URL QR preview
		imgLight := makeSampleWithQR(t, urlPayload, true)
		ovLight := NewTestOverlayView(a, imgLight, canvas.ToolSelect)
		ovLight.ApplyQRResultForTest(qr.Result{Text: urlPayload, URL: urlPayload})
		ttLight := ui.NewTesterWith(ovLight.View, 860, 520, opts)
		ttLight.Move(10, 10)
		saveQA("qr_overlay_light_url.png", ttLight.Image())

		// Plain text QR preview
		ovText := NewTestOverlayView(a, img, canvas.ToolSelect)
		ovText.ApplyQRResultForTest(qr.Result{Text: "WIFI:S:KomaStudio;T:WPA;P:opt1cal;;"})
		ttText := ui.NewTesterWith(ovText.View, 860, 520, opts)
		ttText.Move(10, 10)
		saveQA("qr_overlay_dark_text.png", ttText.Image())
	}

	// Plain-text QR must show only 复制二维码, never 打开链接.
	ovPlain := NewTestOverlayView(a, GenerateSampleCanvas(), canvas.ToolSelect)
	ovPlain.ApplyQRResultForTest(qr.Result{Text: "一帧清光，恰如其分"})
	ttPlain := ui.NewTesterWith(ovPlain.View, 860, 520, opts)
	if _, ok := ttPlain.Find("复制二维码"); !ok {
		t.Fatalf("expected plain-text QR pill to show 复制二维码 button")
	}
	if _, ok := ttPlain.Find("打开链接"); ok {
		t.Fatalf("plain-text QR pill must NOT show 打开链接 button")
	}
}
