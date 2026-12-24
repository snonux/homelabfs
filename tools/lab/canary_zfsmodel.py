#!/usr/bin/env python3
"""The ASSUMED model of ZFS for the tests of canary-dataset.sh (task qk5).

One file stands in for zfs, zpool, jls, fstat, mount, pgrep, chmod, rmdir and date, by the
name it is called with. It knows only the forms that canary-dataset.sh uses;
any other form ends with status 64, so a new call in the tool fails its tests
until the model, and tools/lab/canary-dataset-vm.sh on real ZFS, know it.

State: $FAKE/zfs.json. What is assumed of real ZFS (each is shown or refuted
by the VM script, docs/design/Canary-plan.md, "The dataset tool"):
  - "zfs create -o ..." sets every given property with source "local", makes
    the mount point (mode 0755) and mounts;
  - a property that is not set is inherited from the nearest ancestor that
    sets it, with source "inherited from NAME"; quota and the reservations
    read 0 with -p when not set;
  - "zfs destroy NAME" refuses a dataset with children or snapshots and one
    that is busy, and may leave the mount point's directory;
  - "zfs list -t filesystem,volume,snapshot,bookmark -r" names all of them;
  - "mount" prints one line "DATASET on DIRECTORY (zfs, ...)" per mounted
    dataset; the model mounts only where the property says (the review's
    tests replace it for a dataset mounted elsewhere or covered);
  - a dataset that is absent is told with "dataset does not exist".

A test's cut: with $FAKE/cut holding "N before" or "N after", the N-th
changing command kills the calling shell before or after it did its change.
"""
import json
import os
import signal
import subprocess
import sys

FAKE = os.environ['FAKE']
STATE = FAKE + '/zfs.json'
DEFAULTS = {'canmount': 'on', 'readonly': 'off', 'sync': 'standard', 'compression': 'on', 'quota': '0',
            'refquota': '0', 'reservation': '0', 'refreservation': '0'}
FIXED = ('quota', 'refquota', 'reservation', 'refreservation', 'canmount')  # never inherited


def die(text, rc=1):
    sys.stderr.write(text + '\n')
    sys.exit(rc)


def unknown(argv):
    die('model: canary_zfsmodel.py does not know: %s' % ' '.join(argv), 64)


def load():
    with open(STATE) as f:
        return json.load(f)


def save(state):
    with open(STATE + '.new', 'w') as f:
        json.dump(state, f, indent=1, sort_keys=True)
    os.replace(STATE + '.new', STATE)


def log(argv):
    with open(FAKE + '/calls', 'a') as f:
        f.write(' '.join([os.path.basename(argv[0])] + argv[1:]) + '\n')


def change(act):
    """A changing command: counted, and cut where the test asks."""
    path, n = FAKE + '/cut', 0
    if os.path.exists(FAKE + '/changes'):
        n = int(open(FAKE + '/changes').read())
    open(FAKE + '/changes', 'w').write('%d\n' % (n + 1))
    at, when = (open(path).read().split() + ['0', ''])[:2] if os.path.exists(path) else ('0', '')
    here = int(at) == n + 1
    if here and when == 'before':
        cut_here(path)
    act()
    if here:
        cut_here(path)


def cut_here(path):
    """Kills the tool's shell: the caller, or its caller when that is timeout(1)."""
    pid = os.getppid()
    if open('/proc/%d/comm' % pid).read().strip() == 'timeout':
        os.kill(pid, signal.SIGSTOP)  # it must not see its child end and go on
        pid, stopped = int(open('/proc/%d/stat' % pid).read().rsplit(')', 1)[1].split()[1]), pid
        os.unlink(path)
        os.kill(pid, signal.SIGKILL)
        os.kill(stopped, signal.SIGKILL)
        sys.exit(137)
    os.unlink(path)
    os.kill(pid, signal.SIGKILL)
    sys.exit(137)


