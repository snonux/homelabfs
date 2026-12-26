"""ASSUMED: a small model of f3's jails, epairs, bridge and pf (task a55, r8).

No recording holds a jail or an epair on f3: none was ever made there. The
tests of nfs7-jail.sh and nfs7-serve.sh therefore run against this model, and
nothing here counts as recorded. It keeps its state in $FAKE/jailmodel.json
and answers as the command named by its first argument:

    python3 nfs7_jailmodel.py ifconfig|jail|jls|jexec|netstat|kldstat|kldload|pfctl|ps ARGS...

Fakes hid three real faults in this fill (nftables syntax, a drill race,
f3's firewall). So each real behaviour the model rests on is a row of
ASSUMPTIONS: what is assumed, the FreeBSD 15.1 source it was read in, and
the check that shows it on the lab before Rocky is stopped (W0's jail facts,
or a step of W1a). test_nfs7_jail.py holds the table to the tools' text and
flips each modelled behaviour to show that its check then fails.

A file $FAKE/fault-NAME switches one behaviour to the wrong way (FAULTS).
"""
import json
import os
import signal
import subprocess
import sys
import time

# key: (assumption, source, tool, the text of the check in that tool)
ASSUMPTIONS = {
    'vimage': ('GENERIC has VIMAGE and if_epair is a module', 'read on f3; sys/amd64/conf/GENERIC',
               'nfs7-window.sh', 'kern.features.vimage 1'),
    'bridge-pfil': ('pf does not see bridged frames while pfil_member, pfil_bridge and ipfw are 0',
                    'sys/net/if_bridge.c bridge_pfil(), if_bridge(4)',
                    'nfs7-jail.sh', 'pf counted no IPv4 packet on'),
    'pf-counters': ('pf counts a packet it blocks on the interface it came in on, In4/Block, and '
                    '`pfctl -vv -s Interfaces` prints it', 'sbin/pfctl/pfctl_table.c print_iface(), sys/netpfil/pf/pf.c',
                    'nfs7-jail.sh', "control: a broadcast ping raises pf's block counter"),
    'bridge-broadcast': ('a bridge hands a broadcast from a member to the host stack too',
                         'sys/net/if_bridge.c bridge_input()',
                         'nfs7-jail.sh', "control: a broadcast ping raises pf's block counter"),
    'epair-create': ('`ifconfig epair create` prints epairNa; the ends can be renamed', 'epair(4), ifconfig(8)',
                     'nfs7-jail.sh', 'not epairNa'),
    'epair-txcsum': ('-txcsum -txcsum6 on one end holds for both ends', 'epair(4), sys/net/if_epair.c',
                     'nfs7-jail.sh', 'has transmit checksum offload off'),
    'epair-vnet': ('an end moved with `vnet JAIL` leaves f3 and keeps its name and MAC', 'ifconfig(8), sys/net/if.c if_vmove()',
                   'nfs7-jail.sh', 'has its own network stack: lo0 and'),
    'jail-pflog': ("a new stack gets lo0 and, while pflog is loaded as on f3, pf's own pflog0; nothing else that f3 has loaded makes one",
                   'sys/netpfil/pf/if_pflog.c vnet_pflog_init(), sys/net/if_loop.c vnet_loif_init(); f3.txt of r7 shows pflog0, no enc0 or pfsync0',
                   'nfs7-jail.sh', "pf's own pflog0 aside"),
    'jail-R': ('`jail -R` removes a jail by its name and reads no jail.conf', 'usr.sbin/jail/jail.c main(), state.c start_state(), jail(8)',
               'nfs7-jail.sh', 'is still there after $GONE_S s'),
    'epair-mac': ('the MAC set before the move is there after it', 'share/examples/jails/jib',
                  'nfs7-jail.sh', 'has MAC $JMAC'),
    'epair-destroy': ('destroying one renamed end destroys both', 'epair(4), sys/net/if_clone.c if_clone_destroy()',
                      'nfs7-jail.sh', 'is still there after $GONE_S s'),
    'ifconfig-j': ('`ifconfig -j` needs no ifconfig in the jail', 'ifconfig(8), sbin/ifconfig/ifconfig.c',
                   'nfs7-jail.sh', 'has $JADDR/24'),
    'jail-reserved-port': ('root in a jail may bind a port below 1024 by default', 'jail(8) allow.reserved_ports, sys/kern/kern_jail.c',
                           'nfs7-jail.sh', 'NULL call from port $RESERVED is answered'),
    'jail-root-link': ('the relative link in the root resolves inside the jail', 'jail(8) path, symlink(7); shown with chroot on Linux',
                       'nfs7-jail.sh', 'the daemon refused nothing so far'),
    'jexec-static': ('the static homelabfs runs with no /dev, /etc or library in the root', 'shown with chroot on Linux',
                     'nfs7-serve.sh', 'did not declare fail_for_good'),
    'jexec-pid': ('jexec keeps the PID and the open files; f3 sees and signals the process', 'usr.sbin/jexec/jexec.c, ps(1) -J',
                  'nfs7-serve.sh', 'exit status'),
    'netstat-j': ('`netstat -j JAIL -an -p tcp` needs no file in the jail', 'netstat(1), usr.bin/netstat/main.c',
                  'nfs7-jail.sh', 'netstat sees the daemon listen on port'),
    'ps-header': ('`ps -J JAIL` prints its header and exits 1 when nothing runs there', 'bin/ps/ps.c',
                  'nfs7-jail.sh', 'cannot read the processes of jail'),
    'nc-source': ('nc -s and -p bind the source address and port; without an answer nc ends', 'nc(1)',
                  'nfs7-jail.sh', 'NULL call from port $UNRESERVED gets no answer'),
}
FAULTS = {
    'bridge-pfil': 'pf counts bridged frames too',
    'bridge-broadcast': 'a broadcast never reaches f3 (or the counter shows nothing)',
    'epair-txcsum': 'the jail end keeps TXCSUM',
    'epair-mac': 'the move resets the MAC',
    'epair-destroy': 'the other end is left',
    'epair-create': 'epair create prints another name',
    'jail-reserved-port': 'the reserved port is refused by the kernel',
    'netstat-j': 'netstat fails in the jail',
    'no-answer': 'the daemon does not answer on the bridge',
    'accepts-any-port': 'the daemon answers an unreserved port',
    'refusal-not-counted': 'the daemon does not count a refusal',
    'ping': 'ping gets no answer',
    'jail-remove': 'jail -R fails',
    'pfctl': 'pfctl prints no counters',
    'ps': 'ps fails',
}
FAKE = os.environ.get('FAKE', '')
STATE = FAKE + '/jailmodel.json'
BRIDGE = 'vm-hfsnfs'
NULL_REPLY = bytes.fromhex('80000018' '72380001' '00000001' + '00000000' * 4)


