#!/bin/sh
# Runs the role against throwaway containers, twice, and checks that the
# second run changes nothing.
#
#   contrib/ansible/tests/run.sh script  http://host.docker.internal:3000 <api key>
#   contrib/ansible/tests/run.sh package http://host.docker.internal:3000 <api key> <repository url>
#
# The SysWard address must be reachable from the containers. For the package
# method, build the repositories (packaging/build.sh) and serve dist/repo, for
# example: (cd dist/repo && python3 -m http.server 8722 --bind 127.0.0.1), then
# pass http://host.docker.internal:8722.
set -eu

method=${1:?script or package}
url=${2:?SysWard address}
key=${3:?API key}
repo=${4:-}
here=$(cd "$(dirname "$0")" && pwd)
images=${IMAGES:-debian:12 rockylinux:9}
export ANSIBLE_ROLES_PATH="$here/../roles" ANSIBLE_HOST_KEY_CHECKING=False ANSIBLE_NOCOLOR=1

ansible-playbook --syntax-check -i localhost, "$here/playbook.yml" >/dev/null

names=
cleanup() { for n in $names; do docker rm -f "$n" >/dev/null 2>&1 || true; done; rm -f "$inventory" "$vars"; }
inventory=$(mktemp)
vars=$(mktemp)
trap cleanup EXIT
trap 'exit 1' HUP INT TERM

i=0
for image in $images; do
    i=$((i + 1))
    name=sysward-role-test-$$-$i
    docker run -d --name "$name" --add-host host.docker.internal:host-gateway "$image" sleep 3600 >/dev/null
    names="$names $name"
    echo "$name ansible_connection=community.docker.docker" >> "$inventory"
done

# The key goes in a file only this user can read, not on the command line.
chmod 600 "$vars"
{
    echo "sysward_agent_api_key: \"$key\""
    echo "sysward_agent_url: \"$url\""
    echo "sysward_agent_install_method: $method"
    echo "sysward_agent_group: \"Ansible test\""
    if [ "$method" = package ]; then
        echo "sysward_agent_repo_url: \"$repo\""
        echo "sysward_agent_repo_allow_http: true"
        echo "sysward_agent_self_update: false"
    fi
} > "$vars"

echo "#### first run"
ansible-playbook -i "$inventory" -e "@$vars" "$here/playbook.yml"
echo "#### second run"
out=$(ansible-playbook -i "$inventory" -e "@$vars" "$here/playbook.yml")
echo "$out" | tail -n 5
if echo "$out" | grep -E 'changed=[1-9]|failed=[1-9]|unreachable=[1-9]' >/dev/null; then
    echo "FAILED: the second run changed something" >&2
    exit 1
fi
for n in $names; do
    docker exec "$n" sh -c 'test -x /opt/sysward/bin/sysward && test -s /opt/sysward/bin/config.json && [ "$(stat -c %a /opt/sysward/bin/config.json)" = 600 ] && grep -c "cd /opt/sysward/bin && ./sysward" /etc/crontab | grep -qx 1' \
        || { echo "FAILED: $n is not set up as it should be" >&2; exit 1; }
done
if echo "$out" | grep -qF "$key"; then
    echo "FAILED: the key was printed" >&2
    exit 1
fi
echo "PASSED: $method on $images"
