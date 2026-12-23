package app

import (
	"image"
	"math"
	"time"
	"weak"

	"github.com/egoist/mygo/ui"

	"koma/internal/canvas"
	"koma/internal/smartsnap"
	"koma/internal/winapi"
)

const (
	snapFastSpeedDipPerSec = 520.0
	snapEnterDwell         = 75 * time.Millisecond
	snapSwitchDwell        = 60 * time.Millisecond
	snapLeaveGrace         = 95 * time.Millisecond
)

// snapSession encapsulates Smart Snap hover state, the image-free LayoutMap cache,
// dwell debounce / hysteresis timers, and critically-damped preview transition springs.
type snapSession struct {
	magneticSnap      bool
	snapImmediate     bool
	snapHoverTarget   smartsnap.Target
	snapHoverPxX      int
	snapHoverPxY      int
	snapHoverAlt      bool
	snapHoverTool     canvas.Tool
	snapHoverCached   bool
	snapHoverOffset   image.Point
	snapLayoutImg     weak.Pointer[image.RGBA]
	snapLayoutRegion  image.Rectangle
	snapLayoutScale   float32
	snapLayoutUIAHash uint64
	snapLayoutMap     *smartsnap.LayoutMap
	snapCandidate     smartsnap.Target
	snapCandidateAt   time.Time
	snapLeaveAt       time.Time
	snapLastMoveAt    time.Time
	snapLastMovePxX   int
	snapLastMovePxY   int
	snapVis           snapPreviewAnim
	pendingClickSnap  smartsnap.Target
	draftStartDipX    float32
	draftStartDipY    float32
	draftMovedDip     bool
	draftSuppressSnap bool
}

type snapDetectInput struct {
	img      *image.RGBA
	region   image.Rectangle
	offset   image.Point
	px, py   float32
	tool     canvas.Tool
	mods     ui.Modifiers
	ocrWords []winapi.OCRWord
	ocrLines []winapi.OCRWord
	uiaRects []image.Rectangle
	suppress bool
}

func toolSupportsSnapHover(t canvas.Tool) bool {
	switch t {
	case canvas.ToolRect, canvas.ToolSpotlight, canvas.ToolHighlighter:
		return true
	default:
		return false
	}
}

func offsetSnapTarget(t smartsnap.Target, off image.Point) smartsnap.Target {
	if !t.Valid || off == (image.Point{}) {
		return t
	}
	t.TightRect = t.TightRect.Add(off)
	t.Rect = t.Rect.Add(off)
	return t
}

func shiftOCRWords(words []winapi.OCRWord, delta image.Point) []winapi.OCRWord {
	if len(words) == 0 || delta == (image.Point{}) {
		return words
	}
	out := make([]winapi.OCRWord, len(words))
	for i, w := range words {
		out[i] = winapi.OCRWord{Text: w.Text, Rect: w.Rect.Add(delta)}
	}
	return out
}

func shiftRects(rects []image.Rectangle, delta image.Point) []image.Rectangle {
	if len(rects) == 0 || delta == (image.Point{}) {
		return rects
	}
	out := make([]image.Rectangle, len(rects))
	for i, r := range rects {
		out[i] = r.Add(delta)
	}
	return out
}

func hashUIARects(rects []image.Rectangle) uint64 {
	h := uint64(len(rects)) * 1469598103934665603
	for _, r := range rects {
		h = (h ^ uint64(r.Min.X)) * 1099511628211
		h = (h ^ uint64(r.Min.Y)) * 1099511628211
		h = (h ^ uint64(r.Max.X)) * 1099511628211
		h = (h ^ uint64(r.Max.Y)) * 1099511628211
	}
	return h
}

// ---------- Critically-damped spring transition for dashed preview ----------

type spring1D struct {
	val, vel float32
}

// stepCriticallyDamped advances s toward target using the exact analytical solution
// of a critically damped spring (ζ = 1, angular frequency omega rad/s): unconditionally
// stable at any frame rate with zero overshoot and C1 velocity continuity on retarget.
func (s *spring1D) stepCriticallyDamped(target, omega, dt float32) {
	if dt <= 0 {
		return
	}
	x0 := s.val - target
	v0 := s.vel
	e := float32(math.Exp(float64(-omega * dt)))
	b := v0 + omega*x0
	s.val = target + (x0+b*dt)*e
	s.vel = (v0 - omega*b*dt) * e
}

