#!/usr/bin/env bash
# Moves a KloudView deployment to a published release, or back to the backup
# taken before the last move. Runs on the production host; deploy/ghcr/kv-remote.sh
# runs it there over SSH.
#
#   kv-reload.sh deploy v0.3.1        back up, pull, replace, check
#   kv-reload.sh rollback <backup>    restore a backup and the release it was taken from
#   kv-reload.sh status               what runs now, recent history, backups
#
# Layout under KV_DIR (default /opt/kloudview):
#   .env                  secrets, written once by an operator (see tools/gen-env.sh)
#   releases/<ver>/       compose.yml and agent builds of each release
#   backups/<time>/       database dump, data volume and what was running
#   history.log           one line per deploy or rollback
#   logs/<time>-<what>.log  the full output of each deploy or rollback
#
# Environment: KV_DIR, KV_PROJECT (compose project, found from the database
# volume when unset), KV_REPO (default HOchacha/KloudView), KV_KEEP (backups
# kept, default 14), KV_YES=1 (no confirmation prompt), KV_HEALTH_WAIT
# (seconds a new server has to report healthy, default 300), KV_STOP_TIMEOUT
# (seconds a replaced container has to stop, default 120).
#
# A rollback is a restore: migrations only go forward, and an older server
# drops what it does not know when it rewrites its state. So every deploy
# backs up first and a failed deploy is never reverted by swapping the image
# back; it stops and prints the rollback command.
set -euo pipefail
umask 077

KV_DIR="${KV_DIR:-/opt/kloudview}"
KV_REPO="${KV_REPO:-HOchacha/KloudView}"
KV_KEEP="${KV_KEEP:-14}"
KV_HEALTH_WAIT="${KV_HEALTH_WAIT:-300}"
# Seconds compose gives a container it replaces to stop. Without it, Docker
# uses the stop_grace_period the old container was created with, not the
# one in the compose file being applied, and that is 10s for any container
# created before compose set one.
KV_STOP_TIMEOUT="${KV_STOP_TIMEOUT:-120}"
IMAGE="ghcr.io/hochacha/kloudview-server"
ENV_FILE="$KV_DIR/.env"
REQUIRED_KEYS=(KLOUDVIEW_POSTGRES_PASSWORD KLOUDVIEW_ENROLLMENT_TOKEN KLOUDVIEW_AGENT_CREDENTIAL_KEY KLOUDVIEW_ADMIN_PASSWORD)

say() { printf '\033[1m==>\033[0m %s\n' "$*"; }
warn() { printf '\033[33mwarning:\033[0m %s\n' "$*" >&2; }
die() { printf '\033[31merror:\033[0m %s\n' "$*" >&2; exit 1; }

need() { for tool in "$@"; do command -v "$tool" >/dev/null || die "$tool is required"; done; }

# A value from .env, read as data: the file is never sourced, so nothing in
# it runs. Surrounding quotes are dropped the way compose drops them.
env_value() {
	local line value
	line=$(grep -sE "^[[:space:]]*$1=" "$ENV_FILE" | tail -n 1) || true
	value="${line#*=}"
	value="${value%$'\r'}"
	if [[ $value =~ ^\"(.*)\"$ || $value =~ ^\'(.*)\'$ ]]; then value="${BASH_REMATCH[1]}"; fi
	printf '%s' "$value"
}

# A variable from a running container's environment.
container_env() {
	docker inspect --format '{{range .Config.Env}}{{println .}}{{end}}' "$1" | grep -E "^$2=" | head -n 1 | cut -d= -f2-
}

log_history() {
	printf '%s\t%s\t%s\n' "$(date -u +%Y-%m-%dT%H:%M:%SZ)" "${SUDO_USER:-$(id -un)}" "$*" >>"$KV_DIR/history.log"
}

confirm() {
	local expected="$1" answer
	if [[ ${KV_YES:-0} == 1 ]]; then return 0; fi
	{ exec 3<>/dev/tty; } 2>/dev/null || die "no terminal to confirm on; run over ssh -t, or set KV_YES=1"
	printf 'Type %s to continue: ' "$expected" >&3
	read -r answer <&3
	exec 3>&-
	[[ $answer == "$expected" ]] || die "not confirmed; nothing was changed"
}

# Once confirmed, a dropped connection must not stop a move halfway, with the
# old server stopped and the new one not started. Hangups are ignored, by this
# script and everything it starts, and the output also goes to a log under
# KV_DIR/logs that outlives the terminal; tee keeps writing the log after the
# terminal is gone.
KV_TEE=""
keep_going() {
	local log
	mkdir -p "$KV_DIR/logs"
	log="$KV_DIR/logs/$(date -u +%Y%m%dT%H%M%SZ)-$1.log"
	trap '' HUP
	exec > >(tee -a --output-error=warn "$log") 2>&1
	KV_TEE=$!
	# Let tee write the last lines before the script is reported finished.
	trap 'exec >&- 2>&-; wait "$KV_TEE" 2>/dev/null || true' EXIT
	say "A dropped connection does not stop this; the output is also in $log"
}

# The compose project that owns the database. Deploying under another name
# would start an empty database next to the real one.
find_project() {
	if [[ -n ${KV_PROJECT:-} ]]; then printf '%s' "$KV_PROJECT"; return; fi
	local projects
	projects=$(docker volume ls --filter label=com.docker.compose.volume=kloudview-postgres-data \
		--format '{{.Label "com.docker.compose.project"}}' | sort -u)
	case $(grep -c . <<<"$projects" || true) in
	1) printf '%s' "$projects" ;;
	0) die "no kloudview-postgres-data volume on this host. For a first install set KV_PROJECT=kloudview" ;;
	*) die "several KloudView databases on this host ($(tr '\n' ' ' <<<"$projects")); choose one with KV_PROJECT" ;;
	esac
}

