package handlers

import (
	"context"
	"fmt"

	"github.com/myinisjap/agent-task-editor/backend/internal/storage/gen"
	"github.com/myinisjap/agent-task-editor/backend/internal/workflow"
)

// resolveDesignTarget looks up a design target workflow by id, falling back
// to name (YAML exports the name for portability). Returns the resolved id
// and target; both are zero when not found.
func resolveDesignTarget(ctx context.Context, q *gen.Queries, ref string) (string, *workflow.DesignTarget) {
	wf, err := q.GetWorkflow(ctx, ref)
	if err != nil {
		wf, err = q.GetWorkflowByName(ctx, ref)
		if err != nil {
			return ref, nil
		}
	}
	labels, err := q.ListWorkflowLabels(ctx, wf.ID)
	if err != nil {
		return ref, nil
	}
	return wf.ID, &workflow.DesignTarget{Kind: wf.Kind, Labels: labels}
}

// validateDesignSettings runs workflow.ValidateDesignWorkflow against the
// labels/transitions about to be saved. targetRef is an id or name (nil/empty
// = unset). Returns the resolved target workflow id (nil when unset).
func validateDesignSettings(ctx context.Context, q *gen.Queries, wfID, kind string, labels []gen.WorkflowLabel,
	transitions []gen.WorkflowTransition, targetRef, targetLabel *string) (*string, error) {
	var resolved *string
	var target *workflow.DesignTarget
	if targetRef != nil && *targetRef != "" {
		id, t := resolveDesignTarget(ctx, q, *targetRef)
		resolved, target = &id, t
		if id == wfID && target != nil {
			// self-target: the design kind check rejects it below
			target.Kind = kind
		}
	}
	if targetLabel != nil && *targetLabel == "" {
		targetLabel = nil
	}
	if err := workflow.ValidateDesignWorkflow(kind, labels, transitions, resolved, targetLabel, target); err != nil {
		return nil, err
	}
	return resolved, nil
}

// checkNotTargeted rejects turning a workflow into a design workflow while
// another design workflow still targets it.
func checkNotTargeted(ctx context.Context, q *gen.Queries, wfID, kind string) error {
	if kind != workflow.KindDesign {
		return nil
	}
	n, err := q.CountDesignWorkflowsTargeting(ctx, &wfID)
	if err != nil {
		return err
	}
	if n > 0 {
		return fmt.Errorf("workflow is the target of %d design workflow(s); it cannot become a design workflow", n)
	}
	return nil
}

// yamlDesignLabels builds the label/transition rows validation needs from a
// submitted YAML workflow.
func (wf yamlWorkflow) designRows() ([]gen.WorkflowLabel, []gen.WorkflowTransition, error) {
	gates := wf.gateSet()
	var ls []gen.WorkflowLabel
	for _, l := range wf.Labels {
		cfg, err := resolveYAMLAutonomy(l, gates[l.Name])
		if err != nil {
			return nil, nil, err
		}
		ls = append(ls, gen.WorkflowLabel{
			Name: l.Name, IsTerminal: boolInt(l.IsTerminal), AgentIgnore: boolInt(l.AgentIgnore),
			DesignGate: boolInt(l.DesignGate != nil && *l.DesignGate), AutonomyMode: string(cfg.Mode),
		})
	}
	var ts []gen.WorkflowTransition
	for _, t := range wf.Transitions {
		ts = append(ts, gen.WorkflowTransition{FromLabel: t.From, ToLabel: t.To, TriggerType: t.TriggerType, Path: t.Path})
	}
	return ls, ts, nil
}
