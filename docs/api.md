# HTTP API

The API prefix is `/api/v1`. The console authenticates with a session cookie from
`POST /api/v1/auth/login`. `X-KloudView-Subject` and `X-KloudView-Scope` headers select
an identity and scope for local development and tests only; they are not a production
authentication mechanism.

Sign-in counts failures for 10 minutes, both by the connection's address and by
username (trimmed and case-folded, as sign-in matches it). After 20 failures from one
address, or 10 for one username, `POST /api/v1/auth/login` answers `429` with
`{"error":"too_many_attempts"}` and a `Retry-After` header in seconds, without checking
the password, until enough of those failures are 10 minutes old. A successful sign-in
clears its username's count. The address is the TCP peer: `X-Forwarded-For` and similar
headers are never read. An IPv6 client is counted by its /64. The counts live in
memory, so a restart clears them. Each table holds up to 10,000 keys and drops the key
whose last failure is oldest. The audit log records a `429` once per address per 10
minutes, not once per attempt.

While a username is locked, sign-in still checks the password of an attempt from an
address that neither failed for it in the window nor signed in to it before (its last 4
sign-in addresses since the server started), at most 3 times per username per 10
minutes. Locking it took 10 checked passwords, so this adds at most 3 for every 10. A
correct password there means it has probably leaked. The answer is the same `429` with
the same `Retry-After` either way, and the account stays locked. The audit log records
the attempt with the account as its actor and `lockedPasswordMatched: "true"`, and a
critical alert, `Correct password for locked account <username>`, fires with no
resource and names the address and the ones that caused the lock. It reaches every
notification route without a scope or selector. Further matches while it is open move
its `updatedAt`; each is in the audit log. The password and its hash are never recorded.
An admin who fails 10 times from address A and then signs in correctly from a phone on
address B triggers this alert too; that is expected.

Sign-in checks one bcrypt hash per checked password whether the username names an
active account, a disabled one or none, against a decoy of the same cost when there is
no active account, so the time an answer takes does not say which. A decoy never
matches, and on a locked username it spends one of the 3 checks like any other.

A path under `/api/` that matches no route answers `404` with a JSON error body, never the console's HTML.

The machine-readable OpenAPI 3.1 document is `docs/openapi.json`. Use `make openapi` to regenerate it from the registered routes and `make openapi-check` to detect method/path gaps between the implementation and the specification.

APIs that mutate or act on target resources do not trust the request headers alone; they re-evaluate the scope using the actual static and dynamic group paths and the resource tags.

## Scope enforcement

Every request names the scope it asks about in `X-KloudView-Scope`, and only a scope the
identity is bound to is accepted. `GET /api/v1/auth/me` reports the paths the signed-in
identity's live bindings cover in `scopePaths`, unrestricted `*` first, so a client picks
a scope it holds rather than guessing one.

Tags decide access in two places, so changing them is not always just editing a resource.
**A tag key that any scope selects on is changed only by an identity holding `scopes:update` on
every scope that selects on it.** **A tag change that moves a resource into or out of a dynamic
group** (its selector matched before and not after, or the reverse) **is a membership change
and needs `groups:update` on that group**, as adding a static member does; a change that leaves
the match as it was needs nothing more. Both rules apply to creating a resource,
`PUT /resources/{id}` and `POST /resources/bulk`; a refusal is 403 `scoping_tag` (in bulk, the
resource is listed under `failed`). Sending a tag back unchanged is not a change, and tags
neither a scope nor a dynamic group uses stay with `resources:update` as before.

Agent labels never set, change or clear such a key: a host does not decide whose scope it is
in. The operator's value stays, the label is ignored, and the server logs a warning once per
agent and key.

Four actions wait for a second person: approving a terminal session, a `risk: high`
runbook execution, a `service.restart` operation, and an approval gate in a runbook run.
The requester is not that person unless a role names `terminal:approve-self`,
`runbooks:approve-self`, `operations:approve-self` or `runbook-runs:approve-self`. **A wildcard does not carry these.** `*:*` grants every other
action and still refuses self-approval, because acting alone is a statement about trust
in one person rather than a degree of access, and it should be written down deliberately.

Approving an execution marks its first operation approved, so a runbook carrying a step
that would wait on its own needs that step's grant too: self-approving a high-risk
runbook containing `service.restart` takes both `runbooks:approve-self` and
`operations:approve-self`.

`POST /api/v1/access/evaluate` returns the decision for a subject, resource, action, and
scope path. The console's access simulator calls it directly.
`POST /api/v1/access/evaluate-batch` takes `{"requests": [...]}` (up to 200) and
returns `{"items": [...]}`, one decision per request in order, always for the
caller's own subject. The console uses it to learn which actions to show.

List APIs return only authorized targets, while mutation, deletion, and approval APIs re-verify the scope of the actual targets. VM, Container, and Process traverse parent relationships such as `hosts` in reverse to inherit the group path of their physical node or hypervisor. A mutation that spans multiple targets requires permission on every target. Alert, Incident, Operation, Runbook execution, and Terminal session apply the same rules based on their linked resources.

Scope and Role binding management APIs also evaluate the actual scope paths specified in the payload. A scope administrator can only view, create, modify, and delete scopes and bindings that are fully contained within all of their permitted paths. Composite scopes for which only some paths are permitted are not exposed.

| Area | Endpoint | Function |
|---|---|---|
| Health | `GET /healthz` | Health and build version |
| Session | `/api/v1/auth/login`, `/logout`, `/me` | Session login, logout, current identity and profile |
| Compatibility | `GET /api/v1/system/info` | Supported API and Agent protocol versions |
| Monitoring | `GET /api/v1/overview` | Group health, heatmap cells, latest resource aggregates |
| Resources | `/api/v1/resources` | Unmanaged resource CRUD, search, type/health filters, offset pagination |
| Hierarchy | `/api/v1/groups`, `/memberships`, `/relations` | Group and relationship management |
| Metrics | `/api/v1/agents/{id}/metrics`, `/metrics/summary`, `/metrics/timeseries`, `/resources/{id}/metrics` | Agent ingestion, latest aggregates, bucketed time series, per-resource history |
| Capacity | `GET /api/v1/utilization` | Headroom, idle and saturated nodes, rightsizing, and forecast |
| Network | `GET /api/v1/network` | Where network load is: groups, hosts and their NICs, guests |
| Alerting | `/api/v1/alerts`, `/alert-rules`, `/alert-silences`, `/alert-inhibitions`, `/incidents` | Alerts, silences, inhibitions, and Incident lifecycle |
| Notifications | `/api/v1/notification-channels`, `/notification-routes`, `/notification-deliveries` | Webhook channels, routing, and delivery results. The channel list masks each URL's path and query, header values and body template as `***` for every caller; a `PUT` that sends a masked value back keeps the stored one |
| Operations | `/api/v1/operations`, `/operation-batches`, `/runbooks`, `/runbook-executions` | Agent operations, batches across many hosts, and approved executions |
| Runbook runs | `/api/v1/runbook-runs` | A written procedure carried out step by step, with its approval, its limits and its record |
| Terminal | `/api/v1/terminal-sessions`, `/terminal-sessions/{id}/stream` | Request, independent approval, WebSocket PTY relay, termination |
| Agent | `/api/v1/agents`, `/inventories` | Enrollment, heartbeat, inventory, and fleet management |
| Sites | `/api/v1/sites` | Where nodes run: site records, their roles, and which nodes each holds |
| Protection | `/api/v1/protection-groups`, `/criteria-profiles` | What fails over together, how fast and how completely it must come back, and what protects its data |
| Power fencing | `/api/v1/power-controllers`, `/runbook-runs/{id}/fence-attestations` | Cutting a failed server's power, what that proved, and two people's word where it proved nothing |
| Declarers | `GET /api/v1/protection-groups/{id}/declarers` | Who may declare a disaster for a group, and where each of them stands now |
| Traffic switch | `/api/v1/protection-groups/{id}/traffic-switch` | Moving a group's traffic by webhook and DNS, and looking from outside to see whether it moved |
| Service checks | `/api/v1/service-checks` | How a service can be proved to answer, from outside its node, by the KloudView server itself, and one reading of it now |
| Services | `/api/v1/services`, `/resources/{id}/services` | What runs on a node, which of it holds data to protect, and an operator's confirmation |
| Protection | `/api/v1/agents/{id}/protection`, `/api/v1/protection` | A node's recovery evidence: what the agent read of PostgreSQL replication and of the backups taken, and since when it has read the same |
| Actuator declarations | `/api/v1/agents/{id}/actuator-declaration`, `/api/v1/actuator-declarations` | What each host's privileged helper says it allows: which units with which verbs, which clusters it would promote, which addresses it would move, which drills it would run |
| Access | `/api/v1/users`, `/teams`, `/roles`, `/scopes`, `/role-bindings`, `/access/evaluate` | Accounts, RBAC, hierarchical scopes, and decision lookup |
| Audit | `GET /api/v1/audit-events` | Mutation and approval audit records |

## Resource queries

`GET /api/v1/resources` query:

| Name | Default | Description |
|---|---:|---|
| `q` | none | Partial match on name, ID, type, or tag |
| `type` | none | `node`, `hypervisor`, `vm`, `container`, `process` |
| `excludeTypes` | none | Comma-separated types to leave out, such as `process` |
| `health` | none | `healthy`, `warning`, `critical`, `unknown` |
| `limit` | 200 | Up to 1000 |
| `offset` | 0 | Starting position |
| `sort` | none | `name`, `type`, `health`, `agent`, or `updated` |
| `order` | `asc` | `asc` or `desc`; needs `sort` |

`sort` orders the whole filtered list before it is paged. A resource with no value for the field (no agent, `unknown` health) comes after every resource with one, in either order, and equal values keep the default order, so offset pages neither skip nor repeat. Health ranks healthy, maintenance, warning, critical, and text compares case-blind with its digit runs read as numbers (`host-2` before `host-10`). An unknown field or order is `400 invalid_sort`. A sorted list pages by `offset` only: it returns no `nextCursor`, and a `cursor` with `sort` is `400 invalid_cursor`.

Pass the `nextCursor` from the previous response as `cursor`. When a cursor is present it takes precedence over offset and resumes after the composite type, name, and ID sort key. Offset pagination remains available. The alert list also supports `q`, `status`, `severity`, `limit`, and `cursor`.

The `nextOffset` field is provided only when a next page exists. Agent-owned resources take only `alias` and `tags` on update, and cannot be deleted directly. `alias` is the name the console shows in place of `name`; the agent rewrites `name` with every inventory but never the alias or tags, and search matches either. Removing such a node and its auto-discovered child resources is done through the agent deletion API. Deleting an unmanaged resource also deletes its relationships, group memberships, and metrics.

`GET /api/v1/resources/{id}` lazily fetches targets already included in list pages and the heatmap. The server verifies the effective health reflecting the actual target scope and alerts before returning the details, so the Web Console does not need to keep the entire fleet list for the detail view.

Processes are usually most of a fleet. `GET /api/v1/relations?excludeTypes=process` leaves out relations with a process at either end, and `GET /api/v1/inventories?summary=true` returns each report without its `processes` list; `GET /api/v1/agents/{id}/inventory` returns one report in full. The console loads processes only on the pages that show them.

## Agent clock

Each item of `GET /api/v1/agents` carries `clockOffsetSeconds`, how far the node's clock was from the server's when its samples last arrived (positive when the node runs ahead), and `clockSkewed: true` once that is more than 5 minutes either way. That is the tolerance the server holds samples and log windows to: a node more than 5 minutes ahead has its host sample refused (`400 invalid_metric`) and its guest, container and process samples skipped, and one behind has its samples drawn at the wrong time. Both fields are absent until the agent has sent a timed sample since the server started; nothing is stored.

The offset is the largest of a minute's samples, so a sample the agent kept through an outage and resends late does not read as a clock behind: the agent sends each tick's live sample first. The server logs once when a node's clock crosses the tolerance and once when it comes back.

## Monitoring aggregation

`GET /api/v1/overview?groupType=rack` computes group health and cell data on the server so the browser does not re-aggregate the full detail data. `groupType` accepts a group type such as `rack`, `service`, or `cluster`.

`total` counts every resource the caller can read, and `types` breaks the same set down by kind (`node`, `hypervisor`, `vm`, `container`, `process`), so a screen that loads only some kinds can still give the fleet's counts.

Overview results for the same identity, scope, and query are reused on the server for 2 seconds. The response's `X-KloudView-Cache` value is `hit` or `miss`. Cache entries are limited to 256.

The heatmap payload can be reduced server-side with `groupId`, `health`, `anomalies=true`, and `cellLimit`. The default cell limit is 1000 and the maximum is 5000; the response's `cellTotal`, `cellLimit`, and `cellsTruncated` indicate the displayed range. When limited, cells are returned in priority order: Critical, Warning, Unknown, Maintenance, then Healthy. KPIs and group aggregates are based on the full fleet regardless of cell filters and limits.

`attention` names up to 8 resources that are neither healthy nor in maintenance, in the same priority order, with `attentionTotal` carrying the full count. Each entry adds `reason` -- the reported state, `agent not reporting`, or `active alert` -- and `host`, so the list says why a resource needs looking at and where it runs. Like the KPIs, it is drawn from the whole authorized fleet and ignores the cell filters, so it stays consistent with the health counts even while the heatmap is narrowed to one resource type.

Group health includes direct members, the members of all descendant groups, and child resources linked through `hosts`, `runs`, and `contains` relations, without duplication. As a result, VM and Container failures propagate to the health of the parent environment, data center, and rack. `depends_on` is not an ownership hierarchy, so it does not propagate group membership or scope.

`GET /api/v1/metrics/timeseries?minutes=60&bucketSeconds=60` returns the fleet's CPU, Memory, and Disk per bucket for the specified interval. `resourceIds=a,b,…` (at most 1000) narrows the series to those hosts, such as one group's nodes; ids the caller may not read are left out rather than refused. The network summary provides the counter delta of the last two samples as bytes/sec.

After a restart the server answers before it has read the last day of samples back from the database. It first reads each resource's newest sample, so counters, rates and `increased` rules carry on from it, then reads the rest of the day while it serves; the log says `recent metrics loaded in background` with how long it took. Until then:

- `/metrics/timeseries` and `/utilization` carry `"loading": true`. A series covers only the minutes since the restart, and the console says the day is still loading.
- `/utilization` judges no node on its day's average: each node's `recommendation` is `pending` instead of `ok`, `reclaim` or `scale`, and `series` and `forecast` are empty.
- `GET /api/v1/resources/{id}/metrics` without `from`/`to` reads the day from the database and merges what arrived since over it. If that read fails, it answers with what memory holds and `"loading": true`.

A failed read of the day is logged as a warning and retried every 30 s; the server keeps serving the samples that arrive.

The fleet's figures are the same computation everywhere: `/metrics/summary` with no resource (also `metrics` in the overview), each `/metrics/timeseries` bucket, and the `fleet` and `groups` rollups of `/utilization`.

- Only nodes and hypervisors count. A VM, container, or process runs on a host and its load is already in that host's figures. A sample whose resource the server no longer holds, such as a pruned process's reloaded after a restart, counts nowhere.
- CPU and Memory are the share of the hosts' cores and memory in use, from each host's inventory, so a large host counts for more than a small one. A host with no inventory is left out of CPU and Memory unless no host has one, in which case they are the plain mean.
- Disk is the mean of the hosts' root filesystem in use. Agents report it as a share, not in bytes, so there is no capacity to weigh it by. A host that has not sent a sample yet is not in any figure.
- `/metrics/summary` and the `/utilization` rollups take each host's latest sample, and only from hosts whose agent is online. `/utilization` still lists the others in `nodes`, marked `metricsStale`. In a timeseries bucket each host's samples are averaged first. A timeseries returns only buckets that lie wholly inside the window. It leaves out the bucket that holds the current time, which is still filling, and the bucket that starts before `minutes` ago. Early in a bucket only some hosts have reported, so its summed network rates would read low and its weighted means would move with whichever hosts are in. The newest point is therefore up to one bucket old. Each point carries `hosts`, the number of hosts in it, and `count`, the number of samples they sent in the bucket. [Console metrics](metrics.md) lists what every console figure is made of. `count` in the summary is the number of hosts in the figures, which the console shows as "hosts reporting", and `cpuMax`, `memoryMax`, and `diskMax` are the busiest host's.
- `/metrics/summary?resourceId=` returns that one resource's own figures, whatever its kind.

`GET /api/v1/network` breaks network load down by level, over the resources the caller can read. Every rate is in bytes/s, and every list is sorted busiest first.

- `groups[]`: each group's `rx`/`tx`, summed over its hosts.
- `nodes[]`: each node or hypervisor:
  - `rx`/`tx`: what crossed its uplinks.
  - `uplinks[]`: its per-NIC rates, from the `net_rx_<nic>`/`net_tx_<nic>` readings. Each also carries `speed`, the NIC's link in bytes/s, and `utilisation`, the busier direction's share of it as a percent. Both are left out, rather than sent as 0, when the agent reported no speed for that NIC: an agent older than this field, a NIC with no carrier, or a driver that does not know its speed.
  - `peakUtilisation`: the busiest NIC's `utilisation`, which is how close this host is to filling a switch port. Left out while none of its NICs reported one. Groups have no equivalent: their hosts' NICs sit on different ports, so there is no single link to divide a group's throughput by.
  - `guests` and `guestCount`: the VMs and containers it `hosts` or `runs`.
  - `hostOwn`: uplink traffic no guest accounts for.
  - `local`: guest traffic beyond the uplinks, which is a lower bound on traffic between guests on that host.
- `topGuests[]`: the 20 busiest guests in the fleet.
- With `nodeId`, the response also lists every guest of that node in `guests[]`.

A node's `networkRx` and `networkTx` are cumulative bytes on its physical NICs only, the interfaces sysfs does not list under `/sys/devices/virtual/net`. Bridges, bonds, VLANs, taps and veths are left out, because traffic crossing them is counted again on the NIC it leaves by. An agent that sees no physical NIC reports every non-loopback interface instead. The agent also sends each physical NIC's current rate in bytes/s as the named readings `net_rx_<nic>` and `net_tx_<nic>`, for up to 8 NICs. The NIC name is lowercased, and anything other than a letter or digit becomes `_`.

A NIC whose link the agent could read also sends `link_speed_<nic>`, what it negotiated in bytes/s, and `net_util_<nic>`, the share of that link in use. Utilisation is the busier direction, never `rx` plus `tx`: a full-duplex link carries its full speed each way at once, so a 1 Gb/s NIC sending and receiving 500 Mb/s is at 50%, and adding the directions would read it as saturated. A NIC with no carrier, or whose driver reports `-1` or `0` for its speed, sends neither reading rather than a stale or guessed capacity.

`GET /api/v1/resources/{id}/metrics` returns the live in-memory series: the last hour raw and the 23 before it in 5-minute buckets. Adding `from` and `to` (RFC3339, up to a 400-day window) reads the retained history instead, raw inside the raw-retention window and one-minute peaks beyond it; the response's `source` is `memory` or `history`.

