"""Exercise a signed mirror with temporary keys. Use Go 1.27 for the signer."""

import os
from pathlib import Path
import shutil
import subprocess
import sys
import tempfile
import unittest

import release_bundle as bundle

ROOT = Path(__file__).resolve().parents[1]
VERSION = "20261226123"


class SignedRelease(unittest.TestCase):
    def test_complete_release(self):
        with tempfile.TemporaryDirectory() as directory:
            base = Path(directory)
            root = base / "build"
            root.mkdir()
            verifier = base / "sign-release"
            subprocess.run(["go", "build", "-o", verifier, "./cmd/sign-release"], cwd=ROOT, check=True)
            seeds = [base / name for name in ("ed", "ml")]
            for seed in seeds:
                seed.touch(mode=0o600)
                seed.write_bytes(os.urandom(32))

            def issue(path, obj):
                return subprocess.check_output(
                    [
                        verifier,
                        "-ed25519-seed",
                        seeds[0],
                        "-mldsa65-seed",
                        seeds[1],
                        "-version",
                        VERSION,
                        "-object",
                        obj,
                        path,
                    ]
                )

            probe = base / "example"
            probe.write_bytes(b"temporary")
            trusted = base / "independent"
            trusted.write_bytes(issue(probe, "example"))
            rotating = "--build-agents" not in sys.argv
            if rotating:
                active = seeds
                seeds = [base / "next-ed", base / "next-ml"]
                for seed in seeds:
                    seed.touch(mode=0o600)
                    seed.write_bytes(os.urandom(32))
                probe.with_suffix(".sig").unlink()
                trusted.write_bytes(trusted.read_bytes() + issue(probe, "example"))
                seeds = active
            keys = root / "release_keys.txt"
            shutil.copyfile(trusted, keys)
            if "--build-agents" in sys.argv:
                with tempfile.TemporaryFile() as archive:
                    subprocess.run(["git", "archive", "HEAD"], stdout=archive, check=True, cwd=ROOT)
                    archive.seek(0)
                    subprocess.run(["tar", "-xf", "-"], cwd=root, stdin=archive, check=True)
                shutil.copyfile(trusted, keys)
                subprocess.run(
                    [sys.executable, "-I", ROOT / "ci/release_bundle.py", "build", VERSION],
                    env=dict(os.environ, GOTOOLCHAIN_COMPAT="go1.22.12"),
                    cwd=root,
                    check=True,
                )
                subprocess.run(
                    [sys.executable, "-I", ROOT / "ci/release_bundle.py"],
                    env=dict(os.environ, GITHUB_RUN_ID=VERSION[8:]),
                    cwd=root,
                    check=True,
                )
            else:
                (root / "hosted").mkdir()
                (root / "version").write_text(VERSION)
                (root / "trex.py").write_text("legacy")
                for name in [*bundle.TARGETS, *("hosted/" + n for n in bundle.MODERN)]:
                    filename = bundle.ALIASES.get(name, name).encode()
                    (root / name).write_bytes(filename + trusted.read_bytes())
                _, metadata, checksums, _ = bundle.layout(root, VERSION)
                for name, data in metadata.items():
                    (root / name).write_bytes(data)
                (root / "release.sha256").write_bytes(checksums)
            digest = bundle.digest(root / "release.sha256")
            plan = root / "signature-targets.tsv"
            targets = [line.split("\t") for line in plan.read_text().splitlines()]
            self.assertEqual(len(targets), 20)
            for version, local, obj, source_hash in targets:
                self.assertEqual(version, VERSION)
                self.assertEqual(bundle.digest(root / local), source_hash)
                self.assertEqual(issue(root / local, obj).strip(), trusted.read_bytes().splitlines()[0])

            stage = base / "ready"

            def run(ok=False, **changes):
                args = dict(
                    root=root,
                    destination=stage,
                    verifier=verifier,
                    trusted_keys=trusted,
                    expected_digest=digest,
                    previous=int(VERSION) - 1,
                )
                if rotating:
                    args["signing_pair"] = 1
                args.update(changes)
                cli = [sys.executable, "-I", ROOT / "ci/release_bundle.py", "stage"]
                for key, value in args.items():
                    if value is not None:
                        cli.extend(["--" + key.replace("_", "-"), str(value)])
                result = subprocess.run(cli, capture_output=True, text=True)
                self.assertEqual(result.returncode == 0, ok, result.stderr)
                if not ok:
                    self.assertFalse(stage.exists())

            if rotating:
                run(signing_pair=None)
                run(signing_pair=2)
            run(previous=int(VERSION))
            run(expected_digest="0" * 64)
            run(trusted_keys=keys)
            wrong = base / "wrong"
            wrong.write_bytes(b"unenrolled\n")
            run(trusted_keys=wrong)
            original = plan.read_bytes()
            plan.write_bytes(original.splitlines()[0])
            run()
            plan.write_bytes(original)
            binary = root / "sysward"
            original = binary.read_bytes()
            binary.write_bytes(original + b"changed")
            run()
            binary.write_bytes(original)
            alias = root / "sysward_x86_64.sig"
            original = alias.read_bytes()
            shutil.copyfile(root / "sysward.sig", alias)
            run()
            alias.write_bytes(original)
            last = root / (targets[-1][1] + ".sig")
            original = last.read_bytes()
            last.unlink()
            run()
            for index in (0, -1):
                damaged = bytearray(original)
                damaged[index] ^= 1
                last.write_bytes(damaged)
                run()
            last.write_bytes(original)
            run(ok=True)
            payload = stage / "payload"
            self.assertEqual(len([p for p in payload.rglob("*") if p.is_file()]), 40)
            for _, local, obj, source_hash in targets:
                self.assertEqual(bundle.digest(payload / obj), source_hash)
                self.assertEqual(
                    bundle.digest(payload / (obj + ".sig")), bundle.digest(root / (local + ".sig"))
                )
            markers = stage / "activate"
            self.assertEqual(
                {p.name for p in markers.iterdir()},
                {"version", "macos-arm64.release", "macos-amd64.release"},
            )
            for marker in markers.iterdir():
                self.assertEqual(marker.read_bytes(), (root / marker.name).read_bytes())
            previous = base / "previous"
            previous.mkdir()
            (previous / "version").write_text("keep")
            with self.assertRaises(ValueError):
                bundle.stage(root, previous, verifier, trusted, digest, 1)
            self.assertEqual((previous / "version").read_text(), "keep")


if __name__ == "__main__":
    unittest.main(argv=[sys.argv[0]])
