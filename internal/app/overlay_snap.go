package app

import (
	"image"
	"math"
	"time"

	"github.com/egoist/mygo/ui"

	"koma/internal/canvas"
	"koma/internal/winapi"
)

// snapPolicy controls how pre-selection smart snapping behaves as the mouse moves.
// Default is snapPolicyWindow (calm top-level window snap, zero UIA overhead).
// Drilling into child elements enters snapPolicyElement (holding the chosen
// container while cursor stays inside it); stepping back out to the full window
// restores sticky snapPolicyWindow and never expands past the top-level window.
type snapPolicy int

const (
	snapPolicyWindow  snapPolicy = iota // Default: snap top-level windows (or full screen on empty desktop)
	snapPolicyElement                   // Element-level mode: probe UIA on demand, hold chosen container while inside it
)

// SetWindowElementsForTest injects deterministic element rectangles for a
// window handle so headless UI tests can verify element-level snapping and
// parent/child hierarchy stepping without relying on live desktop windows.
func (s *overlaySession) SetWindowElementsForTest(hwnd uintptr, elems []winapi.SnapRect) {
	if s == nil || hwnd == 0 {
		return
	}
	s.elemMu.Lock()
	if s.elemShallow == nil {
		s.elemShallow = make(map[uintptr][]winapi.SnapRect)
	}
	if s.elemShallowGo == nil {
		s.elemShallowGo = make(map[uintptr]bool)
	}
	copied := make([]winapi.SnapRect, len(elems))
	copy(copied, elems)
	s.elemShallow[hwnd] = copied
	s.elemShallowGo[hwnd] = true
	s.elemVersion++
	s.elemMu.Unlock()
}

func (s *overlaySession) currentElemVersion() uint64 {
	if s == nil {
		return 0
	}
	s.elemMu.Lock()
	v := s.elemVersion
	s.elemMu.Unlock()
	return v
}

func (s *overlaySession) ensureProber() *winapi.ElementProber {
	if s == nil || s.isClosed() {
		return nil
	}
	s.closedMu.Lock()
	if s.closed {
		s.closedMu.Unlock()
		return nil
	}
	if s.prober == nil {
		s.prober = winapi.NewElementProber()
	}
	p := s.prober
	s.closedMu.Unlock()
	return p
}

func (s *overlaySession) hasCachedElements(hwnd uintptr) bool {
	if s == nil || hwnd == 0 {
		return false
	}
	s.elemMu.Lock()
	ok := len(s.elemShallow[hwnd]) > 0 || len(s.elemPoint[hwnd]) > 0
	s.elemMu.Unlock()
	return ok
}

func (s *overlaySession) windowElements(hwnd uintptr) []winapi.SnapRect {
	if s == nil || hwnd == 0 {
		return nil
	}
	s.elemMu.Lock()
	sh := s.elemShallow[hwnd]
	pt := s.elemPoint[hwnd]
	if len(sh) == 0 && len(pt) == 0 {
		s.elemMu.Unlock()
		return nil
	}
	out := make([]winapi.SnapRect, 0, len(sh)+len(pt))
	out = append(out, sh...)
	out = append(out, pt...)
	s.elemMu.Unlock()
	return out
}

