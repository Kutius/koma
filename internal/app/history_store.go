package app

import (
	"bytes"
	"encoding/json"
	"fmt"
	"image"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"koma/internal/canvas"
	"koma/internal/ocr"
)

const (
	persistedHistoryVersion = 2
	maxHistoryIndexBytes    = 4 << 20 // 4 MiB safety ceiling for v2 index.json with OCR snippets
	maxSingleHistoryFile    = maxHistoryBytes * 2
)

var pngMagicPrefix = []byte{0x89, 'P', 'N', 'G'}

type persistedHistoryItem struct {
	ID          int       `json:"id"`
	File        string    `json:"file"`
	Title       string    `json:"title"`
	CapturedAt  time.Time `json:"captured_at"`
	Width       int       `json:"width"`
	Height      int       `json:"height"`
	SizeBytes   int       `json:"size_bytes,omitempty"`
	SourceApp   string    `json:"source_app,omitempty"`
	SourceTitle string    `json:"source_title,omitempty"`
	QRText      string    `json:"qr_text,omitempty"`
	OCRText     string    `json:"ocr_text,omitempty"`
	SavedPath   string    `json:"saved_path,omitempty"`
	IsGame      bool      `json:"is_game,omitempty"`
	Category    string    `json:"category,omitempty"`
	Starred     bool      `json:"starred,omitempty"`
}

type persistedHistoryIndex struct {
	Version int                    `json:"version"`
	NextID  int                    `json:"next_id"`
	Items   []persistedHistoryItem `json:"items"`
}

// PersistHistory reports whether Koma Roll screenshots are saved across restarts.
// Defaults to false (pure in-memory privacy mode).
func (a *App) PersistHistory() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.persistHistory
}

// SetPersistHistory toggles optional on-disk Koma Roll persistence.
// Enabling it schedules syncing current in-memory captures off the UI thread;
// disabling it immediately purges cached history files from disk while keeping
// the hot in-memory session captures (trimmed to the privacy cap).
func (a *App) SetPersistHistory(on bool) {
	a.mu.Lock()
	a.persistHistory = on
	if !on {
		a.thumbGen++
		// Drop cold disk-only entries that no longer have PNGs in memory, then apply privacy cap.
		kept := a.history[:0]
		for _, h := range a.history {
			if len(h.PNG) > 0 {
				h.diskFile = ""
				h.persisted = false
				kept = append(kept, h)
			}
		}
		a.history = kept
		a.trimHistoryLocked()
	}
	a.mu.Unlock()

	_ = a.SaveSettings()
	a.scheduleHistoryDiskSync()
}

// HistoryDataDir returns the local directory used for optional persisted history.
func (a *App) HistoryDataDir() string {
	a.mu.Lock()
	dir := a.historyDataDir
	settingsPath := a.settingsPath
	a.mu.Unlock()
	return resolveHistoryDataDir(dir, settingsPath)
}

func resolveHistoryDataDir(overrideDir, settingsPath string) string {
	if overrideDir != "" {
		return overrideDir
	}
	if settingsPath != "" {
		return filepath.Join(filepath.Dir(settingsPath), "history")
	}
	if userData, err := mygo.App.Path(mygo.PathUserData); err == nil && userData != "" {
		return filepath.Join(userData, "history")
	}
	if cfgDir, err := os.UserConfigDir(); err == nil && cfgDir != "" {
		return filepath.Join(cfgDir, "Koma", "history")
	}
	return filepath.Join(os.TempDir(), "koma-history")
}

// ToggleHistoryStar marks or unmarks a Koma Roll frame as a permanent starred keepsake.
func (a *App) ToggleHistoryStar(id int) bool {
	a.mu.Lock()
	idx := a.findHistoryIndexLocked(id)
	if idx < 0 {
		a.mu.Unlock()
		return false
	}
	a.history[idx].Starred = !a.history[idx].Starred
	starred := a.history[idx].Starred
	persist := a.persistHistory
	w := a.editorWin
	a.mu.Unlock()

	if persist {
		a.scheduleHistoryDiskSync()
	}
	if w != nil {
		w.Update(func() {})
	}
	return starred
}

