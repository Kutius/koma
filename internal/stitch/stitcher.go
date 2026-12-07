package stitch

import (
	"image"
	"math"
)

// DefaultMaxHeight caps stitched captures below D3D11's 16,384px max texture dimension.
const DefaultMaxHeight = 16000

// FeedStatus reports the outcome of feeding a newly captured frame into Stitcher.
type FeedStatus int

const (
	StatusInit FeedStatus = iota
	StatusStitched
	StatusUnchanged
	StatusScrolledUp
	StatusTooFast
	StatusMaxHeight
)

// FeedResult summarizes one incremental frame stitching attempt.
type FeedResult struct {
	Status      FeedStatus
	ShiftY      int
	TotalHeight int
	Confidence  float64
}

const sigCols = 64

type rowSig struct {
	rgb    [sigCols * 3]uint8
	energy uint32
}

type shiftCand struct {
	dy      int
	err     float64
	texRows int
}

// Stitcher incrementally stitches vertical scrolling screenshots with sticky header/footer/sidebar
// resilience, dark-mode texture adaptation, momentum-guided search, and zero-copy buffer growth.
type Stitcher struct {
	width, frameH, stride, maxHeight int
	body                             []byte
	bodyH                            int
	footer                           []byte
	footerH                          int
	prevFrame                        *image.RGBA
	prevSigs, currSigs               []rowSig
	xs                               [sigCols]int
	x0, x1                           int
	framesAccepted                   int
	totalShift, lastShiftY           int
}

// New creates a new Stitcher initialized with firstFrame.
func New(firstFrame *image.RGBA, maxHeight int) *Stitcher {
	if maxHeight <= 0 {
		maxHeight = DefaultMaxHeight
	}
	s := &Stitcher{maxHeight: maxHeight}
	if firstFrame != nil {
		s.Reset(firstFrame)
	}
	return s
}

// Reset reinitializes the stitcher with firstFrame as the starting canvas.
func (s *Stitcher) Reset(firstFrame *image.RGBA) {
	if firstFrame == nil {
		return
	}
	b := firstFrame.Bounds()
	w, h := b.Dx(), b.Dy()
	if w < 16 || h < 16 {
		return
	}
	s.width, s.frameH, s.stride = w, h, w*4
	if s.maxHeight < h {
		s.maxHeight = max(h, DefaultMaxHeight)
	}

	s.x0 = min(2, w/8)
	s.x1 = max(s.x0+12, w-min(24, max(4, w/12)))
	span := max(1, s.x1-s.x0)
	for i := range sigCols {
		s.xs[i] = s.x0 + (i*span)/sigCols
	}

	initCapH := min(s.maxHeight, max(h*4, h+1024))
	s.body = make([]byte, h*s.stride, initCapH*s.stride)
	copyRectBytes(s.body, s.stride, firstFrame, 0, h)
	s.bodyH = h
	s.footer, s.footerH = s.footer[:0], 0

	s.prevFrame = image.NewRGBA(image.Rect(0, 0, w, h))
	copyRectBytes(s.prevFrame.Pix, s.prevFrame.Stride, firstFrame, 0, h)

	s.prevSigs, s.currSigs = make([]rowSig, h), make([]rowSig, h)
	s.computeSigs(s.prevFrame, s.prevSigs)
	s.framesAccepted, s.totalShift, s.lastShiftY = 1, 0, 0
}

// Release frees all retained pixel buffers so GC can reclaim memory immediately.
func (s *Stitcher) Release() {
	s.body, s.footer = nil, nil
	s.bodyH, s.footerH = 0, 0
	s.prevFrame = nil
	s.prevSigs, s.currSigs = nil, nil
	s.framesAccepted, s.lastShiftY = 0, 0
}

func (s *Stitcher) Width() int          { return s.width }
func (s *Stitcher) TotalHeight() int    { return s.bodyH + s.footerH }
func (s *Stitcher) FramesAccepted() int { return s.framesAccepted }

