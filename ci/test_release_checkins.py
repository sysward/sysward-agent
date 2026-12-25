import hashlib
import io
import json
import os
from pathlib import Path
import secrets
import socket
import subprocess
import sys
import tempfile
import unittest
from unittest.mock import patch

import release_checkins as guard

ROOT = Path(__file__).resolve().parents[1]
WORKFLOW = ROOT / ".github/workflows/build.yml"


class WorkflowTest(unittest.TestCase):
    def test_comparison_surrounds_every_publication(self):
        workflow = WORKFLOW.read_text()
        build, deploy = workflow.split("\n  deploy:\n")
        self.assertIn("            ci/release_checkins.py\n", build)
        self.assertIn("group: publish-agent-releases", deploy)
        self.assertIn("environment: unix-agent-release", deploy)
        self.assertNotIn("UNIX_RELEASE_CHECKIN_READER", build)
        self.assertIn("TEST_CHECKIN_POSTGRES=1", build)
        self.assertIn("if: github.ref == 'refs/heads/master'", deploy)
        self.assertIn("id: baseline", deploy)
        before = deploy.index("python3 -I ci/release_checkins.py before")
        after = deploy.index("python3 -I ci/release_checkins.py after")
        self.assertLess(before, deploy.index("aws s3 cp"))
        self.assertGreater(after, deploy.rindex("aws "))
        self.assertIn("if: always() && steps.baseline.outcome == 'success'", deploy[before:after])
        self.assertNotIn("continue-on-error", deploy)
        self.assertNotIn("cancel-in-progress: true", deploy)
        self.assertNotIn("aws s3 cp", build)
        self.assertEqual(deploy.count("CHECKIN_READER:"), 2)


def digest(key):
    return hashlib.sha256(key.encode()).hexdigest()


A, B, C = map(digest, ("1/10", "1/11", "2/10"))


def sample(at, *ids):
    return dict(at=at, reports={key: at - 1 for key in ids})


class GuardTest(unittest.TestCase):
    def setUp(self):
        directory = tempfile.TemporaryDirectory()
        self.addCleanup(directory.cleanup)
        self.base = Path(directory.name) / "checkins-12-3.json"
        self.reader = {"required": [A]}
        env = patch.dict(os.environ, RUNNER_TEMP=directory.name, GITHUB_RUN_ID="12",
                         GITHUB_RUN_ATTEMPT="3", GITHUB_STEP_SUMMARY="")
        env.start()
        self.addCleanup(env.stop)
        log = patch("sys.stdout", new_callable=io.StringIO)
        self.log = log.start()
        self.addCleanup(log.stop)

    def tearDown(self):
        for key in (A, B, C):
            self.assertNotIn(key, self.log.getvalue())

    def run_phase(self, phase, rows):
        with patch.dict(os.environ, CHECKIN_READER=json.dumps(self.reader)), \
                patch.object(guard, "snapshot", side_effect=rows), \
                patch.object(guard.time, "sleep") as wait:
            result = guard.main([phase])
            if phase == "after":
                self.assertEqual(wait.call_count, 3)
                self.assertFalse(self.base.exists())
            return result

    def test_preflight_cannot_create_or_replace_a_baseline(self):
        self.assertTrue(self.run_phase("preflight", [sample(1100, A, B)]))
        self.assertFalse(self.run_phase("preflight", [sample(1100, B, C)]))
        self.assertFalse(self.base.exists())

    def begin(self):
        self.assertTrue(self.run_phase("before", [sample(1100, A, B)]))
        self.assertEqual(self.base.stat().st_mode & 0o777, 0o600)

    def test_every_current_agent_must_return_even_if_not_pinned(self):
        self.begin()
        result = self.run_phase("after", [sample(t, A, C) for t in (1200, 1500, 1800, 2100)])
        self.assertFalse(result)
        self.assertIn("returned = 1 | awaiting = 1 | lost = 1 | other = 1", self.log.getvalue())

    def test_report_during_publication_or_at_cutoff_does_not_count(self):
        self.begin()
        rows = [sample(t, A, B) for t in (1200, 1500, 1800, 2100)]
        rows[-1]["reports"][B] = 1200
        self.assertFalse(self.run_phase("after", rows))

    def test_all_original_agents_can_return_late(self):
        self.begin()
        rows = [sample(1200, A), sample(1500, B), sample(1800, A), sample(2100, A, B, C)]
        self.assertTrue(self.run_phase("after", rows))
        for minute in (0, 5, 10, 15):
            self.assertIn(f"+{minute} min", self.log.getvalue())

    def test_preflight_rejects_missing_reference_empty_set_and_reuse(self):
        for row in (sample(1100), sample(1100, C, B)):
            self.assertFalse(self.run_phase("before", [row]))
            self.assertFalse(self.base.exists())
        self.begin()
        with self.assertRaises(FileExistsError):
            self.begin()

    def test_invalid_timestamp_or_identity_never_qualifies(self):
        for key, stamp in ((A, 199), (A, 1101), (A, float("nan")), ("other", 1100), (A, True)):
            with self.assertRaises(ValueError):
                guard.validate(dict(at=1100, reports={key: stamp}))

    def test_unreadable_or_short_comparison_never_passes(self):
        for failure in (sample(2099, A, B), OSError("database offline")):
            self.begin()
            with self.assertRaises((ValueError, OSError)):
                self.run_phase("after", [sample(t, A, B) for t in (1200, 1500, 1800)] + [failure])
            self.assertFalse(self.base.exists())

    def test_references_preserve_tenants_and_deduplicate(self):
        sources = [self.base.parent / name for name in ("first", "second")]
        for path, key in zip(sources, ("1/10", "2/10")):
            path.write_text(json.dumps(dict(target="production", at=1100, reports={key: 1000})))
        self.assertTrue(guard.main(["references", str(self.base), *map(str, sources), str(sources[0])]))
        self.assertEqual(json.loads(self.base.read_text()), sorted([A, C]))
        self.assertEqual(self.base.stat().st_mode & 0o777, 0o600)
        for target, key, stamp in (("staging", "1/10", 1000), ("production", "10", 1000),
                                   ("production", "1/10", 1), ("production", "1/10", 1101)):
            sources[0].write_text(json.dumps(dict(target=target, at=1100, reports={key: stamp})))
            with self.assertRaises(ValueError):
                guard.references(sources)

    def test_secret_and_database_errors_are_not_printed(self):
        reader = dict(host="invalid.invalid", database="test", password="private-test", ca="bad", required=[])
        for secret in ("", json.dumps(reader)):
            proc = subprocess.run([sys.executable, "-I", str(ROOT/"ci/release_checkins.py"), "before"],
                                  capture_output=True, text=True, timeout=10,
                                  env=dict(os.environ, CHECKIN_READER=secret, PATH=str(self.base.parent)))
            self.assertNotEqual(proc.returncode, 0)
            self.assertNotIn("private-test", proc.stdout + proc.stderr)
            self.assertFalse(self.base.exists())


