package cutout

import (
	"image"
	"image/color"
	"math"
	"testing"

	"github.com/egoist/mygo/ui"

	"koma/internal/canvas"
	"koma/internal/icons"
)

func TestSeamStyleNames(t *testing.T) {
	if got := SeamCrease.Name(); got != "折痕" {
		t.Fatalf("SeamCrease.Name() = %q, want 折痕", got)
	}
	if got := SeamTear.Name(); got != "撕线" {
		t.Fatalf("SeamTear.Name() = %q, want 撕线", got)
	}
	if got := SeamNone.Name(); got != "无痕" {
		t.Fatalf("SeamNone.Name() = %q, want 无痕", got)
	}
	if got := SeamStyle(99).Name(); got != "折痕" {
		t.Fatalf("out-of-range SeamStyle.Name() = %q, want 折痕", got)
	}
}

func TestResolveBandSmartInferenceAndGuardrails(t *testing.T) {
	tests := []struct {
		name     string
		w, h     int
		x0, y0   float32
		x1, y1   float32
		mode     AxisMode
		flip     bool
		want     Band
	}{
		{
			name: "vertical narrow drag infers horizontal row cut",
			w:    600, h: 500,
			x0: 250, y0: 100, x1: 260, y1: 260,
			mode: AxisAuto,
			want: Band{Valid: true, Axis: AxisHorizontal, Start: 100, End: 260},
		},
		{
			name: "reverse vertical drag infers horizontal row cut",
			w:    600, h: 500,
			x0: 260, y0: 260, x1: 250, y1: 100,
			mode: AxisAuto,
			want: Band{Valid: true, Axis: AxisHorizontal, Start: 100, End: 260},
		},
		{
			name: "horizontal narrow drag infers vertical column cut",
			w:    600, h: 500,
			x0: 150, y0: 200, x1: 380, y1: 212,
			mode: AxisAuto,
			want: Band{Valid: true, Axis: AxisVertical, Start: 150, End: 380},
		},
		{
			name: "wide full-width box drag 570x140 on 600x500 MUST infer horizontal",
			w:    600, h: 500,
			x0: 15, y0: 100, x1: 585, y1: 240,
			mode: AxisAuto,
			want: Band{Valid: true, Axis: AxisHorizontal, Start: 100, End: 240},
		},
		{
			name: "tall full-height box drag 120x460 on 600x500 MUST infer vertical",
			w:    600, h: 500,
			x0: 140, y0: 20, x1: 260, y1: 480,
			mode: AxisAuto,
			want: Band{Valid: true, Axis: AxisVertical, Start: 140, End: 260},
		},
		{
			name: "flipAxis flips horizontal to vertical when valid",
			w:    600, h: 500,
			x0: 250, y0: 100, x1: 270, y1: 260,
			mode: AxisAuto, flip: true,
			want: Band{Valid: true, Axis: AxisVertical, Start: 250, End: 270},
		},
		{
			name: "flipAxis flips vertical to horizontal when valid",
			w:    600, h: 500,
			x0: 150, y0: 200, x1: 380, y1: 220,
			mode: AxisAuto, flip: true,
			want: Band{Valid: true, Axis: AxisHorizontal, Start: 200, End: 220},
		},
		{
			name: "flipAxis falls back when flipped band is narrower than 8px",
			w:    600, h: 500,
			x0: 250, y0: 100, x1: 254, y1: 260,
			mode: AxisAuto, flip: true,
			want: Band{Valid: true, Axis: AxisHorizontal, Start: 100, End: 260},
		},
		{
			name: "AxisForceHoriz forces horizontal even on horizontal drag",
			w:    600, h: 500,
			x0: 150, y0: 200, x1: 380, y1: 212,
			mode: AxisForceHoriz, flip: true,
			want: Band{Valid: true, Axis: AxisHorizontal, Start: 200, End: 212},
		},
		{
			name: "AxisForceVert forces vertical even on vertical drag",
			w:    600, h: 500,
			x0: 250, y0: 100, x1: 266, y1: 260,
			mode: AxisForceVert, flip: true,
			want: Band{Valid: true, Axis: AxisVertical, Start: 250, End: 266},
		},
		{
			name: "edge margin clamping preserves at least 8px on top and bottom",
			w:    600, h: 500,
			x0: 200, y0: 0, x1: 210, y1: 500,
			mode: AxisForceHoriz,
			want: Band{Valid: true, Axis: AxisHorizontal, Start: 8, End: 492},
		},
		{
			name: "small span 30px keeps >= 16px surviving and >= 5px per side",
			w:    200, h: 30,
			x0: 50, y0: 0, x1: 60, y1: 30,
			mode: AxisForceHoriz,
			want: Band{Valid: true, Axis: AxisHorizontal, Start: 8, End: 22},
		},
		{
			name: "tiny accidental < 8px drag rejected",
			w:    600, h: 500,
			x0: 100, y0: 100, x1: 105, y1: 107,
			mode: AxisAuto,
			want: Band{Valid: false},
		},
		{
			name: "edge-clipped drag leaving < 8px interior rejected",
			w:    600, h: 500,
			x0: 100, y0: 0, x1: 102, y1: 14,
			mode: AxisForceHoriz,
			want: Band{Valid: false},
		},
		{
			name: "image smaller than 24px along cut axis rejected",
			w:    600, h: 23,
			x0: 100, y0: 2, x1: 110, y1: 21,
			mode: AxisForceHoriz,
			want: Band{Valid: false},
		},
		{
			name: "zero image dimension rejected",
			w:    0, h: 500,
			x0: 0, y0: 10, x1: 10, y1: 100,
			mode: AxisAuto,
			want: Band{Valid: false},
		},
		{
			name: "NaN coordinates rejected",
			w:    600, h: 500,
			x0: float32(math.NaN()), y0: 10, x1: 100, y1: 100,
			mode: AxisAuto,
			want: Band{Valid: false},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := ResolveBand(tc.w, tc.h, tc.x0, tc.y0, tc.x1, tc.y1, tc.mode, tc.flip)
			if got != tc.want {
				t.Fatalf("ResolveBand(...) = %+v, want %+v", got, tc.want)
			}
			if got.Valid {
				span := tc.h
				if got.Axis == AxisVertical {
					span = tc.w
				}
				minMargin := max(4, min(8, span/6))
				if got.Start < minMargin || got.End > span-minMargin {
					t.Fatalf("band [%d, %d) violated side margin %d on span %d", got.Start, got.End, minMargin, span)
				}
				if span-(got.End-got.Start) < 16 {
					t.Fatalf("surviving span %d < 16", span-(got.End-got.Start))
				}
			}
		})
	}
}

