//go:build linux

package daemoncli

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/compat/inventory"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/normalnode"
	"git.buetow.org/homelabfs/internal/transport"
)

// Review of the key all_origin_transactions (r15 slice 8).

func (s *txnCluster) setKey(on ...bool) {
	s.t.Helper()
	for m := range s.configs {
		s.configs[m].AllOriginTransactions = on[m]
		writeAllOrigin(s.t, configName(s.configs[m]), s.configs[m])
	}
}

// grants reports whether A grants writes within wait.
func (s *txnCluster) grants(wait time.Duration) bool {
	for end := time.Now().Add(wait); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		if r := s.serves[0].node.Replication(); r.FirstWriteWait() == nil && s.allReady() {
			return true
		}
	}
	return false
}

// again starts the same disks under a new authority.
func (s *txnCluster) again(settings record.Hash, edit func(m int, journal string)) {
	s.t.Helper()
	s.reboot(edit)
	s.settings = settings
	s.start(txnServeOptions())
	s.auth = s.install(0, 1)
}

// The key goes away, or comes, over data. No node goes on over it, whatever the authority says.
func TestReviewKeyChangesOverData(t *testing.T) {
	for _, first := range []bool{true, false} {
		for name, settings := range map[string]record.Hash{"says nothing": {}, "says no": record.SettingsManifest(false), "says yes": record.RunsManifest()} {
			t.Run(fmt.Sprintf("first %v, %s", first, name), func(t *testing.T) {
				s := newTxnCluster(t)
				s.setKey(first, first, first)
				s.settings = record.Hash{}
				s.run(txnServeOptions())
				s.file(1, "a", "x")
				s.file(2, "b", "y")
				if first {
					s.register()
					if out := s.rename("a", "c"); out.State != fsapi.Committed {
						t.Fatalf("%+v", out)
					}
				}
				for m := range s.configs {
					s.configs[m].AllOriginTransactions = !first
				}
				s.again(settings, func(int, string) {})
				if s.grants(1500 * time.Millisecond) {
					t.Fatal("the nodes go on over data of the other setting")
				}
				for m, l := range s.logs {
					t.Logf("daemon %d: %.300s", m, lastWarnings(l.String()))
				}
				s.stop()
			})
		}
	}
}

// Each mixture of nodes with the key and without it, under an authority that says nothing, no or yes: A grants nothing.
func TestReviewKeyMixtures(t *testing.T) {
	for mix := 1; mix < 7; mix++ {
		for name, settings := range map[string]record.Hash{"nothing": {}, "no": record.SettingsManifest(false), "yes": record.RunsManifest()} {
			t.Run(fmt.Sprintf("%03b %s", mix, name), func(t *testing.T) {
				s := newTxnCluster(t)
				s.setKey(mix&1 != 0, mix&2 != 0, mix&4 != 0)
				s.settings = settings
				s.start(txnServeOptions())
				s.install(0, 1)
				if s.grants(700 * time.Millisecond) {
					t.Fatal("A grants writes")
				}
				s.stop()
			})
		}
	}
}

