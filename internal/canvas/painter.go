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
	strokePathWithDepth := func(path, shadowPath *ui.Path) {
		if shadowPath != nil {
			p.StrokePath(shadowPath, sw+2*zoom, ui.RGBA(0, 0, 0, 0.07))
			p.StrokePath(shadowPath, sw, ui.RGBA(0, 0, 0, 0.14))
		}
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
				fill := ui.Hex("#286CF0").Alpha(0.16)
				if a.MosaicStyle == MosaicBlur {
					fill = ui.Hex("#7B5AF0").Alpha(0.18)
				} else if a.MosaicStyle == MosaicRedact {
					fill = ui.Hex("#1E2028").Alpha(0.36)
				}
				p.Fill(r, fill, rad)
			}
			p.StrokeDashed(r, ui.Hex("#5B95FF"), rad, 1.4)
		}

	case ToolSpotlight:
		minX, minY, maxX, maxY := a.Bounds()
		rad := EffectiveCornerRadius(a, maxX-minX, maxY-minY) * zoom
		p.Stroke(boundsRect(), ui.RGBA(255, 255, 255, 0.88), rad, max(1.5, 2*zoom))

	case ToolLoupe:
		drawLoupeAnnotationLive(p, a, ox, oy, zoom, selected, isPreview)

	case ToolLine:
		x0, y0, x1, y1 := tx(a.Start.X), ty(a.Start.Y), tx(a.End.X), ty(a.End.Y)
		dy := 1.2 * zoom
		strokePathWithDepth(
			(&ui.Path{}).MoveTo(x0, y0).LineTo(x1, y1),
			(&ui.Path{}).MoveTo(x0, y0+dy).LineTo(x1, y1+dy),
		)

	case ToolArrow:
		if g, ok := computeTaperedArrow(tx(a.Start.X), ty(a.Start.Y), tx(a.End.X), ty(a.End.Y), sw); ok {
			shadow := buildArrowUIPath(g, 0, 1.6*zoom)
			arrow := buildArrowUIPath(g, 0, 0)
			// Soft diffused 2-pass optical shadow (eliminates hard sharp-edged duplicate look)
			p.StrokePath(shadow, max(2.2, 3.0*zoom), ui.RGBA(0, 0, 0, 0.08))
			p.FillPath(shadow, ui.RGBA(0, 0, 0, 0.14))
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
			p.Fill(r, a.Color.Alpha(0.14), rad)
		}
		// Grounded hollow-stroke elevation shadow (never darkens the transparent interior)
		sr := ui.Rect{X: r.X, Y: r.Y + 1.4*zoom, W: r.W, H: r.H}
		p.Stroke(sr, ui.RGBA(0, 0, 0, 0.08), rad, sw+2.2*zoom)
		p.Stroke(sr, ui.RGBA(0, 0, 0, 0.13), rad, sw)
		if halo, ok := strokeContrastHalo(a.Color); ok {
			p.Stroke(r, halo, rad, sw+2*zoom)
		}
		p.Stroke(r, a.Color, rad, sw)

	case ToolEllipse:
		r := boundsRect()
		rx, ry := r.W*0.5, r.H*0.5
		if rx > 0.5 && ry > 0.5 {
			ep := ellipsePath(r.X+rx, r.Y+ry, rx, ry)
			sp := ellipsePath(r.X+rx, r.Y+ry+1.4*zoom, rx, ry)
			if a.Filled {
				p.FillPath(ep, a.Color.Alpha(0.14))
			}
			strokePathWithDepth(ep, sp)
		}

	case ToolPen:
		if len(a.Points) >= 2 {
			dy := 1.2 * zoom
			strokePathWithDepth(
				smoothUIPath(a.Points, tx, ty),
				smoothUIPath(a.Points, tx, func(y float32) float32 { return ty(y) + dy }),
			)
		}

	case ToolHighlighter:
		if len(a.Points) >= 2 {
			hw := max(float32(16)*zoom, sw*4.8)
			p.StrokePath(smoothUIPath(a.Points, tx, ty), hw, a.Color.Alpha(HighlighterAlpha(a.Color)))
		}

	case ToolCounter:
		rPx := CounterRadius(a)
		r := rPx * zoom
		cx, cy := tx(a.Start.X), ty(a.Start.Y)
		badge := ui.Rect{X: cx - r, Y: cy - r, W: r * 2, H: r * 2}
		p.Shadow(badge, r, 0, 3*zoom, 9*zoom, 0, ui.RGBA(0, 0, 0, 0.24))
		p.Shadow(badge, r, 0, 1*zoom, 2.5*zoom, 0, ui.RGBA(0, 0, 0, 0.18))
		// Subtle outer enamel hairline so white rings keep razor definition on pure white pages
		outerR := r + 0.9*zoom
		p.Stroke(ui.Rect{X: cx - outerR, Y: cy - outerR, W: outerR * 2, H: outerR * 2}, ui.RGBA(15, 23, 42, 0.14), outerR, max(0.8, 0.9*zoom))
		p.Fill(badge, a.Color, r)
		p.Stroke(badge, counterRingColor(a.Color), r, max(1.6, 2*zoom))
		span := ui.Span{Text: fmt.Sprintf("%d", a.CounterNum), Size: r * 1.04, Weight: 700, Color: ContrastInk(a.Color)}
		tw, th := p.MeasureText(0, span)
		p.RichText(cx-tw/2, cy-th/2-0.3*zoom, 0, span)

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
	accentStroke := ui.Hex("#286CF0")
	frameStroke := ui.Hex("#5B95FF").Alpha(0.92)
	handles := AnnotationHandlesForScale(a, zoom)
	if len(handles) == 0 {
		sr := boundsRect()
		sr = ui.Rect{X: sr.X - 4, Y: sr.Y - 4, W: sr.W + 8, H: sr.H + 8}
		p.Stroke(ui.Rect{X: sr.X - 0.75, Y: sr.Y - 0.75, W: sr.W + 1.5, H: sr.H + 1.5}, ui.RGBA(255, 255, 255, 0.55), 6, 1.0)
		p.StrokeDashed(sr, frameStroke, 5, 1.3)
		return
	}

	if a.Kind != ToolArrow && a.Kind != ToolLine {
		br := boundsRect()
		rad := float32(4)
		if a.Kind == ToolRect || a.Kind == ToolSpotlight {
			minX, minY, maxX, maxY := a.Bounds()
			rad = EffectiveCornerRadius(a, maxX-minX, maxY-minY) * zoom
		}
		p.Stroke(ui.Rect{X: br.X - 0.75, Y: br.Y - 0.75, W: br.W + 1.5, H: br.H + 1.5}, ui.RGBA(255, 255, 255, 0.50), rad+0.75, 1.0)
		p.StrokeDashed(br, frameStroke, rad, 1.3)
	}

	drawHandleDot := func(cx, cy, r float32) {
		hr := ui.Rect{X: cx - r, Y: cy - r, W: r * 2, H: r * 2}
		p.Shadow(hr, r, 0, 1.5, 4, 0, ui.RGBA(0, 0, 0, 0.28))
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
		var firstLineH float32
		for i, line := range lines {
			measureTxt := line
			if measureTxt == "" {
				measureTxt = " "
			}
			tw, th := p.MeasureText(0, ui.Span{Text: measureTxt, Font: a.FontFamily, Size: fs * zoom, Weight: 600, Color: txtCol})
			maxW = max(maxW, tw)
			if i == 0 {
				firstLineH = th
			}
		}
		maxLineW := maxW / max(zoom, 1e-4)
		lineH, padX, padY, rad, pillW, pillH := computeTextPillMetrics(fs, maxLineW, len(lines))
		lineHZ := lineH * zoom
		padXZ, padYZ, radZ := padX*zoom, padY*zoom, rad*zoom
		pill := ui.Rect{X: sx - padXZ, Y: sy - padYZ, W: pillW * zoom, H: pillH * zoom}
		p.Shadow(pill, radZ, 0, 4*zoom, 12*zoom, 0, ui.RGBA(0, 0, 0, 0.22))
		p.Shadow(pill, radZ, 0, 1*zoom, 3*zoom, 0, ui.RGBA(0, 0, 0, 0.14))
		p.Fill(pill, a.Color, radZ)
		if !IsLightColor(a.Color) && pill.W > 6 && pill.H > 6 {
			inner := ui.Rect{X: pill.X + 0.75, Y: pill.Y + 0.75, W: pill.W - 1.5, H: pill.H - 1.5}
			p.Stroke(inner, ui.RGBA(255, 255, 255, 0.16), max(0, radZ-0.75), 0.75)
		}
		p.Stroke(pill, PillBorderColor(a.Color), radZ, max(1, 1.0*zoom))
		totalTextH := float32(len(lines)-1)*lineHZ + firstLineH
		startY := pill.Y + (pill.H-totalTextH)*0.5
		for i, line := range lines {
			if line != "" {
				p.RichText(sx, startY+float32(i)*lineHZ, 0, ui.Span{Text: line, Font: a.FontFamily, Size: fs * zoom, Weight: 600, Color: txtCol})
			}
		}
		return
	}

	lineH, _, _, _, _, _ := computeTextPillMetrics(fs, 0, len(lines))
	lineHZ := lineH * zoom
	haloCol := TextHaloColor(a.Color)
	strokeW := min(float32(4.4), max(float32(2.2), fs*zoom*0.14))
	shadow := ui.NewTextShadow(0, 1.5*zoom, 4.5*zoom, ui.RGBA(0, 0, 0, 0.26))
	stroke := ui.NewTextStroke(strokeW, haloCol)
	for i, line := range lines {
		if line == "" {
			continue
		}
		ly := sy + float32(i)*lineHZ
		p.RichText(sx, ly, 0, ui.Span{
			Text:   line,
			Font:   a.FontFamily,
			Size:   fs * zoom,
			Weight: 700,
			Color:  a.Color,
			Stroke: stroke,
			Shadow: shadow,
		})
	}
}

