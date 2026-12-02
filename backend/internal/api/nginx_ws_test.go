package api_test

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// TestNginxProxiesWebSocketRoutes ensures every WebSocket route reachable via
// the bundled nginx has a location that forwards the Upgrade headers.
// When adding a new WebSocket route, add it to wsRoutes below.
func TestNginxProxiesWebSocketRoutes(t *testing.T) {
	wsRoutes := []string{
		"/tasks/ws",
		"/tasks/api/v1/chat/sessions/abc123/terminal",
		"/tasks/api/v1/providers/claude/login",
	}
	conf, err := os.ReadFile(filepath.Join(filepath.Dir(openAPIRepoRootPath(t)), "frontend", "nginx.conf"))
	if err != nil {
		t.Fatal(err)
	}
	type loc struct{ mod, pat, body string }
	var locs []loc
	re := regexp.MustCompile(`location\s+(~\*?|=)?\s*(\S+)\s*\{([^}]*)\}`)
	for _, m := range re.FindAllStringSubmatch(string(conf), -1) {
		locs = append(locs, loc{m[1], m[2], m[3]})
	}
	for _, path := range wsRoutes {
		var chosen *loc
		for i, l := range locs {
			if l.mod == "=" && l.pat == path {
				chosen = &locs[i]
				break
			}
		}
		if chosen == nil {
			for i, l := range locs {
				if strings.HasPrefix(l.mod, "~") && regexp.MustCompile(l.pat).MatchString(path) {
					chosen = &locs[i]
					break
				}
			}
		}
		if chosen == nil {
			for i, l := range locs {
				if l.mod == "" && strings.HasPrefix(path, l.pat) && (chosen == nil || len(l.pat) > len(chosen.pat)) {
					chosen = &locs[i]
				}
			}
		}
		if chosen == nil {
			t.Errorf("%s: no nginx location matches", path)
			continue
		}
		for _, want := range []string{"proxy_http_version 1.1", "proxy_set_header Upgrade $http_upgrade", "proxy_set_header Connection"} {
			if !strings.Contains(chosen.body, want) {
				t.Errorf("%s: location %q lacks %q", path, chosen.pat, want)
			}
		}
	}
}
