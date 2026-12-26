"""Validate the built release before GitHub transfers it to the publication job."""
import hashlib
import os
from pathlib import Path
import re
import shutil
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

    files = [*TARGETS, "trex.py", "version", "release_keys.txt"]
    for name in TARGETS:
        original = ALIASES.get(name, name)
        pin = None
        if original in MODERN:
            path = "hosted/" + original
            pin = digest(path)
            if name == original:
                validate(name, metadata(path), version, modern=True)
                files.append(path)
        validate(name, metadata(name), version, pin)
    digests = {name: digest(name) for name in files}
    # The signature covers the public object path, not the build filename.
    # Aliases with identical bytes still require their own signatures.
    objects = {name: name for name in TARGETS}
    for name in sorted(MODERN):
        local = "hosted/" + name
        objects[local] = f"hosted/{digests[local]}/sysward"
    for cpu in ("arm64", "amd64"):
        objects["sysward_darwin_" + cpu] = f"macos-{cpu}/{version}/sysward"
        manifest = Path(f"macos-{cpu}.release")
        manifest.write_text(f"{version} {digests['sysward_darwin_' + cpu]}\n")
        digests[manifest.name] = digest(manifest)
    plan = Path("signature-targets.tsv")
    plan.write_text("".join(f"{version}\t{local}\t{obj}\t{digests[local]}\n" for local, obj in objects.items()))
    digests[plan.name] = digest(plan)
    Path("release.sha256").write_text("".join(f"{value}  {name}\n" for name, value in digests.items()))
    print(f"Validated {len(TARGETS)} release binaries for version {version}")


def digest(name):
    path = Path(name)
    if path.is_symlink() or not path.is_file() or not path.stat().st_size:
        raise ValueError(f"Missing or invalid release file {name}")
    return hashlib.sha256(path.read_bytes()).hexdigest()


if __name__ == "__main__":
    try:
        if len(sys.argv) == 3 and sys.argv[1] == "build":
            build(sys.argv[2])
        else:
            prepare(os.environ["GITHUB_RUN_ID"])
    except (KeyError, OSError, ValueError, subprocess.SubprocessError) as error:
        sys.exit(str(error))
