# PostgreSQL storage

KloudView Server uses the PostgreSQL adapter when `KLOUDVIEW_DATABASE_URL` is set. Without it, the server falls back to a JSON snapshot store, which suits a single node.

## Storage structure

| Table | Purpose |
|---|---|
| `kloudview_schema_migrations` | Sequential schema versions |
| `kloudview_documents` | JSONB snapshot of resource, group, incident, and job state along with RBAC state |
| `metric_samples` | Per-resource CPU, Memory, Disk, and Network time-series |
| `metric_rollup` | One-minute mean and peak of the same series, for long windows |
| `resources` | One row per resource, written by what changed |
| `agent_inventories` | Each agent's latest host report |
| `protection_reports` | Each node's latest recovery evidence, with the signature it is in and since when |
| `protection_changes` | One row per time a node's protection signature moved, newest 100 per node |
| `power_fence_attempts` | What was asked of each node's power, committed before the request goes out and again with its outcome |

A node's recovery evidence is kept twice on purpose. `protection_reports` answers what
a node holds now, one row per node replaced by every report; `protection_changes`
answers since when, one row per time the signature moved. A row per report would be a
sample log, and "how long has it been like this" would always answer "a few seconds".
Both hold the report as `jsonb`, because it is read whole or not at all and its shape
grows with what agents learn to read. `protection_reports.since` repeats the newest
change row's time so a fleet read is one row per node rather than a join over the
history. Statements on both are cut off after 10 seconds, so a slow read cannot hold a
pool connection the state save needs.

Resources and agent inventories live in their own tables rather than the state
document, because the document is rewritten whole on every save and a fleet reporting
every process would make that cost follow the size of everything stored rather than
what changed. A document that still carries them inline has them scheduled for
writing on load, so the first save does not drop what the tables have not seen.

Operation results are capped at 4 KB and finished operations at the most recent 500.
An inventory refresh answers with the whole host report, already stored as the
inventory, so the copy is bounded. The bounds apply on load as well as on write, so
a document carrying oversized results is compacted rather than left as written.

General state, RBAC state, and metric batches not yet persisted are stored in a single transaction. Metrics use `(resource_id, sampled_at)` as the idempotency key and are upserted after `COPY` staging. Only samples newly collected in server memory become part of the next batch.

The server keeps the most recent 24 hours in memory for live views; anything older is
read from these tables. On restart recovery, the most recent hour is read at original
resolution and earlier ranges in 5-minute buckets to limit memory usage. Pruning and the
rollup sweep select by time alone, through a btree index on each table's time column
(`metric_samples_sampled_at`, `metric_rollup_bucket_start`), built in the background after
the server starts; see the next section.

## Configuration

```text
KLOUDVIEW_DATABASE_URL=postgres://user:password@database:5432/kloudview?sslmode=require
```

Compose runs PostgreSQL 17 by default, and the server starts after the database health check. The `KLOUDVIEW_POSTGRES_PASSWORD` in `.env` must be changed before any external exposure.

Schema migrations are applied sequentially at server startup after acquiring a PostgreSQL advisory transaction lock. Even if multiple servers start concurrently, only one instance performs the migration.

The two time indexes are a background schema step, not a numbered migration. Migrations run
in one transaction before the server serves, and building an index there would hold every
save until it finished; `CREATE INDEX CONCURRENTLY` cannot run in a transaction at all. Once
the server is serving it checks both indexes on a connection of its own:

- A missing index is built with `CREATE INDEX CONCURRENTLY`, which lets saves continue. The
  log shows `index build started` and `index build finished` with its duration. On a large
  table this takes minutes; the build session sorts with `maintenance_work_mem` of 1 GB,
  set on that connection only.
- An index an interrupted build left invalid (`pg_index.indisvalid = false`) is dropped with
  `DROP INDEX CONCURRENTLY` and built again.
- A server that finds another holding the build's advisory lock logs `index build skipped`
  and checks again five minutes later, so two servers overlapping during a deploy never
  build side by side, and the build still finishes if the other server stops first.
- A failed build logs `index build failed` and the server carries on. It is tried again at
  the next start.

Nothing depends on the indexes existing. Until the build finishes, pruning and the sweep run
as they did without them: correct, only slower.

## Backup and recovery

Use the standard PostgreSQL `pg_dump` for a consistent full backup.

```bash
docker compose exec -T postgres pg_dump -U kloudview -Fc kloudview > kloudview.dump
```

Before recovery, stop server writes and confirm that the target database is empty. In production environments, database secrets must be injected from a secret manager rather than stored directly in the Compose file.

## Integration tests

`make test` starts a PostgreSQL of its own, points the store tests at it and removes it
again; the tests skip themselves when no database is named. To run them against a
database you keep, set the variable yourself — only ever a dedicated test database, since
the tests clear the target tables.

```bash
(cd apps/server && KLOUDVIEW_TEST_DATABASE_URL='postgres://kloudview:password@127.0.0.1:5432/kloudview_test?sslmode=disable' \
  go test ./internal/store -run TestPostgresRoundTrip)
```

## Metric retention