// requestWindowElements lazily initializes the COM UIA prober and schedules
// bounded background element discovery for hwnd. It is ONLY called when the
// user explicitly enters element-level snapping (never in default Window mode).
func (s *overlaySession) requestWindowElements(p *overlayPane, lw localWinRect, pt image.Point, immediate bool) {
	if s == nil || lw.handle == 0 || lw.winBounds.Empty() || s.isClosed() {
		return
	}
	prober := s.ensureProber()
	if prober == nil {
		return
	}
	hwnd := lw.handle
	bounds := lw.winBounds

	needShallow := false
	needPoint := false
	var pointSeq uint64

	s.elemMu.Lock()
	if s.elemShallow == nil {
		s.elemShallow = make(map[uintptr][]winapi.SnapRect)
	}
	if s.elemShallowGo == nil {
		s.elemShallowGo = make(map[uintptr]bool)
	}
	if s.elemPoint == nil {
		s.elemPoint = make(map[uintptr][]winapi.SnapRect)
	}
	if s.elemPointPt == nil {
		s.elemPointPt = make(map[uintptr]image.Point)
	}
	if !s.elemShallowGo[hwnd] {
		s.elemShallowGo[hwnd] = true
		needShallow = true
	}
	prevPt, hasPrev := s.elemPointPt[hwnd]
	dx := pt.X - prevPt.X
	dy := pt.Y - prevPt.Y
	if immediate || !hasPrev || dx*dx+dy*dy >= 144 { // >= 12px moved
		s.elemPointPt[hwnd] = pt
		s.elemPointSeq++
		pointSeq = s.elemPointSeq
		needPoint = true
	}
	if needPoint && s.elemPointTimer != nil {
		s.elemPointTimer.Stop()
	}
	if needPoint && !immediate {
		delay := 35 * time.Millisecond
		s.elemPointTimer = time.AfterFunc(delay, func() {
			s.runPointProbe(prober, p, hwnd, bounds, pt, pointSeq)
		})
	}
	s.elemMu.Unlock()

	if needShallow {
		go func() {
			if s.isClosed() {
				return
			}
			elems := prober.CollectShallow(hwnd, bounds)
			if s.isClosed() {
				return
			}
			s.elemMu.Lock()
			if s.elemShallow != nil && (len(elems) > 0 || len(s.elemShallow[hwnd]) == 0) {
				s.elemShallow[hwnd] = elems
				s.elemVersion++
			}
			s.elemMu.Unlock()
			if p != nil {
				p.invalidateWin()
			}
		}()
	}

	if needPoint && immediate {
		go s.runPointProbe(prober, p, hwnd, bounds, pt, pointSeq)
	}
}

func (s *overlaySession) runPointProbe(prober *winapi.ElementProber, p *overlayPane, hwnd uintptr, bounds image.Rectangle, pt image.Point, seq uint64) {
	if s.isClosed() || prober == nil {
		return
	}
	s.elemMu.Lock()
	stale := s.elemPointSeq != seq
	s.elemMu.Unlock()
	if stale {
		return
	}
	elems := prober.ProbePoint(hwnd, bounds, pt)
	if s.isClosed() {
		return
	}
	s.elemMu.Lock()
	if s.elemPoint != nil && s.elemPointSeq == seq {
		s.elemPoint[hwnd] = elems
		s.elemVersion++
	}
	s.elemMu.Unlock()
	if p != nil {
		p.invalidateWin()
	}
}

func (p *overlayPane) screenTarget(viewW, viewH float32) localSnapTarget {
	return localSnapTarget{
		title:    "全屏",
		x0:       0,
		y0:       0,
		x1:       viewW,
		y1:       viewH,
		isScreen: true,
	}
}

func pointInSnapRect(x, y float32, r ui.Rect) bool {
	return x >= r.X && x <= r.X+r.W && y >= r.Y && y <= r.Y+r.H
}

func (p *overlayPane) buildFullSnapStack(lw localWinRect, mx, my, viewW, viewH float32, includeElements bool) []localSnapTarget {
	var stack []localSnapTarget

	if includeElements && p.capture.Image != nil && viewW > 0 && viewH > 0 {
		monB := p.capture.Monitor.Bounds
		px, py := p.dipToPx(mx, my, viewW, viewH)
		vpt := image.Pt(monB.Min.X+px, monB.Min.Y+py)

		winInfo := winapi.WindowInfo{
			Handle:       lw.handle,
			Title:        lw.title,
			Bounds:       lw.winBounds,
			CornerRadius: lw.cornerRadius,
			Maximized:    lw.maximized,
		}
		if winInfo.Bounds.Empty() {
			winInfo.Bounds = image.Rect(
				monB.Min.X+lw.pxRect.Min.X,
				monB.Min.Y+lw.pxRect.Min.Y,
				monB.Min.X+lw.pxRect.Max.X,
				monB.Min.Y+lw.pxRect.Max.Y,
			)
		}

		var elems []winapi.SnapRect
		if p.session != nil && lw.handle != 0 {
			elems = p.session.windowElements(lw.handle)
		}
		rawStack := winapi.BuildSnapStack(winInfo, elems, vpt)
		iw := float32(max(1, p.capture.Image.Bounds().Dx()))
		ih := float32(max(1, p.capture.Image.Bounds().Dy()))
		pxToDipX := viewW / iw
		pxToDipY := viewH / ih

		stack = make([]localSnapTarget, 0, len(rawStack)+1)
		for _, t := range rawStack {
			inter := t.Bounds.Intersect(monB)
			if inter.Dx() < 12 || inter.Dy() < 12 {
				continue
			}
			stack = append(stack, localSnapTarget{
				title:        t.Title,
				x0:           float32(inter.Min.X-monB.Min.X) * pxToDipX,
				y0:           float32(inter.Min.Y-monB.Min.Y) * pxToDipY,
				x1:           float32(inter.Max.X-monB.Min.X) * pxToDipX,
				y1:           float32(inter.Max.Y-monB.Min.Y) * pxToDipY,
				isWindow:     t.IsWindow,
				cornerRadius: t.CornerRadius,
				maximized:    t.Maximized,
			})
		}
	}

	if len(stack) == 0 {
		stack = append(stack, localSnapTarget{
			title:        lw.title,
			x0:           lw.x0,
			y0:           lw.y0,
			x1:           lw.x1,
			y1:           lw.y1,
			isWindow:     true,
			cornerRadius: lw.cornerRadius,
			maximized:    lw.maximized,
		})
	}
	return stack
}

