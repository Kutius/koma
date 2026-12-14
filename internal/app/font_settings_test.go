package app

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"koma/internal/canvas"
	"koma/internal/glasswork"

	"github.com/egoist/mygo/ui"
)

func TestCustomFontSettingsPersistAndApply(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "settings.json")

	a := New()
	a.SetSettingsPath(path)
	a.SetUIFont("Consolas")
	a.SetAnnotationFont("Segoe UI")

	b := New()
	b.SetSettingsPath(path)
	if err := b.LoadSettings(); err != nil {
		t.Fatalf("LoadSettings failed: %v", err)
	}
	if b.UIFont() != "Consolas" {
		t.Fatalf("reloaded UIFont = %q, want Consolas", b.UIFont())
	}
	if b.AnnotationFont() != "Segoe UI" {
		t.Fatalf("reloaded AnnotationFont = %q, want Segoe UI", b.AnnotationFont())
	}

	// Verify applyThemeFont stamps custom UI font without mutating base theme.
	base := ui.LightTheme()
	applied := b.applyThemeFont(base)
	if applied.Font != "Consolas" {
		t.Fatalf("applied theme Font = %q, want Consolas", applied.Font)
	}
	if base.Font != "" {
		t.Fatalf("base LightTheme was mutated: %q", base.Font)
	}

	// Clearing back to system default ("") persists cleanly.
	b.SetUIFont("")
	b.SetAnnotationFont("")
	c := New()
	c.SetSettingsPath(path)
	if err := c.LoadSettings(); err != nil {
		t.Fatalf("LoadSettings(cleared) failed: %v", err)
	}
	if c.UIFont() != "" || c.AnnotationFont() != "" {
		t.Fatalf("expected cleared fonts, got ui=%q annot=%q", c.UIFont(), c.AnnotationFont())
	}
}

func TestSettingsFontPickerAndEscapePriority(t *testing.T) {
	a := New()
	ed := NewEditorState(a)
	ed.OpenSettings()

	var observedThemeFont string
	tt := ui.NewTesterWith(func(c *ui.Context) {
		ed.View(c)
		if th := c.Theme(); th != nil {
			observedThemeFont = th.Font
		}
	}, 1120, 760, ui.TesterOptions{
		Preferences: ui.Preferences{ReduceMotion: true, ReduceTransparency: true},
	})

	// Pick a real system font via the UI font picker.
	fonts := glasswork.SystemFontFamilies()
	if len(fonts) == 0 {
		t.Skip("no system fonts available in test environment")
	}
	targetFont := fonts[0]

	if err := tt.Click("选择界面字体"); err != nil {
		t.Fatalf("click 选择界面字体 failed: %v", err)
	}
	if !ed.uiFontOpen || !ed.anySettingsSelectOpen() {
		t.Fatalf("expected uiFontOpen && anySettingsSelectOpen to be true")
	}

	// Pressing Escape closes ONLY the font picker popover, keeping Settings sheet open.
	tt.Key(0, ui.KeyEscape)
	if ed.uiFontOpen {
		t.Fatalf("expected Escape to close UI font picker")
	}
	if !ed.settingsOpen {
		t.Fatalf("expected Settings sheet to stay open after Escape closed font picker")
	}

	// Reopen, search, and select targetFont.
	if err := tt.Click("选择界面字体"); err != nil {
		t.Fatalf("reopen 选择界面字体 failed: %v", err)
	}
	if dumpDir := os.Getenv("KOMA_PREVIEW_DIR"); dumpDir != "" {
		ttVis := ui.NewTester(ed.View, 1120, 760)
		ttVis.Advance(300 * time.Millisecond)
		savePreview(t, dumpDir, "v3_font_settings_light.png", ttVis.Image())
		_ = ttVis.Click("选择界面字体")
		ttVis.Advance(250 * time.Millisecond)
		savePreview(t, dumpDir, "v3_font_picker_open_light.png", ttVis.Image())
		a.SetDarkMode(true)
		ttVisDark := ui.NewTester(ed.View, 1120, 760)
		ttVisDark.Advance(250 * time.Millisecond)
		_ = ttVisDark.Click("选择界面字体")
		ttVisDark.Advance(250 * time.Millisecond)
		savePreview(t, dumpDir, "v3_font_picker_open_dark.png", ttVisDark.Image())
		a.SetDarkMode(false)
	}
	tt.Type(targetFont)
	if err := tt.Click(targetFont); err != nil {
		t.Fatalf("select %q failed: %v", targetFont, err)
	}
	if a.UIFont() != targetFont {
		t.Fatalf("a.UIFont() = %q, want %q", a.UIFont(), targetFont)
	}
	if observedThemeFont != targetFont {
		t.Fatalf("c.Theme().Font = %q, want %q", observedThemeFont, targetFont)
	}
}

func TestTextAnnotationInheritsAndUpdatesFontFamily(t *testing.T) {
	a := New()
	a.SetAnnotationFont("Consolas")
	ed := NewEditorState(a)
	ed.LoadImage(GenerateSampleCanvas(), "测试")

	// Start and commit a new text annotation: inherits App.AnnotationFont().
	ed.textEditing = true
	ed.textEditIdx = -1
	ed.textEditPt = canvas.PointF{X: 100, Y: 100}
	ed.textEditVal = "Hello 标注"
	ed.commitTextEdit()

	if len(ed.annotations) != 1 {
		t.Fatalf("expected 1 annotation, got %d", len(ed.annotations))
	}
	if ed.annotations[0].FontFamily != "Consolas" {
		t.Fatalf("new annotation FontFamily = %q, want Consolas", ed.annotations[0].FontFamily)
	}

	// Changing font while the text annotation is selected updates it and pushes undo.
	ed.applyFontFamily("Segoe UI")
	if ed.annotations[0].FontFamily != "Segoe UI" {
		t.Fatalf("updated annotation FontFamily = %q, want Segoe UI", ed.annotations[0].FontFamily)
	}
	ed.undo()
	if ed.annotations[0].FontFamily != "Consolas" {
		t.Fatalf("after undo FontFamily = %q, want Consolas", ed.annotations[0].FontFamily)
	}
}
