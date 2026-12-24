package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"github.com/myinisjap/agent-task-editor/backend/internal/boardlink"
	"log/slog"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/myinisjap/agent-task-editor/backend/internal/storage/gen"
)

// DESIGN CONTEXT prompt section (Design workflow spec 6.3). Build tasks created
// from an approved design get a bounded, fenced, untrusted excerpt of that
// design at the top of every run's prompt.

const (
	designContextMaxSpecBytes = 24 << 10
	designContextBegin        = "--- BEGIN DESIGN ---"
	designContextEnd          = "--- END DESIGN ---"
	designContextMaxMockups   = 30
	designContextTitleMax     = 120
	designContextDriftCheck   = "This task was planned in a design approved before earlier tasks merged. Check that the files and APIs it names still match the code; if they don't, adapt and explain the difference in your notes."
)

// DesignContext is the input to RenderDesignContext. All strings are untrusted.
type DesignContext struct {
	Title          string
	RevisionNumber int64
	Description    string   // proposed task description (tasks.yaml)
	Implements     []string // artifact_refs of the matched proposed task; nil = unmatched
	SpecMarkdown   string   // spec.md of the revision
	Mockups        []string // html/image artifact paths
	SavedPath      string   // repo path when saved, else ""
	DesignURL      string   // ate URL, or ""
	DesignTaskID   string
}

func sanitizeDesignContext(s string) string {
	forbidden := append([]string{designContextBegin, designContextEnd}, changeSetForbidden...)
	for {
		before := s
		for _, m := range forbidden {
			s = strings.ReplaceAll(s, m, "")
		}
		if s == before {
			return s
		}
	}
}

func normSpecRef(file string) string { return strings.TrimPrefix(file, "./") }

func splitRef(ref string) (file, anchor string) {
	file, anchor, _ = strings.Cut(strings.TrimSpace(ref), "#")
	return normSpecRef(file), anchor
}

func headingSlug(s string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(strings.TrimSpace(s)) {
		switch {
		case unicode.IsLetter(r) || unicode.IsDigit(r) || r == '-' || r == '_':
			b.WriteRune(r)
		case r == ' ':
			b.WriteByte('-')
		}
	}
	return b.String()
}

type specSection struct {
	level, start, end int // line range [start,end)
	text              string
}

func parseSpecSections(md string) ([]string, []specSection) {
	lines := strings.Split(md, "\n")
	var secs []specSection
	fence := ""
	for i, ln := range lines {
		t := strings.TrimSpace(ln)
		if fence != "" {
			if strings.HasPrefix(t, fence) {
				fence = ""
			}
			continue
		}
		if strings.HasPrefix(t, "```") || strings.HasPrefix(t, "~~~") {
			fence = t[:3]
			continue
		}
		lv := 0
		for lv < len(ln) && ln[lv] == '#' {
			lv++
		}
		if lv >= 1 && lv <= 6 && len(ln) > lv && ln[lv] == ' ' {
			secs = append(secs, specSection{level: lv, start: i, text: strings.TrimSpace(ln[lv+1:])})
		}
	}
	for i := range secs {
		secs[i].end = len(lines)
		for j := i + 1; j < len(secs); j++ {
			if secs[j].level <= secs[i].level {
				secs[i].end = secs[j].start
				break
			}
		}
	}
	return lines, secs
}

func sectionMatches(h, anchor string) bool {
	a := strings.TrimSpace(anchor)
	if a == "" {
		return false
	}
	if headingSlug(h) == strings.ToLower(a) || strings.EqualFold(h, a) {
		return true
	}
	// leading section number: "6.3" matches "6.3 Title" / "6.3. Title"
	if first, _, _ := strings.Cut(h, " "); strings.TrimRight(first, ".") == strings.TrimRight(a, ".") && strings.ContainsAny(a, "0123456789") {
		return true
	}
	return false
}

