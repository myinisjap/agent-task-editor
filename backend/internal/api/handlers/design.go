package handlers

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log/slog"
	"mime"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/myinisjap/agent-task-editor/backend/internal/design"
	"github.com/myinisjap/agent-task-editor/backend/internal/gitcmd"
	"github.com/myinisjap/agent-task-editor/backend/internal/storage/gen"
)

// DesignFileCSP is the Content-Security-Policy sent with every design artifact
// (spec §7.4): no network, no framing escapes; scripts only inline and sandboxed.
const DesignFileCSP = "default-src 'none'; style-src 'unsafe-inline'; script-src 'unsafe-inline'; img-src data:; font-src data:; sandbox allow-scripts"

type designRevisionJSON struct {
	ID         string  `json:"id"`
	Number     int64   `json:"number"`
	Summary    string  `json:"summary"`
	BaseSHA    string  `json:"base_sha"`
	TotalBytes int64   `json:"total_bytes"`
	RunID      *string `json:"run_id"`
	CreatedAt  string  `json:"created_at"`
}

type designRevisionListItem struct {
	designRevisionJSON
	ArtifactCount     int `json:"artifact_count"`
	ProposedTaskCount int `json:"proposed_task_count"`
}

type designArtifactJSON struct {
	Path   string `json:"path"`
	Kind   string `json:"kind"`
	Size   int64  `json:"size"`
	SHA256 string `json:"sha256"`
	Change string `json:"change"`
}

type designProposedTaskJSON struct {
	ID             string   `json:"id"`
	Ordinal        int64    `json:"ordinal"`
	Title          string   `json:"title"`
	Description    string   `json:"description"`
	Type           string   `json:"type"`
	Phase          string   `json:"phase"`
	RepoID         *string  `json:"repo_id"`
	RelatedRepoIDs []string `json:"related_repo_ids"`
	DependsOn      []int64  `json:"depends_on"`
	FileScope      []string `json:"file_scope"`
	ArtifactRefs   []string `json:"artifact_refs"`
}

type designApprovalJSON struct {
	ID               string   `json:"id"`
	RevisionID       string   `json:"revision_id"`
	ActorID          string   `json:"actor_id"`
	TargetWorkflowID string   `json:"target_workflow_id"`
	TargetLabel      string   `json:"target_label"`
	CreatedTaskIDs   []string `json:"created_task_ids"`
	SaveToRepo       bool     `json:"save_to_repo"`
	SavePath         string   `json:"save_path"`
	SaveStatus       string   `json:"save_status"`
	SavePRURL        string   `json:"save_pr_url"`
	SaveError        string   `json:"save_error"`
	Note             string   `json:"note"`
	CreatedAt        string   `json:"created_at"`
}

type designViewJSON struct {
	Revision               designRevisionJSON       `json:"revision"`
	RevisionCount          int64                    `json:"revision_count"`
	PreviousRevisionNumber *int64                   `json:"previous_revision_number"`
	Artifacts              []designArtifactJSON     `json:"artifacts"`
	RemovedPaths           []string                 `json:"removed_paths"`
	ProposedTasks          []designProposedTaskJSON `json:"proposed_tasks"`
	Approval               *designApprovalJSON      `json:"approval"`
	SaveDefaultPath        string                   `json:"save_default_path"`
}

func toRevisionJSON(r gen.DesignRevision) designRevisionJSON {
	return designRevisionJSON{ID: r.ID, Number: r.Number, Summary: r.Summary, BaseSHA: r.BaseSha,
		TotalBytes: r.TotalBytes, RunID: r.RunID, CreatedAt: r.CreatedAt}
}

func jsonSlice[T any](s string) []T {
	out := []T{}
	if s != "" {
		_ = json.Unmarshal([]byte(s), &out)
	}
	if out == nil {
		out = []T{}
	}
	return out
}

// designRevisionOr404 resolves the task and a revision. latest => number ignored.
// It writes the error response itself and returns ok=false on failure.
func (h *TasksHandler) designTask(w http.ResponseWriter, r *http.Request) (gen.Task, bool) {
	task, err := h.q.GetTask(r.Context(), chi.URLParam(r, "id"))
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			Err(w, http.StatusNotFound, "task not found")
		} else {
			Err(w, http.StatusInternalServerError, "failed to load task")
		}
		return gen.Task{}, false
	}
	return task, true
}