func makePatternedImage(w, h int, axis Axis, start, end int, cBefore, cCut, cAfter color.RGBA) *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := range h {
		for x := range w {
			coord := y
			if axis == AxisVertical {
				coord = x
			}
			col := cBefore
			if coord >= start && coord < end {
				col = cCut
			} else if coord >= end {
				col = cAfter
			}
			img.SetRGBA(x, y, col)
		}
	}
	return img
}

func makeSolidRGBA(w, h int, c color.RGBA) *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := range h {
		for x := range w {
			img.SetRGBA(x, y, c)
		}
	}
	return img
}

func maxColorDiff(a, b color.RGBA) int {
	dr := absInt(int(a.R) - int(b.R))
	dg := absInt(int(a.G) - int(b.G))
	db := absInt(int(a.B) - int(b.B))
	da := absInt(int(a.A) - int(b.A))
	return max(max(dr, dg), max(db, da))
}

func absInt(x int) int {
	if x < 0 {
		return -x
	}
	return x
}

func TestApplyAllSeamsAndAxes(t *testing.T) {
	const w, h = 160, 120
	axes := []struct {
		name string
		band Band
		outW int
		outH int
	}{
		{
			name: "Horizontal",
			band: Band{Valid: true, Axis: AxisHorizontal, Start: 40, End: 70},
			outW: w,
			outH: h - 30,
		},
		{
			name: "Vertical",
			band: Band{Valid: true, Axis: AxisVertical, Start: 50, End: 90},
			outW: w - 40,
			outH: h,
		},
	}

	themes := []struct {
		name string
		bg   color.RGBA
	}{
		{name: "LightWhite", bg: color.RGBA{255, 255, 255, 255}},
		{name: "DarkSlate", bg: color.RGBA{15, 23, 42, 255}},
	}

	seams := []SeamStyle{SeamCrease, SeamTear, SeamNone}

	for _, ax := range axes {
		for _, th := range themes {
			for _, seam := range seams {
				t.Run(ax.name+"_"+th.name+"_"+seam.Name(), func(t *testing.T) {
					cBefore := th.bg
					cCut := color.RGBA{255, 0, 85, 255} // Must be completely removed
					cAfter := th.bg
					// Slightly shift cAfter when testing SeamNone or far fidelity so splice boundary is explicit,
					// while keeping themes identical for contrast check on SeamCrease/SeamTear.
					if seam == SeamNone {
						cAfter = color.RGBA{
							R: uint8((int(th.bg.R) + 40) % 256),
							G: uint8((int(th.bg.G) + 80) % 256),
							B: uint8((int(th.bg.B) + 120) % 256),
							A: 255,
						}
					}

					src := makePatternedImage(w, h, ax.band.Axis, ax.band.Start, ax.band.End, cBefore, cCut, cAfter)
					out := Apply(src, ax.band, seam, 1.0)
					if out == nil {
						t.Fatalf("Apply returned nil")
					}
					if out.Bounds() != image.Rect(0, 0, ax.outW, ax.outH) {
						t.Fatalf("bounds = %v, want (0,0)-(%d,%d)", out.Bounds(), ax.outW, ax.outH)
					}

					// Check zero leaked cut pixels and pixel fidelity away from seam.
					cutLen := ax.band.End - ax.band.Start
					for y := range ax.outH {
						for x := range ax.outW {
							got := out.RGBAAt(x, y)
							if got == cCut {
								t.Fatalf("cut marker pixel leaked at (%d,%d)", x, y)
							}
							coord := y
							if ax.band.Axis == AxisVertical {
								coord = x
							}
							want := cBefore
							if coord >= ax.band.Start {
								want = cAfter
							}
							if seam == SeamNone {
								if got != want {
									t.Fatalf("SeamNone mismatch at (%d,%d): got %v, want %v", x, y, got, want)
								}
								continue
							}
							// Away from the seam (>= 12px), pixels must remain untouched.
							if absInt(coord-ax.band.Start) >= 12 {
								if got != want {
									t.Fatalf("pixel modified far from seam at (%d,%d) dist=%d: got %v, want %v",
										x, y, absInt(coord-ax.band.Start), got, want)
								}
							}
						}
					}

					// Verify visible non-degenerate seam contrast for SeamCrease and SeamTear on both light & dark.
					if seam != SeamNone {
						maxDiff := 0
						nonUniform := 0
						for y := range ax.outH {
							for x := range ax.outW {
								coord := y
								if ax.band.Axis == AxisVertical {
									coord = x
								}
								if absInt(coord-ax.band.Start) <= 4 {
									d := maxColorDiff(out.RGBAAt(x, y), th.bg)
									if d > maxDiff {
										maxDiff = d
									}
									if d >= 18 {
										nonUniform++
									}
								}
							}
						}
						if maxDiff < 24 || nonUniform < 20 {
							t.Fatalf("%s on %s produced insufficient seam contrast: maxDiff=%d, litPixels=%d",
								seam.Name(), th.name, maxDiff, nonUniform)
						}
					}

					// Verify SeamCrease V-notches create distinct edge accents at u=1 vs center u=along/2.
					if seam == SeamCrease {
						var edgeDiff, midDiff int
						if ax.band.Axis == AxisHorizontal {
							edgeDiff = maxColorDiff(out.RGBAAt(1, ax.band.Start-2), th.bg)
							midDiff = maxColorDiff(out.RGBAAt(ax.outW/2, ax.band.Start-2), th.bg)
						} else {
							edgeDiff = maxColorDiff(out.RGBAAt(ax.band.Start-2, 1), th.bg)
							midDiff = maxColorDiff(out.RGBAAt(ax.band.Start-2, ax.outH/2), th.bg)
						}
						if edgeDiff <= midDiff {
							t.Fatalf("SeamCrease V-notch not visible at outer edge: edgeDiff=%d, midDiff=%d", edgeDiff, midDiff)
						}
					}

					// Verify SeamTear produces periodic sawtooth variation along the seam.
					if seam == SeamTear {
						// Use two-tone image so sawtooth teeth visibly cross cutPos+1.
						twoTone := makePatternedImage(w, h, ax.band.Axis, ax.band.Start, ax.band.End,
							color.RGBA{255, 255, 255, 255}, cCut, color.RGBA{15, 23, 42, 255})
						tearOut := Apply(twoTone, ax.band, SeamTear, 1.0)
						var minLuma, maxLuma float64 = 1e9, -1e9
						along := ax.outW
						if ax.band.Axis == AxisVertical {
							along = ax.outH
						}
						for u := 2; u < along-2; u++ {
							var c color.RGBA
							if ax.band.Axis == AxisHorizontal {
								c = tearOut.RGBAAt(u, ax.band.Start+1)
							} else {
								c = tearOut.RGBAAt(ax.band.Start+1, u)
							}
							l := 0.2126*float64(c.R) + 0.7152*float64(c.G) + 0.0722*float64(c.B)
							minLuma = min(minLuma, l)
							maxLuma = max(maxLuma, l)
						}
						if maxLuma-minLuma < 80 {
							t.Fatalf("SeamTear at cutPos+1 lacked sawtooth modulation: minLuma=%.1f maxLuma=%.1f", minLuma, maxLuma)
						}
					}

					_ = cutLen
				})
			}
		}
	}
}

