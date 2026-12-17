#!/usr/bin/env python3
"""Pinned bounded guest syscall batch; no install/VM/mount/exclusion authority.

This controller preserves invocation/reply logs outside the lab, journals each
dispatch before SSH, and refuses automatic replay of an uncertain dispatch.
Its report always leaves full zq3 acceptance incomplete.

Each successful case leaves its payload RETAINED in the guest. The run then
waits, durably, for host source/journal correlation of that exact case. Only
`release` with a correlation record bound to the case's retained stdout and
inventory digests dispatches the guest's authenticated one-shot release, and
only `next` after a completed release dispatches the following case, so the
4MiB logical canary never holds two cases' payloads.

After every planned case is released, `lifecycle --step` dispatches the zq3
T9-T11 guest steps (lost-reply CALL, re-read, quiesce, after-loss) once each
and in order, with the same intent journal and no replay. correlate.py
interprets them.

A plan runs all five CASES unless it carries an explicit `deferred` list
(z64): each entry names a case from DEFERRABLE and the reason it is not run.
The plan then holds exactly the remaining cases in canonical order, so the
deferral is bound into the plan digest, and every state, status and check
output repeats it. A deferred case is never run and never counted as passed:
zq3 acceptance stays incomplete while anything is deferred (and this
controller never claims it anyway).

A plan may also resume (z15): an optional `resumed` list credits the leading
planned cases that an EARLIER run of the same candidate already released, one
entry per case naming that run and pinning its plan.json and state.json. The
plan then holds only the remaining requests (none when every planned case is
resumed; the guest identity for the lifecycle steps is then the plan's
`session`). The earlier evidence must show the case dispatched by that run
and `released` there (correlated and released, so every per-case check
passed), with the same candidate, installed manifest, probe and fd_attr. The
earlier plan and state are staged with this run's inputs and rechecked on
every reopen; state, status and check repeat which run released each case.
A case that failed, stayed uncertain or was never run in the earlier run is
not released and cannot be credited. Absent `resumed`, plan bytes, state and
outputs are exactly as before.

A plan may opt into the d45 recall-timing diagnostic (h45,
docs/lab/D45-recall-timing-plan.md): an optional `diagnostic` key names it
(DIAGNOSTICS, never a case) with a reason, and requires T5 mapped-pressure
deferred in the same plan. `diagnose` dispatches it once, after every planned
case was released and before any lifecycle step, with the case deadline
shape. Afterwards `next` and `lifecycle` refuse, state and status say
`zq3_counts: false`, and no later run may take resume credit from this one.
Such a run is never a zq3 run and never T5. Absent `diagnostic`, plan bytes,
state and outputs are exactly as before.

A T5 run plan (x45: T1-T4 resumed, only T5 dispatched) must pin its
companion run's record (`companion`, written by fill_plan.py `batch
--companion-record`). Validation refuses it before any window when the
probe, candidate, installed manifest, fd_attr choice or this controller's
request limits differ from that record (see check_companion).
"""
import argparse
import base64
import binascii
import datetime
import fcntl
import hashlib
import ipaddress
import json
import os
from pathlib import Path
import re
import selectors
import shlex
import signal
import stat
import subprocess
import sys
import time

VERSION = "homelabfs-retained9p-probe-batch/1"
GUEST = Path(__file__).with_name("guest.py")
STREAM_LIMIT = 256 << 10
REQUEST_LIMIT = 16384  # Same wire bound as guest.py, including final newline.
HASH = re.compile(r"[0-9a-f]{64}\Z")
# CGO-disabled daemon: can never observe a native exporter (see quarantine.json).
QUARANTINED = {"7e962627b1ec9aed913a28ee652bd9ed2f110f3369232c684994c709be2dce5b"}
# Superseded candidates, each refused for its own reason:
# - 3f770a88 (e0cca0c) cannot arm the MKDIR-only lost reply (d44);
# - b203799e (f44, defd974) has a guest kernel whose mount builds HELLO before
#   enrollment, so every hfs1.4 mount returns EPROTO (zq3-r2 R2-4, fixed by r54);
# - 5eb42c50 (r54, ca920a2) has a guest kernel whose kill_sb cleanup after a
#   failed hfs_fill_super dereferences unset completion state and oopses
#   (zq3-r3 R3-1, fixed by w54);
# - 89c928d5 (w54, ff866c5) has the pre-z54 daemon 174949c1, which leaves a
#   VIEW_POLL that arrives before the domain is acquired unanswered, so the
#   first mount blocks in the transport (zq3-r4 R4-1, fixed by z54);
# - 2e0412a6 (z54, a20aca1) has a guest kernel that lets the next owner of a
#   fixed 9p tag allocate it before the previous request is released, so the
#   release loop's VIEW_QUERY and the event worker's VIEW_ACK on tag 65533
#   collide, the session blocks and DRAINED is never sent (zq3-r5 R5-1,
#   fixed by 964);
# - e01fab21 (964, 06c27a8) has a guest kernel whose CONFIG_LSM lacks selinux,
#   so the guest boots without SELinux (c64; kernel.py/admit.py now refuse its
#   config), and the z54 daemon 39c92d01, which keeps one view fence for all
#   domains and refuses an unissued out-of-order guest cell (zq3-r6 R6-1/R6-2,
#   fixed by d64);
# - 66b5bb2b (c64+d64, 060dea0) predates the zq3-r7 fixes: its guest kernel
#   lacks the g64 show_options/exact cache=mmap and the m64 Sources floor and
#   fault-block logs, its daemon 9b7eed8d lacks i64..x64 (Sources floor,
#   claim/grant recycling, refusal clean-up, Stale re-check, abandoned-cell
#   replacement) and its exporter 36423b6d lacks the 564/e64/p64/w64 lib9p
#   fixes (guest-order forwarding, fail-back of permanently refused cells);
# - 867ede36 (y64, b869710) has the daemon 34fb05b2, which parks every CALL
#   behind any active recall, recalls both domains on each clean READ release
#   and on PROCESS_EXIT, and runs each VIEW_ACK's SSH observation on the
#   shared control worker under the Admission lock, so zq3-r8's usable probe
#   claims stayed RESERVED past the guest's 30 s QUERY window (R8-1, fixed by
#   784, 884 and d84); it also lacks g84, h84, the b84 OBSERVE claim summary
#   (evidence /2) the usable gate now requires, and q64/f84 recycling;
# - e585206a (l84, e92eaa1) has the y64 guest kernel 870bb9d1, whose memory
#   pressure pass can release the lease of an observation still in flight
#   (fixed by p84), and the daemon 868dc045, which refuses the guest's QUERY
#   resume of a claim that was never prepared, so zq3-r9's final usable probe
#   parked (R9-1, fixed by o84), and which recalls a shared DOMAIN lease on
#   the first holder's release instead of the last (fixed by q84);
# - 4712e479 (r84, cc6beed) has the p84 guest kernel d73c85da, whose release
#   fails -EAGAIN at once when another allocation of the session is pending
#   (an fd closed by do_exit after PROCESS_EXIT was queued) and then blocks
#   the session (zq3-r10 R10-1, fixed by x84), and whose unmount stop check
#   runs before kill_anon_super and refuses a once-reopened LIVE view
#   (R10-2, fixed by z84); its daemon 34a5360b refuses ALLOCATE of an exited
#   issuer's exact original cleanup (R10-1 host side, fixed by 194);
# - 3b128cc6 (b94, dfdcdd9) has the x84+z84 guest kernel c4e08f6f, whose
#   hfs_view_enter waits without a time bound, so a recall wedged in
#   WAIT_DRAINED kept m1's stat and umount in D (zq3-r11 R11-2, fixed by
#   1a4), and the daemon bf86d805, which answers a guest's early DRAINED
#   (sent while the recall still waits for a peer's INSTALLED_DRAIN) STALE,
#   so the guest stopped its view worker and blocked the session and T1's
#   OPEN timed out (R11-1, fixed by y94);
# - 150deb29 (5a4, 1b0a306) has the pre-nc4 daemon e0981a0a: a retried
#   mapped cell fenced the whole guest transport instead of reusing the base
#   recorded for it, so both sessions' VIEW_WAITs failed -EPROTO and mount-1
#   came back uncertain, and the fence named no reason (zq3-r12 R12-1, fixed
#   by nc4);
# - e9c77e5b (xc4, b7d107b) has the pre-oc4 guest kernel 8c1de1ed, which
#   maps every exporter ERROR to -EPROTO, keeps retrying on a blocked
#   session and waits without a bound for a 9p reply, and the pre-pc4
#   exporter ef8f17de, which sends no reply when its endpoint check fails
#   and answers a host outage ERROR INVALID, so m0's umount hung in D after
#   the host runtime stopped (zq3-r13 R13-1, fixed by oc4 and pc4);
# - 3a7131dd (xd4, 942614a) has the pre-z94 daemon c959b708: a read-only
#   OPEN conflicted as a non-read and the volume root's pin records moved
#   the source cut, so a guest root OPEN recalled every domain and T1's m0
#   root OPEN waited ~14 s behind three recalls (zq3-r14 R14-1, zq3-r11
#   R11-1, fixed by z94);
# - ac8020aa (r15, 2f34b60) has the pre-ie4 guest kernel 9b167690: when a
#   recall moved the view while an observation's VIEW_ACQUIRE was PENDING,
#   the post-acquire stamp re-check returned -ESTALE without a log line, so
#   T1's root fstat failed before its GETATTR was sent (zq3-r15 R15-1,
#   fixed by ie4);
# - a1af0bd7 (r16, 707f3d1) has the ie4 guest kernel 7a5bb8dc, which
#   returns a host BLOCKED observation VIEW_ACQUIRE at once while still
#   holding its lease, and ran with a shared budget of 8 control tickets,
#   which was full, so m1's root OPEN re-acquire was refused and T1 failed
#   (zq3-r16 R16-1, fixed by re4 and the qe4 ControlTickets bound of 24 in
#   the runtime spec); its daemon 8668e5f0 also predates te4's incremental
#   journal verification;
# - f614d52a (r17, 3430758) has the re4 guest kernel 360fbc6d, which
#   blocked m1's session on a correct GRANTED VIEW_QUERY reply that arrived
#   before its REOPENED ACK raised the fence (-EKEYREJECTED, zq3-r17 R17-1,
#   fixed by 2f4); its daemon 85900893 also predates je4's recall-free
#   release of clean observation leases and e84's requester-scoped recall
#   for pin-only target mismatches;
# - b2a4f69e (r18, 633509e) has the 2f4 guest kernel 020acb2e, whose
#   hfs_setattr refused the ATTR_KILL_* bits every chown/fchown of a regular
#   file carries, so fchown returned EOPNOTSUPP (zq3-r18 R18-1, fixed by
#   vf4); its daemon 086d7cde also predates wf4's requester-scoped
#   expected-target recall when no peer holds a lease or reservation;
# - 09acd09d (r19, e160370) has the vf4 guest kernel e3d474df, whose re4
#   back-off counted a busy local retirement round against its BLOCKED
#   retry cap, so an expected-target BLOCKED gave up with EAGAIN (zq3-r19
#   R19-1, fixed by 1h4); it also predates xf4 (3h4 daemon, 4h4 kernel:
#   recall-free observations after the guest's own changes);
# - b37bcb06 (r20, d71ae02) has the 1h4+4h4 guest kernel b4d6cd69, which
#   counted every registered inode as cached, so a mount with registered
#   roots never sent the xf4 advance (zq3-r20, fixed by tj4); its daemon
#   c04c519f refused a non-owner's walk below the 0700 root because
#   revalidatePath required search permission on every ancestor (zq3-r20
#   R20-1, fixed by sj4); its exporter 2fd7e32f fenced its bootstrap on
#   EAGAIN backend contention (fixed by 9h4);
# - 1428d4db (the first r21 rebuild, 91b9ee1, never run) predates s64 in
#   all three parts (no hfs_fdattr), hh4 (a blocked session's stranded
#   never-prepared claims are never ABANDONed), dh4 (a blocked session's
#   DRAIN_WRITE/GAP_RESOLVE were halted with the poll), vj4 (a mutating
#   CALL recalled the requester's own observation leases), 5f4 (a stop
#   did not wake the view waits) and wj4 (the mmapped mark never ended, so
#   a view stayed cached and the xf4 advance could not fire again);
# - f21450ec (the second r21 rebuild, 3081d31, run in zq3-r21) has the
#   guest kernel bd4fa753, which charged a request's completion package and
#   a view ticket's package without retiring first, and retired only the
#   caller's own session, so T1's fchmod failed ENOSPC and both sessions
#   blocked with a local -28 (zq3-r21 R21-1, fixed by 6m4);
# - 2c85b230 (the r22 rebuild, de9df35, run in zq3-r22) has the daemon
#   c7b89648, which refused a VIEW_RETIRE beside another process's active
#   observation lease with a bare WouldBlock that was never answered, so the
#   guest timed out (-110) holding its retirement and T1's create failed
#   ENOSPC (zq3-r22 R22-1, fixed by km4);
# - 21c49a55 (the r23 rebuild, 21d8478, run in zq3-r23) has the guest
#   kernel 2435216f, whose km4 retire round failed a charge when it had
#   waited out a concurrent round that freed the bytes and then found
#   nothing left to retire (-11), so T1's 1024-group access child's open
#   failed ENOSPC (zq3-r23 R23-1, fixed by 9n4);
# - c9500232 (the r24 rebuild, f6119d5, run in zq3-r24) has the guest
#   kernel 8ce8bd6e, which charged a lease's control release ticket only
#   after the GRANTED and offered no view tickets to retirement, and the km4
#   daemon 43238fe9, whose domain-wide checkRetire refused every VIEW_RETIRE
#   once a lease was stranded, so T1's 1024-group access child's open failed
#   ENOSPC on a full control lane (zq3-r24 R24-1, fixed by gn4);
# - a3eac923 (the r25 rebuild, e9ae706, run in zq3-r25) has the gn4
#   daemon 43414d7f, whose per-credential checkRetire refused every
#   VIEW_RETIRE of a process's answered VIEW_RELEASE tickets while the same
#   process held another observation lease (always, since the guest
#   releases leases asynchronously), so 13 of them filled m0's control lane
#   and T1's retention lstat failed ENOSPC (zq3-r25 R25-1, fixed by hp4);
# - 80cd01bb (the r26 rebuild, 9994339, run in zq3-r26) has the hp4 daemon
#   024528a4, whose READDIR observation left the page's directory
#   attributes null, so the guest refused T1's retention inventory listing
#   as a malformed READDIR page (-EPROTO), blocked m0 and the listdir
#   failed EACCES (zq3-r26 R26-1, fixed by zp4);
# - 63b9060b (the r27 rebuild, 0795549, run in zq3-r27) has the guest
#   kernel without the 3q4/5q4 advance retry, so an advance refused after a
#   reinstall paid an EXPECTED_TARGET recall (zq3-r27 R27-2), and the zp4
#   daemon 3e7dc2a2, whose refused READDIR page left the claim PREPARING
#   until the guest's 30 s QUERY deadline (fixed by 1q4/7q4: TERMINAL/IO);
# - 86bc0cb7 (the r28 rebuild, 64a9e58, run in zq3-r28) has the guest
#   kernel whose closed completion package kept its unused slots, so a T6
#   charge on m0's ordinary lane failed at 501 of 512 slots and m0 blocked
#   (zq3-r28 R28-1, fixed by 8r4, kt4/et4 and at4), the daemon without jt4's
#   lock-owner recycling, and the exporter 8cadae40 that answered an inner
#   endpoint refusal ERROR 2 instead of UNAVAILABLE (R28-5, fixed by br4);
# - f4669d5f (the r29 rebuild, 3564a52, run in zq3-r29) has the daemon
#   that left a bound DRAIN_WRITE parked on would-block for good, so an
#   ALL-scope recall stayed in DRAIN and T2's msync(MS_SYNC) ended
#   ETIMEDOUT (zq3-r29 R29-4, fixed by ou4), and the guest kernel without
#   bu4's poll retry, bt4's dentry rule, ct4's family release and dt4's
#   Received credits in the charge-pressure lines;
# - 3b349df5 (the r30 rebuild, 31e7803, run in zq3-r30: T1 to T4 passed)
#   has the guest kernel with the periodic tick, whose jiffies ran at
#   0.68 to 0.95 of HZ under bhyve, so every `N * HZ` guest deadline was
#   stretched (zq3-r30 R30-3, fixed by 1y4's one-shot tick);
# - b30c2d27 (the r31 rebuild, bf7cfd2, run in zq3-r31: T1 passed) has the
#   daemon whose single failed guest phase probe fenced the guest admission
#   for good, with no diagnostics, so T2's ALL-scope recall refused both
#   DRAINED VIEW_ACKs (zq3-r31 R31-1, answered by by4's diagnostics and
#   cy4's one retry), and the zq3 spec of bf7cfd2 sets no LiveFamilies;
# - 349e7ec8 (the r32 rebuild, e3440e6, run in zq3-r33 and zq3-r34: T1
#   passed) has the daemon that neither records a Reserve WouldBlock hold
#   in OBSERVE (zq3-r34 R34-1: T2's release failed EAGAIN at the payload
#   stat with no host trace, answered by 225's ClaimEvidence.Holds) nor
#   lets its guest phase probe ride out a short guest pause (2 s x 2 SSH
#   keepalive inside the 10 s bound, r35 pre-mortem PM-8, answered by
#   825's 5 s x 2).
# - 9d4d5af8 (the r35 rebuild, 5ecabfd8, run in zq3-r35 to zq3-r37; zq3-r36
#   reached T1-T4, T6 and T8-T10) has the r31 guest kernel without bpf() and
#   cgroup BPF, so T7's podman run cannot load crun's cgroup v2 device
#   program (a25; kernel.py's POD_REQUIRED refuses that config), and
#   without z25's eagain-exit kernel line, so a silent guest -EAGAIN exit
#   leaves no kernel trace (zq3-r37 R37-1, zq3-r34 R34-1: cause unproven).
# - 8a8770b9 (the r38 rebuild, 43fbbcf5, run in zq3-r38: T1-T4 and T8
#   passed) has the daemon whose ALL-scope recall waits forever on a
#   silent session that holds only observation leases (zq3-r38 R38-3: a
#   blocked m0 could not ACK, so m1's re-read timed out and T10's RESTART
#   was refused, answered by w35's fence) and whose OBSERVE ledger
#   evidence carries no per-lease summary (x35).
# - 9cd7f951 (the r39 rebuild, 1a9c605b, run in zq3-r39 and zq3-r40) has
#   no recall timing records: no c45 OBSERVE recall_timings, no f45
#   exporter forwarder/timing file or guest recall_timing_v1 file, and no
#   g45 State hashing cut, which the d45 recall timing diagnostic needs.
SUPERSEDED = {"3f770a884978d3a776663a74083e733baf38665b8cba119022dd5432fb3296f1",
              "b203799e3f631888b2c2edc24e1d38b913249bea978e0d4d954886f589d04fa2",
              "5eb42c5066792b55e439373db48e8e8e88532efc61ff7b82f64db22a87798f99",
              "89c928d5072838bb509ec19e471109b549ce7b06c59451fab64a6d09250bec66",
              "2e0412a62d1c1f0aa0b29865c521bf3df7a925ea5ef293428fa9b38b647d8f2f",
              "e01fab21cd7a47822d7b56d84e15150cdc7a36c939fceb23852d4fdef0121ec2",
              "66b5bb2b6c1dd1a663f26c50d0d9b3bfeebd620127c4a5859ca146074f2c2e2d",
              "867ede3630e4ee0a609f88b0752670fac5b7a0c0e0f9d2a340031110da32c334",
              "e585206aa26dcd5724065467ebb716ced7c421db0979c25290fed8c37551b213",
              "4712e4793e67007a65b293dd62dceb16d16a2f2322705f7f0a5f81c261442cf0",
              "3b128cc68e4a4e6c43c8411437df5b7671c003a5f9e7ae6c11700f918440a47a",
              "150deb2993cda12cc2ad6cee2f118fe0f2e334b0ddb9afaf09a8e22f27b0b88a",
              "e9c77e5bbe68f565240ef82ef3842ae713cb082e15e593036174ec4e735a1df6",
              "3a7131ddc0bfad96762421122027d63aa5c736ace1ef61f4cb9eff14b5379f6f",
              "ac8020aa0012550d83b4ab15ffd79900a31338330513e2af7d4f5e58b910c1c6",
              "a1af0bd700396a44edbd631087d1303d85a390008771903e13937309a65c2e0d",
              "f614d52a84b43d455a20f2ee973f9e9346a00e26a25019e33a28ec7b8c14e313",
              "b2a4f69e78190591bec038e269a73f93a6b39bc9e9091c7f6d7c1d5ab73ea6d7",
              "09acd09d66934073e0165a60ac0094e280889cc7204d95061df27072d7de70a5",
              "b37bcb06171fbfdf9a2b2cd3ba40711724adf07925c9a3ac167f936fa544fdec",
              "1428d4dbc149f15866ca6ff1dd259642e2ab34bb5b943c8b1cf1e92306ef4fd9",
              "f21450ec7597291f2353f48b1d184c6397324783ebbcf73aa73d0b60ebc2a106",
              "2c85b23049655d0a223a0510dc41d93fc3ec4cc35c213ac24ff05af6f8550f0e",
              "21c49a55de83774c30d89b4ea7b01ddeb318e1eafeb8fd2e53418c941f79faa3",
              "c9500232792012a2131063fea7ad992c1115a5904a83aa0ba4c4815acce7670c",
              "a3eac923d2b8713a3252b1b95cfe0294a6326bbc298de9d67e81b7ed8ed5e5b9",
              "80cd01bbfafdbf98361d0103d898c277af48350d9fe291d04da8a8f1f3789e30",
              "63b9060b0022767ed5ebb340da12348958e91dafcd775fb43107a6bdb28b9128",
              "86bc0cb7daac4f9af9164f740642d469621046ee65a1f826eee90aee09de6788",
              "f4669d5ff6d4413b57f70c0dbb8dd78ecbb1b49f843f5dd07b914c50c4ceece5",
              "3b349df5572852fab13f0962b97d1be8ab3c5dada31bd864c11f745487d1a3e6",
              "b30c2d27948951655c1c0540ca2f4eced7e50ab1a6a1c75e6a1f6b3974bda291",
              "349e7ec8dea9d819f05281211c2ec392346173a285d9b17f88c75fb4d98f8ef9",
              "9d4d5af8bd1924e223b16b9e269f1f3ea5cd6501abc565dfb5e9081b59476b08",
              "8a8770b9d92cc9a6566a516c1b9b32d89e238f37dfa2a999f97bb50979491f8d",
              "9cd7f9511f3c48b450f07751624fc377ffbff3ccb6c2334b3471a9ed4f55b716"}
