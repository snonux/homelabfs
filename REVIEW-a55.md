```text
Review round 1 for task a55 (a55-w0-fill-r3, recovery split)
Reviewed: origin/a55-w0-fill-r3 (bfbd56c, one commit) against origin/main
  (merge base 81f9be2d; main 7f54420 adds only a Progress-report line).
  Reviewer host: uname -n = vm (cloud; no lab, no f3/Rocky access).
Kind: lab evidence / fill (W0 preflight + W1/W1b dry runs). No code or
  tool changed (diff: 26 files, docs/lab/results/20261218-nfs7-r3/*, one
  plan status line, one docs/Index.md line, one doc_index.py entry), so card
  steps 2 and 4-6 are skipped; the deliverable is checked against the plan.

Checks run:
- No `ask` CLI and no crap-check script in the cloud (not blockers; no Go
  changed anyway).
- Read AGENTS.md, docs/Direction.md "Current direction", plan §1-§3, §6
  W0/W1/W1b, tools/lab/nfs7-window.sh step_gate/state_of: binding rules hold.
- python3 tools/docs/check_readme_size.py: OK (107 lines, 5462 B).
- python3 tools/docs/check_doc_size.py: OK (plan 600 lines / 39282 B, not
  grown; r3 README 144 lines / 10577 B, has a summary block anyway).
- python3 tools/docs/check_links.py --live: OK (172 files).
- python3 tools/docs/doc_index.py check: OK (179 lines, 17927 B).
- python3 -m pytest -q tools/docs: 62 passed.
- sha256sum tools/lab/{vms.sh,nfs7-*.sh,nfs7-client.py} at the task branch:
  all eight equal artifacts.txt and plan.json "artifacts".
- sha256 of plan.json = aa50eddc…f1aa = plan.sha256 = README.
- Arithmetic: M0 = (1672995+696129)*4096 + (5723694840-527494912)
  = 14900131832 B = 13.88 GiB; +12 GiB = 27785033720 = the W1b admission
  line. M0 + 12 GiB >= 13 GiB holds.
- Evidence vs README table, spot-checked: kernel 741.35.1 running and
  default (rocky.txt, facts.json); who = 0 lines, port 111 = 0 lines,
  rpcbind/gssproxy absent, dnf history ID 83, no /var/tmp/hfs-nfs7-*
  (rocky-rechecks.txt); iormesh clean, 12 systemd programs; zrepl push job
  done 15:33:52Z, all six filesystems DONE, repl_done rc 0, recheck 15:39Z
  same and f2 answers (b3-repl.txt, repl-recheck.txt); B2 rc 0 with
  HostKeyAlias, 255 without; f3 FreeBSD 15.1-p2, forwarding 0, pf enabled,
  only rocky Running, iom1-3 and hfs-test0..2 Stopped; /var/tmp on
  zroot/var/tmp. All match.
- W1.log: nfs-utils 1:2.5.4-45.el9 + 9 deps, all baseos, no kernel*/grub2*/
  systemd*/selinux-policy*/dracut*; rpcbind disable printed (R1); LAN pin
  .link and nmcli printed only; RESULT PASS W1. Matches plan §6 W1.
- state.json holds W0 only (W1 not recorded as passed); the W1b projection
  lives only in dryrun/state-projection.json, labelled PROJECTION. The
  driver gate (nfs7-window.sh step_gate: W1b needs W1 passed) confirms why.
- grep for key material / tokens in the evidence: none (only the README's
  "no token was read" sentence).
- Hard rules: read-only on f3/Rocky, nothing started/stopped, no three
  guests with Rocky, sink/iormesh/f0 untouched, no NFS mount: as recorded,
  and nothing in the evidence contradicts it.
- Scope: no test removed, no v1/E2 golden or format touched, no
  Takeover.md or takeover code touched, no new wiring.
- Reproduction attempt: GOTOOLCHAIN=go1.27.4 GOOS=freebsd GOARCH=amd64
  CGO_ENABLED=0 go build -trimpath -buildvcs=false ./cmd/homelabfs and
  go test -c (same flags) ./internal/nfsfront at 81f9be2d gave
  63b33653…8df1 and 28e2a08f…fb9, not 8877b60a… / 890bb3b3… (see N1).

BLOCKING: none

NON-BLOCKING:
N1. Artifact hashes do not reproduce off the workstation: the official
    linux/amd64 go1.27.4 toolchain in the cloud gives 63b33653… (homelabfs)
    and 28e2a08f… (nfsfront.test) for the same commit and flags. The README
    claims only workstation reproducibility (two builds, same hash), which
    I cannot check, so this is not a false claim. Likely a toolchain or env
    difference (GOAMD64/GOFLAGS/distro go). What matters for the window is
    that W5 hashes the copied .bin against plan.json before running it;
    worth noting the workstation `go env` in artifacts.txt next time.
N2. Plan status line (NFS7-window-plan.md:18) still says "W1-W9 never ran"
    while W1 and W1b dry runs have run in r2 and r3; "were never applied"
    would be exact.
N3. Plan §1 kernel row (line 41) cites "W0 r1, r2"; r3 confirms it too.
N4. W0.log holds two lines; plan §6 says each Wn.log has commands, output,
    exit status and UTC times. The content is in W0-preflight/ (same as r2);
    a pointer line in W0.log would close the gap.
N5. As in r2, W1b's dry run ran on a scratch copy with a projected W1 state.
    The README says so and requires a real-gate W1b dry run after W1 is
    applied; keep that step in the W1b log. The projection's
    "Running Stopped" vm list line is cosmetic (as r2).

Verdict: PASS
```
