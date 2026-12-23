package agent

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/myinisjap/agent-task-editor/backend/internal/agentuser"
	"github.com/myinisjap/agent-task-editor/backend/internal/design"
	"github.com/myinisjap/agent-task-editor/backend/internal/gitcmd"
	"github.com/myinisjap/agent-task-editor/backend/internal/storage/gen"
	"github.com/myinisjap/agent-task-editor/backend/internal/workflow"
)

// isDesignWorkflow reports whether the workflow is kind=design. A lookup
// error is logged and treated as a build workflow.
func (d *Dispatcher) isDesignWorkflow(ctx context.Context, workflowID string) bool {
	wf, err := d.q.GetWorkflow(ctx, workflowID)
	if err != nil {
		slog.Warn("dispatcher: load workflow kind", "component", "dispatcher", "workflow_id", workflowID, "err", err)
		return false
	}
	return wf.Kind == workflow.KindDesign
}

// loadDesignIndex returns the task's latest design revision id and file index,
// or ("", nil) when it has none. Cheap DB reads, safe in the sweep.
func (d *Dispatcher) loadDesignIndex(ctx context.Context, taskID string) (string, *DesignIndex) {
	rev, err := d.q.GetLatestDesignRevision(ctx, taskID)
	if err != nil {
		if !errors.Is(err, sql.ErrNoRows) {
			slog.Warn("dispatcher: latest design revision", "component", "dispatcher", "task_id", taskID, "err", err)
		}
		return "", nil
	}
	rows, err := d.q.ListDesignArtifacts(ctx, rev.ID)
	if err != nil {
		slog.Warn("dispatcher: list design artifacts", "component", "dispatcher", "task_id", taskID, "err", err)
		return "", nil
	}
	idx := &DesignIndex{Number: rev.Number}
	for _, a := range rows {
		idx.Files = append(idx.Files, DesignFile{Path: a.Path, Kind: a.Kind, Size: a.Size})
	}
	return rev.ID, idx
}

var unsafeDirChars = regexp.MustCompile(`[^A-Za-z0-9._-]+`)

func designDirName(name string, n int) string {
	s := strings.Trim(unsafeDirChars.ReplaceAllString(name, "_"), "._")
	if s == "" {
		s = "repo"
	}
	return fmt.Sprintf("repo-%d-%s", n, s)
}

