#!/usr/bin/env python3
# SPDX-License-Identifier: GPL-2.0-only
"""Capture an actual production host ROOT result without modifying Go source."""
import argparse
import hashlib
import json
import os
from pathlib import Path
import subprocess
import sys


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--output', type=Path, required=True)
    args = parser.parse_args()
    here = Path(__file__).resolve().parent
    repo = here.parents[4]
    output = args.output.absolute()
    output.mkdir(mode=0o700, exist_ok=False)
    driver = output / 'capture_test.go'
    driver.write_bytes((here / 'capture_test.go.txt').read_bytes())
    overlay = output / 'overlay.json'
    overlay.write_text(json.dumps({'Replace': {
        str(repo / 'internal/guestbridge/vz3_fixture_export_test.go'): str(driver)}}))
    environment = dict(os.environ, GOMAXPROCS='2', GOMEMLIMIT='512MiB',
                       HFS_ROOT_FIXTURE_OUTPUT=str(output / 'host-result.json'))
    # bv4: the least busy CPUs on distinct cores (HFS_HARNESS_CPUS
    # overrides), not the first two, which every harness used to share.
    sys.dont_write_bytecode = True
    sys.path.insert(0, str(here.parent / 'common'))
    from harness_cpus import pin_harness
    pin_harness(output)
    command = ['go', 'test', '-overlay', str(overlay), '-p', '2', '-run',
               '^TestVZ3ExportActualHostROOT$', '-count=1', '-timeout=60s',
               './internal/guestbridge']
    sources = {str(p.relative_to(repo)): hashlib.sha256(p.read_bytes()).hexdigest()
               for p in sorted((repo / 'internal').rglob('*.go'))}
    with (output / 'capture.log').open('wb') as log:
        result = subprocess.run(command, cwd=repo, env=environment,
                                stdout=log, stderr=subprocess.STDOUT, timeout=180)
    receipt = {'argv': command, 'exit': result.returncode, 'source': sources,
               'scope': 'actual production formatter via component fixture; no runtime provider'}
    if result.returncode == 0:
        receipt['fixture_sha256'] = hashlib.sha256((output / 'host-result.json').read_bytes()).hexdigest()
    (output / 'receipt.json').write_text(json.dumps(receipt, indent=2) + '\n')
    raise SystemExit(result.returncode)


if __name__ == '__main__':
    main()
