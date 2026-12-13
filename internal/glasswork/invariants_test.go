package glasswork

import (
	"go/ast"
	"go/parser"
	"go/token"
	"math"
	"os"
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

// TestGlassPresetBorderAndRimInvariants enforces that PresetLens (in paintOptical)
// and PresetTinted (in paintZeroBackdrop) keep border alpha at 0 and never call
// p.Stroke outside the ReduceTransparency fallback.
func TestGlassPresetBorderAndRimInvariants(t *testing.T) {
	srcBytes, err := os.ReadFile("glasswork.go")
	if err != nil {
		t.Fatalf("read glasswork.go: %v", err)
	}

	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, "glasswork.go", srcBytes, 0)
	if err != nil {
		t.Fatalf("parse glasswork.go: %v", err)
	}

	checkNoStrokeOutsideReduceTransparency := func(fn *ast.FuncDecl) {
		ast.Inspect(fn.Body, func(n ast.Node) bool {
			if ifStmt, ok := n.(*ast.IfStmt); ok {
				if sel, ok := ifStmt.Cond.(*ast.SelectorExpr); ok && sel.Sel.Name == "ReduceTransparency" {
					return false
				}
			}
			if call, ok := n.(*ast.CallExpr); ok {
				if sel, ok := call.Fun.(*ast.SelectorExpr); ok && sel.Sel.Name == "Stroke" {
					pos := fset.Position(call.Pos())
					t.Errorf("%s:%d %s must not call p.Stroke outside ReduceTransparency", pos.Filename, pos.Line, fn.Name.Name)
				}
			}
			return true
		})
	}

	var foundPaintOptical, foundPaintZeroBackdrop bool
	for _, decl := range file.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok || fn.Body == nil {
			continue
		}
		switch fn.Name.Name {
		case "paintOptical":
			foundPaintOptical = true
			checkNoStrokeOutsideReduceTransparency(fn)

			// Verify default (PresetLens) sets borderAlpha = 0.0.
			ast.Inspect(fn.Body, func(n ast.Node) bool {
				sw, ok := n.(*ast.SwitchStmt)
				if !ok {
					return true
				}
				for _, stmt := range sw.Body.List {
					cc, ok := stmt.(*ast.CaseClause)
					if !ok || len(cc.List) != 0 { // default -> PresetLens
						continue
					}
					sawAlphaZero := false
					for _, bodyStmt := range cc.Body {
						as, ok := bodyStmt.(*ast.AssignStmt)
						if !ok || len(as.Lhs) != 1 || len(as.Rhs) != 1 {
							continue
						}
						lhs, ok := as.Lhs[0].(*ast.Ident)
						rhs, rok := as.Rhs[0].(*ast.BasicLit)
						if ok && rok && lhs.Name == "borderAlpha" && (rhs.Value == "0" || rhs.Value == "0.0") {
							sawAlphaZero = true
						}
					}
					if !sawAlphaZero {
						pos := fset.Position(cc.Pos())
						t.Errorf("%s:%d PresetLens default case must set borderAlpha = 0.0", pos.Filename, pos.Line)
					}
				}
				return false
			})

		case "paintZeroBackdrop":
			foundPaintZeroBackdrop = true
			checkNoStrokeOutsideReduceTransparency(fn)

			// Verify PresetTinted branch sets zBorderA = 0.0.
			sawTintedZero := false
			ast.Inspect(fn.Body, func(n ast.Node) bool {
				ifStmt, ok := n.(*ast.IfStmt)
				if !ok {
					return true
				}
				be, ok := ifStmt.Cond.(*ast.BinaryExpr)
				if !ok {
					return true
				}
				rhs, ok := be.Y.(*ast.Ident)
				if !ok || rhs.Name != "PresetTinted" {
					return true
				}
				ast.Inspect(ifStmt.Body, func(inner ast.Node) bool {
					as, ok := inner.(*ast.AssignStmt)
					if !ok {
						return true
					}
					for i, lhsExpr := range as.Lhs {
						if i >= len(as.Rhs) {
							continue
						}
						lhs, ok := lhsExpr.(*ast.Ident)
						rhsLit, rok := as.Rhs[i].(*ast.BasicLit)
						if ok && rok && lhs.Name == "zBorderA" && (rhsLit.Value == "0" || rhsLit.Value == "0.0") {
							sawTintedZero = true
						}
					}
					return true
				})
				return false
			})
			if !sawTintedZero {
				pos := fset.Position(fn.Pos())
				t.Errorf("%s:%d paintZeroBackdrop PresetTinted branch must set zBorderA = 0.0", pos.Filename, pos.Line)
			}
		}
	}
	if !foundPaintOptical {
		t.Fatalf("paintOptical function not found in glasswork.go")
	}
	if !foundPaintZeroBackdrop {
		t.Fatalf("paintZeroBackdrop function not found in glasswork.go")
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
