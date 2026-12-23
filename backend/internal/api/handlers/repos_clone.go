package handlers

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/myinisjap/agent-task-editor/backend/internal/api/middleware"
	"github.com/myinisjap/agent-task-editor/backend/internal/forge"
	"github.com/myinisjap/agent-task-editor/backend/internal/gitcmd"
	"github.com/myinisjap/agent-task-editor/backend/internal/storage/gen"
	"github.com/myinisjap/agent-task-editor/backend/internal/wsevent"
)

// repoNotReadyMsg is the 409 returned by endpoints that need a local checkout.
const repoNotReadyMsg = "repo is not ready (clone incomplete or path missing)"

// repoNotReady reports whether the repo has no usable clone yet (still
// cloning, or the clone failed).
func repoNotReady(repo gen.Repo) bool { return repo.CloneStatus != "ready" }

// cloneTimeout bounds one git clone. A var so tests can shorten it.
var cloneTimeout = 30 * time.Minute

// statusWriteTimeout bounds the DB write that records a clone's outcome. The
// write uses a fresh context: the clone's own context may already be expired.
const statusWriteTimeout = 10 * time.Second

// cloneRunner runs `git clone`; tests replace it.
var cloneRunner = func(ctx context.Context, url, dest string) ([]byte, error) {
	return gitcmd.Combined(ctx, "", "clone", url, dest)
}

var errCloneInProgress = errors.New("clone already in progress")

// cloneJob is one running background clone, tracked so Delete can cancel it.
type cloneJob struct {
	cancel context.CancelFunc
	done   chan struct{}
}

// validateCloneURL checks the remote address used for cloning (creation and
// retry share it).
func (h *ReposHandler) validateCloneURL(remoteURL string) (string, bool) {
	if remoteURL == "" {
		return "path or remote_url is required", false
	}
	if h.repoBaseDir == "" {
		return "repo_base_dir must be configured on the server to enable auto-cloning", false
	}
	if !strings.HasPrefix(remoteURL, "https://") && !strings.HasPrefix(remoteURL, "git@") {
		return "remote_url must use https:// or git@ scheme", false
	}
	return "", true
}

// checkCloneDest validates a clone destination: it must lie inside the base
// directory and must not exist yet. The check is lexical (the destination does
// not exist, so there is nothing to resolve).
func (h *ReposHandler) checkCloneDest(dest string) (string, bool) {
	cleanDest := filepath.Clean(dest)
	cleanBase := filepath.Clean(h.repoBaseDir)
	sep := string(os.PathSeparator)
	if cleanDest != cleanBase && !strings.HasPrefix(cleanDest+sep, cleanBase+sep) {
		return "derived clone path is outside the allowed base directory", false
	}
	if _, err := os.Stat(dest); err == nil {
		return fmt.Sprintf("clone destination already exists: %s. If that folder is already a checkout of this repo, add it by path instead (put %q in Path); otherwise move or delete it and try again.", dest, dest), false
	}
	return "", true
}

// resolveCloneDestination validates the auto-clone inputs and derives the clone
// destination path under repoBaseDir. It writes the 400 response and returns
// ok=false on the first violation.
func (h *ReposHandler) resolveCloneDestination(w http.ResponseWriter, remoteURL, name string) (destPath string, ok bool) {
	if msg, ok := h.validateCloneURL(remoteURL); !ok {
		Err(w, http.StatusBadRequest, msg)
		return "", false
	}
	cloneSubdir := name
	if cloneSubdir == "" {
		seg := remoteURL[strings.LastIndex(remoteURL, "/")+1:]
		cloneSubdir = strings.TrimSuffix(seg, ".git")
	}
	destPath = filepath.Join(h.repoBaseDir, cloneSubdir)
	if msg, ok := h.checkCloneDest(destPath); !ok {
		Err(w, http.StatusBadRequest, msg)
		return "", false
	}
	return destPath, true
}

