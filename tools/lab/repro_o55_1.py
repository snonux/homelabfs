"""Reviewer's reproductions for o55 (review branch only, dropped at merge). They print and assert nothing."""
import os
import shutil
import signal
import subprocess
import time
import unittest

import test_power_cut as pc
from test_fence_window import write

setUpModule, tearDownModule = pc.setUpModule, pc.tearDownModule
R2 = 'power-cut-20270102-r2'


class Told(pc.Lab):
    """Rocky is down; is the operator told?"""
    def down(self):
        self.to_window()
        p = subprocess.Popen([str(pc.WINDOW), 'window', '--run', pc.RUN, '--evidence', str(self.t / 'e'), '--only-cuts', '--apply'],
                             env=self.env, text=True, stdout=subprocess.PIPE, stderr=subprocess.STDOUT, start_new_session=True)
        end = time.time() + 90
        while not (self.t / 'e/cut-01/acks.log').exists() and time.time() < end:
            time.sleep(0.05)
        os.killpg(p.pid, signal.SIGKILL)
        p.communicate(timeout=60)
        self.vm('stop', 'hfs-test0')
        self.assertEqual(self.pid('rocky'), '')

    def slip(self, title):
        r = self.drive('finish', '--apply', run=R2, evidence='e2')
        print('\n### %s; rocky up: %s; rc %s\n%s' % (title, bool(self.pid('rocky')), r.returncode, r.stdout), flush=True)

    def test_gone_and_torn(self):
        self.down()
        self.slip('folder there')
        shutil.move(self.t / 'e', self.t / 'root/e')
        print('noted:', self.read('.hfs-power-cut-owes'))
        self.slip('folder gone, as after a branch switch')
        print('plan of r2: rc', self.plan(run=R2, evidence='e2').returncode)
        r = self.drive('facts', run=R2, evidence='e2')
        print('facts of r2: rc', r.returncode, 'OWES' in r.stdout, r.stdout[-200:])
        shutil.move(self.t / 'root/e', self.t / 'e')
        write(self.t / 'e/state', '')
        self.slip('state empty')
        r = self.drive('finish', '--apply')
        print('its own finish with an empty state: rc', r.returncode, r.stdout[-300:])

    def test_finish_after_the_kill(self):
        self.down()
        r = self.drive('finish', '--apply')
        print('\n### finish after SIGKILL: rc', r.returncode, bool(self.pid('rocky')), r.stdout[-200:], flush=True)


class Cut(pc.Lab):
    def test_the_answer_of_the_cut_is_lost(self):
        """The guest lost its power, but the ssh call says 1."""
        self.to_window()
        text = (self.t / 'f3/vm').read_text()
        write(self.t / 'f3/vm', text + 'exit 1\n')
        r = self.drive('window', '--only-cuts', '--last', '2', '--apply')
        print('\n### lost answer: rc', r.returncode, r.stdout[-900:])
        print(sorted(p.name for p in (self.t / 'e/cut-01').iterdir()), 'verdict there:', (self.t / 'e/verdict.txt').exists())
        j = subprocess.run([str(pc.WINDOW), 'judge', str(self.t / 'e')], env=dict(os.environ), text=True, stdout=subprocess.PIPE)
        print('judge:', j.returncode, j.stdout[-700:], flush=True)

    def test_replication_busy_at_the_end(self):
        self.down_repl()

    def down_repl(self):
        self.to_window()
        text = (self.t / 'f3/vm').read_text()
        write(self.t / 'f3/vm', text + 'touch "$T/busy"\n')
        ssh = (self.t / 'bin/ssh').read_text()
        write(self.t / 'bin/ssh', ssh.replace('#!/bin/sh\n', '#!/bin/sh\ncase "$*" in *"zrepl status"*) [ ! -e "$T/busy" ] || { echo replicating; exit 0; } ;; esac\n', 1))
        r = self.drive('window', '--only-cuts', '--last', '1', '--apply')
        print('\n### replication busy after the first cut: rc', r.returncode, 'rocky up:', bool(self.pid('rocky')), r.stdout[-900:], flush=True)


if __name__ == '__main__':
    unittest.main()
