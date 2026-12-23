package workflow

import (
	"strings"
	"testing"

	"github.com/myinisjap/agent-task-editor/backend/internal/storage/gen"
)

func dl(name string, terminal, gate bool, autonomy string) gen.WorkflowLabel {
	l := gen.WorkflowLabel{Name: name, AutonomyMode: autonomy}
	if terminal {
		l.IsTerminal = 1
	}
	if gate {
		l.DesignGate = 1
	}
	return l
}

func dt(from, to, trig string, path *string) gen.WorkflowTransition {
	return gen.WorkflowTransition{FromLabel: from, ToLabel: to, TriggerType: trig, Path: path}
}

func TestValidateDesignWorkflow(t *testing.T) {
	failure := "failure"
	str := func(s string) *string { return &s }
	goodLabels := []gen.WorkflowLabel{dl("draft", false, false, "ask"), dl("review", false, true, "ask"), dl("approved", true, false, "ask")}
	goodTr := []gen.WorkflowTransition{dt("draft", "review", "agent", nil), dt("review", "approved", "human", nil), dt("review", "draft", "human", &failure)}
	buildTarget := &DesignTarget{Kind: "build", Labels: []gen.WorkflowLabel{dl("work", false, false, ""), dl("done", true, false, "")}}

	tests := []struct {
		name    string
		kind    string
		labels  []gen.WorkflowLabel
		tr      []gen.WorkflowTransition
		twf, tl *string
		target  *DesignTarget
		wantErr string
	}{
		{"valid", "design", goodLabels, goodTr, nil, nil, nil, ""},
		{"valid with target", "design", goodLabels, goodTr, str("w1"), str("work"), buildTarget, ""},
		{"build plain", "build", []gen.WorkflowLabel{dl("a", false, false, "")}, nil, nil, nil, nil, ""},
		{"empty kind is build", "", []gen.WorkflowLabel{dl("a", false, false, "")}, nil, nil, nil, nil, ""},
		{"invalid kind", "bogus", goodLabels, goodTr, nil, nil, nil, "invalid workflow kind"},
		{"no gate", "design", []gen.WorkflowLabel{dl("a", false, false, ""), dl("z", true, false, "")}, nil, nil, nil, nil, "found none"},
		{"two gates", "design", []gen.WorkflowLabel{dl("a", false, true, ""), dl("b", false, true, ""), dl("z", true, false, "")}, nil, nil, nil, nil, "found 2"},
		{"gate terminal", "design", []gen.WorkflowLabel{dl("a", true, true, "")}, nil, nil, nil, nil, "must not be terminal"},
		{"gate edge agent", "design", goodLabels, []gen.WorkflowTransition{dt("review", "approved", "agent", nil)}, nil, nil, nil, "human-only"},
		{"gate edge both", "design", goodLabels, []gen.WorkflowTransition{dt("review", "approved", "both", nil)}, nil, nil, nil, "human-only"},
		{"gate edge non-terminal", "design", goodLabels, []gen.WorkflowTransition{dt("review", "draft", "human", nil)}, nil, nil, nil, "terminal label"},
		{"gate only failure edge", "design", goodLabels, []gen.WorkflowTransition{dt("review", "draft", "human", &failure)}, nil, nil, nil, "needs a human success"},
		{"gate autonomy auto", "design", []gen.WorkflowLabel{dl("review", false, true, "auto"), dl("approved", true, false, "")}, []gen.WorkflowTransition{dt("review", "approved", "human", nil)}, nil, nil, nil, "always ask"},
		{"design_gate on build", "build", []gen.WorkflowLabel{dl("a", false, true, "")}, nil, nil, nil, nil, "only allowed on design"},
		{"target is design", "design", goodLabels, goodTr, str("w1"), nil, &DesignTarget{Kind: "design"}, "must be a build"},
		{"target not found", "design", goodLabels, goodTr, str("w1"), nil, nil, "target workflow not found"},
		{"target label missing", "design", goodLabels, goodTr, str("w1"), str("nope"), buildTarget, "not found in target"},
		{"target label terminal", "design", goodLabels, goodTr, str("w1"), str("done"), buildTarget, "must not be terminal"},
		{"target label without workflow", "design", goodLabels, goodTr, nil, str("work"), nil, "requires a target workflow"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			err := ValidateDesignWorkflow(tc.kind, tc.labels, tc.tr, tc.twf, tc.tl, tc.target)
			if tc.wantErr == "" {
				if err != nil {
					t.Fatalf("unexpected error: %v", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("err = %v, want containing %q", err, tc.wantErr)
			}
		})
	}
}

func TestDesignGateLabel(t *testing.T) {
	if _, ok := DesignGateLabel([]gen.WorkflowLabel{dl("a", false, false, "")}); ok {
		t.Fatal("want no gate")
	}
	if n, ok := DesignGateLabel([]gen.WorkflowLabel{dl("a", false, false, ""), dl("g", false, true, "")}); !ok || n != "g" {
		t.Fatalf("got %q %v", n, ok)
	}
}

func TestDesignGateSuccessTargets(t *testing.T) {
	failure := "failure"
	labels := []gen.WorkflowLabel{dl("draft", false, false, ""), dl("review", false, true, ""), dl("approved", true, false, "")}
	tr := []gen.WorkflowTransition{dt("draft", "review", "agent", nil), dt("review", "approved", "human", nil), dt("review", "draft", "human", &failure)}
	gate, targets := DesignGateSuccessTargets(labels, tr)
	if gate != "review" || len(targets) != 1 || !targets["approved"] {
		t.Fatalf("%q %v", gate, targets)
	}
	if g, _ := DesignGateSuccessTargets(labels[:1], tr); g != "" {
		t.Fatal(g)
	}
}
