package fencebroker_test

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"git.buetow.org/homelabfs/internal/fencebroker"
	"git.buetow.org/homelabfs/internal/fencebroker/filestore"
)

// files is a broker over a real store whose records a test changes while the
// broker is down.
type files struct {
	*fencebroker.StoreRig
	t   *testing.T
	dir string
	s   *filestore.Store
	b   *fencebroker.Broker
}

func newFiles(t *testing.T) *files {
	t.Helper()
	r := fencebroker.NewStoreRig(t)
	f := &files{StoreRig: r, t: t, dir: newFileStore(t, r.Allowlist())}
	f.restart()
	return f
}

func (f *files) restart() {
	f.t.Helper()
	if f.s != nil {
		if err := f.s.Close(); err != nil {
			f.t.Fatal(err)
		}
	}
	f.s = openStore(f.t, f.dir)
	f.b = f.Start(f.s)
}

func (f *files) submit(raw []byte, want fencebroker.Outcome) fencebroker.Result {
	f.t.Helper()
	res, err := f.b.Submit(f.t.Context(), raw)
	if err != nil || res.Outcome != want {
		f.t.Fatalf("Submit = %v, %v, want %v", res.Outcome, err, want)
	}
	return res
}

func (f *files) read(name string) []byte {
	f.t.Helper()
	b, err := os.ReadFile(filepath.Join(f.dir, name))
	if err != nil {
		f.t.Fatal(err)
	}
	return b
}

func (f *files) write(name string, b []byte) {
	f.t.Helper()
	if err := os.WriteFile(filepath.Join(f.dir, name), b, 0o600); err != nil {
		f.t.Fatal(err)
	}
}

func (f *files) remove(name string) {
	f.t.Helper()
	if err := os.Remove(filepath.Join(f.dir, name)); err != nil {
		f.t.Fatal(err)
	}
}

func opFile(raw []byte, name string) string {
	d := sha256.Sum256(raw)
	return "ops/" + hex.EncodeToString(d[:]) + "/" + name
}

func (f *files) guard(vm byte) string {
	id := f.VM(vm)
	return "guard/" + hex.EncodeToString(id[:])
}

// refused submits raw over a contradictory store: an error of the wanted
// kind, no further stop and no result.
func (f *files) refused(raw []byte, want error) {
	f.t.Helper()
	before := f.Stops()
	res, err := f.b.Submit(f.t.Context(), raw)
	if !errors.Is(err, want) || res.Outcome != 0 || len(res.Attestation) != 0 {
		f.t.Errorf("Submit = %v, %v, want %v", res.Outcome, err, want)
	}
	if f.Stops() != before {
		f.t.Errorf("%d further stops", f.Stops()-before)
	}
}

func (f *files) noLaunch(want error) {
	f.t.Helper()
	for i, l := range []byte{0, 1, 2} {
		if err := f.b.CheckLaunch(f.VM(0), f.Fresh(l)); !errors.Is(err, want) {
			f.t.Errorf("CheckLaunch(fresh %d) = %v, want %v", i, err, want)
		}
	}
	if err := f.b.CheckLaunch(f.VM(0), f.Old(0)); !errors.Is(err, want) {
		f.t.Errorf("CheckLaunch(old) = %v, want %v", err, want)
	}
}

// Review case 1: UNKNOWN is terminal although its state record is lost.
func TestLostStateOfAGuardedRequestIsAnIncident(t *testing.T) {
	f := newFiles(t)
	f.Host(true, 3) // three stops, every reply lost
	raw := f.Request()
	f.submit(raw, fencebroker.Unknown)
	f.remove(opFile(raw, "state"))
	f.restart()
	f.Host(false, 0)
	f.refused(raw, fencebroker.ErrIncident)
	f.refused(f.RequestOn(0, f.Old(0), 0x5b), fencebroker.ErrIncident)
	f.noLaunch(fencebroker.ErrIncident)
	if f.Stops() != fencebroker.Attempts {
		t.Errorf("%d stops in all", f.Stops())
	}
}

// Review case 2: the state of another request is no answer to this one.
func TestStateOfAnotherRequestIsCorrupt(t *testing.T) {
	f := newFiles(t)
	f.Host(true, 0)
	a, b := f.Request(), f.RequestOn(0, f.Old(0), 0x5b)
	f.submit(a, fencebroker.Unknown)
	f.Host(false, 0)
	f.submit(b, fencebroker.Completed)
	f.write(opFile(a, "state"), f.read(opFile(b, "state")))
	f.restart()
	f.refused(a, fencebroker.ErrCorrupt)
	f.noLaunch(fencebroker.ErrCorrupt)
}

// Review case 3: a tombstone put back to its previous revision still named
// the later revoked launch as the authorized one.
func TestRolledBackGuardIsAnIncident(t *testing.T) {
	f := newFiles(t)
	raw := f.Request()
	f.submit(raw, fencebroker.Completed)
	if err := f.Authorize(f.Fresh(0)); err != nil {
		t.Fatal(err)
	}
	old := f.read(f.guard(0))
	f.Host(false, 0)
	second := f.RequestOn(0, f.Fresh(0), 0x5b)
	res := f.submit(second, fencebroker.Completed)
	f.write(f.guard(0), old)
	f.restart()
	f.Host(false, 0)
	f.noLaunch(fencebroker.ErrIncident)
	f.refused(second, fencebroker.ErrIncident)
	f.refused(f.RequestOn(0, f.Fresh(0), 0x5c), fencebroker.ErrIncident)
	if _, err := fencebroker.ReadGuard(f.s, f.VM(0), f.Old(0)); !errors.Is(err, fencebroker.ErrIncident) {
		t.Errorf("ReadGuard: %v", err)
	}
	if err := f.VerifyOn(res, f.Fresh(0)); err == nil {
		t.Error("attestation verifies")
	}
	if err := f.Authorize(f.Fresh(1)); !errors.Is(err, fencebroker.ErrIncident) {
		t.Errorf("Authorize: %v", err)
	}
}

