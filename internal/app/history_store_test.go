package app

import (
	"bytes"
	"image"
	"image/color"
	"os"
	"path/filepath"
	"sync"
	"testing"
)

func TestHistoryPersistenceOptInRoundTripAndPrivacyPurge(t *testing.T) {
	tmp := t.TempDir()
	settingsPath := filepath.Join(tmp, "settings.json")
	histDir := filepath.Join(tmp, "history")

	a := New()
	a.SetSettingsPath(settingsPath)
	a.SetHistoryDataDir(histDir)

	if a.PersistHistory() {
		t.Fatalf("expected PersistHistory to default to false (privacy mode)")
	}

	img1 := makeSolidTestImage(64, 48, color.RGBA{R: 20, G: 110, B: 240, A: 255})
	img2 := makeSolidTestImage(80, 50, color.RGBA{R: 240, G: 90, B: 40, A: 255})

	// 1. In default privacy mode, adding history must NOT create disk files.
	a.AddHistoryEntry(img1, "first")
	a.WaitHistoryIO()
	if _, err := os.Stat(histDir); !os.IsNotExist(err) {
		t.Fatalf("expected no history dir on disk while PersistHistory=false, stat err=%v", err)
	}

	// 2. Enabling PersistHistory immediately persists existing in-memory entry + subsequent captures.
	a.SetPersistHistory(true)
	a.AddHistoryEntry(img2, "second")
	a.WaitHistoryIO()

	if _, err := os.Stat(filepath.Join(histDir, "index.json")); err != nil {
		t.Fatalf("expected index.json after enabling PersistHistory: %v", err)
	}

	// 3. Simulated app restart: fresh App loads settings + persisted history without eager thumbs.
	b := New()
	b.SetSettingsPath(settingsPath)
	b.SetHistoryDataDir(histDir)
	if err := b.LoadSettings(); err != nil {
		t.Fatalf("LoadSettings failed: %v", err)
	}
	if !b.PersistHistory() {
		t.Fatalf("expected PersistHistory=true to persist in settings.json")
	}
	if err := b.LoadPersistedHistory(); err != nil {
		t.Fatalf("LoadPersistedHistory failed: %v", err)
	}

	if len(b.history) != 2 {
		t.Fatalf("restored history count = %d, want 2", len(b.history))
	}
	if b.history[0].Title != "second" || b.history[1].Title != "first" {
		t.Fatalf("unexpected restored order: [%q, %q]", b.history[0].Title, b.history[1].Title)
	}
	if b.history[0].Thumb != nil || b.history[1].Thumb != nil {
		t.Fatalf("expected cold LoadPersistedHistory to defer Thumb bitmap decoding until UI renders")
	}
	if decoded := b.history[0].DecodeImage(); decoded == nil || decoded.Bounds().Dx() != 80 || decoded.Bounds().Dy() != 50 {
		t.Fatalf("restored PNG decode mismatch: %v", decoded)
	}
	if bmp := b.EnsureHistoryThumb(b.history[0].ID); bmp == nil {
		t.Fatalf("expected EnsureHistoryThumb to lazily build thumbnail bitmap")
	}

	// 4. Deleting an entry prunes its PNG file from disk.
	delID := b.history[1].ID
	b.DeleteHistoryEntry(delID)
	b.WaitHistoryIO()
	if _, err := os.Stat(filepath.Join(histDir, "capture_1.png")); !os.IsNotExist(err) {
		t.Fatalf("expected deleted capture PNG to be removed from disk, err=%v", err)
	}

	// 5. Disabling PersistHistory purges disk cache immediately while keeping in-memory session history.
	b.SetPersistHistory(false)
	b.WaitHistoryIO()
	if _, err := os.Stat(histDir); !os.IsNotExist(err) {
		t.Fatalf("expected history dir purged on disk when disabling PersistHistory, err=%v", err)
	}
	if len(b.history) != 1 {
		t.Fatalf("disabling disk persistence should keep current session history in memory, got %d", len(b.history))
	}
}

