// Package verifysuggest proposes a repo's verify command. The rule engine in
// this file is deterministic and read-only (it only reads files of a checkout);
// the optional model fallback lives in ai.go and is kept separate.
package verifysuggest

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"github.com/myinisjap/agent-task-editor/backend/internal/runtimeci"
)

// MaxSuggestions caps every result list.
const MaxSuggestions = 3

// maxFileBytes skips larger files; these are small config files by convention.
const maxFileBytes = 256 * 1024

// Suggestion is one proposed verify command.
type Suggestion struct {
	Command string `json:"command"`
	Source  string `json:"source"`
	Reason  string `json:"reason"`
}

var (
	ciScripts      = []string{"scripts/ci-check.sh", "scripts/ci.sh", "scripts/check.sh", "scripts/verify.sh", "bin/ci", "bin/check"}
	docFiles       = []string{"AGENTS.md", "CLAUDE.md", "CONTRIBUTING.md", "README.md"}
	makefiles      = []string{"Makefile", "makefile", "GNUmakefile"}
	makeTargets    = []string{"check", "ci", "test"}
	npmScriptNames = []string{"check", "ci", "verify", "test"}
	slowTokens     = []string{"-race", "coverage", "--cover", "e2e", "playwright"}
	skipDirs       = map[string]bool{"node_modules": true, "vendor": true, ".git": true}

	makeTargetRe = regexp.MustCompile(`^([A-Za-z0-9_.-]+)\s*:($|[^=])`)
	ciStepRe     = regexp.MustCompile(`\b(test|lint|vet|check|build|tsc|pytest|cargo test|go test|make)\b`)
	ciDropWords  = []string{"${{", "install", "deploy", "publish", "docker push", "curl", "gh ", "npm ci"}
)

type cand struct {
	slow bool // body of the underlying script/target is slow
	Suggestion
}

func isSlow(cmd string) bool {
	l := strings.ToLower(cmd)
	for _, t := range slowTokens {
		if strings.Contains(l, t) {
			return true
		}
	}
	return false
}

// demote moves slow candidates behind fast ones, keeping relative order.
func demote(in []cand) []cand {
	sort.SliceStable(in, func(i, j int) bool {
		return !in[i].slow && !isSlow(in[i].Command) && (in[j].slow || isSlow(in[j].Command))
	})
	return in
}

func readSmall(path string) (string, bool) {
	st, err := os.Stat(path)
	if err != nil || !st.Mode().IsRegular() || st.Size() > maxFileBytes {
		return "", false
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return "", false
	}
	return string(b), true
}

func exists(path string) bool {
	st, err := os.Stat(path)
	return err == nil && st.Mode().IsRegular()
}

// Suggest returns up to MaxSuggestions verify commands for the checkout at
// repoPath, best first. The slice is never nil. Commands longer than maxLen
// (when maxLen > 0) or containing a NUL byte are dropped. It never writes.
func Suggest(ctx context.Context, repoPath string, maxLen int) []Suggestion {
	out := []Suggestion{}
	if repoPath == "" {
		return out
	}
	if st, err := os.Stat(repoPath); err != nil || !st.IsDir() {
		return out
	}
	tiers := []func(string) []cand{scriptCands, makeCands, npmRootCands, manifestCands, ciCands}
	seen := map[string]bool{}
	for _, tier := range tiers {
		if ctx.Err() != nil {
			break
		}
		for _, c := range demote(tier(repoPath)) {
			cmd := strings.TrimSpace(c.Command)
			if cmd == "" || (maxLen > 0 && len(cmd) > maxLen) || strings.ContainsRune(cmd, 0) || seen[cmd] {
				continue
			}
			seen[cmd] = true
			c.Command = cmd
			out = append(out, c.Suggestion)
			if len(out) == MaxSuggestions {
				return out
			}
		}
	}
	return out
}

// 1. CI helper scripts, fast mode first.
func scriptCands(root string) []cand {
	var docs []string
	for _, d := range docFiles {
		if s, ok := readSmall(filepath.Join(root, d)); ok {
			docs = append(docs, s)
		}
	}
	var out []cand
	for _, rel := range ciScripts {
		p := filepath.Join(root, rel)
		st, err := os.Stat(p)
		if err != nil || !st.Mode().IsRegular() {
			continue
		}
		body, _ := readSmall(p)
		cmd := "bash " + rel
		if st.Mode()&0o111 != 0 {
			cmd = "./" + rel
		}
		fast := strings.Contains(body, "--fast")
		for _, d := range docs {
			if strings.Contains(d, rel+" --fast") || strings.Contains(d, filepath.Base(rel)+" --fast") {
				fast = true
			}
		}
		if fast {
			out = append(out, cand{Suggestion: Suggestion{Command: cmd + " --fast", Source: rel, Reason: "CI helper script; --fast mode skips slow checks"}})
		}
		out = append(out, cand{Suggestion: Suggestion{Command: cmd, Source: rel, Reason: "CI helper script"}})
	}
	return out
}

// 2. Makefile targets.
func makeCands(root string) []cand {
	for _, name := range makefiles {
		body, ok := readSmall(filepath.Join(root, name))
		if !ok {
			continue
		}
		have := map[string]bool{}
		for _, line := range strings.Split(body, "\n") {
			if m := makeTargetRe.FindStringSubmatch(line); m != nil {
				have[m[1]] = true
			}
		}
		var out []cand
		for _, t := range makeTargets {
			if have[t] {
				out = append(out, cand{Suggestion: Suggestion{Command: "make " + t, Source: name, Reason: fmt.Sprintf("Makefile target %q", t)}})
			}
		}
		return out
	}
	return nil
}

