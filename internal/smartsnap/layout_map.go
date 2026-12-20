package smartsnap

import (
	"image"
	"math"
	"sort"
)

// layoutBlockKind classifies the semantic level of a pre-segmented layout/content block.
type layoutBlockKind uint8

const (
	blockPanel     layoutBlockKind = iota // Macro layout panel (sidebar, main content pane)
	blockCard                             // Distinct elevated/bordered card, message bubble, composer box
	blockSection                          // Heading + indented bullets or cohesive multi-item list
	blockParagraph                        // Multi-line or substantial standalone text paragraph
)

type layoutBlock struct {
	kind         layoutBlockKind
	rect         image.Rectangle
	cornerRadius float32
	area         int
}

// LayoutMap is a lightweight, image-free cache of semantic layout and content blocks
// (panels, cards, sections/lists, and substantial paragraphs) precomputed once for a
// capture/selection region so cursor hover queries run in microseconds without flicker.
type LayoutMap struct {
	region image.Rectangle
	scale  float32
	blocks []layoutBlock
}

var sqrtColorLUT [256]float32

func init() {
	for i := range 256 {
		sqrtColorLUT[i] = float32(math.Sqrt(float64(i)/255.0) * 255.0)
	}
}

type layoutPCol struct {
	r, g, b    float32 // raw sRGB [0..255]
	lr, lg, lb float32 // gamma-lifted dark contrast [0..255]
}

func makeLayoutPCol(r, g, b uint8) layoutPCol {
	return layoutPCol{
		r: float32(r), g: float32(g), b: float32(b),
		lr: sqrtColorLUT[r], lg: sqrtColorLUT[g], lb: sqrtColorLUT[b],
	}
}

// layoutDistSq returns the stronger of raw sRGB distance² and dark-lifted distance²
// so subtle light-mode cards (#FFFFFF on #F1F5F9) AND subtle dark-mode cards
// (RGB(12,12,14) on RGB(7,7,8)) both register crisp, balanced perceptual contrast.
func layoutDistSq(a, b layoutPCol) float32 {
	dr, dg, db := a.r-b.r, a.g-b.g, a.b-b.b
	rawSq := dr*dr + dg*dg + db*db
	dlr, dlg, dlb := a.lr-b.lr, a.lg-b.lg, a.lb-b.lb
	liftSq := dlr*dlr + dlg*dlg + dlb*dlb
	if liftSq > rawSq {
		return liftSq
	}
	return rawSq
}

type layoutPImg struct {
	region image.Rectangle
	w, h   int
	px     []layoutPCol
}

func buildLayoutPImg(img *image.RGBA, region image.Rectangle) *layoutPImg {
	w, h := region.Dx(), region.Dy()
	px := make([]layoutPCol, w*h)
	bMinX, bMinY := img.Bounds().Min.X, img.Bounds().Min.Y
	pix, stride := img.Pix, img.Stride
	for y := range h {
		srow := (region.Min.Y + y - bMinY) * stride
		drow := y * w
		for x := range w {
			o := srow + (region.Min.X+x-bMinX)*4
			px[drow+x] = makeLayoutPCol(pix[o], pix[o+1], pix[o+2])
		}
	}
	return &layoutPImg{region: region, w: w, h: h, px: px}
}

func (p *layoutPImg) atLocal(lx, ly int) layoutPCol {
	return p.px[ly*p.w+lx]
}