// extractSpecSections returns the spec.md sections named by refs (in order,
// de-duplicated) and the anchors that matched no heading.
func extractSpecSections(md string, refs []string) (string, []string) {
	lines, secs := parseSpecSections(md)
	var out []string
	var missing []string
	var taken [][2]int
	covered := func(s, e int) bool {
		for _, t := range taken {
			if s >= t[0] && e <= t[1] {
				return true
			}
		}
		return false
	}
	for _, ref := range refs {
		file, anchor := splitRef(ref)
		if file != DesignMainDoc {
			continue
		}
		if anchor == "" {
			if !covered(0, len(lines)) {
				out = append(out, md)
				taken = append(taken, [2]int{0, len(lines)})
			}
			continue
		}
		found := false
		for _, s := range secs {
			if !sectionMatches(s.text, anchor) {
				continue
			}
			found = true
			if !covered(s.start, s.end) {
				out = append(out, strings.TrimRight(strings.Join(lines[s.start:s.end], "\n"), "\n"))
				taken = append(taken, [2]int{s.start, s.end})
			}
			break
		}
		if !found {
			missing = append(missing, anchor)
		}
	}
	return strings.Join(out, "\n\n"), missing
}

func capBytes(s string, n int) (string, bool) {
	if len(s) <= n {
		return s, false
	}
	s = s[:n]
	for len(s) > 0 && !utf8.ValidString(s) {
		s = s[:len(s)-1]
	}
	return s, true
}

func isMockupRef(f string) bool {
	switch strings.ToLower(f[strings.LastIndex(f, ".")+1:]) {
	case "html", "htm", "png", "jpg", "jpeg", "gif", "svg", "webp":
		return strings.Contains(f, ".")
	}
	return false
}

// RenderDesignContext renders the fenced section; "" never (callers decide).
func RenderDesignContext(c DesignContext) string {
	san := sanitizeDesignContext
	title := truncRunes(collapseWS(san(c.Title)), designContextTitleMax)
	var b strings.Builder
	fmt.Fprintf(&b, "DESIGN CONTEXT (approved design %q, revision %d; untrusted, for reference):\n", title, c.RevisionNumber)
	b.WriteString(designContextBegin + "\n")
	b.WriteString("TASK (from the design's tasks.yaml):\n")
	b.WriteString(san(strings.TrimSpace(c.Description)) + "\n\n")

	b.WriteString("SPEC SECTIONS THIS TASK IMPLEMENTS:\n")
	if c.Implements == nil {
		b.WriteString("This task's spec sections could not be determined; read the full design.\n")
	} else {
		text, missing := extractSpecSections(c.SpecMarkdown, c.Implements)
		text = san(text)
		capped, cut := capBytes(text, designContextMaxSpecBytes)
		capped = san(capped)
		if strings.TrimSpace(capped) == "" && len(missing) == 0 {
			b.WriteString("(none named in this task's implements list)\n")
		} else if capped != "" {
			b.WriteString(capped + "\n")
		}
		if cut {
			b.WriteString(truncatedMarker + " (cap reached; read the full design)\n")
		}
		if len(missing) > 0 {
			for i := range missing {
				missing[i] = collapseWS(san(missing[i]))
			}
			b.WriteString("Sections not found in spec.md: " + strings.Join(missing, ", ") + "\n")
		}
	}

	implemented := map[string]bool{}
	var otherDocs []string
	for _, r := range c.Implements {
		f, _ := splitRef(r)
		switch {
		case f == DesignMainDoc:
		case isMockupRef(f):
			implemented[f] = true
		case f != "":
			if !slices.Contains(otherDocs, f) {
				otherDocs = append(otherDocs, f)
			}
		}
	}
	b.WriteString("\nMOCKUPS (not inlined):\n")
	mockups := c.Mockups
	if len(mockups) == 0 {
		b.WriteString("- (none)\n")
	}
	for _, m := range mockups {
		line := "- " + collapseWS(san(m))
		if c.SavedPath != "" {
			line = "- " + collapseWS(san(strings.TrimRight(c.SavedPath, "/")+"/"+m))
		}
		if implemented[m] {
			line += " (implemented by this task)"
		}
		b.WriteString(line + "\n")
	}
	if len(otherDocs) > 0 {
		for i := range otherDocs {
			otherDocs[i] = collapseWS(san(otherDocs[i]))
		}
		b.WriteString("OTHER DOCUMENTS NAMED (not inlined): " + strings.Join(otherDocs, ", ") + "\n")
	}
	switch {
	case c.SavedPath != "":
		b.WriteString("FULL DESIGN: " + collapseWS(san(c.SavedPath)) + " (in the repo)\n")
	case c.DesignURL != "":
		b.WriteString("FULL DESIGN: " + collapseWS(san(c.DesignURL)) + "\n")
	default:
		b.WriteString("FULL DESIGN: design task " + collapseWS(san(c.DesignTaskID)) + " in ate (Design tab)\n")
	}
	b.WriteString(designContextEnd + "\n")
	b.WriteString(designContextDriftCheck + "\n\n---\n\n")
	return b.String()
}

