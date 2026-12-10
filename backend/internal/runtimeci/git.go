package runtimeci

import (
	"context"
	"os"
	"path"
	"strings"

	"github.com/myinisjap/agent-task-editor/backend/internal/agent"
	"github.com/myinisjap/agent-task-editor/backend/internal/agent/runtime"
	"github.com/myinisjap/agent-task-editor/backend/internal/gitcmd"
)

const (
	maxWorkflowFiles = 50
	maxFileBytes     = 256 * 1024
)

// CheckRepo reads the default branch's workflows via git objects (read-only,
// no network) and compares them with the repo's pins.
func CheckRepo(ctx context.Context, repoPath, runtimeLanguagesJSON string) Result {
	pins, err := runtime.ParsePins(runtimeLanguagesJSON)
	if err != nil {
		return notApplicable("invalid pins")
	}
	if len(pins) == 0 {
		return notApplicable("no runtime pins")
	}
	hasLang := false
	for _, p := range pins {
		if p.ID == "node" || p.ID == "go" {
			hasLang = true
		}
	}
	if !hasLang {
		return notApplicable("no node or go runtime pins")
	}
	if repoPath == "" {
		return notApplicable("no local checkout")
	}
	if st, err := os.Stat(repoPath); err != nil || !st.IsDir() {
		return notApplicable("no local checkout")
	}
	_, sha, err := agent.DefaultBranchSHA(ctx, repoPath)
	if err != nil || !gitcmd.IsValidRef(sha) {
		return Result{Status: StatusUnknown, Reason: "couldn't resolve default branch", Langs: []LangResult{}}
	}
	read := func(p string) ([]byte, bool) {
		out, err := gitcmd.Output(ctx, repoPath, "show", sha+":"+p)
		if err != nil || len(out) > maxFileBytes {
			return nil, false
		}
		return out, true
	}
	listing, err := gitcmd.Output(ctx, repoPath, "ls-tree", "--name-only", sha, "--", ".github/workflows/")
	if err != nil {
		return notApplicable("no GitHub Actions workflows on default branch")
	}
	var files []string
	for _, f := range strings.Split(string(listing), "\n") {
		f = strings.TrimSpace(f)
		if strings.HasSuffix(f, ".yml") || strings.HasSuffix(f, ".yaml") {
			files = append(files, f)
		}
	}
	if len(files) == 0 {
		return notApplicable("no GitHub Actions workflows on default branch")
	}
	if len(files) > maxWorkflowFiles {
		files = files[:maxWorkflowFiles]
	}
	var ci []CIVersion
	for _, f := range files {
		base := path.Base(f)
		data, ok := read(f)
		if !ok {
			continue
		}
		vs, err := ParseWorkflow(base, data, read)
		if err != nil {
			for _, lang := range []string{"node", "go"} {
				ci = append(ci, CIVersion{Lang: lang, Reason: "couldn't parse " + base, Source: Source{Workflow: base, Job: "?"}})
			}
			continue
		}
		ci = append(ci, vs...)
	}
	return Compare(pins, ci)
}
