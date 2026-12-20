package winapi

import (
	"image"
	"testing"
)

func TestBuildSnapStackHierarchyAndDedupe(t *testing.T) {
	win := WindowInfo{
		Handle:       0x5001,
		Title:        "Code - Koma",
		Bounds:       image.Rect(100, 100, 1300, 900),
		CornerRadius: 8,
		Maximized:    false,
	}
	elems := []SnapRect{
		// Near-duplicate of window root (within 4px) — should be dropped.
		{Title: "RootPane", Bounds: image.Rect(102, 101, 1299, 899), Depth: 1},
		// Sidebar panel
		{Title: "资源管理器", Bounds: image.Rect(100, 140, 380, 880), Depth: 2},
		// Near-duplicate of sidebar (within 3px) — should dedupe cleanly.
		{Title: "", Bounds: image.Rect(102, 141, 378, 879), Depth: 3},
		// Specific file tree inside sidebar
		{Title: "文件列表", Bounds: image.Rect(110, 180, 370, 620), Depth: 4},
		// Unrelated right editor pane (does not contain pt)
		{Title: "编辑器", Bounds: image.Rect(380, 140, 1300, 880), Depth: 2},
		// Tiny 10x10 icon — should be ignored.
		{Title: "Tiny", Bounds: image.Rect(200, 200, 210, 210), Depth: 5},
	}

	stack := BuildSnapStack(win, elems, image.Pt(205, 205))
	if len(stack) != 3 {
		t.Fatalf("expected 3 distinct hierarchy levels (file list -> sidebar -> window), got %d: %+v", len(stack), stack)
	}
	if stack[0].Title != "文件列表" || stack[0].IsWindow {
		t.Fatalf("level 0 should be deepest element '文件列表', got %+v", stack[0])
	}
	if stack[1].Title != "资源管理器" || stack[1].IsWindow {
		t.Fatalf("level 1 should be '资源管理器', got %+v", stack[1])
	}
	if !stack[2].IsWindow || stack[2].Title != "Code - Koma" || stack[2].CornerRadius != 8 {
		t.Fatalf("outermost level should be window root with CornerRadius=8, got %+v", stack[2])
	}
}

func TestElementProberSmoke(t *testing.T) {
	prober := NewElementProber()
	if prober == nil {
		t.Skip("ElementProber unavailable on this platform")
	}
	defer prober.Close()

	wins := ListVisibleWindows()
	if len(wins) == 0 {
		t.Skip("no visible desktop windows available in test session")
	}
	w := wins[0]
	shallow := prober.CollectShallow(w.Handle, w.Bounds)
	center := image.Pt((w.Bounds.Min.X+w.Bounds.Max.X)/2, (w.Bounds.Min.Y+w.Bounds.Max.Y)/2)
	deep := prober.ProbePoint(w.Handle, w.Bounds, center)
	t.Logf("window=%q bounds=%v cornerRadius=%d shallow=%d deep=%d", w.Title, w.Bounds, w.CornerRadius, len(shallow), len(deep))
	for _, r := range shallow {
		if !r.Bounds.In(w.Bounds) {
			t.Fatalf("shallow rect %v escaped window bounds %v", r.Bounds, w.Bounds)
		}
	}
	for _, r := range deep {
		if !r.Bounds.In(w.Bounds) {
			t.Fatalf("deep rect %v escaped window bounds %v", r.Bounds, w.Bounds)
		}
	}
}

func TestBuildSnapStackSlicesMatchesMerged(t *testing.T) {
	win := WindowInfo{
		Handle:       0x5002,
		Title:        "Code - Koma",
		Bounds:       image.Rect(0, 0, 1200, 800),
		CornerRadius: 8,
	}
	shallow := []SnapRect{
		{Title: "侧边栏", Bounds: image.Rect(0, 40, 300, 800), Depth: 1},
	}
	point := []SnapRect{
		{Title: "导航卡片", Bounds: image.Rect(16, 80, 280, 260), Depth: 3},
	}
	got := BuildSnapStackSlices(win, shallow, point, image.Pt(100, 150))
	want := BuildSnapStack(win, append(append([]SnapRect(nil), shallow...), point...), image.Pt(100, 150))
	if len(got) != len(want) {
		t.Fatalf("stack length mismatch: got %d want %d", len(got), len(want))
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("level %d mismatch: got %+v want %+v", i, got[i], want[i])
		}
	}
}

func TestShouldSkipWindowExStyle(t *testing.T) {
	cases := []struct {
		name    string
		exStyle uintptr
		skip    bool
	}{
		{"normal_window", 0x00040100, false},
		{"topmost_layered_normal", 0x00080008, false},
		{"tool_window_only", wsExToolWindow, false},
		{"noactivate_only", wsExNoActivate, false},
		{"tool_and_noactivate_ghost", wsExToolWindow | wsExNoActivate, true},
		{"desktop_pet_clickthrough_issue18", 0x080C0038, true},
		{"transparent_only", wsExTransparent, true},
	}
	for _, tc := range cases {
		if got := shouldSkipWindowExStyle(tc.exStyle); got != tc.skip {
			t.Fatalf("%s (0x%08x): got skip=%v, want %v", tc.name, tc.exStyle, got, tc.skip)
		}
	}
}

func BenchmarkSanitizeSnapTitleFastPath(b *testing.B) {
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		if sanitizeSnapTitle("资源管理器 · Koma Studio") == "" {
			b.Fatal("empty")
		}
	}
}