func drawLoupeAnnotationLive(p *ui.Painter, a Annotation, ox, oy, zoom float32, selected, isPreview bool) {
	minX, minY, maxX, maxY := a.Bounds()
	w, h := maxX-minX, maxY-minY
	r := ui.Rect{X: ox + minX*zoom, Y: oy + minY*zoom, W: w * zoom, H: h * zoom}
	if r.W < 4 || r.H < 4 {
		return
	}
	z := ClampLoupeZoom(a.LoupeZoom)
	rimCol := loupeAccentColor(a.Color)
	rad := loupeCornerRadius(w, h, a.LoupeRect) * zoom
	isEllipse := !a.LoupeRect && float32(math.Abs(float64(r.W-r.H))) > 0.5

	// Draw detached target reticle & crisp optical leader line first so lens rim sits cleanly above.
	if a.HasLoupeTarget {
		lcx, lcy := (minX+maxX)*0.5, (minY+maxY)*0.5
		fx, fy := a.LoupeTarget.X, a.LoupeTarget.Y
		if math.Hypot(float64(fx-lcx), float64(fy-lcy)) > 8 {
			tw, th := w/z, h/z
			tr := ui.Rect{
				X: ox + (fx-tw*0.5)*zoom,
				Y: oy + (fy-th*0.5)*zoom,
				W: tw * zoom,
				H: th * zoom,
			}
			tRad := loupeCornerRadius(tw, th, a.LoupeRect) * zoom
			if x0, y0, x1, y1, ok := loupeLeaderSegment(minX, minY, maxX, maxY, fx, fy, z, a.LoupeRect); ok {
				leader := (&ui.Path{}).MoveTo(ox+x0*zoom, oy+y0*zoom).LineTo(ox+x1*zoom, oy+y1*zoom)
				p.StrokePath(leader, max(2.8, 3.2*zoom), ui.RGBA(0, 0, 0, 0.34))
				p.StrokePath(leader, max(1.5, 1.8*zoom), rimCol)
			}
			if isEllipse {
				tp := ellipsePath(tr.X+tr.W*0.5, tr.Y+tr.H*0.5, tr.W*0.5, tr.H*0.5)
				p.StrokePath(tp, max(2.6, 3.0*zoom), ui.RGBA(0, 0, 0, 0.36))
				p.StrokePath(tp, max(1.4, 1.6*zoom), rimCol)
			} else {
				p.Stroke(tr, ui.RGBA(0, 0, 0, 0.36), tRad, max(2.6, 3.0*zoom))
				p.Stroke(tr, rimCol, tRad, max(1.4, 1.6*zoom))
			}
		}
	}

	// Soft elevation shadow + dual-contrast optical bezel
	if isEllipse {
		cx, cy, rx, ry := r.X+r.W*0.5, r.Y+r.H*0.5, r.W*0.5, r.H*0.5
		lp := ellipsePath(cx, cy, rx, ry)
		if !isPreview {
			p.StrokePath(ellipsePath(cx, cy+1.5*zoom, rx+0.5, ry+0.5), max(3.6, 4.2*zoom), ui.RGBA(0, 0, 0, 0.24))
		} else {
			p.FillPath(lp, ui.Hex("#1E62F0").Alpha(0.14))
		}
		p.StrokePath(ellipsePath(cx, cy, rx+1, ry+1), max(1.5, 2.2*zoom), ui.RGBA(0, 0, 0, 0.36))
		p.StrokePath(lp, max(1.8, 2.4*zoom), rimCol)
		if rx > 9 && ry > 9 {
			p.StrokePath(ellipsePath(cx, cy, rx-1.5, ry-1.5), 1, ui.RGBA(255, 255, 255, 0.42))
		}
	} else {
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
		au, av := math.Abs(ux), math.Abs(uy)
		tx := math.MaxFloat64
		if au > 1e-6 {
			tx = rx / au
		}
		ty := math.MaxFloat64
		if av > 1e-6 {
			ty = ry / av
		}
		tBox := min(tx, ty)
		cr := min(float64(loupeCornerRadius(float32(rx*2), float32(ry*2), true)), min(rx, ry))
		if cr > 0.5 {
			hx, hy := au*tBox, av*tBox
			cx, cy := rx-cr, ry-cr
			if hx > cx && hy > cy {
				b := au*cx + av*cy
				c := cx*cx + cy*cy - cr*cr
				return b + math.Sqrt(max(0.0, b*b-c))
			}
		}
		return tBox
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
		p.Line(lx, cy-5, lx, cy+5, 3.0, halo)
		p.Line(rx, cy-5, rx, cy+5, 3.0, halo)
		p.Line(cx, tyTop, cx, tyBot, 3.0, halo)
		p.Line(cx-5, tyTop, cx+5, tyTop, 3.0, halo)
		p.Line(cx-5, tyBot, cx+5, tyBot, 3.0, halo)
	}
	p.Line(lx, cy, rx, cy, 1.5, c)
	p.Line(lx, cy-5, lx, cy+5, 1.5, c)
	p.Line(rx, cy-5, rx, cy+5, 1.5, c)
	p.Line(cx, tyTop, cx, tyBot, 1.5, c)
	p.Line(cx-5, tyTop, cx+5, tyTop, 1.5, c)
	p.Line(cx-5, tyBot, cx+5, tyBot, 1.5, c)

	label := fmt.Sprintf("%d × %d px", a.MeasRight-a.MeasLeft+1, a.MeasBottom-a.MeasTop+1)
	span := ui.Span{Text: label, Size: 11.5, Weight: 600, Color: ContrastInk(c)}
	tw, th := p.MeasureText(0, span)
	pill := ui.Rect{X: cx + 8, Y: cy - th - 12, W: tw + 16, H: th + 8}
	pillR := pill.H * 0.5
	p.Shadow(pill, pillR, 0, 3, 9, 0, ui.RGBA(0, 0, 0, 0.24))
	p.Shadow(pill, pillR, 0, 1, 2.5, 0, ui.RGBA(0, 0, 0, 0.14))
	p.Fill(pill, c, pillR)
	p.Stroke(pill, PillBorderColor(c), pillR, 1)
	p.RichText(pill.X+8, pill.Y+(pill.H-th)*0.5-0.25, 0, span)
}

