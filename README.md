# Sysward Agent

For more information please visit https://sysward.com/


## Check-ins during a self-update

On Linux, FreeBSD, OpenBSD and macOS, the running agent finishes its normal cycle after replacing the executable.
It polls for jobs once and sends one report.
Its pings identify the version that started the cycle.
The next scheduled run starts the new version.
If the agent cannot determine the architecture or install the update, it continues with the existing version.

Older agents can still skip one report when they install this change.
The new behavior starts with the next self-update.
Compare the same active agent IDs before each release and for 15 minutes after publication.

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

### Optional crypto inventory

Each check-in reports the capabilities that local SSH and OpenSSL commands list.
The agent sends only result labels. It does not send keys, configurations, or command output.
Missing commands, failed queries and timeouts leave the corresponding fields empty.
Each local query has a 500 ms timeout.

The agent reports the transport of the latest successful request for jobs in the same run.
HTTP identifies a plaintext connection. Unverified means that the TLS client supplied no verified certificate chain.
If a verified connection lacks group information, the agent omits the exchange result.
The inventory does not change the TLS configuration or SSH settings.

### Server certificate observation

The agent reports `cert_status` separately from `agent_tls` for a successful job request without redirects.
The agent tests the server name, dates and trust chain with the certificates from that connection.
It uses the local trust store. It accepts the existing result when the client already verified the chain.
An unverified connection can still present a certificate that passes this test.
If the result is unavailable when the agent prepares its report, the agent omits the field.

This observation makes no additional request to the server.
It does not change the protocol, trust policy, proxy, job handling or update configuration.
Appliances retain their existing behavior even with self-signed, expired or mismatched certificates.
Clients that require a valid certificate still reject invalid certificates.