// designSetup returns the closure the pool worker runs (see Pool.setupDesign)
// to build a design run's scratch environment. It runs `git fetch`, so it
// must never run in the sweep.
func (d *Dispatcher) designSetup(t gen.Task, repo gen.Repo, attachmentAbsPaths []string, provider, agentID, revisionID string, refs []DesignReference, related []string, log *slog.Logger) func(context.Context) (*DesignRun, error) {
	return func(ctx context.Context) (run *DesignRun, err error) {
		root, err := os.MkdirTemp("", "ate-design-")
		if err != nil {
			return nil, err
		}
		dr := &DesignRun{Root: root, MainName: repo.Name}
		defer func() {
			if err != nil {
				dr.Close()
			}
		}()
		if err = os.Chmod(root, 0o755); err != nil {
			return nil, err
		}
		dr.OutDir = filepath.Join(root, "out")
		if err = os.Mkdir(dr.OutDir, 0o755); err != nil {
			return nil, err
		}
		if err = agentuser.ShareDir(dr.OutDir, true); err != nil {
			return nil, err
		}

		fetchBestEffort(ctx, repo.Path)
		_, sha, err := DefaultBranchSHA(ctx, repo.Path)
		if err != nil {
			return nil, fmt.Errorf("resolve default branch: %w", err)
		}
		dr.BaseSHA = sha
		main, err := NewScratchCheckout(ctx, repo.Path, sha, ScratchOptions{
			Parent: root,
			Name:   "repo",
			BeforeReadOnly: func(dir string) error {
				if len(attachmentAbsPaths) > 0 {
					if aerr := copyAttachmentsToWorktree(ctx, dir, attachmentAbsPaths); aerr != nil {
						log.Warn("dispatcher: copy attachments to design checkout", "err", aerr)
					}
				}
				d.materializeSkills(ctx, dir, provider, agentID, repo.ID, log)
				return nil
			},
		})
		if err != nil {
			return nil, err
		}
		dr.Checkouts = append(dr.Checkouts, main)
		dr.MainDir = main.Dir
		dr.KitFiles = append(dr.KitFiles, designKitFiles(repo.Name, main.Dir, repo.DesignKitPaths)...)

		for i, id := range related {
			rr, rerr := d.q.GetRepo(ctx, id)
			if rerr != nil || rr.ID == repo.ID {
				continue
			}
			fetchBestEffort(ctx, rr.Path)
			_, rsha, rerr := DefaultBranchSHA(ctx, rr.Path)
			if rerr != nil {
				log.Warn("dispatcher: design related repo default branch", "repo_id", id, "err", rerr)
				continue
			}
			co, rerr := NewScratchCheckout(ctx, rr.Path, rsha, ScratchOptions{Parent: root, Name: designDirName(rr.Name, i+1)})
			if rerr != nil {
				log.Warn("dispatcher: design related repo checkout", "repo_id", id, "err", rerr)
				continue
			}
			dr.Checkouts = append(dr.Checkouts, co)
			dr.Related = append(dr.Related, DesignCheckout{RepoName: rr.Name, Dir: co.Dir})
			dr.KitFiles = append(dr.KitFiles, designKitFiles(rr.Name, co.Dir, rr.DesignKitPaths)...)
		}

		if len(refs) > 0 {
			refRoot := filepath.Join(root, "DESIGN_REF")
			if err = os.Mkdir(refRoot, 0o755); err != nil {
				return nil, err
			}
			if err = agentuser.ShareDir(refRoot, false); err != nil {
				return nil, err
			}
			dr.RefDirs = map[int]string{}
			for _, ref := range refs {
				dir := filepath.Join(refRoot, strconv.Itoa(ref.N))
				if err = os.Mkdir(dir, 0o755); err != nil {
					return nil, err
				}
				if err = agentuser.ShareDir(dir, false); err != nil {
					return nil, err
				}
				if err = d.writeRevisionFiles(ctx, ref.RevisionID, dir, false, log); err != nil {
					return nil, err
				}
				dr.RefDirs[ref.N] = dir
			}
		}
		if dir := design.RejectedDir(d.designRejectedDir, t.ID); dir != "" && design.HasRejected(d.designRejectedDir, t.ID) {
			n, perr := prefillFromRejected(dir, dr.OutDir)
			switch {
			case perr != nil:
				log.Warn("dispatcher: prefill design output from rejected attempt", "err", perr)
				clearDir(dr.OutDir)
			case n == 0:
				// An empty retained copy holds no attempt; fall back to the revision.
				clearDir(dr.OutDir)
			default:
				dr.PrefilledFromRejected = true
			}
		}
		if !dr.PrefilledFromRejected && revisionID != "" {
			if err = d.prefillDesignOut(ctx, revisionID, dr.OutDir, log); err != nil {
				return nil, err
			}
		}
		return dr, nil
	}
}

func fetchBestEffort(ctx context.Context, repoPath string) {
	lock := RepoGitLock(repoPath)
	lock.Lock()
	defer lock.Unlock()
	_, _ = gitcmd.CombinedNoPrompt(ctx, repoPath, "fetch", "--prune")
}

// prefillDesignOut writes the revision's artifacts into out so the agent
// edits rather than rewrites.
func (d *Dispatcher) prefillDesignOut(ctx context.Context, revisionID, out string, log *slog.Logger) error {
	return d.writeRevisionFiles(ctx, revisionID, out, true, log)
}

