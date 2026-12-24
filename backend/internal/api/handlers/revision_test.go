package handlers_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/myinisjap/agent-task-editor/backend/internal/api/handlers"
	"github.com/myinisjap/agent-task-editor/backend/internal/storage/gen"
)

func setupRevisionRouter(t *testing.T) (http.Handler, *gen.Queries) {
	t.Helper()
	db := openTestDB(t)
	q := gen.New(db.SQL())
	ah := handlers.NewAgentsHandler(q, db.SQL())
	wh := handlers.NewWorkflowsHandler(q, db.SQL())
	rh := handlers.NewReposHandler(q, "", nil)
	rh.SetDB(db.SQL())
	r := chi.NewRouter()
	r.Post("/agents", ah.Create)
	r.Get("/agents/{id}", ah.Get)
	r.Put("/agents/{id}", ah.Update)
	r.Patch("/agents/{id}", ah.Patch)
	r.Post("/agents/{id}/versions/{version}/restore", ah.RestoreVersion)
	r.Get("/workflows/{id}", wh.Get)
	r.Put("/workflows/{id}", wh.Update)
	r.Get("/workflows/{id}/export.yaml", wh.ExportWorkflowYAML)
	r.Put("/workflows/{id}/yaml", wh.UpdateWorkflowYAML)
	r.Get("/repos/{id}", rh.Get)
	r.Patch("/repos/{id}", rh.Update)
	return r, q
}

func send(r http.Handler, method, path, body string, hdr map[string]string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w
}

func revOf(t *testing.T, r http.Handler, path string) int64 {
	t.Helper()
	w := send(r, http.MethodGet, path, "", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("GET %s: %d %s", path, w.Code, w.Body)
	}
	var v struct {
		Revision int64 `json:"revision"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &v)
	if v.Revision < 1 {
		t.Fatalf("GET %s: missing revision: %s", path, w.Body)
	}
	if w.Header().Get("ETag") != `"`+strconv.FormatInt(v.Revision, 10)+`"` {
		t.Fatalf("ETag %q does not match revision %d", w.Header().Get("ETag"), v.Revision)
	}
	return v.Revision
}

func im(rev int64) map[string]string { return map[string]string{"If-Match": `"` + strconv.FormatInt(rev, 10) + `"`} }

func wantStale(t *testing.T, w *httptest.ResponseRecorder, current int64) {
	t.Helper()
	if w.Code != http.StatusConflict {
		t.Fatalf("want 409, got %d %s", w.Code, w.Body)
	}
	var b struct {
		Code     string `json:"code"`
		Current  int64  `json:"current_revision"`
		Stages   any    `json:"stages"`
		ErrorMsg string `json:"error"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &b)
	if b.Code != "stale_revision" || b.Current != current || b.Stages != nil || b.ErrorMsg == "" {
		t.Fatalf("bad stale body: %s (current want %d)", w.Body, current)
	}
}

// concurrently runs n identical requests at once and returns the status codes.
func concurrently(n int, f func() int) map[int]int {
	var wg sync.WaitGroup
	var mu sync.Mutex
	codes := map[int]int{}
	start := make(chan struct{})
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			c := f()
			mu.Lock()
			codes[c]++
			mu.Unlock()
		}()
	}
	close(start)
	wg.Wait()
	return codes
}

func mkAgent(t *testing.T, r http.Handler, q *gen.Queries, extra map[string]any) string {
	t.Helper()
	body := map[string]any{"name": "a", "provider_config_id": mkProviderConfig(t, q), "system_prompt": "p1", "labels": `["review"]`}
	for k, v := range extra {
		body[k] = v
	}
	b, _ := json.Marshal(body)
	w := send(r, http.MethodPost, "/agents", string(b), nil)
	if w.Code != http.StatusCreated {
		t.Fatalf("create: %d %s", w.Code, w.Body)
	}
	var a struct{ ID string }
	_ = json.Unmarshal(w.Body.Bytes(), &a)
	return a.ID
}

