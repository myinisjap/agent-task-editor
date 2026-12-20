// Package runtimeci compares a repo's runtime pins (Node/Go) against the
// versions its GitHub Actions workflows use. Deterministic, read-only, no
// network and no model calls.
package runtimeci

import (
	"fmt"
	"path"
	"regexp"
	"strings"

	"gopkg.in/yaml.v3"
)

// Source locates a CI version in a workflow.
type Source struct {
	Workflow string `json:"workflow"`
	Job      string `json:"job"`
}

// CIVersion is one setup-node / setup-go step's version.
type CIVersion struct {
	Lang    string `json:"lang"`
	Version string `json:"version"` // normalized; "" when undeterminable
	Raw     string `json:"raw"`
	Reason  string `json:"reason,omitempty"`
	Source  Source `json:"source"`
}

// FileReader reads a repo-relative path at the checked commit.
type FileReader func(path string) ([]byte, bool)

var (
	nodeRe = regexp.MustCompile(`^(\d+)(\.(\d+|x|\*))*$`)
	goRe   = regexp.MustCompile(`^(\d+)\.(\d+)(\.(\d+|x))?([a-z]+\d+)?$`)
)

// NormalizeNode returns the Node major version, or "" if not determinable.
func NormalizeNode(v string) string {
	v = strings.TrimPrefix(strings.TrimSpace(v), "v")
	if m := nodeRe.FindStringSubmatch(v); m != nil {
		return m[1]
	}
	return ""
}

// NormalizeGo returns Go major.minor, or "" if not determinable.
func NormalizeGo(v string) string {
	v = strings.TrimPrefix(strings.TrimSpace(v), "go")
	if m := goRe.FindStringSubmatch(v); m != nil {
		return m[1] + "." + m[2]
	}
	return ""
}

func normalize(lang, v string) string {
	if lang == "node" {
		return NormalizeNode(v)
	}
	return NormalizeGo(v)
}

type step struct {
	Name string               `yaml:"name"`
	Run  string               `yaml:"run"`
	Uses string               `yaml:"uses"`
	With map[string]yaml.Node `yaml:"with"`
}

type job struct {
	Name  string `yaml:"name"`
	Steps []step `yaml:"steps"`
}

type workflowDoc struct {
	Jobs yaml.Node `yaml:"jobs"`
}

// ParseWorkflow extracts setup-node/setup-go versions from one workflow file.
func ParseWorkflow(name string, data []byte, read FileReader) ([]CIVersion, error) {
	var doc workflowDoc
	if err := yaml.Unmarshal(data, &doc); err != nil {
		return nil, fmt.Errorf("parse %s: %w", name, err)
	}
	var out []CIVersion
	if doc.Jobs.Kind != yaml.MappingNode {
		return nil, nil
	}
	for i := 0; i+1 < len(doc.Jobs.Content); i += 2 {
		id := doc.Jobs.Content[i].Value
		var j job
		if err := doc.Jobs.Content[i+1].Decode(&j); err != nil {
			continue
		}
		label := id
		if j.Name != "" {
			label = j.Name
		}
		for _, s := range j.Steps {
			uses := strings.ToLower(strings.TrimSpace(s.Uses))
			if k := strings.Index(uses, "@"); k >= 0 {
				uses = uses[:k]
			}
			var lang, key string
			switch uses {
			case "actions/setup-node":
				lang, key = "node", "node-version"
			case "actions/setup-go":
				lang, key = "go", "go-version"
			default:
				continue
			}
			v := CIVersion{Lang: lang, Source: Source{Workflow: name, Job: label}}
			val := withValue(s.With, key)
			file := withValue(s.With, key+"-file")
			switch {
			case val != "":
				v.Raw = val
				if strings.Contains(val, "${{") {
					v.Reason = "expression/matrix"
				} else if v.Version = normalize(lang, val); v.Version == "" {
					v.Reason = fmt.Sprintf("range or alias %q", val)
				}
			case file != "":
				v.Raw = key + "-file: " + file
				if strings.Contains(file, "${{") {
					v.Reason = "expression/matrix"
				} else {
					v.Version, v.Reason = resolveFile(lang, file, read)
				}
			default:
				v.Reason = "no version specified"
			}
			out = append(out, v)
		}
	}
	return out, nil
}

func withValue(with map[string]yaml.Node, key string) string {
	n, ok := with[key]
	if !ok || n.Kind != yaml.ScalarNode {
		return ""
	}
	return strings.TrimSpace(n.Value)
}

func resolveFile(lang, file string, read FileReader) (string, string) {
	p := path.Clean(strings.TrimPrefix(file, "./"))
	if path.IsAbs(p) || p == ".." || strings.HasPrefix(p, "../") || p == "." {
		return "", "unsafe version file path " + file
	}
	base := path.Base(p)
	if base == "package.json" {
		return "", "package.json not supported"
	}
	if read == nil {
		return "", fmt.Sprintf("version file %s not found on default branch", p)
	}
	data, ok := read(p)
	if !ok {
		return "", fmt.Sprintf("version file %s not found on default branch", p)
	}
	var raw string
	switch base {
	case ".tool-versions":
		raw = toolVersion(lang, string(data))
	case "go.mod", "go.work":
		raw = goModVersion(string(data))
	default:
		raw = firstLine(string(data))
	}
	if raw == "" {
		return "", fmt.Sprintf("no %s version found in %s", lang, p)
	}
	v := normalize(lang, raw)
	if v == "" {
		return "", fmt.Sprintf("range or alias %q in %s", raw, p)
	}
	return v, ""
}

func firstLine(s string) string {
	for _, l := range strings.Split(s, "\n") {
		l = strings.TrimSpace(l)
		if l != "" && !strings.HasPrefix(l, "#") {
			return l
		}
	}
	return ""
}

func toolVersion(lang, s string) string {
	for _, l := range strings.Split(s, "\n") {
		f := strings.Fields(l)
		if len(f) < 2 || strings.HasPrefix(f[0], "#") {
			continue
		}
		if lang == "node" && (f[0] == "nodejs" || f[0] == "node") {
			return f[1]
		}
		if lang == "go" && (f[0] == "golang" || f[0] == "go") {
			return f[1]
		}
	}
	return ""
}

func goModVersion(s string) string {
	goDir, toolchain := "", ""
	for _, l := range strings.Split(s, "\n") {
		f := strings.Fields(l)
		if len(f) < 2 {
			continue
		}
		switch f[0] {
		case "go":
			if goDir == "" {
				goDir = f[1]
			}
		case "toolchain":
			if toolchain == "" {
				toolchain = f[1]
			}
		}
	}
	if toolchain != "" && toolchain != "default" {
		return toolchain
	}
	return goDir
}
