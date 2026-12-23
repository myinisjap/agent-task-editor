-- name: GetBackupStatus :one
SELECT * FROM backup_status WHERE id = 1;

-- name: RecordBackupSuccess :exec
UPDATE backup_status SET last_success_at = ?, updated_at = CURRENT_TIMESTAMP WHERE id = 1;

-- name: RecordBackupFailure :exec
UPDATE backup_status SET last_failure_at = ?, last_error = ?, updated_at = CURRENT_TIMESTAMP WHERE id = 1;
