"""The review's look at the cure of D11 (task sk5), at 514ce53a. No NFS, no host.

    python3 -B -m unittest discover -s tools/lab -p 'test_canary_review6.py' -v
"""
from pathlib import Path
import importlib.util
import unittest

HERE = Path(__file__).resolve().parent
_spec = importlib.util.spec_from_file_location('canary_review4', HERE / 'test_canary_review4.py')
fourth = importlib.util.module_from_spec(_spec)
_spec.loader.exec_module(fourth)


class TornTwice(fourth.Rig):
    def test_the_disk_is_full_in_a_round_and_again_in_the_next_start(self):
        """The mark that ends a torn line may be torn itself. The volume is whole: never a fail."""
        self.good(4)
        state, size = self.keep(), self.log.stat().st_size
        self.paced(1)
        room, wrong = self.log.stat().st_size - size, []
        ends = [i for i, b in enumerate(self.log.read_bytes()[size:]) if b == 10]  # all but the line break is there
        for at in sorted(set(range(0, room, 37)) | set(ends)):
            for again in (0, 1, 2, 3, 4, 30):
                self.again(state)
                for full in (at, again):
                    with self.disk(full):
                        self.paced(1)
                self.paced(1)
                v = self.check()
                if v['verdict'] == 'fail':
                    wrong.append((at, again, v['failures'][0]))
        self.assertGreater(len(ends), 4)
        self.assertEqual(wrong, [])


if __name__ == '__main__':
    unittest.main()
