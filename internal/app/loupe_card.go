package app

import (
	"image"

	"github.com/egoist/mygo/ui"

	"koma/internal/winapi"
)

const (
	loupeGridCells = 13
	loupeCellSize  = 11
	loupeGridDim   = loupeGridCells * loupeCellSize // 143 DIPs
	loupePad       = 6                              // Tight Linear-style frame padding
	loupeRow1H     = 26                             // Color swatch + value readout
	loupeRow2H     = 23                             // Restrained Linear keycap strip
	loupeCardW     = loupeGridDim + loupePad*2      // 155 DIPs
	loupeCardH     = loupePad + loupeGridDim + loupeRow1H + 1 + loupeRow2H
	loupeCardR     = 10
	loupeGridR     = 6
)

// pixelLoupeCache holds the reusable 13×13 CPU pixel patch and GPU bitmap
// backing Koma's optical pixel magnifier card (shared by Overlay and Studio).
type pixelLoupeCache struct {
	rgba   *image.RGBA
	bmp    *ui.Bitmap
	lastSX int
	lastSY int
}

func newPixelLoupeCache() pixelLoupeCache {
	return pixelLoupeCache{lastSX: -1, lastSY: -1}
}

func (c *pixelLoupeCache) invalidate() {
	c.lastSX = -1
	c.lastSY = -1
}

func (c *pixelLoupeCache) release() {
	c.rgba = nil
	c.bmp = nil
	c.lastSX = -1
	c.lastSY = -1
}

// computeLoupeCardRect returns the clamped viewport rectangle for the 13×13
// pixel loupe card anchored diagonally away from cursor (cursorX, cursorY).
func computeLoupeCardRect(cursorX, cursorY, viewW, viewH float32) ui.Rect {
	lx := cursorX + 24
	ly := cursorY + 24
	if lx+loupeCardW > viewW-12 {
		lx = cursorX - loupeCardW - 24
	}
	if ly+loupeCardH > viewH-12 {
		ly = cursorY - loupeCardH - 24
	}
	lx = clamp32(lx, 12, viewW-loupeCardW-12)
	ly = clamp32(ly, 12, viewH-loupeCardH-12)
	return ui.Rect{X: lx, Y: ly, W: loupeCardW, H: loupeCardH}
}

type pixelLoupeDrawSpec struct {
	card          ui.Rect
	px, py        int
	imgW, imgH    int
	samplePixel   func(x, y int) (r, g, b, a uint8)
	cr, cg, cb    uint8
	colorFmt      int
	isDark        bool
	accent        ui.Color
	leftKey       string
	leftLabel     string
	showShiftHint bool
}

