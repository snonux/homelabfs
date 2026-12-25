"""Offline tests of canary-dataset.sh (task qk5, CN2 of the canary plan).

The tool runs for real, fed on stdin as over ssh, with its ROOT= line at a
temporary tree and zfs, zpool, jls, fstat, chmod, rmdir and date on PATH from
the ASSUMED model canary_zfsmodel.py. Covered: the dry runs, create, verify
and destroy, every refusal, foreign properties, a cut before and after every
changing command with a second call, and that destroy names one dataset and
uses no option; what the review asked for (hangs, zrepl forms, the journal's
folder); canary-quota-client.py against a fake server. Nothing here
contacts a host. About 2.5 minutes. Run with:

    python3 -B -m unittest discover -s tools/lab -p 'test_canary_*.py' -v
"""
from pathlib import Path
import hashlib
import json
import os
import re
import shutil
import socket
import struct
import subprocess
import sys
import tempfile
import threading
import time
import unittest

HERE = Path(__file__).resolve().parent
TOOL = 'canary-dataset.sh'
VM = 'canary-dataset-vm.sh'
RUN = 'canary-20261224-r1'
PARENT = 'zroot/hfs-canary'
DS = PARENT + '/' + RUN
GIB = 1 << 30
P = 'org.homelabfs:canary'
MODEL = (HERE / 'canary_zfsmodel.py').read_text()
CHANGES = re.compile(r'^(zfs (create|destroy)|chmod|rmdir)\b')


class Rig(unittest.TestCase):
    """A temporary root, the model on PATH and a runner for the tool."""

    def setUp(self):
        self.tmp = Path(tempfile.mkdtemp(prefix='canary-'))
        self.addCleanup(shutil.rmtree, self.tmp, True)
        self.root, self.fake, self.bin = self.tmp / 'root', self.tmp / 'fake', self.tmp / 'bin'
        for d in (self.root / 'var/tmp', self.fake, self.bin):
            d.mkdir(parents=True)
        for name in ('zfs', 'zpool', 'jls', 'fstat', 'mount', 'pgrep', 'chmod', 'rmdir', 'date'):
            (self.bin / name).write_text('#!%s -SE\n' % sys.executable + MODEL)  # -SE: a quicker start
            (self.bin / name).chmod(0o755)
        self.text = (HERE / TOOL).read_text().replace('\nROOT=\n', '\nROOT=%s\n' % self.root, 1)
        self.assertIn('ROOT=%s' % self.root, self.text)
        self.mnt = self.root / ('var/tmp/hfs-nfs7-' + RUN)
        self.keep = self.root / ('var/tmp/hfs-nfs7-keep/' + RUN)
        self.put({'pools': {'zroot': {'size': 100 * GIB, 'free': 60 * GIB, 'health': 'ONLINE'}}, 'guid': 1000,
                  'snaps': [], 'marks': [], 'ds': {'zroot': self.plain()}})

    @staticmethod
    def plain(**props):
        return {'props': props, 'type': 'filesystem', 'guid': '7', 'mounted': False}

    def state(self):
        return json.loads((self.fake / 'zfs.json').read_text())

    def put(self, state):
        (self.fake / 'zfs.json').write_text(json.dumps(state))

    def edit(self, fn):
        s = self.state()
        fn(s)
        self.put(s)

    def set(self, name, prop, value):
        self.edit(lambda s: s['ds'][name]['props'].__setitem__(prop, value))

    def run_tool(self, *args, run=RUN):
        calls = self.fake / 'calls'
        calls.unlink(missing_ok=True)
        p = subprocess.run(['sh', '-s', '--', args[0], '--run', run, *args[1:]], input=self.text, text=True,
                           capture_output=True, timeout=60,
                           env={'PATH': '%s:/usr/bin:/bin' % self.bin, 'FAKE': str(self.fake), 'LC_ALL': 'C'})
        p.calls = calls.read_text().splitlines() if calls.exists() else []
        self.assertNotIn('model:', p.stderr, 'the tool used a form of a command that the model does not know')
        return p

    def ok(self, *args):
        p = self.run_tool(*args)
        self.assertEqual(p.returncode, 0, p.stdout + p.stderr)
        return p

    def refused(self, why, *args, rc=2, **kw):
        """The call ends with RC, says WHY, and changed nothing."""
        before = self.world()
        p = self.run_tool(*args, **kw)
        self.assertEqual(p.returncode, rc, p.stdout + p.stderr)
        self.assertRegex(p.stderr, why)
        self.assertFalse([c for c in p.calls if CHANGES.search(c)], p.calls)
        self.assertEqual(self.world(), before)
        return p

    def world(self):
        """The datasets and every file but the journal."""
        files = sorted((str(f.relative_to(self.root)), f.stat().st_mode) for f in self.root.rglob('*')
                       if 'hfs-nfs7-keep' not in f.parts)
        return self.state()['ds'], files

    def journal(self):
        f = self.keep / 'dataset.journal'
        return f.read_text() if f.exists() else ''

    def made(self):
        self.ok('create', '--apply')

    def gone(self):
        self.ok('destroy', '--dataset', DS, '--apply')
        self.ok('destroy', '--dataset', PARENT, '--apply')


