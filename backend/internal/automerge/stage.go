package automerge

import (
	"github.com/myinisjap/agent-task-editor/backend/internal/storage/gen"
	"github.com/myinisjap/agent-task-editor/backend/internal/workflow"
)

// StageKind says where a task sits in its workflow, as far as auto-merge cares.
type StageKind string

const (
	// StageUnknown is the zero value; auto-merge fails closed on it.
	StageUnknown StageKind = ""
	// StageReady: a terminal label (or a non-terminal dead end). The workflow
	// considers the task finished, so its open PR may merge.
	StageReady StageKind = "ready"
	// StageGate: a human review gate; a person has not approved yet.
	StageGate StageKind = "gate"
	// StageWorking: an agent can still act on the task.
	StageWorking StageKind = "working"
)

// StageFacts are the workflow facts Precheck needs about a task.
type StageFacts struct {
	Kind  StageKind
	Label string
	// OpenRejection: the latest human decision at a gate was a rejection and
	// the task has not passed through a gate or terminal label since.
	OpenRejection bool
}

func isReservedActor(actor *string) bool {
	if actor == nil {
		return false
	}
	switch *actor {
	case workflow.ActorAutoMerge, workflow.ActorPRFeedbackSync, workflow.ActorPRReviewSync:
		return true
	}
	return false
}

// ClassifyStage derives StageFacts from the workflow definition and the task's
// label history (oldest first). It is pure.
func ClassifyStage(labels []gen.WorkflowLabel, transitions []gen.WorkflowTransition, history []gen.TaskLabelHistory, current string) StageFacts {
	byName := map[string]gen.WorkflowLabel{}
	for _, l := range labels {
		byName[l.Name] = l
	}
	isTerminal := func(n string) bool { return byName[n].IsTerminal != 0 }
	isGate := func(n string) bool { return workflow.IsHumanGateLabel(labels, transitions, n) }

	f := StageFacts{Label: current}
	cur, ok := byName[current]
	switch {
	case !ok:
		return f // unknown: fail closed
	case cur.IsTerminal != 0:
		f.Kind = StageReady
	case isGate(current):
		f.Kind = StageGate
	default:
		hasOut := false
		for _, t := range transitions {
			if t.FromLabel == current {
				hasOut = true
				break
			}
		}
		if hasOut {
			f.Kind = StageWorking
		} else {
			f.Kind = StageReady
		}
	}

	// Find the latest human decision made at a gate.
	decision := -1
	rejected := false
	for i, h := range history {
		if h.Trigger != string(workflow.TriggerHuman) || isReservedActor(h.ActorID) {
			continue
		}
		if h.FromLabel == nil || *h.FromLabel == h.ToLabel || !isGate(*h.FromLabel) {
			continue
		}
		decision = i
		success, err := workflow.HumanPathTarget(transitions, *h.FromLabel, "success")
		rejected = (err != nil || success != h.ToLabel) && !isTerminal(h.ToLabel)
	}
	if decision >= 0 && rejected {
		f.OpenRejection = true
		for _, h := range history[decision+1:] {
			if isGate(h.ToLabel) || isTerminal(h.ToLabel) {
				f.OpenRejection = false
				break
			}
		}
	}
	return f
}
