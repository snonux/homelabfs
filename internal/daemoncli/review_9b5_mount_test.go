package daemoncli

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"os"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/checkpoint/baseline"
	"git.buetow.org/homelabfs/internal/checkpoint/closurestore"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/testport"
)

// Attacks of the durability review of the kernel mount beside the snapshot barrier (9b5).

const nfsNoEntry = 2 // NFS3ERR_NOENT

// caller is one more connection of the client to daemon m, with calls of its own.
func (x *labMounts) caller(m int) *labMounts {
	y := &labMounts{catchUpCluster: x.catchUpCluster, root: x.root}
	y.rpc[m] = dialRPC(x.t, x.configs[m].AllOriginNFSLabListen)
	return y
}

// ask is nfs for another goroutine than the test's: no reply is the status 1<<31.
func (x *labMounts) ask(m int, proc uint32, args []byte) (uint32, []byte) {
	_ = x.rpc[m].conn.SetDeadline(time.Now().Add(90 * time.Second))
	body, err := x.rpc[m].call(100003, 3, proc, args)
	if err != nil || len(body) < 4 {
		x.t.Errorf("procedure %d at daemon %d: %v", proc, m, err)
		return 1 << 31, nil
	}
	return binary.BigEndian.Uint32(body), body[4:]
}

func (x *labMounts) entry(name string) []byte { return opaque(opaque(nil, x.root), []byte(name)) }

func (x *labMounts) writeArgs(file []byte, data string) []byte {
	args := be32(be32(opaque(nil, file), 0), 0)
	return opaque(be32(be32(args, uint32(len(data))), 2), []byte(data))
}

// goesOn wants both ends to serve, and a change from each to be done.
func (s snapshotClients) goesOn(x *labMounts, file []byte) {
	s.t.Helper()
	for _, m := range []int{0, 2} {
		if strings.Contains(s.logs[m].String(), labOver) {
			s.t.Fatalf("daemon %d calls the run over", m)
		}
		if st := x.write(m, file, "goes on"); st != 0 {
			s.t.Fatalf("WRITE at daemon %d in the end: %d", m, st)
		}
	}
}

// names takes the predecessor of the set's checkpoint from the received set below target.
func (s *evidenceSet) names(target string, predecessor record.Hash) {
	s.e.t.Helper()
	store, err := closurestore.Open(s.e.t.Context(), openRoot(s.e.t, s.journalOfA(target)), s.auth.Cluster, s.auth.Closure)
	if err != nil {
		s.e.t.Fatal(err)
	}
	before, err := store.Checkpoint(s.e.t.Context(), predecessor)
	if err = errors.Join(err, store.Close()); err != nil {
		s.e.t.Fatal(err)
	}
	s.predecessor = &before.Manifest
}

// restoredNames restores the set and returns the names in its root directory.
func (s *evidenceSet) restoredNames() map[string]bool {
	t := s.e.t
	t.Helper()
	if on, _ := s.auth.Runs(); on {
		_, in := s.toCheck()
		return restoredRoot(s.view(in))
	}
	target, out, err := s.restored(s.e.leads) // refused for want of the predecessor's manifest, if there is one
	m, raw, readErr := closurestore.ReadCurrent(t.Context(), openRoot(t, s.journalOfA(target)), s.auth.Cluster, s.auth.Closure)
	if readErr != nil {
		t.Fatal(readErr)
	}
	if m.Predecessor != nil {
		s.names(target, *m.Predecessor)
		_, out, err = s.restored(s.e.leads)
	}
	if err != nil {
		t.Fatalf("restore: %+v %v", out, err)
	}
	b, err := baseline.Decode(m, raw)
	if err != nil {
		t.Fatal(err)
	}
	names := map[string]bool{}
	for _, entry := range b.Snapshot.Image.Entries {
		if entry.Target != nil {
			names[entry.Name] = true
		}
	}
	return names
}