class Create(Rig):
    def test_dry_runs_change_nothing_and_show_every_command(self):
        before = self.world()
        p = self.ok('create')
        self.assertEqual((self.world(), self.journal(), p.calls), (before, '', []))
        self.assertIn('DRY RUN: nothing is changed', p.stdout)
        self.assertEqual(p.stdout.splitlines()[-1], 'RESULT DRY RUN create: nothing was done')
        self.assertNotIn('PASS', p.stdout)
        shown = [line for line in p.stdout.splitlines() if line.startswith('+ ')]
        self.assertEqual(len(shown), 3, shown)
        self.assertRegex(shown[0], r'^\+ zfs create -o canmount=off -o mountpoint=none .* %s$' % PARENT)
        self.assertRegex(shown[1], r'^\+ zfs create -o quota=4294967296 -o mountpoint=%s -o canmount=on -o readonly=off '
                         r'-o sync=standard -o com.sun:auto-snapshot=false .* %s$' % (self.mnt, DS))
        self.assertEqual(shown[2], '+ chmod 0700 %s' % self.mnt)
        self.made()
        before, lines = self.world(), self.journal()
        p = self.ok('destroy', '--dataset', DS)
        self.assertEqual((self.world(), self.journal(), p.calls), (before, lines, []))
        self.assertEqual([line for line in p.stdout.splitlines() if line.startswith('+ ')],
                         ['+ zfs destroy ' + DS, '+ rmdir %s' % self.mnt])
        self.assertEqual(p.stdout.splitlines()[-1], 'RESULT DRY RUN destroy: nothing was done')
        self.assertEqual(self.ok('create').calls, [])
        self.assertEqual(self.run_tool('verify', '--apply').returncode, 2)

    def test_create_makes_the_dataset_and_verify_passes(self):
        p = self.ok('create', '--apply')
        self.assertEqual(p.stdout.splitlines()[-1], 'PASS create %s at %s' % (DS, self.mnt))
        ds = self.state()['ds']
        mark = ds[DS]['props'][P + '-mark']
        self.assertRegex(mark, r'^[0-9a-f]{32}$')
        self.assertEqual(ds[DS]['props'], {
            'quota': str(4 * GIB), 'mountpoint': str(self.mnt), 'canmount': 'on', 'readonly': 'off', 'sync': 'standard',
            'com.sun:auto-snapshot': 'false', P + '-run': RUN, P + '-mark': mark})
        self.assertNotIn('reservation', ' '.join(p.calls), 'no reservation: the plan gives the canary none')
        self.assertEqual(ds[PARENT]['props'], {'canmount': 'off', 'mountpoint': 'none', P + '-run': RUN, P + '-mark': mark})
        self.assertFalse(ds[PARENT]['mounted'])
        self.assertEqual(self.mnt.stat().st_mode & 0o7777, 0o700)
        self.assertEqual(self.keep.stat().st_mode & 0o777, 0o700)
        lines = [line.split(' ', 1)[1] for line in self.journal().splitlines()]
        self.assertEqual(lines, ['intent create dataset=%s quota=%d mark=%s' % (DS, 4 * GIB, mark),
                                 'made parent guid=' + ds[PARENT]['guid'], 'made dataset guid=' + ds[DS]['guid'],
                                 'result create rc=0'])
        self.assertEqual(self.ok('verify').stdout.strip(), 'PASS verify %s: quota %d, mounted at %s' % (DS, 4 * GIB, self.mnt))
        before = self.world()
        again = self.ok('create', '--apply')
        self.assertEqual((again.calls, self.world()), ([], before))

    def test_an_existing_parent_is_used_and_never_taken(self):
        self.edit(lambda s: s['ds'].__setitem__(PARENT, self.plain(mountpoint='none', canmount='off')))
        self.made()
        self.assertEqual(self.state()['ds'][PARENT], self.plain(mountpoint='none', canmount='off'))
        self.assertNotIn('made parent', self.journal())
        self.refused('was not made by this run', 'destroy', '--dataset', PARENT, '--apply')
        self.ok('destroy', '--dataset', DS, '--apply')
        self.assertEqual(sorted(self.state()['ds']), ['zroot', PARENT])

    def test_a_smaller_quota_is_kept_for_the_run(self):
        self.ok('create', '--quota', str(64 << 20), '--apply')
        self.assertEqual(self.state()['ds'][DS]['props']['quota'], str(64 << 20))
        self.assertIn('quota %d,' % (64 << 20), self.ok('verify').stdout)
        self.refused('begun with quota', 'create', '--quota', str(128 << 20), '--apply')

    def test_usage_refuses_every_other_name_and_option(self):
        for args, run in ((('create',), 'nfs7-20261224-r1'), (('create',), 'canary-20261224-r1/x'), (('create',), '*'),
                          (('create', '--pool', 'zdata'), RUN), (('create', '--pool', 'zroot/bhyve'), RUN),
                          (('create', '--quota', '4g'), RUN), (('create', '--quota', '08'), RUN),
                          (('create', '--dataset', DS), RUN), (('destroy', '-r', '--dataset', DS), RUN),
                          (('destroy', '--dataset', DS, '-f'), RUN), (('destroy', '--dataset', DS, PARENT), RUN),
                          (('status',), RUN), (('create', '--recursive'), RUN)):
            with self.subTest(args=args, run=run):
                p = self.run_tool(*args, run=run)
                self.assertEqual((p.returncode, p.calls), (2, []), p.stdout + p.stderr)
        for quota in (str((16 << 20) - 1), str(4 * GIB + 1)):
            self.refused('is not between', 'create', '--quota', quota, '--apply')

    def test_a_test_pool_takes_its_own_name(self):
        self.edit(lambda s: (s['pools'].__setitem__('hfsctx1', {'size': GIB, 'free': GIB, 'health': 'ONLINE'}),
                             s['ds'].__setitem__('hfsctx1', self.plain())))
        self.ok('create', '--pool', 'hfsctx1', '--quota', str(64 << 20), '--apply')
        self.assertIn('hfsctx1/hfs-canary/' + RUN, self.state()['ds'])
        self.refused('is absent', 'verify', rc=1)
        self.edit(lambda s: s['ds'].__setitem__(PARENT, self.plain()) or s['ds'].__setitem__(DS, self.plain()))
        self.refused('journal is for another dataset', 'verify')
        self.refused('journal is for another dataset', 'destroy', '--dataset', DS, '--apply')


