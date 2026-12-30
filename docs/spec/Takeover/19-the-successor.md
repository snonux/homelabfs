# Ownership, fencing and takeover, part 19: what a successor begins with

> **What:** what the authority after a takeover begins with (task `ad5`), split from [part 18](18-building-the-controller.md) on 2026-12-30: T7, the view that is built from the survey, and the setting that an authority carries. A library; no daemon calls it.
> **When:** before building or reviewing T7, T11 or T12.
> **Sections:** T7, the view of a successor; The setting in the authority. This summary is not normative; the text below decides.

## T7, the view of a successor

A library that no daemon calls (`internal/recovery/nextview`, `logicalview.Fold` and `Succeed`), built 2026-12-29. *Decided under the owner's delegation, the safest default each time; the owner may override.*

- **In:** the old authority, the survey of the sealed disks, the exact grants (also those inside fragments), and either the empty volume or a verified checkpoint with ranges. It selects the cut itself, so nobody can hand in one whose blocks they did not look at. With any block there is no view, nor from a survey that names another authority: over the same disks that one looks like an empty history.
- **Each grant** has to be of this authority and slot, on the same baseline, and behind the certificate that the slot before it has. Only the last slot can be without one. A checkpoint has to know the ID and the objects of each grant up to it that a disk still has.
- **A checkpoint saves no journal:** each has to be there from its first frame. And without A's disk there is never a view, as only the report of A's node shows the last grant.
- **A `DECLINE` by the next launch of an origin that came back** counts if A's `LifetimeSeal` leaves that grant to it and its report is before it ([R02](02-r17-streams-reconciliation.md)). Else it is a contradiction.
- **Out:** the files, all IDs (every one retired) and objects, the receipt floor at the last slot, and the answer of each earlier call. The floor goes up with each repeated slot. One version is in memory, whatever the number of slots.
- **The digest** has two parts. One names the old authority, the last slot with its grant (which binds all before it) and outcome, the setting and the files: the same from slot 1 and from a checkpoint. The other names the ledger. If only that differs (A's checkpoint also has the IDs of writes that A dropped before it granted them), both nodes take the union, which is always safe; an object with two makers is refused.
- **The next view** begins at slot 1 of its authority, in a later epoch. The sequence of the files goes on. Its verifier is asked about the whole of it; that of the daemon refuses this until T12.
- **It needs a permanent ledger,** so `all_origin_retirement` at B and C. A plan does not name that yet: due before T11.
- **Not in it:** a third authority from the view of the second (T14); a client that asks for an earlier answer, and whether it is the same request, which only the grant's bytes show (T12); bringing base and frames to both nodes (T11); reading the disks (T8).

### The setting in the authority

`all_origin_nameless_end` stands in `NormalAuthority.ManifestSHA256`, which was zero: one fixed digest for off, one for on (`record.SettingsManifest`). No byte of an authority that exists changes, and every slot binds it. Any other value, also zero or the digest of an emergency exit, is *not known*, never "off".

- **Who writes it:** `authority-first`, from the key that all three nodes have; [identity files](../Static-cluster.md#the-first-authority-of-an-ordered-formation) carry it. Whoever makes an authority in another way has to put it in, or its takeover needs a checkpoint.
- **Who checks it:** `authority-install`, `-register` and `-replace` against the key of the node; A before it makes its view, so what the authority says is what A does; a stored or replaced successor, which has to keep it. An older build at A does not look.
- **With a checkpoint** both have to say the same. Either is enough alone, but a checkpoint that is there and cannot be read blocks.
