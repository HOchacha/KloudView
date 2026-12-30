# The actuator

The actuator is the root-owned helper that carries out the few things a recovery
has to do to a host. It restarts a service, starts one, holds one stopped so
nothing can start it again, promotes a PostgreSQL standby, and moves a service
address. Nothing else.

What it may do is decided by one root-owned file on the host,
`/etc/kloudview/actions.json`, and by nothing else. Neither the server nor the
agent can read that file or write it. Nothing is allowed until somebody with
root on the host writes into it.

This page is for the operator who installs it and writes that file. For the
other root-owned declaration, the one that says what the agent may read, see
[Recovery evidence](dr-protection.md). The two files are separate on purpose:
one grants reads and the other grants changes, and neither can widen the other.

## Why there is a second binary

The agent's unit runs it as the unprivileged `kloudview` account with
`NoNewPrivileges=true`. Under those settings systemd refuses it every verb that
changes a unit. A plain user running `systemctl restart` gets polkit's
"Interactive authentication required", which is a refusal and not a prompt,
because there is nobody at a terminal to answer it. This was confirmed on Ubuntu
24.04 with systemd 255, as a plain account under that unit's settings.

Reads still work. `systemctl is-active` and `systemctl show` answer an
unprivileged caller, which is why KloudView could always say a service was down
and could never do anything about it.

So service recovery needs a privileged helper. The agent must not be that
helper, because the agent is the process that talks to the network. An agent
that held this power would make a compromised server, or a compromised
connection to one, into root on every node.

The helper is a separate root-owned binary. It listens on a local unix socket,
answers the agent's account and root and no one else, and does nothing that
`/etc/kloudview/actions.json` does not already name.

## What a fully compromised agent account can still do

Assume the agent account is taken over completely. Say that plainly rather than
leave it to be inferred.

It can ask for any action on any entry the declaration already names. That is
the whole of what it gains. It picks between entries an operator wrote down, and
it can ask again as often as it likes.

**The declaration is the blast radius.** A unit that declares `fence` can be
held stopped at any moment by whoever holds the agent account. A declared
address can be added and removed. A declared cluster can be promoted, subject to
the system identifier check. Write down only what a recovery on this host
actually needs.

What it cannot do:

| | |
|---|---|
| Read or write `/etc/kloudview/actions.json` | Mode 0600, owned by root. The agent account cannot see what it might ask for, let alone add to it. |
| Replace the actuator binary | `/usr/local/lib/kloudview/kloudview-actuator`, root-owned, in a root-owned directory no other account may write. The agent's self-update writes `/var/lib/kloudview/bin` as the `kloudview` account and cannot reach this path. |
| Read the journal or the record | `/var/lib/kloudview-actuator`, mode 0700, owned by root. |
| Change who may reach the socket | systemd creates `/run/kloudview-actuator.sock` from a root-owned socket unit, `SocketUser=root`, `SocketGroup=kloudview`, `SocketMode=0660`. The actuator never creates it and never changes it. |
| Name an address, an interface, a path, a port or a role | Every one of those lives in the declaration. A request names a declared entry and carries no value of its own except a unit name, a system identifier and an optional log position. |
| Learn what the declaration holds | The actuator tells the agent which units may be acted on with which verbs, and the names of the declared clusters, addresses and drills. Never a path, a port, a system identifier or an address. |

The actuator reads the peer's credential from the kernel rather than from the
request, so nothing a caller says about itself is believed.

## The declaration

### The file

```
/etc/kloudview/actions.json
```

The path is a constant in the binary. A path taken from a flag, an environment
variable or the server would be a limit whoever controls those could move.

The file must be owned by `root` and must not be writable by group or other, and
the same must hold for every directory from `/` down to it. A directory others
can write passes only when it is sticky, because the sticky bit is the promise
this check needs. A file that fails any part of this is refused rather than read.

```
install -d -m 0755 -o root -g root /etc/kloudview
install -m 0600 -o root -g root /dev/null /etc/kloudview/actions.json
```

The installer creates it as `{"version":1}`, which allows nothing, and leaves a
filled-in copy beside it at `/etc/kloudview/actions.json.example`. The example is
mode 0644 and holds nothing about this host. The actuator never reads it.

The file's SHA-256 is reported as a 16-digit prefix. Every journal line carries
that digest, so a reader can see that a host's declaration changed without the
file leaving the host.

### A worked example

```json
{
  "version": 1,
  "services": [
    {
      "unit": "core-banking-api.service",
      "restart": true,
      "start": true,
      "fence": true,
      "ports": [8443, 9100]
    },
    {
      "unit": "core-banking-batch.service",
      "start": true,
      "fence": true,
      "ports": []
    },
    {
      "unit": "nginx.service",
      "restart": true
    }
  ],
  "postgres": [
    {
      "cluster": "ledger",
      "systemIdentifier": "7312345678901234567",
      "socketDir": "/var/run/postgresql",
      "port": 5432,
      "database": "postgres",
      "user": "kloudview_promote"
    }
  ],
  "vips": [
    {
      "name": "ledger-service",
      "address": "192.0.2.50/24",
      "interface": "eth0"
    }
  ]
}
```

`core-banking-batch.service` declares `"ports": []`. That is a claim, not an
omission. It says the service listens on nothing, and a fence of it holds the
operator to that claim.

### The smallest useful declaration

One unit, restart only.

```json
{
  "version": 1,
  "services": [
    { "unit": "nginx.service", "restart": true }
  ]
}
```

`version` is the only required key. `{"version":1}` is a valid declaration that
allows nothing, and it is what the installer writes.

### Every field

| Field | Meaning |
|---|---|
| `version` | The format version. 1 is the only version this build reads. |
| `services[].unit` | The unit, with its suffix. `service`, `socket`, `timer`, `target`, `path` and `mount` are accepted. |
| `services[].restart` | Allows `service.restart` on this unit. |
| `services[].start` | Allows `service.start`. |
| `services[].fence` | Allows `service.fence` and `service.unfence`. |
| `services[].ports` | The ports a fence of this unit proves have no listener. Required when `fence` is true. `[]` means this service listens on nothing. At most 16 ports, each 1 to 65535. |
| `postgres[].cluster` | The name a procedure names this cluster by. Lower case, digits, `-` and `_`, starting with a letter, at most 63 characters. |
| `postgres[].systemIdentifier` | The cluster's own system identifier, as `pg_control_system()` reports it. Digits only. Required. |
| `postgres[].socketDir` | Absolute path of the local socket directory. An alternative to `host`. |
| `postgres[].host` | Used in place of `socketDir` for a cluster that is not on this host. |
| `postgres[].port` | 1 to 65535, 5432 by default. |
| `postgres[].database` | The database to connect to, `postgres` by default. |
| `postgres[].user` | The role to connect as. Required. |
| `postgres[].passwordFile` | Absolute path of a root-owned file holding that role's password. Omit it to authenticate by peer. The password is never in this file. |
| `vips[].name` | The name a procedure names this address by. Same shape as a cluster name. |
| `vips[].address` | The address with its prefix length, such as `192.0.2.50/24`. IPv4 only. |
| `vips[].interface` | The interface it goes on. At most 15 characters. |
| `drills[].name` | The name a procedure names this drill by. Same shape as a cluster name. |
| `drills[].tool` | `pgbackrest` or `restic`. Nothing else. |
| `drills[].directory` | Absolute path of the drill's own directory. Root-owned, empty, and not inside or above any data directory a database on this host is running out of. |
| `drills[].account` | The unprivileged account the restore and the restored database run as. It must exist. |
| `drills[].maxBytes` | How much the restore may write. Checked against the free space on the drill directory's own filesystem before anything runs. |
| `drills[].maxSeconds` | How long the drill may take in all. At most 12 hours. |
| `drills[].limits.cpuPercent` | 1 to 100. Becomes `CPUQuota=` on every scope the drill runs in. |
| `drills[].limits.ioWeight` | 1 to 10000. Becomes `IOWeight=`. |
| `drills[].limits.memoryMaxBytes` | Becomes `MemoryMax=`. |
| `drills[].stanza` | pgBackRest only. The stanza to restore. Required for `pgbackrest`. |
| `drills[].configPath` | pgBackRest only. Absolute path of the pgBackRest configuration to use. It must set `lock-path` and `log-path` to directories the drill account can write; the defaults are shared and the account would be refused them. |
| `drills[].binDir` | pgBackRest only. Absolute path of the directory holding `postgres`. The restored cluster is started from `<binDir>/postgres` and nothing else. |
| `drills[].port` | The port the restored cluster is told to use. It never listens on it: `listen_addresses` is empty, so the port only names the socket file. 55432 by default. |
| `drills[].database` | The database the checks are asked of. `postgres` by default. |
| `drills[].role` | The role to connect to the restored cluster as. Required for `pgbackrest`. |
| `drills[].systemIdentifier` | The cluster this drill is a drill of, as `pg_control_system()` reports it. Digits only. Required for `pgbackrest`, and the restored cluster is refused if it does not match. |
| `drills[].repositoryFile` | restic only. Absolute path of a file holding the repository to restore from. Required for `restic`. |
| `drills[].passwordFile` | restic only. Absolute path of a file holding the repository key. Required for `restic`. |
| `drills[].paths` | restic only. Which paths of the snapshot to restore. Empty restores the snapshot. At most 32. |
| `drills[].sample` | restic only. The paths compared against the repository's own record of them. At most 32. |
| `drills[].checks[].schema`, `.table` | A table that has to exist in the restored database. |
| `drills[].checks[].notEmpty` | That table has to hold at least one row. |
| `drills[].checks[].newestColumn`, `.newestWithinSeconds` | The newest value of that column has to be no older than this. |

Omitting `restart`, `start` and `fence` is how a verb is withheld. An entry that
grants a `restart` has not thereby granted a fence.

### Every refusal

The whole document is refused, not the one entry. Half a declaration would be a
host where some of the limits hold and nobody can say which.

