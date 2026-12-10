package health

import (
	"sort"
	"strings"
)

// RepoRuntimeCI is one repo's pins-vs-CI comparison, computed by the caller
// (it needs git reads); this package only renders it. Status is one of
// "ok", "mismatch", "unknown", "not_applicable".
type RepoRuntimeCI struct {
	RepoID   string
	RepoName string
	Status   string
	// Messages/Fixes are the per-language messages and fixes for the
	// mismatching (or undeterminable) languages.
	Messages []string
	Fixes    []string
}

// runtimeCIChecks emits one row per repo whose result is applicable. A
// mismatch is only ever a warning.
func runtimeCIChecks(in Input) []Check {
	repos := append([]RepoRuntimeCI(nil), in.RuntimeCI...)
	sort.SliceStable(repos, func(i, j int) bool {
		if repos[i].RepoName != repos[j].RepoName {
			return repos[i].RepoName < repos[j].RepoName
		}
		return repos[i].RepoID < repos[j].RepoID
	})
	var out []Check
	for _, r := range repos {
		c := Check{ID: "runtime_ci:" + r.RepoID, Name: "Runtime pins vs CI (" + r.RepoName + ")"}
		switch r.Status {
		case "ok":
			c.Status = StatusOK
			c.Detail = "runtime pins match CI"
		case "mismatch":
			c.Status = StatusWarn
			c.Detail = strings.Join(r.Messages, "; ")
			c.Hint = strings.TrimSpace(strings.Join(r.Fixes, " ") + " Edit pins on the Repos page.")
		case "unknown":
			c.Status = StatusInfo
			c.Detail = strings.Join(r.Messages, "; ")
			if c.Detail == "" {
				c.Detail = "couldn't determine CI runtime versions"
			}
			c.Hint = "Use a literal version in setup-node/setup-go or a version file so this can be checked."
		default:
			continue
		}
		out = append(out, c)
	}
	return out
}
