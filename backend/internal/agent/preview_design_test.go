package agent

import (
	"context"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/myinisjap/agent-task-editor/backend/internal/design"
	"github.com/myinisjap/agent-task-editor/backend/internal/storage/gen"
)

type thumbCapturer struct {
	mu    sync.Mutex
	calls []PreviewRequest
	err   error
	probe func(req PreviewRequest)
}

func (c *thumbCapturer) Capture(_ context.Context, req PreviewRequest) PreviewResult {
	c.mu.Lock()
	c.calls = append(c.calls, req)
	c.mu.Unlock()
	if c.probe != nil {
		c.probe(req)
	}
	if c.err != nil {
		return PreviewResult{Err: c.err}
	}
	var res PreviewResult
	for i, r := range req.Routes {
		for _, vp := range req.Viewports {
			name := string(rune('a'+i)) + "-" + vp.Name + ".png"
			_ = os.WriteFile(filepath.Join(req.OutDir, name), []byte("\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDR\x00\x00\x00\x01\x00\x00\x00\x01\x08\x06\x00\x00\x00\x1f\x15\xc4\x89"), 0o644)
			res.Shots = append(res.Shots, PreviewShot{Route: r, Width: vp.Width, Height: vp.Height, File: name})
		}
	}
	return res
}

func designThumbSetup(t *testing.T, files map[string]string, prev PreviewCapturer) (*Pool, *designFixture, Job, gen.DesignRevision, string) {
	t.Helper()
	fx := newDesignFixture(t)
	ctx := context.Background()
	up := t.TempDir()
	p := &Pool{db: fx.db.SQL(), q: fx.q, Previewer: prev, UploadDir: up}
	tk := fx.task(t, fx.designWF)
	out := t.TempDir()
	for rel, c := range files {
		_ = os.MkdirAll(filepath.Dir(filepath.Join(out, rel)), 0o755)
		if err := os.WriteFile(filepath.Join(out, rel), []byte(c), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := fx.q.CreateAgentRun(ctx, gen.CreateAgentRunParams{ID: "run-1", TaskID: tk.ID}); err != nil {
		t.Fatal(err)
	}
	job := Job{RunID: "run-1"}
	job.Input.Task.ID = tk.ID
	job.Input.DesignOutDir = out
	rev, err := p.ingestDesign(ctx, job, &DesignRun{BaseSHA: "abc"}, "s")
	if err != nil {
		t.Fatal(err)
	}
	return p, fx, job, rev, tk.ID
}

const thumbTasksYAML = "tasks:\n  - id: T1\n    title: a\n    description: d\n"

func TestDesignThumbs_Captures(t *testing.T) {
	prev := &thumbCapturer{}
	var body []byte
	var csp string
	var notFound int
	var base string
	prev.probe = func(req PreviewRequest) {
		base = req.BaseURL
		resp, err := http.Get(req.BaseURL + req.Routes[0])
		if err != nil {
			t.Error(err)
			return
		}
		body, _ = io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		csp = resp.Header.Get("Content-Security-Policy")
		r2, err := http.Get(req.BaseURL + "/nope.html")
		if err == nil {
			notFound = r2.StatusCode
			_ = r2.Body.Close()
		}
	}
	p, fx, job, rev, taskID := designThumbSetup(t, map[string]string{
		"tasks.yaml": thumbTasksYAML, "spec.md": "# s", "a.html": "<p>A</p>", "sub/b.html": "<p>B</p>",
	}, prev)
	p.maybeCaptureDesignThumbs(context.Background(), job, rev, slog.Default())
	p.wg.Wait()

	if len(prev.calls) != 1 {
		t.Fatalf("calls %d", len(prev.calls))
	}
	req := prev.calls[0]
	if req.BaseURL == "" || !req.BlockNetwork || len(req.Routes) != 2 || len(req.Viewports) != len(PreviewViewports) {
		t.Fatalf("req %+v", req)
	}
	if string(body) != "<p>A</p>" || csp != design.FileCSP || notFound != 404 {
		t.Errorf("body %q csp %q nf %d", body, csp, notFound)
	}
	if conn, err := net.DialTimeout("tcp", base[len("http://"):], time.Second); err == nil {
		_ = conn.Close()
		t.Error("server still listening")
	}
	c, err := fx.q.GetLatestPreviewCapture(context.Background(), taskID)
	if err != nil || c.Status != "ok" {
		t.Fatalf("capture %+v %v", c, err)
	}
	rows, err := fx.db.SQL().Query(`SELECT route, width FROM task_preview_images WHERE capture_id=?`, c.ID)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	got := map[string]int{}
	for rows.Next() {
		var r string
		var w int
		_ = rows.Scan(&r, &w)
		got[r+"@"+string(rune('0'+w/100%10))]++
		if _, _, ok := design.ParseThumbRoute(r); !ok {
			t.Errorf("bad route %q", r)
		}
	}
	n := 0
	for _, v := range got {
		n += v
	}
	if n != 4 {
		t.Errorf("images %v", got)
	}
	var cnt int
	_ = fx.db.SQL().QueryRow(`SELECT COUNT(*) FROM task_preview_images WHERE capture_id=? AND route IN ('design/r1/a.html','design/r1/sub/b.html')`, c.ID).Scan(&cnt)
	if cnt != 4 {
		t.Errorf("routes matched %d", cnt)
	}
}

func TestDesignThumbs_NoHTMLOrNoPreviewer(t *testing.T) {
	prev := &thumbCapturer{}
	p, fx, job, rev, taskID := designThumbSetup(t, map[string]string{"tasks.yaml": thumbTasksYAML, "spec.md": "# s"}, prev)
	p.maybeCaptureDesignThumbs(context.Background(), job, rev, slog.Default())
	p.wg.Wait()
	if len(prev.calls) != 0 {
		t.Error("captured without html")
	}
	if _, err := fx.q.GetLatestPreviewCapture(context.Background(), taskID); err == nil {
		t.Error("capture row created")
	}

	p2, fx2, job2, rev2, taskID2 := designThumbSetup(t, map[string]string{"tasks.yaml": thumbTasksYAML, "spec.md": "# s", "a.html": "x"}, nil)
	p2.maybeCaptureDesignThumbs(context.Background(), job2, rev2, slog.Default())
	p2.wg.Wait()
	if _, err := fx2.q.GetLatestPreviewCapture(context.Background(), taskID2); err == nil {
		t.Error("capture row created without previewer")
	}
}

func TestDesignThumbs_CaptureFailure(t *testing.T) {
	prev := &thumbCapturer{err: io.ErrUnexpectedEOF}
	p, fx, job, rev, taskID := designThumbSetup(t, map[string]string{"tasks.yaml": thumbTasksYAML, "spec.md": "# s", "a.html": "x"}, prev)
	p.maybeCaptureDesignThumbs(context.Background(), job, rev, slog.Default())
	p.wg.Wait()
	c, err := fx.q.GetLatestPreviewCapture(context.Background(), taskID)
	if err != nil || c.Status != "failed" {
		t.Fatalf("%+v %v", c, err)
	}
}
