package handlers

import "context"

// Test seams for the design save job.
func (h *TasksHandler) SetDesignSaveFn(fn func(ctx context.Context, taskID, approvalID string) (string, error)) {
	h.designSaveFn = fn
}

func (h *TasksHandler) WaitDesignSave() { h.designSaveWG.Wait() }
