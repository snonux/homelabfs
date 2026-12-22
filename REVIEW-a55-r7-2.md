# Review round 2 for a55 fill r7

Reviewed: branch `a55-r7`, tools and docs at `c3a15525`, evidence at
`37a79128`. Round 1 is `REVIEW-a55-r7.md` on `a55-r7-review-1`. No lab host
was contacted and no code was changed.

**Verdict: BLOCKED. W1 to W9 may not start.** B1 and B2 are resolved and both
rehearsal fixes are right. But the pf rules that W0 now records show a third
step that cannot pass: f3's own firewall drops everything Rocky opens towards
172.31.254.1.

## BLOCKING

### B3. W5c, W6, W7 and W8: f3's pf blocks the private network

W0 records the rules since this fill (`W0-preflight/f3.txt`, section `pf`),
but nothing evaluates them. pf is enabled. The ruleset starts with

```text
block drop in log all
```

and every `pass in` rule names an interface: `re0`, `vm-public`, `tap` (UDP
56709 only) or `wg0`. None names `vm-hfsnfs`, its groups (`bridge`,
`vm-switch`) or every interface. The rule that passes everything is
`pass out`. ICMP is passed on `re0` and `vm-public` only. So a ping or a TCP
connection from 172.31.254.2 that enters f3 on `vm-hfsnfs` matches only the
block rule.

How to see it (prints nothing but the block rule):

```sh
awk '/^== pf/{on=1;next} /^== /{on=0} on && /^(pass|block)/ && / in /' \
  docs/lab/results/20261222-nfs7-r7/W0-preflight/f3.txt |
  grep -vE ' on (re0|vm-public|tap|wg0) '
```

What happens in the window:

- W1 to W5b pass as in r5: they send nothing from Rocky to 172.31.254.1.
- W5c's dry run passes too. `prep_net` returns before `prep_net_verify`, so
  the ping is never tried.
- W5c's apply stops at its first check, `ping -c 3 -W 2 172.31.254.1`, after
  both Rocky outages (W1b, W2-W5b).
- The rollback removes table and connection and skips W3, because Rocky runs.
  The plan names that state (section 9), but the next W0 refuses it, so an
  `undo-w3` with a third outage is needed.
- Without the ping check, every mount in W6-W8 would fail in the same way.

The plan does not see this. Sections 6 (W3) and 9 say "no pf change" when no
anchor is hooked in, and treat pf only as extra isolation. They do not
consider that the loaded rules may block the traffic.

**The prepared anchor would not fix it as written.** `pf_apply` in
`nfs7-net.sh` loads a pass rule for TCP from reserved ports and then
`block in quick on vm-hfsnfs`, so W5c's ping would still be dropped. The
driver also never passes `--pf-anchor`, and `pfctl -s Anchors` is empty.

**How sure this is.** It follows from the recorded rules; I sent no packet
through a real pf. One thing could make it wrong: `pfctl -s rules` does not
print `set skip on ...`. A skip that covers `vm-hfsnfs` would have to name one
of its groups. `vm-public` is in the same groups and has many rules of its
own, which a skip would make pointless. I found no recorded traffic that
speaks against it: r5 never tried a ping, and the lab guests' network checks
(`20261025-final`) covered guest to guest only, never f3's 172.31.253.1.

**To settle it, read-only:** `doas -n pfctl -s Interfaces -v` on f3. It marks
skipped interfaces and groups with `(skip)`. If a skip covers the new bridge,
B3 falls away.

**To fix, if it stands:**

1. A reviewed change of f3's firewall that lets 172.31.254.2 reach
   172.31.254.1 on `vm-hfsnfs`: TCP to 32049 from ports below 1024, and ICMP
   echo. This is the "gonf anchor hook" of section 10, item 2. It touches
   f3's production firewall configuration, which section 9 excludes from this
   window, so the plan must decide it.
2. If an anchor is used: add ICMP to `pf_apply`, and pass `--pf-anchor` from
   the driver in W3 and in every rollback.
3. A W0 check that fails when pf is enabled and no rule passes this traffic.

This changes tool hashes, so the plan and W0 must be made again.

I had this in round 1 as N5, non-blocking, because the rules were not known.
They are known now.

## 1. B1 and B2: resolved

- **B1.** nft 1.0.9 accepts and loads the table as shipped, and the `out`
  counter has the form `out_drops` reads. W0 round 3 has `ok` from Rocky's own
  nft. A failed `nft -f` now gets a journal result.
- **B2.** The probe needs Rocky's `out` drop counter to rise, and refuses to
  run without the table. The rehearsal shows 2 -> 13 with the real table. The
  plan text matches.

Mutations, each in its own clone, against the test files that cover it:

| Mutant | Result |
|---|---|
| chain named `fwd` again; no newline before `}` | caught, real nft (both) |
| no `nft -c` in `prep-net` | caught |
| no journal result after a failed load | caught |
| W0 ignores nft's verdict; section not required; W0 does not parse | caught (all three) |
| probe ignores the drop counter; probe runs without the table | caught (both) |
| W6.3 cap back to 120 s | caught |
| staleness always 0.0; elapsed time again; `--must-see` ignored | caught (all three) |
| recordings without the hash pin | caught |
| **W6.1 ignores f3's count** | **not caught** |
| **W6.3 without its time limit** | **not caught** |
| **W6.3 accepts any watchdog action** | **not caught** (older check) |
| **`uniq` gone from `F3_TOOLS`; pf rules not read** | **not caught** by the r5 tests; blockers also run for pf |
| recordings with the hash pin but no comparison | not caught (the pin covers it) |

