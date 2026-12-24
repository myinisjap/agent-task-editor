package providers

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func fakeAgy(t *testing.T, body string) (bin, log string) {
	t.Helper()
	dir := t.TempDir()
	log = filepath.Join(dir, "log")
	bin = filepath.Join(dir, "agy")
	script := "#!/bin/sh\necho \"$* auto=$AGY_CLI_DISABLE_AUTO_UPDATE\" >> " + log + "\n" + body + "\n"
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	InvalidateAntigravityLoginStatus()
	t.Cleanup(InvalidateAntigravityLoginStatus)
	return
}

func TestAntigravityLoginStatus(t *testing.T) {
	old := antigravityLoginStatusTimeout
	antigravityLoginStatusTimeout = 300 * time.Millisecond
	defer func() { antigravityLoginStatusTimeout = old }()

	cases := []struct {
		name, body string
		want       AntigravityLoginState
	}{
		{"signed in", "exit 0", AgyStatusSignedIn},
		{"signed out", `echo "not signed in"; exit 1`, AgyStatusSignedOut},
		{"old version", `echo "error: unknown command \"login\"" >&2; exit 2`, AgyStatusUnknown},
		{"hang", "sleep 30", AgyStatusUnknown},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			bin, log := fakeAgy(t, tc.body)
			start := time.Now()
			if got := AntigravityLoginStatus(context.Background(), bin); got != tc.want {
				t.Fatalf("got %v want %v", got, tc.want)
			}
			if time.Since(start) > 2*time.Second {
				t.Fatalf("too slow: %v", time.Since(start))
			}
			b, _ := os.ReadFile(log)
			if !strings.Contains(string(b), "login --status auto=true") {
				t.Fatalf("unexpected invocation: %q", b)
			}
		})
	}
}

func TestAntigravityLoginStatusCache(t *testing.T) {
	bin, log := fakeAgy(t, "exit 0")
	runs := func() int {
		b, _ := os.ReadFile(log)
		return strings.Count(string(b), "\n")
	}
	AntigravityLoginStatus(context.Background(), bin)
	AntigravityLoginStatus(context.Background(), bin)
	if runs() != 1 {
		t.Fatalf("expected cached, runs=%d", runs())
	}
	InvalidateAntigravityLoginStatus()
	AntigravityLoginStatus(context.Background(), bin)
	if runs() != 2 {
		t.Fatalf("expected rerun, runs=%d", runs())
	}
}