func (h *TasksHandler) designRevByNumber(w http.ResponseWriter, r *http.Request, taskID string, n int64) (gen.DesignRevision, bool) {
	rev, err := h.q.GetDesignRevisionByNumber(r.Context(), gen.GetDesignRevisionByNumberParams{TaskID: taskID, Number: n})
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			Err(w, http.StatusNotFound, "design revision not found")
		} else {
			Err(w, http.StatusInternalServerError, "failed to load design revision")
		}
		return gen.DesignRevision{}, false
	}
	return rev, true
}

func parsePositive(s string) (int64, bool) {
	n, err := strconv.ParseInt(s, 10, 64)
	return n, err == nil && n >= 1
}

func (h *TasksHandler) buildDesignView(ctx context.Context, taskID string, rev gen.DesignRevision) (designViewJSON, error) {
	arts, err := h.q.ListDesignArtifacts(ctx, rev.ID)
	if err != nil {
		return designViewJSON{}, err
	}
	prevSHA := map[string]string{}
	var prevNum *int64
	var prevPaths []string
	if rev.Number > 1 {
		prev, err := h.q.GetDesignRevisionByNumber(ctx, gen.GetDesignRevisionByNumberParams{TaskID: taskID, Number: rev.Number - 1})
		if err == nil {
			pa, err := h.q.ListDesignArtifacts(ctx, prev.ID)
			if err != nil {
				return designViewJSON{}, err
			}
			n := prev.Number
			prevNum = &n
			for _, a := range pa {
				prevSHA[a.Path] = a.Sha256
				prevPaths = append(prevPaths, a.Path)
			}
		} else if !errors.Is(err, sql.ErrNoRows) {
			return designViewJSON{}, err
		}
	}
	cur := map[string]bool{}
	outArts := make([]designArtifactJSON, 0, len(arts))
	for _, a := range arts {
		cur[a.Path] = true
		change := "new"
		if prevNum != nil {
			if s, ok := prevSHA[a.Path]; ok {
				if s == a.Sha256 {
					change = "unchanged"
				} else {
					change = "changed"
				}
			}
		}
		outArts = append(outArts, designArtifactJSON{Path: a.Path, Kind: a.Kind, Size: a.Size, SHA256: a.Sha256, Change: change})
	}
	removed := []string{}
	for _, p := range prevPaths {
		if !cur[p] {
			removed = append(removed, p)
		}
	}
	sort.Strings(removed)

	pts, err := h.q.ListDesignProposedTasks(ctx, rev.ID)
	if err != nil {
		return designViewJSON{}, err
	}
	outPts := make([]designProposedTaskJSON, 0, len(pts))
	for _, p := range pts {
		outPts = append(outPts, designProposedTaskJSON{ID: p.ID, Ordinal: p.Ordinal, Title: p.Title,
			Description: p.Description, Type: p.Type, Phase: p.Phase, RepoID: p.RepoID,
			RelatedRepoIDs: jsonSlice[string](p.RelatedRepoIds), DependsOn: jsonSlice[int64](p.DependsOn),
			FileScope: jsonSlice[string](p.FileScope), ArtifactRefs: jsonSlice[string](p.ArtifactRefs)})
	}

	apps, err := h.q.ListDesignApprovals(ctx, taskID)
	if err != nil {
		return designViewJSON{}, err
	}
	var approval *designApprovalJSON
	for _, a := range apps {
		if a.RevisionID == rev.ID {
			approval = &designApprovalJSON{ID: a.ID, RevisionID: a.RevisionID, ActorID: a.ActorID,
				TargetWorkflowID: a.TargetWorkflowID, TargetLabel: a.TargetLabel,
				CreatedTaskIDs: jsonSlice[string](a.CreatedTaskIds), SaveToRepo: a.SaveToRepo != 0,
				SavePath: a.SavePath, SaveStatus: a.SaveStatus, SavePRURL: a.SavePrUrl,
				SaveError: a.SaveError, Note: a.Note, CreatedAt: a.CreatedAt}
		}
	}
	revs, err := h.q.ListDesignRevisions(ctx, taskID)
	if err != nil {
		return designViewJSON{}, err
	}
	v := designViewJSON{Revision: toRevisionJSON(rev), RevisionCount: int64(len(revs)),
		PreviousRevisionNumber: prevNum, Artifacts: outArts, RemovedPaths: removed,
		ProposedTasks: outPts, Approval: approval}
	if task, err := h.q.GetTask(ctx, taskID); err == nil {
		if wf, err := h.q.GetWorkflow(ctx, task.WorkflowID); err == nil {
			v.SaveDefaultPath = design.RenderSavePath(wf.DesignSavePath, design.Slug(task.Title, task.ID), time.Now())
		}
	}
	return v, nil
}

