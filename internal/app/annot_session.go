package app

import (
	"fmt"
	"image"
	"math"
	"strings"

	"github.com/egoist/mygo/ui"

	"koma/internal/canvas"
	"koma/internal/cutout"
	"koma/internal/glasswork"
	"koma/internal/icons"
	"koma/internal/smartsnap"
	"koma/internal/winapi"
)

// annotSession holds shared annotation, inline text editing, drag-move, and tool
// property state embedded by both Companion Studio (EditorState) and the desktop
// capture overlay (overlayPane).
type annotSession struct {
	annotations []canvas.Annotation
	nextAnnID   int
	nextCounter int
	selectedIdx int

	mosaicStyle      canvas.MosaicStyle
	colorIdx         int
	customColor      ui.Color
	hasCustomColor   bool
	eyedropperActive bool
	strokeWidth      float32
	filled           bool
	rounded          bool
	fontFamily       string
	fontSize         float64
	counterSize      float32
	blockSize        float64
	loupeZoom        float32
	loupeRect        bool
	loupePixelated   bool
	sliderUndoAnnID  int

	cutoutSeam     cutout.SeamStyle
	cutoutAxisMode cutout.AxisMode
	cutoutDragging bool
	cutoutStartX   float32
	cutoutStartY   float32
	cutoutCurX     float32
	cutoutCurY     float32

	magneticSnap      bool
	snapHoverTarget   smartsnap.Target
	snapHoverPxX      int
	snapHoverPxY      int
	snapHoverAlt      bool
	snapHoverTool     canvas.Tool
	snapHoverCached   bool
	snapHoverOffset   image.Point
	arrowSnapTarget   smartsnap.Target
	pendingClickSnap  smartsnap.Target
	draftStartDipX    float32
	draftStartDipY    float32
	draftMovedDip     bool
	draftSuppressSnap bool

	drawing  bool
	draftAnn canvas.Annotation

	movingAnn       bool
	moveStart       canvas.PointF
	moveLast        canvas.PointF
	moveMoved       bool
	moveUndoPushed  bool
	moveFromText    bool
	moveWasSelected bool

	resizingHandle   canvas.HandleKind
	resizeOrigAnn    canvas.Annotation
	resizeUndoPushed bool

	textEditing        bool
	textEditIdx        int
	textEditPt         canvas.PointF
	textEditVal        string
	textEditHandle     ui.Handle
	textEditNeedFocus  bool
	textEditDragging   bool
	textEditDragStartX float32
	textEditDragStartY float32
	textEditDragOrig   canvas.PointF

	maxBlockSize    int
	displayScale    float32 // physical image pixels per logical DIP (e.g. 2.0 on macOS Retina)
	onPushUndo      func()
	onMarkRasterDir func()
}

func (s *annotSession) pxScale() float32 {
	if s == nil || s.displayScale <= 0 {
		return 1
	}
	return s.displayScale
}

func newAnnotSession(maxBlock int, onPushUndo, onMarkDirty func()) annotSession {
	return annotSession{
		strokeWidth:     3,
		rounded:         true,
		fontSize:        22,
		counterSize:     14,
		blockSize:       14,
		loupeZoom:       2.0,
		magneticSnap:    true,
		nextCounter:     1,
		selectedIdx:     -1,
		textEditIdx:     -1,
		maxBlockSize:    maxBlock,
		onPushUndo:      onPushUndo,
		onMarkRasterDir: onMarkDirty,
	}
}

func (s *annotSession) pushUndo() {
	if s.onPushUndo != nil {
		s.onPushUndo()
	}
}

func (s *annotSession) markDirty() {
	if s.onMarkRasterDir != nil {
		s.onMarkRasterDir()
	}
}

func (s *annotSession) activeColor() ui.Color {
	if s.colorIdx < 0 && s.hasCustomColor {
		return s.customColor
	}
	if s.colorIdx < 0 || s.colorIdx >= len(canvas.DefaultPalette) {
		return canvas.DefaultPalette[0].Color
	}
	return canvas.DefaultPalette[s.colorIdx].Color
}

func (s *annotSession) findPaletteIndex(col ui.Color) int {
	for i, sw := range canvas.DefaultPalette {
		if sw.Color == col {
			return i
		}
	}
	s.customColor = col
	s.hasCustomColor = true
	return -1
}

func (s *annotSession) setCustomColor(col ui.Color) {
	col.A = 255
	s.eyedropperActive = false
	for i, sw := range canvas.DefaultPalette {
		if sw.Color == col {
			s.colorIdx = i
			if s.textEditing {
				s.textEditNeedFocus = true
			} else if ann := s.selectedAnn(); ann != nil && ann.Color != col {
				s.pushUndo()
				ann.Color = col
			}
			return
		}
	}
	s.customColor = col
	s.hasCustomColor = true
	s.colorIdx = -1
	if s.textEditing {
		s.textEditNeedFocus = true
	} else if ann := s.selectedAnn(); ann != nil && ann.Color != col {
		s.pushUndo()
		ann.Color = col
	}
}

func (s *annotSession) toggleEyedropper() {
	s.eyedropperActive = !s.eyedropperActive
}

func (s *annotSession) cancelEyedropper() {
	s.eyedropperActive = false
}

func (s *annotSession) selectedAnn() *canvas.Annotation {
	if s.selectedIdx < 0 || s.selectedIdx >= len(s.annotations) {
		return nil
	}
	return &s.annotations[s.selectedIdx]
}

func (s *annotSession) syncPropsFromAnnotation(ann canvas.Annotation) {
	if ann.Kind != canvas.ToolPixelate && ann.Kind != canvas.ToolSpotlight {
		s.colorIdx = s.findPaletteIndex(ann.Color)
	}
	switch ann.Kind {
	case canvas.ToolText:
		s.fontFamily = ann.FontFamily
		s.fontSize = float64(canvas.ClampFontSize(ann.FontSize / s.pxScale()))
		s.filled = ann.Filled
	case canvas.ToolCounter:
		s.counterSize = canvas.CounterRadius(ann) / s.pxScale()
	case canvas.ToolPixelate:
		s.mosaicStyle = ann.MosaicStyle
		if ann.BlockSize >= 6 {
			s.blockSize = math.Max(6, math.Round(float64(ann.BlockSize)/float64(s.pxScale())))
		}
	case canvas.ToolRect, canvas.ToolEllipse:
		if ann.StrokeWidth > 0 {
			s.strokeWidth = ann.StrokeWidth / s.pxScale()
		}
		s.filled = ann.Filled
		s.rounded = ann.Rounded
	case canvas.ToolLoupe:
		s.loupeZoom = canvas.ClampLoupeZoom(ann.LoupeZoom)
		s.loupeRect = ann.LoupeRect
		s.loupePixelated = ann.LoupePixelated
	case canvas.ToolArrow, canvas.ToolLine, canvas.ToolPen, canvas.ToolHighlighter:
		if ann.StrokeWidth > 0 {
			s.strokeWidth = ann.StrokeWidth / s.pxScale()
		}
	}
}

func (s *annotSession) setSelectedAnnotation(idx int) {
	if s.selectedIdx != idx {
		s.sliderUndoAnnID = 0
	}
	s.selectedIdx = idx
	if ann := s.selectedAnn(); ann != nil {
		s.syncPropsFromAnnotation(*ann)
	}
}

func (s *annotSession) deleteAnnotationAt(idx int) {
	if idx < 0 || idx >= len(s.annotations) {
		return
	}
	s.pushUndo()
	deleted := s.annotations[idx]
	s.annotations = append(s.annotations[:idx], s.annotations[idx+1:]...)
	if deleted.Kind == canvas.ToolCounter && deleted.CounterNum == s.nextCounter-1 && s.nextCounter > 1 {
		s.nextCounter--
	}
	if s.selectedIdx == idx {
		s.selectedIdx = -1
	} else if s.selectedIdx > idx {
		s.selectedIdx--
	}
	s.markDirty()
}

