# Unix release signatures

The default build remains unenrolled.
The file `release_keys.txt` contains the exact line `unenrolled` until the operators install trusted public keys.
An enrolled build requires both Ed25519 and ML-DSA-65 signatures before it executes a downloaded file.
The rule covers Unix packages that update themselves, macOS releases and the second hosted build.
The package manager and Windows use separate signing systems.

## Prepare a release

Keep both independent 32-byte signing seeds offline.
Give only the owner access to each seed file.
Use an isolated signer with Go 1.27 or later.
Build the signer from the reviewed source.

```sh
go build -o sign-release ./cmd/sign-release
```

On the offline signer, review the release number, file and published path.
Run the command once per published object.
Use a separate copy for each alias.

```sh
./sign-release -ed25519-seed "$ED_SEED_PATH" -mldsa65-seed "$ML_SEED_PATH" \
  -version "$VERSION" -object sysward_x86_64 sysward_x86_64
```

The signer writes the detached signature next to the artifact with the suffix `.sig`.
It prints only the public key pair.
Each signature covers the object path, version, length and SHA-256 digest.
Use the exact path relative to the release root.
The macOS path includes the version.
The hosted path includes the digest.

## Enroll and rotate

Authenticate the public pair through an independent trusted channel.
Put one public pair per line in `release_keys.txt` before you build an enrolled agent.
Ship the first verifier through a trusted installation path.
A client that trusts only HTTPS cannot authenticate its initial keys independently.

Publish all signatures and objects before the version marker.
Keep the previous signed release and the authenticated recovery channel available.
Do not publish an unenrolled build on an enrolled channel.
The current publication workflow does not ship signatures.

For rotation, distribute a build that trusts the old and new pairs under the old signatures.
Make sure that every active enrolled agent reports that version.
Switch both signatures to the new pair.
After the transition, distribute a build that removes the old pair.
Never mix keys from different pairs.
Rollback requires a higher version of the previous code with both current signatures.

## Review the detached files

The release artifact includes `signature-targets.tsv`.
Each line lists the version, local file, published path and SHA-256 digest.
Compare these fields with the reviewed build.
Verify each detached signature on a separate machine with a trusted copy of the public keys.

```sh
./sign-release -verify "$TRUSTED_PUBLIC_KEYS" -version "$VERSION" -object sysward_x86_64 sysward_x86_64
```

Never use a key file from the download itself as the trust source.
The unsigned GitHub publisher stops before the first upload if the release contains enrolled keys.
The build artifact remains available for the offline signer.