// Syncs of B and of C come in every phase of two sets, also between the snapshots of two
// datasets. Each set must restore.
func TestReviewMountSyncsInEveryPhase(t *testing.T) {
	old := evidenceLimits
	evidenceLimits = retentionServeOptions.journals
	defer func() { evidenceLimits = old }()
	s := clientsBesideSnapshots(t, time.Hour, true)
	root := s.c.root(1)
	want := map[string]bool{}
	var good, bad atomic.Int64
	sync := func(m int) error {
		_, err := s.c.call(m, clientRoot, fsapi.Command{Operation: fsapi.Sync, Object: root, Durability: fsapi.DirectoryDurability})
		if err != nil {
			bad.Add(1)
		} else {
			good.Add(1)
		}
		return err
	}
	for i := range 2 {
		name := fmt.Sprintf("file%d", i)
		s.c.must(1+i, createCommand(root, name))
		want[name] = true
		stop, over := make(chan struct{}), make(chan struct{})
		go func() { // through REQUESTED, GATED and CUT
			defer close(over)
			for range 4 {
				select {
				case <-stop:
					return
				default:
					_ = sync(1 + i)
				}
			}
		}()
		set := s.held(byte(0xb0 + i))
		close(stop)
		<-over
		for _, entry := range s.allow.Entries {
			if err := sync(2 - i); err != nil {
				t.Errorf("set %d, a Sync under HELD after %d good and %d bad ones: %v", i, good.Load(), bad.Load(), err)
			}
			if err := set.ack(entry); err != nil {
				t.Fatal(err)
			}
		}
		if st := s.awaitPhase(set.id, "RELEASED"); *st.Outcome != "CAPTURED" {
			t.Fatalf("%+v", st)
		}
		if got := set.restoredNames(); len(got) != len(want) {
			t.Fatalf("set %d has %v, want %v", i, got, want)
		}
	}
	t.Logf("%d Syncs done, %d refused", good.Load(), bad.Load())
}

// Files are made at A and at C while sets begin at any moment. A set has every file whose
// CREATE was answered before its request, no file whose CREATE was last
// sent under HELD, and of each writer the first ones only.
func TestReviewMountHistory(t *testing.T) {
	old := evidenceLimits
	evidenceLimits = retentionServeOptions.journals
	defer func() { evidenceLimits = old }()
	s, x := mountsBesideSnapshots(t, 50*time.Millisecond) // the loop closes the gate too
	var mu sync.Mutex
	sent, done, later := map[string]time.Time{}, map[string]time.Time{}, 0
	const each = 18
	var writers sync.WaitGroup
	for _, m := range []int{0, 2} {
		y := x.caller(m)
		writers.Go(func() {
			for i := range each {
				name := fmt.Sprintf("m%d-%02d", m, i)
				for {
					mu.Lock()
					sent[name] = time.Now() // the last time counts: the others had no effect
					mu.Unlock()
					st, _ := y.ask(m, 8, append(y.entry(name), make([]byte, 28)...))
					mu.Lock()
					if st == 0 {
						done[name] = time.Now()
					} else if later++; st != nfsJukebox {
						t.Errorf("CREATE of %s: %d", name, st)
						mu.Unlock()
						return
					}
					mu.Unlock()
					if st == 0 {
						break
					}
				}
				time.Sleep(time.Duration(rand.IntN(60)) * time.Millisecond)
			}
		})
	}
	for i := range 2 {
		time.Sleep(time.Duration(100+rand.IntN(200)) * time.Millisecond)
		asked := time.Now()
		set := s.held(byte(0xc0 + i))
		held := time.Now()
		for _, entry := range s.allow.Entries {
			if err := set.ack(entry); err != nil {
				t.Fatal(err)
			}
		}
		if st := s.awaitPhase(set.id, "RELEASED"); *st.Outcome != "CAPTURED" {
			t.Fatalf("%+v", st)
		}
		raw := set.restoredNames()
		mu.Lock()
		for name, at := range done {
			if at.Before(asked) && !raw[name] {
				t.Errorf("set %d misses %s, answered %v before the request", i, name, asked.Sub(at))
			}
		}
		for name := range raw {
			if at, ok := sent[name]; !ok || at.After(held) {
				t.Errorf("set %d has %s, asked for %v after HELD", i, name, at.Sub(held))
			}
		}
		mu.Unlock()
		for _, m := range []int{0, 2} {
			for n := 1; n < each; n++ {
				if raw[fmt.Sprintf("m%d-%02d", m, n)] && !raw[fmt.Sprintf("m%d-%02d", m, n-1)] {
					t.Errorf("set %d has file %d of daemon %d without the one before", i, n, m)
				}
			}
		}
		t.Logf("set %d: %d files, HELD after %v", i, len(raw), held.Sub(asked))
	}
	writers.Wait()
	t.Logf("%d created, %d told to come later", len(done), later)
	s.goesOn(x, x.create(0, "last"))
}

