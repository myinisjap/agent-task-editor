package agent

import (
	"reflect"
	"testing"
)

func TestAntigravityUseGeminiKey(t *testing.T) {
	tests := []struct {
		name     string
		cfg      map[string]string
		env      []string
		signedIn bool
		want     bool
	}{
		{"cfg key, signed in", map[string]string{"GEMINI_API_KEY": "k"}, []string{"GEMINI_API_KEY=k"}, true, true},
		{"inherited key, no token", nil, []string{"GEMINI_API_KEY=k"}, false, true},
		{"inherited key, token", nil, []string{"GEMINI_API_KEY=k"}, true, false},
		{"no key", nil, []string{"A=b"}, false, false},
		{"cfg blanks inherited key", map[string]string{"GEMINI_API_KEY": ""}, []string{"GEMINI_API_KEY="}, false, false},
		{"cfg ADC + inherited key", map[string]string{"AGY_ADC_AUTH": "1"}, []string{"GEMINI_API_KEY=k", "AGY_ADC_AUTH=1"}, false, false},
		{"inherited ADC + inherited key", nil, []string{"GEMINI_API_KEY=k", "GOOGLE_APPLICATION_CREDENTIALS=/x"}, false, false},
		{"cfg key + inherited ADC", map[string]string{"GEMINI_API_KEY": "k"}, []string{"GEMINI_API_KEY=k", "AGY_ADC_AUTH=1"}, false, true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := AntigravityUseGeminiKey(tc.cfg, tc.env, func() bool { return tc.signedIn }); got != tc.want {
				t.Errorf("got %v want %v", got, tc.want)
			}
		})
	}
}

func TestAntigravityChatArgs(t *testing.T) {
	no := func() bool { return false }
	want := []string{"--settings", `{"modelProvider":"gemini"}`}
	if got := AntigravityChatArgs(map[string]string{"GEMINI_API_KEY": "k"}, nil, no); !reflect.DeepEqual(got, want) {
		t.Errorf("got %v", got)
	}
	if got := AntigravityChatArgs(nil, nil, no); got != nil {
		t.Errorf("got %v", got)
	}
}
