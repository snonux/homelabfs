package transition

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/vfs"
	"git.buetow.org/homelabfs/internal/vfs/vfstest"
)

func newCut(t *testing.T, data, names vfs.LossMode, left int) *vfstest.Cut {
	t.Helper()
	sim, err := vfs.NewSimulator(vfs.Config{DataLoss: data, NamespaceLoss: names})
	if err != nil {
		t.Fatal(err)
	}
	return &vfstest.Cut{Simulator: sim, Left: left}
}

func openStore(t *testing.T, b Backend) *Store {
	t.Helper()
	s, err := NewStore(b, testCluster)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// writeLog creates the attempt and records the intent of its first step.
func writeLog(s *Store) error {
	l, err := s.Create(context.Background(), testAttempt, launch1, testHeader(TriggerSequencer))
	if err != nil {
		return err
	}
	return l.commit(context.Background(), Record{Type: TypeIntent, Step: StepsFor(TriggerSequencer)[0].Code})
}

// TestProcessEndThenPowerCut ends the controller at every operation, lets the
// next process read the log, and only then cuts the power. The log and the
// owner that the next process saw must still be there.
func TestProcessEndThenPowerCut(t *testing.T) {
	ctx := context.Background()
	for _, loss := range []struct{ data, names vfs.LossMode }{{vfs.Lose, vfs.Lose}, {vfs.Lose, vfs.Keep}, {vfs.Keep, vfs.Lose}, {vfs.Tear, vfs.Random}} {
		seen := 0
		for at := 0; ; at++ {
			where := fmt.Sprintf("loss %v, end at %d", loss, at)
			disk := newCut(t, loss.data, loss.names, at)
			disk.Part = 2
			err := writeLog(openStore(t, disk))
			if disk.Hit != (err != nil) {
				t.Fatalf("%s: %v", where, err)
			}
			disk.Left = -1

			// Load also finishes the claim of the volumes, so ask for the owner first.
			next := openStore(t, disk)
			owners := map[record.UUID]record.UUID{}
			for _, v := range []record.UUID{volA, volB} {
				if owner, ok, err := next.Owner(ctx, v); err == nil && ok {
					owners[v] = owner
				}
			}
			disk.Crash()
			after := openStore(t, disk)
			for v, owner := range owners {
				seen++
				if got, ok, err := after.Owner(ctx, v); err != nil || !ok || got != owner {
					t.Fatalf("%s: owner of %v was seen, after the power cut: %v %v", where, v, ok, err)
				}
			}
			if log, err := after.Load(ctx, testAttempt, launch2); err == nil {
				seen++
				disk.Crash()
				again, err := openStore(t, disk).Load(ctx, testAttempt, launch2)
				if err != nil || !reflect.DeepEqual(again.Records(), log.Records()) {
					t.Fatalf("%s: the log that was loaded is another one after the power cut: %v", where, err)
				}
			}
			if !disk.Hit {
				break
			}
		}
		if seen == 0 {
			t.Fatal("no run left anything to see")
		}
	}
}

// TestLoadThenPowerCut is the case of the attempt's own log: the process ends
// at either sync of its last record, the next one loads the record and acts on
// it, and then the power goes.
func TestLoadThenPowerCut(t *testing.T) {
	ctx := context.Background()
	for _, left := range []int{2, 3} { // create, write, sync the file, sync the directory
		for _, sameProcess := range []bool{false, true} {
			disk := newCut(t, vfs.Lose, vfs.Lose, -1)
			s := openStore(t, disk)
			l, err := s.Create(ctx, testAttempt, launch1, testHeader(TriggerSequencer))
			if err != nil {
				t.Fatal(err)
			}
			if sameProcess { // it has read the log before
				if l, err = s.Load(ctx, testAttempt, launch1); err != nil {
					t.Fatal(err)
				}
			}
			disk.Left = left
			if err := l.commit(ctx, Record{Type: TypeIntent, Step: StepsFor(TriggerSequencer)[0].Code}); !errors.Is(err, vfstest.ErrCut) {
				t.Fatal(err)
			}
			disk.Left = -1
			if !sameProcess {
				s = openStore(t, disk)
			}
			log, err := s.Load(ctx, testAttempt, launch2)
			if err != nil || len(log.Records()) != 2 {
				t.Fatalf("left %d: %d records, %v", left, len(log.Records()), err)
			}
			disk.Crash()
			if log, err = openStore(t, disk).Load(ctx, testAttempt, launch2); err != nil || len(log.Records()) != 2 {
				t.Fatalf("left %d, same process %v: the intent that was loaded is gone: %v", left, sameProcess, err)
			}
		}
	}
}

// TestCreateAfterProcessEnd: a directory that an ended process made, without
// the sync of its parent, does not take a later attempt with it.
func TestCreateAfterProcessEnd(t *testing.T) {
	ctx := context.Background()
	other := fill[record.UUID](0x21)
	for at := 0; ; at++ {
		disk := newCut(t, vfs.Lose, vfs.Lose, at)
		_ = writeLog(openStore(t, disk))
		if !disk.Hit {
			break
		}
		disk.Left = -1
		h := testHeader(TriggerSequencer)
		h.Supersedes = []record.UUID{testAttempt}
		if _, err := openStore(t, disk).Create(ctx, other, launch2, h); err != nil {
			continue // the first attempt left a torn record: refused, as before
		}
		disk.Crash()
		if _, err := openStore(t, disk).Load(ctx, other, launch2); err != nil {
			t.Fatalf("end at %d: the later attempt is gone after the power cut: %v", at, err)
		}
	}
}

// refuseSync fails the sync of every directory whose name has part.
type refuseSync struct {
	*vfs.Simulator
	part string
}

func (d *refuseSync) SyncDir(ctx context.Context, name string) error {
	if strings.Contains(name, d.part) {
		return errCrash
	}
	return d.Simulator.SyncDir(ctx, name)
}

// TestLogRefusedWithoutSync: a log that cannot be made durable is not read.
func TestLogRefusedWithoutSync(t *testing.T) {
	ctx := context.Background()
	disk := newCut(t, vfs.Lose, vfs.Lose, -1)
	if err := writeLog(openStore(t, disk)); err != nil {
		t.Fatal(err)
	}
	if _, err := openStore(t, &refuseSync{disk.Simulator, "/attempts/"}).Load(ctx, testAttempt, launch2); !errors.Is(err, errCrash) {
		t.Fatalf("attempts log: %v", err)
	}
	if _, _, err := openStore(t, &refuseSync{disk.Simulator, "/volumes/"}).Owner(ctx, volA); !errors.Is(err, errCrash) {
		t.Fatalf("volumes log: %v", err)
	}
	disk.Left = 0 // the sync of the last record is the first changing call
	if _, err := openStore(t, disk).Load(ctx, testAttempt, launch2); !errors.Is(err, vfstest.ErrCut) {
		t.Fatalf("last record: %v", err)
	}
	disk.Left = -1
	if _, err := openStore(t, disk).Load(ctx, testAttempt, launch2); err != nil {
		t.Fatal(err)
	}
}