func TestApplyEdgeCasesAndHiDPIScale(t *testing.T) {
	if got := Apply(nil, Band{Valid: true, Axis: AxisHorizontal, Start: 10, End: 20}, SeamCrease, 1); got != nil {
		t.Fatalf("expected nil for nil src")
	}
	src := makeSolidRGBA(100, 100, color.RGBA{240, 240, 240, 255})
	if got := Apply(src, Band{Valid: false, Axis: AxisHorizontal, Start: 10, End: 20}, SeamCrease, 1); got != nil {
		t.Fatalf("expected nil for invalid band")
	}
	if got := Apply(src, Band{Valid: true, Axis: AxisHorizontal, Start: 20, End: 120}, SeamCrease, 1); got != nil {
		t.Fatalf("expected nil for out-of-bounds band")
	}

	// SubImage with non-zero Bounds().Min must yield (0,0)-origin result.
	parent := image.NewRGBA(image.Rect(0, 0, 140, 140))
	for y := 20; y < 120; y++ {
		for x := 20; x < 120; x++ {
			col := color.RGBA{10, 20, 30, 255}
			if y >= 70 {
				col = color.RGBA{200, 210, 220, 255}
			}
			parent.SetRGBA(x, y, col)
		}
	}
	sub := parent.SubImage(image.Rect(20, 20, 120, 120)).(*image.RGBA)
	out := Apply(sub, Band{Valid: true, Axis: AxisHorizontal, Start: 30, End: 50}, SeamNone, 0)
	if out == nil || out.Bounds() != image.Rect(0, 0, 100, 80) {
		t.Fatalf("subimage Apply bounds = %v", out)
	}
	if got := out.RGBAAt(10, 29); got != (color.RGBA{10, 20, 30, 255}) {
		t.Fatalf("subimage top half = %v", got)
	}
	if got := out.RGBAAt(10, 30); got != (color.RGBA{200, 210, 220, 255}) {
		t.Fatalf("subimage bottom half = %v", got)
	}

	// Scale = 2.0 produces wider crease band than scale = 1.0.
	out1 := Apply(src, Band{Valid: true, Axis: AxisHorizontal, Start: 40, End: 60}, SeamCrease, 1.0)
	out2 := Apply(src, Band{Valid: true, Axis: AxisHorizontal, Start: 40, End: 60}, SeamCrease, 2.0)
	if out1.RGBAAt(50, 36) != (color.RGBA{240, 240, 240, 255}) {
		t.Fatalf("scale=1.0 touched pixel 4px away: %v", out1.RGBAAt(50, 36))
	}
	if out2.RGBAAt(50, 36) == (color.RGBA{240, 240, 240, 255}) {
		t.Fatalf("scale=2.0 did not widen crease to 4px away")
	}
}

