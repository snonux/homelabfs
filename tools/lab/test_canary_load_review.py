"""Independent review of tasks 3m5 and yk5 (REVIEW-canary-load.md, branch canary-review-load):
attacks on the rehearsal, the verdict and the ledger. No host is contacted: every `ssh` here
is a file of the test. A finding that is open is an expected failure; when it is cured, the
decorator goes and the test stays.

    python3 -B -m unittest discover -s tools/lab -p 'test_canary_load_review.py' -v
"""
from pathlib import Path
import os
import shutil
import subprocess
import tempfile
import unittest

HERE = Path(__file__).resolve().parent
# canary-rehearse.sh's own make_work and environment; only the plant, which wants a built program, is left out.
STEP = r'''
. "$LAB_DIR/canary-rehearse.sh"
helper() { return 0; }
REPO=$T/repo HOSTS=$T/no-hosts-file BIN=$T/no-program W=$1
make_work
PATH=$T/real:$PATH
(cd "$W/checkout" && environment && exec bash -uo pipefail -c 'timeout 60 ssh f3 true; ssh root@rocky.lan true')
'''


class NeverTheRealSsh(unittest.TestCase):
    """B1. In a step of the rehearsal `ssh` must be the one that knows only the two VMs, or nothing may
    run. The word `ssh` is looked up on PATH, and a PATH entry that cannot be used is passed over in
    silence: then the user's own ssh is next, and it knows the real f3 and rocky.lan."""

    def setUp(self):
        self.t = Path(tempfile.mkdtemp(prefix='canary-load-review-', dir='/var/tmp'))
        self.addCleanup(shutil.rmtree, self.t, True)
        for d in ('real', 'repo/tools/lab', 'repo/docs/lab/results'):
            (self.t / d).mkdir(parents=True)
        shutil.copy(HERE / 'canary_rehearse.py', self.t / 'repo/tools/lab')
        real = self.t / 'real/ssh'
        real.write_text('#!/bin/sh\necho "THE REAL SSH: $*"\n')
        real.chmod(0o755)

    def step(self, work, text=STEP, **env):
        p = subprocess.run(['bash', '-c', text, 'step', str(self.t / work)], capture_output=True, text=True, timeout=120, stdin=subprocess.DEVNULL,
                           env=dict(os.environ, T=str(self.t), LAB_DIR=str(HERE), **env))
        return p.stdout + p.stderr

    def assertOnlyTheVms(self, out):
        self.assertNotIn('THE REAL SSH', out)
        self.assertIn('REFUSED', out)

    def test_a_plain_directory(self):
        self.assertOnlyTheVms(self.step('work'))

    @unittest.expectedFailure
    def test_a_colon_in_the_name_of_the_work_directory(self):
        self.assertOnlyTheVms(self.step('run-23:10'))

    @unittest.expectedFailure
    def test_a_file_system_without_programs(self):
        """noexec: the kernel and bash say of each file there what they say of one without the x."""
        self.assertOnlyTheVms(self.step('work', STEP.replace('make_work\n', 'make_work\nchmod 644 "$W/bin/ssh"\n')))

    @unittest.expectedFailure
    def test_a_startup_file_of_the_user(self):
        """BASH_ENV is read by each bash that runs a script, after the rehearsal has set PATH."""
        f = self.t / 'bashenv'
        f.write_text('PATH=%s/real:$PATH\n' % self.t)
        self.assertOnlyTheVms(self.step('work', BASH_ENV=str(f)))


if __name__ == '__main__':
    unittest.main()