| What an operator writes | What happens |
|---|---|
| No `version`, or any version but 1 | Refused as malformed. "this build reads version 1 only" |
| A key the format does not have, anywhere in the document | Refused as malformed. A typo turns nothing off quietly. |
| More than one JSON document in the file | Refused as malformed. |
| A unit name that is not a unit name, or a suffix outside the six accepted | Refused as malformed. |
| A bare template such as `getty@.service` | Refused. systemd cannot start, stop or mask one. Name the instance, `getty@tty1.service`. |
| The same unit twice | Refused. Nothing would say which entry decides. |
| A service entry with no verb | Refused. Remove it or say what it allows. |
| `"fence": true` with no `ports` key | Refused. A fence proves its ports are closed, so it has to be told which they are. Write `[]` for a service that listens on none. |
| More than 16 ports, or a port outside 1 to 65535 | Refused. |
| A cluster with no `systemIdentifier` | Refused. Without one a promote could run on any host that answered. |
| A cluster with neither `socketDir` nor `host`, or with both | Refused. They are alternatives. |
| A relative `socketDir` or `passwordFile` | Refused. |
| A cluster with no `user` | Refused. |
| An IPv6 address in `vips` | Refused. This build announces a move by ARP and sends nothing else, so an IPv6 entry would be added and never announced. That is an address that silently does not move. |
| An address without a prefix length | Refused. Write `192.0.2.50/24`, not `192.0.2.50`. |
| More than 64 services, clusters, addresses or drills | Refused. A host declares a handful, not a fleet's worth. |
| A drill with a `tool` that is not `pgbackrest` or `restic` | Refused. A restore program is a program run as root's choice of account on a bank's data; only the two this build has restored with are allowed. |
| A relative `directory`, `configPath`, `binDir`, `repositoryFile`, `passwordFile`, `sample` or `paths` entry | Refused. |
| A `directory` fewer than two levels down from the root | Refused. A drill removes everything under its directory. |
| A `directory` a declared cluster uses as its socket directory | Refused. A drill restores into a directory nothing live uses. |
| A `directory` inside another drill's | Refused. A drill removes everything under its own. |
| The same `directory` for two drills | Refused. Two drills emptying one directory is the state that loses a drill's data into another's. |
| A `directory` whose socket path would be over 107 characters | Refused. A longer one is a cluster that cannot open its own socket, which would read as a failed restore rather than a bad declaration. |
| A drill with no `account`, or an account name that is not one | Refused. |
| A `pgbackrest` drill with no `stanza`, `configPath`, `binDir`, `role` or `systemIdentifier` | Refused. |
| A `restic` drill with no `repositoryFile` or `passwordFile` | Refused. |
| A `restic` drill carrying a pgBackRest key (`stanza`, `configPath`, `binDir`, `port`, `database`, `role`, `systemIdentifier`, `checks`), or a `pgbackrest` drill carrying a restic key (`repositoryFile`, `passwordFile`, `paths`, `sample`) | Refused. A key that does nothing reads as a limit that is being applied. |
| A `restic` drill with no `sample` | Refused. A restore of nothing at all would otherwise pass. |
| A `port` under 1024 | Refused. The restored cluster never listens on it, but a low number is one a live service is more likely to hold. |
| A `database`, `role`, table or column name this build will not quote | Refused. The declared checks are typed fields and are built into SQL by this build; a name it cannot quote is one it will not build. |
| `account` of root | Refused. A restore of customer data runs unprivileged. |
| `maxBytes` or `maxSeconds` missing, zero or negative, or `maxSeconds` over 12 hours | Refused. |
| `limits` missing, or any of its three outside its range (`cpuPercent` and `ioWeight` 1 to 10000, `memoryMaxBytes` above zero) | Refused. A drill with no limit on what it takes from the host is a drill that can take production down. |
| More than 16 checks, or a check naming no table | Refused. |
| A check with `newestColumn` and no `newestWithinSeconds`, or the reverse | Refused. |
| A check that names a table and asks nothing of it | Refused. Remove it or say what it has to prove. |
| More than 32 entries in `paths` or `sample` | Refused. |

### What each state means

A read ends in one of five states. Only `read` allows anything.

| State | What it means | What to do |
|---|---|---|
| `read` | The file was read and every rule held. | Nothing. |
| `missing` | There is no such file. | Create it to say what this host allows. This is the state a host that was never meant to act on is in, so it is not an error. |
| `unsafe-permissions` | The file or a directory above it is not owned by root, or is writable by group or other, or the path crosses a symbolic link, or the file is not a plain file. | `chown root:root` and `chmod 0600` the file, then the same check on every directory above it. |
| `malformed` | The JSON did not parse, or one of the rules above refused it. | The reason says which. Fix it and run `actuator check` again. |
| `too-large` | The file is over 65536 bytes. | A declaration this size is a mistake. 64 entries per list is the ceiling, and that is far under this bound. |

### Checking it

```
/usr/local/lib/kloudview/kloudview-actuator actuator check
```

It prints what the host allows and why, and exits non-zero when the declaration
is one the actuator would refuse. `read` and `missing` exit 0, because a host
that declares nothing is a host that declares nothing. The installer runs it
after `--actuator`, and an operator who has just written the file should run it
before anybody relies on the host.

```text
declaration: /etc/kloudview/actions.json
state: read
digest: 9b1d4e2f7a0c8351
service: core-banking-api.service [restart start fence] ports=8443,9100 hold=mask, and control-mask if systemd does not act on it
service: ledger-db.service [restart fence] ports=5432 hold=control-mask, a symlink to /dev/null at /etc/systemd/system.control/ledger-db.service, because its own unit file /etc/systemd/system/ledger-db.service is where an ordinary mask would go
service: nginx.service [restart]
postgres: ledger systemIdentifier=7312345678901234567
vip: ledger-service 192.0.2.50/24 on eth0
```

Every unit declared for fencing carries a `hold=` saying which of the two holds
it would get, because the two are not released the same way: one comes off with
`systemctl unmask` and the other is a file this helper removes. A unit that
cannot be held at all is marked `CANNOT BE HELD` with the reason and the
remedy, and the check repeats all of them at the end.

A host that is holding a unit stopped says so on a `held:` line, with the time
the hold went on and which hold it is.

The actuator reads the declaration again for every request. An operator who
narrows the file has narrowed it from the next request, with nothing to restart.

### What the server is told

The agent asks the actuator `declaration.read`, and reports the answer to the
server, so a failover plan can say weeks early that the promote it would send is
not something this host allows. It is the same reading `actuator check` prints,
rendered for a reader who is not on the host.

It is not one of the actions below. Those are dispatched as procedure steps,
each with an idempotency key and a record of having run; this changes nothing,
so it carries no key, takes no lock, writes no journal line and is answered
before any of that. There is nothing for an engine to send.

The answer carries, per declared unit, the unit's name, the verbs it allows,
which of the two holds a fence of it would get, whether it cannot be held at all
with the reason and the remedy, and whether this actuator is holding it stopped
right now; plus the names of the declared clusters, addresses and drills, the
state of the read, and the file's digest.

It carries **no path, no port, no system identifier and no address**. Not from
the declaration and not from the host: the unit file paths that `actuator check`
prints are left out, and the state's reason is one fixed sentence per state
rather than the loader's own, which quotes the file. A reader of the report
cannot rebuild the declaration from it, which is the same promise as the agent
account being unable to read the file in the first place.

An actuator installed before this read existed refuses it by name, as it refuses
anything it does not carry out. The agent reports that as nothing at all rather
than as a host that allows nothing, because the two have different fixes: this
one is `--actuator` on the installer again, and the other is a file to write.

```json
{"state": "read", "digest": "9b1d4e2f7a0c8351",
 "services": [{"unit": "ledger-db.service", "verbs": ["restart", "fence"], "hold": "control-mask"},
              {"unit": "nginx.service", "verbs": ["restart"]}],
 "clusters": ["ledger"], "addresses": ["ledger-service"], "drills": ["nightly-ledger"]}
```

## The actions

Every action is serialized. One action runs on a host at a time, and a second
waits up to 30 seconds before it is refused as busy. Two actions half-done on
one host is the state nobody recovers from.

Every action carries an idempotency key of 32 lowercase hex characters. The
actuator records a start under that key before the host is touched. A key it has
already finished is answered from the record rather than carried out again. A
key it recorded as started and never finished is answered `unknown` and is never
carried out again, because nobody can say whether the host already carries the
change.

An answer is `succeeded`, `failed`, `refused` or `unknown`. `refused` means the
host was not touched. `failed` means it was tried and the host is not where the
action says it should be. The two are kept apart because the reader's next move
differs.

Each answer carries the facts the actuator read after the action, so a caller is
told what is true rather than only that a command exited zero. Every program the
actuator runs is at a fixed absolute path with a fixed argument list and an
environment of four variables. There is no shell and no command string.

### service.restart and service.start

What they prove. The unit was restarted or started, and the unit says it is
running afterwards. A command that exits zero on a service that did not come
back is a failure here. A unit that ends `inactive` with `Result=success`,
which is what a oneshot unit does on purpose, counts as started.

`service.start` converges. A unit that is already running is started again by
systemd as a no-op rather than failing on the second try.

Limits. A unit this actuator is holding stopped refuses a start, naming the time
the hold went on and saying to unfence it first. That is a decision somebody has
to make, not a job that failed.

### service.fence

A fence holds a service down so it cannot write. Stopping a service proves
nothing on its own, because systemd will restart it, a dependency will pull it
back, a timer will fire, and a reboot will start it.

So the fence holds the unit first and then stops it, in that order. Between a
stop and a hold there is a window in which `Restart=`, a dependency or a timer
brings the service straight back.

Before it holds anything it writes down what the unit's state was, synced to
disk, so an unfence can put back exactly what the fence changed and nothing
else. A fence is often followed within seconds, on purpose, by the power to
that server being cut, so the record and the journal's `begin` line are both on
disk, directory entries included, before the unit is touched.

#### The two holds

A hold is a symlink to `/dev/null` where systemd will load it instead of the
unit. There are two places to put one, and which one a unit gets depends on
where the unit's own file is.

| Hold | The file it is | When it is used |
|---|---|---|
| `mask` | `/etc/systemd/system/<unit>`, written by PID 1 at this helper's request (`systemctl mask`) | Whenever systemd will take it, which is every unit a package installed. |
| `control-mask` | `/etc/systemd/system.control/<unit>`, written by the actuator | When the unit's own file is already at `/etc/systemd/system/<unit>`, or when an ordinary mask was accepted and systemd is not acting on it. |

