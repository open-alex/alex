#!/usr/bin/env bash
set -euo pipefail
umask 077
unset CDPATH

cd -- "$(dirname -- "$0")/.."
[[ -f ./bin/alex ]] || { echo 'Missing bin/alex. Run make build in the repository first.' >&2; exit 1; }
[[ -x ./bin/alex ]] || { echo 'bin/alex is not executable. Verify its origin and permissions. Move unexpected files aside before running make build.' >&2; exit 1; }
for tool in curl sed; do
    command -v "$tool" >/dev/null || { echo "Missing $tool" >&2; exit 1; }
done

pid=
tmp=$(mktemp -d /tmp/alex-smoke.XXXXXXXX)
cleanup() {
    trap - EXIT
    trap '' INT TERM HUP
    if [[ -n $pid ]]; then
        kill -TERM "$pid" 2>/dev/null || :
        wait "$pid" 2>/dev/null || :
    fi
    rm -rf -- "$tmp"
}
trap cleanup EXIT
trap 'exit 130' INT
trap 'exit 143' TERM
trap 'exit 129' HUP

fail() {
    echo "$1" >&2
    exit 1
}

# Verify the exact binary being exercised, without creating data or launching a provider.
env -i HOME="$tmp" ALEX_HOME="$tmp/home" PATH=/usr/bin:/bin ./bin/alex version --json
env -i HOME="$tmp" ALEX_HOME="$tmp/home" PATH=/usr/bin:/bin ./bin/alex doctor --preflight --json
[[ ! -e "$tmp/home" ]] || fail 'Preflight unexpectedly initialized the data directory.'

# Use only the ephemeral loopback address logged by this child.
env -i HOME="$tmp" ALEX_HOME="$tmp/home" TMPDIR="$tmp" PATH=/usr/bin:/bin \
    ./bin/alex hub --listen 127.0.0.1:0 >"$tmp/hub.log" 2>&1 &
pid=$!
deadline=$((SECONDS + 20))
addr=
while (( SECONDS < deadline )); do
    kill -0 "$pid" 2>/dev/null || fail 'Hub exited before listening.'
    addr=$(sed -n '/"msg":"alex hub listening"/s/.*"addr":"\(127\.0\.0\.1:[1-9][0-9]*\)".*/\1/p' "$tmp/hub.log")
    [[ $addr =~ ^127\.0\.0\.1:[1-9][0-9]*$ ]] && break
    addr=
    sleep 0.2
done
[[ -n $addr ]] || fail 'No unique loopback listener found. Check Hub startup.'

get() {
    kill -0 "$pid" 2>/dev/null || fail 'Hub exited before probe.'
    curl -q --noproxy '*' --silent --show-error --max-time 5 \
        --output "$tmp/body" --write-out '%{http_code} %{content_type}' "http://$addr$1"
}

health=$(get /healthz) || fail 'GET /healthz failed.'
[[ $health == "200 application/json"* ]] &&
    grep -Eq '"status"[[:space:]]*:[[:space:]]*"ok"' "$tmp/body" &&
    grep -Eq '"hub_id"[[:space:]]*:[[:space:]]*"default"' "$tmp/body" ||
    fail "Unexpected /healthz response ($health)."

web=$(get /) || fail 'GET / failed.'
[[ $web == "200 text/html"* ]] && grep -Eiq '<html([[:space:]>])' "$tmp/body" ||
    fail "Unexpected Web entry ($web). Run make build to embed the UI."
echo 'PASS  GET /healthz (ok)  GET / (HTML)'