@unittest.skipUnless(os.environ.get("TEST_CHECKIN_POSTGRES") == "1", "requires local PostgreSQL and OpenSSL")
class DatabaseTest(unittest.TestCase):
    def test_dedicated_reader_only_sees_recent_reports_over_verified_tls(self):
        with tempfile.TemporaryDirectory(dir="/tmp") as temp:
            root = Path(temp)

            def run(*args, sql=None):
                return subprocess.run(args, cwd=root, capture_output=True, check=True, text=True,
                                      input=sql, timeout=40).stdout

            run("initdb", "-D", "db", "-U", "postgres", "--auth-local=trust", "--auth-host=reject")
            run("openssl", "req", "-x509", "-newkey", "rsa:2048", "-nodes", "-days", "1",
                "-subj", "/CN=127.0.0.1", "-addext", "subjectAltName=IP:127.0.0.1",
                "-keyout", "db/server.key", "-out", "db/server.crt")
            (root/"db/server.key").chmod(0o600)
            (root/"db/pg_hba.conf").write_text(
                "local all postgres trust\nhostssl postgres sysward_release_reader 127.0.0.1/32 scram-sha-256\n")
            with socket.socket() as sock:
                sock.bind(("127.0.0.1", 0))
                port = str(sock.getsockname()[1])
            run("pg_ctl", "-D", "db", "-l", "server.log", "-o", f"-k {temp} -p {port} -h 127.0.0.1 -c ssl=on", "-w", "start")
            try:
                password = secrets.token_hex(24)
                sql = f"""
                    CREATE ROLE sysward_release_reader LOGIN PASSWORD '{password}';
                    CREATE TABLE agents (id int, organization_id int, deleted_at timestamp, last_report_at timestamp);
                    SET TIME ZONE 'UTC';
                    INSERT INTO agents VALUES (10,1,null,now()), (10,2,null,now()),
                        (11,1,now(),now()), (12,1,null,now()-interval '16 minutes'),
                        (13,1,null,null), (14,1,null,now()+interval '1 hour');
                """
                run("psql", "-Xq", "-v", "ON_ERROR_STOP=1", "-U", "postgres", "-d", "postgres",
                    "-h", temp, "-p", port, sql=sql + (ROOT/"ci/checkin_view.sql").read_text())
                reader = dict(host="127.0.0.1", database="postgres", port=port, password=password,
                              ca=(root/"db/server.crt").read_text())
                self.assertEqual(set(guard.snapshot(reader)["reports"]), {A, C})
                with patch.object(guard, "QUERY", "SELECT * FROM public.agents"):
                    with self.assertRaises(subprocess.CalledProcessError):
                        guard.snapshot(reader)
                with self.assertRaises(subprocess.CalledProcessError):
                    guard.snapshot(dict(reader, host="localhost"))
            finally:
                run("pg_ctl", "-D", "db", "-m", "fast", "-w", "stop")
