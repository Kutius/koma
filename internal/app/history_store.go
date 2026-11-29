package app

import (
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

const persistedHistoryVersion = 1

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
// Enabling it immediately syncs current in-memory captures (within budget);
// disabling it immediately removes cached history files from disk while keeping
// current session captures in memory.
func (a *App) SetPersistHistory(on bool) {
	a.mu.Lock()
	prev := a.persistHistory
	a.persistHistory = on
	a.mu.Unlock()

	_ = a.SaveSettings()
	if on {
		a.syncPersistedHistory()
	} else if prev {
		a.purgePersistedHistory()
	}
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
	if dir != "" {
		return dir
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

	raw, err := os.ReadFile(filepath.Join(dir, "index.json"))
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	var idx persistedHistoryIndex
	if err := json.Unmarshal(raw, &idx); err != nil {
		return err
	}

	entries := make([]HistoryEntry, 0, min(len(idx.Items), maxHistoryEntries))
	totalBytes := 0
	maxID := idx.NextID
	for _, it := range idx.Items {
		if len(entries) >= maxHistoryEntries {
			break
		}
		if it.ID <= 0 || it.File == "" || filepath.Base(it.File) != it.File {
			continue
		}
		pngBytes, err := os.ReadFile(filepath.Join(dir, it.File))
		if err != nil || len(pngBytes) == 0 {
			continue
		}
		if len(entries) > 0 && totalBytes+len(pngBytes) > maxHistoryBytes {
			break
		}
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

// EnsureHistoryThumb lazily builds and caches the small preview thumbnail bitmap
// for a history entry loaded from disk without decoding on cold tray startup.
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
			pngBytes = h.PNG
			break
		}
	}
	a.mu.Unlock()

	if len(pngBytes) == 0 {
		return nil
	}
	img := decodeImageRGBA(pngBytes)
	if img == nil {
		return nil
	}
	thumbRGBA := canvas.MakeThumbnail(img, 240, 150)
	if thumbRGBA == nil {
		return nil
	}
	bmp := ui.NewBitmap(thumbRGBA)

	a.mu.Lock()
	for i := range a.history {
		if a.history[i].ID == id {
			if a.history[i].Thumb == nil {
				a.history[i].Thumb = bmp
			} else {
				bmp = a.history[i].Thumb
			}
			break
		}
	}
	a.mu.Unlock()
	return bmp
}

type historyPersistSnapshot struct {
	id         int
	title      string
	capturedAt time.Time
	width      int
	height     int
	png        []byte
}

func (a *App) syncPersistedHistory() {
	a.mu.Lock()
	enabled := a.persistHistory
	nextID := a.nextHistoryID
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
			}
		}
	}
	a.mu.Unlock()

	if !enabled {
		return
	}
	dir := a.HistoryDataDir()
	if dir == "" {
		return
	}

	a.historyIOMu.Lock()
	defer a.historyIOMu.Unlock()

	if err := os.MkdirAll(dir, 0o755); err != nil {
		return
	}

	keepFiles := make(map[string]struct{}, len(snap)+1)
	keepFiles["index.json"] = struct{}{}
	idx := persistedHistoryIndex{
		Version: persistedHistoryVersion,
		NextID:  nextID,
		Items:   make([]persistedHistoryItem, 0, len(snap)),
	}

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
		if info, err := os.Stat(fullPath); err != nil || info.Size() != int64(len(s.png)) {
			if err := writeFileAtomic(fullPath, s.png); err != nil {
				continue
			}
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

func (a *App) purgePersistedHistory() {
	dir := a.HistoryDataDir()
	if dir == "" {
		return
	}
	a.historyIOMu.Lock()
	defer a.historyIOMu.Unlock()
	_ = os.RemoveAll(dir)
}

func writeFileAtomic(path string, data []byte) error {
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		// Windows os.Rename fails if target already exists on older Go/FS paths; replace cleanly.
		_ = os.Remove(path)
		if err2 := os.Rename(tmp, path); err2 != nil {
			_ = os.Remove(tmp)
			return err2
		}
	}
	return nil
}
