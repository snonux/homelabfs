"""Reviewer's reproduction, round 2: f3 has 12.5 GiB available with Rocky and 12.9 GiB without (never committed)."""
import unittest

import repro_7b5_2 as r2
from test_fence_window import write

PATCH = '''    if rd('mem'):
        want = {'vm.stats.vm.v_free_count': 3276800 if pid_of('rocky') else 3381657, 'vm.stats.vm.v_inactive_count': 0}
        rows = fx.section(s, 'sysctl')
        cmin = next(l.split()[1] for l in rows if 'arcstats.c_min' in l)
        want['kstat.zfs.misc.arcstats.size'] = cmin
        rows[:] = ['%s: %s' % (l.split(':')[0], want.get(l.split(':')[0], l.split()[-1])) for l in rows]
    return s
def spawn'''


class Memory(r2.Base):
    def test_projection(self):
        f3 = (self.t / 'f3/.f3').read_text()
        self.assertIn('    return s\ndef spawn', f3)
        write(self.t / 'f3/.f3', f3.replace('    return s\ndef spawn', PATCH))
        write(self.t / 'mem', '1')
        self.to_window()
        self.env['HFS_FENCE_LIMIT'] = '0'
        r = self.drive('window', '--apply')
        self.show('13 GiB rule', (r.returncode, r.stdout))


if __name__ == '__main__':
    unittest.main()
