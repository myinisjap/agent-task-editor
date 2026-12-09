package design

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
)

// Artifact is one validated file of a design output.
type Artifact struct {
	Path    string // slash-separated, relative
	Kind    string
	Content []byte
	Size    int64
	SHA256  string // hex
}

// ValidatePath checks a slash-separated relative artifact path.
func ValidatePath(rel string) error {
	if rel == "" {
		return errors.New("empty path")
	}
	if strings.Contains(rel, `\`) {
		return fmt.Errorf("invalid path %q: backslash not allowed", rel)
	}
	if strings.HasPrefix(rel, "/") || filepath.IsAbs(rel) {
		return fmt.Errorf("invalid path %q: absolute path not allowed", rel)
	}
	for _, seg := range strings.Split(rel, "/") {
		switch {
		case seg == "..":
			return fmt.Errorf("invalid path %q: '..' not allowed", rel)
		case seg == "" || seg == ".":
			return fmt.Errorf("invalid path %q: empty segment", rel)
		case strings.HasPrefix(seg, "."):
			return fmt.Errorf("invalid path %q: hidden files not allowed", rel)
		}
	}
	if !filepath.IsLocal(rel) {
		return fmt.Errorf("invalid path %q: not local", rel)
	}
	return nil
}

func kindFor(rel string) (string, error) {
	if rel == TasksFile {
		return "text", nil
	}
	ext := strings.ToLower(filepath.Ext(rel))
	if !slices.Contains(AllowedExts, ext) {
		return "", fmt.Errorf("%s: disallowed extension %q", rel, ext)
	}
	switch ext {
	case ".md":
		return "markdown", nil
	case ".html":
		return "html", nil
	case ".txt":
		return "text", nil
	}
	return "image", nil
}

// Collect walks outDir, validating every entry, and returns the artifacts
// sorted by path. It never follows symlinks.
func Collect(outDir string, lim Limits) ([]Artifact, error) {
	var arts []Artifact
	var total int64
	err := filepath.WalkDir(outDir, func(path string, d fs.DirEntry, werr error) error {
		if werr != nil {
			return werr
		}
		if path == outDir {
			return nil
		}
		r, err := filepath.Rel(outDir, path)
		if err != nil {
			return err
		}
		rel := filepath.ToSlash(r)
		if d.Type()&fs.ModeSymlink != 0 {
			return fmt.Errorf("symlink not allowed: %s", rel)
		}
		if err := ValidatePath(rel); err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		if !d.Type().IsRegular() {
			return fmt.Errorf("%s: not a regular file", rel)
		}
		kind, err := kindFor(rel)
		if err != nil {
			return err
		}
		if len(arts)+1 > lim.MaxFiles {
			return fmt.Errorf("too many files (max %d)", lim.MaxFiles)
		}
		li, err := os.Lstat(path)
		if err != nil {
			return err
		}
		if li.Size() > lim.MaxFileBytes {
			return fmt.Errorf("%s: file too large (max %d bytes)", rel, lim.MaxFileBytes)
		}
		f, err := os.Open(path)
		if err != nil {
			return err
		}
		defer func() { _ = f.Close() }()
		fi, err := f.Stat()
		if err != nil {
			return err
		}
		if !os.SameFile(li, fi) || !fi.Mode().IsRegular() {
			return fmt.Errorf("%s: changed during ingest", rel)
		}
		data, err := io.ReadAll(io.LimitReader(f, lim.MaxFileBytes+1))
		if err != nil {
			return err
		}
		if int64(len(data)) > lim.MaxFileBytes {
			return fmt.Errorf("%s: file too large (max %d bytes)", rel, lim.MaxFileBytes)
		}
		total += int64(len(data))
		if total > lim.MaxTotalBytes {
			return fmt.Errorf("design output too large (max %d bytes total)", lim.MaxTotalBytes)
		}
		sum := sha256.Sum256(data)
		arts = append(arts, Artifact{Path: rel, Kind: kind, Content: data, Size: int64(len(data)), SHA256: hex.EncodeToString(sum[:])})
		return nil
	})
	if err != nil {
		return nil, err
	}
	sort.Slice(arts, func(i, j int) bool { return arts[i].Path < arts[j].Path })
	if !slices.ContainsFunc(arts, func(a Artifact) bool { return a.Path == MainDoc }) {
		return nil, fmt.Errorf("design output must contain %s", MainDoc)
	}
	return arts, nil
}