// startAsyncClone kicks off the background clone of an already-'cloning' repo
// row. It runs in the background so a slow clone doesn't exceed the server's
// WriteTimeout. The UI shows a spinner and refreshes on the repo.clone_done /
// repo.clone_failed WS events. Returns errCloneInProgress if this repo already
// has a clone running.
func (h *ReposHandler) startAsyncClone(repoID, remoteURL, destPath string) error {
	h.cloneMu.Lock()
	if _, busy := h.clones[repoID]; busy {
		h.cloneMu.Unlock()
		return errCloneInProgress
	}
	// Detached from any request context; the ceiling guards against a hang.
	ctx, cancel := context.WithTimeout(context.Background(), cloneTimeout)
	job := &cloneJob{cancel: cancel, done: make(chan struct{})}
	h.clones[repoID] = job
	h.cloneMu.Unlock()
	go h.cloneRepoAsync(ctx, job, repoID, remoteURL, destPath)
	return nil
}

// markCloneStatus records the outcome with a fresh context (the clone's own
// context may have expired).
func (h *ReposHandler) markCloneStatus(repoID, status, msg string) {
	wctx, c := context.WithTimeout(context.Background(), statusWriteTimeout)
	defer c()
	if err := h.q.SetRepoCloneStatus(wctx, gen.SetRepoCloneStatusParams{CloneStatus: status, CloneError: msg, ID: repoID}); err != nil {
		slog.Warn("clone: mark status", "repo_id", repoID, "status", status, "err", err)
	}
}

// cloneRepoAsync clones into a scratch directory owned by this clone and
// renames it into place on success. It never deletes destPath: a folder that
// already exists there belongs to the user. Only the scratch directory is
// removed on failure.
func (h *ReposHandler) cloneRepoAsync(ctx context.Context, job *cloneJob, repoID, remoteURL, destPath string) {
	// finish unregisters the job. It runs BEFORE the final status is written so
	// a retry that arrives right after the row flips to 'error' never finds a
	// stale registry entry (which would leave its claimed row stuck on
	// 'cloning'). The defer is the fallback for early returns.
	var once sync.Once
	finish := func() {
		once.Do(func() {
			job.cancel()
			h.cloneMu.Lock()
			delete(h.clones, repoID)
			close(job.done)
			h.cloneMu.Unlock()
		})
	}
	defer finish()

	tmp := gitcmd.CloneTempDir(destPath, repoID)
	cleanup := func() {
		if h.insideBase(tmp) { // only ever remove our scratch dir under repoBaseDir
			_ = os.RemoveAll(filepath.Clean(tmp))
		}
	}

	fail := func(msg string) {
		cleanup()
		if ctx.Err() == context.Canceled {
			return // repo removed while cloning: nothing to record
		}
		msg = gitcmd.SanitizeError(msg)
		finish()
		slog.Warn("clone failed", "repo_id", repoID, "err", msg)
		h.markCloneStatus(repoID, "error", msg)
		h.publishRepoEvent(wsevent.TypeRepoCloneFailed, repoID, "error", msg)
	}

	if !h.insideBase(tmp) || !h.insideBase(destPath) {
		fail("clone destination is outside the allowed base directory")
		return
	}
	cleanup()
	if err := os.MkdirAll(filepath.Dir(destPath), 0o755); err != nil {
		fail(fmt.Sprintf("failed to create parent directory: %v", err))
		return
	}
	if out, err := cloneRunner(ctx, remoteURL, tmp); err != nil {
		if ctx.Err() == context.DeadlineExceeded {
			fail(fmt.Sprintf("git clone timed out after %s", cloneTimeout))
		} else {
			fail("git clone failed: " + gitcmd.SanitizeError(string(out)))
		}
		return
	}
	if ctx.Err() == context.Canceled {
		cleanup()
		return
	}
	if _, err := os.Stat(destPath); err == nil {
		fail(fmt.Sprintf("clone destination appeared during the clone: %s (left untouched)", destPath))
		return
	}
	if err := os.Rename(tmp, destPath); err != nil {
		fail(fmt.Sprintf("failed to move the clone into place: %v", err))
		return
	}

	finish()
	h.markCloneStatus(repoID, "ready", "")
	setClaudeTrust(context.Background(), destPath)
	h.publishRepoEvent(wsevent.TypeRepoCloneDone, repoID, "ready", "")
	if h.waker != nil {
		h.waker.Wake() // tasks waiting on this repo start now
	}
}

// retryCloneBody is the optional body of POST /repos/{id}/clone/retry.
type retryCloneBody struct {
	RemoteURL *string `json:"remote_url"`
}