service_container() {
	docker ps -a --filter "label=com.docker.compose.project=$1" --filter "label=com.docker.compose.service=$2" \
		--format '{{.ID}}' | head -n 1
}

check_env_file() {
	[[ -f $ENV_FILE ]] || die "$ENV_FILE is missing"
	local mode
	mode=$(stat -c '%a' "$ENV_FILE")
	[[ $mode =~ ^[0-7]00$ ]] || warn "$ENV_FILE is readable by others (mode $mode); chmod 600 it"
	for key in "${REQUIRED_KEYS[@]}"; do
		[[ -n $(env_value "$key") ]] || die "$key is not set in $ENV_FILE"
	done
}

# The new release must start with the secrets the running one has: the
# database was initialised with its password and every enrolled agent holds a
# credential derived from its key. Only key names are printed.
check_secrets_match() {
	local server="$1" postgres="$2" key running mismatch=0
	for key in KLOUDVIEW_ENROLLMENT_TOKEN KLOUDVIEW_AGENT_CREDENTIAL_KEY; do
		running=$(container_env "$server" "$key")
		if [[ -n $running && $running != "$(env_value "$key")" ]]; then
			warn "$key in $ENV_FILE differs from the running server's"
			mismatch=1
		fi
	done
	running=$(container_env "$server" KLOUDVIEW_DATABASE_URL)
	if [[ -n $running && $running != *"@postgres:5432/kloudview"* ]]; then
		die "the running server uses a database outside this compose project; deploy/ghcr/compose.yml would not reach it"
	fi
	if [[ -n $postgres ]]; then
		local network
		network=$(docker inspect --format '{{range $name, $_ := .NetworkSettings.Networks}}{{$name}} {{end}}' "$postgres" | awk '{print $1}')
		# Over the network, not the socket: the socket trusts everyone.
		if ! docker run --rm --network "$network" -e PGPASSWORD="$(env_value KLOUDVIEW_POSTGRES_PASSWORD)" \
			--entrypoint psql "$(docker inspect --format '{{.Config.Image}}' "$postgres")" \
			-h postgres -U kloudview -d kloudview -tAc 'select 1' >/dev/null 2>&1; then
			warn "KLOUDVIEW_POSTGRES_PASSWORD in $ENV_FILE does not open the running database"
			mismatch=1
		fi
	fi
	[[ $mismatch == 0 ]] || die "fix $ENV_FILE to match the running deployment; nothing was changed"
}

fetch_release() {
	local version="$1" dir="$KV_DIR/releases/$1" tmp
	# A release fetched before the digest was recorded is fetched again.
	if [[ -f $dir/.verified && -s $dir/image ]]; then return; fi
	mkdir -p "$KV_DIR/releases"
	tmp=$(mktemp -d "$KV_DIR/releases/.fetch.XXXXXX")
	say "Fetching $version: compose file and agent builds"
	if ! download_release "$version" "$tmp"; then
		rm -rf "$tmp"
		die "could not fetch and verify $version"
	fi
	rm -rf "$dir"
	mv "$tmp" "$dir"
	chmod 0755 "$dir"
	touch "$dir/.verified"
}

