//go:build darwin

package winapi

import (
	"image"
	"image/color"
	"runtime"
	"strings"
	"sync"
	"testing"
	"unsafe"

	"github.com/ebitengine/purego/objc"
	"github.com/egoist/mygo/ui"
)

func TestDarwinMonitorsAndCoordinateRoundTrip(t *testing.T) {
	mons := ListMonitors()
	if len(mons) == 0 {
		t.Fatalf("expected at least 1 active macOS display")
	}
	for i, m := range mons {
		if m.Handle == 0 || m.Bounds.Empty() || m.Scale <= 0 || m.DPI < 96 {
			t.Errorf("monitor[%d] invalid: %+v", i, m)
		}
		t.Logf("Monitor[%d]: id=%d name=%q bounds=%v work=%v scale=%.2f dpi=%d primary=%v hdr=%v",
			i, m.Handle, m.DeviceName, m.Bounds, m.Work, m.Scale, m.DPI, m.Primary, m.HDREnabled)
	}
	vb := VirtualDesktopBounds()
	if vb.Empty() {
		t.Fatalf("VirtualDesktopBounds() returned empty rect")
	}
	if x, y, ok := GetCursorPosPx(); !ok {
		t.Fatalf("GetCursorPosPx() returned ok=false")
	} else {
		t.Logf("Cursor px=(%d, %d)", x, y)
	}
}

func TestDarwinMixedDPICoordinateMapping(t *testing.T) {
	// Simulate MacBook Pro Retina (2x, 1512x982 pts) + 1080p external monitor (1x, 1920x1080 pts) at x=1512.
	geos := []darwinMonitorGeo{
		{
			mon: Monitor{
				Handle: 1,
				Bounds: image.Rect(0, 0, 3024, 1964),
				Scale:  2.0,
				DPI:    192,
			},
			cgBounds: cgRect{Origin: cgPoint{0, 0}, Size: cgSize{1512, 982}},
			scale:    2.0,
		},
		{
			mon: Monitor{
				Handle: 2,
				Bounds: image.Rect(3024, 0, 4944, 1080),
				Scale:  1.0,
				DPI:    96,
			},
			cgBounds: cgRect{Origin: cgPoint{1512, 0}, Size: cgSize{1920, 1080}},
			scale:    1.0,
		},
	}

	// Ensure zero overlap between monitors.
	if !geos[0].mon.Bounds.Intersect(geos[1].mon.Bounds).Empty() {
		t.Fatalf("mixed-DPI monitors overlap: %v vs %v", geos[0].mon.Bounds, geos[1].mon.Bounds)
	}

	// Round-trip on 2x monitor.
	p0, ok := cgPointToPhys(geos, 100, 200)
	if !ok || p0 != image.Pt(200, 400) {
		t.Fatalf("cgPointToPhys(100,200) = %v, %v; want (200,400)", p0, ok)
	}
	cx0, cy0, m0, ok := physPointToCG(geos, 200, 400)
	if !ok || m0.mon.Handle != 1 || cx0 != 100 || cy0 != 200 {
		t.Fatalf("physPointToCG(200,400) = (%.1f,%.1f) id=%d ok=%v", cx0, cy0, m0.mon.Handle, ok)
	}

	// Round-trip on 1x external monitor.
	p1, ok := cgPointToPhys(geos, 1612, 300)
	if !ok || p1 != image.Pt(3124, 300) {
		t.Fatalf("cgPointToPhys(1612,300) = %v, %v; want (3124,300)", p1, ok)
	}
	cx1, cy1, m1, ok := physPointToCG(geos, 3124, 300)
	if !ok || m1.mon.Handle != 2 || cx1 != 1612 || cy1 != 300 {
		t.Fatalf("physPointToCG(3124,300) = (%.1f,%.1f) id=%d ok=%v", cx1, cy1, m1.mon.Handle, ok)
	}
}