func TestHistoryPersistenceEnforcesQuotaAndPrunesOrphans(t *testing.T) {
	tmp := t.TempDir()
	histDir := filepath.Join(tmp, "history")

	a := New()
	a.SetSettingsPath(filepath.Join(tmp, "settings.json"))
	a.SetHistoryDataDir(histDir)
	a.SetPersistHistory(true)
	a.WaitHistoryIO()

	// Drop an orphan file into the history directory to ensure pruning removes it.
	if err := os.MkdirAll(histDir, 0o755); err != nil {
		t.Fatal(err)
	}
	orphan := filepath.Join(histDir, "stale_orphan.png")
	if err := os.WriteFile(orphan, []byte("orphan"), 0o644); err != nil {
		t.Fatal(err)
	}

	// Add 15 entries (> maxHistoryEntries=12) with 3 MiB synthetic payloads (> 24 MiB hot RAM cap).
	// Koma Roll keeps all 15 indexed on disk (within 128 MiB archive budget) while cooling
	// older entries out of hot RAM so resident PNG bytes stay strictly <= 24 MiB!
	img := image.NewRGBA(image.Rect(0, 0, 16, 16))
	payload := bytes.Repeat([]byte{0x89, 0x50, 0x4E, 0x47}, (3<<20)/4)
	for i := 0; i < 15; i++ {
		a.AddHistoryEntryWithPNG(img, payload, "bulk")
	}
	a.WaitHistoryIO()

	if len(a.history) != 15 {
		t.Fatalf("expected Koma Roll disk archive to retain all 15 entries under 128 MiB cap, got %d", len(a.history))
	}
	hotCount := 0
	totalMem := 0
	for _, h := range a.history {
		if len(h.PNG) > 0 {
			hotCount++
			totalMem += len(h.PNG)
		}
	}
	if hotCount > maxHistoryEntries {
		t.Fatalf("hot in-memory PNG count exceeded cap: %d > %d", hotCount, maxHistoryEntries)
	}
	if totalMem > maxHistoryBytes {
		t.Fatalf("hot in-memory history exceeded 24 MiB byte budget: %d > %d", totalMem, maxHistoryBytes)
	}
	// Verify cold entries transparently load from disk on demand.
	coldID := a.history[len(a.history)-1].ID
	if loaded := a.LoadHistoryPNG(coldID); len(loaded) != len(payload) {
		t.Fatalf("expected cold entry %d to load %d bytes from disk, got %d", coldID, len(payload), len(loaded))
	}
	if _, err := os.Stat(orphan); !os.IsNotExist(err) {
		t.Fatalf("expected orphan file pruned from history directory")
	}
	entries, err := os.ReadDir(histDir)
	if err != nil {
		t.Fatal(err)
	}
	pngCount := 0
	for _, de := range entries {
		if filepath.Ext(de.Name()) == ".png" {
			pngCount++
		}
	}
	if pngCount != len(a.history) {
		t.Fatalf("on-disk PNG count = %d, want %d (matching retained history)", pngCount, len(a.history))
	}
}

func TestHistoryPersistenceConcurrentCaptureAndPrivacyPurgeNoResurrection(t *testing.T) {
	tmp := t.TempDir()
	histDir := filepath.Join(tmp, "history")

	a := New()
	a.SetSettingsPath(filepath.Join(tmp, "settings.json"))
	a.SetHistoryDataDir(histDir)
	a.SetPersistHistory(true)

	img := makeSolidTestImage(64, 48, color.RGBA{R: 40, G: 120, B: 220, A: 255})
	var wg sync.WaitGroup
	for i := 0; i < 6; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 4; j++ {
				a.AddHistoryEntry(img, "concurrent")
			}
		}()
	}
	wg.Wait()

	// Disable persistence while disk worker may still be active: final on-disk state must be purged.
	a.SetPersistHistory(false)
	a.WaitHistoryIO()
	if _, err := os.Stat(histDir); !os.IsNotExist(err) {
		t.Fatalf("expected privacy purge to leave no history dir on disk, stat err=%v", err)
	}
}