// Feed analyzes currFrame relative to the last accepted frame and stitches newly revealed content.
func (s *Stitcher) Feed(currFrame *image.RGBA) FeedResult {
	if currFrame == nil {
		return FeedResult{Status: StatusUnchanged, TotalHeight: s.TotalHeight()}
	}
	if s.prevFrame == nil {
		s.Reset(currFrame)
		return FeedResult{Status: StatusInit, TotalHeight: s.TotalHeight(), Confidence: 1.0}
	}
	if b := currFrame.Bounds(); b.Dx() != s.width || b.Dy() != s.frameH {
		return FeedResult{Status: StatusUnchanged, TotalHeight: s.TotalHeight()}
	}
	if s.TotalHeight() >= s.maxHeight {
		return FeedResult{Status: StatusMaxHeight, TotalHeight: s.TotalHeight()}
	}

	s.computeSigs(currFrame, s.currSigs)
	if meanDiff, changedRatio := s.frameDiff(s.prevSigs, s.currSigs); meanDiff < 0.30 && changedRatio < 0.002 {
		return FeedResult{Status: StatusUnchanged, TotalHeight: s.TotalHeight()}
	}

	minTex := s.adaptiveTexThreshold()
	topY, botY, targetFooterH := s.resolveStickyWindow(0, sigCols, minTex)
	col0, col1, matchX0, matchX1 := s.detectActiveCols(topY, botY)
	activeMinTex := minTex
	if col0 > 0 || col1 < sigCols {
		activeMinTex = max(uint32(16), minTex*uint32(col1-col0)/sigCols)
		topY, botY, targetFooterH = s.resolveStickyWindow(col0, col1, activeMinTex)
	}

	dy, bestErr, secondErr, texRows, ok := s.findDownwardShift(currFrame, topY, botY, col0, col1, matchX0, matchX1, activeMinTex)
	if !ok {
		if s.detectUpwardScroll(currFrame, topY, botY, col0, col1, matchX0, matchX1, activeMinTex) {
			return FeedResult{Status: StatusScrolledUp, TotalHeight: s.TotalHeight()}
		}
		return FeedResult{Status: StatusTooFast, TotalHeight: s.TotalHeight()}
	}

	// Reconcile sticky footer band before appending newly revealed rows.
	if targetFooterH > s.footerH {
		if trim := targetFooterH - s.footerH; trim < s.bodyH {
			s.bodyH -= trim
		}
	} else if targetFooterH < s.footerH {
		release := s.footerH - targetFooterH
		s.ensureBodyCap(s.bodyH + release)
		copy(s.body[s.bodyH*s.stride:(s.bodyH+release)*s.stride], s.footer[:release*s.stride])
		s.bodyH += release
	}
	s.footerH = targetFooterH

	avail := s.maxHeight - s.TotalHeight()
	if avail <= 0 {
		return FeedResult{Status: StatusMaxHeight, TotalHeight: s.TotalHeight()}
	}
	clampedMax := dy > avail
	dy = min(dy, avail)

	scrollBot := s.frameH - s.footerH
	pad := min(4, max(0, ((scrollBot-topY)-dy)/4))
	if pad >= s.bodyH {
		pad = 0
	}
	srcStartRow := scrollBot - dy - pad
	if srcStartRow < 0 {
		pad += srcStartRow
		srcStartRow = 0
	}
	writeStartRow := s.bodyH - pad
	copyRows := scrollBot - srcStartRow
	if srcStartRow > 0 {
		copyRows = dy + pad
	}
	newBodyH := writeStartRow + copyRows
	s.ensureBodyCap(newBodyH)
	copyRectBytes(s.body[writeStartRow*s.stride:newBodyH*s.stride], s.stride, currFrame, srcStartRow, copyRows)
	s.bodyH = newBodyH

	if s.footerH > 0 {
		need := s.footerH * s.stride
		if cap(s.footer) < need {
			s.footer = make([]byte, need)
		} else {
			s.footer = s.footer[:need]
		}
		copyRectBytes(s.footer, s.stride, currFrame, s.frameH-s.footerH, s.footerH)
	}

	copyRectBytes(s.prevFrame.Pix, s.prevFrame.Stride, currFrame, 0, s.frameH)
	s.prevSigs, s.currSigs = s.currSigs, s.prevSigs
	s.framesAccepted++
	s.totalShift += dy
	s.lastShiftY = dy

	conf := 1.0
	if secondErr > 0 {
		conf = min(1.0, secondErr/(bestErr+1.0)/3.0)
	}
	if texRows == 0 {
		conf *= 0.5
	}
	st := StatusStitched
	if clampedMax || s.TotalHeight() >= s.maxHeight {
		st = StatusMaxHeight
	}
	return FeedResult{Status: st, ShiftY: dy, TotalHeight: s.TotalHeight(), Confidence: conf}
}

