# Recovery evidence

The agent reads what would be needed to recover a service on its node: the state of PostgreSQL replication and of the backups that have been taken. It reports facts and never a verdict. Nothing here says whether a node is protected well enough; that judgement is made from this evidence and is not part of this collection.

This page is about knowing beforehand. For the day a server does not answer, see [Switching to the recovery site](disaster-switch.md).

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
  "mysql": [
    {
      "name": "card-switch",
      "socket": "/var/run/mysqld/mysqld.sock",
      "user": "kloudview_monitor"
    }
  ],
  "backups": [
    { "name": "ledger-pitr", "tool": "pgbackrest", "stanza": "ledger" },
    { "name": "files", "tool": "restic", "repositoryFile": "/etc/restic/repo", "passwordFile": "/etc/restic/password" },
    { "name": "card-switch", "tool": "xtrabackup", "directory": "/var/backups/mysql" },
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
| `mysql[].name` | The name this server's readings are labelled with. Same grammar as `postgres[].name`, and the two share one name space: a name used by a PostgreSQL entry may not be reused by a MySQL one, because the report keys its databases by name. |
| `mysql[].socket` | Absolute path of the local socket file. Preferred, and for the same reason: see [MySQL and MariaDB](#mysql-and-mariadb). |
| `mysql[].host` | Used only when `socket` is empty. |
| `mysql[].port` | 1 to 65535, 3306 by default. |
| `mysql[].user` | The least-privilege account. There is no password field and no password file: see [Why there is no password](#why-there-is-no-password). |
| `backups[].tool` | `pgbackrest`, `restic`, `xtrabackup` or `result-file`. |
| `backups[].stanza` | pgBackRest stanza. |
| `backups[].configPath` | pgBackRest configuration file, absolute. |
| `backups[].repositoryFile`, `backups[].passwordFile` | restic, absolute. The agent passes the paths to restic and never reads their contents. |
| `backups[].directory` | Where XtraBackup or mariabackup leaves its copies, one subdirectory each, absolute. The whole of what this tool is told: no command, no server, no credential. |
| `backups[].path` | The result file to read, absolute. |
| `backups[].maxAgeSeconds` | How old a result file may be before it is reported as stale. 93600 (26 hours) by default, which covers a nightly run that drifted. |

There is no `mysql[].database`. The one reading it would serve is the database's size, and `information_schema.tables` shows only the tables the account may see, so a least-privilege account would be answered nought bytes by a two-terabyte database. A figure that is wrong in the safe-looking direction is worse than no figure, so there is none.

At most sixteen databases across both engines together, so that the worst round this agent can take stays inside the [timing](#timing) the server's staleness limit is derived from.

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

### MySQL and MariaDB

The same rule holds and is harder to keep: the agent holds no database credential here either. MySQL and MariaDB have no peer authentication, so what stands in for it is a socket authentication plugin, which authenticates the operating system account connecting over the local socket.

**MySQL** does not ship the plugin loaded. Load it on **every server in the topology**, then create the account:

```sql
-- On every server, including every replica. See below for why.
INSTALL PLUGIN auth_socket SONAME 'auth_socket.so';

CREATE USER 'kloudview_monitor'@'localhost' IDENTIFIED WITH auth_socket AS 'kloudview';
GRANT REPLICATION CLIENT, PROCESS ON *.* TO 'kloudview_monitor'@'localhost';
GRANT SELECT ON performance_schema.* TO 'kloudview_monitor'@'localhost';
```

**MariaDB** builds `unix_socket` in and needs no `INSTALL PLUGIN`, and its privilege names are not MySQL's:

```sql
CREATE USER 'kloudview_monitor'@'localhost' IDENTIFIED VIA unix_socket USING 'kloudview';
GRANT BINLOG MONITOR, REPLICA MONITOR, PROCESS ON *.* TO 'kloudview_monitor'@'localhost';
```

`kloudview` in both is the account the agent's systemd unit runs as; `AS` and `USING` are each engine's spelling of the same mapping, and both engines do support it, so the database account can be called what this product calls it rather than being named after the operating system user.

**Grant them in that order, plugin before account.** `CREATE USER ... IDENTIFIED WITH auth_socket` replicates like any other statement. Create the monitoring account on a source whose replicas have not loaded the plugin and every one of them stops its applier with error 1524, `Plugin 'auth_socket' is not loaded`, on that statement. A monitoring account that breaks replication is the worst possible way to begin watching whether replication works. This is not hypothetical: it is what happened the first time this product's own test harness stood a pair up, and the harness now loads the plugin as part of starting a server for exactly that reason.

**`REPLICATION CLIENT` is not the same privilege on the two engines.** On MariaDB it is an alias for `BINLOG MONITOR`, which reaches `SHOW BINLOG STATUS` and `SHOW BINARY LOGS` and **does not reach `SHOW REPLICA STATUS`**. Granting MySQL's line verbatim on MariaDB fails on precisely the statement that matters most, and fails by being answered: `SHOW GRANTS` will show the account holding `BINLOG MONITOR` and look correct. `REPLICA MONITOR` is what reads a replica's status, and MariaDB renames it to `SLAVE MONITOR` when it echoes it back.

`PROCESS` is granted for one reading: which replicas are connected to a source. It is the counterpart of what `pg_monitor` already carries on PostgreSQL — `pg_read_all_stats` shows every user's `pg_stat_activity.query` — so it widens nothing this product did not already ask for.

#### What this product refuses to ask for

A source can be asked outright which servers replicate from it, and on both engines the answer costs too much:

| Statement | Privilege it needs | What that privilege is |
|---|---|---|
| `SHOW REPLICAS` (MySQL) | `REPLICATION SLAVE` | Permission to stream the binary log: every row of every table, continuously. |
| `SHOW SLAVE HOSTS` (MariaDB) | `REPLICATION MASTER ADMIN` | An administrative privilege over replication. |

Neither is worth a replica's UUID, so neither is in the grant above. The statement is still attempted — a site that has granted it for its own reasons gets the fuller answer — and where it is refused the agent falls back to reading which binary log senders are connected, from `performance_schema.threads` on MySQL and `information_schema.PROCESSLIST` on MariaDB. That says a replica is connected and from where, and never which server it is.

What the fallback must never do is come back empty. A source with a replica reported as a source with none is the kind of wrong this product exists to prevent, so where the list could not be read the reason travels with it, in `primary.standbysReason`. An empty list beside a reason means *nobody told us*; an empty list with no reason means *this server has no replicas*. MariaDB also counts its connected replicas in `Slaves_connected`, which needs no privilege at all, so even an account that may read nothing else can still say the list is not empty.

The cost of that refusal is real and is stated rather than hidden: with the documented grant, a source names its replicas by the address they connect from and not by which server each one is. Where a group has more than one replica of one source, the server cannot tie a reading of a particular replica to the source's view of it.

#### Why there is no password

The declaration has no `password` and no `passwordFile`, and the client in this agent is built so that it cannot send one: it is a hand-written implementation of the MySQL protocol whose handshake writes an empty authentication response, and whose answer to any plugin that would need a secret is to refuse the connection and name the plugin in the reason. A server that asks for `mysql_clear_password`, or for the full `caching_sha2_password` exchange, is reported `unreadable` rather than answered.

This was a decision, and the alternative was a root-owned file readable only by the agent. It was not taken:

- The stated invariant of this whole collection is that the agent holds no database credential. There is nothing to steal from the agent and nothing it could log. A password file would end that, on every node this product is installed on, to serve a case no site has asked for.
- A credential on all of an estate's nodes is a credential in all of an estate's backups, configuration management, and disk images.
- Socket authentication is strictly better where it is available, and it is available on both engines.

A site that can only be reached with a password reports `unreadable` with a reason naming what would fix it. If such a site appears, the shape that would be added is a root-owned `0400` file read by the agent at connect time and never logged — **never** a password on a command line, where it is visible in `/proc`, and never one in the environment, where it is visible to anything that can read the process.

### Read-only

The session is opened with `default_transaction_read_only=on`, so the server itself refuses a write on it. Read-only is a property of the connection and not a promise about the agent's SQL. Every statement goes through the extended query protocol, which carries exactly one statement, and no value from the declaration is ever part of a statement.

### What is never read

`primary_conninfo` holds the replication password on most installations, and `pg_stat_wal_receiver.conninfo` is that string as written. Neither is selected. The agent asks `current_setting('primary_conninfo') <> ''`, which the server evaluates and answers with one boolean, so the password never crosses the socket. `archive_command` is treated the same way: on a host archiving to object storage it is the line that holds the repository key, so only `archive_mode` is read.

On MySQL and MariaDB the same shape of hazard is in different places, and the readings are chosen field by field rather than taken whole:

- `SHOW REPLICA STATUS` returns both `Source_Host` and `Source_User`. The host is reported, as `pg_stat_wal_receiver.sender_host` is for PostgreSQL, because an operator needs to know which server a replica follows. **`Source_User` is dropped**: the account replication runs as is half of a credential and answers no question a verdict turns on.
- `mysql.slave_master_info` holds the replication password. It is never selected, and nor is `mysql.user` or `mysql.global_priv`.
- **A replica hands the account back inside its own error text**, and dropping `Source_User` does nothing about that on its own. Both engines write the replication account into `Last_IO_Error` whenever a connection is refused, which is the commonest reason a replica is broken and so the commonest reading this product will ever take. Measured on MySQL 8.4.13 and MariaDB 11.8.10:

  What MySQL 8.4.13 wrote, measured by taking a working pair and changing the password out from under the replica — the account appears twice, in two different spellings:

  ```
  Error connecting to source 'kvrepl@127.0.0.1:36989'. This was attempt 1/10, with a
  delay of 60 seconds between attempts. Message: Access denied for user
  'kvrepl'@'localhost' (using password: YES)
  ```

  and MariaDB 11.8.10, which words the same failure differently — a third shape neither the code nor its fixtures knew about, handled correctly because the rule does not try to know:

  ```
  error connecting to master 'kvrepl@127.0.0.1:35251' - retry-time: 60
  maximum-retries: 100000 message: Access denied for user 'kvrepl'@'localhost'
  (using password: YES)
  ```

  and what reaches the report:

  ```
  Error connecting to source [account]. This was attempt 1/10, with a delay of 60
  seconds between attempts. Message: Access denied for user [account] (using
  password: YES)
  ```

  Every whitespace-separated word in `Last_IO_Error` and `Last_SQL_Error` holding an `@` is replaced with `[account]` before the text reaches the report. The message is the server's own prose and there is no grammar to parse, so no attempt is made to understand it: a scrubber that knew only `'user'@'host'` and `user@host` would leak the next shape either engine grows. The error **number** is always reported, the rest of the sentence survives, and so does `using password: YES`, which is not a credential but the fact that one was offered — often the only clue which of two misconfigurations an operator is looking at. The cost of the rule being blunt is a lost hostname in a sentence that still names the error.
- Settings and status counters are read from a fixed allowlist of names, which is passed to the server as the names to return rather than used to filter what comes back, so a setting nobody listed never crosses the socket. No reading is `SHOW VARIABLES` whole.
- An XtraBackup metadata file records `tool_command`, the command line the operator ran, which carries `--password=` on many sites. It is not read, not logged and not reported.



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

## Reading a MySQL or MariaDB replica's position

`Seconds_Behind_Source` is the figure every monitoring system reaches for and the one most likely to mislead a reader of this report. Measured on MySQL 8.4.13 and MariaDB 11.8.10, against a real source and replica, in each case that matters:

| Case | What it reads | What that means |
|---|---|---|
| Healthy, source being written to | `0` | True. |
| Healthy, source idle | `0` on MariaDB; on MySQL 8.4.13 it was measured at **`13`** on a replica that was byte-for-byte current | An idle source writes no transactions, so there is nothing recent to compare against, and MySQL goes on counting from the last one. |
| Receiving thread stopped | **`NULL`** on MariaDB. On MySQL 8.4.13 it kept returning a figure, measured at **`13`** in one run and **`0`** in another | This is the worst of the lot, and worse than `NULL`: a replica that is **cut off entirely** reports a small, plausible lag, and in one run of this repository's own end-to-end test it reported being exactly **0 seconds behind**. Nothing in the figure says the replica is receiving nothing. |
| Applier stopped on an error (duplicate key, 1062) | `NULL` on both engines in earlier measurement; the replica is instead shown to be holding **4 transactions** on MySQL and **3** on MariaDB that it has received and not applied | The reading that would say how far behind it is disappears at the moment it starts mattering, and the transaction count is what does not. |
| Delayed replica, 30 s delay | Climbs `0, 5, 10, … 30` and resets | A replica working perfectly reports its whole delay as lag. |

The receiving-thread row is why `upstream.connected` — read from the thread's own state, not inferred from any figure — is the gate, and why no verdict in this product is ever placed from `Seconds_Behind_Source`. A reader who treated a small figure as a small lag would call a severed replica current.

So what it can prove is narrow: that the transaction this replica applied *last* was written on its source about this long ago, by the replica's own clock against a timestamp its source wrote. What it cannot prove is most of what people read into it — it is measured against what the replica has *received* and not against what the source has written, so a replica whose receiving thread has fallen behind applies what little it has promptly and reports a small figure while being far behind.

Nothing in a verdict places a recovery point from it alone. These are read beside it:

| Reading | What it settles |
|---|---|
| `applier.ioThread`, `applier.sqlThread` | The server's own words: `Yes`, `No` or `Connecting`. Kept as words, because `Connecting` is neither of the other two: a replica that is retrying is not cut off for good and is not receiving either. With the receiving thread stopped this is the **only** in-band evidence, because the transaction sets freeze rather than diverge — nothing was received. |
| `applier.pendingTransactions` | What has been received and not yet applied, counted from the replica's own two transaction sets. With the applier stopped these do diverge, and this is the figure that shows it. |
| `applier.received` against the source's `primary.gtid` | The only reading that measures a replica against its source. Neither engine has a counterpart of `pg_stat_replication.replay_lag`: a source can say which replicas are connected and **nothing at all** about where any of them has got to. |
| `applier.delaySeconds`, `applier.remainingDelaySeconds` | What separates a deliberately delayed replica from a broken one. The first is static; the second counts down and is `null` when nothing is being held back. |
| `upstream.lastMessageReceiptAt` | MySQL only, from `performance_schema.replication_connection_status`. A heartbeat received proves the source was alive at that moment. |

Distances are in **transactions**, not bytes or seconds. Nothing in either engine says how many bytes lie between two global transaction identifiers, and nothing anywhere says how large a transaction is, so the two units are carried in separate fields rather than one field with a unit beside it — a distance read in the wrong unit is exactly the mistake this product cannot afford.

### What MariaDB does not have

| MySQL | MariaDB | Consequence |
|---|---|---|
| `@@server_uuid` | nothing equivalent | Identity is `@@server_id`, which an operator sets and can set wrongly. |
| `@@gtid_mode`, `@@super_read_only` | neither | Reported as *this engine has no such setting*, which is not the same answer as *off*. |
| `performance_schema.replication_connection_status` | the table does not exist | **A MariaDB replica has nothing that places its recovery point in time on its own.** It counts heartbeats without timing them. The fix is to declare its source as well, where the two readings together place it; until then such a replica is reported with its recovery point `unknown`, and the verdict says so. |
| `Executed_Gtid_Set`, `Retrieved_Gtid_Set` in replica status | `Gtid_IO_Pos`, and `@@gtid_slave_pos` | Read from those instead. |
| `Auto_Position`, `1` or `0` | `Using_Gtid`, one of `No`, `Slave_Pos`, `Current_Pos` | Not a boolean. Read as one, every MariaDB replica in the field reports that it does **not** follow identifiers, which is the opposite of the truth for the two values that are not `No`. |
| `binlog_expire_logs_seconds`, 2592000 by default | `expire_logs_days`, **0** by default | Nought means *keep every file ever written*, not *expire after no time*. So the retention and whether the server purges at all are reported as two things, and a MariaDB server out of the box reports a retention that does not expire. |
| `SOURCE_DELAY` | `MASTER_DELAY` | Only matters to the test harness; the agent reads the resulting state, not the statement. |

MariaDB also ships `performance_schema=0` by default, where all of its five replication tables return **zero rows** — which looks exactly like replication not being configured. The agent reads none of them on MariaDB for that reason.

### Statement dialects

MySQL 8.4 removed the old spellings and MariaDB 11.8 never had the new ones, so each statement is tried in both forms and the engine's own parse error, 1064, is what selects the other. The agent does no version arithmetic to decide: a server that refuses one spelling is asked the other.

MariaDB accepts `SHOW REPLICA STATUS` as a pure alias and **answers it with the old column names** — `Slave_IO_Running`, `Seconds_Behind_Master`, `Master_Host`. A reader that asks for `Replica_IO_Running` is answered nothing while the statement itself succeeds, which is why every column in this agent is read by name with both spellings given.

## Backups

Only fixed commands with fixed arguments are run. There is no shell, and no command or argument comes from the declaration. The binary is taken from a fixed list of absolute paths in the agent, never from `PATH`, so a writable directory on the search path cannot substitute one. A tool that is not installed is reported as `tool-absent`, which reads differently from every other failure because it is the one that is not an incident.

Nothing in this collection may start, change, expire, verify or delete a backup. Only `pgbackrest info --output=json` and `restic snapshots --json` are ever run. For XtraBackup and mariabackup nothing is run at all: both tools write their own account of a copy beside it, and reading a file needs no command and no credential.

What an operator must grant:

- **pgBackRest** with a local repository: the repository is usually `postgres:postgres` and mode `0750`, so the agent account needs the `postgres` group — `usermod -aG postgres kloudview`. The agent's own privileges are not widened for this; the group is granted by the operator and only the operator.
- **restic**: read access to the repository file and the password file. The agent reads neither; it passes the paths to restic, which reads them as the agent account.
- **XtraBackup and mariabackup**: read access to the declared directory and to the two small metadata files inside each copy. A copy directory is usually `mysql:mysql`, so the agent account needs the `mysql` group — `usermod -aG mysql kloudview`. Nothing else: the data files themselves are never opened.

### A copy that will not start

The declared directory holds one subdirectory per copy, and in each the two documents the tool wrote: `xtrabackup_checkpoints` and `xtrabackup_info`, or `mariadb_backup_checkpoints` and `mariadb_backup_info`, which MariaDB writes instead from **11.1** onward with the same grammar. Both spellings are read, because a MariaDB upgrade changes the names and leaves the copies taken before it where they are.

`backup_type` in the checkpoints document is why this reader exists. A copy that has been taken and not prepared is a complete directory of data files with the redo log written beside them and not applied, so InnoDB refuses to open it. On disk it is the same size, the same shape and the same files as a copy that would start.

| `backup_type` | `copies[].xtrabackup.prepared` | What it means for a recovery |
|---|---|---|
| `full-backuped` | `false` | A whole copy that nobody has prepared. There is no recovery an operator could perform from it today. |
| `log-applied` | `true` | The redo log has been applied. Necessary, and not sufficient: the copy still has to be whole, decompressed and decrypted. |
| `full-prepared` | `true` | Read as prepared on belief, not on documentation: MariaDB's page documents only `log-applied` for a prepared copy and does not mention this word. Harmless if wrong in either direction — a word that is never written is never read, and a prepared copy this reader failed to recognise would report `prepared` absent, which the verdict reads as promising less. |
| `incremental` | `false` | Needs its base and every incremental between, applied in order. |
| anything else | absent | A word from a release this agent was not written against. It claims nothing, because reading an unknown word as prepared would report a copy as better than it is. |

`from_lsn` and `to_lsn` are reported for every copy, which is how a chain is checked: an incremental's `from_lsn` is its base's `to_lsn`, so a chain with a copy gone from the middle is one no copy ends where the next begins. The verdict reads them: `copy.chain-broken` fires on an incremental that starts at a number no copy beside it ends at, so an orphan stops being judged as though its base were there. It is the counterpart of pgBackRest's `copy.base-missing`, and it asks the question differently because XtraBackup names no base — where pgBackRest's check is whether a copy with the right label is present, this one is whether any copy ends where this one starts. See [Readiness verdicts](dr-readiness.md#an-incremental-copy-that-starts-nowhere). `compressed`, `encrypted` and `partial` each say the copy cannot be restored as it stands even where `prepared` is true. `binlog_pos` gives the file, offset and identifier set the copy ends at, which is what makes a point between two copies reachable. Its shape was the least certain thing here and is now **read from both tools' source**: Percona builds the line in `storage/innobase/xtrabackup/src/backup_mysql.cc` and mariabackup in `extra/mariabackup/backup_mysql.cc`, and both write the labelled form `filename '<file>', position '<offset>'`, appending `, GTID of the last change '<set>'` only when GTIDs are on. The reader's pattern makes that last clause optional, so a site running without GTIDs reports the file and the offset and no identifier set, which is what it has. The bare space-separated form that MariaDB's page shows, `mariadb-bin.000096 568 0-1-2`, belongs to the separate `xtrabackup_binlog_info` file and not to this line — the same fact written a second time, which is the file this reader deliberately does not read.

**`tool_command` is never read.** It is the command line the operator ran, and on a great many sites it carries `--password=`. It is not read into the report, not logged, and not quoted in any detail; the guard is an allowlist of keys, so a value this agent does not read never reaches a variable at all. Its binary log coordinates are the only part of that document's unlisted lines that is reported, and they are coordinates rather than secrets.

A metadata file that is truncated, carries a figure that is not a number, or is over its cap makes the **whole source** `unreadable`. One copy this agent could only half read is not a shorter list of copies: the other copies are readable, so reporting them would be reporting a source that looks smaller and healthy. A subdirectory holding neither document is not a copy and is not a failure, because a backup directory is often a mount point and `lost+found` is in it.

**`xtrabackup_binlog_info` is not read.** Both tools also write the binary log coordinates into a file of their own beside the copy, and the `binlog_pos` line of the info document says the same thing. One source of a fact is read rather than two, because two that could disagree is reader load for nothing and a question nobody wants to answer at three in the morning. A site that keeps the separate file and deletes the info document gets a copy read as malformed rather than a copy read from the other file, and a site whose tooling writes **only** the separate file gets a copy with no binary log coordinates at all — the reader is silent about that rather than failing, so the copy reads as a copy that recorded none.

`start_time` and `end_time` are a wall clock with no zone on them, so they are read in the zone of the host the agent runs on, which is the host that wrote them. Read as UTC instead, a copy on a node east of UTC would look fresher than it is, by the offset.

**Where that is wrong and this product cannot tell**: a copy directory on an NFS mount written by a host in another zone is read in the reading host's zone, and nothing in either document says which zone wrote it — there is no zone, no UTC marker and no second timestamp to cross-check against. The error is the offset between the two zones, and the direction decides whether it is dangerous:

| The host that wrote the copy | The copy reads as | |
|---|---|---|
| **east** of the agent | **fresher** than it is | **not safe**: this is a verdict better than the truth, by the offset |
| **west** of the agent | **older** than it is | safe: the verdict understates how fresh the copy is, and an understated verdict is the one this product is built to prefer |

Worked through, because the direction is easy to get backwards and was got backwards twice while this was being written. A copy whose metadata says `22:41:12`, read by an agent in UTC: a writer in KST finished it at 13:41Z and the agent reads 22:41Z, **nine hours later than it happened**; a writer in EST finished it at 03:41Z the next day and the agent reads 22:41Z, five hours earlier than it happened.

There is no evidence here to fix it with, so it is written down rather than guessed at. A site that keeps copies from several zones on one mount should expect freshness to be out by the offset, and should care most about the copies written to the **east** of the node that reads them.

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
| Every MySQL and MariaDB reading | A real source and a real replica, **MySQL 8.4.13** and **MariaDB 11.8.10**, in the test suite. Official upstream Linux tarballs, checksum and signature verified, unpacked and run as an unprivileged user in temporary directories — no system package was installed and no database already on the host was touched. Healthy and busy, idle, receiving thread stopped, applier stopped on a real duplicate-key error, far behind, deliberately delayed, following the wrong server, permission denied, binary log off, socket absent, and an account the server does not have are each a test that starts real servers. |
| The result file, and the example script | Real files and the real script, including an unreadable one, an oversized one, and every malformed shape. |
| The declaration permission check | Real files and real directories, both refused and accepted. |
| The command runner | Real processes, proving no shell expands an argument. |
| **pgBackRest** | **Run for real, 2.60.2.** The restore drill's live tests build a stanza, take a backup and restore it, so `info --output=json` and the restore itself are both run and parsed against a real repository. The *evidence collection* here still only runs `info`, and that command's output is now read from a real one. |
| **restic** | **Run for real, 0.20.0.** `snapshots --json`, `ls --json`, `check --read-data-subset` and `restore` are all exercised by the restore drill's live tests against a real repository. `--repository-file` needs restic 0.9.6 or newer. |
| **XtraBackup and mariabackup** | **Both documents verified against the code that writes them; neither tool was run.** Neither is installed where this was built. The fixtures were first written from belief alone; they were then checked against MariaDB's published page, which **settled the checkpoints document** — the `key = value` grammar, `full-backuped`, `incremental` and `log-applied` verbatim, and the `mariadb_backup_*` names from 11.1 — and **found one value of the info document wrong**: `compressed` is written as the word `compressed` or as `N`, not as `Y`/`N`, so a compressed copy had been reporting compression as nothing-said, which beside `prepared` read as a copy that would restore. That is fixed and tested. The info document was afterwards read from the source that writes it, `backup_mysql.cc` in both trees, which **confirmed every key this reader reads, in both tools, and the exact `binlog_pos` grammar**, and showed the `compressed` wording is Percona's too rather than MariaDB's alone. Three things are still unconfirmed and each fails safe: `flushed_lsn` and the word `full-prepared`, neither of which the code read here writes — they come from the checkpoints writer and from the prepare run, not from the backup run — and `encrypted`, which Percona writes as `Y`/`N` and mariabackup does not write at all, so a MariaDB copy reports encryption as nothing-said rather than as absent encryption. No command is run, so there is no argv to assert. Comparing one real backup's two documents against `testdata/xtrabackup/` is still worth doing, and is now a far narrower check than it was: the grammar, the key names and the one value that mattered are settled, and what remains is the three words above. |

One caveat on the MySQL tarball's provenance, recorded because it is the kind of thing that should not be discovered later: the published MD5 matched and the detached GPG signature verified cryptographically, but Oracle's signing key declares an expiry of 2025-10-22 while the signature is dated 2026-11-10, and no refreshed key has been published. MariaDB's signature verified against a key that has not expired.

Before relying on either tool's readings, run the agent once on a host that has it and compare the report against the tool's own output.

## Where it goes

The agent advertises the `protection` capability and posts to `POST /api/v1/agents/{id}/protection`. An agent too old to report is distinguishable from a node with nothing to protect by that capability alone, which is why it is advertised whether or not a declaration exists.

The server keeps the latest report per node and a bounded history of the times its state changed. See [docs/api.md](api.md) for the read route.