func buildArrowUIPath(g taperedArrowGeom, dx, dy float32) *ui.Path {
	p := &ui.Path{}
	p.MoveTo(g.tailL[0]+dx, g.tailL[1]+dy)
	p.LineTo(g.neckL[0]+dx, g.neckL[1]+dy)
	p.LineTo(g.wingLIn[0]+dx, g.wingLIn[1]+dy)
	p.QuadTo(g.wingL[0]+dx, g.wingL[1]+dy, g.wingLOut[0]+dx, g.wingLOut[1]+dy)
	p.LineTo(g.tipL[0]+dx, g.tipL[1]+dy)
	p.QuadTo(g.tip[0]+dx, g.tip[1]+dy, g.tipR[0]+dx, g.tipR[1]+dy)
	p.LineTo(g.wingROut[0]+dx, g.wingROut[1]+dy)
	p.QuadTo(g.wingR[0]+dx, g.wingR[1]+dy, g.wingRIn[0]+dx, g.wingRIn[1]+dy)
	p.LineTo(g.neckR[0]+dx, g.neckR[1]+dy)
	p.LineTo(g.tailR[0]+dx, g.tailR[1]+dy)
	p.QuadTo(g.tailRCtrl[0]+dx, g.tailRCtrl[1]+dy, g.tailApex[0]+dx, g.tailApex[1]+dy)
	p.QuadTo(g.tailLCtrl[0]+dx, g.tailLCtrl[1]+dy, g.tailL[0]+dx, g.tailL[1]+dy)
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
	outerTol := max(tol, a.StrokeWidth*1.5)
	if a.Kind == ToolMeasure {
		// Allow hitting the dimension pill extending beside the origin.
		pillScale := max(float32(1), tol/10)
		if ix >= a.Start.X-tol && ix <= a.Start.X+116*pillScale && iy >= a.Start.Y-36*pillScale && iy <= a.Start.Y+tol {
			return true
		}
	}
	if ix < minX-outerTol || ix > maxX+outerTol || iy < minY-outerTol || iy > maxY+outerTol {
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
		// Very small hollow boxes have little free border between resize handles,
		// so let their entire compact interior be grabbed to move effortlessly.
		if maxX-minX <= edgeTol*4 && maxY-minY <= edgeTol*4 {
			return true
		}
		return math.Abs(float64(ix-minX)) <= float64(edgeTol) ||
			math.Abs(float64(ix-maxX)) <= float64(edgeTol) ||
			math.Abs(float64(iy-minY)) <= float64(edgeTol) ||
			math.Abs(float64(iy-maxY)) <= float64(edgeTol)
	case ToolSpotlight:
		edgeTol := max(tol, float32(6))
		if maxX-minX <= edgeTol*4 && maxY-minY <= edgeTol*4 {
			return true
		}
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
		if maxX-minX <= edgeTol*4 && maxY-minY <= edgeTol*4 {
			return true
		}
		if rx > edgeTol && ry > edgeTol {
			irx, iry := rx-edgeTol, ry-edgeTol
			if (dx*dx)/(irx*irx)+(dy*dy)/(iry*iry) < 1 {
				return false
			}
		}
		return true
	case ToolMeasure:
		crossTol := max(tol, float32(6))
		return math.Abs(float64(iy-a.Start.Y)) <= float64(crossTol) ||
			math.Abs(float64(ix-a.Start.X)) <= float64(crossTol)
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
