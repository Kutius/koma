package glasswork

import (
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

func buildTestTooltipBarView(onPress func(int)) func(*ui.Context) {
	items := []struct {
		label string
		tip   string
		dis   bool
	}{
		{"A", "工具甲", false},
		{"B", "工具乙", false},
		{"C", "工具丙（已禁用）", true},
		{"D", "工具丁", false},
	}
	return func(c *ui.Context) {
		c.SetTheme(ui.DarkTheme())
		ui.Box(c).Fill().Children(func() {
			bar := ui.Row(c.Key("test-bar")).
				Absolute().Left(80).Top(80).Height(40).
				Padding(4, 8, 4, 8).Gap(10).AlignItems(ui.Center)
			bar.Clicked()
			WithTooltipGroup(c, bar, "test-bar", func() {
				for idx, it := range items {
					if idx == 2 {
						ui.Box(c).Size(1, 18).Margin(0, 4, 0, 4)
					}
					if it.dis {
						b := ui.Box(c.Key("btn-"+it.label)).Size(32, 32).Center().Label(it.label)
						AttachTooltipDisabled(c, b, it.tip)
						b.Children(func() { ui.Text(c, it.label) })
						continue
					}
					b := ui.Box(c.Key("btn-"+it.label)).Size(32, 32).Center().Role(ui.RoleButton).Label(it.label)
					AttachTooltip(c, b, it.tip)
					b.Children(func() { ui.Text(c, it.label) })
					if b.Clicked() && onPress != nil {
						onPress(idx)
					}
				}
			})
		})
	}
}

func TestTooltipGroupGapGraceAndCurvedArcTolerance(t *testing.T) {
	tt := ui.NewTesterWith(buildTestTooltipBarView(nil), 420, 200, ui.TesterOptions{
		Preferences: ui.Preferences{ReduceMotion: true, ReduceTransparency: true},
	})

	rA, ok := tt.Find("A")
	if !ok {
		t.Fatalf("missing button A")
	}
	rB, ok := tt.Find("B")
	if !ok {
		t.Fatalf("missing button B")
	}
	rC, ok := tt.Find("C")
	if !ok {
		t.Fatalf("missing button C")
	}
	rD, ok := tt.Find("D")
	if !ok {
		t.Fatalf("missing button D")
	}

	// 1. Cold entry: hover A for 260ms, twitch into the gap inside the bar for 50ms
	//    (< tooltipEntryGapTolerance), return to A -> remaining wait still opens tooltip.
	tt.Move(rA.X+rA.W/2, rA.Y+rA.H/2)
	tt.Advance(260 * time.Millisecond)
	if _, shown := tt.Find("工具甲"); shown {
		t.Fatalf("tooltip opened prematurely before hover intent delay")
	}
	gapX := (rA.X + rA.W + rB.X) * 0.5
	tt.Move(gapX, rA.Y+rA.H/2)
	tt.Advance(50 * time.Millisecond)
	tt.Move(rA.X+rA.W/2, rA.Y+rA.H/2)
	tt.Advance(280 * time.Millisecond)
	if _, shown := tt.Find("工具甲"); !shown {
		t.Fatalf("expected tooltip 工具甲 to open after micro-gap entry tolerance")
	}

	// 2. In-bar gap grace: move into gap between A and B for 160ms (< 260ms) -> tooltip stays visible!
	tt.Move(gapX, rA.Y+rA.H/2)
	tt.Advance(160 * time.Millisecond)
	if _, shown := tt.Find("工具甲"); !shown {
		t.Fatalf("expected tooltip to stay visible while crossing in-bar gap")
	}

	// Enter B -> switches immediately without re-waiting delay.
	tt.Move(rB.X+rB.W/2, rB.Y+rB.H/2)
	if _, shown := tt.Find("工具乙"); !shown {
		t.Fatalf("expected immediate switch to 工具乙 after gap")
	}

	// Cross separator onto disabled item C -> tooltip stays continuous and shows C's tip.
	tt.Move(rC.X+rC.W/2, rC.Y+rC.H/2)
	if _, shown := tt.Find("工具丙（已禁用）"); !shown {
		t.Fatalf("expected disabled item C to participate in horizontal tooltip sweep")
	}

	// 3. Curved arc out-of-bar tolerance: dip outside bar vertically for 90ms (< 140ms),
	//    then land on D -> tooltip never closed and switches straight to D.
	tt.Move(rC.X+rC.W/2, rC.Y+rC.H+20)
	tt.Advance(90 * time.Millisecond)
	if _, shown := tt.Find("工具丙（已禁用）"); !shown {
		t.Fatalf("expected tooltip to survive brief 90ms curved arc outside bar")
	}
	tt.Move(rD.X+rD.W/2, rD.Y+rD.H/2)
	if _, shown := tt.Find("工具丁"); !shown {
		t.Fatalf("expected immediate switch to 工具丁 after brief arc")
	}

	// 4. Leaving bar past exit grace hides tooltip cleanly, and warm re-entry opens immediately.
	tt.Move(10, 10)
	tt.Advance(180 * time.Millisecond)
	if _, shown := tt.Find("工具丁"); shown {
		t.Fatalf("expected tooltip to close after leaving bar past exit grace")
	}
	tt.Move(rA.X+rA.W/2, rA.Y+rA.H/2)
	if _, shown := tt.Find("工具甲"); !shown {
		t.Fatalf("expected warm re-entry within 400ms to reopen tooltip immediately")
	}
}

func TestTooltipGroupDirectionalGlideAndDisplacement(t *testing.T) {
	tt := ui.NewTesterWith(buildTestTooltipBarView(nil), 420, 200, ui.TesterOptions{
		Preferences: ui.Preferences{ReduceMotion: false, ReduceTransparency: true},
	})

	rA, _ := tt.Find("A")
	rD, _ := tt.Find("D")

	// Cold open on A and let settle.
	tt.Move(rA.X+rA.W/2, rA.Y+rA.H/2)
	tt.Advance(600 * time.Millisecond)
	tipA, ok := tt.Find("工具甲")
	if !ok {
		t.Fatalf("expected 工具甲 tooltip visible")
	}

	// Sweep left -> right from A to D: tooltip must glide progressively rightward (not teleport instantly)
	// and arrive centered near D.
	tt.Move(rD.X+rD.W/2, rD.Y+rD.H/2)
	tt.Advance(32 * time.Millisecond)
	tipMidRight, ok := tt.Find("工具丁")
	if !ok {
		t.Fatalf("expected 工具丁 visible mid-glide")
	}
	tt.Advance(350 * time.Millisecond)
	tipEndRight, ok := tt.Find("工具丁")
	if !ok {
		t.Fatalf("expected 工具丁 settled")
	}
	if !(tipMidRight.X > tipA.X && tipEndRight.X > tipMidRight.X) {
		t.Fatalf("expected smooth rightward glide: startX=%.1f midX=%.1f endX=%.1f", tipA.X, tipMidRight.X, tipEndRight.X)
	}

	// Reverse direction right -> left from D back to A: tooltip must glide progressively leftward.
	tt.Move(rA.X+rA.W/2, rA.Y+rA.H/2)
	tt.Advance(32 * time.Millisecond)
	tipMidLeft, ok := tt.Find("工具甲")
	if !ok {
		t.Fatalf("expected 工具甲 visible mid-reverse-glide")
	}
	tt.Advance(350 * time.Millisecond)
	tipEndLeft, ok := tt.Find("工具甲")
	if !ok {
		t.Fatalf("expected 工具甲 settled after reverse glide")
	}
	if !(tipMidLeft.X < tipEndRight.X && tipEndLeft.X < tipMidLeft.X) {
		t.Fatalf("expected smooth leftward glide: startX=%.1f midX=%.1f endX=%.1f", tipEndRight.X, tipMidLeft.X, tipEndLeft.X)
	}
}

func TestTooltipGroupDismissesOnPress(t *testing.T) {
	clicked := -1
	tt := ui.NewTesterWith(buildTestTooltipBarView(func(i int) { clicked = i }), 420, 200, ui.TesterOptions{
		Preferences: ui.Preferences{ReduceMotion: true, ReduceTransparency: true},
	})

	rA, _ := tt.Find("A")
	rB, _ := tt.Find("B")

	tt.Move(rA.X+rA.W/2, rA.Y+rA.H/2)
	tt.Advance(600 * time.Millisecond)
	if _, ok := tt.Find("工具甲"); !ok {
		t.Fatalf("expected tooltip visible before press")
	}

	tt.Press(rA.X+rA.W/2, rA.Y+rA.H/2)
	if _, ok := tt.Find("工具甲"); ok {
		t.Fatalf("expected tooltip to dismiss immediately on press")
	}
	tt.Release(rA.X+rA.W/2, rA.Y+rA.H/2)
	if clicked != 0 {
		t.Fatalf("expected button A click to fire, got %d", clicked)
	}
	// Staying on A after click keeps tooltip dismissed until leaving A.
	tt.Advance(700 * time.Millisecond)
	if _, ok := tt.Find("工具甲"); ok {
		t.Fatalf("expected tooltip to remain dismissed while still on clicked button A")
	}
	// Moving to sibling B clears dismissal and allows cold intent on B.
	tt.Move(rB.X+rB.W/2, rB.Y+rB.H/2)
	tt.Advance(600 * time.Millisecond)
	if _, ok := tt.Find("工具乙"); !ok {
		t.Fatalf("expected tooltip 工具乙 after moving to sibling B")
	}
}

func TestTooltipPillHeightIsCompact(t *testing.T) {
	tt := ui.NewTesterWith(buildTestTooltipBarView(nil), 420, 200, ui.TesterOptions{
		Preferences: ui.Preferences{ReduceMotion: true, ReduceTransparency: true},
	})
	rA, ok := tt.Find("A")
	if !ok {
		t.Fatalf("expected button A")
	}
	tt.Move(rA.X+rA.W/2, rA.Y+rA.H/2)
	tt.Advance(600 * time.Millisecond)
	tip, ok := tt.Find("工具甲")
	if !ok {
		t.Fatalf("expected tooltip 工具甲 to appear")
	}
	// Guard against accidentally using ui.Text.LineHeight (a multiplier) instead of FixedLineHeight.
	// With FixedLineHeight(15), the single-line text rect is ~15px tall (never 170+ px).
	if tip.H < 11 || tip.H > 28 {
		t.Fatalf("single-line tooltip text height out of compact range [11, 28]: got %.1f (rect=%+v)", tip.H, tip)
	}
}

func TestTooltipGroupSwitchHasNoGhostOverlap(t *testing.T) {
	tt := ui.NewTesterWith(buildTestTooltipBarView(nil), 420, 200, ui.TesterOptions{
		Preferences: ui.Preferences{ReduceMotion: false, ReduceTransparency: true},
	})
	rA, _ := tt.Find("A")
	rB, _ := tt.Find("B")
	rC, _ := tt.Find("C")

	tt.Move(rA.X+rA.W/2, rA.Y+rA.H/2)
	tt.Advance(600 * time.Millisecond)
	if _, ok := tt.Find("工具甲"); !ok {
		t.Fatalf("expected 工具甲 tooltip visible")
	}

	// Switch A -> B: mid-transition (16ms), ONLY the new label 工具乙 may be mounted
	// (no exiting ghost copy of 工具甲 flickering/overlapping inside the same pill).
	tt.Move(rB.X+rB.W/2, rB.Y+rB.H/2)
	tt.Advance(16 * time.Millisecond)
	if _, ok := tt.Find("工具乙"); !ok {
		t.Fatalf("expected 工具乙 visible immediately after switch")
	}
	if _, ghost := tt.Find("工具甲"); ghost {
		t.Fatalf("expected no exiting ghost label 工具甲 overlapping 工具乙 during switch")
	}

	// Rapidly sweep B -> C -> A: still only one active label at a time.
	tt.Move(rC.X+rC.W/2, rC.Y+rC.H/2)
	tt.Advance(16 * time.Millisecond)
	tt.Move(rA.X+rA.W/2, rA.Y+rA.H/2)
	tt.Advance(16 * time.Millisecond)
	if _, ok := tt.Find("工具甲"); !ok {
		t.Fatalf("expected 工具甲 active after rapid sweep back to A")
	}
	if _, ghost := tt.Find("工具乙"); ghost {
		t.Fatalf("expected no stale ghost label 工具乙 after rapid sweep")
	}
	if _, ghost := tt.Find("工具丙（已禁用）"); ghost {
		t.Fatalf("expected no stale ghost label 工具丙 after rapid sweep")
	}
}