// BuildLayoutMap segments img within region into a cached semantic block tree
// (macro panels, surface-distinct cards, heading+bullet sections/lists, and substantial
// paragraphs), filtering out small single-line clutter to minimize visual noise.
// The returned LayoutMap retains no reference to img.
func BuildLayoutMap(img *image.RGBA, region image.Rectangle, scale float32, uiaRects []image.Rectangle) *LayoutMap {
	scale = normalizeScale(scale)
	reg, ok := validRegion(img, region)
	if !ok || reg.Dx() < 48 || reg.Dy() < 32 {
		return &LayoutMap{region: reg, scale: scale}
	}

	pi := buildLayoutPImg(img, reg)
	panels := detectMacroPanels(pi, scale)
	if len(panels) == 0 {
		panels = []image.Rectangle{image.Rect(0, 0, pi.w, pi.h)}
	}

	var blocks []layoutBlock
	for _, pnlLocal := range panels {
		pnlGlobal := pnlLocal.Add(reg.Min)
		if float32(pnlLocal.Dx())/scale >= 80 && float32(pnlLocal.Dy())/scale >= 48 {
			blocks = append(blocks, layoutBlock{
				kind: blockPanel,
				rect: pnlGlobal,
				area: pnlGlobal.Dx() * pnlGlobal.Dy(),
			})
		}

		cardsLocal := detectSurfaceCardsInPanel(pi, pnlLocal, scale)
		for _, cr := range cardsLocal {
			cg := cr.Add(reg.Min)
			crRad := estimateCornerRadius(img, reg, cg, scale)
			blocks = append(blocks, layoutBlock{
				kind:         blockCard,
				rect:         cg,
				cornerRadius: crRad,
				area:         cg.Dx() * cg.Dy(),
			})
		}

		textBlocksLocal := detectTextBlocksInPanel(pi, pnlLocal, cardsLocal, scale)
		for _, tb := range textBlocksLocal {
			tg := tb.rect.Add(reg.Min)
			blocks = append(blocks, layoutBlock{
				kind:         tb.kind,
				rect:         tg,
				cornerRadius: 6 * scale,
				area:         tg.Dx() * tg.Dy(),
			})
		}
	}

	// Fuse optional native UIA layout containers that pass card size gating and aren't duplicates.
	for _, ur := range uiaRects {
		r := ur.Intersect(reg)
		if !isLayoutCardRect(r, scale) {
			continue
		}
		if r.Dx()*r.Dy() > reg.Dx()*reg.Dy()*85/100 {
			continue
		}
		dup := false
		for _, b := range blocks {
			if rectIoU(b.rect, r) > 0.78 {
				dup = true
				break
			}
		}
		if !dup {
			blocks = append(blocks, layoutBlock{
				kind:         blockCard,
				rect:         r,
				cornerRadius: estimateCornerRadius(img, reg, r, scale),
				area:         r.Dx() * r.Dy(),
			})
		}
	}

	// Sort smallest area first so innermost semantic block wins on default query.
	sort.Slice(blocks, func(i, j int) bool {
		if blocks[i].area != blocks[j].area {
			return blocks[i].area < blocks[j].area
		}
		return blocks[i].kind > blocks[j].kind
	})

	return &LayoutMap{
		region: reg,
		scale:  scale,
		blocks: blocks,
	}
}

// Region returns the image rectangle this LayoutMap was built for.
func (m *LayoutMap) Region() image.Rectangle {
	if m == nil {
		return image.Rectangle{}
	}
	return m.region
}

// Query finds the best semantic block containing (px, py).
//   - Default (expandParent == false): returns the innermost card, section/list, or paragraph;
//     in blank margins outside content blocks, returns a distinct sub-panel (< 55% of region)
//     such as a sidebar, while staying quiet on huge full-viewport margins.
//   - expandParent == true (Alt): steps up to the next enclosing card or macro panel.
func (m *LayoutMap) Query(px, py int, expandParent bool) Target {
	if m == nil || len(m.blocks) == 0 {
		return Target{}
	}
	pt := image.Pt(px, py)
	if !pt.In(m.region) {
		return Target{}
	}

	regArea := max(1, m.region.Dx()*m.region.Dy())
	var contentHits []layoutBlock
	var panelHits []layoutBlock
	for _, b := range m.blocks {
		if !pt.In(b.rect) {
			continue
		}
		if b.kind == blockPanel {
			panelHits = append(panelHits, b)
		} else {
			contentHits = append(contentHits, b)
		}
	}

	if len(contentHits) > 0 {
		chosen := contentHits[0]
		if expandParent {
			// Try stepping up to a meaningfully larger enclosing content block first, then panel.
			foundParent := false
			for i := 1; i < len(contentHits); i++ {
				if contentHits[i].area > chosen.area*3/2 && boxContainsWithMargin(contentHits[i].rect, chosen.rect, roundPx(4, m.scale)) {
					chosen = contentHits[i]
					foundParent = true
					break
				}
			}
			if !foundParent && len(panelHits) > 0 {
				chosen = panelHits[0]
			}
		}
		return m.blockToTarget(chosen)
	}

	// No content block hit: allow distinct sub-panels (like sidebars), or macro panel when Alt is held.
	for _, pnl := range panelHits {
		if expandParent || pnl.area*100 < regArea*55 {
			return m.blockToTarget(pnl)
		}
	}
	return Target{}
}

// QueryWithHysteresis queries the block at (px, py) while keeping prev steady when
// the cursor briefly slips into a small inter-block whitespace margin (<= marginPx)
// without entering another content block.
func (m *LayoutMap) QueryWithHysteresis(px, py int, expandParent bool, prev Target) Target {
	direct := m.Query(px, py, expandParent)
	if direct.Valid {
		return direct
	}
	if !prev.Valid || m == nil {
		return Target{}
	}
	margin := max(6, roundPx(8, m.scale))
	expanded := image.Rect(
		prev.Rect.Min.X-margin,
		prev.Rect.Min.Y-margin,
		prev.Rect.Max.X+margin,
		prev.Rect.Max.Y+margin,
	).Intersect(m.region)
	if image.Pt(px, py).In(expanded) {
		return prev
	}
	return Target{}
}

