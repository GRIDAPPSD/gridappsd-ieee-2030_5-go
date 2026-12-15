#!/usr/bin/env bats
# Tests for harness/mtls-conformance/run_conformance.sh up to bridge start.
# BRIDGE_BIN points at a stub that records its argv and environment and
# exits, so no real bridge, platform or docker is involved. A local
# listener stands in for the STOMP broker the preflight probes.

script="harness/mtls-conformance/run_conformance.sh"

setup() {
  repo="$(cd "$BATS_TEST_DIRNAME/.." && pwd)"
  work="$BATS_TEST_TMPDIR"
  export TMPDIR="$work"
  export STUB_OUT="$work/stub-out"
  stub="$work/stub-bridge"
  cat >"$stub" <<'STUB'
#!/usr/bin/env bash
{
  printf 'ARGV:%s\n' "$*"
  printf 'PIN=%s\n' "${SEP2_REGISTRATION_PIN-unset}"
  printf 'PINFILE=%s\n' "${SEP2_REGISTRATION_PIN_FILE-unset}"
} >"$STUB_OUT"
exit 1
STUB
  chmod +x "$stub"

  python3 - "$work/port" <<'PY' &
import socket, sys
s = socket.socket()
s.bind(("127.0.0.1", 0))
s.listen(8)
open(sys.argv[1], "w").write(str(s.getsockname()[1]))
while True:
    c, _ = s.accept()
    c.close()
PY
  listener=$!
  for _ in $(seq 1 50); do [ -s "$work/port" ] && break; sleep 0.1; done
  port="$(cat "$work/port")"
  export STOMP_ADDR="127.0.0.1:$port"
  export SEP2_ADDR="127.0.0.1:39443" ADMIN_ADDR="127.0.0.1:39444"
  export OUT_DIR="$work/out" CERT_DIR="$work/certs" BRIDGE_BIN="$stub"
  unset SEP2_REGISTRATION_PIN SEP2_REGISTRATION_PIN_FILE REGISTRATION_PIN
}

teardown() {
  kill "$listener" 2>/dev/null || true
  wait "$listener" 2>/dev/null || true
}

@test "bridge gets the default registration PIN through its environment" {
  run "$repo/$script"
  [ "$status" -eq 2 ]
  [[ "$output" == *"bridge exited during startup"* ]]
  /usr/bin/grep -qx 'PIN=123455' "$STUB_OUT"
}

@test "the PIN never appears on the bridge command line" {
  run "$repo/$script"
  /usr/bin/grep -q '^ARGV:$' "$STUB_OUT"
  [[ "$output" != *"123455"* ]]
}

@test "REGISTRATION_PIN overrides the default" {
  REGISTRATION_PIN=654321 run "$repo/$script"
  /usr/bin/grep -qx 'PIN=654321' "$STUB_OUT"
}

@test "an ambient SEP2_REGISTRATION_PIN does not leak into the run" {
  SEP2_REGISTRATION_PIN=999999 run "$repo/$script"
  /usr/bin/grep -qx 'PIN=123455' "$STUB_OUT"
}

@test "an ambient SEP2_REGISTRATION_PIN_FILE does not reach the bridge" {
  SEP2_REGISTRATION_PIN_FILE=/nonexistent run "$repo/$script"
  /usr/bin/grep -qx 'PINFILE=unset' "$STUB_OUT"
}

@test "an empty REGISTRATION_PIN is refused before the bridge starts" {
  REGISTRATION_PIN='' run "$repo/$script"
  [ "$status" -eq 2 ]
  [[ "$output" == *"REGISTRATION_PIN"* ]]
  [ ! -e "$STUB_OUT" ]
}
