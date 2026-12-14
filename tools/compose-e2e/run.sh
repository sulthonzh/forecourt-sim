#!/bin/sh
# tools/compose-e2e/run.sh: the compose front-door gate (round 4,
# wave 1). Builds the image from THIS tree, then drives the
# documented quickstart the way a cold adopter would: image truth,
# fresh state, the trap volume, teardown, the golden opt-in, and one
# full attributed sale. The Python probes run in
# python:3.15-bookworm with --network host, piped on stdin: no
# host-path mounts, so the same script runs from a laptop with
# ENGINE=<context> and from CI on the runner.
#
# Usage: sh tools/compose-e2e/run.sh
# Optional environment: ENGINE=<docker context> (unset: the current
# docker context, matching the Makefile default).
#
# The EXIT trap always tears the compose project down and removes
# the volume name this job may have left foreign (the trap-volume
# leg creates it unlabeled on purpose).
#
# Operational rule: nothing else may run a compose session on the
# engine while this gate runs (the CI concurrency group serializes
# CI against CI only; a manual make compose-up on the same engine
# collides on the project name, the image tag, the volume, and the
# ports).

cd "$(dirname "$0")/../.." || exit 1

fail() {
    echo "FAIL: $*" >&2
    $DC logs station 2>/dev/null | tail -40 >&2 || true
    exit 1
}
step() { echo; echo "== $*"; }

ENGINE=${ENGINE:-}
if [ -n "$ENGINE" ]; then
    DCTX="--context $ENGINE"
else
    DCTX=""
fi
DC="docker $DCTX compose -p forecourt-sim"
IMG=forecourt-sim:dev
VOL=forecourt-sim_sim-data
PYIMG=${PYIMG:-python:3.15-bookworm@sha256:685b99956d784f6237ddf974377fde9aca9c8ebbc2a294fcc204c5e5d3b8db6c}
command -v make >/dev/null 2>&1 || fail "make is required: the quickstart legs drive the documented make targets"
PROBE="docker $DCTX run --rm --network host -i $PYIMG python3 -"

CLEANED=0
cleanup() {
    [ "$CLEANED" = 1 ] && return 0
    CLEANED=1
    $DC down -v >/dev/null 2>&1 || true
    docker $DCTX volume rm "$VOL" >/dev/null 2>&1 || true
    docker $DCTX rm -f fs-w1-assert >/dev/null 2>&1 || true
}
trap 'cleanup; exit 130' INT
trap 'cleanup; exit 143' TERM
trap cleanup EXIT

# direct $DC calls on purpose: reset_state is cleanup, not the documented path
reset_state() {
    $DC down -v >/dev/null 2>&1 || true
    docker $DCTX volume rm "$VOL" >/dev/null 2>&1 || true
}

step "image-assert: rebuild from this tree, /data owned by 65534, CMD loopback and scenario-free"
# Rebuild FIRST: a stale image from another tree can sit under this
# tag on a shared engine; only a build from THIS tree is evidence.
docker $DCTX build -t "$IMG" . || fail "image build"
docker $DCTX rm -f fs-w1-assert >/dev/null 2>&1 || true
docker $DCTX create --name fs-w1-assert "$IMG" >/dev/null || fail "docker create"
docker $DCTX export fs-w1-assert | docker $DCTX run --rm -i $PYIMG python3 -c 'import sys, tarfile
tf = tarfile.open(fileobj=sys.stdin.buffer, mode="r|")
for m in tf:
    if m.name.rstrip("/") == "data":
        print("image /data: uid=%d gid=%d dir=%s" % (m.uid, m.gid, m.isdir()))
        sys.exit(0 if (m.isdir() and m.uid == 65534 and m.gid == 65534) else 1)
sys.exit("no data member in the image")' || fail "image /data is not 65534:65534 (the fresh-volume init copies this ownership)"
docker $DCTX rm -f fs-w1-assert >/dev/null
CMDJSON=$(docker $DCTX image inspect "$IMG" --format '{{json .Config.Cmd}}') || fail "image inspect"
echo "cmd: $CMDJSON"
echo "$CMDJSON" | grep -q '127.0.0.1:17100' || fail "image CMD control-addr is not the loopback"
if echo "$CMDJSON" | grep -q -- '--scenario'; then
    fail "image CMD pins a scenario"
fi

step "fresh-state: first up answers healthz within 30 s, the volume is owned by the runtime user"
reset_state
# the documented path (the Makefile targets), not raw docker
# compose: the gate must guard the Makefile fixes too
make compose-up || fail "make compose-up"
$PROBE healthz < tools/compose-e2e/probe.py || fail "healthz gate"
docker $DCTX run --rm -v "$VOL":/d -i $PYIMG python3 - volume_owner < tools/compose-e2e/probe.py || fail "volume ownership"

step "trap-volume: an unlabeled pre-created volume still boots; down -v keeps it; one volume rm heals"
reset_state
docker $DCTX volume create "$VOL" >/dev/null || fail "foreign volume create"
make compose-up || fail "make compose-up behind the trap volume"
$PROBE healthz < tools/compose-e2e/probe.py || fail "healthz behind the trap volume"
make compose-down || fail "make compose-down"
docker $DCTX volume inspect "$VOL" >/dev/null 2>&1 || fail "the foreign volume must survive down -v (compose never created it)"
docker $DCTX volume rm "$VOL" >/dev/null || fail "one-time volume rm heal"

step "teardown: down -v leaves nothing compose-owned behind"
reset_state
make compose-up || fail "make compose-up"
make compose-down || fail "make compose-down"
LEFT=$(docker $DCTX ps -aq --filter label=com.docker.compose.project=forecourt-sim)
[ -z "$LEFT" ] || fail "containers left behind: $LEFT"
docker $DCTX network inspect forecourt-sim_default >/dev/null 2>&1 && fail "network left behind"
docker $DCTX volume inspect "$VOL" >/dev/null 2>&1 && fail "compose-created volume survived down -v"

step "golden opt-in: FORECOURT_SIM_SCENARIO=golden starts the scenario; advance is rejected in real mode"
reset_state
FORECOURT_SIM_SCENARIO=golden make compose-up || fail "make compose-up (golden opt-in)"
$PROBE healthz < tools/compose-e2e/probe.py || fail "healthz (golden opt-in)"
$DC logs station 2>/dev/null | grep -q scenario_started || fail "the golden opt-in did not start the scenario"
$PROBE advance_reject < tools/compose-e2e/probe.py || fail "advance must be rejected in real mode"

step "sale: scenario-free station, one full sale attributed to the driver"
reset_state
make compose-up || fail "make compose-up"
$PROBE healthz < tools/compose-e2e/probe.py || fail "healthz"
if $DC logs station 2>/dev/null | grep -q scenario_started; then
    fail "scenario_started in the logs: compose must boot scenario-free"
fi
$PROBE sale < tools/compose-e2e/probe.py || fail "attributed sale"

echo
echo "PASS: compose front door verified"
