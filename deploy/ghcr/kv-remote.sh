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
# sudo; set it empty when the SSH user runs docker itself).
set -euo pipefail

here=$(cd "$(dirname "$0")" && pwd)
script="$here/kv-reload.sh"
remote_dir="${KV_REMOTE_DIR:-/opt/kloudview}"
sudo="${KV_SUDO-sudo}"

target="${1:-}"
command="${2:-}"
[[ -n $target && -n $command ]] || { sed -n '2,13p' "$0" | sed 's/^# \{0,1\}//'; exit 2; }
shift 2

remote_script="$remote_dir/bin/kv-reload.sh"
quoted() { printf '%q ' "$@"; }

case $command in
install)
	echo "Installing kv-reload.sh ($(sha256sum "$script" | cut -c1-12)) at $target:$remote_script"
	# shellcheck disable=SC2029 # expanded here on purpose: the paths are ours.
	ssh "$target" "$sudo install -d -m 0700 $(quoted "$remote_dir" "$remote_dir/bin") && $sudo install -m 0700 /dev/stdin $(quoted "$remote_script")" <"$script"
	;;
deploy | rollback | status)
	local_sum=$(sha256sum "$script" | cut -d' ' -f1)
	# shellcheck disable=SC2029
	remote_sum=$(ssh "$target" "$sudo sha256sum $(quoted "$remote_script")" 2>/dev/null | cut -d' ' -f1) || true
	if [[ -z $remote_sum ]]; then
		echo "kv-reload.sh is not installed on $target. Run: $0 $target install" >&2
		exit 1
	fi
	if [[ $remote_sum != "$local_sum" ]]; then
		echo "kv-reload.sh on $target differs from this copy. Review the change, then: $0 $target install" >&2
		exit 1
	fi
	# -t: the confirmation prompt reads from the terminal.
	# shellcheck disable=SC2029
	ssh -t "$target" "$sudo env KV_DIR=$(quoted "$remote_dir") $(quoted "$remote_script" "$command" "$@")"
	;;
*)
	echo "unknown command: $command" >&2
	exit 2
	;;
esac