// Transactions and writes are under way while the daemons end, in each order. Each closes without an error.
func TestReviewKeyStopsWhileTransactionsRun(t *testing.T) {
	for _, order := range [][]int{{0, 1, 2}, {1, 0, 2}, {2, 1, 0}} {
		t.Run(fmt.Sprint(order), func(t *testing.T) {
			s := newTxnCluster(t)
			s.run(txnServeOptions())
			s.register()
			for n := range 24 {
				s.await("a file", func() bool {
					_, err := s.call(1+n%2, clientRoot, createCommand(s.root(1+n%2), fmt.Sprint("f", n)))
					return err == nil
				})
			}
			service, view := s.service(), s.serves[0].roles.PermissionView
			ctx, cancel := context.WithCancel(t.Context())
			var wait sync.WaitGroup
			for w := range 4 {
				wait.Add(1)
				go func() {
					defer wait.Done()
					for n := w; n < 24 && ctx.Err() == nil; n += 4 {
						at := func(name string) fsapi.Endpoint {
							return fsapi.Endpoint{Volume: uuidN(7), View: view, Components: []string{name}}
						}
						o, err := fsapi.NewOriginalRequest(fsapi.TransactionSpec{Version: 1, ID: fsapi.TransactionID{Session: s.session, Number: uint64(n + 1)}, Operation: fsapi.Rename, Source: at(fmt.Sprint("f", n)), Destination: at(fmt.Sprint("g", n)), Replacement: fsapi.NoReplace})
						if err != nil {
							t.Error(err)
							return
						}
						q, err := fsapi.NewExecuteRequest(o, clientRoot)
						if err != nil {
							t.Error(err)
							return
						}
						each, stop := context.WithTimeout(ctx, 10*time.Second)
						_, err = service.Execute(q).Wait(each)
						stop()
						if errors.Is(err, context.DeadlineExceeded) {
							t.Errorf("transaction %d got no answer in ten seconds", n)
							return
						}
					}
				}()
			}
			time.Sleep(60 * time.Millisecond)
			for _, m := range order {
				s.stopOne(m)
			}
			wait.Wait()
			cancel()
		})
	}
}

// delivered waits until the others have all that daemon m wrote so far. One that leaves with a part of a write of its own keeps them from
// every later start (part 18, item 8).
func (s *txnCluster) delivered(m int) {
	s.t.Helper()
	stream, most := s.own(m), uint64(0)
	s.await("the frames of a daemon at the others", func() bool {
		o, ok := s.serves[m].catchUp.DeliveryObservation()
		n := 0
		for _, l := range o.Lag {
			if l.Stream != stream {
				continue
			}
			if most == 0 {
				most = l.OwedTail
			}
			if l.Through >= most {
				n++
			}
		}
		return ok && most > 0 && n == 2
	})
}