# The only candidate this controller pins: the xz3 d45 rebuild for the d45
# recall timing diagnostic (task j45, built 2026-12-17 from 80288f37, which
# is also the repository baseline). All three parts were rebuilt: the guest
# kernel (build ID eb36cc33, bzImage cccb06d5) adds f45's recall timing
# records and /sys/kernel/homelabfs/recall_timing_v1 (patches 0004 and
# 0005); the exporter 05d73364 adds f45's forwarder/timing file (hfs9p.c,
# rebuilt on f3, native-verify passed); the CGO daemon 6a367461 adds c45
# (retained cut store, LedgerSchema 4, OBSERVE recall_timings), g45 (per-op
# State hashing cut) and 6z4's off-by-default normalnode R20 wiring. The
# text below describes the r39 rebuild these parts replace. The r39 CGO
# daemon 597d6ad7 (go1.27.4) adds w35 (R38-3:
# a recall fences a session that holds only observation leases and stays
# silent for 60 s instead of waiting for it forever), x35 (a token-free
# per-lease summary in OBSERVE's ledger evidence) and 435's R11 serve path
# (off by default) on top of the r38 daemon 8c936d1e (e25, the
# off-by-default R10/R11 wiring, 225, 825, qx4, by4, cy4, tx4/1x4). The
# window artifacts were rebuilt with it. The guest kernel is the r38
# rebuild's (build ID 04b09fb2, bzImage 067fae10), reused byte for byte
# because nothing it is built from changed since 43fbbcf5: a25's
# kernel.config (BPF_SYSCALL, CGROUP_BPF, CGROUP_DEVICE for T7's pod;
# POD_REQUIRED) and z25's patches 0003 and 0004 (an eagain-exit kernel line
# on every silent -EAGAIN exit, one rate limit per site; the view stamp and
# inode registration wait for a recall) on top of the r31 kernel: 1y4's
# kernel.config (a one-shot tick), rx4 (the guest parses an optional
# LiveFamilies bound and counts live families) and zx4 in patches 0003,
# 0004 and 0005 (c64 recipe with TICK_REQUIRED and POD_REQUIRED,
# g64+m64+p84+x84+z84+1a4+oc4+ie4+re4+2f4+vf4+1h4+4h4+tj4+dh4+kn1+5f4+s64+hh4+wj4+6m4+km4+9n4+gn4+hp4+3q4+5q4+8r4+kt4+at4+dt4+bu4+bt4+ct4+sv4+rx4+zx4+z25
# series, binutils 2.47). It booted in zq3-r38. The zq3 spec signs
# LiveFamilies 92 (tx4), as since zq3-r32. The br4 exporter 4be8a0b9 is
# reused byte for byte from 8a8770b9, 9d4d5af8, 349e7ec8, b30c2d27,
# 3b349df5 and f4669d5f (no owned lib9p input changed), so it is in FD_ATTR
# too.
# The d45 daemon bytes still need the f3 observer check, and f45's guest
# file is first read on a real boot in the d45 window's Phase 9.
# Admission here is a dispatch precondition, never deployment eligibility.
ADMITTED = {"88f79061489ab26150d1bc2c96dbd6457d11b974a66407046a49884efa900a0d"}
# Admitted candidates that may mount with `hfs_fdattr` (s64, bl4): GETATTR and
# SETATTR through the open file description, so fstat/fchmod/fchown/futimens
# work after a rename or unlink. All three parts must carry s64: the guest
# kernel (patch 0003 parses the option and sends the described forms), the
# lib9p exporter (`_args` routes the described shapes) and the daemon
# (host 157a132). With a pre-s64 exporter or daemon a described call on the
# controlled (minor 4) session is a failed ALLOCATE, which costs the session
# (docs/design/s64-fd-attr.md, "Version negotiation"). A pre-s64 guest kernel
# would not even print the option. So the option is never derived from the
# tooling's own version: a plan asks for it (`fd_attr`, below) and only a
# digest listed here may grant it. The d45 rebuild carries s64 in all three
# parts: they add f45, c45 and g45 to the r39 rebuild's parts described
# next. The r39 rebuild 9cd7f951, now superseded, left FD_ATTR with
# ADMITTED. The r39 rebuild carries s64 in all three
# parts (guest and lib9p 7f204dc, host 157a132; its exporter is the r29
# rebuild's br4 bytes, its guest kernel the r38 rebuild's (a25 and z25 on
# the r31 rebuild's), its daemon adds w35, x35 and 435 on top of e25, the
# off-by-default R10/R11 wiring, 225, 825, qx4, by4, cy4, tx4, ou4, rt4,
# mv4, sv4, uv4, jt4, kt4, 1q4/7q4, zp4, hp4, gn4 and km4). The second r21 rebuild f21450ec, the r22 rebuild 2c85b230, the r23
# rebuild 21c49a55, the r24 rebuild c9500232, the r25 rebuild a3eac923, the
# r26 rebuild 80cd01bb, the r27 rebuild 63b9060b, the r28 rebuild 86bc0cb7,
# the r29 rebuild f4669d5f, the r30 rebuild 3b349df5, the r31 rebuild
# b30c2d27, the r32 rebuild 349e7ec8, the r35 rebuild 9d4d5af8 and the
# r38 rebuild 8a8770b9 also carried s64 but are superseded (R21-1, R22-1,
# R23-1, R24-1, R25-1, R26-1, R27-2, R28-1, R29-4, R30-3, R31-1, R34-1,
# a25/R37-1, R38-3), so
# require_candidate
# refuses them before this set is consulted; each left FD_ATTR with
# ADMITTED. Every older superseded candidate, the first r21 rebuild 1428d4db
# included, predates s64 and must never be added.
FD_ATTR = frozenset({"88f79061489ab26150d1bc2c96dbd6457d11b974a66407046a49884efa900a0d"})
CASES = ["credentials", "sync", "metadata", "namespace", "mapped-pressure"]
# Cases a plan may defer (z64). Only T5 mapped-pressure: its full 4 MiB
# canary needs more view lifetimes (tickets, UUIDs, revisions, ack archive)
# than the 4 GiB host budget funds until q64 recycles view tickets, so it is
# the one case with a recorded reason it cannot run (Paul's 2026-11-10 q64
# decision, option 4). The other four are cheap, run within budget and are the
# T1-T4 evidence the lifecycle steps build on. No general rule ("any case",
# "any suffix") is used: it would let a plan skip a cheap case whose failure
# it would rather not see. Extending this set is a code review, not a plan edit.
DEFERRABLE = frozenset({"mapped-pressure"})
DEFERRAL_REASON_LIMIT = 512  # Characters; a reason is a sentence, not evidence.
# Required plan keys; `deferred` is optional so a plan that defers nothing keeps
# the exact pre-z64 shape and digest. `fd_attr` (bl4) is optional for the same
# reason: a plan without it, every plan filled so far included, keeps its
# bytes and mounts without `hfs_fdattr`. Present, it must be `true`, the
# candidate must be in FD_ATTR and every request carries `"fd_attr": true`, so
# guest.py expects the option in mountinfo (and refuses it otherwise).
PLAN_FIELDS = ["version", "run_id", "ssh", "host", "guest", "probe_sha256",
               "candidate_manifest_sha256", "installed_manifest_sha256", "requests", "seconds"]
