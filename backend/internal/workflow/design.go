package workflow

import (
	"errors"
	"fmt"
	"strings"

	"github.com/myinisjap/agent-task-editor/backend/internal/storage/gen"
)

// Workflow kinds.
const (
	KindBuild  = "build"
	KindDesign = "design"
)

// DefaultDesignSavePath is the default repo path for "Save design to repo".
const DefaultDesignSavePath = "docs/designs/{slug}/"

// DesignTarget is the resolved target workflow of a design workflow. The
// caller loads it from the DB and passes nil when it was not found.
type DesignTarget struct {
	Kind   string
	Labels []gen.WorkflowLabel
}

// DesignGateLabel returns the name of the label flagged design_gate.
func DesignGateLabel(labels []gen.WorkflowLabel) (string, bool) {
	for _, l := range labels {
		if l.DesignGate != 0 {
			return l.Name, true
		}
	}
	return "", false
}

// ValidateDesignWorkflow checks the design workflow rules (spec 4.1). It is
// pure: no DB access. Empty kind means build. Design target fields are
// ignored on build workflows.
func ValidateDesignWorkflow(kind string, labels []gen.WorkflowLabel, transitions []gen.WorkflowTransition,
	targetWorkflowID, targetLabel *string, target *DesignTarget) error {
	switch kind {
	case "", KindBuild:
		var gates []string
		for _, l := range labels {
			if l.DesignGate != 0 {
				gates = append(gates, l.Name)
			}
		}
		if len(gates) > 0 {
			return fmt.Errorf("design_gate is only allowed on design workflows (label %s)", strings.Join(gates, ", "))
		}
		return nil
	case KindDesign:
	default:
		return fmt.Errorf("invalid workflow kind %q: must be build or design", kind)
	}

	byName := make(map[string]gen.WorkflowLabel, len(labels))
	var gates []gen.WorkflowLabel
	for _, l := range labels {
		byName[l.Name] = l
		if l.DesignGate != 0 {
			gates = append(gates, l)
		}
	}
	if len(gates) == 0 {
		return errors.New("a design workflow needs exactly one label with design_gate, found none")
	}
	if len(gates) > 1 {
		names := make([]string, len(gates))
		for i, g := range gates {
			names[i] = g.Name
		}
		return fmt.Errorf("a design workflow needs exactly one label with design_gate, found %d: %s", len(gates), strings.Join(names, ", "))
	}
	gate := gates[0]
	if gate.IsTerminal != 0 {
		return fmt.Errorf("design gate label %q must not be terminal", gate.Name)
	}
	if gate.AutonomyMode != "" && gate.AutonomyMode != "ask" {
		return errors.New("design gate autonomy is always ask")
	}

	n := 0
	for _, t := range transitions {
		if t.FromLabel != gate.Name {
			continue
		}
		if t.Path != nil && *t.Path != "" && *t.Path != "success" && *t.Path != "either" {
			continue
		}
		n++
		if t.TriggerType != "human" {
			return fmt.Errorf("design gate success transition %q -> %q must be human-only, not %q", t.FromLabel, t.ToLabel, t.TriggerType)
		}
		to, ok := byName[t.ToLabel]
		if !ok {
			return fmt.Errorf("design gate success transition lands on unknown label %q", t.ToLabel)
		}
		if to.IsTerminal == 0 {
			return fmt.Errorf("design gate success transition lands on %q, which must be a terminal label", t.ToLabel)
		}
	}
	if n == 0 {
		return fmt.Errorf("design gate label %q needs a human success transition to a terminal label", gate.Name)
	}

	hasWF := targetWorkflowID != nil && *targetWorkflowID != ""
	hasLabel := targetLabel != nil && *targetLabel != ""
	if hasWF {
		if target == nil {
			return errors.New("target workflow not found")
		}
		if target.Kind != "" && target.Kind != KindBuild {
			return errors.New("target workflow must be a build workflow")
		}
	}
	if hasLabel {
		if !hasWF {
			return errors.New("design_target_label requires a target workflow")
		}
		found := false
		for _, l := range target.Labels {
			if l.Name == *targetLabel {
				found = true
				if l.IsTerminal != 0 {
					return fmt.Errorf("target label %q must not be terminal", l.Name)
				}
			}
		}
		if !found {
			return fmt.Errorf("target label %q not found in target workflow", *targetLabel)
		}
	}
	return nil
}

// ErrDesignApproveRequired is returned when a move would take a design gate's
// success transition. Only "Approve design" (which creates the build tasks) may.
var ErrDesignApproveRequired = errors.New("design approve required")

func designApproveRequiredErr(toLabel string) error {
	return fmt.Errorf("%w: a design on its design gate can only be approved with \"Approve design\" (POST /api/v1/tasks/{id}/design/approve), which creates its build tasks; it can't be moved to %q directly", ErrDesignApproveRequired, toLabel)
}

// DesignGateSuccessTargets returns the design gate label and the labels its
// human success transitions (path nil, "", success or either) lead to.
func DesignGateSuccessTargets(labels []gen.WorkflowLabel, transitions []gen.WorkflowTransition) (string, map[string]bool) {
	gate, ok := DesignGateLabel(labels)
	if !ok {
		return "", nil
	}
	targets := map[string]bool{}
	for _, t := range transitions {
		if t.FromLabel != gate || t.TriggerType != "human" {
			continue
		}
		if t.Path != nil && *t.Path != "" && *t.Path != "success" && *t.Path != "either" {
			continue
		}
		targets[t.ToLabel] = true
	}
	return gate, targets
}
