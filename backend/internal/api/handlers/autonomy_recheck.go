package handlers

import "sync/atomic"

// AutonomyRechecker asks the autonomy policy to re-check pending auto-approvals
// ("" means all tasks) after something that can make the gate stricter changed.
type AutonomyRechecker interface{ RecheckPending(taskID string) }

type rechecker struct{ r AutonomyRechecker }

var autonomyRechecker atomic.Pointer[rechecker]

// SetAutonomyRechecker wires the policy (nil disables). Called once from main.
func SetAutonomyRechecker(r AutonomyRechecker) { autonomyRechecker.Store(&rechecker{r: r}) }

func recheckPendingAutonomy(taskID string) {
	if w := autonomyRechecker.Load(); w != nil && w.r != nil {
		w.r.RecheckPending(taskID)
	}
}