// writeRevisionFiles writes the revision's artifacts under dir. Paths are
// re-validated defensively. writable=false leaves the files 0444 (read-only
// references; dirs stay owner-writable so the temp root can be removed).
func (d *Dispatcher) writeRevisionFiles(ctx context.Context, revisionID, dir string, writable bool, log *slog.Logger) error {
	out := dir
	rows, err := d.q.ListDesignArtifacts(ctx, revisionID)
	if err != nil {
		return fmt.Errorf("list design artifacts: %w", err)
	}
	for _, row := range rows {
		if !filepath.IsLocal(row.Path) || filepath.IsAbs(row.Path) || strings.Contains(row.Path, "\\") {
			log.Warn("dispatcher: skip unsafe design artifact path", "path", row.Path)
			continue
		}
		art, err := d.q.GetDesignArtifact(ctx, gen.GetDesignArtifactParams{RevisionID: revisionID, Path: row.Path})
		if err != nil {
			return fmt.Errorf("load design artifact %s: %w", row.Path, err)
		}
		dst := filepath.Join(out, filepath.FromSlash(row.Path))
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			return err
		}
		// Share every dir between out and the file so the agent user can use it.
		for dir := filepath.Dir(dst); dir != out && strings.HasPrefix(dir, out); dir = filepath.Dir(dir) {
			if err := agentuser.ShareDir(dir, writable); err != nil {
				return err
			}
		}
		mode := agentuser.SharedFileMode()
		if !writable {
			mode = 0o444
		}
		if err := os.WriteFile(dst, art.Content, mode); err != nil {
			return err
		}
		if !writable {
			if err := os.Chmod(dst, 0o444); err != nil {
				return err
			}
		}
	}
	return nil
}

// loadDesignReferences returns the approved designs the task references, with
// the spec (capped) and build task states. Cheap DB reads, safe in the sweep;
// a reference that fails to load is logged and skipped.
func (d *Dispatcher) loadDesignReferences(ctx context.Context, taskID string) []DesignReference {
	rows, err := d.q.ListDesignReferences(ctx, taskID)
	if err != nil {
		slog.Warn("dispatcher: list design references", "component", "dispatcher", "task_id", taskID, "err", err)
		return nil
	}
	terminal := map[string]map[string]bool{} // workflow id -> terminal label set
	isDone := func(t gen.Task) bool {
		set, ok := terminal[t.WorkflowID]
		if !ok {
			set = map[string]bool{}
			if labels, lerr := d.q.ListWorkflowLabels(ctx, t.WorkflowID); lerr == nil {
				for _, l := range labels {
					if l.IsTerminal != 0 {
						set[l.Name] = true
					}
				}
			}
			terminal[t.WorkflowID] = set
		}
		return set[t.Label]
	}
	var out []DesignReference
	for _, row := range rows {
		ref, ok := d.loadOneDesignReference(ctx, row, isDone)
		if !ok {
			continue
		}
		ref.N = len(out) + 1
		out = append(out, ref)
	}
	return out
}

func (d *Dispatcher) loadOneDesignReference(ctx context.Context, row gen.DesignReference, isDone func(gen.Task) bool) (DesignReference, bool) {
	warn := func(what string, err error) {
		slog.Warn("dispatcher: load design reference: "+what, "component", "dispatcher", "referenced_task_id", row.ReferencedTaskID, "err", err)
	}
	t, err := d.q.GetTask(ctx, row.ReferencedTaskID)
	if err != nil {
		warn("task", err)
		return DesignReference{}, false
	}
	rev, err := d.q.GetDesignRevision(ctx, row.RevisionID)
	if err != nil {
		warn("revision", err)
		return DesignReference{}, false
	}
	arts, err := d.q.ListDesignArtifacts(ctx, rev.ID)
	if err != nil {
		warn("artifacts", err)
		return DesignReference{}, false
	}
	ref := DesignReference{TaskID: t.ID, Title: t.Title, RevisionID: rev.ID, RevisionNumber: rev.Number}
	for _, a := range arts {
		ref.Files = append(ref.Files, DesignFile{Path: a.Path, Kind: a.Kind, Size: a.Size})
	}
	if spec, serr := d.q.GetDesignArtifact(ctx, gen.GetDesignArtifactParams{RevisionID: rev.ID, Path: DesignMainDoc}); serr == nil {
		ref.Spec, ref.SpecTruncated = truncateUTF8(string(spec.Content), DesignRefSpecMaxBytes)
	}
	built, err := d.q.ListTasksByDesignTask(ctx, &t.ID)
	if err != nil {
		warn("build tasks", err)
	}
	for _, b := range built {
		ref.BuildTasks = append(ref.BuildTasks, DesignBuildTask{Title: b.Title, Label: b.Label, PRURL: b.PrUrl, Done: isDone(gen.Task{WorkflowID: b.WorkflowID, Label: b.Label})})
	}
	return ref, true
}

