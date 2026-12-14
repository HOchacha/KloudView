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
it is missing and caps the journal at 1G, leaving any `Storage=` or
`SystemMaxUse=` the host already sets. Set
`kloudview_agent_persistent_journal: false` to leave journald alone. See
[Reboot logs](../../docs/agent-installation.md#reboot-logs).

`test/run-tests.sh` runs the release mode and `rollback.yml` against fake
docker and curl; it needs `ansible-playbook` and touches no host.

`inventory/hosts.yml` and `inventory/group_vars/all/vault.yml` describe one
deployment and stay out of this repository. The vault is opened by
`~/.ansible/kloudview-vault-pass`, kept outside it. Back all three up: the
secrets cannot be regenerated on a running deployment.
