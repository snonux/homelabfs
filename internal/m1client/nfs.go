package m1client

import (
	"bytes"
	"encoding/binary"
	"errors"

	"git.buetow.org/homelabfs/internal/fsapi"
)

// Only the M1 object profile. Verify the full handle at every lookup,
// including its volume and allocation, and the matching file attributes.
type handle [36]byte

const (
	fileName = "m1-check"
	fileSync = 2
)

func object(b []byte, volume fsapi.UUID) (handle, error) {
	if len(b) != 40 || u32(b) != 36 || string(b[4:8]) != "HFS\x01" ||
		fsapi.UUID(b[8:24]) != volume || !fsapi.UUID(b[24:]).Valid() {
		return handle{}, errors.New("invalid or foreign file handle")
	}
	return handle(b[4:]), nil
}

func (p *peer) start(volume fsapi.UUID) error {
	if err := p.private(0, []byte("HFSNFS01")); err != nil {
		return err
	}
	return p.rpc(mount, 1, xdr{}.opaque([]byte("/")), func(b []byte) error {
		if len(b) != 48 || !bytes.Equal(b[40:], xdr{}.words(1, 1)) {
			return errors.New("expected MOUNT root and AUTH_SYS")
		}
		var err error
		p.root, err = object(b[:40], volume)
		return err
	})
}

// post_op_attr with an 84-byte fattr3, as sent by nfsfront.objectNamed
// and objectRead. fileID is the XOR of the two allocation halves.
func attributes(b []byte, h handle, size int) bool {
	if len(b) != 88 || u32(b) != 1 {
		return false
	}
	a := b[4:]
	word := binary.BigEndian.Uint64
	id := word(h[20:]) ^ word(h[28:])
	return u32(a) == 1 && word(a[20:]) == uint64(size) && word(a[44:]) == word(h[4:]) && word(a[52:]) == max(id, 1)
}

func (p *peer) create() (handle, error) {
	var file handle
	// GUARDED, set mode only. No UID, GID, size, atime or mtime.
	q := xdr{}.opaque(p.root[:]).opaque([]byte(fileName)).words(1, 1, 0o600, 0, 0, 0, 0, 0)
	err := p.rpc(nfs, 8, q, func(b []byte) error {
		if len(b) != 140 || u32(b) != 1 || !bytes.Equal(b[132:], xdr{}.words(0, 0)) {
			return errors.New("invalid guarded CREATE response")
		}
		h, err := object(b[4:44], fsapi.UUID(p.root[4:20]))
		if err != nil || h == p.root || !attributes(b[44:132], h, 0) {
			return errors.New("expected new empty file on this volume")
		}
		file = h
		return nil
	})
	return file, err
}

func (p *peer) lookup(file handle, size int) (handle, error) {
	var h handle
	q := xdr{}.opaque(p.root[:]).opaque([]byte(fileName))
	err := p.rpc(nfs, 3, q, func(b []byte) error {
		if len(b) != 132 || u32(b[128:]) != 0 {
			return errors.New("invalid LOOKUP response")
		}
		var err error
		h, err = object(b[:40], fsapi.UUID(p.root[4:20]))
		if err != nil || h != file || !attributes(b[40:128], h, size) {
			return errors.New("LOOKUP returned a different file or size")
		}
		return nil
	})
	return h, err
}

func (p *peer) write(h handle, data []byte) error {
	if len(data) == 0 || len(data) > 4096 {
		return errors.New("need 1..4096 bytes")
	}
	count := uint32(len(data))
	q := xdr{}.opaque(h[:]).words(0, 0, count, fileSync).opaque(data)
	return p.rpc(nfs, 7, q, func(b []byte) error {
		if len(b) != 24 || !bytes.Equal(b[:16], xdr{}.words(0, 0, count, fileSync)) {
			return errors.New("expected exact count and FILE_SYNC")
		}
		v := [8]byte(b[16:])
		if p.written && p.verifier != v {
			return errors.New("server write verifier changed")
		}
		p.verifier, p.written = v, true
		return nil
	})
}

func (p *peer) read(h handle, want []byte) error {
	return p.rpc(nfs, 6, xdr{}.opaque(h[:]).words(0, 0, 4096), func(b []byte) error {
		expected := xdr{}.words(uint32(len(want)), 1).opaque(want)
		if len(b) < 88 || !attributes(b[:88], h, len(want)) || !bytes.Equal(b[88:], expected) {
			return errors.New("expected exact bytes, file size, count and EOF")
		}
		return nil
	})
}