func (m *LayoutMap) blockToTarget(b layoutBlock) Target {
	r := b.rect.Intersect(m.region)
	if r.Empty() {
		return Target{}
	}
	return Target{
		Valid:        true,
		Kind:         TargetContainer,
		TightRect:    r,
		Rect:         r,
		CornerRadius: b.cornerRadius,
		Confidence:   0.92,
	}
}

func isLayoutCardRect(r image.Rectangle, scale float32) bool {
	wDip := float32(r.Dx()) / scale
	hDip := float32(r.Dy()) / scale
	if wDip >= 88 && hDip >= 36 && wDip*hDip >= 6500 {
		return true
	}
	if wDip >= 260 && hDip >= 34 {
		return true
	}
	return false
}

// ---------- Layer 1: Macro Structural Panels & Elevated Surface Cards ----------

func detectMacroPanels(p *layoutPImg, scale float32) []image.Rectangle {
	w, h := p.w, p.h
	const edgeThreshSq float32 = 100.0 // perceptual dist >= 10

	padX := max(24, roundPx(24, scale))
	padY := max(16, roundPx(16, scale))
	stepOff := max(2, roundPx(2, scale))
	sampleStepY := max(1, h/260)
	sampleStepX := max(1, w/260)

	var vSplits []int
	for x := padX; x < w-padX; x++ {
		hits, total := 0, 0
		firstHit, lastHit := -1, -1
		for y := 4; y < h-4; y += sampleStepY {
			total++
			cL := p.atLocal(x-stepOff, y)
			cM := p.atLocal(x, y)
			cR := p.atLocal(x+stepOff, y)
			if layoutDistSq(cL, cR) >= edgeThreshSq || (layoutDistSq(cM, cL) >= edgeThreshSq && layoutDistSq(cM, cR) >= edgeThreshSq) {
				hits++
				if firstHit < 0 {
					firstHit = y
				}
				lastHit = y
			}
		}
		// True macro vertical divider spans >= 78% of viewport height and anchors near both top & bottom
		// (so wide floating cards never get mistaken for full-span layout splits).
		if total > 0 && float32(hits)/float32(total) >= 0.78 && firstHit >= 0 && firstHit <= h/10 && lastHit >= h-1-h/10 {
			vSplits = append(vSplits, x)
		}
	}
	vLines := mergeSplitClusters(vSplits, max(6, roundPx(6, scale)))

	var hSplits []int
	for y := padY; y < h-padY; y++ {
		hits, total := 0, 0
		firstHit, lastHit := -1, -1
		for x := 4; x < w-4; x += sampleStepX {
			total++
			cT := p.atLocal(x, y-stepOff)
			cM := p.atLocal(x, y)
			cB := p.atLocal(x, y+stepOff)
			if layoutDistSq(cT, cB) >= edgeThreshSq || (layoutDistSq(cM, cT) >= edgeThreshSq && layoutDistSq(cM, cB) >= edgeThreshSq) {
				hits++
				if firstHit < 0 {
					firstHit = x
				}
				lastHit = x
			}
		}
		if total > 0 && float32(hits)/float32(total) >= 0.78 && firstHit >= 0 && firstHit <= w/10 && lastHit >= w-1-w/10 {
			hSplits = append(hSplits, y)
		}
	}
	hLines := mergeSplitClusters(hSplits, max(6, roundPx(6, scale)))

	// Keep at most 4 strongest split lines per axis so repeating striped tables/bars never shatter layout.
	if len(vLines) > 4 {
		vLines = nil
	}
	if len(hLines) > 4 {
		hLines = nil
	}

	xs := make([]int, 0, len(vLines)+2)
	xs = append(xs, 0)
	xs = append(xs, vLines...)
	xs = append(xs, w)

	ys := make([]int, 0, len(hLines)+2)
	ys = append(ys, 0)
	ys = append(ys, hLines...)
	ys = append(ys, h)

	minW := roundPx(64, scale)
	minH := roundPx(24, scale)
	var panels []image.Rectangle
	for yi := range len(ys) - 1 {
		for xi := range len(xs) - 1 {
			r := image.Rect(xs[xi], ys[yi], xs[xi+1], ys[yi+1])
			if r.Dx() >= minW && r.Dy() >= minH {
				panels = append(panels, r)
			}
		}
	}
	return panels
}

