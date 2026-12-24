// Package boardlink builds links into the web UI from the one configured
// base address (NOTIFY_BASE_URL), so notifications, PR text and prompts all
// agree.
//
// The built UI is served under /tasks/ (router basename), so the task page of
// task X is <site>/tasks/tasks/X. The base may be given as the site address
// ("https://ate.example.com") or with the UI prefix already on it
// ("https://ate.example.com/tasks"); both give the same links.
package boardlink

import (
	"net/url"
	"strings"
)

// appRoot returns the address the UI is served from, or "" for an empty base.
func appRoot(base string) string {
	base = strings.TrimRight(strings.TrimSpace(base), "/")
	if base == "" {
		return ""
	}
	if strings.HasSuffix(base, "/tasks") {
		return base
	}
	return base + "/tasks"
}

// TaskURL returns the task page URL, or "" when base or taskID is empty.
func TaskURL(base, taskID string) string {
	root := appRoot(base)
	if root == "" || taskID == "" {
		return ""
	}
	return root + "/tasks/" + url.PathEscape(taskID)
}

// BoardURL returns the board page URL, or "" when base is empty.
func BoardURL(base string) string {
	root := appRoot(base)
	if root == "" {
		return ""
	}
	return root + "/board"
}
