package canvas

import (
	"fmt"
	"math"
	"strings"

	"github.com/egoist/mygo/ui"
)

// DrawAnnotationLive renders a single vector annotation onto a MyGo *ui.Painter
// in viewport coordinates using the given image-to-screen transform (ox, oy, zoom).
func DrawAnnotationLive(p *ui.Painter, a Annotation, ox, oy, zoom float32, selected, isPreview bool) {
	tx := func(x float32) float32 { return ox + x*zoom }
	ty := func(y float32) float32 { return oy + y*zoom }
	sw := max(float32(1), a.StrokeWidth*zoom)

	boundsRect := func() ui.Rect {
		minX, minY, maxX, maxY := a.Bounds()
		return ui.Rect{X: tx(minX), Y: ty(minY), W: (maxX - minX) * zoom, H: (maxY - minY) * zoom}
	}
	strokePathWithHalo := func(path *ui.Path) {
		if halo, ok := strokeContrastHalo(a.Color); ok {
			p.StrokePath(path, sw+2*zoom, halo)
		}
		p.StrokePath(path, sw, a.Color)
	}

	switch a.Kind {
	case ToolPixelate:
		if isPreview || selected {
			r := boundsRect()
			rad := max(float32(3), min(float32(10)*zoom, min(r.W, r.H)*0.28))
			if isPreview {
				fill := ui.Hex("#38BDF8").Alpha(0.18)
				if a.MosaicStyle == MosaicBlur {
					fill = ui.Hex("#A855F7").Alpha(0.20)
				} else if a.MosaicStyle == MosaicRedact {
					fill = ui.Hex("#1E2028").Alpha(0.36)
				}
				p.Fill(r, fill, rad)
			}
			p.StrokeDashed(r, ui.Hex("#38BDF8"), rad, 1.5)
		}

	case ToolSpotlight:
		minX, minY, maxX, maxY := a.Bounds()
		rad := EffectiveCornerRadius(a, maxX-minX, maxY-minY) * zoom
		p.Stroke(boundsRect(), ui.RGBA(255, 255, 255, 0.85), rad, max(1.5, 2*zoom))

	case ToolLoupe:
		drawLoupeAnnotationLive(p, a, ox, oy, zoom, selected, isPreview)

	case ToolLine:
		strokePathWithHalo((&ui.Path{}).MoveTo(tx(a.Start.X), ty(a.Start.Y)).LineTo(tx(a.End.X), ty(a.End.Y)))

	case ToolArrow:
		if pts, ok := taperedArrowPoints(tx(a.Start.X), ty(a.Start.Y), tx(a.End.X), ty(a.End.Y), sw); ok {
			shadow, arrow := polygonPath(pts, 0, 1.5*zoom), polygonPath(pts, 0, 0)
			p.FillPath(shadow, ui.RGBA(0, 0, 0, 0.28))
			if halo, ok := strokeContrastHalo(a.Color); ok {
				p.StrokePath(arrow, max(1.5, 1.8*zoom), halo)
			}
			p.FillPath(arrow, a.Color)
		}

	case ToolRect:
		minX, minY, maxX, maxY := a.Bounds()
		r := ui.Rect{X: tx(minX), Y: ty(minY), W: (maxX - minX) * zoom, H: (maxY - minY) * zoom}
		rad := EffectiveCornerRadius(a, maxX-minX, maxY-minY) * zoom
		if a.Filled {
			p.Fill(r, a.Color.Alpha(0.20), rad)
		}
		if halo, ok := strokeContrastHalo(a.Color); ok {
			p.Stroke(r, halo, rad, sw+2*zoom)
		}
		p.Stroke(r, a.Color, rad, sw)

	case ToolEllipse:
		r := boundsRect()
		rx, ry := r.W*0.5, r.H*0.5
		if rx > 0.5 && ry > 0.5 {
			ep := ellipsePath(r.X+rx, r.Y+ry, rx, ry)
			if a.Filled {
				p.FillPath(ep, a.Color.Alpha(0.20))
			}
			strokePathWithHalo(ep)
		}

	case ToolPen:
		if len(a.Points) >= 2 {
			strokePathWithHalo(smoothUIPath(a.Points, tx, ty))
		}

	case ToolHighlighter:
		if len(a.Points) >= 2 {
			hw := max(float32(14)*zoom, sw*4.5)
			p.StrokePath(smoothUIPath(a.Points, tx, ty), hw, a.Color.Alpha(0.38))
		}

	case ToolCounter:
		rPx := CounterRadius(a)
		r := rPx * zoom
		cx, cy := tx(a.Start.X), ty(a.Start.Y)
		badge := ui.Rect{X: cx - r, Y: cy - r, W: r * 2, H: r * 2}
		p.Shadow(badge, r, 0, 2*zoom, 6*zoom, 0, ui.RGBA(0, 0, 0, 0.32))
		p.Fill(badge, a.Color, r)
		p.Stroke(badge, counterRingColor(a.Color), r, max(1.5, 2*zoom))
		span := ui.Span{Text: fmt.Sprintf("%d", a.CounterNum), Size: r, Weight: 700, Color: ContrastInk(a.Color)}
		tw, th := p.MeasureText(0, span)
		p.RichText(cx-tw/2, cy-th/2, 0, span)

	case ToolText:
		drawTextAnnotationLive(p, a, tx(a.Start.X), ty(a.Start.Y), zoom)

	case ToolMeasure:
		drawMeasureAnnotationLive(p, a, tx, ty)
	}

	if selected {
		drawSelectionOverlay(p, a, ox, oy, zoom, boundsRect)
	}
}

