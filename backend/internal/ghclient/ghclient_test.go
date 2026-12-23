package ghclient

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/myinisjap/agent-task-editor/backend/internal/forge"
)

type recorded struct {
	Method, Path, Query, Body, Auth string
}

// fakeAPI starts a server answering via h, points the client at it, and
// records every request.
func fakeAPI(t *testing.T, h func(r recorded, w http.ResponseWriter, req *http.Request)) *[]recorded {
	t.Helper()
	var reqs []recorded
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		b, _ := io.ReadAll(req.Body)
		r := recorded{req.Method, req.URL.Path, req.URL.RawQuery, string(b), req.Header.Get("Authorization")}
		reqs = append(reqs, r)
		h(r, w, req)
	}))
	t.Cleanup(srv.Close)
	t.Setenv("GITHUB_API_URL", srv.URL)
	t.Setenv("GH_TOKEN", "tok123")
	return &reqs
}

func jsonOK(w http.ResponseWriter, body string) {
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write([]byte(body))
}

func TestAuthHeaderSent(t *testing.T) {
	reqs := fakeAPI(t, func(r recorded, w http.ResponseWriter, _ *http.Request) { jsonOK(w, `[]`) })
	if _, err := GetPRReviews(context.Background(), "acme/widgets", 1); err != nil {
		t.Fatal(err)
	}
	if (*reqs)[0].Auth != "Bearer tok123" {
		t.Errorf("auth = %q", (*reqs)[0].Auth)
	}
}

func TestGetPRForBranch(t *testing.T) {
	cases := []struct {
		name, json, state string
		want              string
		num               int
	}{
		{"open", `[{"state":"open","number":1,"html_url":"u1"}]`, "", "pr_open", 1},
		{"merged", `[{"state":"closed","merged_at":"2024-01-01T00:00:00Z","number":2,"html_url":"u2"}]`, "", "pr_merged", 2},
		{"closed", `[{"state":"closed","number":3,"html_url":"u3"}]`, "", "pr_closed", 3},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			reqs := fakeAPI(t, func(r recorded, w http.ResponseWriter, _ *http.Request) { jsonOK(w, tc.json) })
			st, url, n, err := GetPRForBranch(context.Background(), "acme/widgets", "feat-x")
			if err != nil || st != tc.want || n != tc.num || url != fmt.Sprintf("u%d", tc.num) {
				t.Fatalf("got (%q,%q,%d,%v)", st, url, n, err)
			}
			r := (*reqs)[0]
			if r.Path != "/repos/acme/widgets/pulls" || !strings.Contains(r.Query, "head=acme%3Afeat-x") {
				t.Errorf("request = %+v", r)
			}
		})
	}
}

func TestGetPRForBranch_NoPR(t *testing.T) {
	for _, exists := range []bool{true, false} {
		fakeAPI(t, func(r recorded, w http.ResponseWriter, _ *http.Request) {
			if strings.HasSuffix(r.Path, "/pulls") {
				jsonOK(w, `[]`)
				return
			}
			if !exists {
				http.Error(w, `{"message":"Branch not found"}`, 404)
				return
			}
			jsonOK(w, `{}`)
		})
		st, _, n, err := GetPRForBranch(context.Background(), "acme/widgets", "feat/x")
		want := ""
		if exists {
			want = "pushed"
		}
		if err != nil || st != want || n != 0 {
			t.Errorf("exists=%v got (%q,%d,%v)", exists, st, n, err)
		}
	}
}

func TestGetPRForBranch_Error(t *testing.T) {
	fakeAPI(t, func(r recorded, w http.ResponseWriter, _ *http.Request) { http.Error(w, "boom", 500) })
	if _, _, _, err := GetPRForBranch(context.Background(), "acme/widgets", "b"); err == nil {
		t.Fatal("want error")
	}
}

func TestCreatePR_ExistingShortCircuit(t *testing.T) {
	reqs := fakeAPI(t, func(r recorded, w http.ResponseWriter, _ *http.Request) {
		jsonOK(w, `[{"state":"open","number":5,"html_url":"u5"}]`)
	})
	st, u, err := CreatePR(context.Background(), "acme/widgets", "b", "main", "t", "b")
	if err != nil || st != "pr_open" || u != "u5" || len(*reqs) != 1 {
		t.Fatalf("got (%q,%q,%v) reqs=%d", st, u, err, len(*reqs))
	}
}

