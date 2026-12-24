# PASS: durability review of tg5, slice 1

> **What:** independent review of `tg5-compare` at `7d388cbc`: A compares its plan with the request before the
> grant; MKDIR, SYMLINK, LINK, TRUNCATE and SETATTR from an origin that is not A. **When:** before the merge,
> before the slice with UNLINK, RMDIR and RENAME, and before a front end uses the path. **Sections:** Verdict,
> The six points, The rules of the hb5 review, Findings, Mutants, Not checked, Tests.

## Verdict

**PASS** for the merge, without a condition. No client heard "no effect" for something that had one. Nothing
that A denied was found at A afterwards: no grant, no slot, no ledger entry, no trace on its disk. No read was stale.

Finding 1 should be settled before an NFS front end calls this path, finding 2 before the next slice.

A is the sequencer, O the origin of a request.

## The six points

### 1. Can `SelectedMetadata` hide a difference, or a denial come too late?

No, by reading. `SelectedMetadata` is A's own after-image, copied from the redo of the same plan. O cannot know it
and must not send any: `sameIntent` denies a request that has some. O's check of the grant leaves it out too, and
the grant's decoder binds it to the redo, so a wrong one is not accepted unseen.

`sameIntent` runs inside `plan`, before the grant frame is built, before `View.Stage` and before the install.
Nothing is durable or sent by then. The one thing left behind is in RAM and only without the permanent ledger, see finding 2.

### 2. The deny under faults

- **At A's Machine**, 100 random runs: two origins, plans that differ, planner errors with and without a code,
  failed installs, CANCELs, lost replies. Every operation ends exactly once, as denied, withdrawn or granted. No
  lease is left, and no plan that differs is granted.
- **A new session, another client's slots, the same ID:** denied again. With the right object the denied ID is
  done, once. After that the same ID is never again told "not done".
- **A finished operation repeated at A**, when a plan would by now differ: with the ledger always `Stale`,
  before any plan. Without it `Exists` or `Stale`. It is never done twice.
- **Restart, new authority:** a denial leaves no byte on A's disk, so there is nothing for a restart to find. The
  author's test for a new authority shows the same from the other side; I did not repeat it.

### 3. Errnos over the wire

Every errno that A's planner returns for these operations has a code. `Interrupted` and `WouldBlock` count as
"later" and hold the head of the queue, but no path of the planner returns them for a mutation (by reading).

A random run of about 540 calls and a table of corners (names of 255 odd bytes, texts of 4096 bytes, extreme times,
owners and sizes, 300 unsorted groups) gave no plan that differs, no doubt, and no plan that A's view refuses
without end. That last case would stop the closure: a `Stage` error other than `NoSpace` is tried again for ever.

**`TooManyLinks` as `NoSpace`:** an NFS client gets `NFS3ERR_NOSPC` for LINK and gives its program `ENOSPC`. It does
not repeat the call and loses nothing. A program that copies the file on `EMLINK` will fail instead. The
choice is safe; the other codes would be worse, as `Unavailable` is repeated without end and `IO` means "in doubt".
In practice A's view says `NoSpace` first, at the 121st link, long before the planner's 4096.

### 4. TRUNCATE and SETATTR beside a WRITE, and a stale read

None found. O keeps no size and no data; every read goes to A's committed view, and an answer goes out only after
that view shows the change. Two tests:

- Four runs of 120 random WRITEs, TRUNCATEs and SETATTRs from both nodes against a model of the bytes. After each
  answer both nodes read exactly the model, with zeros after a cut and an extension.
- C extends a file while B writes to it and both read all the time: no read that began after an answer saw less.

### 5. The comparison only with the client path

Right. The product makes a Machine in one place (`closure.go`), and the switch there is the same condition that
installs the client planner. Without the key there is no planner, and A refuses every REQUEST. So there is no product
path that has the fault and no comparison. The tests that break are those where A selects the offset of an append,
which the client path refuses by name. When append comes, the request must say so in a field of its own. The
comparison must not be loosened for it.

### 6. Together with hb5-denials (`5a38d0ff`)

They fit. The merge has no conflict, and my tests, those of the hb5 review and the author's of this slice
pass together with `-race` (one of mine needed a cure, see "Tests"). In meaning:

- hb5 takes `UNSUPPORTED` and `BUSY` as final without looking at a code. This slice now sends them without one, as the
  wire demands. Before, an `UNSUPPORTED` with a code could not be sent at all, so hb5 needs this cure.
- hb5 keeps the denial at O until `settle` forgets the operation. The client path always forgets, so "look and ask
  again" works, with a new ID and also with the same one.
