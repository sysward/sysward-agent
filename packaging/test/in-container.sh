#!/bin/sh
# Runs inside a throwaway container (see run.sh): installs sysward-agent from
# the repository mounted at /repo with the distribution's own package manager,
# and checks what the package promises. Exits non-zero at the first thing that
# is not as it should be.
set -eu

dir=/opt/sysward/bin
seed=/usr/lib/sysward-agent/sysward
cron_line='*/5 * * * * root cd /opt/sysward/bin && ./sysward >> /dev/null'
signed=false
[ -f /repo/sysward-agent-key.asc ] && signed=true

step() { echo "== $*"; }
die() { echo "FAILED: $*" >&2; exit 1; }
same() { [ "$(sha256sum < "$1")" = "$(sha256sum < "$2")" ]; } # cmp is not in every base image
fake_agent() { # fake_agent VERSION: a stand-in that only answers -version
    printf '#!/bin/sh\necho "SysWard Agent v%s"\n' "$1" > "$dir/sysward"
    chmod 0755 "$dir/sysward"
}

if command -v apt-get >/dev/null 2>&1; then
    family=deb
    export DEBIAN_FRONTEND=noninteractive
    if [ "$signed" = true ]; then
        echo "deb [signed-by=/repo/sysward-agent-key.gpg] file:///repo/apt stable main" > /etc/apt/sources.list.d/sysward.list
    else
        echo "deb [trusted=yes] file:///repo/apt stable main" > /etc/apt/sources.list.d/sysward.list
    fi
    install() { apt-get update -q >/dev/null && apt-get install -y -q --no-install-recommends sysward-agent >/dev/null; }
    # A package whose script stopped is left unconfigured, and apt will not
    # reinstall it in that state: it is configured first, which runs the
    # script again.
    reinstall() { dpkg --configure -a >/dev/null && apt-get install -y -q --reinstall sysward-agent >/dev/null; }
    remove() { apt-get remove -y -q sysward-agent >/dev/null; }
    installed() { dpkg -s sysward-agent 2>/dev/null | grep -q '^Status: install ok installed'; }
else
    family=rpm
    {
        echo "[sysward]"
        echo "name=SysWard agent"
        echo "baseurl=file:///repo/yum"
        echo "enabled=1"
        if [ "$signed" = true ]; then
            echo "gpgcheck=1"
            echo "repo_gpgcheck=1"
            echo "gpgkey=file:///repo/sysward-agent-key.asc"
        else
            echo "gpgcheck=0"
        fi
    } > /etc/yum.repos.d/sysward.repo
    install() { dnf install -y -q sysward-agent >/dev/null; }
    reinstall() { dnf reinstall -y -q sysward-agent >/dev/null; }
    remove() { dnf remove -y -q sysward-agent >/dev/null; }
    installed() { rpm -q sysward-agent >/dev/null 2>&1; }
fi

step "install from the $family repository (signed: $signed)"
install
installed || die "the package is not installed"
[ -x "$seed" ] || die "$seed is missing"
[ -x "$dir/sysward" ] || die "the agent was not put in $dir"
same "$seed" "$dir/sysward" || die "the agent in $dir is not the packaged one"
version=$("$dir/sysward" -version)
case $version in 'SysWard Agent v'[0-9]*) ;; *) die "unexpected version output: $version" ;; esac
echo "   $version"
[ ! -e "$dir/config.json" ] || die "the package must not write a configuration"
if [ -f /etc/crontab ] && grep -q sysward /etc/crontab; then die "the package must not touch /etc/crontab"; fi
[ -f /etc/cron.d/sysward-agent ] && die "the package must not add its own cron file"
if [ "$family" = rpm ] && [ "$signed" = true ]; then
    rpm -K "$(ls /repo/yum/Packages/*."$(uname -m)".rpm)" | grep -qi 'signatures OK\|pgp.*OK' || die "the rpm is not signed"
fi

