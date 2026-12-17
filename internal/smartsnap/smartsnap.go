// Package smartsnap implements a pure-Go multi-signal visual target detection
// engine for Koma's Smart Magnetic Snap annotation and arrow-anchoring workflows.
package smartsnap

import (
	"image"
	"math"
	"slices"

	"koma/internal/winapi"
)

// TargetKind classifies the semantic level of a snapped visual target.
type TargetKind uint8

const (
	TargetNone       TargetKind = iota
	TargetTextPhrase            // tight word / short phrase ink cluster
	TargetTextLine              // full single line of text
	TargetControl               // button, pill, badge, input field, table cell, compact widget
	TargetContainer             // larger card, panel, dialog section
)

// String returns a human-readable label for TargetKind.
func (k TargetKind) String() string {
	switch k {
	case TargetTextPhrase:
		return "TextPhrase"
	case TargetTextLine:
		return "TextLine"
	case TargetControl:
		return "Control"
	case TargetContainer:
		return "Container"
	default:
		return "None"
	}
}

// DetectOptions configures visual target detection at a cursor position.
type DetectOptions struct {
	// Region restricts detection to an active selection sub-rectangle within Img
	// (if empty, Img.Bounds() is used). Returned Target.Rect is in Img coordinates, clamped to Region.
	Region image.Rectangle

	// ExpandParent (e.g. user holding Alt) steps one hierarchy level up:
	// from TargetTextPhrase -> TargetTextLine -> enclosing TargetControl/TargetContainer,
	// or from compact TargetControl -> enclosing TargetContainer.
	ExpandParent bool

	// LayoutOnly restricts detection to semantic layout/content blocks (cards, panels,
	// sidebars, dialogs, cohesive heading+bullet sections/lists, and substantial
	// paragraphs), filtering out small single-line labels and inline controls.
	LayoutOnly bool

	// LayoutMap is an optional precomputed semantic block index built via BuildLayoutMap.
	// When LayoutOnly is true and LayoutMap is provided, Detect queries it in microseconds
	// instead of rebuilding the block map on every cursor movement.
	LayoutMap *LayoutMap

	// OCRWords and OCRLines are optional cached OCR boxes (in Img coordinates).
	// Detection works without either, and refines bounds with pixels when provided.
	OCRWords []winapi.OCRWord
	OCRLines []winapi.OCRWord

	// UIARects are optional native OS accessibility element rects (in Img coordinates).
	UIARects []image.Rectangle

	// Scale is physical pixels per DIP (defaults to 1.0 when <= 0).
	Scale float32
}

// Target represents a detected visual annotation target in image pixel coordinates.
type Target struct {
	Valid        bool
	Kind         TargetKind
	TightRect    image.Rectangle // exact detected control outer edge or tight ink box (in Img coords)
	Rect         image.Rectangle // ready-to-annotate optical box (clamped to Region)
	CornerRadius float32         // estimated corner radius in image pixels (0 = sharp, ~H/2 = pill)
	Confidence   float32         // [0, 1]
}

const (
	// Perceptual redmean color distance squared thresholds (weights sum to ~9, so ~9 * d^2).
	surfTolSq       = 650  // ~8.5 units/ch: allows subtle AA/noise within flat surface
	gradientStepSq  = 450  // ~7 units/ch per step: follows smooth UI gradients
	borderMinDistSq = 850  // ~9.7 units/ch: catches subtle 1px borders, slate-100, and dark-mode cards
	inkMinDistSq    = 3200 // ~19 units/ch: separates glyph ink from background
)

type rgb struct {
	r, g, b uint8
}

type colorBin struct {
	key        uint16
	count      int
	sumR, sumG int
	sumB       int
}

type boxCandidate struct {
	rect         image.Rectangle
	kind         TargetKind
	cornerRadius float32
	score        float32
	isCompact    bool
	fromUIA      bool
}

// Detect analyzes a bounded local ROI around (px, py) on img to detect the best
// visual target (text phrase/line, UI control, or enclosing container).
func Detect(img *image.RGBA, px, py int, opts DetectOptions) Target {
	scale := normalizeScale(opts.Scale)
	region, ok := validRegion(img, opts.Region)
	if !ok || !image.Pt(px, py).In(region) {
		return Target{}
	}

	if opts.LayoutOnly {
		lm := opts.LayoutMap
		if lm == nil {
			lm = BuildLayoutMap(img, region, scale, opts.UIARects)
		}
		if t := lm.Query(px, py, opts.ExpandParent); t.Valid {
			return t
		}
		return detectHollowLayoutInRegion(img, region, px, py, scale, opts.ExpandParent, opts.UIARects)
	}

	roiHalfW := max(480, int(math.Round(560*float64(scale))))
	roiHalfH := max(260, int(math.Round(400*float64(scale))))
	roi := image.Rect(px-roiHalfW, py-roiHalfH, px+roiHalfW+1, py+roiHalfH+1).Intersect(region)
	if roi.Empty() {
		return Target{}
	}

	// Layer 1: Glyph-immune UI control and container detection.
	surf, surfOK := estimatePatchSurf(img, roi, px, py, max(8, roundPx(11, scale)), max(4, roundPx(5, scale)), scale)
	var controls []boxCandidate
	if surfOK {
		controls = detectControlHierarchy(img, region, roi, px, py, surf, scale, opts.ExpandParent, opts.ExpandParent)
	}

	// Fuse optional UIA rects (trimmed to nearby pixel gradient edges).
	if len(opts.UIARects) > 0 {
		controls = fuseUIARects(img, region, px, py, scale, opts.UIARects, controls)
	}

	// Sort controls smallest-area first (innermost -> outermost).
	sortBoxesByArea(controls)

	var innerCtrl, outerContainer *boxCandidate
	for i := range controls {
		c := &controls[i]
		if innerCtrl == nil {
			innerCtrl = c
			continue
		}
		if outerContainer == nil && c.rect != innerCtrl.rect && boxContainsWithMargin(c.rect, innerCtrl.rect, roundPx(2, scale)) {
			if c.kind == TargetContainer || c.rect.Dx()*c.rect.Dy() > innerCtrl.rect.Dx()*innerCtrl.rect.Dy()*3/2 {
				outerContainer = c
				break
			}
		}
	}

	// Determine text search clipping boundary: clip to innermost enclosing box (shrunk inside border)
	// so text inside a button or cell never bleeds into sibling controls.
	textClip := region
	if innerCtrl != nil {
		inset := min(max(1, roundPx(2, scale)), min(innerCtrl.rect.Dx(), innerCtrl.rect.Dy())/4)
		shrunk := image.Rect(
			innerCtrl.rect.Min.X+inset,
			innerCtrl.rect.Min.Y+inset,
			innerCtrl.rect.Max.X-inset,
			innerCtrl.rect.Max.Y-inset,
		).Intersect(region)
		if !shrunk.Empty() && image.Pt(px, py).In(shrunk) {
			textClip = shrunk
		}
	}

	// Layer 2: Zero-OCR pixel ink phrase & line detection + OCR fusion.
	phraseRect, lineRect, hasText := detectTextTargets(img, textClip, px, py, scale)
	ocrPhrase, ocrLine := fuseOCRTargets(img, textClip, px, py, scale, opts.OCRWords, opts.OCRLines)

	phraseRect, hasPhrase := mergeTextCandidate(phraseRect, ocrPhrase, hasText, !ocrPhrase.Empty())
	lineRect, hasLine := mergeTextCandidate(lineRect, ocrLine, hasText && !lineRect.Empty(), !ocrLine.Empty())
	if !hasPhrase && hasLine {
		phraseRect, hasPhrase = lineRect, true
	}
	if !hasLine && hasPhrase {
		lineRect, hasLine = phraseRect, true
	}

	// Layer 3: Smart arbitration across hierarchy levels and ExpandParent.
	return arbitrateTarget(region, scale, opts.ExpandParent, innerCtrl, outerContainer, phraseRect, lineRect, hasPhrase, hasLine)
}

// AnchorArrowTip checks if an arrow dragged from start to end lands inside or within snapDistPx
// of a compact target (TargetControl / TargetTextPhrase / TargetTextLine) that does NOT contain start.
// If so, it returns the clean outer-boundary point where the ray (start -> target) or nearest edge kisses
// the target's outer perimeter with optical breathing room, plus the matched Target.
func AnchorArrowTip(img *image.RGBA, startX, startY, endX, endY float32, opts DetectOptions) (anchoredX, anchoredY float32, target Target, snapped bool) {
	scale := normalizeScale(opts.Scale)
	region, ok := validRegion(img, opts.Region)
	if !ok {
		return endX, endY, Target{}, false
	}

	snapDistPx := float32(14.0) * scale
	gapPx := float32(3.0) * scale

	probeOpts := opts
	probeOpts.ExpandParent = false

	var best Target
	bestDist := float32(math.MaxFloat32)

	tryCandidate := func(qx, qy int, bias float32) {
		if !image.Pt(qx, qy).In(region) {
			return
		}
		t := Detect(img, qx, qy, probeOpts)
		if !t.Valid || !isCompactArrowTarget(t.Kind) {
			return
		}
		if pointInRectF(startX, startY, t.TightRect) {
			return
		}
		d := distPointToRectF(endX, endY, t.TightRect)
		if d > snapDistPx {
			return
		}
		scoreDist := d + bias
		if !best.Valid || scoreDist < bestDist {
			best = t
			bestDist = scoreDist
		}
	}

	// First check the exact arrow endpoint.
	ex, ey := int(math.Round(float64(endX))), int(math.Round(float64(endY)))
	tryCandidate(ex, ey, 0)

	// If endpoint itself didn't land inside a compact target, probe along forward ray and small halo.
	if !best.Valid || bestDist > 0 {
		dx := endX - startX
		dy := endY - startY
		segLen := float32(math.Hypot(float64(dx), float64(dy)))
		if segLen > 1e-3 {
			ux, uy := dx/segLen, dy/segLen
			for _, step := range []float32{4 * scale, 8 * scale, 13 * scale} {
				tryCandidate(int(math.Round(float64(endX+ux*step))), int(math.Round(float64(endY+uy*step))), -0.5)
			}
		}
		if !best.Valid {
			for _, rad := range []float32{6 * scale, 12 * scale} {
				for _, dir := range [][2]float32{{1, 0}, {-1, 0}, {0, 1}, {0, -1}, {0.7, 0.7}, {-0.7, 0.7}, {0.7, -0.7}, {-0.7, -0.7}} {
					tryCandidate(int(math.Round(float64(endX+dir[0]*rad))), int(math.Round(float64(endY+dir[1]*rad))), 0.25)
				}
			}
		}
	}

	if !best.Valid {
		return endX, endY, Target{}, false
	}

	ax, ay := intersectArrowPerimeter(startX, startY, endX, endY, best.TightRect, best.CornerRadius, gapPx, region)
	return ax, ay, best, true
}

func isCompactArrowTarget(kind TargetKind) bool {
	return kind == TargetControl || kind == TargetTextPhrase || kind == TargetTextLine
}

func intersectArrowPerimeter(startX, startY, endX, endY float32, tight image.Rectangle, radius, gapPx float32, region image.Rectangle) (float32, float32) {
	minX := float32(tight.Min.X) - gapPx
	maxX := float32(tight.Max.X) + gapPx
	minY := float32(tight.Min.Y) - gapPx
	maxY := float32(tight.Max.Y) + gapPx

	rOut := float32(0)
	if radius > 1 {
		maxAllowed := min(maxX-minX, maxY-minY) * 0.5
		rOut = min(radius+gapPx, maxAllowed)
	}

	// Determine aim point inside the target.
	aimX, aimY := endX, endY
	if !pointInRectF(endX, endY, tight) {
		cx := float32(tight.Min.X+tight.Max.X) * 0.5
		cy := float32(tight.Min.Y+tight.Max.Y) * 0.5
		// If the extended ray (start -> end) intersects the target box, preserve the drag angle;
		// otherwise aim cleanly at the target's center.
		if _, _, ok := rayBoxEntry(startX, startY, endX-startX, endY-startY, minX, minY, maxX, maxY); ok {
			aimX, aimY = endX, endY
		} else {
			aimX, aimY = cx, cy
		}
	}

	dx, dy := aimX-startX, aimY-startY
	hitX, hitY, ok := rayBoxEntry(startX, startY, dx, dy, minX, minY, maxX, maxY)
	if !ok {
		cx := float32(tight.Min.X+tight.Max.X) * 0.5
		cy := float32(tight.Min.Y+tight.Max.Y) * 0.5
		hitX, hitY, ok = rayBoxEntry(startX, startY, cx-startX, cy-startY, minX, minY, maxX, maxY)
		if !ok {
			return clampF(endX, float32(region.Min.X), float32(region.Max.X-1)),
				clampF(endY, float32(region.Min.Y), float32(region.Max.Y-1))
		}
		dx, dy = cx-startX, cy-startY
	}

	// Refine intersection against the outer rounded corner arc when applicable.
	if rOut > 1 {
		if rx, ry, refined := refineRoundedCornerRay(startX, startY, dx, dy, hitX, hitY, minX, minY, maxX, maxY, rOut); refined {
			hitX, hitY = rx, ry
		}
	}

	hitX = clampF(hitX, float32(region.Min.X), float32(region.Max.X-1))
	hitY = clampF(hitY, float32(region.Min.Y), float32(region.Max.Y-1))
	return hitX, hitY
}

