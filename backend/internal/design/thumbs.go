package design

import (
	"strconv"
	"strings"
)

// FileCSP is the Content-Security-Policy sent with every design artifact, by
// the file endpoint and by the thumbnail renderer. The sandbox directive in a
// header CSP gives the page an opaque origin.
const FileCSP = "default-src 'none'; style-src 'unsafe-inline'; script-src 'unsafe-inline'; img-src data:; font-src data:; sandbox allow-scripts"

// ThumbRoutePrefix prefixes the stored route of a design thumbnail.
const ThumbRoutePrefix = "design/r"

// MaxThumbFiles caps how many HTML artifacts are rendered per revision.
const MaxThumbFiles = 20

// ThumbRoute is the preview-image route for artifact path of revision rev.
func ThumbRoute(rev int64, path string) string {
	return ThumbRoutePrefix + strconv.FormatInt(rev, 10) + "/" + path
}

// ParseThumbRoute is the inverse of ThumbRoute.
func ParseThumbRoute(route string) (rev int64, path string, ok bool) {
	rest, found := strings.CutPrefix(route, ThumbRoutePrefix)
	if !found {
		return 0, "", false
	}
	num, path, found := strings.Cut(rest, "/")
	if !found || path == "" {
		return 0, "", false
	}
	n, err := strconv.ParseInt(num, 10, 64)
	if err != nil || n < 1 {
		return 0, "", false
	}
	return n, path, true
}
