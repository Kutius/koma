package ocr

import (
	"cmp"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"math"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"koma/internal/winapi"
)

const (
	detLimitMinSide = 736
	detLimitMaxSide = 1600
	detProbThresh   = float32(0.30)
	detBoxThresh    = float32(0.50)
	detUnclipRatio  = 1.60
	recImgHeight    = 48
	recMinWidth     = 320
	recMaxWidth     = 2048
	recBatchSize    = 6
	recScoreThresh  = 0.50
	sessionIdleTTL  = 60 * time.Second
)

// PPOCREngine manages lazy-loaded PP-OCRv6 ONNX sessions and releases them after idle TTL.
type PPOCREngine struct {
	mu        sync.Mutex
	dir       string
	rt        *ortRuntime
	detSess   *ortSession
	recSess   *ortSession
	charList  []string
	idleTimer *time.Timer
}

func NewPPOCREngine(dir string) *PPOCREngine { return &PPOCREngine{dir: dir} }

func (e *PPOCREngine) SetDir(dir string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.dir == dir {
		return
	}
	e.dir = dir
	e.releaseLocked()
}

func (e *PPOCREngine) Release() {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.releaseLocked()
}

func (e *PPOCREngine) releaseLocked() {
	if e.idleTimer != nil {
		e.idleTimer.Stop()
		e.idleTimer = nil
	}
	if e.detSess != nil {
		e.detSess.Close()
		e.detSess = nil
	}
	if e.recSess != nil {
		e.recSess.Close()
		e.recSess = nil
	}
	if e.rt != nil {
		e.rt.Close()
		e.rt = nil
	}
	e.charList = nil
}

func (e *PPOCREngine) ensureLoadedLocked() error {
	if e.detSess != nil && e.recSess != nil && len(e.charList) > 2 {
		return nil
	}
	if !Installed(e.dir) {
		return errors.New("PP-OCRv6 模型尚未下载")
	}

	rt, err := loadORTRuntime(filepath.Join(e.dir, ortRuntimeFile()))
	if err != nil {
		return err
	}
	detSess, err := rt.NewSession(filepath.Join(e.dir, detModelFile))
	if err != nil {
		rt.Close()
		return err
	}
	recSess, err := rt.NewSession(filepath.Join(e.dir, recModelFile))
	if err != nil {
		detSess.Close()
		rt.Close()
		return err
	}
	rawDict, err := recSess.CustomMetadata("character")
	if err != nil || strings.TrimSpace(rawDict) == "" {
		recSess.Close()
		detSess.Close()
		rt.Close()
		return fmt.Errorf("无法读取 PP-OCRv6 内置字符表：%w", err)
	}

	e.rt = rt
	e.detSess = detSess
	e.recSess = recSess
	e.charList = parseCharacterList(rawDict)
	return nil
}

func (e *PPOCREngine) bumpIdleTimerLocked() {
	if e.idleTimer != nil {
		e.idleTimer.Reset(sessionIdleTTL)
		return
	}
	e.idleTimer = time.AfterFunc(sessionIdleTTL, func() {
		e.Release()
		runtime.GC()
		debug.FreeOSMemory()
	})
}