func rayBoxEntry(sx, sy, dx, dy, minX, minY, maxX, maxY float32) (float32, float32, bool) {
	tMin := float32(0)
	tMax := float32(math.MaxFloat32)

	updateSlab := func(s, d, lo, hi float32) bool {
		if d > -1e-6 && d < 1e-6 {
			return s >= lo && s <= hi
		}
		inv := 1.0 / d
		t1 := (lo - s) * inv
		t2 := (hi - s) * inv
		if t1 > t2 {
			t1, t2 = t2, t1
		}
		if t1 > tMin {
			tMin = t1
		}
		if t2 < tMax {
			tMax = t2
		}
		return tMin <= tMax
	}

	if !updateSlab(sx, dx, minX, maxX) || !updateSlab(sy, dy, minY, maxY) {
		return 0, 0, false
	}
	if tMax < 0 {
		return 0, 0, false
	}
	return sx + tMin*dx, sy + tMin*dy, true
}

func refineRoundedCornerRay(sx, sy, dx, dy, hx, hy, minX, minY, maxX, maxY, r float32) (float32, float32, bool) {
	var cx, cy float32
	var inCorner bool
	switch {
	case hx < minX+r && hy < minY+r:
		cx, cy, inCorner = minX+r, minY+r, true
	case hx > maxX-r && hy < minY+r:
		cx, cy, inCorner = maxX-r, minY+r, true
	case hx < minX+r && hy > maxY-r:
		cx, cy, inCorner = minX+r, maxY-r, true
	case hx > maxX-r && hy > maxY-r:
		cx, cy, inCorner = maxX-r, maxY-r, true
	}
	if !inCorner {
		return hx, hy, false
	}

	// Solve |(s + t*d) - c|^2 = r^2 for smallest non-negative t.
	fx, fy := sx-cx, sy-cy
	a := dx*dx + dy*dy
	if a < 1e-6 {
		return hx, hy, false
	}
	b := 2 * (fx*dx + fy*dy)
	c := fx*fx + fy*fy - r*r
	disc := b*b - 4*a*c
	if disc < 0 {
		return hx, hy, false
	}
	sq := float32(math.Sqrt(float64(disc)))
	t := (-b - sq) / (2 * a)
	if t < 0 {
		t = (-b + sq) / (2 * a)
	}
	if t < 0 {
		return hx, hy, false
	}
	return sx + t*dx, sy + t*dy, true
}

func normalizeScale(s float32) float32 {
	if s <= 0 || math.IsNaN(float64(s)) || math.IsInf(float64(s), 0) {
		return 1.0
	}
	return clampF(s, 0.5, 4.0)
}

func validRegion(img *image.RGBA, region image.Rectangle) (image.Rectangle, bool) {
	if img == nil {
		return image.Rectangle{}, false
	}
	b := img.Bounds()
	if b.Empty() || img.Stride < b.Dx()*4 || len(img.Pix) < (b.Dy()-1)*img.Stride+b.Dx()*4 {
		return image.Rectangle{}, false
	}
	if region.Empty() {
		return b, true
	}
	inter := region.Canon().Intersect(b)
	return inter, !inter.Empty()
}

func pxAt(img *image.RGBA, x, y int) rgb {
	b := img.Bounds()
	off := (y-b.Min.Y)*img.Stride + (x-b.Min.X)*4
	return rgb{img.Pix[off], img.Pix[off+1], img.Pix[off+2]}
}

func colorDistSq(c1, c2 rgb) int {
	rmean := (int(c1.r) + int(c2.r)) >> 1
	dr := int(c1.r) - int(c2.r)
	dg := int(c1.g) - int(c2.g)
	db := int(c1.b) - int(c2.b)
	return (((512 + rmean) * dr * dr) >> 8) + 4*dg*dg + (((767 - rmean) * db * db) >> 8)
}

func isExteriorAABlend(inside, mid, outside rgb) bool {
	dr := int(outside.r) - int(inside.r)
	dg := int(outside.g) - int(inside.g)
	db := int(outside.b) - int(inside.b)
	lenSq := dr*dr + dg*dg + db*db
	if lenSq == 0 {
		return false
	}
	mr := int(mid.r) - int(inside.r)
	mg := int(mid.g) - int(inside.g)
	mb := int(mid.b) - int(inside.b)
	dot := mr*dr + mg*dg + mb*db
	t := float64(dot) / float64(lenSq)
	if t < 0.58 || t > 1.05 {
		return false
	}
	pr := rgb{
		uint8(clampInt(int(math.Round(float64(inside.r)+t*float64(dr))), 0, 255)),
		uint8(clampInt(int(math.Round(float64(inside.g)+t*float64(dg))), 0, 255)),
		uint8(clampInt(int(math.Round(float64(inside.b)+t*float64(db))), 0, 255)),
	}
	return colorDistSq(mid, pr) <= 450
}

func quantKey4(c rgb) uint16 {
	return uint16(c.r>>4)<<8 | uint16(c.g>>4)<<4 | uint16(c.b>>4)
}

// estimatePatchSurf finds the dominant surface color in [px-rx..px+rx] x [py-ry..py+ry],
// remaining immune to thin high-contrast text glyphs or icon strokes under the cursor.
func estimatePatchSurf(img *image.RGBA, bounds image.Rectangle, px, py, rx, ry int, scale float32) (rgb, bool) {
	x0 := max(bounds.Min.X, px-rx)
	x1 := min(bounds.Max.X-1, px+rx)
	y0 := max(bounds.Min.Y, py-ry)
	y1 := min(bounds.Max.Y-1, py+ry)
	if x0 > x1 || y0 > y1 {
		return rgb{}, false
	}

	step := 1
	if (x1-x0+1)*(y1-y0+1) > 400 {
		step = max(2, int(scale))
	}

	var bins [24]colorBin
	used := 0
	total := 0

	for y := y0; y <= y1; y += step {
		for x := x0; x <= x1; x += step {
			c := pxAt(img, x, y)
			k := quantKey4(c)
			total++
			idx := -1
			for i := 0; i < used; i++ {
				if bins[i].key == k {
					idx = i
					break
				}
			}
			if idx >= 0 {
				bins[idx].count++
				bins[idx].sumR += int(c.r)
				bins[idx].sumG += int(c.g)
				bins[idx].sumB += int(c.b)
			} else if used < len(bins) {
				bins[used] = colorBin{key: k, count: 1, sumR: int(c.r), sumG: int(c.g), sumB: int(c.b)}
				used++
			}
		}
	}

	if used == 0 || total == 0 {
		return rgb{}, false
	}

	bestIdx := 0
	for i := 1; i < used; i++ {
		if bins[i].count > bins[bestIdx].count {
			bestIdx = i
		}
	}

	seed := rgb{
		uint8(bins[bestIdx].sumR / bins[bestIdx].count),
		uint8(bins[bestIdx].sumG / bins[bestIdx].count),
		uint8(bins[bestIdx].sumB / bins[bestIdx].count),
	}

	// Refine by averaging samples close to the dominant bin center (merges bin boundary splits).
	var sumR, sumG, sumB, n int
	for i := 0; i < used; i++ {
		bc := rgb{
			uint8(bins[i].sumR / bins[i].count),
			uint8(bins[i].sumG / bins[i].count),
			uint8(bins[i].sumB / bins[i].count),
		}
		if colorDistSq(bc, seed) <= surfTolSq {
			sumR += bins[i].sumR
			sumG += bins[i].sumG
			sumB += bins[i].sumB
			n += bins[i].count
		}
	}
	if n == 0 {
		return seed, true
	}
	return rgb{uint8(sumR / n), uint8(sumG / n), uint8(sumB / n)}, true
}

// detectControlHierarchy discovers enclosing controls and parent containers around (px, py).
func detectControlHierarchy(img *image.RGBA, region, roi image.Rectangle, px, py int, surf rgb, scale float32, findParent, climbFromContainer bool) []boxCandidate {
	boxes := detectBoxesForSurface(img, region, roi, px, py, px, py, surf, scale, nil)

	if !findParent {
		return boxes
	}

	// If we found an innermost box, also probe from just outside its perimeter to discover
	// an enclosing parent card/panel (e.g. a blue button inside a white dialog card).
	var inner *boxCandidate
	for i := range boxes {
		if inner == nil || boxes[i].rect.Dx()*boxes[i].rect.Dy() < inner.rect.Dx()*inner.rect.Dy() {
			inner = &boxes[i]
		}
	}
	if inner == nil || (inner.kind == TargetContainer && !climbFromContainer) {
		return boxes
	}

	parentSurf, ok := sampleExteriorSurf(img, roi, inner.rect, scale)
	if !ok {
		return boxes
	}
	// If exterior matches inner surf (e.g. outlined button on white card), detectBoxesForSurface
	// already collected the outer card's walls, unless it missed due to a tight probe span.
	outerBoxes := detectBoxesAroundChild(img, region, roi, px, py, inner.rect, parentSurf, scale)
	for _, ob := range outerBoxes {
		if !hasNearDuplicateBox(boxes, ob.rect, roundPx(3, scale)) {
			boxes = append(boxes, ob)
		}
	}
	return boxes
}

func sampleExteriorSurf(img *image.RGBA, roi, inner image.Rectangle, scale float32) (rgb, bool) {
	pad := max(3, roundPx(5, scale))
	midX := (inner.Min.X + inner.Max.X) / 2
	midY := (inner.Min.Y + inner.Max.Y) / 2

	var samples [12]rgb
	n := 0
	addPt := func(x, y int) {
		if x >= roi.Min.X && x < roi.Max.X && y >= roi.Min.Y && y < roi.Max.Y && n < len(samples) {
			samples[n] = pxAt(img, x, y)
			n++
		}
	}

	// Sample outside each of the 4 edges.
	for _, off := range []int{-pad, 0, pad} {
		addPt(clampInt(midX+off*2, roi.Min.X, roi.Max.X-1), inner.Min.Y-pad)
		addPt(clampInt(midX+off*2, roi.Min.X, roi.Max.X-1), inner.Max.Y+pad-1)
		addPt(inner.Min.X-pad, clampInt(midY+off, roi.Min.Y, roi.Max.Y-1))
		addPt(inner.Max.X+pad-1, clampInt(midY+off, roi.Min.Y, roi.Max.Y-1))
	}
	if n == 0 {
		return rgb{}, false
	}

	bestIdx, bestVotes := 0, 0
	for i := 0; i < n; i++ {
		votes := 0
		for j := 0; j < n; j++ {
			if colorDistSq(samples[i], samples[j]) <= surfTolSq {
				votes++
			}
		}
		if votes > bestVotes {
			bestVotes = votes
			bestIdx = i
		}
	}
	if bestVotes < max(2, n/3) {
		return rgb{}, false
	}

	var sumR, sumG, sumB, cnt int
	for i := 0; i < n; i++ {
		if colorDistSq(samples[i], samples[bestIdx]) <= surfTolSq {
			sumR += int(samples[i].r)
			sumG += int(samples[i].g)
			sumB += int(samples[i].b)
			cnt++
		}
	}
	if cnt == 0 {
		return rgb{}, false
	}
	return rgb{uint8(sumR / cnt), uint8(sumG / cnt), uint8(sumB / cnt)}, true
}

