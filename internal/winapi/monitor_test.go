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
