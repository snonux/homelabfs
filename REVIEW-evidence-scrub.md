# Review of evidence-scrub: cleaning run evidence before it is public

> **What:** independent review, report only, of `49bd05ad` (`evidence-scrub`): `tools/lab/evidence_scrub.py` and its line in
> `docs/Test-automation.md`. **Read it** before evidence that the tool cleaned is committed. **Sections:** verdict, conditions, what it lets
> through, words, damage, files, the lab's addresses, what the tool says of itself, what ran; then **part 2**, the look at the cures,
> `864d5d70`, F1 to F6; then **part 3**, the last look at `3707f522`, G1 to G4; then **part 4**, the look at `29b7ea80`, which has the conditions that are open: H1 to H4.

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

# Part 2: the cures, `864d5d70`

## Verdict: PASS with conditions, none before the merge

E1 to E10 are cured as I reported them. On the evidence of this repository the new scanner did what it should: **only the values changed.** With forms of my own I still found
values that stay without a word, and one crash that a script can take for success.

| # | What | Due |
|---|---|---|
| F1 | A disk's name that ends in `_` ends the program with a traceback and **exit 1**; nothing is cleaned | before the first evidence that the tool cleaned is committed |
| F2 | Addresses and UUIDs in other dress, or only begun: not replaced, not named, not in the head | the same; for those only begun or cut twice, a line in the head is enough |
| F6 | Checksums that the evidence holds of its own files are wrong after the cleaning, and nothing says so | the same; a line in the head and in the output is enough |
| F3 | A part of a disk's number, or the last octet of an address, can stay | before evidence with disks is committed |
| F4 | Columns behind a labelled value are lost without "look at this" | the same as F3 |
| F5 | `argparse` prints arguments that it did not want | before the tool is made part of a run's script |

Each has a test marked `expectedFailure`.

## Your questions

**Is a part of a value ever published?** Yes, without a word in F3's first four cases, and named in the fifth.

**Is evidence ever lost behind a label?** Yes, F4. What the first look had is cured: commas, `NAME=`, JSON numbers, also in JSON inside JSON.

**Does "clean" come with something left that the head does not name?** Yes, F2.

**Does `--check` print a value?** Not in the names of files and folders in the forms that the scanner knows, also not in the traceback of F1. It does for a name with underscores (F2), and by `argparse` (F5).

## The three decisions

**"Look at this" gives exit 1 also when cleaning: right.** A person has to decide before the commit, so it must not look like success. The fear that it is always 1 is not borne out: on all 5206 files of the
old evidence there was not one such line. But 1 must then mean only that. Python's own exit after a traceback is 1 as well: F1.

**The run after a cut refuses: right, and better than what my test asked.** Equal words after a cut would need the values written down beside the evidence, which is what nobody wants there. The change of my test is right. It also refuses after a cut
before the first rename, where nothing had changed yet; that costs a new copy and no more.

**A seventh part after an address is replaced and named: right** for one with a letter, as it can be the address's own. For one of digits the tool keeps it, as a port. `vlan_5:ADDRESS` with an address that ends in digits then
becomes `MAC-1:11`: the word holds the vlan, and the last octet stays. It is named, but where the address is not known from elsewhere, replacing all seven is the safe side.

## The conditions

**F1.** `by-id/ata-Make_`, `ID_SERIAL=Make_` and the like, as a script prints them with an empty variable: `disk_names` uses a match that is not there. The program stops, no file is touched, and the exit is 1, which the head explains as "cleaned, but look". A script
would go on and commit raw evidence. Cure: the missing match, and any exception that is not expected becomes "REFUSED, nothing was changed" (or how many files were) with exit 2, by its type only.

**F2.** Not replaced, not named, and "clean":
- `nmcli -t` escapes colons, `02\:00\:...`, and the lab's Rocky has NetworkManager; `\:` is not among the escapes;
- an address or UUID with underscores, as scripts make names of them, and an address with blanks;
- `grep --color`: a colour inside a value becomes a blank there, and the value falls apart. Cure: a colour is nothing at all, but still a boundary: try both;
- a UUID without its end, five octets, a value in two rows of a table or on three lines. The head names a cut only for the serial number.

**F3.** `DISK-AB%2FCD12` leaves `%2FCD12`, for the slash is read before the name ends. `DISK-X:77`, a quote inside a quoted number and a `<` inside one without quotes do the same. Cure: "look at this" wherever something other than a blank follows the
cut directly. The fifth case is the vlan above.