// duplicateSelectedAnn clones the currently selected annotation, offsetting it by (dx, dy)
// in image pixels, selects the clone, and returns true if a clone was created.
func (s *annotSession) duplicateSelectedAnn(dx, dy float32) bool {
	ann := s.selectedAnn()
	if ann == nil {
		return false
	}
	s.pushUndo()
	s.nextAnnID++
	cloned := ann.Clone()
	cloned.ID = s.nextAnnID
	if cloned.Kind == canvas.ToolCounter {
		cloned.CounterNum = s.nextCounter
		s.nextCounter++
	}
	cloned.Translate(dx, dy)
	s.annotations = append(s.annotations, cloned)
	s.setSelectedAnnotation(len(s.annotations) - 1)
	if isRasterTool(cloned.Kind) {
		s.markDirty()
	}
	return true
}

// cloneAndStartMovingAnn implements Alt+Drag quick duplication of an existing annotation.
func (s *annotSession) cloneAndStartMovingAnn(idx int, x, y float32) bool {
	if idx < 0 || idx >= len(s.annotations) {
		return false
	}
	s.pushUndo()
	s.nextAnnID++
	cloned := s.annotations[idx].Clone()
	cloned.ID = s.nextAnnID
	if cloned.Kind == canvas.ToolCounter {
		cloned.CounterNum = s.nextCounter
		s.nextCounter++
	}
	s.annotations = append(s.annotations, cloned)
	s.setSelectedAnnotation(len(s.annotations) - 1)
	s.startMovingAnn(true, false, false, x, y)
	if isRasterTool(cloned.Kind) {
		s.markDirty()
	}
	return true
}

func (s *annotSession) isResizingAnn() bool {
	return s.resizingHandle != canvas.HandleNone
}

func (s *annotSession) resetResizeState() {
	s.resizingHandle = canvas.HandleNone
	s.resizeUndoPushed = false
}

func (s *annotSession) selectedHandleAt(ix, iy, tol, zoom float32) canvas.HandleKind {
	ann := s.selectedAnn()
	if ann == nil || s.textEditing {
		return canvas.HandleNone
	}
	return canvas.HitTestAnnotationHandleScaled(*ann, ix, iy, tol, zoom)
}

func (s *annotSession) tryStartSelectedHandleDrag(ix, iy, tol, zoom float32) bool {
	kind := s.selectedHandleAt(ix, iy, tol, zoom)
	if kind == canvas.HandleNone {
		return false
	}
	ann := s.selectedAnn()
	if ann == nil {
		return false
	}
	s.resizingHandle = kind
	s.resizeOrigAnn = ann.Clone()
	s.resizeUndoPushed = false
	return true
}

func (s *annotSession) updateHandleResize(ix, iy float32, shift, alt, dirtyOnMove bool) bool {
	if s.resizingHandle == canvas.HandleNone {
		return false
	}
	ann := s.selectedAnn()
	if ann == nil {
		s.resetResizeState()
		return false
	}
	updated := canvas.ApplyHandleDrag(s.resizeOrigAnn, s.resizingHandle, ix, iy, shift, alt)
	if !s.resizeUndoPushed && (updated.Start != ann.Start || updated.End != ann.End) {
		s.pushUndo()
		s.resizeUndoPushed = true
	}
	*ann = updated
	if dirtyOnMove && isRasterTool(ann.Kind) {
		s.markDirty()
	}
	return true
}

func (s *annotSession) finishHandleResize(canceled bool) {
	if s.resizingHandle == canvas.HandleNone {
		return
	}
	ann := s.selectedAnn()
	if canceled && ann != nil {
		*ann = s.resizeOrigAnn
	}
	needDirty := ann != nil && isRasterTool(ann.Kind)
	s.resetResizeState()
	if needDirty {
		s.markDirty()
	}
}

func (s *annotSession) pushUndoMaybeSlider(annID int, fromSlider bool) {
	if fromSlider && s.sliderUndoAnnID == annID {
		return
	}
	s.pushUndo()
	if fromSlider {
		s.sliderUndoAnnID = annID
	} else {
		s.sliderUndoAnnID = 0
	}
}

func (s *annotSession) applyFontFamily(family string) {
	family = strings.TrimSpace(family)
	s.fontFamily = family
	if ann := s.selectedAnn(); !s.textEditing && ann != nil && ann.Kind == canvas.ToolText && ann.FontFamily != family {
		s.pushUndo()
		ann.FontFamily = family
	}
	if s.textEditing {
		s.textEditNeedFocus = true
	}
}

func (s *annotSession) applyFontSize(fs float32, fromSlider bool) {
	fs = canvas.ClampFontSize(float32(math.Round(float64(fs))))
	s.fontSize = float64(fs)
	pxFS := canvas.ClampFontSizePx(fs * s.pxScale())
	if ann := s.selectedAnn(); !s.textEditing && ann != nil && ann.Kind == canvas.ToolText && ann.FontSize != pxFS {
		s.pushUndoMaybeSlider(ann.ID, fromSlider)
		ann.FontSize = pxFS
	}
}

func (s *annotSession) applyBlockSize(bs int, fromSlider bool) {
	maxB := s.maxBlockSize
	if maxB <= 0 {
		maxB = 36
	}
	bs = winapi.ClampInt(bs, 6, maxB)
	s.blockSize = float64(bs)
	pxBS := max(6, int(math.Round(float64(bs)*float64(s.pxScale()))))
	if ann := s.selectedAnn(); ann != nil && ann.Kind == canvas.ToolPixelate && ann.BlockSize != pxBS {
		s.pushUndoMaybeSlider(ann.ID, fromSlider)
		ann.BlockSize = pxBS
		s.markDirty()
	}
}

func (s *annotSession) applyStrokeWidth(sw float32) {
	s.strokeWidth = sw
	s.sliderUndoAnnID = 0
	pxSW := sw * s.pxScale()
	if ann := s.selectedAnn(); ann != nil {
		switch ann.Kind {
		case canvas.ToolRect, canvas.ToolEllipse, canvas.ToolArrow, canvas.ToolLine, canvas.ToolPen, canvas.ToolHighlighter:
			if ann.StrokeWidth != pxSW {
				s.pushUndo()
				ann.StrokeWidth = pxSW
			}
		}
	}
}

func (s *annotSession) applyCounterSize(r float32) {
	s.counterSize = r
	s.sliderUndoAnnID = 0
	pxR := r * s.pxScale()
	if ann := s.selectedAnn(); ann != nil && ann.Kind == canvas.ToolCounter && canvas.CounterRadius(*ann) != pxR {
		s.pushUndo()
		ann.FontSize = pxR
	}
}

func (s *annotSession) stepActiveSize(activeTool canvas.Tool, delta int) {
	target := activeTool
	if target == canvas.ToolSelect {
		if ann := s.selectedAnn(); ann != nil {
			target = ann.Kind
		}
	}
	switch target {
	case canvas.ToolText:
		s.applyFontSize(canvas.StepFontSize(float32(s.fontSize), delta), false)
	case canvas.ToolCounter:
		steps := canvas.CounterSizeSteps
		curIdx := 1
		for i, st := range steps {
			if math.Abs(float64(s.counterSize-st.Radius)) < 1.5 {
				curIdx = i
				break
			}
		}
		s.applyCounterSize(steps[winapi.ClampInt(curIdx+delta, 0, len(steps)-1)].Radius)
	case canvas.ToolPixelate:
		s.applyBlockSize(int(math.Round(s.blockSize))+delta*2, false)
	case canvas.ToolLoupe:
		next := stepLoupeZoom(s.loupeZoom, delta)
		s.applyLoupeZoom(next)
	case canvas.ToolRect, canvas.ToolEllipse, canvas.ToolArrow, canvas.ToolLine, canvas.ToolPen, canvas.ToolHighlighter:
		s.applyStrokeWidth(canvas.StepStrokeWidth(s.strokeWidth, delta))
	}
}

func (s *annotSession) beginInlineTextNew(x, y float32) {
	s.commitTextEdit()
	s.setSelectedAnnotation(-1)
	s.textEditing = true
	s.textEditIdx = -1
	s.textEditPt = canvas.PointF{X: x, Y: y}
	s.textEditVal = ""
	s.textEditNeedFocus = true
	s.textEditDragging = false
}

