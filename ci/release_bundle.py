"""Validate the built release before GitHub transfers it to the publication job."""
import argparse
import hashlib
import os
from pathlib import Path
import re
import shutil
import subprocess
import sys
import tempfile

TARGETS = {
    "sysward": ("linux", "amd64"),
    "sysward_x86_64": ("linux", "amd64"),
    "sysward_arm64": ("linux", "arm64"),
    "sysward_aarch64": ("linux", "arm64"),
    "sysward_armv7l": ("linux", "arm", "7"),
    "sysward_armv6l": ("linux", "arm", "6"),
    **{f"sysward_{system}_{arch}": (system, arch)
       for system in ("freebsd", "openbsd", "darwin") for arch in ("amd64", "arm64")},
}


ALIASES = {"sysward_x86_64": "sysward", "sysward_aarch64": "sysward_arm64"}
MODERN = {name for name, target in TARGETS.items()
          if name not in ALIASES and target[0] != "openbsd"}
HYBRID_GO = "go1.26.12"
OPENBSD_GO = "go1.27.4"


def compile_agent(name, output, version, toolchain, pin=None):
    system, arch, *arm = TARGETS[name]
    env = dict(os.environ, GOOS=system, GOARCH=arch, CGO_ENABLED="0", GOTOOLCHAIN=toolchain)
    if arm:
        env["GOARM"] = arm[0]
    flags = f"-s -X main.Version={version}"
    if pin:
        flags += f" -X main.hostedBuildSHA256={pin}"
    subprocess.run(["go", "build", "-ldflags", flags, "-o", output, "."], check=True, env=env)


def build(version):
    if not re.fullmatch("[0-9]{8,19}", version) or int(version) >= 2**63:
        raise ValueError("Invalid build number")
    Path("hosted").mkdir(exist_ok=True)
    for name in TARGETS:
        if name in ALIASES:
            shutil.copyfile(ALIASES[name], name)
            shutil.copymode(ALIASES[name], name)
        elif name in MODERN:
            output = "hosted/" + name
            compile_agent(name, output, version, HYBRID_GO)
            compile_agent(name, name, version, os.environ["GOTOOLCHAIN_COMPAT"], digest(output))
        else:
            compile_agent(name, name, version, OPENBSD_GO)
    Path("version").write_text(version)


def validate(name, metadata, version, pin=None, modern=False):
    fields = dict(line.split("=", 1) for line in metadata.splitlines()
                  if line.startswith("\tbuild\t") and "=" in line)
    system, arch, *arm = TARGETS[name]
    flags = fields.get("\tbuild\t-ldflags", "")
    pins = re.findall(r'main\.hostedBuildSHA256=([^ "]+)', flags)
    if pins != ([pin] if pin else []):
        raise ValueError(f"Incorrect hosted build pin for {name}")
    if modern and not metadata.splitlines()[0].endswith(HYBRID_GO):
        raise ValueError(f"Incorrect hosted toolchain for {name}")
    if ("\tpath\tgithub.com/sysward/sysward-agent" not in metadata.splitlines()
            or fields.get("\tbuild\tGOOS") != system or fields.get("\tbuild\tGOARCH") != arch
            or (arm and fields.get("\tbuild\tGOARM", "").split(",")[0] != arm[0])
            or not re.search(r'(?:^|[ "])main\.Version=' + version + r'(?:$|[ "])',
                             fields.get("\tbuild\t-ldflags", ""))):
        raise ValueError(f"Unexpected target or release version for {name}")


def prepare(run_id):
    version = Path("version").read_text()
    if (not re.fullmatch("[0-9]{9,19}", version) or int(version) >= 2**63
            or version[8:] != run_id):
        raise ValueError("Invalid version for this workflow run")
    def metadata(path):
        return subprocess.check_output(["go", "version", "-m", path], text=True, timeout=30)

    for name in TARGETS:
        original = ALIASES.get(name, name)
        pin = None
        if original in MODERN:
            path = "hosted/" + original
            pin = digest(path)
            if name == original:
                validate(name, metadata(path), version, modern=True)
        validate(name, metadata(name), version, pin)
    _, metadata_files, manifest, _ = layout(Path("."), version)
    for name, data in metadata_files.items():
        Path(name).write_bytes(data)
    Path("release.sha256").write_bytes(manifest)
    print(f"Validated {len(TARGETS)} release binaries for version {version}")


def layout(root, version):
    files = [*TARGETS, "trex.py", "version", "release_keys.txt"]
    files.extend("hosted/" + name for name in TARGETS if name in MODERN)
    digests = {name: digest(root / name) for name in files}
    metadata = {}
    # The signature covers the public object path, not the build filename.
    # Aliases with identical bytes still require their own signatures.
    objects = {name: name for name in TARGETS}
    for name in sorted(MODERN):
        local = "hosted/" + name
        objects[local] = f"hosted/{digests[local]}/sysward"
    for cpu in ("arm64", "amd64"):
        objects["sysward_darwin_" + cpu] = f"macos-{cpu}/{version}/sysward"
        metadata[f"macos-{cpu}.release"] = f"{version} {digests['sysward_darwin_' + cpu]}\n".encode()
    metadata["signature-targets.tsv"] = "".join(
        f"{version}\t{local}\t{obj}\t{digests[local]}\n" for local, obj in objects.items()
    ).encode()
    digests.update({name: hashlib.sha256(data).hexdigest() for name, data in metadata.items()})
    manifest = "".join(f"{value}  {name}\n" for name, value in digests.items()).encode()
    return objects, metadata, manifest, digests


