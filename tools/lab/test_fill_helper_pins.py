"""0y4 (R30-1): pins that a fill helper embeds must match that fill's own files.

In zq3-r30 the hpin-pinned helper sh/p10-requests.py still held the SHA256
of zq3-r29's three request templates. hpin and pins.json hash the helper
and the templates separately, so every fill-time check passed, and the
helper first refused in Phase 8, after Rocky had been stopped.

The fixture under testdata/fill-helper-pins-r30/ is that fill's real helper
and its three real templates, byte for byte (FixtureIsTheR30Fill checks
their published hashes). They hold no key, token, signature or address.
Each test builds a fill directory from them in a temp dir: the helper's
fill path D is pointed at it, and session.sh (hpin), pins.json and a
synthetic checked batch plan are written the way the fill's own scripts
write them. `fresh=True` also gives the helper the pins of its templates,
which is what the r30 fill should have looked like.

fill-helper-pins.py is the real tool; the sheet lines are the "0y4 Phase-0
helper pins" block of docs/lab/Run-sheet-passes.md, each run alone in its
own bash. No host is contacted and nothing outside the temp dir is written.
When the private zq3-r30 fill is on the workstation, the tool must also
flag it (read-only); the test is skipped elsewhere.
"""
import hashlib
import json
import os
import shutil
import subprocess
import sys
import tempfile
import unittest
from pathlib import Path

from test_sheet_pass_lines import blocks, read_capped

HERE = Path(__file__).resolve().parent
REPO = HERE.parents[1]
TOOL = HERE / "fill-helper-pins.py"
LINT = HERE / "f3-csh-lint.py"
DOC = REPO / "docs" / "lab" / "Run-sheet-passes.md"
FIXTURE = HERE / "testdata" / "fill-helper-pins-r30"
R30_D = "/home/paul/tmp/claude/hfs-xz3-20261211-r30/zq3-r30-fill"
R30_FILL = Path(R30_D)
HELPER = "sh/p10-requests.py"
TEMPLATES = ("run-inputs/lock-probe-m0.TEMPLATE.json", "run-inputs/lock-probe-m1-T8-refusal.TEMPLATE.json",
             "pod/pod-request.TEMPLATE.json")
# The r30 templates' hashes, as the r30 pins.json and record publish them.
R30_PINS = ("38829c481bc1ef6d9b89a45b73b3f83d8d80ff3c2169cb74c6b7e417cdfc5680",
            "47615d48e8827d5e57ca223bae86fe12a263bfae08793ec38fd57e4652ef86c1",
            "dd876f7ec079d9b421183a4ecfa959900f6eb664ad6388080a0ac48cd20cb90e")
# What the r30 helper held instead: zq3-r29's three template hashes.
R29_PINS = ("0dde5150c200f6381747f5794a5b7cf03e54b4b0d914ba02e95cca8591d02135",
            "7e145157a805f658551d11f9aec2e9e391266bf09ffe910b8b7c0a00a2017a74",
            "636b71963a50451ca627e4571218eba3ce4aa52b1ccfc84b0279bf3de66bff8a")
R30_HELPER_SHA256 = "1af3ab103181c2d700da8448771d0f2b616056a35ac544410abaffa238c4dde8"
PLAN = "controller/batch-plan.SYNTHETIC-shapecheck.json"
BLOCK = "0y4 Phase-0 helper pins"
SECONDS = 60


def sha(path):
    return hashlib.sha256(Path(path).read_bytes()).hexdigest()


def synthetic_plan():
    """The mounts of a checked batch plan, as fill_plan.py's shape check leaves them."""
    mounts = [{"mount_id": 1, "path": "/var/tmp/hfs-zq3-zq3-r30/m0", "session": "s0", "tag": "hfs0"},
              {"mount_id": 2, "path": "/var/tmp/hfs-zq3-zq3-r30/m1", "session": "s1", "tag": "hfs1"}]
    return {"requests": [{"case": case, "mounts": mounts} for case in ("credentials", "sync")]}