func detectBoxesAroundChild(img *image.RGBA, region, roi image.Rectangle, px, py int, child image.Rectangle, parentSurf rgb, scale float32) []boxCandidate {
	// Anchor horizontal scan along rows outside the child when possible, and vertical scan
	// along columns outside the child when possible, keeping candidate coords relative to (px, py).
	margin := max(4, roundPx(6, scale))

	var colProbeBuf [11]int
	colProbes := buildChildAvoidantOffsets(
		child.Min.X, child.Max.X, px, roi.Min.X, roi.Max.X, margin, scale, colProbeBuf[:],
	)
	var rowProbeBuf [11]int
	rowProbes := buildChildAvoidantOffsets(
		child.Min.Y, child.Max.Y, py, roi.Min.Y, roi.Max.Y, margin, scale, rowProbeBuf[:],
	)

	var candT, candB, candL, candR [16]int
	nT := scanDirection(img, roi, py, -1, false, colProbes, parentSurf, scale, candT[:])
	nB := scanDirection(img, roi, py, +1, false, colProbes, parentSurf, scale, candB[:])
	nL := scanDirection(img, roi, px, -1, true, rowProbes, parentSurf, scale, candL[:])
	nR := scanDirection(img, roi, px, +1, true, rowProbes, parentSurf, scale, candR[:])

	return assembleAndVerifyBoxes(
		img, region, px, py, scale,
		candL[:nL], candR[:nR], candT[:nT], candB[:nB],
		&child,
	)
}

func buildChildAvoidantOffsets(cMin, cMax, center, rMin, rMax, margin int, scale float32, dst []int) []int {
	n := 0
	// Prefer offsets just outside the child box on both sides so child glyphs/fill don't pollute scan.
	step := max(2, roundPx(4, scale))
	for i := 0; i < 4 && n < len(dst); i++ {
		lo := cMin - margin - i*step
		if lo >= rMin && lo < rMax {
			dst[n] = lo
			n++
		}
		hi := cMax + margin - 1 + i*step
		if hi >= rMin && hi < rMax {
			dst[n] = hi
			n++
		}
	}
	if n >= 3 {
		return dst[:n]
	}
	// Fallback around center if child reaches ROI boundary.
	for _, off := range []int{-12, -6, 0, 6, 12} {
		v := center + roundPx(float32(off), scale)
		if v >= rMin && v < rMax && n < len(dst) {
			dst[n] = v
			n++
		}
	}
	return dst[:n]
}

func detectBoxesForSurface(img *image.RGBA, region, roi image.Rectangle, px, py, scanX, scanY int, surf rgb, scale float32, mustContain *image.Rectangle) []boxCandidate {
	// 1. Build active X probe columns around px for vertical (T/B) scanning.
	var colBuf [9]int
	nCols := buildActiveOffsets(img, roi, scanX, scanY, false, surf, scale, colBuf[:])
	if nCols == 0 {
		return nil
	}

	var candT, candB [16]int
	nT := scanDirection(img, roi, scanY, -1, false, colBuf[:nCols], surf, scale, candT[:])
	nB := scanDirection(img, roi, scanY, +1, false, colBuf[:nCols], surf, scale, candB[:])
	imgB := img.Bounds()
	if region != imgB {
		if nT == 0 && region.Min.Y > imgB.Min.Y {
			candT[0] = region.Min.Y
			nT = 1
		}
		if nB == 0 && region.Max.Y < imgB.Max.Y {
			candB[0] = region.Max.Y
			nB = 1
		}
	}
	if nT == 0 || nB == 0 {
		return nil
	}

	// 2. Build horizontal probe rows prioritizing padded multi-row spans derived from candidate (T, B)
	//    pairs so text sitting directly on py never crowds out outer L/R walls.
	var candL, candR [16]int
	nL, nR := 0, 0

	var probeT [3]int
	nPT := min(2, nT)
	for i := 0; i < nPT; i++ {
		probeT[i] = candT[i]
	}
	if nT > 2 {
		probeT[nPT] = candT[nT-1]
		nPT++
	}
	var probeB [3]int
	nPB := min(2, nB)
	for i := 0; i < nPB; i++ {
		probeB[i] = candB[i]
	}
	if nB > 2 {
		probeB[nPB] = candB[nB-1]
		nPB++
	}

	for it := 0; it < nPT; it++ {
		for ib := 0; ib < nPB; ib++ {
			t, b := probeT[it], probeB[ib]
			if b-t < max(10, roundPx(10, scale)) {
				continue
			}
			var spanRows [9]int
			nSpan := buildSpanProbeRows(img, roi, scanX, t, b, py, surf, scale, spanRows[:])
			if nSpan > 0 {
				var extraL, extraR [16]int
				neL := scanDirection(img, roi, scanX, -1, true, spanRows[:nSpan], surf, scale, extraL[:])
				neR := scanDirection(img, roi, scanX, +1, true, spanRows[:nSpan], surf, scale, extraR[:])
				nL = mergeSortedUnique(candL[:], nL, extraL[:neL], 2)
				nR = mergeSortedUnique(candR[:], nR, extraR[:neR], 2)
			}
		}
	}

	if nL == 0 || nR == 0 {
		var rowBuf [11]int
		nRowsTight := buildActiveOffsets(img, roi, scanX, scanY, true, surf, scale, rowBuf[:])
		if nRowsTight > 0 {
			var extraL, extraR [16]int
			neL := scanDirection(img, roi, scanX, -1, true, rowBuf[:nRowsTight], surf, scale, extraL[:])
			neR := scanDirection(img, roi, scanX, +1, true, rowBuf[:nRowsTight], surf, scale, extraR[:])
			nL = mergeSortedUnique(candL[:], nL, extraL[:neL], 2)
			nR = mergeSortedUnique(candR[:], nR, extraR[:neR], 2)
		}
	}

	// If Region explicitly crops a control that extends flush past a Region edge, allow that Region edge
	// as a fallback candidate (later verified against the remaining real pixel edges).
	if region != imgB {
		if nL == 0 && region.Min.X > imgB.Min.X {
			candL[0] = region.Min.X
			nL = 1
		}
		if nR == 0 && region.Max.X < imgB.Max.X {
			candR[0] = region.Max.X
			nR = 1
		}
		if nT == 0 && region.Min.Y > imgB.Min.Y {
			candT[0] = region.Min.Y
			nT = 1
		}
		if nB == 0 && region.Max.Y < imgB.Max.Y {
			candB[0] = region.Max.Y
			nB = 1
		}
	}

	if nL == 0 || nR == 0 {
		return nil
	}

	return assembleAndVerifyBoxes(img, region, px, py, scale, candL[:nL], candR[:nR], candT[:nT], candB[:nB], mustContain)
}

func buildActiveOffsets(img *image.RGBA, roi image.Rectangle, px, py int, horizontalScan bool, surf rgb, scale float32, dst []int) int {
	offs := [9]int{-16, -12, -8, -4, 0, 4, 8, 12, 16}
	if horizontalScan {
		// Keep vertical probe offsets compact around py so short pills/badges stay inside bounds.
		offs = [9]int{-8, -5, -3, -1, 0, 1, 3, 5, 8}
	}
	n := 0
	for _, raw := range offs {
		d := roundPx(float32(raw), scale)
		if horizontalScan {
			y := py + d
			if y < roi.Min.Y || y >= roi.Max.Y {
				continue
			}
			// Accept row y if any column near px matches surf (immune to single glyph under px).
			matched := false
			for _, dx := range []int{-8, -4, 0, 4, 8} {
				x := clampInt(px+roundPx(float32(dx), scale), roi.Min.X, roi.Max.X-1)
				if colorDistSq(pxAt(img, x, y), surf) <= surfTolSq*2 {
					matched = true
					break
				}
			}
			if matched {
				dst[n] = y
				n++
			}
		} else {
			x := px + d
			if x < roi.Min.X || x >= roi.Max.X {
				continue
			}
			matched := false
			for _, dy := range []int{-6, -3, 0, 3, 6} {
				y := clampInt(py+roundPx(float32(dy), scale), roi.Min.Y, roi.Max.Y-1)
				if colorDistSq(pxAt(img, x, y), surf) <= surfTolSq*2 {
					matched = true
					break
				}
			}
			if matched {
				dst[n] = x
				n++
			}
		}
	}
	if n == 0 {
		if horizontalScan {
			dst[0] = clampInt(py, roi.Min.Y, roi.Max.Y-1)
		} else {
			dst[0] = clampInt(px, roi.Min.X, roi.Max.X-1)
		}
		return 1
	}
	return n
}

func buildSpanProbeRows(img *image.RGBA, roi image.Rectangle, px, top, bot, py int, surf rgb, scale float32, dst []int) int {
	h := bot - top
	midY := (top + bot) / 2
	padLo := top + max(2, min(roundPx(6, scale), h/5))
	padHi := bot - 1 - max(2, min(roundPx(6, scale), h/5))
	if padLo > padHi {
		padLo, padHi = midY, midY
	}

	var candidates [9]int
	if h > roundPx(120, scale) {
		// On tall cards/panels, include clean top & bottom padding bands alongside the local
		// cursor band so internal charts, tables, or images never hide the true L/R card walls.
		lo := max(padLo, py-roundPx(48, scale))
		hi := min(padHi, py+roundPx(48, scale))
		if lo > hi {
			lo, hi = midY, midY
		}
		candidates = [9]int{
			padLo,
			min(padHi, padLo+roundPx(10, scale)),
			lo,
			(lo + midY) / 2,
			midY,
			(midY + hi) / 2,
			hi,
			max(padLo, padHi-roundPx(10, scale)),
			padHi,
		}
	} else {
		candidates = [9]int{
			padLo,
			padLo + (padHi-padLo)/8,
			padLo + (padHi-padLo)*2/8,
			padLo + (padHi-padLo)*3/8,
			midY,
			padLo + (padHi-padLo)*5/8,
			padLo + (padHi-padLo)*6/8,
			padLo + (padHi-padLo)*7/8,
			padHi,
		}
	}
	n := 0
	for _, y := range candidates {
		if y < roi.Min.Y || y >= roi.Max.Y {
			continue
		}
		dup := false
		for i := 0; i < n; i++ {
			if dst[i] == y {
				dup = true
				break
			}
		}
		if dup {
			continue
		}
		// Keep row if at least one sample near px matches surf (or gradient near surf).
		ok := false
		for _, dx := range []int{-12, -5, 0, 5, 12} {
			x := clampInt(px+roundPx(float32(dx), scale), roi.Min.X, roi.Max.X-1)
			if colorDistSq(pxAt(img, x, y), surf) <= surfTolSq*8 {
				ok = true
				break
			}
		}
		if ok {
			dst[n] = y
			n++
		}
	}
	return n
}

