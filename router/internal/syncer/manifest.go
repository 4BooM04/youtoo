package syncer

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sync"
	"time"

	"youtoo/internal/model"
)

const StateFileName = ".youtoo-state.json"

var knownAudioExts = []string{".m4a", ".opus", ".webm", ".ogg", ".mp3", ".aac", ".flac"}

type ManifestEntry struct {
	RelFile  string    `json:"relFile"`
	Artist   string    `json:"artist"`
	Album    string    `json:"album"`
	Track    string    `json:"track"`
	SyncedAt time.Time `json:"syncedAt"`
}

type Manifest struct {
	mu     sync.Mutex
	path   string
	Tracks map[string]ManifestEntry `json:"tracks"`
}

type ExistingTrack struct {
	Item    model.SyncItem `json:"item"`
	RelFile string         `json:"relFile"`
}

type DiffResult struct {
	Total         int              `json:"total"`
	Invalid       int              `json:"invalid"`
	Existing      int              `json:"existing"`
	ExistingItems []ExistingTrack  `json:"-"`
	ToDownload    []model.SyncItem `json:"toDownload"`
}

func LoadManifest(destDir string) (*Manifest, error) {
	path := filepath.Join(destDir, StateFileName)
	m := &Manifest{
		path:   path,
		Tracks: make(map[string]ManifestEntry),
	}
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return m, nil
		}
		return nil, err
	}
	if len(data) == 0 {
		return m, nil
	}
	if err := json.Unmarshal(data, m); err != nil {
		// Preserve resilience if state file was partially corrupted; start fresh map.
		m.Tracks = make(map[string]ManifestEntry)
	}
	if m.Tracks == nil {
		m.Tracks = make(map[string]ManifestEntry)
	}
	return m, nil
}

func (m *Manifest) Save() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.saveLocked()
}

func (m *Manifest) saveLocked() error {
	if err := os.MkdirAll(filepath.Dir(m.path), 0o755); err != nil {
		return err
	}
	data, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	tmp := m.path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, m.path)
}

func (m *Manifest) Record(item model.SyncItem, relFile string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.Tracks[item.Link] = ManifestEntry{
		RelFile:  relFile,
		Artist:   item.Artist,
		Album:    item.Album,
		Track:    item.Track,
		SyncedAt: time.Now().UTC(),
	}
	return m.saveLocked()
}

// Exists checks both manifest and filesystem for an already-synced track.
func (m *Manifest) Exists(destDir string, item model.SyncItem) (bool, string) {
	m.mu.Lock()
	entry, ok := m.Tracks[item.Link]
	m.mu.Unlock()

	if ok && entry.RelFile != "" {
		full := filepath.Join(destDir, entry.RelFile)
		if info, err := os.Stat(full); err == nil && info.Size() > 0 {
			return true, entry.RelFile
		}
	}

	relBase := item.RelBase()
	for _, ext := range knownAudioExts {
		rel := relBase + ext
		full := filepath.Join(destDir, rel)
		if info, err := os.Stat(full); err == nil && info.Size() > 0 {
			_ = m.Record(item, rel)
			return true, rel
		}
	}
	return false, ""
}

// ComputeDiff classifies tracks into already-existing vs pending downloads.
func ComputeDiff(destDir string, lib model.Library) (DiffResult, *Manifest, error) {
	items, invalid := lib.Flatten()
	m, err := LoadManifest(destDir)
	if err != nil {
		return DiffResult{}, nil, err
	}

	res := DiffResult{
		Total:      len(items),
		Invalid:    invalid,
		ToDownload: make([]model.SyncItem, 0),
	}

	for _, item := range items {
		if ok, rel := m.Exists(destDir, item); ok {
			res.Existing++
			res.ExistingItems = append(res.ExistingItems, ExistingTrack{Item: item, RelFile: rel})
		} else {
			res.ToDownload = append(res.ToDownload, item)
		}
	}
	return res, m, nil
}