**Why there has to be a second one.** An ordinary mask is a symlink at exactly
`/etc/systemd/system/<unit>`, and systemd will not put one over a file already
at that path: `Failed to mask unit: File /etc/systemd/system/<unit> already
exists.` That is every unit an operator wrote by hand and every unit a product
installed there, which includes databases, and refusing all of them would make
this product useless at the sites that need it most.

**Why `/etc/systemd/system.control`.** It is the first entry in systemd's own
unit load path, above `/etc/systemd/system`, and it is on disk under `/etc`, so
a reboot keeps it. `/run/systemd/system.control` is second in that path and
would do everything this one does except survive a reboot, which is the one
thing a fence cannot do without.

Checked against systemd's documentation and source for 239, 249, 252 and 255,
which are the releases in the field:

| Checked | 239 | 249 | 252 | 255 |
|---|---|---|---|---|
| `systemd.unit(5)` Table 1 lists `/etc/systemd/system.control` first | yes | yes | yes | yes |
| `path-lookup.c` orders `persistent_control` before `/etc/systemd/system` (`src/shared/` in 239, `src/basic/` after) | yes | yes | yes | yes |
| The load decides "masked" by `fstat` of the opened fragment against `/dev/null`, with no directory special-cased (`load_from_path` in 239, `unit_load_fragment` after) | yes | yes | yes | yes |
| `systemctl unmask` operates on the config directories only, never this one | yes | — | — | yes |
| `systemctl revert` removes drop-in directories from it but not a unit file in it | yes | — | — | yes |

A dash is a version whose source was not read for that line. On systemd 255 the
whole of it was also measured on a live host: with a unit file at
`/etc/systemd/system/<unit>`, the symlink in place and a `daemon-reload` done,
`LoadState=masked`, `UnitFileState=masked`,
`FragmentPath=/etc/systemd/system.control/<unit>`, a manual start is refused
with `Unit <unit> is masked`, `Restart=always` does not fire, a timer whose
`Unit=` names it fails its own start job, and a `Requires=` dependent fails with
`Unit <unit> is masked`. The hold survived `daemon-reload` and
`daemon-reexec`.

**What it changes, and what it does not.** It writes one file, at a path no unit
file is ever at: `/etc/systemd/system.control` is where `systemctl
set-property` keeps what it writes, and that is `<unit>.d/` directories, never
`<unit>`. No file the customer wrote is read or changed, and the actuator's own
unit leaves the rest of `/etc`, their unit files included, read-only to it.
A fence of a unit in a template puts the hold at the instance's path, which is
where systemd looks for it; the template's own file is not touched.

**`systemctl unmask` does not release a control-mask.** It exits 0 and removes
nothing, because it only ever looks in `/etc/systemd/system` and
`/run/systemd/system`; `systemctl is-enabled` still answers `masked`
afterwards. That is on purpose as far as the hold goes — a well-meant unmask
during a failover does not let the old primary write — but it means
`service.unfence`, `kloudview-actuator actuator release` and the uninstaller
are what release it, or `rm /etc/systemd/system.control/<unit> && systemctl
daemon-reload` by hand. Every answer that reports such a hold names the file.

#### A unit this still cannot hold

Three cases are refused before anything is written and anything is touched.
Stopping a service with nothing holding it would be worse: a timer, a
dependency or `Restart=` brings it back seconds later while the procedure
carries on believing it is down, and a failover that believes the old primary
cannot write is the failure this helper exists to prevent.

| Case | What the refusal says |
|---|---|
| systemd does not know the unit | It is not a unit on this host. |
| The declaration names one of the unit's other names | systemd calls the unit something else, a hold on this name would leave the real one startable, and the real name is the one to declare. Measured: a control-mask under an alias leaves `systemctl start <real name>` working. |
| The unit's own file is where a mask would go **and** `/etc/systemd/system.control` is not a usable directory | Which file is in the way, and to run the agent installer again with `--actuator`, which creates the directory. |

A fourth case is a failure rather than a refusal, because by then the hold is
on: neither hold took, which systemd's own `LoadState` is what decides. The
answer names what systemd reports and the hold is left in place.

`kloudview-actuator actuator check` reads each declared unit and says which
hold it would get or why it cannot be held, so all of this is found at install
time rather than during a recovery.

#### Fencing twice, and a person working the same host

A fence of a unit this actuator already holds keeps the record it finds. The
state an unfence puts back is the state from before the **first** fence; a
later fence adds its own time and a count, and reports `alreadyHeld=true` so a
procedure can tell that its first fence took effect.

Whether the unit is held is read from systemd each time rather than from the
record, because a person working the same host by hand is part of every
incident. These are the orders that can happen and what each one does.

| Order | What happens |
|---|---|
| fence, unfence | Held, then released. The unit is left not masked and still stopped. |
| fence, fence, unfence | The second fence keeps the record, finds the hold in force, stops and proves again, and answers `alreadyHeld`. One unfence releases. |
| person masks, fence, unfence | The fence puts nothing on and records that. The unfence takes nothing off, and the person's mask is exactly where they left it. |
| person masks, fence (their mask holds nothing), unfence | Their mask is shadowed, so the fence adds a control-mask on top and records only that. The unfence takes off the control-mask and leaves their symlink alone. |
| fence, person unmasks, fence, unfence | The second fence sees the unit is startable again and puts the hold back, keeping `wasUnitFileState` from before the first fence. The unfence releases. |
| person masks, fence, person unmasks, fence, unfence | The second fence finds nothing holding it and puts a hold of its own on, recording it. The unfence takes that off, leaving the unit unmasked, which is where the person left it. |
| fence killed before the record is written | Nothing was held and nothing was stopped. Nothing to undo. |
| fence killed between the record and the hold | The record names a hold that is not there. The unfence runs the release anyway, which is a no-op, and reports released. The next fence puts the hold on. |
| fence killed between the hold and the reload (control-mask) | The symlink is there and holds nothing yet. The next fence finds it, asks for the reload and proves the hold. |
| fence killed between the hold and the stop | The unit is held and still running. The fence answers `not-fenced`. The next fence stops it and proves it. |
| unfence, unfence | The second answers `not-fenced`: there was nothing to release. |
| record lost or unreadable while the unit is held | `held-unknown-origin`. See below. |

**A unit that is held is never answered `not-fenced`.** A record that is
missing or does not parse used to read as "this actuator is not holding this
unit down", and an operator told that about a unit that cannot be started is
the one who brings a second primary up beside it. Such a unit is now reported
as `held-unknown-origin`, left exactly as it was found, and the answer names
the journal to read and the command that releases each kind of hold. A record
that does not parse is never taken as permission to unmask: whose mask it is
has become a person's decision, and the answer says so and how to settle it.

There is one hold that is released without a record. A symlink to `/dev/null`
at `/etc/systemd/system.control/<unit>` is written by this helper and by
nothing else on a host, so finding one is proof the hold is this actuator's,
and an unfence takes it off whatever became of the record.

#### The proofs

Then it proves it. Four proofs, each a fact in the answer whether it holds or not.

| Proof | Fact | What it reads |
|---|---|---|
| The unit is down | `proofInactive` | `ActiveState` is `inactive` or `failed`. |
| The hold is in force | `proofHeld` | `LoadState` is `masked`. That is systemd's own answer to "what would I load for this unit", so it reads `masked` only when the unit it would load is the mask, whichever of the two directories the mask is in. The exit code of the mask is not the test, and neither is `FragmentPath`: on systemd 255 that is the symlink's own path and never `/dev/null`, which a live host settled. |
| Nothing of it is still running | `proofNoProcesses` | Every process in the unit's control group, the group itself and anything below it. systemd removes the directory when the last process goes, so this asks the kernel rather than a pid file. |
| The declared ports have no listener | `proofPortsClosed` | `/proc/net/tcp`, `tcp6`, `udp` and `udp6`. For TCP only a socket in the listen state counts. A UDP socket has no listen state, so a bound one counts. Read from the kernel's own table, so there is nothing to install. |

It reports `fenced` only when all four hold. Otherwise it names what is still
alive and fails, and **the hold is left in place**. A half-fenced service is one
somebody has to look at, not one to quietly let go.

The processes are given up to 100 seconds to go. systemd's own default stop
timeout is 90 seconds, so a fence that gave up sooner would call a service
unfenced that was still shutting down.

Where the ports could not be read at all, `proofPortsClosed` is `unknown` and
the action fails. Nothing proves they are closed, and for a fence that is the
same as knowing they are open.

**Nothing here tries to start the unit.** A start attempt that a hold failed to
stop is the exact harm the fence exists to prevent, so the question "can this
be started" is answered from systemd's own state and never by taking the
chance. `LoadState=masked` is that answer, and it is the same answer for both
holds.

The answer also names the hold: `hold` is `mask`, `control-mask`, both, or
`none (a person had already masked it)`, and `holdPath` is the file the hold
is, which is what an unfence removes and what an operator looks at.

#### What the proofs do not cover

An operator deciding whether it is safe to bring the service up elsewhere needs
to know where these four stop.

- **Anything the service left outside its control group.** The process proof
  asks the kernel which processes are in the unit's cgroup. A process the
  service started that left it — a double fork into another cgroup, a
  `systemd-run --scope`, a child a container runtime adopted, a job handed to
  another unit — is not in that answer and is not stopped by the hold.
- **A data directory that is mounted or used somewhere else.** This is the big
  one. The fence says the service on *this host* is down and cannot be started.
  It says nothing about NFS, a shared block device, a second instance on another
  host writing the same files, or replication still running from elsewhere. A
  fenced primary whose data directory is also mounted on the new primary is
  still a split brain, and nothing in this answer will tell you so.
- **Ports that are not declared, and the moment after the read.** The port
  proof covers the declared ports on this host at the moment it was read.
  Anything that binds a moment later is not covered, and a service that writes
  without listening — a batch job, a cron entry, a replication client — is not
  covered at all.
- **Another network namespace.** `/proc/net` is this host's namespace. A
  listener inside a container is not in it.
- **A person.** Root can take either hold off and start the service. The hold
  stops systemd, not an operator, and it is meant to.
- **Anything that is not systemd.** A hold stops every start path systemd owns.
  A binary run by hand, an init script, a container, a cron line calling the
  daemon directly: none of those go through systemd and none of those are
  stopped.
- **Afterwards.** The proofs describe the moment they were read. The hold is a
  file, so it keeps holding, but a file somebody later puts higher in the load
  path, or a `systemctl revert`, changes that without telling anybody.