func (s *spring1D) snap(target float32) {
	s.val = target
	s.vel = 0
}

type snapPreviewAnim struct {
	active bool
	tool   canvas.Tool
	x, y   spring1D
	w, h   spring1D
	rad    spring1D
	alpha  spring1D
	lastAt time.Time
}

func (a *snapPreviewAnim) reset() {
	*a = snapPreviewAnim{}
}

func abs32(v float32) float32 {
	if v < 0 {
		return -v
	}
	return v
}

func snapTargetVisualBox(target smartsnap.Target, tool canvas.Tool, pxScale float32) (x, y, w, h, rad float32) {
	if tool == canvas.ToolHighlighter {
		tr := target.TightRect
		if tr.Dx() < 2 || tr.Dy() < 2 {
			tr = target.Rect
		}
		padX := 2 * pxScale
		padY := 2 * pxScale
		bandH := max(float32(14)*pxScale, float32(tr.Dy())+2*padY)
		midY := float32(tr.Min.Y+tr.Max.Y) * 0.5
		return float32(tr.Min.X) - padX, midY - bandH*0.5, float32(tr.Dx()) + 2*padX, bandH, min(bandH*0.35, 6*pxScale)
	}
	r := target.Rect
	cr := target.CornerRadius
	if tool == canvas.ToolSpotlight {
		cr = max(6*pxScale, cr)
	}
	return float32(r.Min.X), float32(r.Min.Y), float32(r.Dx()), float32(r.Dy()), cr
}

// stepSnapVisual advances the critically-damped spring transition for the dashed magnetic
// preview box (enter fade + micro-bloom, smooth morph glide across blocks, soft exit fade).
// Returns true while animation frames are still in flight and the view should keep invalidating.
func (s *annotSession) stepSnapVisual(now time.Time, activeTool canvas.Tool, allowHover, reduceMotion bool) bool {
	if s.drawing || s.movingAnn || s.isResizingAnn() || !s.magneticSnap || !toolSupportsSnapHover(activeTool) {
		s.snapVis.reset()
		return false
	}

	hasTarget := allowHover && s.snapHoverTarget.Valid && s.snapHoverTool == activeTool
	if reduceMotion {
		if !hasTarget {
			s.snapVis.reset()
			return false
		}
		tx, ty, tw, th, tRad := snapTargetVisualBox(s.snapHoverTarget, activeTool, s.pxScale())
		s.snapVis.active = true
		s.snapVis.tool = activeTool
		s.snapVis.x.snap(tx)
		s.snapVis.y.snap(ty)
		s.snapVis.w.snap(tw)
		s.snapVis.h.snap(th)
		s.snapVis.rad.snap(tRad)
		s.snapVis.alpha.snap(1)
		s.snapVis.lastAt = now
		return false
	}

	if hasTarget {
		tx, ty, tw, th, tRad := snapTargetVisualBox(s.snapHoverTarget, activeTool, s.pxScale())
		// Fresh appear (or switched tool): start directly at the target rect so it never flies in from (0,0).
		if !s.snapVis.active || s.snapVis.tool != activeTool || s.snapVis.alpha.val < 0.02 {
			s.snapVis.active = true
			s.snapVis.tool = activeTool
			s.snapVis.x.snap(tx)
			s.snapVis.y.snap(ty)
			s.snapVis.w.snap(tw)
			s.snapVis.h.snap(th)
			s.snapVis.rad.snap(tRad)
			s.snapVis.alpha.snap(0.02)
			s.snapVis.lastAt = now
			return true
		}

		dt := float32(now.Sub(s.snapVis.lastAt).Seconds())
		if dt < 0 {
			dt = 0
		} else if dt > 0.05 {
			dt = 0.05
		}
		s.snapVis.lastAt = now

		const (
			geomOmega  float32 = 26.0
			alphaOmega float32 = 24.0
		)
		s.snapVis.x.stepCriticallyDamped(tx, geomOmega, dt)
		s.snapVis.y.stepCriticallyDamped(ty, geomOmega, dt)
		s.snapVis.w.stepCriticallyDamped(tw, geomOmega, dt)
		s.snapVis.h.stepCriticallyDamped(th, geomOmega, dt)
		s.snapVis.rad.stepCriticallyDamped(tRad, geomOmega, dt)
		s.snapVis.alpha.stepCriticallyDamped(1.0, alphaOmega, dt)
		s.snapVis.alpha.val = clamp32(s.snapVis.alpha.val, 0, 1)

		posSettled := abs32(s.snapVis.x.val-tx) < 0.35 && abs32(s.snapVis.x.vel) < 2 &&
			abs32(s.snapVis.y.val-ty) < 0.35 && abs32(s.snapVis.y.vel) < 2 &&
			abs32(s.snapVis.w.val-tw) < 0.35 && abs32(s.snapVis.w.vel) < 2 &&
			abs32(s.snapVis.h.val-th) < 0.35 && abs32(s.snapVis.h.vel) < 2 &&
			abs32(s.snapVis.rad.val-tRad) < 0.25 && abs32(s.snapVis.rad.vel) < 2
		alphaSettled := abs32(s.snapVis.alpha.val-1.0) < 0.012 && abs32(s.snapVis.alpha.vel) < 0.05
		if posSettled && alphaSettled {
			s.snapVis.x.snap(tx)
			s.snapVis.y.snap(ty)
			s.snapVis.w.snap(tw)
			s.snapVis.h.snap(th)
			s.snapVis.rad.snap(tRad)
			s.snapVis.alpha.snap(1.0)
			return false
		}
		return true
	}

	// No active target: fade out gently in place instead of snapping away abruptly.
	if !s.snapVis.active {
		return false
	}
	dt := float32(now.Sub(s.snapVis.lastAt).Seconds())
	if dt < 0 {
		dt = 0
	} else if dt > 0.05 {
		dt = 0.05
	}
	s.snapVis.lastAt = now
	s.snapVis.alpha.stepCriticallyDamped(0, 30.0, dt)
	if s.snapVis.alpha.val <= 0.015 {
		s.snapVis.reset()
		return false
	}
	return true
}