// Recognize runs PP-OCRv6 text detection + batched CTC recognition on img.
func (e *PPOCREngine) Recognize(img *image.RGBA) (winapi.OCRResult, error) {
	if img == nil || img.Bounds().Dx() < 2 || img.Bounds().Dy() < 2 {
		return winapi.OCRResult{}, errors.New("图像为空或尺寸过小")
	}

	e.mu.Lock()
	defer e.mu.Unlock()
	if err := e.ensureLoadedLocked(); err != nil {
		return winapi.OCRResult{}, err
	}
	e.bumpIdleTimerLocked()

	const pad = 16
	padded := padImageBorder(img, pad)
	pw, ph := padded.Bounds().Dx(), padded.Bounds().Dy()

	// 1. DBNet text detection
	detTensor, detW, detH := preprocessDet(padded)
	detOut, detShape, err := e.detSess.RunFloat32(detTensor, []int64{1, 3, int64(detH), int64(detW)})
	if err != nil {
		return winapi.OCRResult{}, fmt.Errorf("PP-OCRv6 文本检测失败：%w", err)
	}
	outH, outW := detH, detW
	if len(detShape) >= 4 {
		outH, outW = int(detShape[2]), int(detShape[3])
	}

	boxes := extractTextBoxes(detOut, outW, outH, pw, ph)
	if len(boxes) == 0 {
		// Fallback for single tight-cropped text snippets.
		if pw > ph && ph <= 160 {
			boxes = []textBox{{X0: pad, Y0: pad, X1: pw - pad, Y1: ph - pad, Score: 1.0}}
		} else {
			return winapi.OCRResult{}, nil
		}
	}

	// 2. Crop detected boxes & run batched CTC recognition
	crops := make([]*image.RGBA, len(boxes))
	for i, b := range boxes {
		crops[i] = cropBoxRGBA(padded, b)
	}
	recs, err := e.recognizeCropsLocked(crops)
	if err != nil {
		return winapi.OCRResult{}, fmt.Errorf("PP-OCRv6 文本识别失败：%w", err)
	}

	// 3. Filter low-confidence noise, align character timesteps to words, assemble lines
	origW, origH := img.Bounds().Dx(), img.Bounds().Dy()
	var kept []textBoxWithText
	var words []winapi.OCRWord
	for i, b := range boxes {
		rc := recs[i]
		txt := strings.TrimSpace(rc.Text)
		if txt == "" || rc.Score < recScoreThresh {
			continue
		}
		kept = append(kept, textBoxWithText{box: b, text: txt})
		if aligned := ctcSpansToWords(b, pad, origW, origH, rc.ResizedW, rc.BatchW, rc.TimeSteps, rc.Chars); len(aligned) > 0 {
			words = append(words, aligned...)
			continue
		}
		x0 := winapi.ClampInt(b.X0-pad, 0, max(0, origW-1))
		y0 := winapi.ClampInt(b.Y0-pad, 0, max(0, origH-1))
		x1 := winapi.ClampInt(b.X1-pad, x0+1, origW)
		y1 := winapi.ClampInt(b.Y1-pad, y0+1, origH)
		if x1 > x0 && y1 > y0 {
			words = append(words, winapi.OCRWord{Text: txt, Rect: image.Rect(x0, y0, x1, y1)})
		}
	}
	if len(kept) == 0 {
		return winapi.OCRResult{}, nil
	}

	lines := assembleReadingLines(kept)
	return winapi.OCRResult{
		Text:  strings.Join(lines, "\n"),
		Lines: lines,
		Words: words,
	}, nil
}

type ctcChar struct {
	Text   string
	TStart int
	TEnd   int
	Score  float32
}

type cropRecResult struct {
	Text      string
	Score     float32
	Chars     []ctcChar
	ResizedW  int
	BatchW    int
	TimeSteps int
}

func (e *PPOCREngine) recognizeCropsLocked(crops []*image.RGBA) ([]cropRecResult, error) {
	n := len(crops)
	results := make([]cropRecResult, n)
	if n == 0 {
		return results, nil
	}

	// Sort by aspect ratio so crops within each batch share similar widths.
	order := make([]int, n)
	ratios := make([]float64, n)
	for i, c := range crops {
		order[i] = i
		ratios[i] = float64(max(1, c.Bounds().Dx())) / float64(max(1, c.Bounds().Dy()))
	}
	slices.SortFunc(order, func(a, b int) int { return cmp.Compare(ratios[a], ratios[b]) })

	for start := 0; start < n; start += recBatchSize {
		end := min(n, start+recBatchSize)
		batchN := end - start

		maxRatio := float64(recMinWidth) / float64(recImgHeight)
		for k := start; k < end; k++ {
			maxRatio = max(maxRatio, ratios[order[k]])
		}
		batchW := winapi.ClampInt(int(math.Ceil(float64(recImgHeight)*maxRatio)), recMinWidth, recMaxWidth)

		itemSize := 3 * recImgHeight * batchW
		batchTensor := make([]float32, batchN*itemSize)
		resizedWs := make([]int, batchN)
		for bi := range batchN {
			crop := crops[order[start+bi]]
			cw, ch := max(1, crop.Bounds().Dx()), max(1, crop.Bounds().Dy())
			resizedW := winapi.ClampInt(int(math.Ceil(float64(recImgHeight)*float64(cw)/float64(ch))), 1, batchW)
			resizedWs[bi] = resizedW
			resizeToBGRNCHW(crop, batchTensor[bi*itemSize:(bi+1)*itemSize], resizedW, batchW, recImgHeight)
		}

		out, outShape, err := e.recSess.RunFloat32(batchTensor, []int64{int64(batchN), 3, recImgHeight, int64(batchW)})
		if err != nil {
			return nil, err
		}
		if len(outShape) < 3 {
			return nil, fmt.Errorf("异常的识别输出形状: %v", outShape)
		}
		timeSteps, numClasses := int(outShape[1]), int(outShape[2])
		for bi := range batchN {
			probs := out[bi*timeSteps*numClasses : (bi+1)*timeSteps*numClasses]
			txt, sc, spans := decodeCTCWithSpans(probs, timeSteps, numClasses, e.charList)
			results[order[start+bi]] = cropRecResult{
				Text:      txt,
				Score:     sc,
				Chars:     spans,
				ResizedW:  resizedWs[bi],
				BatchW:    batchW,
				TimeSteps: timeSteps,
			}
		}
	}
	return results, nil
}