// scanDirection walks outward from startCoord in direction dir (-1 or +1) along X (horizontalScan=true)
// or Y (horizontalScan=false), collecting coherent boundary coordinates in out.
// Coordinates returned follow image.Rectangle boundary convention:
//   - dir == -1: inclusive Min edge (x or y)
//   - dir == +1: exclusive Max edge (x+1 or y+1)
func scanDirection(img *image.RGBA, roi image.Rectangle, startCoord, dir int, horizontalScan bool, probeOffs []int, initSurf rgb, scale float32, out []int) int {
	if len(probeOffs) == 0 {
		return 0
	}
	var limit int
	if horizontalScan {
		if dir < 0 {
			limit = roi.Min.X
		} else {
			limit = roi.Max.X - 1
		}
	} else {
		if dir < 0 {
			limit = roi.Min.Y
		} else {
			limit = roi.Max.Y - 1
		}
	}

	maxBorderThick := max(3, roundPx(4, scale))
	minPersist := max(3, roundPx(3, scale))
	nOut := 0

	var sampleCols [11]rgb
	var probeSurf [11]rgb
	m := min(len(probeOffs), len(sampleCols))

	// Initialize per-probe surface colors around startCoord so smooth gradients across probe offsets
	// (e.g. a vertical fill gradient across probe rows) never trip the interior scan.
	axisLo, axisHi := roi.Min.Y, roi.Max.Y-1
	if horizontalScan {
		axisLo, axisHi = roi.Min.X, roi.Max.X-1
	}
	for i := 0; i < m; i++ {
		bestC := initSurf
		bestDist := math.MaxInt
		for _, off := range []int{-10, -5, 0, 5, 10} {
			p := clampInt(startCoord+roundPx(float32(off), scale), axisLo, axisHi)
			var c rgb
			if horizontalScan {
				c = pxAt(img, p, probeOffs[i])
			} else {
				c = pxAt(img, probeOffs[i], p)
			}
			d := colorDistSq(c, initSurf)
			if d < bestDist {
				bestDist = d
				bestC = c
			}
		}
		if bestDist <= surfTolSq*8 {
			probeSurf[i] = bestC
		} else {
			probeSurf[i] = initSurf
		}
	}

	sampleSlice := func(pos int) (sameFrac float32, coherent bool, meanDiff rgb, hasSame bool) {
		sameCnt := 0
		for i := 0; i < m; i++ {
			var c rgb
			if horizontalScan {
				c = pxAt(img, pos, probeOffs[i])
			} else {
				c = pxAt(img, probeOffs[i], pos)
			}
			sampleCols[i] = c
			if colorDistSq(c, probeSurf[i]) <= surfTolSq {
				sameCnt++
				hasSame = true
				if colorDistSq(c, probeSurf[i]) <= gradientStepSq {
					probeSurf[i] = c
				}
			}
		}
		sameFrac = float32(sameCnt) / float32(m)
		if sameFrac > 0.35 {
			return sameFrac, false, rgb{}, hasSame
		}

		// Check mutual coherence among non-surf probe pixels (rejects scattered glyph ink!).
		var nonSurf [11]rgb
		ns := 0
		for i := 0; i < m; i++ {
			if colorDistSq(sampleCols[i], probeSurf[i]) > surfTolSq {
				nonSurf[ns] = sampleCols[i]
				ns++
			}
		}
		if ns == 0 {
			return sameFrac, false, rgb{}, hasSame
		}
		bestVotes, bestIdx := 0, 0
		for i := 0; i < ns; i++ {
			v := 0
			for j := 0; j < ns; j++ {
				if colorDistSq(nonSurf[i], nonSurf[j]) <= surfTolSq {
					v++
				}
			}
			if v > bestVotes {
				bestVotes = v
				bestIdx = i
			}
		}
		if float32(bestVotes)/float32(m) < 0.65 {
			return sameFrac, false, rgb{}, hasSame
		}
		var dR, dG, dB, dn int
		for i := 0; i < ns; i++ {
			if colorDistSq(nonSurf[i], nonSurf[bestIdx]) <= surfTolSq {
				dR += int(nonSurf[i].r)
				dG += int(nonSurf[i].g)
				dB += int(nonSurf[i].b)
				dn++
			}
		}
		meanDiff = rgb{uint8(dR / dn), uint8(dG / dn), uint8(dB / dn)}
		return sameFrac, true, meanDiff, hasSame
	}

	isStronglyCoherentSlice := func(pos int, minRatio float32) bool {
		var cols [11]rgb
		ns := 0
		for i := 0; i < m; i++ {
			var c rgb
			if horizontalScan {
				c = pxAt(img, pos, probeOffs[i])
			} else {
				c = pxAt(img, probeOffs[i], pos)
			}
			if colorDistSq(c, probeSurf[i]) > surfTolSq {
				cols[ns] = c
				ns++
			}
		}
		if ns == 0 {
			return false
		}
		best := 0
		for i := 0; i < ns; i++ {
			v := 0
			for j := 0; j < ns; j++ {
				if colorDistSq(cols[i], cols[j]) <= surfTolSq {
					v++
				}
			}
			if v > best {
				best = v
			}
		}
		return float32(best)/float32(m) >= minRatio
	}

	avgProbeSurf := func() rgb {
		var sR, sG, sB int
		for i := 0; i < m; i++ {
			sR += int(probeSurf[i].r)
			sG += int(probeSurf[i].g)
			sB += int(probeSurf[i].b)
		}
		return rgb{uint8(sR / m), uint8(sG / m), uint8(sB / m)}
	}

	addCand := func(edgePos int) {
		val := edgePos
		if dir > 0 {
			val = edgePos + 1
		}
		if nOut > 0 && absInt(out[nOut-1]-val) <= 1 {
			return
		}
		if nOut < len(out) {
			out[nOut] = val
			nOut++
		}
	}

	inSurface := true
	nonSurfRun := 0
	maxCurvedGap := max(4, roundPx(5, scale))
	lastSamePos := startCoord
	pos := startCoord

	for {
		if (dir < 0 && pos < limit) || (dir > 0 && pos > limit) {
			break
		}
		sameFrac, coherent, meanDiff, _ := sampleSlice(pos)

		if sameFrac >= 0.50 {
			inSurface = true
			nonSurfRun = 0
			lastSamePos = pos
			pos += dir
			continue
		}

		curSurf := avgProbeSurf()
		// Potentially leaving curSurf into either a 1-3px border stroke or an exterior fill.
		if inSurface && coherent && colorDistSq(meanDiff, curSurf) >= borderMinDistSq {
			// Look ahead up to maxBorderThick+minPersist steps to distinguish:
			// (a) 1..3px border line returning to curSurf (outlined control),
			// (b) 1..3px border line followed by a different exterior fill,
			// (c) direct fill transition (sustained exterior color).
			borderEnd := pos
			foundReturnToSurf := false
			lastCol := meanDiff

			for step := 1; step <= maxBorderThick+minPersist; step++ {
				np := pos + dir*step
				if (dir < 0 && np < limit) || (dir > 0 && np > limit) {
					break
				}
				nFrac, nCoh, nDiff, _ := sampleSlice(np)
				if nFrac >= 0.55 {
					if step <= maxBorderThick {
						foundReturnToSurf = true
					}
					break
				}
				if nCoh {
					if step <= maxBorderThick && colorDistSq(nDiff, meanDiff) <= surfTolSq && colorDistSq(nDiff, lastCol) <= surfTolSq {
						borderEnd = np
					}
					lastCol = nDiff
				}
			}

			if foundReturnToSurf {
				if isStronglyCoherentSlice(pos, 0.80) {
					addCand(borderEnd)
				}
				inSurface = false
				nonSurfRun = 0
				pos = borderEnd + dir
				continue
			}

			outerEdge := lastSamePos
			for bStep := 0; bStep < maxBorderThick; bStep++ {
				bp := pos + dir*bStep
				if (dir < 0 && bp < limit) || (dir > 0 && bp > limit) {
					break
				}
				bFrac, bCoh, bDiff, _ := sampleSlice(bp)
				if bFrac >= 0.50 || !bCoh {
					break
				}
				peekP := bp + dir*2
				if (dir < 0 && peekP >= limit) || (dir > 0 && peekP <= limit) {
					pFrac, pCoh, pDiff, _ := sampleSlice(peekP)
					if pFrac < 0.35 && pCoh && colorDistSq(bDiff, pDiff) >= borderMinDistSq && !isExteriorAABlend(curSurf, bDiff, pDiff) {
						outerEdge = bp
						break
					}
				}
			}
			extConfirmed := 0
			for eStep := 0; eStep < minPersist; eStep++ {
				ep := outerEdge + dir*(eStep+1)
				if (dir < 0 && ep < limit) || (dir > 0 && ep > limit) {
					extConfirmed++
					continue
				}
				eFrac, eCoh, _, _ := sampleSlice(ep)
				if eFrac < 0.40 && (eCoh || eStep > 0) {
					extConfirmed++
				}
			}
			if extConfirmed >= min(2, minPersist) {
				addCand(outerEdge)
				inSurface = false
				nonSurfRun = 0
				pos = outerEdge + dir*2
				continue
			}
		}

		if sameFrac <= 0.35 {
			nonSurfRun++
			if nonSurfRun > maxCurvedGap {
				inSurface = false
			}
		} else {
			nonSurfRun = 0
		}
		pos += dir
	}

	return nOut
}

func mergeSortedUnique(dst []int, nDst int, src []int, minGap int) int {
	for _, v := range src {
		dup := false
		for i := 0; i < nDst; i++ {
			if absInt(dst[i]-v) <= minGap {
				dup = true
				break
			}
		}
		if !dup && nDst < len(dst) {
			dst[nDst] = v
			nDst++
		}
	}
	slices.Sort(dst[:nDst])
	return nDst
}

func assembleAndVerifyBoxes(
	img *image.RGBA, region image.Rectangle, px, py int, scale float32,
	candL, candR, candT, candB []int,
	mustContain *image.Rectangle,
) []boxCandidate {
	minW := max(12, roundPx(12, scale))
	minH := max(10, roundPx(10, scale))
	regW := region.Dx()
	regH := region.Dy()

	// Limit combinations for guaranteed sub-millisecond performance.
	if len(candL) > 12 {
		candL = candL[:12]
	}
	if len(candR) > 12 {
		candR = candR[:12]
	}
	if len(candT) > 12 {
		candT = candT[:12]
	}
	if len(candB) > 12 {
		candB = candB[:12]
	}

	var out []boxCandidate
	for _, t := range candT {
		if t > py {
			continue
		}
		for _, b := range candB {
			if b <= py || b-t < minH {
				continue
			}
			for _, l := range candL {
				if l > px {
					continue
				}
				for _, r := range candR {
					if r <= px || r-l < minW {
						continue
					}
					rc := image.Rect(l, t, r, b)
					if mustContain != nil && !boxContainsWithMargin(rc, *mustContain, 0) {
						continue
					}
					rc = refineBoxToOuterApex(img, region, rc, scale)
					if isFullRegionBox(rc, regW, regH) {
						continue
					}
					score, ok := verifyBoxPerimeter(img, region, rc, scale)
					if !ok {
						continue
					}
					radius := estimateCornerRadius(img, region, rc, scale)
					kind, compact := classifyBox(rc, scale)
					cand := boxCandidate{
						rect:         rc,
						kind:         kind,
						cornerRadius: radius,
						score:        score,
						isCompact:    compact,
					}
					if !hasNearDuplicateBox(out, rc, roundPx(3, scale)) {
						out = append(out, cand)
					}
				}
			}
		}
	}
	return out
}

func isFullRegionBox(rc image.Rectangle, regW, regH int) bool {
	if regW <= 0 || regH <= 0 {
		return true
	}
	return float32(rc.Dx()) > 0.92*float32(regW) && float32(rc.Dy()) > 0.92*float32(regH)
}

func classifyBox(rc image.Rectangle, scale float32) (kind TargetKind, isCompact bool) {
	wDip := float32(rc.Dx()) / scale
	hDip := float32(rc.Dy()) / scale
	// Compact buttons, pills, badges, tabs; also single-line inputs / table cells.
	if wDip <= 260 && hDip <= 64 {
		return TargetControl, true
	}
	if wDip <= 460 && hDip <= 52 {
		return TargetControl, true
	}
	if wDip <= 420 && hDip <= 88 {
		return TargetControl, false
	}
	return TargetContainer, false
}

func verifyBoxPerimeter(img *image.RGBA, region, rc image.Rectangle, scale float32) (float32, bool) {
	imgB := img.Bounds()
	isClippedL := region != imgB && rc.Min.X == region.Min.X && region.Min.X > imgB.Min.X
	isClippedR := region != imgB && rc.Max.X == region.Max.X && region.Max.X < imgB.Max.X
	isClippedT := region != imgB && rc.Min.Y == region.Min.Y && region.Min.Y > imgB.Min.Y
	isClippedB := region != imgB && rc.Max.Y == region.Max.Y && region.Max.Y < imgB.Max.Y

	realEdges := 0
	sumScore := float32(0)

	checkEdge := func(horizontalEdge bool, fixedCoord, dirIn, dirOut int, clipped bool) (float32, bool, bool) {
		s, isBorder, ok := verifyBoxEdge(img, imgB, rc, horizontalEdge, fixedCoord, dirIn, dirOut, scale, true)
		if ok {
			realEdges++
			sumScore += s
			return s, isBorder, true
		}
		if clipped {
			return 0.85, false, true
		}
		return 0, false, false
	}

	_, bL, okL := checkEdge(false, rc.Min.X, +1, -1, isClippedL)
	if !okL {
		return 0, false
	}
	_, bR, okR := checkEdge(false, rc.Max.X-1, -1, +1, isClippedR)
	if !okR {
		return 0, false
	}
	_, bT, okT := checkEdge(true, rc.Min.Y, +1, -1, isClippedT)
	if !okT {
		return 0, false
	}
	_, bB, okB := checkEdge(true, rc.Max.Y-1, -1, +1, isClippedB)
	if !okB {
		return 0, false
	}
	if realEdges < 2 {
		return 0, false
	}
	avg := sumScore / float32(realEdges)
	if avg < 0.84 {
		return 0, false
	}

	// Reject tiny outlined glyph loops inside a text word (e.g. "Se" or "O") when matching ink
	// continues just outside the left/right walls on the same baseline.
	if (bL || bR || bT || bB) && rc.Dx() < roundPx(44, scale) && rc.Dy() < roundPx(22, scale) {
		if hasAdjacentBaselineInk(img, imgB, rc, scale) {
			return 0, false
		}
	}

	return avg, true
}