def fault(name):
    assert name in FAULTS, name
    return os.path.exists('%s/fault-%s' % (FAKE, name))


def load():
    if os.path.exists(STATE):
        return json.load(open(STATE))
    return {'ifs': {}, 'jails': {}, 'bridge': True, 'members': [], 'module': False, 'pf': {}, 'next': 0}


def save(s):
    with open(STATE + '.%d' % os.getpid(), 'w') as f:
        json.dump(s, f)
    os.replace(STATE + '.%d' % os.getpid(), STATE)
    cut_here()


def cut_here():
    """A test's cut: with $FAKE/cut holding N, the N-th change is made and
    then the tool's shell (its PID in $FAKE/../shell) is killed."""
    path = FAKE + '/cut'
    if os.path.exists(path):
        n = int(open(path).read()) - 1
        open(path, 'w').write('%d\n' % n)
        if n == 0:
            os.unlink(path)
            os.kill(int(open(FAKE + '/../shell').read()), signal.SIGKILL)
            sys.exit(1)


def die(text, rc=1):
    sys.stderr.write(text + '\n')
    sys.exit(rc)


def bump(s, iface, key, n):
    s['pf'].setdefault(iface, {}).setdefault(key, 0)
    s['pf'][iface][key] += n


def show_if(s, name, i):
    flags = 'UP,BROADCAST,RUNNING' if i['up'] else 'BROADCAST'
    out = ['%s: flags=1008943<%s,PROMISC,SIMPLEX,MULTICAST,LOWER_UP> metric 0 mtu 1500' % (name, flags),
           '\toptions=60000b<%s>' % ('RXCSUM,TXCSUM,LINKSTATE,RXCSUM_IPV6,TXCSUM_IPV6' if i['txcsum'] else 'RXCSUM,LINKSTATE'),
           '\tether %s' % i['mac']]
    if i['inet']:
        out.append('\tinet %s netmask 0xffffff00 broadcast 172.31.254.255' % i['inet'])
    return '\n'.join(out + ['\tgroups: epair']) + '\n'


