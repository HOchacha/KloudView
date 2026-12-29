#!/usr/bin/env bash
# The PostgreSQL memory settings have one set of server defaults, written in
# five places: deploy/ghcr/compose.yml, the ansible role, .env.example (as
# commented lines) and the table in docs/deployment.md, plus docker-compose.yml,
# which names the same settings but may differ on exactly the development
# values listed in dev_overrides. This fails on any other difference.
#
#   deploy/test/postgres-settings.sh [repository root]
set -euo pipefail
root="${1:-$(cd "$(dirname "$0")/../.." && pwd)}"

compose() { grep -oE '\$\{KLOUDVIEW_PG_[A-Z_]+:-[^}]*\}' "$root/$1" | sed -E 's/^\$\{([A-Z_]+):-(.*)\}$/\1=\2/' | sort; }
ansible() {
	sed -n '/^kloudview_server_postgres_settings:/,/^[^ ]/p' "$root/deploy/ansible/roles/kloudview_server/defaults/main.yml" |
		sed -nE 's/^  (KLOUDVIEW_PG_[A-Z_]+): *(.*)$/\1=\2/p' | sort
}
example() { sed -nE 's/^# (KLOUDVIEW_PG_[A-Z_]+=.*)$/\1/p' "$root/.env.example" | sort; }

# docker-compose.yml is for development, so these settings, and only these,
# default lower there. Anything else must match the server defaults.
dev_overrides='KLOUDVIEW_PG_EFFECTIVE_CACHE_SIZE=2GB
KLOUDVIEW_PG_MAINTENANCE_WORK_MEM=256MB
KLOUDVIEW_PG_SHARED_BUFFERS=512MB
KLOUDVIEW_PG_SHM_SIZE=256m'
dev_expected() {
	local key line
	while IFS= read -r line; do
		key=${line%%=*}
		grep -E "^$key=" <<<"$dev_overrides" || echo "$line"
	done <<<"$want"
}
docs() { sed -nE 's/^\| `(KLOUDVIEW_PG_[A-Z_]+)` \| `([^`]*)`.*/\1=\2/p' "$root/docs/deployment.md" | sort; }

want=$(compose deploy/ghcr/compose.yml)
[[ $(wc -l <<<"$want") -ge 6 ]] || { echo "deploy/ghcr/compose.yml names too few KLOUDVIEW_PG_ settings:"; echo "$want"; exit 1; }
fail=0
check() {
	local name=$1 expected=$2 got=$3
	if [[ $got != "$expected" ]]; then
		echo "FAIL $name differs from what it should be:"
		diff <(echo "$expected") <(echo "$got") || true
		fail=1
	fi
}
check docker-compose.yml "$(dev_expected | sort)" "$(compose docker-compose.yml)"
check ansible "$want" "$(ansible)"
check .env.example "$want" "$(example)"
check docs/deployment.md "$want" "$(docs)"
[[ $fail == 0 ]] && echo "ok   PostgreSQL settings agree in all five places (docker-compose.yml with its listed development values)"
exit "$fail"
