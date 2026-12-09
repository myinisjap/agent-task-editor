package handlers

import (
	"net/http"
	"time"

	"github.com/myinisjap/agent-task-editor/backend/internal/logretention"
	"github.com/myinisjap/agent-task-editor/backend/internal/storage/gen"
)

// minLogRetentionIntervalSeconds mirrors logretention.MinInterval as a
// whole-seconds floor for request validation below — kept in lockstep with
// the pruner's own floor so a value that passes validation here is never
// silently clamped higher by the pruner.
const minLogRetentionIntervalSeconds = int64(logretention.MinInterval / time.Second)

// LogRetentionSettingsHandler manages the DB-backed settings (retention
// days / run interval) for the automatic agent-log retention pruner
// (internal/logretention). Unlike backup (which has a separate deploy-time
// enable gate, BACKUP_DIR), log retention has no filesystem dependency, so
// this settings row fully controls enable/disable via days (0 = disabled).
type LogRetentionSettingsHandler struct {
	q          *gen.Queries
	archiveDir string
}

func NewLogRetentionSettingsHandler(q *gen.Queries, archiveDir string) *LogRetentionSettingsHandler {
	return &LogRetentionSettingsHandler{q: q, archiveDir: archiveDir}
}

// logRetentionSettingsResponse is the shape returned by GET/PUT.
type logRetentionSettingsResponse struct {
	Days                 int       `json:"days"`
	IntervalSeconds      int64     `json:"interval_seconds"`
	ArchiveEnabled       bool      `json:"archive_enabled"`
	ArchiveRetentionDays int       `json:"archive_retention_days"`
	DesignRevisionsKeep  int       `json:"design_revisions_keep"`
	ArchiveDirConfigured bool      `json:"archive_dir_configured"`
	UpdatedAt            time.Time `json:"updated_at"`
}

func (h *LogRetentionSettingsHandler) respond(days, interval, archiveEnabled, archiveRetention, designKeep int64, updatedAt time.Time) logRetentionSettingsResponse {
	return logRetentionSettingsResponse{
		Days:                 int(days),
		IntervalSeconds:      interval,
		ArchiveEnabled:       archiveEnabled != 0,
		ArchiveRetentionDays: int(archiveRetention),
		DesignRevisionsKeep:  int(designKeep),
		ArchiveDirConfigured: h.archiveDir != "",
		UpdatedAt:            updatedAt,
	}
}

// Get returns the current log retention settings.
//
// GET /api/v1/log-retention/settings
func (h *LogRetentionSettingsHandler) Get(w http.ResponseWriter, r *http.Request) {
	row, err := h.q.GetLogRetentionSettings(r.Context())
	if err != nil {
		Err(w, http.StatusInternalServerError, err.Error())
		return
	}
	JSON(w, http.StatusOK, h.respond(row.Days, row.IntervalSeconds, row.ArchiveEnabled, row.ArchiveRetentionDays, row.DesignRevisionsKeep, row.UpdatedAt))
}

// logRetentionSettingsBody is the update request payload.
type logRetentionSettingsBody struct {
	Days            int   `json:"days"`
	IntervalSeconds int64 `json:"interval_seconds"`
	// Pointers: an omitted field keeps the stored value (old clients).
	ArchiveEnabled       *bool `json:"archive_enabled"`
	ArchiveRetentionDays *int  `json:"archive_retention_days"`
	DesignRevisionsKeep  *int  `json:"design_revisions_keep"`
}

// Update validates and persists new log retention settings. The pruner
// (internal/logretention.Pruner, when NewWithSettingsFunc is used) re-reads
// these on its own timer, so a change here takes effect on the next
// scheduled run without a process restart.
//
// PUT /api/v1/log-retention/settings
func (h *LogRetentionSettingsHandler) Update(w http.ResponseWriter, r *http.Request) {
	var body logRetentionSettingsBody
	if err := decode(r, &body); err != nil {
		Err(w, http.StatusBadRequest, "invalid request body")
		return
	}
	if body.Days < 0 {
		Err(w, http.StatusBadRequest, "days must be 0 (disabled) or greater")
		return
	}
	if body.IntervalSeconds < minLogRetentionIntervalSeconds {
		Err(w, http.StatusBadRequest, "interval must be at least 1 minute")
		return
	}

	if body.ArchiveRetentionDays != nil && *body.ArchiveRetentionDays < 0 {
		Err(w, http.StatusBadRequest, "archive_retention_days must be 0 (keep forever) or greater")
		return
	}
	if body.DesignRevisionsKeep != nil && *body.DesignRevisionsKeep < 0 {
		Err(w, http.StatusBadRequest, "design_revisions_keep must be 0 (disabled) or greater")
		return
	}
	cur, err := h.q.GetLogRetentionSettings(r.Context())
	if err != nil {
		Err(w, http.StatusInternalServerError, err.Error())
		return
	}
	archiveEnabled := cur.ArchiveEnabled
	if body.ArchiveEnabled != nil {
		archiveEnabled = 0
		if *body.ArchiveEnabled {
			archiveEnabled = 1
		}
	}
	archiveRetention := cur.ArchiveRetentionDays
	if body.ArchiveRetentionDays != nil {
		archiveRetention = int64(*body.ArchiveRetentionDays)
	}

	designKeep := cur.DesignRevisionsKeep
	if body.DesignRevisionsKeep != nil {
		designKeep = int64(*body.DesignRevisionsKeep)
	}

	row, err := h.q.UpsertLogRetentionSettings(r.Context(), gen.UpsertLogRetentionSettingsParams{
		Days:                 int64(body.Days),
		IntervalSeconds:      body.IntervalSeconds,
		ArchiveEnabled:       archiveEnabled,
		ArchiveRetentionDays: archiveRetention,
		DesignRevisionsKeep:  designKeep,
	})
	if err != nil {
		Err(w, http.StatusInternalServerError, err.Error())
		return
	}
	JSON(w, http.StatusOK, h.respond(row.Days, row.IntervalSeconds, row.ArchiveEnabled, row.ArchiveRetentionDays, row.DesignRevisionsKeep, row.UpdatedAt))
}
