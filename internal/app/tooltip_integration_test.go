package app

import (
	"os"
	"testing"
	"time"

	"koma/internal/canvas"

	"github.com/egoist/mygo/ui"
)

func TestOverlayToolbarHorizontalTooltipSweep(t *testing.T) {
	a := New()
	sample := GenerateSampleCanvas()
	ov := NewTestOverlayView(a, sample, canvas.ToolSelect)

	tt := ui.NewTesterWith(ov.View, 860, 520, ui.TesterOptions{
		Preferences: ui.Preferences{ReduceMotion: false, ReduceTransparency: true},
	})
	// Let the toolbar measure its width and finish its appear transition.
	tt.Advance(250 * time.Millisecond)

	rRect, ok := tt.Find("矩形")
	if !ok {
		t.Fatalf("missing 矩形 button on overlay toolbar")
	}
	rEll, ok := tt.Find("椭圆")
	if !ok {
		t.Fatalf("missing 椭圆 button on overlay toolbar")
	}
	rArrow, ok := tt.Find("箭头")
	if !ok {
		t.Fatalf("missing 箭头 button on overlay toolbar")
	}
	rMeasure, ok := tt.Find("测距")
	if !ok {
		t.Fatalf("missing 测距 button on overlay toolbar")
	}
	rLong, ok := tt.Find("长截图")
	if !ok {
		t.Fatalf("missing 长截图 button on overlay toolbar")
	}

	// 1. Cold hover on 矩形 opens tooltip after hover intent delay.
	tt.Move(rRect.X+rRect.W/2, rRect.Y+rRect.H/2)
	tt.Advance(600 * time.Millisecond)
	tipRect, ok := tt.Find("矩形 (R)")
	if !ok {
		t.Fatalf("expected 矩形 (R) tooltip after hover intent, texts=%q", tt.Texts())
	}

	// 2. Cross the 2px gap between 矩形 and 椭圆: tooltip remains continuously visible.
	gapX := (rRect.X + rRect.W + rEll.X) * 0.5
	tt.Move(gapX, rRect.Y+rRect.H/2)
	tt.Advance(120 * time.Millisecond)
	if _, ok := tt.Find("矩形 (R)"); !ok {
		t.Fatalf("expected tooltip to stay open across gap between 矩形 and 椭圆, texts=%q", tt.Texts())
	}

	// 3. Enter 椭圆 -> switches immediately without re-waiting cold delay.
	tt.Move(rEll.X+rEll.W/2, rEll.Y+rEll.H/2)
	if _, ok := tt.Find("椭圆 (O)"); !ok {
		t.Fatalf("expected immediate switch to 椭圆 (O), texts=%q", tt.Texts())
	}

	// 4. Sweep right to 箭头 -> glides horizontally to the right of 矩形.
	tt.Move(rArrow.X+rArrow.W/2, rArrow.Y+rArrow.H/2)
	tt.Advance(40 * time.Millisecond)
	tipMid, ok := tt.Find("箭头 (A)")
	if !ok {
		t.Fatalf("expected 箭头 (A) mid-glide, texts=%q", tt.Texts())
	}
	tt.Advance(350 * time.Millisecond)
	tipEnd, ok := tt.Find("箭头 (A)")
	if !ok {
		t.Fatalf("expected 箭头 (A) settled, texts=%q", tt.Texts())
	}
	if !(tipMid.X > tipRect.X && tipEnd.X >= tipMid.X) {
		t.Fatalf("expected rightward glide from 矩形 to 箭头: rectX=%.1f midX=%.1f endX=%.1f", tipRect.X, tipMid.X, tipEnd.X)
	}

	// 5. Cross the glassSep divider between 测距 and disabled 撤销, then onto 长截图:
	//    tooltip stays open over the separator and includes disabled 撤销.
	tt.Move(rMeasure.X+rMeasure.W/2, rMeasure.Y+rMeasure.H/2)
	tt.Advance(350 * time.Millisecond)
	if _, ok := tt.Find("测距 (M)"); !ok {
		t.Fatalf("expected 测距 (M) tooltip, texts=%q", tt.Texts())
	}
	sepX := rMeasure.X + rMeasure.W + 6
	tt.Move(sepX, rMeasure.Y+rMeasure.H/2)
	tt.Advance(150 * time.Millisecond)
	if _, ok := tt.Find("测距 (M)"); !ok {
		t.Fatalf("expected tooltip to stay open while crossing separator to 撤销, texts=%q", tt.Texts())
	}
	undoCenterX := rMeasure.X + rMeasure.W + 13 + 15
	tt.Move(undoCenterX, rMeasure.Y+rMeasure.H/2)
	if _, ok := tt.Find("撤销 (Ctrl+Z)"); !ok {
		t.Fatalf("expected disabled 撤销 button to display tooltip continuously, texts=%q", tt.Texts())
	}
	tt.Move(rLong.X+rLong.W/2, rLong.Y+rLong.H/2)
	if _, ok := tt.Find("滚动长截图 (L)"); !ok {
		t.Fatalf("expected tooltip switch to 滚动长截图 (L), texts=%q", tt.Texts())
	}

	// Settle on 箭头 and optionally capture preview PNG for visual inspection.
	if dumpDir := os.Getenv("KOMA_PREVIEW_DIR"); dumpDir != "" {
		tt.Move(rArrow.X+rArrow.W/2, rArrow.Y+rArrow.H/2)
		tt.Advance(350 * time.Millisecond)
		savePreview(t, dumpDir, "v3_tooltip_hover_overlay.png", tt.Image())
	}
}