See N1.

## 2. The two rehearsal fixes: right, no gate weakened

**W6.3.** The fault was real. I modelled `watch()` with 5 s polls and 0.1 to
3 s per ssh call. With cap 120 the cap could win at every ssh speed; with cap
140 the watchdog always acts first. A held server cannot go unnoticed:

- if the watchdog did nothing, the cap still fails the server at 140 s and
  the step stops, because only the action `fail` is accepted;
- if the hold did not work, the writer makes progress, the cap comes, and the
  step stops the same way;
- the other steps' caps and the 120 s watchdog are unchanged.

**W8-p3-f.** Old data cannot pass. The delay is 0.0 only if the first fresh
open returned exactly this repetition's content. Any later look gives at least
0.001, and P3 requires 0.0. The old form measured how long the open took,
which is not what the gate is about.

## 3. `nfs7_recorded.py`: sound

- The carried hash `2b423fa7...7cf1` is the reviewed `nfs7-rocky.sh`. The
  recorded version is `9a524da9...1754` at `07c1ea20`.
- Outside comments, the two differ only in `nft_file`, `prep_net_table` and
  `prep_net_verify`. Each is called only from `prep_net` or from another of
  the three. `prep_net` runs only for the action `prep-net`; the recorded
  actions are pin-check, lan-check and boot-check.
- Counting for exactly one hash is stricter than round 1's rule and closes
  its gap (N7). Any further edit loses the recordings.
- `nfs7-unrecorded.txt` did not grow: 511 entries before and after, identical
  except for the hashes of the changed tools and of the two W0 heredocs.

## 4. Other steps, W1 to W9

Apart from B3 I found no other step that can never pass, and no failure that
leaves a host in a state the plan does not name.

- **W1 to W5b** ran on the lab in r5. New since then: the NetworkManager
  drop-in (B6), which W5b's `boot-check` tests.
- **W5c:** Rocky's recorded chains are all above priority -300, so
  `low_chains` passes. The ping is B3.
- **W6 to W8:** need B3. Otherwise they match the rehearsal's order. What only
  the lab can show: `hard` mounts (the rehearsal used `soft`), the FreeBSD
  daemon under `daemon(8)`, and `nfs7-client.sh`'s namespace holder, which the
  rehearsal replaces.
- **W9:** no new finding. Its GUID comparison is the only part without a
  window recording.

## 5. Plan hashes and round 1's items

`plan.json` hashes to `1b0d7cf4...2e27`, equal to `plan.sha256` and the README.
All seven tool hashes equal the files. The two binaries' hashes are the ones I
reproduced from `6678aa75` in round 1. Against round 2's plan only
`nfs7-rocky.sh`, `nfs7-client.sh`, `nfs7-client.py` and `nfs7-window.sh`
changed.

| Round 1 | State |
|---|---|
| N1 index line | done; `doc_index.py check` passes |
| N2 build flags | done; the README omits `GOEXPERIMENT=nodwarf5`, which I needed for equal hashes |
| N3 memory | better: M0 is now 13.38 GiB; still read it again before W1b |
| N4 why f3 was off | still not said |
| N5 pf rules | read, and now B3 |
| N6 drop counter not specific | open, unlikely to matter |
| N7 gap in `without` | closed by the hash pin |
| N8 `nc`, `uniq` | done |
| N9 rehearsal | done, at `c3a15525`, with the table loaded |

## NON-BLOCKING

- **N1. Checks without a test.** W6.1's "f3 counts nothing" is new and no test
  fails without it: the fake reads a `refused` value that no test sets. The
  same holds for W6.3's changed 135 s limit and for its `fail`-only rule.
- **N2. W6.3's margins on a slow link.** In the model the 135 s limit and the
  136 s EIO limit hold up to about 0.6 s per ssh call. The EIO limit can be
  missed from about 1.0 s, the 135 s limit at about 2 s. r5's logs suggest
  about 0.4 s. A miss stops the window; it does not hide anything.
- **N3. Name.** `test_a_recording_holds_only_outside_prep_net_verify` now
  covers three functions.

## Tests

At `37a79128` here: `test_nfs7_r5` (the real-nft test ran), `_chain`,
`_stepdry`, `_client` and `_window` pass; `_blockers` passes with 1 skipped.
`test_nfs7_tools`: 76 run, only `test_parse_and_lint` fails, on five tools,
with info notes (SC2015) from this container's shellcheck 0.9.0, as in round 1.

Not run: the full suite, the rehearsal and any real NFS mount (no NFS module
here), a real pf, anything on a lab host.

## Verdict

**BLOCKED on B3. W1 to W9 may not start.** First read
`pfctl -s Interfaces -v` on f3. If a skip covers the new bridge, nothing else
here blocks. If not, f3's firewall needs a reviewed change before Rocky is
stopped.