// ---------- Cached LayoutMap hover query & dwell debounce ----------

func (s *annotSession) clearSnapHoverState() {
	s.snapHoverTarget = smartsnap.Target{}
	s.snapHoverCached = false
	s.snapCandidate = smartsnap.Target{}
	s.snapCandidateAt = time.Time{}
	s.snapLeaveAt = time.Time{}
}

func (s *annotSession) invalidateSnapHover() {
	s.clearSnapHoverState()
	s.snapVis.reset()
	s.snapLastMoveAt = time.Time{}
	s.snapLayoutMap = nil
	s.snapLayoutImg = weak.Pointer[image.RGBA]{}
	s.snapLayoutRegion = image.Rectangle{}
	s.snapLayoutScale = 0
	s.snapLayoutUIAHash = 0
}

func (s *annotSession) ensureLayoutMap(in snapDetectInput, region image.Rectangle) *smartsnap.LayoutMap {
	sc := s.pxScale()
	uiaHash := hashUIARects(in.uiaRects)
	if s.snapLayoutMap != nil &&
		s.snapLayoutImg.Value() == in.img &&
		s.snapLayoutRegion == region &&
		s.snapLayoutScale == sc &&
		s.snapLayoutUIAHash == uiaHash {
		return s.snapLayoutMap
	}
	negOff := image.Pt(-in.offset.X, -in.offset.Y)
	lm := smartsnap.BuildLayoutMap(in.img, region, sc, shiftRects(in.uiaRects, negOff))
	s.snapLayoutImg = weak.Make(in.img)
	s.snapLayoutRegion = region
	s.snapLayoutScale = sc
	s.snapLayoutUIAHash = uiaHash
	s.snapLayoutMap = lm
	return lm
}