func TestCreatePR_CreatesNewWithDefaultBase(t *testing.T) {
	reqs := fakeAPI(t, func(r recorded, w http.ResponseWriter, _ *http.Request) {
		switch {
		case r.Method == "POST":
			w.WriteHeader(201)
			jsonOK(w, `{"number":9,"html_url":"u9"}`)
		case strings.HasSuffix(r.Path, "/pulls"):
			jsonOK(w, `[]`)
		case strings.Contains(r.Path, "/branches/"):
			jsonOK(w, `{}`)
		default:
			jsonOK(w, `{"default_branch":"develop"}`)
		}
	})
	st, u, err := CreatePR(context.Background(), "acme/widgets", "b", "", "T", "B")
	if err != nil || st != "pr_open" || u != "u9" {
		t.Fatalf("got (%q,%q,%v)", st, u, err)
	}
	last := (*reqs)[len(*reqs)-1]
	var p map[string]string
	_ = json.Unmarshal([]byte(last.Body), &p)
	if p["base"] != "develop" || p["head"] != "b" || p["title"] != "T" || p["body"] != "B" {
		t.Errorf("payload = %v", p)
	}
}

func TestCreatePR_RaceAlreadyExists(t *testing.T) {
	listCalls := 0
	fakeAPI(t, func(r recorded, w http.ResponseWriter, _ *http.Request) {
		switch {
		case r.Method == "POST":
			w.WriteHeader(422)
			jsonOK(w, `{"message":"Validation Failed","errors":[{"message":"A pull request already exists for acme:b."}]}`)
		case strings.HasSuffix(r.Path, "/pulls"):
			listCalls++
			if listCalls == 1 {
				jsonOK(w, `[]`)
			} else {
				jsonOK(w, `[{"state":"open","number":7,"html_url":"u7"}]`)
			}
		default:
			jsonOK(w, `{}`)
		}
	})
	st, u, err := CreatePR(context.Background(), "acme/widgets", "b", "main", "t", "b")
	if err != nil || st != "pr_open" || u != "u7" {
		t.Fatalf("got (%q,%q,%v)", st, u, err)
	}
}

func TestGetPRHead(t *testing.T) {
	cases := []struct {
		mergeable string
		want      forge.Mergeability
	}{{"true", MergeableClean}, {"false", MergeableConflicting}, {"null", MergeableUnknown}}
	for _, tc := range cases {
		fakeAPI(t, func(r recorded, w http.ResponseWriter, _ *http.Request) {
			if strings.HasSuffix(r.Path, "/pulls") {
				jsonOK(w, `[{"number":4}]`)
				return
			}
			jsonOK(w, `{"number":4,"state":"open","html_url":"u4","updated_at":"T","mergeable":`+tc.mergeable+`,"head":{"sha":"abc"},"base":{"ref":"main"}}`)
		})
		h, err := GetPRHead(context.Background(), "acme/widgets", "b")
		if err != nil {
			t.Fatal(err)
		}
		if h.Number != 4 || h.HeadSHA != "abc" || h.BaseRef != "main" || h.State != "pr_open" || h.URL != "u4" || h.UpdatedAt != "T" || h.Mergeable != tc.want {
			t.Errorf("mergeable=%s got %+v", tc.mergeable, h)
		}
	}
}

func TestGetPRHead_NoPR(t *testing.T) {
	for _, exists := range []bool{true, false} {
		fakeAPI(t, func(r recorded, w http.ResponseWriter, _ *http.Request) {
			if strings.HasSuffix(r.Path, "/pulls") {
				jsonOK(w, `[]`)
			} else if exists {
				jsonOK(w, `{}`)
			} else {
				http.Error(w, "{}", 404)
			}
		})
		h, err := GetPRHead(context.Background(), "acme/widgets", "b")
		if err != nil {
			t.Fatal(err)
		}
		want := forge.PRHead{}
		if exists {
			want.State = "pushed"
		}
		if h != want {
			t.Errorf("exists=%v got %+v", exists, h)
		}
	}
}