func TestDarwinVisionOCRCJKAndEnglish(t *testing.T) {
	svg := `<svg xmlns="http://www.w3.org/2000/svg" width="560" height="160" viewBox="0 0 560 160">
		<rect width="560" height="160" fill="#ffffff"/>
		<text x="28" y="68" fill="#111111" font-family="PingFang SC, Helvetica Neue, sans-serif" font-size="36" font-weight="600">一帧清光 Koma</text>
		<text x="28" y="124" fill="#111111" font-family="SF Mono, Menlo, monospace" font-size="30" font-weight="500">macOS 2026</text>
	</svg>`
	parsed, err := ui.ParseSVG([]byte(svg))
	if err != nil {
		t.Fatalf("ParseSVG failed: %v", err)
	}
	img := parsed.Image(560, 160, color.White)
	res, err := RecognizeText(img)
	if err != nil {
		t.Fatalf("RecognizeText failed: %v", err)
	}
	t.Logf("Vision OCR CJK+EN output: %q (%d words)", res.Text, len(res.Words))
	if !strings.Contains(res.Text, "Koma") && !strings.Contains(res.Text, "2026") {
		t.Fatalf("expected Vision OCR to recognize Koma/2026, got %q", res.Text)
	}
	if len(res.Words) < 4 {
		t.Fatalf("expected per-word/char Vision bounding boxes, got %d words", len(res.Words))
	}
}

func TestDarwinVisionTokenSplittingAndExcludedOwners(t *testing.T) {
	toks := splitVisionTokens("一帧 Koma 2026！")
	want := []struct {
		text  string
		start int
		n     int
	}{
		{"一", 0, 1},
		{"帧", 1, 1},
		{"Koma", 3, 4},
		{"2026", 8, 4},
		{"！", 12, 1},
	}
	if len(toks) != len(want) {
		t.Fatalf("splitVisionTokens count = %d, want %d: %+v", len(toks), len(want), toks)
	}
	for i, w := range want {
		if toks[i].text != w.text || toks[i].utf16Start != w.start || toks[i].utf16Len != w.n {
			t.Errorf("token[%d] = %+v, want %+v", i, toks[i], w)
		}
	}

	for _, owner := range []string{"Window Server", "Dock", "Wallpaper", "WindowManager"} {
		if !alwaysExcludedOwners[owner] {
			t.Errorf("expected system owner %q to be unconditionally excluded", owner)
		}
	}
}

func TestDarwinScreenGrabber(t *testing.T) {
	if !HasScreenCapturePermission() {
		t.Skip("Screen Recording permission not granted to test runner")
	}
	g, err := NewScreenGrabber(image.Rect(100, 100, 500, 500))
	if err != nil {
		t.Fatalf("NewScreenGrabber failed: %v", err)
	}
	defer g.Close()
	var buf *image.RGBA
	for i := 0; i < 3; i++ {
		buf, err = g.GrabInto(buf)
		if err != nil {
			t.Fatalf("GrabInto[%d] failed: %v", i, err)
		}
		if buf == nil || buf.Bounds().Empty() {
			t.Fatalf("GrabInto[%d] returned empty image", i)
		}
	}
}

func TestDarwinAutoreleasePoolConcurrentThreadSafety(t *testing.T) {
	// Guard against missing runtime.LockOSThread() in withAutoreleasePool, which
	// causes SIGSEGV in objc_autoreleasePoolPop when Go migrates goroutines across OS threads.
	var wg sync.WaitGroup
	for g := 0; g < 16; g++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 40; i++ {
				withAutoreleasePool(func() {
					_ = nsString("KomaAutoreleaseStress")
					_ = snapshotMonitors()
				})
			}
		}()
	}
	wg.Wait()
}