func drawSelectionOverlay(p *ui.Painter, a Annotation, ox, oy, zoom float32, boundsRect func() ui.Rect) {
	handles := AnnotationHandlesForScale(a, zoom)
	if len(handles) == 0 {
		sr := boundsRect()
		sr = ui.Rect{X: sr.X - 5, Y: sr.Y - 5, W: sr.W + 10, H: sr.H + 10}
		p.StrokeDashed(sr, ui.Hex("#38BDF8"), 4, 1.4)
		return
	}

	if a.Kind != ToolArrow && a.Kind != ToolLine {
		p.StrokeDashed(boundsRect(), ui.Hex("#38BDF8"), 3, 1.4)
	}

	accentStroke := ui.Hex("#1E62F0")
	drawHandleDot := func(cx, cy, r float32) {
		hr := ui.Rect{X: cx - r, Y: cy - r, W: r * 2, H: r * 2}
		p.Shadow(hr, r, 0, 1, 3, 0, ui.RGBA(0, 0, 0, 0.34))
		p.Fill(hr, ui.Hex("#FFFFFF"), r)
		p.Stroke(hr, accentStroke, r, 1.5)
	}

	var loupeTarget *AnnotationHandle
	for i := range handles {
		h := handles[i]
		hx, hy := ox+h.Pos.X*zoom, oy+h.Pos.Y*zoom
		switch h.Kind {
		case HandleStart, HandleEnd:
			drawHandleDot(hx, hy, 4.5)
		case HandleNW, HandleNE, HandleSE, HandleSW:
			drawHandleDot(hx, hy, 4.25)
		case HandleN, HandleE, HandleS, HandleW:
			drawHandleDot(hx, hy, 3.5)
		case HandleLoupeTarget:
			loupeTarget = &handles[i]
		}
	}
	if loupeTarget != nil {
		fx, fy := ox+loupeTarget.Pos.X*zoom, oy+loupeTarget.Pos.Y*zoom
		// Distinct optical focal target handle (draggable to detach/re-aim loupe callout)
		hr := ui.Rect{X: fx - 5.5, Y: fy - 5.5, W: 11, H: 11}
		p.Shadow(hr, 5.5, 0, 1, 4, 0, ui.RGBA(0, 0, 0, 0.36))
		p.Fill(hr, accentStroke, 5.5)
		p.Stroke(hr, ui.Hex("#FFFFFF"), 5.5, 1.6)
		p.Fill(ui.Rect{X: fx - 1.6, Y: fy - 1.6, W: 3.2, H: 3.2}, ui.Hex("#FFFFFF"), 1.6)
	}
}

