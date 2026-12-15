# shellcheck shell=bash
# Sourced by scripts/run-bridge.sh and harness/mtls-conformance/run_conformance.sh.
# The one place that decides how a script hands the fleet-wide registration
# PIN to the bridge.

# hand_pin_to_bridge <pin>: exports SEP2_REGISTRATION_PIN for the bridge to
# inherit. The PIN goes in the environment, never on argv, where ps shows it.
# An empty value is a no-op: it means "no fleet-wide PIN from this script", so
# the bridge keeps its own behavior; a caller that needs a PIN refuses empty
# itself.
hand_pin_to_bridge() {
  [ -z "${1:-}" ] || export SEP2_REGISTRATION_PIN="$1"
}
