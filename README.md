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

## Restarts on Linux

A SysWard group can ask for hosts to be restarted inside its maintenance window after patching. The setting is off unless someone turns it on for the group. The Linux agent tells SysWard at check-in that it runs restart jobs; SysWard sends one only to an agent that says so, for a host that reports it needs a restart, after the host's upgrades have finished.

When a restart job arrives the agent first checks again whether the host needs a restart. If it does not, because it was restarted since its last check-in, the agent does nothing and reports the job as skipped. Otherwise the agent schedules the restart one minute ahead (`shutdown -r +1`, or `reboot` after a minute where there is no `shutdown` command), reports the job, and finishes its check-in. The commands are also looked for in `/usr/sbin` and `/sbin`, which cron's `PATH` often leaves out. On SUSE the agent reads `zypper needs-rebooting` to tell whether a restart is needed. A restart runs after every other job the agent was handed in the same run. Agents on macOS, FreeBSD and OpenBSD do not run restart jobs.

## macOS and Homebrew

Choose **macOS (Apple Silicon or Intel)** on the dashboard’s **Install agent** page and run its command in Terminal. The installer registers a `launchd` system service that checks in every five minutes. The agent checks SysWard’s HTTPS release manifest, verifies the checksum (and, on Apple Silicon, the code signature; Intel builds carry none), and replaces its binary when a newer release is available. Run the same installer as root with `--uninstall` to stop the service, unregister the agent and remove its local files.

The agent reports the macOS build, Apple Installer receipts, Apple Software Update offers, and Homebrew formulae and casks. Use **Pending** to upgrade an eligible Homebrew package, request local approval for an Apple system update, or schedule it through a configured MDM integration.

Run `make build_macos` to build `sysward_darwin_arm64` and `sysward_darwin_amd64`. A custom `SYSWARD_AGENT_RELEASE_URL` pins the downloaded artifact by default. Set `SYSWARD_AGENT_SELF_UPDATE=1` at installation to enable updates from a trusted HTTPS mirror serving the release manifest and versioned binary.

# License

SEE LICENSE.md

## Post-quantum pilot

The separate `sysward-hybrid-pilot` artifact uses Go 1.26 for Linux amd64 and arm64.
Keep the standard release on older kernels. On a test host with Linux 3.2 or later, use the matching pilot binary.
Set `skip_self_update` to true in the pilot configuration to keep the regular channel from replacing it.
Keep the original binary and configuration for rollback.

Hosted Sysward connections require HTTPS and a trusted certificate.
For private appliances, install a trusted certificate with a matching hostname. Set `verify_tls` to true in config.json.
Existing private deployments outside macOS retain their earlier behavior until you enable verification.

The optional `crypto_inventory` report includes the job request exchange and local OpenSSH and OpenSSL capabilities.
Failed queries and missing tools give unknown results. The agent never sends the tool output or private keys.
Go 1.26 builds report hybrid or classical only for a verified connection.
