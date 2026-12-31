# Review of the inventory for all-origin volumes (mb5)

2026-12-31, independent. The change: `0fd29c549` against `origin/main` (`f31b2a476`), `internal/fencebroker/collateral` and
[Collateral inventory](../spec/Fence-store.md#collateral-inventory). Nothing imports the package but tests, and the guard is off.

**Verdict: PASS with conditions.** Before the merge: finding 1 (words only). Before a broker process reads these files: 2, 3 and 4.

## Is the original finding real

Yes. I ran the old code over the cluster file of an all-origin cluster. The volume in no list, or as `own_volumes` of A alone: "is not in the
cluster file". As `own_volumes` of two guests: "both have own volume". A request has at least one predecessor, so every stop was refused, whatever a
person wrote. With the change C3 comes through, by a stop and by the recorded one.

## Findings

| # | Severity | What | Due |
|---|---|---|---|
| 1 | Medium: holds up a right takeover | An honest look into an idle guest gives `[]`, and that refuses its stop | before the merge, text |
| 2 | Medium: a stop can hit a volume that the plan does not name | Only the volume of the request is compared between the guests | before a broker process reads the files |
| 3 | Medium, known, older than the change | A mount in the list blocks each later attempt | same |
| 4 | Low | A volume in the cluster file **and** in `all_origin_volumes` is taken; one comment says too much | same |

### 1: the guest that is idle

The text and the comment say "a daemon there **replicates**". Two ordinary cases have no such daemon:

- A's daemon is dead, its guest runs, and somebody looks now;
- A was fenced and its guest started again. It gets no join record any more, so the next attempt has to stop that launch too (`exclusion/next.go`).

Whoever looks then writes `[]`, honestly, and `covers` refuses at each try. With a volume of the cluster file this cannot happen, as the file counts
and not the process. It fails closed, and a corrected document lets the same attempt go on, but nobody is told what to correct. The same goes for a
member in `membersHaveIt`. Test: `TestReviewInventoryAGuestThatCameBackIdle`.

**Cure:** say in the spec and at `AllOriginVolumes`: the configuration of the guest counts, also if its daemon is down or never joined; `[]` only if no
configuration there names the volume. The error of `covers` can say the same.

### 2: a volume that only the others have

The spec says "every node of it has it". If B and C list a second all-origin volume and the target does not, that is the contradiction that
`membersHaveIt` is there for. It looks only at the volume of the request, so the stop goes through, and the plan never named the second volume. For
form 2 nothing is compared, as its predecessors carry no members (the spec says "form 1"). Today a cluster ID takes one all-origin
volume, and a person has to make the slip, so this is not urgent. Tests: `TestReviewInventoryShowsAVolumeThatTheTargetHides`, `TestReviewInventoryShowsFormTwoWithoutMembers`.

**Cure:** in `Roles`, refuse if any guest lists an all-origin volume that the target does not. This is the narrow choice that the cluster file has
already (a guest outside a volume is refused as a whole). Not in `consistent`: `Present` uses that too, and a recorded stop would lose its answer.
For form 2 also compare the other guests, or refuse it for an all-origin volume until something sends it.

### 3: a mount in the list

A person writes a mount of A's guest into `mounts`, as the spec asks, and the plan names it. No join record names a view, so the request does not
either. The first attempt stops A. Each later one is refused at the recorded stop: "in this launch by the present inventory, but not asked for". Part 11
of the takeover spec knows it ("a view that ... no record names"), but until now no test had it with the broker's own inventory. The change makes it
reachable. Test: `TestReviewInventoryShowsAMountThatBlocksTheNextAttempt`; without the mount in the list the attempt goes on.

**Cure:** either the request names the views that the inventory shows in the guest, as `next.go` does for the later launch, or the spec says which
mounts belong in `mounts` for an all-origin node (the NFS export inside the daemon needs none). Do not tell a person to leave out a real mount: the plan must name it.

### 4: in both places

"The cluster file names none of them", but such a document is taken, and `membersHaveIt` then skips the volume. No role is lost, as it is
counted whole. Test: `TestReviewInventoryShowsAVolumeInBothPlaces`. The comment of `membersHaveIt` says that `volumeRoles` "has compared the members
of the file"; it only looks whether the **target** is one.

**Cure:** refuse it (a takeover needs an empty `volumes` anyway), and correct the comment.

## What I attacked and what held

- **The plan.** Each of the nine roles of a guest with two all-origin volumes, etcd, a view and a workload was left out of the plan once: refused each
  time, no stop. The whole plan: one stop.
- **A proof for something that lives elsewhere.** A view of another guest, a volume that the target does not list, another launch: refused. The proof
  names one guest launch; that others serve the same volume does not matter.
- **A change of placement.** A node that left, and a member that is not enrolled, hold nothing up. A member that joined after the look does, until
  somebody looks again. That is right.
- **The recorded stop.** `Present` does not ask who has the volume. The answer about a recorded stop came with every mix of lists that I tried.
- **A second attempt and a return of A:** go through, but for findings 1 and 3.
- **Nodes outside the replica set.** The first version of a takeover wants three admitted nodes, each with a copy, so there is none.
- **Format 2 of the cluster file** is refused. No daemon loads it yet, so no takeover is lost; whoever wires it has to change `volumeRoles` too.
- **Odd bytes.** `null`, another case of the field's name, a volume twice, own and all-origin at once: refused.
- **The text** is right but for findings 1 and 4. The three roles have to be in the plan: the takeover test over real VMs names only the replica, so
  that plan would be refused with this inventory. That is right too; change it when the test gets the real one.
- **`NewUnprivileged`** skips the owner check. Only tests call it, like the functions of `filestore` with that name.

## What ran, what did not

The tests above, each once with `-race`, and the author's two tests of C3 with them; `go vet` for Linux and FreeBSD; the linter. The tests named
`...Shows...` hold what the code does today: turn them round with the cure. Not checked: a run on FreeBSD, the takeover over VMs, the quick set, and how a
person or a command will look into a guest, as that is not built.

## The cures (the author)

- **1:** the spec, the comment and the error say that the configuration of the guest counts, also if no daemon runs. For a guest that came back the
  operator did not even see that error: C3 (`next.go`) dropped it. It is in the wait now.
- **2:** `agree`, only for a stop: an all-origin volume that another guest has and the target has not refuses. Form 2 wants the volume in every guest.
- **3:** the spec says which mounts have a view. The rule itself stays with finding 2 of the [broker process](../spec/Takeover/11-broker-process.md), due before a view is in a join record.
- **4:** refused, and the comment is gone.

The three tests of 2 and 4 are turned round.

## Second look (the reviewer)

2026-12-31, only `add2040c3`, with [several volumes in one cluster](../spec/Static-cluster.md) in mind (branch of `8r3`, not merged then).
**Verdict: PASS.** Findings 1, 2 and 4 are cured. 3 stays open where it was, and the spec now says what to write down. Nothing is due before this merge.

- **`agree`, a stop that hits an unplanned volume:** only if **no** guest lists that volume. One that lists it is enough to refuse. A person who looks at one daemon for each guest and copies the
  block makes just that slip, and with several volumes it is easier. The two files cannot show it, but the policy in etcd names every volume.
  *Low, due with the command that writes the document:* it compares the lists with that policy while etcd answers.
- **`agree`, a right takeover held up:** with the same lists everywhere, a takeover of either volume goes on. It also does if another guest lacks the volume that is not asked for. If the **target**
  lacks it, the takeover of the healthy setup is refused too: so while a second volume is configured at B and C and not yet at A. It ends when A gets the configuration or the others
  lose it. That is the choice of the cluster file, and it fails closed. *Low, due when both branches are together, words:* configure a further volume on all three nodes before the inventory is written.
- **One cluster file for all daemons of a guest.** `loaded_cluster_sha256` is one digest, so the files of all volumes have to be the same bytes, or every takeover is refused. *Low, same time, words.*
- **The paragraph "Open: the broker's own inventory does not fit yet"** of that branch is untrue with this change. *Low, due with whichever branch is merged second.*
- **`next.go`:** text only. The wait is still `discovery`, `nextOf` still finds the launch (`%w`), and the broker's refusal goes in by `%v`, so nobody above takes it for a word about the launch
  that was asked for. The same stored request is sent again, no new one.
- **The three tests** that were turned round expect the refusal for its reason, and one also that nothing was stopped. None is weaker.
- **The words** in the spec match the code.

New tests, once with `-race`: `TestReviewInventoryTwoSeveralVolumes`, `TestReviewInventoryTwoTheRefusalIsOnlyText`. Not run: the other tests again, anything of the other branch.

# The commands that write it

2026-12-31, independent. The change: `b98500a4d` to `d44e52349` against `origin/main`: `homelabfs fence-statement`, `hfs-fence inventory`, `takeover.loaded`, the
loader. **Verdict: PASS with conditions.** Before the merge: 1 (code) and 7. Before a broker acts by such a document on a real host: 2 to 6. No finding lets the broker prove
the end of a wrong launch: request, statement and enrolment have to name the same VM, node and launch.

| # | Severity | What | Due |
|---|---|---|---|
| 1 | Medium: says "fine" where it does not know | A daemon that runs and has no socket, or refuses the connection, counts as off | before the merge |
| 2 | Medium: a stop can take a member of etcd that no plan names | A configuration shows etcd at this guest, and nobody asks | before a real host |
| 3 | Low | A daemon's answer does not say of which volume it is | same, best with 1 |
| 4 | Low: holds up a takeover | The steps leave out what the host's command wants, and can destroy a good statement | same, text |
| 5 | Low: holds up a takeover | Slips come out on the host only, when the guest is gone | same |
| 6 | Low | The old statement of a guest that is not to be stopped goes through | same, text |
| 7 | Nit | `internal/daemoncli/replserve_test.go` is not `gofmt`ed (`slices` before `runtime`) | before the merge |

**1.** `guestLook.daemon` returns "off" for a missing socket and for `ECONNREFUSED`. Then `loaded_cluster_sha256` is the file of now, which nobody loaded. A daemon runs all the same if

- it was started before `all_origin_admin` was in its configuration: an operator adds the keys and asks before the restart;
- it is starting (the file is loaded first, the socket comes last, behind the journals and etcd) or stopping;
- FreeBSD: a full queue of a living socket gives `ECONNREFUSED` too, where Linux gives `EAGAIN`. `internal/powercut/review_window_test.go` knows it.

The spec promises the opposite: "A daemon that runs and does not say it refuses the statement". Tests: `TestReviewInventoryShowsADaemonWithoutASocketCountsAsOff`,
`TestReviewInventoryShowsARefusedConnectionCountsAsOff`; in both the lock of a running daemon is held. **Cure:** call it off only if the exclusive lock on `normal-journal` can be had, as
`clearServeSocket` does (no such directory: it never ran). Read the cluster file under that lock. A daemon that starts in that moment is refused once: say so in the help. A
short gap stays between the load of the file and the lock, which the last line of the help covers.

**2.** The help and the spec call a member of etcd something "that no configuration names". But `all_origin_etcd_endpoints` does: in the native topology they are the addresses of the three nodes
(`internal/nativesuite/make.go`, `etcdEndpoints`). Without `--etcd-member` the statement is taken, no later step can notice, and the stop takes a vote of etcd that the plan did not weigh. In the VM
tests etcd is outside, so they cannot show it. By reading only, no test. **Cure:** refuse if an endpoint has an address of this system (`net.InterfaceAddrs`) and no
`--etcd-member` is given. The tests with etcd on the loopback then have to name one.

**3.** Two configurations with one `control_dir`, or one whose `volume_id` was edited, are both answered for by the one daemon there. etcd catches the edited one, as it names the old volume. Test:
`TestReviewInventoryShowsOneDaemonAnswersForAnotherVolume`. **Cure:** the volume in `takeover.loaded`, compared.

**4.** `hfs-fence inventory` reads by `filestore.ReadFile`: **every input**, not only the result, has to be root's, by an absolute path, with no directory above it that others can write (so not
under `/tmp`). The step says it of the result alone. And `>statement-0.json` empties the old file before the command begins: if etcd does not answer, the good statement is gone. **Cure:** say both; write to a new name.