step "sysward-agent-setup refuses what it should"
sysward-agent-setup --help | grep -q 'api-key-file' || die "no help"
if (unset API_KEY; sysward-agent-setup >/dev/null 2>&1); then die "setup ran without a key"; fi
if API_KEY='bad key;' sysward-agent-setup >/dev/null 2>&1; then die "setup took a malformed key"; fi
if API_KEY=abc sysward-agent-setup --url 'ftp://x' >/dev/null 2>&1; then die "setup took a bad address"; fi
if API_KEY=abc sysward-agent-setup --url 'http://sysward.example.com' >/dev/null 2>&1; then die "setup took a remote http address"; fi
if API_KEY=abc sysward-agent-setup --url 'http://127.0.0.1:80@evil.example.com' >/dev/null 2>&1; then die "setup took a loopback look-alike"; fi
if API_KEY=abc sysward-agent-setup --url 'http://localhost.evil.example.com' >/dev/null 2>&1; then die "setup took a loopback look-alike"; fi
if API_KEY=abc sysward-agent-setup --url 'https://x/"y' >/dev/null 2>&1; then die "setup took an address with a path"; fi
if API_KEY=abc sysward-agent-setup --bogus >/dev/null 2>&1; then die "setup took an unknown option"; fi
[ ! -e "$dir/config.json" ] || die "a refused setup wrote a configuration"

step "an upgrade never replaces a newer agent, and replaces an older one"
fake_agent 99999999999999999999999
reinstall
"$dir/sysward" -version | grep -q 'v99999999999999999999999$' || die "a newer agent (one that updated itself) was replaced"
fake_agent 1
reinstall
same "$seed" "$dir/sysward" || die "an older agent was not replaced"

step "an agent that others could have changed is neither run nor replaced"
marker=/tmp/postinstall-ran-it
# A stand-in that leaves a mark when it is run, and claims to be newer.
trap_agent() {
    printf '#!/bin/sh\ntouch %s\necho "SysWard Agent v99999999999999999999999"\n' "$marker" > "$dir/sysward"
    chmod "$1" "$dir/sysward"
}
# refused WHAT: the package's script stops before it runs or writes anything.
# rpm reports a failed script as a warning, so the state is what is checked.
refused() {
    rm -f "$marker"
    reinstall 2>/dev/null || true
    [ ! -e "$marker" ] || die "the package ran $1"
    if [ ! -L "$dir/sysward" ] && same "$seed" "$dir/sysward"; then die "the package wrote its agent in place of $1"; fi
}
trap_agent 0775
refused "an agent that its group could write"
trap_agent 0757
refused "an agent that anyone could write"
rm -f "$dir/sysward"
printf '#!/bin/sh\ntouch %s\n' "$marker" > /tmp/elsewhere
chmod 0755 /tmp/elsewhere
ln -s /tmp/elsewhere "$dir/sysward"
refused "a symbolic link"
[ -L "$dir/sysward" ] || die "the symbolic link was replaced"
rm -f "$dir/sysward" /tmp/elsewhere
trap_agent 0755
chmod 0775 "$dir"
refused "an agent in a directory its group could write"
chmod 0755 "$dir"
chmod 0777 /opt/sysward
refused "an agent under a directory anyone could write"
chmod 0755 /opt/sysward
optmode=$(stat -c %a /opt)
chmod 0777 /opt
refused "an agent under an /opt anyone could write"
chmod "$optmode" /opt
# Making a suspect agent root's does not make it trusted: the way back that the
# script prints is to remove it.
trap_agent 0775
rm -f "$marker"
if command -v dpkg >/dev/null 2>&1; then
    script=/var/lib/dpkg/info/sysward-agent.postinst
else
    script=/tmp/sysward-postin
    rpm -q --qf '%{POSTIN}' sysward-agent > "$script"
