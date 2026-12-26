"""Compare a Linux install with a reviewed release without executing or replacing it."""
import argparse
import hashlib
import json
import os
from pathlib import Path
import platform
import re
import stat
import sys
import time


def regular(path, limit):
    info = path.lstat()
    if not stat.S_ISREG(info.st_mode) or not 0 < info.st_size <= limit:
        raise ValueError
    return path.read_bytes()


def diagnose(directory, compatible, modern, kernel, now, skip_updates):
    if compatible == modern or not all(re.fullmatch('[0-9a-f]{64}', d) for d in (compatible, modern)):
        raise ValueError
    path = directory / 'sysward'
    digest = hashlib.sha256(regular(path, 134217728)).hexdigest()
    if digest not in (compatible, modern):
        return 'Unknown build. Review the release, OS and architecture.'
    cfg = json.loads(regular(directory / 'config.json', 1048576))
    if not isinstance(cfg, dict) or not isinstance(cfg.get('host'), str):
        raise ValueError
    host = cfg['host'].lower()
    if host.endswith(':443'):
        host = host[:-4]
    if host not in ('sysward.com', 'sysward.com.'):
        return 'Outside the automatic hosted upgrade path. Keep the appliance policy.'
    if digest == modern:
        return 'Hosted build installed. The file alone cannot prove a negotiated TLS group.'
    prefix = 'Compatible build installed. '
    if cfg.get('skip_self_update') is True or skip_updates:
        return prefix + 'The current configuration or environment disables updates.'
    if cfg.get('release_url'):
        return prefix + 'The custom update channel excludes automatic promotion.'
    match = re.fullmatch(r'([0-9]+)\.([0-9]+)(?:[.-].*)?', kernel.strip())
    if not match or (int(match[1]), int(match[2])) < (3, 2):
        return prefix + 'The Linux kernel does not qualify for automatic promotion.'
    try:
        attempt = (directory / 'sysward.hosted-attempt').lstat()
    except FileNotFoundError:
        return prefix + 'No retry marker. Review the version check and the last scheduled run.'
    if not stat.S_ISREG(attempt.st_mode):
        raise ValueError
    if 0 <= now - attempt.st_mtime < 21600:
        return prefix + 'The six-hour retry window is active. Review the last update result.'
    return prefix + 'Retry window elapsed. Review the last scheduled run.'


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('compatible_sha256')
    parser.add_argument('hosted_sha256')
    args = parser.parse_args()
    if platform.system() != 'Linux':
        sys.exit('Use the diagnostic on the Linux agent host.')
    try:
        message = diagnose(Path('/opt/sysward/bin'), args.compatible_sha256, args.hosted_sha256,
                           platform.release(), time.time(), os.getenv('SKIP_UPDATES') == 'true')
    except (OSError, ValueError, RecursionError):
        sys.exit('Cannot classify this installation. Review the local files and release digests.')
    print(message)
    if message.startswith('Unknown build.'):
        sys.exit(1)


if __name__ == '__main__':
    main()
