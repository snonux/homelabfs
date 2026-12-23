"""The chain harness's run-time guard (task p65; nfs7_recorded.HARNESS).

Not a window test, so nfs7_fakescan does not read it: it plants a host
answer in the harness directory on purpose, past harness_write, which the
scan would rightly report in a window test (test_nfs7_fixtures.SCAN_EXCEPTION).
It shows that harness_write refuses a value outside the file's set or
another name, and that harness_read, the fake ssh and vms.sh's state helper
stop loudly on such a value. The limit: this holds for readers that use
harness_read; a fake that hides the path when it writes and when it reads
has no run-time check. In the chain, vms.sh's stop also takes only
fx.snapshot_after_stop's stopped snapshot.
"""
import subprocess
import unittest

import nfs7_fixtures as fx
import nfs7_recorded as rec
import test_nfs7_window as W

LOUD = 'not a label of nfs7_recorded.HARNESS'


class Guard(unittest.TestCase):
    def setUp(self):
        self.h = W.Hosts(self.addCleanup)
        self.answer = fx.kernel()   # a recorded host answer: never a label
        self.assertNotIn(self.answer, rec.HARNESS)

    def plant(self, name):
        """The answer written past harness_write (what the scan forbids)."""
        p = rec._harness_file(self.h.t, name)
        p.parent.mkdir(exist_ok=True)
        p.write_text(self.answer)

    def chain_mode(self):
        rec.harness_write(self.h.t, 'start', rec.START)
        rec.harness_write(self.h.t, 'step', rec.HARNESS['W2 apply'])   # W2 stops Rocky (STATE_CHANGES)
        (self.h.t / 'recorded.json').write_text('[]')

    def test_write_refuses_a_value_or_name_outside_the_set(self):
        for name, value in (('state', self.answer), ('state', rec.START + ' '), ('label', rec.START)):
            with self.assertRaises(SystemExit) as c:
                rec.harness_write(self.h.t, name, value)
            self.assertIn('nfs7 harness:', str(c.exception))

    def test_each_file_takes_only_its_own_set(self):
        """p65 review, non-blocking 3: start only START, state no step label,
        step no state; and the set cannot grow at run time."""
        later = rec.STATE_LABELS[0]
        for name, value in (('start', later), ('state', 'W1 apply'), ('step', later), ('step', rec.START)):
            with self.assertRaises(SystemExit) as c:
                rec.harness_write(self.h.t, name, value)
            self.assertIn('for %s' % name, str(c.exception))
        for name, value in (('start', rec.START), ('state', later), ('step', 'W1 apply')):
            rec.harness_write(self.h.t, name, value)
            self.assertEqual(rec.harness_read(self.h.t, name), value)
        with self.assertRaises(TypeError):
            rec.HARNESS[self.answer] = self.answer
        with self.assertRaises(TypeError):
            rec.HARNESS_SETS['step'] = frozenset((self.answer,))

    def test_read_refuses_a_planted_answer(self):
        self.plant('state')
        with self.assertRaises(SystemExit) as c:
            rec.harness_read(self.h.t, 'state')
        self.assertIn(LOUD, str(c.exception))

    def test_fake_ssh_stops_loudly(self):
        self.chain_mode()
        self.plant('state')
        p = subprocess.run([str(self.h.t / 'bin/ssh'), 'f3', 'true'], env=self.h.env, capture_output=True,
                           text=True, stdin=subprocess.DEVNULL, timeout=60)
        self.assertNotEqual(p.returncode, 0)
        self.assertIn(LOUD, p.stderr)
        self.assertNotIn(self.answer, p.stdout)

    def test_fake_vms_stops_loudly(self):
        self.chain_mode()
        self.plant('state')
        p = subprocess.run([str(self.h.lab / 'vms.sh'), '--approved-action', 'stop-rocky'], env=self.h.env,
                           capture_output=True, text=True, stdin=subprocess.DEVNULL, timeout=60)
        self.assertNotEqual(p.returncode, 0)
        self.assertIn(LOUD, p.stderr)

    def vms_stop(self):
        return subprocess.run([str(self.h.lab / 'vms.sh'), '--approved-action', 'stop-rocky'], env=self.h.env,
                              capture_output=True, text=True, stdin=subprocess.DEVNULL, timeout=120)

    def test_vms_stop_takes_only_the_assumed_helpers_snapshot(self):
        """p65: in the chain, the stopped snapshot a stop copies into place is
        fx.snapshot_after_stop(snap-running), the one ASSUMED helper; any
        other content (here Hosts' phase-B snapshot) stops vms.sh loudly."""
        self.chain_mode()
        rec.harness_write(self.h.t, 'state', rec.START)
        running = (self.h.t / 'snap-running').read_text()
        self.assertNotEqual((self.h.t / 'snap-stopped').read_text(), fx.snapshot_after_stop(running))
        p = self.vms_stop()
        self.assertNotEqual(p.returncode, 0)
        self.assertIn('snap-stopped is not fx.snapshot_after_stop(snap-running)', p.stderr)
        (self.h.t / 'snap-stopped').write_text(fx.snapshot_after_stop(running))
        rec.harness_write(self.h.t, 'state', rec.START)
        p = self.vms_stop()
        self.assertEqual(p.returncode, 0, p.stderr)
        self.assertEqual((self.h.t / 'snap').read_text(), fx.snapshot_after_stop(running))

    def test_a_state_outside_the_set_stops_loudly(self):
        """A state no STATE_CHANGES names (W1 stopping Rocky) is a KeyError,
        never a new free-text label."""
        self.chain_mode()
        rec.harness_write(self.h.t, 'step', rec.HARNESS['W1 apply'])
        rec.harness_write(self.h.t, 'state', rec.START)
        p = self.vms_stop()
        self.assertNotEqual(p.returncode, 0)
        self.assertIn("KeyError: 'in W1 apply, from vms.sh stop-rocky on'", p.stderr)
        self.assertEqual(rec.harness_read(self.h.t, 'state'), rec.START)

    def test_labels_pass(self):
        self.chain_mode()
        rec.harness_write(self.h.t, 'state', rec.START)
        p = subprocess.run([str(self.h.t / 'bin/ssh'), 'f3', 'true'], env=self.h.env, capture_output=True,
                           text=True, stdin=subprocess.DEVNULL, timeout=60)
        self.assertEqual(p.returncode, 0, p.stderr)


if __name__ == '__main__':
    unittest.main()
