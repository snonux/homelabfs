package handin

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"slices"

	"git.buetow.org/homelabfs/internal/fencebroker/codec"
	"git.buetow.org/homelabfs/internal/journal/record"
)

// Where a BIOS puts the entry point of its tables. A guest that boots by UEFI has it elsewhere, and is not read.
const (
	romStart = 0xf0000
	romSize  = 0x10000
	maxTable = 1 << 20 // far more than any machine has
)

// Read finds what the host handed in in the physical memory of this machine. It does not ask the kernel environment: the boot loader of a
// bhyve guest (bhyveload) runs before bhyve makes the tables, so it puts none of it there.
func Read(memory io.ReaderAt) (codec.Target, error) {
	rom := make([]byte, romSize)
	if _, err := memory.ReadAt(rom, romStart); err != nil {
		return codec.Target{}, fmt.Errorf("handin: the memory of the BIOS: %w", err)
	}
	var found []codec.Target
	for at := 0; at < romSize; at += 16 {
		address, size, ok := entryPoint(rom[at:])
		if !ok {
			continue
		}
		if size > maxTable {
			return codec.Target{}, fmt.Errorf("%w: a firmware table of %d bytes", ErrNone, size)
		}
		table := make([]byte, size)
		if n, err := memory.ReadAt(table, address); n != len(table) {
			return codec.Target{}, fmt.Errorf("handin: the firmware table at %#x: %w", address, err)
		}
		s, err := systemOf(table)
		if err != nil {
			return codec.Target{}, err
		}
		t, err := parse(s.serial, s.sku)
		if err != nil {
			return codec.Target{}, err
		}
		// "vm clone" keeps the options of bhyve, and with them the permit of the guest that was cloned, but draws a UUID. Started beside that
		// permit, the clone would run in the launch of the other guest, and the proof of its end sees no clone.
		if s.machine != t.VM {
			return codec.Target{}, fmt.Errorf("%w: it is one of VM %v, and this is VM %v", ErrNone, t.VM, s.machine)
		}
		found = append(found, t)
	}
	if len(found) == 0 {
		return codec.Target{}, fmt.Errorf("%w: no firmware table", ErrNone)
	}
	for _, t := range found[1:] { // the old and the new entry point of one machine
		if t != found[0] {
			return codec.Target{}, fmt.Errorf("%w: two firmware tables that differ", ErrNone)
		}
	}
	return found[0], nil
}

// entryPoint reads one of either form (SMBIOS 3.0, 5.2) that b begins with.
func entryPoint(b []byte) (address int64, size int, ok bool) {
	le := binary.LittleEndian
	switch {
	case bytes.HasPrefix(b, []byte("_SM3_")) && len(b) >= 24 && b[6] >= 24 && sound(b, int(b[6])):
		if a := le.Uint64(b[16:]); a < 1<<48 {
			return int64(a), int(le.Uint32(b[12:])), true
		}
	case bytes.HasPrefix(b, []byte("_SM_")) && len(b) >= 31 && b[5] >= 30 && sound(b, int(b[5])) && string(b[16:21]) == "_DMI_":
		return int64(le.Uint32(b[24:])), int(le.Uint16(b[22:])), true
	}
	return 0, 0, false
}

func sound(b []byte, n int) bool {
	if n > len(b) {
		return false
	}
	var sum byte
	for _, x := range b[:n] {
		sum += x
	}
	return sum == 0
}

var errTable = errors.New("handin: a firmware table that is cut or damaged")

// system is what the one system information structure (type 1) says.
type system struct {
	machine     record.UUID
	serial, sku string
}

func systemOf(table []byte) (s system, err error) {
	for seen := false; ; {
		if len(table) < 4 || table[0] == 127 { // the end; the room behind it is no structure
			if !seen {
				return system{}, fmt.Errorf("%w: no system information", ErrNone)
			}
			return s, nil
		}
		kind, n := table[0], int(table[1])
		if n < 4 || n > len(table) {
			return system{}, errTable
		}
		fields, rest := table[:n], table[n:]
		end := bytes.Index(rest, []byte{0, 0})
		if end < 0 {
			return system{}, errTable
		}
		texts := bytes.Split(rest[:end], []byte{0})
		table = rest[end+2:]
		if kind != 1 {
			continue
		}
		if seen {
			return system{}, fmt.Errorf("%w: two system information structures", ErrNone)
		}
		seen = true
		text := func(field int) string { // a structure of an older form ends before it
			if field < n && fields[field] != 0 && int(fields[field]) <= len(texts) {
				return string(texts[fields[field]-1])
			}
			return ""
		}
		s.serial, s.sku = text(7), text(25)
		if n >= 24 { // from SMBIOS 2.6 on, as bhyve and QEMU have it, the first three fields are little endian
			s.machine = record.UUID(fields[8:24])
			slices.Reverse(s.machine[:4])
			slices.Reverse(s.machine[4:6])
			slices.Reverse(s.machine[6:8])
		}
	}
}
