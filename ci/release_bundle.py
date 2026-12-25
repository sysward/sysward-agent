"""Validate the built release before GitHub transfers it to the publication job."""
import hashlib
import os
from pathlib import Path
import re
import subprocess
import sys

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


def validate(name, metadata, version):
    fields = dict(line.split("=", 1) for line in metadata.splitlines()
                  if line.startswith("\tbuild\t") and "=" in line)
    system, arch, *arm = TARGETS[name]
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
    for name in TARGETS:
        metadata = subprocess.check_output(["go", "version", "-m", name], text=True, timeout=30)
        validate(name, metadata, version)
    files = [*TARGETS, "trex.py", "version", "ci/release_checkins.py"]
    digests = {name: digest(name) for name in files}
    for cpu in ("arm64", "amd64"):
        manifest = Path(f"macos-{cpu}.release")
        manifest.write_text(f"{version} {digests['sysward_darwin_' + cpu]}\n")
        digests[manifest.name] = digest(manifest)
    Path("release.sha256").write_text("".join(f"{value}  {name}\n" for name, value in digests.items()))
    print(f"Validated {len(TARGETS)} release binaries for version {version}")


def digest(name):
    path = Path(name)
    if path.is_symlink() or not path.is_file() or not path.stat().st_size:
        raise ValueError(f"Missing or invalid release file {name}")
    return hashlib.sha256(path.read_bytes()).hexdigest()


if __name__ == "__main__":
    try:
        prepare(os.environ["GITHUB_RUN_ID"])
    except (KeyError, OSError, ValueError, subprocess.SubprocessError) as error:
        sys.exit(str(error))
