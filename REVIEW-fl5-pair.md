# Review: fl5, D6, the window on a local pair of VMs

Reviewed: `fl5-pair-window` at cd3404e4 against `main`. **Preliminary**; the full report replaces this.

## What blocks the run in the VMs

**Nothing so far. The run may start tonight**, with these by hand, a minute together:

1. **The two clocks.** `date -u +%s` in both VMs must agree to some seconds. The certificates begin one hour before they are
   made: with FreeBSD's clock more than an hour ahead (an RTC in local time) `rocky stage` fails after a minute, with all of FreeBSD set up.
2. **Rocky really has `10.99.0.2`**: `ip -br addr | grep 10.99.0.2` and `ip route get 10.99.0.1` (no `via`). `rocky facts` does
   not look, and says OK without that address; the run then stops only at `stage`. Seen in a real pair.
3. **If it stops between `stage` and `unstage`**, the order "remove by hand" in the sheet does not work: the supervisor refuses SIGTERM
   while a stage is recorded. Unmount Rocky, then `exec python3 -I - unstage RUN < tools/lab/old-workspaces-pair-rocky.py` there, then
   go on as the sheet says. Seen in a real pair.

Checked in a disposable FreeBSD 15.1-RELEASE with ZFS and a Rocky 9.9 (emulated, in the reviewer's container; no host of yours):
`facts`, `begin`, `stage`, `fill`, `full`, `clean-1` run; the loopback in the jail, the PIDs through `daemon(8)` and `jexec`, and the
removal in the jail hold. The time limits cannot be judged there: the emulation is some ten times too slow.
