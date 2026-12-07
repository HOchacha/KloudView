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
#
# Environment: KV_DIR, KV_PROJECT (compose project, found from the database
# volume when unset), KV_REPO (default HOchacha/KloudView), KV_KEEP (backups
# kept, default 14), KV_YES=1 (no confirmation prompt).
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
	if [[ -f $dir/.verified ]]; then return; fi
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
download_release() (
	set -e
	version="$1" tmp="$2"
	base="https://github.com/$KV_REPO/releases/download/$version"
	curl -fsSL --proto '=https' -o "$tmp/compose.yml" "https://raw.githubusercontent.com/$KV_REPO/$version/deploy/ghcr/compose.yml"
	mkdir -p "$tmp/agent"
	for asset in kloudview-agent-linux-amd64 kloudview-agent-linux-arm64 SHA256SUMS VERSION; do
		curl -fsSL --proto '=https' -o "$tmp/agent/$asset" "$base/$asset"
	done
	cd "$tmp/agent"
	# SHA256SUMS names the files as the build wrote them, under dist/.
	sed 's#  dist/#  #' SHA256SUMS | sha256sum -c --quiet - || { warn "agent builds do not match SHA256SUMS"; exit 1; }
	stamped=$(tr -d '[:space:]' <VERSION)
	[[ $stamped == "$version" ]] || { warn "agent builds are stamped $stamped, not $version"; exit 1; }
	chmod 0755 . kloudview-agent-linux-*
	chmod 0644 SHA256SUMS VERSION
)

# Compose for one release, under the project that owns the data.
release_compose() {
	local project="$1" version="$2"
	shift 2
	KLOUDVIEW_VERSION="$version" KLOUDVIEW_AGENT_DIST="$KV_DIR/releases/$version/agent" \
		docker compose -p "$project" -f "$KV_DIR/releases/$version/compose.yml" --env-file "$ENV_FILE" "$@"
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

# The version the server reports, or its image tag when it is not answering.
running_version() {
	local port version
	port=$(env_value KLOUDVIEW_PORT)
	version=$(curl -fsS --max-time 3 "http://127.0.0.1:${port:-8080}/healthz" 2>/dev/null | sed -n 's/.*"version":"\([^"]*\)".*/\1/p') || true
	if [[ -z $version && -n ${1:-} ]]; then version=$(docker inspect --format '{{.Config.Image}}' "$1" | sed -n 's/.*:\(v[0-9][^:]*\)$/\1/p'); fi
	printf '%s' "${version:-unknown}"
}

wait_healthy() {
	local project="$1" expected="$2" container status version port
	port=$(env_value KLOUDVIEW_PORT)
	for _ in $(seq 1 60); do
		container=$(service_container "$project" server)
		status=$(docker inspect --format '{{if .State.Health}}{{.State.Health.Status}}{{else}}{{.State.Status}}{{end}}' "$container" 2>/dev/null || true)
		if [[ $status == healthy ]]; then
			version=$(curl -fsS --max-time 3 "http://127.0.0.1:${port:-8080}/healthz" | sed -n 's/.*"version":"\([^"]*\)".*/\1/p') || true
			if [[ -z $expected || $version == "$expected" ]]; then return 0; fi
			warn "healthy, but reports version '$version', not $expected"
			return 1
		fi
		[[ $status == unhealthy || $status == exited || $status == dead ]] && break
		sleep 2
	done
	warn "the server is $status after waiting"
	return 1
}

report_errors() {
	local container="$1" since="$2" lines
	lines=$(docker logs --since "$since" "$container" 2>&1 | grep -E 'level=ERROR|panic:|fatal' || true)
	if [[ -n $lines ]]; then
		warn "errors in the server log since start:"
		tail -n 20 <<<"$lines" >&2
	else
		say "No errors in the server log since start"
	fi
}

prune_backups() {
	local old
	old=$(find "$KV_DIR/backups" -mindepth 1 -maxdepth 1 -type d -name '20*' | sort | head -n "-$KV_KEEP")
	[[ -z $old ]] && return
	say "Removing backups beyond the newest $KV_KEEP"
	while IFS= read -r dir; do rm -rf -- "$dir"; done <<<"$old"
}

cmd_deploy() {
	local version="${1:-}"
	[[ $version =~ ^v[0-9]+\.[0-9]+\.[0-9]+$ ]] || die "usage: kv-reload.sh deploy vX.Y.Z"
	need docker curl sha256sum
	docker compose version >/dev/null 2>&1 || die "docker compose v2 is required"
	check_env_file

	local project server postgres previous stamp backup_dir started
	project=$(find_project)
	server=$(service_container "$project" server)
	postgres=$(service_container "$project" postgres)
	[[ -n $postgres && -n $server ]] || die "project $project has no server or postgres container; a first install is not handled here"
	[[ $(docker inspect --format '{{.State.Running}}' "$postgres") == true ]] || die "postgres of $project is not running; nothing to back up from"
	check_secrets_match "$server" "$postgres"
	previous=$(running_version "$server")

	fetch_release "$version"
	say "Pulling $IMAGE:$version"
	docker pull -q "$IMAGE:$version" >/dev/null || die "cannot pull $IMAGE:$version; is this host logged in to ghcr.io?"

	stamp=$(date -u +%Y%m%dT%H%M%SZ)
	backup_dir="$KV_DIR/backups/$stamp-$previous"
	cat <<EOF

  project   $project
  from      $previous ($(docker inspect --format '{{.Config.Image}}' "$server"))
  to        $version ($IMAGE:$version)
  backup    $backup_dir
  agents    KLOUDVIEW_AGENT_TARGET_VERSION=$(env_value KLOUDVIEW_AGENT_TARGET_VERSION)

EOF
	confirm "$version"

	backup "$project" "$server" "$postgres" "$backup_dir"
	say "Starting $version"
	started=$(date -u +%Y-%m-%dT%H:%M:%SZ)
	if release_compose "$project" "$version" up -d && wait_healthy "$project" "$version"; then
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
	local env_file="$ENV_FILE"
	[[ -n $working_dir && -f $working_dir/.env && $config_files != "$KV_DIR"/releases/* ]] && env_file="$working_dir/.env"
	(
		cd "${working_dir:-$KV_DIR}"
		export KLOUDVIEW_AGENT_DIST="$agent_dist"
		[[ $image == "$IMAGE":* ]] && export KLOUDVIEW_VERSION="${image##*:}"
		docker compose "${args[@]}" --env-file "$env_file" up -d --no-build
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