OPTIONAL_PLAN_FIELDS = ["deferred", "fd_attr", "resumed", "session", "diagnostic", "companion"]
# h45: the d45 diagnostic step, a separate request kind (guest.py
# DIAGNOSTICS), disjoint from CASES and DEFERRABLE. A plan opts in with
# `diagnostic`: {"name", "reason"} (bound into the plan digest); absent, the
# plan keeps its exact earlier bytes, state and outputs.
DIAGNOSTICS = ["mapped-dirty-16"]
DIAGNOSTIC_VERSION = "homelabfs-retained9p-diagnostic/1"  # Same as guest.py.
DIAGNOSTIC_PLAN_FIELDS = ["name", "reason"]
DIAGNOSTIC_REFUSAL = "diagnostic run: no further cases or lifecycle steps"
DIAGNOSTIC_PLAN_LIFECYCLE = "diagnostic plan: no lifecycle steps"
# z15 resume: one `resumed` entry, and the guest identity fields of `session`
# (a request without version, case and seconds) for a plan whose every planned
# case is resumed and which therefore holds no request to take them from.
RESUMED_FIELDS = ["case", "run_id", "plan", "state"]
SESSION_FIELDS = ["run_id", "boot_id", "provider_nonce", "manifest_sha256", "mounts"]
RESUMED_STATE_LIMIT = 512 << 10
# What a resumed case's earlier run must share with this plan: the same
# candidate, installed manifest, guest probe bytes and hfs_fdattr choice, so
# the credited per-case checks ran against what this run runs.
SAME_CANDIDATE = ["candidate_manifest_sha256", "installed_manifest_sha256", "probe_sha256"]
# x45: the T5 run's fill guard. A T5 run plan (T5_RUN_CASES dispatched, every
# other planned case resumed) must pin the companion run's record
# (`companion`: {"path", "sha256"}), which fill_plan.py `batch
# --companion-record` writes when it fills the companion plan (T5 deferred, no
# resume, no diagnostic). The record names the companion plan's digest and
# run, its candidate, installed manifest, probe (guest.py) digest, fd_attr
# choice and this controller's request limits at that fill. Fill, `check` and
# `probe` refuse the T5 plan when any of them differs from this plan and this
# controller, when a resumed case is credited from another run, or when the
# record is missing, unreadable or of a diagnostic plan: the voided credit
# would otherwise only show inside the window, as a run starting at T1.
T5_RUN_CASES = ["mapped-pressure"]
COMPANION_VERSION = "homelabfs-retained9p-companion-record/1"
COMPANION_FIELDS = ["version", "run_id", "plan_sha256", "candidate_manifest_sha256",
                    "installed_manifest_sha256", "probe_sha256", "fd_attr", "request_limits", "diagnostic"]
COMPANION_RECORD_LIMIT = 64 << 10
COMPANION_INPUT = "companion-record.json"
# Which module constants are request limits: by name, so a limit added later
# (s45's T5-only deadline, say T5_REQUEST_SECONDS_MAX) is recorded and
# compared without editing a list here. Only integer-valued constants (or
# lists, tuples and dicts of them) count; REQUEST_FIELDS and the like do not.
REQUEST_LIMIT_NAME = re.compile(r"[A-Z0-9_]*(SECONDS|REQUEST_LIMIT|DEADLINE|DISPATCH_MARGIN|RUN_WINDOW)[A-Z0-9_]*\Z")
REQUEST_FIELDS = ["version", "run_id", "boot_id", "provider_nonce", "manifest_sha256",
                  "mounts", "case", "seconds"]
RELEASE_VERSION = "homelabfs-retained9p-release/1"  # Same as guest.py.
CORRELATION_VERSION = "homelabfs-retained9p-host-correlation/1"
STEP_VERSION = "homelabfs-retained9p-lifecycle-step/1"  # Same as guest.py.
# zq3 T9-T11 guest steps in their only allowed order. A step may be skipped
# (a failed gate stops dependent work) but never repeated or run out of order;
# the re-read additionally needs its lost-reply CALL.
STEPS = ["lost-reply-call", "lost-reply-reread", "quiesce", "after-loss"]
# Guest deadlines, mirrored from guest.py (be4; a test pins the equality). A
# request's `seconds` is the guest's whole deadline from its process start;
# guest.py's 150 s admission alarm runs inside it, so a request allows
# 180..240 s and each dispatch adds DISPATCH_MARGIN for SSH setup:
# admission alarm 150 < request deadline <= 240 < dispatch <= 255. This orders
# when the guest alarm fires; a syscall blocked past it can still outlive the
# dispatch (see dispatch_seconds).
ADMISSION_SECONDS = 150
REQUEST_SECONDS_MIN, REQUEST_SECONDS_MAX = 180, 240
DISPATCH_MARGIN = 15
# A step's whole guest deadline: the admission alarm plus 30 s, the same body
# time a step had before be4 (quiesce needs syncfs plus a 2 s settle).
STEP_SECONDS = REQUEST_SECONDS_MIN
# The plan's per-dispatch cap may never cut a dispatch below its guest
# deadline plus margin, or the controller would give up before the guest's own
# alarm even fired and record the request uncertain.
PLAN_SECONDS_MIN, PLAN_SECONDS_MAX = REQUEST_SECONDS_MAX + DISPATCH_MARGIN, 600
# Payload may stay retained at most this long after the run started (the base
# gate's 60-minute total window); later commands refuse and preserve.
RUN_WINDOW = 3600
# Exact SSH targets: (address, HostKeyAlias, user). The addresses are the
# IQ-verified primaries after the 10.20.0.0/24 LAN migration (IQ
# infra/f3s/network/host-addresses.md, checked 2026-11-08). Phase 1 of the zq3
# run plan re-verifies them before any contact.
TARGETS = {"host": ("10.20.0.133", "f3", "paul"),
           "guest": ("10.20.0.123", "rocky", "root")}
# Pre-migration addresses stay configured on both machines as aliases, but a
# plan may name only the primary: the pinned known_hosts lines, the observer
# key's from= restriction (observer_key.py) and the evidence all name one route,
# so accepting either address would let one plan digest mean two network paths.
RETIRED = {"192.168.1.133": "host", "192.168.1.123": "guest"}
# Ed25519 host key fingerprints, cross-checked on 2026-11-08 between Paul's
# existing known_hosts entries and the earlier lab record in
# docs/lab/Retained-9p-fixtures.md. Never scanned or accepted-new. The public
# pin files are docs/lab/f3-host-known_hosts and docs/lab/rocky-known_hosts.
HOST_KEYS = {"f3": "SHA256:VZLFFSJZ9K7iOBQ/cFehASFzCfIOn0TKFD1L89ziL5g",
             "rocky": "SHA256:UCoipW2LqGWOpaRnuShloHwgo0w2sHAUthKdvPt5KsA"}
# Guest and jump SSH keepalive (R33-1). OpenSSH sends a keepalive once the
# server has sent nothing for KEEPALIVE_INTERVAL seconds and drops the session
# when KEEPALIVE_COUNT of them went unanswered, so any pause shorter than
# interval * count (60 s) survives and a dead server is declared lost after at
# most interval * (count + 1) (70 s). The keepalive is answered by sshd and the
# guest kernel, not by the probe, so a probe blocked in a syscall never trips
# it; only a stalled VM, network or sshd does. zq3-r33 ran 3 s x 1, which
# dropped T2 on a 3 to 6 s pause; zq3-r33's recalls cost about 6-7 s (the
# longest recorded 6.749 s) and the longest recorded view wait was about 14 s,
# so 60 s is long relative to normal guest stalls. 70 s
# is still at most half of the shortest dispatch bound (a lifecycle step,
# STEP_SECONDS + DISPATCH_MARGIN = 195 s; a case 195..255 s) and inside the run
# sheet's 215 s Phase 9 and 1101 s T4 budgets, so a dead transport still ends
# well before the local deadline. Neither value changes what a loss means: SSH
# exits 255, the terminal is missing and the dispatch stays uncertain, never
# replayed; the local deadline still kills only the local SSH.
KEEPALIVE_INTERVAL, KEEPALIVE_COUNT = 10, 6
# Per-dispatch transport.json (R33-1): token-free, so an uncertain dispatch can
# be diagnosed without anyone reading the token-bearing stdout.log.
TRANSPORT_VERSION = "homelabfs-retained9p-transport/1"
PROGRESS_LINE_LIMIT = 65536  # guest.py REPLY_LIMIT; a longer line is never parsed.
STDERR_LINE_LIMIT = 256  # Characters of the last stderr line kept.
# The only stdout event fields projected into transport.json, with their exact
# types. Everything else (inventory, args, detail, release_token, digests) is
# dropped; a string must be a short word and never token-shaped.
# R34-1: plus guest.py's RELEASE_TAGS, so a failed release names its syscall,
# path role (never a name), errno and whether the record was consumed, and the
# failure's wall_ns (guest CLOCK_REALTIME) to line up with host evidence.
PROGRESS_FIELDS = {"event": str, "sequence": int, "operation": str, "errno": (int, type(None)),
                   "stage": str, "step": str, "error": str, "syscall_success": bool,
                   "syscall": str, "role": str, "record_consumed": bool,
                   "payload_index": (int, type(None)), "wall_ns": int}
PROGRESS_WORD = re.compile(r"[A-Za-z0-9_.:-]{1,64}\Z")
TOKEN_SHAPED = re.compile(r"[0-9A-Fa-f]{32,}")
# s35: why a failure's or failed reply's guest monotonic_ns is null, so the
# record never invents a time.
MONOTONIC_NONE = "no {} event"
MONOTONIC_INVALID = "event carried no non-negative integer monotonic_ns"


def guest_monotonic_ns(event):
    """The event's guest CLOCK_MONOTONIC stamp (guest.py emit), else None.

    Only a non-negative int (never a bool, float or string) is copied; no
    other field of the event is read.
    """
    stamp = event.get("monotonic_ns")
    return stamp if type(stamp) is int and stamp >= 0 else None


class Refused(RuntimeError):
    pass


def unique(pairs):
    result = {}
    for key, value in pairs:
        if key in result:
            raise Refused("duplicate JSON key")
        result[key] = value
    return result


def read(path, bound=512 << 10):
    path = Path(path)
    if not path.is_absolute() or str(path) != os.path.normpath(path):
        raise Refused("clean absolute input path required")
    fd = os.open(path, os.O_RDONLY | os.O_NOFOLLOW | os.O_NONBLOCK)
    try:
        info = os.fstat(fd)
        if not stat.S_ISREG(info.st_mode) or info.st_size > bound:
            raise Refused("bounded regular input required")
        stream = os.fdopen(fd, "rb")
        fd = -1
        with stream:
            raw = stream.read(bound + 1)
    finally:
        if fd >= 0:
            os.close(fd)
    if len(raw) > bound:
        raise Refused("input size bound")
    return raw


