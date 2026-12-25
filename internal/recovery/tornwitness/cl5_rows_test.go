package tornwitness

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"path"
	"slices"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// The test of all rows of docs/spec/Checkpoints-W3-noted-disks.md: every disk that the parts
// below give, and for each the one question of the repair, whether this disk is a witness for
// a journal of another node. It is one only if it is exactly what an honest node leaves: nothing
// below replica-lost-v3 (row 1), or a whole noting and a frame that proves (row 9). cl5Row.honest
// says that from the parts alone, without the scan. Whatever else a loss, a cut noting or a
// second loss leaves is refused, also a row that nobody thought of.

// cl5Row is one disk. The journals: old and young are of this disk's node, other is a copy of
// a third node's journal, and torn, of another node, is the journal in question.
type cl5Row struct {
	noteOld   int // of the own journal that is older than the noting: cl5Missing, cl5Whole, cl5TmpOnly, cl5EmptyDir
	noteYoung bool
	noteOther bool
	noteTorn  bool
	list      int // cl5Missing, cl5Exact, cl5Lacks, cl5TooMany, cl5Format1, cl5Half, cl5TmpOnly
	mark      int // cl5Missing, cl5Whole, cl5Half
	young     int // the own journal that the copy's frame names: cl5Whole, cl5CutEnd, cl5EmptyDir, cl5Missing
	copy      int // of torn: cl5Durable, cl5Frontier0, cl5NoFrontier, cl5Missing
	emptyTree bool
}

const (
	cl5Missing = iota
	cl5Whole
	cl5TmpOnly
	cl5EmptyDir
	cl5Exact
	cl5Lacks
	cl5TooMany
	cl5Format1
	cl5Half
	cl5CutEnd
	cl5Durable
	cl5Frontier0
	cl5NoFrontier
)

var cl5Old, cl5Young, cl5Other, cl5Gone = streamBy(11, 22), streamBy(11, 21), streamBy(12, 24), streamBy(11, 23)

// honest: the disk is what a node leaves that never noted anything, or whose last noting is
// whole and older than the journal that the copy's durable frontier names.
func (r cl5Row) honest() bool {
	nothing := r.noteOld == cl5Missing && !r.noteYoung && !r.noteOther && !r.noteTorn && r.list == cl5Missing && r.mark == cl5Missing && !r.emptyTree
	noting := r.noteOld == cl5Whole && r.noteOther && !r.noteYoung && !r.noteTorn && r.list == cl5Exact && r.mark == cl5Missing
	return nothing || noting && (r.young == cl5Whole || r.young == cl5CutEnd) && r.copy == cl5Durable
}

// noted lists the journals with a note, in whichever state.
func (r cl5Row) noted() (out []record.OriginStream) {
	for _, n := range []struct {
		there  bool
		stream record.OriginStream
	}{{r.noteOld != cl5Missing || r.mark != cl5Missing, cl5Old}, {r.noteYoung, cl5Young}, {r.noteOther, cl5Other}, {r.noteTorn, torn}} {
		if n.there {
			out = append(out, n.stream)
		}
	}
	return out
}

// cl5ListFile is the list in the format of the spec, written by hand.
func cl5ListFile(format, field string, names []record.OriginStream) []byte {
	texts := []string{}
	for _, s := range names {
		texts = append(texts, StreamText(s))
	}
	slices.Sort(texts)
	sum := sha256.Sum256([]byte(format + "\n" + strings.Join(texts, "\n") + "\n"))
	raw, _ := json.MarshalIndent(map[string]any{"format": format, field: texts, "check": hex.EncodeToString(sum[:])}, "", " ")
	return append(raw, '\n')
}

func (r cl5Row) putList(d disk) {
	const name = "replica-lost-v3/noted-own"
	exact := cl5ListFile("homelabfs.journal-noted-own/2", "noted", r.noted())
	switch r.list {
	case cl5Exact:
		d.put(name, exact)
	case cl5Lacks:
		d.put(name, cl5ListFile("homelabfs.journal-noted-own/2", "noted", r.noted()[min(1, len(r.noted())):]))
	case cl5TooMany:
		d.put(name, cl5ListFile("homelabfs.journal-noted-own/2", "noted", append(r.noted(), cl5Gone)))
	case cl5Format1:
		d.put(name, cl5ListFile("homelabfs.journal-noted-own/1", "own", slices.DeleteFunc(r.noted(), func(s record.OriginStream) bool { return s.Origin != cl5Old.Origin })))
	case cl5Half:
		d.put(name, exact[:len(exact)/2])
	case cl5TmpOnly:
		d.put("replica-lost-v3/tmp-7", exact)
	}
}