func TestDarwinCGImageCropTopLeftOrigin(t *testing.T) {
	initDarwinLibs()
	if cgImageCreate == nil || cgDataProviderCreateWithData == nil || cgImageCreateWithImageInRect == nil {
		t.Fatalf("expected CoreGraphics image crop functions to be resolved")
	}

	// Build a 100x80 RGBA image with RED top half (y=0..39) and BLUE bottom half (y=40..79).
	const w, h = 100, 80
	src := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		c := color.RGBA{R: 220, G: 30, B: 30, A: 255}
		if y >= h/2 {
			c = color.RGBA{R: 30, G: 80, B: 230, A: 255}
		}
		for x := 0; x < w; x++ {
			src.SetRGBA(x, y, c)
		}
	}

	defer runtime.KeepAlive(src.Pix)
	prov := cgDataProviderCreateWithData(0, unsafe.Pointer(&src.Pix[0]), uintptr(len(src.Pix)), 0)
	if prov == 0 {
		t.Fatalf("CGDataProviderCreateWithData failed")
	}
	defer cgDataProviderRelease(prov)

	cs := createSRGBColorSpace()
	if cs == 0 {
		t.Fatalf("createSRGBColorSpace failed")
	}
	defer cgColorSpaceRelease(cs)

	cgImg := cgImageCreate(
		w, h, 8, 32, uintptr(src.Stride), cs,
		uint32(kCGImageAlphaPremultipliedLast|kCGBitmapByteOrder32Big),
		prov, 0, false, 0,
	)
	if cgImg == 0 {
		t.Fatalf("CGImageCreate failed")
	}
	defer cgImageRelease(cgImg)

	// Crop an odd-sized top-left region (11, 5)-(62, 36) -> must be 51x31 and pure RED.
	topCrop := image.Rect(11, 5, 62, 36)
	outTop, err := cropCGImageToRGBA(cgImg, w, h, &topCrop, nil)
	if err != nil {
		t.Fatalf("cropCGImageToRGBA(top) failed: %v", err)
	}
	if outTop.Bounds().Dx() != 51 || outTop.Bounds().Dy() != 31 {
		t.Fatalf("top crop dims = %dx%d, want 51x31", outTop.Bounds().Dx(), outTop.Bounds().Dy())
	}
	pxTop := outTop.RGBAAt(25, 15)
	if pxTop.R < 200 || pxTop.B > 60 {
		t.Fatalf("top crop pixel = %+v, want RED (top-left origin)", pxTop)
	}

	// Crop a bottom region (10, 45)-(61, 76) -> must be 51x31 and pure BLUE.
	botCrop := image.Rect(10, 45, 61, 76)
	outBot, err := cropCGImageToRGBA(cgImg, w, h, &botCrop, outTop)
	if err != nil {
		t.Fatalf("cropCGImageToRGBA(bot) failed: %v", err)
	}
	pxBot := outBot.RGBAAt(25, 15)
	if pxBot.B < 200 || pxBot.R > 60 {
		t.Fatalf("bottom crop pixel = %+v, want BLUE (top-left origin)", pxBot)
	}

	// Verify SCContentFilter supports excludingApplications:exceptingWindows: when SCK is available.
	if sckAvailable() {
		cls := objc.ID(objc.GetClass("SCContentFilter"))
		if cls.Send(sel("instancesRespondToSelector:"), sel("initWithDisplay:excludingApplications:exceptingWindows:")) == 0 {
			t.Errorf("SCContentFilter missing initWithDisplay:excludingApplications:exceptingWindows:")
		}
	}
}

func TestDarwinVisionReadingOrderSortTransitive(t *testing.T) {
	// Deliberately construct an input that forms a cycle under a naive tolerance comparator:
	// A(x=100,midY=10), B(x=50,midY=15), C(x=10,midY=20) with height=12 (tol=6),
	// plus a second clearly lower row with two columns.
	items := []ocrLineItem{
		{text: "R2-right", rect: image.Rect(160, 48, 220, 62)},
		{text: "A", rect: image.Rect(100, 4, 140, 16)},
		{text: "C", rect: image.Rect(10, 14, 40, 26)},
		{text: "R2-left", rect: image.Rect(10, 50, 80, 64)},
		{text: "B", rect: image.Rect(50, 9, 90, 21)},
	}
	sortOCRLineItems(items)
	got := make([]string, len(items))
	for i, it := range items {
		got[i] = it.text
	}
	want := []string{"B", "A", "C", "R2-left", "R2-right"}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("sortOCRLineItems order = %v, want %v", got, want)
		}
	}
}
