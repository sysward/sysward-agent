# Agent packages

`.deb` and `.rpm` packages of the SysWard agent, and an apt and a yum
repository laid out as static files.

Nothing here is published by the build. The CI job keeps the output as the
artifact `sysward-packages`. Publishing means copying `dist/repo` to a web
server or an object store.

## Build

```
make packages          # or: packaging/build.sh [output directory]
```

Needs Go only. Output, in `dist/`:

```
packages/   sysward-agent_<version>-1_{amd64,arm64}.deb
            sysward-agent-<version>-1.{x86_64,aarch64}.rpm
repo/apt/   pool/..., dists/stable/Release, dists/stable/main/binary-<arch>/Packages[.gz]
repo/yum/   Packages/*.rpm, repodata/repomd.xml and the three indexes
repo/sysward-agent-key.{asc,gpg}    only when signing
```

`packaging/cmd/mkrepo` writes the repositories from the package files alone:
no `dpkg`, `rpm` or `createrepo` on the build machine. `packaging/` is a Go
module of its own, so the agent's module gains no dependency.

## Signing

Set `PACKAGE_SIGNING_KEY` to an armored OpenPGP private key (the key itself,
as a CI secret holds it) and `PACKAGE_SIGNING_PASSPHRASE` if the key has one.
Then the `.rpm` files are signed, the repositories get `InRelease`,
`Release.gpg` and `repomd.xml.asc`, and the public key is written beside them.
Without a key everything is unsigned, which is for testing only. `.deb` files
carry no signature of their own: apt trusts the signed `Release` file, which
holds their checksums.

In CI the key is given to builds of `master` only.

## What the package does on a host

| Path | |
|---|---|
| `/usr/lib/sysward-agent/sysward` | the packaged agent |
| `/usr/sbin/sysward-agent-setup` | connects the host to SysWard |
| `/opt/sysward/bin/` | where the agent runs, as with the install script |

The agent keeps its configuration in `/opt/sysward/bin` and replaces its own
binary there when it updates itself. So the package manager does not own that
copy. After an install or upgrade the packaged agent is put there only when
there is none or the one there is older. **The agent's self-update works as
before**, and a package upgrade never replaces a newer agent with an older one.

The package ships no cron file. The agent adds its own line to `/etc/crontab`
on its first run, as it always has, so a host never has two schedules.

Connect the host after installing:

```
API_KEY=<key from the SysWard dashboard> sysward-agent-setup
sysward-agent-setup --api-key-file /root/sysward-key --url https://sysward.example.com --group Web
```

`--no-self-update` is for people who want new versions to come only from the
package manager. The key is never taken as an argument.

Removing the package removes the agent and its crontab line, and keeps
`config.json` and `uid`, so installing again brings the same host back.
`apt-get purge` removes those too. The host stays listed in SysWard until it
is deleted there, or unregistered first: `cd /opt/sysward/bin && ./sysward -unregister`.

## Using a published repository

With `<repo>` the address `dist/repo` was copied to:

```
# Debian, Ubuntu
curl -fsSLo /etc/apt/keyrings/sysward-agent.gpg <repo>/sysward-agent-key.gpg
echo "deb [signed-by=/etc/apt/keyrings/sysward-agent.gpg] <repo>/apt stable main" > /etc/apt/sources.list.d/sysward-agent.list
apt-get update && apt-get install sysward-agent
```

```
# RHEL, Rocky Linux, AlmaLinux: /etc/yum.repos.d/sysward-agent.repo
[sysward-agent]
name=SysWard agent
baseurl=<repo>/yum
enabled=1
gpgcheck=1
repo_gpgcheck=1
gpgkey=<repo>/sysward-agent-key.asc
```

## Tests

```
make packages_test                       # the repository tool, no containers
packaging/build.sh && packaging/test/run.sh   # installs in Debian, Ubuntu, Rocky and Alma containers
```

`packaging/test/run.sh` uses each distribution's own package manager against
`dist/repo`, signed or not, and checks install, upgrade, removal and purge.
With `SYSWARD_TEST_URL` and `SYSWARD_TEST_API_KEY` it also connects each
container to that SysWard. `EXPECT_SELF_UPDATE=1` lets the agent update itself
from the release server and checks that the package leaves the updated agent
alone.
