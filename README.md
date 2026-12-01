# Sysward Agent

For more information please visit https://sysward.com/


## Alpine Linux, FreeBSD and OpenBSD

Select the operating system on the SysWard dashboard's **Install agent** page to get the installation command. The Alpine agent uses the static Linux binary. FreeBSD and OpenBSD builds are available for amd64 and arm64 when published to the release server.

| System | Package inventory and upgrades | Package holds | Security updates |
| --- | --- | --- | --- |
| Alpine Linux | `apk` | Supported | Fixes from the Alpine security database |
| FreeBSD | `pkg` | Supported | Ports packages checked with `pkg audit` |
| OpenBSD | `pkg_info` and `pkg_add` | Unavailable | Third-party updates are reported as regular updates |

Keep BSD base systems updated with the operating system's own tooling. The agent handles third-party packages. Release validation uses Alpine 3.24, FreeBSD 14.5 and OpenBSD 8.0 on amd64.

## macOS pilot

Run `make build_macos` to produce `sysward_darwin_arm64` for Apple Silicon. Stage it on a lab artifact server and set `SYSWARD_AGENT_RELEASE_URL` when running the SysWard web installer. The installer registers a `launchd` system service that checks in every five minutes. Run the same installer as root with `--uninstall` to stop the service, unregister the agent and remove its local files.

The pilot reports the macOS version and build, Apple Installer receipts, installed Homebrew formulae and casks at standard prefixes, and Apple Software Update offers. Update offers are read-only. The macOS agent uses installer-based upgrades.

# License

SEE LICENSE.md
