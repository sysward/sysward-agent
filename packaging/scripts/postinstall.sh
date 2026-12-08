#!/bin/sh
# Runs after the package is installed or upgraded (deb and rpm).
#
# The package ships the agent in /usr/lib/sysward-agent. The agent runs from
# /opt/sysward/bin, where it also keeps its configuration and replaces its own
# binary when it updates itself. So the package does not own the running copy:
# this script puts its copy there only when there is none, or when the one
# there is older. An agent that has already updated itself past this package
# is left alone.
set -eu

seed=/usr/lib/sysward-agent/sysward
dir=/opt/sysward/bin
target=$dir/sysward

version_of() {
    "$1" -version 2>/dev/null | sed -n 's/^SysWard Agent v\([0-9][0-9]*\)$/\1/p' | head -n 1
}

# newer A B: A is a higher version number than B. Compared as text of equal
# length, so a number too large for the shell's arithmetic is still right.
newer() {
    a=$(printf '%s' "$1" | sed 's/^0*//')
    b=$(printf '%s' "$2" | sed 's/^0*//')
    if [ "${#a}" -ne "${#b}" ]; then
        [ "${#a}" -gt "${#b}" ]
        return
    fi
    [ "$a" != "$b" ] && [ "$(printf '%s\n%s\n' "$a" "$b" | LC_ALL=C sort | tail -n 1)" = "$a" ]
}

put=false
if [ ! -e "$target" ]; then
    put=true
else
    have=$(version_of "$target" || true)
    ship=$(version_of "$seed" || true)
    if [ -n "$ship" ] && { [ -z "$have" ] || newer "$ship" "$have"; }; then
        put=true
    fi
fi

if [ "$put" = true ]; then
    mkdir -p "$dir"
    tmp=$(mktemp "$dir/.sysward-package.XXXXXXXX")
    trap 'rm -f "$tmp"' EXIT
    cat "$seed" > "$tmp"
    chmod 0755 "$tmp"
    mv -f "$tmp" "$target"
    trap - EXIT
fi

if [ ! -s "$dir/config.json" ]; then
    echo "SysWard agent installed. Connect this host with:"
    echo "    API_KEY=<key from the SysWard dashboard> sysward-agent-setup"
fi
exit 0
