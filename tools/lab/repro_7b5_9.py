"""Reviewer's reproductions, round 5, part 2 (kept on the review branch, dropped at merge)."""
import subprocess
import unittest

import repro_7b5_8 as r8
from test_fence_window import write


class More(r8.Two):
    def git(self, *args):
        r = subprocess.run(['git', '-c', 'user.name=x', '-c', 'user.email=x@example.invalid', '-c', 'commit.gpgsign=false', *args],
                           cwd=self.t, text=True, stdout=subprocess.PIPE, stderr=subprocess.STDOUT)
        self.assertEqual(r.returncode, 0, r.stdout)

    def test_evidence_committed_then_another_branch(self):
        """Section 8: commit the evidence whatever the result. Then the branch of the next run is checked out."""
        self.git('init', '-q', '-b', 'main')
        self.git('commit', '-q', '--allow-empty', '-m', 'main')
        self.git('switch', '-q', '-c', 'evidence-r1')
        self.git('add', 'e')
        self.git('commit', '-q', '-m', 'evidence of r1')
        self.look('before the switch')
        self.git('switch', '-q', 'main')
        print('folder there:', (self.t / 'e').exists(), '; lock:', self.read('.hfs-fence.lock').strip()[-60:])
        self.look('after the switch, another finished run in the folder')
        (self.t / 'old').rename(self.t / 'root/old')
        self.look('after the switch, no other run')

    def test_state_older_than_the_journal(self):
        self.assertIn('intent rocky-stopped', self.read('e/journal'))
        write(self.t / 'e/state', '1 facts passed\n2 install passed\n')
        self.look('state without the window, journal with the stop')
        r = self.drive('finish', '--apply')
        print('finish: rc', r.returncode, r.stdout)


if __name__ == '__main__':
    unittest.main()
