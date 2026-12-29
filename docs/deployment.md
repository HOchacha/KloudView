# Deployment guide

A step-by-step walkthrough for anyone deploying and configuring KloudView for the first time. It covers everything from a local bring-up to monitoring real production nodes.

## 1. Prerequisites

- **Docker** and **Docker Compose v2** (no Go/Node installation required on the host — builds and tests all run in containers)
- Ports that must be open: console/API **8080**, and internal-only PostgreSQL 5432
- Managed nodes must have **outbound** access to the Server on port 8080 (the agent connects to the Server).

## 2. Configuration (`.env`)

```bash
tools/gen-env.sh --url https://kloudview.example.com
```

This writes `.env` mode 0600 with random secrets and prints the generated admin
password once. It refuses to overwrite an existing `.env`: replacing the secrets
on a running deployment locks out the database, which keeps the password it was
initialised with, and every enrolled agent.

`cp .env.example .env` also works, but every value then has to be replaced by
hand — the placeholders are published here, and the server refuses to start on
them.

| Key | Change required | Description |
|---|---|---|
| `KLOUDVIEW_ENROLLMENT_TOKEN` | ✅ | Agent initial enrollment token. **At least 16 characters.** Server and agent use the same value |
| `KLOUDVIEW_AGENT_CREDENTIAL_KEY` | ✅ | **Server-only** key for binding agent credentials. **At least 32 characters, must differ from the token above** (the Server refuses to start if they match). Not distributed to the agent |
| `KLOUDVIEW_POSTGRES_PASSWORD` | ✅ | PostgreSQL password |
| `KLOUDVIEW_ADMIN_PASSWORD` | ✅ (production) | Initial `admin` console account password. Default `admin` |

> `.env` is included in `.gitignore` and is not committed. Do not push secrets to the repository.

Once the fleet is cleared, agents take the build across a ten-minute window rather than
at once, each waiting out an offset derived from its own id. `GET /api/v1/agents/rollout`
reports how many are on the target and names any whose turn has passed without taking
it; the Agents page leads with the same count.
KloudView's alerts stop when KloudView does, so the heartbeat is how its own outage gets noticed. The first beat goes out at startup and one every interval after, from its own goroutine, so a slow or dead receiver never holds up the server. A `POST` beat carries:

```json
{"text": "KloudView 1.4.0 is running: 41/43 agents online, 2 alerts firing",
 "version": "1.4.0", "time": "2026-12-14T06:00:00Z",
 "agentsOnline": 41, "agentsTotal": 43, "alertsFiring": 2, "lastSaveOk": true}
```

`text` is the field a Slack-style incoming webhook posts; a check URL (healthchecks.io and the like) ignores the body and counts the ping. `lastSaveOk` is `null` while the server keeps no record of its saves. A beat that fails or gets a non-2xx answer is logged as `heartbeat send failed`, without the URL, since a check URL's path is its secret. An invalid setting stops the server at startup rather than leaving the heartbeat silently off.

### Metric time indexes: a background schema step

Numbered migrations run in one transaction before the server serves. The btree indexes on `metric_samples(sampled_at)` and `metric_rollup(bucket_start)`, which pruning and the rollup sweep need on a large database, are not among them: building one inside that transaction would hold every save for the whole build, and `CREATE INDEX CONCURRENTLY` cannot run in a transaction. Instead, once the server is serving, it builds whichever is missing with `CREATE INDEX CONCURRENTLY` on a connection of its own:

- Saves continue during the build. The log shows `index build started` and `index build finished duration=...` for each index. On a database the size of a large fleet's, expect minutes of extra read I/O on the metric tables. The build session sets `maintenance_work_mem` to 1 GB for itself only.
- An index left invalid by an interrupted build is dropped with `DROP INDEX CONCURRENTLY` and built again at the next start.
- Two servers overlapping during a deploy never build side by side: the build holds a PostgreSQL advisory lock, and a server that finds it taken logs `index build skipped` and checks again every five minutes.
- A failed build logs `index build failed` as a warning and the server keeps running; it is tried again at the next start.

