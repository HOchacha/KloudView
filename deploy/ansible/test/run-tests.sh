#!/usr/bin/env bash
# Scenario checks for the kloudview_server role's release mode and
# rollback.yml, against deploy/ghcr/test's fake docker and curl. No real host
# is touched; state lives in a temporary directory. Needs ansible-playbook.
#
#   deploy/ansible/test/run-tests.sh
here=$(cd "$(dirname "$0")" && pwd)
fakes=$(cd "$here/../../ghcr/test" && pwd)
M=$(mktemp -d)
trap 'rm -rf "$M"' EXIT
export MOCK=$M PATH=$fakes/fakes:$PATH KV_DIR=$M/kv TMPDIR=$M ANSIBLE_CONFIG=$here/ansible.cfg
export ANSIBLE_LOCALHOST_WARNING=false ANSIBLE_INVENTORY_UNPARSED_WARNING=false ANSIBLE_NOCOLOR=1
setup() { STYLE=new bash "$fakes/setup.sh"; }
pass=0 fail=0
check() { # name, expected rc, actual rc, [extra condition result 0/1]
	if [[ $2 == "$3" && ${4:-0} == 0 ]]; then pass=$((pass + 1)); echo "ok   $1"; else fail=$((fail + 1)); echo "FAIL $1 (rc $3, want $2; cond ${4:-0})"; sed 's/^/     /' "$M/out" | tail -n 25; fi
}
play() { ansible-playbook -i localhost, "$here/release.yml" "$@" >"$M/out" 2>&1 </dev/null; echo $?; }
untouched() { [[ ! -e $M/kv/bin && ! -e $M/kv/backups ]] && grep -q '^KLOUDVIEW_POSTGRES_PASSWORD=pw$' "$M/kv/.env" && ! grep -q ansible "$M/kv/.env"; }

setup; rc=$(play -e kloudview_server_confirm=yes)
c=0
[[ $(stat -c %a "$M/kv/.env") == 600 ]] || c=1
grep -qx 'KLOUDVIEW_PORT=8080' "$M/kv/.env" || c=1
grep -qx 'KLOUDVIEW_VERSION=v0.3.1' "$M/kv/.env" || c=1
[[ $(stat -c %a "$M/kv/bin") == 700 && $(stat -c %a "$M/kv/bin/kv-reload.sh") == 700 ]] || c=1
cmp -s "$M/kv/bin/kv-reload.sh" "$fakes/../kv-reload.sh" || c=1
grep -q 'deploy dev -> v0.3.1 OK' "$M/kv/history.log" || c=1
ls "$M/kv"/.env.*~ >/dev/null 2>&1 || c=1
grep -q 'tok123\|key456' "$M/out" && c=1
check "deploy: .env written (the old one kept), the release's kv-reload.sh installed, kv-reload deploys, no secret printed" 0 "$rc" $c

setup; rc=$(play)
c=0; untouched || c=1; grep -q 'Not confirmed; nothing was changed' "$M/out" || c=1
check "deploy: without an answer nothing changes" 2 "$rc" $c

setup; echo 'KLOUDVIEW_METRIC_RETENTION=process=7/0' >>"$M/kv/.env"; rc=$(play -e kloudview_server_confirm=yes)
c=0; untouched || c=1; grep -q 'sets KLOUDVIEW_METRIC_RETENTION, which this inventory does not' "$M/out" || c=1
check "deploy: a setting only the host has stops it" 2 "$rc" $c

setup; echo 'KLOUDVIEW_METRIC_RETENTION=process=7/0' >>"$M/kv/.env"
rc=$(play -e kloudview_server_confirm=yes -e '{"kloudview_server_env_extra": {"KLOUDVIEW_METRIC_RETENTION": "process=7/0"}}')
c=0; grep -qx 'KLOUDVIEW_METRIC_RETENTION=process=7/0' "$M/kv/.env" || c=1
check "deploy: the setting kept through kloudview_server_env_extra" 0 "$rc" $c

