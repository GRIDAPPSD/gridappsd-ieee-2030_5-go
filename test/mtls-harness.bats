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
  stubbin="$work/stubbin"
  mkdir -p "$stubbin"
  export STUB_OUT="$work/stub-out"
  stub="$work/stub-bridge"
  cat >"$stub" <<'STUB'
#!/usr/bin/env bash
{
  printf 'ARGV:%s\n' "$*"
  printf 'PIN=%s\n' "${SEP2_REGISTRATION_PIN-unset}"
  printf 'PINFILE=%s\n' "${SEP2_REGISTRATION_PIN_FILE-unset}"
  printf 'CERTDIR=%s\n' "${SEP2_SERVER_CERT_DIR-unset}"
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
  REGISTRATION_PIN=234568 run "$repo/$script"
  [ "$status" -eq 2 ]
  /usr/bin/grep -qx 'PIN=234568' "$STUB_OUT"
}

@test "an ambient SEP2_REGISTRATION_PIN does not leak into the run" {
  SEP2_REGISTRATION_PIN=999999 run "$repo/$script"
  [ "$status" -eq 2 ]
  /usr/bin/grep -qx 'PIN=123455' "$STUB_OUT"
}

@test "an ambient SEP2_REGISTRATION_PIN_FILE does not reach the bridge" {
  SEP2_REGISTRATION_PIN_FILE=/nonexistent run "$repo/$script"
  [ "$status" -eq 2 ]
  /usr/bin/grep -qx 'PINFILE=unset' "$STUB_OUT"
}

@test "an empty REGISTRATION_PIN is refused before the bridge starts" {
  REGISTRATION_PIN='' run "$repo/$script"
  [ "$status" -eq 2 ]
  [[ "$output" == *"REGISTRATION_PIN"* ]]
  [ ! -e "$STUB_OUT" ]
}

@test "a caller-supplied CERT_DIR survives the run" {
  mkdir -p "$CERT_DIR"
  : >"$CERT_DIR/ca.pem"
  run "$repo/$script"
  [ "$status" -eq 2 ]
  [ -f "$CERT_DIR/ca.pem" ]
}

@test "a CERT_DIR the script created is removed on exit" {
  unset CERT_DIR
  run "$repo/$script"
  [ "$status" -eq 2 ]
  made="$(sed -n 's/^CERTDIR=//p' "$STUB_OUT")"
  [[ "$made" == "$work"/gago093-certs.* ]]
  [ ! -e "$made" ]
}

@test "the default build branch builds the bridge with go and runs the result" {
  unset BRIDGE_BIN
  cat >"$stubbin/go" <<'GO'
#!/usr/bin/env bash
# stub go: record the call, then write a stub bridge at the -o path
out=""
while [ $# -gt 0 ]; do
  if [ "$1" = "-o" ]; then out="$2"; fi
  shift
done
printf 'GOBUILD %s\n' "$out" >>"$STUB_OUT.go"
cp "$STUB_BRIDGE_SRC" "$out"
GO
  chmod +x "$stubbin/go"
  export STUB_BRIDGE_SRC="$stub"
  PATH="$stubbin:$PATH" run "$repo/$script"
  [ "$status" -eq 2 ]
  [[ "$output" == *"bridge exited during startup"* ]]
  /usr/bin/grep -q '^GOBUILD .*/bridge$' "$STUB_OUT.go"
  /usr/bin/grep -qx 'PIN=123455' "$STUB_OUT"
}

@test "a failed default build is reported as BLOCKED" {
  unset BRIDGE_BIN
  printf '#!/usr/bin/env bash\nexit 1\n' >"$stubbin/go"
  chmod +x "$stubbin/go"
  PATH="$stubbin:$PATH" run "$repo/$script"
  [ "$status" -eq 2 ]
  [[ "$output" == *"bridge build failed"* ]]
}
