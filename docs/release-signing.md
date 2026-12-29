# Signed agent releases

An agent self-updates from a binary the server hands it. TLS with a pinned private CA
(see [deployment](deployment.md)) stops anyone on the network from being the one who
hands it over. It does nothing about the server itself: whoever controls the server
controls the heartbeat, and before this the heartbeat's `sha256` was the only thing the
agent checked the download against.

So the agent now installs a build only when an ed25519 signature over it verifies
against a key **the server never holds**. The private half lives offline. A server that
has been taken over can still withhold an update, and can still offer a genuine newer
release earlier than a canary plan intended, but it cannot put a binary of its own
choosing on the fleet.

- The payload format and a worked vector: [`contracts/agent-server.json`](contracts/agent-server.json).
- The keys a build trusts: `apps/agent/internal/selfupdate/keys.go`.
- The tool: `tools/release-sign` (standard library only).

## What the agent checks, in order

Everything up to the signature happens **before** a byte is downloaded, so a build the
agent will not install costs one heartbeat rather than a transfer.

1. `KLOUDVIEW_AUTO_UPDATE=true`. A pinned host takes nothing.
2. The running version parses as `X.Y.Z`, with or without a leading `v`. A `dev` build
   or a `v0.0.0-dryrun.*` build has no place on the version line and refuses
   (`unparsable_current`).
3. The target parses too (`malformed` if not). The same version written two ways is
   the same build and nothing happens; a **lower** target is refused as `downgrade`.
4. A build is advertised for this architecture.
5. The agent rebuilds the signed byte string from the advertised `sha256` and `size`,
   taking `os` and `arch` from its own build, and verifies the signature against the
   keys in `keys.go`.

Then it downloads through a reader bounded by the signed length, requires exactly that
many bytes and exactly the signed digest, and swaps the binary in, keeping the one it
replaced as `<binary>.previous`.

Refusals log `agent update refused` with `reason`, `from`, `to`, `arch` and `sha256`.
The reasons are `no_release_key`, `unsigned`, `bad_signature`, `downgrade`,
`malformed`, `unparsable_current`, `size_mismatch` and `digest_mismatch`. Each build is
reported once per process, so a server that keeps advertising one costs neither a log
line nor a transfer every beat. **The binary on disk is untouched after every
refusal.**

### Rollback protection needs nothing stored

