package winapi

import (
	"image"
	"testing"
)

func TestMonitorAtPoint(t *testing.T) {
	mons := []Monitor{
		{
			Handle:     0x101,
			DeviceName: `\\.\DISPLAY2`,
			Bounds:     image.Rect(-2560, 0, 0, 1440),
			DPI:        120,
			Scale:      1.25,
			Primary:    false,
		},
		{
			Handle:     0x102,
			DeviceName: `\\.\DISPLAY1`,
			Bounds:     image.Rect(0, 0, 3840, 2160),
			DPI:        192,
			Scale:      2.0,
			Primary:    true,
			HDREnabled: true,
		},
		{
			Handle:     0x103,
			DeviceName: `\\.\DISPLAY3`,
			Bounds:     image.Rect(3840, 0, 4920, 1920),
			DPI:        96,
			Scale:      1.0,
			Primary:    false,
		},
	}

	cases := []struct {
		name       string
		pt         image.Point
		wantHandle uintptr
	}{
		{"left negative monitor", image.Pt(-1200, 700), 0x101},
		{"primary HDR monitor", image.Pt(1500, 900), 0x102},
		{"right portrait monitor", image.Pt(4200, 1000), 0x103},
		{"shared boundary belongs to right side", image.Pt(0, 500), 0x102},
		{"outside far right clamps to nearest", image.Pt(5200, 1000), 0x103},
		{"outside below left monitor picks left", image.Pt(-1000, 1600), 0x101},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := MonitorAtPoint(mons, tc.pt)
			if !ok {
				t.Fatalf("expected match for %v", tc.pt)
			}
			if got.Handle != tc.wantHandle {
				t.Fatalf("MonitorAtPoint(%v) = handle 0x%x (%s), want 0x%x", tc.pt, got.Handle, got.DeviceName, tc.wantHandle)
			}
		})
	}

	if _, ok := MonitorAtPoint(nil, image.Pt(0, 0)); ok {
		t.Fatalf("expected false for empty monitor list")
	}
}

func TestPickActiveMonitorPrefersFullscreenForegroundGameOverDriftedCursor(t *testing.T) {
	mon1 := Monitor{
		Handle:     0x1,
		DeviceName: `\\.\DISPLAY1`,
		Bounds:     image.Rect(0, 0, 2560, 1440),
		Work:       image.Rect(0, 0, 2560, 1392),
		Primary:    true,
	}
	mon2 := Monitor{
		Handle:     0x2,
		DeviceName: `\\.\DISPLAY2`,
		Bounds:     image.Rect(2560, 0, 5120, 1440),
		Work:       image.Rect(2560, 0, 5120, 1392),
	}
	mons := []Monitor{mon1, mon2}

	// 1. Ordinary maximized desktop window (occupies Work, not Bounds): cursor on mon2 wins.
	maxCode := WindowInfo{AppName: "Code", Bounds: mon1.Work, Maximized: true}
	if got, ok := PickActiveMonitor(mons, maxCode, image.Pt(3000, 500), true); !ok || got.Handle != 0x2 {
		t.Fatalf("maximized desktop window should follow cursor on mon2, got 0x%x", got.Handle)
	}

	// 2. True fullscreen game on mon1 while controller user's cursor sits on mon2: mon1 wins!
	fsGame := WindowInfo{AppName: "eldenring", IsGame: true, Bounds: mon1.Bounds}
	if got, ok := PickActiveMonitor(mons, fsGame, image.Pt(3000, 500), true); !ok || got.Handle != 0x1 {
		t.Fatalf("fullscreen game on mon1 should capture mon1 even when cursor drifted to mon2, got 0x%x", got.Handle)
	}

	// 3. Windowed Steam game on mon2 while cursor is on mon1: game monitor mon2 wins when game is foreground!
	winGame := WindowInfo{AppName: "Balatro", IsGame: true, Bounds: image.Rect(2700, 100, 4600, 1200)}
	if got, ok := PickActiveMonitor(mons, winGame, image.Pt(400, 400), true); !ok || got.Handle != 0x2 {
		t.Fatalf("foreground windowed game on mon2 should capture mon2, got 0x%x", got.Handle)
	}
}

func TestParseProcessImagePathExtractsCleanGameNames(t *testing.T) {
	cases := []struct {
		path     string
		wantName string
		wantGame bool
	}{
		{
			path:     `D:\SteamLibrary\steamapps\common\BlackMythWukong\b1\Binaries\Win64\b1-Win64-Shipping.exe`,
			wantName: "BlackMythWukong",
			wantGame: true,
		},
		{
			path:     `C:\Program Files (x86)\Steam\steamapps\common\ELDEN RING\Game\eldenring.exe`,
			wantName: "eldenring",
			wantGame: true,
		},
		{
			path:     `E:\Epic Games\Cyberpunk 2077\bin\x64\Cyberpunk2077.exe`,
			wantName: "Cyberpunk2077",
			wantGame: true,
		},
		{
			path:     `C:\Program Files (x86)\Epic Games\Launcher\Portal\Binaries\Win64\EpicGamesLauncher.exe`,
			wantName: "EpicGamesLauncher",
			wantGame: false,
		},
		{
			path:     `D:\Wuthering Waves\Wuthering Waves Game\Client\Binaries\Win64\Client-Win64-Shipping.exe`,
			wantName: "Client",
			wantGame: true,
		},
		{
			path:     `C:\Program Files (x86)\Steam\steamapps\common\wallpaper_engine\wallpaper64.exe`,
			wantName: "wallpaper64",
			wantGame: false,
		},
		{
			path:     `C:\Users\dev\AppData\Local\Programs\Microsoft VS Code\Code.exe`,
			wantName: "Code",
			wantGame: false,
		},
	}

	for _, tc := range cases {
		gotName, gotGame := ParseProcessImagePath(tc.path)
		if gotName != tc.wantName || gotGame != tc.wantGame {
			t.Errorf("ParseProcessImagePath(%q) = (%q, %v), want (%q, %v)", tc.path, gotName, gotGame, tc.wantName, tc.wantGame)
		}
	}
}
