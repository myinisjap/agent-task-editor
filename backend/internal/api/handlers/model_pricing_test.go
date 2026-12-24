package handlers_test

import (
	"bytes"
	"context"
	"encoding/json"
	"github.com/google/uuid"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/myinisjap/agent-task-editor/backend/internal/api/handlers"
	"github.com/myinisjap/agent-task-editor/backend/internal/storage/gen"
)

// TestModelPricingHandler_ListSeeded verifies migration 042 seeded the
// hardcoded pricing table into the DB, so a fresh install's GET already
// reflects the same estimates as before this feature (no behavior change on
// upgrade until a user edits a row).
func TestModelPricingHandler_ListSeeded(t *testing.T) {
	db := openTestDB(t)
	q := gen.New(db.SQL())
	h := handlers.NewModelPricingHandler(q, db.SQL())

	req := httptest.NewRequest(http.MethodGet, "/settings/pricing", nil)
	w := httptest.NewRecorder()
	h.List(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", w.Code, w.Body.String())
	}
	var rows []gen.ModelPricing
	if err := json.Unmarshal(w.Body.Bytes(), &rows); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if len(rows) == 0 {
		t.Fatal("expected seeded pricing rows, got none")
	}
	found := false
	for _, r := range rows {
		if r.Model == "claude-sonnet-4-5" {
			found = true
			if r.InputPer1m != 3 || r.OutputPer1m != 15 {
				t.Errorf("unexpected seeded price for claude-sonnet-4-5: in=%v out=%v", r.InputPer1m, r.OutputPer1m)
			}
		}
	}
	if !found {
		t.Error("expected seeded row for claude-sonnet-4-5")
	}
}

// TestModelPricingHandler_UpdateReplacesTable verifies PUT fully replaces
// the table contents (add + remove expressed as a new full list) and the
// response reflects the new set.
func TestModelPricingHandler_UpdateReplacesTable(t *testing.T) {
	db := openTestDB(t)
	q := gen.New(db.SQL())
	h := handlers.NewModelPricingHandler(q, db.SQL())

	body, _ := json.Marshal([]map[string]any{
		{"model": "my-custom-model", "input_per_1m": 1.5, "output_per_1m": 6},
	})
	req := httptest.NewRequest(http.MethodPut, "/settings/pricing", bytes.NewReader(body))
	w := httptest.NewRecorder()
	h.Update(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", w.Code, w.Body.String())
	}
	var rows []gen.ModelPricing
	if err := json.Unmarshal(w.Body.Bytes(), &rows); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if len(rows) != 1 || rows[0].Model != "my-custom-model" {
		t.Fatalf("expected table replaced with exactly the submitted row, got %+v", rows)
	}
	if rows[0].InputPer1m != 1.5 || rows[0].OutputPer1m != 6 {
		t.Errorf("unexpected price: in=%v out=%v", rows[0].InputPer1m, rows[0].OutputPer1m)
	}

	// Old seeded rows should be gone.
	got, err := q.GetModelPricing(req.Context(), "claude-sonnet-4-5")
	if err == nil {
		t.Errorf("expected old seeded row to be replaced away, still found: %+v", got)
	}
}

// TestModelPricingHandler_UpdateRejectsInvalid verifies validation: empty
// model, duplicate model, and negative prices are all rejected with 400 and
// leave the table untouched (transactional).
func TestModelPricingHandler_UpdateRejectsInvalid(t *testing.T) {
	cases := []struct {
		name string
		body string
	}{
		{"empty model", `[{"model": "", "input_per_1m": 1, "output_per_1m": 1}]`},
		{"duplicate model", `[{"model": "x", "input_per_1m": 1, "output_per_1m": 1}, {"model": "x", "input_per_1m": 2, "output_per_1m": 2}]`},
		{"negative input price", `[{"model": "x", "input_per_1m": -1, "output_per_1m": 1}]`},
		{"negative output price", `[{"model": "x", "input_per_1m": 1, "output_per_1m": -1}]`},
		{"negative cached price", `[{"model": "x", "input_per_1m": 1, "output_per_1m": 1, "cached_input_per_1m": -0.1}]`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			db := openTestDB(t)
			q := gen.New(db.SQL())
			h := handlers.NewModelPricingHandler(q, db.SQL())

			req := httptest.NewRequest(http.MethodPut, "/settings/pricing", bytes.NewReader([]byte(tc.body)))
			w := httptest.NewRecorder()
			h.Update(w, req)

			if w.Code != http.StatusBadRequest {
				t.Fatalf("expected 400, got %d: %s", w.Code, w.Body.String())
			}

			// Table should be untouched — seeded rows still present.
			rows, err := q.ListModelPricing(req.Context())
			if err != nil {
				t.Fatalf("list after rejected update: %v", err)
			}
			if len(rows) == 0 {
				t.Error("expected seeded rows to remain after a rejected update")
			}
		})
	}
}

