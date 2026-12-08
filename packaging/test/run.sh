#!/bin/sh
# Installs the built packages in throwaway containers, from the repositories
# in dist/repo, with each distribution's own package manager.
#
#   packaging/build.sh && packaging/test/run.sh [image ...]
#
# To also connect each container to a SysWard and let the agent run:
#   SYSWARD_TEST_URL=http://host.docker.internal:3000 SYSWARD_TEST_API_KEY=<key> packaging/test/run.sh
# EXPECT_SELF_UPDATE=1 lets the agent update itself from the release server
# and checks that the package leaves the updated agent alone. Without it the
# host is set up with --no-self-update.
set -eu

root=$(cd "$(dirname "$0")/../.." && pwd)
repo=${REPO_DIR:-$root/dist/repo}
[ -d "$repo/apt" ] && [ -d "$repo/yum" ] || { echo "Run packaging/build.sh first." >&2; exit 1; }
[ $# -gt 0 ] || set -- debian:12 ubuntu:24.04 rockylinux:9 almalinux:9

setup_args=
[ "${EXPECT_SELF_UPDATE:-0}" = 1 ] || setup_args=--no-self-update

failed=
for image in "$@"; do
    echo "#### $image"
    if docker run --rm --add-host host.docker.internal:host-gateway \
        -v "$repo:/repo:ro" -v "$root/packaging/test/in-container.sh:/in-container.sh:ro" \
        -e SYSWARD_TEST_URL="${SYSWARD_TEST_URL:-}" -e SYSWARD_TEST_API_KEY="${SYSWARD_TEST_API_KEY:-}" \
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