func hasAdjacentBaselineInk(img *image.RGBA, bounds, rc image.Rectangle, scale float32) bool {
	// Measure dominant interior background inside rc.
	bg, ok := estimatePatchSurf(img, rc, (rc.Min.X+rc.Max.X)/2, (rc.Min.Y+rc.Max.Y)/2, rc.Dx()/2, rc.Dy()/2, scale)
	if !ok {
		return false
	}
	gapMin := max(2, roundPx(2, scale))
	gapMax := max(6, roundPx(8, scale))
	y0 := rc.Min.Y + max(1, rc.Dy()/5)
	y1 := rc.Max.Y - max(1, rc.Dy()/5)
	if y0 >= y1 {
		return false
	}
	checkSide := func(xStart, dir int) bool {
		inkCols := 0
		for d := gapMin; d <= gapMax; d++ {
			x := xStart + dir*d
			if x < bounds.Min.X || x >= bounds.Max.X {
				break
			}
			for y := y0; y < y1; y++ {
				if colorDistSq(pxAt(img, x, y), bg) >= inkMinDistSq {
					inkCols++
					break
				}
			}
		}
		return inkCols >= 2
	}
	return checkSide(rc.Min.X, -1) || checkSide(rc.Max.X-1, +1)
}

// verifyBoxEdge validates one edge of rc along its central straight/non-corner span.
func verifyBoxEdge(img *image.RGBA, bounds, rc image.Rectangle, horizontalEdge bool, fixedCoord, dirIn, dirOut int, scale float32, allowCornerShift bool) (score float32, mostlyBorder bool, ok bool) {
	w, h := rc.Dx(), rc.Dy()
	isSmall := w <= roundPx(48, scale) || h <= roundPx(28, scale)
	var spanStart, spanEnd int
	if horizontalEdge {
		inset := min(w/4, max(2, h/2))
		if w <= h+4 || h <= roundPx(22, scale) {
			inset = max(1, min(w/5, max(2, h/4)))
		}
		spanStart = rc.Min.X + inset
		spanEnd = rc.Max.X - 1 - inset
		if spanStart > spanEnd {
			spanStart = (rc.Min.X + rc.Max.X) / 2
			spanEnd = spanStart
		}
	} else {
		// On short boxes, inspect nearly full height so glyph stems inside taller controls fail.
		inset := max(1, h*26/100)
		if h <= roundPx(22, scale) {
			inset = max(1, h/8)
		}
		spanStart = rc.Min.Y + inset
		spanEnd = rc.Max.Y - 1 - inset
		if spanStart > spanEnd {
			spanStart = (rc.Min.Y + rc.Max.Y) / 2
			spanEnd = spanStart
		}
	}

	nSamples := 14
	if isSmall {
		nSamples = 24
	}
	spanLen := spanEnd - spanStart + 1
	samples := min(nSamples, spanLen)
	if samples < 1 {
		return 0, false, false
	}

	inOffset := clampInt(roundPx(4, scale), 2, max(2, min(w, h)/4))
	outOffset := max(2, roundPx(2, scale))

	hits := 0
	borderHits := 0
	fillHits := 0
	for i := 0; i < samples; i++ {
		var u int
		if samples == 1 {
			u = (spanStart + spanEnd) / 2
		} else {
			u = spanStart + i*(spanLen-1)/(samples-1)
		}

		// Allow up to ~3*scale px inward curvature on vertical edges of rounded/pill shapes when not in strict snap mode.
		maxShift := 0
		if allowCornerShift && !horizontalEdge {
			maxShift = min(max(3, roundPx(3, scale)), max(0, w/6))
		}

		confirmed := false
		asBorder := false
		for shift := 0; shift <= maxShift; shift++ {
			edgePos := fixedCoord + shift*dirIn
			inPos := edgePos + inOffset*dirIn
			justOutPos := edgePos + dirOut
			extPos := edgePos + outOffset*dirOut

			if !inAxisBounds(horizontalEdge, bounds, edgePos, inPos, justOutPos, extPos) {
				continue
			}

			var cEdge, cIn, cJustOut, cExt rgb
			if horizontalEdge {
				cEdge = pxAt(img, u, edgePos)
				cIn = pxAt(img, u, inPos)
				cJustOut = pxAt(img, u, justOutPos)
				cExt = pxAt(img, u, extPos)
			} else {
				cEdge = pxAt(img, edgePos, u)
				cIn = pxAt(img, inPos, u)
				cJustOut = pxAt(img, justOutPos, u)
				cExt = pxAt(img, extPos, u)
			}

			// Outlined border line case (interior ≈ exterior, separated by a contrasting border stroke).
			if colorDistSq(cIn, cExt) < borderMinDistSq && colorDistSq(cEdge, cIn) >= borderMinDistSq && colorDistSq(cEdge, cJustOut) >= borderMinDistSq {
				confirmed = true
				asBorder = true
				break
			}
			// Filled surface transition: edge matches interior (or AA transition) and differs cleanly from outside.
			if colorDistSq(cEdge, cExt) >= borderMinDistSq && colorDistSq(cIn, cExt) >= borderMinDistSq {
				// Reject an off-by-1 interior coordinate by ensuring justOut already exits or differs.
				if colorDistSq(cEdge, cJustOut) >= 350 || colorDistSq(cIn, cJustOut) >= borderMinDistSq {
					confirmed = true
					break
				}
			}
		}
		if confirmed {
			hits++
			if asBorder {
				borderHits++
			} else {
				fillHits++
			}
		}
	}

	score = float32(hits) / float32(samples)
	mostlyBorder = borderHits > fillHits
	minScore := float32(0.80)
	if mostlyBorder && isSmall {
		minScore = 0.88
	}
	if score < minScore {
		return score, mostlyBorder, false
	}

	// For vertical border-line edges on controls >= 24*scale px tall, confirm the border continues near T and B
	// (rejecting text glyph strokes sitting in the vertical middle of a taller button/input).
	if !horizontalEdge && mostlyBorder && h >= roundPx(24, scale) {
		endPad := clampInt(h/6, 2, roundPx(5, scale))
		nearTopOK := checkBorderNearEnd(img, bounds, fixedCoord, dirIn, dirOut, rc.Min.Y+endPad, inOffset, w, scale)
		nearBotOK := checkBorderNearEnd(img, bounds, fixedCoord, dirIn, dirOut, rc.Max.Y-1-endPad, inOffset, w, scale)
		if !nearTopOK || !nearBotOK {
			return score, true, false
		}
	}

	return score, mostlyBorder, true
}

func checkBorderNearEnd(img *image.RGBA, bounds image.Rectangle, fixedCoord, dirIn, dirOut, y, inOffset, w int, scale float32) bool {
	if y < bounds.Min.Y || y >= bounds.Max.Y {
		return false
	}
	maxShift := min(max(4, roundPx(4, scale)), max(1, w/6))
	for shift := 0; shift <= maxShift; shift++ {
		edgePos := fixedCoord + shift*dirIn
		inPos := edgePos + inOffset*dirIn
		outPos := edgePos + dirOut
		if edgePos < bounds.Min.X || edgePos >= bounds.Max.X ||
			inPos < bounds.Min.X || inPos >= bounds.Max.X ||
			outPos < bounds.Min.X || outPos >= bounds.Max.X {
			continue
		}
		cEdge := pxAt(img, edgePos, y)
		cIn := pxAt(img, inPos, y)
		cOut := pxAt(img, outPos, y)
		if colorDistSq(cEdge, cIn) >= borderMinDistSq && colorDistSq(cEdge, cOut) >= borderMinDistSq {
			return true
		}
	}
	return false
}

// refineBoxToOuterApex expands rounded/pill horizontal and vertical walls outward along the
// centerline (midY / midX) so full-pill caps snap cleanly to their outer apexes.
func refineBoxToOuterApex(img *image.RGBA, region, rc image.Rectangle, scale float32) image.Rectangle {
	bounds := img.Bounds()
	midX := (rc.Min.X + rc.Max.X) / 2
	midY := (rc.Min.Y + rc.Max.Y) / 2
	maxExtend := min(roundPx(12, scale), max(2, min(rc.Dx(), rc.Dy())/2))

	extendSide := func(horizontal bool, curEdge, dirOut int, fixedMid int) int {
		if !inAxisBounds(horizontal, bounds, curEdge) {
			return curEdge
		}
		inStart := curEdge - dirOut*min(4, max(2, min(rc.Dx(), rc.Dy())/6))
		if !inAxisBounds(horizontal, bounds, inStart) {
			return curEdge
		}
		var edgeCol, intCol rgb
		if horizontal {
			edgeCol = pxAt(img, fixedMid, curEdge)
			intCol = pxAt(img, fixedMid, inStart)
		} else {
			edgeCol = pxAt(img, curEdge, fixedMid)
			intCol = pxAt(img, inStart, fixedMid)
		}
		// If curEdge is already on a contrasting 1-2px border line, do not extend past it.
		if colorDistSq(edgeCol, intCol) >= borderMinDistSq {
			return curEdge
		}
		best := curEdge
		for step := 1; step <= maxExtend; step++ {
			cand := curEdge + dirOut*step
			if !inAxisBounds(horizontal, region, cand) {
				break
			}
			var c rgb
			if horizontal {
				c = pxAt(img, fixedMid, cand)
			} else {
				c = pxAt(img, cand, fixedMid)
			}
			if colorDistSq(c, intCol) <= surfTolSq {
				best = cand
				continue
			}
			// Include a 1px outlined border stroke if the pixel just beyond it differs from c.
			beyond := cand + dirOut
			if inAxisBounds(horizontal, bounds, beyond) {
				var cb rgb
				if horizontal {
					cb = pxAt(img, fixedMid, beyond)
				} else {
					cb = pxAt(img, beyond, fixedMid)
				}
				if colorDistSq(c, intCol) >= borderMinDistSq && colorDistSq(c, cb) >= borderMinDistSq {
					best = cand
				}
			}
			break
		}
		return best
	}

	l := extendSide(false, rc.Min.X, -1, midY)
	r := extendSide(false, rc.Max.X-1, +1, midY) + 1
	t := extendSide(true, rc.Min.Y, -1, midX)
	b := extendSide(true, rc.Max.Y-1, +1, midX) + 1
	return image.Rect(l, t, r, b).Intersect(region)
}

func inAxisBounds(horizontalEdge bool, region image.Rectangle, coords ...int) bool {
	lo, hi := region.Min.X, region.Max.X
	if horizontalEdge {
		lo, hi = region.Min.Y, region.Max.Y
	}
	for _, v := range coords {
		if v < lo || v >= hi {
			return false
		}
	}
	return true
}