func (s *annotSession) beginInlineTextEdit(idx int) bool {
	if idx < 0 || idx >= len(s.annotations) || s.annotations[idx].Kind != canvas.ToolText {
		return false
	}
	s.commitTextEdit()
	ann := s.annotations[idx]
	s.setSelectedAnnotation(-1)
	s.textEditing = true
	s.textEditIdx = idx
	s.textEditPt = ann.Start
	s.textEditVal = ann.Text
	s.syncPropsFromAnnotation(ann)
	s.textEditNeedFocus = true
	s.textEditDragging = false
	return true
}

func (s *annotSession) commitTextEdit() {
	if !s.textEditing {
		return
	}
	val := strings.TrimRight(s.textEditVal, "\r\n")
	idx := s.textEditIdx
	pos := s.textEditPt
	fs := canvas.ClampFontSizePx(canvas.ClampFontSize(float32(math.Round(s.fontSize))) * s.pxScale())

	s.textEditing = false
	s.textEditIdx = -1
	s.textEditVal = ""
	s.textEditNeedFocus = false
	s.textEditDragging = false

	if strings.TrimSpace(val) == "" {
		if idx >= 0 && idx < len(s.annotations) {
			s.pushUndo()
			s.annotations = append(s.annotations[:idx], s.annotations[idx+1:]...)
			s.setSelectedAnnotation(-1)
		}
		return
	}

	s.pushUndo()
	if idx >= 0 && idx < len(s.annotations) {
		ann := &s.annotations[idx]
		ann.Start = pos
		ann.Text = val
		ann.FontFamily = s.fontFamily
		ann.FontSize = fs
		ann.Filled = s.filled
		ann.Color = s.activeColor()
		s.setSelectedAnnotation(idx)
		return
	}

	s.nextAnnID++
	s.annotations = append(s.annotations, canvas.Annotation{
		ID:         s.nextAnnID,
		Kind:       canvas.ToolText,
		Start:      pos,
		Color:      s.activeColor(),
		FontFamily: s.fontFamily,
		FontSize:   fs,
		Filled:     s.filled,
		Text:       val,
	})
	s.setSelectedAnnotation(len(s.annotations) - 1)
}

func (s *annotSession) cancelTextEdit() {
	if !s.textEditing {
		return
	}
	s.textEditing = false
	s.textEditIdx = -1
	s.textEditVal = ""
	s.textEditNeedFocus = false
	s.textEditDragging = false
}

func (s *annotSession) resetMoveState() {
	s.movingAnn = false
	s.moveMoved = false
	s.moveUndoPushed = false
	s.moveFromText = false
	s.moveWasSelected = false
}

func (s *annotSession) startMovingAnn(undoPushed, fromText, wasSel bool, x, y float32) {
	s.movingAnn = true
	s.moveUndoPushed = undoPushed
	s.moveMoved = false
	s.moveFromText = fromText
	s.moveWasSelected = wasSel
	s.moveStart = canvas.PointF{X: x, Y: y}
	s.moveLast = canvas.PointF{X: x, Y: y}
}

func (s *annotSession) moveSelectedAnn(x, y, thresh float32, dirtyOnMove bool) bool {
	ann := s.selectedAnn()
	if !s.movingAnn || ann == nil {
		return false
	}
	if !s.moveMoved {
		if float32(math.Hypot(float64(x-s.moveStart.X), float64(y-s.moveStart.Y))) < thresh {
			return true
		}
		s.moveMoved = true
	}
	dx, dy := x-s.moveLast.X, y-s.moveLast.Y
	if math.Abs(float64(dx)) >= 0.5 || math.Abs(float64(dy)) >= 0.5 {
		if !s.moveUndoPushed {
			s.pushUndo()
			s.moveUndoPushed = true
		}
		ann.Translate(dx, dy)
		s.moveLast = canvas.PointF{X: x, Y: y}
		if dirtyOnMove && isRasterTool(ann.Kind) {
			s.markDirty()
		}
	}
	return true
}

func (s *annotSession) finishMovingAnn(canceled bool) int {
	moved, fromText, wasSel, idx := s.moveMoved, s.moveFromText, s.moveWasSelected, s.selectedIdx
	s.resetMoveState()
	if ann := s.selectedAnn(); ann != nil {
		if isRasterTool(ann.Kind) {
			s.markDirty()
		}
		if !canceled && !moved && fromText && wasSel && ann.Kind == canvas.ToolText {
			return idx
		}
	}
	return -1
}

func isRasterTool(t canvas.Tool) bool {
	return t == canvas.ToolPixelate || t == canvas.ToolSpotlight || t == canvas.ToolLoupe
}

func stepLoupeZoom(cur float32, delta int) float32 {
	cur = canvas.ClampLoupeZoom(cur)
	stops := canvas.LoupeZoomSteps
	idx := 0
	for i, s := range stops {
		if math.Abs(float64(cur-s)) < 0.3 {
			idx = i
			break
		}
	}
	return stops[winapi.ClampInt(idx+delta, 0, len(stops)-1)]
}

func (s *annotSession) applyLoupeZoom(z float32) {
	z = canvas.ClampLoupeZoom(z)
	s.loupeZoom = z
	if ann := s.selectedAnn(); ann != nil && ann.Kind == canvas.ToolLoupe && math.Abs(float64(ann.LoupeZoom-z)) > 0.05 {
		s.pushUndo()
		ann.LoupeZoom = z
		s.markDirty()
	}
}

func (s *annotSession) placeCounter(x, y float32) {
	s.pushUndo()
	s.nextAnnID++
	s.annotations = append(s.annotations, canvas.Annotation{
		ID:         s.nextAnnID,
		Kind:       canvas.ToolCounter,
		Start:      canvas.PointF{X: x, Y: y},
		Color:      s.activeColor(),
		FontSize:   s.counterSize * s.pxScale(),
		CounterNum: s.nextCounter,
	})
	s.nextCounter++
	s.setSelectedAnnotation(len(s.annotations) - 1)
	s.startMovingAnn(true, false, false, x, y)
}

func (s *annotSession) placeMeasure(img *image.RGBA, px, py int, sens float64, selectNew bool) {
	s.placeMeasureAt(img, px, py, image.Point{}, sens, selectNew)
}