# In a subshell, so a failed step stops here and fetch_release cleans up.
#
# Every file SHA256SUMS lists is fetched and checked against it. Releases from
# v0.3.2 on list compose.yml and IMAGE (the pushed digest) as well; for older
# ones the compose file comes from the tag and the digest from the release
# notes, the two places the workflow wrote them.
download_release() (
	set -e
	version="$1" tmp="$2"
	base="https://github.com/$KV_REPO/releases/download/$version"
	fetch() { curl -fsSL --proto '=https' -o "$1" "$2"; }
	mkdir -p "$tmp/files" "$tmp/agent"
	fetch "$tmp/files/SHA256SUMS" "$base/SHA256SUMS"
	fetch "$tmp/files/VERSION" "$base/VERSION"
	# SHA256SUMS names the files as the build wrote them, under dist/.
	# The list is kept outside files/, so no listed name can overwrite it.
	sed 's#  dist/#  #' "$tmp/files/SHA256SUMS" >"$tmp/sums"
	names=$(awk '{print $2}' "$tmp/sums")
	[[ -n $names ]] || { warn "SHA256SUMS lists nothing"; exit 1; }
	for name in $names; do
		[[ $name =~ ^[A-Za-z0-9][A-Za-z0-9._-]*$ ]] || { warn "SHA256SUMS names an odd file: $name"; exit 1; }
		fetch "$tmp/files/$name" "$base/$name"
	done
	(cd "$tmp/files" && sha256sum -c --quiet "$tmp/sums") || { warn "the release does not match its SHA256SUMS"; exit 1; }
	for arch in amd64 arm64; do
		grep -qx "kloudview-agent-linux-$arch" <<<"$names" || { warn "SHA256SUMS has no kloudview-agent-linux-$arch"; exit 1; }
	done
	stamped=$(tr -d '[:space:]' <"$tmp/files/VERSION")
	[[ $stamped == "$version" ]] || { warn "agent builds are stamped $stamped, not $version"; exit 1; }

	if [[ -f $tmp/files/compose.yml ]]; then
		cp "$tmp/files/compose.yml" "$tmp/compose.yml"
	else
		fetch "$tmp/compose.yml" "https://raw.githubusercontent.com/$KV_REPO/$version/deploy/ghcr/compose.yml"
	fi
	if [[ -f $tmp/files/IMAGE ]]; then
		image=$(tr -d '[:space:]' <"$tmp/files/IMAGE")
	else
		image=$(curl -fsSL --proto '=https' "https://api.github.com/repos/$KV_REPO/releases/tags/$version" |
			grep -oE "$IMAGE@sha256:[0-9a-f]{64}" | head -n 1) || true
	fi
	[[ $image =~ ^$IMAGE@sha256:[0-9a-f]{64}$ ]] || { warn "the release names no image digest"; exit 1; }
	printf '%s\n' "$image" >"$tmp/image"

	# The directory the server offers agents from: the builds and their stamp.
	cp "$tmp/files"/kloudview-agent-linux-* "$tmp/files/SHA256SUMS" "$tmp/files/VERSION" "$tmp/agent/"
	rm -rf "$tmp/files" "$tmp/sums"
	chmod 0755 "$tmp/agent" "$tmp/agent"/kloudview-agent-linux-*
	chmod 0644 "$tmp/agent/SHA256SUMS" "$tmp/agent/VERSION"
)

# The digest a release was published as. Pulled by it and tagged locally, so
# the tag compose names is the image that was published, whatever the
# registry's tag points at now.
pull_release() {
	local version="$1" digest
	digest=$(cat "$KV_DIR/releases/$version/image")
	say "Pulling $digest"
	docker pull -q "$digest" >/dev/null || die "cannot pull $digest; is this host logged in to ghcr.io?"
	docker tag "$digest" "$IMAGE:$version"
}

# Compose for one release, under the project that owns the data.
release_compose() {
	local project="$1" version="$2"
	shift 2
	KLOUDVIEW_VERSION="$version" KLOUDVIEW_AGENT_DIST="$KV_DIR/releases/$version/agent" \
		docker compose -p "$project" -f "$KV_DIR/releases/$version/compose.yml" --env-file "$ENV_FILE" "$@"
}