Nothing waits for the build. Until it finishes, pruning and the rollup sweep take the plans they had without the indexes: correct, only slower. To check: `SELECT indexrelid::regclass, indisvalid FROM pg_index WHERE indexrelid::regclass::text IN ('metric_samples_sampled_at', 'metric_rollup_bucket_start')`.

If the Server needs a separate Web origin, specify the single origin to allow in `KLOUDVIEW_CORS_ORIGIN`. The default is same-origin only.
If `KLOUDVIEW_DATABASE_URL` is set, the Server persists state and metrics to PostgreSQL. The default Compose configuration uses the PostgreSQL adapter. Only when no connection string is present does it fall back to JSON snapshots at `KLOUDVIEW_STATE_PATH` and `KLOUDVIEW_ACCESS_STATE_PATH`.
After enrollment, the agent uses a per-ID runtime credential. Production deployments should add Server certificate verification, one-time bootstrap, mTLS, and per-credential rotation.
The Server and agent must specify the same `KLOUDVIEW_ENROLLMENT_TOKEN`, which must be at least 16 characters. The Compose default is for local development only, so always change it to a random value in externally exposed environments.
`KLOUDVIEW_AGENT_CREDENTIAL_KEY` is a separate random value of at least 32 characters provided only to the Server. If you use the same value as the enrollment token, the Server refuses to start. Do not distribute this value to agent containers or hosts.

### Every server value

Compose reads these from `.env`. A default in this table is what Compose sets unless
the description says otherwise; the server binary on its own has no web root or state
path until one is given.

| Environment variable | Default | Description |
|---|---|---|
| `KLOUDVIEW_ADDR` | `:8080` | Server listen address |
| `KLOUDVIEW_ENROLLMENT_TOKEN` | (change required) | Agent initial enrollment token, at least 16 characters |
| `KLOUDVIEW_AGENT_CREDENTIAL_KEY` | (change required) | Server-only key for binding agent credentials, at least 32 characters, must differ from the token |
| `KLOUDVIEW_DATABASE_URL` | Compose PostgreSQL | PostgreSQL if set, otherwise JSON snapshot |
| `KLOUDVIEW_STATE_PATH` | `/var/lib/kloudview/state.json` | JSON snapshot path used when no database is configured |
| `KLOUDVIEW_ACCESS_STATE_PATH` | `/var/lib/kloudview/access.json` | Roles, scopes and bindings, alongside the state snapshot |
| `KLOUDVIEW_WEB_ROOT` | `/opt/kloudview/web` | Directory the console is served from |
| `KLOUDVIEW_DEV_HEADER_AUTH` | `false` | Accepts `X-KloudView-Subject` in place of a session. Local development and tests only |
| `KLOUDVIEW_ADMIN_PASSWORD` | `admin` | Initial `admin` account password (change before production) |
| `KLOUDVIEW_CORS_ORIGIN` | same-origin | Specify a single origin to allow a separate Web origin |
| `KLOUDVIEW_AGENT_RELEASE_PATH` | `/opt/kloudview/releases` | Directory of `kloudview-agent-linux-*` builds, and the `.sig` beside each, offered to agents |
| `KLOUDVIEW_AGENT_TARGET_VERSION` | unset | Version agents should run; no update is advertised while unset. A build with no `.sig` beside it is withheld from every agent ([release signing](release-signing.md)) |

## Working without a colleague

A new deployment seeds one account, and three actions wait for a second person: a
terminal session, a high-risk runbook, and a service restart. `admin` holds every other
permission through `*:*` and still cannot approve its own request for these, by design.

Either create a second account to approve with - which is what the record is for - or,
where one person genuinely runs the fleet, create a role naming the grants that apply and
bind it to them under **User Management**:

