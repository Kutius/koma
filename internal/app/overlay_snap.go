package app

import (
	"image"
	"math"
	"time"

	"koma/internal/canvas"
	"koma/internal/winapi"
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
	copied := make([]winapi.SnapRect, len(elems))
	copy(copied, elems)
	s.elemShallow[hwnd] = copied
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

func (s *overlaySession) requestWindowElements(p *overlayPane, lw localWinRect, pt image.Point) {
	if s == nil || s.prober == nil || lw.handle == 0 || lw.winBounds.Empty() || s.isClosed() {
		return
	}
	hwnd := lw.handle
	bounds := lw.winBounds

	needShallow := false
	needPoint := false
	var pointSeq uint64

	s.elemMu.Lock()
	if s.elemShallowGo != nil && !s.elemShallowGo[hwnd] {
		s.elemShallowGo[hwnd] = true
		needShallow = true
	}
	if s.elemPointPt != nil {
		prevPt, hasPrev := s.elemPointPt[hwnd]
		dx := pt.X - prevPt.X
		dy := pt.Y - prevPt.Y
		if !hasPrev || dx*dx+dy*dy >= 100 { // >= 10px moved
			s.elemPointPt[hwnd] = pt
			s.elemPointSeq++
			pointSeq = s.elemPointSeq
			needPoint = true
		}
	}
	s.elemMu.Unlock()

	if needShallow {
		prober := s.prober
		go func() {
			if s.isClosed() || prober == nil {
				return
			}
			elems := prober.CollectShallow(hwnd, bounds)
			if s.isClosed() {
				return
			}
			s.elemMu.Lock()
			if s.elemShallow != nil {
				s.elemShallow[hwnd] = elems
				s.elemVersion++
			}
			s.elemMu.Unlock()
			if p != nil {
				p.invalidateWin()
			}
		}()
	}

	if needPoint {
		prober := s.prober
		time.AfterFunc(28*time.Millisecond, func() {
			if s.isClosed() || prober == nil {
				return
			}
			s.elemMu.Lock()
			stale := s.elemPointSeq != pointSeq
			s.elemMu.Unlock()
			if stale {
				return
			}
			elems := prober.ProbePoint(hwnd, bounds, pt)
			if s.isClosed() {
				return
			}
			s.elemMu.Lock()
			if s.elemPoint != nil && s.elemPointSeq == pointSeq {
				s.elemPoint[hwnd] = elems
				s.elemVersion++
			}
			s.elemMu.Unlock()
			if p != nil {
				p.invalidateWin()
			}
		})
	}
}

// refreshSnapStack resolves the element-to-window containment hierarchy under
// cursor (mx, my) in monitor-local DIPs.
func (p *overlayPane) refreshSnapStack(mx, my, viewW, viewH float32) {
	if !p.snapEnabled || !p.mouseInside {
		p.hoveredWinIdx = -1
		p.snapStack = nil
		p.snapLevel = 0
		p.snapLevelLocked = false
		return
	}

	prevWinIdx := p.hoveredWinIdx
	prevWasWindow := false
	if p.snapLevelLocked && p.snapLevel >= 0 && p.snapLevel < len(p.snapStack) {
		prevWasWindow = p.snapStack[p.snapLevel].isWindow
	}

	winIdx := p.findHoveredWindow(mx, my)
	p.hoveredWinIdx = winIdx
	if winIdx < 0 || winIdx >= len(p.localWins) {
		p.snapStack = nil
		p.snapLevel = 0
		p.snapLevelLocked = false
		return
	}

	lw := p.localWins[winIdx]
	if winIdx != prevWinIdx {
		p.snapLevel = 0
		p.snapLevelLocked = false
	} else if p.snapLevelLocked {
		// Unlock manual wheel/Tab level once pointer moves noticeably to a new spot.
		if math.Hypot(float64(mx-p.snapAnchorX), float64(my-p.snapAnchorY)) > 8 {
			p.snapLevel = 0
			p.snapLevelLocked = false
		}
	}

	if p.session != nil {
		p.lastElemVer = p.session.currentElemVersion()
	}

	if viewW <= 0 || viewH <= 0 || p.capture.Image == nil {
		p.snapStack = []localSnapTarget{{
			title:        lw.title,
			x0:           lw.x0,
			y0:           lw.y0,
			x1:           lw.x1,
			y1:           lw.y1,
			isWindow:     true,
			cornerRadius: lw.cornerRadius,
			maximized:    lw.maximized,
		}}
		p.snapLevel = 0
		return
	}

	monB := p.capture.Monitor.Bounds
	px, py := p.dipToPx(mx, my, viewW, viewH)
	vpt := image.Pt(monB.Min.X+px, monB.Min.Y+py)

	if p.session != nil && lw.handle != 0 {
		p.session.requestWindowElements(p, lw, vpt)
	}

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
	if len(rawStack) == 0 {
		p.snapStack = []localSnapTarget{{
			title:        lw.title,
			x0:           lw.x0,
			y0:           lw.y0,
			x1:           lw.x1,
			y1:           lw.y1,
			isWindow:     true,
			cornerRadius: lw.cornerRadius,
			maximized:    lw.maximized,
		}}
		p.snapLevel = 0
		return
	}

	iw := float32(max(1, p.capture.Image.Bounds().Dx()))
	ih := float32(max(1, p.capture.Image.Bounds().Dy()))
	pxToDipX := viewW / iw
	pxToDipY := viewH / ih

	stack := make([]localSnapTarget, 0, len(rawStack))
	for _, t := range rawStack {
		inter := t.Bounds.Intersect(monB)
		if inter.Dx() < 12 || inter.Dy() < 12 {
			continue
		}
		x0 := float32(inter.Min.X-monB.Min.X) * pxToDipX
		y0 := float32(inter.Min.Y-monB.Min.Y) * pxToDipY
		x1 := float32(inter.Max.X-monB.Min.X) * pxToDipX
		y1 := float32(inter.Max.Y-monB.Min.Y) * pxToDipY
		stack = append(stack, localSnapTarget{
			title:        t.Title,
			x0:           x0,
			y0:           y0,
			x1:           x1,
			y1:           y1,
			isWindow:     t.IsWindow,
			cornerRadius: t.CornerRadius,
			maximized:    t.Maximized,
		})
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
	p.snapStack = stack

	if p.snapLevelLocked {
		if prevWasWindow {
			p.snapLevel = len(stack) - 1
		} else if p.snapLevel >= len(stack) {
			p.snapLevel = len(stack) - 1
		} else if p.snapLevel < 0 {
			p.snapLevel = 0
		}
	} else {
		p.snapLevel = 0
	}
}

// stepSnapLevel moves outward (+1 toward parent/window) or inward (-1 toward
// child element). When wrap is true (Tab / Shift+Tab), stepping wraps around;
// when false (mouse wheel), it clamps cleanly at the ends.
func (p *overlayPane) stepSnapLevel(delta int, wrap bool) bool {
	if p.hasSelection || !p.snapEnabled || len(p.snapStack) <= 1 {
		return false
	}
	n := len(p.snapStack)
	next := p.snapLevel + delta
	if wrap {
		next = ((next % n) + n) % n
	} else {
		if next < 0 {
			next = 0
		} else if next >= n {
			next = n - 1
		}
	}
	p.snapLevel = next
	p.snapLevelLocked = true
	p.snapAnchorX = p.mouseX
	p.snapAnchorY = p.mouseY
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

// toggleCleanWindow handles clicking the Clean Rounded Window button or pressing W.
func (p *overlayPane) toggleCleanWindow(fromButton bool) {
	p.commitTextEdit()
	p.exitLiveOCR()
	if !p.cleanWindow {
		p.cleanWindow = true
		p.cleanWindowAuto = false
		if p.cleanWindowRadius <= 0 {
			p.cleanWindowRadius = 8
		}
		p.activeTool = canvas.ToolSelect
		p.selectedAnnIdx = -1
		p.cleanWindowPanel = true
		return
	}
	if fromButton && !p.cleanWindowPanel {
		// Auto-activated on window snap: first button click reveals the compact sub-pill.
		p.activeTool = canvas.ToolSelect
		p.selectedAnnIdx = -1
		p.cleanWindowPanel = true
		return
	}
	p.cleanWindow = false
	p.cleanWindowAuto = false
	p.cleanWindowShadow = false
	p.cleanWindowPanel = false
}

// toggleCleanWindowShadow turns on Clean Rounded Window mode (if needed) and
// toggles the subtle natural drop shadow.
func (p *overlayPane) toggleCleanWindowShadow() {
	p.commitTextEdit()
	p.exitLiveOCR()
	if !p.cleanWindow {
		p.cleanWindow = true
		p.cleanWindowAuto = false
		if p.cleanWindowRadius <= 0 {
			p.cleanWindowRadius = 8
		}
		p.cleanWindowShadow = true
		return
	}
	p.cleanWindowAuto = false
	p.cleanWindowShadow = !p.cleanWindowShadow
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