# Whether this release replaces the postgres container. Compose recreates a
# container whose definition differs from the one it was created with, and
# for postgres that is a restart of the database: a shutdown checkpoint, a
# start, and no ingest until it is back. Compared the way compose compares:
# the config hash it labels the container with, against the release's.
postgres_change() {
	local project="$1" version="$2" postgres="$3" running wanted
	running=$(docker inspect --format '{{index .Config.Labels "com.docker.compose.config-hash"}}' "$postgres" 2>/dev/null) || true
	wanted=$(release_compose "$project" "$version" config --hash postgres 2>/dev/null | awk '$1 == "postgres" {print $2}') || true
	if [[ -z $running || -z $wanted ]]; then
		printf 'unknown: compose cannot say whether postgres will be recreated'
	elif [[ $running == "$wanted" ]]; then
		printf 'kept running'
	else
		printf 'WILL BE RECREATED: its definition changed (command or settings), so the database restarts'
	fi
}

backup() {
	local project="$1" server="$2" postgres="$3" dir="$4" data_volume="${1}_kloudview-data" image
	mkdir -p "$dir"
	say "Backing up the database to $dir"
	docker exec "$postgres" pg_dump -U kloudview -d kloudview -Fc >"$dir/db.dump"
	[[ -s $dir/db.dump ]] || die "the database dump is empty"
	docker exec -i "$postgres" pg_restore -l >/dev/null <"$dir/db.dump" || die "the database dump does not read back"
	if docker volume inspect "$data_volume" >/dev/null 2>&1; then
		say "Backing up the $data_volume volume"
		image=$(docker inspect --format '{{.Config.Image}}' "$server")
		docker run --rm --user 0 --entrypoint tar -v "$data_volume:/data:ro" "$image" czf - -C /data . >"$dir/data.tgz"
	fi
	# What was running, so a rollback can start it again.
	{
		printf 'project=%s\n' "$project"
		printf 'image=%s\n' "$(docker inspect --format '{{.Config.Image}}' "$server")"
		printf 'version=%s\n' "$(running_version "$server")"
		printf 'working_dir=%s\n' "$(docker inspect --format '{{index .Config.Labels "com.docker.compose.project.working_dir"}}' "$server")"
		printf 'config_files=%s\n' "$(docker inspect --format '{{index .Config.Labels "com.docker.compose.project.config_files"}}' "$server")"
		printf 'agent_dist=%s\n' "$(docker inspect --format '{{range .Mounts}}{{if eq .Destination "/opt/kloudview/releases"}}{{.Source}}{{end}}{{end}}' "$server")"
	} >"$dir/meta"
}

meta_value() { grep -E "^$2=" "$1/meta" | head -n 1 | cut -d= -f2-; }

# KLOUDVIEW_PORT split into the address it names, brackets dropped, and the
# port: "9080", "127.0.0.1:9080" and "[::1]:9080" as compose reads them.
port_address() {
	local value="${1:-8080}" address=""
	[[ $value == *:* ]] && address="${value%:*}"
	address="${address#[}"
	printf '%s' "${address%]}"
}
port_number() {
	local value="${1:-8080}"
	printf '%s' "${value##*:}"
}

# Where the health check asks: the address the server is published on, or
# the loopback when it is published on every address.
healthz_url() {
	local value address
	value=$(env_value KLOUDVIEW_PORT)
	address=$(port_address "$value")
	case $address in
	"" | 0.0.0.0 | ::) address=127.0.0.1 ;;
	*:*) address="[$address]" ;;
	esac
	printf 'http://%s:%s/healthz' "$address" "$(port_number "$value")"
}

# The version the server reports, or its image tag when it is not answering.
running_version() {
	local version
	version=$(curl -fsS --max-time 3 "$(healthz_url)" 2>/dev/null | sed -n 's/.*"version":"\([^"]*\)".*/\1/p') || true
	if [[ -z $version && -n ${1:-} ]]; then version=$(docker inspect --format '{{.Config.Image}}' "$1" | sed -n 's/.*:\(v[0-9][^:]*\)$/\1/p'); fi
	printf '%s' "${version:-unknown}"
}