// parseCharacterList reproduces RapidOCR CTCLabelDecode indexing:
// 0 = CTC blank, 1..N = model metadata lines, N+1 = trailing space.
func parseCharacterList(raw string) []string {
	cleaned := strings.TrimRight(strings.ReplaceAll(raw, "\r\n", "\n"), "\n")
	lines := strings.Split(cleaned, "\n")
	chars := make([]string, 0, len(lines)+2)
	chars = append(chars, "")
	chars = append(chars, lines...)
	chars = append(chars, " ")
	return chars
}

func decodeCTC(probs []float32, timeSteps, numClasses int, charList []string) (string, float32) {
	txt, sc, _ := decodeCTCWithSpans(probs, timeSteps, numClasses, charList)
	return txt, sc
}

func decodeCTCWithSpans(probs []float32, timeSteps, numClasses int, charList []string) (string, float32, []ctcChar) {
	if timeSteps <= 0 || numClasses <= 0 || len(probs) < timeSteps*numClasses {
		return "", 0, nil
	}
	var sb strings.Builder
	var spans []ctcChar
	var scoreSum float64
	prevIdx := -1

	for t := range timeSteps {
		row := probs[t*numClasses : (t+1)*numClasses]
		bestIdx, bestVal := 0, row[0]
		for c := 1; c < numClasses; c++ {
			if row[c] > bestVal {
				bestIdx, bestVal = c, row[c]
			}
		}
		if bestIdx != 0 {
			if bestIdx != prevIdx {
				if bestIdx < len(charList) {
					tok := charList[bestIdx]
					sb.WriteString(tok)
					spans = append(spans, ctcChar{Text: tok, TStart: t, TEnd: t + 1, Score: bestVal})
					scoreSum += float64(bestVal)
				}
			} else if len(spans) > 0 {
				spans[len(spans)-1].TEnd = t + 1
				if bestVal > spans[len(spans)-1].Score {
					spans[len(spans)-1].Score = bestVal
				}
			}
		}
		prevIdx = bestIdx
	}
	if len(spans) == 0 {
		return "", 0, nil
	}
	return sb.String(), float32(scoreSum / float64(len(spans))), spans
}

