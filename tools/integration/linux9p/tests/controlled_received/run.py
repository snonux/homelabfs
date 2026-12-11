#!/usr/bin/env python3
# SPDX-License-Identifier: GPL-2.0-only
"""Bounded actual C6 component integration with real host Producer and source.

Declared OS primitives; no installed kernel, native PTE/TLB, deployment or C7 proof.
"""
import argparse
import hashlib
import json
import os
from pathlib import Path
import signal
import sys
import subprocess
import tempfile
import time

p=argparse.ArgumentParser(description=__doc__)
p.add_argument('--source',type=Path,required=True)
p.add_argument('--output',type=Path,required=True)
p.add_argument('--budget-root',type=Path,required=True)
p.add_argument('--host-tree',type=Path,required=True)
p.add_argument('--final-focus',action='store_true')
p.add_argument('--receipt-tests',action='store_true')
p.add_argument('--scenario',choices=['path-tokens','dentry-caps','cleanup','exit-cleanup','window','blocked-retire','unclear-cleanup','et4','provider','corruption','dirty','gap','mixed','effected','readdir','interleaving','allocate','terminal','terminal-clean','terminal-smoke','terminal-handoff','terminal-dirty','terminal-owners','terminal-backend','terminal-kernel80','terminal-exhaustion','passed-grant','advance','abandon','package','slots','families','live-families','live-bound','process-families','wait-window','both'],default='provider')
# kt4 round 2: a narrower Go -run pattern within one scenario (its timeout
# stays the scenario's), for mutation runs that target the killing test.
p.add_argument('--run',help='Go -run pattern replacing the scenario\'s')

a=p.parse_args()
here=Path(__file__).resolve().parent
sys.dont_write_bytecode=True
sys.path.insert(0,str(here.parent/'common'))
from runner_process import process_running, finish_process_group
from harness_cpus import pin_harness
repo=here.parents[4]
budget=a.budget_root.resolve(strict=True)
out=a.output.absolute()
if not out.is_relative_to(budget):raise SystemExit('output must belong to budget root')
out.mkdir(mode=0o700,exist_ok=False)
source=a.source.resolve(strict=True)
def digest(path):return hashlib.sha256(path.read_bytes()).hexdigest()
short=Path(tempfile.mkdtemp(prefix='hfs04kernel-',dir='/tmp'))
env=dict(os.environ,TMPDIR=str(short),GOTMPDIR=str(short),HFS_CONTROLLED_TEST_ROOT=str(short),GOMAXPROCS='2',GOMEMLIMIT='256MiB',GOGC='50',GOFLAGS='-p=1',HFS_MAPPED_CONSUMER=str(out/'build/consumer'))
# du4: pin to the two least busy allowed CPUs on distinct physical cores
# (a 1 s /proc/stat sample, SMT siblings counted against their core) rather
# than the first two, which were CPUs 0-1 and shared with every other harness
# pinned the same way; cr4 showed that load there makes the -race provider
# stage miss lib9p's 1 s WAIT window. HFS_HARNESS_CPUS=0-1 restores the old
# pinning. go test and the consumer inherit the affinity; GOMAXPROCS stays 2.
# bv4: pin_harness does the choosing, pinning, harness-cpus.json and log line
# for every runner, so none of them sets the affinity itself.
pin_harness(out)
# Include retained temporary outputs from every earlier task-owned stage.
owned_roots = {budget, short}
for prior in budget.glob('*/receipt.json'):
    prior_tmp = json.loads(prior.read_text()).get('short_tmp')
    if prior_tmp:
        owned_roots.add(Path(prior_tmp))
owned_index = budget/'owned-temporaries.json'
if owned_index.exists():
    owned_roots.update(Path(path) for path in json.loads(owned_index.read_text()))
owned_index.write_text(json.dumps(sorted(str(path) for path in owned_roots if path != budget))+'\n')
def resources():
    m={x.split(':')[0]:int(x.split()[1])*1024 for x in Path('/proc/meminfo').read_text().splitlines()}
    if m['MemAvailable']<max(8<<30,m['MemTotal']/4):raise RuntimeError('memory floor')
    disk=0
    for root in owned_roots:
        for directory,_,files in os.walk(root):
            try:disk += Path(directory).lstat().st_blocks*512
            except FileNotFoundError:pass
            for name in files:
                try:disk+=(Path(directory)/name).lstat().st_blocks*512
                except FileNotFoundError:pass
    if disk>8<<30:raise RuntimeError('owned disk over8GiB')
    return int(next(x.split()[1] for x in Path('/proc/vmstat').read_text().splitlines() if x.startswith('pswpout ')))
