package participant

import (
	"errors"
	"reflect"
	"strings"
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

func TestGateLogRefusesWhatItCannotRead(t *testing.T) {
	good, err := EncodeRecord(fence.Record{Kind: fence.Detected, Ordinal: 1, Closure: id(1), Authority: hashOf(t, authority(0x20)), Launch: launch(nodeC, life1)})
	if err != nil {
		t.Fatal(err)
	}
	dir := GateDirectory + "/" + cluster.String() + "/"
	for name, data := range map[string][]byte{dir + gateName(2): good, dir + gateName(1): good[:len(good)-1], dir + "x": good, GateDirectory + "/" + id(2).String() + "/" + gateName(1): good, "gate-v2/x": good} {
		disk := newDisk(t, 5, vfs.Lose)
		plant(t, disk, name, data)
		_, err := OpenGateLog(t.Context(), disk, cluster)
		if err == nil {
			t.Errorf("%s was taken", name)
		}
		if d := new(Damaged); strings.HasPrefix(name, dir) && (!errors.As(err, &d) || d.Path != name) {
			t.Errorf("%s: %v", name, err)
		}
	}
}
