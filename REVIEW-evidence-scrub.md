# Review of evidence-scrub: cleaning run evidence before it is public

> **What:** independent review, report only, of `49bd05ad` (`evidence-scrub`): `tools/lab/evidence_scrub.py` and its line in
> `docs/Test-automation.md`. **Read it** before evidence that the tool cleaned is committed. **Sections:** verdict, conditions, what it lets
> through, words, damage, files, the lab's addresses, what the tool says of itself, what ran.

## Verdict: PASS with conditions, none before the merge

Nothing calls the tool yet, and evidence cleaned with it is better than evidence that is not. The way it writes is sound: I found no moment that leaves a file half written, and nothing outside DIRECTORY was
touched. But **"clean" is not yet a reason to publish.** A value beside a letter, and a serial number behind a common label, go through without a word.

| # | What | Due |
|---|---|---|
| E1 | A value beside a letter or digit is not seen, and `--check` prints it if it is in a file's name | before the first evidence that the tool cleaned is committed |
| E2 | Serial numbers behind the labels of `lsblk`, `nvme`, geom's XML, `bhyve -s`, `udevadm`, `sysctl` | the same |
| E3 | The machine ID in boot entries and journal paths | the same |
| E4 | Two disks get one word, and the end of the serial number stays | the same |
| E6 | What stands behind a labelled value is lost; JSON breaks | the same |
| E8 | A value cut by a line end is neither replaced nor said | the same; naming it in the head is enough |
| E9 | A change during the renames is lost; what a kill leaves is taken for evidence | the same |
| E5 | One value in two spellings gets two words | before evidence with disks (WWN, lunid) is committed |
| E7 | Counters, short commits and dates that look like a value are replaced | the same as E5 |
| E10 | `--check` of a large log takes minutes | before the tool is made part of a run's script |

Each has a test marked `expectedFailure`.

## What it lets through

**E1.** Every pattern wants no letter or digit beside the value. Real text has them:
- Go's JSON writes `<` as `\u003c`, so `<ADDRESS>` stays, and so does the serial number of `usbconfig` in such a string. `\u0022` does the same.
- A colour ends in `m`: `ESC[32mADDRESS`, raw or escaped.
- `tapADDRESS`, `-UUUID`, `UUIDp1`.
- In a file's name the same form is printed by `--check`, which promises never to print a value.

Cure: treat `\uXXXX` and a colour sequence as a boundary. A whole UUID, and six octets with colons, are clear enough to be replaced with any neighbour that is no hex digit; behind a hex digit, at least say so.

**E2.** Not seen: `"serial": "..."`, `SERIAL="..."`, `<ident>`, `<lunid>`, `"ident": "..."`, `ser=`, `sernum="..."`, `SN:`, `sn :`, `ID_SERIAL_SHORT=`, and by-id names (`ata-MAKE_SERIAL`, `wwn-0x...`). If the same number stands behind a known
label in any file, the tool finds it here too, but only from 6 characters on. Cure: add these labels. For what is left, `--check` could name lines with "serial" and no word behind it.

**E3.** `saved_entry=ID-VERSION`, `vmlinuz-0-rescue-ID`, `/var/log/journal/ID/`, `-- Boot ID --`. **This one is no theory:** I ran the tool on a scratch copy of the evidence that is in the repository. The first two forms were still there afterwards,
well over a hundred times. Cure: take these places as sources of the machine ID, and then replace it everywhere, as for a UUID.

In that copy no known hardware address or UUID was left in another spelling. The other forms of E1 and E2 did not occur there; evidence with disks would bring them.

**E8.** An address, a UUID or a serial number cut by a line end stays. Of `Serial Number: MADEUP` with the rest on the next line, the rest stays. A real cure is hard; at least the head must say it.

## Words

**E4.** *Two values, one word.* The pattern for `DISK-` takes `p1` or `s1` at the end for a partition, but looks at neither case. `DISK-MADEUPS123` and `DISK-MADEUPS456` become `DISK-SERIAL-1S123` and `DISK-SERIAL-1S456`: one word for
two disks, and the end of the number is published. Many makers' numbers end so. Cure: only a small `p` or `s`, and prefer the number that `ident:` gives. Also: two serial numbers that differ
only in case get their own words behind a label, but where they stand alone both get the last one's.

**E5.** *One value, two words:* a WWN with and without `0x`, as `smartctl` spaces it, and in upper case; `ADDRESS:22` beside `ADDRESS`; `/home/NAME@snap` beside `/home/NAME`.

