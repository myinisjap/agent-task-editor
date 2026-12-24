package providers

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestParseAntigravityModels(t *testing.T) {
	tests := []struct {
		name    string
		in      string
		want    []string
		def     string
		wantErr bool
	}{
		{"strings", `["a","b"]`, []string{"a", "b"}, "a", false},
		{"dups blanks", `["a"," ","a","b"]`, []string{"a", "b"}, "a", false},
		{"objects id", `[{"id":"a"},{"id":"b"}]`, []string{"a", "b"}, "a", false},
		{"name", `[{"name":"a"}]`, []string{"a"}, "a", false},
		{"model", `[{"model":"a"}]`, []string{"a"}, "a", false},
		{"displayName", `[{"displayName":"a"}]`, []string{"a"}, "a", false},
		{"precedence", `[{"name":"n","id":"i"}]`, []string{"i"}, "i", false},
		{"isDefault", `[{"id":"a"},{"id":"b","isDefault":true}]`, []string{"a", "b"}, "b", false},
		{"models wrap", `{"models":["a","b"]}`, []string{"a", "b"}, "a", false},
		{"data wrap", `{"data":[{"id":"a"}]}`, []string{"a"}, "a", false},
		{"items wrap", `{"items":["a"]}`, []string{"a"}, "a", false},
		{"wrapper default", `{"models":["a","b"],"default":"b"}`, []string{"a", "b"}, "b", false},
		{"mixed", `["a",{"id":"b"}]`, []string{"a", "b"}, "a", false},
		{"empty obj", `{}`, nil, "", true},
		{"string", `"str"`, nil, "", true},
		{"number", `42`, nil, "", true},
		{"null", `null`, nil, "", true},
		{"invalid", `not json`, nil, "", true},
		{"empty arr", `[]`, nil, "", true},
		{"empty input", ``, nil, "", true},
		{"no names", `[{"x":1}]`, nil, "", true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, def, err := parseAntigravityModels([]byte(tc.in))
			if (err != nil) != tc.wantErr {
				t.Fatalf("err=%v wantErr=%v", err, tc.wantErr)
			}
			if !tc.wantErr && (!reflect.DeepEqual(got, tc.want) || def != tc.def) {
				t.Fatalf("got %v/%q want %v/%q", got, def, tc.want, tc.def)
			}
		})
	}
}

func writeModelsAgy(t *testing.T, body string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "agy")
	if err := os.WriteFile(p, []byte("#!/bin/sh\n"+body), 0o755); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestListAntigravityModels_FakeBinary(t *testing.T) {
	counter := filepath.Join(t.TempDir(), "count")
	bin := writeModelsAgy(t, `[ "$*" = "--output-format json models" ] || exit 2
echo x >> `+counter+`
echo '{"models":[{"id":"m1"},{"id":"m2","default":true}]}'
`)
	for i := 0; i < 2; i++ {
		got, def, err := ListAntigravityModels(context.Background(), bin)
		if err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(got, []string{"m1", "m2"}) || def != "m2" {
			t.Fatalf("got %v %q", got, def)
		}
	}
	b, _ := os.ReadFile(counter)
	if n := strings.Count(string(b), "x"); n != 1 {
		t.Fatalf("ran %d times, want 1 (cache)", n)
	}
}

func TestListAntigravityModels_Failures(t *testing.T) {
	for name, bin := range map[string]string{
		"exit1":   writeModelsAgy(t, "echo boom >&2\nexit 1\n"),
		"garbage": writeModelsAgy(t, "echo hello\n"),
		"missing": "/nonexistent/agy",
	} {
		t.Run(name, func(t *testing.T) {
			if _, _, err := ListAntigravityModels(context.Background(), bin); err == nil {
				t.Fatal("expected error")
			}
		})
	}
}

func TestAntigravityModelsArgs(t *testing.T) {
	if got := antigravityModelsArgs(false); !reflect.DeepEqual(got, []string{"--output-format", "json", "models"}) {
		t.Errorf("got %v", got)
	}
	want := []string{"--settings", `{"modelProvider":"gemini"}`, "--output-format", "json", "models"}
	if got := antigravityModelsArgs(true); !reflect.DeepEqual(got, want) {
		t.Errorf("got %v", got)
	}
}