wait_healthy() {
	local project="$1" expected="$2" container status version
	# A server loading a large state takes a while to listen, and Docker can
	# mark it unhealthy before it does. Unhealthy is not final; only a
	# container that stopped is, and otherwise it has until the deadline.
	local deadline=$((SECONDS + KV_HEALTH_WAIT))
	while ((SECONDS < deadline)); do
		container=$(service_container "$project" server)
		status=$(docker inspect --format '{{if .State.Health}}{{.State.Health.Status}}{{else}}{{.State.Status}}{{end}}' "$container" 2>/dev/null || true)
		if [[ $status == healthy ]]; then
			version=$(curl -fsS --max-time 3 "$(healthz_url)" | sed -n 's/.*"version":"\([^"]*\)".*/\1/p') || true
			if [[ -z $expected || $version == "$expected" ]]; then return 0; fi
			warn "healthy, but reports version '$version', not $expected"
			return 1
		fi
		[[ $status == exited || $status == dead ]] && break
		sleep 2
	done
	warn "the server is ${status:-unknown} after waiting up to ${KV_HEALTH_WAIT}s"
	return 1
}

report_errors() {
	local container="$1" since="$2" lines
	# The server logs "2026/12/09 06:03:28 ERROR message key=value"; a JSON or
	# logfmt handler writes level=ERROR. A Go crash starts "panic:" or
	# "fatal error:". WARN and INFO are neither.
	lines=$(docker logs --since "$since" "$container" 2>&1 | grep -E '(^|[[:space:]])(ERROR|level=(ERROR|error)|"level":"ERROR")([[:space:]]|$|,)|^panic:|^fatal error:' || true)
	if [[ -n $lines ]]; then
		warn "errors in the server log since start:"
		tail -n 20 <<<"$lines" >&2
	else
		say "No errors in the server log since start"
	fi
}

prune_backups() {
	local old
	# The logs of deploys and rollbacks, as many as the backups kept.
	old=$(find "$KV_DIR/logs" -mindepth 1 -maxdepth 1 -type f -name '20*.log' 2>/dev/null | sort | head -n "-$KV_KEEP") || true
	if [[ -n $old ]]; then
		while IFS= read -r file; do rm -f -- "$file"; done <<<"$old"
	fi
	old=$(find "$KV_DIR/backups" -mindepth 1 -maxdepth 1 -type d -name '20*' | sort | head -n "-$KV_KEEP")
	[[ -z $old ]] && return
	say "Removing backups beyond the newest $KV_KEEP"
	while IFS= read -r dir; do rm -rf -- "$dir"; done <<<"$old"
}

# What the deploy means for agents, from KLOUDVIEW_AGENT_TARGET_VERSION: the
# server offers its builds only when the target names them, and naming them
# starts every agent's self-update.
agent_rollout_note() {
	local version="$1" target canary
	target=$(env_value KLOUDVIEW_AGENT_TARGET_VERSION)
	canary=$(env_value KLOUDVIEW_AGENT_CANARY)
	if [[ -z $target ]]; then
		printf 'no target set: agents stay on what they run (builds are there to install new ones)'
	elif [[ $target == "$version" ]]; then
		if [[ -n $canary ]]; then
			printf 'target %s: agents update, %s first, the rest after the soak' "$target" "$canary"
		else
			printf 'target %s: EVERY agent updates itself now (no KLOUDVIEW_AGENT_CANARY)' "$target"
		fi
	else
		printf 'target %s is not %s: the server withholds these builds and no agent updates' "$target" "$version"
	fi
}

# The server container runs the image the release was published as.
runs_release() {
	local project="$1" version="$2" running wanted
	running=$(docker inspect --format '{{.Image}}' "$(service_container "$project" server)")
	wanted=$(docker image inspect --format '{{.Id}}' "$(cat "$KV_DIR/releases/$version/image")")
	[[ -n $wanted && $running == "$wanted" ]] && return 0
	warn "the server runs image $running, not the published $wanted"
	return 1
}