**F4.** `Serial Number: X 5400 RPM`, `serial number  X    512`, `WWN: X 500107862016 512` and `Serial Number: X DATE OK` lose all behind X. The scanner sees an end only before `NAME=`, `Name:`, a comma or a word in small letters. Cure: a WWN ends after its 16 or 32 digits; for the
others, name the line when the value holds a blank.

**F5.** With a shell pattern that gives two folders, `argparse` prints the second name. Cure: an own message without the argument.

**F6.** One run's evidence holds a list of checksums of its own files. All 1558 entries that I could check in the repository fit before the cleaning; **716 of them, all in one run, did not fit after it**. A reader would take that for damage. Cure: say it in the head, and name lists whose
files were changed. The lists themselves should stay as they are: they are of the raw evidence.

Small, and tried without a test: `10.001.001.001`, `C:\Users\NAME` and the hexadecimal addresses of `/proc/net/tcp` are not seen; `by-id/scsi-3WWN` and `WWN` get two words; a serial number of 16 digits is also replaced where a counter
has the same digits. The first three belong into the head.

## The scratch copy of the evidence

Compared by a program of its own, by counts and shapes only:

| | |
|---|---|
| Files | 5206 read as text; 1733 changed |
| Replaced | MAC 2544, UUID 11983, HOME 6077, ADDR 1399, SERIAL 0; to look at: 0 |
| Lines that differ in anything but a value | 0; the number of lines is the same in every file |
| Replaced text that has not the shape of its kind | 0 (6 addresses stand in reverse order, as a name server is asked) |
| Words with more than one value | 0 (one address stands also in its IPv6 form) |
| JSON files that parsed before | 1496; 698 of them changed; 0 no longer parse |
| All words of 40 and of 64 hex digits, and all dates with times | the same, in number and content |
| Second run | finds nothing |

Against the first look 203 UUIDs more are found, which are the machine IDs of E3, and the 6 reversed addresses. No other hex form of an address or UUID was left that my wider patterns find. The run took 66 s, half of before.

## What ran

- `evidence-scrub-review-1-tests` at `2ac606fb`, on top of `864d5d70`: `tools/lab/test_evidence_scrub_review2.py`, 16 tests, 10 marked `expectedFailure`; with the marks off each fails for the reason given here. All values are made up. No product file changed.
- On btrfs, as root and as nobody, with PIDs over 150 000: these, and the 30 of the first look as the author has them: green.
- Large and long: 1 MB lines of JSON, hex, letters and colons, 100 000 blanks and backslashes: at most 5 s each; 8 MB of text 20 s.
- `864d5d70` contains `origin/main`. Not run: the author's own tests, the quick set, the full suite, any lab host.

# Part 3: the last look, `3707f522`

## Verdict: PASS with conditions. The tool may clean its first evidence, if that has no serial numbers of disks and no colours in it

F1 to F6 are cured. Measured as agreed: a gap is what is neither found nor named, a value that is printed, evidence lost without a word, or a wrong exit status.

| # | What | Due |
|---|---|---|
| G1 | `"serial"`, `SERIAL=` and `ser=` take one word, also inside quotes: of `"serial": "MADE7 X12"` the `X12` stays, and `"MADE 7X"`, `"AB CD 7"` and `"AB,12"` stay whole. The kernel's `Serial Number MADE 7X1` leaves `7X1`. Nothing is said | before evidence with disks is committed |
| G2 | Columns behind `ident:` are still lost without a word (F4) | the same |
| G3 | What follows a colour is read as part of an address or a home path: in `10.1.1.1`, colour, `5` the 5 is lost, and the word is that of `10.1.1.15`. Only serial numbers are named for it | before evidence with colours is committed |
| G4 | Small: an address of digits that could be a date is named with dashes, but not with underscores; `python3 -OO` ends with a traceback and exit 1 | when the file is next changed |

Each has a test marked `expectedFailure`. Cures: G1, inside quotes the value goes to the closing quote; behind the kernel's label a second word is named. G2, name a value with a blank here too. G3, say "look at this" for every kind with a colour in it.

**No value was printed** in anything I tried: names, arguments, errors, a stop among the renames. A full or closed output gives exit 2.

## The three decisions

- **Checksums that no longer fit are listed and do not change the status: right.** It is no fault, and a person can do nothing about it. An MD5 gives exit 1 all the same, for 32 digits can be a UUID; that is the safe side, but the tool could leave out those that it has
  itself recognised.
