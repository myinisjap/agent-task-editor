package runtimeci

import (
	"fmt"
	"sort"
	"strings"

	"github.com/myinisjap/agent-task-editor/backend/internal/agent/runtime"
)

// Status is the outcome of a comparison.
type Status string

const (
	StatusOK            Status = "ok"
	StatusMismatch      Status = "mismatch"
	StatusUnknown       Status = "unknown"
	StatusNotApplicable Status = "not_applicable"
)

// LangResult is the comparison for one language.
type LangResult struct {
	Lang       string      `json:"lang"`
	Pinned     string      `json:"pinned"`
	Status     Status      `json:"status"`
	CIVersions []string    `json:"ci_versions"`
	Message    string      `json:"message"`
	Fix        string      `json:"fix,omitempty"`
	Sources    []CIVersion `json:"-"`
}

// Result is the per-repo comparison.
type Result struct {
	Status Status       `json:"status"`
	Reason string       `json:"reason,omitempty"`
	Langs  []LangResult `json:"langs"`
}

func notApplicable(reason string) Result {
	return Result{Status: StatusNotApplicable, Reason: reason, Langs: []LangResult{}}
}

// Compare checks node/go pins against CI versions.
func Compare(pins []runtime.Pin, ci []CIVersion) Result {
	res := Result{Langs: []LangResult{}}
	comparable := false
	for _, lang := range []string{"node", "go"} {
		var pin *runtime.Pin
		for i := range pins {
			if pins[i].ID == lang {
				pin = &pins[i]
			}
		}
		if pin == nil {
			continue
		}
		comparable = true
		var srcs []CIVersion
		for _, c := range ci {
			if c.Lang == lang {
				srcs = append(srcs, c)
			}
		}
		if len(srcs) == 0 {
			continue
		}
		res.Langs = append(res.Langs, compareLang(lang, pin.Version, srcs))
	}
	if !comparable {
		return notApplicable("no node or go runtime pins")
	}
	if len(res.Langs) == 0 {
		return notApplicable("no setup-node/setup-go steps in CI workflows")
	}
	var anyUnknown, anyOK bool
	res.Status = StatusOK
	for _, l := range res.Langs {
		switch l.Status {
		case StatusMismatch:
			res.Status = StatusMismatch
		case StatusUnknown:
			anyUnknown = true
		case StatusOK:
			anyOK = true
		}
	}
	if res.Status != StatusMismatch {
		switch {
		case anyUnknown:
			res.Status = StatusUnknown
		case anyOK:
			res.Status = StatusOK
		}
	}
	return res
}

func where(s CIVersion) string {
	return fmt.Sprintf("%s: %s job", s.Source.Workflow, s.Source.Job)
}

func compareLang(lang, pin string, srcs []CIVersion) LangResult {
	lr := LangResult{Lang: lang, Pinned: pin, Sources: srcs, CIVersions: []string{}}
	set := map[string]bool{}
	for _, s := range srcs {
		if s.Version != "" {
			set[s.Version] = true
		}
	}
	for v := range set {
		lr.CIVersions = append(lr.CIVersions, v)
	}
	sort.Strings(lr.CIVersions)

	if len(set) == 0 {
		var parts []string
		for _, s := range srcs {
			parts = append(parts, fmt.Sprintf("%s: %s", where(s), s.Reason))
		}
		lr.Status = StatusUnknown
		lr.Message = fmt.Sprintf("%s: couldn't determine CI version (%s)", lang, strings.Join(parts, "; "))
		return lr
	}
	np := normalize(lang, pin)
	if np == "" {
		lr.Status = StatusUnknown
		lr.Message = fmt.Sprintf("%s: couldn't interpret pin %q", lang, pin)
		return lr
	}
	if set[np] {
		lr.Status = StatusOK
		lr.Message = fmt.Sprintf("%s: pinned %s matches CI", lang, pin)
		return lr
	}
	var where_ []string
	for _, s := range srcs {
		if s.Version != "" {
			where_ = append(where_, where(s))
		}
	}
	lr.Status = StatusMismatch
	lr.Message = fmt.Sprintf("%s: pinned %s, CI uses %s (%s)", lang, pin, strings.Join(lr.CIVersions, ", "), strings.Join(where_, "; "))
	lr.Fix = fmt.Sprintf("Change the %s pin to %s or update CI to %s.", lang, strings.Join(lr.CIVersions, " or "), pin)
	return lr
}