func TestRemapAnnotationsHorizontalAndVerticalWithOriginAndImmutability(t *testing.T) {
	// Overlay scenario: selection starts at (100, 50), band removes local rows [100, 160) -> global Y [150, 210) (cut=60).
	const ox, oy float32 = 100, 50
	band := Band{Valid: true, Axis: AxisHorizontal, Start: 100, End: 160}

	origAnns := []canvas.Annotation{
		// 1. Strictly before band (global Y 70..120 -> stays 70..120)
		{
			ID: 1, Kind: canvas.ToolRect,
			Start: canvas.PointF{X: 120, Y: 70},
			End:   canvas.PointF{X: 220, Y: 120},
		},
		// 2. Strictly after band (global Y 230..290 -> shifts up by 60 to 170..230)
		{
			ID: 2, Kind: canvas.ToolRect,
			Start: canvas.PointF{X: 130, Y: 230},
			End:   canvas.PointF{X: 250, Y: 290},
		},
		// 3. Spanning band (global Y 120..240 -> shrinks to 120..180)
		{
			ID: 3, Kind: canvas.ToolRect,
			Start: canvas.PointF{X: 140, Y: 120},
			End:   canvas.PointF{X: 260, Y: 240},
		},
		// 4. Strictly inside band (global Y 160..200 -> dropped)
		{
			ID: 4, Kind: canvas.ToolRect,
			Start: canvas.PointF{X: 140, Y: 160},
			End:   canvas.PointF{X: 260, Y: 200},
		},
		// 5. Pen with points before, inside, and after band
		{
			ID: 5, Kind: canvas.ToolPen,
			Start: canvas.PointF{X: 110, Y: 130},
			End:   canvas.PointF{X: 180, Y: 250},
			Points: []canvas.PointF{
				{X: 110, Y: 130}, // before (local 80 -> 130)
				{X: 140, Y: 180}, // inside (local 130 -> clamped to global 150)
				{X: 180, Y: 250}, // after (local 200 -> shifted to global 190)
			},
		},
		// 6. Pen strictly inside band -> dropped
		{
			ID: 6, Kind: canvas.ToolPen,
			Start:  canvas.PointF{X: 110, Y: 165},
			End:    canvas.PointF{X: 180, Y: 195},
			Points: []canvas.PointF{{X: 110, Y: 165}, {X: 180, Y: 195}},
		},
		// 7. Text before band -> kept; Text inside (150, 210) -> dropped; Text after -> shifted
		{ID: 7, Kind: canvas.ToolText, Start: canvas.PointF{X: 120, Y: 150}, Text: "on-start"},
		{ID: 8, Kind: canvas.ToolText, Start: canvas.PointF{X: 120, Y: 175}, Text: "inside"},
		{ID: 9, Kind: canvas.ToolCounter, Start: canvas.PointF{X: 120, Y: 185}, CounterNum: 1},
		{ID: 10, Kind: canvas.ToolCounter, Start: canvas.PointF{X: 120, Y: 225}, CounterNum: 2},
		// 11. Measure spanning band -> MeasBottom shifts by 60
		{
			ID: 11, Kind: canvas.ToolMeasure,
			Start:     canvas.PointF{X: 180, Y: 220},
			MeasLeft:  120, MeasRight: 240,
			MeasTop:   110, MeasBottom: 250,
		},
		// 12. Measure inside band -> dropped
		{
			ID: 12, Kind: canvas.ToolMeasure,
			Start:     canvas.PointF{X: 180, Y: 180},
			MeasLeft:  120, MeasRight: 240,
			MeasTop:   160, MeasBottom: 200,
		},
		// 13. Loupe above band with HasLoupeTarget below band -> lens stays, target shifts up by 60
		{
			ID: 13, Kind: canvas.ToolLoupe,
			Start:          canvas.PointF{X: 120, Y: 70},
			End:            canvas.PointF{X: 180, Y: 130},
			HasLoupeTarget: true,
			LoupeTarget:    canvas.PointF{X: 200, Y: 240},
		},
		// 14. Rect touching Start and extending to 151 (shrinks to 1px < 2px -> dropped)
		{
			ID: 14, Kind: canvas.ToolRect,
			Start: canvas.PointF{X: 120, Y: 149},
			End:   canvas.PointF{X: 200, Y: 180}, // remaps to 149..150 = 1px < 2px -> dropped!
		},
	}

	// Snapshot original values to assert strict immutability.
	snapshot := canvas.CloneAnnotations(origAnns)

	remapped := RemapAnnotations(origAnns, ox, oy, band)

	// Verify origAnns and its Points slices were never mutated.
	if len(origAnns) != len(snapshot) {
		t.Fatalf("input slice length mutated")
	}
	for i := range origAnns {
		if origAnns[i].Start != snapshot[i].Start || origAnns[i].End != snapshot[i].End ||
			origAnns[i].LoupeTarget != snapshot[i].LoupeTarget ||
			origAnns[i].MeasTop != snapshot[i].MeasTop || origAnns[i].MeasBottom != snapshot[i].MeasBottom {
			t.Fatalf("input annotation %d mutated", origAnns[i].ID)
		}
		for j := range origAnns[i].Points {
			if origAnns[i].Points[j] != snapshot[i].Points[j] {
				t.Fatalf("input annotation %d point %d mutated", origAnns[i].ID, j)
			}
		}
	}

	byID := map[int]canvas.Annotation{}
	for _, a := range remapped {
		byID[a.ID] = a
	}

	// Verify dropped IDs.
	for _, droppedID := range []int{4, 6, 8, 9, 12, 14} {
		if _, exists := byID[droppedID]; exists {
			t.Fatalf("expected annotation ID %d to be dropped, got %+v", droppedID, byID[droppedID])
		}
	}

	// Verify kept/remapped IDs.
	if a1, ok := byID[1]; !ok || a1.Start.Y != 70 || a1.End.Y != 120 {
		t.Fatalf("ID 1 mismatch: %+v", a1)
	}
	if a2, ok := byID[2]; !ok || a2.Start.Y != 170 || a2.End.Y != 230 {
		t.Fatalf("ID 2 mismatch: %+v", a2)
	}
	if a3, ok := byID[3]; !ok || a3.Start.Y != 120 || a3.End.Y != 180 {
		t.Fatalf("ID 3 mismatch: %+v", a3)
	}
	a5, ok := byID[5]
	if !ok || len(a5.Points) != 3 {
		t.Fatalf("ID 5 missing or wrong point count: %+v", a5)
	}
	if a5.Points[0].Y != 130 || a5.Points[1].Y != 150 || a5.Points[2].Y != 190 {
		t.Fatalf("ID 5 points = %+v, want Y=(130, 150, 190)", a5.Points)
	}
	if a7, ok := byID[7]; !ok || a7.Start.Y != 150 {
		t.Fatalf("ID 7 boundary text should remain at 150, got %+v", a7)
	}
	if a10, ok := byID[10]; !ok || a10.Start.Y != 165 {
		t.Fatalf("ID 10 counter should shift to 165, got %+v", a10)
	}
	if a11, ok := byID[11]; !ok || a11.MeasTop != 110 || a11.MeasBottom != 190 || a11.Start.Y != 160 {
		t.Fatalf("ID 11 measure mismatch: %+v", a11)
	}
	if a13, ok := byID[13]; !ok || a13.Start.Y != 70 || a13.End.Y != 130 || a13.LoupeTarget.Y != 180 {
		t.Fatalf("ID 13 loupe mismatch: %+v", a13)
	}

	// Verify Vertical cut in Studio (origin 0, 0).
	vertBand := Band{Valid: true, Axis: AxisVertical, Start: 100, End: 150}
	vertIn := []canvas.Annotation{
		{ID: 1, Kind: canvas.ToolMeasure, Start: canvas.PointF{X: 160, Y: 50}, MeasLeft: 80, MeasRight: 200, MeasTop: 40, MeasBottom: 80},
		{ID: 2, Kind: canvas.ToolArrow, Start: canvas.PointF{X: 110, Y: 20}, End: canvas.PointF{X: 140, Y: 90}}, // strictly inside X (100,150) -> dropped
	}
	vertOut := RemapAnnotations(vertIn, 0, 0, vertBand)
	if len(vertOut) != 1 || vertOut[0].ID != 1 || vertOut[0].MeasLeft != 80 || vertOut[0].MeasRight != 150 || vertOut[0].Start.X != 110 {
		t.Fatalf("vertical Studio remap mismatch: %+v", vertOut)
	}
}