// pmRun builds the package-manager command for an npm script in dir.
func pmRun(dir, script string) string {
	switch {
	case exists(filepath.Join(dir, "pnpm-lock.yaml")):
		return "pnpm run " + script
	case exists(filepath.Join(dir, "yarn.lock")):
		return "yarn " + script
	case exists(filepath.Join(dir, "bun.lockb")) || exists(filepath.Join(dir, "bun.lock")):
		return "bun run " + script
	case script == "test":
		return "npm test"
	}
	return "npm run " + script
}

func npmScripts(dir string) map[string]string {
	body, ok := readSmall(filepath.Join(dir, "package.json"))
	if !ok {
		return nil
	}
	var pkg struct {
		Scripts map[string]string `json:"scripts"`
	}
	if json.Unmarshal([]byte(body), &pkg) != nil {
		return nil
	}
	return pkg.Scripts
}

func isPlaceholder(s string) bool {
	return strings.Contains(s, "no test specified")
}

// 3. package.json scripts at the repo root.
func npmRootCands(root string) []cand {
	scripts := npmScripts(root)
	var out []cand
	for _, name := range npmScriptNames {
		v, ok := scripts[name]
		if !ok || strings.TrimSpace(v) == "" || isPlaceholder(v) {
			continue
		}
		out = append(out, cand{slow: isSlow(v), Suggestion: Suggestion{Command: pmRun(root, name), Source: "package.json", Reason: fmt.Sprintf("package.json script %q", name)}})
	}
	return out
}

// 4. Manifest defaults at the root and one directory deep.
func manifestCands(root string) []cand {
	dirs := []string{""}
	if entries, err := os.ReadDir(root); err == nil {
		for _, e := range entries {
			n := e.Name()
			if e.IsDir() && !strings.HasPrefix(n, ".") && !skipDirs[n] {
				dirs = append(dirs, n)
			}
		}
	}
	var out []cand
	for _, rel := range dirs {
		dir := filepath.Join(root, rel)
		prefix := ""
		if rel != "" {
			prefix = "cd " + rel + " && "
		}
		add := func(file, cmd string) {
			src := file
			if rel != "" {
				src = rel + "/" + file
			}
			out = append(out, cand{Suggestion: Suggestion{Command: prefix + cmd, Source: src, Reason: "default test command for " + src}})
		}
		if exists(filepath.Join(dir, "go.mod")) {
			add("go.mod", "go test ./...")
		}
		if exists(filepath.Join(dir, "Cargo.toml")) {
			add("Cargo.toml", "cargo test")
		}
		for _, f := range []string{"pyproject.toml", "pytest.ini", "tox.ini"} {
			if exists(filepath.Join(dir, f)) {
				add(f, "pytest")
				break
			}
		}
		if cfg, ok := readSmall(filepath.Join(dir, "setup.cfg")); ok && strings.Contains(cfg, "[tool:pytest]") && !exists(filepath.Join(dir, "pyproject.toml")) && !exists(filepath.Join(dir, "pytest.ini")) {
			add("setup.cfg", "pytest")
		}
		if exists(filepath.Join(dir, "Gemfile")) && exists(filepath.Join(dir, "Rakefile")) {
			add("Gemfile", "bundle exec rake test")
		}
		if exists(filepath.Join(dir, "mix.exs")) {
			add("mix.exs", "mix test")
		}
		if exists(filepath.Join(dir, "pom.xml")) {
			add("pom.xml", "mvn -q test")
		}
		for _, g := range []string{"build.gradle", "build.gradle.kts"} {
			if exists(filepath.Join(dir, g)) && exists(filepath.Join(dir, "gradlew")) {
				add(g, "./gradlew test")
				break
			}
		}
		if rel != "" {
			if v, ok := npmScripts(dir)["test"]; ok && strings.TrimSpace(v) != "" && !isPlaceholder(v) {
				add("package.json", pmRun(dir, "test"))
			}
		}
	}
	return out
}

// 5. Test/lint/build `run:` steps of CI workflows.
func ciCands(root string) []cand {
	var out []cand
	for _, st := range runtimeci.ReadRunStepsFromDir(root) {
		cmd := joinRun(st.Run)
		if cmd == "" || !ciStepRe.MatchString(cmd) {
			continue
		}
		low := strings.ToLower(cmd)
		drop := false
		for _, w := range ciDropWords {
			if strings.Contains(low, w) {
				drop = true
				break
			}
		}
		if drop {
			continue
		}
		out = append(out, cand{Suggestion: Suggestion{
			Command: cmd,
			Source:  fmt.Sprintf(".github/workflows/%s (job %s)", st.Workflow, st.Job),
			Reason:  "CI workflow step",
		}})
	}
	return out
}

// joinRun flattens a multi-line run block into one && chain, dropping blank
// and comment lines and joining backslash continuations.
func joinRun(run string) string {
	var parts []string
	cur := ""
	for _, line := range strings.Split(run, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if strings.HasSuffix(line, "\\") {
			cur += strings.TrimSpace(strings.TrimSuffix(line, "\\")) + " "
			continue
		}
		parts = append(parts, cur+line)
		cur = ""
	}
	if strings.TrimSpace(cur) != "" {
		parts = append(parts, strings.TrimSpace(cur))
	}
	return strings.Join(parts, " && ")
}
