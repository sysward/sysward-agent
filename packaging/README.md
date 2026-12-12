# Agent packages

`.deb` and `.rpm` packages of the SysWard agent, and an apt and a yum
repository laid out as static files.

Nothing here is published by the build. The CI job keeps the unsigned output as
the artifact `sysward-packages`, and the signing job (below) keeps the signed
output as `sysward-packages-signed`. Publishing means copying `dist/repo` to a web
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

In CI the key is held by a GitHub environment, not by the repository. See
"Setting up signing in GitHub" below.

The apt `Release` file carries a signed `Valid-Until` date, 14 days after it
was made (`mkrepo -valid-days N` changes that). Apt refuses a repository past
that date, so a mirror cannot keep serving an old snapshot. **The repository
metadata must be regenerated and published more often than that**, for example
weekly, even when no new agent version was released. Otherwise every apt host
starts failing `apt-get update`.

### Setting up signing in GitHub

The `sign-packages` job in `.github/workflows/build.yml` uses the environment
`package-signing`. Whoever can push a branch can edit a workflow file on that
branch, so a repository secret would be readable from any branch. A secret of
an environment is given only to runs from a branch the environment allows. The
repository owner has to:

1. In the repository settings, open Environments and create `package-signing`.
2. Under Deployment branches and tags, choose "Selected branches and tags"
   and add `master`. Also protect `master` (a branch rule that needs a pull
   request) so that not everyone with write access can change what it holds.
3. In that environment add the secrets `PACKAGE_SIGNING_KEY` (the armored
   private key) and, if the key has a passphrase, `PACKAGE_SIGNING_PASSPHRASE`.
4. Delete any repository-level secret with those names.
5. Optionally add required reviewers to the environment so that each signing
   run needs an approval.

The job runs on a GitHub-hosted runner (`ubuntu-latest`), a fresh machine for
each run, and not on the repository's self-hosted runner: that one also runs
the builds of every branch, and what a branch build leaves on it could read a
key used there later.

## What the package does on a host

| Path | |
|---|---|
| `/usr/lib/sysward-agent/sysward` | the packaged agent |
| `/usr/sbin/sysward-agent-setup` | connects the host to SysWard |
| `/opt/sysward/bin/` | where the agent runs, as with the install script |

The agent keeps its configuration in `/opt/sysward/bin`, and replaces its own
binary there if its updater is turned on. So the package manager does not own
that copy. After an install or upgrade the packaged agent is put there only
when there is none or the one there is older, so an upgrade never replaces a
newer agent with an older one.

Before it runs the agent already in `/opt/sysward/bin` to ask its version, the
post-install script requires that the binary and `/opt/sysward/bin` are not
symlinks, are owned by root and cannot be written by group or others. If not,
it does not run the binary, says so on stderr, treats the version as unknown
and puts the packaged agent there.

The package ships no cron file. The agent adds its own line to `/etc/crontab`
on its first run, as it always has, so a host never has two schedules.

Connect the host after installing:

```
API_KEY=<key from the SysWard dashboard> sysward-agent-setup
sysward-agent-setup --api-key-file /root/sysward-key --url https://sysward.example.com --group Web
```

The address must be https. Plain `http://` is accepted only for `localhost`,
`127.0.0.1` and `[::1]`, for a SysWard on the same host. The key is never taken
as an argument.

By default the agent does not update itself (`skip_self_update` is true in its
configuration): new versions come from the package manager, whose signature
the host checks. `--self-update` turns the agent's own updater on. That
updater downloads and runs a binary that the package signature does not
cover. A host connected with the install script keeps its own behaviour.

Removing the package removes the agent and its crontab line, and keeps
`config.json` and `uid`, so installing again brings the same host back.
`apt-get purge` removes those too. The host stays listed in SysWard until it
is deleted there, or unregistered first: `cd /opt/sysward/bin && ./sysward -unregister`.

