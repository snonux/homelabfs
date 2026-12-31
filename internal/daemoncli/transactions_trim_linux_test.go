//go:build linux

package daemoncli

// The trim that all_origin_transactions brings (docs/spec/Transactions/20-the-trim-in-a-daemon.md), with three real daemons.

import (
	"bytes"
	"encoding/binary"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
)

// trimsSoon gives the daemons small instances and a short pause, so that a test with a few hundred changes has trims.
func trimsSoon(o *serveOptions) {
	o.trimPause = 100 * time.Millisecond
	o.journals = segment.OriginLimits{Instance: segment.Limits{Segments: 96, Bytes: 8 << 20}}
}

// trimmed waits until each of the nodes trimmed its own journal and its copies of the others'.
func (l *txnLab) trimmed(nodes ...int) {
	l.t.Helper()
	for _, m := range nodes {
		l.p.await("the trims of daemon "+itoa(m), func() bool {
			origins := map[string]bool{}
			for _, s := range l.x.retention(m).Streams {
				if s.Trims > 0 {
					origins[s.StreamOrigin] = true
				}
			}
			return len(origins) == len(nodes)
		})
	}
}

// Three daemons trim below their agreed starts while the volume is in use, and a plan of a takeover goes on finding nothing against it. Then A is lost, and the
// successor has all that was answered. Once the lost node is back, what is left of the authority before goes from each disk.
func TestTheDaemonsTrimBelowTheirStarts(t *testing.T) {
	l := newTxnLab(t)
	x, p := l.x, l.p
	x.file(1, "one", "of B")
	first := l.moves("one", "three")
	name := l.changesAt(1, "three", 150)
	name = l.changes(name, 150)
	l.trimmed(0, 1, 2)
	for range 4 {
		name = l.changes(name, 40)
		if got := planNamesOf(l.plan(2, l.named()...).Blocks); len(got) != 0 {
			t.Errorf("the plan has %v", got)
		}
	}
	last := l.moves(name, "at the end")
	number := x.number

	second, copied := l.comesBack()
	x.at = 1
	x.register()
	l.repeats(1, "one", "three", first)
	l.repeats(number, name, "at the end", last)
	x.shows(2, "at the end", "399B") // over "149" over "of B"
	for _, name := range copied {
		l.brings(name)
	}
	p.startsOnCopy(0)
	p.await("A under the successor", func() bool { return l.follows(second) })
	name = l.changes("at the end", 200)
	x.shows(2, name, "199B")
	for m := range 3 {
		p.await("the end of the journals of before at daemon "+itoa(m), func() bool {
			marks, err := os.ReadDir(filepath.Join(l.configs[m].ControlDir, "normal-journal", "origin-reclaim-v3"))
			for _, e := range marks {
				if strings.HasPrefix(e.Name(), "ended-") {
					return true
				}
			}
			t.Log(err, len(marks))
			return false
		})
	}
}

// A volume takes more than a takeover makes a report of (record.MaxReportWork), and B and C still take over from it, with the
// limits of a daemon. These are some 5,000 writes, so it runs only if asked for.
func TestATakeoverBehindMoreThanAReportTakes(t *testing.T) {
	if os.Getenv("HFS_TRIM_LONG") == "" {
		t.Skip("HFS_TRIM_LONG=1 runs it: some minutes")
	}
	l := newTxnLab(t, func(o *serveOptions) { o.trimPause, o.journals = 0, segment.OriginLimits{} })
	x := l.x
	const size, files = 12 << 10, 2
	var most, ever [3]int64 // what a disk had at once, and all that was seen there
	seen := map[string]bool{}
	look := func() {
		for m := range most {
			var all int64
			_ = filepath.WalkDir(filepath.Join(l.configs[m].ControlDir, "normal-journal"), func(path string, e fs.DirEntry, err error) error {
				if err != nil || e.IsDir() {
					return nil //nolint:nilerr // a trim takes files away meanwhile
				}
				if info, err := e.Info(); err == nil {
					all += info.Size()
					if !seen[path] {
						seen[path] = true
						ever[m] += info.Size()
					}
				}
				return nil
			})
			most[m] = max(most[m], all)
		}
	}
	var objects [files]fsapi.ObjectID
	for n := range files {
		x.file(1+n, "f"+itoa(n), "x")
		objects[n] = x.must(1+n, fsapi.Command{Operation: fsapi.Lookup, Unreferenced: true, Parent: x.root(1 + n), Name: "f" + itoa(n)}).Attr.Object
	}
	first := l.moves("f0", "g")
	data := bytes.Repeat([]byte("0123456789abcdef"), size/16)
	began, written, full := time.Now(), int64(0), 0
	for n := 0; min(ever[0], ever[1], ever[2]) < record.MaxReportWork+10<<20; n++ {
		binary.BigEndian.PutUint64(data, uint64(n))
		at := n % files
		l.p.await("write "+itoa(n), func() bool {
			_, err := x.call(1+at, clientRoot, fsapi.Command{Operation: fsapi.Write, Object: objects[at], Data: data})
			if errors.Is(err, fsapi.NoSpace) {
				full++ // the bytes of the receipts can be in the way for a moment (part 15, item 5)
			} else if err != nil && !errors.Is(err, fsapi.Unavailable) {
				t.Fatal(n, err)
			}
			return err == nil
		})
		written += size
		if n%25 == 0 {
			look()
		}
		if n%500 == 0 {
			t.Logf("%d MiB of data and %d of journals in %v; at most %d, %d and %d MiB on the disks; %d times NO_SPACE", written>>20, ever[0]>>20, time.Since(began).Round(time.Second), most[0]>>20, most[1]>>20, most[2]>>20, full)
		}
	}
	last := l.moves("g", "h")
	number := x.number
	if got := planNamesOf(l.plan(2, l.named()...).Blocks); len(got) != 0 {
		t.Fatalf("the plan has %v", got)
	}
	l.stopOne(0)
	attempt := l.begins(2)
	l.approves(l.waitsForAPerson(), attempt)
	l.takenOver(attempt)
	x.register()
	l.repeats(1, "f0", "g", first)
	l.repeats(number, "g", "h", last)
	l.moves("h", "f0")
	for _, all := range most {
		if all > record.MaxReportWork/2 {
			t.Errorf("up to %d MiB were on a disk", all>>20)
		}
	}
}