# PostgreSQL memory goes to .env with the compose defaults; an extra setting
# of the same name takes its place rather than adding a second line, and a
# .env the role wrote is deployed over again without complaint.
setup; rc=$(play -e kloudview_server_confirm=yes -e '{"kloudview_server_env_extra": {"KLOUDVIEW_PG_WORK_MEM": "64MB"}}')
c=0; grep -qx 'KLOUDVIEW_PG_SHARED_BUFFERS=8GB' "$M/kv/.env" || c=1
[[ $(grep -c '^KLOUDVIEW_PG_WORK_MEM=' "$M/kv/.env") == 1 ]] && grep -qx 'KLOUDVIEW_PG_WORK_MEM=64MB' "$M/kv/.env" || c=1
check "deploy: PostgreSQL settings written, one replaced by an extra setting" 0 "$rc" $c
rc=$(play -e kloudview_server_confirm=yes)
c=0; grep -qx 'KLOUDVIEW_PG_WORK_MEM=32MB' "$M/kv/.env" || c=1
check "deploy: a .env holding the PostgreSQL settings is deployed over again" 0 "$rc" $c
setup; rc=$(play -e kloudview_server_confirm=yes -e '{"kloudview_server_postgres_settings": {"KLOUDVIEW_PG_WORK_MEM": "1MB\nKLOUDVIEW_POSTGRES_PASSWORD=x"}}')
c=0; untouched || c=1; grep -q 'break in the value of KLOUDVIEW_PG_WORK_MEM' "$M/out" || c=1
check "deploy: a PostgreSQL setting may not carry a second line" 2 "$rc" $c

setup; rc=$(play -e kloudview_server_confirm=yes -e kloudview_agent_credential_key=another-key)
c=0; untouched || c=1; grep -q "The vault's KLOUDVIEW_AGENT_CREDENTIAL_KEY differ" "$M/out" || c=1
grep -q 'another-key' "$M/out" && c=1
check "deploy: a vault secret other than the host's stops it before .env is written, unprinted" 2 "$rc" $c

