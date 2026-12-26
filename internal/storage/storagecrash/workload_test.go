package storagecrash

import (
	"fmt"
	"math/rand/v2"
	"sort"

	"git.buetow.org/homelabfs/internal/fsapi"
)

// op is one model command of the workload. Only its mutating fsapi
// command changes the model; the lookups, opens and releases around it
// change no name or byte.
type op struct {
	Kind string // create, write, truncate, unlink, rename, reap
	Name string
	To   string // rename
	Off  int64  // write
	Data []byte // write
	Size int64  // truncate
}

func (o op) String() string {
	switch o.Kind {
	case "write":
		return fmt.Sprintf("write %s @%d +%d", o.Name, o.Off, len(o.Data))
	case "truncate":
		return fmt.Sprintf("truncate %s %d", o.Name, o.Size)
	case "rename":
		return fmt.Sprintf("rename %s %s", o.Name, o.To)
	}
	return o.Kind + " " + o.Name
}

// applyTo changes the model as an acknowledged o does.
func (o op) applyTo(m map[string][]byte) {
	switch o.Kind {
	case "create":
		m[o.Name] = []byte{}
	case "write":
		b := m[o.Name]
		if end := o.Off + int64(len(o.Data)); end > int64(len(b)) {
			b = append(b, make([]byte, end-int64(len(b)))...)
		}
		copy(b[o.Off:], o.Data)
		m[o.Name] = b
	case "truncate":
		b := m[o.Name]
		if o.Size <= int64(len(b)) {
			b = b[:o.Size]
		} else {
			b = append(b, make([]byte, o.Size-int64(len(b)))...)
		}
		m[o.Name] = b
	case "unlink", "reap":
		delete(m, o.Name)
	case "rename":
		m[o.To] = m[o.Name]
		delete(m, o.Name)
	}
}

func clone(m map[string][]byte) map[string][]byte {
	c := make(map[string][]byte, len(m))
	for k, v := range m {
		c[k] = append([]byte(nil), v...)
	}
	return c
}

// script is the seeded workload: n commands that all succeed on a fresh
// volume. Writes straddle block and group boundaries; renames and unlinks
// keep the live set small; reaps unlink a file that is held open.
func script(seed uint64, n int) []op { return seededScript(seed, n, 0, 300) }

// wideScript is script with growth in most writes and truncates: a write
// starts up to 9,000 bytes past the end, a Truncate goes up to 12,000 past
// it (free_test.go).
func wideScript(seed uint64, n int) []op { return seededScript(seed, n, 9000, 12000) }

// seededScript is script with writes that start up to past bytes after the
// end and truncates below up bytes after it.
func seededScript(seed uint64, n, past, up int) []op {
	rng := rand.New(rand.NewPCG(seed, 0xa65))
	m := map[string][]byte{}
	var ops []op
	next := 0
	names := func() []string {
		var out []string
		for k := range m {
			out = append(out, k)
		}
		sort.Strings(out)
		return out
	}
	for len(ops) < n {
		live := names()
		var o op
		switch k := rng.IntN(100); {
		case len(live) < 2 || k < 15 && len(live) < 8:
			o = op{Kind: "create", Name: fmt.Sprintf("f%03d", next)}
			next++
		case k < 55:
			name := live[rng.IntN(len(live))]
			size := 1 + rng.IntN(6000)
			data := make([]byte, size)
			for i := range data {
				data[i] = byte(rng.Uint32())
			}
			o = op{Kind: "write", Name: name, Off: int64(rng.IntN(len(m[name]) + past + 1)), Data: data}
		case k < 70:
			name := live[rng.IntN(len(live))]
			o = op{Kind: "truncate", Name: name, Size: int64(rng.IntN(len(m[name]) + up))}
		case k < 80:
			o = op{Kind: "rename", Name: live[rng.IntN(len(live))], To: fmt.Sprintf("f%03d", next)}
			next++
		case k < 90:
			o = op{Kind: "unlink", Name: live[rng.IntN(len(live))]}
		default:
			o = op{Kind: "reap", Name: live[rng.IntN(len(live))]}
		}
		o.applyTo(m)
		ops = append(ops, o)
	}
	return ops
}