rows=[]
# run() executes one bounded stage. A failed stage normally ends the runner;
# with keep_going=True ('both', bh4) it returns False so later stages still
# run and the receipt lists every failure. Changed inputs always end it.
def run(name,argv,keep_going=False):
    before=resources();observations=[before]
    start=time.monotonic();peak=0;reason=None
    with (out/(name+'.stdout')).open('wb') as stdout,(out/(name+'.stderr')).open('wb') as stderr:
        process=subprocess.Popen(argv,cwd=repo,env=env,stdout=stdout,stderr=stderr,start_new_session=True)
        try:
            while process_running(process):
                observations.append(resources())
                rss=0
                for entry in Path('/proc').iterdir():
                    if not entry.name.isdecimal():continue
                    try:
                        fields=(entry/'stat').read_text().rsplit(')',1)[1].split()
                        if int(fields[2])==process.pid:rss+=int(fields[21])*os.sysconf('SC_PAGE_SIZE')
                    except (OSError,ValueError,IndexError):pass
                peak=max(peak,rss)
                if rss>2<<30 or time.monotonic()-start>1200:raise RuntimeError('RSS/time bound')
                time.sleep(.1)
        except (Exception,KeyboardInterrupt) as error:
            reason=f'{type(error).__name__}: {error}'
        code=finish_process_group(process)
    try:after_resources=resources()
    except (Exception,KeyboardInterrupt) as error:
        after_resources=None
        reason=reason or f'{type(error).__name__}: {error}'
    try:
        swap_telemetry={key:int(next(line.split()[1] for line in Path('/proc/meminfo').read_text().splitlines() if line.startswith(key+':'))) for key in ['SwapTotal','SwapFree']}
    except (Exception,KeyboardInterrupt) as error:
        swap_telemetry=None
        reason=reason or f'{type(error).__name__}: {error}'
    rows.append(dict(name=name,argv=argv,exit=code,seconds=time.monotonic()-start,peak_group_rss=peak,limit_reason=reason,pswpout_before=before,pswpout_after=after_resources,pswpout_observed=observations,swap_telemetry=swap_telemetry))
    (out/'receipt.json').write_text(json.dumps(dict(scope=__doc__,short_tmp=str(short),stages=rows),indent=2)+'\n')
    after={path:digest(Path(path)) for path in frozen_binding}
    (out/'source-binding-after.json').write_text(json.dumps(after,indent=2)+'\n')
    if after!=frozen_binding:raise SystemExit('consumed inputs changed during stage')
    if (code or reason) and not keep_going:raise SystemExit('failed stage preserved: '+str(out))
    return not (code or reason)
host_tree=a.host_tree.resolve(strict=True)
frozen=out/'frozen-host'
frozen.mkdir(mode=0o700)
replacements={}
for relative in ['internal/controlledruntime/producer_test.go', 'tools/integration/linux9p/tests/controlled_received/host_test.go.txt']:
    path=host_tree/relative
    before=digest(path)
    target=frozen/path.name
    target.write_bytes(path.read_bytes())
    if digest(path)!=before or digest(target)!=before:raise SystemExit('host inputs changed during freeze copy')
    destination=repo/relative if relative.endswith('.go') else repo/'internal/controlledruntime/c6_actual_received_test.go'
    replacements[str(destination)]=str(target)