class FillCase(unittest.TestCase):
    """A fill directory per test, built from the r30 fixture."""

    def setUp(self):
        self.base = Path(tempfile.mkdtemp(prefix="0y4-pins-"))
        self.addCleanup(shutil.rmtree, self.base, ignore_errors=True)
        self.d = self.base / "fill"

    def make_fill(self, fresh=False):
        shutil.copytree(FIXTURE, self.d)
        helper = self.d / HELPER
        text = helper.read_text()
        assert text.count(R30_D) == 1
        text = text.replace(R30_D, str(self.d))
        if fresh:
            for old, name in zip(R29_PINS, TEMPLATES):
                text = text.replace(old, sha(self.d / name))
        helper.write_text(text)
        (self.d / "controller").mkdir()
        (self.d / PLAN).write_text(json.dumps(synthetic_plan(), indent=1) + "\n")
        self.write_pins()
        return self.d

    def helpers(self):
        return sorted(p for p in (self.d / "sh").iterdir())

    def write_pins(self, extra=()):
        """session.sh's hpin list and pins.json, recomputed from the fill as make-pins.py does."""
        rows = ["%s  $D/sh/%s" % (sha(p), p.name) for p in self.helpers()]
        (self.d / "session.sh").write_text("D=%s\nhpin() {\n    sha256sum -c --quiet <<PINS\n%s\nPINS\n}\n"
                                           % (self.d, "\n".join(rows)))
        pins = {"fill_helpers": {"sh/" + p.name: sha(p) for p in self.helpers()},
                "templates": {name: sha(self.d / name) for name in TEMPLATES if (self.d / name).exists()},
                "extra": list(extra)}
        (self.d / "pins.json").write_text(json.dumps(pins, indent=1) + "\n")

    def tool(self, *args, cwd=None):
        return subprocess.run([sys.executable, "-I", "-B", str(TOOL)] + [str(a) for a in args], cwd=cwd,
                              capture_output=True, text=True, stdin=subprocess.DEVNULL, timeout=SECONDS)

    def edit_helper(self, *pairs):
        """Exact edits to the fill's p10-requests.py, each matching once; hpin and pins.json follow."""
        helper = self.d / HELPER
        text = helper.read_text()
        for old, new in pairs:
            assert text.count(old) == 1, old
            text = text.replace(old, new)
        helper.write_text(text)
        self.write_pins()

    def assert_clean(self, result):
        self.assertEqual(result.returncode, 0, result.stdout + result.stderr)

    def assert_finding(self, result, *texts):
        self.assertEqual(result.returncode, 1, result.stdout + result.stderr)
        for text in texts:
            self.assertIn(text, result.stdout)

    def tree(self):
        """Every file of the fill with its hash, to show a command wrote nothing."""
        return {str(p.relative_to(self.d)): sha(p) for p in sorted(self.d.rglob("*")) if p.is_file()}


class FixtureIsTheR30Fill(unittest.TestCase):
    """The fixture is the published r30 state: the helper hpin pinned, the templates pins.json pinned."""

    def test_hashes(self):
        self.assertEqual(sha(FIXTURE / HELPER), R30_HELPER_SHA256)
        self.assertEqual(tuple(sha(FIXTURE / name) for name in TEMPLATES), R30_PINS)
        text = (FIXTURE / HELPER).read_text()
        for stale in R29_PINS:
            self.assertEqual(text.count(stale), 1)

    def test_no_secret_shaped_text(self):
        for path in FIXTURE.rglob("*"):
            if path.is_file():
                text = path.read_text()
                for word in ("PRIVATE KEY", "token", "password", "10.20.0."):
                    self.assertNotIn(word, text, path)


class R30Reproduced(FillCase):
    """The r30 helper itself, on its own templates: the refusal the operator saw at 13:32:18Z."""

    def run_helper(self):
        out = self.base / "out"
        out.mkdir()
        plan = self.d / PLAN
        result = subprocess.run([sys.executable, "-I", "-B", str(self.d / HELPER), str(plan), sha(plan), "skip",
                                 str(out)], capture_output=True, text=True, timeout=SECONDS)
        return result, sorted(p.name for p in out.iterdir())

    def test_r30_helper_refuses_its_own_templates(self):
        self.make_fill()
        result, written = self.run_helper()
        self.assertNotEqual(result.returncode, 0)
        self.assertIn("pinned input changed: %s/run-inputs/lock-probe-m0.TEMPLATE.json" % self.d, result.stderr)
        self.assertEqual(written, [])

    def test_refreshed_helper_writes_the_requests(self):
        self.make_fill(fresh=True)
        result, written = self.run_helper()
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertEqual(written, ["lock-m0.json", "lock-m1-t8.json"])


