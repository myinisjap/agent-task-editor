# Backup & Restore

Agent Task Editor stores everything you can't regenerate — tasks, run
history, per-run cost data, label-history audit trails, agent notes, and
diff review comments — in a single SQLite database file. This page covers
how to back it up safely, how to restore it, and options for continuous
offsite replication.

**Self-hosted implies you own your data.** A naive `cp`/`docker cp` of a
live SQLite file under write load can produce a corrupt copy (SQLite's
WAL mode means the on-disk `.db` file alone isn't a consistent snapshot
without also copying the `-wal`/`-shm` sidecar files, and even then it's
racy under concurrent writes). Everything below uses SQLite's `VACUUM INTO`
online backup mechanism instead, which always produces a complete,
self-consistent copy safe to take while the app is running.

## Volume layout

- The SQLite database lives at `/data/agent-task-editor.db` inside the
  container (`DB_PATH`, default `/data/agent-task-editor.db` in
  `docker-compose.yml`/`docker-compose.release.yml`), backed by the named
  volume `db_data`.
- Task attachments, preview screenshots and skills live in `/data/uploads`
  and `/data/skills` (`UPLOAD_DIR` / `SKILLS_DIR`) on the same `db_data`
  volume, so upgrades and container recreation keep them. A **volume-level**
  backup (tar of `db_data`) includes them. The `VACUUM INTO` snapshots
  (`GET /api/v1/backup`, `BACKUP_DIR`) cover only the database and do **not**
  include uploads or skills — back those folders up separately.
- Containers created by an older version kept them in `/app/uploads` and
  `/app/skills` (lost on recreate). `run.sh`/`dev.sh` migrate them
  automatically; for plain compose see
  [the upgrade steps](getting-started.md#upgrading-from-a-version-that-kept-uploads-in-the-container).

## On-demand backup: `GET /api/v1/backup`

The built-in HTTP endpoint streams a fresh, consistent snapshot generated
via `VACUUM INTO`:

```bash
curl -H "Authorization: Bearer $API_TOKEN" http://localhost:8080/api/v1/backup -o backup-$(date +%F).db
```

This is safe to run at any time, including while the app is under active
write load — unlike a raw file copy, `VACUUM INTO` always produces a
complete, self-consistent snapshot.

The frontend's **Health** page (`/settings/health`) also has a "Download backup"
button that triggers the same endpoint for a one-click manual snapshot from
the browser.

## Manual backup from inside the container

If you'd rather not hit the API (e.g. scripting a backup without an
`API_TOKEN`), you can run the same `VACUUM INTO` command directly inside the
container:

```bash
docker compose exec backend sqlite3 /data/agent-task-editor.db "VACUUM INTO '/data/backup.db'"
docker cp <container>:/data/backup.db ./backup.db
```

Do **not** substitute a plain `docker cp`/`cp` of `/data/agent-task-editor.db`
itself for the `VACUUM INTO` step above — the live file is written in WAL
mode, so a raw copy can miss data still sitting in the `-wal` file, or catch
the database mid-write. `VACUUM INTO` (or the `/api/v1/backup` endpoint,
which uses the same mechanism) is the only way to get a copy that's
guaranteed consistent.

## Automatic local backups

Set `BACKUP_DIR` to enable a built-in scheduler that periodically writes a
rotated `VACUUM INTO` snapshot to a local directory — no external tooling
required:

| Variable | Default | Description |
|---|---|---|
| `BACKUP_DIR` | _(empty)_ | Directory to write snapshots to. Empty = scheduler disabled (on-demand backup via the API/UI above is always available regardless). |
| `BACKUP_INTERVAL` | `24h` | **Currently has no effect**: the value stored in the database (Health page, `PUT /api/v1/backup/settings` / `/api/v1/log-retention/settings`) is used; this is only a fallback if those settings cannot be read. |
| `BACKUP_KEEP` | `7` | **Currently has no effect**: the value stored in the database (Health page, `PUT /api/v1/backup/settings` / `/api/v1/log-retention/settings`) is used; this is only a fallback if those settings cannot be read. |

Snapshots are named `agent-task-editor-<UTC timestamp>.db`. On each run, the
scheduler writes one new snapshot to `BACKUP_DIR`, then deletes the oldest
snapshots beyond `BACKUP_KEEP`, matching only its own filename pattern —
other files already present in `BACKUP_DIR` are never touched.

A natural place to point `BACKUP_DIR` in the default Docker Compose setup is
a subdirectory of the existing `/data` mount, e.g. `/data/backups` — since
`/data` is already the `db_data` named volume, this persists snapshots
without adding a new volume:

