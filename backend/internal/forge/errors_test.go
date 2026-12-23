package forge

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"testing"
	"time"
)

type fakeAPIErr struct {
	status  int
	limited bool
	at      time.Time
}

func (e fakeAPIErr) Error() string      { return fmt.Sprintf("http %d", e.status) }
func (e fakeAPIErr) HTTPStatus() int    { return e.status }
func (e fakeAPIErr) RateLimited() bool  { return e.limited }
func (e fakeAPIErr) RetryAt() time.Time { return e.at }

func TestClassifyRepoWide(t *testing.T) {
	at := time.Now().Add(time.Minute)
	cases := []struct {
		name string
		err  error
		kind RepoWideKind
	}{
		{"nil", nil, ""},
		{"plain", errors.New("boom"), ""},
		{"canceled", context.Canceled, ""},
		{"not found", fmt.Errorf("x: %w", ErrRepoNotFound), RepoWideNotFound},
		{"429", fakeAPIErr{status: 429}, RepoWideRateLimit},
		{"403 limited", fakeAPIErr{status: 403, limited: true, at: at}, RepoWideRateLimit},
		{"401", fakeAPIErr{status: 401}, RepoWideAuth},
		{"403", fakeAPIErr{status: 403}, RepoWideAuth},
		{"503", fakeAPIErr{status: 503}, RepoWideUnreachable},
		{"404 pr", fakeAPIErr{status: 404}, ""},
		{"422", fakeAPIErr{status: 422}, ""},
		{"500", fakeAPIErr{status: 500}, ""},
		{"transport", fmt.Errorf("w: %w", &url.Error{Op: "Get", URL: "http://x", Err: errors.New("refused")}), RepoWideUnreachable},
	}
	for _, c := range cases {
		got, _ := ClassifyRepoWide(c.err)
		if got != c.kind {
			t.Errorf("%s: got %q want %q", c.name, got, c.kind)
		}
	}
	if _, ra := ClassifyRepoWide(fakeAPIErr{status: 403, limited: true, at: at}); !ra.Equal(at) {
		t.Errorf("retryAt not propagated")
	}
}

func TestRateLimitInfo(t *testing.T) {
	now := time.Unix(1000, 0)
	h := http.Header{}
	h.Set("Retry-After", "30")
	if l, at := RateLimitInfo(429, h, nil, now); !l || !at.Equal(now.Add(30*time.Second)) {
		t.Errorf("retry-after: %v %v", l, at)
	}
	h = http.Header{}
	h.Set("X-RateLimit-Remaining", "0")
	h.Set("X-RateLimit-Reset", "2000")
	if l, at := RateLimitInfo(403, h, nil, now); !l || at.Unix() != 2000 {
		t.Errorf("reset: %v %v", l, at)
	}
	if l, _ := RateLimitInfo(403, http.Header{}, []byte("You have exceeded a secondary rate limit"), now); !l {
		t.Errorf("secondary")
	}
	if l, _ := RateLimitInfo(403, http.Header{}, []byte("forbidden"), now); l {
		t.Errorf("plain 403 must not be rate limited")
	}
}

type permErr struct {
	st      int
	limited bool
}

func (e permErr) Error() string      { return "x" }
func (e permErr) HTTPStatus() int    { return e.st }
func (e permErr) RateLimited() bool  { return e.limited }
func (e permErr) RetryAt() time.Time { return time.Time{} }

func TestIsPermissionDenied(t *testing.T) {
	if !IsPermissionDenied(permErr{st: 403}) {
		t.Error("plain 403")
	}
	if IsPermissionDenied(permErr{st: 403, limited: true}) {
		t.Error("rate-limited 403")
	}
	if IsPermissionDenied(permErr{st: 401}) {
		t.Error("401")
	}
	w := fmt.Errorf("x: %w", ErrPermissionDenied)
	if !IsPermissionDenied(w) {
		t.Error("sentinel")
	}
	if k, _ := ClassifyRepoWide(fmt.Errorf("%w: %w", ErrPermissionDenied, permErr{st: 403})); k != "" {
		t.Errorf("sentinel-wrapped 403 classified %q", k)
	}
	if k, _ := ClassifyRepoWide(permErr{st: 403}); k != RepoWideAuth {
		t.Errorf("raw 403 = %q", k)
	}
}
