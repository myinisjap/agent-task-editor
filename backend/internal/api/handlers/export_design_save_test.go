package handlers

import "context"

// Test seams for the design save job.
func (h *TasksHandler) SetDesignSaveFn(fn func(ctx context.Context, taskID, approvalID string) (string, error)) {
	h.designSaveFn = fn
}

func (h *TasksHandler) WaitDesignSave() { h.designSaveWG.Wait() }

// SetBeforeRerunRelease is a test seam fired between Rerun's run read and its
// owner-scoped lock release.
func (h *TasksHandler) SetBeforeRerunRelease(fn func()) { h.beforeRerunRelease = fn }
