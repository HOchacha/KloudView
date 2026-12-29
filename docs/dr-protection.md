# Recovery evidence

The agent reads what would be needed to recover a service on its node: the state of PostgreSQL replication and of the backups that have been taken. It reports facts and never a verdict. Nothing here says whether a node is protected well enough; that judgement is made from this evidence and is not part of this collection.

Every reading says when it was taken, where it came from, and — when it could not be taken — why. A reading that failed is reported as `unreadable` with a reason, never as a zero or an empty list, because for a disaster recovery product "unreadable" and "nothing to recover" must never look the same.

## What the agent is allowed to read

What to read is declared on the host, in `/etc/kloudview/protection.json`, and nowhere else. The server never sends it. A compromised server cannot point an agent at another database, another file or another command, because no value from the server reaches this collection at all.

The file must be owned by `root` and must not be writable by group or other, and the same must hold for every directory above it. A file that fails either check is refused rather than read, and the refusal is reported: the node's evidence then says `unsafe-permissions` instead of looking like a node with nothing to protect.

```
install -d -m 0755 -o root -g root /etc/kloudview
install -m 0644 -o root -g root /dev/null /etc/kloudview/protection.json
```

### The declaration file

```json
{
  "version": 1,
  "postgres": [
    {
      "name": "ledger",
      "socketDir": "/var/run/postgresql",
      "port": 5432,
      "database": "ledger",
      "user": "kloudview_monitor"
    }
  ],
  "backups": [
    { "name": "ledger-pitr", "tool": "pgbackrest", "stanza": "ledger" },
    { "name": "files", "tool": "restic", "repositoryFile": "/etc/restic/repo", "passwordFile": "/etc/restic/password" },
    { "name": "tape", "tool": "result-file", "path": "/var/lib/kloudview/backup-results/tape.json", "maxAgeSeconds": 93600 }
  ]
}
```

