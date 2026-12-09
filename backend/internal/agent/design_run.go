package agent

import (
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/myinisjap/agent-task-editor/backend/internal/design"
)

// Design output limits (spec §4.3) live in the design package so the prompt
// contract and the ingest step state the same numbers.
const (
	DesignMaxFiles         = design.MaxFiles
	DesignMaxFileBytes     = design.MaxFileBytes
	DesignMaxTotalBytes    = design.MaxTotalBytes
	DesignMaxTasks         = design.MaxTasks
	DesignMaxTaskDescBytes = design.MaxTaskDescBytes
	DesignMainDoc          = design.MainDoc
	DesignTasksFile        = design.TasksFile
)

// DesignAllowedExts are the artifact extensions a design run may write.
var DesignAllowedExts = design.AllowedExts

// DesignCheckout is one read-only repo checkout handed to a design run.
type DesignCheckout struct {
	RepoName string
	Dir      string
}

// DesignFile is one entry of the previous revision's file index.
type DesignFile struct {
	Path string
	Kind string
	Size int64
}

// DesignIndex is the previous design revision's file index.
type DesignIndex struct {
	Number int64
	Files  []DesignFile
}

// DesignRun is the scratch environment of one design run: read-only
// checkouts of the default branch(es) plus a writable DESIGN_OUT dir, all
// under one temp root.
type DesignRun struct {
	Root      string // parent temp dir
	OutDir    string // Root/out -> DESIGN_OUT
	Checkouts []*ScratchCheckout
	MainDir   string // checkout of the task's repo (cwd)
	MainName  string // repo name of the main checkout (for the prompt)
	BaseSHA   string // default-branch sha of the main repo (ingest records it)
	// Related lists the related-repo checkouts for the prompt (main excluded).
	Related []DesignCheckout
	// KitFiles are the design-kit files matched by each repo's design_kit_paths.
	KitFiles []DesignKitFile
	// RefDirs maps a DesignReference.N to its DESIGN_REF/<n> dir.
	RefDirs map[int]string
	// PrefilledFromRejected is set when OutDir was seeded from a retained
	// rejected attempt rather than a stored revision.
	PrefilledFromRejected bool
}

// DesignKitMaxFiles caps the kit files listed per repo.
const DesignKitMaxFiles = 50

// DesignKitFile is one design-kit file (absolute path) of a repo checkout.
type DesignKitFile struct {
	RepoName string
	Path     string
}

// MatchDesignKit returns the regular files under dir whose repo-relative slash
// path matches any newline-separated glob, sorted, capped at DesignKitMaxFiles.
// .git and node_modules are skipped; symlinks are ignored.
func MatchDesignKit(dir, globs string) []string {
	var pats []string
	for _, l := range strings.Split(globs, "\n") {
		if l = strings.TrimSpace(l); l != "" {
			pats = append(pats, l)
		}
	}
	if len(pats) == 0 {
		return nil
	}
	var out []string
	_ = filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			if d.Name() == ".git" || d.Name() == "node_modules" {
				return filepath.SkipDir
			}
			return nil
		}
		if !d.Type().IsRegular() {
			return nil
		}
		rel, rerr := filepath.Rel(dir, p)
		if rerr != nil {
			return nil
		}
		rel = filepath.ToSlash(rel)
		for _, pat := range pats {
			if MatchFileGlob(pat, rel) {
				out = append(out, p)
				break
			}
		}
		return nil
	})
	sort.Strings(out)
	if len(out) > DesignKitMaxFiles {
		out = out[:DesignKitMaxFiles]
	}
	return out
}

func designKitFiles(repoName, dir, globs string) []DesignKitFile {
	var r []DesignKitFile
	for _, p := range MatchDesignKit(dir, globs) {
		r = append(r, DesignKitFile{RepoName: repoName, Path: p})
	}
	return r
}

// Close removes every checkout and the temp root. Nil-safe and idempotent.
func (r *DesignRun) Close() {
	if r == nil {
		return
	}
	for _, c := range r.Checkouts {
		c.Close()
	}
	r.Checkouts = nil
	if r.Root != "" {
		_ = os.RemoveAll(r.Root)
		r.Root = ""
	}
}

// isDesignJob reports whether the job is a design run (no branch, commit,
// verify or PR).
func isDesignJob(job Job) bool { return job.Input.DesignOutDir != "" }

// DesignRefSpecMaxBytes caps the referenced spec.md embedded in the prompt.
const DesignRefSpecMaxBytes = 24 << 10

// DesignBuildTask is a build task created from a referenced design.
type DesignBuildTask struct {
	Title string
	Label string
	PRURL string
	Done  bool // on a terminal label of its workflow
}

// DesignReference is one approved design a follow-up design builds on. Its
// files are copied read-only under DESIGN_REF/<N>/ (Dir, set by designSetup).
type DesignReference struct {
	N              int
	TaskID         string
	Title          string
	RevisionID     string
	RevisionNumber int64
	Spec           string // spec.md capped at DesignRefSpecMaxBytes
	SpecTruncated  bool
	Files          []DesignFile
	BuildTasks     []DesignBuildTask
	Dir            string
}
