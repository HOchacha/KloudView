package api

import (
	"fmt"
	"net/http"
	"strings"
)

// agentInstallScript returns a POSIX shell installer. The token is taken as an
// argument rather than baked in, so the URL that fetches this script carries no
// secret and cannot leak one through a proxy or access log.
func (s *Server) agentInstallScript(w http.ResponseWriter, r *http.Request) {
	origin := requestOrigin(r)
	var digests strings.Builder
	for _, release := range s.agentReleases().Releases {
		fmt.Fprintf(&digests, "  %s) want=%s ;;\n", release.Arch, release.SHA256)
	}
	if digests.Len() == 0 {
		writeError(w, http.StatusServiceUnavailable, "no_releases", "the server has no agent builds to install")
		return
	}
	w.Header().Set("Content-Type", "text/x-shellscript; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	fmt.Fprintf(w, installScriptTemplate, installOptionsScript+persistJournalScript+remoteControlScript, digests.String(), origin, origin, origin)
}

// requestOrigin reconstructs the address the caller used, honouring the proxy
// headers a reverse proxy sets.
func requestOrigin(r *http.Request) string {
	scheme := "http"
	if r.TLS != nil {
		scheme = "https"
	}
	if forwarded := r.Header.Get("X-Forwarded-Proto"); forwarded != "" {
		scheme = forwarded
	}
	host := r.Host
	if forwarded := r.Header.Get("X-Forwarded-Host"); forwarded != "" {
		host = forwarded
	}
	return scheme + "://" + host
}

const installScriptTemplate = `#!/bin/sh
# KloudView agent installer. Usage:
#   curl -fsSL <server>/api/v1/agent-install.sh | sudo sh -s -- <enrollment-token> [options]
#
# The agent runs unprivileged, so each kind of collection needs a specific
# group. These options turn a collection off; the installer then neither grants
# its group nor enables it.
#
#   --no-logs         skip journal and /var/log access, and stop log streaming
#   --no-containers   skip container runtime access
#   --no-vms          skip the hypervisor, and discover no virtual machines
#   --no-persistent-journal
#                     leave journald as it is; by default the installer keeps
#                     the journal across reboots
#
# These two let the server act on the host, so they are off unless asked for,
# and refused when the server is reached over plain http:
#
#   --terminal        offer approval-gated shell sessions
#   --auto-update     let the server replace the agent binary
#
# --no-terminal and --no-auto-update are still accepted and keep them off.
set -eu
%s
parse_options "$@"
[ -n "$token" ] || token="${KLOUDVIEW_ENROLLMENT_TOKEN:-}"
[ -n "$token" ] || { echo "usage: sh -s -- <enrollment-token> [--no-logs] [--no-containers] [--no-vms] [--no-persistent-journal] [--terminal] [--auto-update]" >&2; exit 2; }
[ "$(id -u)" = "0" ] || { echo "run as root" >&2; exit 2; }
arch=$(uname -m)
case "$arch" in x86_64) arch=amd64 ;; aarch64) arch=arm64 ;; esac
case "$arch" in
%s  *) echo "no agent build for $arch" >&2; exit 1 ;;
esac

if ! id -u kloudview >/dev/null 2>&1; then
  if command -v useradd >/dev/null 2>&1; then
    useradd --system --home-dir /var/lib/kloudview --shell /usr/sbin/nologin kloudview
  elif command -v adduser >/dev/null 2>&1; then
    adduser -S -H -h /var/lib/kloudview -s /sbin/nologin kloudview
  else
    echo "cannot create the kloudview account on this system" >&2; exit 1
  fi
fi
install -d -o kloudview -g kloudview -m 0755 /var/lib/kloudview/bin

tmp=$(mktemp)
trap 'rm -f "$tmp"' EXIT
curl -fsSL -o "$tmp" "%s/api/v1/agent-releases/$arch"
got=$(sha256sum "$tmp" | cut -d' ' -f1)
[ "$got" = "$want" ] || { echo "checksum mismatch: $got != $want" >&2; exit 1; }
# Rename rather than overwrite: replacing a running executable in place fails
# with ETXTBSY, which is what a re-run hits.
install -o kloudview -g kloudview -m 0755 "$tmp" /var/lib/kloudview/bin/kloudview-agent.new
mv -f /var/lib/kloudview/bin/kloudview-agent.new /var/lib/kloudview/bin/kloudview-agent

# Group membership is what decides whether the agent can read anything: the
# system journal is root:systemd-journal 0640, /var/log is adm-readable, and
# container discovery goes through the runtime socket. Only the groups for the
# enabled collections are granted.
wanted=""
[ "$want_logs" = 1 ] && wanted="systemd-journal adm"
[ "$want_containers" = 1 ] && wanted="$wanted docker"
# The hypervisor socket is root:libvirt and 0660, so an agent outside that
# group reads no domains — and virsh reports no domains successfully, which is
# indistinguishable from a host that runs none.
[ "$want_vms" = 1 ] && wanted="$wanted libvirt"

for group in $wanted; do
  getent group "$group" >/dev/null 2>&1 || continue
  if command -v usermod >/dev/null 2>&1; then
    usermod -aG "$group" kloudview 2>/dev/null || true
  elif command -v addgroup >/dev/null 2>&1; then
    addgroup kloudview "$group" 2>/dev/null || true
  fi
done
extra=$(id -nG kloudview | tr ' ' '\n' | grep -E '^(systemd-journal|adm|docker|libvirt)$' | paste -sd' ' -)

# A group that does not exist on this host is skipped, which would otherwise
# leave the agent collecting nothing with no sign that it is doing so.
missing=""
for group in $wanted; do
  case " $extra " in *" $group "*) ;; *) missing="$missing $group" ;; esac
done

# The groups this host was installed to collect, re-granted at every start.
# Kept as a file because a unit line has systemd's quoting rules on top of the
# shell's, and this needs quotes.
cat > /var/lib/kloudview/bin/grant-collection-groups <<GRANT
#!/bin/sh
# Grant the agent account the collection groups that exist on this host now.
# The list is fixed at install time by the collections that were chosen; which
# of them exist is decided at every start. Silent when there is nothing to do;
# the agent reports what it cannot read.
set -u
for group in $wanted; do
  getent group "\$group" >/dev/null 2>&1 || continue
  id -nG kloudview 2>/dev/null | tr ' ' '\n' | grep -qx "\$group" && continue
  usermod -aG "\$group" kloudview 2>/dev/null ||
    addgroup kloudview "\$group" 2>/dev/null || true
done
exit 0
GRANT
chmod 0755 /var/lib/kloudview/bin/grant-collection-groups

install -d -m 0755 /etc/kloudview
remote_control "" "%s"
cat > /etc/kloudview/agent.env <<ENV
KLOUDVIEW_SERVER_URL=%s
KLOUDVIEW_ENROLLMENT_TOKEN=$token
KLOUDVIEW_AUTO_UPDATE=$([ "$want_auto_update" = 1 ] && echo true || echo false)
KLOUDVIEW_LOG_STREAM=$([ "$want_logs" = 1 ] && echo true || echo false)
KLOUDVIEW_TERMINAL_ENABLED=$([ "$want_terminal" = 1 ] && echo true || echo false)
ENV
chown root:kloudview /etc/kloudview/agent.env
chmod 0640 /etc/kloudview/agent.env

cat > /etc/systemd/system/kloudview-agent.service <<UNIT
[Unit]
Description=KloudView Infrastructure Agent
After=network-online.target
Wants=network-online.target

[Service]
Type=simple
User=kloudview
Group=kloudview
StateDirectory=kloudview
StateDirectoryMode=0700
EnvironmentFile=-/etc/kloudview/agent.env
SupplementaryGroups=$extra
# Run as root before the agent, and allowed to fail: a host that gains a
# hypervisor or a container runtime after the agent gains the group that reads
# it too, and that group did not exist to be granted at install time. systemd
# resolves the account's groups for each exec, so what this grants is in place
# for the agent below it. An agent that cannot read one collection is worth
# more than no agent, so a failure here does not keep the service down — the
# agent says what it could not read once it is running.
ExecStartPre=-+/var/lib/kloudview/bin/grant-collection-groups
ExecStart=/var/lib/kloudview/bin/kloudview-agent
Restart=always
RestartSec=5s
NoNewPrivileges=true
ProtectSystem=strict
ProtectHome=true
PrivateTmp=true
ProtectKernelTunables=true
ProtectKernelModules=true
ProtectControlGroups=true
RestrictSUIDSGID=true
LockPersonality=true

[Install]
WantedBy=multi-user.target
UNIT

[ "$want_persistent_journal" = 1 ] && persist_journal ""

systemctl daemon-reload
systemctl enable kloudview-agent
# restart rather than enable --now: on a re-run the unit is already active and
# would keep running the previous binary.
systemctl restart kloudview-agent

# The identity at /var/lib/kloudview/agent.json is left alone, so a re-run keeps
# the agent's existing registration and the new token simply goes unused.
sleep 2
systemctl --no-pager --lines=5 status kloudview-agent
echo "kloudview-agent $(/var/lib/kloudview/bin/kloudview-agent --version) installed"
echo "groups granted: ${extra:-none}"
echo "terminal: $([ "$want_terminal" = 1 ] && echo on || echo off)"
echo "auto-update: $([ "$want_auto_update" = 1 ] && echo on || echo off)"
[ -z "$remote_notes" ] || printf '%%s' "$remote_notes" >&2
if [ -n "$missing" ]; then
  echo "WARNING: no such group on this host:$missing" >&2
  case "$missing" in
    *systemd-journal*|*adm*) echo "WARNING: the agent cannot read the journal, so log collection will report nothing" >&2 ;;
  esac
  case "$missing" in
    *docker*) echo "WARNING: the agent cannot reach the container runtime, so containers will not be discovered" >&2 ;;
  esac
  case "$missing" in
    *libvirt*) echo "WARNING: the agent cannot reach the hypervisor, so virtual machines will not be discovered" >&2 ;;
  esac
fi
`

// installOptionsScript reads the installer's arguments into want_* settings.
// A function, like persistJournalScript, so a test can run it.
const installOptionsScript = `
parse_options() {
  token=""
  want_logs=1
  want_containers=1
  want_vms=1
  want_terminal=0
  want_auto_update=0
  want_persistent_journal=1
  for arg in "$@"; do
    case "$arg" in
      --no-logs) want_logs=0 ;;
      --no-containers) want_containers=0 ;;
      --no-vms) want_vms=0 ;;
      --terminal) want_terminal=1 ;;
      --no-terminal) want_terminal=0 ;;
      --auto-update) want_auto_update=1 ;;
      --no-auto-update) want_auto_update=0 ;;
      --no-persistent-journal) want_persistent_journal=0 ;;
      -*) echo "unknown option: $arg" >&2; exit 2 ;;
      *) token="$arg" ;;
    esac
  done
}
`

// persistJournalScript keeps the journal across reboots, so the logs that say
// why a node went down are still there when it comes back. It is a function of
// the root it works under so a test can run it against a scratch directory.
const persistJournalScript = `
# journald keeps the journal across reboots only when /var/log/journal exists
# (Storage=auto, its default). A Storage= the host already sets is the
# operator's and is left alone.
journal_storage_set_in() { # root: the first config file that sets Storage=
  for f in "$1/etc/systemd/journald.conf" "$1"/etc/systemd/journald.conf.d/*.conf \
    "$1"/run/systemd/journald.conf.d/*.conf "$1"/usr/lib/systemd/journald.conf.d/*.conf; do
    [ -f "$f" ] || continue
    grep -qE "^[[:space:]]*Storage[[:space:]]*=" "$f" && { echo "$f"; return 0; }
  done
  return 1
}
persist_journal() { # root
  [ -d "$1/run/systemd/system" ] || { echo "journal: not a systemd host, left alone"; return 0; }
  if set_by=$(journal_storage_set_in "$1"); then
    echo "journal: Storage= is set in $set_by, left alone"
  elif [ -d "$1/var/log/journal" ]; then
    echo "journal: already kept across reboots"
  else
    mkdir -p "$1/var/log/journal"
    # Ownership, mode and ACLs as systemd's own tmpfiles.d sets them.
    systemd-tmpfiles --create --prefix "$1/var/log/journal" || true
    echo "journal: created /var/log/journal, so the journal is kept across reboots"
    # An agent is worth installing even where journald would not take this.
    journalctl --flush || echo "WARNING: the journal was not moved to /var/log/journal; it will be from the next boot" >&2
  fi
  return 0
}
`

// remoteControlScript decides whether the agent offers a shell and takes
// builds from the server. Both let whoever controls the agent's connection run
// code on the host, so over plain http anyone on the network path between them
// could, and the installer refuses them there. Like persistJournalScript it
// works under a root so a test can run it against a scratch directory.
const remoteControlScript = `
# https, or http to this host itself, where there is no network path between
# the agent and the server. The host is matched whole: 127.0.0.1.example.com
# is not loopback.
server_url_is_private() { # url
  case "$1" in https://*) return 0 ;; http://*) ;; *) return 1 ;; esac
  host=${1#http://}
  host=${host%%/*}
  case "$host" in
    127.0.0.1|127.0.0.1:*|localhost|localhost:*|"[::1]"|"[::1]:"*) return 0 ;;
  esac
  return 1
}
remote_refused() { # option url
  remote_notes="${remote_notes}WARNING: --$1 refused: the server is $2, plain http, where anyone on the network path could send this host commands or a binary. Serve the console over https (docs/agent-installation.md, Terminal and automatic updates) and run the installer again with its https address.
"
}
# A rerun rewrites agent.env, so a host that had one of these on loses it
# unless it is asked for again. Said, so it is not turned off silently.
remote_turned_off() { # root key option now
  [ "$4" = 0 ] || return 0
  [ "$(sed -n "s/^KLOUDVIEW_$2=//p" "$1/etc/kloudview/agent.env" 2>/dev/null)" = true ] || return 0
  remote_notes="${remote_notes}NOTE: $3 was on for this host and is now off. Run the installer with --$3 over https to keep it.
"
}
# remote_control root url: settles want_terminal and want_auto_update, and
# collects in remote_notes what the operator must be told.
remote_control() {
  remote_notes=""
  if ! server_url_is_private "$2"; then
    [ "$want_terminal" = 1 ] && remote_refused terminal "$2"
    [ "$want_auto_update" = 1 ] && remote_refused auto-update "$2"
    want_terminal=0
    want_auto_update=0
  fi
  remote_turned_off "$1" TERMINAL_ENABLED terminal "$want_terminal"
  remote_turned_off "$1" AUTO_UPDATE auto-update "$want_auto_update"
  return 0
}
`
