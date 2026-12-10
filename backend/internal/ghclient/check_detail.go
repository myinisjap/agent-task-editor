package ghclient

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/myinisjap/agent-task-editor/backend/internal/forge"
	"github.com/myinisjap/agent-task-editor/backend/internal/metrics"
)

var _ forge.CheckDetailer = GitHub{}

// maxLogTail bounds how much of a job log is held in memory.
const maxLogTail = 4 << 20

// FailedCheckDetail implements forge.CheckDetailer.
func (GitHub) FailedCheckDetail(ctx context.Context, repoName string, c forge.Check, maxBytes int) (forge.CheckDetail, error) {
	return GetFailedCheckDetail(ctx, repoName, c, maxBytes)
}

var jobIDRe = regexp.MustCompile(`/actions/runs/\d+/jobs?/(\d+)(?:[/?#]|$)`)

// parseJobID extracts the Actions job id from a check's details URL. Commit
// statuses and external CI links yield false.
func parseJobID(link string) (int64, bool) {
	m := jobIDRe.FindStringSubmatch(link)
	if m == nil {
		return 0, false
	}
	id, err := strconv.ParseInt(m[1], 10, 64)
	return id, err == nil && id > 0
}

// GetFailedCheckDetail looks up the failed step names and a log excerpt for a
// GitHub Actions job. A non-GHA link returns the zero detail and nil error
// without any API call. If the job lookup succeeds but the log fetch fails,
// the detail carries the steps (empty excerpt) alongside the error.
func GetFailedCheckDetail(ctx context.Context, repoName string, c forge.Check, maxBytes int) (forge.CheckDetail, error) {
	var d forge.CheckDetail
	id, ok := parseJobID(c.Link)
	if !ok {
		return d, nil
	}
	metrics.GhCallsTotal.WithLabelValues("check_detail").Inc()
	base := fmt.Sprintf("%s/actions/jobs/%d", repoPath(repoName), id)
	body, _, err := apiDo(ctx, http.MethodGet, base, nil)
	if err != nil {
		return d, err
	}
	var job struct {
		Steps []struct {
			Name       string `json:"name"`
			Conclusion string `json:"conclusion"`
		} `json:"steps"`
	}
	if err := json.Unmarshal(body, &job); err != nil {
		return d, err
	}
	for _, st := range job.Steps {
		if st.Conclusion == "failure" || st.Conclusion == "timed_out" {
			d.FailedSteps = append(d.FailedSteps, st.Name)
		}
	}
	logBytes, err := apiGetText(ctx, base+"/logs", maxLogTail)
	if err != nil {
		return d, err
	}
	d.LogExcerpt = ExtractLogExcerpt(string(logBytes), maxBytes)
	return d, nil
}

var (
	tsPrefixRe  = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}(\.\d+)?Z ?`)
	ansiRe      = regexp.MustCompile(`\x1b\[[0-9;?]*[ -/]*[@-~]`)
	interestRe  = regexp.MustCompile(`--- FAIL|^\s*FAIL\s|×|_test\.go:\d+:|Error:`)
	fenceSpoof  = []string{"--- BEGIN CI LOG EXCERPT", "--- END CI LOG EXCERPT"}
	maxTailRows = 80
)

const truncMarker = "… (truncated)"

// ExtractLogExcerpt reduces a raw GitHub Actions job log to a bounded excerpt
// of the failing step: timestamps and ANSI codes stripped, centred on
// test-failure lines when present, otherwise the lines just before the first
// ##[error]. The result is at most maxBytes and valid UTF-8.
func ExtractLogExcerpt(log string, maxBytes int) string {
	if strings.TrimSpace(log) == "" || maxBytes <= 0 {
		return ""
	}
	raw := strings.Split(log, "\n")
	lines := make([]string, 0, len(raw))
	for _, l := range raw {
		l = strings.TrimSuffix(l, "\r")
		l = strings.TrimPrefix(l, "\xef\xbb\xbf")
		l = tsPrefixRe.ReplaceAllString(l, "")
		l = ansiRe.ReplaceAllString(l, "")
		if strings.HasPrefix(l, "##[endgroup]") {
			continue
		}
		lines = append(lines, l)
	}
	for len(lines) > 0 && strings.TrimSpace(lines[len(lines)-1]) == "" {
		lines = lines[:len(lines)-1]
	}
	if len(lines) == 0 {
		return ""
	}

	errIdx, hasErr := len(lines)-1, false
	for i, l := range lines {
		if strings.Contains(l, "##[error]") {
			errIdx, hasErr = i, true
			break
		}
	}
	start := errIdx - 400
	for i := errIdx; i >= 0; i-- {
		if strings.HasPrefix(lines[i], "##[group]Run ") {
			start = i
			break
		}
	}
	if start < 0 {
		start = 0
	}

	var out []string
	preferred := false
	var matches []int
	for i := start; i <= errIdx; i++ {
		if interestRe.MatchString(lines[i]) && !strings.Contains(lines[i], "##[error]") {
			matches = append(matches, i)
		}
	}
	if len(matches) > 0 {
		preferred = true
		type rng struct{ a, b int }
		var rs []rng
		for _, m := range matches {
			a, b := max(start, m-2), min(errIdx, m+4)
			if n := len(rs); n > 0 && a <= rs[n-1].b+1 {
				rs[n-1].b = max(rs[n-1].b, b)
			} else {
				rs = append(rs, rng{a, b})
			}
		}
		count := 0
	outer:
		for k, r := range rs {
			if k > 0 {
				out = append(out, "…")
			}
			for i := r.a; i <= r.b; i++ {
				if count >= maxTailRows {
					out = append(out, "…")
					break outer
				}
				out = append(out, lines[i])
				count++
			}
		}
		if hasErr {
			out = append(out, lines[errIdx])
		}
	} else {
		out = lines[max(start, errIdx-maxTailRows) : errIdx+1]
	}

	// Neutralise fence spoofing.
	res := make([]string, len(out))
	for i, l := range out {
		for _, f := range fenceSpoof {
			if strings.HasPrefix(l, f) {
				l = "> " + l
				break
			}
		}
		res[i] = l
	}
	s := strings.TrimSpace(strings.Join(res, "\n"))
	if len(s) <= maxBytes {
		return s
	}
	budget := maxBytes - len(truncMarker) - 1
	if budget <= 0 {
		return validPrefix(s, maxBytes)
	}
	if preferred {
		cut := validPrefix(s, budget)
		if i := strings.LastIndex(cut, "\n"); i > 0 {
			cut = cut[:i]
		}
		return cut + "\n" + truncMarker
	}
	cut := validSuffix(s, budget)
	if i := strings.Index(cut, "\n"); i >= 0 {
		cut = cut[i+1:]
	}
	return truncMarker + "\n" + cut
}

func validPrefix(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}

func validSuffix(s string, n int) string {
	if len(s) <= n {
		return s
	}
	i := len(s) - n
	for i < len(s) && !utf8.RuneStart(s[i]) {
		i++
	}
	return s[i:]
}