func TestGetPRReviews_Paginated(t *testing.T) {
	var srvURL string
	fakeAPI(t, func(r recorded, w http.ResponseWriter, req *http.Request) {
		if req.URL.Query().Get("page") == "2" {
			jsonOK(w, `[{"id":2,"state":"approved","body":"b2","user":{"login":"bob"},"submitted_at":"s2","author_association":"member"}]`)
			return
		}
		w.Header().Set("Link", `<`+srvURL+r.Path+`?per_page=100&page=2>; rel="next"`)
		jsonOK(w, `[{"id":1,"state":"changes_requested","body":"b1","user":{"login":"al"},"submitted_at":"s1","author_association":"owner"}]`)
	})
	srvURL = strings.TrimSuffix(apiBase(), "/")
	rs, err := GetPRReviews(context.Background(), "acme/widgets", 3)
	if err != nil || len(rs) != 2 {
		t.Fatalf("got %v %v", rs, err)
	}
	if rs[0].ID != "1" || rs[0].State != "CHANGES_REQUESTED" || rs[0].Author != "al" || rs[0].AuthorAssociation != "OWNER" || rs[1].Author != "bob" {
		t.Errorf("reviews = %+v", rs)
	}
}

func TestGetPRReviewComments(t *testing.T) {
	fakeAPI(t, func(r recorded, w http.ResponseWriter, _ *http.Request) {
		jsonOK(w, `[{"id":1,"path":"a.go","line":10,"start_line":8,"side":"RIGHT","body":"x","diff_hunk":"h","commit_id":"c","user":{"login":"al"},"created_at":"t","author_association":"MEMBER"},
		{"id":2,"path":"b.go","line":null,"body":"y","user":{"login":"bo"}}]`)
	})
	cs, err := GetPRReviewComments(context.Background(), "acme/widgets", 3)
	if err != nil || len(cs) != 2 {
		t.Fatalf("got %v %v", cs, err)
	}
	if cs[0].Line != 10 || cs[0].StartLine != 8 || cs[0].Author != "al" || cs[0].CommitID != "c" {
		t.Errorf("c0 = %+v", cs[0])
	}
	if cs[1].Line != 0 || cs[1].StartLine != 0 {
		t.Errorf("c1 = %+v", cs[1])
	}
}

func TestGetFailedChecks(t *testing.T) {
	fakeAPI(t, func(r recorded, w http.ResponseWriter, _ *http.Request) {
		switch {
		case strings.HasSuffix(r.Path, "/pulls/3"):
			jsonOK(w, `{"number":3,"head":{"sha":"abc"}}`)
		case strings.HasSuffix(r.Path, "/check-runs"):
			jsonOK(w, `{"check_runs":[{"name":"ok","conclusion":"success"},{"name":"build","conclusion":"failure","html_url":"l1"},{"name":"c","conclusion":"cancelled","html_url":"l2"},{"name":"p","conclusion":null}]}`)
		case strings.HasSuffix(r.Path, "/status"):
			jsonOK(w, `{"statuses":[{"context":"ci","state":"error","target_url":"l3"},{"context":"fine","state":"success"}]}`)
		default:
			t.Errorf("unexpected %s", r.Path)
		}
	})
	cs, err := GetFailedChecks(context.Background(), "acme/widgets", 3)
	if err != nil {
		t.Fatal(err)
	}
	want := []Check{{Name: "build", Link: "l1", Bucket: "fail"}, {Name: "c", Link: "l2", Bucket: "cancel"}, {Name: "ci", Link: "l3", Bucket: "fail"}}
	if len(cs) != len(want) {
		t.Fatalf("got %+v", cs)
	}
	for i := range want {
		if cs[i] != want[i] {
			t.Errorf("[%d] = %+v, want %+v", i, cs[i], want[i])
		}
	}
}

func TestGetFailedChecks_Error(t *testing.T) {
	fakeAPI(t, func(r recorded, w http.ResponseWriter, _ *http.Request) { http.Error(w, "x", 500) })
	if _, err := GetFailedChecks(context.Background(), "acme/widgets", 3); err == nil {
		t.Fatal("want error")
	}
}

func TestListOpenIssues(t *testing.T) {
	reqs := fakeAPI(t, func(r recorded, w http.ResponseWriter, _ *http.Request) {
		jsonOK(w, `[{"number":1,"title":"a","body":"b","html_url":"u1","author_association":"OWNER","labels":[{"name":"x"},{"name":"y"}]},
		{"number":2,"title":"pr","pull_request":{"url":"z"}}]`)
	})
	is, err := ListOpenIssues(context.Background(), "acme/widgets", "bug")
	if err != nil || len(is) != 1 {
		t.Fatalf("got %+v %v", is, err)
	}
	if is[0].Number != 1 || is[0].URL != "u1" || len(is[0].Labels) != 2 || is[0].AuthorAssociation != "OWNER" {
		t.Errorf("issue = %+v", is[0])
	}
	if q := (*reqs)[0].Query; !strings.Contains(q, "labels=bug") || !strings.Contains(q, "state=open") {
		t.Errorf("query = %q", q)
	}
}

