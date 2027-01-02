# Review: the starts of a node in `disk-fill` (`jr3`)

> **What:** what an independent reviewer found in the cure of `disk-fill` on 2027-01-02, and what was done. **Second look:** PASS, with the two limits in the design page. **When:** before you change how `internal/recovery/diskfill` or `internal/cluster/fill.go` treats the starts of a node.

The fault: since 2027-01-01 (PR 189) an older disk was refused if an ordinary start stood behind it. With `all_origin_takeover` each restart is an ordinary one, so a node that had been
started on its older disk could not be filled. `TestLabOlderDiskThreeVMs` found it. Nothing was lost by it. The rule of now: [The chain of starts](../design/Fill-an-older-disk.md#a-damaged-journal).

The reviewer did not write the code, and read and attacked a first cure (`fe2ed8247`). Its verdict on that was FAIL. The attacks are `TestReview*` in `internal/recovery/diskfill/review_ordinary_starts_test.go`.

| # | Finding in the first cure | Now |
|---|---|---|
| 1 | A second fill, never stopped and without the disk of the first one, wrote everything and was then refused for good by the marks of the fill before | Only starts that a stopped fill wanted to give a *place* count there, by the mark of that fill |
| 2 | A single ordinary start got a place, as one that was cut off. Behind a later mistake the right disks then refused each other | No start gets a place that it has nowhere. Behind an ordinary start none gets one any more |
| 3 | A named disk whose chain is not whole was left out without a word, and with it the last trace of a start | It refuses the fill |
| 4 | Two stops in a row, and the mark forgot which starts wanted a place | The mark keeps them |
| 5 | A later fill invented an order of starts that nobody knows | As 2 |
| 6 | A disk made by `--new-disk` has no chain, and its starts were not taken | They are, if the older disk has the chain. The other way round is still refused |

What held: that restarts under this key are ordinary ones in every configuration in which `disk-fill` runs; that nothing under it reads the order of the starts; and that no start that a disk, a join record or a mark names was
forgotten, in 250 random worlds with stops and changing disks.
