// Package gymphotos holds the caption manifest for the MMM-UtahGymnastics
// photo slot, and the upload processing for its cut-out PNGs. The photo
// files themselves are stored by a second photos.Store instance.
//
// The agent is the only writer of manifest.json; the module watches the
// folder and reloads without a MagicMirror restart.
package gymphotos

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"time"
)

// ErrInvalid marks a manifest change that fails validation.
var ErrInvalid = errors.New("invalid gymnastics photo entry")

// ErrNotFound marks an entry that is not in the manifest.
var ErrNotFound = errors.New("gymnastics photo not found")

// Entry is one photo's caption and display settings.
type Entry struct {
	File           string    `json:"file"`
	Name           string    `json:"name"`
	Role           string    `json:"role"`
	Kind           string    `json:"kind"` // "athlete" or "coach"
	GID            *int      `json:"gid"`
	Enabled        bool      `json:"enabled"`
	CaptionBakedIn bool      `json:"captionBakedIn"`
	Order          int       `json:"order"`
	UploadedAt     time.Time `json:"uploadedAt"`
}

// Manifest is the whole manifest.json document.
type Manifest struct {
	SchemaVersion int     `json:"schemaVersion"`
	Items         []Entry `json:"items"`
}

// Store reads and writes manifest.json. Every change goes through Update,
// which holds the mutex across read-modify-write.
type Store struct {
	path string
	mu   sync.Mutex
}

func NewStore(path string) *Store { return &Store{path: path} }

func (s *Store) Path() string { return s.path }

// Load returns the manifest; a missing file is an empty manifest.
func (s *Store) Load() (Manifest, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.load()
}

func (s *Store) load() (Manifest, error) {
	data, err := os.ReadFile(s.path)
	if errors.Is(err, os.ErrNotExist) {
		return Manifest{SchemaVersion: 1, Items: []Entry{}}, nil
	}
	if err != nil {
		return Manifest{}, err
	}
	var m Manifest
	if err := json.Unmarshal(data, &m); err != nil {
		return Manifest{}, fmt.Errorf("parsing %s: %w", s.path, err)
	}
	if m.Items == nil {
		m.Items = []Entry{}
	}
	m.SchemaVersion = 1
	return m, nil
}

// Update loads the manifest, applies fn, validates, and writes atomically.
// Nothing is written if fn or validation fails.
func (s *Store) Update(fn func(*Manifest) error) (Manifest, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	m, err := s.load()
	if err != nil {
		return Manifest{}, err
	}
	if err := fn(&m); err != nil {
		return Manifest{}, err
	}
	if err := Validate(m); err != nil {
		return Manifest{}, err
	}
	sort.SliceStable(m.Items, func(i, j int) bool { return m.Items[i].Order < m.Items[j].Order })
	data, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return Manifest{}, err
	}
	if err := writeAtomic(s.path, data); err != nil {
		return Manifest{}, err
	}
	return m, nil
}

// Validate checks kinds, required fields, and unique files and orders.
func Validate(m Manifest) error {
	orders := map[int]bool{}
	files := map[string]bool{}
	for _, e := range m.Items {
		if e.Kind != "athlete" && e.Kind != "coach" {
			return fmt.Errorf("%w: kind must be athlete or coach", ErrInvalid)
		}
		if e.File == "" {
			return fmt.Errorf("%w: missing file", ErrInvalid)
		}
		if orders[e.Order] {
			return fmt.Errorf("%w: duplicate order %d", ErrInvalid, e.Order)
		}
		if files[e.File] {
			return fmt.Errorf("%w: duplicate file %s", ErrInvalid, e.File)
		}
		orders[e.Order] = true
		files[e.File] = true
	}
	return nil
}

// Find returns the index of file in m, or -1.
func (m *Manifest) Find(file string) int {
	for i, e := range m.Items {
		if e.File == file {
			return i
		}
	}
	return -1
}

// NextOrder is one past the highest order in use.
func (m *Manifest) NextOrder() int {
	next := 1
	for _, e := range m.Items {
		if e.Order >= next {
			next = e.Order + 1
		}
	}
	return next
}

// writeAtomic: temp file in the same folder, then rename.
func writeAtomic(path string, data []byte) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, "."+filepath.Base(path)+".tmp.*")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		os.Remove(tmpPath)
		return err
	}
	if err := tmp.Close(); err != nil {
		os.Remove(tmpPath)
		return err
	}
	if err := os.Chmod(tmpPath, 0o644); err != nil {
		os.Remove(tmpPath)
		return err
	}
	if err := os.Rename(tmpPath, path); err != nil {
		os.Remove(tmpPath)
		return err
	}
	return nil
}