// SetHistorySavedPath records the saved file path on an existing Koma Roll entry
// so users can reveal the exported file in Explorer/Finder in 1 click.
func (a *App) SetHistorySavedPath(id int, savedPath string) {
	savedPath = strings.TrimSpace(savedPath)
	if id <= 0 || savedPath == "" {
		return
	}
	a.mu.Lock()
	idx := a.findHistoryIndexLocked(id)
	if idx < 0 {
		a.mu.Unlock()
		return
	}
	if a.history[idx].SavedPath == savedPath {
		a.mu.Unlock()
		return
	}
	a.history[idx].SavedPath = savedPath
	persist := a.persistHistory
	w := a.editorWin
	hidden := a.editorHidden
	a.mu.Unlock()

	if persist {
		a.scheduleHistoryDiskSync()
	}
	if w != nil && !hidden {
		w.Update(func() {})
	}
}

// RevealHistoryFile highlights the saved screenshot file on disk in Windows Explorer
// or macOS Finder, returning false if the file no longer exists.
func (a *App) RevealHistoryFile(id int) bool {
	a.mu.Lock()
	idx := a.findHistoryIndexLocked(id)
	var path string
	if idx >= 0 {
		path = strings.TrimSpace(a.history[idx].SavedPath)
	}
	a.mu.Unlock()
	if path == "" {
		return false
	}
	info, err := os.Stat(path)
	if err != nil || info.IsDir() {
		return false
	}
	mygo.Shell.ShowItemInFolder(path)
	return true
}

// ClearUnstarredHistory removes all unstarred Koma Roll frames (preserving ★ starred
// keepsakes), clears Studio if its active document was removed, and syncs disk.
func (a *App) ClearUnstarredHistory() int {
	a.mu.Lock()
	removedIDs := make(map[int]struct{})
	kept := a.history[:0]
	for i := range a.history {
		if a.history[i].Starred {
			kept = append(kept, a.history[i])
			continue
		}
		removedIDs[a.history[i].ID] = struct{}{}
		a.history[i].PNG = nil
		a.history[i].Thumb = nil
	}
	for i := len(kept); i < len(a.history); i++ {
		a.history[i] = HistoryEntry{}
	}
	a.history = kept
	a.thumbGen++
	persist := a.persistHistory
	w := a.editorWin
	ed := a.editor
	a.mu.Unlock()

	removed := len(removedIDs)
	if removed == 0 {
		return 0
	}
	if ed != nil {
		clearIfRemoved := func() {
			if _, hit := removedIDs[ed.activeHistoryID]; hit {
				ed.ClearDocument()
			}
		}
		if w != nil {
			w.Update(clearIfRemoved)
		} else {
			clearIfRemoved()
		}
	}
	if persist {
		a.scheduleHistoryDiskSync()
	}
	reclaimMemoryAsync()
	return removed
}

// ReleaseColdHistoryThumbs drops cached GPU thumbnail bitmaps for older Koma Roll
// entries beyond keepTop when Studio closes to the system tray so idle VRAM stays
// minimal; thumbnails rebuild lazily on demand if the user reopens the Roll drawer.
func (a *App) ReleaseColdHistoryThumbs(keepTop int) {
	if keepTop < 0 {
		keepTop = 0
	}
	a.mu.Lock()
	a.thumbGen++
	released := false
	for i := keepTop; i < len(a.history); i++ {
		if a.history[i].Thumb != nil {
			a.history[i].Thumb = nil
			released = true
		}
		a.history[i].thumbLoading = false
	}
	a.mu.Unlock()
	if released {
		reclaimMemoryAsync()
	}
}