# The running server must be published where .env says. Compose publishes
# KLOUDVIEW_PORT (default 8080, or address:port). A different port moves the
# server off the one agents and the console use, and the health check would
# then ask whatever else listens there. A different address either opens a
# server kept to one interface, such as 127.0.0.1 behind a proxy, to every
# network, or closes it to the agents.
check_port() {
	local server="$1" binding running_port running_addr wanted wanted_port wanted_addr
	binding=$(docker inspect --format '{{range $port, $bindings := .HostConfig.PortBindings}}{{if eq $port "8080/tcp"}}{{range $bindings}}{{.HostIp}}|{{.HostPort}} {{end}}{{end}}{{end}}' "$server" | awk '{print $1}')
	[[ -n $binding ]] || return 0
	running_addr="${binding%|*}" running_port="${binding##*|}"
	wanted=$(env_value KLOUDVIEW_PORT)
	wanted="${wanted:-8080}"
	wanted_port=$(port_number "$wanted")
	wanted_addr=$(port_address "$wanted")
	# No address, 0.0.0.0 and :: all mean every interface, as in healthz_url.
	[[ $running_addr == 0.0.0.0 || $running_addr == :: ]] && running_addr=""
	[[ $wanted_addr == 0.0.0.0 || $wanted_addr == :: ]] && wanted_addr=""
	if [[ $running_port != "$wanted_port" || $running_addr != "$wanted_addr" ]]; then
		# Written back the way compose reads it: an IPv6 address in brackets.
		local suggested="$running_addr"
		[[ $suggested == *:* ]] && suggested="[$suggested]"
		die "the running server is published on ${running_addr:-every address}, port $running_port, but $ENV_FILE gives KLOUDVIEW_PORT=$wanted; set KLOUDVIEW_PORT=${suggested:+$suggested:}$running_port there. Nothing was changed"
	fi
}

cmd_deploy() {
	local version="${1:-}"
	[[ $version =~ ^v[0-9]+\.[0-9]+\.[0-9]+$ ]] || die "usage: kv-reload.sh deploy vX.Y.Z"
	need docker curl sha256sum
	docker compose version >/dev/null 2>&1 || die "docker compose v2 is required"
	check_env_file

	local project server postgres previous stamp backup_dir started database
	project=$(find_project)
	server=$(service_container "$project" server)
	postgres=$(service_container "$project" postgres)
	[[ -n $postgres && -n $server ]] || die "project $project has no server or postgres container; a first install is not handled here"
	[[ $(docker inspect --format '{{.State.Running}}' "$postgres") == true ]] || die "postgres of $project is not running; nothing to back up from"
	check_secrets_match "$server" "$postgres"
	check_port "$server"
	previous=$(running_version "$server")

	fetch_release "$version"
	pull_release "$version"

	stamp=$(date -u +%Y%m%dT%H%M%SZ)
	backup_dir="$KV_DIR/backups/$stamp-$previous"
	database=$(postgres_change "$project" "$version" "$postgres")
	if [[ $database == WILL* ]]; then
		warn "postgres will be recreated: the database restarts with the server, which stays down longer, and agents drop the samples they send meanwhile (see docs/deployment.md)"
	fi
	cat <<EOF

  project   $project
  from      $previous ($(docker inspect --format '{{.Config.Image}}' "$server"))
  to        $version ($(cat "$KV_DIR/releases/$version/image"))
  backup    $backup_dir
  postgres  $database
  agents    $(agent_rollout_note "$version")

EOF
	confirm "$version"
	keep_going "deploy-$version"

	backup "$project" "$server" "$postgres" "$backup_dir"
	say "Starting $version"
	started=$(date -u +%Y-%m-%dT%H:%M:%SZ)
	if release_compose "$project" "$version" up -d --timeout "$KV_STOP_TIMEOUT" && wait_healthy "$project" "$version" && runs_release "$project" "$version"; then
		report_errors "$(service_container "$project" server)" "$started"
		log_history "deploy $previous -> $version OK backup=$(basename "$backup_dir")"
		prune_backups
		say "$version is running"
		return 0
	fi
	report_errors "$(service_container "$project" server)" "$started"
	log_history "deploy $previous -> $version FAILED backup=$(basename "$backup_dir")"
	die "$version did not come up healthy. To go back: kv-reload.sh rollback $(basename "$backup_dir")"
}