class Check(FillCase):
    def test_r30_fill_is_flagged(self):
        """R30-1: three stale pins, each named with its line, its file and both hashes."""
        self.make_fill()
        result = self.tool("check", self.d)
        self.assert_finding(result, *("sh/p10-requests.py:%d: pin %s differs from %s (%s)" % row for row in zip(
            (28, 30, 32), R29_PINS, TEMPLATES, R30_PINS)))
        self.assertIn("3 findings", result.stdout)

    def test_refreshed_fill_is_clean(self):
        self.make_fill(fresh=True)
        result = self.tool("check", self.d)
        self.assert_clean(result)
        self.assertIn("1 helpers, 3 pins, 0 findings", result.stdout)

    def test_pinned_file_missing(self):
        """The r30 order: the helpers were written before derive-templates.py made the templates."""
        self.make_fill(fresh=True)
        (self.d / TEMPLATES[2]).unlink()
        self.assert_finding(self.tool("check", self.d), "pinned file is missing: " + TEMPLATES[2])

    def test_pinned_file_changed_after_the_helper(self):
        self.make_fill(fresh=True)
        with open(self.d / TEMPLATES[0], "a") as stream:
            stream.write("\n")
        self.assert_finding(self.tool("check", self.d), "differs from " + TEMPLATES[0])

    def test_pinned_path_in_another_fill(self):
        """A helper whose fill path still names the earlier fill pins that fill's files."""
        self.make_fill(fresh=True)
        other = self.base / "older-fill"
        shutil.copytree(self.d, other)
        helper = self.d / HELPER
        helper.write_text(helper.read_text().replace('D = "%s"' % self.d, 'D = "%s"' % other))
        self.write_pins()
        self.assert_finding(self.tool("check", self.d), "pinned path is outside the fill: %s/run-inputs" % other)

    def test_digest_without_a_path_must_be_in_pins_json(self):
        """p4-observer.py's DAEMON_SHA256 form: a digest with no local file next to it."""
        self.make_fill(fresh=True)
        digest = "26d1f3a7b1fd1206611b0eb96b17f4d45470e0652ede07db67a886c63a19c5f5"
        (self.d / "sh/p4-observer.py").write_text('STAGED = "/var/tmp/x/bin/daemon"\nDAEMON_SHA256 = "%s"\n' % digest)
        self.write_pins()
        self.assert_finding(self.tool("check", self.d),
                            "sh/p4-observer.py:2: digest %s is not a value of pins.json" % digest)
        self.write_pins(extra=[digest])
        self.assert_clean(self.tool("check", self.d))

    def test_shell_helper_digest(self):
        self.make_fill(fresh=True)
        digest = "ab" * 32
        (self.d / "sh/p4-libs.sh").write_text("# libs\necho %s  /lib/libc.so.7 | sha256 -c\n" % digest)
        self.write_pins()
        self.assert_finding(self.tool("check", self.d), "sh/p4-libs.sh:2: digest %s is not a value" % digest)

    def test_helper_that_does_not_parse(self):
        self.make_fill(fresh=True)
        (self.d / "sh/broken.py").write_text("def (:\n")
        self.write_pins()
        self.assert_finding(self.tool("check", self.d), "sh/broken.py: not parseable as Python")

    def test_helper_missing_from_hpin(self):
        """A helper that hpin does not list would run unpinned."""
        self.make_fill(fresh=True)
        (self.d / "sh/p0-new.sh").write_text("echo new\n")
        self.assert_finding(self.tool("check", self.d), "sh/p0-new.sh: not in session.sh's hpin list")

    def test_hpin_names_a_missing_or_changed_helper(self):
        self.make_fill(fresh=True)
        (self.d / "sh/extra.sh").write_text("echo 1\n")
        self.write_pins()
        (self.d / "sh/extra.sh").write_text("echo 2\n")
        self.assert_finding(self.tool("check", self.d), "sh/extra.sh: hpin's SHA256 differs from the file")
        (self.d / "sh/extra.sh").unlink()
        self.assert_finding(self.tool("check", self.d), "sh/extra.sh: in hpin's list but not in the fill")

    def test_helper_is_a_link(self):
        self.make_fill(fresh=True)
        (self.d / "sh/linked.py").symlink_to(self.d / HELPER)
        self.assert_finding(self.tool("check", self.d), "sh/linked.py: not a regular file")

    def test_no_session_or_pins(self):
        for name in ("session.sh", "pins.json"):
            with self.subTest(name=name):
                shutil.rmtree(self.d, ignore_errors=True)
                self.make_fill(fresh=True)
                (self.d / name).unlink()
                self.assert_finding(self.tool("check", self.d), name)

    def test_sheet_helper_count(self):
        """The fill review's note: the r30 sheet said twenty-four helpers where hpin listed 25."""
        self.make_fill(fresh=True)
        sheet = self.d / "run-sheet.md"
        sheet.write_text("hpin()  { …sha256sum -c of the signer and the twenty-four sh/* helpers… }\n")
        self.assert_finding(self.tool("check", self.d),
                            "run-sheet.md:1: says twenty-four sh/* helpers, the fill has 1")
        sheet.write_text("`hpin` checks the 25 `sh/*` helpers\n")
        self.assert_finding(self.tool("check", self.d), "run-sheet.md:1: says 25 sh/* helpers, the fill has 1")
        for good in ("the one sh/* helpers", "the 1 sh/* helpers", "the 1 `sh/*` helpers", "no count here"):
            sheet.write_text(good + "\n")
            self.assert_clean(self.tool("check", self.d))

    def test_check_writes_nothing(self):
        self.make_fill()
        before = self.tree()
        self.tool("check", self.d)
        self.assertEqual(self.tree(), before)

    def dict_table(self, digests):
        """p10-requests.py's table written as a dict from path to digest."""
        rows = ",\n".join('    D + "/%s": "%s"' % row for row in zip(TEMPLATES, digests))
        (self.d / "sh/p10-dict.py").write_text('D = "%s"\nPINS = {\n%s,\n}\n' % (self.d, rows))
        self.write_pins()

    def test_dict_table_is_path_bound(self):
        """Review round 1: two templates' digests swapped are both still pins.json values."""
        self.make_fill(fresh=True)
        self.dict_table(R30_PINS)
        self.assert_clean(self.tool("check", self.d))
        self.dict_table((R30_PINS[1], R30_PINS[0], R30_PINS[2]))
        self.assert_finding(self.tool("check", self.d),
                            "sh/p10-dict.py:3: pin %s differs from %s (%s)" % (R30_PINS[1], TEMPLATES[0], R30_PINS[0]),
                            "2 findings")

    def test_uppercase_pin(self):
        """The helper compares with hexdigest(), which is lower case: an upper-case pin would refuse in the window."""
        self.make_fill(fresh=True)
        self.edit_helper((R30_PINS[0], R30_PINS[0].upper()))
        self.assert_finding(self.tool("check", self.d), "pin %s differs from %s" % (R30_PINS[0].upper(), TEMPLATES[0]))
        (self.d / "sh/loose.sh").write_text("echo %s\n" % R30_PINS[1].upper())
        self.write_pins()
        self.assert_finding(self.tool("check", self.d), "sh/loose.sh:1: digest %s is not a value" % R30_PINS[1].upper())

    def test_sh_is_a_link(self):
        """A linked sh/ would let check read, and refresh rewrite, helpers outside the fill."""
        self.make_fill()
        outside = self.base / "outside-sh"
        (self.d / "sh").rename(outside)
        (self.d / "sh").symlink_to(outside)
        before = sha(outside / "p10-requests.py")
        for command in ("check", "refresh"):
            with self.subTest(command=command):
                result = self.tool(command, self.d)
                self.assertEqual(result.returncode, 2, result.stdout + result.stderr)
                self.assertIn("sh is not a directory of the fill", result.stderr)
        self.assertEqual(sha(outside / "p10-requests.py"), before)

    def test_usage(self):
        self.make_fill(fresh=True)
        for args in ((), ("check",), ("check", self.d, "x"), ("bogus", self.d), ("check", self.base / "absent")):
            with self.subTest(args=args):
                self.assertEqual(self.tool(*args).returncode, 2)


