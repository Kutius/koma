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
	shapeFilled      bool
	textFilled       bool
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

	snapSession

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

	maxBlockSize        int
	displayScale        float32 // physical image pixels per logical DIP (e.g. 2.0 on macOS Retina)
	onPushUndo          func()
	onMarkRasterDir     func()
	onShapeFilledChange func(bool)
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
		cutoutSeam:      cutout.SeamTear,
		snapSession:     snapSession{magneticSnap: true},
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
		s.textFilled = ann.Filled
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

const handleHitTolDip float32 = 7.5

func toolAllowsDirectAnnotHit(t canvas.Tool) bool {
	switch t {
	case canvas.ToolCrop, canvas.ToolCutout, canvas.ToolPixelate, canvas.ToolMeasure:
		return false
	default:
		return true
	}
}

func directHitTolDip(t canvas.Tool) float32 {
	if t == canvas.ToolPen {
		return 6
	}
	return 10
}

func (s *annotSession) propertyBarTool(activeTool canvas.Tool) canvas.Tool {
	if !s.textEditing {
		if ann := s.selectedAnn(); ann != nil {
			return ann.Kind
		}
	}
	return activeTool
}

func (s *annotSession) beginDirectAnnotationInteract(
	hit int,
	px, py float32,
	clicks int,
	mods ui.Modifiers,
	activeTool canvas.Tool,
	onEditText func(int),
) bool {
	if hit < 0 || hit >= len(s.annotations) {
		return false
	}
	if s.annotations[hit].Kind == canvas.ToolText && clicks >= 2 && onEditText != nil {
		s.setSelectedAnnotation(hit)
		onEditText(hit)
		return true
	}
	if mods&ui.Alt != 0 {
		return s.cloneAndStartMovingAnn(hit, px, py)
	}
	wasSel := s.selectedIdx == hit
	fromText := s.annotations[hit].Kind == canvas.ToolText
	s.setSelectedAnnotation(hit)
	s.startMovingAnn(false, fromText, wasSel, px, py)
	return true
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
	target := s.propertyBarTool(activeTool)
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
		ann.Filled = s.textFilled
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
		Filled:     s.textFilled,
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

func (s *annotSession) beginDraft(tool canvas.Tool, x, y float32, clearSelection bool) {
	s.drawing = true
	if clearSelection {
		s.setSelectedAnnotation(-1)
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
		Filled:         (tool == canvas.ToolRect || tool == canvas.ToolEllipse) && s.shapeFilled,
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
		if s.draftAnn.Kind == canvas.ToolRect || s.draftAnn.Kind == canvas.ToolSpotlight {
			// User manually dragged a box — yield magnetic snap for the rest of this session
			// so custom manual boxing stays completely quiet and uninterrupted.
			s.magneticSnap = false
			s.invalidateSnapHover()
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
		isTransformPreview := i == s.selectedIdx && (s.isResizingAnn() || (s.movingAnn && s.moveMoved)) && isRasterTool(a.Kind)
		canvas.DrawAnnotationLive(pt, a, ox, oy, scale, i == s.selectedIdx, isTransformPreview)
	}
	if s.drawing {
		if !s.draftMovedDip && !s.draftSuppressSnap && s.pendingClickSnap.Valid && toolSupportsSnapHover(s.draftAnn.Kind) {
			drawMagneticPreview(pt, s.pendingClickSnap, s.draftAnn.Kind, ox, oy, scaleX, scaleY, s.activeColor(), s.pxScale())
		} else {
			canvas.DrawAnnotationLive(pt, s.draftAnn, ox, oy, scale, false, true)
		}
	}
	if !liveOCRActive && !s.drawing && !s.movingAnn && !s.isResizingAnn() {
		if hoverValid && activeTool == canvas.ToolPixelate {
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
			}
		} else if s.magneticSnap && toolSupportsSnapHover(activeTool) {
			if s.snapVis.active && s.snapVis.tool == activeTool && s.snapVis.alpha.val > 0.015 {
				drawMagneticPreviewBox(
					pt,
					s.snapVis.x.val, s.snapVis.y.val, s.snapVis.w.val, s.snapVis.h.val, s.snapVis.rad.val,
					s.snapVis.alpha.val, activeTool, ox, oy, scaleX, scaleY, s.activeColor(),
				)
			} else if hoverValid && s.snapHoverTarget.Valid && s.snapHoverTool == activeTool {
				drawMagneticPreview(pt, s.snapHoverTarget, activeTool, ox, oy, scaleX, scaleY, s.activeColor(), s.pxScale())
			}
		}
	}
}

const (
	inlineTextWrapBorder   float32 = 1
	inlineTextWrapPadTop   float32 = 4
	inlineTextWrapPadRight float32 = 8
	inlineTextWrapPadBot   float32 = 4
	inlineTextWrapPadLeft  float32 = 4
	inlineTextWrapGap      float32 = 3
	inlineTextGripW        float32 = 20
	inlineTextSepW         float32 = 1
	inlineTextTAPadV       float32 = 2
	inlineTextTAPadH       float32 = 4

	// Exact DIP offset from the inline composer wrapper's top-left corner to TextArea's
	// text content origin (0, 0). MyGo insets content by border + padding, and TextArea
	// paints line 0 directly at contentY with no extra vertical centering:
	//   X = border(1) + padLeft(4) + gripW(20) + gap(3) + sepW(1) + gap(3) + taPadH(4) = 36
	//   Y = border(1) + padTop(4) + taPadV(2) = 7
	inlineTextOriginOffX float32 = inlineTextWrapBorder + inlineTextWrapPadLeft + inlineTextGripW + inlineTextWrapGap + inlineTextSepW + inlineTextWrapGap + inlineTextTAPadH
	inlineTextOriginOffY float32 = inlineTextWrapBorder + inlineTextWrapPadTop + inlineTextTAPadV
)

type inlineTextEditorConfig struct {
	keyPrefix string
	left, top float32
	maxWrapW  float32
	fontSize  float32
	accent    ui.Color
	clampDrag func(orig canvas.PointF, dxDip, dyDip float32) canvas.PointF
}

func inlineTextMinInputWidth(fs float32) float32 {
	return clamp32(fs*4.8, 108, 200)
}

func inlineTextMinWrapWidth(fs float32) float32 {
	// border(1)+padL(4)+grip(20)+gap(3)+sep(1)+gap(3)+minInputW+gap(3)+confirm(24)+padR(8)+border(1)
	return inlineTextOriginOffX - inlineTextTAPadH + inlineTextMinInputWidth(fs) + inlineTextWrapGap + 24 + inlineTextWrapPadRight + inlineTextWrapBorder
}

func (s *annotSession) inlineTextSingleLineH(fs float32) float32 {
	return canvas.TextLineHeight(s.fontFamily, fs) + inlineTextTAPadV*2
}

func (s *annotSession) renderInlineTextEditorWidget(c *ui.Context, cfg inlineTextEditorConfig) {
	accentCol := s.activeColor()
	isLightInk := canvas.IsLightColor(accentCol)
	hasText := strings.TrimSpace(s.textEditVal) != ""
	singleLineH := s.inlineTextSingleLineH(cfg.fontSize)

	// Measure actual shaped width so the inline composer widens cleanly with zero soft-wrap mismatch.
	minInputW := inlineTextMinInputWidth(cfg.fontSize)
	chromeW := inlineTextOriginOffX - inlineTextTAPadH + inlineTextWrapPadRight + inlineTextWrapBorder
	if hasText {
		chromeW += inlineTextWrapGap + 24
	}
	maxInputW := max(minInputW, cfg.maxWrapW-chromeW)
	measuredW, _ := canvas.MeasureTextBlock(s.textEditVal, s.fontFamily, cfg.fontSize)
	estW := measuredW + inlineTextTAPadH*2 + 12
	inputW := clamp32(estW, minInputW, maxInputW)

	var (
		txtCol    ui.Color
		caretCol  ui.Color
		sepCol    ui.Color
		radius    float32
		glassKind = glasswork.KindLight
	)
	if s.textFilled {
		txtCol = canvas.ContrastInk(accentCol)
		caretCol = txtCol
		sepCol = txtCol.Alpha(0.18)
		radius = min(float32(10), max(float32(7), cfg.fontSize*0.36))
	} else {
		txtCol = accentCol
		if isLightInk {
			glassKind = glasswork.KindDark
			sepCol = ui.RGBA(255, 255, 255, 0.14)
		} else {
			sepCol = ui.RGBA(15, 23, 42, 0.11)
		}
		caretCol = glassKind.Inks().Accent
		radius = clamp32(cfg.fontSize*0.48, 10, 14)
	}

	wrap := ui.Row(c.Key(cfg.keyPrefix+"-wrap")).
		Absolute().Left(cfg.left).Top(cfg.top).MaxWidth(cfg.maxWrapW).
		Padding(inlineTextWrapPadTop, inlineTextWrapPadRight, inlineTextWrapPadBot, inlineTextWrapPadLeft).
		Gap(inlineTextWrapGap).
		Radius(radius).
		AlignItems(ui.Start).
		Transition(glasswork.ToolbarAppearTransition(4))

	if s.textFilled {
		ringTint := accentCol.Alpha(0.34)
		if canvas.RelativeLuminance(accentCol) < 0.08 {
			ringTint = ui.RGBA(255, 255, 255, 0.24)
		}
		wrap.Background(accentCol).
			Border(inlineTextWrapBorder, canvas.PillBorderColor(accentCol)).
			Shadow(0, 10, 28, 0, ui.RGBA(0, 0, 0, 0.28)).
			Shadow(0, 2, 6, 0, ui.RGBA(0, 0, 0, 0.16)).
			Shadow(0, 0, 0, 2.5, ringTint)
		if !isLightInk {
			wrap.InsetShadow(0, 1, 0, 0, ui.RGBA(255, 255, 255, 0.24))
		}
	} else {
		focusBorder := glassKind.Inks().Accent.Alpha(0.55)
		focusGlow := glassKind.Inks().Accent.Alpha(0.20)
		wrap.Material(glasswork.Composer(glassKind)).
			Border(inlineTextWrapBorder, focusBorder).
			Shadow(0, 0, 0, 2.5, focusGlow)
	}
	// Absorb stray clicks on composer padding so clicks never leak to the canvas surface underneath.
	wrap.Clicked()

	wrap.Children(func() {
		grip := ui.Box(c.Key(cfg.keyPrefix+"-grip")).
			Size(inlineTextGripW, singleLineH).
			Shrink(0).
			Cursor(ui.CursorMove)
		gripAlpha := float32(0.36)
		if grip.Hovered() || s.textEditDragging {
			gripAlpha = 0.72
		}
		dotCol := txtCol.Alpha(gripAlpha)
		if !s.textFilled {
			dotCol = glassKind.Inks().Secondary.Alpha(gripAlpha + 0.10)
		}
		grip.HandleInput(func(ev ui.InputEvent) bool {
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
		grip.Draw(func(pt *ui.Painter, r ui.Rect) {
			drawInlineTextGrip(pt, r, dotCol)
		})
		sepH := min(float32(14), max(float32(8), singleLineH-6))
		ui.Box(c.Key(cfg.keyPrefix+"-sep")).
			Size(inlineTextSepW, sepH).
			Margin((singleLineH-sepH)*0.5, 0, 0, 0).
			Background(sepCol).Shrink(0).PassThrough()

		ta := ui.TextArea(c.Key(cfg.keyPrefix), &s.textEditVal).
			Bind(&s.textEditHandle).
			Width(inputW).Lines(1, 8).MinHeight(singleLineH).
			Padding(inlineTextTAPadV, inlineTextTAPadH, inlineTextTAPadV, inlineTextTAPadH).
			Font(s.fontFamily).
			FontSize(cfg.fontSize).FontWeight(canvas.TextAnnotationWeight).
			LineHeight(canvas.TextLineHeightFactor).NoWrap().
			TextColor(txtCol).
			CaretColor(caretCol).
			Background(ui.Transparent).Border(0, ui.Transparent).
			Cursor(ui.CursorText).
			Placeholder("输入文字…").
			PlaceholderColor(txtCol.Alpha(0.42))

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

		if hasText {
			confirmBtn := ui.Box(c.Key(cfg.keyPrefix+"-confirm")).
				Size(24, 24).Radius(12).Center().Shrink(0).
				Margin(max(0, (singleLineH-24)*0.5), 0, 0, 0).
				Role(ui.RoleButton).Label("确认文字").
				Cursor(ui.CursorPointer).
				Tooltip("确认 (Enter · Shift+Enter 换行)")
			var btnBg, btnFg ui.Color
			if s.textFilled {
				btnBg = txtCol.Alpha(0.16)
				if confirmBtn.Hovered() {
					btnBg = txtCol.Alpha(0.26)
				}
				btnFg = txtCol
			} else {
				inks := glassKind.Inks()
				btnBg = inks.AccentFill
				if confirmBtn.Hovered() {
					btnBg = inks.CTABg
					btnFg = inks.CTAFg
				} else {
					btnFg = inks.Accent
				}
			}
			confirmBtn.Background(btnBg).
				Transition(ui.ElementTransition{Colors: true, Animation: &glasswork.AnimColorFade})
			glasswork.ApplyLiquidButton(confirmBtn, glasswork.CompactButtonOpts())
			confirmBtn.Children(func() {
				ui.Icon(c, icons.CheckMark.For(confirmBtn.Hovered() || confirmBtn.Pressed())).
					Size(12.5, 12.5).TextColor(btnFg).ContentTransition(glasswork.ContentIcon)
			})
			if confirmBtn.Clicked() {
				s.commitTextEdit()
			}
		}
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

func renderSwatchBead(c *ui.Context, col ui.Color, active bool) {
	dim := float32(15)
	if active {
		dim = 12.5
	}
	bead := ui.Box(c).
		Size(dim, dim).Radius(dim * 0.5).
		Background(col).
		Border(1, canvas.PillBorderColor(col)).
		Shadow(0, 1, 2.5, 0, ui.RGBA(0, 0, 0, 0.20))
	if canvas.RelativeLuminance(col) < 0.85 {
		bead.InsetShadow(0, 1, 1.5, 0, ui.RGBA(255, 255, 255, 0.30))
	}
}

func (s *annotSession) renderColorDots(c *ui.Context, th subBarTheme) {
	ringCol := th.inks.Primary.Alpha(0.86)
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
					glasswork.SlidingRingLens(c, th.scopePrefix+"-color", 11, ringCol)
				}
				renderSwatchBead(c, sw.Color, active)
			})
			if ring.Clicked() {
				s.colorIdx = i
				s.eyedropperActive = false
				if s.textEditing {
					s.textEditNeedFocus = true
				} else if ann := s.selectedAnn(); ann != nil && ann.Color != sw.Color {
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
					glasswork.SlidingRingLens(c, th.scopePrefix+"-color", 11, ringCol)
				}
				renderSwatchBead(c, s.customColor, active)
			})
			if ring.Clicked() {
				s.colorIdx = -1
				s.eyedropperActive = false
				if s.textEditing {
					s.textEditNeedFocus = true
				} else if ann := s.selectedAnn(); ann != nil && ann.Color != s.customColor {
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
				if ann := s.selectedAnn(); ann != nil && ann.Kind == canvas.ToolPixelate && ann.MosaicStyle != st {
					s.pushUndo()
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
	if glassChipTip(c, th.inks, "底色", "为文字添加色块背景", s.textFilled) {
		s.textFilled = !s.textFilled
		if ann := s.selectedAnn(); !s.textEditing && ann != nil && ann.Kind == canvas.ToolText {
			s.pushUndo()
			ann.Filled = s.textFilled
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

var cutoutSeamOrder = []struct {
	style cutout.SeamStyle
	tip   string
}{
	{cutout.SeamTear, "沿折叠处渲染微锯齿撕线"},
	{cutout.SeamCrease, "沿折叠处保留折痕线"},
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

func (s *annotSession) setShapeFilledPref(on bool) {
	s.shapeFilled = on
	if s.onShapeFilledChange != nil {
		s.onShapeFilledChange(on)
	}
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
		return
	}
	if activeTool != canvas.ToolRect && activeTool != canvas.ToolEllipse {
		return
	}
	glassSep(c, th.inks)
	selectedShape := s.selectedAnn()
	if selectedShape != nil && selectedShape.Kind != canvas.ToolRect && selectedShape.Kind != canvas.ToolEllipse {
		selectedShape = nil
	}
	fillActive := s.shapeFilled
	if selectedShape != nil {
		fillActive = selectedShape.Filled
	}
	if glassChipTip(c, th.inks, "填充", "开启或关闭半透明填充", fillActive) {
		next := !fillActive
		s.setShapeFilledPref(next)
		if selectedShape != nil {
			s.pushUndo()
			selectedShape.Filled = next
		}
	}
}
