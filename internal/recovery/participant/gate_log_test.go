package participant

import (
	"bytes"
	"errors"
	"os"
	"reflect"
	"testing"

	"git.buetow.org/homelabfs/internal/recovery/fence"
	"git.buetow.org/homelabfs/internal/vfs"
)

func openGateLog(t *testing.T, disk *faultFS) *GateLog {
	t.Helper()
	l, err := OpenGateLog(t.Context(), disk, cluster)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = l.Close() })
	return l
}

func gateOver(t *testing.T, log fence.RecordLog) *fence.ServingGate {
	t.Helper()
	a := authority(0x20)
	g, err := fence.NewServingGate(t.Context(), fence.GateConfig{Closure: a.Closure, Authority: hashOf(t, a), Launch: launch(nodeC, life1), Log: log})
	if err != nil {
		t.Fatal(err)
	}
	return g
}

var unchanged = fence.Revalidation{G06: true, Volumes: []fence.VolumeCounters{{Volume: id(0x20), InstalledEpoch: 1, FloorEpoch: 1, FloorTerm: 1, Granted: true, GrantEpoch: 1, GrantTerm: 1}}}

// outage is one detection to its end.
func outage(t *testing.T, g *fence.ServingGate) error {
	t.Helper()
	if err := g.Detect(t.Context(), "no answer"); err != nil {
		return err
	}
	if err := g.Revalidate(t.Context(), unchanged); err != nil {
		return err
	}
	w := g.Withdrawal()
	return g.Acknowledged(w)
}

func TestGateLogKeepsRecords(t *testing.T) {
	disk := newDisk(t, 1, vfs.Lose)
	l := openGateLog(t, disk)
	if err := outage(t, gateOver(t, l)); err != nil {
		t.Fatal(err)
	}
	want := l.Records()
	if len(want) != 3 || want[2].Kind != fence.Withdrawn || want[2].Ref != want[1].Ordinal {
		t.Fatalf("%+v", want)
	}
	if _, err := OpenGateLog(t.Context(), disk, cluster); !errors.Is(err, vfs.ErrLocked) {
		t.Fatalf("a second writer: %v", err)
	}
	_ = l.Close()
	if err := l.Append(t.Context(), want[0]); !errors.Is(err, errClosed) {
		t.Fatalf("after Close: %v", err)
	}
	disk.Crash()
	again := openGateLog(t, disk)
	if got := again.Records(); !reflect.DeepEqual(got, want) {
		t.Fatalf("%+v, before %+v", got, want)
	}
	if err := again.Append(t.Context(), want[2]); !errors.Is(err, ErrInvalid) {
		t.Fatalf("an old ordinal: %v", err)
	}
	if got := gateOver(t, again).State(); got != fence.Withdrawing {
		t.Fatalf("after a crash the gate is %v", got)
	}
}

// The power goes before each step of an outage: the log opens, says what the gate was told was
// durable, and a gate over it ends the same outage.
func TestGateLogCrashAtEachWrite(t *testing.T) {
	for _, mode := range []vfs.LossMode{vfs.Lose, vfs.Tear} {
		for at := 1; ; at++ {
			disk := newDisk(t, uint64(at), mode)
			l := openGateLog(t, disk)
			g := gateOver(t, l)
			fired := disk.crashAt(at)
			err := outage(t, g)
			told := l.Records()
			disk.set(nil)
			_ = l.Close()
			if !*fired {
				if err != nil || at < 10 {
					t.Fatalf("%d steps, %v", at, err)
				}
				break
			}
			next := openGateLog(t, disk)
			if got := next.Records(); len(got) < len(told) || !reflect.DeepEqual(got[:len(told)], told) {
				t.Fatalf("step %d: %+v, told %+v", at, got, told)
			}
			g = gateOver(t, next)
			if len(next.Records()) > 0 && g.State() == fence.Serving {
				t.Fatalf("step %d: open over %+v", at, next.Records())
			}
			if g.State() == fence.Serving {
				err = outage(t, g)
			} else if err = g.Revalidate(t.Context(), unchanged); err == nil {
				w := g.Withdrawal()
				err = g.Acknowledged(w)
			}
			if err != nil || g.State() != fence.Serving {
				t.Fatalf("step %d: %v, %v", at, g.State(), err)
			}
			_ = next.Close()
		}
	}
}

// A write that failed is found out by Reopen, in the same process.
func TestGateLogReopen(t *testing.T) {
	for _, op := range []string{"open", "write", "sync", "rename", "syncdir"} {
		disk := newDisk(t, 3, vfs.Lose)
		l := openGateLog(t, disk)
		disk.set(func(_ int, at, _ string) error {
			if at == op {
				return errCut
			}
			return nil
		})
		if err := gateOver(t, l).Detect(t.Context(), "x"); err == nil {
			t.Fatalf("%s: %v", op, err)
		}
		disk.set(nil)
		if err := l.Append(t.Context(), fence.Record{Kind: fence.Detected, Ordinal: 9, Closure: id(1), Authority: hashOf(t, authority(0x20)), Launch: launch(nodeC, life1)}); !errors.Is(err, ErrFailed) {
			t.Fatalf("%s: a failed log took a record: %v", op, err)
		}
		if err := l.Reopen(t.Context()); err != nil {
			t.Fatal(err)
		}
		if n, want := len(l.Records()), map[string]int{"syncdir": 1}[op]; n != want {
			t.Fatalf("%s: %d records, want %d", op, n, want)
		}
		g := gateOver(t, l)
		if err := g.Detect(t.Context(), "x"); err != nil || g.State() != fence.Gated {
			t.Fatalf("%s: %v, %v", op, g.State(), err)
		}
	}
}

