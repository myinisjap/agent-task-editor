package verifysuggest

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func write(t *testing.T, root, rel, body string, mode os.FileMode) {
	t.Helper()
	p := filepath.Join(root, rel)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(body), mode); err != nil {
		t.Fatal(err)
	}
}

func cmds(s []Suggestion) []string {
	out := []string{}
	for _, x := range s {
		out = append(out, x.Command)
	}
	return out
}

func TestSuggest(t *testing.T) {
	tests := []struct {
		name   string
		files  map[string]string // rel -> body; "x:" prefix suffix handled below
		exec   []string
		maxLen int
		want   []string
	}{
		{"fast script first", map[string]string{"scripts/ci-check.sh": "#!/bin/sh\n# --fast skips e2e\n"}, []string{"scripts/ci-check.sh"}, 4096,
			[]string{"./scripts/ci-check.sh --fast", "./scripts/ci-check.sh"}},
		{"fast mentioned in AGENTS.md", map[string]string{"scripts/ci.sh": "echo hi", "AGENTS.md": "run scripts/ci.sh --fast before commit"}, []string{"scripts/ci.sh"}, 4096,
			[]string{"./scripts/ci.sh --fast", "./scripts/ci.sh"}},
		{"non-executable script uses bash", map[string]string{"scripts/check.sh": "echo hi"}, nil, 4096,
			[]string{"bash scripts/check.sh"}},
		{"makefile check before test", map[string]string{"Makefile": "test:\n\tgo test\ncheck: test\n\tlint\nVAR := x\n"}, nil, 4096,
			[]string{"make check", "make test"}},
		{"pnpm", map[string]string{"package.json": `{"scripts":{"test":"vitest","check":"tsc"}}`, "pnpm-lock.yaml": ""}, nil, 4096,
			[]string{"pnpm run check", "pnpm run test"}},
		{"yarn", map[string]string{"package.json": `{"scripts":{"verify":"x"}}`, "yarn.lock": ""}, nil, 4096,
			[]string{"yarn verify"}},
		{"npm test", map[string]string{"package.json": `{"scripts":{"test":"jest"}}`}, nil, 4096,
			[]string{"npm test"}},
		{"npm placeholder skipped", map[string]string{"package.json": `{"scripts":{"test":"echo \"Error: no test specified\" && exit 1"}}`}, nil, 4096,
			[]string{}},
		{"go subdir", map[string]string{"backend/go.mod": "module x"}, nil, 4096,
			[]string{"cd backend && go test ./..."}},
		{"go root", map[string]string{"go.mod": "module x"}, nil, 4096, []string{"go test ./..."}},
		{"cargo", map[string]string{"Cargo.toml": ""}, nil, 4096, []string{"cargo test"}},
		{"pyproject", map[string]string{"pyproject.toml": ""}, nil, 4096, []string{"pytest"}},
		{"setup.cfg pytest", map[string]string{"setup.cfg": "[tool:pytest]\n"}, nil, 4096, []string{"pytest"}},
		{"setup.cfg without pytest", map[string]string{"setup.cfg": "[metadata]\n"}, nil, 4096, []string{}},
		{"frontend subdir npm", map[string]string{"frontend/package.json": `{"scripts":{"test":"vitest"}}`}, nil, 4096,
			[]string{"cd frontend && npm test"}},
		{"node_modules skipped", map[string]string{"node_modules/x/go.mod": "module x"}, nil, 4096, []string{}},
		{"workflow kept and install dropped", map[string]string{".github/workflows/ci.yml": "jobs:\n  t:\n    steps:\n      - run: go test ./...\n      - run: npm ci\n      - run: echo ${{ github.sha }} test\n"}, nil, 4096,
			[]string{"go test ./..."}},
		{"workflow multiline joined", map[string]string{".github/workflows/ci.yml": "jobs:\n  t:\n    steps:\n      - run: |\n          # c\n          go vet ./...\n\n          go test ./...\n"}, nil, 4096,
			[]string{"go vet ./... && go test ./..."}},
		{"over-length dropped", map[string]string{"go.mod": "module x"}, nil, 5, []string{}},
		{"slow demoted", map[string]string{"Makefile": "check:\n\tx\ntest:\n\ty\n", "package.json": `{"scripts":{"ci":"playwright test","test":"vitest"}}`}, nil, 4096,
			[]string{"make check", "make test", "npm test"}},
		{"empty repo", map[string]string{}, nil, 4096, []string{}},
		{"dedupe", map[string]string{"go.mod": "module x", ".github/workflows/ci.yml": "jobs:\n  t:\n    steps:\n      - run: go test ./...\n"}, nil, 4096,
			[]string{"go test ./..."}},
		{"capped at 3", map[string]string{"Makefile": "check:\ntest:\nci:\n", "go.mod": "m"}, nil, 4096,
			[]string{"make check", "make ci", "make test"}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			for rel, body := range tc.files {
				write(t, root, rel, body, 0o644)
			}
			for _, rel := range tc.exec {
				if err := os.Chmod(filepath.Join(root, rel), 0o755); err != nil {
					t.Fatal(err)
				}
			}
			got := Suggest(context.Background(), root, tc.maxLen)
			if got == nil {
				t.Fatal("nil slice")
			}
			if !reflect.DeepEqual(cmds(got), tc.want) {
				t.Errorf("got %v want %v", cmds(got), tc.want)
			}
			for _, s := range got {
				if s.Source == "" || s.Reason == "" {
					t.Errorf("missing source/reason: %+v", s)
				}
			}
		})
	}
}

func TestSuggestMissingDir(t *testing.T) {
	if got := Suggest(context.Background(), filepath.Join(t.TempDir(), "nope"), 100); got == nil || len(got) != 0 {
		t.Fatalf("got %v", got)
	}
}

func TestSuggestSkipsOversizedFiles(t *testing.T) {
	root := t.TempDir()
	write(t, root, "package.json", `{"scripts":{"test":"jest"}}`+strings.Repeat(" ", maxFileBytes), 0o644)
	if got := Suggest(context.Background(), root, 100); len(got) != 0 {
		t.Fatalf("got %v", got)
	}
}
