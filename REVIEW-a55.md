```text
Review round 1 for task a55
Reviewed: origin/claude/worker-card-task-c7hjyu (04faa38) against origin/main
  (merge base); one commit: docs/lab/NFS7-window-plan.md (new, 547 lines,
  34,527 bytes), docs/Index.md +1, tools/docs/doc_index.py +1 (data line).
Host: uname -n = vm (cloud container). Nothing touched f3, Rocky, f2 or a guest.

Checks run:
- No `ask` CLI and no crap-check script in the cloud: not run (not a blocker).
  Docs-only task (no Go code changed): build/lint/race/mutants skipped per card.
- Read from disk: AGENTS.md, docs/Direction.md "Current direction",
  docs/NFS-guest-path.md (Cache domain rule, gate, Safety limits),
  docs/Lab-replication.md, docs/Test-automation.md (Local NFS runs,
  Documentation checks), docs/NFS4-result.md §4, docs/NFS11-result.md
  (NFS11-F1), docs/FreeBSD-test-lab.md, docs/PoC-f3-rocky.md,
  tools/lab/vms.sh, tools/lab/rocky-iormesh-check.sh, tools/lab/nfs-guard.sh,
  internal/fsservice/{status,service}.go, internal/nfsfront/authority.go,
  internal/daemoncli/nfsfinal_test.go, internal/nfsfront/sendqueue_test.go.
- python3 tools/docs/check_readme_size.py           OK (107 lines, 5462 B)
- python3 tools/docs/check_doc_size.py              OK
- python3 tools/docs/doc_index.py check             OK (Index 187 lines, 18570 B)
- python3 tools/docs/check_links.py <plan> docs/Index.md   OK
- python3 -m pytest -q tools/docs                   56 passed
- go test -count=1 -run TestNFSServeFrontEndSeesFinalRefusal ./internal/daemoncli  ok
- go test -count=1 -run '^TestSendQueue' -v ./internal/nfsfront   PASS (Linux)
- GOOS=freebsd GOARCH=amd64 CGO_ENABLED=0 go test -c ./internal/nfsfront  builds (W5 input)
- grep: homelabfs has no SIGUSR1 handler today (cmd/homelabfs/main.go only
  NotifyContext(SIGINT, SIGTERM)); BlockAdmission and FinalRefusal exist as cited.
- No test deleted; no v1/E2 golden or format touched; Takeover.md and takeover
  code untouched (Cache domain rule check not triggered); scope stays a55 phase 1.

BLOCKING:
1. docs/lab/NFS7-window-plan.md:163-171 (§5.3 watchdog). Progress is "any of"
   a client progress line, a rise of bytes_recv in mountstats, or a rise of
   `calls` in nfs-status. A server that keeps answering NFS3ERR_JUKEBOX
   (front end not serving, internal/nfsfront/authority.go:17-19; service
   Recovering or a parked wait, internal/fsservice/status.go:31-35 and
   FinalRefusal "Recovering and Serving are not final") raises bytes_recv
   and `calls` on every retry, while the Linux hard-mount client retries
   JUKEBOX without end (internal/daemoncli/nfsfinal_test.go:68). The
   watchdog then never fires and the hard mount on rocky.lan hangs without
   bound: the exact failure §5 exists to prevent. How to see it: walk §5.3
   with a daemon whose Authority is revoked or whose service stays
   Recovering. Fix: progress for a hard mount = a completed client
   operation (progress line) only, or replies that are not JUKEBOX; plus a
   per-step wall-clock cap that runs `fail`. Add a JUKEBOX drill to W6 and
   to the off-lab rehearsal.
2. :204-207 (STOP rule), :77-79 and :473-475 (end state), :465-477 (W9),
   :499-506 (R2). A STOP "runs the rollback of the steps done so far in
   reverse order" and "restores the end state" (no run process on f3, W5c
   rules and connection removed), yet R2 keeps a hard mount that could not
   be unmounted. Removing the refuse-all daemon, the `hfsnfs` connection or
   switch, or the drop-zone/FORWARD rules while such a mount exists makes
   it permanently unanswerable: every later sync(2)/syncfs on Rocky, and a
   clean Rocky shutdown (a dnf kernel split reboot is standing-approved for
   other sessions), then blocks on that superblock, which invites the
   forbidden force-kill of Rocky. Nothing in the plan marks those rollbacks
   unsafe "at that point". Fix: state that any NFS mount from 172.31.254.1
   in any Rocky namespace pins a running refuse-all server on
   172.31.254.1:32049, the switch, the Rocky connection and its filter
   rules; the end state yields to it; the run record and the other
   sessions (iormesh, Rocky reboots) are told Rocky must not be rebooted
   until the mount is gone.
3. :72 (§2 phase C admission). "free+inactive >= 12 GiB + 4 GiB before
   `vm start rocky` (as vms.sh)". vms.sh start-rocky has no memory check
   (tools/lab/vms.sh:193-197; only start-lab checks 10 GiB), so "as vms.sh"
   is false, and 16 GiB free+inactive on a host with about 16 GiB physical
   memory (FreeBSD-test-lab.md:34) cannot be met. Implemented as written,
   W5b always STOPs and leaves Rocky stopped with the edited rocky.conf,
   breaking the end state. Fix: a reachable rule (e.g. the four FreeBSD VMs
   stopped, swap 0, free+inactive >= 12 GiB plus a stated margin, or the
   W0-observed pre-stop baseline), and say whether vms.sh or nfs7-window.sh
   enforces it.
4. Rollback of W3 is not complete. (a) :352-355 and :494-498: if Rocky does
   not boot with the new NIC, the only rollback is R1, which "needs its own
   review before use" (:492), so Rocky stays down for an unbounded time
   waiting for a review, although R1 is just W3's own rollback (restore the
   byte copy with Rocky Stopped) plus `start-rocky`. A plausible trigger is
   a PCI slot clash between vm-bhyve's slot for network1 and the frozen
   `bhyve_options="-s 0:7:0,virtio-9p,..."` (PoC-f3-rocky.md:60), which the
   plan never checks. (b) :468-470: W9 removes "the f3 ... run directories
   of passed steps", but /var/tmp/hfs-nfs7-<run>/rocky.conf.before
   (:282-284) is the input of the deferred rollback "at the next planned
   Rocky stop" (:470, :517), so a fully passed window deletes its own
   rollback input. Fix: review R1 (and R3) as part of this plan, add a W0
   read of the last bhyve command line in vm-bhyve.log to show the free
   slot, and keep rocky.conf.before (and its SHA-256 in $E) until the NIC
   and switch are rolled back.
5. :363-367 and :522 ("pods cannot reach the port"). The claim rests on one
   `firewall-cmd --direct ... FORWARD 0 -o <new> -j DROP` rule, with no
   check that it is reached. If Rocky is a k3s node (open question 3,
   :541), flannel/kube-router insert ACCEPT rules for the pod CIDR into the
   same iptables FORWARD chain; an earlier ACCEPT ends that chain before
   the DROP. A root container can bind a port < 1024 and MASQUERADE keeps
   the port class, so it then reaches 172.31.254.1:32049 as 172.31.254.2
   from a reserved port and passes the daemon's one-client, reserved-port
   admission; with f3 pf unchanged (:521) nothing else stops it. Fix: W0
   records the full ruleset (`nft list ruleset`), and the rule goes in its
   own nftables table with a forward-hook base chain at a priority before
   the others (a drop there is final), or W5c shows by counters or a test
   from a network namespace that forwarded traffic to 172.31.254.0/24 is
   dropped.

NON-BLOCKING:
- §4/§5: today `homelabfs` installs no SIGUSR1 handler, so Go's default
  ends the process on SIGUSR1. `nfs7-serve.sh fail` should refuse unless
  the running binary declares fail-for-good (e.g. in its JSON ready line);
  otherwise the W6 drill kills the daemon and depends on the refuse-all
  fallback.
- §5.3: make the case "no daemon process at all" explicit (W7's restart
  fails during the gap): go straight to `start --refuse-all`.
- §5: the private mount namespace hides the mount, not its superblock: a
  global sync(2) and dirty-page throttling on Rocky still wait on it until
  the watchdog acts. State that bound (about 120 s + 10 s grace).
- W2 (:262-264): run rocky-iormesh-check.sh in the same driver step right
  before `vms.sh stop-rocky`, and note the remaining race with a series
  started afterwards; there is no coordination with the iormesh session.
  vms.sh stop-rocky itself is clean and bounded (`vm stop`, 60 x 2 s, exit 1
  with no force): correct.
- f3 without pf (:521): with forwarding 0, f3 still accepts packets for
  172.31.254.1 arriving on its LAN interface (weak host model); isolation
  then rests on the daemon's source check. Say so. `vm switch create -a`
  persists in vm-bhyve's system config across f3 reboots.
- 172.31.254.0/24 lies inside Docker/Podman default pools (172.17-172.31);
  W0's `ip route` catches only current clashes. The f3s networks could not
  be checked from the cloud (no f3s skill); no clash with 172.31.253.0/24
  or the documented lab networks.
- :425-426, :525: NFS11-F1 is fixed by m55 (NFS11-result.md:76, 115-121)
  and concerned mutations, not all operations; "< 400 operations" read
  literally makes W8-f (50 ms polling up to 120 s, 20 times) impossible.
  Say "mutations" and cite F1 as fixed, the limit as a margin.
- :531: the 120 s dead-man is new, not one of 665's values (665 has 120,
  300, 10).
- W5: copy nfsfront.test with mode 0755 so the `nobody` run can execute it.
- W8: two `nosharecache` mounts on one host measure two caches, not two
  kernels; 955 should not take the numbers as a cross-host result (the plan
  records this as open question 6; keep it visible in summary.json).
- Docs: 547 lines, 34,527 bytes (limits 600 / 48 KiB); summary block and
  Index line present; all doc checks pass.

Verdict: BLOCKED
```

