package registry

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestDefaultPathUsesUserHome(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)

	path, err := DefaultPath()
	if err != nil {
		t.Fatalf("DefaultPath() error: %v", err)
	}
	want := filepath.Join(home, ".t-agent", "registry.json")
	if path != want {
		t.Fatalf("DefaultPath()=%q, want %q", path, want)
	}
}

func TestUpsertAndRemovePanePersistsSchema(t *testing.T) {
	tmp := t.TempDir()
	path := filepath.Join(tmp, "registry.json")
	base := time.Date(2026, 2, 10, 11, 0, 0, 0, time.UTC)
	tick := 0

	r, err := New(Config{
		Path:    path,
		Session: "1-main",
		Now: func() time.Time {
			v := base.Add(time.Duration(tick) * time.Second)
			tick++
			return v
		},
	})
	if err != nil {
		t.Fatalf("New() error: %v", err)
	}

	if got := r.Snapshot(); got.Version != CurrentVersion {
		t.Fatalf("initial snapshot version=%d, want %d", got.Version, CurrentVersion)
	}

	startedAt := base.Add(-10 * time.Minute)
	if err := r.UpsertPane("%3", PaneRecord{
		AgentType: "codex",
		State:     "WORKING",
		Summary:   "Refactoring auth module...",
		StartedAt: startedAt,
		LogPath:   "/tmp/1-main_%3.log",
	}); err != nil {
		t.Fatalf("UpsertPane() error: %v", err)
	}

	doc, err := readDoc(path)
	if err != nil {
		t.Fatalf("readDoc() error: %v", err)
	}
	if doc.Version != CurrentVersion {
		t.Fatalf("doc.Version=%d, want %d", doc.Version, CurrentVersion)
	}
	if doc.Session != "1-main" {
		t.Fatalf("doc.Session=%q, want %q", doc.Session, "1-main")
	}
	if !doc.UpdatedAt.Equal(base) {
		t.Fatalf("doc.UpdatedAt=%s, want %s", doc.UpdatedAt, base)
	}

	p, ok := doc.Panes["%3"]
	if !ok {
		t.Fatal("missing pane %3 in persisted doc")
	}
	if p.AgentType != "codex" || p.State != "WORKING" {
		t.Fatalf("unexpected pane values: %+v", p)
	}
	if !p.StartedAt.Equal(startedAt) {
		t.Fatalf("pane.StartedAt=%s, want %s", p.StartedAt, startedAt)
	}

	if err := r.RemovePane("%3"); err != nil {
		t.Fatalf("RemovePane() error: %v", err)
	}
	doc2, err := readDoc(path)
	if err != nil {
		t.Fatalf("readDoc() after remove error: %v", err)
	}
	if len(doc2.Panes) != 0 {
		t.Fatalf("pane count=%d, want 0", len(doc2.Panes))
	}
	if !doc2.UpdatedAt.Equal(base.Add(1 * time.Second)) {
		t.Fatalf("updated_at=%s, want %s", doc2.UpdatedAt, base.Add(1*time.Second))
	}
}

func TestUpsertPaneWritesAtomicallyWithoutTempLeak(t *testing.T) {
	tmp := t.TempDir()
	path := filepath.Join(tmp, "nested", "registry.json")

	r, err := New(Config{
		Path:    path,
		Session: "1-main",
		Now: func() time.Time {
			return time.Date(2026, 2, 10, 11, 0, 0, 0, time.UTC)
		},
	})
	if err != nil {
		t.Fatalf("New() error: %v", err)
	}

	if err := r.UpsertPane("%5", PaneRecord{
		AgentType: "gemini",
		State:     "WAITING_INPUT",
		Summary:   "Ready",
		StartedAt: time.Date(2026, 2, 10, 10, 59, 0, 0, time.UTC),
		LogPath:   "/tmp/1-main_%5.log",
	}); err != nil {
		t.Fatalf("UpsertPane() error: %v", err)
	}

	if _, err := os.Stat(path); err != nil {
		t.Fatalf("registry file stat failed: %v", err)
	}

	dir := filepath.Dir(path)
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("ReadDir(%q) error: %v", dir, err)
	}
	for _, entry := range entries {
		if strings.Contains(entry.Name(), ".tmp") {
			t.Fatalf("unexpected temp file leak: %q", entry.Name())
		}
	}
}

func TestUpsertPane_UsesPrivatePermissions(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("permission bits are not reliable on windows")
	}

	tmp := t.TempDir()
	path := filepath.Join(tmp, "secure", "registry.json")

	r, err := New(Config{
		Path:    path,
		Session: "1-main",
		Now:     time.Now,
	})
	if err != nil {
		t.Fatalf("New() error: %v", err)
	}

	if err := r.UpsertPane("%1", PaneRecord{AgentType: "codex", State: "IDLE"}); err != nil {
		t.Fatalf("UpsertPane() error: %v", err)
	}

	fileInfo, err := os.Stat(path)
	if err != nil {
		t.Fatalf("Stat(file) error: %v", err)
	}
	if got := fileInfo.Mode().Perm(); got != 0o600 {
		t.Fatalf("registry file perm=%#o, want %#o", got, 0o600)
	}

	dirInfo, err := os.Stat(filepath.Dir(path))
	if err != nil {
		t.Fatalf("Stat(dir) error: %v", err)
	}
	if got := dirInfo.Mode().Perm(); got != 0o700 {
		t.Fatalf("registry dir perm=%#o, want %#o", got, 0o700)
	}
}

func readDoc(path string) (Document, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return Document{}, err
	}
	var doc Document
	if err := json.Unmarshal(raw, &doc); err != nil {
		return Document{}, err
	}
	return doc, nil
}
