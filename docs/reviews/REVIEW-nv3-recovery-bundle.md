# Review: the recovery bundle, the files out of a set, the release request (nv3)

> **What:** the independent review of `snapshot bundle`, `bundle-check`, `files` and `release-request`, 2026-12-31, and what became of each finding.
> **When:** before a change of `internal/snapshot/bundle`, `internal/snapshot/writeout` or `internal/daemoncli/snapshotkeep.go`.

One reviewer in a work tree of its own, with attacks of its own on Linux: real daemons in one process, damaged sets and bundles. A second look at the corrections. Nothing of the review ran on FreeBSD;
`TestLabRecoveryBundleVMs` did, with findings 1 and 2 in it.

## First look

| # | Weight | Finding | Cure |
|---|---|---|---|
| 1 | blocker | One link with a text of 4,096 bytes ended `files` with nothing written, while the seal and the release request had passed. FreeBSD already refuses 1,024 | What the file system refuses gets another name or is only in the listing, is counted, and the rest comes out. In the VM test: a link of 2,000 bytes |
| 2 | blocker | The digest on paper was that of `manifest.json`, and `SHA256SUMS` was not tied to it: a forged package with a forged line passed before `pkg add` ran as root | The digest on paper is that of `SHA256SUMS`, which has the manifest and every file. In the VM test: a forged package with its line |
| 3 | should fix | "Reads every byte" was false: `control`, `data` and the journals' copies could be damaged or gone, and the check passed. No restore needs them | `rollback.KeptWhole` packs each component again and compares it with the inventory; `bundle`, `bundle-check` and `release-request` call it |
| 4 | should fix | Through a link to the bundle, an added file was not seen | The link is followed first |
| 5 | should fix | The recovery administrator cannot read the request that another user wrote; no text said so | A step in the document |
| 6 | should fix | Conditions of `--out` (absolute, private directory) were not written down | In both documents |
| 7 | minor | The owner 4294967295 became root, also with a setuid bit | Not set, no special bit, counted as differing |
| 8 | minor | A failure behind the last rename named the wrong directory | Its own message |
| 9 | minor | Two pages disagreed on where the private key lives | It leaves the host of the sets |
| 10 | minor | The runbook freed an aborted set that has no pins, and left flags out | Corrected |
| 11 | minor | With `--owners` the top directory belongs to the volume's owner | Said in the document |
| 12 | minor | Names of the configurations; an output into a bundle; the wrong package | The first and the last are in the document; an output below anything with a seal is refused |

Found sound: a rollback to the kept set after its DISCARD, eight more changes and a second barrier; which set a request is for; the statements on REPLACE; another signer; writing outside of the directory; races of another local user; a full disk and an interruption.

## Second look

Both blockers and the four of the second weight are cured. 2,247 single damages to a sealed set, one after the other: none passed, and the whole set passed before and after.

| # | Weight | Finding | Cure |
|---|---|---|---|
| 1 | should fix | A word left open in `TODO.md` | Filled in |
| 2 | should fix | The runbook called a copy bad when `files` only said that names differ | Two rows |
| 3 | minor | Where no owner can be set, `--owners` ended without a listing | The listing is written, and the message says to try without it |
| 4 | minor | Another name could be one that the volume has too | Such a number is left out |
| 5 | minor | A further name of a file where hard links are not possible is only in the listing | Said in the document |
| 6 | minor | The reason repeated the whole text of a link | Only the reason |

Not checked by anyone: a file system that takes two names for one, or that refuses letters, was only imitated.
