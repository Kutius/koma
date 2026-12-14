package glasswork

import (
	"testing"

	"github.com/egoist/mygo/ui"
)

func TestFontPickerSearchSelectAndReset(t *testing.T) {
	selected := ""
	open := false
	fonts := []string{"Consolas", "Maple Mono", "Microsoft YaHei UI", "Segoe UI"}

	tt := ui.NewTesterWith(func(c *ui.Context) {
		c.SetTheme(ui.LightTheme())
		ui.Box(c).Fill().Padding(20).Children(func() {
			FontPicker(c, FontPickerProps{
				Key:          "test-font-picker",
				Selected:     &selected,
				Fonts:        fonts,
				DefaultLabel: "跟随系统",
				Label:        "选择界面字体",
				Kind:         KindLight,
				Open:         &open,
			})
		})
	}, 420, 420, ui.TesterOptions{
		Preferences: ui.Preferences{ReduceMotion: true, ReduceTransparency: true},
	})

	if !tt.HasText("跟随系统") {
		t.Fatalf("expected default label 跟随系统")
	}

	// Open popover.
	if err := tt.Click("选择界面字体"); err != nil {
		t.Fatalf("click font picker trigger failed: %v", err)
	}
	if !open {
		t.Fatalf("expected open == true after clicking trigger")
	}
	if !tt.HasText("Consolas") || !tt.HasText("Maple Mono") {
		t.Fatalf("expected system font entries in popover, texts=%q", tt.Texts())
	}

	// Search for "maple" and pick Maple Mono.
	tt.Type("maple")
	if !tt.HasText("Maple Mono") {
		t.Fatalf("expected Maple Mono in filtered results, texts=%q", tt.Texts())
	}
	if tt.HasText("Consolas") {
		t.Fatalf("expected Consolas to be filtered out, texts=%q", tt.Texts())
	}
	if err := tt.Click("Maple Mono"); err != nil {
		t.Fatalf("click Maple Mono failed: %v", err)
	}
	if selected != "Maple Mono" {
		t.Fatalf("selected = %q, want Maple Mono", selected)
	}
	if open {
		t.Fatalf("expected popover closed after selection")
	}

	// Reopen, search for non-existent font -> empty state, then Escape closes cleanly.
	if err := tt.Click("选择界面字体"); err != nil {
		t.Fatalf("reopen font picker failed: %v", err)
	}
	tt.Type("zzzz-not-a-font")
	if !tt.HasText("无匹配字体") {
		t.Fatalf("expected empty search state 无匹配字体, texts=%q", tt.Texts())
	}
	tt.Key(0, ui.KeyEscape)
	if open {
		t.Fatalf("expected Escape to close font picker popover")
	}

	// Reopen and reset back to 跟随系统 ("").
	if err := tt.Click("选择界面字体"); err != nil {
		t.Fatalf("reopen font picker for reset failed: %v", err)
	}
	if err := tt.Click("跟随系统"); err != nil {
		t.Fatalf("click 跟随系统 failed: %v", err)
	}
	if selected != "" {
		t.Fatalf("selected after reset = %q, want empty string", selected)
	}
}
