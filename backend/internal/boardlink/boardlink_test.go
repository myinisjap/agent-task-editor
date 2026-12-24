package boardlink

import "testing"

func TestTaskURL(t *testing.T) {
	const want = "https://x/tasks/tasks/ID"
	for _, base := range []string{"https://x", "https://x/", "https://x/tasks", "https://x/tasks/", "  https://x/  "} {
		if got := TaskURL(base, "ID"); got != want {
			t.Errorf("TaskURL(%q) = %q, want %q", base, got, want)
		}
	}
	if got := TaskURL("https://x/ate", "ID"); got != "https://x/ate/tasks/tasks/ID" {
		t.Errorf("sub-path: %q", got)
	}
	for _, base := range []string{"", "   ", "/"} {
		if got := TaskURL(base, "ID"); got != "" {
			t.Errorf("TaskURL(%q) = %q, want empty", base, got)
		}
	}
	if TaskURL("https://x", "") != "" {
		t.Error("empty task id should give empty link")
	}
	if got := TaskURL("https://x", "a/b"); got != "https://x/tasks/tasks/a%2Fb" {
		t.Errorf("escape: %q", got)
	}
}

func TestBoardURL(t *testing.T) {
	if got := BoardURL("https://x/tasks/"); got != "https://x/tasks/board" {
		t.Errorf("got %q", got)
	}
	if BoardURL(" ") != "" {
		t.Error("empty base")
	}
}