func TestListOpenIssues_NoLabelFilter(t *testing.T) {
	reqs := fakeAPI(t, func(r recorded, w http.ResponseWriter, _ *http.Request) { jsonOK(w, `[]`) })
	if _, err := ListOpenIssues(context.Background(), "acme/widgets", ""); err != nil {
		t.Fatal(err)
	}
	if strings.Contains((*reqs)[0].Query, "labels") {
		t.Errorf("query = %q", (*reqs)[0].Query)
	}
}

func TestGetIssueComments(t *testing.T) {
	fakeAPI(t, func(r recorded, w http.ResponseWriter, _ *http.Request) {
		jsonOK(w, `[{"id":5,"body":"hi","author_association":"MEMBER","user":{"login":"al"},"created_at":"t"}]`)
	})
	cs, err := GetIssueComments(context.Background(), "acme/widgets", 2)
	if err != nil || len(cs) != 1 || cs[0].ID != "5" || cs[0].Author != "al" || cs[0].Body != "hi" {
		t.Fatalf("got %+v %v", cs, err)
	}
}

func TestIssueWrites(t *testing.T) {
	reqs := fakeAPI(t, func(r recorded, w http.ResponseWriter, _ *http.Request) { jsonOK(w, `{}`) })
	ctx := context.Background()
	if err := AddIssueLabel(ctx, "acme/widgets", 4, "agent"); err != nil {
		t.Fatal(err)
	}
	if err := CommentOnIssue(ctx, "acme/widgets", 4, "hello"); err != nil {
		t.Fatal(err)
	}
	if err := CloseIssueWithComment(ctx, "acme/widgets", 4, "done"); err != nil {
		t.Fatal(err)
	}
	want := []struct{ m, p, b string }{
		{"POST", "/repos/acme/widgets/issues/4/labels", `{"labels":["agent"]}`},
		{"POST", "/repos/acme/widgets/issues/4/comments", `{"body":"hello"}`},
		{"POST", "/repos/acme/widgets/issues/4/comments", `{"body":"done"}`},
		{"PATCH", "/repos/acme/widgets/issues/4", `{"state":"closed"}`},
	}
	if len(*reqs) != len(want) {
		t.Fatalf("reqs = %+v", *reqs)
	}
	for i, w := range want {
		g := (*reqs)[i]
		if g.Method != w.m || g.Path != w.p || g.Body != w.b {
			t.Errorf("[%d] = %+v, want %+v", i, g, w)
		}
	}
}

func TestIssueWrites_Error(t *testing.T) {
	fakeAPI(t, func(r recorded, w http.ResponseWriter, _ *http.Request) { http.Error(w, "no", http.StatusForbidden) })
	ctx := context.Background()
	if AddIssueLabel(ctx, "a/b", 1, "x") == nil || CommentOnIssue(ctx, "a/b", 1, "x") == nil || CloseIssueWithComment(ctx, "a/b", 1, "x") == nil {
		t.Fatal("want errors")
	}
}

func TestResolveToken_Order(t *testing.T) {
	orig := ghAuthToken
	t.Cleanup(func() { ghAuthToken = orig; cliTokenCached = "" })
	ghAuthToken = func() (string, error) { return "clitok", nil }
	cliTokenCached = ""
	t.Setenv("GH_TOKEN", "")
	t.Setenv("GITHUB_TOKEN", "")
	if tok, src := resolveToken(); tok != "clitok" || src != "gh auth" {
		t.Errorf("cli: %q %q", tok, src)
	}
	t.Setenv("GITHUB_TOKEN", "gt")
	if tok, _ := resolveToken(); tok != "gt" {
		t.Errorf("GITHUB_TOKEN: %q", tok)
	}
	t.Setenv("GH_TOKEN", "ght")
	if tok, _ := resolveToken(); tok != "ght" {
		t.Errorf("GH_TOKEN: %q", tok)
	}
}