// run drives o on the service. report brackets the mutating command ("S"
// before it is sent, "A" after its reply); beforeReap runs just before the
// release that lets a reaped file be reclaimed.
func (n *node) run(o op, report func(string), beforeReap func()) error {
	root := n.c.Storage.Root
	mutate := func(c fsapi.Command) (fsapi.Result, error) {
		report("S")
		r, err := n.must(c)
		if err == nil {
			report("A")
		}
		return r, err
	}
	switch o.Kind {
	case "create":
		return n.create(o, mutate)
	case "write", "truncate":
		return n.write(o, mutate)
	case "rename":
		_, err := mutate(fsapi.Command{Operation: fsapi.RenameOp, Parent: root, Name: o.Name, Destination: root, NewName: o.To})
		return err
	case "unlink":
		_, err := mutate(fsapi.Command{Operation: fsapi.Unlink, Parent: root, Name: o.Name})
		return err
	case "reap":
		return n.reap(o, mutate, beforeReap)
	}
	return fmt.Errorf("unknown op %q", o.Kind)
}

// mutator sends one mutating command, bracketed by its reports.
type mutator func(fsapi.Command) (fsapi.Result, error)

// bornAt are the initial times of every file here, which its CREATE brings, as
// the NFS front end does for an EXCLUSIVE CREATE's verifier (task 8m5). Nothing
// changes an atime afterwards, so a file with another one was made by half.
var bornAt = fsapi.Timestamp{Seconds: 0x6b32}

func createCommand(root fsapi.ObjectID, name string, mode uint16) fsapi.Command {
	at, mt := bornAt, fsapi.Timestamp{Seconds: 0x386d35}
	return fsapi.Command{Operation: fsapi.Create, Parent: root, Name: name, Mode: mode, Flags: fsapi.OpenFlags{Access: fsapi.ReadWrite, Create: true, Exclusive: true}, Attributes: fsapi.Attributes{Atime: &at, Mtime: &mt}}
}

// create makes the file exclusively, then releases and forgets it.
func (n *node) create(o op, mutate mutator) error {
	r, err := mutate(createCommand(n.c.Storage.Root, o.Name, 0o666))
	if err != nil {
		return err
	}
	if _, err = n.must(fsapi.Command{Operation: fsapi.Release, Handle: r.Handle}); err != nil {
		return err
	}
	_, err = n.must(fsapi.Command{Operation: fsapi.Forget, Object: r.Attr.Object, Count: 1})
	return err
}

// write writes or truncates through a handle of its own.
func (n *node) write(o op, mutate mutator) error {
	h, err := n.openFile(o.Name)
	if err != nil {
		return err
	}
	c := fsapi.Command{Operation: fsapi.Write, Handle: h, Offset: o.Off, Data: o.Data}
	if o.Kind == "truncate" {
		c = fsapi.Command{Operation: fsapi.Truncate, Handle: h, Size: o.Size}
	}
	if _, err = mutate(c); err != nil {
		return err
	}
	_, err = n.must(fsapi.Command{Operation: fsapi.Release, Handle: h})
	return err
}

// reap unlinks an open file, then releases it so it can be reclaimed.
func (n *node) reap(o op, mutate mutator, beforeReap func()) error {
	h, err := n.openFile(o.Name)
	if err != nil {
		return err
	}
	if _, err = mutate(fsapi.Command{Operation: fsapi.Unlink, Parent: n.c.Storage.Root, Name: o.Name}); err != nil {
		return err
	}
	beforeReap()
	_, err = n.must(fsapi.Command{Operation: fsapi.Release, Handle: h})
	return err
}