// truncateUTF8 caps s at max bytes on a rune boundary.
func truncateUTF8(s string, max int) (string, bool) {
	if len(s) <= max {
		return s, false
	}
	cut := max
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut], true
}

// clearDir removes the children of dir, keeping dir itself.
func clearDir(dir string) {
	ents, _ := os.ReadDir(dir)
	for _, e := range ents {
		_ = os.RemoveAll(filepath.Join(dir, e.Name()))
	}
}

// prefillFromRejected copies the retained rejected attempt into out, sharing
// dirs and files with the agent user like a revision prefill. Symlinks and
// other non-regular entries are skipped; the design limits are re-applied.
// It returns the number of files copied.
func prefillFromRejected(src, out string) (int, error) {
	lim := design.DefaultLimits()
	var files int
	var total int64
	err := filepath.WalkDir(src, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if p == src {
			return nil
		}
		rel, err := filepath.Rel(src, p)
		if err != nil {
			return err
		}
		dst := filepath.Join(out, rel)
		if d.IsDir() {
			if err := os.MkdirAll(dst, 0o755); err != nil {
				return err
			}
			return agentuser.ShareDir(dst, true)
		}
		if !d.Type().IsRegular() {
			return nil
		}
		files++
		if files > lim.MaxFiles {
			return errors.New("too many retained files")
		}
		f, err := os.Open(p)
		if err != nil {
			return err
		}
		defer func() { _ = f.Close() }()
		if st, err := f.Stat(); err != nil || !st.Mode().IsRegular() {
			return err
		}
		data, err := io.ReadAll(io.LimitReader(f, lim.MaxFileBytes+1))
		if err != nil {
			return err
		}
		if int64(len(data)) > lim.MaxFileBytes {
			return errors.New("retained file too large")
		}
		if total += int64(len(data)); total > lim.MaxTotalBytes {
			return errors.New("retained output too large")
		}
		return os.WriteFile(dst, data, agentuser.SharedFileMode())
	})
	return files, err
}

// designIngestRejectedPrefix starts the run notes of a design run whose output
// was rejected at ingest.
const designIngestRejectedPrefix = "Design output rejected: "

const designPrevRejectionMaxBytes = 2048

// loadDesignPrevRejection returns the sanitized, capped ingest-rejection reason
// of the task's most recent prior terminal run, or "" when that run was not an
// ingest rejection.
func (d *Dispatcher) loadDesignPrevRejection(ctx context.Context, taskID, currentRunID string) string {
	runs, err := d.q.ListAgentRuns(ctx, taskID)
	if err != nil {
		slog.Warn("design: load previous rejection", "task", taskID, "err", err)
		return ""
	}
	for _, r := range runs {
		if r.ID == currentRunID || (r.Status != "completed" && r.Status != "failed") {
			continue
		}
		if r.Status != "failed" || r.Notes == nil || !strings.HasPrefix(*r.Notes, designIngestRejectedPrefix) {
			return ""
		}
		reason := sanitizeDesignContext(strings.TrimPrefix(*r.Notes, designIngestRejectedPrefix))
		reason, cut := truncateUTF8(reason, designPrevRejectionMaxBytes)
		if cut {
			reason += "…[truncated]"
		}
		return strings.TrimSpace(reason)
	}
	return ""
}