class Refusals(Rig):
    def foreign(self, **props):
        self.edit(lambda s: (s['ds'].__setitem__(PARENT, self.plain()),
                             s['ds'].__setitem__(DS, dict(self.plain(**props), mounted=True))))

    def test_a_dataset_that_the_run_did_not_make(self):
        self.foreign(quota=str(4 * GIB), mountpoint=str(self.mnt))
        for args in (('create', '--apply'), ('verify',), ('destroy', '--dataset', DS, '--apply')):
            with self.subTest(args=args):
                self.refused("journal names no create: not made by this run", *args)

    def test_the_mark_the_run_and_the_guid_are_all_checked(self):
        self.made()
        good = self.state()
        mark = good['ds'][DS]['props'][P + '-mark']
        cases = {
            'another mark': (lambda s: s['ds'][DS]['props'].__setitem__(P + '-mark', 'f' * 32), "does not carry this run's mark"),
            # the parent carries the same mark: a child that only inherits it is not the run's
            'an inherited mark': (lambda s: s['ds'][DS]['props'].pop(P + '-mark'), "does not carry this run's mark"),
            'another run': (lambda s: s['ds'][DS]['props'].__setitem__(P + '-run', 'canary-20261224-r2'), 'does not name run'),
            'an inherited run': (lambda s: s['ds'][DS]['props'].pop(P + '-run'), 'does not name run'),
            'another guid': (lambda s: s['ds'][DS].__setitem__('guid', '4242'), 'another guid'),
        }
        self.assertEqual(good['ds'][PARENT]['props'][P + '-mark'], mark)
        for name, (change, why) in cases.items():
            self.put(good)
            self.edit(change)
            for args in (('create', '--apply'), ('verify',), ('destroy', '--dataset', DS, '--apply')):
                with self.subTest(name=name, args=args):
                    self.refused(why, *args)

    def test_a_lost_journal_makes_nothing_the_runs(self):
        self.made()
        shutil.rmtree(self.keep)
        self.refused('not made by this run', 'destroy', '--dataset', DS, '--apply')
        self.refused('not made by this run', 'destroy', '--dataset', PARENT, '--apply')

    def test_a_run_of_another_name_cannot_take_the_dataset(self):
        self.made()
        before = self.world()
        other = 'canary-20261224-r2'
        p = self.run_tool('destroy', '--dataset', DS, '--apply', run=other)
        self.assertEqual((p.returncode, p.calls, self.world()), (2, [], before), p.stderr)
        self.assertIn('destroy takes --dataset %s/%s' % (PARENT, other), p.stderr)

    def test_destroy_takes_one_dataset_named_in_full(self):
        self.made()
        for name in ('zroot', 'zroot/bhyve', DS + '@s', DS + '/child', PARENT + '/*', PARENT + '/', '-r', DS + ' ' + PARENT, ''):
            with self.subTest(name=name):
                p = self.refused('destroy takes --dataset|Usage', 'destroy', '--dataset', name, '--apply')
                self.assertNotIn('+ ', p.stdout)
        self.refused('destroy takes --dataset', 'destroy', '--apply')

    def zrepl(self, text):
        f = self.root / 'usr/local/etc/zrepl/zrepl.yml'
        f.parent.mkdir(parents=True, exist_ok=True)
        f.write_text(text)

    JOB = 'jobs:\n  - name: lab\n    type: push\n    filesystems:\n%s    snapshotting:\n      type: periodic\n'

    def test_a_zrepl_job_that_covers_the_dataset(self):
        covering = {
            'the pool and below': '      "zroot<": true\n',
            'everything': '      "<": true\n',
            'the parent and below': '      "zroot/bhyve/homelabfs-lab<": true\n      "%s<": true\n' % PARENT,
            'the dataset itself': '      "%s": true\n' % DS,
            'no quotes': '      zroot<: true\n',
            'an exclusion of something else': '      "zroot<": true\n      "zroot/bhyve<": false\n',
            'an exclusion that is less exact': '      "zroot<": false\n      "%s<": true\n' % PARENT,
            'an exclusion of the parent alone': '      "zroot<": true\n      "%s": false\n' % PARENT,
        }
        for name, entries in covering.items():
            with self.subTest(name=name):
                self.zrepl(self.JOB % entries)
                self.refused('a zrepl job selects the dataset', 'create', '--apply')
        # a second job's exclusion does not undo the first job's selection
        self.zrepl(self.JOB % '      "zroot<": true\n' + '  - name: other\n    filesystems:\n      "%s<": false\n' % PARENT)
        self.refused('a zrepl job selects the dataset', 'create', '--apply')
        for name, text in {'inline': 'jobs:\n  - name: x\n    filesystems: {"zroot<": true}\n',
                           'empty': 'jobs:\n  - name: x\n    filesystems:\n    type: push\n',
                           'a list': 'jobs:\n  - name: x\n    filesystems:\n      - zroot\n'}.items():
            with self.subTest(name=name):
                self.zrepl(text)
                self.refused('cannot be read with certainty', 'create', '--apply')

    def test_a_zrepl_job_that_does_not_cover_it(self):
        for name, entries in {
                'the lab only': '      "zroot/bhyve/homelabfs-lab<": true\n',
                'excluded': '      "zroot<": true # all\n      "%s<": false\n' % PARENT,
                'a name that only begins the same': '      "%s-old<": true\n      "zroot/hfs": true\n' % PARENT,
                'the pool alone': '      "zroot": true\n'}.items():
            with self.subTest(name=name):
                self.zrepl(self.JOB % entries)
                self.assertEqual(self.ok('create').calls, [])
        self.zrepl(self.JOB % '      "zroot/bhyve/homelabfs-lab<": true\n')
        self.made()
        self.ok('verify')
        self.zrepl(self.JOB % '      "zroot<": true\n')
        self.refused('a zrepl job selects the dataset', 'verify', rc=1)

    def test_other_snapshot_tools(self):
        sanoid, periodic = self.root / 'usr/local/etc/sanoid/sanoid.conf', self.root / 'etc/periodic.conf'
        for f in (sanoid, periodic):
            f.parent.mkdir(parents=True)
        sanoid.write_text('[zroot/bhyve]\nuse_template = production\n[template_production]\nhourly = 36\n')
        periodic.write_text('daily_scrub_zfs_enable="YES"\n#daily_snapshot_zfs_enable="YES"\n')
        self.assertEqual(self.ok('create').calls, [])
        sanoid.write_text('[zroot]\nrecursive = yes\n')
        self.refused('sanoid has a section for zroot', 'create', '--apply')
        sanoid.unlink()
        periodic.write_text('daily_snapshot_zfs_enable="YES"\n')
        self.refused('enables periodic snapshots', 'create', '--apply')
        periodic.unlink()
        self.set('zroot', 'org.znapzend:src_plan', '1d=>1h')
        self.refused('zroot has the snapshot property org.znapzend:src_plan', 'create', '--apply')
        self.edit(lambda s: s['ds']['zroot']['props'].clear())
        self.edit(lambda s: (s['ds'].__setitem__(PARENT, self.plain()), s['snaps'].append(PARENT + '@zrepl_1')))
        self.refused('%s has snapshots' % PARENT, 'create', '--apply')

    def test_a_pool_with_too_little_room(self):
        def pool(**kw):
            self.edit(lambda s: s['pools']['zroot'].update(kw))
        pool(free=24 * GIB - 1)  # 20% of 100 GiB stay after 4 GiB are used: 24 GiB are needed
        self.refused(r'less than 20% \(21474836480\) would stay', 'create', '--apply')
        pool(free=24 * GIB)
        self.assertEqual(self.ok('create').calls, [])
        pool(health='DEGRADED')
        self.refused('pool zroot is DEGRADED, not ONLINE', 'create', '--apply')
        self.edit(lambda s: s['pools'].clear())
        self.refused('cannot read pool zroot', 'create', '--apply')

    def test_a_kept_dataset_of_another_run_claims_its_quota(self):
        kept = PARENT + '/canary-20261223-r1'
        self.edit(lambda s: (s['pools']['zroot'].update(free=27 * GIB), s['ds'].__setitem__(PARENT, self.plain()),
                             s['ds'].__setitem__(kept, dict(self.plain(quota=str(4 * GIB)), used=GIB))))
        self.edit(lambda s: s['pools']['zroot'].update(free=27 * GIB - 1))
        self.refused('with 7516192768 still claimed by canary quotas', 'create', '--apply')
        self.edit(lambda s: s['pools']['zroot'].update(free=27 * GIB))
        self.assertEqual(self.ok('create').calls, [])
        self.edit(lambda s: s['ds'][kept]['props'].pop('quota'))
        self.refused('%s has no quota' % kept, 'create', '--apply')

    def test_verify_counts_the_room_that_is_left(self):
        self.made()
        self.edit(lambda s: s['pools']['zroot'].update(free=24 * GIB - 98304 - 1))
        self.refused('less than 20%', 'verify', rc=1)
        self.edit(lambda s: s['pools']['zroot'].update(free=24 * GIB - 98304))
        self.ok('verify')

    def test_a_mount_point_that_exists(self):
        self.mnt.mkdir()
        self.refused('exists: a mount would hide it', 'create', '--apply')
        (self.mnt / 'file').write_text('x')
        self.refused('exists: a mount would hide it', 'create', '--apply')
        shutil.rmtree(self.mnt)
        self.mnt.symlink_to(self.root)
        self.refused('exists: a mount would hide it', 'create', '--apply')

    def test_a_dataset_that_is_gone_is_not_made_again(self):
        self.made()
        self.edit(lambda s: s['ds'].pop(DS))
        self.mnt.rmdir()
        self.refused('was made before and is gone', 'create', '--apply')
        self.refused('is absent', 'verify', rc=1)


