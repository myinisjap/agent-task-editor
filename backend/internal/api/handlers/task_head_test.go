package handlers_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/myinisjap/agent-task-editor/backend/internal/storage/gen"
)

func gitIn(t *testing.T, dir string, args ...string) string {
	t.Helper()
	out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput()
	if err != nil {
		t.Fatalf("git %s: %v: %s", strings.Join(args, " "), err, out)
	}
	return strings.TrimSpace(string(out))
}

// headTask creates a review-label task whose branch feature/x has one commit
// on top of main in a real repo.
func headTask(t *testing.T) (http.Handler, *gen.Queries, string, string, string) {
	t.Helper()
	r, q, wfID, _ := setupTaskRouter(t)
	ctx := context.Background()
	repoDir := t.TempDir()
	initGitRepo(t, repoDir)
	repoID := uuid.NewString()
	if _, err := q.CreateRepo(ctx, gen.CreateRepoParams{ID: repoID, Name: "g", Path: repoDir, WorkflowID: &wfID}); err != nil {
		t.Fatal(err)
	}
	gitIn(t, repoDir, "branch", "feature/x")
	gitIn(t, repoDir, "checkout", "-q", "feature/x")
	if err := os.WriteFile(repoDir+"/a.txt", []byte("a\n"), 0644); err != nil {
		t.Fatal(err)
	}
	gitIn(t, repoDir, "add", "-A")
	gitIn(t, repoDir, "commit", "-m", "a")
	gitIn(t, repoDir, "checkout", "-q", "main")
	id := uuid.NewString()
	if _, err := q.CreateTask(ctx, gen.CreateTaskParams{ID: id, Title: "T", WorkflowID: wfID, RepoID: repoID, Label: "review"}); err != nil {
		t.Fatal(err)
	}
	if err := q.SetTaskWorktree(ctx, gen.SetTaskWorktreeParams{Branch: "feature/x", WorktreePath: "", BaseRef: "main", ID: id}); err != nil {
		t.Fatal(err)
	}
	return r, q, id, repoDir, gitIn(t, repoDir, "rev-parse", "feature/x")
}

func getJSON(t *testing.T, r http.Handler, path string) (int, map[string]any) {
	t.Helper()
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil))
	var m map[string]any
	_ = json.Unmarshal(w.Body.Bytes(), &m)
	return w.Code, m
}

func TestTasks_Diff_ReturnsHead(t *testing.T) {
	r, _, id, _, head := headTask(t)
	code, m := getJSON(t, r, "/tasks/"+id+"/diff")
	if code != 200 || m["head_sha"] != head || !strings.Contains(m["diff"].(string), "a.txt") {
		t.Fatalf("got %d %v", code, m)
	}
}

func TestTasks_Diff_BranchGone_410(t *testing.T) {
	r, _, id, repoDir, _ := headTask(t)
	gitIn(t, repoDir, "branch", "-D", "feature/x")
	code, m := getJSON(t, r, "/tasks/"+id+"/diff")
	if code != http.StatusGone || m["code"] != "branch_gone" {
		t.Fatalf("got %d %v", code, m)
	}
}

func TestTasks_DiffHead(t *testing.T) {
	r, _, id, repoDir, head := headTask(t)
	code, m := getJSON(t, r, "/tasks/"+id+"/diff/head")
	if code != 200 || m["head_sha"] != head || m["branch_gone"] != false {
		t.Fatalf("got %d %v", code, m)
	}
	gitIn(t, repoDir, "branch", "-D", "feature/x")
	code, m = getJSON(t, r, "/tasks/"+id+"/diff/head")
	if code != 200 || m["branch_gone"] != true {
		t.Fatalf("gone: got %d %v", code, m)
	}
}

func approveWith(t *testing.T, r http.Handler, id, head string) (int, map[string]any) {
	t.Helper()
	w := postStaleJSON(t, r, "/tasks/"+id+"/approve", map[string]string{"expected_head": head})
	var m map[string]any
	_ = json.Unmarshal(w.Body.Bytes(), &m)
	return w.Code, m
}

func labelOf(t *testing.T, q *gen.Queries, id string) string {
	t.Helper()
	got, err := q.GetTask(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	return got.Label
}

func TestTasks_Approve_ExpectedHead_Match_OK(t *testing.T) {
	r, q, id, _, head := headTask(t)
	if code, m := approveWith(t, r, id, head); code != 200 {
		t.Fatalf("got %d %v", code, m)
	}
	if labelOf(t, q, id) != "done" {
		t.Errorf("not approved")
	}
}

func TestTasks_Approve_ExpectedHead_Moved_409(t *testing.T) {
	r, q, id, repoDir, head := headTask(t)
	gitIn(t, repoDir, "checkout", "-q", "feature/x")
	gitIn(t, repoDir, "commit", "--allow-empty", "-m", "more")
	gitIn(t, repoDir, "checkout", "-q", "main")
	code, m := approveWith(t, r, id, head)
	if code != 409 || m["code"] != "head_moved" || m["expected_head"] != head || m["current_head"] == head {
		t.Fatalf("got %d %v", code, m)
	}
	if labelOf(t, q, id) != "review" {
		t.Errorf("label changed")
	}
}

func TestTasks_Approve_NoExpectedHead_OK(t *testing.T) {
	r, q, id, repoDir, _ := headTask(t)
	gitIn(t, repoDir, "checkout", "-q", "feature/x")
	gitIn(t, repoDir, "commit", "--allow-empty", "-m", "more")
	gitIn(t, repoDir, "checkout", "-q", "main")
	if w := postStaleJSON(t, r, "/tasks/"+id+"/approve", map[string]string{}); w.Code != 200 {
		t.Fatalf("got %d %s", w.Code, w.Body)
	}
	if labelOf(t, q, id) != "done" {
		t.Errorf("not approved")
	}
}

func TestTasks_Approve_ExpectedHead_BranchGone_409(t *testing.T) {
	r, q, id, repoDir, head := headTask(t)
	gitIn(t, repoDir, "branch", "-D", "feature/x")
	code, m := approveWith(t, r, id, head)
	if code != 409 || m["code"] != "branch_gone" {
		t.Fatalf("got %d %v", code, m)
	}
	if labelOf(t, q, id) != "review" {
		t.Errorf("label changed")
	}
}

func TestTasks_Approve_ExpectedHead_NoBranch_OK(t *testing.T) {
	r, q, wfID, repoID := setupTaskRouter(t)
	id := uuid.NewString()
	if _, err := q.CreateTask(context.Background(), gen.CreateTaskParams{ID: id, Title: "T", WorkflowID: wfID, RepoID: repoID, Label: "review"}); err != nil {
		t.Fatal(err)
	}
	if code, m := approveWith(t, r, id, "abc1234"); code != 200 {
		t.Fatalf("got %d %v", code, m)
	}
}