func (s *Stitcher) resolveStickyWindow(col0, col1 int, minTex uint32) (topY, botY, targetFooterH int) {
	stTop, stBot := s.detectStickyBandsRange(col0, col1, minTex)
	targetFooterH = s.footerH
	if s.framesAccepted == 1 && stBot >= 8 {
		targetFooterH = stBot
	} else if s.footerH > 0 && stBot < s.footerH {
		targetFooterH = stBot
	}
	minScrollH := max(48, s.frameH*35/100)
	topY, botY = stTop, s.frameH-max(targetFooterH, stBot)
	if botY-topY >= minScrollH {
		return topY, botY, targetFooterH
	}
	if stBot > s.frameH/3 {
		stBot, targetFooterH = 0, min(targetFooterH, 0)
	}
	if stTop > s.frameH/3 {
		stTop = 0
	}
	topY, botY = stTop, s.frameH-max(targetFooterH, stBot)
	if botY-topY < minScrollH {
		return 0, s.frameH, 0
	}
	return topY, botY, targetFooterH
}

func (s *Stitcher) adaptiveTexThreshold() uint32 {
	const defaultFloor, darkFloor uint32 = sigCols * 3, sigCols
	y0, y1 := s.frameH/5, s.frameH-s.frameH/5
	if y1-y0 < 16 {
		y0, y1 = 0, s.frameH
	}
	sampled, high := 0, 0
	for y := y0; y < y1; y += 4 {
		sampled++
		if s.currSigs[y].energy >= defaultFloor*2 {
			high++
		}
	}
	if sampled > 0 && high*10 < sampled {
		return darkFloor
	}
	return defaultFloor
}

// Compose returns a standalone *image.RGBA containing the complete stitched image.
func (s *Stitcher) Compose() *image.RGBA {
	totalH := s.TotalHeight()
	if s.width <= 0 || totalH <= 0 {
		return nil
	}
	out := image.NewRGBA(image.Rect(0, 0, s.width, totalH))
	bodyBytes := s.bodyH * s.stride
	copy(out.Pix[:bodyBytes], s.body[:bodyBytes])
	if s.footerH > 0 {
		copy(out.Pix[bodyBytes:], s.footer[:s.footerH*s.stride])
	}
	return out
}

