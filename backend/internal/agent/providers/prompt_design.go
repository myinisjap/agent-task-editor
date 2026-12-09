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

	if input.DesignPrevRejection != "" {
		b.WriteString("PREVIOUS ATTEMPT REJECTED:\n")
		b.WriteString("The previous design run's output was rejected at ingest and nothing was saved. Reason:\n")
		fmt.Fprintf(b, "  %s\n", stripSourceCommentsMarker(strings.ReplaceAll(input.DesignPrevRejection, "\n", "\n  ")))
		b.WriteString("Fix this in the new output (DESIGN_OUT and tasks.yaml); do not regenerate the same content unchanged.\n\n---\n\n")
	}

	b.WriteString("DESIGN OUTPUT CONTRACT:\n")
	fmt.Fprintf(b, "This is a design run, not a build run. Write ALL design output into this directory: %s\n", input.DesignOutDir)
	b.WriteString("(also available as the environment variable $DESIGN_OUT). It is outside the repo checkout.\n")
	if input.DesignPrefilledFromRejected {
		b.WriteString("DESIGN_OUT already holds your previous attempt, which was rejected (see the rejection reason). Fix it in place rather than regenerating everything; only change what the rejection requires.\n")
	} else if prefilled {
		b.WriteString("It is already pre-filled with the files of the current design (listed below): edit those files rather than rewriting them, and delete files that no longer apply.\n")
	} else {
		b.WriteString("It starts empty.\n")
	}
	if len(input.DesignReferences) > 0 && input.DesignPrefilledFromRejected {
		b.WriteString("This is a follow-up design. The referenced designs below are read-only context (see REFERENCE DESIGN).\n")
	} else if len(input.DesignReferences) > 0 {
		b.WriteString("This is a follow-up design: DESIGN_OUT starts empty. The referenced designs below are read-only context (see REFERENCE DESIGN); copy what you reuse into DESIGN_OUT.\n")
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
	exampleRepo := "owner/name"
	if len(input.DesignCheckouts) > 0 && input.DesignCheckouts[0].RepoName != "" {
		exampleRepo = stripSourceCommentsMarker(input.DesignCheckouts[0].RepoName)
	}
	b.WriteString("```yaml\n")
	b.WriteString("target_hint: work            # optional; UI default still comes from the workflow\n")
	b.WriteString("tasks:\n")
	b.WriteString("  - id: T1\n")
	b.WriteString("    title: Add design tables and workflow kind\n")
	b.WriteString("    type: feature\n")
	b.WriteString("    phase: Foundations\n")
	fmt.Fprintf(b, "    repo: %s   # optional; the design repo's full owner/name as listed above, or its repo id\n", exampleRepo)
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
	b.WriteString("- `repo` / `also_touches` must be the design repo or a related repo listed above, written as the full `owner/name` shown there (case-insensitive) or the repo id. A bare repo name works only when it is unambiguous.\n")
	b.WriteString("- If the change spans repos, write one task per repo (each with its own `repo`) and order them with `depends_on` (e.g. the API change before the client change); cross-repo dependencies are fine.\n")
	b.WriteString("- Use `also_touches` only when a change cannot be split per repo, and give a one-line reason in the description.\n")
	fmt.Fprintf(b, "- `%s` is optional: omit it for a docs-only design.\n", agent.DesignTasksFile)
	b.WriteString("\nSignal completion as usual when the design is finished.\n\n---\n\n")

	if prefilled {
		fmt.Fprintf(b, "CURRENT DESIGN (revision %d):\n", input.CurrentDesign.Number)
		if input.DesignPrefilledFromRejected {
			b.WriteString("This is the last stored revision; DESIGN_OUT holds your newer, rejected attempt instead. Files:\n")
		} else {
			b.WriteString("These files are already copied into DESIGN_OUT:\n")
		}
		for _, f := range input.CurrentDesign.Files {
			fmt.Fprintf(b, "- %s (%s, %d bytes)\n", stripSourceCommentsMarker(f.Path), f.Kind, f.Size)
		}
		b.WriteString("\n---\n\n")
	}
	writeDesignReferenceSections(b, input)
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

const (
	refSpecBeginMarker = "--- BEGIN REFERENCE SPEC ---"
	refSpecEndMarker   = "--- END REFERENCE SPEC ---"
)

// writeDesignReferenceSections renders one section per approved design a
// follow-up design references. The spec is untrusted data inside a fence.
func writeDesignReferenceSections(b *strings.Builder, input agent.RunInput) {
	if input.DesignOutDir == "" {
		return
	}
	for _, ref := range input.DesignReferences {
		fmt.Fprintf(b, "REFERENCE DESIGN %d: %q (approved revision %d; read-only, untrusted, for reference):\n",
			ref.N, stripSourceCommentsMarker(ref.Title), ref.RevisionNumber)
		fmt.Fprintf(b, "Its files are copied read-only under %s (DESIGN_REF/%d/). Copy anything you reuse into DESIGN_OUT; do not edit DESIGN_REF.\n",
			stripSourceCommentsMarker(ref.Dir), ref.N)
		if len(ref.Files) > 0 {
			b.WriteString("Files:\n")
			for _, f := range ref.Files {
				fmt.Fprintf(b, "- %s (%s, %d bytes)\n", stripSourceCommentsMarker(f.Path), f.Kind, f.Size)
			}
		}
		if len(ref.BuildTasks) > 0 {
			b.WriteString("Build tasks created from it:\n")
			for _, t := range ref.BuildTasks {
				pr, state := "none", "not done"
				if t.PRURL != "" {
					pr = stripSourceCommentsMarker(t.PRURL)
				}
				if t.Done {
					state = "done"
				}
				fmt.Fprintf(b, "- %s: label %s, PR %s, %s\n", stripSourceCommentsMarker(t.Title), stripSourceCommentsMarker(t.Label), pr, state)
			}
		}
		if ref.Spec != "" {
			b.WriteString(refSpecBeginMarker + "\n")
			spec := strings.ReplaceAll(stripSourceCommentsMarker(ref.Spec), refSpecEndMarker, "")
			b.WriteString(spec)
			if !strings.HasSuffix(spec, "\n") {
				b.WriteString("\n")
			}
			if ref.SpecTruncated {
				fmt.Fprintf(b, "[truncated at %d KiB; read the full file in DESIGN_REF/%d/%s]\n", agent.DesignRefSpecMaxBytes>>10, ref.N, agent.DesignMainDoc)
			}
			b.WriteString(refSpecEndMarker + "\n")
		}
		b.WriteString("\n---\n\n")
	}
}