func detectSurfaceCardsInPanel(p *layoutPImg, panel image.Rectangle, scale float32) []image.Rectangle {
	w, h := panel.Dx(), panel.Dy()
	if w < roundPx(80, scale) || h < roundPx(34, scale) {
		return nil
	}
	bg := dominantLayoutColor(p, panel)

	const bgDistMinSq float32 = 144.0     // perceptual dist >= 12
	const localSmoothMaxSq float32 = 64.0 // smooth interior <= 8

	step := max(2, roundPx(2, scale))
	dw := (w + step - 1) / step
	dh := (h + step - 1) / step
	grid := make([]uint8, dw*dh)

	hOff := max(2, roundPx(2, scale))
	vOff := max(1, roundPx(1, scale))
	marginX := max(hOff, max(3, roundPx(3, scale)))
	marginTop := max(vOff, 1)
	marginBot := max(vOff, max(3, roundPx(3, scale)))

	for y := marginTop; y < h-marginBot; y++ {
		gy := panel.Min.Y + y
		rowCell := (y / step) * dw
		for x := marginX; x < w-marginX; x++ {
			gx := panel.Min.X + x
			c := p.atLocal(gx, gy)
			if layoutDistSq(c, bg) < bgDistMinSq {
				continue
			}
			if layoutDistSq(c, p.atLocal(gx-hOff, gy)) < localSmoothMaxSq &&
				layoutDistSq(c, p.atLocal(gx+hOff, gy)) < localSmoothMaxSq &&
				layoutDistSq(c, p.atLocal(gx, gy-vOff)) < localSmoothMaxSq &&
				layoutDistSq(c, p.atLocal(gx, gy+vOff)) < localSmoothMaxSq {
				grid[rowCell+x/step] = 1
			}
		}
	}

	// Anisotropic closing: bridge horizontal character runs inside cards while keeping
	// vertical reach tight (ry=1) so cards near panel borders never fuse with window chrome.
	closed := morphDilateXY(grid, dw, dh, 3, 1)
	closed = morphErodeXY(closed, dw, dh, 2, 1)

	vis := make([]bool, dw*dh)
	qx := make([]int, 0, 1024)
	qy := make([]int, 0, 1024)
	var cards []image.Rectangle

	for sy := range dh {
		for sx := range dw {
			idx := sy*dw + sx
			if closed[idx] == 0 || vis[idx] {
				continue
			}
			vis[idx] = true
			qx = append(qx[:0], sx)
			qy = append(qy[:0], sy)
			minX, maxX, minY, maxY := sx, sx, sy, sy
			area := 0
			for head := 0; head < len(qx); head++ {
				cx, cy := qx[head], qy[head]
				area++
				if cx < minX {
					minX = cx
				}
				if cx > maxX {
					maxX = cx
				}
				if cy < minY {
					minY = cy
				}
				if cy > maxY {
					maxY = cy
				}
				for _, d := range [4][2]int{{-1, 0}, {1, 0}, {0, -1}, {0, 1}} {
					nx, ny := cx+d[0], cy+d[1]
					if nx >= 0 && nx < dw && ny >= 0 && ny < dh {
						ni := ny*dw + nx
						if closed[ni] != 0 && !vis[ni] {
							vis[ni] = true
							qx = append(qx, nx)
							qy = append(qy, ny)
						}
					}
				}
			}

			boxArea := (maxX - minX + 1) * (maxY - minY + 1)
			fillRatio := float32(area) / float32(max(1, boxArea))
			if fillRatio < 0.56 {
				continue
			}
			r := image.Rect(
				panel.Min.X+minX*step,
				panel.Min.Y+minY*step,
				min(panel.Max.X, panel.Min.X+(maxX+1)*step),
				min(panel.Max.Y, panel.Min.Y+(maxY+1)*step),
			)
			if r.Dx() > w-roundPx(8, scale) && r.Dy() > h-roundPx(8, scale) {
				continue
			}
			r = refineSurfaceCardRect(p, panel, r, bg, scale)
			if !isLayoutCardRect(r, scale) {
				continue
			}
			cards = append(cards, r)
		}
	}
	return cards
}

