package providers

import (
	"strings"

	"github.com/myinisjap/agent-task-editor/backend/internal/agent"
)

type promptPart struct {
	Name  string
	Bytes int
}

// promptPartSizes measures the main contributors to the prompt so an
// over-limit failure can name the biggest one.
func promptPartSizes(input agent.RunInput) []promptPart {
	section := func(w func(*strings.Builder, agent.RunInput)) int {
		var b strings.Builder
		w(&b, input)
		return b.Len()
	}
	parts := []promptPart{
		{"task description", len(input.Task.Description)},
		{"agent notes", len(input.Task.AgentNotes)},
		{"source comments", section(writeSourceCommentsSection)},
		{"PR diff", section(writePRReviewSection)},
		{"feedback", section(writeFeedbackSection)},
		{"review comments", section(writeReviewCommentsSection)},
		{"human decisions", section(writeHumanDecisionsSection)},
		{"repo lessons", section(writeRepoLessonsSection)},
		{"repo map", len(input.RepoMap)},
		{"design context", len(input.DesignContext) + len(input.ChangeSet) + len(input.CrossRepoSubtasks)},
		{"system prompt", len(buildSystemPrompt(input))},
	}
	return parts
}

// biggestPromptPart returns the largest measured part.
func biggestPromptPart(input agent.RunInput) promptPart {
	var best promptPart
	for _, p := range promptPartSizes(input) {
		if p.Bytes > best.Bytes {
			best = p
		}
	}
	return best
}