// GetDesign returns the latest design revision of a task.
func (h *TasksHandler) GetDesign(w http.ResponseWriter, r *http.Request) {
	task, ok := h.designTask(w, r)
	if !ok {
		return
	}
	rev, err := h.q.GetLatestDesignRevision(r.Context(), task.ID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			Err(w, http.StatusNotFound, "no design revisions")
		} else {
			Err(w, http.StatusInternalServerError, "failed to load design revision")
		}
		return
	}
	h.writeDesignView(w, r, task.ID, rev)
}

func (h *TasksHandler) writeDesignView(w http.ResponseWriter, r *http.Request, taskID string, rev gen.DesignRevision) {
	v, err := h.buildDesignView(r.Context(), taskID, rev)
	if err != nil {
		slog.Error("design view", "task", taskID, "err", err)
		Err(w, http.StatusInternalServerError, "failed to load design")
		return
	}
	JSON(w, http.StatusOK, v)
}

// ListDesignRevisions lists revisions (oldest first) with artifact/task counts.
func (h *TasksHandler) ListDesignRevisions(w http.ResponseWriter, r *http.Request) {
	task, ok := h.designTask(w, r)
	if !ok {
		return
	}
	revs, err := h.q.ListDesignRevisions(r.Context(), task.ID)
	if err != nil {
		Err(w, http.StatusInternalServerError, "failed to list design revisions")
		return
	}
	out := make([]designRevisionListItem, 0, len(revs))
	for _, rev := range revs {
		arts, err := h.q.ListDesignArtifacts(r.Context(), rev.ID)
		if err != nil {
			Err(w, http.StatusInternalServerError, "failed to list design revisions")
			return
		}
		pts, err := h.q.ListDesignProposedTasks(r.Context(), rev.ID)
		if err != nil {
			Err(w, http.StatusInternalServerError, "failed to list design revisions")
			return
		}
		out = append(out, designRevisionListItem{toRevisionJSON(rev), len(arts), len(pts)})
	}
	JSON(w, http.StatusOK, out)
}

// GetDesignRevision returns one revision by number.
func (h *TasksHandler) GetDesignRevision(w http.ResponseWriter, r *http.Request) {
	task, ok := h.designTask(w, r)
	if !ok {
		return
	}
	n, ok := parsePositive(chi.URLParam(r, "n"))
	if !ok {
		Err(w, http.StatusBadRequest, "invalid revision number")
		return
	}
	rev, ok := h.designRevByNumber(w, r, task.ID, n)
	if !ok {
		return
	}
	h.writeDesignView(w, r, task.ID, rev)
}

func designContentType(p string) string {
	if path.Base(p) == design.TasksFile {
		return "text/plain; charset=utf-8"
	}
	switch strings.ToLower(path.Ext(p)) {
	case ".html":
		return "text/html; charset=utf-8"
	case ".md":
		return "text/markdown; charset=utf-8"
	case ".txt":
		return "text/plain; charset=utf-8"
	case ".png":
		return "image/png"
	case ".jpg":
		return "image/jpeg"
	case ".svg":
		return "image/svg+xml"
	}
	return "application/octet-stream"
}

