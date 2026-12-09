package design

import (
	"errors"
	"strings"
	"testing"
)

func sp(s string) *string   { return &s }
func bp(b bool) *bool       { return &b }
func ip(v []int64) *[]int64 { return &v }

func base() []Proposed {
	r := "r1"
	return []Proposed{
		{Ordinal: 2, Title: "B", Type: "feature", DependsOn: []int64{1}},
		{Ordinal: 1, Title: "A", Type: "feature", RepoID: &r, FileScope: []string{"a.go"}},
		{Ordinal: 3, Title: "C", Type: "chore", DependsOn: []int64{1, 2}},
	}
}

func TestPlanApproval(t *testing.T) {
	ss := func(s ...string) *[]string { return &s }
	cases := []struct {
		name string
		in   []ApproveTaskInput
		want string // error substring; "" = ok
		n    int
	}{
		{"defaults", nil, "", 3},
		{"exclude leaf", []ApproveTaskInput{{Ordinal: 3, Include: bp(false)}}, "", 2},
		{"depends on excluded", []ApproveTaskInput{{Ordinal: 1, Include: bp(false)}}, "T2 depends on T1, which is excluded", 0},
		{"excluded edge dropped", []ApproveTaskInput{{Ordinal: 1, Include: bp(false)},
			{Ordinal: 2, DependsOn: ip([]int64{})}, {Ordinal: 3, DependsOn: ip([]int64{2})}}, "", 2},
		{"unknown ordinal", []ApproveTaskInput{{Ordinal: 9}}, "T9 is not in this revision", 0},
		{"duplicate", []ApproveTaskInput{{Ordinal: 1}, {Ordinal: 1}}, "duplicate", 0},
		{"self dep", []ApproveTaskInput{{Ordinal: 1, DependsOn: ip([]int64{1})}}, "itself", 0},
		{"cycle", []ApproveTaskInput{{Ordinal: 1, DependsOn: ip([]int64{3})}}, "cycle", 0},
		{"replace edges", []ApproveTaskInput{{Ordinal: 3, DependsOn: ip([]int64{2})}}, "", 3},
		{"related primary rejected", []ApproveTaskInput{{Ordinal: 1, RelatedRepoIDs: ss("r1")}}, "primary", 0},
		{"empty related", []ApproveTaskInput{{Ordinal: 1, RelatedRepoIDs: ss("")}}, "empty", 0},
		{"empty title", []ApproveTaskInput{{Ordinal: 1, Title: sp("  ")}}, "title", 0},
		{"long desc", []ApproveTaskInput{{Ordinal: 1, Description: sp(strings.Repeat("x", MaxTaskDescBytes+1))}}, "description", 0},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, err := PlanApproval(base(), c.in, "design")
			if c.want != "" {
				if err == nil || !strings.Contains(err.Error(), c.want) || !errors.Is(err, ErrInvalidApproval) {
					t.Fatalf("err=%v want %q", err, c.want)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if len(got) != c.n {
				t.Fatalf("n=%d want %d", len(got), c.n)
			}
			for i := 1; i < len(got); i++ {
				if got[i-1].Ordinal >= got[i].Ordinal {
					t.Fatal("not ordinal ordered")
				}
			}
		})
	}
}

func TestPlanApprovalRepoAndRelated(t *testing.T) {
	p := []Proposed{{Ordinal: 1, Title: "A", RelatedRepoIDs: []string{"x", "x", "y"}},
		{Ordinal: 2, Title: "B", RepoID: sp("r1")}}
	got, err := PlanApproval(p, nil, "design")
	if err != nil {
		t.Fatal(err)
	}
	if got[0].RepoID != "design" || got[1].RepoID != "r1" {
		t.Fatalf("repos %q %q", got[0].RepoID, got[1].RepoID)
	}
	if len(got[0].RelatedRepoIDs) != 2 {
		t.Fatalf("related %v", got[0].RelatedRepoIDs)
	}
	got, err = PlanApproval(p, []ApproveTaskInput{{Ordinal: 1, RepoID: sp("r2")}}, "design")
	if err != nil || got[0].RepoID != "r2" {
		t.Fatalf("%v %v", got, err)
	}
}

func TestPlanApprovalRepoSwapsWithAlsoTouches(t *testing.T) {
	p := []Proposed{{Ordinal: 1, Title: "A", RelatedRepoIDs: []string{"B"}}}
	got, err := PlanApproval(p, []ApproveTaskInput{{Ordinal: 1, RepoID: sp("B")}}, "design")
	if err != nil {
		t.Fatal(err)
	}
	if got[0].RepoID != "B" || len(got[0].RelatedRepoIDs) != 1 || got[0].RelatedRepoIDs[0] != "design" {
		t.Fatalf("got %q %v", got[0].RepoID, got[0].RelatedRepoIDs)
	}
	rel := []string{"B"}
	_, err = PlanApproval(p, []ApproveTaskInput{{Ordinal: 1, RepoID: sp("B"), RelatedRepoIDs: &rel}}, "design")
	if err == nil {
		t.Fatal("explicit override containing primary must error")
	}
}
