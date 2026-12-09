package providers

import (
	"strings"
	"testing"

	"github.com/myinisjap/agent-task-editor/backend/internal/agent"
)

func designInput() agent.RunInput {
	return agent.RunInput{
		Task:         agent.Task{Title: "Design X"},
		RepoPath:     "/tmp/d/repo",
		DesignOutDir: "/tmp/d/out",
		DesignCheckouts: []agent.DesignCheckout{
			{RepoName: "main", Dir: "/tmp/d/repo"},
			{RepoName: "other", Dir: "/tmp/d/repo-1-other"},
		},
	}
}

func TestDesignPromptContract(t *testing.T) {
	for name, p := range map[string]string{"fresh": buildPrompt(designInput()), "resume": buildResumePrompt(designInput())} {
		for _, want := range []string{"DESIGN OUTPUT CONTRACT", "/tmp/d/out", "$DESIGN_OUT", "tasks.yaml", "depends_on", "- other: /tmp/d/repo-1-other", "spec.md", "It starts empty"} {
			if !strings.Contains(p, want) {
				t.Errorf("%s prompt missing %q", name, want)
			}
		}
		if strings.Contains(p, "CURRENT DESIGN") {
			t.Errorf("%s prompt has CURRENT DESIGN without an index", name)
		}
	}
}

func TestDesignPromptCurrentDesign(t *testing.T) {
	in := designInput()
	in.CurrentDesign = &agent.DesignIndex{Number: 3, Files: []agent.DesignFile{{Path: "spec.md", Kind: "markdown", Size: 12}}}
	p := buildPrompt(in)
	for _, want := range []string{"CURRENT DESIGN (revision 3)", "- spec.md (markdown, 12 bytes)", "pre-filled"} {
		if !strings.Contains(p, want) {
			t.Errorf("missing %q", want)
		}
	}
	// An empty index is treated as no current design.
	in.CurrentDesign = &agent.DesignIndex{Number: 1}
	if strings.Contains(buildPrompt(in), "CURRENT DESIGN") {
		t.Error("empty index rendered")
	}
}

func TestBuildPromptHasNoDesignSections(t *testing.T) {
	p := buildPrompt(agent.RunInput{Task: agent.Task{Title: "T"}})
	if strings.Contains(p, "DESIGN OUTPUT CONTRACT") || strings.Contains(p, "CURRENT DESIGN") {
		t.Error("build prompt contains design sections")
	}
}

func TestWithDesignEnv(t *testing.T) {
	in := designInput()
	in.AgentConfig.Env = map[string]string{"DESIGN_OUT": "/evil"}
	env := withDesignEnv(mergeEnv(nil, in.AgentConfig.Env), in)
	if env[len(env)-1] != "DESIGN_OUT=/tmp/d/out" {
		t.Errorf("DESIGN_OUT must be last so it wins: %v", env)
	}
	if got := withDesignEnv([]string{"A=1"}, agent.RunInput{}); len(got) != 1 {
		t.Errorf("build run env changed: %v", got)
	}
}

func TestDesignPromptKit(t *testing.T) {
	in := designInput()
	if strings.Contains(buildPrompt(in), "DESIGN KIT") {
		t.Error("kit section without files")
	}
	in.DesignKit = []agent.DesignKitFile{{RepoName: "main", Path: "/tmp/d/repo/frontend/src/index.css"}}
	for name, p := range map[string]string{"fresh": buildPrompt(in), "resume": buildResumePrompt(in)} {
		for _, want := range []string{"DESIGN KIT:", "inline the relevant tokens", "- main: /tmp/d/repo/frontend/src/index.css"} {
			if !strings.Contains(p, want) {
				t.Errorf("%s prompt missing %q", name, want)
			}
		}
	}
	in.DesignOutDir = ""
	if strings.Contains(buildPrompt(in), "DESIGN KIT") {
		t.Error("kit section on a build run")
	}
}

func TestDesignPromptReviewComments(t *testing.T) {
	in := designInput()
	in.OpenReviewComments = []agent.ReviewComment{
		{ID: "c1", FilePath: "spec.md", ArtifactPath: "spec.md", StartLine: 3, EndLine: 5, DesignRevisionNumber: 2, QuotedText: "old text", Body: "tighten"},
		{ID: "c2", FilePath: "mock.html", ArtifactPath: "mock.html", Body: "wrong colour"},
	}
	p := buildPrompt(in)
	for _, want := range []string{
		"comments a human left on your design files",
		"[comment_id: c1] design file spec.md (lines 3-5, on revision 2):",
		"[comment_id: c2] design file mock.html (whole file):",
		"→ wrong colour",
	} {
		if !strings.Contains(p, want) {
			t.Errorf("prompt missing %q", want)
		}
	}
}