class NotAsCreated(Rig):
    """verify fails (1) and destroy refuses (2) for each difference."""

    def differs(self, change, why):
        self.made()
        good, files = self.state(), self.world()[1]
        change()
        self.refused(why, 'verify', rc=1)
        self.refused(why, 'destroy', '--dataset', DS, '--apply')
        self.assertIn('nothing is removed', self.run_tool('destroy', '--dataset', DS).stderr)
        return good, files

    def test_each_property(self):
        for prop, value in (('quota', str(8 * GIB)), ('quota', '0'), ('readonly', 'on'), ('sync', 'disabled'),
                            ('canmount', 'noauto'), ('mountpoint', '/data/other'), ('com.sun:auto-snapshot', 'true'),
                            ('reservation', str(GIB)), ('refreservation', str(GIB)), ('refquota', str(GIB))):
            with self.subTest(prop=prop, value=value):
                self.setUp()
                self.differs(lambda: self.set(DS, prop, value), "%s is '%s'" % (prop, value))

    def test_a_property_that_is_only_inherited(self):
        self.differs(lambda: (self.edit(lambda s: s['ds'][DS]['props'].pop('sync')), self.set('zroot', 'sync', 'standard')),
                     r"sync is 'standard' \(inherited from zroot\)")

    def test_foreign_properties(self):
        for prop, value in (('compression', 'off'), ('org.example:backup', 'daily'), ('org.znapzend:src_plan', '1d=>1h'),
                            ('com.sun:auto-snapshot:daily', 'true'), ('sharenfs', 'on'), (P + '-other', 'x')):
            with self.subTest(prop=prop):
                self.setUp()
                self.differs(lambda: self.set(DS, prop, value), 'property %s was not set by create' % re.escape(prop))

    def test_children_snapshots_and_bookmarks(self):
        for name, change in (('child', lambda s: s['ds'].__setitem__(DS + '/child', self.plain())),
                             ('snapshot', lambda s: s['snaps'].append(DS + '@zrepl_20261224')),
                             ('bookmark', lambda s: s['marks'].append(DS + '#cursor'))):
            with self.subTest(name=name):
                self.setUp()
                self.differs(lambda: self.edit(change), 'has children, snapshots or bookmarks that create did not make: %s' % DS)

    def test_not_mounted_a_clone_a_volume_or_another_mode(self):
        for name, change, why in (
                ('not mounted', lambda: self.edit(lambda s: s['ds'][DS].__setitem__('mounted', False)), "mounted is 'no'"),
                ('a clone', lambda: self.edit(lambda s: s['ds'][DS].__setitem__('origin', 'zroot/x@s')), "origin is 'zroot/x@s'"),
                ('a volume', lambda: self.edit(lambda s: s['ds'][DS].__setitem__('type', 'volume')), "type is 'volume'"),
                ('mode', lambda: self.mnt.chmod(0o755), 'has mode drwxr-xr-x'),
                ('no directory', lambda: self.mnt.rmdir(), 'is not a directory')):
            with self.subTest(name=name):
                self.setUp()
                self.differs(change, why)