// refreshSnapStack updates the hover snap target at (mx, my) respecting the
// active sticky snapPolicy:
//   - snapPolicyWindow: stays on top-level windows (0 UIA calls, 0 allocations when window unchanged)
//   - snapPolicyElement: probes UIA on demand; holds a pinned container steady while cursor stays inside it
func (p *overlayPane) refreshSnapStack(mx, my, viewW, viewH float32) {
	if !p.snapEnabled || !p.mouseInside {
		p.hoveredWinIdx = -1
		p.snapStack = nil
		p.snapLevel = 0
		p.snapPinned = false
		p.snapWantInner = false
		return
	}

	curVer := uint64(0)
	if p.session != nil {
		curVer = p.session.currentElemVersion()
	}

	prevWinIdx := p.hoveredWinIdx
	winIdx := p.findHoveredWindow(mx, my)
	p.hoveredWinIdx = winIdx

	// Hovering empty desktop (no window underneath) -> clean full-screen snap.
	if winIdx < 0 || winIdx >= len(p.localWins) {
		p.snapPinned = false
		p.snapWantInner = false
		if viewW > 0 && viewH > 0 {
			if len(p.snapStack) == 1 && p.snapStack[0].isScreen && p.snapStack[0].x1 == viewW && p.snapStack[0].y1 == viewH {
				p.snapLevel = 0
				return
			}
			p.snapStack = []localSnapTarget{p.screenTarget(viewW, viewH)}
			p.snapLevel = 0
		} else {
			p.snapStack = nil
			p.snapLevel = 0
		}
		return
	}

	lw := p.localWins[winIdx]

	// 1. Default Window mode: zero UIA probing, zero per-move allocations when staying on the same window!
	if p.snapPolicy == snapPolicyWindow {
		if winIdx == prevWinIdx && len(p.snapStack) == 1 && p.snapStack[0].isWindow {
			return
		}
		p.snapStack = p.buildFullSnapStack(lw, mx, my, viewW, viewH, false)
		p.snapLevel = 0
		p.snapPinned = false
		p.snapWantInner = false
		return
	}

	// 2. Element mode: hold a user-pinned container steady as long as cursor stays inside it!
	verChanged := curVer != p.lastElemVer
	if winIdx == prevWinIdx && p.snapPinned && !verChanged && pointInSnapRect(mx, my, p.snapPinnedRect) {
		return
	}
	if winIdx != prevWinIdx {
		p.snapPinned = false
	} else if p.snapPinned && !pointInSnapRect(mx, my, p.snapPinnedRect) {
		p.snapPinned = false
	}

	p.lastElemVer = curVer

	// Trigger lazy on-demand UIA element discovery only while in Element mode.
	if p.session != nil && lw.handle != 0 && p.capture.Image != nil && viewW > 0 && viewH > 0 {
		monB := p.capture.Monitor.Bounds
		px, py := p.dipToPx(mx, my, viewW, viewH)
		p.session.requestWindowElements(p, lw, image.Pt(monB.Min.X+px, monB.Min.Y+py), false)
	}

	stack := p.buildFullSnapStack(lw, mx, my, viewW, viewH, true)
	p.snapStack = stack

	winLevel := findWindowLevel(stack)
	if p.snapPinned {
		// Async UIA update arrived while cursor stayed inside a pinned container: re-match it.
		if idx := findMatchingSnapRect(stack, p.snapPinnedRect); idx >= 0 {
			p.snapLevel = idx
			return
		}
		p.snapPinned = false
	}

	if p.snapWantInner && winLevel > 0 {
		// User drilled in from Window -> select the immediate child container (winLevel - 1) and pin it.
		idx := winLevel - 1
		p.snapLevel = idx
		p.snapWantInner = false
		t := stack[idx]
		p.snapPinned = true
		p.snapPinnedRect = ui.Rect{X: t.x0, Y: t.y0, W: t.x1 - t.x0, H: t.y1 - t.y0}
		return
	}

	p.snapLevel = 0
}

