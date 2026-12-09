package handlers_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"sync/atomic"
	"testing"
)

func strp(s string) *string { return &s }

// initGit makes the fixture repo a real git repo with one commit, so the
// synchronous default-branch / overwrite checks have something to read.
func (f *approveFixture) initGit(t *testing.T) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not available")
	}
	repo, err := f.q.GetRepo(context.Background(), f.repoID)
	if err != nil {
		t.Fatal(err)
	}
	run := func(args ...string) {
		c := exec.Command("git", append([]string{"-C", repo.Path}, args...)...)
		c.Env = append(os.Environ(), "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@t", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@t")
		if out, err := c.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	run("init")
	_ = os.WriteFile(repo.Path+"/README.txt", []byte("x"), 0o644)
	_ = os.WriteFile(repo.Path+"/notes", []byte("x"), 0o644)
	run("add", ".")
	run("commit", "-m", "init")
}

func (f *approveFixture) getView(t *testing.T) map[string]any {
	t.Helper()
	req := httptest.NewRequest("GET", "/tasks/"+f.taskID+"/design", nil)
	rec := httptest.NewRecorder()
	f.r.ServeHTTP(rec, req)
	var v map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &v); err != nil {
		t.Fatalf("%v %s", err, rec.Body)
	}
	return v
}

func (f *approveFixture) approval(t *testing.T) map[string]any {
	t.Helper()
	ap, _ := f.getView(t)["approval"].(map[string]any)
	if ap == nil {
		t.Fatal("no approval")
	}
	return ap
}

func TestApproveDesign_SaveHappyPath(t *testing.T) {
	f := newApproveFixture(t)
	f.initGit(t)
	var calls atomic.Int32
	f.h.SetDesignSaveFn(func(ctx context.Context, taskID, approvalID string) (string, error) {
		calls.Add(1)
		return "https://github.com/o/r/pull/9", nil
	})
	if v := f.getView(t); v["save_default_path"] != "docs" && v["save_default_path"] != "docs/" {
		t.Fatalf("save_default_path %v", v["save_default_path"])
	}
	body := `{"revision":1,"save":{"enabled":true,"mode":"own_pr"}}`
	w := f.approve(body)
	if w.Code != 201 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	var ap map[string]any
	_ = json.Unmarshal(w.Body.Bytes(), &ap)
	if ap["save_status"] != "pending" || ap["save_to_repo"] != true || ap["save_path"] != "docs" {
		t.Fatalf("%v", ap)
	}
	f.h.WaitDesignSave()
	got := f.approval(t)
	if got["save_status"] != "pr_open" || got["save_pr_url"] != "https://github.com/o/r/pull/9" {
		t.Fatalf("%v", got)
	}
	// Idempotent replay must not start a second save.
	if w := f.approve(body); w.Code != 200 {
		t.Fatalf("replay %d", w.Code)
	}
	f.h.WaitDesignSave()
	if calls.Load() != 1 {
		t.Fatalf("calls=%d", calls.Load())
	}
	// Retry on an open PR conflicts.
	if w := f.post("/tasks/"+f.taskID+"/design/save", ""); w.Code != 409 {
		t.Fatalf("retry on pr_open: %d %s", w.Code, w.Body)
	}
}

func TestApproveDesign_SaveFailureRedactsAndRetries(t *testing.T) {
	f := newApproveFixture(t)
	f.initGit(t)
	var calls atomic.Int32
	f.h.SetDesignSaveFn(func(ctx context.Context, taskID, approvalID string) (string, error) {
		if calls.Add(1) == 1 {
			return "", errors.New("push https://user:tok@github.com/o/r.git rejected")
		}
		return "https://github.com/o/r/pull/3", nil
	})
	if w := f.approve(`{"revision":1,"save":{"enabled":true,"path":"design/x/"}}`); w.Code != 201 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	f.h.WaitDesignSave()
	got := f.approval(t)
	if got["save_status"] != "failed" || strings.Contains(got["save_error"].(string), "tok") || got["save_path"] != "design/x" {
		t.Fatalf("%v", got)
	}
	if w := f.post("/tasks/"+f.taskID+"/design/save", `{"path":"../bad"}`); w.Code != 400 {
		t.Fatalf("bad retry path: %d", w.Code)
	}
	if w := f.post("/tasks/"+f.taskID+"/design/save", ""); w.Code != 202 {
		t.Fatalf("retry: %d %s", w.Code, w.Body)
	}
	f.h.WaitDesignSave()
	if got := f.approval(t); got["save_status"] != "pr_open" || got["save_error"] != "" {
		t.Fatalf("%v", got)
	}
}

