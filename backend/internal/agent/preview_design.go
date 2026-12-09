package agent

import (
	"context"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"time"

	"github.com/google/uuid"

	"github.com/myinisjap/agent-task-editor/backend/internal/design"
	"github.com/myinisjap/agent-task-editor/backend/internal/storage/gen"
)

// maybeCaptureDesignThumbs renders every HTML artifact of a freshly ingested
// design revision at the preview viewports, asynchronously. Artifacts are
// served from a loopback server with the viewer CSP and the browser has its
// network blocked. It never affects the run result; failures become a failed
// capture.
func (p *Pool) maybeCaptureDesignThumbs(ctx context.Context, job Job, rev gen.DesignRevision, log *slog.Logger) {
	if p.Previewer == nil || p.UploadDir == "" {
		return
	}
	arts, err := p.q.ListDesignArtifacts(ctx, rev.ID)
	if err != nil {
		log.Warn("pool: design thumbs: list artifacts", "err", err)
		return
	}
	var paths []string
	var files [][]byte
	for _, a := range arts { // ordered by path
		if a.Kind != "html" || len(paths) >= design.MaxThumbFiles {
			continue
		}
		full, err := p.q.GetDesignArtifact(ctx, gen.GetDesignArtifactParams{RevisionID: rev.ID, Path: a.Path})
		if err != nil {
			log.Warn("pool: design thumbs: load artifact", "err", err)
			continue
		}
		paths = append(paths, a.Path)
		files = append(files, full.Content)
	}
	if len(paths) == 0 {
		return
	}
	taskID := job.Input.Task.ID
	runID := job.RunID
	capture, err := p.q.CreatePreviewCapture(ctx, gen.CreatePreviewCaptureParams{
		ID: uuid.NewString(), TaskID: taskID, RunID: &runID,
	})
	if err != nil {
		log.Warn("pool: design thumbs: create capture", "err", err)
		return
	}
	p.publishPreview(taskID, capture.ID, "running")

	p.wg.Add(1)
	go func() {
		defer p.wg.Done()
		cctx, cancel := context.WithTimeout(ctx, previewOverallLimit)
		defer cancel()
		status, errMsg := "failed", ""
		func() {
			base, routes, stop, err := startDesignThumbServer(files)
			if err != nil {
				errMsg = err.Error()
				return
			}
			defer stop()
			byRoute := make(map[string]string, len(routes))
			for i, r := range routes {
				byRoute[r] = design.ThumbRoute(rev.Number, paths[i])
			}
			status, errMsg = p.runPreviewCapture(cctx, taskID, capture.ID, PreviewRequest{
				BaseURL: base, BlockNetwork: true, Routes: routes, Viewports: PreviewViewports,
			}, func(r string) string {
				if l, ok := byRoute[r]; ok {
					return l
				}
				return r
			}, log)
		}()
		fctx, fcancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
		defer fcancel()
		if err := p.q.FinishPreviewCapture(fctx, gen.FinishPreviewCaptureParams{
			Status: status, Error: truncateErr(errMsg), ID: capture.ID,
		}); err != nil {
			log.Warn("pool: design thumbs: finish capture", "err", err)
		}
		p.prunePreviews(fctx, taskID, log)
		p.publishPreview(taskID, capture.ID, status)
	}()
}

// startDesignThumbServer serves files on 127.0.0.1 under unguessable,
// index-based routes (artifact paths never reach URLs). Everything else is 404.
func startDesignThumbServer(files [][]byte) (base string, routes []string, stop func(), err error) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return "", nil, nil, fmt.Errorf("thumbnail server: %w", err)
	}
	token := uuid.NewString()
	byPath := make(map[string][]byte, len(files))
	for i, f := range files {
		r := fmt.Sprintf("/%s/%d.html", token, i)
		byPath[r] = f
		routes = append(routes, r)
	}
	srv := &http.Server{
		ReadHeaderTimeout: 5 * time.Second,
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			body, ok := byPath[r.URL.Path]
			if !ok || r.Method != http.MethodGet {
				http.NotFound(w, r)
				return
			}
			h := w.Header()
			h.Set("Content-Security-Policy", design.FileCSP)
			h.Set("X-Content-Type-Options", "nosniff")
			h.Set("Referrer-Policy", "no-referrer")
			h.Set("Cache-Control", "no-store")
			h.Set("Content-Type", "text/html; charset=utf-8")
			_, _ = w.Write(body)
		}),
	}
	go func() { _ = srv.Serve(ln) }()
	return "http://" + ln.Addr().String(), routes, func() { _ = srv.Close() }, nil
}