// estimateCornerRadius measures exterior encroachment along the 45-degree diagonals
// of the 4 corners of rc to distinguish sharp (0), rounded (4..14), and pill (~H/2) shapes.
func estimateCornerRadius(img *image.RGBA, region, rc image.Rectangle, scale float32) float32 {
	maxR := float32(min(rc.Dx(), rc.Dy())) * 0.5
	if maxR < 3 {
		return 0
	}
	maxK := min(int(math.Ceil(float64(maxR)*0.36))+2, min(rc.Dx(), rc.Dy())/2)
	if maxK < 1 {
		return 0
	}

	type cornerSpec struct {
		sx, sy int
		dx, dy int
	}
	corners := [4]cornerSpec{
		{rc.Min.X, rc.Min.Y, +1, +1},     // TL
		{rc.Max.X - 1, rc.Min.Y, -1, +1}, // TR
		{rc.Min.X, rc.Max.Y - 1, +1, -1}, // BL
		{rc.Max.X - 1, rc.Max.Y - 1, -1, -1},
	}

	var est [4]float32
	nEst := 0

	extStep := max(2, roundPx(2, scale))
	for _, c := range corners {
		// Sample exterior reference just outside the corner.
		extX := clampInt(c.sx-c.dx*extStep, region.Min.X, region.Max.X-1)
		extY := clampInt(c.sy-c.dy*extStep, region.Min.Y, region.Max.Y-1)
		extCol := pxAt(img, extX, extY)

		// Find peak contrast color along the diagonal [0..maxK] (either filled interior or border stroke).
		var diagCols [32]rgb
		steps := min(maxK+1, len(diagCols))
		peakDistSq := 0
		peakIdx := -1
		for k := 0; k < steps; k++ {
			px := c.sx + c.dx*k
			py := c.sy + c.dy*k
			if px < region.Min.X || px >= region.Max.X || py < region.Min.Y || py >= region.Max.Y {
				break
			}
			col := pxAt(img, px, py)
			diagCols[k] = col
			d := colorDistSq(col, extCol)
			if d > peakDistSq {
				peakDistSq = d
				peakIdx = k
			}
			// Stop once we clearly hit solid interior/border and don't need deeper pixels.
			if k > 0 && d >= borderMinDistSq && k >= peakIdx+1 {
				// One more sample to catch anti-aliased ramp peak.
				if k >= 2 && colorDistSq(diagCols[k-1], extCol) >= borderMinDistSq*2 {
					break
				}
			}
		}

		if peakDistSq < borderMinDistSq || peakIdx < 0 {
			continue
		}

		// Check corner pixel (k=0): if already strongly non-exterior, corner is sharp (radius = 0).
		d0 := float64(colorDistSq(diagCols[0], extCol))
		peakD := math.Sqrt(float64(peakDistSq))
		if math.Sqrt(d0) >= 0.65*peakD {
			est[nEst] = 0
			nEst++
			continue
		}

		// Accumulate fractional exterior length along the 45-degree diagonal up to full entry.
		diagOut := 0.0
		for k := 0; k <= peakIdx; k++ {
			dk := math.Sqrt(float64(colorDistSq(diagCols[k], extCol)))
			alpha := min(1.0, max(0.0, dk/peakD))
			if alpha >= 0.92 {
				break
			}
			diagOut += 1.0 - alpha
		}
		// Exact rounded-rect diagonal geometry: r = diagOut / (1 - 1/sqrt(2)) ≈ 3.4142 * diagOut.
		r := float32(diagOut * 3.41421356)
		if r < 1.2*scale {
			r = 0
		} else if r > maxR {
			r = maxR
		}
		est[nEst] = r
		nEst++
	}

	if nEst == 0 {
		return 0
	}
	slices.Sort(est[:nEst])
	median := est[nEst/2]
	if nEst%2 == 0 {
		median = (est[nEst/2-1] + est[nEst/2]) * 0.5
	}
	if median < 1.2 {
		return 0
	}
	// Snap near-pill radii within ~1.4px of H/2 cleanly toward H/2.
	if median >= maxR-1.4*scale {
		return maxR
	}
	return median
}

// detectTextTargets implements Layer 2: zero-OCR pixel ink projection for phrase & line bounds.
func detectTextTargets(img *image.RGBA, clip image.Rectangle, px, py int, scale float32) (phrase, line image.Rectangle, ok bool) {
	if clip.Empty() || !image.Pt(px, py).In(clip) {
		return image.Rectangle{}, image.Rectangle{}, false
	}

	halfW := roundPx(380, scale)
	halfH := roundPx(52, scale)
	tROI := image.Rect(px-halfW, py-halfH, px+halfW+1, py+halfH+1).Intersect(clip)
	if tROI.Dx() < 4 || tROI.Dy() < 6 {
		return image.Rectangle{}, image.Rectangle{}, false
	}

	// Estimate flat background color around (px, py).
	bg, bgOK := estimatePatchSurf(img, tROI, px, py, min(tROI.Dx()/2, roundPx(48, scale)), min(tROI.Dy()/2, roundPx(24, scale)), scale)
	if !bgOK {
		return image.Rectangle{}, image.Rectangle{}, false
	}

	// Detect whether background has a noticeable vertical gradient across tROI.
	usePerRowBG := false
	topBG, okT := estimatePatchSurf(img, tROI, px, max(tROI.Min.Y+2, py-roundPx(18, scale)), roundPx(24, scale), roundPx(4, scale), scale)
	botBG, okB := estimatePatchSurf(img, tROI, px, min(tROI.Max.Y-3, py+roundPx(18, scale)), roundPx(24, scale), roundPx(4, scale), scale)
	if okT && okB && colorDistSq(topBG, botBG) > 600 {
		usePerRowBG = true
	}

	var rowBGBuf [256]rgb
	roiH := tROI.Dy()
	var rowBGs []rgb
	if usePerRowBG {
		if roiH <= len(rowBGBuf) {
			rowBGs = rowBGBuf[:roiH]
		} else {
			rowBGs = make([]rgb, roiH)
		}
		for r := 0; r < roiH; r++ {
			y := tROI.Min.Y + r
			rb, rOK := estimateRowBG(img, tROI, y, bg)
			if rOK {
				rowBGs[r] = rb
			} else {
				rowBGs[r] = bg
			}
		}
	}

	getRowBG := func(y int) rgb {
		if !usePerRowBG {
			return bg
		}
		return rowBGs[y-tROI.Min.Y]
	}

	// Quick proximity gate: check if ink exists within ±10*scale px of (px, py).
	proxX := roundPx(10, scale)
	proxY := roundPx(8, scale)
	hasNearbyInk := false
	for y := max(tROI.Min.Y, py-proxY); y <= min(tROI.Max.Y-1, py+proxY) && !hasNearbyInk; y++ {
		rbg := getRowBG(y)
		for x := max(tROI.Min.X, px-proxX); x <= min(tROI.Max.X-1, px+proxX); x++ {
			if colorDistSq(pxAt(img, x, y), rbg) >= inkMinDistSq {
				hasNearbyInk = true
				break
			}
		}
	}
	if !hasNearbyInk {
		return image.Rectangle{}, image.Rectangle{}, false
	}

	// Horizontal ink density row projection inside a local corridor around px to isolate [lineTop, lineBot).
	corrX0 := max(tROI.Min.X, px-roundPx(88, scale))
	corrX1 := min(tROI.Max.X, px+roundPx(88, scale)+1)
	var rowInkBuf [256]int16
	var rowInk []int16
	if roiH <= len(rowInkBuf) {
		rowInk = rowInkBuf[:roiH]
	} else {
		rowInk = make([]int16, roiH)
	}

	for r := 0; r < roiH; r++ {
		y := tROI.Min.Y + r
		rbg := getRowBG(y)
		cnt := int16(0)
		for x := corrX0; x < corrX1; x++ {
			if colorDistSq(pxAt(img, x, y), rbg) >= inkMinDistSq {
				cnt++
			}
		}
		rowInk[r] = cnt
	}

	lineTop, lineBot, foundLine := findTextLineBand(rowInk, tROI.Min.Y, py, scale)
	if !foundLine {
		return image.Rectangle{}, image.Rectangle{}, false
	}

	lineH := lineBot - lineTop
	minLineH := max(5, roundPx(6, scale))
	maxLineH := roundPx(72, scale)
	if lineH < minLineH || lineH > maxLineH {
		return image.Rectangle{}, image.Rectangle{}, false
	}

	// Column ink projection across tROI within [lineTop, lineBot), ignoring tall vertical divider borders.
	roiW := tROI.Dx()
	var colMaskBuf [2048]uint8
	var colMinYBuf, colMaxYBuf [2048]int16
	var colMask []uint8
	var colMinY, colMaxY []int16
	if roiW <= len(colMaskBuf) {
		colMask = colMaskBuf[:roiW]
		colMinY = colMinYBuf[:roiW]
		colMaxY = colMaxYBuf[:roiW]
	} else {
		colMask = make([]uint8, roiW)
		colMinY = make([]int16, roiW)
		colMaxY = make([]int16, roiW)
	}

	checkAbove := max(tROI.Min.Y, lineTop-max(4, lineH/2))
	checkBelow := min(tROI.Max.Y, lineBot+max(4, lineH/2))

	for c := 0; c < roiW; c++ {
		x := tROI.Min.X + c
		minY := int16(lineBot)
		maxY := int16(lineTop - 1)
		inkRows := 0
		for y := lineTop; y < lineBot; y++ {
			if colorDistSq(pxAt(img, x, y), getRowBG(y)) >= inkMinDistSq {
				inkRows++
				if int16(y) < minY {
					minY = int16(y)
				}
				if int16(y) > maxY {
					maxY = int16(y)
				}
			}
		}
		if inkRows == 0 {
			continue
		}
		// Reject continuous vertical borders/dividers that run well past both top and bottom of the text band.
		if inkRows >= lineH-1 && checkAbove < lineTop && checkBelow > lineBot {
			aboveInk := colorDistSq(pxAt(img, x, checkAbove), getRowBG(checkAbove)) >= inkMinDistSq
			belowInk := colorDistSq(pxAt(img, x, checkBelow-1), getRowBG(checkBelow-1)) >= inkMinDistSq
			if aboveInk && belowInk {
				continue
			}
		}
		colMask[c] = 1
		colMinY[c] = minY
		colMaxY[c] = maxY
	}

	// Locate nearest ink column to px.
	relPx := px - tROI.Min.X
	seedCol := -1
	maxSeedDist := roundPx(12, scale)
	for d := 0; d <= maxSeedDist; d++ {
		if relPx-d >= 0 && colMask[relPx-d] == 1 {
			seedCol = relPx - d
			break
		}
		if d > 0 && relPx+d < roiW && colMask[relPx+d] == 1 {
			seedCol = relPx + d
			break
		}
	}
	if seedCol < 0 {
		return image.Rectangle{}, image.Rectangle{}, false
	}

	phraseGap := max(2, int(math.Round(0.65*float64(lineH))))
	lineGap := max(phraseGap+2, int(math.Round(1.80*float64(lineH))))

	phrase = segmentInkSpan(img, tROI, colMask, colMinY, colMaxY, seedCol, phraseGap, lineTop, lineBot, getRowBG, scale)
	line = segmentInkSpan(img, tROI, colMask, colMinY, colMaxY, seedCol, lineGap, lineTop, lineBot, getRowBG, scale)

	if phrase.Empty() && line.Empty() {
		return image.Rectangle{}, image.Rectangle{}, false
	}
	if phrase.Empty() {
		phrase = line
	}
	if line.Empty() {
		line = phrase
	}
	return phrase, line, true
}

func estimateRowBG(img *image.RGBA, roi image.Rectangle, y int, fallback rgb) (rgb, bool) {
	var bins [12]colorBin
	used := 0
	step := max(4, roi.Dx()/32)
	for x := roi.Min.X; x < roi.Max.X; x += step {
		c := pxAt(img, x, y)
		k := quantKey4(c)
		idx := -1
		for i := 0; i < used; i++ {
			if bins[i].key == k {
				idx = i
				break
			}
		}
		if idx >= 0 {
			bins[idx].count++
			bins[idx].sumR += int(c.r)
			bins[idx].sumG += int(c.g)
			bins[idx].sumB += int(c.b)
		} else if used < len(bins) {
			bins[used] = colorBin{key: k, count: 1, sumR: int(c.r), sumG: int(c.g), sumB: int(c.b)}
			used++
		}
	}
	if used == 0 {
		return fallback, false
	}
	best := 0
	for i := 1; i < used; i++ {
		if bins[i].count > bins[best].count {
			best = i
		}
	}
	return rgb{
		uint8(bins[best].sumR / bins[best].count),
		uint8(bins[best].sumG / bins[best].count),
		uint8(bins[best].sumB / bins[best].count),
	}, true
}