// TestModelPricingHandler_UpdateCachedInputPrice verifies the optional cached
// rate round-trips through PUT, and an omitted one is stored as null.
func TestModelPricingHandler_UpdateCachedInputPrice(t *testing.T) {
	db := openTestDB(t)
	q := gen.New(db.SQL())
	h := handlers.NewModelPricingHandler(q, db.SQL())

	body := `[{"model": "a", "input_per_1m": 2, "output_per_1m": 8, "cached_input_per_1m": 0.5},
	          {"model": "b", "input_per_1m": 2, "output_per_1m": 8}]`
	req := httptest.NewRequest(http.MethodPut, "/settings/pricing", bytes.NewBufferString(body))
	w := httptest.NewRecorder()
	h.Update(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", w.Code, w.Body.String())
	}
	var rows []map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &rows); err != nil {
		t.Fatalf("decode: %v", err)
	}
	got := map[string]any{}
	for _, r := range rows {
		v, present := r["cached_input_per_1m"]
		if !present {
			t.Fatalf("row %v missing cached_input_per_1m", r["model"])
		}
		got[r["model"].(string)] = v
	}
	if got["a"] != 0.5 || got["b"] != nil {
		t.Errorf("cached rates = %v, want a=0.5 b=null", got)
	}
}

// TestModelPricingHandler_ListUnpriced verifies only models from
// cost_unknown runs that still resolve to no price are listed, and that a
// model drops off once the operator adds a pricing row for it.
func TestModelPricingHandler_ListUnpriced(t *testing.T) {
	db := openTestDB(t)
	q := gen.New(db.SQL())
	h := handlers.NewModelPricingHandler(q, db.SQL())
	ctx := context.Background()

	wfs, err := q.ListWorkflows(ctx)
	if err != nil || len(wfs) == 0 {
		t.Fatalf("list workflows: %v", err)
	}
	wfID := wfs[0].ID
	repoID := uuid.NewString()
	if _, err := q.CreateRepo(ctx, gen.CreateRepoParams{ID: repoID, Name: "repo", Path: t.TempDir(), WorkflowID: &wfID}); err != nil {
		t.Fatalf("create repo: %v", err)
	}
	task, err := q.CreateTask(ctx, gen.CreateTaskParams{ID: uuid.NewString(), Title: "t", WorkflowID: wfID, RepoID: repoID, Label: "work"})
	if err != nil {
		t.Fatalf("create task: %v", err)
	}
	addRun := func(model string, unknown int64) {
		t.Helper()
		run, err := q.CreateAgentRun(ctx, gen.CreateAgentRunParams{ID: uuid.NewString(), TaskID: task.ID})
		if err != nil {
			t.Fatalf("create run: %v", err)
		}
		if _, err := q.SetAgentRunCompleted(ctx, gen.SetAgentRunCompletedParams{
			Status: "completed", InputTokens: 10, OutputTokens: 5, CostUnknown: unknown, CostModel: model, ID: run.ID,
		}); err != nil {
			t.Fatalf("complete run: %v", err)
		}
	}
	addRun("gpt-unpriced-test", 1)
	addRun("gpt-unpriced-test", 1)
	addRun("gpt-priced-by-db", 1) // gets a DB row below
	addRun("gpt-known-cost", 0)   // priced at run time: not listed
	addRun("", 1)                 // pre-cost_model run: not listed
	if _, err := q.UpsertModelPricing(ctx, gen.UpsertModelPricingParams{Model: "gpt-priced-by-db", InputPer1m: 1, OutputPer1m: 2}); err != nil {
		t.Fatalf("upsert pricing: %v", err)
	}

	list := func() []map[string]any {
		t.Helper()
		w := httptest.NewRecorder()
		h.ListUnpriced(w, httptest.NewRequest(http.MethodGet, "/settings/pricing/unpriced", nil))
		if w.Code != http.StatusOK {
			t.Fatalf("expected 200, got %d: %s", w.Code, w.Body.String())
		}
		if strings.TrimSpace(w.Body.String()) == "null" {
			t.Fatal("expected [] not null")
		}
		var out []map[string]any
		if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
			t.Fatalf("decode: %v", err)
		}
		return out
	}
	got := list()
	if len(got) != 1 || got[0]["model"] != "gpt-unpriced-test" || got[0]["run_count"] != float64(2) || got[0]["last_seen"] == "" {
		t.Fatalf("unexpected unpriced list: %v", got)
	}

	if _, err := q.UpsertModelPricing(ctx, gen.UpsertModelPricingParams{Model: "gpt-unpriced-test", InputPer1m: 1, OutputPer1m: 2}); err != nil {
		t.Fatalf("upsert pricing: %v", err)
	}
	if got := list(); len(got) != 0 {
		t.Fatalf("expected empty list after pricing row added, got %v", got)
	}
}

func putPricing(h *handlers.ModelPricingHandler, url, body string, hdr map[string]string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPut, url, strings.NewReader(body))
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	w := httptest.NewRecorder()
	h.Update(w, req)
	return w
}

