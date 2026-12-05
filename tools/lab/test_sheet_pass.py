"""lq4: sheet-pass.py on its own: every KIND, the pass files and the once markers.

Workstation only; nothing here contacts a host. Run with:
    python3 -B -m unittest discover -s tools/lab -p 'test_sheet_pass*.py' -v
"""
import json
import os
import subprocess
import sys
import tempfile
import time
import unittest
import uuid
from pathlib import Path

HERE = Path(__file__).resolve().parent
TOOL = HERE / "sheet-pass.py"
KLD = "Id Refs Address                Size Name\n 1   92 0xffffffff80200000  2351f30 kernel\n"
VMS = ("NAME       DATASTORE  LOADER     CPU  MEMORY  VNC             AUTO     STATE\n"
       "iom1       default    uefi       2    2G      -               No       Stopped\n"
       "rocky      default    uefi       4    12G     127.0.0.1:5900  Yes [1]  Running (54016)\n"
       "Device          1K-blocks     Used    Avail Capacity\n"
       "/dev/ada0p3       2097152        0  2097152     0%\n")
STOCK = "/boot/vmlinuz-5.14.0-741.28.1.el9_9.x86_64"
SAVED = "id-5.14.0-741.28.1.el9_9.x86_64"
CHECK = (json.dumps({"step": "check", "expect": "stock", "ok": True, "problems": [],
                     "state": {"default_kernel": STOCK, "next_entry": "", "saved_entry": SAVED}}, indent=1) +
         "\nsaved_entry=%s\nnext_entry=\n" % SAVED)
SELECT = {"step": "select", "state": {"default_kernel": STOCK, "next_entry": "id-6.1.190-hfs-xz3", "saved_entry": SAVED}}