func (s *annotSession) snapHoverPendingDelay(now time.Time) time.Duration {
	if s.snapImmediate || !s.magneticSnap {
		return 0
	}
	if s.snapCandidate.Valid && (!s.snapHoverTarget.Valid || s.snapCandidate.Rect != s.snapHoverTarget.Rect) && !s.snapCandidateAt.IsZero() {
		dwell := snapEnterDwell
		if s.snapHoverTarget.Valid {
			dwell = snapSwitchDwell
		}
		if rem := dwell - now.Sub(s.snapCandidateAt); rem > 0 {
			return rem
		}
		return time.Millisecond
	}
	if s.snapHoverTarget.Valid && !s.snapLeaveAt.IsZero() {
		if rem := snapLeaveGrace - now.Sub(s.snapLeaveAt); rem > 0 {
			return rem
		}
		return time.Millisecond
	}
	return 0
}

func (s *annotSession) hasSnapPending() bool {
	if s.snapCandidate.Valid && (!s.snapHoverTarget.Valid || s.snapCandidate.Rect != s.snapHoverTarget.Rect) {
		return true
	}
	return s.snapHoverTarget.Valid && !s.snapLeaveAt.IsZero()
}

func (s *annotSession) buildSnapDetectOpts(in snapDetectInput, layoutMap *smartsnap.LayoutMap) smartsnap.DetectOptions {
	negOff := image.Pt(-in.offset.X, -in.offset.Y)
	layoutOnly := in.tool == canvas.ToolRect || in.tool == canvas.ToolSpotlight
	opts := smartsnap.DetectOptions{
		Region:       in.region,
		ExpandParent: in.mods&ui.Alt != 0,
		LayoutOnly:   layoutOnly,
		LayoutMap:    layoutMap,
		UIARects:     shiftRects(in.uiaRects, negOff),
		Scale:        s.pxScale(),
	}
	if !layoutOnly {
		opts.OCRWords = shiftOCRWords(in.ocrWords, negOff)
		opts.OCRLines = shiftOCRWords(in.ocrLines, negOff)
	}
	return opts
}

func (s *annotSession) updateSnapHover(in snapDetectInput) smartsnap.Target {
	return s.updateSnapHoverAt(in, time.Now(), s.snapImmediate)
}