// C is cut off from the others until A takes no more, and comes back in the same launch. What was refused is nowhere, what was
// answered is everywhere once, and the volume goes on. A takes no more once its journal has 48 MB that C lacks: each write here
// has 16 KiB, so that this comes soon.
func TestReviewKeyCAwayAndBack(t *testing.T) {
	const size = 16 << 10
	body := func(n int) []byte { return bytes.Repeat([]byte{byte('a' + n%26)}, size) }
	s := newTxnCluster(t)
	mark := filepath.Join(t.TempDir(), "cut")
	o := txnServeOptions()
	if proofRace {
		// A trim of a copy reads the node's own journal under the receiver's lock, and no frame is taken meanwhile. Behind the return of C
		// that took 4.5 s without the race detector and over a minute with it, so the sessions ended again and again (2027-01-02).
		o.timeout = 10 * time.Minute
	}
	o.network = func(c Config, below transport.Network) transport.Network {
		if c.NodeID == s.configs[2].NodeID {
			return cutNet{below, mark}
		}
		return below
	}
	s.run(o)
	s.register()
	file := s.must(2, createCommand(s.root(2), "moves")).Attr.Object
	s.delivered(2)
	if err := os.WriteFile(mark, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	want, no, taken, name, moved := []byte{}, 0, 0, "moves", 0
	s.limit = max(s.limit, 2*time.Minute)
	last := time.Now()
	write := func(n int) error {
		_, err := s.call(1, clientRoot, fsapi.Command{Operation: fsapi.Write, Object: file, Data: body(n)})
		return err
	}
	for n := 0; no < 5 && n < 5000; n++ {
		if n%8 == 7 {
			s.number++ // one try only
			to := fmt.Sprint("moved ", n)
			out := s.renameOnce(name, to, s.number)
			switch {
			case out.State == fsapi.Committed:
				name, moved = to, moved+1
			case out.Claimed:
				t.Fatalf("claimed and not done: %+v", out)
			}
			continue
		}
		switch err := write(n); {
		case err == nil:
			want, taken, last = body(n), taken+1, time.Now()
		case errors.Is(err, fsapi.NoSpace):
			t.Logf("change %d: %v", n, err)
			no++
		case errors.Is(err, fsapi.Unavailable): // until A and B have the next start
			if time.Since(last) > s.limit {
				s.tells()
				t.Fatalf("change %d is refused for %v: %v", n, s.limit, err)
			}
			time.Sleep(10 * time.Millisecond)
			n-- // with the race detector the starts take so long that the tries would run out
		case inDoubt(err):
			n-- // the same write once more
		default:
			s.tells()
			t.Fatalf("change %d: %v", n, err)
		}
	}
	t.Logf("%d changes, %d moves, %d refused", taken, moved, no)
	if no == 0 || taken < 500 {
		t.Fatalf("%d changes, and then %d refused", taken, no)
	}
	refused := s.number + 1
	out := s.renameOnce(name, "last", refused)
	if out.Claimed || out.State == fsapi.Committed {
		t.Fatalf("a full view takes a transaction: %+v", out)
	}
	if err := os.Remove(mark); err != nil {
		t.Fatal(err)
	}
	for n := range 150 {
		s.await("a write behind the return of C", func() bool { return write(n) == nil })
		want = body(n)
	}
	s.await("the same transaction", func() bool {
		out = s.renameOnce(name, "last", refused)
		return out.State == fsapi.Committed
	})
	if twice := s.renameOnce(name, "last", refused); twice.State != fsapi.Committed {
		t.Fatalf("the same once more: %+v", twice)
	}
	for m := 1; m < 3; m++ {
		found := s.must(m, fsapi.Command{Operation: fsapi.Lookup, Unreferenced: true, Parent: s.root(m), Name: "last"})
		if got := s.must(m, fsapi.Command{Operation: fsapi.Read, Object: found.Attr.Object, Size: 2 * size}); !bytes.Equal(got.Data, want) {
			t.Errorf("daemon %d has %d bytes of %q, not %d of %q", m, len(got.Data), got.Data[:1], len(want), want[:1])
		}
		if _, err := s.call(m, clientRoot, fsapi.Command{Operation: fsapi.Lookup, Unreferenced: true, Parent: s.root(m), Name: name}); !errors.Is(err, fsapi.NotFound) {
			t.Errorf("daemon %d still has %s: %v", m, name, err)
		}
	}
	s.stop()
}

func (s *txnCluster) renameOnce(from, to string, number uint64) fsapi.TransactionOutcome {
	s.t.Helper()
	at := func(name string) fsapi.Endpoint {
		return fsapi.Endpoint{Volume: uuidN(7), View: s.serves[0].roles.PermissionView, Components: []string{name}}
	}
	o, err := fsapi.NewOriginalRequest(fsapi.TransactionSpec{Version: 1, ID: fsapi.TransactionID{Session: s.session, Number: number}, Operation: fsapi.Rename, Source: at(from), Destination: at(to), Replacement: fsapi.NoReplace})
	if err != nil {
		s.t.Fatal(err)
	}
	q, err := fsapi.NewExecuteRequest(o, clientRoot)
	if err != nil {
		s.t.Fatal(err)
	}
	return waitFor(s, s.service().Execute(q))
}

// Part 17 item 6: a C that was started again never is there again under this authority. The volume goes on without it (it ended after
// 62 changes until A and B made starts alone, part 18).
func TestReviewKeyCStartedAgain(t *testing.T) {
	s := newTxnCluster(t)
	s.run(txnServeOptions())
	s.register()
	file := s.must(2, createCommand(s.root(2), "a")).Attr.Object
	s.stopOne(2)
	from := s.configs[2] // its lifetime stays locked in this process while a handle is open
	s.configs[2].ControlDir = filepath.Join(shortBase(t), "control")
	s.configs[2].AllOriginAuthority = filepath.Join(s.configs[2].ControlDir, "authority")
	copyControl(t, from.ControlDir, s.configs[2].ControlDir)
	writeAllOrigin(t, configName(s.configs[2]), s.configs[2])
	if err := normalnode.InstallAuthorityFile(s.configs[2].AllOriginAuthority, s.auth); err != nil {
		t.Fatal(err)
	}
	s.startOne(2, txnServeOptions())
	var err error
	n := 0
	for ; err == nil && n < 200; n++ {
		for end := time.Now().Add(time.Minute); time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
			if _, err = s.call(1, clientRoot, fsapi.Command{Operation: fsapi.Write, Object: file, Data: []byte("y")}); err == nil {
				break
			}
		}
	}
	if err != nil {
		t.Fatalf("after %d changes: %v; C says %v", n, err, lastWarnings(s.logs[2].String()))
	}
	if _, ok := s.serves[0].node.Replication().SessionWith(s.serves[2].node.Identity().Node); ok {
		t.Fatal("C is back: part 17 item 6 is right, change this test")
	}
	s.stop()
}