// RetryClone restarts the clone of a repo whose clone failed, optionally with
// a corrected remote address.
func (h *ReposHandler) RetryClone(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	existing, err := h.q.GetRepo(r.Context(), id)
	if err != nil {
		Err(w, http.StatusNotFound, "repo not found")
		return
	}
	var body retryCloneBody
	if r.ContentLength != 0 {
		if err := decode(r, &body); err != nil {
			Err(w, http.StatusBadRequest, "invalid request body")
			return
		}
	}
	switch existing.CloneStatus {
	case "ready":
		Err(w, http.StatusConflict, "repo is already cloned")
		return
	case "cloning":
		Err(w, http.StatusConflict, errCloneInProgress.Error())
		return
	}
	old := ""
	if existing.RemoteUrl != nil {
		old = *existing.RemoteUrl
	}
	remoteURL := old
	if body.RemoteURL != nil {
		remoteURL = strings.TrimSpace(*body.RemoteURL)
	}
	if msg, ok := h.validateCloneURL(remoteURL); !ok {
		Err(w, http.StatusBadRequest, msg)
		return
	}
	if remoteURL != old &&
		(existing.IssueSyncEnabled != 0 || existing.IssueWritebackEnabled != 0 || existing.PrReviewAutoTransitionEnabled != 0) {
		if _, _, ok := forge.ForRemote(remoteURL); !ok {
			Err(w, http.StatusBadRequest, "issue sync, write-back and PR review require a GitHub remote_url")
			return
		}
	}
	if msg, ok := h.checkCloneDest(existing.Path); !ok {
		Err(w, http.StatusBadRequest, msg)
		return
	}
	n, err := h.q.ClaimRepoCloneRetry(r.Context(), gen.ClaimRepoCloneRetryParams{ID: id, RemoteUrl: &remoteURL})
	if err != nil {
		Err(w, http.StatusInternalServerError, err.Error())
		return
	}
	if n == 0 {
		Err(w, http.StatusConflict, errCloneInProgress.Error())
		return
	}
	if err := h.startAsyncClone(id, remoteURL, existing.Path); err != nil {
		middleware.LoggerFromContext(r.Context()).Warn("retry clone: start", "repo_id", id, "err", err)
		// Un-claim so the repo is not stuck on 'cloning' with no clone running.
		h.markCloneStatus(id, "error", existing.CloneError)
		Err(w, http.StatusConflict, errCloneInProgress.Error())
		return
	}
	updated, err := h.q.GetRepo(r.Context(), id)
	if err != nil {
		Err(w, http.StatusInternalServerError, err.Error())
		return
	}
	JSON(w, http.StatusAccepted, newRepoResponse(updated))
}

// cancelClone stops a running clone for the repo (if any) and waits briefly
// for it to wind down.
func (h *ReposHandler) cancelClone(repoID string) {
	h.cloneMu.Lock()
	job := h.clones[repoID]
	h.cloneMu.Unlock()
	if job == nil {
		return
	}
	job.cancel()
	select {
	case <-job.done:
	case <-time.After(10 * time.Second):
	}
}

// beginCreateClone marks a freshly created repo row 'cloning' and starts the
// background clone.
func (h *ReposHandler) beginCreateClone(r *http.Request, repo *gen.Repo, remoteURL, destPath string) {
	if err := h.q.SetRepoCloneStatus(r.Context(), gen.SetRepoCloneStatusParams{
		CloneStatus: "cloning",
		CloneError:  "",
		ID:          repo.ID,
	}); err != nil {
		middleware.LoggerFromContext(r.Context()).Warn("failed to mark repo cloning", "repo_id", repo.ID, "err", err)
	}
	repo.CloneStatus = "cloning"
	if err := h.startAsyncClone(repo.ID, remoteURL, destPath); err != nil {
		middleware.LoggerFromContext(r.Context()).Warn("failed to start clone", "repo_id", repo.ID, "err", err)
	}
}

// insideBase reports whether p, lexically, lies strictly inside repoBaseDir.
func (h *ReposHandler) insideBase(p string) bool {
	return h.repoBaseDir != "" &&
		strings.HasPrefix(filepath.Clean(p), filepath.Clean(h.repoBaseDir)+string(os.PathSeparator))
}
