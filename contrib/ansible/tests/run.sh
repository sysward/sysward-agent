#!/bin/sh
# Runs the role against throwaway containers, twice, and checks that the
# second run changes nothing.
#
#   SYSWARD_TEST_API_KEY=<api key> contrib/ansible/tests/run.sh script  https://sysward.example.com
#   SYSWARD_TEST_API_KEY=<api key> contrib/ansible/tests/run.sh package https://sysward.example.com <repository url>
#
# The key is read from the environment, or from the file named by
# SYSWARD_TEST_API_KEY_FILE, so that it is not in any process's arguments.
#
# The role needs https for the SysWard address, except for localhost,
# 127.0.0.1 and [::1]. To test against a SysWard on this machine over plain
# http, run the containers on the host's network, where 127.0.0.1 is the host
# (Linux Docker; not Docker Desktop):
#   DOCKER_NETWORK=host SYSWARD_TEST_API_KEY=<key> contrib/ansible/tests/run.sh script http://127.0.0.1:3000
#
# SYSWARD_TEST_CA_FILE names the certificate (PEM) of a private authority
# that signed the SysWard's certificate; the role is given it as
# sysward_agent_ca_file.
#
# For the package method, build the repositories signed with a test key
# (PACKAGE_SIGNING_KEY=... packaging/build.sh) and serve dist/repo, for
# example: (cd dist/repo && python3 -m http.server 8722 --bind 127.0.0.1) with
# DOCKER_NETWORK=host, then pass http://127.0.0.1:8722. The role is given the
# fingerprint of the test key, read from dist/repo/sysward-agent-key.asc on this
# machine (or from SYSWARD_TEST_KEY_FINGERPRINT).
set -eu

method=${1:?script or package}
url=${2:?SysWard address}
repo=${3:-}
here=$(cd "$(dirname "$0")" && pwd)
network=${DOCKER_NETWORK:-bridge}
key=${SYSWARD_TEST_API_KEY:-}
if [ -z "$key" ] && [ -n "${SYSWARD_TEST_API_KEY_FILE:-}" ]; then
    IFS= read -r key < "$SYSWARD_TEST_API_KEY_FILE" || true
fi
[ -n "$key" ] || { echo "Set SYSWARD_TEST_API_KEY or SYSWARD_TEST_API_KEY_FILE." >&2; exit 1; }
fingerprint=${SYSWARD_TEST_KEY_FINGERPRINT:-}
if [ "$method" = package ] && [ -z "$fingerprint" ]; then
    keyfile=${REPO_DIR:-$here/../../../dist/repo}/sysward-agent-key.asc
    [ -f "$keyfile" ] || { echo "No $keyfile: build a signed repository, or set SYSWARD_TEST_KEY_FINGERPRINT." >&2; exit 1; }
    fingerprint=$(gpg --batch --with-colons --show-keys --fingerprint "$keyfile" | awk -F: '/^pub:/ {p=1; next} /^fpr:/ && p {print $10; exit}')
fi
here=$(cd "$(dirname "$0")" && pwd)
images=${IMAGES:-debian:12 rockylinux:9}
export ANSIBLE_ROLES_PATH="$here/../roles" ANSIBLE_HOST_KEY_CHECKING=False ANSIBLE_NOCOLOR=1

ansible-playbook --syntax-check -i localhost, "$here/playbook.yml" >/dev/null

names=
cleanup() { for n in $names; do docker rm -f "$n" >/dev/null 2>&1 || true; done; rm -f "$inventory" "$vars" "$keycopy"; }
inventory=$(mktemp)
vars=$(mktemp)
keycopy=$(mktemp)
trap cleanup EXIT
trap 'exit 1' HUP INT TERM

i=0
for image in $images; do
    i=$((i + 1))
    name=sysward-role-test-$$-$i
    if [ "$network" = host ]; then
        docker run -d --name "$name" --network host "$image" sleep 3600 >/dev/null
    else
        docker run -d --name "$name" --add-host host.docker.internal:host-gateway "$image" sleep 3600 >/dev/null
    fi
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
    # For a SysWard whose certificate is signed by an authority of your own.
    [ -z "${SYSWARD_TEST_CA_FILE:-}" ] || echo "sysward_agent_ca_file: \"$SYSWARD_TEST_CA_FILE\""
    if [ "$method" = package ]; then
        echo "sysward_agent_repo_url: \"$repo\""
        echo "sysward_agent_repo_allow_http: true"
        echo "sysward_agent_repo_key_fingerprint: \"$fingerprint\""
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
# What apt or rpm trusts is the one key with the expected fingerprint, whatever
# else the repository's key file held.
if [ "$method" = package ]; then
    for n in $names; do
        got=$(docker exec "$n" sh -c 'f=/etc/apt/keyrings/sysward-agent.gpg; [ -f "$f" ] || f=/etc/pki/rpm-gpg/RPM-GPG-KEY-sysward-agent
            d=$(mktemp -d); GNUPGHOME=$d gpg --batch --with-colons --show-keys --fingerprint "$f"; rm -rf "$d"' \
            | awk -F: '$1 == "pub" || $1 == "sec" { printf "%s ", $1; p = 1; next } $1 == "fpr" && p { printf "%s ", $10; p = 0 }')
        [ "$got" = "pub $fingerprint " ] || { echo "FAILED: $n trusts \"$got\", not only the expected key" >&2; exit 1; }
    done
fi
# The key is looked for with a file of patterns, not as an argument.
chmod 600 "$keycopy"
printf '%s\n' "$key" > "$keycopy"
if echo "$out" | grep -qF -f "$keycopy"; then
    echo "FAILED: the key was printed" >&2
    exit 1
fi
echo "PASSED: $method on $images"