func findTextLineBand(rowInk []int16, baseY, py int, scale float32) (top, bot int, ok bool) {
	n := len(rowInk)
	relY := clampInt(py-baseY, 0, n-1)

	// Find closest row with ink within ±8*scale px of py.
	seed := -1
	maxSearch := roundPx(8, scale)
	for d := 0; d <= maxSearch; d++ {
		if relY-d >= 0 && rowInk[relY-d] > 0 {
			seed = relY - d
			break
		}
		if d > 0 && relY+d < n && rowInk[relY+d] > 0 {
			seed = relY + d
			break
		}
	}
	if seed < 0 {
		return 0, 0, false
	}

	// Expand initial contiguous band.
	t, b := seed, seed+1
	for t > 0 && rowInk[t-1] > 0 {
		t--
	}
	for b < n && rowInk[b] > 0 {
		b++
	}

	// Bridge thin diacritic/dot/CJK-bar gaps (<= 4*scale px) to thin accent bands (<= 5*scale px tall)
	// without merging across real multi-line leading between full lines of text.
	maxAccentGap := max(2, roundPx(4, scale))
	maxAccentH := max(3, roundPx(5, scale))

	// Look upward for dots/accents (e.g. 'i', 'j', '三').
	for t > 0 {
		gapStart := t
		for gapStart > 0 && rowInk[gapStart-1] == 0 && t-gapStart < maxAccentGap {
			gapStart--
		}
		if gapStart == 0 || rowInk[gapStart-1] == 0 {
			break
		}
		subTop := gapStart - 1
		for subTop > 0 && rowInk[subTop-1] > 0 {
			subTop--
		}
		subH := gapStart - subTop
		curH := b - t
		if subH <= maxAccentH || curH <= maxAccentH {
			t = subTop
		} else {
			break
		}
	}
	// Look downward similarly (e.g. 'g' descender or bottom stroke of '二'/'三' when cursor hit top stroke).
	for b < n {
		gapEnd := b
		for gapEnd < n && rowInk[gapEnd] == 0 && gapEnd-b < maxAccentGap {
			gapEnd++
		}
		if gapEnd == n || rowInk[gapEnd] == 0 {
			break
		}
		subBot := gapEnd + 1
		for subBot < n && rowInk[subBot] > 0 {
			subBot++
		}
		subH := subBot - gapEnd
		curH := b - t
		if subH <= maxAccentH || curH <= maxAccentH {
			b = subBot
		} else {
			break
		}
	}

	return baseY + t, baseY + b, true
}

func segmentInkSpan(
	img *image.RGBA,
	tROI image.Rectangle,
	colMask []uint8,
	colMinY, colMaxY []int16,
	seedCol, maxGap, lineTop, lineBot int,
	getRowBG func(int) rgb,
	scale float32,
) image.Rectangle {
	w := len(colMask)
	left := seedCol
	for {
		next := -1
		for g := 1; g <= maxGap+1 && left-g >= 0; g++ {
			if colMask[left-g] == 1 {
				next = left - g
				break
			}
		}
		if next < 0 {
			break
		}
		left = next
	}

	right := seedCol
	for {
		next := -1
		for g := 1; g <= maxGap+1 && right+g < w; g++ {
			if colMask[right+g] == 1 {
				next = right + g
				break
			}
		}
		if next < 0 {
			break
		}
		right = next
	}

	minY := lineBot
	maxY := lineTop - 1
	for c := left; c <= right; c++ {
		if colMask[c] == 1 {
			if int(colMinY[c]) < minY {
				minY = int(colMinY[c])
			}
			if int(colMaxY[c]) > maxY {
				maxY = int(colMaxY[c])
			}
		}
	}
	if maxY < minY {
		return image.Rectangle{}
	}

	rc := image.Rect(tROI.Min.X+left, minY, tROI.Min.X+right+1, maxY+1)
	if rc.Dx() < max(3, roundPx(4, scale)) || rc.Dy() < max(5, roundPx(6, scale)) {
		return image.Rectangle{}
	}

	// Reject large solid non-text blocks (e.g. big square icon/avatar >= 20x20 with >88% ink fill).
	if rc.Dx() >= roundPx(20, scale) && rc.Dy() >= roundPx(20, scale) {
		inkPx, samplePx := 0, 0
		step := max(1, rc.Dx()/24)
		for y := rc.Min.Y; y < rc.Max.Y; y += max(1, rc.Dy()/16) {
			rbg := getRowBG(y)
			for x := rc.Min.X; x < rc.Max.X; x += step {
				samplePx++
				if colorDistSq(pxAt(img, x, y), rbg) >= inkMinDistSq {
					inkPx++
				}
			}
		}
		if samplePx > 0 && float32(inkPx)/float32(samplePx) > 0.88 {
			return image.Rectangle{}
		}
	}

	return rc
}

func fuseOCRTargets(img *image.RGBA, clip image.Rectangle, px, py int, scale float32, words, lines []winapi.OCRWord) (phrase, line image.Rectangle) {
	tolX := roundPx(5, scale)
	tolY := roundPx(3, scale)

	bestWordArea := math.MaxInt
	var bestWord image.Rectangle
	for _, w := range words {
		if w.Rect.Empty() {
			continue
		}
		rc := w.Rect.Intersect(clip)
		if rc.Empty() {
			continue
		}
		if px >= rc.Min.X-tolX && px < rc.Max.X+tolX && py >= rc.Min.Y-tolY && py < rc.Max.Y+tolY {
			if area := rc.Dx() * rc.Dy(); area < bestWordArea {
				bestWordArea = area
				bestWord = rc
			}
		}
	}
	if !bestWord.Empty() {
		phrase = refineRectToInk(img, clip, bestWord, scale)
	}

	bestLineArea := math.MaxInt
	var bestLine image.Rectangle
	for _, ln := range lines {
		if ln.Rect.Empty() {
			continue
		}
		rc := ln.Rect.Intersect(clip)
		if rc.Empty() {
			continue
		}
		if px >= rc.Min.X-tolX && px < rc.Max.X+tolX && py >= rc.Min.Y-tolY && py < rc.Max.Y+tolY {
			if area := rc.Dx() * rc.Dy(); area < bestLineArea {
				bestLineArea = area
				bestLine = rc
			}
		}
	}
	if !bestLine.Empty() {
		line = refineRectToInk(img, clip, bestLine, scale)
	} else if !phrase.Empty() && len(words) > 1 {
		// Group adjacent OCR words on the same horizontal reading row within 1.8*lineH.
		lineH := max(10, phrase.Dy())
		maxGap := int(math.Round(1.8 * float64(lineH)))
		var rowWords []image.Rectangle
		for _, w := range words {
			rc := w.Rect.Intersect(clip)
			if rc.Empty() {
				continue
			}
			ov := min(phrase.Max.Y, rc.Max.Y) - max(phrase.Min.Y, rc.Min.Y)
			if ov >= min(phrase.Dy(), rc.Dy())/2 {
				rowWords = append(rowWords, rc)
			}
		}
		if len(rowWords) > 1 {
			slices.SortFunc(rowWords, func(a, b image.Rectangle) int {
				return a.Min.X - b.Min.X
			})
			seedIdx := -1
			for i, rw := range rowWords {
				if rw.Overlaps(phrase) {
					seedIdx = i
					break
				}
			}
			if seedIdx >= 0 {
				grouped := rowWords[seedIdx]
				for i := seedIdx - 1; i >= 0; i-- {
					if grouped.Min.X-rowWords[i].Max.X <= maxGap {
						grouped = grouped.Union(rowWords[i])
					} else {
						break
					}
				}
				for i := seedIdx + 1; i < len(rowWords); i++ {
					if rowWords[i].Min.X-grouped.Max.X <= maxGap {
						grouped = grouped.Union(rowWords[i])
					} else {
						break
					}
				}
				line = refineRectToInk(img, clip, grouped, scale)
			}
		}
	}
	return phrase, line
}

func refineRectToInk(img *image.RGBA, clip, rc image.Rectangle, scale float32) image.Rectangle {
	pad := roundPx(2, scale)
	search := image.Rect(rc.Min.X-pad, rc.Min.Y-pad, rc.Max.X+pad, rc.Max.Y+pad).Intersect(clip)
	if search.Empty() {
		return rc
	}
	bg, ok := estimatePatchSurf(img, search, (search.Min.X+search.Max.X)/2, (search.Min.Y+search.Max.Y)/2, search.Dx()/2, search.Dy()/2, scale)
	if !ok {
		return rc
	}
	minX, minY := search.Max.X, search.Max.Y
	maxX, maxY := search.Min.X-1, search.Min.Y-1
	for y := search.Min.Y; y < search.Max.Y; y++ {
		for x := search.Min.X; x < search.Max.X; x++ {
			if colorDistSq(pxAt(img, x, y), bg) >= inkMinDistSq {
				minX = min(minX, x)
				minY = min(minY, y)
				maxX = max(maxX, x)
				maxY = max(maxY, y)
			}
		}
	}
	if maxX < minX || maxY < minY {
		return rc
	}
	tight := image.Rect(minX, minY, maxX+1, maxY+1)
	if tight.Dx() < max(3, rc.Dx()/3) || tight.Dy() < max(4, rc.Dy()/3) {
		return rc
	}
	return tight
}

func mergeTextCandidate(pixRect, ocrRect image.Rectangle, hasPix, hasOCR bool) (image.Rectangle, bool) {
	if hasOCR && hasPix {
		// Prefer pixel-refined OCR word when OCR tightly subdivides a wider phrase;
		// otherwise prefer tight pixel bounds.
		if ocrRect.Dx() <= pixRect.Dx()+4 {
			return ocrRect, true
		}
		return pixRect, true
	}
	if hasPix {
		return pixRect, true
	}
	if hasOCR {
		return ocrRect, true
	}
	return image.Rectangle{}, false
}

// fuseUIARects validates and snaps OS accessibility rects against nearby pixel gradients (±8*scale px).
func fuseUIARects(img *image.RGBA, region image.Rectangle, px, py int, scale float32, uiaRects []image.Rectangle, existing []boxCandidate) []boxCandidate {
	minW := max(12, roundPx(12, scale))
	minH := max(10, roundPx(10, scale))
	regW, regH := region.Dx(), region.Dy()
	pt := image.Pt(px, py)

	for _, raw := range uiaRects {
		rc := raw.Canon().Intersect(region)
		if rc.Empty() || !pt.In(rc) || rc.Dx() < minW || rc.Dy() < minH || isFullRegionBox(rc, regW, regH) {
			continue
		}
		trimmed := trimUIARectToPixelEdges(img, region, rc, px, py, scale)
		if trimmed.Dx() < minW || trimmed.Dy() < minH || !pt.In(trimmed) {
			trimmed = rc
		}
		if hasNearDuplicateBox(existing, trimmed, roundPx(4, scale)) {
			continue
		}
		radius := estimateCornerRadius(img, region, trimmed, scale)
		kind, compact := classifyBox(trimmed, scale)
		existing = append(existing, boxCandidate{
			rect:         trimmed,
			kind:         kind,
			cornerRadius: radius,
			score:        0.82,
			isCompact:    compact,
			fromUIA:      true,
		})
	}
	return existing
}

func trimUIARectToPixelEdges(img *image.RGBA, region, rc image.Rectangle, px, py int, scale float32) image.Rectangle {
	maxTrim := roundPx(8, scale)

	snapSide := func(horizontalEdge bool, nominal, dirIn, dirOut int) int {
		lo := nominal - maxTrim
		hi := nominal + maxTrim
		bestPos := nominal
		bestScore := float32(0)
		for cand := lo; cand <= hi; cand++ {
			if horizontalEdge {
				if (dirIn > 0 && cand > py) || (dirIn < 0 && cand < py) {
					continue
				}
			} else {
				if (dirIn > 0 && cand > px) || (dirIn < 0 && cand < px) {
					continue
				}
			}
			score, _, ok := verifyBoxEdge(img, img.Bounds(), rc, horizontalEdge, cand, dirIn, dirOut, scale, false)
			if ok && score > bestScore {
				bestScore = score
				bestPos = cand
			}
		}
		return bestPos
	}

	l := snapSide(false, rc.Min.X, +1, -1)
	r := snapSide(false, rc.Max.X-1, -1, +1) + 1
	t := snapSide(true, rc.Min.Y, +1, -1)
	b := snapSide(true, rc.Max.Y-1, -1, +1) + 1
	if r <= l || b <= t {
		return rc
	}
	return image.Rect(l, t, r, b).Intersect(region)
}

func isLayoutBox(rc image.Rectangle, scale float32) bool {
	wDip := float32(rc.Dx()) / scale
	hDip := float32(rc.Dy()) / scale
	// Distinct card, panel, sidebar, dialog, or layout section.
	if wDip >= 88 && hDip >= 56 && wDip*hDip >= 7500 {
		return true
	}
	// Wide horizontal layout strip (header bar, navigation bar, banner).
	if wDip >= 260 && hDip >= 40 {
		return true
	}
	return false
}