def digest(raw):
    return hashlib.sha256(raw).hexdigest()


def canonical(value):
    return (json.dumps(value, sort_keys=True, separators=(",", ":"),
                       allow_nan=False) + "\n").encode()


def parse(raw):
    return json.loads(raw, object_pairs_hook=unique,
                      parse_constant=lambda _: (_ for _ in ()).throw(Refused("nonfinite JSON")))


def load(path):
    return parse(read(path))


def fsync_directory(path):
    fd = os.open(path, os.O_RDONLY | os.O_DIRECTORY | os.O_NOFOLLOW)
    try:
        os.fsync(fd)
    finally:
        os.close(fd)


def mkdir_durable(path):
    path.mkdir(mode=0o700)
    fsync_directory(path)
    fsync_directory(path.parent)


def check_output_parent(output):
    current = Path("/")
    for part in output.parent.parts[1:]:
        current /= part
        info = current.lstat()
        sticky_temporary = (current in {Path("/tmp"), Path("/var/tmp")} and
                            info.st_uid == 0 and info.st_mode & stat.S_ISVTX)
        if (not stat.S_ISDIR(info.st_mode) or info.st_uid not in {0, os.geteuid()} or
                (info.st_mode & 0o022 and not sticky_temporary)):
            raise Refused("output ancestors must exclude untrusted replacement")


def check_output_path(output):
    # OpenSSH expands tokens/environment and parses option whitespace before
    # ProxyCommand shell quoting. Refuse such characters in snapshot paths.
    text = os.fspath(output)
    if (not re.fullmatch(r"/[A-Za-z0-9_./-]+", text) or
            os.path.normpath(text) != text or text == "/"):
        raise Refused("output requires canonical absolute safe ASCII path [A-Za-z0-9_./-]")


def persist_bytes(path, raw, mode=0o600):
    pending = path.with_name(path.name + ".next")
    fd = os.open(pending, os.O_CREAT | os.O_EXCL | os.O_WRONLY, mode)
    with os.fdopen(fd, "wb") as stream:
        if stream.write(raw) != len(raw):
            raise OSError("short durable evidence write")
        stream.flush()
        os.fsync(stream.fileno())
    os.replace(pending, path)
    fsync_directory(path.parent)


def persist(path, value):
    persist_bytes(path, canonical(value))


def verified_bytes(path, expected, bound):
    raw = read(path, bound)
    if digest(raw) != expected:
        raise Refused("pinned input changed: " + str(path))
    return raw


def closed(value, names):
    if not isinstance(value, dict) or set(value) != set(names):
        raise Refused("closed input shape: " + ",".join(names))


def require_candidate(manifest_hash):
    if not isinstance(manifest_hash, str) or not HASH.fullmatch(manifest_hash):
        raise Refused("exact candidate manifest digest required")
    if manifest_hash in QUARANTINED:
        raise Refused("quarantined CGO-disabled FreeBSD daemon cannot admit native exporter; r24/s24/xz3 prerequisites pending")
    if manifest_hash in SUPERSEDED:
        # Each superseded digest lacks a fix the run needs (d44 lost-reply
        # arming, the r54 mount HELLO, the w54 failed-bind kill_sb fence, the
        # z54 pre-acquire VIEW_POLL answer, the 964 fixed-tag release wait, the
        # c64 SELinux LSM and the d64 per-domain fence, the y64 kernel,
        # daemon and exporter fixes, the l84 daemon's recall scope, ACK lane
        # and OBSERVE claim summary, the r84 p84 pressure hold, o84 QUERY
        # resume and q84 lease holders, the b94 x84 allocation-fence wait,
        # z84 unmount stop and 194 exited-issuer cleanup ALLOCATE, the 5a4
        # 1a4 bounded view wait and y94 early-DRAINED BLOCKED answer, the xc4
        # nc4 retried-cell base reuse instead of a transport fence, the xd4
        # oc4 ERROR mapping and bounded reply wait with the pc4 always-reply
        # exporter, the r15 z94 read-only OPEN and pinless volume root, the
        # r16 ie4 observation re-acquire after a recall, the r17 re4
        # BLOCKED back-off and te4 journal check, the r18 2f4 wait for a
        # not-yet-current grant and the je4/e84 recall scope, the r19 vf4
        # setattr kill bits and wf4 recall scope, the r20 1h4 busy-round
        # wait and BLOCKED re-check and the xf4 view advance, the r21 tj4
        # mmapped-only cacheless test, sj4 ancestor walk and 9h4 bootstrap
        # EAGAIN retry, the second r21 rebuild's s64 hfs_fdattr, hh4
        # ABANDON, dh4 drain exemption, vj4 own-lease recall and wj4 mmapped
        # mark end, the r22 6m4 cross-session retire before ENOSPC, the r23
        # km4 BLOCKED answer to a held VIEW_RETIRE, the r24 9n4 retry after
        # a concurrent retire round, the r25 gn4 release ticket before the
        # grant, view retirement under charge pressure and per-credential
        # VIEW_RETIRE check, the r26 hp4 per-ticket VIEW_RETIRE rule, the
        # r27 zp4 READDIR directory attributes, the r28 3q4/5q4 advance
        # retry and 1q4/7q4 TERMINAL/IO READDIR refusal, the r29 8r4
        # returned completion slots, kt4/et4 cleanup reserves, at4 PATH
        # tokens, jt4 lock-owner recycling and br4 UNAVAILABLE answer, or
        # the r30 ou4 DRAIN_WRITE resume under QUERY, bu4 poll retry, bt4
        # dentry rule and ct4 family release, the r31 1y4 one-shot tick,
        # the r32 by4/cy4 probe diagnostics and retry, the r35 225
        # Reserve hold evidence and 825 probe keepalive, the r38 a25
        # pod kernel config and z25 eagain-exit line, or the r39 w35
        # fence of a silent observer in a recall and x35 lease summary, or
        # the d45 c45/f45 recall timing records and g45 State hashing cut);
        # the comment at
        # SUPERSEDED says which.
        raise Refused("superseded xz3 candidate: use the d45 rebuild (88f79061; d44 lost reply, r54 mount HELLO, w54 kill_sb, z54 VIEW_POLL, 964 fixed tag, c64 SELinux, d64 domain fence, y64 kernel/daemon/exporter, l84 recall/OBSERVE claims, r84 pressure hold/QUERY resume/lease holders, b94 fence wait/unmount stop/exited cleanup, 5a4 bounded view wait/early DRAINED, xc4 retried-cell base without transport fence, xd4 ERROR reasons/bounded reply wait/always-reply exporter, r15 read-only OPEN/pinless root, r16 observation re-acquire after recall, r17 BLOCKED back-off/incremental journal check, r18 not-yet-current grant wait/recall scope, r19 setattr kill bits/unleased recall scope, r20 busy retirement round/view advance, r21 mmapped-only cacheless test/ancestor walk/bootstrap EAGAIN retry, first r21 rebuild 1428d4db without s64/hh4 ABANDON/dh4/vj4/wj4, second r21 rebuild f21450ec without the 6m4 cross-session retire before ENOSPC, r22 rebuild 2c85b230 without the km4 BLOCKED answer to a held VIEW_RETIRE, r23 rebuild 21c49a55 without the 9n4 retry after a concurrent retire round, r24 rebuild c9500232 without the gn4 release ticket before the grant/view retirement under charge pressure/per-credential VIEW_RETIRE check, r25 rebuild a3eac923 without the hp4 per-ticket VIEW_RETIRE rule, r26 rebuild 80cd01bb without the zp4 READDIR directory attributes, r27 rebuild 63b9060b without the 3q4/5q4 advance retry and the 1q4/7q4 TERMINAL/IO READDIR refusal, r28 rebuild 86bc0cb7 without the 8r4 returned completion slots/kt4 cleanup reserves/at4 PATH tokens/jt4 lock-owner recycling/br4 UNAVAILABLE answer, r29 rebuild f4669d5f without the ou4 DRAIN_WRITE resume under QUERY/bu4 poll retry/bt4 dentry rule/ct4 family release, r30 rebuild 3b349df5 without the 1y4 one-shot tick, r31 rebuild b30c2d27 without the by4/cy4 probe diagnostics and retry, r32 rebuild 349e7ec8 without the 225 Reserve hold evidence and the 825 probe keepalive, r35 rebuild 9d4d5af8 without the a25 pod kernel config (bpf, cgroup BPF) and the z25 eagain-exit line, r38 rebuild 8a8770b9 without the w35 recall fence of a silent observer (R38-3) and the x35 lease summary, r39 rebuild 9cd7f951 without the c45/f45 recall timing records and the g45 State hashing cut)")
    if manifest_hash not in ADMITTED:
        # Fail closed: an unknown digest is not a qualified candidate.
        raise Refused("candidate manifest is not the pinned admitted xz3 candidate")
    # Pinning is not native qualification. Actual artifact admission, installed
    # observations and root's completed setup remain separate gates.


def require_fd_attr(manifest_hash):
    """An admitted candidate whose guest, exporter and daemon all carry s64.

    Shared by the batch plan's `fd_attr` and the bootstrap plan's
    `fd_attr_candidate_sha256` (bootstrap.py), so both refuse an older
    candidate the same way before anything is mounted or dispatched. This
    only says the named digest carries s64; that the run's guest kernel,
    daemon and exporter are that candidate's is bootstrap.py's
    check_fd_attr_candidate, and that the batch names the same one is
    fill_plan.py's (nl4).
    """
    require_candidate(manifest_hash)
    if manifest_hash not in FD_ATTR:
        raise Refused("hfs_fdattr needs a candidate with the s64 guest kernel, lib9p exporter and "
                      "daemon; this candidate predates s64 (omit fd_attr to mount without it)")


def pinned_sources(plan):
    """Pinned original input paths: name -> (path, sha256, bound)."""
    sources = {"ssh": (plan["ssh"]["path"], plan["ssh"]["sha256"], 16 << 20),
               "probe.py": (GUEST, plan["probe_sha256"], 512 << 10)}
    for name in ["host", "guest"]:
        sources[name + "-known_hosts"] = (plan[name]["known_hosts"],
                                          plan[name]["known_hosts_sha256"], 65536)
    # z15: the earlier runs' evidence is a pinned input like any other, so it
    # is staged with the run and rechecked on every reopen.
    for item in plan.get("resumed", []):
        for kind in ["plan", "state"]:
            sources["resumed-" + item["case"] + "-" + kind + ".json"] = (
                item[kind]["path"], item[kind]["sha256"], RESUMED_STATE_LIMIT)
    # x45: a T5 run plan's companion record is staged and rechecked the same way.
    if "companion" in plan:
        sources[COMPANION_INPUT] = (plan["companion"]["path"], plan["companion"]["sha256"],
                                    COMPANION_RECORD_LIMIT)
    return sources


def validate(plan):
    """Static plan checks, then one verified read of every pinned input."""
    validate_shape(plan)
    inputs = {}
    for name, (path, expected, bound) in pinned_sources(plan).items():
        if name != COMPANION_INPUT:
            inputs[name] = verified_bytes(path, expected, bound)
            continue
        try:  # x45: fail closed with the reason, before any window opens.
            inputs[name] = verified_bytes(path, expected, bound)
        except (OSError, Refused) as failure:
            raise Refused("T5 run plan: companion record missing, unreadable or changed (" +
                          str(failure) + "); refused before any window opens") from None
    inputs["probe.py"].decode("utf-8")
    for name in ["host", "guest"]:
        check_pin(inputs[name + "-known_hosts"], plan[name])
    # x45 first: the companion record names the differing field, which the
    # more general check_resumed refusal does not.
    if "companion" in plan:
        check_companion(plan, inputs[COMPANION_INPUT])
    for item in plan.get("resumed", []):
        check_resumed(plan, item, inputs["resumed-" + item["case"] + "-plan.json"],
                      inputs["resumed-" + item["case"] + "-state.json"])
    return inputs


def key_fingerprint(encoded):
    """OpenSSH SHA256 fingerprint of one base64 ssh-ed25519 public key blob."""
    try:
        blob = base64.b64decode(encoded, validate=True)
    except binascii.Error:
        raise Refused("pinned host key is not base64") from None
    # Wire format: string "ssh-ed25519", then string of the 32-byte key; no more.
    if len(blob) != 51 or not blob.startswith(b"\0\0\0\x0bssh-ed25519\0\0\0\x20"):
        raise Refused("pinned host key is not one ssh-ed25519 key")
    return "SHA256:" + base64.b64encode(hashlib.sha256(blob).digest()).decode().rstrip("=")


def check_pin(raw, target):
    """Pin file content: exactly `ALIAS,ADDRESS ssh-ed25519 KEY` of the reviewed key.

    The plan hash only binds bytes; this binds them to the reviewed host
    identity. The alias serves the controller's HostKeyAlias lookup, the
    address the runtime observer's plain `root@ADDRESS` lookup. A retired
    address, a second line or a different key refuses.
    """
    try:
        lines = [line for line in raw.decode("ascii").splitlines()
                 if line.strip() and not line.startswith("#")]
    except UnicodeDecodeError:
        raise Refused("pinned host key file must be ASCII") from None
    expected = target["alias"] + "," + target["address"]
    fields = lines[0].split(" ") if len(lines) == 1 else []
    if len(fields) != 3 or fields[0] != expected or fields[1] != "ssh-ed25519":
        raise Refused("pin file must hold exactly one line: " + expected + " ssh-ed25519 KEY")
    if key_fingerprint(fields[2]) != HOST_KEYS[target["alias"]]:
        raise Refused("pinned host key differs from reviewed " + target["alias"] + " fingerprint")


