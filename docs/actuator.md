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
| Learn what the declaration holds | The actuator tells the agent which units may be acted on with which verbs, and the names of the declared clusters and addresses. Never a path, a port, a system identifier or an address. |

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
| More than 64 services, clusters or addresses | Refused. A host declares a handful, not a fleet's worth. |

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
service: core-banking-api.service [restart start fence] ports=8443,9100
service: nginx.service [restart]
postgres: ledger systemIdentifier=7312345678901234567
vip: ledger-service 192.0.2.50/24 on eth0
```

A host that is holding a unit stopped says so on a `held:` line, with the time
the hold went on and whether the actuator is what masked it.

The actuator reads the declaration again for every request. An operator who
narrows the file has narrowed it from the next request, with nothing to restart.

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

So the fence masks the unit first and then stops it, in that order. Between a
stop and a mask there is a window in which `Restart=`, a dependency or a timer
brings the service straight back.

Before it masks anything it writes down what the unit's state was, so an unfence
can put back exactly what the fence changed and nothing else.

#### A unit this cannot hold

A mask is a symlink at `/etc/systemd/system/<unit>`. When the unit's own file is
already at that path, systemd will not put the symlink over it, and there is no
second place to put one: `/etc/systemd/system` outranks `/run/systemd/system`, so
a runtime mask of such a unit has no effect at all. Both were measured on a live
host running systemd 255.

So a unit whose own file is in `/etc/systemd/system` cannot be held down, and the
fence refuses it and leaves the host exactly as it found it. The refusal names
the file that is in the way and what to do about it: move the unit to
`/usr/lib/systemd/system` and keep only a drop-in in
`/etc/systemd/system/<unit>.d/`.

Stopping the service anyway would be worse than refusing. A timer, a dependency
or `Restart=` brings it back seconds later while the procedure carries on
believing it is down, and a failover that believes the old primary cannot write
is the failure this helper exists to prevent.

This affects units an operator wrote by hand and units a product installed into
`/etc/systemd/system`. A unit a package installed, which is where a bank's
database, web server and application servers normally live, masks normally. Run
`kloudview-actuator actuator check` after writing the declaration and before the
first failover: it reads each declared unit and says which of them cannot be
held, so this is found at install time rather than during a recovery.

Then it proves it. Four proofs, each a fact in the answer whether it holds or not.

| Proof | Fact | What it reads |
|---|---|---|
| The unit is down | `proofInactive` | `ActiveState` is `inactive` or `failed`. |
| The hold is in force | `proofHeld` | `LoadState` is `masked`. That is systemd's own answer to "what would I load for this unit", so it reads `masked` only when the unit it would load is the mask. The exit code of the mask is not the test, and neither is `FragmentPath`: on systemd 255 that is the symlink's own path and never `/dev/null`, which a live host settled. |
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

### service.unfence

`service.unfence` releases the hold. **It does not start the service.** A fence
is asked for when a service must not write, and letting it go and starting it
are two decisions. A procedure that wants both says `service.unfence` and then
`service.start`.

It puts back only what the fence changed. A unit a person had already masked
before the fence keeps its mask, because the record says the fence did not put
it there. A unit that was disabled keeps that too. An operator who masked a
service last week has said something, and a recovery that quietly unmasked it
would have overruled them.

A unit this actuator is not holding is answered, not refused. The answer says
there was nothing to release.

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

**`systemctl mask` is carried out by PID 1, not by this process.**
`ProtectSystem=strict` makes the whole filesystem read-only to the actuator with
one exception, and it still does not limit which unit can be masked, because the
actuator asks systemd and systemd writes the symbolic link. Again, only the
declaration limits that.

```
ProtectSystem=strict
ReadWritePaths=/var/lib/kloudview-actuator
```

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
{"at":"2026-12-29T02:14:11.204881027Z","phase":"end","action":"service.fence","key":"4f2a9c7d1b6e38054a1c7f93d2b6e081","runId":"run-1767056047918233471","stepId":"operation-run-1767056047918233471-4","declarationDigest":"9b1d4e2f7a0c8351","status":"succeeded","outcome":"fenced","facts":{"activeState":"inactive","loadState":"masked","maskedByActuator":"true","outcome":"fenced","portsChecked":"8443,9100","proofHeld":"true","proofInactive":"true","proofNoProcesses":"true","proofPortsClosed":"true","result":"success","subState":"dead","unit":"core-banking-api.service","unitFileState":"masked","wasUnitFileState":"enabled"}}
```

**A journal that cannot be written refuses the action.** On a full disk this
helper stops being able to account for itself, and a privileged action nobody
can account for is worse than a recovery that stops and asks for a person. The
refusal names the file and says the action was not carried out, so it reads as
the disk problem it is.

Beside the journal are two more things, in the same root-owned 0700 directory.
`ledger` holds what the actuator started and finished under each key, which is
what makes a redelivered step safe. `fenced` holds one file per held unit,
recording what that fence changed, which is what makes an unfence exact. The
actuator will not start if it cannot open that directory. A helper that cannot
record what it is about to do must not do it.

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

First it lets go of every unit it is holding down, and prints each one.

```text
core-banking-api.service: the hold is gone and the service is still stopped (released). Start it with: systemctl start core-banking-api.service
```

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
| `service.restart`, `service.start`, `service.fence`, `service.unfence` | The proofs, the mask precedence case, the port reads and the fence record, against a substituted `systemctl` and a substituted `/proc/net`. The tests assert which verb was run on which unit and in which order, including that a unit a person had already masked is never masked or unmasked by this. No real `systemctl` has been driven by the test suite. |
| The installer's actuator half | Run against a scratch root, including a rerun that keeps an operator's declaration and a removal that reports what it let go of. |
| `postgres.promote` | **A substituted database session only.** The refusals, the waiting and the facts are each a test; no promote in this build has been run against a real PostgreSQL cluster. The first site to promote is the first to run one. |
| `vip.add`, `vip.remove` | The ordering, the probe refusal, the read-back and the persistent-configuration report, against a substituted `ip` and a substituted ARP prober. No real packet socket, and no real segment. |

Before relying on a promote or an address move, run the procedure once as a dry
run and then once for real on a host that is not carrying production, and
compare the answer's facts against what the cluster and the interface say
themselves.
