package daemoncli

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/logicalview"
	"git.buetow.org/homelabfs/internal/normalnode"
)

// Task 9d5, slice 1 (docs/design/Core-client-io.md): client writes and reads
// through three real daemons on loopback. Daemon 0 is A, 1 is B, 2 is C.

// clientRoot is the workload's credential: the empty volume's root directory
// belongs to UID 0.
var clientRoot = fsapi.Cred{}

func newClientCluster(t *testing.T) *catchUpCluster { return newClientClusterOf(t, 3) }

func newClientClusterOf(t *testing.T, n int) *catchUpCluster {
	t.Helper()
	s := newCatchUpClusterOf(t, n)
	for m := range s.configs {
		s.configs[m].AllOriginClientIO = true
		writeAllOrigin(t, configName(s.configs[m]), s.configs[m])
	}
	s.published = true // an A that published closes with Busy
	return s
}

// call dispatches one command to daemon m and waits for its completion. An
// error is a refused dispatch or the result's code.
func (s *catchUpCluster) call(m int, cred fsapi.Cred, c fsapi.Command) (fsapi.Result, error) {
	s.t.Helper()
	c.Mount = uuidN(7)
	request := fsapi.NewRequest(cred)
	if err := s.serves[m].node.Client().Dispatch(s.t.Context(), request, c); err != nil {
		return fsapi.Result{}, err
	}
	ctx, cancel := context.WithTimeout(s.t.Context(), cmp.Or(s.limit, 30*time.Second))
	defer cancel()
	r, err := request.Completion().Wait(ctx)
	if err != nil {
		s.t.Fatalf("daemon %d never completed operation %d: %v", m, c.Operation, err)
	}
	if r.Code != fsapi.OK {
		return r, r.Code
	}
	return r, nil
}

func (s *catchUpCluster) must(m int, c fsapi.Command) fsapi.Result {
	s.t.Helper()
	r, err := s.call(m, clientRoot, c)
	if err != nil {
		s.t.Fatalf("daemon %d, operation %d: %v; the carriers: %v, %v, %v", m, c.Operation, err,
			s.serves[0].node.Carrier().LastError(), s.serves[1].node.Carrier().LastError(), s.serves[2].node.Carrier().LastError())
	}
	return r
}

// firstRead waits until daemon m reads behind a takeover: B's or C's node makes the first write of the new authority by itself, and before it
// nobody reads (Takeover, part 19).
func (s *catchUpCluster) firstRead(m int) {
	s.t.Helper()
	s.await("the first read", func() bool {
		_, err := s.call(m, clientRoot, fsapi.Command{Operation: fsapi.Getattr, Object: s.root(m)})
		return err == nil
	})
}

func (s *catchUpCluster) root(m int) fsapi.ObjectID {
	s.t.Helper()
	root, err := s.serves[m].node.Client().Root()
	if err != nil {
		s.t.Fatal(err)
	}
	return root
}

func createCommand(parent fsapi.ObjectID, name string) fsapi.Command {
	return fsapi.Command{Operation: fsapi.Create, Parent: parent, Name: name, Mode: 0o644, Flags: fsapi.OpenFlags{Access: fsapi.ReadWrite, Create: true, Exclusive: true}}
}

// framesOf reads stream from the journals of daemon m: its own stream, or its copy of
// another node's. Both are read by the production reader, a copy from a duplicate under
// the name it has at its creator. A frame has its name before its bytes, so beside a daemon
// that runs its own stream is read while no append runs, and a copy, whose lock is not
// at hand, again as long as its end is cut. A cut that stays is an error.
func (s *catchUpCluster) framesOf(m int, stream record.OriginStream) (frames [][]byte) {
	s.t.Helper()
	runs := s.done[m] != nil
	if runs && stream.Journal == s.serves[m].roles.Journal && stream.Origin.String() == s.configs[m].NodeID {
		if shared, ok := s.serves[m].roles.Journals.(*normalnode.SharedJournals); ok {
			j, err := shared.Journal(s.t.Context(), stream) // this launch has it open
			if err != nil {
				s.t.Fatal(err)
			}
			if err := j.Exclusive(s.t.Context(), func() error { frames = s.framesNow(m, stream, time.Time{}); return nil }); err != nil {
				s.t.Fatal(err)
			}
			return frames
		}
	}
	patience := time.Time{}
	if runs {
		patience = time.Now().Add(5 * time.Second)
	}
	return s.framesNow(m, stream, patience)
}

