# Ansible

Playbooks that deploy the KloudView server and its agents, and take them through
upgrades. The manual — topology, what each playbook does, secrets, first
deployment, upgrades and migrations — is
[docs/ansible-deployment.md](../../docs/ansible-deployment.md)
([한국어](../../docs/ansible-deployment.ko.md)).

```bash
cd deploy/ansible
cp inventory/hosts.example.yml inventory/hosts.yml   # then edit
./gen-vault.sh                                       # secrets, once

ansible-playbook server.yml -e kloudview_server_release=v0.5.0   # move the server to a release
ansible-playbook rollback.yml -e kloudview_server_backup=<backup> # restore the backup a deploy took
ansible-playbook agents.yml
```

`server.yml` deploys published releases through the release's own
`deploy/ghcr/kv-reload.sh`, backing up first, and asks before changing
anything. Building a local commit on the server instead is
`-e kloudview_server_mode=source`, for development and the very first start.

`agents.yml` also keeps each host's journal across reboots, so the logs that
say why it went down survive it: the installer creates `/var/log/journal` when
it is missing, leaving any `Storage=` the host already sets. Set
`kloudview_agent_persistent_journal: false` to leave journald alone. See
[Reboot logs](../../docs/agent-installation.md#reboot-logs).

## The actuator

Nothing on a host changes until that host has the actuator, the root-owned
helper that restarts, starts and holds down a service, promotes a PostgreSQL
standby and moves a virtual IP. It is off.

```yaml
kloudview_agent_actuator: true
kloudview_agent_actuator_declaration: "files/actions-{{ inventory_hostname }}.json"
```

Turning it on installs the helper. It grants nothing on its own: what the helper
may do is decided by `/etc/kloudview/actions.json` on the host, and the installer
creates that file empty. `kloudview_agent_actuator_declaration` is how a play
puts a real one there. It names a JSON file on the control machine, which is
checked there and then copied to `/etc/kloudview/actions.json` as `root:root`
`0600` before the installer runs, so a fresh host comes up already knowing what
it allows.

Precedence. Set, Ansible owns that file and writes it on every play, replacing
whatever was on the host. Empty, the file is not managed at all, so a
declaration an operator wrote on the host by hand is kept. Nothing merges the
two.

A declaration names one host's own units, cluster and address, so a file per
host is the usual case. Read
[the actuator guide](../../docs/actuator.md) before writing one. It is the whole
of what a compromised agent account on that host could ask for.

Turning it on or off on a host that has already enrolled needs
`-e kloudview_agent_reinstall=true`, because the installer is skipped on an
enrolled host. The declaration is written either way.

`kloudview_agent_state: absent` removes the actuator before it runs the agent
uninstaller, and it is a decommission. It releases every unit the helper is
holding stopped and names each one, then removes the units, the binary,
`/var/lib/kloudview-actuator` and `/etc/kloudview/actions.json`. The installer's
own `--no-actuator` keeps the journal and the declaration; this does not, and
says so in the play's output. The order matters: the agent uninstaller deletes
`/etc/kloudview` and the `kloudview` account and never releases a held unit, so
run on its own it would leave services masked with nothing to say which.

To pin the CA that signs the server's certificate, put the PEM beside the
inventory and name it with its fingerprint:

```yaml
kloudview_public_url: https://kloudview.example.com
kloudview_agent_server_ca: files/server-ca.pem
kloudview_agent_server_ca_sha256: "{{ lookup('pipe', 'sha256sum files/server-ca.pem') .split()[0] }}"
```

The PEM is staged on each host, the installer checks the fingerprint before
anything uses it, and the agent then accepts no other authority for the server.
Moving hosts that are already enrolled onto https needs
`-e kloudview_agent_reinstall=true`: `agent.env` is written by the installer,
so without a reinstall a host keeps the URL it has. See
[Moving agents from http to https](../../docs/deployment.md#moving-agents-from-http-to-https).

`agent-binary.yml` installs an agent build from the machine the play is run
from rather than from the server, which is what the first signing-aware build
needs: an agent that predates release signing cannot check a signature, and
`agents.yml` pulls the installer and the binary from the server. It verifies
the signature locally before any host is touched, keeps the build it replaces,
and goes five hosts at a time. See
[release signing](../../docs/release-signing.md#the-first-hop).

```sh
ansible-playbook agent-binary.yml --check --diff \
  -e kloudview_agent_binary=/tmp/vS/kloudview-agent-linux-amd64 \
  -e kloudview_agent_binary_sig=/tmp/vS/kloudview-agent-linux-amd64.sig \
  -e kloudview_agent_binary_version=vS
```

`test/run-tests.sh` runs the release mode and `rollback.yml` against fake
docker and curl; it needs `ansible-playbook` and touches no host.

`inventory/hosts.yml` and `inventory/group_vars/all/vault.yml` describe one
deployment and stay out of this repository. The vault is opened by
`~/.ansible/kloudview-vault-pass`, kept outside it. Back all three up: the
secrets cannot be regenerated on a running deployment.
