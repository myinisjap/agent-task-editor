package providers

import (
	"fmt"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/myinisjap/agent-task-editor/backend/internal/agent"
)

const (
	// sourceCommentsBudgetBytes caps the rendered source-comments section so a
	// long thread (or many large webhook repeats) cannot push the prompt past
	// the command-line limit.
	sourceCommentsBudgetBytes = 24 * 1024
	// sourceCommentMaxBytes caps one comment body.
	sourceCommentMaxBytes = 4 * 1024
)

// isAutomaticAuthor reports whether a source comment came from a machine:
// an intake webhook endpoint ("intake:<name>") or a bot account.
func isAutomaticAuthor(author string) bool {
	return strings.HasPrefix(author, "intake:") || strings.HasSuffix(author, "[bot]")
}

func sourceCommentSortKey(c agent.SourceComment) string {
	if c.LastSeenAt != "" {
		return c.LastSeenAt
	}
	return c.CreatedAt
}

// shortenUTF8 cuts s to at most max bytes on a rune boundary.
func shortenUTF8(s string, max int) string {
	if len(s) <= max {
		return s
	}
	cut := max
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut]
}

func renderSourceComment(c agent.SourceComment) string {
	body := stripSourceCommentsMarker(c.Body)
	if len(body) > sourceCommentMaxBytes {
		shown := shortenUTF8(body, sourceCommentMaxBytes)
		body = fmt.Sprintf("%s… [shortened: %d of %d bytes shown; full text on the task page]", shown, len(shown), len(body))
	}
	head := fmt.Sprintf("@%s (%s)", stripSourceCommentsMarker(c.Author), c.CreatedAt)
	if c.RepeatCount > 1 {
		last := c.LastSeenAt
		if last == "" {
			last = c.CreatedAt
		}
		head += fmt.Sprintf(" (seen %d times, last at %s)", c.RepeatCount, last)
	}
	return head + ":\n" + body + "\n\n"
}

// selectSourceComments picks the comments that fit the budget: human ones
// first, then automatic ones, each group newest first. The newest human
// comment is always tried. It returns the chosen comments (humans first, each
// group newest first) and how many humans and automatic ones were left out.
func selectSourceComments(all []agent.SourceComment) (chosen []agent.SourceComment, omitHuman, omitAuto int) {
	var humans, autos []agent.SourceComment
	for _, c := range all {
		if isAutomaticAuthor(c.Author) {
			autos = append(autos, c)
		} else {
			humans = append(humans, c)
		}
	}
	newestFirst := func(s []agent.SourceComment) {
		sort.SliceStable(s, func(i, j int) bool { return sourceCommentSortKey(s[i]) > sourceCommentSortKey(s[j]) })
	}
	newestFirst(humans)
	newestFirst(autos)
	used := 0
	pick := func(group []agent.SourceComment) (picked []agent.SourceComment, omitted int) {
		for _, c := range group {
			n := len(fmt.Sprintf("%d. ", len(chosen)+len(picked)+1)) + len(renderSourceComment(c))
			if used+n > sourceCommentsBudgetBytes {
				omitted++
				continue
			}
			used += n
			picked = append(picked, c)
		}
		return
	}
	var h, a []agent.SourceComment
	h, omitHuman = pick(humans)
	chosen = append(chosen, h...)
	a, omitAuto = pick(autos)
	chosen = append(chosen, a...)
	return chosen, omitHuman, omitAuto
}