overlay=out/'overlay.json'
overlay.write_text(json.dumps({'Replace':replacements},indent=2)+'\n')
inputs=[here.parent/'common/runner_process.py',here.parent/'common/harness_cpus.py',here/'build.py',here/'consumer.c',here/'compat.h',here/'README.md',*sorted(frozen.iterdir()),*sorted((source/'fs/9p').rglob('*')),source/'net/9p/trans_virtio.c',source/'net/9p/client.c',
        here/'run.py',here/'bootstrap_test.inc',here/'x84_test.inc',here/'et4_test.inc',here/'at4_test.inc',here/'bt4_test.inc',here/'ct4_test.inc',here/'rx4_test.inc',here/'ox4_test.inc',here.parent/'controlled_provider/compat.h',here.parent/'codec/compat.h',
        here.parent/'common/kernel_format.h',here.parent/'common/kernel_format.c',
        *sorted((repo/'tools/integration/lib9p').rglob('*.c')),
        *sorted((repo/'tools/integration/lib9p').rglob('*.h')),
        *sorted((repo/'internal/guestbridge').glob('*.go')),
        *sorted((repo/'internal/controlledruntime').glob('*.go')),
        *sorted((repo/'internal/viewcontrol').glob('*.go')),*sorted((repo/'internal/controlledvalidation').glob('*.go'))]
frozen_binding={str(path):digest(path) for path in inputs if path.is_file()}
(out/'source-binding.json').write_text(json.dumps(frozen_binding,indent=2)+'\n')
env.update(HFS_C6_BUILD=str(here/'build.py'),HFS_C6_SOURCE=str(source),GOFLAGS='-p=1 -overlay='+str(overlay))
patterns={'path-tokens':'^TestControlledReceivedActualRepeatLookup','dentry-caps':'^TestControlledReceivedActualDentryCaps','wait-window':'^TestControlledReceived(ActualWait|WaitOutcome)','cleanup':'^TestControlledReceivedActualCleanupByteFunding$','exit-cleanup':'^TestControlledReceivedActualExitThenCleanup$','window':'^TestControlledReceivedActualClaimWindow$','blocked-retire':'^TestControlledReceivedActualBlockedRetirementCleanup$','unclear-cleanup':'^TestControlledReceivedActualUnclearCleanup$','et4':'^TestControlledReceivedActualEt4','provider':'^TestControlledReceivedActualProviderProducer$','corruption':'^TestControlledReceivedActualSourceCorruption$','passed-grant':'^TestControlledReceivedActualPassedGrant$','advance':'^TestControlledReceivedActualViewAdvance$','abandon':'^TestControlledReceivedActualAbandon$','package':'^TestControlledReceivedActual(PackageRetirement|TicketPackageRetirement|BusyRetirementRetry|ControlLaneRetirement|HeldLeaseRetirement)$','slots':'^TestControlledReceivedActual(ClosedPackageSlots|LockProbeSlots|LockProbeProcesses)$','families':'^TestControlledReceivedActualFamilySlots$','live-families':'^TestControlledReceivedActualLive(FamilyPlaces|ProcessFamilies)$','live-bound':'^TestControlledReceivedActualLiveBound(Sequential|Concurrent|Replay)$','process-families':'^TestControlledReceivedActualProcessFamilies$','dirty':'^TestControlledReceivedActual(FundedDirty|RetainedResultPressure)$','gap':'^TestControlledReceivedActual(ProtectedGapQuery|GapLostReplies)$','mixed':'^TestControlledReceivedActualMixedIssuerFloors$','effected':'^TestControlledReceivedActualEffectedGapRefusal$','readdir':'^TestControlledReceivedActualClosingReaddir$','interleaving':'^TestControlledReceivedActual(RetirementInterleaving|LateBorrowRetirement)$','allocate':'^TestControlledReceivedActualAllocateRetryProfile$','terminal':'^TestControlledReceivedActualTerminal','terminal-handoff':'^TestControlledReceivedActualTerminalHandoffIdempotent$','terminal-smoke':'^TestControlledReceivedActualTerminalClean$','terminal-clean':'^TestControlledReceivedActualTerminal(Clean|DomainAlias|ExactRetry)$','terminal-dirty':'^TestControlledReceivedActualTerminalDirtyActor$','terminal-owners':'^TestControlledReceivedActualTerminal(ReservationOwner|HandoffIdempotent)$','terminal-backend':'^TestControlledReceivedActualTerminalBackend80$','terminal-kernel80':'^TestControlledReceivedActualTerminalKernel80$','terminal-exhaustion':'^TestControlledReceivedActualTerminalPermanentExhaustion$'}
# 'both' (bh4) used to be one go test of ^TestControlledReceivedActual under
# -timeout=180s. Every test builds its own consumer (the operator key is
# compiled in), so a test takes 25-85 s and that run timed out after three or
# four tests. 'both' now runs these scenarios, which together select every
# TestControlledReceivedActual* test exactly once, as separate stages: each
# has its own go timeout and the 1200 s stage bound, a failure names its
# scenario, and the remaining stages still run.
both=['provider','wait-window','passed-grant','advance','corruption','dirty','interleaving','allocate','gap','abandon','package','slots','mixed','effected','readdir',
      'terminal-clean','terminal-dirty','terminal-owners','terminal-backend','terminal-kernel80','terminal-exhaustion','cleanup','exit-cleanup',
      # et4 (kt4): the claim window (T12), a stalled retirement (T3) and an
      # unclear prepaid cleanup (T5).
      'window','blocked-retire','unclear-cleanup',
      # et4 review (kt4 round 2): T4, T6, T7, T9, the put sites P1 to P5
      # and M34, and the interleavings (TestControlledReceivedActualEt4*).
      'et4',
      # at4: repeated lookups of an inode in use, and its negative cases.
      'path-tokens',
      # bt4: what unused dentries keep, and the cases of the rule that
      # kills them at their last dput.
      'dentry-caps',
      # ct4: credential sets used one after another, and live ones.
      'families',
      # rx4 (vv4 S4): the same under a signed LiveFamilies; places return.
      'live-families',
      # 5y4 (vv4 S3 + S4 together): more real processes than the bound one
      # after another, and both sides' refusals at the bound.
      'live-bound',
      # ox4: credential sets as real processes the host admits, and what
      # both sides keep of them after their exit (vv4 step S1).
      'process-families']
