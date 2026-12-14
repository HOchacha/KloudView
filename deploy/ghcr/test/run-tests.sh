#!/usr/bin/env bash
# Scenario checks for kv-reload.sh and kv-remote.sh against fake docker,
# curl, ssh, scp and sudo (the sudo wants a password, so a terminal). No real
# host is touched; state lives in a temporary directory.
#
#   deploy/ghcr/test/run-tests.sh
here=$(cd "$(dirname "$0")" && pwd)
M=$(mktemp -d)
trap 'rm -rf "$M"' EXIT
export MOCK=$M PATH=$here/fakes:$PATH KV_DIR=$M/kv TMPDIR=$M KV_HEALTH_WAIT=8
S="$here/../kv-reload.sh"
W="$here/../kv-remote.sh"
setup() { bash "$here/setup.sh"; }
pass=0 fail=0
check() { # name, expected rc, actual rc, [extra condition result 0/1]
	if [[ $2 == "$3" && ${4:-0} == 0 ]]; then pass=$((pass + 1)); echo "ok   $1"; else fail=$((fail + 1)); echo "FAIL $1 (rc $3, want $2; cond ${4:-0})"; fi
}
run() { "$@" >"$M/out" 2>&1; echo $?; }
D=sha256:$(printf 'a%.0s' $(seq 1 64))

setup; rc=$(KV_YES=1 run "$S" deploy v0.3.1)
grep -q "from raw" "$M/kv/releases/v0.3.1/compose.yml"; c1=$?
grep -q "tagged ghcr.io/hochacha/kloudview-server@$D -> ghcr.io/hochacha/kloudview-server:v0.3.1" "$M/calls"; c2=$?
check "old-style release: raw compose, digest from notes, pulled by digest" 0 "$rc" $((c1 + c2))

STYLE=new setup; rc=$(KV_YES=1 run "$S" deploy v0.3.1)
grep -q "from release" "$M/kv/releases/v0.3.1/compose.yml"; c1=$?
ls "$M/kv/releases/v0.3.1/agent" | tr '\n' ' ' | grep -qx 'SHA256SUMS VERSION kloudview-agent-linux-amd64 kloudview-agent-linux-arm64 '; c2=$?
check "new-style release: compose and IMAGE from the checksummed assets; agent dir holds builds only" 0 "$rc" $((c1 + c2))
grep -q -- " up -d --timeout 120" "$M/calls"; c1=$?
check "deploy gives replaced containers 120s to stop, not the old container's 10s" 0 "$rc" $c1

# A release that changes the postgres service restarts the database; the
# summary says so before the confirmation, and one that does not says that.
setup; rc=$(KV_YES=1 run "$S" deploy v0.3.1)
grep -q "postgres  kept running" "$M/out"; c1=$?
grep -q "postgres will be recreated" "$M/out"; c2=$((1 - $?))
check "an unchanged postgres is reported as kept running, with no warning" 0 "$rc" $((c1 + c2))
setup; echo h2 >"$M/pghash"; rc=$(KV_YES=1 run "$S" deploy v0.3.1)
c1=0; grep -q "postgres will be recreated" "$M/out" || c1=1
grep -q "postgres  WILL BE RECREATED" "$M/out" || c1=1
check "a changed postgres definition is warned about in the summary" 0 "$rc" $c1
setup; echo h2 >"$M/pghash"; rc=$(run "$S" deploy v0.3.1 </dev/null)
grep -q "postgres will be recreated" "$M/out"; c1=$?
c2=0; [[ -d $M/kv/backups ]] && c2=1
check "the warning comes before the confirmation; refusing it changes nothing" 1 "$rc" $((c1 + c2))

STYLE=new setup; echo 'services: {} # tampered' > "$M/fix/compose.yml"; rc=$(KV_YES=1 run "$S" deploy v0.3.1)
c1=0; [[ -d $M/kv/backups ]] && c1=1
check "new-style: tampered compose.yml refused before any backup" 1 "$rc" $c1

STYLE=new setup; printf 'x' > "$M/fix/kloudview-agent-linux-arm64"; rc=$(KV_YES=1 run "$S" deploy v0.3.1)
check "tampered agent build refused" 1 "$rc"

setup; echo 'no digest' > "$M/fix/notes"; rc=$(KV_YES=1 run "$S" deploy v0.3.1)
check "old-style with no digest anywhere refused" 1 "$rc"