**5.** A view given twice, or another `--by` than in the other guests, is taken in the guest and refused on the host. Test: `TestReviewInventoryShowsASlipIsFoundOnTheHostOnly`. **Cure:** the steps say to compose
once at once, for a trial, with any run; `Encode` refuses what is in a list twice.

**6.** "A new launch makes its old statement useless" holds for the guest to be stopped. Of another guest the old one is believed. It cannot stop or prove anything wrong, but what was added there is
missed. Test: `TestReviewInventoryShowsAnOldStatementOfAnotherGuest`. **Cure:** the words. Also say that a changed configuration, cluster file or mount needs a new statement, not only a start.

## What held

- **`takeover.loaded`.** The digest is of the very bytes that were decoded. The registry of the daemon and that of the node are now the same bytes; before, a change between the two loads could split
  them. The launch is the one value that C3 and the join record use too, read once. Nothing changes either after the start, and the socket opens later. `FitLag` never cuts it.
- **The loader** changes nothing else. Only the start loads, twice; each caller gets its own copy, a failed load is tried again, and a new start has a new `Once`.
- **Nothing gets lost on the way** from statement to document, and a field that is gone or spelt otherwise refuses: `TestReviewInventoryNothingIsLostBetween`.
- **A volume left out** is refused while etcd names it for this node, also if its configuration says `all_origin: false`. The policy is read from the quorum. One that etcd does not know is the person's word, and the text says so.
- **Another user** than the daemons' is refused (socket and `control_dir`), not taken for "off". A daemon that hangs or has all its slots taken is an error.
- **The file of the result:** new only, no link followed, 0600, synced with its directory. A write that fails leaves a cut file, which the broker refuses; the next try needs another name.
- **`Compose`** asks for the stop of each guest what `Roles` asks, but for the request.
- **The VM tests** fail if the broker stops a guest without a look at this inventory. Read only.