func refineSurfaceCardRect(p *layoutPImg, panel, r image.Rectangle, bg layoutPCol, scale float32) image.Rectangle {
	cardCol := dominantLayoutColor(p, r)
	if layoutDistSq(cardCol, bg) < 64.0 {
		return r
	}
	const cardEdgeSq float32 = 49.0 // dist >= 7 from panel bg
	isCardPx := func(x, y int) bool {
		return layoutDistSq(p.atLocal(x, y), bg) >= cardEdgeSq
	}
	maxStep := max(6, roundPx(8, scale))
	insetV := max(4, roundPx(5, scale))
	insetH := max(6, roundPx(8, scale))

	for range maxStep {
		if r.Min.X > panel.Min.X && layoutEdgeCov(isCardPx, false, r.Min.X-1, r.Min.Y+insetV, r.Max.Y-insetV) >= 0.60 {
			r.Min.X--
		} else {
			break
		}
	}
	for range maxStep {
		if r.Min.X+16 < r.Max.X && layoutEdgeCov(isCardPx, false, r.Min.X, r.Min.Y+insetV, r.Max.Y-insetV) < 0.50 {
			r.Min.X++
		} else {
			break
		}
	}
	for range maxStep {
		if r.Max.X < panel.Max.X && layoutEdgeCov(isCardPx, false, r.Max.X, r.Min.Y+insetV, r.Max.Y-insetV) >= 0.60 {
			r.Max.X++
		} else {
			break
		}
	}
	for range maxStep {
		if r.Max.X-16 > r.Min.X && layoutEdgeCov(isCardPx, false, r.Max.X-1, r.Min.Y+insetV, r.Max.Y-insetV) < 0.50 {
			r.Max.X--
		} else {
			break
		}
	}
	for range maxStep {
		if r.Min.Y > panel.Min.Y && layoutEdgeCov(isCardPx, true, r.Min.Y-1, r.Min.X+insetH, r.Max.X-insetH) >= 0.60 {
			r.Min.Y--
		} else {
			break
		}
	}
	for range maxStep {
		if r.Min.Y+12 < r.Max.Y && layoutEdgeCov(isCardPx, true, r.Min.Y, r.Min.X+insetH, r.Max.X-insetH) < 0.50 {
			r.Min.Y++
		} else {
			break
		}
	}
	for range maxStep {
		if r.Max.Y < panel.Max.Y && layoutEdgeCov(isCardPx, true, r.Max.Y, r.Min.X+insetH, r.Max.X-insetH) >= 0.60 {
			r.Max.Y++
		} else {
			break
		}
	}
	for range maxStep {
		if r.Max.Y-12 > r.Min.Y && layoutEdgeCov(isCardPx, true, r.Max.Y-1, r.Min.X+insetH, r.Max.X-insetH) < 0.50 {
			r.Max.Y--
		} else {
			break
		}
	}
	return r
}

func layoutEdgeCov(pred func(x, y int) bool, horizontal bool, fixed, a, b int) float32 {
	if b <= a {
		return 0
	}
	step := max(1, (b-a)/32)
	hits, total := 0, 0
	for u := a; u < b; u += step {
		total++
		if horizontal {
			if pred(u, fixed) {
				hits++
			}
		} else {
			if pred(fixed, u) {
				hits++
			}
		}
	}
	return float32(hits) / float32(max(1, total))
}

// ---------- Layer 2: Paragraph & Section Block Detection ----------

type segmentedLine struct {
	rect     image.Rectangle
	isBullet bool
}

type localTextBlock struct {
	kind layoutBlockKind
	rect image.Rectangle
}

