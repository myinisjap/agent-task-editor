package design

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"

	"gopkg.in/yaml.v3"
)

// Repo identifies an allowed repo.
type Repo struct{ ID, Name string }

// RepoResolver resolves repo names/ids against the allowed set (the design
// task's repo plus its related repos).
type RepoResolver interface {
	Resolve(nameOrID string) (id string, ok bool)
	DesignRepoID() string
	Accepted() []string
}

type repoSet struct {
	design   string
	m        map[string]string
	accepted []string
}

// NewRepoSet builds a map-backed RepoResolver. Names match case-insensitively;
// the short name (after the last "/") also matches when unambiguous.
func NewRepoSet(designRepo Repo, related []Repo) RepoResolver {
	s := &repoSet{design: designRepo.ID, m: map[string]string{}}
	var repos []Repo
	seen := map[string]bool{}
	for _, r := range append([]Repo{designRepo}, related...) {
		if seen[r.ID] {
			continue
		}
		seen[r.ID] = true
		repos = append(repos, r)
	}
	shortOf := func(n string) string { return strings.ToLower(n[strings.LastIndex(n, "/")+1:]) }
	shortCount := map[string]int{}
	for _, r := range repos {
		if r.Name != "" {
			shortCount[shortOf(r.Name)]++
		}
	}
	for _, r := range repos {
		s.m[r.ID] = r.ID
		if r.Name == "" {
			s.accepted = append(s.accepted, r.ID)
			continue
		}
		s.m[strings.ToLower(r.Name)] = r.ID
		s.accepted = append(s.accepted, r.Name)
	}
	for _, r := range repos {
		if r.Name == "" {
			continue
		}
		sh := shortOf(r.Name)
		if _, taken := s.m[sh]; !taken && shortCount[sh] == 1 {
			s.m[sh] = r.ID
		}
	}
	slices.Sort(s.accepted)
	return s
}

func (s *repoSet) Resolve(k string) (string, bool) {
	if id, ok := s.m[k]; ok {
		return id, true
	}
	id, ok := s.m[strings.ToLower(strings.TrimSpace(k))]
	return id, ok
}
func (s *repoSet) DesignRepoID() string { return s.design }
func (s *repoSet) Accepted() []string   { return slices.Clone(s.accepted) }

// TasksDoc is the parsed tasks.yaml.
type TasksDoc struct {
	TargetHint string `yaml:"target_hint"`
	Tasks      []yamlTask
}

type yamlTask struct {
	ID          string   `yaml:"id"`
	Title       string   `yaml:"title"`
	Type        string   `yaml:"type"`
	Phase       string   `yaml:"phase"`
	Repo        string   `yaml:"repo"`
	AlsoTouches []string `yaml:"also_touches"`
	DependsOn   []string `yaml:"depends_on"`
	FileScope   []string `yaml:"file_scope"`
	Implements  []string `yaml:"implements"`
	Description string   `yaml:"description"`
}

// ProposedTask is one validated task. Ordinal is the 1-based list position;
// DependsOn holds ordinals. RepoID is nil when the task targets the design
// task's own repo (whether omitted or named explicitly).
type ProposedTask struct {
	Ordinal        int64
	Title          string
	Description    string
	Type           string
	Phase          string
	RepoID         *string
	RelatedRepoIDs []string
	DependsOn      []int64
	FileScope      []string
	ArtifactRefs   []string
}

var taskTypes = []string{"feature", "bug", "chore", "spike"}

