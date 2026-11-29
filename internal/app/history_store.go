package app

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"koma/internal/canvas"
)

const (
	persistedHistoryVersion = 1
	maxHistoryIndexBytes    = 1 << 20        // 1 MiB safety ceiling for index.json
	maxSingleHistoryFile    = maxHistoryBytes * 2
)

var pngMagicPrefix = []byte{0x89, 'P', 'N', 'G'}

type persistedHistoryItem struct {
	ID         int       `json:"id"`
	File       string    `json:"file"`
	Title      string    `json:"title"`
	CapturedAt time.Time `json:"captured_at"`
	Width      int       `json:"width"`
	Height     int       `json:"height"`
}

type persistedHistoryIndex struct {
	Version int                    `json:"version"`
	NextID  int                    `json:"next_id"`
	Items   []persistedHistoryItem `json:"items"`
}

// PersistHistory reports whether recent screenshots are saved across restarts.
// Defaults to false (pure in-memory privacy mode).
func (a *App) PersistHistory() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.persistHistory
}

// SetPersistHistory toggles optional on-disk screenshot history persistence.
// Enabling it schedules syncing current in-memory captures (within budget) off
// the UI thread; disabling it immediately schedules purging cached history files
// from disk while preserving current session captures in memory.
func (a *App) SetPersistHistory(on bool) {
	a.mu.Lock()
	a.persistHistory = on
	a.mu.Unlock()

	_ = a.SaveSettings()
	a.scheduleHistoryDiskSync()
}