for extra in '{"KLOUDVIEW_POSTGRES_PASSWORD": "other"}' '{"KLOUDVIEW_PORT": "9080"}' '{"COMPOSE_PROJECT_NAME": "x"}' '{"PATH": "/tmp"}'; do
	setup; rc=$(play -e kloudview_server_confirm=yes -e "{\"kloudview_server_env_extra\": $extra}")
	key=${extra#*\"}; key=${key%%\"*}
	c=0; untouched || c=1; grep -q "It names $key" "$M/out" || c=1
	check "deploy: an extra setting may not be $key" 2 "$rc" $c
done
# $ would also match before a final line break; the key has to end there.
setup; rc=$(play -e kloudview_server_confirm=yes -e '{"kloudview_server_env_extra": {"KLOUDVIEW_X\n": "1"}}')
c=0; untouched || c=1; grep -q 'It names KLOUDVIEW_X' "$M/out" || c=1
check "deploy: an extra key ending in a line break stops it" 2 "$rc" $c
setup; rc=$(play -e kloudview_server_confirm=yes -e '{"kloudview_server_env_extra": {"KLOUDVIEW_METRIC_RETENTION": "process=7/0\nKLOUDVIEW_POSTGRES_PASSWORD=x"}}')
c=0; untouched || c=1; grep -q 'line break in the value of KLOUDVIEW_METRIC_RETENTION' "$M/out" || c=1
grep -q 'KLOUDVIEW_POSTGRES_PASSWORD=x' "$M/out" && c=1
check "deploy: an extra value with a line break stops it, unprinted" 2 "$rc" $c

setup; echo 'KLOUDVIEW_HTTP_PORT=9080' >>"$M/kv/.env"; rc=$(play -e kloudview_server_confirm=yes)
c=0; untouched || c=1; grep -q 'published on 9080 and the inventory says 8080' "$M/out" || c=1
check "deploy: an older .env's KLOUDVIEW_HTTP_PORT counts as the port" 2 "$rc" $c

setup; echo 'KLOUDVIEW_PORT=9080' >>"$M/kv/.env"; rc=$(play -e kloudview_server_confirm=yes)
c=0; grep -q 'published on 9080 and the inventory says 8080' "$M/out" || c=1
grep -q 'KLOUDVIEW_PORT=9080' "$M/kv/.env" || c=1; [[ ! -e $M/kv/bin ]] || c=1
check "deploy: a port other than the host's stops it" 2 "$rc" $c

setup; echo '127.0.0.1|9080 ' >"$M/port"; echo 'KLOUDVIEW_PORT=127.0.0.1:9080' >>"$M/kv/.env"
rc=$(play -e kloudview_server_confirm=yes -e kloudview_server_http_port=127.0.0.1:9080)
c=0; grep -qx 'KLOUDVIEW_PORT=127.0.0.1:9080' "$M/kv/.env" || c=1; grep -q 'v0.3.1 OK' "$M/kv/history.log" || c=1
check "deploy: an address and port the host has are kept" 0 "$rc" $c

setup; : >"$M/projects"; rc=$(play -e kloudview_server_confirm=yes)
c=0; untouched || c=1; grep -q 'No KloudView database on this host' "$M/out" || c=1
check "deploy: no running deployment, nothing installed" 2 "$rc" $c

setup; touch "$M/failnew"; rc=$(play -e kloudview_server_confirm=yes)
backup=$(ls "$M/kv/backups" 2>/dev/null | head -n 1)
c=0; [[ -n $backup ]] || c=1; grep -q "rollback.yml -e kloudview_server_backup=$backup" "$M/out" || c=1
check "deploy: a failed deploy fails the play and names the backup to restore" 2 "$rc" $c

rm -f "$M/failnew"; echo healthy >"$M/health"; mkdir -p "$M/old/dist"; touch "$M/old/docker-compose.yml"
rc=$(play -e kloudview_test_action=rollback -e kloudview_server_confirm=yes -e kloudview_server_backup="$backup")
c=0; grep -q RESTORED-DB "$M/calls" || c=1; grep -q "rollback to dev from $backup OK" "$M/kv/history.log" || c=1
check "rollback: restores the named backup" 0 "$rc" $c

rc=$(play -e kloudview_test_action=rollback -e kloudview_server_backup="$backup")
c=0; grep -q 'Not confirmed; nothing was changed' "$M/out" || c=1
check "rollback: without an answer nothing changes" 2 "$rc" $c

rc=$(play -e kloudview_test_action=rollback -e kloudview_server_confirm=yes -e kloudview_server_backup=../etc)
c=0; grep -q 'Set kloudview_server_backup' "$M/out" || c=1
check "rollback: a backup name is a name, not a path" 2 "$rc" $c

# release_github.yml against a fake GitHub API.
python3 "$here/fake_github.py" "$M/gh" "$M/gh.port" &
gh_pid=$!
trap 'kill $gh_pid 2>/dev/null; rm -rf "$M"' EXIT
for _ in $(seq 50); do [[ -s $M/gh.port ]] && break; sleep 0.1; done
KV_FAKE_GITHUB="http://127.0.0.1:$(cat "$M/gh.port")"
export KV_FAKE_GITHUB
github() { VARIANT="$1" bash "$here/github-fixture.sh" "$M/gh" "$KV_FAKE_GITHUB"; ansible-playbook -i localhost, "$here/github.yml" >"$M/out" 2>&1 </dev/null; echo $?; }

rc=$(github "")
c=0; grep -q "settled ghcr.io/hochacha/kloudview-server@sha256:a\{64\} c\{40\} $(sha256sum "$fakes/../kv-reload.sh" | cut -c1-64)" "$M/out" || c=1
check "github: a release on main, its digest and the commit's own kv-reload.sh are settled" 0 "$rc" $c
for case in "missing:has no published release" "draft:has no published release" "offmain:is diverged against" \
	"tagimage:not an image by digest" "otherscript:but the tree of"; do
	rc=$(github "${case%%:*}")
	c=0; grep -q "${case#*:}" "$M/out" || c=1; grep -q '^ok: .*settled' "$M/out" && c=1
	check "github: refuses ${case%%:*}" 2 "$rc" $c
done

echo "passed $pass, failed $fail"
[[ $fail == 0 ]]