func TestHistoryLoadHardeningAndCorruptThumbFailureFlag(t *testing.T) {
	tmp := t.TempDir()
	histDir := filepath.Join(tmp, "history")
	if err := os.MkdirAll(histDir, 0o700); err != nil {
		t.Fatal(err)
	}

	// Valid PNG header with truncated/corrupt body (mimics partial file on disk).
	corruptPNG := []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1A, '\n', 0x00, 0x00}
	if err := os.WriteFile(filepath.Join(histDir, "capture_1.png"), corruptPNG, 0o600); err != nil {
		t.Fatal(err)
	}
	// Non-PNG text file masquerading as capture_2.png.
	if err := os.WriteFile(filepath.Join(histDir, "capture_2.png"), []byte("not a png"), 0o600); err != nil {
		t.Fatal(err)
	}

	indexJSON := `{
  "version": 1,
  "next_id": 5,
  "items": [
    {"id": 1, "file": "capture_1.png", "title": "corrupt", "width": 32, "height": 32},
    {"id": 1, "file": "capture_1.png", "title": "duplicate", "width": 32, "height": 32},
    {"id": 2, "file": "capture_2.png", "title": "non-png", "width": 32, "height": 32},
    {"id": 3, "file": "index.json", "title": "self-ref", "width": 32, "height": 32},
    {"id": 4, "file": "CON", "title": "dos-device", "width": 32, "height": 32},
    {"id": 5, "file": "../escape.png", "title": "traversal", "width": 32, "height": 32}
  ]
}`
	if err := os.WriteFile(filepath.Join(histDir, "index.json"), []byte(indexJSON), 0o600); err != nil {
		t.Fatal(err)
	}

	a := New()
	a.SetSettingsPath(filepath.Join(tmp, "settings.json"))
	a.SetHistoryDataDir(histDir)
	a.mu.Lock()
	a.persistHistory = true
	a.mu.Unlock()

	if err := a.LoadPersistedHistory(); err != nil {
		t.Fatalf("LoadPersistedHistory failed: %v", err)
	}
	// Only ID=1 (deduplicated, canonical filename, PNG magic) should survive load.
	if len(a.history) != 1 || a.history[0].ID != 1 {
		t.Fatalf("unexpected loaded history entries: %+v", a.history)
	}
	// Decoding the corrupt PNG must mark thumbFailed=true so View() never loops.
	if bmp := a.EnsureHistoryThumb(1); bmp != nil {
		t.Fatalf("expected nil thumbnail for corrupt PNG")
	}
	a.mu.Lock()
	failed := a.history[0].thumbFailed
	a.mu.Unlock()
	if !failed {
		t.Fatalf("expected corrupt history entry to be marked thumbFailed=true")
	}
}

func TestSettingsPersistHistoryToggleHeadless(t *testing.T) {
	tmp := t.TempDir()
	a := New()
	a.SetSettingsPath(filepath.Join(tmp, "settings.json"))
	a.SetHistoryDataDir(filepath.Join(tmp, "history"))
	a.editor.OpenSettings()

	tt := newFastUITester(a.editor.View, 1180, 760)

	if a.PersistHistory() {
		t.Fatalf("expected PersistHistory initially false")
	}
	if err := tt.Click("重启后保留历史截图"); err != nil {
		t.Fatalf("failed clicking persist history switch: %v", err)
	}
	if !a.PersistHistory() {
		t.Fatalf("expected clicking switch to enable PersistHistory")
	}
	if err := tt.Click("重启后保留历史截图"); err != nil {
		t.Fatalf("failed toggling persist history switch off: %v", err)
	}
	if a.PersistHistory() {
		t.Fatalf("expected second click to disable PersistHistory")
	}
	a.WaitHistoryIO()
}
