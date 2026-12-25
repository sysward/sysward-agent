# Unix agent release checks

The deploy job takes a production snapshot before the first upload.
It keeps the publication lock through the full comparison, even if an upload fails.
The comparison begins after the last publication attempt.
It measures the same agents at 0, 5, 10 and 15 minutes.

Each original agent must send a new report after publication.
A ping, an inventory sent during publication or another agent cannot replace that report.
A failed comparison stops the workflow.
It cannot undo an upload or a download that already occurred.

## Verify the release files

The build assigns one version to all 12 Unix binaries.
It compares the Go metadata for each platform with its target and version.
It also creates both macOS manifests and a checksum list for all release files.

Before the production snapshot, the deploy job compares the downloaded list with the digest from the build job.
It then compares each file with its checksum.
This detects missing or changed files during transfer.
It does not provide a publisher signature to clients.

## Prepare the reader before the first release

Use a trusted release runner with Python 3.8 or later and a current PostgreSQL client.
Keep the database on the private network.
Use a certificate for the database hostname and TLS 1.2 or later.
Keep the web application credentials and cluster credentials out of the agent repository.

1. Create a dedicated PostgreSQL login named `sysward_release_reader` with no role memberships or administrative privileges.
2. Use the existing credential manager to generate its password.
3. Grant the login database connection access from the release runner only.
4. As the database owner, apply `ci/checkin_view.sql` once to the production database.
5. Make sure that the login can read only the release view among application objects.
6. Restrict the GitHub environment `unix-agent-release` to the protected `master` branch.

Before each snapshot, the client tests the login permissions in the same database session.
It rejects administrative roles, role memberships, database creation rights and permission to create objects in the release schema.
It rejects access to other application tables, views and sequences.
This includes column grants and grants to `PUBLIC`.
The login must not change the release view or grant its read access to another user.

If the client reports extra privileges, ask the database owner to review the grants.
Do not change shared grants without assessing the effect on other clients.
Review access to functions and other databases separately.
The automated test covers only the current database and does not evaluate functions.

The view returns one fingerprint and one UTC receipt time per active agent.
It includes reports from the last 15 minutes and excludes deleted records and future times.
The fingerprint covers both the organization and the agent ID.
Treat fingerprints as private identifiers.

## Preserve unresolved agents

Use the reviewed production snapshots from the [web comparison](https://github.com/sysward/web/blob/master/docs/agent-checkins.md).
Set `first` and `second` to their private paths.
Include every other unresolved snapshot as an additional argument.
Run this command from the agent repository.

```sh
private_dir=$(mktemp -d)
python3 -I ci/release_checkins.py references "$private_dir/required.json" "${first:?}" "${second:?}"
```

The command writes a new private JSON array and prints only the count.
Keep the file outside the repository.
Never remove a missing identity to make the comparison pass.
After an approved retirement or a resolved incident, review the required set again.

## Configure and test the release

Store the reader configuration as a JSON object in the environment secret `UNIX_RELEASE_CHECKIN_READER`.
Use the following fields.

| Field | Value |
| --- | --- |
| `host` | Certificate hostname of the production database |
| `port` | PostgreSQL port, which defaults to 5432 |
| `database` | Production database name |
| `password` | Password for the restricted login |
| `ca` | PEM text of the trusted issuer bundle |
| `required` | Nonempty array of unique fingerprints from the reviewed file |

On the trusted runner, load the same JSON into `CHECKIN_READER` through the credential manager.
Do not print the secret or put it on the command line.
Set `reference` to the private file that the web operator compared with the original snapshots.
Keep this file independent of the reader configuration.
Before merging the workflow, run the preflight.

```sh
python3 -I ci/release_checkins.py preflight "${reference:?}"
```

The preflight runs no uploads and writes no baseline.
Before connecting, it compares the configured identities with the reviewed file.
A missing, extra or substituted fingerprint stops the preflight.
Repeat this step after each change to the reader configuration.
The deployment uses the configured list and rejects an empty list or duplicate fingerprints.
An unreadable view, an empty active set or a missing required agent stops publication.
The deployment captures a new baseline even after a successful preflight.
The baseline includes every active agent, including any new arrivals.

The workflow prints counts only and removes its private baseline after the comparison.
If the runner stops early, treat continuity as unknown.
Keep the independent operator snapshots for investigations and future releases.
Coordinate with the web operator because the two repositories have separate deployment locks.

## Run the regression tests

Use a non-root account with PostgreSQL server tools, OpenSSL and Python on the path.
Run the tests from the repository root.

```sh
TEST_CHECKIN_POSTGRES=1 python3 -B -m unittest discover -s ci -p 'test_release_*.py'
```

The database test starts a temporary PostgreSQL instance on loopback.
It creates its own certificate and login.
It uses no production settings.
