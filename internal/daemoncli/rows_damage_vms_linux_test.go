package daemoncli

// A damaged journal in VMs (task br3; row D02 of docs/Integration-tests.md).

import (
	"bytes"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/takeover"
)

const rowLost = "NEEDS_OPERATOR(replica-lost)"

// rowDamage is the beginning of a shell script, run in the folder of the node's own journal with the most
// frames, each a file. A start behind the power cut begins another journal.
const rowDamage = `set -e
cd "$(find %[1]s/control -path '*/origin-v3/*/%[2]s/*' -name 's*.hfsn' | xargs -n 1 dirname | sort | uniq -c | sort -n | tail -1 | awk '{print $2}')"
last=$(ls s*.hfsn | tail -1); middle=$(ls s*.hfsn | awk '{n[NR]=$0} END {print n[int(NR/2)]}')
half() { dd if="$1" bs=1 count=$(($(stat -f %%z "$1") / 2)) 2>/dev/null; }
`

// frames runs a script over the own journal of node m.
func (x *takeoverVMs) frames(m int, script string) string {
	x.t.Helper()
	return strings.TrimSpace(string(x.on(m, nil, fmt.Sprintf(rowDamage, x.dir, x.configs[m].NodeID)+script)))
}

// beginsFrame writes the first half of the frame that would come next in that journal, as a cut within the write leaves it.
func (x *takeoverVMs) beginsFrame(m int) (name string) {
	x.t.Helper()
	r, err := record.DecodeNormal(x.on(m, nil, fmt.Sprintf(rowDamage, x.dir, x.configs[m].NodeID)+`cat "$last"`))
	if err != nil {
		x.t.Fatal(err)
	}
	r.Sequence++
	raw, err := record.EncodeNormal(r)
	if err != nil {
		x.t.Fatal(err)
	}
	name = fmt.Sprintf("s%020d.hfsn", r.Sequence)
	x.on(m, bytes.NewReader(raw[:len(raw)/2]), fmt.Sprintf(rowDamage, x.dir, x.configs[m].NodeID)+`umask 077; [ ! -e `+name+` ] && cat >`+name)
	return name
}

// startsBare starts the daemon at m again, in the same guest and without clients.
func (x *takeoverVMs) startsBare(m int) {
	x.t.Helper()
	x.flags = ""
	x.earlier[m] += x.logs[m].String() + "\n"
	x.launches(m, false)
	x.gone[m] = false
}