func (s *annotSession) updateSnapHoverAt(in snapDetectInput, now time.Time, immediate bool) smartsnap.Target {
	alt := in.mods&ui.Alt != 0
	if in.suppress || !s.magneticSnap || hasPrimaryMod(in.mods) || !toolSupportsSnapHover(in.tool) || in.img == nil {
		s.clearSnapHoverState()
		return smartsnap.Target{}
	}
	region := in.region
	if region.Empty() {
		region = in.img.Bounds()
	} else {
		region = region.Intersect(in.img.Bounds())
	}
	if region.Empty() {
		s.clearSnapHoverState()
		return smartsnap.Target{}
	}
	lx := int(math.Round(float64(in.px))) - in.offset.X
	ly := int(math.Round(float64(in.py))) - in.offset.Y
	if !image.Pt(lx, ly).In(region) {
		s.clearSnapHoverState()
		return smartsnap.Target{}
	}

	toolOrAltChanged := s.snapHoverCached && (s.snapHoverTool != in.tool || s.snapHoverAlt != alt || s.snapHoverOffset != in.offset)
	if toolOrAltChanged {
		s.snapCandidate = smartsnap.Target{}
		s.snapCandidateAt = time.Time{}
		s.snapLeaveAt = time.Time{}
		// Changing Alt modifier explicitly requests immediate hierarchy step preview.
		if s.snapHoverTool == in.tool && s.snapHoverAlt != alt {
			immediate = true
		}
	}

	// Estimate pointer speed in DIP/s when the cursor moved (ignored in immediate mode).
	fastSweep := false
	movedPx := !s.snapHoverCached || lx != s.snapLastMovePxX || ly != s.snapLastMovePxY
	if movedPx {
		if !immediate && !s.snapLastMoveAt.IsZero() && now.After(s.snapLastMoveAt) {
			dt := now.Sub(s.snapLastMoveAt).Seconds()
			if dt >= 0.002 && dt < 0.25 {
				distDip := math.Hypot(float64(lx-s.snapLastMovePxX), float64(ly-s.snapLastMovePxY)) / float64(s.pxScale())
				if distDip/dt > snapFastSpeedDipPerSec {
					fastSweep = true
				}
			}
		}
		s.snapLastMoveAt = now
		s.snapLastMovePxX = lx
		s.snapLastMovePxY = ly
	}

	if s.snapHoverCached && !toolOrAltChanged && !s.hasSnapPending() &&
		lx-s.snapHoverPxX > -2 && lx-s.snapHoverPxX < 2 &&
		ly-s.snapHoverPxY > -2 && ly-s.snapHoverPxY < 2 {
		return s.snapHoverTarget
	}

	layoutOnly := in.tool == canvas.ToolRect || in.tool == canvas.ToolSpotlight
	var raw smartsnap.Target
	if layoutOnly {
		lm := s.ensureLayoutMap(in, region)
		prevLocal := smartsnap.Target{}
		if s.snapHoverTarget.Valid && s.snapHoverTool == in.tool && s.snapHoverAlt == alt && s.snapHoverOffset == in.offset {
			prevLocal = offsetSnapTarget(s.snapHoverTarget, image.Pt(-in.offset.X, -in.offset.Y))
		}
		raw = lm.QueryWithHysteresis(lx, ly, alt, prevLocal)
		if !raw.Valid {
			// Fallback for hollow 1px-bordered cards matching page background identically.
			opts := s.buildSnapDetectOpts(in, nil)
			opts.Region = region
			raw = smartsnap.DetectHollowLayout(in.img, lx, ly, opts)
		}
	} else {
		opts := s.buildSnapDetectOpts(in, nil)
		opts.Region = region
		raw = smartsnap.Detect(in.img, lx, ly, opts)
		if raw.Valid && in.tool == canvas.ToolHighlighter && !alt && raw.Kind != smartsnap.TargetTextPhrase && raw.Kind != smartsnap.TargetTextLine {
			raw = smartsnap.Target{}
		}
	}
	raw = offsetSnapTarget(raw, in.offset)

	s.snapHoverPxX = lx
	s.snapHoverPxY = ly
	s.snapHoverAlt = alt
	s.snapHoverTool = in.tool
	s.snapHoverOffset = in.offset
	s.snapHoverCached = true

	if immediate {
		s.snapHoverTarget = raw
		s.snapCandidate = raw
		s.snapCandidateAt = now
		s.snapLeaveAt = time.Time{}
		return raw
	}

	// Debounce & dwell state machine:
	// 1. Staying on the currently locked target cancels any pending leave/switch.
	if raw.Valid && s.snapHoverTarget.Valid && raw.Rect == s.snapHoverTarget.Rect {
		s.snapCandidate = raw
		s.snapCandidateAt = now
		s.snapLeaveAt = time.Time{}
		return s.snapHoverTarget
	}

	// 2. Cursor is over a new candidate block: require a brief settled dwell before locking/switching.
	if raw.Valid {
		s.snapLeaveAt = time.Time{}
		dwell := snapEnterDwell
		if s.snapHoverTarget.Valid {
			dwell = snapSwitchDwell
		}
		if !s.snapCandidate.Valid || s.snapCandidate.Rect != raw.Rect || fastSweep {
			s.snapCandidate = raw
			s.snapCandidateAt = now
			return s.snapHoverTarget
		}
		if now.Sub(s.snapCandidateAt) >= dwell {
			s.snapHoverTarget = raw
			return s.snapHoverTarget
		}
		return s.snapHoverTarget
	}

	// 3. Cursor exited into empty space beyond hysteresis margin: hold briefly (leave grace)
	//    so moving across narrow gaps between adjacent blocks never flashes off.
	s.snapCandidate = smartsnap.Target{}
	s.snapCandidateAt = time.Time{}
	if s.snapHoverTarget.Valid {
		if s.snapLeaveAt.IsZero() {
			s.snapLeaveAt = now
			return s.snapHoverTarget
		}
		if now.Sub(s.snapLeaveAt) >= snapLeaveGrace {
			s.snapHoverTarget = smartsnap.Target{}
			s.snapLeaveAt = time.Time{}
		}
	}
	return s.snapHoverTarget
}

// ---------- Click-to-snap & manual-drag handoff ----------

