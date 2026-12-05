package glasswork

import (
	"go/ast"
	"go/parser"
	"go/token"
	"math"
	"os"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
)

// TestGlassTransitionFlickerAndWrapInvariants enforces D3D11 backdrop flicker prevention
// and single-line CJK non-wrapping across Koma's Liquid Glass transitions.
func TestGlassTransitionFlickerAndWrapInvariants(t *testing.T) {
	transitions := []struct {
		name string
		tr   ui.ElementTransition
	}{
		{"PanelTransition", PanelTransition(0, 10)},
		{"ToolbarAppearTransition", ToolbarAppearTransition(6)},
		{"MorphBarTransition", MorphBarTransition(8)},
		{"StaggeredEnterTransition", StaggeredEnterTransition(2)},
	}
	for _, tc := range transitions {
		if tc.tr.Enter != nil && tc.tr.Enter.Blur != 0 {
			t.Errorf("%s sets Enter.Blur=%v (causes D3D11 BackdropBlur flicker)", tc.name, tc.tr.Enter.Blur)
		}
		if tc.tr.Exit != nil && tc.tr.Exit.Blur != 0 {
			t.Errorf("%s sets Exit.Blur=%v (causes D3D11 BackdropBlur flicker)", tc.name, tc.tr.Exit.Blur)
		}
	}

	tb := ToolbarAppearTransition(6)
	if (tb.Enter != nil && tb.Enter.Scale != 0) || (tb.Exit != nil && tb.Exit.Scale != 0) {
		t.Errorf("ToolbarAppearTransition must not scale parent bounds (got enter=%+v exit=%+v)", tb.Enter, tb.Exit)
	}

	mb := MorphBarTransition(8)
	if mb.Size {
		t.Errorf("MorphBarTransition must not set Size: true (causes mid-transition CJK vertical wrapping)")
	}
}

// TestGlassPresetBorderAndRimInvariants enforces that PresetLens and PresetTinted
// never draw chalky outer border rings (borderAlpha=0, borderW=0, no p.Stroke outside
// ReduceTransparency), and that studio rim lighting never adds an `up` term that
// turns top edges into bright white stripes.
func TestGlassPresetBorderAndRimInvariants(t *testing.T) {
	srcBytes, err := os.ReadFile("glasswork.go")
	if err != nil {
		t.Fatalf("read glasswork.go: %v", err)
	}
	src := string(srcBytes)

	// 1. Studio rim lighting must not include an `up` term.
	for i, line := range strings.Split(src, "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "studio :=") {
			if strings.Contains(trimmed, "up*") || strings.Contains(trimmed, "*up") {
				t.Errorf("glasswork.go:%d studio rim lighting must not include an 'up' term (creates top-edge white stripe): %s", i+1, trimmed)
			}
		}
	}

	// 2. AST check: PresetLens (default) and PresetTinted keep borderAlpha=0, borderW=0;
	// paintOptical only calls p.Stroke inside the ReduceTransparency guard.
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, "glasswork.go", srcBytes, 0)
	if err != nil {
		t.Fatalf("parse glasswork.go: %v", err)
	}

	var foundPaintOptical bool
	for _, decl := range file.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok || fn.Name.Name != "paintOptical" || fn.Body == nil {
			continue
		}
		foundPaintOptical = true
		ast.Inspect(fn.Body, func(n ast.Node) bool {
			// Skip the ReduceTransparency early-return block when checking p.Stroke.
			if ifStmt, ok := n.(*ast.IfStmt); ok {
				if sel, ok := ifStmt.Cond.(*ast.SelectorExpr); ok && sel.Sel.Name == "ReduceTransparency" {
					return false
				}
			}
			if call, ok := n.(*ast.CallExpr); ok {
				if sel, ok := call.Fun.(*ast.SelectorExpr); ok && sel.Sel.Name == "Stroke" {
					pos := fset.Position(call.Pos())
					t.Errorf("%s:%d paintOptical must not call p.Stroke outside ReduceTransparency", pos.Filename, pos.Line)
				}
			}
			return true
		})

		// Check PresetTinted and default (PresetLens) borderAlpha/borderW assignments.
		ast.Inspect(fn.Body, func(n ast.Node) bool {
			sw, ok := n.(*ast.SwitchStmt)
			if !ok {
				return true
			}
			for _, stmt := range sw.Body.List {
				cc, ok := stmt.(*ast.CaseClause)
				if !ok {
					continue
				}
				isLensOrTinted := len(cc.List) == 0 // default -> PresetLens
				for _, expr := range cc.List {
					if id, ok := expr.(*ast.Ident); ok && id.Name == "PresetTinted" {
						isLensOrTinted = true
					}
				}
				if !isLensOrTinted {
					continue
				}
				var sawAlphaZero, sawWZero bool
				for _, bodyStmt := range cc.Body {
					as, ok := bodyStmt.(*ast.AssignStmt)
					if !ok || len(as.Lhs) != 1 || len(as.Rhs) != 1 {
						continue
					}
					lhs, ok := as.Lhs[0].(*ast.Ident)
					if !ok {
						continue
					}
					rhs, ok := as.Rhs[0].(*ast.BasicLit)
					if !ok {
						continue
					}
					if lhs.Name == "borderAlpha" && (rhs.Value == "0" || rhs.Value == "0.0") {
						sawAlphaZero = true
					}
					if lhs.Name == "borderW" && (rhs.Value == "0" || rhs.Value == "0.0") {
						sawWZero = true
					}
				}
				if !sawAlphaZero || !sawWZero {
					pos := fset.Position(cc.Pos())
					t.Errorf("%s:%d PresetLens/PresetTinted case must set borderAlpha = 0.0 and borderW = 0.0", pos.Filename, pos.Line)
				}
			}
			return false
		})
	}
	if !foundPaintOptical {
		t.Fatalf("paintOptical function not found in glasswork.go")
	}
}

