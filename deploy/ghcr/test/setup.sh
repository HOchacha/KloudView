#!/usr/bin/env bash
# Resets the fake production host in $MOCK. STYLE=new makes a release the way
# release.yml publishes one from v0.3.2 on (compose.yml and IMAGE checksummed).
set -e
M="${MOCK:?run through run-tests.sh}"
rm -rf "$M/fix" "$M/kv" "$M/calls" "$M/health" "$M/failnew" "$M/badpw" "$M/nopull" "$M/noimage" "$M/ssh.log" "$M/remote dir" "$M/wrongimage" "$M/old" "$M/slowstart" "$M/logs" "$M/port"
mkdir -p "$M/fix" "$M/kv"
D=sha256:$(printf 'a%.0s' $(seq 1 64))
cd "$M/fix"
printf 'amd' > kloudview-agent-linux-amd64
printf 'arm' > kloudview-agent-linux-arm64
# SIGNED=no makes a release from before the builds were signed.
if [ "${SIGNED:-yes}" = yes ]; then
  echo sig-amd > kloudview-agent-linux-amd64.sig
  echo sig-arm > kloudview-agent-linux-arm64.sig
  sha256sum kloudview-agent-linux-amd64 kloudview-agent-linux-arm64 \
    kloudview-agent-linux-amd64.sig kloudview-agent-linux-arm64.sig | sed 's#  #  dist/#' > SHA256SUMS
else
  sha256sum kloudview-agent-linux-amd64 kloudview-agent-linux-arm64 | sed 's#  #  dist/#' > SHA256SUMS
fi
echo v0.3.1 > VERSION
if [ "${STYLE:-old}" = new ]; then
  echo 'services: {} # from release' > compose.yml
  echo "ghcr.io/hochacha/kloudview-server@$D" > IMAGE
  sha256sum compose.yml IMAGE | sed 's#  #  dist/#' >> SHA256SUMS
  echo 'services: {} # from raw' > raw-compose.yml
  echo 'no digest here' > notes
else
  echo 'services: {} # from raw' > raw-compose.yml
  printf '{"body":"Server image: `ghcr.io/hochacha/kloudview-server@%s`"}' "$D" > notes
fi
echo kloudview > "$M/projects"
echo dev > "$M/running"
echo kloudview-server > "$M/image"
echo sha256:old > "$M/runid"
printf 'KLOUDVIEW_POSTGRES_PASSWORD=pw\nKLOUDVIEW_ENROLLMENT_TOKEN="tok123"\nKLOUDVIEW_AGENT_CREDENTIAL_KEY=key456\nKLOUDVIEW_ADMIN_PASSWORD=adm\nKLOUDVIEW_AGENT_TARGET_VERSION=\n' > "$M/kv/.env"
chmod 600 "$M/kv/.env"
