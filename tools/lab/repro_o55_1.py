"""Reviewer's reproductions for o55, round 3 (review branch only, dropped at merge). They print and assert nothing."""
import unittest

import test_power_cut as pc
from test_fence_window import write

setUpModule, tearDownModule = pc.setUpModule, pc.tearDownModule


class Refused(pc.Lab):
    def test_refused_start_and_a_cut_that_hits_nothing(self):
        """Round 2: the start is refused, the cut is asked for, the guest lives on."""
        self.to_window()
        write(self.t / 'tool', pc.TOOL.replace('case $1 in\n', '''case "$1 $*" in
"write "*r02.json) "$T/real-tool" "$@" | sed -u 's/^[NP] start.*/N start index.db: checksum mismatch/'; exit ;;
esac
case $1 in
''', 1))
        text = (self.t / 'f3/vm').read_text()
        write(self.t / 'f3/vm', text.replace('kill -KILL', '[ ! -e "$T/once" ] || exit 1\ntouch "$T/once"\nkill -KILL', 1))
        self.env['HFS_POWERCUT_GONE'] = '3'
        r = self.drive('window', '--only-cuts', '--last', '3', '--apply')
        e = self.t / 'e'
        print('\nrc', r.returncode, 'rocky up', bool(self.pid('rocky')), '\n' + r.stdout[-2500:])
        for d in ('cut-01', 'cut-02'):
            print(d, sorted(p.name for p in (e / d).iterdir()))
        print('acks.log of cut-02:', [l for l in (e / 'cut-02/acks.log').read_text().splitlines() if ' start' in l])
        print('left.json of cut-01:', (e / 'cut-01/left.json').read_text() if (e / 'cut-01/left.json').exists() else None)


class Short(pc.Lab):
    def test_short_and_only_cuts(self):
        self.to_window()
        r = self.drive('window', '--short', '--only-cuts', '--last', '1')
        print('\nboth options, dry run:', [l for l in r.stdout.splitlines() if '== case' in l])
        r = self.drive('window', '--short', '--last', '1', '--apply')
        print('short: rc', r.returncode, [l for l in r.stdout.splitlines() if 'RESULT' in l], (self.t / 'e/state').read_text())
        print((self.t / 'e/verdict.txt').read_text()[-600:])


if __name__ == '__main__':
    unittest.main()
