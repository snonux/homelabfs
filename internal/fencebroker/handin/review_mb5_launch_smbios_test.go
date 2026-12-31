package handin

import (
	"bytes"
	"errors"
	"math/rand/v2"
	"os"
	"testing"

	"git.buetow.org/homelabfs/internal/fencebroker/codec"
	"git.buetow.org/homelabfs/internal/journal/record"
)

// withUUID is type 1 as bhyve makes it with -U: the first three fields of the UUID are little endian (uuid_enc_le).
func withUUID(vm record.UUID, serial, sku string) []byte {
	b := systemInformation(serial, sku)
	u := vm
	u[0], u[1], u[2], u[3], u[4], u[5], u[6], u[7] = vm[3], vm[2], vm[1], vm[0], vm[5], vm[4], vm[7], vm[6]
	copy(b[8:24], u[:])
	return b
}

// L1, red until the cure. "vm clone" keeps bhyve_options, with the permit of the guest that was cloned, and draws a new UUID. Started
// while that permit is there, the clone gets the launch of the other guest. The firmware tells it that it is another machine.
func TestReviewTheTextIsForThisMachine(t *testing.T) {
	serial, sku := Text(target)
	if got, err := Read(bhyve(table(withUUID(target.VM, serial, sku)))); err != nil || got != target {
		t.Errorf("its own: %+v, %v", got, err)
	}
	if got, err := Read(bhyve(table(withUUID(id(9), serial, sku)))); !errors.Is(err, ErrNone) || got != (codec.Target{}) {
		t.Errorf("machine %v takes the launch of machine %v: %v", id(9), got.VM, err)
	}
}

// Damaged memory gives an error or the right answer, and no panic.
func TestReviewDamagedFirmware(t *testing.T) {
	serial, sku := Text(target)
	good := table(withUUID(target.VM, serial, sku))
	r := rand.New(rand.NewPCG(1, 2)) //nolint:gosec // a test that repeats
	for range 5000 {
		bad := bytes.Clone(good)
		for range 1 + r.IntN(4) {
			bad[r.IntN(len(bad))] = byte(r.Uint32())
		}
		entry := old(0xf101f, len(bad)-r.IntN(3))
		if r.IntN(2) == 0 {
			entry = newer(0xf101f, len(bad)+r.IntN(1<<16))
		}
		got, err := Read(machine{0xf1000: entry, 0xf101f: bad})
		if err != nil && got != (codec.Target{}) {
			t.Fatalf("%+v with %v", got, err)
		}
	}
	for _, at := range []int64{0xffff0, 0xfffe0} { // an entry point that the ROM cuts
		if _, err := Read(machine{at: old(0xe0000, len(good)), 0xe0000: good}); at == 0xffff0 && !errors.Is(err, ErrNone) {
			t.Errorf("at %#x: %v", at, err)
		}
	}
}

// HFS_REVIEW_MEMORY is the first MiB of a guest, for example as smbiostbl.c of FreeBSD builds it.
func TestReviewRealTable(t *testing.T) {
	name := os.Getenv("HFS_REVIEW_MEMORY")
	if name == "" {
		t.Skip("HFS_REVIEW_MEMORY")
	}
	raw, err := os.ReadFile(name) //nolint:gosec // given by who runs the test
	if err != nil {
		t.Fatal(err)
	}
	if got, err := Read(bytes.NewReader(raw)); err != nil || got != target {
		t.Errorf("%+v, %v", got, err)
	}
}