class Refresh(FillCase):
    def test_refresh_computes_the_pins_from_the_fill(self):
        """What zq3-r29's private refill script did and zq3-r30's left out."""
        self.make_fill()
        result = self.tool("refresh", self.d)
        self.assert_clean(result)
        text = (self.d / HELPER).read_text()
        for old, new in zip(R29_PINS, R30_PINS):
            self.assertNotIn(old, text)
            self.assertEqual(text.count(new), 1)
            self.assertIn("%s -> %s" % (old, new), result.stdout)
        # The helper changed, so hpin and pins.json are stale until the fill recomputes them.
        self.assert_finding(self.tool("check", self.d), "sh/p10-requests.py: hpin's SHA256 differs from the file")
        self.write_pins()
        self.assert_clean(self.tool("check", self.d))
        self.assert_clean(self.tool("requests", self.d, self.d / PLAN))

    def test_refresh_keeps_the_mode_and_is_idempotent(self):
        self.make_fill()
        (self.d / HELPER).chmod(0o600)
        self.assert_clean(self.tool("refresh", self.d))
        self.assertEqual((self.d / HELPER).stat().st_mode & 0o777, 0o600)
        before = self.tree()
        result = self.tool("refresh", self.d)
        self.assert_clean(result)
        self.assertIn("nothing to refresh", result.stdout)
        self.assertEqual(self.tree(), before)

    def test_refresh_refuses_before_the_templates_exist(self):
        """All or nothing: one missing template and no helper is rewritten."""
        self.make_fill()
        (self.d / TEMPLATES[1]).unlink()
        before = self.tree()
        self.assert_finding(self.tool("refresh", self.d), "pinned file is missing: " + TEMPLATES[1])
        self.assertEqual(self.tree(), before)