// ctcSpansToWords projects CTC character timesteps into original image pixel coordinates
// using Voronoi midpoint clamping, then splits into words on spaces or visual gaps.
func ctcSpansToWords(box textBox, pad, origW, origH, resizedW, batchW, timeSteps int, chars []ctcChar) []winapi.OCRWord {
	if len(chars) == 0 || resizedW <= 0 || batchW <= 0 || timeSteps <= 0 {
		return nil
	}
	boxX0 := float64(box.X0 - pad)
	boxY0 := winapi.ClampInt(box.Y0-pad, 0, max(0, origH-1))
	boxX1 := float64(box.X1 - pad)
	boxY1 := winapi.ClampInt(box.Y1-pad, boxY0+1, origH)
	boxW, boxH := boxX1-boxX0, float64(boxY1-boxY0)
	if boxW < 2 || boxH < 2 {
		return nil
	}

	stepToOrigX := (float64(batchW) / float64(timeSteps)) * (boxW / float64(resizedW))
	type glyphPos struct {
		text    string
		isSpace bool
		score   float32
		tStart  int
		tEnd    int
		cx      float64
		halfW   float64
		x0, x1  float64
	}
	glyphs := make([]glyphPos, 0, len(chars))
	visIdx := make([]int, 0, len(chars))

	for i, ch := range chars {
		isSp := strings.TrimSpace(ch.Text) == ""
		tMid := float64(ch.TStart+ch.TEnd) * 0.5
		cx := min(boxX1, max(boxX0, boxX0+tMid*stepToOrigX))
		r, _ := utf8.DecodeRuneInString(ch.Text)
		hw := max(boxH*runeVisualWeight(r)*0.52, float64(ch.TEnd-ch.TStart)*stepToOrigX*0.5)
		glyphs = append(glyphs, glyphPos{
			text: ch.Text, isSpace: isSp, score: ch.Score,
			tStart: ch.TStart, tEnd: ch.TEnd, cx: cx, halfW: hw,
		})
		if !isSp {
			visIdx = append(visIdx, i)
		}
	}
	if len(visIdx) == 0 {
		return nil
	}

	// Voronoi clamping across visible glyphs, respecting explicit CTC space tokens
	// between words so DBNet vertical unclip bloat never closes inter-word gaps.
	for k, gi := range visIdx {
		g := &glyphs[gi]
		left, right := g.cx-g.halfW, g.cx+g.halfW
		if k > 0 {
			if gi > visIdx[k-1]+1 {
				// Explicit space glyph(s) precede g: stop at midpoint to the space token.
				left = max(left, (glyphs[gi-1].cx+g.cx)*0.5)
			} else {
				left = max(left, (glyphs[visIdx[k-1]].cx+g.cx)*0.5)
			}
		}
		if k+1 < len(visIdx) {
			if visIdx[k+1] > gi+1 {
				// Explicit space glyph(s) follow g: stop at midpoint to the space token.
				right = min(right, (g.cx+glyphs[gi+1].cx)*0.5)
			} else {
				right = min(right, (g.cx+glyphs[visIdx[k+1]].cx)*0.5)
			}
		}
		left = max(left, boxX0)
		right = max(left+1, min(right, boxX1))
		g.x0, g.x1 = left, right
	}

	gapBreak := max(4.0, boxH*0.28)
	type wordTok struct {
		glyphs []glyphPos
	}
	var toks []wordTok
	var cur []glyphPos
	var curX1 float64

	flush := func() {
		if len(cur) == 0 {
			return
		}
		toks = append(toks, wordTok{glyphs: cur})
		cur = nil
	}

	for _, g := range glyphs {
		if g.isSpace {
			flush()
			continue
		}
		if len(cur) > 0 && g.x0-curX1 > gapBreak {
			flush()
		}
		if len(cur) == 0 {
			curX1 = g.x1
		} else {
			curX1 = max(curX1, g.x1)
		}
		cur = append(cur, g)
	}
	flush()

	// Trim leading/trailing attached icon glyphs on individual tokens so the
	// word's Rect starts at real text and leaves crisp UI icons untouched.
	tokText := func(gs []glyphPos) string {
		var sb strings.Builder
		for _, g := range gs {
			sb.WriteString(g.text)
		}
		return strings.TrimSpace(sb.String())
	}
	tokScores := func(gs []glyphPos) (minSc, avgSc float32) {
		var sum float32
		var n int
		minSc = 2.0
		for _, g := range gs {
			if g.score > 0 {
				if g.score < minSc {
					minSc = g.score
				}
				sum += g.score
				n++
			}
		}
		if n == 0 {
			return 0, 0
		}
		return minSc, sum / float32(n)
	}
	hasASCIILetter := func(gs []glyphPos) bool {
		for _, g := range gs {
			for _, r := range g.text {
				if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') {
					return true
				}
			}
		}
		return false
	}

	for ti := range toks {
		gs := toks[ti].glyphs
		for len(gs) >= 3 && hasASCIILetter(gs[1:]) {
			r0, _ := utf8.DecodeRuneInString(gs[0].text)
			r1, _ := utf8.DecodeRuneInString(gs[1].text)
			dropLead := isIconGlyphRune(r0) ||
				(isLeadingUnmatchedIconPunct(r0) && unicode.IsLetter(r1)) ||
				(gs[0].score > 0 && gs[0].score < 0.72 && !unicode.IsLetter(r0) &&
					gs[1].score >= 0.90 && unicode.IsLetter(r1) &&
					(gs[1].tStart-gs[0].tEnd >= 1 || r0 == ')' || r0 == ']'))
			if !dropLead {
				break
			}
			gs = gs[1:]
		}
		for len(gs) >= 2 {
			last := gs[len(gs)-1]
			rn, _ := utf8.DecodeRuneInString(last.text)
			dropTrail := isIconGlyphRune(rn) ||
				(rn == 'Δ' && !unicode.IsLetter(func() rune { r, _ := utf8.DecodeRuneInString(gs[len(gs)-2].text); return r }())) ||
				(last.score > 0 && last.score < 0.65 && !unicode.IsLetter(rn) && !unicode.IsDigit(rn) &&
					!strings.ContainsRune(".,;:!?)]\"'%", rn))
			if !dropTrail {
				break
			}
			gs = gs[:len(gs)-1]
		}
		toks[ti].glyphs = gs
	}

	// Drop standalone leading/trailing UI icon tokens inside a multi-word textBox
	// (e.g. "<> Code", "4 Activity", "83 Contributing", "① Theme", "￥ Hacker News",
	// "DeferredRequestInit ∆"), shifting the box edge past the original icon.
	for len(toks) >= 2 {
		t0 := tokText(toks[0].glyphs)
		t1 := tokText(toks[1].glyphs)
		r1, _ := utf8.DecodeRuneInString(t1)
		if !unicode.IsLetter(r1) {
			break
		}
		min0, _ := tokScores(toks[0].glyphs)
		_, avg1 := tokScores(toks[1].glyphs)
		lowConfIcon := min0 > 0 && min0 < 0.72 && avg1 >= 0.90 &&
			len([]rune(t0)) <= 2 && !isNumberedListToken(t0) && !isCommonShortWord(t0)
		if isPureIconToken(t0) || lowConfIcon {
			toks = toks[1:]
			continue
		}
		break
	}
	for len(toks) >= 2 {
		lastIdx := len(toks) - 1
		tLast := tokText(toks[lastIdx].glyphs)
		minL, _ := tokScores(toks[lastIdx].glyphs)
		rLast, _ := utf8.DecodeRuneInString(tLast)
		lowConfTrail := minL > 0 && minL < 0.60 && len([]rune(tLast)) == 1 &&
			!unicode.IsLetter(rLast) && !unicode.IsDigit(rLast) &&
			!strings.ContainsRune(".,;:!?)]\"'%", rLast)
		if isPureIconToken(tLast) || lowConfTrail {
			toks = toks[:lastIdx]
			continue
		}
		break
	}

	out := make([]winapi.OCRWord, 0, len(toks))
	for _, tk := range toks {
		if len(tk.glyphs) == 0 {
			continue
		}
		txt := tokText(tk.glyphs)
		if txt == "" {
			continue
		}
		curX0, curX1 := tk.glyphs[0].x0, tk.glyphs[0].x1
		for _, g := range tk.glyphs[1:] {
			curX0 = min(curX0, g.x0)
			curX1 = max(curX1, g.x1)
		}
		ix0 := winapi.ClampInt(int(math.Round(curX0)), 0, max(0, origW-1))
		ix1 := winapi.ClampInt(int(math.Round(curX1)), ix0+1, origW)
		if ix1 > ix0 && boxY1 > boxY0 {
			out = append(out, winapi.OCRWord{Text: txt, Rect: image.Rect(ix0, boxY0, ix1, boxY1)})
		}
	}
	return out
}

