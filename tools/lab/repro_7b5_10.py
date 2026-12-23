"""Reviewer's reproductions, close by hand at 5a0e8696 (review branch only, dropped at merge)."""
import shutil
import unittest

import repro_7b5_8 as r8
from test_fence_window import write

WHY = ('finish', '--close-by-hand', 'new kernel', '--apply')


class Close(r8.Two):
    def setUp(self):
        super().setUp()
        self.vm('start', 'rocky')

    def close(self, title, *args):
        r = self.drive(*(args or WHY))
        print('\n### %s: rc %s; rocky up: %s\n%s' % (title, r.returncode, bool(self.pid('rocky')), r.stdout[-600:]), flush=True)

    def test_a_stop_that_is_still_to_come(self):
        """Rocky was asked a moment ago, the driver and its call died, Rocky has not reacted yet."""
        write(self.t / 'e/journal', '')
        self.journal('intent rocky-stopped', ago=5)
        self.env['HFS_FENCE_SETTLE'] = '240'
        self.close('close 5 s after the stop request')
        self.vm('stop', 'rocky')  # the late stop
        self.look('after the late stop')
        self.close('finish then', 'finish', '--apply')

    def test_before_any_finish(self):
        print('state:', self.read('e/state'))
        self.close('close, though finish never ran')

    def test_the_binary_is_gone(self):
        """Another workstation, or $HOME/hfs-RUN was cleaned: neither finish nor close."""
        plan = self.read('e/plan.sha256sums').splitlines()[-1].split()[1].replace('~', str(self.t), 1)
        shutil.move(plan, self.t / 'root/hfs-fence')
        self.close('close without hfs-fence')

    def test_the_sheet_text_as_it_is(self):
        self.close('REASON not replaced', 'finish', '--close-by-hand', 'REASON', '--apply')

    def test_a_forgotten_reason(self):
        self.close('no reason', 'finish', '--close-by-hand', '--apply')

    def test_w1_again(self):
        self.vm('stop', 'rocky')
        shutil.move(self.t / 'e', self.t / 'root/e')
        self.look('W1: the folder that the lock names is gone')


if __name__ == '__main__':
    unittest.main()