The running version is the floor. A tag is signed once and the release workflow refuses
to republish a version, so the version acts as a monotonic counter that no server can
wind back, and no state has to be kept on the host. A legitimate rollback is a *higher*
version carrying the old code, or an out-of-band reinstall (see
[The first hop](#the-first-hop) below).

### With no key embedded, nothing installs

`keys.go` ships **empty**. No production key has been generated, and who holds one is
an open decision. A build from an empty list refuses every update with
`no_release_key`, and says so once at startup when `KLOUDVIEW_AUTO_UPDATE` is on:

```
level=WARN msg="self-update is on but this build embeds no release key; every update will be refused as no_release_key"
```

There is no fallback to the old digest-only check. Until a key is adopted, agents are
upgraded out of band, with the playbook under [The first hop](#the-first-hop).

### The server's side

`KLOUDVIEW_AGENT_RELEASE_PATH` holds `kloudview-agent-linux-<arch>` and, beside each,
`kloudview-agent-linux-<arch>.sig`. The server reads the `.sig` and relays it in the
heartbeat, unchanged. It stores no key and checks nothing.

With `KLOUDVIEW_AGENT_TARGET_VERSION` set, a build with no `.sig` beside it is withheld
from every agent: `GET /api/v1/agents/rollout` reports `withheld` with `unsigned`, and
the Agents page says the published build is not signed. The same binaries are still
served to the installer, which fetches the script and the binary from this server over
one connection anyway, and which no signature can help.

## Keys

### Generating them

On a machine that is not the server and preferably not online:

```sh
GO111MODULE=off go run ./tools/release-sign keygen -out key1.seed
GO111MODULE=off go run ./tools/release-sign keygen -out key2.seed
```

Each writes a 32-byte seed in base64, mode `0600`, and refuses to overwrite an existing
file. It prints the public key. Paste **both** public keys into `keys.go`:

```go
var releaseKeys = []string{
	"<key1 public>", // key1 (active), generated 2026-..-.., held by <who>
	"<key2 public>", // key2 (standby), offline
}
```

Two entries, so a leaked key1 can be replaced by a build signed with key2 rather than by
reinstalling every host (see [Revocation](#revocation-key1-leaked)).

Never paste the key in `contracts/agent-server.json`. Its seed is published there for
the tests, so anyone can sign anything with it;
`TestTheTestVectorKeyIsNotTrusted` fails if it appears in `keys.go`.

### Custody

- **key1's seed** goes into the GitHub secret `AGENT_RELEASE_KEY`, which the release
  workflow reads. Scope it to an Environment named `release` (see below).
- **key1's backup and key2 never go online.** Encrypt each with `age` and keep two
  copies on separate media.
- Who holds which copy is a decision for the repository owner and Security-Ops. If both
  keys are lost, every host must be reinstalled out of band.

### Scoping the secret to the `release` environment

The point of an Environment is a deployment rule allowing only tags matching `v*`, so a
`workflow_dispatch` dry run cannot read the key at all. That rule takes effect only when
a job names `environment: release`, and GitHub then refuses to start that job for any
ref the rule excludes — which would stop the dry run outright. So the workflow as it
stands carries no `environment:` key, and instead:

- a dry run skips signing and says so;
- a real tag with no key configured **fails**, before the image is pushed and before the
  release exists.

Once the environment exists, move the two signing steps out of `publish` into a job of
its own that `needs: publish`, runs only for a tag, and names `environment: release`.
Optionally add a required reviewer to it.

## Verifying a release offline

Everything below runs with no internet access, given the release files and a checkout of
the tag. A customer can audit `tools/release-sign`: it is the standard library only.

```sh
# 1. The files agree with the list published with them.
cd <release files>
sha256sum -c SHA256SUMS

# 2. Each build carries a signature from a key the agents are built to trust.
#    -keys reads the committed list, so this checks against what the fleet
#    accepts, not against a key that came with the release.
cd <checkout of the tag>
for arch in amd64 arm64; do
  GO111MODULE=off go run ./tools/release-sign verify \
    -keys apps/agent/internal/selfupdate/keys.go \
    -version vX.Y.Z -os linux -arch "$arch" \
    -binary <release files>/kloudview-agent-linux-$arch \
    -sig    <release files>/kloudview-agent-linux-$arch.sig
done
```

`verify` prints the version, os, arch, sha256, size and which of the trusted keys signed
it, or fails saying no trusted key signed that build as that version. Pointing it at a
`keys.go` with no keys in it fails with "no release key to verify against" rather than
passing.

Optionally rebuild and compare. The agent build image is pinned by digest in the
`Makefile` for exactly this, so a floating tag moving to a new Go patch release does not
change the hash under you:

```sh
make verify-agent-binaries VERSION=vX.Y.Z AGENT_DIST=rebuilt
sha256sum rebuilt/kloudview-agent-linux-amd64 <release files>/kloudview-agent-linux-amd64
```

## The first hop

An agent installed before this code cannot check a signature, and the normal install
path fetches the installer and the binary **from the server**, which is the thing
signing stops trusting. So the first signing-aware build `vS` arrives out of band,
once. After that the fleet checks its own updates.

1. Turn auto-update off across the whole fleet first. An agent that predates this code
   installs whatever digest the heartbeat names, so until the hop reaches a host, the
   server is still able to put a binary on it:

   ```sh
   ansible kloudview_agents -b -m lineinfile -a \
     "path=/etc/kloudview/agent.env regexp=^KLOUDVIEW_AUTO_UPDATE= \
      line=KLOUDVIEW_AUTO_UPDATE=false owner=root group=kloudview mode=0640 backup=yes" \
     --check --diff            # drop --check once the diff is read
   ansible kloudview_agents -b -m systemd_service -a "name=kloudview-agent state=restarted"
   ansible kloudview_agents -b -m shell -a \
     'tr "\0" "\n" </proc/$(systemctl show -p MainPID --value kloudview-agent)/environ |
      grep -E "^KLOUDVIEW_AUTO_UPDATE="'
   ```

   Set `kloudview_agent_options: ['--no-auto-update']` in the out-of-repo
   `inventory/group_vars/all` as well, or rerunning the installer puts it back.
2. Verify `vS` on an admin machine, as above.
3. Install it with `deploy/ansible/agent-binary.yml`. It verifies the signature on the
   machine it is run from, before any host is touched, then stages the binary with
   Ansible's own checksum, keeps the build it replaces as `<binary>.previous`, moves the
   new one into place, restarts the unit and asserts the host reports `vS`. It runs five
   hosts at a time; use `--limit <canary>` for the first one, and `--check --diff`
   before that.
4. Keep the table it prints. Only then turn auto-update back on where it is wanted.

The existing `agents.yml` role cannot be used for this hop: it pulls the installer and
the binary from the server.

## Revocation (key1 leaked)

1. Delete the `AGENT_RELEASE_KEY` secret, and turn auto-update off across the fleet
   (step 1 of [the first hop](#the-first-hop)) so no host takes an update. This comes
   first, and the reason is below.
2. Generate key3 offline. Sign release `N` with **key2**; `N` embeds `{key2, key3}`.
3. Roll `N` out, then put key3 offline as the new standby.

A host with auto-update on that still trusts key1 can be handed a *higher* key1-signed
build, and that build can embed whatever keys it likes. Such a host stays compromised
until it is reinstalled out of band. That is why step 1 is first.

Leave a revoked key in `keys.go` commented out, with the date and the reason.
`release-sign verify -keys` ignores commented lines, so a commented key is not a
trusted key.

## What this does not cover

- **Commands.** A compromised server can still queue operations and open a terminal
  session. Whatever the server alone can produce, a server that has been taken over can
  produce too, so signing cannot help there; agent least privilege can. See
  [terminal security](terminal-security.md).
- **Freezing.** The server can simply not advertise an update. The rollout page is what
  shows a fleet that is not moving.
- **First install.** The installer and the binary come from the server over one
  connection. A pinned CA is what protects that; see [deployment](deployment.md).
