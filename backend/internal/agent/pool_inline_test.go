package agent

import (
	"context"
	"time"
)

// runInline registers job as running and executes it synchronously on the
// caller's goroutine, as a worker would after popJob.
func (p *Pool) runInline(ctx context.Context, job Job) {
	runCtx, cancel := context.WithCancel(ctx)
	rc := &runControl{cancel: cancel, startedAt: time.Now()}
	p.mu.Lock()
	p.running[job.RunID] = rc
	p.mu.Unlock()
	p.run(job, rc, runCtx, cancel)
}