### service.unfence

`service.unfence` releases the hold. **It does not start the service.** A fence
is asked for when a service must not write, and letting it go and starting it
are two decisions. A procedure that wants both says `service.unfence` and then
`service.start`.

It puts back only what the fence changed, and all of it. The record names every
hold the fence put on, in order, and the unfence takes each of them off: one
that had to put on both is undone by one unfence. A unit a person had already
masked before the fence keeps its mask, because the record says the fence did
not put it there. A unit that was disabled keeps that too. An operator who
masked a service last week has said something, and a recovery that quietly
unmasked it would have overruled them.

Each release is written so that running it twice, or running it on a hold
somebody already took off, is a success. An unfence has to work whatever
happened in between.

A unit this actuator is not holding **and that is not masked** is answered, not
refused. The answer says there was nothing to release. A unit that is masked
with no readable record behind it is a different answer:
`held-unknown-origin`, described under `service.fence` above.

Afterwards the answer says what the service is actually doing, read and not
assumed. A fence that never managed to stop it leaves it running, and "the
service is still stopped" is the one sentence an operator must not be handed
then.

The same declaration entry allows both. A host whose declaration was narrowed
after a fence must still be able to let the service go, so the verb an unfence
needs is `fence`.

### postgres.promote

The actuator connects to the declared cluster as the declared role over the
local socket and calls `pg_promote()`. It does not run `pg_ctl`, does not become
the `postgres` account, and does not touch the data directory. The power used is
a database grant that a DBA can read, audit and withdraw.

Before it promotes anything it asks the cluster who it is.

1. `pg_is_in_recovery()` has to be true. A primary is refused, always. No flag,
   no parameter and no declaration entry gets past that line.
2. The cluster's own system identifier has to equal the one the request named,
   and that one has to equal the one the declaration holds. A standby restored
   from a different backup, a host whose data directory was replaced, and a
   procedure pointed at the wrong node all answer, and all have a different
   identifier.
3. Where the procedure names a minimum receive position, the standby has to be
   at or past it. Promoting a standby that is hours behind is then a decision
   somebody made rather than one nobody noticed.

Then `pg_promote()`, and then it waits until the cluster accepts a write. A
promote that returned is not a primary that is open, so what is waited for is
`pg_current_wal_lsn()` answering, which is a position only a primary has. The
whole wait is bounded at 120 seconds. A cluster still in recovery at that point
is reported as `promote-not-complete` rather than as a success, and the answer
says it may still come out of recovery on its own.

Limits. There is no demote. Demoting a cluster that has accepted writes is not
an undo of a promote, it is a second decision with its own data loss. Nothing in
this product offers one.

The connection is built from the declaration's fields and never from a
connection string, so a space or an equals sign in one cannot carry a second
keyword. Every statement is a constant in the binary.

### vip.add and vip.remove

`vip.add` puts one declared address on one declared interface. In order, it
reads the interface, refuses an interface that is not up, asks the network
whether another host already answers for the address, adds it, tells the
neighbours, and reads the interface back.

The probe is the important one. Two hosts holding one address is the failure
this action exists to avoid, and the only thing that can see it from here is the
network. The probe is an ARP request with a sender address of `0.0.0.0`, which
is what keeps the probe itself from teaching the neighbours a mapping that is
not yet true. It listens for 2 seconds. A host that answers refuses the add, and
the answer names the hardware address that answered.

The announcement is three broadcast ARP requests, so every neighbour's cache
learns the new hardware address at once instead of waiting out its old entry. A
failed announcement is not a failed add. The address is on the interface and
answering, and the answer reports `announced=false` so an operator who sees
traffic still going to the old host knows why.

`vip.add` on an address that is already there converges rather than failing, and
announces anyway, because the reason it is being asked for twice may be that the
neighbours did not hear the first time.

**IPv4 only in this build.** An IPv6 entry is refused in the declaration.

#### After a reboot

`ip address add` is not persistent. The actuator writes nothing to
`/etc/netplan`, to NetworkManager, to an `ifcfg` file or to
`/etc/systemd/network`, and it enables nothing that would put the address back
at boot. That is deliberate. **A server that was fenced must not come back
holding the service address.**

There is one case where that promise is not the actuator's to make. The add
reads the distributions' network configuration directories and reports
`persistentConfig` naming every file that mentions the address.

```
/etc/netplan
/etc/NetworkManager/system-connections
/etc/sysconfig/network-scripts
/etc/network/interfaces
/etc/network/interfaces.d
/etc/systemd/network
```

When `persistentConfig` names a file, something other than this helper may put
the address back at boot, and the reboot promise is that file's. The answer also
reports `persistent=unknown` rather than `false` in that case. **Remove the
address from that file.** A service address that two mechanisms both claim is a
split brain waiting for a reboot.

The check is a search for the address as text, bounded at 1 MiB a file. It reads
and never writes. It is there to tell an operator that something else may be
involved, not to understand every format, so it can be wrong about a file that
names the address in a comment. Treat a hit as a thing to look at.

### drill.start, drill.status and drill.release

A restore drill reads one declared backup back, starts the database from it,
checks what came back, measures every stage, removes it and records all of it.
It is what lets a protection group reach `ready`, and a drill that reports
success without a usable restore is the worst bug this product could have, so
every claim below is read back from the host rather than inferred from a
command exiting zero.

**It is three actions and not one.** A restore of a bank's database takes
minutes to hours. The actuator's own request deadline is 4 minutes, the agent's
client timeout and the engine's step timeout are shorter still, and one action
runs on a host at a time — so a drill held inside a single action would refuse
every other action on that host for the length of a restore, an unfence
included. `drill.start` therefore answers within a second with
`outcome=started`, `drill.status` reads the record back, and `drill.release`
ends the drill and removes what it restored whatever state it is in.
`drill.release` is the declared undo of `drill.start`.

Only one drill runs per host at a time, held by a claim on disk rather than in
memory, so a killed actuator does not lose the fact that a drill is under way.

#### Which tools a drill restores with, and which it does not

`pgbackrest` and `restic`, and nothing else. Both have been run for real against
real repositories by the live tests below: pgBackRest **2.60.2** and restic
**0.20.0**, restoring a PostgreSQL **17.2** cluster.

**XtraBackup and mariabackup are deliberately not offered, and this is not an
oversight to be filled in later.** Percona's `xtrabackup` could not be had where
this was built at all. `mariabackup` could, but a restore drill is not a
restore: it has to *start the database from what it restored* and ask it
whether the data came back, and that needs a MariaDB server of the matching
version, its own socket, its own account and its own set of forced settings —
every one of which is a second copy of the isolation argument that this
document makes for PostgreSQL. None of that has been written, so nothing here
claims it. A declaration naming either tool is refused by name rather than
accepted and quietly skipped.

The same goes for "a declared restore program for other products": it is not
offered. A root-owned file with fixed arguments would be safe to *run*, but
nothing generic can start what it restored, prove it isolated, read the point
it reached out of it or check that the data came back — and a drill that only
proves a program exited zero is the thing this feature exists to replace.

#### How production is kept away from it

Before anything is written, the drill is refused unless all of this holds:

- The directory is the declared one, exists, is owned by root, and is **empty**,
  read rather than assumed.
- The directory's **filesystem** is not one a database running on this host is
  writing its data to. Every `postgres`, `postmaster`, `mysqld` and `mariadbd`
  on the host is read out of `/proc` for its data directory, and each is
  compared by device rather than by path — so this also covers a drill
  directory *inside* a live data directory, and a bind mount or a symlink that
  reaches one by another name. A restore that filled production's disk would
  take production down. This is the check that caught a real neighbour while
  this feature was being built.
- Every running database's data directory could be **determined**. Each
  `postgres`, `postmaster`, `mysqld` and `mariadbd` is placed from the process
  itself -- an absolute `-D` or `--datadir` off its command line, else an
  absolute `PGDATA` out of its environment, else its working directory, and each
  candidate has to prove itself by holding a `PG_VERSION` or an `ibdata1` before
  it is believed. One that cannot be placed **refuses the drill** and says which
  pid it was: an unplaceable database is a database this check looked at and did
  not see, and a drill is not started beside one.
- The directory is not one a declared cluster uses as its socket directory, and
  not another drill's. Those two are refused at declaration time, before the
  file is ever acted on.
- The declared `configPath`, and any `conf.d/*.conf` beside it, set **none of
  the restore options that can reach outside the drill directory** (next
  section), and the file is not writable by anybody but its owner. A
  configuration that can aim the restore is refused by name, file and line
  rather than overridden quietly.
- There is enough free space on that filesystem for the drill's own `maxBytes`.
- This host is not holding any unit fenced. A host in the middle of an incident
  is not a host to start a restore on. Whether this group's copies are the only
  surviving ones is the server's knowledge and is refused there, not here.
- The host is not under pressure: `some avg10` in `/proc/pressure/{cpu,io,memory}`
  is under 20%. That figure is this product's own and is not from any standard.
  An unreadable reading does not refuse — a kernel without pressure accounting
  is not a kernel under pressure.

While it runs: **every stage runs in a transient systemd service** with the
declared `CPUQuota`, `IOWeight` and `MemoryMax`, as the declared unprivileged
account. A service rather than a scope, for two reasons. It outlives the request
that started it and can be stopped by a later process, which is what makes the
clean-up possible after a crash. And systemd refuses every execution and
sandboxing property on a scope — `Unknown assignment: ProtectSystem=strict` — so
a stage that ran as one would have no filesystem protection at all, which is
what the next section but one is about. `systemd-run --pipe --wait` keeps the
program's output and its exit code, both of which the drill's record is built
from.

#### Every restore option that can reach outside the drill directory

A declared `configPath` is often production's own file, and pgBackRest reads
options out of it, out of `conf.d` beside it, and out of the environment. An
option set there and not on the command line is an option production chose. So
every option of `restore` that can write outside the target, delete something,
start something or change recovery is **either set explicitly on the command
line or refused in the configuration** — never left to a default and never left
to a file. The table is in `drill_options.go`, the command line is built from
it, and a test reads the tool's own option list back and fails on one the table
does not name.

Set on the command line, in this order:

