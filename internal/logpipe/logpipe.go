// Package logpipe manages pipe-pane attachment and ANSI stripping.
package logpipe

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/user/t-agent/internal/tmux"
)

const (
	// DefaultTailPollInterval controls how often the tailer checks for new data.
	DefaultTailPollInterval = 200 * time.Millisecond
)

// Config configures log pipe behavior.
type Config struct {
	LogDir           string
	TailPollInterval time.Duration
}

// PipeClient is the subset of tmux operations needed by logpipe.
type PipeClient interface {
	PipePane(paneID, logPath string) error
	UnpipePane(paneID string) error
}

// LogFiles are the raw and cleaned log paths for a pane.
type LogFiles struct {
	RawPath   string
	CleanPath string
}

type pipeTask struct {
	files  LogFiles
	cancel context.CancelFunc
	done   chan struct{}
}

// Manager attaches/detaches pane pipes and keeps clean logs up to date.
type Manager struct {
	tmux             PipeClient
	logDir           string
	tailPollInterval time.Duration

	mu    sync.Mutex
	tasks map[string]*pipeTask
}

// NewManager creates a logpipe manager.
func NewManager(client PipeClient, cfg Config) (*Manager, error) {
	if client == nil {
		return nil, fmt.Errorf("logpipe: pipe client is nil")
	}
	logDir := cfg.LogDir
	if strings.TrimSpace(logDir) == "" {
		logDir = defaultLogDir()
	}
	interval := cfg.TailPollInterval
	if interval <= 0 {
		interval = DefaultTailPollInterval
	}
	return &Manager{
		tmux:             client,
		logDir:           logDir,
		tailPollInterval: interval,
		tasks:            make(map[string]*pipeTask),
	}, nil
}

// Attach starts collecting and cleaning logs for a pane.
func (m *Manager) Attach(ctx context.Context, pane tmux.Pane) (LogFiles, error) {
	if strings.TrimSpace(pane.ID) == "" {
		return LogFiles{}, fmt.Errorf("logpipe attach: pane ID is empty")
	}
	if ctx == nil {
		ctx = context.Background()
	}

	m.mu.Lock()
	if task, ok := m.tasks[pane.ID]; ok {
		files := task.files
		m.mu.Unlock()
		return files, nil
	}
	files := m.buildLogFiles(pane)
	startOffset, err := m.prepareFiles(files)
	if err != nil {
		m.mu.Unlock()
		return LogFiles{}, fmt.Errorf("logpipe attach %s: %w", pane.ID, err)
	}

	taskCtx, cancel := context.WithCancel(ctx)
	task := &pipeTask{
		files:  files,
		cancel: cancel,
		done:   make(chan struct{}),
	}
	m.tasks[pane.ID] = task
	m.mu.Unlock()

	go m.runCleaner(taskCtx, files.RawPath, files.CleanPath, startOffset, task.done)

	if err := m.tmux.PipePane(pane.ID, files.RawPath); err != nil {
		m.mu.Lock()
		delete(m.tasks, pane.ID)
		m.mu.Unlock()
		cancel()
		<-task.done
		return LogFiles{}, fmt.Errorf("logpipe attach pipe-pane %s: %w", pane.ID, err)
	}

	return files, nil
}

// Detach stops collecting logs for a pane and removes the pipe-pane binding.
func (m *Manager) Detach(paneID string) error {
	if strings.TrimSpace(paneID) == "" {
		return fmt.Errorf("logpipe detach: pane ID is empty")
	}
	m.mu.Lock()
	task, ok := m.tasks[paneID]
	if ok {
		delete(m.tasks, paneID)
	}
	m.mu.Unlock()
	if !ok {
		return nil
	}

	unpipeErr := m.tmux.UnpipePane(paneID)
	task.cancel()
	<-task.done

	if unpipeErr != nil {
		return fmt.Errorf("logpipe detach %s: %w", paneID, unpipeErr)
	}
	return nil
}

