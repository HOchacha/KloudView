package api

import (
	"errors"
	"fmt"
	"net/http"
	"net/netip"
	"regexp"
	"strconv"
	"strings"
)

// agentInstallScript returns a POSIX shell installer. The token is taken as an
// argument rather than baked in, so the URL that fetches this script carries no
// secret and cannot leak one through a proxy or access log.
func (s *Server) agentInstallScript(w http.ResponseWriter, r *http.Request) {
	origin, err := s.installOrigin(r)
	if err != nil {
		if s.publicURL != "" {
			writeError(w, http.StatusInternalServerError, "origin_unverified", "KLOUDVIEW_PUBLIC_URL: "+err.Error()+"; it must be scheme://host[:port] (docs/deployment.md)")
			return
		}
		writeError(w, http.StatusBadRequest, "origin_unverified", err.Error()+"; set KLOUDVIEW_PUBLIC_URL to the address agents reach this server on (docs/deployment.md)")
		return
	}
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
	fmt.Fprint(w, installScript(origin, digests.String()))
}

func installScript(origin, digests string) string {
	return fmt.Sprintf(installScriptTemplate, shellQuote(origin), installOptionsScript+persistJournalScript+remoteControlScript+serverCAScript+actuatorScript, digests)
}

// shellQuote single-quotes value for sh. The origin is validated before it
// gets here; quoting keeps a gap in that validation from becoming root code.
func shellQuote(value string) string {
	return "'" + strings.ReplaceAll(value, "'", `'\''`) + "'"
}

// WithInstallOrigin sets where the installer tells agents to find the server.
// publicURL, when set, is used and request headers are ignored. Otherwise the
// origin comes from the request, and X-Forwarded-Proto and X-Forwarded-Host
// are read only from a peer inside trustedProxies.
func (s *Server) WithInstallOrigin(publicURL string, trustedProxies []netip.Prefix) *Server {
	s.publicURL = strings.TrimSpace(publicURL)
	s.trustedProxies = trustedProxies
	return s
}

// ParseTrustedProxies reads a comma- or space-separated list of CIDRs and
// bare addresses.
func ParseTrustedProxies(raw string) ([]netip.Prefix, error) {
	var prefixes []netip.Prefix
	for _, field := range strings.FieldsFunc(raw, func(r rune) bool { return r == ',' || r == ' ' }) {
		if strings.Contains(field, "/") {
			prefix, err := netip.ParsePrefix(field)
			if err != nil {
				return nil, fmt.Errorf("trusted proxy %q: %w", field, err)
			}
			prefixes = append(prefixes, prefix.Masked())
			continue
		}
		addr, err := netip.ParseAddr(field)
		if err != nil {
			return nil, fmt.Errorf("trusted proxy %q: %w", field, err)
		}
		prefixes = append(prefixes, netip.PrefixFrom(addr.Unmap(), addr.Unmap().BitLen()))
	}
	return prefixes, nil
}

// installOrigin is the scheme://host[:port] the installer hands to a root
// shell, so it is never taken from a request unchecked.
func (s *Server) installOrigin(r *http.Request) (string, error) {
	if s.publicURL != "" {
		scheme, host, ok := strings.Cut(strings.TrimSuffix(s.publicURL, "/"), "://")
		if !ok {
			return "", errors.New("there is no scheme")
		}
		return parseOrigin(scheme, host)
	}
	scheme, host := "http", r.Host
	if r.TLS != nil {
		scheme = "https"
	}
	if s.fromTrustedProxy(r) {
		if forwarded := r.Header.Get("X-Forwarded-Proto"); forwarded != "" {
			scheme = forwarded
		}
		if forwarded := r.Header.Get("X-Forwarded-Host"); forwarded != "" {
			host = forwarded
		}
	}
	return parseOrigin(scheme, host)
}

func (s *Server) fromTrustedProxy(r *http.Request) bool {
	peer, err := netip.ParseAddrPort(r.RemoteAddr)
	if err != nil {
		return false
	}
	for _, prefix := range s.trustedProxies {
		if prefix.Contains(peer.Addr().Unmap()) {
			return true
		}
	}
	return false
}

// A hostname or IPv4 address, or any bracketed IPv6 literal, then an optional
// port. An allow-list: nothing a shell or a URL parser treats specially passes.
var originHost = regexp.MustCompile(`^(?:[A-Za-z0-9.-]+|\[([0-9A-Fa-f:.]+)\])(?::([0-9]{1,5}))?$`)

