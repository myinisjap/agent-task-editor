package forge

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// ErrRepoNotFound marks an error that means the repository itself is missing
// (or invisible to the token), as opposed to a single PR/branch not found.
var ErrRepoNotFound = errors.New("forge: repository not found")

// APIError is implemented by forge clients' HTTP error types so callers can
// classify a failure without importing the client package.
type APIError interface {
	error
	HTTPStatus() int
	// RateLimited reports whether the response was a rate-limit rejection.
	RateLimited() bool
	// RetryAt is when the rate limit resets; zero if unknown.
	RetryAt() time.Time
}

// ErrPermissionDenied marks an error that means the token lacks permission
// for one capability (reviews, checks, ...), not for the whole repo.
var ErrPermissionDenied = errors.New("forge: token lacks permission for this call")

// PermissionHinter is implemented by errors that know which permission is missing.
type PermissionHinter interface{ MissingPermission() string }

// IsPermissionDenied reports whether err is a non-rate-limit 403 or wraps
// ErrPermissionDenied. A 401 (bad token) is not a permission denial.
func IsPermissionDenied(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, ErrPermissionDenied) {
		return true
	}
	var ae APIError
	return errors.As(err, &ae) && ae.HTTPStatus() == http.StatusForbidden && !ae.RateLimited()
}

// RepoWideKind names a class of error that affects every task in a repo.
type RepoWideKind string

const (
	RepoWideAuth        RepoWideKind = "auth"
	RepoWideRateLimit   RepoWideKind = "rate_limit"
	RepoWideNotFound    RepoWideKind = "repo_not_found"
	RepoWideUnreachable RepoWideKind = "unreachable"
)

// ClassifyRepoWide returns the repo-wide kind of err (and, for rate limits,
// the reset time if known), or "" when the error concerns a single task only.
func ClassifyRepoWide(err error) (RepoWideKind, time.Time) {
	if err == nil || errors.Is(err, context.Canceled) {
		return "", time.Time{}
	}
	// A capability-scoped denial never stops the repo, even if it leaks out.
	if errors.Is(err, ErrPermissionDenied) {
		return "", time.Time{}
	}
	if errors.Is(err, ErrRepoNotFound) {
		return RepoWideNotFound, time.Time{}
	}
	var ae APIError
	if errors.As(err, &ae) {
		switch st := ae.HTTPStatus(); {
		case ae.RateLimited() || st == http.StatusTooManyRequests:
			return RepoWideRateLimit, ae.RetryAt()
		case st == http.StatusUnauthorized || st == http.StatusForbidden:
			return RepoWideAuth, time.Time{}
		case st == http.StatusBadGateway || st == http.StatusServiceUnavailable || st == http.StatusGatewayTimeout:
			return RepoWideUnreachable, time.Time{}
		}
		return "", time.Time{}
	}
	var ue *url.Error
	var ne net.Error
	if errors.As(err, &ue) || errors.As(err, &ne) {
		return RepoWideUnreachable, time.Time{}
	}
	return "", time.Time{}
}

// RateLimitInfo inspects a non-2xx response and reports whether it is a rate
// limit rejection and, if the headers say so, when the limit resets.
func RateLimitInfo(status int, h http.Header, body []byte, now time.Time) (bool, time.Time) {
	var retryAt time.Time
	limited := status == http.StatusTooManyRequests
	if v := h.Get("Retry-After"); v != "" {
		if n, err := strconv.Atoi(strings.TrimSpace(v)); err == nil && n >= 0 {
			retryAt = now.Add(time.Duration(n) * time.Second)
			if status == http.StatusForbidden || status == http.StatusTooManyRequests {
				limited = true
			}
		}
	}
	if h.Get("X-RateLimit-Remaining") == "0" && (status == http.StatusForbidden || status == http.StatusTooManyRequests) {
		limited = true
		if retryAt.IsZero() {
			if n, err := strconv.ParseInt(strings.TrimSpace(h.Get("X-RateLimit-Reset")), 10, 64); err == nil && n > 0 {
				retryAt = time.Unix(n, 0)
			}
		}
	}
	if !limited && status == http.StatusForbidden && strings.Contains(strings.ToLower(string(body)), "rate limit") {
		limited = true
	}
	return limited, retryAt
}