// drawPixelLoupeCard renders Koma's precision 13×13 optical pixel magnifier
// card (Linear-inspired hairline card + nearest-neighbor pixel grid + swatch +
// micro keycap strip). Shared between the desktop capture overlay and Studio.
func drawPixelLoupeCard(pt *ui.Painter, cache *pixelLoupeCache, spec pixelLoupeDrawSpec) {
	if cache == nil || spec.imgW <= 0 || spec.imgH <= 0 || spec.samplePixel == nil {
		return
	}
	card := spec.card
	lx, ly := card.X, card.Y

	var (
		bgCol       ui.Color
		footerBg    ui.Color
		borderCol   ui.Color
		dividerCol  ui.Color
		kbdBg       ui.Color
		kbdBorder   ui.Color
		kbdText     ui.Color
		hintText    ui.Color
		primaryText ui.Color
	)
	if spec.isDark {
		pt.Shadow(card, loupeCardR, 0, 12, 28, 0, ui.RGBA(0, 0, 0, 0.48))
		pt.Shadow(card, loupeCardR, 0, 2, 6, 0, ui.RGBA(0, 0, 0, 0.30))
		bgCol = ui.RGBA(20, 21, 24, 0.95)
		footerBg = ui.RGBA(255, 255, 255, 0.028)
		borderCol = ui.RGBA(255, 255, 255, 0.115)
		dividerCol = ui.RGBA(255, 255, 255, 0.08)
		kbdBg = ui.RGBA(255, 255, 255, 0.065)
		kbdBorder = ui.RGBA(255, 255, 255, 0.14)
		kbdText = ui.RGBA(238, 239, 242, 0.90)
		hintText = ui.RGBA(168, 171, 178, 0.78)
		primaryText = ui.RGBA(244, 245, 247, 0.96)
	} else {
		pt.Shadow(card, loupeCardR, 0, 10, 24, 0, ui.RGBA(15, 18, 26, 0.12))
		pt.Shadow(card, loupeCardR, 0, 2, 6, 0, ui.RGBA(15, 18, 26, 0.06))
		bgCol = ui.RGBA(252, 252, 253, 0.97)
		footerBg = ui.RGBA(15, 18, 26, 0.026)
		borderCol = ui.RGBA(15, 18, 26, 0.105)
		dividerCol = ui.RGBA(15, 18, 26, 0.075)
		kbdBg = ui.RGBA(255, 255, 255, 0.92)
		kbdBorder = ui.RGBA(15, 18, 26, 0.14)
		kbdText = ui.RGBA(28, 30, 34, 0.88)
		hintText = ui.RGBA(96, 100, 110, 0.85)
		primaryText = ui.RGBA(20, 21, 24, 0.95)
	}

	dividerY := ly + loupePad + loupeGridDim + loupeRow1H
	pt.Clip(card, loupeCardR, func() {
		pt.Fill(card, bgCol, loupeCardR)
		pt.Fill(ui.Rect{X: lx, Y: dividerY, W: loupeCardW, H: loupeCardH - (dividerY - ly)}, footerBg, 0)
		pt.Line(lx, dividerY+0.5, lx+loupeCardW, dividerY+0.5, 1, dividerCol)
	})
	pt.Stroke(card, borderCol, loupeCardR, 1)

	half := loupeGridCells / 2
	sx := winapi.ClampInt(spec.px-half, 0, max(0, spec.imgW-loupeGridCells))
	sy := winapi.ClampInt(spec.py-half, 0, max(0, spec.imgH-loupeGridCells))
	dstGrid := ui.Rect{X: lx + loupePad, Y: ly + loupePad, W: loupeGridDim, H: loupeGridDim}

	if cache.rgba == nil {
		cache.rgba = image.NewRGBA(image.Rect(0, 0, loupeGridCells, loupeGridCells))
	}
	if cache.bmp == nil || sx != cache.lastSX || sy != cache.lastSY {
		for row := 0; row < loupeGridCells; row++ {
			srcY := winapi.ClampInt(sy+row, 0, spec.imgH-1)
			dOff := row * cache.rgba.Stride
			for col := 0; col < loupeGridCells; col++ {
				srcX := winapi.ClampInt(sx+col, 0, spec.imgW-1)
				pr, pg, pb, pa := spec.samplePixel(srcX, srcY)
				off := dOff + col*4
				cache.rgba.Pix[off] = pr
				cache.rgba.Pix[off+1] = pg
				cache.rgba.Pix[off+2] = pb
				cache.rgba.Pix[off+3] = pa
			}
		}
		if cache.bmp == nil {
			cache.bmp = ui.NewBitmap(cache.rgba).Pixelated()
		} else {
			cache.bmp.Update(cache.rgba)
		}
		cache.lastSX, cache.lastSY = sx, sy
	}

	pt.Clip(dstGrid, loupeGridR, func() {
		pt.Image(cache.bmp, dstGrid, ui.FillBox)
		gridLine := ui.RGBA(255, 255, 255, 0.12)
		for i := 1; i < loupeGridCells; i++ {
			off := float32(i * loupeCellSize)
			pt.Line(dstGrid.X+off, dstGrid.Y, dstGrid.X+off, dstGrid.Y+loupeGridDim, 0.75, gridLine)
			pt.Line(dstGrid.X, dstGrid.Y+off, dstGrid.X+loupeGridDim, dstGrid.Y+off, 0.75, gridLine)
		}
		cxCell := winapi.ClampInt(spec.px-sx, 0, loupeGridCells-1)
		cyCell := winapi.ClampInt(spec.py-sy, 0, loupeGridCells-1)
		axisTint := ui.RGBA(255, 255, 255, 0.10)
		pt.Fill(ui.Rect{X: dstGrid.X + float32(cxCell*loupeCellSize), Y: dstGrid.Y, W: loupeCellSize, H: loupeGridDim}, axisTint, 0)
		pt.Fill(ui.Rect{X: dstGrid.X, Y: dstGrid.Y + float32(cyCell*loupeCellSize), W: loupeGridDim, H: loupeCellSize}, axisTint, 0)

		cellR := ui.Rect{
			X: dstGrid.X + float32(cxCell*loupeCellSize),
			Y: dstGrid.Y + float32(cyCell*loupeCellSize),
			W: loupeCellSize,
			H: loupeCellSize,
		}
		pt.Stroke(ui.Rect{X: cellR.X - 1, Y: cellR.Y - 1, W: cellR.W + 2, H: cellR.H + 2}, ui.RGBA(255, 255, 255, 0.92), 2, 1.1)
		pt.Stroke(cellR, spec.accent, 1.5, 1.6)
	})
	pt.Stroke(dstGrid, borderCol, loupeGridR, 1)

	colStr := FormatPickedColor(spec.cr, spec.cg, spec.cb, spec.colorFmt)

	// Row 1: Rounded-square swatch + pure color value
	colSize := float32(11.5)
	if len(colStr) > 14 {
		colSize = 9.2
	} else if len(colStr) > 9 {
		colSize = 10.0
	}
	colSpan := ui.Span{Text: colStr, Size: colSize, Weight: 600, Color: primaryText}
	_, colTH := pt.MeasureText(0, colSpan)
	row1MidY := dstGrid.Y + loupeGridDim + loupeRow1H*0.5
	swatchR := ui.Rect{X: lx + 9, Y: row1MidY - 5, W: 10, H: 10}
	pt.Fill(swatchR, ui.RGB(spec.cr, spec.cg, spec.cb), 3)
	pt.Stroke(swatchR, borderCol, 3, 1)
	pt.RichText(lx+25, row1MidY-colTH*0.5-0.5, 0, colSpan)

	// Row 2: Restrained Linear micro keycap strip
	row2MidY := dividerY + 1 + loupeRow2H*0.5
	drawMicroKbd := func(x float32, keyLabel string) float32 {
		ks := ui.Span{Text: keyLabel, Size: 8.8, Weight: 600, Color: kbdText}
		kw, kh := pt.MeasureText(0, ks)
		boxW := max(14, kw+7)
		boxH := float32(14)
		kr := ui.Rect{X: x, Y: row2MidY - boxH*0.5, W: boxW, H: boxH}
		pt.Fill(kr, kbdBg, 3.5)
		pt.Stroke(kr, kbdBorder, 3.5, 1)
		pt.RichText(x+(boxW-kw)*0.5, row2MidY-kh*0.5-0.4, 0, ks)
		return boxW
	}

	leftKey := spec.leftKey
	leftLabel := spec.leftLabel
	if leftKey == "" {
		leftKey = "C"
	}
	if leftLabel == "" {
		leftLabel = "复制"
	}
	cW := drawMicroKbd(lx+9, leftKey)
	copySpan := ui.Span{Text: leftLabel, Size: 9.2, Weight: 500, Color: hintText}
	_, copyH := pt.MeasureText(0, copySpan)
	pt.RichText(lx+9+cW+4.5, row2MidY-copyH*0.5-0.4, 0, copySpan)

	if spec.showShiftHint {
		switchSpan := ui.Span{Text: "切换", Size: 9.2, Weight: 500, Color: hintText}
		swW, swH := pt.MeasureText(0, switchSpan)
		shiftSpan := ui.Span{Text: "Shift", Size: 8.8, Weight: 600, Color: kbdText}
		shTextW, _ := pt.MeasureText(0, shiftSpan)
		shBoxW := max(26, shTextW+7)
		rightStartX := lx + loupeCardW - 9 - swW - 4.5 - shBoxW
		drawMicroKbd(rightStartX, "Shift")
		pt.RichText(rightStartX+shBoxW+4.5, row2MidY-swH*0.5-0.4, 0, switchSpan)
	}
}
