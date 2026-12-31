package normalnode

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/nextview"
)

// That a view came of a rollback stands behind the base, and only then: the base of any other volume has the bytes that it always had, and the
// digest is the same with it and without it.
func TestABaseSaysThatItCameOfARollback(t *testing.T) {
	const rolledBack = "ROLLED-BACK\n"
	plain := startInstall(t).view
	write := func(v *nextview.View) []byte {
		t.Helper()
		var b bytes.Buffer
		if err := v.WriteBase(&b, nextview.Unowned); err != nil {
			t.Fatal(err)
		}
		return b.Bytes()
	}
	raw := write(plain)
	if plain.RolledBack() || bytes.Contains(raw, []byte(rolledBack)) {
		t.Fatal("a volume that never was rolled back")
	}
	with := func(behind string) []byte {
		body := append(bytes.Clone(raw[:len(raw)-sha256.Size]), behind...)
		sum := sha256.Sum256(body)
		return append(body, sum[:]...)
	}
	if !bytes.Equal(with(""), raw) {
		t.Fatal("the test does not make a base")
	}
	v, err := nextview.ReadBase(with(rolledBack), nextview.Unowned)
	if err != nil {
		t.Fatal(err)
	}
	if !v.RolledBack() || v.Digest() != plain.Digest() || !bytes.Equal(write(v), with(rolledBack)) {
		t.Fatalf("rolled back: %v, digest %x, before %x", v.RolledBack(), v.Digest(), plain.Digest())
	}

	// Of an ID without an answer nobody knows, but a mount of this launch sent its own behind the rollback: those were not done.
	hash := record.Hash{9}
	k := &succession{hash: hash, view: v}
	r := &Replication{authority: &record.NormalAuthority{}, hash: hash, roles: &roleState{}}
	r.roles.inherited.Store(k)
	if _, ok, err := r.earlierAnswer(t.Context(), id(99)); ok || !errors.Is(err, errBeforeRollback) {
		t.Errorf("an ID without an answer: %v, %v", ok, err)
	}
	m := &LabMount{client: &Client{ctx: t.Context(), repl: r}}
	if r, known := m.becameOf(fsapi.Cred{}, fsapi.Command{Operation: fsapi.Mkdir}, &doubt{operation: id(99), hash: record.Hash{8}}); !known || r.Code != fsapi.Unavailable {
		t.Errorf("a change of this mount: %v, known %v", r.Code, known)
	}
	k.view = plain
	if _, ok, err := r.earlierAnswer(t.Context(), id(99)); ok || err != nil {
		t.Errorf("without a rollback: %v, %v", ok, err)
	}

	for _, behind := range []string{"x", rolledBack[:5], rolledBack + rolledBack, rolledBack + "x"} {
		if _, err := nextview.ReadBase(with(behind), nextview.Unowned); !errors.Is(err, nextview.ErrBase) {
			t.Errorf("%q behind it: %v", behind, err)
		}
	}
}