func (r cl5Row) putNotes(d disk) {
	t := d.t
	switch r.noteOld {
	case cl5Whole:
		d.put(fileOf("replica-lost-v3", cl5Old, "lost"), []byte("why\n"))
	case cl5TmpOnly:
		d.put(fileOf("replica-lost-v3", cl5Old, "tmp-3"), []byte("why\n"))
	case cl5EmptyDir:
		d.put(fileOf("replica-lost-v3", cl5Old, "x"), nil)
		if err := d.Unlink(t.Context(), fileOf("replica-lost-v3", cl5Old, "x")); err != nil {
			t.Fatal(err)
		}
	}
	for _, n := range []struct {
		there  bool
		stream record.OriginStream
	}{{r.noteYoung, cl5Young}, {r.noteOther, cl5Other}, {r.noteTorn, torn}} {
		if n.there {
			d.put(fileOf("replica-lost-v3", n.stream, "lost"), []byte("why\n"))
		}
	}
	if r.mark != cl5Missing {
		raw, err := ShortMark{Journal: StreamText(cl5Old), EndsAt: 2, Made: "2026-12-25T00:00:00Z", Starts: "1", Why: "a test"}.Encode()
		if err != nil {
			t.Fatal(err)
		}
		if r.mark == cl5Half {
			raw = raw[:len(raw)/2]
		}
		d.put(fileOf("replica-lost-v3", cl5Old, "short"), raw)
	}
	if r.emptyTree {
		if err := d.Mkdir(t.Context(), "replica-lost-v3", 0o700); err != nil {
			t.Fatal(err)
		}
	}
}

// disk builds the row.
func (r cl5Row) disk(t *testing.T) disk {
	d := newDisk(t)
	d.copyOf("origin-v3", cl5Old, 2)
	d.copyOf("replica-v3", cl5Other, 2)
	switch r.young {
	case cl5Whole:
		d.copyOf("origin-v3", cl5Young, 2)
	case cl5CutEnd:
		d.copyOf("origin-v3", cl5Young, 2)
		half := plainFrame(t, cl5Young, 3)
		d.put(fileOf("origin-v3", cl5Young, frameName(3)), half[:len(half)/2])
	case cl5EmptyDir:
		d.put(fileOf("origin-v3", cl5Young, "x"), nil)
		if err := d.Unlink(t.Context(), fileOf("origin-v3", cl5Young, "x")); err != nil {
			t.Fatal(err)
		}
	}
	if r.copy != cl5Missing {
		d.copyOf("replica-v3", torn, 2)
	}
	if r.copy == cl5Durable || r.copy == cl5Frontier0 {
		durable := uint64(1)
		if r.copy == cl5Frontier0 {
			durable = 0
		}
		d.put(fileOf("replica-v3", torn, frameName(3)), encode(t, torn, 3, record.NormalFrontier{Stream: cl5Young, Received: durable, Durable: durable}))
	}
	r.putNotes(d)
	r.putList(d)
	return d
}

// cl5Rows gives every row.
func cl5Rows() (out []cl5Row) {
	for _, old := range []int{cl5Missing, cl5Whole, cl5TmpOnly, cl5EmptyDir} {
		for _, list := range []int{cl5Missing, cl5Exact, cl5Lacks, cl5TooMany, cl5Format1, cl5Half, cl5TmpOnly} {
			for _, mark := range []int{cl5Missing, cl5Whole, cl5Half} {
				for _, young := range []int{cl5Whole, cl5CutEnd, cl5EmptyDir, cl5Missing} {
					for _, copy := range []int{cl5Durable, cl5Frontier0, cl5NoFrontier, cl5Missing} {
						for bits := range 8 {
							out = append(out, cl5Row{noteOld: old, noteYoung: bits&1 != 0, noteOther: bits&2 != 0, noteTorn: bits&4 != 0, list: list, mark: mark, young: young, copy: copy})
						}
						if old == cl5Missing && list == cl5Missing && mark == cl5Missing {
							out = append(out, cl5Row{young: young, copy: copy, emptyTree: true})
						}
					}
				}
			}
		}
	}
	return out
}

func TestCl5AllRows(t *testing.T) {
	rows := cl5Rows()
	witnesses, unread, refused, wrong := 0, 0, 0, 0
	for _, r := range rows {
		res, err := r.disk(t).scan(nil)
		witness := err == nil && cl5IsWitness(res)
		switch {
		case err != nil:
			unread++
		case witness:
			witnesses++
		default:
			refused++
		}
		if witness != r.honest() {
			if wrong++; wrong <= 8 {
				t.Errorf("a witness: %v, an honest disk: %v: %+v\n%+v %v", witness, r.honest(), r, cl5Told(res), err)
			}
		}
	}
	t.Logf("%d rows: %d witnesses, %d refused by the rule, %d disks that cannot be read; %d wrong", len(rows), witnesses, refused, unread, wrong)
	if witnesses == 0 || refused == 0 || unread == 0 {
		t.Error("the rows show too little")
	}
}

// cl5Told is what a failure prints of a scan.
func cl5Told(r Result) string {
	return fmt.Sprintf("noted %d, incomplete %q, younger %v, marked %d, lost %q", r.Noted, r.Incomplete, r.Younger, len(r.Marked), path.Base(r.Lost))
}
