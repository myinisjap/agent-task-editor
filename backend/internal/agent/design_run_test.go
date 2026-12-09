package agent

import (
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/myinisjap/agent-task-editor/backend/internal/design"
	"github.com/myinisjap/agent-task-editor/backend/internal/storage"
	"github.com/myinisjap/agent-task-editor/backend/internal/storage/gen"
	"github.com/myinisjap/agent-task-editor/backend/internal/workflow"
)

type designFixture struct {
	q                 *gen.Queries
	db                *storage.DB
	repo              string
	repoID            string
	designWF, buildWF string
}

func newDesignFixture(t *testing.T) *designFixture {
	t.Helper()
	f, err := os.CreateTemp("", "design-run-*.db")
	if err != nil {
		t.Fatal(err)
	}
	_ = f.Close()
	t.Cleanup(func() { _ = os.Remove(f.Name()) })
	db, err := storage.Open(f.Name())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	ctx := context.Background()
	q := gen.New(db.SQL())
	fx := &designFixture{q: q, db: db, repo: initRepo(t), repoID: uuid.NewString()}
	mk := func(name string) string {
		id := uuid.NewString()
		if _, err := q.CreateWorkflow(ctx, gen.CreateWorkflowParams{ID: id, Name: name}); err != nil {
			t.Fatal(err)
		}
		for i, l := range []string{"ready", "next"} {
			if _, err := q.CreateWorkflowLabel(ctx, gen.CreateWorkflowLabelParams{ID: uuid.NewString(), WorkflowID: id, Name: l, Color: "#000000", SortOrder: int64(i)}); err != nil {
				t.Fatal(err)
			}
		}
		p := "success"
		if _, err := q.CreateWorkflowTransition(ctx, gen.CreateWorkflowTransitionParams{ID: uuid.NewString(), WorkflowID: id, FromLabel: "ready", ToLabel: "next", TriggerType: "agent", Path: &p}); err != nil {
			t.Fatal(err)
		}
		return id
	}
	fx.designWF = mk("design-wf")
	fx.buildWF = mk("build-wf")
	if _, err := q.UpdateWorkflowDesignSettings(ctx, gen.UpdateWorkflowDesignSettingsParams{Kind: workflow.KindDesign, DesignSavePath: workflow.DefaultDesignSavePath, ID: fx.designWF}); err != nil {
		t.Fatal(err)
	}
	if _, err := q.CreateRepo(ctx, gen.CreateRepoParams{ID: fx.repoID, Name: "main-repo", Path: fx.repo, WorkflowID: &fx.buildWF}); err != nil {
		t.Fatal(err)
	}
	return fx
}

func (fx *designFixture) task(t *testing.T, wf string) gen.Task {
	t.Helper()
	tk, err := fx.q.CreateTask(context.Background(), gen.CreateTaskParams{ID: uuid.NewString(), Title: "t", WorkflowID: wf, RepoID: fx.repoID, Label: "ready", Attachments: "[]"})
	if err != nil {
		t.Fatal(err)
	}
	return tk
}

func (fx *designFixture) revision(t *testing.T, taskID string, files map[string]string) {
	t.Helper()
	ctx := context.Background()
	rev, err := fx.q.CreateDesignRevision(ctx, gen.CreateDesignRevisionParams{ID: uuid.NewString(), TaskID: taskID, Number: 1, BaseSha: "x", CreatedAt: time.Now().UTC().Format(time.RFC3339)})
	if err != nil {
		t.Fatal(err)
	}
	for p, c := range files {
		if err := fx.q.CreateDesignArtifact(ctx, gen.CreateDesignArtifactParams{ID: uuid.NewString(), RevisionID: rev.ID, Path: p, Kind: "markdown", Content: []byte(c), Size: int64(len(c)), Sha256: "s"}); err != nil {
			t.Fatal(err)
		}
	}
}

func TestIsDesignWorkflow(t *testing.T) {
	fx := newDesignFixture(t)
	d := &Dispatcher{q: fx.q}
	ctx := context.Background()
	if !d.isDesignWorkflow(ctx, fx.designWF) {
		t.Error("design workflow not detected")
	}
	if d.isDesignWorkflow(ctx, fx.buildWF) {
		t.Error("build workflow detected as design")
	}
	if d.isDesignWorkflow(ctx, "missing") {
		t.Error("missing workflow must be treated as build")
	}
}