def validate_shape(plan):
    optional = [name for name in OPTIONAL_PLAN_FIELDS if isinstance(plan, dict) and name in plan]
    closed(plan, PLAN_FIELDS + optional)
    require_candidate(plan["candidate_manifest_sha256"])
    if "fd_attr" in plan:
        if plan["fd_attr"] is not True:
            raise Refused("fd_attr must be true; omit it to mount without hfs_fdattr")
        require_fd_attr(plan["candidate_manifest_sha256"])
    if plan["version"] != VERSION or not re.fullmatch(r"[a-z0-9][a-z0-9-]{0,23}", plan["run_id"]):
        raise Refused("batch version/run ID")
    # plan["seconds"] caps every single SSH dispatch (see dispatch_seconds).
    if (type(plan["seconds"]) is not int or
            not PLAN_SECONDS_MIN <= plan["seconds"] <= PLAN_SECONDS_MAX):
        raise Refused("per-dispatch deadline cap %d..%d seconds" % (PLAN_SECONDS_MIN, PLAN_SECONDS_MAX))
    closed(plan["ssh"], ["path", "sha256"])
    if not HASH.fullmatch(plan["installed_manifest_sha256"]):
        raise Refused("probe/installed-manifest pin")
    for name in ["host", "guest"]:
        target = plan[name]
        closed(target, ["address", "alias", "user", "known_hosts", "known_hosts_sha256"])
        if (str(ipaddress.IPv4Address(target["address"])) != target["address"] or
                not re.fullmatch(r"[a-z0-9_.-]{1,128}", target["alias"]) or
                not re.fullmatch(r"[a-z_][a-z0-9_-]{0,31}", target["user"])):
            raise Refused("explicit pinned SSH target")
    validate_targets(plan)
    validate_requests(plan)
    validate_diagnostic(plan)
    validate_companion(plan)


def validate_diagnostic(plan):
    """The plan's `diagnostic` (h45) or None when absent.

    Present: exactly {"name", "reason"}, a name from DIAGNOSTICS, a printable
    reason of at most 512 characters, and T5 mapped-pressure in the same
    plan's `deferred`, so the plan itself declares T5 not run. A plan that also
    resumes earlier cases refuses (h45 default, fail closed): a diagnostic run
    measures its own T1-T4, never credited ones.
    """
    if "diagnostic" not in plan:
        return None
    value = plan["diagnostic"]
    closed(value, DIAGNOSTIC_PLAN_FIELDS)
    name, reason = value["name"], value["reason"]
    if not isinstance(name, str) or name not in DIAGNOSTICS:
        raise Refused("unknown diagnostic: " + repr(name))
    if (not isinstance(reason, str) or not reason.strip() or not reason.isprintable() or
            len(reason) > DEFERRAL_REASON_LIMIT):
        raise Refused("diagnostic needs a printable reason of at most 512 characters")
    if "mapped-pressure" not in validate_deferred(plan):
        raise Refused("a diagnostic plan must defer mapped-pressure: the diagnostic is never T5")
    if "resumed" in plan:
        raise Refused("a diagnostic plan may not resume earlier cases")
    return value


def is_t5_run(plan):
    """x45: a T5 run plan resumes every planned case but T5 and dispatches only T5."""
    return "resumed" in plan and dispatched_cases(plan) == T5_RUN_CASES


def validate_companion(plan):
    """Static x45 shape: `companion` exactly on a T5 run plan, as {path, sha256}."""
    if not is_t5_run(plan):
        if "companion" in plan:
            raise Refused("companion record only on a T5 run plan (T1-T4 resumed, only "
                          "mapped-pressure dispatched)")
        return
    if "companion" not in plan:
        raise Refused("T5 run plan needs the companion run's record (companion: {path, sha256}, "
                      "from fill_plan.py batch --companion-record); refused before any window opens")
    closed(plan["companion"], ["path", "sha256"])
    if not isinstance(plan["companion"]["path"], str) or not isinstance(plan["companion"]["sha256"], str) or \
            not HASH.fullmatch(plan["companion"]["sha256"]):
        raise Refused("companion record needs a path and its exact SHA256")


def request_limits():
    """x45: this controller's request limits, by name (REQUEST_LIMIT_NAME)."""
    def integral(value):
        if isinstance(value, (list, tuple)):
            return all(integral(item) for item in value)
        if isinstance(value, dict):
            return all(isinstance(key, str) and integral(item) for key, item in value.items())
        return type(value) is int

    def plain(value):
        if isinstance(value, (list, tuple)):
            return [plain(item) for item in value]
        if isinstance(value, dict):
            return {key: plain(item) for key, item in sorted(value.items())}
        return value
    return {name: plain(value) for name, value in sorted(globals().items())
            if REQUEST_LIMIT_NAME.fullmatch(name) and integral(value)}


def companion_record_shape(record):
    """A companion record's closed shape (x45); refuses a diagnostic one."""
    closed(record, COMPANION_FIELDS)
    if record["version"] != COMPANION_VERSION:
        raise Refused("companion record version is not " + COMPANION_VERSION)
    if record["diagnostic"] is not False:
        raise Refused("companion record is of a diagnostic run: its cases are never T5 resume credit")
    for key in ["plan_sha256", "candidate_manifest_sha256", "installed_manifest_sha256", "probe_sha256"]:
        if not isinstance(record[key], str) or not HASH.fullmatch(record[key]):
            raise Refused("companion record " + key + " is not SHA256 hex")
    if type(record["fd_attr"]) is not bool or not isinstance(record["request_limits"], dict) or \
            not isinstance(record["run_id"], str):
        raise Refused("companion record fd_attr/request_limits/run_id malformed")
    return record


def check_companion(plan, raw):
    """x45: the T5 run plan matches its companion run's record, field by field."""
    try:
        record = companion_record_shape(parse(raw))
    except ValueError:
        raise Refused("companion record is not JSON") from None
    for item in plan["resumed"]:
        if item["run_id"] != record["run_id"] or item["plan"]["sha256"] != record["plan_sha256"]:
            raise Refused("T5 run plan: resumed " + item["case"] + " is not credited from the companion "
                          "run " + record["run_id"] + " and plan " + record["plan_sha256"])
    differ = [key for key in SAME_CANDIDATE if record[key] != plan[key]]
    if record["fd_attr"] is not ("fd_attr" in plan):
        differ.append("fd_attr")
    limits = request_limits()
    if record["request_limits"] != limits:
        names = sorted(name for name in set(limits) | set(record["request_limits"])
                       if limits.get(name) != record["request_limits"].get(name))
        differ.append("request_limits (" + ", ".join(names) + ")")
    if differ:
        raise Refused("T5 run plan differs from the companion run's record in " + ", ".join(differ) +
                      ": the T1-T4 credit is void; refused before any window opens")
    return record


def validate_targets(plan):
    """Only the IQ primaries; a retired alias refuses with its reason, not silently."""
    for name, expected in TARGETS.items():
        address = plan[name]["address"]
        if address in RETIRED:
            primary = TARGETS[RETIRED[address]]
            raise Refused("pre-migration address " + address + " of " + primary[1] +
                          " is a retained alias only; plans name the primary " + primary[0])
        if (address, plan[name]["alias"], plan[name]["user"]) != expected:
            raise Refused("only the recorded f3/standalone Rocky lab path is in scope")


def validate_deferred(plan):
    """The declared deferrals' case names, canonical order; [] when absent.

    Absent means nothing is deferred. A present list must be non-empty (an
    empty one would be a second digest for the same five-case plan), name each
    DEFERRABLE case at most once in CASES order and give each a reason.
    """
    if "deferred" not in plan:
        return []
    deferred = plan["deferred"]
    if not isinstance(deferred, list) or not deferred:
        raise Refused("deferred must be a non-empty list; omit it to defer nothing")
    names = []
    for item in deferred:
        closed(item, ["case", "reason"])
        name, reason = item["case"], item["reason"]
        if not isinstance(name, str) or name not in CASES:
            raise Refused("unknown deferred case: " + repr(name))
        if name in names:
            raise Refused("duplicate deferred case: " + name)
        if name not in DEFERRABLE:
            raise Refused("case may not be deferred: " + name + " (only " +
                          ", ".join(sorted(DEFERRABLE)) + ", per q64)")
        if (not isinstance(reason, str) or not reason.strip() or not reason.isprintable() or
                len(reason) > DEFERRAL_REASON_LIMIT):
            raise Refused("deferred case needs a printable reason of at most 512 characters: " + name)
        names.append(name)
    if names != [case for case in CASES if case in names]:
        raise Refused("deferred cases must follow the canonical case order")
    return names


def validate_resumed(plan):
    """The resumed case names (z15), a leading prefix of the planned cases; [] when absent.

    Static shape only; check_resumed reads the pinned earlier evidence. A
    present list must be non-empty (an empty one would be a second digest for
    the same plan). Only a leading prefix may be resumed: the run continues at
    the first planned case not yet released, so no case is skipped and a
    deferred case can never be credited.
    """
    if "resumed" not in plan:
        return []
    resumed = plan["resumed"]
    if not isinstance(resumed, list) or not resumed:
        raise Refused("resumed must be a non-empty list; omit it to resume nothing")
    names = []
    for item in resumed:
        closed(item, RESUMED_FIELDS)
        if not isinstance(item["run_id"], str) or not re.fullmatch(r"[a-z0-9][a-z0-9-]{0,23}", item["run_id"]) \
                or item["run_id"] == plan["run_id"]:
            raise Refused("resumed run ID must name an earlier run, not this one: " + repr(item["run_id"]))
        for kind in ["plan", "state"]:
            closed(item[kind], ["path", "sha256"])
            if not isinstance(item[kind]["path"], str) or not isinstance(item[kind]["sha256"], str) or \
                    not HASH.fullmatch(item[kind]["sha256"]):
                raise Refused("resumed case needs the exact plan/state digest of its earlier run")
        names.append(item["case"])
    if names != planned_cases(plan)[:len(names)]:
        raise Refused("resumed cases must be a leading prefix of the planned cases " +
                      repr(planned_cases(plan)) + ", each once: " + repr(names))
    return names


def check_resumed(plan, item, plan_raw, state_raw):
    """The pinned earlier run dispatched and released `item`'s case, same candidate."""
    case, run_id = item["case"], item["run_id"]
    earlier = parse(plan_raw)
    validate_shape(earlier)
    if earlier["run_id"] != run_id:
        raise Refused("resumed " + case + " names run " + run_id + " but the pinned plan is of run " +
                      earlier["run_id"])
    if any(earlier[key] != plan[key] for key in SAME_CANDIDATE) or ("fd_attr" in earlier) != ("fd_attr" in plan):
        raise Refused("resumed " + case + ": run " + run_id + " is not the same candidate, installed "
                      "manifest, probe and fd_attr as this plan")
    if case not in [request["case"] for request in earlier["requests"]]:
        raise Refused("resumed run " + run_id + " did not dispatch " + case +
                      "; name the run that released it")
    state = parse(state_raw)
    if not isinstance(state, dict) or state.get("version") != VERSION or \
            state.get("plan_sha256") != item["plan"]["sha256"] or not isinstance(state.get("cases"), list):
        raise Refused("resumed " + case + ": run " + run_id + "'s state is not of the pinned plan")
    # h45: a diagnostic run's cases never become resume credit (fail closed:
    # a diagnostic entry in its state, or a plan that opted into one).
    if "diagnostic" in state or "diagnostic" in earlier:
        raise Refused("resumed " + case + ": run " + run_id + " is a diagnostic run; "
                      "its cases are never resume credit")
    found = [entry for entry in state["cases"] if isinstance(entry, dict) and entry.get("name") == case]
    release = found[0].get("release") if len(found) == 1 else None
    if (len(found) != 1 or found[0].get("state") != "released" or not isinstance(release, dict) or
            release.get("payload") != "released" or release.get("syscall_success") is not True or
            not HASH.fullmatch(str(found[0].get("correlation_sha256"))) or
            not HASH.fullmatch(str(release.get("stdout_sha256")))):
        raise Refused("resumed " + case + " was not released in run " + run_id)
    return {"case": case, "run_id": run_id, "plan_sha256": item["plan"]["sha256"],
            "state_sha256": item["state"]["sha256"], "correlation_sha256": found[0]["correlation_sha256"],
            "release_stdout_sha256": release["stdout_sha256"]}


def resumed_record(plan, inputs):
    """Which earlier run released each resumed case, from the verified inputs."""
    return [check_resumed(plan, item, inputs["resumed-" + item["case"] + "-plan.json"],
                          inputs["resumed-" + item["case"] + "-state.json"])
            for item in plan.get("resumed", [])]


def dispatched_cases(plan):
    """The cases this run dispatches: the planned ones minus the resumed prefix."""
    return planned_cases(plan)[len(plan.get("resumed", [])):]


def session_identity(plan):
    """The run's guest identity: the first request's, or `session` when all are resumed."""
    if plan["requests"]:
        return {key: value for key, value in plan["requests"][0].items()
                if key not in {"version", "case", "seconds"}}
    return dict(plan["session"])


def planned_cases(plan):
    """The cases a validated plan runs: CASES minus its deferrals, in order."""
    deferred = [item["case"] for item in plan.get("deferred", [])]
    return [case for case in CASES if case not in deferred]


