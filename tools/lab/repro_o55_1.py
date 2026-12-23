"""Reviewer's reproductions for o55, round 2 (review branch only, dropped at merge). They print and assert nothing."""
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
        self.slip('folder gone, as after a branch switch')
        print('plan of r2: rc', self.plan(run=R2, evidence='e2').returncode)
        r = self.drive('facts', run=R2, evidence='e2')
        print('facts of r2: rc', r.returncode, 'OWES' in r.stdout, r.stdout[-300:])
        shutil.move(self.t / 'root/e', self.t / 'e')
        write(self.t / 'e/state', '')
        self.slip('state empty')
        r = self.drive('finish', '--apply')
        print('its own finish with an empty state: rc', r.returncode, bool(self.pid('rocky')), r.stdout[-300:])

    def test_finish_with_a_lock_that_cannot_be_written(self):
        """7b5's Z1 through this driver, after the merge of 93c22b47."""
        self.down()
        write(self.t / 'bin/sync', '#!/bin/sh\ncase "$*" in *hfs-fence.lock*) exit 1 ;; esac\nexec /usr/bin/sync "$@"\n')
        r = self.drive('finish', '--apply')
        print('\n### finish, the lock cannot be written: rc', r.returncode, 'rocky up:', bool(self.pid('rocky')), r.stdout[-500:], flush=True)


class Cut(pc.Lab):
    def one(self, title):
        r = self.drive('window', '--only-cuts', '--last', '1', '--apply')
        print('\n### %s: rc %s; guest %r rocky up %s\n%s' % (title, r.returncode, self.pid('hfs-test0'), bool(self.pid('rocky')), r.stdout[-1500:]), flush=True)
        print('calls:', self.calls(), flush=True)

    def test_the_guest_lives_and_f3_is_silent(self):
        """The cut did not happen and every later look at the guests fails, for a while."""
        self.to_window()
        text = (self.t / 'f3/vm').read_text()
        write(self.t / 'f3/vm', text.replace('kill -KILL', 'touch "$T/silent"\nexit 1\nkill -KILL'))
        ssh = (self.t / 'bin/ssh').read_text()
        write(self.t / 'bin/ssh', ssh.replace('#!/bin/sh\n', '#!/bin/sh\ncase "$*" in *guests-down*) if [ -e "$T/silent" ]; then echo x >> "$T/n"; [ "$(wc -l < "$T/n")" -gt 4 ] || exit 255; fi ;; esac\n', 1))
        self.env['HFS_POWERCUT_GONE'] = '3'
        self.one('no cut, no answer about the guests')

    def test_only_vm_list_says_stopped(self):
        """vm-bhyve says Stopped, but the process is still there."""
        self.to_window()
        text = (self.t / 'f3/vm').read_text()
        write(self.t / 'f3/vm', text.replace('[ "$1" = poweroff ]', '''if [ "$1" = list ] && [ -e "$T/lie" ]; then "$T/f3real/vm" list | sed '/^hfs-test0 /s/ [^ ]*Running.*/ Stopped/'; exit; fi
[ "$1" = poweroff ]''').replace('kill -KILL', 'touch "$T/lie"\nexit 0\nkill -KILL'))
        self.env['HFS_POWERCUT_GONE'] = '3'
        self.env['HFS_FENCE_RETRY'] = '5'
        self.one('vm list says Stopped, bhyve lives')

    def test_one_lost_look_at_the_space(self):
        self.to_window()
        ssh = (self.t / 'bin/ssh').read_text()
        write(self.t / 'bin/ssh', ssh.replace('#!/bin/sh\n', '#!/bin/sh\ncase "$*" in *"-- space"*) [ -e "$T/sp" ] || { : > "$T/sp"; exit 255; } ;; esac\n', 1))
        self.one('one lost look at the space')


if __name__ == '__main__':
    unittest.main()