type textBox struct {
	X0, Y0, X1, Y1 int
	Score          float32
}

type textBoxWithText struct {
	box  textBox
	text string
}

// preprocessDet resizes padded image to multiples of 32 and encodes BGR float32 NCHW.
func preprocessDet(src *image.RGBA) ([]float32, int, int) {
	sw, sh := src.Bounds().Dx(), src.Bounds().Dy()
	ratio := 1.0
	if minSide := min(sw, sh); minSide < detLimitMinSide {
		ratio = min(2.0, float64(detLimitMinSide)/float64(minSide))
	}
	if maxSide := max(sw, sh); float64(maxSide)*ratio > float64(detLimitMaxSide) {
		ratio = float64(detLimitMaxSide) / float64(maxSide)
	}
	rw := max(32, int(math.Round(float64(sw)*ratio/32.0))*32)
	rh := max(32, int(math.Round(float64(sh)*ratio/32.0))*32)

	out := make([]float32, 3*rw*rh)
	resizeToBGRNCHW(src, out, rw, rw, rh)
	return out, rw, rh
}

// resizeToBGRNCHW bilinearly resizes src into dstW×dstH within a dstStrideW-wide NCHW BGR tensor in [-1, 1].
func resizeToBGRNCHW(src *image.RGBA, dst []float32, dstW, dstStrideW, dstH int) {
	sw, sh := src.Bounds().Dx(), src.Bounds().Dy()
	plane := dstH * dstStrideW
	invX := float64(sw) / float64(dstW)
	invY := float64(sh) / float64(dstH)

	for y := range dstH {
		sy := (float64(y)+0.5)*invY - 0.5
		y0 := winapi.ClampInt(int(math.Floor(sy)), 0, sh-1)
		y1 := winapi.ClampInt(y0+1, 0, sh-1)
		fy := max(0.0, sy-float64(y0))
		sRow0, sRow1 := y0*src.Stride, y1*src.Stride
		dRow := y * dstStrideW

		for x := range dstW {
			sx := (float64(x)+0.5)*invX - 0.5
			x0 := winapi.ClampInt(int(math.Floor(sx)), 0, sw-1)
			x1 := winapi.ClampInt(x0+1, 0, sw-1)
			fx := max(0.0, sx-float64(x0))

			o00, o10 := sRow0+x0*4, sRow0+x1*4
			o01, o11 := sRow1+x0*4, sRow1+x1*4
			r := bilerp(src.Pix[o00+0], src.Pix[o10+0], src.Pix[o01+0], src.Pix[o11+0], fx, fy)
			g := bilerp(src.Pix[o00+1], src.Pix[o10+1], src.Pix[o01+1], src.Pix[o11+1], fx, fy)
			b := bilerp(src.Pix[o00+2], src.Pix[o10+2], src.Pix[o01+2], src.Pix[o11+2], fx, fy)

			idx := dRow + x
			dst[0*plane+idx] = float32(b*(1.0/127.5) - 1.0)
			dst[1*plane+idx] = float32(g*(1.0/127.5) - 1.0)
			dst[2*plane+idx] = float32(r*(1.0/127.5) - 1.0)
		}
	}
}