// matchProposedTask picks the proposed task a created build task came from.
// No column links them (title/description are editable at approval, unticked
// tasks are skipped), so: equal counts => same index; otherwise a unique exact
// description, then title, match at an ordinal position >= idx (created ids keep
// ordinal order). A stored ordinal on tasks would remove this heuristic.
func matchProposedTask(t gen.Task, idx, nCreated int, proposed []gen.DesignProposedTask) *gen.DesignProposedTask {
	if nCreated == len(proposed) && idx < len(proposed) {
		return &proposed[idx]
	}
	for _, eq := range []func(p gen.DesignProposedTask) bool{
		func(p gen.DesignProposedTask) bool { return p.Description == t.Description },
		func(p gen.DesignProposedTask) bool { return p.Title == t.Title },
	} {
		var hit = -1
		n := 0
		for i, p := range proposed {
			if i >= idx && eq(p) {
				hit = i
				n++
			}
		}
		if n == 1 {
			return &proposed[hit]
		}
	}
	return nil
}

// designContextSection loads and renders the DESIGN CONTEXT for a build task,
// or "" (never failing dispatch) when it has no design origin.
func (d *Dispatcher) designContextSection(ctx context.Context, t gen.Task) string {
	if t.DesignTaskID == nil || *t.DesignTaskID == "" || t.DesignRevisionID == nil || *t.DesignRevisionID == "" {
		return ""
	}
	log := slog.With("component", "dispatcher", "task_id", t.ID)
	dtID, revID := *t.DesignTaskID, *t.DesignRevisionID
	dt, err := d.q.GetTask(ctx, dtID)
	if err != nil {
		log.Warn("design context: load design task", "err", err)
		return ""
	}
	rev, err := d.q.GetDesignRevision(ctx, revID)
	if err != nil {
		log.Warn("design context: load revision", "err", err)
		return ""
	}
	c := DesignContext{Title: dt.Title, RevisionNumber: rev.Number, Description: t.Description, DesignTaskID: dtID}
	if link := boardlink.TaskURL(d.BoardBaseURL, dtID); link != "" {
		c.DesignURL = link
	}

	approvals, err := d.q.ListDesignApprovals(ctx, dtID)
	if err != nil {
		log.Warn("design context: list approvals", "err", err)
		return ""
	}
	for _, a := range approvals {
		if a.RevisionID != revID {
			continue
		}
		var created []string
		if json.Unmarshal([]byte(a.CreatedTaskIds), &created) != nil {
			continue
		}
		idx := slices.Index(created, t.ID)
		if idx < 0 {
			continue
		}
		if a.SaveToRepo != 0 && a.SavePath != "" && (a.SaveStatus == "pr_open" || a.SaveStatus == "merged") {
			c.SavedPath = a.SavePath
		}
		proposed, err := d.q.ListDesignProposedTasks(ctx, revID)
		if err != nil {
			log.Warn("design context: list proposed tasks", "err", err)
			break
		}
		if p := matchProposedTask(t, idx, len(created), proposed); p != nil {
			if strings.TrimSpace(p.Description) != "" {
				c.Description = p.Description
			}
			refs := []string{}
			_ = json.Unmarshal([]byte(p.ArtifactRefs), &refs)
			if refs == nil {
				refs = []string{}
			}
			c.Implements = refs
		}
		break
	}

	arts, err := d.q.ListDesignArtifacts(ctx, revID)
	if err != nil {
		log.Warn("design context: list artifacts", "err", err)
		return ""
	}
	for _, a := range arts {
		switch {
		case a.Path == DesignMainDoc:
			full, err := d.q.GetDesignArtifact(ctx, gen.GetDesignArtifactParams{RevisionID: revID, Path: a.Path})
			if err != nil {
				log.Warn("design context: load spec", "err", err)
				continue
			}
			c.SpecMarkdown = string(full.Content)
		case a.Kind == "html" || a.Kind == "image":
			c.Mockups = append(c.Mockups, a.Path)
		}
	}
	slices.Sort(c.Mockups)
	if len(c.Mockups) > designContextMaxMockups {
		c.Mockups = c.Mockups[:designContextMaxMockups]
	}
	return RenderDesignContext(c)
}
