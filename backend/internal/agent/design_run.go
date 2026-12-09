package agent

import (
	"os"
)

// Design output limits (spec §4.3). Shared by the prompt contract and the
// ingest step so both state the same numbers.
const (
	DesignMaxFiles         = 50
	DesignMaxFileBytes     = 2 << 20
	DesignMaxTotalBytes    = 10 << 20
	DesignMaxTasks         = 30
	DesignMaxTaskDescBytes = 8 << 10
	// DesignMainDoc is the primary design document.
	DesignMainDoc = "spec.md"
	// DesignTasksFile is the reserved proposed-tasks file (spec §5.4).
	DesignTasksFile = "tasks.yaml"
)

// DesignAllowedExts are the artifact extensions a design run may write.
// tasks.yaml is the one allowed .yaml file (DesignTasksFile).
var DesignAllowedExts = []string{".md", ".html", ".png", ".jpg", ".svg", ".txt"}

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
