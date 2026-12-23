package agent

import "testing"

func TestTailRunes(t *testing.T) {
	if got := tailRunes("abc", 5); got != "abc" {
		t.Errorf("got %q", got)
	}
	if got := tailRunes("héllo wörld", 5); got != "…wörld" {
		t.Errorf("got %q", got)
	}
}