def show_bridge(s):
    path = FAKE + '/if-' + BRIDGE  # the fake vm's bridge (nfs7-net.sh's tests) if it made one
    if not os.path.exists(path) and not os.path.exists(FAKE + '/bridge-hfsnfs'):
        return None
    if not os.path.exists(path) and not s['bridge']:
        return None
    text = open(path if os.path.exists(path) else FAKE + '/bridge-hfsnfs').read()
    member = ''.join('\tmember: %s flags=143<LEARNING,DISCOVER,AUTOEDGE,AUTOPTP>\n' % m for m in s['members'])
    return text.replace('\tgroups: bridge', member + '\tgroups: bridge', 1)


def stack_ifs():
    """What the kernel puts into every new network stack: lo0 and, with pflog
    loaded as on f3, pflog0. A test's $FAKE/stack-ifs says otherwise."""
    path = FAKE + '/stack-ifs'
    return open(path).read().split() if os.path.exists(path) else ['lo0', 'pflog0']


def visible(s, jail):
    return {n: i for n, i in s['ifs'].items() if i['vnet'] == jail}


def ifconfig(s, a):
    jail = None
    if a[:1] == ['-j']:
        jail, a = a[1], a[2:]
        if jail not in s['jails']:
            die('ifconfig: jail not found')
    mine = visible(s, jail)
    if a == ['-l']:
        print(' '.join((stack_ifs() if jail else ['re0', 'lo0', BRIDGE, 'pflog0']) + sorted(mine)))
    elif a == ['-a']:
        sys.stdout.write((show_bridge(s) or '') + ''.join(show_if(s, n, i) for n, i in mine.items()))
    elif a == ['-g', 'epair']:
        print('\n'.join(sorted(mine)))
    elif a == ['epair', 'create']:
        if not s['module']:
            die('ifconfig: SIOCIFCREATE2: Invalid argument')
        n, s['next'] = s['next'], s['next'] + 1
        for end in 'ab':
            s['ifs']['epair%d%s' % (n, end)] = {'pair': n, 'vnet': None, 'up': False, 'inet': None, 'txcsum': True,
                                                'mac': '02:00:00:00:0%d:0%s' % (n % 10, end)}
        save(s)
        print('epair%da' % n if not fault('epair-create') else 'tap%d' % n)
    elif a and a[0] == BRIDGE:
        text = show_bridge(s)
        if text is None:
            die('ifconfig: interface %s does not exist' % BRIDGE)
        if len(a) == 1:
            sys.stdout.write(text)
            return
        if a[1] == 'addm' and a[2] in visible(s, None):
            s['members'].append(a[2])
        elif a[1] == 'deletem' and a[2] in s['members']:
            s['members'].remove(a[2])
        else:
            die('ifconfig: BRDGADD %s: No such file or directory' % a[2])
        save(s)
    elif a and '-vnet' in a:
        if a[0] not in visible(s, a[2]):
            die('ifconfig: SIOCSIFRVNET: Device not configured')
        s['ifs'][a[0]].update(vnet=None, up=False, inet=None)
        save(s)
    elif not a or a[0] not in mine:
        die('ifconfig: interface %s does not exist' % (a[0] if a else '-'))
    else:
        change_if(s, a[0], a[1:])


