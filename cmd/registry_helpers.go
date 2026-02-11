package cmd

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"

	"github.com/user/t-agent/internal/fsm"
	"github.com/user/t-agent/internal/registry"
)

func resolveRegistryPath(path string) (string, error) {
	path = strings.TrimSpace(path)
	if path != "" {
		return path, nil
	}
	return registry.DefaultPath()
}

func loadRegistryDocument(path string) (registry.Document, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return registry.Document{}, err
	}
	var doc registry.Document
	if err := json.Unmarshal(raw, &doc); err != nil {
		return registry.Document{}, fmt.Errorf("parse registry %s: %w", path, err)
	}
	return doc, nil
}

func parseFSMState(raw string) fsm.State {
	switch strings.ToUpper(strings.TrimSpace(raw)) {
	case string(fsm.StateIdle):
		return fsm.StateIdle
	case string(fsm.StateWorking):
		return fsm.StateWorking
	case string(fsm.StateWaitingInput):
		return fsm.StateWaitingInput
	case string(fsm.StateDone):
		return fsm.StateDone
	case string(fsm.StateError):
		return fsm.StateError
	default:
		return fsm.StateUnknown
	}
}

type registryStateSource struct {
	path string
}

func (r registryStateSource) PaneState(paneID string) (fsm.State, bool) {
	doc, err := loadRegistryDocument(r.path)
	if err != nil {
		return fsm.StateUnknown, false
	}
	record, ok := doc.Panes[paneID]
	if !ok {
		return fsm.StateUnknown, false
	}
	return parseFSMState(record.State), true
}

func (r registryStateSource) PaneLogPath(paneID string) (string, bool) {
	doc, err := loadRegistryDocument(r.path)
	if err != nil {
		return "", false
	}
	record, ok := doc.Panes[paneID]
	if !ok {
		return "", false
	}
	logPath := strings.TrimSpace(record.LogPath)
	if logPath == "" {
		return "", false
	}
	return logPath, true
}