setup; printf '%s  dist/../../etc/passwd\n' "$(printf 'b%.0s' $(seq 1 64))" >> "$M/fix/SHA256SUMS"; rc=$(KV_YES=1 run "$S" deploy v0.3.1)
grep -q "odd file" "$M/out"; c1=$?
check "SHA256SUMS naming a path refused" 1 "$rc" $c1

setup; touch "$M/wrongimage"; rc=$(KV_YES=1 run "$S" deploy v0.3.1)
grep -q "FAILED" "$M/kv/history.log"; c1=$?
check "server running another image than published is a failed deploy" 1 "$rc" $c1

setup; echo 2 > "$M/slowstart"; rc=$(KV_YES=1 run "$S" deploy v0.3.1)
grep -q "OK" "$M/kv/history.log"; c1=$?
check "a server marked unhealthy while it starts, then healthy, is a good deploy" 0 "$rc" $c1

setup; touch "$M/failnew"; rc=$(KV_YES=1 run "$S" deploy v0.3.1)
grep -q "after waiting up to 8s" "$M/out"; c1=$?
check "a server that stays unhealthy fails once the wait runs out" 1 "$rc" $c1

setup; printf '2026/12/09 06:03:28 WARN agent label ignored: the key decides access agent=a key=env\n2026/12/09 06:03:29 INFO server started address=:8080\n' > "$M/logs"; rc=$(KV_YES=1 run "$S" deploy v0.3.1)
grep -q "No errors in the server log" "$M/out"; c1=$?
check "WARN and INFO lines are not errors" 0 "$rc" $c1

setup; printf '2026/12/09 06:03:28 INFO server started address=:8080\n2026/12/09 06:03:33 ERROR state save failed error="deadline"\n' > "$M/logs"; rc=$(KV_YES=1 run "$S" deploy v0.3.1)
grep -q "errors in the server log" "$M/out" && grep -q "state save failed" "$M/out"; c1=$?
check "an ERROR line in the server's own format is reported" 0 "$rc" $c1

setup; printf 'panic: runtime error: index out of range\n' > "$M/logs"; rc=$(KV_YES=1 run "$S" deploy v0.3.1)
grep -q "errors in the server log" "$M/out"; c1=$?
check "a panic is reported" 0 "$rc" $c1

setup; sed -i 's/tok123/other/' "$M/kv/.env"; rc=$(KV_YES=1 run "$S" deploy v0.3.1)
check "token mismatch refused" 1 "$rc"

setup; touch "$M/badpw"; rc=$(KV_YES=1 run "$S" deploy v0.3.1)
check "db password mismatch refused" 1 "$rc"

setup; touch "$M/nopull"; rc=$(KV_YES=1 run "$S" deploy v0.3.1)
check "pull failure refused" 1 "$rc"

setup; rc=$(run "$S" deploy v0.3.1 </dev/null)
c1=0; [[ -d $M/kv/backups ]] && c1=1
check "no terminal: nothing changed" 1 "$rc" $c1

setup; sed -i 's/^KLOUDVIEW_AGENT_TARGET_VERSION=.*/KLOUDVIEW_AGENT_TARGET_VERSION=v0.3.1/' "$M/kv/.env"; rc=$(KV_YES=1 run "$S" deploy v0.3.1)
grep -q "EVERY agent updates itself" "$M/out"; c1=$?
check "summary says a matching target updates every agent" 0 "$rc" $c1

setup; sed -i 's/^KLOUDVIEW_AGENT_TARGET_VERSION=.*/KLOUDVIEW_AGENT_TARGET_VERSION=v0.2.0/' "$M/kv/.env"; rc=$(KV_YES=1 run "$S" deploy v0.3.1)
grep -q "withholds these builds" "$M/out"; c1=$?
check "summary says a different target withholds the builds" 0 "$rc" $c1

