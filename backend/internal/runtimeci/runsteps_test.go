package runtimeci

import (
	"os"
	"path/filepath"
	"testing"
)

const runWF = `name: ci
jobs:
  backend:
    name: Backend
    steps:
      - uses: actions/checkout@v4
      - name: Test
        run: go test ./...
      - run: |
          go vet ./...
          go build ./...
  other:
    steps:
      - run: npm ci
`

func TestParseRunSteps(t *testing.T) {
	steps, err := ParseRunSteps("ci.yml", []byte(runWF))
	if err != nil {
		t.Fatal(err)
	}
	if len(steps) != 3 {
		t.Fatalf("got %d steps: %+v", len(steps), steps)
	}
	if steps[0].Job != "Backend" || steps[0].Name != "Test" || steps[0].Run != "go test ./..." {
		t.Errorf("step0 = %+v", steps[0])
	}
	if steps[2].Job != "other" || steps[2].Run != "npm ci" {
		t.Errorf("step2 = %+v", steps[2])
	}
}

func TestReadRunStepsFromDir(t *testing.T) {
	dir := t.TempDir()
	if got := ReadRunStepsFromDir(dir); len(got) != 0 {
		t.Fatalf("empty dir: %v", got)
	}
	wf := filepath.Join(dir, ".github", "workflows")
	if err := os.MkdirAll(wf, 0o755); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(wf, "ci.yml"), []byte(runWF), 0o644)
	_ = os.WriteFile(filepath.Join(wf, "bad.yml"), []byte("jobs: [:"), 0o644)
	if got := ReadRunStepsFromDir(dir); len(got) != 3 {
		t.Fatalf("got %v", got)
	}
}