func TestAuthStatus_NoToken(t *testing.T) {
	orig := ghAuthToken
	t.Cleanup(func() { ghAuthToken = orig; cliTokenCached = "" })
	ghAuthToken = func() (string, error) { return "", fmt.Errorf("no gh") }
	cliTokenCached = ""
	t.Setenv("GH_TOKEN", "")
	t.Setenv("GITHUB_TOKEN", "")
	if ok, note := (GitHub{}).AuthStatus(); ok || note == "" {
		t.Errorf("got %v %q", ok, note)
	}
	t.Setenv("GITHUB_TOKEN", "x")
	if ok, note := (GitHub{}).AuthStatus(); !ok || note == "" {
		t.Errorf("got %v %q", ok, note)
	}
}

func TestForgeInterfaceDelegation(t *testing.T) {
	var f forge.Forge = GitHub{}
	fakeAPI(t, func(r recorded, w http.ResponseWriter, _ *http.Request) {
		jsonOK(w, `[{"state":"open","number":11,"html_url":"u11"}]`)
	})
	st, u, n, err := f.PRForBranch(context.Background(), "acme/widgets", "feat-x")
	if err != nil || st != "pr_open" || u != "u11" || n != 11 {
		t.Fatalf("got (%q,%q,%d,%v)", st, u, n, err)
	}
}

func TestParseGitHubName(t *testing.T) {
	cases := []struct {
		name   string
		url    string
		want   string
		wantOK bool
	}{
		{"https", "https://github.com/org/repo", "org/repo", true},
		{"https with .git", "https://github.com/org/repo.git", "org/repo", true},
		{"ssh", "git@github.com:org/repo", "org/repo", true},
		{"ssh with .git", "git@github.com:org/repo.git", "org/repo", true},
		{"empty", "", "", false},
		{"junk", "not a url", "", false},
		{"gitlab", "https://gitlab.com/org/repo", "", false},
		{"missing repo", "https://github.com/onlyorg", "", false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := ParseGitHubName(tc.url)
			if ok != tc.wantOK {
				t.Fatalf("ok = %v, want %v", ok, tc.wantOK)
			}
			if ok && got != tc.want {
				t.Errorf("name = %q, want %q", got, tc.want)
			}
		})
	}
}

// TestGitHubName pins GitHub.Name()'s return value, which is relied on
// elsewhere (e.g. tasksource.GitHubIssues.Name() and ghsync's PR-review-
// comment source tagging) to match exactly "github".
func TestGitHubName(t *testing.T) {
	if got := (GitHub{}).Name(); got != "github" {
		t.Errorf("Name() = %q, want %q", got, "github")
	}
}