- **Seven parts are replaced whole if the address is not known: right.** A lost port is named, a kept octet would be published. With the address known, `:22` stays.
- **Six bytes behind a colon and a tab are not named: right.** The head says so. It holds for a known address too, which is rare in machine code and does no harm.

## The scratch copy of the evidence

By counts and shapes: only values changed, all 1496 JSON files still parse, "look at this" stands nowhere. New are two addresses with escaped colons, as `nmcli -t` prints them: **F2 was no theory.** The lists of checksums that no longer fit are named.

## What ran

`evidence-scrub-review-1-tests` at `653467db`: `tools/lab/test_evidence_scrub_review3.py`, 13 tests, 6 marked. These and the tests of the first two looks are green on btrfs, as root and as nobody, with PIDs over 150 000. Not run: the author's own tests, the quick set, the full suite.

# Part 4: the cures of G1 to G4, `29b7ea80`

## Verdict: PASS with conditions. Evidence with serial numbers of disks: yes. Evidence with colour codes: not before H1, H2 and H4

Range `3707f522..29b7ea80`. The measure is that of part 3.

| Cure | Judged |
|---|---|
| G1, a serial number of several words | cured for all the forms of part 3; two small ones are left (H3) |
| G2, columns behind `ident:` | cured: named |
| G3, a colour behind an address or a path | cured for what part 3 had, two addresses get two words; **the cure opened H1, H2 and H4** |
| G4, digits with `_`; `python3 -OO` | both cured |

| # | What | Due |
|---|---|---|
| H1 | **New, from the comparison of the two readings.** `/home/anna.`, colour, `smith`: only `/home/anna` is replaced, `smith` stays, without a word. The same if the name goes on behind the colour with a letter that is not ASCII. Before the cure the whole name was replaced. The path of the shorter reading ends before the dot, so `MORE_NAME` does not find the colour directly behind it, and the longer reading is dropped | before evidence with colours is cleaned |
| H2 | **New.** A value with a colour inside is no longer learned, also if it has one reading only. After `grep --color` has marked a part of a hardware address, the same address without separators in another file stays, without a word; the head promises it for an address that stands somewhere in full form. A UUID without dashes is still named | the same |
| H3 | Small, and older than this range: behind a short label, without quotes, a last word of one capital letter or digit stays (`serial: MADE7 X`), and `"serial": "AB\"CD12"` stays whole. The head names neither | when the file is next changed |
| H4 | **New.** `by-id/ata-Make_Disk_NUMBER-`, colour, `part`, colour, `1`, as `grep --color part` prints it: after the cleaning the rest looks like a value once more, and the tool refuses the whole folder. Nothing is lost and exit 2 is right, but that folder cannot be cleaned. `3707f522` could | with H1 |

Each has a test marked `expectedFailure`. Cures: H1, drop the longer reading only if what stands between the end of the shorter one and the colour, and behind it, cannot be part of a name; if in doubt, take the longer one and name it. H2, learn a value with a colour inside if `two_ends` finds no
other reading. H4, let a word that the tool wrote itself count as cleaned, with what is left of `-partN` behind it.

## The author's decisions

- **`lunname:` is treated like `ident:`: right.** For an ATA disk it holds maker, model and number in columns. All of it is replaced, and it is named. The model is lost there, but it stands elsewhere.
- **Several words with small letters behind a short label are not found, but the head says so: right.** `serial` also stands in sentences; `serial console 5 on` stays as it is. In quotes and behind the long labels they are found.

## Before evidence with disks

The tool needs the number once behind a label. **Tables do not count**: `lsblk -o NAME,SERIAL`, `nvme list` and a bare `/sys/…/serial` show a number that is not seen if no `smartctl`, `geom` or kernel line in the same folder has it with a label. The head says this; whoever cleans must know it.

## The scratch copy of the evidence

Byte for byte the same result as with `3707f522`: 1733 of 5206 files, nothing to look at, all JSON files still parse, a second run finds nothing. **No file in it has a colour code or a labelled serial number**, so it proves nothing about G1 to G3; those rest on made-up text. The run time is unchanged.

## What ran

- About 165 000 made-up lines with one to three colours at random places. The only value left without a word was H1, and the only refusals were H4. The first 130 000 of them at `3707f522` gave neither.
- `evidence-scrub-review-1-tests` at `1d411cdf`: `tools/lab/test_evidence_scrub_review4.py`, 11 tests, 6 marked. It and the tests of the first three looks are green on btrfs, as root and as nobody, with PIDs over 150 000.
- Not run: the author's own tests, the quick set, the full suite.