func drawTextAnnotationLive(p *ui.Painter, a Annotation, sx, sy, zoom float32) {
	txt := strings.ReplaceAll(a.Text, "\r\n", "\n")
	if txt == "" {
		txt = "Text"
	}
	fs := ClampFontSizePx(a.FontSize)
	lines := strings.Split(txt, "\n")

	if a.Filled {
		txtCol := ContrastInk(a.Color)
		var maxW float32
		for _, line := range lines {
			measureTxt := line
			if measureTxt == "" {
				measureTxt = " "
			}
			tw, _ := p.MeasureText(0, ui.Span{Text: measureTxt, Font: a.FontFamily, Size: fs * zoom, Weight: 600, Color: txtCol})
			maxW = max(maxW, tw)
		}
		maxLineW := maxW / max(zoom, 1e-4)
		lineH, padX, padY, rad, pillW, pillH := computeTextPillMetrics(fs, maxLineW, len(lines))
		lineHZ := lineH * zoom
		padXZ, padYZ, radZ := padX*zoom, padY*zoom, rad*zoom
		pill := ui.Rect{X: sx - padXZ*0.65, Y: sy - padYZ, W: pillW * zoom, H: pillH * zoom}
		p.Shadow(pill, radZ, 0, 2*zoom, 8*zoom, 0, ui.RGBA(0, 0, 0, 0.22))
		p.Fill(pill, a.Color, radZ)
		p.Stroke(pill, PillBorderColor(a.Color), radZ, max(1, 1.1*zoom))
		for i, line := range lines {
			if line != "" {
				p.RichText(sx+padXZ*0.4, sy+float32(i)*lineHZ, 0, ui.Span{Text: line, Font: a.FontFamily, Size: fs * zoom, Weight: 600, Color: txtCol})
			}
		}
		return
	}

	lineH, _, _, _, _, _ := computeTextPillMetrics(fs, 0, len(lines))
	lineHZ := lineH * zoom
	haloCol := TextHaloColor(a.Color)
	hr := min(float32(2.4), max(float32(1.0), fs*zoom*0.065))
	hd := hr * 0.72
	haloOffsets := [8][2]float32{
		{-hr, 0}, {hr, 0}, {0, -hr}, {0, hr},
		{-hd, -hd}, {hd, -hd}, {-hd, hd}, {hd, hd},
	}
	for i, line := range lines {
		if line == "" {
			continue
		}
		ly := sy + float32(i)*lineHZ
		haloSpan := ui.Span{Text: line, Font: a.FontFamily, Size: fs * zoom, Weight: 700, Color: haloCol}
		for _, off := range haloOffsets {
			p.RichText(sx+off[0], ly+off[1], 0, haloSpan)
		}
		p.RichText(sx, ly, 0, ui.Span{Text: line, Font: a.FontFamily, Size: fs * zoom, Weight: 700, Color: a.Color})
	}
}

