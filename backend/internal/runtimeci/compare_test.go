package runtimeci

import (
	"testing"

	"github.com/myinisjap/agent-task-editor/backend/internal/agent/runtime"
)

func civ(lang, v, wfl, job string) CIVersion {
	c := CIVersion{Lang: lang, Version: v, Source: Source{Workflow: wfl, Job: job}}
	if v == "" {
		c.Reason = "expression/matrix"
	}
	return c
}

func TestCompare(t *testing.T) {
	tests := []struct {
		name string
		pins []runtime.Pin
		ci   []CIVersion
		want Status
		msg  string
	}{
		{"ok", []runtime.Pin{{ID: "node", Version: "22"}}, []CIVersion{civ("node", "22", "ci.yml", "Frontend")}, StatusOK, ""},
		{"mismatch", []runtime.Pin{{ID: "node", Version: "26"}}, []CIVersion{civ("node", "22", "ci.yml", "Frontend")}, StatusMismatch, "node: pinned 26, CI uses 22 (ci.yml: Frontend job)"},
		{"go mismatch", []runtime.Pin{{ID: "go", Version: "1.26"}}, []CIVersion{civ("go", "1.27", "ci.yml", "b")}, StatusMismatch, "go: pinned 1.26, CI uses 1.27 (ci.yml: b job)"},
		{"go patch ok", []runtime.Pin{{ID: "go", Version: "1.27"}}, []CIVersion{civ("go", "1.27", "ci.yml", "b")}, StatusOK, ""},
		{"go pin patch ok", []runtime.Pin{{ID: "go", Version: "1.27.4"}}, []CIVersion{civ("go", "1.27", "ci.yml", "b")}, StatusOK, ""},
		{"multi match one", []runtime.Pin{{ID: "node", Version: "24"}}, []CIVersion{civ("node", "22", "ci.yml", "a"), civ("node", "24", "ci.yml", "b")}, StatusOK, ""},
		{"multi none", []runtime.Pin{{ID: "node", Version: "26"}}, []CIVersion{civ("node", "22", "ci.yml", "a"), civ("node", "24", "ci.yml", "b")}, StatusMismatch, "node: pinned 26, CI uses 22, 24 (ci.yml: a job; ci.yml: b job)"},
		{"all unknown", []runtime.Pin{{ID: "node", Version: "22"}}, []CIVersion{civ("node", "", "ci.yml", "Build")}, StatusUnknown, "node: couldn't determine CI version (ci.yml: Build job: expression/matrix)"},
		{"unparseable pin", []runtime.Pin{{ID: "node", Version: "lts"}}, []CIVersion{civ("node", "22", "ci.yml", "a")}, StatusUnknown, ""},
		{"no pins", nil, []CIVersion{civ("node", "22", "ci.yml", "a")}, StatusNotApplicable, ""},
		{"python only", []runtime.Pin{{ID: "python", Version: "3.12"}}, []CIVersion{civ("node", "22", "ci.yml", "a")}, StatusNotApplicable, ""},
		{"no ci steps", []runtime.Pin{{ID: "node", Version: "22"}}, nil, StatusNotApplicable, ""},
		{"mixed", []runtime.Pin{{ID: "node", Version: "22"}, {ID: "go", Version: "1.26"}}, []CIVersion{civ("node", "22", "ci.yml", "a"), civ("go", "1.27", "ci.yml", "b")}, StatusMismatch, ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			r := Compare(tc.pins, tc.ci)
			if r.Status != tc.want {
				t.Fatalf("status %s want %s: %+v", r.Status, tc.want, r)
			}
			if tc.msg != "" && r.Langs[0].Message != tc.msg {
				t.Fatalf("msg %q want %q", r.Langs[0].Message, tc.msg)
			}
			if tc.want == StatusNotApplicable && r.Reason == "" {
				t.Fatal("reason expected")
			}
		})
	}
	r := Compare([]runtime.Pin{{ID: "node", Version: "26"}}, []CIVersion{civ("node", "22", "ci.yml", "F")})
	if r.Langs[0].Fix != "Change the node pin to 22 or update CI to 26." {
		t.Fatal(r.Langs[0].Fix)
	}
}