// RenderPreview downscales the visible window of the stitched image directly into dst
// using 2x2 area supersampling without heap allocations.
func (s *Stitcher) RenderPreview(dst *image.RGBA, scrollFrac float32) (scaledTotalH, dstH int) {
	totalH := s.TotalHeight()
	if dst == nil || s.width <= 0 || totalH <= 0 {
		return 0, 0
	}
	dw, dh := dst.Bounds().Dx(), dst.Bounds().Dy()
	if dw <= 0 || dh <= 0 {
		return 0, 0
	}
	scale := float64(dw) / float64(s.width)
	scaledTotalH = max(1, int(math.Round(float64(totalH)*scale)))
	srcStartY := float64(min(float32(1), max(float32(0), scrollFrac))) * max(0.0, float64(totalH)-float64(dh)/scale)

	clear(dst.Pix)
	invScale := float64(s.width) / float64(dw)
	rowPtr := func(sy int) []byte {
		if sy < s.bodyH {
			return s.body[sy*s.stride : (sy+1)*s.stride]
		}
		if s.footerH <= 0 {
			return s.body[(s.bodyH-1)*s.stride : s.bodyH*s.stride]
		}
		fy := min(s.footerH-1, sy-s.bodyH)
		return s.footer[fy*s.stride : (fy+1)*s.stride]
	}

	for y := range min(dh, scaledTotalH) {
		r0 := rowPtr(min(totalH-1, int(srcStartY+(float64(y)+0.25)*invScale)))
		r1 := rowPtr(min(totalH-1, int(srcStartY+(float64(y)+0.75)*invScale)))
		dRow := dst.Pix[y*dst.Stride : y*dst.Stride+dw*4]
		for x := range dw {
			o0 := min(s.width-1, int((float64(x)+0.25)*invScale)) * 4
			o1 := min(s.width-1, int((float64(x)+0.75)*invScale)) * 4
			d := x * 4
			dRow[d+0] = uint8((uint32(r0[o0+0]) + uint32(r0[o1+0]) + uint32(r1[o0+0]) + uint32(r1[o1+0]) + 2) >> 2)
			dRow[d+1] = uint8((uint32(r0[o0+1]) + uint32(r0[o1+1]) + uint32(r1[o0+1]) + uint32(r1[o1+1]) + 2) >> 2)
			dRow[d+2] = uint8((uint32(r0[o0+2]) + uint32(r0[o1+2]) + uint32(r1[o0+2]) + uint32(r1[o1+2]) + 2) >> 2)
			dRow[d+3] = 255
		}
	}
	return scaledTotalH, dh
}

func (s *Stitcher) ensureBodyCap(needRows int) {
	needBytes := needRows * s.stride
	if len(s.body) >= needBytes {
		return
	}
	if cap(s.body) >= needBytes {
		s.body = s.body[:needBytes]
		return
	}
	newCapH := max(needRows, min(s.maxHeight, len(s.body)/s.stride*2))
	next := make([]byte, needBytes, newCapH*s.stride)
	copy(next, s.body[:s.bodyH*s.stride])
	s.body = next
}

func luma(r, g, b uint8) int { return (int(r)*77 + int(g)*150 + int(b)*29) >> 8 }

func (s *Stitcher) computeSigs(img *image.RGBA, out []rowSig) {
	pix, stride := img.Pix, img.Stride
	for y := range s.frameH {
		rowOff := y * stride
		sig := &out[y]
		for i := range sigCols {
			o := rowOff + s.xs[i]*4
			sig.rgb[i*3+0], sig.rgb[i*3+1], sig.rgb[i*3+2] = pix[o], pix[o+1], pix[o+2]
		}
		sig.energy = computeRowEnergy(&sig.rgb, 0, sigCols)
	}
}

func (s *Stitcher) frameDiff(a, b []rowSig) (float64, float64) {
	var totalDiff uint64
	var changed, samples int
	for y := 0; y < s.frameH; y += 2 {
		ar, br := &a[y].rgb, &b[y].rgb
		for i := 0; i < sigCols*3; i += 3 {
			d := absDiff8(ar[i], br[i]) + absDiff8(ar[i+1], br[i+1]) + absDiff8(ar[i+2], br[i+2])
			totalDiff += uint64(d)
			if d > 18 {
				changed++
			}
			samples++
		}
	}
	if samples == 0 {
		return 0, 0
	}
	return float64(totalDiff) / float64(samples*3), float64(changed) / float64(samples)
}

func sigRowDiffStatsRange(a, b *rowSig, col0, col1 int) (mad float64, maxColDiff uint32) {
	if col1 <= col0 {
		return 0, 0
	}
	var sum uint32
	ar, br := &a.rgb, &b.rgb
	for i := col0 * 3; i < col1*3; i += 3 {
		d := uint32(absDiff8(ar[i], br[i])) + uint32(absDiff8(ar[i+1], br[i+1])) + uint32(absDiff8(ar[i+2], br[i+2]))
		sum += d
		if d > maxColDiff {
			maxColDiff = d
		}
	}
	return float64(sum) / float64((col1-col0)*3), maxColDiff / 3
}

func sigRowEnergyRange(sig *rowSig, col0, col1 int) uint32 {
	if col0 <= 0 && col1 >= sigCols {
		return sig.energy
	}
	return computeRowEnergy(&sig.rgb, col0, col1)
}