func TestRetryDesignSave_EnablesAndErrors(t *testing.T) {
	f := newApproveFixture(t)
	f.initGit(t)
	f.h.SetDesignSaveFn(func(ctx context.Context, taskID, approvalID string) (string, error) {
		return "https://github.com/o/r/pull/1", nil
	})
	if w := f.post("/tasks/"+f.taskID+"/design/save", ""); w.Code != 404 {
		t.Fatalf("no approval: %d", w.Code)
	}
	if w := f.approve(`{"revision":1}`); w.Code != 201 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	if got := f.approval(t); got["save_to_repo"] != false || got["save_status"] != "none" {
		t.Fatalf("%v", got)
	}
	// Overwriting a non-design file is rejected.
	if w := f.post("/tasks/"+f.taskID+"/design/save", `{"path":"notes"}`); w.Code != 400 {
		t.Fatalf("dir is file: %d %s", w.Code, w.Body)
	}
	if w := f.post("/tasks/"+f.taskID+"/design/save", `{"path":"docs/designs/d"}`); w.Code != 202 {
		t.Fatalf("enable: %d %s", w.Code, w.Body)
	}
	f.h.WaitDesignSave()
	if got := f.approval(t); got["save_to_repo"] != true || got["save_status"] != "pr_open" || got["save_path"] != "docs/designs/d" {
		t.Fatalf("%v", got)
	}
}

func TestApproveDesign_SaveNoRemote(t *testing.T) {
	f := newApproveFixture(t)
	if _, err := f.sql.Exec(`UPDATE repos SET remote_url = NULL WHERE id = ?`, f.repoID); err != nil {
		t.Fatal(err)
	}
	if w := f.approve(`{"revision":1,"save":{"enabled":true}}`); w.Code != 400 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	if len(f.designTasks(t)) != 0 {
		t.Fatal("mutated")
	}
}

func TestApproveDesign_SaveFirstTask(t *testing.T) {
	f := newApproveFixture(t)
	f.initGit(t)
	var calls atomic.Int32
	f.h.SetDesignSaveFn(func(ctx context.Context, taskID, approvalID string) (string, error) {
		calls.Add(1)
		return "", nil
	})
	w := f.approve(`{"revision":1,"save":{"enabled":true,"mode":"first_task","path":"design/x"}}`)
	if w.Code != 201 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	f.h.WaitDesignSave()
	got := f.approval(t)
	if got["save_status"] != "waiting_task" || got["save_path"] != "design/x" || got["save_to_repo"] != true {
		t.Fatalf("%v", got)
	}
	if calls.Load() != 0 {
		t.Fatalf("background save ran %d times", calls.Load())
	}
	// Retry while waiting conflicts.
	if w := f.post("/tasks/"+f.taskID+"/design/save", ""); w.Code != 409 {
		t.Fatalf("retry on waiting_task: %d %s", w.Code, w.Body)
	}
}

func TestApproveDesign_SaveFirstTaskNeedsOneRepo(t *testing.T) {
	f := newApproveFixture(t)
	f.initGit(t)
	w := f.approve(`{"revision":1,"tasks":[{"ordinal":1,"repo_id":"nope"}],"save":{"enabled":true,"mode":"first_task"}}`)
	if w.Code != 400 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
}