class Destroy(Rig):
    def test_destroy_removes_exactly_the_dataset_then_the_parent(self):
        before = self.world()
        self.made()
        p = self.ok('destroy', '--dataset', DS, '--apply')
        self.assertEqual(p.calls, ['zfs destroy ' + DS, 'rmdir %s' % self.mnt])
        self.assertEqual(p.stdout.splitlines()[-1], 'PASS destroy ' + DS)
        self.assertEqual(sorted(self.state()['ds']), ['zroot', PARENT])
        self.assertEqual(self.ok('destroy', '--dataset', DS, '--apply').calls, [], 'a second destroy has nothing to do')
        p = self.ok('destroy', '--dataset', PARENT, '--apply')
        self.assertEqual(p.calls, ['zfs destroy ' + PARENT])
        self.assertEqual(self.world(), before)
        self.assertEqual(self.ok('destroy', '--dataset', PARENT, '--apply').calls, [])
        self.assertEqual([line.split(' ', 1)[1] for line in self.journal().splitlines()][-4:],
                         ['intent destroy dataset=' + DS, 'result destroy dataset=%s rc=0' % DS,
                          'intent destroy dataset=' + PARENT, 'result destroy dataset=%s rc=0' % PARENT])
        self.refused('was made before and is gone', 'create', '--apply')

    def test_zfs_removes_the_mount_point_itself(self):
        (self.fake / 'destroy-removes-dir').write_text('')
        self.made()
        self.assertEqual(self.ok('destroy', '--dataset', DS, '--apply').calls, ['zfs destroy ' + DS])

    def test_in_use(self):
        self.made()
        (self.mnt / 'bin').mkdir()
        self.refused(r'is not empty \(1 entries\): a kept volume goes only after a person has looked',
                     'destroy', '--dataset', DS, '--apply')
        (self.mnt / 'bin').rmdir()
        for path in (self.mnt, self.mnt / 'jail'):
            (self.fake / 'jls').write_text('/var/empty\n%s\n' % path)
            self.refused('a jail has its root at %s' % path, 'destroy', '--dataset', DS, '--apply')
        (self.fake / 'jls').write_text('%s-other\n' % self.mnt)
        (self.fake / 'fstat').write_text('root     homelabfs   4242   wd %s  2 drwx------  2  r\n' % self.mnt)
        self.refused('files are open on', 'destroy', '--dataset', DS, '--apply')
        (self.fake / 'fstat').unlink()
        for name in ('jls', 'fstat'):
            (self.fake / (name + '.fails')).write_text('')
            self.refused('cannot list', 'destroy', '--dataset', DS, '--apply')
            (self.fake / (name + '.fails')).unlink()
        self.ok('verify')
        self.gone()

    def test_a_busy_dataset_fails_and_nothing_is_forced(self):
        self.made()
        (self.fake / 'busy').write_text('')
        before = self.world()
        p = self.run_tool('destroy', '--dataset', DS, '--apply')
        self.assertEqual((p.returncode, p.calls, self.world()), (1, ['zfs destroy ' + DS], before), p.stderr)
        self.assertIn('nothing is forced', p.stderr)
        self.assertIn('result destroy dataset=%s rc=1' % DS, self.journal())
        self.ok('verify')
        (self.fake / 'busy').unlink()
        self.gone()

    def test_it_checks_again_directly_before(self):
        """What appears after the first check, here while the intent is
        written, is seen by the second: nothing is removed."""
        for name, hook, why in (('a file', 'echo x > %s/late', 'is not empty'),
                                ('a jail', 'echo %s > "$FAKE/jls"', 'a jail has its root')):
            with self.subTest(name=name):
                self.setUp()
                self.made()
                (self.fake / 'on-date').write_text(hook % self.mnt + '\n')
                p = self.run_tool('destroy', '--dataset', DS, '--apply')
                self.assertEqual((p.returncode, p.calls), (2, []), p.stdout + p.stderr)
                self.assertRegex(p.stderr, why)
                self.assertIn(DS, self.state()['ds'])
                self.assertTrue((self.fake / 'on-date.ran').exists())

    def test_the_parent_goes_only_empty_and_as_made(self):
        self.made()
        self.refused('has children, snapshots or bookmarks', 'destroy', '--dataset', PARENT, '--apply')
        self.ok('destroy', '--dataset', DS, '--apply')
        good = self.state()
        for name, change, why in (
                ('a property', lambda s: s['ds'][PARENT]['props'].__setitem__('compression', 'off'), 'was not set by create'),
                ('mounted', lambda s: s['ds'][PARENT]['props'].__setitem__('mountpoint', '/x'), "mountpoint is '/x'"),
                ('a snapshot', lambda s: s['snaps'].append(PARENT + '@s'), 'has children, snapshots or bookmarks'),
                ('another guid', lambda s: s['ds'][PARENT].__setitem__('guid', '9'), 'another guid'),
                ('another run', lambda s: s['ds'].__setitem__(PARENT + '/canary-20261224-r2', self.plain()), 'has children')):
            with self.subTest(name=name):
                self.put(good)
                self.edit(change)
                self.refused(why, 'destroy', '--dataset', PARENT, '--apply')