| Grant | Lets them alone |
|---|---|
| `terminal:approve-self` | open a shell |
| `runbooks:approve-self` | release a high-risk runbook |
| `operations:approve-self` | restart a service, including as a runbook step |

The grant is visible in the role, and every approval names who gave it in the audit log.
| `KLOUDVIEW_AGENT_CANARY` | unset | Node taking a new agent build first; the rest follow after its soak. Unset updates every agent at once |
| `KLOUDVIEW_AGENT_CANARY_SOAK` | `10m` | How long the canary must hold a build before the fleet is offered it |

Once the fleet is cleared, agents take the build across a ten-minute window rather than
at once, each waiting out an offset derived from its own id. `GET /api/v1/agents/rollout`
reports how many are on the target and names any whose turn has passed without taking
it; the Agents page leads with the same count.
| `KLOUDVIEW_PUBLIC_URL` | unset | Address operators and agents reach the server on, as `scheme://host[:port]`; the startup hardening check confirms it is `https://`, and the agent installer uses it in place of anything the request says ([Behind a TLS ingress](#behind-a-tls-ingress)) |
| `KLOUDVIEW_TRUSTED_PROXIES` | unset | Comma-separated CIDRs or addresses of the proxies whose `X-Forwarded-Proto` and `X-Forwarded-Host` the agent installer reads, matched against the connection's address; unset, it reads neither. Once set, the console's same-origin check also reads `X-Forwarded-Proto` only from these proxies (unset, it reads it from any request, as before). The server refuses to start on an entry it cannot parse |
| `KLOUDVIEW_METRIC_RAW_DAYS` | `30` | Days of full-resolution samples to keep, for kinds without their own retention |
| `KLOUDVIEW_METRIC_ROLLUP_DAYS` | `400` | Days of rolled-up samples to keep, for kinds without their own retention |
| `KLOUDVIEW_METRIC_ROLLUP_SECONDS` | `60` | Rollup bucket size. After a change, the next daily rollup sweep summarises the whole raw window at the new size once |
| `KLOUDVIEW_METRIC_RETENTION` | `process=14/0,vm=30/90,container=30/90` | Per-kind raw/rollup days; a kind not named takes the two settings above. See docs/postgresql.md |
| `KLOUDVIEW_SITE_TIMEZONE` | the server's `TZ` | IANA zone the site counts its inspection day in, such as `Asia/Seoul`. It sets the 09:00 boundaries of the judgement sheet and the daily summary's default period, and the calendar day a DR sheet is the snapshot of. An unknown name stops the server rather than judging the wrong 24 hours |
| `KLOUDVIEW_LOG_RETENTION_DAYS` | `14` | Days streamed log lines and per-minute log counts are kept in PostgreSQL. Without a database they are held in memory for a day |
| `KLOUDVIEW_AUDIT_RETENTION_DAYS` | `365` | Days an audit event is kept, at most 3650 |
| `KLOUDVIEW_AUDIT_MAX_EVENTS` | `25000` | Without a database, the most of people's audit events kept. With one, people's events are kept for the full retention and this bounds only events waiting to be written. Refused sign-ins are kept apart, the newest 2000 |
| `KLOUDVIEW_AUDIT_MAX_MACHINE_EVENTS` | `5000` | Most audit events kept from agents and unauthenticated callers, capped apart so a flood of them cannot push out people's |
| `KLOUDVIEW_RUN_ACTIONS_PER_HOUR` | `4` | How often one runbook run action may be sent to the same node in an hour. A restart loop is the failure mode a recovery product must not have; four covers a real incident and stops well short of a loop |
| `KLOUDVIEW_RUN_PARALLEL` | `8` | Runbook runs in flight at once, across the whole fleet. Bounds how much of a fleet one bad procedure can reach before a person notices |
| `KLOUDVIEW_RUN_STEP_TIMEOUT_SECONDS` | `300` | Seconds a run's step may take. Past it the step is recorded as `unknown` and the run asks a person: the product does not guess what happened and does not send the step again |
| `KLOUDVIEW_RUN_TIMEOUT_SECONDS` | `3600` | Seconds a whole run may take. A value below the step limit is refused at startup rather than quietly capping it |
| `KLOUDVIEW_RUN_APPROVAL_SECONDS` | `900` | Seconds an approval speaks for the fleet it was shown. Past it the run fails rather than waiting, because an approval is about a fleet as it was |
| `KLOUDVIEW_CREDENTIAL_HOST_DIR` | `/etc/kloudview/credentials` | **Compose only**: the credential directory on the host, which the shipped Compose files mount read-only at the container's `/etc/kloudview/credentials`. Running the server without a container, this is not read and `KLOUDVIEW_CREDENTIAL_DIR` is the one that matters |
| `KLOUDVIEW_CREDENTIAL_DIR` | `/etc/kloudview/credentials` | Where the secrets this server holds are kept, on its own host: a management controller's login, a TSIG key, a webhook token. One file per credential, named by the reference a record carries. Not the database, because the database is snapshotted to `state.json`, replicated to the recovery site, backed up and written out by the configuration export, and a password that can cut a server's power must not travel in any of those. Owned by root with the group this server runs as, the directory `0750` and each file `0640`: anything the world can read, or a group can write, is refused when it is read, as is a symlink and a file over 64 KiB. A directory that is not there is not an error at startup; each credential is refused by name at the moment it is wanted. **Under the shipped Compose files, set `KLOUDVIEW_CREDENTIAL_HOST_DIR` instead**: that is the directory on the host, which the Compose files mount read-only at the container's own fixed `/etc/kloudview/credentials`. This variable is the path the server reads, and inside a container it does not change. [Where the credentials live](disaster-switch.md#where-the-credentials-live) says what goes in each file and which group to give it |
| `KLOUDVIEW_RUNBOOK_LEDGER_MAX` | `2000` | Agent side: procedure steps the agent keeps a record of, so it can refuse a repeat and answer with what it recorded. Each step is recorded before it runs and again when it ends; a record is dropped to make room only once it is 24 hours old, and a ledger full of newer records refuses the next step rather than dropping one, because a dropped record reads as a step nobody has run. `0` keeps none and withdraws the agent's `runbook` and `runbook_safe` capabilities, so it is given no procedures |
| `KLOUDVIEW_HEARTBEAT_URL` | unset | Where the server says it is alive, so someone outside notices when it stops: a dead-man's-switch check URL or a messenger webhook. Unset turns the heartbeat off |
| `KLOUDVIEW_HEARTBEAT_FAIL_URL` | unset | Where beats go while the server is running but its saves keep failing, such as a check's `/fail` URL. Unset sends them to `KLOUDVIEW_HEARTBEAT_URL`, with `text` saying "NOT SAVING" and `lastSaveOk` false. Redirects are not followed for either URL |
| `KLOUDVIEW_HEARTBEAT_METHOD` | `POST` | `POST` sends the JSON below; `GET` sends a bare ping, for a check URL that takes no body |
| `KLOUDVIEW_HEARTBEAT_INTERVAL` | `1m` | Time between beats, at least `10s`. Set the check's grace above it |
| `KLOUDVIEW_HEARTBEAT_TIMEOUT` | `10s` | How long one beat may take; held to the interval |

### Audit log in PostgreSQL

With `KLOUDVIEW_DATABASE_URL` set, audit events live in the `audit_events` table, not in the state document. The table is append-only: no API route changes or deletes a row. The server deletes rows in two cases only. An hourly sweep removes rows older than `KLOUDVIEW_AUDIT_RETENTION_DAYS`. Each write that carries machine events trims machine rows to the newest `KLOUDVIEW_AUDIT_MAX_MACHINE_EVENTS`.

The database enforces this too. Triggers on `audit_events` refuse every `UPDATE` and `TRUNCATE`. They refuse a `DELETE` unless its transaction first ran `SET LOCAL kloudview.audit_prune = 'on'`, which the two prunes do. The setting ends with that transaction, so a pooled connection never carries it to the next caller.

This stops application bugs and casual edits. It does not stop someone who holds the server's database credentials. Anyone connected as the same database role can run `SET LOCAL kloudview.audit_prune = 'on'` and delete rows, or drop the triggers. Real separation needs a separate role that owns the table, with the server's role granted only `INSERT` and `SELECT` plus a `SECURITY DEFINER` prune function. That setup is not decided yet.

A request adds its event to an in-memory buffer, which is written once a second, at shutdown, and before every audit read. A crash loses at most the last second of events.

On every start, the server moves any audit events still inside the state document into the table and removes them from the document, in one transaction. A 28 MB document holding 30,000 events, the most the old caps allowed, took 1.4 s locally. Starting an older server against the same database is safe. It does not read the table, so its audit page shows only events made while it ran. It writes those events into the state document, and the next start of a current server moves them into the table.

If the Server needs a separate Web origin, specify the single origin to allow in `KLOUDVIEW_CORS_ORIGIN`. The default is same-origin only.

If `KLOUDVIEW_DATABASE_URL` is set, the Server persists state and metrics to PostgreSQL. The default Compose configuration uses the PostgreSQL adapter. Only when no connection string is present does it fall back to JSON snapshots at `KLOUDVIEW_STATE_PATH` and `KLOUDVIEW_ACCESS_STATE_PATH`.

After enrollment, the agent uses a per-ID runtime credential. Production deployments should add Server certificate verification, one-time bootstrap, mTLS, and per-credential rotation.

The Server and agent must specify the same `KLOUDVIEW_ENROLLMENT_TOKEN`, which must be at least 16 characters. The Compose default is for local development only, so always change it to a random value in externally exposed environments.

`KLOUDVIEW_AGENT_CREDENTIAL_KEY` is a separate random value of at least 32 characters provided only to the Server. If you use the same value as the enrollment token, the Server refuses to start. Do not distribute this value to agent containers or hosts.


## 3. Start

```bash
docker compose up --build -d
```

Startup proceeds in the order PostgreSQL → Server. Check status:

```bash
curl -s http://localhost:8080/healthz          # {"status":"ok",...}
docker compose ps
```

## 4. First login

Open `http://localhost:8080` in a browser → the **login screen** appears.

- Administrator: `admin` / `KLOUDVIEW_ADMIN_PASSWORD` (default `admin`)

After logging in, manage accounts and permissions under **User Management → Users / Teams / Roles / Scopes / Role bindings**. New users can be assigned a role at creation time (automatic binding) or granted one separately under Role bindings.

## 5. Installing the agent on real nodes

Publish the builds the server offers, then install from the server:

```bash
make verify-agent-binaries VERSION=0.1.0 # amd64+arm64, static-link check, SHA256SUMS, VERSION
```

```bash
curl -fsSL <server>/api/v1/agent-install.sh | sudo sh -s -- <enrollment-token>
```

The script picks the build for the host's architecture, verifies its SHA-256 against the
digest the server published, creates the unprivileged `kloudview` account, grants it the
groups its collections need, writes `/etc/kloudview/agent.env` and the systemd unit, and
enrols. Collections are on by default and declined with `--no-logs`, `--no-containers`,
`--no-vms`. The remote shell (`--terminal`) and automatic updates (`--auto-update`) are
off unless asked for, and refused over plain http; see
[Terminal and automatic updates](agent-installation.md#terminal-and-automatic-updates).

Nothing on a node changes until that node also has the actuator, which is
`--actuator` and off by default. It is a separate root-owned helper, and
installing it grants nothing on its own. What it may do is decided by
`/etc/kloudview/actions.json` on the node, which the installer creates empty, and
which neither the server nor the agent can read or write. Install it on the nodes
whose services a recovery has to act on, then write that file on each of them.
See [The actuator](agent-installation.md#the-actuator) and
[the actuator guide](actuator.md).

Hostnames identify agents and must be unique across the fleet. Re-running the command on
a host keeps its identity, which is how a host takes a new build after being pinned, or
picks up a runtime installed after the agent.

Removing takes everything off the host:

```bash
curl -fsSL <server>/api/v1/agent-uninstall.sh | sudo sh
```

The console keeps the node and its history until it is removed there too.

After enrollment the agent appears under **Agents** and on the **Dashboard**, and collects
`/proc` and `/sys` along with `systemctl`, `docker` and `virsh` listings **read-only**. For
the permission boundary and a by-hand install, see
[agent-installation.md](agent-installation.md).

## 6. Production hardening checklist

The server checks the items it can see about itself at startup and logs each
unmet one as `WARN not production hardened`. Check `docker compose logs server`
after any configuration change: a deployment meeting none of this list looks
exactly as healthy as one meeting all of it. TLS cannot be detected from inside
the process, so set `KLOUDVIEW_PUBLIC_URL` to the address operators and agents
actually use and the check will confirm it is `https://`.

- [ ] Change `KLOUDVIEW_ADMIN_PASSWORD` to a strong value
- [ ] `KLOUDVIEW_ENROLLMENT_TOKEN` (≥16 chars) and `KLOUDVIEW_AGENT_CREDENTIAL_KEY` (≥32 chars) are random and differ from each other. `tools/gen-env.sh` produces both; the server refuses to start on the `.env.example` placeholders or the compose defaults, since both are published here
- [ ] Place a **TLS-terminating reverse proxy** (nginx/traefik, etc.) in front of 8080 and serve the console over HTTPS. The proxy must pass `X-Forwarded-Proto`, which is how the server knows the browser used HTTPS: without it every same-origin request is refused as cross-origin and the console loads blank. Agents reach the server on `KLOUDVIEW_PUBLIC_URL` too, and the heartbeat response tells each agent what to collect (kernel parameter keys and ping targets). Over plain `http://`, anyone on the same network path can rewrite that response and point agents at other keys or targets. The agent bounds the damage: it reads at most 64 KiB of a heartbeat response and fails the heartbeat on more, keeping the config it had; it reads at most 128 keys, only under `/proc/sys`, never `kernel.random`, a key naming a secret or one ending in `_key`; it pings at most 8 IPv4 addresses, 5 echoes each at most every 30 seconds; and it refuses a document it does not fully understand. Serve the agent URL over HTTPS as well
- [ ] Pin the CA that signs the server's certificate on every agent with `KLOUDVIEW_SERVER_CA`, so no public CA can vouch for something standing in for the server. See [A private CA for the agents](#a-private-ca-for-the-agents)
- [ ] No agent is running with `KLOUDVIEW_ALLOW_INSECURE_HTTP=true`. Each one that is says so in its own journal at startup, and the server offers it no build while it reaches the server in the clear. See [Moving agents from http to https](#moving-agents-from-http-to-https)
- [ ] Close the plaintext port once the fleet is on https: `KLOUDVIEW_PORT=127.0.0.1:8080`
- [ ] On every node with `--actuator`, `/etc/kloudview/actions.json` names only what a recovery on that node needs. It is the whole of what a compromised agent account could ask for, so an entry nobody uses is power nobody is watching. `kloudview-actuator actuator check` prints what each node allows; run it after any change to the file. See [the actuator guide](actuator.md)
- [ ] If this server is to cut power, move traffic or check a service, its credentials are in the credential directory (`KLOUDVIEW_CREDENTIAL_HOST_DIR` under Compose), owned by root, and each one has been used once before the day it is needed: a file that can be read is not a login that works. See [Where the credentials live](disaster-switch.md#where-the-credentials-live)
- [ ] Decide who holds `power-fencing:fence` and `protection-groups:switch-traffic`. Starting a procedure with a `power.fence` step needs the first of those as well. Put an `approval` step before it, or whoever may start the procedure can cut the power alone. See [Server steps](api.md#server-steps)
- [ ] Establish a PostgreSQL backup policy (state and metrics are persisted in the `kloudview` DB)
- [ ] Automate large-scale group management with **Dynamic groups → Auto-group by label** (minimize manual mapping)

## 7. Observability and data

- State and access control are stored in PostgreSQL JSONB documents, and metrics in time-series tables (time indexes, downsampling, retention).
- Without `KLOUDVIEW_DATABASE_URL`, it operates on atomic JSON snapshots at `KLOUDVIEW_STATE_PATH`/`KLOUDVIEW_ACCESS_STATE_PATH` (single node).
- Logs: `docker compose logs -f server`.

## 8. Testing

```bash
make test                       # Server and Agent, with a PostgreSQL the target starts
make test-e2e                   # the console in a browser, on a stack and agents of its own
cd apps/web && npm test         # console unit tests on their own
```

## 9. Troubleshooting

- **Stuck at the login screen**: The `admin` password is `KLOUDVIEW_ADMIN_PASSWORD`. If it still fails after changing the value, it may still be the value from the initial seed, so log in with an admin account and reset the password under Users.
- **Agent not showing up**: On the target host, verify reachability with `curl http://<server-host>:8080/healthz`, confirm `KLOUDVIEW_ENROLLMENT_TOKEN` matches the Server, and check `journalctl -u kloudview-agent`.
- **All APIs return 401/403**: Session expired or permissions not granted. Log in again and check Role bindings.

## Behind a TLS ingress

Terminate TLS at the ingress, forward `X-Forwarded-Proto`, and set
`KLOUDVIEW_PUBLIC_URL` to the address agents reach the server on.

`X-Forwarded-Proto` is required, not optional. The server is reached over plain
HTTP behind the proxy, so it has no other way to know the browser used HTTPS;
without the header every same-origin request is refused as cross-origin and the
console renders blank.

The agent install script runs as root and carries the server's address, so that
address is never taken from a request unchecked. With `KLOUDVIEW_PUBLIC_URL` set,
the script uses it and ignores the request entirely; this is the setting to use.
Without it, the script uses the request's `Host`, and reads `X-Forwarded-Proto`
and `X-Forwarded-Host` only from a connection whose address is in
`KLOUDVIEW_TRUSTED_PROXIES`, since any client can write them. Under Docker the
proxy's connection usually comes from the bridge gateway (`docker network inspect`
names it), and so does every connection made from the server host itself.

Either way the address must be `http` or `https`, then a hostname, an IPv4
address or a bracketed IPv6 address, then an optional port. Anything else (user
information, a path, a list, shell syntax) gets `400 origin_unverified` naming
`KLOUDVIEW_PUBLIC_URL`, and a `KLOUDVIEW_PUBLIC_URL` that does not fit gets `500`.
`curl -f` shows only the status, so fetch the URL without `-f` to read why.

The sign-in limit counts failures by the connection's address and never reads
`X-Forwarded-For`, which any client can write. Behind a proxy every sign-in comes
from the proxy's address, so 20 failures from anyone in 10 minutes refuse sign-in to
everyone for the rest of that window. The per-username limit still works. See
docs/api.md for the limits.

## A private CA for the agents

Agents verify the server against the host's system roots by default, which means
any public CA — or anyone who can get a certificate mis-issued through one — can
stand in for the server. On a private network, pin a CA of your own instead:
`KLOUDVIEW_SERVER_CA` names a PEM, and a certificate chaining to it is then the
only one the agent accepts, for the API, the release download and the terminal
stream alike. A file the agent cannot read, or that holds no certificate, stops
it starting; it never quietly falls back to the system roots, which would read
as pinned and not be.

Pin the CA rather than the server's own certificate, so the leaf can be renewed
without touching 43 hosts.

```bash
# On an offline or admin machine. The CA key never leaves it.
openssl ecparam -name prime256v1 -genkey -out server-ca.key
openssl req -x509 -new -key server-ca.key -sha256 -days 3650 \
  -subj "/CN=kloudview-ca" -out server-ca.pem

# A leaf for the address agents use. Name it in subjectAltName, not only CN:
# an agent checks the SAN and nothing else.
openssl ecparam -name prime256v1 -genkey -out server.key
openssl req -new -key server.key -subj "/CN=kloudview.example.com" -out server.csr
printf 'subjectAltName=DNS:kloudview.example.com,IP:192.0.2.10\nextendedKeyUsage=serverAuth\n' > server.ext
openssl x509 -req -in server.csr -CA server-ca.pem -CAkey server-ca.key \
  -CAcreateserial -days 365 -sha256 -extfile server.ext -out server.pem

sha256sum server-ca.pem   # the fingerprint the installer checks
```

Give the leaf and its key to the reverse proxy, and `server-ca.pem` — never the
key — to the agents.

## Moving agents from http to https

An agent refuses to start on an `http://` server URL unless
`KLOUDVIEW_ALLOW_INSECURE_HTTP=true` is set, and says so in its journal with the
line to add. A fleet already running on http therefore has an order to follow.

Nothing here takes an agent offline on its own: the server offers no agent build
over plain http, so an agent on an http URL cannot update itself onto a build
that would then refuse that URL. Installing or reinstalling is what moves a
host, and the installer and the Ansible role write the opt-in for an http URL
themselves.

1. **Server first.** Put the TLS proxy in front of it with the leaf above,
   passing `X-Forwarded-Proto` and `X-Forwarded-Host`, and the websocket upgrade
   for `/api/v1/agents/*/terminal/stream` and the console stream. Set
   `KLOUDVIEW_PUBLIC_URL` to the `https://` address and name the proxy in
   `KLOUDVIEW_TRUSTED_PROXIES`. Leave the http port reachable. Both ports now
   answer, so nothing has moved yet.
2. **Distribute the CA**, ahead of flipping any URL. An agent with
   `KLOUDVIEW_SERVER_CA` set and an http URL starts and warns that the CA is not
   verifying anything yet, so this step is safe on its own and the file is in
   place for the next one.
3. **One canary host.** Reinstall it against the https address with the CA and
   its fingerprint, then confirm in the console that it is online, that its
   heartbeats arrive, and — where the terminal is enabled — that a session
   opens. `ss -tnp | grep kloudview-agent` should show the https port only.
   As a negative check, point the canary at a certificate your CA did not sign
   and confirm the journal says `unknown authority`.
4. **The rest of the fleet**, serially.
5. **Close the http port.** With every agent on https, set
   `KLOUDVIEW_PORT=127.0.0.1:8080` so the compose mapping binds loopback only.
   Nothing on the network can then reach plaintext. This is a configuration
   change, not an image change.

To roll back, reopen the http port, reinstall the affected hosts against the
http address — the installer writes `KLOUDVIEW_ALLOW_INSECURE_HTTP=true` and
warns — and leave `KLOUDVIEW_SERVER_CA` in place, where it is inert. One thing
does not roll back cleanly: while the console was served over https it sent
`Strict-Transport-Security: max-age=31536000`, so browsers that saw it will
refuse its http address for up to a year. Serve `max-age=0` over https from the
proxy before going back, or the operators' own browsers will hold them to https.

### What the console gets from https

- The session cookie is marked `Secure`, so it is never sent back over plain
  http. Over http it is not, because a browser would then refuse to return the
  cookie it was just given and nobody could sign in. The scheme is read from
  `X-Forwarded-Proto`, the same reading the origin check uses, so the proxy has
  to pass it.
- `Strict-Transport-Security` goes out on https responses only, for the reason
  in the rollback note above.
