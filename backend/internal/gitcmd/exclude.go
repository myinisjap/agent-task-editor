package gitcmd

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

var excludeMu sync.Mutex

// EnsureExcluded idempotently appends each line to the info/exclude file git
// actually reads for dir (the common dir's file for linked worktrees). Existing
// content is never rewritten.
func EnsureExcluded(ctx context.Context, dir string, lines ...string) error {
	out, err := Output(ctx, dir, "rev-parse", "--path-format=absolute", "--git-path", "info/exclude")
	if err != nil {
		return err
	}
	path := strings.TrimSpace(string(out))
	if path == "" {
		return errors.New("empty info/exclude path")
	}
	excludeMu.Lock()
	defer excludeMu.Unlock()
	data, err := os.ReadFile(path)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	have := map[string]bool{}
	for _, l := range strings.Split(string(data), "\n") {
		have[strings.TrimSpace(l)] = true
	}
	var add strings.Builder
	for _, l := range lines {
		if !have[l] {
			add.WriteString(l + "\n")
			have[l] = true
		}
	}
	if add.Len() == 0 {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY|os.O_CREATE, 0o644)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	prefix := ""
	if len(data) > 0 && data[len(data)-1] != '\n' {
		prefix = "\n"
	}
	_, err = f.WriteString(prefix + add.String())
	return err
}