def deferral_record(plan):
    """What every state, status and check output repeats about the deferral.

    A resuming plan (z15) adds which earlier run releases each resumed case;
    a plan without `resumed` keeps exactly the earlier output.
    """
    record = {"cases_planned": planned_cases(plan), "deferred": plan.get("deferred", [])}
    if "resumed" in plan:
        record["resumed"] = [{"case": item["case"], "run_id": item["run_id"]} for item in plan["resumed"]]
    if "diagnostic" in plan:
        # h45: a diagnostic plan's run never counts for zq3, dispatched or not.
        record["diagnostic_plan"] = dict(plan["diagnostic"])
        record["zq3_counts"] = False
    return record


def validate_requests(plan):
    """Exactly CASES minus the declared deferrals and the resumed prefix, one
    shared identity, in order."""
    planned = [case for case in CASES if case not in validate_deferred(plan)]
    # h45: a diagnostic is dispatched only by `diagnose`, never as a request.
    for request in plan["requests"] if isinstance(plan["requests"], list) else []:
        if isinstance(request, dict) and ("diagnostic" in request or request.get("case") in DIAGNOSTICS or
                                          request.get("version") == DIAGNOSTIC_VERSION):
            raise Refused("plan requests may not name a diagnostic; use the diagnostic key and diagnose")
    if not planned:
        raise Refused("empty syscall batch: at least one case must run")
    expected = planned[len(validate_resumed(plan)):]
    requests = plan["requests"]
    if (plan["guest"]["user"] != "root" or not isinstance(requests, list) or
            len(requests) != len(expected)):
        raise Refused("trusted-root exact five-case syscall batch minus declared deferrals")
    # z15: `session` carries the identity exactly when no request does.
    if ("session" in plan) != (not expected):
        raise Refused("session only, and then required, when every planned case is resumed")
    original = None
    if "session" in plan:
        closed(plan["session"], SESSION_FIELDS + (["fd_attr"] if "fd_attr" in plan else []))
        validate_request(plan, {**plan["session"], "version": "homelabfs-retained9p-syscalls/1",
                                "case": planned[0], "seconds": REQUEST_SECONDS_MIN}, None)
    for request in requests:
        original = validate_request(plan, request, original)
    # A missing case without its declaration refuses here (or on the length
    # above): a case is never dropped silently.
    if [request["case"] for request in requests] != expected:
        raise Refused("exact ordered syscall cases required (CASES minus declared deferrals and resumed cases)")


def validate_request(plan, request, original):
    """One case request of the batch; returns its boot/provider/mount identity."""
    if len(canonical(request)) > REQUEST_LIMIT:
        raise Refused("guest request exceeds 16KiB wire bound")
    # bl4: a request carries `"fd_attr": true` exactly when the plan does; the
    # release and step requests are built from these, so they carry it too.
    fd_attr = "fd_attr" in plan
    closed(request, REQUEST_FIELDS + (["fd_attr"] if fd_attr else []))
    if fd_attr and request["fd_attr"] is not True:
        raise Refused("request fd_attr must be true, as the plan's")
    if (request.get("run_id") != plan["run_id"] or
            request.get("version") != "homelabfs-retained9p-syscalls/1" or
            request.get("manifest_sha256") != plan["installed_manifest_sha256"] or
            type(request["seconds"]) is not int or
            not REQUEST_SECONDS_MIN <= request["seconds"] <= REQUEST_SECONDS_MAX):
        raise Refused("case differs from exact batch")
    identity = {key: value for key, value in request.items() if key not in {"case", "seconds"}}
    if original is not None and original != identity:
        raise Refused("boot/provider/mount identity changes within batch")
    if len(request["mounts"]) != 2:
        raise Refused("two exact independent domain rows required")
    for i, mount in enumerate(request["mounts"]):
        closed(mount, ["path", "tag", "mount_id", "session"])
        if mount["path"] != "/var/tmp/hfs-zq3-" + plan["run_id"] + "/m" + str(i):
            raise Refused("mount path outside exact run")
        if type(mount["mount_id"]) is not int or mount["mount_id"] <= 0:
            raise Refused("actual positive mount ID required")
    for field in ["path", "tag", "mount_id", "session"]:
        if request["mounts"][0][field] == request["mounts"][1][field]:
            raise Refused("duplicate independent mount/domain identity")
    return identity


def plan_snapshot(path, expected_hash=None):
    # One open supplies the bytes parsed, validated, hashed and later persisted.
    raw = read(path)
    if expected_hash is not None and digest(raw) != expected_hash:
        raise Refused("exact batch plan digest differs")
    plan = parse(raw)
    return raw, plan, validate(plan)


def stage_inputs(output, inputs):
    # New private directory and nonwritable files exclude changes to original
    # paths. Administrative replacement inside this owned root is not allowed.
    directory = output / "inputs"
    mkdir_durable(directory)
    for name, raw in inputs.items():
        persist_bytes(directory / name, raw, 0o500 if name == "ssh" else 0o400)
    fsync_directory(directory)
    return directory


def ssh_base(target, inputs, name):
    return [str(inputs / "ssh"), "-F", "/dev/null", "-T",
            "-oBatchMode=yes", "-oStrictHostKeyChecking=yes",
            "-oGlobalKnownHostsFile=/dev/null",
            "-oUserKnownHostsFile=" + str(inputs / (name + "-known_hosts")),
            "-oHostKeyAlias=" + target["alias"],
            "-oUpdateHostKeys=no", "-oControlMaster=no", "-oControlPath=none",
            "-oConnectTimeout=5", "-oServerAliveInterval=%d" % KEEPALIVE_INTERVAL,
            "-oServerAliveCountMax=%d" % KEEPALIVE_COUNT,
            "-oClearAllForwardings=yes", "-oForwardAgent=no"]


def invocation(plan, inputs, probe_bytes):
    host, guest = plan["host"], plan["guest"]
    jump = ssh_base(host, inputs, "host") + ["-W", guest["address"] + ":22", "--",
                                  host["user"] + "@" + host["address"]]
    return ssh_base(guest, inputs, "guest") + ["-oProxyCommand=" + shlex.join(jump), "--",
                                   guest["user"] + "@" + guest["address"],
                                   "python3 -I -c " + shlex.quote(probe_bytes.decode("utf-8"))]


def project_progress(event):
    """Token-free projection of one guest event: PROGRESS_FIELDS only.

    guest.py reports progress and the release token on the same stdout, so
    the token-free record is this projection, never a copy of the line. A
    value of the wrong type, or a string that is not a short word or is
    token-shaped, is dropped.
    """
    projected = {}
    for name, kinds in PROGRESS_FIELDS.items():
        value = event.get(name, None)
        if name not in event or type(value) not in (kinds if isinstance(kinds, tuple) else (kinds,)):
            continue
        if isinstance(value, str) and (not PROGRESS_WORD.fullmatch(value) or TOKEN_SHAPED.search(value)):
            continue
        projected[name] = value
    return projected


def signal_name(code):
    """The signal that ended a child (negative returncode), else None.

    A signal number with no Signals member (an unnamed real-time signal) is
    recorded by number, so naming it can never fail a dispatch's evidence.
    """
    if code is None or code >= 0:
        return None
    try:
        return signal.Signals(-code).name
    except ValueError:
        return str(-code)


def redact(text, limit):
    """Printable, token-free and bounded: for stderr lines and error messages."""
    text = "".join(c if c.isprintable() else "?" for c in text)
    return TOKEN_SHAPED.sub("<redacted>", text)[:limit]


class Progress:
    """Counts the guest's stdout events and keeps the last one's projection.

    Fed with the same chunks that go to stdout.log; keeps no stdout bytes
    beyond the current partial line (bounded by PROGRESS_LINE_LIMIT).
    """

    def __init__(self):
        self.pending, self.skipping = b"", False
        self.events, self.last, self.first_ns, self.last_ns = 0, None, None, None
        # R34-1: the terminal follows a failure, so last alone hides it.
        self.failure, self.failed_reply = None, None
        # s35: each one's own guest monotonic_ns, set with it (None if absent).
        self.failure_ns, self.failed_reply_ns = None, None

    def feed(self, chunk):
        lines = (self.pending + chunk).split(b"\n")
        self.pending = lines.pop()
        for line in lines:
            skipped, self.skipping = self.skipping, False
            self.line(None if skipped or len(line) > PROGRESS_LINE_LIMIT else line)
        if len(self.pending) > PROGRESS_LINE_LIMIT:
            self.pending, self.skipping = b"", True

    def line(self, raw):
        """One complete stdout line; None for one too long to parse."""
        self.events += 1
        try:
            event = json.loads(raw) if raw is not None else None
        except Exception:  # Diagnostics only: a bad line must never end a dispatch.
            event = None
        if not isinstance(event, dict):
            self.last = {"event": "<unparsed>"}
            return
        self.last = project_progress(event)
        kind = event.get("event")
        if kind == "failure":
            self.failure, self.failure_ns = self.last, guest_monotonic_ns(event)
        elif kind == "reply" and event.get("errno") not in (0, None):
            self.failed_reply, self.failed_reply_ns = self.last, guest_monotonic_ns(event)
        stamp = event.get("monotonic_ns")
        if type(stamp) is int:
            self.first_ns = stamp if self.first_ns is None else self.first_ns
            self.last_ns = stamp

    def monotonic_absent(self):
        """Why each null *_monotonic_ns is null; a stamped one has no entry."""
        absent = {}
        for name, kind, event, stamp in [("last_failed_reply", "failed reply", self.failed_reply,
                                          self.failed_reply_ns),
                                         ("last_failure", "failure", self.failure, self.failure_ns)]:
            if stamp is None:
                absent[name] = MONOTONIC_NONE.format(kind) if event is None else MONOTONIC_INVALID
        return absent


class Transport:
    """One local SSH child: logs, selector pump, stop and transport.json."""

    def __init__(self, output):
        self.output, self.process, self.streams = output, None, {}
        self.counts = {"stdout": 0, "stderr": 0}
        self.progress, self.stderr_tail = Progress(), b""
        self.dispatched = self.ended = self.last_output = None
        self.failure, self.killed = None, None

    def open_logs(self):
        # Empty log files and their directory entries must be durable before
        # a child can run; a durable dispatch intent must not refer to lost logs.
        for name in self.counts:
            fd = os.open(self.output / (name + ".log"), os.O_CREAT | os.O_EXCL | os.O_WRONLY, 0o600)
            self.streams[name] = os.fdopen(fd, "wb", buffering=0)
            os.fsync(self.streams[name].fileno())
        fsync_directory(self.output)

    def spawn(self, argv):
        self.dispatched = time.monotonic()
        self.process = subprocess.Popen(argv, stdin=subprocess.PIPE, stdout=subprocess.PIPE,
                                        stderr=subprocess.PIPE, start_new_session=True, bufsize=0)

    def pump(self, payload, deadline):
        """Send the request and drain both streams until EOF or `deadline`."""
        process = self.process
        with selectors.DefaultSelector() as selector:
            offset = 0
            os.set_blocking(process.stdin.fileno(), False)
            selector.register(process.stdin, selectors.EVENT_WRITE, "stdin")
            for name in self.counts:
                source = getattr(process, name)
                os.set_blocking(source.fileno(), False)
                selector.register(source, selectors.EVENT_READ, name)
            while selector.get_map():
                remaining = deadline - time.monotonic()
                if remaining <= 0:
                    raise TimeoutError("local SSH/case deadline; remote state uncertain")
                for key, _ in selector.select(min(remaining, 0.25)):
                    if key.data == "stdin":
                        offset = self.send(selector, key, payload, offset)
                    else:
                        self.receive(selector, key)

    def send(self, selector, key, payload, offset):
        try:
            written = os.write(key.fd, payload[offset:offset + 4096])
        except BlockingIOError:
            return offset
        if written <= 0:
            raise BrokenPipeError("request delivery stopped; remote state uncertain")
        offset += written
        if offset == len(payload):
            selector.unregister(self.process.stdin)
            self.process.stdin.close()
        return offset

    def receive(self, selector, key):
        try:
            chunk = os.read(key.fd, 65536)
        except BlockingIOError:
            return
        if not chunk:
            selector.unregister(key.fileobj)
            return
        name = key.data
        self.counts[name] += len(chunk)
        if self.counts[name] > STREAM_LIMIT:
            raise Refused("required evidence exceeded stream cap; remote state uncertain")
        if self.streams[name].write(chunk) != len(chunk):
            raise OSError("short controller evidence write; remote state uncertain")
        self.last_output = time.monotonic()
        if name == "stdout":
            self.progress.feed(chunk)
        else:
            self.stderr_tail = (self.stderr_tail + chunk)[-4096:]

    def stop(self):
        """After a failure: end the LOCAL SSH child only. No remote kill command."""
        process = self.process
        if process is None or process.poll() is not None:
            return
        for sent in [signal.SIGTERM, signal.SIGKILL]:
            try:
                os.killpg(process.pid, sent)
                self.killed = sent
            except ProcessLookupError:
                pass
            try:
                process.wait(timeout=2)
                return
            except subprocess.TimeoutExpired:
                if sent == signal.SIGKILL:
                    raise

    def close(self):
        if self.failure is not None:
            self.stop()
        if self.process is not None:
            self.ended = time.monotonic()
            if not self.process.stdin.closed:
                self.process.stdin.close()
        for stream in self.streams.values():
            os.fsync(stream.fileno())
            stream.close()
        fsync_directory(self.output)
        if self.process is not None:
            for name in ["stdout", "stderr"]:
                getattr(self.process, name).close()
        if self.streams:
            self.write_evidence()

    def write_evidence(self):
        """transport.json beside the logs; on a failure path it never masks the failure.

        After a clean exit a failed write raises, so the dispatch fails closed:
        its case stays uncertain (never replayed) rather than completing
        without its transport evidence.
        """
        try:
            persist(self.output / "transport.json", self.evidence())
        except OSError:
            if self.failure is None:
                raise

    def evidence(self):
        code = self.process.returncode if self.process is not None else None
        seconds = (lambda since: None if since is None or self.ended is None
                   else round(self.ended - since, 3))
        lines = [line for line in self.stderr_tail.decode("utf-8", "replace").splitlines() if line.strip()]
        guest = self.progress
        failure = self.failure
        return {"version": TRANSPORT_VERSION,
                "outcome": ("exited" if failure is None else
                            "timeout" if isinstance(failure, TimeoutError) else "error"),
                "error": None if failure is None else redact(
                    type(failure).__name__ + ": " + str(failure), 512),
                "returncode": code,
                "signal": signal_name(code),
                "killed_by_controller": self.killed is not None,
                # OpenSSH's own error exit, a lost transport included; guest.py exits 0 or 1.
                "ssh_error_exit": code == 255,
                "seconds_dispatch_to_end": seconds(self.dispatched),
                "seconds_silent_before_end": seconds(self.last_output or self.dispatched),
                "stderr_last_line": redact(lines[-1], STDERR_LINE_LIMIT) if lines else "",
                "bytes": dict(self.counts), "stdout_events": guest.events,
                "last_progress": guest.last,
                "last_failure": guest.failure,
                "last_failed_reply": guest.failed_reply,
                # s35: guest CLOCK_MONOTONIC of those two events, to time a
                # guest errno against a recall without opening stdout.log.
                "last_failure_monotonic_ns": guest.failure_ns,
                "last_failed_reply_monotonic_ns": guest.failed_reply_ns,
                "monotonic_ns_absent": guest.monotonic_absent(),
                "guest_seconds_first_to_last_event": (
                    None if guest.first_ns is None else (guest.last_ns - guest.first_ns) / 1e9),
                "keepalive": {"interval_seconds": KEEPALIVE_INTERVAL, "count_max": KEEPALIVE_COUNT}}


