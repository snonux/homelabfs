# Review of 9d5 slice 6c7: O's memory

`1f8848e9` against main `fe395f39`. Tests: branch `9d5-review-6c7-tests` (`3c8ee446`): `r9d56c7_test.go` in `internal/replication/origin` and in `internal/normalnode`. Report only. Drop this file at the merge.

**Verdict: PASS, may be merged (off by default).** I found no way to forget an operation in doubt, to call a finished write "no effect", to take a late message for another operation, or to lose a live grant. Q1 is a condition for `9d5-later-answer`, not for this slice. Q2 is one sentence.

**Q1 (for `9d5-later-answer`). The slice rests on one rule: when `Client.forget` runs, no call will ask for an operation again.** Today that holds, since `run` is the only goroutine that mutates and it calls `forget` after `mutate` has returned.
A call that goes on waiting while `run` takes the next one breaks it. Its write is dropped once it is over, `Status` does not know it, and `settle` answers `Unavailable`: "had no effect", for a write that is done. I made this happen by forgetting at PUBLISHED: the finished writes were answered `UNAVAILABLE`.
That branch was not on the remote, so I have not read it. If a call there can outlive its turn, its operation must be kept until that call has its answer (for instance, `ForgetAnswered` gets the IDs that are still asked for).

**Q2 (one sentence of the design).** "What O can no longer see is a contradiction about an older slot" holds also for an older slot whose own operation is still in doubt. A message under another grant for that slot is dropped, where it was refused before. It has no effect: the operation in doubt is found by its exact grant alone, and a second grant under its own ID and slot is still refused. *Cure:* say so in the sentence.

## The author's three points

1. *"Late" assumes that A opens no slot before the one before has ended.* It does, by reading. `Machine.Step` plans only with no slot open, and only `announce` clears a granted one, after the view has published it with O's durable result. `Withdraw` and `cancel` clear a slot only before anything of it is staged, so its serial, used again then, was never in a grant.
   A new sequencer has another authority, for which nothing is late, and A installing the same authority again keeps its closure. O installing again starts with a new origin, which has forgotten nothing. So a grant up to the newest forgotten slot is never live.
2. *Who can still ask after `Client.forget`?* Nobody. `Status`, `Outcome` and `Wait` are used by `mutate` alone. A read hands the origin to the adapter, which uses it for mutations only. `Drain` and `Resume` count or skip what is over in any case, and a barrier looks only for its own ID.
3. *An old write in doubt behind a newer forgotten slot.* Only one kind exists: O has the durable result, A has ended the slot, and PUBLISHED or RESULT_ACCEPT is missing. The operation stays, its result is sent again after a loss, and it ends as what it was. `Return` still judges M by the newest cut, forgotten or not.

## What I ran

- **Twins.** Two origins get the same random life: writes, denials, withdrawals, declines, sessions lost between any two messages, answers that come slots later or in the wrong order, and every old message again at any time. One of them forgets, also in the middle of an open operation. In 300 lives both sent, wrote and expected the same, and no old message had an effect or an error.
- **The whole path.** B and C write 22 times each. C's session is lost up to five times at a random message, and beside the writes A's old messages come again, on the session of the moment. Each answer is held against A's ledger: a success is there once, "no effect" is not there. A's slot was free at the end, and C's origin then knew only what A never granted. Nine runs of 24 seeds, and one with `-race`.
- **C stops** at each message of a write, after others that were forgotten: the slot ends and the answer is true.
- **The tests see it.** Each of these made them fail: forgetting a write with a durable result, forgetting a request without a grant (A's slot then stays held for ever), taking the next two slots for late, and forgetting at PUBLISHED.

## The other questions

- *The changed design text is right.* PUBLISHED alone is too early, as Q1 shows. What it says of the withdrawn operation is right too: it has to stay, and it is the one thing that still grows.
- *The two simulator files still check what they did.* `roles_sim_test.go` only gives the error a name; without carriers it is an error as before. In `carrier_sim_test.go` a grant for no claim now reaches the origin, which is what a real node does. The origin refuses it and the session ends (`TestR9d56c7GrantForNobody`); before, the simulator's own send failed. No test asked for the old text.
- *Without the key nothing changes.* Nobody calls `ForgetAnswered`, so `forgotten` stays nil and nothing is late. The checks that moved into `checkGrantee` run in the same order. M in an acceptance is compared with O's own M, which `checkGrant` had already made equal to the grant's. The same forged grant for an old slot is dropped with the key and refused without it.

The quick set passes on the tests against `1f8848e9`, lint included; after it I changed one line's format and ran lint and those tests again. Not done: the full suite, the lab, the author's own runs and measurements, `9d5-later-answer`.
