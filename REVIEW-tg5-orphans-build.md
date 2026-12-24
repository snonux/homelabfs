# Review of `all_origin_nameless_end` as built (`tg5-orphans-build`, `cd223fc0`)

The key lets an object end with its last name. Design: `tg5-orphans` `4a1174d2`. No product code was changed.
Tests: branch `tg5-orphans-build-review-tests` (`79c92de8`), on top of `cd223fc0`.

## Checks

| Attack | Result |
|---|---|
| `TestAttackNamelessHandedOverInEverySlot`: 12 seeds; two nodes write, link, move, replace and remove files and directories. Another view does all claims from slot 1 and is written out and restored **twice in every slot**, once with the candidate open | A's files exactly; an object is there if and only if the claims leave it a name; no change after an end; 28 objects ended |
| `TestAttackDeclinedUnlinkTakesNothing`: a declined UNLINK, and a write beside an open one | nothing goes; the write is `Busy`, then done |
| `TestAttackMarkOnTheWrongFiles`: the mark set on files of the other setting, on a removed name, on a nameless object | each refused |
| `TestAttackNodesWithDifferentKeys`: only A has the key, and only the others have it | A's key alone decides; never half of the rule |
| `TestAttackClaimsDoNotSayTheirSetting`: claims of one setting done again with the other | **C1** |
| The test of the first review that was skipped, `TestAttackEditorsKeepTheVolume` | runs without the skip, and passes: at most 9 KB after 60 saves |

- **Key off:** a view's state and a baseline of three writes have the same SHA-256 on `2b64b688` (before the build) and on `cd223fc0`, with a ledger and without.
- **Key forced on** in every world with a ledger, for the client, checkpoint, retirement, receipt and `rtg5` tests of `normalnode`: eight tests fail,
  each because it expects the key to be off (it counts on version 1, restores with a configuration of its own, or is the "stay" half of a test that runs twice). No other finding.
- **16 mutants** of the new code: 15 die. "A file with one link left ends too" dies only by a timeout, the others by an assertion.
  The one that survives, not deleting the tombstone of a removed name, changes nothing: files with the mark never have one.
- Quick set of the test branch against `cd223fc0`: PASS, 130 s. No full suite, no lab.

## BLOCKING

None.

## CONDITIONS

**C1. A takeover must be told the setting. Due: before the first slice of `ad5` that does claims again (nobody does today).**
Baselines and a view's own state say which setting they are of. Frames, claims and the authority do not. So before the first checkpoint, 16 mutations or more,
nothing on any disk says it, and a node with another key would use its own. Steps, all in the test:

| Made | Done again | Result |
|---|---|---|
| with the key: create, unlink | without | no refusal, **other files, and no word** |
| with the key: create, unlink, create the name again | without | slot 3 `STALE` |
| without it: create, unlink, an acknowledged write to the file | with | slot 3 `STALE`: an acknowledged write cannot be done again |

"Set it on every node or on none" in `Configuration.md` is a rule that nothing checks. The new A has to take the setting from something that the old one wrote
(the authority, the promise or the frames), and refuse when it is not there. Put this into `docs/design/Takeover-in-the-daemon.md` now, so that it is not
forgotten: it does not name the key yet.

## NON-BLOCKING

- **N1.** A changed key is refused, but in the daemon nothing names the key. Keys are read only at the start, and a restarted A refuses its authority for
  the data on its disk before its producer runs. So `errNamelessKey` cannot be reached there. For `all_origin_retirement` this case is handled
  (`keyMissingFor`, `MISSING(...)` in `replication-lag`); the new key has nothing like it. It is closed and safe, only hard to understand for an operator.
- **N2.** The design still says under rule 3: "no setting that could differ: the outcome follows from the redo alone". With a switch that is no longer true.
  It should say: from the redo and the setting of the view.
- **N3.** "A file with one link left ends too" should die by an assertion in the package `logicalview`. A small test there with two names of one file does it.

## What holds

- **An object that something still needs.** A name: hard links, moves and replaced directories, all seeds. An open slot: there is only one, and
  no other grant beside it. A claim in flight: `NotFound` before any grant, or done before the end. A read: its observation is open, and the slot is not published
  before it closes. A handle: A opens and releases it inside one read or plan. A replay: with the same setting always the same files.
- **The mark.** Missing, stripped, on the wrong files, or of the other setting: refused each time, in the baseline and in the view's state. Version 4 does not depend on
  the receipt floor. A new view does not take ended files as a fresh start. Older software refuses version 4, and also a view's state with the
  mark, as it takes no unknown field.
- **Key off.** No byte and no behaviour changed. The new branches in the storage code are behind the mark, which a local store refuses.
- **The eight tests.** I compared each line with the version before. Without the key every check is still there, and `TestClientUnlinkOfAFileInUse` has one more
  (the claims have exactly the acknowledged bytes). With the key each check has a counterpart; "no acknowledged byte is lost" is judged by the claims,
  and the new file must be empty. `TestRtg5bSavesUntilFull` has no "new file after removing all" there, rightly: a full ledger ends all writing.
- **C1 to C6 of the first review** are done as asked. For C2 the view refuses transactions by name.

## Verdict

**PASS with conditions.** The build may be merged as it is, off by default. C1 is due before `ad5` does claims again.