class Cut(Rig):
    """The shell is killed before or after each changing command; a second
    call ends in the same state as a run that was not cut."""

    def cut(self, n, when, *args):
        (self.fake / 'cut').write_text('%d %s\n' % (n, when))
        (self.fake / 'changes').unlink(missing_ok=True)
        p = self.run_tool(*args)
        hit = not (self.fake / 'cut').exists()
        (self.fake / 'cut').unlink(missing_ok=True)
        self.assertEqual(p.returncode, -9 if hit else 0, p.stdout + p.stderr)
        return hit

    def shape(self):
        """The world without what differs from run to run: guid and mark."""
        ds, files = self.world()
        for d in ds.values():
            d.pop('guid')
            d['props'].pop(P + '-mark', None)
            d['props'].pop('mountpoint', None)  # below this test's own root
        return ds, files

    def test_create_cut_at_any_command_then_create_again(self):
        self.made()
        want = self.shape()
        cuts = 0
        for n in range(1, 9):
            for when in ('before', 'after'):
                with self.subTest(n=n, when=when):
                    self.setUp()
                    empty = self.world()
                    if not self.cut(n, when, 'create', '--apply'):
                        continue
                    cuts += 1
                    self.assertNotIn('result create', self.journal())
                    self.ok('create', '--apply')
                    self.assertEqual(self.shape(), want)
                    self.ok('verify')
                    marks = re.findall(r'mark=(\w+)', self.journal())
                    self.assertEqual(len(marks), 1, 'the second call takes the first call\'s mark')
                    self.gone()
                    self.assertEqual(self.world(), empty)
        self.assertEqual(cuts, 6, 'three changing commands: the parent, the dataset, chmod')

    def test_create_cut_then_destroy_without_a_second_create(self):
        """A cut create is removed by destroy as far as it is whole; a
        dataset that is not as create leaves it wants its create first."""
        for n, when, whole in ((1, 'after', None), (2, 'after', False), (3, 'before', False), (3, 'after', True)):
            with self.subTest(n=n, when=when):
                self.setUp()
                empty = self.world()
                self.assertTrue(self.cut(n, when, 'create', '--apply'))
                if whole is False:
                    # cut before the guid was noted: destroy wants one (review, finding 8); after it: the mode
                    self.refused('notes no guid' if n == 2 else 'has mode drwxr-xr-x', 'destroy', '--dataset', DS, '--apply')
                    self.ok('create', '--apply')
                if whole is not None:
                    self.ok('destroy', '--dataset', DS, '--apply')
                # the first cut is after the parent was made and before its guid was noted
                p = self.run_tool('destroy', '--dataset', PARENT, '--apply')
                if n == 1:
                    self.assertEqual(p.returncode, 2, 'no guid was noted: the parent is not taken')
                    self.ok('create', '--apply')
                    self.gone()
                self.assertEqual(self.world(), empty)

    def test_destroy_cut_at_any_command_then_destroy_again(self):
        cuts = 0
        for target, last in ((DS, 2), (PARENT, 1)):
            for n in range(1, last + 2):
                for when in ('before', 'after'):
                    with self.subTest(target=target, n=n, when=when):
                        self.setUp()
                        empty = self.world()
                        self.made()
                        if target == PARENT:
                            self.ok('destroy', '--dataset', DS, '--apply')
                        if not self.cut(n, when, 'destroy', '--dataset', target, '--apply'):
                            self.assertGreater(n, last)
                            continue
                        cuts += 1
                        self.gone()
                        self.assertEqual(self.world(), empty)
                        self.assertIn('result destroy dataset=%s rc=0' % target, self.journal())
        self.assertEqual(cuts, 6)

    def test_after_a_cut_destroy_nothing_is_made_again(self):
        self.made()
        self.assertTrue(self.cut(1, 'after', 'destroy', '--dataset', DS, '--apply'))
        self.refused('was made before and is gone', 'create', '--apply')
        self.refused('is absent', 'verify', rc=1)
        (self.mnt / 'late').write_text('x')
        p = self.run_tool('destroy', '--dataset', DS, '--apply')
        self.assertEqual(p.returncode, 1, p.stdout + p.stderr)
        self.assertIn('is left: not empty', p.stderr)
        self.assertTrue((self.mnt / 'late').exists())


