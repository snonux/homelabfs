//go:build linux

package daemoncli

// The third node is given up on a volume that decides transactions, where nobody writes without it in the end (Takeover, part 25; Transactions, part
// 18, items 5 and 8).

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
)

// writesUntilFull writes at B until A takes no more, as its journal has 48 MiB that C lacks.
func (l *txnLab) writesUntilFull(name string) (last string) {
	l.t.Helper()
	x := l.x
	file := x.must(1, fsapi.Command{Operation: fsapi.Lookup, Unreferenced: true, Parent: x.root(1), Name: name}).Attr.Object
	for n, since := 0, time.Now(); ; {
		body := strings.Repeat(string(rune('a'+n%26)), 16<<10)
		_, err := x.call(1, clientRoot, fsapi.Command{Operation: fsapi.Write, Object: file, Data: []byte(body)})
		switch {
		case err == nil:
			n, last, since = n+1, body, time.Now()
		case errors.Is(err, fsapi.NoSpace):
			l.t.Logf("%d writes, then %v", n, err)
			if n < 500 {
				l.t.Fatal("too few")
			}
			return last
		case !errors.Is(err, fsapi.Unavailable) && !inDoubt(err) || time.Since(since) > 2*time.Minute:
			x.tells()
			l.t.Fatal(n, err)
		default:
			time.Sleep(10 * time.Millisecond)
		}
	}
}

// C's node is gone in each way that stops a volume with transactions, or will stop it. The one command at A ends that, with A and B in the launches
// that they had. Each transaction has the answer that it had, and A decides new ones. C comes back, on its disk or on a new one, and then A is lost:
// B and C go on with all of it.
func TestTransactionsGoOnWithoutC(t *testing.T) {
	for name, c := range map[string]struct {
		goes    func(l *txnLab, mark string)
		newDisk bool
		more    []string
	}{
		"disk": { // it is gone in the middle of a write of its own
			func(l *txnLab, mark string) {
				l.p.write(1, 2)
				l.cutsWithAGrant(2, mark)
				l.stopOne(2)
				if _, err := l.p.call(1, clientRoot, createCommand(l.p.root(1), "refused")); err == nil {
					l.t.Fatal("B writes beside the slot of C")
				}
				if err := os.Remove(mark); err != nil {
					l.t.Fatal(err)
				}
			}, true, nil,
		},
		"long": {func(l *txnLab, _ string) {
			l.stopOne(2)
			body := l.writesUntilFull("three")
			l.x.shows(1, "three", body[:100]) // as much as it reads
		}, false, nil},
		"again": {func(l *txnLab, _ string) {
			c := &coldLab{wholeLab: l.wholeLab}
			c.goesDown(2)
			l.moves("two", "four")
			c.rises(2, 42)
			c.joined2(2)
			l.stopOne(2)
		}, true, []string{"--stops-recorded"}},
	} {
		t.Run(name, func(t *testing.T) {
			mark := filepath.Join(t.TempDir(), "cut")
			l := newTxnLab(t, slowThird(mark))
			l.losesC()
			x, p := l.x, l.p
			was := [2]record.Launch{launchOf(l.serves[0]), launchOf(l.serves[1])}
			x.file(1, "one", "of B")
			x.file(2, "two", "of C")
			first := l.moves("one", "three")
			none := x.rename("nothing", "elsewhere")
			c.goes(l, mark)
			second := l.givesCUp(c.more...)
			p.ends()
			p.await("the first write", func() bool { return l.serves[0].node.Replication().FirstWriteWait() == nil })
			if now := [2]record.Launch{launchOf(l.serves[0]), launchOf(l.serves[1])}; now != was {
				t.Errorf("started again: %v, %v", was, now)
			}
			l.firstRead(1)
			x.register()
			l.repeats(1, "one", "three", first)
			l.repeats(2, "nothing", "elsewhere", none)
			x.file(1, "new", "of B")
			name := l.changesAt(1, "new", 100)
			if c.newDisk {
				l.losesDisk(2)
				l.bringsNewDisk(0, 2, 4)
				l.p.ontoCopy(2) // it has the configuration
				l.startsUnder(2, second)
			} else {
				l.comesBackTo(2, second)
			}
			name = l.changesAt(1, name, 100)
			for _, of := range []int{0, 1} {
				p.await("the copy of daemon "+itoa(of)+" at C", func() bool { return p.behind(of, 2) == 0 })
			}
			last, number := l.moves(name, "of A that stayed"), x.number
			if c.newDisk {
				l.hasFloors(2, []string{"--volume", l.configs[0].VolumeID, "--lost-node", l.configs[0].NodeID, "--authority", hexHash(second)})
			}
			l.losesAThen(second, nil)
			l.firstRead(2)
			x.at = 1
			x.register()
			l.repeats(1, "one", "three", first)
			l.repeats(number, name, "of A that stayed", last)
			x.shows(2, "of A that stayed", "99 B")
			l.moves("of A that stayed", "at last")
			x.shows(2, "at last", "99 B")
		})
	}
}
