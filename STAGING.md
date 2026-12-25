# Linux staging probe

The probe submits one inventory report from `sysward-ubuntu-22` to `staging.sysward.com`.
It uses the current machine identity and leaves the installed enrollment in place.
It skips package collection, jobs and self-updates.
Only the tagged test executable includes this probe.

Use Go 1.26.11 from the repository root.
Build the test executable in a private directory outside the release files.

```bash
set -euo pipefail
umask 077
work=$(mktemp -d)
export GOTOOLCHAIN=go1.26.11
go test -race -tags stagingpilot -run '^TestPilot' .
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go test -c -tags stagingpilot \
  -trimpath -o "$work/pilot" .
```

Copy the executable to a private directory on the lab guest.
Obtain the public staging CA certificate through the authenticated lab control plane.
Save it as `staging-ca.pem` beside the executable.
Keep the CA out of the system trust store.

Before a live run, use the web repository to test all staging proxies and the signed revocation list.
Use the agent comparison before and after every deployment.
Use the same two pilot identities throughout each observation.

Run `./pilot --report` from that directory through the authorized test harness.
Supply one staging API key and a newline through standard input.
Keep the key out of files, arguments and logs.

The probe downloads the signed list from the fixed staging HTTP address without credentials.
It rejects lists at least 20 minutes old.
The HTTPS client requires the staging root, hostname and current revocation status.
It sends the key in the request header and refuses redirects.
A successful run prints `Linux staging check-in accepted.`
Use the server report timestamp to make sure that the original identity returned.