func TestModelPricingHandler_UpdateRejectsEmptyAndNull(t *testing.T) {
	cases := []struct{ name, url, body string }{
		{"empty without confirm", "/settings/pricing", `[]`},
		{"empty confirm=false", "/settings/pricing?confirm_empty=false", `[]`},
		{"null", "/settings/pricing", `null`},
		{"null with confirm", "/settings/pricing?confirm_empty=true", `null`},
		{"missing body", "/settings/pricing?confirm_empty=true", ``},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			db := openTestDB(t)
			q := gen.New(db.SQL())
			h := handlers.NewModelPricingHandler(q, db.SQL())
			w := putPricing(h, tc.url, tc.body, nil)
			if w.Code != http.StatusBadRequest {
				t.Fatalf("expected 400, got %d: %s", w.Code, w.Body.String())
			}
			if _, err := q.GetModelPricing(context.Background(), "claude-sonnet-4-5"); err != nil {
				t.Errorf("seeded row should be untouched: %v", err)
			}
		})
	}
}

func TestModelPricingHandler_UpdateConfirmedEmptyClears(t *testing.T) {
	db := openTestDB(t)
	q := gen.New(db.SQL())
	h := handlers.NewModelPricingHandler(q, db.SQL())
	w := putPricing(h, "/settings/pricing?confirm_empty=true", `[]`, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", w.Code, w.Body.String())
	}
	if strings.TrimSpace(w.Body.String()) != "[]" {
		t.Errorf("expected [] body, got %s", w.Body.String())
	}
	rows, _ := q.ListModelPricing(context.Background())
	if len(rows) != 0 {
		t.Errorf("expected empty table, got %d rows", len(rows))
	}
}

func TestModelPricingHandler_ETagIfMatch(t *testing.T) {
	db := openTestDB(t)
	q := gen.New(db.SQL())
	h := handlers.NewModelPricingHandler(q, db.SQL())

	gw := httptest.NewRecorder()
	h.List(gw, httptest.NewRequest(http.MethodGet, "/settings/pricing", nil))
	etag := gw.Header().Get("ETag")
	if etag == "" {
		t.Fatal("expected ETag on GET")
	}

	body := `[{"model":"m1","input_per_1m":1,"output_per_1m":2}]`
	w1 := putPricing(h, "/settings/pricing", body, map[string]string{"If-Match": etag})
	if w1.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", w1.Code, w1.Body.String())
	}
	etag2 := w1.Header().Get("ETag")
	if etag2 == "" || etag2 == etag {
		t.Fatalf("expected a new ETag, got %q (old %q)", etag2, etag)
	}

	w2 := putPricing(h, "/settings/pricing", `[{"model":"m2","input_per_1m":1,"output_per_1m":2}]`, map[string]string{"If-Match": etag})
	if w2.Code != http.StatusConflict {
		t.Fatalf("expected 409 on stale If-Match, got %d: %s", w2.Code, w2.Body.String())
	}
	rows, _ := q.ListModelPricing(context.Background())
	if len(rows) != 1 || rows[0].Model != "m1" {
		t.Errorf("table should match first PUT, got %+v", rows)
	}

	w3 := putPricing(h, "/settings/pricing", `[{"model":"m3","input_per_1m":1,"output_per_1m":2}]`, nil)
	if w3.Code != http.StatusOK {
		t.Fatalf("PUT without If-Match should succeed, got %d", w3.Code)
	}
}

// Saving a price reprices the runs that were flagged cost unknown for lack of
// it, from their stored tokens.
func TestModelPricingHandler_UpdateRepricesFlaggedRuns(t *testing.T) {
	db := openTestDB(t)
	q := gen.New(db.SQL())
	h := handlers.NewModelPricingHandler(q, db.SQL())
	ctx := context.Background()

	wfs, err := q.ListWorkflows(ctx)
	if err != nil || len(wfs) == 0 {
		t.Fatalf("list workflows: %v", err)
	}
	wfID := wfs[0].ID
	repoID := uuid.NewString()
	if _, err := q.CreateRepo(ctx, gen.CreateRepoParams{ID: repoID, Name: "repo", Path: t.TempDir(), WorkflowID: &wfID}); err != nil {
		t.Fatal(err)
	}
	task, err := q.CreateTask(ctx, gen.CreateTaskParams{ID: uuid.NewString(), Title: "t", WorkflowID: wfID, RepoID: repoID, Label: "work"})
	if err != nil {
		t.Fatal(err)
	}
	run, err := q.CreateAgentRun(ctx, gen.CreateAgentRunParams{ID: uuid.NewString(), TaskID: task.ID})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := q.SetAgentRunCompleted(ctx, gen.SetAgentRunCompletedParams{
		Status: "completed", InputTokens: 1_000_000, OutputTokens: 1_000_000, CostUnknown: 1, CostModel: "sonnet", ID: run.ID,
	}); err != nil {
		t.Fatal(err)
	}
	w := putPricing(h, "/settings/pricing", `[{"model":"sonnet","input_per_1m":3,"output_per_1m":15}]`, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("got %d: %s", w.Code, w.Body.String())
	}
	got, err := q.GetAgentRun(ctx, run.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.CostUnknown != 0 || got.CostUsd != 18 {
		t.Errorf("cost=%v unknown=%d, want 18/0", got.CostUsd, got.CostUnknown)
	}
}