class RefreshWrites(FillCase):
    """Refusals and write failures of refresh (review round 1); the tool is loaded as a module here."""

    def second_helper(self):
        """Another helper with one stale path-bound pin, so refresh has two files to write."""
        (self.d / "sh/p10-second.py").write_text('PIN = ("%s/%s", "%s")\n' % (self.d, TEMPLATES[0], R29_PINS[0]))
        self.write_pins()

    def test_pin_that_occurs_twice_is_not_rewritten(self):
        """refresh replaces text: a stale digest that the helper also quotes elsewhere is ambiguous."""
        self.make_fill()
        helper = self.d / HELPER
        helper.write_text(helper.read_text() + "# was %s in zq3-r29\n" % R29_PINS[0])
        self.write_pins()
        before = self.tree()
        self.assert_finding(self.tool("refresh", self.d), "cannot be refreshed", "occurs 2 times", "nothing written")
        self.assertEqual(self.tree(), before)

    def test_failed_second_write_restores_the_first(self):
        import contextlib
        import importlib.util
        import io
        from unittest import mock
        self.make_fill()
        self.second_helper()
        before = self.tree()
        spec = importlib.util.spec_from_file_location("fill_helper_pins", TOOL)
        module = importlib.util.module_from_spec(spec)
        spec.loader.exec_module(module)
        real, calls = os.replace, []

        def replace(source, target):
            calls.append(target)
            if len(calls) == 2:
                raise OSError(28, "No space left on device")
            return real(source, target)

        output = io.StringIO()
        with mock.patch.object(module.os, "replace", replace), contextlib.redirect_stdout(output):
            status = module.refresh(str(self.d))
        self.assertEqual(status, 1, output.getvalue())
        self.assertIn("nothing changed", output.getvalue())
        self.assertGreaterEqual(len(calls), 3, "the first helper was not put back")
        self.assertEqual(self.tree(), before)


