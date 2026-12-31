package daemoncli

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"strings"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
)

// move9m is one rename as a transaction, with paths and perhaps over a file.
func (s *txnCluster) move9m(replace fsapi.ReplacementPolicy, from, to string) fsapi.TransactionOutcome {
	s.t.Helper()
	s.number++
	at := func(name string) fsapi.Endpoint {
		return fsapi.Endpoint{Volume: uuidN(7), View: s.serves[s.at].roles.PermissionView, Components: strings.Split(name, "/")}
	}
	o, err := fsapi.NewOriginalRequest(fsapi.TransactionSpec{Version: 1, ID: fsapi.TransactionID{Session: s.session, Number: s.number}, Operation: fsapi.Rename, Source: at(from), Destination: at(to), Replacement: replace})
	if err != nil {
		s.t.Fatal(err)
	}
	q, err := fsapi.NewExecuteRequest(o, clientRoot)
	if err != nil {
		s.t.Fatal(err)
	}
	for end := time.Now().Add(max(s.limit, 20*time.Second)); ; time.Sleep(20 * time.Millisecond) {
		out := waitFor(s, s.service().Execute(q))
		if out.Claimed || out.Code != fsapi.AuthorityUnavailable || time.Now().After(end) {
			return out
		}
	}
}

func (x *labMounts) createIn9m(m int, dir []byte, name string) []byte {
	x.t.Helper()
	var body []byte
	x.untilRoom("CREATE "+name, func() (st uint32) {
		st, body = x.nfs(m, 8, append(opaque(opaque(nil, dir), []byte(name)), make([]byte, 4+6*4)...))
		return st
	})
	return handleAt(x.t, name, body)
}

func (x *labMounts) mkdir9m(m int, dir []byte, name string) []byte {
	x.t.Helper()
	var body []byte
	x.untilRoom("MKDIR "+name, func() (st uint32) {
		st, body = x.nfs(m, 9, append(opaque(opaque(nil, dir), []byte(name)), make([]byte, 6*4)...))
		return st
	})
	return handleAt(x.t, name, body)
}

// page9m is one READDIR.
func (x *labMounts) page9m(m int, dir []byte, cookie uint64, verf []byte, count uint32) (st uint32, names []string, next uint64, v []byte, eof bool) {
	x.t.Helper()
	args := opaque(nil, dir)
	args = binary.BigEndian.AppendUint64(args, cookie)
	args = append(args, verf...)
	st, b := x.nfs(m, 16, be32(args, count))
	if st != 0 {
		return st, nil, 0, nil, false
	}
	b = b[4+84:]
	v, b = bytes.Clone(b[:8]), b[8:]
	for binary.BigEndian.Uint32(b) == 1 {
		n := int(binary.BigEndian.Uint32(b[12:]))
		names = append(names, string(b[16:16+n]))
		b = b[16+(n+3)/4*4:]
		next = binary.BigEndian.Uint64(b)
		b = b[8:]
	}
	return st, names, next, v, binary.BigEndian.Uint32(b[4:]) == 1
}

