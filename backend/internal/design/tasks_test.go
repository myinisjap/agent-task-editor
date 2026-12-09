package design

import (
	"fmt"
	"reflect"
	"strings"
	"testing"
)

func resolver() RepoResolver {
	return NewRepoSet(Repo{"r-main", "main"}, []Repo{{"r-rel", "rel"}})
}

func task(id string, extra ...string) string {
	return fmt.Sprintf("  - id: %s\n    title: T %s\n    description: d\n%s", id, id, strings.Join(extra, ""))
}

func TestParseTasksErrors(t *testing.T) {
	lim := DefaultLimits()
	lim.MaxTasks = 3
	lim.MaxTaskDescBytes = 10
	tests := []struct{ name, yaml, want string }{
		{"bad syntax", "tasks: [", "tasks.yaml:"},
		{"unknown key", "tasks:\n" + task("T1", "    depends-on: []\n"), "depends-on"},
		{"scalar depends", "tasks:\n" + task("T1", "    depends_on: T1\n"), "tasks.yaml"},
		{"dup id", "tasks:\n" + task("T1") + task("T1"), "duplicate task id"},
		{"empty id", "tasks:\n  - title: x\n    description: d\n", "empty or untrimmed id"},
		{"empty title", "tasks:\n  - id: T1\n    description: d\n", "title is required"},
		{"empty desc", "tasks:\n  - id: T1\n    title: t\n", "description is required"},
		{"unknown dep", "tasks:\n" + task("T1", "    depends_on: [T9]\n"), `"T9" does not exist`},
		{"self dep", "tasks:\n" + task("T1", "    depends_on: [T1]\n"), "itself"},
		{"dup dep", "tasks:\n" + task("T1") + task("T2", "    depends_on: [T1, T1]\n"), "duplicate depends_on"},
		{"2-cycle", "tasks:\n" + task("T1", "    depends_on: [T2]\n") + task("T2", "    depends_on: [T1]\n"), "T1 -> T2 -> T1"},
		{"3-cycle", "tasks:\n" + task("T1", "    depends_on: [T3]\n") + task("T2", "    depends_on: [T1]\n") + task("T3", "    depends_on: [T2]\n"), "cycle"},
		{"too many", "tasks:\n" + task("A") + task("B") + task("C") + task("D"), "too many tasks"},
		{"desc too long", "tasks:\n  - id: T1\n    title: t\n    description: " + strings.Repeat("x", 11) + "\n", "description too long"},
		{"repo not allowed", "tasks:\n" + task("T1", "    repo: other\n"), "not the design repo"},
		{"also not allowed", "tasks:\n" + task("T1", "    also_touches: [other]\n"), "not the design repo"},
		{"also == repo", "tasks:\n" + task("T1", "    repo: rel\n    also_touches: [r-rel]\n"), "must differ"},
		{"also == design repo", "tasks:\n" + task("T1", "    also_touches: [main]\n"), "must differ"},
		{"bad type", "tasks:\n" + task("T1", "    type: epic\n"), "invalid type"},
		{"abs scope", "tasks:\n" + task("T1", "    file_scope: [/etc]\n"), "file_scope"},
		{"dotdot scope", "tasks:\n" + task("T1", "    file_scope: [a/../../b]\n"), "file_scope"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, _, err := ParseTasks([]byte(tc.yaml), resolver(), lim)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want %q", err, tc.want)
			}
		})
	}
}

func TestParseTasksValid(t *testing.T) {
	for _, y := range []string{"", "tasks: []", "target_hint: x\n"} {
		_, ts, err := ParseTasks([]byte(y), resolver(), DefaultLimits())
		if err != nil || len(ts) != 0 {
			t.Fatalf("%q: %v %v", y, ts, err)
		}
	}
	y := "tasks:\n" + task("T1") + task("T2", "    type: bug\n    repo: rel\n    also_touches: [main, r-main]\n    depends_on: [T1]\n    file_scope: [a/**]\n    implements: [spec.md#x]\n    phase: P\n") + task("T3", "    repo: main\n")
	_, ts, err := ParseTasks([]byte(y), resolver(), DefaultLimits())
	if err != nil {
		t.Fatal(err)
	}
	if ts[0].Type != "feature" || ts[0].RepoID != nil || ts[0].Ordinal != 1 {
		t.Fatalf("%+v", ts[0])
	}
	t2 := ts[1]
	if t2.Ordinal != 2 || t2.Type != "bug" || t2.RepoID == nil || *t2.RepoID != "r-rel" ||
		!reflect.DeepEqual(t2.RelatedRepoIDs, []string{"r-main"}) || !reflect.DeepEqual(t2.DependsOn, []int64{1}) ||
		!reflect.DeepEqual(t2.ArtifactRefs, []string{"spec.md#x"}) || t2.Phase != "P" {
		t.Fatalf("%+v", t2)
	}
	if ts[2].RepoID != nil {
		t.Fatal("own repo should be nil")
	}
}

func TestRepoSetResolve(t *testing.T) {
	uniq := NewRepoSet(Repo{"r1", "myinisjap/agent-task-editor"}, []Repo{{"r2", "myinisjap/other"}})
	amb := NewRepoSet(Repo{"r1", "myinisjap/agent-task-editor"}, []Repo{{"r2", "myinisjap/other"}, {"r3", "someone/other"}})
	tests := []struct {
		name string
		rs   RepoResolver
		in   string
		want string
	}{
		{"full", uniq, "myinisjap/agent-task-editor", "r1"},
		{"full mixed case", uniq, "MyInisJap/Agent-Task-Editor", "r1"},
		{"short", uniq, "agent-task-editor", "r1"},
		{"short upper", uniq, "AGENT-TASK-EDITOR", "r1"},
		{"id", uniq, "r2", "r2"},
		{"unknown", uniq, "nope", ""},
		{"ambiguous short", amb, "other", ""},
		{"ambiguous full a", amb, "myinisjap/other", "r2"},
		{"ambiguous full b", amb, "someone/other", "r3"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			id, ok := tc.rs.Resolve(tc.in)
			if (tc.want != "") != ok || id != tc.want {
				t.Fatalf("Resolve(%q) = %q,%v want %q", tc.in, id, ok, tc.want)
			}
		})
	}
}

func TestParseTasksShortNames(t *testing.T) {
	rs := NewRepoSet(Repo{"r1", "myinisjap/agent-task-editor"}, []Repo{{"r2", "myinisjap/other"}})
	_, ts, err := ParseTasks([]byte("tasks:\n"+task("T1", "    repo: agent-task-editor\n    also_touches: [other]\n")), rs, DefaultLimits())
	if err != nil {
		t.Fatal(err)
	}
	if ts[0].RepoID != nil || !reflect.DeepEqual(ts[0].RelatedRepoIDs, []string{"r2"}) {
		t.Fatalf("got %+v", ts[0])
	}
	_, _, err = ParseTasks([]byte("tasks:\n"+task("T1", "    also_touches: [x]\n")), rs, DefaultLimits())
	want := `also_touches "x" is not the design repo or a related repo (use one of: myinisjap/agent-task-editor, myinisjap/other)`
	if err == nil || !strings.Contains(err.Error(), want) {
		t.Fatalf("err = %v", err)
	}
	amb := NewRepoSet(Repo{"r1", "a/x"}, []Repo{{"r2", "b/x"}})
	if _, _, err = ParseTasks([]byte("tasks:\n"+task("T1", "    repo: x\n")), amb, DefaultLimits()); err == nil {
		t.Fatal("ambiguous short name accepted")
	}
}