func TestAgentUpdate_Revision(t *testing.T) {
	r, q := setupRevisionRouter(t)
	id := mkAgent(t, r, q, nil)
	rev := revOf(t, r, "/agents/"+id)
	put := func(prompt string, hdr map[string]string) *httptest.ResponseRecorder {
		return send(r, http.MethodPut, "/agents/"+id, `{"name":"a","system_prompt":"`+prompt+`","labels":"[\"review\"]"}`, hdr)
	}

	if w := put("p2", im(rev)); w.Code != http.StatusOK {
		t.Fatalf("fresh: %d %s", w.Code, w.Body)
	}
	if now := revOf(t, r, "/agents/"+id); now <= rev {
		t.Fatalf("revision did not move: %d -> %d", rev, now)
	}
	now := revOf(t, r, "/agents/"+id)
	wantStale(t, put("stale", im(rev)), now)
	cfg, _ := q.GetAgentConfig(t.Context(), id)
	if cfg.SystemPrompt != "p2" {
		t.Fatalf("stale save changed the prompt: %q", cfg.SystemPrompt)
	}
	if w := put("p3", nil); w.Code != http.StatusOK {
		t.Fatalf("no header: %d", w.Code)
	}
	if w := put("p4", map[string]string{"If-Match": "*"}); w.Code != http.StatusOK {
		t.Fatalf("*: %d", w.Code)
	}
	if w := put("p5", map[string]string{"If-Match": "abc"}); w.Code != http.StatusBadRequest {
		t.Fatalf("bad header: %d", w.Code)
	}
	if w := send(r, http.MethodPut, "/agents/nope", `{"name":"a"}`, im(1)); w.Code != http.StatusNotFound {
		t.Fatalf("unknown id: %d", w.Code)
	}
}

func TestAgentUpdate_ConcurrentSameRevision(t *testing.T) {
	r, q := setupRevisionRouter(t)
	id := mkAgent(t, r, q, nil)
	rev := revOf(t, r, "/agents/"+id)
	codes := concurrently(6, func() int {
		return send(r, http.MethodPut, "/agents/"+id, `{"name":"a","system_prompt":"x","labels":"[\"review\"]"}`, im(rev)).Code
	})
	if codes[200] != 1 || codes[409] != 5 {
		t.Fatalf("want one 200 and five 409, got %v", codes)
	}
}

func TestAgentPatch(t *testing.T) {
	r, q := setupRevisionRouter(t)
	id := mkAgent(t, r, q, map[string]any{"labels": `["a","b"]`, "max_cost_usd": 3.5})
	rev := revOf(t, r, "/agents/"+id)

	w := send(r, http.MethodPatch, "/agents/"+id, `{"enabled":false}`, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("patch enabled: %d %s", w.Code, w.Body)
	}
	cfg, _ := q.GetAgentConfig(t.Context(), id)
	if cfg.Enabled != 0 || cfg.SystemPrompt != "p1" || cfg.MaxCostUsd != 3.5 || cfg.Labels != `["a","b"]` {
		t.Fatalf("patch touched more than enabled: %+v", cfg)
	}
	if cfg.Revision <= rev {
		t.Fatalf("revision not bumped: %d", cfg.Revision)
	}

	if w := send(r, http.MethodPatch, "/agents/"+id, `{"add_labels":["c","a"],"remove_labels":["b"]}`, nil); w.Code != http.StatusOK {
		t.Fatalf("patch labels: %d %s", w.Code, w.Body)
	}
	cfg, _ = q.GetAgentConfig(t.Context(), id)
	if cfg.Labels != `["a","c"]` || cfg.Enabled != 0 || cfg.SystemPrompt != "p1" {
		t.Fatalf("labels patch wrong: %+v", cfg)
	}

	// Enabling next to another enabled agent on the same label warns.
	other := mkAgent(t, r, q, map[string]any{"labels": `["a"]`})
	_ = other
	w = send(r, http.MethodPatch, "/agents/"+id, `{"enabled":true}`, nil)
	if w.Code != http.StatusOK || w.Header().Get("X-Label-Conflict") == "" {
		t.Fatalf("enable: %d conflict=%q", w.Code, w.Header().Get("X-Label-Conflict"))
	}

	if w := send(r, http.MethodPatch, "/agents/"+id, `{}`, nil); w.Code != http.StatusBadRequest {
		t.Fatalf("empty: %d", w.Code)
	}
	if w := send(r, http.MethodPatch, "/agents/nope", `{"enabled":true}`, nil); w.Code != http.StatusNotFound {
		t.Fatalf("unknown: %d", w.Code)
	}
	wantStale(t, send(r, http.MethodPatch, "/agents/"+id, `{"enabled":false}`, im(1)), revOf(t, r, "/agents/"+id))
}