def lookup(state, name, prop):
    """(value, source) of one property."""
    ds = state['ds'][name]
    if prop in ('type', 'origin', 'guid'):
        return ds.get(prop, '-'), '-'
    if prop == 'used':
        return str(ds.get('used', 98304)), '-'
    if prop == 'mounted':
        return ('yes' if ds['mounted'] else 'no'), '-'
    if prop in ds['props']:
        return ds['props'][prop], 'local'
    at = name
    while '/' in at and prop not in FIXED:
        at = at.rsplit('/', 1)[0]
        if prop in state['ds'][at]['props']:
            return state['ds'][at]['props'][prop], 'inherited from ' + at
    if prop == 'mountpoint':
        return '/' + name, 'default'
    if prop in DEFAULTS:
        return DEFAULTS[prop], 'default'
    return '-', '-'


def all_props(state, name):
    names = set(DEFAULTS) | {'mountpoint', 'type', 'origin', 'guid', 'mounted'}
    at = name
    while True:
        names |= set(state['ds'][at]['props'])
        if '/' not in at:
            break
        at = at.rsplit('/', 1)[0]
    return sorted(n for n in names if lookup(state, name, n) != ('-', '-') or ':' not in n)


def options(args, with_value):
    """(options, rest): -o a -o b gives a list under 'o'."""
    opts, rest = {}, []
    while args:
        a = args.pop(0)
        if a in with_value:
            opts.setdefault(a[1:], []).append(args.pop(0))
        elif a.startswith('-'):
            opts[a[1:]] = True
        else:
            rest.append(a)
    return opts, rest


def need(state, name):
    if name not in state['ds']:
        die("cannot open '%s': dataset does not exist" % name)


def zfs_get(state, argv):
    opts, rest = options(argv[2:], ('-o', '-s'))
    if len(rest) != 2 or not (opts.get('H') or opts.get('Hp')) or len(opts.get('o', [])) != 1:
        unknown(argv)
    props, name = rest
    need(state, name)
    fields = opts['o'][0].split(',')
    for prop in all_props(state, name) if props == 'all' else props.split(','):
        value, source = lookup(state, name, prop)
        if 's' in opts and source.split()[0] not in opts['s'][0].split(','):
            continue
        row = {'property': prop, 'value': value, 'source': source}
        print('\t'.join(row[f] for f in fields))


def zfs_list(state, argv):
    opts, rest = options(argv[2:], ('-o', '-t', '-d'))
    if len(rest) != 1 or not (opts.get('H') or opts.get('Hp')) or len(opts.get('o', [])) != 1:
        unknown(argv)
    name, fields, types = rest[0], opts['o'][0].split(','), opts.get('t', ['filesystem,volume'])[0].split(',')
    need(state, name)
    depth = 99 if opts.get('r') else int(opts.get('d', ['0'])[0])
    for ds in sorted(state['ds']):
        if ds != name and not ds.startswith(name + '/') or ds.count('/') - name.count('/') > depth:
            continue
        rows = [ds] if 'filesystem' in types else []
        rows += [s for s in state['snaps'] if s.split('@')[0] == ds and 'snapshot' in types]
        rows += [b for b in state['marks'] if b.split('#')[0] == ds and 'bookmark' in types]
        for row in rows:
            if fields == ['name']:
                print(row)
            elif fields == ['name', 'quota', 'used']:
                print('\t'.join([row, lookup(state, ds, 'quota')[0], str(state['ds'][ds].get('used', 98304))]))
            else:
                unknown(argv)


def zfs_create(state, argv):
    opts, rest = options(argv[2:], ('-o',))
    if len(rest) != 1 or set(opts) != {'o'}:
        unknown(argv)
    name = rest[0]
    if name in state['ds']:
        die("cannot create '%s': dataset already exists" % name)
    if name.rsplit('/', 1)[0] not in state['ds']:
        die("cannot create '%s': parent does not exist" % name)
    props = dict(o.split('=', 1) for o in opts['o'])

    def act():
        state['guid'] += 1
        state['ds'][name] = {'props': props, 'type': 'filesystem', 'guid': str(state['guid']), 'mounted': False}
        point = props.get('mountpoint', 'none')
        if props.get('canmount', 'on') == 'on' and point != 'none':
            os.makedirs(point, exist_ok=True)
            os.chmod(point, 0o755)
            state['ds'][name]['mounted'] = True
        save(state)
    change(act)