class Requests(FillCase):
    """The dry run: the helper itself, on the fill's synthetic plan, before the window."""

    def test_r30_fill_refuses(self):
        self.make_fill()
        before = self.tree()
        result = self.tool("requests", self.d, self.d / PLAN)
        self.assert_finding(result, "pinned input changed", "lock-probe-m0.TEMPLATE.json")
        self.assertEqual(self.tree(), before)

    def test_refreshed_fill_writes_all_three(self):
        self.make_fill(fresh=True)
        before = self.tree()
        result = self.tool("requests", self.d, self.d / PLAN)
        self.assert_clean(result)
        report = json.loads(result.stdout)
        self.assertEqual(report["written"], ["lock-m0.json", "lock-m1-t8.json", "pod-request.json"])
        self.assertEqual((report["m0_mount_id"], report["m1_mount_id"]), (1, 2))
        self.assertEqual(self.tree(), before, "the dry run wrote into the fill")
        self.assertFalse(Path(report["scratch"]).exists(), "the scratch directory was left behind")

    def test_plan_with_unfilled_mount_ids(self):
        self.make_fill(fresh=True)
        plan = synthetic_plan()
        plan["requests"][0]["mounts"][0]["mount_id"] = "PHASE8_M0_MOUNT_ID"
        (self.d / PLAN).write_text(json.dumps(plan))
        self.assert_finding(self.tool("requests", self.d, self.d / PLAN), "p10-requests")

    def test_helper_that_writes_too_little(self):
        """A helper that exits 0 without the pod request is not a pass."""
        self.make_fill(fresh=True)
        self.edit_helper(('if manifest != "skip":', "if False:"))
        self.assert_finding(self.tool("requests", self.d, self.d / PLAN), "pod-request.json was not written")

    # The +100 helper (review round 1): the IDs come from PLAN, never from the helper's own report.
    PLUS_100 = {"lock files": ("return dict(template, mount_id=mount_id)", "return dict(template, mount_id=mount_id + 100)"),
                "pod file": ('m0={"mount_id": m0[2], "tag": m0[1]}', 'm0={"mount_id": m0[2] + 100, "tag": m0[1]}'),
                "report": ('"m0_mount_id": m0[2], "m1_mount_id": m1[2]', '"m0_mount_id": m0[2] + 100, "m1_mount_id": m1[2] + 100')}

    def test_helper_that_adds_100_to_every_mount_id(self):
        """Files and report agree with each other and not with the plan (1 and 2): not a pass."""
        self.make_fill(fresh=True)
        self.edit_helper(*self.PLUS_100.values())
        result = self.tool("requests", self.d, self.d / PLAN)
        self.assert_finding(result, "do not carry the plan's mount IDs [1, 2]")
        self.assertNotIn('"pass": true', result.stdout)

    def test_each_wrong_mount_id_alone(self):
        for where, pair in self.PLUS_100.items():
            with self.subTest(where=where):
                shutil.rmtree(self.d, ignore_errors=True)
                self.make_fill(fresh=True)
                self.edit_helper(pair)
                self.assert_finding(self.tool("requests", self.d, self.d / PLAN), "the plan's mount IDs [1, 2]")

    def test_wrong_manifest_digest_in_the_pod_request(self):
        self.make_fill(fresh=True)
        self.edit_helper(("rootfs_manifest_sha256=manifest)", 'rootfs_manifest_sha256="0" * 64)'))
        self.assert_finding(self.tool("requests", self.d, self.d / PLAN), "does not carry the manifest digest")

    def test_unexpected_output(self):
        self.make_fill(fresh=True)
        self.edit_helper(("    print(json.dumps({\"written\"", "    write_new(os.path.join(out, \"extra.json\"), {})\n"
                          "    print(json.dumps({\"written\""))
        self.assert_finding(self.tool("requests", self.d, self.d / PLAN), "unexpected output extra.json")

    def test_helper_writing_a_relative_path_cannot_reach_the_fill(self):
        """The helper runs in the scratch directory, whatever directory the tool was started in."""
        self.make_fill(fresh=True)
        self.edit_helper(("    print(json.dumps({\"written\"", "    open(\"stray.txt\", \"w\").close()\n"
                          "    print(json.dumps({\"written\""))
        before = self.tree()
        result = self.tool("requests", self.d, PLAN, cwd=self.d)
        self.assert_finding(result, "unexpected output stray.txt")
        self.assertEqual(self.tree(), before)

    def test_helper_gets_a_minimal_environment(self):
        self.make_fill(fresh=True)
        self.edit_helper(("    print(json.dumps({\"written\"", "    assert sorted(os.environ) == [\"LC_ALL\", \"PATH\"], sorted(os.environ)\n"
                          "    print(json.dumps({\"written\""))
        self.assert_clean(self.tool("requests", self.d, self.d / PLAN))

    def test_missing_plan_or_helper(self):
        self.make_fill(fresh=True)
        self.assertEqual(self.tool("requests", self.d, self.d / "absent.json").returncode, 2)
        (self.d / HELPER).unlink()
        self.assertEqual(self.tool("requests", self.d, self.d / PLAN).returncode, 2)


