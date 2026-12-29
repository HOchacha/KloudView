# Backup result files

A KloudView agent reports what it would take to recover a service on its
node. For pgBackRest and restic it asks the tool directly. For every other
backup product, and for the shell scripts and tape jobs that banks actually
run, it reads a **result file**: a small versioned JSON document the job
writes after each run.

`kloudview-backup-result.sh` writes one in a few lines of POSIX shell. It
needs no `jq`, and it writes the document under a temporary name and moves
it into place, so the agent never reads half of one.

```sh
started=$(date -u +%Y-%m-%dT%H:%M:%SZ)
if tar -cf /mnt/tape/share.tar /export/share; then result=ok; else result=failed; fi
kloudview-backup-result.sh \
  --out /var/lib/kloudview/backup-result/tape-nightly.json \
  --source tape-nightly \
  --started "$started" \
  --finished "$(date -u +%Y-%m-%dT%H:%M:%SZ)" \
  --result "$result" \
  --size "$(stat -c %s /mnt/tape/share.tar)" \
  --path /export/share \
  --site dr-site-b --medium tape \
  --deletable no
```

## The document

```json
{
  "version": 1,
  "source": "tape-nightly",
  "id": "JOB-20261227-0001",
  "type": "full",
  "startedAt": "2026-12-27T22:00:11Z",
  "finishedAt": "2026-12-27T22:41:03Z",
  "result": "ok",
  "error": "",
  "sizeBytes": 824633720832,
  "covers": {"paths": ["/export/share"], "database": "corebank"},
  "location": {"site": "dr-site-b", "medium": "tape"},
  "deletable": false,
  "verification": {"result": "passed", "at": "2026-12-27T23:05:00Z"}
}
```

| Field | Required | Meaning |
| --- | --- | --- |
| `version` | yes | `1`. The agent reads this version and refuses any other rather than guessing at it. |
| `source` | yes | The name `/etc/kloudview/protection.json` gives this source. A file naming anything else is refused. |
| `id` | no | Your own name for this copy: a job number, a tape barcode, a snapshot id. Defaults to `source`. |
| `type` | no | Your own word for the kind of copy: `full`, `incremental`, whatever you call it. |
| `startedAt` | no | RFC 3339 in UTC. |
| `finishedAt` | no | RFC 3339 in UTC. This is what the age of the evidence is measured from. |
| `result` | yes | Your own word for how the run ended: `ok`, `failed`, `partial`. |
| `error` | no | What went wrong, in your tool's words. |
| `sizeBytes` | no | How big the copy is. |
| `covers.paths` | no | Absolute paths this copy would restore, at most 16. |
| `covers.database` | no | The database this copy would restore. |
| `location.site` | no | Where the copy is, in your own words. A copy on the same disk as the thing it protects is not a disaster recovery copy, and only you can say which is which. |
| `location.medium` | no | `tape`, `nfs`, `s3`, `usb`. Yours. |
| `deletable` | no | Whether this copy may be removed. Leaving it out means nothing said, which is not the same as `false`. |
| `verification.result` | no | `passed`, `failed` or `none`. A backup nobody has read back is not known to restore. |
| `verification.at` | no | When it was verified. |

A field the agent does not know refuses the whole document: `version` is how
the format grows, so a writer that needs a new field waits for a version
that has it rather than adding it quietly.

## How the agent dates it

The declaration gives each result file a window, `maxAgeSeconds`, which
defaults to 26 hours so a nightly job that ran two hours late is still
current and one that did not run at all is stale by the next morning. From
`finishedAt` and that window the agent reports one of:

- `current` — finished inside the window.
- `stale` — finished before it. A job that should run nightly and last
  wrote three days ago is evidence of a backup that stopped.
- `future-dated` — finished after the agent's own clock. A clock somewhere
  is wrong, so no time in the file can be trusted.
- `undated` — no `finishedAt`, so the age is unknown.

None of these is a verdict. The agent reports the fact and the window it
was measured against; whether the node is protected well enough is decided
elsewhere, from this evidence.

A file that is missing, unreadable, over 256 KiB or malformed is reported as
an unreadable reading with that reason, because there is no content to date.

## What declares it

The agent reads only what the host declares, in a root-owned file at
`/etc/kloudview/protection.json`. The server never sends it: a compromised
server must not be able to point an agent at new files, commands or
databases.

```json
{
  "version": 1,
  "postgres": [
    {
      "name": "core-banking",
      "socketDir": "/var/run/postgresql",
      "port": 5432,
      "database": "corebank",
      "user": "kloudview"
    },
    {
      "name": "card-ledger",
      "host": "192.0.2.17",
      "port": 5433,
      "database": "cardledger",
      "user": "kloudview"
    }
  ],
  "backups": [
    {
      "name": "core-banking",
      "tool": "pgbackrest",
      "stanza": "corebank",
      "configPath": "/etc/pgbackrest/pgbackrest.conf"
    },
    {
      "name": "file-share",
      "tool": "restic",
      "repositoryFile": "/etc/kloudview/restic-repository",
      "passwordFile": "/etc/kloudview/restic-password"
    },
    {
      "name": "tape-nightly",
      "tool": "result-file",
      "path": "/var/lib/kloudview/backup-result/tape-nightly.json",
      "maxAgeSeconds": 93600
    }
  ]
}
```

```sh
install -o root -g root -m 0644 protection.json /etc/kloudview/protection.json
```

Give a pgBackRest source its `stanza`. Without one, `pgbackrest info`
answers for every stanza it knows and the agent reports all of their copies
under the one declared name.

The file and every directory above it must be owned by `root` and writable
by nobody else, or the agent refuses to read it at all and reports that it
refused. A declaration someone else can replace is a declaration someone
else can write.

What the format cannot say is as much of it as what it can. There is no
command, no command string, no SQL, no flag text and no password anywhere
in a declaration. A backup source names a tool the agent already knows how
to run and the paths that tool needs; nothing a value could hold will make
the agent run something else. The agent reads `passwordFile` and
`repositoryFile` never: it hands the paths to restic, which is restic's own
way of being told.