// Close detaches all active pane pipes.
func (m *Manager) Close() error {
	m.mu.Lock()
	ids := make([]string, 0, len(m.tasks))
	for paneID := range m.tasks {
		ids = append(ids, paneID)
	}
	m.mu.Unlock()

	var errs []error
	for _, paneID := range ids {
		if err := m.Detach(paneID); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

func (m *Manager) prepareFiles(files LogFiles) (int64, error) {
	if err := os.MkdirAll(m.logDir, 0o700); err != nil {
		return 0, fmt.Errorf("mkdir %s: %w", m.logDir, err)
	}
	if err := os.Chmod(m.logDir, 0o700); err != nil {
		return 0, fmt.Errorf("chmod %s: %w", m.logDir, err)
	}

	rawFile, err := os.OpenFile(files.RawPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return 0, fmt.Errorf("open raw log %s: %w", files.RawPath, err)
	}
	info, err := rawFile.Stat()
	if err != nil {
		_ = rawFile.Close()
		return 0, fmt.Errorf("stat raw log %s: %w", files.RawPath, err)
	}
	if err := rawFile.Close(); err != nil {
		return 0, fmt.Errorf("close raw log %s: %w", files.RawPath, err)
	}

	cleanFile, err := os.OpenFile(files.CleanPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return 0, fmt.Errorf("open clean log %s: %w", files.CleanPath, err)
	}
	if err := cleanFile.Close(); err != nil {
		return 0, fmt.Errorf("close clean log %s: %w", files.CleanPath, err)
	}

	return info.Size(), nil
}

func (m *Manager) runCleaner(ctx context.Context, rawPath, cleanPath string, startOffset int64, done chan<- struct{}) {
	defer close(done)

	raw, err := os.Open(rawPath)
	if err != nil {
		return
	}
	defer raw.Close()

	if _, err := raw.Seek(startOffset, io.SeekStart); err != nil {
		return
	}

	clean, err := os.OpenFile(cleanPath, os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return
	}
	defer clean.Close()

	cleaner := NewCleaner()
	buf := make([]byte, 4096)
	ticker := time.NewTicker(m.tailPollInterval)
	defer ticker.Stop()

	for {
		n, err := raw.Read(buf)
		if n > 0 {
			chunk := cleaner.Process(buf[:n])
			if len(chunk) > 0 {
				if _, writeErr := clean.Write(chunk); writeErr != nil {
					return
				}
			}
		}

		if err == nil {
			continue
		}
		if !errors.Is(err, io.EOF) {
			return
		}

		select {
		case <-ctx.Done():
			tail := cleaner.Flush()
			if len(tail) > 0 {
				_, _ = clean.Write(tail)
			}
			return
		case <-ticker.C:
		}
	}
}

func (m *Manager) buildLogFiles(pane tmux.Pane) LogFiles {
	base := logBaseName(pane.SessionName, pane.ID)
	return LogFiles{
		RawPath:   filepath.Join(m.logDir, base+".raw.log"),
		CleanPath: filepath.Join(m.logDir, base+".log"),
	}
}

func defaultLogDir() string {
	home, err := os.UserHomeDir()
	if err != nil || strings.TrimSpace(home) == "" {
		return filepath.Join(".t-agent", "logs")
	}
	return filepath.Join(home, ".t-agent", "logs")
}

func logBaseName(sessionName, paneID string) string {
	return sanitizeToken(sessionName) + "_" + sanitizeToken(paneID)
}

func sanitizeToken(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return "unknown"
	}
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		switch {
		case unicode.IsLetter(r), unicode.IsDigit(r):
			b.WriteRune(r)
		case r == '-', r == '_', r == '.':
			b.WriteRune(r)
		default:
			b.WriteByte('_')
		}
	}
	if b.Len() == 0 {
		return "unknown"
	}
	return b.String()
}

type cleanerState uint8

const (
	stateText cleanerState = iota
	stateEscape
	stateCSI
	stateOSC
	stateOSCEscape
)

// Cleaner strips ANSI control sequences and resolves CR-overwrite output.
type Cleaner struct {
	state cleanerState
	sawCR bool
	line  bytes.Buffer
	out   bytes.Buffer
}

// NewCleaner creates a streaming ANSI cleaner.
func NewCleaner() *Cleaner {
	return &Cleaner{}
}

// Process consumes a chunk and returns the cleaned text produced by that chunk.
func (c *Cleaner) Process(chunk []byte) []byte {
	c.out.Reset()
	for _, b := range chunk {
		c.consume(b)
	}
	return copyBytes(c.out.Bytes())
}

// Flush emits the trailing incomplete line (if any).
func (c *Cleaner) Flush() []byte {
	c.out.Reset()
	c.sawCR = false
	if c.line.Len() > 0 {
		c.out.Write(c.line.Bytes())
		c.line.Reset()
	}
	return copyBytes(c.out.Bytes())
}

func (c *Cleaner) consume(b byte) {
	switch c.state {
	case stateText:
		c.consumeText(b)
	case stateEscape:
		switch b {
		case '[':
			c.state = stateCSI
		case ']':
			c.state = stateOSC
		default:
			c.state = stateText
		}
	case stateCSI:
		if b >= 0x40 && b <= 0x7e {
			c.state = stateText
		}
	case stateOSC:
		switch b {
		case 0x07: // BEL
			c.state = stateText
		case 0x1b:
			c.state = stateOSCEscape
		}
	case stateOSCEscape:
		if b == '\\' || b == 0x07 {
			c.state = stateText
		} else {
			c.state = stateOSC
		}
	}
}

func (c *Cleaner) consumeText(b byte) {
	if c.sawCR {
		if b == '\n' {
			c.out.Write(c.line.Bytes())
			c.out.WriteByte('\n')
			c.line.Reset()
			c.sawCR = false
			return
		}
		c.line.Reset()
		c.sawCR = false
	}

	switch b {
	case 0x1b:
		c.state = stateEscape
	case '\r':
		c.sawCR = true
	case '\n':
		c.out.Write(c.line.Bytes())
		c.out.WriteByte('\n')
		c.line.Reset()
	case '\b':
		if c.line.Len() > 0 {
			c.line.Truncate(c.line.Len() - 1)
		}
	case '\t':
		c.line.WriteByte('\t')
	default:
		if b >= 0x20 && b != 0x7f {
			c.line.WriteByte(b)
		}
	}
}

func copyBytes(src []byte) []byte {
	if len(src) == 0 {
		return nil
	}
	dst := make([]byte, len(src))
	copy(dst, src)
	return dst
}
