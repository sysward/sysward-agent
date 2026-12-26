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

### Hosted updates

The standard agent requires verified HTTPS for `sysward.com` on port 443.
The current updater runs a temporary candidate with `-version` before it replaces the installed agent.
For the hosted address, that candidate tests the API with a credential-free HEAD request.
If certificate validation or the connection fails, the updater keeps the installed agent.
A normal version request stays local.
Private appliance updates skip this hosted test.

After a successful report, compatible hosts can try a second binary from the same release.
The agent tests the pinned binary for a verified hybrid connection before installation.
If that test fails, the compatible binary continues to report.
The agent keeps a hard link to its previous compatible binary during promotion.

### Optional appliance certificate verification

The Unix agent supports the boolean `verify_tls` setting to `/opt/sysward/bin/config.json`.
Older agents can ignore this setting. Make sure that the installed version supports it.

If you omit the setting or set it to `false`, the agent keeps its existing connection policy.
An explicit HTTP endpoint still works. HTTP exposes credentials and inventory on the network.
macOS still validates HTTPS certificates.

To enable verification on a test host, first install the issuing authority in the operating system trust store.
Use an appliance hostname that matches the certificate.
Set `protocol` to `https` and add `"verify_tls": true` to the existing JSON object.
Keep the existing host, API key, and agent identity.

With verification enabled, the agent requires HTTPS with TLS 1.2 or later even if the saved protocol says HTTP.
It rejects redirects and certificates that fail validation. It never retries over HTTP.
The setting does not require a post-quantum key exchange.
Confirm a new package report, job poll and postback before enabling verification on more agents.
To restore the previous policy, restore the original configuration.

### Test appliance connections through a proxy

From the agent repository, use Go 1.26.12 to run the isolated tests.

```sh
SKIP_UPDATES=true GOTOOLCHAIN=go1.26.12 go test -race -count=1 -v -run '^Test(VerifiedAppliance|Appliance|SelfUpdateKeepsCheckIn)' .
```

The proxy test uses a local CONNECT tunnel and a temporary private certificate authority.
It enables `tlsmlkem=1` only for the test.
The test compares the negotiated TLS group with the job connection that the agent reports.
It covers hybrid and classical TLS 1.3 and classical TLS 1.2.
The verified client must reject an invalid or missing certificate and a proxy refusal.

On Linux, the update test replaces a temporary agent binary during the same cycle.
It requires two pings, one job poll and one inventory report through the proxy.
If the appliance rejects the report, the test requires the agent to return the error.

The ordinary release build keeps its existing Go toolchain.
The `verify_tls` setting alone does not enable hybrid key exchange.
The separate compatibility tests cover explicit HTTP and legacy HTTPS with invalid certificates.

### Hosted Linux TLS pilot

The separate `hosted-tls-pilot` artifact contains Linux binaries for amd64 and arm64.
The separate pilot leaves the installed agent and its update channel unchanged.
The pilot requires a trusted certificate for `sysward.com` and rejects redirects.
It can negotiate hybrid or classical key exchange.
A classical result still requires a trusted certificate.

On Linux amd64, run `./hosted-pilot-amd64 -probe` to test the hosted TLS connection.
The probe sends a HEAD request without an API key.
An HTTP 405 response means that the endpoint rejected HEAD.
The probe tests TLS only. It cannot confirm that an agent can check in.

Use a dedicated, explicitly approved hosted Linux test machine for an authenticated run.
The machine must already have a unique agent identity and an enrollment at exactly `https://sysward.com`.
Exclude appliances and machines that share an agent identity.
Keep the pilot binary outside the installed agent directory.
Follow the [check-in procedure](https://github.com/sysward/web/blob/master/docs/agent-checkins.md) before and after each change.

1. On the approved machine, run `sha256sum -c SHA256SUMS` in the extracted artifact directory.
2. Reserve one scheduled run for the pilot. Prevent overlap with the installed agent.
3. On amd64, run `sudo ./hosted-pilot-amd64 -run-on APPROVED_HOSTNAME` with the approved machine name.
4. On arm64, use `hosted-pilot-arm64` instead.
5. Resume the normal schedule after the single run.
6. Compare the same agent IDs at 5, 10 and 15 minutes. Stop expansion if any ID misses the deadline.

The authenticated run processes normal jobs and sends inventory.
It skips self-update and leaves cron, the installed binary and the enrollment configuration in place.
If verification fails, investigate the certificate and trust store. The pilot never retries with verification disabled.

### Investigate an absent TLS group on Linux

A compatible build and a hosted build can report the same version.
Use the reviewed release artifact for the installed version and architecture.
For Linux amd64, use the hashes of `sysward` and `hosted/sysward` from `release.sha256`.
Set `COMPATIBLE` and `HOSTED` to those two SHA-256 values in that order.
On the authorized Linux host, run the following command from this checkout.

```sh
python3 -I ci/diagnose_hosted.py "$COMPATIBLE" "$HOSTED"
```

The diagnostic reads the installed files in `/opt/sysward/bin`.
It does not run the agent, contact the server or change the retry timer.
It prints a classification without the API key, host name or custom URL.
The current shell and scheduled service can use different environment variables.
An active retry timer does not identify the reason for a failed attempt.
Review the local update log for the last attempt.
Keep the working agent installed.
