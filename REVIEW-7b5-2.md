# Review 7b5, round 2 (DRAFT, still running)

Head `75d54414`. No lab host was contacted.

## BLOCKING

**R1. Rocky is stopped although its restart is already refused (B2, not fully
fixed).** `could_return` (`fence-window.sh:261`) reads VM states, swap, pin, Rocky
and the memory projection again. It does not read what `start_rocky` (`:702`) also
wants: `rocky-down` and `guests-down` refuse while any process on f3 has `rocky` or
`hfs-test0..2` as a word. Only `facts` looks for these, up to an hour earlier.
Steps: `facts` and `install` pass; somebody opens `vm console hfs-test1` on f3;
`window --apply`. Result over the fakes: every check passes, `stop rocky`, no guest
starts, `BAD processes name hfs-test1`, `Rocky on f3 now: stopped`.

## Still open

The other reproductions, table 5.2, main's changes since the merge, the operator's
list and the verdict.
