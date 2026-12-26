"""Independent review of the guest-gate objects window after task 8m5.

An empty O_EXCL file now takes four operations. The window is computed from
that count; a daemon that still spends five must fall outside it.
"""
from pathlib import Path
import sys
import unittest

HERE = Path(__file__).resolve().parent
sys.path.insert(0, str(HERE))
import guestgate_eval as ev  # noqa: E402


class ReviewAstraGuestGateWindow(unittest.TestCase):
    def test_one_excl_file_is_four_operations(self):
        self.assertEqual(ev.FILE_OPERATIONS, (
            'create', 'setattr of the client', 'pin', 'release'))
        self.assertEqual(len(ev.FILE_OPERATIONS), 4)

    def test_objects_window_is_3584_plus_minus_one_percent(self):
        files = ev.OPERATIONS * 7 // 8 // 4
        spare = files // 100
        self.assertEqual(files, 3584)
        self.assertEqual(ev.FILL_WINDOWS['objects'], (files - spare, files + spare))
        self.assertEqual(ev.fill_windows()['objects'], (3549, 3619))

    def test_old_2867_is_outside_the_new_window(self):
        lo, hi = ev.FILL_WINDOWS['objects']
        self.assertFalse(lo <= 2867 <= hi)
        self.assertTrue(lo <= 3584 <= hi)


if __name__ == '__main__':
    unittest.main()
