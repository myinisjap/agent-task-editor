-- Last success/failure of the automatic backup scheduler, kept across restarts
-- so Health can report a failing or overdue backup. Singleton row.
CREATE TABLE backup_status (
  id              INTEGER PRIMARY KEY CHECK (id = 1),
  last_success_at DATETIME,
  last_failure_at DATETIME,
  last_error      TEXT NOT NULL DEFAULT '',
  updated_at      DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
);
INSERT INTO backup_status (id) VALUES (1);
