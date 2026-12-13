package icons

import (
	"bytes"
	"go/ast"
	"go/parser"
	"go/token"
	"image"
	"image/color"
	"image/png"
	"os"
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
// PNG bytes without premultiplied edge channel overflow.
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
		maxCornerA := uint8(0)
		if size <= 16 {
			maxCornerA = 4
		}
		if nrgba.NRGBAAt(0, 0).A > maxCornerA {
			t.Fatalf("AppIconPNG(%d) top-left corner outside squircle must be transparent, got alpha %d", size, nrgba.NRGBAAt(0, 0).A)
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