// SetHistoryDataDir overrides where optional persisted history PNGs are stored (used by tests).
func (a *App) SetHistoryDataDir(dir string) {
	a.mu.Lock()
	a.historyDataDir = strings.TrimSpace(dir)
	a.mu.Unlock()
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
	nextID := a.nextHistoryID
	overrideDir := a.historyDataDir
	settingsPath := a.settingsPath
	var snap []historyPersistSnapshot
	if enabled {
		snap = make([]historyPersistSnapshot, len(a.history))
		for i, h := range a.history {
			snap[i] = historyPersistSnapshot{
				id:         h.ID,
				title:      h.Title,
				capturedAt: h.CapturedAt,
				width:      h.Width,
				height:     h.Height,
				png:        h.PNG,
				persisted:  h.persisted,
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

// LoadPersistedHistory restores compressed PNG history entries from disk when
// PersistHistory is enabled. Thumbnails are left nil until visibly rendered so
// cold tray startup never decodes images or allocates GPU bitmaps.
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

	entries := make([]HistoryEntry, 0, min(len(idx.Items), maxHistoryEntries))
	seenIDs := make(map[int]struct{}, min(len(idx.Items), maxHistoryEntries))
	totalBytes := 0
	maxID := idx.NextID
	for _, it := range idx.Items {
		if len(entries) >= maxHistoryEntries {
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
		if len(entries) > 0 && totalBytes+int(info.Size()) > maxHistoryBytes {
			break
		}
		pngBytes, err := os.ReadFile(fullPath)
		if err != nil || len(pngBytes) < len(pngMagicPrefix) || !bytes.HasPrefix(pngBytes, pngMagicPrefix) {
			continue
		}
		if len(entries) > 0 && totalBytes+len(pngBytes) > maxHistoryBytes {
			break
		}
		seenIDs[it.ID] = struct{}{}
		totalBytes += len(pngBytes)
		if it.ID > maxID {
			maxID = it.ID
		}
		entries = append(entries, HistoryEntry{
			ID:         it.ID,
			Title:      it.Title,
			CapturedAt: it.CapturedAt,
			PNG:        pngBytes,
			Width:      it.Width,
			Height:     it.Height,
			persisted:  true,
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

// RequestHistoryThumb schedules non-blocking, concurrency-bounded background
// decoding of a lazily restored history thumbnail and notifies Studio when ready.
// Undecodable entries are marked failed once so View() never loops on corrupt PNGs.
func (a *App) RequestHistoryThumb(id int) {
	a.mu.Lock()
	var pngBytes []byte
	found := false
	for i := range a.history {
		if a.history[i].ID == id {
			if a.history[i].Thumb != nil || a.history[i].thumbFailed || a.history[i].thumbLoading || len(a.history[i].PNG) == 0 {
				a.mu.Unlock()
				return
			}
			a.history[i].thumbLoading = true
			pngBytes = a.history[i].PNG
			found = true
			break
		}
	}
	sem := a.thumbSem
	a.mu.Unlock()

	if !found {
		return
	}

	go func() {
		if sem != nil {
			sem <- struct{}{}
			defer func() { <-sem }()
		}
		bmp := buildHistoryThumbBitmap(pngBytes)

		a.mu.Lock()
		for i := range a.history {
			if a.history[i].ID == id {
				a.history[i].thumbLoading = false
				if bmp != nil {
					if a.history[i].Thumb == nil {
						a.history[i].Thumb = bmp
					}
				} else {
					a.history[i].thumbFailed = true
				}
				break
			}
		}
		w := a.editorWin
		a.mu.Unlock()

		if bmp != nil && w != nil {
			w.Update(func() {})
		}
	}()
}

// EnsureHistoryThumb synchronously builds and caches the preview thumbnail bitmap
// for a history entry (primarily for deterministic callers and tests). Entries
// whose PNG bytes cannot be decoded are marked failed so repeated calls never retry.
func (a *App) EnsureHistoryThumb(id int) *ui.Bitmap {
	a.mu.Lock()
	var pngBytes []byte
	for _, h := range a.history {
		if h.ID == id {
			if h.Thumb != nil {
				bmp := h.Thumb
				a.mu.Unlock()
				return bmp
			}
			if h.thumbFailed || len(h.PNG) == 0 {
				a.mu.Unlock()
				return nil
			}
			pngBytes = h.PNG
			break
		}
	}
	a.mu.Unlock()

	if len(pngBytes) == 0 {
		return nil
	}
	bmp := buildHistoryThumbBitmap(pngBytes)

	a.mu.Lock()
	for i := range a.history {
		if a.history[i].ID == id {
			if bmp != nil {
				if a.history[i].Thumb == nil {
					a.history[i].Thumb = bmp
				} else {
					bmp = a.history[i].Thumb
				}
			} else {
				a.history[i].thumbFailed = true
			}
			break
		}
	}
	a.mu.Unlock()
	return bmp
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
	id         int
	title      string
	capturedAt time.Time
	width      int
	height     int
	png        []byte
	persisted  bool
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

	persistedIDs := make([]int, 0, len(snap))
	totalBytes := 0
	for _, s := range snap {
		if len(idx.Items) >= maxHistoryEntries || len(s.png) == 0 {
			continue
		}
		if len(idx.Items) > 0 && totalBytes+len(s.png) > maxHistoryBytes {
			break
		}
		fileName := fmt.Sprintf("capture_%d.png", s.id)
		fullPath := filepath.Join(dir, fileName)
		needWrite := !s.persisted
		if !needWrite {
			if info, err := os.Lstat(fullPath); err != nil || !info.Mode().IsRegular() || info.Size() != int64(len(s.png)) {
				needWrite = true
			}
		}
		if needWrite {
			if err := writeFileAtomic(fullPath, s.png); err != nil {
				continue
			}
			persistedIDs = append(persistedIDs, s.id)
		}
		totalBytes += len(s.png)
		keepFiles[fileName] = struct{}{}
		idx.Items = append(idx.Items, persistedHistoryItem{
			ID:         s.id,
			File:       fileName,
			Title:      s.title,
			CapturedAt: s.capturedAt,
			Width:      s.width,
			Height:     s.height,
		})
	}

	if data, err := json.MarshalIndent(idx, "", "  "); err == nil {
		_ = writeFileAtomic(filepath.Join(dir, "index.json"), data)
	}

	if len(persistedIDs) > 0 {
		idSet := make(map[int]struct{}, len(persistedIDs))
		for _, id := range persistedIDs {
			idSet[id] = struct{}{}
		}
		a.mu.Lock()
		for i := range a.history {
			if _, ok := idSet[a.history[i].ID]; ok {
				a.history[i].persisted = true
			}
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
	}
	a.mu.Unlock()
}

func writeFileAtomic(path string, data []byte) error {
	dir := filepath.Dir(path)
	f, err := os.CreateTemp(dir, ".koma-tmp-*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	_ = f.Chmod(0o600)
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		_ = os.Remove(tmp)
		return err
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		// Windows os.Rename may fail if target already exists on older FS paths; replace cleanly.
		_ = os.Remove(path)
		if err2 := os.Rename(tmp, path); err2 != nil {
			_ = os.Remove(tmp)
			return err2
		}
	}
	return nil
}
