import hashlib
import os
from pathlib import Path
import re
import subprocess
import tempfile
import unittest
from unittest.mock import patch

import release_bundle as bundle


ROOT = Path(__file__).resolve().parents[1]


class BuildTest(unittest.TestCase):
    def test_arm_targets_and_one_release_version_for_every_platform(self):
        result = subprocess.run(["make", "-n", "build_agent", "GITHUB_RUN_ID=12345"], cwd=ROOT,
                                text=True, capture_output=True, check=True)
        commands = result.stdout.replace("\\\n", " ")
        for cpu in ("6", "7"):
            line, = (s for s in commands.splitlines() if s.endswith("-o sysward_armv" + cpu + "l"))
            self.assertIn("GOARM=" + cpu + " ", line)
        versions = re.findall(r"main.Version=([0-9]+)", commands)
        self.assertEqual(len(versions), 11)
        self.assertEqual(len(set(versions)), 1)
        self.assertRegex(versions[0], r"^[0-9]{8}12345$")
        self.assertIn(versions[0] + " > version", commands)

    def test_actual_build_and_download_are_checked_before_release(self):
        workflow = (ROOT / ".github/workflows/build.yml").read_text()
        build, deploy = workflow.split("\n  deploy:\n")
        validate = build.index("python3 -I ci/release_bundle.py")
        self.assertLess(build.index("make build_agent"), validate)
        self.assertNotIn("if: github.ref", build[build.index("make build_agent"):validate])
        self.assertLess(validate, build.index("name: sysward-release"))
        self.assertIn("            release.sha256\n", build)
        self.assertLess(deploy.index("sha256sum --check --strict release.sha256"),
                        deploy.index("id: baseline"))
        self.assertIn("needs.test.outputs.bundle_digest", deploy)

    def test_rejects_incorrect_platform_and_stale_binary(self):
        meta = ('\tpath\tgithub.com/sysward/sysward-agent\n'
                '\tbuild\tGOOS=linux\n\tbuild\tGOARCH=arm\n\tbuild\tGOARM=6,hardfloat\n'
                '\tbuild\t-ldflags="-s -X main.Version=20261225123"\n')
        bundle.validate("sysward_armv6l", meta, "20261225123")
        for wrong in (meta.replace("linux", "freebsd"), meta.replace("=6,", "=7,"),
                      meta.replace("=arm", "=arm64"), meta.replace("123", "1234"), ""):
            with self.assertRaises(ValueError):
                bundle.validate("sysward_armv6l", wrong, "20261225123")

    def test_download_rejects_missing_or_changed_files_and_replaced_manifest(self):
        workflow = (ROOT / ".github/workflows/build.yml").read_text()
        step = workflow.split("- name: Verify every downloaded release file")[1].split("- name:", 1)[0]
        commands = step.split("run: |", 1)[1]
        directory = tempfile.TemporaryDirectory()
        self.addCleanup(directory.cleanup)
        self.addCleanup(os.chdir, Path.cwd())
        os.chdir(directory.name)
        Path("ci").mkdir()
        Path("version").write_text("20261225123")
        for name in [*bundle.TARGETS, "trex.py", "ci/release_checkins.py"]:
            Path(name).write_text(name)
        with patch.object(bundle.subprocess, "check_output"), patch.object(bundle, "validate") as check:
            with self.assertRaises(ValueError):
                bundle.prepare("124")
            bundle.prepare("123")
            self.assertEqual(check.call_count, 12)
        manifest = Path("release.sha256")
        expected = hashlib.sha256(manifest.read_bytes()).hexdigest()
        staged = workflow.split("name: sysward-release", 1)[1].split("path: |", 1)[1].split("\n\n", 1)[0]
        self.assertEqual(set(staged.split()) - {"release.sha256"},
                         {line.split()[1] for line in manifest.read_text().splitlines()})
        for arch in ("arm64", "amd64"):
            digest = bundle.digest("sysward_darwin_" + arch)
            self.assertEqual(Path(f"macos-{arch}.release").read_text(), f"20261225123 {digest}\n")

        def verify():
            result = subprocess.run(["bash", "-eo", "pipefail", "-c", commands],
                                    env=dict(os.environ, EXPECTED_DIGEST=expected), capture_output=True)
            return result.returncode == 0

        self.assertTrue(verify())
        path = Path("sysward_armv6l")
        path.unlink()
        self.assertFalse(verify())
        path.write_text("wrong binary")
        self.assertFalse(verify())
        manifest.write_text(f"{bundle.digest(str(path))}  {path}\n")
        self.assertFalse(verify())
