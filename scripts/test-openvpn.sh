#!/usr/bin/env bash
# Real OpenVPN server interoperability, without changing host routes or DNS.
set -euo pipefail
repo=$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)
runtime=${CONTAINER_RUNTIME:-podman}
go_bin=${GO_BIN:-go}
mkdir -p "$repo/_build"
lab=$(mktemp -d "$repo/_build/openvpn-lab.XXXXXX")
container="tinyrill-openvpn-lab-$(basename "$lab")"
image=localhost/tinyrill-openvpn-lab:dev
cleanup() { "$runtime" rm -f "$container" >/dev/null 2>&1 || true; }
trap cleanup EXIT
build_args=()
if [[ -n "${OPENVPN_LAB_BUILD_NETWORK:-}" ]]; then build_args+=(--network "$OPENVPN_LAB_BUILD_NETWORK"); fi
"$runtime" build "${build_args[@]}" -q -t "$image" "$repo/scripts/openvpn-lab"
read -r udp tcp v2 cbc lzoudp lzotcp lzopush legacy legacytls control < <(python3 - <<'PY'
import socket
sockets = [socket.socket(socket.AF_INET, kind) for kind in (socket.SOCK_DGRAM, socket.SOCK_STREAM, socket.SOCK_DGRAM, socket.SOCK_DGRAM, socket.SOCK_DGRAM, socket.SOCK_STREAM, socket.SOCK_DGRAM, socket.SOCK_DGRAM, socket.SOCK_STREAM, socket.SOCK_STREAM)]
for s in sockets: s.bind(('127.0.0.1', 0))
print(*(s.getsockname()[1] for s in sockets))
PY
)
"$runtime" run -d --name "$container" --cap-add NET_ADMIN --device /dev/net/tun \
  -v "$lab:/fixtures:Z" \
  -e LAB_UDP_PORT="$udp" -e LAB_TCP_PORT="$tcp" -e LAB_V2_PORT="$v2" -e LAB_CBC_PORT="$cbc" \
  -e LAB_LZOUDP_PORT="$lzoudp" -e LAB_LZOTCP_PORT="$lzotcp" -e LAB_LZOPUSH_PORT="$lzopush" \
  -e LAB_LEGACY_PORT="$legacy" -e LAB_LEGACYTLS_PORT="$legacytls" \
  -p "127.0.0.1:$udp:1194/udp" -p "127.0.0.1:$tcp:1195/tcp" \
  -p "127.0.0.1:$v2:1196/udp" -p "127.0.0.1:$cbc:1197/udp" \
  -p "127.0.0.1:$lzoudp:1198/udp" -p "127.0.0.1:$lzotcp:1199/tcp" \
  -p "127.0.0.1:$lzopush:1200/udp" -p "127.0.0.1:$legacy:1201/udp" \
  -p "127.0.0.1:$legacytls:1202/tcp" -p "127.0.0.1:$control:8080/tcp" "$image"
ready=false
for _ in $(seq 1 60); do
  if curl --silent --fail "http://127.0.0.1:$control/" >/dev/null; then ready=true; break; fi
  sleep 1
done
if [[ "$ready" != true ]]; then
  "$runtime" logs "$container"
  cat "$lab"/*.log 2>/dev/null || true
  exit 1
fi
cd "$repo"
"$runtime" exec "$container" openvpn --version | head -n 1
export TINYRILL_OPENVPN_LAB="$lab"
export TINYRILL_OPENVPN_CONTROL="http://127.0.0.1:$control"
"$go_bin" test -race -count=1 -timeout=240s -run "${OPENVPN_LAB_TEST_FILTER:-TestOpenVPNInterop}" -v ./internal/instance
printf 'OpenVPN lab logs: %s\n' "$lab"