SESSION = "D={d}; S={s}; umask 077\nhpin() {{ [[ ${{HPIN_RC:-0}} == 0 ]] || echo 'hpin: a pin differs (stand-in)'; return ${{HPIN_RC:-0}}; }}\n"


class SheetLines(FillCase):
    """The doc's Phase 0 lines, each in its own bash, with $S as the tools snapshot."""

    def lines(self):
        return [ln for ln in blocks(read_capped(DOC))[BLOCK] if not ln.startswith("#")]

    def run_line(self, text, **env):
        (self.base / "session.sh").write_text(SESSION.format(d=self.d, s=REPO))
        inner = "source %s && %s" % (self.base / "session.sh", text)
        result = subprocess.run(["bash", "-c", inner], env=dict(os.environ, **env), capture_output=True, text=True,
                                stdin=subprocess.DEVNULL, timeout=SECONDS)
        return result.stdout + result.stderr

    def test_two_lines_behind_hpin(self):
        check, requests = self.lines()
        self.assertTrue(check.startswith("hpin && python3 -I -B $S/tools/lab/fill-helper-pins.py check $D; echo rc=$?"))
        self.assertTrue(requests.startswith("hpin && python3 -I -B $S/tools/lab/fill-helper-pins.py requests $D "
                                            "$D/controller/batch-plan.SYNTHETIC-shapecheck.json; echo rc=$?"))

    def test_r30_fill_stops_in_phase_0(self):
        self.make_fill()
        for text in self.lines():
            output = self.run_line(text)
            self.assertIn("rc=1", output.splitlines()[-1], output)
            self.assertIn("lock-probe-m0.TEMPLATE.json", output)

    def test_refreshed_fill_passes(self):
        self.make_fill(fresh=True)
        for text in self.lines():
            output = self.run_line(text)
            self.assertEqual(output.splitlines()[-1], "rc=0", output)

    def test_changed_helper_never_runs(self):
        """hpin first: a helper that differs from its pin is not even read."""
        self.make_fill(fresh=True)
        for text in self.lines():
            output = self.run_line(text, HPIN_RC="1")
            self.assertEqual(output.splitlines(), ["hpin: a pin differs (stand-in)", "rc=1"])

    def test_lines_lint_clean(self):
        sample = self.base / "sample.md"
        sample.write_text("```bash\n" + "\n".join(blocks(read_capped(DOC))[BLOCK]) + "\n```\n")
        result = subprocess.run([sys.executable, "-I", "-B", str(LINT), str(sample)], capture_output=True, text=True,
                                timeout=SECONDS)
        self.assertEqual(result.returncode, 0, result.stdout + result.stderr)


@unittest.skipUnless((R30_FILL / HELPER).is_file(), "the private zq3-r30 fill is not on this machine")
class PrivateR30Fill(FillCase):
    """Read-only, on the real fill: the tool finds R30-1 and the helper-count note, and nothing else."""

    def test_real_fill(self):
        result = self.tool("check", R30_FILL)
        self.assert_finding(result, *("pin %s differs from %s (%s)" % row for row in zip(R29_PINS, TEMPLATES, R30_PINS)))
        self.assertIn("says twenty-four sh/* helpers, the fill has 25", result.stdout)
        self.assertIn("25 helpers, 4 pins, 4 findings", result.stdout)


if __name__ == "__main__":
    unittest.main()