// storm sends n calls at once, each on a connection of its own, and counts the answers.
func (x *labMounts) storm(m, n int, proc uint32, args []byte) map[uint32]int {
	said := map[uint32]int{}
	var mu sync.Mutex
	var calls sync.WaitGroup
	for range n {
		y := x.caller(m)
		calls.Go(func() {
			st, _ := y.ask(m, proc, args)
			_ = y.rpc[m].conn.Close() // a node takes four connections
			mu.Lock()
			defer mu.Unlock()
			said[st]++
		})
	}
	calls.Wait()
	return said
}

// send writes one call and does not wait; receive reads the status of the next reply.
func (x *labMounts) send(m int, proc uint32, args []byte) {
	c := x.rpc[m]
	c.xid++
	cred := opaque(be32(nil, 0), []byte("review"))
	cred = be32(be32(be32(cred, uint32(os.Geteuid())), uint32(os.Getegid())), 0)
	msg := be32(be32(be32(nil, c.xid), 0), 2)
	msg = be32(be32(be32(be32(msg, 100003), 3), proc), 1)
	msg = append(be32(be32(opaque(msg, cred), 0), 0), args...)
	if _, err := c.conn.Write(append(be32(nil, 0x80000000|uint32(len(msg))), msg...)); err != nil {
		x.t.Fatal(err)
	}
}

func (x *labMounts) receive(m int) uint32 {
	x.t.Helper()
	var mark [4]byte
	if _, err := io.ReadFull(x.rpc[m].r, mark[:]); err != nil {
		x.t.Fatal(err)
	}
	reply := make([]byte, binary.BigEndian.Uint32(mark[:])&0x7fffffff)
	if _, err := io.ReadFull(x.rpc[m].r, reply); err != nil || len(reply) < 28 {
		x.t.Fatalf("a reply of %d bytes: %v", len(reply), err)
	}
	return binary.BigEndian.Uint32(reply[24:])
}

// A client has one connection to its node, and its WRITEs wait at the closed gate one after
// the other. So does what it asks after them, also a READ. All get an answer, and the run
// goes on. storm sends from connections of its own.
func TestReviewMountCallsBehindWrites(t *testing.T) {
	s, x := mountsBesideSnapshots(t, time.Hour)
	file := x.create(2, "file")
	if st := x.write(2, file, "before"); st != 0 {
		t.Fatal(st)
	}
	set := s.held(0xd1)
	for _, m := range []int{2, 0} {
		over := make(chan map[uint32]int, 1)
		go func() { over <- x.storm(m, 3, 7, x.writeArgs(file, "during")) }()
		time.Sleep(200 * time.Millisecond)
		start := time.Now()
		if st, got := x.read(m, file); st != 0 || got != "before" {
			t.Errorf("READ at daemon %d: %d %q", m, st, got)
		}
		took := time.Since(start)
		said := <-over
		if said[nfsJukebox] != 3 {
			t.Errorf("daemon %d: the WRITEs %v", m, said)
		}
		t.Logf("daemon %d: a READ on its own connection beside 3 WRITEs took %v, the WRITEs %v", m, took, time.Since(start))
	}
	for _, m := range []int{2, 0} {
		y := x.caller(m)
		start := time.Now()
		_ = y.rpc[m].conn.SetDeadline(start.Add(time.Minute))
		for range 2 {
			y.send(m, 7, x.writeArgs(file, "during"))
		}
		y.send(m, 6, be32(be32(be32(opaque(nil, file), 0), 0), 4096))
		for i := range 3 {
			want := uint32(nfsJukebox)
			if i == 2 {
				want = 0 // the READ
			}
			if st := y.receive(m); st != want {
				t.Errorf("daemon %d, call %d of one connection: %d", m, i, st)
			}
		}
		_ = y.rpc[m].conn.Close()
		t.Logf("daemon %d: a READ behind 2 WRITEs of one connection took %v", m, time.Since(start))
	}
	s.release(set)
	s.goesOn(x, file)
}