class Review(Rig):
    """What the review of qk5 asked for (K1 to K5, K8), beside its own tests in
    test_review_canary_dataset.py."""

    def instead(self, name, text):
        """NAME on PATH is this shell text; "real" in it runs the model's own."""
        (self.bin / 'real').mkdir(exist_ok=True)
        real = self.bin / 'real' / name
        if not real.exists():
            (self.bin / name).rename(real)
        (self.bin / name).write_text('#!/bin/sh\nreal() { exec %s "$@"; }\n%s\n' % (real, text))
        (self.bin / name).chmod(0o755)

    def test_a_call_that_hangs_ends_the_tool_and_nothing_goes_on(self):
        self.made()
        self.assertIn('\nLIMIT=60 ', self.text)
        self.text = self.text.replace('\nLIMIT=60 ', '\nLIMIT=1 ')
        hangs = {'zfs list': ('zfs', 'case $1 in list) exec sleep 30 ;; esac'), 'zfs get': ('zfs', 'case $1 in get) exec sleep 30 ;; esac'),
                 'zpool': ('zpool', 'exec sleep 30'), 'jls': ('jls', 'exec sleep 30'), 'fstat': ('fstat', 'exec sleep 30'),
                 'mount': ('mount', 'exec sleep 30')}
        for what, (name, text) in hangs.items():
            for args in (('destroy', '--dataset', DS, '--apply'), ('verify',)):
                with self.subTest(what=what, args=args[0]):
                    self.instead(name, text + '\nreal "$@"')
                    before, begin = self.world(), time.monotonic()
                    p = self.run_tool(*args)
                    self.instead(name, 'real "$@"')
                    if what in ('jls', 'fstat') and args[0] == 'verify' or what == 'zpool' and args[0] == 'destroy':
                        self.assertEqual(p.returncode, 0, 'a command that this action does not call')
                        self.setUp()
                        self.made()
                        self.text = self.text.replace('\nLIMIT=60 ', '\nLIMIT=1 ')
                        continue
                    self.assertIn(p.returncode, (1, 2), p.stdout + p.stderr)
                    self.assertEqual((p.calls, self.world()), ([], before))
                    self.assertLess(time.monotonic() - begin, 25)

    ZREPL = ('jobs:\n  - name: lab\n    type: push\n    connect:\n      type: tcp\n      address: "peer:8888"\n'
             '    filesystems:\n      "zroot/bhyve/homelabfs-lab<": true\n    snapshotting:\n      type: periodic\n'
             '      interval: 10m\n    pruning:\n      keep_sender:\n        - type: not_replicated\n        - type: last_n\n'
             '          count: 10\n  - name: in\n    type: sink\n    serve:\n      type: tcp\n')

    def zrepl(self, text):
        f = self.root / 'usr/local/etc/zrepl/zrepl.yml'
        f.parent.mkdir(parents=True, exist_ok=True)
        f.write_text(text)

    def test_a_whole_zrepl_file_is_read_and_anything_else_is_unread(self):
        self.zrepl(self.ZREPL)
        self.assertEqual(self.ok('create').calls, [])
        fs = '    filesystems:\n      "zroot/bhyve/homelabfs-lab<": true\n'
        for name, text in {
                'a job with a filter type and no filter': self.ZREPL + '  - name: s\n    type: snap\n',
                'a type that is not known': self.ZREPL.replace('type: sink', 'type: replicate'),
                'an anchor': self.ZREPL.replace('    filesystems:\n', '    filesystems: &all\n'),
                'an alias': self.ZREPL + '  - name: s\n    type: snap\n    <<: *all\n',
                'a tab': self.ZREPL.replace('      interval', '\tinterval'),
                'a quoted type': self.ZREPL.replace('type: push', '"type" : push'),
                'a type inside a filter': 'jobs:\n  - name: x\n' + fs + '      type: push\n',
                'a second document': self.ZREPL + '---\njobs: []\n',
                'an entry that is no pattern': self.ZREPL.replace('lab<": true', 'lab<": yes'),
        }.items():
            with self.subTest(name=name):
                self.zrepl(text)
                self.refused('cannot be read with certainty .*: that counts as covered', 'create', '--apply')
        self.made_with_zrepl_gone()

    def made_with_zrepl_gone(self):
        (self.root / 'usr/local/etc/zrepl/zrepl.yml').unlink()
        (self.fake / 'pgrep').write_text('')
        self.refused('zrepl runs and .* is absent', 'create', '--apply')
        (self.fake / 'pgrep').unlink()
        rc = self.root / 'etc/rc.conf'
        rc.parent.mkdir(exist_ok=True)
        rc.write_text('zrepl_enable="YES"\nzrepl_config="/usr/local/etc/zrepl/other.yml"\n')
        self.refused('rc.conf names a zrepl configuration of its own', 'create', '--apply')
        rc.write_text('zrepl_enable="YES"\n#zrepl_config="/x"\n')
        self.made()

    def test_a_dataset_that_uses_room_and_looks_empty(self):
        self.made()
        self.edit(lambda s: s['ds'][DS].__setitem__('used', (8 << 20) + 1))
        self.refused('uses 8388609 bytes although .* looks empty', 'destroy', '--dataset', DS, '--apply')
        self.ok('verify')
        self.edit(lambda s: s['ds'][DS].__setitem__('used', 8 << 20))
        self.gone()

    def test_absent_is_not_known_without_the_pool(self):
        self.edit(lambda s: s['pools'].clear())
        self.refused('pool zroot cannot be read: whether .* is absent is not known', 'destroy', '--dataset', DS, '--apply', rc=1)

    def test_a_keep_folder_that_others_can_write_or_own(self):
        self.made()
        for path in (self.keep.parent, self.keep, self.keep / 'dataset.journal'):
            with self.subTest(path=path.name):
                mode = path.stat().st_mode & 0o777
                path.chmod(mode | 0o002)
                self.refused('can be written by others', 'verify')
                path.chmod(mode | 0o020)
                self.refused('can be written by others', 'destroy', '--dataset', DS, '--apply')
                path.chmod(mode)
                if os.geteuid() == 0:  # only root can give a file away
                    os.chown(path, 12345, -1)
                    self.refused('does not belong to the caller', 'verify')
                    os.chown(path, 0, -1)
        self.ok('verify')

    def test_only_a_destroy_that_began_and_did_not_fail_is_open(self):
        """Second look, L2: a refused destroy leaves no trace; one that ZFS refused is closed for verify, not for create."""
        self.made()
        (self.mnt / 'file').write_text('x')
        self.refused('is not empty', 'destroy', '--dataset', DS, '--apply')
        self.assertNotIn('intent destroy', self.journal())
        (self.mnt / 'file').unlink()
        (self.fake / 'on-date').write_text('echo x > %s/late\n' % self.mnt)  # seen by the second check only
        p = self.run_tool('destroy', '--dataset', DS, '--apply')
        self.assertEqual((p.returncode, p.calls), (2, []), p.stderr)
        self.assertIn('result destroy dataset=%s rc=not-run' % DS, self.journal())
        (self.mnt / 'late').unlink()
        self.ok('verify')
        self.ok('create', '--apply')
        (self.fake / 'busy').write_text('')
        self.assertEqual(self.run_tool('destroy', '--dataset', DS, '--apply').returncode, 1)
        self.assertIn('result destroy dataset=%s rc=1' % DS, self.journal())
        (self.fake / 'busy').unlink()
        self.ok('verify')
        self.refused('a destroy of .* was begun: create confirms nothing', 'create', '--apply')
        with open(self.keep / 'dataset.journal', 'a') as f:
            f.write('2026-12-25T00:00:00Z intent destroy dataset=%s\n' % DS)
        self.refused('its end is not known', 'verify', rc=1)
        self.gone()

    def test_a_read_that_hangs_is_not_told_as_not_this_runs(self):
        """Second look, finding 14: zfs get in the question "is it this run's" ends by the limit."""
        self.made()
        self.text = self.text.replace('\nLIMIT=60 ', '\nLIMIT=1 ')
        self.instead('zfs', 'case "$*" in *canary-mark*) exec sleep 9 ;; esac\nreal "$@"')
        self.refused('cannot read org.homelabfs:canary-mark of .*time limit of 1 s', 'verify', rc=1)
        self.instead('zfs', 'real "$@"')
        self.ok('verify')


class FakeServer(threading.Thread):
    """One connection of MOUNT and NFS version 3, as far as the client uses
    them: WRITE is acknowledged LIMIT times, then refused with REFUSAL."""
    ARGS = 68  # where the arguments begin after the client's fixed call header

    def __init__(self, limit, refusal, flip=False):
        super().__init__(daemon=True)
        self.limit, self.refusal, self.flip, self.data = limit, refusal, flip, b''
        self.sock = socket.socket()
        self.sock.bind(('127.0.0.1', 0))
        self.sock.listen(1)
        self.port = self.sock.getsockname()[1]
        self.peer = None

    def answer(self, proc, args):
        fh = struct.pack('>I', 36) + b'H' * 36
        if proc == 1:
            return struct.pack('>I', 0) + fh + struct.pack('>II', 1, 1)
        if proc == 8:
            return struct.pack('>II', 0, 1) + fh + struct.pack('>III', 0, 0, 0)
        if proc == 3:
            return struct.pack('>I', 0) + fh + struct.pack('>II', 0, 0)
        if proc == 7:
            offset, count = struct.unpack('>QI', args[40:52])
            if len(self.data) // 65536 >= self.limit or self.limit < 0:
                return None if self.limit < 0 else struct.pack('>III', self.refusal, 0, 0)
            self.data += args[60:60 + count]
            return struct.pack('>IIIII', 0, 0, 0, count, 2) + b'verifier'
        offset, count = struct.unpack('>QI', args[40:52])
        part = bytearray(self.data[offset:offset + count])
        if self.flip and part:
            part[0] ^= 1
        return struct.pack('>IIII', 0, 0, len(part), 0) + struct.pack('>I', len(part)) + bytes(part)

    def run(self):
        conn, self.peer = self.sock.accept()
        self.sock.close()
        with conn, conn.makefile('rb') as f:
            while head := f.read(4):
                msg = f.read(struct.unpack('>I', head)[0] & 0x7fffffff)
                body = self.answer(struct.unpack('>I', msg[20:24])[0], msg[self.ARGS:])
                if body is None:
                    return
                reply = msg[:4] + struct.pack('>IIIII', 1, 0, 0, 0, 0) + body
                conn.sendall(struct.pack('>I', 0x80000000 | len(reply)) + reply)