func TestAgent_OtherWritePathsMoveRevision(t *testing.T) {
	r, q := setupRevisionRouter(t)
	id := mkAgent(t, r, q, nil)
	rev := revOf(t, r, "/agents/"+id)
	// A behaviour change records version 2 (baseline is version 1).
	if w := send(r, http.MethodPut, "/agents/"+id, `{"name":"a","system_prompt":"changed","labels":"[\"review\"]"}`, nil); w.Code != http.StatusOK {
		t.Fatalf("put: %d %s", w.Code, w.Body)
	}
	rev2 := revOf(t, r, "/agents/"+id)
	if rev2 <= rev {
		t.Fatal("put did not bump")
	}
	if w := send(r, http.MethodPost, "/agents/"+id+"/versions/1/restore", `{}`, nil); w.Code != http.StatusOK {
		t.Fatalf("restore: %d %s", w.Code, w.Body)
	}
	if rev3 := revOf(t, r, "/agents/"+id); rev3 <= rev2 {
		t.Fatalf("restore did not bump: %d -> %d", rev2, rev3)
	}

	// Create with a label conflict starts disabled through an update: revision > 1.
	second := mkAgent(t, r, q, nil)
	if got := revOf(t, r, "/agents/"+second); got <= 1 {
		t.Fatalf("auto-disabled create should have moved the revision, got %d", got)
	}
}

func TestWorkflowUpdate_Revision(t *testing.T) {
	r, q := setupRevisionRouter(t)
	def, err := q.GetWorkflowByName(t.Context(), "Default")
	if err != nil {
		t.Fatal(err)
	}
	path := "/workflows/" + def.ID
	rev := revOf(t, r, path)
	yamlText := send(r, http.MethodGet, path+"/export.yaml", "", nil)
	if yamlText.Header().Get("ETag") != `"`+strconv.FormatInt(rev, 10)+`"` {
		t.Fatalf("export ETag %q", yamlText.Header().Get("ETag"))
	}
	putYAML := func(hdr map[string]string) *httptest.ResponseRecorder {
		return send(r, http.MethodPut, path+"/yaml", yamlText.Body.String(), hdr)
	}
	if w := putYAML(im(rev)); w.Code != http.StatusOK {
		t.Fatalf("fresh yaml: %d %s", w.Code, w.Body)
	}
	now := revOf(t, r, path)
	if now <= rev {
		t.Fatalf("yaml save did not bump: %d -> %d", rev, now)
	}
	wantStale(t, putYAML(im(rev)), now)
	if w := putYAML(nil); w.Code != http.StatusOK {
		t.Fatalf("yaml without header: %d", w.Code)
	}
	if w := putYAML(map[string]string{"If-Match": "x"}); w.Code != http.StatusBadRequest {
		t.Fatalf("bad header: %d", w.Code)
	}

	// JSON PUT: send back what GET returned.
	cur := `{"name":"Default","description":"d","labels":[{"name":"todo"}],"transitions":[]}`
	rev = revOf(t, r, path)
	if w := send(r, http.MethodPut, path, cur, im(rev)); w.Code != http.StatusOK {
		t.Fatalf("fresh json: %d %s", w.Code, w.Body)
	}
	now = revOf(t, r, path)
	wantStale(t, send(r, http.MethodPut, path, cur, im(rev)), now)
	if w := send(r, http.MethodPut, path, cur, nil); w.Code != http.StatusOK {
		t.Fatalf("json without header: %d %s", w.Code, w.Body)
	}

	rev = revOf(t, r, path)
	codes := concurrently(5, func() int { return putYAML(im(rev)).Code })
	if codes[200] != 1 || codes[409] != 4 {
		t.Fatalf("want one 200 and four 409, got %v", codes)
	}
}

