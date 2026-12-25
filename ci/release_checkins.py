"""Compare stored production reports before and after Unix agent publication."""
import hashlib
import json
import math
import os
from pathlib import Path
import re
import subprocess
import sys
import tempfile
import time

WINDOW = 900
IDENTITY = re.compile(r"[0-9a-f]{64}")
QUERY = """
BEGIN READ ONLY;
SET LOCAL statement_timeout = '10s';
SET LOCAL search_path = pg_catalog;
SELECT json_build_object('at', extract(epoch FROM now()),
                         'reports', coalesce(json_object_agg(identity, reported), '{}'::json))
FROM sysward_release.active_agents;
COMMIT;
"""


def snapshot(reader):
    # Pass no repository credentials, inherited libpq overrides or key material
    # on the command line. The login can read only the operational view.
    with tempfile.TemporaryDirectory() as folder:
        ca = Path(folder) / "root.pem"
        ca.write_text(reader["ca"])
        env = dict(PATH=os.environ["PATH"], HOME=folder, PGHOST=reader["host"],
                   PGPORT=str(reader.get("port", 5432)), PGUSER="sysward_release_reader",
                   PGDATABASE=reader["database"], PGPASSWORD=reader["password"],
                   PGCONNECT_TIMEOUT="8", PGSSLROOTCERT=str(ca))
        if (not re.fullmatch(r"[a-zA-Z0-9][a-zA-Z0-9.-]{0,252}", env["PGHOST"])
                or not re.fullmatch(r"[a-zA-Z0-9_.-]+", env["PGDATABASE"]) or not env["PGPASSWORD"]):
            raise ValueError("Invalid reader")
        options = "sslmode=verify-full ssl_min_protocol_version=TLSv1.2 gssencmode=disable"
        result = subprocess.run(["psql", "-XAtqw", "-v", "ON_ERROR_STOP=1", "-d", options], input=QUERY,
                                env=env, text=True, check=True, capture_output=True, timeout=25)
    return validate(json.loads(result.stdout))


def validate(data):
    at, reports = data["at"], data["reports"]
    if type(at) not in (int, float) or not math.isfinite(at) or at <= 0 or not isinstance(reports, dict):
        raise ValueError("Invalid snapshot")
    for key, stamp in reports.items():
        if (not IDENTITY.fullmatch(key) or type(stamp) not in (float, int)
                or not at - WINDOW <= stamp <= at):
            raise ValueError("Invalid receipt")
    return data


def record(message):
    print(message, flush=True)
    if os.environ.get("GITHUB_STEP_SUMMARY"):
        with open(os.environ["GITHUB_STEP_SUMMARY"], "a") as summary:
            print(message + "\n", file=summary)


def before(path, reader):
    data = snapshot(reader)
    reports = data["reports"]
    required = reader["required"]
    if not isinstance(required, list) or not all(IDENTITY.fullmatch(key) for key in required):
        raise ValueError("Invalid prior identities")
    missing = set(required).difference(reports)
    record(f"Production baseline | active = {len(reports)} | prior missing = {len(missing)}")
    if missing or not reports:
        return False
    if path is None:
        return True
    with open(os.open(path, os.O_WRONLY | os.O_CREAT | os.O_EXCL, 0o600), "w") as output:
        json.dump(data, output)
    return True


def after(path, reader):
    baseline = validate(json.loads(path.read_bytes()))
    original = set(baseline["reports"])
    if not original:
        raise ValueError("Empty baseline")
    # Reports during publication cannot satisfy the post-publication window.
    current = snapshot(reader)
    start = current["at"]
    if start < baseline["at"]:
        raise ValueError("Reversed clock")
    for elapsed in (0, 300, 600, WINDOW):
        if elapsed:
            time.sleep(max(0, start + elapsed - current["at"]))
            current = snapshot(reader)
            if current["at"] < start + elapsed:
                raise ValueError("Incomplete comparison")
        reports = current["reports"]
        returned = sum(reports.get(key, 0) > start for key in original)
        record(f"Production +{elapsed // 60} min | before = {len(original)} | active = {len(reports)}"
               f" | returned = {returned} | awaiting = {len(original) - returned}"
               f" | lost = {len(original.difference(reports))} | other = {len(reports.keys() - original)}")
    return returned == len(original)


def references(paths):
    # Offline conversion of the web guard's reviewed production snapshots.
    keys = set()
    for path in paths:
        data = json.loads(path.read_bytes())
        if data["target"] != "production" or not data["reports"]:
            raise ValueError("Expected production snapshot")
        reports = {}
        for key, value in data["reports"].items():
            if not re.fullmatch(r"[0-9]+/[0-9]+", key):
                raise ValueError("Invalid identity")
            reports[hashlib.sha256(key.encode()).hexdigest()] = value
        keys.update(validate(dict(at=data["at"], reports=reports))["reports"])
    return sorted(keys)


def main(args):
    if len(args) >= 3 and args[0] == "references":
        keys = references([Path(src) for src in args[2:]])
        with open(os.open(args[1], os.O_WRONLY | os.O_CREAT | os.O_EXCL, 0o600), "w") as output:
            json.dump(keys, output)
        record(f"Prior production identities = {len(keys)}")
        return True
    if args == ["preflight"]:
        return before(None, json.loads(os.environ.pop("CHECKIN_READER")))
    if args not in (["before"], ["after"]):
        raise ValueError("Invalid command")
    phase = args[0]
    path = Path(os.environ["RUNNER_TEMP"]) / (
        "checkins-" + os.environ["GITHUB_RUN_ID"] + "-" + os.environ["GITHUB_RUN_ATTEMPT"] + ".json")
    try:
        reader = json.loads(os.environ.pop("CHECKIN_READER"))
        return before(path, reader) if phase == "before" else after(path, reader)
    finally:
        if phase == "after":
            path.unlink(missing_ok=True)


if __name__ == "__main__":
    try:
        if not main(sys.argv[1:]):
            sys.exit("Production agents missing. Stop further releases and investigate.")
    except (KeyError, TypeError, ValueError, OSError, subprocess.SubprocessError):
        sys.exit("Cannot establish production check-in continuity. Inspect the reader and baseline.")