## Using a published repository

With `<repo>` the address `dist/repo` was copied to, and `<fingerprint>` the
full fingerprint of the signing key. **Get the fingerprint from the SysWard
documentation, not from the repository**: a key fetched
from the same place as the packages proves nothing. The commands fetch the key
into a private directory, take the one key with that fingerprint out of what
was fetched, and install that copy and nothing else from the file.

```
# Debian, Ubuntu
apt-get install -y gnupg ca-certificates
tmp=$(mktemp -d)
curl -fsSLo "$tmp/key" <repo>/sysward-agent-key.gpg
GNUPGHOME=$tmp gpg --batch --quiet --import "$tmp/key"
GNUPGHOME=$tmp gpg --batch --export-options export-minimal --output "$tmp/clean" --export <fingerprint>
got=$(GNUPGHOME=$tmp gpg --batch --with-colons --show-keys --fingerprint "$tmp/clean" | awk -F: '$1 == "pub" || $1 == "sec" { printf "%s ", $1; p = 1; next } $1 == "fpr" && p { printf "%s ", $10; p = 0 }')
[ "$got" = "pub <fingerprint> " ] || { echo "Wrong repository key: $got" >&2; exit 1; }
install -D -m 0644 "$tmp/clean" /etc/apt/keyrings/sysward-agent.gpg
rm -rf "$tmp"
echo "deb [signed-by=/etc/apt/keyrings/sysward-agent.gpg] <repo>/apt stable main" > /etc/apt/sources.list.d/sysward-agent.list
apt-get update && apt-get install sysward-agent
```

```
# RHEL, Rocky Linux, AlmaLinux
dnf install -y gnupg2 ca-certificates
tmp=$(mktemp -d)
curl -fsSLo "$tmp/key" <repo>/sysward-agent-key.asc
GNUPGHOME=$tmp gpg --batch --quiet --import "$tmp/key"
GNUPGHOME=$tmp gpg --batch --armor --export-options export-minimal --output "$tmp/clean" --export <fingerprint>
got=$(GNUPGHOME=$tmp gpg --batch --with-colons --show-keys --fingerprint "$tmp/clean" | awk -F: '$1 == "pub" || $1 == "sec" { printf "%s ", $1; p = 1; next } $1 == "fpr" && p { printf "%s ", $10; p = 0 }')
[ "$got" = "pub <fingerprint> " ] || { echo "Wrong repository key: $got" >&2; exit 1; }
install -D -m 0644 "$tmp/clean" /etc/pki/rpm-gpg/RPM-GPG-KEY-sysward-agent
rm -rf "$tmp"
```

and `/etc/yum.repos.d/sysward-agent.repo`, which uses the checked local copy of
the key for the packages and for the repository metadata:

```
[sysward-agent]
name=SysWard agent
baseurl=<repo>/yum
enabled=1
gpgcheck=1
repo_gpgcheck=1
gpgkey=file:///etc/pki/rpm-gpg/RPM-GPG-KEY-sysward-agent
```

Use upper case for `<fingerprint>` with no spaces. The Ansible role does the
same check with `sysward_agent_repo_key_fingerprint`.

## Tests

```
make packages_test                       # the repository tool, no containers
packaging/build.sh && packaging/test/run.sh   # installs in Debian, Ubuntu, Rocky and Alma containers
```

`packaging/test/run.sh` uses each distribution's own package manager against
`dist/repo`, signed or not, and checks install, upgrade, removal and purge.
With `SYSWARD_TEST_URL` and `SYSWARD_TEST_API_KEY` it also connects each
container to that SysWard (https, or localhost with `DOCKER_NETWORK=host`; the
key is passed by name, never as an argument). `EXPECT_SELF_UPDATE=1` connects
with `--self-update`, lets the agent update itself from the release server and
checks that the package leaves the updated agent alone. Without it the test
checks that the host does not update itself.