func (s *annotSession) beginDraftWithSnap(tool canvas.Tool, x, y, dipX, dipY float32, mods ui.Modifiers, clearSelection bool, snapIn snapDetectInput) {
	s.draftStartDipX = dipX
	s.draftStartDipY = dipY
	s.draftMovedDip = false
	s.draftSuppressSnap = hasPrimaryMod(mods)
	s.pendingClickSnap = smartsnap.Target{}
	if s.magneticSnap && !s.draftSuppressSnap && toolSupportsSnapHover(tool) && snapIn.img != nil {
		snapIn.tool = tool
		snapIn.mods = mods
		snapIn.px = x
		snapIn.py = y
		// Reuse the currently displayed WYSIWYG preview if valid for this tool; otherwise
		// evaluate immediately so deliberate single-clicks on a block still work cleanly.
		if s.snapHoverTarget.Valid && s.snapHoverTool == tool && s.snapHoverAlt == (mods&ui.Alt != 0) &&
			image.Pt(int(math.Round(float64(x))), int(math.Round(float64(y)))).In(s.snapHoverTarget.Rect) {
			s.pendingClickSnap = s.snapHoverTarget
		} else {
			s.pendingClickSnap = s.updateSnapHoverAt(snapIn, time.Now(), true)
		}
	}
	s.beginDraft(tool, x, y, clearSelection)
}

func (s *annotSession) updateDraftWithSnap(x, y, dipX, dipY float32, shift bool) {
	if !s.drawing {
		return
	}
	if !s.draftMovedDip && float32(math.Hypot(float64(dipX-s.draftStartDipX), float64(dipY-s.draftStartDipY))) >= 4.0 {
		s.draftMovedDip = true
		s.pendingClickSnap = smartsnap.Target{}
	}
	s.updateDraft(x, y, shift)
}

func (s *annotSession) makeSnappedAnnotation(kind canvas.Tool, target smartsnap.Target) (canvas.Annotation, bool) {
	if !target.Valid {
		return canvas.Annotation{}, false
	}
	pxSc := s.pxScale()
	r := target.Rect
	if r.Dx() < 2 || r.Dy() < 2 {
		return canvas.Annotation{}, false
	}
	switch kind {
	case canvas.ToolRect:
		s.nextAnnID++
		return canvas.Annotation{
			ID:           s.nextAnnID,
			Kind:         canvas.ToolRect,
			Start:        canvas.PointF{X: float32(r.Min.X), Y: float32(r.Min.Y)},
			End:          canvas.PointF{X: float32(r.Max.X), Y: float32(r.Max.Y)},
			Color:        s.activeColor(),
			StrokeWidth:  s.strokeWidth * pxSc,
			Filled:       s.shapeFilled,
			Rounded:      target.CornerRadius >= 2*pxSc,
			CornerRadius: target.CornerRadius,
		}, true
	case canvas.ToolSpotlight:
		s.nextAnnID++
		return canvas.Annotation{
			ID:           s.nextAnnID,
			Kind:         canvas.ToolSpotlight,
			Start:        canvas.PointF{X: float32(r.Min.X), Y: float32(r.Min.Y)},
			End:          canvas.PointF{X: float32(r.Max.X), Y: float32(r.Max.Y)},
			CornerRadius: max(6*pxSc, target.CornerRadius),
		}, true
	case canvas.ToolHighlighter:
		tr := target.TightRect
		if tr.Dx() < 2 || tr.Dy() < 2 {
			tr = r
		}
		midY := float32(tr.Min.Y+tr.Max.Y) * 0.5
		p0 := canvas.PointF{X: float32(tr.Min.X) - 2*pxSc, Y: midY}
		p1 := canvas.PointF{X: float32(tr.Max.X) + 2*pxSc, Y: midY}
		bandH := max(float32(14)*pxScaleOrOne(pxSc), float32(tr.Dy())+4*pxSc)
		s.nextAnnID++
		return canvas.Annotation{
			ID:          s.nextAnnID,
			Kind:        canvas.ToolHighlighter,
			Start:       p0,
			End:         p1,
			Points:      []canvas.PointF{p0, p1},
			Color:       s.activeColor(),
			StrokeWidth: bandH / 4.5,
		}, true
	default:
		return canvas.Annotation{}, false
	}
}