// A tombstone put back behind a recovery grant would make the attestation
// from before that launch current again.
func TestRolledBackRecoveryGrantIsAnIncident(t *testing.T) {
	f := newFiles(t)
	res := f.submit(f.Request(), fencebroker.Completed)
	old := f.read(f.guard(0))
	if err := f.Authorize(f.Fresh(0)); err != nil {
		t.Fatal(err)
	}
	f.write(f.guard(0), old)
	f.restart()
	if err := f.VerifyOn(res, f.Old(0)); err == nil {
		t.Error("attestation from before the recovery launch verifies")
	}
	if _, err := fencebroker.ReadGuard(f.s, f.VM(0), f.Old(0)); !errors.Is(err, fencebroker.ErrIncident) {
		t.Errorf("ReadGuard: %v", err)
	}
}

func TestTombstoneOfAnotherVMIsCorrupt(t *testing.T) {
	f := newFiles(t)
	raw := f.Request()
	f.submit(raw, fencebroker.Completed)
	f.Host(false, 0)
	other := f.RequestOn(1, f.Old(1), 0x5b)
	f.submit(other, fencebroker.Completed)
	f.write(f.guard(0), f.read(f.guard(1)))
	f.restart()
	f.refused(raw, fencebroker.ErrCorrupt)
	f.refused(f.RequestOn(0, f.Fresh(0), 0x5c), fencebroker.ErrCorrupt)
	f.noLaunch(fencebroker.ErrCorrupt)
	f.submit(other, fencebroker.Completed) // the other VM's records agree
}

// A launch with an accepted stop against it, or any launch of that VM, does
// not start before the tombstone exists either.
func TestOpenOperationInhibitsLaunches(t *testing.T) {
	f := newFiles(t)
	f.b = f.Start(&killer{Store: f.s, left: 3})
	if _, err := f.b.Submit(t.Context(), f.Request()); !errors.Is(err, errKilled) {
		t.Fatal(err)
	}
	f.restart()
	f.noLaunch(fencebroker.ErrInhibited)
}

// A kill between the grant and its audit record leaves a grant nobody was
// told about. It allows no launch, and the same one is not granted again: a launch with new
// identities is.
func TestUnconfirmedGrantAllowsNoLaunch(t *testing.T) {
	f := newFiles(t)
	f.submit(f.Request(), fencebroker.Completed)
	f.b = f.Start(&killer{Store: f.s, left: 1})
	if err := f.Authorize(f.Fresh(0)); !errors.Is(err, errKilled) {
		t.Fatal(err)
	}
	f.restart()
	f.noLaunch(fencebroker.ErrInhibited)
	if err := f.Authorize(f.Fresh(0)); !errors.Is(err, fencebroker.ErrConflict) {
		t.Fatalf("the interrupted one once more: %v", err)
	}
	f.noLaunch(fencebroker.ErrInhibited)
	if err := f.Authorize(f.Fresh(1)); err != nil {
		t.Fatal(err)
	}
	if err := f.b.CheckLaunch(f.VM(0), f.Fresh(1)); err != nil {
		t.Errorf("new identities: %v", err)
	}
}

// N5: a lost or older ordinal never numbers two attestations alike.
func TestOrdinalBehindAnOperationIsAnIncident(t *testing.T) {
	for _, lost := range []bool{true, false} {
		f := newFiles(t)
		f.submit(f.Request(), fencebroker.Completed)
		old := f.read("ordinal")
		f.Host(false, 0)
		f.submit(f.RequestOn(1, f.Old(1), 0x5b), fencebroker.Completed)
		if f.remove("ordinal"); !lost {
			f.write("ordinal", old)
		}
		f.restart()
		f.refused(f.RequestOn(0, f.Fresh(0), 0x5c), fencebroker.ErrIncident)
	}
}

// N4 and N6: a state without its request and a gap in the audit numbers are
// incidents for every launch and request, not skipped.
func TestIncompleteRecordsAreIncidents(t *testing.T) {
	raw := fencebroker.NewStoreRig(t).Request()
	for name, lost := range map[string][]string{
		"request":             {opFile(raw, "request.bin")},
		"middle audit":        {"audit/00000000000000000002.bin"},
		"first audits":        {"audit/00000000000000000001.bin", "audit/00000000000000000002.bin"},
		"guard and state":     {"guard/", opFile(raw, "state")},
		"guard and operation": {"guard/", opFile(raw, "state"), opFile(raw, "request.bin")},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFiles(t)
			f.submit(raw, fencebroker.Completed)
			for _, n := range lost {
				if n == "guard/" {
					n = f.guard(0)
				}
				f.remove(n)
			}
			f.restart()
			f.Host(false, 0)
			f.noLaunch(fencebroker.ErrIncident)
			f.refused(raw, fencebroker.ErrIncident)
			f.refused(f.RequestOn(0, f.Fresh(0), 0x5c), fencebroker.ErrIncident)
		})
	}
}

func TestExchangedAuditRecordsAreCorrupt(t *testing.T) {
	f := newFiles(t)
	raw := f.Request()
	f.submit(raw, fencebroker.Completed)
	const second, third = "audit/00000000000000000002.bin", "audit/00000000000000000003.bin"
	a, b := f.read(second), f.read(third)
	f.write(second, b)
	f.write(third, a)
	f.restart()
	f.refused(raw, fencebroker.ErrCorrupt)
	f.noLaunch(fencebroker.ErrCorrupt)
}