`POST /api/v1/resources/bulk` changes tags and static group membership on up to 1000 resources: `{"resourceIds": [...], "setTags": {"k": "v"}, "removeTags": ["k"], "addToGroupId": "grp-..."}`. Only tags are patched -- name, type, health, and attributes are left as the server holds them. Each resource is authorized on its own (`resources:update` for tags, plus what a tag that decides access needs, see [Scope enforcement](#scope-enforcement), `groups:update` on the group and the resource for membership), and one refused or missing resource does not stop the rest: the response lists `updated` IDs and `failed` `{id, error}`. At most 32 tag changes; keys and values are non-blank and at most 128 characters; a key cannot be both set and removed; dynamic groups are refused with 409.

`GET /api/v1/resources` hides terminated resources. `lifecycle=terminated` returns only records of VMs, containers, and processes that stopped being reported, `lifecycle=all` returns both, and `at=<RFC3339>` returns what existed at that moment.

In memory the server retains the last hour of samples at their original resolution and compresses everything older, up to 24 hours, into 5-minute representative values. It replaces samples with the same timestamp using the latest received value and orders out-of-order arrivals, preserving the network counter computation order while limiting memory and snapshot size as the node count grows.

Metric ingestion is allowed only for enrolled resources owned by the credential's Agent. CPU, Memory, and Disk are validated to the 0–100 range, and sample timestamps are accepted only from 24 hours in the past to 5 minutes in the future relative to the server, preventing arbitrary resources and abnormal values from polluting monitoring and alert state.

An agent keeps the metric requests it could not deliver and resends them later, each with the time its readings were taken. A sample no newer than the resource's latest is stored and rolled up, but alert rules do not judge it: it neither fires, resolves nor advances an `increased` rule. A VM sample's network counter is built from the sample just before it in time, so a late one does not fold an outage's traffic into one interval. The same sample sent twice is stored once, with the later copy.

`POST /api/v1/agents/{id}/logs` accepts one reporting window from an agent: severity
counters for all eight syslog priorities, and the lines worth keeping — warning and
worse, plus authentication activity at any severity. `GET /api/v1/logs/lines` and
`GET /api/v1/logs/counters` read them back, optionally for one `nodeId`, over
either `minutes` back from now or a date range `from`/`to` (RFC3339; `to` defaults
to now). Lines come newest first, at most `limit` (default 500, at most 2000). A
read decides which nodes the caller may see first, so its page limit is honest. Lines
are stored as the node produced them; secret values are masked on read for every
subject without the `logs:read-raw` permission, which only role-admin holds.
Usernames, source addresses, ports, ttys, and commands are never masked. A NUL or
broken UTF-8, which PostgreSQL refuses, is written to the history as U+FFFD.

**That masking is on every way out, not only this one.** A `logs.capture` operation
holds its text aside and `GET /api/v1/operations/{id}/report` serves it; it is the same
text from the same hosts, so it is masked there by the same rule and the answer carries
`raw` saying which it was. Being reached through an operation rather than through the log
page is not a reason to see more of it — and a service recovery captures a log on the
operator's behalf on every run, where before a person had to ask for a read deliberately.

Both answers carry `from`, `to` and `source`. Without a database the server holds
lines and counts in memory for 24 hours (at most 20000 lines per node), `minutes`
stops at 1440, a restart starts the window over, and `source` is `memory`. With
`KLOUDVIEW_DATABASE_URL` set they are also written to PostgreSQL (`log_lines`, and
`log_counts`: one row per node and minute with a column per priority for the host
and for its containers) every five seconds, apart from the state save, kept for
`KLOUDVIEW_LOG_RETENTION_DAYS` (default 14), and read from there: `source` is
`history`, `historyDays` is the retention, and `minutes` reaches as far back as
it. Counts over a long range come summed into about 240 buckets per node. A line
reaches the history up to five seconds after it arrives. When the database cannot
answer a read, the server answers from memory with `historyUnavailable: true`.
When it cannot take a write within 30 seconds, memory keeps what it owes and the
next write retries it; a write whose commit went through but whose reply was lost
is not added twice. Lines that age out of memory first (a day, or 20000 lines per
node) are lost from the history, and the server logs how many. A failing log write
never fails a state save: after three in a row `/healthz` still answers 200 and adds
`"logHistory": "write failing"`. Memory keeps counts one entry per node and minute,
so a node that reports every few seconds still keeps the whole day.

A line's `at` is held between 24 hours before its window's `to` and five minutes
past the server's clock, its unit is cut at 256 bytes, and `repeat` and every count
are held between 0 and 2147483647. History reads use at most three of the server's
ten database connections, stop after ten seconds, and never reach past the
retention.

The heartbeat response's `targetVersion` is per agent, not fleet-wide. With
`KLOUDVIEW_AGENT_CANARY` naming a node (by hostname, node ID or agent ID), that node
is offered a new build first and every other agent is offered the version it already
runs, so it leaves itself alone. The fleet is offered the new build only once the
canary has been reporting on it for `KLOUDVIEW_AGENT_CANARY_SOAK` (default 10m). A
canary that goes silent, never takes the build, or is not enrolled holds the fleet —
the failure mode is "nothing updates", never "the bad build lands everywhere".

Once cleared, agents take the build across a ten-minute window, each waiting out an
offset derived from its own id, rather than fetching it in the same second. The window
counts from when the build was published, so a canary already on the version before it
became the target does not hand the fleet a window that has expired.

### Signed agent releases

Each entry in `releases` carries `signature`: an ed25519 signature over the build, in
standard base64, read from the `.sig` file published beside the binary and relayed
unchanged. The server holds no key, so it can neither produce one of these nor check
one; that is what makes the check hold when the server itself is taken over.

The agent does not trust the `sha256` and `size` it is sent. It rebuilds the signed
byte string from them, takes `os` and `arch` from its own build, verifies the signature
against keys committed in `apps/agent/internal/selfupdate/keys.go`, and only then
downloads. So a server that edits any signed field is caught before a byte moves, and
the digest the download is checked against is one the key holder attested to.
`docs/contracts/agent-server.json` holds the payload format and a worked vector;
`docs/release-signing.md` holds the key custody and verification procedures.

An agent refuses, and logs `agent update refused` with the reason, when: this build
embeds no release key (`no_release_key`), the build carries no signature
(`unsigned`), the signature verifies under no embedded key (`bad_signature`), the
target is older than the running version (`downgrade`), a field it must rebuild or
check has the wrong shape (`malformed`), the running version has no place on the
version line such as `dev` (`unparsable_current`), or the download was not the signed
length or digest (`size_mismatch`, `digest_mismatch`). Each build is reported once, so
a server that keeps advertising one costs neither a log line nor a transfer every beat.
The binary on disk is untouched after every refusal.

With a target version configured, a build published without a `.sig` beside it is
withheld from every agent: **`409 stop_refused` is the same idea the other way round.** Both routes and both approve routes refuse a
`service.fence` or a `vip.remove` that could stop a protection group's live primary or take its address away, because nobody has declared anything for that
group. An approved one is read once more as the host comes to take it, so a stop that waited for a host or for its
turn in a batch ends `failed` with the reason rather than landing on a primary that has moved there since. See
[whose live primary would this stop](dr-failover.md#whose-live-primary-would-this-stop). `POST
/api/v1/runbooks/{id}/execute` and the approval of what it started answer both codes too.

`GET /api/v1/agents/rollout` reports `withheld` with
`unsigned` set, and no agent is offered a build. The same binaries are still served to
the installer, which fetches the script and the binary from this server anyway and
cannot be helped by a signature. `GET /api/v1/agent-releases` lists what is on disk,
signature included; the rollout is what says whether agents are being offered it.

### Collection config

Some rules need the agent to collect something it does not read on its own: a `sysctl` rule's keys and a ping rule's target. The server sends them in the heartbeat response. There is no other channel and no listening port on the agent.

An agent that takes collection config says so in its inventory, in a `probes` section:

```json
"probes": {"configSchema": 1, "configVersion": "5d1f0c9a7be2e410", "configError": ""}
```

`configSchema` is the newest document shape the agent reads, `configVersion` the version it applied (empty before the first), and `configError` why it refused the last document it was sent, empty when it did not. For such an agent the heartbeat response always carries `configVersion`, and carries `config` too while the inventory reports another version:

```json
{"targetVersion": "0.2.0", "releases": [], "configVersion": "5d1f0c9a7be2e410",
 "config": {"schema": 2, "version": "5d1f0c9a7be2e410",
   "sysctl": {"keys": ["net.ipv4.ip_forward", "vm.swappiness"]},
   "ping": {"intervalSeconds": 60, "targets": [{"name": "core1", "address": "10.0.0.1"}, {"name": "gw", "gateway": true}]}}}
```

The server renders the document in the older of its own schema and the agent's `configSchema`. Schema 1 has `sysctl` only; schema 2 adds `ping`. An agent that reads schema 1 is sent no targets, and its node's ping rules show `agent-update`.

- The document is the union of what the node's enabled rules ask, using the same scope test as rule evaluation. A node is never sent another node's keys, nor any rule ID or name. `version` is the first 16 hex digits of the SHA-256 of the rest of the document, so it changes only when what the node is asked changes. It is not stored.
- The agent decodes it strictly: an unknown field, more than 24 KiB, a schema newer than its own, more than 128 keys, a key it would not read (see Kernel parameter rules), more than 8 ping targets, or a target outside Ping rules' bounds refuses the whole document. It holds `intervalSeconds` between 30 and 600. It keeps the config it had and reports the reason in `configError`. The reason names no key.
- After applying a new version, or refusing one, the agent sends its inventory on that tick rather than at the five-minute cadence.
- A document the agent refused goes out again at most once a minute for the same version, and at once when a rule changes it.
- The config lives in the agent's memory only. After a restart the agent collects nothing extra until its first heartbeat.
- An agent without `probes`, 0.1.0 and older, gets neither field and behaves as before.

A rule write that would ask some node for more than 128 kernel parameters across its rules is refused with `400 collection_limit`. The import refuses it as a problem of that rule. The message names no other rule's keys. A node can still pass the limit by being labelled into more rules' scope; its agent then refuses the document, and the node shows why.

On the node's watch list (`GET /api/v1/resources/{id}/watches`), a key the inventory does not carry has `state` `unknown` and a `reason`: `agent-update` (the agent takes no collection config), `config-pending` (it has not yet reported the current version), or `config-rejected` (it refused the document; `summary` holds its reason).

What a node is asked to collect is a function of the rules and of the node's scope, so the rule-change history records who changed it, and when. A node can also enter a rule's scope through a change to its labels or group, which that history does not record. Which version an agent has applied is state on the node (`probes.configVersion`), not an event.

`POST /api/v1/operation-batches` runs one operation on up to 500 agent-managed nodes: `{"type", "parameters", "reason", "targetIds", "batchSize", "maxFailures"}`. Each target becomes a child operation in the `queued` state, which agents do not claim; the server releases at most `batchSize` (1-100) at a time as earlier ones finish, and once more than `maxFailures` have failed it cancels the rest (`canceled`) and the batch is `halted`. A type that needs approval leaves the batch `awaiting_approval` until `POST /operation-batches/{id}/approve`, which approves every child under the same separation-of-duties rule as a single operation. `POST /operation-batches/{id}/abort` cancels what has not started; hosts already working finish. A batch ends `succeeded`, `partial` (failures within tolerance), `halted`, or `aborted`, and records each target's `status` and `error` itself, so its progress outlives operation history pruning. Creating needs `operations:create` on every target and approving needs `operations:approve` on every target. A batch is listed to anyone who can read one of its targets, but `targetIds` and `targets` hold only the targets the caller can read; `progress` (`total`, `queued`, `inFlight`, `succeeded`, `failed`, `canceled`) counts the whole batch without naming hosts. The newest 100 finished batches are kept; batches still running or awaiting approval are never dropped.

`POST /api/v1/operations` and `POST /api/v1/operation-batches` are refused with `409 write_refused` for an
promote, address move or traffic switch that would let a host write data this server's own records place in a
protection group, or for any action over data another host could still be writing. Neither route carries a fence, a declaration or a record of what settled, so there
is nothing to hold such an action to: a promote, an address move, or a start of a group's own unit on a host
that is not where the group's primary is reported, is refused here and the message names the group and the
failover path instead. A start or a restart is held to the second rule only, not to the first: restarting a
group's database on the host that holds its primary is service recovery and goes straight through, which is
the commonest thing this route is used for. What is left through is the case the records can answer safely -- data in no protection
group that nothing else could be writing. See [failing a protection group over](dr-failover.md#whose-data-is-this).

The two approve routes answer the same `409 write_refused`: the records are read again when an action is
approved, because approving is what sends it. A cluster in no protection group is refused until some host
reports holding its primary, and every such action is refused while those records cannot be read.

`GET /api/v1/agents/rollout` reports whether the fleet is released and why, how many
agents are on the target, and names any whose turn has passed and are still not running
it. Released means the build was offered: an agent installs one only where self-update
is on, so the count is what says whether anything took it.

`GET /api/v1/agent-install.sh` and `GET /api/v1/agent-uninstall.sh` return shell scripts
that put an agent on a host and take it off again. Neither needs authentication: the
installer takes the enrollment token as an argument, so the URL carries no secret, and
the uninstaller touches only the host it runs on.

The installer names the server's address, taken from `KLOUDVIEW_PUBLIC_URL` or else
from the request ([deployment.md](deployment.md#behind-a-tls-ingress)). An address that
is not a plain `http`/`https` origin is answered `400 origin_unverified`, or `500` when
it is `KLOUDVIEW_PUBLIC_URL` that does not fit, and never with a script.

An agent's ID and node ID are derived from its hostname, so hostnames must be unique
across the fleet. Enrollment carries the host's own machine ID, and a second machine
claiming a name another holds is refused with `agent_hostname_taken`; the same machine
re-enrolling takes its record back.

`POST /api/v1/agents/{id}/container-metrics` accepts cgroup readings per container.
CPU and memory percentages become metric samples on the container's own resource, so
containers carry a trend and can be alerted on like a node; byte counters and process
count are stored as resource attributes rather than being passed off as percentages.

Every resource's network is stored as cumulative byte counters (`networkRx`, `networkTx`), and a rate is read from two consecutive samples:

- **Containers** send `networkRxBytes` / `networkTxBytes`, read from the container's own network namespace. A container on the host network sends none, because its traffic is the host's. "Host network" means the same network namespace as the agent, so the agent has to run in the host's namespace, as its systemd unit does. An agent inside a container of its own would count host-network containers separately.
- **VMs** report rates. The server turns them into counters by adding rate × elapsed time to the previous sample, so the rate read back equals the rate that was sent. A rate that is not a number or is negative counts as 0. A rate above 10¹² B/s (about 8 Tbit/s) is held at that value, and the counter saturates instead of wrapping.
- **Fleet totals** (`/metrics/summary` with no resource, and `/metrics/timeseries`) sum nodes and hypervisors only. A guest's traffic leaves through its host's NIC and is already in the host's number. A guest requested by ID reports its own traffic.

An alert rule's `metric` names one reading from the metric catalog (`apps/server/internal/domain/metrics_catalog.go`). Any other name is refused with 400. A fixed name is used as is. A family is a prefix plus one mount, disk or NIC, as the agent names it: `/` is `fs_root` and `/var/lib/mysql` is `fs_var_lib_mysql`. A fixed name wins over a family it also starts with, so `link_down` is the count, not the link of a NIC called `down`. Names follow the sample rule: lowercase letters, digits and `_`, at most 48 characters.

| Name | Unit | Reading |
|---|---|---|
| `cpu`, `memory`, `disk` | percent | Share of cores, memory, and the root filesystem |
| `network_rx_rate`, `network_tx_rate` | rate | Node throughput across physical NICs, bytes/sec |
| `swap` | percent | Swap in use. A host without swap sends nothing |
| `cpu_iowait` | percent | CPU time spent waiting on disk I/O |
| `fs_max`, `inode_max` | percent | The fullest local mount, so one rule covers every mount |
| `disk_util_max` | percent | Busy time of the busiest physical disk |
| `nfs_stalled` | count | NFS mounts that did not answer within 2 seconds |
| `link_down` | count | Physical NICs without carrier |
| `ntp_synced` | bool | 1 while the kernel clock is synchronized |
| `ntp_maxerror_ms` | ms | The kernel's upper bound on clock error, not the error itself |
| `oom_kills`, `throttled_usec`, `throttled_count` | count | Container counters since the container started. Cumulative, so a rule may use `increased` |
| `fs_<mount>`, `inode_<mount>`, `nfs_<mount>` | percent | One mount's space or inodes in use. Mounts come from the host's namespace; one the agent's namespace hides, such as an NFS `/home` under the unit's `ProtectHome=true`, sends nothing rather than the empty mount laid over it |
| `disk_util_<dev>` | percent | One physical disk's busy time |
| `link_<nic>` | bool | 1 while the NIC has carrier |
| `nic_errors_<nic>`, `nic_drops_<nic>` | count | Errors or drops per second since the previous sample, so `> 0` means rising |
| `nic_crc_<nic>` | count | Received frames with a bad checksum per second since the previous sample, so `> 0` means rising. A driver without `rx_crc_errors` sends none. CRC errors are also inside `nic_errors_<nic>` |
| `net_rx_<nic>`, `net_tx_<nic>` | rate | One NIC's throughput, bytes/sec |
| `link_speed_<nic>` | rate | One NIC's negotiated link speed, bytes/sec. 1 Gb/s is 125000000. None while the NIC has no carrier or its driver reports no speed |
| `net_util_<nic>` | percent | The busier direction's share of one NIC's link speed. Receive and transmit are not added: a full-duplex link carries each at its full speed. None while the NIC has no carrier or its driver reports no speed |
| `ping_loss_<target>` | percent | Share of 5 ICMP echoes to the rule's probe target that got no reply. A target that answers nothing reads 100. See Ping rules |
| `ping_rtt_<target>` | ms | Mean reply time of the echoes that came back. None when none came back |
| `log_emerg`, `log_alert`, `log_crit`, `log_err`, `log_warning`, `log_notice`, `log_info`, `log_debug` | count | Entries the node's own journal logged at that priority within the rule's duration; container output is not counted |
| `log_auth_failures` | count | Failed logins within the duration: sshd's `Failed password` lines, and PAM's `authentication failure` lines from every other sender (sudo, su, login), so one attempt counts once. Any local user can write such a line with `logger`, so a count is a lead, not proof, and lines the agent's rate cap dropped are not counted |
| `log_kernel_io_errors` | count | Kernel lines containing `I/O error` within the duration |

The `log_` readings come with `"source": "logs"` in the catalog. No sample carries them, so they do not count toward the agent's 64 values: the server sums them from each node's log reports (`POST /agents/{id}/logs`) over the rule's `duration`, which for these must be 1m to 24h, the day of reports memory holds. A rule on one fires as soon as the count over its duration crosses the threshold, rather than once the condition has also held for the duration, and is checked again on every report, at least once a minute, so it resolves on the first report after the count drops back. After a restart the count is unknown, and the rule neither fires nor resolves, until the server has held the node's reports for the whole duration. `log_auth_failures` and `log_kernel_io_errors` are read from the streamed lines, so they stop rising once the agent's per-window line cap (500 warning-and-worse, 500 routine) is reached. Counts are kept by the minute, so a count can reach up to a minute further back than the rule's duration: a `1m` rule may count close to two minutes.

A metric rule's `operator` is `>`, `>=`, `<`, `<=` or `==`, which compare the reading itself, or `increased`, which compares how far the reading rose since the resource's previous sample. `increased` is accepted only on a reading the catalog marks `"cumulative": true`, a counter that keeps its total until its source restarts; any other reading is refused with 400. `{"metric": "oom_kills", "operator": "increased", "threshold": 0, "duration": "0s"}` fires on the sample that shows a new OOM kill and resolves on the next sample that shows none. With a longer `duration` the counter has to rise in every sample for that long, as with the other operators. The rise is unknown, and the rule neither fires nor resolves, on a resource's first sample, when the previous sample lacks the reading, and when the counter went down: a restart or a wrap started it again, and how far it has risen since is not known. A gap between samples is not a reset: the rise covers the whole gap.

The per-NIC rates (`nic_errors_`, `nic_drops_`, `nic_crc_`) are already rises since the previous sample, worked out by the agent with the same rules for the first sample and for a reset, so `> 0` on them means the counter rose. The `log_` counts are new entries within the duration, so `> 0` on them means new lines were logged.

A rule on a reading a node does not send never fires on that node. `GET /api/v1/alert-rules` returns the catalog next to the rules: `metrics` lists each entry's `name`, `unit`, `label`, `hint`, `family` and `cumulative`, and `reportedMetrics` lists the family names the caller's visible nodes sent in their latest sample, such as `fs_var_lib_mysql`. The console's rule form offers both and accepts a typed name for a mount or NIC no node has reported yet.

A rule has a `kind`: `metric`, the default, `service`, or `vm-state`. A rule without `kind` is a metric rule, so rules saved before service rules existed load unchanged. A metric rule needs `metric`, `operator` and `threshold` and takes no `units`. A service rule needs `units`, 1 to 32 systemd service names, and takes no metric condition:

```json
{"name": "Control plane", "kind": "service", "units": ["cloudstack-management", "mysql", "openvpn@server"],
 "duration": "5m", "severity": "critical", "scopePath": "production", "selector": {"role": "mgmt"}, "enabled": true}
```

The `.service` suffix is optional, so `mysql` and `mysql.service` are the same unit and listing both is refused. Other unit types (`.timer`, `.socket` and so on) are refused, because the agent lists services only. A service rule reads the services list of each matching node's latest inventory and sorts each watched unit into one of four states:

| State | systemd says |
|---|---|
| `active` | ACTIVE is `active` or `reloading` |
| `failed` | ACTIVE is `failed` |
| `inactive` | anything else, including `activating` and `deactivating` |
| `absent` | the unit is not listed, or LOAD is `not-found` |

Only `active` is healthy. `reloading` counts as active because the service keeps running while it rereads its configuration. `activating` does not, because a unit that crashes and restarts sits in `activating (auto-restart)` between attempts. The duration is the grace for a slow start. Each unit raises its own alert on the node, with `unit` set and a summary such as `mysql.service is inactive (activating/auto-restart)`, so a second unit failing pages on its own. The alert resolves when the unit is active again.

The agent sends inventory every five minutes, so that is how quickly a state change is seen. The duration is measured from the first inventory that showed the unit down, and each heartbeat checks it again, so a `1m` rule fires about a minute after that inventory rather than at the next one. A node whose agent is offline is not evaluated, because its own offline alert covers it. An inventory with no services list (an older agent, or systemctl could not be read) is not evaluated either, rather than reading every unit as absent. Nor is an inventory that arrived more than 10 minutes ago, twice the agent's cadence: the agent's reports have stopped, or are refused (an inventory over 1 MiB is) while its heartbeats still arrive. No alert is raised or resolved on it until a fresh one arrives. `GET /api/v1/alert-rules` also returns `reportedServices`, the service names (without `.service`) that the caller's visible nodes listed in their latest inventory, for the rule form to offer.

### Process, port and mount rules

Three more kinds watch for something that must exist on a node: `process`, `port` and `mount`. Each takes 1 to 32 targets in its own field, no metric condition, and no other kind's field:

```json
{"name": "WAS processes", "kind": "process", "processes": [{"name": "mysqld"}, {"command": "java .*ServerDaemon"}], "duration": "5m", "severity": "critical", "selector": {"role": "was"}, "enabled": true}
{"name": "DB and web ports", "kind": "port", "ports": [{"protocol": "tcp", "port": 3306}, {"protocol": "tcp", "port": 443, "address": "10.0.0.5"}, {"protocol": "tcp", "port": 80}], "duration": "1m", "severity": "critical", "enabled": true}
{"name": "Secondary storage", "kind": "mount", "mounts": ["/mnt/secondary", "/var/lib/mysql"], "duration": "0s", "severity": "warning", "enabled": true}
```

| Kind | A target is present when the latest inventory shows |
|---|---|
| `process` with `name` | a process whose kernel name is `name`, or whose executable's file name is. The kernel keeps 15 bytes of a name, so `cloudstack-agent` matches a process listed as `cloudstack-agen` that runs `/usr/bin/cloudstack-agent`. Zombies do not count. |
| `process` with `command` | a process whose command line (its arguments joined by spaces, as `ps -ef` prints them) matches the regular expression `command` (RE2 syntax, at most 256 characters). |
| `port` | a TCP socket in LISTEN, or for `udp` a bound socket with no peer, on `port`. With `address`, the socket is bound to that address, to `0.0.0.0` for an IPv4 address, or to `::`. |
| `mount` | a filesystem mounted at exactly that absolute path. |

Each target raises its own alert while it is absent for the rule's duration, with `unit` set to its label (`mysqld`, `/java .*ServerDaemon/`, `tcp/3306`, `tcp/10.0.0.5:443`, `/mnt/secondary`) and a summary such as `port tcp/3306 is absent`. The alert resolves when the target is back. Evaluation follows service rules: on each inventory and each heartbeat, not for a node whose agent is offline or is silenced, and not for a kind the inventory has no list for. An agent older than these rules sends no `listeners` or `mounts`, so its port and mount rules stay quiet; process rules work with every agent version. An inventory more than 10 minutes old is not evaluated, as for service rules. If the agent cut a list short (`processesTruncated`, `listenersTruncated`, `mountsTruncated`), a target missing from it is not reported absent. A mount target at or below a path in `mountsHidden` is not evaluated at all.

The agent reads listening sockets from `/proc/net/tcp`, `tcp6`, `udp` and `udp6`, and mounts from `/proc/1/mountinfo`, the host's mount namespace. It leaves out kernel filesystems such as `proc`, `cgroup2` and `overlay`, and tmpfs under `/run` and `/var/lib/kubelet`. It does not send what was mounted, because a `curlftpfs` or `sshfs` source can carry a password. Both are inventory lists, beside `processes`, each capped at 1024 entries with `listenersTruncated` or `mountsTruncated` set when cut:

```json
"listeners": [{"protocol": "tcp", "address": "0.0.0.0", "port": 3306}, {"protocol": "udp", "address": "127.0.0.53", "port": 53}],
"mounts": [{"path": "/var/lib/mysql", "fstype": "xfs"}],
"mountsHidden": ["/home", "/root", "/run/user", "/tmp", "/var/tmp"]
```

The agent's systemd unit sets `ProtectHome=true` and `PrivateTmp=true`, which lay empty mounts over `/home`, `/root`, `/run/user`, `/tmp` and `/var/tmp` in the agent's own mount namespace. Read from there, an NFS `/home` that has dropped would still look mounted. When `/proc/1/mountinfo` cannot be read (for example `/proc` mounted with `hidepid`), the agent reads its own namespace, leaves those five paths and everything below them out of `mounts`, and lists them in `mountsHidden`. A mount rule on a hidden path then shows `unknown` and never fires. `mountsHidden` is absent when the host's namespace was read.

`unreadable` lists the local and NFS mounts whose usage the agent cannot read, sorted by path. Each entry is a mount the agent's own namespace does not reach, either hidden by the unit or mounted after the agent started, where `/proc/1/root` is also refused (it takes `CAP_SYS_PTRACE`). `readings` are the names its usage would be sent under: `fs_<mount>` and `inode_<mount>` for a local mount, `nfs_<mount>` for NFS. A filesystem mounted at a readable place too is still read there, under that place's name, so `/export` keeps `nfs_export` while `/home` on the same NFS device is listed. The list is capped at 1024 entries with `unreadableTruncated` set when cut. It is `[]` when every mount is readable and `null` when the mount table could not be read. Agents older than the list do not send it. An inventory without the list marks no reading unreadable, and metric rules are judged as before:

```json
"unreadable": [{"path": "/home", "readings": ["nfs_home"]}, {"path": "/home/big", "readings": ["fs_home_big", "inode_home_big"]}]
```

A metric rule on one of those readings neither fires nor resolves on that node, because the reading never arrives. An alert already firing from before stays firing. The node's watch list shows the rule as `unreadable`.

`journalStorage` says whether the node keeps its journal across a reboot: `persistent` when journald writes this machine's journal under `/var/log/journal`, `volatile` when it writes it under `/run/log/journal`, which a reboot empties. It is absent when the agent finds neither, and agents older than the field do not send it; the console shows both as unknown.

```json
"journalStorage": "persistent"
```

`GET /api/v1/alert-rules` returns `reportedProcesses`, `reportedPorts` (as `tcp/443`) and `reportedMounts` from the caller's visible nodes for the rule form to offer.

### Ping rules

A `ping_loss_<target>` or `ping_rtt_<target>` metric rule carries the target it measures as `probe`, and only such a rule takes one:

```json
{"name": "Core switch loss", "kind": "metric", "metric": "ping_loss_core1", "operator": ">", "threshold": 20, "duration": "3m", "severity": "warning", "enabled": true, "probe": {"name": "core1", "address": "10.0.0.1"}}
```

- `probe.name` equals the metric's `<target>`: a lowercase letter and up to 15 lowercase letters or digits.
- `probe.address` is one IPv4 literal, unicast or loopback. `0.0.0.0`, broadcast and multicast are refused, and so are hostnames, ranges, CIDRs and IPv6: only IPv4 targets are probed.
- `{"name": "gw", "gateway": true}`, with no address, probes the node's default gateway, read on each node from `/proc/net/route`. `gw` names nothing else. The gateway is never probed unless a rule names it.
- One name is one target across every rule: a write that gives a known name another address is refused with `400 probe_conflict`. The message names neither the other address nor the rule that holds it. Two rules on the same name and address, such as loss and RTT, share the target.
- A node probes at most 8 targets across the rules that apply to it, and the fleet at most 32 distinct addresses across its enabled rules (gateways not counted). A write over either is refused with `400 collection_limit`, naming no other rule's target.

The targets reach the agent as the `ping` part of its collection config (schema 2, see Collection config). The agent probes them one after another every 60 seconds, off its sample loop: 5 echoes 200 ms apart, each waiting at most 1 s, so a round of 8 dead targets lasts at most 14.4 s. It uses unprivileged ICMP datagram sockets, which the kernel allows only to groups inside `net.ipv4.ping_group_range` (see `docs/agent-installation.md`). The readings rank below every reading the agent takes itself under the 64-value cap.

The inventory's `probes` section gains `ping` and `unavailable`:

```json
"probes": {"configSchema": 2, "configVersion": "5d1f0c9a7be2e410", "configError": "",
  "ping": {"state": "denied", "reason": "net.ipv4.ping_group_range is \"1 0\"; agent gid 998 is outside it"},
  "unavailable": [{"reading": "ping_loss_gw", "reason": "no default route"}, {"reading": "ping_rtt_gw", "reason": "no default route"}]}
```

`ping.state` is `ok`, `idle` (no targets) or `denied` (the kernel refused the socket). A denied agent sends no ping reading at all, never a made-up 100% loss. The agent sends its inventory on the tick after the state changes.

A ping rule is listed on the node's watch list only when its reading cannot arrive: `unknown` with `reason` `agent-update` on an agent older than schema 2, `config-pending` or `config-rejected` as for sysctl keys; `unreadable` with the agent's reason when it is denied or the reading is unavailable. Such a rule neither fires nor resolves on that node.

### Kernel parameter rules

A `sysctl` rule names 1 to 32 kernel parameters and the value each must hold, with no metric condition and no other kind's field:

```json
{"name": "Kernel tuning", "kind": "sysctl", "sysctls": [{"key": "vm.swappiness", "expected": "10"}, {"key": "net.ipv4.tcp_rmem", "expected": "4096 131072 6291456"}, {"key": "net.bridge.bridge-nf-call-iptables", "expected": "1"}], "duration": "0s", "severity": "warning", "enabled": true}
```

A `key` is dotted lowercase words (`a-z`, `0-9`, `_`, `-`), at least two of them, at most 128 bytes, as `sysctl` names it: `net.ipv4.conf.eth0.rp_filter`, never `net/ipv4/...` or a wildcard such as `net.ipv4.conf.*.rp_filter`. `kernel.random` and everything under it (the boot ID and entropy state) any key containing `secret`, and any key ending in `_key` (`net.ipv4.tcp_fastopen_key`) are refused, by the server and again by the agent. `expected` is at most 256 characters, not blank, with no control characters other than whitespace. A key may appear once per rule.

The value is compared word by word, so the kernel's tabs and trailing newline do not count, and a word that is an integer is compared by value, so `010` matches `10`. Anything else is compared as text: `1.0` does not match `1`.

The agent reads only the keys the server gives it, from `/proc/sys/<key with dots as slashes>`, at most 128 keys and 1024 bytes each, and sends them in its inventory:

```json
"sysctls": [{"key": "vm.swappiness", "value": "60"}, {"key": "net.ipv4.tcp_rmem", "value": "4096\t131072\t6291456"}, {"key": "net.bridge.bridge-nf-call-iptables", "error": "absent"}, {"key": "vm.drop_caches", "error": "unreadable"}]
```

| What the inventory says of a key | State | Alert |
|---|---|---|
| a `value` equal to `expected` | `match` | resolves |
| a `value` that differs | `mismatch` | fires, summary `sysctl vm.swappiness is 60, expected 10` |
| `error` `absent`: this kernel has no such key, such as a bridge key without `br_netfilter` loaded | `absent` | fires, summary `sysctl net.bridge.bridge-nf-call-iptables is not in this kernel, expected 1`; the console shows "Not in this kernel" (커널에 이 키가 없음). A key the agent cannot read (EACCES, e.g. some net.* keys limited by network namespace) is `unreadable` and stays unknown, so a permission problem is never shown as a missing setting |
| `error` `unreadable` or `too long` | `unknown` | neither fires nor resolves |
| nothing: the key is not in `sysctls`, or there is no `sysctls` | `unknown` | neither fires nor resolves |

Each key raises its own alert with `unit` set to the key. Evaluation otherwise follows the other watch rules: on each inventory and heartbeat, not on an offline or silenced node, not on an inventory more than 10 minutes old. The keys reach the agent through its collection config (see Collection config). On a node whose agent is too old to take it, every key shows `unknown` with reason `agent-update`.

`GET /api/v1/resources/{id}/watches` lists what the enabled service, process, port, mount and sysctl rules watch on one node, from its latest inventory. Each item has `ruleId`, `ruleName`, `kind`, `severity`, `duration`, `target`, `state` (`present` or `absent`; a service's four states; or `unknown` when the inventory has no list for the kind or arrived more than 10 minutes ago, as one item per rule without a target), `healthy`, `summary`, `firing`, and `since`, when the target was first seen down while its alert is pending or firing. A target the inventory cannot judge (missing from a truncated list, or under `mountsHidden`) has no item. A sysctl rule has one item per key, with `expected` and, when the agent read the key, `actual`, both with their words separated by one space; `state` is `match`, `mismatch`, `absent` or `unknown`, as in the table above. A metric rule whose reading is in the inventory's `unreadable` is listed too, with `kind` `metric`, `metric` the reading, `target` the mount, `state` `unreadable`, and `firing` and `since` as for the others. Other metric rules are not listed. `observedAt` is when that inventory arrived. It needs `resources:read` on the node, and lists only the rules the caller may read under `alert-rules:read`, as `GET /api/v1/alert-rules` does.

A `vm-state` rule takes no condition fields: no `metric`, `operator`, `threshold` or `units`. It watches the libvirt guests on matching hypervisors and fires when the host stopped one, told apart from a stop its owner or an operator made by libvirt's reason for the state. The agent reports each guest's `state` and `stateReason`, the reason named after libvirt's `virDomain<State>Reason` enums:

| State | Reason | Resource health | `vm-state` rule fires |
|---|---|---|---|
| `running`, `blocked` | any | healthy | no |
| `crashed` | any | critical | yes |
| `shut off` | `crashed` (QEMU died), `failed` (could not start), `daemon` (killed by libvirtd) | critical | yes |
| `paused` | `ioerror` (its disk stopped answering, as when NFS hangs), `watchdog`, `crashed`, `postcopy_failed`, `api_error` | critical | yes |
| `shut off` | `shutdown` (from inside the guest), `destroyed`, `saved`, `migrated`, `from_snapshot`, `unknown` | warning | no |
| `paused` | `user`, `migration`, `save`, `dump`, `snapshot` and the rest | warning | no |
| `shutting down`, `suspended` | any | warning | no |

`unknown` does not fire. It is what an older agent sends, and what libvirt reports for a guest it has not run since libvirtd started, so after a host reboot every guest that was left off reads `shut off (unknown)`. The hypervisor's own offline alert covers the reboot. The summary reads `web-01 is shut off (crashed)`. The guests come from the hypervisor's latest inventory and their state from the VM metric path, which updates it every tick, so a crash is seen within a tick. A guest no longer in the inventory resolves its alert. As with service rules, the duration is rechecked on each heartbeat, and a hypervisor whose agent is offline is not evaluated:

```json
{"name": "Guest stopped by host", "kind": "vm-state", "duration": "10m", "severity": "critical", "enabled": true}
```

Rule duration is allowed from 0 up to 30 days, and an alert is created only after the condition holds continuously for that duration. Thresholds must be 0 or greater, at most 100 for a percent reading and at most 1 for a bool reading. Severity is `warning` or `critical`. When a rule is modified, disabled, or deleted, existing active alerts are resolved and the evaluation duration is reset. When a user resolves or deletes an alert, the tracking state is also reset so that later conditions are re-evaluated with a fresh duration.

`/api/v1/alert-silences` suppresses alerts based on a time window of up to 30 days, a hierarchical scope, a tag selector, and optionally `resourceIds` (up to 500 resources, each of which must exist and be in the caller's scope; empty means no narrowing). A resource covered by an active silence, or set to `maintenance` by hand, reports `health: maintenance`, ahead of alert-derived and stale health. When an active window is created, existing matching alerts transition to `silenced`, and new matching alerts are not created within the window.

A silence also takes `reason`, why alerts are held (up to 1000 bytes), and `noticeId`, the number of the announcement of the work (up to the name limit). Both are optional in the API, so scripts that open silences keep working; the console requires a reason. `GET /api/v1/alert-silences/{id}/alerts` lists, oldest first, every alert on a resource the silence covers that was open at some moment of its window: raised before the window ended and not resolved before it began. An alert the silence held reads `silenced`. A rule does not evaluate a silenced resource, so a condition that began and ended inside the window raised no alert and is not listed. The caller needs read on the silence's scope and sees only alerts on resources it may read; an unknown silence, or one outside the caller's scope, is 404:

```json
{"name": "Rack 8 firmware", "reason": "BMC firmware update", "noticeId": "NOTICE-2026-031",
 "resourceIds": ["node-r8-01"], "startsAt": "2026-12-15T01:00:00Z", "endsAt": "2026-12-15T03:00:00Z"}
```

An Incident must include at least one resource or an existing alert. The resources of linked alerts are automatically merged into the Incident's `resourceIds`, and creation, modification, status changes, and timeline queries are validated against the actual scope of those targets. The supported states are `declared`, `investigating`, `mitigating`, `monitoring`, and `resolved`.

## Sites and node services

Recovering a service means knowing where a node runs and what each of its services holds. A **site** is the place nodes run in, written down by an operator. A node's **services** are read from its latest inventory, never from a table of their own: the inventory is already stored, and a second copy would be a second thing to keep in step.

### Sites

`GET /api/v1/sites` returns `{"items": [...]}`, `[]` when none exist. `POST`, `PUT /api/v1/sites/{id}` and `DELETE /api/v1/sites/{id}` take and return the same body; a delete answers `204`. The grants are `sites:read`, `sites:create`, `sites:update` and `sites:delete`; holding everything on `resources` grants none of them, because where the fleet runs is not part of the fleet.

```json
{"id": "site-1766987154000000000", "name": "Seoul IDC", "role": "primary", "description": "main room",
 "tags": {"region": "kr"}, "nodeIds": ["node-r1n10", "node-r1n11"], "hiddenNodes": 0,
 "createdAt": "...", "updatedAt": "..."}
```

`role` is `primary` (where the services run today) or `recovery` (where they are meant to come back). It is required: a site's role says where recovery would go, and nothing guesses that for an operator. A site stored before roles existed carries none and reads as `primary`, which claims nothing about taking over.

Nodes ride the body as `nodeIds`, the way a team carries `memberIds`, and a `PUT` writes the whole list: a node left out of it is in no site afterwards. **A node is in at most one site.** That is structural rather than a rule: assignment is kept as a node-to-site map, which cannot hold two sites for one node. Naming a node another site holds is refused with `409 node_in_other_site`, naming that site, rather than moving it: the operator would otherwise have silently changed a record they were not looking at. Release it there first. Nothing is written when one node is refused, so a site is never left half assigned. Deleting a site leaves its nodes in no site, and deleting a node takes it out of its site.

**Putting a node in a site and taking it out are the same statement about that node, so both need the grant for it.** Every node whose assignment a write changes is checked: one the body adds, one it leaves out and so releases, and every node a `DELETE` releases. A node the write leaves where it is needs nothing, because nothing about it changes. The refusal is `403 access_denied` naming that node, and nothing is written.

**`nodeIds` carries only the nodes the reader may see, and `hiddenNodes` counts the rest.** A site is readable by whoever its tags admit, which is not the same set as the nodes it holds, and a filtered list with nothing beside it would read as the whole of what the site holds. The count says others exist without naming them.

Such a reader cannot send back a list naming nodes they never saw, so **a `PUT` keeps the nodes its author cannot see** and applies the list it was given to the rest. Releasing them instead would change records the operator never saw; refusing the write instead would leave a site nobody can edit unless they can see all of it. The console says so in the site form. Naming a node outside the caller's scope is refused even where it changes nothing, so a write cannot be used to find out which nodes were kept back.

**A check and the write it authorized are one step.** The nodes a write releases were checked as the site held them when it was read, so the write lands only while the assignment is still that one; otherwise it is refused with `409 site_changed` and the caller reads the site again. The site record and its assignment are written together under one lock, so an update that was in flight when the site was deleted cannot bring it back.

| Refusal | Why |
|---|---|
| `400 fields_required` | no name, a name of spaces, or one over 128 characters |
| `400 invalid_role` | a role that is not `primary` or `recovery`, the empty role included |
| `400 invalid_description`, `400 invalid_tags`, `400 too_many_nodes`, `400 invalid_nodes` | a description over 1000 characters, more than 32 tags, more than 500 nodes, or a node id listed twice |
| `400 node_not_found` | a node id the fleet does not have |
| `403 access_denied` | the site's tags are outside the caller's scope, or a node the write names, adds or releases is |
| `409 node_in_other_site` | another site holds that node; the message names that site and the node by name, not by id |
| `409 site_changed` | the site's nodes changed between the read this write was authorized against and the write itself; read it again and retry |
| `409 in_protection_group` | a protection group runs in or recovers to this site; the message names that group and which of the two it is. Change the group first |

### A node's services

`GET /api/v1/resources/{id}/services` is what runs on one node and which of it holds data a recovery would have to bring along. It takes `resources:read`, as the node's watch list does. Only a `node` or `hypervisor` has a service list: every process, container and VM the inventory materializes carries its node's agent id, so asking one of those for a service list answers `404 not_found` rather than repeating the node's list under the process's name.

```json
{"items": [
   {"name": "mysql.service", "kind": "unit", "state": "active", "sub": "running",
    "containerId": "", "image": "",
    "statefulCandidate": "yes", "statefulReason": "database-data-directory, logs-directory",
    "database": "mysqld", "databaseDataUnknown": false,
    "dataPaths": [{"path": "/var/lib/mysql", "signal": "database-data-directory"},
                  {"path": "/var/log/mysql", "signal": "logs-directory"}],
    "configPaths": [{"path": "/etc/mysql", "signal": "configuration-directory"}],
    "dependsOn": ["network.target"], "needsMounts": ["/var/lib/mysql"],
    "listenPort": 3306, "unreadable": "", "truncated": false,
    "confirmed": true, "confirmedAt": "2026-12-29T05:27:03Z", "confirmedBy": "sujin",
    "operatorStateful": "yes", "operatorDataPaths": ["/srv/dump"], "operatorNote": "replicated nightly",
    "healthCheck": {"type": "listen-port", "port": 3306},
    "missing": false, "firstSeenAt": "2026-12-28T21:00:00Z", "lastSeenAt": "2026-12-29T05:27:03Z",
    "runtime": {"reported": true, "restarts": 0, "result": "exit-code",
                "activeEnterAt": "2026-12-29T11:39:33+09:00",
                "inactiveEnterAt": "2026-12-29T11:39:36+09:00",
                "unitFileState": "enabled"}}],
 "observedAt": "2026-12-29T05:27:03Z", "status": "ok", "truncated": false,
 "containerRuntimesUnreadable": []}
```

`runtime` is what systemd records about the unit beyond the four columns `list-units` prints, and it is what a diagnosis is read from. The five properties ride on the `systemctl show` call discovery already makes, so a node pays nothing for them.

**`reported` is the question the rest of the block answers to.** It is false for a container row, which has no systemd properties at all, for an agent older than this contract, and for a unit outside the agent's describe filter. A diagnosis on such a service rests on fewer facts and says so, rather than reading silence as a clean record. Every other field is absent rather than empty when systemd said nothing, and `restarts` absent means nobody said — which is not the fact that `0` states, namely that systemd has not restarted the unit.

**Both timestamps are on the node's own clock**, in the node's own zone offset, because systemd prints them in the node's zone and the agent reads them there. They are shown and labelled as the node's wherever they appear, and nothing compares either with the server's clock to decide anything. Either is absent whenever the unit has never been in that state, which is common. A failed unit keeps the `activeEnterAt` of the last start it did manage, so that stamp alone never means "active now".

`result` and `unitFileState` come from closed vocabularies in `docs/contracts/agent-server.json`, which also maps each systemd property to the key it arrives as; a value outside either vocabulary is read as nothing reported rather than passed through. `unitFileState` is evidence a person reads and never a rule driver: a unit with no `[Install]` section reports `static` whatever it is doing, and one measured host reported `ssh.service` as `disabled` while it was running.

`dataPaths`, `configPaths`, `dependsOn`, `needsMounts` and `operatorDataPaths` are always arrays, never `null`, so nothing reading them has to check. Each discovered path carries the signal that found it, from the closed vocabulary in `docs/contracts/agent-server.json`, because "this is a data directory" is a guess and an operator confirming it has to see what the guess rests on: a `state-directory` is near certain, a container's `bind-mount` could be either, and a `database-data-directory` was read from how the process was started.

**`statefulCandidate` has three values and never two**, and is derived from `dataPaths` on every read rather than stored beside them:

| What the report says of a service | Candidate | `statefulReason` |
|---|---|---|
| one or more data paths | `yes` | the distinct signals behind them, `"state-directory, bind-mount"` |
| `database` is set and no path carries `database-data-directory` | `yes` | the signals found, plus `database-data-unknown` |
| `dataPaths` is `[]`: it was looked at and writes nothing | `no` | `""` |
| `dataPaths` is null with `unreadable` set | `unknown` | `properties` or `mounts`, the agent's own reason |
| `dataPaths` is null with no reason, in a report that carries discovery | not listed | — |
| the report carries no discovery at all | `unknown` | `agent-update` |
| a confirmed service this report does not carry at all | `unknown` | `missing`, with `missing: true` |
| a confirmed service this report lists and no longer describes | `unknown` | `truncated` or `not-described`, with `missing: false` |

**A service that runs a database holds data wherever that data is.** `database` is the database program the agent found running under the service, from `serviceDatabasePrograms` in the contract, and is `""` where none runs. The packaged `mysqld`, `mariadbd` and `redis-server` are started from their own config file with no path on the command line, so nothing discovers their data directory and the paths that *were* found — a configuration directory, a log directory, the runtime's own volume — are not it. Deriving `no` from that would tell an operator this node holds nothing to protect, which is the one mistake this model exists to avoid, so such a service is `yes` with `database-data-unknown` in its reason and `databaseDataUnknown: true`, and the console asks the operator to fill in `operatorDataPaths`. Nothing guesses a default path and no config file is read: a guessed path would read exactly like a discovered one. A database whose `unreadable` reason is set is `yes` for the same reason, and keeps the reason beside the verdict. An agent older than service discovery sends no `database`, and its services stay `unknown` with `agent-update`.

`state` is `active`, `failed`, `inactive`, `absent`, or `unknown` for a container a runtime listed without saying whether it runs. A container is never `inactive` for want of being spoken for.

`kind` is `unit` or `container`, and is empty on a service no report ever carried: a service confirmed on a node whose agent cannot say what runs there has nothing to read a kind from, and a guess would be the one field saying what it is.

`status` is what this report can say, in one word, because the question "does an empty list mean nothing runs here" has one answer and the server is the one that knows it. Only `ok` lets an empty list mean the node runs nothing stateful:

| `status` | What it means |
|---|---|
| `ok` | a live report from an agent that reports service discovery |
| `stale` | the report is more than 10 minutes old, twice the collection cadence, so it says nothing about now whatever it carries. `items` is empty |
| `not-reported` | **an agent older than service discovery**, which sends the four columns `systemctl list-units` prints and nothing else. Its node is not a node holding nothing: every service it listed is returned with `statefulCandidate: "unknown"` and `statefulReason: "agent-update"`, and the console says "not reported by this agent" of the section rather than "this node runs nothing stateful" |
| `unreadable` | an agent that reports discovery and sent no `services` list at all: `systemctl` was not read, which is unknown too |

An agent counts as reporting discovery when it advertises the `services` capability or any row carries a `dataPaths` key, so a discovery agent on a node that runs nothing still reads `ok` rather than `not-reported`.

**`containerRuntimesUnreadable` are the node's container runtimes that are installed and would not answer** — a daemon that is down, a socket the agent is refused. Their containers are missing from the list, so the list is partial in the same way a cut one is, and an empty services table on such a node is not a node that runs nothing. The agent tells this apart from a host with no runtime, where it would otherwise report the same empty list: a missing binary is a host without a runtime and names nothing here, and `containerd` is named only where no other runtime answered, because `ctr` refuses an unprivileged agent on every host and that costs nothing where docker has already listed the same containers. The console says so over the table and never says the node runs nothing while it is set.

`truncated` is separate because it is orthogonal: `ok` with `truncated` is a real combination and the other three are not. The agent's list stopped at its cap, so what was dropped is unknown rather than absent and a cut-short list is never read as a node holding nothing. A single service's own lists hitting their caps sets `truncated` on that row.

**The list the agent sends is much longer than the list this returns** — 167 rows against 41 on one measured host — and that is deliberate, not a bug. The agent keeps reporting every unit exactly as before, because a unit it stopped listing would read as absent to a service alert rule watching it and fire forever. Its DR filter decides only which units carry discovery detail. A unit with a null `dataPaths` and no `unreadable` reason is one outside that filter, a oneshot, a transient unit or a unit file that is gone, and is left out here: nothing is unknown about it, it is simply not a service this model is about.

A container rides the same `services` list with `kind: "container"` and an empty `load`. It is a service of the node and belongs here. **It is invisible to service alert rules and to their picker**, because a rule naming one would have the `.service` suffix added, find no such unit, and report it absent forever, which is the mistake `validateServiceCondition` already refuses for a timer or a socket.

### Services across the fleet

`GET /api/v1/services` is the same rows across every node the caller may read, each with `nodeId`, `nodeName`, `siteId`, `siteName`, `groupId` and `groupName`, alongside `total`, `limit`, `offset` and `unknownNodes`. It takes `services:read`, and only nodes inside the caller's scope are listed.

`groupId` and `groupName` are the protection group this service is in, and are `""` for one in no group. The row carries the group's name and not only its id because **what holds data and no group protects is the first thing a customer has to see**, and a console showing it should not have to join two lists to say which services those are.

| Name | Default | Description |
|---|---:|---|
| `site` | none | one site id; nodes in no site are excluded |
| `group` | none | one protection group id, or `none` for the services no group protects |
| `kind` | none | `unit` or `container` |
| `stateful` | none | `yes`, `no` or `unknown`, matched against the verdict an operator would act on: their own correction where they made one, the derived one where they did not |
| `state` | none | `active`, `failed`, `inactive`, `absent` or `unknown` |
| `q` | none | partial match on the service name, image, node name or any of its data paths |
| `limit` | 200 | up to 1000 |
| `offset` | 0 | starting position; `nextOffset` is returned while a next page exists |

`unknownNodes` counts the caller's nodes whose `status` is not `ok`, plus those whose list was cut short or whose container runtime would not answer. An operator reading an empty list can then tell "nothing here" from "nobody said", and any count above zero means the list is partial.

### Confirming a service

`PUT /api/v1/resources/{id}/services/{service}` records an operator confirming or correcting one service, and takes `services:update` on that node. It answers `200` with the service exactly as a read of the node would return it, so a console need not read the node again.

```json
{"operatorStateful": "yes", "operatorDataPaths": ["/srv/dump"], "operatorNote": "replicated nightly",
 "healthCheck": {"type": "listen-port", "port": 3306}}
```

**A discovered fact and an operator's decision are separate fields and separate storage.** A new agent report rewrites every discovered field and never `confirmed`, `operatorStateful`, `operatorDataPaths`, `operatorNote` or `healthCheck`; a confirmation writes only those and never restates a discovered path. `operatorStateful` is the correction, kept beside the derived `statefulCandidate` rather than replacing it, so the console shows the discovered verdict and the correction side by side. `operatorDataPaths` are plain absolute paths: they correct the discovered list, which keeps its signals.

The write replaces the whole decision, so a field left out is cleared. Sending an empty `operatorStateful` and an empty `operatorDataPaths` returns the service to its discovered verdict, which is how a correction made in error is undone. The same body twice leaves the same record. A confirmation is never withdrawn: it records who signed and when.

`healthCheck.type` is `none`, `unit-active`, `listen-port` or `http`, and the last two need a `port` of 1 to 65535 while the first two take none. **Nothing probes any of them yet**; each is a declaration recorded now for a later phase to act on.

A service may be confirmed whether or not the current report carries it, because the node may be running an agent that cannot say. One the report does carry stamps `firstSeenAt` and `lastSeenAt` from that report, and every later report that still lists it moves `lastSeenAt`. **A confirmed service a later report does not carry at all reads `missing: true` with `state: "absent"` and keeps the moment it was last there, rather than being deleted**: the decision outlives the service, and its absence is the news. An unconfirmed service that stops being reported simply stops being listed. Nothing is missing while `status` is anything but `ok`, because nothing is known.

A confirmed service the report still **lists** but no longer **describes** has not disappeared: it has left the agent's DR filter, usually because a grown host hit the describe cap. It reads `missing: false` with `statefulCandidate: "unknown"`, and `statefulReason` of `truncated` when the list was cut short or `not-described` otherwise. Its state and `lastSeenAt` still come from the report, because it is still running.

| Refusal | Why |
|---|---|
| `400 invalid_service` | a service name that is not 1 to 128 characters of letters, digits and `. _ - @ :` |
| `400 invalid_stateful` | `operatorStateful` other than `yes`, `no`, `unknown` or empty |
| `400 invalid_path`, `400 too_many_paths` | a path that is not absolute and already clean, one listed twice, or more than 16 |
| `400 invalid_note` | `operatorNote` over 1000 characters |
| `400 invalid_health_check` | an unknown type, a `listen-port` or `http` check with no port, or a port on a check that takes none |
| `403 access_denied` | the node is outside the caller's scope |
| `404 not_found` | no such node |

Confirming also writes its own audit event, `service-decision`, beside the request's own: the request event says a `PUT` succeeded, and this one says which fields the operator corrected and what each changed from, as a rule change does. Its metadata carries `resourceId`, `service`, `change` (`confirmed` or `updated`) and `fields`.

## Protection groups and recovery criteria

A site says where nodes run and a service list says which of them holds data. A **protection group** is the sentence an operator writes with those two: *these services fail over together, this is how fast and how completely they must come back, and this is what protects their data.* It is the record an auditor reads and the record a later phase judges readiness from. Nothing in it is discovered and nothing in it is a verdict.

### Protection groups

`GET /api/v1/protection-groups` returns `{"items": [...]}`, `[]` when none exist. `POST`, `PUT /api/v1/protection-groups/{id}` and `DELETE /api/v1/protection-groups/{id}` take and return the same body; a delete answers `204`. The grants are `protection-groups:read`, `:create`, `:update` and `:delete`; holding everything on `resources`, or on `sites`, grants none of them.

```json
{"id": "pg-1767000000000000000", "name": "Core banking", "description": "deposits and transfers",
 "primarySiteId": "site-1766987154000000000", "recoverySiteId": "site-1766987154000000001",
 "profileId": "finance", "profileVersion": 1, "tier": "core",
 "rtoMinutes": 120, "rpoMinutes": 5, "coreBusinessFunction": true,
 "owner": {"kind": "team", "id": "team-dba"},
 "declarers": [{"kind": "user", "id": "sujin"}],
 "dependsOn": ["pg-1767000000000000001"],
 "sources": [{"id": "ps-1767000000000000000-0", "kind": "pgbackrest", "nodeId": "node-r1n10",
              "name": "main", "paths": ["/var/lib/postgresql/16/main"], "database": "kloudview",
              "retentionDays": 28, "note": ""}],
 "tags": {"region": "kr"},
 "members": [{"nodeId": "node-r1n10", "service": "postgresql.service", "startOrder": 1},
             {"nodeId": "node-r1n11", "service": "kloudview-server.service", "startOrder": 2}],
 "hiddenMembers": 0, "hiddenSources": 0,
 "findings": [], "profileKnown": true, "profileLatestVersion": 1,
 "createdAt": "...", "updatedAt": "..."}
```

`primarySiteId` is required: a group runs somewhere. `recoverySiteId` is not, because **a group with nowhere to go is worth writing down** — that is the gap an operator most needs on the screen. A group may not recover to the site it already runs in.

`rtoMinutes` and `rpoMinutes` are the operator's own targets in minutes, and both may be absent. They are absent rather than zero where nobody has decided, because **zero is an answer**: an RPO of 0 is continuous replication. A target over a year is refused as a typing slip.

`coreBusinessFunction` is the operator declaring that this group carries a core business function (핵심업무). Only they can know it, and under 전자금융감독규정 제23조제9항 it is the declaration the recovery time limit hangs on.

`owner` and `declarers` are existing users or teams, `{"kind": "user"|"team", "id": "..."}`. A name typed into a box is nobody to call at three in the morning, so each is checked against the fleet's accounts. **The list is read at the moment somebody declares and again at the moment somebody approves**, not when the group was written, because a list written months earlier may name a person who has left: see [Who may declare a disaster](#who-may-declare-a-disaster) and [Failing a protection group over](#failing-a-protection-group-over). Changing `declarers` needs `protection-groups:declare-authority` as well.

`dependsOn` names the groups this one needs in place before it can come up: the shared base, which in practice is DNS, authentication, or whatever every other group resolves a name or checks a password against. It is one way round on purpose. Bringing an application up against a directory that is half moved is how a recovery produces a service that answers and rejects every login.

**A dependency is refused when the list is saved, not on the night.** Each of these is `400 invalid_request`, with the code below and nothing written:

| Refusal | When |
|---|---|
| `invalid_dependency` | the group names itself |
| `invalid_dependency` | the same group is named twice |
| `invalid_dependency` | more than 8 groups are named. A shared base is one or two things, and a longer list is an estate rather than an order |
| `invalid_dependency` | a dependency has no group id |
| `invalid_dependency` | the list would make a circle of groups that each need the other first. The walk starts from the group as it would be saved, so a circle an edit would create is refused by that edit. No order satisfies a circle, and the night of the disaster is the worst time to find that out |
| `group_not_found` | a named group does not exist |

A group's own plan is **blocked**, not warned, while a group it depends on is itself part way through its own failover. That is the `dependency-not-ready` gap, and it is blocking: see [the gaps](#what-stands-in-the-way).

`members` are the services the group holds, with the order a recovery would start them in; services that start together share an order. They ride the body the way a site carries `nodeIds`, and a `PUT` writes the whole list: a service left out of it is in no group afterwards. **A service is in at most one group.** That is structural rather than a rule: membership is kept as one record per service, keyed by node and service name, and that map cannot hold two groups for one service. Naming a service another group holds is refused with `409 service_in_other_group`, naming that group, the service and the node by name rather than moving it. Nothing is written when one service is refused, so a group is never left half assigned.

**Putting a service in a group and taking it out are the same statement about the node that runs it, so both need the grant for that node.** Every service whose group a write changes is checked: one the body adds, one it leaves out and so releases, and every one a `DELETE` releases. A service the write leaves where it is needs nothing, and a reorder is a change to the group rather than to any node. The refusal is `403 access_denied` naming that node, and nothing is written.

**`members` and `sources` carry only the nodes the reader may see; `hiddenMembers` and `hiddenSources` count the rest.** A group is readable by whoever its tags admit, which is not the same set as the nodes it names, and a filtered list with nothing beside it would read as the whole of what the group protects. Such a reader cannot send back what they never saw, so **a `PUT` keeps the members and sources its author cannot see** and applies the list it was given to the rest. This is the choice sites make for their nodes, for the same reason and with the same alternative rejected: refusing the write would leave a group nobody can edit unless they can see all of it.

**A check and the write it authorized are one step.** The services a write releases were checked as the group held them when they were read, so the write lands only while the membership is still that one, start order included; otherwise it is refused with `409 protection_group_changed` and the caller reads the group again. The record and the membership are written together under one lock.

**Send back the `updatedAt` you read.** A `PUT` that carries it is refused with the same `409` when anybody saved the group since, so two people editing one group do not write over each other's targets or sources. Without it only a change during the request itself is caught.

### Protection sources

A **protection source** is an operator saying what protects which data. It names the node, kind and name that an agent's protection report will carry its evidence under, and the data it covers — never the evidence itself.

| `kind` | What it points at |
|---|---|
| `postgresql-replication` | a PostgreSQL cluster's replication, by database name |
| `mysql-replication` | a MySQL **or MariaDB** server's replication, by the name the declaration gives it |
| `pgbackrest` | a pgBackRest stanza |
| `xtrabackup` | a Percona XtraBackup **or mariabackup** backup directory |
| `restic` | a restic repository |
| `result-file` | a backup script's own result file |
| `other` | something kept outside this product: an operator writing down that the data is covered elsewhere |

One kind covers MySQL and MariaDB together, and one covers XtraBackup and mariabackup together: the agent reports which engine answered, so an operator is not asked to get a fork's name right. A kind that names an engine covers only that engine's services — `pgbackrest` and `postgresql-replication` a `postgres` or `postmaster` service, `mysql-replication` and `xtrabackup` a `mysqld` or `mariadbd` one — and is read as **not covering** a service of another engine, rather than as covering it by default. `restic`, `result-file` and `other` name no engine and cover whatever they are declared over.

`paths` are absolute paths the source covers and `database` the database it covers; one or the other is required, because a source that covers nothing is not a statement about data. `other` is the exception: there is nothing here to name, and saying so is the point of recording it. `retentionDays` is the retention the operator committed to, not one any report found.

**A source whose report has not arrived is a source all the same.** The reports are written by the agent half of this system; a group is filled in before an agent is updated, and a missing report is news for a later phase to report, never a reason to refuse the record.

### Criteria profiles

`GET /api/v1/criteria-profiles` returns every version of every built-in profile, and `GET /api/v1/criteria-profiles/{id}` one of them: the newest, or the one a group pinned when `?version=` names it. Both take `protection-groups:read`. **The profiles are read-only.** Every figure lives in exactly one place in the server (`apps/server/internal/domain/criteria_profile.go`), so the console form, the API's findings and this table cannot drift apart.

A group records `profileId` and `profileVersion`, and is read against **that** version for the rest of its life: a figure changing in a later version of a standard must never change what a group already signed up to without anybody saying so. An edit that says nothing about the version keeps it; moving a group to a newer version is a decision somebody takes by sending one. A group pinned to a version this server no longer defines reads with `profileKnown: false` and **is not judged at all** — reading it against whatever the newest version says is exactly what pinning prevents. `profileLatestVersion` is there so a console can offer to move a group that is behind.

Three things are kept apart. A **requirement** is what a document obliges its readers to do, quoted with the article that obliges it. A **suggestion** is a figure a document proposes and leaves editable. And a target the document names without quantifying carries no number at all, because nothing here invents one: the operator is asked instead.

#### `finance` — 전자금융감독규정 (금융위원회고시 제2026-56호, 시행 2026. 12. 17.)

`severity: requirement`. Its tiers are which recovery time limit applies, and `tier` is required.

| Tier | RTO | RPO | Source |
|---|---|---|---|
| `core` — core business function | 3시간 이내 (180 min, also the figure a form fills in) | none; the regulation sets no figure | 제23조제9항 |
| `insurance-core` — core business function of an insurance company | 24시간 이내 (1440 min) | none | 제23조제9항 |
| `other` — other business | no figure; 업무별 복구목표시간 is obliged all the same | none | 제23조제9항 |

Obligations that are not numbers, each shown beside a group that follows this profile and **checked by nothing in this phase**:

| Code | What it obliges | Source |
|---|---|---|
| `failover-drill` | switch over to the recovery centre for real at least once a year | 제23조제10항 |
| `emergency-drill` | run an emergency response drill once a year and report the result to the Financial Services Commission | 제24조제1항 |
| `remote-backup` | back up important data regularly by its importance, keep it at a remote safe place, and record what was backed up | 제13조제1항제6호 |
| `backup-verification` | verify the main backed-up data regularly | 제13조제1항제7호 |
| `recovery-centre` | run a recovery centre of adequate size and staffing, a distance away from the main centre | 제23조제8항 |

**The regulation names no recovery point objective anywhere.** Every finance tier says so and cites no article for it, and a group with no RPO is asked for one as a suggestion rather than told it breached something. Claiming otherwise would be inventing an obligation.

#### `general` — 행정기관 및 공공기관 정보시스템 안정성 고시 (행정안전부고시 제2026-23호, 시행 2026. 4. 13.)

`severity: suggestion`. The profile is named **General recommended values (행정안전부고시)** rather than after the 고시 alone, because private companies use it too and the figures in it are recommended values taken from that 고시 rather than an obligation on whoever chooses the profile. 별표 10's grades, proposed and freely editable. Each target is filled in with **the tightest number its source names**, because the annex asks its readers to shorten recovery as far as they can, and carries the whole range beside it as the annex writes it.

| Tier | RTO (filled in / range / as written) | RPO | Build (별표 10's 구축 방식) |
|---|---|---|---|
| `a1` | 60 min / up to 60 / 실시간~1시간 內 | 0 / up to 0 / 0(실시간) | Active-Active, or Active-Standby where it still meets the grade |
| `a2` | 180 min / 180–720 / 3~12시간 內 | none / 수 분 | Active-Standby |
| `a3` | 1440 min / 1440–7200 / 1~5일 內 | none / 수 분 | 스토리지 DR |
| `a4` | 30240 min / up to 30240 / 3주 內 | 1440 min / 1440–10080 / 1~7일 | 원격지 소산 |

**A2 and A3 say 수 분 and name no number**, so their RPO carries none and the operator enters one. 별표 11's backup policy rides the profile as `backups`, shown beside a group and checked by nothing here:

| Data | Method | Every | Keep |
|---|---|---|---|
| OS data | full | quarterly | half a year |
| Database data | full / incremental | weekly / daily | 4 weeks |
| File data | full / incremental | weekly / daily | 4 weeks |
| Virtual machine image | image | weekly | 4 weeks |
| Container image and settings | image | daily or on change | 4 weeks |
| Cloud management server | full | daily | 4 weeks |

`keepDays` beside each row (28, or 180 for half a year) is **this product's reading of the annex's words in days**, offered so a form can fill a source's retention in; the annex itself gives 분기, 반기 and 4주 and no day counts.

Obligations that are not numbers, each shown beside a group that follows this profile and **checked by nothing in this phase**:

| Code | What it obliges | Source |
|---|---|---|
| `backup-policy` | set a backup policy to 별표 11: what is backed up, how, how often, how long it is kept, and the recovery point objective | 제19조제1항·제2항 |
| `backup-verification` | confirm each backup actually succeeded, and keep the record of that confirmation for a period | 제19조제4항 |
| `remote-vaulting` | periodically vault backup data to a remote store the same disaster would not reach, online or offline | 제19조제5항 |
| `recovery-drill` | drill every year, by the system's grade: a real cutover for A1 and A2, a tabletop for A3 with a simulation at least every three years, and for A4 a tabletop that includes restoring the remotely vaulted data | 제20조 |
| `backup-window` | keep a backup run inside the window the annex allows: 12 hours on a weekday and 60 hours at a weekend | 별표 11 |

#### `custom` — the customer's own continuity policy

`severity: none`, no tiers and no figures. `tier` is whatever the customer calls their grades, up to 64 characters, and **nothing is proposed and nothing is reported**: this product does not grade a policy it was not given.

### What a group does not meet

`findings` are derived on every read and never stored, so there is one place that decides whether a target meets a standard. **A finding never blocks a save.** An operator recording what they have today is how a gap becomes visible, and refusing the record would only keep the gap off the screen.

| `code` | When | `severity` |
|---|---|---|
| `rto_required` | no `rtoMinutes`, where the document obliges a target time or the tier proposes one | the profile's, as below |
| `rto_over_limit` | `rtoMinutes` above the tier's range; `limitMinutes` is the figure | the profile's |
| `rpo_required` | no `rpoMinutes` | see below |
| `rpo_over_limit` | `rpoMinutes` above the tier's range; `limitMinutes` is the figure | the profile's |
| `recovery_site_required` | no `recoverySiteId`, where the document obliges a recovery centre | the profile's |
| `core_tier_mismatch` | `coreBusinessFunction` and the tier disagree about whether this is a core business function | the profile's |
| `tier_required` | no `tier` on a profile that has them, so nothing says which figures the group was written against | the profile's |

Each finding carries `source` — the `document` and, where there is one, the `article` — and a `message` written for whoever reads the API. **A finding is a requirement only where the figure it is about is written in an article.** Where a document is silent on a figure, the finding asks the operator for one at `suggestion` and says the silence is the document's; it never quotes an obligation that does not exist. A console builds its own sentence from the code and the figures, because a sentence with a number in it cannot be translated whole.

### Deleting a site or a node a group uses

**Refused, naming the group.** `DELETE /api/v1/sites/{id}` answers `409 in_protection_group` for a site a group runs in or recovers to; `DELETE /api/v1/agents/{id}` and `DELETE /api/v1/resources/{id}` answer the same for a node a group holds as a member or names in a protection source. The check runs under the same lock that would have carried the delete out, so a group written in between cannot slip past it, and nothing is touched.

The alternative — deleting anyway and marking the group — was not taken. A group is the record of what a recovery would do, and a member or a site disappearing out of one changes what it says without anybody deciding to. Refusing leaves the operator one step to take, taking it out of the group, and that step is audited.

### Refusals

| Refusal | Why |
|---|---|
| `400 fields_required` | no name, no `primarySiteId`, no `profileId`, no `owner`, or no `tier` on a profile that has tiers |
| `400 site_not_found`, `400 invalid_recovery_site` | a site id the fleet does not have, or a recovery site that is the primary one |
| `400 invalid_profile`, `400 invalid_tier` | a profile this server does not define, a version of one it does not define, or a tier the profile does not have |
| `400 invalid_owner`, `400 invalid_declarer` | a kind that is not `user` or `team`, an account the fleet does not have, or the same declarer twice |
| `400 invalid_target` | a target outside 0 to 525600 minutes |
| `400 invalid_description`, `400 invalid_tags` | a description over 1000 characters or more than 32 tags |
| `400 invalid_members`, `400 too_many_members` | a service name a host would not report, one listed twice, a start order outside 1 to 9999, or more than 500 services |
| `400 invalid_source`, `400 too_many_sources` | an unknown kind, no name, a source covering neither a path nor a database, a path that is not absolute, a retention over 3650 days, or more than 64 sources |
| `400 node_not_found` | a node id the fleet does not have, or one that is not a node or hypervisor and so runs no services |
| `403 access_denied` | the group's tags are outside the caller's scope, or a node the write names, adds or releases is |
| `403 declare_authority_required` | the write changes `declarers` and the caller does not hold `protection-groups:declare-authority`. It is also the refusal for [adding yourself](#who-may-declare-a-disaster) |
| `409 service_in_other_group` | another group holds that service; the message names that group, the service and the node by name |
| `409 traffic_switch_in_flight` | on `DELETE`, an attempt to move this group's traffic is still open; settle it with `observe` first |
| `409 protection_group_changed` | the group changed since it was read: its record, its sources or its services; read it again and retry |

### Audit

Every change writes its own audit event, `protection-group`, beside the request's own: the request event says a `PUT` succeeded, and this one says what the group committed to and what changed, field by field with old and new values, as a rule change does. **What a group commits to is what the customer is examined on.** Its metadata carries `groupId`, `group` (the name), `change` (`created`, `updated` or `deleted`) and `fields`, with the members as `node|service@order`.

## Recovery evidence

Before a failover someone has to answer one question: if this service fails now, can it be recovered, and to what point in time? The agent reads that off each node — the state of PostgreSQL replication and of the backups that have been taken — and posts it here. **It is facts and never a verdict.** Nothing on these routes says whether a node is protected well enough; that is a judgement, and a judgement needs to know how long the node has been the way it is, which is what `since` is for.

### Reporting protection

`POST /api/v1/agents/{id}/protection` takes one node's reading. It is an agent route and carries the agent's bearer credential, as the metrics and log routes do; it is audited as telemetry, which is to say only when it fails.

```json
{"nodeId": "node-r1n10", "report": {"schema": 1, "observedAt": "2026-12-29T05:27:03Z",
  "declaration": {"path": "/etc/kloudview/protection.json", "state": "read", "digest": "d41d8c", "sources": 2},
  "databases": [{"name": "main", "source": "/var/run/postgresql:5432", "observedAt": "...", "durationMs": 12,
    "state": "read", "engine": "postgresql", "cluster": {"role": "primary", "systemIdentifier": "7311...", "timelineId": 1,
      "version": "16.2", "serverVersionNum": 160002, "databaseName": "postgres",
      "primary": {"currentLsn": "0/3000000",
        "standbys": [{"applicationName": "r1n11", "clientAddress": "192.0.2.11", "state": "streaming", "syncState": "async"}],
        "slots": [{"name": "r1n11", "type": "physical", "active": true, "walStatus": "reserved"}],
        "archive": {"mode": "on", "archivedCount": 42, "failedCount": 0}}}}],
  "backups": [{"name": "main", "source": "/etc/pgbackrest/pgbackrest.conf", "observedAt": "...", "state": "read",
    "tool": "pgbackrest", "repository": "repo1",
    "copies": [{"id": "20261228-010000F", "type": "full", "finishedAt": "2026-12-28T01:10:00Z",
      "covers": {"database": "main"}, "location": {"site": "seoul-idc", "medium": "nfs"}}]}]}}
```

`engine` is which database answered: `postgresql`, `mysql` or `mariadb`. **Absent means `postgresql`**, because every report written before this product read more than one engine carries no engine at all, and nothing that reads a position, a log or a durability setting may read an absent engine as anything else. A MySQL or MariaDB reading carries the same `cluster` with that engine's own fields in place of PostgreSQL's — `primary.binaryLog`, `primary.semiSync`, `primary.gtid` and `primary.standbysReason` instead of `primary.archive` and `primary.currentLsn`, and `standby.applier` beside `standby.upstream`:

```json
{"name": "ledger", "source": "/var/run/mysqld/mysqld.sock", "state": "read", "engine": "mysql",
 "cluster": {"role": "standby", "systemIdentifier": "6eb70b4f-...", "version": "8.4.13",
   "distribution": "MySQL Community Server - GPL", "dataDirectory": "/var/lib/mysql",
   "readOnly": true, "superReadOnly": true,
   "standby": {"pendingReplayBytes": 0, "replayPaused": false,
     "upstream": {"configured": true, "connected": true, "status": "Yes",
       "senderHost": "192.0.2.10", "senderPort": 3306},
     "applier": {"sourceIdentifier": "68531c40-...", "ioThread": "Yes", "sqlThread": "Yes",
       "readFile": "binlog.000012", "readPosition": 84213,
       "appliedFile": "binlog.000012", "appliedPosition": 84213,
       "received": {"known": true, "set": "68531c40-...:1-4096", "transactions": 4096},
       "applied": {"known": true, "mode": "ON", "set": "68531c40-...:1-4096", "transactions": 4096},
       "pendingTransactions": 0, "secondsBehind": 0, "delaySeconds": 0, "autoPosition": true}}}}
```

An XtraBackup or mariabackup copy carries its own metadata under `copies[].xtrabackup`, and no other tool sets it:

```json
{"name": "card-switch", "tool": "xtrabackup", "state": "read",
  "copies": [{"id": "2026-12-29_02-00-00", "type": "full-prepared",
    "startedAt": "2026-12-29T02:00:00Z", "finishedAt": "2026-12-29T02:41:12Z",
    "covers": {"database": "switch"}, "location": {"site": "seoul-idc", "medium": "disk"},
    "xtrabackup": {"prepared": true, "fromLsn": 0, "toLsn": 48217334,
      "binlogFile": "binlog.000037", "binlogPosition": 4412,
      "compressed": false, "encrypted": false, "partial": false,
      "format": "file", "toolName": "xtrabackup", "serverVersion": "8.4.13"}}]}
```

`prepared` is the field to read first and the reason this evidence exists: a copy that is complete and not prepared will not start, and on disk it is the same size, shape and files as one that would. It is `null`, never `false`, for a `backup_type` from a release the agent was not written against. Where it is `false` or absent the copy's recovery point is read as the moment it **began** rather than the moment it finished — see [Readiness verdicts](dr-readiness.md#a-copy-is-placed-where-it-is-certain-not-where-it-stopped). `fromLsn` of `0` is a figure and not an absence: it is what a full backup starts from.

Three fields in the cluster reading are worth reading twice. `applier.secondsBehind` is `Seconds_Behind_Source` exactly as the server gives it, and `null` for `NULL`, which is a different answer from `0`; what it can and cannot prove is in [Recovery evidence](dr-protection.md#reading-a-mysql-or-mariadb-replicas-position) and no verdict is placed from it alone. `primary.standbysReason` says why `primary.standbys` is not what the server would say — on these engines the statement that names each replica needs a privilege this product refuses to ask for — so an empty list **beside a reason** means nobody told us and an empty list **with no reason** means this server has no replicas. `cluster.membership` says the server is in a Group Replication group or a Galera cluster, and a member of either is replicated whether or not it has a replica thread.

The answer is `202` with `{"accepted": true, "signature": "...", "since": "..."}`. Every closed vocabulary in the report — declaration and observation states, unreadable reasons, cluster roles, backup tools, result file states — and every cap on it is listed in `docs/contracts/agent-server.json`, and both sides test against that file.

**A report is kept whole or refused whole.** Every refusal is `400 invalid_request` with a message naming the field, because a partly accepted report is evidence with a hole in it that nothing names, and a verdict read off it would be about a node that does not exist. A report is refused for an unknown field, a `schema` this server does not read, no `observedAt`, a value outside any of the vocabularies, more sources than the caps allow, a database that was read and carries no cluster or was not read and carries one, or a body over 512 KB. The route's own body limit is that cap rather than the usual 1 MB.

| Refusal | Why |
|---|---|
| `400 invalid_request` | the body or the report is not one this server reads; the message names the field |
| `401 agent_authentication_failed` | no valid agent credential |
| `403 resource_ownership_mismatch` | another agent manages that node, so this agent never read it |
| `404 resource_not_found` | the node is not registered |
| `502 protection_not_saved` | the evidence could not be stored |

**A delayed report never rolls the evidence backwards.** Agents retry, so a report can arrive after a newer one has landed. One whose `observedAt` is older than the stored reading is accepted and leaves the stored evidence alone, and the `signature` and `since` in the answer are the ones the server holds rather than the ones just sent — so an agent that retries learns what the server has rather than overwriting it.

### Reading protection

`GET /api/v1/protection` is the latest reading of every node the caller may see, with `resources:read` and filtered per node. `?nodeId=` narrows it to one node, which is `404 not_found` if the fleet does not have it and `403 access_denied` if the caller's scope does not admit it. There is one read route and no second one for the change history: `since` already answers the question an operator asks of it, and whatever turns this evidence into a verdict reads the history from the database.

```json
{"items": [
  {"nodeId": "node-r1n10", "agentId": "agent-r1n10", "status": "ok",
   "observedAt": "2026-12-29T05:27:03Z", "receivedAt": "2026-12-29T05:27:04Z",
   "signature": "9f79e6e1ad689432244ba3c44f8dfb88", "since": "2026-12-27T21:00:00Z", "report": {"...": "as sent"}},
  {"nodeId": "node-r1n11", "agentId": "agent-r1n11", "status": "awaiting-report"},
  {"nodeId": "node-r1n12", "agentId": "agent-r1n12", "status": "not-reported"}]}
```

`status` is what the server can say about a node, in one word, because "does an empty answer mean this node is unprotected" has one answer and the server is the one that knows it:

| `status` | What it means |
|---|---|
| `ok` | the server holds a reading. Only here are `observedAt`, `receivedAt`, `signature`, `since` and `report` present |
| `not-reported` | **the node's agent does not read protection at all**: one older than this, or one the `protection` capability was not turned on for. Its node is not a node with nothing to protect, it is a node nobody asked |
| `awaiting-report` | an agent that reads protection and has sent nothing yet: enrolled a moment ago, or failing to report |

An agent counts as reading protection when it advertises the `protection` capability, the way service discovery is read off the `services` one. Only a `node` or `hypervisor` with an agent is listed: every process, container and VM an inventory materializes carries its node's agent id, so listing them would repeat one node's evidence under each of its processes.

**`since` is the heart of it.** `signature` is a digest of the part of a reading that a person would call a change: which side of replication a cluster is on, whether its upstream is connected, whether archiving is on and whether it is failing, which standbys and slots exist and in what state, whether each source could be read and why not, and which copy is newest. It deliberately leaves out everything that moves on its own — LSNs, byte counts, lag, archived counts, copy sizes, every timestamp. `since` is when the current signature was first seen, so a node streaming cleanly for three days reads `since` three days ago rather than `since` the last report. The history behind it holds one row per time a node's signature moved, at most 100 per node, newest kept; `observedAt` is when the agent took the reading and `receivedAt` when the server got it, so a clock that disagrees is visible rather than hidden.

## What a host's actuator allows

Knowing that a node has an actuator says nothing about what it will do. The actuator does
only what a root-owned file on the host already names, so a plan whose first privileged
step is a promote of a cluster the file does not name is a plan that is refused on the
night — the one time an operator can do nothing about it. These two routes exist so the
refusal arrives weeks early instead.

The declaration itself never leaves the host, and neither the server nor the agent can read
it: see [the actuator](actuator.md). What arrives is the declared **names**, the verbs each
unit allows, which of the two holds a fence of it would get, whether a unit cannot be held
at all with the reason and the remedy, and the file's SHA-256 as a 16-digit prefix. Never a
path, a port, a system identifier or an address, so a reader of this cannot rebuild the
file from it.

### Reporting a declaration

`POST /api/v1/agents/{id}/actuator-declaration` is the agent's report, with
`{"nodeId": "...", "declaration": {...}}` and agent authentication, shaped like the
protection report. The declaration carries `state`, `reason`, `digest`, `services`,
`clusters`, `addresses`, `drills` and `observedAt`, and nothing else: the reader refuses an
unknown field, so one extra key makes every report of every agent a `400` and leaves the
host's declaration permanently unreported. `docs/contracts/agent-server.json` holds that
field list as `actuatorDeclarationFields` and both sides test themselves against it -- the
agent that it sends exactly these, the server that a body of exactly these decodes. `nodeId`
and `receivedAt` are the server's: it takes the node from the request and the arrival from
its own clock, whatever the body said. An agent may report only for the node it manages: `403
resource_ownership_mismatch` otherwise, because an agent that could write another node's
row could tell the fleet that host allows a fence of anything. A declaration that fails any
check is refused whole with `400 invalid_request`, because a half-accepted one would say a
host allows some of what it allows and nothing would name which half.

The agent asks its actuator every 30 minutes. The interval is longer than the actuator's
own fifteen-minute idle exit on purpose: the helper comes up, answers, and goes back to
sleep rather than being held open by the poll. An operator who has just written the file
reads `actuator check` on the host for the answer now.

### Reading a declaration

`GET /api/v1/actuator-declarations` is the latest declaration of every node the caller may
see, with `resources:read` and filtered per node; `?nodeId=` narrows it to one. The answer
carries `declarationPath` once, because every remedy read off it ends in editing that file.

```json
{"declarationPath": "/etc/kloudview/actions.json",
 "items": [
  {"nodeId": "node-r1n10", "agentId": "agent-r1n10", "status": "ok", "state": "read",
   "digest": "9b1d4e2f7a0c8351", "observedAt": "2026-12-29T05:27:03Z", "receivedAt": "2026-12-29T05:27:04Z",
   "declaration": {"state": "read", "digest": "9b1d4e2f7a0c8351",
     "services": [{"unit": "ledger-db.service", "verbs": ["restart", "fence"], "hold": "mask"},
                  {"unit": "api.service", "verbs": ["fence"], "cannotHold": true,
                   "reason": "systemd does not know this unit",
                   "remedy": "install the unit on this host, or take it out of the declaration"}],
     "clusters": ["pg-main"], "addresses": ["pg-vip"], "drills": ["nightly-ledger"]}},
  {"nodeId": "node-r1n11", "agentId": "agent-r1n11", "status": "awaiting-report"},
  {"nodeId": "node-r1n12", "agentId": "agent-r1n12", "status": "not-reported"}]}
```

**Unknown is not "no"**, the same rule the allow list is read under. A host nobody has heard
from must never read as a host that allows nothing: the first is a helper to install or
update, the second a file to write, and an operator sent to the wrong one of those rewrites
a declaration that was already right.

| `status` | What it means |
|---|---|
| `ok` | the server holds the host's own answer. Only here are `state`, `digest`, `observedAt`, `receivedAt` and `declaration` present, and only here does an absent unit mean this host will refuse it |
| `not-reported` | **the node has no privileged helper at all**: an agent older than this, or one on a host the actuator was never installed on. Nothing on that host can say what it allows |
| `awaiting-report` | an agent with a helper to ask that has sent nothing yet: enrolled a moment ago, failing to report, or holding an actuator too old to answer the question, which refuses the read by name. Still nobody has said |

A host that genuinely allows nothing is `status: "ok"` with a `state` that is not `read`,
which is the one way to say "this host was asked and it allows nothing". `state` is the
actuator's own word for how the read ended — `read`, `missing`, `unsafe-permissions`,
`malformed` or `too-large` — so a reader of this and a reader of `actuator check` on the
host see the same answer. `reason` is the one sentence per state and never the loader's own,
which quotes the file.

Only a `node` or `hypervisor` with an agent is listed, for the reason the protection read
lists only those.

## Recovery readiness

The [recovery evidence](#recovery-evidence) above is facts. This is the judgement made from them: for each protection group, **if this fails now, can we recover it, and within the target?** Every verdict carries the evidence it was read from, the document that obliges it — or the statement that nothing does — and the next step. The server judges; these routes report what it judged and why.

**These five verdicts and their order are KloudView's own rules, not an official standard.** The citations say what a published document obliges; the verdict beside them is this product's judgement about the evidence. [DR readiness](dr-readiness.md) is the whole rule table, read next to the Go table that decides it, with the constants and what is not checked yet.

| Endpoint | Permission | What it does |
| --- | --- | --- |
| `GET /api/v1/dr-readiness` | `protection-groups:read` | Every group the reader may read, with its current verdict and everything it was read from. |
| `GET /api/v1/dr-readiness/{groupId}` | `protection-groups:read` | One group, the same body as a list entry. |
| `GET /api/v1/dr-sheets` | `protection-groups:read` | The days snapshotted, newest first. `limit` defaults to 30 and is capped at 180. |
| `GET /api/v1/dr-sheets/{date}` | `protection-groups:read` | One day, frozen. `format=csv` downloads the spreadsheet. |
| `POST /api/v1/dr-sheets` | `dr-sheets:create` | Takes today's snapshot. Body `{"date": "2026-12-29"}`; without a date, today. |
| `POST /api/v1/dr-sheets/{date}/confirm` | `dr-sheets:confirm` | The person on duty signs the day off. Body `{"generatedAt": "...", "note": "..."}`; the note is at most 1000 characters and `generatedAt` is required. |
| `GET /api/v1/dr-drills` | `protection-groups:read` | One group's restore drills, newest first. `groupId` is required. |
| `GET /api/v1/dr-drills/{id}/report` | `protection-groups:read` | The report of one restore drill. |
| `GET /api/v1/protection-groups/{id}/readiness-report` | `protection-groups:read` | The report of one group over a period, `from` and `to` as calendar days. |
| `POST /api/v1/agents/{id}/drills` | agent credential | A host files the record of one restore drill. |

`dr-sheets` is its own permission resource, as `judgement-sheets` is, so taking and signing a day off can be granted to the person on duty alone. Reading a verdict or a day needs only `protection-groups:read`; holding everything on `resources`, or on `sites`, grants none of these.

Every group is judged again on a one-minute pass, and a new protection report marks its nodes' groups for the next tick rather than judging inline, so an agent's `POST` never waits on a verdict. A verdict change raises or resolves one alert per group, severity `critical` for `not-recoverable` and `unknown` and `warning` for `misses-target` and `needs-work`. Such an alert carries the group id as its `unit` and **no `resourceId`**, because a protection group is not a resource: an id there would give an operator a link that opens nothing and a Silence button that covers nothing.

### Scope: a partial reader is never shown a better verdict

**A reader who cannot see every member or source is shown the group's real verdict.** The group verdict, every event verdict and every item verdict are the stored ones, computed over the whole group. Only the *findings* are filtered: a finding about a node outside the reader's scope is removed whole, counted in `hiddenFindings`, and `fullyVisible` is `false`. Nothing about a hidden node — not its name, not its id, not its paths — reaches such a reader, and the console tells them in words that part of the reason is outside their scope.

The alternative, showing the verdict of the part a reader happens to be allowed to see, would be a false ready, which is the worst thing this product can do. **A partial reader is never shown a better verdict than the real one.** They are shown the real one with less of the reason.

A finding is hidden on the node ids in its `evidence` and never on its prose. Every finding that names a node in its `subject` or its `reason` carries that node's id in its evidence, which the engine guarantees and a test holds it to, so one piece of evidence naming a hidden node hides the whole finding: keeping it with that node's evidence taken out would leave the node's name in the sentence. Which groups a reader may read at all is decided by the group's own tags, exactly as the protection group list decides it.

### Reading a group's verdict

```json
{"items": [{
  "groupId": "pg-1767000000000000000", "groupName": "Core banking",
  "verdict": "not-recoverable",
  "evaluatedAt": "2026-12-29T05:28:00Z", "since": "2026-12-27T21:00:00Z",
  "fullyVisible": false, "hiddenFindings": 2,
  "events": [
    {"event": "server-failure", "verdict": "needs-work", "items": [
      {"item": "coverage", "verdict": "ready", "findings": []},
      {"item": "freshness", "verdict": "ready", "findings": []},
      {"item": "integrity", "verdict": "ready", "findings": []},
      {"item": "location", "verdict": "ready", "findings": []},
      {"item": "restore-test", "verdict": "unknown", "findings": [
        {"code": "restore-test.not-recorded", "event": "server-failure", "item": "restore-test",
         "verdict": "unknown", "subject": "Core banking",
         "reason": "nothing records a restore drill of Core banking, so no copy of it has been read back",
         "nextStep": "Run a restore drill of this group and record it. ...",
         "basis": [{"productRule": true}, {"document": "NIST SP 800-53 Rev. 5", "article": "CP-9(1)"},
                   {"document": "NIST SP 800-209", "article": "RA-SS-R5"}],
         "evidence": [{"kind": "none", "name": "Core banking",
                       "detail": "no restore drill of this group has been recorded"}],
         "since": "2026-12-27T21:00:00Z"}]}]},
    {"event": "data-damage", "verdict": "not-recoverable", "items": ["..."]},
    {"event": "site-disaster", "verdict": "unknown", "items": ["..."]}],
  "notChecked": [{"code": "unchecked.encryption-keys",
                  "text": "Whether the key a copy was encrypted with still exists and is held somewhere the disaster would not take is not read yet.",
                  "basis": [{"document": "NIST SP 800-209", "article": "RA-SS-R1"},
                            {"document": "NIST SP 800-209", "article": "RA-SS-R2"}]}],
  "status": "evaluated"}]}
```

`status` is `evaluated`, or `awaiting-evaluation` for a group the judging pass has not reached yet. Such a group carries `verdict: "unknown"` with no events, no `evaluatedAt` and no `since`: **an unjudged group is never shown as ready**, and the times are absent rather than zero because a zero time reads on a screen as a judgement made in the year one.

The three events are always all three, in the order `server-failure`, `data-damage`, `site-disaster`, and each carries its own items in the order the console shows them. `data-damage` has no `location` item: a copy on the same server still undoes a deletion. An item with no findings is `ready`, because the questions are asked of the evidence and nothing to report is the evidence answering; an item whose question could not be asked at all is `unknown`.

`figures` on a finding are the numbers its sentence names, by name (`rpoMinutes`, `ageMinutes`, `sizeBytes`, `earlierSizeBytes`, `limitMinutes`), because a sentence with a number in it cannot be translated whole: `reason` is the API's own sentence and a console builds its own from `code` and `figures`. `evidence[].kind` is one of `protection-report`, `backup-copy`, `replica`, `archive`, `declaration`, `service`, `group`, `agent`, `drill`, `failover` and `none`; `none` is a finding read from the absence of something, so a reader is never shown an empty evidence list and left wondering whether it was dropped.

`since` on the group is when its current signature was first seen, as a node's `since` is on the protection routes: the signature is a digest of the group verdict, each event's verdict and each finding's code and subject, and leaves out every timestamp, figure and piece of evidence. A group that has been `needs-work` for a week reads `since` a week ago rather than `since` the last pass. Each finding carries its own `since` on the same basis. At most 100 verdict changes are kept per group.

**A basis with no document is this product's own rule and says so: `{"productRule": true}`.** It is not an empty object and it is not a document named `product-rule`. A client reading `{}` cannot tell a product rule from a field that failed to encode, and `document` is left out rather than filled with a word of this product's own because every client that shows a document shows it verbatim as the standard's own name. A product rule is `{"productRule": true}` with no other field; a cited one is `{"document": "...", "article": "..."}` with no `productRule`. The Korean articles are filtered by profile: 전자금융감독규정 is cited only to a group on the `finance` profile and 행정안전부고시 only to one on `general`, because each binds its own readers and nobody else. NIST citations and product rules are shown to every group.

`notChecked` is the four questions this product cannot answer yet. Every group carries all of them and **none is ever counted as passed**: a check nobody runs that reads as a pass is the one thing this product must never do. There were five; `unchecked.failover-path` is now two items that are read, below.

`due` is every obligation that falls due again and when, which on this page is the yearly switchover drill: `{"code", "every", "text", "lastAt", "dueAt", "daysLeft", "overdue", "basis"}`. It is on the verdict rather than inside a finding because a group that is `ready` still has to know when its next drill is, and it is present only for a group a document asks this of -- every group on the `finance` profile (전자금융감독규정 제23조제10항) and an A1 or A2 group on `general` (행정안전부고시 제20조제1항제1호). A group that has never been switched over carries `overdue: true` with no `lastAt` and no `dueAt`: there is nothing to count a year from, and an invented date is a date nobody agreed to.

### Whether a group can be switched over, and whether it ever has been

Two items beside `restore-test`, on the `server-failure` and `site-disaster` events only: `failover-path` is whether a switchover of this group could run at all, read from its own failover plan's gaps, and `failover-test` is what its recorded switches came to. `data-damage` is judged on neither, for the same reason it has no `location` item: a deleted row replicates to the standby within the second, so switching over reaches the same deletion at the other site.

`failover-path` is read on a slower round than the rest of the page -- an hour -- because building a group's plan reads the hosts' actuator declarations, their controllers, the group's traffic settings and every service check in the fleet. A group added since the last round reads `failover-path.not-read`, which is `unknown`. To see a gap close now, read the group's own failover plan, which builds it on request.

`failover-test` reads real failovers as well as drills: 제23조제10항 asks for a 재해복구전환훈련, and a bank that really switched to its recovery centre has shown the same thing. `due` counts drills only. Every rule and its verdict is in [the readiness page](dr-readiness.md#whether-a-switchover-could-run).

### Restore drills

A restore drill is one backup of one group read back on a host: restored into a
dedicated directory, started, checked, measured and removed, with the record
kept. It is the evidence the `restore-test` item reads, and the only evidence
in this product that is about the data coming back rather than about what a
backup tool said of its own files.

**A restore drill is not a recovery switchover drill.** Nothing is failed over,
no address moves, no service is served from the recovery site and nobody is
rehearsed, so it does not satisfy 전자금융감독규정 제23조제10항 or 제24조제1항,
nor 행정안전부고시 제20조. Every answer from both routes carries that sentence
in `note` and `noteKorean`, because a client that shows a passed
drill without it would be telling a bank an obligation is met when it is not.

```
POST /api/v1/agents/{id}/drills
{"nodeId": "r1n10", "groupId": "group-core-banking", "record": { ... }}
```

An agent route, carrying the agent's own credential, audited as telemetry. The
record is the actuator's own, forwarded unchanged. The server refuses it unless
the node is one this agent manages, the group is registered, and **the node is
a member or a source of that group** — without that last check an agent could
file a passing drill against any group on the server, which is the one lie that
would turn a group green.

Four things the server decides rather than the host:

- `nodeName`, `siteId` and `siteName`, from the fleet.
- `onRecoverySite`, by comparing the node's site with the group's recovery
  site. A host does not know what it is a recovery site for, and one that
  decided this for itself could claim a drill proved something it did not.
- `receivedAt` and the record's `id`.
- `passed`, which is **computed every time it is read**: the drill's status is
  `passed`, the clean-up proved the data was removed, and every check passed. A
  host that set `status` to `passed` while a check said otherwise, or that left
  what it restored on the disk, is not believed.

It answers `202` with `{"accepted": true, "id": "...", "passed": false, "note": "..."}`.
It answers `400` for a record that is not one: an unknown `status` or `cleanup`,
a finish before the start, negative seconds or bytes, a check with no name, **a
check with no `detail` saying what it proves**, or a record dated more than five
minutes in the future.

```
GET /api/v1/dr-drills?groupId=group-core-banking
```

```json
{"items": [{"passed": true, "drill": {
   "id": "...", "groupId": "group-core-banking",
   "nodeId": "r1n10", "nodeName": "r1n10", "siteId": "busan", "siteName": "Busan",
   "onRecoverySite": true,
   "drill": "ledger-restore", "tool": "pgbackrest", "source": "ledger",
   "copy": "20261229-120000F",
   "requestedBy": "sujin", "approvedBy": "minho",
   "runId": "...", "stepId": "...",
   "startedAt": "2026-12-29T01:00:00Z", "finishedAt": "2026-12-29T01:12:16Z",
   "status": "passed", "stage": "done", "reason": "",
   "seconds": {"prepare": 0.4, "restore": 600, "recover": 120, "checks": 10,
               "cleanup": 5, "total": 736},
   "dataBytes": 26879201,
   "systemIdentifier": "7312345678901234567", "serverVersion": "17.2",
   "pointLsn": "0/3000158", "pointAt": "2026-12-29T00:58:00Z",
   "checks": [{"check": "answers-a-query", "target": "postgres", "passed": true,
               "detail": "the restored cluster answered a query against postgres; that the catalogue and the write-ahead log agree, not that every table in it is sound"}],
   "disabled": ["archive_mode=off", "listen_addresses=(empty)"],
   "cleanup": "removed",
   "cleanupProof": "the drill directory was read back and holds nothing",
   "receivedAt": "2026-12-29T01:12:20Z"}}],
 "note": "A restore drill reads one backup back on a host and measures it ... It is not a recovery switchover drill ...",
 "noteKorean": "복구 시험은 ... 재해복구전환훈련이 아닙니다 ..."}
```

`groupId` is required; the route is per group because that is the only question
anybody asks of it. Drills on nodes outside the reader's scope are left out, as
every other node-scoped answer here is filtered. At most 50 drills are kept per
group.

`seconds` is per stage and the host measures each itself, so `total` is not
necessarily the sum. The readiness engine compares **`restore` plus `recover`**
with the group's `rtoMinutes` and says so in the finding's own words: a drill
measures a restore, not a whole recovery.

`pointLsn` and `pointAt` are read out of the restored database while it was
still in recovery, not computed from the backup's metadata. `pointAt` is absent
where the write-ahead log the copy carries held no commit to take a time from,
which is a real and common case on a quiet database and fires
`restore-test.point-not-measured` rather than being guessed at.

`disabled` is what was switched off for this drill: the settings the restored
cluster read back as, so a reader can see what was turned off rather than trust
that it was, and whether the host took a core limit — a drill forbids core
dumps for itself and its children, because a crash handler would write a report
of a restored database's memory outside the drill directory. `cleanupProof` is how the host
knows the data is gone: the units it stopped and read back, the directory it
read, and `/proc` for anything still running out of it.

### Reports to hand over

Two documents are read from records this server already keeps: the report of one drill, and the readiness report of one group over a period. Neither writes anything. A failover drill's report is its [failover record](#the-record). The other two are here. **Every one of these routes is audited like an export**, with the query, so who took which report is on the record. The console builds the printable file from the same answer and asks with `file=ko` or `file=en`, so the audit entry says a file was taken and in which language; the server reads nothing from that parameter.

A report does not show that a law or a regulation is met, and it does not replace the firm's own report to its authority. The file says so on its first page.

**`target`** is on all three. It holds the group's own `rtoMinutes` and `rpoMinutes`, its profile and tier, and in `rto` and `rpo` what the published document says for that tier. `frozen: true` means these are the figures as they stood when the record was written: a run keeps them from the moment it is created, a restore drill from its first report, and a daily sheet from the verdict it froze. `frozen: false` is a record from before that copy was kept, and the figures are the group's current ones.

**`GET /api/v1/dr-drills/{id}/report`** adds to the drill record:

| Field | What it is |
| --- | --- |
| `restoreSeconds`, `recoverTimed` | the restore and the database recovery after it. Absent where no restore that worked was timed: the time a failed restore took is not a recovery time |
| `overRto`, `overCeiling` | whether the restore alone is already past the group's target and the published figure. `false` does not mean a whole recovery would be inside either |
| `pointBehindSeconds` | from the moment the copy reached back to, up to the start of the drill. `0` is a measured nought. Where it is absent, `lossUnmeasured` says why: `no-moment`, `clock-ahead` or `not-restored` |
| `parts`, `notRehearsed` | what this drill rehearsed, each `done`, `attested`, `failed`, `unknown`, `not-run` or `not-included`, and what no drill recorded here can show. `unknown` was sent and never answered |
| `nextDue` | when the next one falls due, counted from the drills up to this one |

**`GET /api/v1/protection-groups/{id}/readiness-report`** takes `from` and `to` in the site's zone. Without them it covers the thirty days up to today. It refuses a period over 366 days, one that ends after today, and one that runs backwards with `400 invalid_period`. Where any record it needs cannot be read the answer is `502 report_unreadable` and never a report with a part left out.

| Field | What it is |
| --- | --- |
| `closed`, `asOf` | whether the period is over, and the moment everything is read as of. A closed period is read as of its last midnight, and a drill that ended after it is `notFinished` |
| `readiness`, `readinessFrom` | the verdict with its findings, filtered to the reader's scope as everywhere else. `sheet` is the last day of the closed period that judged this group, named in `readinessDate`; `live` is the verdict as it stands, for a period that includes today; `none` is a period with no judgement in it |
| `days` | every day of the period: `judged`, `not-judged`, `failed`, `not-in-sheet`, `missing`, `before-group` or `not-yet` |
| `changes` | the moments a verdict moved. Only a group's newest 100 changes are kept, so `complete: false` with `missingBefore` says that older ones of this period may be gone |
| `switches`, `restoreDrills` | the drills declared or started in the period, each against its own target. `hiddenSwitches` and `hiddenDrills` count the ones outside the reader's scope |
| `due`, `notRecorded` | when each drill falls due as of `asOf`, and what the group's document asks every year that nothing here records |

What a closed period says is fixed, with four exceptions the file lists: `changes`, which loses its oldest rows; a day's `confirmation`, which can be signed late; a restore drill whose host sends its record again; and what the reader's grants allow. A deleted group has no report, as it is on no sheet.

### Daily DR sheets

A DR sheet is one day's verdicts frozen as the record of that day. It is a **snapshot and not a period**, so it has no from/to: its date is the plain calendar date in the site's zone (`KLOUDVIEW_SITE_TIMEZONE`), and unlike a judgement sheet its day does not end at 09:00. The judging pass takes the day's sheet once, when the site-zone date has none or has one that failed.

```json
{"items": [{
  "date": "2026-12-29", "timezone": "Asia/Seoul", "generatedAt": "2026-12-29T00:05:00Z",
  "status": "generated", "failureReason": "", "groups": 7,
  "counts": {"not-recoverable": 1, "unknown": 2, "misses-target": 0, "needs-work": 4, "ready": 0},
  "confirmation": {"by": "sujin", "at": "2026-12-29T01:00:00Z", "note": ""}}],
 "limit": 30}
```

`counts` is keyed by verdict with every verdict present, so a client reads a zero rather than a missing key, and both it and `groups` count only the groups this reader may see — a stored total is never the wrong total for a scoped reader. `confirmation` is absent until the day is signed off.

```json
{"sheet": {"date": "2026-12-29", "timezone": "Asia/Seoul", "generatedAt": "2026-12-29T00:05:00Z",
           "status": "generated", "failureReason": "",
           "groups": ["... exactly as /api/v1/dr-readiness sends them ..."],
           "confirmation": null},
 "counts": {"not-recoverable": 1, "unknown": 2, "misses-target": 0, "needs-work": 4, "ready": 0},
 "fullyVisible": true}
```

**A frozen day's groups are the same objects the live route sends**, which is why one renderer draws both and why a day read back next year reads exactly as it did on the day. Each group keeps the `status`, `fullyVisible` and `hiddenFindings` it had when the snapshot was taken, filtered for this reader as the live route filters: a group nobody had judged that day is in the record as one nobody had judged, never as one with nothing wrong. A group deleted since the snapshot was taken carries no tags anybody can be judged against and is not shown.

`status` is `generated`, or `failed` for a day whose verdicts could not be read, which carries `failureReason` and no groups. A day is never silently absent from the list, because a day absent from it reads as a day nothing was wrong on. `failureReason` is the fixed line `the recovery verdicts could not be read`: every reader with `protection-groups:read` sees it, so it names the class of the failure and the server's log keeps the error itself.

**Only today can be taken.** A sheet is a snapshot of how things stand now, so dating one as another day would record today's evidence as that day's, which is the one thing a frozen record may not do. `POST /api/v1/dr-sheets` answers `201` with the same body as the GET, and refuses any date but today in the site zone with `400 not_today`. Taking a day again replaces an unconfirmed snapshot of it, so taking it twice leaves one snapshot.

**Confirming names the version it signs.** A day is taken again until somebody signs it, so a confirmation is of one snapshot of a day rather than of the date. The caller sends `generatedAt` copied from the sheet it read; without it the answer is `400 generated_at_required`, and a value other than the stored one is `409 sheet_changed` with "the DR sheet changed; read it again and confirm". The version is also a condition of the write itself, so a snapshot landing between the read and the write answers the same `409` rather than signing groups nobody checked. After a confirmation the day never changes: confirming again and taking it again both answer `409 dr_sheet_confirmed`. **A failed day cannot be confirmed** (`409 dr_sheet_failed_not_confirmable`), because a confirmed sheet is never rewritten and the day could then never be taken at all.

**Confirming needs the whole day.** Signing a day off stands behind every group the snapshot holds, while the reader saw only the groups their scope admits, so `dr-sheets:confirm` is not enough on its own: a reader the day is only partly visible to is refused with `403 dr_sheet_not_fully_visible` and nothing is written. The day read reports `fullyVisible` so a console can say why the day cannot be signed off rather than offering a button that fails.

A server with no database answers `503 dr_sheets_unavailable` on every sheet endpoint: a sheet is the record of a day and has to outlive a restart. The live readiness routes still answer there, from a store that keeps no history.

The CSV leads with a UTF-8 byte order mark so a spreadsheet reads the Korean, and has **one line per finding** with the day and the group on it, so a line stands on its own: `date`, `group`, `groupId`, `verdict`, `event`, `eventVerdict`, `item`, `itemVerdict`, `code`, `subject`, `reason`, `nextStep`, `basis`, `evidence`, `evidenceAt`, `since`. A group with no findings has one line with its verdict and nothing else, because a group missing from the file would read as a group the day did not judge. `basis` is `article document` per entry, or `KloudView's own rule` for a product rule, and `evidence` is `kind name` per piece, each separated by `; `. `evidenceAt` is the newest time on the finding's evidence. Times are written to the minute in the day's own zone with its offset.

Taking and confirming are both audited as `dr-sheet` events carrying the date, the `change` (`generated` or `confirmed`), the scope, the group count or the note, and for a confirmation the `generatedAt` that was signed — so the audit log alone names the snapshot of the day that was signed off.

### Refusals

| Refusal | Why |
| --- | --- |
| `400 invalid_date` | a date that is not `YYYY-MM-DD` |
| `400 not_today` | a snapshot is of now, so only today's date in the site zone can be taken; the message names it and the zone |
| `400 generated_at_required` | a confirmation without the `generatedAt` of the snapshot that was read |
| `400 invalid_request` | a body that is not JSON, or a note over 1000 characters |
| `400 invalid_export` | a `format` other than `csv` or `json` |
| `403 access_denied` | the group's tags are outside the caller's scope |
| `403 dr_sheet_not_fully_visible` | the day covers protection groups outside the caller's scope, and confirming it would sign for every group of it |
| `404 not_found` | no such protection group, or no DR sheet for that date |
| `409 dr_sheet_confirmed` | the day is signed off: it is neither taken again nor confirmed again |
| `409 dr_sheet_failed_not_confirmable` | the day could not be taken, so there is nothing to sign off; take the day again first |
| `409 sheet_changed` | the snapshot changed since it was read; read it again and confirm |
| `502 readiness_unreadable` | the verdicts could not be read |
| `502 dr_sheets_unreadable` | the DR sheets could not be read |
| `502 dr_sheet_not_saved` | the snapshot, or the confirmation, could not be saved |
| `502 dr_sheet_failed` | the day was taken and its verdicts could not be read; the body names the reason and the failed day is on the list |
| `503 dr_sheets_unavailable` | this server keeps no database, and a DR sheet has to outlive a restart |

## Inspection exports

These exports hand an inspection its evidence. Each is a GET that answers JSON by default or CSV with `format=csv`, and is sent as a download (`Content-Disposition: attachment`). Times are written to the minute with their offset, for example `2026-12-01T18:05+09:00`, in the zone `tz` names (an IANA name such as `Asia/Seoul`; UTC when omitted). Exports with a period take `from` and `to` as RFC 3339 times; `to` defaults to now and `from` to 30 days before `to`. A CSV cell that starts with `=`, `+`, `-`, `@`, a tab or a carriage return is prefixed with `'`, so a spreadsheet shows it rather than runs it.

| Endpoint | Permission | Rows |
| --- | --- | --- |
| `GET /api/v1/alerts/export` | `alerts:read`, filtered per target | Every alert open at some moment in the period, deleted ones included: `id`, `alert`, `ruleId`, `severity`, `target`, `targetId`, `unit`, `firedAt`, `resolvedAt`, `durationMinutes`, `status`, `silenced`, `silencedAt`, `deletedAt`. |
| `GET /api/v1/agents/outages` | `alerts:read`, filtered per node | Each time an agent stopped reporting in the period: `hostname`, `agentId`, `disconnectedAt` (its last report), `recoveredAt` (the sweep that saw it report again, within 15 seconds), `durationMinutes`, `ongoing`, `deletedAt`. An outage whose alert was deleted before the agent returned has no recovery on record, so `recoveredAt` and `durationMinutes` are empty. |
| `GET /api/v1/agents/coverage` | `resources:read`, filtered per node | Every agent: `hostname`, `agentId`, `status` (`online`, `offline`, `missing`), `version`, `lastSeenAt`, `capabilities`, `expected`. |
| `GET /api/v1/alert-config/export` | `alert-rules:read`, filtered per scope | JSON only: rules, silences, inhibitions, notification channels and routes. |
| `GET /api/v1/metrics/daily-summary` | `metrics:read`, filtered per node; rules filtered by `alert-rules:read` | Each node's inspection day: every reading's peak, where a rule's condition held for its duration, and where nothing was collected. See [Daily summary](#daily-summary). |
| `GET /api/v1/judgement-sheets/{date}` | `metrics:read`, filtered per node | One inspection day judged: a verdict and its evidence for every node and check item. See [Judgement sheets](#judgement-sheets). |
| `GET /api/v1/alert-rule-changes` | `alert-rules:read`, filtered per rule scope | Every recorded change to an alert rule in the period, oldest first, one row per changed field: `at` (to the second), `actor`, `ruleId`, `ruleName`, `change`, `field`, `from`, `to`, `reason`. See [Rule change history](#rule-change-history). |

An alert ends when it resolves, or when it is deleted while still open. An open alert or ongoing outage has no end time, and its duration runs to the moment of the export.

`expected` on the coverage export is a list of hostnames separated by commas, spaces or newlines. A host matches an agent case-insensitively and by its short name, so `hv-01` finds `hv-01.example.local`. Each agent then says whether it was expected, and each expected host with no agent is a `missing` row. An agent outside the caller's scope is not listed, so an expected host it covers reads as missing; take the export from the Global scope.

Exports are audited although they are reads, because they are data leaving the system. The event's `query` metadata records what was asked for, period and `expected` list included. A query longer than 1024 bytes is cut there and ends in `...[truncated, N bytes]` with its full length. A refused export is recorded as failed.

### Daily summary

`GET /api/v1/metrics/daily-summary` is the input of the daily inspection sheet. It covers nodes and hypervisors only. Its defaults differ from the other exports: without `tz` times are in the site's zone (`KLOUDVIEW_SITE_TIMEZONE`, falling back to the server's own `TZ`, which is UTC in the image), and without `from` and `to` the period is the last full inspection day, 09:00 the day before to 09:00 on the day, in that zone. A period may be up to 7 days long, must start in the past, and must start within the raw sample retention of nodes (30 days by default); older periods get `400 invalid_export`. A server without a database answers `503 history_unavailable`.

Set `KLOUDVIEW_SITE_TIMEZONE=Asia/Seoul` so the default period has 09:00 KST boundaries; a request may still name its own `tz`, and that wins.

One summary reads at a time per server, because a week of it holds the database for tens of seconds. A request while one is reading gets `429 summary_busy` at once with `Retry-After: 30`, about how long a week's read takes. Each statement of the read stops after 120 seconds; a read cut off that way gets `504 summary_timeout`. Ask for a shorter period. A 502 `history_unavailable` is a read that failed for another reason.

JSON has one item per node:

```json
{"node": "hv-01", "nodeId": "hv-01", "type": "hypervisor", "samples": 8634,
 "collectionGap": true, "gapMinutes": 10,
 "gaps": [{"from": "2026-12-15T12:00+09:00", "to": "2026-12-15T12:10+09:00", "minutes": 10}],
 "days": [{"from": "2026-12-15T09:00+09:00", "to": "2026-12-16T09:00+09:00", "samples": 8634, "collectionGap": true, "gapMinutes": 10}],
 "metrics": [
   {"metric": "cpu", "unit": "percent", "max": 95, "maxAt": "2026-12-15T11:03+09:00",
    "rules": [{"ruleId": "cpu-high", "rule": "CPU high", "severity": "warning", "operator": ">", "threshold": 90, "duration": "5m",
               "over": [{"from": "2026-12-15T11:00+09:00", "to": "2026-12-15T11:06+09:00", "minutes": 6, "worst": 95}]}]},
   {"metric": "swap", "unit": "percent", "max": 3, "maxAt": "2026-12-15T09:00+09:00", "rules": []}]}
```

- `metrics` lists every reading in the metric catalog the node sent in the period (log counts and container counters aside), `network_rx_rate` and `network_tx_rate`, and every reading a rule that applies to the node names. `max` is the reading's peak and `maxAt` the start of the first minute it reached it. `max` is null when a rule names a reading the node never sent.
- `rules` are the enabled metric rules whose scope holds the node, as configured now, that the caller may read. A reading no rule names has none, and reports its peak only. Rules on log counts and `increased` rules are not judged here.
- `over` lists each run of consecutive samples that all met the rule's condition and lasted at least the rule's `duration`, measured from the first sample of the run to the last, as the alert does. A run ends at a sample that does not meet the condition, at a sample without the reading, and at a collection gap: across a gap nothing shows the value stayed over. A run the period's start or end cuts counts only its part inside the period. `worst` is the value furthest past the threshold: the highest for `>` and `>=`, the lowest for `<` and `<=`.
- `gaps` lists each stretch of more than a minute without a sample, between two samples or between a sample and the period's start or end (or now, for a period not yet over). A node with no sample in the period has one gap covering it. `collectionGap` is true when there is any; `gapMinutes` is their total.
- `days` splits the period into days from its start in the export's zone, the last cut at `to`, each with its sample count, `collectionGap` and `gapMinutes`. A gap that spans the boundary counts on both days. A sheet finds days in a row with gaps from it, in one export or by chaining daily ones.

Peaks come from the minute rollups, which keep each minute's highest value. Runs, gaps and the network rates come from the raw samples, as the alerts see them. Both are read for the period alone, by node.

The CSV has one line per node, reading and rule, and one line per reading no rule names: `node`, `nodeId`, `type`, `metric`, `unit`, `max`, `maxAt`, `ruleId`, `rule`, `severity`, `operator`, `threshold`, `duration`, `overCount`, `overMinutes`, `over`, `samples`, `collectionGap`, `gapMinutes`, `gaps`. `over` and `gaps` are ISO 8601 intervals (`2026-12-15T11:00+09:00/2026-12-15T11:06+09:00`) separated by spaces. A node with no readings at all has one line with its collection columns.

### Judgement sheets

A judgement sheet (정기 판정표) is one inspection day judged: a verdict for every node and hypervisor against every check item that reaches it, with the evidence the verdict was read from. Sheets are built and kept inside KloudView and are never deleted; they are small. The judgement is read from the [Daily summary](#daily-summary) computation, so the two never disagree about what a breach or a gap is.

A sheet's `date` is the date its period **ends** on, in the site's zone: the sheet dated `2026-12-23` covers 09:00 on 2026-12-22 to 09:00 on 2026-12-23. The zone is `KLOUDVIEW_SITE_TIMEZONE`.

| Endpoint | Permission | What it does |
| --- | --- | --- |
| `GET /api/v1/judgement-sheets` | `metrics:read` | The days judged, newest first. `limit` defaults to 30 and is capped at 180. |
| `GET /api/v1/judgement-sheets/{date}` | `metrics:read` | One day, with its rows. `format=csv` downloads the spreadsheet. |
| `POST /api/v1/judgement-sheets` | `judgement-sheets:create` | Judges a day now. Body `{"date": "2026-12-23"}`; without a date, the last period to have ended. |
| `POST /api/v1/judgement-sheets/{date}/confirm` | `judgement-sheets:confirm` | The person on duty signs the day off. Body `{"generatedAt": "2026-12-23T00:05:00Z", "note": "..."}`; the note is at most 1000 characters and `generatedAt` is required. |

`judgement-sheets` is its own permission resource so that signing a day off can be granted to the person on duty alone, as `operations:approve` is. Reading a sheet needs only `metrics:read`, and a reader sees the rows for the resources their scope admits; the counts are of what they can see. The stored sheet always holds the whole site, so a reader with wider scope later still finds the day whole.

**Confirming needs the whole day.** A confirmation applies to every row the sheet stores, not to the rows the confirmer happened to read, so `judgement-sheets:confirm` is not enough on its own: the caller must also pass `metrics:read` for every resource on the stored sheet. A reader the day is only partly visible to is refused with `403 sheet_not_fully_visible`, and nothing is written. The sheet read reports `fullyVisible` so the console can say why the day cannot be signed off rather than offering a button that fails.

**Confirming names the version it signs.** A day is judged again as often as anyone asks until it is signed off, so a confirmation is of one judgement of a day rather than of the date. The caller sends `generatedAt`, copied from the sheet it read, exactly as that read reported it; a request without it answers `400 generated_at_required`, and the console and any other client have to send it. A `generatedAt` that is not the stored one answers `409 sheet_changed` with "the sheet changed; read it again and confirm". The version is also a condition of the write itself, so a regeneration that lands between the read and the write answers `409 sheet_changed` too rather than signing rows nobody checked. `generatedAt` is written to the microsecond, which is what the database keeps, so a value echoed from a sheet read or from the judgement that produced it always matches.

Each row is a resource and one check item. A check item is an enabled metric alert rule whose scope holds the resource, plus `collection` (수집), which every node carries.

```json
{"sheet": {"date": "2026-12-23", "from": "2026-12-22T09:00+09:00", "to": "2026-12-23T09:00+09:00",
  "timezone": "Asia/Seoul", "generatedAt": "2026-12-23T00:05:00Z", "status": "generated",
  "confirmation": {"by": "admin", "at": "2026-12-23T01:00:00Z", "note": "야간 점검 확인"},
  "rows": [
    {"resourceId": "hv-01", "resource": "hv-01", "resourceType": "hypervisor",
     "check": "cpu-high", "metric": "cpu", "unit": "percent",
     "rule": {"id": "cpu-high", "name": "CPU high", "metric": "cpu", "operator": ">", "threshold": 90, "duration": "5m", "severity": "warning"},
     "verdict": "abnormal", "reason": "over_threshold",
     "max": 95, "maxAt": "2026-12-22T11:03+09:00",
     "over": [{"from": "2026-12-22T11:00+09:00", "to": "2026-12-22T11:06+09:00", "minutes": 6}],
     "silenced": [], "gapMinutes": 0, "coveragePercent": 100,
     "collectionFailed": false, "collectionFailedBefore": false}]},
 "counts": {"abnormal": 1, "pending": 0, "no_status": 0, "normal": 0},
 "fullyVisible": true, "coverageFloorPercent": 90}
```

The verdict is the first of these clauses that holds:

| `verdict` | `reason` | When |
| --- | --- | --- |
| `abnormal` (이상) | `over_threshold` | The rule's condition held for its `duration` and no silence covered that stretch whole. |
| `abnormal` (이상) | `collection_failed_two_days` | Collection failed on this day and on the day before it. |
| `pending` (판정 대기) | `silenced_breach` | Every stretch the condition held for its duration fell inside a silence window. The breach is kept on the row, marked `silenced`, rather than counted as abnormal or dropped. |
| `pending` (판정 대기) | `collection_failed` | Collection failed on this day only. |
| `no_status` (상태 없음) | `never_reported` | The day was collected and the reading the rule names never arrived: an older agent, or a mount or device the host does not have. |
| `normal` (정상) | `within_threshold` | The reading arrived and nothing met the condition. |

A breach only partly covered by a silence is still a breach: part of it went unheld and nobody was told. Expired silences are kept, so a past day can still be judged against the windows that were in force then. Scope and tag matching for a silence is read from the resource as it stands now, not as it stood during the window, because KloudView keeps no history of tags or group membership.

**Collection failure is an assumption the site can change.** A day counts as a collection failure when less than **90%** of the period has samples, counting gaps as the daily summary does (any stretch of more than a minute without one). At the agent's ten-second interval, a day at 90% coverage has lost about two and a half hours. The figure is the constant `judgementCoverageFloor` in `apps/server/internal/api/judgement_sheet.go` and is reported as `coverageFloorPercent`. A site that reboots its fleet during the inspection window may want it lower; one that expects an unbroken day may want it higher. Every row carries `gapMinutes` and `coveragePercent` as evidence whatever its verdict.

The day-before half of `collection_failed_two_days` is read from the **previous date's own sheet**. Without that sheet the chain cannot reach back, and a failure on the day stands alone as `pending`; the first sheet a site ever generates therefore cannot report two days running. The background pass judges days oldest first for this reason.

Each row keeps `rule` as the rule stood when the day was judged, so editing a threshold next month does not rewrite what last month was judged against.

`status` is `generated`, or `failed` for a day that could not be judged, which carries `failureReason` and no rows. A day is never silently absent. `failureReason` is a fixed line naming the class of the failure, one of `the metric history could not be read`, `the day took too long to read` or `the day could not be judged`: a failed sheet is readable by everyone with `metrics:read`, and the error behind it names hosts, ports and connection strings. The error itself is logged by the server and goes no further.

Generating replaces an unconfirmed sheet for the same date, so judging a day twice leaves one judgement of it. **A confirmed sheet never changes**: confirming again and regenerating both answer `409 sheet_confirmed`. Generating answers `400 invalid_date` for a date that is not `YYYY-MM-DD` or is before raw samples are kept, `400 period_not_ended` for a day whose 09:00 has not come, `429 summary_busy` while a daily summary is reading, `504 summary_timeout`, and `503` without a database. Reading and confirming answer `400 invalid_date` for a date that is not `YYYY-MM-DD`, and `404` for a day never judged; confirming also answers `400 generated_at_required` without a version and `409 sheet_changed` for a version other than the stored one. **A failed day cannot be confirmed**, because a confirmed sheet is never rewritten and the day could then never be judged at all: confirming one answers `409 sheet_failed_not_confirmable`. The status is part of the write itself, so a day that fails while somebody is signing it off is refused rather than frozen. Generating and confirming are both audited, as `judgement-sheet` events carrying the date and the note. A confirmation event also carries `generatedAt`, the version that was signed, so the audit log alone names the judgement of the day that was signed off.

A server with no database answers `503 sheets_unavailable` on every sheet endpoint: a sheet is a record of a day and has to outlive a restart.

The background pass looks for an unjudged day on start and every 10 minutes after, and judges a day 5 minutes after its period ends, so a late sample is not read as a gap. It looks back 7 days, which is how long an outage can be before a missed day needs a `POST` of its own. It waits for the one period-read slot rather than giving up on it.

The CSV has one line per row, leads with a UTF-8 byte order mark so a spreadsheet reads the Korean, and has the columns: `date`, `resource`, `resourceId`, `resourceType`, `check`, `checkName`, `metric`, `unit`, `verdict`, `reason`, `severity`, `operator`, `threshold`, `duration`, `max`, `maxAt`, `overCount`, `overMinutes`, `over`, `silencedCount`, `silenced`, `gapMinutes`, `coveragePercent`, `collectionFailed`, `collectionFailedBefore`. `over` and `silenced` are ISO 8601 intervals separated by spaces.

**Not judged here.** A check item is a metric rule. Service, process, port, mount, sysctl and VM-state rules (`kind` other than `metric`), rules on log counts, and `increased` rules are not rows on a sheet: their evidence is in the alert history rather than in the samples a period read returns. Those checks stay on the alert history export for now.

### Alert history

Deleting an alert takes it off the live list (`GET /api/v1/alerts`) and keeps it in the history for 400 days from the delete, marked with `deletedAt`. The server drops deleted alerts older than that every 10 minutes, at most 1000 a run. Alerts that are not deleted are kept without a limit. `silencedAt` is set the first time an alert is silenced and stays after it resolves. A condition that starts while a silence already covers its target raises no alert, so it is in no history.

### Alert config file

`GET /api/v1/alert-config/export` writes `{"kind": "kloudview-alert-config", "version": 1, "secrets": ..., "rules": [], "silences": [], "inhibitions": [], "channels": [], "routes": []}`. A channel's URL path and query, every header value and its body template may hold its credentials, so they are masked as `***` (`https://hooks.slack.com/***`) by default. `secrets=include` writes them in clear and needs `alert-rules:read-secrets`. Of the built-in roles only Administrator has it, through its wildcard. A restore file needs it.

**Compatibility (breaking change):** `POST /api/v1/alert-config/import` without `dryRun=true` now requires `plan`. A client that applied a file in one call, without checking it first, gets `400 plan_required` and must check with `dryRun=true` and send the returned `plan`. Dry runs are unchanged.

`POST /api/v1/alert-config/import` takes that file. It merges by `id`: an item whose id exists is replaced, a new id is created, an item equal to what is stored (timestamps aside) is reported `unchanged` and not written, and nothing missing from the file is changed or deleted. Importing the same file twice therefore writes nothing the second time: no rule is reset, so no firing alert resolves and re-fires. An old or partial file cannot remove working alerting. An id is 1 to 128 of `A-Z a-z 0-9 . _ -`. Every item is checked first (its fields, as the item's own endpoint checks them, and the caller's grant on its old and new scope); if any fails the answer is `400 invalid_import` with every `problems` entry and nothing is written. `dryRun=true` checks and reports the plan without writing, with a `plan` digest of the actions and of the stored items they were decided against. An apply checks every item again against what is stored at that moment, and refuses the whole file the same way if any now fails. An apply must send the dry run's digest back as `plan=<digest>`. Without it the answer is `400 plan_required` and nothing is written: check the file with `dryRun=true` first and send the `plan` it returns. An apply whose `plan` no longer matches is refused with `409 import_changed`, nothing written: an item was created, edited or deleted since the check, so an item reported `unchanged` may no longer be. Check the file again and review the new plan before applying. A dry run takes no `plan`. Writes to rules, silences, inhibitions, channels and routes run one at a time, and an import holds that turn from its check to its last write. A masked URL, header or body template keeps the value of the channel with the same id, and is a problem when no such channel exists or a masked URL names another host. A silence that has already ended is skipped. A silence's `createdBy` is not read from the file: it stays as stored, or is the caller for a new silence. The answer counts `created`, `updated`, `unchanged` and `skipped` and lists each item with its action. The route needs `alert-rules:update`, and each new item also needs `create` on its scope.

### Rule change history

Every create, edit and delete of an alert rule, and every rule an alert config import creates or changes, writes one audit event with action `alert-rule` and the rule's path as its target (`/api/v1/alert-rules/{id}`). Its metadata keeps who (`actor`), `ruleId`, `ruleName`, `change` (`created`, `updated` or `deleted`), `reason`, and `fields`: each field of the rule whose value differs, with `from` and `to` as JSON. A created rule's fields have no `from` and a deleted rule's no `to`. Every field but `id`, `createdAt` and `updatedAt` is compared, so a rename, a scope move, a selector or label change and enabling or disabling are recorded the same way as a threshold. A value longer than 512 bytes is cut there and recorded as text ending in `...[truncated, N bytes]`. Rules carry no secrets, and a notification channel's change is not written into a rule's history. The event sits beside the request's own `PUT`/`POST`/`DELETE` event, because an import changes many rules in one request. Like every audit event it is kept 365 days (`KLOUDVIEW_AUDIT_RETENTION_DAYS`), in Postgres when the server has a database. Without one they count toward the cap on people's events (`KLOUDVIEW_AUDIT_MAX_EVENTS`).

`PUT /api/v1/alert-rules/{id}` and `POST /api/v1/alert-rules` take an optional `reason` in the body beside the rule's fields. `DELETE /api/v1/alert-rules/{id}` takes it as `?reason=`. It is trimmed, at most 1000 bytes, and a longer one is refused with `400 invalid_reason` and nothing changed. An import records `import` as the reason.

`GET /api/v1/alert-rules/{id}/history` answers `{"items": [...], "complete": true}`, newest first. Each item has `at`, `actor`, `ruleId`, `ruleName`, `change`, `reason` and `fields` (`[{"field": "threshold", "from": 80, "to": 90}]`). A deleted rule keeps its history. It needs `alert-rules:read` and answers `403` for a rule the caller cannot read, as `GET /api/v1/alert-rules` decides. A change is listed only when the caller may read the rule where it applied before the change and after it, so someone who reads production does not see where a rule moved in from. At most 10,000 changes are read; `complete` is false when there were more.

`GET /api/v1/alert-rule-changes` exports the same changes over a period, filtered the same way, with the export parameters above (`from`, `to`, `format`, `tz`). A period with more than 10,000 changes is refused with `400 invalid_export`; choose a shorter one. Values that are text are written as themselves in the CSV, other values as JSON.

## Audit queries

`GET /api/v1/audit-events` supports `limit` and `offset`. The default limit is 200 and the maximum is 1000; the response includes `total`, `offset`, `limit`, and an optional `nextOffset`.

`actor` narrows to one actor by name, or to `people` for every person: signed-in actors (neither `agent` nor `anonymous`) and refused sign-ins that named an account. `action` narrows to one HTTP method, `POST`, `PUT` or `DELETE`, or to `alert-rule` for the rule changes above. `total` counts what matches.

Agent routes each declare what the log keeps once the agent's credential is accepted. Routine reports (heartbeat, metrics, inventory, logs) are recorded only when they fail. A work poll is recorded only when it hands out work. Completing an operation or a terminal command is always recorded. A refused agent credential is recorded on every route, as `anonymous`.

Events are kept 365 days. Machine events (`agent`, `anonymous`) are capped at the newest 5,000, apart from people's, so that refused agents retrying cannot push out what people did. Without a database, people's events are also capped at 25,000. See `KLOUDVIEW_AUDIT_*` in docs/deployment.md. The usernames `agent` and `anonymous` are reserved.

User mutation events record the approved request scope, and Agent events record the enrolled node ID. On query, each event is re-evaluated against the current user's `audit:read` permission and scope. Events carrying neither scope nor resource information can only be queried under the Global scope.

An actor is the signed-in subject, `agent` when an agent credential was accepted, and `anonymous` otherwise - a request that proved nothing is never attributed to the fleet. A sign-in or sign-out is recorded under the account it signed in or out. A refused sign-in stays `anonymous` and keeps the username it gave, trimmed to 64 characters, in `metadata.attemptedUser`; it is filed with people's events, but kept to the newest 2000 apart from their cap, so a guessing run cannot push out what people did. The password is never recorded.

Reads are not recorded, except the inspection exports, and neither is a work poll that found nothing: an agent claims terminal and operation work every few seconds, and recording the empty answers would push what people did out of the log.

## Agent authentication

`POST /api/v1/agents/enroll` validates the bootstrap token and returns a runtime credential bound to the Agent ID. Subsequent heartbeat, inventory, metrics, and operation claim/completion use this credential as a Bearer token. It cannot be used for a different Agent ID or for resources owned by another Agent.

The runtime credential is generated by signing the Agent ID with `KLOUDVIEW_AGENT_CREDENTIAL_KEY`, which exists only on the server. This key must be at least 32 characters and must differ from the bootstrap enrollment token. As a result, the bootstrap token deployed to an Agent alone cannot compute another Agent's runtime credential. If the signing key is rotated, existing Agents fail authentication and re-enroll through the bootstrap procedure.

The Agent ID, node ID, and hostname fixed at enrollment cannot be changed via heartbeat. Enrolling a different hostname that normalizes to the same result is also rejected as an identity collision. Heartbeat updates only the supported protocol, version, the `inventory`, `metrics`, and `terminal` capabilities, and a limited set of labels, merging Agent metadata while preserving the operator-assigned tags on the node.

Agents send `protocolVersion` in both enrollment and heartbeat. The currently supported version is `1`, and incompatible enrollments are rejected with `409 unsupported_agent_protocol`. An omitted value is treated as `1`.

When the last heartbeat exceeds 30 seconds, the Agent is computed as `offline` in API responses. The nodes, VMs, Containers, and Processes owned by that Agent are evaluated as `unknown` regardless of their stored prior state and propagate into the Overview group aggregates. The CPU, Memory, Disk, and Network heatmaps mark the last value as `stale` rather than displaying it as a normal value. However, if a warning or critical alert has already fired, the alert severity takes precedence over `unknown` to preserve the failure signal.

## Connectivity events

A sweep every 15 seconds records an alert when an agent stops reporting for longer
than 45 seconds, and resolves it when the agent returns, noting how long the gap was.

The alert carries the evidence that survives a host being cut off: the last metric
sample the node sent, and whether other nodes fell silent within 90 seconds. One node
alone points at that host; several at once point at shared power or network. This is
the only diagnosis available when a host loses power, since nothing can be fetched
from it afterwards.

## Agent credential rotation

Enrolment returns a random credential; the server stores only its SHA-256. A
heartbeat issues a replacement once the current one is older than 24 hours, and the
value it replaces stays valid until the agent authenticates with the new one, so an
agent that cannot persist the rotation is never locked out.

The clock advances only while the agent checks in. A host that was powered off for a
week authenticates with what it stored and rotates from there.

Agents enrolled before rotation existed present a credential derived from
`KLOUDVIEW_AGENT_CREDENTIAL_KEY`. That value is still accepted and the agent is moved
to a stored credential on its next heartbeat, so the server can be deployed before or
after the agents are updated.

## Terminal relay

Only an approved, active session can connect to the PTY. The browser obtains a single-use stream ticket valid for 30 seconds through an authenticated HTTP request and connects to a same-origin WebSocket. The server relays between the outbound WebSocket the Agent establishes first and the browser connection, keyed by the target node and session ID.

The Agent runs `/bin/sh` in a real PTY and handles input, output, and terminal resize. The session limit is 30 minutes and the output cap is 10 MiB. If the connection drops or the session ends, the PTY is terminated as well. Session request, approval, ticket issuance, and termination are recorded in the mutation audit. Session I/O is recorded per session up to 1 MiB and read back through `GET /api/v1/terminal-sessions/{id}/recording`, which the console replays; `DELETE` on the same path discards it. A production deployment additionally requires Agent mTLS and isolated execution.

`/terminal-sessions/{id}/commands` and the Agent command claim API serve clients that do not use the PTY stream. The Web Console uses the stream.

## Operation execution

Operations and Runbook executions currently target a single Agent-managed node. A claim is granted a 45-second lease and, if no response is received, is reassigned up to 3 times. A completion request can be submitted only by the Agent that owns the node. Batch execution across multiple nodes will be supported after adding per-execution fan-out and result aggregation.

## Runbook runs

A runbook run is the engine carrying out a written procedure: step by step, checking each
result, stopping safely when something is wrong, and leaving a record. It is what service
recovery and, later, server failover are built on.

`POST /api/v1/runbooks` stores the procedure. A procedure written before the engine
existed keeps working on `POST /api/v1/runbooks/{id}/execute` exactly as before. A
procedure carrying any typed step — a `kind` other than an agent action, a branch, a
condition, an `onFailure` policy or a declared undo — is refused there with `409
engine_runbook` and runs here instead, so a procedure with guarantees never runs under
the route that cannot keep them.

| Route | Permission | What it does |
|---|---|---|
| `GET /api/v1/runbook-runs` | `runbook-runs:read` | Live runs first, then finished ones |
| `POST /api/v1/runbook-runs` | `runbook-runs:create` | Asks for a run; a person only |
| `POST /api/v1/runbook-runs/plan` | `runbook-runs:read` | Dry run; changes nothing |
| `GET /api/v1/runbook-runs/{id}` | `runbook-runs:read` | One run and its steps |
| `POST /api/v1/runbook-runs/{id}/approve` | `runbook-runs:approve` | Grants the gate the run waits at |
| `POST /api/v1/runbook-runs/{id}/observe` | `runbook-runs:approve` | Records what a person found on the host, and what happens next |
| `POST /api/v1/runbook-runs/{id}/stop` | `runbook-runs:stop` | Stops it where it is |
| `GET /api/v1/runbook-runs/{id}/timeline` | `runbook-runs:read` | The record, as JSON or CSV |
| `GET /api/v1/runbook-runs/{id}/record` | `runbook-runs:read` | One recovery as a manager or auditor reads it, as JSON or CSV |
| `GET /api/v1/resources/{id}/service-recovery?service=` | `services:read` | What is wrong with one service and which procedure fits. Starts nothing |

`POST /api/v1/runbook-runs` takes `{"runbookId", "targetIds", "reason"}`, and
`"customerDataBasis"` where the procedure starts a restore drill on a protection group
that pinned the **finance** profile. A drill restores real customer data onto a host;
전자금융감독규정 제13조제1항제8호 forbids using customer information in a test and
제13조제1항제7호 obliges the institution to verify its backups. Which of the two a drill
is, is that institution's reading of the rule and its regulator's, and this product does
not decide it: the run is refused with `409 run_refused` and a `drill_customer_data`
refusal **carrying the rule itself** until the person asking records, in their own words,
on what basis the drill is allowed. `POST /api/v1/runbook-runs/plan` runs the same check,
so the rule is readable before anything is asked for, and takes the same field so a plan
can be read with the answer in place. What is recorded is kept word for word on the run
(`customerDataBasis`), in its timeline, in the audit entry for the request, and on the
drill record the host reports afterwards — where the server also records whether one was
asked for at all (`customerDataBasisRequired`), so a record with no basis on a group the
rule does not speak to reads differently from one on a group it does. At most
1000 characters. **Nothing in this product reads it:** a product that graded the answer
would be deciding the question it has just said is not its to decide.

Four permissions, because editing a procedure, asking for it to run, approving it and
stopping it are four decisions about one person's authority. Recording what was found on a
host the engine lost track of carries the approve grant rather than a fifth: it is the same
judgement about the same fleet, made with less information. `runbooks:update` edits the
procedure and grants nothing here; a person who may edit cannot thereby approve their own
edit where the separation rule is on. Stopping is deliberately the cheapest to grant: it
only ever moves a fleet towards doing less.

### State machine

A run is in one of seven states. Three are live — `awaiting_approval`, `running`,
`waiting` — and the engine keeps moving them. Three are finished and never move again:
`succeeded`, `failed`, `stopped`. The seventh, `needs_person`, is where a run goes when
the product cannot honestly say what happened, and nothing but a person moves it.

```
awaiting_approval --approved-------> running
awaiting_approval --expired--------> failed
awaiting_approval --timed out-----> needs_person
running           --step done-----> running
running           --wait----------> waiting
running           --gate----------> awaiting_approval
running           --last step-----> succeeded
running           --failed(stop)--> failed
running           --failed(undo)--> running, then failed if the undo worked
running           --unknown-------> needs_person
waiting           --condition----> running
waiting           --out of time--> needs_person
any live state    --stop---------> stopped
needs_person      --observed-done--> running
needs_person      --observed-redo--> running
needs_person      --stop---------> stopped
```

The two moves out of `needs_person` carry a person's reading of the host and nothing else
can make them. See "What a person found".

A step that fails does one of three things, declared per step: `stop` ends the run,
`handover` asks a person, `undo` runs the step's declared undo and then ends the run. The
default is `handover`, and nothing continues silently. An undo that fails asks a person,
because a node left half undone is the one case somebody has to look at.

### Step kinds

`action` sends a typed operation to the node's agent. `wait` holds until a condition is
true or its time runs out. `verify` checks a condition once. `approval` stops for a
person. `branch` chooses the next step from a condition or the step before it, and may
only point forwards, so a procedure always ends. `notify` checks that the routes it
names still exist and never fails the run. **It does not send to them.** Nothing in a
notify step reaches a channel: the delivery path that alerts use is not called from a
procedure, and `notifyMessage` is stored, length-checked and read by nothing. The step
says so in its own evidence, because it previously recorded "told N of N routes" and a
record of a real failover therefore said people had been told when nobody had. `server` is work this server does itself: see [Server steps](#server-steps).

A step's parameters are validated against a per-action allow list. There is no shell, no
command string and no script text anywhere in a procedure, and none can be stored:
`POST /api/v1/runbooks` refuses a parameter the action does not declare.

### Server steps

A `server` step is work this server does itself, from outside a host that may not be answering. It
names what it does in `operation`. The first two are about the run's own target; the last four are
about [the protection group](#the-steps-that-are-about-a-group) the run is a failover of.

| `operation` | What it does | `parameters` |
|---|---|---|
| `power.fence` | Cuts the target's power and finishes only when that is [proven](#what-a-fence-proves) | none |
| `fence.attested` | Waits for [two people's word](#two-peoples-word), recorded as attested and never proven | `state`, optional: `off` or `isolated`. Absent takes either |
| `evidence.recheck` | Reads the declaration's evidence again, and stops where it no longer says what it said | none |
| `standby.position` | Reads how far behind the side coming up is, and stops where it is further behind than allowed | `maxBehindSeconds`, optional: 0 to 86400 |
| `traffic.switch` | Moves the group's traffic, by DNS or by webhook, as its traffic settings say | none |
| `service.prove` | Asks the group's service checks, from outside every host, whether the service answers | `check`, optional: one check's id |

```json
{"name": "Cut the power", "kind": "server", "operation": "power.fence"}
```

**`power.fence` does not ask for the `power-fencing:fence` grant.** Whoever may start a run of a
procedure that holds one can cut the power, at any `risk`, and the run does not wait for anybody
unless the procedure says so. **Put an `approval` step before every `power.fence`.**

**A run that is not a protection group's own declared failover may not stop that group's live
primary.** A `power.fence`, `service.fence` or `vip.remove` step that could is refused when the run is asked for,
with the limit `live_primary_stop`, which the dry run shows too. It is read again when somebody
approves the run (`409 stop_refused`) and as the step begins, where it leaves the step `unknown`
and nothing is sent. An undo is read again before it is sent.

A fence that proved nothing leaves the step `unknown` and the run in `needs_person`. A server step is
never sent again: `again` is refused with `409 run_refused`, so the choice is `continue` or `stop`.
**`continue` carries the run past a fence nobody proved.** The step stays `unknown` and its decision
names who said so.

`fence.attested` rests in `waiting` until both words stand. Its limit is the step's
`timeoutSeconds`, at most 3600, and `KLOUDVIEW_RUN_STEP_TIMEOUT_SECONDS`, five minutes, where it has
none. Give it as long as a walk to the rack takes. Past the limit the step is `unknown` and the run
asks a person.

Where the step asks for one `state`, every word on record for that server has to say it, one that has
run out included. If somebody gave the other answer, they correct it by giving their word again.

A procedure that asks for people only when the fence was not proven puts a `branch` between the two.
A step that is not proven takes `onFalse`:

```json
[{"name": "Go ahead", "kind": "approval"},
 {"name": "Cut the power", "kind": "server", "operation": "power.fence"},
 {"name": "Was it proven", "kind": "branch", "branch": {"onTrue": "Fenced", "onFalse": "Two people look"}},
 {"name": "Two people look", "kind": "server", "operation": "fence.attested", "timeoutSeconds": 1800},
 {"name": "Fenced", "kind": "approval"}]
```

The run stops in `needs_person` after an unproven fence, and reaches the two people once somebody
chooses `continue`.

#### The steps that are about a group

Four server steps read the protection group the run is about rather than one node. A run that
carries one of them and names no group is refused before it starts: there would be nothing to read.
Each of them ends `unknown` where it cannot say what happened, and **`unknown` is never a pass**.

| Step | Finishes on | Fails on | `unknown` means |
|---|---|---|---|
| `evidence.recheck` | the declaration's evidence still saying what it said | — | the evidence could not be read again |
| `standby.position` | the side coming up being inside the limit, with `behindSeconds` on the step | — | it is further behind than the limit, or its position could not be placed at all |
| `traffic.switch` | every name answering with the new address at every resolver the switch names | every part of the switch proven not to have moved | customers may still hold the old address, or the request was sent and never answered |
| `service.prove` | every check answering as its declaration asks | a check that answered with something else | a check nobody could read. **A timeout is never "up"** |

`standby.position` takes an optional `maxBehindSeconds`, a whole number of seconds from 0 to 86400.
Where it names none, the group's own recovery point objective is what the standby is held to, and a
group with neither stops the run on any distance. **A planned switch passes `0`**, which means
nothing lost or stop. A position nobody could place is not a position inside the limit: a standby cut
off from its primary reports nothing waiting to be replayed, which reads exactly like one that is
byte-for-byte current, so the step rests `unknown` and the record carries no figure rather than nought.

**A limit of `0` is held to evidence and not to arithmetic.** It is the only limit that promises
something a reading taken on the recovery side cannot see: with asynchronous replication a commit the
primary already told a client about need never have left that host, and the standby then reads nought
behind because it has replayed everything it received. Measured on a real pair, a planned switch of a
healthy group passed this step at nought and lost one acknowledged write. So `0` passes only where the
host holding the primary says a commit it acknowledges waits for this standby; otherwise the step
rests `unknown` and a person decides. A limit above `0`, including a group's own recovery point
objective, is not held to this: that group accepted the loss when it set the figure.

Each source in an expected loss carries `synchronous`, which is `true` only where **every** standby
the primary reports is `sync` or `quorum`, `false` where none is, and absent where some are and some
are not or where nobody is reporting a primary of that cluster -- with `syncReason` saying which.
Nothing in either reading matches one replica row to one host, so this product does not guess which
row is the standby in question. A source whose standby has replayed further than it has received is
not placed at all: that is a standby whose receiver has not started, its two positions cannot be
compared, and the figure used to reach a person as a negative byte count.

An expected loss carries `side`, which is `recovery`, or `original` for a failback, and its `sources`
are the copies on that side. A declaration kept by an older build has no `side` and is the recovery
side. On a failback each source also carries `unstoredBytes`, which is what the side being left has
written and this copy has not stored, and `upstreamObservedAt`, which is when that side was read:
nothing written after it is in the figure. Where `unstoredBytes` is above nought, `behindSeconds` is
at least 1. Where nobody can say, the source has `known: false` and a `reason`. See [going home](dr-failover.md#going-home).

An expected loss carries its sentence twice: `summary` in English and `summaryKorean` in Korean,
built from the same fields rather than translated from each other. A sentence with a figure in it
cannot go through a dictionary, so a console that shows this sentence must pick by language rather
than look it up -- and every surface that showed it to a Korean reader was showing the English one,
including the server's own Korean consequence list, which put the English summary inside a Korean
frame. A client reading an older server gets no `summaryKorean` and should fall back to `summary`.

`traffic.switch` needs the group's [traffic switch](#traffic-switch) written down, and refuses with
`unknown` where the group has none; it is left out of a generated plan for such a group. It needs
`protection-groups:switch-traffic`, checked again when the step runs. **One run sends a group's
switch at most once, ever.** A run that comes back to the step — after a person chose `continue`, or
after a restart — reads the attempt it already opened instead of sending a second update, because the
first may have been applied. Settle an open attempt with `POST .../traffic-switch/observe`.

`service.prove` asks the checks on the group's **recovery side**, which is the side being started, and
takes an optional `check` naming one of them by id. One reading nobody could take leaves the whole
step `unknown`: a proof with a hole in it is not a proof.

### Conditions

A condition reads only a fact the product already collects: `service_state`,
`port_listening`, `metric_threshold`, `agent_online`, `service_active_for`. **A fact that
is missing or old is not true.** Each is held to the age the rest of the product already
uses — ten minutes for anything from an inventory, two minutes for a metric, thirty seconds
for whether an agent is online — and a reading older than that reads as unknown, not as
false and never as true. Negating a condition does not turn an absent fact into a present
one.

`service_active_for` takes a `forSeconds` and asks whether a unit has been up for that
long, which is a different question from whether it is up. **A service that starts and
dies again is not recovered**, and a check that reads `active` cannot tell the two apart:
the restart worked, the reading landed in the seconds before the second crash, and the run
reports a recovery that did not happen. The span runs from the node's own clock saying the
unit entered active to this server receiving the report, which is the one place in the
engine where two clocks meet. Writing `offset` for the node's clock minus the server's, a
node reports its start as `trueStart + offset`, so the raw span reads as `trueSpan −
offset` and a node running **behind** makes it look longer than it was: a node ninety
seconds behind would clear a sixty-second watch on the first reading after a restart. So
the measured absolute offset comes off the span whichever way it points. A node running
ahead already under-reports and subtracting again only makes the watch wait a little
longer, which the step's grace absorbs; the asymmetry decides it, since the cost of waiting
is an operator waiting and the cost of passing early is this product certifying a recovery
that did not happen. Where no offset has been measured the span rests on the node's clock
alone and the evidence says so, rather than implying it was checked. A unit that is not
active now reads **false**, not unknown: a failed unit keeps the `activeEnterAt` of the
last start it did manage, so the stamp alone proves nothing, and that branch is what
catches the service that came up and died again.

A condition's unit name is resolved through the same rule a watch rule's is, so `nginx`
and `nginx.service` are one unit. **That rule appends `.service`, so it is for services
and not for targets or mounts**: a condition on `sysinit.target` asks after
`sysinit.target.service`, which no host has, and the check can only ever be absent. The
agent lists units with `--type=service`, so no target's state is reported in the first
place. The built-in procedures therefore check only a dependency whose state was actually
read; a hand-written procedure naming a target gets the absent reading its condition asks
for.

A reading the node's report did not carry is not a reading of zero. `cpu`, `memory` and
`disk` have a field each in a metric report, and a field nobody sent arrives as `0`, which
is a real reading a procedure would act on. The engine reads what was not sent as unknown.
Alert rules are unchanged and still read an absent `cpu` as `0`.

A reading stamped more than five seconds ahead of the server's clock is unknown: it cannot
be placed in time, and read as current it would stay current for as long as it is ahead.
The only reading whose time is the node's own stamp is one loaded from the metric history
after a restart; everything else is timed by the server.

### Facts from after the action

**A check that follows an action reads only what the node collected after that action
finished.** Anything collected before it describes the state the action was meant to
change, so reading it as an answer is how an engine comes to report a recovery that did
not happen: restart a unit that will not come up, read the inventory from a minute before,
and the procedure says the service is active.

Neither clock settles which side of the action a reading is from. An inventory is stamped
when it arrives, and arriving after the action is not the same as having been collected
after it — a node can start collecting before the action finishes and send the result
afterwards. The node's own clock cannot be trusted for it either; the product already
measures node clocks rather than trusting them.

Causality settles it. Every heartbeat answer carries `factsToken`, which is the server's
own clock. The agent echoes it in the `X-KloudView-Facts-Token` header on the inventory and
metric reports it collects while holding it. A node cannot echo a token it has not been
given, so a report carrying the token minted at T was collected after T, whatever either
clock reads. The agent binds the token when it collects, not when it sends, so a report
held in the spool through an outage still says when it was taken; a tick's metrics are
rates over the interval since the last tick, so they carry the token from when that
interval opened. A report with no token claims nothing, which is what an agent from before
this contract sends.

A `verify`, `wait` or `branch` step whose only obstacle is that reading resting with the
node carries `waitingForNewReading` and waits for it until the step's own time limit, then
follows the step's failure policy. It does not fail at once and it does not pass. The dry
run marks the same checks with `waitsForNewReading`, because the wait is time the operator
will be spending.

The inventory cadence is five minutes, which no recovery can wait out, so a heartbeat
answer to a node an action has just touched carries `collectInventory: true` and the agent
collects one immediately. The wait is then one agent tick for the request to reach the node
(`KLOUDVIEW_AGENT_INTERVAL`, 10s by default), the collection itself, and up to one sweep
(5s) for the engine to notice: about 20 seconds in all, inside the 300s step limit. A
metric condition waits one tick longer, because the first sample after an action covers an
interval that opened before it.

The proofs live in the server's memory. After a server restart a reading counts as
unproven until the next tagged report, which is one tick away; unproven reads as "waiting
for a reading", never as a fact about what an action did.

### Approval

An approval records who approved and why. It binds to the procedure's version and to the
exact targets that were shown, both as fingerprints; if either changed, it is refused with
`409 approval_stale` and a fresh one is asked for. It expires after
`KLOUDVIEW_RUN_APPROVAL_SECONDS`, and a run nobody approved in time fails rather than
waiting indefinitely. The requester is not the approver unless a role names
`runbook-runs:approve-self`; as everywhere else, a wildcard does not carry it.

The decision and the move it authorises are written in one transaction, so the record can
never say one person approved while the approval names another.

### Limits

Every refusal names the limit it hit, in a `refusals` list on the 409.

| Limit | Default | Environment | Why |
|---|---:|---|---|
| Runs per target | 1 | not configurable | Two procedures on one node can undo each other's work. A run in `needs_person` still holds its node, so a half-recovered node gets no second procedure before somebody has looked. |
| Same action per target per hour | 4 | `KLOUDVIEW_RUN_ACTIONS_PER_HOUR` | A restart loop is the failure mode a recovery product has to not have. Four is enough for a real incident and far short of a loop. |
| Parallel runs | 8 | `KLOUDVIEW_RUN_PARALLEL` | Bounds how much of a fleet can be in motion at once, so one bad procedure cannot reach everything before a person notices. |
| Step time limit | 300s | `KLOUDVIEW_RUN_STEP_TIMEOUT_SECONDS` | Longer than any action the agent carries out, short enough that a lost agent is noticed while an operator is still watching. |
| Run time limit | 3600s | `KLOUDVIEW_RUN_TIMEOUT_SECONDS` | An hour is a long incident; past it, the procedure is no longer the thing that will fix this. |
| Run lifetime cap | 4h | not configurable | The longest a run may be extended to, counted from its start. Somebody who keeps extending a procedure that is not working is holding a node to a plan nobody is reviewing; the cap is where that stops being their decision. |
| Approval validity | 900s | `KLOUDVIEW_RUN_APPROVAL_SECONDS` | An approval speaks for a fleet as it was. Fifteen minutes later it is speaking about a fleet nobody has looked at. |

A step time limit longer than the run's is refused at startup rather than silently capped.

### Resume, duplicates and the unknown

Every step has a stable idempotency key, derived from the run, the step's position, the
procedure's version and how many times a person has sent it again. A step that already
carries an operation is never sent again, whatever restarts in between. The agent keeps
its own ledger, refuses a repeat and answers with the result it recorded, so a duplicate
delivery cannot act twice. A result that arrives for a step the record already closed
changes nothing: the first answer stands.

**The agent records that a step has started before it touches the host.** A record written
only after the action is missing in exactly the window that needs it — between a restart
taking effect and the report reaching the server — and a redelivery in that window runs
the restart a second time. So the ledger is written twice: a start before anything happens
and the outcome after.

A start the agent cannot write refuses the step. It does not run it unrecorded.

A step with a start and no finish is a step whose outcome nobody knows. The agent does not
run it again; it answers `status: failed` with `outcomeUnknown: true`, and the server
records the step as `unknown` and hands the run to a person. **A record that does not read
back counts as a start, never as "no record":** the file existing at all means it was
written before the step ran, so it is kept where it is and read as an unknown outcome. A
declared `undo` does not run on an unknown outcome either — an undo is an action, and
sending one to a host that may never have been touched is the same wager as sending the
step again.

The ledger is bounded by `KLOUDVIEW_RUNBOOK_LEDGER_MAX`, and dropping a record to make
room would make the step it names look like a step nobody has run. So a record is only
dropped once it is 24 hours old, which is six times the longest a run may live, and a
ledger full of records newer than that refuses the next step instead of making room. A
refused step is a recovery that stops and asks; a dropped record is a restart nobody asked
for.

When a step passes its time limit with no answer, the product does not guess and does not
retry. The step is recorded as `unknown`, its operation is closed so no agent can pick it
up afterwards, and the run goes to `needs_person`.

### What a person found

A run in `needs_person` is a recovery the product cannot account for, and a run that could
only ever be stopped means every unknown outcome ends with somebody finishing the recovery
by hand, outside the record. So `POST /api/v1/runbook-runs/{id}/observe` takes what a
person found on the host and what they decided:

```json
{"observation": "systemctl says the unit is active", "choice": "continue", "extendSeconds": 0}
```

`choice` is one of three sentences about the host, not about the screen:

| Choice | What it says | What happens |
|---|---|---|
| `continue` | Carry on past this step | Nothing more is sent for that step; the run carries on from the next one |
| `again` | Send it again | The action goes to the host a second time, under a new key, so it really does run. For a `verify`, `wait` or `branch` step it is read again instead, and only from a reading the node took after the person looked |
| `stop` | Neither; this needs something else | The run stops where it is, with the reading as its reason |

`observation` is required and a blank one is refused: the record of why a half-finished
recovery was let through is the whole point of asking a person.

Carrying on does **not** record the step as done. It keeps its `unknown` status and gains
a decision naming who let the run go past it. A run that reads "succeeded" on
the strength of somebody's word is the thing the engine is built against.

**And it does not say what they found, because this product does not know.** `continue` is
one answer to two different situations — somebody checked the host by hand and the step had
taken effect, or it had not and they want the run to go on anyway — and nothing here tells
them apart. It used to record the first: measured in the field, an operator wrote that a
host's agent was gone so the hold could never settle and the run should carry on to the
power fence, and the record said "a person found that this step took effect" while the
engine's very next line branched on the step being unknown. One run asserting both.

So the words are the record. Every step a person answered carries `observation`, what they
wrote, and `observedBy`, who wrote it, on the step itself and in the
[failover record](dr-failover.md) — not only on the timeline behind a route of its own. The
question anybody reading a switchover asks first is why a step was overridden, and only the
person who overrode it can answer that.

`answeredAt` is when they answered, and it is **not** the step's `finishedAt`. Answering used
to overwrite the finish, so a step's own duration absorbed however long somebody took to come
to the screen: measured on a real run, a fence step that gave up after 123.97 seconds read
124.96 once the answer landed, and the step's own figure could only be had by reading the run
before anybody answered. The failover record reports the two apart, the wait as
`waitedSeconds` beside the step's own `seconds`. A step sent `again` has not finished at all,
so its `finishedAt` is cleared and set afresh by the second attempt, and no wait is reported
against a finish that came after the answer.

Sending it again is the only place an idempotency key is ever replaced. The agent answers
a key it has already seen from its ledger without touching the host, so a real second
attempt needs a key it has not seen — which is why it takes an explicit choice by a named
person and happens on no retry, sweep or restart. Every limit still applies: the cap on
one action per node per hour refuses the rerun, naming itself, because a person pressing a
button is exactly the hand a restart loop needs.

The approve permission, and the same separation rule as an approval: the person who asked
for the run cannot also be the person who looked at the host, unless a role names
`runbook-runs:approve-self`. Two people deciding at once settle on one choice — the second
is refused with `409 run_not_awaiting_person` — so a handover is never acted on twice.

A run already past its time limit is not carried on by a button press. More time is asked
for explicitly in `extendSeconds`, by the same person, in the same request, and no run runs
longer than `RunLifetimeCap` (4 hours) from when it started, however often it is asked. An
extension inside the cap is cut to it rather than quietly granted in full. Stopping never
needs more time. Every choice goes on the run's timeline as an `observed` event with who
and what they saw, and into the audit log beside every other reach for the fleet.

### The record

Every run keeps a timeline in PostgreSQL: who asked, who approved and why, the procedure's
version, and each step's start, end, result, evidence and the next decision. The rows
cannot be updated, deleted or truncated — a trigger refuses — and they survive a restart.
`GET /api/v1/runbook-runs/{id}/timeline` serves it as JSON or, with `?format=csv`, as CSV.
A reader without scope on every node a run touches cannot read the record at all, rather
than being shown one that looks complete.

### Agents

A run is refused before it starts, naming the host, unless the node's agent reports both
`runbook` and `runbook_safe`: that it keeps a ledger of finished steps and refuses a
repeat, and that it records a step before it touches the host, answers a redelivered
unfinished step with "nobody knows", and says when it collected what it reports. The
second name exists because an agent built before that contract reports the first and does
none of it. Agents that predate the engine keep working for everything else; they are
simply not given procedures. The agent validates every action against its own allow list
and does not take the server's word for it.

## Service recovery

The first thing the engine carries out. An operator sees what is wrong with a service and
which written procedure fits, approves once, and the product collects the evidence, tries
the safe fix, proves the service is back, and keeps a record. When the fix does not hold it
stops and hands over with the evidence.

Nothing here is a second engine. The five procedures are ordinary engine runbooks, built
from the same step kinds, held to the same limits, and recorded the same way; the only
addition is the `service_active_for` condition above, which is what "it stayed up" needs.

### What is wrong with it

`GET /api/v1/resources/{id}/service-recovery?service=nginx.service` answers with the
verdict, its evidence, the procedure that fits, whether this host will even allow the
restart, and what would stop the run — before anybody presses anything. It takes
`services:read` and the node's own scope, and **it starts nothing**: there is no code path
in the product that creates a run, which is held by a test that drives every timer the
server runs on its own and by a second that reads the package's syntax tree and asserts the
only caller of `CreateRun` is the request handler.

The verdict is one of seven words, from facts the product already has. The rules are an
ordered table and the first match wins; each row is there in that place for a reason.

| Verdict | When | Why it sits there |
|---|---|---|
| `unknown` | the facts are missing or older than their limit | silence is never a verdict |
| `running` | the service is active | up is up, whatever else the node is suffering |
| `resource-exhausted` | a disk, inode or memory reading is at its limit | a node that cannot write cannot be recovered by restarting, and every verdict below would send an operator at the wrong thing |
| `dependency-down` | something it requires is not up | **above `stopped`, because a service refused a start is identical, in its own properties alone, to one somebody stopped** |
| `crash-loop` | restarted 3 or more times, recently, or systemd is between attempts now | below the two above, because both of those name a cause outside the service; the restart count stays in the evidence either way |
| `failed` | systemd recorded a failure for the last run | |
| `stopped` | the node does not list it **and** an operator had confirmed it runs there | systemd releases a cleanly stopped unit nothing references, so a list that has stopped mentioning a unit cannot tell that from the service being gone |
| `unknown` | the node does not list it and nobody ever confirmed it | nothing may claim stopped rather than never installed |
| `stopped` | inactive, no failure recorded | every deliberate stop — and it says nothing about who |

Every verdict carries evidence, and each piece says when it was read and where it came
from: an inventory, a metric sample, a heartbeat. `unknowns` names what could not be read,
so nobody is left to infer that silence meant everything was fine.

**What systemd can and cannot tell**, because two limits shape every row above:

- **systemd records no actor.** `inactive` with `Result=success` covers an operator's
  `systemctl stop`, a program that exited 0 on its own, and a unit nobody has started since
  boot, alike. A person stopping a service on purpose therefore never reads as a failure —
  it reads as `stopped`, and the evidence says systemd recorded no failure for the last run
  and does not record who stopped it or whether anybody did.
- **A blocked service looks exactly like a stopped one.** Measured on systemd 255: a unit
  whose `Requires=` unit had failed reported `inactive`/`dead`, `Result=success`,
  `NRestarts=0` and no timestamps — the same as the unit beside it that had been stopped by
  hand, which differed only in having an `inactiveEnterAt`, and that says when, never who
  or why. The only discriminator is the required unit's own state, which is why the
  dependency rule sits above the stopped rule, and why a required unit the node did not
  report reads as unknown rather than as down.

`downSince` is what systemd said, on the node's own clock, and it is absent for every unit
that has never run. `seenAt` is when the product read the facts, on the server's clock, and
it is **not** when the failure began.

### The five procedures

Defined in one place, versioned together as `BuiltinRunbookVersion`, and each an ordinary
runbook an operator can read in full before approving, copy and adapt. A run is asked for
with the `builtin/` id and the service: `{"runbookId": "builtin/service-restart",
"targetIds": ["node-01"], "service": "nginx.service", "reason": "..."}`. The run copies the
procedure into itself, so a built-in that changes later cannot make an old record a lie. A
`builtin/` id with no service, an unknown id (`400 unknown_builtin`, naming the five there
are), or a bad service name each say which thing was wrong.

**Adapting one means storing it.** A built-in is never in the runbook table, so a copy is
an ordinary `POST /api/v1/runbooks` carrying the steps as read, which needs
`runbooks:create`. The copy must declare the risk its steps need — the validator refuses
any step that changes the host below `high` — so the console derives risk from the steps
rather than letting the two disagree. A stored action step may be `inventory.refresh`,
`service.status`, `logs.capture`, or one of the actions that change the host:
`service.restart`, `service.start`, `service.fence`, `service.unfence`,
`postgres.promote`, `vip.add`, `vip.remove`. `logs.capture` was added for exactly this,
since every built-in captures the service's logs before it touches anything and without it
no built-in could be stored at all. A copied procedure runs under the engine rather than
`POST /api/v1/runbooks/{id}/execute`, because its steps carry a failure policy and that
route refuses typed steps.

| Procedure | For | What it does |
|---|---|---|
| `builtin/service-restart` | `stopped`, `failed` | approve → check the agent is reporting → capture the log → check each dependency that was read → restart → wait for active → check the port is listening, if one is set → **prove it stayed up** |
| `builtin/service-restart-database` | the same, for a service known to run a database | the same, with a second approval immediately before the restart |
| `builtin/service-crash-loop` | `crash-loop` | approve → capture a longer log → check whether it is up. **It restarts nothing** |
| `builtin/service-dependency` | `dependency-down` | approve → capture the log → check the dependencies, bottom of the chain first. **It does not restart the service that waits** |
| `builtin/service-resource` | `resource-exhausted` | approve → capture the log → check the reading is back under its limit. **No clean-up action** |

Three of them end on a check that is expected to fail, and failing is how the evidence
reaches a person: that is the procedure's purpose, not a malfunction. The crash-loop
procedure never restarts anything because systemd is already restarting the service, and a
product that joined in would be adding one more hand to a loop that needs none. The
dependency procedure names what to recover first, in the order the chain gives, and leaves
the waiting service alone.

The restart's last step is `service_active_for` with the watch, which is `60` seconds by
default and reported as `watchSeconds` on the proposal. The step is given the watch plus
120 seconds, so a late inventory does not time out a watch that is going to pass. A
procedure checks only a dependency whose state was read, and at most four of them: a plan
nobody reads is not a plan, and `dependenciesLeftOut` counts the rest, which are all named
in the diagnosis.

No built-in sends any action but `logs.capture` and `service.restart`, which are the two
the agent already had. That is held by a test that walks every step of every procedure,
including declared undos, so the invariant cannot be dodged through an undo. The actions
below are available to a procedure an operator writes, and to none of the built-ins.

### The actions that need the privileged helper

The agent runs as an unprivileged account with `NoNewPrivileges=true`, so systemd refuses
it every `systemctl` verb but a read. Everything that changes a service, a cluster or an
address goes through a root-owned helper on the host, the actuator, which does only what
`/etc/kloudview/actions.json` on that host declares. See
[docs/actuator.md](actuator.md) for the file format, the proofs and the limits.

| Operation | Parameters | What it does |
|---|---|---|
| `service.start` | `service` | Starts a declared unit. Refused while the actuator is holding it down |
| `service.fence` | `service` | Stops a declared unit and holds it stopped so no timer, dependency, `Restart=`, manual start or reboot brings it back, then proves it: the unit is inactive, the hold is the file systemd loads, nothing is left in its control group, and the declared ports have no listener. Reports `fenced` only when all four hold, and otherwise names what is still alive and leaves the hold on |
| `service.unfence` | `service` | Releases a hold this actuator put there, and only that. **It does not start the service**: a procedure that wants both says `service.unfence` then `service.start`. A unit a person had already masked keeps that state |
| `postgres.promote` | `cluster`, `systemIdentifier`, optional `minReceiveLsn` | Promotes a declared standby by calling `pg_promote()` as a declared role. Never a primary; never a cluster whose system identifier is not the one the step names; never past a `minReceiveLsn` it has not received. Waits until the cluster accepts writes and reports the new timeline |
| `vip.add` | `vip` | Adds the declared address to the declared interface, after an ARP probe refuses it if another host already answers for it, announces the move to neighbours, and reads the result back. The address is not persistent, so a server that was fenced does not come back holding it |
| `vip.remove` | `vip` | Takes it off again and proves it is gone |

Every one of them is high risk, needs an approval, and is never retried on its own after a
lost lease: an action nobody can account for is an action a person decides about.
`service.fence`/`service.unfence` and `vip.add`/`vip.remove` undo each other, and a
`postgres.promote` may not be a step's undo — a cluster that has accepted writes cannot be
put back.

A step names a declared entry and never a value: `vip.add` carries the *name* of an address
entry, not an address, and `postgres.promote` carries a cluster name plus the system
identifier it *expects*, which is a check and not a target. No action carries a path, a
command, an environment or any free text.

**A host without the helper is refused before the run starts.** `POST
/api/v1/runbook-runs` answers `409` with `limit: "actuator_missing"` and a reason naming
the host, every action it cannot carry out, and `reinstall the agent with --actuator
(docs/actuator.md)`. `POST /api/v1/runbook-runs/plan` says the same thing without starting
anything. A procedure that only restarts is not refused: a host installed before the helper
existed, where the agent was given root, still restarts services. An agent reports the
`actuator` capability when the helper's socket is there.

### Whether this host will allow it

The agent restarts only the services in its own `KLOUDVIEW_ALLOWED_SERVICES`, and **the
server only ever reads that list**: there is no route, and no code path, that writes an
agent's allow list, which is what makes it a limit rather than a setting. A test reads the
package's syntax tree to assert the only function that touches the key is the one that
reads it.

`allowList` on the proposal answers before the request, with three values and not two:

| `known` | `allowed` | What it means |
|---|---|---|
| `true` | `true` | this host will restart it |
| `true` | `false` | it will not, and `setting` names the variable while `change` is the exact line to put in the agent's environment file with the names already there kept |
| `false` | — | the agent did not report a list at all, which is an older agent. **Unknown is not "no"**: the run is not refused for it, and the restart fails on the agent's own check if it turns out not to be allowed |

The list is capped at 64 names, sorted and de-duplicated on both sides, and a host that
reports more says so with `allowedServicesTruncated` — because a dropped name reads to the
console as a service this host will not restart, and an operator sent to widen a list that
already holds the service in front of them has been told the wrong thing.

### A database needs more care

For a service known to run a database, the proposal carries a `database` block and the
procedure carries a second approval. The block names the program, its data paths, whether
the data directory is unknown, the role of the site the node is in, and whether an operator
has confirmed the service.

`unknowns` is the point of it. Restarting a standby, a server in recovery, or one member of
a protection group can make a failure worse, and **this product reads none of those three
today**, so the block says so in those words rather than leaving a reader to assume the
check was made and passed. When the facts are unknown, it says they are unknown.

### The recovery record

`GET /api/v1/runbook-runs/{id}/record` is one recovery as a manager or auditor reads it:
what failed and since when, who asked and who approved and why, each step with its evidence
and how it ended, and the times. It takes `runbook-runs:read` and scope on every node the
run touched, and it serves JSON or, with `?format=csv`, CSV, through the same export path
the timeline uses — so it arrives in the same `{generatedAt, items, timezone}` envelope,
the record being the one item. Both formats are written from one structure, so the two can
never say different things; the CSV is the step table with the header facts repeated on
every line, because a spreadsheet reads one table and a reader filtering by step would
otherwise lose the header.

`subject` is what the run was asked for: the verdict, its evidence, the allow list and the
database block **as they stood when a person asked**, read once and never recomputed. A
record has to say what was decided on, not what is true now.

`times` has a field for each instant and then says which is which:

| Time | Clock | |
|---|---|---|
| `failureSeen` | server | when the product read the facts the run was asked on |
| `downSince` | **the node's** | what systemd said, absent for a unit that never ran |
| `requested` | server | always present |
| `approved` | server | |
| `firstAction` | server | when the first step that touches the host was sent |
| `provenRecovery` | server | when the last check of a run that succeeded passed. **Nil on any run that did not succeed**: nothing was proven |

`measured` names the times that were measured and `unknown` names what cannot be known and
why, in plain words. **When the failure began is not one of them.** The product reads a
node's services about every five minutes, so the failure began somewhere between the last
reading that said the service was running and the first that said it was not; where systemd
reported a time it is in `downSince`, on the node's own clock, and where the service was
already down when the agent was installed, even that window is unknown. A record that
showed a zero where it meant "nobody can say" would be worse than one that showed nothing.

Captured logs are bounded — 30 minutes and 200 lines for a recovery, 60 and 500 for a crash
loop — go through the redaction the product already applies, and are read under the log
permissions the product already has. The agent reads only the fixed sources in its own
allow list and there is no per-unit source among them, so the capture is the node's error
log for the window rather than the unit's own journal, and the step's name says which.

## Outbound addresses and credentials

The sections from here to the end are what the KloudView server does itself on a disaster
day, when the failed host does not answer and its agent cannot help: cut the power, record
two people's word, move traffic, and ask a service whether it answers. They share two
rules. An operator's guide to using them in order is
[Switching to the recovery site](disaster-switch.md).

### Outbound addresses

A management controller, a DNS server, a resolver, a webhook and a checked service are all
addresses an operator typed and this server dials. Every one goes through the same rules,
when it is written down and again when the connection is made.

Refused: unspecified (`0.0.0.0`, `::`), loopback, multicast, link-local, carrier-grade NAT
(`100.64.0.0/10`), broadcast, and `192.0.0.0/24`. The IPv4-mapped and NAT64 forms of those
are refused as the address they carry. **Private addresses are allowed by design**, because
a management controller lives on a management network. What is refused is every address that
would reach this server itself, its host's own link or a cloud metadata service. No setting
widens the list.

A name is resolved once and the connection goes to the address that was checked, so a
resolver cannot answer differently in between. **One refused answer refuses the whole name.**
No redirect is followed and no proxy from the environment is used.

A name that does not resolve at all is refused for a controller. A traffic switch and a
service check keep it, because names are one of the things that move on a disaster day.

### Credentials

A controller's login, a TSIG key, a webhook's token and a database login are files in
`KLOUDVIEW_CREDENTIAL_DIR` on the server's own host. A record holds a **reference**, which is
the file's name: 1 to 64 lowercase letters, digits, `_` and `-`, starting with a letter or a
digit. [Where the credentials live](disaster-switch.md#where-the-credentials-live) has the
contents of each kind and how to put one in place.

Nothing read from a file reaches an API answer, a log, an audit record, an export or an error
message. What the API says is the reference and whether it resolves:

```json
{"ref": "bmc-seoul", "resolves": false,
 "problem": "credential bmc-seoul is not in /etc/kloudview/credentials"}
```

**`resolves: true` says the file can be read. It does not say the file is right.** It means a
plain file, with an acceptable mode, no larger than 64 KiB. A login with no password in it, or
a certificate authority holding no certificate, resolves and fails on the day it is used.
For a controller, `POST .../check` is what proves the login works.

## Power fencing

Before a replacement server starts, somebody has to know the old one cannot write any more.
When the old one does not answer, its own agent cannot say so. **Power fencing** cuts the
server's power through its management controller, which is a separate computer, and says what
that proved.

| Route | Permission | What it does |
|---|---|---|
| `GET /api/v1/power-controllers` | `power-fencing:read` | The controllers of the nodes the caller may see |
| `GET /api/v1/power-controllers/{nodeId}` | `power-fencing:read` | One node's controller |
| `PUT /api/v1/power-controllers/{nodeId}` | `protection-groups:declare-authority` | Records or replaces it |
| `DELETE /api/v1/power-controllers/{nodeId}` | `protection-groups:declare-authority` | Removes the record |
| `POST /api/v1/power-controllers/{nodeId}/check` | `power-fencing:read` | Reads the power state once. Changes nothing |
| `POST /api/v1/power-controllers/{nodeId}/fence` | `power-fencing:fence` | Cuts the power and says what that proved |
| `POST /api/v1/power-controllers/{nodeId}/power-on` | `power-fencing:power-on` | Switches the server on |
| `GET /api/v1/power-controllers/{nodeId}/attempts` | `power-fencing:read` | What was asked of this node's power, newest first: see [what is kept](#what-is-kept-about-a-cut) |

Every route also needs the grant for the node itself. Recording a controller carries the same
grant as changing who may declare a disaster, because somebody who can repoint a controller
can decide which server gets switched off.

**`fence` acts at once, on a server that is running as readily as on one that is dead.** It
asks for no second person. Give the grant accordingly.

**It is refused on a host that may hold a protection group's live primary**, with `409` and the
attempt. That host is stopped by the group's own declared failover, which cuts the same power
itself. The refusal names the group, and says how to switch the server off by hand where that
cannot wait. See [whose live primary would this stop](dr-failover.md#whose-live-primary-would-this-stop).

### Management controllers

```json
{"kind": "redfish", "address": "bmc-r1n10.example.com", "systemId": "1",
 "verify": "ca", "caRef": "bmc-seoul-ca", "serverName": "bmc-r1n10.example.com",
 "credentialRef": "bmc-seoul", "note": "rack 12, slot 3"}
```

| Field | |
|---|---|
| `kind` | `redfish` or `ipmi`. Required |
| `address` | A host or an address with an optional `:port`, 443 when absent. No scheme and no path. Required, at most 253 characters. Write IPv6 in brackets, `[2001:db8::10]` or `[2001:db8::10]:443`; a bare `2001:db8::10` is taken as the address with the default port |
| `systemId` | Which server, on a controller that manages several, such as a blade chassis. At most 64 characters. Absent means the controller has exactly one, and one with more is not guessed at |
| `verify` | `ca` checks the certificate against an authority; `pin` accepts one certificate. Required |
| `caRef` | The credential holding the authority. Required with `ca`, cleared with `pin` |
| `pin` | `sha256:` and the 64 hex characters of the certificate's SHA-256. Required with `pin`, cleared with `ca` |
| `serverName` | The name on the certificate where it is not the address. With `ca` only |
| `credentialRef` | The credential holding the login. Required |
| `note` | At most 1000 characters |

**There is no way to record a controller whose certificate is not checked.**

A read adds `nodeId`, `nodeName`, `updatedBy`, `updatedAt`, `cutsPower`, `whyNoPower` where it
does not, and the state of `credential` and, with `ca`, of `authority`. Those derived fields
are not accepted back: a `PUT` that carries `nodeName`, `cutsPower`, `whyNoPower`,
`credential` or `authority` is `400 invalid_request`. A new record answers `201`, a replaced
one `200`, a delete `204`. The last write wins; there is no `409` for two people editing one
controller.

Neither file is read when the record is saved. Read `credential` and `authority` in the answer,
then run a check.

**Redfish acts. IPMI is recorded and never acted on.** An IPMI record is accepted in full, so
that the gap is on a screen, and carries `cutsPower: false`. Every power action through it
answers `409` with nothing sent. Reaching an IPMI controller means running `ipmitool`, which
takes its password on a command line or in its environment, and nothing here has been proven
against a real one. Record the server's Redfish controller instead, or cut the power by hand
and have two people say so.

### An attempt

`check`, `fence` and `power-on` take `{"reason": "...", "runId": "..."}` and answer with an
attempt. `reason` is required for `fence` and `power-on`, at most 1000 characters. `runId` is
optional, and is recorded as given: nothing checks that such a run exists.

```json
{"id": "fence-1767000664118000000", "nodeId": "node-r1n10", "action": "power.off",
 "outcome": "fenced",
 "identity": {"proven": true, "matched": "001b21aabbcc",
              "evidence": "the controller reports 00:1b:21:aa:bb:cc, which node-r1n10 has also reported"},
 "reads": [{"at": "2026-12-29T02:11:05Z", "state": "Off"},
           {"at": "2026-12-29T02:11:15Z", "state": "Off"}],
 "proven": ["the controller belongs to this server: ...",
            "the controller took the request to switch the server off hard",
            "the controller reported the power off twice, the last of them 10s after the request",
            "this server has said nothing for 2m4s, which is past the 30s this product calls a node offline"],
 "unproven": ["nothing read the server itself: ..."], "requestedBy": "sujin", "reason": "node-r1n10 does not answer",
 "startedAt": "...", "finishedAt": "..."}
```

`action` is `power.read`, `power.off` or `power.on`. A reading in `reads` with no `state`
carries an `error`: the controller did not answer.

| `outcome` | What it is |
|---|---|
| `fenced` | The controller reported the power off twice and the server went quiet. **The only one that says a replacement may start.** Nothing read the server itself, and `unproven` always says so |
| `unknown` | Everything that is not proof. A person decides what happens next |
| `refused` | Nothing was sent. Answered with `409` |
| `powered_on` | The controller reports the server on |

**A `409` from these three routes carries the attempt, not the usual `error` object.** The
reason is in `unproven`. It happens for an IPMI record, a credential that cannot be used, an
address the rules refuse, a controller that was not proven to belong to this server, a host that
may hold a protection group's live primary, and a request that could not be recorded first. A
controller that is down, slow or refuses the login is `200` with `unknown`.

### What is kept about a cut

Every attempt is a row in PostgreSQL, so a restart loses neither what a cut proved nor whether a
controller was ever proven.

**The request is recorded before it is sent.** `sentAt` is when. An attempt with a `sentAt` and no
`finishedAt` went out and has no recorded outcome: it is still under way, or KloudView stopped or
lost its database before the answer was written. It reads `unknown`, and `unproven` says the
controller may have carried it out. Nothing sends it again by itself. A `power.fence` step that was
interrupted this way comes to rest `unknown` after the restart and asks a person.

- **A request that cannot be recorded is not sent.** The answer is `409` and `refused`.
- **An outcome that cannot be stored proves nothing.** The answer is `unknown`, whatever the
  controller said.
- **What is dropped.** Each node keeps its newest reading, its newest attempt of each action and the
  newest 20 fences and power-ons. An attempt that belongs to a stored run is never dropped.
- `stepKey` ties an attempt to the procedure step that made it. One step makes one attempt.
- A server with no database keeps all of this in memory and loses it when it stops.

### What a fence proves

A fence is a hard power cut, never a shutdown, because a shutdown asks the operating system
that is not answering. It is `fenced` only when all four of these hold:

1. **The controller belongs to this server.** A network address (MAC) it reports is one the
   node's own agent has reported. A node that has never sent an inventory cannot be fenced,
   and nothing is sent to a controller that does not match.
2. **It read `Off` after the request.**
3. **It read `Off` again**, ten seconds later.
4. **The server itself has been silent for 30 seconds**, and has said nothing since the request.
   A server that has never had a heartbeat passes this.

A request the controller accepted is not on the list. It is recorded in `proven` as what it
is, and proves nothing about the power.

**The cut is always sent, including when the controller says the power is already off.** It
used to be skipped in that case, on the reasoning that a power-off whose answer was lost is
settled by reading the state rather than by sending it again -- which is true for a lost
answer, where something was done and only the answer is missing, and false here, where nothing
was done and the only reason for not doing it was the claim being tested. In that branch the
observation also recorded the request as accepted when none was made, and reused the reading
taken *before* the non-request as the first of the two taken after it. A controller reporting
`Off` about a machine that was running therefore produced a `fenced` verdict with no request
sent at all: measured live, with the standby promoted on it. A `ForceOff` to a machine that is
genuinely off changes nothing, so sending it costs nothing, and on a machine the controller is
wrong about it does the one thing a fence is for. A controller that refuses the cut leaves
`offAccepted` false and no proof follows, which is what a refused request has always meant.
`alreadyOff` is still recorded -- it is the difference between a host that had already gone and
one this run took down -- and it is not evidence. So a fence that came out `unknown` only
because the server had been heard a few seconds before is repeated safely once 30 seconds have
passed, and a server the controller reports **on** is cut, as it always was.

**A controller that shares its server's power supply cannot prove a fence.** It goes quiet when
the server does, and a controller that stopped answering reads exactly like a server that is off.
That is `unknown`, however likely it is that the server is off.

What `fenced` does not say: anything about a second server holding the same data, or that the
power will stay off. Somebody can switch the server on again a minute later.

`check` reads once and never answers `fenced`. **A check that finds the power off is
`unknown`**, because one reading is not a fence. It is audited, and only the newest is kept.

`power-on` is `powered_on` when the controller reads `On` ten seconds after the request. The
request and that reading share one 20-second limit, so a slow controller can leave a server that
did come on reading `unknown`. Run a check.

### Two people's word

When the power cannot be cut, or cutting it proved nothing, two people go and look.
`POST /api/v1/runbook-runs/{id}/fence-attestations` (`power-fencing:attest`) records one
person's word for one server in one run, and
`GET /api/v1/runbook-runs/{id}/fence-attestations?nodeId=` (`power-fencing:read`) reads where
that server stands. Both answer with the same body, the `POST` with `201`.

```json
{"nodeId": "node-r1n10", "state": "off", "method": "pdu",
 "checked": "outlet B14 on pdu-r12-b reads 0 W"}
```

`state` is `off` (its power is off) or `isolated` (it may still run, and can reach neither its
storage nor its network). `method` is `at-the-rack`, `pdu`, `switch-port`, `storage-fabric` or
`controller-console`. `checked` is required, at most 500 characters: the record is worth what
somebody can weigh afterwards.

```json
{"runId": "run-7", "nodeId": "node-r1n10", "attested": true, "proven": false,
 "words": "attested by 2 people, which is not proven: ...",
 "by": ["minho", "sujin"], "expiresAt": "2026-12-29T02:39:12Z",
 "attestations": [{"id": "attest-1767000552000000000", "runId": "run-7", "nodeId": "node-r1n10",
                   "state": "off", "method": "pdu", "checked": "outlet B14 on pdu-r12-b reads 0 W",
                   "by": "sujin", "at": "2026-12-29T02:09:12Z", "expiresAt": "2026-12-29T02:39:12Z"}],
 "counted": [{"id": "attest-1767000552000000000", "...": "the same shape"}],
 "validitySeconds": 1800, "wanted": 2}
```

**`proven` is always `false`.** It is in the answer so that no screen can show a person's word as
proof by accident.

- **Two different people.** The name is the signed-in account's and is not in the body. One
  person speaking twice corrects their own word.
- **Thirty minutes.** Each word runs out 30 minutes after it was given, and `expiresAt` is when
  the first of the two does. `expired` lists the ones that have. Where no word stands,
  `expiresAt` is `0001-01-01T00:00:00Z`.
- **One run and one server.** A word given in another run, or about another server, does not
  count, and a finished run takes none.
- `attestations` is every word on record, expired ones and corrected ones included: it is the
  history, for a screen that shows what each person checked.
- `counted` is the subset this verdict rests on -- the live, newest word from each person.
  Anything deciding whether these words are enough reads `counted`; reading `attestations`
  instead counts a word that ran out an hour ago, or somebody's corrected first attempt. A
  `fence.attested` step that asks for a particular `state` matches it against `counted` only.

An attestation finishes a `fence.attested` step and does nothing else. It never turns a fence
into `fenced` and never satisfies a `power.fence` step.

**A procedure is not a way round a grant.** `POST /api/v1/runbook-runs` is refused with `403
access_denied` when the procedure carries a `power.fence` step and the person asking does not
hold `power-fencing:fence` on every target, and the step itself refuses again when it runs, for
a run whose requester has since lost the grant. Somebody refused at
`/api/v1/power-controllers/{nodeId}/fence` is refused by both roads.

### Refusals

| Refusal | Why |
|---|---|
| `400 invalid_request` | a body that is not JSON or has an unknown field, or a reason over 1000 characters |
| `400 invalid_controller` | any field of the record outside the table above, or an address the rules refuse |
| `400 fields_required` | no reason for a fence or a power-on, no `checked` on a word, or no `nodeId` on a read of them |
| `400 invalid_attestation` | a `state` or `method` not on the list, or `checked` over 500 characters |
| `403 access_denied` | the grant is missing, or the node is outside the caller's scope |
| `404 not_found` | no such node, one that runs no services, no controller to delete, or no such run |
| `404 no_power_controller` | the node has no controller recorded |
| `409`, with an attempt | the action was refused and nothing was sent |
| `409 run_finished` | a word about a run that has ended |
| `502 attempts_unreadable` | what was asked of this node's power could not be read |
| `502 runs_unreadable`, `503 runs_unavailable` | the runs could not be read, or this server keeps no database |

### Audit

Each action is a `power-fencing` event with who, why, the outcome and what was and was not
proven. A fence inside a procedure is recorded as the person who asked for the run. Each word is a
`fence-attestation` event, whose `standing` reads `attested by a person, never proven by this
product`. A change to a controller is a `declare-authority` event, field by field.

## Who may declare a disaster

A protection group's `declarers` are the people and teams who may declare a disaster for it.
Declaring one, and the failover it authorises, are [below](#failing-a-protection-group-over).
**Being on this list is not a grant and a grant is not a place on this list.** A declaration needs
both, checked at the moment it is made. A single fence and a single traffic switch are held to
their own grants and ask nothing about a declaration, so being a declarer grants neither.

`GET /api/v1/protection-groups/{id}/declarers` (`protection-groups:read`) says where each of them
stands now, because a list is written months before the day.

```json
{"groupId": "pg-1767000000000000000", "groupName": "Core banking",
 "declarers": [{"kind": "user", "id": "user-1767000000000000000", "name": "Sujin", "mayDeclare": true},
               {"kind": "user", "id": "user-1767000000000000001", "name": "Minho", "mayDeclare": false,
                "reason": "this account is disabled, so Minho cannot declare until it is enabled again"},
               {"kind": "team", "id": "team-dba", "name": "DBA", "mayDeclare": true,
                "members": ["user-1767000000000000000"]}],
 "nobody": false, "authority": "declare-authority"}
```

`mayDeclare` is false, with a `reason`, for an account or team that is gone, a disabled account,
and a team with no active member. `members` lists a team's active members. **`nobody: true` means
no one on the list could declare today**, and an empty list reads the same.

Changing the list is part of writing the group, and needs `protection-groups:declare-authority`
beside the group's own grant. An edit that leaves the list as it was needs only the group's own.
Without the grant the write is `403 declare_authority_required`, and nothing in the group changes.

**The rule is that nobody adds themselves, and today it does not hold.** Adding yourself, or a team
you are in, is meant to be the same `403`. The check compares the account's `id` in the list with the
username of whoever is signed in. Those are different values for every account created in KloudView,
so the check never matches and the write goes through. Until that is fixed, whoever holds
`protection-groups:declare-authority` can put themselves on the list. Give the grant to people you
would accept there, and read the `declare-authority` audit events.

The rule would not cover a team already on the list either. Whoever holds `teams:update` can put
themselves in it.

A change is a `declare-authority` audit event beside the group's own. The route's refusals are
`404 not_found` for no such group and `403 access_denied` for one outside the caller's scope.

## Failing a protection group over

Bringing a whole protection group up somewhere else: one person declares, a second approves, and
the procedure the plan generated is started against the declaration that authorises it. [Failing a
protection group over](dr-failover.md) is the operator's guide and the place the procedure itself
is explained. This section is the fields.

Two rules shape every route here, and both are enforced by the server rather than asked of the
caller. **Nothing on the recovery side is promoted, given an address or given traffic until every
server that could still be writing has been stopped from writing.** And **nobody approves without
naming the loss they were shown.** A client cannot opt out of either, and a hand-written runbook
meets the same refusals.

Every declaration route needs a database. On a server with none they are `503 no_store`: a
declaration authorises a failover against real hosts and must outlive a restart, so it is refused
rather than kept somewhere it could be lost.

### The plan

`GET /api/v1/protection-groups/{id}/failover-plan` (`protection-groups:read`) is the dry run. It
changes nothing, and it answers every question that can be answered without touching a host.

`?kind=` is `failover`, `planned-switch` or `failback`, and defaults to `failover`. Anything else is
`400 invalid_kind` naming the three. A failback runs the other way round: what was the recovery side
is the side that gets fenced.

The body is the plan, plus `steps` in the shape the run screens already read, plus `declaration`
where one is live for this group, so the page that shows the plan also shows what authorises it.

| Field | What it is |
|---|---|
| `fenceable`, `notFenceable` | whether every server that could still be writing can be stopped from writing. **False means there is no procedure at all**, and `notFenceable` says why in words. `procedure` is empty |
| `runnable` | fenceable, and no blocking gap left open |
| `primarySideNodes`, `recoverySideNodes` | the member nodes on each side, sorted |
| `targetIds` | every node a step would touch. The caller needs `runbook-runs:create` on all of them |
| `fenceRequired` | the servers that have to be settled before anything may write. The engine holds every write behind this list, read from the run's own record |
| `procedure` | the generated steps, in order |
| `states` | one entry per step: `after` is where the group is if the run stops there, `safe` and `unsafe` what may and may not be done from that state, and `noUndo` marks the step past which there is no simple way back |
| `gaps` | below |
| `loss`, `rtoMinutes`, `rpoMinutes` | what would be lost, and what the group committed to |
| `dependsOn` | each group this one needs first, with `ready` and a `reason` where it is not |
| `byHand` | the whole procedure as numbered instructions somebody can follow with no KloudView at all, because KloudView may be on the site that was lost |

### What stands in the way

A gap is one thing this plan cannot do or cannot check, and what would close it. Every gap carries a
`close`, even where it is "nothing here can close this", because a gap with no next step is a screen
that tells somebody off.

`severity` is `blocking` or `warning`, and it belongs to the occurrence rather than to the code.
The same code arrives at either severity depending on what is missing. A controller nobody has
proven is a `warning`; a controller whose login cannot be read is `blocking`, because that fence
will be refused on the night.

`standing: true` says this gap is on every plan of its kind for ever, because it states something
this product does not read or does not do rather than something an operator left undone. It is shown
like any other gap and it is not what a readiness verdict is made of: counted, every group in the
fleet would read `needs-work` on `failover-path` for good and be told to close something nobody can
close. Three gaps carry it -- `capacity-unknown`, which no reading here answers;
`address-held-on-the-old-side`, which this product will not close by removing an address it did not
add; and `nobody-told`, because no step of a generated plan sends a message. Whether the recovery
side can carry the load is answered instead by whether the group has actually been switched over,
which is the item beside it.

| `code` | What it means |
|---|---|
| `no-recovery-site` | the group has no recovery site, so there is nowhere for it to come back |
| `no-members` | the group has no member services, or none on a node at one of the two sides |
| `member-site-unknown` | a node carrying a member is in neither site. A failover that guessed which side a node was on could fence the wrong one |
| `cannot-fence` | a step would get round the rule against two writers, or fewer than two people hold the grant to attest |
| `actuator-missing` | the node has no actuator, is not managed by an agent at all, or its agent does not record a step before running it |
| `actuator-unreported` | the node has an actuator and has not said what its declaration allows |
| `action-not-declared` | the host will not hold a member down, or will not promote a cluster, and the refusal says why |
| `cluster-identity-unknown` | the cluster's own system identifier has not reached this server, and a promote names it |
| `standby-unknown` | the cluster does not say it is a standby, or the group declares nothing that replicates onto the side it would come up on |
| `standby-behind` | how far behind the copy is, in the loss summary's own words |
| `no-loss-unprovable` | a planned switch of this group cannot be shown to lose nothing, because nothing says its primary waited for the standby. Warning, and only on `planned-switch`: a failover is not a promise that nothing is lost. It is said here and not only at the step because the step runs after the fence |
| `standby-not-connected` | the standby is not connected to its primary, so how much was written after it was cut off cannot be known |
| `controller-unproven` | no controller is recorded, or it has not been proven to answer and to belong to this server, or its login cannot be read |
| `no-declarers` | nobody on the group's list could declare today |
| `address-not-declared` | the host declares no service address, so the plan adds none |
| `address-ambiguous` | the host declares more than one and nothing says which is this group's. **An address this product guessed at is an address two hosts could end up holding** |
| `address-held-on-the-old-side` | the host being stopped declares the same service address the recovery side would take, and no step takes it off that host |
| `traffic-unset` | the group has no traffic settings, so nothing here moves customers |
| `no-service-check` | no check asks the side the group would come up on, so the run has no step that proves the service and no recovery time |
| `engine-has-no-promotion` | the data is protected by MySQL or MariaDB replication, which this product does not promote |
| `rebuild-required` | the cluster is not a standby of the side the group is on now, so there is nothing here to promote |
| `capacity-unknown` | whether the recovery side can carry the real load is not known. Always a warning, and never absent |
| `kloudview-on-this-site` | KloudView itself runs at this group's primary site |
| `dependency-not-ready` | a group this one depends on is not where it needs to be. **Blocking** |
| `nobody-told` | **nothing in the plan tells anybody the switchover is happening.** Notification on this server is wired to readiness alerts only; no step a plan generates is a notify step, and the `notify` operation a hand-written procedure can carry checks that its routes exist and sends to none of them. Always a warning, and never absent |

### Declaring

`POST /api/v1/protection-groups/{id}/declarations` (`protection-groups:declare`) takes
`{"event": "...", "observed": "...", "why": "...", "drill": false}`. A drill says `DRILL` in
`drillWords`, on every screen, in every message and in every record, for ever.

The declaration pins the evidence, the expected loss, `fenceRequired` and `targetIds` as they are
now. A declaration that only named the group would authorise whatever the group happened to say when
somebody started the run. It stands for **30 minutes**.

`event` of `planned-switch` is the one event that is not a disaster. It is declared through this
same path so that the approval, the record and the fence are the same for both, and it is carried
out as a `planned-switch`.

`event` of `come-home` is the way back, after somebody has rebuilt the old primary as a standby of
the side that took over. It is carried out as a `failback`, it is the only event that authorises
one, and a failback is the only thing it authorises -- starting any other kind under it is refused
as `wrong_kind`, and so is starting a failback under any other event. It is a declaration of its
own, with its own approval by a second person, because the sides have swapped since the first one:
the host to be stopped is the one now serving customers, and the data to be careful of is what was
written after the switch. Every event and the kind it is carried out as:

| `event` | carried out as |
|---|---|
| `server-lost` | `failover` |
| `site-lost` | `failover` |
| `planned-switch` | `planned-switch` |
| `come-home` | `failback` |

A declaration is **spent** when the run it authorised finishes, whatever that run's outcome, and a
spent declaration authorises nothing further. Until a declaration is spent it is live, and a group
holds one live declaration at a time -- so the spending is what lets a group be declared again at
all. A group that has been recovered once and whose declaration never lapsed would be the one group
nobody could declare anything for, with the way home refused by the record of the way out.

A run in `needs_person` has not finished, so its declaration stays `started` until a person has the run
go on or stops it.

The answer carries `secondsLeft` beside `expiresAt`, because the one question somebody under
pressure asks is how long they have, and working it out from two timestamps at three in the morning
is how mistakes happen. It also carries `mayApprove`, `mayWithdraw` and `mayStart` for the caller
right now, each with a refusal where they may not, so a console does not keep a second copy of these
rules. `evidenceChanges` is what has moved since the declaration was approved, read at this request.

| Refusal | When |
|---|---|
| `403 not_a_declarer` | the caller is not on the group's list **at this moment**. A declarer who has left, or whose account is disabled, is not a declarer |
| `400 invalid_declaration` | the declaration does not say what was seen. An account of what was seen is the first thing an examiner asks for |
| `409 cannot_be_fenced` | nothing could stop this group's servers writing. There is no procedure to authorise |
| `409 already_declared` | somebody else's declaration stands. The message names them and says to approve theirs rather than declare again, because that is what makes this two people |

### Approving, and the loss figure

`POST /api/v1/disaster-declarations/{id}/approve` (`protection-groups:approve-declaration`) takes
`{"why": "...", "acknowledgedLossSeconds": 42}`.

The second person has to be somebody who could have declared this themselves, so the group's list is
checked again here. `declare` and `approve-declaration` are two grants because the whole of this step
is that one account cannot be both people, and a product that guarded them with one grant would be
relying on nobody holding it twice. An approval with no `why` is `400 fields_required`: an approval
with no words is a second button press and not a second judgement.

**`acknowledgedLossSeconds` is required, and it is checked against what the declaration says.** The
figure travels back so that an approval is tied to a reading. Without it a console that failed to
render the loss, or rendered a stale one, would collect an approval of a loss nobody saw. Send `-1`
where the page said the loss could not be known. The refusal is `409 loss_not_acknowledged` in three
cases, each naming both figures:

- the field is absent. An approval that does not name the loss is not an approval of it
- a figure was sent where the loss cannot be read from the evidence, or `-1` was sent where the
  evidence does place a recovery point
- the figure no longer matches. The evidence moved while the approver was reading it, and they are
  asked to read it again

On approval the window shortens from 30 minutes to **15**. Whoever approved read evidence that was
new, and a quarter of an hour later it is not. The other refusals are `409 cannot_approve` with the
reason, which covers the declarer approving their own declaration, and `409 declaration_changed`
where somebody else acted on it first.

### Withdrawing

`POST /api/v1/disaster-declarations/{id}/withdraw` (`protection-groups:declare`) takes an optional
`{"why": "..."}`. It is one request until the first host is touched and `409 cannot_withdraw` for
ever afterwards, which the refusal says in words. There is nothing to withdraw once a fence has run.

### Reading them

`GET /api/v1/disaster-declarations` (`protection-groups:read`) lists them, `?groupId=` narrows and
`?limit=` caps; a bad limit is `400 invalid_limit`. `GET /api/v1/disaster-declarations/{id}` is one.
Anything whose window has closed is aged out before either answers, so nothing is ever approved or
started against a record this server had not got round to expiring. **A list does not re-read the
fleet's evidence**, because reading it once per row would make a screen somebody opens at three in
the morning the slowest thing in the product. One declaration does.

### Starting it

`POST /api/v1/protection-groups/{id}/failover` (`runbook-runs:create`) takes
`{"declarationId": "...", "kind": "failover", "reason": "...", "planFingerprint": "..."}` and
answers the created run.

**`planFingerprint` is the procedure the person was shown.** If the plan has changed since, because
a host's actuator declaration arrived, a controller was proven, or a standby became a primary, the
start is refused with `409 plan_changed` and they read it again. A failover that silently ran a
different procedure from the one on the screen is the one mistake this route will not make. An empty
or absent fingerprint skips the comparison, which is the by-hand case; send the one you read.

The declaration is named rather than looked up, so that whoever starts a failover is starting the one
they read. It is spent on this run afterwards.

| Refusal | When |
|---|---|
| `404 not_found` | no declaration of that id authorises a failover of **this** group. A failover is started from a declaration two people have been through, and never from a group on its own |
| `409 cannot_start` | the declaration is not approved, is withdrawn, is spent, or its window has closed |
| `409 wrong_kind` | the declaration's event and the `kind` asked for disagree. The message names both |
| `409 cannot_be_fenced` | as for the declaration |
| `409 plan_blocked` | a blocking gap is still open. The body carries `gaps` beside the error |
| `409 run_refused` | the run's own prerequisites refuse it. The body carries `refusals` |
| `403 access_denied` | the caller lacks `runbook-runs:create` on a node the plan touches, or the grant for a server step in it. **A procedure is not a way round a grant**, the power fence included |

### The record

`GET /api/v1/runbook-runs/{id}/failover-record` (`runbook-runs:read`, and the group's own read) is
the page. `GET /api/v1/runbook-runs/{id}/failover-record.txt` is the same reading as **plain text,
not JSON**, with `Content-Disposition` naming the run and its drill marking so a folder of these
cannot have a drill filed as the real thing. Both come from one reading, so what somebody signs and
what they send an examiner cannot differ. It is text rather than a PDF because it has to be readable
on a laptop at a recovery site with nothing installed on it.

A run that is not a group's failover is `400 not_a_failover`, which says to read the run itself.

| Field | What it is |
|---|---|
| `twoPeople` | whether two different accounts decided this. The single question an examiner asks first, answered rather than left to be worked out from two name fields |
| `fences`, `proven`, `attested`, `unsettled` | every server that could have been writing and how each was settled. `how` is `fenced`, `attested`, `held`, or empty where nothing settled it. **The three are kept apart**, so a reader never has to guess whether a server was measured off or vouched for. `unsettled` should be empty, and a record that shows one is the most important thing on the page |
| `timing` | `declaredAt`, `approvedAt`, `startedAt`, `firstFenceAt`, `promotedAt`, `provenAt`, and `seconds`, which is the measured recovery time. Nil where either end is missing, and the record says which end it has not got rather than reporting a figure from one |
| `timing.proofNotAsked` | `true` where the run held no step that asks the service, because no service check was written for the side it came up on. `provenAt` is then absent because nobody asked |
| `timing.cannotPlace` | which of `firstFence`, `promoted` and `proven` this record **cannot place**, because the step that would have set the moment was sent and never answered. A missing moment otherwise means it never happened; these are the ones where nobody can say. The printed record reads `(not known -- the step was sent and never answered; read the host)` against them rather than `(never)`, because `(never)` is a claim, and on the promote it is the claim that invites a reader to stop looking at the one host they have to go and read |
| `loss`, `measuredLossSeconds`, `rpoMinutes`, `withinRpo` | what the declaration said would be lost, and what the position check read just before the promote. **The second is the figure reported against the recovery point**, because it is the one taken at the moment it mattered |
| `steps` | every step with its outcome, evidence, how long it took, and `person` where a person had to answer. The minutes a recovery spends waiting for a person are the minutes an examiner asks about. `person` is true for an approval, for a step somebody answered (`observedBy`), for one left `unknown`, and for one a person asked to be sent again — not for the outcome the engine writes into `decision` for every step that finishes |
| `target`, `pointCeiling` | what the figures are held against: see [Reports to hand over](#reports-to-hand-over). `pointCeiling` is `ceiling` for the data lost, null where the document gives no figure |
| `parts`, `notRehearsed` | which parts of a recovery this run carried out, the way home included, and what no run recorded here can show |
| `startedBy`, `finishedAt`, `nextDue`, `wayBack` | who started the run, when it ended, when the next switch falls due counted up to this one, and the run that took the group home |
| `obligations` | the yearly obligations of the group's own profile, each with `counts`, `reasonCode` and the reason. A drill counts only where it stands as a proof, and only towards the real switch: 전자금융감독규정 제24조제1항 lets the emergency drill include it, which is `may-include` and not a count. **A drill counts; a real disaster does not**, because a company that reported its disaster as its yearly exercise would be reporting something it did not choose to do |
| `unknowns` | everything this record cannot say, in one list. **Never empty** |

The recovery time is measured by one clause, carried on the record as `article`, `articleText` and
`articleEnglish` so an export needs nothing else:

> 재해복구시스템의 복구시간목표(RTO, Recovery Time Objective)는 재해 선포한 시점부터 재해복구시스템을 가동한 후 핵심 기능이 정상임을 확인한 시점까지로 한다.

From the **declaration** to the service being **confirmed normal**. Not from the outage, and not to
the promote. That is why a declaration carries a timestamp of its own and why the last generated step
asks the service from outside every host: those are the two ends of the measurement.

**`articleNote` says whether that clause governs this group or is quoted at it.** 행정기관 및
공공기관 정보시스템 안정성 고시 binds 중앙행정기관등 (제2조제1호), and a commercial bank is not one of
them. For a group on the finance profile the clause is quoted as the definition of how a recovery
time is measured, which is the only place either document fixes where the measurement starts and
stops, and not as the rule that binds the group. A record that cited a public-sector 고시 at a bank
without saying so is a record an examiner is right to question.

What binds a financial institution is 전자금융감독규정 제23조제9항, which fixes a limit without
defining the endpoints. It reaches the record as `ceiling`, separately from the operator's own
objective. `ceiling.met` is whether the measured time came inside it, and **`ceiling.objectiveAllowed`
is whether the objective the operator wrote down is itself inside it**. False there is a finding
about the group's own paperwork rather than about this failover, and it is reported either way: an
operator who wrote down five hours for a core business function has written down a number the
regulation does not allow, and a record that said "within RTO" against it would be the product
helping somebody fail an examination.

## Traffic switch

A protection group may carry one **traffic switch**: how its traffic is moved off the failed
site, written down and reviewed before the day it is used. It is a webhook, an RFC 2136 DNS
update, or both. **What it did is read by asking the resolvers the operator declared, and from
nothing else.** A DNS server can accept an update and go on answering with the old address.

| Route, under `/api/v1/protection-groups/{id}` | Permission | What it does |
|---|---|---|
| `GET /traffic-switch` | `protection-groups:read` | The switch, its credentials and its attempts |
| `PUT /traffic-switch` | `protection-groups:declare-authority` | Writes it down or replaces it |
| `DELETE /traffic-switch` | `protection-groups:declare-authority` | Removes it and every attempt recorded against it. Refused while one is open |
| `POST /traffic-switch/switch` | `protection-groups:switch-traffic` | Sends it, then looks |
| `POST /traffic-switch/observe` | `protection-groups:switch-traffic` | Looks, and sends nothing |

Saying where traffic goes and moving it are two grants, and `protection-groups:update` carries
neither.

### Writing it down

```json
{"note": "the Seoul row moves to Busan",
 "dns": {"server": "192.0.2.53:53", "zone": "example.com", "tsigRef": "tsig-core",
         "records": [{"name": "core.example.com", "type": "A", "value": "203.0.113.10", "ttl": 60}],
         "resolvers": ["198.51.100.53", "198.51.100.54"], "timeoutSeconds": 5},
 "webhook": {"method": "POST", "url": "https://lb-api.example.com/v1/failover",
             "trustMode": "ca", "caRef": "lb-ca",
             "headers": [{"name": "Authorization", "credentialRef": "lb-token", "field": "token"}],
             "bodyTemplate": "{\"group\":\"{{group.name}}\",\"records\":{{json.records}}}",
             "timeoutSeconds": 10}}
```

One of `dns` and `webhook` is required. `note` is at most 1000 characters.

| `dns` | |
|---|---|
| `server` | Where the update is sent, `host` or `host:port`, port 53 when absent |
| `zone` | The zone the records are in |
| `tsigRef` | The credential holding the TSIG key. Required: an unsigned update is never sent |
| `records` | 1 to 32. `name` inside the zone and no wildcard, `type` `A` or `AAAA`, one `value`, `ttl` 0 to 86400. One entry per name and type |
| `resolvers` | 1 to 8, asked for the result. Name the ones clients really use, not the server the update goes to, which would only agree with itself |
| `timeoutSeconds` | For each exchange, up to 60. 5 when absent |

**The update replaces every address the name has with the one given.** A name clients should find
at two addresses cannot be moved this way, and one that answers with two never reads as moved. The
new `value` is not held to the outbound address rules, because this server never dials it.

| `webhook` | |
|---|---|
| `method` | `POST` or `PUT` |
| `url` | `https://`, or `http://`, with no login in it. **A `headers` entry over `http://` is refused**: nothing authenticates the far end, and the credential would cross the network as typed. A plain http webhook that names no credential is allowed |
| `trustMode` | Required for `https`: `ca` with `caRef`, `pin` with `pin`, or `system` for this host's own authorities |
| `serverName` | The name on the certificate where it is not the URL's. Has no effect with `pin` |
| `headers` | At most 8. Each takes its value from one `field` of one credential, never from the record. `Host`, `Content-Type` and the other transport headers are refused |
| `bodyTemplate` | At most 8192 characters and must make valid JSON. Absent sends the whole payload |
| `timeoutSeconds` | Up to 60. 10 when absent |

A template may use `group.id`, `group.name`, `group.tier`, `group.coreBusinessFunction`,
`primarySite`, `recoverySite`, `switchedAt`, `title`, `text`, `message`, `json`, `json.group` and
`json.records`.

A new switch answers `201` and a replaced one `200`; the last write wins. The TSIG key and the
certificate authority are read when the switch is saved. **A header's credential is not**, so
look at `credentials` in the answer. A file read by a header may hold only the fields that
headers of this switch name.

A read adds `credentials`, `attempts` (newest first, up to 50 finished ones), `openAttempt` where
there is one, `outcomeNames`, `groupId` and `updated`. The first four are not accepted back in a
`PUT`. Names come back in lowercase with a trailing dot.

### What an attempt says

`switch` and `observe` both answer `200` with an attempt, **whatever the outcome was**.

```json
{"id": "ts-1767000000000000000", "groupId": "pg-1767000000000000000", "outcome": "unknown",
 "summary": "the update for core.example.com was accepted and whether it took effect is unknown: 198.51.100.54 still answers core.example.com with 192.0.2.10, which it may be holding from before the update for another 4 minutes; look again after that",
 "dns": {"server": "192.0.2.53:53", "zone": "example.com.", "accepted": true, "rcode": "NOERROR", "answerLost": false,
         "records": [{"name": "core.example.com.", "type": "A", "value": "203.0.113.10", "ttl": 60,
           "oldValues": ["192.0.2.10"], "oldTtlKnown": true, "oldTtlSeconds": 240, "oldTtlFromZone": true,
           "oldTtlSummary": "clients may keep the old address for up to 4 minutes: that is the TTL this record carried before the update",
           "observations": [{"resolver": "198.51.100.53", "at": "...", "values": ["203.0.113.10"], "agrees": true, "summary": "..."},
                            {"resolver": "198.51.100.54", "at": "...", "values": ["192.0.2.10"], "agrees": false, "problem": "...", "summary": "..."}],
           "outcome": "unknown", "summary": "..."}]},
 "settledFromOutside": false, "startedBy": "sujin", "startedAt": "...", "sentAt": "...", "finishedAt": "..."}
```

| `outcome` | What it is |
|---|---|
| `took-effect` | Every name answered with exactly the new address at every declared resolver |
| `did-not-take-effect` | Every name answered at every resolver, and with something else, and the webhook, where there is one, was answered and did not accept |
| `unknown` | Everything else: a resolver that did not answer, resolvers that disagree, an old answer still inside its TTL, a webhook that was accepted, and **anything that was sent and never answered** |

`took-effect` says what those resolvers answered at that moment. It does not say that any client
has moved, or that anything answers at the new address: that is a
[service check](#service-checks). `accepted` and `rcode` are what the DNS server said, and are
never the verdict.

**`oldTtlSummary` answers "how long may clients keep the old address".** The only honest answer is
the TTL the record had before the update. Where the zone's own server would not say, it is the most
a resolver still held, which is a lower bound and is labelled one. Where the name did not resolve
beforehand it is unknown. The new `ttl` is never offered instead. A TTL of 0 is `oldTtlKnown: true`
with no `oldTtlSeconds`.

**A webhook never proves traffic moved.** A 2xx says the far end received a request, so a switch
that has a webhook never answers `took-effect`, even when every name did. Read `dns.records` for
the names.

**A request that was sent and never answered is `answerLost: true` and `unknown`,** on
`webhook.answerLost` or `dns.answerLost`. It is not `did-not-take-effect`: the far end holds the
request and may have carried it out, and nothing visible from here tells that apart from a request
that never arrived. A request that never left -- no connection, a certificate this server would
not accept, a redirect it would not follow -- is not a lost answer, because nothing is in flight.

The webhook is sent after the DNS update whether or not the update was accepted.

### Looking again

`observe` asks the resolvers and sends nothing.

It carries the window the last send read: `sentAt` and each record's `oldValues`, `oldTtlSeconds`
and `oldTtlSummary` come from the newest attempt that sent anything, whenever that was. So a look
taken while clients may still hold the old address answers `unknown` and says how long is left,
rather than reporting a failure about a switch that worked a minute ago. Once that window has
passed the same answer is `did-not-take-effect`.

A look on a group that has never sent a switch claims no window: `oldTtlKnown` is false, and what
it reports is simply what the names answer now.

### A lost answer

Every credential is read before anything is sent, so `400 traffic_switch_refused` means nothing
left this server. Then the attempt is opened, with what each name answered a moment before in it,
the update is sent once, and the resolvers are asked.

**An attempt whose answer was lost stays open.** Nothing more is sent, the outcome is `unknown`, and
`summary` says the far end may have carried the request out. While it is open:

- another `switch` is `409 traffic_switch_in_flight`,
- a `DELETE` is `409 traffic_switch_in_flight` as well, because the open attempt is the only record
  saying an update may be in flight,
- `observe` settles it by resolving the names, with `settledFromOutside: true`. A switch with no
  DNS half has nothing to resolve, so `observe` closes it as `unknown` and says why.

One limit remains. Attempts ride the state snapshot, which is written every five seconds, so a
machine that loses power inside that window comes back with no record of the attempt and refuses
nothing. A process that is restarted, or a request that was cut off, is covered; a power cut in
those few seconds is not. Before you send a switch after an unplanned stop, `observe` first.

### Refusals

| Refusal | Why |
|---|---|
| `400 invalid_request` | a body that is not JSON or has an unknown field |
| `400 fields_required` | neither `dns` nor `webhook`, or no `server`, `records` or `resolvers` |
| `400 invalid_note`, `400 invalid_timeout` | a note over 1000 characters, or a DNS limit outside 0 to 60 seconds |
| `400 invalid_webhook` | any `webhook` field outside the table above, a certificate authority that cannot be read, or an address the rules refuse |
| `400 invalid_body_template` | a template over 8192 characters, naming an unknown variable, or that does not make JSON |
| `400 invalid_zone`, `400 invalid_record`, `400 invalid_resolver` | a zone, record or resolver outside the table above, or listed twice |
| `400 invalid_tsig` | no `tsigRef`, a key that cannot be read, or an algorithm that is not HMAC-SHA224, 256, 384 or 512 |
| `400 invalid_address` | a DNS server or resolver with a bad port, or at an address the rules refuse |
| `400 traffic_switch_refused` | on `switch`, a credential could not be read, or it would have travelled over plain http; nothing was sent |
| `403 access_denied` | the grant is missing, or the group is outside the caller's scope |
| `404 not_found` | no such group, or it has no traffic switch |
| `409 traffic_switch_in_flight` | on `switch` or `DELETE`, an attempt is still open; settle it with `observe` |

Every change is a `traffic-switch` audit event, field by field, and so is every switch and look,
with its verdict in `outcome`. The event's own result is `succeeded` whatever the verdict was.

## Service checks

Until this, the only answer the product had to "is the service back?" was the node's own
agent reporting a listening socket. A port being open is not a service answering: a process
can hold a socket and never reply, a database can be up and refuse every write, and an agent
reporting at all means the node it runs on is the node that was supposed to be dead. A
**service check** is a person writing down how a service can be proved to answer, and the
KloudView server going and asking, over the network, from outside the node.

`GET /api/v1/service-checks` returns `{"items": [...]}`, `[]` when none exist, filtered by
`?nodeId=` and `?service=`, or by `?groupId=` for every check of a protection group's
members. `POST`, `PUT /api/v1/service-checks/{id}` and `DELETE /api/v1/service-checks/{id}`
take and return the same body; a delete answers `204`. `POST /api/v1/service-checks/{id}/run`
takes one reading now and returns it.

The grants are `protection-groups:read` for reading a declaration and for taking a reading,
and `protection-groups:update` for writing, changing or deleting one — plus, in every case,
the grant for the node the check names. Writing one is `:update` because the address it names
is the address this server will dial. Taking a reading is `:read` because a reader can only
ask for an address somebody with `:update` already wrote down; what keeps a reader from
turning it into load is the bound on how many readings run at once, not a permission.

```json
{"id": "sc-1767000000000000000", "nodeId": "node-r1n10", "service": "postgresql.service",
 "name": "accepts writes", "kind": "postgresql",
 "address": "192.0.2.10", "port": 5432, "timeoutSeconds": 10,
 "note": "the front-office database; the console reads from the replica",
 "database": {"database": "kloudview", "credentialRef": "pg-check",
              "clientCertificateRef": "pg-check-cert",
              "trust": {"mode": "ca", "caRef": "pg-ca", "serverName": "db.example.com"}},
 "disabled": false,
 "credentials": [{"ref": "pg-check", "resolves": true},
                 {"ref": "pg-check-cert", "resolves": true},
                 {"ref": "pg-ca", "resolves": false,
                  "problem": "credential pg-ca is not in /etc/kloudview/credentials"}],
 "groupId": "pg-1767000000000000000",
 "createdAt": "...", "updatedAt": "..."}
```

`kind` is `postgresql`, `mysql`, `http` or `tcp`, strongest evidence first.

A check belongs to **the service on the node**, not to the protection group. How to prove that
the database on node-r1n10 answers does not stop being true because somebody reorganised which
group that node fails over with, and the permission to write one is already decided per node.
`groupId` is derived on every read, never stored, and a group's checks are its members'
checks. One service carries at most 4 checks, each with a name of its own, because "the second
postgresql check" is not something anybody can act on at three in the morning.

`address` goes through the same rules every outbound call on a disaster day goes through (see
[Outbound addresses](#outbound-addresses)): loopback, link-local, carrier-grade NAT,
multicast, broadcast and 192.0.0.0/24 are refused, RFC 1918 is allowed by design, and a name
is resolved once and the connection pinned to the address that passed. A name that resolves to
a refused address is `400 invalid_address` naming both the name and the address. A name
nothing answers for yet is **kept**: on a disaster day the name is one of the things that
moves, so refusing the declaration would refuse exactly the check a failover needs. The rules
are applied again when the connection is made.

`timeoutSeconds` bounds the whole reading — dial, handshake, query and all — from 1 to 30,
default 5. This server takes at most 4 readings at once, and never two of one check at once,
so a procedure walking a group of fifty services cannot become a load generator against a
database that is still replaying its log.

`disabled: true` is a check kept but not run. A gap an operator has recorded is better on the
screen than deleted, and a reading of a switched-off check is `unknown`, never a pass.

An `http` check carries `http`:

```json
{"method": "GET", "path": "/healthz", "acceptStatus": [200],
 "bodyContains": "\"status\":\"ok\"",
 "trust": {"mode": "ca", "caRef": "service-ca", "serverName": "app.example.com"}}
```

`method` is `GET` or `HEAD` and nothing else: a check is a read, and this server does not POST
into a customer's service to find out whether it is up. `acceptStatus` defaults to `[200]`, at
most 8 codes. `bodyContains` is up to 256 characters; **without it the body is not fetched at
all**, which is what makes a check against a load balancer's canned 200 worth so much less. A
`HEAD` with `bodyContains` is refused: a HEAD asks for no body. `trust.mode` is `ca`, `pin`,
`system`, or absent for a check that uses no TLS. There is no mode that skips the check. A
check with no trust mode reaches the service over plain HTTP, which is allowed because a
bank's internal service often answers that way and refusing to check it would keep the gap off
the screen — and every reading taken that way says in so many words that nothing authenticated
who answered.

A `postgresql` or `mysql` check carries `database`. A `postgresql` check must name the
database to connect to and a `mysql` one must not. A block that belongs to another kind is
refused rather than ignored, because an ignored block is an expectation the operator believes
is being checked. `credentialRef` is required and names a file in
`KLOUDVIEW_CREDENTIAL_DIR` holding `username =` and, where the database asks for one,
`password =`. The authentication shapes, in the order to prefer them:

1. **the database's own host-based rules.** The credential names a user and no secret at all,
   and `pg_hba.conf` decides, by this server's address, whether it may connect. Nothing this
   server holds can be stolen from it.
2. **a client certificate**, named by `clientCertificateRef`, a credential holding the
   certificate and its private key, for `pg_hba.conf`'s `cert` method. Still no password.
3. **a password.** Refused with `invalid_database` where the check uses no TLS, because the
   password would cross the network in the open. **That is decided when the check is saved and
   not again when it runs**, so do not add a password later to the file of a check that uses
   no TLS.

The role the check connects as needs **nothing beyond the right to connect**: every reading it
takes is a server setting, not a table. A credential that can write to a bank's database is a
much larger thing to hold than one that can ask two settings.

A `tcp` check carries nothing. It opens a connection and reads nothing but whether it stayed
open.

### What a reading says

`POST /api/v1/service-checks/{id}/run`:

```json
{"checkId": "sc-1767000000000000000", "nodeId": "node-r1n10",
 "service": "postgresql.service", "name": "accepts writes", "kind": "postgresql",
 "target": "192.0.2.10:5432", "outcome": "answered",
 "summary": "PostgreSQL 17.2 at 192.0.2.10:5432 answered as a primary whose sessions are not read-only",
 "proven": ["this server connected to PostgreSQL 17.2 at 192.0.2.10:5432, authenticated, and ran one read",
            "the session it was given is not in recovery and is not read-only, so a write in that session would not be refused for either of those two reasons"],
 "notProven": ["no write was attempted, and none will be: ...", "..."],
 "readings": [{"name": "inRecovery", "value": "false"},
              {"name": "transactionReadOnly", "value": "off"},
              {"name": "serverVersion", "value": "17.2"}],
 "startedAt": "...", "finishedAt": "..."}
```

`outcome` is three-valued, for the same reason every other verdict in this product is: a bank
cannot act on "probably".

| `outcome` | 한국어 | What it is |
|---|---|---|
| `answered` | 응답함 | It answered as the declaration expects |
| `not-as-expected` | 기대와 다름 | An answer came back and is not the one asked for: the wrong status, the text missing, a database in recovery or read-only, or a connection refused outright by a host that is up |
| `unknown` | 확인 불가 | Nothing was concluded: a timeout, a redirect, a certificate that is not the expected one, a credential that would not resolve, a body longer than the read limit, a connection accepted and dropped |

**Silence is never success.** The outcome starts `unknown` and only a reading that matched what
the declaration asked for moves it. A connection refused is the one network error that is
itself a finding — the host answered, and nothing is listening on that port. A timeout, a reset
or a host that is not there is `unknown`, because a network that is not working is not a
service that is down.

`proven` and `notProven` are what the reading establishes and what it leaves open, in plain
words, for the person deciding whether to start a replacement server. **`notProven` is never
empty**: no check this server can make says a service is well. For a database it is the longest
list in the product on purpose — no write was attempted and none will be, nothing is known
about the privileges an application writes with, nothing about whether the disk has room,
nothing about whether another server is answering the same way at another address, and nothing
about whether replication to a standby is running.

A result is **returned and never stored**. A check is a read, so the answer to "was this true a
minute ago" is to ask again; a stored verdict would be a second place that could disagree with
the service. The one place a reading is written down is the audit log (`service-check-run`),
after it has finished, with who asked, the target, the outcome and the summary. A change to a
declaration is audited field by field as `service-check`.

Nothing a credential holds — a password, and the user name a database client puts into its own
error text — reaches an answer, a stored record, an audit record or an error. What this server
says about a credential is its reference and whether it resolves, which is the `credentials`
array on every read. `resolves` says the file is there, with the right mode, and readable. It
does not say that what the file holds is right.

### MySQL is declarable and not checked

`kind: "mysql"` is accepted and stored, and **every reading of it is `unknown`** with "MySQL
was not checked". MySQL and MariaDB answer the same question through `@@read_only`,
`@@super_read_only` and `@@innodb_read_only`, and the reading would be worth as much as the
PostgreSQL one; what is missing is a MySQL client in this server. The kind is kept so that an
operator writing down how their MySQL would be checked puts the gap on a screen, rather than
the service looking as though it has no check at all. A procedure that reads this as a service
being back is reading a check that did not run.

### Refusals

| Status | Codes |
|---|---|
| `400` | `fields_required`, `invalid_service`, `invalid_kind`, `invalid_port`, `invalid_timeout`, `invalid_address`, `invalid_http`, `invalid_database`, `invalid_trust`, `invalid_credential`, `invalid_note`, `invalid_name`, `too_many_checks`, `node_not_found`, `invalid_request` |
| `403` | `access_denied`: the node this check names is outside the caller's scope |
| `404` | `not_found`: no such check |
| `409` | `service_check_changed`: the check changed since it was read; read it again and retry |

`POST /api/v1/service-checks/{id}/run` always answers `200` with a result when the check exists
and the caller may see its node: a reading that concluded nothing is an answer, not an error.
