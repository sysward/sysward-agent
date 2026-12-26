import hashlib
import json
import os
from pathlib import Path
import tempfile
import unittest

from diagnose_hosted import diagnose


class Diagnosis(unittest.TestCase):
    def setUp(self):
        d = tempfile.TemporaryDirectory()
        self.addCleanup(d.cleanup)
        self.root = Path(d.name)
        self.path = self.root / 'sysward'
        self.path.write_bytes(b'compatible')
        self.old = hashlib.sha256(b'compatible').hexdigest()
        self.new = hashlib.sha256(b'modern').hexdigest()
        self.cfg = self.root / 'config.json'
        self.cfg.write_text(json.dumps({'host': 'SYSWARD.COM.:443', 'api_key': 'fixture-secret'}))

    def result(self, kernel='6.8.0-51-generic', skip=False):
        before = {f.name: f.read_bytes() for f in self.root.iterdir()}
        result = diagnose(self.root, self.old, self.new, kernel, 50000, skip)
        self.assertEqual(before, {f.name: f.read_bytes() for f in self.root.iterdir()})
        self.assertNotIn('fixture-secret', result)
        return result

    def test_builds_and_kernel(self):
        self.assertIn('No retry marker', self.result())
        self.assertIn('kernel does not qualify', self.result('3.1.0'))
        self.assertIn('No retry marker', self.result('3.2.0'))
        self.path.write_bytes(b'modern')
        self.assertIn('cannot prove', self.result())
        self.path.write_bytes(b'unrecognized')
        self.assertIn('Unknown build', self.result())

    def test_retry_boundary(self):
        marker = self.root / 'sysward.hosted-attempt'
        marker.touch()
        os.utime(marker, (28401, 28401))
        self.assertIn('window is active', self.result())
        os.utime(marker, (28400, 28400))
        self.assertIn('window elapsed', self.result())

    def test_appliance_and_disabled_or_custom_channel(self):
        self.assertIn('disables updates', self.result(skip=True))
        for extra, reason in [({'host': 'sysward.com.example'}, 'appliance'),
                              ({'skip_self_update': True}, 'disables updates'),
                              ({'release_url': 'https://fixture-secret.invalid'}, 'custom')]:
            self.cfg.write_text(json.dumps(dict({'host': 'sysward.com'}, **extra)))
            self.assertIn(reason, self.result())

    def test_fail_closed_on_bad_input(self):
        with self.assertRaises(ValueError):
            diagnose(self.root, self.old, self.old, '6.8', 0, False)
        self.cfg.write_text('not-json')
        with self.assertRaises(ValueError):
            self.result()
        self.cfg.unlink()
        self.cfg.symlink_to(self.path)
        with self.assertRaises(ValueError):
            self.result()