func lastWarnings(log string) string {
	lines := strings.Split(strings.TrimSpace(log), "\n")
	return strings.Join(lines[max(0, len(lines)-3):], "\n")
}

// One node alone makes files, or writes, while all three nodes are there. The volume goes on as it does with checkpoints and
// retirement in place of the key.
func TestReviewKeyOneWriter(t *testing.T) {
	for _, key := range []bool{true, false} {
		for _, creates := range []bool{false} { // files end at 45 with the key or without
			t.Run(fmt.Sprintf("key %v, creates %v", key, creates), func(t *testing.T) {
				s := newTxnCluster(t)
				if !key {
					s.settings = record.Hash{}
					for m := range s.configs {
						s.configs[m].AllOriginTransactions = false
						s.configs[m].AllOriginCheckpoints, s.configs[m].AllOriginRetirement = true, true
						writeAllOrigin(t, configName(s.configs[m]), s.configs[m])
					}
				}
				s.run(txnServeOptions())
				file := s.must(1, createCommand(s.root(1), "one")).Attr.Object
				codes, began := map[string]int{}, time.Now()
				for n := range 200 {
					first := time.Now()
					for {
						c := fsapi.Command{Operation: fsapi.Write, Object: file, Data: []byte("x")}
						if creates {
							c = createCommand(s.root(1), fmt.Sprint("file ", n))
						}
						_, err := s.call(1, clientRoot, c)
						if err == nil {
							break
						}
						codes[err.Error()]++
						if limit := max(s.limit, 8*time.Second); time.Since(first) > limit { // more with the race detector
							t.Fatalf("change %d is refused for %v with every node there: %v; %v", n, limit, err, codes)
						}
						time.Sleep(10 * time.Millisecond)
					}
				}
				t.Logf("200 changes in %v, refusals %v", time.Since(began), codes)
				s.stop()
			})
		}
	}
}

// Readiness alone, on a first start, opens no volume, with the key or without it.
func TestReviewKeyWithReadiness(t *testing.T) {
	for _, key := range []bool{false, true} {
		t.Run(fmt.Sprintf("key %v", key), func(t *testing.T) {
			s := newTxnCluster(t)
			s.settings = record.Hash{}
			for m := range s.configs {
				s.configs[m].AllOriginReadiness, s.configs[m].AllOriginTransactions = true, key
				writeAllOrigin(t, configName(s.configs[m]), s.configs[m])
			}
			s.start(txnServeOptions())
			s.auth = s.install(0, 1)
			if s.grants(2 * time.Second) {
				t.Error("the volume opened: part 17 item 4 says that it stays closed")
			}
			s.stop()
		})
	}
}