cmd_rollback() {
	local name="${1:-}" dir project image version working_dir config_files agent_dist server postgres
	local -a files=()
	[[ -n $name && $name != */* ]] || die "usage: kv-reload.sh rollback <backup> (see: kv-reload.sh status)"
	dir="$KV_DIR/backups/$name"
	[[ -s $dir/db.dump && -f $dir/meta ]] || die "$dir is not a complete backup"
	need docker
	check_env_file
	project=$(meta_value "$dir" project)
	image=$(meta_value "$dir" image)
	version=$(meta_value "$dir" version)
	working_dir=$(meta_value "$dir" working_dir)
	config_files=$(meta_value "$dir" config_files)
	agent_dist=$(meta_value "$dir" agent_dist)
	server=$(service_container "$project" server)
	postgres=$(service_container "$project" postgres)
	[[ -n $postgres ]] || die "project $project has no postgres container"
	# Everything the restart needs is checked before anything is restored.
	[[ -n $config_files ]] || die "the backup does not record how $image was started"
	[[ -z $working_dir || -d $working_dir ]] || die "$working_dir, where $image was started from, is gone"
	local file
	IFS=',' read -r -a files <<<"$config_files"
	for file in "${files[@]}"; do [[ -f $file ]] || die "$file, which started $image, is gone"; done
	docker image inspect "$image" >/dev/null 2>&1 || die "the image $image is no longer on this host"

	cat <<EOF

  project   $project
  restore   $dir (database$( [[ -f $dir/data.tgz ]] && printf ' and data volume'))
  start     $image (from $config_files)

  Everything written since that backup is lost.

EOF
	confirm ROLLBACK
	keep_going "rollback-$name"

	say "Stopping the server"
	[[ -n $server ]] && docker stop "$server" >/dev/null
	say "Restoring the database"
	docker exec "$postgres" psql -U kloudview -d postgres -v ON_ERROR_STOP=1 -qc 'DROP DATABASE IF EXISTS kloudview WITH (FORCE)' -c 'CREATE DATABASE kloudview OWNER kloudview TEMPLATE template0'
	docker exec -i "$postgres" pg_restore -U kloudview -d kloudview --no-owner --exit-on-error <"$dir/db.dump"
	if [[ -f $dir/data.tgz ]]; then
		say "Restoring the ${project}_kloudview-data volume"
		docker run --rm -i --user 0 --entrypoint sh -v "${project}_kloudview-data:/data" "$image" \
			-c 'find /data -mindepth 1 -delete && tar xzf - -C /data' <"$dir/data.tgz"
	fi

	say "Starting $image"
	local -a args=(-p "$project")
	for file in "${files[@]}"; do args+=(-f "$file"); done
	# A deployment started from a checkout reads that checkout's .env. Without
	# one, $ENV_FILE stands in: the deploy that took this backup checked it holds
	# the running token, key and database password, so the upstream compose's
	# development defaults never fill the gap.
	local env_file="$ENV_FILE"
	[[ -n $working_dir && -f $working_dir/.env && $config_files != "$KV_DIR"/releases/* ]] && env_file="$working_dir/.env"
	(
		cd "${working_dir:-$KV_DIR}"
		export KLOUDVIEW_AGENT_DIST="$agent_dist"
		[[ $image == "$IMAGE":* ]] && export KLOUDVIEW_VERSION="${image##*:}"
		docker compose "${args[@]}" --env-file "$env_file" up -d --no-build --timeout "$KV_STOP_TIMEOUT"
	)
	if wait_healthy "$project" ""; then
		log_history "rollback to $version from $name OK"
		say "Rolled back to $version"
	else
		log_history "rollback to $version from $name FAILED"
		die "the restored server did not come up healthy; see docker logs"
	fi
}

cmd_status() {
	need docker
	local project server
	project=$(find_project)
	server=$(service_container "$project" server)
	printf 'project   %s\n' "$project"
	printf 'image     %s\n' "$( [[ -n $server ]] && docker inspect --format '{{.Config.Image}} ({{.State.Status}})' "$server")"
	printf 'version   %s\n' "$(running_version "$server")"
	printf '\nhistory\n'
	tail -n 5 "$KV_DIR/history.log" 2>/dev/null | sed 's/^/  /' || true
	printf '\nbackups\n'
	find "$KV_DIR/backups" -mindepth 1 -maxdepth 1 -type d -printf '  %f\n' 2>/dev/null | sort | tail -n 5 || true
}

main() {
	local command="${1:-}"
	shift || true
	case $command in
	deploy | rollback)
		need flock
		mkdir -p "$KV_DIR"
		exec 9>"$KV_DIR/.lock"
		flock -n 9 || die "another deploy or rollback is running"
		"cmd_$command" "$@"
		;;
	status) cmd_status ;;
	*) sed -n '2,10p' "$0" | sed 's/^# \{0,1\}//'; exit 2 ;;
	esac
}

main "$@"
