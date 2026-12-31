package launchguard

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/fencebroker"
	"git.buetow.org/homelabfs/internal/fencebroker/codec"
)

// Each start is on the disk with the machine and its boot before the command that starts the guest runs.
func TestAStartIsRecordedFirst(t *testing.T) {
	w := newWorld(t)
	var before []byte
	w.host.onStart = func() { before = w.read("store/audit/00000000000000000001.bin") }
	id := identity(1)
	if _, err := w.launch("hfs-test0", id); err != nil || len(before) == 0 {
		t.Fatal("no record at the start:", err)
	}
	w.broker(func(b *fencebroker.Broker) {
		all, err := b.Audit()
		want := fencebroker.AuditRecord{Sequence: 1, Event: fencebroker.EventStartedInTurn, VM: uid(0x10),
			Start: fencebroker.Start{Launch: codec.NodeLaunch{Node: uid(0x20), Incarnation: id.Incarnation, Launch: id.Launch}, Kernel: boot(2)}}
		if err != nil || len(all) != 1 || all[0] != want {
			t.Errorf("%+v, %v", all, err)
		}
	})
}

// Whoever does not know the boot starts nothing. A launch of an earlier boot is not started again, and a fresh one is.
func TestNoStartWithoutItsBoot(t *testing.T) {
	w := newWorld(t)
	w.noKernel = errors.New("no sysctl")
	if _, err := w.launch("hfs-test0", identity(1)); !errors.Is(err, ErrKernel) {
		t.Error("without a boot:", err)
	}
	w.noKernel = nil
	if _, err := w.launch("hfs-test0", identity(1)); err != nil {
		t.Fatal(err)
	}
	w.host.starts, w.kernel = nil, boot(3)
	if _, err := w.launch("hfs-test0", identity(1)); !errors.Is(err, fencebroker.ErrInhibited) || len(w.host.starts) != 0 {
		t.Error("a launch of the boot before:", err, w.host.starts)
	}
	w.wantPermit("hfs-test0", false, "after a refusal")
	w.wantLocks(false, "after a refusal")
	if _, err := w.launch("hfs-test0", Identity{}); err != nil {
		t.Error("a fresh launch:", err)
	}
}

func TestTheMachineAndItsBoot(t *testing.T) {
	const firmware, system = "4C4C4544-0042-3510-8054-B9C04F564432", "0d5c7ea1-9c53-11ee-8c90-0242ac120002"
	const drawn = "9b2f6c1e-3d57-4a08-b1c4-7e60d2a95f13"
	id := []byte("0123456789abcdef")
	k, err := kernelOf(firmware, system, drawn, id)
	if err != nil || string(k.Boot[:]) != string(id) {
		t.Fatal(k, err)
	}
	for name, c := range map[string][3]string{"other firmware": {system, system, drawn}, "other system": {firmware, firmware, drawn},
		"changed over": {system, firmware, drawn}, "another one drawn": {firmware, system, "8b2f6c1e-3d57-4a08-b1c4-7e60d2a95f13"}} {
		if o, err := kernelOf(c[0], c[1], c[2], id); err != nil || o.Host == k.Host || o.Boot != k.Boot {
			t.Errorf("%s: %+v %v", name, o, err)
		}
	}
	for name, c := range map[string]struct {
		firmware, system string
		boot             []byte
	}{
		"no firmware":       {"", system, id},
		"firmware of zeros": {"00000000-0000-0000-0000-000000000000", system, id},
		"firmware unset":    {"FFFFFFFF-FFFF-FFFF-FFFF-FFFFFFFFFFFF", system, id},
		"firmware in words": {"Not Settable", system, id},
		"system of zeros":   {firmware, "00000000-0000-0000-0000-000000000000", id},
		"no boot":           {firmware, system, nil},
		"a boot of zeros":   {firmware, system, make([]byte, 16)},
		"half a boot":       {firmware, system, id[:8]},
	} {
		if k, err := kernelOf(c.firmware, c.system, drawn, c.boot); err == nil {
			t.Errorf("%s: %+v", name, k)
		}
	}
	for _, bad := range []string{"", "0", "00000000-0000-0000-0000-000000000000", firmware, strings.ToLower(firmware), system} {
		if k, err := kernelOf(firmware, system, bad, id); err == nil {
			t.Errorf("%q was drawn: %+v", bad, k)
		}
	}
}

// The drawn UUID comes from a file that only its owner can write, or there is none.
func TestTheDrawnUUIDOfTheMachine(t *testing.T) {
	dir := t.TempDir()
	file, link, folder := filepath.Join(dir, "machine"), filepath.Join(dir, "link"), filepath.Join(dir, "folder")
	must(t, os.WriteFile(file, []byte("9b2f6c1e-3d57-4a08-b1c4-7e60d2a95f13\n"), 0o444))
	must(t, os.Symlink(file, link))
	must(t, os.Mkdir(folder, 0o700))
	if got, err := readMachine(file, os.Getuid()); err != nil || got != "9b2f6c1e-3d57-4a08-b1c4-7e60d2a95f13" {
		t.Error(got, err)
	}
	if _, err := readMachine(file, os.Getuid()+1); err == nil {
		t.Error("a file of somebody else is taken")
	}
	for _, path := range []string{link, folder, filepath.Join(dir, "none")} {
		if got, err := readMachine(path, os.Getuid()); err == nil {
			t.Errorf("%s: %q", path, got)
		}
	}
	must(t, os.Chmod(file, 0o464))
	if _, err := readMachine(file, os.Getuid()); err == nil {
		t.Error("a file that others can write is taken")
	}
}