func detectTextBlocksInPanel(p *layoutPImg, panel image.Rectangle, cards []image.Rectangle, scale float32) []localTextBlock {
	w, h := panel.Dx(), panel.Dy()
	// Skip thin titlebar / header strips to avoid snapping small chrome labels.
	if float32(w)/scale < 80 || float32(h)/scale < 56 {
		return nil
	}
	bg := dominantLayoutColor(p, panel)

	cardPad := max(2, roundPx(2, scale))
	inCard := func(x, y int) bool {
		for _, c := range cards {
			if x >= c.Min.X-cardPad && x < c.Max.X+cardPad && y >= c.Min.Y-cardPad && y < c.Max.Y+cardPad {
				return true
			}
		}
		return false
	}

	const inkThreshSq float32 = 784.0 // perceptual dist >= 28
	rowInk := make([]int, h)
	marginX := max(4, roundPx(4, scale))
	for y := range h {
		gy := panel.Min.Y + y
		cnt := 0
		for x := marginX; x < w-marginX; x++ {
			gx := panel.Min.X + x
			if inCard(gx, gy) {
				continue
			}
			if layoutDistSq(p.atLocal(gx, gy), bg) >= inkThreshSq {
				cnt++
			}
		}
		rowInk[y] = cnt
	}

	minBandH := max(5, roundPx(6, scale))
	maxBandH := max(36, roundPx(44, scale))
	minRowInk := max(4, roundPx(4, scale))

	var rawBands [][2]int
	inBand := false
	startY := 0
	for y := range h {
		active := rowInk[y] >= minRowInk
		if active && !inBand {
			inBand = true
			startY = y
		} else if !active && inBand {
			bh := y - startY
			if bh >= minBandH && bh <= maxBandH {
				rawBands = append(rawBands, [2]int{startY, y})
			} else if bh > maxBandH {
				rawBands = append(rawBands, splitTallInkBand(rowInk, startY, y, minBandH, maxBandH, scale)...)
			}
			inBand = false
		}
	}
	if inBand {
		bh := h - startY
		if bh >= minBandH && bh <= maxBandH {
			rawBands = append(rawBands, [2]int{startY, h})
		} else if bh > maxBandH {
			rawBands = append(rawBands, splitTallInkBand(rowInk, startY, h, minBandH, maxBandH, scale)...)
		}
	}

	type hRun struct{ x0, x1 int }
	bridgeGap := max(20, roundPx(24, scale))
	mergeNear := max(48, roundPx(60, scale))
	narrowPanel := float32(w)/scale < 260
	colInk := make([]int, w)
	var lines []segmentedLine

	for _, band := range rawBands {
		y0, y1 := band[0], band[1]
		clear(colInk)
		for y := y0; y < y1; y++ {
			gy := panel.Min.Y + y
			for x := marginX; x < w-marginX; x++ {
				gx := panel.Min.X + x
				if inCard(gx, gy) {
					continue
				}
				if layoutDistSq(p.atLocal(gx, gy), bg) >= inkThreshSq {
					colInk[x]++
				}
			}
		}
		var runs []hRun
		inR := false
		rx0, gap := 0, 0
		for x := marginX; x < w-marginX; x++ {
			if colInk[x] > 0 {
				if !inR {
					inR = true
					rx0 = x
				}
				gap = 0
			} else if inR {
				gap++
				if gap > bridgeGap {
					runs = append(runs, hRun{rx0, x - gap + 1})
					inR = false
				}
			}
		}
		if inR {
			runs = append(runs, hRun{rx0, w - marginX - gap})
		}

		var best *hRun
		for i := range runs {
			rw := runs[i].x1 - runs[i].x0
			minRW := roundPx(24, scale)
			if len(lines) > 0 {
				prev := lines[len(lines)-1].rect
				prevGap := (panel.Min.Y + y0) - prev.Max.Y
				if prevGap <= roundPx(10, scale) && absInt((panel.Min.X+runs[i].x0)-prev.Min.X) <= roundPx(22, scale) {
					minRW = roundPx(8, scale) // retain short wrapped tail lines (e.g. "字。")
				}
			}
			if rw < minRW {
				continue
			}
			if best == nil || rw > (best.x1-best.x0) {
				best = &runs[i]
			}
		}
		if best == nil {
			continue
		}

		x0, x1 := best.x0, best.x1
		for _, run := range runs {
			if run.x1-run.x0 < roundPx(8, scale) {
				continue
			}
			if (run.x0 >= x0-mergeNear && run.x1 <= x1+mergeNear) || (narrowPanel && run.x0 >= marginX && run.x1 <= w-marginX) {
				if run.x0 < x0 {
					x0 = run.x0
				}
				if run.x1 > x1 {
					x1 = run.x1
				}
			}
		}

		lr := image.Rect(panel.Min.X+x0, panel.Min.Y+y0, panel.Min.X+x1, panel.Min.Y+y1)
		// Detect bullet glyph at line start (small isolated dot followed by gap)
		isBullet := false
		dotEnd := -1
		dotLimit := min(x1, x0+roundPx(10, scale))
		for x := x0; x < dotLimit; x++ {
			if colInk[x] > 0 {
				dotEnd = x
			}
		}
		if dotEnd >= x0 && dotEnd-x0 <= roundPx(5, scale) {
			emptyAfter := 0
			gapLimit := min(x1, dotEnd+roundPx(12, scale))
			for x := dotEnd + 1; x < gapLimit; x++ {
				if colInk[x] == 0 {
					emptyAfter++
				} else {
					break
				}
			}
			if emptyAfter >= max(3, roundPx(4, scale)) {
				isBullet = true
			}
		}
		lines = append(lines, segmentedLine{rect: lr, isBullet: isBullet})
	}

	if len(lines) == 0 {
		return nil
	}

	heights := make([]int, len(lines))
	for i, l := range lines {
		heights[i] = l.rect.Dy()
	}
	sort.Ints(heights)
	medH := max(roundPx(8, scale), heights[len(heights)/2])

	// Base left margin (leftmost frequent line X)
	quant := max(4, roundPx(4, scale))
	leftBuckets := make(map[int]int, 16)
	for _, l := range lines {
		leftBuckets[(l.rect.Min.X/quant)*quant]++
	}
	baseLeft := math.MaxInt
	for b, cnt := range leftBuckets {
		if cnt >= 2 && b < baseLeft {
			baseLeft = b
		}
	}
	if baseLeft == math.MaxInt {
		baseLeft = lines[0].rect.Min.X
	}

	type para struct {
		lines      []segmentedLine
		rect       image.Rectangle
		leftX      int
		hasBullet  bool
		isIndented bool
	}

	indentThresh := roundPx(14, scale)
	sameLeftTol := roundPx(18, scale)
	var paras []para
	cur := para{lines: []segmentedLine{lines[0]}, rect: lines[0].rect, leftX: lines[0].rect.Min.X, hasBullet: lines[0].isBullet}
	for i := 1; i < len(lines); i++ {
		prev := lines[i-1]
		ln := lines[i]
		gap := ln.rect.Min.Y - prev.rect.Max.Y
		sameLeft := absInt(ln.rect.Min.X-cur.leftX) <= sameLeftTol
		samePara := gap <= int(float32(medH)*0.75) && !ln.isBullet && sameLeft
		if samePara {
			cur.lines = append(cur.lines, ln)
			cur.rect = cur.rect.Union(ln.rect)
		} else {
			cur.isIndented = cur.leftX >= baseLeft+indentThresh || cur.hasBullet
			paras = append(paras, cur)
			cur = para{lines: []segmentedLine{ln}, rect: ln.rect, leftX: ln.rect.Min.X, hasBullet: ln.isBullet}
		}
	}
	cur.isIndented = cur.leftX >= baseLeft+indentThresh || cur.hasBullet
	paras = append(paras, cur)

	var blocks []localTextBlock
	panelWDip := float32(w) / scale
	for i := 0; i < len(paras); {
		p0 := paras[i]
		// 1. Heading + indented bullet children -> cohesive Section Block
		if !p0.isIndented && i+1 < len(paras) && paras[i+1].isIndented {
			gapToFirst := paras[i+1].rect.Min.Y - p0.rect.Max.Y
			if gapToFirst <= int(float32(medH)*1.8) {
				secRect := p0.rect
				j := i + 1
				for j < len(paras) && paras[j].isIndented {
					g := paras[j].rect.Min.Y - paras[j-1].rect.Max.Y
					if g > int(float32(medH)*1.8) {
						break
					}
					secRect = secRect.Union(paras[j].rect)
					j++
				}
				blocks = append(blocks, localTextBlock{kind: blockSection, rect: secRect})
				i = j
				continue
			}
		}
		// 2. Narrow sidebar list of >= 3 uniform items -> cohesive List Block
		if narrowPanel && i+1 < len(paras) {
			listRect := p0.rect
			j := i + 1
			for j < len(paras) {
				g := paras[j].rect.Min.Y - paras[j-1].rect.Max.Y
				if g <= int(float32(medH)*1.7) && absInt(paras[j].leftX-p0.leftX) <= roundPx(10, scale) {
					listRect = listRect.Union(paras[j].rect)
					j++
				} else {
					break
				}
			}
			if j-i >= 3 {
				blocks = append(blocks, localTextBlock{kind: blockSection, rect: listRect})
				i = j
				continue
			}
		}
		// 3. Standalone paragraph: strict noise filtering ("宁缺毋滥")
		//    - Always keep multi-line paragraphs (>= 2 lines, >= 110x20 DIP).
		//    - Single-line paragraphs are kept ONLY if they are substantial full body sentences
		//      (>= 230 DIP wide inside a main content pane >= 320 DIP wide), filtering out
		//      small labels/icons like "Thought for 14s", "Automations", "Settings", "5m ago".
		pWDip := float32(p0.rect.Dx()) / scale
		pHDip := float32(p0.rect.Dy()) / scale
		keepPara := (len(p0.lines) >= 2 && pWDip >= 110 && pHDip >= 20) ||
			(len(p0.lines) == 1 && panelWDip >= 320 && pWDip >= 230 && pHDip >= 8)
		if keepPara {
			blocks = append(blocks, localTextBlock{kind: blockParagraph, rect: p0.rect})
		}
		i++
	}

	// Pad blocks cleanly while guaranteeing adjacent vertical siblings NEVER overlap.
	padX := max(6, roundPx(8, scale))
	basePadY := max(5, roundPx(6, scale))
	minPadY := max(2, roundPx(2, scale))
	for i := range blocks {
		padTop, padBot := basePadY, basePadY
		if i > 0 {
			gapAbove := blocks[i].rect.Min.Y - blocks[i-1].rect.Max.Y
			if gapAbove < basePadY*2+2 {
				padTop = max(minPadY, (gapAbove-2)/2)
			}
		}
		if i+1 < len(blocks) {
			gapBelow := blocks[i+1].rect.Min.Y - blocks[i].rect.Max.Y
			if gapBelow < basePadY*2+2 {
				padBot = max(minPadY, (gapBelow-2)/2)
			}
		}
		r := blocks[i].rect
		blocks[i].rect = image.Rect(r.Min.X-padX, r.Min.Y-padTop, r.Max.X+padX, r.Max.Y+padBot).Intersect(panel)
	}
	return blocks
}

