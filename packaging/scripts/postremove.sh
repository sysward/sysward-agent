#!/bin/sh
# Runs after the package's files are removed (deb and rpm).
#
#   deb: $1 is remove, purge, upgrade, ...   rpm: $1 is 0 on erase, 1 on upgrade
#
# On removal the agent stops: its line in /etc/crontab and the copy it runs go.
# The configuration and the host's identity stay, as a package manager leaves
# changed configuration, so installing again brings the same host back. A deb
# purge removes those too. The host stays listed in SysWard until it is
# deleted there, or unregistered first with:
#     cd /opt/sysward/bin && ./sysward -unregister
set -eu

dir=/opt/sysward/bin
cron_line='*/5 * * * * root cd /opt/sysward/bin && ./sysward >> /dev/null'

case "${1:-}" in
    remove|purge|0) ;;
    *) exit 0 ;;
esac

if [ -f /etc/crontab ] && grep -qxF "$cron_line" /etc/crontab; then
    tmp=$(mktemp /etc/.crontab-sysward.XXXXXXXX)
    trap 'rm -f "$tmp"' EXIT
    grep -vxF "$cron_line" /etc/crontab > "$tmp" || true
    # Written in place, so the file keeps its owner, mode and security label.
    cat "$tmp" > /etc/crontab
    rm -f "$tmp"
    trap - EXIT
fi

# Files are removed only from the directory the package uses. If that path, or
# one above it, has been made a symbolic link, or can be changed by anyone but
# root (who could then point it elsewhere between this check and the removal),
# it may lead somewhere this package never wrote: nothing there is touched.
only_root() {
    [ ! -L "$1" ] && [ -n "$(find "$1" -maxdepth 0 -user root ! -perm /022 2>/dev/null)" ]
}
if [ -z "$(find /opt/ -maxdepth 0 -user root ! -perm /022 2>/dev/null)" ] || ! only_root /opt/sysward || ! only_root "$dir"; then
    if [ -e "$dir" ] || [ -L "$dir" ] || [ -L /opt/sysward ]; then
        echo "sysward-agent: $dir is reached through a symbolic link, or through a directory that others than root can change. Its files were left as they are." >&2
    fi
    exit 0
fi

rm -f "$dir/sysward"

if [ "${1:-}" = purge ]; then
    rm -f "$dir/config.json" "$dir/uid" "$dir/inventory.state"
fi
rmdir "$dir" /opt/sysward 2>/dev/null || true
exit 0
