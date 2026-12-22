# Review round 1 for bb5 and the 9b5 note fixes

> **What:** independent durability and exclusivity review of bb5, head
> `6dca320f`, merge base `afbd2fd5`. **When:** before merging bb5.
> **Status: early draft, checks still running.** Drop this file at merge.

No code was changed and no lab host was contacted.

## BLOCKING (so far)

**B1. Two sequencers can end one set differently, and then no service opens.**
Reproduced with real books, origin streams and barrier machines. Each takeover
keeps a node of the pair before it, and one node is down at a time:

1. A=1, B=2. All hold-acks are in. Node 2 records the permit and goes down
   before its answer arrives.
2. New authority A=1, B=3. Node 1 finds no permit on either node and ends the
   set `ABORTED`. That record is not sent to node 3 before it is reported.
3. Node 1 goes down and node 2 returns. New authority A=3, B=2. Node 3 fetches
   the permit from node 2 and ends the same set `RELEASED`.
4. Node 1 returns. Its records contradict: `barrier: replay: a set ended both
   RELEASED and ABORTED`. No pair with node 1 opens a service, so admission
   stays closed.