def change_if(s, name, a):
    i = s['ifs'][name]
    if not a:
        sys.stdout.write(show_if(s, name, i))
        return
    if a[0] == 'name':
        s['ifs'][a[1]] = s['ifs'].pop(name)
        print(a[1])
    elif a[0] == 'vnet':
        if a[1] not in s['jails']:
            die('ifconfig: jail not found')
        i.update(vnet=a[1], up=False, inet=None)
        if fault('epair-mac'):
            i['mac'] = '02:00:00:00:00:99'
        s['members'] = [m for m in s['members'] if m != name]
    elif a[0] == 'destroy':
        for n in [n for n, o in s['ifs'].items() if o['pair'] == i['pair'] and (n == name or not fault('epair-destroy'))]:
            del s['ifs'][n]
            s['members'] = [m for m in s['members'] if m != n]
    elif a[0] == 'ether':
        i['mac'] = a[1]
    elif a[:2] == ['-txcsum', '-txcsum6']:
        for o in s['ifs'].values():
            if o['pair'] == i['pair'] and not fault('epair-txcsum'):
                o['txcsum'] = False
    elif a[0] == 'inet':
        i.update(inet=a[1].split('/')[0], up='up' in a)
    elif a == ['up']:
        i['up'] = True
    elif a[0] != 'inet6':
        die('ifconfig: %s: bad value' % a[0])
    save(s)


def jail(s, a):
    if a[0] == '-r':
        die('model: jail -r would read /etc/jail.conf; the tool uses -R')
    if a[0] == '-R':
        if fault('jail-remove') or a[1] not in s['jails']:
            die('jail: "%s" not found' % a[1])
        for i in visible(s, a[1]).values():  # f3 gets them back when the jail is gone
            i.update(vnet=None, up=False, inet=None)
        del s['jails'][a[1]]
    else:
        p = dict(x.split('=', 1) if '=' in x else (x, True) for x in a[1:])
        if p['name'] in s['jails'] or not os.path.isdir(p['path']) or not p.get('vnet') or not p.get('persist'):
            die('jail: jail "%s" already exists or bad parameters' % p['name'])
        s['jails'][p['name']] = p
        print('%s: created' % p['name'])
    save(s)


def jls(s, a):
    if a[:1] == ['-j']:
        if a[1] not in s['jails']:
            die('jls: jail "%s" not found' % a[1])
        print({'jid': 1 + sorted(s['jails']).index(a[1]), 'path': s['jails'][a[1]]['path']}[a[2]])
    else:
        print('\n'.join(sorted(s['jails'])))


def end_of(s, name):
    return next((i for i in visible(s, name).values() if i['inet'] and i['up']), None)


def linked(s, here, addr):
    """The jail that ADDR reaches from jail HERE over the bridge, or None."""
    def on_bridge(i):
        return any(m in s['ifs'] and s['ifs'][m]['pair'] == i['pair'] and s['ifs'][m]['up'] for m in s['members'])
    a = end_of(s, here)
    for name in s['jails']:
        b = end_of(s, name)
        if a and b and b['inet'] == addr and on_bridge(a) and on_bridge(b):
            return name
    return None


def bridged(s, n):
    if fault('bridge-pfil'):
        for m in s['members'][:1]:
            bump(s, m, 'In4/Block', n)


