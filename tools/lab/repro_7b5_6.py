"""Reviewer's reproductions, round 3 (kept on the review branch, dropped at merge).

They print what happened and assert nothing: read "rocky up".
"""
import os
import signal
import time
import unittest

import repro_7b5_2 as r2
from test_fence_window import write


class Dry(r2.Base):
    def test_finish_without_apply_while_rocky_is_down(self):
        self.owed()
        r = self.drive('finish')
        self.show('finish WITHOUT --apply, Rocky down', (r.returncode, r.stdout))

    def test_log_after_a_kill_right_after_the_stop(self):
        """2.4's dry run, then the driver is killed just after Rocky's stop; the operator does 5.1's tail."""
        self.to_window()
        print('dry run of the window: rc', self.drive('window').returncode)
        write(self.t / 'f3/sleep', '#!/bin/sh\nexec /usr/bin/sleep 0.5\n')
        p = self.bg('window', '--apply')
        self.until(lambda: 'result rocky-stopped' in self.read('e/journal'), p)
        os.killpg(p.pid, signal.SIGKILL)
        p.wait()
        print('\n### tail -n 20 driver.log after the kill; rocky up: %s\n%s' % (bool(self.pid('rocky')), '\n'.join(self.log().splitlines()[-20:])), flush=True)


class Last(r2.Base):
    """A signal while the last check before the stop runs: is Rocky still asked to stop?"""
    def one(self, sig, group):
        self.to_window()
        self.head('case "$*" in *"rocky.lan bash -s") [ -e "$T/e/before-stop/f3.txt" ] && sleep 2 ;; esac\n')
        p = self.bg('window', '--apply')
        self.until((self.t / 'e/before-stop/rocky.txt').exists, p)
        time.sleep(0.3)
        (os.killpg if group else os.kill)(p.pid, sig)
        out = p.communicate(timeout=120)[0]
        self.show('%s to %s in the last check' % (sig.name, 'the group' if group else 'the driver alone'), (p.returncode, out[-700:]))

    def test_int_group(self): self.one(signal.SIGINT, True)
    def test_term_group(self): self.one(signal.SIGTERM, True)
    def test_int_alone(self): self.one(signal.SIGINT, False)
    def test_term_alone(self): self.one(signal.SIGTERM, False)


class Small(r2.Base):
    def test_two_single_failures_in_stop_guest(self):
        """Rocky and guest down. guests-down fails once, the read works, the read before stop-lab fails once."""
        self.owed()
        self.head('case "$*" in *"-- guests-down"*) [ -e "$T/g1" ] || { : >"$T/g1"; exit 255; } ;;\n'
                  '*" f3 doas -n /bin/sh -s") if [ -e "$T/g1" ]; then if [ -e "$T/g2" ]; then [ -e "$T/g3" ] || { : >"$T/g3"; exit 255; }; else : >"$T/g2"; fi; fi ;; esac\n')
        r = self.drive('finish', '--apply')
        self.show('two single failures, no guest anywhere', (r.returncode, r.stdout))

    def test_records_lost_in_a_power_cut(self):
        """The workstation loses power before "window started" reached its disk."""
        self.owed()
        write(self.t / 'e/state', ''.join(l + '\n' for l in self.read('e/state').splitlines() if ' window ' not in l))
        (self.t / 'e/journal').unlink()
        r = self.drive('finish', '--apply')
        self.show('state and journal lines lost', (r.returncode, r.stdout))

    def test_changed_checkout(self):
        self.owed()
        plan = self.read('e/plan.sha256sums').splitlines()
        plan[0] = '0' * 64 + plan[0][64:]
        write(self.t / 'e/plan.sha256sums', '\n'.join(plan) + '\n')
        r = self.drive('finish', '--apply')
        self.show('a tool changed since the plan', (r.returncode, r.stdout))

    def test_uninstall_reviewed_without_apply(self):
        self.to_window()
        write(self.t / 'swap', '4')
        self.drive('window', '--apply')
        r = self.drive('uninstall', '--reviewed')
        self.show('uninstall --reviewed as in 5.1', (r.returncode, r.stdout))
        print('helper still there:', self.root.exists())


class Rss(r2.Base):
    """The RSS leaves out most of the guest's memory: 200 MiB instead of about 2 GiB."""
    def test_facts(self):
        self.ok(self.drive('plan', '--bin', str(self.t / 'hfs-fence')))
        write(self.t / 'rss', str(200 * 1024))
        r = self.drive('facts')
        self.show('RSS of 200 MiB', (r.returncode, r.stdout))


if __name__ == '__main__':
    unittest.main()
