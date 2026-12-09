#!/usr/bin/env bash
# Writes the fake GitHub's files for release v0.3.1 of owner/repo into $1,
# served at $2. VARIANT changes one thing about it:
#   draft        the release is a draft
#   missing      there is no such release
#   offmain      the tag is not on main
#   tagimage     IMAGE names a tag, not a digest
#   otherscript  the script served is not the blob the commit's tree names
set -e
dir="$1" base="$2" here=$(cd "$(dirname "$0")" && pwd)
script="$here/../../ghcr/kv-reload.sh"
commit=$(printf 'c%.0s' $(seq 1 40))
api="$dir/repos/owner/repo"
rm -rf "$dir"; mkdir -p "$api/releases/tags" "$api/compare" "$api/contents/deploy/ghcr" "$api/git/trees" "$dir/dl"

draft=false; [[ ${VARIANT:-} == draft ]] && draft=true
[[ ${VARIANT:-} == missing ]] || printf '{"draft":%s,"prerelease":false,"assets":[{"name":"IMAGE","browser_download_url":"%s/dl/IMAGE"}]}' \
	"$draft" "$base" >"$api/releases/tags/v0.3.1"

if [[ ${VARIANT:-} == tagimage ]]; then
	echo ghcr.io/hochacha/kloudview-server:v0.3.1 >"$dir/dl/IMAGE"
else
	echo "ghcr.io/hochacha/kloudview-server@sha256:$(printf 'a%.0s' $(seq 1 64))" >"$dir/dl/IMAGE"
fi

status=behind; [[ ${VARIANT:-} == offmain ]] && status=diverged
printf '{"status":"%s","merge_base_commit":{"sha":"%s"}}' "$status" "$commit" >"$api/compare/main...v0.3.1"

served="$script"
if [[ ${VARIANT:-} == otherscript ]]; then served="$dir/other"; { cat "$script"; echo '# changed'; } >"$served"; fi
printf '{"content":"%s"}' "$(base64 -w 76 "$served" | sed ':a;N;$!ba;s/\n/\\n/g')" >"$api/contents/deploy/ghcr/kv-reload.sh"
printf '{"truncated":false,"tree":[{"path":"deploy/ghcr/kv-reload.sh","sha":"%s"}]}' "$(git hash-object "$script")" >"$api/git/trees/$commit"