def jexec(s, a):
    name, cmd = a[0], a[1:]
    if name not in s['jails']:
        die('jexec: jail "%s" not found' % name)
    if cmd[0] == '/sbin/ping':
        if 'allow.raw_sockets' not in s['jails'][name]:
            die('ping: ssend socket: Operation not permitted')
        if cmd[-1].endswith('.255'):
            if not fault('bridge-broadcast'):
                bump(s, BRIDGE, 'In4/Block', 2)
            save(s)
            sys.exit(2)
        bridged(s, 3)
        save(s)
        sys.exit(0 if linked(s, name, cmd[-1]) and not fault('ping') else 2)
    if cmd[0] == '/usr/bin/nc':
        return nc(s, name, cmd[1:])
    root = s['jails'][name]['path']
    prog = os.path.realpath(root + cmd[0])  # the relative link resolves inside the root
    if not prog.startswith(os.path.realpath(root) + '/') or not os.path.exists(prog):
        die('jexec: %s: No such file or directory' % cmd[0])
    os.environ['JAILROOT'] = root
    os.execv(sys.executable, ['python3', prog] + cmd[1:])


def nc(s, name, a):
    data = sys.stdin.buffer.read()
    if os.path.exists(FAKE + '/slow-nc'):  # a test holds the self-test here
        open(FAKE + '/in-nc', 'w').close()
        while os.path.exists(FAKE + '/slow-nc'):
            time.sleep(0.02)
    port = int(a[a.index('-p') + 1])
    src = a[a.index('-s') + 1]
    ok = end_of(s, name) and end_of(s, name)['inet'] == src and linked(s, name, a[-2]) and os.path.exists(FAKE + '/port')
    if port < 1024 and fault('jail-reserved-port'):
        die('nc: Permission denied')
    bridged(s, 5)
    save(s)
    if not ok or fault('no-answer') or len(data) != 44 or a[-1] != '32049':
        sys.exit(1)
    if port < 1024 or fault('accepts-any-port'):
        sys.stdout.buffer.write(NULL_REPLY)
        return
    if not fault('refusal-not-counted'):
        path = FAKE + '/refused'
        n = int(open(path).read()) if os.path.exists(path) else 0
        open(path, 'w').write('%d\n' % (n + 1))
    sys.exit(1)


def listens():
    """The played daemon writes its PID to `port` and takes the file away at its end. After a SIGKILL it cannot, but a
    kernel frees the port with the process; the file that stayed was taken for a listener for ever (dead-man, hung)."""
    try:
        with open(FAKE + '/port') as f:
            pid = f.read().strip()
        with open('/proc/%s/stat' % pid) as f:
            return f.read().rpartition(')')[2].split()[0] != 'Z'
    except OSError:
        return False


def netstat(s, a):
    if a[:1] != ['-j'] or a[1] not in s['jails'] or fault('netstat-j'):
        die('netstat: jail not found')
    print('Active Internet connections (including servers)')
    print('Proto Recv-Q Send-Q Local Address          Foreign Address        (state)')
    if listens():
        print('tcp4       0      0 172.31.254.1.32049     *.*                    LISTEN     ')


def kldstat(s, a):
    sys.exit(0 if s['module'] else 1)


def kldload(s, a):
    s['module'] = True
    save(s)


def pfctl(s, a):
    if a == ['-vv', '-s', 'Interfaces']:
        for n in [] if fault('pfctl') else [BRIDGE, 'lo0', 're0'] + sorted(visible(s, None)):
            print(n + (' (skip)' if n == 'lo0' else ''))
            print('\tCleared:     Tue Dec 22 10:00:00 2026\n\tReferences:  %-18d' % 0)
            for k in ('In4/Pass:', 'In4/Block:', 'Out4/Pass:', 'Out4/Block:', 'In6/Pass:', 'In6/Block:', 'Out6/Pass:', 'Out6/Block:'):
                print('\t%-12s [ Packets: %-18d Bytes: %-18d ]' % (k, s['pf'].get(n, {}).get(k[:-1], 0), 0))
    elif a == ['-s', 'info']:
        sys.stdout.write(open(FAKE + '/pf').read())


