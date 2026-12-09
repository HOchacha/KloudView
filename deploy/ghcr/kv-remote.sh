#!/usr/bin/env bash
# Runs kv-reload.sh on the production host over SSH, from an operator's
# machine. Nothing is copied unless asked: the host runs the copy that was
# installed and reviewed there, and every run checks it is the same as this one.
#
#   kv-remote.sh <ssh-target> install            put kv-reload.sh on the host
#   kv-remote.sh <ssh-target> deploy v0.3.1      back up, replace, check
#   kv-remote.sh <ssh-target> rollback <backup>  restore a backup
#   kv-remote.sh <ssh-target> status             version, history, backups
#
# <ssh-target> is anything ssh accepts: user@host or a Host from ~/.ssh/config.
# Environment: KV_REMOTE_DIR (default /opt/kloudview) and KV_SUDO (default
# sudo; set it empty when the SSH user runs docker itself). KV_PROJECT,
# KV_KEEP, KV_HEALTH_WAIT and KV_YES are passed on to kv-reload.sh when set.
#
# Every remote step that needs sudo runs on a terminal (ssh -t), so a sudo
# that asks for a password can ask.
set -euo pipefail

here=$(cd "$(dirname "$0")" && pwd)
script="$here/kv-reload.sh"
remote_dir="${KV_REMOTE_DIR:-/opt/kloudview}"
sudo="${KV_SUDO-sudo}"

target="${1:-}"
command="${2:-}"
[[ -n $target && -n $command ]] || { sed -n '2,14p' "$0" | sed 's/^# \{0,1\}//'; exit 2; }
shift 2

remote_script="$remote_dir/bin/kv-reload.sh"
quoted() { printf '%q ' "$@"; }
local_sum=$(sha256sum "$script" | cut -d' ' -f1)

case $command in
install)
	echo "Installing kv-reload.sh (${local_sum:0:12}) at $target:$remote_script"
	# Copied as the SSH user first; only the move into place needs sudo.
	# shellcheck disable=SC2029 # expanded here on purpose: the paths are ours.
	staged=$(ssh "$target" 'mktemp "${TMPDIR:-/tmp}/kv-reload.XXXXXX"')
	[[ -n $staged ]] || { echo "could not stage a file on $target" >&2; exit 1; }
	scp -q "$script" "$target:$staged"
	# The directory may already hold what others use, such as a checkout, so
	# its mode is set only when it is created here; bin is ours alone.
	inner="{ [ -d $(quoted "$remote_dir") ] || install -d -m 0700 $(quoted "$remote_dir"); } && install -d -m 0700 $(quoted "$remote_dir/bin") && install -m 0700 $(quoted "$staged" "$remote_script") && printf '%s  %s\n' $(quoted "$local_sum" "$remote_script") | sha256sum -c --quiet -"
	status=0
	# shellcheck disable=SC2029
	ssh -t "$target" "$sudo bash -c $(quoted "$inner")" || status=$?
	# shellcheck disable=SC2029
	ssh "$target" "rm -f $(quoted "$staged")" || true
	exit "$status"
	;;
deploy | rollback | status)
	# Settings kv-reload.sh reads, passed on when set here: sudo and ssh would
	# not carry them.
	passed=""
	for name in KV_PROJECT KV_KEEP KV_HEALTH_WAIT KV_YES; do
		if [[ -n ${!name:-} ]]; then passed+="$(quoted "$name=${!name}")"; fi
	done
	# The check and the run are one command on one terminal: sudo asks once,
	# and nothing can replace the script between the two.
	inner="if ! printf '%s  %s\n' $(quoted "$local_sum" "$remote_script") | sha256sum -c --quiet - >/dev/null 2>&1; then exit 86; fi; exec env KV_DIR=$(quoted "$remote_dir") $passed$(quoted "$remote_script" "$command" "$@")"
	status=0
	# shellcheck disable=SC2029
	ssh -t "$target" "$sudo bash -c $(quoted "$inner")" || status=$?
	if [[ $status == 86 ]]; then
		echo "kv-reload.sh on $target is missing or differs from this copy. Review the change, then: $0 $target install" >&2
	fi
	exit "$status"
	;;
*)
	echo "unknown command: $command" >&2
	exit 2
	;;
esac