func findWindowLevel(stack []localSnapTarget) int {
	for i, t := range stack {
		if t.isWindow {
			return i
		}
	}
	return len(stack) - 1
}

func findMatchingSnapRect(stack []localSnapTarget, r ui.Rect) int {
	for i, t := range stack {
		if math.Abs(float64(t.x0-r.X)) <= 4 &&
			math.Abs(float64(t.y0-r.Y)) <= 4 &&
			math.Abs(float64((t.x1-t.x0)-r.W)) <= 4 &&
			math.Abs(float64((t.y1-t.y0)-r.H)) <= 4 {
			return i
		}
	}
	return -1
}

// stepSnapHierarchy handles mouse wheel and Tab/Shift+Tab hierarchy navigation
// strictly within the hovered top-level window (never expanding past the window
// to an outer parent/full-screen):
//   - delta < 0 (Tab / Wheel Down): drill inward (window -> panel -> deeper child;
//     Tab wraps back to window after the deepest child, Wheel Down clamps at deepest)
//   - delta > 0 (Shift+Tab / Wheel Up): expand outward (child -> parent -> window;
//     stops cleanly at the top-level window)
func (p *overlayPane) stepSnapHierarchy(delta int, wrap bool, viewW, viewH float32) bool {
	if p.hasSelection || !p.snapEnabled || !p.mouseInside {
		return false
	}

	winIdx := p.findHoveredWindow(p.mouseX, p.mouseY)
	p.hoveredWinIdx = winIdx
	if winIdx < 0 || winIdx >= len(p.localWins) {
		return false
	}
	lw := p.localWins[winIdx]

	// When already on the full window and stepping outward (Shift+Tab / Wheel Up),
	// never expand past the window.
	if delta > 0 && p.snapPolicy == snapPolicyWindow {
		return true
	}

	// Lazily initialize and query UIA elements on demand when drilling inward.
	if p.session != nil && lw.handle != 0 && p.capture.Image != nil && viewW > 0 && viewH > 0 {
		if !p.session.hasCachedElements(lw.handle) {
			monB := p.capture.Monitor.Bounds
			px, py := p.dipToPx(p.mouseX, p.mouseY, viewW, viewH)
			p.session.requestWindowElements(p, lw, image.Pt(monB.Min.X+px, monB.Min.Y+py), true)
		}
	}

	stack := p.buildFullSnapStack(lw, p.mouseX, p.mouseY, viewW, viewH, true)
	p.snapStack = stack
	if p.session != nil {
		p.lastElemVer = p.session.currentElemVersion()
	}
	n := len(stack)
	if n == 0 {
		return false
	}
	winLevel := findWindowLevel(stack)

	curIdx := p.snapLevel
	if p.snapPolicy == snapPolicyWindow {
		curIdx = winLevel
	} else if curIdx < 0 {
		curIdx = 0
	} else if curIdx >= n {
		curIdx = n - 1
	}

	// If user explicitly drilled inward from Window but async UIA elements haven't
	// arrived yet (winLevel == 0), switch to Element policy so results auto-snap on arrival.
	if delta < 0 && p.snapPolicy == snapPolicyWindow && winLevel == 0 {
		p.snapPolicy = snapPolicyElement
		p.snapWantInner = true
		p.snapPinned = false
		p.snapLevel = 0
		return true
	}

	if n == 1 {
		return true
	}

	next := curIdx + delta
	if delta > 0 {
		// Outward stepping always clamps cleanly at the top-level window.
		if next > winLevel {
			next = winLevel
		}
	} else if next < 0 {
		if wrap {
			next = winLevel
		} else {
			next = 0
		}
	}

	p.snapLevel = next
	p.snapWantInner = false
	chosen := stack[next]
	if chosen.isWindow {
		p.snapPolicy = snapPolicyWindow
		p.snapPinned = false
	} else {
		p.snapPolicy = snapPolicyElement
		p.snapPinned = true
		p.snapPinnedRect = ui.Rect{
			X: chosen.x0,
			Y: chosen.y0,
			W: chosen.x1 - chosen.x0,
			H: chosen.y1 - chosen.y0,
		}
	}
	return true
}