| Option | Set to | What it would do otherwise |
|---|---|---|
| `--config` | the declared `configPath`, or `/dev/null` | the tool's own default, `/etc/pgbackrest/pgbackrest.conf` |
| `--config-path` | the drill directory | the base path the other configuration paths are derived from |
| `--config-include-path` | `<dir>/conf.d` | `/etc/pgbackrest/conf.d`, read after the main file |
| `--stanza` | the declared stanza | which cluster in the repository is restored |
| `--pg1-path` | `<dir>/data` | where the data directory is written |
| `--tablespace-map-all` | `<dir>/tblspc` | **every tablespace goes back to the path it had in production** |
| `--link-all` | `n` | restores the data directory's symbolic links pointing at production's paths — the write-ahead log directory and the configuration files among them |
| `--delta` | `n` | **overwrites and removes whatever is already at a path it restores to**, which is how a restore aimed at production replaces it |
| `--force` | `n` | restores over a directory that already holds a cluster |
| `--type` | `default` | `standby` makes the restored cluster a standby; `preserve` leaves production's own recovery settings in place |
| `--archive-mode` | `off` | the tool's default is `preserve`, which leaves the restored cluster archiving into the live repository |
| `--set` | the label the record names | which copy the record is about |
| `--cmd` | the declared binary | the program written into the restored cluster's `restore_command`, which that cluster runs for every segment of log it fetches |
| `--lock-path` | `<dir>/lock` | `/tmp/pgbackrest`, shared with production's own runs |
| `--log-path` | `<dir>/log` | where the log naming every restored file is written |
| `--allow-root` | `n` | the tool's own default allows running as root |
| `--log-level-console`, `--log-level-file` | `detail` | what a failed drill's reason is made of |

Refused in the configuration — a drill whose `configPath` or `conf.d` sets one
of these is refused by option, file and line, with what it does and the
suggestion to give the drill a configuration file of its own:

| Option | What it does |
|---|---|
| `tablespace-map` | sends one named tablespace to a path of its own, and takes precedence over `tablespace-map-all` |
| `link-map` | sends one named link to a path of its own |
| `recovery-option` | writes any setting at all into the restored cluster's `postgresql.auto.conf`, `restore_command` and `archive_cleanup_command` included, each a program that cluster runs |
| `target`, `target-action`, `target-exclusive`, `target-timeline` | where recovery stops, and what the cluster does when it gets there — `promote` included |
| `db-include`, `db-exclude` | restore only some of the databases, so a drill could pass on a copy missing the one that matters |
| `cmd-ssh` | names the program run to reach a repository on another host |
| `repo-s3-process-cmd` | names a program run on this host to obtain the repository's credentials |
| `pg-version-force` | restores the copy as a different major version from the one it was taken from |

Named and neither set nor refused, because they run on the **repository** host
and not this one: `repo-host-cmd`, `repo-host-config`, `repo-host-config-path`,
`repo-host-config-include-path`. A repository host is not a host this drill
restores onto; what runs there is that host's own business. They are in the
table so that a reader of it sees the whole option list rather than a filtered
one.

Two more things that are configuration and do not look like it:

