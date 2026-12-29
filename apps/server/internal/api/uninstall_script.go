package api

import (
	"fmt"
	"net/http"
)

// agentUninstallScript returns a POSIX shell uninstaller, the mirror of the
// installer. It carries no token because it enrols nothing: everything it
// touches is on the host it runs on.
//
// It leaves nothing behind, identity included: an agent id is derived from the
// hostname, so a host set up again enrols into the record it had before.
//
// It stops at the edge of the host. Removing an agent in the console also takes
// its node, every resource under it and their history - a separate decision,
// made while looking at what it costs.
func (s *Server) agentUninstallScript(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/x-shellscript; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	fmt.Fprint(w, uninstallScriptTemplate)
}

const uninstallScriptTemplate = `#!/bin/sh
# KloudView agent uninstaller. Usage:
#   curl -fsSL <server>/api/v1/agent-uninstall.sh | sudo sh
#
# Takes the agent off this host and nothing else. The console keeps the node,
# its resources and their history; the agent simply stops reporting and goes
# offline. Remove it there as well only when you mean to discard that history.
#
# Nothing is kept, identity included. Setting the host up again enrols into the
# same record, because an agent id comes from the hostname.
#
#   --dry-run  print what would be removed and change nothing
set -eu

dry_run=0
for arg in "$@"; do
  case "$arg" in
    --dry-run) dry_run=1 ;;
    -*) echo "unknown option: $arg" >&2; exit 2 ;;
    *) echo "unexpected argument: $arg" >&2; exit 2 ;;
  esac
done
[ "$(id -u)" = "0" ] || { echo "run as root" >&2; exit 2; }

run() {
  if [ "$dry_run" = 1 ]; then
    echo "would: $*"
  else
    "$@"
  fi
}

found=0
[ -f /etc/systemd/system/kloudview-agent.service ] && found=1
[ -d /var/lib/kloudview ] && found=1
[ -d /etc/kloudview ] && found=1
[ -f /usr/local/lib/kloudview/kloudview-actuator ] && found=1
[ -d /var/lib/kloudview-actuator ] && found=1
id -u kloudview >/dev/null 2>&1 && found=1
if [ "$found" = 0 ]; then
  echo "no kloudview agent on this host"
  exit 0
fi

# The actuator comes off first, and the hold it may be keeping comes off
# before that. A host uninstalled with a service still fenced would be left
# with that service masked, no actuator to release it, and nothing on the
# host saying why it will not start -- which is the one way this product can
# leave a bank worse off than it found it.
#
# Every unit it lets go of is named, with the command to start it again,
# because letting a hold go does not start a service and whoever runs this
# has to decide that for themselves.
if [ -x /usr/local/lib/kloudview/kloudview-actuator ]; then
  if [ "$dry_run" = 1 ]; then
    echo "would: /usr/local/lib/kloudview/kloudview-actuator actuator release"
    /usr/local/lib/kloudview/kloudview-actuator actuator check 2>/dev/null | grep "^held:" || true
  else
    released=$(/usr/local/lib/kloudview/kloudview-actuator actuator release 2>&1 |
      grep -v "^no unit is being held stopped" || true)
    if [ -n "$released" ]; then
      echo "the actuator was holding these services down and has let them go:"
      echo "$released" | sed 's/^/  /'
    fi
  fi
fi
if command -v systemctl >/dev/null 2>&1; then
  for unit in kloudview-actuator.socket kloudview-actuator.service; do
    if systemctl list-unit-files "$unit" >/dev/null 2>&1; then
      run systemctl disable --now "$unit" 2>/dev/null || true
    fi
  done
fi
run rm -f /etc/systemd/system/kloudview-actuator.socket /etc/systemd/system/kloudview-actuator.service
run rm -f /usr/local/lib/kloudview/kloudview-actuator
# Only if this product put nothing else there.
rmdir /usr/local/lib/kloudview 2>/dev/null || true
# The journal and the record of what was held. Unlike --no-actuator on the
# installer, which keeps them because the host carries on, this is a
# decommission: the host is losing the agent as well, so nothing is left to
# read them.
run rm -rf /var/lib/kloudview-actuator
run rm -f /run/kloudview-actuator.sock

if command -v systemctl >/dev/null 2>&1; then
  if systemctl list-unit-files kloudview-agent.service >/dev/null 2>&1; then
    # Stopping before anything is removed: a unit whose binary disappears
    # underneath it restarts into a file that is no longer there.
    run systemctl disable --now kloudview-agent 2>/dev/null || true
  fi
fi
# The unit file goes whether or not this host can run systemctl. An install
# that got as far as writing it and no further leaves one behind, and a
# uninstaller that skipped it would report a clean host while the file sat
# there waiting for the next boot that did have systemd.
run rm -f /etc/systemd/system/kloudview-agent.service
if command -v systemctl >/dev/null 2>&1; then
  run systemctl daemon-reload
fi

run rm -rf /etc/kloudview

# The binary, and the identity and credential beside it.
run rm -rf /var/lib/kloudview

# The account owns nothing once its directory is gone, and its group
# memberships go with it.
if id -u kloudview >/dev/null 2>&1; then
  if command -v userdel >/dev/null 2>&1; then
    run userdel kloudview 2>/dev/null || true
  elif command -v deluser >/dev/null 2>&1; then
    run deluser kloudview 2>/dev/null || true
  fi
fi
if getent group kloudview >/dev/null 2>&1; then
  if command -v groupdel >/dev/null 2>&1; then
    run groupdel kloudview 2>/dev/null || true
  fi
fi

if [ "$dry_run" = 1 ]; then
  echo "dry run: nothing was changed"
  exit 0
fi
echo "kloudview-agent removed from $(hostname)"
echo "nothing kloudview is left on this host"
echo "the console still lists this node; remove it there to discard its history"
`