func TestDesignSetup_PrefillAndClose(t *testing.T) {
	fx := newDesignFixture(t)
	ctx := context.Background()
	d := &Dispatcher{q: fx.q}
	tk := fx.task(t, fx.designWF)
	repoRow, _ := fx.q.GetRepo(ctx, fx.repoID)

	// No revision: empty out dir.
	revID, idx := d.loadDesignIndex(ctx, tk.ID)
	if revID != "" || idx != nil {
		t.Fatalf("expected no revision, got %q %+v", revID, idx)
	}
	branches := gitOut(t, fx.repo, "branch")
	dr, err := d.designSetup(tk, repoRow, nil, "", "", "", nil, nil, slog.Default())(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if ents, _ := os.ReadDir(dr.OutDir); len(ents) != 0 {
		t.Errorf("out not empty: %v", ents)
	}
	if _, err := os.Stat(filepath.Join(dr.MainDir, "README.md")); err != nil {
		t.Errorf("checkout missing README: %v", err)
	}
	if os.Geteuid() != 0 {
		if err := os.WriteFile(filepath.Join(dr.MainDir, "new.txt"), nil, 0o644); err == nil {
			t.Error("checkout is writable")
		}
	}
	if got := gitOut(t, fx.repo, "branch"); got != branches {
		t.Errorf("branches changed: %q -> %q", branches, got)
	}
	if dr.BaseSHA == "" {
		t.Error("BaseSHA empty")
	}
	root := dr.Root
	dr.Close()
	dr.Close()
	if _, err := os.Stat(root); !os.IsNotExist(err) {
		t.Errorf("root left behind: %v", err)
	}
	if out := gitOut(t, fx.repo, "worktree", "list"); len(out) == 0 || out[len(out)-1] != '\n' || countLines(out) != 1 {
		t.Errorf("worktree entry left behind:\n%s", out)
	}

	// With a revision: files are pre-filled with exact content.
	fx.revision(t, tk.ID, map[string]string{"spec.md": "# Spec\n", "mock/a.html": "<p>hi</p>"})
	revID, idx = d.loadDesignIndex(ctx, tk.ID)
	if revID == "" || idx == nil || len(idx.Files) != 2 || idx.Number != 1 {
		t.Fatalf("index = %q %+v", revID, idx)
	}
	dr, err = d.designSetup(tk, repoRow, nil, "", "", revID, nil, nil, slog.Default())(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer dr.Close()
	for p, want := range map[string]string{"spec.md": "# Spec\n", "mock/a.html": "<p>hi</p>"} {
		got, err := os.ReadFile(filepath.Join(dr.OutDir, p))
		if err != nil || string(got) != want {
			t.Errorf("%s = %q, %v", p, got, err)
		}
	}
}

func countLines(s string) int {
	n := 0
	for _, r := range s {
		if r == '\n' {
			n++
		}
	}
	return n
}

// designProbe records the RunInput and whether the dirs exist during the run.
type designProbe struct {
	mu     sync.Mutex
	inputs []RunInput
	outOK  []bool
	repoOK []bool
}

func (p *designProbe) Run(_ context.Context, in RunInput, _ chan<- LogEntry) (Result, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.inputs = append(p.inputs, in)
	if in.DesignOutDir != "" {
		_, e1 := os.Stat(in.DesignOutDir)
		_, e2 := os.Stat(in.RepoPath)
		p.outOK = append(p.outOK, e1 == nil)
		p.repoOK = append(p.repoOK, e2 == nil)
		_ = os.WriteFile(filepath.Join(in.DesignOutDir, "spec.md"), []byte("x"), 0o644)
	}
	return Result{Status: "completed", Outcome: "success"}, nil
}

// TestDispatch_DesignBranchSelection runs one design task and one build task
// through a real sweep and pool.
func TestDispatch_DesignBranchSelection(t *testing.T) {
	fx := newDesignFixture(t)
	ctx := context.Background()
	pcID := uuid.NewString()
	if _, err := fx.q.CreateProviderConfig(ctx, gen.CreateProviderConfigParams{ID: pcID, Name: "pc", Provider: "fake", Model: "none", Env: `{}`}); err != nil {
		t.Fatal(err)
	}
	if _, err := fx.q.CreateAgentConfig(ctx, gen.CreateAgentConfigParams{ID: uuid.NewString(), Name: "a", ProviderConfigID: pcID, Labels: `["ready"]`, MaxRetries: 1, RetryBackoffSecs: 1}); err != nil {
		t.Fatal(err)
	}
	// Verify command that would fail loudly if it ever ran.
	if _, err := fx.db.SQL().ExecContext(ctx, `UPDATE repos SET verify_command = 'exit 1' WHERE id = ?`, fx.repoID); err != nil {
		t.Fatal(err)
	}
	dTask := fx.task(t, fx.designWF)
	fx.revision(t, dTask.ID, map[string]string{"spec.md": "# old\n"})

	probe := &designProbe{}
	pub := &recordingPub{}
	engine := workflow.New(fx.db.SQL(), pub)
	pool := NewPool(2, fx.db.SQL(), engine, pub)
	pool.GitName, pool.GitEmail = "Test", "test@example.com"
	d := NewDispatcher(fx.db.SQL(), pool, engine, func(AgentConfig) Provider { return probe })
	d.Publisher = pub
	poolCtx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() { defer close(done); pool.Start(poolCtx) }()
	t.Cleanup(func() { cancel(); <-done })

	headBefore := gitOut(t, fx.repo, "rev-parse", "HEAD")
	branches := gitOut(t, fx.repo, "branch")
	d.sweep(ctx)

	deadline := time.Now().Add(10 * time.Second)
	var got gen.Task
	for time.Now().Before(deadline) {
		got, _ = fx.q.GetTask(ctx, dTask.ID)
		if got.Label == "next" {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if got.Label != "next" {
		t.Fatalf("design task did not complete and transition (verify must not run): label=%q", got.Label)
	}
	probe.mu.Lock()
	defer probe.mu.Unlock()
	if len(probe.inputs) != 1 {
		t.Fatalf("runs = %d", len(probe.inputs))
	}
	in := probe.inputs[0]
	if in.DesignOutDir == "" || !probe.outOK[0] || !probe.repoOK[0] {
		t.Errorf("design dirs missing during run: %+v out=%v repo=%v", in.DesignOutDir, probe.outOK, probe.repoOK)
	}
	if in.Runtime != nil || in.Task.Branch != "" {
		t.Errorf("design run has runtime/branch: %+v %q", in.Runtime, in.Task.Branch)
	}
	if in.CurrentDesign == nil || len(in.CurrentDesign.Files) != 1 {
		t.Errorf("current design = %+v", in.CurrentDesign)
	}
	if len(in.DesignCheckouts) != 1 || in.DesignCheckouts[0].RepoName != "main-repo" {
		t.Errorf("checkouts = %+v", in.DesignCheckouts)
	}
	// The label transition is persisted before Pool.run returns and its deferred
	// dr.Close runs, so wait for the cleanup rather than racing it.
	cleaned := false
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
		if _, err := os.Stat(in.DesignOutDir); os.IsNotExist(err) {
			cleaned = true
			break
		}
	}
	if !cleaned {
		t.Errorf("DESIGN_OUT not cleaned up")
	}
	if got.Branch != "" || got.WorktreePath != "" {
		t.Errorf("design task recorded branch/worktree: %q %q", got.Branch, got.WorktreePath)
	}
	if gitOut(t, fx.repo, "rev-parse", "HEAD") != headBefore || gitOut(t, fx.repo, "branch") != branches {
		t.Error("repo HEAD/branches changed by a design run")
	}
	if countLines(gitOut(t, fx.repo, "worktree", "list")) != 1 {
		t.Error("design worktree left behind")
	}

	// Build workflow task: worktree, no design dir.
	bTask := fx.task(t, fx.buildWF)
	probe.mu.Unlock()
	d.sweep(ctx)
	deadline = time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		probe.mu.Lock()
		n := len(probe.inputs)
		probe.mu.Unlock()
		if n >= 2 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	probe.mu.Lock()
	if len(probe.inputs) < 2 {
		t.Fatalf("build run did not start (task %s)", bTask.ID)
	}
	bin := probe.inputs[1]
	if bin.DesignOutDir != "" || bin.CurrentDesign != nil || bin.RepoPath == "" {
		t.Errorf("build run got design input: %+v", bin)
	}
}

func TestLoadReviewComments_DesignFields(t *testing.T) {
	fx := newDesignFixture(t)
	ctx := context.Background()
	d := &Dispatcher{q: fx.q}
	tk := fx.task(t, fx.designWF)
	rev, err := fx.q.CreateDesignRevision(ctx, gen.CreateDesignRevisionParams{ID: uuid.NewString(), TaskID: tk.ID, Number: 4, BaseSha: "x", CreatedAt: time.Now().UTC().Format(time.RFC3339)})
	if err != nil {
		t.Fatal(err)
	}
	path := "spec.md"
	if _, err := fx.q.CreateTaskReviewComment(ctx, gen.CreateTaskReviewCommentParams{
		ID: "c1", TaskID: tk.ID, FilePath: path, Side: "new", StartLine: 2, EndLine: 2, Body: "b",
		DesignRevisionID: &rev.ID, ArtifactPath: &path,
	}); err != nil {
		t.Fatal(err)
	}
	got := d.loadReviewComments(ctx, tk.ID, slog.Default())
	if len(got) != 1 || got[0].ArtifactPath != path || got[0].DesignRevisionNumber != 4 || got[0].StartLine != 2 {
		t.Fatalf("got %+v", got)
	}
}

func TestDesignSetup_RelatedRepos(t *testing.T) {
	fx := newDesignFixture(t)
	ctx := context.Background()
	d := &Dispatcher{q: fx.q}
	tk := fx.task(t, fx.designWF)
	repoRow, _ := fx.q.GetRepo(ctx, fx.repoID)
	otherPath := initRepo(t)
	otherID := uuid.NewString()
	if _, err := fx.q.CreateRepo(ctx, gen.CreateRepoParams{ID: otherID, Name: "other-repo", Path: otherPath, WorkflowID: &fx.buildWF}); err != nil {
		t.Fatal(err)
	}
	branches := gitOut(t, otherPath, "branch")
	dr, err := d.designSetup(tk, repoRow, nil, "", "", "", nil, []string{otherID, fx.repoID, "missing"}, slog.Default())(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(dr.Related) != 1 || dr.Related[0].RepoName != "other-repo" {
		t.Fatalf("related %+v", dr.Related)
	}
	if filepath.Dir(dr.Related[0].Dir) != filepath.Dir(dr.MainDir) {
		t.Errorf("checkouts not siblings: %s vs %s", dr.Related[0].Dir, dr.MainDir)
	}
	if _, err := os.Stat(filepath.Join(dr.Related[0].Dir, "README.md")); err != nil {
		t.Errorf("related checkout missing README: %v", err)
	}
	if os.Geteuid() != 0 {
		if err := os.WriteFile(filepath.Join(dr.Related[0].Dir, "new.txt"), nil, 0o644); err == nil {
			t.Error("related checkout is writable")
		}
	}
	if got := gitOut(t, otherPath, "branch"); got != branches {
		t.Errorf("branches changed: %q -> %q", branches, got)
	}
	dr.Close()
	if _, err := os.Stat(dr.Root); !os.IsNotExist(err) {
		t.Errorf("root not removed: %v", err)
	}
}

func TestLoadDesignReferences_AndSetup(t *testing.T) {
	fx := newDesignFixture(t)
	ctx := context.Background()
	d := &Dispatcher{q: fx.q}
	src := fx.task(t, fx.designWF)
	big := strings.Repeat("é", DesignRefSpecMaxBytes) // 2 bytes per rune
	fx.revision(t, src.ID, map[string]string{"spec.md": big, "mock/a.html": "<p>hi</p>"})
	rev, _ := fx.q.GetLatestDesignRevision(ctx, src.ID)
	if _, err := fx.db.SQL().Exec("UPDATE workflow_labels SET is_terminal=1 WHERE workflow_id=? AND name='next'", fx.buildWF); err != nil {
		t.Fatal(err)
	}
	for _, lbl := range []string{"next", "ready"} {
		b, err := fx.q.CreateTask(ctx, gen.CreateTaskParams{ID: uuid.NewString(), Title: "build-" + lbl, WorkflowID: fx.buildWF, RepoID: fx.repoID, Label: lbl, Attachments: "[]"})
		if err != nil {
			t.Fatal(err)
		}
		if err := fx.q.SetTaskDesignOrigin(ctx, gen.SetTaskDesignOriginParams{DesignTaskID: &src.ID, DesignRevisionID: &rev.ID, ID: b.ID}); err != nil {
			t.Fatal(err)
		}
	}
	follow := fx.task(t, fx.designWF)
	if err := fx.q.CreateDesignReference(ctx, gen.CreateDesignReferenceParams{TaskID: follow.ID, ReferencedTaskID: src.ID, RevisionID: rev.ID, CreatedAt: "2026-01-01T00:00:00Z"}); err != nil {
		t.Fatal(err)
	}

	refs := d.loadDesignReferences(ctx, follow.ID)
	if len(refs) != 1 {
		t.Fatalf("refs = %+v", refs)
	}
	r := refs[0]
	if r.N != 1 || r.TaskID != src.ID || r.RevisionNumber != 1 || len(r.Files) != 2 {
		t.Errorf("ref = %+v", r)
	}
	if !r.SpecTruncated || len(r.Spec) > DesignRefSpecMaxBytes || !utf8.ValidString(r.Spec) {
		t.Errorf("spec cap: truncated=%v len=%d valid=%v", r.SpecTruncated, len(r.Spec), utf8.ValidString(r.Spec))
	}
	if len(r.BuildTasks) != 2 {
		t.Fatalf("build tasks = %+v", r.BuildTasks)
	}
	done := map[string]bool{}
	for _, b := range r.BuildTasks {
		done[b.Label] = b.Done
	}
	if !done["next"] || done["ready"] {
		t.Errorf("done = %v", done)
	}
	if got := d.loadDesignReferences(ctx, src.ID); len(got) != 0 {
		t.Errorf("unreferenced task got refs: %+v", got)
	}

	repoRow, _ := fx.q.GetRepo(ctx, fx.repoID)
	dr, err := d.designSetup(follow, repoRow, nil, "", "", "", refs, nil, slog.Default())(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if ents, _ := os.ReadDir(dr.OutDir); len(ents) != 0 {
		t.Errorf("follow-up DESIGN_OUT must start empty: %v", ents)
	}
	dir := dr.RefDirs[1]
	if dir != filepath.Join(dr.Root, "DESIGN_REF", "1") {
		t.Fatalf("ref dir = %q", dir)
	}
	if got, err := os.ReadFile(filepath.Join(dir, "mock", "a.html")); err != nil || string(got) != "<p>hi</p>" {
		t.Errorf("ref file = %q, %v", got, err)
	}
	if st, err := os.Stat(filepath.Join(dir, "spec.md")); err != nil || st.Mode().Perm()&0o222 != 0 {
		t.Errorf("ref file not read-only: %v %v", st, err)
	}
	root := dr.Root
	dr.Close()
	if _, err := os.Stat(root); !os.IsNotExist(err) {
		t.Errorf("root left behind: %v", err)
	}
}

func TestDesignSetup_PrefillFromRejected(t *testing.T) {
	fx := newDesignFixture(t)
	ctx := context.Background()
	rej := t.TempDir()
	d := &Dispatcher{q: fx.q, designRejectedDir: rej}
	tk := fx.task(t, fx.designWF)
	repoRow, _ := fx.q.GetRepo(ctx, fx.repoID)
	fx.revision(t, tk.ID, map[string]string{"spec.md": "stored\n"})
	revID, _ := d.loadDesignIndex(ctx, tk.ID)

	// Nothing retained: revision prefill.
	dr, err := d.designSetup(tk, repoRow, nil, "", "", revID, nil, nil, slog.Default())(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if dr.PrefilledFromRejected {
		t.Error("unexpected rejected prefill")
	}
	dr.Close()

	src := t.TempDir()
	_ = os.MkdirAll(filepath.Join(src, "mock"), 0o755)
	_ = os.WriteFile(filepath.Join(src, "spec.md"), []byte("rejected\n"), 0o644)
	_ = os.WriteFile(filepath.Join(src, "mock", "only.html"), []byte("<p>"), 0o644)
	if ok, err := design.RetainRejected(src, rej, tk.ID, design.DefaultLimits()); err != nil || !ok {
		t.Fatal(ok, err)
	}
	dr, err = d.designSetup(tk, repoRow, nil, "", "", revID, nil, nil, slog.Default())(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer dr.Close()
	if !dr.PrefilledFromRejected {
		t.Error("PrefilledFromRejected not set")
	}
	if b, _ := os.ReadFile(filepath.Join(dr.OutDir, "spec.md")); string(b) != "rejected\n" {
		t.Errorf("spec.md = %q", b)
	}
	if _, err := os.Stat(filepath.Join(dr.OutDir, "mock", "only.html")); err != nil {
		t.Error(err)
	}
}

// An empty retained copy (e.g. left by an older build) must not override the
// revision prefill or make the prompt claim DESIGN_OUT holds an attempt.
func TestDesignSetup_EmptyRejectedFallsBackToRevision(t *testing.T) {
	fx := newDesignFixture(t)
	ctx := context.Background()
	rej := t.TempDir()
	d := &Dispatcher{q: fx.q, designRejectedDir: rej}
	tk := fx.task(t, fx.designWF)
	repoRow, _ := fx.q.GetRepo(ctx, fx.repoID)
	fx.revision(t, tk.ID, map[string]string{"spec.md": "stored\n"})
	revID, _ := d.loadDesignIndex(ctx, tk.ID)

	// The ingest-failure path never retains an empty attempt.
	empty := t.TempDir()
	if err := os.MkdirAll(filepath.Join(empty, "mock"), 0o755); err != nil {
		t.Fatal(err)
	}
	if ok, err := design.RetainRejected(empty, rej, tk.ID, design.DefaultLimits()); ok || err != nil {
		t.Fatalf("empty output retained: %v %v", ok, err)
	}
	// Even if one exists on disk, setup falls back to the revision.
	if err := os.MkdirAll(filepath.Join(rej, tk.ID, "mock"), 0o755); err != nil {
		t.Fatal(err)
	}
	dr, err := d.designSetup(tk, repoRow, nil, "", "", revID, nil, nil, slog.Default())(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer dr.Close()
	if dr.PrefilledFromRejected {
		t.Error("PrefilledFromRejected set for empty retained copy")
	}
	if b, _ := os.ReadFile(filepath.Join(dr.OutDir, "spec.md")); string(b) != "stored\n" {
		t.Errorf("spec.md = %q, want revision prefill", b)
	}
	if _, err := os.Stat(filepath.Join(dr.OutDir, "mock")); !os.IsNotExist(err) {
		t.Errorf("empty retained dir copied: %v", err)
	}
}

func TestSweepRejected(t *testing.T) {
	fx := newDesignFixture(t)
	ctx := context.Background()
	root := t.TempDir()
	live := fx.task(t, fx.designWF)
	archived := fx.task(t, fx.designWF)
	if _, err := fx.db.SQL().Exec(`UPDATE tasks SET archived=1 WHERE id=?`, archived.ID); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{live.ID, archived.ID, "gone-task"} {
		_ = os.MkdirAll(filepath.Join(root, id), 0o755)
	}
	n, err := design.SweepRejected(ctx, fx.q, root, design.RejectedMaxAge)
	if err != nil || n != 2 {
		t.Fatalf("n=%d err=%v", n, err)
	}
	if !design.HasRejected(root, live.ID) || design.HasRejected(root, archived.ID) || design.HasRejected(root, "gone-task") {
		t.Error("wrong entries swept")
	}
}
