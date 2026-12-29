#!/bin/sh
# kloudview-backup-result.sh writes one KloudView backup result file.
#
# Run it after your own backup command. KloudView reads the file it writes
# and reports what the backup covers, when it last ran, how big it is and
# whether anybody has read it back. KloudView does not run your backup tool
# and never will: this file is how a tool KloudView does not read tells it
# what happened.
#
#   started=$(date -u +%Y-%m-%dT%H:%M:%SZ)
#   if tar -cf /mnt/tape/share.tar /export/share; then result=ok; else result=failed; fi
#   kloudview-backup-result.sh \
#     --out /var/lib/kloudview/backup-result/tape-nightly.json \
#     --source tape-nightly \
#     --started "$started" \
#     --finished "$(date -u +%Y-%m-%dT%H:%M:%SZ)" \
#     --result "$result" \
#     --size "$(stat -c %s /mnt/tape/share.tar)" \
#     --path /export/share \
#     --site dr-site-b --medium tape \
#     --deletable no
#
# --source must be the name that /etc/kloudview/protection.json gives this
# source, and --out the path it gives. A file naming another source is
# refused, so a declaration pointing at the wrong file cannot report one
# backup's evidence under another backup's name.
#
# POSIX sh and no jq. The document is written under a temporary name and
# moved into place, so a reader never sees half of one.

set -eu

usage() {
	cat >&2 <<'EOF'
usage: kloudview-backup-result.sh --out FILE --source NAME --result WORD
                                  [--started TIME] [--finished TIME]
                                  [--id TEXT] [--type TEXT] [--error TEXT]
                                  [--size BYTES] [--path DIR]... [--database NAME]
                                  [--site LABEL] [--medium LABEL]
                                  [--deletable yes|no]
                                  [--verification passed|failed|none]
                                  [--verified-at TIME]

TIME is RFC 3339 in UTC, which date writes as: date -u +%Y-%m-%dT%H:%M:%SZ
--result and --type are your tool's own words. --site and --medium are
yours: a copy on the same disk as the thing it protects is not a disaster
recovery copy, and only you can say which copy is which.
EOF
	exit 2
}

fail() {
	echo "kloudview-backup-result.sh: $1" >&2
	exit 2
}

# esc makes one JSON string body: the two characters JSON escapes, and no
# control character at all, since a raw one is not a JSON string.
esc() {
	printf '%s' "$1" | tr -d '\000-\037' | sed -e 's/\\/\\\\/g' -e 's/"/\\"/g'
}

out=
source_name=
id=
kind=
started=
finished=
result=
error=
size=
database=
site=
medium=
deletable=
verification=
verified_at=
paths=

while [ $# -gt 0 ]; do
	case "$1" in
	--out) out=${2?missing value}; shift 2 ;;
	--source) source_name=${2?missing value}; shift 2 ;;
	--id) id=${2?missing value}; shift 2 ;;
	--type) kind=${2?missing value}; shift 2 ;;
	--started) started=${2?missing value}; shift 2 ;;
	--finished) finished=${2?missing value}; shift 2 ;;
	--result) result=${2?missing value}; shift 2 ;;
	--error) error=${2?missing value}; shift 2 ;;
	--size) size=${2?missing value}; shift 2 ;;
	--database) database=${2?missing value}; shift 2 ;;
	--site) site=${2?missing value}; shift 2 ;;
	--medium) medium=${2?missing value}; shift 2 ;;
	--deletable) deletable=${2?missing value}; shift 2 ;;
	--verification) verification=${2?missing value}; shift 2 ;;
	--verified-at) verified_at=${2?missing value}; shift 2 ;;
	--path)
		case "${2?missing value}" in
		/*) ;;
		*) fail "--path takes an absolute path" ;;
		esac
		paths="${paths}${paths:+, }\"$(esc "$2")\""
		shift 2
		;;
	-h | --help) usage ;;
	*) fail "unknown option $1" ;;
	esac
done

[ -n "$out" ] || usage
[ -n "$source_name" ] || usage
[ -n "$result" ] || usage

case "$deletable" in
'' | yes | no) ;;
*) fail "--deletable takes yes or no" ;;
esac

case "$verification" in
'' | passed | failed | none) ;;
*) fail "--verification takes passed, failed or none" ;;
esac

case "$size" in
'') ;;
*[!0-9]*) fail "--size takes a whole number of bytes" ;;
esac

# text prints one line of the document, and nothing when the value is empty:
# a field KloudView is not told about is left out rather than sent as "".
text() {
	if [ -n "$2" ]; then
		printf '  "%s": "%s",\n' "$1" "$(esc "$2")"
	fi
}

mkdir -p "$(dirname "$out")"
temp="$out.tmp.$$"
trap 'rm -f "$temp"' EXIT INT TERM

{
	printf '{\n'
	printf '  "version": 1,\n'
	text source "$source_name"
	text id "$id"
	text type "$kind"
	text startedAt "$started"
	text finishedAt "$finished"
	text result "$result"
	text error "$error"
	if [ -n "$size" ]; then
		printf '  "sizeBytes": %s,\n' "$size"
	fi
	printf '  "covers": {"paths": [%s], "database": "%s"},\n' "$paths" "$(esc "$database")"
	printf '  "location": {"site": "%s", "medium": "%s"}' "$(esc "$site")" "$(esc "$medium")"
	if [ "$deletable" = yes ]; then
		printf ',\n  "deletable": true'
	elif [ "$deletable" = no ]; then
		printf ',\n  "deletable": false'
	fi
	if [ -n "$verification" ]; then
		printf ',\n  "verification": {"result": "%s"' "$verification"
		if [ -n "$verified_at" ]; then
			printf ', "at": "%s"' "$(esc "$verified_at")"
		fi
		printf '}'
	fi
	printf '\n}\n'
} >"$temp"

mv -- "$temp" "$out"
trap - EXIT INT TERM
