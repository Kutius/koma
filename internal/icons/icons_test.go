package icons

import (
	"bytes"
	"go/ast"
	"go/parser"
	"go/token"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// TestAllSolarIconPairsValid parses icons.go to verify every pair(...) definition
// supplies both non-empty Idle (Line Duotone) and Active (Bold Duotone) SVG bodies
// without trivial <clipPath> wrappers.
func TestAllSolarIconPairsValid(t *testing.T) {
	src, err := os.ReadFile("icons.go")
	if err != nil {
		t.Fatalf("read icons.go: %v", err)
	}
	if strings.Contains(strings.ToLower(string(src)), "<clippath") {
		t.Fatalf("icons.go contains <clipPath>; strip full-canvas clipPath wrappers from Solar SVGs")
	}

	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, "icons.go", src, 0)
	if err != nil {
		t.Fatalf("parse icons.go: %v", err)
	}

	pairCount := 0
	ast.Inspect(file, func(n ast.Node) bool {
		vs, ok := n.(*ast.ValueSpec)
		if !ok || len(vs.Names) != 1 || len(vs.Values) != 1 {
			return true
		}
		call, ok := vs.Values[0].(*ast.CallExpr)
		if !ok {
			return true
		}
		fn, ok := call.Fun.(*ast.Ident)
		if !ok || fn.Name != "pair" {
			return true
		}
		name := vs.Names[0].Name
		if len(call.Args) != 2 {
			t.Errorf("icon %s pair() expects 2 args, got %d", name, len(call.Args))
			return true
		}
		for idx, arg := range call.Args {
			bl, ok := arg.(*ast.BasicLit)
			if !ok {
				t.Errorf("icon %s arg %d is not a string literal", name, idx)
				continue
			}
			body, err := strconv.Unquote(bl.Value)
			if err != nil || strings.TrimSpace(body) == "" {
				t.Errorf("icon %s arg %d has empty SVG body", name, idx)
			}
			if !strings.Contains(body, "currentColor") {
				t.Errorf("icon %s arg %d should use currentColor for adaptive glass contrast", name, idx)
			}
		}
		pairCount++
		return true
	})

	if pairCount < 20 {
		t.Fatalf("expected >= 20 Solar IconPair definitions in icons.go, found %d", pairCount)
	}
	if CaptureArea.For(false) != CaptureArea.Idle || CaptureArea.For(true) != CaptureArea.Active {
		t.Fatalf("IconPair.For() did not select Idle/Active properly")
	}
}

// TestAppIconPNGUsesStraightAlphaNRGBA ensures AppIconPNG encodes straight-alpha NRGBA
// PNG bytes without premultiplied edge channel overflow, and preserves the A3
// "Corner-Peeking Optical Frame" composition (dark fluted upper-left, ivory crop bracket,
// luminous royal-cobalt lower-right glass slab) across tray and hi-res sizes.
func TestAppIconPNGUsesStraightAlphaNRGBA(t *testing.T) {
	for _, size := range []int{16, 32, 64, 128} {
		data := AppIconPNG(size)
		if len(data) == 0 {
			t.Fatalf("AppIconPNG(%d) returned empty bytes", size)
		}
		img, err := png.Decode(bytes.NewReader(data))
		if err != nil {
			t.Fatalf("AppIconPNG(%d) invalid PNG: %v", size, err)
		}
		if img.Bounds().Dx() != size || img.Bounds().Dy() != size {
			t.Fatalf("AppIconPNG(%d) got bounds %v", size, img.Bounds())
		}
		if img.ColorModel() != color.NRGBAModel {
			t.Fatalf("AppIconPNG(%d) must encode straight-alpha NRGBA, got %T", size, img.ColorModel())
		}
		nrgba := img.(*image.NRGBA)
		// Corner outside squircle must remain transparent (allow tiny AA feather at 16px)
		maxCornerA := uint8(0)
		if size <= 16 {
			maxCornerA = 4
		}
		if nrgba.NRGBAAt(0, 0).A > maxCornerA {
			t.Fatalf("AppIconPNG(%d) top-left corner outside squircle must be transparent, got alpha %d", size, nrgba.NRGBAAt(0, 0).A)
		}
		// Lower-right interior must be strongly royal-cobalt blue (B >> R)
		br := nrgba.NRGBAAt(size*3/4, size*3/4)
		if br.A < 250 || int(br.B) <= int(br.R)+80 {
			t.Fatalf("AppIconPNG(%d) lower-right slab should be luminous royal-cobalt, got %+v", size, br)
		}
	}

	// Verify AppIconPNG cache returns an independent copy so caller mutation cannot corrupt it.
	a128 := AppIconPNG(128)
	origByte := a128[0]
	a128[0] ^= 0xFF
	b128 := AppIconPNG(128)
	if b128[0] != origByte {
		t.Fatalf("AppIconPNG(128) cache was mutated by caller write")
	}

	if outDir := os.Getenv("KOMA_ICON_QA_DIR"); outDir != "" {
		if err := os.MkdirAll(outDir, 0o755); err != nil {
			t.Fatalf("mkdir %s: %v", outDir, err)
		}
		p512 := AppIconPNG(512)
		if err := os.WriteFile(filepath.Join(outDir, "icon_512.png"), p512, 0o644); err != nil {
			t.Fatalf("write icon_512.png: %v", err)
		}
		// Build a dual-backdrop (light alabaster + dark obsidian) multi-size QA contact sheet
		sizes := []int{16, 24, 32, 48, 64, 128}
		const sheetW, sheetH = 680, 380
		sheet := image.NewRGBA(image.Rect(0, 0, sheetW, sheetH))
		draw.Draw(sheet, image.Rect(0, 0, sheetW, sheetH/2), &image.Uniform{color.RGBA{244, 242, 236, 255}}, image.Point{}, draw.Src)
		draw.Draw(sheet, image.Rect(0, sheetH/2, sheetW, sheetH), &image.Uniform{color.RGBA{18, 19, 23, 255}}, image.Point{}, draw.Src)
		x := 36
		for _, sz := range sizes {
			decoded, err := png.Decode(bytes.NewReader(AppIconPNG(sz)))
			if err != nil {
				t.Fatalf("decode %d: %v", sz, err)
			}
			yLight := (sheetH/2 - sz) / 2
			yDark := sheetH/2 + (sheetH/2-sz)/2
			draw.Draw(sheet, image.Rect(x, yLight, x+sz, yLight+sz), decoded, image.Point{}, draw.Over)
			draw.Draw(sheet, image.Rect(x, yDark, x+sz, yDark+sz), decoded, image.Point{}, draw.Over)
			x += sz + 42
		}
		var sb bytes.Buffer
		_ = png.Encode(&sb, sheet)
		if err := os.WriteFile(filepath.Join(outDir, "icon_sizes_qa.png"), sb.Bytes(), 0o644); err != nil {
			t.Fatalf("write icon_sizes_qa.png: %v", err)
		}
	}
}

// BenchmarkAppIconPNGStartup simulates Koma's startup icon path: 32px tray icon +
// two 128px calls (Studio brand bitmap + native updater icon).
func BenchmarkAppIconPNGStartup(b *testing.B) {
	b.ReportAllocs()
	for b.Loop() {
		_ = AppIconPNG(32)
		_ = AppIconPNG(128)
		_ = AppIconPNG(128)
	}
}