def stage(root, destination, verifier, trusted_keys, expected_digest, previous, signing_pair=None):
    """Build a local mirror only. Never execute an agent or read trust from the download."""
    root = root.resolve(strict=True)
    destination = destination.absolute()
    verifier = verifier.resolve(strict=True)
    trusted_keys = trusted_keys.resolve(strict=True)
    if (root in verifier.parents or root in trusted_keys.parents or
            root in destination.resolve().parents or destination.exists() or destination.is_symlink()):
        raise ValueError("Use independent trust inputs and a new directory outside the download")
    if (root / "hosted").is_symlink() or digest(root / "release.sha256") != expected_digest:
        raise ValueError("Use the digest from the reviewed build")
    version = (root / "version").read_bytes().decode("ascii")
    if not re.fullmatch("[0-9]{9,19}", version) or not 0 < previous < int(version) < 2**63:
        raise ValueError("The release must follow the current version")
    keys = trusted_keys.read_bytes()
    if keys.strip() in (b"", b"unenrolled") or keys != (root / "release_keys.txt").read_bytes():
        raise ValueError("The enrolled key set differs from the independent copy")
    pairs = keys.splitlines()
    if signing_pair is None and len(pairs) == 1:
        signing_pair = 1
    if len(pairs) not in (1, 2) or signing_pair not in range(1, len(pairs) + 1):
        raise ValueError("Select the active signing pair for the whole release")
    objects, metadata, manifest, hashes = layout(root, version)
    if (hashlib.sha256(manifest).hexdigest() != expected_digest
            or hashlib.sha256(version.encode()).hexdigest() != hashes["version"]
            or hashlib.sha256(keys).hexdigest() != hashes["release_keys.txt"]
            or len(set(objects.values())) != len(objects)
            or any((root / name).is_symlink() or (root / name).read_bytes() != data
                   for name, data in metadata.items())):
        raise ValueError("The release files or target list differ from the reviewed build")

    # Verify the exact private copies that will enter the mirror. Do not read
    # paths from the downloaded target list, or reread files after validation.
    with tempfile.TemporaryDirectory(dir=destination.parent) as directory:
        work = Path(directory)
        pins = work / "public"
        pins.write_bytes(keys)
        mirror = work / "mirror"
        for name, obj in objects.items():
            target = mirror / "payload" / obj
            target.parent.mkdir(parents=True, exist_ok=True)
            data = (root / name).read_bytes()
            if hashlib.sha256(data).hexdigest() != hashes[name] or keys not in data:
                raise ValueError("Expected an enrolled agent from the reviewed build")
            target.write_bytes(data)
            signature = root / (name + ".sig")
            if signature.is_symlink() or not signature.is_file() or signature.stat().st_size > 4096:
                raise ValueError("Missing or invalid detached signature")
            target.with_suffix(".sig").write_bytes(signature.read_bytes())
            result = subprocess.check_output(
                [verifier, "-verify", pins, "-verify-pair", str(signing_pair),
                 "-version", version, "-object", obj, target], timeout=30, cwd=work)
            if result != b"Verified release signature.\n":
                raise ValueError("Expected the reviewed release verifier")
        markers = mirror / "activate"
        markers.mkdir()
        for name, data in metadata.items():
            if name.endswith(".release"):
                (markers / name).write_bytes(data)
        (markers / "version").write_text(version)
        mirror.rename(destination)
    print(f"Prepared {len(objects)} signed objects for version {version}. No upload occurred.")


def stage_command():
    parser = argparse.ArgumentParser(description=stage.__doc__)
    parser.add_argument("--root", type=Path, required=True)
    parser.add_argument("--destination", type=Path, required=True)
    parser.add_argument("--verifier", type=Path, required=True)
    parser.add_argument("--trusted-keys", type=Path, required=True)
    parser.add_argument("--expected-digest", required=True)
    parser.add_argument("--signing-pair", type=int, choices=(1, 2))
    parser.add_argument("--previous", type=int, required=True)
    stage(**vars(parser.parse_args(sys.argv[2:])))


def digest(name):
    path = Path(name)
    if path.is_symlink() or not path.is_file() or not path.stat().st_size:
        raise ValueError(f"Missing or invalid release file {name}")
    return hashlib.sha256(path.read_bytes()).hexdigest()


if __name__ == "__main__":
    try:
        if len(sys.argv) == 3 and sys.argv[1] == "build":
            build(sys.argv[2])
        elif sys.argv[1:2] == ["stage"]:
            stage_command()
        elif len(sys.argv) == 1:
            prepare(os.environ["GITHUB_RUN_ID"])
        else:
            sys.exit("Expected build or stage")
    except (KeyError, OSError, ValueError, subprocess.SubprocessError) as error:
        sys.exit(str(error))