// Every procedure that changes something, from A and from C, while the gate closes and
// opens at any moment. One that shall come later has had no effect; one that is done has it.
func TestReviewMountEveryChange(t *testing.T) {
	s, x := mountsBesideSnapshots(t, time.Hour)
	r := s.serves[0].node.Replication()
	in, _ := r.SnapshotInstalled()
	gate := r.SnapshotGate(in.Generation)
	stop, over := make(chan struct{}), make(chan int, 1)
	go func() {
		n, open := 0, time.Duration(0)
		for {
			select {
			case <-stop:
				over <- n
				return
			case <-time.After(open):
			}
			open = time.Duration(rand.IntN(20000)) * time.Microsecond
			if err := gate.Close(t.Context(), s.auth.Closure); err != nil {
				t.Error(err)
			}
			if n%8 == 7 { // longer than a change waits
				time.Sleep(3100 * time.Millisecond)
				open = 300 * time.Millisecond // and longer than one pause of its
			}
			if _, err := r.SnapshotCut(t.Context(), in.Generation, s.auth.Closure); err != nil {
				t.Errorf("cut %d: %v", n, err)
			}
			if err := gate.Open(t.Context(), s.auth.Closure); err != nil {
				t.Error(err)
			}
			n++
		}
	}()
	later := 0
	look := func(m int, name string) (uint32, []byte) {
		st, body := x.nfs(m, 3, x.entry(name))
		if st != 0 {
			return st, nil
		}
		return st, handleAt(t, "LOOKUP "+name, append(be32(nil, 1), body...))
	}
	attrs := func(m int, fh []byte) string {
		st, body := x.nfs(m, 1, opaque(nil, fh))
		if st != 0 {
			t.Fatalf("GETATTR: %d", st)
		}
		return string(body)
	}
	// do repeats a call until it is done. effect says whether it had its effect.
	do := func(m int, what string, proc uint32, args []byte, effect func() bool) {
		t.Helper()
		for try := 0; ; try++ {
			st, _ := x.nfs(m, proc, args)
			got := effect()
			if st == 0 && got {
				return
			}
			if st != nfsJukebox || got || try > 20 {
				t.Fatalf("%s at daemon %d, try %d: status %d, effect %v", what, m, try, st, got)
			}
			later++
		}
	}
	there := func(m int, name string) func() bool {
		return func() bool { st, _ := look(m, name); return st == 0 }
	}
	gone := func(m int, name string) func() bool {
		return func() bool { st, _ := look(m, name); return st == nfsNoEntry }
	}
	none := make([]byte, 24) // sattr3 that sets nothing
	for round := range 4 {
		m := round % 2 * 2
		o, n := 2-m, func(s string) string { return fmt.Sprintf("%s%d", s, round) }
		do(m, "GUARDED CREATE", 8, append(be32(x.entry(n("g")), 1), none...), there(o, n("g")))
		do(m, "MKDIR", 9, append(x.entry(n("d")), none...), there(o, n("d")))
		do(m, "SYMLINK", 10, opaque(append(x.entry(n("s")), none...), []byte("target")), there(o, n("s")))
		_, fh := look(m, n("g"))
		do(m, "LINK", 15, append(opaque(nil, fh), x.entry(n("l"))...), there(o, n("l")))
		do(m, "RENAME", 14, append(x.entry(n("l")), x.entry(n("r"))...), func() bool {
			a, b := there(o, n("r"))(), there(o, n("l"))()
			if a == b {
				t.Fatalf("RENAME did a half: new %v, old %v", a, b)
			}
			return a
		})
		do(m, "REMOVE", 12, x.entry(n("r")), gone(o, n("r")))
		do(m, "RMDIR", 13, x.entry(n("d")), gone(o, n("d")))
		do(m, "WRITE", 7, x.writeArgs(fh, "data"), func() bool { _, got := x.read(o, fh); return got == "data" })
		before := attrs(o, fh)
		now := be32(be32(be32(be32(be32(be32(be32(nil, 0), 0), 0), 0), 1), 1), 0) // both times now, no guard
		do(m, "SETATTR of now", 2, append(opaque(nil, fh), now...), func() bool { return attrs(o, fh) != before })
		empty := be32(be32(be32(be32(be32(be32(be32(be32(nil, 0), 0), 0), 1), 0), 0), 0), 0)
		do(m, "UNCHECKED CREATE that empties", 8, append(be32(x.entry(n("g")), 0), empty...), func() bool { _, got := x.read(o, fh); return got == "" })
	}
	close(stop)
	t.Logf("%d cuts, %d calls came again", <-over, later)
	_, file := look(0, "g0")
	s.goesOn(x, file)
}

