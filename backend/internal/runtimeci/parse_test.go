package runtimeci

import "testing"

func wf(steps string) []byte {
	return []byte("jobs:\n  build:\n    name: Build\n    steps:\n" + steps)
}

func TestParseWorkflow(t *testing.T) {
	files := map[string]string{
		".nvmrc":       "# c\nv20.1.0\n",
		"lts.nvmrc":    "lts/*\n",
		"go.mod":       "module x\n\ngo 1.22.1\ntoolchain go1.23.4\n",
		"plain/go.mod": "module x\n\ngo 1.22.1\n",
		"package.json": "{}",
	}
	read := func(p string) ([]byte, bool) { s, ok := files[p]; return []byte(s), ok }

	tests := []struct {
		name   string
		steps  string
		want   string
		reason string
		lang   string
	}{
		{"node unquoted", "      - uses: actions/setup-node@v4\n        with:\n          node-version: 22\n", "22", "", "node"},
		{"node quoted", "      - uses: actions/setup-node@v4\n        with:\n          node-version: \"22\"\n", "22", "", "node"},
		{"node 22.x", "      - uses: actions/setup-node@v4\n        with:\n          node-version: 22.x\n", "22", "", "node"},
		{"node v22.4.1", "      - uses: actions/setup-node@v4\n        with:\n          node-version: v22.4.1\n", "22", "", "node"},
		{"node sha ref", "      - uses: actions/setup-node@aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa # v4\n        with:\n          node-version: 24\n", "24", "", "node"},
		{"go unquoted float trap", "      - uses: actions/setup-go@v5\n        with:\n          go-version: 1.20\n", "1.20", "", "go"},
		{"go quoted patch", "      - uses: actions/setup-go@v5\n        with:\n          go-version: \"1.27.4\"\n", "1.27", "", "go"},
		{"go prefix", "      - uses: actions/setup-go@v5\n        with:\n          go-version: go1.27\n", "1.27", "", "go"},
		{"matrix", "      - uses: actions/setup-node@v4\n        with:\n          node-version: ${{ matrix.node }}\n", "", "expression/matrix", "node"},
		{"lts", "      - uses: actions/setup-node@v4\n        with:\n          node-version: lts/*\n", "", "range or alias", "node"},
		{"stable", "      - uses: actions/setup-go@v5\n        with:\n          go-version: stable\n", "", "range or alias", "go"},
		{"nvmrc", "      - uses: actions/setup-node@v4\n        with:\n          node-version-file: .nvmrc\n", "20", "", "node"},
		{"nvmrc lts", "      - uses: actions/setup-node@v4\n        with:\n          node-version-file: lts.nvmrc\n", "", "range or alias", "node"},
		{"go.mod toolchain", "      - uses: actions/setup-go@v5\n        with:\n          go-version-file: go.mod\n", "1.23", "", "go"},
		{"go.mod no toolchain", "      - uses: actions/setup-go@v5\n        with:\n          go-version-file: plain/go.mod\n", "1.22", "", "go"},
		{"missing file", "      - uses: actions/setup-go@v5\n        with:\n          go-version-file: nope/go.mod\n", "", "not found", "go"},
		{"package.json", "      - uses: actions/setup-node@v4\n        with:\n          node-version-file: package.json\n", "", "package.json not supported", "node"},
		{"traversal", "      - uses: actions/setup-node@v4\n        with:\n          node-version-file: ../x\n", "", "unsafe", "node"},
		{"no version", "      - uses: actions/setup-node@v4\n", "", "no version specified", "node"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := ParseWorkflow("ci.yml", wf(tc.steps), read)
			if err != nil || len(got) != 1 {
				t.Fatalf("got %v err %v", got, err)
			}
			g := got[0]
			if g.Lang != tc.lang || g.Version != tc.want {
				t.Fatalf("got %+v", g)
			}
			if tc.reason != "" && !contains(g.Reason, tc.reason) {
				t.Fatalf("reason %q want %q", g.Reason, tc.reason)
			}
			if g.Source.Workflow != "ci.yml" || g.Source.Job != "Build" {
				t.Fatalf("source %+v", g.Source)
			}
		})
	}
}

func contains(s, sub string) bool {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
}

func TestParseWorkflow_MultiJobAndIgnored(t *testing.T) {
	y := `jobs:
  a:
    steps:
      - uses: actions/checkout@v4
      - run: echo hi
      - uses: actions/setup-node@v4
        with: {node-version: 22}
  b:
    name: Other
    steps:
      - uses: actions/setup-node@v4
        with: {node-version: 24}
  c:
    uses: ./.github/workflows/x.yml
`
	got, err := ParseWorkflow("ci.yml", []byte(y), nil)
	if err != nil || len(got) != 2 {
		t.Fatalf("%v %v", got, err)
	}
	if got[0].Version != "22" || got[0].Source.Job != "a" || got[1].Version != "24" || got[1].Source.Job != "Other" {
		t.Fatalf("%+v", got)
	}
}

func TestParseWorkflow_InvalidYAML(t *testing.T) {
	if _, err := ParseWorkflow("ci.yml", []byte("jobs: [:\n"), nil); err == nil {
		t.Fatal("expected error")
	}
}