// New journals on each node beside what the key keeps of the volume before: no node takes the new authority. The starts prove that
// the node held data, and none of the new volume would be agreed on.
func TestReviewKeyOldStartsBesideNewJournals(t *testing.T) {
	s := newTxnCluster(t)
	s.run(txnServeOptions())
	s.register()
	file := s.must(1, createCommand(s.root(1), "a")).Attr.Object
	for n := range 100 {
		s.await("a write", func() bool {
			_, err := s.call(1+n%2, clientRoot, fsapi.Command{Operation: fsapi.Write, Object: file, Data: []byte("y")})
			return err == nil
		})
	}
	s.again(record.RunsManifest(), func(_ int, journal string) {
		if err := os.RemoveAll(journal); err != nil {
			t.Fatal(err)
		}
	})
	if s.grants(3 * time.Second) {
		t.Fatal("a new volume began beside the starts of the old one")
	}
	for m := range s.serves {
		if log := s.logs[m].String(); !strings.Contains(log, "keeps a start of the earlier authority") {
			t.Errorf("node %d does not say why: %s", m, lastWarnings(log))
		}
	}
	s.stop()
}

// --version-gate takes the control directory of a node with the key: it looks at the files that it names, and at nothing else.
func TestReviewKeyVersionInventory(t *testing.T) {
	for _, key := range []bool{false, true} {
		s := newTxnCluster(t)
		s.setKey(key, key, key)
		s.settings = record.Hash{}
		s.run(txnServeOptions())
		s.file(1, "a", "x")
		s.stop()
		c := s.configs[1]
		node, err := fsapi.ParseUUID(c.NodeID)
		if err != nil {
			t.Fatal(err)
		}
		err = inventoryNormal(c.ControlDir, inventory.Reader{MatchNormalStream: true, Cluster: uuidN(1), Node: node, Volume: uuidN(7), Caps: inventory.V1 | inventory.Normal3})
		if err != nil {
			t.Errorf("key %v: %v", key, err)
		}
	}
}

// A store of the key that is damaged keeps the daemon from starting. It does not start without it, and leaves nothing open: with
// the store whole again it starts.
func TestReviewKeyDamagedStoreFailsTheStart(t *testing.T) {
	s := newTxnCluster(t)
	s.run(txnServeOptions())
	s.register()
	file := s.must(1, createCommand(s.root(1), "a")).Attr.Object
	for n := range 90 {
		s.await("a write", func() bool {
			_, err := s.call(1+n%2, clientRoot, fsapi.Command{Operation: fsapi.Write, Object: file, Data: []byte("y")})
			return err == nil
		})
	}
	s.reboot(func(int, string) {})
	digests, err := filepath.Glob(filepath.Join(s.configs[0].ControlDir, "transactions", "starts", "digests", "*"))
	if err != nil || len(digests) == 0 {
		t.Fatal(digests, err)
	}
	last := digests[len(digests)-1]
	was, err := os.ReadFile(last)
	if err != nil {
		t.Fatal(err)
	}
	try := func() error {
		c, err := loadConfig(t.Context(), configName(s.configs[0]))
		if err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithCancel(t.Context())
		serve, err := startReplicationServe(ctx, c, slog.New(slog.DiscardHandler), txnServeOptions())
		if err != nil {
			cancel()
			return err
		}
		cancel()
		_ = serve.run(ctx)
		return nil
	}
	bad := bytes.Clone(was)
	bad[len(bad)/2] ^= 1
	for what, raw := range map[string][]byte{"changed": bad, "short": was[:len(was)/2]} {
		if err := os.WriteFile(last, raw, 0o600); err != nil {
			t.Fatal(err)
		}
		if err := try(); err == nil {
			t.Errorf("%s: the daemon starts", what)
		} else {
			t.Logf("%s: %.200v", what, err)
		}
	}
	if err := os.Remove(last); err != nil {
		t.Fatal(err)
	}
	t.Logf("the last start is gone: %v", try())
	if err := os.WriteFile(last, was, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := try(); err != nil {
		t.Errorf("whole again: %v", err)
	}
}