```text
Review round 2 for task a55
Reviewed: 30586c3 on origin/claude/worker-card-task-c7hjyu (plan rewritten,
  599 lines, 37,642 bytes); only the round-1 blockers and what the fixes broke.
Host: uname -n = vm (cloud container). Nothing ran against f3, Rocky, f2 or a guest.
Checks run: check_doc_size OK; check_links OK; doc_index.py check OK
  for the task branch (on this review branch it lists REVIEW-a55.md as not
  indexed: the review file, not the task); nfs-status fields read in
  internal/admin/nfs.go (calls, jukebox_replies, dropped_replies exist).
  No ask CLI or crap-check in the cloud (not a blocker).

Round-1 blockers:
1. Watchdog and JUKEBOX: FIXED. §5.3 (:171-177) counts as progress only
   completed client operations or calls - jukebox - dropped; bytes_recv and
   raw calls no longer count. Every step now has a wall-clock cap (:183-186),
   which also bounds a server that answers other calls while a write stays
   parked. §4 (:121-124) requires fail-for-good to win over the front end's
   JUKEBOX. A JUKEBOX drill is added off-lab (:142-145) and in W6.3, using a
   drill hold that task 865 must add before W6 (§10.1).
2. Teardown with a kept hard mount: FIXED. The §5a mount pin (:212-238):
   pin-check reads every namespace's mountinfo; while the pin holds, every
   rollback and cleanup is refused, the server, switch, NIC, connection,
   table and namespace holder stay up, a systemd-inhibit shutdown block is
   in place, marker files and a PINNED run record exist, and the other
   sessions are told. The STOP rule (:252-257) and W9 (:539-546) apply it.
3. Memory: FIXED. "Available" now counts free + inactive + the ARC above
   c_min (:55-59). W0 requires M0 >= 1 GiB with Rocky running; Rocky's
   restart needs 13 GiB available; nfs7-window.sh enforces it (:65), and
   "as vms.sh" is no longer claimed. This is reachable on about 16 GiB.
4. Rollback: FIXED. R1 is now W3's own rollback, reviewed with this plan
   (:355-360, :403-408). W0 checks the PCI slot against 0:7:0 and STOPs if
   the slot cannot be determined (:279-283); W5b checks it again. The byte
   copy is kept outside the run directory, with a second copy in $E
   (:338-341, :545-546).
5. Pods and the port: FIXED. Rocky's rules move to their own nftables table
   (inet hfsnfs7, :419-431) with base chains at priority -300 (forward,
   input, output). A drop in a base chain is final, so a k3s/flannel ACCEPT
   at priority 0 cannot override it. The forward drop for 172.31.254.0/24
   stops masqueraded root pods. W5c checks that no base chain runs earlier
   (below -300), and that an unreserved-port probe is dropped with the
   counter rising (:440-448).

Newly broken by the fixes:
- NON-BLOCKING: the §4 table (:110) refuses `nfs7-serve.sh stop` while the
  pin holds "unless a refuse-all server takes the port in the same step".
  W6.5 (:483-485, a clean stop with the idle mount still mounted) and W7
  (:495-497, a clean stop and restart while mounted) are planned stops
  under the pin, so tools built to the letter would refuse both G8 steps.
  This is fail-safe, not unsafe. Phase 2 should name these two planned
  stops as the exception, with the no-daemon rule (§5.3, :194-196) armed.
- NON-BLOCKING: the field names in nfs-status are jukebox_replies,
  dropped_replies and refused_connections; the plan says "jukebox",
  "dropped" and "refused" (:173, :465). Use the real names in phase 2.
- NON-BLOCKING: the W5c probe uses `nc -p 40000`. W0 should check that nc
  (nmap-ncat) is on Rocky, or use bash's /dev/tcp, which takes an
  unreserved source port anyway.
- NON-BLOCKING: the plan is 599 lines, 1 below the 600 limit, so the next
  edit needs a split or a cut.

BLOCKING: none
Verdict: PASS (the plan may go to phase 2. W6-W8 still wait for task 865
  and its off-lab rehearsal, as the plan itself states.)
```