// C stops for good while its Sync, sent at the closed gate, is on its way. The cut ends with
// its context, and a barrier then ends within its times. A set that is HELD already goes on.
func TestReviewMountSyncOfALostNode(t *testing.T) {
	old := evidenceLimits
	evidenceLimits = retentionServeOptions.journals
	defer func() { evidenceLimits = old }()
	for _, held := range []bool{false, true} {
		t.Run(fmt.Sprintf("held=%v", held), func(t *testing.T) {
			for try := range 25 {
				if reviewLostNode(t, try, held) {
					return
				}
			}
			t.Skip("no Sync was on its way when C stopped")
		})
	}
}

func reviewLostNode(t *testing.T, try int, held bool) (hit bool) {
	s := clientsBesideSnapshots(t, time.Hour, true)
	root := s.c.root(1)
	s.c.again(1, root, "file")
	q := fsapi.Command{Operation: fsapi.Sync, Object: root, Durability: fsapi.DirectoryDurability}
	s.c.must(2, q)
	start := time.Now()
	s.c.must(2, q)
	usual := time.Since(start)
	r := s.serves[0].node.Replication()
	in, _ := r.SnapshotInstalled()
	gate := r.SnapshotGate(in.Generation)
	var set *evidenceSet
	if held {
		set = s.held(0xe2)
	} else if err := gate.Close(t.Context(), s.auth.Closure); err != nil {
		t.Fatal(err)
	}
	answer := make(chan error, 1)
	go func() {
		_, err := s.c.call(2, clientRoot, q)
		answer <- err
	}()
	time.Sleep(time.Duration(rand.Int64N(int64(usual))))
	s.cut(2, 0)
	s.cancels[2]()
	s.stopOne(2)
	err := <-answer
	ctx, end := context.WithTimeout(t.Context(), time.Second)
	defer end()
	start = time.Now()
	_, cutErr := r.SnapshotCut(ctx, in.Generation, s.auth.Closure)
	took := time.Since(start)
	if held {
		if cutErr == nil {
			return false
		}
		for _, entry := range s.allow.Entries {
			if err := set.ack(entry); err != nil {
				t.Fatal(err)
			}
		}
		if st := s.awaitPhase(set.id, "RELEASED"); *st.Outcome != "CAPTURED" || !set.restoredNames()["file"] {
			t.Errorf("the set: %+v", st)
		}
		return true
	}
	late := make(chan error, 1) // as the producer's loop, which opens the gate after its time
	go func() { _, err := r.SnapshotCut(t.Context(), in.Generation, s.auth.Closure); late <- err }()
	time.Sleep(100 * time.Millisecond)
	if openErr := gate.Open(t.Context(), s.auth.Closure); openErr != nil {
		t.Fatal(openErr)
	}
	if err := <-late; cutErr == nil {
		return false
	} else if err == nil || !strings.Contains(err.Error(), "outside a closed gate") {
		t.Errorf("a cut whose gate was opened: %v", err)
	}
	t.Logf("try %d: the Sync says %v; the cut after %v: %v", try, err, took, cutErr)
	if err == nil || took > 1500*time.Millisecond {
		t.Error("a Sync that holds up a cut was confirmed, or the cut went on after its time")
	}
	start = time.Now()
	phase := s.reviewHeld(0xe0, 3*time.Second)
	t.Logf("a barrier then: %s after %v", phase, time.Since(start))
	if phase == "HELD" || time.Since(start) > 10*time.Second {
		t.Errorf("a barrier beside the lost Sync: %s after %v", phase, time.Since(start))
	}
	return true
}

