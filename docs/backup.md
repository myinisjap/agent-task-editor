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

## Backup and restore with `run.sh` / `dev.sh`

The easiest way, for the Docker Compose stack started by `run.sh` or `dev.sh`
(not `dev.sh dev`, the local non-Docker mode):

```bash
./run.sh backup [file]            # default ./ate-backup-<UTC timestamp>.db
./run.sh restore [--yes] <file>
```

(`dev.sh` has the same two commands.) They find the data volume and database
path through Compose, so they respect your project name and `DB_PATH`, and they
need no `sqlite3` on the host or in the image. They need a backend image that
includes this feature (`ATE_VERSION` newer than the change that added them);
on an older image they refuse and change nothing.

**`backup`** writes one consistent `VACUUM INTO` snapshot of the running or
stopped server's database to a file on the host, verifies it, and fails loudly
if it can't. It never overwrites an existing file. Uploads and skills are not
in the snapshot, see [Uploads and skills](#uploads-and-skills).

**`restore`**:

1. Checks the file first, and refuses (having changed nothing) unless it exists,
   is a readable SQLite database that passes `PRAGMA integrity_check`, looks like
   an Agent Task Editor database, has a clean migration state, and is not from a
   *newer* version than the image. Restoring an *older* snapshot is fine; the
   backend migrates it on start.
2. Asks you to type `yes`. `--yes` (or `ATE_ASSUME_YES=1`) skips the prompt, which
   is required when stdin is not a terminal.
3. Stops the backend, then copies the current database and its `-wal`/`-shm` to
   `/data/restore-safety-<UTC timestamp>/` inside the volume (it prints the exact
   path).
4. Deletes the old `-wal`/`-shm`, puts the snapshot in place with an atomic
   rename, and fixes the owner.
5. Starts the backend and waits until its healthcheck reports healthy.
6. If any step fails, the previous files are put back. If the backend does not
   become healthy, it rolls the old database back and starts it again, and exits
   non-zero. If even the rollback fails it prints the exact commands to run by
   hand and exits with status 2.

When you are happy with the result, delete the safety copy (the command is
printed on success):

```bash
docker compose -f docker-compose.release.yml run --rm --no-deps -T --user root \
  --entrypoint sh backend -c 'rm -rf /data/restore-safety-<timestamp>'
```

| Variable | Default | Description |
|---|---|---|
| `ATE_RESTORE_HEALTH_TIMEOUT` | `300` | Seconds to wait for the backend to be healthy after a restore. It can be slow when an older backup needs migrations (a pre-migration snapshot is written too). |
| `ATE_ASSUME_YES` | _(unset)_ | `1` is the same as `--yes`. |

To restore a [pre-migration snapshot](#pre-migration-snapshots), first copy it
out of the volume, then restore it like any other file:

```bash
docker compose -f docker-compose.release.yml run --rm --no-deps -T --user root --entrypoint sh backend \
  -c 'cat /data/agent-task-editor.db.pre-migrate-<...>.sqlite' > premigrate.db
./run.sh restore premigrate.db
```

> **Manual steps (no script).** Installer users (who only have `run.sh` and
> `docker-compose.release.yml`) must add `-f docker-compose.release.yml` to every
> `docker compose` command below, or `export COMPOSE_FILE=docker-compose.release.yml`.
> Run them from the directory that holds the compose files, so Compose picks the
> same project (and therefore the same volume) as `run.sh`.

## Volume layout

- The SQLite database lives at `/data/agent-task-editor.db` inside the
  container (`DB_PATH`, default `/data/agent-task-editor.db` in
  `docker-compose.yml`/`docker-compose.release.yml`), backed by the named
  volume `db_data` (its real name is prefixed with the Compose project, e.g.
  `agent-task-editor_db_data`; see `docker volume ls`. The scripts and manual
  steps here never need it: Compose resolves it).
- Task attachments, preview screenshots and skills live in `/data/uploads`
  and `/data/skills` (`UPLOAD_DIR` / `SKILLS_DIR`) on the same data
  volume, so upgrades and container recreation keep them. A **volume-level**
  backup (tar of `db_data`) includes them. The `VACUUM INTO` snapshots
  (`GET /api/v1/backup`, `BACKUP_DIR`) cover only the database and do **not**
  include uploads or skills — see [Uploads and skills](#uploads-and-skills).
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
`API_TOKEN`), use the image's `server db snapshot` command. The image has no
`sqlite3` CLI. (See the note on `-f docker-compose.release.yml` at the top of
this page.)

```bash
docker compose exec -T --user node backend sh -c \
  't=$(mktemp -d); /app/server db snapshot "$t/s.db" >&2 && cat "$t/s.db"; rm -rf "$t"' > backup.db
```

This also works against a stopped backend if you use
`docker compose run --rm --no-deps -T --user root --entrypoint sh backend -c '...'`
instead of `exec`. It needs an image that includes `server db`; on an older
image use the `/api/v1/backup` endpoint above.

Do **not** substitute a plain `docker cp`/`cp` of `/data/agent-task-editor.db`
itself for the snapshot — the live file is written in WAL mode, so a raw copy can
miss data still sitting in the `-wal` file, or catch the database mid-write.
`server db snapshot` (or the `/api/v1/backup` endpoint, which uses the same
mechanism) is the way to get a copy that's guaranteed consistent.

## Uploads and skills

The snapshots above cover only the database. Task attachments (`/data/uploads`)
and skills (`/data/skills`) are separate files in the same volume and are **not**
in them. Copy them with:

```bash
docker compose run --rm --no-deps -T --user root --entrypoint sh backend \
  -c 'tar -C /data -cf - uploads skills' > ate-files.tar
```

Restore them (the backend stopped) with the reverse, which also fixes ownership:

```bash
docker compose stop backend
docker compose run --rm --no-deps -T --user root --entrypoint sh backend \
  -c 'tar -xf - -C /data && chown -R "$(stat -c %u:%g /data)" /data/uploads /data/skills' < ate-files.tar
docker compose start backend
```

If you set `UPLOAD_DIR`/`SKILLS_DIR` to other paths, use those instead of
`/data/uploads` and `/data/skills`.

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

The scheduler is planned from the age of the newest snapshot (or the saved last
success, whichever is newer): after a restart it does **not** wait a full
interval. If a snapshot is due it is written about a minute after start; if the
last one is recent, the next is due one interval after it. A failed attempt
(disk full, bad path, permissions) is retried with backoff — 5 minutes,
doubling, capped at the interval — and the same error is logged only once, not
on every retry. The last success and the last failure (with a short, sanitised
message — never secrets or environment) are stored in the database
(`backup_status`) so they survive restarts.

Each snapshot is first written as `agent-task-editor-<timestamp>.db.partial` and
renamed into place only when complete, so a failed or interrupted snapshot never
leaves a file that looks like a good backup. Leftover `.partial` files are
removed on start and before each attempt, and are never counted or kept as
snapshots when old ones are pruned.

The **Automatic local backups** row on the Health page shows "Last backup 3 h
ago". It is red when the last attempt failed, or when no backup has been made
for the interval plus some slack (the larger of 15 minutes and a quarter of the
interval). A fresh install that has not reached its first backup yet is not an
error.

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

Saving a change wakes the scheduler, which re-plans at once, so a change here takes effect
immediately — no restart and no waiting for the next run. This only controls how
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
restore: use `./run.sh restore` (see above; copy the snapshot out of the volume first), or stop the server, delete any `<DB_PATH>-wal`/`<DB_PATH>-shm` files,
copy the snapshot over `DB_PATH`, and start the previous version of the
server (see the [manual restore procedure](#restore-procedure-manual)).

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

## Restore procedure (manual)

`./run.sh restore <file>` (above) does all of this with checks and rollback.
Do it by hand only if you use neither script. It applies to a snapshot from
`/api/v1/backup`, the automatic scheduler, `server db snapshot` or a
pre-migration snapshot. Run the commands from the directory holding your compose
files; installer users add `-f docker-compose.release.yml` (or set
`COMPOSE_FILE`), as noted at the top of this page. None of the commands needs the
volume's name: Compose resolves it (the real name has the project prefix, e.g.
`agent-task-editor_db_data`, **not** `db_data`; a command that mounts `db_data`
directly creates a new, empty volume and "succeeds").

1. Stop the backend so it releases the SQLite file:
   ```bash
   docker compose stop backend
   ```
2. Make a safety copy of the current database with its `-wal`/`-shm`:
   ```bash
   docker compose run --rm --no-deps -T --user root --entrypoint sh backend -c '
     d=$(dirname "$DB_PATH"); s="$d/restore-safety-$(date -u +%Y%m%dT%H%M%SZ)"; mkdir "$s"
     for f in "$DB_PATH" "$DB_PATH-wal" "$DB_PATH-shm"; do [ -e "$f" ] && cp -a "$f" "$s/"; done
     echo "safety copy: $s"'
   ```
3. Put the snapshot in place, **always deleting `-wal`/`-shm`** in the same step.
   After a crash (`kill -9`, power loss) those files still hold the old
   database's uncommitted-to-the-main-file pages; SQLite replays them over the
   file you just restored, which corrupts it ("database disk image is malformed")
   or silently brings back rows newer than the snapshot. Writing to a temporary
   name and renaming keeps the swap atomic:
   ```bash
   cat backup.db | docker compose run --rm --no-deps -T --user root --entrypoint sh backend -c '
     set -e; rm -f "$DB_PATH-wal" "$DB_PATH-shm"
     cat > "$DB_PATH.tmp"; chown "$(stat -c %u:%g "$(dirname "$DB_PATH")")" "$DB_PATH.tmp"
     mv "$DB_PATH.tmp" "$DB_PATH"'
   ```
4. Start the backend and check it is healthy (`STATUS` shows `healthy`):
   ```bash
   docker compose start backend
   docker compose ps backend
   curl http://localhost:8080/readyz
   ```
   The entrypoint always corrects the owner of the database file and its
   `-wal`/`-shm` at start (older images only fixed it when `/data` itself had the
   wrong owner, so a file owned by root gave "attempt to write a readonly
   database"; on such an image `chown` the file by hand as in step 3).
   Restoring an **older** snapshot onto a **newer** binary is expected to just
   work: migrations are additive (`golang-migrate` only applies migrations newer
   than the snapshot's `schema_migrations` records), so the backend brings the
   schema up to date on start. Restoring a snapshot from a **newer** version onto
   an older image does not work (the server refuses to start on an unknown schema
   version, and `run.sh restore` refuses it up front); upgrade the image first.
5. To roll back, stop the backend and put the safety copy back, again removing
   the current `-wal`/`-shm`:
   ```bash
   docker compose stop backend
   docker compose run --rm --no-deps --user root --entrypoint sh backend -c '
     rm -f "$DB_PATH" "$DB_PATH-wal" "$DB_PATH-shm"
     cp -a /data/restore-safety-<timestamp>/. "$(dirname "$DB_PATH")/"'
   docker compose start backend
   ```

Before relying on this in production, rehearse it once on your own stack: take
a snapshot, restore it, and confirm the app comes up healthy with your data.