- hb5's table of `DENIED` should also name "the plan is not what was asked: `Unavailable`".
- hb5 says that `Stale` means the ID had an effect. Without the permanent ledger that is not so: an ID that
  was denied after its plan is `Stale` too. That is safe, but the sentence needs "with the ledger".

## The rules of the hb5 review

| Rule | Here | Shown by |
|---|---|---|
| Deny only while nothing is staged | kept: the comparison is in `plan`, which never runs again once staged | failed installs with a planner that would refuse by now: planned once, no denial, granted in the end |
| Take it out and release first, then answer | kept: slot, lease, reply, in one Step. If the release fails, no reply | the random run looks at the Machine and the budget at the moment of the reply |
| Never deny what is in use, on a poisoned Machine, or after an unclear install | kept: `Step` ends first with `ErrPoisoned`; an ID in use gives `Exists` in `Submit`, as before | a poisoned Machine with a differing request behind it sends nothing |
| One final answer; a known ID gets `Stale` | kept with the ledger. Without it a repeated finished CREATE, MKDIR, SYMLINK or LINK hears `Exists`, as CREATE did before | the random run; all finished operations sent to A again |
| No comparison, no denial | kept for read errors and ended contexts: the request keeps its place. One exception on paper, finding 3 | planner errors without a code, then the comparison |
| A denial says nothing about frames | kept: the slice reads and names no frame | by reading |

`reviewNever` of that review is in my tests as `rtg5Never`. It ran after the random calls, the corners and 300 denials in a row.

## Findings

No finding blocks.

1. **Medium, before a front end: other users' links make the owner's writes fail.** Every link of a file takes
   512 bytes of A's 64 KiB claim, beside the data of a write. The largest write is 16 KiB. LINK is new
   here, needs no right on the file itself, and nothing on this path can remove a link yet.
   *Steps* (`TestRtg5LinksLimitTheWrite`): a user makes a file with mode 0600 in a shared directory; another user
   links it four times; the owner's write of 16 KiB is `NoSpace`, every time. The largest write that fits, in
   steps of 1 KiB: 15 KiB with 4 links, 12 KiB with 50, 4 KiB with 100. The answer is true and no data is lost, but
   a guest sees a full disk that is not full. Possible cures: count the links in the claim as a delta, a low
   limit of links that leaves room for a whole write, or a short write.
2. **Low, before the next slice: without the permanent ledger each differing plan uses up an ID.** After 128 denied
   requests A answers `NoSpace` to every write until a new authority (`TestRtg5ManyDenials`; no such thing with the
   ledger). This was so for every refusal after the plan. New is that `Unavailable` invites the client to ask again,
   and with UNLINK and RENAME two clients on one name will do so. Either compare before `PlanIdentity` reserves
   the ID, or let the next slice need `all_origin_retirement`.
3. **Low: "no canonical form" is told as `Unavailable`.** That comparison could not be made and never will be, and
   `Unavailable` is repeated without end by an NFS client. A request that came over the wire always has a form, so
   nothing reaches it today. `Invalid` would be the honest code.
4. **Note for the next slice:** a denial for a difference is right only if a new look can cure it. For
   UNLINK, RMDIR and RENAME O must look the name up again for each try. If A's planner and O ever derive an argument
   differently for good, the client repeats for ever. The random run here is the kind of test that finds this.

## Mutants

Seven, of the slice's lines, against my tests. Six are caught: no comparison; arguments not compared; a failed install
denied; an error without a code denied; the slot kept until after the reply; a time cut to seconds at A (only
after I made the test stricter). The seventh, `TooManyLinks` without a code, survives mine, because my run
changes the planner's error before it could hold the queue; `TestEveryRefusalFreesTheHead` of the author is there for that.

## Not checked

- Real sockets and real journals: my runs use the simulated carriers. The author has a run over three daemons.
- A real restart of a node with its files. That a denial leaves none is what was tested.
- An NFS client: none calls this path. What it does with a code is from `internal/nfsfront/status.go` and general knowledge.
- One node with this version and one without: the documentation demands the same version on all.
- Not run, by the test rule: the full suite, and the author's runs as such, except the ones named in point 6.

## Tests

Branch `tg5-review-1-tests`, on top of `7d388cbc`:

- `internal/replication/sequencer/rtg5_test.go`: the staged request, no comparison, the poisoned Machine, the random run.
- `internal/normalnode/rtg5_test.go`: corners, random calls, links, reads after every answer, the denied ID later,
  many denials, finished operations repeated.

They pass. `python3 tools/quickset.py 7d388cbc` on that branch: PASS, 118 s. With hb5 merged and `-race` one of my tests
failed at first: on a loaded machine a call gave up behind the other node's slot, which is a true `Unavailable`. The
test now asks again; it and all my other tests in `normalnode` then passed. Trial merge with `main` at `243f5ef9`: no conflict.