func TestDrawPreviewSmokeHeadless(t *testing.T) {
	for _, tc := range []struct {
		name string
		band Band
	}{
		{"Horizontal", Band{Valid: true, Axis: AxisHorizontal, Start: 70, End: 170}},
		{"Vertical", Band{Valid: true, Axis: AxisVertical, Start: 90, End: 170}},
		{"NarrowVertical", Band{Valid: true, Axis: AxisVertical, Start: 120, End: 136}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tt := ui.NewTesterWith(func(c *ui.Context) {
				c.SetTheme(ui.DarkTheme())
				ui.Box(c).Fill().Draw(func(pt *ui.Painter, r ui.Rect) {
					pt.Fill(r, ui.Hex("#F8FAFC"), 0)
					DrawPreview(pt, ui.Rect{X: 20, Y: 20, W: 300, H: 220}, 300, 220, tc.band, ui.Hex("#1E62F0"))
				})
			}, 340, 260, ui.TesterOptions{
				Preferences: ui.Preferences{ReduceMotion: true, ReduceTransparency: true},
			})
			img := tt.Image()
			if img == nil || img.Bounds().Dx() != 340 || img.Bounds().Dy() != 260 {
				t.Fatalf("unexpected tester image bounds: %v", img.Bounds())
			}
			// Sample inside the band center vs untouched margin to confirm preview drew cleanly.
			cx := 20 + (tc.band.Start+tc.band.End)/2
			cy := 20 + 110
			if tc.band.Axis == AxisHorizontal {
				cx = 20 + 150
				cy = 20 + (tc.band.Start+tc.band.End)/2
			}
			if got, bg := img.RGBAAt(cx, cy), img.RGBAAt(5, 5); got == bg {
				t.Fatalf("expected preview band at (%d,%d) to differ from background %v, got %v", cx, cy, bg, got)
			}
		})
	}
}