// ParseTasks parses and validates tasks.yaml.
func ParseTasks(data []byte, r RepoResolver, lim Limits) (*TasksDoc, []ProposedTask, error) {
	var doc TasksDoc
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	if err := dec.Decode(&doc); err != nil && !errors.Is(err, io.EOF) {
		return nil, nil, fmt.Errorf("%s: %v", TasksFile, err)
	}
	if len(doc.Tasks) > lim.MaxTasks {
		return nil, nil, fmt.Errorf("%s: too many tasks (%d, max %d)", TasksFile, len(doc.Tasks), lim.MaxTasks)
	}
	ord := map[string]int64{}
	for i, t := range doc.Tasks {
		id := strings.TrimSpace(t.ID)
		if id == "" || id != t.ID {
			return nil, nil, fmt.Errorf("%s: task #%d has an empty or untrimmed id", TasksFile, i+1)
		}
		if _, dup := ord[id]; dup {
			return nil, nil, fmt.Errorf("%s: duplicate task id %q", TasksFile, id)
		}
		ord[id] = int64(i + 1)
	}
	resolve := func(id, field, name string) (string, error) {
		rid, ok := r.Resolve(name)
		if !ok {
			return "", fmt.Errorf("%s: task %s: %s %q is not the design repo or a related repo (use one of: %s)", TasksFile, id, field, name, strings.Join(r.Accepted(), ", "))
		}
		return rid, nil
	}
	out := make([]ProposedTask, 0, len(doc.Tasks))
	deps := map[string][]string{}
	for i, t := range doc.Tasks {
		fail := func(f string, a ...any) error {
			return fmt.Errorf("%s: task %s: %s", TasksFile, t.ID, fmt.Sprintf(f, a...))
		}
		if strings.TrimSpace(t.Title) == "" {
			return nil, nil, fail("title is required")
		}
		typ := t.Type
		if typ == "" {
			typ = "feature"
		}
		if !slices.Contains(taskTypes, typ) {
			return nil, nil, fail("invalid type %q (want feature, bug, chore or spike)", typ)
		}
		if strings.TrimSpace(t.Description) == "" {
			return nil, nil, fail("description is required")
		}
		if len(t.Description) > lim.MaxTaskDescBytes {
			return nil, nil, fail("description too long (%d bytes, max %d)", len(t.Description), lim.MaxTaskDescBytes)
		}
		pt := ProposedTask{Ordinal: int64(i + 1), Title: t.Title, Description: t.Description, Type: typ, Phase: t.Phase,
			RelatedRepoIDs: []string{}, DependsOn: []int64{}, FileScope: []string{}, ArtifactRefs: []string{}}
		primary := r.DesignRepoID()
		if t.Repo != "" {
			rid, err := resolve(t.ID, "repo", t.Repo)
			if err != nil {
				return nil, nil, err
			}
			primary = rid
			if rid != r.DesignRepoID() {
				pt.RepoID = &rid
			}
		}
		for _, a := range t.AlsoTouches {
			rid, err := resolve(t.ID, "also_touches", a)
			if err != nil {
				return nil, nil, err
			}
			if rid == primary {
				return nil, nil, fail("also_touches %q must differ from repo", a)
			}
			if !slices.Contains(pt.RelatedRepoIDs, rid) {
				pt.RelatedRepoIDs = append(pt.RelatedRepoIDs, rid)
			}
		}
		seen := map[string]bool{}
		for _, d := range t.DependsOn {
			o, ok := ord[d]
			switch {
			case d == t.ID:
				return nil, nil, fail("depends on itself")
			case !ok:
				return nil, nil, fail("depends_on %q does not exist", d)
			case seen[d]:
				return nil, nil, fail("duplicate depends_on %q", d)
			}
			seen[d] = true
			pt.DependsOn = append(pt.DependsOn, o)
		}
		deps[t.ID] = t.DependsOn
		for _, f := range t.FileScope {
			if strings.TrimSpace(f) == "" || strings.HasPrefix(f, "/") || strings.Contains(f, `\`) || slices.Contains(strings.Split(f, "/"), "..") {
				return nil, nil, fail("invalid file_scope entry %q", f)
			}
			pt.FileScope = append(pt.FileScope, f)
		}
		pt.ArtifactRefs = append(pt.ArtifactRefs, t.Implements...)
		out = append(out, pt)
	}
	if cyc := findCycle(doc.Tasks, deps); cyc != nil {
		return nil, nil, fmt.Errorf("%s: dependency cycle: %s", TasksFile, strings.Join(cyc, " -> "))
	}
	return &doc, out, nil
}

func findCycle(tasks []yamlTask, deps map[string][]string) []string {
	state := map[string]int{} // 1 visiting, 2 done
	var stack []string
	var visit func(id string) []string
	visit = func(id string) []string {
		state[id] = 1
		stack = append(stack, id)
		for _, d := range deps[id] {
			if state[d] == 1 {
				i := slices.Index(stack, d)
				return append(slices.Clone(stack[i:]), d)
			}
			if state[d] == 0 {
				if c := visit(d); c != nil {
					return c
				}
			}
		}
		stack = stack[:len(stack)-1]
		state[id] = 2
		return nil
	}
	for _, t := range tasks {
		if state[t.ID] == 0 {
			if c := visit(t.ID); c != nil {
				return c
			}
		}
	}
	return nil
}

// Revision is the validated content of one design output.
type Revision struct {
	Artifacts  []Artifact
	Tasks      []ProposedTask
	TotalBytes int64
}

// Prepare collects and validates outDir, including tasks.yaml if present.
func Prepare(outDir string, r RepoResolver, lim Limits) (*Revision, error) {
	arts, err := Collect(outDir, lim)
	if err != nil {
		return nil, err
	}
	rev := &Revision{Artifacts: arts}
	for _, a := range arts {
		rev.TotalBytes += a.Size
		if a.Path == TasksFile {
			_, rev.Tasks, err = ParseTasks(a.Content, r, lim)
			if err != nil {
				return nil, err
			}
		}
	}
	return rev, nil
}