What held: near values stay apart, and all other spellings of one hardware address (short octets, dashes, dots, bare, IPv6, eight octets) get one word.

## Damage

**E6.** Without quotes a labelled value goes to the end of the line. `Serial Number: X, firmware 1.2, 500107862016 bytes` keeps nothing behind the number, and `smbios.system.serial=X hw.physmem=N` loses `hw.physmem`. In JSON a serial number written as a number takes the comma with
it, and the file is no JSON any more. Cure: end at a comma, or at a space before `NAME=`; put quotes around a word that replaces a JSON number.

**E7.** A serial number of eight digits, such as a cheap USB stick has, is replaced wherever that number stands: `bytes=20120501` becomes `bytes=SERIAL-1`. One that looks like a short commit does the same to the commit. `26-12-25-10-11-12` becomes a
hardware address. Tried without a test: so do six numbers with colons, such as `1:2:3:4:5:6`, and a version `10.1.2.3` becomes an address. Cure: a number of digits only, only behind its label; no address with dashes that is a date.

What held: 40, 64 and unlabelled 32 hex digits, a bare count of 12, PCI places, times, pool GUIDs and long counters stay.

## Files

Held: read-only files keep their mode; a folder that cannot be written changes nothing anywhere; a file that cannot be read is exit 2, never "clean"; bytes and names that are no text; hard links (each name gets its own new file, and one outside stays as it was); a
file or folder that becomes a link while it runs is refused, and the target stays; SIGKILL at six moments leaves each file whole, old or new; a second run changed nothing in 20 000 random texts.

**E9.** Two holes:
- All files are compared first and renamed after that. A line that a later file gets during the renames **is lost**, with exit 0. Cure: compare again right before each rename.
- After a kill the files `.HEX.scrub-PID` stay. The next run takes them for evidence, cleans them and says nothing; `git add` would take them. And if some files were renamed already, the next run gives the same address a second word. "Run it again" is thus wrong advice: **keep the raw evidence and start again from a new copy**. Cure: refuse
  a folder that holds such files, and say that in the head.

**E10.** For each value `--check` counts the lines from the start of the file. 1 MB with 20 000 addresses took 4 s, and 4 MB with 80 000 was not done after 50 s; cleaning that file took 5 s. Also slow, but bearable: 10 000 different UUIDs 13 s, all evidence in the repository about 2 minutes.

## The lab's own addresses

**The list is right.** Each one stands in a document or script of this repository already, none can be reached from outside, and they are what makes the evidence readable. It is narrow: single hosts of the real LAN, and neighbours are replaced. Two
of them, Rocky and f3 on `vm-public`, are real machines of the owner; they stay public only because they are so already. Older documents also name other addresses of f3; the tool replaces those, which is the safe side. New entries should need a document that names them, as the comments do now.

## What the tool says of itself

"Read the evidence all the same" is the right sentence, and names of hosts and users, keys and IPv6 are named. Missing from "Not seen", all tried:
- a value cut by a line end (E8), and one beside a letter while E1 is open;
- a UUID or hardware address without separators that stands nowhere in its full form;
- escaped or encoded text: `%3A`, `%2D`, `\x2d` (systemd's unit names), base64;
- `hostid`, which names a host as a UUID does, and pool and vdev GUIDs;
- short disk identifiers (`ABCD-1234`, `PARTUUID` of an MBR), `eui.` and `naa.` names;
- a home path without its first slash (`home/NAME` in a list of an archive), with `\/`, or below another folder (`/mnt/home/NAME`);
- that after a cut the run must start from a new copy (E9).

The line in `docs/Test-automation.md` should not say "replaces ... serial numbers" without "where it knows the label".

## What ran

- `evidence-scrub-review-1-tests` on top of `49bd05ad`: `tools/lab/test_evidence_scrub_review1.py`, 29 tests, 17 marked `expectedFailure`; with the marks off each fails for the reason given here. All values are made up. No other file changed.
- On btrfs, as root and as nobody, with PIDs over 150 000: green (as root two are skipped, for root may read and write everything).
- The tool on a scratch copy of the evidence in the repository. Only counts and shapes were looked at; nothing of it is here or in a test.
- The quick set of `ea0f7397` against `2555ac08`: PASS, with golangci-lint 2.16.0. It runs no test of this tool.
- No Go package changed, so there is no package that uses one only in its tests.
- Not run: the author's 38 tests on their own, the full suite, any lab host. "By reading" has no test.
