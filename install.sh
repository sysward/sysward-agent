#!/bin/sh
set -eu

origin=${SYSWARD_URL:-https://sysward.com}
origin=${origin%/}
script=$(mktemp)
trap 'rm -f "$script"' EXIT
trap 'exit 1' HUP INT TERM

case "$(uname -s)" in
    Darwin) /usr/bin/curl -fsSL "$origin/install.sh" -o "$script" ;;
    FreeBSD) fetch -qo "$script" "$origin/install.sh" ;;
    OpenBSD) ftp -Vo "$script" "$origin/install.sh" ;;
    *) if command -v curl >/dev/null 2>&1; then
           curl -fsSL "$origin/install.sh" -o "$script"
       else
           wget -q -O "$script" "$origin/install.sh"
       fi ;;
esac
/bin/sh "$script" "$@"
