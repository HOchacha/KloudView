#!/usr/bin/env bash
# The PostgreSQL memory settings have one set of defaults, written in five
# places: both compose files, the ansible role, .env.example and the table in
# docs/deployment.md. This fails when any of them names another setting or
# another value.
#
#   deploy/test/postgres-settings.sh [repository root]
set -euo pipefail
root="${1:-$(cd "$(dirname "$0")/../.." && pwd)}"

compose() { grep -oE '\$\{KLOUDVIEW_PG_[A-Z_]+:-[^}]*\}' "$root/$1" | sed -E 's/^\$\{([A-Z_]+):-(.*)\}$/\1=\2/' | sort; }
ansible() {
	sed -n '/^kloudview_server_postgres_settings:/,/^[^ ]/p' "$root/deploy/ansible/roles/kloudview_server/defaults/main.yml" |
		sed -nE 's/^  (KLOUDVIEW_PG_[A-Z_]+): *(.*)$/\1=\2/p' | sort
}
example() { grep -E '^KLOUDVIEW_PG_[A-Z_]+=' "$root/.env.example" | sort; }
docs() { sed -nE 's/^\| `(KLOUDVIEW_PG_[A-Z_]+)` \| `([^`]*)`.*/\1=\2/p' "$root/docs/deployment.md" | sort; }

want=$(compose deploy/ghcr/compose.yml)
[[ $(wc -l <<<"$want") -ge 6 ]] || { echo "deploy/ghcr/compose.yml names too few KLOUDVIEW_PG_ settings:"; echo "$want"; exit 1; }
fail=0
for source in "compose docker-compose.yml" ansible example docs; do
	got=$($source)
	if [[ $got != "$want" ]]; then
		echo "FAIL ${source#compose } differs from deploy/ghcr/compose.yml:"
		diff <(echo "$want") <(echo "$got") || true
		fail=1
	fi
done
[[ $fail == 0 ]] && echo "ok   PostgreSQL settings agree in all five places"
exit "$fail"