# Go timeouts per stage: a single test has taken up to 85 s on a loaded
# laptop and 'dirty' runs two, so 180 s was too tight; 600 s stays well
# inside the 1200 s stage bound. 'wait-window' (aq4) builds four consumers
# and waits out many whole WAIT windows, so it gets 900 s like the cleanups;
# 'slots' (8r4) and et4's window and blocked-retire stages get 900 s too, and
# 'et4' (eight tests, T4 alone about 3 min) the whole 1200 s.
# 'path-tokens' (at4) runs about 520 real LOOKUP/FORGET exchanges (about 9 min).
# 'live-bound' (5y4) runs about 35 process lives against the real host, most
# with a recall, in three tests, and gets 900 s as well.
def go_timeout(scenario):return {'path-tokens':'1100s','dentry-caps':'1100s','cleanup':'900s','exit-cleanup':'900s','live-bound':'900s','slots':'900s','wait-window':'900s','window':'900s','blocked-retire':'900s','et4':'1200s'}.get(scenario,'600s')
def host_stage(name,scenario,keep_going=False):
    return run(name,['go','test','-race','-overlay',str(overlay),'-p','1','-run',a.run or patterns[scenario],'-count=1','-timeout='+go_timeout(scenario),'-v','./internal/controlledruntime'],keep_going)
if a.receipt_tests:
    run('view-floor-policy',['go','test','-p','1','-run','^Test(MappedViewFloorBinding|ProtectedGapQueryEncoding)$','-count=1','./internal/guestbridge'])
    run('release-query-continuation',['go','test','-race','-p','1','-run','^TestPhysicalReleaseQueryContinuation$','-count=1','./internal/viewcontrol'])
if a.scenario=='both':
    # Stage names keep actual-c6-host as prefix; single scenarios keep the
    # plain actual-c6-host name that other runners read.
    failed=[s for s in both if not host_stage('actual-c6-host-'+s,s,keep_going=True)]
    for s in both:print((out/('actual-c6-host-'+s+'.stdout')).read_text())
    if failed:raise SystemExit('failed scenarios '+' '.join(failed)+'; stages preserved: '+str(out))
else:
    host_stage('actual-c6-host',a.scenario)
if a.final_focus:
    run('old-producer-fixtures',['go','test','-race','-p','1','-run','^TestRealControlledProducer','-count=1','-timeout=180s','./internal/controlledruntime'])
    run('vet',['go','vet','./internal/controlledruntime'])
    run('errcheck',['errcheck','./internal/controlledruntime'])
    run('lint',['golangci-lint','run','./internal/controlledruntime'])
if a.scenario!='both':print((out/'actual-c6-host.stdout').read_text())