// LoadHistoryPNG returns the PNG bytes for history entry id, transparently reading
// from disk for cold persisted entries without inflating hot session RAM.
func (a *App) LoadHistoryPNG(id int) []byte {
	a.mu.Lock()
	idx := a.findHistoryIndexLocked(id)
	if idx < 0 {
		a.mu.Unlock()
		return nil
	}
	h := a.history[idx]
	if len(h.PNG) > 0 {
		data := h.PNG
		a.mu.Unlock()
		return data
	}
	diskFile := h.diskFile
	overrideDir := a.historyDataDir
	settingsPath := a.settingsPath
	a.mu.Unlock()

	if diskFile == "" || diskFile != fmt.Sprintf("capture_%d.png", id) {
		return nil
	}
	dir := resolveHistoryDataDir(overrideDir, settingsPath)
	if dir == "" {
		return nil
	}
	fullPath := filepath.Join(dir, diskFile)
	info, err := os.Lstat(fullPath)
	if err != nil || !info.Mode().IsRegular() || info.Size() <= 0 || info.Size() > maxSingleHistoryFile {
		return nil
	}
	raw, err := os.ReadFile(fullPath)
	if err != nil || len(raw) < len(pngMagicPrefix) || !bytes.HasPrefix(raw, pngMagicPrefix) {
		return nil
	}
	return raw
}

// DecodeHistoryImage decodes a history entry (hot or cold) into an *image.RGBA on demand.
func (a *App) DecodeHistoryImage(id int) *image.RGBA {
	pngBytes := a.LoadHistoryPNG(id)
	if len(pngBytes) == 0 {
		return nil
	}
	return decodeImageRGBA(pngBytes)
}

// UpdateHistoryOCR attaches indexed OCR text to an existing Koma Roll entry and
// refines its automatic category via the active HistoryClassifier.
func (a *App) UpdateHistoryOCR(id int, rawText string) {
	cleaned := compactOCRText(rawText)
	if cleaned == "" {
		return
	}
	a.mu.Lock()
	idx := a.findHistoryIndexLocked(id)
	if idx < 0 {
		a.mu.Unlock()
		return
	}
	h := &a.history[idx]
	if h.OCRText == cleaned {
		a.mu.Unlock()
		return
	}
	h.OCRText = cleaned
	clf := a.classifier
	if clf == nil {
		clf = RuleClassifier{}
	}
	prevCat := h.Category
	nextCat := clf.Classify(HistoryMeta{
		SourceApp:   h.SourceApp,
		SourceTitle: h.SourceTitle,
		QRText:      h.QRText,
		OCRText:     h.OCRText,
		IsGame:      h.IsGame,
		Starred:     h.Starred,
	}, h.Width, h.Height)
	// Preserve game classification captured from fullscreen geometry unless a QR code was detected.
	if prevCat == CategoryGame && nextCat != CategoryQR {
		nextCat = CategoryGame
	}
	h.Category = nextCat
	persist := a.persistHistory
	w := a.editorWin
	hidden := a.editorHidden
	a.mu.Unlock()

	if persist {
		a.scheduleHistoryDiskSync()
	}
	if w != nil && !hidden {
		w.Update(func() {})
	}
}

// enqueueHistoryOCR schedules a single background low-priority OCR pass for
// Koma Roll full-text search & category refinement, bounding queue size so rapid
// burst captures never accumulate unbounded work.
func (a *App) enqueueHistoryOCR(id int) {
	if id <= 0 {
		return
	}
	a.historyOCRMu.Lock()
	for _, existing := range a.historyOCRQueue {
		if existing == id {
			a.historyOCRMu.Unlock()
			return
		}
	}
	if len(a.historyOCRQueue) >= 16 {
		a.historyOCRQueue = a.historyOCRQueue[1:]
	}
	a.historyOCRQueue = append(a.historyOCRQueue, id)
	if !a.historyOCRRunning {
		a.historyOCRRunning = true
		a.historyOCRDone = make(chan struct{})
		go a.runHistoryOCRWorker()
	}
	a.historyOCRMu.Unlock()
}

// WaitHistoryOCR blocks until queued background OCR indexing finishes (used in tests).
func (a *App) WaitHistoryOCR() {
	for {
		a.historyOCRMu.Lock()
		running := a.historyOCRRunning
		done := a.historyOCRDone
		a.historyOCRMu.Unlock()
		if !running || done == nil {
			return
		}
		<-done
	}
}

const defaultHistoryPPOCRGraceDelay = 2 * time.Second

