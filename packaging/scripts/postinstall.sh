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

# trusted PATH: not a symlink, owned by root and not writable by its group or
# by others.
trusted() {
    [ ! -L "$1" ] && [ -n "$(find "$1" -maxdepth 0 -user root ! -perm /022 2>/dev/null)" ]
}

# The agent in /opt/sysward/bin is run as root, here and every five minutes
# from cron. If anyone but root could have put it there, or can replace it,
# this script neither runs it nor writes beside it: it stops and says what to
# put right. Paths that do not exist yet are made by root below.
# /opt comes first: whoever can write there can swap /opt/sysward for another
# directory after it was checked. /opt may itself be a link that root made
# (the trailing slash looks at where it leads).
again="then run the package's configuration again (dpkg --configure sysward-agent, or reinstall the rpm)"
if [ -e /opt ] && [ -z "$(find /opt/ -maxdepth 0 -user root ! -perm /022 2>/dev/null)" ]; then
    echo "sysward-agent: /opt is not owned by root, or can be written by its group or by others." >&2
    echo "sysward-agent: the agent runs as root from /opt/sysward, so nothing was installed. Make /opt owned by root and writable by root only (chown root, chmod go-w), $again." >&2
    exit 1
fi
for path in /opt/sysward "$dir"; do
    if { [ -e "$path" ] || [ -L "$path" ]; } && ! trusted "$path"; then
        echo "sysward-agent: $path is a symbolic link, is not owned by root, or can be written by its group or by others." >&2
        echo "sysward-agent: the agent runs as root from there, so nothing was installed to it. Whoever could write there could also have changed the agent: remove $target, make $path a directory owned by root and writable by root only (chown root, chmod go-w), $again. The package then installs its own agent." >&2
        exit 1
    fi
done
# An agent that others could have written is not made safe by changing its
# owner: what it holds stays what they wrote. It has to go.
if { [ -e "$target" ] || [ -L "$target" ]; } && ! trusted "$target"; then
    echo "sysward-agent: $target is a symbolic link, is not owned by root, or can be written by its group or by others." >&2
    echo "sysward-agent: it was neither run nor replaced. Do not change its owner or its permissions: remove it (rm $target), $again. The package then installs its own agent." >&2
    exit 1
fi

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
    (umask 022 && mkdir -p "$dir")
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