def zfs_destroy(state, argv):
    if len(argv) != 3 or argv[2].startswith('-') or any(c in argv[2] for c in '@#*%, '):
        die('model: the tool destroys exactly one dataset by its full name, with no option: %s' % ' '.join(argv), 64)
    name = argv[2]
    need(state, name)
    if any(d.startswith(name + '/') for d in state['ds']) or any(s.split('@')[0] == name for s in state['snaps']):
        die("cannot destroy '%s': filesystem has children\nuse '-r' to destroy the following datasets:" % name)
    if os.path.exists(FAKE + '/busy'):
        die("cannot unmount '%s': pool or dataset is busy" % lookup(state, name, 'mountpoint')[0])

    def act():
        point = lookup(state, name, 'mountpoint')[0]
        del state['ds'][name]
        save(state)
        if os.path.exists(FAKE + '/destroy-removes-dir') and os.path.isdir(point):
            os.rmdir(point)
    change(act)


def zfs(argv):
    state = load()
    verb = argv[1] if len(argv) > 1 else ''
    if verb in ('create', 'destroy'):
        log(argv)
    {'get': zfs_get, 'list': zfs_list, 'create': zfs_create, 'destroy': zfs_destroy}.get(verb, lambda s, a: unknown(a))(state, argv)


def zpool(argv):
    if argv[1:5] != ['list', '-Hp', '-o', 'size,free,health'] or len(argv) != 6:
        unknown(argv)
    pool = load()['pools'].get(argv[5])
    if pool is None:
        die("cannot open '%s': no such pool" % argv[5])
    print('%d\t%d\t%s' % (pool['size'], pool['free'], pool['health']))


def mount(argv):
    if len(argv) != 1:
        unknown(argv)
    state = load()
    for name in sorted(state['ds']):
        if state['ds'][name]['mounted']:
            print('%s on %s (zfs, local, nfsv4acls)' % (name, lookup(state, name, 'mountpoint')[0]))


def pgrep(argv):
    """zrepl runs when the test wrote $FAKE/pgrep."""
    if argv[1:] != ['-x', 'zrepl']:
        unknown(argv)
    if not os.path.exists(FAKE + '/pgrep'):
        sys.exit(1)
    print('4242')


def read_file(name, header=''):
    """jls and fstat: what the test wrote, or nothing."""
    sys.stdout.write(header)
    path = FAKE + '/' + name
    if os.path.exists(path + '.fails'):
        die('%s: cannot read' % name)
    if os.path.exists(path):
        sys.stdout.write(open(path).read())


def real(argv):
    log(argv)
    change(lambda: subprocess.run(['/bin/' + os.path.basename(argv[0])] + argv[1:], check=True))


def date(argv):
    """The journal's stamp; a test's hook runs between a check and the change."""
    hook = FAKE + '/on-date'
    if os.path.exists(hook):
        os.rename(hook, hook + '.ran')
        subprocess.run(['/bin/sh', hook + '.ran'], check=True)
    print('2026-12-24T00:00:00Z')


def main(argv):
    name = os.path.basename(argv[0])
    if name == 'zfs':
        zfs(argv)
    elif name == 'zpool':
        zpool(argv)
    elif name == 'jls':
        read_file('jls') if argv[1:] == ['path'] else unknown(argv)
    elif name == 'fstat':
        read_file('fstat', 'USER     CMD          PID   FD MOUNT      INUM MODE         SZ|DV R/W\n') if argv[1:2] == ['-f'] else unknown(argv)
    elif name == 'mount':
        mount(argv)
    elif name == 'pgrep':
        pgrep(argv)
    elif name in ('chmod', 'rmdir'):
        real(argv)
    elif name == 'date':
        date(argv)
    else:
        unknown(argv)


if __name__ == '__main__':
    main(sys.argv)