// extractTextBoxes runs DBNet post-processing:
// threshold -> 3x3 dilation -> 8-connected BFS -> score gate -> DB unclip.
func extractTextBoxes(probMap []float32, mapW, mapH, origW, origH int) []textBox {
	if mapW <= 0 || mapH <= 0 || len(probMap) < mapW*mapH {
		return nil
	}
	n := mapW * mapH
	dilated := make([]uint8, n)
	for y := range mapH {
		yMin, yMax := max(0, y-1), min(mapH-1, y+1)
		for x := range mapW {
			if probMap[y*mapW+x] <= detProbThresh {
				continue
			}
			xMin, xMax := max(0, x-1), min(mapW-1, x+1)
			for yy := yMin; yy <= yMax; yy++ {
				for xx := xMin; xx <= xMax; xx++ {
					dilated[yy*mapW+xx] = 1
				}
			}
		}
	}

	visited := make([]bool, n)
	queue := make([]int, 0, 256)
	scaleX := float64(origW) / float64(mapW)
	scaleY := float64(origH) / float64(mapH)

	var boxes []textBox
	for start := range n {
		if dilated[start] == 0 || visited[start] {
			continue
		}
		visited[start] = true
		queue = append(queue[:0], start)

		minX, maxX := start%mapW, start%mapW
		minY, maxY := start/mapW, start/mapW
		var probSum float64
		for head := 0; head < len(queue); head++ {
			cur := queue[head]
			cx, cy := cur%mapW, cur/mapW
			minX, maxX = min(minX, cx), max(maxX, cx)
			minY, maxY = min(minY, cy), max(maxY, cy)
			probSum += float64(probMap[cur])

			for ny := max(0, cy-1); ny <= min(mapH-1, cy+1); ny++ {
				for nx := max(0, cx-1); nx <= min(mapW-1, cx+1); nx++ {
					if ni := ny*mapW + nx; dilated[ni] != 0 && !visited[ni] {
						visited[ni] = true
						queue = append(queue, ni)
					}
				}
			}
		}

		bw, bh := float64(maxX-minX+1), float64(maxY-minY+1)
		if min(bw, bh) < 3 {
			continue
		}
		var boxSum float64
		for yy := minY; yy <= maxY; yy++ {
			for xx := minX; xx <= maxX; xx++ {
				boxSum += float64(probMap[yy*mapW+xx])
			}
		}
		score := max(float32(boxSum/(bw*bh)), float32(probSum/float64(max(1, len(queue)))))
		if score < detBoxThresh {
			continue
		}

		// DBNet unclip expansion: d = area * unclip_ratio / perimeter.
		dist := (bw * bh * detUnclipRatio) / max(1.0, 2.0*(bw+bh))
		padX, padY := dist*1.10, dist*0.90
		ox0 := winapi.ClampInt(int(math.Floor((float64(minX)-padX)*scaleX)), 0, origW-1)
		oy0 := winapi.ClampInt(int(math.Floor((float64(minY)-padY)*scaleY)), 0, origH-1)
		ox1 := winapi.ClampInt(int(math.Ceil((float64(maxX+1)+padX)*scaleX)), ox0+1, origW)
		oy1 := winapi.ClampInt(int(math.Ceil((float64(maxY+1)+padY)*scaleY)), oy0+1, origH)
		if ox1-ox0 < 4 || oy1-oy0 < 4 {
			continue
		}
		boxes = append(boxes, textBox{X0: ox0, Y0: oy0, X1: ox1, Y1: oy1, Score: score})
		if len(boxes) >= 1000 {
			return boxes
		}
	}
	return boxes
}

