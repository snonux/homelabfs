package handin

import (
	"bytes"
	"encoding/binary"
	"errors"
	"slices"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/fencebroker/codec"
	"git.buetow.org/homelabfs/internal/journal/record"
)

func id(n byte) record.UUID { return record.UUID{n, 6: 0x40, 8: 0x80, 15: 0xf0 | n} }

var target = codec.Target{VM: id(1), Launch: codec.NodeLaunch{Node: id(2), Incarnation: id(3), Launch: id(4)}}

// machine is the memory of a machine.
type machine map[int64][]byte

func (m machine) ReadAt(b []byte, at int64) (int, error) {
	clear(b)
	for start, raw := range m {
		if start < at+int64(len(b)) && at < start+int64(len(raw)) {
			copy(b[max(0, start-at):], raw[max(0, at-start):])
		}
	}
	return len(b), nil
}

// structure is one of an SMBIOS table, as smbiostbl.c of bhyve lays it out.
func structure(kind byte, body []byte, texts ...string) []byte {
	b := append([]byte{kind, byte(4 + len(body)), 1, 0}, body...)
	for _, s := range texts {
		b = append(append(b, s...), 0)
	}
	if len(texts) == 0 {
		b = append(b, 0)
	}
	return append(b, 0)
}

// systemInformation is type 1 of bhyve in the machine of target: manufacturer, product, version, serial number, UUID, wake-up, SKU, family.
func systemInformation(serial, sku string) []byte {
	u := target.VM
	slices.Reverse(u[:4])
	slices.Reverse(u[4:6])
	slices.Reverse(u[6:8])
	return structure(1, append(append([]byte{1, 2, 3, 4}, u[:]...), 6, 5, 6), "FreeBSD", "BHYVE", "1.0", serial, sku, "Virtual Machine")
}

func table(more ...[]byte) []byte {
	all := append([][]byte{structure(0, make([]byte, 20), "BHYVE", "14.0", "10/17/2021")}, more...)
	return append(bytes.Join(append(all, structure(4, make([]byte, 38), "None"), structure(127, nil)), nil), 0xff, 0xff)
}

func balance(b []byte, at, from int) {
	b[at] = 0
	var sum byte
	for _, x := range b[from:] {
		sum += x
	}
	b[at] = -sum
}

func old(address, size int) []byte {
	b := make([]byte, 31)
	copy(b, "_SM_")
	copy(b[16:], "_DMI_")
	b[5] = 31
	binary.LittleEndian.PutUint16(b[22:], uint16(size))
	binary.LittleEndian.PutUint32(b[24:], uint32(address))
	balance(b, 21, 16)
	balance(b, 4, 0)
	return b
}

func newer(address, size int) []byte {
	b := make([]byte, 24)
	copy(b, "_SM3_")
	b[6] = 24
	binary.LittleEndian.PutUint32(b[12:], uint32(size))
	binary.LittleEndian.PutUint64(b[16:], uint64(address))
	balance(b, 5, 0)
	return b
}

// bhyve is the memory of its guest: entry point and table one behind the other.
func bhyve(table []byte) machine {
	return machine{0xf1000: append(old(0xf101f, len(table)), table...)}
}

func TestTheGuestReadsWhatTheHostHandedIn(t *testing.T) {
	serial, sku := Text(target)
	good := table(systemInformation(serial, sku))
	for name, m := range map[string]machine{
		"bhyve":        bhyve(good),
		"a table high": {0xf5a10: newer(0x7ffd0000, len(good)), 0x7ffd0000: good},
		"both forms":   {0xf5a10: newer(0xe0000, len(good)), 0xf5a30: old(0xe0000, len(good)), 0xe0000: good},
	} {
		if got, err := Read(m); err != nil || got != target {
			t.Errorf("%s: %+v, %v", name, got, err)
		}
	}
	// And the file for bhyve says the same.
	set := map[string]string{}
	for line := range strings.Lines(string(Bhyve(target))) {
		k, v, ok := strings.Cut(strings.TrimSuffix(line, "\n"), "=")
		if !ok || strings.ContainsAny(v, "%= #") { // %(name) is a variable of bhyve_config(5)
			t.Errorf("line %q", line)
		}
		set[k] = v
	}
	if len(set) != 2 || set["system.serial_number"] != serial || set["system.sku"] != sku {
		t.Errorf("for bhyve: %v", set)
	}
}

func TestNothingElseIsALaunch(t *testing.T) {
	serial, sku := Text(target)
	none := codec.Target{VM: target.VM, Launch: codec.NodeLaunch{Incarnation: id(3), Launch: id(4)}}
	_, noNode := Text(none)
	other, _ := Text(codec.Target{Launch: codec.NodeLaunch{Incarnation: id(3), Launch: id(5)}})
	good := table(systemInformation(serial, sku))
	two := bhyve(good)
	foreign := table(systemInformation(other, sku))
	two[0xf8000] = append(old(0xf801f, len(foreign)), foreign...)
	spoilt := bhyve(good)
	spoilt[0xf1000][30]++
	short := structure(1, []byte{1, 2, 3, 4}, "a", "b", "c", serial)
	for name, m := range map[string]machine{
		"no firmware":              {},
		"a wrong checksum":         spoilt,
		"started by hand on bhyve": bhyve(table(systemInformation("None", "None"))),
		"no SKU":                   bhyve(table(systemInformation(serial, "None"))),
		"no node yet":              bhyve(table(systemInformation(serial, noNode))),
		"no serial number":         bhyve(table(systemInformation("None", sku))),
		"upper case":               bhyve(table(systemInformation(strings.ToUpper(serial), sku))),
		"more behind it":           bhyve(table(systemInformation(serial+" ", sku))),
		"a third part":             bhyve(table(systemInformation(serial+"."+serial[:32], sku))),
		"no hex":                   bhyve(table(systemInformation("x"+serial[1:], sku))),
		"no UUIDs":                 bhyve(table(systemInformation(strings.Repeat("0", 32)+"."+strings.Repeat("0", 32), sku))),
		"an old short structure":   bhyve(table(short)),
		"no system information":    bhyve(table()),
		"two of them":              bhyve(table(systemInformation(serial, sku), systemInformation(serial, sku))),
		"two tables that differ":   two,
		"a huge table":             {0xf0000: newer(0x100000, 1<<30)},
	} {
		if got, err := Read(m); !errors.Is(err, ErrNone) || got != (codec.Target{}) {
			t.Errorf("%s: %+v, %v", name, got, err)
		}
	}
	for n := range len(good) - 2 { // cut anywhere: an error or the right answer, and no panic
		if got, err := Read(bhyve(good[:n])); err == nil && got != target {
			t.Errorf("cut at %d: %+v", n, got)
		}
	}
}

func FuzzTable(f *testing.F) {
	serial, sku := Text(target)
	f.Add(table(systemInformation(serial, sku)))
	f.Fuzz(func(_ *testing.T, raw []byte) {
		if len(raw) < 1<<15 {
			_, _ = Read(bhyve(raw))
		}
	})
}
