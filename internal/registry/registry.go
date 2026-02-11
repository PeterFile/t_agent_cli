// Package registry manages the shared JSON state file at ~/.t-agent/registry.json.
package registry

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

const (
	// CurrentVersion is the on-disk schema version.
	CurrentVersion  = 1
	defaultDirPerm  = 0o700
	defaultFilePerm = 0o600
)

// PaneRecord is the per-pane status entry stored in registry.json.
type PaneRecord struct {
	AgentType string    `json:"agent_type"`
	State     string    `json:"state"`
	Summary   string    `json:"summary"`
	StartedAt time.Time `json:"started_at"`
	LogPath   string    `json:"log_path"`
}

// Document is the full registry schema persisted to disk.
type Document struct {
	Version   int                   `json:"version"`
	Session   string                `json:"session"`
	UpdatedAt time.Time             `json:"updated_at"`
	Panes     map[string]PaneRecord `json:"panes"`
}

// Config configures registry construction.
type Config struct {
	// Path overrides the registry file path. Empty means ~/.t-agent/registry.json.
	Path string
	// Session is the tmux session name to persist in the top-level schema.
	Session string
	// Now overrides clock source for tests.
	Now func() time.Time
}

// Registry manages an in-memory snapshot and atomically persists changes.
type Registry struct {
	path string
	now  func() time.Time

	mu  sync.Mutex
	doc Document
}

// DefaultPath returns ~/.t-agent/registry.json.
func DefaultPath() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("registry default path: %w", err)
	}
	return filepath.Join(home, ".t-agent", "registry.json"), nil
}

// New creates a registry instance.
func New(cfg Config) (*Registry, error) {
	path := strings.TrimSpace(cfg.Path)
	if path == "" {
		var err error
		path, err = DefaultPath()
		if err != nil {
			return nil, err
		}
	}

	now := cfg.Now
	if now == nil {
		now = time.Now
	}

	return &Registry{
		path: path,
		now:  now,
		doc: Document{
			Version: CurrentVersion,
			Session: strings.TrimSpace(cfg.Session),
			Panes:   make(map[string]PaneRecord),
		},
	}, nil
}

// Path returns the on-disk registry file path.
func (r *Registry) Path() string {
	return r.path
}

// Snapshot returns a copy of the current in-memory document.
func (r *Registry) Snapshot() Document {
	r.mu.Lock()
	defer r.mu.Unlock()

	return cloneDocument(r.doc)
}

// UpsertPane inserts or updates one pane entry, then atomically writes the file.
func (r *Registry) UpsertPane(paneID string, pane PaneRecord) error {
	paneID = strings.TrimSpace(paneID)
	if paneID == "" {
		return fmt.Errorf("registry upsert: pane ID is empty")
	}

	r.mu.Lock()
	defer r.mu.Unlock()

	prev := cloneDocument(r.doc)
	r.doc.Panes[paneID] = pane
	r.doc.UpdatedAt = r.now().UTC()
	if err := writeAtomically(r.path, r.doc); err != nil {
		r.doc = prev
		return fmt.Errorf("registry upsert %s: %w", paneID, err)
	}
	return nil
}

// RemovePane removes one pane entry (idempotent), then atomically writes the file.
func (r *Registry) RemovePane(paneID string) error {
	paneID = strings.TrimSpace(paneID)
	if paneID == "" {
		return fmt.Errorf("registry remove: pane ID is empty")
	}

	r.mu.Lock()
	defer r.mu.Unlock()

	if _, ok := r.doc.Panes[paneID]; !ok {
		return nil
	}
	prev := cloneDocument(r.doc)
	delete(r.doc.Panes, paneID)
	r.doc.UpdatedAt = r.now().UTC()
	if err := writeAtomically(r.path, r.doc); err != nil {
		r.doc = prev
		return fmt.Errorf("registry remove %s: %w", paneID, err)
	}
	return nil
}

func cloneDocument(src Document) Document {
	out := src
	out.Panes = make(map[string]PaneRecord, len(src.Panes))
	for paneID, pane := range src.Panes {
		out.Panes[paneID] = pane
	}
	return out
}

func writeAtomically(path string, doc Document) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, defaultDirPerm); err != nil {
		return fmt.Errorf("mkdir %s: %w", dir, err)
	}
	if err := os.Chmod(dir, defaultDirPerm); err != nil {
		return fmt.Errorf("chmod %s: %w", dir, err)
	}

	raw, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal registry: %w", err)
	}
	raw = append(raw, '\n')

	tmp, err := os.CreateTemp(dir, filepath.Base(path)+".tmp-*")
	if err != nil {
		return fmt.Errorf("create temp file: %w", err)
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		_ = tmp.Close()
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()

	if _, err := tmp.Write(raw); err != nil {
		return fmt.Errorf("write temp file: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		return fmt.Errorf("sync temp file: %w", err)
	}
	if err := tmp.Chmod(defaultFilePerm); err != nil {
		return fmt.Errorf("chmod temp file: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("close temp file: %w", err)
	}
	if err := os.Rename(tmpPath, path); err != nil {
		return fmt.Errorf("rename temp file: %w", err)
	}
	cleanup = false
	return nil
}