func computeRowEnergy(rgb *[sigCols * 3]uint8, col0, col1 int) uint32 {
	if col1-col0 < 2 {
		return 0
	}
	var energy uint32
	prevL := luma(rgb[col0*3], rgb[col0*3+1], rgb[col0*3+2])
	for i := col0 + 1; i < col1; i++ {
		l := luma(rgb[i*3], rgb[i*3+1], rgb[i*3+2])
		energy += uint32(absInt(l - prevL))
		prevL = l
	}
	return energy
}

func (s *Stitcher) detectActiveCols(topY, botY int) (col0, col1, matchX0, matchX1 int) {
	col0, col1, matchX0, matchX1 = 0, sigCols, s.x0, s.x1
	if botY-topY < 32 {
		return
	}
	var colDiff [sigCols]uint64
	var colMinL, colMaxL [sigCols]uint8
	for i := range sigCols {
		colMinL[i] = 255
	}
	rows := 0
	for y := topY; y < botY; y += 2 {
		pr, cr := &s.prevSigs[y].rgb, &s.currSigs[y].rgb
		for i := range sigCols {
			o := i * 3
			colDiff[i] += uint64(absDiff8(pr[o], cr[o])) + uint64(absDiff8(pr[o+1], cr[o+1])) + uint64(absDiff8(pr[o+2], cr[o+2]))
			l := uint8(luma(pr[o], pr[o+1], pr[o+2]))
			colMinL[i], colMaxL[i] = min(colMinL[i], l), max(colMaxL[i], l)
		}
		rows++
	}
	if rows == 0 {
		return
	}
	denom := float64(rows * 3)
	scanSide := func(start, step, limit int) int {
		n, hasTex := 0, false
		for k := range limit {
			i := start + k*step
			if float64(colDiff[i])/denom > 1.6 {
				break
			}
			if colMaxL[i]-colMinL[i] >= 18 {
				hasTex = true
			}
			n = k + 1
		}
		if !hasTex || n < 4 {
			return 0
		}
		return n
	}
	left := scanSide(0, 1, sigCols)
	right := scanSide(sigCols-1, -1, sigCols-left)
	nc0, nc1 := left, sigCols-right
	if nc1-nc0 < sigCols*35/100 || (nc0 == 0 && nc1 == sigCols) {
		return
	}
	mx0, mx1 := s.x0, s.x1
	if nc0 > 0 {
		mx0 = s.xs[nc0]
	}
	if nc1 < sigCols {
		mx1 = min(s.x1, s.xs[nc1])
	}
	if mx1-mx0 < 24 {
		return
	}
	return nc0, nc1, mx0, mx1
}

func (s *Stitcher) detectStickyBandsRange(col0, col1 int, minTex uint32) (stickyTop, stickyBot int) {
	maxBand := s.frameH * 38 / 100
	if maxBand < 8 {
		return 0, 0
	}
	scanEdge := func(start, step int) int {
		ident, hasTex := 0, false
		for k := range maxBand {
			y := start + k*step
			mad, maxCol := sigRowDiffStatsRange(&s.prevSigs[y], &s.currSigs[y], col0, col1)
			if mad > 2.0 || maxCol > 18 {
				break
			}
			if sigRowEnergyRange(&s.prevSigs[y], col0, col1) >= minTex {
				hasTex = true
			}
			ident = k + 1
		}
		if hasTex && ident >= 8 {
			return ident
		}
		return 0
	}
	return scanEdge(0, 1), scanEdge(s.frameH-1, -1)
}

func (s *Stitcher) coarseMAD(prevStart, currStart, ov, rowStep, col0, col1 int, limit float64) (float64, bool) {
	var sum float64
	cnt := 0
	for k := 0; k < ov; k += rowStep {
		m, _ := sigRowDiffStatsRange(&s.prevSigs[prevStart+k], &s.currSigs[currStart+k], col0, col1)
		sum += m
		cnt++
		if limit > 0 && sum >= limit {
			return 0, false
		}
	}
	if cnt == 0 {
		return 0, false
	}
	return sum / float64(cnt), true
}