// TestGitHubCompareURL asserts the full constructed URL string, since URL
// construction (via url.Values.Encode(), which sorts keys alphabetically:
// body, expand, title) is CompareURL's only real logic.
func TestGitHubCompareURL(t *testing.T) {
	cases := []struct {
		name                   string
		repoName, base, branch string
		title, body            string
		want                   string
	}{
		{
			name:     "simple",
			repoName: "acme/widgets",
			base:     "main",
			branch:   "feat-x",
			title:    "My Title",
			body:     "My Body",
			want:     "https://github.com/acme/widgets/compare/main...feat-x?body=My+Body&expand=1&title=My+Title",
		},
		{
			name:     "needs escaping",
			repoName: "acme/widgets",
			base:     "main",
			branch:   "feat-x",
			title:    "T&T #1\nnewline",
			body:     "B&B #2\nnewline",
			want:     "https://github.com/acme/widgets/compare/main...feat-x?body=B%26B+%232%0Anewline&expand=1&title=T%26T+%231%0Anewline",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := (GitHub{}).CompareURL(tc.repoName, tc.base, tc.branch, tc.title, tc.body)
			if got != tc.want {
				t.Errorf("CompareURL = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestReplyToReviewComment(t *testing.T) {
	reqs := fakeAPI(t, func(r recorded, w http.ResponseWriter, _ *http.Request) { jsonOK(w, `{"id":777}`) })
	id, err := ReplyToReviewComment(context.Background(), "acme/widgets", 3, "55", "done")
	if err != nil || id != "777" {
		t.Fatalf("got %q %v", id, err)
	}
	r := (*reqs)[0]
	if r.Method != "POST" || r.Path != "/repos/acme/widgets/pulls/3/comments/55/replies" || !strings.Contains(r.Body, `"done"`) {
		t.Errorf("request = %+v", r)
	}
}

func TestResolveReviewThread(t *testing.T) {
	var mutated bool
	reqs := fakeAPI(t, func(r recorded, w http.ResponseWriter, _ *http.Request) {
		if strings.Contains(r.Body, "resolveReviewThread") {
			mutated = true
			if !strings.Contains(r.Body, "T_2") {
				t.Errorf("mutation targeted wrong thread: %s", r.Body)
			}
			jsonOK(w, `{"data":{}}`)
			return
		}
		jsonOK(w, `{"data":{"repository":{"pullRequest":{"reviewThreads":{"pageInfo":{"hasNextPage":false,"endCursor":""},"nodes":[
			{"id":"T_1","isResolved":false,"comments":{"nodes":[{"databaseId":1}]}},
			{"id":"T_2","isResolved":false,"comments":{"nodes":[{"databaseId":55},{"databaseId":56}]}}]}}}}}`)
	})
	if err := ResolveReviewThread(context.Background(), "acme/widgets", 3, "55"); err != nil {
		t.Fatal(err)
	}
	if !mutated || (*reqs)[0].Path != "/graphql" {
		t.Errorf("mutated=%v reqs=%+v", mutated, *reqs)
	}
	if err := ResolveReviewThread(context.Background(), "acme/widgets", 3, "999"); err == nil {
		t.Error("expected error for a comment in no thread")
	}
}

func TestGetPRChecks_AllBuckets(t *testing.T) {
	fakeAPI(t, func(r recorded, w http.ResponseWriter, _ *http.Request) {
		switch {
		case strings.HasSuffix(r.Path, "/pulls/7"):
			jsonOK(w, `{"number":7,"head":{"sha":"abc"}}`)
		case strings.HasSuffix(r.Path, "/check-runs"):
			jsonOK(w, `{"check_runs":[
				{"name":"build","status":"completed","conclusion":"success"},
				{"name":"lint","status":"in_progress","conclusion":""},
				{"name":"opt","status":"completed","conclusion":"skipped"},
				{"name":"test","status":"completed","conclusion":"failure"},
				{"name":"x","status":"completed","conclusion":"cancelled"}]}`)
		case strings.HasSuffix(r.Path, "/status"):
			jsonOK(w, `{"statuses":[{"context":"ci/a","state":"success"},{"context":"ci/b","state":"pending"},{"context":"ci/c","state":"error"}]}`)
		default:
			t.Errorf("unexpected path %s", r.Path)
		}
	})
	checks, err := GetPRChecks(context.Background(), "acme/widgets", 7)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, c := range checks {
		got[c.Name] = c.Bucket
	}
	want := map[string]string{"build": "pass", "lint": "pending", "opt": "skipping", "test": "fail", "x": "cancel", "ci/a": "pass", "ci/b": "pending", "ci/c": "fail"}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("%s = %q, want %q", k, got[k], v)
		}
	}
}

func TestMergePullRequest(t *testing.T) {
	cases := []struct {
		name   string
		status int
		body   string
		want   error
		ok     bool
	}{
		{"merged", 200, `{"merged":true}`, nil, true},
		{"head moved", 409, `{"message":"Head branch was modified. Review and try the merge again."}`, forge.ErrHeadMoved, false},
		{"blocked", 405, `{"message":"Required status check \"ci\" is expected."}`, forge.ErrMergeRefused, false},
		{"review required", 405, `{"message":"At least 1 approving review is required"}`, forge.ErrMergeRefused, false},
		{"server", 500, `boom`, nil, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			reqs := fakeAPI(t, func(r recorded, w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(tc.body))
			})
			err := MergePullRequest(context.Background(), "acme/widgets", 7, forge.MergeSquash, "deadbeef")
			r := (*reqs)[0]
			if r.Method != http.MethodPut || r.Path != "/repos/acme/widgets/pulls/7/merge" {
				t.Fatalf("request = %+v", r)
			}
			var body map[string]string
			_ = json.Unmarshal([]byte(r.Body), &body)
			if body["merge_method"] != "squash" || body["sha"] != "deadbeef" {
				t.Errorf("body = %v", body)
			}
			switch {
			case tc.ok && err != nil:
				t.Fatalf("unexpected error %v", err)
			case tc.want != nil && !errors.Is(err, tc.want):
				t.Fatalf("err = %v, want %v", err, tc.want)
			case !tc.ok && tc.want == nil && err == nil:
				t.Fatal("expected error")
			}
			if tc.want == forge.ErrMergeRefused && !strings.Contains(err.Error(), "check") && !strings.Contains(err.Error(), "review") {
				t.Errorf("error should carry the forge message: %v", err)
			}
		})
	}
}

