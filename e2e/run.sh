#!/usr/bin/env bash
# knock's end-to-end test: a k3s cluster in Docker, knock built from
# this checkout and loaded into the cluster with no registry involved,
# and Knocks that reach the cluster's own API server through an
# Entrance. e2e/fixtures.yaml says what it declares, and
# e2e/lib/assertions.sh says what it proves.
#
# Every container name carries RUN_ID, so a second run on the same
# machine does not collide with this one. cleanup runs on any exit,
# including a failed one, and a failed assertion prints knock's log and
# the Knocks' state.
set -euo pipefail

REPO_ROOT=$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)
E2E_DIR="$REPO_ROOT/e2e"
KNOCK_NS=example

# Each of these resolves under this file's own directory, never
# somewhere a reader or a linter would need to guess at.
# shellcheck source=lib/common.sh disable=SC1091
source "$E2E_DIR/lib/common.sh"
# shellcheck source=lib/cluster.sh disable=SC1091
source "$E2E_DIR/lib/cluster.sh"
# shellcheck source=lib/assertions.sh disable=SC1091
source "$E2E_DIR/lib/assertions.sh"

RUN_ID=$(random_id)
NETWORK="knock-e2e-net-$RUN_ID"
K3S_CONTAINER="knock-e2e-k3s-$RUN_ID"
KNOCK_IMAGE="ghcr.io/chrisguidry/knock:e2e"

# .e2e/ is under the repository, not the system temp directory: a
# machine can run /tmp as a tmpfs, backed by memory rather than disk.
mkdir -p "$REPO_ROOT/.e2e"
WORKDIR=$(mktemp -d "$REPO_ROOT/.e2e/$RUN_ID.XXXXXX")
KUBECONFIG="$WORKDIR/kubeconfig"
export KUBECONFIG

cleanup() {
  docker rm -f "$K3S_CONTAINER" >/dev/null 2>&1 || true
  docker network rm "$NETWORK" >/dev/null 2>&1 || true
  docker rmi "$KNOCK_IMAGE" >/dev/null 2>&1 || true
  rm -rf "$WORKDIR"
}

on_exit() {
  local status=$?
  if [ "$status" -ne 0 ]; then
    print_diagnostics
  fi
  cleanup
  exit "$status"
}
trap on_exit EXIT

log "run $RUN_ID: network $NETWORK, k3s $K3S_CONTAINER, namespace $KNOCK_NS"
docker network create "$NETWORK" >/dev/null

start_k3s
apply_crds
build_and_load
deploy_manifests

assert_accepted_states
assert_passing_states
assert_metrics
assert_failover

log "all assertions passed"