func pxScaleOrOne(s float32) float32 {
	if s <= 0 {
		return 1
	}
	return s
}

func (s *annotSession) finishDraftOrClickWithSnap(canceled, altLine bool, mods ui.Modifiers, clipBounds image.Rectangle, words, lines []winapi.OCRWord, selectNew bool) {
	snapTarget := s.pendingClickSnap
	movedDip := s.draftMovedDip
	suppressSnap := s.draftSuppressSnap || hasPrimaryMod(mods)
	s.pendingClickSnap = smartsnap.Target{}
	s.draftMovedDip = false
	s.draftSuppressSnap = false

	if canceled {
		s.drawing = false
		return
	}

	kind := s.draftAnn.Kind
	if !movedDip && s.magneticSnap && !suppressSnap && snapTarget.Valid && toolSupportsSnapHover(kind) {
		if ann, ok := s.makeSnappedAnnotation(kind, snapTarget); ok {
			s.drawing = false
			s.pushUndo()
			s.annotations = append(s.annotations, ann)
			if selectNew {
				s.selectedIdx = len(s.annotations) - 1
			}
			if isRasterTool(kind) {
				s.markDirty()
			}
			return
		}
	}

	s.finishDraftOrClickRedact(canceled, altLine, clipBounds, words, lines, selectNew)
}

// ---------- Subtle dashed magnetic preview rendering ----------

func drawMagneticPreview(pt *ui.Painter, target smartsnap.Target, tool canvas.Tool, ox, oy, scaleX, scaleY float32, activeColor ui.Color, pxScale float32) {
	if !target.Valid {
		return
	}
	x, y, w, h, rad := snapTargetVisualBox(target, tool, pxScale)
	drawMagneticPreviewBox(pt, x, y, w, h, rad, 1.0, tool, ox, oy, scaleX, scaleY, activeColor)
}

func drawMagneticPreviewBox(pt *ui.Painter, x, y, w, h, radPx, alpha float32, tool canvas.Tool, ox, oy, scaleX, scaleY float32, activeColor ui.Color) {
	alpha = clamp32(alpha, 0, 1)
	if alpha <= 0.01 || w < 2 || h < 2 {
		return
	}
	viewScale := (scaleX + scaleY) * 0.5
	r := ui.Rect{
		X: ox + x*scaleX,
		Y: oy + y*scaleY,
		W: w * scaleX,
		H: h * scaleY,
	}
	// Subtle micro-bloom during enter/exit fade (3px inset -> exact edge at alpha=1)
	if inset := (1 - alpha) * 3.0; inset > 0.05 && r.W > inset*2+4 && r.H > inset*2+4 {
		r.X += inset
		r.Y += inset
		r.W -= inset * 2
		r.H -= inset * 2
	}
	rad := min(radPx*viewScale, min(r.W, r.H)*0.5)
	switch tool {
	case canvas.ToolRect:
		pt.Fill(r, activeColor.Alpha(0.03*alpha), rad)
		haloCol := ui.RGBA(0, 0, 0, 0.14*alpha)
		if canvas.RelativeLuminance(activeColor) < 0.18 {
			haloCol = ui.RGBA(255, 255, 255, 0.18*alpha)
		}
		pt.StrokeDashed(ui.Rect{X: r.X - 0.5, Y: r.Y - 0.5, W: r.W + 1, H: r.H + 1}, haloCol, rad+0.5, 1.2)
		pt.StrokeDashed(r, activeColor.Alpha(0.46*alpha), rad, 1.25)
	case canvas.ToolSpotlight:
		pt.Fill(r, ui.RGBA(255, 255, 255, 0.04*alpha), rad)
		pt.StrokeDashed(ui.Rect{X: r.X - 0.5, Y: r.Y - 0.5, W: r.W + 1, H: r.H + 1}, ui.RGBA(0, 0, 0, 0.16*alpha), rad+0.5, 1.2)
		pt.StrokeDashed(r, ui.RGBA(255, 255, 255, 0.48*alpha), rad, 1.25)
	case canvas.ToolHighlighter:
		pt.Fill(r, activeColor.Alpha(0.24*alpha), rad)
	}
}