func (p *overlayPane) activeSnapTarget() (localSnapTarget, bool) {
	if !p.snapEnabled || !p.mouseInside {
		return localSnapTarget{}, false
	}
	if len(p.snapStack) > 0 {
		idx := p.snapLevel
		if idx < 0 {
			idx = 0
		} else if idx >= len(p.snapStack) {
			idx = len(p.snapStack) - 1
		}
		return p.snapStack[idx], true
	}
	if p.hoveredWinIdx >= 0 && p.hoveredWinIdx < len(p.localWins) {
		lw := p.localWins[p.hoveredWinIdx]
		return localSnapTarget{
			title:        lw.title,
			x0:           lw.x0,
			y0:           lw.y0,
			x1:           lw.x1,
			y1:           lw.y1,
			isWindow:     true,
			cornerRadius: lw.cornerRadius,
			maximized:    lw.maximized,
		}, true
	}
	return localSnapTarget{}, false
}

// applyWindowCaptureStyleForSelection applies the user's configured Settings
// preference (transparent rounded / rounded+shadow / plain rect) when a
// non-maximized rounded top-level window is snapped and clicked.
func (p *overlayPane) applyWindowCaptureStyleForSelection(target localSnapTarget) {
	if !target.isWindow || target.isScreen || target.maximized || target.cornerRadius <= 0 {
		return
	}
	p.cleanWindowBadge = true
	p.cleanWindowRadius = float32(target.cornerRadius)
	style := WindowCaptureRounded
	if p.session != nil && p.session.app != nil {
		style = p.session.app.WindowCaptureStyle()
	}
	switch style {
	case WindowCaptureRounded:
		p.cleanWindow = true
		p.cleanWindowAuto = true
		p.cleanWindowShadow = false
	case WindowCaptureShadow:
		p.cleanWindow = true
		p.cleanWindowAuto = true
		p.cleanWindowShadow = true
	default:
		p.cleanWindow = false
		p.cleanWindowAuto = true
		p.cleanWindowShadow = false
	}
}

// cycleCleanWindowMode cycles the active selection through:
// plain rectangle -> transparent rounded corners -> rounded corners + soft shadow -> plain rectangle.
func (p *overlayPane) cycleCleanWindowMode() {
	p.commitTextEdit()
	p.exitLiveOCR()
	p.cleanWindowAuto = false
	p.cleanWindowBadge = true
	if !p.cleanWindow {
		p.cleanWindow = true
		p.cleanWindowShadow = false
		if p.cleanWindowRadius <= 0 {
			p.cleanWindowRadius = 8
		}
		return
	}
	if !p.cleanWindowShadow {
		p.cleanWindowShadow = true
		return
	}
	p.cleanWindow = false
	p.cleanWindowShadow = false
}

func (p *overlayPane) effectiveScale(viewW float32) float64 {
	if p.display.ScaleFactor > 0 {
		return p.display.ScaleFactor
	}
	if p.capture.Image != nil && viewW > 0 {
		if s := float64(p.capture.Image.Bounds().Dx()) / float64(viewW); s > 0 {
			return s
		}
	}
	return 1.0
}

func (p *overlayPane) cleanWindowOptions(viewW float32, allowShadow bool) canvas.CleanWindowOptions {
	scale := p.effectiveScale(viewW)
	radDip := float64(p.cleanWindowRadius)
	if radDip <= 0 {
		radDip = 8
	}
	return canvas.CleanWindowOptions{
		CornerRadiusPx: radDip * scale,
		Shadow:         allowShadow && p.cleanWindowShadow,
		Scale:          scale,
	}
}