// framesNow is framesOf without the lock. Until patience a cut end is read again.
func (s *catchUpCluster) framesNow(m int, stream record.OriginStream, patience time.Time) [][]byte {
	s.t.Helper()
	for {
		local, err := s.readsOnce(m, stream)
		if err == nil && local.Torn == nil {
			return local.Frames
		}
		if err != nil || !time.Now().Before(patience) {
			s.t.Fatalf("daemon %d, stream of %s: torn %v, %v", m, stream.Origin, local.Torn, err)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func (s *catchUpCluster) readsOnce(m int, stream record.OriginStream) (local segment.OriginLocal, err error) {
	s.t.Helper()
	root := filepath.Join(s.configs[m].ControlDir, "normal-journal")
	if s.configs[m].NodeID != stream.Origin.String() {
		duplicate := s.t.TempDir()
		copyPrivate(s.t, filepath.Join(root, "replica-v3"), filepath.Join(duplicate, "origin-v3"))
		root = duplicate
	}
	disk, err := openJournalRoot(s.t.Context(), root)
	if err != nil {
		s.t.Fatal(err)
	}
	defer func() { _ = disk.Close() }()
	return segment.ReadOriginLocal(s.t.Context(), disk, stream, retentionServeOptions.journals)
}

// lastResult is the position of the newest client result in the stream of the
// running daemon m. The frontiers of its PROGRESS follow it, and those are owed
// to nobody, so the stream's end is no point that a copy must reach.
func (s *catchUpCluster) lastResult(m int) (n uint64) {
	s.t.Helper()
	for _, raw := range s.framesOf(m, s.own(m)) {
		r, err := record.DecodeNormal(raw)
		if err != nil {
			s.t.Fatal(err)
		}
		if _, ok := r.Payload.(record.NormalResult); ok {
			n = r.Sequence
		}
	}
	return n
}

// copyPrivate duplicates a tree with the modes that a journal must have.
func copyPrivate(t *testing.T, from, to string) {
	t.Helper()
	err := filepath.WalkDir(from, func(name string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		target := to + strings.TrimPrefix(name, from)
		if d.IsDir() {
			return os.Mkdir(target, 0o700)
		}
		raw, err := os.ReadFile(name)
		if err != nil {
			return err
		}
		return os.WriteFile(target, raw, 0o600)
	})
	if err != nil {
		t.Fatal(err)
	}
}

// granted lists the writes a stream's fragments hold, in order.
func granted(t *testing.T, frames [][]byte) (writes []record.Write) {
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
		if w, ok := r.Payload.(record.NormalGrant).Mutation.Intent.Arguments.(record.Write); ok {
			writes = append(writes, w)
		}
	}
	return writes
}

// The slice's promise: C takes a real write and acknowledges it, both other
// nodes read it at once through A, and after a clean stop A and B hold C's
// frames byte for byte, the written bytes among them.
func TestClientIOWriteIsHeldByAllThree(t *testing.T) {
	s := newClientCluster(t)
	s.run(retentionServeOptions)
	data := bytes.Repeat([]byte("written through C. "), 200)
	root := s.root(2)
	if root != s.root(1) {
		t.Fatal("two nodes name different roots")
	}
	file := s.must(2, createCommand(root, "file")).Attr.Object
	r := s.must(2, fsapi.Command{Operation: fsapi.Write, Object: file, Data: data})
	if r.Count != int64(len(data)) || r.Attr == nil || r.Attr.Size != r.Count {
		t.Fatalf("write: %+v", r)
	}
	// The acknowledgement promises O's disk and A's memory. The copies on the
	// other two disks follow, so the test waits for them before it stops.
	stream, through := s.own(2), s.lastResult(2)
	for _, m := range []int{1, 2} {
		found := s.must(m, fsapi.Command{Operation: fsapi.Lookup, Parent: root, Name: "file", Unreferenced: true})
		if found.Attr.Object != file || found.Attr.Size != r.Count {
			t.Fatalf("daemon %d looked up %+v", m, found.Attr)
		}
		if got := s.must(m, fsapi.Command{Operation: fsapi.Read, Object: file, Size: 1 << 16}); !bytes.Equal(got.Data, data) {
			t.Fatalf("daemon %d read %d bytes, not what was written", m, len(got.Data))
		}
	}
	s.converged(2, stream, through)
	s.stop()
	own := s.framesOf(2, stream)
	if w := granted(t, own); len(w) != 1 || w[0].Object != file || !bytes.Equal(w[0].Data, data) {
		t.Fatalf("C's journal holds %d writes", len(w))
	}
	for m := range 2 {
		copied := s.framesOf(m, stream)
		if len(copied) < int(through) || len(copied) > len(own) {
			t.Fatalf("daemon %d holds %d of C's %d frames", m, len(copied), len(own))
		}
		for i := range copied {
			if !bytes.Equal(copied[i], own[i]) {
				t.Fatalf("daemon %d: frame %d differs from C's", m, i+1)
			}
		}
		if w := granted(t, copied); len(w) != 1 || !bytes.Equal(w[0].Data, data) {
			t.Fatalf("daemon %d does not hold the written bytes", m)
		}
	}
}

// A does not need B for C's writes: C's disk and A's memory hold them. B's
// absence closes A's own origin only, which takes no client call yet.
func TestClientIOWithoutB(t *testing.T) {
	s := newClientCluster(t)
	s.run(retentionServeOptions)
	root := s.root(2)
	s.must(2, createCommand(root, "before"))
	s.stopOne(1)
	a := s.serves[0].node.Replication()
	s.await("A without B", func() bool { return a.OwnerOriginReady() != nil })
	if err := a.Ready(); err != nil {
		t.Fatalf("A does not serve C without B: %v", err)
	}
	file := s.must(2, createCommand(root, "after")).Attr.Object
	s.must(2, fsapi.Command{Operation: fsapi.Write, Object: file, Data: []byte("without B")})
	if r := s.must(2, fsapi.Command{Operation: fsapi.Read, Object: file, Size: 64}); string(r.Data) != "without B" {
		t.Fatalf("read %q", r.Data)
	}
}

// Without the client path A still needs B (Replication-protocol, "Node READY").
func TestAWithoutBAndWithoutTheKey(t *testing.T) {
	s := newCatchUpCluster(t)
	s.run(retentionServeOptions)
	s.stopOne(1)
	s.await("A without B", func() bool { return s.serves[0].node.Replication().Ready() != nil })
}

// The trust delegate accepts the baseline, reads and handles without mounted
// domains, and nothing else: every other phase fails closed, with and without
// domains, an unknown one too.
func TestClientTrustAcceptsOnlyItsPhases(t *testing.T) {
	accepted := []logicalview.Phase{logicalview.Baseline, logicalview.ReadObservation, logicalview.HandleAdmission, logicalview.HandleRetirement}
	ended, cancel := context.WithCancel(t.Context())
	cancel()
	for phase := range logicalview.Phase(255) {
		c := logicalview.Check{Phase: phase}
		if err, want := (clientTrust{}).Check(t.Context(), c), slices.Contains(accepted, phase); (err == nil) != want {
			t.Errorf("phase %d: %v, accepted should be %v", phase, err, want)
		}
		if (clientTrust{}).Check(ended, c) == nil {
			t.Errorf("phase %d: accepted for a call that ended", phase)
		}
		c.Domains = make([]logicalview.Domain, 1)
		if (clientTrust{}).Check(t.Context(), c) == nil {
			t.Errorf("phase %d: accepted with a mounted domain", phase)
		}
	}
}

// refused checks that err carries code.
func refused(t *testing.T, what string, err error, code fsapi.Errno) {
	t.Helper()
	var got fsapi.Errno
	if !errors.As(err, &got) || got != code {
		t.Fatalf("%s: %v, want %v", what, err, code)
	}
}

// A's refusals reach the client as their errno, take no slot and leave the
// path open; what the slice does not serve is refused before anything is sent.
func TestClientIORefusals(t *testing.T) {
	s := newClientCluster(t)
	s.run(retentionServeOptions)
	root := s.root(2)
	file := s.must(2, createCommand(root, "file")).Attr.Object
	user := fsapi.Cred{UID: 1000, GID: 1000}
	write := fsapi.Command{Operation: fsapi.Write, Object: file, Data: []byte("x")}

	_, err := s.call(2, clientRoot, createCommand(root, "file"))
	refused(t, "an existing name", err, fsapi.Exists)
	_, err = s.call(1, user, write)
	refused(t, "a file of another user", err, fsapi.Permission)
	_, err = s.call(2, clientRoot, fsapi.Command{Operation: fsapi.Write, Object: root, Data: []byte("x")})
	refused(t, "a directory", err, fsapi.IsDirectory)
	_, err = s.call(2, clientRoot, fsapi.Command{Operation: fsapi.Lookup, Parent: root, Name: "absent", Unreferenced: true})
	refused(t, "an absent name", err, fsapi.NotFound)
	far := write
	far.Offset = 1 << 20
	_, err = s.call(2, clientRoot, far)
	refused(t, "more than the volume holds", err, fsapi.NoSpace)

	_, err = s.call(0, clientRoot, write)
	refused(t, "a client of A", err, fsapi.Unsupported)
	_, err = s.call(2, clientRoot, fsapi.Command{Operation: fsapi.Sync, Durability: fsapi.FileDurability, Object: file})
	refused(t, "fsync", err, fsapi.Unsupported)

	s.must(1, write)
	s.must(2, write)
}

// When A goes away in the middle, the client gets an error and never a
// success, and later calls are not admitted.
func TestClientIOWithoutA(t *testing.T) {
	s := newClientCluster(t)
	s.run(retentionServeOptions)
	root := s.root(2)
	s.must(2, createCommand(root, "file"))
	s.stopOne(0)
	s.await("C without A", func() bool { return s.serves[2].node.Replication().Ready() != nil })
	_, err := s.call(2, clientRoot, createCommand(root, "late"))
	refused(t, "a write without A", err, fsapi.Unavailable)
	_, err = s.call(2, clientRoot, fsapi.Command{Operation: fsapi.Lookup, Parent: root, Name: "file", Unreferenced: true})
	refused(t, "a read without A", err, fsapi.Unavailable)
}

// The volume of one authority takes a bounded number of mutations. The one too
// many is refused, reads go on, and A's sessions stay. With the largest writes
// no other bound may be met first: one that is met after the grant would leave
// the mutation in doubt.
func TestClientIOFullViewRefuses(t *testing.T) {
	for name, size := range map[string]int{"small": 1, "largest": 16 << 10} {
		t.Run(name, func(t *testing.T) {
			s := newClientCluster(t)
			// An idle session ends after this timeout (task 1d5). Here B is idle
			// while C fills the view, which is slow under the race detector.
			opts := retentionServeOptions
			opts.timeout = time.Minute
			s.run(opts)
			root := s.root(2)
			file := s.must(2, createCommand(root, "file")).Attr.Object
			write := fsapi.Command{Operation: fsapi.Write, Object: file, Data: bytes.Repeat([]byte("x"), size)}
			n := 1
			var err error
			for ; err == nil && n < 200; n++ {
				_, err = s.call(2, clientRoot, write)
			}
			refused(t, "the mutation too many", err, fsapi.NoSpace)
			if n != serveViewLimits.Versions {
				t.Fatalf("refused mutation %d", n)
			}
			_, err = s.call(1, clientRoot, write)
			refused(t, "a mutation from B", err, fsapi.NoSpace)
			s.must(2, fsapi.Command{Operation: fsapi.Getattr, Object: file})
		})
	}
}

// Without the key nothing of the client path exists, on daemons that have
// every key it needs: no client, no planner, and the roles as they were.
func TestClientIOKeyAbsentChangesNothing(t *testing.T) {
	s := newCatchUpCluster(t)
	s.run(retentionServeOptions)
	for m, serve := range s.serves {
		if serve.node.Client() != nil {
			t.Fatalf("daemon %d built a client path", m)
		}
		if serve.roles.Trust != (baselineOnlyTrust{}) || serve.roles.Committed != (normalnode.EmptyBaseline{Limits: serveStoreLimits, MaxBytes: 1 << 20}) {
			t.Fatalf("daemon %d: roles %+v", m, serve.roles)
		}
	}
	if s.serves[0].roles.PermissionView == s.serves[1].roles.PermissionView {
		t.Fatal("two nodes share a permission view")
	}
	if r := serveReplication(s.configs[0], nil, nil); r.Client != nil || r.Carrier.Planner != nil || r.Carrier.Observe != nil {
		t.Fatalf("wiring without the key: %+v", r)
	}
}