Ran: the six new tests, once each, on Linux without `-race`. Not run: the author's tests, VMs, FreeBSD, `go vet`, the linter. That FreeBSD refuses at a full queue is from the note in `powercut`, not tried here.

## Cures (the author)

- **1, 3, 7:** cured as proposed; `takeover.loaded` has `volume_id`. The tests are turned round, with the control that a daemon that is off holds nobody up behind the look (`TestReviewInventoryOffAndEtcdHere`).
- **2:** cured as proposed, also for a loopback address and a name.
- **4, 6:** the text of the steps.
- **5:** `Encode` refuses what is in a list twice; the steps ask for a trial on the host at once, as only that finds two persons or one view in two guests.

## Second look at the commands (the reviewer)

2026-12-31, only `02e6390a2`, by reading; no test ran. **Verdict: PASS.** All seven findings are cured, nothing is due before the merge.

- **The lock is released on every path.** `at` calls `release` also if `LoadSum` fails; `lockJournalDir` closes what it opened if it refuses; a command that is killed loses it with its process. It is held for one read of
  a small file, not while etcd is asked. A daemon that hangs at its end keeps its lock, so it is not off.
- **No daemon is refused for good.** One that starts in that moment fails before it writes a journal, and an empty `normal-journal` that it made still counts as new. Its error speaks of "a start with trim"
  (`openServedJournal`, or of the socket in `clearServeSocket`), which sends the operator the wrong way. *Nit, no date:* name `fence-statement` there too.
- **The gap stays, as said before:** a daemon that has read the cluster file and has no lock yet counts as off, and goes on with what it read. So "whatever starts loads the files that are there now, or later
  ones" in the comment of `daemon` is not true for it. The last line of the help covers it. *Nit, words.*
- **`etcdHere`** fails closed for a name that nobody resolves and an endpoint that is no URL. It misses `0.0.0.0` and a proxy or forwarded address: these stay the person's word. One `--etcd-member` ends the
  question, whatever its UUID is.
- **The volume** of an older build is empty, so its answer refuses. The value is the one that the daemon started with, not that of the file.
- **Twice in a list** is refused by `Encode` and `DecodeStatement`. A volume that is own and all-origin cannot come from the command, and the host refuses it.
- **The text** says what the code does. The tests of 1, 3 and 5 that were turned round expect the refusal for its reason.