func assembleReadingLines(items []textBoxWithText) []string {
	words := make([]winapi.OCRWord, len(items))
	for i, it := range items {
		words[i] = winapi.OCRWord{
			Text: it.text,
			Rect: image.Rect(it.box.X0, it.box.Y0, it.box.X1, it.box.Y1),
		}
	}
	grouped := GroupWordsIntoLines(words)
	lines := make([]string, 0, len(grouped))
	for _, ln := range grouped {
		if t := strings.TrimSpace(ln.Text); t != "" {
			lines = append(lines, t)
		}
	}
	return lines
}

func padImageBorder(src *image.RGBA, pad int) *image.RGBA {
	sw, sh := src.Bounds().Dx(), src.Bounds().Dy()
	dst := image.NewRGBA(image.Rect(0, 0, sw+pad*2, sh+pad*2))

	var sr, sg, sb, n int
	addPx := func(x, y int) {
		o := y*src.Stride + x*4
		sr += int(src.Pix[o])
		sg += int(src.Pix[o+1])
		sb += int(src.Pix[o+2])
		n++
	}
	for x := 0; x < sw; x += max(1, sw/16) {
		addPx(x, 0)
		addPx(x, sh-1)
	}
	for y := 0; y < sh; y += max(1, sh/16) {
		addPx(0, y)
		addPx(sw-1, y)
	}
	bg := color.RGBA{R: 255, G: 255, B: 255, A: 255}
	if n > 0 {
		bg = color.RGBA{R: uint8(sr / n), G: uint8(sg / n), B: uint8(sb / n), A: 255}
	}
	draw.Draw(dst, dst.Bounds(), &image.Uniform{C: bg}, image.Point{}, draw.Src)
	draw.Draw(dst, image.Rect(pad, pad, pad+sw, pad+sh), src, src.Bounds().Min, draw.Src)
	return dst
}

func cropBoxRGBA(src *image.RGBA, b textBox) *image.RGBA {
	sw, sh := src.Bounds().Dx(), src.Bounds().Dy()
	x0 := winapi.ClampInt(b.X0, 0, sw-1)
	y0 := winapi.ClampInt(b.Y0, 0, sh-1)
	x1 := winapi.ClampInt(b.X1, x0+1, sw)
	y1 := winapi.ClampInt(b.Y1, y0+1, sh)
	dst := image.NewRGBA(image.Rect(0, 0, x1-x0, y1-y0))
	draw.Draw(dst, dst.Bounds(), src, image.Pt(src.Bounds().Min.X+x0, src.Bounds().Min.Y+y0), draw.Src)
	return dst
}

func bilerp(c00, c10, c01, c11 uint8, fx, fy float64) float64 {
	top := float64(c00)*(1-fx) + float64(c10)*fx
	bot := float64(c01)*(1-fx) + float64(c11)*fx
	return top*(1-fy) + bot*fy
}