```yaml
environment:
  - BACKUP_DIR=/data/backups
  - BACKUP_INTERVAL=24h
  - BACKUP_KEEP=7
```

Both `docker-compose.yml` and `docker-compose.release.yml` pass `BACKUP_DIR` (any non-empty value maps to `/data/backups`) and `BACKUP_INTERVAL`/`BACKUP_KEEP` (no effect, see above).

Whether automatic backups are currently enabled is also surfaced as an
`auto_backup` check on the `GET /api/v1/health/providers` endpoint (and
therefore on the frontend's **Health** page), so a misconfigured or disabled
scheduler is visible at a glance rather than a silent gap.

### Changing the interval/retention count at runtime

`BACKUP_INTERVAL`/`BACKUP_KEEP` above currently have no effect; the values stored in the database are used. Once the app is running, both are
editable without a restart via `GET`/`PUT /api/v1/backup/settings` — the
**Health** page has a "Automatic backup schedule" form that calls these
endpoints:

```bash
curl -H "Authorization: Bearer $API_TOKEN" http://localhost:8080/api/v1/backup/settings
curl -X PUT -H "Authorization: Bearer $API_TOKEN" -H "Content-Type: application/json" \
  -d '{"interval_seconds": 3600, "keep": 7}' \
  http://localhost:8080/api/v1/backup/settings
```

| Field | Minimum | Default | Description |
|---|---|---|---|
| `interval_seconds` | `600` (10 minutes) | `86400` (once a day) | How often to write a new snapshot. |
| `keep` | `1` | `7` | Number of most-recent snapshots to retain before pruning older ones. |

The scheduler re-reads these on its own timer, so a change here takes effect
on the very next scheduled run — no restart needed. This only controls how
often the scheduler runs and how many snapshots it keeps; whether the
scheduler is enabled at all remains the deploy-time-only `BACKUP_DIR` choice
above.

**This is local-disk rotation only** — snapshots stay on the same host/volume
as the live database, so they don't protect against the loss of that
volume (disk failure, host loss, accidental volume deletion). For
offsite/durable retention, either:

- Point a cron job or sidecar at `BACKUP_DIR` to sync it to remote storage
  (S3, rsync, etc.), or
- Use the Litestream sidecar described below, which continuously replicates
  the *live* database (not just periodic snapshots) to S3-compatible storage.

## Pre-migration snapshots

Migrations run without a wrapping transaction (some table rebuilds require
that), so a failure partway through leaves the migration state "dirty" and the
server refuses to start. To make that recoverable, **before applying any
pending migrations** the server automatically writes a `VACUUM INTO` snapshot
of the database — regardless of whether `BACKUP_DIR` is set.

- **When:** only if the database already has a schema version older than the
  latest one in the binary. A fresh/empty database, or one already up to date,
  gets no snapshot. In-memory and `file:` URI databases are never snapshotted.
- **Where/name:** next to the database file, as
  `<DB_PATH>.pre-migrate-v<from>-to-v<to>-<UTC timestamp>.sqlite`, e.g.
  `/data/agent-task-editor.db.pre-migrate-v55-to-v56-20261011T040007Z.sqlite`.
  This is the same directory (and volume) as the DB, so it needs free space
  roughly equal to the database size.
- **Retention:** the 3 newest pre-migration snapshots are kept; older ones are
  deleted after each new snapshot. Other files are never touched.
- **If the snapshot fails** (disk full, read-only directory, ...), startup is
  aborted rather than migrating without a safety net. The error names
  `SKIP_PREMIGRATE_SNAPSHOT`.

| Variable | Default | Description |
|---|---|---|
| `SKIP_PREMIGRATE_SNAPSHOT` | `false` | Set to `true` to skip the pre-migration snapshot (and to start anyway when it cannot be written). Not recommended. |

**If a migration fails**, the startup error and log name the snapshot. To
restore: stop the server, delete any `<DB_PATH>-wal`/`<DB_PATH>-shm` files,
copy the snapshot over `DB_PATH`, and start the previous version of the
server (see the restore procedure below).

## Agent log retention

Every stream-json line produced by every agent run is persisted to the
`agent_logs` table. By default, fresh installs prune terminal-run logs after 30 days (existing databases keep their stored setting, including `0`). On a busy, long-lived board this is
the table most likely to bloat the SQLite file, which in turn slows down
`VACUUM INTO` backups (see above) and log-list queries.

A built-in pruner periodically deletes `agent_logs` rows belonging to runs
in a **terminal status** (`completed`, `failed`, `waiting_human`, or `interrupted`) whose
run `completed_at` is older than a configurable number of days. Retention
days and how often the pruner runs are **DB-backed and editable at runtime**
from the **Health** page (or the API directly) — no restart required. The
env vars below only seed the *initial* values on first migration; unlike
`BACKUP_DIR` there's no separate deploy-time enable gate for log retention,
so `days=0` alone fully disables cleanup:

| Variable | Default | Description |
|---|---|---|
| `LOG_RETENTION_DAYS` | `30` | **Currently has no effect**: the value stored in the database (Health page, `PUT /api/v1/backup/settings` / `/api/v1/log-retention/settings`) is used; this is only a fallback if those settings cannot be read. Fresh databases start at 30 days. |
| `LOG_RETENTION_INTERVAL` | `1h` | **Currently has no effect**: the value stored in the database (Health page, `PUT /api/v1/backup/settings` / `/api/v1/log-retention/settings`) is used; this is only a fallback if those settings cannot be read. |

```yaml
environment:
  - LOG_RETENTION_DAYS=30
  - LOG_RETENTION_INTERVAL=1h
```

The pruner **never touches a run that's still `pending`/`running`** — the
delete predicate requires both a terminal status and a non-null
`completed_at`, so the currently-active run's logs and the WebSocket replay
path (which reads the live run's logs) are always unaffected.

### Archiving logs before deletion

Set **archive_enabled** (Health → Agent log retention → "Archive logs instead of deleting them", or `PUT /api/v1/log-retention/settings`) to dump each
run's logs to a file before the pruner deletes its `agent_logs` rows. Default
off; when off, behaviour is exactly the plain delete described above.

- **`LOG_ARCHIVE_DIR`** — where archives go (compose default
  `/data/log-archive`, on the `db_data` volume; unset by default outside
  compose). The server creates it if needed.
- **Never loses data:** if archiving is enabled but the dir is unset or
  unwritable, the pruner logs a loud error and **skips deleting anything**.
  A failure archiving one run is logged and that run's rows are kept; other
  runs continue.
- **Layout:** `<LOG_ARCHIVE_DIR>/<YYYY-MM>/<run_id>.jsonl.gz`, the month taken
  from the run's `completed_at`. Files are written to a temp file, fsynced and
  atomically renamed; rows are deleted only afterwards. Runs are processed in
  bounded batches, and logs are streamed page by page.
- **Record format:** one JSON object per line with `id`, `agent_run_id`,
  `timestamp` (RFC 3339), `type`, `content`.
- **Re-archiving merges:** if a file already exists for a run (e.g. a
  `waiting_human` run got more logs), its records are merged with the new rows
  (deduplicated by id). An unreadable existing file is never overwritten; the
  rows stay in the DB.
- **Reading a file:** `zcat <run_id>.jsonl.gz | jq .`
- **Downloading:** archived runs show "Logs archived" with a Download button in
  the run log view, backed by
  `GET /api/v1/tasks/{id}/runs/{run_id}/logs/archive`.
- **Backups:** the archive dir is **not** included in `VACUUM INTO` backups;
  back it up separately.

### Archive retention

`archive_retention_days` controls how long archive files are kept, counted from
when the logs were **archived** (the run's `logs_archived_at`), independent of
`days` (which is how long raw rows stay in the DB). `0` (default) keeps archives
forever; any value `>= 0` is accepted. On each pruner run, archive files older
than that are deleted, the run's archived marker is cleared (so the UI no
longer offers a download), and empty month directories are removed. Expiry
keeps applying after archiving is switched off, so existing files still age out.

### Changing retention days/interval at runtime

`LOG_RETENTION_DAYS`/`LOG_RETENTION_INTERVAL` above currently have no effect; the values stored in the database are used. Once the app is
running, both are editable without a restart via
`GET`/`PUT /api/v1/log-retention/settings` — the **Health** page has an
"Agent log retention" form that calls these endpoints:

```bash
curl -H "Authorization: Bearer $API_TOKEN" http://localhost:8080/api/v1/log-retention/settings
curl -X PUT -H "Authorization: Bearer $API_TOKEN" -H "Content-Type: application/json" \
  -d '{"days": 30, "interval_seconds": 3600, "archive_enabled": true, "archive_retention_days": 365, "design_revisions_keep": 10}' \
  http://localhost:8080/api/v1/log-retention/settings
```

| Field | Minimum | Default | Description |
|---|---|---|---|
| `days` | `0` | `30` (fresh installs) | Delete terminal-run logs older than this many days. `0` disables cleanup (logs are kept forever). |
| `interval_seconds` | `60` (1 minute) | `3600` (once an hour) | How often the pruner checks for logs to delete. |
| `archive_enabled` | - | `false` | Archive logs to `LOG_ARCHIVE_DIR` before deleting (optional on PUT; omitted keeps the stored value). |
| `archive_retention_days` | `0` | `0` | Delete archive files this many days after archiving; `0` = forever (optional on PUT). |
| `design_revisions_keep` | `0` | `10` | Newest revisions per design task kept in full; `0` disables design pruning (optional on PUT). |

The pruner re-reads these on its own timer, so a change here takes effect on
the very next scheduled run — no restart needed. This is the only control
for whether cleanup runs at all: setting `days` to `0` fully disables it,
and setting it back above `0` re-enables it, both without a restart.

This release scopes retention to age-based pruning only
(`LOG_RETENTION_DAYS`). A per-run row cap (`LOG_MAX_ROWS_PER_RUN`, capping
retained rows per run to the newest N regardless of age) was considered but
descoped as a possible fast-follow, since it requires iterating every
terminal run and adds complexity/perf risk that age-based pruning alone
doesn't.

The current database file size and total `agent_logs` row count are also
surfaced as a `db_size` check on `GET /api/v1/health/providers` (and
therefore the frontend's **Health** page), so bloat is observable before
it's a problem — independent of whether retention is enabled.

### Design revision retention

Design tasks (see [designs.md](designs.md)) accumulate a revision per design
run, each holding every artifact file (HTML, images, ...). On the same tick as
log pruning, the pruner keeps the newest `design_revisions_keep` revisions
(default **10**) of each design task in full. In older revisions it deletes
every artifact whose kind is not `markdown` (this includes `tasks.yaml`, whose
parsed content stays in the proposed tasks) and recomputes the revision's
`total_bytes`. The revision row, its markdown files and its proposed tasks are
kept. HTML in a trimmed revision may reference images that no longer exist.

Never trimmed, regardless of age: revisions recorded in `design_approvals`
(so the approved revision), revisions referenced by `design_references`, and
the revision a task was created from (`tasks.design_revision_id`).

`0` disables design pruning. It runs even when log `days` is `0`, and does not
depend on archiving or `LOG_ARCHIVE_DIR`. Set it in the Health page's "Agent
log retention" form or with `design_revisions_keep` on
`PUT /api/v1/log-retention/settings`. Deleted artifacts are not recoverable
except from a backup.

### Rejected design output

When a design run's output is rejected at ingest, the server keeps a copy under `design-rejected/<task_id>/` next to the database file and prefills the next run's DESIGN_OUT from it. It is transient: no need to back it up. It is removed on a successful ingest, when the task is deleted, and by the retention pruner (approved, archived, terminal or deleted tasks, or copies older than 30 days).

## Orphaned worktree sweeper

Every task and chat session that runs against a real repo gets its own git
worktree at `<repo>/.ate-worktrees/<id>`. Most of the time these are torn
down automatically: when a task reaches a terminal label, on explicit task
delete, and after ghsync confirms a PR merged. **Archiving a task**, however,
is the one common path that skips all three — a task is typically archived
while still sitting on a *non-terminal* label (it's the documented way to
retire a dead or abandoned task), and archived tasks are excluded from every
sweep that might otherwise revisit them. Left unhandled, that worktree would
persist forever. A crash between provisioning a worktree and the owning
task/session being fully registered can also leave one behind with nothing
to reclaim it.

To close both gaps:

- Archiving a task (`PATCH /tasks/{id}/archive`, or the bulk `archive`
  action) now tears down its worktree immediately, best-effort, the same way
  the other teardown paths do — the branch itself is always kept for review.
- A built-in sweeper periodically reconciles every registered repo's
  `.ate-worktrees/*` directories against the current set of live ids
  (non-archived task ids, plus all chat session ids) and removes anything
  else. This is what actually bounds `.ate-worktrees/` disk usage by *live*
  tasks rather than by every task ever created, and it's also what catches a
  crash-orphaned worktree that no cleanup path ever ran for.

The sweeper is always on (there's no disable switch, unlike `BACKUP_DIR`);
the only configurable knob is how often it runs:

| Variable | Default | Description |
|---|---|---|
| `WORKTREE_SWEEP_INTERVAL` | `10m` | How often the sweeper reconciles `.ate-worktrees/*` across all repos. Accepts Go duration strings (1-minute minimum). |

```yaml
environment:
  - WORKTREE_SWEEP_INTERVAL=10m
```

The sweeper is deliberately conservative: if it can't list repos, tasks, or
chat sessions from the database for any reason, it skips that run entirely
(logging a warning) rather than risk deleting a live checkout on incomplete
information. A directory is only ever removed if its name is exactly a
known, safe id (no path traversal, no partial matches), and archived-task
worktrees found this way are torn down the same way as anywhere else — via
`git worktree remove`, falling back to a direct removal (plus
`git worktree prune`) for a directory a crash left behind before git ever
registered it as a worktree.

**Stale `worktree_path` is handled two ways.** Because the sweeper reclaims a
worktree directory without touching the owning task's `worktree_path`
column, that column can point at a directory that no longer exists — the
same can happen to an archived task even without the sweeper's involvement,
since archiving is expected to have already cleared it (see above), but
defense in depth costs little here. `Dispatcher.ensureWorktree` therefore
verifies the recorded directory still exists before reusing it on the next
dispatch, reprovisioning a fresh worktree (on the task's existing branch,
same as if it had never been provisioned) instead of handing the agent a
cwd that doesn't exist. Archiving separately clears `worktree_path` itself
immediately, so an unarchived task's record is accurate right away rather
than only self-correcting on its next dispatch.

## Litestream sidecar (continuous offsite replication)

For continuous, near-real-time replication to S3-compatible storage, run
[Litestream](https://litestream.io/) as a sidecar container watching the
live database file. This is illustrative documentation, not a first-class
shipped feature — you'll need to add the sidecar to your own compose file.

`litestream.yml` (mount into the sidecar container):

```yaml
dbs:
  - path: /data/agent-task-editor.db
    replicas:
      - type: s3
        bucket: ${LITESTREAM_S3_BUCKET}
        path: agent-task-editor
        endpoint: ${LITESTREAM_S3_ENDPOINT}   # omit for real AWS S3
        access-key-id: ${LITESTREAM_S3_ACCESS_KEY_ID}
        secret-access-key: ${LITESTREAM_S3_SECRET_ACCESS_KEY}
```

Compose snippet adding the sidecar (shares the `db_data` volume with
`backend` read-only, so it can tail the live WAL without racing writes):

```yaml
services:
  litestream:
    image: litestream/litestream:latest
    command: replicate
    volumes:
      - db_data:/data:ro
      - ./litestream.yml:/etc/litestream.yml:ro
    environment:
      - LITESTREAM_S3_BUCKET=${LITESTREAM_S3_BUCKET}
      - LITESTREAM_S3_ENDPOINT=${LITESTREAM_S3_ENDPOINT:-}
      - LITESTREAM_S3_ACCESS_KEY_ID=${LITESTREAM_S3_ACCESS_KEY_ID}
      - LITESTREAM_S3_SECRET_ACCESS_KEY=${LITESTREAM_S3_SECRET_ACCESS_KEY}
```

Litestream continuously ships WAL segments to the bucket, so recovery point
objective (RPO) is measured in seconds, not the `BACKUP_INTERVAL` of the
scheduled local snapshots above. See the
[Litestream docs](https://litestream.io/getting-started/) for restore
instructions (`litestream restore`), which are separate from the "replace
the file and start the backend" procedure below.

## Restore procedure

Whether you're restoring a snapshot from `/api/v1/backup`, the automatic
scheduler, or a manual `VACUUM INTO`, the procedure is the same — replace
the live database file and restart:

1. Stop the backend so it releases the SQLite file:
   ```bash
   docker compose stop backend
   ```
2. Replace the volume-mounted database file with your backup. One way,
   without needing a running container:
   ```bash
   docker run --rm -v db_data:/data -v $(pwd):/backup alpine \
     cp /backup/backup.db /data/agent-task-editor.db
   ```
   (Or `docker cp your-backup.db <container>:/data/agent-task-editor.db`
   against a stopped-but-not-removed container.)
3. Remove any stale `-wal`/`-shm` sidecar files in the volume if present —
   these are only relevant if you're restoring a raw file-level copy rather
   than a `VACUUM INTO` snapshot (which never has them, since the export is
   already a single consistent file).
4. Start the backend again:
   ```bash
   docker compose start backend
   ```
   File ownership self-heals on startup — `entrypoint.sh` chowns `/data` to
   the configured `PUID`/`PGID` on every container start, regardless of
   which tool wrote the replacement file.
   Restoring an **older** snapshot onto a **newer** binary is expected to
   just work: migrations are additive and idempotent (`golang-migrate` only
   applies migrations newer than what the snapshot's `schema_migrations`
   table records), so the backend brings an older snapshot's schema up to
   date automatically on next start.

Before relying on this procedure in production, run through it once against
your own `docker compose` stack: take a `VACUUM INTO` snapshot, stop the
backend, swap the snapshot in, restart, and confirm the app comes up
cleanly with migrations applying automatically and existing data intact.
