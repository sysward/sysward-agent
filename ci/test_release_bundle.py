import hashlib
import os
from pathlib import Path
import subprocess
import tempfile
import unittest
from unittest.mock import patch

import release_bundle as bundle


ROOT = Path(__file__).resolve().parents[1]


class BuildTest(unittest.TestCase):
    def test_arm_targets_and_one_release_version_for_every_platform(self):
        with patch.object(bundle, "compile_agent") as compile_agent, patch.object(bundle, "digest", return_value="a"*64), \
                patch.object(bundle.shutil, "copyfile"), patch.object(bundle.shutil, "copymode"), \
                patch.object(Path, "write_text"), patch.object(Path, "mkdir"), \
                patch.dict(os.environ, GOTOOLCHAIN_COMPAT="go1.22.12"):
            bundle.build("20261226123")
        calls = [c.args for c in compile_agent.call_args_list]
        self.assertEqual(len(calls), 18)
        for name, output, version, toolchain, *pin in calls:
            self.assertEqual(version, "20261226123")
            if output.startswith("hosted/"):
                self.assertEqual((toolchain, pin), (bundle.HYBRID_GO, []))
            elif name in bundle.MODERN:
                self.assertEqual((toolchain, pin), ("go1.22.12", ["a"*64]))
            else:
                self.assertEqual((toolchain, pin), (bundle.OPENBSD_GO, []))

    def test_actual_build_and_download_are_checked_before_release(self):
        workflow = (ROOT / ".github/workflows/build.yml").read_text()
        build, deploy = workflow.split("\n  deploy:\n")
        validate = build.index("python3 -I ci/release_bundle.py")
        self.assertLess(build.index("make build_agent"), validate)
        self.assertNotIn("if: github.ref", build[build.index("make build_agent"):validate])
        self.assertLess(validate, build.index("name: sysward-release"))
        self.assertIn("            release.sha256\n", build)
        self.assertLess(deploy.index("sha256sum --check --strict release.sha256"),
                        deploy.index("aws s3 cp"))
        self.assertIn("needs.test.outputs.bundle_digest", deploy)
        self.assertIn('echo "digest=$digest" >> "$GITHUB_OUTPUT"', build)
        self.assertIn('"$GITHUB_SHA" "$digest" >> "$GITHUB_STEP_SUMMARY"', build)
        self.assertIn("python3 -B ci/signed_rehearsal.py", build)

    def test_rejects_incorrect_platform_and_stale_binary(self):
        meta = ('\tpath\tgithub.com/sysward/sysward-agent\n'
                '\tbuild\tGOOS=linux\n\tbuild\tGOARCH=arm\n\tbuild\tGOARM=6,hardfloat\n'
                '\tbuild\t-ldflags="-s -X main.Version=20261225123"\n')
        bundle.validate("sysward_armv6l", meta, "20261225123")
        with self.assertRaises(ValueError):
            bundle.validate("sysward_armv6l", meta, "20261225123", "a"*64)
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
        Path("hosted").mkdir()
        for name in bundle.MODERN:
            Path("hosted", name).write_text(name)
        Path("release_keys.txt").write_text("unenrolled\n")
        Path("version").write_text("20261225123")
        for name in [*bundle.TARGETS, "trex.py"]:
            Path(name).write_text(name)
        with patch.object(bundle.subprocess, "check_output"), patch.object(bundle, "validate") as check:
            with self.assertRaises(ValueError):
                bundle.prepare("124")
            bundle.prepare("123")
            self.assertEqual(check.call_count, 20)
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
        targets = [line.split("\t") for line in Path("signature-targets.tsv").read_text().splitlines()]
        self.assertEqual(len(targets), 20)
        for version, local, obj, digest in targets:
            self.assertEqual(version, "20261225123")
            self.assertEqual(digest, bundle.digest(local))
            if local.startswith("hosted/"):
                self.assertEqual(obj, "hosted/" + digest + "/sysward")
            elif local.startswith("sysward_darwin_"):
                self.assertEqual(obj, "macos-" + local.split("_")[-1] + "/" + version + "/sysward")
            else:
                self.assertEqual(obj, local)
        # The checksum manifest is valid for the enrolled build. The
        # unsigned publication job must still stop before its first write.
        original = manifest.read_text()
        original_digest = expected
        keys = Path("release_keys.txt")
        old = bundle.digest(str(keys))
        for value in ["enrolled-public-pair\n", "unenrolled\nextra\n"]:
            keys.write_text(value)
            manifest.write_text(original.replace(old, bundle.digest(str(keys))))
            expected = hashlib.sha256(manifest.read_bytes()).hexdigest()
            self.assertFalse(verify())
        keys.write_text("unenrolled\n")
        manifest.write_text(original)
        expected = original_digest
        hosted = Path("hosted/sysward")
        hosted.write_text("damaged")
        self.assertFalse(verify())
        hosted.write_text("sysward")
        self.assertTrue(verify())
        path = Path("sysward_armv6l")
        path.unlink()
        self.assertFalse(verify())
        path.write_text("wrong binary")
        self.assertFalse(verify())
        manifest.write_text(f"{bundle.digest(str(path))}  {path}\n")
        self.assertFalse(verify())