setup; touch "$M/failnew"; KV_YES=1 run "$S" deploy v0.3.1 >/dev/null; B=$(ls "$M/kv/backups"); rm "$M/failnew"
rc=$(KV_YES=1 run "$S" rollback "$B")
check "rollback refuses when the old checkout is gone" 1 "$rc" "$(grep -c RESTORED-DB "$M/calls")"
mkdir -p "$M/old/dist"; echo 'services: {}' >"$M/old/docker-compose.yml"
rc=$(KV_YES=1 run "$S" rollback "$B")
grep -q RESTORED-DB "$M/calls"; c1=$?
check "rollback restores and starts the old deployment" 0 "$rc" $c1
grep -q -- "up -d --no-build --timeout 120" "$M/calls"; c1=$?
check "rollback gives replaced containers 120s to stop" 0 "$rc" $c1
rc=$(KV_YES=1 run "$S" rollback ../x)
check "rollback refuses a path" 1 "$rc"

# kv-remote.sh with a sudo that needs a password, so a terminal.
setup; export KV_REMOTE_DIR="$M/remote dir" KV_SUDO=sudo
rc=$(run "$W" prod status)
grep -q "missing or differs" "$M/out"; c1=$?
check "remote: not installed is reported as such" 86 "$rc" $c1
rc=$(run "$W" prod install)
cmp -s "$S" "$M/remote dir/bin/kv-reload.sh"; c1=$?
staged=$(ls "$M"/kv-reload.* 2>/dev/null | wc -l)
check "remote: install through a password sudo, staged copy removed" 0 "$rc" $((c1 + staged))
rc=$(run "$W" prod status)
grep -q "project   kloudview" "$M/out"; c1=$?
check "remote: status runs with the installed copy" 0 "$rc" $c1
echo '# changed' >>"$M/remote dir/bin/kv-reload.sh"
rc=$(run "$W" prod status)
check "remote: a changed remote copy does not run" 86 "$rc"
cp "$S" "$M/remote dir/bin/kv-reload.sh"
cp "$M/kv/.env" "$M/remote dir/.env"
rc=$(KV_YES=1 run "$W" prod deploy v0.3.1)
grep -q "ssh(tty=1)" "$M/ssh.log"; c1=$?
check "remote: deploy runs over ssh -t" 0 "$rc" $c1
grep "ssh(tty=0)" "$M/ssh.log" | grep -q sudo; c1=$((1 - $?))
check "remote: sudo is never called without a terminal" 0 0 $c1
rc=$(KV_PROJECT=kloudview-rehearsal run "$W" prod status)
grep -q "project   kloudview-rehearsal" "$M/out"; c1=$?
check "remote: KV_PROJECT reaches the host" 0 "$rc" $c1

# install leaves an existing directory's mode alone; it may hold a checkout
# others use. A directory it creates is root's alone.
setup; export KV_REMOTE_DIR="$M/remote dir"
mkdir -p "$M/remote dir"; chmod 0755 "$M/remote dir"
rc=$(run "$W" prod install)
modes="$(stat -c %a "$M/remote dir") $(stat -c %a "$M/remote dir/bin")"
c1=0; [[ $modes == "755 700" ]] || c1=1
check "remote: install keeps an existing directory's mode" 0 "$rc" $c1
rm -rf "$M/remote dir"
rc=$(run "$W" prod install)
c1=0; [[ $(stat -c %a "$M/remote dir") == 700 ]] || c1=1
check "remote: install makes a new directory root's alone" 0 "$rc" $c1
unset KV_REMOTE_DIR KV_SUDO

# The server is published on the port .env names, or nothing changes.
setup; echo "|9080 " >"$M/port"; rc=$(KV_YES=1 run "$S" deploy v0.3.1)
grep -q "set KLOUDVIEW_PORT=9080 there" "$M/out"; c1=$?
c2=0; [[ -d $M/kv/backups ]] && c2=1
check "deploy refuses when KLOUDVIEW_PORT is not the running port" 1 "$rc" $((c1 + c2))
setup; echo "0.0.0.0|9080 " >"$M/port"; echo 'KLOUDVIEW_PORT=9080' >>"$M/kv/.env"; rc=$(KV_YES=1 run "$S" deploy v0.3.1)
check "deploy goes ahead when KLOUDVIEW_PORT matches" 0 "$rc"

