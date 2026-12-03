package providers

import (
	"os"
	"strings"
	"testing"

	"github.com/myinisjap/agent-task-editor/backend/internal/agent"
)

func fixtureLines(t *testing.T, name string) []string {
	t.Helper()
	b, err := os.ReadFile("testdata/" + name)
	if err != nil {
		t.Fatal(err)
	}
	return strings.Split(strings.TrimSpace(string(b)), "\n")
}

func TestClassifyQwenJSON_RetryRateLimit(t *testing.T) {
	lines := fixtureLines(t, "qwen_retry_429.ndjson")
	if ev := classifyQwenJSON(lines[0]); ev.RateLimitRetry {
		t.Error("init must not be a rate-limit retry")
	}
	ev := classifyQwenJSON(lines[1])
	if !ev.RateLimitRetry || ev.Class != agent.ClassRateLimit {
		t.Fatalf("got RateLimitRetry=%v Class=%v", ev.RateLimitRetry, ev.Class)
	}
}

func TestClassifyQwenJSON_BareRetryNotRateLimit(t *testing.T) {
	ev := classifyQwenJSON(fixtureLines(t, "qwen_retry_bare.ndjson")[1])
	if ev.RateLimitRetry || ev.Class != agent.ClassNone {
		t.Fatalf("bare retry flagged: %+v", ev)
	}
}

func TestClassifyQwenJSON_ErrorResult(t *testing.T) {
	ev := classifyQwenJSON(fixtureLines(t, "qwen_error_result.ndjson")[0])
	if !ev.IsResult || ev.Class != agent.ClassTransient || ev.Outcome != "failure" {
		t.Fatalf("got IsResult=%v Class=%v Outcome=%q", ev.IsResult, ev.Class, ev.Outcome)
	}
}

func TestClassifyQwenErrorText(t *testing.T) {
	cases := []struct {
		in   string
		want agent.Classification
	}{
		{"[API Error: Connection error. (cause: fetch failed)]", agent.ClassTransient},
		{"fetch failed", agent.ClassTransient},
		{"[API Error: 429 Too Many Requests]", agent.ClassRateLimit},
		{"[API Error: 401 Incorrect API key provided]", agent.ClassAuth},
		{"something else", agent.ClassNone},
	}
	for _, c := range cases {
		if got := classifyQwenErrorText(c.in); got != c.want {
			t.Errorf("%q: got %v want %v", c.in, got, c.want)
		}
	}
}

func TestIsResumeErrorLine_QwenSavedSession(t *testing.T) {
	if !isResumeErrorLine("No saved session found with ID abc. Run `qwen --resume` to choose") {
		t.Error("want match")
	}
}