func (a *App) isQuitting() bool {
	a.mu.Lock()
	q := a.quitting
	a.mu.Unlock()
	return q
}

func (a *App) historyEntryNeedsOCR(id int) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.quitting {
		return false
	}
	idx := a.findHistoryIndexLocked(id)
	if idx < 0 {
		return false
	}
	return strings.TrimSpace(a.history[idx].OCRText) == ""
}

func (a *App) waitBackgroundOCRWindow(delay time.Duration) bool {
	if delay > 0 {
		deadline := time.Now().Add(delay)
		for time.Now().Before(deadline) {
			if a.isQuitting() {
				return false
			}
			step := min(100*time.Millisecond, time.Until(deadline))
			if step > 0 {
				time.Sleep(step)
			}
		}
	}
	// Yield while user-initiated interactive OCR is running so background indexing
	// never steals PPOCREngine's mutex ahead of overlay, Studio, or Pin OCR.
	const maxYield = 15 * time.Second
	yieldStart := time.Now()
	for a.interactiveOCRActive.Load() > 0 {
		if a.isQuitting() {
			return false
		}
		if time.Since(yieldStart) >= maxYield {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	return !a.isQuitting()
}

func (a *App) runHistoryOCRWorker() {
	usedPPOCR := false
	for {
		a.historyOCRMu.Lock()
		if len(a.historyOCRQueue) == 0 {
			a.historyOCRRunning = false
			done := a.historyOCRDone
			a.historyOCRDone = nil
			a.historyOCRMu.Unlock()
			if done != nil {
				close(done)
			}
			if usedPPOCR {
				reclaimMemoryAsync()
			}
			return
		}
		id := a.historyOCRQueue[0]
		a.historyOCRQueue = a.historyOCRQueue[1:]
		a.historyOCRMu.Unlock()

		a.mu.Lock()
		quitting := a.quitting
		hook := a.historyOCRHook
		recHook := a.ocrRecognizeHook
		customDelay := a.historyOCRDelay
		a.mu.Unlock()
		if quitting {
			continue
		}

		if hook == nil {
			eng := a.OCREngine()
			willUsePPOCR := eng == ocr.EnginePPOCRv6 && (recHook != nil || a.PPOCRInstalled())
			delay := time.Duration(0)
			if willUsePPOCR {
				switch {
				case customDelay < 0:
					delay = 0
				case customDelay > 0:
					delay = customDelay
				default:
					delay = defaultHistoryPPOCRGraceDelay
				}
			}
			if delay > 0 || a.interactiveOCRActive.Load() > 0 {
				if !a.waitBackgroundOCRWindow(delay) {
					continue
				}
			}
			if !a.historyEntryNeedsOCR(id) {
				continue
			}
		}

		img := a.DecodeHistoryImage(id)
		if img == nil {
			continue
		}
		var text string
		if hook != nil {
			text = hook(img)
		} else {
			if res, usedEng, err := a.recognizeOCRInternal(img, a.OCREngine()); err == nil {
				text = strings.TrimSpace(res.Text)
				if usedEng == ocr.EnginePPOCRv6 {
					usedPPOCR = true
				}
			}
		}
		img = nil
		if text != "" {
			a.UpdateHistoryOCR(id, text)
		}
	}
}

// scheduleHistoryDiskSync coalesces and serializes all history disk sync/purge
// work onto a self-terminating background worker so UI actions never block on
// multi-megabyte disk I/O and idle tray state retains zero extra goroutines.
func (a *App) scheduleHistoryDiskSync() {
	a.historyIOStateMu.Lock()
	a.historyIOPending = true
	if !a.historyIORunning {
		a.historyIORunning = true
		a.historyIODone = make(chan struct{})
		go a.runHistoryDiskWorker()
	}
	a.historyIOStateMu.Unlock()
}

// WaitHistoryIO blocks until all queued history disk sync or purge work finishes.
// Called during clean application exit and in deterministic persistence tests.
func (a *App) WaitHistoryIO() {
	for {
		a.historyIOStateMu.Lock()
		running := a.historyIORunning
		done := a.historyIODone
		a.historyIOStateMu.Unlock()
		if !running || done == nil {
			return
		}
		<-done
	}
}

func (a *App) runHistoryDiskWorker() {
	for {
		a.historyIOStateMu.Lock()
		if !a.historyIOPending {
			a.historyIORunning = false
			done := a.historyIODone
			a.historyIODone = nil
			a.historyIOStateMu.Unlock()
			if done != nil {
				close(done)
			}
			return
		}
		a.historyIOPending = false
		a.historyIOStateMu.Unlock()

		a.executeHistoryDiskPass()
	}
}

// executeHistoryDiskPass acquires historyIOMu BEFORE reading a.mu (matching
// LoadPersistedHistory's lock order) so a delayed capture can never resurrect
// files after SetPersistHistory(false) or overwrite a newer delete with a stale snapshot.
func (a *App) executeHistoryDiskPass() {
	a.historyIOMu.Lock()
	defer a.historyIOMu.Unlock()

	a.mu.Lock()
	enabled := a.persistHistory
	if enabled {
		a.trimHistoryLocked()
	}
	nextID := a.nextHistoryID
	overrideDir := a.historyDataDir
	settingsPath := a.settingsPath
	var snap []historyPersistSnapshot
	if enabled {
		snap = make([]historyPersistSnapshot, len(a.history))
		for i, h := range a.history {
			snap[i] = historyPersistSnapshot{
				id:          h.ID,
				title:       h.Title,
				capturedAt:  h.CapturedAt,
				width:       h.Width,
				height:      h.Height,
				sizeBytes:   h.sizeBytes,
				sourceApp:   h.SourceApp,
				sourceTitle: h.SourceTitle,
				qrText:      h.QRText,
				ocrText:     h.OCRText,
				savedPath:   h.SavedPath,
				isGame:      h.IsGame,
				category:    h.Category,
				starred:     h.Starred,
				diskFile:    h.diskFile,
				png:         h.PNG,
				persisted:   h.persisted,
			}
		}
	}
	a.mu.Unlock()

	dir := resolveHistoryDataDir(overrideDir, settingsPath)
	if dir == "" {
		return
	}
	if !enabled {
		a.purgePersistedHistoryLocked(dir, overrideDir != "")
		return
	}
	a.syncPersistedHistoryLocked(dir, nextID, snap)
}

// LoadPersistedHistory restores Koma Roll entries from disk when PersistHistory
// is enabled. Only hot entries (within maxHistoryEntries / maxHistoryBytes) load
// PNG bytes eagerly; older entries stay cold on disk (PNG == nil) and thumbnails
// are deferred until visibly rendered so cold tray startup stays feather-light.
func (a *App) LoadPersistedHistory() error {
	if !a.PersistHistory() {
		return nil
	}
	dir := a.HistoryDataDir()
	if dir == "" {
		return nil
	}

	a.historyIOMu.Lock()
	defer a.historyIOMu.Unlock()

	indexPath := filepath.Join(dir, "index.json")
	idxInfo, err := os.Lstat(indexPath)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	if !idxInfo.Mode().IsRegular() || idxInfo.Size() <= 0 || idxInfo.Size() > maxHistoryIndexBytes {
		return fmt.Errorf("history index invalid or oversized")
	}

	raw, err := os.ReadFile(indexPath)
	if err != nil {
		return err
	}
	var idx persistedHistoryIndex
	if err := json.Unmarshal(raw, &idx); err != nil {
		return err
	}

	a.mu.Lock()
	clf := a.classifier
	if clf == nil {
		clf = RuleClassifier{}
	}
	a.mu.Unlock()

	entries := make([]HistoryEntry, 0, min(len(idx.Items), maxPersistedHistoryEntries))
	seenIDs := make(map[int]struct{}, min(len(idx.Items), maxPersistedHistoryEntries))
	totalDiskBytes := 0
	hotCount := 0
	hotBytes := 0
	maxID := idx.NextID

	for _, it := range idx.Items {
		if len(entries) >= maxPersistedHistoryEntries {
			break
		}
		if it.ID <= 0 {
			continue
		}
		if _, dup := seenIDs[it.ID]; dup {
			continue
		}
		// Strict canonical filename check blocks traversal, index.json, ADS, and DOS device names.
		expectedFile := fmt.Sprintf("capture_%d.png", it.ID)
		if it.File != expectedFile {
			continue
		}
		fullPath := filepath.Join(dir, expectedFile)
		info, err := os.Lstat(fullPath)
		if err != nil || !info.Mode().IsRegular() || info.Size() <= 0 || info.Size() > maxSingleHistoryFile {
			continue
		}
		fileSize := int(info.Size())
		if len(entries) > 0 && totalDiskBytes+fileSize > maxPersistedHistoryBytes {
			continue
		}

		// Validate PNG magic prefix; load full bytes into hot RAM only within hot budget.
		var pngBytes []byte
		loadHot := hotCount < maxHistoryEntries && (hotCount == 0 || hotBytes+fileSize <= maxHistoryBytes)
		if loadHot {
			data, err := os.ReadFile(fullPath)
			if err != nil || len(data) < len(pngMagicPrefix) || !bytes.HasPrefix(data, pngMagicPrefix) {
				continue
			}
			pngBytes = data
			fileSize = len(data)
			hotCount++
			hotBytes += fileSize
		} else {
			if !hasValidPNGMagic(fullPath) {
				continue
			}
		}

		seenIDs[it.ID] = struct{}{}
		totalDiskBytes += fileSize
		if it.ID > maxID {
			maxID = it.ID
		}

		meta := HistoryMeta{
			SourceApp:   friendlyAppName(it.SourceApp),
			SourceTitle: strings.TrimSpace(it.SourceTitle),
			QRText:      strings.TrimSpace(it.QRText),
			OCRText:     compactOCRText(it.OCRText),
			SavedPath:   strings.TrimSpace(it.SavedPath),
			IsGame:      it.IsGame,
			Starred:     it.Starred,
		}
		cat := normalizeHistoryCategory(it.Category)
		if it.Category == "" {
			cat = clf.Classify(meta, it.Width, it.Height)
		}

		entries = append(entries, HistoryEntry{
			ID:          it.ID,
			Title:       it.Title,
			CapturedAt:  it.CapturedAt,
			PNG:         pngBytes,
			Width:       it.Width,
			Height:      it.Height,
			SourceApp:   meta.SourceApp,
			SourceTitle: meta.SourceTitle,
			QRText:      meta.QRText,
			OCRText:     meta.OCRText,
			SavedPath:   meta.SavedPath,
			IsGame:      meta.IsGame,
			Category:    cat,
			Starred:     meta.Starred,
			diskFile:    expectedFile,
			sizeBytes:   fileSize,
			persisted:   true,
		})
	}

	a.mu.Lock()
	a.history = entries
	if maxID > a.nextHistoryID {
		a.nextHistoryID = maxID
	}
	a.trimHistoryLocked()
	a.mu.Unlock()
	return nil
}

func hasValidPNGMagic(path string) bool {
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	var hdr [4]byte
	n, err := f.Read(hdr[:])
	return err == nil && n == len(pngMagicPrefix) && bytes.Equal(hdr[:], pngMagicPrefix)
}

func (a *App) findHistoryIndexLocked(id int) int {
	for i := range a.history {
		if a.history[i].ID == id {
			return i
		}
	}
	return -1
}

func (a *App) storeHistoryThumbLocked(id int, bmp *ui.Bitmap, clearLoading bool) *ui.Bitmap {
	idx := a.findHistoryIndexLocked(id)
	if idx < 0 {
		return bmp
	}
	h := &a.history[idx]
	if clearLoading {
		h.thumbLoading = false
	}
	if bmp == nil {
		h.thumbFailed = true
		return nil
	}
	if h.Thumb == nil {
		h.Thumb = bmp
	}
	return h.Thumb
}

// RequestHistoryThumb schedules non-blocking, concurrency-bounded background
// decoding of a lazily restored (hot or cold on-disk) history thumbnail and
// notifies Studio when ready. At most 8 decode jobs queue at once so opening a
// 120-item drawer never triggers a 120-file decode storm, and bumped thumbGen
// cancels in-flight cold decodes immediately when Studio closes to the tray.
func (a *App) RequestHistoryThumb(id int) {
	const maxQueuedThumbs = 8
	a.mu.Lock()
	var pngBytes []byte
	var canLoadCold bool
	gen := a.thumbGen
	if !a.editorHidden && a.thumbsInFlight < maxQueuedThumbs {
		if idx := a.findHistoryIndexLocked(id); idx >= 0 {
			drawerOpen := a.editor == nil || a.editor.historyOpen
			if drawerOpen || idx < 4 {
				h := &a.history[idx]
				if h.Thumb == nil && !h.thumbFailed && !h.thumbLoading {
					if len(h.PNG) > 0 {
						h.thumbLoading = true
						a.thumbsInFlight++
						pngBytes = h.PNG
					} else if h.diskFile != "" {
						h.thumbLoading = true
						a.thumbsInFlight++
						canLoadCold = true
					}
				}
			}
		}
	}
	sem := a.thumbSem
	a.mu.Unlock()

	if len(pngBytes) == 0 && !canLoadCold {
		return
	}

	go func() {
		if sem != nil {
			sem <- struct{}{}
			defer func() { <-sem }()
		}
		a.mu.Lock()
		idx := a.findHistoryIndexLocked(id)
		drawerOpen := a.editor == nil || a.editor.historyOpen
		stale := a.thumbGen != gen || a.editorHidden || idx < 0 || (!drawerOpen && idx >= 4)
		if stale {
			a.thumbsInFlight = max(0, a.thumbsInFlight-1)
			if idx >= 0 {
				a.history[idx].thumbLoading = false
			}
			a.mu.Unlock()
			return
		}
		a.mu.Unlock()

		if len(pngBytes) == 0 && canLoadCold {
			pngBytes = a.LoadHistoryPNG(id)
		}
		bmp := buildHistoryThumbBitmap(pngBytes)

		a.mu.Lock()
		a.thumbsInFlight = max(0, a.thumbsInFlight-1)
		var w *mygo.Window
		idx = a.findHistoryIndexLocked(id)
		drawerOpen = a.editor == nil || a.editor.historyOpen
		if a.thumbGen == gen && !a.editorHidden && idx >= 0 && (drawerOpen || idx < 4) {
			a.storeHistoryThumbLocked(id, bmp, true)
			w = a.editorWin
		} else if idx >= 0 {
			a.history[idx].thumbLoading = false
			bmp = nil
		}
		a.mu.Unlock()

		if w != nil {
			w.Update(func() {})
		}
	}()
}

func buildHistoryThumbBitmap(pngBytes []byte) *ui.Bitmap {
	img := decodeImageRGBA(pngBytes)
	if img == nil {
		return nil
	}
	thumbRGBA := canvas.MakeThumbnail(img, 240, 150)
	img = nil
	if thumbRGBA == nil {
		return nil
	}
	return ui.NewBitmap(thumbRGBA)
}

type historyPersistSnapshot struct {
	id          int
	title       string
	capturedAt  time.Time
	width       int
	height      int
	sizeBytes   int
	sourceApp   string
	sourceTitle string
	qrText      string
	ocrText     string
	savedPath   string
	isGame      bool
	category    HistoryCategory
	starred     bool
	diskFile    string
	png         []byte
	persisted   bool
}

func (a *App) syncPersistedHistoryLocked(dir string, nextID int, snap []historyPersistSnapshot) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return
	}

	keepFiles := make(map[string]struct{}, len(snap)+1)
	keepFiles["index.json"] = struct{}{}
	idx := persistedHistoryIndex{
		Version: persistedHistoryVersion,
		NextID:  nextID,
		Items:   make([]persistedHistoryItem, 0, len(snap)),
	}

	persistedFiles := make(map[int]string, len(snap))
	totalBytes := 0
	for _, s := range snap {
		if len(idx.Items) >= maxPersistedHistoryEntries {
			continue
		}
		fileName := fmt.Sprintf("capture_%d.png", s.id)
		fullPath := filepath.Join(dir, fileName)

		var sizeBytes int
		if len(s.png) > 0 {
			sizeBytes = len(s.png)
			if len(idx.Items) > 0 && totalBytes+sizeBytes > maxPersistedHistoryBytes {
				continue
			}
			needWrite := !s.persisted || s.diskFile != fileName
			if !needWrite {
				if info, err := os.Lstat(fullPath); err != nil || !info.Mode().IsRegular() || info.Size() != int64(sizeBytes) {
					needWrite = true
				}
			}
			if needWrite {
				if err := writeFileAtomic(fullPath, s.png); err != nil {
					continue
				}
			}
			persistedFiles[s.id] = fileName
		} else {
			// Cold entry whose PNG already lives on disk.
			info, err := os.Lstat(fullPath)
			if err != nil || !info.Mode().IsRegular() || info.Size() <= 0 || info.Size() > maxSingleHistoryFile {
				continue
			}
			sizeBytes = int(info.Size())
			if len(idx.Items) > 0 && totalBytes+sizeBytes > maxPersistedHistoryBytes {
				continue
			}
			persistedFiles[s.id] = fileName
		}

		totalBytes += sizeBytes
		keepFiles[fileName] = struct{}{}
		idx.Items = append(idx.Items, persistedHistoryItem{
			ID:          s.id,
			File:        fileName,
			Title:       s.title,
			CapturedAt:  s.capturedAt,
			Width:       s.width,
			Height:      s.height,
			SizeBytes:   sizeBytes,
			SourceApp:   s.sourceApp,
			SourceTitle: s.sourceTitle,
			QRText:      s.qrText,
			OCRText:     s.ocrText,
			SavedPath:   s.savedPath,
			IsGame:      s.isGame,
			Category:    string(s.category),
			Starred:     s.starred,
		})
	}

	if data, err := json.MarshalIndent(idx, "", "  "); err == nil {
		_ = writeFileAtomic(filepath.Join(dir, "index.json"), data)
	}

	if len(persistedFiles) > 0 {
		a.mu.Lock()
		for i := range a.history {
			if fn, ok := persistedFiles[a.history[i].ID]; ok {
				a.history[i].persisted = true
				a.history[i].diskFile = fn
			}
		}
		if a.persistHistory {
			a.trimHotHistoryMemoryLocked()
		}
		a.mu.Unlock()
	}

	// Prune evicted, deleted, or orphaned PNG files so disk usage never exceeds quota.
	if entries, err := os.ReadDir(dir); err == nil {
		for _, de := range entries {
			if de.IsDir() {
				continue
			}
			name := de.Name()
			if _, ok := keepFiles[name]; !ok {
				_ = os.Remove(filepath.Join(dir, name))
			}
		}
	}
}

func (a *App) purgePersistedHistoryLocked(dir string, isOverride bool) {
	clean := filepath.Clean(dir)
	if clean == "" || clean == "." || clean == string(filepath.Separator) {
		return
	}
	base := filepath.Base(clean)
	if !isOverride && base != "history" && base != "koma-history" {
		return
	}
	_ = os.RemoveAll(clean)

	// Mark in-memory entries unpersisted so re-enabling later writes fresh files cleanly.
	a.mu.Lock()
	for i := range a.history {
		a.history[i].persisted = false
		a.history[i].diskFile = ""
	}
	a.mu.Unlock()
}

func writeFileAtomic(path string, data []byte) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".koma-tmp-*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	_ = f.Chmod(0o600)
	_, writeErr := f.Write(data)
	closeErr := f.Close()
	if writeErr != nil || closeErr != nil {
		_ = os.Remove(tmp)
		if writeErr != nil {
			return writeErr
		}
		return closeErr
	}
	if err := os.Rename(tmp, path); err != nil {
		// Windows os.Rename may fail if target already exists; replace cleanly.
		_ = os.Remove(path)
		if err2 := os.Rename(tmp, path); err2 != nil {
			_ = os.Remove(tmp)
			return err2
		}
	}
	return nil
}