func drawLoupeAnnotationLive(p *ui.Painter, a Annotation, ox, oy, zoom float32, selected, isPreview bool) {
	minX, minY, maxX, maxY := a.Bounds()
	r := ui.Rect{X: ox + minX*zoom, Y: oy + minY*zoom, W: (maxX - minX) * zoom, H: (maxY - minY) * zoom}
	if r.W < 4 || r.H < 4 {
		return
	}
	z := ClampLoupeZoom(a.LoupeZoom)
	rimCol := loupeAccentColor(a.Color)
	rad := loupeCornerRadius(r.W, r.H, a.LoupeRect)

	// Draw detached target reticle & crisp optical leader line first so lens rim sits cleanly above.
	if a.HasLoupeTarget {
		lcx, lcy := (minX+maxX)*0.5, (minY+maxY)*0.5
		fx, fy := a.LoupeTarget.X, a.LoupeTarget.Y
		if math.Hypot(float64(fx-lcx), float64(fy-lcy)) > 8 {
			tw, th := (maxX-minX)/z, (maxY-minY)/z
			tr := ui.Rect{
				X: ox + (fx-tw*0.5)*zoom,
				Y: oy + (fy-th*0.5)*zoom,
				W: tw * zoom,
				H: th * zoom,
			}
			tRad := loupeCornerRadius(tr.W, tr.H, a.LoupeRect)
			if x0, y0, x1, y1, ok := loupeLeaderSegment(minX, minY, maxX, maxY, fx, fy, z, a.LoupeRect); ok {
				p.Line(ox+x0*zoom, oy+y0*zoom, ox+x1*zoom, oy+y1*zoom, max(2.8, 3.2*zoom), ui.RGBA(0, 0, 0, 0.34))
				p.Line(ox+x0*zoom, oy+y0*zoom, ox+x1*zoom, oy+y1*zoom, max(1.5, 1.8*zoom), rimCol)
			}
			p.Stroke(tr, ui.RGBA(0, 0, 0, 0.36), tRad, max(2.6, 3.0*zoom))
			p.Stroke(tr, rimCol, tRad, max(1.4, 1.6*zoom))
		}
	}

	// Soft elevation shadow + dual-contrast optical bezel
	if !isPreview {
		p.Shadow(r, rad, 0, 4*zoom, 14*zoom, 0, ui.RGBA(0, 0, 0, 0.30))
	} else {
		p.Fill(r, ui.Hex("#1E62F0").Alpha(0.14), rad)
	}
	p.Stroke(ui.Rect{X: r.X - 1, Y: r.Y - 1, W: r.W + 2, H: r.H + 2}, ui.RGBA(0, 0, 0, 0.36), rad+1, max(1.5, 2.2*zoom))
	p.Stroke(r, rimCol, rad, max(1.8, 2.4*zoom))
	if r.W > 18 && r.H > 18 {
		innerR := ui.Rect{X: r.X + 1.5, Y: r.Y + 1.5, W: r.W - 3, H: r.H - 3}
		p.Stroke(innerR, ui.RGBA(255, 255, 255, 0.42), max(0, rad-1.5), 1)
	}

	if isPreview || selected {
		label := fmt.Sprintf("%.0f×", z)
		span := ui.Span{Text: label, Size: 10.5, Weight: 700, Color: ui.Hex("#FFFFFF")}
		tw, th := p.MeasureText(0, span)
		pill := ui.Rect{X: r.X + (r.W-tw-12)*0.5, Y: r.Y + r.H - th - 10, W: tw + 12, H: th + 5}
		if pill.Y > r.Y+4 {
			p.Fill(pill, ui.RGBA(16, 18, 24, 0.78), pill.H*0.5)
			p.RichText(pill.X+6, pill.Y+2.5, 0, span)
		}
	}
}

func loupeCornerRadius(w, h float32, isRect bool) float32 {
	if !isRect {
		return min(w, h) * 0.5
	}
	return min(float32(16), min(w, h)*0.22)
}

func loupeLeaderSegment(minX, minY, maxX, maxY, fx, fy, zoom float32, isRect bool) (float32, float32, float32, float32, bool) {
	lcx, lcy := (minX+maxX)*0.5, (minY+maxY)*0.5
	dx, dy := float64(lcx-fx), float64(lcy-fy)
	dist := math.Hypot(dx, dy)
	if dist < 8 {
		return 0, 0, 0, 0, false
	}
	ux, uy := dx/dist, dy/dist
	lrx, lry := float64(maxX-minX)*0.5, float64(maxY-minY)*0.5
	trx, try := lrx/float64(zoom), lry/float64(zoom)

	rayDist := func(rx, ry float64) float64 {
		if rx <= 1 || ry <= 1 {
			return 0
		}
		if !isRect {
			// Ellipse radius along (ux, uy)
			return 1.0 / math.Hypot(ux/rx, uy/ry)
		}
		tx := math.MaxFloat64
		if math.Abs(ux) > 1e-6 {
			tx = rx / math.Abs(ux)
		}
		ty := math.MaxFloat64
		if math.Abs(uy) > 1e-6 {
			ty = ry / math.Abs(uy)
		}
		return min(tx, ty)
	}

	dTarget := rayDist(trx, try)
	dLens := rayDist(lrx, lry)
	if dist <= dTarget+dLens+2 {
		return 0, 0, 0, 0, false
	}
	x0 := fx + float32(ux*dTarget)
	y0 := fy + float32(uy*dTarget)
	x1 := lcx - float32(ux*dLens)
	y1 := lcy - float32(uy*dLens)
	return x0, y0, x1, y1, true
}