// The gate is closed when the mount wants its first change. The export waits for it.
func TestReviewMountFirstChangeAtTheGate(t *testing.T) {
	testNFSLoopback, testNFSUnreservedPorts = true, true
	defer func() { testNFSLoopback, testNFSUnreservedPorts = false, false }()
	for range 10 {
		s := clientsBesideSnapshotsWith(t, time.Hour, false, func(c *Config) {
			c.AllOriginNFSLab, c.AllOriginNFSLabMount = true, true
			c.AllOriginNFSLabListen, c.AllOriginNFSLabClient = "127.0.0.1:"+itoa(testport.Reserve(t)), "127.0.0.1"
		})
		r := s.serves[0].node.Replication()
		in, _ := r.SnapshotInstalled()
		gate := r.SnapshotGate(in.Generation)
		if err := gate.Close(t.Context(), s.auth.Closure); err != nil {
			t.Fatal(err)
		}
		early := strings.Contains(s.logs[2].String(), labReady)
		if !early {
			time.Sleep(3500 * time.Millisecond) // longer than a change waits
			early = strings.Contains(s.logs[2].String(), labReady)
		}
		over := strings.Contains(s.logs[2].String(), labOver)
		if err := gate.Open(t.Context(), s.auth.Closure); err != nil {
			t.Fatal(err)
		}
		s.await("C's export", func() bool { return strings.Contains(s.logs[2].String(), labReady) })
		if over || strings.Contains(s.logs[2].String(), labOver) {
			t.Fatal("the run is over before it began")
		}
		if !early {
			return
		}
	}
	t.Skip("the mount was always first")
}

// A key that is refused beside the snapshot keys or beside the mount is refused beside both.
func TestReviewMountMixedKeys(t *testing.T) {
	base := newServeCluster(t).configs[0]
	config := func(snapshot, mount bool, field int) Config {
		c := base
		withRetention(&c)
		if snapshot {
			withSnapshotCheckpoints(&c)
		}
		c.AllOriginClientIO = true
		if mount {
			withLabMount(&c, "127.0.0.1:20490")
		}
		v := reflect.ValueOf(&c).Elem().Field(field)
		v.SetBool(!v.Bool())
		return c
	}
	fields, refused := reflect.TypeOf(base), 0
	for i := range fields.NumField() {
		if fields.Field(i).Type.Kind() != reflect.Bool || !strings.HasPrefix(fields.Field(i).Name, "AllOrigin") {
			continue
		}
		snapshot, mount, both := checkW1Keys(config(true, false, i), false), checkW1Keys(config(false, true, i), false), checkW1Keys(config(true, true, i), false)
		if (snapshot != nil || mount != nil) != (both != nil) {
			t.Errorf("%s: beside the snapshot keys %v, beside the mount %v, beside both %v", fields.Field(i).Name, snapshot, mount, both)
		}
		t.Logf("%s toggled: %v", fields.Field(i).Name, both)
		if both != nil {
			refused++
		}
	}
	if refused == 0 {
		t.Error("nothing was refused")
	}
}