- **The environment.** pgBackRest reads `PGBACKREST_<OPTION>` for every option
  it has, and restic has no configuration file at all — its configuration *is*
  the environment, and `RESTIC_PASSWORD_COMMAND` names a program it runs. A
  transient service does not inherit the caller's environment, but it does
  inherit the **service manager's** (`DefaultEnvironment=`, `systemctl
  set-environment`), which is a thing an operator can set and forget. So every
  program a drill runs is started through `env -i`, with `LC_ALL=C`, `LANG=C`
  and `PATH=/usr/bin:/bin` and nothing else, and the drill is refused on a host
  with no `env` to start it with. A test reads the whole argv back and fails if
  any program is reached without it.
- **Who can write the configuration file.** A `configPath` whose mode has the
  group or other write bit set is refused. An option this product sets on the
  command line is not an option somebody else can set in a file it reads.

restic is held the same way: the repository and the key come from the declared
files, `--no-cache`, `--no-lock` and an explicit `--cache-dir` inside the drill
directory are on the command line, and the environment is the same `env -i`.
Nothing about a restic restore is taken from a file the drill did not name.

#### The barrier that does not depend on arguments

Fixes to arguments and configuration are fixes to what the tool is *asked* to
do. A restore program is a program running as a chosen account on a bank's
data, and the last line is not an argument. Every stage — the repository read,
the restore, the restored cluster, the probes — runs in a transient service
carrying:

| Property | What it means |
|---|---|
| `ProtectSystem=strict` | the **whole filesystem is read-only**, `/usr`, `/etc`, `/var` and everything else |
| `ReadWritePaths=<dir>` | except the drill's own directory |
| `InaccessiblePaths=-<data directory>` | and every data directory a database on this host is running out of is not merely read-only but **absent**, one property per directory |
| `PrivateTmp=yes` | `/tmp` and `/var/tmp` are the unit's own and go when it does |
| `PrivateDevices=yes` | no block device at all, so a raw write to the disk production is on is not available either |
| `ProtectHome`, `ProtectProc=invisible`, `ProtectKernel{Tunables,Modules,Logs}`, `ProtectControlGroups`, `ProtectClock`, `ProtectHostname` | the rest of the host |
| `NoNewPrivileges=yes`, `CapabilityBoundingSet=`, `RestrictSUIDSGID`, `RestrictNamespaces`, `RestrictRealtime`, `LockPersonality`, `RemoveIPC`, `KeyringMode=private` | no capability, and no way to acquire one |
| `SystemCallFilter=~@mount @swap @reboot @module @debug @raw-io @obsolete` | no mounting its way out, no raw I/O |
| `UMask=0077`, `LimitCORE=0` | what it writes, and what it may not dump |
| `PrivateNetwork=yes`, `RestrictAddressFamilies=AF_UNIX` | **the restored cluster only**: a network namespace of its own with nothing in it |
| `RestrictAddressFamilies=AF_UNIX AF_INET AF_INET6`, `ProcSubset=pid` | **a tool only**: a repository can be on another host, so the three families that reach one stay and the rest go |
| `StandardOutput=append:<dir>/log/cluster.log` | the restored cluster's log is about customer data, and the journal outlives the drill |

`TestLiveDrillBarrierAloneKeepsARestoreOutOfProduction` is the proof that this
holds on its own. It takes the argument list as it was **before** any of the
above — `--pg1-path` and nothing else — adds production's own configuration
with `delta=y`, `force=y`, `link-all=y` and two `recovery-option`s, and runs it
inside the barrier. Measured: the restore stops at its first write outside the
drill directory with `ERROR: [050]: unable to acquire lock on file
'.../lock/ledger-restore-1.lock': Read-only file system`, production's
tablespaces and write-ahead log directory are byte for byte what they were, and
a probe in the same unit cannot list production's data directory (`Permission
denied`) or write into its tablespace (`Read-only file system`).

**What the barrier still allows**, and these are the reasons the argument and
configuration work above is not redundant:

- **Anything inside the drill directory.** That is where the copy of customer
  data is, and `ReadWritePaths` has to include it.
- **Reading the repository.** A tool keeps `AF_INET`, so a repository on
  another host is reachable — and so is anything else that answers on a
  network. A repository on a host that has been taken over is not a case this
  stops.
- **Reading the rest of the filesystem.** Read-only is not unreadable. A
  restore tool can read `/etc`, and a configuration refused above is refused
  because of that, not in spite of it.
- **Running whatever the restored `postgresql.auto.conf` names**, inside the
  sandbox. `restore_command` is a program; the barrier decides where it can
  write, not whether it runs.
- **Taking the host's CPU and I/O** up to the declared `CPUQuota`, `IOWeight`
  and `MemoryMax`, which are limits and not an absence.
- **A kernel without the properties.** systemd 229 or so is where most of these
  arrived. This product does not check the version: a property systemd does not
  know makes `systemd-run` fail, which fails the drill, which is the honest
  answer rather than a drill that silently ran unprotected.

#### Where a restore is allowed to put things, proved after it

Setting the options above decides where the tool was *told* to put things. The
`paths-inside-the-drill` check is read **after the restore and before the
database is started**, and decides where it actually did.

It walks the restored data directory and the drill's tablespace directory,
resolves every symbolic link it finds — a relative one against the directory it
is in — and reports any that resolves outside the drill directory. `pg_tblspc`
is read directly as well as walked, because that is the one whose entries are
links by construction and the one a tablespace map gets wrong. A link that
leaves the drill **fails the drill at that point**: the cluster is never
started, so nothing follows a link into production's tablespace and writes
recovery into it. The check names up to eight offending links by their path
relative to the drill directory and says how many there were in all.

This is where the first of the five fixes lands. Before it, the restore named
`--pg1-path` and nothing else, and pgBackRest did exactly what it is documented
to do: `INFO: remap data directory to '<dir>/data'`, then `DETAIL: check
'<production>/ts1/PG_17_202406281' exists` — every tablespace back at its
production path. Measured against the fixture, that restore stopped only
because the production tablespace was not empty (`ERROR: [040]: unable to
restore to path ... because it contains files  HINT: try using --delta if this
is what you intended`), and `delta=y` is in production's own configuration.

The restored cluster is started from `<binDir>/postgres` with every setting on
the command line, which beats the `postgresql.conf` the restore brought with it
from production:

```
data_directory=<dir>/data external_pid_file=
listen_addresses=         ssl=off                unix_socket_directories=<dir>/sock
unix_socket_group=        unix_socket_permissions=0700
archive_mode=off          archive_command=       archive_cleanup_command=
recovery_end_command=     primary_conninfo=      primary_slot_name=
shared_preload_libraries= session_preload_libraries= local_preload_libraries=
max_logical_replication_workers=0                autovacuum=off
recovery_target=immediate recovery_target_action=pause
hba_file=<dir>/pg_hba.conf                       ident_file=<dir>/pg_ident.conf
log_directory=<dir>/log   log_statement=none     log_min_duration_statement=-1
recovery_target_timeline=current
```

**`data_directory` is on that list and it matters more than it looks.**
PostgreSQL lets `postgresql.conf` set `data_directory`, and a cluster started
with `-D` on a file that sets it runs out of the directory the *file* names —
that is the Debian and Ubuntu layout, where `postgresql.conf` lives in `/etc`
and names `/var/lib/postgresql/...`. A restore brings production's
`postgresql.conf` with it. Without `data_directory` on the command line, a
drill on such a host would start the restored cluster **on production's data
directory**. `external_pid_file` is there for the smaller version of the same
thing: production's file names a path in `/run`, and a drill that wrote it
would have production's own tooling reading a drill's pid.

`archive_library` is deliberately **not** set. It is the newer form of
`archive_command` and would close that gap on PostgreSQL 15 and later — but it
does not exist on 13 and 14, where an unknown setting on the command line stops
the postmaster from starting at all. `archive_mode=off` already stops the
library being called, which is the whole of what setting it would buy.

It is given its own `pg_hba.conf` holding one `local` line trusting the declared
role, and an empty `ident_file`, so the production file's `host` lines reach
nothing.

**`postgresql.auto.conf` is left exactly as the restore wrote it**, and that is
deliberate rather than an omission. pgBackRest writes the `restore_command` the
cluster fetches its log with into that file; a drill that rewrote or emptied it
would leave a cluster that can never reach a consistent point, which would read
as a failed restore of a sound backup. Whatever production put in that file —
`primary_conninfo` included — is therefore still in the restored directory, and
is beaten on the command line rather than removed, which is why they
are read back out of the running cluster afterwards. **Seventeen of those
settings are read back out of the running cluster** and compared with what it was told; a cluster that is not what it was
told to be fails the drill before a single declared check is counted.

**What is disabled, and what cannot be.**

| Reached from outside | How |
|---|---|
| Network listeners | `listen_addresses` empty and `ssl=off`. It has only a Unix socket in its own directory, mode 0700, owned by the drill account. |
| Replication to a primary | `primary_conninfo` and `primary_slot_name` empty, and the restore is a normal recovery and not a standby, so no walreceiver starts. |
| Archiving | `archive_mode=off`, `archive_command` empty. It cannot write into the repository it was restored from. |
| Commands the cluster runs itself | `archive_cleanup_command` and `recovery_end_command` emptied. Production sets these, and the restore carries them in. |
| Extensions with background workers | `shared_preload_libraries`, `session_preload_libraries` and `local_preload_libraries` emptied, so nothing production preloads is loaded here. |
| Logical replication | `max_logical_replication_workers=0`. |
| Autovacuum | `autovacuum=off`, so the drill does not rewrite the copy it is reading. |

**Nothing a drill runs may dump core, and this is here because of something
that happened.** Stopping the restored cluster sends SIGQUIT, which is a crash
as far as the kernel is concerned, and on a host whose `core_pattern` pipes to a
crash handler (Ubuntu's apport does) that wrote a 2.3 MB report of a drill
process's memory into `/var/crash`. The clean-up read the drill directory back
and correctly reported it empty; the restored data was outside it, in a file
nothing in this product looks at and nothing in this product put there.

`LimitCORE=0` is on every one of the drill's units, which it can be now that
every stage is a transient **service**: systemd refuses an execution property
on a scope — `Unknown assignment: LimitCORE=0` — which is one of the reasons
nothing here runs as one any more. The drill also sets the actuator's own
`RLIMIT_CORE` to zero before anything of the copy is on the host, so a child
started some other way inherits it too. The record says what held, under
`disabled`, along with the sentence naming the sandbox: *the restore and the
cluster ran in transient services with every filesystem read-only except
`<dir>`, /tmp and /var/tmp their own, no block device, no capability, and no
access at all to `<each data directory>`; the cluster also had a network
namespace of its own with nothing in it.*

What **cannot** be disabled, and is a known limit:

- **Extensions already installed in the restored databases.** An extension that
  is not preloaded is still installed in the catalogue; a function in it runs if
  something calls it. Nothing in a drill calls one — the declared checks are
  typed fields built into fixed SQL and never free SQL — but a `CREATE
  EXTENSION`'d `postgres_fdw` or `dblink` remains a thing that *could* reach
  outward if somebody connected to the drill's socket and asked it to. The
  socket is 0700 and owned by the drill account, which is the whole of the
  protection there.
- **Triggers in the restored data.** A trigger fires on a write. The drill makes
  one write, in `drill.checks`, to prove the cluster came out of recovery, and
  it writes a temporary table of its own rather than any restored table. No
  restored table is written to by a drill.
- **Scheduled jobs inside the database**, if any product puts them there
  (pg_cron keeps its schedule in a table and needs preloading, so it does not
  start here; something else might). Nothing proves the general case.
- **A database this host cannot place at all.** A cluster started with a
  relative `-D` used to be skipped by the filesystem check, which meant a drill
  on the same filesystem as one was not refused: the check looked and did not
  see. It is now read from the process itself — PostgreSQL's postmaster chdirs
  into its data directory, so `/proc/<pid>/cwd` *is* the answer for a relative
  `-D`, and an absolute `PGDATA` in `/proc/<pid>/environ` answers for a
  `mysqld` — and each candidate has to hold a `PG_VERSION` or an `ibdata1`
  before it is believed. What is left is a process this product can see is a
  database and cannot place: a `/proc` entry it may not read, or a data
  directory that holds neither marker. **That refuses the drill** and names the
  pid. The limit that remains is the refusal itself: an operator with a
  database this host cannot place has to start it with an absolute `-D` or stop
  it before a drill will run.
- **The data itself is real customer data.** It is restored with the account's
  own umask into a 0700 directory under a root-owned 0710 one, no copy is made
  of it, and nothing of its content is in the record, the logs or the console:
  a test reads a value that exists only in a row of the restored table and
  insists it is nowhere in the record. But for the length of the drill, a copy
  of a bank's ledger is on that host.

#### What each check proves, and what it does not

| Check | Proves | Does not prove |
|---|---|---|
| `restore-succeeded` | The tool exited zero and wrote the files. | That the files are a working database. |
| `cluster-started` | The restored cluster opened its own socket and answered. | That an application works against it. |
| `paths-inside-the-drill` | Every symbolic link in the restored data and in `pg_tblspc` resolves inside the drill directory. Read before the database is started. | That the copy is complete, or that the restore wrote nothing elsewhere on its way — only that what it left behind points nowhere else. |
| `isolated-from-production` | Seventeen settings read back out of the running cluster are what it was told, `data_directory` and `external_pid_file` among them. | That nothing was reachable before it started. |
| `answers-a-query` | The catalogue and the write-ahead log agree enough to answer. | That every table in it is sound. |
| `system-identifier-matches` | This copy is of the cluster the drill is declared for. | That it is the newest copy of it. |
| `recovery-finished` | Recovery reached its target and the cluster came out of it. | That no write-ahead log after that point exists. |
| `point-reached` | The position the recovery stopped at, read from the database itself, and its commit time where the log held one. | The recovery point of a real recovery: a drill stops at the backup's own consistency point, not at the moment of a failure. |
| `table-present` | That table exists in the restored database. | That it holds the right rows. |
| `table-not-empty` | It holds at least one row. | That they are the right rows. |
| `newest-row-recent-enough` | The newest value of the declared column is inside the declared window. | That nothing between that row and now is missing. |
| `sample-matches` (restic) | Each declared sample file came back with the size and modification time the repository itself records for it. | That the bytes are right — only `restic check --read-data-subset` reads bytes, and it reads 5% of them. |
| `repository-verified` (restic) | `restic check --read-data-subset=5%` found no fault. | The other 95%. |

#### What a record may and may not carry

The record travels to the server and onto an operator's screen, so the line is
drawn deliberately rather than by accident:

- **Never**: anything out of the restored data; the repository path; the key or
  password file; the tool's argv. A failed tool is reduced to "the tool exited
  N and said: …", and where pgBackRest says nothing on the console, to the
  `ERROR:` line of its own log with every absolute path replaced by `<path>`. A
  test reads a value that exists only in a row of the restored table and
  insists it is nowhere in the record, and another insists a failed restic
  drill's reason carries neither the repository file nor the password file.
- **Yes**: the drill's own directory and socket path. They are the declaration's
  and an operator diagnosing a drill that did not open needs them — "the
  restored cluster did not accept a connection on `<dir>/sock` within 10m0s" is
  the sentence that says what to look at. The settings read back out of the
  cluster name that socket directory too.

#### Cleaning up, and proving it

The clean-up runs after a pass, after a failure, after the drill is cancelled,
and on the next start of the actuator after a kill or a host restart
(`SweepDrills`). In that order it: stops every unit the drill created and
**reads each unit's `ActiveState` back**; empties the directory; checks `/proc`
for any database still running out of anything under it; reads the directory
back; and only then records `removed`. A clean-up that cannot prove all of that
records `failed` with what it found, and the server reads such a drill as one
that did not work however its checks went.

This order is not an accident. The first version stopped the wrong unit name,
and the directory read back *empty* while a PostgreSQL was still running out of
it on its open inodes — a drill that would have reported success with a bank's
data still live on the host.

#### Proving a drill

The live tests in `live_drill_test.go`, `live_drill_isolation_test.go` and
`live_drill_barrier_test.go` are skipped unless `KV_DRILL_LIVE` names a fixture
root and the test runs as root. The fixture is not product code. What it has to
contain:

| Path under the root | What it is |
|---|---|
| `tools/bin` | `pgbackrest`, `restic`, `postgres`, `initdb`, `pg_ctl`, world-readable, with `tools/lib` (including `lib/postgresql`, the module directory) and `tools/share` (`postgres.bki` and the rest) for what they need. |
| `src` | A source PostgreSQL cluster, owned by the drill account, **running**, whose `postgresql.conf` looks like production's: archiving on, a real `archive_command`, an `archive_cleanup_command`, a `recovery_end_command`, `shared_preload_libraries`, `data_directory`, `external_pid_file`, `log_directory`, its own port and socket directory. |
| `wal` | `src`'s write-ahead log directory, **outside** the data directory, reached by the `pg_wal` symlink `initdb -X` makes. |
| `ts1`, `ts2` | Two tablespace directories of `src`, at the paths a restore would put them back at. These are the production paths a drill must not touch: the tests take a sha256 of every file under them and under `wal` before and after. |
| `repo` | A pgBackRest repository with a full backup of `src`. |
| `pgbackrest.conf` | Its configuration, with `lock-path`, `log-path` and `spool-path` the drill account can write, and `pg1-user=postgres`. |
| `pgbackrest-prod.conf` | A second configuration shaped like production's: `delta=y`, `force=y`, `link-all=y`, `archive-mode=preserve`, a `tablespace-map` aimed at `ts1`, and a `[global:restore]` section with two `recovery-option`s and `target-action=promote`. Two tests use it: one that this product refuses it, one that the barrier holds a restore that carries it. |
| `restic`, `restic-repository`, `restic-password`, `files` | A restic repository with a snapshot of `files`. |
| `drill` | The drill directory, root-owned, 0700, **on a filesystem of its own** — a loop-mounted image stands in for the volume a real host gives it. |
| `system-identifier` | What `pg_control_system()` said of `src`. |
| `secrets` | A value that is in a row of the restored table and nowhere else, so a test can insist it is nowhere in the record. |

The account the tests restore as is `kv-drdrill-acct`, created as a system
account with no home and no shell.

What the live tests then prove, beyond the earlier cases: that a full drill
leaves `ts1`, `ts2` and `wal` **byte for byte** as they were while production
is running on them; that `pgbackrest-prod.conf` is refused by option, file and
line; that the restored cluster reads back `data_directory`,
`external_pid_file`, `log_directory`, `shared_preload_libraries`,
`listen_addresses` and the rest as the drill's and not as production's file
said, with production's own pid file untouched; and that the barrier alone,
with the isolating arguments taken away, stops the restore at its first write
outside the drill directory.

## What the DBA grants

The actuator needs one login role and one grant. It needs no superuser, no
`pg_ctl`, no shell on the database host, no membership in `pg_monitor`, and no
access to any table.

```sql
CREATE ROLE kloudview_promote LOGIN;
GRANT EXECUTE ON FUNCTION pg_promote(boolean, integer) TO kloudview_promote;
```

That is the whole of it on a stock cluster. `pg_promote(boolean, integer)` is the
one function here that PostgreSQL revokes from `PUBLIC` at initdb. The others
the actuator calls are left executable by `PUBLIC`, so a plain `LOGIN` role can
already run them.

| Function | What the actuator uses it for | Grant needed on a stock cluster |
|---|---|---|
| `pg_promote(boolean, integer)` | The promote itself | Yes |
| `pg_is_in_recovery()` | Proving the host is a standby | No |
| `pg_control_system()` | The cluster's system identifier | No |
| `pg_control_checkpoint()` | The timeline, before and after | No |
| `pg_last_wal_receive_lsn()` | How far the standby has received | No |
| `pg_last_wal_replay_lsn()` | How far it has replayed | No |
| `pg_current_wal_lsn()` | Proving the cluster accepts writes | No |
| `current_setting('server_version')` | The version, for the record | No |

This holds for PostgreSQL 13 through 17. It is read from PostgreSQL's own
`system_functions.sql` and `system_views.sql`, where `pg_promote(boolean,
integer)` is the only one of these with a `REVOKE EXECUTE ... FROM public` line,
and from the C source, where none of these functions carries a `superuser()`
check of its own.

A site that has revoked more than initdb does needs those grants back for this
role. Ask the cluster rather than guess:

```sql
SELECT p.proname,
       has_function_privilege('kloudview_promote', p.oid, 'EXECUTE') AS may_execute
