package ghsync

import (
	"math/rand"
	"time"
)

// maxBackoffShift caps how many times the base interval is doubled
// (2^maxBackoffShift), so a repo that's been failing for a long time doesn't
// compute an ever-growing exponent — the delay itself is separately capped
// at maxBackoffDelay below, but this keeps the shift computation itself
// bounded regardless of how large failures grows.
const maxBackoffShift = 10

// maxBackoffDelay is the longest a repo's effective poll interval can
// lengthen to under consecutive forge-call failures, regardless of how many
// consecutive failures have been recorded.
const maxBackoffDelay = 15 * time.Minute

// repoBackoff tracks a single repo's consecutive forge-call failure state.
// Purely in-memory / best-effort: this is transient operational state (not
// worth a schema change), and resets on process restart.
type repoBackoff struct {
	failures  int
	nextTryAt time.Time
}

// backoffActive reports whether repoID is currently within its backoff
// window (i.e. should be skipped this sweep). Safe to call on a nil
// s.backoff map (every ghsync test builds Syncer literals directly,
// bypassing New).
func (s *Syncer) backoffActive(repoID string, now time.Time) bool {
	s.backoffMu.Lock()
	defer s.backoffMu.Unlock()
	if s.backoff == nil {
		return false
	}
	b, ok := s.backoff[repoID]
	if !ok {
		return false
	}
	return now.Before(b.nextTryAt)
}

// backoffStatus returns repoID's current consecutive-failure count and how
// long remains until its backoff window ends (0 if not currently backed
// off), for logging.
func (s *Syncer) backoffStatus(repoID string, now time.Time) (failures int, remaining time.Duration) {
	s.backoffMu.Lock()
	defer s.backoffMu.Unlock()
	if s.backoff == nil {
		return 0, 0
	}
	b, ok := s.backoff[repoID]
	if !ok {
		return 0, 0
	}
	remaining = b.nextTryAt.Sub(now)
	if remaining < 0 {
		remaining = 0
	}
	return b.failures, remaining
}

// backoffDelay computes the wait after `failures` consecutive failures:
// s.interval * 2^min(failures-1, maxBackoffShift), capped at maxBackoffDelay,
// plus up to +/-10% jitter so many repos failing together (e.g. a shared rate
// limit) don't re-synchronise into a thundering herd once the window ends.
func (s *Syncer) backoffDelay(failures int) time.Duration {
	shift := failures - 1
	if shift < 0 {
		shift = 0
	}
	if shift > maxBackoffShift {
		shift = maxBackoffShift
	}
	delay := s.interval * time.Duration(int64(1)<<uint(shift))
	if delay > maxBackoffDelay || delay <= 0 {
		delay = maxBackoffDelay
	}
	jitterRange := float64(delay) * 0.1
	jitter := time.Duration(jitterRange*2*rand.Float64() - jitterRange)
	delay += jitter
	if delay < 0 {
		delay = 0
	}
	return delay
}

// maxRetryAtHorizon caps how far in the future a forge-supplied reset time
// (Retry-After / X-RateLimit-Reset) is trusted, as a sanity bound.
const maxRetryAtHorizon = time.Hour

// recordForgeFailure records a repo-level forge failure (see
// recordRepoFailure) with no forge-supplied reset time.
//
// At most one failure should be recorded per repo per sweep — sweep records
// one result per repo after visiting its tasks, since a repo with many
// eligible tasks would otherwise hit the backoff cap from a single bad sweep.
func (s *Syncer) recordForgeFailure(repoID string, now time.Time) {
	s.recordRepoFailure(repoID, now, time.Time{})
}

// recordRepoFailure lengthens repoID's effective poll interval. The next
// attempt is at max(now+delay, retryAt), with retryAt clamped to at most
// now+maxRetryAtHorizon.
func (s *Syncer) recordRepoFailure(repoID string, now, retryAt time.Time) {
	if s.interval <= 0 {
		return // avoid a zero/negative base interval producing a zero delay
	}
	s.backoffMu.Lock()
	defer s.backoffMu.Unlock()
	if s.backoff == nil {
		s.backoff = map[string]*repoBackoff{}
	}
	bumpBackoff(s, s.backoff, repoID, now, retryAt)
}

func bumpBackoff(s *Syncer, m map[string]*repoBackoff, id string, now, retryAt time.Time) {
	b, ok := m[id]
	if !ok {
		b = &repoBackoff{}
		m[id] = b
	}
	b.failures++
	next := now.Add(s.backoffDelay(b.failures))
	if !retryAt.IsZero() {
		if limit := now.Add(maxRetryAtHorizon); retryAt.After(limit) {
			retryAt = limit
		}
		if retryAt.After(next) {
			next = retryAt
		}
	}
	b.nextTryAt = next
}

// taskBackoffActive reports whether taskID is within its own back-off wait.
func (s *Syncer) taskBackoffActive(taskID string, now time.Time) bool {
	s.backoffMu.Lock()
	defer s.backoffMu.Unlock()
	b, ok := s.taskBackoff[taskID]
	return ok && now.Before(b.nextTryAt)
}

// taskBackoffStatus returns taskID's consecutive-failure count and the time
// remaining in its wait (0 if none).
func (s *Syncer) taskBackoffStatus(taskID string, now time.Time) (int, time.Duration) {
	s.backoffMu.Lock()
	defer s.backoffMu.Unlock()
	b, ok := s.taskBackoff[taskID]
	if !ok {
		return 0, 0
	}
	rem := b.nextTryAt.Sub(now)
	if rem < 0 {
		rem = 0
	}
	return b.failures, rem
}

// recordTaskFailure grows taskID's own wait (same formula as the repo's).
func (s *Syncer) recordTaskFailure(taskID string, now time.Time) {
	if s.interval <= 0 {
		return
	}
	s.backoffMu.Lock()
	defer s.backoffMu.Unlock()
	if s.taskBackoff == nil {
		s.taskBackoff = map[string]*repoBackoff{}
	}
	bumpBackoff(s, s.taskBackoff, taskID, now, time.Time{})
}

// clearTaskBackoff forgets taskID's failures (on success).
func (s *Syncer) clearTaskBackoff(taskID string) {
	s.backoffMu.Lock()
	defer s.backoffMu.Unlock()
	delete(s.taskBackoff, taskID)
}

// pruneTaskBackoff drops entries for tasks no longer eligible (merged,
// archived, deleted) so the map cannot leak.
func (s *Syncer) pruneTaskBackoff(eligible map[string]bool) {
	s.backoffMu.Lock()
	defer s.backoffMu.Unlock()
	for id := range s.taskBackoff {
		if !eligible[id] {
			delete(s.taskBackoff, id)
		}
	}
}

// recordForgeSuccess clears repoID's backoff state entirely (full reset), so
// a repo that recovers goes straight back to the normal poll interval rather
// than ramping back down gradually.
func (s *Syncer) recordForgeSuccess(repoID string) {
	s.backoffMu.Lock()
	defer s.backoffMu.Unlock()
	if s.backoff == nil {
		return
	}
	delete(s.backoff, repoID)
}