func drawMeasureAnnotationLive(p *ui.Painter, a Annotation, tx, ty func(float32) float32) {
	lx, rx := tx(float32(a.MeasLeft)), tx(float32(a.MeasRight))
	tyTop, tyBot := ty(float32(a.MeasTop)), ty(float32(a.MeasBottom))
	cx, cy := tx(a.Start.X), ty(a.Start.Y)
	c := a.Color
	if halo, ok := strokeContrastHalo(c); ok {
		p.Line(lx, cy, rx, cy, 3.0, halo)
		p.Line(cx, tyTop, cx, tyBot, 3.0, halo)
	}
	p.Line(lx, cy, rx, cy, 1.5, c)
	p.Line(lx, cy-5, lx, cy+5, 1.5, c)
	p.Line(rx, cy-5, rx, cy+5, 1.5, c)
	p.Line(cx, tyTop, cx, tyBot, 1.5, c)
	p.Line(cx-5, tyTop, cx+5, tyTop, 1.5, c)
	p.Line(cx-5, tyBot, cx+5, tyBot, 1.5, c)

	label := fmt.Sprintf("%d × %d px", a.MeasRight-a.MeasLeft+1, a.MeasBottom-a.MeasTop+1)
	span := ui.Span{Text: label, Size: 11.5, Weight: 700, Color: ContrastInk(c)}
	tw, th := p.MeasureText(0, span)
	pill := ui.Rect{X: cx + 8, Y: cy - th - 12, W: tw + 14, H: th + 8}
	p.Shadow(pill, 6, 0, 2, 6, 0, ui.RGBA(0, 0, 0, 0.28))
	p.Fill(pill, c, 6)
	p.Stroke(pill, PillBorderColor(c), 6, 1)
	p.RichText(pill.X+7, pill.Y+4, 0, span)
}

func polygonPath(pts [][2]float32, dx, dy float32) *ui.Path {
	p := &ui.Path{}
	for i, pt := range pts {
		if i == 0 {
			p.MoveTo(pt[0]+dx, pt[1]+dy)
		} else {
			p.LineTo(pt[0]+dx, pt[1]+dy)
		}
	}
	p.Close()
	return p
}

func strokeContrastHalo(c ui.Color) (ui.Color, bool) {
	lum := RelativeLuminance(c)
	if lum > 0.72 {
		return ui.RGBA(15, 23, 42, 0.38), true
	}
	if lum < 0.06 {
		return ui.RGBA(255, 255, 255, 0.42), true
	}
	return ui.Transparent, false
}

func smoothUIPath(pts []PointF, tx, ty func(float32) float32) *ui.Path {
	p := &ui.Path{}
	p.MoveTo(tx(pts[0].X), ty(pts[0].Y))
	if len(pts) == 2 {
		p.LineTo(tx(pts[1].X), ty(pts[1].Y))
		return p
	}
	for i := 1; i < len(pts)-1; i++ {
		mx := (pts[i].X + pts[i+1].X) * 0.5
		my := (pts[i].Y + pts[i+1].Y) * 0.5
		p.QuadTo(tx(pts[i].X), ty(pts[i].Y), tx(mx), ty(my))
	}
	last := pts[len(pts)-1]
	p.LineTo(tx(last.X), ty(last.Y))
	return p
}