func TestIconsCutoutRendersCleanly(t *testing.T) {
	renderIcon := func(active bool) *image.RGBA {
		tt := ui.NewTesterWith(func(c *ui.Context) {
			c.SetTheme(ui.DarkTheme())
			ui.Box(c).Fill().Draw(func(pt *ui.Painter, r ui.Rect) {
				pt.Fill(r, ui.Hex("#0F172A"), 0)
				pt.Icon(icons.Cutout.For(active), ui.Rect{X: 4, Y: 4, W: 40, H: 40}, ui.Hex("#FFFFFF"))
			})
		}, 48, 48, ui.TesterOptions{
			Preferences: ui.Preferences{ReduceMotion: true, ReduceTransparency: true},
		})
		return tt.Image()
	}

	idleImg := renderIcon(false)
	activeImg := renderIcon(true)
	bg := color.RGBA{15, 23, 42, 255}

	var idleLit, activeLit, diff int
	for y := range 48 {
		for x := range 48 {
			ci := idleImg.RGBAAt(x, y)
			ca := activeImg.RGBAAt(x, y)
			if ci != bg {
				idleLit++
			}
			if ca != bg {
				activeLit++
			}
			if ci != ca {
				diff++
			}
		}
	}
	if idleLit < 60 || activeLit < 80 || diff < 40 {
		t.Fatalf("Cutout icon pair failed render check: idleLit=%d activeLit=%d diff=%d", idleLit, activeLit, diff)
	}
}
