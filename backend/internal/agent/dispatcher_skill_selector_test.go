package agent

import (
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/myinisjap/agent-task-editor/backend/internal/skills"
	"github.com/myinisjap/agent-task-editor/backend/internal/storage"
	"github.com/myinisjap/agent-task-editor/backend/internal/storage/gen"
)

func TestSkillSelector_ClaudeEnabledPresentOnly(t *testing.T) {
	repoPath := initRepo(t)
	f, _ := os.CreateTemp("", "dispatcher-skillsel-*.db")
	_ = f.Close()
	t.Cleanup(func() { _ = os.Remove(f.Name()) })
	db, err := storage.Open(f.Name())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	ctx := context.Background()
	q := gen.New(db.SQL())
	repoID := uuid.NewString()
	if _, err := q.CreateRepo(ctx, gen.CreateRepoParams{ID: repoID, Name: "r", Path: repoPath}); err != nil {
		t.Fatal(err)
	}
	pc, _ := q.CreateProviderConfig(ctx, gen.CreateProviderConfigParams{ID: uuid.NewString(), Name: "p", Provider: "claude", Model: "m", Env: `{}`})
	ac, err := q.CreateAgentConfig(ctx, gen.CreateAgentConfigParams{ID: uuid.NewString(), Name: "a", ProviderConfigID: pc.ID, Labels: `["plan"]`, MaxRetries: 1, RetryBackoffSecs: 1})
	if err != nil {
		t.Fatal(err)
	}
	skillsDir := t.TempDir()
	store := skills.Store{Dir: skillsDir}
	mk := func(name string, enabled int64) {
		b, _ := skills.BundleFromSkillMD([]byte("---\nname: " + name + "\ndescription: from file " + name + "\n---\nbody\n"))
		if err := store.Write(b); err != nil {
			t.Fatal(err)
		}
		s, err := q.CreateSkill(ctx, gen.CreateSkillParams{ID: uuid.NewString(), Name: name, Description: "db", Enabled: enabled})
		if err != nil {
			t.Fatal(err)
		}
		_ = q.AddAgentConfigSkill(ctx, gen.AddAgentConfigSkillParams{AgentConfigID: ac.ID, SkillID: s.ID})
	}
	mk("good-skill", 1)
	mk("off-skill", 0)
	mk("gone-skill", 1)

	wt, _, _, err := provisionWorktree(ctx, repoPath, "task-skillsel", "skills")
	if err != nil {
		t.Fatal(err)
	}
	d := &Dispatcher{q: q}
	d.SetSkillsDir(skillsDir)
	d.materializeSkills(ctx, wt, "claude", ac.ID, repoID, slog.Default())
	if err := os.RemoveAll(filepath.Join(wt, ".claude", "skills", "gone-skill")); err != nil {
		t.Fatal(err)
	}

	if d.skillSelector("codex_cli", ac.ID, repoID, slog.Default()) != nil {
		t.Fatal("non-claude provider must not get a selector")
	}
	refs, notes := d.skillSelector("claude", ac.ID, repoID, slog.Default())(ctx, wt)
	if len(refs) != 1 || refs[0].Name != "good-skill" || refs[0].Description != "from file good-skill" ||
		refs[0].Path != filepath.Join(wt, ".claude", "skills", "good-skill", "SKILL.md") {
		t.Fatalf("refs=%+v", refs)
	}
	if len(notes) != 1 || !strings.Contains(notes[0], "gone-skill") {
		t.Fatalf("notes=%v", notes)
	}
}