// verifyLayoutEdge checks a layout box's wall across nearly its full length (capping corner
// inset at 24 DIP instead of 26% of height) so tall internal elements like bar-chart columns
// inside a large card cannot masquerade as card walls.
func verifyLayoutEdge(img *image.RGBA, bounds, rc image.Rectangle, horizontalEdge bool, fixedCoord, dirIn, dirOut int, scale float32) bool {
	w, h := rc.Dx(), rc.Dy()
	maxCorner := roundPx(24, scale)
	var spanStart, spanEnd int
	if horizontalEdge {
		inset := min(maxCorner, w/5)
		spanStart = rc.Min.X + inset
		spanEnd = rc.Max.X - 1 - inset
	} else {
		inset := min(maxCorner, h/5)
		spanStart = rc.Min.Y + inset
		spanEnd = rc.Max.Y - 1 - inset
	}
	if spanEnd-spanStart < 4 {
		return true
	}

	const nSamples = 18
	spanLen := spanEnd - spanStart + 1
	samples := min(nSamples, spanLen)
	inOffset := clampInt(roundPx(4, scale), 2, max(2, min(w, h)/4))
	outOffset := max(2, roundPx(2, scale))

	hits := 0
	startHit, endHit := false, false
	for i := 0; i < samples; i++ {
		u := spanStart + i*(spanLen-1)/(samples-1)
		inPos := fixedCoord + inOffset*dirIn
		justOutPos := fixedCoord + dirOut
		extPos := fixedCoord + outOffset*dirOut
		if !inAxisBounds(horizontalEdge, bounds, fixedCoord, inPos, justOutPos, extPos) {
			continue
		}
		var cEdge, cIn, cJustOut, cExt rgb
		if horizontalEdge {
			cEdge, cIn, cJustOut, cExt = pxAt(img, u, fixedCoord), pxAt(img, u, inPos), pxAt(img, u, justOutPos), pxAt(img, u, extPos)
		} else {
			cEdge, cIn, cJustOut, cExt = pxAt(img, fixedCoord, u), pxAt(img, inPos, u), pxAt(img, justOutPos, u), pxAt(img, extPos, u)
		}
		if (colorDistSq(cIn, cExt) < borderMinDistSq && colorDistSq(cEdge, cIn) >= borderMinDistSq && colorDistSq(cEdge, cJustOut) >= borderMinDistSq) ||
			(colorDistSq(cEdge, cExt) >= borderMinDistSq && colorDistSq(cIn, cExt) >= borderMinDistSq) {
			hits++
			if i == 0 {
				startHit = true
			}
			if i == samples-1 {
				endHit = true
			}
		}
	}
	return startHit && endHit && float32(hits)/float32(samples) >= 0.90
}

func verifyLayoutPerimeter(img *image.RGBA, region, rc image.Rectangle, scale float32) bool {
	imgB := img.Bounds()
	isClippedL := region != imgB && rc.Min.X == region.Min.X && region.Min.X > imgB.Min.X
	isClippedR := region != imgB && rc.Max.X == region.Max.X && region.Max.X < imgB.Max.X
	isClippedT := region != imgB && rc.Min.Y == region.Min.Y && region.Min.Y > imgB.Min.Y
	isClippedB := region != imgB && rc.Max.Y == region.Max.Y && region.Max.Y < imgB.Max.Y

	if !isClippedL && !verifyLayoutEdge(img, imgB, rc, false, rc.Min.X, +1, -1, scale) {
		return false
	}
	if !isClippedR && !verifyLayoutEdge(img, imgB, rc, false, rc.Max.X-1, -1, +1, scale) {
		return false
	}
	if !isClippedT && !verifyLayoutEdge(img, imgB, rc, true, rc.Min.Y, +1, -1, scale) {
		return false
	}
	if !isClippedB && !verifyLayoutEdge(img, imgB, rc, true, rc.Max.Y-1, -1, +1, scale) {
		return false
	}
	return true
}

// DetectHollowLayout runs only the perimeter-verified hollow-card fallback (for 1px-bordered
// cards whose interior color matches the page background identically), skipping LayoutMap
// lookup so callers that already queried a cached LayoutMap avoid redundant work.
func DetectHollowLayout(img *image.RGBA, px, py int, opts DetectOptions) Target {
	scale := normalizeScale(opts.Scale)
	region, ok := validRegion(img, opts.Region)
	if !ok || !image.Pt(px, py).In(region) {
		return Target{}
	}
	return detectHollowLayoutInRegion(img, region, px, py, scale, opts.ExpandParent, opts.UIARects)
}

func detectHollowLayoutInRegion(img *image.RGBA, region image.Rectangle, px, py int, scale float32, expandParent bool, uiaRects []image.Rectangle) Target {
	roiHalfW := max(640, int(math.Round(720*float64(scale))))
	roiHalfH := max(360, int(math.Round(520*float64(scale))))
	roi := image.Rect(px-roiHalfW, py-roiHalfH, px+roiHalfW+1, py+roiHalfH+1).Intersect(region)
	if roi.Empty() {
		return Target{}
	}
	surf, surfOK := estimatePatchSurf(img, roi, px, py, max(8, roundPx(11, scale)), max(4, roundPx(5, scale)), scale)
	var controls []boxCandidate
	if surfOK {
		controls = detectControlHierarchy(img, region, roi, px, py, surf, scale, true, expandParent)
	}
	if len(uiaRects) > 0 {
		controls = fuseUIARects(img, region, px, py, scale, uiaRects, controls)
	}
	sortBoxesByArea(controls)
	return arbitrateLayoutTarget(img, region, scale, expandParent, controls)
}

func arbitrateLayoutTarget(img *image.RGBA, region image.Rectangle, scale float32, expandParent bool, controls []boxCandidate) Target {
	var innerLayout, outerLayout *boxCandidate
	for i := range controls {
		c := &controls[i]
		if !isLayoutBox(c.rect, scale) {
			continue
		}
		if !c.fromUIA && !verifyLayoutPerimeter(img, region, c.rect, scale) {
			continue
		}
		if innerLayout == nil {
			innerLayout = c
			continue
		}
		if outerLayout == nil && c.rect != innerLayout.rect && boxContainsWithMargin(c.rect, innerLayout.rect, roundPx(2, scale)) {
			if c.rect.Dx()*c.rect.Dy() > innerLayout.rect.Dx()*innerLayout.rect.Dy()*3/2 {
				outerLayout = c
				break
			}
		}
	}
	chosen := innerLayout
	if expandParent && outerLayout != nil {
		chosen = outerLayout
	}
	if chosen == nil {
		return Target{}
	}
	c := *chosen
	c.kind = TargetContainer
	return makeBoxTarget(region, scale, c)
}

func arbitrateTarget(
	region image.Rectangle,
	scale float32,
	expandParent bool,
	innerCtrl, outerContainer *boxCandidate,
	phraseRect, lineRect image.Rectangle,
	hasPhrase, hasLine bool,
) Target {
	hasDistinctLine := hasLine && (!hasPhrase || lineRect.Dx() > phraseRect.Dx()+max(4, roundPx(4, scale)))

	// Case 1: Compact control (e.g. button, pill, badge, single-line input box).
	// Default selects the whole control even if text lies inside it; ExpandParent steps up to outer container.
	if innerCtrl != nil && innerCtrl.isCompact {
		if expandParent && outerContainer != nil {
			return makeBoxTarget(region, scale, *outerContainer)
		}
		return makeBoxTarget(region, scale, *innerCtrl)
	}

	// Case 2: Text detected (either unbordered or inside a larger card/panel/terminal).
	if hasPhrase || hasLine {
		if !expandParent {
			if hasPhrase {
				return makeTextTarget(region, scale, TargetTextPhrase, phraseRect, 0.90)
			}
			return makeTextTarget(region, scale, TargetTextLine, lineRect, 0.88)
		}

		// ExpandParent == true: step up from Phrase -> distinct Line -> enclosing Control/Container.
		if hasPhrase && hasDistinctLine {
			return makeTextTarget(region, scale, TargetTextLine, lineRect, 0.90)
		}
		if innerCtrl != nil {
			return makeBoxTarget(region, scale, *innerCtrl)
		}
		if outerContainer != nil {
			return makeBoxTarget(region, scale, *outerContainer)
		}
		if hasLine {
			return makeTextTarget(region, scale, TargetTextLine, lineRect, 0.88)
		}
		return makeTextTarget(region, scale, TargetTextPhrase, phraseRect, 0.86)
	}

	// Case 3: No text under cursor, inside a box / card / container.
	if expandParent && outerContainer != nil {
		return makeBoxTarget(region, scale, *outerContainer)
	}
	if innerCtrl != nil {
		return makeBoxTarget(region, scale, *innerCtrl)
	}
	if outerContainer != nil {
		return makeBoxTarget(region, scale, *outerContainer)
	}

	return Target{}
}

func makeBoxTarget(region image.Rectangle, scale float32, c boxCandidate) Target {
	tight := c.rect.Intersect(region)
	if tight.Empty() {
		return Target{}
	}
	pad := max(1, roundPx(2, scale))
	rect := image.Rect(tight.Min.X-pad, tight.Min.Y-pad, tight.Max.X+pad, tight.Max.Y+pad).Intersect(region)
	radius := float32(0)
	if c.cornerRadius > 1 {
		maxR := float32(min(rect.Dx(), rect.Dy())) * 0.5
		radius = min(c.cornerRadius+2.0*scale, maxR)
	}
	return Target{
		Valid:        true,
		Kind:         c.kind,
		TightRect:    tight,
		Rect:         rect,
		CornerRadius: radius,
		Confidence:   clampF(c.score, 0.5, 1.0),
	}
}

func makeTextTarget(region image.Rectangle, scale float32, kind TargetKind, tight image.Rectangle, conf float32) Target {
	tight = tight.Intersect(region)
	if tight.Empty() {
		return Target{}
	}
	padX := roundPx(5, scale)
	padY := roundPx(3, scale)
	rect := image.Rect(tight.Min.X-padX, tight.Min.Y-padY, tight.Max.X+padX, tight.Max.Y+padY).Intersect(region)
	maxR := float32(min(rect.Dx(), rect.Dy())) * 0.5
	radius := min(5.0*scale, maxR)
	return Target{
		Valid:        true,
		Kind:         kind,
		TightRect:    tight,
		Rect:         rect,
		CornerRadius: radius,
		Confidence:   conf,
	}
}

func sortBoxesByArea(boxes []boxCandidate) {
	slices.SortFunc(boxes, func(a, b boxCandidate) int {
		areaA := int64(a.rect.Dx()) * int64(a.rect.Dy())
		areaB := int64(b.rect.Dx()) * int64(b.rect.Dy())
		if areaA < areaB {
			return -1
		}
		if areaA > areaB {
			return 1
		}
		if a.score > b.score {
			return -1
		}
		if a.score < b.score {
			return 1
		}
		return 0
	})
}

func boxContainsWithMargin(outer, inner image.Rectangle, margin int) bool {
	return outer.Min.X <= inner.Min.X+margin &&
		outer.Min.Y <= inner.Min.Y+margin &&
		outer.Max.X >= inner.Max.X-margin &&
		outer.Max.Y >= inner.Max.Y-margin
}

func hasNearDuplicateBox(boxes []boxCandidate, rc image.Rectangle, tol int) bool {
	for _, b := range boxes {
		if absInt(b.rect.Min.X-rc.Min.X) <= tol &&
			absInt(b.rect.Min.Y-rc.Min.Y) <= tol &&
			absInt(b.rect.Max.X-rc.Max.X) <= tol &&
			absInt(b.rect.Max.Y-rc.Max.Y) <= tol {
			return true
		}
	}
	return false
}

func pointInRectF(x, y float32, rc image.Rectangle) bool {
	return x >= float32(rc.Min.X) && x < float32(rc.Max.X) &&
		y >= float32(rc.Min.Y) && y < float32(rc.Max.Y)
}

func distPointToRectF(x, y float32, rc image.Rectangle) float32 {
	cx := clampF(x, float32(rc.Min.X), float32(rc.Max.X))
	cy := clampF(y, float32(rc.Min.Y), float32(rc.Max.Y))
	return float32(math.Hypot(float64(x-cx), float64(y-cy)))
}

func roundPx(base, scale float32) int {
	return int(math.Round(float64(base * scale)))
}

func absInt(v int) int {
	if v < 0 {
		return -v
	}
	return v
}

func clampInt(v, lo, hi int) int {
	if hi < lo {
		return lo
	}
	return min(hi, max(lo, v))
}

func clampF(v, lo, hi float32) float32 {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}
