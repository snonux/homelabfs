PASS with conditions

# Review of 9d5, slice 6a: no new authority over earlier data

Independent review of `cb0510d5` on `9d5-restart` against `origin/main`, report only. Drop
this file at the merge. The reviewer's tests are on `9d5-review-6a-tests`.

**Conditions:** M1, M3 and M5, each by a cure or by true words in the log and the design.
Nothing blocks this merge: the path is off by default, nothing in the daemon calls it, and
where every node has the key I found no way to an empty volume beside data that the check
can see.

Roles: A sequencer, B owner partner, C third node. "The key" is `all_origin_client_io`.

## Findings

**M1. A node without the key counts as "holds no earlier data". Does not block; condition.**
A counts any READY session. A node without the key installs the authority unchecked.

- *Reproduce:* `TestR9d56aHolderWithoutTheKey`. Only C's disk holds the acknowledged write,
  and C runs without the key. A reports no wait, and B's CREATE succeeds in an empty volume
  beside C's 32 files.
- *It stays hidden:* C then receives copies of the new writes. They name the new authority,
  so C's disk passes the check with the key too. The old data is never reported again.
- The design says "set it on every node", but A's log says that every node "refuses it over
  earlier data", which is false here.
- *Cure:* let the session manifest say that the node made the check, and count only those.
  At least correct the log.

**M2. A holder that the authority leaves out is not asked (by reading). Does not block.**
`unconfirmed` goes through `authority.Admitted`, not through the registry. If C is replaced
by a new node D and only C holds the data, A waits for D and then grants. An authority needs
at least three nodes, so C cannot simply be left out. The design should say that A asks
the *named* nodes only.

**M3. After a power cut the same authority can be refused, with a message about another case.
Does not block; condition.** This is the author's path 3.

- *Reproduce:* `TestR9d56aPowerCutInTheFirstFrame`. The first grant and the first fragment,
  cut at each of 6 steps, 64 kinds of loss each: 768 cuts. In 110 a damaged first file is
  left, and the authority that is already installed is refused.
- No service is lost: a restarted node is a new launch and gets no session anyway.
- The operator reads "a new authority would hide earlier data" and
  `WAITING(sequencer-transition)`, also when only C restarted and A is unchanged. Nothing
  says that this may be the old authority, or what to do then. The way on is `7r3` or `ad5`.
- *Cure:* one more sentence in the message for "no readable frame".

**M4. A passing read error is kept until the daemon restarts. Does not block.**
`refuseEarlierData` keeps every finding, also "cannot be read".

- *Reproduce:* `TestR9d56aPassingErrorIsKept`. One `EMFILE` on a volume that was never
  written: the second try, on a healthy disk, is still refused, with "The data is still on
  the disk" although there is none.
- *Cure:* keep the finding only if a file was found, or say that a restart checks again.

**M5. A node lost before the first write blocks all writes for good, and no text names the way
out. Does not block; condition.**

- *Reproduce:* `TestR9d56aBRestartsBeforeTheFirstWrite`. B restarts after the authority was
  made and before its first session. The authority names B's old launch, so A waits for ever.
  Before 6a, C could write without B. It is the same if C dies for good.
- The way out exists, because nothing was written: a new authority with B's new launch, or
  with a replacement for C. But `authority-install` refuses to replace the file ("not
  implemented"), so somebody must move it away on each node and restart A, which changes A's
  launch as well.
- *Cure:* write these steps into the design and the log line.

**M6. The design of 6c misses two things. Does not block.**

- `Retire` keeps `used` as well as `identities`. It holds every object ever created and has
  the same limit of 128 (`ReserveIdentity`), so a ledger for claim IDs alone does not lift
  the limit for CREATE.
- `clientTrust` refuses the phases `BackingInstalled`, `BackingDurable` and `Retirement`,
  and a durable mark needs an installed mark first. The table names neither.

**M7. For 6e: the transition's install makes no check (by reading). Does not block.**
`TransitionParticipant` calls `installChanging` directly. No daemon uses it. With
`EmptyBaseline` still in place it would bring back the empty volume, so 6e must bind the two.

## The questions

**1. Installed or granted over earlier data?** Only through M1 and M2.

| Attack | Result |
|---|---|
| Node away or late | A waits for it |
| Another node name | the scan ignores names of nodes; a control directory is bound to its node |
| Half copied, partly deleted, older snapshot | any file left is refused, unless a frame names this same authority |
| Everything deleted, or an unmounted journal directory | **not seen**, looks like new. Named for deleted files; an unmounted dataset deserves a word. If one other node still has a file, it refuses |
| Unreadable, short, empty or damaged file | refused |
| Data only in replicas, evidence, a checkpoint store or unknown files below the journal root | refused: any file counts |
| Local store in `volume_dir` | not looked at, rightly: it was never part of this volume |
| Several volumes in one authority | A builds none, so no data hides under another volume's name |
| Scan against the first write | nothing writes frames before an install; the daemon checks again after the installer |
| Two `authority-install` at once | 20 of 20: one wins, the file is whole |
| Scan fails or is cancelled | refused, or not installed; never taken as empty |

**2. Before any byte?** Yes for the node that refuses. `authority-install` changed nothing in
the whole control directory, and a refusing daemon changed nothing there either, no
promise included (`TestR9d56aRefusedBeforeAnyByte`, all three nodes). Each start still writes
its incarnation file and socket, before the check. A node *without* data does take the
authority and may write its promise while another refuses. The message tells nobody to
delete anything, but it is inexact in M3 and M4.

**3. A frame that names the same authority.** Damage does not get through: each frame is
decoded with its checksum. An older generation or an equal epoch does not either, because
the whole authority is hashed. A forged file would, but whoever can write there can also
delete the data. A true frame lets everything beside it pass, which matters only after M1.

**4. Refused too much?** Never written: accepted, also after a restart. The same authority:
accepted if one whole frame is left, so after a clean stop, a kill between frames, and 658 of
768 power cuts; the rest is M3. Without the key: unchanged.

**5. Against the spec?** No contradiction. The rule that B is no extra dependency, and that C
takes no part, is about the proof of one write. This is a condition before the first grant of
an authority, and later absence changes nothing. It does cost availability: see M5.

**6. The design's claims.**

| Claim | Verdict |
|---|---|
| A, B and full restarts need `ad5` (`er3`, `fr3`, `gr3`); no small way | right: Takeover, "Restart scope for 7r3" |
| C alone: `7r3`, and the daemon does not know the predecessor | right |
| Memory role: `Release` exists, needs a copy on a node other than O, verifier is nil | right |
| `Retire` only moves the limit to below 128 | right, but see M6 |
| `CheckpointState` loses retired claims | right for the claims with their evidence. Their IDs, allocations and used objects *are* still written; the text should say so |
| The producer refuses another authority's checkpoint | right (`errCheckpointLineage`) |

## Not run

The full suites, the lab, FreeBSD, a real power cut or SIGKILL, four nodes (M2), and mutants.
Of the author's tests only `TestNewAuthority...` and `TestSameAuthority...` in `daemoncli`
ran, as a baseline, and passed. My tests ran with `-race`.