func ellipsePath(cx, cy, rx, ry float32) *ui.Path {
	const k = 0.5522847498
	kx, ky := rx*k, ry*k
	p := &ui.Path{}
	p.MoveTo(cx+rx, cy)
	p.CubeTo(cx+rx, cy+ky, cx+kx, cy+ry, cx, cy+ry)
	p.CubeTo(cx-kx, cy+ry, cx-rx, cy+ky, cx-rx, cy)
	p.CubeTo(cx-rx, cy-ky, cx-kx, cy-ry, cx, cy-ry)
	p.CubeTo(cx+kx, cy-ry, cx+rx, cy-ky, cx+rx, cy)
	p.Close()
	return p
}

// HitTestAnnotation returns the top-most annotation index containing (ix, iy), or -1.
func HitTestAnnotation(anns []Annotation, ix, iy, tol float32) int {
	for i := len(anns) - 1; i >= 0; i-- {
		if hitTestSingle(anns[i], ix, iy, tol) {
			return i
		}
	}
	return -1
}

// HitTestAnnotationKind returns the top-most annotation index of the given Tool kind containing (ix, iy), or -1.
func HitTestAnnotationKind(anns []Annotation, kind Tool, ix, iy, tol float32) int {
	for i := len(anns) - 1; i >= 0; i-- {
		if anns[i].Kind == kind && hitTestSingle(anns[i], ix, iy, tol) {
			return i
		}
	}
	return -1
}

func hitTestSingle(a Annotation, ix, iy, tol float32) bool {
	minX, minY, maxX, maxY := a.Bounds()
	if ix < minX-tol || ix > maxX+tol || iy < minY-tol || iy > maxY+tol {
		return false
	}
	switch a.Kind {
	case ToolLine, ToolArrow:
		return distToSegment(ix, iy, a.Start.X, a.Start.Y, a.End.X, a.End.Y) <= max(tol, a.StrokeWidth*2)
	case ToolPen, ToolHighlighter:
		if len(a.Points) < 2 {
			return true
		}
		strokeTol := max(tol, a.StrokeWidth*1.5)
		if a.Kind == ToolHighlighter {
			strokeTol = max(tol, max(float32(14), a.StrokeWidth*4.5)*0.6)
		}
		for i := range len(a.Points) - 1 {
			if distToSegment(ix, iy, a.Points[i].X, a.Points[i].Y, a.Points[i+1].X, a.Points[i+1].Y) <= strokeTol {
				return true
			}
		}
		return false
	case ToolRect:
		if a.Filled {
			return true
		}
		edgeTol := max(tol, a.StrokeWidth*1.5)
		return math.Abs(float64(ix-minX)) <= float64(edgeTol) ||
			math.Abs(float64(ix-maxX)) <= float64(edgeTol) ||
			math.Abs(float64(iy-minY)) <= float64(edgeTol) ||
			math.Abs(float64(iy-maxY)) <= float64(edgeTol)
	case ToolEllipse:
		if a.Filled {
			return true
		}
		rx, ry := (maxX-minX)*0.5, (maxY-minY)*0.5
		if rx <= 1 || ry <= 1 {
			return true
		}
		dx, dy := ix-(minX+maxX)*0.5, iy-(minY+maxY)*0.5
		edgeTol := max(tol, a.StrokeWidth*1.5)
		orx, ory := rx+edgeTol, ry+edgeTol
		if (dx*dx)/(orx*orx)+(dy*dy)/(ory*ory) > 1 {
			return false
		}
		if rx > edgeTol && ry > edgeTol {
			irx, iry := rx-edgeTol, ry-edgeTol
			if (dx*dx)/(irx*irx)+(dy*dy)/(iry*iry) < 1 {
				return false
			}
		}
		return true
	default:
		return true
	}
}

func distToSegment(px, py, x1, y1, x2, y2 float32) float32 {
	dx, dy := x2-x1, y2-y1
	l2 := dx*dx + dy*dy
	if l2 == 0 {
		return float32(math.Hypot(float64(px-x1), float64(py-y1)))
	}
	t := min(float32(1), max(float32(0), ((px-x1)*dx+(py-y1)*dy)/l2))
	return float32(math.Hypot(float64(px-(x1+t*dx)), float64(py-(y1+t*dy))))
}