func (s *Stitcher) findDownwardShift(curr *image.RGBA, topY, botY, col0, col1, matchX0, matchX1 int, minTex uint32) (bestDy int, bestErr, secondErr float64, texRows int, ok bool) {
	scrollH := botY - topY
	maxShift := scrollH - max(24, scrollH*14/100)
	if maxShift < 2 {
		return 0, 255, 255, 0, false
	}

	const maxCands = 8
	var cands [maxCands]shiftCand
	nCands := 0
	insertCand := func(dy int, err float64) {
		for i := range nCands {
			if cands[i].dy == dy {
				return
			}
		}
		if nCands == maxCands && err >= cands[nCands-1].err {
			return
		}
		pos := nCands
		if pos == maxCands {
			pos--
		} else {
			nCands++
		}
		for pos > 0 && cands[pos-1].err > err {
			cands[pos] = cands[pos-1]
			pos--
		}
		cands[pos] = shiftCand{dy: dy, err: err}
	}

	probeCoarse := func(dy int) {
		ov := scrollH - dy
		step := 2
		if ov > 360 {
			step = 3
		}
		limit := 0.0
		if nCands == maxCands {
			limit = cands[maxCands-1].err * float64((ov+step-1)/step)
		}
		if m, ok := s.coarseMAD(topY+dy, topY, ov, step, col0, col1, limit); ok {
			insertCand(dy, m)
		}
	}
	if s.lastShiftY >= 2 && s.lastShiftY <= maxShift {
		probeCoarse(s.lastShiftY)
	}
	for dy := 2; dy <= maxShift; dy += 2 {
		if dy != s.lastShiftY {
			probeCoarse(dy)
		}
	}

	var tested [56]shiftCand
	nTested := 0
	bestErr = math.MaxFloat64
	evalFine := func(dy int) {
		if dy < 1 || dy > maxShift {
			return
		}
		for i := range nTested {
			if tested[i].dy == dy {
				return
			}
		}
		cutoff := 255.0
		if bestErr < 14.0 {
			cutoff = max(18.0, bestErr*2.2+6.0)
		}
		err, tRows := s.exactOverlapMAD(curr, topY+dy, topY, scrollH-dy, col0, col1, matchX0, matchX1, minTex, cutoff)
		if nTested < len(tested) {
			tested[nTested] = shiftCand{dy: dy, err: err, texRows: tRows}
			nTested++
		}
		if err < bestErr {
			bestErr, bestDy, texRows = err, dy, tRows
		}
	}

	if s.lastShiftY > 0 {
		evalFine(s.lastShiftY)
		evalFine(s.lastShiftY - 1)
		evalFine(s.lastShiftY + 1)
	}
	for i := range nCands {
		for d := -2; d <= 2; d++ {
			evalFine(cands[i].dy + d)
		}
	}
	for dy := 1; dy <= min(4, maxShift); dy++ {
		evalFine(dy)
	}
	if bestDy <= 0 {
		return 0, bestErr, 255, 0, false
	}

	// Disambiguate true repetitive-list near-ties (>=8px apart) against immutable minErr.
	if s.lastShiftY > 0 && bestErr <= 3.5 {
		minErr, origDy, bestDist := bestErr, bestDy, absInt(bestDy-s.lastShiftY)
		for _, c := range tested[:nTested] {
			if absInt(c.dy-origDy) >= 8 && c.err <= minErr+0.15 && c.err <= 3.5 {
				if dist := absInt(c.dy - s.lastShiftY); dist < bestDist {
					bestDist, bestDy, bestErr, texRows = dist, c.dy, c.err, c.texRows
				}
			}
		}
	}

	secondErr = math.MaxFloat64
	for _, list := range [][]shiftCand{tested[:nTested], cands[:nCands]} {
		for _, c := range list {
			if absInt(c.dy-bestDy) >= 8 && c.err < secondErr {
				secondErr = c.err
			}
		}
		if secondErr < math.MaxFloat64 {
			break
		}
	}
	if secondErr == math.MaxFloat64 {
		secondErr = 255
	}

	if bestErr <= 7.5 {
		if texRows == 0 && secondErr < 1.5 {
			return 0, bestErr, secondErr, texRows, false
		}
		return bestDy, bestErr, secondErr, texRows, true
	}
	if bestErr <= 14.0 && texRows >= 4 && secondErr >= bestErr*1.55+2.5 {
		return bestDy, bestErr, secondErr, texRows, true
	}
	return 0, bestErr, secondErr, texRows, false
}

