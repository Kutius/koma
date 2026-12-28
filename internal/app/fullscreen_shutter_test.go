package app

import (
	"image"
	"image/color"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"koma/internal/winapi"
)

func TestFullscreenShutterModesZeroFocusTheftAndAtomicBurst(t *testing.T) {
	tmp := t.TempDir()
	saveDir := filepath.Join(tmp, "screenshots")
	histDir := filepath.Join(tmp, "history")
	cfgPath := filepath.Join(tmp, "settings.json")

	a := New()
	a.SetSettingsPath(cfgPath)
	a.SetSaveDir(saveDir)
	a.SetHistoryDataDir(histDir)
	a.SetPersistHistory(true)
	defer a.WaitHistoryIO()

	var clipMu sync.Mutex
	clipCount := 0
	a.clipboardImageHook = func(b []byte) {
		if len(b) > 0 {
			clipMu.Lock()
			clipCount++
			clipMu.Unlock()
		}
	}

	if got := a.FullscreenCaptureMode(); got != FullscreenSaveAndCopy {
		t.Fatalf("default FullscreenCaptureMode = %q, want %q", got, FullscreenSaveAndCopy)
	}

	mon := winapi.Monitor{
		Bounds: image.Rect(0, 0, 1920, 1080),
		Work:   image.Rect(0, 0, 1920, 1032),
		Scale:  1.5,
	}
	fgGame := winapi.WindowInfo{
		AppName: "BlackMythWukong",
		Title:   "黑神话：悟空",
		IsGame:  true,
		Bounds:  mon.Bounds,
	}
	frame := makeSolidTestImage(320, 180, color.RGBA{R: 40, G: 80, B: 160, A: 255})

	// 1. Default Steam-F12 silent shutter: saves to disk, copies to clipboard, indexes as CategoryGame,
	// and NEVER opens or focuses Studio (editor.baseImg remains nil!).
	a.processFullscreenCapture(frame, mon, fgGame, false)
	if a.editor.baseImg != nil || a.editorWin != nil {
		t.Fatalf("expected silent fullscreen hotkey capture NOT to open Studio or steal focus")
	}
	if clipCount != 1 {
		t.Fatalf("expected clipboard image copy count = 1, got %d", clipCount)
	}
	a.mu.Lock()
	if len(a.history) != 1 {
		a.mu.Unlock()
		t.Fatalf("expected 1 Roll entry, got %d", len(a.history))
	}
	h0 := a.history[0]
	a.mu.Unlock()

	if h0.Category != CategoryGame || h0.SourceApp != "BlackMythWukong" {
		t.Fatalf("expected CategoryGame / BlackMythWukong, got cat=%q app=%q", h0.Category, h0.SourceApp)
	}
	if h0.SavedPath == "" {
		t.Fatalf("expected SavedPath recorded on HistoryEntry")
	}
	if fi, err := os.Stat(h0.SavedPath); err != nil || fi.Size() == 0 {
		t.Fatalf("expected saved PNG on disk at %q: err=%v", h0.SavedPath, err)
	}

	// 2. Rapid 8-frame concurrent F12 burst within the same second: zero overwrites!
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			img := makeSolidTestImage(160, 90, color.RGBA{R: uint8(20 * idx), G: 120, B: 200, A: 255})
			a.processFullscreenCapture(img, mon, fgGame, false)
		}(i)
	}
	wg.Wait()
	a.WaitHistoryIO()

	files, err := os.ReadDir(saveDir)
	if err != nil {
		t.Fatalf("ReadDir(saveDir): %v", err)
	}
	pngFiles := 0
	for _, f := range files {
		if filepath.Ext(f.Name()) == ".png" {
			pngFiles++
		}
	}
	if pngFiles != 9 {
		t.Fatalf("expected 1 + 8 = 9 distinct atomic PNG files on disk after burst, got %d", pngFiles)
	}

	// 3. FullscreenCopyOnly mode: copies & adds to Roll without writing new disk files.
	a.SetFullscreenCaptureMode(FullscreenCopyOnly)
	a.processFullscreenCapture(frame, mon, fgGame, false)
	filesAfterCopy, _ := os.ReadDir(saveDir)
	if len(filesAfterCopy) != len(files) {
		t.Fatalf("expected FullscreenCopyOnly not to write new files to saveDir")
	}
	if a.editor.baseImg != nil {
		t.Fatalf("expected FullscreenCopyOnly not to open Studio")
	}

	// 4. FullscreenOpenStudio mode (and settings persistence round-trip).
	a.SetFullscreenCaptureMode(FullscreenOpenStudio)
	b := New()
	b.SetSettingsPath(cfgPath)
	b.SetHistoryDataDir(histDir)
	if err := b.LoadSettings(); err != nil {
		t.Fatalf("LoadSettings: %v", err)
	}
	if got := b.FullscreenCaptureMode(); got != FullscreenOpenStudio {
		t.Fatalf("persisted FullscreenCaptureMode = %q, want %q", got, FullscreenOpenStudio)
	}
	if err := b.LoadPersistedHistory(); err != nil {
		t.Fatalf("LoadPersistedHistory: %v", err)
	}
	if len(b.history) < 9 || b.history[len(b.history)-1].SavedPath == "" || b.history[len(b.history)-1].Category != CategoryGame {
		t.Fatalf("expected SavedPath and CategoryGame to survive Koma Roll disk reload: %+v", b.history[len(b.history)-1])
	}

	a.processFullscreenCapture(frame, mon, fgGame, false)
	if a.editor.baseImg == nil {
		t.Fatalf("expected FullscreenOpenStudio to load capture onto Studio stage")
	}
}
