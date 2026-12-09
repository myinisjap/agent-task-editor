package handlers_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/myinisjap/agent-task-editor/backend/internal/api/handlers"
	"github.com/myinisjap/agent-task-editor/backend/internal/storage/gen"
)

// TestLogRetentionSettingsHandler_GetDefaults verifies the seeded migration
// row surfaces the documented out-of-the-box defaults (30 days / hourly)
// before any PUT has ever been made.
func TestLogRetentionSettingsHandler_GetDefaults(t *testing.T) {
	db := openTestDB(t)
	q := gen.New(db.SQL())
	h := handlers.NewLogRetentionSettingsHandler(q, "")

	req := httptest.NewRequest(http.MethodGet, "/log-retention/settings", nil)
	w := httptest.NewRecorder()
	h.Get(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", w.Code, w.Body.String())
	}
	var resp struct {
		Days            int   `json:"days"`
		IntervalSeconds int64 `json:"interval_seconds"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if resp.Days != 30 {
		t.Errorf("expected default days=30, got %d", resp.Days)
	}
	if resp.IntervalSeconds != 3600 {
		t.Errorf("expected default interval_seconds=3600 (hourly), got %d", resp.IntervalSeconds)
	}
}

// TestLogRetentionSettingsHandler_UpdateRejectsNegativeDays verifies days
// must be 0 or greater (0 remains a valid "disabled" value).
func TestLogRetentionSettingsHandler_UpdateRejectsNegativeDays(t *testing.T) {
	db := openTestDB(t)
	q := gen.New(db.SQL())
	h := handlers.NewLogRetentionSettingsHandler(q, "")

	body := strings.NewReader(`{"days": -1, "interval_seconds": 3600}`)
	req := httptest.NewRequest(http.MethodPut, "/log-retention/settings", body)
	w := httptest.NewRecorder()
	h.Update(w, req)

	if w.Code != http.StatusBadRequest {
		t.Fatalf("expected 400, got %d: %s", w.Code, w.Body.String())
	}
}

// TestLogRetentionSettingsHandler_UpdateRejectsBelowMinimumInterval verifies
// the 1-minute (60s) floor is enforced.
func TestLogRetentionSettingsHandler_UpdateRejectsBelowMinimumInterval(t *testing.T) {
	db := openTestDB(t)
	q := gen.New(db.SQL())
	h := handlers.NewLogRetentionSettingsHandler(q, "")

	body := strings.NewReader(`{"days": 30, "interval_seconds": 59}`)
	req := httptest.NewRequest(http.MethodPut, "/log-retention/settings", body)
	w := httptest.NewRecorder()
	h.Update(w, req)

	if w.Code != http.StatusBadRequest {
		t.Fatalf("expected 400, got %d: %s", w.Code, w.Body.String())
	}
	if !strings.Contains(w.Body.String(), "1 minute") {
		t.Errorf("expected error message to mention the 1 minute floor, got %q", w.Body.String())
	}
}

// TestLogRetentionSettingsHandler_UpdateAllowsZeroDays verifies days=0 is
// accepted (it means "disabled", not invalid).
func TestLogRetentionSettingsHandler_UpdateAllowsZeroDays(t *testing.T) {
	db := openTestDB(t)
	q := gen.New(db.SQL())
	h := handlers.NewLogRetentionSettingsHandler(q, "")

	body := strings.NewReader(`{"days": 0, "interval_seconds": 3600}`)
	req := httptest.NewRequest(http.MethodPut, "/log-retention/settings", body)
	w := httptest.NewRecorder()
	h.Update(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", w.Code, w.Body.String())
	}
}

// TestLogRetentionSettingsHandler_UpdatePersists verifies a valid update is
// persisted and reflected back by a subsequent Get.
func TestLogRetentionSettingsHandler_UpdatePersists(t *testing.T) {
	db := openTestDB(t)
	q := gen.New(db.SQL())
	h := handlers.NewLogRetentionSettingsHandler(q, "")

	body := strings.NewReader(`{"days": 45, "interval_seconds": 7200}`)
	req := httptest.NewRequest(http.MethodPut, "/log-retention/settings", body)
	w := httptest.NewRecorder()
	h.Update(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", w.Code, w.Body.String())
	}

	getReq := httptest.NewRequest(http.MethodGet, "/log-retention/settings", nil)
	getW := httptest.NewRecorder()
	h.Get(getW, getReq)

	var resp struct {
		Days            int   `json:"days"`
		IntervalSeconds int64 `json:"interval_seconds"`
	}
	if err := json.Unmarshal(getW.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if resp.Days != 45 {
		t.Errorf("expected days=45 after update, got %d", resp.Days)
	}
	if resp.IntervalSeconds != 7200 {
		t.Errorf("expected interval_seconds=7200 after update, got %d", resp.IntervalSeconds)
	}
}

// TestLogRetentionSettingsHandler_UpdateRejectsMalformedBody verifies a
// non-JSON body is rejected with 400 rather than panicking.
func TestLogRetentionSettingsHandler_UpdateRejectsMalformedBody(t *testing.T) {
	db := openTestDB(t)
	q := gen.New(db.SQL())
	h := handlers.NewLogRetentionSettingsHandler(q, "")

	body := strings.NewReader(`not json`)
	req := httptest.NewRequest(http.MethodPut, "/log-retention/settings", body)
	w := httptest.NewRecorder()
	h.Update(w, req)

	if w.Code != http.StatusBadRequest {
		t.Fatalf("expected 400, got %d: %s", w.Code, w.Body.String())
	}
}

func putSettings(t *testing.T, h *handlers.LogRetentionSettingsHandler, body string) (*httptest.ResponseRecorder, map[string]any) {
	t.Helper()
	req := httptest.NewRequest(http.MethodPut, "/log-retention/settings", strings.NewReader(body))
	w := httptest.NewRecorder()
	h.Update(w, req)
	var m map[string]any
	_ = json.Unmarshal(w.Body.Bytes(), &m)
	return w, m
}

func TestLogRetentionSettingsHandler_ArchiveFields(t *testing.T) {
	db := openTestDB(t)
	q := gen.New(db.SQL())
	h := handlers.NewLogRetentionSettingsHandler(q, "/some/dir")

	// archive_retention_days < days is accepted.
	w, m := putSettings(t, h, `{"days":30,"interval_seconds":3600,"archive_enabled":true,"archive_retention_days":7}`)
	if w.Code != http.StatusOK {
		t.Fatalf("got %d: %s", w.Code, w.Body)
	}
	if m["archive_enabled"] != true || m["archive_retention_days"] != float64(7) || m["archive_dir_configured"] != true {
		t.Errorf("unexpected response %v", m)
	}

	// Omitted fields keep stored values.
	w, m = putSettings(t, h, `{"days":45,"interval_seconds":3600}`)
	if w.Code != http.StatusOK {
		t.Fatalf("got %d: %s", w.Code, w.Body)
	}
	if m["archive_enabled"] != true || m["archive_retention_days"] != float64(7) || m["days"] != float64(45) {
		t.Errorf("omitted fields not preserved: %v", m)
	}

	// Negative archive_retention_days rejected.
	if w, _ := putSettings(t, h, `{"days":30,"interval_seconds":3600,"archive_retention_days":-1}`); w.Code != http.StatusBadRequest {
		t.Fatalf("expected 400, got %d", w.Code)
	}

	// Can disable and reset to 0.
	_, m = putSettings(t, h, `{"days":30,"interval_seconds":3600,"archive_enabled":false,"archive_retention_days":0}`)
	if m["archive_enabled"] != false || m["archive_retention_days"] != float64(0) {
		t.Errorf("unexpected %v", m)
	}

	// Unconfigured dir is reported.
	h2 := handlers.NewLogRetentionSettingsHandler(q, "")
	req := httptest.NewRequest(http.MethodGet, "/log-retention/settings", nil)
	gw := httptest.NewRecorder()
	h2.Get(gw, req)
	var g map[string]any
	_ = json.Unmarshal(gw.Body.Bytes(), &g)
	if g["archive_dir_configured"] != false {
		t.Errorf("expected archive_dir_configured=false, got %v", g)
	}
}

func TestLogRetentionSettingsHandler_DesignRevisionsKeep(t *testing.T) {
	db := openTestDB(t)
	q := gen.New(db.SQL())
	h := handlers.NewLogRetentionSettingsHandler(q, "")

	// Default is 10.
	_, m := putSettings(t, h, `{"days":30,"interval_seconds":3600}`)
	if m["design_revisions_keep"] != float64(10) {
		t.Errorf("expected default 10, got %v", m["design_revisions_keep"])
	}
	// Round-trip.
	_, m = putSettings(t, h, `{"days":30,"interval_seconds":3600,"design_revisions_keep":3}`)
	if m["design_revisions_keep"] != float64(3) {
		t.Errorf("expected 3, got %v", m["design_revisions_keep"])
	}
	// Omitted keeps stored value.
	_, m = putSettings(t, h, `{"days":31,"interval_seconds":3600}`)
	if m["design_revisions_keep"] != float64(3) {
		t.Errorf("omitted should keep 3, got %v", m["design_revisions_keep"])
	}
	// Negative rejected; zero allowed.
	if w, _ := putSettings(t, h, `{"days":30,"interval_seconds":3600,"design_revisions_keep":-1}`); w.Code != http.StatusBadRequest {
		t.Fatalf("expected 400, got %d", w.Code)
	}
	if w, m := putSettings(t, h, `{"days":30,"interval_seconds":3600,"design_revisions_keep":0}`); w.Code != http.StatusOK || m["design_revisions_keep"] != float64(0) {
		t.Fatalf("expected 0 accepted, got %d %v", w.Code, m)
	}
}