// TestHoverEnterJumpsCursorLightWithoutTopEdgeSweep verifies BuildMaterial jumps
// LightPos immediately to cursor entry coordinates on the first hovered frame
// instead of interpolating across the top edge from a resting offset.
func TestHoverEnterJumpsCursorLightWithoutTopEdgeSweep(t *testing.T) {
	var lastMat interactiveSurface
	surf := Dark()

	view := func(c *ui.Context) {
		ui.Box(c).Fill().Children(func() {
			b := ui.Box(c.Key("hover-pill")).Absolute().Left(20).Top(20).Width(200).Height(44).Radius(22)
			m := surf.BuildMaterial(b)
			if is, ok := m.(interactiveSurface); ok {
				lastMat = is
			}
			b.Material(m)
		})
	}

	tt := ui.NewTesterWith(view, 300, 120, ui.TesterOptions{
		Preferences: ui.Preferences{ReduceMotion: false, ReduceTransparency: true},
	})
	// Move directly near the right edge of the pill (box local x ≈ 180, y ≈ 30).
	tt.Move(200, 50)
	tt.Frame()

	if math.Abs(float64(lastMat.lightX-180)) > 2.0 || math.Abs(float64(lastMat.lightY-30)) > 2.0 {
		t.Fatalf("expected hover-enter light position to jump immediately to cursor (180, 30), got (%.1f, %.1f)", lastMat.lightX, lastMat.lightY)
	}
}

// TestApplyLiquidButtonSkipsZeroBounds verifies ApplyLiquidButton safely skips frame-0
// zero-sized elements without panicking.
func TestApplyLiquidButtonSkipsZeroBounds(t *testing.T) {
	view := func(c *ui.Context) {
		b := ui.Box(c.Key("zero-btn")).Width(0).Height(0)
		ApplyLiquidButton(b, PrimaryButtonOpts())
	}
	tt := ui.NewTesterWith(view, 120, 80, ui.TesterOptions{
		Preferences: ui.Preferences{ReduceMotion: true, ReduceTransparency: true},
	})
	tt.Frame()
}