func TestMergePullRequest_RejectsBadMethod(t *testing.T) {
	if err := MergePullRequest(context.Background(), "a/b", 1, "fast-forward", ""); err == nil {
		t.Fatal("expected error")
	}
}

func TestEditPRBody(t *testing.T) {
	for _, tc := range []struct {
		status  int
		refused bool
		ok      bool
	}{{200, false, true}, {403, true, false}, {404, true, false}, {422, true, false}, {500, false, false}} {
		reqs := fakeAPI(t, func(r recorded, w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(tc.status)
			_, _ = w.Write([]byte(`{"message":"nope"}`))
		})
		err := GitHub{}.EditPRBody(context.Background(), "acme/widgets", 7, "new body")
		r := (*reqs)[0]
		var body map[string]string
		_ = json.Unmarshal([]byte(r.Body), &body)
		if r.Method != http.MethodPatch || r.Path != "/repos/acme/widgets/pulls/7" || body["body"] != "new body" {
			t.Fatalf("request = %+v", r)
		}
		if (err == nil) != tc.ok || errors.Is(err, forge.ErrPRBodyEditRefused) != tc.refused {
			t.Errorf("status %d: err = %v", tc.status, err)
		}
	}
}

func TestAgentEnvFunc(t *testing.T) {
	t.Setenv("GH_TOKEN", "tok")
	t.Setenv("GITHUB_TOKEN", "")
	on := func() (bool, error) { return true, nil }
	off := func() (bool, error) { return false, nil }
	bad := func() (bool, error) { return false, errors.New("db down") }

	got := AgentEnvFunc(on, nil)()
	if len(got) != 2 || got[0] != "GH_TOKEN=tok" || got[1] != "GITHUB_TOKEN=tok" {
		t.Fatalf("enabled: got %v", got)
	}
	if got := AgentEnvFunc(off, nil)(); got != nil {
		t.Fatalf("disabled: got %v", got)
	}
	var warned error
	if got := AgentEnvFunc(bad, func(e error) { warned = e })(); got != nil || warned == nil {
		t.Fatalf("error: got %v warned %v", got, warned)
	}
}

func TestAgentEnv_NoToken(t *testing.T) {
	orig := ghAuthToken
	ghAuthToken = func() (string, error) { return "", errors.New("none") }
	t.Cleanup(func() { ghAuthToken = orig; cliTokenCached = "" })
	cliTokenCached = ""
	t.Setenv("GH_TOKEN", "")
	t.Setenv("GITHUB_TOKEN", "")
	if got := AgentEnv(); got != nil {
		t.Fatalf("got %v", got)
	}
}

func TestAPIError_RateLimitAndRepoNotFound(t *testing.T) {
	mode := "429"
	fakeAPI(t, func(r recorded, w http.ResponseWriter, req *http.Request) {
		switch mode {
		case "429":
			w.Header().Set("Retry-After", "60")
			w.WriteHeader(429)
		case "403":
			w.Header().Set("X-RateLimit-Remaining", "0")
			w.Header().Set("X-RateLimit-Reset", "4102444800")
			w.WriteHeader(403)
		default:
			w.WriteHeader(404)
		}
	})
	ctx := context.Background()
	_, err := listPRsForBranch(ctx, "acme/widgets", "b")
	if k, at := forge.ClassifyRepoWide(err); k != forge.RepoWideRateLimit || time.Until(at) < 50*time.Second {
		t.Errorf("429: kind=%q retryAt=%v", k, at)
	}
	mode = "403"
	_, err = listPRsForBranch(ctx, "acme/widgets", "b")
	if k, at := forge.ClassifyRepoWide(err); k != forge.RepoWideRateLimit || at.Unix() != 4102444800 {
		t.Errorf("403: kind=%q retryAt=%v", k, at)
	}
	mode = "404"
	_, err = listPRsForBranch(ctx, "acme/widgets", "b")
	if !errors.Is(err, forge.ErrRepoNotFound) {
		t.Errorf("404: err=%v, want ErrRepoNotFound", err)
	}
}
