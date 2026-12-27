package nfsfront

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"testing"
)

// The lab listener takes AUTH_SYS for every call and AUTH_NONE for NULL alone,
// both with an empty AUTH_NONE verifier, for MOUNT and NFS version 3.
func TestObjectDataCall(t *testing.T) {
	good := func() []byte {
		return rpcCall(7, progNFS, versNFS, procGetattr, fhArgs(encodeHandle(testID(1))).b)
	}
	c, ok := objectDataCall(good())
	if !ok || c.xid != 7 || c.proc != procGetattr || c.cred.UID != 1000 || len(c.cred.Groups) != 2 {
		t.Fatalf("AUTH_SYS refused: %v %+v", ok, c)
	}
	none := func(proc uint32, credential []byte) []byte {
		e := &encoder{}
		for _, v := range []uint32{7, msgCall, rpcVersion, progNFS, versNFS, proc, authNone} {
			e.uint32(v)
		}
		e.opaque(credential)
		e.uint32(authNone)
		e.opaque(nil)
		return e.b
	}
	if _, ok := objectDataCall(none(procNull, nil)); !ok {
		t.Fatal("NULL without credentials refused")
	}
	// The credential of good has 32 bytes, so its verifier begins at byte 64.
	const verifier = 64
	if binary.BigEndian.Uint32(good()[28:]) != verifier-32 {
		t.Fatal("the verifier is elsewhere")
	}
	word := func(at int, v uint32) []byte {
		b := good()
		binary.BigEndian.PutUint32(b[at:], v)
		return b
	}
	for name, b := range map[string][]byte{
		"AUTH_NONE for GETATTR":     none(procGetattr, nil),
		"AUTH_NONE with a body":     none(procNull, []byte("body")),
		"no XID":                    word(0, 0),
		"another version":           word(16, 4),
		"another program":           word(12, objectProgram),
		"another verifier":          word(verifier, authSys),
		"a verifier with a body":    word(verifier+4, 4),
		"a credential that is long": word(28, 401),
		"a cut call":                good()[:verifier+4],
	} {
		if _, ok := objectDataCall(b); ok {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestObjectPrivateCalls(t *testing.T) {
	private := func(xid, proc uint32, args []byte) []byte {
		e := &encoder{}
		for _, v := range []uint32{xid, msgCall, rpcVersion, objectProgram, objectVersion, proc, authNone, 0, authNone, 0} {
			e.uint32(v)
		}
		return append(e.b, args...)
	}
	if xid, ok := objectHello(private(9, 0, []byte("HFSNFS01"))); !ok || xid != 9 {
		t.Fatal("hello refused")
	}
	if _, ok := objectHello(private(9, 0, []byte("HFSNFS02"))); ok {
		t.Fatal("another profile accepted")
	}
	reply := []byte("the whole reply")
	sum := sha256.Sum256(reply)
	receipt := func(xid, of uint32, sum []byte) []byte {
		return private(xid, 1, append(binary.BigEndian.AppendUint32(nil, of), sum...))
	}
	if xid, ok := objectReceipt(receipt(9, 7, sum[:]), 7, reply); !ok || xid != 9 {
		t.Fatal("receipt refused")
	}
	wrong := bytes.Clone(sum[:])
	wrong[31] ^= 1
	for name, b := range map[string][]byte{
		"another call":      receipt(9, 6, sum[:]),
		"the call's own ID": receipt(7, 7, sum[:]),
		"another reply":     receipt(9, 7, wrong),
		"a short digest":    receipt(9, 7, sum[:31]),
		"a long digest":     receipt(9, 7, append(sum[:], 0)),
		"a hello":           private(9, 0, []byte("HFSNFS01")),
	} {
		if _, ok := objectReceipt(b, 7, reply); ok {
			t.Errorf("%s: accepted", name)
		}
	}
}
