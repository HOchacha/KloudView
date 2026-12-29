# Agent installation

## Enrollment tokens

Issue a token from **Agents → Install agent**. It is shown once, expires on its own
(1 minute to 1 hour), and can be bound to a hostname, a CIDR, or both; a bound token
presented by another host is refused with `403 token_host_mismatch`.

`KLOUDVIEW_ENROLLMENT_TOKEN` on the server remains valid for unattended installs. Leave
it unset to accept only console-issued tokens.

After enrolling, the agent stores a credential of its own at
`KLOUDVIEW_STATE_PATH`, so it reconnects after a reboot or a network outage without a
new token. The enrollment token bounds the *first* connection only.

## One-line install

Issue a token from **Agents → Install agent** and run the command it shows on the
target host:

```bash
curl -fsSL https://kloudview.example.com/api/v1/agent-install.sh | sudo sh -s -- <token>
```

The script picks the build for the host's architecture, verifies its SHA-256 against
the digest the server published, creates the unprivileged `kloudview` account,
installs the binary under `/var/lib/kloudview/bin`, writes `/etc/kloudview/agent.env`,
and enables the systemd unit. The remote shell and automatic updates stay off unless
asked for over https; see [Terminal and automatic updates](#terminal-and-automatic-updates). The token is an argument, so it never appears in the
URL or in a proxy log.

The script's URLs are `KLOUDVIEW_PUBLIC_URL` on the server; set it behind a TLS
ingress ([why](deployment.md#behind-a-tls-ingress)). Over plain HTTP the script can be replaced in transit by anyone on
the network path, and it is piped into a root shell — serve the console over HTTPS
before using this on a network you do not control.

### Pinning the server's CA

With a private CA, give the installer the PEM and the fingerprint you took from
it on the machine that made it ([how](deployment.md#a-private-ca-for-the-agents)):

```bash
curl -fsSL --cacert server-ca.pem https://kloudview.example.com/api/v1/agent-install.sh \
  | sudo sh -s -- <token> --ca-file /root/server-ca.pem --ca-sha256 <hex>
```

| Option | What it does |
|---|---|
| `--ca-file <path>` | a PEM already on this host, put there by hand or by Ansible |
| `--ca-url <url>` | fetch the PEM. That fetch is the one that would need the CA it is fetching, so it is not verified by TLS and `--ca-sha256` is required with it |
| `--ca-sha256 <hex>` | the PEM's sha256, in either letter case and with or without the colons `openssl` prints. It is checked before the file is installed or used by any download, and a mismatch installs nothing |

The installer then puts the PEM at `/etc/kloudview/server-ca.pem`, root-owned and
`0644`, downloads the binary with `curl --cacert`, and writes
`KLOUDVIEW_SERVER_CA` so the agent verifies the server the same way afterwards.

Without `--ca-sha256` the PEM is trusted for being where it was put rather than
for being checked, and the installer says so. The fingerprint is what makes a
first install something other than trust on first use, so take it from the
machine that made the CA, not over the network.

**A script fetched over plain http stays untrusted whatever you pass it.**
Whoever can alter that connection can alter the script, including the part that
checks the fingerprint and including any warning it prints. Fetch it over https,
or copy it to the host out of band.

### Installing while the server is still on http

The agent refuses to start on an `http://` server URL. An install against one
writes `KLOUDVIEW_ALLOW_INSECURE_HTTP=true` so the host does not come back to a
service that will not start, and prints what that costs. The server also offers
no agent build to an agent reaching it in the clear, so such a host cannot
update itself onto a build that would refuse its own URL. The order for moving a
fleet across is in
[Moving agents from http to https](deployment.md#moving-agents-from-http-to-https).

### Collection options

The agent runs unprivileged, so what it can read is decided by group membership. Each
collection is enabled by default and can be turned off, in the console's install
dialog or as an argument:

| Option | Turns off |
|---|---|
| `--no-logs` | Journal and `/var/log` reads, and log streaming. Skips `systemd-journal` and `adm` |
| `--no-containers` | Container discovery and cgroup usage. Skips the container runtime group |
| `--no-vms` | The hypervisor, so no virtual machines are discovered. Skips `libvirt` |
| `--no-persistent-journal` | Keeping the journal across reboots. See [Reboot logs](#reboot-logs) |

The remote shell and automatic updates are off unless asked for. See
[Terminal and automatic updates](#terminal-and-automatic-updates).

```bash
curl -fsSL https://kloudview.example.com/api/v1/agent-install.sh | sudo sh -s -- <token> --no-logs
```

Skipping a group is not cosmetic: an agent without `systemd-journal` starts normally
and reports severity counters of zero, which reads as a quiet node rather than a blind
one. Without the container runtime group, a host running containers reports none. The
installer prints the groups it actually granted and warns about any that the host does
not have.

### Terminal and automatic updates

| Option | Turns on |
|---|---|
| `--terminal` | Approval-gated shell sessions (`KLOUDVIEW_TERMINAL_ENABLED=true`) |
| `--auto-update` | The server may replace the agent binary (`KLOUDVIEW_AUTO_UPDATE=true`) |

Both let whoever controls the agent's connection to the server run code on the host:
the shell runs the commands it is sent, and an update installs the binary it is
offered. Over plain http anyone on the network path between the host and the server
could be that party, so the installer refuses both unless the server address it
writes is https. The install still goes ahead, with both off, and ends with:

```text
WARNING: --terminal refused: the server is http://192.0.2.10:9080, plain http, where anyone on the network path could send this host commands or a binary. Serve the console over https (docs/agent-installation.md, Terminal and automatic updates) and run the installer again with its https address.
```

http to the host itself (`127.0.0.1`, `localhost` or `[::1]`) is allowed: it crosses
no network, which is the case for a development server on the same machine or a local
TLS tunnel. `127.0.0.1.example.com` is not loopback. The console's install dialog
applies the same rule: served over plain http, it disables both toggles and says why.

`--no-terminal` and `--no-auto-update` are still accepted, and keep both off.

**Reinstalling turns them off.** The installer rewrites `/etc/kloudview/agent.env`
on every run, so a rerun without `--terminal` or `--auto-update`, or over plain http,
turns off what the host had on, and says so:

```text
NOTE: terminal was on for this host and is now off. Run the installer with --terminal over https to keep it.
```

To keep either on a host, rerun with the option and an https server address.

Log collection resumes where it stopped. The agent stores the journal cursor of
each window the server accepted, in `journal-cursor` beside its identity, and seeks
past it on the next start, so a restart -- a self-update, a crash, a reboot -- leaves
no gap and re-sends nothing. A cursor the journal no longer holds is discarded and
collection starts at the present.

The installer is safe to re-run, which is how an agent is upgraded. It renames the new
binary over the old one rather than writing in place, restarts the unit so the new
build takes effect, and leaves `/var/lib/kloudview/agent.json` alone, so the host keeps
its registration and the fresh token goes unused.

The binary lives under the state directory rather than `/usr/local/bin` so the agent
can replace it during a self-update without running as root.

### The actuator

| Option | Turns on |
|---|---|
| `--actuator` | A separate root-owned helper that can restart, start and hold down a service, promote a PostgreSQL standby and move a virtual IP on this host |

Without it nothing on the host changes. The agent runs as the unprivileged
`kloudview` account with `NoNewPrivileges=true`, and under those settings systemd
refuses it every `systemctl` verb but a read. With it, a procedure an approver
signs off in the console can stop a service on this host and hold it down so
nothing starts it again, promote a database, and move a service address.

**Installing it adds no power.** What the helper may do is decided by
`/etc/kloudview/actions.json` on the host, which the installer creates as
`{"version":1}`. That allows nothing. Until somebody with root on the host
writes into that file, every action is refused. Neither the server nor the agent
can read it or change it.

```bash
curl -fsSL https://kloudview.example.com/api/v1/agent-install.sh | sudo sh -s -- <token> --actuator
```

The install prints `actuator: on`, and on a fresh host a note saying the actuator
allows nothing yet and where to say what it allows. It leaves a filled-in example
beside the declaration at `/etc/kloudview/actions.json.example`.

What it writes:

| Path | Mode | What it is |
|---|---|---|
| `/usr/local/lib/kloudview/kloudview-actuator` | 0755 root | A copy of the agent binary the installer just verified |
| `/etc/systemd/system/kloudview-actuator.socket` | 0644 root | Creates `/run/kloudview-actuator.sock`, root-owned, group `kloudview`, mode 0660 |
| `/etc/systemd/system/kloudview-actuator.service` | 0644 root | The helper itself, socket-activated, stopping again when nothing has asked for anything |
| `/var/lib/kloudview-actuator` | 0700 root | Its journal, its record and what each hold changed |
| `/etc/kloudview/actions.json` | 0600 root | What this host allows, created empty and only when there is none |

The binary is a root-owned copy in a directory the `kloudview` account cannot
write, which is what keeps the agent's self-update out of it. Update the actuator
by running the installer again with `--actuator`. There is no other way, and the
server cannot do it.

Unlike `--terminal` and `--auto-update`, this option is not refused over plain
http. Nothing the server sends decides what the helper does, so a server reached
in the clear cannot widen it. A procedure still reaches the host over that
connection, so serve the console over https before you rely on one.

`--no-actuator` removes it. It first lets go of every unit the helper is holding
down and names each one, and says that each service is still stopped. The
journal, the record and the declaration are kept. A rerun without `--actuator`
removes it too, because the installer is what decides this host's answer.

Read [the actuator guide](actuator.md) before you write the declaration. It
covers the file field by field, every refusal and what to do about it, what each
action proves and does not prove, the one grant a DBA makes for a promote, and
what a fully compromised agent account can still ask for.

The console's install dialog has no actuator toggle. Install a host that is to
have one from the command line, or set `kloudview_agent_actuator: true` in
Ansible (see [deploy/ansible/README.md](../deploy/ansible/README.md)).

### Reboot logs

The logs that say why a node rebooted are only there after the reboot if journald
writes them to disk. With its default `Storage=auto`, journald does that only when
`/var/log/journal` exists; otherwise it writes to `/run`, which the reboot empties.
Ubuntu's systemd package creates the directory on a fresh install (Debian 244.1-2,
so Ubuntu 20.04 and later), but a minimal image, a container-built host or an
operator can leave a node without it.

By default the installer creates `/var/log/journal` when it is missing, with the
ownership, mode and ACLs systemd's own `tmpfiles.d` sets, and runs
`journalctl --flush` to move the current journal there. It writes no journald
configuration and does not restart journald. The journal's size stays journald's
own limit: 10% of the filesystem, at most 4G.

If `journald.conf` or any `journald.conf.d` file already sets `Storage=`, the
directory is not created and the installer prints where it is set. A rerun on a
host that already keeps its journal changes nothing.
`--no-persistent-journal` (the install dialog's "Reboot logs" toggle, or
`kloudview_agent_persistent_journal: false` in Ansible) skips all of this.

Each node's detail page shows **Reboot logs**: "Kept across reboots" when journald
writes under `/var/log/journal`, "Lost at reboot" when it writes under `/run`, and
"Unknown" for an agent older than this check. The uninstaller leaves
`/var/log/journal`, which holds the host's own logs.

## Virtual machines

Where libvirt is present, the agent reads `virsh domstats` and reports the
hypervisor's view of each guest: state, vCPU count, host CPU time, assigned memory,
and cumulative disk and network I/O. Guest memory usage appears only when the guest
runs the VirtIO balloon driver.

This is deliberately the host side of the boundary. A guest's filesystem usage, its
processes, and its logs are not visible from the hypervisor at any collection depth —
a guest filesystem filling up produces no signal here. Install an agent inside the
guest to monitor it as a node.

libvirt's official Go binding needs cgo, which would end the single static binary, so
the agent shells out to `virsh` as it already does for `docker` and `systemctl`.

## Automatic updates

Build the binaries with `make verify-agent-binaries VERSION=x.y.z`, which also records
the version the server checks the release directory against, and point the server at
them with `KLOUDVIEW_AGENT_RELEASE_PATH` (Compose mounts `./dist`). Set
`KLOUDVIEW_AGENT_TARGET_VERSION` to the version agents should run; while it is unset
no update is advertised.

A target that does not match the version the binaries were stamped with is served to
nobody, since an agent that installed it would still be unmatched and would download
again every heartbeat. The Agents page says so - naming the build that is published and
the target that was asked for - rather than reporting a fleet that never takes it.

Each heartbeat returns the target version and the available builds with their SHA-256
digests and a signature. An agent started with `KLOUDVIEW_AUTO_UPDATE=true` verifies
that signature **before it downloads anything**, then downloads the build for its
architecture bounded by the signed length, requires exactly the signed size and digest,
keeps the previous binary as `<binary>.previous`, and exits so systemd starts the new
build. Any refusal leaves the running binary untouched.

The digest and the size arrive from the same place as the download, so they are not
what makes an update safe. The signature is: its private key never reaches the server,
so a server that has been taken over cannot install a binary of its own. The agent
rebuilds the signed bytes from the advertised fields and takes `os` and `arch` from its
own build, so editing any signed field is caught. The running version is the floor, so
a genuine older release replayed at the fleet is refused as a downgrade.

`apps/agent/internal/selfupdate/keys.go` ships with **no key**, because no production
key has been generated yet. A build from it refuses every update with
`no_release_key` and installs nothing; there is no fallback to the old digest-only
check. Publishing a build with no `.sig` beside it is withheld from every agent while a
target version is set, and the Agents page says the published build is not signed. Key
generation, custody, offline verification, the out-of-band first install and the
revocation procedure are in [release signing](release-signing.md).

The installer turns this on only with `--auto-update` and an https server address;
see [Terminal and automatic updates](#terminal-and-automatic-updates). Without it a
host is pinned, and takes a new build when the install command is run on it again. A
pinned host does not take the build a rollout offers, so the Agents page names it as
not having taken the build.

The Agent is a single Go binary that connects to the Server from the managed host using an outbound connection.

## Static binary

The release files are built with `CGO_ENABLED=0` and the `netgo` and `osusergo` build tags, so they do not depend on glibc, musl, or an ELF dynamic loader. `make verify-agent-binaries VERSION=0.1.0` builds the Linux amd64 and arm64 files and verifies static linking and the SHA-256 checksums.

You must select the file matching your CPU architecture; a Linux kernel with `/proc` and `/sys` is required. The Agent also runs on hosts without `systemctl`, `virsh`, `docker`, `podman`, `nerdctl`, or `ctr`, but the corresponding optional inventory items are empty. When multiple container runtimes are installed, their results are collected together and deduplicated by container ID.

Inventory VMs are reconciled as `hosts` child resources of the host, and Containers and Processes as `runs` child resources. Fields reported by the Agent, such as running state, image, runtime, PID, and RSS, are preserved in the resource attributes, and Agent-owned resources that disappear in the next inventory are cleaned up along with their relationships.

Inventory also lists the host's listening sockets, read from `/proc/net/tcp`, `tcp6`, `udp` and `udp6` (TCP in LISTEN, UDP bound with no peer), and its mounts, read from `/proc/1/mountinfo` without kernel filesystems such as `proc`, `cgroup2` and `overlay` or tmpfs under `/run` and `/var/lib/kubelet`. No `ss` or `netstat` is run. Each list stops at 1024 entries. Port and mount alert rules are matched against these lists on the server; see `docs/api.md`.

The mount list is read from init's mount namespace because the agent's own one differs: the unit's `ProtectHome=true` and `PrivateTmp=true` lay empty mounts over `/home`, `/root`, `/run/user`, `/tmp` and `/var/tmp`, so from inside the unit a dropped NFS `/home` still looks mounted. If `/proc/1/mountinfo` cannot be read, for example with `/proc` mounted `hidepid=2` or a unit given `ProtectProc=invisible`, the agent falls back to its own namespace and reports those five paths as hidden. Mount rules on them, or on anything below them, then show `unknown` and never fire.

Kernel parameter (`sysctl`) rules are compared against values the agent reads from `/proc/sys`, and only for the keys the server names; the agent has no built-in list and never reads a directory. A key must be dotted lowercase words, so it names exactly one file under `/proc/sys`, and keys under `kernel.random`, containing `secret` or ending in `_key` (such as `net.ipv4.tcp_fastopen_key`) are refused. At most 128 keys are read, and a value over 1024 bytes is reported as too long rather than sent. The unit's `ProtectKernelTunables=true` makes `/proc/sys` read-only to the agent, which only reads it. A root-only key, such as a write-only `vm.drop_caches`, is reported as unreadable and its rule shows `unknown`. `net.*` keys are those of the agent's network namespace, the host's under the shipped unit. The keys arrive with the heartbeat response, as the agent's collection config (see Collection config in `docs/api.md`). The agent refuses a whole document that carries anything it does not know, more than 128 keys or more than 24 KiB, keeps the keys it had, and reports why in its inventory. The keys are held in memory only, so a restarted agent reads none until its first heartbeat.

The process command collects only the executable path to avoid exposing sensitive execution arguments. Command-line arguments and environment variables are neither collected nor transmitted.

For each service unit it describes, the agent also reads five systemd properties off the `systemctl show` call it already makes, and nothing else: `NRestarts`, `Result`, `ActiveEnterTimestamp`, `InactiveEnterTimestamp` and `UnitFileState`. They are read, never set, and they are what makes a diagnosis possible: whether systemd recorded a failure for the last run, how many times it has restarted the unit, and since when the unit has been up or down. The two timestamps are on the node's own clock and are reported as such. systemd records no actor, so a service stopped on purpose and one refused a start by a failed dependency report the same thing; see `docs/contracts/agent-server.json`.

The agent reports its own restart allow list, `KLOUDVIEW_ALLOWED_SERVICES`, with the inventory, so the console can say whether a host permits a restart before anybody asks for one. It reports the list and never widens it: the server cannot change it, and the agent checks the same setting again before it runs a `service.restart`. At most 64 names are reported, sorted and de-duplicated.

## Configuration

`/etc/kloudview/agent.env`:

```ini
KLOUDVIEW_SERVER_URL=https://kloudview.example.com
KLOUDVIEW_SERVER_CA=/etc/kloudview/server-ca.pem
KLOUDVIEW_ENROLLMENT_TOKEN=replace-with-at-least-16-random-characters
KLOUDVIEW_INTERVAL=10s
KLOUDVIEW_STATE_PATH=/var/lib/kloudview/agent.json
KLOUDVIEW_ALLOWED_SERVICES=sshd,containerd,libvirtd
KLOUDVIEW_TERMINAL_ENABLED=false
KLOUDVIEW_LOG_STREAM=true
```

`KLOUDVIEW_LOG_STREAM` follows the journal continuously and reports severity counts
every minute. Set it to `false` to collect nothing; the installer does this for you
with `--no-logs`.

| Environment variable | Default | Description |
|---|---|---|
| `KLOUDVIEW_SERVER_URL` | `http://127.0.0.1:8080` | Central Server address |
| `KLOUDVIEW_ENROLLMENT_TOKEN` | none | Initial enrollment token |
| `KLOUDVIEW_INTERVAL` | `10s` | Heartbeat and metric interval |
| `KLOUDVIEW_STATE_PATH` | `/var/lib/kloudview/agent.json` | Storage path for issued credentials |
| `KLOUDVIEW_ALLOWED_SERVICES` | none | Allowlist of services permitted for `service.status/restart` (comma-separated) |
| `KLOUDVIEW_TERMINAL_ENABLED` | `false` | Whether to run approved terminal sessions |
| `KLOUDVIEW_TERMINAL_USER` | none | Account to drop privileges to when running terminals/commands |
| `KLOUDVIEW_LOG_STREAM` | `true` | Stream warning-and-worse journal lines plus login activity |
| `KLOUDVIEW_SPOOL_MAX_MB` | `64` | Disk the agent may use to keep metrics the server did not take, in MiB. `0` keeps none |
| `KLOUDVIEW_SERVER_CA` | none | PEM of the CA that signed the server's certificate. Set, it is the only authority accepted for the server, for the API, the release download and the terminal stream alike. A file that cannot be read or holds no certificate stops the agent; it never falls back to the system roots. Empty uses the system roots |
| `KLOUDVIEW_ALLOW_INSECURE_HTTP` | `false` | Start against an `http://` server. The agent refuses one otherwise. The installer writes `true` when the server URL is http, and says what it costs |
| `KLOUDVIEW_AUTO_UPDATE` | `false` | Install the agent build the server advertises, after verifying its checksum. The installer writes `true` only with `--auto-update` over https |
| `KLOUDVIEW_ACTUATOR_SOCKET` | `/run/kloudview-actuator.sock` | Where the agent asks the privileged helper. The installer does not write this line, because the helper's socket unit is what decides the path. Whether the socket is there is what the agent advertises the `actuator` capability on, and so what decides whether the server will send this host a procedure that needs one. Pointing it elsewhere grants nothing. The helper still answers only the agent's account, and still does only what `/etc/kloudview/actions.json` names. See [the actuator guide](actuator.md) |

### Metrics through an outage

When the server cannot be reached, answers with a 5xx, or does not yet accept the
agent's credential, the agent keeps that tick's metric requests on disk and sends them
again once the server takes live metrics again. A server restart, a deploy or a network
cut then delays the charts instead of leaving a hole in them. This covers every metric
stream: host, process, VM and container. Heartbeats, inventory, operations, terminal
commands and log reports are not kept; log reports already resume from the journal
cursor.

- **Where.** One file per request in `spool/` beside `KLOUDVIEW_STATE_PATH`, so
  `/var/lib/kloudview/spool` by default: the `StateDirectory` the unit leaves writable
  under `ProtectSystem=strict`. The directory is `0700` and each file `0600`, owned by
  the agent's user. Each file is written to a temporary name, synced and renamed into
  place, so a crash leaves the whole request or none of it; a file that does not read
  back is skipped and counted. The spool survives an agent restart.
- **How much.** At most `KLOUDVIEW_SPOOL_MAX_MB` (64 MiB by default) and at most 24
  hours, because the server refuses a sample older than that. Past either limit the
  oldest requests go first. A host tick is a few KiB, more with many processes or
  guests, so 64 MiB holds several hours of a busy hypervisor.
- **Resending.** Oldest first, after the tick's live requests, so the console's present
  never waits behind the past. At most 30 kept requests a tick, starting after a random
  delay of up to 30 seconds, so a fleet that lost the server together does not come
  back in the same second. A request the server refuses for what it carries (a `4xx`
  other than `401`, `408` or `429`) is dropped, not retried.
- **What the server does with it.** A resent sample is stored and rolled up where it
  belongs. Alert rules judge only a sample newer than the resource's latest, so a
  resent breach neither fires nor resolves anything. A request delivered twice, because
  its response was lost, stores one sample.
- **Drops.** Requests given up on are logged as `metric spool dropped requests`, with
  counts by reason (`full`, `expired`, `corrupt`, `rejected`), at most every five
  minutes. They are not reported to the server.

If the spool directory cannot be created or written, the agent logs `metric spool
unavailable` once and runs without it: live metrics still go out, and an outage's
metrics are lost as before.

An agent's identity comes from its hostname, so **hostnames must be unique across the
fleet**; a second machine enrolling under a name another holds is refused. Installing
and removing are one line each, served by the server:

```bash
curl -fsSL <server>/api/v1/agent-install.sh   | sudo sh -s -- <enrollment-token>
curl -fsSL <server>/api/v1/agent-uninstall.sh | sudo sh
```

Removal takes everything off the host, identity included; the console keeps the node
and its history until it is removed there too. See
[docs/agent-installation.md](docs/agent-installation.md).


Installing by hand needs the same group membership the installer grants:

```bash
sudo useradd --system --home /var/lib/kloudview --shell /usr/sbin/nologin kloudview
sudo usermod -aG systemd-journal,adm,docker kloudview
sudo install -o kloudview -g kloudview -m 0755 kloudview-agent /var/lib/kloudview/bin/kloudview-agent
sudo systemctl daemon-reload
sudo systemctl enable --now kloudview-agent
sudo systemctl status kloudview-agent
```

The installer writes the groups it granted into the unit's `SupplementaryGroups`, but
systemd applies those together with whatever the `kloudview` account belongs to, so
either is enough. Adding a group to the account takes effect on the next start of the
service, not on the next beat: a running process cannot be given one.

## Host readings

Each metric sample carries CPU, memory, root disk and network totals, and named readings
that alert rules and charts can use by name. The agent reads them from `/proc`, `/sys`
and the kernel clock, as the unprivileged `kloudview` user.

| Reading | Unit | Value |
|---|---|---|
| `swap` | % | Swap in use. Absent on a host without swap. |
| `cpu_iowait` | % | Share of CPU time spent waiting on I/O since the previous sample. |
| `fs_max`, `inode_max` | % | The fullest local mount, for space and for inodes. |
| `fs_<mount>`, `inode_<mount>` | % | Space and inodes used on one local mount, as `df` and `df -i` count them. |
| `nfs_<mount>` | % | Space used on one NFS mount. |
| `nfs_stalled` | count | NFS mounts whose `statfs` did not answer within 2 seconds. Sent when the host has an NFS mount. |
| `disk_util_max`, `disk_util_<disk>` | % | Share of time a physical disk had I/O in flight since the previous sample. |
| `link_down` | count | Physical NICs that are up and have no carrier. |
| `link_<nic>` | 1 or 0 | Whether a physical NIC that is up has a carrier. |
| `nic_errors_<nic>`, `nic_drops_<nic>` | per second | Receive and transmit errors, and receive and transmit drops, on a physical NIC since the previous sample. |
| `nic_crc_<nic>` | per second | Received frames with a bad checksum (`rx_crc_errors`) on a physical NIC since the previous sample. Not sent by a driver without the counter. |
| `ntp_synced` | 1 or 0 | 1 when a time daemon (timesyncd, chrony or ntpd) has the kernel clock synchronised. |
| `ntp_maxerror_ms` | ms | The kernel's upper bound on the clock error. The real error is at most this, and usually far less, so an alert on it fires early rather than late. |
| `net_rx_<nic>`, `net_tx_<nic>` | bytes per second | Throughput on a physical NIC, for up to 8 NICs. |
| `link_speed_<nic>` | bytes per second | The link a physical NIC negotiated, from `/sys/class/net/<nic>/speed`. 1 Gb/s is 125000000. Not sent while the NIC has no carrier or its driver reports `-1` or `0`. |
| `net_util_<nic>` | % | The busier direction's share of that link. Receive and transmit are not added: a full-duplex link carries each at its full speed, so a 1 Gb/s NIC at 500 Mb/s each way is at 50%, not saturated. Sent with `link_speed_<nic>` and on the same terms. |

Mount, disk and NIC names become part of the reading name. `/` is `root`,
`/var/lib/mysql` is `var_lib_mysql`, and any character other than a letter or a digit
becomes `_`. A name longer than 48 characters keeps its first part and ends in `_` and
an 8-character hash of the full path.

- Local mounts are ext2, ext3, ext4, xfs, btrfs, zfs, vfat and f2fs. tmpfs, overlay
  and the kernel's own mounts are left out. Mounts that share a device, such as a bind
  mount or two NFS exports of one server filesystem, are read once, under the first of
  them the agent can read. Mounts its own namespace reaches come before those it can
  only read through `/proc/1/root`, so an NFS `/export` still has its `nfs_export`
  reading when an export of the same filesystem is mounted at the hidden `/home`.
- A btrfs or vfat mount has no inode reading, because those filesystems report no inode
  total.
- Mounts are listed from init's mount namespace, as for mount rules above, and each is
  read where the agent's own namespace reaches that same filesystem. A mount the
  agent's namespace does not reach is read through `/proc/1/root/<mount>` instead. Under
  the shipped unit that is refused, because it takes `CAP_SYS_PTRACE` and the agent runs
  as `kloudview` with no capabilities. So a mount at or below `/home`, `/root`,
  `/run/user`, `/tmp` or `/var/tmp`, which the unit lays an empty mount over, sends no
  `fs_<mount>`, `inode_<mount>` or `nfs_<mount>` reading, and a rule on it never fires.
  It never sends the usage of the empty mount laid over it. Neither does a mount made
  on the host after the agent started that never reached the agent's namespace.
- The agent lists each such mount in its inventory's `unreadable`, with the readings it
  will never send. The node's Watched tab shows a metric rule on one of those readings
  as Unreadable (읽을 수 없음) instead of leaving it silent. The shipped unit keeps
  `ProtectHome` and `PrivateTmp` on purpose, and granting the agent `CAP_SYS_PTRACE` is not
  recommended because it lets the agent read any process's memory. Mount filesystems you need
  measured outside the hidden paths (for example NFS at `/export`), where they are read. Agents
  older than this list send no `unreadable`, and their rules are judged as before.
- An NFS mount whose `statfs` has not returned is not asked again until that call
  returns. Until then it has no `nfs_<mount>` reading and counts in `nfs_stalled`.
- Physical disks are whole disks with hardware behind them. Partitions, loop, ram,
  zram, nbd, md and device-mapper devices, and optical drives are left out. A
  device-mapper volume sits on a physical disk that has its own reading, and its
  `dm-N` number can change at boot.
- A NIC that is administratively down has no carrier to read. It has no `link_<nic>`
  reading and does not count in `link_down`.
- A NIC with no carrier has no link to be a share of, so it sends no `link_speed_<nic>`
  and no `net_util_<nic>`: sysfs can keep the speed the port had before the cable came
  out, and reporting it would show headroom that is not there.
- A rate needs two samples. A counter that goes backwards, after a driver reload for
  example, skips one sample.

The server accepts at most 64 named readings in a sample. Past that, the agent drops
readings in this order, last first, and the same readings every time:

1. `swap`, `cpu_iowait`, `fs_max`, `inode_max`, `nfs_stalled`, `disk_util_max`,
   `link_down`, `ntp_synced` and `ntp_maxerror_ms`.
2. `net_rx_<nic>` and `net_tx_<nic>`.
3. `fs_<mount>` and `inode_<mount>` for each local mount, then `nfs_<mount>`.
4. `link_<nic>`, `nic_errors_<nic>`, `nic_drops_<nic>` and `nic_crc_<nic>`.
5. `disk_util_<disk>`.
6. `net_util_<nic>` and `link_speed_<nic>`, NIC by NIC. They came last, so a host
   that is short of room loses these and keeps every reading it sent before.

A host with more mounts than fit still reports `fs_max` and `inode_max` over all of
them, so a rule on those covers every mount.

## Adding a runtime later

A hypervisor or container runtime installed after the agent is found on the next beat —
the agent looks for `virsh` and `docker` every time it collects — but the group that
lets it read them is granted at install time, and the group does not exist yet on a
host that has neither. The agent is then refused, and refuses quietly in the case of a
hypervisor, whose `virsh` answers "no domains" rather than failing when it is pointed
at a daemon it can reach and nobody has used.

After installing KVM or a container runtime on a host that already has the agent,
restart the agent:

```bash
sudo systemctl restart kloudview-agent
```

The unit grants the collection groups that exist at that moment before the agent
starts, so the one the new runtime brought with it is picked up. The list it works
from is fixed at install time by the collections that were chosen, so a host
installed with `--no-vms` stays without the hypervisor group. Re-running the install
command also works and is what changes that list.

The agent logs the first failure of each collection command, so a host in this state
says `collection command failed` with what the command reported, once, rather than
reporting an empty list.

## Removal

```bash
curl -fsSL https://kloudview.example.com/api/v1/agent-uninstall.sh | sudo sh
```

Stops and disables the unit, removes it, `/etc/kloudview`, `/var/lib/kloudview`, and
the `kloudview` account with the group memberships that came with it. It is safe to
run on a host that never had the agent, and safe to run twice.

Nothing is kept, identity included. `--dry-run` prints what it would remove and
changes nothing.

**On a host with an actuator, remove the actuator first.** The uninstaller takes
the agent off and nothing else. It deletes `/etc/kloudview`, which takes
`actions.json` with it, and it deletes the `kloudview` account and group. It does
not touch the actuator's units, its binary or `/var/lib/kloudview-actuator`, and
it does not release a unit the helper is holding stopped. Run the installer with
`--no-actuator` first, which releases every hold and names it, and then the
uninstaller. In the other order the units stay masked, the socket unit names a
group that no longer exists, and nothing says so. See
[Removing it](actuator.md#removing-it).

Setting the host up again is the install command again. An agent id is derived from
the hostname, so the host enrols into the record it had before and keeps its history;
there is nothing on disk worth carrying across a removal. Re-running the install
command is also how a pinned host takes a new build.

The script touches only the host it runs on. The console keeps the node, its
resources and their history; the agent stops reporting and goes offline. Removing the
agent in the console as well discards that node, every resource under it, and all of
their metrics — do that only when the history is meant to go too.

## Ping targets

Ping rules (`ping_loss_<target>`, `ping_rtt_<target>`) make the agent send ICMP echoes to the IPv4 targets those rules name, and to the default gateway only when a rule names `gw`. It has no built-in target. It opens unprivileged ICMP datagram sockets (`SOCK_DGRAM`, `IPPROTO_ICMP`). It needs no capability: the unit adds no `CAP_NET_RAW` and keeps `NoNewPrivileges=true`. Only IPv4 targets are probed.

The kernel allows those sockets only to groups inside `net.ipv4.ping_group_range`. Ubuntu leaves it at `1 0`, which allows no group (its `ping` works through a file capability instead). Under `1 0` the agent sends no ping reading, its inventory reports `ping.state` `denied` with the range and its gid, and the node shows its ping rules as unreadable. Allowing it is a decision for the site, and the install script does not make it. To allow only the agent's group:

```bash
gid=$(getent group kloudview | cut -d: -f3)
echo "net.ipv4.ping_group_range = $gid $gid" | sudo tee /etc/sysctl.d/60-kloudview-ping.conf
sudo sysctl --system
```

The range is one contiguous span of gids, so naming only the `kloudview` gid grants nothing to other users. The agent opens a socket per echo, so the next round, within a minute, picks up the change without a restart.

## Permission boundary

The default unit runs as the unprivileged `kloudview` user with the supplementary
groups its enabled collections need (see [Collection options](#collection-options)). Inventory and Metrics collect only readable kernel and runtime information. `service.restart` should succeed only on hosts where both the allowlist and a separate least-privilege policy are configured. Root privileges are not granted to the entire Agent process.

Anything that changes a service, promotes a cluster or moves an address goes
through the actuator, a separate root-owned binary, and never through the agent
process. The agent asks over a local socket and is told what happened. What it
may ask for is decided by `/etc/kloudview/actions.json`, a root-owned file the
agent can neither read nor write, and nothing is allowed by default. So a fully
compromised agent account can ask for the actions an operator already wrote down
on that host, and for nothing else. See [the actuator guide](actuator.md).

The terminal relay is disabled by default. Enabling it runs the shell commands of an approved session with the Agent user's privileges, so a separate sandbox and least-privilege policy must be configured first. Compose leaves it enabled for local development only.

The enrollment token is used only for bootstrap, and a per-Agent runtime credential is issued in the enrollment response. The credential hash and the previous one are persisted with the agent record, so a server restart does not invalidate a rotated credential. The credential is bound to the Agent ID with the server-only `KLOUDVIEW_AGENT_CREDENTIAL_KEY`, which is not deployed to the Agent. If this key is changed, existing Agents fail authentication and re-enroll with the bootstrap token. A production deployment must add one-time bootstrap, mTLS, individual revocation, and automatic rotation.

An agent's identity is its hostname: the Agent ID and node ID are derived from it, so
**hostnames must be unique across the fleet**. A second machine enrolling under a name
another machine already holds is refused with `agent_hostname_taken`, told apart by the
host's own machine id (`/etc/machine-id`). The same machine re-enrolling reports the
same id and takes its record back, which is why a full uninstall loses nothing. A host
whose system keeps no machine id still enrols, and cannot be told apart from another of
the same name.

The issued Agent ID, node ID, and runtime credential are stored atomically at `/var/lib/kloudview/agent.json` with `0600` permissions by default. On restart, this identity is used first, and re-enrollment with the bootstrap token happens only when the server rejects it with `401` or `404`. systemd's `StateDirectory` prepares the ownership and mode of the storage directory.