# ... and on the address it names: a server kept to 127.0.0.1 behind a proxy
# is not opened to every network, nor one the agents reach closed to them.
setup; echo "127.0.0.1|9080 " >"$M/port"; echo 'KLOUDVIEW_PORT=9080' >>"$M/kv/.env"; rc=$(KV_YES=1 run "$S" deploy v0.3.1)
grep -q "set KLOUDVIEW_PORT=127.0.0.1:9080 there" "$M/out"; c1=$?
check "deploy refuses to open a loopback-only server to every address" 1 "$rc" $c1
setup; echo "|9080 " >"$M/port"; echo 'KLOUDVIEW_PORT=127.0.0.1:9080' >>"$M/kv/.env"; rc=$(KV_YES=1 run "$S" deploy v0.3.1)
check "deploy refuses to close a server to every other address" 1 "$rc"
setup; echo "127.0.0.1|9080 " >"$M/port"; echo 'KLOUDVIEW_PORT=127.0.0.1:9080' >>"$M/kv/.env"; rc=$(KV_YES=1 run "$S" deploy v0.3.1)
check "deploy goes ahead when address and port match" 0 "$rc"

# IPv6 is written in brackets in .env and without them by Docker; the health
# check asks the address the server is published on.
setup; echo "::1|9080 " >"$M/port"; echo 'KLOUDVIEW_PORT=[::1]:9080' >>"$M/kv/.env"; rc=$(KV_YES=1 run "$S" deploy v0.3.1)
grep -q "curl http://\[::1\]:9080/healthz" "$M/calls"; c1=$?
check "an IPv6 address in brackets matches, and is what the health check asks" 0 "$rc" $c1
setup; echo "::1|9080 " >"$M/port"; echo 'KLOUDVIEW_PORT=9080' >>"$M/kv/.env"; rc=$(KV_YES=1 run "$S" deploy v0.3.1)
grep -qF "set KLOUDVIEW_PORT=[::1]:9080 there" "$M/out"; c1=$?
check "the refusal names an IPv6 address the way compose reads it" 1 "$rc" $c1
setup; rc=$(KV_YES=1 run "$S" deploy v0.3.1)
grep -q "curl http://127.0.0.1:8080/healthz" "$M/calls"; c1=$?
check "a server on every address is asked on the loopback" 0 "$rc" $c1
setup; echo "::|8080 " >"$M/port"; echo 'KLOUDVIEW_PORT=8080' >>"$M/kv/.env"; rc=$(KV_YES=1 run "$S" deploy v0.3.1)
check ":: is every address, as no address is" 0 "$rc"
setup; echo 'KLOUDVIEW_PORT=[::]:8080' >>"$M/kv/.env"; rc=$(KV_YES=1 run "$S" deploy v0.3.1)
check "[::] in .env is every address, as no address is" 0 "$rc"

# A hangup once confirmed does not stop the move, and the output is in a log.
setup; touch "$M/hangup"; rc=$(KV_YES=1 run "$S" deploy v0.3.1)
c1=0; grep -q "v0.3.1 is running" "$M"/kv/logs/*-deploy-v0.3.1.log || c1=1
grep -q "deploy dev -> v0.3.1 OK" "$M/kv/history.log" || c1=1
check "a hangup while the server is replaced does not stop the deploy; the log has it all" 0 "$rc" $c1
setup; touch "$M/failnew"; KV_YES=1 run "$S" deploy v0.3.1 >/dev/null; B=$(ls "$M/kv/backups"); rm "$M/failnew"
mkdir -p "$M/old/dist"; echo 'services: {}' >"$M/old/docker-compose.yml"
touch "$M/hangup"; rc=$(KV_YES=1 run "$S" rollback "$B")
c1=0; grep -q RESTORED-DB "$M/calls" || c1=1; ls "$M"/kv/logs/*-rollback-"$B".log >/dev/null 2>&1 || c1=1
check "a hangup during a rollback does not stop it" 0 "$rc" $c1

# Logs are kept as backups are, the newest KV_KEEP.
setup; mkdir -p "$M/kv/logs"; touch "$M/kv/logs/20200101T000000Z-deploy-v0.1.0.log" "$M/kv/logs/20200102T000000Z-deploy-v0.2.0.log"
rc=$(KV_YES=1 KV_KEEP=1 run "$S" deploy v0.3.1)
c1=0; [[ $(ls "$M/kv/logs") == *-deploy-v0.3.1.log && $(ls "$M/kv/logs" | wc -l) == 1 ]] || c1=1
check "only the newest KV_KEEP logs are kept" 0 "$rc" $c1

echo "passed $pass, failed $fail"
[[ $fail == 0 ]]