// A transaction puts a file over one whose handle both mounts have, with cached opens. The same by a client's own RENAME, to compare.
func TestReview9mReplaceUnderAnOpenHandle(t *testing.T) {
	x, s := mountTransactions(t, txnServeOptions())
	for _, by := range []string{"client", "transaction"} {
		old, fresh := x.create(0, "old "+by), x.create(2, "new "+by)
		for m, f := range map[int][]byte{0: old, 2: fresh} {
			if st := x.write(m, f, fmt.Sprint("content ", m)); st != 0 {
				t.Fatal(st)
			}
		}
		for _, m := range []int{0, 2} { // both kinds of open are cached
			if st, got := x.read(m, old); st != 0 || got != "content 0" {
				t.Fatal(st, got)
			}
			if st := x.write(m, old, "content 0"); st != 0 {
				t.Fatal(st)
			}
		}
		if by == "client" {
			st, _ := x.nfs(2, 14, opaque(opaque(opaque(opaque(nil, x.root), []byte("new "+by)), x.root), []byte("old "+by)))
			if st != 0 {
				t.Fatal("RENAME", st)
			}
		} else if out := s.move9m(fsapi.Replace, "new "+by, "old "+by); out.State != fsapi.Committed {
			t.Fatalf("%+v", out)
		}
		for _, m := range []int{0, 2} {
			st, f := x.finds(m, "old "+by)
			if st != 0 || !bytes.Equal(f, fresh) {
				t.Errorf("%s: LOOKUP at %d: %d, the new file %v", by, m, st, bytes.Equal(f, fresh))
			}
			if st, _ := x.finds(m, "new "+by); st != 2 {
				t.Errorf("%s: LOOKUP of the source at %d: %d", by, m, st)
			}
			rs, got := x.read(m, old)
			gs, _ := x.nfs(m, 1, opaque(nil, old))
			ws := x.write(m, old, "ghost")
			ns, now := x.read(m, fresh)
			t.Logf("%s at %d: READ of the old handle %d %q, GETATTR %d, WRITE %d; the new one %d %q", by, m, rs, got, gs, ws, ns, now)
			if rs != 70 || gs != 70 || ws != 70 || ns != 0 || now != "content 2" {
				t.Errorf("%s at %d: not ESTALE for the old one or not the new content", by, m)
			}
		}
		// the name goes and comes again: a REMOVE of the name must hit the new object
		if st := x.remove(0, "old "+by); st != 0 {
			t.Errorf("%s: REMOVE %d", by, st)
		}
		if st, _ := x.read(2, fresh); st != 70 {
			t.Errorf("%s: READ of the removed one: %d", by, st)
		}
	}
	x.neverOver()
}

// Both clients page through a directory while transactions move files out of it, into it, within it, and the directory itself.
func TestReview9mPagesUnderTransactions(t *testing.T) {
	x, s := mountTransactions(t, txnServeOptions())
	dir, other := x.mkdir9m(0, x.root, "dir"), x.mkdir9m(2, x.root, "other")
	var stay []string
	for n := range 14 {
		name := fmt.Sprintf("s%02d", n)
		stay = append(stay, name)
		x.createIn9m(n%2*2, dir, name)
	}
	for _, name := range []string{"m02", "z02"} {
		x.createIn9m(0, dir, name)
	}
	x.createIn9m(2, other, "in")
	inner := x.createIn9m(2, dir, "file")
	moves := [][2]string{{"dir/m02", "other/m02"}, {"dir/z02", "dir/a02"}, {"other/in", "dir/zz"}, {"dir", "other/dir"}, {"other/dir/a02", "other/dir/s05x"}, {"other/dir", "back"}}
	zero := make([]byte, 8)
	seen := [3]map[string]int{0: {}, 2: {}}
	cookie, verf, end := [3]uint64{}, [3][]byte{0: zero, 2: zero}, [3]bool{1: true}
	for turn := 0; !end[0] || !end[2]; turn++ {
		for _, m := range []int{0, 2} {
			if end[m] {
				continue
			}
			st, names, next, v, eof := x.page9m(m, dir, cookie[m], verf[m], 4+4+84+8+8+3*(4+8+4+4+8))
			if st != 0 {
				t.Fatalf("READDIR %d at %d: %d", turn, m, st)
			}
			for _, name := range names {
				seen[m][name]++
			}
			if len(names) > 0 {
				cookie[m] = next
			}
			verf[m], end[m] = v, eof
		}
		if turn < len(moves) {
			if out := s.move9m(fsapi.NoReplace, moves[turn][0], moves[turn][1]); out.State != fsapi.Committed {
				t.Fatalf("%v: %+v", moves[turn], out)
			}
		}
	}
	for _, m := range []int{0, 2} {
		t.Log(m, seen[m])
		for name, n := range seen[m] {
			if n != 1 {
				t.Errorf("daemon %d: %s %d times", m, name, n)
			}
		}
		for _, name := range stay {
			if seen[m][name] != 1 {
				t.Errorf("daemon %d: %s was there all the time, seen %d times", m, name, seen[m][name])
			}
		}
		if st, d := x.finds(m, "back"); st != 0 || !bytes.Equal(d, dir) {
			t.Errorf("daemon %d: LOOKUP back %d", m, st)
		}
		if st := x.write(m, inner, "by the old handle"); st != 0 {
			t.Errorf("daemon %d: WRITE %d", m, st)
		}
	}
	x.neverOver()
}