fi
out=$(sh "$script" configure 2>&1 || true)
[ ! -e "$marker" ] || die "the package's script ran an agent that its group could write"
echo "$out" | grep -qF "remove it (rm $dir/sysward)" || die "the refusal does not say to remove the agent: $out"
# setup refuses the same before it writes the key or runs the agent.
trap_agent 0775
if API_KEY=abc sysward-agent-setup --url 'https://sysward.example.com' >/dev/null 2>&1; then die "setup ran an agent that its group could write"; fi
[ ! -e "$marker" ] || die "setup ran an agent that its group could write"
[ ! -e "$dir/config.json" ] || die "setup wrote the key beside an agent that its group could write"
# Put right, the package installs its agent again.
rm -f "$dir/sysward" "$marker"
reinstall
same "$seed" "$dir/sysward" || die "the packaged agent was not put back once the directory was put right"

if [ -n "${SYSWARD_TEST_URL:-}" ] && [ -n "${SYSWARD_TEST_API_KEY:-}" ]; then
    step "connect the host to $SYSWARD_TEST_URL"
    printf '%s\n' "$SYSWARD_TEST_API_KEY" > /root/sysward-key
    # shellcheck disable=SC2086 # zero or more options, split on purpose
    sysward-agent-setup --url "$SYSWARD_TEST_URL" --api-key-file /root/sysward-key ${SYSWARD_TEST_SETUP_ARGS:-}
    [ "$(stat -c %a "$dir/config.json")" = 600 ] || die "config.json is readable by others"
    printf '"api_key":"%s"\n' "$SYSWARD_TEST_API_KEY" > /root/expected-key
    grep -qF -f /root/expected-key "$dir/config.json" || die "config.json does not hold the key"
    rm -f /root/expected-key
    [ "$(grep -cxF "$cron_line" /etc/crontab)" = 1 ] || die "the agent did not add its line to /etc/crontab"
    after=$("$dir/sysward" -version)
    echo "   after the first run: $after (packaged: $version)"
    if [ "${EXPECT_SELF_UPDATE:-0}" = 1 ]; then
        [ "$after" != "$version" ] || die "the agent did not update itself"
        same "$seed" "$dir/sysward" && die "the running agent is still the packaged one"
        reinstall
        [ "$("$dir/sysward" -version)" = "$after" ] || die "reinstalling the package replaced the agent that had updated itself"
    else
        grep -q '"skip_self_update":true' "$dir/config.json" || die "the package default must be no self-update"
        [ "$after" = "$version" ] || die "the agent updated itself although it was told not to"
    fi
    step "a second setup changes nothing"
    before=$(cksum < "$dir/config.json")
    API_KEY=other sysward-agent-setup | grep -q 'already set up' || die "setup ran twice"
    [ "$(cksum < "$dir/config.json")" = "$before" ] || die "the configuration changed"
    (cd "$dir" && SKIP_UPDATES=true ./sysward -install >/dev/null 2>&1) || die "a later agent run failed"
    [ "$(grep -cxF "$cron_line" /etc/crontab)" = 1 ] || die "the crontab line was added twice"
else
    step "no SYSWARD_TEST_URL: connecting the host is not tested"
    # Stand in for what the agent leaves behind, so removal is still checked.
    printf '%s\n' "# other jobs" "$cron_line" "0 3 * * * root /bin/true" >> /etc/crontab
    echo '{}' > "$dir/config.json"
fi

step "remove"
echo "0 4 * * * root /bin/true # keep" >> /etc/crontab
remove
installed && die "the package is still installed"
[ ! -e "$dir/sysward" ] || die "the agent is still in $dir"
[ ! -e "$seed" ] || die "$seed is still there"
# dnf also removes cronie and crontabs when nothing else needs them, and rpm
# then keeps the edited /etc/crontab as /etc/crontab.rpmsave.
tab=/etc/crontab
[ -f "$tab" ] || tab=/etc/crontab.rpmsave
grep -qxF "$cron_line" "$tab" && die "the crontab line is still there"
grep -q '# keep' "$tab" || die "another crontab line was lost"
[ -f "$dir/config.json" ] || die "removal must leave the configuration"

if [ "$family" = deb ]; then
    step "purge"
    apt-get purge -y -q sysward-agent >/dev/null
    [ ! -e /opt/sysward ] || die "purge left /opt/sysward"
fi

step "install again"
install
[ -x "$dir/sysward" ] || die "the agent was not put back"
echo "PASSED"
