package app

import (
	"fmt"
	"os"
	"testing"
	"time"

	"koma/internal/canvas"

	"github.com/egoist/mygo/ui"
)

func TestOverlayToolbarHorizontalTooltipSweep(t *testing.T) {
	a := New()
	// Exercise the full bar with persistent Undo/Redo so we verify tooltip continuity
	// across gaps, glassSep dividers, and disabled buttons.
	a.SetOverlayToolbarPreset(OverlayToolbarPresetFull)
	a.SetOverlayAutoHideUndo(false)
	sample := GenerateSampleCanvas()
	ov := NewTestOverlayView(a, sample, canvas.ToolSelect)

	tt := ui.NewTesterWith(ov.View, 1020, 520, ui.TesterOptions{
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
	rMore, ok := tt.Find("更多")
	if !ok {
		t.Fatalf("missing 更多 button on overlay toolbar")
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

	// 5. Cross the glassSep divider between 更多 and disabled 撤销, then onto 长截图:
	//    tooltip stays open over the separator and includes disabled 撤销.
	tt.Move(rMore.X+rMore.W/2, rMore.Y+rMore.H/2)
	tt.Advance(350 * time.Millisecond)
	if _, ok := tt.Find("自定义工具栏"); !ok {
		t.Fatalf("expected 自定义工具栏 tooltip on 更多 in Full mode, texts=%q", tt.Texts())
	}
	sepX := rMore.X + rMore.W + 6
	tt.Move(sepX, rMore.Y+rMore.H/2)
	tt.Advance(150 * time.Millisecond)
	if _, ok := tt.Find("自定义工具栏"); !ok {
		t.Fatalf("expected tooltip to stay open while crossing separator to 撤销, texts=%q", tt.Texts())
	}
	undoCenterX := rMore.X + rMore.W + 13 + 15
	tt.Move(undoCenterX, rMore.Y+rMore.H/2)
	if _, ok := tt.Find(primaryShortcutTip("撤销", "Z")); !ok {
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

func countText(texts []string, want string) int {
	n := 0
	for _, s := range texts {
		if s == want {
			n++
		}
	}
	return n
}

func TestHistoryDrawerButtonsGapDoesNotTriggerCardTooltip(t *testing.T) {
	a := New()
	sample := GenerateSampleCanvas()
	a.AddHistoryEntry(sample, "第一张截图")
	a.AddHistoryEntry(sample, "第二张截图")

	ed := NewEditorState(a)
	ed.historyOpen = true

	a.mu.Lock()
	first := a.history[0]
	second := a.history[1]
	a.mu.Unlock()
	card1Tip := fmt.Sprintf("%s · %d×%d · %s", first.Title, first.Width, first.Height, first.CapturedAt.Format("15:04:05"))
	card2Tip := fmt.Sprintf("%s · %d×%d · %s", second.Title, second.Width, second.Height, second.CapturedAt.Format("15:04:05"))

	tt := ui.NewTesterWith(ed.View, 1120, 720, ui.TesterOptions{
		Preferences: ui.Preferences{ReduceMotion: true, ReduceTransparency: true},
	})
	tt.Advance(250 * time.Millisecond)

	rCard1, ok := tt.Find(card1Tip)
	if !ok {
		t.Fatalf("missing first history card %q", card1Tip)
	}
	rCard2, ok := tt.Find(card2Tip)
	if !ok {
		t.Fatalf("missing second history card %q", card2Tip)
	}

	// Hover card 1 to reveal its 复制 / 贴图 / 移除 action buttons.
	tt.Move(rCard1.X+rCard1.W/2, rCard1.Y+rCard1.H-14)
	rCopy, ok := tt.Find("复制")
	if !ok {
		t.Fatalf("expected 复制 button to appear on hovered history card")
	}
	rPin, ok := tt.Find("贴图")
	if !ok {
		t.Fatalf("expected 贴图 button to appear on hovered history card")
	}
	rTrash, ok := tt.Find("移除")
	if !ok {
		t.Fatalf("expected 移除 button to appear on hovered history card")
	}

	// Note: card has Label(card1Tip) (count=1) and each mini button has Label("复制"/"贴图"/"移除") (count=1).
	// A visible tooltip adds a second text entry (count=2).

	// 1. Hover 复制 until its tooltip appears.
	tt.Move(rCopy.X+rCopy.W/2, rCopy.Y+rCopy.H/2)
	tt.Advance(600 * time.Millisecond)
	if countText(tt.Texts(), "复制") < 2 {
		t.Fatalf("expected 复制 tooltip visible, texts=%q", tt.Texts())
	}
	if countText(tt.Texts(), card1Tip) > 1 {
		t.Fatalf("card tooltip must not show while hovering action button 复制")
	}

	// 2. Move into the 4px gap between 复制 and 贴图:
	//    复制 tooltip stays open calmly; card tooltip MUST NOT trigger or jump!
	gap1X := (rCopy.X + rCopy.W + rPin.X) * 0.5
	tt.Move(gap1X, rCopy.Y+rCopy.H/2)
	tt.Advance(140 * time.Millisecond)
	if countText(tt.Texts(), "复制") < 2 {
		t.Fatalf("expected 复制 tooltip to stay visible in gap between 复制 and 贴图, texts=%q", tt.Texts())
	}
	if countText(tt.Texts(), card1Tip) > 1 {
		t.Fatalf("card tooltip unexpectedly triggered in gap between 复制 and 贴图")
	}

	// 3. Land on 贴图 -> switches immediately to 贴图 without card tooltip interference.
	tt.Move(rPin.X+rPin.W/2, rPin.Y+rPin.H/2)
	if countText(tt.Texts(), "贴图") < 2 {
		t.Fatalf("expected immediate switch to 贴图 tooltip, texts=%q", tt.Texts())
	}
	if countText(tt.Texts(), card1Tip) > 1 {
		t.Fatalf("card tooltip must not show while hovering 贴图")
	}

	// 4. Curved upward arc into the bottom of the thumbnail for 80ms (< out-of-bar grace)
	//    while sweeping from 贴图 to 移除: 贴图 stays open and card tooltip stays suppressed.
	tt.Move((rPin.X+rTrash.X)*0.5, rPin.Y-10)
	tt.Advance(80 * time.Millisecond)
	if countText(tt.Texts(), "贴图") < 2 {
		t.Fatalf("expected 贴图 tooltip to survive brief curved arc toward 移除, texts=%q", tt.Texts())
	}
	if countText(tt.Texts(), card1Tip) > 1 {
		t.Fatalf("card tooltip must stay suppressed during brief curved arc above action buttons")
	}

	// 5. Land on 移除 -> switches immediately to 移除.
	tt.Move(rTrash.X+rTrash.W/2, rTrash.Y+rTrash.H/2)
	if countText(tt.Texts(), "移除") < 2 {
		t.Fatalf("expected immediate switch to 移除 tooltip, texts=%q", tt.Texts())
	}

	// 6. Clicking the empty gap between 复制 and 贴图 must NOT accidentally load the card into Studio.
	tt.Press(gap1X, rCopy.Y+rCopy.H/2)
	tt.Release(gap1X, rCopy.Y+rCopy.H/2)
	if ed.baseImg != nil {
		t.Fatalf("clicking gap between history action buttons should not open card in editor")
	}

	// 7. Leaving card 1 completely and hovering card 2's thumbnail cleanly shows card 2's tooltip
	//    (verifies ReleaseTooltipGroup cleared stale window ownership when card 1 unmounted actions).
	tt.Move(rCard2.X+rCard2.W/2, rCard2.Y+30)
	tt.Advance(700 * time.Millisecond)
	if countText(tt.Texts(), card2Tip) < 2 {
		t.Fatalf("expected card 2 thumbnail tooltip %q after leaving card 1, texts=%q", card2Tip, tt.Texts())
	}
}
