package ghsync

import (
	"errors"
	"log/slog"
	"time"

	"github.com/myinisjap/agent-task-editor/backend/internal/forge"
)

// A 403 from reviews, review comments or checks concerns one capability of the
// token, not the whole repo. It is remembered per repo and capability for
// capabilityRetryAfter, logged once, and never returned from syncTask, so it
// neither backs off the repo nor a task. A 403 from getPRHead is not gated and
// stays repo-wide (see forge.ClassifyRepoWide).

type capability string

const (
	capReviews        capability = "reviews"
	capReviewComments capability = "review_comments"
	capChecks         capability = "checks"
)

const capabilityRetryAfter = 30 * time.Minute

func defaultPermission(c capability) string {
	if c == capChecks {
		return "Checks: read (and Commit statuses: read)"
	}
	return "Pull requests: read"
}

func capKey(repoID string, c capability) string { return repoID + "|" + string(c) }

func (s *Syncer) capabilityDenied(repoID string, c capability, now time.Time) bool {
	s.backoffMu.Lock()
	defer s.backoffMu.Unlock()
	t, ok := s.capDenied[capKey(repoID, c)]
	return ok && now.Before(t)
}

func (s *Syncer) recordCapabilityDenied(repo repoInfo, c capability, err error, now time.Time) {
	key := capKey(repo.repo.ID, c)
	s.backoffMu.Lock()
	if s.capDenied == nil {
		s.capDenied = map[string]time.Time{}
	}
	_, existed := s.capDenied[key]
	s.capDenied[key] = now.Add(capabilityRetryAfter)
	s.backoffMu.Unlock()
	if existed {
		return
	}
	perm := ""
	var h forge.PermissionHinter
	if errors.As(err, &h) {
		perm = h.MissingPermission()
	}
	if perm == "" {
		perm = defaultPermission(c)
	}
	slog.Warn("ghsync: token cannot read "+string(c)+" for this repo; skipping that call for every task until it is allowed again",
		"component", "ghsync", "repo_id", repo.repo.ID, "repo", repo.ghName, "capability", string(c),
		"missing_permission", perm, "retry_in", capabilityRetryAfter.String(), "reason", err)
}

func (s *Syncer) clearCapabilityDenied(repo repoInfo, c capability) {
	key := capKey(repo.repo.ID, c)
	s.backoffMu.Lock()
	_, existed := s.capDenied[key]
	delete(s.capDenied, key)
	s.backoffMu.Unlock()
	if existed {
		slog.Info("ghsync: permission restored", "component", "ghsync", "repo_id", repo.repo.ID, "repo", repo.ghName, "capability", string(c))
	}
}

// capabilityDeniedError is returned by gated for a denied capability. It
// matches forge.ErrPermissionDenied.
type capabilityDeniedError struct {
	cap capability
	err error
}

func (e *capabilityDeniedError) Error() string {
	if e.err != nil {
		return string(e.cap) + ": permission denied: " + e.err.Error()
	}
	return string(e.cap) + ": permission denied (cached)"
}
func (e *capabilityDeniedError) Unwrap() error { return e.err }
func (e *capabilityDeniedError) Is(target error) bool {
	return target == forge.ErrPermissionDenied
}

// gated runs call unless the capability is known to be denied for the repo.
func (s *Syncer) gated(repo repoInfo, c capability, call func() error) error {
	if s.capabilityDenied(repo.repo.ID, c, time.Now()) {
		return &capabilityDeniedError{cap: c}
	}
	err := call()
	if err == nil {
		s.clearCapabilityDenied(repo, c)
		return nil
	}
	if forge.IsPermissionDenied(err) {
		s.recordCapabilityDenied(repo, c, err, time.Now())
		return &capabilityDeniedError{cap: c, err: err}
	}
	return err
}
