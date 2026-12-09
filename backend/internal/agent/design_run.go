package agent

import (
	"os"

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
