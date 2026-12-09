package providers

import (
	"fmt"
	"strings"

	"github.com/myinisjap/agent-task-editor/backend/internal/agent"
)

// writeDesignSections renders the DESIGN OUTPUT CONTRACT and CURRENT DESIGN
// sections of a design run. No-op for build runs.
func writeDesignSections(b *strings.Builder, input agent.RunInput) {
	if input.DesignOutDir == "" {
		return
	}
	prefilled := input.CurrentDesign != nil && len(input.CurrentDesign.Files) > 0

	b.WriteString("DESIGN OUTPUT CONTRACT:\n")
	fmt.Fprintf(b, "This is a design run, not a build run. Write ALL design output into this directory: %s\n", input.DesignOutDir)
	b.WriteString("(also available as the environment variable $DESIGN_OUT). It is outside the repo checkout.\n")
	if prefilled {
		b.WriteString("It is already pre-filled with the files of the current design (listed below): edit those files rather than rewriting them, and delete files that no longer apply.\n")
	} else {
		b.WriteString("It starts empty.\n")
	}
	b.WriteString("\nRepo checkouts (READ-ONLY, default branch; do not try to modify them):\n")
	for i, c := range input.DesignCheckouts {
		mark := ""
		if i == 0 {
			mark = " (design repo)"
		}
		fmt.Fprintf(b, "- %s%s: %s\n", stripSourceCommentsMarker(c.RepoName), mark, c.Dir)
	}
	if len(input.DesignCheckouts) > 1 {
		b.WriteString("Every repo above can be read; tasks may target any of them.\n")
	}
	b.WriteString("\nDo NOT create git commits, branches or pull requests. Nothing outside DESIGN_OUT is kept.\n")
	b.WriteString("\nFile rules (violations fail the run):\n")
	fmt.Fprintf(b, "- The main document is `%s`. Add supporting files (mockups, diagrams, notes) as needed.\n", agent.DesignMainDoc)
	b.WriteString("- Relative paths only: no absolute paths, no `..`, no symlinks.\n")
	fmt.Fprintf(b, "- Allowed extensions: %s (plus the reserved `%s`).\n", strings.Join(agent.DesignAllowedExts, " "), agent.DesignTasksFile)
	fmt.Fprintf(b, "- At most %d files, %d MiB per file, %d MiB in total.\n", agent.DesignMaxFiles, agent.DesignMaxFileBytes>>20, agent.DesignMaxTotalBytes>>20)
	fmt.Fprintf(b, "\nOptionally write `%s` listing the build tasks that implement the design:\n\n", agent.DesignTasksFile)
	b.WriteString("```yaml\n")
	b.WriteString("target_hint: work            # optional; UI default still comes from the workflow\n")
	b.WriteString("tasks:\n")
	b.WriteString("  - id: T1\n")
	b.WriteString("    title: Add design tables and workflow kind\n")
	b.WriteString("    type: feature\n")
	b.WriteString("    phase: Foundations\n")
	b.WriteString("    repo: agent-task-editor   # optional, name or id; must be the design repo or a related repo\n")
	b.WriteString("    # also_touches: [other-repo]  # only when this change can't be split per repo\n")
	b.WriteString("    depends_on: []\n")
	b.WriteString("    file_scope: [\"backend/internal/storage/**\"]\n")
	b.WriteString("    implements: [\"spec.md#data-model\"]\n")
	b.WriteString("    description: |\n")
	b.WriteString("      What to build, acceptance criteria, and which section of the design to follow.\n")
	b.WriteString("```\n\n")
	b.WriteString("tasks.yaml rules:\n")
	b.WriteString("- Task ids are unique; every `depends_on` id exists and the dependencies form no cycle.\n")
	fmt.Fprintf(b, "- At most %d tasks; each description at most %d KiB.\n", agent.DesignMaxTasks, agent.DesignMaxTaskDescBytes>>10)
	b.WriteString("- Unknown keys are rejected (e.g. `depends-on` instead of `depends_on`).\n")
	b.WriteString("- `repo` must be the design repo or one of the related repos listed above.\n")
	b.WriteString("- If the change spans repos, write one task per repo (each with its own `repo`) and order them with `depends_on` (e.g. the API change before the client change); cross-repo dependencies are fine.\n")
	b.WriteString("- Use `also_touches` only when a change cannot be split per repo, and give a one-line reason in the description.\n")
	fmt.Fprintf(b, "- `%s` is optional: omit it for a docs-only design.\n", agent.DesignTasksFile)
	b.WriteString("\nSignal completion as usual when the design is finished.\n\n---\n\n")

	if prefilled {
		fmt.Fprintf(b, "CURRENT DESIGN (revision %d):\n", input.CurrentDesign.Number)
		b.WriteString("These files are already copied into DESIGN_OUT:\n")
		for _, f := range input.CurrentDesign.Files {
			fmt.Fprintf(b, "- %s (%s, %d bytes)\n", stripSourceCommentsMarker(f.Path), f.Kind, f.Size)
		}
		b.WriteString("\n---\n\n")
	}
	writeDesignKitSection(b, input)
}

// writeDesignKitSection lists the design-kit files of a design run.
func writeDesignKitSection(b *strings.Builder, input agent.RunInput) {
	if input.DesignOutDir == "" || len(input.DesignKit) == 0 {
		return
	}
	b.WriteString("DESIGN KIT:\n")
	b.WriteString("These files define the real app's design tokens (colours, spacing, typography). Read them and inline the relevant tokens (CSS custom properties, Tailwind theme values) directly into your HTML mockups so they look like the real app. There is no build step: copy what you need into each mockup; do not link to these files.\n")
	for _, f := range input.DesignKit {
		fmt.Fprintf(b, "- %s: %s\n", stripSourceCommentsMarker(f.RepoName), stripSourceCommentsMarker(f.Path))
	}
	b.WriteString("\n---\n\n")
}