def ps_jid(s, a):
    """`-o jid=`, which Linux's ps does not have (nfs7-serve.sh's proof before a signal): the real
    ps without it, and the column put in. A process that the fake jexec started (JAILROOT in its
    environment) is in that jail; any other is on the host, jid 0. FAKE/ps-jid says another one."""
    at = [i for i, x in enumerate(a) if x.endswith('=')].index(a.index('jid='))
    real = [x for i, x in enumerate(a) if x != 'jid=' and not (x == '-o' and a[i + 1] == 'jid=')]
    out = subprocess.run(['/bin/ps'] + real, capture_output=True, text=True).stdout
    lines = out.splitlines()
    if os.path.exists(FAKE + '/ps-names-twice'):
        # A ps that prints a row for every time a PID is named in -p (some do; this machine's may not).
        named = real[real.index('-p') + 1].split(',')
        lines = [l for l in lines for _ in range(named.count(l.split()[0]))]
    for line in lines:
        f = line.split(None, at)
        try:
            env = open('/proc/%s/environ' % f[0], 'rb').read().split(b'\0')
        except OSError:
            env = []
        root = next((e[9:].decode() for e in env if e.startswith(b'JAILROOT=')), None)
        jid = next((1 + sorted(s['jails']).index(n) for n in s['jails'] if s['jails'][n]['path'] == root), 0)
        if os.path.exists(FAKE + '/ps-jid'):
            jid = int(open(FAKE + '/ps-jid').read())
        print(' '.join(f[:at] + [str(jid)] + f[at:]))


def ps(s, a):
    """ps -J JAIL: the daemon if it runs (the only process a test puts in a
    jail); every other form is the real ps."""
    if 'jid=' in a:
        return ps_jid(s, a)
    if '-J' not in a:
        os.execv('/bin/ps', ['ps'] + a)
    if fault('ps'):
        die('ps: jail')
    print('  PID COMMAND')
    if a[-1] == 'hfsnfs7' and a[-1] in s['jails'] and os.path.exists(FAKE + '/port'):
        sys.stdout.flush()
        sys.exit(subprocess.run(['/bin/ps', '-ww', '-o', 'pid=,command=', '-p', open(FAKE + '/port').read()]).returncode)
    sys.exit(1)


COMMANDS = {f.__name__: f for f in (ifconfig, jail, jls, jexec, netstat, kldstat, kldload, pfctl, ps)}


def fakes(log):
    """The shell fakes, for a test's bin directory: LOG, then this model."""
    return {n: '%sexec python3 -S "%s" %s "$@"' % (log, os.path.abspath(__file__), n) for n in COMMANDS}


def ready_jail(fake, path):
    """The state `nfs7-jail.sh apply` leaves, for tests of other tools."""
    pair = {'pair': 0, 'up': True, 'txcsum': False}
    state = {'ifs': {'hfsnfs7h': dict(pair, vnet=None, inet=None, mac='02:00:00:00:00:0a'),
                     'hfsnfs7j': dict(pair, vnet='hfsnfs7', inet='172.31.254.1', mac='58:9c:fc:0a:55:01')},
             'jails': {'hfsnfs7': {'name': 'hfsnfs7', 'path': str(path), 'vnet': True, 'persist': True}},
             'bridge': True, 'members': ['hfsnfs7h'], 'module': True, 'pf': {}, 'next': 1}
    with open('%s/jailmodel.json' % fake, 'w') as f:
        json.dump(state, f)
    link = '%s/var/tmp/%s' % (path, os.path.basename(str(path)))
    os.makedirs(os.path.dirname(link), exist_ok=True)
    os.path.islink(link) or os.symlink('../..', link)


if __name__ == '__main__':
    COMMANDS[sys.argv[1]](load(), sys.argv[2:])
