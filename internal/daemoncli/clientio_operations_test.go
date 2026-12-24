package daemoncli

import (
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
)

// Task tg5, slice 1: the operations whose intent is their arguments, through three
// real daemons on loopback. Daemon 0 is A, 1 is B, 2 is C. Every errno is in
// normalnode (client_operations_test.go).

// Each operation from C and from B: both read it back at once, from A's view, and
// after a clean stop A and B hold C's grants of it.
func TestClientIOOperations(t *testing.T) {
	s := newClientCluster(t)
	s.run(retentionServeOptions)
	root := s.root(2)
	var want []uint16
	for _, m := range []int{2, 1} {
		at := []string{1: "b-", 2: "c-"}[m]
		both := func(what string, check func(reader int) bool) {
			t.Helper()
			for _, reader := range []int{1, 2} {
				if !check(reader) {
					t.Fatalf("daemon %d's %s, read by daemon %d", m, what, reader)
				}
			}
		}
		attr := func(reader int, id fsapi.ObjectID) fsapi.Attr {
			return *s.must(reader, fsapi.Command{Operation: fsapi.Getattr, Object: id}).Attr
		}
		named := func(reader int, parent fsapi.ObjectID, name string) fsapi.ObjectID {
			return s.must(reader, fsapi.Command{Operation: fsapi.Lookup, Parent: parent, Name: name, Unreferenced: true}).Attr.Object
		}

		dir := s.must(m, fsapi.Command{Operation: fsapi.Mkdir, Parent: root, Name: at + "dir", Mode: 0o777, Umask: 0o027}).Attr
		both("MKDIR", func(r int) bool {
			a := attr(r, dir.Object)
			return named(r, root, at+"dir") == dir.Object && a.Kind == fsapi.Directory && a.Mode == 0o750 && a.Nlink == 2 && a == *dir
		})
		file := s.must(m, createCommand(dir.Object, "file")).Attr.Object
		s.must(m, fsapi.Command{Operation: fsapi.Write, Object: file, Data: []byte("0123456789")})

		link := s.must(m, fsapi.Command{Operation: fsapi.SymlinkOp, Parent: dir.Object, Name: "symlink", Data: []byte("../elsewhere")}).Attr
		both("SYMLINK", func(r int) bool {
			text := s.must(r, fsapi.Command{Operation: fsapi.Readlink, Object: link.Object}).Data
			return named(r, dir.Object, "symlink") == link.Object && string(text) == "../elsewhere" && attr(r, link.Object) == *link && link.Kind == fsapi.Symlink
		})

		hard := s.must(m, fsapi.Command{Operation: fsapi.LinkOp, Object: file, Destination: root, DestinationMount: uuidN(7), NewName: at + "link"}).Attr
		both("LINK", func(r int) bool {
			return named(r, root, at+"link") == file && attr(r, file) == *hard && hard.Object == file && hard.Nlink == 2
		})

		for _, size := range []int64{4, 6} { // down, and up again: zeros, not the old bytes
			cut := s.must(m, fsapi.Command{Operation: fsapi.Truncate, Object: file, Size: size}).Attr
			both("TRUNCATE", func(r int) bool {
				data := s.must(r, fsapi.Command{Operation: fsapi.Read, Object: file, Size: 64}).Data
				return attr(r, file) == *cut && string(data) == "0123\x00\x00"[:size]
			})
		}

		mode, uid, gid := uint16(0o604), uint32(1000), uint32(100)
		atime, mtime := fsapi.Timestamp{Seconds: 11, Nanoseconds: 12}, fsapi.Timestamp{Seconds: -13}
		set := s.must(m, fsapi.Command{Operation: fsapi.Setattr, Object: file, Attributes: fsapi.Attributes{Mode: &mode, UID: &uid, GID: &gid, Atime: &atime, Mtime: &mtime}}).Attr
		both("SETATTR", func(r int) bool {
			a := attr(r, file)
			return a == *set && a.Mode == mode && a.UID == uid && a.GID == gid && a.Atime == atime && a.Mtime == mtime && a.Size == 6
		})
		if m == 2 {
			want = []uint16{2, 1, 8, 3, 4, 9, 9, 10}
		}
	}

	_, err := s.call(2, clientRoot, fsapi.Command{Operation: fsapi.Mkdir, Parent: root, Name: "b-dir", Mode: 0o755})
	refused(t, "MKDIR of a name that exists", err, fsapi.Exists)
	_, err = s.call(1, clientRoot, fsapi.Command{Operation: fsapi.LinkOp, Object: s.root(1), Destination: root, DestinationMount: uuidN(7), NewName: "loop"})
	refused(t, "LINK of a directory", err, fsapi.Unsupported)
	for what, c := range map[string]fsapi.Command{
		"UNLINK": {Operation: fsapi.Unlink, Parent: root, Name: "c-link"},
		"RMDIR":  {Operation: fsapi.Rmdir, Parent: root, Name: "c-dir"},
		"RENAME": {Operation: fsapi.RenameOp, Parent: root, Name: "c-link", Destination: root, DestinationMount: uuidN(7), NewName: "new"},
	} {
		_, err = s.call(2, clientRoot, c)
		refused(t, what, err, fsapi.Unsupported)
	}

	stream, last := s.own(2), s.lastResult(2)
	s.converged(2, stream, last)
	s.stop()
	own := s.framesOf(2, stream)
	if kinds := grantedKinds(t, own); !slices.Equal(kinds, want) {
		t.Fatalf("C's own stream has the operations %v, not %v", kinds, want)
	}
	for _, m := range []int{0, 1} {
		if kinds := grantedKinds(t, s.framesOf(m, stream)); !slices.Equal(kinds, want) {
			t.Fatalf("daemon %d holds the operations %v, not %v", m, kinds, want)
		}
	}
}

// grantedKinds lists the operations that a stream's fragments hold, in order.
func grantedKinds(t *testing.T, frames [][]byte) (kinds []uint16) {
	t.Helper()
	for _, raw := range frames {
		r, err := record.DecodeNormal(raw)
		if err != nil {
			t.Fatal(err)
		}
		fragment, ok := r.Payload.(record.OriginFragment)
		if !ok {
			continue
		}
		if r, err = record.DecodeNormal(fragment.GrantBytes); err != nil {
			t.Fatal(err)
		}
		kinds = append(kinds, r.Payload.(record.NormalGrant).Mutation.Intent.Kind)
	}
	return kinds
}