func TestRepoUpdate_Revision(t *testing.T) {
	r, q := setupRevisionRouter(t)
	id := uuid.NewString()
	if _, err := q.CreateRepo(t.Context(), gen.CreateRepoParams{ID: id, Name: "repo", Path: t.TempDir()}); err != nil {
		t.Fatal(err)
	}
	path := "/repos/" + id
	rev := revOf(t, r, path)
	if w := send(r, http.MethodPatch, path, `{"name":"two"}`, im(rev)); w.Code != http.StatusOK {
		t.Fatalf("fresh: %d %s", w.Code, w.Body)
	}
	now := revOf(t, r, path)
	if now <= rev {
		t.Fatalf("not bumped: %d -> %d", rev, now)
	}
	wantStale(t, send(r, http.MethodPatch, path, `{"name":"three"}`, im(rev)), now)
	got, _ := q.GetRepo(t.Context(), id)
	if got.Name != "two" {
		t.Fatalf("stale save changed the repo: %q", got.Name)
	}
	if w := send(r, http.MethodPatch, path, `{"name":"four"}`, nil); w.Code != http.StatusOK {
		t.Fatalf("no header: %d", w.Code)
	}
	if w := send(r, http.MethodPatch, path, `{"name":"x"}`, map[string]string{"If-Match": "zz"}); w.Code != http.StatusBadRequest {
		t.Fatalf("bad header: %d", w.Code)
	}
	rev = revOf(t, r, path)
	codes := concurrently(5, func() int { return send(r, http.MethodPatch, path, `{"name":"c"}`, im(rev)).Code })
	if codes[200] != 1 || codes[409] != 4 {
		t.Fatalf("want one 200 and four 409, got %v", codes)
	}
}

func TestRepoSettersAndStageWritesMoveRevision(t *testing.T) {
	_, q := setupRevisionRouter(t)
	ctx := t.Context()
	id := uuid.NewString()
	repo, err := q.CreateRepo(ctx, gen.CreateRepoParams{ID: id, Name: "r", Path: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	last := repo.Revision
	step := func(name string, err error) {
		t.Helper()
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		cur, _ := q.GetRepo(ctx, id)
		if cur.Revision <= last {
			t.Fatalf("%s did not move the revision (%d -> %d)", name, last, cur.Revision)
		}
		last = cur.Revision
	}
	_, err = q.SetRepoDesignKitPaths(ctx, gen.SetRepoDesignKitPathsParams{DesignKitPaths: "x", ID: id})
	step("SetRepoDesignKitPaths", err)
	_, err = q.SetRepoReviewReplySettings(ctx, gen.SetRepoReviewReplySettingsParams{ReviewReplyEnabled: 1, ID: id})
	step("SetRepoReviewReplySettings", err)
	step("SetRepoGoneLabel", q.SetRepoGoneLabel(ctx, gen.SetRepoGoneLabelParams{IssueSyncGoneLabel: "g", ID: id}))
	step("SetRepoPRReviewTargetLabel", q.SetRepoPRReviewTargetLabel(ctx, gen.SetRepoPRReviewTargetLabelParams{PrReviewTargetLabel: "t", ID: id}))

	// Clone status changes are not editable config and must not bump.
	before := last
	if err := q.SetRepoCloneStatus(ctx, gen.SetRepoCloneStatusParams{CloneStatus: "error", CloneError: "boom", ID: id}); err != nil {
		t.Fatal(err)
	}
	if cur, _ := q.GetRepo(ctx, id); cur.Revision != before {
		t.Fatalf("clone status bumped the revision")
	}
	n, err := q.ClaimRepoCloneRetry(ctx, gen.ClaimRepoCloneRetryParams{ID: id})
	if err != nil || n != 1 {
		t.Fatalf("claim: %d %v", n, err)
	}
	if cur, _ := q.GetRepo(ctx, id); cur.Revision <= before {
		t.Fatalf("ClaimRepoCloneRetry did not bump")
	}
}
