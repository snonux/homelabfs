// Package m1client is the uncached NFSv3 client of milestone M1. It uses the
// two exports of one fresh disposable volume, at A and at C, with one RPC at a
// time, and confirms every reply. cmd/hfs-m1-client runs it against separate
// processes, tests run it against daemons of their own.
package m1client

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"io"

	"git.buetow.org/homelabfs/internal/fsapi"
)

// Exercise creates one file at C and passes four different contents between
// the endpoints, C to A and A to C, twice. After the second it prints
// WAIT_B_STOP and calls pause, which must return only once B has stopped. An
// error can leave an RPC unconfirmed: the volume is then of no further use.
func Exercise(a, c Stream, volume fsapi.UUID, out io.Writer, pause func() error) error {
	var ids counters
	first := &peer{name: "C", conn: c, ids: &ids}
	second := &peer{name: "A", conn: a, ids: &ids}
	for _, p := range []*peer{first, second} {
		if err := p.start(volume); err != nil {
			return fmt.Errorf("start %s: %w", p.name, err)
		}
	}
	if first.root != second.root {
		return errors.New("A and C mounted different roots")
	}
	// No observation of an empty baseline. The first NFS operation
	// publishes the file. Keep its identity solely to check fresh LOOKUPs.
	file, err := first.create()
	if err != nil {
		return fmt.Errorf("guarded CREATE at C: %w", err)
	}
	for n := 1; n <= 4; n++ {
		if n == 3 {
			if _, err := fmt.Fprintln(out, "WAIT_B_STOP"); err != nil {
				return err
			}
			if err := pause(); err != nil {
				return err
			}
		}
		if err := transfer(first, second, n, file, out); err != nil {
			return fmt.Errorf("transfer %d %s to %s: %w", n, first.name, second.name, err)
		}
		first, second = second, first
	}
	return nil
}

func transfer(src, dst *peer, n int, file handle, out io.Writer) error {
	// Equal lengths make EOF and an exact byte comparison meaningful even
	// after overwriting the same object from the other endpoint.
	want := fmt.Appendf(nil, "HFS M1 %d %s to %s\n", n, src.name, dst.name)
	target := file
	var err error
	if n > 1 {
		if target, err = src.lookup(file, len(want)); err != nil {
			return fmt.Errorf("writer LOOKUP: %w", err)
		}
	}
	if err := src.write(target, want); err != nil {
		return fmt.Errorf("WRITE: %w", err)
	}
	h, err := dst.lookup(file, len(want))
	if err != nil {
		return fmt.Errorf("reader LOOKUP: %w", err)
	}
	if err := dst.read(h, want); err != nil {
		return fmt.Errorf("READ: %w", err)
	}
	_, err = fmt.Fprintf(out, "verified=%d from=%s to=%s bytes=%d sha256=%x xid=%d\n", n, src.name, dst.name, len(want), sha256.Sum256(want), src.ids.data)
	return err
}