@unittest.skipUnless(os.geteuid() == 0, 'the client binds a reserved port: root')
class QuotaClient(unittest.TestCase):
    """canary-quota-client.py against a fake server. Against the real daemon
    it was run by hand (docs/design/Canary-plan/01-dataset-tool.md)."""

    def client(self, server, *args):
        p = subprocess.run([sys.executable, str(HERE / 'canary-quota-client.py'), args[0], '--server', '127.0.0.1', '--port',
                            str(server.port), '--source', '127.0.0.1', '--name', 'fill', *args[1:]],
                           capture_output=True, text=True, timeout=30)
        return p.returncode, p.stdout.strip()

    def test_fill_passes_only_on_nospc_after_acknowledged_bytes(self):
        for limit, refusal, rc, line in ((3, 28, 0, 'bytes=196608 status=28 (NFS3ERR_NOSPC)'),
                                         (3, 5, 1, 'bytes=196608 status=5 (NFS3ERR_IO)'),
                                         (3, 69, 1, 'bytes=196608 status=69 (NFS3ERR_DQUOT)'),
                                         (0, 28, 1, 'bytes=0 status=28 (NFS3ERR_NOSPC)'),
                                         (-1, 28, 1, 'RESULT fill FAILED: the server closed the connection')):
            with self.subTest(limit=limit, refusal=refusal):
                server = FakeServer(limit, refusal)
                server.start()
                got = self.client(server, 'fill')
                self.assertEqual(got[0], rc, got)
                self.assertIn(line, got[1])
                self.assertLess(server.peer[1], 1024, 'a reserved source port')

    def test_check_reads_the_acknowledged_bytes_back(self):
        server = FakeServer(3, 28)
        server.start()
        line = self.client(server, 'fill')[1]
        sha = re.search(r'sha256=([0-9a-f]{64})$', line).group(1)
        self.assertEqual(sha, hashlib.sha256(server.data).hexdigest())
        for flip, size, rc, text in ((False, 196608, 0, 'RESULT check bytes=196608 of 196608 sha256 same'),
                                     (True, 196608, 1, 'sha256 DIFFERENT'), (False, 262144, 1, 'bytes=196608 of 262144 sha256 DIFFERENT')):
            with self.subTest(flip=flip, size=size):
                again = FakeServer(0, 28, flip)
                again.data = server.data
                again.start()
                got = self.client(again, 'check', '--bytes', str(size), '--sha256', sha)
                self.assertEqual(got[0], rc, got)
                self.assertIn(text, got[1])


class Static(unittest.TestCase):
    def test_parse_and_lint(self):
        for tool in (TOOL, VM):
            with self.subTest(tool=tool):
                subprocess.run(['dash' if shutil.which('dash') else 'sh', '-n', str(HERE / tool)], check=True)
            with self.subTest(tool=tool, part='shellcheck'):  # of its own, so that a skip is seen (hl5)
                if not shutil.which('shellcheck'):
                    self.skipTest('shellcheck is not installed: the lint of %s did not run' % tool)
                subprocess.run(['shellcheck', '-s', 'sh', str(HERE / tool)], check=True)

    def test_functions_are_short(self):
        for tool in (TOOL, VM):
            lines = (HERE / tool).read_text().splitlines()
            for i, line in enumerate(lines):
                m = re.match(r'^([A-Za-z_]\w*)\(\) \{\s*$', line)
                if m:
                    self.assertLess(lines.index('}', i) - i - 1, 50, '%s %s' % (tool, m.group(1)))
        for path in (HERE / 'canary_zfsmodel.py', Path(__file__)):
            starts = [i for i, line in enumerate(path.read_text().splitlines()) if re.match(r'\s*(def|class) ', line)]
            for a, b in zip(starts, starts[1:]):
                self.assertLess(b - a, 50, '%s line %d' % (path.name, a + 1))

    def test_the_tool_never_forces_recurses_or_reaches_a_host(self):
        code = '\n'.join(line for line in (HERE / TOOL).read_text().splitlines() if not line.lstrip().startswith('#'))
        self.assertEqual(re.findall(r'zfs destroy[^|;]*', code), ['zfs destroy "$TARGET" ', 'zfs destroy $TARGET failed'])
        for bad in (r'zfs (destroy|unmount|umount|rollback|rename|promote|snapshot|send|recv|receive|set|inherit)\s+-',
                    r'\bzfs (set|inherit|rename|rollback|snapshot|send|recv|receive|promote|unmount|umount)\b',
                    r'\bzpool (create|destroy|export|import|add|remove|set)\b', r'\brm\b', r'\b(ssh|scp|doas|sudo) ',
                    r'\bkill\b', r'\bumount\b', r'^\s*(cmd )?(jail|jexec|vm|service|sysrc|kldload|ifconfig|pfctl)\s'):
            self.assertIsNone(re.search(bad, code, re.M), bad)

    def test_no_address_key_or_home_in_the_files(self):
        for name in (TOOL, VM, 'canary_zfsmodel.py', 'canary-quota-client.py'):
            text = (HERE / name).read_text()
            for bad in (r'([0-9a-f]{2}:){5}[0-9a-f]{2}', r'/home/|/Users/|/root/', r'BEGIN [A-Z ]*PRIVATE KEY', r'ssh-(ed25519|rsa) '):
                self.assertIsNone(re.search(bad, text), '%s: %s' % (name, bad))
        self.assertIsNone(re.search(r'\b(?!172\.31\.254\.[12]\b)\d{1,3}(\.\d{1,3}){3}\b', (HERE / VM).read_text()),
                          'only the two host-only addresses that the lab tools already name')


if __name__ == '__main__':
    unittest.main()