Samples land in `metric_samples` at the agent's reporting interval and are kept at
full resolution for a number of days, then summarised into `metric_rollup` at
`KLOUDVIEW_METRIC_ROLLUP_SECONDS` (60) buckets and kept longer. How long depends on the
kind of resource:

| Kind | Raw | Rollup |
|---|---|---|
| process | 14 days | none |
| vm, container | 30 days | 90 days |
| node, hypervisor, anything else | `KLOUDVIEW_METRIC_RAW_DAYS` (30) | `KLOUDVIEW_METRIC_ROLLUP_DAYS` (400) |

Processes come and go by the thousand and are most of a fleet's metric rows; their history
serves the last incident rather than next year's capacity plan. `KLOUDVIEW_METRIC_RETENTION`
overrides the table as `kind=raw/rollup` in days, for example
`process=14/0,vm=30/90,container=30/90`; a rollup of `0` means none, and a kind it does not
name takes the two variables above. A kind that keeps no rollups reads its history from raw
samples whatever the window.

Each row records the kind it was written for, so a deleted resource's metrics keep the
retention they had. Rows written before kinds were recorded take their resource's kind while
the resource exists and the defaults once it does not.

Each save summarises the buckets its own samples landed in. Everything else runs beside the
saves, in six-hour chunks that are each their own statement, so it never holds a state save
back for longer than one chunk, starting 15 minutes after the server starts:

- **Pruning** deletes what each kind no longer keeps. It runs hourly and logs `metric pruning
  finished`, or `metric pruning incomplete` with the first chunk that failed. Each pass starts
  where the last one stopped. The first pass after a start begins at each table's oldest row.
- **The rollup sweep** summarises recent samples again, which repairs buckets a save did not
  reach. A save rolls up its own samples in the same transaction, and a sample more than 24
  hours old is refused, so the sweep covers the last 24 hours and one bucket. It stops two
  buckets short of now, which the saves are still writing. When
  `KLOUDVIEW_METRIC_ROLLUP_SECONDS` differs from the bucket size the last full sweep recorded
  (in `kloudview_documents`, kind `rollup_sweep`), the next sweep covers the whole raw window
  once and records the new size; the first sweep on a database records it too. A bucket whose
  summary has not changed is left as it is, so a sweep over unchanged data writes nothing. It runs daily and logs `metric
  rollup sweep finished` or `metric rollup sweep incomplete`.

Deleting rows does not return disk space to the operating system. PostgreSQL reuses it for new
rows; giving it back takes `VACUUM FULL` or `pg_repack`, which rewrite the table, and
`VACUUM FULL` blocks writes while it runs.

A rollup stores the mean **and the peak** of CPU, memory, and disk. Reads outside the
raw window return the peak, so a spike that lasted seconds is still visible a year
later instead of being averaged into the background.

Measured on four nodes reporting every ten seconds: 9 MB of raw samples per day, so
30 days is about 270 MB and a year of one-minute rollups about 440 MB. At fifty nodes
that is roughly 9 GB; raw for 90 days would be 16 GB. Collecting every second instead
would cost about 26 GB a year for four nodes alone.

## Streamed logs

With a database, streamed journald lines go to `log_lines` and per-node, per-minute
counts by priority go to `log_counts`, both kept for `KLOUDVIEW_LOG_RETENTION_DAYS`
(default 14) and pruned in the hourly pass. The write runs every five seconds on its
own loop, apart from the state save, in its own transaction with a 30-second limit.
What a failed write carried stays owed in memory, which holds a day or 20000 lines
per node, and the next write retries it. Each write records its batch id in
`log_flushes` in the same transaction, so a retry of one that did commit adds nothing.
Counts go in by one `INSERT ... SELECT FROM unnest(...)`, with no temporary table,
and an addition that would pass a column's 32-bit ceiling stops there.

Reads take at most three of the pool's ten connections, so the state save and the
log write always have one. They run read-only with a ten-second `statement_timeout`,
are planned for their own arguments rather than a cached generic plan, and never
read past the retention. A read scoped to some nodes walks each node's
`(node_id, at)` index on its own, so a quiet node costs its own page whatever the
busy nodes logged.

Measured on the development host for 43 nodes at an assumed 20 lines per node per
minute (`TestLogHistoryAtFleetScale`, seven runs each; this host's disk was the limit,
with I/O pressure at 15–22% during the writes):

| | |
|---|---|
| 14 days stored | `log_lines` 17.3M rows, 4.1 GB with indexes; `log_counts` 0.87M rows, 171 MB |
| One save's write, ~2 lines and one window per node | 156 ms – 1.7 s |
| Every node at the agent's cap, 43000 lines | 0.36 – 0.72 s |
| A day's backlog after an outage, 860000 lines | 10 – 15 s |
| Newest 1000 lines, whole fleet, any range | about 2 ms |
| Newest 1000 lines, one node, 14 days | about 20 ms |
| Counts, whole fleet: last hour, 24 hours, 14 days | 13 ms, 150 ms, 2.4 s |
| Pruning one hour | about 1 s |

Storage grows linearly with the line rate: about 0.24 GB per million lines, so a fleet
logging 100 lines per node per minute keeps about 20 GB for 14 days.