def bounded_child(argv, request, output, seconds):
    """Bound streams while running; timeout kills only local SSH, never remote VM.

    Any lost transport/timeout leaves the dispatch uncertain. The remote owned
    probe has its own alarm, but that is not a terminal quiescence certificate.
    Input is at most16KiB and sent nonblocking under the same deadline while
    draining output. Never depend on pipe capacity or SSH reading stdin early.
    Once the logs exist, every outcome (exit, lost transport, timeout, stream
    cap) also leaves a token-free transport.json beside them (R33-1). If that
    write fails after a clean exit, this raises: fail closed, uncertain.
    """
    started = time.monotonic()
    payload = canonical(request)
    if len(payload) > REQUEST_LIMIT:
        raise Refused("guest request exceeds 16KiB wire bound before dispatch")
    child = Transport(output)
    try:
        child.open_logs()
        if time.monotonic() - started >= seconds:
            raise TimeoutError("local case deadline before dispatch; remote state uncertain")
        child.spawn(argv)
        child.pump(payload, started + seconds)
        code = child.process.wait(timeout=max(0.001, seconds - (time.monotonic() - started)))
        return {"returncode": code, "bytes": dict(child.counts), "seconds": time.monotonic() - started}
    except BaseException as failure:
        child.failure = failure
        raise
    finally:
        child.close()


def read_events(raw):
    return [json.loads(line, object_pairs_hook=unique) for line in raw.splitlines()]


def retained_event(events, run_case):
    """Exactly one retention record whose inventory hashes as the guest claims."""
    found = [event for event in events if event.get("event") == "payload-retained"]
    if len(found) != 1:
        raise Refused("successful case must retain its payload exactly once: " + run_case)
    event = found[0]
    inventory, token = event.get("inventory"), event.get("release_token")
    claimed = event.get("inventory_sha256")
    # guest.py hashes compact sorted JSON without the trailing newline.
    if (not isinstance(inventory, dict) or not isinstance(token, str) or not HASH.fullmatch(token) or
            not isinstance(claimed, str) or claimed != digest(canonical(inventory)[:-1]) or
            event.get("leaf") != inventory.get("leaf")):
        raise Refused("retention record malformed or inventory digest differs")
    return event


def refuse_root_close_errors(terminal):
    """A guest root close that raised (by4) leaves its mount state uncertain."""
    if "root_close_errors" in terminal:
        raise Refused("guest root descriptor close failed; remote state uncertain: " +
                      json.dumps(terminal["root_close_errors"], sort_keys=True)[:512])


def check_terminal(path, run_case, action="case", correlation=None):
    """Require a complete truthful terminal; a case must retain, a release remove."""
    raw = read(path, STREAM_LIMIT)
    events = read_events(raw)
    if not events or events[-1].get("event") != "terminal":
        raise Refused("missing complete guest terminal; remote state uncertain")
    terminal = events[-1]
    if terminal.get("uncertain_children"):
        raise Refused("guest child quiescence uncertain")
    refuse_root_close_errors(terminal)
    if terminal.get("acceptance") is not False or terminal.get("publication", "missing") is not None:
        raise Refused("guest claims unauthorized acceptance/publication")
    if terminal.get("syscall_success") is not True:
        raise Refused("required actual syscall " + action + " failed: " + run_case)
    if terminal.get("action") != action:
        raise Refused("guest terminal action differs from dispatch")
    summary = {"syscall_success": True, "acceptance": False, "stdout_sha256": digest(raw)}
    if action == "release":
        released = [event for event in events if event.get("event") == "payload-released"]
        if (terminal.get("payload_released") is not True or terminal.get("payload_retained") is not False or
                len(released) != 1 or released[0].get("correlation_sha256") != correlation):
            raise Refused("release terminal does not prove the bound payload release")
        return {**summary, "payload": "released"}
    if terminal.get("payload_retained") is not True or terminal.get("payload_released") is not False:
        raise Refused("successful case must retain its payload for host correlation")
    event = retained_event(events, run_case)
    return {**summary, "payload": "retained", "leaf": event["leaf"],
            "inventory_sha256": event["inventory_sha256"],
            "scope": "refusal-boundary-only" if run_case == "namespace" else "real-guest-syscalls-only"}


def check_step_terminal(path, step):
    """A completed lifecycle step: truthful terminal plus exactly one observation.

    syscall_success here means the guest ran the step to completion; the
    errno values inside the observation are data for the host correlator.
    """
    raw = read(path, STREAM_LIMIT)
    events = read_events(raw)
    if not events or events[-1].get("event") != "terminal":
        raise Refused("missing complete guest terminal; remote state uncertain")
    terminal = events[-1]
    if terminal.get("uncertain_children"):
        raise Refused("guest child quiescence uncertain")
    refuse_root_close_errors(terminal)
    if terminal.get("acceptance") is not False or terminal.get("publication", "missing") is not None:
        raise Refused("guest claims unauthorized acceptance/publication")
    if terminal.get("action") != "step" or terminal.get("step") != step:
        raise Refused("guest terminal action differs from dispatch")
    if (terminal.get("syscall_success") is not True or terminal.get("payload_retained") is not False or
            terminal.get("payload_released") is not False):
        raise Refused("required lifecycle step did not complete: " + step)
    observed = [event for event in events if event.get("event") == "step-observed"]
    if (len(observed) != 1 or observed[0].get("step") != step or
            not isinstance(observed[0].get("observation"), dict) or
            observed[0].get("acceptance") is not False):
        raise Refused("lifecycle step must record exactly one observation: " + step)
    return {"stdout_sha256": digest(raw), "observation": observed[0]["observation"],
            "acceptance": False}


def check_step_order(state, step):
    """Every planned (non-deferred) payload released, then STEPS in order, each once.

    A deferred case never ran, so it holds no payload that could still be
    retained; the steps need only the planned cases released.
    """
    if "diagnostic" in state:
        raise Refused(DIAGNOSTIC_REFUSAL)
    if step not in STEPS:
        raise Refused("unknown lifecycle step")
    if not state.get("syscall_batch_success"):
        raise Refused("lifecycle steps require every planned (non-deferred) case payload released")
    done = [item["step"] for item in state.get("lifecycle", [])]
    if done and STEPS.index(done[-1]) >= STEPS.index(step):
        raise Refused("lifecycle step repeated or out of order: " + step)
    if step == "lost-reply-reread" and done[-1:] != ["lost-reply-call"]:
        raise Refused("re-read requires the immediately preceding lost-reply CALL")


def step_request(plan, step):
    """The plan's exact boot/provider/manifest/mount identity naming one step."""
    return {**session_identity(plan), "version": STEP_VERSION, "step": step, "seconds": STEP_SECONDS}


def check_diagnose(plan, state, name):
    """May `diagnose --name NAME` dispatch now (h45)? Refuses otherwise.

    1. the plan carries `diagnostic` with that name and defers mapped-pressure;
    2. every planned case is released;
    3. no lifecycle step has an intent in the journal;
    4. no diagnostic was dispatched in this run (once; an uncertain dispatch
       stays uncertain and open_run already refuses its recorded error).
    """
    if name not in DIAGNOSTICS:
        raise Refused("unknown diagnostic: " + repr(name))
    declared = plan.get("diagnostic")
    if not isinstance(declared, dict) or declared.get("name") != name:
        raise Refused("diagnose needs the plan's diagnostic key naming " + name)
    if "mapped-pressure" not in [item.get("case") for item in plan.get("deferred", [])
                                 if isinstance(item, dict)]:
        raise Refused("diagnose needs mapped-pressure deferred in the same plan: the diagnostic is never T5")
    cases = state.get("cases", [])
    if (not state.get("syscall_batch_success") or not cases or
            [item.get("name") for item in cases] != dispatched_cases(plan) or
            any(item.get("state") != "released" for item in cases)):
        raise Refused("diagnose requires every planned case released")
    if state.get("lifecycle"):
        raise Refused("diagnose refuses after a lifecycle step intent")
    if "diagnostic" in state:
        raise Refused("diagnostic already dispatched in this run; never replayed")


def diagnostic_request(plan, name):
    """The plan's exact identity naming the diagnostic, with the CASE deadline
    shape (seconds 240, so dispatch_seconds gives 255 s), not STEP_SECONDS."""
    return {**session_identity(plan), "version": DIAGNOSTIC_VERSION, "diagnostic": name,
            "seconds": REQUEST_SECONDS_MAX}


def check_diagnostic_terminal(path, name):
    """A completed diagnostic: truthful terminal, one observation, no payload/token.

    Refuses any sign of a case: a retained or released payload, a release
    token, a case or step action, acceptance, publication, or a zq3 claim.
    """
    raw = read(path, STREAM_LIMIT)
    events = read_events(raw)
    if not events or events[-1].get("event") != "terminal":
        raise Refused("missing complete guest terminal; remote state uncertain")
    terminal = events[-1]
    if terminal.get("uncertain_children"):
        raise Refused("guest child quiescence uncertain")
    refuse_root_close_errors(terminal)
    if terminal.get("acceptance") is not False or terminal.get("publication", "missing") is not None:
        raise Refused("guest claims unauthorized acceptance/publication")
    if terminal.get("action") != "diagnostic" or terminal.get("diagnostic") != name or \
            terminal.get("zq3") is not False:
        raise Refused("guest terminal action differs from dispatch")
    if (terminal.get("syscall_success") is not True or terminal.get("payload_retained") is not False or
            terminal.get("payload_released") is not False):
        raise Refused("required diagnostic did not complete: " + name)
    if any(event.get("event") in {"payload-retained", "payload-released"} or "release_token" in event
           for event in events):
        raise Refused("diagnostic output carries a payload retention or release token")
    observed = [event for event in events if event.get("event") == "diagnostic-observed"]
    if (len(observed) != 1 or observed[0].get("diagnostic") != name or
            not isinstance(observed[0].get("observation"), dict) or
            observed[0].get("acceptance") is not False or observed[0].get("zq3") is not False):
        raise Refused("diagnostic must record exactly one observation: " + name)
    return {"stdout_sha256": digest(raw), "observation": observed[0]["observation"],
            "acceptance": False, "zq3": False}


def check_correlation(value, run_id, case):
    """Bind host correlation to this exact retained case; contents stay external."""
    closed(value, ["version", "run_id", "case", "case_stdout_sha256", "inventory_sha256",
                   "host_observe", "acceptance"])
    if (value["version"] != CORRELATION_VERSION or value["run_id"] != run_id or
            value["case"] != case["name"] or value["case_stdout_sha256"] != case["stdout_sha256"] or
            value["inventory_sha256"] != case["inventory_sha256"]):
        raise Refused("host correlation is not bound to this retained case")
    if not isinstance(value["host_observe"], dict) or not value["host_observe"] or value["acceptance"] is not False:
        raise Refused("host correlation evidence missing or claims acceptance")


def dispatch_seconds(plan, request):
    """Local SSH deadline: the guest's whole deadline plus DISPATCH_MARGIN.

    The request's seconds already include guest.py's admission alarm (both
    count from the guest process start), so the margin covers SSH setup and
    the moment the guest alarm FIRES, not when the guest finishes: hfs
    syscalls wait uninterruptibly, so a blocked one can return (and let the
    Deadline end the request) up to about 120 s after the alarm. Such a guest
    outlives this bound and the dispatch is recorded as error/uncertain:
    preserved for inspection and never replayed, which is safe. The plan cap
    is defence in depth: PLAN_SECONDS_MIN keeps it at or above every allowed
    request deadline plus the margin.
    """
    return min(request["seconds"] + DISPATCH_MARGIN, plan["seconds"])