// The log stays short, and what is left still says where the gate is.
func TestGateLogIsBounded(t *testing.T) {
	disk := newDisk(t, 4, vfs.Lose)
	l := openGateLog(t, disk)
	g := gateOver(t, l)
	for range maxGateRecords {
		if err := outage(t, g); err != nil {
			t.Fatal(err)
		}
	}
	if err := g.Detect(t.Context(), "the last"); err != nil {
		t.Fatal(err)
	}
	if err := l.Reopen(t.Context()); err != nil {
		t.Fatal(err)
	}
	got := l.Records()
	if len(got) != maxGateRecords || got[len(got)-1].Ordinal != 3*maxGateRecords+2 || gateOver(t, l).State() != fence.Gated {
		t.Fatalf("%d records, last %+v", len(got), got[len(got)-1])
	}
}

// A file that cannot be read is of an earlier launch when the log opens: it is set aside with its bytes, the rest is read, and
// the log goes on. The same file behind the opening can be of this launch and refuses the log. So does a directory of another
// version or cluster at any time.
func TestGateLogRefusesWhatItCannotRead(t *testing.T) {
	rec := func(n uint64) []byte {
		b, err := EncodeRecord(fence.Record{Kind: fence.Detected, Ordinal: n, Closure: id(1), Authority: hashOf(t, authority(0x20)), Launch: launch(nodeC, life1)})
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	good, dir := rec(1), GateDirectory+"/"+cluster.String()+"/"
	for name, data := range map[string][]byte{GateDirectory + "/" + id(2).String() + "/" + gateName(1): good, "gate-v2/x": good} {
		disk := newDisk(t, 5, vfs.Lose)
		plant(t, disk, name, data)
		if _, err := OpenGateLog(t.Context(), disk, cluster); err == nil {
			t.Errorf("%s was taken", name)
		}
	}
	for name, data := range map[string][]byte{gateName(2): good, gateName(4): good[:len(good)-1], "x": good} {
		disk := newDisk(t, 5, vfs.Lose)
		plant(t, disk, dir+gateName(3), rec(3))
		plant(t, disk, dir+gateAside+name, []byte("of an earlier start"))
		plant(t, disk, dir+name, data)
		l := openGateLog(t, disk)
		d := new(Damaged)
		if a := l.Aside(); len(a) != 1 || !errors.As(a[0], &d) || d.Path != dir+gateAside+gateAside+name || len(l.Records()) != 1 {
			t.Fatalf("%s: %v, %d records", name, a, len(l.Records()))
		}
		if err := outage(t, gateOver(t, l)); err != nil || len(l.Records()) != 4 {
			t.Fatalf("%s: %v, %d records", name, err, len(l.Records()))
		}
		_ = l.Close()
		disk.Crash()
		f, err := disk.Open(t.Context(), d.Path, os.O_RDONLY, 0)
		if err != nil {
			t.Fatal(err)
		}
		kept := make([]byte, len(data))
		if _, err := f.ReadAt(t.Context(), kept, 0); err != nil || !bytes.Equal(kept, data) {
			t.Errorf("%s: %x, %v", name, kept, err)
		}
		_ = f.Close()
		if l = openGateLog(t, disk); len(l.Aside()) != 0 || len(l.Records()) != 4 {
			t.Fatalf("%s: again %v, %d records", name, l.Aside(), len(l.Records()))
		}
		plant(t, disk, dir+gateName(9), []byte("torn"))
		if err := l.Reopen(t.Context()); !errors.As(err, &d) || d.Path != dir+gateName(9) {
			t.Errorf("%s: damage behind the opening: %v", name, err)
		}
	}
}

// A disk that cannot set the file aside refuses the log, and the file stays.
func TestGateLogCannotSetAside(t *testing.T) {
	name := GateDirectory + "/" + cluster.String() + "/" + gateName(1)
	for _, op := range []string{"rename", "syncdir"} {
		disk := newDisk(t, 6, vfs.Lose)
		plant(t, disk, name, []byte("torn"))
		renamed := false
		disk.set(func(_ int, at, _ string) error {
			if at == op && (op == "rename" || renamed) {
				return errCut
			}
			renamed = renamed || at == "rename"
			return nil
		})
		if _, err := OpenGateLog(t.Context(), disk, cluster); !errors.Is(err, errCut) {
			t.Errorf("%s: %v", op, err)
		}
		disk.set(nil)
		if l := openGateLog(t, disk); len(l.Records()) != 0 {
			t.Errorf("%s: %+v", op, l.Records())
		}
	}
}
