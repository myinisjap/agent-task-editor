package design

import "testing"

func TestThumbRoute(t *testing.T) {
	for _, p := range []string{"a.html", "mock/ups/b.html"} {
		r := ThumbRoute(3, p)
		rev, path, ok := ParseThumbRoute(r)
		if !ok || rev != 3 || path != p {
			t.Errorf("%q -> %d %q %v", r, rev, path, ok)
		}
	}
	for _, bad := range []string{"", "/", "design/rX/a", "design/r1/", "design/r1", "design/r0/a", "x/design/r1/a"} {
		if _, _, ok := ParseThumbRoute(bad); ok {
			t.Errorf("%q accepted", bad)
		}
	}
}