func splitTallInkBand(rowInk []int, y0, y1, minBandH, maxBandH int, scale float32) [][2]int {
	minV := rowInk[y0]
	for y := y0 + 1; y < y1; y++ {
		if rowInk[y] < minV {
			minV = rowInk[y]
		}
	}
	cutThresh := minV + max(5, roundPx(6, scale))
	var out [][2]int
	inSub := false
	s := y0
	for y := y0; y < y1; y++ {
		act := rowInk[y] > cutThresh
		if act && !inSub {
			inSub = true
			s = y
		} else if !act && inSub {
			if y-s >= minBandH && y-s <= maxBandH {
				out = append(out, [2]int{s, y})
			}
			inSub = false
		}
	}
	if inSub && y1-s >= minBandH && y1-s <= maxBandH {
		out = append(out, [2]int{s, y1})
	}
	return out
}

func dominantLayoutColor(p *layoutPImg, r image.Rectangle) layoutPCol {
	type key struct{ r, g, b int }
	counts := make(map[key]int, 64)
	sums := make(map[key][6]float64, 64)
	stepX := max(1, r.Dx()/40)
	stepY := max(1, r.Dy()/40)
	bestK := key{}
	bestN := 0
	for y := r.Min.Y; y < r.Max.Y; y += stepY {
		for x := r.Min.X; x < r.Max.X; x += stepX {
			c := p.atLocal(x, y)
			k := key{int(c.lr) / 6, int(c.lg) / 6, int(c.lb) / 6}
			counts[k]++
			s := sums[k]
			s[0] += float64(c.r)
			s[1] += float64(c.g)
			s[2] += float64(c.b)
			s[3] += float64(c.lr)
			s[4] += float64(c.lg)
			s[5] += float64(c.lb)
			sums[k] = s
			if counts[k] > bestN {
				bestN = counts[k]
				bestK = k
			}
		}
	}
	if bestN == 0 {
		return layoutPCol{}
	}
	s := sums[bestK]
	n := float64(bestN)
	return layoutPCol{
		r: float32(s[0] / n), g: float32(s[1] / n), b: float32(s[2] / n),
		lr: float32(s[3] / n), lg: float32(s[4] / n), lb: float32(s[5] / n),
	}
}

