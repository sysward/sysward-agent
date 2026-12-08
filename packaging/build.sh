#!/bin/sh
# Builds the sysward-agent .deb and .rpm packages and lays them out as an apt
# and a yum repository.
#
#   packaging/build.sh [output directory, default dist]
#
# The agent binaries are compiled here with the same flags as the release
# build (see build_agent in the Makefile), for amd64 and arm64. Nothing this
# script writes is part of the agent release: the release job does not read
# the output directory.
#
# Signing: with PACKAGE_SIGNING_KEY set to an armored OpenPGP private key (the
# key itself, as a CI secret holds it), the rpm packages and the metadata of
# both repositories are signed. PACKAGE_SIGNING_PASSPHRASE opens the key if it
# has a passphrase. Without a key everything is built unsigned, which is for
# testing only.
set -eu

root=$(cd "$(dirname "$0")/.." && pwd)
out=${1:-$root/dist}
case $out in /*) ;; *) out=$(pwd)/$out ;; esac
# The packaging tools need a newer Go than the agent itself. This is the
# toolchain the OpenBSD build already uses.
toolchain=${PACKAGING_GO_TOOLCHAIN:-go1.27.4}

# The same rule as the release build: the date, then the CI run.
version=${PACKAGE_VERSION:-$(date -u +%Y%m%d)${GITHUB_RUN_ID:-}}
case $version in
    ''|0*|*[!0-9]*) echo "The package version must be a number, as the agent's own version is." >&2; exit 1 ;;
esac

work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
trap 'exit 1' HUP INT TERM

rm -rf "$out/packages" "$out/repo"
mkdir -p "$out/packages" "$out/repo"

key_file=
if [ -n "${PACKAGE_SIGNING_KEY:-}" ]; then
    key_file=$work/signing-key.asc
    (umask 077; printf '%s\n' "$PACKAGE_SIGNING_KEY" > "$key_file")
    # nfpm reads the passphrase for rpm signatures from this name.
    export NFPM_RPM_PASSPHRASE="${PACKAGE_SIGNING_PASSPHRASE:-}"
    echo "+ Signing with the key in PACKAGE_SIGNING_KEY"
else
    echo "+ No PACKAGE_SIGNING_KEY: building unsigned packages and repositories"
fi

for arch in amd64 arm64; do
    echo "+ Compiling the agent for linux/$arch, version $version"
    (cd "$root" && GOOS=linux GOARCH=$arch CGO_ENABLED=0 go build -a -installsuffix cgo \
        -ldflags "-X main.Version=$version" -o "$work/sysward_$arch")

    {
        cat <<YAML
name: sysward-agent
arch: $arch
platform: linux
version: "$version"
version_schema: none
release: "1"
section: admin
priority: optional
maintainer: SysWard <support@sysward.com>
vendor: SysWard
homepage: https://sysward.com
license: Proprietary
description: |-
  SysWard agent
  Reports this host's installed packages and pending updates to SysWard and
  applies the updates approved there. Connect the host after installing with
  sysward-agent-setup.
contents:
  - src: $work/sysward_$arch
    dst: /usr/lib/sysward-agent/sysward
    file_info:
      mode: 0755
  - src: $root/packaging/sysward-agent-setup
    dst: /usr/sbin/sysward-agent-setup
    file_info:
      mode: 0755
scripts:
  postinstall: $root/packaging/scripts/postinstall.sh
  postremove: $root/packaging/scripts/postremove.sh
# cron runs the agent. The certificates are for the agent's own updates, which
# it downloads over verified HTTPS.
overrides:
  deb:
    depends:
      - cron | cron-daemon
      - ca-certificates
  rpm:
    depends:
      - cronie
      - ca-certificates
rpm:
  group: System Environment/Daemons
  summary: SysWard agent
YAML
        if [ -n "$key_file" ]; then
            printf '  signature:\n    key_file: %s\n' "$key_file"
        fi
    } > "$work/nfpm-$arch.yaml"

    for format in deb rpm; do
        (cd "$root/packaging" && GOTOOLCHAIN=$toolchain go tool nfpm package \
            --config "$work/nfpm-$arch.yaml" --packager "$format" --target "$out/packages/")
    done
done

echo "+ Laying out the repositories"
if [ -n "$key_file" ]; then
    (cd "$root/packaging" && GOTOOLCHAIN=$toolchain go run ./cmd/mkrepo -in "$out/packages" -out "$out/repo" -key-file "$key_file")
else
    (cd "$root/packaging" && GOTOOLCHAIN=$toolchain go run ./cmd/mkrepo -in "$out/packages" -out "$out/repo")
fi
echo "+ Packages:     $out/packages"
echo "+ Repositories: $out/repo/apt and $out/repo/yum"
