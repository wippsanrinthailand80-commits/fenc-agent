package main

// Work snapshots for real /undo and /redo. Before and after each agent turn,
// capture the workspace text files (excluding VCS/build/noise dirs). Restoring
// a snapshot rewrites captured files and removes files created afterwards.
// Bounded by size so a huge checkout cannot blow up session files.

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

const (
	workMaxFile  = 256 * 1024
	workMaxTotal = 4 * 1024 * 1024
)

type WorkState struct {
	Files   map[string]string `json:"files"`
	Skipped bool              `json:"skipped"`
}

var workSkipDirs = map[string]bool{
	".git": true, ".fenc": true, "target": true, "node_modules": true,
	"build": true, ".venv": true, "vendor": true,
}

func captureWork(root string) (*WorkState, error) {
	state := &WorkState{Files: map[string]string{}}
	total := 0
	err := filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		rel, relErr := filepath.Rel(root, path)
		if relErr != nil {
			return nil
		}
		parts := strings.Split(rel, string(os.PathSeparator))
		for _, p := range parts {
			if workSkipDirs[p] {
				return nil
			}
		}
		info, err := d.Info()
		if err != nil || info.Size() > workMaxFile || total+int(info.Size()) > workMaxTotal {
			state.Skipped = true
			return nil
		}
		data, err := os.ReadFile(path)
		if err != nil || strings.IndexByte(string(data), 0) >= 0 { // skip binary
			return nil
		}
		state.Files[filepath.ToSlash(rel)] = string(data)
		total += len(data)
		return nil
	})
	if err != nil {
		return nil, err
	}
	return state, nil
}

func restoreWork(root string, state *WorkState) (int, error) {
	if state == nil {
		return 0, fmt.Errorf("no snapshot available")
	}
	count := 0
	// remove files created after the snapshot (never touch skipped dirs)
	wanted := state.Files
	err := filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		rel, relErr := filepath.Rel(root, path)
		if relErr != nil {
			return nil
		}
		for _, p := range strings.Split(rel, string(os.PathSeparator)) {
			if workSkipDirs[p] {
				return nil
			}
		}
		key := filepath.ToSlash(rel)
		if _, ok := wanted[key]; !ok {
			if err := os.Remove(path); err == nil {
				count++
			}
		}
		return nil
	})
	if err != nil {
		return count, err
	}
	for rel, content := range wanted {
		path := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			return count, err
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			return count, err
		}
		count++
	}
	return count, nil
}

func captureWorkOrNil(root string) *WorkState {
	s, err := captureWork(root)
	if err != nil {
		return nil
	}
	return s
}
