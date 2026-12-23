package config

import (
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
)

// ResolveDataDir picks (and creates) the directory for name ("uploads" or
// "skills"). An explicit value wins as-is. Otherwise the default is <name>
// next to the database file. Before this default existed the folder was
// relative to the working directory (the "legacy" folder); if that holds files
// and the new default is missing or empty they are copied across. The legacy
// folder is never deleted. If the copy fails the legacy folder is returned so
// the user's files stay usable.
func ResolveDataDir(explicit, dbPath, name string, log *slog.Logger) (string, error) {
	if log == nil {
		log = slog.Default()
	}
	if explicit != "" {
		return explicit, os.MkdirAll(explicit, 0o755)
	}
	def := filepath.Join(filepath.Dir(dbPath), name)
	legacy := name
	if sameDir(def, legacy) {
		return def, os.MkdirAll(def, 0o755)
	}
	if !hasRegularFile(legacy) {
		return def, os.MkdirAll(def, 0o755)
	}
	if hasRegularFile(def) {
		log.Warn("old data folder still has files that were not merged into the new one",
			"old", legacy, "new", def, "name", name)
		return def, os.MkdirAll(def, 0o755)
	}
	if err := copyTree(legacy, def); err != nil {
		log.Error("could not copy old data folder to the new default; continuing to use the old folder. "+
			"Move the files to the new folder or set UPLOAD_DIR/SKILLS_DIR explicitly",
			"old", legacy, "new", def, "err", err)
		if mkErr := os.MkdirAll(legacy, 0o755); mkErr != nil {
			return legacy, mkErr
		}
		return legacy, nil
	}
	log.Warn("copied files from the old data folder to the new default location (next to the database); "+
		"the old folder was kept and can be removed by hand",
		"old", legacy, "new", def, "name", name)
	return def, nil
}

func sameDir(a, b string) bool {
	aa, e1 := filepath.Abs(a)
	ba, e2 := filepath.Abs(b)
	if e1 == nil && e2 == nil && aa == ba {
		return true
	}
	sa, e1 := os.Stat(a)
	sb, e2 := os.Stat(b)
	return e1 == nil && e2 == nil && os.SameFile(sa, sb)
}

// hasRegularFile reports whether dir holds at least one regular file.
func hasRegularFile(dir string) bool {
	found := false
	_ = filepath.WalkDir(dir, func(_ string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.Type().IsRegular() {
			found = true
			return fs.SkipAll
		}
		return nil
	})
	return found
}

// copyTree copies regular files and directories from src to dst without
// overwriting anything, preserving mtimes. Symlinks are skipped.
func copyTree(src, dst string) error {
	if err := os.MkdirAll(dst, 0o755); err != nil {
		return err
	}
	return filepath.WalkDir(src, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(src, p)
		if err != nil {
			return err
		}
		target := filepath.Join(dst, rel)
		if d.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		if !d.Type().IsRegular() {
			return nil
		}
		if _, err := os.Lstat(target); err == nil {
			return nil
		}
		return copyFile(p, target)
	})
}

func copyFile(src, dst string) (err error) {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer func() { _ = in.Close() }()
	info, err := in.Stat()
	if err != nil {
		return err
	}
	tmp := dst + ".tmp"
	out, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o644)
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			_ = os.Remove(tmp)
		}
	}()
	if _, err = io.Copy(out, in); err != nil {
		_ = out.Close()
		return err
	}
	if err = out.Close(); err != nil {
		return err
	}
	if err = os.Chtimes(tmp, info.ModTime(), info.ModTime()); err != nil {
		return fmt.Errorf("chtimes: %w", err)
	}
	return os.Rename(tmp, dst)
}