func mergeSplitClusters(vals []int, maxGap int) []int {
	if len(vals) == 0 {
		return nil
	}
	sort.Ints(vals)
	var out []int
	start, prev := vals[0], vals[0]
	for i := 1; i < len(vals); i++ {
		if vals[i]-prev <= maxGap {
			prev = vals[i]
		} else {
			out = append(out, (start+prev)/2)
			start, prev = vals[i], vals[i]
		}
	}
	out = append(out, (start+prev)/2)
	return out
}

func morphDilateXY(src []uint8, w, h, rx, ry int) []uint8 {
	tmp := make([]uint8, w*h)
	for y := range h {
		row := y * w
		for x := range w {
			v := uint8(0)
			lo := max(0, x-rx)
			hi := min(w-1, x+rx)
			for nx := lo; nx <= hi; nx++ {
				if src[row+nx] != 0 {
					v = 1
					break
				}
			}
			tmp[row+x] = v
		}
	}
	dst := make([]uint8, w*h)
	for y := range h {
		lo := max(0, y-ry)
		hi := min(h-1, y+ry)
		row := y * w
		for x := range w {
			v := uint8(0)
			for ny := lo; ny <= hi; ny++ {
				if tmp[ny*w+x] != 0 {
					v = 1
					break
				}
			}
			dst[row+x] = v
		}
	}
	return dst
}

func morphErodeXY(src []uint8, w, h, rx, ry int) []uint8 {
	tmp := make([]uint8, w*h)
	for y := range h {
		row := y * w
		for x := range w {
			v := uint8(1)
			lo := x - rx
			hi := x + rx
			if lo < 0 || hi >= w {
				v = 0
			} else {
				for nx := lo; nx <= hi; nx++ {
					if src[row+nx] == 0 {
						v = 0
						break
					}
				}
			}
			tmp[row+x] = v
		}
	}
	dst := make([]uint8, w*h)
	for y := range h {
		lo := y - ry
		hi := y + ry
		row := y * w
		if lo < 0 || hi >= h {
			continue
		}
		for x := range w {
			v := uint8(1)
			for ny := lo; ny <= hi; ny++ {
				if tmp[ny*w+x] == 0 {
					v = 0
					break
				}
			}
			dst[row+x] = v
		}
	}
	return dst
}

func rectIoU(a, b image.Rectangle) float32 {
	inter := a.Intersect(b)
	if inter.Empty() {
		return 0
	}
	ia := inter.Dx() * inter.Dy()
	ua := a.Dx()*a.Dy() + b.Dx()*b.Dy() - ia
	if ua <= 0 {
		return 0
	}
	return float32(ia) / float32(ua)
}