// GetDesignFile serves one artifact with the hardened headers of spec §7.4.
func (h *TasksHandler) GetDesignFile(w http.ResponseWriter, r *http.Request) {
	task, ok := h.designTask(w, r)
	if !ok {
		return
	}
	n, ok := parsePositive(chi.URLParam(r, "n"))
	if !ok {
		Err(w, http.StatusBadRequest, "invalid revision number")
		return
	}
	// chi may route on RawPath, so the wildcard can still be percent-encoded;
	// decode before validating.
	p, err := url.PathUnescape(chi.URLParam(r, "*"))
	if err != nil || design.ValidatePath(p) != nil {
		Err(w, http.StatusBadRequest, "invalid path")
		return
	}
	rev, ok := h.designRevByNumber(w, r, task.ID, n)
	if !ok {
		return
	}
	art, err := h.q.GetDesignArtifact(r.Context(), gen.GetDesignArtifactParams{RevisionID: rev.ID, Path: p})
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			Err(w, http.StatusNotFound, "file not found")
		} else {
			Err(w, http.StatusInternalServerError, "failed to load file")
		}
		return
	}
	hd := w.Header()
	hd.Set("Content-Security-Policy", DesignFileCSP)
	hd.Set("X-Content-Type-Options", "nosniff")
	hd.Set("Referrer-Policy", "no-referrer")
	hd.Set("Cache-Control", "private, no-cache")
	hd.Set("Content-Type", designContentType(p))
	if strings.ToLower(path.Ext(p)) == ".html" {
		hd.Set("Content-Disposition", "inline")
	} else {
		cd := mime.FormatMediaType("attachment", map[string]string{"filename": path.Base(p)})
		if cd == "" {
			cd = "attachment"
		}
		hd.Set("Content-Disposition", cd)
	}
	hd.Set("Content-Length", strconv.Itoa(len(art.Content)))
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(art.Content)
}

// DesignDiff returns a git-format unified diff of text artifacts between two revisions.
func (h *TasksHandler) DesignDiff(w http.ResponseWriter, r *http.Request) {
	task, ok := h.designTask(w, r)
	if !ok {
		return
	}
	from, ok1 := parsePositive(r.URL.Query().Get("from"))
	to, ok2 := parsePositive(r.URL.Query().Get("to"))
	if !ok1 || !ok2 {
		Err(w, http.StatusBadRequest, "from and to must be positive integers")
		return
	}
	fromRev, ok := h.designRevByNumber(w, r, task.ID, from)
	if !ok {
		return
	}
	toRev, ok := h.designRevByNumber(w, r, task.ID, to)
	if !ok {
		return
	}
	load := func(rev gen.DesignRevision) (map[string][]byte, error) {
		arts, err := h.q.ListDesignArtifacts(r.Context(), rev.ID)
		if err != nil {
			return nil, err
		}
		m := map[string][]byte{}
		for _, a := range arts {
			if a.Kind == "image" {
				continue
			}
			full, err := h.q.GetDesignArtifact(r.Context(), gen.GetDesignArtifactParams{RevisionID: rev.ID, Path: a.Path})
			if err != nil {
				return nil, err
			}
			m[a.Path] = full.Content
		}
		return m, nil
	}
	a, err := load(fromRev)
	if err == nil {
		var b map[string][]byte
		if b, err = load(toRev); err == nil {
			var out string
			if out, err = designDiff(r.Context(), a, b); err == nil {
				JSON(w, http.StatusOK, map[string]any{"from": from, "to": to, "diff": out})
				return
			}
		}
	}
	slog.Error("design diff", "task", task.ID, "err", err)
	Err(w, http.StatusInternalServerError, "failed to compute diff")
}

// designDiff renders a git-style unified diff between two path->content maps by
// writing them to a temp dir and running `git diff --no-index`.
func designDiff(ctx context.Context, from, to map[string][]byte) (string, error) {
	tmp, err := os.MkdirTemp("", "design-diff-*")
	if err != nil {
		return "", err
	}
	defer func() { _ = os.RemoveAll(tmp) }()
	for side, files := range map[string]map[string][]byte{"a": from, "b": to} {
		if err := os.MkdirAll(filepath.Join(tmp, side), 0o700); err != nil {
			return "", err
		}
		for p, c := range files {
			if err := design.ValidatePath(p); err != nil {
				slog.Warn("design diff: skipping invalid path", "path", p)
				continue
			}
			dst := filepath.Join(tmp, side, filepath.FromSlash(p))
			if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
				return "", err
			}
			if err := os.WriteFile(dst, c, 0o600); err != nil {
				return "", err
			}
		}
	}
	out, err := gitcmd.Output(ctx, tmp, "-c", "core.quotepath=off", "diff", "--no-index", "--no-color",
		"--no-ext-diff", "--no-renames", "--src-prefix=", "--dst-prefix=", "a", "b")
	if err != nil {
		var ee *exec.ExitError
		if !errors.As(err, &ee) || ee.ExitCode() != 1 {
			return "", err
		}
	}
	return string(out), nil
}