def new_state(expected_hash, plan, resumed=None):
    """Fresh run state. `syscall_batch_success` will mean every PLANNED case
    released; the deferral is repeated here and in `missing`, so status shows
    which cases never ran and acceptance can never look complete."""
    missing = ["independent verification of host journal/source/error correlation",
               "funded drains/PTE/TLB/old-client fences",
               "ordinary pod namespaces/securityContext/SELinux audit", "same-mount advisory locks",
               "C9 same-owner lost-reply recovery", "replacement/RESUME refusals", "K04"]
    missing += ["deferred case not run: " + item["case"] + " (" + item["reason"] + ")"
                for item in plan.get("deferred", [])]
    return {"version": VERSION, "plan_sha256": expected_hash,
            "started_utc": datetime.datetime.now(datetime.timezone.utc).isoformat(),
            "started_epoch": time.time(), "cases": [], "syscall_batch_success": False,
            **deferral_record(plan),
            "zq3_acceptance_complete": False, "deployment_eligible": False, "publication": None,
            "missing": missing, **({"resumed": resumed} if "resumed" in plan else {})}


class Run:
    """One owned output directory: plan, staged inputs, durable state and lock."""

    def __init__(self, output, plan, state, lock, inputs, probe_bytes):
        self.output, self.plan, self.state, self.lock = output, plan, state, lock
        self.inputs, self.probe_bytes = inputs, probe_bytes

    def save(self):
        persist(self.output / "state.json", self.state)

    def step(self, action):
        """Run one state-changing step; any failure is recorded, never replayed."""
        started = time.monotonic()
        try:
            action()
        except BaseException as failure:
            self.state["error"] = type(failure).__name__ + ": " + str(failure)
        finally:
            self.state["seconds"] = self.state.get("seconds", 0) + time.monotonic() - started
            self.save()
            self.lock.close()
        print(json.dumps(self.state, sort_keys=True))
        return 1 if "error" in self.state else 0

    def dispatch(self, request, folder, action, correlation=None):
        """One SSH dispatch; a retained terminal plus zero exit is mandatory."""
        result = bounded_child(invocation(self.plan, self.inputs, self.probe_bytes),
                               request, folder, dispatch_seconds(self.plan, request))
        result.update(check_terminal(folder / "stdout.log", request["case"], action, correlation))
        if result["returncode"] != 0:
            raise Refused("SSH/guest nonzero exit")
        fsync_directory(folder)
        return result

    def run_case(self, index):
        request = self.plan["requests"][index]
        folder = self.output / request["case"]
        mkdir_durable(folder)
        case = {"name": request["case"], "state": "dispatching-uncertain"}
        self.state["cases"].append(case)
        self.save()
        case.update(self.dispatch(request, folder, "case"))
        if case["leaf"] != "zq3-" + self.plan["run_id"] + "-" + case["name"]:
            raise Refused("retained leaf outside exact run case")
        case["state"] = "payload-retained-awaiting-correlation"
        self.save()

    def next_index(self):
        if "diagnostic" in self.state:
            raise Refused(DIAGNOSTIC_REFUSAL)
        cases = self.state["cases"]
        if not cases or cases[-1]["state"] != "released" or len(cases) >= len(self.plan["requests"]):
            raise Refused("next case requires the previous payload released and a remaining case")
        return len(cases)

    def release_request(self, correlation_path, correlation_sha256):
        """Pre-dispatch checks; refusal here changes no run state."""
        case = self.state["cases"][-1] if self.state["cases"] else {}
        if case.get("state") != "payload-retained-awaiting-correlation":
            raise Refused("no retained payload awaiting host correlation")
        if not HASH.fullmatch(correlation_sha256):
            raise Refused("exact host correlation digest required")
        raw = verified_bytes(correlation_path, correlation_sha256, 512 << 10)
        check_correlation(parse(raw), self.plan["run_id"], case)
        stdout = read(self.output / case["name"] / "stdout.log", STREAM_LIMIT)
        if digest(stdout) != case["stdout_sha256"]:
            raise Refused("retained case evidence changed")
        token = retained_event(read_events(stdout), case["name"])["release_token"]
        request = {**self.plan["requests"][len(self.state["cases"]) - 1],
                   "version": RELEASE_VERSION, "token": token,
                   "inventory_sha256": case["inventory_sha256"],
                   "correlation_sha256": correlation_sha256}
        return case, raw, request

    def release(self, case, raw, request):
        folder = self.output / case["name"]
        persist_bytes(folder / "correlation.json", raw)
        mkdir_durable(folder / "release")
        case["correlation_sha256"] = request["correlation_sha256"]
        case["state"] = "release-dispatching-uncertain"
        self.save()
        case["release"] = self.dispatch(request, folder / "release", "release",
                                        request["correlation_sha256"])
        case["state"] = "released"
        # Success of the PLANNED batch: every request released, in plan order.
        # With a declared deferral that is fewer than five cases; the state's
        # `deferred` and `missing` keep saying so, and zq3 acceptance stays
        # false regardless.
        # z15: a resumed prefix was released by the earlier runs the state names.
        self.state["syscall_batch_success"] = (
            [item["name"] for item in self.state["cases"]] == dispatched_cases(self.plan) and
            all(item["state"] == "released" for item in self.state["cases"]))
        self.save()

    def run_lifecycle(self, step):
        """One guest lifecycle step; intent is durable before SSH, never replayed."""
        request = step_request(self.plan, step)
        folder = self.output / ("lifecycle-" + step)
        mkdir_durable(folder)
        record = {"step": step, "state": "dispatching-uncertain"}
        self.state.setdefault("lifecycle", []).append(record)
        self.save()
        result = bounded_child(invocation(self.plan, self.inputs, self.probe_bytes),
                               request, folder, dispatch_seconds(self.plan, request))
        result.update(check_step_terminal(folder / "stdout.log", step))
        if result["returncode"] != 0:
            raise Refused("SSH/guest nonzero exit")
        fsync_directory(folder)
        record.update(result)
        # Workstation clock; correlate.py prints it as what a RESTART OBSERVE must follow.
        record["completed_utc"] = datetime.datetime.now(datetime.timezone.utc).isoformat()
        record["state"] = "completed"
        self.save()

    def run_diagnostic(self, name):
        """The d45 diagnostic (h45); intent durable before SSH, never replayed.

        The state's `diagnostic` entry is the intent; `syscall_batch_success`
        is not touched (it stays the cases' result) and T5 stays deferred.
        """
        request = diagnostic_request(self.plan, name)
        folder = self.output / ("diagnostic-" + name)
        mkdir_durable(folder)
        record = {"name": name, "state": "dispatching-uncertain"}
        self.state["diagnostic"] = record
        self.state["zq3_counts"] = False
        self.save()
        result = bounded_child(invocation(self.plan, self.inputs, self.probe_bytes),
                               request, folder, dispatch_seconds(self.plan, request))
        result.update(check_diagnostic_terminal(folder / "stdout.log", name))
        if result["returncode"] != 0:
            raise Refused("SSH/guest nonzero exit")
        fsync_directory(folder)
        record.update(result)
        record["completed_utc"] = datetime.datetime.now(datetime.timezone.utc).isoformat()
        record["state"] = "completed"
        self.save()


def open_run(output, expected_hash):
    """Reopen an owned run; staged snapshots must still match the exact plan."""
    check_output_path(output)
    output = Path(output)
    lock = os.fdopen(os.open(output / "owner.lock", os.O_RDWR | os.O_NOFOLLOW), "rb+", buffering=0)
    try:
        fcntl.flock(lock, fcntl.LOCK_EX | fcntl.LOCK_NB)
        raw = read(output / "plan.json")
        if digest(raw) != expected_hash:
            raise Refused("exact batch plan digest differs")
        plan = parse(raw)
        validate_shape(plan)
        inputs = output / "inputs"
        for name, (_, expected, bound) in pinned_sources(plan).items():
            verified_bytes(inputs / name, expected, bound)
        probe_bytes = verified_bytes(inputs / "probe.py", plan["probe_sha256"], 512 << 10)
        state = load(output / "state.json")
        if state.get("plan_sha256") != expected_hash or "error" in state:
            raise Refused("run state differs or recorded an error; inspect, never replay")
        if time.time() - state["started_epoch"] > RUN_WINDOW:
            raise Refused("run window expired; retained payload preserved for inspection")
    except BaseException:
        lock.close()
        raise
    return Run(output, plan, state, lock, inputs, probe_bytes)


def probe(plan_path, expected_hash, output):
    """Create the run and dispatch only the first case, which stays retained."""
    check_output_path(output)
    raw, plan, verified = plan_snapshot(plan_path, expected_hash)
    output = Path(output)
    check_output_parent(output)
    mkdir_durable(output)
    lock = open(output / "owner.lock", "xb")
    fcntl.flock(lock, fcntl.LOCK_EX | fcntl.LOCK_NB)
    os.fsync(lock.fileno())
    state = new_state(expected_hash, plan, resumed_record(plan, verified))
    run = Run(output, plan, state, lock, None, verified["probe.py"])
    persist_bytes(output / "plan.json", raw)
    run.save()

    def first():
        run.inputs = stage_inputs(output, verified)
        if plan["requests"]:
            run.run_case(0)
        else:
            # z15: every planned case was released by an earlier run (state
            # `resumed`); nothing is dispatched and the lifecycle steps follow.
            run.state["syscall_batch_success"] = True
    return run.step(first)


def next_case(output, expected_hash):
    run = open_run(output, expected_hash)
    try:
        index = run.next_index()
    except BaseException:
        run.lock.close()
        raise
    return run.step(lambda: run.run_case(index))


def release(output, expected_hash, correlation_path, correlation_sha256):
    run = open_run(output, expected_hash)
    try:
        prepared = run.release_request(correlation_path, correlation_sha256)
    except BaseException:
        run.lock.close()
        raise
    return run.step(lambda: run.release(*prepared))


def lifecycle(output, expected_hash, step):
    """Dispatch one zq3 T9-T11 guest step after the released batch."""
    run = open_run(output, expected_hash)
    try:
        # h45 review 1: a diagnostic plan has no lifecycle steps at all, before
        # or after its diagnostic (the plan's "no T6-T11" scope).
        if "diagnostic" in run.plan:
            raise Refused(DIAGNOSTIC_PLAN_LIFECYCLE)
        check_step_order(run.state, step)
    except BaseException:
        run.lock.close()
        raise
    return run.step(lambda: run.run_lifecycle(step))


def diagnose(output, expected_hash, name):
    """Dispatch the plan's d45 diagnostic once, after the released batch (h45)."""
    run = open_run(output, expected_hash)
    try:
        check_diagnose(run.plan, run.state, name)
    except BaseException:
        run.lock.close()
        raise
    return run.step(lambda: run.run_diagnostic(name))


def arguments():
    parser = argparse.ArgumentParser(description=__doc__)
    sub = parser.add_subparsers(dest="action", required=True)
    sub.add_parser("check").add_argument("--plan", required=True)
    run = sub.add_parser("probe")
    run.add_argument("--plan", required=True)
    run.add_argument("--sha256", required=True)
    run.add_argument("--output", required=True)
    following = sub.add_parser("next")
    following.add_argument("--sha256", required=True)
    following.add_argument("--output", required=True)
    freeing = sub.add_parser("release")
    freeing.add_argument("--sha256", required=True)
    freeing.add_argument("--output", required=True)
    freeing.add_argument("--correlation", required=True)
    freeing.add_argument("--correlation-sha256", required=True)
    stepping = sub.add_parser("lifecycle")
    stepping.add_argument("--sha256", required=True)
    stepping.add_argument("--output", required=True)
    stepping.add_argument("--step", required=True, choices=STEPS)
    diagnosing = sub.add_parser("diagnose")
    diagnosing.add_argument("--sha256", required=True)
    diagnosing.add_argument("--output", required=True)
    diagnosing.add_argument("--name", required=True, choices=DIAGNOSTICS)
    sub.add_parser("status").add_argument("--output", required=True)
    return parser.parse_args()


def main():
    args = arguments()
    if args.action == "check":
        raw, plan, _ = plan_snapshot(args.plan)
        # h45: check has no run state, so a diagnostic plan's diagnostic
        # shows as "planned" (status shows the run's dispatch state).
        diagnostic = ({"diagnostic": {"name": plan["diagnostic"]["name"], "state": "planned"}}
                      if "diagnostic" in plan else {})
        # fd_attr (bl4): whether the batch expects hfs_fdattr mounts.
        print(json.dumps({"plan_sha256": digest(raw), **deferral_record(plan), **diagnostic,
                          "fd_attr": plan.get("fd_attr", False), "execution_authorized": False,
                          "deployment_eligible": False, "acceptance": False}))
        return 0
    if args.action == "status":
        print(json.dumps(load(str(Path(args.output) / "state.json")), sort_keys=True))
        return 0
    if args.action == "next":
        return next_case(args.output, args.sha256)
    if args.action == "release":
        return release(args.output, args.sha256, args.correlation, args.correlation_sha256)
    if args.action == "lifecycle":
        return lifecycle(args.output, args.sha256, args.step)
    if args.action == "diagnose":
        return diagnose(args.output, args.sha256, args.name)
    return probe(args.plan, args.sha256, args.output)


if __name__ == "__main__":
    try:
        sys.exit(main())
    except (OSError, ValueError, Refused) as failure:
        print("refuse: " + str(failure), file=sys.stderr)
        sys.exit(1)