// D02: all nodes lose their power, and C's own journal is damaged meanwhile. An end in the middle of a frame that B has whole, and a
// changed byte in the middle are each found as C starts: no takeover begins, no client is told anything, and the frames at C stay as they are. Each
// time C's disk goes back to a snapshot from before its clients' last writes, and disk-fill brings those back from the disks of the other two,
// and the starts on the damaged disk from there. At the end of its journal stands the beginning of a frame that was never whole, as a cut
// within a write leaves it. That one counts as never written: the cold start at C finishes, with every confirmed call.
func TestLabRowDamagedJournalThreeVMs(t *testing.T) {
	s := &vmSnapshots{}
	x := newRowVMs(t, func(x *takeoverVMs) {
		s.labVMs = x.labVMs
		x.prepared = s.datasets
	})
	both := func(do string) string {
		return do + " " + s.dataset(2, "control") + "@older && " + do + " " + s.dataset(2, "journal") + "@older"
	}
	x.on(2, nil, both("zfs snapshot"))
	x.goesOn(2, 2*vmFiles)
	x.rowsGoOn(2, 5)
	x.on(2, nil, "touch "+x.client(2)+"/hold "+x.client(2)+"/rows-hold")
	x.restsWell(2)
	for m := range x.configs {
		x.gone[m] = true
		x.host("cut", m)
	}
	t.Log("all have lost their power")
	for m := range x.configs {
		x.brokerStops(m)
		if err := x.startsGuest(m); err != nil {
			t.Fatal(err)
		}
		if m != 2 {
			x.relaunches(m)
		}
	}
	x.on(1, nil, "touch "+x.client(1)+"/rows")
	// C's last frames are no part of a write, and perhaps nobody else has them. So the damage is at the last one that B has.
	told := strings.TrimSpace(string(x.on(1, nil, "find "+x.dir+"/control -path '*/replica-v3/*/"+x.configs[2].NodeID+"/*' -name 's*.hfsn' | xargs -n 1 basename | sort | tail -1")))
	const sum = "cat s*.hfsn | sha256"
	for n, damage := range []struct{ what, do, block, reason string }{
		{"an end within a frame that B has whole", `f=` + told + `; rm -f $(ls s*.hfsn | awk -v f="$f" '$0 > f'); half "$f" >/var/tmp/half; cat /var/tmp/half >"$f"; echo "$f, and the last one was $last"`, takeover.BlockDiscovery, "was cut off at frame"},
		{"a changed byte in the middle", `f=$middle; at=$(($(stat -f %z "$f") / 2)); before=$(sha256 -q "$f"); c=377
[ "$(dd if="$f" bs=1 skip=$at count=1 2>/dev/null | od -An -to1 | tr -d ' ')" != 377 ] || c=000
printf "\\$c" | dd of="$f" bs=1 seek=$at conv=notrunc 2>/dev/null; [ "$before" != "$(sha256 -q "$f")" ]; echo "$f"`, rowLost, ""},
	} {
		t.Log(damage.what, " in C's own journal: ", x.frames(2, damage.do))
		before := x.frames(2, sum)
		x.startsBare(2)
		x.until("a refusal because of the disk of C", func() error {
			var r admin.TakeoverReply
			out, err := x.try(2, nil, x.program()+"takeover-start"+x.named()+" --cold")
			if e := json.Unmarshal(out, &r); e != nil {
				return fmt.Errorf("%w: %w", e, err)
			}
			if r.Attempt != "" {
				t.Fatalf("a takeover began: %s", out)
			}
			if !slices.ContainsFunc(r.Refused, func(b admin.PlanLine) bool {
				return b.Name == damage.block && strings.Contains(b.Reason, damage.reason)
			}) {
				return fmt.Errorf("%+v", r.Refused)
			}
			for _, b := range r.Refused {
				t.Logf("%s: %s", b.Name, b.Reason)
			}
			return nil
		})
		lag, err := x.lag(2)
		if err != nil || lag.EarlierUnknown == "" {
			t.Errorf("C does not say that a journal cannot be read: %v", err)
		}
		t.Log("C says: ", lag.EarlierUnknown)
		x.quiet(damage.what, 1)
		if is := x.frames(2, sum); is != before {
			t.Errorf("the journal of C changed: %s, %s", is, before)
		}
		x.gone[2] = true
		x.term(2)

		damaged := x.dir + "/damaged" + itoa(n) // a copy without the journals, in the place of the disk that an operator keeps
		x.on(2, nil, "mkdir -m 700 "+damaged+" && cd "+x.dir+"/control && tar -cf - --one-file-system --exclude '*.sock' . | tar -xpf - -C "+damaged+" && "+both("zfs rollback -r"))
		fill := x.program() + "disk-fill --config " + x.dir + "/config.json --a " + x.dir + "/disk-a --b " + x.dir + "/disk-b --starts " + damaged
		s.pictures(2, fmt.Sprintf("picture%d", n), map[string]int{"disk-b": 1}, map[string]int{"disk-a": 0})
		look := string(x.on(2, nil, fill))
		t.Log(look)
		if own := regexp.MustCompile(`its own journal \S+ ends at frame \d+\. Frames`); !own.MatchString(look) {
			t.Error("disk-fill brings nothing of C's own journal")
		}
		out, err := x.tryFor(20*time.Minute, 2, nil, fill+" --confirm")
		if err != nil {
			t.Fatal(err)
		}
		t.Logf("%s", out)
	}
	// The daemons of the starts on the damaged disk ended, but their guest lives, so that is stopped too.
	x.host("cut", 2)
	x.brokerStops(2)
	if err := x.startsGuest(2); err != nil {
		t.Fatal(err)
	}
	t.Log("the beginning of a frame behind the last one of C: ", x.beginsFrame(2))
	x.relaunches(2)
	x.on(2, nil, "touch "+x.client(2)+"/rows")
	attempt := x.begins(" --cold")
	x.gone[0] = true // the broker stops it
	x.ends(attempt, nil)
	x.rowsGoOn(2, 5)
	x.rowsShow(2, "bcf")
}