func parseOrigin(scheme, host string) (string, error) {
	if scheme != "http" && scheme != "https" {
		return "", errors.New("the scheme is not http or https")
	}
	match := originHost.FindStringSubmatch(host)
	if match == nil {
		return "", errors.New("the host is not a plain hostname or address with an optional port")
	}
	if match[1] != "" {
		if addr, err := netip.ParseAddr(match[1]); err != nil || !addr.Is6() {
			return "", errors.New("the bracketed host is not an IPv6 address")
		}
	}
	if match[2] != "" {
		if port, _ := strconv.Atoi(match[2]); port < 1 || port > 65535 {
			return "", errors.New("the port is not between 1 and 65535")
		}
	}
	return scheme + "://" + host, nil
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
#
# The actuator is the privileged half of service recovery, and it is off:
#
#   --actuator        install a separate root-owned helper that can restart,
#                     start, stop and hold down a service, promote a
#                     PostgreSQL standby and move a virtual IP on this host.
#
#                     WHAT THIS ADDS. Without it this host can be read and
#                     nothing on it changed: the agent runs as the
#                     unprivileged kloudview account and systemd refuses it
#                     every systemctl verb but a read. With it, a procedure
#                     an approver signs off in the console can stop a service
#                     on this host and hold it down so nothing starts it
#                     again, promote a database, and move a service address.
#
#                     What it may do is decided by /etc/kloudview/actions.json
#                     on this host and by nothing else. The installer creates
#                     that file empty, which allows nothing, so installing the
#                     actuator adds no power until somebody with root on this
#                     host writes into it. Neither the server nor the agent
#                     can read that file or change it.
#
#                     --no-actuator removes it, after letting go of any unit
#                     it is holding down and saying which those are.
#
# The CA that signed the server's certificate. Installed, it becomes the only
# authority this agent accepts for the server, so no public CA can vouch for
# anything standing in its place:
#
#   --ca-file <path>  a PEM already on this host
#   --ca-url <url>    fetch the PEM from here. That fetch is the one that would
#                     need the CA it is fetching, so it is not verified by TLS
#                     and --ca-sha256 is required with it
#   --ca-sha256 <hex> the PEM's sha256, checked before the file is installed or
#                     used. A mismatch installs nothing and stops.
set -eu
server_url=%s
%s
parse_options "$@"
[ -n "$token" ] || token="${KLOUDVIEW_ENROLLMENT_TOKEN:-}"
[ -n "$token" ] || { echo "usage: sh -s -- <enrollment-token> [--no-logs] [--no-containers] [--no-vms] [--no-persistent-journal] [--terminal] [--auto-update] [--actuator] [--ca-file <path>|--ca-url <url>] [--ca-sha256 <hex>]" >&2; exit 2; }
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

# Before the download, because the download is what it verifies.
install_server_ca ""

tmp=$(mktemp)
trap 'rm -f "$tmp"' EXIT
if [ -n "$server_ca" ]; then
  curl -fsSL --cacert "$server_ca" -o "$tmp" "$server_url/api/v1/agent-releases/$arch"
else
  curl -fsSL -o "$tmp" "$server_url/api/v1/agent-releases/$arch"
fi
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
remote_control "" "$server_url"
insecure_http_optin "$server_url"
cat > /etc/kloudview/agent.env <<ENV
KLOUDVIEW_SERVER_URL=$server_url
KLOUDVIEW_ENROLLMENT_TOKEN=$token
KLOUDVIEW_AUTO_UPDATE=$([ "$want_auto_update" = 1 ] && echo true || echo false)
KLOUDVIEW_LOG_STREAM=$([ "$want_logs" = 1 ] && echo true || echo false)
KLOUDVIEW_TERMINAL_ENABLED=$([ "$want_terminal" = 1 ] && echo true || echo false)
KLOUDVIEW_ALLOW_INSECURE_HTTP=$allow_insecure_http
ENV
# Only when there is one: an empty value would read as a CA path of "" and
# stop the agent, which is the opposite of what this install wants.
[ -z "$server_ca" ] || echo "KLOUDVIEW_SERVER_CA=$server_ca" >> /etc/kloudview/agent.env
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
settle_actuator ""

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
echo "actuator: $([ "$want_actuator" = 1 ] && echo on || echo off)"
echo "auto-update: $([ "$want_auto_update" = 1 ] && echo on || echo off)"
echo "server CA: ${server_ca:-none pinned; the system roots verify the server}"
[ -z "$remote_notes" ] || printf '%%s' "$remote_notes" >&2
[ -z "$actuator_notes" ] || printf '%%s' "$actuator_notes" >&2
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
  want_actuator=0
  want_persistent_journal=1
  want_ca_file=""
  want_ca_url=""
  want_ca_sha256=""
  # The CA options take a value, as --ca-file=<path> or --ca-file <path>.
  # awaiting holds which option a separated value belongs to.
  awaiting=""
  for arg in "$@"; do
    if [ -n "$awaiting" ]; then
      case "$awaiting" in
        ca-file) want_ca_file=$arg ;;
        ca-url) want_ca_url=$arg ;;
        ca-sha256) want_ca_sha256=$arg ;;
      esac
      awaiting=""
      continue
    fi
    case "$arg" in
      --no-logs) want_logs=0 ;;
      --no-containers) want_containers=0 ;;
      --no-vms) want_vms=0 ;;
      --terminal) want_terminal=1 ;;
      --no-terminal) want_terminal=0 ;;
      --auto-update) want_auto_update=1 ;;
      --no-auto-update) want_auto_update=0 ;;
      --actuator) want_actuator=1 ;;
      --no-actuator) want_actuator=0 ;;
      --no-persistent-journal) want_persistent_journal=0 ;;
      --ca-file=*) want_ca_file=${arg#*=} ;;
      --ca-url=*) want_ca_url=${arg#*=} ;;
      --ca-sha256=*) want_ca_sha256=${arg#*=} ;;
      --ca-file) awaiting=ca-file ;;
      --ca-url) awaiting=ca-url ;;
      --ca-sha256) awaiting=ca-sha256 ;;
      -*) echo "unknown option: $arg" >&2; exit 2 ;;
      *) token="$arg" ;;
    esac
  done
  [ -z "$awaiting" ] || { echo "--$awaiting needs a value" >&2; exit 2; }
  # A fingerprint is pasted by hand, so it is taken however it was copied:
  # openssl prints it upper case and colon separated.
  want_ca_sha256=$(printf '%s' "$want_ca_sha256" | tr -d ':' | tr '[:upper:]' '[:lower:]')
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
  case "$1" in https://*|http://*) ;; *) return 1 ;; esac
  host=${1#*://}
  host=${host%%/*}
  # Userinfo: http://localhost:9080@evil.example is evil.example.
  case "$host" in *@*) return 1 ;; esac
  case "$1" in https://*) return 0 ;; esac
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

// serverCAScript installs the CA that signs the server's certificate, and
// settles whether this host's agent is allowed to talk plain http at all. Both
// are functions of the root they work under, like the rest, so a test can run
// them against a scratch directory.
const serverCAScript = `
# install_server_ca root: settles server_ca, the path the agent verifies the
# server with, and leaves it empty when no CA was given. Nothing is installed
# and nothing is downloaded with it until the fingerprint the operator pasted
# matches, so a PEM that arrived over a channel nobody trusts still cannot
# become a root on this host.
install_server_ca() { # root
  server_ca=""
  if [ -z "$want_ca_file" ] && [ -z "$want_ca_url" ]; then
    [ -z "$want_ca_sha256" ] || { echo "--ca-sha256 needs --ca-file or --ca-url" >&2; exit 2; }
    return 0
  fi
  [ -z "$want_ca_file" ] || [ -z "$want_ca_url" ] || { echo "--ca-file and --ca-url are alternatives" >&2; exit 2; }
  ca_tmp=$(mktemp)
  if [ -n "$want_ca_url" ]; then
    [ -n "$want_ca_sha256" ] || { rm -f "$ca_tmp"; echo "--ca-url needs --ca-sha256: without it the download trusts whatever answered" >&2; exit 2; }
    # Deliberately unverified. This is the fetch that would need the CA it is
    # fetching; the fingerprint below is what makes it safe.
    curl -fsSL --insecure -o "$ca_tmp" "$want_ca_url" ||
      { rm -f "$ca_tmp"; echo "cannot fetch the CA from $want_ca_url" >&2; exit 1; }
  else
    cat "$want_ca_file" > "$ca_tmp" ||
      { rm -f "$ca_tmp"; echo "cannot read the CA at $want_ca_file" >&2; exit 1; }
  fi
  if [ -n "$want_ca_sha256" ]; then
    got=$(sha256sum "$ca_tmp" | cut -d' ' -f1)
    if [ "$got" != "$want_ca_sha256" ]; then
      rm -f "$ca_tmp"
      echo "CA fingerprint mismatch: $got != $want_ca_sha256. Nothing was installed and no download used it." >&2
      exit 1
    fi
  else
    echo "WARNING: no --ca-sha256, so this CA is trusted for being where it was put rather than for being checked" >&2
  fi
  grep -q 'BEGIN CERTIFICATE' "$ca_tmp" ||
    { rm -f "$ca_tmp"; echo "the CA holds no PEM certificate" >&2; exit 1; }
  install -d -m 0755 "$1/etc/kloudview"
  # The installer runs as root, so this lands root-owned. 0644 is what the
  # unprivileged agent account needs to read it at every start, and all it
  # needs: a CA the agent could rewrite would pin nothing.
  install -m 0644 "$ca_tmp" "$1/etc/kloudview/server-ca.pem"
  rm -f "$ca_tmp"
  server_ca=/etc/kloudview/server-ca.pem
  return 0
}

# insecure_http_optin url: settles allow_insecure_http. The agent refuses a
# plain http server URL unless it is told to accept one, so an install against
# http has to write the opt-in or the agent would not come back up. It is
# never written quietly.
insecure_http_optin() { # url
  allow_insecure_http=false
  case "$1" in https://*) return 0 ;; esac
  allow_insecure_http=true
  remote_notes="${remote_notes}WARNING: $1 is plain http. This agent is being installed with KLOUDVIEW_ALLOW_INSECURE_HTTP=true, so its credential, its readings and anything it is told to run all cross the network readable and alterable by anyone on the path.
WARNING: this installer was itself served by $1, so nothing in it can be trusted, this warning included: whoever can alter that connection can alter the script. Serve the console over https with a private CA, then reinstall with its https address, --ca-file or --ca-url, and --ca-sha256 (docs/agent-installation.md).
"
  return 0
}
`

// actuatorScript installs, removes and starts the privileged helper. It is the
// one option that lets anything change this host at all: without it the agent
// account can read a service's state and nothing else, because systemd refuses
// an unprivileged caller every verb but a read.
//
// Three things make installing it safe to offer. The binary is a root-owned
// copy at a path the agent account cannot write, so the agent's own
// self-update -- which writes /var/lib/kloudview/bin as the kloudview account
// -- cannot replace it. The socket is created by a root-owned socket unit,
// group kloudview and mode 0660, so the agent can connect and cannot change
// who else may. And what the helper will do is decided by
// /etc/kloudview/actions.json, which this installer creates empty: installing
// the actuator adds no power at all until somebody with root on the host
// writes into that file.
//
// Like the rest, every function takes the root it works under so a test can
// run it against a scratch directory.
const actuatorScript = `
actuator_notes=""

# settle_actuator root: installs the helper, removes it, or leaves a host that
# never had one alone. A rerun without --actuator removes it, because the
# installer is what decides this host's answer and a silent keep would leave
# power in place that nobody asked for twice.
settle_actuator() { # root
  if [ "$want_actuator" = 1 ]; then
    install_actuator "$1"
  elif [ -e "$1/usr/local/lib/kloudview/kloudview-actuator" ] || [ -e "$1/etc/systemd/system/kloudview-actuator.socket" ]; then
    remove_actuator "$1"
  fi
  return 0
}

install_actuator() { # root
  # Root-owned, and in a directory the agent account cannot write. This is
  # what keeps the agent's self-update out of the actuator: self-update
  # replaces /var/lib/kloudview/bin/kloudview-agent as the kloudview account,
  # and that account can write neither this directory nor this file. The
  # actuator is updated by running this installer again with --actuator, and
  # by nothing else.
  # The installer runs as root, so everything here lands root-owned without
  # being told to. The modes are what is said: no group and no other may write
  # any of it, which is the whole of why the agent account cannot replace it.
  install -d -m 0755 "$1/usr/local/lib/kloudview"
  # Renamed rather than overwritten: replacing a running executable in place
  # fails with ETXTBSY, which is what a re-run hits.
  install -m 0755 "$1/var/lib/kloudview/bin/kloudview-agent" \
    "$1/usr/local/lib/kloudview/kloudview-actuator.new"
  mv -f "$1/usr/local/lib/kloudview/kloudview-actuator.new" "$1/usr/local/lib/kloudview/kloudview-actuator"

  # The record of what it started, the journal of what it was asked, and what
  # each hold changed. 0700 root: the agent account can neither read it nor
  # write it, which is the point.
  install -d -m 0700 "$1/var/lib/kloudview-actuator"

  # The one directory under /etc the actuator is allowed to write, and the
  # only place a mask can be put for a unit whose own file is already at
  # /etc/systemd/system/<unit>. It is the first entry in systemd's unit load
  # path and systemd creates it itself for systemctl set-property; this makes
  # sure it is there before a failover needs it, because the actuator's own
  # unit leaves the rest of /etc read-only and cannot create it. 0755 root, as
  # systemd makes it.
  install -d -m 0755 "$1/etc/systemd/system.control"

  # Nothing is allowed by default, and that is what an empty declaration says.
  # Created only when there is none, so a rerun never widens or narrows what
  # an operator wrote. 0600 root: the agent cannot read it either, so a
  # compromised agent learns nothing about what it might ask for.
  # Its own directory, because this function runs on a host where the rest of
  # the installer may have been run before this option existed, and because
  # the actuator refuses a declaration whose directory anyone else can write.
  install -d -m 0755 "$1/etc/kloudview"
  if [ ! -e "$1/etc/kloudview/actions.json" ]; then
    printf '%s\n' '{"version":1}' > "$1/etc/kloudview/actions.json"
    chmod 0600 "$1/etc/kloudview/actions.json"
    actuator_notes="${actuator_notes}NOTE: the actuator is installed and allows nothing. Write $1/etc/kloudview/actions.json to say what this host allows; $1/etc/kloudview/actions.json.example is a filled-in copy to start from (docs/actuator.md).
"
  fi
  # A worked example beside it, world-readable because it is documentation and
  # holds nothing about this host. It is never read by the actuator.
  cat > "$1/etc/kloudview/actions.json.example" <<'ACTIONS'
{
  "version": 1,
  "services": [
    {
      "unit": "nginx.service",
      "restart": true,
      "start": true,
      "fence": true,
      "ports": [80, 443]
    }
  ],
  "postgres": [
    {
      "cluster": "core-banking",
      "systemIdentifier": "7312345678901234567",
      "socketDir": "/var/run/postgresql",
      "port": 5432,
      "database": "postgres",
      "user": "kloudview_promote"
    }
  ],
  "vips": [
    {
      "name": "core-banking",
      "address": "192.0.2.50/24",
      "interface": "eth0"
    }
  ]
}
ACTIONS
  chmod 0644 "$1/etc/kloudview/actions.json.example"

  # The socket. systemd creates it, so its owner is root and its group is the
  # agent's: the agent may connect and may not change that, and nothing on the
  # network can reach it at all because it is not on the network.
  cat > "$1/etc/systemd/system/kloudview-actuator.socket" <<'SOCKET'
[Unit]
Description=KloudView actuator socket
Documentation=https://github.com/HOchacha/KloudView/blob/main/docs/actuator.md

[Socket]
ListenStream=/run/kloudview-actuator.sock
SocketUser=root
SocketGroup=kloudview
SocketMode=0660
# One service for every connection, not one process per connection: the
# actuator serializes everything it does to this host in that one process,
# and two actions half-done on one machine is the state nobody recovers from.
Accept=no
# More than this waiting is not a recovery, and the kernel refusing the rest
# is a faster answer than a queue nobody is reading.
# A burst of requests can arrive while socket activation is still starting the
# actuator, when nothing is accepting yet. A backlog this deep holds them until
# it is, rather than letting the kernel turn most of them away: a live host with
# a backlog of 16 refused 23 of 40 requests sent at once.
Backlog=128

[Install]
WantedBy=sockets.target
SOCKET
  chmod 0644 "$1/etc/systemd/system/kloudview-actuator.socket"

  cat > "$1/etc/systemd/system/kloudview-actuator.service" <<'SERVICE'
[Unit]
Description=KloudView actuator: the privileged half of service recovery
Documentation=https://github.com/HOchacha/KloudView/blob/main/docs/actuator.md
Requires=kloudview-actuator.socket
After=kloudview-actuator.socket
# Socket activation starts this on every request after an idle stop, so a
# start limit would turn a host that recovers often into a host that cannot.
StartLimitIntervalSec=0

[Service]
Type=simple
# root, and there is no way around it: systemd authorises stop, start and mask
# by the caller's uid rather than by a capability, so a helper that was not
# root could not do the one thing it exists for.
User=root
ExecStart=/usr/local/lib/kloudview/kloudview-actuator actuator serve --peer kloudview
# It stops when nothing has asked for anything for a while and the socket
# starts it again, so a host that recovers nothing for weeks runs no
# privileged process in between.
Restart=no
# Everything below narrows what a bug in it could reach. None of it narrows
# what it may DO: that is /etc/kloudview/actions.json, and nothing else.
NoNewPrivileges=true
# CAP_NET_ADMIN adds and removes the address; CAP_NET_RAW sends the ARP probe
# that asks whether another host already answers for it and the announcement
# that says it moved. Those two are the whole set.
CapabilityBoundingSet=CAP_NET_ADMIN CAP_NET_RAW
ProtectSystem=strict
ReadWritePaths=/var/lib/kloudview-actuator
# The hold for a unit whose own file is at /etc/systemd/system/<unit>, which
# systemd will not mask over, is a symlink to /dev/null one directory higher in
# systemd's load path. systemctl has no verb that writes there, so this is the
# one path under /etc the actuator may write, and the rest of /etc, the
# customer's own unit files included, stays read-only to it. The leading dash
# is so a host whose directory was removed still runs every other action and
# refuses only a fence that would need it.
ReadWritePaths=-/etc/systemd/system.control
ProtectHome=true
PrivateTmp=true
ProtectKernelTunables=true
ProtectKernelModules=true
ProtectKernelLogs=true
ProtectControlGroups=true
ProtectClock=true
RestrictNamespaces=true
RestrictRealtime=true
RestrictSUIDSGID=true
LockPersonality=true
MemoryDenyWriteExecute=true
DevicePolicy=closed
KeyringMode=private
SystemCallArchitectures=native
SystemCallFilter=@system-service
SystemCallFilter=~@mount @swap @reboot @module @obsolete @raw-io
# AF_UNIX reaches systemd and a local database, AF_NETLINK is how ip talks to
# the kernel, AF_PACKET is the ARP probe, and the two internet families are
# for a declared cluster that is not on this host.
RestrictAddressFamilies=AF_UNIX AF_NETLINK AF_PACKET AF_INET AF_INET6
UMask=0077
SERVICE
  chmod 0644 "$1/etc/systemd/system/kloudview-actuator.service"

  # Only on a real host. A test runs these functions against a scratch root
  # and must not enable anything on the machine it is running on.
  if [ -z "$1" ] && [ -d /run/systemd/system ]; then
    systemctl daemon-reload
    systemctl enable kloudview-actuator.socket >/dev/null 2>&1 || true
    # restart rather than start: on a rerun the socket is already listening
    # and would keep the unit file it was started from.
    systemctl restart kloudview-actuator.socket
    if ! /usr/local/lib/kloudview/kloudview-actuator actuator check; then
      actuator_notes="${actuator_notes}WARNING: the actuator will refuse every action until /etc/kloudview/actions.json is readable; the line above says why.
"
    fi
  fi
  return 0
}

# remove_actuator root: takes the helper off this host, and first lets go of
# anything it is holding down. A host left with a unit masked and nobody told
# is the worst thing an uninstall can leave behind, so every released unit is
# named and the lines say it is still stopped.
remove_actuator() { # root
  echo "actuator: removing it from this host"
  if [ -x "$1/usr/local/lib/kloudview/kloudview-actuator" ]; then
    released=$("$1/usr/local/lib/kloudview/kloudview-actuator" actuator release 2>&1) || true
    [ -z "$released" ] || actuator_notes="${actuator_notes}${released}
"
  fi
  if [ -z "$1" ] && [ -d /run/systemd/system ]; then
    systemctl disable --now kloudview-actuator.socket >/dev/null 2>&1 || true
    systemctl stop kloudview-actuator.service >/dev/null 2>&1 || true
  fi
  rm -f "$1/etc/systemd/system/kloudview-actuator.socket" "$1/etc/systemd/system/kloudview-actuator.service"
  rm -f "$1/usr/local/lib/kloudview/kloudview-actuator"
  rmdir "$1/usr/local/lib/kloudview" 2>/dev/null || true
  # The journal, the record and the declaration stay. The journal is this
  # host's account of what it was told to do and by which run, and an
  # uninstall is not a reason to destroy it; the declaration is an operator's
  # and not this installer's to delete. Nothing reads either of them now.
  actuator_notes="${actuator_notes}NOTE: the actuator is gone. Its journal and record are kept at $1/var/lib/kloudview-actuator and the declaration at $1/etc/kloudview/actions.json; nothing reads either now. Delete them by hand if this host is being decommissioned.
"
  return 0
}
`