| Field | Meaning |
|---|---|
| `version` | The format version. A file without one, or with a version this agent does not read, is refused as malformed. |
| `postgres[].name` | The name this cluster's readings are labelled with. Matches `^[a-z][a-z0-9_-]*$`. |
| `postgres[].socketDir` | Absolute path of the local socket directory. Preferred: see [Database access](#database-access). |
| `postgres[].host` | Used only when `socketDir` is empty. |
| `postgres[].port` | 1 to 65535, 5432 by default. |
| `postgres[].database` | The database to connect to. Its size is reported; the rest of the readings are cluster-wide. |
| `postgres[].user` | The least-privilege role. |
| `backups[].tool` | `pgbackrest`, `restic` or `result-file`. |
| `backups[].stanza` | pgBackRest stanza. |
| `backups[].configPath` | pgBackRest configuration file, absolute. |
| `backups[].repositoryFile`, `backups[].passwordFile` | restic, absolute. The agent passes the paths to restic and never reads their contents. |
| `backups[].path` | The result file to read, absolute. |
| `backups[].maxAgeSeconds` | How old a result file may be before it is reported as stale. 93600 (26 hours) by default, which covers a nightly run that drifted. |

A bad name, a relative path, an unknown field, an unknown tool, a port out of range, a duplicate name or a field belonging to another tool refuses the **whole** document rather than the one entry. Half a declaration would be a node reporting on some of what it should protect and silently not the rest.

The declaration's SHA-256 is reported as a 16-digit prefix, so a reader can see that a node's declaration changed without the file leaving the host.

## Database access

The agent holds no database credential. On the local socket the role is authenticated by peer, and over TCP by ident, trust or a certificate. There is nothing to steal from the agent and nothing it could log.

### What a DBA runs

```sql
CREATE ROLE kloudview_monitor LOGIN;
GRANT pg_monitor TO kloudview_monitor;
```

`pg_monitor` and nothing more. It carries `pg_read_all_stats`, which is what the replication, archiver and slot readings need, and it carries no read access to any table.

Then, in `pg_hba.conf`, authenticate the agent's own account as that role:

```
# TYPE  DATABASE  USER               ADDRESS  METHOD
local   all       kloudview_monitor           peer map=kloudview
```

and in `pg_ident.conf`:

```
# MAPNAME    SYSTEM-USERNAME  PG-USERNAME
kloudview    kloudview        kloudview_monitor
```

`kloudview` is the account the agent's systemd unit runs as. Reload with `SELECT pg_reload_conf();` — no restart is needed for either file.

### Why the grant is not optional

A role without `pg_monitor` is not refused. It is answered, and the answer looks like a reading. Measured on PostgreSQL 17 against a streaming primary and standby, a role with only `LOGIN`:

- was answered one row from `pg_stat_replication` carrying the standby's `application_name`, with `state`, `sync_state` and every LSN `NULL`;
- was answered one row of `NULL`s from `pg_stat_wal_receiver` on the standby;
- was answered correctly by `pg_control_system()` and `pg_database_size()`, which it may read.

Taken at face value that is a cluster with a complete identity, a real size, and a standby whose every figure happens to be absent. So the agent asks first whether the role may read the statistics at all, and a role that may not makes the whole cluster `unreadable` for `no-permission`, naming `pg_monitor` in the detail. Nothing is reported from a cluster whose answers cannot be trusted.

### Read-only

The session is opened with `default_transaction_read_only=on`, so the server itself refuses a write on it. Read-only is a property of the connection and not a promise about the agent's SQL. Every statement goes through the extended query protocol, which carries exactly one statement, and no value from the declaration is ever part of a statement.

### What is never read

`primary_conninfo` holds the replication password on most installations, and `pg_stat_wal_receiver.conninfo` is that string as written. Neither is selected. The agent asks `current_setting('primary_conninfo') <> ''`, which the server evaluates and answers with one boolean, so the password never crosses the socket. `archive_command` is treated the same way: on a host archiving to object storage it is the line that holds the repository key, so only `archive_mode` is read.

## Reading a standby's position

The obvious measure of replication lag, `now() - pg_last_xact_replay_timestamp()`, is wrong on an idle primary. That timestamp is the time of the last transaction *replayed*, and a primary writing nothing produces none, so the figure grows without bound on a standby that is byte-for-byte current. Measured on a real pair: two seconds after the last write the standby reported an age of 2.0 s and climbing, with receive and replay positions identical.

Worse, the figure that looks like the fix is ambiguous too. A standby cut off from its primary also reports nothing waiting to be replayed, because nothing is arriving. Measured with the primary stopped: `pendingReplayBytes` 0, receive and replay LSNs equal, `primary_conninfo` still set — the same reading as a perfectly current standby.

So three facts are reported side by side, and a reader needs all three:

| Reading | What it settles |
|---|---|
| `pendingReplayBytes` | Receive LSN minus replay LSN. Zero means everything received has been applied. |
| `upstream.connected` | Whether `pg_stat_wal_receiver` has a row, which it has only while a receiver process is running. This is what separates "caught up" from "cut off". |
| `lastTransactionReplayAt` and its age | Reported as the timestamp it is, so a reader can see a large age and zero pending bytes at once. `null`, not an old time, on a standby that has replayed no transaction since it started. |

`pendingReplayBytes` can be negative for a moment after a standby starts: recovery replays the WAL already on disk before the receiver has written anything. It is reported as it is, because a floor would hide that the receiver has not started.

`upstream.lastMessageReceiptAt` moves on the keepalive interval, which is `wal_sender_timeout / 2` and so 30 seconds by default. It is not a freshness signal at a finer grain than that.

## Backups

Only fixed commands with fixed arguments are run. There is no shell, and no command or argument comes from the declaration. The binary is taken from a fixed list of absolute paths in the agent, never from `PATH`, so a writable directory on the search path cannot substitute one. A tool that is not installed is reported as `tool-absent`, which reads differently from every other failure because it is the one that is not an incident.

Nothing in this collection may start, change, expire, verify or delete a backup. Only `pgbackrest info --output=json` and `restic snapshots --json` are ever run.

What an operator must grant:

- **pgBackRest** with a local repository: the repository is usually `postgres:postgres` and mode `0750`, so the agent account needs the `postgres` group — `usermod -aG postgres kloudview`. The agent's own privileges are not widened for this; the group is granted by the operator and only the operator.
- **restic**: read access to the repository file and the password file. The agent reads neither; it passes the paths to restic, which reads them as the agent account.

### The result file

For a backup product KloudView does not read directly, any tool or script can write a small versioned JSON document after a run and declare it with `tool: "result-file"`.

```json
{
  "version": 1,
  "source": "tape",
  "id": "2026-12-29-nightly",
  "type": "full",
  "startedAt": "2026-12-29T01:00:00Z",
  "finishedAt": "2026-12-29T01:42:11Z",
  "result": "succeeded",
  "error": "",
  "sizeBytes": 824633720832,
  "covers": { "paths": ["/srv/ledger"], "database": "ledger" },
  "location": { "site": "dr-busan", "medium": "lto9" },
  "deletable": false,
  "verification": { "result": "passed", "at": "2026-12-29T02:10:00Z" }
}
```

`source` must match the declared name, so a file copied to the wrong path is refused rather than reported under another source's name. `location` is the one thing only the site can say: a copy on the same disk as the thing it protects is not a disaster recovery copy. `deletable` is absent rather than `false` when nothing said, because "nothing said" and "no" are different.

The file's own timing is reported separately from whether it could be read:

| | |
|---|---|
| missing, malformed, too large, no permission | `unreadable`, with the reason. There is no content to date. |
| read, finished inside `maxAgeSeconds` | `current` |
| read, finished before that window | `stale` — evidence of a backup that stopped running |
| read, finished after the agent's clock | `future-dated` — a clock is wrong, so no time in the file can be trusted |
| read, no finish time | `undated` |

`tools/backup-result/kloudview-backup-result.sh` writes one of these from a few lines of shell after a backup command. It needs no `jq` and writes atomically, so a reader never sees half a document.

## The agent's sandbox

The unit runs as the unprivileged `kloudview` account under `ProtectSystem=strict`, `ProtectHome=true`, `PrivateTmp=true` and `NoNewPrivileges=true`. For this collection that means:

| | |
|---|---|
| Readable by default | `/etc/kloudview/protection.json`; a PostgreSQL socket under `/var/run/postgresql` or `/run/postgresql`; a result file under `/var/lib`, if its own mode permits. |
| **Not** readable | A socket under `/tmp`. `PrivateTmp=true` gives the agent its own `/tmp`, so a cluster whose `unix_socket_directories` is the default `/tmp` on a source build is unreachable. Declare `/var/run/postgresql`, or add it to the cluster's `unix_socket_directories`. |
| Granted by the operator | The `postgres` group, for a pgBackRest repository or a result file the database account owns. |

Nothing here widens the agent's own privileges. The unit is unchanged, and every additional access is a group an operator grants on purpose.

## Timing

A round runs every two minutes, measured from the end of the last one, on a goroutine of its own. Each source is cut off after 15 seconds. The heartbeat, metrics and inventory never wait on a round: the agent's loop reads only rounds that have finished, so a wedged database or a repository behind a slow WAN link cannot make the node look down. Every finding carries the time it was taken, so a report that is three minutes old says so.

## What has been proven against the real thing

Worth knowing before this is trusted at a site, because the readings are not all equally well tested.

| Reading | Proven against |
|---|---|
| Every PostgreSQL reading | A real primary and a real standby, 17.2, in the test suite. Caught up, behind, idle-and-caught-up, standby stopped, upstream gone, archiving failing, and permission denied are each a test that starts real clusters. |
| The result file, and the example script | Real files and the real script, including an unreadable one, an oversized one, and every malformed shape. |
| The declaration permission check | Real files and real directories, both refused and accepted. |
| The command runner | Real processes, proving no shell expands an argument. |
| **pgBackRest** | **Captured output only.** Neither pgBackRest nor restic was installed where this was built, so the parsing of their JSON comes from their documented output, not from a run. The argv is asserted, and the commands are read-only by inspection, but the first site to install this is the first to run them. |
| **restic** | **Captured output only.** As above. `--repository-file` needs restic 0.9.6 or newer. |

Before relying on either tool's readings, run the agent once on a host that has it and compare the report against the tool's own output.

## Where it goes

The agent advertises the `protection` capability and posts to `POST /api/v1/agents/{id}/protection`. An agent too old to report is distinguishable from a node with nothing to protect by that capability alone, which is why it is advertised whether or not a declaration exists.

The server keeps the latest report per node and a bounded history of the times its state changed. See [docs/api.md](api.md) for the read route.