func (s *Stitcher) detectUpwardScroll(curr *image.RGBA, topY, botY, col0, col1, matchX0, matchX1 int, minTex uint32) bool {
	scrollH := botY - topY
	maxUp := min(scrollH/2, scrollH-max(24, scrollH*20/100))
	bestDy, bestCoarse := 0, math.MaxFloat64
	for dy := 2; dy <= maxUp; dy += 2 {
		if m, ok := s.coarseMAD(topY, topY+dy, scrollH-dy, 3, col0, col1, 0); ok && m < bestCoarse {
			bestCoarse, bestDy = m, dy
		}
	}
	if bestDy <= 0 || bestCoarse > 14.0 {
		return false
	}
	for d := -1; d <= 1; d++ {
		if dy := bestDy + d; dy >= 1 && dy <= maxUp {
			if err, tRows := s.exactOverlapMAD(curr, topY, topY+dy, scrollH-dy, col0, col1, matchX0, matchX1, minTex, 12.0); err <= 8.0 && tRows >= 4 {
				return true
			}
		}
	}
	return false
}

func (s *Stitcher) exactOverlapMAD(curr *image.RGBA, prevStartY, currStartY, ov, col0, col1, x0, x1 int, minTex uint32, cutoff float64) (float64, int) {
	if ov <= 0 || x1 <= x0 {
		return 255, 0
	}
	xStep, yStep := 2, 1
	if x1-x0 > 600 {
		xStep = 3
	}
	if ov > 500 {
		yStep = 2
	}
	maxTotalDiff := uint64(cutoff * float64(((x1-x0+xStep-1)/xStep)*((ov+yStep-1)/yStep)*3))
	doAbort := cutoff < 250.0

	var totalDiff, totalPx, texDiff, texPx uint64
	var texRows, rowsChecked int
	for k := 0; k < ov; k += yStep {
		py, cy := prevStartY+k, currStartY+k
		pRow := s.prevFrame.Pix[py*s.prevFrame.Stride:]
		cRow := curr.Pix[cy*curr.Stride:]
		var rowDiff, rowPx uint64
		for x := x0; x < x1; x += xStep {
			o := x * 4
			rowDiff += uint64(absDiff8(pRow[o], cRow[o])) + uint64(absDiff8(pRow[o+1], cRow[o+1])) + uint64(absDiff8(pRow[o+2], cRow[o+2]))
			rowPx++
		}
		totalDiff += rowDiff
		totalPx += rowPx
		if sigRowEnergyRange(&s.prevSigs[py], col0, col1) >= minTex || sigRowEnergyRange(&s.currSigs[cy], col0, col1) >= minTex {
			texRows++
			texDiff += rowDiff
			texPx += rowPx
		}
		rowsChecked++
		if doAbort && rowsChecked&15 == 0 && totalDiff > maxTotalDiff {
			return cutoff + 1.0, texRows
		}
	}
	if totalPx == 0 {
		return 255, 0
	}
	allMAD := float64(totalDiff) / float64(totalPx*3)
	if texRows >= 8 && texPx > 0 {
		return allMAD*0.35 + float64(texDiff)/float64(texPx*3)*0.65, texRows
	}
	return allMAD, texRows
}

func copyRectBytes(dst []byte, dstStride int, src *image.RGBA, srcStartY, rows int) {
	rowBytes := src.Bounds().Dx() * 4
	for y := range rows {
		sOff := (srcStartY + y) * src.Stride
		copy(dst[y*dstStride:y*dstStride+rowBytes], src.Pix[sOff:sOff+rowBytes])
	}
}

func absDiff8(a, b uint8) uint8 {
	if a >= b {
		return a - b
	}
	return b - a
}

func absInt(v int) int {
	if v < 0 {
		return -v
	}
	return v
}