func (s *annotSession) placeMeasureAt(img *image.RGBA, px, py int, offset image.Point, sens float64, selectNew bool) {
	m := winapi.MeasureEdges(img, px-offset.X, py-offset.Y, sens)
	if !m.Valid {
		return
	}
	s.pushUndo()
	s.nextAnnID++
	s.annotations = append(s.annotations, canvas.Annotation{
		ID:          s.nextAnnID,
		Kind:        canvas.ToolMeasure,
		Start:       canvas.PointF{X: float32(m.OriginX + offset.X), Y: float32(m.OriginY + offset.Y)},
		Color:       s.activeColor(),
		StrokeWidth: s.pxScale(),
		MeasLeft:    m.Left + offset.X,
		MeasRight:   m.Right + offset.X,
		MeasTop:     m.Top + offset.Y,
		MeasBottom:  m.Bottom + offset.Y,
	})
	if selectNew {
		s.selectedIdx = len(s.annotations) - 1
	}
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
	case canvas.ToolRect, canvas.ToolSpotlight, canvas.ToolHighlighter, canvas.ToolPixelate:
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

func (s *annotSession) invalidateSnapHover() {
	s.snapHoverTarget = smartsnap.Target{}
	s.snapHoverCached = false
	s.arrowSnapTarget = smartsnap.Target{}
}

func (s *annotSession) buildSnapDetectOpts(in snapDetectInput) smartsnap.DetectOptions {
	negOff := image.Pt(-in.offset.X, -in.offset.Y)
	return smartsnap.DetectOptions{
		Region:       in.region,
		ExpandParent: in.mods&ui.Alt != 0,
		OCRWords:     shiftOCRWords(in.ocrWords, negOff),
		OCRLines:     shiftOCRWords(in.ocrLines, negOff),
		UIARects:     shiftRects(in.uiaRects, negOff),
		Scale:        s.pxScale(),
	}
}

func (s *annotSession) updateSnapHover(in snapDetectInput) smartsnap.Target {
	alt := in.mods&ui.Alt != 0
	if in.suppress || !s.magneticSnap || hasPrimaryMod(in.mods) || !toolSupportsSnapHover(in.tool) || in.img == nil {
		s.snapHoverTarget = smartsnap.Target{}
		s.snapHoverCached = false
		return smartsnap.Target{}
	}
	region := in.region
	if region.Empty() {
		region = in.img.Bounds()
	} else {
		region = region.Intersect(in.img.Bounds())
	}
	if region.Empty() {
		s.snapHoverTarget = smartsnap.Target{}
		s.snapHoverCached = false
		return smartsnap.Target{}
	}
	lx := int(math.Round(float64(in.px))) - in.offset.X
	ly := int(math.Round(float64(in.py))) - in.offset.Y
	if !image.Pt(lx, ly).In(region) {
		s.snapHoverTarget = smartsnap.Target{}
		s.snapHoverCached = false
		return smartsnap.Target{}
	}
	if s.snapHoverCached &&
		s.snapHoverTool == in.tool &&
		s.snapHoverAlt == alt &&
		s.snapHoverOffset == in.offset &&
		lx-s.snapHoverPxX > -2 && lx-s.snapHoverPxX < 2 &&
		ly-s.snapHoverPxY > -2 && ly-s.snapHoverPxY < 2 {
		return s.snapHoverTarget
	}

	opts := s.buildSnapDetectOpts(in)
	opts.Region = region
	t := smartsnap.Detect(in.img, lx, ly, opts)
	if t.Valid {
		switch in.tool {
		case canvas.ToolHighlighter:
			if !alt && t.Kind != smartsnap.TargetTextPhrase && t.Kind != smartsnap.TargetTextLine {
				t = smartsnap.Target{}
			}
		case canvas.ToolPixelate:
			if t.Kind != smartsnap.TargetTextPhrase && t.Kind != smartsnap.TargetTextLine && t.Kind != smartsnap.TargetControl {
				t = smartsnap.Target{}
			}
		}
	}
	t = offsetSnapTarget(t, in.offset)
	s.snapHoverTarget = t
	s.snapHoverPxX = lx
	s.snapHoverPxY = ly
	s.snapHoverAlt = alt
	s.snapHoverTool = in.tool
	s.snapHoverOffset = in.offset
	s.snapHoverCached = true
	return t
}

func (s *annotSession) beginDraftWithSnap(tool canvas.Tool, x, y, dipX, dipY float32, mods ui.Modifiers, clearSelection bool, snapIn snapDetectInput) {
	s.draftStartDipX = dipX
	s.draftStartDipY = dipY
	s.draftMovedDip = false
	s.draftSuppressSnap = hasPrimaryMod(mods)
	s.arrowSnapTarget = smartsnap.Target{}
	s.pendingClickSnap = smartsnap.Target{}
	if s.magneticSnap && !s.draftSuppressSnap && toolSupportsSnapHover(tool) && snapIn.img != nil {
		snapIn.tool = tool
		snapIn.mods = mods
		snapIn.px = x
		snapIn.py = y
		s.pendingClickSnap = s.updateSnapHover(snapIn)
	}
	s.beginDraft(tool, x, y, clearSelection)
}

func (s *annotSession) updateDraftWithSnap(x, y, dipX, dipY float32, shift bool, mods ui.Modifiers, snapIn snapDetectInput) {
	if !s.drawing {
		return
	}
	if !s.draftMovedDip && float32(math.Hypot(float64(dipX-s.draftStartDipX), float64(dipY-s.draftStartDipY))) >= 4.0 {
		s.draftMovedDip = true
		s.pendingClickSnap = smartsnap.Target{}
	}
	if s.draftAnn.Kind == canvas.ToolArrow && s.magneticSnap && !shift && !hasPrimaryMod(mods) && snapIn.img != nil {
		opts := s.buildSnapDetectOpts(snapIn)
		opts.ExpandParent = false
		sx := s.draftAnn.Start.X - float32(snapIn.offset.X)
		sy := s.draftAnn.Start.Y - float32(snapIn.offset.Y)
		ex := x - float32(snapIn.offset.X)
		ey := y - float32(snapIn.offset.Y)
		if ax, ay, target, snapped := smartsnap.AnchorArrowTip(snapIn.img, sx, sy, ex, ey, opts); snapped {
			x = ax + float32(snapIn.offset.X)
			y = ay + float32(snapIn.offset.Y)
			s.arrowSnapTarget = offsetSnapTarget(target, snapIn.offset)
		} else {
			s.arrowSnapTarget = smartsnap.Target{}
		}
	} else {
		s.arrowSnapTarget = smartsnap.Target{}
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
			Filled:       s.filled,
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
		bandH := max(float32(14)*pxSc, float32(tr.Dy())+4*pxSc)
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

func (s *annotSession) finishDraftOrClickWithSnap(canceled, altLine bool, mods ui.Modifiers, clipBounds image.Rectangle, words, lines []winapi.OCRWord, selectNew bool) {
	snapTarget := s.pendingClickSnap
	movedDip := s.draftMovedDip
	suppressSnap := s.draftSuppressSnap || hasPrimaryMod(mods)
	s.pendingClickSnap = smartsnap.Target{}
	s.arrowSnapTarget = smartsnap.Target{}
	s.draftMovedDip = false
	s.draftSuppressSnap = false

	if canceled {
		s.drawing = false
		return
	}

	kind := s.draftAnn.Kind
	if !movedDip && s.magneticSnap && !suppressSnap && snapTarget.Valid && toolSupportsSnapHover(kind) {
		if kind == canvas.ToolPixelate {
			s.drawing = false
			sx, sy := s.draftAnn.Start.X, s.draftAnn.Start.Y
			if hit := hitRedactionAnnotation(s.annotations, sx, sy); hit >= 0 {
				s.deleteAnnotationAt(hit)
				return
			}
			if word, ok, _ := findRedactWordAt(words, lines, altLine, sx, sy); ok {
				s.nextAnnID++
				if ann, valid := makeWordRedactionAnnotation(word, clipBounds, kind, s.mosaicStyle, int(math.Round(s.blockSize)), s.nextAnnID); valid {
					s.pushUndo()
					s.annotations = append(s.annotations, ann)
					if selectNew {
						s.selectedIdx = len(s.annotations) - 1
					}
					s.markDirty()
				}
				return
			}
			padX, padY := 2, 2
			if snapTarget.Kind == smartsnap.TargetTextPhrase || snapTarget.Kind == smartsnap.TargetTextLine {
				h := max(1, snapTarget.TightRect.Dy())
				padX, padY = max(3, h/6), max(2, h/8)
			}
			s.nextAnnID++
			bs := max(6, int(math.Round(s.blockSize*float64(s.pxScale()))))
			if ann, valid := makeRedactAnnotation(snapTarget.TightRect, clipBounds, padX, padY, kind, s.mosaicStyle, bs, s.nextAnnID); valid {
				s.pushUndo()
				s.annotations = append(s.annotations, ann)
				if selectNew {
					s.selectedIdx = len(s.annotations) - 1
				}
				s.markDirty()
			}
			return
		}
		if ann, ok := s.makeSnappedAnnotation(kind, snapTarget); ok {
			s.drawing = false
			s.pushUndo()
			s.annotations = append(s.annotations, ann)
			if selectNew {
				s.selectedIdx = len(s.annotations) - 1
				if ann.Kind == canvas.ToolRect {
					s.rounded = ann.Rounded
				}
			}
			if isRasterTool(kind) {
				s.markDirty()
			}
			return
		}
	}

	s.finishDraftOrClickRedact(canceled, altLine, clipBounds, words, lines, selectNew)
}

func (s *annotSession) beginDraft(tool canvas.Tool, x, y float32, clearSelection bool) {
	s.drawing = true
	if clearSelection {
		s.selectedIdx = -1
	}
	s.nextAnnID++
	pt := canvas.PointF{X: x, Y: y}
	s.draftAnn = canvas.Annotation{
		ID:             s.nextAnnID,
		Kind:           tool,
		Start:          pt,
		End:            pt,
		Color:          s.activeColor(),
		StrokeWidth:    s.strokeWidth * s.pxScale(),
		Filled:         s.filled,
		Rounded:        s.rounded,
		BlockSize:      max(6, int(math.Round(s.blockSize*float64(s.pxScale())))),
		MosaicStyle:    s.mosaicStyle,
		LoupeZoom:      canvas.ClampLoupeZoom(s.loupeZoom),
		LoupeRect:      s.loupeRect,
		LoupePixelated: s.loupePixelated,
	}
	if tool == canvas.ToolPen || tool == canvas.ToolHighlighter {
		s.draftAnn.Points = []canvas.PointF{pt}
	}
}

func (s *annotSession) updateDraft(x, y float32, shift bool) {
	if shift {
		x, y = snapConstrainedEndpoint(s.draftAnn.Kind, s.draftAnn.Start, x, y)
	}
	s.draftAnn.End = canvas.PointF{X: x, Y: y}
	if s.draftAnn.Kind == canvas.ToolPen || s.draftAnn.Kind == canvas.ToolHighlighter {
		pts := s.draftAnn.Points
		last := pts[len(pts)-1]
		if math.Hypot(float64(x-last.X), float64(y-last.Y)) >= 2.0 {
			s.draftAnn.Points = append(pts, canvas.PointF{X: x, Y: y})
		}
	}
}

func (s *annotSession) finishDraftOrClickRedact(canceled, altLine bool, clipBounds image.Rectangle, words, lines []winapi.OCRWord, selectNew bool) {
	s.drawing = false
	if canceled {
		return
	}
	minX, minY, maxX, maxY := s.draftAnn.Bounds()
	isRedact := s.draftAnn.Kind == canvas.ToolPixelate
	clickTol := float32(3)
	if isRedact {
		clickTol = 5
	}
	if maxX-minX >= clickTol || maxY-minY >= clickTol || len(s.draftAnn.Points) >= 2 {
		s.pushUndo()
		s.annotations = append(s.annotations, s.draftAnn)
		if selectNew {
			s.selectedIdx = len(s.annotations) - 1
		}
		if isRasterTool(s.draftAnn.Kind) {
			s.markDirty()
		}
		return
	}
	if !isRedact {
		return
	}
	// One-click toggle: clicking an existing mosaic/blur block removes it;
	// otherwise clicking a recognized OCR word (or Alt+line) tightly redacts it.
	sx, sy := s.draftAnn.Start.X, s.draftAnn.Start.Y
	if hit := hitRedactionAnnotation(s.annotations, sx, sy); hit >= 0 {
		s.deleteAnnotationAt(hit)
	} else if word, ok, _ := findRedactWordAt(words, lines, altLine, sx, sy); ok {
		s.nextAnnID++
		if ann, valid := makeWordRedactionAnnotation(word, clipBounds, s.draftAnn.Kind, s.mosaicStyle, int(math.Round(s.blockSize)), s.nextAnnID); valid {
			s.pushUndo()
			s.annotations = append(s.annotations, ann)
			if selectNew {
				s.selectedIdx = len(s.annotations) - 1
			}
			s.markDirty()
		}
	}
}

func (s *annotSession) drawAnnotationsAndRedactHints(
	pt *ui.Painter,
	ox, oy, scaleX, scaleY float32,
	activeTool canvas.Tool,
	liveOCRActive, hoverValid bool,
	hoverRemoveIdx int,
	hoverWord winapi.OCRWord,
	hasHoverWord, hoverWordIsLine bool,
) {
	scale := (scaleX + scaleY) * 0.5
	for i, a := range s.annotations {
		if s.textEditing && i == s.textEditIdx {
			continue
		}
		isResizingPreview := i == s.selectedIdx && s.isResizingAnn() && isRasterTool(a.Kind)
		canvas.DrawAnnotationLive(pt, a, ox, oy, scale, i == s.selectedIdx, isResizingPreview)
	}
	if s.drawing {
		if !s.draftMovedDip && !s.draftSuppressSnap && s.pendingClickSnap.Valid && toolSupportsSnapHover(s.draftAnn.Kind) {
			drawMagneticPreview(pt, s.pendingClickSnap, s.draftAnn.Kind, ox, oy, scaleX, scaleY, s.activeColor(), s.pxScale())
		} else {
			canvas.DrawAnnotationLive(pt, s.draftAnn, ox, oy, scale, false, true)
			if s.draftAnn.Kind == canvas.ToolArrow && s.arrowSnapTarget.Valid {
				tr := s.arrowSnapTarget.TightRect
				ar := ui.Rect{
					X: ox + float32(tr.Min.X)*scaleX,
					Y: oy + float32(tr.Min.Y)*scaleY,
					W: float32(tr.Dx()) * scaleX,
					H: float32(tr.Dy()) * scaleY,
				}
				rad := min(s.arrowSnapTarget.CornerRadius*scale, min(ar.W, ar.H)*0.5)
				pt.Stroke(ar, s.activeColor().Alpha(0.75), rad, 1.0)
			}
		}
	}
	if !liveOCRActive && !s.drawing && !s.movingAnn && !s.isResizingAnn() && hoverValid {
		if activeTool == canvas.ToolPixelate {
			if hoverRemoveIdx >= 0 && hoverRemoveIdx < len(s.annotations) {
				minX, minY, maxX, maxY := s.annotations[hoverRemoveIdx].Bounds()
				drawRedactionRemoveHint(pt, ui.Rect{
					X: ox + minX*scaleX, Y: oy + minY*scaleY,
					W: (maxX - minX) * scaleX, H: (maxY - minY) * scaleY,
				})
			} else if hasHoverWord {
				drawWordRedactHint(pt, ui.Rect{
					X: ox + float32(hoverWord.Rect.Min.X-3)*scaleX,
					Y: oy + float32(hoverWord.Rect.Min.Y-2)*scaleY,
					W: float32(hoverWord.Rect.Dx()+6) * scaleX,
					H: float32(hoverWord.Rect.Dy()+4) * scaleY,
				}, hoverWordIsLine)
			} else if s.magneticSnap && s.snapHoverTarget.Valid && s.snapHoverTool == canvas.ToolPixelate {
				drawMagneticPreview(pt, s.snapHoverTarget, canvas.ToolPixelate, ox, oy, scaleX, scaleY, s.activeColor(), s.pxScale())
			}
		} else if s.magneticSnap && toolSupportsSnapHover(activeTool) && s.snapHoverTarget.Valid && s.snapHoverTool == activeTool {
			drawMagneticPreview(pt, s.snapHoverTarget, activeTool, ox, oy, scaleX, scaleY, s.activeColor(), s.pxScale())
		}
	}
}

func drawMagneticPreview(pt *ui.Painter, target smartsnap.Target, tool canvas.Tool, ox, oy, scaleX, scaleY float32, activeColor ui.Color, pxScale float32) {
	if !target.Valid {
		return
	}
	viewScale := (scaleX + scaleY) * 0.5
	switch tool {
	case canvas.ToolRect:
		r := ui.Rect{
			X: ox + float32(target.Rect.Min.X)*scaleX,
			Y: oy + float32(target.Rect.Min.Y)*scaleY,
			W: float32(target.Rect.Dx()) * scaleX,
			H: float32(target.Rect.Dy()) * scaleY,
		}
		rad := min(target.CornerRadius*viewScale, min(r.W, r.H)*0.5)
		pt.Fill(r, activeColor.Alpha(0.08), rad)
		pt.StrokeDashed(r, activeColor.Alpha(0.85), rad, 1.25)
		arm := min(float32(6), min(r.W, r.H)*0.35)
		if arm >= 2 {
			drawCornerBrackets(pt, r.X, r.Y, r.X+r.W, r.Y+r.H, arm, min(rad, arm), 1.75, activeColor)
		}
	case canvas.ToolSpotlight:
		r := ui.Rect{
			X: ox + float32(target.Rect.Min.X)*scaleX,
			Y: oy + float32(target.Rect.Min.Y)*scaleY,
			W: float32(target.Rect.Dx()) * scaleX,
			H: float32(target.Rect.Dy()) * scaleY,
		}
		radPx := max(6*pxScale, target.CornerRadius)
		rad := min(radPx*viewScale, min(r.W, r.H)*0.5)
		pt.Fill(r, ui.RGBA(255, 255, 255, 0.08), rad)
		pt.StrokeDashed(r, ui.RGBA(255, 255, 255, 0.65), rad, 1.25)
		arm := min(float32(6), min(r.W, r.H)*0.35)
		if arm >= 2 {
			drawCornerBrackets(pt, r.X, r.Y, r.X+r.W, r.Y+r.H, arm, min(rad, arm), 1.6, activeColor.Alpha(0.9))
		}
	case canvas.ToolHighlighter:
		tr := target.TightRect
		if tr.Dx() < 2 || tr.Dy() < 2 {
			tr = target.Rect
		}
		padX := 2 * pxScale
		padY := 2 * pxScale
		bandH := max(float32(14)*pxScale, float32(tr.Dy())+2*padY) * scaleY
		midY := oy + float32(tr.Min.Y+tr.Max.Y)*0.5*scaleY
		r := ui.Rect{
			X: ox + (float32(tr.Min.X)-padX)*scaleX,
			Y: midY - bandH*0.5,
			W: (float32(tr.Dx()) + 2*padX) * scaleX,
			H: bandH,
		}
		pt.Fill(r, activeColor.Alpha(0.24), min(r.H*0.35, 6))
	case canvas.ToolPixelate:
		tr := target.TightRect
		if tr.Dx() < 2 || tr.Dy() < 2 {
			tr = target.Rect
		}
		padX, padY := float32(0), float32(0)
		isLine := target.Kind == smartsnap.TargetTextLine
		if target.Kind == smartsnap.TargetTextPhrase || isLine {
			padX, padY = 3, 2
		}
		drawWordRedactHint(pt, ui.Rect{
			X: ox + (float32(tr.Min.X)-padX)*scaleX,
			Y: oy + (float32(tr.Min.Y)-padY)*scaleY,
			W: (float32(tr.Dx()) + padX*2) * scaleX,
			H: (float32(tr.Dy()) + padY*2) * scaleY,
		}, isLine)
	}
}

type inlineTextEditorConfig struct {
	keyPrefix  string
	left, top  float32
	boxW, minH float32
	maxWrapW   float32
	fontSize   float32
	accent     ui.Color
	clampDrag  func(orig canvas.PointF, dxDip, dyDip float32) canvas.PointF
}

func (s *annotSession) renderInlineTextEditorWidget(c *ui.Context, cfg inlineTextEditorConfig) {
	const gripW float32 = 16
	accentCol := s.activeColor()
	txtCol := accentCol
	bgCol := canvas.InlineEditorBackdrop(accentCol)
	if s.filled {
		bgCol = accentCol.Alpha(0.95)
		txtCol = canvas.ContrastInk(accentCol)
	}

	wrap := ui.Row(c.Key(cfg.keyPrefix+"-wrap")).
		Absolute().Left(cfg.left).Top(cfg.top).MinWidth(164).MaxWidth(cfg.maxWrapW).
		Padding(2, 6, 2, 4).Gap(2).
		Radius(8).Background(bgCol).Border(1.5, cfg.accent).
		AlignItems(ui.Start).
		Cursor(ui.CursorMove)

	wrap.HandleInput(func(ev ui.InputEvent) bool {
		switch ev.Kind {
		case ui.InputPointerDown:
			if ev.Button != 0 {
				return false
			}
			s.textEditDragging = true
			s.textEditDragStartX, s.textEditDragStartY = cfg.left+ev.X, cfg.top+ev.Y
			s.textEditDragOrig = s.textEditPt
			return true
		case ui.InputPointerMove:
			if !s.textEditDragging {
				return false
			}
			s.textEditPt = cfg.clampDrag(s.textEditDragOrig, cfg.left+ev.X-s.textEditDragStartX, cfg.top+ev.Y-s.textEditDragStartY)
			return true
		case ui.InputPointerUp:
			if s.textEditDragging {
				s.textEditDragging = false
				s.textEditNeedFocus = true
				return true
			}
		}
		return false
	})

	wrap.Children(func() {
		dotCol := txtCol.Alpha(0.55)
		gripTop := max(float32(0), (cfg.fontSize*1.25-24)*0.5)
		ui.Box(c.Key(cfg.keyPrefix+"-grip")).Size(gripW, 24).Margin(gripTop, 0, 0, 0).Shrink(0).PassThrough().Draw(func(pt *ui.Painter, r ui.Rect) {
			drawInlineTextGrip(pt, r, dotCol)
		})

		placeholder := "输入文字… (Enter 确认，Shift+Enter 换行)"
		if isMacOS {
			placeholder = "输入文字… (↩ 确认，⇧↩ 换行)"
		}
		ta := ui.TextArea(c.Key(cfg.keyPrefix), &s.textEditVal).
			Bind(&s.textEditHandle).
			Width(cfg.boxW).MinHeight(cfg.minH).
			Padding(2, 6, 2, 4).
			FontSize(cfg.fontSize).FontWeight(700).TextColor(txtCol).
			Background(ui.Transparent).Border(0, ui.Transparent).
			Cursor(ui.CursorText).
			Placeholder(placeholder).
			PlaceholderColor(txtCol.Alpha(0.55))
		if s.fontFamily != "" {
			ta.Font(s.fontFamily)
		}

		ta.OnTextKey(func(k ui.TextKey) bool {
			if k.Key == ui.KeyEscape {
				s.cancelTextEdit()
				return true
			}
			if hasPrimaryMod(k.Mods) && (k.Key == ui.KeyMinus || k.Key == ui.KeyBracketLeft) {
				s.applyFontSize(canvas.StepFontSize(float32(s.fontSize), -1), false)
				return true
			}
			if hasPrimaryMod(k.Mods) && (k.Key == ui.KeyEqual || k.Key == ui.KeyBracketRight) {
				s.applyFontSize(canvas.StepFontSize(float32(s.fontSize), 1), false)
				return true
			}
			if k.Key == ui.KeyEnter && k.Mods&ui.Shift == 0 {
				s.textEditVal = k.Text()
				s.commitTextEdit()
				return true
			}
			return false
		})
	})

	if s.textEditNeedFocus && !s.textEditDragging {
		s.textEditHandle.Focus(c)
		s.textEditNeedFocus = false
	}
}

// subBarTheme adapts Studio and Overlay contextual toolbars into one shared renderer.
type subBarTheme struct {
	inks           glasswork.InkColors
	scopePrefix    string
	smartRedactAcc string
	onSwitchTool   func(canvas.Tool)
}

func (s *annotSession) renderColorDots(c *ui.Context, th subBarTheme) {
	ui.Row(c).Gap(5).AlignItems(ui.Center).Children(func() {
		for i, sw := range canvas.DefaultPalette {
			active := s.colorIdx == i
			ring := ui.Box(c).Size(22, 22).Radius(11).Center().
				Role(ui.RoleButton).Label(sw.Name).
				Cursor(ui.CursorPointer)
			glasswork.AttachTooltip(c, ring, sw.Name)
			glasswork.ApplyLiquidButton(ring, glasswork.CompactButtonOpts())
			ring.Children(func() {
				if active {
					glasswork.SlidingRingLens(c, th.scopePrefix+"-color", 11, th.inks.Accent)
				}
				ui.Box(c).Size(14, 14).Radius(7).Background(sw.Color).Border(1, canvas.PillBorderColor(sw.Color))
			})
			if ring.Clicked() {
				s.colorIdx = i
				s.eyedropperActive = false
				if s.textEditing {
					s.textEditNeedFocus = true
				} else if ann := s.selectedAnn(); ann != nil {
					s.pushUndo()
					ann.Color = sw.Color
				}
			}
		}
		if s.hasCustomColor {
			active := s.colorIdx < 0
			ring := ui.Box(c.Key(th.scopePrefix+"-custom-color")).Size(22, 22).Radius(11).Center().
				Role(ui.RoleButton).Label("吸取色").
				Cursor(ui.CursorPointer)
			glasswork.AttachTooltip(c, ring, fmt.Sprintf("已吸取色 #%02X%02X%02X", s.customColor.R, s.customColor.G, s.customColor.B))
			glasswork.ApplyLiquidButton(ring, glasswork.CompactButtonOpts())
			ring.Children(func() {
				if active {
					glasswork.SlidingRingLens(c, th.scopePrefix+"-color", 11, th.inks.Accent)
				}
				ui.Box(c).Size(14, 14).Radius(7).Background(s.customColor).Border(1, canvas.PillBorderColor(s.customColor))
			})
			if ring.Clicked() {
				s.colorIdx = -1
				s.eyedropperActive = false
				if s.textEditing {
					s.textEditNeedFocus = true
				} else if ann := s.selectedAnn(); ann != nil {
					s.pushUndo()
					ann.Color = s.customColor
				}
			}
		}
		pipeBtn := ui.Box(c.Key(th.scopePrefix+"-eyedropper")).Size(22, 22).Radius(11).Center().
			Role(ui.RoleButton).Label("吸管取色").
			Cursor(ui.CursorPointer)
		glasswork.AttachTooltip(c, pipeBtn, "从画面吸取颜色 (I)")
		pipeFg := th.inks.Secondary
		if s.eyedropperActive {
			pipeBtn.Background(th.inks.AccentFill).Border(1, th.inks.AccentBorder)
			pipeFg = th.inks.Accent
		} else if pipeBtn.Hovered() {
			pipeBtn.Background(th.inks.Hover)
			pipeFg = th.inks.Primary
		}
		pipeBtn.Transition(ui.ElementTransition{Colors: true, Animation: &glasswork.AnimColorFade})
		glasswork.ApplyLiquidButton(pipeBtn, glasswork.CompactButtonOpts())
		pipeBtn.Children(func() {
			ui.Icon(c, icons.Pipette.For(s.eyedropperActive || pipeBtn.Pressed())).
				Size(13.5, 13.5).TextColor(pipeFg).ContentTransition(glasswork.ContentIcon)
		})
		if pipeBtn.Clicked() {
			s.toggleEyedropper()
		}
	})
}

func (s *annotSession) renderStrokeDots(c *ui.Context, th subBarTheme) {
	ui.Row(c).Gap(4).AlignItems(ui.Center).Children(func() {
		for _, st := range canvas.StrokeWidthSteps {
			active := math.Abs(float64(s.strokeWidth-st.Width)) < 0.3
			btn := ui.Box(c).Size(24, 24).Radius(12).Center().
				Role(ui.RoleButton).Label(st.Label).
				Cursor(ui.CursorPointer)
			glasswork.AttachTooltip(c, btn, fmt.Sprintf("%s (%.0fpx · [ / ])", st.Label, st.Width))
			if !active && btn.Hovered() {
				btn.Background(th.inks.Hover)
			}
			btn.Transition(ui.ElementTransition{Colors: true, Animation: &glasswork.AnimColorFade})
			glasswork.ApplyLiquidButton(btn, glasswork.CompactButtonOpts())
			btn.Children(func() {
				if active {
					glasswork.SlidingAccentLens(c, th.scopePrefix+"-stroke", 12, th.inks.AccentFill, th.inks.AccentBorder)
				}
				dotCol := th.inks.Secondary
				if active {
					dotCol = th.inks.Accent
				}
				ui.Box(c).Size(st.Dot, st.Dot).Radius(st.Dot / 2).Background(dotCol)
			})
			if btn.Clicked() {
				s.applyStrokeWidth(st.Width)
			}
		}
	})
}

var mosaicStyleOrder = []canvas.MosaicStyle{
	canvas.MosaicCrystal,
	canvas.MosaicBlur,
	canvas.MosaicPixel,
	canvas.MosaicRedact,
}

func mosaicStyleTooltip(st canvas.MosaicStyle) string {
	switch st {
	case canvas.MosaicBlur:
		return "高斯模糊"
	case canvas.MosaicPixel:
		return "经典像素马赛克"
	case canvas.MosaicRedact:
		return "纯色块完全遮盖"
	default:
		return "磨砂晶格马赛克"
	}
}

func (s *annotSession) renderMosaicControls(c *ui.Context, th subBarTheme, sliderW float32, busy bool, onSelectStyle func(canvas.MosaicStyle), onSmartRedact func()) {
	ui.Row(c).Gap(4).AlignItems(ui.Center).Children(func() {
		for _, st := range mosaicStyleOrder {
			if glassChipScopedTip(c, th.inks, st.Name(), mosaicStyleTooltip(st), s.mosaicStyle == st, th.scopePrefix+"-mosaic-style") {
				onSelectStyle(st)
				s.mosaicStyle = st
				if ann := s.selectedAnn(); ann != nil && ann.Kind == canvas.ToolPixelate {
					ann.MosaicStyle = st
					s.markDirty()
				}
			}
		}
	})
	if s.mosaicStyle != canvas.MosaicRedact {
		glassSep(c, th.inks)
		tip := "马赛克粒度"
		if s.mosaicStyle == canvas.MosaicBlur {
			tip = "模糊强度"
		}
		prevBS := int(math.Round(s.blockSize))
		sl := ui.Slider(c, &s.blockSize, 6, float64(s.maxBlockSize)).Width(sliderW).Label(tip)
		glasswork.AttachTooltip(c, sl, tip)
		if curBS := int(math.Round(s.blockSize)); curBS != prevBS {
			s.applyBlockSize(curBS, true)
		}
		ui.Textf(c, "%d px", int(math.Round(s.blockSize))).
			FontSize(11.5).FontWeight(600).TextColor(th.inks.Primary).SingleLine().Shrink(0).
			ContentTransition(glasswork.ContentNumeric)
	}
	glassSep(c, th.inks)
	s.renderMagneticSnapChip(c, th)
	smartLabel := "智能打码"
	if busy {
		smartLabel = "扫描中…"
	}
	smartBtn := ui.Row(c.Key(th.scopePrefix+"-smart-redact")).
		Height(26).Padding(0, 10, 0, 8).Gap(5).Radius(13).
		AlignItems(ui.Center).Shrink(0).
		Role(ui.RoleButton).Label("智能打码").
		Cursor(ui.CursorPointer)
	glasswork.AttachTooltip(c, smartBtn, FormatHotkeyTooltip("离线识别并打码敏感信息", th.smartRedactAcc))
	sFg := th.inks.Accent
	if busy {
		smartBtn.Background(th.inks.AccentFill).Border(1, th.inks.AccentBorder).Opacity(0.75)
	} else if smartBtn.Hovered() {
		smartBtn.Background(th.inks.AccentFill).Border(1, th.inks.AccentBorder)
	} else {
		smartBtn.Background(th.inks.Hover).Border(1, th.inks.Hairline)
		sFg = th.inks.Primary
	}
	smartBtn.Transition(ui.ElementTransition{Colors: true, Animation: &glasswork.AnimColorFade})
	glasswork.ApplyLiquidButton(smartBtn, glasswork.CompactButtonOpts())
	smartBtn.Children(func() {
		ui.Icon(c, icons.SmartRedact.For(busy || smartBtn.Hovered() || smartBtn.Pressed())).
			Size(14.5, 14.5).TextColor(sFg).Shrink(0).ContentTransition(glasswork.ContentIcon)
		ui.Text(c, smartLabel).FontSize(11.5).FontWeight(600).TextColor(sFg).SingleLine().Shrink(0)
	})
	if smartBtn.Clicked() && !busy {
		onSmartRedact()
	}
}

func (s *annotSession) renderTextControls(c *ui.Context, th subBarTheme, sliderW float32) {
	if glassStepBtn(c, th.inks, "−", "减小字号", "减小字号 ([)") {
		s.applyFontSize(canvas.StepFontSize(float32(s.fontSize), -1), false)
		if s.textEditing {
			s.textEditNeedFocus = true
		}
	}
	prevFS := int(math.Round(s.fontSize))
	fsSlider := ui.Slider(c, &s.fontSize, float64(canvas.MinFontSize), float64(canvas.MaxFontSize)).
		Width(sliderW).Label("字号")
	glasswork.AttachTooltip(c, fsSlider, "调整字号 (12~72 px，快捷键 [ / ])")
	if curFS := int(math.Round(s.fontSize)); curFS != prevFS {
		s.applyFontSize(float32(curFS), true)
	}
	if glassStepBtn(c, th.inks, "+", "增大字号", "增大字号 (])") {
		s.applyFontSize(canvas.StepFontSize(float32(s.fontSize), 1), false)
		if s.textEditing {
			s.textEditNeedFocus = true
		}
	}
	ui.Textf(c, "%d px", int(math.Round(s.fontSize))).
		FontSize(11.5).FontWeight(600).TextColor(th.inks.Primary).SingleLine().Shrink(0).
		ContentTransition(glasswork.ContentNumeric)
	glassSep(c, th.inks)
	if glassChipTip(c, th.inks, "底色", "为文字添加色块背景", s.filled) {
		s.filled = !s.filled
		if ann := s.selectedAnn(); !s.textEditing && ann != nil && ann.Kind == canvas.ToolText {
			s.pushUndo()
			ann.Filled = s.filled
		}
		if s.textEditing {
			s.textEditNeedFocus = true
		}
	}
	glassSep(c, th.inks)
	s.renderColorDots(c, th)
}

func (s *annotSession) renderLoupeControls(c *ui.Context, th subBarTheme) {
	ui.Row(c).Gap(4).AlignItems(ui.Center).Children(func() {
		for _, z := range canvas.LoupeZoomSteps {
			active := math.Abs(float64(canvas.ClampLoupeZoom(s.loupeZoom)-z)) < 0.2
			if glassChipScopedTip(c, th.inks, fmt.Sprintf("%.0f×", z), fmt.Sprintf("放大 %.0f 倍", z), active, th.scopePrefix+"-loupe-zoom") {
				s.applyLoupeZoom(z)
			}
		}
	})
	glassSep(c, th.inks)
	ui.Row(c).Gap(4).AlignItems(ui.Center).Children(func() {
		if glassChipScopedTip(c, th.inks, "圆形", "圆形放大镜", !s.loupeRect, th.scopePrefix+"-loupe-shape") {
			s.loupeRect = false
			if ann := s.selectedAnn(); ann != nil && ann.Kind == canvas.ToolLoupe && ann.LoupeRect {
				s.pushUndo()
				ann.LoupeRect = false
				s.markDirty()
			}
		}
		if glassChipScopedTip(c, th.inks, "方形", "圆角方形放大镜", s.loupeRect, th.scopePrefix+"-loupe-shape") {
			s.loupeRect = true
			if ann := s.selectedAnn(); ann != nil && ann.Kind == canvas.ToolLoupe && !ann.LoupeRect {
				s.pushUndo()
				ann.LoupeRect = true
				s.markDirty()
			}
		}
	})
	glassSep(c, th.inks)
	if glassChipTip(c, th.inks, "像素格", "关闭平滑缩放，按原像素锐利放大", s.loupePixelated) {
		s.loupePixelated = !s.loupePixelated
		if ann := s.selectedAnn(); ann != nil && ann.Kind == canvas.ToolLoupe {
			s.pushUndo()
			ann.LoupePixelated = s.loupePixelated
			s.markDirty()
		}
	}
	glassSep(c, th.inks)
	s.renderColorDots(c, th)
}

func (s *annotSession) renderCounterControls(c *ui.Context, th subBarTheme) {
	ui.Row(c).Gap(4).AlignItems(ui.Center).Children(func() {
		for _, st := range canvas.CounterSizeSteps {
			active := math.Abs(float64(s.counterSize-st.Radius)) < 1.5
			if glassChipScoped(c, th.inks, st.Label, active, th.scopePrefix+"-counter-size") {
				s.applyCounterSize(st.Radius)
			}
		}
	})
	glassSep(c, th.inks)
	ui.Textf(c, "#%d", s.nextCounter).
		FontSize(12).FontWeight(700).TextColor(th.inks.Primary).SingleLine().Shrink(0).
		ContentTransition(glasswork.ContentNumeric)
	if glassChipTip(c, th.inks, "重置", "将下一个序号重置为 1", false) {
		s.nextCounter = 1
	}
	glassSep(c, th.inks)
	s.renderColorDots(c, th)
}

func (s *annotSession) renderMagneticSnapChip(c *ui.Context, th subBarTheme) {
	if glassChipTip(c, th.inks, "磁吸", "智能吸附按钮、卡片与文字行（按住 Alt 扩大层级，按住 "+primaryModLabel+" 临时关闭）", s.magneticSnap) {
		s.magneticSnap = !s.magneticSnap
		if !s.magneticSnap {
			s.invalidateSnapHover()
		}
	}
}

var cutoutSeamOrder = []struct {
	style cutout.SeamStyle
	tip   string
}{
	{cutout.SeamCrease, "沿折叠处保留折痕线"},
	{cutout.SeamTear, "沿折叠处渲染微锯齿撕线"},
	{cutout.SeamNone, "无缝拼接，不绘制接缝"},
}

var cutoutAxisOrder = []struct {
	mode  cutout.AxisMode
	label string
	tip   string
}{
	{cutout.AxisAuto, "自动", "根据拖拽方向自动判断横折或竖折（按住 Alt 翻转）"},
	{cutout.AxisForceHoriz, "横折", "强制移除横向行带并上下折叠"},
	{cutout.AxisForceVert, "竖折", "强制移除纵向列带并左右折叠"},
}

func (s *annotSession) renderCutoutControls(c *ui.Context, th subBarTheme) {
	ui.Row(c).Gap(4).AlignItems(ui.Center).Children(func() {
		for _, item := range cutoutSeamOrder {
			if glassChipScopedTip(c, th.inks, item.style.Name(), item.tip, s.cutoutSeam == item.style, th.scopePrefix+"-cutout-seam") {
				s.cutoutSeam = item.style
			}
		}
	})
	glassSep(c, th.inks)
	ui.Row(c).Gap(4).AlignItems(ui.Center).Children(func() {
		for _, item := range cutoutAxisOrder {
			if glassChipScopedTip(c, th.inks, item.label, item.tip, s.cutoutAxisMode == item.mode, th.scopePrefix+"-cutout-axis") {
				s.cutoutAxisMode = item.mode
			}
		}
	})
}

func (s *annotSession) renderShapeOptionChips(c *ui.Context, th subBarTheme, activeTool canvas.Tool) {
	if activeTool == canvas.ToolArrow || activeTool == canvas.ToolLine {
		if th.onSwitchTool != nil {
			glassSep(c, th.inks)
			ui.Row(c).Gap(4).AlignItems(ui.Center).Children(func() {
				if glassChipScoped(c, th.inks, "箭头", activeTool == canvas.ToolArrow, th.scopePrefix+"-arrow-kind") {
					th.onSwitchTool(canvas.ToolArrow)
					if ann := s.selectedAnn(); ann != nil && ann.Kind == canvas.ToolLine {
						s.pushUndo()
						ann.Kind = canvas.ToolArrow
					}
				}
				if glassChipScoped(c, th.inks, "直线", activeTool == canvas.ToolLine, th.scopePrefix+"-arrow-kind") {
					th.onSwitchTool(canvas.ToolLine)
					if ann := s.selectedAnn(); ann != nil && ann.Kind == canvas.ToolArrow {
						s.pushUndo()
						ann.Kind = canvas.ToolLine
					}
				}
			})
		}
		if activeTool == canvas.ToolArrow {
			glassSep(c, th.inks)
			s.renderMagneticSnapChip(c, th)
		}
		return
	}
	if activeTool == canvas.ToolHighlighter {
		glassSep(c, th.inks)
		s.renderMagneticSnapChip(c, th)
		return
	}
	if activeTool != canvas.ToolRect && activeTool != canvas.ToolEllipse {
		return
	}
	glassSep(c, th.inks)
	if glassChipTip(c, th.inks, "填充", "开启或关闭半透明填充", s.filled) {
		s.filled = !s.filled
		if ann := s.selectedAnn(); ann != nil && (ann.Kind == canvas.ToolRect || ann.Kind == canvas.ToolEllipse) {
			s.pushUndo()
			ann.Filled = s.filled
		}
	}
	if activeTool == canvas.ToolRect {
		if glassChipTip(c, th.inks, "圆角", "开启或关闭矩形圆角", s.rounded) {
			s.rounded = !s.rounded
			if ann := s.selectedAnn(); ann != nil && ann.Kind == canvas.ToolRect {
				s.pushUndo()
				ann.Rounded = s.rounded
				if !s.rounded {
					ann.CornerRadius = 0
				}
			}
		}
		s.renderMagneticSnapChip(c, th)
	}
}
