package glasswork

import (
	"math"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

func TestLiquidSpringPresetsValid(t *testing.T) {
	springs := []struct {
		name string
		anim ui.Animation
	}{
		{"SpringSnap", SpringSnap},
		{"SpringPress", SpringPress},
		{"SpringHoverX", SpringHoverX},
		{"SpringHoverY", SpringHoverY},
		{"SpringSlide", SpringSlide},
		{"SpringToolbar", SpringToolbar},
		{"SpringPanel", SpringPanel},
		{"SpringCursor", SpringCursor},
		{"SpringGlowRise", SpringGlowRise},
		{"SpringGlowFade", SpringGlowFade},
		{"SpringGlowSpread", SpringGlowSpread},
		{"SpringPullFollow", SpringPullFollow},
		{"SpringPullRelease", SpringPullRelease},
		{"SpringContent", SpringContent},
		{"SpringSelectOpen", SpringSelectOpen},
		{"SpringSelectClose", SpringSelectClose},
		{"SpringNeckAttach", SpringNeckAttach},
		{"SpringNeckSnap", SpringNeckSnap},
		{"SpringSelectChevron", SpringSelectChevron},
	}

	for _, s := range springs {
		if st := s.anim.Spring.SettleTime(); st <= 0 {
			t.Errorf("%s expected positive settle time, got %v", s.name, st)
		}
		if p := s.anim.Spring.Progress(100 * time.Millisecond); math.IsNaN(p) || math.IsInf(p, 0) {
			t.Errorf("%s progress is invalid: %v", s.name, p)
		}
	}
}

func TestRubberBandPullAndStretch(t *testing.T) {
	if got := rubberBandPull(0, 10); got != 0 {
		t.Fatalf("expected 0 at rest, got %v", got)
	}
	pSmall := rubberBandPull(5, 10)
	pBig := rubberBandPull(500, 10)
	if pSmall <= 0 || pSmall >= pBig || pBig >= 10 {
		t.Fatalf("expected monotonic bounded rubberband: small=%v big=%v", pSmall, pBig)
	}
	if math.Abs(float64(rubberBandPull(-20, 10)+rubberBandPull(20, 10))) > 1e-5 {
		t.Fatalf("expected odd symmetry in rubberBandPull")
	}

	// Horizontal pull should translate right, stretch X > 1, and thin Y < 1 (liquid volume conservation).
	tx, ty, sx, sy := computePullStretch(60, 0, 140, 44)
	if tx <= 0 || ty != 0 {
		t.Fatalf("unexpected translation for horizontal pull: tx=%v ty=%v", tx, ty)
	}
	if sx <= 1.0 || sy >= 1.0 {
		t.Fatalf("expected stretch along X and thinning along Y, got sx=%v sy=%v", sx, sy)
	}
}