class Tool(unittest.TestCase):
    def setUp(self):
        self.temp = tempfile.TemporaryDirectory(prefix="lq4-pass-")
        self.addCleanup(self.temp.cleanup)
        self.e = Path(self.temp.name) / "evidence"
        self.e.mkdir()
        self.attempt()

    def attempt(self):
        self.put("p1-attempt.json", {"attempt": str(uuid.uuid4()), "started_ns": time.time_ns() - 10 ** 9})

    def put(self, name, value):
        path = self.e / name
        path.write_text(value if isinstance(value, str) else json.dumps(value) + "\n")
        return str(path)

    def tool(self, *args):
        result = subprocess.run([sys.executable, "-I", "-B", str(TOOL), *args], capture_output=True, text=True,
                                timeout=20, stdin=subprocess.DEVNULL)
        return result.returncode, result.stdout + result.stderr

    def holds(self, kind, *args):
        rc, out = self.tool("check", str(self.e), kind, *args)
        self.assertEqual(rc, 0, out)

    def refuses(self, kind, *args, why=""):
        rc, out = self.tool("check", str(self.e), kind, *args)
        self.assertEqual(rc, 2, out)
        self.assertTrue(out.startswith("sheet-pass: refused: "), out)
        self.assertIn(why, out)

    def test_lines(self):
        self.holds("lines", self.put("a", "absent\n"), "absent")
        for text in ("", "absent", "absent\n\n", "absent \n", "present\n"):
            self.refuses("lines", self.put("a", text), "absent")

    def test_same(self):
        self.holds("same", self.put("a", "x\n"), self.put("b", "x\n"))
        self.refuses("same", self.put("a", "x\n"), self.put("b", "y\n"))
        self.refuses("same", self.put("a", ""), self.put("b", ""), why="empty")

    def test_same_json(self):
        self.holds("same-json", self.put("a", '{"a": 1, "b": 2}'), self.put("b", '{"b":2,"a":1}\n'))
        self.refuses("same-json", self.put("a", '{"a": 1}'), self.put("b", '{"a": 2}'))
        self.refuses("same-json", self.put("a", '{"a": 1, "a": 1}'), self.put("b", '{"a": 1}'), why="duplicate")
        self.refuses("same-json", self.put("a", "[]"), self.put("b", "[]"), why="object")

    def test_fields(self):
        path = self.put("f", {"pass": True, "exit": 0, "error": None, "state": {"s": "x"}})
        self.holds("fields", path, "pass=true", "exit=0", "error=null", 'state.s="x"')
        for pair in ("pass=1", "exit=false", "exit=0.0", "error=0", 'state.s="y"', "missing=true", "pass"):
            self.refuses("fields", path, pair)
        self.refuses("fields", self.put("f", '{"pass": true} {"pass": true}'), "pass=true")
        self.refuses("fields", self.put("f", '{"pass": NaN}'), "pass=true")
        self.refuses("fields", self.put("f", '{"pass": true, "pass": true}'), "pass=true", why="duplicate")

    def test_rc(self):
        self.holds("rc", self.put("r", "0\n"))
        for text in ("", "1\n", "0", "00\n", "0\n0\n"):
            self.refuses("rc", self.put("r", text))

    def test_vms(self):
        self.holds("vms", self.put("v", VMS), "54016")
        for old, new in (("Stopped", "Running (7)"), ("Running (54016)", "Running (1)"), ("     0  2097152", "  4096  2097152"),
                         ("Device", "Devise"), ("rocky ", "rockz ")):
            self.refuses("vms", self.put("v", VMS.replace(old, new)), "54016")
        self.refuses("vms", self.put("v", VMS + VMS.splitlines(True)[0]), "54016")
        self.refuses("vms", self.put("v", ""), "54016")
        self.refuses("vms", self.put("v", VMS), "x")

    def test_swap_table_needs_a_device(self):
        """zq3-r29 fill review 1: a failed `swapon -a` after `swapoff -a` leaves f3
        with no swap device, and `swapinfo -k` prints only its header. That is
        not "swap unused": vms and idle refuse a table without a device row."""
        header_only = VMS.split("/dev/ada0p3")[0]
        self.refuses("vms", self.put("v", header_only), "54016", why="no swap device")
        vm = VMS.split("Device")[0].replace("Running (54016)", "Stopped")
        mount = "fdescfs\t\t\t/dev/fd\t\t\tfdescfs\trw\t\t0 0\n"
        self.refuses("idle", self.put("i", "Device" + header_only.split("Device")[1] + vm + "no-vmm\n" + mount),
                     why="no swap device")
        two = VMS + "/dev/ada1p3       1048576        0  1048576     0%\n"
        self.holds("vms", self.put("v", two), "54016")

    def test_stopped_and_idle(self):
        vm = VMS.split("Device")[0].replace("Running (54016)", "Stopped")
        swap = "Device" + VMS.split("Device")[1]
        self.holds("stopped", self.put("s", vm + "no-rocky-process\nno-vmm\nre0 lo0\n"))
        self.refuses("stopped", self.put("s", vm + "no-vmm\nre0 lo0\n"))
        self.refuses("stopped", self.put("s", vm.replace("No       Stopped", "No       Running (3)") +
                                          "no-rocky-process\nno-vmm\nre0 lo0\n"))
        mount = "fdescfs\t\t\t/dev/fd\t\t\tfdescfs\trw\t\t0 0\n"
        self.holds("idle", self.put("i", swap + vm + "no-vmm\n" + mount))
        for text in (swap + vm + mount, swap + vm + "no-vmm\n", swap + vm + "no-vmm\n" + mount + mount,
                     swap.replace("     0  2097152", "    10  2097152") + vm + "no-vmm\n" + mount):
            self.refuses("idle", self.put("i", text))

    def test_modules(self):
        self.holds("no-modules", self.put("k", KLD + " 3 1 0xff 3390 zfs.ko\n"), "fusefs.ko", "fdescfs.ko")
        self.refuses("no-modules", self.put("k", KLD + "45 1 0xff 3390 fusefs.ko\n"), "fusefs.ko", why="still loaded")
        self.refuses("no-modules", self.put("k", ""), "fusefs.ko")
        self.refuses("no-modules", self.put("k", KLD.splitlines(True)[0]), "fusefs.ko", why="no kernel")
        lstart = "Sun Nov 29 15:29:10 2026"
        self.holds("rocky-pin", self.put("p", lstart + "\nrocky\n" + KLD), lstart)
        for text in ("rocky\n" + KLD, lstart + "\nrocky\nother\n" + KLD, lstart + "\nrocky\n" + KLD + "9 1 0x 1 fdescfs.ko\n"):
            self.refuses("rocky-pin", self.put("p", text), lstart)

    def test_gotest(self):
        good = "=== RUN   TestX\n--- PASS: TestX (0.02s)\nPASS\n"
        self.holds("gotest", self.put("g", good), "TestX")
        for text in (good.replace("PASS:", "SKIP:"), good * 2, good[:-1], good.replace("0.02", "0.2"), ""):
            self.refuses("gotest", self.put("g", text), "TestX")
        self.refuses("gotest", self.put("g", good), "TestY")

    def test_select(self):
        args = [self.put("sel", SELECT), self.put("ins", {"step": "install", "entry_id": "id-6.1.190-hfs-xz3"}),
                self.put("chk", CHECK), STOCK]
        self.holds("select", *args)
        for state in ({"next_entry": "other"}, {"next_entry": ""}, {"default_kernel": "/boot/x"}, {"saved_entry": "x"}):
            self.put("sel", dict(SELECT, state=dict(SELECT["state"], **state)))
            self.refuses("select", *args)
        self.put("sel", SELECT)
        for check in (CHECK.replace('"ok": true', '"ok": false'), CHECK.replace("saved_entry=" + SAVED, "saved_entry=x"),
                      CHECK.split("\n{")[0][:20], ""):
            self.put("chk", check)
            self.refuses("select", *args)
        self.put("chk", CHECK)
        for select in ("", {"error": "Refused"}, dict(SELECT, step="check")):
            self.put("sel", select)
            self.refuses("select", *args)

    def test_drain(self):
        names = [str(self.e / n) for n in ("est", "before", "reclaim", "after")]
        self.put("est", {"drain_recommended": False})
        self.holds("drain", *names)
        self.put("before", "x\n")
        self.refuses("drain", *names, why="exists")
        self.put("est", {"drain_recommended": True})
        self.refuses("drain", *names)
        self.put("reclaim", "debug.uma_reclaim: 0 -> 0\n")
        self.put("after", "y\n")
        self.holds("drain", *names)
        self.put("reclaim", "sysctl: unknown oid\n")
        self.refuses("drain", *names)
        self.put("est", {"drain_recommended": "true"})
        self.refuses("drain", *names, why="bool")

    def test_files_must_be_regular_capped_and_of_this_attempt(self):
        target = self.put("t", "absent\n")
        os.symlink(target, self.e / "link")
        self.refuses("lines", str(self.e / "link"), "absent", why="cannot be opened")
        os.mkfifo(self.e / "fifo")
        self.refuses("lines", str(self.e / "fifo"), "absent", why="not a regular file")
        self.refuses("lines", self.put("big", "x" * (1 << 20) + "\n"), "x", why="1 MiB")
        self.refuses("lines", "relative", "absent", why="absolute")
        old = self.put("old", "absent\n")
        os.utime(old, ns=(time.time_ns() - 60 * 10 ** 9,) * 2)
        self.refuses("lines", old, "absent", why="this attempt")
        os.utime(old, ns=(time.time_ns() + 600 * 10 ** 9,) * 2)
        self.refuses("lines", old, "absent", why="this attempt")
        outside = Path(self.temp.name) / "fill-file"
        outside.write_text("absent\n")
        os.utime(outside, ns=(1, 1))
        self.holds("lines", str(outside), "absent")    # outside E: pinned by its hash only
        self.refuses("nope", target)
        self.refuses("lines", target)

    def test_grant_need_and_drop(self):
        path = self.put("a", "absent\n")
        self.assertEqual(self.tool("grant", str(self.e), "p2-absent", "lines", path, "absent")[0], 0)
        self.assertEqual(self.tool("need", str(self.e), "p2-absent")[0], 0)
        self.put("a", "absent \n")
        rc, out = self.tool("need", str(self.e), "p2-absent")
        self.assertEqual(rc, 2, out)
        # a refused grant leaves no pass, not even the old one
        self.put("a", "absent\n")
        self.assertEqual(self.tool("grant", str(self.e), "p2-absent", "lines", path, "absent")[0], 0)
        self.put("a", "")
        self.assertEqual(self.tool("grant", str(self.e), "p2-absent", "lines", path, "absent")[0], 2)
        self.assertFalse((self.e / "pass-p2-absent.json").exists())
        self.put("a", "absent\n")
        self.assertEqual(self.tool("grant", str(self.e), "p2-absent", "lines", path, "absent")[0], 0)
        self.assertEqual(self.tool("drop", str(self.e), "p2-absent", "never-granted")[0], 0)
        self.assertEqual(self.tool("need", str(self.e), "p2-absent")[0], 2)

    def test_need_compares_the_bytes_not_only_the_kind(self):
        """Reformatted JSON still holds every field, but its bytes differ from the grant's: refused."""
        path = self.put("f", '{"pass": true, "exit": 0}\n')
        self.assertEqual(self.tool("grant", str(self.e), "p4-x", "fields", path, "pass=true", "exit=0")[0], 0)
        self.assertEqual(self.tool("need", str(self.e), "p4-x")[0], 0)
        self.put("f", '{\n "exit": 0,\n "pass": true\n}\n')
        self.holds("fields", path, "pass=true", "exit=0")
        rc, out = self.tool("need", str(self.e), "p4-x")
        self.assertEqual(rc, 2, out)
        self.assertIn("its files changed", out)

    def test_pass_belongs_to_its_attempt(self):
        path = self.put("a", "absent\n")
        self.assertEqual(self.tool("grant", str(self.e), "p2-absent", "lines", path, "absent")[0], 0)
        self.attempt()
        rc, out = self.tool("need", str(self.e), "p2-absent")
        self.assertEqual(rc, 2)
        self.assertIn("another attempt", out)
        (self.e / "p1-attempt.json").unlink()
        self.assertEqual(self.tool("need", str(self.e), "p2-absent")[0], 2)
        self.assertEqual(self.tool("grant", str(self.e), "p2-absent", "lines", path, "absent")[0], 2)

    def test_forged_or_damaged_pass(self):
        path = self.put("a", "absent\n")
        self.assertEqual(self.tool("grant", str(self.e), "p2-absent", "lines", path, "absent")[0], 0)
        good = json.loads((self.e / "pass-p2-absent.json").read_text())
        for change in ({"kind": "same"}, {"args": [path, "present"]}, {"sha256": {}}, {"granted_ns": 1},
                       {"granted_ns": time.time_ns() + 10 ** 12}, {"name": "other"}, {"extra": 1}):
            with self.subTest(change=change):
                (self.e / "pass-p2-absent.json").write_text(json.dumps(dict(good, **change)))
                self.assertEqual(self.tool("need", str(self.e), "p2-absent")[0], 2)
        for bad in ("../x", "A", "", "x" * 65):
            self.assertEqual(self.tool("need", str(self.e), bad)[0], 2)

    def test_once(self):
        self.assertEqual(self.tool("once", str(self.e), "select")[0], 0)
        rc, out = self.tool("once", str(self.e), "select")
        self.assertEqual(rc, 2)
        self.assertIn("in this run", out)
        self.attempt()
        self.assertEqual(self.tool("once", str(self.e), "select")[0], 2)    # a new attempt does not reset it
        self.assertEqual(self.tool("once-attempt", str(self.e), "drain")[0], 0)
        self.assertEqual(self.tool("once-attempt", str(self.e), "drain")[0], 2)
        self.attempt()
        self.assertEqual(self.tool("once-attempt", str(self.e), "drain")[0], 0)

    def test_usage(self):
        for args in ((), ("grant",), ("grant", str(self.e), "x"), ("need", "relative", "x"), ("bogus", str(self.e), "x"),
                     ("once", str(self.e), "a", "b")):
            self.assertEqual(self.tool(*args)[0], 2, args)


if __name__ == "__main__":
    unittest.main()
