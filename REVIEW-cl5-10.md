# Tenth review of cl5: the cures of the ninth, and the text for the owner

Subject: `cl5-traces` bea49ef7, only what differs from ae5cda23 (0987c9e5, bea49ef7). Tests: `cl5-review-10-tests`.

**May slice B be merged: yes.** PASS, with no condition.

**May the list go to the owner in exactly this text: no.** Three sentences must change (below); the rest may stay.
The repair stays forbidden on data that is not disposable until the owner has accepted the list in writing.

## The five questions

1. **W1, a full instance without a seal: there is no honest way to it.** Every writer (append, and the trim's spooled
   append) syncs the seal and its directory before it begins the next frame, and an error there closes the stream. A
   start syncs an instance again before it goes on. The reader's limits are the writer's: the daemon always uses the
   hard maximum, and the history of the file shows no other value. `TestRcl10NoPowerCutLeavesAFullInstanceWithoutItsSeal` cuts the power
   7008 times, two times in each run, on a disk that keeps **any choice** of the names without a directory sync behind
   them: never that state. (The simulator alone keeps the names of a directory in order, so it could not have answered
   this.) If the disk says "synced" for the seal's name and has it only in a buffer, the state comes: 53 of 2304 cuts.
   That disk lost data, and case 1 names it.
2. **Nothing is written to a journal before `Launched`,** but for the trace, which is meant. Before the hook a start
   makes the empty directory `normal-journal`, locks it and reads. Streams, copies and services begin behind it. By
   reading, and by `TestCl5ANoteThatCannotBeTakenAwayEndsTheStart`, which compares all files at the hook. If the
   launch cannot be recorded the note goes all the same; that is safe, since the start's incarnation is then
   without its launch, and the disk is in no repair.
3. **X3, two failed reads: named,** in the spec among the prices ("A healthy disk comes there too, for good"). That is the
   right place: nothing is lost by it. The printed plan does not have the prices, so the owner has to get that part of the
   spec too. Not a condition: "or the last file of a journal" there is also "or a directory of the journal".
4. **X2, last file and its directory: enough.** Frame n+1 is begun only after frame n and its name are synced, and an
   error closes the stream. Each directory on the way is synced into its parent before the first file, for own
   journals and for copies, also when it was there already. By reading.
5. **The older tests: each new expectation is right.** `cut_seal`: a whole frame behind a cut seal shows that the seal was
   whole once, so it is damage. `cut_covered`: two questions instead of one, and the trace is still asked for.
   `cl5_review_7` (S1): the new sentence of case 3; it has to change once more with Y1. The helper `journalFiles`
   repeats only a walk in which a file vanished; on a stopped daemon none does, so it hides nothing.

## The sentences that must change

Y1 to Y3 are red tests: the plan is made, and the text does not name what made it wrong.

**Y1, case 3 (plan and spec).** A daemon that ends with an error (a step that hangs at the disk, a close that fails) or
crashes writes no note, and its log does not say so. Nobody killed it, and the power was there. Instead of "It does not
if the node was killed or lost power before, or if the stop could not write its note (...)":

> It does not if the node was killed, crashed, lost power or ended with an error before, or if the stop could not
> write its note (a full disk; that is only in the node's log).

**Y2, case 6 (plan and spec).** The note lies in the control directory. Somebody who removes it makes case 3 untrue.

> Somebody removed, moved or changed files in the journal or in the control directory by hand, above all
> `replica-lost-v3` and `journal-ends-v1`.

**Y3, the last line of "Check first" (plan).** It says that a write from memory can be this frame "if all nodes failed
at the same moment". Case 5 below it says that a normal stop is enough. Who reads the first does not ask the clients.

> a write that was saved on one disk and otherwise only in the memory of another node can be this frame, also
> after a normal stop (case 5). Compare its operation with your clients.

`TestCl5ThePlanAndTheSpecNameTheSameLosses` and `TestRcl7S1_*` hold the old words and change with them. With exactly
these three sentences the list may go to the owner without another look of mine.

# Runs

- Quick set of 0432574e (bea49ef7 with my tests) against `origin/main` ab0cdb03: only Y1 to Y3 are red.
- `-race` under load, 200 times: Y1, the one new test with goroutines, is red each time as meant, and no data race.
- golangci-lint 2.15.0 with all issues shown, and `go vet` for FreeBSD: nothing in the new tests. The whole package
  has one older issue, also on `main`: `internal/daemoncli/supervise_refuse.go:134` drops an error of a channel receive.
  shellcheck 0.11.0 was there; no script changed.
- **Not run:** the packages that use a changed one (the author runs them, joined with `main`), the author's runs, FreeBSD, a
  real disk that reorders. Questions 2 and 4 are answered mostly by reading. No host was contacted.
