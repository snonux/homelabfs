"""Reviewer's reproductions, round 6 (review branch only): the lock that does not
reach the disk, before and after Rocky's start. They print and assert nothing."""
import unittest

import repro_7b5_8 as r8
from test_fence_window import write


class LockDisk(r8.Two):
    def show(self, title, r):
        print('\n### %s: rc %s; rocky up: %s\n%s\nlock: %r' % (
            title, r.returncode, bool(self.pid('rocky')), r.stdout[-420:], self.read('.hfs-fence.lock')), flush=True)

    def test_before(self):
        write(self.t / 'bin/sync', '#!/bin/sh\ncase "$*" in *hfs-fence.lock*) exit 1 ;; esac\nexec /usr/bin/sync "$@"\n')
        self.show('sync of the lock fails', self.drive('finish', '--apply'))
        self.show('owed then', self.other(r8.OLD, 'old', 'owed'))

    def test_only_at_the_end(self):
        write(self.t / 'bin/sync', '#!/bin/sh\ncase "$*" in *hfs-fence.lock*) [ -e "$T/once" ] && exit 1; : >"$T/once" ;; esac\nexec /usr/bin/sync "$@"\n')
        self.show('sync fails only at the end', self.drive('finish', '--apply'))


if __name__ == '__main__':
    unittest.main()