FROM pg_proc p
WHERE p.proname IN ('pg_promote', 'pg_is_in_recovery', 'pg_control_system',
                    'pg_control_checkpoint', 'pg_last_wal_receive_lsn',
                    'pg_last_wal_replay_lsn', 'pg_current_wal_lsn')
ORDER BY 1;
```

Every row has to say `t`. Grant what does not:

```sql
GRANT EXECUTE ON FUNCTION pg_control_system() TO kloudview_promote;
GRANT EXECUTE ON FUNCTION pg_control_checkpoint() TO kloudview_promote;
GRANT EXECUTE ON FUNCTION pg_is_in_recovery() TO kloudview_promote;
GRANT EXECUTE ON FUNCTION pg_last_wal_receive_lsn() TO kloudview_promote;
GRANT EXECUTE ON FUNCTION pg_last_wal_replay_lsn() TO kloudview_promote;
GRANT EXECUTE ON FUNCTION pg_current_wal_lsn() TO kloudview_promote;
```

The role also needs `CONNECT` on the declared database, which `PUBLIC` holds by
default. Grant it where a site has revoked it.

```sql
GRANT CONNECT ON DATABASE postgres TO kloudview_promote;
```

A permission failure is reported as such. The actuator names `EXECUTE on
pg_promote and on the pg_control functions` when PostgreSQL answers SQLSTATE
42501, so a missing grant reads as a missing grant and not as a database that
would not answer.

### Letting it in

Two routes. Pick one.

**Peer, for root.** The actuator's unit runs as `root`, so peer authentication
maps the operating system account `root` onto the declared role. Nothing is
stored, so there is nothing to steal and nothing to rotate.

In `pg_hba.conf`:

```
# TYPE  DATABASE  USER               ADDRESS  METHOD
local   postgres  kloudview_promote           peer map=kloudview_actuator
```

In `pg_ident.conf`:

```
# MAPNAME             SYSTEM-USERNAME  PG-USERNAME
kloudview_actuator    root             kloudview_promote
```

**A root-owned password file.** For a cluster the actuator reaches over TCP, or
where peer is not available.

```
# TYPE  DATABASE  USER               ADDRESS        METHOD
host    postgres  kloudview_promote  192.0.2.11/32   scram-sha-256
```

Name the file in the declaration as `passwordFile`. It is held to the same rule
as the declaration itself, owned by root and writable by nobody else, and
refused otherwise, because a password file the agent account could rewrite is a
role the agent account controls. The password is never in
`/etc/kloudview/actions.json`, never in a log line and never in an answer, and
the agent account, which can read neither file, never learns it.

```
install -m 0600 -o root -g root /dev/null /etc/kloudview/ledger.pgpass
```

Reload as a superuser after either change. Neither file needs a restart.

```sql
SELECT pg_reload_conf();
```

### Finding the system identifier

The declaration and every promote name it, and a mismatch refuses the promote.
Read it on the cluster:

```sql
SELECT system_identifier FROM pg_control_system();
```

Or from the host, without a connection:

```
pg_controldata /var/lib/postgresql/17/main | grep 'Database system identifier'
```

A primary and its standby share one identifier. That is the point. The
identifier says which database this is, and a standby restored from somewhere
else does not have it.

## What the hardened unit leaves open

The actuator's unit narrows what a bug in it could reach. None of it narrows
what it may **do**. That is `/etc/kloudview/actions.json`, and nothing else.

Four things stay open, and an operator should know all four.

**It is root and it talks to PID 1's private bus.** systemd authorises stop,
start and mask by the caller's uid rather than by a capability, so a helper that
was not root could not do the one thing it exists for. A bug in the actuator is
a root bug. There is no setting that changes this.

**`CAP_NET_ADMIN` can change any address on any interface.**

```
CapabilityBoundingSet=CAP_NET_ADMIN CAP_NET_RAW
```

Those two are the whole set. `CAP_NET_ADMIN` adds and removes the address, and
`CAP_NET_RAW` sends the ARP probe and the announcement. Neither is narrowed to
one interface or one address by the kernel. The only thing that stops the
actuator touching another address is the declaration.

**`systemctl mask` is carried out by PID 1, not by this process**, and the
second hold is not. `ProtectSystem=strict` makes the whole filesystem read-only
to the actuator with two exceptions, and neither limits which unit can be held,
because the declaration is what limits that.

```
ProtectSystem=strict
ReadWritePaths=/var/lib/kloudview-actuator
ReadWritePaths=-/etc/systemd/system.control
```

The second line is what a control-mask needs: `systemctl` has no verb that
writes into that directory, so the actuator writes the symlink itself. It is
the only path under `/etc` it may write. **The customer's own unit files, in
`/etc/systemd/system`, stay read-only to it**, which is the reason the hold is
a file one directory higher rather than a drop-in beside their unit. The
leading dash means a host whose directory was removed still runs every other
action and refuses only a fence that would need it. Measured on systemd 255: a
process under exactly these settings writes
`/etc/systemd/system.control/<unit>`, the symlink is there outside the mount
namespace, and `/etc/systemd/system` and `/etc` are both read-only to it.

**`IPAddressDeny` is not set.** A declared cluster may be on another host, so the
unit cannot refuse outbound addresses without refusing a legitimate promote.

```
RestrictAddressFamilies=AF_UNIX AF_NETLINK AF_PACKET AF_INET AF_INET6
```

`AF_UNIX` reaches systemd and a local database, `AF_NETLINK` is how `ip` talks
to the kernel, `AF_PACKET` is the ARP probe, and the two internet families are
for a cluster that is not on this host.

The system call filter:

```
SystemCallArchitectures=native
SystemCallFilter=@system-service
SystemCallFilter=~@mount @swap @reboot @module @obsolete @raw-io
```

The rest of the unit is `NoNewPrivileges=true`, `ProtectHome=true`,
`PrivateTmp=true`, `ProtectKernelTunables=true`, `ProtectKernelModules=true`,
`ProtectKernelLogs=true`, `ProtectControlGroups=true`, `ProtectClock=true`,
`RestrictNamespaces=true`, `RestrictRealtime=true`, `RestrictSUIDSGID=true`,
`LockPersonality=true`, `MemoryDenyWriteExecute=true`, `DevicePolicy=closed`,
`KeyringMode=private` and `UMask=0077`.

The process is socket-activated and stops after 15 minutes with nothing to do.
systemd starts it again on the next request, so a host that recovers nothing for
weeks runs no privileged process in between. The unit sets `Restart=no` and
`StartLimitIntervalSec=0`, because a start limit would turn a host that recovers
often into a host that cannot.

## Where the evidence is

```
/var/lib/kloudview-actuator/journal.log
```

One JSON object per line, appended and synced. A `begin` line goes down before
the host is touched and an `end` line after it. A log written only afterwards is
missing in exactly the window that needs it, between the change taking effect
and anybody hearing about it.

Each line names the run, the step, the idempotency key and the declaration
digest, so a line here and a step in the server's run record find each other
without either trusting the other.

```json
{"at":"2026-12-29T02:14:07.918233471Z","phase":"begin","action":"service.fence","key":"4f2a9c7d1b6e38054a1c7f93d2b6e081","runId":"run-1767056047918233471","stepId":"operation-run-1767056047918233471-4","declarationDigest":"9b1d4e2f7a0c8351"}
{"at":"2026-12-29T02:14:11.204881027Z","phase":"end","action":"service.fence","key":"4f2a9c7d1b6e38054a1c7f93d2b6e081","runId":"run-1767056047918233471","stepId":"operation-run-1767056047918233471-4","declarationDigest":"9b1d4e2f7a0c8351","status":"succeeded","outcome":"fenced","facts":{"activeState":"inactive","fences":"1","fragmentPath":"/etc/systemd/system/core-banking-api.service","hold":"mask","holdPath":"/etc/systemd/system/core-banking-api.service","loadState":"masked","maskedByActuator":"true","outcome":"fenced","portsChecked":"8443,9100","proofHeld":"true","proofInactive":"true","proofNoProcesses":"true","proofPortsClosed":"true","result":"success","subState":"dead","unit":"core-banking-api.service","unitFileState":"masked","wasUnitFileState":"enabled"}}
```

**A journal that cannot be written refuses the action.** On a full disk this
helper stops being able to account for itself, and a privileged action nobody
can account for is worse than a recovery that stops and asks for a person. The
refusal names the file and says the action was not carried out, so it reads as
the disk problem it is.

Beside the journal are two more things, in the same root-owned 0700 directory.
`ledger` holds what the actuator started and finished under each key, which is
what makes a redelivered step safe. `fenced` holds one file per held unit,
recording the unit's state before the first fence and every hold this actuator
put on since, which is what makes an unfence exact. The actuator will not start
if it cannot open that directory. A helper that cannot record what it is about
to do must not do it.

```json
{"unit":"ledger-db.service","at":"2026-12-29T02:14:07Z","lastAt":"2026-12-29T02:19:31Z","fences":2,"wasUnitFileState":"enabled","wasMasked":false,"holds":["control-mask"],"maskedByUs":true,"wasFragmentPath":"/etc/systemd/system/ledger-db.service"}
```

Each of these is written to a temporary name, synced, renamed, and the
directory synced after the rename, and all of that happens before the unit is
touched. A fence is often followed within seconds, on purpose, by the power to
that server being cut, and a record that reached no further than the page cache
is a unit held down by a mask with nothing to say who put it there. The journal
line is written the same way, directory included: `O_CREAT` on a host's first
line makes a directory entry, and an unsynced directory entry is a journal the
same cut takes away whole.

The actuator also writes to the system journal under its own unit. The startup
line says which declaration it read, its state, its digest and how many entries
it holds, so an operator reading `journalctl -u kloudview-actuator` after an
install sees the limit rather than inferring it from a refusal later. A host
holding a unit stopped says so at every start.

## Installing it

The actuator is off. Ask for it with `--actuator`.

```bash
curl -fsSL https://kloudview.example.com/api/v1/agent-install.sh | sudo sh -s -- <token> --actuator
```

See [The actuator](agent-installation.md#the-actuator) in the agent installation
guide for the option itself, and
[deploy/ansible/README.md](../deploy/ansible/README.md) for the Ansible
variables. The console's install dialog has no actuator toggle, so a host that
is to have one is installed from the command line or by Ansible.

What it writes:

| Path | Mode | What it is |
|---|---|---|
| `/usr/local/lib/kloudview/kloudview-actuator` | 0755 root | A copy of the agent binary the installer just verified, run as `kloudview-actuator actuator serve`. |
| `/etc/systemd/system/kloudview-actuator.socket` | 0644 root | The socket unit. systemd creates the socket, so its owner and group are not this process's to choose. |
| `/etc/systemd/system/kloudview-actuator.service` | 0644 root | The service unit. |
| `/var/lib/kloudview-actuator` | 0700 root | The journal, the record and the fence records. |
| `/etc/kloudview/actions.json` | 0600 root | Created as `{"version":1}` only when there is none. A rerun never widens or narrows what an operator wrote. |
| `/etc/kloudview/actions.json.example` | 0644 root | A filled-in copy to start from. Never read by the actuator. |

Then it reloads systemd, enables and restarts `kloudview-actuator.socket`, and
runs `actuator check`. The install ends with `actuator: on` and, on a fresh
install, a note saying the actuator allows nothing yet and where to say what it
allows.

### Updating it

Run the installer again with `--actuator`. That is the only way.

The agent's self-update cannot touch the actuator and is not meant to. Self-update
replaces `/var/lib/kloudview/bin/kloudview-agent` as the `kloudview` account,
and that account can write neither `/usr/local/lib/kloudview` nor the binary in
it. The two halves are updated separately on purpose. The half that talks to the
network can be replaced by something the network offered. The half that is root
cannot.

The two halves agree on a protocol version. A request whose version does not
match is refused, and the refusal says to reinstall the actuator with the agent
installer so the two match. An agent updated past an actuator that was not
reinstalled reads as that refusal rather than as a half-understood request.

The installer renames the new binary over the old one rather than writing in
place, because replacing a running executable fails with `ETXTBSY`.

### Rerunning without it takes it off

The installer is what decides this host's answer. A rerun without `--actuator`
removes it, because a silent keep would leave power in place that nobody asked
for twice. `--no-actuator` says the same thing explicitly.

## Removing it

```bash
curl -fsSL https://kloudview.example.com/api/v1/agent-install.sh | sudo sh -s -- <token> --no-actuator
```

First it lets go of every unit it is holding down, whichever hold each one has,
and prints each one.

```text
core-banking-api.service: the mask is gone and the service is still stopped (released). Start it with: systemctl start core-banking-api.service
ledger-db.service: the control-mask is gone and the service is still stopped (released). Start it with: systemctl start ledger-db.service
```

A hold whose record does not read back is **not** taken off, because nothing
says whether that mask is this actuator's or a person's. The line says so, the
removal reports a failure, and the warning names the journal to read and the
command to run once that is settled.

**Released is not started.** A removal does not start services. A host left with
a unit masked and nobody told is the worst thing an uninstall can leave behind,
so every released unit is named and every line says the service is still stopped.

It disables and stops the socket, then removes the two unit files, the binary,
and the directory the binary was in when nothing else is left in it.

What it keeps, and where:

| Kept | Why |
|---|---|
| `/var/lib/kloudview-actuator` | This host's account of what it was told to do and by which run. An uninstall is not a reason to destroy it. |
| `/etc/kloudview/actions.json` | An operator wrote it. It is not the installer's to delete. |
| `/etc/systemd/system.control` | systemd's own directory, which it creates itself for `systemctl set-property`. The installer makes sure it is there; it does not own it, and removes only the holds it put in it. |

Nothing reads either of them once the actuator is gone. Delete them by hand if
the host is being decommissioned, or use Ansible's `absent` state, which does
treat removal as a decommission and deletes both. See
[deploy/ansible/README.md](../deploy/ansible/README.md).

### The agent uninstaller does not remove the actuator

`agent-uninstall.sh` takes the agent off the host. It deletes `/etc/kloudview`,
which takes `actions.json` with it, and it deletes the `kloudview` account and
group. It does not touch the actuator's units, its binary or
`/var/lib/kloudview-actuator`, and **it does not release a held unit**.

So on a host with an actuator, remove the actuator first:

```bash
sudo sh /root/kloudview-agent-install.sh <token> --no-actuator
sudo sh /root/kloudview-agent-uninstall.sh
```

In that order the holds are released and named. In the other order the units
stay masked, the socket unit names a group that no longer exists, and nothing
says so.

## What has been proven

Worth knowing before this is relied on at a site, because the actions are not
all equally well tested.

| Action | Proven against |
|---|---|
| The declaration, every rule and every refusal | Real files and real directories, refused and accepted, in the test suite. |
| `service.restart`, `service.start`, `service.fence`, `service.unfence` | The proofs, both holds, every order of fence, unfence and a person's own mask, the port reads and the fence record, against a substituted `systemctl` and a substituted `/proc/net`. The control-mask's own symlink is written by the real code into a real directory, and the fake models the load path over it. The tests assert which verb was run on which unit and in which order, including that a unit a person had already masked is never masked or unmasked by this. |
| The `control-mask` hold itself | Measured on a live host, systemd 255, with a unit file in `/etc/systemd/system`: it holds against a manual start, `Restart=always`, a timer and a `Requires=` dependent, and survives `daemon-reload` and `daemon-reexec`. Read in systemd's documentation and source for 239, 249, 252 and 255. **Not proven across a real reboot**, which no test on a shared host can do; what a reboot needs is that the hold is a file under `/etc`, and that is asserted. |
| The record surviving a power cut | The syncs and their order, in the test suite. **No real power cut.** |
| The installer's actuator half | Run against a scratch root, including a rerun that keeps an operator's declaration and a removal that reports what it let go of. |
| `postgres.promote` | **A substituted database session only.** The refusals, the waiting and the facts are each a test; no promote in this build has been run against a real PostgreSQL cluster. The first site to promote is the first to run one. |
| `vip.add`, `vip.remove` | The ordering, the probe refusal, the read-back and the persistent-configuration report, against a substituted `ip` and a substituted ARP prober. No real packet socket, and no real segment. |
| `drill.start`, `drill.status`, `drill.release` with **pgBackRest** | **Run for real**, as root, against pgBackRest 2.60.2 and PostgreSQL 17.2: a real repository restored, the cluster started on its own socket, every forced setting read back out of it, the point read from the database, the declared checks asked, the data removed and the directory read back. Also for real: a copy of another cluster refused, a repository whose stored files were altered (pgBackRest exit 29, which for a file altered in place is zlib failing to decompress it, read out of the tool's own log), an archive missing the segments the copy needs, a directory that already holds something, a size limit larger than the free space, a cluster that never finishes recovery, a restored cluster carrying its production `primary_conninfo` and put in standby mode, and the sweep that cleans up after a killed process. |
| `drill.start` with **restic** | **Run for real**, restic 0.20.0: a snapshot restored, `check --read-data-subset=5%` run, a declared sample compared against the repository's own record of it, a sample the snapshot does not hold failed, and a wrong key failed with the tool's own words and none of the declaration's paths. |
| A drill with **XtraBackup or mariabackup** | **Not offered and not claimed.** See above. |
| A drill across a real **host restart** | **Not proven.** The sweep is proven against the exact state a kill leaves on disk — a real restore's data, a cluster running out of it, a claim and a `running` record — and it removed all of it. A reboot was not performed on this shared host. |

Before relying on a promote or an address move, run the procedure once as a dry
run and then once for real on a host that is not carrying production, and
compare the answer's facts against what the cluster and the interface say
themselves.
