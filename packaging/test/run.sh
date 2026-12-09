#!/bin/sh
# Installs the built packages in throwaway containers, from the repositories
# in dist/repo, with each distribution's own package manager.
#
#   packaging/build.sh && packaging/test/run.sh [image ...]
#
# To also connect each container to a SysWard and let the agent run:
#   SYSWARD_TEST_URL=https://sysward.example.com SYSWARD_TEST_API_KEY=<key> packaging/test/run.sh
# The key reaches the container by name, so it is not in any process's
# arguments. The address must be https, or localhost, 127.0.0.1 or [::1]: for a
# SysWard on this machine over plain http use DOCKER_NETWORK=host (Linux
# Docker), where 127.0.0.1 in the container is the host.
# EXPECT_SELF_UPDATE=1 lets the agent update itself from the release server
# (--self-update) and checks that the package leaves the updated agent alone.
# Without it the agent does not update itself, which is the package default.
set -eu

root=$(cd "$(dirname "$0")/../.." && pwd)
repo=${REPO_DIR:-$root/dist/repo}
[ -d "$repo/apt" ] && [ -d "$repo/yum" ] || { echo "Run packaging/build.sh first." >&2; exit 1; }
[ $# -gt 0 ] || set -- debian:12 ubuntu:24.04 rockylinux:9 almalinux:9

setup_args=
[ "${EXPECT_SELF_UPDATE:-0}" != 1 ] || setup_args=--self-update
net_args="--add-host host.docker.internal:host-gateway"
[ "${DOCKER_NETWORK:-}" != host ] || net_args="--network host"
export SYSWARD_TEST_API_KEY="${SYSWARD_TEST_API_KEY:-}"

failed=
for image in "$@"; do
    echo "#### $image"
    if docker run --rm $net_args \
        -v "$repo:/repo:ro" -v "$root/packaging/test/in-container.sh:/in-container.sh:ro" \
        -e SYSWARD_TEST_URL="${SYSWARD_TEST_URL:-}" -e SYSWARD_TEST_API_KEY \
        -e SYSWARD_TEST_SETUP_ARGS="$setup_args" -e EXPECT_SELF_UPDATE="${EXPECT_SELF_UPDATE:-0}" \
        "$image" sh /in-container.sh; then
        :
    else
        failed="$failed $image"
    fi
done
if [ -n "$failed" ]; then
    echo "FAILED in:$failed" >&2
    exit 1
fi
echo "All images passed: $*"
