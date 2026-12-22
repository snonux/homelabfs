"""The chain harness's run-time guard (B7 on main; nfs7_recorded.HARNESS).

Not a window test, so nfs7_fakescan does not read it: it plants a host
answer in $T/harness/ on purpose, past harness_write, which the scan would
rightly report in a window test. It shows that harness_write refuses a value
outside HARNESS or another name, and that harness_read, the fake ssh and
vms.sh's state helper stop loudly on such a value, so no path the scan cannot
see carries an answer into a host command.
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
        rec.harness_write(self.h.t, 'step', rec.HARNESS['W1 apply'])
        (self.h.t / 'recorded.json').write_text('[]')

    def test_write_refuses_a_value_or_name_outside_the_set(self):
        for name, value in (('state', self.answer), ('state', rec.START + ' '), ('label', rec.START)):
            with self.assertRaises(SystemExit) as c:
                rec.harness_write(self.h.t, name, value)
            self.assertIn('nfs7 harness:', str(c.exception))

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

    def test_labels_pass(self):
        self.chain_mode()
        rec.harness_write(self.h.t, 'state', rec.START)
        p = subprocess.run([str(self.h.t / 'bin/ssh'), 'f3', 'true'], env=self.h.env, capture_output=True,
                           text=True, stdin=subprocess.DEVNULL, timeout=60)
        self.assertEqual(p.returncode, 0, p.stderr)


if __name__ == '__main__':
    unittest.main()
